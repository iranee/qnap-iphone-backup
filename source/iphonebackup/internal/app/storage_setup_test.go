package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func storageSetupFixture(t *testing.T, setup bool) (*application, http.Handler, string, string) {
	t.Helper()
	a, _, root, outside := sharedDirectoryFixture(t)
	a.runtimeConfig.StorageConfigFile = filepath.Join(t.TempDir(), "storage.json")
	if setup {
		a.storageReady = make(chan runtimeConfig, 1)
	}
	a.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		t.Fatal("storage setup must not run device commands")
		return nil, nil
	}
	return a, a.setupRoutes(), root, outside
}

func TestStorageSetupUsesConsoleWithoutDeviceRoutes(t *testing.T) {
	a, h, _, _ := storageSetupFixture(t, true)
	w := historyRequest(t, a, h, "GET", "/", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("home: %d %s", w.Code, w.Body)
	}
	for _, text := range []string{`data-storage-setup="true"`, `src="/static/js/app.js`, `name="iphonebackup-csrf"`} {
		if !strings.Contains(w.Body.String(), text) {
			t.Errorf("setup home missing %q", text)
		}
	}
	if strings.Contains(w.Body.String(), "/static/storage.js") || strings.Contains(w.Body.String(), "href=\"/storage\"") {
		t.Fatal("standalone storage page still referenced")
	}
	for _, path := range []string{"/storage", "/api/status", "/api/events", "/api/refresh", "/api/backup/TEST"} {
		w := historyRequest(t, a, h, "GET", path, nil)
		if w.Code != http.StatusNotFound {
			t.Errorf("device route %s exposed during setup: %d", path, w.Code)
		}
	}
	w = historyRequest(t, a, h, "GET", "/healthz", nil)
	if !strings.Contains(w.Body.String(), `"storage_setup"`) {
		t.Fatal("setup health incorrectly reports normal operation")
	}
}

func TestStorageSetupSavesSelectionWithoutSwitchingLivePaths(t *testing.T) {
	a, h, root, _ := storageSetupFixture(t, true)
	before := a.paths.ConfigsRoot
	w := historyRequest(t, a, h, "POST", "/api/storage", map[string]string{"path": root})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"starting":true`) {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	selected, err := readStorageSelection(a.runtimeConfig.StorageConfigFile)
	if err != nil || selected.DataRoot != root {
		t.Fatalf("selection: %+v %v", selected, err)
	}
	select {
	case cfg := <-a.storageReady:
		if cfg.ConfigsRoot != filepath.Join(root, "configs") || cfg.BackupsRoot != filepath.Join(root, "backups") || cfg.PairingDir != filepath.Join(root, "lockdown") {
			t.Fatal("selected runtime does not use the three storage subdirectories")
		}
	default:
		t.Fatal("saved selection not signalled")
	}
	if a.paths.ConfigsRoot != before {
		t.Fatal("request switched active paths")
	}
	w = historyRequest(t, a, h, "POST", "/api/storage", map[string]string{"path": root})
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate setup commit: %d", w.Code)
	}
}

func TestStorageChangeRequiresRestartAndPreservesExistingData(t *testing.T) {
	a, h, root, _ := storageSetupFixture(t, false)
	sentinel := filepath.Join(root, "keep-existing-data")
	if err := os.WriteFile(sentinel, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	before := a.paths
	w := historyRequest(t, a, h, "POST", "/api/storage", map[string]string{"path": root})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"restart_required":true`) || strings.Contains(w.Body.String(), `"starting":true`) {
		t.Fatalf("change: %d %s", w.Code, w.Body)
	}
	if a.paths.ConfigsRoot != before.ConfigsRoot || a.paths.BackupsRoot != before.BackupsRoot {
		t.Fatal("active storage changed without restart")
	}
	data, err := os.ReadFile(sentinel)
	if err != nil || string(data) != "unchanged" {
		t.Fatal("existing data changed")
	}
	w = historyRequest(t, a, h, "GET", "/api/storage", nil)
	var state struct {
		Active string `json:"active_root"`
		Saved  string `json:"saved_root"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil || state.Active != filepath.Dir(before.ConfigsRoot) || state.Saved != root {
		t.Fatalf("active/saved state: %+v %v", state, err)
	}
	cfg, err := prepareStorage(context.Background(), a.runtimeConfig)
	if err != nil || cfg.ConfigsRoot != filepath.Join(root, "configs") {
		t.Fatalf("saved path not loaded on next start: %+v %v", cfg, err)
	}
}

func TestStorageSelectionRejectsOutsideAndLinkedChildren(t *testing.T) {
	a, h, root, outside := storageSetupFixture(t, true)
	w := historyRequest(t, a, h, "POST", "/api/storage", map[string]string{"path": outside})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("outside share accepted: %d", w.Code)
	}
	if err := os.Symlink(outside, filepath.Join(root, "configs")); err != nil {
		t.Fatal(err)
	}
	w = historyRequest(t, a, h, "POST", "/api/storage", map[string]string{"path": root})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("linked config directory accepted: %d", w.Code)
	}
	if _, err := os.Stat(a.runtimeConfig.StorageConfigFile); !os.IsNotExist(err) {
		t.Fatal("rejected path was persisted")
	}
	if len(a.storageReady) != 0 {
		t.Fatal("invalid selection started the application")
	}
}

func TestStorageSelectionRequiresAuthenticationAndCSRF(t *testing.T) {
	a, h, root, _ := storageSetupFixture(t, true)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/api/storage", strings.NewReader(`{"path":"`+root+`"}`)))
	if w.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF accepted: %d", w.Code)
	}
	a.runtimeConfig.AuthEnabled = true
	a.authManager = newBootstrapAuthManager(a.runtimeConfig)
	w = historyRequest(t, a, a.setupRoutes(), "GET", "/api/storage", nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated storage access: %d", w.Code)
	}
}

func TestStorageLoginSeedPreservesOriginalCredentials(t *testing.T) {
	a, _, root, _ := storageSetupFixture(t, true)
	a.authManager.enabled = true
	a.authManager.passwordHash = sha256.Sum256([]byte("synthetic-new-password"))
	cfg := storageRuntime(a.runtimeConfig, root)
	if err := a.seedStorageLogin(cfg); err != nil {
		t.Fatal(err)
	}
	path := newAppPaths(cfg).AuthCredentialsFile
	digest, err := readAuthDigest(path)
	if err != nil || digest != a.authManager.passwordHash {
		t.Fatal("new location did not inherit current password digest")
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	a.authManager.passwordHash = sha256.Sum256([]byte("synthetic-other-password"))
	if err := a.seedStorageLogin(cfg); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatal("existing credentials overwritten")
	}
}

func TestStorageSelectionWriteFailureDoesNotStart(t *testing.T) {
	a, _, root, _ := storageSetupFixture(t, true)
	a.runtimeConfig.StorageConfigFile = t.TempDir()
	w := historyRequest(t, a, a.setupRoutes(), "POST", "/api/storage", map[string]string{"path": root})
	if w.Code != http.StatusInternalServerError || len(a.storageReady) != 0 || a.storageCommitted {
		t.Fatalf("failed write committed selection: %d %s", w.Code, w.Body)
	}
}
