package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"iphonebackup/internal/i18n"
)

type languagePreference struct {
	Language string `json:"language"`
}

func validPreferenceLanguage(language string) bool {
	return language == "en" || language == "zh-CN"
}

func (app *application) languagePreferencePath() string {
	return filepath.Join(app.paths.ConfigsRoot, "preferences.json")
}

// Called only by the constructor, before publication or any background work.
// Missing/invalid preferences fall back to the runtime default, then Chinese.
// Merely starting or visiting the application never writes this file.
func (app *application) initializeLanguagePreference() {
	app.language = i18n.NormalizeLocale(app.runtimeConfig.DefaultLocale)
	if app.language == "" {
		app.language = "zh-CN"
	}
	data, err := os.ReadFile(app.languagePreferencePath())
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var preference languagePreference
	if err == nil {
		err = decodeStrictJSON(data, &preference)
		if err == nil && !validPreferenceLanguage(preference.Language) {
			err = errors.New("unsupported preference language")
		}
	}
	if err != nil {
		log.Printf("event=preferences.load_failed error=%v", err)
		return
	}
	app.language = preference.Language
}

// Also supports zero-value application instances used by isolated handlers.
func (app *application) languageLocked() string {
	if app.language != "" {
		return app.language
	}
	if language := i18n.NormalizeLocale(app.runtimeConfig.DefaultLocale); language != "" {
		return language
	}
	return "zh-CN"
}

func (app *application) languageSnapshot() string {
	app.preferencesMu.RLock()
	defer app.preferencesMu.RUnlock()
	return app.languageLocked()
}

// Do not rebuild a manager or read notification configuration/secrets here.
func (app *application) saveLanguagePreference(language string) error {
	if !validPreferenceLanguage(language) {
		return i18n.NewError(i18n.ConfigFieldInvalid, map[string]any{"field": "language"})
	}
	app.preferencesMu.Lock()
	defer app.preferencesMu.Unlock()
	if err := writeLanguagePreference(app.languagePreferencePath(), language); err != nil {
		return err
	}
	if manager := app.notificationManagerSnapshot(); manager != nil {
		_ = manager.SetLanguage(language) // Validated before persistence; cannot fail.
	}
	app.language = language
	return nil
}

// Rename is the commit point: every returned failure precedes replacement.
// Directory fsync failures after commit are durability warnings, not failed saves
// (including platforms that do not support directory fsync).
func writeLanguagePreference(path, language string) error {
	return writePreferenceFile(path, languagePreference{Language: language})
}

// writePreferenceFile replaces a small preference file atomically: temp file in
// the same directory, fsync, rename, then a best-effort directory fsync.
func writePreferenceFile(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".preferences-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	directory, err := os.Open(dir)
	if err == nil {
		err = directory.Sync()
		_ = directory.Close()
	}
	if err != nil {
		log.Printf("event=preferences.durability_warning error=%v", err)
	}
	return nil
}

func setLanguageCookie(w http.ResponseWriter, language string) {
	http.SetCookie(w, &http.Cookie{Name: "iphonebackup_lang", Value: language, Path: "/", MaxAge: 31536000, SameSite: http.SameSiteLaxMode})
}

// This is outside locale/auth/CSRF middleware so pages and all API errors share
// the instance preference. Cookie synchronization changes only the browser, not
// persisted application state; old cookies can never override the context.
func (app *application) languageMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		language := app.languageSnapshot()
		if r.Method == http.MethodGet {
			cookie, err := r.Cookie("iphonebackup_lang")
			if err != nil || cookie.Value != language {
				setLanguageCookie(w, language)
			}
		}
		next.ServeHTTP(w, r.WithContext(i18n.WithLocale(r.Context(), language)))
	})
}

// Registered only inside the existing auth + CSRF + request-size chain.
func (app *application) handleLanguagePreference(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var language string
	switch r.Method {
	case http.MethodGet:
		language = app.languageSnapshot()
	case http.MethodPost:
		var preference languagePreference
		if err := decodeRequestJSON(r, &preference); err != nil {
			writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
			return
		}
		if !validPreferenceLanguage(preference.Language) {
			writeJSON(w, http.StatusBadRequest, apiMessage(w, i18n.ConfigFieldInvalid, map[string]any{"field": "language"}, true))
			return
		}
		if err := app.saveLanguagePreference(preference.Language); err != nil {
			writeOperationError(w, http.StatusInternalServerError, err, i18n.ConfigSaveFailed)
			return
		}
		language = preference.Language
		setLanguageCookie(w, language)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	w.Header().Set("Content-Language", language)
	writeJSON(w, http.StatusOK, map[string]string{"language": language, "locale": language})
}

// Serialize the entire preview/save/publish transaction with language commits.
// No network delivery or retired-manager Close may run under preferencesMu.
func (app *application) saveNotificationConfiguration(config *notificationConfig) (*notificationManager, int, error) {
	app.preferencesMu.Lock()
	defer app.preferencesMu.Unlock()
	config.Language = app.languageLocked() // Ignore legacy request language, including invalid values.
	preview, err := app.notificationConfigStore.Preview(config)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	manager, err := newNotificationManagerFromConfig(preview, app.runtimeConfig.WebhookAllowCIDRs, app.nowTime)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	if err := app.notificationConfigStore.Save(config, app.runtimeConfig.WebhookAllowCIDRs); err != nil {
		manager.Close() // Unpublished: no deliveries can be running.
		return nil, http.StatusInternalServerError, fmt.Errorf("save notification configuration: %w", err)
	}
	return app.replaceNotificationManagerLocked(manager), http.StatusOK, nil
}
