package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"iphonebackup/internal/backupstore"
)

func completeRestoreFixture(t *testing.T) (*application, string, *atomic.Int32) {
	t.Helper()
	a, _, source := checkFixture(t)
	a.paths.ConfigsRoot = t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "Info.plist"), []byte(`<plist><dict><key>Device Name</key><string>Source phone</string><key>Unique Identifier</key><string>OFFLINE</string><key>Product Type</key><string>iPhone12,1</string><key>Product Version</key><string>18.1</string></dict></plist>`), 0755); err != nil {
		t.Fatal(err)
	}
	a.configs["OFFLINE"].DeviceType = "iPhone12,1"
	a.devices["TARGET"] = &device{UDID: "TARGET", Name: "Target phone", DeviceType: "iPhone17,3", Connection: connectionTypeDesc(connectTypeUSB), IsOnline: true}
	a.configs["TARGET"] = &backupConfig{UDID: "TARGET", RegistrationState: registrationRegistered, RestoreEnabled: true}
	a.manifestRows = checkRows()
	calls := &atomic.Int32{}
	a.streamCmdRunner = streamRunnerFunc(func(ctx context.Context, name string, args, env []string, stdout, stderr io.Writer) error {
		if name == cmdIdeviceInfo {
			_, err := io.WriteString(stdout, `<plist><dict><key>UniqueDeviceID</key><string>TARGET</string><key>DeviceName</key><string>Target phone</string><key>ActivationState</key><string>Activated</string><key>ProductType</key><string>iPhone17,3</string><key>ProductVersion</key><string>18.2</string><key>TotalDiskCapacity</key><integer>10000000000</integer><key>AmountDataAvailable</key><integer>5000000000</integer></dict></plist>`)
			return err
		}
		if name != cmdIdevicebackup2 {
			return errors.New("unexpected command")
		}
		if len(args) == 1 && args[0] == "--version" {
			_, err := io.WriteString(stdout, "idevicebackup2 IOSBACKUP_RESTORE_PRESERVE_V1")
			return err
		}
		if !strings.Contains(strings.Join(env, "\n"), "IOSBACKUP_RESTORE_PRESERVE=1") {
			return errors.New("restore preservation disabled")
		}
		calls.Add(1)
		var parent string
		for i, v := range args {
			if v == "restore" && i+1 < len(args) {
				parent = args[i+1]
			}
		}
		want := []string{"-u", "TARGET", "-s", "OFFLINE", "restore", parent, "--system", "--settings"}
		if !slices.Equal(args, want) {
			return fmt.Errorf("incorrect restore args: %q, want %q", args, want)
		}
		if parent == "" || !strings.HasPrefix(parent, filepath.Join(a.paths.ConfigsRoot, "restore-work")) {
			return errors.New("restore escaped work directory")
		}
		return os.WriteFile(filepath.Join(parent, "OFFLINE", "tool-output"), []byte("synthetic restore writes only its copy"), 0755)
	})
	t.Cleanup(func() { a.restoreWorkers.Wait() })
	return a, source, calls
}
func restoreJSONRequest(t *testing.T, a *application, handler http.HandlerFunc, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := withCSRF(httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(encoded))))
	w := httptest.NewRecorder()
	handler(w, r)
	return w
}
func restoreSelectionFixture() restoreSelection {
	return restoreSelection{BackupID: "latest:OFFLINE", SourceDeviceID: "OFFLINE", TargetDeviceID: "TARGET", Transport: "usb", Reviewed: true}
}
func restorePreviewToken(t *testing.T, a *application) string {
	t.Helper()
	w := restoreJSONRequest(t, a, a.handleRestorePreview, "/api/restore-preview", restoreSelectionFixture())
	if w.Code != 200 {
		t.Fatalf("preview=%d %s", w.Code, w.Body.String())
	}
	var body struct {
		Confirmation string `json:"confirmation"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Confirmation) != 64 {
		t.Fatal("missing confirmation")
	}
	return body.Confirmation
}

// Replace only the synthetic target reply; every other command remains trapped
// by completeRestoreFixture. The raw field also exercises missing/wrong types.
func completeRestoreVersionInfo(t *testing.T, a *application) (*atomic.Value, *atomic.Int32) {
	t.Helper()
	field, reads := &atomic.Value{}, &atomic.Int32{}
	field.Store(`<key>ProductVersion</key><string>18.2</string>`)
	original := a.streamCmdRunner
	a.streamCmdRunner = streamRunnerFunc(func(ctx context.Context, name string, args, env []string, stdout, stderr io.Writer) error {
		if name != cmdIdeviceInfo {
			return original.Run(ctx, name, args, env, stdout, stderr)
		}
		reads.Add(1)
		if !slices.Equal(args, []string{"-u", "TARGET", "-x", "-s"}) {
			return fmt.Errorf("target info addressed wrong device: %q", args)
		}
		_, err := io.WriteString(stdout, `<plist><dict><key>UniqueDeviceID</key><string>TARGET</string><key>DeviceName</key><string>Target phone</string><key>ProductType</key><string>iPhone17,3</string><key>ActivationState</key><string>Activated</string>`+field.Load().(string)+`<key>TotalDiskCapacity</key><integer>10000000000</integer><key>AmountDataAvailable</key><integer>5000000000</integer></dict></plist>`)
		return err
	})
	return field, reads
}

func assertRestoreNotStarted(t *testing.T, a *application, calls *atomic.Int32) {
	t.Helper()
	a.restoreWorkers.Wait()
	store, err := a.restoreStore()
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 || len(store.list()) != 0 {
		t.Fatalf("rejected selection started work: calls=%d tasks=%+v", calls.Load(), store.list())
	}
	if _, err := os.Stat(filepath.Join(a.paths.ConfigsRoot, "restore-work")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected selection created working copy: %v", err)
	}
	a.mu.RLock()
	busy := a.backupInProgress["OFFLINE"] || a.backupInProgress["TARGET"]
	a.mu.RUnlock()
	if busy {
		t.Fatal("rejected selection leaked device reservation")
	}
}

func TestCompleteRestoreCrossModelVersionAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, field, version string
		allowed              bool
	}{
		{"equal", `<key>ProductVersion</key><string>18.1</string>`, "18.1", true},
		{"higher_patch", `<key>ProductVersion</key><string>18.1.1</string>`, "18.1.1", true},
		{"higher_minor", `<key>ProductVersion</key><string>18.2</string>`, "18.2", true},
		{"higher_major", `<key>ProductVersion</key><string>19</string>`, "19", true},
		{"equal_trailing_zero", `<key>ProductVersion</key><string>18.1.0</string>`, "18.1.0", true},
		{"lower", `<key>ProductVersion</key><string>18.0</string>`, "", false},
		{"missing", "", "", false},
		{"empty", `<key>ProductVersion</key><string></string>`, "", false},
		{"illegal", `<key>ProductVersion</key><string>18.2beta</string>`, "", false},
		{"numeric_type", `<key>ProductVersion</key><integer>19</integer>`, "", false},
		{"padded_illegal", `<key>ProductVersion</key><string> 18.2 </string>`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, source, calls := completeRestoreFixture(t)
			field, reads := completeRestoreVersionInfo(t, a)
			field.Store(tc.field)
			// The source is only a saved config, is not online, and has no restore
			// permission. Only the different, online target may need that permission.
			if a.devices["OFFLINE"] != nil || a.configs["OFFLINE"].RestoreEnabled || !a.devices["TARGET"].IsOnline || a.configs["OFFLINE"].DeviceType == a.devices["TARGET"].DeviceType {
				t.Fatal("fixture must have an offline source and a different target model")
			}
			before, _ := restoreSourceTestTree(t, source)
			w := restoreJSONRequest(t, a, a.handleRestorePreview, "/api/restore-preview", restoreSelectionFixture())
			if !tc.allowed {
				if w.Code != 422 || !strings.Contains(w.Body.String(), `"code":"restore_ios_incompatible"`) {
					t.Errorf("invalid target version admitted: %d %s", w.Code, w.Body.String())
				}
				assertRestoreNotStarted(t, a, calls)
				return
			}
			var preview struct {
				Confirmation  string `json:"confirmation"`
				SourceVersion string `json:"sourceVersion"`
				TargetVersion string `json:"targetVersion"`
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preview) != nil || len(preview.Confirmation) != 64 || preview.SourceVersion != "18.1" || preview.TargetVersion != tc.version {
				t.Fatalf("compatible cross-model preview=%d %s", w.Code, w.Body.String())
			}
			assertRestoreNotStarted(t, a, calls)
			w = restoreJSONRequest(t, a, a.handleRestoreStart, "/api/restore-start", map[string]any{"confirmation": preview.Confirmation, "confirm": true})
			if w.Code != 202 {
				t.Fatalf("compatible cross-model start=%d %s", w.Code, w.Body.String())
			}
			a.restoreWorkers.Wait()
			store, err := a.restoreStore()
			if err != nil {
				t.Fatal(err)
			}
			tasks := store.list()
			if len(tasks) != 1 || tasks[0].State != "succeeded" || tasks[0].SourceDeviceID != "OFFLINE" || tasks[0].DeviceID != "TARGET" || calls.Load() != 1 || reads.Load() != 3 {
				t.Fatalf("cross-model restore failed: tasks=%+v restore=%d info=%d", tasks, calls.Load(), reads.Load())
			}
			after, _ := restoreSourceTestTree(t, source)
			if !reflect.DeepEqual(before, after) {
				t.Fatal("cross-model restore modified its offline source")
			}
		})
	}
}

func TestCompleteRestoreVersionChangesAfterPreview(t *testing.T) {
	for _, tc := range []struct {
		name, field, code string
		status            int
	}{
		{"downgrade_below_source", `<key>ProductVersion</key><string>18.0</string>`, "restore_ios_incompatible", 422},
		{"downgrade_still_compatible", `<key>ProductVersion</key><string>18.1</string>`, "restore_selection_changed", 409},
		{"upgrade", `<key>ProductVersion</key><string>18.3</string>`, "restore_selection_changed", 409},
		{"equivalent_but_changed", `<key>ProductVersion</key><string>18.2.0</string>`, "restore_selection_changed", 409},
		{"unknown", "", "restore_ios_incompatible", 422},
		{"illegal", `<key>ProductVersion</key><string>18.2beta</string>`, "restore_ios_incompatible", 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, calls := completeRestoreFixture(t)
			field, reads := completeRestoreVersionInfo(t, a)
			token := restorePreviewToken(t, a)
			field.Store(tc.field)
			w := restoreJSONRequest(t, a, a.handleRestoreStart, "/api/restore-start", map[string]any{"confirmation": token, "confirm": true})
			if w.Code != tc.status || !strings.Contains(w.Body.String(), `"code":"`+tc.code+`"`) || reads.Load() != 2 {
				t.Errorf("changed target version admitted: %d %s info=%d", w.Code, w.Body.String(), reads.Load())
			}
			assertRestoreNotStarted(t, a, calls)
		})
	}
}

func TestCompleteRestoreTargetChangesDuringCopy(t *testing.T) {
	for _, tc := range []struct{ name, code string }{
		{"downgrade", "restore_target_check_failed"},
		{"unknown_version", "restore_target_check_failed"},
		{"illegal_version", "restore_target_check_failed"},
		{"permission_revoked", "restore_target_changed"},
		{"offline", "restore_target_changed"},
		{"presence_unknown", "restore_target_changed"},
		{"disappeared", "restore_target_changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, source, calls := completeRestoreFixture(t)
			field, reads := completeRestoreVersionInfo(t, a)
			token := restorePreviewToken(t, a)
			before, _ := restoreSourceTestTree(t, source)
			store, err := a.restoreStore()
			if err != nil {
				t.Fatal(err)
			}
			changed := &atomic.Bool{}
			// progress invokes this existing clock seam under store.mu. CopyTree
			// emits its copying event after creating the destination, before its
			// first payload write. Mutate synchronously there, not via timed races
			// or a validation hook that would run only after the copy was finished.
			store.now = func() time.Time {
				if !changed.Load() {
					for _, record := range store.records {
						task := record.Task
						if task.State != "running" || task.Phase != "preparing" {
							continue
						}
						destination := filepath.Join(a.paths.ConfigsRoot, "restore-work", task.ID, "OFFLINE")
						entries, err := os.ReadDir(destination)
						if errors.Is(err, os.ErrNotExist) {
							continue
						}
						if err != nil || len(entries) != 0 {
							t.Errorf("missed copying boundary: entries=%d err=%v", len(entries), err)
							continue
						}
						changed.Store(true)
						a.mu.Lock()
						switch tc.name {
						case "downgrade":
							field.Store(`<key>ProductVersion</key><string>18.0</string>`)
						case "unknown_version":
							field.Store("")
						case "illegal_version":
							field.Store(`<key>ProductVersion</key><string>18.2beta</string>`)
						case "permission_revoked":
							a.configs["TARGET"].RestoreEnabled = false
						case "offline":
							a.devices["TARGET"].IsOnline = false
						case "presence_unknown":
							a.devices["TARGET"].PresenceUnknown = true
						case "disappeared":
							delete(a.devices, "TARGET")
						}
						a.mu.Unlock()
					}
				}
				return time.Now()
			}
			w := restoreJSONRequest(t, a, a.handleRestoreStart, "/api/restore-start", map[string]any{"confirmation": token, "confirm": true})
			if w.Code != 202 {
				t.Fatalf("start=%d %s", w.Code, w.Body.String())
			}
			a.restoreWorkers.Wait()
			tasks := store.list()
			if !changed.Load() || len(tasks) != 1 || tasks[0].State != "failed" || tasks[0].ErrorCode != tc.code || tasks[0].Persistence != "saved" || tasks[0].FinishedAt == nil || calls.Load() != 0 || reads.Load() != 3 {
				t.Fatalf("copy-time change not blocked: changed=%t tasks=%+v restore=%d info=%d", changed.Load(), tasks, calls.Load(), reads.Load())
			}
			task := tasks[0]
			if task.DoneFiles == 0 || task.DoneFiles != task.TotalFiles || task.DoneBytes != task.TotalBytes {
				t.Fatalf("fixture failed before completing copy: %+v", task)
			}
			after, _ := restoreSourceTestTree(t, source)
			if !reflect.DeepEqual(before, after) {
				t.Fatal("source changed")
			}
			if _, err := os.Stat(filepath.Join(a.paths.ConfigsRoot, "restore-work", task.ID)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed task left its working copy: %v", err)
			}
			a.mu.RLock()
			busy := a.backupInProgress["OFFLINE"] || a.backupInProgress["TARGET"]
			enabled := a.configs["TARGET"].RestoreEnabled
			a.mu.RUnlock()
			if busy || tc.name == "permission_revoked" && enabled {
				t.Fatal("failed task leaked reservations or re-enabled restore permission")
			}
		})
	}
}

func TestCompleteRestorePreviewNeverEnablesTarget(t *testing.T) {
	for _, configured := range []bool{false, true} {
		t.Run(fmt.Sprintf("configured_%t", configured), func(t *testing.T) {
			a, _, calls := completeRestoreFixture(t)
			_, reads := completeRestoreVersionInfo(t, a)
			a.configs["OFFLINE"].RestoreEnabled = true // Must not confer permission on TARGET.
			status, code := 403, "restore_disabled"
			if configured {
				a.configs["TARGET"].RestoreEnabled = false
			} else {
				delete(a.configs, "TARGET")
				// With no config the target also lacks the current registration
				// prerequisite; it must still not be auto-registered or enabled.
				status, code = 409, "restore_device_unavailable"
			}
			w := restoreJSONRequest(t, a, a.handleRestorePreview, "/api/restore-preview", restoreSelectionFixture())
			if w.Code != status || !strings.Contains(w.Body.String(), `"code":"`+code+`"`) || reads.Load() != 0 {
				t.Errorf("unlicensed target admitted: %d %s info=%d", w.Code, w.Body.String(), reads.Load())
			}
			cfg := a.configs["TARGET"]
			if configured && (cfg == nil || cfg.RestoreEnabled) || !configured && cfg != nil || len(a.restorePreviews) != 0 {
				t.Fatal("preview created/enabled target config or issued a confirmation")
			}
			assertRestoreNotStarted(t, a, calls)
		})
	}
}

func TestRestoreStorageDirectoryCompatibility(t *testing.T) {
	root, supplied := os.LookupEnv("IPHONEBACKUP_TEST_RESTORE_STORAGE_ROOT")
	if supplied {
		if !filepath.IsAbs(root) {
			t.Fatal("IPHONEBACKUP_TEST_RESTORE_STORAGE_ROOT must be an absolute, nonexistent directory")
		}
		root = filepath.Clean(root)
	} else {
		root = filepath.Join(t.TempDir(), "restore-storage")
	}
	// Exclusive creation: never reuse a supplied path or register cleanup for it.
	if err := os.Mkdir(root, 0755); err != nil {
		t.Fatalf("create fresh evidence root %q: %v", root, err)
	}
	t.Logf("synthetic restore storage evidence: %s (retained=%t)", root, supplied)
	checkMode := func(path string, want os.FileMode) {
		t.Helper()
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != want {
			t.Fatalf("%s: mode=%v, want %v", path, info.Mode(), want)
		}
	}

	storeRoot := filepath.Join(root, "logs", "nested", "restore-jobs")
	store, err := openRestoreTaskStore(storeRoot, nil)
	if err != nil {
		t.Fatalf("create multilevel task store: %v", err)
	}
	task := restoreStoreTestTask(1)
	hash := restoreStoreTestHash(1)
	if err := store.add(task, hash); err != nil {
		t.Fatalf("add task: %v", err)
	}
	journal := filepath.Join(storeRoot, task.ID+".jsonl")
	initial, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(initial, []byte{'\n'}) != 1 || !bytes.HasSuffix(initial, []byte{'\n'}) {
		t.Fatal("add did not write exactly one complete record")
	}

	// Do not construct an application fixture: no device initialization or workers.
	a := &application{}
	a.paths.ConfigsRoot = filepath.Dir(storeRoot)
	a.cmdRunner = func(_ context.Context, name string, _, _ []string) ([]byte, error) {
		t.Errorf("storage-only test attempted command %q", name)
		return nil, errors.New("commands forbidden in storage-only test")
	}
	a.streamCmdRunner = streamRunnerFunc(func(_ context.Context, name string, _, _ []string, _, _ io.Writer) error {
		t.Errorf("storage-only test attempted streaming command %q", name)
		return errors.New("commands forbidden in storage-only test")
	})
	work, err := a.newRestoreWork(task.ID)
	if err != nil {
		t.Fatalf("create restore work: %v", err)
	}
	for _, path := range []string{filepath.Join(root, "logs"), a.paths.ConfigsRoot, storeRoot, filepath.Dir(work), work} {
		checkMode(path, os.ModeDir|0755)
	}
	checkMode(journal, 0755)

	source := filepath.Join(root, "source")
	entries := []struct {
		name    string
		mode    os.FileMode
		content string
	}{
		{".", os.ModeDir | 0700, ""},
		{"level1", os.ModeDir | 0700, ""},
		{filepath.Join("level1", "level2"), os.ModeDir | 0700, ""},
		{"synthetic.txt", 0600, "synthetic root payload\n"},
		{filepath.Join("level1", "level2", "payload.txt"), 0600, "synthetic nested payload\n"},
	}
	var totalBytes int64
	for i, entry := range entries {
		path := filepath.Join(source, entry.name)
		if entry.mode.IsDir() {
			err = os.Mkdir(path, entry.mode.Perm())
		} else {
			err = os.WriteFile(path, []byte(entry.content), entry.mode)
			totalBytes += int64(len(entry.content))
		}
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		entries[i].mode = info.Mode() // Capture actual source modes, including umask/ACL effects.
	}
	destination := filepath.Join(work, task.SourceDeviceID)
	// PreferClone=false avoids clone probes, which would delete their probe files.
	report, err := backupstore.CopyTree(context.Background(), source, destination, backupstore.CopyOptions{DestinationMode: 0755, PreferClone: false})
	if err != nil {
		t.Fatalf("copy synthetic tree: %v", err)
	}
	if report.Mode != "copy" || report.ClonedFiles != 0 || report.Files != 2 || report.Bytes != totalBytes {
		t.Fatalf("unexpected copy report: %+v", report)
	}
	for _, entry := range entries {
		checkMode(filepath.Join(source, entry.name), entry.mode)
		checkMode(filepath.Join(destination, entry.name), entry.mode.Type()|0755)
		if !entry.mode.IsDir() {
			for _, base := range []string{source, destination} {
				path := filepath.Join(base, entry.name)
				data, err := os.ReadFile(path)
				if err != nil || string(data) != entry.content {
					t.Fatalf("%s: synthetic content mismatch: %v", path, err)
				}
			}
		}
	}

	finished := task.CreatedAt.Add(time.Minute)
	task.State, task.Phase = "succeeded", "finished"
	task.UpdatedAt, task.FinishedAt = finished, &finished
	if err := store.update(task); err != nil {
		t.Fatalf("append terminal task: %v", err)
	}
	terminal, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(terminal, initial) || bytes.Count(terminal, []byte{'\n'}) != 2 || !bytes.HasSuffix(terminal, []byte{'\n'}) {
		t.Fatal("update did not append exactly one complete record without replacing history")
	}
	reopened, err := openRestoreTaskStore(storeRoot, nil)
	if err != nil {
		t.Fatalf("reopen task store: %v", err)
	}
	got, ok := reopened.get(task.ID)
	if !ok || got.State != "succeeded" || got.Phase != "finished" || got.Persistence != "saved" || got.FinishedAt == nil || !got.FinishedAt.Equal(finished) {
		t.Fatalf("terminal task not recovered: %+v", got)
	}
	if got, ok := reopened.byConfirmation(hash); !ok || got.ID != task.ID || got.State != "succeeded" {
		t.Fatal("confirmation index not recovered")
	}
	after, err := os.ReadFile(journal)
	if err != nil || !bytes.Equal(after, terminal) {
		t.Fatalf("reopen changed terminal journal: %v", err)
	}
	checkMode(journal, 0755)
}

func TestCompleteRestorePreflightDoesNotWritePhone(t *testing.T) {
	a, source, calls := completeRestoreFixture(t)
	before, err := os.ReadFile(filepath.Join(source, "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	restorePreviewToken(t, a)
	if calls.Load() != 0 {
		t.Fatal("preflight executed restore")
	}
	if _, err := os.Stat(filepath.Join(a.paths.ConfigsRoot, "restore-work")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preflight created working copy")
	}
	after, _ := os.ReadFile(filepath.Join(source, "Info.plist"))
	if string(before) != string(after) {
		t.Fatal("source changed")
	}
}
func TestCompleteRestoreAcrossVolumes(t *testing.T) {
	a, source, calls := completeRestoreFixture(t)
	other, err := os.MkdirTemp("/dev/shm", "restore-volume-")
	if err != nil {
		t.Skip("no second filesystem available")
	}
	t.Cleanup(func() { os.RemoveAll(other) })
	from, _ := os.Stat(source)
	to, _ := os.Stat(other)
	if from.Sys().(*syscall.Stat_t).Dev == to.Sys().(*syscall.Stat_t).Dev {
		t.Skip("second filesystem is the same volume")
	}
	a.paths.ConfigsRoot = other
	before, _ := restoreSourceTestTree(t, source)
	capacity := restoreWorkCapacity
	t.Cleanup(func() { restoreWorkCapacity = capacity })
	restoreWorkCapacity = func(string) (backupstore.Capacity, error) {
		return backupstore.Capacity{BytesKnown: true, Bytes: 1 << 20}, nil
	}
	w := restoreJSONRequest(t, a, a.handleRestorePreview, "/api/restore-preview", restoreSelectionFixture())
	if w.Code != 422 || !strings.Contains(w.Body.String(), "restore_nas_space") || calls.Load() != 0 {
		t.Fatalf("copy without room admitted: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(other, "restore-work")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("refused preflight created a working copy")
	}
	restoreWorkCapacity = capacity
	w = restoreJSONRequest(t, a, a.handleRestoreStart, "/api/restore-start", map[string]any{"confirmation": restorePreviewToken(t, a), "confirm": true, "password": ""})
	if w.Code != 202 {
		t.Fatalf("start=%d %s", w.Code, w.Body.String())
	}
	var task restoreTask
	if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	a.restoreWorkers.Wait()
	store, err := a.restoreStore()
	if err != nil {
		t.Fatal(err)
	}
	if ended, ok := store.get(task.ID); !ok || ended.State != "succeeded" || calls.Load() != 1 {
		t.Fatalf("terminal=%+v calls=%d", ended, calls.Load())
	}
	if after, _ := restoreSourceTestTree(t, source); !reflect.DeepEqual(before, after) {
		t.Fatal("source changed")
	}
	if _, err := os.Stat(filepath.Join(other, "restore-work", task.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("copied working copy left behind: %v", err)
	}
}
func TestCompleteRestoreRejectsOldToolBeforePhone(t *testing.T) {
	a, _, calls := completeRestoreFixture(t)
	original := a.streamCmdRunner
	a.streamCmdRunner = streamRunnerFunc(func(ctx context.Context, name string, args, env []string, stdout, stderr io.Writer) error {
		if name == cmdIdevicebackup2 && len(args) == 1 && args[0] == "--version" {
			_, err := io.WriteString(stdout, "idevicebackup2 original")
			return err
		}
		return original.Run(ctx, name, args, env, stdout, stderr)
	})
	w := restoreJSONRequest(t, a, a.handleRestorePreview, "/api/restore-preview", restoreSelectionFixture())
	if w.Code != 503 || !strings.Contains(w.Body.String(), "restore_tool_unavailable") || calls.Load() != 0 {
		t.Fatalf("old tool admitted: %d %s", w.Code, w.Body.String())
	}
}

func TestCompleteRestorePersistsIsolatesAndDeduplicates(t *testing.T) {
	a, source, calls := completeRestoreFixture(t)
	before, _ := restoreSourceTestTree(t, source)
	linked := &atomic.Bool{}
	original := a.streamCmdRunner
	a.streamCmdRunner = streamRunnerFunc(func(ctx context.Context, name string, args, env []string, stdout, stderr io.Writer) error {
		if i := slices.Index(args, "restore"); name == cmdIdevicebackup2 && i >= 0 && i+1 < len(args) {
			work, workErr := os.Stat(filepath.Join(args[i+1], "OFFLINE", "Info.plist"))
			origin, originErr := os.Stat(filepath.Join(source, "Info.plist"))
			linked.Store(workErr == nil && originErr == nil && os.SameFile(work, origin))
		}
		return original.Run(ctx, name, args, env, stdout, stderr)
	})
	token := restorePreviewToken(t, a)
	body := map[string]any{"confirmation": token, "confirm": true, "password": ""}
	w := restoreJSONRequest(t, a, a.handleRestoreStart, "/api/restore-start", body)
	if w.Code != 202 {
		t.Fatalf("start=%d %s", w.Code, w.Body.String())
	}
	var task restoreTask
	if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	a.restoreWorkers.Wait()
	store, err := a.restoreStore()
	if err != nil {
		t.Fatal(err)
	}
	ended, ok := store.get(task.ID)
	if !ok || ended.State != "succeeded" {
		t.Fatalf("terminal=%+v", ended)
	}
	if !linked.Load() {
		t.Fatal("working copy on the same volume was not hard-linked to the source")
	}
	if after, _ := restoreSourceTestTree(t, source); !reflect.DeepEqual(before, after) {
		t.Fatal("tool or cleanup modified source")
	}
	if _, err := os.Stat(filepath.Join(a.paths.ConfigsRoot, "restore-work", task.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("finished task left its working copy: %v", err)
	}
	again := restoreJSONRequest(t, a, a.handleRestoreStart, "/api/restore-start", body)
	if again.Code != 200 || calls.Load() != 1 {
		t.Fatalf("duplicate caused operation: %d calls=%d", again.Code, calls.Load())
	}
	restarted, err := openRestoreTaskStore(filepath.Join(a.paths.ConfigsRoot, "restore-jobs"), a.nowTime)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := restarted.get(task.ID)
	if !ok || got.State != "succeeded" {
		t.Fatal("terminal lost on restart")
	}
}
func TestCompleteRestoreRejectsChangedSourceAndExpiredToken(t *testing.T) {
	for _, change := range []string{"source", "object", "expired", "disabled", "transport"} {
		t.Run(change, func(t *testing.T) {
			a, source, calls := completeRestoreFixture(t)
			if err := os.WriteFile(filepath.Join(source, "object"), []byte("before"), 0755); err != nil {
				t.Fatal(err)
			}
			token := restorePreviewToken(t, a)
			switch change {
			case "source":
				if err := os.WriteFile(filepath.Join(source, "Status.plist"), []byte(`<plist><dict><key>SnapshotState</key><string>finished</string><key>changed</key><true/></dict></plist>`), 0755); err != nil {
					t.Fatal(err)
				}
			case "object":
				path := filepath.Join(source, "object")
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				time.Sleep(5 * time.Millisecond)
				// Replacement (new inode) with the same size and restored mtime must be
				// rejected; an in-place rewrite that restores mtime is outside the
				// immutable-object contract because other versions may link these files.
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("after!"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
					t.Fatal(err)
				}
			case "expired":
				p := a.restorePreviews[indexDigest(token)]
				p.ExpiresAt = time.Now().Add(-time.Minute)
				a.restorePreviews[indexDigest(token)] = p
			case "disabled":
				a.configs["TARGET"].RestoreEnabled = false
			case "transport":
				a.devices["TARGET"].Connection = connectionTypeDesc(connectTypeNetwork)
			}
			w := restoreJSONRequest(t, a, a.handleRestoreStart, "/api/restore-start", map[string]any{"confirmation": token, "confirm": true})
			if w.Code < 400 || calls.Load() != 0 {
				t.Fatalf("changed selection admitted %d", w.Code)
			}
		})
	}
}
func TestCompleteRestorePasswordAndSourceTargetReservations(t *testing.T) {
	a, source, _ := completeRestoreFixture(t)
	if err := os.WriteFile(filepath.Join(source, "Manifest.plist"), []byte(`<plist><dict><key>IsEncrypted</key><true/></dict></plist>`), 0755); err != nil {
		t.Fatal(err)
	}
	entered, finish := make(chan struct{}), make(chan struct{})
	original := a.streamCmdRunner
	a.streamCmdRunner = streamRunnerFunc(func(ctx context.Context, name string, args, env []string, stdout, stderr io.Writer) error {
		if name != cmdIdevicebackup2 || len(args) == 1 && args[0] == "--version" {
			return original.Run(ctx, name, args, env, stdout, stderr)
		}
		if strings.Contains(strings.Join(args, " "), "synthetic-secret") || !strings.Contains(strings.Join(env, "\n"), "BACKUP_PASSWORD=synthetic-secret") {
			t.Error("password transport unsafe")
		}
		close(entered)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return errors.New("synthetic-secret must never be public")
	})
	token := restorePreviewToken(t, a)
	request := map[string]any{"confirmation": token, "confirm": true, "password": "synthetic-secret"}
	w := restoreJSONRequest(t, a, a.handleRestoreStart, "/api/restore-start", request)
	if w.Code != 202 {
		t.Fatalf("start=%d %s", w.Code, w.Body.String())
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		close(finish)
		t.Fatal("tool did not start")
	}
	var task restoreTask
	_ = json.Unmarshal(w.Body.Bytes(), &task)
	a.mu.RLock()
	sourceBusy, targetBusy := a.backupInProgress["OFFLINE"], a.backupInProgress["TARGET"]
	a.mu.RUnlock()
	if !sourceBusy || !targetBusy {
		t.Error("source or target reservation lost")
	}
	second := restoreJSONRequest(t, a, a.handleRestorePreview, "/api/restore-preview", restoreSelectionFixture())
	if second.Code != 409 {
		t.Errorf("second preview=%d", second.Code)
	}
	duplicate := restoreJSONRequest(t, a, a.handleRestoreStart, "/api/restore-start", request)
	if duplicate.Code != 200 {
		t.Errorf("duplicate=%d", duplicate.Code)
	}
	close(finish)
	a.restoreWorkers.Wait()
	store, _ := a.restoreStore()
	ended, _ := store.get(task.ID)
	encoded, _ := json.Marshal(ended)
	if ended.State != "failed" || strings.Contains(string(encoded), "synthetic-secret") {
		t.Fatalf("unsafe terminal %s", encoded)
	}
	disk, err := os.ReadFile(filepath.Join(a.paths.ConfigsRoot, "restore-jobs", task.ID+".jsonl"))
	if err != nil || strings.Contains(string(disk), "synthetic-secret") || strings.Contains(string(disk), token) {
		t.Fatal("credentials persisted")
	}
}
func TestCompleteRestoreClockRollbackStillRecordsTerminal(t *testing.T) {
	a, _, calls := completeRestoreFixture(t)
	source, err := a.resolveRestoreSource(context.Background(), "OFFLINE", "latest:OFFLINE")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Release()
	store, err := a.restoreStore()
	if err != nil {
		t.Fatal(err)
	}
	future := a.nowTime().Add(time.Hour)
	task := restoreTask{ID: "rst-" + strings.Repeat("c", 32), DeviceID: "TARGET", DeviceName: "Target phone", SourceDeviceID: "OFFLINE", SourceDeviceName: "Source phone", BackupID: "latest:OFFLINE", Transport: "usb", State: "queued", Phase: "preparing", CreatedAt: future, UpdatedAt: future, Persistence: "saved"}
	if err := store.add(task, strings.Repeat("c", 64)); err != nil {
		t.Fatal(err)
	}
	a.runRestoreTask(store, task, a.devices["TARGET"], source, "", false)
	ended, _ := store.get(task.ID)
	if ended.State != "succeeded" || ended.FinishedAt == nil || ended.FinishedAt.Before(future) || ended.Persistence != "saved" || calls.Load() != 1 {
		t.Fatalf("clock rollback terminal: %+v", ended)
	}
}

func TestCompleteRestoreRequiresConfirmationAndProtectsRoutes(t *testing.T) {
	a, _, calls := completeRestoreFixture(t)
	for _, body := range []map[string]any{{}, {"confirmation": strings.Repeat("f", 64), "confirm": true}, {"confirmation": "invalid", "confirm": true}, {"confirmation": strings.Repeat("f", 64), "confirm": true, "password": "bad\x00value"}} {
		w := restoreJSONRequest(t, a, a.handleRestoreStart, "/api/restore-start", body)
		if w.Code < 400 {
			t.Fatal("invalid request admitted")
		}
	}
	w := httptest.NewRecorder()
	a.handleRestorePreview(w, httptest.NewRequest("POST", "/api/restore-preview", strings.NewReader(`{}`)))
	if w.Code != 403 {
		t.Fatalf("csrf=%d", w.Code)
	}
	if calls.Load() != 0 {
		t.Fatal("rejected request ran restore")
	}
}
func TestCompleteRestoreMissingManifestObjectStopsBeforePhone(t *testing.T) {
	a, _, calls := completeRestoreFixture(t)
	a.manifestRows = checkRows(backupManifestRow{FileID: strings.Repeat("a", 40), Flags: 1})
	token := restorePreviewToken(t, a)
	w := restoreJSONRequest(t, a, a.handleRestoreStart, "/api/restore-start", map[string]any{"confirmation": token, "confirm": true})
	if w.Code != 202 {
		t.Fatalf("start=%d %s", w.Code, w.Body.String())
	}
	a.restoreWorkers.Wait()
	store, _ := a.restoreStore()
	tasks := store.list()
	if len(tasks) != 1 || tasks[0].State != "failed" || tasks[0].ErrorCode != "restore_validation_failed" || calls.Load() != 0 {
		t.Fatalf("missing object not blocked: %+v calls=%d", tasks, calls.Load())
	}
}

func TestCompleteRestoreReportsPhoneProgressOnlyInMemory(t *testing.T) {
	a, _, _ := completeRestoreFixture(t)
	wrote, finish := make(chan struct{}), make(chan struct{})
	original := a.streamCmdRunner
	a.streamCmdRunner = streamRunnerFunc(func(ctx context.Context, name string, args, env []string, stdout, stderr io.Writer) error {
		if name != cmdIdevicebackup2 || len(args) == 1 && args[0] == "--version" {
			return original.Run(ctx, name, args, env, stdout, stderr)
		}
		for _, percent := range []string{" 12", " 42", " 30"} {
			_, _ = io.WriteString(stdout, "\x1b[u\x1b[2K\rBackup     [=========                     ] "+percent+"%\n\x1b[2K\rSending    Library/private-album/secret-name.jpg\n\x1b[2K\r           [====      ]  40.0%   4.0 MB / 10.0 MB\n\x1b[2K\rStatus     ok\n\x1b[s")
		}
		if !slices.Contains(env, "IOSBK_RESTORE_TRANSFER=1") {
			t.Error("没有让工具报告写入手机的字节数")
		}
		_, _ = io.WriteString(stderr, "IOSBK_TRANSFER 1 0 0 0 0\nIOSBK_TRANSFER 1 0 4096 0 1\nsecret-name.jpg\nIOSBK_TRANSFER 1 0 1024 0 1\n")
		close(wrote)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return original.Run(ctx, name, args, env, stdout, stderr)
	})
	w := restoreJSONRequest(t, a, a.handleRestoreStart, "/api/restore-start", map[string]any{"confirmation": restorePreviewToken(t, a), "confirm": true})
	if w.Code != 202 {
		t.Fatalf("start=%d %s", w.Code, w.Body.String())
	}
	var started restoreTaskView
	if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil || len(started.Steps) != 1 || started.Steps[0].Phase != "preparing" || started.Phone != nil {
		t.Fatalf("start view %s: %v", w.Body.String(), err)
	}
	select {
	case <-wrote:
	case <-time.After(5 * time.Second):
		close(finish)
		t.Fatal("tool did not start")
	}
	read := func() (restoreTaskView, string) {
		t.Helper()
		w := httptest.NewRecorder()
		a.handleRestoreTask(w, httptest.NewRequest(http.MethodGet, "/api/restore-task/"+started.ID, nil))
		var view restoreTaskView
		if err := json.Unmarshal(w.Body.Bytes(), &view); w.Code != 200 || err != nil {
			t.Fatalf("task=%d %s: %v", w.Code, w.Body.String(), err)
		}
		return view, w.Body.String()
	}
	var running restoreTaskView
	var body string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if running, body = read(); running.Phone != nil && running.Phone.Percent == 42 && running.Phone.SentBytes == 4096 {
			break
		}
	}
	close(finish)
	if running.Phone == nil || running.Phone.Percent != 42 || running.Phone.SentBytes != 4096 || running.Phone.At.IsZero() || strings.Contains(body, "secret-name") {
		t.Fatalf("phone progress not reported safely: %s", body)
	}
	phases := []string{}
	for _, step := range running.Steps {
		if step.At.IsZero() {
			t.Fatalf("step without time: %s", body)
		}
		phases = append(phases, step.Phase)
	}
	if !slices.Equal(phases, []string{"preparing", "validating", "restoring"}) {
		t.Fatalf("steps=%q", phases)
	}
	a.restoreWorkers.Wait()
	if ended, body := read(); ended.State != "succeeded" || len(ended.Steps) != 4 || ended.Steps[3].Phase != "finished" {
		t.Fatalf("terminal view %s", body)
	}
	list := httptest.NewRecorder()
	a.handleRestoreTasks(list, httptest.NewRequest(http.MethodGet, "/api/restore-tasks", nil))
	if !strings.Contains(list.Body.String(), `"steps":[{"phase":"preparing"`) {
		t.Fatalf("list lacks steps: %s", list.Body.String())
	}
	disk, err := os.ReadFile(filepath.Join(a.paths.ConfigsRoot, "restore-jobs", started.ID+".jsonl"))
	if err != nil || strings.Contains(string(disk), `"phone"`) || strings.Contains(string(disk), `"steps"`) || strings.Contains(string(disk), "secret-name") {
		t.Fatalf("progress leaked into record: %v %s", err, disk)
	}
	reopened, err := openRestoreTaskStore(filepath.Join(a.paths.ConfigsRoot, "restore-jobs"), a.nowTime)
	if err != nil || reopened.status() != "available" {
		t.Fatalf("record unreadable after progress: %v", err)
	}
	task, _ := reopened.get(started.ID)
	if view := reopened.view(task); len(view.Steps) != 4 || view.Phone != nil {
		t.Fatalf("reopened view %+v", view)
	}
}
