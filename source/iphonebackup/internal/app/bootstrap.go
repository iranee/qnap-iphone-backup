package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"iphonebackup/internal/buildinfo"
	"iphonebackup/internal/persistence"
)

// loadConfigs 加载配置
func (app *application) loadConfigs() error {
	// 创建必要的目录
	if err := persistence.EnsurePrivateDirectory(app.paths.ConfigsRoot); err != nil {
		return err
	}
	root, err := filepath.EvalSymlinks(app.paths.ConfigsRoot)
	if err == nil {
		root, err = filepath.Abs(root)
	}
	if err == nil {
		ctx := app.rootCtx
		if ctx == nil {
			ctx = context.Background()
		}
		err = recoverBackupTransferJournals(ctx, root, filepath.Base(app.configStore.path))
	}
	if err != nil {
		return errors.Join(errBackupTransferCommitUncertain, fmt.Errorf("recover backup transfers before configuration: %w", err))
	}
	if app.runtimeConfig.ShareConfigFile != "" {
		root, relative, _, err := app.openDirectoryRoot(app.paths.BackupsRoot)
		if err != nil {
			return err
		}
		err = root.MkdirAll(relative, 0755)
		root.Close()
		if err != nil {
			return err
		}
	} else if err := os.MkdirAll(app.paths.BackupsRoot, 0755); err != nil {
		return err
	}
	configs, err := app.configStore.Load()
	if err != nil {
		return err
	}
	// LastBackup is written only after successful runBackupCommand in backup.go;
	// the public config merge cannot set it. Plists/names/models are not evidence.
	migrated := false
	for udid, cfg := range configs {
		if cfg.RegistrationState == "" && !cfg.LastBackup.IsZero() && cfg.RemovedAt == nil {
			cfg.RegistrationState = registrationRegistered
			configs[udid], migrated = cfg, true
		}
	}
	if migrated {
		if err := app.configStore.Replace(configs); err != nil {
			return fmt.Errorf("persist device registration migration: %w", err)
		}
	}
	manualLevels := app.readManualBattery()
	app.mu.Lock()
	defer app.mu.Unlock()
	app.manualMinBatteryLevels = manualLevels
	app.configs = make(map[string]*backupConfig, len(configs))
	for udid, cfg := range configs {
		cfgCopy := cfg
		app.configs[udid] = &cfgCopy
	}
	return nil
}

// saveConfigs 保存配置
func (app *application) saveConfigs() error {
	app.configPersistMu.Lock()
	defer app.configPersistMu.Unlock()
	app.mu.RLock()
	configs := app.backupConfigsSnapshotUnsafe()
	app.mu.RUnlock()
	return app.configStore.Replace(configs)
}

// Run loads the runtime configuration and runs the application until ctx is
// cancelled or the HTTP server exits.
func Run(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	cfg, err := loadRuntimeConfig(os.Getenv)
	if err != nil {
		return newRuntimeConfigExitError(err)
	}
	cfg, err = prepareStorage(ctx, cfg)
	if err != nil {
		return newApplicationExitError(err)
	}
	if err := run(ctx, cfg); err != nil {
		return newApplicationExitError(err)
	}
	return nil
}

type exitError struct {
	prefix string
	err    error
}

func (e *exitError) Error() string { return e.prefix + e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func newRuntimeConfigExitError(err error) error {
	return &exitError{prefix: "event=config.invalid Invalid runtime configuration: ", err: err}
}

func newApplicationExitError(err error) error {
	return &exitError{prefix: "event=application.failed Application failed: ", err: err}
}

// 进程启动时就记下可执行文件路径：主程序被在线更新覆盖之后再取，拿到的是旧文件的路径。
var processExecutablePath, processExecutableErr = os.Executable()

// execProcess 用新映像原地替换当前进程；测试替换它来断言调用参数。
var execProcess = syscall.Exec

func run(ctx context.Context, cfg runtimeConfig) error {
	app := newApplicationWithRuntime(ctx, cfg)
	return runWithRestart(ctx, app, app.run)
}

// runWithRestart 运行 serve；运行期间 app.requestRestart 会让它优雅停机，停机后原地重启进程。
func runWithRestart(ctx context.Context, app *application, serve func(context.Context) error) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	app.requestRestart = func() {
		app.restartPending.Store(true)
		cancel()
	}
	err := serve(runCtx)
	// 外部要求停止（ctx 已取消）时服从停止，不再重启。
	if !app.restartPending.Load() || ctx.Err() != nil {
		return err
	}
	// 文件已经换好；即使停机收尾报了超时之类的错误，也照样原地重启。
	if err != nil {
		log.Printf("event=application.restart_shutdown_incomplete error=%v", err)
	}
	return restartProcess()
}

func restartProcess() error {
	if processExecutableErr != nil || processExecutablePath == "" {
		return fmt.Errorf("restart application: executable path unavailable: %v", processExecutableErr)
	}
	log.Printf("event=application.restarting executable=%q", processExecutablePath)
	if err := execProcess(processExecutablePath, os.Args, os.Environ()); err != nil {
		return fmt.Errorf("restart application: exec %s: %w", processExecutablePath, err)
	}
	return nil
}

func (app *application) run(parent context.Context) error {
	if err := parent.Err(); err != nil {
		return err
	}

	ctx, cancelWorkers := context.WithCancel(parent)
	defer cancelWorkers()
	app.rootCtx = ctx
	app.mu.Lock()
	app.startupState = "initializing"
	app.mu.Unlock()
	cfg := app.runtimeConfig
	if err := app.loadWebUI(); err != nil {
		return err
	}
	addr := cfg.ServerAddress()
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	closeLog, err := app.setupRuntimeLogging()
	if err != nil {
		return err
	}
	defer closeLog()
	initLogLevel()
	paths := applyRuntimeConfig(cfg)

	if err := app.initializeSecurity(); err != nil {
		return err
	}
	app.notificationConfigStore = newNotificationConfigStore(paths.NotificationConfigFile, app.secretStore)

	// 初始化通知管理器
	notificationManager, err := initNotificationManagerFromStore(app.notificationConfigStore, cfg.WebhookAllowCIDRs, app.nowTime)
	if err != nil {
		log.Printf("event=notification.init_failed error=%v", err)
		// 创建一个空的通知管理器，但禁用通知功能
		notificationManager = newNotificationManager(app.nowTime)
		notificationManager.Disable()
	}
	// Publication applies the instance preference loaded by the constructor;
	// the legacy notification language is never authoritative, including fallback.
	app.replaceNotificationManager(notificationManager)
	// 先发布事件总线，再启动任何可能广播状态的后台任务。
	app.hub = newEventHub()

	// 加载配置
	if err := app.loadConfigs(); err != nil {
		log.Printf("event=config.load_failed error=%v", err)
		if errors.Is(err, errBackupTransferCommitUncertain) {
			app.notificationManagerSnapshot().Close()
			return fmt.Errorf("recover backup transfer configuration: %w", err)
		}
		if cfg.ShareConfigFile != "" {
			app.notificationManagerSnapshot().Close()
			return fmt.Errorf("load shared-directory backup configuration: %w", err)
		}
	}

	jobs, err := openBackupJobStore(app.paths.BackupJobsDir, app.nowTime, defaultBackupJobLimits(), app.broadcastStatus)
	if err != nil {
		app.addErrorLog("SYSTEM", fmt.Sprintf("event=backup.records_unavailable error=%v", err))
	} else {
		app.mu.Lock()
		app.backupJobRecords = jobs
		app.mu.Unlock()
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = jobs.close(ctx)
		}()
	}

	server := newHTTPServer(addr, app.setupRoutes())
	serverErr := make(chan error, 1)
	go func() {
		err := server.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serverErr <- err
		cancelWorkers()
	}()
	defer server.Close()
	if cfg.StorageConfigFile != "" {
		fmt.Fprintf(os.Stdout, "event=server.started version=%s address=%s runtime_log=%s\n", buildinfo.Version, addr, filepath.Join(filepath.Dir(cfg.BackupsRoot), "logs", "runtime"))
	}
	log.Printf("event=server.started iPhoneBackup version=%s description=%s address=%s", buildinfo.Version, buildinfo.Description, addr)
	log.Printf("event=build.date date=%s", buildinfo.BuildDate)

	historyErr := app.recoverBackupStorage(ctx)
	if historyErr != nil {
		app.addErrorLog("SYSTEM", fmt.Sprintf("event=backup.storage_initialization_failed error=%v", historyErr))
	} else {
		// 启动恢复时由底层直接发布完成的历史点，补写对应任务记录与最近备份时间（只前进不后退）。
		app.backfillStartupRecoveredPoints()
	}
	defer func() {
		if app.backupStorage != nil {
			_ = app.backupStorage.close()
		}
	}()
	defer app.closeHistoryHTTP()

	// 启动 usbmuxd（USB 设备）
	if err := app.StartUSBMuxD(); err != nil {
		log.Printf("event=usb.start_failed error=%v", err)
	}

	// 启动 netmuxd（Wi-Fi 设备）
	if err := app.StartNetmuxd(); err != nil {
		log.Printf("event=network.netmuxd_start_failed error=%v", err)
	} else {
		// netmuxd 启动后重放 add_device（异步，不阻塞启动流程）
		go app.replayAddDevice()
	}

	// 初始刷新设备列表
	if err := app.RefreshDevices(); err != nil {
		log.Printf("event=device.initial_refresh_failed error=%v", err)
	}

	// 每条退出路径均先取消 worker，避免 HTTP 意外退出后后台再次重启进程。
	var workers sync.WaitGroup
	startWorker := func(work func(context.Context)) { workers.Add(1); go func() { defer workers.Done(); work(ctx) }() }
	defer func() {
		cancelWorkers()
		app.mu.Lock()
		app.connectionClosed = true
		app.mu.Unlock()
		app.closeBackupIndex()
		workers.Wait()
		// 前台与后台的整理保存、丢弃收尾都在根上下文取消后尽快停在可续做的位置，等它们退出再关存储。
		app.sealingWorkers.Wait()
		app.restoreSubmitMu.Lock()
		app.restoreWorkers.Wait()
		app.restoreSubmitMu.Unlock()
		app.connectionRecoveryWorkers.Wait()
		app.StopNetmuxd()
		app.StopUSBMuxD()
	}()
	app.mu.Lock()
	app.startupState = "ready"
	if historyErr != nil {
		app.startupState = "degraded"
	}
	app.mu.Unlock()
	app.broadcastStatus()
	if historyErr == nil {
		startWorker(app.autoBackupScheduler)
		startWorker(app.historySealingResumeLoop)
	}

	// 启动 SSE 事件总线 + 中央状态轮询（实时推送设备状态给浏览器）
	startWorker(app.statusPoller)
	startWorker(app.networkRecoveryLoop)
	startWorker(app.connectionRecoveryLoop)

	select {
	case err := <-serverErr:
		cancelWorkers()
		app.notificationManagerSnapshot().Close()
		return err
	case <-parent.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		shutdownErr := server.Shutdown(shutdownCtx)
		app.notificationManagerSnapshot().Close()
		if shutdownErr != nil {
			return fmt.Errorf("shut down HTTP server: %w", shutdownErr)
		}
		return nil
	}
}

// initializeSecurity 完成持久化与校验后才允许启动外部服务。
func (app *application) initializeSecurity() error {
	cfg, paths := app.runtimeConfig, app.paths
	store, err := initSecretStore(cfg, paths)
	if err != nil {
		return fmt.Errorf("initialize encrypted storage: %w", err)
	}
	auth, generatedPassword, err := newAuthManager(cfg, paths)
	if err != nil {
		return fmt.Errorf("initialize administrator authentication: %w", err)
	}
	csrf, err := newCSRFManager(paths.CSRFSecretFile)
	if err != nil {
		return fmt.Errorf("initialize CSRF protection: %w", err)
	}
	if cfg.AuthEnabled {
		sessionsFile := paths.AuthSessionsFile
		if auth.accountMode() {
			// 跟账户文件放在一起：选完存储位置、换到正式数据目录后，已登录的浏览器不用再登录一次。
			sessionsFile = auth.account.sessionsFile()
		}
		if err := auth.loadRememberedSessions(sessionsFile, time.Now()); err != nil {
			log.Printf("event=auth.remembered_sessions_ignored error=%v", err)
		}
	}
	app.authManager, app.csrfManager, app.secretStore = auth, csrf, store
	if !cfg.AuthEnabled {
		log.Printf("event=auth.disabled WARN: Administrator authentication is disabled; enable IPHONEBACKUP_AUTH_ENABLED=true for NAS deployments")
	} else if auth.accountMode() {
		if auth.Enabled() {
			log.Printf("event=auth.enabled Using the account created in the web page")
		} else {
			log.Printf("event=auth.account_off No account yet; the web page opens without sign-in until a username and password are created in its settings")
		}
	} else if generatedPassword != "" {
		log.Printf("event=auth.password_generated Initial administrator password (shown once): password=%s; saved to %s", generatedPassword, paths.AdminPasswordFile)
	} else if cfg.AdminPasswordFile != "" {
		log.Printf("event=auth.enabled Administrator password source=%s", cfg.AdminPasswordFile)
	} else if _, err := os.Lstat(paths.AdminPasswordFile); err == nil {
		log.Printf("event=auth.enabled Administrator password file=%s", paths.AdminPasswordFile)
	} else {
		log.Printf("event=auth.enabled Using existing password digest; no replacement password generated")
	}
	return nil
}

// backupConfigsSnapshotUnsafe 调用者必须持有 app.mu。
func (app *application) backupConfigsSnapshotUnsafe() map[string]backupConfig {
	configs := make(map[string]backupConfig, len(app.configs))
	for udid, cfg := range app.configs {
		if cfg != nil {
			candidate := *cfg
			app.overlayBackupHoldUnsafe(&candidate)
			configs[udid] = candidate
		}
	}
	return configs
}
