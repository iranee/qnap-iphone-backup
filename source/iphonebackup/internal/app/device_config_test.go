package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// 新设备的默认配置：默认值齐全，备份位置落到默认目录下这台设备自己的文件夹。
func TestDefaultConfigForNewDevice(t *testing.T) {
	app := newApplication()
	cfg := app.defaultBackupConfig("NEW-DEV", "GG")
	if !app.settleDefaultDirectoryUnsafe(cfg, "GG") {
		t.Fatal("默认目录应落到设备自己的文件夹")
	}
	if cfg.UDID != "NEW-DEV" || cfg.Name != "GG" {
		t.Errorf("UDID/Name 不对: %+v", cfg)
	}
	if cfg.BackupInterval != 24 || cfg.MinBatteryLevel != 20 || cfg.BackupDirectory != filepath.Join(dirBackups, "GG NEWDEV") {
		t.Errorf("默认值不对: %+v", cfg)
	}
	if app.settleDefaultDirectoryUnsafe(cfg, "改名") || cfg.BackupDirectory != filepath.Join(dirBackups, "GG NEWDEV") {
		t.Errorf("已落定的文件夹不应再变: %+v", cfg)
	}
}

// 未登记的设备在任何启动状态下都不进入状态快照或配置，也不触发配置落盘；
// 保护态下已登记设备在线可读但不可操作，配置对象与磁盘字节保持不变。
func TestDeviceDiscoveryStartupConfigGate(t *testing.T) {
	for _, state := range []string{"initializing", "degraded"} {
		for _, disk := range []string{"missing", "existing"} {
			t.Run(state+"/"+disk, func(t *testing.T) {
				app := newConfigPersistenceTestApp(t)
				existing := app.defaultBackupConfig("EXISTING-DEV", "保留名称")
				existing.RegistrationState = registrationRegistered
				existing.BackupInterval = 48
				app.configs[existing.UDID] = existing
				before := cloneBackupConfig(existing)
				var diskBefore []byte
				if disk == "existing" {
					if err := app.saveConfigs(); err != nil {
						t.Fatal(err)
					}
					var err error
					diskBefore, err = os.ReadFile(app.paths.BackupConfigFile)
					if err != nil {
						t.Fatal(err)
					}
				}
				app.startupState = state
				online := map[string]*device{
					"NEW-DEV":     usbDevice("NEW-DEV"),
					existing.UDID: usbDevice(existing.UDID),
				}
				publish := func(sequence uint64) {
					app.publishConnectionScan(connectionUSB, connectionScan{
						sequence: sequence, completed: time.Now(), devices: online,
					})
				}
				// 每次扫描发布后都成立：未登记设备没有配置、不在设备列表和状态快照里，已有配置和磁盘原样。
				assertAdmission := func(stage string) deviceStatusDTO {
					t.Helper()
					if len(app.configs) != 1 || app.configs["NEW-DEV"] != nil || app.devices["NEW-DEV"] != nil ||
						app.configs[existing.UDID] != existing || !reflect.DeepEqual(existing, before) {
						t.Fatalf("%s 不得为未登记设备创建配置或更改已有配置: %+v", stage, app.configs)
					}
					snapshot := app.buildStatusSnapshot()
					wire, err := json.Marshal(snapshot)
					if err != nil {
						t.Fatal(err)
					}
					if len(snapshot.Devices) != 1 || snapshot.Devices[0].UDID != existing.UDID ||
						len(snapshot.DiscoveryDevices) != 0 || strings.Contains(string(wire), "NEW-DEV") {
						t.Fatalf("%s 状态快照只应包含已登记设备: %s", stage, wire)
					}
					diskAfter, err := os.ReadFile(app.paths.BackupConfigFile)
					if disk == "missing" {
						if !os.IsNotExist(err) {
							t.Fatalf("%s 不应生成配置文件: %v", stage, err)
						}
					} else if err != nil || string(diskAfter) != string(diskBefore) {
						t.Fatalf("%s 不应覆盖已有配置文件: %v", stage, err)
					}
					return snapshot.Devices[0]
				}
				// 重复扫描也不得创建配置或触发落盘。
				for sequence := uint64(1); sequence <= 2; sequence++ {
					publish(sequence)
					if d := assertAdmission("保护态"); !d.Online || !d.PresenceKnown || d.OperationsAvailable {
						t.Fatalf("保护态已登记设备应在线可读但不可操作: %+v", d)
					}
				}

				app.mu.Lock()
				app.startupState = "ready"
				app.mu.Unlock()
				publish(3)
				if d := assertAdmission("ready 后"); !d.Online || !d.PresenceKnown {
					t.Fatalf("ready 后已登记设备应保持在线: %+v", d)
				}
				saved, err := app.configStore.Load()
				if err != nil {
					t.Fatal(err)
				}
				if _, leaked := saved["NEW-DEV"]; leaked {
					t.Fatalf("ready 后未登记设备不得写入磁盘配置: %+v", saved)
				}
				if disk == "existing" && (len(saved) != 1 || saved[existing.UDID].BackupInterval != 48) {
					t.Fatalf("ready 后磁盘上的已有配置应保持原样: %+v", saved)
				}
			})
		}
	}
}
