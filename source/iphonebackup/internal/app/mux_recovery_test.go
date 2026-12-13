package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeNetmuxdRestartInvalidatesUSBAndWiFi(t *testing.T) {
	app := nativeTestApp(t)
	usb, wifi := usbDevice("NATIVE-USB"), networkDevice("NATIVE-WIFI")
	for _, d := range []*device{usb, wifi} {
		d.IsOnline = true
		app.devices[d.UDID] = d
		app.configs[d.UDID] = app.defaultBackupConfig(d.UDID, d.UDID)
		// 只有已登记的设备才保留在线观测并允许操作。
		app.configs[d.UDID].RegistrationState = registrationRegistered
	}
	app.cmdRunner = func(_ context.Context, _ string, args, env []string) ([]byte, error) {
		if envGet(env, "USBMUXD_SOCKET_ADDRESS") != "UNIX:"+app.paths.WiFiMuxSocket {
			t.Error("command escaped unified mux")
		}
		if argsHas(args, "-l") {
			if argsHas(args, "-n") {
				return []byte("NATIVE-WIFI (Network)\n"), nil
			}
			return []byte("NATIVE-USB\n"), nil
		}
		return []byte("recovered"), nil
	}
	app.muxProcFactory = func(ctx context.Context, _ string, _ ...string) muxProcess { return &fakeMuxProc{ctx: ctx} }
	if err := app.StartUSBMuxD(); err != nil {
		t.Fatal(err)
	}
	defer app.StopUSBMuxD()
	if err := app.StartNetmuxd(); err != nil {
		t.Fatal(err)
	}
	defer app.StopNetmuxd()
	waitFor(t, func() bool {
		app.mu.RLock()
		defer app.mu.RUnlock()
		return app.connectionServices[0].generation >= 2 && app.connectionServices[1].generation >= 1
	}, time.Second)
	app.scanConnections(app.rootCtx)
	publish := app.pairingStatePublisher(cloneDevice(usb))
	oldEpoch := app.connectionEpoch(usb)
	app.mu.Lock()
	oldUSB := app.connectionServices[connectionUSB].scan
	for _, d := range []*device{usb, wifi} {
		app.devicePresenceMissingSince[d.UDID] = time.Now().Add(-time.Hour)
		app.deviceOfflineSince[d.UDID] = time.Now().Add(-time.Hour)
	}
	app.mu.Unlock()
	app.StopNetmuxd()
	if app.connectionEpoch(usb) <= oldEpoch {
		t.Fatal("USB epoch did not change when its mux exited")
	}
	app.mu.RLock()
	for _, d := range []*device{usb, wifi} {
		if !app.devices[d.UDID].PresenceUnknown || !app.devices[d.UDID].IsOnline {
			t.Error("mux exit must preserve last online state but invalidate presence")
		}
		if !errors.Is(app.connectionAdmissionUnsafe(d), errConnectionUnavailable) {
			t.Error("dead unified mux still admitted device work")
		}
		if !app.deviceOfflineSince[d.UDID].IsZero() || !app.devicePresenceMissingSince[d.UDID].IsZero() {
			t.Error("mux exit retained stale absence evidence")
		}
	}
	_, _, valid := app.connectionListsUnsafe()
	status := app.connectionServicesUnsafe()
	app.mu.RUnlock()
	if valid != [2]bool{} || status[0].Health == "healthy" || status[1].Health == "healthy" {
		t.Fatal("dead mux left a healthy transport")
	}
	if _, err := app.runIdeviceCmd(app.rootCtx, cmdKindShort, usb, cmdIdeviceInfo); !errors.Is(err, errConnectionUnavailable) {
		t.Fatalf("USB command admitted while mux was down: %v", err)
	}
	// 陈旧 USB 查询即使晚到也不能恢复在线证据。
	oldUSB.sequence += 100
	app.publishConnectionScan(connectionUSB, oldUSB)
	if !app.devices[usb.UDID].PresenceUnknown {
		t.Fatal("old USB scan republished after mux exit")
	}
	app.RestartNetmuxd()
	app.scanConnections(app.rootCtx)
	for _, d := range []*device{usb, wifi} {
		app.mu.RLock()
		current := cloneDevice(app.devices[d.UDID])
		admissionErr := app.connectionAdmissionUnsafe(current)
		app.mu.RUnlock()
		if current.PresenceUnknown || !current.IsOnline || admissionErr != nil {
			t.Fatalf("fresh mux observation did not restore device: %+v %v", current, admissionErr)
		}
		out, err := app.runIdeviceCmd(app.rootCtx, cmdKindShort, current, cmdIdeviceInfo)
		if err != nil || string(out) != "recovered" {
			t.Fatalf("device command did not recover: %q %v", out, err)
		}
	}
	if publish(usb.UDID, pairingStateFailed, "old-process", "stale result") {
		t.Fatal("old USB pairing result published after fresh observations restored presence")
	}
	if !app.pairingStatePublisher(usb)(usb.UDID, pairingStatePaired, "", "") {
		t.Fatal("new USB pairing result rejected")
	}
}

func TestNativeConnectionEpochTracksProcessesNotScans(t *testing.T) {
	app := nativeTestApp(t)
	d := usbDevice("NATIVE-USB")
	d.IsOnline = true
	app.devices[d.UDID] = d
	app.configs[d.UDID] = app.defaultBackupConfig(d.UDID, d.UDID)
	app.configs[d.UDID].RegistrationState = registrationRegistered
	app.connectionProcessStarted(connectionUSB)
	app.connectionProcessStarted(connectionWiFi)
	app.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
		if argsHas(args, "-n") {
			return nil, nil
		}
		return []byte("NATIVE-USB\n"), nil
	}
	app.scanConnections(app.rootCtx)
	epoch := app.connectionEpoch(d)
	publish := app.pairingStatePublisher(cloneDevice(d))
	app.scanConnections(app.rootCtx)
	if app.connectionEpoch(d) != epoch || !publish(d.UDID, pairingStatePaired, "", "") {
		t.Fatal("normal health scan invalidated an in-flight native validation")
	}
	app.connectionProcessStarted(connectionUSB)
	if app.connectionEpoch(networkDevice("NATIVE-WIFI")) <= epoch {
		t.Fatal("native epoch is not shared across physical process starts")
	}
}

func TestNativeRecoveryRepairsMuxDependencyBeforeUSB(t *testing.T) {
	app := nativeTestApp(t)
	now := app.nowTime()
	for target := range app.connectionServices {
		s := &app.connectionServices[target]
		s.failures = 3
		s.code = "query_failed"
		s.scan = connectionScan{sequence: 1, err: errConnectionUnavailable}
	}
	targets := app.dueConnectionRecovery(now)
	if len(targets) != 1 || targets[0] != connectionWiFi {
		t.Fatalf("USB must not consume recovery attempts for a failed mux dependency: %v", targets)
	}
	if err := app.reserveConnectionRecovery([]int{connectionUSB}, false); !errors.Is(err, errConnectionUnavailable) {
		if err == nil {
			app.connectionRecoveryWorkers.Done()
		}
		t.Fatalf("stale USB recovery ignored dependency: %v", err)
	}
	app.connectionServices[connectionWiFi].scan.err = nil
	app.connectionServices[connectionWiFi].failures = 0
	targets = app.dueConnectionRecovery(now)
	if len(targets) != 1 || targets[0] != connectionUSB {
		t.Fatalf("private USB supervisor lost independent recovery after mux recovered: %v", targets)
	}
}

func TestNativeUSBScanInFlightDiscardedOnNetmuxdStart(t *testing.T) {
	app := nativeTestApp(t)
	started, finish := make(chan struct{}), make(chan struct{})
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		close(started)
		<-finish
		return []byte("NATIVE-USB\n"), nil
	}
	done := make(chan connectionScan, 1)
	go func() { done <- app.scanConnection(app.rootCtx, connectionUSB, false) }()
	<-started
	app.connectionProcessStarted(connectionWiFi)
	close(finish)
	result := <-done
	if !errors.Is(result.err, errConnectionUnavailable) || len(result.devices) != 0 || app.connectionServices[connectionUSB].scan.sequence != 0 {
		t.Fatalf("old USB query survived netmuxd start: %+v", result)
	}
}

func TestConnectionManualRestartRejectsActiveTasks(t *testing.T) {
	for _, task := range []string{"backup", "precheck", "registration"} {
		t.Run(task, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			app := newApplicationWithRuntime(ctx, defaultRuntimeConfig())
			app.muxProcFactory = func(ctx context.Context, _ string, _ ...string) muxProcess { return &fakeMuxProc{ctx: ctx} }
			app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) { return nil, nil }
			switch task {
			case "backup":
				app.backupInProgress["PHONE"] = true
			case "precheck":
				app.checkInProgress["PHONE"] = true
			case "registration":
				app.networkRegistrations = map[string]bool{"PHONE": true}
			}
			w := httptest.NewRecorder()
			app.handleRestartUSBMuxD(w, httptest.NewRequest(http.MethodPost, "/api/restart-usbmuxd", nil))
			if w.Code != http.StatusConflict {
				t.Errorf("任务执行期间重启应返回 409，实际 %d", w.Code)
			}
		})
	}
}

func TestConnectionTaskAndRecoveryAdmissionAreAtomic(t *testing.T) {
	for i := 0; i < 100; i++ {
		app := newApplication()
		start := make(chan struct{})
		taskDone, recoveryDone := make(chan bool, 1), make(chan bool, 1)
		releaseTask := make(chan struct{})
		go func() {
			<-start
			release, err := app.beginConnectionTask(nil)
			taskDone <- err == nil
			if err == nil {
				<-releaseTask
				release()
			}
		}()
		go func() { <-start; recoveryDone <- app.reserveConnectionRecovery([]int{connectionUSB}, true) == nil }()
		close(start)
		task, recovery := <-taskDone, <-recoveryDone
		if task && recovery {
			t.Fatal("新任务和重启不能同时取得准入")
		}
		close(releaseTask)
		if recovery {
			app.mu.Lock()
			app.connectionRecoveryActive = false
			app.mu.Unlock()
			app.connectionRecoveryWorkers.Done()
		}
	}
}

func TestConnectionPendingRecoveryDrainsExistingTask(t *testing.T) {
	app := newApplication()
	app.connectionServices[0].failures = 3
	app.connectionServices[0].code = "query_failed"
	release, err := app.beginConnectionTask(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.reserveConnectionRecovery([]int{0}, false); err == nil {
		t.Fatal("任务占用时不能重启")
	}
	if _, err := app.beginConnectionTask(nil); err == nil {
		t.Fatal("待恢复时不能继续接纳普通任务")
	}
	commandRelease, err := app.beginConnectionCommand()
	if err != nil {
		t.Fatal("现有任务必须能继续执行收尾命令")
	}
	commandRelease()
	release()
	release()
	if err := app.reserveConnectionRecovery([]int{0}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := app.beginConnectionCommand(); err == nil {
		t.Fatal("重启独占期间不能进入设备命令")
	}
	app.connectionRecoveryWorkers.Done()
}

func TestConnectionOldPairingResultCannotOverwriteNewProcess(t *testing.T) {
	app := newApplication()
	d := &device{UDID: "PHONE", Connection: connectionTypeDesc(connectTypeUSB), IsOnline: true}
	app.devices[d.UDID] = d
	publish := app.pairingStatePublisher(d)
	app.connectionProcessStarted(0)
	app.setPairingState(d.UDID, pairingStatePaired, "", "")
	publish(d.UDID, pairingStateFailed, "pair_failed", "old error")
	if app.deviceOperationStates[d.UDID].PairingState != pairingStatePaired {
		t.Fatal("旧配对结果覆盖新状态")
	}
}

func TestConnectionPairingKeepsOldErrorUntilValidation(t *testing.T) {
	app := newApplication()
	d := &device{UDID: "PHONE", IsOnline: true, Connection: connectionTypeDesc(connectTypeUSB)}
	app.devices[d.UDID] = d
	// 只有已登记的设备才做配对校验。
	app.configs[d.UDID] = &backupConfig{UDID: d.UDID, RegistrationState: registrationRegistered}
	app.deviceOperationStates[d.UDID] = deviceOperationState{PairingState: pairingStateFailed, PairingErrorCode: "old_error", PairingError: "旧错误"}
	app.setPairingState(d.UDID, pairingStateChecking, "", "")
	if app.deviceOperationStates[d.UDID].PairingErrorCode != "old_error" {
		t.Error("接纳配对请求不能提前清除旧错误")
	}
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		if app.deviceOperationStates[d.UDID].PairingErrorCode != "old_error" {
			t.Error("验证返回成功之前必须保留旧错误")
		}
		return nil, nil
	}
	app.pairDevice(d)
	if state := app.deviceOperationStates[d.UDID]; state.PairingState != pairingStatePaired || state.PairingErrorCode != "" {
		t.Fatal("成功验证后应清除旧错误")
	}
}

func TestConnectionPairingSuccessRequiresValidate(t *testing.T) {
	for _, retry := range []bool{false, true} {
		for _, alreadyPaired := range []bool{false, true} {
			app := newApplication()
			d := &device{UDID: "PHONE", IsOnline: true, Connection: connectionTypeDesc(connectTypeUSB)}
			app.devices[d.UDID] = d
			app.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
				if args[len(args)-1] == "validate" {
					return nil, errors.New("validation unavailable")
				}
				if alreadyPaired {
					return []byte("already paired"), errors.New("exit status 1")
				}
				return nil, nil
			}
			if retry {
				app.retryPairAfterTrustWithSchedule(d.UDID, time.Millisecond, 1)
			} else {
				app.pairDevice(d)
			}
			if app.deviceOperationStates[d.UDID].PairingState == pairingStatePaired {
				t.Fatalf("配对命令输出不能替代真实 validate 成功: retry=%v already=%v", retry, alreadyPaired)
			}
		}
	}
}

func TestConnectionRecoveryRequiresNewProcessProtocolSuccess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app := newApplicationWithRuntime(ctx, defaultRuntimeConfig())
	started := make(chan struct{})
	app.muxProcFactory = func(ctx context.Context, _ string, _ ...string) muxProcess { return &fakeMuxProc{ctx: ctx} }
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) { return nil, nil }
	if err := app.reserveConnectionRecovery([]int{0}, true); err != nil {
		t.Fatal(err)
	}
	go func() {
		defer close(started)
		if err := app.executeConnectionRecovery(ctx, []int{0}, true); err != nil {
			t.Error(err)
		}
	}()
	<-started
	app.mu.RLock()
	s := app.connectionServices[0]
	app.mu.RUnlock()
	app.StopUSBMuxD()
	if s.scan.generation != s.generation || s.generation == 0 || s.health != "healthy" {
		t.Fatalf("必须验证新进程，实际 %+v", s)
	}
}

func TestConnectionSchedulerDiscardsDetailsFromOldProcess(t *testing.T) {
	app := newApplication()
	d := &device{UDID: "PHONE", Name: "Old", Connection: connectionTypeDesc(connectTypeUSB), IsOnline: true}
	app.devices[d.UDID] = cloneDevice(d)
	// 只有已登记的设备才读取明细。
	app.configs[d.UDID] = &backupConfig{UDID: d.UDID, RegistrationState: registrationRegistered}
	first := true
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		if first {
			first = false
			app.connectionProcessStarted(0)
			app.mu.Lock()
			app.devices[d.UDID].Name = "Fresh"
			app.mu.Unlock()
		}
		return []byte("Stale"), nil
	}
	result := app.updateDeviceStatusForBackup(cloneDevice(d), deviceStatus{UDID: d.UDID, Connection: d.Connection, IsOnline: true})
	if app.devices[d.UDID].Name != "Fresh" || result != nil {
		t.Fatal("换代后的预检必须丢弃旧明细并延期备份")
	}
}

func TestConnectionRecoveryRechecksEligibilityAfterProcessChange(t *testing.T) {
	app := newApplication()
	app.connectionServices[0].failures = 3
	app.connectionServices[0].code = "query_failed"
	targets := app.dueConnectionRecovery(nowBeijing())
	app.connectionProcessStarted(0)
	if err := app.reserveConnectionRecovery(targets, false); err == nil {
		app.connectionRecoveryWorkers.Done()
		t.Fatal("发现故障后进程已换代，不能继续重启新进程")
	}
}

func TestConnectionWiFiRecoveryRegistersBeforePairing(t *testing.T) {
	app := newApplication()
	app.paths.ConfigsRoot = t.TempDir()
	app.configStore = newBackupConfigStore(filepath.Join(app.paths.ConfigsRoot, "backup.json"), []string{t.TempDir()})
	app.devices["PHONE"] = &device{UDID: "PHONE", Name: "Phone", Connection: connectionTypeDesc(connectTypeNetwork), IsOnline: false}
	app.configs["PHONE"] = app.defaultBackupConfig("PHONE", "Phone")
	app.configs["PHONE"].RegistrationState = registrationRegistered
	app.configs["PHONE"].NetworkAddress = "192.0.2.11"
	app.deviceOperationStates["PHONE"] = deviceOperationState{PairingState: pairingStateFailed, PairingErrorCode: "pair_failed", BackupState: backupStateFailed, BackupErrorCode: "backup_failed"}
	app.reachProbe = func(string) (bool, string) { return true, "" }
	var registered atomic.Bool
	var validated atomic.Bool
	app.cmdRunner = func(_ context.Context, name string, args, env []string) ([]byte, error) {
		if name == cmdAddDevice {
			registered.Store(true)
			return []byte("Success"), nil
		}
		if name == cmdIdeviceID && envHas(env, "USBMUXD_SOCKET_ADDRESS") && registered.Load() {
			return []byte("PHONE (Network)\n"), nil
		}
		if name == cmdIdevicePair {
			if !registered.Load() {
				t.Error("注册前不能验证配对")
			}
			validated.Store(true)
		}
		return nil, nil
	}
	app.connectionRefreshPending = true
	app.refreshRecoveredConnections()
	if !validated.Load() || app.deviceOperationStates["PHONE"].PairingState != pairingStatePaired {
		t.Fatal("恢复后必须自动注册并完成配对验证")
	}
	if !app.connectionRefreshPending {
		t.Fatal("注册发生在刷新期间，必须保留后续枚举请求以排除旧查询")
	}
	app.refreshRecoveredConnections()
	if app.connectionRefreshPending {
		t.Fatal("已注册设备不能不断新增刷新请求")
	}
	if app.deviceOperationStates["PHONE"].BackupState != backupStateFailed {
		t.Fatal("连接恢复不能清除或重跑失败备份")
	}
}

func TestConnectionConcurrentRegistrationKeepsPairingRefresh(t *testing.T) {
	for _, duringRefresh := range []bool{false, true} {
		name := "注册晚于刷新"
		if duringRefresh {
			name = "注册与刷新收尾重叠"
		}
		t.Run(name, func(t *testing.T) {
			app := newApplication()
			app.paths.ConfigsRoot = t.TempDir()
			app.configStore = newBackupConfigStore(filepath.Join(app.paths.ConfigsRoot, "backup.json"), []string{t.TempDir()})
			for _, udid := range []string{"PHONE", "USB"} {
				app.devices[udid] = &device{UDID: udid, Name: udid, Connection: connectionTypeDesc(connectTypeUSB)}
				app.configs[udid] = app.defaultBackupConfig(udid, udid)
				app.configs[udid].RegistrationState = registrationRegistered
			}
			app.configs["PHONE"].NetworkAddress = "192.0.2.11"
			app.devices["PHONE"].Connection = connectionTypeDesc(connectTypeNetwork)
			app.deviceOperationStates["PHONE"] = deviceOperationState{PairingState: pairingStateFailed, PairingErrorCode: "pair_failed"}
			app.reachProbe = func(string) (bool, string) { return true, "" }
			started, finish := make(chan struct{}), make(chan struct{})
			pairStarted, finishPair := make(chan struct{}), make(chan struct{})
			var registered, pairBlocked atomic.Bool
			app.cmdRunner = func(_ context.Context, bin string, args, env []string) ([]byte, error) {
				if bin == cmdAddDevice {
					close(started)
					<-finish
					registered.Store(true)
					return []byte("Success"), nil
				}
				if bin == cmdIdeviceID {
					if !envHas(env, "USBMUXD_SOCKET_ADDRESS") {
						return []byte("USB\n"), nil
					}
					if registered.Load() {
						return []byte("PHONE (Network)\n"), nil
					}
				}
				if bin == cmdIdevicePair && duringRefresh && pairBlocked.CompareAndSwap(false, true) {
					close(pairStarted)
					<-finishPair
				}
				return nil, nil
			}
			registrationDone := make(chan error, 1)
			go func() { registrationDone <- app.callAddDevice("PHONE", "192.0.2.11") }()
			<-started
			app.mu.Lock()
			app.connectionRefreshPending = true
			app.mu.Unlock()
			refreshDone := make(chan struct{})
			go func() { app.refreshRecoveredConnections(); close(refreshDone) }()
			if duringRefresh {
				<-pairStarted
			} else {
				<-refreshDone
			}
			close(finish)
			if err := <-registrationDone; err != nil {
				t.Fatal(err)
			}
			if duringRefresh {
				close(finishPair)
				<-refreshDone
			}
			if !app.connectionRefreshPending {
				t.Fatal("并发注册完成后必须保留一次配对刷新，不能被旧刷新清除")
			}
			app.refreshRecoveredConnections()
			if app.connectionRefreshPending || app.deviceOperationStates["PHONE"].PairingState != pairingStatePaired {
				t.Fatal("后续刷新必须清除旧配对错误并完成请求")
			}
		})
	}
}

func TestConnectionFailedVerificationBacksOffAndReleasesAdmission(t *testing.T) {
	app := newApplication()
	app.connectionServices[0].failures = 3
	app.connectionServices[0].code = "query_failed"
	app.muxProcFactory = func(ctx context.Context, _ string, _ ...string) muxProcess { return &fakeMuxProc{ctx: ctx} }
	app.cmdRunner = func(ctx context.Context, _ string, _, _ []string) ([]byte, error) {
		return nil, errors.New("protocol stuck")
	}
	if err := app.reserveConnectionRecovery([]int{0}, false); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := app.executeConnectionRecovery(ctx, []int{0}, false)
	app.StopUSBMuxD()
	if err == nil {
		t.Fatal("进程启动不能代表恢复成功")
	}
	if app.connectionRecoveryActive || app.connectionServices[0].phase != "backoff" || len(app.connectionServices[0].attempts) != 1 {
		t.Fatal("失败必须释放占用、记录一次尝试并退避")
	}
	if len(app.dueConnectionRecovery(nowBeijing())) != 0 {
		t.Fatal("验证失败后不能立刻再次重启")
	}
}

func TestConnectionSharedBackendHasOnePhysicalRecovery(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.WiFiBackend = wifiBackendUSBMuxd2
	app := newApplicationWithRuntime(context.Background(), cfg)
	var starts atomic.Int32
	app.muxProcFactory = func(ctx context.Context, name string, _ ...string) muxProcess {
		if name != cmdUSBMuxd {
			t.Errorf("不应启动 netmuxd")
		}
		starts.Add(1)
		return &fakeMuxProc{ctx: ctx}
	}
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) { return nil, nil }
	targets := app.connectionTargets()
	if err := app.reserveConnectionRecovery(targets, true); err != nil {
		t.Fatal(err)
	}
	if err := app.executeConnectionRecovery(app.rootCtx, targets, true); err != nil {
		t.Fatal(err)
	}
	app.StopUSBMuxD()
	if starts.Load() != 1 {
		t.Fatalf("共享服务应只恢复一次，实际 %d", starts.Load())
	}
}
