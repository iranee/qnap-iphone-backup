package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func deviceNameRunner(name string, lookupErr error) cmdRunner {
	return func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
		if bin == cmdIdeviceInfo {
			switch {
			case argsHasPair(args, "-k", "DeviceName"):
				return []byte(name), lookupErr
			case argsHasPair(args, "-k", "BatteryCurrentCapacity"):
				return []byte("90"), nil
			case argsHasPair(args, "-k", "ExternalConnected"):
				return []byte("true"), nil
			}
		}
		return nil, nil
	}
}

func TestDeviceNameRediscoveryPreservesStoredName(t *testing.T) {
	const udid = "NAME-PHONE"
	for _, tc := range []struct {
		name, reported, want string
		lookupErr            error
	}{
		{"failed lookup", "", "家庭 iPhone", errors.New("metadata unavailable")},
		{"empty lookup", " \n", "家庭 iPhone", nil},
		{"renamed device", "旅行 iPhone", "旅行 iPhone", nil},
		{"name matches old placeholder", "Unknown Device", "Unknown Device", nil},
		{"name matches identifier", udid, udid, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, cfg := newDeviceRemovalTestApp(t, udid)
			delete(app.devices, udid)
			app.applyPresenceSnapshot(map[string]*device{udid: {UDID: udid, Connection: connectTypeUSB}}, nowBeijing())
			if got := app.devices[udid].Name; got != cfg.Name {
				t.Errorf("rediscovery should display stored name before lookup: got %q, want %q", got, cfg.Name)
			}
			app.cmdRunner = deviceNameRunner(tc.reported, tc.lookupErr)
			app.pairDeviceAndUpdateInfoInTask(*app.devices[udid], app.deviceRefreshGeneration)
			if got := app.devices[udid].Name; got != tc.want {
				t.Errorf("display name = %q, want %q", got, tc.want)
			}
			stored, err := app.configStore.Load()
			if err != nil {
				t.Fatal(err)
			}
			if stored[udid].Name != tc.want {
				t.Fatalf("persisted name = %q, want %q", stored[udid].Name, tc.want)
			}
		})
	}
}

func TestDeviceNameFallbackIsNotPersisted(t *testing.T) {
	const udid = "NEW-NAME-PHONE"
	app := newConfigPersistenceTestApp(t)
	// This test exercises name fallback after explicit registration, not discovery admission.
	cfg := app.defaultBackupConfig(udid, "")
	cfg.RegistrationState = registrationRegistered
	app.configs[udid] = cfg
	if err := app.configStore.Put(*cfg); err != nil {
		t.Fatal(err)
	}
	app.cmdRunner = deviceNameRunner("", errors.New("metadata unavailable"))
	app.applyPresenceSnapshot(map[string]*device{udid: {UDID: udid, Connection: connectTypeUSB}}, nowBeijing())
	if app.devices[udid].Name != udid {
		t.Fatal("unknown devices must still have an identifier for display")
	}
	if app.configs[udid].Name != "" {
		t.Error("discovery must not treat the display identifier as a known name")
	}
	app.pairDeviceAndUpdateInfoInTask(*app.devices[udid], app.deviceRefreshGeneration)
	stored, err := app.configStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	if stored[udid].Name != "" || app.devices[udid].Name != udid {
		t.Fatalf("fallback leaked into persistence: stored=%q display=%q", stored[udid].Name, app.devices[udid].Name)
	}

	// 即使真实名称与当前显示的 UDID 相同，也必须记录此次成功查询。
	app.cmdRunner = deviceNameRunner(udid, nil)
	app.pairDeviceAndUpdateInfoInTask(*app.devices[udid], app.deviceRefreshGeneration)
	stored, err = app.configStore.Load()
	if err != nil || stored[udid].Name != udid {
		t.Fatalf("real identifier-shaped name must be persisted: %v, %q", err, stored[udid].Name)
	}
}

func TestDeviceNameFailedLookupDoesNotSaveCachedName(t *testing.T) {
	const udid = "CACHED-NAME-PHONE"
	app, cfg := newDeviceRemovalTestApp(t, udid)
	app.devices[udid].Name = "过期缓存名称"
	app.cmdRunner = deviceNameRunner("", errors.New("metadata unavailable"))
	app.pairDeviceAndUpdateInfoInTask(*app.devices[udid], app.deviceRefreshGeneration)
	stored, err := app.configStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	if stored[udid].Name != cfg.Name {
		t.Fatalf("failed lookup replaced persisted name with cached value: got %q, want %q", stored[udid].Name, cfg.Name)
	}
}

func TestDeviceRefreshStartupConfigProtection(t *testing.T) {
	for _, entry := range []string{"task", "refresh"} {
		for _, tc := range []struct {
			name, startup, duringRead string
			wantSave                  bool
		}{
			{"initializing", "initializing", "", false},
			{"degraded", "degraded", "", false},
			{"legacy_ready", "", "", true},
			{"ready", "ready", "", true},
			{"ready_to_degraded", "ready", "degraded", false},
		} {
			t.Run(entry+"/"+tc.name, func(t *testing.T) {
				const udid = folderDeviceA
				app, _ := newDeviceRemovalTestApp(t, udid)
				app.runtimeConfig.WiFiBackend = wifiBackendNative
				app.paths.PairingDir = t.TempDir()
				app.startupState = tc.startup
				beforeConfig := cloneBackupConfig(app.configs[udid])
				beforeFiles := make(map[string][]byte)
				for _, path := range []string{app.configStore.path, app.configStore.lastGoodPath} {
					data, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					beforeFiles[path] = data
				}
				writes := 0
				app.configStore.writeAtomic = func(path string, data []byte, mode os.FileMode) error {
					writes++
					return writeFileAtomic(path, data, mode)
				}
				runner := deviceDetailsTestSuccessRunner(t)
				var pairingCommands []string
				app.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
					if bin == cmdIdeviceID {
						if argsHas(args, "-n") {
							return nil, nil
						}
						return []byte(udid + " (USB)\n"), nil
					}
					if bin == cmdIdevicePair {
						pairingCommands = append(pairingCommands, args[len(args)-1])
					}
					if bin == cmdIdeviceInfo && tc.duringRead != "" {
						app.mu.Lock()
						app.startupState = tc.duringRead
						app.mu.Unlock()
					}
					return runner(ctx, bin, args, env)
				}
				if entry == "refresh" {
					// 既有设备走完整枚举链；新设备建配置的策略由发现链单独负责。
					if err := app.RefreshDevices(); err != nil {
						t.Fatal(err)
					}
				} else {
					app.pairDeviceAndUpdateInfo(*app.devices[udid], app.deviceRefreshGeneration)
				}
				if strings.Join(pairingCommands, ",") != "validate" || operationStateForTest(app, udid).PairingState != pairingStatePaired {
					t.Fatalf("existing pairing was not validated read-only: %v", pairingCommands)
				}
				assertDeviceDetailsTestSuccess(t, app.devices[udid])
				if !tc.wantSave {
					if writes != 0 || !reflect.DeepEqual(app.configs[udid], beforeConfig) {
						t.Fatalf("protected refresh changed configuration: writes=%d config=%+v", writes, app.configs[udid])
					}
					for path, before := range beforeFiles {
						after, err := os.ReadFile(path)
						if err != nil {
							t.Fatal(err)
						}
						if !bytes.Equal(before, after) {
							t.Fatalf("protected refresh changed configuration bytes: %s", path)
						}
					}
					return
				}
				stored, err := app.configStore.Load()
				if err != nil {
					t.Fatal(err)
				}
				wantDirectory := deviceBackupFolder(udid, "Synthetic phone", app.paths.BackupsRoot)
				for _, config := range []backupConfig{*app.configs[udid], stored[udid]} {
					if writes == 0 || config.Name != "Synthetic phone" || config.DeviceType != "iPhone17,1" || config.BackupDirectory != wantDirectory {
						t.Fatalf("ready refresh no longer updates configuration: writes=%d config=%+v", writes, config)
					}
				}
			})
		}
	}
}

func TestDeviceNameBackupCompletionPersistsOnlyKnownNames(t *testing.T) {
	const udid = "BACKUP-NAME-PHONE"
	for _, automatic := range []bool{false, true} {
		mode := "manual"
		if automatic {
			mode = "automatic"
		}
		for _, update := range []string{"fallback", "details", "scheduler"} {
			t.Run(mode+"/"+update, func(t *testing.T) {
				app, cfg := newDeviceRemovalTestApp(t, udid)
				app.runtimeConfig.WiFiPowerAssertion = false
				app.cmdRunner = deviceNameRunner("", errors.New("metadata unavailable"))
				// 模拟尚未拿到已保存名称的明细副本，随后恢复原配置。未登记的设备不读取任何信息，
				// 所以配置保持已登记，只临时去掉已保存的名称。
				saved := app.configs[udid]
				unnamed := cloneBackupConfig(saved)
				unnamed.Name = ""
				app.configs[udid] = unnamed
				d := &device{UDID: udid, Connection: connectTypeUSB, IsOnline: true}
				if app.getDeviceInfoInTask(d) || !d.nameIsFallback || d.Name != udid || !d.BatteryKnown {
					t.Fatalf("failed name lookup must leave a fallback name while other details are read: %+v", d)
				}
				saved.LastBackup = time.Time{}
				app.configs[udid] = saved
				app.devices[udid] = d
				if err := app.saveConfigs(); err != nil {
					t.Fatal(err)
				}
				want := cfg.Name
				switch update {
				case "details":
					want = udid
					app.cmdRunner = deviceNameRunner(want, nil)
					app.refreshDetails()
				case "scheduler":
					want = "Unknown Device"
					app.cmdRunner = deviceNameRunner(want, nil)
					if app.updateDeviceStatusForBackup(cloneDevice(d), deviceStatus{UDID: udid, Connection: connectTypeUSB, IsOnline: true}) == nil {
						t.Fatal("metadata refresh unexpectedly rejected the device")
					}
				}
				app.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
					return newExecCmd(ctx, "/bin/sh", "-c", "printf 'Backup Successful.\\n'")
				}
				var err error
				if automatic {
					err = app.PerformBackupWithConnection(udid, connectTypeUSB)
				} else {
					err = app.PerformBackup(udid)
				}
				if err != nil {
					t.Fatal(err)
				}
				stored, err := app.configStore.Load()
				if err != nil {
					t.Fatal(err)
				}
				if stored[udid].LastBackup.IsZero() || stored[udid].Name != want {
					t.Fatalf("backup must update its timestamp without persisting a fallback name: %+v, want name %q", stored[udid], want)
				}
			})
		}
	}
}
