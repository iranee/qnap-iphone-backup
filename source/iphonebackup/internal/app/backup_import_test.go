package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
)

const importTestInfo = `<plist><dict><key>Device Name</key><string>Old phone</string><key>Product Type</key><string>iPhone17,2</string><key>Product Version</key><string>26.1</string></dict></plist>`

func importTestFixture(t *testing.T) (*application, http.Handler) {
	t.Helper()
	a := historyTestApp(t)
	if err := a.initializeSecurity(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.closeHistoryHTTP)
	return a, a.setupRoutes()
}

// 在 folder 里建一份历史备份并提交一个备份点，然后关闭，模拟别处留下来的备份文件夹。
func importTestStore(t *testing.T, folder, udid, state string, leaveWork bool) (string, backupstore.Point) {
	t.Helper()
	id, err := backupstore.NewID()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(folder, ".iosbackup-history", "v1"), 0700); err != nil {
		t.Fatal(err)
	}
	store, err := backupstore.Create(filepath.Join(folder, ".iosbackup-history", "v1", udid), udid, id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	work, err := store.NewWork("import-fixture")
	if err != nil {
		t.Fatal(err)
	}
	writeHistoryBackup(t, work.Directory, "finished", "old payload")
	restoreSourceTestWrite(t, work.Directory, "Info.plist", importTestInfo)
	now := time.Now().UTC().Truncate(time.Second)
	check := "passed"
	if state != "normal" {
		check = "issues"
	}
	point, err := store.Commit(context.Background(), work.ID, backupstore.Point{
		Generation: backupstore.Generation{ID: strings.Repeat("b", 32), Kind: "unencrypted", CreatedAt: now},
		EpochID:    strings.Repeat("c", 32), CompletedAt: now, Day: now.Format("2006-01-02"), Timezone: "UTC", State: state,
		Check: backupstore.Check{State: check, Scope: "quick", CheckedAt: now},
	})
	if err != nil {
		t.Fatal(err)
	}
	if leaveWork {
		if _, err = store.NewWork("import-unfinished"); err != nil {
			t.Fatal(err)
		}
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	return id, point
}

func importTestSettings(t *testing.T, folder string, cfg backupConfig) {
	t.Helper()
	if err := os.MkdirAll(folder, 0755); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(portableConfigSnapshot(cfg), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(folder, portableConfigName(cfg.UDID)), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func importTestInspect(t *testing.T, a *application, h http.Handler, path string) (int, []backupImportCandidate, map[string]any) {
	t.Helper()
	w := historyRequest(t, a, h, http.MethodPost, "/api/backup-import/inspect", map[string]string{"path": path})
	var reply struct {
		Candidates []backupImportCandidate `json:"candidates"`
	}
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatalf("inspect reply: %v %s", err, w.Body.String())
	}
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, reply.Candidates, raw
}

func importTestApply(t *testing.T, a *application, h http.Handler, path, udid string) (int, map[string]any) {
	t.Helper()
	w := historyRequest(t, a, h, http.MethodPost, "/api/backup-import/apply", map[string]string{"path": path, "udid": udid})
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatalf("apply reply: %v %s", err, w.Body.String())
	}
	return w.Code, raw
}

func importTestOne(t *testing.T, a *application, h http.Handler, path string) backupImportCandidate {
	t.Helper()
	code, found, raw := importTestInspect(t, a, h, path)
	if code != http.StatusOK || len(found) != 1 {
		t.Fatalf("inspect %s: status=%d candidates=%d reply=%v", path, code, len(found), raw)
	}
	return found[0]
}

func TestBackupImportHistoryFolder(t *testing.T) {
	a, h := importTestFixture(t)
	const udid = "IMPORTED-DEVICE-0001"
	folder := filepath.Join(a.paths.BackupsRoot, "Old phone "+deviceFolderTail(udid))
	storeID, point := importTestStore(t, folder, udid, "normal", false)

	c := importTestOne(t, a, h, folder)
	if c.UDID != udid || c.Path != folder || c.Layout != "history" || !c.Importable || c.Reason != "" || c.Registered || c.HasSettings || c.Encrypted {
		t.Fatalf("candidate: %+v", c)
	}
	if c.Name != "Old phone" || c.DeviceType != "iPhone17,2" || c.ProductVersion != "26.1" {
		t.Fatalf("device information not read from the backup: %+v", c)
	}
	if c.PointCount != 1 || len(c.Points) != 1 || c.Points[0].ID != point.ID || c.Points[0].State != "normal" || c.LatestAt == nil || !c.LatestAt.Equal(point.CompletedAt) {
		t.Fatalf("backup information: %+v", c)
	}
	// 选上一级文件夹时往下找一层，路径要落在真正的设备文件夹上。
	if up := importTestOne(t, a, h, a.paths.BackupsRoot); up.UDID != udid || up.Path != folder || !up.Importable {
		t.Fatalf("parent folder scan: %+v", up)
	}

	code, raw := importTestApply(t, a, h, folder, udid)
	if code != http.StatusOK || raw["success"] != true || raw["code"] != i18n.ImportDone {
		t.Fatalf("apply: %d %v", code, raw)
	}
	a.mu.RLock()
	cfg, d := cloneBackupConfig(a.configs[udid]), a.devices[udid]
	a.mu.RUnlock()
	if cfg == nil || cfg.RegistrationState != registrationRegistered || cfg.BackupDirectory != folder || cfg.Name != "Old phone" {
		t.Fatalf("config: %+v", cfg)
	}
	if !cfg.History.Enabled || cfg.History.Count != 2 || cfg.AutoBackupEnabled || cfg.RestoreEnabled || !cfg.LastBackup.Equal(point.CompletedAt) {
		t.Fatalf("imported device must keep versions and stay passive: %+v", cfg)
	}
	if d == nil || d.IsOnline || d.Name != "Old phone" {
		t.Fatalf("device: %+v", d)
	}
	state, err := a.backupStorage.deviceState(udid)
	if err != nil || state.Phase != "active" || state.StoreID != storeID || state.LatestPoint != point.ID || state.Root != folder || state.Count != 2 || !state.MigrationDone {
		t.Fatalf("history state: %+v %v", state, err)
	}
	if registry, err := os.ReadFile(a.backupStorage.registry); err != nil || !strings.Contains(string(registry), storeID) {
		t.Fatalf("registry not persisted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(folder, portableConfigName(udid))); err != nil {
		t.Fatalf("settings copy not written beside the backup: %v", err)
	}
	if points := historyPoints(t, a); points[point.ID].ID != point.ID {
		t.Fatalf("imported point not served: %+v", points)
	}

	if code, raw = importTestApply(t, a, h, folder, udid); code != http.StatusConflict || raw["code"] != i18n.ImportAlreadyHere {
		t.Fatalf("second apply: %d %v", code, raw)
	}
	again := importTestOne(t, a, h, folder)
	if again.Importable || again.Reason != i18n.ImportAlreadyHere || again.ReasonText == "" || !again.Registered || !again.HasSettings {
		t.Fatalf("inspect after import: %+v", again)
	}
}

func TestBackupImportReadsSettingsCopy(t *testing.T) {
	a, h := importTestFixture(t)
	const udid = "SETTINGS-DEVICE-0002"
	folder := filepath.Join(a.paths.BackupsRoot, "Travel")
	importTestStore(t, folder, udid, "normal", false)
	saved := *a.defaultBackupConfig(udid, "Travel phone")
	saved.DeviceType = "iPhone16,2"
	saved.ConnectionMode = "usb"
	saved.StartTime, saved.EndTime = "01:00", "06:00"
	saved.BackupInterval, saved.MinBatteryLevel, saved.OnlyWhenCharging = 48, 35, false
	saved.History = backupstore.Policy{Enabled: true, Count: 7}
	importTestSettings(t, folder, saved)

	c := importTestOne(t, a, h, folder)
	if !c.HasSettings || c.Settings == nil || c.Name != "Travel phone" || c.DeviceType != "iPhone16,2" || !c.Importable || c.Settings.History.Count != 7 {
		t.Fatalf("settings copy not read: %+v", c)
	}
	if code, raw := importTestApply(t, a, h, folder, udid); code != http.StatusOK {
		t.Fatalf("apply: %d %v", code, raw)
	}
	a.mu.RLock()
	cfg := cloneBackupConfig(a.configs[udid])
	a.mu.RUnlock()
	if cfg.Name != "Travel phone" || cfg.DeviceType != "iPhone16,2" || cfg.ConnectionMode != "usb" || cfg.StartTime != "01:00" || cfg.EndTime != "06:00" ||
		cfg.BackupInterval != 48 || cfg.MinBatteryLevel != 35 || cfg.OnlyWhenCharging || !cfg.History.Enabled || cfg.History.Count != 7 {
		t.Fatalf("settings not restored: %+v", cfg)
	}
	if cfg.AutoBackupEnabled || cfg.RestoreEnabled {
		t.Fatal("settings copy must not switch on automatic backup or restore")
	}
	if state, err := a.backupStorage.deviceState(udid); err != nil || state.Count != 7 {
		t.Fatalf("retention count: %+v %v", state, err)
	}
}

func TestBackupImportSettingsOnlyAndFlatFolders(t *testing.T) {
	a, h := importTestFixture(t)
	const only, flat = "SETTINGS-ONLY-0003", "FLAT-DEVICE-0004"
	onlyFolder := filepath.Join(a.paths.BackupsRoot, "Empty")
	saved := *a.defaultBackupConfig(only, "Spare phone")
	saved.History = backupstore.Policy{Enabled: true, Count: 5}
	importTestSettings(t, onlyFolder, saved)
	c := importTestOne(t, a, h, onlyFolder)
	if c.Layout != "none" || !c.HasSettings || !c.Importable || c.PointCount != 0 || c.Name != "Spare phone" {
		t.Fatalf("settings-only folder: %+v", c)
	}
	if code, raw := importTestApply(t, a, h, onlyFolder, only); code != http.StatusOK {
		t.Fatalf("apply settings only: %d %v", code, raw)
	}
	a.mu.RLock()
	cfg := cloneBackupConfig(a.configs[only])
	a.mu.RUnlock()
	if cfg.BackupDirectory != onlyFolder || !cfg.History.Enabled || cfg.History.Count != 5 || !cfg.LastBackup.IsZero() {
		t.Fatalf("settings-only config: %+v", cfg)
	}
	if state, _ := a.backupStorage.deviceState(only); state.EpochID != "" {
		t.Fatalf("no backup, so no history state expected: %+v", state)
	}

	flatFolder := filepath.Join(a.paths.BackupsRoot, "Flat")
	writeHistoryBackup(t, filepath.Join(flatFolder, flat), "finished", "flat payload")
	c = importTestOne(t, a, h, flatFolder)
	if c.Layout != "flat" || c.HasSettings || !c.Importable || c.PointCount != 1 || c.Name != "Phone" || c.Encrypted {
		t.Fatalf("flat folder: %+v", c)
	}
	if code, raw := importTestApply(t, a, h, flatFolder, flat); code != http.StatusOK {
		t.Fatalf("apply flat: %d %v", code, raw)
	}
	a.mu.RLock()
	cfg = cloneBackupConfig(a.configs[flat])
	a.mu.RUnlock()
	if cfg.BackupDirectory != flatFolder || cfg.History.Enabled || cfg.History.Count != 2 || cfg.RegistrationState != registrationRegistered {
		t.Fatalf("flat config: %+v", cfg)
	}
	if data, err := os.ReadFile(filepath.Join(flatFolder, flat, "payload")); err != nil || string(data) != "flat payload" {
		t.Fatalf("backup files must stay untouched: %v", err)
	}
	if again := importTestOne(t, a, h, flatFolder); again.Importable || again.Reason != i18n.ImportAlreadyHere {
		t.Fatalf("flat folder after import: %+v", again)
	}
}

func TestBackupImportRejections(t *testing.T) {
	a, h := importTestFixture(t)
	root := a.paths.BackupsRoot
	expect := func(name, folder, udid, reason string) {
		t.Helper()
		c := importTestOne(t, a, h, folder)
		if c.Importable || c.Reason != reason || c.ReasonText == "" {
			t.Fatalf("%s: inspect %+v", name, c)
		}
		if code, raw := importTestApply(t, a, h, folder, udid); code != http.StatusConflict || raw["code"] != reason {
			t.Fatalf("%s: apply %d %v", name, code, raw)
		}
		a.mu.RLock()
		cfg := a.configs[udid]
		a.mu.RUnlock()
		if cfg != nil && cfg.BackupDirectory == folder {
			t.Fatalf("%s: rejected import changed the configuration", name)
		}
	}

	importTestStore(t, filepath.Join(root, "Unfinished"), "UNFINISHED-0005", "normal", true)
	expect("unfinished work", filepath.Join(root, "Unfinished"), "UNFINISHED-0005", i18n.ImportStoreIncomplete)

	importTestStore(t, filepath.Join(root, "Pending"), "PENDING-0006", "pending", false)
	expect("no finished backup", filepath.Join(root, "Pending"), "PENDING-0006", i18n.ImportNoUsableBackup)

	importTestStore(t, filepath.Join(root, "Disabled"), "DISABLED-0007", "normal", false)
	disabled := *a.defaultBackupConfig("DISABLED-0007", "Disabled phone")
	disabled.History = backupstore.Policy{Enabled: false, Count: 2}
	importTestSettings(t, filepath.Join(root, "Disabled"), disabled)
	expect("versions switched off", filepath.Join(root, "Disabled"), "DISABLED-0007", i18n.ImportHistoryDisabled)

	usedID, _ := importTestStore(t, filepath.Join(root, "Used"), "USED-0008", "normal", false)
	a.backupStorage.mu.Lock()
	a.backupStorage.locations.Stores = append(a.backupStorage.locations.Stores, historyLocation{ID: usedID, UDID: "SOMEONE-ELSE", Path: filepath.Join(root, "elsewhere")})
	a.backupStorage.mu.Unlock()
	expect("store registered elsewhere", filepath.Join(root, "Used"), "USED-0008", i18n.ImportStoreInUse)
	a.backupStorage.mu.Lock()
	a.backupStorage.locations.Stores = a.backupStorage.locations.Stores[:len(a.backupStorage.locations.Stores)-1]
	a.backupStorage.mu.Unlock()

	historyCommand(t, a, "finished", "current", 0, nil)
	if err := a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	importTestStore(t, filepath.Join(root, "Second"), "CONTROL", "normal", false)
	expect("device already has history", filepath.Join(root, "Second"), "CONTROL", i18n.ImportDeviceHasHistory)

	importTestStore(t, filepath.Join(root, "Removed"), "REMOVED-0009", "normal", false)
	removed := a.defaultBackupConfig("REMOVED-0009", "Removed phone")
	removed.RegistrationState = registrationRegistered
	when := a.nowTime()
	removed.RemovedAt = &when
	a.mu.Lock()
	a.configs["REMOVED-0009"] = removed
	a.mu.Unlock()
	if c := importTestOne(t, a, h, filepath.Join(root, "Removed")); c.Importable || c.Reason != i18n.ImportDeviceRemoved {
		t.Fatalf("removed device: %+v", c)
	}
	if code, raw := importTestApply(t, a, h, filepath.Join(root, "Removed"), "REMOVED-0009"); code != http.StatusConflict {
		t.Fatalf("removed device apply: %d %v", code, raw)
	}

	empty := filepath.Join(root, "Nothing")
	if err := os.MkdirAll(empty, 0755); err != nil {
		t.Fatal(err)
	}
	if code, found, raw := importTestInspect(t, a, h, empty); code != http.StatusOK || len(found) != 0 || raw["candidates"] == nil {
		t.Fatalf("empty folder: %d %v", code, raw)
	}
	if code, raw := importTestApply(t, a, h, empty, "NOBODY-0010"); code != http.StatusConflict || raw["code"] != i18n.ImportNothingFound {
		t.Fatalf("empty folder apply: %d %v", code, raw)
	}

	outside := t.TempDir()
	importTestStore(t, outside, "OUTSIDE-0011", "normal", false)
	if code, _, raw := importTestInspect(t, a, h, outside); code != http.StatusBadRequest || raw["code"] != i18n.BackupDirectoryNotAllowed {
		t.Fatalf("folder outside the shared folders: %d %v", code, raw)
	}
	if code, raw := importTestApply(t, a, h, outside, "OUTSIDE-0011"); code == http.StatusOK {
		t.Fatalf("outside apply accepted: %v", raw)
	}
	for _, path := range []string{"", "relative/path", root + "/../escape"} {
		if code, _, _ := importTestInspect(t, a, h, path); code != http.StatusBadRequest {
			t.Fatalf("path %q accepted: %d", path, code)
		}
	}
	if code, _ := importTestApply(t, a, h, empty, "bad/udid"); code != http.StatusBadRequest {
		t.Fatalf("invalid udid: %d", code)
	}
	if w := historyRequest(t, a, h, http.MethodGet, "/api/backup-import/inspect", nil); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", w.Code)
	}
}

func TestBackupImportRollsBackWhenSettingsCannotBeSaved(t *testing.T) {
	a, _ := importTestFixture(t)
	const udid = "ROLLBACK-DEVICE-0012"
	folder := filepath.Join(a.paths.BackupsRoot, "Rollback")
	storeID, point := importTestStore(t, folder, udid, "normal", false)
	a.configStore.writeAtomic = func(string, []byte, os.FileMode) error { return errors.New("disk full") }
	if _, err := a.applyBackupImport(context.Background(), folder, udid, ""); err == nil || importErrorCode(err) != i18n.ImportFailed {
		t.Fatalf("failed save must fail the import: %v", err)
	}
	state, err := a.backupStorage.deviceState(udid)
	if err != nil || state.EpochID != "" {
		t.Fatalf("history state left behind: %+v %v", state, err)
	}
	a.backupStorage.mu.Lock()
	open, locations := a.backupStorage.stores[storeID] != nil, len(a.backupStorage.locations.Stores)
	a.backupStorage.mu.Unlock()
	if open || locations != 0 {
		t.Fatalf("registration left behind: open=%t locations=%d", open, locations)
	}
	if registry, err := os.ReadFile(a.backupStorage.registry); err != nil || strings.Contains(string(registry), storeID) {
		t.Fatalf("registry still lists the store: %v", err)
	}
	a.mu.RLock()
	cfg, d := a.configs[udid], a.devices[udid]
	a.mu.RUnlock()
	if cfg != nil || d != nil {
		t.Fatal("device published although settings were not saved")
	}

	a.configStore.writeAtomic = nil
	c, err := a.applyBackupImport(context.Background(), folder, udid, "")
	if err != nil || !c.Registered {
		t.Fatalf("retry: %+v %v", c, err)
	}
	if state, err = a.backupStorage.deviceState(udid); err != nil || state.StoreID != storeID || state.LatestPoint != point.ID {
		t.Fatalf("retry state: %+v %v", state, err)
	}
}

// 已登记、还没有备份记录的设备接回旧文件夹后，下一次备份要接着往里写，旧版本不能丢。
func TestBackupImportThenNextBackupKeepsOldVersion(t *testing.T) {
	a, _ := importTestFixture(t)
	folder := filepath.Join(a.paths.BackupsRoot, "Moved")
	storeID, old := importTestStore(t, folder, "CONTROL", "normal", false)
	a.mu.Lock()
	a.configs["CONTROL"].AutoBackupEnabled = true
	a.mu.Unlock()
	c, err := a.applyBackupImport(context.Background(), folder, "CONTROL", "")
	if err != nil || !c.Registered {
		t.Fatalf("import: %+v %v", c, err)
	}
	a.mu.RLock()
	cfg := cloneBackupConfig(a.configs["CONTROL"])
	a.mu.RUnlock()
	if cfg.BackupDirectory != folder || !cfg.History.Enabled || cfg.History.Count != 2 || !cfg.AutoBackupEnabled || cfg.Name != "Test phone" {
		t.Fatalf("registered device keeps its own switches and name: %+v", cfg)
	}
	generation, err := a.generationRegistry().historyGeneration("CONTROL", "")
	if err != nil || generation.ID != old.Generation.ID {
		t.Fatalf("imported generation not current: %+v %v", generation, err)
	}

	var dest string
	historyCommand(t, a, "finished", "new payload", 0, &dest)
	if err = a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(dest, folder+string(filepath.Separator)) {
		t.Fatalf("backup written outside the imported folder: %s", dest)
	}
	points := historyPoints(t, a)
	if len(points) != 2 || points[old.ID].State != "normal" {
		t.Fatalf("old version lost: %+v", points)
	}
	for _, p := range points {
		if p.StoreID != storeID {
			t.Fatalf("second store created: %+v", p)
		}
	}
	lease, err := a.backupStorage.stores[storeID].Acquire(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	file, err := lease.Root.Open("payload")
	if err != nil {
		lease.Close()
		t.Fatal(err)
	}
	data, err := io.ReadAll(file)
	file.Close()
	lease.Close()
	if err != nil || string(data) != "old payload" {
		t.Fatalf("old version changed: %q %v", data, err)
	}
}

func TestGenerationAdopt(t *testing.T) {
	a := historyTestApp(t)
	registry := a.generationRegistry()
	now := time.Now().UTC()
	plain := backupstore.Generation{ID: strings.Repeat("b", 32), Kind: "unencrypted", CreatedAt: now}
	if err := registry.adopt("ADOPT-PLAIN", []backupstore.Generation{plain}, plain.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got, err := registry.historyGeneration("ADOPT-PLAIN", ""); err != nil || got.ID != plain.ID {
		t.Fatalf("unencrypted generation not adopted as current: %+v %v", got, err)
	}
	if err := registry.adopt("ADOPT-PLAIN", []backupstore.Generation{plain}, plain.ID, ""); err != nil {
		t.Fatalf("repeat must be harmless: %v", err)
	}
	changed := plain
	changed.Kind = "unknown"
	if err := registry.adopt("ADOPT-PLAIN", []backupstore.Generation{changed}, plain.ID, ""); !errors.Is(err, backupstore.ErrConflict) {
		t.Fatalf("conflicting generation accepted: %v", err)
	}

	// 加密备份没给密码时只登记，不当作当前备份代，免得拿不到密钥就去做增量。
	secret := backupstore.Generation{ID: strings.Repeat("d", 32), Kind: "encrypted", CredentialRef: strings.Repeat("e", 32), CreatedAt: now}
	if err := registry.adopt("ADOPT-SECRET", []backupstore.Generation{secret}, secret.ID, ""); err != nil {
		t.Fatal(err)
	}
	state, err := registry.load("ADOPT-SECRET")
	if err != nil || state.Current != "" || state.Generations[secret.ID].ID != secret.ID {
		t.Fatalf("encrypted generation without password: %+v %v", state, err)
	}
	if err := registry.adopt("ADOPT-BAD", []backupstore.Generation{{ID: "short", Kind: "unencrypted", CreatedAt: now}}, "short", ""); !errors.Is(err, backupstore.ErrInvalid) {
		t.Fatalf("invalid generation accepted: %v", err)
	}
}

func TestPrepareDeviceFolderCreatesFolderAndSettingsCopy(t *testing.T) {
	a, _, root, _ := sharedDirectoryFixture(t)
	const udid = "FOLDER-DEVICE-0013"
	cfg := a.defaultBackupConfig(udid, "New phone")
	cfg.RegistrationState = registrationRegistered
	cfg.BackupDirectory = filepath.Join(root, "backups", "New phone "+deviceFolderTail(udid))
	if err := a.configStore.Put(*cfg); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.configs[udid] = cfg
	a.mu.Unlock()
	a.prepareDeviceFolder(udid)
	if info, err := os.Stat(cfg.BackupDirectory); err != nil || !info.IsDir() {
		t.Fatalf("device folder not created: %v", err)
	}
	parent, err := os.OpenRoot(cfg.BackupDirectory)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	portable, err := readPortableConfig(parent, udid)
	if err != nil || portable.Name != "New phone" || portable.UDID != udid {
		t.Fatalf("settings copy not readable: %+v %v", portable, err)
	}
	if err := a.configStore.portableError(udid); err != nil {
		t.Fatalf("stale settings-copy error: %v", err)
	}

	pending := a.defaultBackupConfig("PENDING-DEVICE-0014", "Candidate")
	pending.BackupDirectory = filepath.Join(root, "backups", "Candidate")
	a.mu.Lock()
	a.configs[pending.UDID] = pending
	a.mu.Unlock()
	a.prepareDeviceFolder(pending.UDID)
	if _, err := os.Stat(pending.BackupDirectory); !os.IsNotExist(err) {
		t.Fatal("folder created for a device that is not registered")
	}
	if _, err := readPortableConfig(parent, "MISSING-DEVICE"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing settings copy: %v", err)
	}
}
