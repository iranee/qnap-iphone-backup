package app

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sharedDirectoryFixture(t *testing.T) (*application, http.Handler, string, string) {
	t.Helper()
	root, outside := t.TempDir(), t.TempDir()
	cfg := defaultRuntimeConfig()
	cfg.ConfigsRoot = t.TempDir()
	cfg.BackupsRoot = filepath.Join(root, "backups")
	cfg.ShareConfigFile = filepath.Join(t.TempDir(), "smb.conf")
	if err := os.WriteFile(cfg.ShareConfigFile, []byte("[global]\npath = /\n[Downloads]\npath = "+root+"\n[IPC$]\npath = /\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a := newApplicationWithRuntime(context.Background(), cfg)
	t.Cleanup(a.closeBackupIndex)
	if err := a.initializeSecurity(); err != nil {
		t.Fatal(err)
	}
	return a, a.setupRoutes(), root, outside
}

func TestSharedDirectoryBrowseCreateAndSave(t *testing.T) {
	a, h, root, outside := sharedDirectoryFixture(t)
	w := historyRequest(t, a, h, "GET", "/api/directories", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Downloads") || strings.Contains(w.Body.String(), "IPC$") {
		t.Fatalf("roots: %d %s", w.Code, w.Body)
	}
	w = historyRequest(t, a, h, "POST", "/api/directories", map[string]string{"path": root, "name": "手机备份"})
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var result map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(result["path"]); err != nil || !info.IsDir() {
		t.Fatal("folder not created")
	}
	cfg := validBackupConfig(root)
	cfg.BackupDirectory = result["path"]
	a.devices[cfg.UDID] = &device{UDID: cfg.UDID, Name: "Directory test"}
	a.configs[cfg.UDID] = a.defaultBackupConfig(cfg.UDID, "Directory test")
	a.configs[cfg.UDID].RegistrationState = registrationRegistered
	w = historyRequest(t, a, h, "POST", "/api/save-config/"+cfg.UDID, map[string]string{"backup_directory": cfg.BackupDirectory})
	if w.Code != http.StatusOK {
		t.Fatalf("save shared path: %d %s", w.Code, w.Body)
	}
	w = historyRequest(t, a, h, "POST", "/api/save-config/"+cfg.UDID, map[string]string{"backup_directory": outside})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("save outside path: %d %s", w.Code, w.Body)
	}
	if err := a.configStore.Put(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := a.configStore.Load(); err != nil {
		t.Fatal(err)
	}
	cfg.BackupDirectory = outside
	if err := a.configStore.Put(cfg); err == nil {
		t.Fatal("outside path persisted")
	}
	for _, body := range []map[string]string{
		{"path": outside, "name": "outside"},
		{"path": root, "name": "../outside"},
		{"path": root, "name": ".iosbackup-history"},
		{"path": root, "name": "a/b"},
	} {
		if w := historyRequest(t, a, h, "POST", "/api/directories", body); w.Code < 400 {
			t.Fatalf("unsafe create accepted: %v", body)
		}
	}
	w = historyRequest(t, a, h, "POST", "/api/check-dir", map[string]string{"path": filepath.Join(outside, "not-created")})
	if strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatal("outside check accepted")
	}
	if _, err := os.Stat(filepath.Join(outside, "not-created")); !os.IsNotExist(err) {
		t.Fatal("outside directory was touched")
	}
}

func TestSharedDirectoryRejectsSymlinkEscapeAndRemovedShare(t *testing.T) {
	a, _, root, outside := sharedDirectoryFixture(t)
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if handle, _, _, err := a.openDirectoryRoot(filepath.Join(root, "escape", "new")); err == nil {
		handle.Close()
		t.Fatal("symlink escape accepted")
	}
	cfg := validBackupConfig(root)
	if err := a.configStore.Put(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.runtimeConfig.ShareConfigFile, []byte("[global]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.configStore.Put(cfg); err == nil {
		t.Fatal("removed share still accepted")
	}
}

func TestShareConfigEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "smb.conf")
	cfg, err := loadRuntimeConfig(mapEnv(map[string]string{"IPHONEBACKUP_SHARE_CONFIG": path}))
	if err != nil || cfg.ShareConfigFile != path {
		t.Fatalf("share configuration path: %q %v", cfg.ShareConfigFile, err)
	}
	if _, err := loadRuntimeConfig(mapEnv(map[string]string{"IPHONEBACKUP_SHARE_CONFIG": "relative.conf"})); err == nil {
		t.Fatal("relative share configuration accepted")
	}
}

func TestSharedDirectoryConfigRejectsTruncation(t *testing.T) {
	input := "[Downloads]\npath = /share/downloads\n" + strings.Repeat("# padding\n", 1<<19)
	if shares, err := parseSharedDirectories(strings.NewReader(input)); err == nil || shares != nil {
		t.Fatal("truncated share configuration accepted")
	}
}

func TestSharedDirectoryStartupPreservesUnavailableConfigurations(t *testing.T) {
	saved := make(map[*string]string)
	for _, field := range []*string{&cmdIdeviceID, &cmdIdevicePair, &cmdIdeviceInfo, &cmdIdevicebackup2, &cmdIdeviceAssertion, &cmdUSBMuxd, &cmdNetmuxd, &cmdAddDevice, &cmdPlistutil, &cmdSQLite3, &opensslConfPath, &dirConfigs, &dirBackups, &dirBackupBase, &configFile, &notificationConfigFile} {
		saved[field] = *field
	}
	writer, flags := log.Writer(), log.Flags()
	t.Cleanup(func() {
		for field, value := range saved {
			*field = value
		}
		log.SetOutput(writer)
		log.SetFlags(flags)
	})
	for _, unavailable := range []string{"default-root", "device-root"} {
		t.Run(unavailable, func(t *testing.T) {
			a, _, root, outside := sharedDirectoryFixture(t)
			if err := os.WriteFile(a.runtimeConfig.ShareConfigFile, []byte("[Downloads]\npath = "+root+"\n[Other]\npath = "+outside+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			cfg := validBackupConfig(root)
			cfg.BackupDirectory = outside
			if err := a.configStore.Put(cfg); err != nil {
				t.Fatal(err)
			}
			original := make(map[string][]byte)
			for _, path := range []string{a.configStore.path, a.configStore.lastGoodPath} {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				original[path] = data
			}
			shared := "[global]\n"
			if unavailable == "device-root" {
				shared = "[Downloads]\npath = " + root + "\n"
			}
			if err := os.WriteFile(a.runtimeConfig.ShareConfigFile, []byte(shared), 0600); err != nil {
				t.Fatal(err)
			}
			runtime := a.runtimeConfig
			runtime.ToolsDir = t.TempDir()
			runtime.RuntimeDir = t.TempDir()
			runtime.PairingDir = t.TempDir()
			runtime.Port = 0
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := run(ctx, runtime); err == nil || !strings.Contains(err.Error(), "load shared-directory backup configuration") {
				t.Fatalf("startup did not stop before device discovery: %v", err)
			}
			for path, before := range original {
				after, err := os.ReadFile(path)
				if err != nil || string(after) != string(before) {
					t.Fatal("unavailable shared directory changed saved configurations")
				}
			}
		})
	}
}

func TestSharedDirectoryRequiresAuthenticationAndCSRF(t *testing.T) {
	a, _, root, _ := sharedDirectoryFixture(t)
	h := a.setupRoutes()
	request := httptest.NewRequest("POST", "/api/directories", strings.NewReader(`{"path":"`+filepath.ToSlash(root)+`","name":"blocked"}`))
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatal("directory mutation without CSRF accepted")
	}
	a.runtimeConfig.AuthEnabled = true
	a.authManager = newBootstrapAuthManager(a.runtimeConfig)
	if err := a.initializeSecurity(); err != nil {
		t.Fatal(err)
	}
	response = httptest.NewRecorder()
	a.setupRoutes().ServeHTTP(response, httptest.NewRequest("GET", "/api/directories", nil))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated directory access: %d", response.Code)
	}
}
