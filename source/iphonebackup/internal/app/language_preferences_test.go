package app

import (
	"bytes"
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"iphonebackup/internal/i18n"
)

// Production wrappers and handlers, deliberately no WebUI directory dependency.
func languageRoutesForTest(app *application) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/preferences/language", app.handleLanguagePreference)
	mux.HandleFunc("/api/notifications/config", app.handleNotificationConfig)
	mux.HandleFunc("/api/notifications/test", app.handleNotificationTest)
	mux.HandleFunc("/api/webui-session", app.handleWebUISession)
	return app.wrapRoutes(mux)
}

func languageRequest(app *application, handler http.Handler, method, path, body, cookie string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.SetBasicAuth("iPhoneBackup", "correct-password")
	r.Header.Set(csrfHeader, app.csrfManager.Token())
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept-Language", cookie)
	if cookie != "" {
		r.AddCookie(&http.Cookie{Name: "iphonebackup_lang", Value: cookie})
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, r)
	return rr
}

func assertPreferenceResponse(t *testing.T, rr *httptest.ResponseRecorder, want string) {
	t.Helper()
	var payload map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v: %s", err, rr.Body.String())
	}
	if rr.Code != http.StatusOK || len(payload) != 2 || payload["language"] != want || payload["locale"] != want || rr.Header().Get("Content-Language") != want {
		t.Fatalf("preference response: %d %v %s", rr.Code, rr.Header(), rr.Body.String())
	}
}

func assertManagerLanguage(t *testing.T, manager *notificationManager, language string) {
	t.Helper()
	recorder := &notificationLanguageRecorder{messages: make(chan notificationMessage, 1)}
	if err := manager.AddNotifier(recorder); err != nil {
		t.Fatal(err)
	}
	manager.Enable()
	manager.SetRules(map[string][]string{string(notificationBackupStart): {recorder.GetName()}})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result := manager.SendAndWait(ctx, &notificationMessage{Type: notificationBackupStart, EventCode: string(notificationBackupStart)})
	if result.Succeeded != 1 {
		t.Fatalf("recorder delivery: %+v", result)
	}
	if message := <-recorder.messages; message.Locale != language {
		t.Fatalf("manager language=%q, want %q", message.Locale, language)
	}
}

func TestLanguagePreferencePersistenceRestartAndLegacyNotification(t *testing.T) {
	app := newLoginTestApp(t)
	global := i18n.DefaultLocale()
	app.replaceNotificationManager(newNotificationManager())
	t.Cleanup(func() { app.notificationManagerSnapshot().Close() })
	handler := languageRoutesForTest(app)
	assertPreferenceResponse(t, languageRequest(app, handler, "GET", "/api/preferences/language", "", "en"), "zh-CN")
	if _, err := os.Stat(app.languagePreferencePath()); !os.IsNotExist(err) {
		t.Fatalf("GET wrote preferences: %v", err)
	}
	manager := app.notificationManagerSnapshot()
	assertPreferenceResponse(t, languageRequest(app, handler, "POST", "/api/preferences/language", `{"language":"en"}`, "zh-CN"), "en")
	if manager != app.notificationManagerSnapshot() || i18n.DefaultLocale() != global {
		t.Fatal("language save rebuilt manager or changed process-global locale")
	}
	assertManagerLanguage(t, manager, "en")
	data, err := os.ReadFile(app.languagePreferencePath())
	if err != nil || string(data) != `{"language":"en"}` {
		t.Fatalf("persisted preference=%s: %v", data, err)
	}
	// Simulate an installation with an obsolete independent notification language.
	if err := os.WriteFile(app.paths.NotificationConfigFile, []byte(`{"language":"fr","enabled":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	restarted := newApplicationWithRuntime(context.Background(), app.runtimeConfig)
	loaded, err := initNotificationManagerFromStore(restarted.notificationConfigStore, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer loaded.Close()
	restarted.replaceNotificationManager(loaded) // Same startup publication path as run.
	if restarted.languageSnapshot() != "en" {
		t.Fatal("restart lost preference")
	}
	assertManagerLanguage(t, loaded, "en")
	other := newLoginTestApp(t)
	if other.languageSnapshot() != "zh-CN" {
		t.Fatal("one application's language leaked into another")
	}
}

func TestLanguagePreferenceStartupFallback(t *testing.T) {
	for _, tc := range []struct{ name, runtime, data, want string }{
		{"default", "", "", "zh-CN"},
		{"runtime", "en", "", "en"},
		{"invalid runtime", "fr", "", "zh-CN"},
		{"invalid file", "en", `{"language":"fr"}`, "en"},
		{"broken file", "", `{`, "zh-CN"},
		{"preference wins", "en", `{"language":"zh-CN"}`, "zh-CN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := defaultRuntimeConfig()
			cfg.ConfigsRoot, cfg.BackupsRoot, cfg.DefaultLocale = t.TempDir(), t.TempDir(), tc.runtime
			path := filepath.Join(cfg.ConfigsRoot, "preferences.json")
			if tc.data != "" {
				if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			app := newApplicationWithRuntime(context.Background(), cfg)
			if app.languageSnapshot() != tc.want {
				t.Fatalf("language=%q want %q", app.languageSnapshot(), tc.want)
			}
			data, _ := os.ReadFile(path)
			if string(data) != tc.data {
				t.Fatal("startup rewrote preferences")
			}
		})
	}
}

func TestLanguagePreferenceOverridesCookiesForPagesAndAPIs(t *testing.T) {
	app := newLoginTestApp(t)
	app.loginTemplate = template.Must(template.New("login").Parse(`<html lang="{{.Locale}}">{{.Error}}</html>`))
	handler := languageRoutesForTest(app)
	assertPreferenceResponse(t, languageRequest(app, handler, "POST", "/api/preferences/language", `{"language":"en"}`, "zh-CN"), "en")
	r := httptest.NewRequest("GET", "/login", nil)
	r.AddCookie(&http.Cookie{Name: "iphonebackup_lang", Value: "zh-CN"})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, r)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `lang="en"`) || rr.Header().Get("Content-Language") != "en" {
		t.Fatalf("login ignored preference: %d %s", rr.Code, rr.Body.String())
	}
	cookies := rr.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "iphonebackup_lang" || cookies[0].Value != "en" {
		t.Fatalf("legacy cookie not synchronized: %v", cookies)
	}
	rr = languageRequest(app, handler, "GET", "/api/webui-session", "", "zh-CN")
	var session map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &session); err != nil || session["locale"] != "en" {
		t.Fatalf("session locale: %v %s", err, rr.Body.String())
	}
	rr = languageRequest(app, handler, "POST", "/api/preferences/language", `{"language":"fr"}`, "zh-CN")
	if rr.Code != 400 || !strings.Contains(rr.Body.String(), i18n.Text("en", i18n.ConfigFieldInvalid, map[string]any{"field": "language"})) {
		t.Fatalf("API error ignored preference: %s", rr.Body.String())
	}
}

func TestLanguagePreferenceValidationAuthAndCSRF(t *testing.T) {
	app := newLoginTestApp(t)
	handler := languageRoutesForTest(app)
	for _, body := range []string{`{}`, `null`, `{"language":null}`, `{"language":""}`, `{"language":"zh"}`, `{"language":"EN"}`, `{"language":" en "}`, `{"language":"fr"}`, `{"language":1}`, `{"language":"en","secret":"x"}`, `{"language":"en"}{}`, `{`} {
		rr := languageRequest(app, handler, "POST", "/api/preferences/language", body, "en")
		if rr.Code != 400 {
			t.Errorf("invalid %s: %d", body, rr.Code)
		}
	}
	for _, tc := range []struct {
		method, auth, csrf, origin string
		status                     int
	}{
		{"GET", "", "", "", 401},
		{"POST", "", app.csrfManager.Token(), "", 401},
		{"POST", "yes", "", "", 403},
		{"POST", "yes", "wrong", "", 403},
		{"POST", "yes", app.csrfManager.Token(), "https://other.invalid", 403},
		{"PUT", "yes", app.csrfManager.Token(), "", 405},
	} {
		r := httptest.NewRequest(tc.method, "/api/preferences/language", strings.NewReader(`{"language":"en"}`))
		if tc.auth != "" {
			r.SetBasicAuth("iPhoneBackup", "correct-password")
		}
		r.Header.Set(csrfHeader, tc.csrf)
		r.Header.Set("Origin", tc.origin)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, r)
		if rr.Code != tc.status {
			t.Errorf("%+v: status %d", tc, rr.Code)
		}
	}
	if app.languageSnapshot() != "zh-CN" {
		t.Fatal("rejected request changed language")
	}
	if _, err := os.Stat(app.languagePreferencePath()); !os.IsNotExist(err) {
		t.Fatalf("rejected request persisted: %v", err)
	}
	app.startupState = "initializing"
	assertPreferenceResponse(t, languageRequest(app, handler, "POST", "/api/preferences/language", `{"language":"en"}`, ""), "en")
}

func TestLanguagePreferenceNotificationSaveCannotChangeLanguage(t *testing.T) {
	app := newLoginTestApp(t)
	handler := languageRoutesForTest(app)
	assertPreferenceResponse(t, languageRequest(app, handler, "POST", "/api/preferences/language", `{"language":"en"}`, ""), "en")
	t.Cleanup(func() { app.notificationManagerSnapshot().Close() })
	for _, body := range []string{`{"enabled":true}`, `{"enabled":true,"language":"zh-CN"}`, `{"enabled":true,"language":"invalid"}`} {
		rr := languageRequest(app, handler, "POST", "/api/notifications/config", body, "zh-CN")
		if rr.Code != 200 || app.languageSnapshot() != "en" {
			t.Fatalf("notification save: %d %s", rr.Code, rr.Body.String())
		}
		assertManagerLanguage(t, app.notificationManagerSnapshot(), "en")
		rr = languageRequest(app, handler, "GET", "/api/notifications/config", "", "zh-CN")
		var config notificationConfig
		if err := json.Unmarshal(rr.Body.Bytes(), &config); err != nil || config.Language != "en" {
			t.Fatalf("derived language: %v %s", err, rr.Body.String())
		}
		data, err := os.ReadFile(app.paths.NotificationConfigFile)
		if err != nil || bytes.Contains(data, []byte(`"language"`)) {
			t.Fatalf("independent language persisted: %v %s", err, data)
		}
	}
}

func TestLanguagePreferenceWriteFailurePreservesNotificationState(t *testing.T) {
	app := newLoginTestApp(t)
	store, _, path := newNotificationSecurityStore(t)
	config := secretNotificationConfig()
	config.NotificationTemplates = map[string]string{string(notificationSystemError): "原文 ${content}"}
	if err := store.Save(config); err != nil {
		t.Fatal(err)
	}
	app.notificationConfigStore = store
	app.replaceNotificationManager(newNotificationManager())
	manager := app.notificationManagerSnapshot()
	defer manager.Close()
	handler := languageRoutesForTest(app)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	secretPath := filepath.Join(filepath.Dir(path), "secrets.enc")
	secrets, err := os.ReadFile(secretPath)
	if err != nil {
		t.Fatal(err)
	}
	// No permission changes: a non-empty destination directory forces rename failure.
	if err := os.Mkdir(app.languagePreferencePath(), 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(app.languagePreferencePath(), "sentinel")
	if err := os.WriteFile(sentinel, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	rr := languageRequest(app, handler, "POST", "/api/preferences/language", `{"language":"en"}`, "en")
	if rr.Code != 500 || app.languageSnapshot() != "zh-CN" || app.notificationManagerSnapshot() != manager {
		t.Fatalf("failed save changed state: %d %s", rr.Code, rr.Body.String())
	}
	assertManagerLanguage(t, manager, "zh-CN")
	for file, want := range map[string][]byte{path: before, secretPath: secrets, sentinel: []byte("unchanged")} {
		got, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("failed save modified %s: %v", file, err)
		}
	}
	matches, _ := filepath.Glob(filepath.Join(app.paths.ConfigsRoot, ".preferences-*"))
	if len(matches) != 0 {
		t.Fatalf("temporary files leaked: %v", matches)
	}
	// Successful language saves also must not need access to the notification store.
	app.notificationConfigStore = nil
	if err := os.Remove(sentinel); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(app.languagePreferencePath()); err != nil {
		t.Fatal(err)
	}
	assertPreferenceResponse(t, languageRequest(app, handler, "POST", "/api/preferences/language", `{"language":"en"}`, ""), "en")
	for file, want := range map[string][]byte{path: before, secretPath: secrets} {
		got, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("language save modified %s: %v", file, err)
		}
	}
}

func TestLanguagePreferenceUpdatesExistingBackgroundManager(t *testing.T) {
	app := newLoginTestApp(t)
	manager := newNotificationManager()
	app.replaceNotificationManager(manager)
	defer manager.Close()
	recorder := &notificationLanguageRecorder{messages: make(chan notificationMessage, 1)}
	if err := manager.AddNotifier(recorder); err != nil {
		t.Fatal(err)
	}
	rules := map[string][]string{string(notificationSystemError): {recorder.GetName()}}
	manager.SetRules(rules)
	const custom = "自定义原文 ${diagnostics} | ${content}"
	if err := manager.SetTemplates(map[string]string{string(notificationSystemError): custom}); err != nil {
		t.Fatal(err)
	}
	// Any attempt to reload config or credentials here would fail the test.
	app.notificationConfigStore = nil
	handler := languageRoutesForTest(app)
	for _, language := range []string{"en", "zh-CN", "en"} {
		assertPreferenceResponse(t, languageRequest(app, handler, "POST", "/api/preferences/language", `{"language":"`+language+`"}`, ""), language)
		if app.notificationManagerSnapshot() != manager || len(manager.GetNotifiers()) != 1 || manager.Templates()[string(notificationSystemError)] != custom || len(manager.Rules()[string(notificationSystemError)]) != 1 {
			t.Fatal("language save rebuilt or changed channels/rules/templates")
		}
		app.notifySystemEvent("pairing_required", map[string]string{"device_name": "fixture", "device_udid": "FIXTURE", "diagnostics": "原始 ${reason}"})
		select {
		case message := <-recorder.messages:
			if message.Locale != language || !strings.HasPrefix(message.Content, "自定义原文 原始 ${reason} | ") {
				t.Fatalf("existing background manager ignored language/custom text: %+v", message)
			}
		case <-time.After(time.Second):
			t.Fatal("background recorder did not receive a message")
		}
	}
}

func TestLanguagePreferenceConcurrentNotificationSave(t *testing.T) {
	app := newLoginTestApp(t)
	handler := languageRoutesForTest(app)
	t.Cleanup(func() { app.notificationManagerSnapshot().Close() })
	for iteration := 0; iteration < 30; iteration++ {
		want := "en"
		if iteration%2 != 0 {
			want = "zh-CN"
		}
		start := make(chan struct{})
		responses := make(chan *httptest.ResponseRecorder, 3)
		var workers sync.WaitGroup
		for _, body := range []string{`{"enabled":true}`, `{"enabled":true,"language":"invalid"}`} {
			workers.Add(1)
			go func(body string) {
				defer workers.Done()
				<-start
				responses <- languageRequest(app, handler, "POST", "/api/notifications/config", body, "")
			}(body)
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			responses <- languageRequest(app, handler, "POST", "/api/preferences/language", `{"language":"`+want+`"}`, "")
		}()
		close(start)
		workers.Wait()
		close(responses)
		for rr := range responses {
			if rr.Code != 200 {
				t.Fatalf("concurrent save: %d %s", rr.Code, rr.Body.String())
			}
		}
		if app.languageSnapshot() != want {
			t.Fatal("concurrent save rolled back preference")
		}
		assertManagerLanguage(t, app.notificationManagerSnapshot(), want)
		restarted := newApplicationWithRuntime(context.Background(), app.runtimeConfig)
		if restarted.languageSnapshot() != want {
			t.Fatal("concurrent persistence rolled back preference")
		}
	}
}
