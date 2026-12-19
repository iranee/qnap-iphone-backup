package app

import (
	"net/http"

	"iphonebackup/internal/buildinfo"
	"iphonebackup/internal/i18n"
)

// These read-only adapters must also be registered inside the existing
// auth + CSRF middleware chain. They never create or extend login sessions.
func (app *application) webUIReadAllowed(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return false
	}
	if app.authManager == nil || !app.authManager.authenticateRequest(r) {
		writeError(w, http.StatusUnauthorized, i18n.Unauthenticated)
		return false
	}
	return true
}

func (app *application) handleWebUISession(w http.ResponseWriter, r *http.Request) {
	if !app.webUIReadAllowed(w, r) {
		return
	}
	if app.csrfManager == nil {
		writeError(w, http.StatusServiceUnavailable, i18n.LoginUnavailable)
		return
	}
	// A display identity for the one native administrator, NOT a platform account,
	// ownership claim, role assertion or authorization input to other endpoints.
	displayName := app.authManager.displayName()
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":           true,
		"auth_enabled":            app.authManager.Enabled(),
		"account_supported":       app.authManager.accountMode(),
		"identity_provider":       "native",
		"single_administrator":    true,
		"user":                    map[string]string{"id": basicAuthUsername, "name": displayName, "displayName": displayName},
		"mode":                    "native",
		"csrf":                    app.csrfManager.Token(),
		"version":                 buildinfo.Version,
		"storage_setup":           app.storageReady != nil,
		"storage_enabled":         app.runtimeConfig.StorageConfigFile != "",
		"experimental_operations": app.enableExperimentalOperations,
		"locale":                  i18n.ResolveRequest(r),
		"network_access":          app.networkAccessScope(),
		"client_local":            isLocalRequest(r),
	})
}

// webUIConfigView is an explicit safe allowlist. Never encode backupConfig,
// runtimeConfig, credential stores or generation records into this response.
type webUIConfigView struct {
	UDID            string `json:"udid"`
	Name            string `json:"name"`
	BackupDirectory string `json:"backup_directory"`
	StartTime       string `json:"start_time"`
	EndTime         string `json:"end_time"`
	BackupInterval  int    `json:"backup_interval"`
	LastBackup      string `json:"last_backup"`
	MinBatteryLevel int    `json:"min_battery_level"`
	// 手动备份未接电源时的最低电量，与自动备份的条件互不影响。
	ManualMinBatteryLevel int    `json:"manual_min_battery_level"`
	OnlyWhenCharging      bool   `json:"only_when_charging"`
	AutoBackupEnabled     bool   `json:"auto_backup_enabled"`
	RestoreEnabled        bool   `json:"restore_enabled"`
	ConnectionMode        string `json:"connection_mode"`
	History               struct {
		Enabled bool `json:"enabled"`
		Count   int  `json:"count"`
	} `json:"history"`
	HistoryPolicyPending bool   `json:"history_policy_pending"`
	PortableConfigError  string `json:"portable_config_error,omitempty"`
}

func (app *application) handleWebUIConfig(w http.ResponseWriter, r *http.Request) {
	if !app.webUIReadAllowed(w, r) {
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/webui-config/")
	if !udidPattern.MatchString(udid) {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	app.mu.RLock()
	cfg := app.configs[udid]
	if cfg == nil || cfg.RemovedAt != nil {
		app.mu.RUnlock()
		writeError(w, http.StatusNotFound, i18n.DeviceNotFound)
		return
	}
	view := webUIConfigView{
		UDID: cfg.UDID, Name: cfg.Name, BackupDirectory: cfg.BackupDirectory,
		StartTime: cfg.StartTime, EndTime: cfg.EndTime, BackupInterval: cfg.BackupInterval,
		MinBatteryLevel: cfg.MinBatteryLevel, OnlyWhenCharging: cfg.OnlyWhenCharging,
		ManualMinBatteryLevel: app.manualMinBatteryUnsafe(udid),
		AutoBackupEnabled:     cfg.AutoBackupEnabled, HistoryPolicyPending: cfg.HistoryPolicyPending,
		RestoreEnabled: cfg.RestoreEnabled, LastBackup: app.formatTimestamp(cfg.LastBackup),
		ConnectionMode: cfg.connectionMode(),
	}
	policy, err := cfg.History.Normalize()
	app.mu.RUnlock()
	if err != nil {
		writeError(w, http.StatusConflict, i18n.ConfigInvalid)
		return
	}
	view.History.Enabled, view.History.Count = policy.Enabled, policy.Count
	view.PortableConfigError = portableConfigErrorMessage(app.configStore.portableError(udid))
	writeJSON(w, http.StatusOK, view)
}
