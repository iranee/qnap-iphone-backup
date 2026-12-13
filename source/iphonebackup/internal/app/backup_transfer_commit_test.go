//go:build linux

package app

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"iphonebackup/internal/backupstore"
)

// Every fixture is synthetic and confined to t.TempDir: no device, network,
// credential store, or production directory is touched.
func transferCommitFixture(t *testing.T) (*application, backupstore.Point, string) {
	t.Helper()
	app, point := transferSourceFixture(t)
	if err := app.saveConfigs(); err != nil {
		t.Fatal(err)
	}
	return app, point, filepath.Join(app.paths.BackupsRoot, "moved")
}

func transferCommitTree(t *testing.T, root string, skip ...string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		for _, name := range skip {
			if path == filepath.Join(root, name) {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
		}
		if entry.IsDir() {
			files[path] = ""
			return nil
		}
		data, err := os.ReadFile(path)
		files[path] = "file:" + string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func transferCommitMetadata(t *testing.T, app *application) map[string][]byte {
	t.Helper()
	files := make(map[string][]byte)
	for _, name := range []string{"backup_configs.json", "backup_configs.json.last-good", "history-stores.json"} {
		data, err := os.ReadFile(filepath.Join(app.paths.ConfigsRoot, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		files[name] = data
	}
	return files
}

func transferCommitDirectories(t *testing.T, app *application) (memory, store, disk string) {
	t.Helper()
	app.mu.RLock()
	memory = app.configs["CONTROL"].BackupDirectory
	app.mu.RUnlock()
	app.configStore.mu.Lock()
	store = app.configStore.configs["CONTROL"].BackupDirectory
	app.configStore.mu.Unlock()
	files := transferCommitMetadata(t, app)
	if !bytes.Equal(files["backup_configs.json"], files["backup_configs.json.last-good"]) {
		t.Fatal("main and last-good configuration differ")
	}
	configs, _, _, err := app.configStore.decode(files["backup_configs.json"])
	if err != nil {
		t.Fatal(err)
	}
	return memory, store, configs["CONTROL"].BackupDirectory
}

func transferCommitUncertainFlags(app *application) [5]bool {
	generations := app.generationRegistry()
	generations.mu.Lock()
	generation := generations.transferUncertain
	generations.mu.Unlock()
	app.configStore.mu.Lock()
	config := app.configStore.transferUncertain
	app.configStore.mu.Unlock()
	storage := false
	if app.backupStorage != nil {
		app.backupStorage.mu.Lock()
		storage = app.backupStorage.uncertain
		app.backupStorage.mu.Unlock()
	}
	app.mu.RLock()
	defer app.mu.RUnlock()
	return [5]bool{app.backupTransferUncertain, app.startupState == "degraded", config, storage, generation}
}

func transferCommitRestart(t *testing.T, app *application) *application {
	t.Helper()
	app.closeBackupIndex()
	if err := app.backupStorage.close(); err != nil {
		t.Fatal(err)
	}
	cfg := defaultRuntimeConfig()
	cfg.ConfigsRoot, cfg.BackupsRoot = app.paths.ConfigsRoot, app.paths.BackupsRoot
	cfg.WiFiPowerAssertion = false
	restarted := newApplicationWithRuntime(context.Background(), cfg)
	restarted.cmdRunner = (&mockRunner{}).run
	t.Cleanup(func() {
		restarted.closeBackupIndex()
		if restarted.backupStorage != nil {
			if err := restarted.backupStorage.close(); err != nil {
				t.Error(err)
			}
		}
	})
	if err := restarted.loadConfigs(); err != nil {
		t.Fatal(err)
	}
	if err := restarted.recoverBackupStorage(context.Background()); err != nil {
		t.Fatal(err)
	}
	restarted.devices["CONTROL"] = &device{UDID: "CONTROL", Name: "Test phone", IsOnline: true, Connection: connectionTypeDesc(connectTypeUSB), BatteryLevel: 90, IsCharging: true}
	return restarted
}

// The moved point keeps its identity, lives in a store below destination, and a
// later backup is written there as well.
func transferCommitMoved(t *testing.T, app *application, point backupstore.Point, destination string) {
	t.Helper()
	memory, store, disk := transferCommitDirectories(t, app)
	if memory != destination || store != destination || disk != destination {
		t.Fatalf("saved location: memory=%q store=%q disk=%q", memory, store, disk)
	}
	state, err := app.backupStorage.deviceState("CONTROL")
	if err != nil || state.Root != destination || state.StoreID == point.StoreID || state.StoreID == "" {
		t.Fatalf("history state not moved: %+v err=%v", state, err)
	}
	var registry historyLocations
	if err := decodeStrictJSON(transferCommitMetadata(t, app)["history-stores.json"], &registry); err != nil {
		t.Fatal(err)
	}
	if registry.Devices["CONTROL"] != state || len(registry.Stores) != 1 || registry.Stores[0].ID != state.StoreID || !strings.HasPrefix(registry.Stores[0].Path, destination+string(filepath.Separator)) {
		t.Fatalf("registry on disk not moved: %+v", registry)
	}
	moved, ok := historyPoints(t, app)[point.ID]
	if !ok || moved.StoreID != state.StoreID || moved.Generation.ID != point.Generation.ID {
		t.Fatalf("moved point lost its identity: %+v", moved)
	}
	var seen string
	historyCommand(t, app, "finished", "after transfer", 0, &seen)
	if err := app.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(seen, destination+string(filepath.Separator)) || len(historyPoints(t, app)) != 2 {
		t.Fatalf("later backup did not use the new location: %s", seen)
	}
}

func TestBackupTransferCommitMovesEveryBackup(t *testing.T) {
	app, point, destination := transferCommitFixture(t)
	source := app.configs["CONTROL"].BackupDirectory
	replaced := app.backupStorage.stores[point.StoreID]
	before := transferCommitTree(t, source)
	if err := app.transferBackupDirectory(context.Background(), "CONTROL", destination); err != nil {
		t.Fatal(err)
	}
	if after := transferCommitTree(t, source, "moved"); !reflect.DeepEqual(before, after) {
		t.Fatal("transfer changed or removed source data")
	}
	if flags := transferCommitUncertainFlags(app); flags != [5]bool{} {
		t.Fatalf("successful transfer left a fence: %v", flags)
	}
	if _, err := replaced.Snapshot(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("replaced store handle still usable: %v", err)
	}
	if app.backupStorage.stores[point.StoreID] != nil {
		t.Fatal("replaced store still registered")
	}
	assertTransferSourceIdle(t, app)
	data, err := os.ReadFile(filepath.Join(destination, portableConfigName("CONTROL")))
	var portable portableDeviceConfig
	if err != nil || decodeStrictJSON(data, &portable) != nil || portable.UDID != "CONTROL" {
		t.Fatal("portable configuration not written to the new location", err)
	}
	if previous := app.configStore.previousDirectoriesFor("CONTROL"); len(previous) != 0 {
		t.Fatalf("replaced root kept as a previous location: %v", previous)
	}
	transferCommitMoved(t, app, point, destination)

	restarted := transferCommitRestart(t, app)
	memory, store, disk := transferCommitDirectories(t, restarted)
	if memory != destination || store != destination || disk != destination {
		t.Fatalf("restart lost the new location: %q %q %q", memory, store, disk)
	}
	state, err := restarted.backupStorage.deviceState("CONTROL")
	if err != nil || state.Root != destination || len(historyPoints(t, restarted)) != 2 {
		t.Fatalf("restart lost moved history: %+v err=%v", state, err)
	}
	if _, ok := historyPoints(t, restarted)[point.ID]; !ok {
		t.Fatal("restart lost the moved point")
	}
}

func TestBackupTransferCommitFailureBeforeDecisionChangesNothing(t *testing.T) {
	for _, name := range []string{"verify", "commit", "sync-file:plan:after"} {
		t.Run(name, func(t *testing.T) {
			app, point, destination := transferCommitFixture(t)
			metadata := transferCommitMetadata(t, app)
			history, _ := app.backupStorage.deviceState("CONTROL")
			source := app.configs["CONTROL"].BackupDirectory
			injected, reached := errors.New("injected"), false
			err := app.transferBackupDirectoryWithStep(context.Background(), "CONTROL", destination, func(step string) error {
				if step != name {
					return nil
				}
				reached = true
				return injected
			})
			if !reached || !errors.Is(err, injected) || errors.Is(err, errBackupTransferCommitUncertain) {
				t.Fatalf("reached=%v err=%v", reached, err)
			}
			if flags := transferCommitUncertainFlags(app); flags != [5]bool{} {
				t.Fatalf("ordinary failure fenced the application: %v", flags)
			}
			if !reflect.DeepEqual(metadata, transferCommitMetadata(t, app)) {
				t.Fatal("ordinary failure changed saved metadata")
			}
			memory, store, _ := transferCommitDirectories(t, app)
			state, _ := app.backupStorage.deviceState("CONTROL")
			if memory != source || store != source || state != history {
				t.Fatalf("ordinary failure published memory: %q %q %+v", memory, store, state)
			}
			if _, err := app.backupStorage.stores[point.StoreID].Snapshot(); err != nil {
				t.Fatal("source store not released:", err)
			}
			assertTransferSourceIdle(t, app)
			if name != "verify" {
				if _, err := os.Stat(destination); err != nil {
					t.Fatal("verified copy was not kept:", err)
				}
				if err := app.transferBackupDirectory(context.Background(), "CONTROL", destination); !errors.Is(err, os.ErrExist) {
					t.Fatalf("kept copy was reused or overwritten: %v", err)
				}
			}
			again := filepath.Join(app.paths.BackupsRoot, "moved-again")
			if err := app.transferBackupDirectory(context.Background(), "CONTROL", again); err != nil {
				t.Fatal(err)
			}
			transferCommitMoved(t, app, point, again)
		})
	}
}

func TestBackupTransferCommitUncertainFencesUntilRestartRollsForward(t *testing.T) {
	for _, name := range []string{"create:COMMIT:before", "rename:history-stores.json:before", "rename:backup_configs.json:after", "create:DONE:before"} {
		t.Run(name, func(t *testing.T) {
			app, point, destination := transferCommitFixture(t)
			history, _ := app.backupStorage.deviceState("CONTROL")
			source := app.configs["CONTROL"].BackupDirectory
			before := transferCommitTree(t, source)
			injected, reached := errors.New("injected"), false
			err := app.transferBackupDirectoryWithStep(context.Background(), "CONTROL", destination, func(step string) error {
				if step != name {
					return nil
				}
				reached = true
				return injected
			})
			if !reached || !errors.Is(err, errBackupTransferCommitUncertain) {
				t.Fatalf("reached=%v err=%v", reached, err)
			}
			if flags := transferCommitUncertainFlags(app); flags != [5]bool{true, true, true, true, true} {
				t.Fatalf("uncertain commit left a writer open: %v", flags)
			}
			app.mu.RLock()
			memory := app.configs["CONTROL"].BackupDirectory
			app.mu.RUnlock()
			app.configStore.mu.Lock()
			store := app.configStore.configs["CONTROL"].BackupDirectory
			app.configStore.mu.Unlock()
			app.backupStorage.mu.Lock()
			state := app.backupStorage.locations.Devices["CONTROL"]
			app.backupStorage.mu.Unlock()
			if memory != source || store != source || state != history {
				t.Fatalf("uncertain commit published memory: %q %q %+v", memory, store, state)
			}
			if held, err := app.holdBackupTransferSource(context.Background(), "CONTROL"); held != nil || !errors.Is(err, errBackupTransferCommitUncertain) {
				t.Fatalf("another transfer admitted: %v", err)
			}
			if _, err := app.beginBackupJob("CONTROL", "", "", false); err == nil {
				t.Fatal("backup admitted after uncertain commit")
			}
			if after := transferCommitTree(t, source, "moved"); !reflect.DeepEqual(before, after) {
				t.Fatal("uncertain commit changed or removed source data")
			}
			if _, err := os.Stat(destination); err != nil {
				t.Fatal("copy removed after uncertain commit:", err)
			}

			restarted := transferCommitRestart(t, app)
			if name == "create:COMMIT:before" {
				// No decision was recorded, so startup keeps the old location.
				memory, store, disk := transferCommitDirectories(t, restarted)
				state, err := restarted.backupStorage.deviceState("CONTROL")
				if memory != source || store != source || disk != source || err != nil || state != history {
					t.Fatalf("undecided commit not read as before: %q %q %q %+v %v", memory, store, disk, state, err)
				}
				if _, ok := historyPoints(t, restarted)[point.ID]; !ok {
					t.Fatal("old location lost its point")
				}
				return
			}
			if flags := transferCommitUncertainFlags(restarted); flags != [5]bool{} {
				t.Fatalf("recovered application still fenced: %v", flags)
			}
			transferCommitMoved(t, restarted, point, destination)
		})
	}
}

func TestBackupTransferCommitKeepsSettingsSavedDuringCopy(t *testing.T) {
	app, point, destination := transferCommitFixture(t)
	err := app.transferBackupDirectoryWithStep(context.Background(), "CONTROL", destination, func(step string) error {
		if step != "commit" {
			return nil
		}
		app.mu.Lock()
		app.configs["CONTROL"].MinBatteryLevel = 37
		app.mu.Unlock()
		return app.saveConfigs()
	})
	if err != nil {
		t.Fatal(err)
	}
	app.mu.RLock()
	memory := app.configs["CONTROL"].MinBatteryLevel
	app.mu.RUnlock()
	configs, _, _, err := app.configStore.decode(transferCommitMetadata(t, app)["backup_configs.json"])
	if err != nil || memory != 37 || configs["CONTROL"].MinBatteryLevel != 37 {
		t.Fatalf("settings saved during the copy were overwritten: memory=%d disk=%d err=%v", memory, configs["CONTROL"].MinBatteryLevel, err)
	}
	data, err := os.ReadFile(filepath.Join(destination, portableConfigName("CONTROL")))
	var portable portableDeviceConfig
	if err != nil || decodeStrictJSON(data, &portable) != nil || portable.MinBatteryLevel != 37 {
		t.Fatal("portable configuration misses the latest settings", err)
	}
	transferCommitMoved(t, app, point, destination)
}

func TestBackupTransferCommitRejectsLocationChangedDuringCopy(t *testing.T) {
	app, point, destination := transferCommitFixture(t)
	source := app.configs["CONTROL"].BackupDirectory
	elsewhere := filepath.Join(app.paths.BackupsRoot, "elsewhere")
	if err := os.Mkdir(elsewhere, 0755); err != nil {
		t.Fatal(err)
	}
	err := app.transferBackupDirectoryWithStep(context.Background(), "CONTROL", destination, func(step string) error {
		if step != "commit" {
			return nil
		}
		app.mu.Lock()
		app.configs["CONTROL"].BackupDirectory = elsewhere
		app.mu.Unlock()
		return app.saveConfigs()
	})
	if !errors.Is(err, backupstore.ErrChanged) {
		t.Fatalf("stale source accepted: %v", err)
	}
	if flags := transferCommitUncertainFlags(app); flags != [5]bool{} {
		t.Fatalf("rejected transfer fenced the application: %v", flags)
	}
	memory, store, disk := transferCommitDirectories(t, app)
	state, _ := app.backupStorage.deviceState("CONTROL")
	if memory != elsewhere || store != elsewhere || disk != elsewhere || state.Root != source || state.StoreID != point.StoreID {
		t.Fatalf("rejected transfer changed saved state: %q %q %q %+v", memory, store, disk, state)
	}
	assertTransferSourceIdle(t, app)
}

func TestBackupTransferCommitWithoutHistoryStorage(t *testing.T) {
	app := newBackupControlTestApp(t)
	if err := app.saveConfigs(); err != nil {
		t.Fatal(err)
	}
	source := app.configs["CONTROL"].BackupDirectory
	writeHistoryBackup(t, filepath.Join(source, "CONTROL"), "finished", "current only")
	destination := filepath.Join(app.paths.BackupsRoot, "moved")
	if err := app.transferBackupDirectory(context.Background(), "CONTROL", destination); err != nil {
		t.Fatal(err)
	}
	memory, store, disk := transferCommitDirectories(t, app)
	if memory != destination || store != destination || disk != destination {
		t.Fatalf("saved location: %q %q %q", memory, store, disk)
	}
	for _, root := range []string{source, destination} {
		if data, err := os.ReadFile(filepath.Join(root, "CONTROL", "payload")); err != nil || string(data) != "current only" {
			t.Fatalf("current backup missing below %s: %v", root, err)
		}
	}
	if _, err := os.Stat(filepath.Join(app.paths.ConfigsRoot, "history-stores.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("registry created without history storage", err)
	}
	assertTransferSourceIdle(t, app)
}

func TestBackupTransferCommitRejectsUnsafeDestinations(t *testing.T) {
	app, point, _ := transferCommitFixture(t)
	source := app.configs["CONTROL"].BackupDirectory
	before := transferCommitTree(t, source)
	metadata := transferCommitMetadata(t, app)
	outside := filepath.Join(t.TempDir(), "outside")
	for name, tc := range map[string][2]string{
		"relative":       {"CONTROL", "moved"},
		"unclean":        {"CONTROL", source + "/nested/../moved"},
		"outside roots":  {"CONTROL", outside},
		"reserved name":  {"CONTROL", filepath.Join(source, ".iosbackup-history", "moved")},
		"invalid device": {"../CONTROL", filepath.Join(source, "moved")},
		"unknown device": {"MISSING", filepath.Join(source, "moved")},
		"missing parent": {"CONTROL", filepath.Join(source, "absent", "moved")},
		"inside source":  {"CONTROL", filepath.Join(source, "CONTROL", "moved")},
	} {
		if err := app.transferBackupDirectory(context.Background(), tc[0], tc[1]); err == nil || errors.Is(err, errBackupTransferCommitUncertain) {
			t.Errorf("%s: err=%v", name, err)
		}
	}
	if _, err := os.Stat(outside); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("directory created outside the allowed roots", err)
	}
	if !reflect.DeepEqual(before, transferCommitTree(t, source)) || !reflect.DeepEqual(metadata, transferCommitMetadata(t, app)) {
		t.Fatal("rejected destination changed data or metadata")
	}
	if flags := transferCommitUncertainFlags(app); flags != [5]bool{} {
		t.Fatalf("rejected destination fenced the application: %v", flags)
	}
	if _, err := app.backupStorage.stores[point.StoreID].Snapshot(); err != nil {
		t.Fatal(err)
	}
	assertTransferSourceIdle(t, app)
}
