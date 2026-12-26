//go:build linux

package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
)

// 多次全量摘要加整份复制，大备份可能要跑很多小时。
const backupTransferTimeout = 24 * time.Hour

const (
	transferPhasePreparing  = "preparing"
	transferPhaseCopying    = "copying"
	transferPhaseVerifying  = "verifying"
	transferPhaseCommitting = "committing"
)

// 字段都受 app.mu 保护。
type backupTransferRun struct {
	destination     string
	phase           string
	cancelRequested bool
	cancel          context.CancelFunc
}

type backupTransferStatus struct {
	UDID            string           `json:"udid"`
	Running         bool             `json:"running"`
	Phase           string           `json:"phase,omitempty"`
	Destination     string           `json:"destination,omitempty"`
	CancelRequested bool             `json:"cancel_requested"`
	Operation       *nativeOperation `json:"operation,omitempty"`
}

// GET 读迁移状态，POST 启动迁移。/api/backup-transfer/{udid}
func (app *application) handleBackupTransfer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	udid := extractUDIDFromPath(r.URL.Path, "/api/backup-transfer/")
	switch r.Method {
	case http.MethodGet:
		app.handleBackupTransferStatus(w, udid)
	case http.MethodPost:
		app.handleBackupTransferStart(w, r, udid)
	default:
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
	}
}

func (app *application) backupTransferStatusUnsafe(udid string) backupTransferStatus {
	status := backupTransferStatus{UDID: udid}
	if run := app.backupTransfers[udid]; run != nil {
		status.Running, status.Phase, status.Destination, status.CancelRequested = true, run.phase, run.destination, run.cancelRequested
	}
	for _, op := range app.nativeOperations {
		if op.UDID == udid && op.Kind == "transfer" && (status.Operation == nil || op.StartedAt.After(status.Operation.StartedAt)) {
			latest := op
			status.Operation = &latest
		}
	}
	return status
}

func (app *application) handleBackupTransferStatus(w http.ResponseWriter, udid string) {
	if !udidPattern.MatchString(udid) {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	app.mu.RLock()
	status := app.backupTransferStatusUnsafe(udid)
	known := app.configs[udid] != nil
	app.mu.RUnlock()
	if !known && !status.Running && status.Operation == nil {
		writeError(w, http.StatusNotFound, i18n.DeviceNotFound)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (app *application) handleBackupTransferStart(w http.ResponseWriter, r *http.Request, udid string) {
	if !csrfOK(r) {
		writeError(w, http.StatusForbidden, i18n.CSRFRequired)
		return
	}
	if !udidPattern.MatchString(udid) {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	if app.rejectRemovedDeviceOperation(w, udid) {
		return
	}
	var request struct {
		BackupDirectory string `json:"backup_directory"`
		DeviceFolder    bool   `json:"device_folder"`
	}
	if err := decodeRequestJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	selected := strings.TrimSpace(request.BackupDirectory)
	if selected == "" {
		writeError(w, http.StatusBadRequest, i18n.DirectoryRequired)
		return
	}
	if !filepath.IsAbs(selected) {
		writeError(w, http.StatusBadRequest, i18n.DirectoryAbsolute)
		return
	}
	selected = filepath.Clean(selected)
	roots, err := app.backupDirectoryRoots()
	if err != nil {
		writeOperationError(w, http.StatusServiceUnavailable, err, i18n.BackupDirectoryNotAllowed)
		return
	}
	app.mu.RLock()
	cfg := app.configs[udid]
	if cfg == nil {
		app.mu.RUnlock()
		writeError(w, http.StatusNotFound, i18n.DeviceNotFound)
		return
	}
	current, name := cfg.BackupDirectory, cfg.Name
	if device := app.devices[udid]; device != nil && device.knownName() != "" {
		name = device.knownName()
	}
	app.mu.RUnlock()
	if current == "" {
		current = app.paths.BackupsRoot
	}

	mounts := app.volumeProbe().mounts()
	allowed := func(path string) bool {
		return safeBackupRoot(path) && pathWithinRoots(path, roots) && !deviceMediaPath(mounts, path)
	}
	destination := selected
	if request.DeviceFolder {
		// 先确认所选位置在授权范围内，再在它下面取这台设备自己的文件夹。
		if !allowed(selected) {
			writeError(w, http.StatusBadRequest, i18n.BackupDirectoryNotAllowed)
			return
		}
		destination = deviceBackupFolder(udid, name, selected)
	}
	if !allowed(destination) {
		writeError(w, http.StatusBadRequest, i18n.BackupDirectoryNotAllowed)
		return
	}
	same := filepath.Clean(current) == destination
	if !same {
		from, fromErr := resolvePathForContainment(current)
		to, toErr := resolvePathForContainment(destination)
		same = fromErr == nil && toErr == nil && from == to
	}
	if same {
		writeError(w, http.StatusConflict, i18n.TransferSameDirectory)
		return
	}
	if persisted, knowable := pathPersistsToHost(destination); knowable && !persisted {
		writeError(w, http.StatusBadRequest, i18n.DirectoryNotPersistent)
		return
	}
	// 迁移只在已有的父目录下新建一个文件夹，不替用户补建上级目录，也不写进已有文件夹。
	if parent, err := os.Stat(filepath.Dir(destination)); err != nil || !parent.IsDir() {
		writeError(w, http.StatusBadRequest, i18n.DirectoryCreateFailed)
		return
	}
	if _, err := os.Lstat(destination); err == nil {
		writeJSON(w, http.StatusConflict, apiMessage(w, i18n.TransferDestinationExists, map[string]any{"path": destination}, true))
		return
	} else if !errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusBadRequest, i18n.DirectoryNotWritable)
		return
	}

	// 还有等待整理保存的备份时不切换保存位置。扫盘在取 app.mu 之前做，锁内只看内存状态。
	if err := app.sealingPendingWorkAdmission(r.Context(), udid); err != nil {
		writeHistoryAdmissionError(w, err, i18n.OperationFailed)
		return
	}
	run := &backupTransferRun{destination: destination, phase: transferPhasePreparing}
	app.mu.Lock()
	if err := app.deviceRemovalBlockedUnsafe(udid); err != nil {
		app.mu.Unlock()
		writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
		return
	}
	if app.sealing != nil && app.sealing.hasPendingOrActive(udid) {
		app.mu.Unlock()
		writeHistoryAdmissionError(w, newHistoryAdmissionError(i18n.HistoryPendingWork, errHistoryPendingWork), i18n.OperationFailed)
		return
	}
	if app.backupTransfers[udid] != nil || app.deviceRemovalBusyUnsafe(udid) {
		app.mu.Unlock()
		writeError(w, http.StatusConflict, i18n.Busy)
		return
	}
	if app.backupTransfers == nil {
		app.backupTransfers = make(map[string]*backupTransferRun)
	}
	app.backupTransfers[udid] = run
	app.mu.Unlock()
	release := func() {
		app.mu.Lock()
		delete(app.backupTransfers, udid)
		app.mu.Unlock()
	}
	app.startNativeOperation(w, udid, "transfer", backupTransferTimeout, release, func(ctx context.Context) error {
		return app.runBackupTransfer(ctx, udid, run, nil)
	})
}

// observe 只给故障注入用，生产路径传 nil。
func (app *application) runBackupTransfer(ctx context.Context, udid string, run *backupTransferRun, observe func(string) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	app.mu.Lock()
	run.cancel = cancel
	if run.cancelRequested {
		cancel()
	}
	app.mu.Unlock()
	app.addLog(udid, "event=backup.transfer_started")

	phases := map[string]string{"create": transferPhaseCopying, "verify": transferPhaseVerifying, "commit": transferPhaseCommitting}
	err := app.transferBackupDirectoryWithStep(ctx, udid, run.destination, func(step string) error {
		if observe != nil {
			if err := observe(step); err != nil {
				return err
			}
		}
		// 提交日志的步骤在配置锁内回调，这里不能再取 app.mu。
		phase := phases[step]
		if phase == "" {
			return nil
		}
		app.mu.Lock()
		defer app.mu.Unlock()
		// 取消和进入切换阶段在同一把锁下二选一：过了这里就不能再取消。
		if phase == transferPhaseCommitting && run.cancelRequested {
			return context.Canceled
		}
		run.phase = phase
		return nil
	})
	if err == nil {
		return nil
	}
	if errors.Is(err, errBackupTransferCommitUncertain) {
		return &nativeOperationFailure{code: "transfer_commit_uncertain", err: err}
	}
	app.mu.RLock()
	cancelled := run.cancelRequested
	app.mu.RUnlock()
	if cancelled {
		app.addLog(udid, "event=backup.transfer_cancelled")
		return errors.Join(context.Canceled, err)
	}
	app.addErrorLog(udid, fmt.Sprintf("event=backup.transfer_failed error=%v", err))
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), err)
	}
	code := ""
	switch {
	case errors.Is(err, os.ErrExist):
		code = "transfer_destination_exists"
	case errors.Is(err, backupstore.ErrCapacity), errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		code = "transfer_no_space"
	case errors.Is(err, os.ErrPermission), errors.Is(err, syscall.EROFS):
		code = "transfer_destination_not_writable"
	case errors.Is(err, backupstore.ErrChanged):
		code = "transfer_source_changed"
	case errors.Is(err, errDeviceBusy), errors.Is(err, backupstore.ErrBusy):
		code = "transfer_device_busy"
	case errors.Is(err, backupstore.ErrUnsafe), errors.Is(err, backupstore.ErrConflict):
		code = "transfer_destination_unsafe"
	case errors.Is(err, errGenerationUncertain), errors.Is(err, backupstore.ErrUncertain):
		code = "transfer_source_uncertain"
	}
	if code == "" {
		return err
	}
	return &nativeOperationFailure{code: code, err: err}
}

// POST /api/backup-transfer-cancel/{udid}。切换开始前都能取消，磁盘上的位置保持不变。
func (app *application) handleBackupTransferCancel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if !csrfOK(r) {
		writeError(w, http.StatusForbidden, i18n.CSRFRequired)
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/backup-transfer-cancel/")
	if !udidPattern.MatchString(udid) {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	if app.rejectRemovedDeviceOperation(w, udid) {
		return
	}
	app.mu.Lock()
	run := app.backupTransfers[udid]
	if run == nil {
		app.mu.Unlock()
		writeError(w, http.StatusNotFound, i18n.NotFound)
		return
	}
	if run.phase == transferPhaseCommitting {
		app.mu.Unlock()
		writeError(w, http.StatusConflict, i18n.TransferNotCancellable)
		return
	}
	run.cancelRequested = true
	if run.cancel != nil {
		run.cancel()
	}
	status := app.backupTransferStatusUnsafe(udid)
	app.mu.Unlock()
	writeJSON(w, http.StatusAccepted, status)
}
