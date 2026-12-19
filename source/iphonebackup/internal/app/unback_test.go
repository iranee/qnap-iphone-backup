package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"iphonebackup/internal/i18n"
)

type localArchiveRejectStream struct{ t *testing.T }

func (s localArchiveRejectStream) Run(_ context.Context, name string, _ []string, _ []string, _, _ io.Writer) error {
	s.t.Errorf("local archive operation invoked streaming phone command %q", name)
	return errors.New("unexpected phone command")
}

// Install tripwires, not real phone tools or registration persistence.
func guardLocalArchiveOnly(t *testing.T, app *application, udid string) func() {
	t.Helper()
	config := cloneBackupConfig(app.configs[udid])
	dev := cloneDevice(app.devices[udid])
	configs, devices, candidates := len(app.configs), len(app.devices), len(app.discoveryDevices)
	app.paths.ConfigsRoot = t.TempDir()
	app.paths.BackupConfigFile = filepath.Join(app.paths.ConfigsRoot, "backup-config.json")
	app.configStore = newBackupConfigStore(app.paths.BackupConfigFile, []string{app.paths.BackupsRoot})
	app.configStore.writeAtomic = func(string, []byte, os.FileMode) error {
		t.Error("local archive operation attempted to persist configuration")
		return errors.New("unexpected configuration write")
	}
	app.configStore.syncUSBRegistered = func([]byte) error {
		t.Error("local archive operation attempted to register USB admission")
		return errors.New("unexpected registration")
	}
	runner := &mockRunner{}
	app.cmdRunner = runner.run
	app.streamCmdRunner = localArchiveRejectStream{t}
	app.backupCommand = func(ctx context.Context, name string, _ ...string) *execCmd {
		t.Errorf("local archive operation constructed phone command %q", name)
		return newExecCmd(ctx, filepath.Join(app.paths.ConfigsRoot, "must-not-exist"))
	}
	return func() {
		t.Helper()
		if calls := runner.allCalls(); len(calls) != 0 {
			t.Errorf("local archive operation issued phone commands: %+v", calls)
		}
		app.mu.RLock()
		defer app.mu.RUnlock()
		if !reflect.DeepEqual(config, app.configs[udid]) || !reflect.DeepEqual(dev, app.devices[udid]) ||
			len(app.configs) != configs || len(app.devices) != devices || len(app.discoveryDevices) != candidates {
			t.Error("local archive operation changed configuration or device admission")
		}
		if app.isDeviceRegisteredUnsafe(udid) || len(app.pairingInProgress) != 0 || len(app.networkRegistrations) != 0 ||
			len(app.activeDeviceCommands) != 0 || app.connectionTasks != 0 || len(app.deviceConnectionTasks) != 0 {
			t.Error("local archive operation retained phone admission or transport work")
		}
		if _, err := os.Stat(app.paths.BackupConfigFile); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("local archive operation created configuration: %v", err)
		}
	}
}

func TestUnbackLocalArchiveKnownOffline(t *testing.T) {
	for _, knownBy := range []string{"config_only", "device_only"} {
		t.Run(knownBy, func(t *testing.T) {
			const udid = "LOCAL-ARCHIVE"
			app, backupPath := newLocalUnbackTestApp(t, udid)
			t.Cleanup(app.closeBackupIndex)
			if knownBy == "config_only" {
				delete(app.devices, udid)
				// The saved local directory must win over the instance default.
				app.paths.BackupsRoot = t.TempDir()
			} else {
				delete(app.configs, udid)
			}
			assertLocalOnly := guardLocalArchiveOnly(t, app, udid)
			defer assertLocalOnly()
			app.manifestRows = checkRows(backupManifestRow{Domain: "HomeDomain", RelativePath: "Documents", Flags: 2})
			path, release, err := app.acquireLocalBackupOp(udid)
			if err != nil {
				t.Fatal(err)
			}
			if path != backupPath || !app.backupInProgress[udid] {
				t.Errorf("local read did not reserve the saved source: path=%q busy=%v", path, app.backupInProgress[udid])
			}
			manager := app.backupIndexManager()
			manager.mu.Lock()
			write := manager.writes[udid]
			if write == nil || write.changed {
				t.Error("local read lost index coordination or was marked as a mutation")
			}
			manager.mu.Unlock()
			assertLocalOnly()
			_, duplicateRelease, err := app.acquireLocalBackupOp(udid)
			if duplicateRelease != nil {
				duplicateRelease()
			}
			var busy *i18n.Error
			if !errors.As(err, &busy) || busy.Code != i18n.Busy {
				t.Errorf("second local reader must be busy, got %v", err)
			}
			release()
			manager.mu.Lock()
			retained := manager.writes[udid] != nil
			manager.mu.Unlock()
			if app.backupInProgress[udid] || retained {
				t.Fatal("local read release retained admission/index lease")
			}
			if err := app.Unback(context.Background(), udid); err != nil {
				t.Fatal(err)
			}
			if info, err := os.Stat(filepath.Join(backupPath, "_unback_", "HomeDomain", "Documents")); err != nil || !info.IsDir() {
				t.Fatalf("local unpack did not publish directory: %v", err)
			}
			// Local access must not grant permission to use the phone.
			if err := app.deviceRemovalBlock(udid); !errors.Is(err, errDeviceNotRegistered) {
				t.Fatalf("phone operation admission was relaxed: %v", err)
			}
			app.mu.RLock()
			err = app.connectionAdmissionUnsafe(&device{UDID: udid, IsOnline: true, Connection: connectTypeUSB})
			app.mu.RUnlock()
			if !errors.Is(err, errDeviceNotRegistered) {
				t.Fatalf("formal transport admission was relaxed: %v", err)
			}
		})
	}
}

func TestUnbackLocalArchiveMissingManifest(t *testing.T) {
	const udid = "LOCAL-ARCHIVE"
	app, backupPath := newLocalUnbackTestApp(t, udid)
	t.Cleanup(app.closeBackupIndex)
	defer guardLocalArchiveOnly(t, app, udid)()
	if err := os.Remove(filepath.Join(backupPath, "Manifest.db")); err != nil {
		t.Fatal(err)
	}
	if err := app.Unback(context.Background(), udid); !errors.Is(err, os.ErrNotExist) || errors.Is(err, errDeviceNotRegistered) {
		t.Fatalf("missing local manifest must report its file error, got %v", err)
	}
	if app.backupInProgress[udid] {
		t.Fatal("missing manifest retained local admission")
	}
}

func TestUnbackLocalArchiveDoesNotAdmitDeletion(t *testing.T) {
	const udid = "LOCAL-ARCHIVE"
	app, backupPath := newLocalUnbackTestApp(t, udid)
	t.Cleanup(app.closeBackupIndex)
	defer guardLocalArchiveOnly(t, app, udid)()
	manifest := filepath.Join(backupPath, "Manifest.db")
	before, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	path, release, err := app.acquireLocalBackupOp(udid, true)
	if release != nil {
		release()
	}
	if path != "" || release != nil || !errors.Is(err, errDeviceNotRegistered) {
		t.Errorf("unregistered destructive operation admitted: path=%q err=%v", path, err)
	}
	if err := app.DeleteDeviceBackup(udid); !errors.Is(err, errDeviceNotRegistered) {
		t.Errorf("unregistered archive deletion was relaxed: %v", err)
	}
	after, err := os.ReadFile(manifest)
	if err != nil || string(after) != string(before) || app.backupInProgress[udid] {
		t.Fatalf("rejected deletion changed archive or retained admission: %v", err)
	}
}

func TestUnbackLocalArchiveAdmissionBoundaries(t *testing.T) {
	const udid = "LOCAL-ARCHIVE"
	for _, tc := range []struct {
		name  string
		setup func(*application)
		want  error
	}{
		{"unknown", func(a *application) { delete(a.configs, udid); delete(a.devices, udid) }, errDeviceNotFound},
		{"discovery_only", func(a *application) {
			delete(a.configs, udid)
			delete(a.devices, udid)
			a.discoveryDevices = map[string]*device{udid: {UDID: udid, IsOnline: true, Connection: connectTypeUSB}}
		}, errDeviceNotFound},
		{"nil_entries", func(a *application) { a.configs[udid] = nil; a.devices[udid] = nil }, errDeviceNotFound},
		{"removed", func(a *application) { now := a.nowTime(); a.configs[udid].RemovedAt = &now }, errDeviceRemoved},
		{"removal_pending", func(a *application) { a.deviceRemovalPending[udid] = true }, errDeviceRemovalPending},
		{"backup_busy", func(a *application) { a.backupInProgress[udid] = true }, i18n.NewError(i18n.Busy, nil)},
		{"check_busy", func(a *application) { a.checkInProgress[udid] = true }, i18n.NewError(i18n.Busy, nil)},
		{"connection_closed", func(a *application) { a.connectionClosed = true }, context.Canceled},
		{"root_cancelled", func(a *application) { ctx, cancel := context.WithCancel(a.rootCtx); cancel(); a.rootCtx = ctx }, context.Canceled},
		{"connection_recovery", func(a *application) { a.connectionRecoveryActive = true }, errConnectionRestarting},
		{"connection_waiting", func(a *application) { a.connectionServices[0].phase = "waiting_busy" }, errConnectionRestarting},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := newLocalUnbackTestApp(t, udid)
			t.Cleanup(app.closeBackupIndex)
			tc.setup(app)
			defer guardLocalArchiveOnly(t, app, udid)()
			backupBusy, checkBusy := app.backupInProgress[udid], app.checkInProgress[udid]
			for _, op := range []struct {
				name string
				run  func() error
			}{
				{"read", func() error {
					path, release, err := app.acquireLocalBackupOp(udid)
					if release != nil {
						release()
					}
					if path != "" || release != nil {
						t.Error("rejected read returned a path or lease")
					}
					return err
				}},
				{"unpack", func() error { return app.Unback(context.Background(), udid) }},
				{"check", func() error {
					id, err := app.startBackupCheck(udid, "manifest")
					if id != "" {
						t.Error("rejected check created a task")
					}
					return err
				}},
			} {
				t.Run(op.name, func(t *testing.T) {
					err := op.run()
					var gotMessage, wantMessage *i18n.Error
					if errors.As(tc.want, &wantMessage) {
						if !errors.As(err, &gotMessage) || gotMessage.Code != wantMessage.Code {
							t.Errorf("got %v, want %v", err, tc.want)
						}
					} else if !errors.Is(err, tc.want) {
						t.Errorf("got %v, want %v", err, tc.want)
					}
				})
			}
			if app.backupInProgress[udid] != backupBusy || app.checkInProgress[udid] != checkBusy || len(app.backupChecks) != 0 {
				t.Error("rejected local operation changed existing busy state")
			}
		})
	}
}
