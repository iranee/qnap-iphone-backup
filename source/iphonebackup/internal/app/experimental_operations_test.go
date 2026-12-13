package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const experimentalTestUDID = "EXPERIMENTAL-DEVICE"

func newExperimentalOperationsTestApp(t *testing.T, enabled bool) (*application, string) {
	t.Helper()
	root := t.TempDir()
	cfg := defaultRuntimeConfig()
	cfg.ConfigsRoot = filepath.Join(root, "configs")
	cfg.BackupsRoot = filepath.Join(root, "backups")
	cfg.EnableExperimentalOperations = enabled
	app := newApplicationWithRuntime(context.Background(), cfg)
	if err := os.MkdirAll(cfg.ConfigsRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(cfg.BackupsRoot, experimentalTestUDID)
	if err := os.MkdirAll(backupPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupPath, "Manifest.db"), append([]byte("SQLite format 3\x00"), make([]byte, 32)...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupPath, "Info.plist"), []byte("test backup marker"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupPath, "sentinel"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	lastBackup := time.Date(2026, 8, 31, 10, 30, 0, 0, beijingLocation)
	app.devices[experimentalTestUDID] = &device{
		UDID:       experimentalTestUDID,
		Name:       "实验设备",
		IsOnline:   true,
		LastBackup: lastBackup,
	}
	app.configs[experimentalTestUDID] = &backupConfig{
		UDID:            experimentalTestUDID,
		Name:            "实验设备",
		BackupDirectory: cfg.BackupsRoot,
		LastBackup:      lastBackup,
		RestoreEnabled:  true,
	}
	// 备份操作只对已登记的设备开放。
	app.configs[experimentalTestUDID].RegistrationState = registrationRegistered
	return app, backupPath
}

func experimentalOperationRequest(app *application, handler http.HandlerFunc, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set(csrfHeader, app.csrfManager.Token())
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rr := httptest.NewRecorder()
	handler(rr, req)
	return rr
}

func assertExperimentalDisabledResponse(t *testing.T, rr *httptest.ResponseRecorder) {
	t.Helper()
	if rr.Code != http.StatusForbidden {
		t.Fatalf("disabled experimental operation status=%d, want 403; body=%s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type=%q, want application/json", got)
	}
	var response struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatalf("response is not stable JSON: %v; body=%q", err, rr.Body.String())
	}
	if response.Code != "api.experimental_disabled" || response.Error == "" {
		t.Fatalf("unexpected disabled-operation response: %+v", response)
	}
}

func directoryEntryNames(t *testing.T, path string) []string {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestNativeCurrentOperationsDoNotRequireExperimentalFlag(t *testing.T) {
	app, backupPath := newExperimentalOperationsTestApp(t, false)
	app.manifestRows = func(context.Context, string, func(backupManifestRow) error) error { return nil }
	rr := experimentalOperationRequest(app, app.handleBackupUnback, "/api/backup-unback/"+experimentalTestUDID, "")
	op := waitNativeOperation(t, app, rr)
	if op.State != "succeeded" {
		t.Fatalf("unpack: %+v", op)
	}
	if _, err := os.Stat(filepath.Join(backupPath, "_unback_", ".iosbackup-unback.json")); err != nil {
		t.Fatal(err)
	}
	rr = experimentalOperationRequest(app, app.handleDeleteBackup, "/api/delete-backup/"+experimentalTestUDID, `{"confirm_name":"实验设备"}`)
	if rr.Code != 200 {
		t.Fatalf("delete: %d %s", rr.Code, rr.Body.String())
	}
	if _, err := os.Stat(backupPath); !os.IsNotExist(err) {
		t.Fatal("current backup was not deleted")
	}
	if app.enableExperimentalOperations {
		t.Fatal("must not globally enable experiments")
	}
}

func TestExperimentalOperationsPreserveMethodAndCSRFPrecedence(t *testing.T) {
	app := newApplication()
	tests := []struct {
		name       string
		handler    http.HandlerFunc
		path       string
		method     string
		csrf       bool
		wantStatus int
		wantBody   string
	}{
		{name: "unpack method", handler: app.handleBackupUnback, path: "/api/backup-unback/x", method: http.MethodGet, csrf: true, wantStatus: http.StatusMethodNotAllowed, wantBody: `"code":"api.method_not_allowed"`},
		{name: "delete method", handler: app.handleDeleteBackup, path: "/api/delete-backup/x", method: http.MethodGet, csrf: true, wantStatus: http.StatusMethodNotAllowed, wantBody: `"code":"api.method_not_allowed"`},
		{name: "unpack csrf", handler: app.handleBackupUnback, path: "/api/backup-unback/x", method: http.MethodPost, wantStatus: http.StatusForbidden, wantBody: `"code":"api.csrf_required"`},
		{name: "delete csrf", handler: app.handleDeleteBackup, path: "/api/delete-backup/x", method: http.MethodPost, wantStatus: http.StatusForbidden, wantBody: `"code":"api.csrf_required"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			if tt.csrf {
				req.Header.Set(csrfHeader, app.csrfManager.Token())
				req.Header.Set("Sec-Fetch-Site", "same-origin")
			}
			rr := httptest.NewRecorder()
			tt.handler(rr, req)
			if rr.Code != tt.wantStatus || !strings.Contains(rr.Body.String(), tt.wantBody) {
				t.Fatalf("status=%d body=%q, want status=%d containing %q", rr.Code, rr.Body.String(), tt.wantStatus, tt.wantBody)
			}
		})
	}
}

func TestExperimentalOperationsEnabledPreservesExistingEndpointBehavior(t *testing.T) {
	t.Run("unpack starts and publishes", func(t *testing.T) {
		app, backupPath := newExperimentalOperationsTestApp(t, true)
		app.manifestRows = func(context.Context, string, func(backupManifestRow) error) error { return nil }
		rr := experimentalOperationRequest(app, app.handleBackupUnback, "/api/backup-unback/"+experimentalTestUDID, "")
		if rr.Code != http.StatusAccepted || waitNativeOperation(t, app, rr).State != "succeeded" {
			t.Fatalf("enabled unpack changed response: status=%d body=%s", rr.Code, rr.Body.String())
		}
		marker := filepath.Join(backupPath, "_unback_", ".iosbackup-unback.json")
		deadline := time.Now().Add(time.Second)
		for {
			if _, err := os.Stat(marker); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("enabled unpack did not publish its completion marker: %s", marker)
			}
			time.Sleep(5 * time.Millisecond)
		}
	})

	t.Run("delete removes local backup and resets state", func(t *testing.T) {
		app, backupPath := newExperimentalOperationsTestApp(t, true)
		rr := experimentalOperationRequest(
			app,
			app.handleDeleteBackup,
			"/api/delete-backup/"+experimentalTestUDID,
			`{"confirm_name":"实验设备"}`,
		)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"code":"api.backup_deleted"`) {
			t.Fatalf("enabled delete changed response: status=%d body=%s", rr.Code, rr.Body.String())
		}
		if _, err := os.Stat(backupPath); !os.IsNotExist(err) {
			t.Fatalf("enabled delete did not remove backup path: %v", err)
		}
		if got := app.configs[experimentalTestUDID].LastBackup; !got.IsZero() {
			t.Fatalf("enabled delete did not reset LastBackup: %s", got)
		}
	})
}

func TestNativeWebUIReceivesExperimentalAdmissionFromSession(t *testing.T) {
	app, cookie := webUITestApplication(t)
	for _, enabled := range []bool{false, true} {
		app.enableExperimentalOperations = enabled
		w := webUITestRequest(t, app, app.handleWebUISession, "GET", "/api/webui-session", "", cookie)
		var session struct {
			Experimental bool `json:"experimental_operations"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusOK || session.Experimental != enabled {
			t.Fatalf("前端操作开关与后端不一致：%d %s", w.Code, w.Body.String())
		}
	}
	platform := removalUIRead(t, "webui/js/native-platform.js")
	removalUIContains(t, platform,
		"hideUnsupported($('#settings-encryption'),session?.experimental_operations === true)",
		"(control.closest?.('.tk-settingrow') || control).hidden = !supported",
		"if (!supported) { control.disabled = true; control.title = unsupported; }",
	)
}
