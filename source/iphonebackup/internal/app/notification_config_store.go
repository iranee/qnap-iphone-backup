package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"os"

	"iphonebackup/internal/persistence"
	"strings"
	"sync"
	"unicode/utf8"

	"iphonebackup/internal/i18n"
	notificationpkg "iphonebackup/internal/notification"
)

const notificationConfigSchemaVersion = 1

type notificationConfigEnvelope struct {
	SchemaVersion int                `json:"schema_version"`
	Config        notificationConfig `json:"config"`
}

type notificationConfigStore struct {
	mu        sync.Mutex
	path      string
	secrets   secretStore
	writeFile func(string, []byte, os.FileMode) error // nil uses atomic filesystem writes.
}

func newNotificationConfigStore(path string, secrets secretStore) *notificationConfigStore {
	return &notificationConfigStore{path: path, secrets: secrets}
}

func defaultNotificationRules() map[string][]string {
	return map[string][]string{
		string(notificationBackupStart): {}, string(notificationBackupSuccess): {},
		string(notificationBackupFailed): {}, string(notificationDeviceOnline): {},
		string(notificationDeviceOffline): {}, string(notificationSystemError): {},
		string(notificationpkg.BackupCheckAttention): {}, string(notificationpkg.BackupHistoryAttention): {},
	}
}

func defaultNotificationConfig() *notificationConfig {
	return &notificationConfig{
		Language:        "zh-CN",
		TelegramConfigs: []telegramConfig{}, EmailConfigs: []emailConfig{},
		WecomConfigs: []wecomConfig{}, BarkConfigs: []barkConfig{}, WebhookConfigs: []webhookConfig{},
		NotificationRules:     defaultNotificationRules(),
		NotificationTemplates: mergeNotificationTemplates(nil),
	}
}

func (s *notificationConfigStore) Load() (*notificationConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, err := s.loadAndMigrateLocked()
	if err != nil {
		return nil, err
	}
	if err := s.hydrateLocked(cfg); err != nil {
		return nil, err
	}
	return cloneNotificationConfig(cfg), nil
}

func (s *notificationConfigStore) Public() (*notificationConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg, err := s.loadAndMigrateLocked()
	if err != nil {
		return nil, err
	}
	sanitizeNotificationConfig(cfg)
	return cloneNotificationConfig(cfg), nil
}

// Preview 在不写配置文件或秘密存储的前提下，把请求与现有秘密合并成可运行配置。
// HTTP 保存路径先用它做完整 notifier 校验，避免“已落盘但实际没有通知器”的假成功。
func (s *notificationConfigStore) Preview(incoming *notificationConfig) (*notificationConfig, error) {
	if incoming == nil {
		return nil, i18n.NewError(i18n.NotificationConfigRequired, nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.readConfigLocked(false)
	if err != nil {
		return nil, err
	}
	stage := &notificationSecretStage{secretStore: s.secrets}
	previewStore := &notificationConfigStore{secrets: stage}
	if err := previewStore.migrateLegacySecretsLocked(current); err != nil {
		return nil, err
	}
	return previewStore.previewLocked(current, incoming)
}

func (s *notificationConfigStore) previewLocked(current, incoming *notificationConfig) (*notificationConfig, error) {
	current = cloneNotificationConfig(current)
	if err := s.hydrateLocked(current); err != nil {
		return nil, err
	}
	next := cloneNotificationConfig(incoming)
	if _, err := notificationpkg.NormalizeLanguage(next.Language); err != nil {
		return nil, err
	}
	normalizeNotificationConfig(next)
	if err := validateNotificationNames(next); err != nil {
		return nil, err
	}
	if err := previewTelegramSecrets(current, next); err != nil {
		return nil, err
	}
	if err := previewEmailSecrets(current, next); err != nil {
		return nil, err
	}
	if err := previewWecomSecrets(current, next); err != nil {
		return nil, err
	}
	if err := previewBarkSecrets(current, next); err != nil {
		return nil, err
	}
	if err := previewWebhookSecrets(current, next); err != nil {
		return nil, err
	}
	if next.NotificationRules == nil {
		next.NotificationRules = defaultNotificationRules()
	} else {
		next.NotificationRules = cloneNotificationRules(next.NotificationRules)
	}
	if err := validateNotificationTemplates(next.NotificationTemplates); err != nil {
		return nil, err
	}
	next.NotificationTemplates = mergeNotificationTemplates(next.NotificationTemplates)
	return next, nil
}

func previewTelegramSecrets(current, next *notificationConfig) error {
	existing := make(map[string]telegramConfig, len(current.TelegramConfigs))
	for _, cfg := range current.TelegramConfigs {
		existing[cfg.Name] = cfg
	}
	for i := range next.TelegramConfigs {
		cfg := &next.TelegramConfigs[i]
		old, found := existing[cfg.Name]
		if !found && cfg.SecretConfigured && !cfg.ReplaceSecret && !cfg.ClearSecret {
			return i18n.NewError(i18n.NotificationRenamedSecretRequired, map[string]any{"channel": "Telegram", "name": cfg.Name})
		}
		secret, err := previewSecret(cfg.BotToken, cfg.ReplaceSecret, cfg.ClearSecret, found && old.SecretConfigured, old.BotToken)
		if err != nil {
			return i18n.WithNotificationChannel(err, "Telegram", cfg.Name)
		}
		cfg.BotToken, cfg.SecretConfigured = secret, secret != ""
		if cfg.Enabled && secret == "" {
			return i18n.NewError(i18n.NotificationSecretRequired, map[string]any{"channel": "Telegram", "name": cfg.Name})
		}
	}
	return nil
}

func previewBarkSecrets(current, next *notificationConfig) error {
	existing := make(map[string]barkConfig, len(current.BarkConfigs))
	for _, cfg := range current.BarkConfigs {
		existing[cfg.Name] = cfg
	}
	for i := range next.BarkConfigs {
		cfg := &next.BarkConfigs[i]
		old, found := existing[cfg.Name]
		if !found && cfg.SecretConfigured && !cfg.ReplaceSecret && !cfg.ClearSecret {
			return i18n.NewError(i18n.NotificationRenamedBarkKeyRequired, map[string]any{"name": cfg.Name})
		}
		secret, err := previewSecret(cfg.DeviceKey, cfg.ReplaceSecret, cfg.ClearSecret, found && old.SecretConfigured, old.DeviceKey)
		if err != nil {
			return i18n.WithNotificationChannel(err, "Bark", cfg.Name)
		}
		cfg.DeviceKey, cfg.SecretConfigured = secret, secret != ""
		if cfg.Enabled && secret == "" {
			return i18n.NewError(i18n.NotificationBarkKeyRequired, map[string]any{"name": cfg.Name})
		}
	}
	return nil
}
func previewEmailSecrets(current, next *notificationConfig) error {
	existing := make(map[string]emailConfig, len(current.EmailConfigs))
	for _, cfg := range current.EmailConfigs {
		existing[cfg.Name] = cfg
	}
	for i := range next.EmailConfigs {
		cfg := &next.EmailConfigs[i]
		old, found := existing[cfg.Name]
		if !found && cfg.SecretConfigured && !cfg.ReplaceSecret && !cfg.ClearSecret {
			return i18n.NewError(i18n.NotificationRenamedSecretRequired, map[string]any{"channel": "Email", "name": cfg.Name})
		}
		secret, err := previewSecret(cfg.Password, cfg.ReplaceSecret, cfg.ClearSecret, found && old.SecretConfigured, old.Password)
		if err != nil {
			return i18n.WithNotificationChannel(err, "Email", cfg.Name)
		}
		cfg.Password, cfg.SecretConfigured = secret, secret != ""
		if cfg.Enabled && secret == "" {
			return i18n.NewError(i18n.NotificationSecretRequired, map[string]any{"channel": "Email", "name": cfg.Name})
		}
	}
	return nil
}

func previewWecomSecrets(current, next *notificationConfig) error {
	existing := make(map[string]wecomConfig, len(current.WecomConfigs))
	for _, cfg := range current.WecomConfigs {
		existing[cfg.Name] = cfg
	}
	for i := range next.WecomConfigs {
		cfg := &next.WecomConfigs[i]
		old, found := existing[cfg.Name]
		if !found && cfg.SecretConfigured && !cfg.ReplaceSecret && !cfg.ClearSecret {
			return i18n.NewError(i18n.NotificationRenamedSecretRequired, map[string]any{"channel": "WeCom", "name": cfg.Name})
		}
		secret, err := previewSecret(cfg.WebhookURL, cfg.ReplaceSecret, cfg.ClearSecret, found && old.SecretConfigured, old.WebhookURL)
		if err != nil {
			return i18n.WithNotificationChannel(err, "WeCom", cfg.Name)
		}
		cfg.WebhookURL, cfg.SecretConfigured = secret, secret != ""
		if cfg.Enabled && secret == "" {
			return i18n.NewError(i18n.NotificationSecretRequired, map[string]any{"channel": "WeCom", "name": cfg.Name})
		}
	}
	return nil
}

func previewWebhookSecrets(current, next *notificationConfig) error {
	existing := make(map[string]webhookConfig, len(current.WebhookConfigs))
	for _, cfg := range current.WebhookConfigs {
		existing[cfg.Name] = cfg
	}
	for i := range next.WebhookConfigs {
		cfg := &next.WebhookConfigs[i]
		old, found := existing[cfg.Name]
		if !found && cfg.SecretConfigured && !cfg.ReplaceSecret && !cfg.ClearSecret {
			return i18n.NewError(i18n.NotificationRenamedSecretRequired, map[string]any{"channel": "Webhook", "name": cfg.Name})
		}
		secret, err := previewSecret(cfg.URL, cfg.ReplaceSecret, cfg.ClearSecret, found && old.SecretConfigured, old.URL)
		if err != nil {
			return i18n.WithNotificationChannel(err, "Webhook", cfg.Name)
		}
		if !cfg.ReplaceSecret && !cfg.ClearSecret && found && old.SecretConfigured {
			cfg.Headers = cloneStringMap(old.Headers)
		}
		if cfg.ClearSecret {
			cfg.Headers = nil
		}
		cfg.URL, cfg.SecretConfigured = secret, secret != ""
		if cfg.Enabled && secret == "" {
			return i18n.NewError(i18n.NotificationSecretRequired, map[string]any{"channel": "Webhook", "name": cfg.Name})
		}
	}
	return nil
}

func previewSecret(incoming string, replace, clear, oldConfigured bool, oldValue string) (string, error) {
	if replace && clear {
		return "", i18n.NewError(i18n.NotificationSecretActionsConflict, nil)
	}
	if clear {
		return "", nil
	}
	if replace {
		if incoming == "" {
			return "", i18n.NewError(i18n.NotificationReplacementSecretRequired, nil)
		}
		return incoming, nil
	}
	if incoming != "" {
		return "", i18n.NewError(i18n.NotificationReplaceSecretRequired, nil)
	}
	if oldConfigured {
		return oldValue, nil
	}
	return "", nil
}

func cloneStringMap(values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	clone := make(map[string]string, len(values))
	for key, value := range values {
		clone[key] = value
	}
	return clone
}

// Save validates without writes, then commits staged secrets and configuration.
// Rollback covers reported write failures, not process/power loss across files.
func (s *notificationConfigStore) Save(incoming *notificationConfig, policies ...[]netip.Prefix) error {
	if incoming == nil {
		return i18n.NewError(i18n.NotificationConfigRequired, nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.readConfigLocked(false)
	if err != nil {
		return err
	}
	stage := &notificationSecretStage{secretStore: s.secrets}
	stagedStore := &notificationConfigStore{secrets: stage}
	// Legacy plaintext is staged too; validation failure must not migrate files.
	if err := stagedStore.migrateLegacySecretsLocked(current); err != nil {
		return err
	}
	preview, err := stagedStore.previewLocked(current, incoming)
	if err != nil {
		return err
	}
	var allowPrivate []netip.Prefix
	if len(policies) > 0 {
		allowPrivate = policies[0]
	}
	manager, err := newNotificationManagerFromConfig(preview, allowPrivate)
	if err != nil {
		return err
	}
	manager.Close()
	next := cloneNotificationConfig(incoming)
	if _, err := notificationpkg.NormalizeLanguage(next.Language); err != nil {
		return err
	}
	if err := validateNotificationNames(next); err != nil {
		return err
	}

	var deleteKeys []string
	if err := stagedStore.applyTelegramUpdates(current, next, &deleteKeys); err != nil {
		return err
	}
	if err := stagedStore.applyEmailUpdates(current, next, &deleteKeys); err != nil {
		return err
	}
	if err := stagedStore.applyWecomUpdates(current, next, &deleteKeys); err != nil {
		return err
	}
	if err := stagedStore.applyBarkUpdates(current, next, &deleteKeys); err != nil {
		return err
	}
	if err := stagedStore.applyWebhookUpdates(current, next, &deleteKeys); err != nil {
		return err
	}
	if next.NotificationRules == nil {
		next.NotificationRules = defaultNotificationRules()
	} else {
		next.NotificationRules = cloneNotificationRules(next.NotificationRules)
	}
	if err := validateNotificationTemplates(next.NotificationTemplates); err != nil {
		return err
	}
	next.NotificationTemplates = mergeNotificationTemplates(next.NotificationTemplates)
	sanitizeNotificationConfig(next)
	previousConfig, readErr := os.ReadFile(s.path)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return fmt.Errorf("notification configuration snapshot failed")
	}
	if err := stage.commit(func() error {
		if err := s.writeLocked(next); err != nil {
			// Atomic rename can succeed before directory fsync reports failure.
			// Restore the previous config as well, rather than leave new references.
			actual, actualErr := os.ReadFile(s.path)
			unchanged := (readErr == nil && actualErr == nil && bytes.Equal(actual, previousConfig)) ||
				(errors.Is(readErr, os.ErrNotExist) && errors.Is(actualErr, os.ErrNotExist))
			if !unchanged {
				var restoreErr error
				if readErr == nil {
					restoreErr = s.writeConfigBytes(previousConfig)
				} else {
					restoreErr = os.Remove(s.path)
				}
				if restoreErr != nil {
					log.Printf("event=notification.config_rollback_failed")
					return fmt.Errorf("notification configuration write failed; configuration rollback incomplete")
				}
			}
			return fmt.Errorf("notification configuration write failed")
		}
		return nil
	}); err != nil {
		return err
	}
	for _, key := range deleteKeys {
		if s.secrets != nil && s.secrets.Available() {
			if err := s.secrets.DeleteSecret(key); err != nil {
				// 配置已安全落盘；遗留密文不再被引用，不把成功更新回报成失败。
				log.Printf("event=notification.orphan_secret_cleanup_failed key=%s", key)
			}
		}
	}
	return nil
}

// notificationSecretStage intercepts only notification writes; shared backup
// password storage is untouched. The owning config-store mutex serializes saves.
type notificationSecretStage struct {
	secretStore
	keys   []string
	values map[string]string
}

func (s *notificationSecretStage) Available() bool {
	return s.secretStore != nil && s.secretStore.Available()
}
func (s *notificationSecretStage) SetSecret(key, value string) error {
	if !s.Available() {
		return errEncryptionUnavailable
	}
	if s.values == nil {
		s.values = make(map[string]string)
	}
	if _, exists := s.values[key]; !exists {
		s.keys = append(s.keys, key)
	}
	s.values[key] = value
	return nil
}
func (s *notificationSecretStage) GetSecret(key string) (string, error) {
	if value, exists := s.values[key]; exists {
		return value, nil
	}
	if !s.Available() {
		return "", errEncryptionUnavailable
	}
	return s.secretStore.GetSecret(key)
}
func (s *notificationSecretStage) commit(writeConfig func() error) error {
	type previous struct {
		value  string
		exists bool
	}
	old := make(map[string]previous, len(s.keys))
	// Snapshot every affected key before the first write, including orphan keys.
	for _, key := range s.keys {
		value, err := s.secretStore.GetSecret(key)
		if err != nil && !errors.Is(err, persistence.ErrSecretNotFound) {
			return fmt.Errorf("notification secret snapshot failed")
		}
		old[key] = previous{value: value, exists: err == nil}
	}
	rollback := func(written int, cause error) error {
		failed := 0
		for i := written - 1; i >= 0; i-- {
			key := s.keys[i]
			prior := old[key]
			var err error
			if prior.exists {
				err = s.secretStore.SetSecret(key, prior.value)
			} else {
				err = s.secretStore.DeleteSecret(key)
			}
			if err != nil {
				failed++
				log.Printf("event=notification.secret_rollback_failed key=%s", key)
			}
		}
		if failed > 0 {
			return fmt.Errorf("%w; notification secret rollback incomplete (%d entries); stored secrets require verification", cause, failed)
		}
		return cause
	}
	for i, key := range s.keys {
		if err := s.secretStore.SetSecret(key, s.values[key]); err != nil {
			// Restore even the failing key: stores can report an error after mutation.
			return rollback(i+1, fmt.Errorf("notification secret write failed"))
		}
	}
	if err := writeConfig(); err != nil {
		return rollback(len(s.keys), err)
	}
	return nil
}

func (s *notificationConfigStore) applyBarkUpdates(current, next *notificationConfig, deletes *[]string) error {
	existing := make(map[string]barkConfig)
	for _, cfg := range current.BarkConfigs {
		existing[cfg.Name] = cfg
	}
	seen := make(map[string]bool)
	for i := range next.BarkConfigs {
		cfg := &next.BarkConfigs[i]
		seen[cfg.Name] = true
		old, ok := existing[cfg.Name]
		if !ok && cfg.SecretConfigured && !cfg.ReplaceSecret && !cfg.ClearSecret {
			return i18n.NewError(i18n.NotificationRenamedBarkKeyRequired, map[string]any{"name": cfg.Name})
		}
		configured, err := s.applySecretUpdate(notificationSecretKey("bark", cfg.Name, "device_key"), cfg.DeviceKey, cfg.ReplaceSecret, cfg.ClearSecret, ok && old.SecretConfigured, deletes)
		if err != nil {
			return i18n.WithNotificationChannel(err, "Bark", cfg.Name)
		}
		cfg.SecretConfigured = configured
		if cfg.Enabled && !configured {
			return i18n.NewError(i18n.NotificationBarkKeyRequired, map[string]any{"name": cfg.Name})
		}
	}
	for name, cfg := range existing {
		if !seen[name] && cfg.SecretConfigured {
			*deletes = append(*deletes, notificationSecretKey("bark", name, "device_key"))
		}
	}
	return nil
}
func (s *notificationConfigStore) loadAndMigrateLocked() (*notificationConfig, error) {
	return s.readConfigLocked(true)
}

func (s *notificationConfigStore) readConfigLocked(migrate bool) (*notificationConfig, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return defaultNotificationConfig(), nil
	}
	if err != nil {
		return nil, err
	}
	var probe struct {
		SchemaVersion *int `json:"schema_version"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, fmt.Errorf("parse notification configuration: %w", err)
	}
	if probe.SchemaVersion != nil {
		if *probe.SchemaVersion != notificationConfigSchemaVersion {
			return nil, fmt.Errorf("unsupported notification configuration schema_version: %d", *probe.SchemaVersion)
		}
		var envelope notificationConfigEnvelope
		if err := decodeStrictJSON(data, &envelope); err != nil {
			return nil, err
		}
		// Accept but ignore the legacy independent language, even if unsupported.
		envelope.Config.Language = ""
		_, checkPresent := envelope.Config.NotificationRules[string(notificationpkg.BackupCheckAttention)]
		_, historyPresent := envelope.Config.NotificationRules[string(notificationpkg.BackupHistoryAttention)]
		normalizeNotificationConfig(&envelope.Config)
		if migrate && (!checkPresent || !historyPresent) {
			if err := s.writeLocked(&envelope.Config); err != nil {
				return nil, err
			}
		}
		return &envelope.Config, nil
	}

	var legacy notificationConfig
	if err := decodeStrictJSON(data, &legacy); err != nil {
		return nil, fmt.Errorf("parse legacy notification configuration: %w", err)
	}
	legacy.Language = ""
	normalizeNotificationConfig(&legacy)
	if !migrate {
		return &legacy, nil
	}
	if err := s.migrateLegacySecretsLocked(&legacy); err != nil {
		return nil, err
	}
	sanitizeNotificationConfig(&legacy)
	if err := s.writeLocked(&legacy); err != nil {
		return nil, err
	}
	return &legacy, nil
}

func (s *notificationConfigStore) migrateLegacySecretsLocked(cfg *notificationConfig) error {
	for i := range cfg.TelegramConfigs {
		if cfg.TelegramConfigs[i].BotToken != "" {
			if err := s.setSecret(notificationSecretKey("telegram", cfg.TelegramConfigs[i].Name, "token"), cfg.TelegramConfigs[i].BotToken); err != nil {
				return err
			}
			cfg.TelegramConfigs[i].SecretConfigured = true
		}
	}
	for i := range cfg.EmailConfigs {
		if cfg.EmailConfigs[i].Password != "" {
			if err := s.setSecret(notificationSecretKey("email", cfg.EmailConfigs[i].Name, "password"), cfg.EmailConfigs[i].Password); err != nil {
				return err
			}
			cfg.EmailConfigs[i].SecretConfigured = true
		}
	}
	for i := range cfg.WecomConfigs {
		if cfg.WecomConfigs[i].WebhookURL != "" {
			if err := s.setSecret(notificationSecretKey("wecom", cfg.WecomConfigs[i].Name, "url"), cfg.WecomConfigs[i].WebhookURL); err != nil {
				return err
			}
			cfg.WecomConfigs[i].SecretConfigured = true
		}
	}
	for i := range cfg.BarkConfigs {
		if cfg.BarkConfigs[i].DeviceKey != "" {
			if err := s.setSecret(notificationSecretKey("bark", cfg.BarkConfigs[i].Name, "device_key"), cfg.BarkConfigs[i].DeviceKey); err != nil {
				return err
			}
			cfg.BarkConfigs[i].SecretConfigured = true
		}
	}
	for i := range cfg.WebhookConfigs {
		if cfg.WebhookConfigs[i].URL != "" {
			if err := s.setSecret(notificationSecretKey("webhook", cfg.WebhookConfigs[i].Name, "url"), cfg.WebhookConfigs[i].URL); err != nil {
				return err
			}
			headers, _ := json.Marshal(cfg.WebhookConfigs[i].Headers)
			if err := s.setSecret(notificationSecretKey("webhook", cfg.WebhookConfigs[i].Name, "headers"), string(headers)); err != nil {
				return err
			}
			cfg.WebhookConfigs[i].SecretConfigured = true
		}
	}
	return nil
}

func (s *notificationConfigStore) hydrateLocked(cfg *notificationConfig) error {
	for i := range cfg.TelegramConfigs {
		if cfg.TelegramConfigs[i].SecretConfigured {
			value, err := s.getSecret(notificationSecretKey("telegram", cfg.TelegramConfigs[i].Name, "token"))
			if err != nil {
				return err
			}
			cfg.TelegramConfigs[i].BotToken = value
		}
	}
	for i := range cfg.EmailConfigs {
		if cfg.EmailConfigs[i].SecretConfigured {
			value, err := s.getSecret(notificationSecretKey("email", cfg.EmailConfigs[i].Name, "password"))
			if err != nil {
				return err
			}
			cfg.EmailConfigs[i].Password = value
		}
	}
	for i := range cfg.WecomConfigs {
		if cfg.WecomConfigs[i].SecretConfigured {
			value, err := s.getSecret(notificationSecretKey("wecom", cfg.WecomConfigs[i].Name, "url"))
			if err != nil {
				return err
			}
			cfg.WecomConfigs[i].WebhookURL = value
		}
	}
	for i := range cfg.BarkConfigs {
		if cfg.BarkConfigs[i].SecretConfigured {
			value, err := s.getSecret(notificationSecretKey("bark", cfg.BarkConfigs[i].Name, "device_key"))
			if err != nil {
				return err
			}
			cfg.BarkConfigs[i].DeviceKey = value
		}
	}
	for i := range cfg.WebhookConfigs {
		if cfg.WebhookConfigs[i].SecretConfigured {
			value, err := s.getSecret(notificationSecretKey("webhook", cfg.WebhookConfigs[i].Name, "url"))
			if err != nil {
				return err
			}
			cfg.WebhookConfigs[i].URL = value
			headers, err := s.getSecret(notificationSecretKey("webhook", cfg.WebhookConfigs[i].Name, "headers"))
			if err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(headers), &cfg.WebhookConfigs[i].Headers); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *notificationConfigStore) applyTelegramUpdates(current, next *notificationConfig, deletes *[]string) error {
	existing := make(map[string]telegramConfig)
	for _, cfg := range current.TelegramConfigs {
		existing[cfg.Name] = cfg
	}
	seen := make(map[string]bool)
	for i := range next.TelegramConfigs {
		cfg := &next.TelegramConfigs[i]
		seen[cfg.Name] = true
		old, ok := existing[cfg.Name]
		if !ok && cfg.SecretConfigured && !cfg.ReplaceSecret && !cfg.ClearSecret {
			return i18n.NewError(i18n.NotificationRenamedSecretRequired, map[string]any{"channel": "Telegram", "name": cfg.Name})
		}
		configured, err := s.applySecretUpdate(notificationSecretKey("telegram", cfg.Name, "token"), cfg.BotToken, cfg.ReplaceSecret, cfg.ClearSecret, ok && old.SecretConfigured, deletes)
		if err != nil {
			return i18n.WithNotificationChannel(err, "Telegram", cfg.Name)
		}
		cfg.SecretConfigured = configured
		if cfg.Enabled && !configured {
			return i18n.NewError(i18n.NotificationSecretRequired, map[string]any{"channel": "Telegram", "name": cfg.Name})
		}
	}
	for name, cfg := range existing {
		if !seen[name] && cfg.SecretConfigured {
			*deletes = append(*deletes, notificationSecretKey("telegram", name, "token"))
		}
	}
	return nil
}

func (s *notificationConfigStore) applyEmailUpdates(current, next *notificationConfig, deletes *[]string) error {
	existing := make(map[string]emailConfig)
	for _, cfg := range current.EmailConfigs {
		existing[cfg.Name] = cfg
	}
	seen := make(map[string]bool)
	for i := range next.EmailConfigs {
		cfg := &next.EmailConfigs[i]
		seen[cfg.Name] = true
		old, ok := existing[cfg.Name]
		if !ok && cfg.SecretConfigured && !cfg.ReplaceSecret && !cfg.ClearSecret {
			return i18n.NewError(i18n.NotificationRenamedSecretRequired, map[string]any{"channel": "Email", "name": cfg.Name})
		}
		configured, err := s.applySecretUpdate(notificationSecretKey("email", cfg.Name, "password"), cfg.Password, cfg.ReplaceSecret, cfg.ClearSecret, ok && old.SecretConfigured, deletes)
		if err != nil {
			return i18n.WithNotificationChannel(err, "Email", cfg.Name)
		}
		cfg.SecretConfigured = configured
		if cfg.Enabled && !configured {
			return i18n.NewError(i18n.NotificationSecretRequired, map[string]any{"channel": "Email", "name": cfg.Name})
		}
	}
	for name, cfg := range existing {
		if !seen[name] && cfg.SecretConfigured {
			*deletes = append(*deletes, notificationSecretKey("email", name, "password"))
		}
	}
	return nil
}

func (s *notificationConfigStore) applyWecomUpdates(current, next *notificationConfig, deletes *[]string) error {
	existing := make(map[string]wecomConfig)
	for _, cfg := range current.WecomConfigs {
		existing[cfg.Name] = cfg
	}
	seen := make(map[string]bool)
	for i := range next.WecomConfigs {
		cfg := &next.WecomConfigs[i]
		seen[cfg.Name] = true
		old, ok := existing[cfg.Name]
		if !ok && cfg.SecretConfigured && !cfg.ReplaceSecret && !cfg.ClearSecret {
			return i18n.NewError(i18n.NotificationRenamedSecretRequired, map[string]any{"channel": "WeCom", "name": cfg.Name})
		}
		configured, err := s.applySecretUpdate(notificationSecretKey("wecom", cfg.Name, "url"), cfg.WebhookURL, cfg.ReplaceSecret, cfg.ClearSecret, ok && old.SecretConfigured, deletes)
		if err != nil {
			return i18n.WithNotificationChannel(err, "WeCom", cfg.Name)
		}
		cfg.SecretConfigured = configured
		if cfg.Enabled && !configured {
			return i18n.NewError(i18n.NotificationSecretRequired, map[string]any{"channel": "WeCom", "name": cfg.Name})
		}
	}
	for name, cfg := range existing {
		if !seen[name] && cfg.SecretConfigured {
			*deletes = append(*deletes, notificationSecretKey("wecom", name, "url"))
		}
	}
	return nil
}

func (s *notificationConfigStore) applyWebhookUpdates(current, next *notificationConfig, deletes *[]string) error {
	existing := make(map[string]webhookConfig)
	for _, cfg := range current.WebhookConfigs {
		existing[cfg.Name] = cfg
	}
	seen := make(map[string]bool)
	for i := range next.WebhookConfigs {
		cfg := &next.WebhookConfigs[i]
		seen[cfg.Name] = true
		old, ok := existing[cfg.Name]
		if !ok && cfg.SecretConfigured && !cfg.ReplaceSecret && !cfg.ClearSecret {
			return i18n.NewError(i18n.NotificationRenamedSecretRequired, map[string]any{"channel": "Webhook", "name": cfg.Name})
		}
		configured, err := s.applySecretUpdate(notificationSecretKey("webhook", cfg.Name, "url"), cfg.URL, cfg.ReplaceSecret, cfg.ClearSecret, ok && old.SecretConfigured, deletes)
		if err != nil {
			return i18n.WithNotificationChannel(err, "Webhook", cfg.Name)
		}
		if cfg.ReplaceSecret {
			headers, _ := json.Marshal(cfg.Headers)
			if err := s.setSecret(notificationSecretKey("webhook", cfg.Name, "headers"), string(headers)); err != nil {
				return i18n.WithNotificationChannel(err, "Webhook", cfg.Name)
			}
		}
		if cfg.ClearSecret {
			*deletes = append(*deletes, notificationSecretKey("webhook", cfg.Name, "headers"))
		}
		cfg.SecretConfigured = configured
		if cfg.Enabled && !configured {
			return i18n.NewError(i18n.NotificationSecretRequired, map[string]any{"channel": "Webhook", "name": cfg.Name})
		}
	}
	for name, cfg := range existing {
		if !seen[name] && cfg.SecretConfigured {
			*deletes = append(*deletes, notificationSecretKey("webhook", name, "url"), notificationSecretKey("webhook", name, "headers"))
		}
	}
	return nil
}

func (s *notificationConfigStore) applySecretUpdate(key, value string, replace, clear, oldConfigured bool, deletes *[]string) (bool, error) {
	if replace && clear {
		return false, i18n.NewError(i18n.NotificationSecretActionsConflict, nil)
	}
	if clear {
		*deletes = append(*deletes, key)
		return false, nil
	}
	if replace {
		if value == "" {
			return false, i18n.NewError(i18n.NotificationReplacementSecretRequired, nil)
		}
		if err := s.setSecret(key, value); err != nil {
			return false, err
		}
		return true, nil
	}
	if value != "" {
		return false, i18n.NewError(i18n.NotificationReplaceSecretRequired, nil)
	}
	return oldConfigured, nil
}

func (s *notificationConfigStore) setSecret(key, value string) error {
	if s.secrets == nil || !s.secrets.Available() {
		return errEncryptionUnavailable
	}
	return s.secrets.SetSecret(key, value)
}
func (s *notificationConfigStore) getSecret(key string) (string, error) {
	if s.secrets == nil || !s.secrets.Available() {
		return "", errEncryptionUnavailable
	}
	value, err := s.secrets.GetSecret(key)
	if err != nil {
		if errors.Is(err, errEncryptionUnavailable) || errors.Is(err, persistence.ErrSecretNotFound) {
			return "", err
		}
		return "", fmt.Errorf("notification secret read failed")
	}
	return value, nil
}

func (s *notificationConfigStore) writeLocked(cfg *notificationConfig) error {
	envelope := notificationConfigEnvelope{SchemaVersion: notificationConfigSchemaVersion, Config: *cfg}
	// Language is derived from preferences.json, never independently persisted.
	envelope.Config.Language = ""
	data, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		return err
	}
	return s.writeConfigBytes(data)
}

func (s *notificationConfigStore) writeConfigBytes(data []byte) error {
	if s.writeFile != nil {
		return s.writeFile(s.path, data, 0600)
	}
	return writeFileAtomic(s.path, data, 0600)
}

func notificationSecretKey(kind, name, field string) string {
	encodedName := base64.RawURLEncoding.EncodeToString([]byte(name))
	return "notification/" + kind + "/" + encodedName + "/" + field
}

func validateNotificationNames(cfg *notificationConfig) error {
	seen := make(map[string]bool)
	check := func(kind, name string) error {
		if name == "" || utf8.RuneCountInString(name) > 64 || strings.ContainsAny(name, "/\\\r\n\x00") {
			return i18n.NewError(i18n.NotificationNameInvalid, map[string]any{"channel": kind})
		}
		key := kind + "\x00" + name
		if seen[key] {
			return i18n.NewError(i18n.NotificationNameDuplicate, map[string]any{"channel": kind, "name": name})
		}
		seen[key] = true
		return nil
	}
	for _, item := range cfg.TelegramConfigs {
		if err := check("Telegram", item.Name); err != nil {
			return err
		}
	}
	for _, item := range cfg.EmailConfigs {
		if err := check("Email", item.Name); err != nil {
			return err
		}
	}
	for _, item := range cfg.WecomConfigs {
		if err := check("WeCom", item.Name); err != nil {
			return err
		}
	}
	for _, item := range cfg.BarkConfigs {
		if err := check("Bark", item.Name); err != nil {
			return err
		}
	}
	for _, item := range cfg.WebhookConfigs {
		if err := check("Webhook", item.Name); err != nil {
			return err
		}
	}
	return nil
}

func normalizeNotificationConfig(cfg *notificationConfig) {
	if language, err := notificationpkg.NormalizeLanguage(cfg.Language); err == nil {
		cfg.Language = language
	}
	if cfg.TelegramConfigs == nil {
		cfg.TelegramConfigs = []telegramConfig{}
	}
	if cfg.EmailConfigs == nil {
		cfg.EmailConfigs = []emailConfig{}
	}
	if cfg.WecomConfigs == nil {
		cfg.WecomConfigs = []wecomConfig{}
	}
	if cfg.BarkConfigs == nil {
		cfg.BarkConfigs = []barkConfig{}
	}
	if cfg.WebhookConfigs == nil {
		cfg.WebhookConfigs = []webhookConfig{}
	}
	if cfg.NotificationRules == nil {
		cfg.NotificationRules = defaultNotificationRules()
	}
	cfg.NotificationRules = notificationpkg.MigrateBackupOutcomeRules(cfg.NotificationRules)
	if cfg.NotificationTemplates == nil {
		cfg.NotificationTemplates = mergeNotificationTemplates(nil)
	} else {
		cfg.NotificationTemplates = mergeNotificationTemplates(cfg.NotificationTemplates)
	}
}

func sanitizeNotificationConfig(cfg *notificationConfig) {
	for i := range cfg.TelegramConfigs {
		cfg.TelegramConfigs[i].BotToken = ""
		cfg.TelegramConfigs[i].ReplaceSecret = false
		cfg.TelegramConfigs[i].ClearSecret = false
	}
	for i := range cfg.EmailConfigs {
		cfg.EmailConfigs[i].Password = ""
		cfg.EmailConfigs[i].ReplaceSecret = false
		cfg.EmailConfigs[i].ClearSecret = false
	}
	for i := range cfg.WecomConfigs {
		cfg.WecomConfigs[i].WebhookURL = ""
		cfg.WecomConfigs[i].ReplaceSecret = false
		cfg.WecomConfigs[i].ClearSecret = false
	}
	for i := range cfg.BarkConfigs {
		cfg.BarkConfigs[i].DeviceKey = ""
		cfg.BarkConfigs[i].ReplaceSecret = false
		cfg.BarkConfigs[i].ClearSecret = false
	}
	for i := range cfg.WebhookConfigs {
		cfg.WebhookConfigs[i].URL = ""
		cfg.WebhookConfigs[i].Headers = nil
		cfg.WebhookConfigs[i].ReplaceSecret = false
		cfg.WebhookConfigs[i].ClearSecret = false
	}
}

func cloneNotificationConfig(cfg *notificationConfig) *notificationConfig {
	data, _ := json.Marshal(cfg)
	var clone notificationConfig
	_ = json.Unmarshal(data, &clone)
	normalizeNotificationConfig(&clone)
	return &clone
}
