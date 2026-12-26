package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"iphonebackup/internal/i18n"
)

var (
	errDeviceNotFound       = errors.New("device not found")
	errDeviceBusy           = errors.New("device is busy")
	errDeviceRemoved        = errors.New("device removed")
	errDeviceRemovalPending = errors.New("device removal in progress")
)

// isDeviceRemovedUnsafe 仅可在持有 app.mu 的情况下调用。
func (app *application) isDeviceRemovedUnsafe(udid string) bool {
	config := app.configs[udid]
	return config != nil && config.RemovedAt != nil
}

// deviceRemovalBlockedUnsafe 返回会阻止新设备操作的归档状态。
// 调用方必须已持有 app.mu。
func (app *application) deviceRemovalBlockedUnsafe(udid string) error {
	if app.backupTransferUncertain {
		return errBackupTransferCommitUncertain
	}
	if app.deviceRemovalPending[udid] {
		return errDeviceRemovalPending
	}
	if app.isDeviceRemovedUnsafe(udid) {
		return errDeviceRemoved
	}
	if !app.isDeviceRegisteredUnsafe(udid) {
		return errDeviceNotRegistered
	}
	return nil
}

// Local archives remain readable without granting access to a connected phone.
func (app *application) deviceArchiveBlockedUnsafe(udid string) error {
	if app.backupTransferUncertain {
		return errBackupTransferCommitUncertain
	}
	if app.deviceRemovalPending[udid] {
		return errDeviceRemovalPending
	}
	if app.isDeviceRemovedUnsafe(udid) {
		return errDeviceRemoved
	}
	return nil
}

func (app *application) deviceRemovalBlock(udid string) error {
	app.mu.RLock()
	defer app.mu.RUnlock()
	return app.deviceRemovalBlockedUnsafe(udid)
}

// deviceRemovalBusyUnsafe 判断是否已有设备任务占用该 UDID。
// 调用方必须已持有 app.mu。
func (app *application) deviceRemovalBusyUnsafe(udid string) bool {
	return app.backupInProgress[udid] || app.sealingInProgress[udid] || app.pairingInProgress[udid] || app.liveMediaReaders[udid] > 0 ||
		app.networkRegistrations[udid] ||
		app.checkInProgress[udid] ||
		app.activeDeviceCommands[udid] != nil
}

// deviceRemovalDataBusyUnsafe 只认真正读写设备数据的任务。
// 配对校验不写手机数据，不能挡住未配对设备的归档；配对发布另有 deviceRemovalBlockedUnsafe 守护。
func (app *application) deviceRemovalDataBusyUnsafe(udid string) bool {
	return app.backupInProgress[udid] || app.sealingInProgress[udid] || app.liveMediaReaders[udid] > 0 ||
		app.networkRegistrations[udid] ||
		app.checkInProgress[udid] ||
		app.activeDeviceCommands[udid] != nil
}

// removeDevice 将设备从活动视图归档。它不删除备份、配置、密码或配对记录。
// 配置必须先成功落盘，内存状态才会发布，避免重启后“设备重新出现”的半成功状态。
func (app *application) removeDevice(udid string) (time.Time, error) {
	if !udidPattern.MatchString(udid) {
		return time.Time{}, i18n.NewError(i18n.InvalidUDID, nil)
	}

	// 有待整理保存的备份时不让移除：已移除的设备不参与自动续做，也不能暂停、重试、丢弃，
	// 那份备份会一直停在原地。检查要读盘，放在取配置锁之前。已移除的设备重复移除不受影响，
	// 存储读不出也不拦，移除本身不动任何备份数据。
	app.mu.RLock()
	alreadyRemoved := app.isDeviceRemovedUnsafe(udid)
	app.mu.RUnlock()
	if !alreadyRemoved {
		if err := app.sealingPendingWorkAdmission(app.rootCtx, udid); err != nil {
			// 盘上有而后台还没接手时，顺手叫醒续做循环。
			app.sealingController().wake()
			return time.Time{}, err
		}
	}

	app.configPersistMu.Lock()
	defer app.configPersistMu.Unlock()

	app.mu.Lock()
	config := app.configs[udid]
	device := app.devices[udid]
	if config == nil && device == nil && app.discoveryDevices[udid] == nil {
		app.mu.Unlock()
		return time.Time{}, errDeviceNotFound
	}
	if config != nil && config.RemovedAt != nil {
		removedAt := *config.RemovedAt
		// An idempotent removal must still revoke a new discovery attempt for
		// this archived UDID; its old tombstone alone does not cancel consent.
		delete(app.discoveryDevices, udid)
		delete(app.deviceOperationStates, udid)
		app.mu.Unlock()
		app.broadcastStatus()
		return removedAt, nil
	}
	if app.deviceRemovalPending[udid] {
		app.mu.Unlock()
		return time.Time{}, errDeviceRemovalPending
	}
	if app.deviceRemovalDataBusyUnsafe(udid) {
		app.mu.Unlock()
		return time.Time{}, errDeviceBusy
	}
	// 这里持有 app.mu，只能直接读协调器字段，复核预检之后才出现的待整理保存。
	if app.sealing != nil && app.sealing.hasPendingOrActive(udid) {
		app.mu.Unlock()
		return time.Time{}, newHistoryAdmissionError(i18n.HistoryPendingWork, errHistoryPendingWork)
	}
	if app.deviceRemovalPending == nil {
		app.deviceRemovalPending = make(map[string]bool)
	}
	app.deviceRemovalPending[udid] = true
	// Revoke the attachment/publisher immediately, including in-flight pair retries.
	delete(app.discoveryDevices, udid)
	app.pairingCheckSequence++
	state := app.deviceOperationStates[udid]
	state.pairingCheck = app.pairingCheckSequence
	app.deviceOperationStates[udid] = state

	var candidate backupConfig
	if config != nil {
		candidate = *config
	} else {
		name := ""
		if device != nil {
			name = device.Name
		}
		candidate = *app.defaultBackupConfig(udid, name)
	}
	if device != nil {
		if candidate.Name == "" {
			candidate.Name = device.Name
		}
	}
	app.mu.Unlock()

	removedAt := app.nowTime()
	candidate.RemovedAt = &removedAt
	candidate.RegistrationState = registrationRevoked
	if err := app.configStore.Put(candidate); err != nil {
		app.mu.Lock()
		delete(app.deviceRemovalPending, udid)
		app.mu.Unlock()
		// 移除没成功，设备重新可用。续做循环在移除期间会跳过这台设备，这里叫醒它重新看一遍。
		app.sealingController().wake()
		return time.Time{}, fmt.Errorf("save device removal state: %w", err)
	}

	app.mu.Lock()
	app.configs[udid] = cloneBackupConfig(&candidate)
	app.invalidateLiveMediaUnsafe(udid)
	delete(app.devices, udid)
	delete(app.deviceOperationStates, udid)
	delete(app.deviceOfflineSince, udid)
	delete(app.devicePresenceMissingSince, udid)
	delete(app.deviceRemovalPending, udid)
	app.mu.Unlock()
	app.invalidateBackupIndexDevice(udid)
	app.broadcastStatus()
	return removedAt, nil
}

// forgetDevice 彻底移除一台设备：删掉配对记录和设备配置，手机下次接入时按新设备重新配对。
// 备份文件不动。设备此刻经 USB 在线时顺带让手机也解除信任，做不到不算失败。
func (app *application) forgetDevice(ctx context.Context, udid string) error {
	if !udidPattern.MatchString(udid) {
		return i18n.NewError(i18n.InvalidUDID, nil)
	}

	// 有待整理保存的备份时不让忘记设备：配置一删，那份备份就没人接着处理了。
	// 检查要读盘，放在取配置锁之前。
	if err := app.sealingPendingWorkAdmission(ctx, udid); err != nil {
		app.sealingController().wake()
		return err
	}

	app.configPersistMu.Lock()
	defer app.configPersistMu.Unlock()

	record := ""
	if app.paths.PairingDir != "" {
		record = filepath.Join(app.paths.PairingDir, udid+".plist")
	}
	recordExists := false
	if record != "" {
		_, err := os.Lstat(record)
		recordExists = err == nil
	}

	app.mu.Lock()
	config := app.configs[udid]
	current := cloneDevice(app.devices[udid])
	if config == nil && current == nil && app.discoveryDevices[udid] == nil && !recordExists {
		app.mu.Unlock()
		return errDeviceNotFound
	}
	if app.deviceRemovalPending[udid] {
		app.mu.Unlock()
		return errDeviceRemovalPending
	}
	if app.deviceRemovalDataBusyUnsafe(udid) {
		app.mu.Unlock()
		return errDeviceBusy
	}
	// 这里持有 app.mu，只能直接读协调器字段，复核预检之后才出现的待整理保存。
	if app.sealing != nil && app.sealing.hasPendingOrActive(udid) {
		app.mu.Unlock()
		return newHistoryAdmissionError(i18n.HistoryPendingWork, errHistoryPendingWork)
	}
	if app.deviceRemovalPending == nil {
		app.deviceRemovalPending = make(map[string]bool)
	}
	app.deviceRemovalPending[udid] = true
	// Revoke the attachment/publisher immediately, including in-flight pair retries.
	delete(app.discoveryDevices, udid)
	app.pairingCheckSequence++
	state := app.deviceOperationStates[udid]
	state.pairingCheck = app.pairingCheckSequence
	app.deviceOperationStates[udid] = state
	app.mu.Unlock()

	release := func() {
		app.mu.Lock()
		delete(app.deviceRemovalPending, udid)
		app.mu.Unlock()
		// 没忘成，设备重新可用，叫醒续做循环重新看一遍。
		app.sealingController().wake()
	}

	if current != nil && current.IsOnline && current.Connection == connectionTypeDesc(connectTypeUSB) {
		if output, err := app.runIdeviceCmd(ctx, cmdKindShort, current, cmdIdevicePair, "unpair"); err != nil {
			app.addWarnLog(udid, fmt.Sprintf("event=device.forget_unpair_failed error=%v output=%q", err, strings.TrimSpace(string(output))))
		} else {
			app.addInfoLog(udid, "event=device.forget_unpaired")
		}
	}
	if record != "" {
		if err := os.Remove(record); err != nil && !errors.Is(err, os.ErrNotExist) {
			release()
			return fmt.Errorf("delete pairing record: %w", err)
		}
	}
	if err := app.configStore.Delete(udid); err != nil {
		release()
		return fmt.Errorf("delete device configuration: %w", err)
	}

	app.mu.Lock()
	delete(app.configs, udid)
	delete(app.backupHolds, udid)
	app.invalidateLiveMediaUnsafe(udid)
	delete(app.devices, udid)
	delete(app.deviceOperationStates, udid)
	delete(app.deviceOfflineSince, udid)
	delete(app.devicePresenceMissingSince, udid)
	delete(app.deviceRemovalPending, udid)
	app.mu.Unlock()
	app.invalidateBackupIndexDevice(udid)
	app.addInfoLog(udid, fmt.Sprintf("event=device.forgotten pairing_record_deleted=%t config_deleted=%t", recordExists, config != nil))
	app.broadcastStatus()
	return nil
}

// restoreRemovedDevice is idempotent only for registered devices. Removed devices
// must return through explicit discovery authorization, never a restore shortcut.
func (app *application) restoreRemovedDevice(udid string) error {
	if !udidPattern.MatchString(udid) {
		return i18n.NewError(i18n.InvalidUDID, nil)
	}

	app.configPersistMu.Lock()
	defer app.configPersistMu.Unlock()

	app.mu.Lock()
	config := app.configs[udid]
	if config == nil {
		app.mu.Unlock()
		return errDeviceNotFound
	}
	if app.deviceRemovalPending[udid] {
		app.mu.Unlock()
		return errDeviceRemovalPending
	}
	// Archive restoration cannot grant connected-device access. Re-enroll via
	// the discovery wizard; backup archives remain available independently.
	if !app.isDeviceRegisteredUnsafe(udid) {
		app.mu.Unlock()
		return errDiscoveryRequired
	}
	// 接口约定有待整理保存的备份时恢复设备也返回 409。这里持有 app.mu，只读协调器的内存状态。
	// 已移除的设备在上面就按原有规则返回了，不会走到这里。
	if app.sealing != nil && app.sealing.hasPendingOrActive(udid) {
		app.mu.Unlock()
		return newHistoryAdmissionError(i18n.HistoryPendingWork, errHistoryPendingWork)
	}
	if app.devices[udid] == nil {
		app.devices[udid] = restoredOfflineDevice(*config)
	}
	app.mu.Unlock()
	app.sealingController().wake()
	return nil
}

func restoredOfflineDevice(config backupConfig) *device {
	return &device{
		UDID:       config.UDID,
		Name:       config.Name,
		DeviceType: config.DeviceType,
		LastBackup: config.LastBackup,
		IsOnline:   false,
	}
}
