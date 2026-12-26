package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"iphonebackup/internal/backupstore"
)

const restorePreviewLifetime = 10 * time.Minute

type restoreSelection struct {
	BackupID       string `json:"backupId"`
	SourceDeviceID string `json:"sourceDeviceId"`
	TargetDeviceID string `json:"targetDeviceId"`
	Transport      string `json:"transport"`
	SetupUSB       bool   `json:"setupUSB"`
	Reviewed       bool   `json:"findMyReviewed"`
}

type restoreSpace struct {
	Status        string `json:"status"`
	BackupBytes   int64  `json:"backupBytes"`
	CapacityBytes *int64 `json:"capacityBytes"`
	FreeBytes     *int64 `json:"freeBytes"`
}

type restorePreview struct {
	Selection                                                              restoreSelection
	Identity, Fingerprint, TreeVersion, Version, TargetName, TargetVersion string
	Encrypted                                                              bool
	Bytes                                                                  int64
	ExpiresAt                                                              time.Time
}

type restoreFailure struct {
	code, message string
	status        int
}

func (e *restoreFailure) Error() string { return e.message }
func restoreProblem(code, message string, status int) error {
	return &restoreFailure{code, message, status}
}
func restoreHTTPError(w http.ResponseWriter, err error) {
	var failure *restoreFailure
	if !errors.As(err, &failure) {
		failure = &restoreFailure{"restore_source_invalid", "无法读取完整备份，请检查来源目录和备份文件后重新选择。", 422}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			failure = &restoreFailure{"restore_timeout", "还原检查已中断或超时，请重新连接设备后检查。", 503}
		}
	}
	writeJSON(w, failure.status, map[string]string{"error": failure.message, "code": failure.code})
}
func (app *application) restoreStore() (*restoreTaskStore, error) {
	app.restoreInitMu.Lock()
	defer app.restoreInitMu.Unlock()
	if !app.restoreRecordsLoaded {
		app.restoreRecordsLoaded = true
		if app.paths.ConfigsRoot == "" {
			app.restoreRecordsErr = errors.New("restore record directory unavailable")
		} else {
			app.restoreRecords, app.restoreRecordsErr = openRestoreTaskStore(filepath.Join(app.paths.ConfigsRoot, "restore-jobs"), app.nowTime)
		}
	}
	if app.restoreRecordsErr != nil {
		return app.restoreRecords, restoreProblem("restore_records_unavailable", "还原记录无法安全保存，请检查 NAS 数据目录后再开始。", 503)
	}
	return app.restoreRecords, nil
}
func restoreRequest(w http.ResponseWriter, r *http.Request, body any) bool {
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return false
	}
	if !csrfOK(r) {
		restoreHTTPError(w, restoreProblem("restore_csrf_required", "请刷新页面后重新确认还原。", 403))
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if decodeRequestJSON(r, body) != nil {
		restoreHTTPError(w, restoreProblem("restore_invalid_request", "还原请求不完整，请重新选择备份和目标设备。", 400))
		return false
	}
	return true
}
func (app *application) acquireRestoreSelection(selection restoreSelection) (*device, func(), error) {
	if !udidPattern.MatchString(selection.SourceDeviceID) || !udidPattern.MatchString(selection.TargetDeviceID) ||
		(selection.BackupID != "latest:"+selection.SourceDeviceID && !backupstore.ValidID(selection.BackupID)) ||
		(selection.Transport != "usb" && selection.Transport != "network") || !selection.Reviewed {
		return nil, nil, restoreProblem("restore_invalid_request", "请核对备份来源、目标设备和覆盖风险。", 400)
	}
	if selection.SetupUSB {
		return nil, nil, restoreProblem("restore_setup_unsupported", "请先在手机上完成设置并信任 NAS，再开始还原。", 422)
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	for _, id := range []string{selection.SourceDeviceID, selection.TargetDeviceID} {
		blocked := app.deviceArchiveBlockedUnsafe(id)
		if id == selection.TargetDeviceID {
			blocked = app.deviceRemovalBlockedUnsafe(id)
		}
		if blocked != nil || app.devices[id] == nil && app.configs[id] == nil {
			return nil, nil, restoreProblem("restore_device_unavailable", "所选设备已移除或不可用，请重新选择。", 409)
		}
		if app.backupInProgress[id] || app.sealingInProgress[id] || app.pairingInProgress[id] || app.checkInProgress[id] || app.liveMediaReaders[id] > 0 || app.historyReviewInProgress[id] {
			return nil, nil, restoreProblem("restore_device_busy", "来源或目标正在使用，请等待当前任务结束并关闭手机浏览后重试。", 409)
		}
	}
	cfg := app.configs[selection.TargetDeviceID]
	if cfg == nil || !cfg.RestoreEnabled {
		return nil, nil, restoreProblem("restore_disabled", "请先在目标设备设置中开启允许还原，再重新确认。", 403)
	}
	d := app.devices[selection.TargetDeviceID]
	if d == nil || !d.IsOnline || d.PresenceUnknown {
		return nil, nil, restoreProblem("restore_target_offline", "目标设备未确认在线，请重新连接。", 409)
	}
	network := isNetworkConnection(d.Connection)
	if network != (selection.Transport == "network") {
		return nil, nil, restoreProblem("restore_transport_changed", "所选连接当前不可用，请按设备当前的 USB 或 Wi-Fi 连接重新选择。", 409)
	}
	if err := app.connectionAdmissionUnsafe(d); err != nil {
		return nil, nil, restoreProblem("restore_connection_unavailable", "设备连接服务暂不可用，请重新连接后检查。", 409)
	}
	copy := *d
	app.backupInProgress[selection.SourceDeviceID], app.backupInProgress[selection.TargetDeviceID] = true, true
	releaseConnection := app.retainConnectionTaskUnsafe()
	return &copy, func() {
		releaseConnection()
		app.mu.Lock()
		delete(app.backupInProgress, selection.SourceDeviceID)
		delete(app.backupInProgress, selection.TargetDeviceID)
		app.mu.Unlock()
	}, nil
}
func (app *application) readRestoreInfo(ctx context.Context, d *device, domain string) (map[string]any, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	output := &backupPlistOutput{limit: deviceDetailsPlistLimit, cancel: cancel}
	args := []string{"-x"}
	if domain != "" {
		args = []string{"-q", domain, "-x"}
	}
	err := app.runIdeviceCmdStreamEnv(ctx, cmdKindShort, d, nil, cmdIdeviceInfo, output, io.Discard, args...)
	if err != nil || output.exceeded || bytes.HasPrefix(output.Bytes(), []byte("bplist00")) {
		return nil, restoreProblem("restore_target_check_failed", "无法读取目标设备信息，请解锁手机、确认信任后重新检查。", 422)
	}
	return deviceDetailsPlistLimit.parseBackupPlist(ctx, output.Bytes(), nil)
}
func (app *application) checkRestoreTarget(ctx context.Context, d *device, source *restoreSource) (string, restoreSpace, error) {
	space := restoreSpace{Status: "unknown", BackupBytes: source.Bytes}
	root, err := app.readRestoreInfo(ctx, d, "")
	if err != nil {
		return "", space, err
	}
	if deviceDetailString(root, "UniqueDeviceID") != d.UDID || deviceDetailString(root, "DeviceName") != d.Name {
		return "", space, restoreProblem("restore_target_changed", "目标设备身份或名称已变化，请刷新页面后重新核对。", 409)
	}
	activation := deviceDetailString(root, "ActivationState")
	if activation != "Activated" && activation != "FactoryActivated" {
		return "", space, restoreProblem("restore_target_not_ready", "请先在目标手机上完成激活和设置，并信任 NAS。", 422)
	}
	version, _ := root["ProductVersion"].(string)
	if !restoreVersionCompatible(source.Version, version) {
		return "", space, restoreProblem("restore_ios_incompatible", "目标设备的 iOS 版本低于备份版本，或版本无法确认；请更新手机后重试。", 422)
	}
	space.CapacityBytes = deviceDetailCapacity(root["TotalDiskCapacity"])
	space.FreeBytes = deviceDetailCapacity(root["AmountDataAvailable"])
	if space.CapacityBytes == nil || space.FreeBytes == nil {
		disk, readErr := app.readRestoreInfo(ctx, d, "com.apple.disk_usage")
		if readErr == nil {
			if space.CapacityBytes == nil {
				space.CapacityBytes = deviceDetailCapacity(disk["TotalDiskCapacity"])
			}
			if space.FreeBytes == nil {
				space.FreeBytes = deviceDetailCapacity(disk["AmountDataAvailable"])
			}
		}
	}
	if space.CapacityBytes == nil {
		space.Status = "capacity_unknown"
	} else if source.Bytes > *space.CapacityBytes {
		space.Status = "capacity_insufficient"
	} else if space.FreeBytes != nil {
		space.Status = "ok"
		if source.Bytes > *space.FreeBytes {
			space.Status = "low"
		}
	}
	if space.Status == "capacity_insufficient" {
		return "", space, restoreProblem("restore_capacity_insufficient", "备份大小超过目标设备总容量，不能开始还原。", 422)
	}
	return version, space, nil
}
func (app *application) checkRestoreTool(ctx context.Context) error {
	output, err := app.runIdeviceCmdBoundedEnv(ctx, cmdKindShort, nil, nil, cmdIdevicebackup2, "--version")
	if err != nil || !bytes.Contains(output, []byte("IOSBACKUP_RESTORE_PRESERVE_V1")) {
		return restoreProblem("restore_tool_unavailable", "还原工具尚未支持保留工作文件，请完成应用更新后再试。", 503)
	}
	return nil
}

func (app *application) handleRestorePreview(w http.ResponseWriter, r *http.Request) {
	var selection restoreSelection
	if !restoreRequest(w, r, &selection) {
		return
	}
	if _, err := app.restoreStore(); err != nil {
		restoreHTTPError(w, err)
		return
	}
	d, release, err := app.acquireRestoreSelection(selection)
	if err != nil {
		restoreHTTPError(w, err)
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()
	if err := app.checkRestoreTool(ctx); err != nil {
		restoreHTTPError(w, err)
		return
	}
	source, err := app.resolveRestoreSource(ctx, selection.SourceDeviceID, selection.BackupID)
	if err != nil {
		restoreHTTPError(w, err)
		return
	}
	defer source.Release()
	version, space, err := app.checkRestoreTarget(ctx, d, source)
	if err != nil {
		restoreHTTPError(w, err)
		return
	}
	if err = app.checkRestoreWorkSpace(source); err != nil {
		restoreHTTPError(w, err)
		return
	}
	tokenBytes := make([]byte, 32)
	if _, err = rand.Read(tokenBytes); err != nil {
		restoreHTTPError(w, restoreProblem("restore_confirmation_failed", "无法生成还原确认，请重试。", 503))
		return
	}
	token := hex.EncodeToString(tokenBytes)
	expires := app.nowTime().Add(restorePreviewLifetime)
	preview := restorePreview{Selection: selection, Identity: source.Source.Identity, Fingerprint: source.Source.Fingerprint, TreeVersion: source.TreeVersion, Version: source.Version, TargetName: d.Name, TargetVersion: version, Encrypted: source.Encrypted, Bytes: source.Bytes, ExpiresAt: expires}
	app.restoreSubmitMu.Lock()
	if app.restorePreviews == nil {
		app.restorePreviews = make(map[string]restorePreview)
	}
	for key, p := range app.restorePreviews {
		if !app.nowTime().Before(p.ExpiresAt) {
			delete(app.restorePreviews, key)
		}
	}
	if len(app.restorePreviews) >= 128 {
		app.restoreSubmitMu.Unlock()
		restoreHTTPError(w, restoreProblem("restore_preview_busy", "未提交的还原确认过多，请稍后重试。", 429))
		return
	}
	app.restorePreviews[indexDigest(token)] = preview
	app.restoreSubmitMu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"confirmation": token, "transport": selection.Transport, "space": space, "encrypted": source.Encrypted, "sourceVersion": source.Version, "targetVersion": version, "expiresAt": expires})
}
func (app *application) handleRestoreStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Confirmation   string `json:"confirmation"`
		Confirm        bool   `json:"confirm"`
		Password       string `json:"password"`
		AcceptLowSpace bool   `json:"acceptLowSpace"`
	}
	if !restoreRequest(w, r, &body) {
		return
	}
	defer func() { body.Password = "" }()
	if !body.Confirm || len(body.Confirmation) != 64 {
		restoreHTTPError(w, restoreProblem("restore_confirmation_required", "请先检查条件并确认还原。", 400))
		return
	}
	if _, err := hex.DecodeString(body.Confirmation); err != nil {
		restoreHTTPError(w, restoreProblem("restore_confirmation_required", "请重新检查还原条件。", 400))
		return
	}
	if len(body.Password) > 255 || !utf8.ValidString(body.Password) || strings.IndexFunc(body.Password, unicode.IsControl) >= 0 {
		restoreHTTPError(w, restoreProblem("restore_password_invalid", "备份密码不能超过 255 个 UTF-8 字节，也不能包含控制字符。", 400))
		return
	}
	store, err := app.restoreStore()
	if err != nil {
		restoreHTTPError(w, err)
		return
	}
	app.restoreSubmitMu.Lock()
	defer app.restoreSubmitMu.Unlock()
	key := indexDigest(body.Confirmation)
	if task, ok := store.byConfirmation(key); ok {
		writeJSON(w, 200, store.view(task))
		return
	}
	preview, ok := app.restorePreviews[key]
	if !ok || !app.nowTime().Before(preview.ExpiresAt) {
		restoreHTTPError(w, restoreProblem("restore_confirmation_expired", "还原确认已过期，请重新检查并确认。", 409))
		return
	}
	if preview.Encrypted && body.Password == "" {
		restoreHTTPError(w, restoreProblem("restore_password_required", "请输入这份备份的苹果备份密码，再重新检查。", 422))
		return
	}
	d, release, err := app.acquireRestoreSelection(preview.Selection)
	if err != nil {
		restoreHTTPError(w, err)
		return
	}
	handedOff := false
	defer func() {
		if !handedOff {
			release()
		}
	}()
	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()
	source, err := app.resolveRestoreSource(ctx, preview.Selection.SourceDeviceID, preview.Selection.BackupID)
	if err != nil {
		restoreHTTPError(w, err)
		return
	}
	defer func() {
		if !handedOff {
			source.Release()
		}
	}()
	if source.Source.Identity != preview.Identity || source.Source.Fingerprint != preview.Fingerprint || source.TreeVersion != preview.TreeVersion || source.Version != preview.Version || source.Encrypted != preview.Encrypted || source.Bytes != preview.Bytes || d.Name != preview.TargetName {
		restoreHTTPError(w, restoreProblem("restore_selection_changed", "备份来源或目标已变化，请重新核对并检查。", 409))
		return
	}
	version, space, err := app.checkRestoreTarget(ctx, d, source)
	if err != nil {
		restoreHTTPError(w, err)
		return
	}
	if version != preview.TargetVersion {
		restoreHTTPError(w, restoreProblem("restore_selection_changed", "目标系统版本已变化，请重新检查还原条件。", 409))
		return
	}
	if space.Status == "low" && !body.AcceptLowSpace {
		restoreHTTPError(w, restoreProblem("restore_low_space", "目标剩余空间不足，请重新检查并确认是否仍然还原。", 409))
		return
	}
	if err = app.checkRestoreWorkSpace(source); err != nil {
		restoreHTTPError(w, err)
		return
	}
	if err = app.rootCtx.Err(); err != nil {
		restoreHTTPError(w, err)
		return
	}
	idBytes := make([]byte, 16)
	if _, err = rand.Read(idBytes); err != nil {
		restoreHTTPError(w, restoreProblem("restore_records_unavailable", "无法保存还原任务，请重试。", 503))
		return
	}
	now := app.nowTime()
	task := restoreTask{ID: "rst-" + hex.EncodeToString(idBytes), DeviceID: d.UDID, DeviceName: d.Name, SourceDeviceID: preview.Selection.SourceDeviceID, SourceDeviceName: source.DeviceName, BackupID: preview.Selection.BackupID, Transport: preview.Selection.Transport, State: "queued", Phase: "preparing", CreatedAt: now, UpdatedAt: now, TotalBytes: source.Bytes, Persistence: "saved"}
	if err = store.add(task, key); err != nil {
		restoreHTTPError(w, restoreProblem("restore_records_unavailable", "还原任务未能安全保存，未开始写入手机；请检查 NAS 数据目录。", 503))
		return
	}
	app.restoreWorkers.Add(1)
	handedOff = true
	app.mu.Lock()
	app.restoreTargets[d.UDID] = true
	app.mu.Unlock()
	go func(password string) {
		defer app.restoreWorkers.Done()
		defer func() {
			app.mu.Lock()
			delete(app.restoreTargets, d.UDID)
			app.mu.Unlock()
		}()
		defer release()
		defer source.Release()
		app.closeUSBDiscoveryForRestore()
		app.runRestoreTask(store, task, d, source, password, body.AcceptLowSpace)
	}(body.Password)
	delete(app.restorePreviews, key)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 202, store.view(task))
}
func (app *application) handleRestoreTasks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(405)
		return
	}
	store, err := app.restoreStore()
	if err != nil && (store == nil || len(store.list()) == 0) {
		restoreHTTPError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"items": store.views(), "recording_status": store.status()})
}
func (app *application) handleRestoreTask(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(405)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/restore-task/")
	if !restoreTaskIDPattern.MatchString(id) {
		w.WriteHeader(404)
		return
	}
	store, err := app.restoreStore()
	if err != nil && (store == nil || len(store.list()) == 0) {
		restoreHTTPError(w, err)
		return
	}
	task, ok := store.get(id)
	if !ok {
		w.WriteHeader(404)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, store.view(task))
}
func (app *application) runRestoreTask(store *restoreTaskStore, task restoreTask, d *device, source *restoreSource, password string, acceptLowSpace bool) {
	failure := "restore_prepare_failed"
	succeeded := false
	defer func() {
		if recover() != nil {
			failure = "restore_internal_error"
		}
		now := app.nowTime()
		if previous, ok := store.get(task.ID); ok && now.Before(previous.UpdatedAt) {
			now = previous.UpdatedAt
		}
		task.UpdatedAt = now
		task.FinishedAt = &now
		task.State = "failed"
		task.ErrorCode = failure
		task.Phase = "finished"
		if succeeded {
			task.State = "succeeded"
			task.ErrorCode = ""
		} else if app.rootCtx.Err() != nil {
			task.State = "interrupted"
			task.ErrorCode = "restore_process_restarted"
		}
		if err := store.update(task); err != nil {
			log.Printf("还原任务终态记录未能保存：%s", task.ID)
		}
		app.broadcastStatus()
	}()
	advance := func(phase string) bool {
		task.State = "running"
		task.Phase = phase
		task.UpdatedAt = app.nowTime()
		if err := store.update(task); err != nil {
			failure = "restore_records_unavailable"
			return false
		}
		app.broadcastStatus()
		return true
	}
	if !advance("preparing") {
		return
	}
	// 同卷时工作副本只是硬链接；跨卷要整份复制，大备份会超过六小时，所以只在连续六小时没有进展时才放弃。
	ctx, cancel := withIdleDeadline(app.rootCtx, historyIOTimeout)
	defer cancel()
	// 不管成功、失败还是中断，结束时都删掉本次工作副本；后登记的先执行，所以在写终态之前。
	defer app.removeRestoreWork(task.ID)
	parent, err := app.newRestoreWork(task.ID)
	if err != nil {
		return
	}
	// 还原工具不原地改写工作目录里的文件（删除是移进保留区，新建用 O_EXCL），链接不会动到来源备份。
	report, err := backupstore.CopyTree(ctx, source.Source.Directory, filepath.Join(parent, task.SourceDeviceID), backupstore.CopyOptions{PreferLink: true, DestinationMode: 0755, SourceVersion: source.TreeVersion, Progress: func(p backupstore.CopyReport) {
		ctx.advance(p.Bytes + p.Files + p.ScannedFiles)
		store.progress(task.ID, p.Bytes, p.TotalBytes, p.Files, p.TotalFiles)
	}})
	task.DoneBytes, task.TotalBytes, task.DoneFiles, task.TotalFiles = report.Bytes, report.TotalBytes, report.Files, report.TotalFiles
	if err != nil {
		return
	}
	fingerprint, err := backupIndexSourceFingerprint(ctx, source.Source)
	if err != nil || fingerprint != source.Source.Fingerprint {
		failure = "restore_source_changed"
		return
	}
	if !advance("validating") {
		return
	}
	copySource, err := resolveBackupIndexSourceAt(ctx, task.SourceDeviceID, parent)
	if err != nil {
		failure = "restore_validation_failed"
		return
	}
	kind := "manifest"
	if source.Encrypted {
		kind = "quick"
	}
	check := app.plistLimit().runBackupCheck(ctx, copySource, kind, app.plistLimit().convertBackupBinaryPlist, app.manifestRows)
	if check.State != "passed" || check.Freshness != "current" {
		failure = "restore_validation_failed"
		return
	}
	targetVersion, space, err := app.checkRestoreTarget(ctx, d, source)
	if err != nil || !restoreVersionCompatible(source.Version, targetVersion) || space.Status == "capacity_insufficient" {
		failure = "restore_target_check_failed"
		return
	}
	if space.Status == "low" && !acceptLowSpace {
		failure = "restore_low_space"
		return
	}
	app.mu.RLock()
	current, cfg := app.devices[d.UDID], app.configs[d.UDID]
	ready := current != nil && current.IsOnline && !current.PresenceUnknown && current.Name == d.Name && isNetworkConnection(current.Connection) == isNetworkConnection(d.Connection) && cfg != nil && cfg.RestoreEnabled && app.deviceRemovalBlockedUnsafe(d.UDID) == nil
	app.mu.RUnlock()
	if !ready {
		failure = "restore_target_changed"
		return
	}
	if err := app.checkRestoreTool(ctx); err != nil {
		failure = "restore_tool_unavailable"
		return
	}
	if !advance("restoring") {
		return
	}
	defer app.holdUSBForRestore()()
	phoneCtx, cancelPhone := context.WithTimeout(app.rootCtx, restoreOpTimeout)
	defer cancelPhone()
	env := []string{"IOSBACKUP_RESTORE_PRESERVE=1", "IOSBK_RESTORE_TRANSFER=1"}
	if source.Encrypted {
		env = append(env, "BACKUP_PASSWORD="+password)
	}
	password = ""
	// 工具把手机报告的整体进度画在 stdout，把累计发给手机的文件字节数写在 stderr；
	// 只取这两个数，文件名不进任务状态和日志。
	watch := func(advanced func(line string) bool) (*io.PipeWriter, <-chan struct{}) {
		output, input := io.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = consumeBoundedLines(output, func(line string, _ bool) error {
				if advanced(line) {
					app.broadcastStatus()
				}
				return nil
			})
			_, _ = io.Copy(io.Discard, output)
		}()
		return input, done
	}
	progress, read := watch(func(line string) bool {
		update, ok := parseBackupProgressLine(line)
		return ok && update.OverallPercent != nil && store.phoneProgress(task.ID, *update.OverallPercent)
	})
	sent, counted := watch(func(line string) bool {
		transfer := parseBackupTransferLine(line)
		return transfer != nil && store.phoneSent(task.ID, transfer.SentBytes)
	})
	err = app.runIdeviceCmdStreamEnv(phoneCtx, cmdKindLong, d, env, cmdIdevicebackup2, progress, sent, "-s", task.SourceDeviceID, "restore", parent, "--system", "--settings")
	_ = progress.Close()
	_ = sent.Close()
	<-read
	<-counted
	for i := range env {
		env[i] = ""
	}
	if err != nil {
		failure = "restore_device_failed"
		if errors.Is(phoneCtx.Err(), context.DeadlineExceeded) {
			failure = "restore_timeout"
		}
		return
	}
	succeeded = true
}
func (app *application) newRestoreWork(id string) (string, error) {
	if !restoreTaskIDPattern.MatchString(id) {
		return "", errors.New("invalid restore task")
	}
	root, err := os.OpenRoot(app.paths.ConfigsRoot)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err = root.Mkdir("restore-work", 0755); err == nil {
		if err = chmodRestoreDirectory(root, "restore-work"); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := root.Lstat("restore-work")
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("unsafe restore work directory")
	}
	workRoot, err := root.OpenRoot("restore-work")
	if err != nil {
		return "", err
	}
	defer workRoot.Close()
	if err = workRoot.Mkdir(id, 0755); err != nil {
		return "", err
	}
	if err = chmodRestoreDirectory(workRoot, id); err != nil {
		return "", err
	}
	return filepath.Join(app.paths.ConfigsRoot, "restore-work", id), nil
}

// 只删本次任务自己的目录；链接到的来源备份文件还有原来的名字，不受影响。
func (app *application) removeRestoreWork(id string) {
	if !restoreTaskIDPattern.MatchString(id) {
		return
	}
	err := func() error {
		root, err := os.OpenRoot(app.paths.ConfigsRoot)
		if err != nil {
			return err
		}
		defer root.Close()
		info, err := root.Lstat("restore-work")
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || !info.IsDir() {
			return errors.New("unsafe restore work directory")
		}
		workRoot, err := root.OpenRoot("restore-work")
		if err != nil {
			return err
		}
		defer workRoot.Close()
		return workRoot.RemoveAll(id)
	}()
	if err != nil {
		log.Printf("还原工作副本未能删除：%s", id)
	}
}

var restoreWorkCapacity = backupstore.StorageCapacity

// 工作副本与备份在同一个卷时只建硬链接，不占数据空间；不在同一个卷只能整份复制，空间不够就不开始。
func (app *application) checkRestoreWorkSpace(source *restoreSource) error {
	from, err := os.Stat(source.Source.Directory)
	if err != nil {
		return err
	}
	to, err := os.Stat(app.paths.ConfigsRoot)
	if err != nil {
		return err
	}
	a, _ := from.Sys().(*syscall.Stat_t)
	b, _ := to.Sys().(*syscall.Stat_t)
	if a != nil && b != nil && a.Dev == b.Dev {
		return nil
	}
	free, err := restoreWorkCapacity(app.paths.ConfigsRoot)
	if err != nil {
		return err
	}
	need := uint64(source.Bytes) + 16<<20
	if free.BytesKnown && free.Bytes < need {
		return restoreProblem("restore_nas_space", "这份备份和默认备份目录不在同一个存储卷，还原前要在默认备份目录所在的卷临时放一份完整副本（约 "+humanSize(source.Bytes)+"），那里只剩 "+humanSize(int64(free.Bytes))+"。请先腾出空间再还原。", 422)
	}
	return nil
}
