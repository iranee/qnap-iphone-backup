package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"iphonebackup/internal/i18n"
)

var errBackupStoppedByUser = errors.New("backup stopped by user")

// backupJob 的可变字段由 app.mu 保护；一次登记同时占用设备、连接与并发容量。
type backupJob struct {
	historyPolicyOnly                 bool
	historyCleanup                    string
	historyState                      string
	historyIdle                       *idleDeadline
	resumeHoldVersion                 string
	backupRoot                        string
	request                           backupRequest
	observedMode                      string
	startedAt                         time.Time
	id, udid                          string
	automatic                         bool
	ctx                               context.Context
	cancel                            context.CancelCauseFunc
	device                            *device
	config                            *backupConfig
	release                           func()
	workerDone                        func()
	result                            error
	failureDiag                       *backupFailureDiagnostic
	resultSet, finished, stopAccepted bool
	commandFinished                   bool
}

// 停止风险取自任务接收时的配置快照，不读取随后编辑的设备设置。
// 历史模式准备失败会直接结束任务，不会退回原地覆盖。
func (job *backupJob) storageMode() string {
	if job.config == nil {
		return ""
	}
	if job.config.History.Enabled {
		return "history"
	}
	return "in_place"
}

func (app *application) beginBackupJob(udid, connection, sessionID string, automatic bool, requests ...backupRequest) (*backupJob, error) {
	request := backupRequest{Mode: "auto"}
	if len(requests) > 0 {
		var err error
		request, err = requests[0].normalized()
		if err != nil {
			return nil, err
		}
	}
	app.mu.Lock()
	if !app.startupReadyUnsafe() {
		app.mu.Unlock()
		return nil, i18n.NewError(i18n.HistoryUnavailable, nil)
	}
	if err := app.deviceRemovalBlockedUnsafe(udid); err != nil {
		app.mu.Unlock()
		return nil, err
	}
	d := cloneDevice(app.devices[udid])
	if d == nil {
		app.finishBackupStateUnsafe(udid, errDeviceNotFound)
		app.mu.Unlock()
		app.broadcastStatus()
		return nil, errDeviceNotFound
	}
	app.mu.Unlock()
	if connection != "" {
		d.Connection = connection
	}
	// 同步预检：盘上已有待整理保存的备份时立即拒绝，不必等任务启动后才失败。这里没有持任何锁。
	// 库读不出等情况留给 prepareBackupHistory 在设备独占下恢复和判断。
	if err := app.sealingPendingWorkAdmission(app.rootCtx, udid); err != nil {
		return nil, err
	}
	if !app.backupSem.tryAcquire() {
		return nil, i18n.NewError(i18n.BackupBusy, nil)
	}
	releaseConnection, err := app.beginConnectionTask(d)
	if err != nil {
		app.backupSem.release()
		return nil, err
	}
	release := func() { releaseConnection(); app.backupSem.release() }
	accepted := false
	defer func() {
		if !accepted {
			release()
		}
	}()
	app.mu.Lock()
	defer app.mu.Unlock()
	if err := app.deviceRemovalBlockedUnsafe(udid); err != nil {
		return nil, err
	}
	if app.backupInProgress[udid] || app.sealingInProgress[udid] || app.pairingInProgress[udid] || app.liveMediaReaders[udid] > 0 {
		return nil, errDeviceBusy
	}
	// 这里持有 app.mu，只能读协调器的内存状态，不能调 sealingController()（它要拿 app.mu）
	// 也不能调会扫盘的 checkDeviceSealingAdmission。落盘状态的准入在 prepareBackupHistory 里做。
	if app.sealing != nil && app.sealing.hasPendingOrActive(udid) {
		return nil, newHistoryAdmissionError(i18n.HistoryPendingWork, errHistoryPendingWork)
	}
	if err := app.connectionAdmissionUnsafe(d); err != nil {
		return nil, err
	}
	cfg := cloneBackupConfig(app.configs[udid])
	if cfg == nil {
		return nil, i18n.NewError(i18n.ConfigInvalid, nil)
	}
	if automatic && !cfg.AutoBackupEnabled {
		return nil, i18n.NewError(i18n.Busy, nil)
	}
	if automatic && app.backupHoldUnsafe(udid).Held {
		return nil, i18n.NewError(i18n.BackupAutoHeld, nil)
	}
	if sessionID == "" {
		sessionID = newBackupSessionID()
	}
	if app.connectionClosed || (app.rootCtx != nil && app.rootCtx.Err() != nil) {
		return nil, errConnectionUnavailable
	}
	ctx, cancel := context.WithCancelCause(app.rootCtx)
	// 持 app.mu 且确认未关停后登记到 sealingWorkers，finishBackupJob 写完终态才 Done。
	// 关停时要等前台整理保存停在可续做的位置，也避免任务终态记录漏写。
	app.sealingWorkers.Add(1)
	var workerDoneOnce sync.Once
	workerDone := func() { workerDoneOnce.Do(app.sealingWorkers.Done) }
	job := &backupJob{request: request, startedAt: app.nowTime(), id: sessionID, udid: udid, automatic: automatic, ctx: ctx, cancel: cancel, device: d, config: cfg, release: release, workerDone: workerDone}
	if hold := app.backupHoldUnsafe(udid); !automatic && hold.Held {
		job.resumeHoldVersion = hold.Version
	}
	if app.backupJobs == nil {
		app.backupJobs = make(map[string]*backupJob)
	}
	app.backupJobs[udid] = job
	if app.backupJobRecords != nil {
		source := "manual"
		if automatic {
			source = "automatic"
		}
		// 只记录覆盖连接后的任务快照；未知连接不推测为 USB 或 Wi-Fi。
		transport := ""
		switch d.Connection {
		case connectTypeUSB:
			transport = connectTypeUSB
		case "wifi", connectTypeNetwork:
			transport = connectTypeNetwork
		}
		app.backupJobRecords.start(&backupJobSeed{ID: job.id, UDID: udid, DeviceName: d.Name, Transport: transport, Source: source, RequestedMode: request.Mode, StartedAt: job.startedAt})
	}
	app.backupInProgress[udid] = true
	state := app.deviceOperationStates[udid]
	state.BackupState, state.BackupErrorCode, state.LastBackupError = backupStateStarting, "", ""
	state.LastBackupMessageCode, state.LastBackupMessageParams = "", nil
	app.deviceOperationStates[udid] = state
	app.backupProgress[udid] = backupProgress{State: backupProgressPreparing, Phase: "preparing", UpdatedAt: app.nowTime()}
	accepted = true
	return job, nil
}

// recordBackupResult 冻结执行结果，后到的停止不能改写已经确认的成功或故障。
func (app *application) recordBackupResult(job *backupJob, err error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.backupJobs[job.udid] == job && !job.resultSet {
		job.result, job.resultSet = err, true
	}
}

func (app *application) finishBackupJob(job *backupJob, err error) {
	if job.workerDone != nil {
		defer job.workerDone()
	}
	app.recordBackupResult(job, err)
	job.cancel(nil)
	job.release()
	// 先锁住索引收束，再释放设备占用，旧任务不能清理下一次备份的写入租约。
	manager := app.lockBackupIndexFinish()
	finished, success := false, false
	app.mu.Lock()
	if app.backupJobs[job.udid] == job {
		job.finished = true
		finished, success = true, job.result == nil
		app.finishBackupOperationUnsafe(job.udid, job.result, app.nowTime())
	}
	app.mu.Unlock()
	var lease *backupIndexWrite
	if manager != nil {
		if finished {
			lease = manager.releaseWriteUnsafe(job.udid)
		}
		manager.mu.Unlock()
	}
	if finished && app.backupJobRecords != nil {
		state, code := backupStateSucceeded, ""
		if job.result != nil {
			state, code = backupFailureState(job.result)
		}
		app.backupJobRecords.finish(job.id, state, code, app.nowTime())
	}
	app.afterBackupIndexWrite(manager, lease, success)
	app.broadcastStatus()
}

func (app *application) finishBackupOperationUnsafe(udid string, err error, at time.Time) {
	app.finishBackupProgressUnsafe(udid, err, at)
	app.finishBackupStateUnsafe(udid, err)
	delete(app.backupInProgress, udid)
}
