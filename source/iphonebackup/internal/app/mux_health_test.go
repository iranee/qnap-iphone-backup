package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"iphonebackup/internal/i18n"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Every external boundary in these preference tests is synthetic.
func connectionModeTestApp(t *testing.T) *application {
	t.Helper()
	a := newConfigPersistenceTestApp(t)
	a.runtimeConfig.WiFiBackend = wifiBackendNative
	a.startupState = "ready"
	for _, id := range []string{"MODE-A", "MODE-B"} {
		a.configs[id] = a.defaultBackupConfig(id, id)
		// 连接偏好只对已登记的设备生效。
		a.configs[id].RegistrationState = registrationRegistered
		a.devices[id] = &device{UDID: id, Name: id, Connection: connectTypeUSB, IsOnline: true}
	}
	a.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		t.Error("unexpected external command")
		return nil, errors.New("unexpected command")
	}
	a.networkIPLookup = func(context.Context) (map[string]string, error) { return nil, nil }
	if err := a.saveConfigs(); err != nil {
		t.Fatal(err)
	}
	return a
}

func saveConnectionMode(a *application, id, mode string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/save-config/"+id, strings.NewReader(fmt.Sprintf(`{"connection_mode":%q}`, mode)))
	w := httptest.NewRecorder()
	a.handleSaveConfig(w, r)
	return w
}

func assertModeBlocked(t *testing.T, err error) {
	t.Helper()
	var localized *i18n.Error
	if !errors.As(err, &localized) || localized.Code != i18n.ConnectionModeBlocked {
		t.Fatalf("expected connection preference rejection, got %v", err)
	}
}

func TestConnectionModeSelectionAndNoFallback(t *testing.T) {
	for _, backend := range []string{wifiBackendNative, wifiBackendNetmuxd, wifiBackendUSBMuxd2} {
		for _, mode := range []string{connectionModeAuto, connectTypeUSB, connectTypeNetwork} {
			t.Run(backend+"/"+mode, func(t *testing.T) {
				a := connectionModeTestApp(t)
				a.runtimeConfig.WiFiBackend = backend
				a.configs["MODE-A"].ConnectionMode = mode
				usb, network := true, true
				a.cmdRunner = func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
					if bin != cmdIdeviceID {
						t.Fatalf("unexpected command %s", bin)
					}
					if a.usesUSBMuxd2WiFi() {
						out := "MODE-B (USB)\nMODE-B (Network)\n"
						if usb {
							out += "MODE-A (USB)\n"
						}
						if network {
							out += "MODE-A (Network)\n"
						}
						return []byte(out), nil
					}
					if argsHas(args, "-n") {
						out := "MODE-B (Network)\n"
						if network {
							out += "MODE-A (Network)\n"
						}
						return []byte(out), nil
					}
					out := "MODE-B (USB)\n"
					if usb {
						out += "MODE-A (USB)\n"
					}
					return []byte(out), nil
				}
				a.scanConnections(a.rootCtx)
				want := connectTypeUSB
				if mode == connectTypeNetwork {
					want = connectTypeNetwork
				}
				if d := a.devices["MODE-A"]; !d.IsOnline || d.Connection != want {
					t.Fatalf("selection: %+v", d)
				}
				if d := a.devices["MODE-B"]; !d.IsOnline || d.Connection != connectTypeUSB {
					t.Fatalf("other device affected: %+v", d)
				}
				// Raw global discovery still contains both channels, even if policy hides one.
				if a.connectionServices[a.connectionBackend(connectionWiFi)].scan.networkDevices["MODE-A"] == nil {
					t.Fatal("physical discovery was filtered")
				}
				if mode == connectionModeAuto {
					usb = false
					a.scanConnections(a.rootCtx)
					if a.devices["MODE-A"].Connection != connectTypeNetwork || !a.devices["MODE-A"].IsOnline {
						t.Fatal("auto lost Wi-Fi fallback")
					}
					return
				}
				if mode == connectTypeUSB {
					usb = false
				} else {
					network = false
				}
				a.scanConnections(a.rootCtx)
				if a.devices["MODE-A"].IsOnline {
					t.Fatal("forced mode fell back or retained Wi-Fi grace")
				}
				if !a.devices["MODE-B"].IsOnline || a.devices["MODE-B"].Connection != connectTypeUSB {
					t.Fatal("other device went offline")
				}
			})
		}
	}
}

func TestConnectionModeRejectsExplicitAndCommandBypasses(t *testing.T) {
	for _, mode := range []string{connectTypeUSB, connectTypeNetwork} {
		t.Run(mode, func(t *testing.T) {
			a := connectionModeTestApp(t)
			a.configs["MODE-A"].ConnectionMode = mode
			blocked := connectTypeUSB
			if mode == connectTypeUSB {
				blocked = connectTypeNetwork
			}
			d := &device{UDID: "MODE-A", Connection: blocked, IsOnline: true}
			_, err := a.beginBackupJob(d.UDID, blocked, "", false)
			assertModeBlocked(t, err)
			for _, command := range []struct {
				bin  string
				args []string
			}{
				{cmdIdevicebackup2, []string{"restore", "/synthetic"}},
				{"/synthetic/idevicemedia", []string{"list"}},
				{cmdIdevicePair, []string{"validate"}},
				{cmdIdeviceInfo, []string{"-k", "DeviceName"}},
			} {
				_, err := a.runIdeviceCmd(a.rootCtx, cmdKindShort, d, command.bin, command.args...)
				assertModeBlocked(t, err)
				err = a.runIdeviceCmdStreamEnv(a.rootCtx, cmdKindLong, d, nil, command.bin, io.Discard, io.Discard, command.args...)
				assertModeBlocked(t, err)
			}
			// Simulate a stale caller bypassing the selected device view.
			a.devices[d.UDID] = d
			if _, end, err := a.acquireLiveMedia(d.UDID); err == nil {
				end()
				t.Fatal("live-media admitted forbidden transport")
			}
			a.configs[d.UDID].RestoreEnabled = true
			if _, end, err := a.acquireRestoreSelection(restoreSelection{SourceDeviceID: "MODE-B", TargetDeviceID: d.UDID, BackupID: "latest:MODE-B", Transport: blocked, Reviewed: true}); err == nil {
				end()
				t.Fatal("restore admitted forbidden transport")
			}
			if a.getDeviceInfoInTask(d) {
				t.Fatal("forbidden detail read succeeded")
			}
			if a.connectionTasks != 0 || len(a.deviceConnectionTasks) != 0 {
				t.Fatal("rejected commands leaked leases")
			}
			// Unified socket is intentionally identical for USB and Wi-Fi. Actual args differ.
			a.cmdRunner = func(_ context.Context, _ string, args, env []string) ([]byte, error) {
				if argsHas(args, "-n") != (mode == connectTypeNetwork) || envGet(env, "USBMUXD_SOCKET_ADDRESS") != "UNIX:"+a.paths.WiFiMuxSocket {
					t.Fatal("transport routing changed")
				}
				return nil, nil
			}
			if _, err := a.runIdeviceCmd(a.rootCtx, cmdKindShort, &device{UDID: d.UDID, Connection: mode}, cmdIdeviceInfo); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConnectionModeBlocksActiveWiFiPaths(t *testing.T) {
	a := connectionModeTestApp(t)
	a.configs["MODE-A"].ConnectionMode = connectTypeUSB
	a.configs["MODE-A"].NetworkAddress = "192.0.2.10"
	a.reachProbe = func(string) (bool, string) { t.Error("forbidden Wi-Fi probe"); return false, "blocked" }
	a.networkIPLookup = func(context.Context) (map[string]string, error) { t.Error("forbidden client lookup"); return nil, nil }
	_, err := a.wifiClient(a.rootCtx, "MODE-A")
	assertModeBlocked(t, err)
	_, err = a.startDeviceProxy(a.rootCtx, "MODE-A")
	assertModeBlocked(t, err)
	_, err = (nativePowerAssertionStarter{app: a}).Start(a.rootCtx, "MODE-A", nil)
	assertModeBlocked(t, err)
	assertModeBlocked(t, a.callAddDevice("MODE-A", "192.0.2.10"))
	a.runtimeConfig.WiFiPowerAssertion = true
	_, err = a.startWiFiPowerAssertion(a.rootCtx, "MODE-A", true)
	assertModeBlocked(t, err)
	w := httptest.NewRecorder()
	a.handleWiFiSetup(w, httptest.NewRequest(http.MethodPost, "/api/wifi-setup/MODE-A", nil))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "api.connection_mode_blocked") {
		t.Fatalf("Wi-Fi enable: %d %s", w.Code, w.Body)
	}
	// Global lists are permitted; replay/recovery must not probe/register this UDID.
	a.cmdRunner = func(_ context.Context, bin string, _ []string, _ []string) ([]byte, error) {
		if bin != cmdIdeviceID {
			t.Errorf("forbidden replay command: %s", bin)
		}
		return nil, nil
	}
	a.networkIPLookup = func(context.Context) (map[string]string, error) { return nil, nil }
	a.replayAddDevice()
	a.recoverNetworkDevices(a.rootCtx, time.Now())
}

func TestConnectionModeBusyAndDeviceIsolation(t *testing.T) {
	for _, busy := range []string{"backup", "pairing", "media", "registration", "check", "command", "task", "prepared"} {
		t.Run(busy, func(t *testing.T) {
			a := connectionModeTestApp(t)
			id := "MODE-A"
			switch busy {
			case "backup":
				a.backupInProgress[id] = true
			case "pairing":
				a.pairingInProgress = map[string]bool{id: true}
			case "media":
				a.liveMediaReaders = map[string]int{id: 1}
			case "registration":
				a.networkRegistrations = map[string]bool{id: true}
			case "check":
				a.checkInProgress[id] = true
			case "command":
				a.activeDeviceCommands[id] = &activeDeviceCommand{}
			case "task":
				end, err := a.beginConnectionTask(a.devices[id])
				if err != nil {
					t.Fatal(err)
				}
				defer end()
			case "prepared":
				_, end, _, _, err := a.prepareIdeviceCommand(a.rootCtx, cmdKindLong, a.devices[id], nil, cmdIdeviceInfo, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer end()
			}
			if w := saveConnectionMode(a, id, connectTypeUSB); w.Code != http.StatusConflict {
				t.Fatalf("busy switch: %d %s", w.Code, w.Body)
			}
			if a.configs[id].connectionMode() != connectionModeAuto {
				t.Fatal("busy mode changed")
			}
			if w := saveConnectionMode(a, "MODE-B", connectTypeNetwork); w.Code != http.StatusOK {
				t.Fatalf("other device blocked: %d %s", w.Code, w.Body)
			}
			if w := saveConnectionMode(a, id, connectionModeAuto); w.Code != http.StatusOK {
				t.Fatalf("unchanged preference needlessly rejected: %d", w.Code)
			}
		})
	}
}

func TestConnectionModePersistReloadAndResponses(t *testing.T) {
	a := connectionModeTestApp(t)
	for _, mode := range []string{connectTypeUSB, connectTypeNetwork, connectionModeAuto} {
		w := saveConnectionMode(a, "MODE-A", mode)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"connection_mode":"`+mode+`"`) {
			t.Fatalf("save: %d %s", w.Code, w.Body)
		}
		reloaded := newApplicationWithRuntime(context.Background(), a.runtimeConfig)
		if err := reloaded.loadConfigs(); err != nil {
			t.Fatal(err)
		}
		if reloaded.configs["MODE-A"].ConnectionMode != mode || reloaded.configs["MODE-B"].ConnectionMode != connectionModeAuto {
			t.Fatal("preference not persisted per device")
		}
		for _, d := range a.buildStatusSnapshot().Devices {
			if d.UDID == "MODE-A" && d.ConnectionMode != mode {
				t.Fatal("status omitted mode")
			}
		}
		view := httptest.NewRecorder()
		a.handleWebUIConfig(view, httptest.NewRequest(http.MethodGet, "/api/webui-config/MODE-A", nil))
		if view.Code != http.StatusOK || !strings.Contains(view.Body.String(), `"connection_mode":"`+mode+`"`) {
			t.Fatalf("settings response: %d %s", view.Code, view.Body)
		}
	}
	for _, raw := range []string{`"wifi"`, `"USB"`, `""`, `null`, `123`, `"invalid"`} {
		w := httptest.NewRecorder()
		a.handleSaveConfig(w, httptest.NewRequest(http.MethodPost, "/api/save-config/MODE-A", strings.NewReader(`{"connection_mode":`+raw+`}`)))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("accepted mode %s: %d", raw, w.Code)
		}
	}
	// A genuinely absent field loads as the normal auto default.
	cfg := a.defaultBackupConfig("DEFAULT", "Default")
	data, _ := json.Marshal(backupConfigEnvelope{SchemaVersion: 1, Configs: map[string]backupConfig{"DEFAULT": *cfg}})
	data = []byte(strings.ReplaceAll(string(data), `"connection_mode":"auto",`, ""))
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	configs, err := newBackupConfigStore(path, []string{a.paths.BackupsRoot}).Load()
	if err != nil || configs["DEFAULT"].ConnectionMode != connectionModeAuto {
		t.Fatalf("absent default: %v %+v", err, configs)
	}
}

func TestConnectionModeSaveTransactionAndLateScan(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint("fail=", fail), func(t *testing.T) {
			a := connectionModeTestApp(t)
			a.devices["MODE-A"].Connection = connectTypeNetwork
			before := *a.devices["MODE-A"]
			started, finish, done := make(chan struct{}), make(chan struct{}), make(chan *httptest.ResponseRecorder, 1)
			var once sync.Once
			a.configStore.writeAtomic = func(path string, data []byte, mode os.FileMode) error {
				once.Do(func() { close(started); <-finish })
				if fail {
					return errors.New("synthetic disk failure")
				}
				return writeFileAtomic(path, data, mode)
			}
			go func() { done <- saveConnectionMode(a, "MODE-A", connectTypeUSB) }()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("save did not start")
			}
			a.mu.RLock()
			if a.configs["MODE-A"].connectionMode() != connectionModeAuto || !reflect.DeepEqual(before, *a.devices["MODE-A"]) || !a.backupInProgress["MODE-A"] {
				t.Error("published before disk commit or failed to retain device")
			}
			a.mu.RUnlock()
			if _, err := a.beginConnectionTask(networkDevice("MODE-A")); !errors.Is(err, errDeviceBusy) {
				t.Errorf("task during commit: %v", err)
			}
			if _, end, _, _, err := a.prepareIdeviceCommand(a.rootCtx, cmdKindShort, usbDevice("MODE-A"), nil, cmdIdeviceInfo, nil); err == nil {
				end()
				t.Error("command during commit")
			}
			end, err := a.beginConnectionTask(usbDevice("MODE-B"))
			if err != nil {
				t.Error(err)
			} else {
				end()
			}
			// A late network scan is allowed to finish during disk I/O. It must not
			// force the writer to wait on connectionPublishMu (which can save configs).
			scanDone := make(chan struct{})
			go func() {
				a.publishConnectionScan(connectionWiFi, connectionScan{sequence: 1, completed: before.LastSeen, devices: map[string]*device{"MODE-A": networkDevice("MODE-A"), "NEW": networkDevice("NEW")}, networkDevices: map[string]*device{"MODE-A": networkDevice("MODE-A"), "NEW": networkDevice("NEW")}})
				close(scanDone)
			}()
			waitFor(t, func() bool {
				a.mu.RLock()
				defer a.mu.RUnlock()
				return a.connectionServices[connectionWiFi].scan.sequence == 1
			}, time.Second)
			close(finish)
			var w *httptest.ResponseRecorder
			select {
			case w = <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("config/scan deadlock")
			}
			select {
			case <-scanDone:
			case <-time.After(2 * time.Second):
				t.Fatal("scan/config deadlock")
			}
			wantCode, wantMode := http.StatusOK, connectTypeUSB
			if fail {
				wantCode, wantMode = http.StatusInternalServerError, connectionModeAuto
			}
			if w.Code != wantCode || a.configs["MODE-A"].connectionMode() != wantMode {
				t.Fatalf("save result: %d %s", w.Code, w.Body)
			}
			if a.backupInProgress["MODE-A"] || a.connectionModeChanging["MODE-A"] {
				t.Fatal("switch lease leaked")
			}
			if fail && a.devices["MODE-A"].Connection != before.Connection {
				t.Fatal("failed save changed transport")
			}
			if !fail && a.devices["MODE-A"].IsOnline {
				t.Fatal("missing USB fell back to Wi-Fi")
			}
			// Copied before the commit, published after it, including revision zero.
			late := map[string]*device{"MODE-A": networkDevice("MODE-A")}
			a.applyPresenceSnapshotValid(late, late, time.Now(), [2]bool{true, true}, 0)
			if !fail && a.devices["MODE-A"].IsOnline {
				t.Fatal("late snapshot republished forbidden channel")
			}
			reloaded := newApplicationWithRuntime(context.Background(), a.runtimeConfig)
			if err := reloaded.loadConfigs(); err != nil || reloaded.configs["MODE-A"].connectionMode() != wantMode {
				t.Fatalf("reload after transaction: %v", err)
			}
		})
	}
}

func TestConnectionModeLateSnapshotPreservesForcedNetwork(t *testing.T) {
	a := connectionModeTestApp(t)
	usb := map[string]*device{"MODE-A": usbDevice("MODE-A"), "MODE-B": usbDevice("MODE-B")}
	network := map[string]*device{"MODE-A": networkDevice("MODE-A"), "MODE-B": networkDevice("MODE-B")}
	a.configs["MODE-A"].ConnectionMode = connectTypeNetwork
	a.applyPresenceSnapshotValid(usb, network, time.Now(), [2]bool{true, true}, 0)
	if a.devices["MODE-A"].Connection != connectTypeNetwork || !a.devices["MODE-A"].IsOnline || a.devices["MODE-B"].Connection != connectTypeUSB {
		t.Fatal("late USB-first merge lost forced Wi-Fi or affected other device")
	}
}

func TestNativeUSBHealthDependsOnUnifiedMux(t *testing.T) {
	app := nativeTestApp(t)
	d := usbDevice("NATIVE-USB")
	d.IsOnline = true
	app.devices[d.UDID] = d
	app.configs[d.UDID] = app.defaultBackupConfig(d.UDID, d.UDID)
	app.configs[d.UDID].RegistrationState = registrationRegistered
	fail := false
	app.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
		if argsHas(args, "-n") {
			if fail {
				return nil, errors.New("unified mux unavailable")
			}
			return nil, nil
		}
		return []byte("NATIVE-USB\n"), nil
	}
	app.scanConnections(app.rootCtx)
	fail = true
	app.scanConnection(app.rootCtx, connectionWiFi, false)
	app.mu.RLock()
	status := app.connectionServicesUnsafe()
	_, _, valid := app.connectionListsUnsafe()
	admission := app.connectionAdmissionUnsafe(d)
	presenceUnknown := app.devices[d.UDID].PresenceUnknown
	app.mu.RUnlock()
	if status[0].Health == "healthy" || valid[0] || !presenceUnknown || !errors.Is(admission, errConnectionUnavailable) {
		t.Fatal("cached healthy USB observation bypassed failed mux dependency")
	}
	fail = false
	app.scanConnections(app.rootCtx)
	app.mu.RLock()
	defer app.mu.RUnlock()
	if app.connectionServicesUnsafe()[0].Health != "healthy" || app.connectionAdmissionUnsafe(app.devices[d.UDID]) != nil {
		t.Fatal("protocol recovery failed to restore USB admission")
	}
}

func TestNativeStoppedProcessCannotPublishSuccessfulScan(t *testing.T) {
	app := nativeTestApp(t)
	app.nativeMuxProcessStopped(cmdNetmuxd)
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		t.Fatal("scan executed against a known dead mux")
		return nil, nil
	}
	for _, backend := range []int{connectionUSB, connectionWiFi} {
		if result := app.scanConnection(app.rootCtx, backend, false); !errors.Is(result.err, errConnectionUnavailable) {
			t.Fatalf("dead process scan succeeded: %+v", result)
		}
	}
}

func TestConnectionSlowDetailsDoNotBlockHealthScans(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := defaultRuntimeConfig()
	cfg.PresenceInterval = 10 * time.Millisecond
	app := newApplicationWithRuntime(ctx, cfg)
	app.devices["PHONE"] = &device{UDID: "PHONE", IsOnline: true, Connection: connectionTypeDesc(connectTypeUSB)}
	app.configs["PHONE"] = app.defaultBackupConfig("PHONE", "Phone")
	app.configs["PHONE"].RegistrationState = registrationRegistered
	infoStarted, scannedWhileBlocked := make(chan struct{}), make(chan struct{}, 1)
	var once sync.Once
	app.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
		if bin == cmdIdeviceID && !envHas(env, "USBMUXD_SOCKET_ADDRESS") {
			select {
			case <-infoStarted:
				select {
				case scannedWhileBlocked <- struct{}{}:
				default:
				}
			default:
			}
			return []byte("PHONE\n"), nil
		}
		if bin == cmdIdeviceInfo {
			once.Do(func() { close(infoStarted) })
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return nil, nil
	}
	done := make(chan struct{})
	go func() { app.statusPoller(ctx); close(done) }()
	select {
	case <-scannedWhileBlocked:
	case <-time.After(time.Second):
		t.Error("明细查询阻塞时仍必须继续健康扫描")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("根生命周期取消后扫描和明细 worker 必须退出")
	}
}

func TestConnectionConcurrentScansShareOneBoundedObservation(t *testing.T) {
	app := newApplication()
	started, finish := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	app.cmdRunner = func(ctx context.Context, _ string, _, _ []string) ([]byte, error) {
		if calls.Add(1) == 1 {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > 3*time.Second || time.Until(deadline) < 2*time.Second {
				t.Error("设备列表查询必须具有 3 秒截止时间")
			}
			close(started)
		}
		select {
		case <-finish:
			return nil, errors.New("unavailable")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	done := make(chan connectionScan, 1)
	go func() { done <- app.scanConnection(context.Background(), connectionUSB, false) }()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	joined := app.scanConnection(ctx, connectionUSB, false)
	close(finish)
	<-done
	if !errors.Is(joined.err, context.DeadlineExceeded) || calls.Load() != 1 || app.connectionServices[0].failures != 1 {
		t.Fatalf("等待者取消不能重复执行/累计失败: result=%v calls=%d failures=%d", joined.err, calls.Load(), app.connectionServices[0].failures)
	}
}

func TestConnectionProcessChangeResetsOfflineEvidence(t *testing.T) {
	for _, connection := range []string{connectTypeUSB, connectTypeNetwork} {
		t.Run(connection, func(t *testing.T) {
			app := newApplication()
			app.devices["PHONE"] = &device{UDID: "PHONE", IsOnline: true, Connection: connectionTypeDesc(connection)}
			// 只有已登记的设备才保留在线观测。
			app.configs["PHONE"] = &backupConfig{UDID: "PHONE", RegistrationState: registrationRegistered}
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			defer app.registerActiveDeviceCommand("PHONE", connectTypeNetwork, cancel)()
			app.deviceOfflineSince["PHONE"] = time.Now().Add(-time.Hour)
			app.devicePresenceMissingSince["PHONE"] = time.Now().Add(-time.Hour)
			app.connectionProcessStarted(connectionWiFi)
			online := make(map[string]*device)
			if connection == connectTypeUSB {
				online["PHONE"] = cloneDevice(app.devices["PHONE"])
			}
			app.applyPresenceSnapshotWithNetwork(online, nil, nowBeijing())
			if ctx.Err() != nil || !app.devices["PHONE"].IsOnline {
				t.Fatal("进程更替中断观测，不能沿用旧代次缺失时间取消任务或发布离线")
			}
			if !app.connectionRefreshPending {
				t.Fatal("进程监督自动拉起也必须安排完整刷新")
			}
		})
	}
}

func TestConnectionQueryFailurePreservesLastKnownDevice(t *testing.T) {
	app := newApplication()
	app.devices["USB-1"] = &device{UDID: "USB-1", Name: "Phone", IsOnline: true, Connection: connectionTypeDesc(connectTypeUSB)}
	// 只有已登记的设备才保留在线观测。
	app.configs["USB-1"] = &backupConfig{UDID: "USB-1", RegistrationState: registrationRegistered}
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		return []byte("ERROR: Unable to retrieve device list!"), errors.New("exit status 255")
	}
	app.refreshPresence()
	if !app.devices["USB-1"].IsOnline {
		t.Fatal("查询失败不能把最后确认在线的设备改为离线")
	}
}

func TestConnectionQueryFailureDoesNotCancelNetworkTask(t *testing.T) {
	app := newApplication()
	app.devices["WIFI-1"] = &device{UDID: "WIFI-1", IsOnline: true, Connection: connectionTypeDesc(connectTypeNetwork)}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	defer app.registerActiveDeviceCommand("WIFI-1", connectTypeNetwork, cancel)()
	app.deviceOfflineSince["WIFI-1"] = time.Now().Add(-time.Hour)
	app.devicePresenceMissingSince["WIFI-1"] = time.Now().Add(-time.Hour)
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		return nil, errors.New("service unavailable")
	}
	app.refreshPresence()
	if ctx.Err() != nil {
		t.Fatal("连接服务查询失败不能取消仍在运行的 Wi-Fi 任务")
	}
	if _, exists := app.deviceOfflineSince["WIFI-1"]; exists {
		t.Fatal("无效观测必须重置连续缺失计时")
	}
}

func TestConnectionHealthyBackendStillUpdates(t *testing.T) {
	app := newApplication()
	app.devices["USB-1"] = &device{UDID: "USB-1", IsOnline: true, Connection: connectionTypeDesc(connectTypeUSB)}
	app.devices["WIFI-1"] = &device{UDID: "WIFI-1", IsOnline: false, Connection: connectionTypeDesc(connectTypeNetwork)}
	app.configs["WIFI-1"] = app.defaultBackupConfig("WIFI-1", "Phone")
	// 只有已登记的设备才保留在线观测。
	app.configs["WIFI-1"].RegistrationState = registrationRegistered
	app.configs["USB-1"] = &backupConfig{UDID: "USB-1", RegistrationState: registrationRegistered}
	app.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "-n") {
			return []byte("WIFI-1 (Network)\n"), nil
		}
		return nil, errors.New("USB unavailable")
	}
	app.refreshPresence()
	if !app.devices["USB-1"].IsOnline || !app.devices["WIFI-1"].IsOnline {
		t.Fatal("USB 状态应保留，同时正常发布健康 Wi-Fi 后端的观测")
	}
}

func TestConnectionEmptyListIsHealthy(t *testing.T) {
	app := newApplication()
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) { return nil, nil }
	for i := 0; i < 5; i++ {
		app.refreshPresence()
	}
	if got := app.dueConnectionRecovery(time.Now()); len(got) != 0 {
		t.Fatalf("成功空列表不应重启: %v", got)
	}
	for _, s := range app.connectionServices {
		if s.health != "healthy" || s.failures != 0 {
			t.Fatalf("空列表健康状态错误: %+v", s)
		}
	}
}

func TestConnectionFailureThresholdAndRollingLimit(t *testing.T) {
	app := newApplication()
	now := nowBeijing()
	failure := connectionScan{err: errors.New("query failed"), code: "query_failed", completed: now}
	for i := 1; i <= 3; i++ {
		failure.sequence = uint64(i)
		app.publishConnectionScan(connectionUSB, failure)
		if got := len(app.dueConnectionRecovery(now)); (i < 3 && got != 0) || (i == 3 && got != 1) {
			t.Fatalf("第 %d 次失败后的恢复数 %d", i, got)
		}
	}
	app.publishConnectionScan(connectionUSB, failure)
	if app.connectionServices[0].failures != 3 {
		t.Fatal("同一观测被重复计数")
	}
	app.connectionServices[0].attempts = []time.Time{now.Add(-time.Minute), now.Add(-30 * time.Second), now}
	if len(app.dueConnectionRecovery(now)) != 0 || app.connectionServices[0].phase != "manual_required" {
		t.Fatal("未遵守滚动恢复额度")
	}
	app.publishConnectionScan(0, connectionScan{sequence: 4, completed: now, devices: map[string]*device{}})
	for i := 5; i <= 7; i++ {
		failure.sequence = uint64(i)
		app.publishConnectionScan(0, failure)
	}
	if len(app.dueConnectionRecovery(now)) != 0 {
		t.Fatal("短暂成功不应清除滚动额度")
	}
	if len(app.dueConnectionRecovery(now.Add(16*time.Minute))) != 1 {
		t.Fatal("过期额度应释放")
	}
}

func TestConnectionGraceBackoffAndInstallationError(t *testing.T) {
	app := newApplication()
	now := nowBeijing()
	s := &app.connectionServices[0]
	s.failures = 3
	s.code = "query_timeout"
	s.graceUntil = now.Add(15 * time.Second)
	if len(app.dueConnectionRecovery(now)) != 0 {
		t.Fatal("启动宽限内不得重启")
	}
	s.graceUntil = time.Time{}
	s.nextAttempt = now.Add(30 * time.Second)
	if len(app.dueConnectionRecovery(now)) != 0 || s.phase != "backoff" {
		t.Fatal("退避内不得重启")
	}
	s.nextAttempt = time.Time{}
	s.code = "tool_unavailable"
	if len(app.dueConnectionRecovery(now)) != 0 {
		t.Fatal("工具安装错误不得重启服务")
	}
}

func TestConnectionRejectsOldGenerationAndMalformedOutput(t *testing.T) {
	app := newApplication()
	app.connectionProcessStarted(connectionUSB)
	app.publishConnectionScan(0, connectionScan{sequence: 1, generation: 0, err: errors.New("old"), completed: nowBeijing()})
	if app.connectionServices[0].failures != 0 {
		t.Fatal("旧进程观测覆盖了新代次")
	}
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		return []byte("ERROR: Unable to retrieve device list!"), nil
	}
	result := app.scanConnection(app.rootCtx, 0, false)
	if result.err == nil || result.code != "invalid_response" || len(result.devices) != 0 {
		t.Fatalf("错误文本不能解析为设备: %+v", result)
	}
}

func TestConnectionBackendPublishesBeforeOtherBackendCompletes(t *testing.T) {
	app := newApplication()
	app.devices["USB-1"] = &device{UDID: "USB-1", Connection: connectionTypeDesc(connectTypeUSB)}
	app.configs["USB-1"] = app.defaultBackupConfig("USB-1", "Phone")
	app.configs["USB-1"].RegistrationState = registrationRegistered
	networkStarted, finishNetwork, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	app.cmdRunner = func(ctx context.Context, _ string, args, _ []string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "-n") {
			close(networkStarted)
			select {
			case <-finishNetwork:
				return nil, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return []byte("USB-1\n"), nil
	}
	go func() { app.scanConnections(app.rootCtx); close(done) }()
	<-networkStarted
	waitFor(t, func() bool { app.mu.RLock(); defer app.mu.RUnlock(); return app.devices["USB-1"].IsOnline }, time.Second)
	select {
	case <-done:
		t.Fatal("网络查询应仍在等待")
	default:
	}
	close(finishNetwork)
	<-done
}

func TestConnectionCancelledScanDoesNotCountFailure(t *testing.T) {
	app := newApplication()
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	app.cmdRunner = func(ctx context.Context, _ string, _, _ []string) ([]byte, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	done := make(chan struct{})
	go func() { app.scanConnection(ctx, 0, false); close(done) }()
	<-started
	cancel()
	<-done
	if app.connectionServices[0].failures != 0 {
		t.Fatal("请求取消不应计为服务故障")
	}
}

func TestConnectionSharedBackendPreservesBothTransports(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.WiFiBackend = wifiBackendUSBMuxd2
	app := newApplicationWithRuntime(context.Background(), cfg)
	app.devices["PHONE"] = &device{UDID: "PHONE", Connection: connectionTypeDesc(connectTypeNetwork), IsOnline: true}
	app.configs["PHONE"] = app.defaultBackupConfig("PHONE", "Phone")
	app.configs["PHONE"].RegistrationState = registrationRegistered
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		return []byte("PHONE (USB)\nPHONE (Network)\n"), nil
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	defer app.registerActiveDeviceCommand("PHONE", connectTypeNetwork, cancel)()
	app.deviceOfflineSince["PHONE"] = time.Now().Add(-time.Hour)
	app.refreshPresence()
	if ctx.Err() != nil {
		t.Fatal("共享服务同时枚举 USB/Wi-Fi 时不得丢失活动 Wi-Fi 流的在线证据")
	}
	if app.devices["PHONE"].Connection != connectionTypeDesc(connectTypeUSB) {
		t.Fatal("页面仍应优先显示 USB")
	}
}
