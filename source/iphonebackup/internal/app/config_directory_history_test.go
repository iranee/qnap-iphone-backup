package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func directoryHistoryFixture(t *testing.T) (*backupConfigStore, backupConfig, []string) {
	t.Helper()
	root := t.TempDir()
	roots := []string{filepath.Join(root, "A"), filepath.Join(root, "B"), filepath.Join(root, "C")}
	s := newBackupConfigStore(filepath.Join(t.TempDir(), "configs.json"), []string{root})
	cfg := validBackupConfig(root)
	cfg.BackupDirectory = roots[0]
	cfg.RegistrationState = registrationRegistered
	if err := s.Put(cfg); err != nil {
		t.Fatal(err)
	}
	return s, cfg, roots
}

func assertDirectoryHistory(t *testing.T, s *backupConfigStore, udid string, want []string) {
	t.Helper()
	if got := s.previousDirectoriesFor(udid); !reflect.DeepEqual(got, want) {
		t.Fatalf("history for %s = %q, want %q", udid, got, want)
	}
}

func readDirectoryEnvelope(t *testing.T, path string) backupConfigEnvelope {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var envelope backupConfigEnvelope
	if err := decodeStrictJSON(data, &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope
}

func writeDirectoryEnvelope(t *testing.T, path string, envelope backupConfigEnvelope) {
	t.Helper()
	data, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestConfigDirectoryHistorySwitchRestartSource(t *testing.T) {
	app := newBackupControlTestApp(t)
	// Isolate the original backup trees from portable metadata writes.
	app.configStore.syncPortable = nil
	root := app.paths.BackupsRoot
	roots := []string{filepath.Join(root, "A", "backups"), filepath.Join(root, "B", "backups"), filepath.Join(root, "C", "backups")}
	for _, path := range roots {
		for _, udid := range []string{"CONTROL", "OTHER"} {
			dir := filepath.Join(path, udid)
			writeHistoryBackup(t, dir, "finished", path+udid)
			if err := os.MkdirAll(filepath.Join(dir, "same", "nested"), 0750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "same", "nested", "file"), []byte(path+udid), 0640); err != nil {
				t.Fatal(err)
			}
		}
	}
	assertUnchanged := currentMediaUnchanged(t, root)
	defer assertUnchanged()
	cfg := *app.configs["CONTROL"]
	cfg.BackupDirectory = roots[0]
	if err := app.configStore.Put(cfg); err != nil {
		t.Fatal(err)
	}
	app.configs[cfg.UDID] = &cfg
	handler := app.setupRoutes()
	for _, path := range roots[1:] {
		w := historyRequest(t, app, handler, "POST", "/api/save-config/CONTROL", map[string]any{"backup_directory": path})
		if w.Code != http.StatusOK {
			t.Fatal("directory switch failed", w.Code, w.Body)
		}
	}
	assertDirectoryHistory(t, app.configStore, cfg.UDID, roots[:2])
	// Only C remains an allowed share on restart; A/B must still be retained.
	reloaded := newBackupConfigStore(app.configStore.path, []string{roots[2]})
	configs, err := reloaded.Load()
	if err != nil {
		t.Fatal(err)
	}
	app.configStore = reloaded
	current := configs[cfg.UDID]
	app.configs[cfg.UDID] = &current
	source, err := app.holdBackupTransferSource(context.Background(), cfg.UDID)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if len(source.Stores) != 0 || len(source.Legacy) != 3 || source.Config != current {
		t.Fatalf("legacy-only source incomplete: %+v", source)
	}
	seen := make(map[string]bool)
	for _, entry := range source.Legacy {
		if seen[entry.Root] || entry.Directory != filepath.Join(entry.Root, cfg.UDID) {
			t.Fatal("duplicate or mixed directory", entry)
		}
		seen[entry.Root] = true
		for _, name := range []string{"payload", filepath.Join("same", "nested", "file")} {
			data, err := os.ReadFile(filepath.Join(entry.Directory, name))
			if err != nil || string(data) != entry.Root+cfg.UDID {
				t.Fatal("same relative path mixed between roots/devices", entry, err)
			}
		}
	}
	for _, path := range roots {
		if !seen[path] {
			t.Fatal("old root omitted", path)
		}
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	assertTransferSourceIdle(t, app)
}

func TestConfigDirectoryHistoryEditsDedupAndCopies(t *testing.T) {
	s, cfg, roots := directoryHistoryFixture(t)
	assertDirectoryHistory(t, s, cfg.UDID, nil)
	for _, path := range []string{roots[1], roots[0], roots[1], roots[2], roots[2]} {
		cfg.BackupDirectory = path
		if err := s.Put(cfg); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		cfg.MinBatteryLevel++
		if err := s.Put(cfg); err != nil {
			t.Fatal(err)
		}
	}
	assertDirectoryHistory(t, s, cfg.UDID, roots[:2])
	copy := s.previousDirectoriesFor(cfg.UDID)
	copy[0] = "/not-published"
	clone := clonePreviousDirectories(s.previousDirectories)
	clone[cfg.UDID][1] = "/also-not-published"
	clone["OTHER"] = []string{"/not-registered"}
	data, err := json.Marshal(readDirectoryEnvelope(t, s.path))
	if err != nil {
		t.Fatal(err)
	}
	_, decoded, legacy, err := s.decode(data)
	if err != nil || legacy {
		t.Fatal("decode failed", err)
	}
	decoded[cfg.UDID][0] = "/decode-must-be-pure"
	assertDirectoryHistory(t, s, cfg.UDID, roots[:2])
	if len(s.configs) != 1 || len(s.previousDirectories) != 1 {
		t.Fatal("copy changed store or created a registration")
	}
	// Saving metadata must not create any of the absent backup roots.
	for _, path := range roots {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("metadata save touched backup roots", path, err)
		}
	}
}

func TestConfigDirectoryHistoryDeleteReplaceRegistration(t *testing.T) {
	s, cfg, roots := directoryHistoryFixture(t)
	other := cfg
	other.UDID = "OTHER"
	if err := s.Put(other); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(cfg.UDID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(cfg.UDID); err != nil {
		t.Fatal(err)
	}
	assertDirectoryHistory(t, s, cfg.UDID, roots[:1])
	cfg.BackupDirectory = roots[1]
	if err := s.putRegistration(cfg, func() bool { return true }); err != nil {
		t.Fatal(err)
	}
	cfg.BackupDirectory = roots[2]
	if err := s.putRegistration(cfg, func() bool { return true }); err != nil {
		t.Fatal(err)
	}
	assertDirectoryHistory(t, s, cfg.UDID, roots[:2])
	if err := s.Replace(map[string]backupConfig{}); err != nil {
		t.Fatal(err)
	}
	assertDirectoryHistory(t, s, cfg.UDID, roots)
	assertDirectoryHistory(t, s, other.UDID, roots[:1])
	reloaded := newBackupConfigStore(s.path, s.allowedRoots)
	configs, err := reloaded.Load()
	if err != nil || len(configs) != 0 {
		t.Fatal("history registered deleted devices", err)
	}
	if err := reloaded.putRegistration(cfg, func() bool { return true }); err != nil {
		t.Fatal(err)
	}
	assertDirectoryHistory(t, reloaded, cfg.UDID, roots)
	assertDirectoryHistory(t, reloaded, other.UDID, roots[:1])
	if len(reloaded.configs) != 1 || !reflect.DeepEqual(readDirectoryEnvelope(t, reloaded.path), readDirectoryEnvelope(t, reloaded.lastGoodPath)) {
		t.Fatal("registration erased history or changed last-good semantics")
	}
}

func TestConfigDirectoryHistoryFailedSaveDoesNotPublish(t *testing.T) {
	for _, operation := range []string{"put", "delete", "replace"} {
		for _, target := range []string{"main", "last-good"} {
			t.Run(operation+"/"+target, func(t *testing.T) {
				s, cfg, roots := directoryHistoryFixture(t)
				cfg.BackupDirectory = roots[1]
				if err := s.Put(cfg); err != nil {
					t.Fatal(err)
				}
				before := readDirectoryEnvelope(t, s.path)
				failure := errors.New("synthetic config failure")
				s.writeAtomic = func(path string, data []byte, mode os.FileMode) error {
					if target == "main" && path == s.path || target == "last-good" && path == s.lastGoodPath {
						return failure
					}
					return writeFileAtomic(path, data, mode)
				}
				cfg.BackupDirectory = roots[2]
				var err error
				switch operation {
				case "put":
					err = s.Put(cfg)
				case "delete":
					err = s.Delete(cfg.UDID)
				case "replace":
					err = s.Replace(map[string]backupConfig{})
				}
				if !errors.Is(err, failure) {
					t.Fatal("expected write failure", err)
				}
				assertDirectoryHistory(t, s, cfg.UDID, roots[:1])
				if !reflect.DeepEqual(s.configs, before.Configs) || !reflect.DeepEqual(readDirectoryEnvelope(t, s.path), before) {
					t.Fatal("failed main commit published state")
				}
				lastGood := readDirectoryEnvelope(t, s.lastGoodPath)
				want := roots[:1]
				if target == "main" {
					want = roots[:2]
				}
				if !reflect.DeepEqual(lastGood.PreviousDirectories[cfg.UDID], want) {
					t.Fatal("last-good ordering changed", lastGood)
				}
				reloaded := newBackupConfigStore(s.path, s.allowedRoots)
				if _, err := reloaded.Load(); err != nil {
					t.Fatal(err)
				}
				assertDirectoryHistory(t, reloaded, cfg.UDID, roots[:1])
			})
		}
	}
}

func TestConfigDirectoryHistoryRegistrationCommitBoundary(t *testing.T) {
	for _, mode := range []string{"stage", "consent", "main", "last-good"} {
		t.Run(mode, func(t *testing.T) {
			s, cfg, roots := directoryHistoryFixture(t)
			cfg.BackupDirectory = roots[1]
			if err := s.Put(cfg); err != nil {
				t.Fatal(err)
			}
			before := readDirectoryEnvelope(t, s.path)
			failure := errors.New("synthetic registration failure")
			if mode == "main" {
				s.path = filepath.Join(filepath.Dir(s.path), "directory-blocks-rename")
				if err := os.Mkdir(s.path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			s.writeAtomic = func(path string, data []byte, perm os.FileMode) error {
				if mode == "stage" && strings.HasPrefix(filepath.Base(path), ".registration-") || mode == "last-good" && path == s.lastGoodPath {
					return failure
				}
				return writeFileAtomic(path, data, perm)
			}
			cfg.BackupDirectory = roots[2]
			checked := false
			err := s.putRegistration(cfg, func() bool {
				checked = true
				// Callback runs under store.mu; inspect without relocking.
				if !reflect.DeepEqual(s.previousDirectories, before.PreviousDirectories) || !reflect.DeepEqual(readDirectoryEnvelope(t, s.lastGoodPath), before) {
					t.Fatal("registration history published before consent/main commit")
				}
				return mode != "consent"
			})
			if checked != (mode != "stage") {
				t.Fatal("stage/consent order changed")
			}
			if mode == "last-good" {
				if err != nil {
					t.Fatal("post-commit cache error reported as registration failure", err)
				}
				assertDirectoryHistory(t, s, cfg.UDID, roots[:2])
				if !reflect.DeepEqual(readDirectoryEnvelope(t, s.path).PreviousDirectories, s.previousDirectories) {
					t.Fatal("main history missing after registration commit")
				}
			} else {
				if err == nil {
					t.Fatal("registration failure accepted")
				}
				assertDirectoryHistory(t, s, cfg.UDID, roots[:1])
				if !reflect.DeepEqual(s.configs, before.Configs) {
					t.Fatal("failed registration published config")
				}
			}
			if !reflect.DeepEqual(readDirectoryEnvelope(t, s.lastGoodPath), before) {
				t.Fatal("uncommitted registration reached last-good")
			}
		})
	}
}

func TestConfigDirectoryHistoryLoadSelectionAndLegacy(t *testing.T) {
	for _, mode := range []string{"main", "fallback", "native-fail-closed", "future-schema", "legacy-main", "legacy-fallback", "old-envelope", "missing"} {
		t.Run(mode, func(t *testing.T) {
			s, cfg, roots := directoryHistoryFixture(t)
			cfg.BackupDirectory = roots[1]
			if err := s.Put(cfg); err != nil {
				t.Fatal(err)
			}
			main := readDirectoryEnvelope(t, s.path)
			fallback := main
			fallback.PreviousDirectories = map[string][]string{cfg.UDID: roots[:2]}
			writeDirectoryEnvelope(t, s.lastGoodPath, fallback)
			reloaded := newBackupConfigStore(s.path, s.allowedRoots)
			reloaded.previousDirectories = map[string][]string{"STALE": {roots[2]}}
			var replacement []byte
			want := roots[:1]
			switch mode {
			case "fallback", "native-fail-closed", "legacy-fallback":
				replacement = []byte("broken")
				want = roots[:2]
				if mode == "native-fail-closed" {
					reloaded.syncUSBRegistered = func([]byte) error { t.Fatal("fallback reached USB registration"); return nil }
				}
				if mode == "legacy-fallback" {
					data, _ := json.Marshal(main.Configs)
					if err := writeFileAtomic(s.lastGoodPath, data, 0600); err != nil {
						t.Fatal(err)
					}
					want = nil
				}
			case "future-schema":
				replacement = []byte(`{"schema_version":999,"configs":{}}`)
			case "legacy-main":
				replacement, _ = json.Marshal(main.Configs)
				want = nil
			case "old-envelope":
				main.PreviousDirectories = nil
				replacement, _ = json.Marshal(main)
				want = nil
			case "missing":
				if err := os.Remove(s.path); err != nil {
					t.Fatal(err)
				}
				want = nil
			}
			if replacement != nil {
				if err := writeFileAtomic(s.path, replacement, 0600); err != nil {
					t.Fatal(err)
				}
			}
			configs, err := reloaded.Load()
			if mode == "native-fail-closed" || mode == "future-schema" {
				if err == nil || len(reloaded.previousDirectories) != 1 {
					t.Fatal("failed load published history", err)
				}
				assertDirectoryHistory(t, reloaded, "STALE", roots[2:])
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			assertDirectoryHistory(t, reloaded, cfg.UDID, want)
			assertDirectoryHistory(t, reloaded, "STALE", nil)
			if mode == "missing" && len(configs) != 0 {
				t.Fatal("missing main resurrected last-good registration")
			}
			if mode == "fallback" || mode == "legacy-fallback" {
				data, err := os.ReadFile(s.path)
				if err != nil || !bytes.Equal(data, replacement) {
					t.Fatal("fallback overwrote damaged main", err)
				}
			}
			if mode == "legacy-main" && len(readDirectoryEnvelope(t, s.path).PreviousDirectories) != 0 {
				t.Fatal("legacy migration captured stale in-memory history")
			}
		})
	}
}

func TestConfigDirectoryHistoryDecodeValidation(t *testing.T) {
	s, cfg, roots := directoryHistoryFixture(t)
	for name, directories := range map[string]map[string][]string{
		"udid":               {"../OTHER": roots[:1]},
		"empty":              {cfg.UDID: {""}},
		"relative":           {cfg.UDID: {"relative/root"}},
		"unclean":            {cfg.UDID: {roots[0] + "/../A"}},
		"trailing-slash":     {cfg.UDID: {roots[0] + "/"}},
		"nul":                {cfg.UDID: {roots[0] + "\x00"}},
		"history-namespace":  {cfg.UDID: {filepath.Join(roots[0], ".iosbackup-history", "v1")}},
		"unpacked-namespace": {cfg.UDID: {filepath.Join(roots[0], ".iosbackup-unpacked")}},
		"duplicate":          {cfg.UDID: {roots[0], roots[0]}},
	} {
		t.Run(name, func(t *testing.T) {
			data, _ := json.Marshal(backupConfigEnvelope{SchemaVersion: 1, Configs: map[string]backupConfig{cfg.UDID: cfg}, PreviousDirectories: directories})
			if _, _, _, err := s.decode(data); err == nil {
				t.Fatal("invalid history accepted")
			}
			assertDirectoryHistory(t, s, cfg.UDID, nil)
		})
	}
	for _, data := range []string{
		`{"schema_version":1,"configs":{},"previous_directories":{},"unknown":true}`,
		`{"schema_version":1,"configs":{},"previous_directories":{"DEVICE":"/wrong-type"}}`,
		`{"schema_version":1,"configs":{},"previous_directories":{}} {}`,
	} {
		if _, _, _, err := s.decode([]byte(data)); err == nil {
			t.Fatal("strict decoding relaxed", data)
		}
	}
	// A symlink loop outside current shares proves history validation is lexical:
	// resolving it would fail, even though the stored absolute path is well-formed.
	outside := t.TempDir()
	loop := filepath.Join(outside, "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	assertUnchanged := currentMediaUnchanged(t, outside)
	defer assertUnchanged()
	directories := map[string][]string{"DELETED": {filepath.Join(outside, "offline"), loop}, cfg.UDID: {loop}}
	data, _ := json.Marshal(backupConfigEnvelope{SchemaVersion: 1, Configs: map[string]backupConfig{cfg.UDID: cfg}, PreviousDirectories: directories})
	configs, got, legacy, err := s.decode(data)
	if err != nil || legacy || len(configs) != 1 || !reflect.DeepEqual(got, directories) {
		t.Fatal("offline/out-of-share history rejected or registered", got, err)
	}
	// The hold-state probe must not publish history from the inspected file.
	probe := filepath.Join(t.TempDir(), "probe.json")
	if err := os.WriteFile(probe, data, 0600); err != nil {
		t.Fatal(err)
	}
	app := &application{configStore: s}
	if got := app.readBackupHoldOnDisk(probe, cfg.UDID, cfg.AutoBackupHoldVersion); got != "released" {
		t.Fatal("hold decode failed", got)
	}
	if len(s.previousDirectories) != 0 {
		t.Fatal("read-only decode published history")
	}
}

func TestConfigDirectoryHistoryPortableAndRequestBoundary(t *testing.T) {
	app := newBackupControlTestApp(t)
	cfg := *app.configs["CONTROL"]
	roots := []string{filepath.Join(app.paths.BackupsRoot, "old"), filepath.Join(app.paths.BackupsRoot, "new")}
	for _, path := range roots {
		writeHistoryBackup(t, filepath.Join(path, cfg.UDID), "finished", path)
	}
	for _, path := range roots {
		cfg.BackupDirectory = path
		if err := app.configStore.Put(cfg); err != nil {
			t.Fatal(err)
		}
		if err := app.configStore.portableError(cfg.UDID); err != nil {
			t.Fatal(err)
		}
	}
	app.configs[cfg.UDID] = &cfg
	assertUnchanged := currentMediaUnchanged(t, app.paths.BackupsRoot)
	defer assertUnchanged()
	assertDirectoryHistory(t, app.configStore, cfg.UDID, roots[:1])
	for _, path := range roots {
		data, err := os.ReadFile(filepath.Join(path, portableConfigName(cfg.UDID)))
		var portable portableDeviceConfig
		if err != nil || decodeStrictJSON(data, &portable) != nil {
			t.Fatal("portable config invalid", err)
		}
		for _, forbidden := range append([]string{"previous_directories", "backup_directory"}, roots...) {
			if bytes.Contains(data, []byte(forbidden)) {
				t.Fatal("local directory history leaked into portable settings", forbidden)
			}
		}
	}
	before, err := os.ReadFile(app.configStore.path)
	if err != nil {
		t.Fatal(err)
	}
	w := historyRequest(t, app, app.setupRoutes(), "POST", "/api/save-config/CONTROL", map[string]any{"previous_directories": map[string][]string{"UNKNOWN": roots}})
	if w.Code != http.StatusBadRequest {
		t.Fatal("save-config accepted private history", w.Code, w.Body)
	}
	after, err := os.ReadFile(app.configStore.path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("rejected request changed config", err)
	}
}

func TestConfigDirectoryHistoryDoesNotAdmitUnknownOrRemoved(t *testing.T) {
	for _, removed := range []bool{false, true} {
		t.Run(map[bool]string{false: "unknown", true: "removed"}[removed], func(t *testing.T) {
			app := newBackupControlTestApp(t)
			app.configStore.syncPortable = nil
			cfg := *app.configs["CONTROL"]
			writeHistoryBackup(t, filepath.Join(cfg.BackupDirectory, cfg.UDID), "finished", "unchanged")
			assertUnchanged := currentMediaUnchanged(t, cfg.BackupDirectory)
			defer assertUnchanged()
			if err := app.configStore.Put(cfg); err != nil {
				t.Fatal(err)
			}
			if err := app.configStore.Delete(cfg.UDID); err != nil {
				t.Fatal(err)
			}
			if removed {
				now := time.Now()
				cfg.RemovedAt = &now
				if err := app.configStore.Put(cfg); err != nil {
					t.Fatal(err)
				}
			}
			reloaded := newBackupConfigStore(app.configStore.path, []string{cfg.BackupDirectory})
			configs, err := reloaded.Load()
			if err != nil {
				t.Fatal(err)
			}
			app.configStore = reloaded
			delete(app.configs, cfg.UDID)
			if loaded, ok := configs[cfg.UDID]; ok {
				app.configs[cfg.UDID] = &loaded
			}
			assertDirectoryHistory(t, reloaded, cfg.UDID, []string{cfg.BackupDirectory})
			// A visible candidate/device plus local history is not an admission grant.
			source, err := app.holdBackupTransferSource(context.Background(), cfg.UDID)
			want := errDeviceNotFound
			if removed {
				want = errDeviceRemoved
			}
			if source != nil {
				source.Close()
				t.Fatal("history admitted device")
			}
			if !errors.Is(err, want) {
				t.Fatal("admission behavior changed", err)
			}
			assertTransferSourceIdle(t, app)
		})
	}
}
