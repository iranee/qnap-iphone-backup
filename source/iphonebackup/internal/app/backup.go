package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
)

// PerformBackup 执行备份
// maxConcurrentBackups 全局同时运行的备份数上限。
// 每个 idevicebackup2 备份在传输阶段会吃掉约「一个核」并把写入的数据全量灌进页缓存，
// 多台并发会成倍占用 CPU/内存。此上限封顶并发数：超出的设备自动排队
// （调度器下轮重试，手动备份返回 backup_busy 提示稍后再试）。
// 默认 3：兼顾多设备吞吐与资源占用。想更保守可设 1（完全串行），想更激进可调大。
const maxConcurrentBackups = 3

// backupSem 全局备份并发闸（带缓冲 channel 实现的信号量，非阻塞 tryAcquire）。
type backupSem struct{ ch chan struct{} }

func newBackupSem(n int) *backupSem { return &backupSem{ch: make(chan struct{}, n)} }

// tryAcquire 非阻塞占用一个槽；满了返回 false。
func (s *backupSem) tryAcquire() bool {
	select {
	case s.ch <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *backupSem) release()   { <-s.ch }
func (s *backupSem) inUse() int { return len(s.ch) }

func (app *application) setBackupOperationState(udid, stateCode, errorCode, message string) {
	app.mu.Lock()
	state := app.deviceOperationStates[udid]
	state.BackupState = stateCode
	state.BackupErrorCode = errorCode
	state.LastBackupError = message
	state.LastBackupMessageCode = ""
	state.LastBackupMessageParams = nil
	app.deviceOperationStates[udid] = state
	app.mu.Unlock()
	app.broadcastStatus()
}

func (app *application) markBackupStarting(udid string) {
	app.setBackupOperationState(udid, backupStateStarting, "", "")
}

func (app *application) markBackupRunning(udid string) {
	app.setBackupOperationState(udid, backupStateRunning, "", "")
}

func backupFailureState(err error) (stateCode, errorCode string) {
	if errors.Is(err, errBackupStoppedByUser) {
		return backupStateStopped, "backup_stopped_by_user"
	}
	if errors.Is(err, errBackupStalled) {
		return backupStateFailed, "backup_stalled"
	}
	if errors.Is(err, errDeviceDisconnected) {
		return backupStateInterrupted, "device_disconnected"
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return backupStateInterrupted, "backup_cancelled"
	}
	var translated *i18n.Error
	if errors.As(err, &translated) {
		switch translated.Code {
		case i18n.HistoryImportFailed, i18n.HistoryCapacity, i18n.HistoryStoragePermission, i18n.StorageUnavailable:
			return backupStateFailed, strings.TrimPrefix(translated.Code, "api.")
		case i18n.HistoryPendingWork, i18n.HistoryUnavailable:
			return backupStateFailed, "storage_unavailable"
		}
	}
	message := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, backupstore.ErrCapacity), errors.Is(err, backupstore.ErrUncertain), strings.Contains(message, "no space"), strings.Contains(message, "read-only file system"), strings.Contains(message, "permission denied"):
		return backupStateFailed, "storage_unavailable"
	case strings.Contains(message, "device locked"), strings.Contains(message, "passcode"):
		return backupStateFailed, "device_locked"
	default:
		return backupStateFailed, "backup_failed"
	}
}

func (app *application) finishBackupState(udid string, err error) {
	app.mu.Lock()
	app.finishBackupStateUnsafe(udid, err)
	app.mu.Unlock()
	app.broadcastStatus()
}

// finishBackupStateUnsafe 统一终态消息写入；调用者必须持有 app.mu。
func (app *application) finishBackupStateUnsafe(udid string, err error) {
	state := app.deviceOperationStates[udid]
	state.BackupState = backupStateSucceeded
	state.BackupErrorCode = ""
	state.LastBackupError = ""
	state.LastBackupMessageCode = ""
	state.LastBackupMessageParams = nil
	if err != nil {
		state.BackupState, state.BackupErrorCode = backupFailureState(err)
		state.LastBackupError = err.Error()
		state.LastBackupMessageCode, state.LastBackupMessageParams = backupFailureMessage(err, state.BackupErrorCode)
	}
	app.deviceOperationStates[udid] = state
}

// backupFailureMessage 保留已知错误的原因与参数，旧分类继续供旧客户端使用。
func backupFailureMessage(err error, errorCode string) (string, map[string]any) {
	// 主动停止使用独立状态与提示，不作为失败消息发布。
	if errors.Is(err, errBackupStoppedByUser) {
		return "", nil
	}
	var message *i18n.Error
	if errors.As(err, &message) && i18n.HasCode(message.Code) {
		return message.Code, cloneBackupMessageParams(message.Params)
	}
	code := "api." + errorCode
	if !i18n.HasCode(code) {
		code = i18n.BackupFailed
	}
	return code, nil
}

// cloneBackupMessageParams 只复制 JSON 标量，阻止参数携带可变引用或使快照编码失败的值。
func cloneBackupMessageParams(params map[string]any) map[string]any {
	if len(params) == 0 {
		return nil
	}
	copy := make(map[string]any, len(params))
	for key, value := range params {
		switch number := value.(type) {
		case nil, bool, string, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		case float64:
			if math.IsNaN(number) || math.IsInf(number, 0) {
				continue
			}
		case float32:
			if math.IsNaN(float64(number)) || math.IsInf(float64(number), 0) {
				continue
			}
		default:
			continue
		}
		copy[key] = value
	}
	if len(copy) == 0 {
		return nil
	}
	return copy
}

// PerformBackup 执行一次手动备份，暂缓自动计划不限制此入口。
func (app *application) PerformBackup(udid string) error {
	job, err := app.beginBackupJob(udid, "", "", false)
	if err != nil {
		return err
	}
	return app.runBackupJob(job)
}

// runBackupJob 共用执行、通知和收束，所有资源在终态发布前释放。
func (app *application) runBackupJob(job *backupJob) (retErr error) {
	var closeDeviceLog func()
	defer func() {
		if closeDeviceLog != nil {
			closeDeviceLog()
		}
		app.finishBackupJob(job, retErr)
	}() // Registered first: terminal/history logs finish before close, then release ownership.
	udid, cfg, device := job.udid, job.config, job.device
	var check *backupCheckResult
	var logDirectory string
	backupLog := func(message string) { app.addLog(udid, backupSessionLog(job.id, message)) }
	defer func() {
		app.recordBackupResult(job, retErr)
		if app.backupJobRecords != nil {
			state := backupStateSucceeded
			if retErr != nil {
				state, _ = backupFailureState(retErr)
			}
			app.backupJobRecords.executionFinished(job.id, state, app.nowTime())
		}
		app.notifyBackupOutcome(job, retErr, check)
		state, code := backupStateSucceeded, ""
		if retErr != nil {
			state, code = backupFailureState(retErr)
		}
		backupLog(fmt.Sprintf("event=backup.operation_finished job_id=%q directory=%q requested_mode=%q state=%s error_code=%q history_state=%q history_cleanup=%q error=%v", job.id, logDirectory, job.request.Mode, state, code, job.historyState, job.historyCleanup, retErr))
		if retErr == nil {
			return
		}
		if errors.Is(retErr, errBackupStoppedByUser) {
			backupLog("event=backup.stopped")
			return
		}
		app.addWarnLog(udid, backupSessionLog(job.id, app.formatBackupFailureLog(job, retErr)))
	}()
	app.broadcastStatus()
	backupDir := cfg.BackupDirectory
	if backupDir == "" {
		backupDir = app.paths.BackupsRoot
	}
	logDirectory = backupDir // Keep the selected directory, not a later history work path.
	// 启动检查早退也写入实际根日志；目录不可用时由公共日志记录，不回退。
	if app.runtimeConfig.ShareConfigFile != "" {
		root, _, _, err := app.openDirectoryRoot(backupDir)
		if err != nil {
			return err
		}
		root.Close()
	}
	if err := os.MkdirAll(backupDir, 0755); err != nil {
		return err
	}
	var logErr error
	closeDeviceLog, logErr = app.startDeviceLog(udid, job.id, logDirectory)
	if logErr != nil {
		fmt.Fprintf(os.Stderr, "event=logging.device_open_failed udid=%q operation_id=%q directory=%q error=%v\n", udid, job.id, logDirectory, logErr)
		return logErr
	}
	backupLog(fmt.Sprintf("event=backup.operation_started job_id=%q directory=%q requested_mode=%q automatic=%t history_enabled=%t history_state=%q", job.id, logDirectory, job.request.Mode, job.automatic, cfg.History.Enabled, job.historyState))
	if err := context.Cause(job.ctx); err != nil {
		return err
	}
	if !job.automatic {
		if minBattery := app.manualMinBattery(udid); manualBackupPowerBlock(device, minBattery) != "" {
			return i18n.NewError(i18n.LowBattery, map[string]any{"battery": device.BatteryLevel, "min_battery": minBattery})
		}
	}
	// 手动新任务通过启动检查后恢复原计划；新停止及保存失败仍保留暂缓。
	if job.resumeHoldVersion != "" {
		_ = app.persistBackupHold(udid, job.resumeHoldVersion, true)
	}
	// 启动检查通过后才停止旧索引扫描，备份进程才能修改这份备份。
	app.beginBackupIndexWrite(udid, backupDir, true)
	needsPreparation, err := app.backupNeedsPreparation(job)
	if err != nil {
		return err
	}
	var history *backupHistoryRun
	// historyStaged 一旦置真，工作副本就归整理保存流程管，本函数不得再删除它。
	historyStaged := false
	prepareHistory := func(ctx context.Context) (string, error) {
		// 协议失败同时取消任务，保留历史准备原有的空闲超时。
		if err := context.Cause(ctx); err != nil {
			return "", err
		}
		var historyErr error
		history, historyErr = app.prepareBackupHistory(job, backupDir)
		if historyErr != nil {
			if errors.Is(historyErr, errHistoryImport) {
				app.setHistoryJobPhase(job, "import", "")
			}
			if (errors.Is(historyErr, context.Canceled) || errors.Is(historyErr, context.DeadlineExceeded)) && context.Cause(job.ctx) != nil {
				historyErr = context.Cause(job.ctx)
			}
			if cfg.History.Enabled || job.historyState != "" {
				state := "failed"
				if errors.Is(historyErr, errBackupStoppedByUser) {
					state = "not_saved"
				}
				app.setHistoryJobState(job, state)
			}
			return "", historyErr
		}
		if history != nil {
			backupDir = history.work.Parent
			if history.active {
				app.setHistoryJobState(job, "preparing")
			} else {
				app.setHistoryJobState(job, "not_enabled")
			}
		}
		job.backupRoot = backupDir
		if history != nil && history.forceFull && job.request.Mode == "auto" && app.backupJobRecords != nil {
			app.backupJobRecords.emit(job.id, backupJobEvent{At: app.nowTime(), Code: "full_required_no_baseline"})
		}
		if err := app.startHistoryCurrentWrite(job, history); err != nil {
			return "", err
		}
		return backupDir, nil
	}
	if !needsPreparation {
		if _, err := prepareHistory(job.ctx); err != nil {
			return err
		}
	}
	defer func() {
		if history != nil {
			// 只清理没有进入整理保存的半截传输。翻转成功后底层会拒绝删除，
			// 翻转失败时事务仍是 work 阶段，只有这个条件挡着，那可能是唯一一份完整备份。
			if history.active && !historyStaged {
				ctx, cancel := context.WithTimeout(context.Background(), historyIOTimeout)
				defer cancel()
				if err := history.store.AbortWork(ctx, history.work.ID); err != nil {
					app.setHistoryJobState(job, "failed")
					backupLog(fmt.Sprintf("event=backup.history_cleanup_failed error=%v", err))
				} else {
					app.setHistoryJobState(job, "not_saved")
				}
			}
		}
	}()
	job.backupRoot = backupDir
	if err := context.Cause(job.ctx); err != nil {
		return err
	}
	backupLog(fmt.Sprintf("event=backup.started automatic=%t", job.automatic))
	app.connectBackupProgress(job)
	if manager := app.notificationManagerSnapshot(); manager != nil {
		manager.SendBackupStart(device.Name, udid)
	}
	network := isNetworkConnection(device.Connection)
	releasePowerAssertion, err := app.guardWiFiBackupPowerAssertion(job.ctx, job.cancel, udid, network)
	if err == nil {
		defer releasePowerAssertion()
		app.mu.Lock()
		if app.backupJobs[udid] == job && !job.stopAccepted {
			state := app.deviceOperationStates[udid]
			state.BackupState = backupStateRunning
			if app.backupJobRecords != nil {
				app.backupJobRecords.transition(job.id, backupStateRunning)
			}
			state.LastBackupMessageCode, state.LastBackupMessageParams = "", nil
			app.deviceOperationStates[udid] = state
		}
		app.mu.Unlock()
		app.broadcastStatus()
		if needsPreparation {
			// 自动模式以实际准备结果决定基线，不重发备份请求。
			err = app.runBackupCommandPrepared(job.ctx, job.cancel, udid, job.id, backupDir, network, job.request, prepareHistory)
		} else {
			err = app.runBackupCommand(job.ctx, job.cancel, udid, job.id, backupDir, network, job.request)
		}
	}
	if (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) && context.Cause(job.ctx) != nil {
		err = context.Cause(job.ctx)
	}
	if err != nil && needsPreparation && history == nil && job.historyState == "" {
		state := "failed"
		if errors.Is(err, errBackupStoppedByUser) {
			state = "not_saved"
		}
		app.setHistoryJobState(job, state)
	}
	executionAt := app.nowTime()
	// 手机确认传输成功后，先把工作副本翻到整理保存阶段，再记录结果、写最近备份时间和做快速检查。
	// 之后快速检查超时、代际落盘失败或进程重启都不会再让这份副本被回收。
	// 翻转失败时任务按失败结束，不推进最近备份时间，副本由内存保护记录留住。
	if err == nil && history != nil && history.active {
		historyStaged = true
		if stageErr := app.stageBackupHistorySealing(job, history, executionAt, true); stageErr != nil {
			err = stageErr
		}
	}
	app.recordBackupResult(job, err)
	if app.backupJobRecords != nil {
		state := backupStateSucceeded
		if err != nil {
			state, _ = backupFailureState(err)
		}
		app.backupJobRecords.executionFinished(job.id, state, executionAt)
	}
	if err != nil {
		return err
	}
	// 与配置编辑串行保存成功时间，避免旧候选覆盖本次结果。
	app.configPersistMu.Lock()
	app.mu.Lock()
	at := executionAt
	if d := app.devices[udid]; d != nil {
		d.LastBackup = at
	}
	if cfg := app.configs[udid]; cfg != nil {
		cfg.LastBackup = at
		cfg.LastBackupConnection = connTypeFromDesc(device.Connection)
		if current := app.devices[udid]; current != nil {
			if name := current.knownName(); name != "" {
				cfg.Name = name
			}
		}
	}
	configs := app.backupConfigsSnapshotUnsafe()
	app.mu.Unlock()
	saveErr := app.configStore.Replace(configs)
	app.configPersistMu.Unlock()
	if saveErr != nil {
		backupLog(fmt.Sprintf("event=backup.metadata_save_failed error=%v", saveErr))
	}
	backupLog("event=backup.completed")
	result := app.quickCheckBackup(job)
	check = &result
	app.finishBackupHistory(job, history, check, executionAt)
	return nil
}

// readBackupOutput 读取备份输出
func (app *application) readBackupOutput(udid, sessionID string, pipe interface{}, logType string, observers ...func(string, string) bool) (retErr error) {
	defer func() {
		if r := recover(); r != nil {
			retErr = fmt.Errorf("backup output panic stream=%s: %v", logType, r)
		}
		if retErr != nil {
			message := fmt.Sprintf("event=backup.output_read_failed stream=%s error=%v", logType, retErr)
			fmt.Fprintf(os.Stderr, "udid=%q operation_id=%q %s\n", udid, sessionID, message)
			app.addErrorLog(udid, backupSessionLog(sessionID, message))
		}
	}()

	var reader io.Reader

	switch p := pipe.(type) {
	case io.ReadCloser:
		reader = p
		defer p.Close()
	case io.Reader:
		reader = p
	default:
		return fmt.Errorf("unsupported backup output reader %T", pipe)
	}

	raw, err := app.deviceRawLog(udid, sessionID, logType)
	if err != nil {
		return err
	}
	if raw != nil {
		// Preserve every byte before CR splitting, line bounds, observers or sampling.
		reader = io.TeeReader(reader, raw)
	}
	var lastProgressUpdate time.Time
	err = consumeBoundedLines(reader, func(line string, carriageReturn bool) error {
		if len(observers) > 0 {
			if observers[0](line, logType) {
				return nil
			}
		} else if logType == "STDOUT" {
			if update, ok := parseBackupProgressLine(line); ok {
				app.applyBackupProgressUpdate(udid, update, app.nowTime(), sessionID)
			}
		}
		if update, progress := parseBackupProgressLine(line); progress && logType == "STDOUT" {
			now := app.nowTime()
			if lastProgressUpdate.IsZero() || now.Sub(lastProgressUpdate) >= 5*time.Second {
				lastProgressUpdate = now
				message := "event=backup.progress"
				if update.Phase != "" {
					message += " phase=" + update.Phase
				}
				if update.OverallPercent != nil {
					message += fmt.Sprintf(" overall_percent=%g", *update.OverallPercent)
				}
				if update.CurrentBytes != nil {
					message += fmt.Sprintf(" current_file_bytes=%d", *update.CurrentBytes)
				}
				app.addLog(udid, backupSessionLog(sessionID, message))
			}
			return nil
		}
		if !carriageReturn || strings.TrimSpace(line) != "" {
			app.addLog(udid, backupSessionLog(sessionID, fmt.Sprintf("[%s] %s", logType, line)))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("read/persist backup output stream=%s: %w", logType, err)
	}
	return nil
}

// PerformBackupWithConnection 显式选择连接执行单次备份，不改变自动计划。
func (app *application) PerformBackupWithConnection(udid, connectionType string) error {
	job, err := app.beginBackupJob(udid, connectionType, "", false)
	if err != nil {
		return err
	}
	return app.runBackupJob(job)
}

func (app *application) performBackupWithConnection(udid, connectionType, sessionID string) error {
	job, err := app.beginBackupJob(udid, connectionType, sessionID, true)
	if err != nil {
		return err
	}
	return app.runBackupJob(job)
}

// formatBackupFailureLog 拼装单行英文 WARN 失败摘要，确保默认 LOG_LEVEL=WARN 下也能看到根因。
func (app *application) formatBackupFailureLog(job *backupJob, err error) string {
	_, errorCode := backupFailureState(err)
	if errorCode == "" {
		errorCode = "backup_failed"
	}
	transport := "usb"
	if job.device != nil && isNetworkConnection(job.device.Connection) {
		transport = "wifi"
	}
	requestedMode := job.request.Mode
	if requestedMode == "" {
		requestedMode = "auto"
	}
	app.mu.RLock()
	observedMode := job.observedMode
	diag := job.failureDiag
	app.mu.RUnlock()

	var b strings.Builder
	fmt.Fprintf(&b, "event=backup.failed code=%s transport=%s mode=%s", errorCode, transport, requestedMode)
	if diag != nil && diag.effectiveMode != "" && diag.effectiveMode != requestedMode {
		fmt.Fprintf(&b, " effective_mode=%s", diag.effectiveMode)
	}
	if observedMode != "" {
		fmt.Fprintf(&b, " observed_mode=%s", observedMode)
	}
	if diag != nil && diag.commandRan {
		if diag.phase != "" {
			fmt.Fprintf(&b, " phase=%s", diag.phase)
		}
		if diag.hasExitCode {
			fmt.Fprintf(&b, " exit_code=%d", diag.exitCode)
		}
		if diag.signal != "" {
			fmt.Fprintf(&b, " signal=%s", diag.signal)
		}
	}
	fmt.Fprintf(&b, " error=%q", sanitizeBackupDiagnosticLine(err.Error(), false))
	if diag != nil && len(diag.lines) > 0 {
		fmt.Fprintf(&b, " diagnostics=%q", strings.Join(diag.lines, " | "))
	}
	return b.String()
}
