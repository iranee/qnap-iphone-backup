package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"iphonebackup/internal/i18n"
)

func validConnectionMode(mode string) bool {
	return mode == connectionModeAuto || mode == connectTypeUSB || mode == connectTypeNetwork
}

// An absent preference is the normal default, not a legacy mode alias.
func (cfg *backupConfig) connectionMode() string {
	if cfg == nil || cfg.ConnectionMode == "" {
		return connectionModeAuto
	}
	return cfg.ConnectionMode
}

// All policy reads and reservations share app.mu; socket names are not transports.
func (app *application) connectionModeAllowsUnsafe(udid, transport string) bool {
	mode := app.configs[udid].connectionMode()
	return mode == connectionModeAuto || mode == transport
}

func (app *application) connectionModeAdmissionUnsafe(d *device) error {
	if d == nil {
		return nil // Physical discovery remains global.
	}
	if d.registration != nil {
		if !app.registrationAttachmentCurrentUnsafe(d) {
			return errDiscoveryRequired
		}
		return nil // Fresh USB consent does not inherit a polluted connection mode.
	}
	if app.connectionModeChanging[d.UDID] {
		return errDeviceBusy
	}
	if !app.connectionModeAllowsUnsafe(d.UDID, d.Connection) {
		return i18n.NewError(i18n.ConnectionModeBlocked, nil)
	}
	return nil
}

// Reserve before acquiring the existing config/history mutation lease. Never wait
// for a device while holding configPersistMu: a finishing task may need to save.
func (app *application) reserveConnectionModeChange(udid string, directoryChanged bool) (func(), error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if err := app.deviceRemovalBlockedUnsafe(udid); err != nil {
		return nil, err
	}
	if app.connectionModeChanging[udid] || app.deviceRemovalBusyUnsafe(udid) || app.deviceConnectionTasks[udid] > 0 {
		return nil, errDeviceBusy
	}
	if app.connectionModeChanging == nil {
		app.connectionModeChanging = make(map[string]bool)
	}
	app.connectionModeChanging[udid] = true
	// Directory changes additionally use the existing index-aware lease.
	if !directoryChanged {
		app.backupInProgress[udid] = true
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			app.mu.Lock()
			delete(app.connectionModeChanging, udid)
			if !directoryChanged {
				delete(app.backupInProgress, udid)
			}
			app.mu.Unlock()
			app.broadcastStatus()
		})
	}, nil
}

// The config and selected presence are committed together, after successful I/O.
// No global process epoch or other device state changes on a preference edit.
func (app *application) selectConnectionModeUnsafe(udid string) {
	d := app.devices[udid]
	if d == nil {
		return
	}
	usb, network, valid := app.connectionListsUnsafe()
	selected := mergeDeviceLists(usb, network)[udid]
	app.invalidateLiveMediaUnsafe(udid)
	delete(app.devicePresenceMissingSince, udid)
	delete(app.deviceOfflineSince, udid)
	if selected != nil {
		d.Connection, d.IsOnline, d.PresenceUnknown = selected.Connection, true, false
		return
	}
	mode := app.configs[udid].connectionMode()
	if mode != connectionModeAuto {
		d.Connection = mode
	}
	backend := connectionUSB
	if isNetworkConnection(d.Connection) {
		backend = connectionWiFi
	}
	d.IsOnline, d.PresenceUnknown = false, !valid[backend]
}

// connectionAdmissionUnsafe 和重启占用在同一个 app.mu 边界内判定。
// 长流程必须在首个设备命令前进入，最后一个命令及收尾完成后释放。
func (app *application) connectionAdmissionUnsafe(d *device) error {
	if app.backupTransferUncertain {
		return errBackupTransferCommitUncertain
	}
	if app.connectionClosed || app.rootCtx.Err() != nil {
		return context.Canceled
	}
	if app.appUpdateSealed {
		return errAppUpdating
	}
	if app.connectionRecoveryActive {
		return errConnectionRestarting
	}
	for _, s := range app.connectionServices {
		if s.phase == "waiting_busy" {
			return errConnectionRestarting
		}
	}
	if d != nil {
		if d.registration == nil && !app.isDeviceRegisteredUnsafe(d.UDID) {
			return errDeviceNotRegistered
		}
		if err := app.connectionModeAdmissionUnsafe(d); err != nil {
			return err
		}
		backend := connectionUSB
		if isNetworkConnection(d.Connection) {
			backend = connectionWiFi
		}
		if d.PresenceUnknown || app.connectionUnavailableUnsafe(backend) {
			return errConnectionUnavailable
		}
	}
	return nil
}

func (app *application) beginConnectionTask(d *device) (func(), error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if err := app.connectionAdmissionUnsafe(d); err != nil {
		return nil, err
	}
	return app.retainConnectionTaskUnsafe(d), nil
}

func (app *application) retainConnectionTaskUnsafe(devices ...*device) func() {
	var d *device
	if len(devices) > 0 {
		d = devices[0]
	}
	return app.retainConnectionReferenceUnsafe(d, true)
}

// Commands already counted by beginConnectionCommand only add the per-device
// reference. Keep the existing global task count contract intact.
func (app *application) retainConnectionReferenceUnsafe(d *device, global bool) func() {
	udid := ""
	if d != nil {
		udid = d.UDID
	}
	if udid != "" {
		if app.deviceConnectionTasks == nil {
			app.deviceConnectionTasks = make(map[string]int)
		}
		app.deviceConnectionTasks[udid]++
	}
	if global {
		app.connectionTasks++
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			app.mu.Lock()
			if global {
				app.connectionTasks--
			}
			if udid != "" {
				app.deviceConnectionTasks[udid]--
				if app.deviceConnectionTasks[udid] == 0 {
					delete(app.deviceConnectionTasks, udid)
				}
			}
			app.mu.Unlock()
		})
	}
}

// 底层命令也计数，但不拒绝等待中的恢复：已准入的多命令任务需要能完成收尾。
// 普通后台工作在流程入口使用 beginConnectionTask，避免持续接纳造成恢复饥饿。
func (app *application) beginConnectionCommand() (func(), error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.connectionClosed || app.rootCtx.Err() != nil {
		return nil, context.Canceled
	}
	if app.connectionRecoveryActive {
		return nil, errConnectionRestarting
	}
	if app.usesNativeDevices() && app.connectionUnavailableUnsafe(connectionWiFi) {
		return nil, errConnectionUnavailable
	}
	return app.retainConnectionTaskUnsafe(), nil
}

func (app *application) connectionBusyUnsafe() bool {
	return app.connectionTasks > 0 || len(app.deviceConnectionTasks) > 0 || len(app.backupInProgress) > 0 || len(app.checkInProgress) > 0 || len(app.networkRegistrations) > 0 || len(app.activeDeviceCommands) > 0 || app.connectionFlights[0] != nil || app.connectionFlights[1] != nil
}

func (app *application) connectionTargets() []int {
	if app.usesUSBMuxd2WiFi() {
		return []int{connectionUSB}
	}
	return []int{connectionUSB, connectionWiFi}
}

func (app *application) reserveConnectionRecovery(targets []int, manual bool) error {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.connectionClosed || app.rootCtx.Err() != nil {
		return context.Canceled
	}
	if app.connectionRecoveryActive {
		return errConnectionRestarting
	}
	if app.connectionBusyUnsafe() {
		if !manual {
			for _, target := range targets {
				app.connectionServices[target].phase = "waiting_busy"
			}
		}
		return errDeviceBusy
	}
	if !manual {
		now := app.nowTime()
		for _, target := range targets {
			s := &app.connectionServices[target]
			if app.usesNativeDevices() && target == connectionUSB && app.connectionUnavailableUnsafe(connectionWiFi) {
				return errConnectionUnavailable
			}
			if !s.configRestart && (s.failures < 3 || s.code == "tool_unavailable" || now.Before(s.graceUntil) || now.Before(s.nextAttempt) || len(trimConnectionAttempts(s.attempts, now)) >= 3) {
				return errConnectionUnavailable
			}
		}
	}
	app.connectionRecoveryActive = true
	app.connectionRecoveryWorkers.Add(1)
	for _, target := range targets {
		app.connectionServices[target].phase = "restarting"
	}
	return nil
}

func trimConnectionAttempts(attempts []time.Time, now time.Time) []time.Time {
	first := 0
	for first < len(attempts) && !attempts[first].After(now.Add(-15*time.Minute)) {
		first++
	}
	return append([]time.Time(nil), attempts[first:]...)
}

func (app *application) dueConnectionRecovery(now time.Time) []int {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.connectionClosed || app.connectionRecoveryActive || app.rootCtx.Err() != nil {
		return nil
	}
	var targets []int
	for _, target := range app.connectionTargets() {
		// USB 查询也经过 netmuxd；先恢复依赖，避免把同一次故障消耗为两次重启。
		if app.usesNativeDevices() && target == connectionUSB && app.connectionUnavailableUnsafe(connectionWiFi) {
			continue
		}
		s := &app.connectionServices[target]
		s.attempts = trimConnectionAttempts(s.attempts, now)
		if s.configRestart {
			targets = append(targets, target)
			continue
		}
		if s.failures < 3 || s.code == "tool_unavailable" || now.Before(s.graceUntil) {
			continue
		}
		if len(s.attempts) >= 3 {
			s.phase = "manual_required"
			continue
		}
		if now.Before(s.nextAttempt) {
			s.phase = "backoff"
			continue
		}
		targets = append(targets, target)
	}
	return targets
}

func (app *application) connectionRecoveryLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			targets := app.dueConnectionRecovery(now)
			if len(targets) > 0 {
				if err := app.reserveConnectionRecovery(targets, false); err == nil {
					_ = app.executeConnectionRecovery(ctx, targets, false)
				}
			}
			app.broadcastStatus()
		}
	}
}

// Wi-Fi 地址修改只登记待处理请求，不能从保存配置路径直接停止进程。
func (app *application) queueNetworkServiceRestart() {
	if app.usesUSBMuxd2WiFi() {
		return
	}
	app.mu.Lock()
	app.connectionServices[connectionWiFi].configRestart = true
	if !app.connectionRecoveryActive {
		app.connectionServices[connectionWiFi].phase = "waiting_busy"
	}
	app.mu.Unlock()
	app.broadcastStatus()
}

func (app *application) executeConnectionRecovery(ctx context.Context, targets []int, manual bool) (retErr error) {
	defer app.connectionRecoveryWorkers.Done()
	defer func() {
		app.mu.Lock()
		app.connectionRecoveryActive = false
		app.mu.Unlock()
		app.broadcastStatus()
	}()
	app.broadcastStatus()
	for _, target := range targets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		app.mu.RLock()
		configRestart := app.connectionServices[target].configRestart
		app.mu.RUnlock()
		// 自动恢复先复核，忙期间服务自行恢复时不消耗额度。
		if !manual && !configRestart {
			result := app.scanConnection(ctx, target, true)
			if result.code == "tool_unavailable" {
				app.mu.Lock()
				app.connectionServices[target].phase = "manual_required"
				app.mu.Unlock()
				retErr = result.err
				continue
			}
			if result.err == nil {
				app.mu.Lock()
				app.connectionServices[target].phase = "idle"
				app.mu.Unlock()
				continue
			}
		}
		app.mu.Lock()
		s := &app.connectionServices[target]
		minimumGeneration := s.generation + 1
		s.configRestart = false
		if !manual {
			s.attempts = append(trimConnectionAttempts(s.attempts, app.nowTime()), app.nowTime())
		}
		app.mu.Unlock()
		app.addWarnLog("SYSTEM", fmt.Sprintf("event=connection.recovery_started backend=%d manual=%t", target, manual))
		var err error
		if target == connectionUSB {
			err = app.restartUSBMuxDProcess()
		} else {
			err = app.restartNetmuxdProcess()
		}
		if err == nil {
			verifyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err = app.verifyConnectionService(verifyCtx, target, minimumGeneration)
			cancel()
		}
		app.mu.Lock()
		s = &app.connectionServices[target]
		if err == nil {
			s.phase, s.code, s.failures = "idle", "", 0
			s.nextAttempt = time.Time{}
			app.requestConnectionRefreshUnsafe()
		} else {
			s.health, s.phase = "unhealthy", "backoff"
			if s.code != "tool_unavailable" {
				s.code = "recovery_failed"
			}
			if s.failures < 3 {
				s.failures = 3
			}
			delay := 30 * time.Second
			if s.backoff > 0 {
				delay = 2 * time.Minute
			}
			s.backoff++
			s.nextAttempt = app.nowTime().Add(delay)
			if len(s.attempts) >= 3 || s.code == "tool_unavailable" {
				s.phase = "manual_required"
			}
			retErr = err
		}
		app.mu.Unlock()
		if err != nil {
			app.addWarnLog("SYSTEM", fmt.Sprintf("event=connection.recovery_failed backend=%d", target))
		} else {
			app.addInfoLog("SYSTEM", fmt.Sprintf("event=connection.recovery_verified backend=%d", target))
		}
	}
	return retErr
}

func (app *application) verifyConnectionService(ctx context.Context, target int, minimumGeneration uint64) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		result := app.scanConnection(ctx, target, true)
		if result.err == nil {
			app.mu.RLock()
			current := result.generation >= minimumGeneration && result.generation == app.connectionServices[target].generation
			app.mu.RUnlock()
			if current {
				return nil
			}
		}
		if result.code == "tool_unavailable" {
			return result.err
		}
		if !sleepOrDone(ctx, 200*time.Millisecond) {
			return ctx.Err()
		}
	}
}

// Native USB 还依赖统一 netmuxd；不合并两个自有进程的监督和恢复额度。
func (app *application) connectionUnavailableUnsafe(logical int) bool {
	unavailable := func(s connectionService) bool {
		return (s.scan.sequence != 0 && (s.scan.err != nil || s.scan.generation != s.generation)) ||
			(app.usesNativeDevices() && (s.processUnavailable || (s.generation != 0 && s.scan.sequence == 0)))
	}
	return unavailable(app.connectionServices[app.connectionBackend(logical)]) ||
		(app.usesNativeDevices() && logical == connectionUSB && unavailable(app.connectionServices[connectionWiFi]))
}

func (app *application) connectionDependsOn(logical, target int) bool {
	return app.connectionBackend(logical) == target || (app.usesNativeDevices() && target == connectionWiFi)
}

// 观测代次覆盖物理启动/退出和 native USB 对 netmuxd 的依赖变化。
func (app *application) invalidateConnectionProcessUnsafe(target int) {
	if app.connectionDependsOn(connectionUSB, target) {
		for udid := range app.discoveryDevices {
			delete(app.discoveryDevices, udid)
			delete(app.deviceOperationStates, udid)
		}
	}
	for logical := range app.connectionServices {
		if app.connectionDependsOn(logical, target) && app.connectionBackend(logical) == logical {
			s := &app.connectionServices[logical]
			s.generation++
			s.healthySince = time.Time{}
			s.health = "unknown"
		}
	}
	app.connectionRevision++
	app.requestConnectionRefreshUnsafe()
	for udid, d := range app.devices {
		logical := connectionUSB
		if isNetworkConnection(d.Connection) {
			logical = connectionWiFi
		}
		if app.connectionDependsOn(logical, target) {
			d.PresenceUnknown = true
			delete(app.devicePresenceMissingSince, udid)
			delete(app.deviceOfflineSince, udid)
		}
		// 页面可能已切换为 USB，但在途 Wi-Fi 命令仍属于网络服务。
		if command := app.activeDeviceCommands[udid]; command != nil && command.connection == connectTypeNetwork && app.connectionDependsOn(connectionWiFi, target) {
			delete(app.deviceOfflineSince, udid)
		}
	}
}

// 独立于 supervisor 的生命周期编号，覆盖监督循环内部每次物理进程启动。
func (app *application) connectionProcessStarted(target int) {
	app.mu.Lock()
	defer app.mu.Unlock()
	app.invalidateConnectionProcessUnsafe(target)
	s := &app.connectionServices[target]
	s.processUnavailable = false
	s.graceUntil = app.nowTime().Add(connectionStartupGrace)
	s.failures = 0
}

// Wait 返回即失效，不能在监督退避期间继续宣称旧 USB 观测可用。
func (app *application) nativeMuxProcessStopped(name string) {
	if !app.usesNativeDevices() {
		return
	}
	target := connectionUSB
	if name == cmdNetmuxd {
		target = connectionWiFi
	} else if name != app.usbMuxProgram() {
		return
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	s := &app.connectionServices[target]
	if s.processUnavailable {
		return
	}
	app.invalidateConnectionProcessUnsafe(target)
	s.processUnavailable = true
	s.health, s.code = "unhealthy", "process_exited"
}

func (app *application) restartConnectionsSync(targets []int) error {
	app.muxRestartMu.Lock()
	defer app.muxRestartMu.Unlock()
	if err := app.reserveConnectionRecovery(targets, true); err != nil {
		return err
	}
	return app.executeConnectionRecovery(app.rootCtx, targets, true)
}

func (app *application) RestartUSBMuxD() error {
	return app.restartConnectionsSync([]int{connectionUSB})
}
func (app *application) RestartNetmuxd() {
	if app.usesUSBMuxd2WiFi() {
		return
	}
	if err := app.restartConnectionsSync([]int{connectionWiFi}); err != nil && !errors.Is(err, context.Canceled) {
		app.addWarnLog("SYSTEM", fmt.Sprintf("event=connection.recovery_failed error=%v", err))
	}
}

func (app *application) connectionEpochUnsafe(d *device) uint64 {
	if app.usesNativeDevices() {
		return app.connectionRevision
	}
	logical := connectionUSB
	if d != nil && isNetworkConnection(d.Connection) {
		logical = connectionWiFi
	}
	return app.connectionServices[app.connectionBackend(logical)].generation
}
func (app *application) connectionEpoch(d *device) uint64 {
	app.mu.RLock()
	defer app.mu.RUnlock()
	return app.connectionEpochUnsafe(d)
}
func (app *application) pairingStatePublisher(d *device) func(string, string, string, string) bool {
	if d.registration != nil {
		return app.registrationPublisher(d)
	}
	return app.pairingPublisher(d, false)
}

func (app *application) pairingPublisher(d *device, automatic bool) func(string, string, string, string) bool {
	app.mu.Lock()
	epoch := app.connectionEpochUnsafe(d)
	attachment := app.liveMediaGenerations[d.UDID]
	app.pairingCheckSequence++
	check := app.pairingCheckSequence
	state := app.deviceOperationStates[d.UDID]
	state.pairingCheck = check
	app.deviceOperationStates[d.UDID] = state
	app.mu.Unlock()
	return func(udid, stateCode, code, message string) bool {
		app.mu.Lock()
		current := app.devices[udid]
		state := app.deviceOperationStates[udid]
		if state.pairingCheck != check || app.connectionEpochUnsafe(d) != epoch || app.liveMediaGenerations[udid] != attachment || app.deviceRemovalBlockedUnsafe(udid) != nil ||
			(current != nil && (current.Connection != d.Connection || current.PresenceUnknown)) ||
			(automatic && (current == nil || !current.IsOnline || app.connectionAdmissionUnsafe(current) != nil)) {
			app.mu.Unlock()
			return false
		}
		state.PairingState = stateCode
		if stateCode == pairingStatePaired {
			state.pairingAlert = pairingAlertState{}
		}
		if stateCode != pairingStateChecking {
			state.PairingErrorCode, state.PairingError = code, message
		}
		var notification *notificationMessage
		if automatic {
			notification = app.pairingNotificationUnsafe(d, &state, app.nowTime())
		}
		app.deviceOperationStates[udid] = state
		app.mu.Unlock()
		if notification != nil {
			if manager := app.notificationManagerSnapshot(); manager != nil {
				manager.Send(notification)
			}
		}
		app.broadcastStatus()
		return true
	}
}

func (app *application) requestConnectionRefreshUnsafe() {
	app.connectionRefreshPending = true
	app.connectionRefreshRevision++
}

// 注册成功可能晚于恢复刷新；通过序号防止旧刷新吞掉新的配对请求。
func (app *application) requestConnectionRefresh() {
	app.mu.Lock()
	app.requestConnectionRefreshUnsafe()
	app.mu.Unlock()
}

// 完整恢复顺序为注册重放 -> 枚举 -> 配对。失败、换代或新请求保留待刷新状态。
func (app *application) refreshRecoveredConnections() {
	release, err := app.beginConnectionTask(nil)
	if err != nil {
		return
	}
	defer release()
	app.mu.RLock()
	epochs := [2]uint64{app.connectionServices[0].generation, app.connectionServices[1].generation}
	revision := app.connectionRefreshRevision
	app.mu.RUnlock()
	app.replayAddDevice()
	if err := app.RefreshDevices(); err != nil {
		return
	}
	app.mu.Lock()
	// 重放期间新注册也保留下一轮请求：随后枚举可能复用注册前启动的查询。
	if revision == app.connectionRefreshRevision && epochs == [2]uint64{app.connectionServices[0].generation, app.connectionServices[1].generation} {
		app.connectionRefreshPending = false
	}
	app.mu.Unlock()
}
