package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestRuntimeConfigDefaults(t *testing.T) {
	cfg, err := loadRuntimeConfig(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddr != "127.0.0.1" {
		t.Fatalf("listen address=%q", cfg.ListenAddr)
	}
	if cfg.Port != 8080 {
		t.Fatalf("port=%d", cfg.Port)
	}
	if cfg.ConfigsRoot != "/configs" {
		t.Fatalf("configs root=%q", cfg.ConfigsRoot)
	}
	if cfg.BackupsRoot != "/backups" {
		t.Fatalf("backups root=%q", cfg.BackupsRoot)
	}
	if cfg.AuthEnabled {
		t.Fatal("auth must default to disabled")
	}
	if cfg.MaxHeavyJobs != 1 {
		t.Fatalf("max heavy jobs=%d", cfg.MaxHeavyJobs)
	}
	if cfg.PresenceInterval != 4*time.Second {
		t.Fatalf("presence interval=%s", cfg.PresenceInterval)
	}
	if cfg.DeviceDisconnectGrace != 30*time.Second {
		t.Fatalf("device disconnect grace=%s", cfg.DeviceDisconnectGrace)
	}
	if cfg.SchedulerInterval != 30*time.Second {
		t.Fatalf("scheduler interval=%s", cfg.SchedulerInterval)
	}
	if cfg.NetmuxdLogLevel != "warn" {
		t.Fatalf("netmuxd log level=%q", cfg.NetmuxdLogLevel)
	}
	if !cfg.WiFiPowerAssertion {
		t.Fatal("Wi-Fi power assertion must default to enabled")
	}
}

func TestRuntimeConfigCanDisableWiFiPowerAssertion(t *testing.T) {
	cfg, err := loadRuntimeConfig(mapEnv(map[string]string{
		"IPHONEBACKUP_WIFI_POWER_ASSERTION": "false",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WiFiPowerAssertion {
		t.Fatal("Wi-Fi power assertion emergency override should disable it")
	}
}

func TestRuntimeConfigCustomValues(t *testing.T) {
	cfg, err := loadRuntimeConfig(mapEnv(map[string]string{
		"IPHONEBACKUP_LISTEN_ADDR":             "192.0.2.10",
		"PORT":                                 "9000",
		"IPHONEBACKUP_CONFIGS_DIR":             "/srv/iphonebackup/configs",
		"IPHONEBACKUP_BACKUPS_DIR":             "/srv/iphonebackup/backups",
		"IPHONEBACKUP_AUTH_ENABLED":            "true",
		"IPHONEBACKUP_ADMIN_PASSWORD_FILE":     "/run/secrets/iphonebackup-password",
		"IPHONEBACKUP_MAX_HEAVY_JOBS":          "2",
		"IPHONEBACKUP_PRESENCE_INTERVAL":       "15s",
		"IPHONEBACKUP_DEVICE_DISCONNECT_GRACE": "45s",
		"IPHONEBACKUP_SCHEDULER_INTERVAL":      "1m",
		"IPHONEBACKUP_NETMUXD_LOG_LEVEL":       "DEBUG",
		"IPHONEBACKUP_WIFI_POWER_ASSERTION":    "true",
		"IPHONEBACKUP_MIN_FREE_BYTES":          "1048576",
		"IPHONEBACKUP_WEBHOOK_ALLOW_CIDRS":     "192.168.0.0/16,fd00::/8",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddr != "192.0.2.10" || cfg.Port != 9000 {
		t.Fatalf("listen=%s:%d", cfg.ListenAddr, cfg.Port)
	}
	if cfg.ConfigsRoot != "/srv/iphonebackup/configs" || cfg.BackupsRoot != "/srv/iphonebackup/backups" {
		t.Fatalf("paths=%q,%q", cfg.ConfigsRoot, cfg.BackupsRoot)
	}
	if !cfg.AuthEnabled {
		t.Fatalf("auth=%v", cfg.AuthEnabled)
	}
	if cfg.AdminPasswordFile != "/run/secrets/iphonebackup-password" {
		t.Fatalf("password file=%q", cfg.AdminPasswordFile)
	}
	if cfg.MaxHeavyJobs != 2 || cfg.MinFreeBytes != 1048576 {
		t.Fatalf("limits=%d,%d", cfg.MaxHeavyJobs, cfg.MinFreeBytes)
	}
	if len(cfg.WebhookAllowCIDRs) != 2 {
		t.Fatalf("webhook allowlist=%v", cfg.WebhookAllowCIDRs)
	}
	if cfg.DeviceDisconnectGrace != 45*time.Second {
		t.Fatalf("device disconnect grace=%s", cfg.DeviceDisconnectGrace)
	}
	if cfg.NetmuxdLogLevel != "debug" {
		t.Fatalf("netmuxd log level=%q", cfg.NetmuxdLogLevel)
	}
	if !cfg.WiFiPowerAssertion {
		t.Fatal("Wi-Fi power assertion should be enabled")
	}
}

func TestRuntimeConfigRejectsInvalidValues(t *testing.T) {
	tests := []map[string]string{
		{"IPHONEBACKUP_AUTH_ENABLED": "maybe"},
		{"PORT": "0"},
		{"PORT": "65536"},
		{"IPHONEBACKUP_LISTEN_ADDR": "not-an-address"},
		{"IPHONEBACKUP_MAX_HEAVY_JOBS": "0"},
		{"IPHONEBACKUP_MAX_HEAVY_JOBS": "3"},
		{"IPHONEBACKUP_CONFIGS_DIR": "relative"},
		{"IPHONEBACKUP_BACKUPS_DIR": "relative"},
		{"IPHONEBACKUP_ADMIN_PASSWORD_FILE": "relative"},
		{"IPHONEBACKUP_PRESENCE_INTERVAL": "500ms"},
		{"IPHONEBACKUP_DEVICE_DISCONNECT_GRACE": "4s"},
		{"IPHONEBACKUP_SCHEDULER_INTERVAL": "0s"},
		{"IPHONEBACKUP_NETMUXD_LOG_LEVEL": "verbose"},
		{"IPHONEBACKUP_WIFI_BACKEND": "other"},
		{"IPHONEBACKUP_WIFI_POWER_ASSERTION": "yes"},
		{"IPHONEBACKUP_MIN_FREE_BYTES": "-1"},
		{"IPHONEBACKUP_WEBHOOK_ALLOW_CIDRS": "0.0.0.0/0"},
		{"IPHONEBACKUP_WEBHOOK_ALLOW_CIDRS": "not-a-cidr"},
	}
	for _, env := range tests {
		if _, err := loadRuntimeConfig(mapEnv(env)); err == nil {
			t.Fatalf("accepted %#v", env)
		}
	}
}

func TestUsbmuxd2WiFiBackendUsesDefaultMuxSocket(t *testing.T) {
	cfg, err := loadRuntimeConfig(mapEnv(map[string]string{
		"IPHONEBACKUP_WIFI_BACKEND": "usbmuxd2",
	}))
	if err != nil {
		t.Fatal(err)
	}
	app := newApplicationWithRuntime(context.Background(), cfg)

	_, cancel, args, env := app.ideviceCommand(
		context.Background(),
		cmdKindShort,
		networkDevice("NET-USBMUXD2-001"),
		nil,
		cmdIdevicePair,
		[]string{"validate"},
	)
	if cancel != nil {
		defer cancel()
	}
	if !argsHas(args, "-n") {
		t.Fatalf("usbmuxd2 Wi-Fi 网络命令仍必须带 -n，args=%v", args)
	}
	if envHas(env, "USBMUXD_SOCKET_ADDRESS") {
		t.Fatalf("usbmuxd2 Wi-Fi 网络命令必须走默认 socket，env=%v", env)
	}
	if !envHas(env, "OPENSSL_CONF") {
		t.Fatalf("设备 TLS 配置仍应注入，env=%v", env)
	}
}

func TestIdeviceCommandStartupSimpleRead(t *testing.T) {
	for _, state := range []string{"initializing", "degraded", "ready", ""} {
		for _, d := range []*device{usbDevice("READ-DEV"), networkDevice("READ-DEV")} {
			for _, tc := range []struct {
				name, bin string
				extra     []string
			}{
				{"info", cmdIdeviceInfo, []string{"-k", "DeviceName"}},
				{"already_simple", cmdIdeviceInfo, []string{"-s", "-k", "DeviceName"}},
				{"pair", cmdIdevicePair, []string{"validate"}},
				{"backup", cmdIdevicebackup2, []string{"info", "/backups"}},
				{"list", cmdIdeviceID, []string{"-l"}},
			} {
				t.Run("startup="+state+"/"+d.Connection+"/"+tc.name, func(t *testing.T) {
					app := newApplication()
					app.startupState = state
					_, cancel, args, _, err := app.prepareIdeviceCommand(context.Background(), cmdKindShort, d, nil, tc.bin, tc.extra)
					if err != nil {
						t.Fatal(err)
					}
					defer cancel()
					var want []string
					if d.Connection == connectionTypeDesc(connectTypeNetwork) {
						want = append(want, "-n")
					}
					if tc.name != "list" {
						want = append(want, "-u", d.UDID)
					}
					want = append(want, tc.extra...)
					// 未登记或未经 validate 的设备读取信息时都带 -s，不在读取时隐式配对。
					if tc.name == "info" {
						want = append(want, "-s")
					}
					if !slices.Equal(args, want) {
						t.Fatalf("args=%v, want %v", args, want)
					}
				})
			}
		}
	}
}

func TestDeviceInfoStartupSimpleRead(t *testing.T) {
	for _, state := range []string{"initializing", "degraded", "ready", ""} {
		for _, connection := range []string{connectTypeUSB, connectTypeNetwork} {
			for _, pairing := range []string{"", pairingStateChecking, pairingStateFailed, pairingStateWaitingForTrust, pairingStatePaired} {
				t.Run("startup="+state+"/"+connection+"/pairing="+pairing, func(t *testing.T) {
					app := newApplication()
					app.startupState = state
					// 设备信息只对已登记的设备读取。
					app.configs["READ-DEV"] = &backupConfig{UDID: "READ-DEV", RegistrationState: registrationRegistered}
					if pairing != "" {
						app.deviceOperationStates["READ-DEV"] = deviceOperationState{PairingState: pairing}
					}
					d := &device{UDID: "READ-DEV", Connection: connectionTypeDesc(connection)}
					runner := &mockRunner{outputFn: func(bin string, args, _ []string) ([]byte, error) {
						if bin != cmdIdeviceInfo {
							t.Fatalf("信息读取不应调用其他工具: %s", bin)
						}
						switch {
						case argsHasPair(args, "-k", "DeviceName"):
							return []byte("只读设备\n"), nil
						case argsHasPair(args, "-k", "BatteryCurrentCapacity"):
							return []byte("75\n"), nil
						case argsHasPair(args, "-k", "ExternalConnected"):
							return []byte("true\n"), nil
						case argsHas(args, "-x"):
							return []byte(`<plist version="1.0"><dict><key>ProductType</key><string>iPhone15,2</string><key>ProductVersion</key><string>18.0</string></dict></plist>`), nil
						default:
							t.Fatalf("非预期信息读取参数: %v", args)
							return nil, nil
						}
					}}
					app.cmdRunner = runner.run
					app.getDeviceInfo(d)
					if d.Name != "只读设备" || d.DeviceType != "iPhone15,2" || d.Details.ProductVersion != "18.0" ||
						!d.BatteryKnown || d.BatteryLevel != 75 || !d.ChargingKnown || !d.IsCharging {
						t.Fatalf("各启动状态均应能读取设备信息: %+v", d)
					}
					calls := runner.allCalls()
					if len(calls) != 6 {
						t.Fatalf("应读取名称、root、磁盘、无线、电量和充电状态，调用数=%d", len(calls))
					}
					// 真机上 -s 读不到电量、容量等域：只有 validate 成功过的设备才走正常握手。
					wantSimple := 1
					if pairing == pairingStatePaired {
						wantSimple = 0
					}
					for _, call := range calls {
						simpleCount := 0
						for _, arg := range call.args {
							if arg == "-s" {
								simpleCount++
							}
						}
						if simpleCount != wantSimple || !argsHasPair(call.args, "-u", d.UDID) ||
							argsHas(call.args, "-n") != (connection == connectTypeNetwork) {
							t.Fatalf("信息读取的握手方式或设备参数不符: %v", call.args)
						}
					}
				})
			}
		}
	}
}

func TestDeviceInfoHandshakeRequiresRegistrationAndValidation(t *testing.T) {
	for _, tc := range []struct {
		name                string
		registered, removed bool
		pairing             string
		discovery, want     bool
	}{
		{"registered_paired", true, false, pairingStatePaired, false, true},
		{"registered_unvalidated", true, false, "", false, false},
		{"registered_failed", true, false, pairingStateFailed, false, false},
		{"unregistered_paired", false, false, pairingStatePaired, false, false},
		{"removed_paired", true, true, pairingStatePaired, false, false},
		{"discovery_paired", true, false, pairingStatePaired, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newApplication()
			app.startupState = "ready"
			if tc.registered {
				cfg := &backupConfig{UDID: "READ-DEV", RegistrationState: registrationRegistered}
				if tc.removed {
					at := time.Now()
					cfg.RemovedAt = &at
				}
				app.configs["READ-DEV"] = cfg
			}
			if tc.pairing != "" {
				app.deviceOperationStates["READ-DEV"] = deviceOperationState{PairingState: tc.pairing}
			}
			d := usbDevice("READ-DEV")
			if tc.discovery {
				d.registration = &deviceRegistrationAttempt{}
			}
			if got := app.deviceInfoHandshakeAllowed(d); got != tc.want {
				t.Fatalf("handshake=%v, want %v", got, tc.want)
			}
			_, cancel, args, _ := app.ideviceCommand(context.Background(), cmdKindShort, d, nil, cmdIdeviceInfo, []string{"-k", "DeviceName"})
			defer cancel()
			if argsHas(args, "-s") == tc.want {
				t.Fatalf("args=%v", args)
			}
			_, cancel, args, _ = app.ideviceCommand(context.Background(), cmdKindShort, d, nil, cmdIdevicePair, []string{"validate"})
			defer cancel()
			if argsHas(args, "-s") {
				t.Fatalf("非信息读取命令不应带 -s: %v", args)
			}
		})
	}
	if newApplication().deviceInfoHandshakeAllowed(nil) {
		t.Fatal("没有设备时不应放行握手")
	}
}

func TestUnauthenticatedNonLoopbackNeedsExplicitAcknowledgement(t *testing.T) {
	if _, err := loadRuntimeConfig(mapEnv(map[string]string{"IPHONEBACKUP_LISTEN_ADDR": "0.0.0.0"})); err == nil {
		t.Fatal("关闭认证时监听非 loopback 必须显式确认")
	}
	cfg, err := loadRuntimeConfig(mapEnv(map[string]string{
		"IPHONEBACKUP_LISTEN_ADDR": "0.0.0.0", "IPHONEBACKUP_INSECURE_ALLOW_REMOTE": "true",
	}))
	if err != nil || !cfg.InsecureAllowRemote {
		t.Fatalf("显式确认后应允许启动: %+v, %v", cfg, err)
	}
}

func TestRuntimeConfigBuildsAppPaths(t *testing.T) {
	cfg, err := loadRuntimeConfig(mapEnv(map[string]string{
		"IPHONEBACKUP_CONFIGS_DIR": "/srv/config",
		"IPHONEBACKUP_BACKUPS_DIR": "/srv/backup",
	}))
	if err != nil {
		t.Fatal(err)
	}
	paths := newAppPaths(cfg)
	if paths.BackupConfigFile != "/srv/config/backup_configs.json" {
		t.Fatalf("backup config=%q", paths.BackupConfigFile)
	}
	if paths.NotificationConfigFile != "/srv/config/notification_configs.json" {
		t.Fatalf("notification config=%q", paths.NotificationConfigFile)
	}
	if paths.SecretsFile != "/srv/config/secrets.enc" {
		t.Fatalf("secrets=%q", paths.SecretsFile)
	}
}

func TestRunReturnsForCancelledContext(t *testing.T) {
	cfg, err := loadRuntimeConfig(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx, cfg); !errors.Is(err, context.Canceled) {
		t.Fatalf("run error=%v", err)
	}
}

func mapEnv(values map[string]string) func(string) string {
	return func(key string) string {
		return values[key]
	}
}
