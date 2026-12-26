package app

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"iphonebackup/internal/buildinfo"
	"iphonebackup/internal/i18n"
)

// P4 长操作的有界超时：防止 idevicebackup2 在设备侧等待（如改密/关加密需在设备上输锁屏密码
// 确认）时无限挂起、长期占用备份槽锁死设备。超时即取消、释放槽。
const (
	encryptionOpTimeout = 3 * time.Minute // encryption on/off、changepw
	restoreOpTimeout    = 2 * time.Hour   // restore 是真长操作（整机恢复）
)

func (app *application) requireExperimentalOperations(w http.ResponseWriter) bool {
	if app.enableExperimentalOperations {
		return true
	}
	writeError(w, http.StatusForbidden, i18n.ExperimentalDisabled)
	return false
}

func (app *application) rejectRemovedDeviceOperation(w http.ResponseWriter, udid string) bool {
	if err := app.deviceRemovalBlock(udid); err != nil {
		writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
		return true
	}
	return false
}

func (app *application) loadWebUI() error {
	if app.webUI != nil {
		return nil
	}
	resources := os.DirFS(app.runtimeConfig.WebUIDir)
	catalog, err := loadUICatalog(resources)
	if err != nil {
		return fmt.Errorf("load WebUI at %s: %w", app.runtimeConfig.WebUIDir, err)
	}
	app.uiCatalog = catalog
	app.uiCatalogScript, err = makeUICatalogScript(catalog)
	if err != nil {
		return err
	}
	for name, target := range map[string]**template.Template{
		"next.html":          &app.nextTemplate,
		"login.html":         &app.loginTemplate,
		"onboarding.html":    &app.onboardingTemplate,
		"notifications.html": &app.notificationsTemplate,
	} {
		markup, err := fs.ReadFile(resources, name)
		if err != nil {
			return fmt.Errorf("read WebUI template %s: %w", name, err)
		}
		parsed, err := template.New(name).Funcs(template.FuncMap{"contains": strings.Contains, "t": app.uiText}).Parse(string(markup))
		if err != nil {
			return fmt.Errorf("parse WebUI template %s: %w", name, err)
		}
		*target = parsed
	}
	app.webUI = resources
	return nil
}

// 设置路由
func (app *application) setupRoutes() http.Handler {
	if err := app.loadWebUI(); err != nil {
		log.Printf("event=ui.load_failed error=%v", err)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeError(w, http.StatusServiceUnavailable, i18n.PageRenderFailed)
		})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/preferences/language", app.handleLanguagePreference)
	mux.HandleFunc("/api/preferences/network-access", app.handleNetworkAccessPreference)
	mux.HandleFunc("/api/webui-session", app.handleWebUISession)
	mux.HandleFunc("/api/webui-config/", app.handleRegisteredDeviceConfig)
	if app.storageReady != nil {
		mux.HandleFunc("/", app.handleStoragePage)
		mux.HandleFunc("/api/directories", app.handleDirectories)
		mux.HandleFunc("/api/storage", app.handleStorage)
		mux.HandleFunc("/logout", app.handleLogout)
		return app.wrapRoutes(mux)
	}
	mux.HandleFunc("/api/storage", app.handleStorage)
	// 主页
	mux.HandleFunc("/", app.handleNext)
	mux.HandleFunc("/onboarding", app.handleOnboarding)
	mux.HandleFunc("/logout", app.handleLogout)
	mux.HandleFunc("/api/account", app.handleAccount)

	// 通知设置页面
	mux.HandleFunc("/notifications", app.handleNotifications)

	// API路由
	mux.HandleFunc("/api/version", app.handleVersion)
	mux.HandleFunc("/api/app-update", app.handleAppUpdate)
	mux.HandleFunc("/api/app-update/check", app.handleAppUpdateCheck)
	mux.HandleFunc("/api/app-update/apply", app.handleAppUpdateApply)
	mux.HandleFunc("/api/status", app.handleStatus)
	mux.HandleFunc("/api/diagnostics/device-calls", app.handleDeviceCallDiagnostics)
	mux.HandleFunc("/api/events", app.handleEvents) // SSE 实时状态推送
	mux.HandleFunc("/api/refresh", app.handleRefresh)
	mux.HandleFunc("/api/restart-usbmuxd", app.handleRestartUSBMuxD)
	mux.HandleFunc("/api/usb-discovery", app.handleUSBDiscovery)
	mux.HandleFunc("/api/backup/", app.handleBackup)
	mux.HandleFunc("/api/backup-jobs/", app.handleBackupJobs)
	mux.HandleFunc("/api/backup-history/", app.handleBackupHistory)
	mux.HandleFunc("/api/backup-point/", app.handleBackupPoint)
	mux.HandleFunc("/api/backup-current/", app.handleCurrentBackupFiles)
	mux.HandleFunc("/api/backup-export/", app.handleBackupExport)
	mux.HandleFunc("/api/backup-check/", app.handleBackupCheck)
	mux.HandleFunc("/api/backup-job/", app.handleBackupJob)
	mux.HandleFunc("/api/backup-stop/", app.handleBackupStop)
	mux.HandleFunc("/api/backup-resume/", app.handleBackupResume)
	mux.HandleFunc("/api/backup-hold-retry/", app.handleBackupHoldRetry)
	mux.HandleFunc("/api/save-config/", app.handleSaveConfig)
	mux.HandleFunc("/api/test-ip/", app.handleTestDeviceIP)
	mux.HandleFunc("/api/check-dir", app.handleCheckBackupDir)
	mux.HandleFunc("/api/storage-benchmark/", app.handleStorageBenchmark)
	mux.HandleFunc("/api/directories", app.handleDirectories)
	mux.HandleFunc("/api/delete-backup/", app.handleDeleteBackup)
	mux.HandleFunc("/api/encryption-status/", app.handleEncryptionStatus)
	mux.HandleFunc("/api/pair/", app.handlePairDevice)
	mux.HandleFunc("/api/wifi-setup/", app.handleWiFiSetup)
	mux.HandleFunc("/api/devices/{udid}/live-files/{operation}", app.handleLiveMedia)
	mux.HandleFunc("/api/removed-devices", app.handleRemovedDevices)
	mux.HandleFunc("/api/remove-device/", app.handleRemoveDevice)
	mux.HandleFunc("/api/restore-device/", app.handleRestoreDevice)
	mux.HandleFunc("/api/forget-device/", app.handleForgetDevice)

	// 备份查看类（P3，只读 + unback 长操作）
	mux.HandleFunc("/api/backup-index/", app.handleBackupIndex)
	mux.HandleFunc("/api/backup-info/", app.handleBackupInfo)
	mux.HandleFunc("/api/backup-list/", app.handleBackupList)
	mux.HandleFunc("/api/backup-unback/", app.handleBackupUnback)

	// 加密管理 + 恢复（P4，状态变更/破坏性，要求 CSRF 头）
	mux.HandleFunc("/api/encryption/", app.handleEncryption)
	mux.HandleFunc("/api/backup-changepw/", app.handleChangePassword)
	mux.HandleFunc("/api/restore/", app.handleRestore)
	mux.HandleFunc("/api/restore-preview", app.handleRestorePreview)
	mux.HandleFunc("/api/restore-start", app.handleRestoreStart)
	mux.HandleFunc("/api/restore-tasks", app.handleRestoreTasks)
	mux.HandleFunc("/api/restore-task/", app.handleRestoreTask)
	mux.HandleFunc("/api/native-operation/", app.handleNativeOperation)
	mux.HandleFunc("/api/backup-transfer/", app.handleBackupTransfer)
	mux.HandleFunc("/api/backup-transfer-cancel/", app.handleBackupTransferCancel)
	mux.HandleFunc("/api/backup-import/inspect", app.handleBackupImportInspect)
	mux.HandleFunc("/api/backup-import/apply", app.handleBackupImportApply)

	// 通知相关API
	mux.HandleFunc("/api/notifications/config", app.handleNotificationConfig)
	mux.HandleFunc("/api/notifications/test", app.handleNotificationTest)
	mux.HandleFunc("/api/notifications/status", app.handleNotificationStatus)

	return app.wrapRoutes(mux)
}

func (app *application) startupReadyUnsafe() bool {
	return app.startupState == "" || app.startupState == "ready"
}

func (app *application) startupMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app.mu.RLock()
		ready, state := app.startupReadyUnsafe(), app.startupState
		app.mu.RUnlock()
		allowed := ready || r.URL.Path == "/logout" || r.URL.Path == "/api/preferences/language" || r.URL.Path == "/api/preferences/network-access"
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			switch r.URL.Path {
			case "/", "/onboarding", "/notifications", "/api/status", "/api/version", "/api/events", "/api/webui-session":
				allowed = true
			}
			if strings.HasPrefix(r.URL.Path, "/api/webui-config/") {
				allowed = true
			}
			if state == "degraded" {
				switch r.URL.Path {
				case "/api/storage", "/api/removed-devices", "/api/diagnostics/device-calls":
					allowed = true
				}
				if strings.HasPrefix(r.URL.Path, "/api/backup-jobs/") || strings.HasPrefix(r.URL.Path, "/api/backup-job/") {
					allowed = true
				}
				// 迁移在切换阶段出错会进入 degraded；它的结果只能从这两处读到。
				if strings.HasPrefix(r.URL.Path, "/api/native-operation/") || strings.HasPrefix(r.URL.Path, "/api/backup-transfer/") {
					allowed = true
				}
			}
		}
		if !allowed {
			writeError(w, http.StatusServiceUnavailable, i18n.HistoryUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// openWebUIAsset only opens regular, non-symlink files below the configured root.
// Each directory handle confines subsequent opens even if paths change concurrently.
func openWebUIAsset(directory, name string) (*os.File, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	parts := strings.Split(name, "/")
	for i, part := range parts {
		info, err := root.Lstat(part)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fs.ErrNotExist
		}
		if i == len(parts)-1 {
			if !info.Mode().IsRegular() {
				return nil, fs.ErrNotExist
			}
			file, err := root.Open(part)
			if err != nil {
				return nil, err
			}
			opened, err := file.Stat()
			if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
				_ = file.Close()
				return nil, fs.ErrNotExist
			}
			return file, nil
		}
		if !info.IsDir() {
			return nil, fs.ErrNotExist
		}
		next, err := root.OpenRoot(part)
		if err != nil {
			return nil, err
		}
		opened, err := next.Stat(".")
		if err != nil || !os.SameFile(info, opened) {
			_ = next.Close()
			return nil, fs.ErrNotExist
		}
		_ = root.Close()
		root = next
	}
	return nil, fs.ErrNotExist
}

func (app *application) handleStaticWebUI(w http.ResponseWriter, r *http.Request) {
	name, ok := strings.CutPrefix(r.URL.Path, "/static/")
	// Validate before ServeMux can clean or redirect traversal and directory URLs.
	if !ok || name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\\\:%\x00") {
		http.NotFound(w, r)
		return
	}
	allowed := name == "ui-messages.json" || name == "third-party-notices.txt" || name == "app-version.json" || name == "manifest.webmanifest"
	for _, prefix := range []string{"css/", "js/", "images/"} {
		allowed = allowed || strings.HasPrefix(name, prefix)
	}
	ext := strings.ToLower(filepath.Ext(name))
	if !allowed || ext == ".html" || ext == ".htm" || ext == ".xhtml" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	file, err := openWebUIAsset(app.runtimeConfig.WebUIDir, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if ext == ".webmanifest" {
		// 标准库的类型表不一定认识这个扩展名，显式声明。
		w.Header().Set("Content-Type", "application/manifest+json")
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}

func (app *application) wrapRoutes(mux http.Handler) http.Handler {
	protected := bodyLimitMiddleware(app.startupMiddleware(app.appUpdateGateMiddleware(mux)))
	protected = app.csrfManager.Middleware(protected)
	protected = app.authManager.Middleware(protected)
	root := http.NewServeMux()
	root.Handle("/login", bodyLimitMiddleware(http.HandlerFunc(app.handleLogin)))
	root.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
			return
		}
		status := "ok"
		if app.storageReady != nil {
			status = "storage_setup"
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": status})
	})
	root.Handle("/", protected)
	staticBoundary := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/static/api-messages.js":
			handleAPIMessages(w, r)
		case "/static/ui-messages.js":
			app.handleUIMessages(w, r)
		default:
			if r.URL.Path == "/static" || strings.HasPrefix(r.URL.Path, "/static/") {
				app.handleStaticWebUI(w, r)
				return
			}
			root.ServeHTTP(w, r)
		}
	})
	// 访问范围拦截在安全头/语言之内、所有页面/API/登录/健康检查/静态资源之前。
	return securityHeadersMiddleware(app.languageMiddleware(localeMiddleware(app.networkAccessMiddleware(staticBoundary))))
}

type loginPageData struct {
	Locale    string
	Timezone  string
	ErrorCode string
	CSRFToken string
	Next      string
	Error     string
	// Invalid 为真表示用户名或密码不对，页面把输入框标红；服务暂时不可用时不标。
	Invalid  bool
	Insecure bool
	// Account 为真时用自建的用户名和密码登录。
	Account      bool
	Username     string
	ResetCommand string
	Version      string
	Commit       string
	SourceURL    string
}

func (app *application) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !app.authManager.Enabled() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	next := safeLoginNext(r.URL.Query().Get("next"))
	if r.Method == http.MethodGet {
		if app.authManager.authenticateRequest(r) {
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		app.renderLogin(w, r, http.StatusOK, next, "", "")
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		writeError(w, http.StatusForbidden, i18n.CrossSiteRejected)
		return
	}
	if err := r.ParseForm(); err != nil {
		writeError(w, http.StatusBadRequest, i18n.InvalidForm)
		return
	}
	next = safeLoginNext(r.Form.Get("next"))
	if !constantTokenEqual(r.Form.Get("csrf_token"), app.csrfManager.Token()) {
		writeError(w, http.StatusForbidden, i18n.CSRFInvalid)
		return
	}
	password := r.Form.Get("password")
	if app.authManager.accountMode() {
		username := strings.TrimSpace(r.Form.Get("username"))
		if status, code := app.authManager.accountSignIn(username, password); code != "" {
			app.renderLogin(w, r, status, next, code, username)
			return
		}
	} else if len(password) > 4096 || !app.authManager.AuthenticatePassword(password) {
		app.renderLogin(w, r, http.StatusUnauthorized, next, i18n.LoginInvalidCredentials, "")
		return
	}
	remember := r.Form.Get("remember") == "1"
	token, err := app.authManager.issueSession(time.Now(), remember)
	if err != nil {
		log.Printf("event=auth.session_create_failed error=%v", err)
		writeError(w, http.StatusInternalServerError, i18n.LoginUnavailable)
		return
	}
	setAuthSessionCookie(w, r, token, remember)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (app *application) renderLogin(w http.ResponseWriter, r *http.Request, status int, next, message, username string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	data := loginPageData{
		Locale:    i18n.ResolveRequest(r),
		Timezone:  app.deploymentLocation().String(),
		ErrorCode: message,
		CSRFToken: app.csrfManager.Token(),
		Next:      safeLoginNext(next),
		Error:     localizedLoginError(r, message),
		Invalid:   status == http.StatusUnauthorized,
		Insecure:  !requestIsSecure(r),
		Version:   buildinfo.Version,
		Commit:    buildinfo.Commit,
		SourceURL: buildinfo.SourceURL,
	}
	if app.authManager.accountMode() {
		data.Account = true
		data.Username = username
		data.ResetCommand = accountResetCommand
	}
	if err := app.loginTemplate.Execute(w, data); err != nil {
		log.Printf("event=ui.template_render_failed page=login error=%v", err)
	}
}

func (app *application) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if cookie, err := r.Cookie(authSessionCookieName); err == nil {
		app.authManager.revokeSession(cookie.Value)
	}
	clearAuthSessionCookie(w, r)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func safeLoginNext(raw string) string {
	if raw == "" {
		return "/"
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || !strings.HasPrefix(parsed.Path, "/") || strings.HasPrefix(parsed.Path, "//") || parsed.Path == "/login" {
		return "/"
	}
	return parsed.RequestURI()
}

func requestIsSecure(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func setAuthSessionCookie(w http.ResponseWriter, r *http.Request, token string, remember bool) {
	cookie := &http.Cookie{
		Name:     authSessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   requestIsSecure(r),
		SameSite: http.SameSiteStrictMode,
	}
	if remember {
		cookie.MaxAge = int(authRememberLifetime / time.Second)
		cookie.Expires = time.Now().Add(authRememberLifetime)
	}
	http.SetCookie(w, cookie)
}

func clearAuthSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     authSessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   requestIsSecure(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
	})
}

// HTTP辅助函数
func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, apiMessage(w, code, nil, true))
}

func writeSuccess(w http.ResponseWriter, code string) {
	writeJSON(w, http.StatusOK, apiMessage(w, code, nil, false))
}

func extractUDIDFromPath(path string, prefix string) string {
	if strings.HasPrefix(path, prefix) {
		return strings.TrimPrefix(path, prefix)
	}
	return ""
}

type removedDeviceDTO struct {
	UDID            string `json:"udid"`
	Name            string `json:"name"`
	DeviceType      string `json:"device_type"`
	RemovedAt       string `json:"removed_at"`
	LastBackup      string `json:"last_backup"`
	BackupPreserved bool   `json:"backup_preserved"`
}

func removedDeviceDisplayName(config *backupConfig) string {
	if name := strings.TrimSpace(config.Name); name != "" {
		return name
	}
	if len(config.UDID) > 8 {
		return config.UDID[:8] + "…"
	}
	return config.UDID
}

func (app *application) removedDevices() []removedDeviceDTO {
	app.mu.RLock()
	devices := make([]removedDeviceDTO, 0)
	for _, config := range app.configs {
		if config == nil || config.RemovedAt == nil {
			continue
		}
		devices = append(devices, removedDeviceDTO{
			UDID:            config.UDID,
			Name:            removedDeviceDisplayName(config),
			DeviceType:      config.DeviceType,
			RemovedAt:       app.formatTimestamp(*config.RemovedAt),
			LastBackup:      app.formatTimestamp(config.LastBackup),
			BackupPreserved: true,
		})
	}
	app.mu.RUnlock()
	sort.Slice(devices, func(i, j int) bool {
		if devices[i].RemovedAt == devices[j].RemovedAt {
			return devices[i].UDID < devices[j].UDID
		}
		return devices[i].RemovedAt > devices[j].RemovedAt
	})
	return devices
}

func writeDeviceRemovalError(w http.ResponseWriter, status int, code string) {
	key := map[string]string{"not_found": i18n.DeviceNotFound, "busy": i18n.Busy, "removal_pending": i18n.RemovalPending, "persistence_failed": i18n.DeviceStateSaveFailed, "csrf_required": i18n.CSRFRequired, "invalid_udid": i18n.InvalidUDID}[code]
	if key == "" {
		key = i18n.OperationFailed
	}
	payload := apiMessage(w, key, nil, true)
	payload["code"] = code
	payload["error_code"] = code
	writeJSON(w, status, payload)
}

func writeDeviceRemovalOperationError(w http.ResponseWriter, err error) {
	// 有待整理保存的备份时按通用形状返回：code 是带 api. 前缀的长码，error_code 是短码。
	if _, _, ok := historyAdmissionHTTPStatus(err); ok {
		writeHistoryAdmissionError(w, err, i18n.OperationFailed)
		return
	}
	switch {
	case errors.Is(err, errDeviceNotFound):
		writeDeviceRemovalError(w, http.StatusNotFound, "not_found")
	case errors.Is(err, errDiscoveryRequired):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "discovery_authorization_required", "error_code": "discovery_authorization_required"})
	case errors.Is(err, errDeviceBusy):
		writeDeviceRemovalError(w, http.StatusConflict, "busy")
	case errors.Is(err, errDeviceRemovalPending):
		writeDeviceRemovalError(w, http.StatusConflict, "removal_pending")
	default:
		payload := operationErrorPayload(w, err, i18n.DeviceStateSaveFailed)
		payload["code"] = "persistence_failed"
		payload["error_code"] = "persistence_failed"
		writeJSON(w, http.StatusInternalServerError, payload)
	}
}

func (app *application) handleRemovedDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	devices := app.removedDevices()
	writeJSON(w, http.StatusOK, map[string]interface{}{"count": len(devices), "devices": devices})
}

func (app *application) handleRemoveDevice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if !csrfOK(r) {
		writeDeviceRemovalError(w, http.StatusForbidden, "csrf_required")
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/remove-device/")
	if !udidPattern.MatchString(udid) {
		writeDeviceRemovalError(w, http.StatusBadRequest, "invalid_udid")
		return
	}
	removedAt, err := app.removeDevice(udid)
	if err != nil {
		writeDeviceRemovalOperationError(w, err)
		return
	}
	payload := apiMessage(w, i18n.DeviceRemoved, nil, false)
	payload["removed_at"] = app.formatTimestamp(removedAt)
	writeJSON(w, http.StatusOK, payload)
}

func (app *application) handleForgetDevice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if !csrfOK(r) {
		writeDeviceRemovalError(w, http.StatusForbidden, "csrf_required")
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/forget-device/")
	if !udidPattern.MatchString(udid) {
		writeDeviceRemovalError(w, http.StatusBadRequest, "invalid_udid")
		return
	}
	if err := app.forgetDevice(r.Context(), udid); err != nil {
		writeDeviceRemovalOperationError(w, err)
		return
	}
	go func() {
		if err := app.RefreshDevices(); err != nil {
			app.addWarnLog(udid, fmt.Sprintf("event=device.refresh_after_forget_failed error=%v", err))
		}
	}()
	writeSuccess(w, i18n.DeviceForgotten)
}

func (app *application) handleRestoreDevice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if !csrfOK(r) {
		writeDeviceRemovalError(w, http.StatusForbidden, "csrf_required")
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/restore-device/")
	if !udidPattern.MatchString(udid) {
		writeDeviceRemovalError(w, http.StatusBadRequest, "invalid_udid")
		return
	}
	if err := app.restoreRemovedDevice(udid); err != nil {
		writeDeviceRemovalOperationError(w, err)
		return
	}
	go func() {
		if err := app.RefreshDevices(); err != nil {
			app.addWarnLog(udid, fmt.Sprintf("event=device.refresh_after_reinstatement_failed error=%v", err))
		}
	}()
	writeSuccess(w, i18n.DeviceRestored)
}

type homePageData struct {
	Locale       string
	Timezone     string
	CSRFToken    string
	StorageSetup bool
}

func (app *application) handleNext(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		writeError(w, http.StatusNotFound, i18n.NotFound)
		return
	}
	data := homePageData{
		Locale:    i18n.ResolveRequest(r),
		Timezone:  app.deploymentLocation().String(),
		CSRFToken: app.csrfManager.Token(),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := app.nextTemplate.Execute(w, data); err != nil {
		log.Printf("event=ui.template_render_failed page=next error=%v", err)
		writeError(w, http.StatusInternalServerError, i18n.PageRenderFailed)
	}
}

func (app *application) handleOnboarding(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	data := struct {
		Locale    string
		Timezone  string
		CSRFToken string
		Version   string
		Commit    string
		SourceURL string
	}{
		Locale:    i18n.ResolveRequest(r),
		Timezone:  app.deploymentLocation().String(),
		CSRFToken: app.csrfManager.Token(),
		Version:   buildinfo.Version,
		Commit:    buildinfo.Commit,
		SourceURL: buildinfo.SourceURL,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := app.onboardingTemplate.Execute(w, data); err != nil {
		log.Printf("event=ui.template_render_failed page=onboarding error=%v", err)
		writeError(w, http.StatusInternalServerError, i18n.PageRenderFailed)
	}
}

func (app *application) handleVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"version":     buildinfo.Version,
		"build_date":  buildinfo.BuildDate,
		"description": buildinfo.Description,
		"commit":      buildinfo.Commit,
		"source_url":  buildinfo.SourceURL,
		"license":     buildinfo.LicenseID,
	})
}

func (app *application) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}

	app.mu.RLock()
	connectionServices := app.connectionServicesUnsafe()
	canRefresh := app.startupReadyUnsafe() && app.connectionAdmissionUnsafe(nil) == nil
	backupCount := len(app.backupInProgress)
	backupDevices := make([]string, 0, backupCount)
	backupUDIDs := make([]string, 0, backupCount)
	for udid := range app.backupInProgress {
		backupUDIDs = append(backupUDIDs, udid)
		if device, exists := app.devices[udid]; exists {
			backupDevices = append(backupDevices, device.Name)
		} else {
			backupDevices = append(backupDevices, udid[:8]+"...")
		}
	}
	app.mu.RUnlock()

	// 加密能力（缺密钥时降级；UI 据此灰置加密/恢复相关控件）
	encAvailable := app.secretStore != nil && app.secretStore.Available()

	snapshot := app.buildStatusSnapshot()
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"startup_state":             snapshot.StartupState,
		"connection_services":       connectionServices,
		"timezone":                  app.deploymentLocation().String(),
		"devices":                   snapshot.Devices,
		"usb_discovery":             snapshot.USBDiscovery,
		"backup_jobs_revision":      snapshot.BackupJobsRevision,
		"backup_in_progress_count":  backupCount,
		"backup_devices":            backupDevices,
		"backup_udids":              backupUDIDs,
		"can_refresh":               backupCount == 0 && canRefresh,
		"encryption_available":      encAvailable,
		"encryption_key_configured": encAvailable,
	})
}

func (app *application) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}

	// 检查是否有设备在备份中
	app.mu.RLock()
	backupCount := len(app.backupInProgress)
	app.mu.RUnlock()

	if backupCount > 0 {
		// 有备份在进行中，使用轻量级刷新
		app.RefreshDevicesStatus()
		writeSuccess(w, i18n.RefreshLightweight)
	} else {
		// 没有备份在进行中，使用完整刷新
		if err := app.RefreshDevices(); err != nil {
			writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
			return
		}
		writeSuccess(w, i18n.RefreshComplete)
	}
}

// handleRestartUSBMuxD 重启「设备连接服务」—— usbmuxd2(USB) + netmuxd(Wi-Fi) 两个守护进程。
// 端点名保持 /api/restart-usbmuxd 兼容旧调用方，但行为已扩为重启两者。
func (app *application) handleRestartUSBMuxD(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}

	targets := app.connectionTargets()
	if err := app.reserveConnectionRecovery(targets, true); err != nil {
		writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
		return
	}
	go func() { _ = app.executeConnectionRecovery(app.rootCtx, targets, true) }()

	writeSuccess(w, i18n.ConnectionRestartStarted)
}

func (app *application) handleBackup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}

	udid := extractUDIDFromPath(r.URL.Path, "/api/backup/")
	if udid == "" {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}

	request, err := readBackupRequest(w, r)
	if err != nil {
		writeOperationError(w, http.StatusBadRequest, err, i18n.InvalidJSON)
		return
	}

	// 同步预检：被限制（离线/正忙/电量不足）时立即返回原因码，前端据此本地化提示，
	// 避免「点了立即备份却被静默跳过」。PerformBackup 内部仍会再校验作为防御。
	code, batt, minB := app.backupGateReason(udid)
	if code == "low_battery" {
		// 缓存的电量和电源状态可能是插电前读的，拦之前现读一次。
		ctx, cancel := context.WithTimeout(r.Context(), devicePowerRefreshTimeout)
		app.refreshDevicePower(ctx, udid)
		cancel()
		if code, batt, minB = app.backupGateReason(udid); code == "low_battery" {
			app.addLog(udid, fmt.Sprintf("event=backup.manual_blocked reason=%s battery=%d min_battery=%d", code, batt, minB))
		}
		app.broadcastStatus()
	}
	if code != "" {
		payload := apiMessage(w, "api."+code, map[string]any{"battery": batt, "min_battery": minB}, true)
		payload["error_code"], payload["battery"], payload["min_battery"] = code, batt, minB
		writeJSON(w, http.StatusConflict, payload)
		return
	}

	job, err := app.beginBackupJob(udid, "", "", false, request)
	if err != nil {
		payload := operationErrorPayload(w, err, i18n.OperationFailed)
		if translated, ok := err.(*i18n.Error); ok && translated.Code == i18n.BackupBusy {
			payload["error_code"] = "backup_busy"
		}
		// 有待整理保存的备份时带上短码，状态码仍是 409。
		if status, code, ok := historyAdmissionHTTPStatus(err); ok && status == http.StatusConflict {
			payload["error_code"] = code
		}
		writeJSON(w, http.StatusConflict, payload)
		return
	}
	app.broadcastStatus()
	go app.runBackupJob(job)
	payload := apiMessage(w, i18n.BackupStarted, nil, false)
	payload["backup_state"] = backupStateStarting
	payload["backup_job_id"] = job.id
	payload["requested_mode"] = job.request.Mode
	payload["backup_storage_mode"] = job.storageMode()
	writeJSON(w, http.StatusAccepted, payload)
}

// handleSaveConfig 保存设备备份配置（改为 merge 模式）。
//
// merge 语义：
//   - 请求 JSON 中「未出现的字段」→ 保留旧值（旧前端不带 network_address 时不清空已存值）
//   - 请求 JSON 中「显式传入的字段」→ 覆盖（包括显式传空字符串）
//
// 实现：先解析为 map[string]json.RawMessage，再逐字段写入旧配置。
func (app *application) handleSaveConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}

	udid := extractUDIDFromPath(r.URL.Path, "/api/save-config/")
	if udid == "" {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	if app.rejectRemovedDeviceOperation(w, udid) {
		return
	}

	// 解析请求体为原始 JSON map，保留字段出现信息
	var rawFields map[string]json.RawMessage
	if err := decodeRequestJSON(r, &rawFields); err != nil {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	// device_folder 不是配置项：它要求把新选的位置换成其下这台设备自己的文件夹。
	deviceFolder := false
	if raw, ok := rawFields["device_folder"]; ok {
		if err := json.Unmarshal(raw, &deviceFolder); err != nil {
			writeOperationError(w, http.StatusBadRequest, &i18n.Error{Code: i18n.ConfigFieldInvalid, Params: map[string]any{"field": "device_folder"}, Detail: err.Error(), Cause: err}, i18n.ConfigInvalid)
			return
		}
		delete(rawFields, "device_folder")
	}
	// 手动备份的最低电量不进设备配置，单独存。
	manualMinBattery := -1
	if raw, ok := rawFields["manual_min_battery_level"]; ok {
		if err := json.Unmarshal(raw, &manualMinBattery); err != nil {
			writeOperationError(w, http.StatusBadRequest, &i18n.Error{Code: i18n.ConfigFieldInvalid, Params: map[string]any{"field": "manual_min_battery_level"}, Detail: err.Error(), Cause: err}, i18n.ConfigInvalid)
			return
		}
		if manualMinBattery < 0 || manualMinBattery > 100 {
			writeOperationError(w, http.StatusBadRequest, i18n.NewError(i18n.BatteryLevelRange, map[string]any{"min": 0, "max": 100}), i18n.ConfigInvalid)
			return
		}
		delete(rawFields, "manual_min_battery_level")
	}

	// 改备份位置前先确认这台设备没有待整理保存的备份。检查要读盘，必须放在取配置锁之前。
	// 这里按当前配置预判这次请求会不会改位置，取锁之后再按最终结果复核。
	directoryAdmitted := false
	app.mu.RLock()
	probe := cloneBackupConfig(app.configs[udid])
	app.mu.RUnlock()
	if probe != nil {
		probeDirectory := probe.BackupDirectory
		if err := mergeBackupConfig(probe, rawFields); err == nil {
			app.applyBackupConfigDefaults(probe)
			if probe.BackupDirectory != probeDirectory {
				if err := app.checkDeviceSealingAdmission(r.Context(), udid, false, !probe.History.Enabled); err != nil {
					writeHistoryAdmissionError(w, err, i18n.HistoryUnavailable)
					return
				}
				directoryAdmitted = true
			}
		}
	}

	app.configPersistMu.Lock()
	defer app.configPersistMu.Unlock()
	app.mu.RLock()
	if err := app.deviceRemovalBlockedUnsafe(udid); err != nil {
		app.mu.RUnlock()
		writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
		return
	}

	// Registration is mandatory; saving settings can never create a device.
	old := app.configs[udid]
	candidate := *old
	oldMode := old.connectionMode()
	oldDirectory := old.BackupDirectory
	oldIP := old.NetworkAddress // merge 前捕获旧 IP，用于判断 netmuxd 是否需重置
	deviceName := ""
	if device, ok := app.devices[udid]; ok {
		deviceName = device.knownName()
	}
	app.mu.RUnlock()

	// merge：只更新请求中明确出现的字段
	if err := mergeBackupConfig(&candidate, rawFields); err != nil {
		writeOperationError(w, http.StatusBadRequest, err, i18n.ConfigInvalid)
		return
	}

	// UDID 始终以 URL 路径为准
	candidate.UDID = udid

	// 设备名称以运行时最新为准
	if deviceName != "" {
		candidate.Name = deviceName
	}
	app.applyBackupConfigDefaults(&candidate)
	app.mu.RLock()
	app.overlayBackupHoldUnsafe(&candidate)
	app.mu.RUnlock()
	roots, err := app.backupDirectoryRoots()
	if err != nil {
		writeOperationError(w, http.StatusServiceUnavailable, err, i18n.BackupDirectoryNotAllowed)
		return
	}
	// 先确认所选位置在授权范围内，再去读它下面的目录。
	nested := false
	if selected := candidate.BackupDirectory; deviceFolder && selected != oldDirectory && filepath.IsAbs(selected) && safeBackupRoot(selected) && pathWithinRoots(selected, roots) {
		if target := deviceBackupFolder(udid, candidate.Name, selected); target != filepath.Clean(selected) {
			candidate.BackupDirectory, nested = target, true
		}
	}
	if err := validateBackupConfig(candidate, roots); err != nil {
		writeOperationError(w, http.StatusBadRequest, err, i18n.ConfigInvalid)
		return
	}
	if deviceMediaPath(app.volumeProbe().mounts(), candidate.BackupDirectory) {
		writeError(w, http.StatusBadRequest, i18n.BackupDirectoryNotAllowed)
		return
	}
	modeChanged := oldMode != candidate.connectionMode()
	if modeChanged {
		end, err := app.reserveConnectionModeChange(udid, oldDirectory != candidate.BackupDirectory)
		if err != nil {
			writeOperationError(w, http.StatusConflict, err, i18n.Busy)
			return
		}
		defer end()
	}
	if oldDirectory != candidate.BackupDirectory {
		if candidate.HistoryPolicyPending {
			writeError(w, http.StatusConflict, i18n.Busy)
			return
		}
		// 占用持续到落盘和内存切换完成，避免检查忙状态后又启动旧来源任务。
		release, err := app.acquireHistoryMutation(udid)
		if err != nil {
			writeOperationError(w, http.StatusConflict, err, i18n.Busy)
			return
		}
		defer release()
		// 位置确实要改而取锁前没做过准入，说明配置在这期间被别的请求改过，让请求方重试。
		if !directoryAdmitted {
			writeError(w, http.StatusConflict, i18n.Busy)
			return
		}
		// 占住设备后按内存状态复核一次，挡住预检之后才出现的待整理保存。这里持有配置锁，不能扫盘。
		if app.sealingController().hasPendingOrActive(udid) {
			writeHistoryAdmissionError(w, newHistoryAdmissionError(i18n.HistoryPendingWork, errHistoryPendingWork), i18n.HistoryUnavailable)
			return
		}
	}
	if nested {
		if ok, err := app.checkDirectory(candidate.BackupDirectory); err != nil || !ok {
			writeOperationError(w, http.StatusBadRequest, err, i18n.DirectoryCreateFailed)
			return
		}
	}
	if manualMinBattery >= 0 {
		if err := app.saveManualMinBattery(udid, manualMinBattery); err != nil {
			writeOperationError(w, http.StatusInternalServerError, err, i18n.ConfigSaveFailed)
			return
		}
	}
	if err := app.configStore.Put(candidate); err != nil {
		writeOperationError(w, http.StatusInternalServerError, err, i18n.ConfigSaveFailed)
		return
	}
	app.mu.Lock()
	app.overlayBackupHoldUnsafe(&candidate)
	app.configs[udid] = &candidate
	if modeChanged {
		app.selectConnectionModeUnsafe(udid)
	}
	app.mu.Unlock()
	if oldDirectory != candidate.BackupDirectory {
		app.invalidateBackupIndexDevice(udid)
	}

	// netmuxd 同步：IP 改址/清空 → 重启 netmuxd 清掉旧条目再重放当前 IP（netmuxd 不更新已存
	// UDID 的地址，否则旧 IP 残留）；仅新增/不变 → add_device 重放（幂等）。均异步，不阻塞响应。
	newIP := candidate.NetworkAddress
	switch netmuxdSyncDecision(oldIP, newIP) {
	case netmuxdReset:
		app.addInfoLog(udid, fmt.Sprintf("event=network.address_changed old_ip=%q new_ip=%q Restarting netmuxd", oldIP, newIP))
		app.queueNetworkServiceRestart()
	case netmuxdReplay:
		if !modeChanged || oldIP != newIP {
			go app.replayAddDevice()
		}
	}

	payload := apiMessage(w, i18n.ConfigSaved, nil, false)
	payload["connection_mode"] = candidate.connectionMode()
	writeJSON(w, http.StatusOK, payload)
}

// 目录检查与浏览、创建、保存共用同一范围。
func (app *application) handleCheckBackupDir(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if !csrfOK(r) {
		writeError(w, http.StatusForbidden, i18n.CSRFRequired)
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeRequestJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	ok, err := app.checkDirectory(body.Path)
	if ok {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	payload := operationErrorPayload(w, err, i18n.OperationFailed)
	payload["ok"], payload["reason"] = false, payload["error"]
	writeJSON(w, http.StatusOK, payload)
}

// handleDeleteBackup 删除该设备在本机的整份备份（破坏性）。需 CSRF + 设备名二次确认。
func (app *application) handleDeleteBackup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if !csrfOK(r) {
		writeError(w, http.StatusForbidden, i18n.CSRFRequired)
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/delete-backup/")
	if !udidPattern.MatchString(udid) {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	if app.rejectRemovedDeviceOperation(w, udid) {
		return
	}
	var body struct {
		ConfirmName string `json:"confirm_name"`
	}
	if err := decodeRequestJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	app.mu.RLock()
	dev, ok := app.devices[udid]
	name := ""
	if ok {
		name = dev.Name
	}
	app.mu.RUnlock()
	if !ok {
		writeError(w, http.StatusNotFound, i18n.DeviceNotFound)
		return
	}
	if strings.TrimSpace(body.ConfirmName) != name {
		writeError(w, http.StatusConflict, i18n.ConfirmNameMismatch)
		return
	}
	if err := app.DeleteDeviceBackup(udid); err != nil {
		writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
		return
	}
	writeSuccess(w, i18n.BackupDeleted)
}

// handleEncryptionStatus 返回设备当前是否启用备份加密（WillEncrypt），供加密页显示当前状态。
func (app *application) handleEncryptionStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/encryption-status/")
	app.mu.RLock()
	currentDevice, ok := app.devices[udid]
	var devCopy device
	online := false
	if ok {
		devCopy = *currentDevice
		online = currentDevice.IsOnline
	}
	restoring := app.restoreTargets[udid]
	app.mu.RUnlock()
	if !ok || !online {
		writeJSON(w, http.StatusOK, map[string]interface{}{"online": false})
		return
	}
	if restoring {
		writeJSON(w, http.StatusOK, map[string]interface{}{"online": true, "unknown": true})
		return
	}
	release, taskErr := app.beginConnectionTask(&devCopy)
	if taskErr != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{"online": online, "unknown": true})
		return
	}
	defer release()
	out, err := app.runIdeviceCmd(r.Context(), cmdKindShort, &devCopy, cmdIdeviceInfo, "-q", "com.apple.mobile.backup", "-k", "WillEncrypt")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{"online": true, "unknown": true})
		return
	}
	value := strings.TrimSpace(strings.ToLower(string(out)))
	if value != "true" && value != "false" {
		writeJSON(w, http.StatusOK, map[string]interface{}{"online": true, "unknown": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"online": true, "will_encrypt": value == "true"})
}

// handleTestDeviceIP 探测「设备 IP」是否可达（lockdown over Wi-Fi: 62078）。
// 等待 netmuxd 注册并确认设备上线后才返回成功，同时返回状态供页面立即更新。
func (app *application) handleTestDeviceIP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if !csrfOK(r) {
		writeError(w, http.StatusForbidden, i18n.CSRFRequired)
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/test-ip/")
	if udid == "" {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	if app.rejectRemovedDeviceOperation(w, udid) {
		return
	}
	var body struct {
		IP string `json:"ip"`
	}
	if err := decodeRequestJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	ip := strings.TrimSpace(body.IP)
	if ip == "" {
		payload := apiMessage(w, i18n.IPRequired, nil, true)
		payload["ok"], payload["reason"] = false, payload["error"]
		writeJSON(w, http.StatusBadRequest, payload)
		return
	}
	addr, err := parseDeviceNetworkAddress(ip)
	if err != nil {
		payload := operationErrorPayload(w, err, i18n.IPInvalid)
		payload["ok"], payload["reason"] = false, payload["error"]
		writeJSON(w, http.StatusBadRequest, payload)
		return
	}
	ip = addr.String()
	if err := app.callAddDevice(udid, ip); err != nil {
		payload := operationErrorPayload(w, err, i18n.IPConnectionFailed)
		payload["ok"], payload["reason"], payload["ip"] = false, payload["error"], ip
		writeJSON(w, http.StatusOK, payload)
		return
	}
	if app.refreshPresence() {
		app.refreshDetails()
	}
	snapshot := app.buildStatusSnapshot()
	connected := false
	for _, device := range snapshot.Devices {
		if device.UDID == udid {
			connected = device.Online
			break
		}
	}
	payload := map[string]any{"ok": connected, "reason": "", "ip": ip, "status": snapshot}
	if !connected {
		for key, value := range apiMessage(w, i18n.IPDeviceOffline, nil, true) {
			payload[key] = value
		}
		payload["reason"] = payload["error"]
	}
	app.broadcastStatus()
	writeJSON(w, http.StatusOK, payload)
}

// mergeBackupConfig 将 rawFields 中出现的字段合并到 dst。
// 未出现的字段保留 dst 的原值。
func mergeBackupConfig(dst *backupConfig, rawFields map[string]json.RawMessage) error {
	known := map[string]any{
		"name": &dst.Name, "start_time": &dst.StartTime, "end_time": &dst.EndTime,
		"backup_interval": &dst.BackupInterval, "min_battery_level": &dst.MinBatteryLevel,
		"only_when_charging": &dst.OnlyWhenCharging, "backup_directory": &dst.BackupDirectory,
		"auto_backup_enabled": &dst.AutoBackupEnabled, "network_address": &dst.NetworkAddress,
		"last_backup_connection": &dst.LastBackupConnection, "restore_enabled": &dst.RestoreEnabled,
		"connection_mode": &dst.ConnectionMode,
	}
	for field, value := range rawFields {
		target, ok := known[field]
		if !ok {
			return i18n.NewError(i18n.ConfigUnknownField, map[string]any{"field": field})
		}
		if err := json.Unmarshal(value, target); err != nil {
			return &i18n.Error{Code: i18n.ConfigFieldInvalid, Params: map[string]any{"field": field}, Detail: err.Error(), Cause: err}
		}
		if field == "connection_mode" && (strings.TrimSpace(string(value)) == "null" || !validConnectionMode(dst.ConnectionMode)) {
			return i18n.NewError(i18n.ConfigFieldInvalid, map[string]any{"field": field})
		}
	}
	return nil
}

func (app *application) handlePairDevice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}

	udid := extractUDIDFromPath(r.URL.Path, "/api/pair/")
	if udid == "" {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	if !udidPattern.MatchString(udid) {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	app.mu.RLock()
	registered := app.isDeviceRegisteredUnsafe(udid)
	device, exists := app.devices[udid]
	device = cloneDevice(device)
	app.mu.RUnlock()
	if !registered {
		var body struct {
			DiscoveryToken string `json:"discovery_token"`
		}
		if decodeRequestJSON(r, &body) != nil || !discoveryTokenValid(body.DiscoveryToken) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "discovery_authorization_required", "error_code": "discovery_authorization_required"})
			return
		}
		candidate, release, err := app.beginDeviceRegistration(udid, body.DiscoveryToken)
		if err != nil {
			status, code := http.StatusForbidden, "discovery_authorization_required"
			if errors.Is(err, errDeviceBusy) {
				status, code = http.StatusConflict, "device_busy"
			}
			writeJSON(w, status, map[string]string{"error": code, "error_code": code})
			return
		}
		go app.pairDeviceAcquiredInTask(candidate, release)
		payload := apiMessage(w, i18n.PairingStarted, nil, false)
		payload["pairing_state"] = pairingStateChecking
		writeJSON(w, http.StatusAccepted, payload)
		return
	}
	if app.rejectRemovedDeviceOperation(w, udid) {
		return
	}

	if !exists {
		writeError(w, http.StatusNotFound, i18n.DeviceNotFound)
		return
	}

	release, err := app.beginConnectionTask(device)
	if err != nil {
		writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
		return
	}
	releasePairing, err := app.beginPairing(device)
	if err != nil {
		release()
		writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
		return
	}
	app.setPairingState(udid, pairingStateChecking, "", "")
	go func() { defer release(); app.pairDeviceAcquiredInTask(device, releasePairing) }()

	payload := apiMessage(w, i18n.PairingStarted, nil, false)
	payload["pairing_state"] = pairingStateChecking
	writeJSON(w, http.StatusAccepted, payload)
}

// handleNotificationConfig 处理通知配置
func (app *application) handleNotificationConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		// 获取通知配置
		config, err := app.notificationConfigStore.Public()
		if err != nil {
			writeOperationError(w, http.StatusInternalServerError, err, i18n.NotificationConfigLoadFailed)
			return
		}
		config.Language = app.languageSnapshot() // Read-only derived compatibility field.
		writeJSON(w, http.StatusOK, config)

	case http.MethodPost:
		// 保存通知配置
		var config notificationConfig
		if err := decodeRequestJSON(r, &config); err != nil {
			writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
			return
		}

		oldManager, status, err := app.saveNotificationConfiguration(&config)
		if err != nil {
			code := i18n.NotificationConfigInvalid
			if status == http.StatusInternalServerError {
				code = i18n.NotificationConfigSaveFailed
			}
			writeOperationError(w, status, err, code)
			return
		}

		// Close outside the preference transaction: deliveries may still be finishing.
		if oldManager != nil {
			oldManager.Close()
		}

		writeSuccess(w, i18n.NotificationConfigSaved)

	default:
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
	}
}

// handleNotificationTest 处理通知测试
func (app *application) handleNotificationTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}

	var testData struct {
		NotifierName string `json:"notifier_name"`
		MessageType  string `json:"message_type"`
	}

	if err := decodeRequestJSON(r, &testData); err != nil {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}

	manager := app.notificationManagerSnapshot()
	if manager == nil {
		writeError(w, http.StatusServiceUnavailable, i18n.NotificationUnavailable)
		return
	}

	message := manager.NewTestMessage(notificationType(testData.MessageType))
	if message == nil {
		writeError(w, http.StatusBadRequest, i18n.NotificationTypeUnsupported)
		return
	}

	// 测试发送必须等待真实结果，不能把“已入队/零通知器”回报成已送达。
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	result := manager.SendAndWait(ctx, message)
	switch {
	case result.Attempted == 0:
		writeJSON(w, http.StatusConflict, result)
	case result.Succeeded == 0:
		writeJSON(w, http.StatusBadGateway, result)
	case result.Failed > 0:
		writeJSON(w, http.StatusMultiStatus, result)
	default:
		writeJSON(w, http.StatusOK, result)
	}
}

// handleNotificationStatus 处理通知状态查询
func (app *application) handleNotificationStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}

	manager := app.notificationManagerSnapshot()
	if manager == nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"enabled":   false,
			"notifiers": []map[string]interface{}{},
		})
		return
	}

	status := map[string]interface{}{
		"enabled":   manager.IsEnabled(),
		"notifiers": manager.GetNotifiers(),
		"dropped":   manager.Dropped(),
	}

	writeJSON(w, http.StatusOK, status)
}

// handleBackupInfo 读取设备备份信息（只读）。GET /api/backup-info/{udid}
func (app *application) handleBackupInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/backup-info/")
	if udid == "" {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	if app.rejectRemovedDeviceOperation(w, udid) {
		return
	}
	// 占用空间来自磁盘（遍历备份目录），与设备无关——即便下面取设备 info 失败也照样返回
	sizeHuman := humanSize(dirSizeBytes(app.deviceBackupPath(udid)))

	out, err := app.BackupInfo(r.Context(), udid)
	if err != nil {
		// 加密备份查询明确错误直接返回 409 稳定错误码；其他非密码故障（如离线/无备份）保留磁盘 size_human 降级。
		if isEncryptedBackupQueryError(err) {
			writeOperationError(w, http.StatusConflict, err, i18n.BackupInfoFailed)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"udid": udid, "info": "", "size_human": sizeHuman,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"udid": udid, "info": string(out), "size_human": sizeHuman,
	})
}

// handleBackupList 列出备份内文件（只读，CSV→JSON）。GET /api/backup-list/{udid}
func (app *application) handleBackupList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/backup-list/")
	if udid == "" {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	if app.rejectRemovedDeviceOperation(w, udid) {
		return
	}
	// format=csv：命令输出逐行清洗并直接编码到响应；客户端断开时 context 会取消子进程。
	if r.URL.Query().Get("format") == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"backup-list-%s.csv\"", udid))
		cw := csv.NewWriter(w)
		started := false
		_, err := app.streamBackupList(r.Context(), udid, func(fields []string) error {
			started = true
			if err := cw.Write(fields); err != nil {
				return err
			}
			cw.Flush()
			return cw.Error()
		})
		if err != nil {
			if started {
				app.addWarnLog(udid, fmt.Sprintf("event=backup.list_export_failed error=%v", err))
				panic(http.ErrAbortHandler)
			}
			if !app.emptyBackupList(udid, err) {
				w.Header().Del("Content-Disposition")
				writeOperationError(w, http.StatusConflict, err, i18n.BackupListFailed)
			}
		}
		return
	}

	const maxJSONEntries = 5000
	entries, total, truncated, err := app.BackupListLimited(r.Context(), udid, maxJSONEntries)
	if err != nil {
		// 设备还没有任何本地备份 → 友好返回空清单（empty=true），而不是把 idevicebackup2 的
		// exit status 51 原始错误抛给用户。有备份但报错（加密无密码 / 离线等）仍照常返回错误。
		if total == 0 && app.emptyBackupList(udid, err) {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"udid": udid, "entries": []backupListEntry{}, "count": 0, "truncated": false, "empty": true,
			})
			return
		}
		writeOperationError(w, http.StatusConflict, err, i18n.BackupListFailed)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"udid":      udid,
		"entries":   entries,
		"count":     total,
		"truncated": truncated,
		"empty":     false,
	})
}

// handleBackupUnback 解包备份（长操作，后台执行）。POST /api/backup-unback/{udid}
func (app *application) handleBackupUnback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if !csrfOK(r) {
		writeError(w, http.StatusForbidden, i18n.CSRFRequired)
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/backup-unback/")
	if udid == "" {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	backupPath, release, err := app.acquireLocalBackupOp(udid)
	if err != nil {
		writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
		return
	}
	if !app.hasLocalBackup(udid) {
		release()
		writeError(w, http.StatusConflict, i18n.BackupMissing)
		return
	}
	if err := requirePlainSQLiteManifest(filepath.Join(backupPath, "Manifest.db")); err != nil {
		release()
		writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
		return
	}
	app.startNativeOperation(w, udid, "unpack", historyIOTimeout, release, func(ctx context.Context) error {
		return app.unbackAcquired(ctx, udid, backupPath)
	})
}

// csrfHeader 状态变更端点要求的自定义头（拒绝简单跨站表单 POST）。前端所有 P4 POST 须带它。
const csrfHeader = "X-IPhoneBackup-CSRF"

// csrfOK 简单 CSRF 防护：要求自定义头存在。跨站简单表单 POST 无法设置自定义头。
func csrfOK(r *http.Request) bool {
	return r.Header.Get(csrfHeader) != ""
}

// handleEncryption 开/关备份加密（改设备状态，后台执行）。POST /api/encryption/{udid}
func (app *application) handleEncryption(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if !csrfOK(r) {
		writeError(w, http.StatusForbidden, i18n.CSRFRequired)
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/encryption/")
	if udid == "" {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	if app.rejectRemovedDeviceOperation(w, udid) {
		return
	}
	var req struct {
		Enable   bool   `json:"enable"`
		Password string `json:"password"`
	}
	if err := decodeRequestJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	if req.Password == "" {
		writeError(w, http.StatusBadRequest, i18n.EncryptionPasswordRequired)
		return
	}
	if err := app.checkDeviceSealingAdmission(r.Context(), udid, false, true); err != nil {
		writeHistoryAdmissionError(w, err, i18n.OperationFailed)
		return
	}
	device, _, release, err := app.acquireDeviceOp(udid)
	if err != nil {
		writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
		return
	}
	// 占住设备后再复核一次，挡住预检和占用之间插进来的备份。
	if err := app.checkDeviceSealingAdmission(r.Context(), udid, false, true); err != nil {
		release()
		writeHistoryAdmissionError(w, err, i18n.OperationFailed)
		return
	}
	app.startNativeOperation(w, udid, "encryption", encryptionOpTimeout, release, func(ctx context.Context) error {
		defer func() { req.Password = "" }()
		return app.setBackupEncryptionAcquired(ctx, device, udid, req.Enable, req.Password)
	})
}

// handleChangePassword 改备份密码（改设备状态，后台执行）。POST /api/backup-changepw/{udid}
func (app *application) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if !csrfOK(r) {
		writeError(w, http.StatusForbidden, i18n.CSRFRequired)
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/backup-changepw/")
	if udid == "" {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	if app.rejectRemovedDeviceOperation(w, udid) {
		return
	}
	var req struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
	if err := decodeRequestJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	if req.Old == "" || req.New == "" {
		writeError(w, http.StatusBadRequest, i18n.PasswordsRequired)
		return
	}
	if err := app.checkDeviceSealingAdmission(r.Context(), udid, false, true); err != nil {
		writeHistoryAdmissionError(w, err, i18n.OperationFailed)
		return
	}
	device, _, release, err := app.acquireDeviceOp(udid)
	if err != nil {
		writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
		return
	}
	// 占住设备后再复核一次，挡住预检和占用之间插进来的备份。
	if err := app.checkDeviceSealingAdmission(r.Context(), udid, false, true); err != nil {
		release()
		writeHistoryAdmissionError(w, err, i18n.OperationFailed)
		return
	}
	app.startNativeOperation(w, udid, "password", encryptionOpTimeout, release, func(ctx context.Context) error {
		defer func() { req.Old, req.New = "", "" }()
		return app.changeBackupPasswordAcquired(ctx, device, udid, req.Old, req.New)
	})
}

// restoreReq 恢复请求体（多重确认 + 选项）。
type restoreReq struct {
	Confirmations struct {
		Understand bool   `json:"understand"`  // 理解破坏性
		DeviceName string `json:"device_name"` // 用户手输，trim 后须与设备名精确匹配
	} `json:"confirmations"`
	Password string         `json:"password"` // 加密备份需要（经 env，不入 argv）
	Options  restoreOptions `json:"options"`
}

// handleRestore 恢复备份到设备（**破坏性**，默认禁用 + 多重确认 + CSRF + 审计）。POST /api/restore/{udid}
func (app *application) handleRestore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if !csrfOK(r) {
		writeError(w, http.StatusForbidden, i18n.CSRFRequired)
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/restore/")
	if udid == "" {
		writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
		return
	}
	if app.rejectRemovedDeviceOperation(w, udid) {
		return
	}

	app.mu.RLock()
	cfg, cfgOk := app.configs[udid]
	dev, devOk := app.devices[udid]
	restoreEnabled := cfgOk && cfg.RestoreEnabled
	devName := ""
	devOnline := false
	if devOk {
		devName = dev.Name
		devOnline = dev.IsOnline
	}
	app.mu.RUnlock()

	// 默认禁用：未开启恢复直接 403（审计）
	if !restoreEnabled {
		app.addWarnLog(udid, "event=restore.rejected reason=restore_disabled")
		writeError(w, http.StatusForbidden, i18n.RestoreDisabled)
		return
	}

	var req restoreReq
	if err := decodeRequestJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	if !req.Confirmations.Understand {
		writeError(w, http.StatusBadRequest, i18n.RestoreConfirmationRequired)
		return
	}
	if !devOk || !devOnline {
		writeError(w, http.StatusConflict, i18n.DeviceOffline)
		return
	}
	// 设备名 trim 后精确匹配
	if strings.TrimSpace(req.Confirmations.DeviceName) != devName {
		app.addWarnLog(udid, "event=restore.rejected reason=device_name_mismatch")
		writeError(w, http.StatusBadRequest, i18n.ConfirmNameMismatch)
		return
	}

	req.Password = ""
	restoreHTTPError(w, restoreProblem("restore_preflight_required", "此还原入口已更换，请刷新页面，从“还原备份”选择来源并检查条件。", http.StatusGone))
}

// handleNotifications 处理通知设置页面
func (app *application) handleNotifications(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := struct {
		Locale      string
		Timezone    string
		CSRFToken   string
		Version     string
		Commit      string
		SourceURL   string
		AuthEnabled bool
	}{i18n.ResolveRequest(r), app.deploymentLocation().String(), app.csrfManager.Token(), buildinfo.Version, buildinfo.Commit, buildinfo.SourceURL, app.authManager.Enabled()}
	if err := app.notificationsTemplate.Execute(w, data); err != nil {
		log.Printf("event=ui.template_render_failed page=notifications error=%v", err)
	}
}
