package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"iphonebackup/internal/i18n"
	"iphonebackup/internal/wifidevice"
)

type pairingFailure struct {
	code, message string
}

type pairingAlertState struct {
	since    time.Time
	failures int
	notified bool
}

// 调用者持有 app.mu。只对到期自动备份的明确配对失效累计证据。
func (app *application) pairingNotificationUnsafe(d *device, state *deviceOperationState, now time.Time) *notificationMessage {
	alert := &state.pairingAlert
	config := app.configs[d.UDID]
	if config == nil || !config.AutoBackupEnabled || config.RemovedAt != nil {
		*alert = pairingAlertState{}
		return nil
	}
	if state.PairingState == pairingStateChecking {
		return nil
	}
	if state.PairingErrorCode != "pairing_required" {
		alert.since, alert.failures = time.Time{}, 0
		return nil
	}
	if alert.since.IsZero() {
		alert.since = now
	}
	if alert.failures < 3 {
		alert.failures++
	}
	if alert.notified || alert.failures < 3 || now.Sub(alert.since) < 5*time.Minute || app.backupInProgress[d.UDID] || app.sealingInProgress[d.UDID] {
		return nil
	}
	alert.notified = true
	name := d.Name
	if name == "" {
		name = config.Name
	}
	return &notificationMessage{
		Type: notificationSystemError, Level: notificationLevelWarning,
		EventCode:  "pairing_required",
		DeviceName: name, DeviceUDID: d.UDID,
	}
}

func (app *application) checkAutomaticBackupPairing(d *device) bool {
	release, err := app.beginConnectionTask(d)
	if err != nil {
		return false
	}
	defer release()
	epoch := app.connectionEpoch(d)
	state := app.attemptPairingInTask(d, app.pairingPublisher(d, true), false)
	app.mu.RLock()
	defer app.mu.RUnlock()
	current := app.devices[d.UDID]
	return state == pairingStatePaired && app.connectionEpochUnsafe(d) == epoch &&
		app.deviceOperationStates[d.UDID].PairingState == pairingStatePaired &&
		app.connectionAdmissionUnsafe(d) == nil && app.deviceRemovalBlockedUnsafe(d.UDID) == nil &&
		current != nil && current.IsOnline && !current.PresenceUnknown && current.Connection == d.Connection
}

// 校验失败不等于未配对；只有工具明确确认信任记录无效时才允许 USB pair。
func classifyPairingFailure(output []byte, err error, validating bool) pairingFailure {
	text := strings.ToLower(strings.TrimSpace(string(output)))
	if text == "" && err != nil {
		text = strings.ToLower(err.Error())
	}
	switch {
	case errors.Is(err, wifidevice.ErrPairing):
		return pairingFailure{"pairing_required", "缺少有效配对记录，请通过 USB 连接设备并确认信任。"}
	case errors.Is(err, wifidevice.ErrPeerIdentity), errors.Is(err, wifidevice.ErrDeviceID), errors.Is(err, wifidevice.ErrTLSRequired):
		return pairingFailure{"pair_validation_failed", "Wi-Fi 设备身份或加密连接校验失败，已停止连接，请通过 USB 核对设备。"}
	case strings.Contains(text, "no device found"):
		return pairingFailure{"device_unavailable", "当前连接中找不到设备，请确认设备连接后重试。"}
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(text, "timed out"), strings.Contains(text, "timeout"):
		return pairingFailure{"connection_timeout", "设备连接超时，请稍后重试。"}
	case strings.Contains(text, "passcode is set"):
		return pairingFailure{"device_locked", "设备已锁定。请解锁设备并输入锁屏密码，然后重试。"}
	case strings.Contains(text, "please accept the trust dialog"):
		return pairingFailure{"trust_required", "请在设备上点击“信任此电脑”并输入设备锁屏密码"}
	case strings.Contains(text, "denied the trust dialog"):
		return pairingFailure{"trust_denied", "设备拒绝了信任请求。请通过 USB 连接设备，解锁后重新确认信任。"}
	case strings.Contains(text, "pairing is not possible over this connection"):
		return pairingFailure{"pairing_not_supported", "当前连接不支持配对。如需重新配对，请通过 USB 连接设备并确认信任。"}
	case strings.Contains(text, "not paired"), strings.Contains(text, "invalid host id"), strings.Contains(text, "invalidhostid"):
		return pairingFailure{"pairing_required", "设备需要重新配对。请通过 USB 连接设备，解锁并确认“信任此电脑”。"}
	case strings.Contains(text, "could not connect"), strings.Contains(text, "connection refused"), strings.Contains(text, "connection reset"), errors.Is(err, errConnectionUnavailable), errors.Is(err, errConnectionRestarting):
		return pairingFailure{"connection_unavailable", "暂时无法连接设备，请检查连接状态后重试。"}
	}
	if validating {
		return pairingFailure{"pair_validation_failed", "暂时无法验证设备配对状态，请稍后重试或查看日志。"}
	}
	return pairingFailure{"pair_failed", "配对失败。请确认设备已解锁并保持 USB 连接，然后重试。"}
}

// pairDevice 的结果写入结构化状态，由 /api/events 发布，不因单次失败推送通知。
func (app *application) pairDevice(device *device) {
	release, err := app.beginConnectionTask(device)
	if err != nil {
		return
	}
	defer release()
	app.pairDeviceInTask(device)
}

// beginPairing 与媒体、备份及其他写操作在同一锁内互斥。调用方另持有连接任务引用。
// 只能在子进程退出后 release；断连/取消不能提前清除占用。
func (app *application) beginPairing(d *device) (func(), error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if !app.startupReadyUnsafe() {
		return nil, i18n.NewError(i18n.HistoryUnavailable, nil)
	}
	return app.pairingLeaseUnsafe(d)
}

// 只读校验不请求信任、不写配置，保护模式下也要能跑；互斥规则与 beginPairing 相同。
func (app *application) beginPairingValidation(d *device) (func(), error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.pairingLeaseUnsafe(d)
}

func (app *application) pairingLeaseUnsafe(d *device) (func(), error) {
	if d == nil || d.UDID == "" {
		return nil, errDeviceNotFound
	}
	if d.registration == nil {
		if err := app.deviceRemovalBlockedUnsafe(d.UDID); err != nil {
			return nil, err
		}
	} else if !app.registrationAttachmentCurrentUnsafe(d) {
		return nil, errDiscoveryRequired
	}
	if app.deviceRemovalBusyUnsafe(d.UDID) {
		return nil, errDeviceBusy
	}
	current := app.devices[d.UDID]
	if d.registration != nil {
		current = app.discoveryDevices[d.UDID]
	}
	if current == nil || !current.IsOnline || current.PresenceUnknown || current.Connection != d.Connection {
		return nil, errDeviceDisconnected
	}
	if err := app.connectionAdmissionUnsafe(d); err != nil {
		return nil, err
	}
	if app.pairingInProgress == nil {
		app.pairingInProgress = make(map[string]bool)
	}
	app.pairingInProgress[d.UDID] = true
	udid := d.UDID
	var once sync.Once
	return func() {
		once.Do(func() {
			app.mu.Lock()
			delete(app.pairingInProgress, udid)
			app.mu.Unlock()
		})
	}, nil
}

func (app *application) pairDeviceInTask(device *device) bool {
	app.mu.RLock()
	ready := app.startupReadyUnsafe()
	app.mu.RUnlock()
	if !ready {
		// 保护模式仅校验既有配对；成功后仍可读取设备信息，不派发信任重试。
		return app.attemptPairingAcquiredInTask(device, app.pairingStatePublisher(device), false) == pairingStatePaired
	}
	release, err := app.beginPairing(device)
	if err != nil {
		return false
	}
	return app.pairDeviceAcquiredInTask(device, release) == pairingStatePaired
}

// 路由同步取得租约后移交给此函数；在启动重试 goroutine 前完整释放本轮租约。
func (app *application) pairDeviceAcquiredInTask(device *device, release func()) string {
	setState := app.pairingStatePublisher(device)
	epoch := app.connectionEpoch(device)
	state := func() string {
		defer release()
		if !setState(device.UDID, pairingStateChecking, "", "") {
			return ""
		}
		return app.attemptPairingAcquiredInTask(device, setState, true)
	}()
	if state == pairingStateWaitingForTrust {
		go func() {
			end, err := app.beginConnectionTask(device)
			if err != nil {
				return
			}
			defer end()
			// 沿用本轮 publisher/epoch，不能让迟启动的重试覆盖较新的手动任务。
			app.retryPairAfterTrustInTask(device, epoch, setState, 10*time.Second, 6)
		}()
	}
	return state
}

// 一次校验/配对流程，供信任重试共用。只读自动备份不申请配对租约，允许已持有备份槽。
func (app *application) attemptPairingInTask(device *device, setState func(string, string, string, string) bool, allowPair bool) string {
	if allowPair {
		release, err := app.beginPairing(device)
		if err != nil {
			if errors.Is(err, errDeviceBusy) && setState(device.UDID, pairingStateFailed, "device_busy", "设备正在读取媒体或执行其他操作，请结束后重新配对。") {
				return pairingStateFailed
			}
			return ""
		}
		defer release()
		if !setState(device.UDID, pairingStateChecking, "", "") {
			return ""
		}
	}
	return app.attemptPairingAcquiredInTask(device, setState, allowPair)
}

// allowPair 为 true 时调用者必须持有租约；网络连接始终只校验。
func (app *application) attemptPairingAcquiredInTask(device *device, setState func(string, string, string, string) bool, allowPair bool) string {
	epoch := app.connectionEpoch(device)
	current := func() bool {
		if device.registration != nil {
			return app.registrationCurrent(device)
		}
		if !allowPair {
			return true
		}
		app.mu.RLock()
		defer app.mu.RUnlock()
		d := app.devices[device.UDID]
		return app.rootCtx.Err() == nil && !app.connectionClosed && app.connectionEpochUnsafe(device) == epoch &&
			d != nil && d.IsOnline && !d.PresenceUnknown && d.Connection == device.Connection &&
			app.deviceRemovalBlockedUnsafe(device.UDID) == nil
	}
	if !current() {
		return ""
	}
	output, err := app.runIdeviceCmd(app.rootCtx, cmdKindShort, device, cmdIdevicePair, "validate")
	if !current() {
		return ""
	}
	if err == nil {
		if !setState(device.UDID, pairingStatePaired, "", "") {
			return ""
		}
		return pairingStatePaired
	}
	if errors.Is(err, context.Canceled) || app.rootCtx.Err() != nil {
		return ""
	}
	failure := classifyPairingFailure(output, err, true)
	if !allowPair || device.Connection != connectionTypeDesc(connectTypeUSB) || failure.code != "pairing_required" {
		return app.publishPairingFailure(device, setState, failure, output, err, allowPair)
	}

	app.addInfoLog(device.UDID, "event=pairing.started transport=usb")
	output, err = app.runIdeviceCmd(app.rootCtx, cmdKindShort, device, cmdIdevicePair, "pair")
	if !current() || errors.Is(err, context.Canceled) || app.rootCtx.Err() != nil {
		return ""
	}
	if err != nil && !strings.Contains(strings.ToLower(string(output)), "already paired") {
		return app.publishPairingFailure(device, setState, classifyPairingFailure(output, err, false), output, err, allowPair)
	}

	// pair 成功或声称 already paired 都必须再 validate，不能提前清除错误。
	output, err = app.runIdeviceCmd(app.rootCtx, cmdKindShort, device, cmdIdevicePair, "validate")
	if !current() {
		return ""
	}
	if err != nil {
		if errors.Is(err, context.Canceled) || app.rootCtx.Err() != nil {
			return ""
		}
		return app.publishPairingFailure(device, setState, classifyPairingFailure(output, err, true), output, err, allowPair)
	}
	app.addInfoLog(device.UDID, "event=pairing.validated")
	if !setState(device.UDID, pairingStatePaired, "", "") {
		return ""
	}
	return pairingStatePaired
}

func (app *application) publishPairingFailure(device *device, setState func(string, string, string, string) bool, failure pairingFailure, output []byte, err error, allowPair bool) string {
	detail := strings.TrimSpace(string(output))
	if detail == "" && err != nil {
		detail = err.Error()
	}
	app.addWarnLog(device.UDID, fmt.Sprintf("event=pairing.check_failed code=%s detail=%s", failure.code, detail))
	state := pairingStateFailed
	if failure.code == "trust_required" {
		state = pairingStateWaitingForTrust
	}
	// 锁屏也可能来自首次或 pair 后的 validate；只允许显式 USB 流程等待解锁。
	// 重试仍从 validate 开始，锁屏本身不是可以直接执行 pair 的证据。
	if failure.code == "device_locked" && allowPair && device.Connection == connectTypeUSB {
		state = pairingStateWaitingForTrust
		failure.message = "设备已锁定。请解锁设备并输入锁屏密码，保持 USB 连接；解锁后将自动继续，请按提示确认信任。"
	}
	if !setState(device.UDID, state, failure.code, failure.message) {
		return ""
	}
	return state
}

func (app *application) retryPairAfterTrust(udid string) {
	app.retryPairAfterTrustWithSchedule(udid, 10*time.Second, 6)
}

func (app *application) retryPairAfterTrustWithSchedule(udid string, interval time.Duration, maxRetries int) {
	app.mu.RLock()
	device := cloneDevice(app.devices[udid])
	app.mu.RUnlock()
	if device == nil {
		return
	}
	release, err := app.beginConnectionTask(device)
	if err != nil {
		return
	}
	defer release()
	epoch := app.connectionEpoch(device)
	setState := app.pairingStatePublisher(device)
	app.retryPairAfterTrustInTask(device, epoch, setState, interval, maxRetries)
}

func (app *application) retryPairAfterTrustInTask(device *device, epoch uint64, setState func(string, string, string, string) bool, interval time.Duration, maxRetries int) {
	for i := 0; i < maxRetries; i++ {
		if !sleepOrDone(app.rootCtx, interval) || app.connectionEpoch(device) != epoch {
			return
		}
		if app.attemptPairingInTask(device, setState, true) != pairingStateWaitingForTrust {
			return
		}
	}
	setState(device.UDID, pairingStateFailed, "pair_timeout", "等待设备解锁或确认信任超时，请确认后重试")
}
