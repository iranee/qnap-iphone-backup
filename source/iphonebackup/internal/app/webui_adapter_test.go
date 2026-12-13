package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/buildinfo"
)

func webUITestApplication(t *testing.T) (*application, *http.Cookie) {
	t.Helper()
	auth := newBootstrapAuthManager(runtimeConfig{AuthEnabled: true})
	token, err := auth.createSession(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// 配置读取会查询配置存储里的便携配置状态，所以夹具带一个只指向临时目录的存储。
	store := newBackupConfigStore(filepath.Join(t.TempDir(), "backup_configs.json"), nil)
	return &application{authManager: auth, csrfManager: &csrfManager{token: "native-csrf-test"}, configs: make(map[string]*backupConfig), configStore: store}, &http.Cookie{Name: authSessionCookieName, Value: token}
}

func webUITestRequest(t *testing.T, app *application, handler http.HandlerFunc, method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	app.authManager.Middleware(app.csrfManager.Middleware(handler)).ServeHTTP(w, r)
	return w
}

func TestWebUIAdapterSessionReadOnly(t *testing.T) {
	app, cookie := webUITestApplication(t)
	app.runtimeConfig.StorageConfigFile = "not-exposed-config.json"
	app.enableExperimentalOperations = true
	before := len(app.authManager.sessions)
	w := webUITestRequest(t, app, app.handleWebUISession, "GET", "/api/webui-session", "", cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result["authenticated"] != true || result["auth_enabled"] != true || result["mode"] != "native" || result["version"] != buildinfo.Version || result["csrf"] != app.csrfManager.Token() || result["storage_enabled"] != true || result["storage_setup"] != false || result["experimental_operations"] != true {
		t.Fatalf("unexpected session: %#v", result)
	}
	user := result["user"].(map[string]any)
	if user["id"] != basicAuthUsername || len(user) != 3 || result["identity_provider"] != "native" || result["single_administrator"] != true {
		t.Fatalf("unexpected display identity: %#v", result)
	}
	if len(app.authManager.sessions) != before || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("metadata endpoint must not issue/extend a session or allow caching")
	}
	// Repeated reads neither mint nor rotate the existing token.
	w = webUITestRequest(t, app, app.handleWebUISession, "GET", "/api/webui-session", "", cookie)
	if w.Code != 200 || len(app.authManager.sessions) != before || w.Header().Get("Set-Cookie") != "" {
		t.Fatal("second metadata read changed the session")
	}
}

func TestWebUIAdapterAuthenticationAndMethods(t *testing.T) {
	app, cookie := webUITestApplication(t)
	for _, handler := range []http.HandlerFunc{app.handleWebUISession, app.handleWebUIConfig} {
		w := webUITestRequest(t, app, handler, "GET", "/api/webui-config/device-1", "", nil)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated metadata returned %d", w.Code)
		}
		// The handlers also fail closed when invoked without middleware.
		w = httptest.NewRecorder()
		handler(w, httptest.NewRequest("GET", "/api/webui-config/device-1", nil))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("direct handler returned %d", w.Code)
		}
		for _, method := range []string{"POST", "PUT", "DELETE", "HEAD"} {
			r := httptest.NewRequest(method, "/api/webui-config/device-1", strings.NewReader("{}"))
			r.AddCookie(cookie)
			r.Header.Set(csrfHeader, app.csrfManager.Token())
			w = httptest.NewRecorder()
			app.authManager.Middleware(app.csrfManager.Middleware(handler)).ServeHTTP(w, r)
			if w.Code != 405 || w.Header().Get("Allow") != "GET" {
				t.Fatalf("method %s returned %d", method, w.Code)
			}
		}
	}
	if got := webUITestRequest(t, app, app.handleWebUISession, "POST", "/api/webui-session", "{}", cookie).Code; got != 403 {
		t.Fatalf("metadata must not exempt mutations from CSRF: %d", got)
	}
}

func TestWebUIAdapterConfigSafeAllowlist(t *testing.T) {
	app, cookie := webUITestApplication(t)
	cfg := &backupConfig{UDID: "device-1", Name: "Phone", BackupDirectory: "/share/Backup", StartTime: "18:00", EndTime: "06:00", BackupInterval: 24, MinBatteryLevel: 20, OnlyWhenCharging: true, AutoBackupEnabled: true, History: backupstore.Policy{Enabled: true, Count: 4}, NetworkAddress: "192.0.2.99", RestoreEnabled: true, AutoBackupHoldVersion: "private-hold-version"}
	cfg.LastBackup = time.Date(2026, 12, 3, 6, 45, 0, 0, time.UTC)
	app.configs[cfg.UDID] = cfg
	before := *cfg
	w := webUITestRequest(t, app, app.handleWebUIConfig, "GET", "/api/webui-config/device-1", "", cookie)
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(result))
	for key := range result {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	want := []string{"auto_backup_enabled", "backup_directory", "backup_interval", "connection_mode", "end_time", "history", "history_policy_pending", "last_backup", "manual_min_battery_level", "min_battery_level", "name", "only_when_charging", "restore_enabled", "start_time", "udid"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("safe allowlist changed: %v", keys)
	}
	if result["manual_min_battery_level"] != float64(defaultManualMinBattery) {
		t.Fatalf("manual battery default changed: %v", result["manual_min_battery_level"])
	}
	if result["connection_mode"] != connectionModeAuto || result["restore_enabled"] != true || result["backup_directory"] != cfg.BackupDirectory || result["history"].(map[string]any)["count"] != float64(4) || result["start_time"] != "18:00" || result["auto_backup_enabled"] != true {
		t.Fatalf("configuration meaning changed: %#v", result)
	}
	if result["last_backup"] != app.formatTimestamp(cfg.LastBackup) {
		t.Fatalf("last backup time changed: %v", result["last_backup"])
	}
	if !reflect.DeepEqual(*cfg, before) || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Set-Cookie") != "" {
		t.Fatal("configuration read modified state or cache/session headers")
	}
	for _, secret := range []string{cfg.NetworkAddress, cfg.AutoBackupHoldVersion, "password", "secret", "credential"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatalf("unapproved field leaked: %s", secret)
		}
	}
}

func TestWebUIAdapterConfigDoesNotInventDefaults(t *testing.T) {
	app, cookie := webUITestApplication(t)
	for path, expected := range map[string]int{"/api/webui-config/missing": 404, "/api/webui-config/": 400, "/api/webui-config/bad/id": 400} {
		w := webUITestRequest(t, app, app.handleWebUIConfig, "GET", path, "", cookie)
		if w.Code != expected {
			t.Fatalf("%s: got %d, want %d", path, w.Code, expected)
		}
	}
	at := time.Now()
	app.configs["removed"] = &backupConfig{UDID: "removed", RemovedAt: &at}
	if w := webUITestRequest(t, app, app.handleWebUIConfig, "GET", "/api/webui-config/removed", "", cookie); w.Code != 404 {
		t.Fatalf("removed configuration returned %d", w.Code)
	}
	if len(app.configs) != 1 {
		t.Fatal("GET must not create missing configs")
	}
}

func TestWebUIAdapterSessionDoesNotWeakenMutationCSRF(t *testing.T) {
	app, cookie := webUITestApplication(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/webui-session", app.handleWebUISession)
	called := 0
	mux.HandleFunc("/api/test-mutation", func(w http.ResponseWriter, r *http.Request) { called++; w.WriteHeader(204) })
	chain := app.authManager.Middleware(app.csrfManager.Middleware(mux))
	for _, token := range []string{"", "legacy-token", app.csrfManager.Token()} {
		r := httptest.NewRequest("POST", "/api/test-mutation", strings.NewReader("{}"))
		r.AddCookie(cookie)
		r.Header.Set("X-CSRF-Token", app.csrfManager.Token())
		r.Header.Set(csrfHeader, token)
		w := httptest.NewRecorder()
		chain.ServeHTTP(w, r)
		want := 403
		if token == app.csrfManager.Token() {
			want = 204
		}
		if w.Code != want {
			t.Fatalf("CSRF status=%d want=%d", w.Code, want)
		}
	}
	if called != 1 {
		t.Fatalf("mutations=%d", called)
	}
}
