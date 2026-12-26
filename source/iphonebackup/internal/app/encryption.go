package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"iphonebackup/internal/i18n"
)

// RestoreOptions 恢复选项（映射 idevicebackup2 restore 的 --flag）。
type restoreOptions struct {
	System   bool `json:"system"`    // --system  恢复系统文件
	Settings bool `json:"settings"`  // --settings 恢复设备设置
	Reboot   bool `json:"reboot"`    // 由 UI 显式提交；false → --no-reboot
	Remove   bool `json:"remove"`    // --remove  移除未恢复项
	SkipApps bool `json:"skip_apps"` // --skip-apps 不重装 App
	Copy     bool `json:"copy"`      // --copy    恢复前复制备份目录
}

// acquireDeviceOp 校验设备可用并占用备份槽（防与自动备份/其它设备操作并发）。
// 返回设备副本、备份目录、释放函数。调用方务必 defer release()。
func (app *application) acquireDeviceOp(udid string) (device *device, dir string, release func(), err error) {
	app.mu.Lock()
	defer app.mu.Unlock()

	if err := app.deviceRemovalBlockedUnsafe(udid); err != nil {
		return nil, "", nil, err
	}
	if app.backupInProgress[udid] || app.sealingInProgress[udid] || app.pairingInProgress[udid] || app.checkInProgress[udid] || app.liveMediaReaders[udid] > 0 {
		return nil, "", nil, i18n.NewError(i18n.Busy, nil)
	}
	dev, ok := app.devices[udid]
	if !ok {
		return nil, "", nil, i18n.NewError(i18n.DeviceNotFound, nil)
	}
	if !dev.IsOnline {
		return nil, "", nil, i18n.NewError(i18n.DeviceOffline, nil)
	}

	if err := app.connectionAdmissionUnsafe(dev); err != nil {
		return nil, "", nil, err
	}
	dir = dirBackups
	if cfg, ok := app.configs[udid]; ok && cfg.BackupDirectory != "" {
		dir = cfg.BackupDirectory
	}

	app.backupInProgress[udid] = true
	devCopy := *dev
	release = func() {
		app.mu.Lock()
		delete(app.backupInProgress, udid)
		app.mu.Unlock()
	}
	return &devCopy, dir, release, nil
}

// SetBackupEncryption 开/关设备备份加密。密码经 env BACKUP_PASSWORD（绝不进 argv/日志）。
// 变更前保留版本化凭据；关闭成功后仅删除当前密码别名。
func (app *application) SetBackupEncryption(ctx context.Context, udid string, enable bool, password string) error {
	if password == "" {
		return i18n.NewError(i18n.EncryptionPasswordRequired, nil)
	}
	// 开启加密要存密码 → 必须有可用 secretStore（否则密码无处安全保存）
	if enable && (app.secretStore == nil || !app.secretStore.Available()) {
		return errEncryptionUnavailable
	}
	if err := app.checkDeviceSealingAdmission(ctx, udid, false, true); err != nil {
		return err
	}

	device, _, release, err := app.acquireDeviceOp(udid)
	if err != nil {
		return err
	}
	defer release()
	// 占住设备后再复核一次，挡住预检和占用之间插进来的备份。
	if err := app.checkDeviceSealingAdmission(ctx, udid, false, true); err != nil {
		return err
	}
	return app.setBackupEncryptionAcquired(ctx, device, udid, enable, password)
}

func (app *application) setBackupEncryptionAcquired(ctx context.Context, device *device, udid string, enable bool, password string) error {
	if enable && (app.secretStore == nil || !app.secretStore.Available()) {
		return errEncryptionUnavailable
	}
	state := "off"
	if enable {
		state = "on"
	}
	app.addWarnLog(udid, fmt.Sprintf("event=encryption.started state=%s", state))

	action, oldPW, newPW := "enable", "", password
	if !enable {
		action, oldPW, newPW = "disable", password, ""
	}
	generations := app.generationRegistry()
	changeID, err := generations.begin(udid, action, oldPW, newPW)
	if err != nil {
		return operationError(i18n.EncryptionFailed, err, "")
	}

	env := []string{"BACKUP_PASSWORD=" + password}
	out, err := app.runIdeviceCmdBoundedEnv(ctx, cmdKindLong, device, env, cmdIdevicebackup2, "encryption", state)
	if err != nil {
		app.reconcileUnstartedEncryption(udid, changeID, err)
		return operationError(i18n.EncryptionFailed, err, cleanBackupOutput(out))
	}

	// 手机已成功时，元数据失败保留此前写入的待核对意图和旧密码。
	if e := generations.finish(udid, changeID); e != nil {
		message := fmt.Sprintf("event=encryption.password_store_failed Encryption changed but local generation needs reconciliation error=%v", e)
		app.addErrorLog(udid, message)
		app.notifySystemEvent("encryption_password_store_failed", map[string]string{"device_name": device.Name, "diagnostics": message})
		return errNativeCredentialReconcile
	}
	app.addInfoLog(udid, fmt.Sprintf("event=encryption.completed state=%s", map[bool]string{true: "on", false: "off"}[enable]))
	return nil
}

// ChangeBackupPassword 修改设备备份密码。旧/新密码经 env（BACKUP_PASSWORD/BACKUP_PASSWORD_NEW），不进 argv。
func (app *application) ChangeBackupPassword(ctx context.Context, udid, oldPw, newPw string) error {
	if oldPw == "" || newPw == "" {
		return i18n.NewError(i18n.PasswordsRequired, nil)
	}
	if app.secretStore == nil || !app.secretStore.Available() {
		return errEncryptionUnavailable
	}
	if err := app.checkDeviceSealingAdmission(ctx, udid, false, true); err != nil {
		return err
	}

	device, _, release, err := app.acquireDeviceOp(udid)
	if err != nil {
		return err
	}
	defer release()
	// 占住设备后再复核一次，挡住预检和占用之间插进来的备份。
	if err := app.checkDeviceSealingAdmission(ctx, udid, false, true); err != nil {
		return err
	}
	return app.changeBackupPasswordAcquired(ctx, device, udid, oldPw, newPw)
}

func (app *application) changeBackupPasswordAcquired(ctx context.Context, device *device, udid, oldPw, newPw string) error {
	if app.secretStore == nil || !app.secretStore.Available() {
		return errEncryptionUnavailable
	}
	app.addWarnLog(udid, "event=encryption.password_change_started")
	generations := app.generationRegistry()
	changeID, err := generations.begin(udid, "change", oldPw, newPw)
	if err != nil {
		return operationError(i18n.PasswordChangeFailed, err, "")
	}
	env := []string{"BACKUP_PASSWORD=" + oldPw, "BACKUP_PASSWORD_NEW=" + newPw}
	out, err := app.runIdeviceCmdBoundedEnv(ctx, cmdKindLong, device, env, cmdIdevicebackup2, "changepw")
	if err != nil {
		app.reconcileUnstartedEncryption(udid, changeID, err)
		return operationError(i18n.PasswordChangeFailed, err, cleanBackupOutput(out))
	}

	if e := generations.finish(udid, changeID); e != nil {
		message := fmt.Sprintf("event=encryption.password_store_failed Password changed but new password could not be stored error=%v", e)
		app.addErrorLog(udid, message)
		app.notifySystemEvent("password_store_failed", map[string]string{"device_name": device.Name, "diagnostics": message})
		return errNativeCredentialReconcile
	}
	app.addInfoLog(udid, "event=encryption.password_changed")
	return nil
}

func (app *application) reconcileUnstartedEncryption(udid, changeID string, commandErr error) {
	var executableErr *exec.Error
	var pathErr *os.PathError
	if !errors.As(commandErr, &executableErr) && !(errors.As(commandErr, &pathErr) && pathErr.Op == "fork/exec") {
		return
	}
	if err := app.generationRegistry().cancelUnstarted(udid, changeID); err != nil {
		app.addErrorLog(udid, fmt.Sprintf("event=encryption.unstarted_reconcile_failed error=%v", err))
	}
}

// Restore 把备份恢复到设备（**破坏性**，长操作）。password 经 env（加密备份需要）。
// 注意：调用前必须已通过多重确认与 RestoreEnabled 检查（见 handleRestore）。
func (app *application) Restore(ctx context.Context, udid, password string, opts restoreOptions) error {
	device, dir, release, err := app.acquireDeviceOp(udid)
	if err != nil {
		return err
	}
	defer release()
	return app.restoreAcquired(ctx, device, udid, dir, password, opts)
}

func (app *application) restoreAcquired(ctx context.Context, device *device, udid, dir, password string, opts restoreOptions) error {
	restoreCtx, cancelRestore := context.WithTimeout(ctx, historyIOTimeout)
	defer cancelRestore()
	dir, cleanupSource, err := app.prepareHistoryRestore(restoreCtx, udid, dir)
	if err != nil {
		return err
	}
	defer cleanupSource()
	// 六小时上限仅约束本地准备，设备恢复继续沿用调用方的取消与截止时间。
	restoreCtx, releaseWriter, err := app.historyWorkWriterContext(ctx, udid, dir)
	if err != nil {
		return err
	}
	defer releaseWriter()
	args := []string{"restore", dir}
	if opts.System {
		args = append(args, "--system")
	}
	if opts.Settings {
		args = append(args, "--settings")
	}
	if !opts.Reboot {
		args = append(args, "--no-reboot")
	}
	if opts.Remove {
		args = append(args, "--remove")
	}
	if opts.SkipApps {
		args = append(args, "--skip-apps")
	}
	if opts.Copy {
		args = append(args, "--copy")
	}

	var env []string
	if password != "" {
		env = append(env, "BACKUP_PASSWORD="+password)
	}

	app.addWarnLog(udid, fmt.Sprintf("event=restore.started Destructive restore directory=%s system=%v settings=%v reboot=%v",
		dir, opts.System, opts.Settings, opts.Reboot))
	out, err := app.runIdeviceCmdBoundedEnv(restoreCtx, cmdKindLong, device, env, cmdIdevicebackup2, args...)
	if err != nil {
		return operationError(i18n.RestoreFailed, err, cleanBackupOutput(out))
	}
	app.addWarnLog(udid, "event=restore.completed")
	return nil
}

// 专用操作状态不混入持久化备份任务：这些操作没有备份点或进度事件。
// 重启或记录被淘汰后查询返回 404（结果未知），绝不推断成功。
const nativeOperationLimit = 128

var errNativeCredentialReconcile = errors.New("device changed but credential generation requires reconciliation")

// 让具体操作给出自己的失败码；优先于 context 与通用映射。
type nativeOperationFailure struct {
	code string
	err  error
}

func (e *nativeOperationFailure) Error() string { return e.code + ": " + e.err.Error() }
func (e *nativeOperationFailure) Unwrap() error { return e.err }

type nativeOperation struct {
	ID          string     `json:"operation_id"`
	UDID        string     `json:"udid"`
	Kind        string     `json:"kind"`
	State       string     `json:"state"`
	StartedAt   time.Time  `json:"started_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	ErrorCode   string     `json:"error_code,omitempty"`
}

// 调用前须同步取得现有设备/本地备份槽。失败与容量耗尽也必须释放。
func (app *application) startNativeOperation(w http.ResponseWriter, udid, kind string, timeout time.Duration, release func(), run func(context.Context) error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		release()
		writeError(w, http.StatusServiceUnavailable, i18n.OperationFailed)
		return
	}
	op := nativeOperation{ID: "op-" + hex.EncodeToString(raw[:]), UDID: udid, Kind: kind, State: "running", StartedAt: app.nowTime().UTC()}
	app.mu.Lock()
	if app.nativeOperations == nil {
		app.nativeOperations = make(map[string]nativeOperation)
	}
	if len(app.nativeOperations) >= nativeOperationLimit {
		oldest := ""
		for id, item := range app.nativeOperations {
			if item.CompletedAt != nil && (oldest == "" || item.StartedAt.Before(app.nativeOperations[oldest].StartedAt)) {
				oldest = id
			}
		}
		if oldest != "" {
			delete(app.nativeOperations, oldest)
		}
	}
	if len(app.nativeOperations) >= nativeOperationLimit {
		app.mu.Unlock()
		release()
		writeError(w, http.StatusServiceUnavailable, i18n.Busy)
		return
	}
	app.nativeOperations[op.ID] = op
	app.mu.Unlock()
	accepted := op
	go func() {
		ctx, cancel := context.WithTimeout(app.rootCtx, timeout)
		defer cancel()
		var operationErr error
		defer func() {
			if recover() != nil {
				operationErr = errors.New("operation panicked")
			}
			// 不把工具输出、错误参数、路径或密码复制到记录/日志。
			release()
			op.State = "succeeded"
			if operationErr != nil {
				op.State, op.ErrorCode = "failed", "operation_failed"
				var failure *nativeOperationFailure
				switch {
				case errors.As(operationErr, &failure):
					op.ErrorCode = failure.code
				case errors.Is(operationErr, context.DeadlineExceeded):
					op.ErrorCode = "operation_timeout"
				case errors.Is(operationErr, context.Canceled):
					op.ErrorCode = "operation_interrupted"
				case errors.Is(operationErr, errNativeCredentialReconcile):
					op.ErrorCode = "credential_reconciliation_required"
				default:
					var translated *i18n.Error
					if errors.As(operationErr, &translated) {
						op.ErrorCode = translated.Code
					}
				}
			}
			completed := app.nowTime().UTC()
			op.CompletedAt = &completed
			app.mu.Lock()
			app.nativeOperations[op.ID] = op
			app.mu.Unlock()
		}()
		operationErr = run(ctx)
	}()
	// 独立副本，避免 goroutine 完成同时编码响应造成数据竞争。
	writeJSON(w, http.StatusAccepted, accepted)
}

func (app *application) handleNativeOperation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/native-operation/")
	app.mu.RLock()
	op, ok := app.nativeOperations[id]
	app.mu.RUnlock()
	if !ok || r.URL.Query().Get("udid") != op.UDID {
		writeError(w, http.StatusNotFound, i18n.NotFound)
		return
	}
	writeJSON(w, http.StatusOK, op)
}
