package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"iphonebackup/internal/wifidevice"
)

func nativeTestApp(t *testing.T) *application {
	t.Helper()
	cfg := defaultRuntimeConfig()
	cfg.WiFiBackend = wifiBackendNative
	cfg.ConfigsRoot, cfg.BackupsRoot = t.TempDir(), t.TempDir()
	run, err := os.MkdirTemp("", "iphonebackup-run-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(run) })
	cfg.RuntimeDir = run
	app := newApplicationWithRuntime(context.Background(), cfg)
	if err := app.prepareNativeDirectories(); err != nil {
		t.Fatal(err)
	}
	app.wifiProxyStarter = func(context.Context, string) (deviceProxy, error) {
		t.Error("native command must not start a per-device Go proxy")
		return nil, errors.New("obsolete proxy invoked")
	}
	return app
}

func TestNativeCommandIsolationAndCleanup(t *testing.T) {
	t.Setenv("USBMUXD_SOCKET_ADDRESS", "127.0.0.1:1")
	for _, stream := range []bool{false, true} {
		for _, fail := range []bool{false, true} {
			t.Run(map[bool]string{false: "short", true: "stream"}[stream]+map[bool]string{false: "/success", true: "/failure"}[fail], func(t *testing.T) {
				app := nativeTestApp(t)
				failure := errors.New("synthetic command failure")
				var commandContext context.Context
				app.cmdRunner = func(ctx context.Context, name string, args, env []string) ([]byte, error) {
					commandContext = ctx
					if !argsHas(args, "-n") || !argsHasPair(args, "-u", "SYNTHETIC-A") || envGet(env, "USBMUXD_SOCKET_ADDRESS") != "UNIX:"+app.paths.WiFiMuxSocket || envGet(env, "OPENSSL_CONF") != opensslConfPath || envGet(env, "BACKUP_PASSWORD") != "synthetic-password" || envGet(env, "BACKUP_PASSWORD_NEW") != "synthetic-new-password" {
						t.Fatal("device command escaped unified mux or lost environment")
					}
					if strings.Contains(strings.Join(args, " "), "password") {
						t.Fatal("password leaked into argv")
					}
					wantTimeout := shortCmdTimeout
					if stream {
						wantTimeout = mediumCmdTimeout
					}
					deadline, ok := ctx.Deadline()
					if !ok || time.Until(deadline) > wantTimeout || time.Until(deadline) < wantTimeout-time.Second {
						t.Fatal("command timeout changed")
					}
					if fail {
						return nil, failure
					}
					return []byte("synthetic"), nil
				}
				extraEnv := []string{"BACKUP_PASSWORD=synthetic-password", "BACKUP_PASSWORD_NEW=synthetic-new-password", "USBMUXD_SOCKET_ADDRESS=foreign-override"}
				var err error
				if stream {
					err = app.runIdeviceCmdStreamEnv(context.Background(), cmdKindMedium, networkDevice("SYNTHETIC-A"), extraEnv, cmdIdevicebackup2, io.Discard, io.Discard, "info", t.TempDir())
				} else {
					_, err = app.runIdeviceCmdEnv(context.Background(), cmdKindShort, networkDevice("SYNTHETIC-A"), extraEnv, cmdIdeviceInfo, "-k", "DeviceName")
				}
				if fail != errors.Is(err, failure) || commandContext == nil || !errors.Is(commandContext.Err(), context.Canceled) || app.connectionTasks != 0 {
					t.Fatalf("cleanup/result mismatch: %v", err)
				}
			})
		}
	}
}

func TestNativeConcurrentDeviceCancellationIsolation(t *testing.T) {
	app := nativeTestApp(t)
	started, done := make(chan string, 2), make(chan string, 2)
	app.cmdRunner = func(ctx context.Context, _ string, args, env []string) ([]byte, error) {
		// 未经 validate 的设备读取信息带 -s，不在读取时隐式配对。
		if len(args) != 4 || args[0] != "-n" || args[1] != "-u" || args[3] != "-s" || envGet(env, "USBMUXD_SOCKET_ADDRESS") != "UNIX:"+app.paths.WiFiMuxSocket {
			t.Error("concurrent command routing mismatch")
		}
		if _, ok := ctx.Deadline(); ok {
			t.Error("long command acquired a fixed timeout")
		}
		started <- args[2]
		<-ctx.Done()
		return nil, ctx.Err()
	}
	wait := func(channel <-chan string) string {
		t.Helper()
		select {
		case udid := <-channel:
			return udid
		case <-time.After(time.Second):
			t.Fatal("device command did not settle")
			return ""
		}
	}
	cancels := make(map[string]context.CancelFunc)
	for _, udid := range []string{"SYNTHETIC-A", "SYNTHETIC-B"} {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cancels[udid] = cancel
		go func() {
			_, err := app.runIdeviceCmd(ctx, cmdKindLong, networkDevice(udid), cmdIdeviceInfo)
			if !errors.Is(err, context.Canceled) {
				t.Errorf("unexpected cancellation result: %v", err)
			}
			done <- udid
		}()
	}
	wait(started)
	wait(started)
	cancels["SYNTHETIC-A"]()
	if wait(done) != "SYNTHETIC-A" {
		t.Fatal("canceling one device affected the other")
	}
	select {
	case <-done:
		t.Fatal("second command canceled with first command")
	default:
	}
	cancels["SYNTHETIC-B"]()
	if wait(done) != "SYNTHETIC-B" || app.connectionTasks != 0 {
		t.Fatal("second command leaked")
	}
}

func TestNativeDiscoveryKeepsTransportAndUSBPriority(t *testing.T) {
	app := nativeTestApp(t)
	// 网络侧只列出已登记的设备。
	for _, udid := range []string{"SYNTHETIC-A", "SYNTHETIC-B"} {
		app.configs[udid] = &backupConfig{UDID: udid, RegistrationState: registrationRegistered}
	}
	t.Setenv("USBMUXD_SOCKET_ADDRESS", "unrelated-service")
	app.cmdRunner = func(_ context.Context, _ string, args, env []string) ([]byte, error) {
		if envGet(env, "USBMUXD_SOCKET_ADDRESS") != "UNIX:"+app.paths.WiFiMuxSocket || argsHas(args, "-u") {
			t.Error("discovery escaped unified socket or gained a device selector")
		}
		if argsHas(args, "-n") {
			if !reflect.DeepEqual(args, []string{"-l", "-n"}) {
				t.Error("Wi-Fi enumeration flags changed")
			}
			return []byte("SYNTHETIC-A (Network)\nSYNTHETIC-B (Network)\n"), nil
		}
		if !reflect.DeepEqual(args, []string{"-l"}) {
			t.Error("USB enumeration flags changed")
		}
		return []byte("SYNTHETIC-A (USB)\n"), nil
	}
	usb, wifi := app.listDevicesFromBothSockets()
	merged := mergeDeviceLists(usb, wifi)
	if len(usb) != 1 || len(wifi) != 2 || len(merged) != 2 || merged["SYNTHETIC-A"].Connection != connectionTypeDesc(connectTypeUSB) || merged["SYNTHETIC-B"].Connection != connectionTypeDesc(connectTypeNetwork) {
		t.Fatal("transports merged incorrectly")
	}
}

func TestNativeUSBCommandOverridesAmbientEndpoint(t *testing.T) {
	app := nativeTestApp(t)
	t.Setenv("USBMUXD_SOCKET_ADDRESS", "unrelated-service")
	app.cmdRunner = func(_ context.Context, _ string, args, env []string) ([]byte, error) {
		if argsHas(args, "-n") || !argsHasPair(args, "-u", "SYNTHETIC-A") || envGet(env, "USBMUXD_SOCKET_ADDRESS") != "UNIX:"+app.paths.WiFiMuxSocket {
			t.Fatal("USB escaped application endpoint")
		}
		return nil, nil
	}
	if _, err := app.runIdeviceCmd(context.Background(), cmdKindShort, usbDevice("SYNTHETIC-A"), cmdIdevicePair, "validate"); err != nil {
		t.Fatal(err)
	}
}

func TestNativeCommandRootCancellation(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "buffered", true: "stream"}[stream], func(t *testing.T) {
			app := nativeTestApp(t)
			root, cancel := context.WithCancel(context.Background())
			app.rootCtx = root
			defer cancel()
			started := make(chan struct{})
			app.cmdRunner = func(ctx context.Context, _ string, _ []string, _ []string) ([]byte, error) {
				close(started)
				<-ctx.Done()
				return nil, ctx.Err()
			}
			done := make(chan error, 1)
			go func() {
				if stream {
					done <- app.runIdeviceCmdStreamEnv(context.Background(), cmdKindLong, networkDevice("SYNTHETIC-A"), nil, cmdIdevicebackup2, io.Discard, io.Discard)
				} else {
					_, err := app.runIdeviceCmd(context.Background(), cmdKindLong, networkDevice("SYNTHETIC-A"), cmdIdeviceInfo)
					done <- err
				}
			}()
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("command did not start")
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) || app.connectionTasks != 0 {
					t.Fatal("root cancellation did not release command")
				}
			case <-time.After(time.Second):
				t.Fatal("command leaked")
			}
		})
	}
}

func TestNativeLongBackupUsesUnifiedMux(t *testing.T) {
	app := newBackupControlTestApp(t)
	app.runtimeConfig.WiFiBackend = wifiBackendNative
	app.wifiProxyStarter = func(context.Context, string) (deviceProxy, error) {
		t.Fatal("backup started obsolete proxy")
		return nil, nil
	}
	app.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
		if !argsHas(args, "-n") || !argsHasPair(args, "-u", "CONTROL") {
			t.Fatal("backup transport mismatch")
		}
		return newExecCmd(ctx, "/bin/sh", "-c", `[ "$USBMUXD_SOCKET_ADDRESS" = "$1" ] && [ "$IOSBK_BACKUP_ACTIVITY" = 1 ] && printf 'Backup Successful.\n'`, "_", "UNIX:"+app.paths.WiFiMuxSocket)
	}
	job, err := app.beginBackupJob("CONTROL", connectionTypeDesc(connectTypeNetwork), "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer job.cancel(context.Canceled)
	if err := app.runBackupCommand(job.ctx, job.cancel, "CONTROL", job.id, t.TempDir(), true); err != nil {
		t.Fatal(err)
	}
}

// 离线卡片只来自已登记的配置；配对目录里的记录文件不能让设备出现在列表里。
func TestNativeOfflineCardsRequireRegistration(t *testing.T) {
	app := nativeTestApp(t)
	for _, name := range []string{"SYNTHETIC-A.plist", "SYNTHETIC-B.plist", "SYNTHETIC-C.plist", "SystemConfiguration.plist", "ignored.txt"} {
		if err := os.WriteFile(filepath.Join(app.paths.PairingDir, name), []byte("synthetic-not-a-real-record"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if devices := app.loadPairedDevices(); len(devices) != 0 {
		t.Fatalf("pairing records alone produced devices: %d", len(devices))
	}
	removedAt := time.Now()
	app.configs["SYNTHETIC-A"] = &backupConfig{UDID: "SYNTHETIC-A", DeviceType: "iPad", RegistrationState: registrationRegistered}
	app.configs["SYNTHETIC-B"] = &backupConfig{UDID: "SYNTHETIC-B", RegistrationState: registrationRevoked, RemovedAt: &removedAt}
	app.configs["SYNTHETIC-C"] = &backupConfig{UDID: "SYNTHETIC-C"}
	// 登记不依赖配对文件：没有记录文件的已登记设备同样恢复为离线卡片。
	app.configs["SYNTHETIC-D"] = &backupConfig{UDID: "SYNTHETIC-D", RegistrationState: registrationRegistered}
	devices := app.loadPairedDevices()
	if len(devices) != 2 || devices["SYNTHETIC-A"] == nil || devices["SYNTHETIC-D"] == nil {
		t.Fatalf("offline cards must be exactly the registered devices: %d", len(devices))
	}
	if devices["SYNTHETIC-A"].IsOnline || devices["SYNTHETIC-D"].IsOnline || devices["SYNTHETIC-A"].DeviceType != "iPad" {
		t.Fatal("restored card invented online state or replaced the saved model")
	}
}

type nativeCapturedProcess struct {
	ctx       context.Context
	name      string
	args, env []string
	started   chan *nativeCapturedProcess
}

func (p *nativeCapturedProcess) SetEnv(env []string) { p.env = append([]string(nil), env...) }
func (p *nativeCapturedProcess) Start() error        { p.started <- p; return nil }
func (p *nativeCapturedProcess) Wait() error         { <-p.ctx.Done(); return p.ctx.Err() }

func TestNativeServiceLifecyclePaths(t *testing.T) {
	app := nativeTestApp(t)
	t.Setenv("USBMUXD_SOCKET_ADDRESS", "unrelated-service")
	started := make(chan *nativeCapturedProcess, 2)
	app.muxProcFactory = func(ctx context.Context, name string, args ...string) muxProcess {
		return &nativeCapturedProcess{ctx: ctx, name: name, args: args, started: started}
	}
	if err := app.StartUSBMuxD(); err != nil {
		t.Fatal(err)
	}
	defer app.StopUSBMuxD()
	if err := app.StartNetmuxd(); err != nil {
		t.Fatal(err)
	}
	defer app.StopNetmuxd()
	for range 2 {
		select {
		case p := <-started:
			// 同一目录使 upstream 的 ReadBUID/ReadPairRecord/SavePairRecord 与本地回退共享身份。
			if envGet(p.env, "IOSBK_PAIRING_DIR") != app.paths.PairingDir || envGet(p.env, "IOSBK_USBMUXD_RUN_DIR") != app.paths.RuntimeDir || envHas(p.env, "USBMUXD_SOCKET_ADDRESS") {
				t.Fatal("service inherited host paths")
			}
			if p.name == cmdNetmuxd {
				want := []string{"--upstream-usbmuxd", app.paths.USBMuxSocket, "--plist-storage", app.paths.PairingDir, "--socket-path", app.paths.WiFiMuxSocket}
				if !reflect.DeepEqual(p.args, want) || !filepath.IsAbs(p.args[1]) || strings.HasPrefix(p.args[1], "UNIX:") || p.args[1] == p.args[5] {
					t.Fatalf("unified mux arguments mismatch: %v", p.args)
				}
			} else if filepath.Base(p.name) != "usbmuxd-private" || len(p.args) != 0 {
				t.Fatal("legacy daemon or unsupported USB arguments selected")
			}
		case <-time.After(time.Second):
			t.Fatal("supervisor did not start")
		}
	}
}

func TestNativeDiscoveryIPv6Scope(t *testing.T) {
	address := make([]byte, 28)
	address[0], address[8], address[9], address[23], address[24] = 10, 0xfe, 0x80, 1, 3
	if got := sockaddrToIP(address); got != "fe80::1%3" {
		t.Fatalf("lost link-local scope: %q", got)
	}
	address[8], address[9] = 0xfd, 0
	if got := sockaddrToIP(address); got != "fd00::1" {
		t.Fatalf("unexpected global scope: %q", got)
	}
}

// 独立保留 wifidevice 协议校验；不作为 native 业务路由的验收。
func TestNativeMissingIdentityDoesNotDial(t *testing.T) {
	app := nativeTestApp(t)
	// 未登记的设备在连接准入处就被拒绝；这里守护的是缺少配对记录时不拨号，所以补登记前提。
	app.configs["SYNTHETIC-A"] = &backupConfig{UDID: "SYNTHETIC-A", RegistrationState: registrationRegistered}
	app.networkIPLookup = func(context.Context) (map[string]string, error) {
		return map[string]string{"SYNTHETIC-A": "192.0.2.1"}, nil
	}
	_, err := app.startDeviceProxy(context.Background(), "SYNTHETIC-A")
	if !errors.Is(err, wifidevice.ErrPairing) {
		t.Fatalf("missing record not rejected: %v", err)
	}
	app.networkIPLookup = func(context.Context) (map[string]string, error) {
		return nil, errors.New("synthetic discovery failure")
	}
	_, err = app.startDeviceProxy(context.Background(), "SYNTHETIC-A")
	if err == nil || !strings.Contains(err.Error(), "discovery") {
		t.Fatal("discovery failure ignored")
	}
}
