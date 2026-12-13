package app

import (
	"context"
	"strconv"
	"strings"

	"iphonebackup/internal/i18n"
)

// knownName 只返回已保存或成功读取的名称，供配置持久化使用。
func (d *device) knownName() string {
	if d.nameIsFallback {
		return ""
	}
	return d.Name
}

// applyNameFallback 保留已知名称，其次使用配置中的名称，最后才显示 UDID。
func (d *device) applyNameFallback(savedName string) {
	if d.knownName() != "" {
		return
	}
	d.Name = savedName
	d.nameIsFallback = savedName == ""
	if d.nameIsFallback {
		d.Name = d.UDID
	}
}

// loadPairedDevices restores registered offline cards, independently of plist files.
// Caller holds app.mu. A saved model must not be replaced with a generic iPhone.
func (app *application) loadPairedDevices() map[string]*device {
	pairedDevices := make(map[string]*device)
	for udid, config := range app.configs {
		if !app.isDeviceRegisteredUnsafe(udid) || app.deviceRemovalPending[udid] {
			continue
		}
		d := restoredOfflineDevice(*config)
		d.Connection = "offline"
		d.applyNameFallback("")
		if d.DeviceType == "" {
			d.DeviceType = "iPhone"
		}
		pairedDevices[udid] = d
	}
	return pairedDevices
}

func connectionTypeDesc(connection string) string {
	switch connection {
	case connectTypeUSB:
		return connectTypeUSB
	case connectTypeNetwork:
		return connectTypeNetwork
	default:
		return "unknown"
	}
}

// connTypeFromDesc 保留内部调用名；连接值现在始终是机器码，不解析展示文案。
func connTypeFromDesc(desc string) string {
	if desc == connectTypeNetwork {
		return connectTypeNetwork
	}
	return connectTypeUSB
}

func isNetworkConnection(connectionDesc string) bool {
	return connectionDesc == connectTypeNetwork
}

// RefreshDevices 刷新设备列表
func (app *application) RefreshDevices() error {
	release, err := app.beginConnectionTask(nil)
	if err != nil {
		return err
	}
	defer release()
	app.mu.Lock()
	if len(app.backupInProgress) > 0 {
		app.mu.Unlock()
		return i18n.NewError(i18n.Busy, nil)
	}
	app.deviceRefreshGeneration++
	generation := app.deviceRefreshGeneration
	for udid, d := range app.loadPairedDevices() {
		if app.isDeviceRemovedUnsafe(udid) || app.deviceRemovalPending[udid] {
			continue
		}
		if app.devices[udid] == nil {
			app.devices[udid] = d
		}
	}
	app.mu.Unlock()
	app.scanConnections(app.rootCtx)
	app.mu.RLock()
	var queue []device
	for _, d := range app.devices {
		if d.IsOnline && !d.PresenceUnknown {
			queue = append(queue, *d)
		}
	}
	app.mu.RUnlock()
	for _, d := range queue {
		app.pairDeviceAndUpdateInfoInTask(d, generation)
	}
	app.mu.RLock()
	_, _, valid := app.connectionListsUnsafe()
	app.mu.RUnlock()
	if !valid[0] || !valid[1] {
		return errConnectionUnavailable
	}
	return nil
}

// pairDeviceAndUpdateInfo 检查并配对设备，成功后更新设备信息和配置
func (app *application) pairDeviceAndUpdateInfo(device device, generation uint64) {
	release, err := app.beginConnectionTask(&device)
	if err != nil {
		return
	}
	defer release()
	app.pairDeviceAndUpdateInfoInTask(device, generation)
}

func (app *application) pairDeviceAndUpdateInfoInTask(device device, generation uint64) {
	epoch := app.connectionEpoch(&device)
	app.mu.RLock()
	attachment := app.liveMediaGenerations[device.UDID]
	blocked := app.deviceRemovalBlockedUnsafe(device.UDID) != nil
	app.mu.RUnlock()
	if blocked {
		return
	}
	// Read-only validation still respects media/writer exclusion.
	release, err := app.beginPairingValidation(&device)
	if err != nil {
		return
	}
	// Background refresh only validates registered devices; it never requests trust.
	state := app.attemptPairingAcquiredInTask(&device, app.pairingStatePublisher(&device), false)
	// 读取详情不需要占用：占着会让这几秒里的 Wi-Fi 设置、备份等操作被判成设备忙。
	release()
	if state != pairingStatePaired {
		return
	}

	// Read details only after real validation, never after merely acquiring a lease.
	nameRead := app.getDeviceInfoInTask(&device)

	// 更新配置中的设备名称
	var needSaveConfig, directoryChanged bool
	app.mu.Lock()
	if app.liveMediaGenerations[device.UDID] != attachment || !app.isDeviceRegisteredUnsafe(device.UDID) {
		app.mu.Unlock()
		return
	}
	if app.deviceRefreshGeneration == generation && app.connectionEpochUnsafe(&device) == epoch {
		if current, exists := app.devices[device.UDID]; exists && current.Connection == device.Connection {
			current.Name = device.Name
			current.nameIsFallback = device.nameIsFallback
			current.DeviceType = device.DeviceType
			current.BatteryLevel = device.BatteryLevel
			current.IsCharging = device.IsCharging
			current.BatteryKnown = device.BatteryKnown
			current.ChargingKnown = device.ChargingKnown
			if current.wifiSetupRevision != device.wifiSetupRevision {
				device.Details.WiFiEnabled = current.Details.WiFiEnabled
			}
			current.Details = device.Details
		}
	}
	if config, exists := app.configs[device.UDID]; exists && app.startupReadyUnsafe() &&
		app.deviceRefreshGeneration == generation && app.connectionEpochUnsafe(&device) == epoch &&
		config.RemovedAt == nil &&
		!app.deviceRemovalPending[device.UDID] {
		if name := device.knownName(); nameRead && name != "" {
			if config.Name != name {
				config.Name = name
				needSaveConfig = true
			}
			if app.settleDefaultDirectoryUnsafe(config, name) {
				needSaveConfig, directoryChanged = true, true
			}
		}
		if device.DeviceType != "" && device.DeviceType != "iPhone" && config.DeviceType != device.DeviceType {
			config.DeviceType = device.DeviceType
			needSaveConfig = true
		}
	}
	app.mu.Unlock()

	// 在锁外保存配置和记录日志
	if needSaveConfig {
		app.saveConfigs()
		app.addLog("SYSTEM", "event=device.info_updated")
	}
	if directoryChanged {
		app.invalidateBackupIndexDevice(device.UDID)
	}
}

func (app *application) setPairingState(udid, stateCode, errorCode, message string) {
	app.mu.Lock()
	state := app.deviceOperationStates[udid]
	app.pairingCheckSequence++
	state.pairingCheck = app.pairingCheckSequence
	state.PairingState = stateCode
	if stateCode == pairingStatePaired {
		state.pairingAlert = pairingAlertState{}
	}
	if stateCode != pairingStateChecking {
		state.PairingErrorCode = errorCode
		state.PairingError = message
	}
	app.deviceOperationStates[udid] = state
	app.mu.Unlock()
	app.broadcastStatus()
}

// getDeviceInfo 获取设备详细信息（通过 runIdeviceCmd，自动注入 socket 和 -n）
func (app *application) getDeviceInfo(device *device) {
	release, err := app.beginConnectionTask(device)
	if err != nil {
		device.Details = deviceDetails{}
		device.BatteryKnown, device.ChargingKnown = false, false
		return
	}
	defer release()
	app.getDeviceInfoInTask(device)
}

// 返回本次是否成功读取非空名称，避免把旧缓存当作本次查询结果持久化。
func (app *application) getDeviceInfoInTask(device *device) bool {
	app.mu.Lock()
	if !app.isDeviceRegisteredUnsafe(device.UDID) {
		app.mu.Unlock()
		return false
	}
	if err := app.connectionModeAdmissionUnsafe(device); err != nil {
		app.mu.Unlock()
		return false
	}
	// 还原写入期间不向这台手机发查询；调用方手里的旧数值原样保留。
	if app.restoreTargets[device.UDID] {
		app.mu.Unlock()
		return false
	}
	release := app.retainConnectionReferenceUnsafe(device, false)
	app.mu.Unlock()
	defer release()
	var nameRead bool
	// 旧数值保留以兼容既有调度逻辑；本轮失败/缺失必须清除 known，不能当作实测零值。
	device.BatteryKnown, device.ChargingKnown = false, false
	// 获取设备名称（短命令）
	if output, err := app.runIdeviceCmd(app.rootCtx, cmdKindShort, device, cmdIdeviceInfo, "-k", "DeviceName"); err == nil {
		deviceName := strings.TrimSpace(string(output))
		if deviceName != "" {
			if deviceName != device.Name {
				app.addDebugLog("SYSTEM", "event=device.name_read")
			}
			device.Name = deviceName
			device.nameIsFallback = false
			nameRead = true
		} else {
			app.addDebugLog("SYSTEM", "event=device.name_empty")
		}
	} else {
		app.addWarnLog("SYSTEM", "event=device.name_read_failed")
	}

	// root 替代 ProductType 单字段查询，同时提供本轮设备详情。
	root := app.readDeviceInfoPlist(device, "")
	if productType := deviceDetailString(root, "ProductType"); productType != "" {
		device.DeviceType = productType
	}
	device.Details = app.readDeviceDetailsInTask(device, root)

	app.readDevicePower(app.rootCtx, device)

	// 默认值
	app.mu.RLock()
	var savedName string
	if config := app.configs[device.UDID]; config != nil {
		savedName = config.Name
		if (device.DeviceType == "" || device.DeviceType == "iPhone") && config.DeviceType != "" {
			device.DeviceType = config.DeviceType
		}
	}
	app.mu.RUnlock()
	device.applyNameFallback(savedName)
	if device.DeviceType == "" {
		device.DeviceType = "iPhone"
	}
	if device.Connection == "" {
		device.Connection = "unknown"
	}
	return nameRead
}

// readDevicePower 读取电量和电源状态；读到才写入并置 known，读不到的项不改。
func (app *application) readDevicePower(ctx context.Context, device *device) {
	if output, err := app.runIdeviceCmd(ctx, cmdKindShort, device, cmdIdeviceInfo, "-q", "com.apple.mobile.battery", "-k", "BatteryCurrentCapacity"); err == nil {
		if level, err := strconv.Atoi(strings.TrimSpace(string(output))); err == nil && level >= 0 && level <= 100 {
			device.BatteryLevel = level
			device.BatteryKnown = true
		}
	}
	if output, err := app.runIdeviceCmd(ctx, cmdKindShort, device, cmdIdeviceInfo, "-q", "com.apple.mobile.battery", "-k", "ExternalConnected"); err == nil {
		switch strings.TrimSpace(string(output)) {
		case "true":
			device.IsCharging, device.ChargingKnown = true, true
		case "false":
			device.IsCharging, device.ChargingKnown = false, true
		}
	}
}

// refreshDevicePower 现读一次电量和电源状态并回写。明细轮询每 30 秒才刷新一次，
// 刚插上电源时缓存还是旧值；读不到的项保留原值。
func (app *application) refreshDevicePower(ctx context.Context, udid string) {
	app.mu.RLock()
	current := cloneDevice(app.devices[udid])
	app.mu.RUnlock()
	if current == nil || !current.IsOnline {
		return
	}
	epoch := app.connectionEpoch(current)
	releaseTask, err := app.beginConnectionTask(current)
	if err != nil {
		return
	}
	defer releaseTask()
	app.mu.Lock()
	if !app.isDeviceRegisteredUnsafe(udid) || app.connectionModeAdmissionUnsafe(current) != nil {
		app.mu.Unlock()
		return
	}
	releaseReference := app.retainConnectionReferenceUnsafe(current, false)
	app.mu.Unlock()
	defer releaseReference()

	fresh := cloneDevice(current)
	fresh.BatteryKnown, fresh.ChargingKnown = false, false
	app.readDevicePower(ctx, fresh)

	app.mu.Lock()
	defer app.mu.Unlock()
	d := app.devices[udid]
	if d == nil || !d.IsOnline || d.PresenceUnknown || d.Connection != current.Connection || app.connectionEpochUnsafe(d) != epoch {
		return
	}
	if fresh.BatteryKnown {
		d.BatteryLevel, d.BatteryKnown = fresh.BatteryLevel, true
	}
	if fresh.ChargingKnown {
		d.IsCharging, d.ChargingKnown = fresh.IsCharging, true
	}
}

// manualBackupPowerBlock 返回手动备份被电量拦下的原因码，""=放行。
// 手动备份不看自动备份的条件，只看自己的最低电量；读不到的状态不拦，
// 确知接着电源时也不拦，电量只会往上走。
func manualBackupPowerBlock(d *device, minBattery int) string {
	if d.ChargingKnown && d.IsCharging {
		return ""
	}
	if d.BatteryKnown && d.BatteryLevel < minBattery {
		return "low_battery"
	}
	return ""
}

func (app *application) RefreshDevicesStatus() {
	app.refreshPresence()
	app.refreshDetails()
}
