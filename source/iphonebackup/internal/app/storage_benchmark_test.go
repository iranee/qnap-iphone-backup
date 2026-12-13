package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// All storage and security state is isolated. No devices, commands, network or real backups.
func storageBenchmarkFixture(t *testing.T) (*application, http.Handler, string) {
	t.Helper()
	root := t.TempDir()
	cfg := defaultRuntimeConfig()
	cfg.ConfigsRoot, cfg.BackupsRoot = t.TempDir(), root
	a := newApplicationWithRuntime(context.Background(), cfg)
	a.backupStorage = newBackupStorage(filepath.Join(cfg.ConfigsRoot, "history.json"), a.plistLimit())
	// 测速只对已登记的设备开放。
	saved := a.defaultBackupConfig("SPEED", "测速合成设备")
	saved.RegistrationState = registrationRegistered
	a.configs["SPEED"] = cloneBackupConfig(saved)
	a.configs["OTHER"] = a.defaultBackupConfig("OTHER", "另一台合成设备")
	a.configs["OTHER"].RegistrationState = registrationRegistered
	a.devices["SPEED"] = &device{UDID: "SPEED"} // Deliberately offline: only local storage is measured.
	if err := a.configStore.Put(*saved); err != nil {
		t.Fatal(err)
	}
	if err := a.initializeSecurity(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.closeBackupIndex)
	t.Cleanup(a.closeHistoryHTTP)
	return a, a.setupRoutes(), root
}

func storageBenchmarkDecode(t *testing.T, w *httptest.ResponseRecorder) storageBenchmarkResult {
	t.Helper()
	var result storageBenchmarkResult
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode %d %s: %v", w.Code, w.Body, err)
	}
	return result
}

func storageBenchmarkNoFiles(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".iphonebackup-speed-") {
			t.Fatalf("unexpected test artifact: %s", entry.Name())
		}
	}
}

func TestStorageBenchmarkRouteAndSavedSelection(t *testing.T) {
	a, h, root := storageBenchmarkFixture(t)
	untouched := map[string][]byte{
		"Manifest.plist":               []byte("root manifest sentinel"),
		".iphonebackup-write-existing": []byte("unrelated probe sentinel"),
		"SPEED/Manifest.db":            []byte("real backup sentinel"),
		".iosbackup-history/sentinel":  []byte("history sentinel"),
	}
	for path, data := range untouched {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Unsaved memory/UI state cannot redirect the persisted selection.
	outside := t.TempDir()
	a.configs["SPEED"].BackupDirectory = outside
	started := a.nowTime()
	w := historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/SPEED", nil)
	result := storageBenchmarkDecode(t, w)
	if !result.ResultSaved || result.SaveError != "" || result.CompletedAt.Before(started) || result.CompletedAt.After(a.nowTime()) {
		t.Fatalf("completion/persistence: %+v", result)
	}
	last := storageBenchmarkGet(t, h, "SPEED")
	if last.UDID != "SPEED" || last.Directory != root || last.LastResult == nil || !reflect.DeepEqual(*last.LastResult, result) {
		t.Fatalf("GET differs from POST: %+v", last)
	}
	data, err := os.ReadFile(storageBenchmarkResultPath(a, "SPEED", root))
	if err != nil || len(data) > storageBenchmarkMaxSize {
		t.Fatalf("persisted file: %v (%d bytes)", err, len(data))
	}
	var record storageBenchmarkRecord
	if err := json.Unmarshal(data, &record); err != nil || record.SchemaVersion != 1 || record.Key != storageBenchmarkKey("SPEED", root) {
		t.Fatalf("persisted schema: %+v %v", record, err)
	}
	if w.Code != 200 || !result.OK || result.Directory != root || result.UDID != "SPEED" || result.Bytes != storageBenchmarkBytes || !result.WriteSynced || !result.ChecksumVerified || result.Cleanup.Status != "removed" || len(result.SHA256) != 64 {
		t.Fatalf("benchmark: %d %+v", w.Code, result)
	}
	for _, metric := range []storageBenchmarkMetric{result.Write, result.Read} {
		if metric.Bytes != storageBenchmarkBytes || metric.DurationSeconds <= 0 || metric.BytesPerSecond != float64(metric.Bytes)/metric.DurationSeconds {
			t.Fatalf("metric: %+v", metric)
		}
	}
	if result.DurationSeconds < result.Write.DurationSeconds+result.Read.DurationSeconds || !result.ReadMayBeCached || !strings.Contains(result.Notice, "系统缓存") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("timing/cache contract: %+v", result)
	}
	for path, before := range untouched {
		after, err := os.ReadFile(filepath.Join(root, path))
		if err != nil || string(after) != string(before) {
			t.Fatalf("unrelated file modified: %s", path)
		}
	}
	storageBenchmarkNoFiles(t, root)
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatal("unsaved destination touched")
	}
	if len(a.backupInProgress) != 0 || a.backupSem.inUse() != 0 || len(a.backupStorage.slot) != 0 {
		t.Fatal("admission resources leaked")
	}
}

func TestStorageBenchmarkRejectsRequestsAndRequiresSavedConfig(t *testing.T) {
	a, h, root := storageBenchmarkFixture(t)
	for _, tt := range []struct {
		method, path string
		body         any
		status       int
	}{
		{http.MethodDelete, "/api/storage-benchmark/SPEED", nil, 405},
		{http.MethodGet, "/api/storage-benchmark/SPEED/extra", nil, 400},
		{http.MethodGet, "/api/storage-benchmark/SPEED?path=/tmp", nil, 400},
		{http.MethodGet, "/api/storage-benchmark/SPEED", map[string]any{}, 400},
		{http.MethodGet, "/api/storage-benchmark/OTHER", nil, 409},
		{http.MethodGet, "/api/storage-benchmark/UNKNOWN", nil, 409},
		{http.MethodPost, "/api/storage-benchmark/SPEED/extra", nil, 400},
		{http.MethodPost, "/api/storage-benchmark/SPEED?path=/tmp", nil, 400},
		{http.MethodPost, "/api/storage-benchmark/SPEED", map[string]string{"path": root}, 400},
		{http.MethodPost, "/api/storage-benchmark/SPEED", map[string]int{"bytes": 1}, 400},
		{http.MethodPost, "/api/storage-benchmark/OTHER", nil, 409},
		{http.MethodPost, "/api/storage-benchmark/UNKNOWN", nil, 409},
	} {
		w := historyRequest(t, a, h, tt.method, tt.path, tt.body)
		result := storageBenchmarkDecode(t, w)
		if w.Code != tt.status || result.OK || result.Code == "" || result.Error == "" || result.Cleanup.Status != "not_needed" {
			t.Fatalf("%s %s: %d %+v", tt.method, tt.path, w.Code, result)
		}
	}
	for _, body := range []string{"null", "[]", "{}{}", `{"x":1}`, strings.Repeat(" ", 1025)} {
		r := httptest.NewRequest(http.MethodPost, "/api/storage-benchmark/SPEED", strings.NewReader(body))
		r.Header.Set(csrfHeader, a.csrfManager.Token())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Fatalf("invalid body accepted: %d", w.Code)
		}
	}
	storageBenchmarkNoFiles(t, root)
}

func TestStorageBenchmarkMissingSavedDirectoryAndCancelledRequest(t *testing.T) {
	a, h, root := storageBenchmarkFixture(t)
	prior := storageBenchmarkDecode(t, historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/SPEED", nil))
	if !prior.OK || !prior.ResultSaved {
		t.Fatalf("seed failed: %+v", prior)
	}
	missing := filepath.Join(root, "missing-target")
	saved := a.defaultBackupConfig("SPEED", "测速合成设备")
	saved.RegistrationState = registrationRegistered
	saved.BackupDirectory = missing
	if err := a.configStore.Put(*saved); err != nil {
		t.Fatal(err)
	}
	a.configs["SPEED"] = cloneBackupConfig(saved)
	w := historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/SPEED", map[string]any{})
	result := storageBenchmarkDecode(t, w)
	if w.Code != 400 || result.Cleanup.Status != "not_needed" || !strings.Contains(result.Error, missing) {
		t.Fatalf("missing saved directory: %d %+v", w.Code, result)
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("saved missing directory was created")
	}
	// Legacy saved empty directory uses the same runtime fallback as backup.go.
	a.configStore.mu.Lock()
	stored := a.configStore.configs["SPEED"]
	stored.BackupDirectory = ""
	a.configStore.configs["SPEED"] = stored
	a.configStore.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequest(http.MethodPost, "/api/storage-benchmark/SPEED", nil).WithContext(ctx)
	r.Header.Set(csrfHeader, a.csrfManager.Token())
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	result = storageBenchmarkDecode(t, w)
	if w.Code != 408 || result.Code != "storage_benchmark_cancelled" || result.Directory != root || result.Cleanup.Status != "not_needed" || !result.CompletedAt.IsZero() || result.ResultSaved {
		t.Fatalf("cancelled request: %d %+v", w.Code, result)
	}
	if last := storageBenchmarkGet(t, h, "SPEED"); last.LastResult == nil || !reflect.DeepEqual(*last.LastResult, prior) {
		t.Fatalf("failure/cancellation replaced last success: %+v", last)
	}
	_, release, err := a.acquireStorageBenchmark("SPEED")
	if err != nil {
		t.Fatalf("failed handler leaked admission: %v", err)
	}
	release()
	storageBenchmarkNoFiles(t, root)
}

func TestStorageBenchmarkSecurity(t *testing.T) {
	a, h, root := storageBenchmarkFixture(t)
	for _, token := range []string{"", "wrong"} {
		r := httptest.NewRequest(http.MethodPost, "/api/storage-benchmark/SPEED", nil)
		r.Header.Set(csrfHeader, token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("CSRF bypass: %d %s", w.Code, w.Body)
		}
	}
	a.runtimeConfig.AuthEnabled = true
	a.authManager = newBootstrapAuthManager(a.runtimeConfig)
	if err := a.initializeSecurity(); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		w := historyRequest(t, a, a.setupRoutes(), method, "/api/storage-benchmark/SPEED", nil)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("authentication bypass: %s %d %s", method, w.Code, w.Body)
		}
	}
	storageBenchmarkNoFiles(t, root)
}

func TestStorageBenchmarkOnlyBlocksOnItselfAndRemovedDevice(t *testing.T) {
	for _, kind := range []string{"backup", "check", "history", "policy", "index", "backup-slot", "storage-slot", "export-slot", "config", "benchmark", "removed"} {
		t.Run(kind, func(t *testing.T) {
			a, h, root := storageBenchmarkFixture(t)
			blocked := kind == "benchmark" || kind == "removed"
			var unblock func()
			switch kind {
			case "backup":
				a.backupInProgress["OTHER"] = true
				unblock = func() { delete(a.backupInProgress, "OTHER") }
			case "check":
				a.checkInProgress["OTHER"] = true
				unblock = func() { delete(a.checkInProgress, "OTHER") }
			case "history":
				a.historyReviewInProgress = map[string]bool{"OTHER": true}
				unblock = func() { delete(a.historyReviewInProgress, "OTHER") }
			case "policy":
				a.configs["OTHER"].HistoryPolicyPending = true
				unblock = func() { a.configs["OTHER"].HistoryPolicyPending = false }
			case "index":
				m := a.backupIndexManager()
				m.jobs["OTHER"] = &backupIndexJob{}
				unblock = func() { delete(m.jobs, "OTHER") }
			case "backup-slot":
				a.backupSem.tryAcquire()
				unblock = a.backupSem.release
			case "storage-slot":
				a.backupStorage.slot <- struct{}{}
				unblock = func() { <-a.backupStorage.slot }
			case "export-slot":
				s := a.historyService()
				s.exportSlot <- struct{}{}
				unblock = func() { <-s.exportSlot }
			case "config":
				a.configPersistMu.Lock()
				unblock = a.configPersistMu.Unlock
			case "benchmark":
				storageBenchmarkMu.Lock()
				unblock = storageBenchmarkMu.Unlock
			case "removed":
				now := time.Now()
				a.configs["SPEED"].RemovedAt = &now
				unblock = func() { a.configs["SPEED"].RemovedAt = nil }
			}
			w := historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/SPEED", nil)
			unblock()
			result := storageBenchmarkDecode(t, w)
			if blocked {
				if w.Code != 409 || result.OK || result.Cleanup.Status != "not_needed" {
					t.Fatalf("busy accepted: %d %+v", w.Code, result)
				}
			} else if w.Code != 200 || !result.OK || result.Cleanup.Status != "removed" {
				// 备份、检查、索引扫描和配置保存都不该挡住测速。
				t.Fatalf("unrelated work blocked the benchmark: %d %+v", w.Code, result)
			}
			_, release, err := a.acquireStorageBenchmark("SPEED")
			if err != nil {
				t.Fatalf("benchmark lock leaked: %v", err)
			}
			release()
			release() // The lease release is idempotent.
			storageBenchmarkNoFiles(t, root)
		})
	}
}

func TestStorageBenchmarkLeaseLeavesOtherOperationsFree(t *testing.T) {
	a, _, _ := storageBenchmarkFixture(t)
	_, release, err := a.acquireStorageBenchmark("SPEED")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if !a.configPersistMu.TryLock() {
		t.Fatal("benchmark must not hold configuration saving")
	}
	a.configPersistMu.Unlock()
	if !a.backupSem.tryAcquire() {
		t.Fatal("benchmark must not occupy backup slots")
	}
	a.backupSem.release()
	if len(a.backupInProgress) != 0 {
		t.Fatal("benchmark must not mark devices as backing up")
	}
	// Concurrent calls must reject immediately rather than queue another measurement.
	if _, cleanup, err := a.acquireStorageBenchmark("SPEED"); err == nil {
		cleanup()
		t.Fatal("parallel benchmark admitted")
	}
	release()
	_, again, err := a.acquireStorageBenchmark("SPEED")
	if err != nil {
		t.Fatalf("release did not free the benchmark: %v", err)
	}
	again()
}

func TestStorageBenchmarkLastReportsRunning(t *testing.T) {
	a, h, _ := storageBenchmarkFixture(t)
	if storageBenchmarkGet(t, h, "SPEED").Running {
		t.Fatal("idle benchmark reported as running")
	}
	_, release, err := a.acquireStorageBenchmark("SPEED")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if !storageBenchmarkGet(t, h, "SPEED").Running {
		t.Fatal("running benchmark not reported")
	}
	// 被拒绝的第二次请求不能把“正在测速”的标记清掉。
	if _, cleanup, err := a.acquireStorageBenchmark("SPEED"); err == nil {
		cleanup()
		t.Fatal("parallel benchmark admitted")
	}
	if !storageBenchmarkGet(t, h, "SPEED").Running {
		t.Fatal("rejected request cleared the running mark")
	}
	release()
	if storageBenchmarkGet(t, h, "SPEED").Running {
		t.Fatal("finished benchmark still reported as running")
	}
	// 准入失败（设备已移除）不能留下“正在测速”的标记。
	now := time.Now()
	a.configStore.mu.Lock()
	stored := a.configStore.configs["SPEED"]
	stored.RemovedAt = &now
	a.configStore.configs["SPEED"] = stored
	a.configStore.mu.Unlock()
	if _, cleanup, err := a.acquireStorageBenchmark("SPEED"); err == nil {
		cleanup()
		t.Fatal("removed device admitted")
	}
	if storageBenchmarkActive.Load() {
		t.Fatal("failed admission left the running mark set")
	}
}

func TestStorageBenchmarkDeviceLink(t *testing.T) {
	a, id, _ := liveMediaFixture(t)
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	measure := func() *storageBenchmarkDevice {
		a.mu.Lock()
		delete(a.liveMediaSnapshots, id)
		a.mu.Unlock()
		return a.measureStorageBenchmarkDevice(context.Background(), root, id)
	}
	if got := measure(); got.Status != "skipped" || got.Reason != "no_media" || got.Transport != "usb" {
		t.Fatalf("small media must be skipped: %+v", got)
	}
	payload := make([]byte, 2<<20)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	operations := []string{}
	a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
		size := int64(len(payload))
		switch {
		case argsHas(args, "list"):
			operations = append(operations, "list")
			return json.Marshal(map[string]any{"items": []liveMediaItem{{Path: "DCIM/100APPLE/big.mov", Name: "big.mov", Kind: "file", Size: size, Modified: "2026-11-30T01:00:00Z"}}, "directories": []liveMediaDirectory{{Path: "DCIM/100APPLE", Name: "100APPLE"}}})
		case argsHas(args, "stat"):
			operations = append(operations, "stat")
			return json.Marshal(liveMediaMetadata{Size: size, ModifiedNS: "123"})
		case argsHas(args, "read"):
			operations = append(operations, "read")
			header, _ := json.Marshal(liveMediaMetadata{Size: size, ModifiedNS: "123", Length: size})
			return append(append(header, 10), payload...), nil
		}
		return nil, errors.New("only read-only media operations are allowed")
	}
	got := measure()
	if got.Status != "measured" || got.Reason != "" || got.Transport != "usb" || got.Bytes != int64(len(payload)) || got.DurationSeconds <= 0 || got.BytesPerSecond != float64(got.Bytes)/got.DurationSeconds || got.File != "" {
		t.Fatalf("device link: %+v", got)
	}
	if !reflect.DeepEqual(operations, []string{"list", "stat", "read"}) {
		t.Fatalf("unexpected phone operations: %v", operations)
	}
	a.devices[id].Connection = connectTypeNetwork
	if got := measure(); got.Status != "measured" || got.Transport != connectTypeNetwork {
		t.Fatalf("network transport: %+v", got)
	}
	a.backupInProgress[id] = true
	if got := measure(); got.Status != "skipped" || got.Reason != "busy" {
		t.Fatalf("backup in progress: %+v", got)
	}
	delete(a.backupInProgress, id)
	a.devices[id].IsOnline = false
	if got := measure(); got.Status != "skipped" || got.Reason != "offline" {
		t.Fatalf("offline: %+v", got)
	}
	a.runtimeConfig.LiveMediaTool = filepath.Join(t.TempDir(), "missing")
	if got := measure(); got.Status != "skipped" || got.Reason != "unsupported" {
		t.Fatalf("missing tool: %+v", got)
	}
	storageBenchmarkNoFiles(t, dir)
	if len(a.liveMediaReaders) != 0 {
		t.Fatal("phone read ownership leaked")
	}
}

func TestStorageBenchmarkDirectoryBoundaries(t *testing.T) {
	a, _, root := storageBenchmarkFixture(t)
	for _, path := range []string{filepath.Join(root, "missing"), t.TempDir()} {
		if handle, err := a.openStorageBenchmarkRoot(path); err == nil {
			handle.Close()
			t.Fatalf("invalid destination accepted: %s", path)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing destination was created")
	}
	outside := t.TempDir()
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if handle, err := a.openStorageBenchmarkRoot(link); err == nil {
		handle.Close()
		t.Fatal("symlink escape accepted")
	}
}

func TestStorageBenchmarkPinnedRootSurvivesPathReplacement(t *testing.T) {
	a, _, root := storageBenchmarkFixture(t)
	target := filepath.Join(root, "selected")
	if err := os.Mkdir(target, 0755); err != nil {
		t.Fatal(err)
	}
	handle, err := a.openStorageBenchmarkRoot(target)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	moved := filepath.Join(root, "original")
	if err := os.Rename(target, moved); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, target); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	result, err := runStorageBenchmark(context.Background(), handle, nil)
	if err != nil || result.Cleanup.Status != "removed" || !result.ChecksumVerified {
		t.Fatalf("pinned root: %+v %v", result, err)
	}
	storageBenchmarkNoFiles(t, moved)
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatal("replacement path was followed")
	}
}

type storageBenchmarkTestFile struct {
	*os.File
	write func([]byte) (int, error)
	read  func([]byte) (int, error)
	sync  func() error
	seek  func(int64, int) (int64, error)
	close func() error
}

func (f *storageBenchmarkTestFile) Write(p []byte) (int, error) {
	if f.write != nil {
		return f.write(p)
	}
	return f.File.Write(p)
}
func (f *storageBenchmarkTestFile) Read(p []byte) (int, error) {
	if f.read != nil {
		return f.read(p)
	}
	return f.File.Read(p)
}
func (f *storageBenchmarkTestFile) Sync() error {
	if f.sync != nil {
		return f.sync()
	}
	return f.File.Sync()
}
func (f *storageBenchmarkTestFile) Seek(offset int64, whence int) (int64, error) {
	if f.seek != nil {
		return f.seek(offset, whence)
	}
	return f.File.Seek(offset, whence)
}
func (f *storageBenchmarkTestFile) Close() error {
	if f.close != nil {
		return f.close()
	}
	return f.File.Close()
}

func TestStorageBenchmarkIOFailuresCancellationAndCleanup(t *testing.T) {
	a, h, savedDirectory := storageBenchmarkFixture(t)
	prior := storageBenchmarkDecode(t, historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/SPEED", nil))
	if !prior.OK || !prior.ResultSaved {
		t.Fatalf("seed failed: %+v", prior)
	}
	for _, kind := range []string{"short-io", "write", "zero-write", "sync", "read", "checksum", "cancel-write", "cancel-read", "timeout", "cleanup", "close", "collision", "replacement", "random"} {
		t.Run(kind, func(t *testing.T) {
			rootPath := t.TempDir()
			root, err := os.OpenRoot(rootPath)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if kind == "timeout" {
				var stop context.CancelFunc
				ctx, stop = context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer stop()
			}
			ops := storageBenchmarkIO{lstat: root.Lstat, remove: root.Remove}
			// Default cryptographic random source from the production boundary.
			ops.random = rand.Reader
			opened, removed, readCalls, syncCalls := 0, 0, 0, 0
			ops.remove = func(name string) error {
				removed++
				if !strings.HasPrefix(name, ".iphonebackup-speed-") || strings.ContainsAny(name, "/\\") {
					t.Fatal("unsafe cleanup name")
				}
				if kind == "cleanup" {
					return os.ErrPermission
				}
				return root.Remove(name)
			}
			ops.open = func(name string) (storageBenchmarkFile, error) {
				opened++
				if kind == "collision" {
					return nil, os.ErrExist
				}
				f, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
				if err != nil {
					return nil, err
				}
				wrapped := &storageBenchmarkTestFile{File: f}
				wrapped.sync = func() error {
					syncCalls++
					if kind == "sync" {
						return os.ErrPermission
					}
					if kind == "short-io" {
						time.Sleep(20 * time.Millisecond)
					}
					return f.Sync()
				}
				wrapped.write = func(p []byte) (int, error) {
					if kind == "write" {
						return 0, os.ErrPermission
					}
					if kind == "zero-write" {
						return 0, nil
					}
					if kind == "short-io" {
						p = p[:min(len(p), 64<<10)]
					}
					n, err := f.Write(p)
					if kind == "cancel-write" {
						cancel()
					}
					return n, err
				}
				wrapped.read = func(p []byte) (int, error) {
					readCalls++
					if kind == "read" {
						return 0, io.ErrUnexpectedEOF
					}
					if kind == "short-io" {
						p = p[:min(len(p), 64<<10)]
					}
					n, err := f.Read(p)
					if kind == "checksum" && n > 0 {
						p[0] ^= 0xff
					}
					if kind == "cancel-read" {
						cancel()
					}
					return n, err
				}
				if kind == "close" {
					wrapped.close = func() error { _ = f.Close(); return os.ErrPermission }
				}
				return wrapped, nil
			}
			if kind == "replacement" {
				if err := os.WriteFile(filepath.Join(rootPath, "sentinel"), []byte("do not delete"), 0600); err != nil {
					t.Fatal(err)
				}
				ops.lstat = func(string) (os.FileInfo, error) { return root.Lstat("sentinel") }
			}
			if kind == "random" {
				ops.random = storageBenchmarkBrokenReader{}
			}
			result, err := runStorageBenchmark(ctx, root, &ops)
			if err != nil {
				result.UDID, result.Directory = "SPEED", savedDirectory
				result, err = a.finishStorageBenchmark(ctx, result, err)
				if !result.CompletedAt.IsZero() || result.ResultSaved || result.SaveError != "" {
					t.Fatalf("failed run acquired completion/persistence state: %+v", result)
				}
				last := storageBenchmarkGet(t, h, "SPEED")
				if last.LastResult == nil || !reflect.DeepEqual(*last.LastResult, prior) {
					t.Fatalf("failed run replaced last success: %+v", last)
				}
			}
			response := httptest.NewRecorder()
			storageBenchmarkReply(response, result, err)
			reply := storageBenchmarkDecode(t, response)
			if reply.Cleanup.Status != result.Cleanup.Status || (err != nil && (reply.OK || reply.Code == "" || reply.Error == "")) {
				t.Fatalf("failure/cleanup response contract: %d %+v", response.Code, reply)
			}
			if kind == "checksum" && (response.Code != 422 || reply.Code != "storage_benchmark_checksum") {
				t.Fatalf("checksum response contract: %d %+v", response.Code, reply)
			}
			switch kind {
			case "short-io":
				if err != nil || !result.ChecksumVerified || !result.WriteSynced || result.Write.DurationSeconds < .02 || result.Read.Bytes != storageBenchmarkBytes {
					t.Fatalf("short I/O: %+v %v", result, err)
				}
			case "timeout", "collision", "random":
				if err == nil || removed != 0 || result.Cleanup.Status != "not_needed" {
					t.Fatalf("pre-create failure: %+v %v", result, err)
				}
				if kind != "collision" && opened != 0 {
					t.Fatal("file created before admission/data generation succeeded")
				}
			case "cleanup", "replacement":
				if err == nil || result.Cleanup.Status != "failed" || !strings.HasPrefix(result.Cleanup.File, ".iphonebackup-speed-") || result.Cleanup.Error == "" {
					t.Fatalf("cleanup failure: %+v %v", result, err)
				}
				if kind == "replacement" && removed != 0 {
					t.Fatal("replacement file was deleted")
				}
			default:
				if err == nil || result.Cleanup.Status != "removed" || removed != 1 {
					t.Fatalf("failure not cleaned: %+v %v", result, err)
				}
			}
			if (kind == "write" || kind == "zero-write" || kind == "sync" || kind == "cancel-write") && (readCalls != 0 || result.WriteSynced) {
				t.Fatal("read started before successful fsync")
			}
			if kind == "short-io" && syncCalls != 1 {
				t.Fatal("fsync missing")
			}
			if kind == "cancel-write" || kind == "cancel-read" {
				if !errors.Is(err, context.Canceled) || result.ChecksumVerified {
					t.Fatalf("cancellation: %+v %v", result, err)
				}
			}
			if kind == "checksum" && result.ChecksumVerified {
				t.Fatal("corrupt data verified")
			}
			if kind != "cleanup" && kind != "replacement" {
				storageBenchmarkNoFiles(t, rootPath)
			}
		})
	}
}

func storageBenchmarkResultPath(a *application, udid, directory string) string {
	return filepath.Join(a.paths.ConfigsRoot, storageBenchmarkFolder, storageBenchmarkKey(udid, directory)+".json")
}

func storageBenchmarkGet(t *testing.T, h http.Handler, udid string) storageBenchmarkLast {
	t.Helper()
	// Deliberately no CSRF token: this is a read-only request through the existing route middleware.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/storage-benchmark/"+udid, nil))
	var last storageBenchmarkLast
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &last) != nil || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET: %d %s", w.Code, w.Body)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil || len(fields) != 4 || fields["last_result"] == nil || fields["running"] == nil {
		t.Fatalf("GET envelope: %s %v", w.Body, err)
	}
	return last
}

type storageBenchmarkTreeEntry struct {
	Mode     os.FileMode
	Modified time.Time
	Data     string
}

func storageBenchmarkTree(t *testing.T, root string) map[string]storageBenchmarkTreeEntry {
	t.Helper()
	entries := make(map[string]storageBenchmarkTreeEntry)
	if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		var data []byte
		if info.Mode().IsRegular() {
			data, err = os.ReadFile(path)
		}
		entries[path] = storageBenchmarkTreeEntry{info.Mode(), info.ModTime(), string(data)}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestStorageBenchmarkGetReadOnlyDuringLease(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "missing", true: "saved"}[existing], func(t *testing.T) {
			a, h, root := storageBenchmarkFixture(t)
			if existing {
				result := storageBenchmarkDecode(t, historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/SPEED", nil))
				if !result.ResultSaved {
					t.Fatalf("seed failed: %+v", result)
				}
			}
			_, release, err := a.acquireStorageBenchmark("SPEED")
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			beforeConfig, beforeBackup := storageBenchmarkTree(t, a.paths.ConfigsRoot), storageBenchmarkTree(t, root)
			slots, flags := a.backupSem.inUse(), len(a.backupInProgress)
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/storage-benchmark/SPEED", nil))
				done <- w
			}()
			select {
			case w := <-done:
				var last storageBenchmarkLast
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &last) != nil || last.Directory != root || (last.LastResult != nil) != existing {
					t.Fatalf("GET waited for or used admission: %d %s", w.Code, w.Body)
				}
			case <-time.After(time.Second):
				t.Fatal("GET blocked on benchmark/configuration lease")
			}
			if !reflect.DeepEqual(beforeConfig, storageBenchmarkTree(t, a.paths.ConfigsRoot)) || !reflect.DeepEqual(beforeBackup, storageBenchmarkTree(t, root)) || a.backupSem.inUse() != slots || len(a.backupInProgress) != flags {
				t.Fatal("GET changed files, directory permissions/timestamps, or admission state")
			}
			if !existing {
				if _, err := os.Lstat(filepath.Join(a.paths.ConfigsRoot, storageBenchmarkFolder)); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("GET created the result directory")
				}
			}
		})
	}
}

func TestStorageBenchmarkResultIsolationAndReload(t *testing.T) {
	a, h, root := storageBenchmarkFixture(t)
	first := storageBenchmarkDecode(t, historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/SPEED", nil))
	if !first.ResultSaved {
		t.Fatalf("seed failed: %+v", first)
	}
	alternate := filepath.Join(root, "alternate")
	if err := os.Mkdir(alternate, 0755); err != nil {
		t.Fatal(err)
	}
	selectDirectory := func(udid, path string) {
		t.Helper()
		saved := a.defaultBackupConfig(udid, "offline")
		saved.RegistrationState = registrationRegistered
		saved.BackupDirectory = path
		if err := a.configStore.Put(*saved); err != nil {
			t.Fatal(err)
		}
		// Unsaved in-memory paths must not influence GET or POST.
		a.configs[udid] = a.defaultBackupConfig(udid, "offline")
		a.configs[udid].RegistrationState = registrationRegistered
	}
	selectDirectory("SPEED", alternate)
	if last := storageBenchmarkGet(t, h, "SPEED"); last.LastResult != nil || last.Directory != alternate {
		t.Fatalf("directory results crossed: %+v", last)
	}
	second := storageBenchmarkDecode(t, historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/SPEED", nil))
	latest := storageBenchmarkDecode(t, historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/SPEED", nil))
	if !second.ResultSaved || !latest.ResultSaved || !latest.CompletedAt.After(second.CompletedAt) {
		t.Fatalf("latest successful replacement: %+v %+v", second, latest)
	}
	second = latest
	selectDirectory("OTHER", alternate)
	if last := storageBenchmarkGet(t, h, "OTHER"); last.LastResult != nil || last.Directory != alternate {
		t.Fatalf("device results crossed: %+v", last)
	}
	other := storageBenchmarkDecode(t, historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/OTHER", nil))
	if !second.ResultSaved || !other.ResultSaved || second.Directory != alternate || other.UDID != "OTHER" {
		t.Fatalf("isolated POST: %+v %+v", second, other)
	}
	selectDirectory("SPEED", root)
	if last := storageBenchmarkGet(t, h, "SPEED"); last.LastResult == nil || !reflect.DeepEqual(*last.LastResult, first) {
		t.Fatalf("original directory result lost: %+v", last)
	}
	selectDirectory("SPEED", alternate)
	restarted := newApplicationWithRuntime(context.Background(), a.runtimeConfig)
	configs, err := restarted.configStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	for udid, cfg := range configs {
		restarted.configs[udid] = cloneBackupConfig(&cfg)
	}
	for udid, expected := range map[string]storageBenchmarkResult{"SPEED": second, "OTHER": other} {
		last := storageBenchmarkGet(t, restarted.setupRoutes(), udid)
		if last.LastResult == nil || !reflect.DeepEqual(*last.LastResult, expected) {
			t.Fatalf("restart result %s: %+v", udid, last)
		}
	}
	for _, result := range []storageBenchmarkResult{first, second, other} {
		if _, err := os.Stat(storageBenchmarkResultPath(a, result.UDID, result.Directory)); err != nil {
			t.Fatalf("isolated record lost: %v", err)
		}
	}
}

func TestStorageBenchmarkSaveFailureKeepsMeasurementAndPriorResult(t *testing.T) {
	a, h, root := storageBenchmarkFixture(t)
	prior := storageBenchmarkDecode(t, historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/SPEED", nil))
	if !prior.ResultSaved {
		t.Fatalf("seed failed: %+v", prior)
	}
	dir := filepath.Join(a.paths.ConfigsRoot, storageBenchmarkFolder)
	retained := dir + "-retained"
	if err := os.Rename(dir, retained); err != nil {
		t.Fatal(err)
	}
	before := storageBenchmarkTree(t, retained)
	if err := os.WriteFile(dir, []byte("offline save failure sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	w := historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/SPEED", nil)
	result := storageBenchmarkDecode(t, w)
	if w.Code != 200 || !result.OK || result.ResultSaved || result.SaveError == "" || result.CompletedAt.IsZero() || !result.WriteSynced || !result.ChecksumVerified || result.Cleanup.Status != "removed" || result.Error != "" || result.Code != "" || result.Write.Bytes != storageBenchmarkBytes || result.Read.Bytes != storageBenchmarkBytes {
		t.Fatalf("persistence failure falsified measurement: %d %+v", w.Code, result)
	}
	if !reflect.DeepEqual(before, storageBenchmarkTree(t, retained)) {
		t.Fatal("prior result changed on save failure")
	}
	if err := os.Rename(dir, dir+"-blocked"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(retained, dir); err != nil {
		t.Fatal(err)
	}
	if last := storageBenchmarkGet(t, h, "SPEED"); last.LastResult == nil || !reflect.DeepEqual(*last.LastResult, prior) {
		t.Fatalf("save failure replaced last successful result: %+v", last)
	}
	storageBenchmarkNoFiles(t, root)
}

func TestStorageBenchmarkSavePreservesDirectoryModesAndLimitsSize(t *testing.T) {
	a, h, root := storageBenchmarkFixture(t)
	dir := filepath.Join(a.paths.ConfigsRoot, storageBenchmarkFolder)
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	modes := make(map[string]os.FileMode)
	for _, path := range []string{a.paths.ConfigsRoot, dir} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		modes[path] = info.Mode()
	}
	result := storageBenchmarkDecode(t, historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/SPEED", nil))
	if !result.ResultSaved {
		t.Fatalf("save failed: %+v", result)
	}
	for path, mode := range modes {
		info, err := os.Stat(path)
		if err != nil || info.Mode() != mode {
			t.Fatalf("existing directory mode changed: %s %v", path, err)
		}
	}
	path := storageBenchmarkResultPath(a, "SPEED", root)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	result.Notice = strings.Repeat("x", storageBenchmarkMaxSize)
	if err := a.saveStorageBenchmarkResult(result); err == nil {
		t.Fatal("oversized result saved")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatal("oversized save changed prior result")
	}
}

func TestStorageBenchmarkGetRejectsCorruptRecordsWithoutRepair(t *testing.T) {
	a, h, root := storageBenchmarkFixture(t)
	result := storageBenchmarkDecode(t, historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/SPEED", nil))
	if !result.ResultSaved {
		t.Fatalf("seed failed: %+v", result)
	}
	path := storageBenchmarkResultPath(a, "SPEED", root)
	for name, mutate := range map[string]func(*storageBenchmarkRecord){
		"schema":      func(r *storageBenchmarkRecord) { r.SchemaVersion++ },
		"key":         func(r *storageBenchmarkRecord) { r.Key = strings.Repeat("0", 64) },
		"device":      func(r *storageBenchmarkRecord) { r.Result.UDID = "OTHER" },
		"directory":   func(r *storageBenchmarkRecord) { r.Result.Directory = root + "-other" },
		"time":        func(r *storageBenchmarkRecord) { r.Result.CompletedAt = time.Time{} },
		"failed":      func(r *storageBenchmarkRecord) { r.Result.OK = false },
		"unconfirmed": func(r *storageBenchmarkRecord) { r.Result.ResultSaved = false },
		"save-error":  func(r *storageBenchmarkRecord) { r.Result.SaveError = "not confirmed" },
		"cleanup":     func(r *storageBenchmarkRecord) { r.Result.Cleanup.Status = "failed" },
		"fsync":       func(r *storageBenchmarkRecord) { r.Result.WriteSynced = false },
		"checksum":    func(r *storageBenchmarkRecord) { r.Result.ChecksumVerified = false },
		"digest":      func(r *storageBenchmarkRecord) { r.Result.SHA256 = strings.Repeat("z", 64) },
		"bytes":       func(r *storageBenchmarkRecord) { r.Result.Write.Bytes-- },
		"duration":    func(r *storageBenchmarkRecord) { r.Result.Read.DurationSeconds = 0 },
		"rate":        func(r *storageBenchmarkRecord) { r.Result.Read.BytesPerSecond *= 2 },
		"total":       func(r *storageBenchmarkRecord) { r.Result.DurationSeconds = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			record := storageBenchmarkRecord{SchemaVersion: 1, Key: storageBenchmarkKey("SPEED", root), Result: result}
			mutate(&record)
			data, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			storageBenchmarkAssertBadRecord(t, a, h, path, data)
		})
	}
	for name, data := range map[string][]byte{
		"truncated": []byte(`{"schema_version":1`),
		"too-large": []byte(strings.Repeat(" ", storageBenchmarkMaxSize+1)),
		"null":      []byte("null"),
		"trailing":  []byte("{} {}"),
		"unknown":   []byte(`{"unexpected":true}`),
	} {
		t.Run(name, func(t *testing.T) { storageBenchmarkAssertBadRecord(t, a, h, path, data) })
	}
}

func storageBenchmarkAssertBadRecord(t *testing.T, a *application, h http.Handler, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	before := storageBenchmarkTree(t, a.paths.ConfigsRoot)
	w := historyRequest(t, a, h, http.MethodGet, "/api/storage-benchmark/SPEED", nil)
	result := storageBenchmarkDecode(t, w)
	if w.Code != 500 || result.Code != "storage_benchmark_result_read" || result.Error == "" {
		t.Fatalf("bad record hidden: %d %s", w.Code, w.Body)
	}
	if !reflect.DeepEqual(before, storageBenchmarkTree(t, a.paths.ConfigsRoot)) {
		t.Fatal("GET repaired, removed or rewrote corrupt evidence")
	}
}

func TestStorageBenchmarkGetDirectoryAndDeviceAuthorization(t *testing.T) {
	for _, kind := range []string{"removed-memory", "removed-saved", "removing", "unknown-memory", "no-store", "outside", "missing", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			a, h, root := storageBenchmarkFixture(t)
			status := http.StatusConflict
			switch kind {
			case "removed-memory":
				now := time.Now()
				a.configs["SPEED"].RemovedAt = &now
			case "removed-saved":
				saved := a.configStore.configs["SPEED"]
				now := time.Now()
				saved.RemovedAt = &now
				a.configStore.configs["SPEED"] = saved
			case "removing":
				a.deviceRemovalPending["SPEED"] = true
			case "unknown-memory":
				delete(a.configs, "SPEED")
			case "no-store":
				a.configStore = nil
			default:
				status = http.StatusBadRequest
				saved := a.configStore.configs["SPEED"]
				saved.BackupDirectory = filepath.Join(root, "missing")
				if kind == "outside" {
					saved.BackupDirectory = t.TempDir()
				} else if kind == "symlink" {
					if err := os.Symlink(t.TempDir(), saved.BackupDirectory); err != nil {
						t.Fatal(err)
					}
				}
				a.configStore.configs["SPEED"] = saved
			}
			w := historyRequest(t, a, h, http.MethodGet, "/api/storage-benchmark/SPEED", nil)
			if w.Code != status {
				t.Fatalf("unauthorized GET: %d %s", w.Code, w.Body)
			}
			storageBenchmarkNoFiles(t, root)
		})
	}
}

func TestStorageBenchmarkResultStoreBoundariesAndIOErrors(t *testing.T) {
	for _, kind := range []string{"directory-link", "file-link", "dangling-link", "file-directory", "config-link"} {
		t.Run(kind, func(t *testing.T) {
			a, h, root := storageBenchmarkFixture(t)
			outside := t.TempDir()
			dir := filepath.Join(a.paths.ConfigsRoot, storageBenchmarkFolder)
			if kind == "directory-link" {
				if err := os.Symlink(outside, dir); err != nil {
					t.Fatal(err)
				}
			} else if kind == "config-link" {
				link := filepath.Join(t.TempDir(), "config-link")
				if err := os.Symlink(a.paths.ConfigsRoot, link); err != nil {
					t.Fatal(err)
				}
				a.paths.ConfigsRoot = link
			} else {
				if err := os.Mkdir(dir, 0755); err != nil {
					t.Fatal(err)
				}
				file := storageBenchmarkResultPath(a, "SPEED", root)
				if kind == "file-directory" {
					if err := os.Mkdir(file, 0755); err != nil {
						t.Fatal(err)
					}
				} else {
					target := filepath.Join(outside, "sentinel")
					if kind != "dangling-link" {
						if err := os.WriteFile(target, []byte("outside evidence"), 0600); err != nil {
							t.Fatal(err)
						}
					}
					if err := os.Symlink(target, file); err != nil {
						t.Fatal(err)
					}
				}
			}
			before := storageBenchmarkTree(t, outside)
			w := historyRequest(t, a, h, http.MethodGet, "/api/storage-benchmark/SPEED", nil)
			if w.Code != 500 || storageBenchmarkDecode(t, w).Code != "storage_benchmark_result_read" {
				t.Fatalf("unsafe/unreadable store accepted: %d %s", w.Code, w.Body)
			}
			if kind == "directory-link" || kind == "config-link" || kind == "file-directory" {
				w = historyRequest(t, a, h, http.MethodPost, "/api/storage-benchmark/SPEED", nil)
				result := storageBenchmarkDecode(t, w)
				if w.Code != 200 || !result.OK || result.ResultSaved || result.SaveError == "" {
					t.Fatalf("save escaped root: %d %+v", w.Code, result)
				}
			}
			if !reflect.DeepEqual(before, storageBenchmarkTree(t, outside)) {
				t.Fatal("result access modified data outside its root")
			}
		})
	}
}

// Kept local to this test file; no package-global injection.
type storageBenchmarkBrokenReader struct{}

func (storageBenchmarkBrokenReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
