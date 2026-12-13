package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"iphonebackup/internal/persistence"
)

// Only synthetic values in a per-test store; no environment or user credentials.
type notificationFaultSecrets struct {
	secretStore
	values          map[string]string
	sets            int
	failAt          int
	failRollback    bool
	failDelete      bool
	failGet         bool
	mutateOnFailure bool
}

func (s *notificationFaultSecrets) Available() bool { return true }
func (s *notificationFaultSecrets) GetSecret(key string) (string, error) {
	if s.failGet {
		return "", fmt.Errorf("fake-secret read error")
	}
	v, ok := s.values[key]
	if !ok {
		return "", persistence.ErrSecretNotFound
	}
	return v, nil
}
func (s *notificationFaultSecrets) SetSecret(key, value string) error {
	s.sets++
	if s.sets == s.failAt || (s.failRollback && s.sets > s.failAt) {
		if s.mutateOnFailure {
			s.values[key] = value
		}
		return fmt.Errorf("fake-secret write error")
	}
	s.values[key] = value
	return nil
}
func (s *notificationFaultSecrets) DeleteSecret(key string) error {
	if s.failDelete {
		return fmt.Errorf("fake-secret delete error")
	}
	delete(s.values, key)
	return nil
}

func cloneFixtureSecrets(values map[string]string) map[string]string {
	out := make(map[string]string)
	for k, v := range values {
		out[k] = v
	}
	return out
}

func TestNotificationTransactionRollback(t *testing.T) {
	for _, tc := range []struct {
		name                                                                  string
		failAt                                                                int
		configFailure, afterRename, rollbackFailure, newKeys, snapshotFailure bool
	}{
		{name: "first_secret", failAt: 1}, {name: "third_secret", failAt: 3}, {name: "webhook_second_secret", failAt: 6},
		{name: "new_keys", failAt: 3, newKeys: true}, {name: "config_write", configFailure: true}, {name: "config_post_rename", configFailure: true, afterRename: true},
		{name: "rollback_reported", failAt: 3, rollbackFailure: true}, {name: "snapshot_failure", snapshotFailure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			secrets := &notificationFaultSecrets{values: make(map[string]string)}
			store := newNotificationConfigStore(filepath.Join(t.TempDir(), "notifications.json"), secrets)
			if err := store.Save(secretNotificationConfig()); err != nil {
				t.Fatal(err)
			}
			oldValues := cloneFixtureSecrets(secrets.values)
			oldFile, err := os.ReadFile(store.path)
			if err != nil {
				t.Fatal(err)
			}
			update := secretNotificationConfig()
			update.TelegramConfigs[0].BotToken = "new-fake-secret"
			update.EmailConfigs[0].Password = "new-mail-secret"
			update.WebhookConfigs[0].URL = "https://example.test/new-fake-secret"
			update.WebhookConfigs[0].Headers = map[string]string{"X-Token": "new-fake-secret"}
			if tc.newKeys {
				update.TelegramConfigs[0].Name = "new-telegram"
				update.EmailConfigs[0].Name = "new-email"
			}
			secrets.sets = 0
			secrets.failAt = tc.failAt
			secrets.failRollback = tc.rollbackFailure
			secrets.mutateOnFailure = true
			secrets.failGet = tc.snapshotFailure
			writes := 0
			if tc.configFailure {
				store.writeFile = func(path string, data []byte, mode os.FileMode) error {
					writes++
					if writes == 1 {
						if tc.afterRename {
							if err := writeFileAtomic(path, data, mode); err != nil {
								return err
							}
						}
						return fmt.Errorf("fake-secret config error")
					}
					return writeFileAtomic(path, data, mode)
				}
			}
			var logs bytes.Buffer
			oldLog := log.Writer()
			log.SetOutput(&logs)
			defer log.SetOutput(oldLog)
			err = store.Save(update)
			if err == nil {
				t.Fatal("injected failure accepted")
			}
			if strings.Contains(err.Error(), "fake-secret") || strings.Contains(logs.String(), "fake-secret") {
				t.Fatal("failure leaked secret")
			}
			if tc.rollbackFailure {
				if !strings.Contains(err.Error(), "rollback incomplete") || !strings.Contains(logs.String(), "secret_rollback_failed") {
					t.Fatal("rollback failure was not reported")
				}
			} else if !reflect.DeepEqual(secrets.values, oldValues) {
				t.Fatal("failed save changed secret values")
			}
			file, err := os.ReadFile(store.path)
			if err != nil || !bytes.Equal(file, oldFile) {
				t.Fatal("failed save changed configuration")
			}
		})
	}
}

func TestNotificationTransactionValidatesBeforeWrites(t *testing.T) {
	for _, tc := range []string{"late_secret_conflict", "template", "unknown_target", "unknown_event", "invalid_adapter", "rename_without_reentry"} {
		t.Run(tc, func(t *testing.T) {
			secrets := &notificationFaultSecrets{values: make(map[string]string)}
			store := newNotificationConfigStore(filepath.Join(t.TempDir(), "notifications.json"), secrets)
			if err := store.Save(secretNotificationConfig()); err != nil {
				t.Fatal(err)
			}
			before := cloneFixtureSecrets(secrets.values)
			secrets.sets = 0
			cfg := secretNotificationConfig()
			switch tc {
			case "late_secret_conflict":
				cfg.WebhookConfigs[0].ClearSecret = true
			case "template":
				cfg.NotificationTemplates = map[string]string{"backup_start": "${unknown}"}
			case "unknown_target":
				cfg.NotificationRules["backup_success"] = []string{"Telegram_missing"}
			case "unknown_event":
				cfg.NotificationRules["unknown"] = []string{"Telegram_telegram"}
			case "invalid_adapter":
				cfg.EmailConfigs[0].To = "not-an-address"
			case "rename_without_reentry":
				cfg, _ = store.Public()
				cfg.TelegramConfigs[0].Name = "renamed"
			}
			if err := store.Save(cfg); err == nil {
				t.Fatal("invalid update accepted")
			}
			if secrets.sets != 0 || !reflect.DeepEqual(before, secrets.values) {
				t.Fatal("validation changed secrets")
			}
		})
	}
}

func TestNotificationOrphanCleanupFailureRemainsCommitted(t *testing.T) {
	secrets := &notificationFaultSecrets{values: make(map[string]string)}
	store := newNotificationConfigStore(filepath.Join(t.TempDir(), "notifications.json"), secrets)
	if err := store.Save(secretNotificationConfig()); err != nil {
		t.Fatal(err)
	}
	cfg, _ := store.Public()
	cfg.WebhookConfigs = nil
	secrets.failDelete = true
	var logs bytes.Buffer
	oldLog := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(oldLog)
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	public, err := store.Public()
	if err != nil || len(public.WebhookConfigs) != 0 {
		t.Fatal("cleanup failure undid committed configuration")
	}
	if !strings.Contains(logs.String(), "orphan_secret_cleanup_failed") || strings.Contains(logs.String(), "fake-secret") {
		t.Fatal("cleanup log missing or leaked secret")
	}
}

func TestNotificationFailedValidationDoesNotMigrateLegacy(t *testing.T) {
	secrets := &notificationFaultSecrets{values: make(map[string]string)}
	store := newNotificationConfigStore(filepath.Join(t.TempDir(), "notifications.json"), secrets)
	legacy, _ := json.Marshal(secretNotificationConfig())
	if err := os.WriteFile(store.path, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	invalid := secretNotificationConfig()
	invalid.NotificationTemplates = map[string]string{"unknown": "invalid"}
	if _, err := store.Preview(invalid); err == nil {
		t.Fatal("invalid preview accepted")
	}
	if err := store.Save(invalid); err == nil {
		t.Fatal("invalid save accepted")
	}
	actual, err := os.ReadFile(store.path)
	if err != nil || !bytes.Equal(actual, legacy) || secrets.sets != 0 {
		t.Fatal("validation migrated legacy files")
	}
}

func TestNotificationConfigRollbackFailureReported(t *testing.T) {
	secrets := &notificationFaultSecrets{values: make(map[string]string)}
	store := newNotificationConfigStore(filepath.Join(t.TempDir(), "notifications.json"), secrets)
	if err := store.Save(secretNotificationConfig()); err != nil {
		t.Fatal(err)
	}
	before := cloneFixtureSecrets(secrets.values)
	calls := 0
	store.writeFile = func(path string, data []byte, mode os.FileMode) error {
		calls++
		if calls == 1 {
			if err := writeFileAtomic(path, data, mode); err != nil {
				return err
			}
		}
		return fmt.Errorf("synthetic storage failure")
	}
	update := secretNotificationConfig()
	update.TelegramConfigs[0].ChatID = "new-chat"
	update.TelegramConfigs[0].BotToken = "new-local-token"
	var logs bytes.Buffer
	oldLog := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(oldLog)
	err := store.Save(update)
	if err == nil || !strings.Contains(err.Error(), "configuration rollback incomplete") || !strings.Contains(logs.String(), "config_rollback_failed") {
		t.Fatal("config rollback failure was hidden")
	}
	if !reflect.DeepEqual(before, secrets.values) {
		t.Fatal("configuration rollback failure must still restore secrets")
	}
}

func notificationAPIRequest(t *testing.T, app *application, method, path string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	if payload != nil {
		if err := json.NewEncoder(&body).Encode(payload); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &body)
	req.SetBasicAuth("iPhoneBackup", "correct-password")
	req.Header.Set(csrfHeader, app.csrfManager.Token())
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	app.setupRoutes().ServeHTTP(rr, req)
	return rr
}
func notificationAPIConfig(t *testing.T, app *application) *notificationConfig {
	t.Helper()
	rr := notificationAPIRequest(t, app, http.MethodGet, "/api/notifications/config", nil)
	if rr.Code != 200 {
		t.Fatalf("GET %d", rr.Code)
	}
	var cfg notificationConfig
	if err := json.Unmarshal(rr.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	return &cfg
}
func notificationAPISave(t *testing.T, app *application, cfg *notificationConfig, status int) {
	t.Helper()
	rr := notificationAPIRequest(t, app, http.MethodPost, "/api/notifications/config", cfg)
	if rr.Code != status {
		t.Fatalf("save status %d, want %d: %s", rr.Code, status, rr.Body.String())
	}
}

func TestNotificationAPISavedChannelLifecycle(t *testing.T) {
	// Exercise the authenticated, CSRF-protected router and persisted readback.
	app := newLoginTestApp(t)
	store, secrets, _ := newNotificationSecurityStore(t)
	app.notificationConfigStore = store
	app.secretStore = secrets
	defer func() {
		if m := app.notificationManagerSnapshot(); m != nil {
			m.Close()
		}
	}()
	cfg := secretNotificationConfig()
	cfg.NotificationRules["backup_success"] = []string{"Telegram_telegram", "Email_email", "Wecom_wecom", "Bark_bark", "Webhook_webhook"}
	notificationAPISave(t, app, cfg, 200)
	t.Run("blank_preserves", func(t *testing.T) {
		cfg = notificationAPIConfig(t, app)
		notificationAPISave(t, app, cfg, 200)
		loaded, err := store.Load()
		if err != nil || loaded.TelegramConfigs[0].BotToken != "tg-super-secret" || loaded.WebhookConfigs[0].Headers["Authorization"] != "Bearer header-secret" {
			t.Fatal("blank did not preserve secrets")
		}
	})
	t.Run("disable_keeps_bindings", func(t *testing.T) {
		cfg = notificationAPIConfig(t, app)
		cfg.TelegramConfigs[0].Enabled = false
		cfg.EmailConfigs[0].Enabled = false
		cfg.WecomConfigs[0].Enabled = false
		cfg.BarkConfigs[0].Enabled = false
		cfg.WebhookConfigs[0].Enabled = false
		notificationAPISave(t, app, cfg, 200)
		cfg = notificationAPIConfig(t, app)
		if len(cfg.NotificationRules["backup_success"]) != 5 {
			t.Fatal("disabled rules lost")
		}
		rr := notificationAPIRequest(t, app, http.MethodPost, "/api/notifications/test", map[string]string{"message_type": "backup_success"})
		if rr.Code != 409 {
			t.Fatalf("disabled test status %d", rr.Code)
		}
		assertNotificationDeliveryCounts(t, rr, 0, 0, 0)
	})
	t.Run("reenable_restores", func(t *testing.T) {
		cfg.TelegramConfigs[0].Enabled = true
		cfg.EmailConfigs[0].Enabled = true
		cfg.WecomConfigs[0].Enabled = true
		cfg.BarkConfigs[0].Enabled = true
		cfg.WebhookConfigs[0].Enabled = true
		notificationAPISave(t, app, cfg, 200)
		if len(app.notificationManagerSnapshot().GetNotifiers()) != 5 || len(app.notificationManagerSnapshot().Rules()["backup_success"]) != 5 {
			t.Fatal("reenable lost bindings")
		}
	})
	t.Run("rename_requires_reentry", func(t *testing.T) {
		cfg = notificationAPIConfig(t, app)
		cfg.TelegramConfigs[0].Name = "renamed"
		cfg.NotificationRules["backup_success"][0] = "Telegram_renamed"
		notificationAPISave(t, app, cfg, 400)
		cfg.TelegramConfigs[0].BotToken = "new-local-token"
		cfg.TelegramConfigs[0].ReplaceSecret = true
		notificationAPISave(t, app, cfg, 200)
		loaded, err := store.Load()
		if err != nil || loaded.TelegramConfigs[0].BotToken != "new-local-token" {
			t.Fatal("renamed token missing")
		}
	})
	t.Run("clear", func(t *testing.T) {
		cfg = notificationAPIConfig(t, app)
		cfg.TelegramConfigs[0].ClearSecret = true
		cfg.TelegramConfigs[0].Enabled = false
		cfg.NotificationRules["backup_success"] = cfg.NotificationRules["backup_success"][1:]
		notificationAPISave(t, app, cfg, 200)
		cfg = notificationAPIConfig(t, app)
		if cfg.TelegramConfigs[0].SecretConfigured {
			t.Fatal("clear not persisted")
		}
	})
	t.Run("delete", func(t *testing.T) {
		cfg.WebhookConfigs = nil
		cfg.NotificationRules["backup_success"] = []string{"Email_email", "Wecom_wecom", "Bark_bark"}
		notificationAPISave(t, app, cfg, 200)
		cfg = notificationAPIConfig(t, app)
		if len(cfg.WebhookConfigs) != 0 {
			t.Fatal("delete not persisted")
		}
	})
	t.Run("unknown_targets_and_events", func(t *testing.T) {
		for _, rules := range []map[string][]string{{"backup_success": {"Webhook_missing"}}, {"unknown": {"Email_email"}}} {
			cfg = notificationAPIConfig(t, app)
			cfg.NotificationRules = rules
			notificationAPISave(t, app, cfg, 400)
		}
	})
}

func TestNotificationAPISavedLocalDeliveryStatuses(t *testing.T) {
	// Use a local private interface because production SSRF policy forbids loopback.
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var host netip.Addr
	for _, address := range addresses {
		prefix, err := netip.ParsePrefix(address.String())
		if err == nil && prefix.Addr().Is4() && prefix.Addr().IsPrivate() {
			host = prefix.Addr()
			break
		}
	}
	if !host.IsValid() {
		t.Skip("no local private IPv4 interface; no outbound destination used")
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(host.String(), "0"))
	if err != nil {
		t.Fatal(err)
	}
	var received atomic.Int64
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		if r.URL.Path == "/fail" {
			w.WriteHeader(503)
		} else {
			w.WriteHeader(204)
		}
	}))
	server.Listener.Close()
	server.Listener = listener
	server.Start()
	defer server.Close()
	app := newLoginTestApp(t)
	store, secrets, _ := newNotificationSecurityStore(t)
	app.notificationConfigStore = store
	app.secretStore = secrets
	app.runtimeConfig.WebhookAllowCIDRs = []netip.Prefix{netip.PrefixFrom(host, 32)}
	defer func() {
		if m := app.notificationManagerSnapshot(); m != nil {
			m.Close()
		}
	}()
	for _, tc := range []struct {
		name                                 string
		okEnabled, failEnabled               bool
		status, attempted, succeeded, failed int
	}{
		{"success", true, false, 200, 1, 1, 0}, {"partial", true, true, 207, 2, 1, 1}, {"all_failed", false, true, 502, 1, 0, 1}, {"no_targets", false, false, 409, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := defaultNotificationConfig()
			cfg.Enabled = true
			cfg.WebhookConfigs = []webhookConfig{{Name: "ok", URL: server.URL + "/ok", Enabled: tc.okEnabled, ReplaceSecret: true}, {Name: "fail", URL: server.URL + "/fail", Enabled: tc.failEnabled, ReplaceSecret: true}}
			cfg.NotificationRules["backup_success"] = []string{"Webhook_ok", "Webhook_fail"}
			notificationAPISave(t, app, cfg, 200)
			before := received.Load()
			rr := notificationAPIRequest(t, app, http.MethodPost, "/api/notifications/test", map[string]string{"message_type": "backup_success"})
			if rr.Code != tc.status {
				t.Fatalf("test status %d want %d", rr.Code, tc.status)
			}
			assertNotificationDeliveryCounts(t, rr, tc.attempted, tc.succeeded, tc.failed)
			if received.Load()-before != int64(tc.attempted) {
				t.Fatal("response returned before actual local deliveries")
			}
		})
	}
}

func TestNotificationAPISaveDrainsRetiredManager(t *testing.T) {
	app := newLoginTestApp(t)
	store, secrets, _ := newNotificationSecurityStore(t)
	app.notificationConfigStore = store
	app.secretStore = secrets
	old := newNotificationManagerWithLimits(1, 8)
	gate := make(chan struct{})
	n := &blockingNotifier{name: "old", blocked: gate}
	if err := old.AddNotifier(n); err != nil {
		t.Fatal(err)
	}
	old.SetRules(map[string][]string{"backup_success": {"old"}})
	app.replaceNotificationManager(old)
	for i := 0; i < 4; i++ {
		old.Send(&notificationMessage{Type: notificationBackupSuccess})
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- notificationAPIRequest(t, app, http.MethodPost, "/api/notifications/config", defaultNotificationConfig())
	}()
	select {
	case <-done:
		close(gate)
		t.Fatal("save returned before draining old manager")
	case <-time.After(30 * time.Millisecond):
	}
	close(gate)
	select {
	case rr := <-done:
		if rr.Code != 200 {
			t.Fatalf("save %d", rr.Code)
		}
	case <-time.After(time.Second):
		t.Fatal("save did not complete after draining")
	}
	app.notificationManagerSnapshot().Close()
}
