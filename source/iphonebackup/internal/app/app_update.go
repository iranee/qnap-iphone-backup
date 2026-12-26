package app

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"iphonebackup/internal/i18n"
	"iphonebackup/internal/update"
)

// 应用在线更新：从版本清单检测新版本，条件允许时下载热更新包、替换网页文件和主程序，
// 然后优雅停机并原地重启；不适用时由界面引导用户下载 QPKG 安装包。

const (
	appUpdateStateIdle        = "idle"
	appUpdateStateChecking    = "checking"
	appUpdateStateDownloading = "downloading"
	appUpdateStateInstalling  = "installing"
	appUpdateStateRestarting  = "restarting"
	appUpdateStateFailed      = "failed"

	appUpdateErrorNetwork         = "network"
	appUpdateErrorInvalid         = "invalid"
	appUpdateErrorBusy            = "busy"
	appUpdateErrorPackageRequired = "package_required"
	appUpdateErrorFailed          = "failed"

	appUpdateCheckInterval = 24 * time.Hour
	// 自动检测失败后的重试间隔，避免界面每次轮询都去连网络。
	appUpdateRetryInterval = 10 * time.Minute
	appUpdateCheckTimeout  = 20 * time.Second
	appUpdateApplyTimeout  = 30 * time.Minute
	// 设备状态轮询会短暂占用连接计数；等它让出的时间上限。
	appUpdateRequestIdleWait = 2 * time.Second
	appUpdateInstallIdleWait = 10 * time.Second
	appUpdateIdlePoll        = 50 * time.Millisecond

	appUpdatePackageName = "package.tar.gz"
)

// appUpdateState 的字段由自带的 mu 保护；持有它时不得再取 application.mu。
type appUpdateState struct {
	mu sync.Mutex
	// config 可由测试注入；零值使用正式的清单地址和主机白名单。
	config        update.Config
	checkedConfig update.Config
	// requestIdleWait、installIdleWait 为零时使用默认值；测试调小。
	requestIdleWait time.Duration
	installIdleWait time.Duration

	manifest    *update.Manifest // 最近一次成功检测到的清单
	checkedAt   time.Time        // 最近一次成功检测的时间
	lastAttempt time.Time        // 最近一次检测（无论成败）结束的时间
	state       string
	errorCode   string
	checkDone   chan struct{} // 非 nil 表示有检测在进行，结束时关闭
	checkFailed bool
	applying    bool // 热更新流程在进行（含等待重启）
}

type appUpdateStatus struct {
	Current     string `json:"current"`
	Latest      string `json:"latest"`
	Available   bool   `json:"available"`
	Hot         bool   `json:"hot"`
	CheckedAt   string `json:"checkedAt"`
	PublishedAt string `json:"publishedAt"`
	Notes       string `json:"notes"`
	ReleaseURL  string `json:"releaseUrl"`
	PackageURL  string `json:"packageUrl"`
	State       string `json:"state"`
	Error       string `json:"error"`
}

func (app *application) appUpdateCurrentVersion() string {
	version, err := update.ReadInstalledVersion(app.runtimeConfig.WebUIDir)
	if err != nil {
		return ""
	}
	return version
}

// appUpdateStatusLocked 调用前须持有 appUpdate.mu。
func (app *application) appUpdateStatusLocked(current string) appUpdateStatus {
	state := &app.appUpdate
	status := appUpdateStatus{Current: current, State: state.state, Error: state.errorCode}
	if status.State == "" {
		status.State = appUpdateStateIdle
	}
	if !state.checkedAt.IsZero() {
		status.CheckedAt = state.checkedAt.UTC().Format(time.RFC3339)
	}
	if manifest := state.manifest; manifest != nil {
		status.Latest = manifest.Version
		status.PublishedAt = manifest.PublishedAt
		status.Notes = manifest.ReleaseNotes
		status.ReleaseURL = manifest.ReleaseURL
		status.PackageURL = manifest.Downloads[update.ArchX8664]
		status.Available = manifest.Newer(current)
		_, status.Hot = manifest.HotFor(update.ArchX8664, current)
	}
	return status
}

func (app *application) appUpdateStatus() appUpdateStatus {
	current := app.appUpdateCurrentVersion()
	app.appUpdate.mu.Lock()
	defer app.appUpdate.mu.Unlock()
	return app.appUpdateStatusLocked(current)
}

func appUpdateErrorCode(err error) string {
	switch {
	case errors.Is(err, update.ErrPackageRequired):
		return appUpdateErrorPackageRequired
	case errors.Is(err, update.ErrInvalid):
		return appUpdateErrorInvalid
	case errors.Is(err, update.ErrNetwork):
		return appUpdateErrorNetwork
	default:
		return appUpdateErrorFailed
	}
}

// startAppUpdateCheckLocked 发起一次后台检测；已有检测在进行时返回它的完成信号。
// 调用前须持有 appUpdate.mu，且没有热更新在进行。
func (app *application) startAppUpdateCheckLocked(reason string) <-chan struct{} {
	state := &app.appUpdate
	if state.checkDone != nil {
		return state.checkDone
	}
	done := make(chan struct{})
	state.checkDone = done
	state.state = appUpdateStateChecking
	state.errorCode = ""
	config := state.config
	go app.runAppUpdateCheck(config, reason, done)
	return done
}

func (app *application) runAppUpdateCheck(config update.Config, reason string, done chan struct{}) {
	root, _ := app.appUpdateRoot()
	config, err := update.LoadConfig(root, config)
	configFailed := err != nil
	var manifest *update.Manifest
	if err == nil {
		ctx, cancel := context.WithTimeout(app.rootCtx, appUpdateCheckTimeout)
		manifest, err = update.FetchManifest(ctx, config)
		cancel()
	}
	now := app.nowTime().UTC()

	state := &app.appUpdate
	state.mu.Lock()
	state.lastAttempt = now
	state.checkDone = nil
	state.checkFailed = err != nil
	if err != nil {
		if configFailed {
			state.manifest = nil
			state.checkedAt = time.Time{}
		}
		state.state = appUpdateStateFailed
		state.errorCode = appUpdateErrorCode(err)
	} else {
		state.manifest = manifest
		state.checkedConfig = config
		state.checkedAt = now
		state.state = appUpdateStateIdle
		state.errorCode = ""
	}
	code := state.errorCode
	state.mu.Unlock()
	close(done)

	if err != nil {
		app.addWarnLog("SYSTEM", fmt.Sprintf("event=app_update.check_failed reason=%s code=%s error=%v", reason, code, err))
		return
	}
	app.addInfoLog("SYSTEM", fmt.Sprintf("event=app_update.checked reason=%s latest=%s current=%s", reason, manifest.Version, app.appUpdateCurrentVersion()))
}

// handleAppUpdate 返回缓存的更新状态；从未检测过或距上次检测超过 24 小时则在后台检测一次。
func (app *application) handleAppUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	current := app.appUpdateCurrentVersion()
	now := app.nowTime()
	state := &app.appUpdate
	state.mu.Lock()
	stale := state.checkedAt.IsZero() || now.Sub(state.checkedAt) > appUpdateCheckInterval
	retryAllowed := state.lastAttempt.IsZero() || now.Sub(state.lastAttempt) >= appUpdateRetryInterval
	if !state.applying && state.checkDone == nil && stale && retryAllowed {
		app.startAppUpdateCheckLocked("scheduled")
	}
	status := app.appUpdateStatusLocked(current)
	state.mu.Unlock()
	writeJSON(w, http.StatusOK, status)
}

// handleAppUpdateCheck 同步检测一次并返回最新状态。
func (app *application) handleAppUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	state := &app.appUpdate
	state.mu.Lock()
	if state.applying {
		status := app.appUpdateStatusLocked(app.appUpdateCurrentVersion())
		state.mu.Unlock()
		status.Error = appUpdateErrorBusy
		writeJSON(w, http.StatusOK, status)
		return
	}
	done := app.startAppUpdateCheckLocked("manual")
	state.mu.Unlock()

	// 检测自身有 20 秒超时；这里多等一点只为兜底，客户端断开则提前返回当时的状态。
	timer := time.NewTimer(appUpdateCheckTimeout + 5*time.Second)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	case <-r.Context().Done():
	}
	writeJSON(w, http.StatusOK, app.appUpdateStatus())
}

// handleAppUpdateApply 开始热更新并立即返回当前状态；被拒绝时同样返回 200，原因在 error 字段。
func (app *application) handleAppUpdateApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	status, rejected := app.beginAppUpdateApply(r.Context())
	if rejected != "" {
		// 拒绝只体现在这一次响应里，不改动缓存的状态。
		status.Error = rejected
		app.addWarnLog("SYSTEM", fmt.Sprintf("event=app_update.apply_rejected code=%s current=%s latest=%s", rejected, status.Current, status.Latest))
	}
	writeJSON(w, http.StatusOK, status)
}

// appUpdateRoot 返回应用根目录；网页目录不是 <绝对路径>/webui 时无法原地替换。
func (app *application) appUpdateRoot() (string, bool) {
	webui := app.runtimeConfig.WebUIDir
	if !filepath.IsAbs(webui) {
		return "", false
	}
	webui = filepath.Clean(webui)
	if filepath.Base(webui) != "webui" {
		return "", false
	}
	return filepath.Dir(webui), true
}

// beginAppUpdateApply 做前置检查并登记热更新流程；rejected 非空表示被拒绝。
func (app *application) beginAppUpdateApply(ctx context.Context) (status appUpdateStatus, rejected string) {
	current := app.appUpdateCurrentVersion()
	state := &app.appUpdate
	state.mu.Lock()
	status = app.appUpdateStatusLocked(current)
	switch _, hasRoot := app.appUpdateRoot(); {
	case state.applying || state.checkDone != nil:
		rejected = appUpdateErrorBusy
	case state.checkFailed && (state.manifest != nil || state.errorCode != appUpdateErrorNetwork):
		rejected = state.errorCode
	case !status.Available || !status.Hot || !hasRoot:
		rejected = appUpdateErrorPackageRequired
	case app.requestRestart == nil:
		rejected = appUpdateErrorFailed
	}
	if rejected != "" {
		state.mu.Unlock()
		return status, rejected
	}
	// 先登记，保证同一时间只有一个更新流程；再检查设备任务。
	previousState, previousError := state.state, state.errorCode
	state.applying = true
	state.state = appUpdateStateDownloading
	state.errorCode = ""
	wait := state.requestIdleWait
	state.mu.Unlock()
	if wait <= 0 {
		wait = appUpdateRequestIdleWait
	}

	if !app.appUpdateWaitForIdle(ctx, wait, false) {
		state.mu.Lock()
		state.applying = false
		state.state, state.errorCode = previousState, previousError
		status = app.appUpdateStatusLocked(current)
		state.mu.Unlock()
		return status, appUpdateErrorBusy
	}
	app.addInfoLog("SYSTEM", fmt.Sprintf("event=app_update.state state=%s current=%s latest=%s", appUpdateStateDownloading, status.Current, status.Latest))
	go app.runAppUpdateApply()
	return app.appUpdateStatus(), ""
}

// appUpdateBusyUnsafe 报告是否有任务在进行；调用方须持有 app.mu。
// task 表示确有备份、迁移、还原、配对等任务；仅 occupied 为真时可能只是后台状态轮询的短暂占用。
func (app *application) appUpdateBusyUnsafe() (task, occupied bool) {
	task = len(app.backupInProgress) > 0 || len(app.sealingInProgress) > 0 || len(app.checkInProgress) > 0 || len(app.backupTransfers) > 0 ||
		len(app.pairingInProgress) > 0 || len(app.historyReviewInProgress) > 0 || len(app.liveMediaReaders) > 0 ||
		len(app.networkRegistrations) > 0 || len(app.connectionModeChanging) > 0 || app.connectionRecoveryActive
	for _, operation := range app.nativeOperations {
		task = task || operation.State == "running"
	}
	return task, task || app.appUpdateMutations > 0 || app.connectionBusyUnsafe()
}

// appUpdateWaitForIdle 等到没有任何任务占用为止；确有任务或等待超时返回 false。
// seal 为真时在确认空闲的同一次加锁里封口：此后到进程重启（或更新失败解除）之前，
// 新的设备任务和变更请求都会被拒绝，不会被重启打断。
func (app *application) appUpdateWaitForIdle(ctx context.Context, wait time.Duration, seal bool) bool {
	deadline := time.Now().Add(wait)
	for {
		app.mu.Lock()
		task, occupied := app.appUpdateBusyUnsafe()
		if !occupied && seal {
			app.appUpdateSealed = true
		}
		app.mu.Unlock()
		if !occupied {
			return true
		}
		if task || !time.Now().Before(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(appUpdateIdlePoll):
		}
	}
}

var errAppUpdating = errors.New("app update is being installed; retry later")

// appUpdateGateMiddleware 统计正在处理的变更请求，让更新等它们结束；封口后直接拒绝新的变更请求。
// 更新接口自身和退出登录不计入，否则更新会把自己算成占用。
func (app *application) appUpdateGateMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		readOnly := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
		if readOnly || r.URL.Path == "/logout" || strings.HasPrefix(r.URL.Path, "/api/app-update/") {
			next.ServeHTTP(w, r)
			return
		}
		app.mu.Lock()
		sealed := app.appUpdateSealed
		if !sealed {
			app.appUpdateMutations++
		}
		app.mu.Unlock()
		if sealed {
			writeError(w, http.StatusServiceUnavailable, i18n.AppUpdating)
			return
		}
		defer func() {
			app.mu.Lock()
			app.appUpdateMutations--
			app.mu.Unlock()
		}()
		next.ServeHTTP(w, r)
	})
}

func (app *application) setAppUpdateState(next string) {
	app.appUpdate.mu.Lock()
	app.appUpdate.state = next
	app.appUpdate.errorCode = ""
	app.appUpdate.mu.Unlock()
	app.addInfoLog("SYSTEM", fmt.Sprintf("event=app_update.state state=%s", next))
}

func (app *application) failAppUpdate(code, step string, err error) {
	app.mu.Lock()
	app.appUpdateSealed = false
	app.mu.Unlock()
	app.appUpdate.mu.Lock()
	app.appUpdate.applying = false
	app.appUpdate.state = appUpdateStateFailed
	app.appUpdate.errorCode = code
	app.appUpdate.mu.Unlock()
	app.addErrorLog("SYSTEM", fmt.Sprintf("event=app_update.state state=%s code=%s step=%s error=%v", appUpdateStateFailed, code, step, err))
}

// runAppUpdateApply 是热更新的后台流程：确认清单、下载、校验、切换文件、请求重启。
func (app *application) runAppUpdateApply() {
	ctx, cancel := context.WithTimeout(app.rootCtx, appUpdateApplyTimeout)
	defer cancel()
	state := &app.appUpdate
	state.mu.Lock()
	config := state.checkedConfig
	installWait := state.installIdleWait
	state.mu.Unlock()
	if installWait <= 0 {
		installWait = appUpdateInstallIdleWait
	}

	// 重新拉清单确认：界面看到的结果可能已经过期。
	checkCtx, cancelCheck := context.WithTimeout(ctx, appUpdateCheckTimeout)
	manifest, err := update.FetchManifest(checkCtx, config)
	cancelCheck()
	now := app.nowTime().UTC()
	state.mu.Lock()
	state.lastAttempt = now
	if err == nil {
		state.manifest = manifest
		state.checkedAt = now
	}
	state.mu.Unlock()
	if err != nil {
		app.failAppUpdate(appUpdateErrorCode(err), "manifest", err)
		return
	}
	current := app.appUpdateCurrentVersion()
	hot, hasHot := manifest.HotFor(update.ArchX8664, current)
	root, hasRoot := app.appUpdateRoot()
	if !manifest.Newer(current) || !hasHot || !hasRoot {
		app.failAppUpdate(appUpdateErrorPackageRequired, "manifest", fmt.Errorf("hot update from %q to %s is not offered", current, manifest.Version))
		return
	}

	directory, err := update.PrepareStaging(root)
	if err != nil {
		app.failAppUpdate(appUpdateErrorCode(err), "staging", err)
		return
	}
	archive := filepath.Join(directory, appUpdatePackageName)
	app.addInfoLog("SYSTEM", fmt.Sprintf("event=app_update.download version=%s url=%s size=%d", manifest.Version, hot.URL, hot.Size))
	if err := update.Download(ctx, config, hot, archive); err != nil {
		app.failAppUpdate(appUpdateErrorCode(err), "download", err)
		return
	}

	app.setAppUpdateState(appUpdateStateInstalling)
	staged, err := update.Stage(root, archive, manifest.Version)
	_ = os.Remove(archive)
	if err != nil {
		app.failAppUpdate(appUpdateErrorCode(err), "unpack", err)
		return
	}
	if staged.HasBinary() {
		// 只有正在运行的就是应用根目录里的主程序，替换后原地重启才会生效。
		if err := executableIsInstalledProgram(root); err != nil {
			staged.Discard()
			app.failAppUpdate(appUpdateErrorPackageRequired, "program", err)
			return
		}
	} else if err := validateWebUIResources(staged.WebUIDir()); err != nil {
		// 主程序不换时，新网页文件必须能被当前主程序加载，否则重启后起不来。
		staged.Discard()
		app.failAppUpdate(appUpdateErrorInvalid, "webui", err)
		return
	}
	// 下载期间可能有新任务开始；切换文件前再确认一次，并从这一刻起不再接纳新任务。
	if !app.appUpdateWaitForIdle(ctx, installWait, true) {
		staged.Discard()
		app.failAppUpdate(appUpdateErrorBusy, "install", errors.New("a device task is in progress"))
		return
	}
	replacedProgram, err := staged.Commit()
	if err != nil {
		staged.Discard()
		app.failAppUpdate(appUpdateErrorCode(err), "install", err)
		return
	}

	// applying 保持为真：重启前不再接受新的检测或更新。
	state.mu.Lock()
	state.state = appUpdateStateRestarting
	state.errorCode = ""
	state.mu.Unlock()
	app.addInfoLog("SYSTEM", fmt.Sprintf("event=app_update.state state=%s version=%s previous=%s program_replaced=%t", appUpdateStateRestarting, manifest.Version, current, replacedProgram))
	app.requestRestart()
}

// executableIsInstalledProgram 确认当前进程运行的就是 root/bin/iphonebackup。
func executableIsInstalledProgram(root string) error {
	if processExecutableErr != nil || processExecutablePath == "" {
		return fmt.Errorf("executable path unavailable: %v", processExecutableErr)
	}
	installed, err := os.Stat(filepath.Join(root, "bin", "iphonebackup"))
	if err != nil {
		return err
	}
	running, err := os.Stat(processExecutablePath)
	if err != nil {
		return err
	}
	if !os.SameFile(installed, running) {
		return fmt.Errorf("running program %s is not the installed program", processExecutablePath)
	}
	return nil
}

// validateWebUIResources 用与启动时相同的规则检查一个网页目录能否被当前主程序加载。
func validateWebUIResources(directory string) error {
	resources := os.DirFS(directory)
	if _, err := loadUICatalog(resources); err != nil {
		return err
	}
	translate := func(locale, key string, args ...any) string { return key }
	for _, name := range []string{"next.html", "login.html", "onboarding.html", "notifications.html"} {
		markup, err := fs.ReadFile(resources, name)
		if err != nil {
			return fmt.Errorf("read WebUI template %s: %w", name, err)
		}
		if _, err := template.New(name).Funcs(template.FuncMap{"contains": strings.Contains, "t": translate}).Parse(string(markup)); err != nil {
			return fmt.Errorf("parse WebUI template %s: %w", name, err)
		}
	}
	return nil
}
