package app

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"iphonebackup/internal/backupstore"
)

type portableDeviceConfig struct {
	Format           string             `json:"format"`
	SchemaVersion    int                `json:"schema_version"`
	UDID             string             `json:"udid"`
	Name             string             `json:"name"`
	DeviceType       string             `json:"device_type"`
	ConnectionMode   string             `json:"connection_mode"`
	StartTime        string             `json:"start_time"`
	EndTime          string             `json:"end_time"`
	BackupInterval   int                `json:"backup_interval"`
	MinBatteryLevel  int                `json:"min_battery_level"`
	OnlyWhenCharging bool               `json:"only_when_charging"`
	History          backupstore.Policy `json:"history"`
}

func portableConfigName(udid string) string {
	return "iphonebackup-device-" + udid + ".json"
}

func portableConfigSnapshot(cfg backupConfig) portableDeviceConfig {
	return portableDeviceConfig{
		Format: "iphonebackup.device", SchemaVersion: 1,
		UDID: cfg.UDID, Name: cfg.Name, DeviceType: cfg.DeviceType,
		ConnectionMode: cfg.connectionMode(), StartTime: cfg.StartTime, EndTime: cfg.EndTime,
		BackupInterval: cfg.BackupInterval, MinBatteryLevel: cfg.MinBatteryLevel,
		OnlyWhenCharging: cfg.OnlyWhenCharging, History: cfg.History,
	}
}

// 读备份文件夹里的设置副本；文件不存在时返回 os.ErrNotExist。
func readPortableConfig(root *os.Root, udid string) (portableDeviceConfig, error) {
	var portable portableDeviceConfig
	if !udidPattern.MatchString(udid) {
		return portable, backupstore.ErrInvalid
	}
	file, _, err := openBackupIndexRegular(root, portableConfigName(udid))
	if err != nil {
		return portable, err
	}
	data, err := io.ReadAll(io.LimitReader(file, 64<<10+1))
	if err = errors.Join(err, file.Close()); err != nil {
		return portable, err
	}
	if len(data) > 64<<10 || decodeStrictJSON(data, &portable) != nil {
		return portableDeviceConfig{}, backupstore.ErrInvalid
	}
	if portable.Format != "iphonebackup.device" || portable.SchemaVersion != 1 || portable.UDID != udid {
		return portableDeviceConfig{}, backupstore.ErrInvalid
	}
	return portable, nil
}

func (app *application) syncPortableConfig(cfg backupConfig) error {
	if cfg.RegistrationState != registrationRegistered || cfg.RemovedAt != nil {
		return nil
	}
	if !udidPattern.MatchString(cfg.UDID) {
		return backupstore.ErrInvalid
	}
	parent, relative, _, err := app.openDirectoryRoot(cfg.BackupDirectory)
	if err != nil {
		return err
	}
	defer parent.Close()
	root, err := parent.OpenRoot(relative)
	if err != nil {
		return err
	}
	defer root.Close()
	name := portableConfigName(cfg.UDID)
	if info, err := root.Lstat(name); err == nil {
		if !info.Mode().IsRegular() {
			return backupstore.ErrUnsafe
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := json.MarshalIndent(portableConfigSnapshot(cfg), "", "  ")
	if err != nil {
		return err
	}
	temporary := ".iphonebackup-config-" + rand.Text()
	file, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0755)
	if err != nil {
		return err
	}
	defer root.Remove(temporary)
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err = root.Rename(temporary, name); err != nil {
		return err
	}
	directory, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

func (s *backupConfigStore) syncPortableLocked(cfg backupConfig) {
	if s.transferUncertain {
		if s.portableErrors == nil {
			s.portableErrors = make(map[string]error)
		}
		s.portableErrors[cfg.UDID] = errBackupTransferCommitUncertain
		return
	}
	if _, held := s.portableDeferred[cfg.UDID]; held {
		s.portableDeferred[cfg.UDID] = true
		return
	}
	if s.syncPortable == nil {
		return
	}
	if s.portableErrors == nil {
		s.portableErrors = make(map[string]error)
	}
	if err := s.syncPortable(cfg); err != nil {
		s.portableErrors[cfg.UDID] = err
	} else {
		delete(s.portableErrors, cfg.UDID)
	}
}

func (s *backupConfigStore) holdPortableSync(udid string) func() {
	s.mu.Lock()
	if s.portableDeferred == nil {
		s.portableDeferred = make(map[string]bool)
	}
	s.portableDeferred[udid] = false
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		pending := s.portableDeferred[udid]
		delete(s.portableDeferred, udid)
		if cfg, exists := s.configs[udid]; pending && exists {
			s.syncPortableLocked(cfg)
		}
	}
}

func (s *backupConfigStore) refreshPortable(cfg backupConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncPortableLocked(cfg)
	return s.portableErrors[cfg.UDID]
}

// 新登记的设备先把自己的文件夹建好，设置副本才有地方放。保存配置本身不建目录。
func (app *application) prepareDeviceFolder(udid string) {
	app.configPersistMu.Lock()
	defer app.configPersistMu.Unlock()
	app.mu.RLock()
	cfg := cloneBackupConfig(app.configs[udid])
	app.mu.RUnlock()
	if cfg == nil || cfg.RegistrationState != registrationRegistered || cfg.RemovedAt != nil {
		return
	}
	if ok, err := app.checkDirectory(cfg.BackupDirectory); err != nil || !ok {
		app.addWarnLog(udid, fmt.Sprintf("event=device_folder.prepare_failed error=%v", err))
		return
	}
	_ = app.configStore.refreshPortable(*cfg)
}

func (s *backupConfigStore) portableError(udid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.portableErrors[udid]
}

func portableConfigErrorMessage(err error) string {
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return ""
	}
	return "设备设置已保存，但备份目录内的迁移配置未能同步；请检查保存位置后重新保存。"
}

func (app *application) portableConfigWriter(cfg backupConfig) error {
	err := app.syncPortableConfig(cfg)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		app.addWarnLog(cfg.UDID, fmt.Sprintf("event=portable_config.sync_failed error=%v", err))
	}
	return err
}
