package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var errBackupStalled = errors.New("backup stalled and was stopped; check device authorization and network before retrying")

// backupActivity 只属于一次命令。设备发现、防休眠续租、普通日志都不能续期。
// 配套工具报告实际协议字节/消息计数；旧工具仅以可确认的输出进度变化为后备。
type backupActivity struct {
	publicationMu    sync.Mutex // Serialize native publication with gate phase boundaries.
	mu               sync.Mutex
	last             time.Time
	phase            string
	phaseStarted     time.Time
	native           bool
	sequence         uint64
	lastFile         string
	lastProgress     backupProgressUpdate
	transfer         *backupTransferProgress
	success          bool
	deviceLocked     bool
	localPreparation bool // Only the socket gate can suspend the phone watchdog.
}

func (a *backupActivity) observe(line, stream string, at time.Time) (backupProgressUpdate, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	line = strings.TrimSpace(ansiRE.ReplaceAllString(line, ""))
	// Keep only a known terminal diagnostic; never persist raw tool output.
	if line == "ErrorCode 208: Device locked (MBErrorDomain/208)" {
		a.deviceLocked = true
	}
	if a.localPreparation {
		return backupProgressUpdate{}, stream == "STDERR" && (strings.HasPrefix(line, "IOSBK_TRANSFER ") || strings.HasPrefix(line, "IOSBK_ACTIVITY "))
	}
	if stream == "STDERR" && strings.HasPrefix(line, "IOSBK_TRANSFER ") {
		transfer := parseBackupTransferLine(line)
		if !backupTransferAdvanced(a.transfer, transfer) {
			return backupProgressUpdate{}, true
		}
		a.transfer = transfer
		return backupProgressUpdate{Transfer: transfer, Phase: a.phase}, true
	}
	if stream == "STDERR" && strings.HasPrefix(line, "IOSBK_ACTIVITY ") {
		parts := strings.Fields(line)
		if len(parts) != 3 {
			return backupProgressUpdate{}, true
		}
		seq, err := strconv.ParseUint(parts[1], 10, 64)
		if err != nil {
			return backupProgressUpdate{}, true
		}
		switch parts[2] {
		case "preparing", "waiting_authorization", "waiting_device", "sending", "receiving":
		default:
			return backupProgressUpdate{}, true
		}
		if seq < a.sequence {
			return backupProgressUpdate{}, true
		}
		a.native = true
		if a.phase != parts[2] {
			a.phaseStarted = at
		}
		a.phase = parts[2]
		update := backupProgressUpdate{Phase: a.phase}
		if seq > a.sequence {
			a.sequence = seq
			a.last = at
			update.LastActivityAt = at
		}
		return update, true
	}
	if stream != "STDOUT" {
		return backupProgressUpdate{}, false
	}
	if line == "Backup Successful." {
		a.success = true
	}
	update, ok := parseBackupProgressLine(line)
	if a.native {
		update.Phase = "" // stderr 的协议阶段优先；延迟的显示刷新不能覆盖它。
		return update, false
	}
	if strings.Contains(line, "Waiting for passcode") || strings.Contains(line, "entering the passcode on the device") {
		update.Phase = "waiting_authorization"
		ok = true
	}
	if !ok {
		return update, false
	}
	moved := false
	if backupDirectionRE.MatchString(line) && line == a.lastFile {
		update.Phase = ""
	}
	if update.Phase != "" && update.Phase != a.phase {
		a.phase = update.Phase
		a.phaseStarted = at
		moved = true
	}
	if backupDirectionRE.MatchString(line) && line != a.lastFile {
		a.lastFile = line
		moved = true
	}
	if update.OverallPercent != nil && (a.lastProgress.OverallPercent == nil || *update.OverallPercent > *a.lastProgress.OverallPercent) {
		moved = true
	}
	if update.CurrentBytes != nil && (a.lastProgress.CurrentBytes == nil || *update.CurrentBytes != *a.lastProgress.CurrentBytes) {
		moved = true
	}
	if update.OverallPercent != nil {
		if a.lastProgress.OverallPercent == nil || *update.OverallPercent > *a.lastProgress.OverallPercent {
			a.lastProgress.OverallPercent = cloneOptionalFloat64(update.OverallPercent)
		}
	}
	if update.CurrentBytes != nil {
		a.lastProgress.CurrentBytes = cloneOptionalInt64(update.CurrentBytes)
	}
	if update.CurrentBytes != nil && update.CurrentTotalBytes != nil && *update.CurrentBytes == *update.CurrentTotalBytes {
		a.phase = "waiting_device"
		update.Phase = a.phase
	}
	if moved {
		a.last = at
		update.LastActivityAt = at
	}
	return update, false
}

func (a *backupActivity) timeout(cfg runtimeConfig, at time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.localPreparation {
		return nil // history's own progress-aware idle deadline governs copy.
	}
	limit := cfg.BackupPreparationTimeout
	switch a.phase {
	case "waiting_authorization":
		limit = cfg.BackupAuthorizationTimeout
	case "sending", "receiving":
		limit = cfg.BackupInactivityTimeout
	}
	since := a.last
	if a.phaseStarted.After(since) {
		since = a.phaseStarted
	}
	if at.Sub(since) < limit {
		return nil
	}
	return fmt.Errorf("%w (phase %s, inactive for %s)", errBackupStalled, a.phase, limit)
}

func (app *application) runBackupCommand(ctx context.Context, cancel context.CancelCauseFunc, udid, sessionID, directory string, network bool, requests ...backupRequest) error {
	request := backupRequest{Mode: "auto"}
	if len(requests) > 0 {
		request = requests[0]
	}
	return app.runBackupCommandInternal(ctx, cancel, udid, sessionID, directory, network, request, nil)
}

func (app *application) runBackupCommandPrepared(ctx context.Context, cancel context.CancelCauseFunc, udid, sessionID, directory string, network bool, request backupRequest, prepare backupPreparedCallback) error {
	if prepare == nil {
		return errors.New("backup preparation callback required")
	}
	return app.runBackupCommandInternal(ctx, cancel, udid, sessionID, directory, network, request, prepare)
}

func (app *application) runBackupCommandInternal(ctx context.Context, cancel context.CancelCauseFunc, udid, sessionID, directory string, network bool, request backupRequest, prepare backupPreparedCallback) error {
	// 自动任务的政策只用于开始准入；必须匹配会话，不能借用同设备后来任务的标志。
	app.mu.RLock()
	job := app.backupJobs[udid]
	automatic := job != nil && job.id == sessionID && job.automatic
	app.mu.RUnlock()
	request, err := request.normalized()
	if err != nil {
		return err
	}
	var gate *backupPreparationGate
	if prepare != nil {
		if err := app.requireBackupPreparation(ctx); err != nil {
			return err
		}
		commandCtx, stopCommand := context.WithCancelCause(ctx)
		defer stopCommand(context.Canceled)
		cancelJob := cancel
		cancel = func(err error) { cancelJob(err); stopCommand(err) }
		ctx = commandCtx
		bootstrap, err := os.MkdirTemp(directory, ".iosbk-bootstrap-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(bootstrap) // Only this job's newly created empty directory.
		directory, err = filepath.Abs(bootstrap)
		if err != nil {
			return err
		}
		gate, err = newBackupPreparationGate(ctx, cancel)
		if err != nil {
			return err
		}
		defer gate.close()
	} else {
		var releaseWriter func()
		ctx, releaseWriter, err = app.historyWorkWriterContext(ctx, udid, directory)
		if err != nil {
			return err
		}
		defer releaseWriter()
	}
	extraArgs := []string{}
	if request.Mode == "full" {
		extraArgs = append(extraArgs, "--full")
	}
	extraArgs = append(extraArgs, "backup", directory)
	transport := connectTypeUSB
	if network {
		transport = connectTypeNetwork
	}
	selected := &device{UDID: udid, Connection: connectionTypeDesc(transport)}
	extraEnv := []string{"IOSBK_BACKUP_ACTIVITY=1", "IOSBK_BACKUP_TRANSFER=1"}
	if gate != nil {
		extraEnv = append(extraEnv, "IOSBK_BACKUP_PREPARE_FD=3")
	}
	ctx, releaseTransport, args, env, err := app.prepareIdeviceCommand(ctx, cmdKindLong, selected, extraEnv, cmdIdevicebackup2, extraArgs)
	if err != nil {
		return err
	}
	defer releaseTransport()
	factory := app.backupCommand
	if factory == nil {
		factory = newExecCmd
	}
	cmd := factory(ctx, cmdIdevicebackup2, args...)
	// 注入的命令工厂也沿用同一写入锁。
	if gate != nil {
		cmd.cmd.ExtraFiles = append([]*os.File{gate.child}, cmd.cmd.ExtraFiles...)
	} else if writer := historyWorkWriter(ctx); writer != nil {
		cmd.cmd.ExtraFiles = []*os.File{writer}
	}
	cmd.SetGracefulCancel(3 * time.Second)
	cmd.cmd.Dir = app.paths.BackupBase
	cmd.SetEnv(env)
	call := app.beginDeviceCall(nil, udid, cmdIdevicebackup2, args, env, "backup")
	if network {
		defer app.registerActiveDeviceCommand(udid, connectTypeNetwork, cancel)()
	}

	activity := &backupActivity{last: time.Now(), phase: "preparing"}
	var readers sync.WaitGroup
	readErrors := make(chan error, 2)
	var writers []*io.PipeWriter
	for _, stream := range []string{"STDOUT", "STDERR"} {
		r, w := io.Pipe()
		writers = append(writers, w)
		if stream == "STDOUT" {
			cmd.SetStdout(call.stdoutWriter(w))
		} else {
			cmd.SetStderr(call.stderrWriter(w))
		}
		readers.Add(1)
		go func(stream string) {
			defer readers.Done()
			if err := app.readBackupOutput(udid, sessionID, r, stream, func(line, kind string) bool {
				activity.publicationMu.Lock()
				defer activity.publicationMu.Unlock()
				at := time.Now()
				app.observeBackupMode(udid, sessionID, line, kind)
				update, internal := activity.observe(line, kind, at)
				if update.Transfer != nil || update.Phase != "" || update.OverallPercent != nil || update.CurrentBytes != nil || !update.LastActivityAt.IsZero() {
					app.applyBackupProgressUpdate(udid, update, at, sessionID)
					app.recordBackupActivity(sessionID, update)
				}
				return internal
			}); err != nil {
				readErrors <- err
				cancel(err)
			}
		}(stream)
	}
	interval := time.Second
	for _, d := range []time.Duration{app.runtimeConfig.BackupPreparationTimeout, app.runtimeConfig.BackupInactivityTimeout, app.runtimeConfig.BackupAuthorizationTimeout} {
		if d/4 < interval {
			interval = d / 4
		}
	}
	if interval <= 0 {
		interval = time.Millisecond
	}
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		// 仅手动任务保留卡死保护；自动任务仍由用户、根 context 或真实命令故障终止。
		if automatic {
			return
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case at := <-ticker.C:
				if err := activity.timeout(app.runtimeConfig, at); err != nil {
					cancel(err)
					return
				}
			}
		}
	}()
	var commandErr error
	completed := func(err error) {
		// 与停止准入共用锁。命令退出后只暂缓计划，不让迟到的取消覆盖退出结果。
		app.mu.Lock()
		defer app.mu.Unlock()
		commandErr = err
		if cause := context.Cause(ctx); cause != nil {
			if gate != nil {
				commandErr = errors.Join(err, cause) // Retain native exit diagnostics at the gate.
			} else {
				commandErr = cause
			}
		}
		if job := app.backupJobs[udid]; job != nil && job.id == sessionID {
			job.commandFinished = true
		}
	}
	if gate == nil {
		_ = cmd.runWithCompletion(completed)
	} else {
		go gate.serve(app, udid, sessionID, activity, prepare)
		startErr := cmd.Start()
		_ = gate.child.Close() // Parent must not retain the peer and mask child EOF.
		if startErr == nil {
			completed(cmd.Wait())
		} else {
			cmd.markDone()
			completed(startErr)
		}
		gate.commandExited(commandErr)
		<-gate.done // All local copy goroutines exit before AbortWork/terminal state.
		commandErr = errors.Join(commandErr, gate.err)
		if commandErr == nil && !gate.ready {
			commandErr = errors.New("backup preparation gate did not complete")
		}
	}
	call.finish(commandErr, ctx.Err())
	close(done)
	<-stopped
	for _, w := range writers {
		_ = w.Close()
	}
	readers.Wait() // 旧输出必须在终态与下一任务前全部收束。
	close(readErrors)
	for readErr := range readErrors {
		// Include late reader failures even if the tool already exited successfully.
		commandErr = errors.Join(commandErr, readErr)
	}
	if commandErr != nil {
		var exitErr *exec.ExitError
		if activity.deviceLocked && errors.As(commandErr, &exitErr) {
			return fmt.Errorf("device locked: %w", commandErr)
		}
		return commandErr
	}
	if !activity.success {
		return errors.New("backup tool exited without confirming backup completion")
	}
	return nil
}
