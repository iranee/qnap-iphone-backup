package config_test

import (
	"math"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"iphonebackup/internal/config"
)

func TestLoadDefaults(t *testing.T) {
	cfg, err := config.Load(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}

	if cfg.ListenAddr != "127.0.0.1" {
		t.Fatalf("listen address=%q", cfg.ListenAddr)
	}
	if cfg.PlistMaxMiB != 64 {
		t.Fatalf("plist budget=%d", cfg.PlistMaxMiB)
	}
	if cfg.Port != 8080 {
		t.Fatalf("port=%d", cfg.Port)
	}
	if cfg.ConfigsRoot != "/configs" || cfg.BackupsRoot != "/backups" {
		t.Fatalf("roots=%q,%q", cfg.ConfigsRoot, cfg.BackupsRoot)
	}
	if cfg.WebUIDir != "webui" {
		t.Fatalf("default WebUI directory=%q, want cwd/webui", cfg.WebUIDir)
	}
	if cfg.AuthEnabled {
		t.Fatal("auth must default to disabled")
	}
	if cfg.MaxHeavyJobs != 1 {
		t.Fatalf("max heavy jobs=%d", cfg.MaxHeavyJobs)
	}
	if cfg.InsecureAllowRemote || cfg.AdminPasswordFile != "" || cfg.MinFreeBytes != 0 {
		t.Fatalf("unexpected opt-in defaults: insecure=%v password=%q min-free=%d", cfg.InsecureAllowRemote, cfg.AdminPasswordFile, cfg.MinFreeBytes)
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
	if cfg.WiFiBackend != config.WiFiBackendNetmuxd {
		t.Fatalf("Wi-Fi backend=%q", cfg.WiFiBackend)
	}
	if !cfg.WiFiPowerAssertion {
		t.Fatal("Wi-Fi power assertion must default to enabled")
	}
}

func TestLoadCustomValues(t *testing.T) {
	cfg, err := config.Load(mapEnv(map[string]string{
		"IPHONEBACKUP_LISTEN_ADDR":             "192.0.2.10",
		"PORT":                                 "9000",
		"IPHONEBACKUP_PLIST_MAX_MIB":           "128",
		"IPHONEBACKUP_CONFIGS_DIR":             "/srv/iphonebackup/configs",
		"IPHONEBACKUP_WEBUI_DIR":               "/srv/iphonebackup/webui",
		"IPHONEBACKUP_BACKUPS_DIR":             "/srv/iphonebackup/backups",
		"IPHONEBACKUP_AUTH_ENABLED":            "true",
		"IPHONEBACKUP_ADMIN_PASSWORD_FILE":     "/run/secrets/iphonebackup-password",
		"IPHONEBACKUP_MAX_HEAVY_JOBS":          "2",
		"IPHONEBACKUP_PRESENCE_INTERVAL":       "15s",
		"IPHONEBACKUP_DEVICE_DISCONNECT_GRACE": "45s",
		"IPHONEBACKUP_SCHEDULER_INTERVAL":      "1m",
		"IPHONEBACKUP_NETMUXD_LOG_LEVEL":       "DEBUG",
		"IPHONEBACKUP_WIFI_BACKEND":            "usbmuxd2",
		"IPHONEBACKUP_WIFI_POWER_ASSERTION":    "false",
		"IPHONEBACKUP_MIN_FREE_BYTES":          "1048576",
		"IPHONEBACKUP_WEBHOOK_ALLOW_CIDRS":     "192.168.0.0/16,fd00::/8",
	}))
	if err != nil {
		t.Fatal(err)
	}

	if cfg.ListenAddr != "192.0.2.10" || cfg.Port != 9000 {
		t.Fatalf("listen=%s:%d", cfg.ListenAddr, cfg.Port)
	}
	if cfg.WebUIDir != "/srv/iphonebackup/webui" {
		t.Fatalf("WebUI directory=%q", cfg.WebUIDir)
	}
	if cfg.ConfigsRoot != "/srv/iphonebackup/configs" || cfg.BackupsRoot != "/srv/iphonebackup/backups" {
		t.Fatalf("paths=%q,%q", cfg.ConfigsRoot, cfg.BackupsRoot)
	}
	if !cfg.AuthEnabled || cfg.AdminPasswordFile != "/run/secrets/iphonebackup-password" {
		t.Fatalf("auth=%v password file=%q", cfg.AuthEnabled, cfg.AdminPasswordFile)
	}
	if cfg.PlistMaxMiB != 128 {
		t.Fatalf("plist budget=%d", cfg.PlistMaxMiB)
	}
	if cfg.MaxHeavyJobs != 2 || cfg.MinFreeBytes != 1048576 {
		t.Fatalf("limits=%d,%d", cfg.MaxHeavyJobs, cfg.MinFreeBytes)
	}
	if cfg.PresenceInterval != 15*time.Second || cfg.DeviceDisconnectGrace != 45*time.Second || cfg.SchedulerInterval != time.Minute {
		t.Fatalf("intervals=%s,%s,%s", cfg.PresenceInterval, cfg.DeviceDisconnectGrace, cfg.SchedulerInterval)
	}
	if cfg.NetmuxdLogLevel != "debug" || cfg.WiFiBackend != config.WiFiBackendUSBMuxD2 {
		t.Fatalf("netmuxd=%q backend=%q", cfg.NetmuxdLogLevel, cfg.WiFiBackend)
	}
	if cfg.WiFiPowerAssertion {
		t.Fatal("Wi-Fi power assertion override should disable it")
	}
	wantCIDRs := []netip.Prefix{mustPrefix("192.168.0.0/16"), mustPrefix("fd00::/8")}
	if !reflect.DeepEqual(cfg.WebhookAllowCIDRs, wantCIDRs) {
		t.Fatalf("webhook allowlist=%v", cfg.WebhookAllowCIDRs)
	}
}

func TestLoadNormalizesValidatedValues(t *testing.T) {
	cfg, err := config.Load(mapEnv(map[string]string{
		"IPHONEBACKUP_LISTEN_ADDR":             " 2001:0db8::1 ",
		"PORT":                                 "65535",
		"IPHONEBACKUP_CONFIGS_DIR":             "/srv/iphonebackup/../config",
		"IPHONEBACKUP_BACKUPS_DIR":             "/srv/iphonebackup/../backup",
		"IPHONEBACKUP_AUTH_ENABLED":            " TRUE ",
		"IPHONEBACKUP_ADMIN_PASSWORD_FILE":     "/run/secrets/../iphonebackup-password",
		"IPHONEBACKUP_MAX_HEAVY_JOBS":          "2",
		"IPHONEBACKUP_PRESENCE_INTERVAL":       "10m",
		"IPHONEBACKUP_DEVICE_DISCONNECT_GRACE": "5s",
		"IPHONEBACKUP_SCHEDULER_INTERVAL":      "24h",
		"IPHONEBACKUP_NETMUXD_LOG_LEVEL":       " TRACE ",
		"IPHONEBACKUP_WIFI_BACKEND":            " USBMUXD2 ",
		"IPHONEBACKUP_WIFI_POWER_ASSERTION":    " FALSE ",
		"IPHONEBACKUP_MIN_FREE_BYTES":          "18446744073709551615",
		"IPHONEBACKUP_WEBHOOK_ALLOW_CIDRS":     " 192.168.1.23/16 , fd12:3456::1234/64 ",
	}))
	if err != nil {
		t.Fatal(err)
	}

	if cfg.ListenAddr != "2001:db8::1" || cfg.ServerAddress() != "[2001:db8::1]:65535" {
		t.Fatalf("normalized listen address=%q server=%q", cfg.ListenAddr, cfg.ServerAddress())
	}
	if cfg.ConfigsRoot != "/srv/config" || cfg.BackupsRoot != "/srv/backup" || cfg.AdminPasswordFile != "/run/iphonebackup-password" {
		t.Fatalf("normalized paths=%q,%q,%q", cfg.ConfigsRoot, cfg.BackupsRoot, cfg.AdminPasswordFile)
	}
	if cfg.PresenceInterval != 10*time.Minute || cfg.DeviceDisconnectGrace != 5*time.Second || cfg.SchedulerInterval != 24*time.Hour {
		t.Fatalf("boundary durations=%s,%s,%s", cfg.PresenceInterval, cfg.DeviceDisconnectGrace, cfg.SchedulerInterval)
	}
	if cfg.NetmuxdLogLevel != "trace" || cfg.WiFiBackend != config.WiFiBackendUSBMuxD2 || cfg.WiFiPowerAssertion {
		t.Fatalf("normalized modes=%q,%q,%v", cfg.NetmuxdLogLevel, cfg.WiFiBackend, cfg.WiFiPowerAssertion)
	}
	if cfg.MinFreeBytes != math.MaxUint64 {
		t.Fatalf("min free bytes=%d", cfg.MinFreeBytes)
	}
	wantCIDRs := []netip.Prefix{mustPrefix("192.168.0.0/16"), mustPrefix("fd12:3456::/64")}
	if !reflect.DeepEqual(cfg.WebhookAllowCIDRs, wantCIDRs) {
		t.Fatalf("masked CIDRs=%v", cfg.WebhookAllowCIDRs)
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	tests := []map[string]string{
		{"IPHONEBACKUP_AUTH_ENABLED": "maybe"},
		{"IPHONEBACKUP_INSECURE_ALLOW_REMOTE": "maybe"},
		{"PORT": "0"},
		{"PORT": "65536"},
		{"IPHONEBACKUP_PLIST_MAX_MIB": "0"}, {"IPHONEBACKUP_PLIST_MAX_MIB": "257"}, {"IPHONEBACKUP_PLIST_MAX_MIB": "64MiB"},
		{"IPHONEBACKUP_LISTEN_ADDR": "not-an-address"},
		{"IPHONEBACKUP_MAX_HEAVY_JOBS": "0"},
		{"IPHONEBACKUP_MAX_HEAVY_JOBS": "3"},
		{"IPHONEBACKUP_CONFIGS_DIR": "relative"},
		{"IPHONEBACKUP_WEBUI_DIR": "relative"},
		{"IPHONEBACKUP_WEBUI_DIR": "/"},
		{"IPHONEBACKUP_CONFIGS_DIR": "/"},
		{"IPHONEBACKUP_BACKUPS_DIR": "relative"},
		{"IPHONEBACKUP_BACKUPS_DIR": "/"},
		{"IPHONEBACKUP_ADMIN_PASSWORD_FILE": "relative"},
		{"IPHONEBACKUP_ADMIN_PASSWORD_FILE": "/"},
		{"IPHONEBACKUP_ACCOUNT_FILE": "relative"},
		{"IPHONEBACKUP_ACCOUNT_FILE": "/"},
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
		if _, err := config.Load(mapEnv(env)); err == nil {
			t.Fatalf("accepted %#v", env)
		}
	}
}

func TestLoadAccountFile(t *testing.T) {
	cfg, err := config.Load(mapEnv(nil))
	if err != nil || cfg.AccountFile != "" {
		t.Fatalf("default account file=%q err=%v", cfg.AccountFile, err)
	}
	cfg, err = config.Load(mapEnv(map[string]string{"IPHONEBACKUP_ACCOUNT_FILE": " /share/app/var/../var/account.json "}))
	if err != nil || cfg.AccountFile != "/share/app/var/account.json" {
		t.Fatalf("account file=%q err=%v", cfg.AccountFile, err)
	}
}

func TestLoadPreservesValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{name: "conflicting key sources", env: map[string]string{"IPHONEBACKUP_SECRET_KEY": "not-a-real-key", "IPHONEBACKUP_SECRET_KEY_FILE": "/run/secrets/key"}, want: "IPHONEBACKUP_SECRET_KEY and IPHONEBACKUP_SECRET_KEY_FILE cannot both be configured"},
		{name: "bool", env: map[string]string{"IPHONEBACKUP_AUTH_ENABLED": "maybe"}, want: "IPHONEBACKUP_AUTH_ENABLED must be true or false"},
		{name: "port range", env: map[string]string{"PORT": "0"}, want: "PORT must be between 1 and 65535"},
		{name: "directory root", env: map[string]string{"IPHONEBACKUP_CONFIGS_DIR": "/"}, want: "IPHONEBACKUP_CONFIGS_DIR must not use the filesystem root as a directory"},
		{name: "file root", env: map[string]string{"IPHONEBACKUP_ADMIN_PASSWORD_FILE": "/"}, want: "IPHONEBACKUP_ADMIN_PASSWORD_FILE must not use the filesystem root as a file"},
		{name: "heavy jobs", env: map[string]string{"IPHONEBACKUP_MAX_HEAVY_JOBS": "3"}, want: "IPHONEBACKUP_MAX_HEAVY_JOBS must be between 1 and 2"},
		{name: "presence duration", env: map[string]string{"IPHONEBACKUP_PRESENCE_INTERVAL": "500ms"}, want: "IPHONEBACKUP_PRESENCE_INTERVAL must be between 1s and 10m0s"},
		{name: "log level", env: map[string]string{"IPHONEBACKUP_NETMUXD_LOG_LEVEL": "verbose"}, want: "IPHONEBACKUP_NETMUXD_LOG_LEVEL must be error/warn/info/debug/trace: \"verbose\""},
		{name: "Wi-Fi backend", env: map[string]string{"IPHONEBACKUP_WIFI_BACKEND": "other"}, want: "IPHONEBACKUP_WIFI_BACKEND must be native/netmuxd/usbmuxd2: \"other\""},
		{name: "public CIDR", env: map[string]string{"IPHONEBACKUP_WEBHOOK_ALLOW_CIDRS": "0.0.0.0/0"}, want: "IPHONEBACKUP_WEBHOOK_ALLOW_CIDRS must contain only private CIDRs: \"0.0.0.0/0\""},
		{name: "remote acknowledgement", env: map[string]string{"IPHONEBACKUP_LISTEN_ADDR": "0.0.0.0"}, want: "Listening on a non-loopback address with authentication disabled requires IPHONEBACKUP_INSECURE_ALLOW_REMOTE=true"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := config.Load(mapEnv(tt.env))
			if err == nil || err.Error() != tt.want {
				t.Fatalf("error=%v, want %q", err, tt.want)
			}
		})
	}
}

func TestLoadRequiresAcknowledgementForUnauthenticatedNonLoopback(t *testing.T) {
	if _, err := config.Load(mapEnv(map[string]string{"IPHONEBACKUP_LISTEN_ADDR": "0.0.0.0"})); err == nil {
		t.Fatal("unauthenticated non-loopback listener must require acknowledgement")
	}

	cfg, err := config.Load(mapEnv(map[string]string{
		"IPHONEBACKUP_LISTEN_ADDR":           "0.0.0.0",
		"IPHONEBACKUP_INSECURE_ALLOW_REMOTE": "true",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.InsecureAllowRemote {
		t.Fatal("explicit acknowledgement was not retained")
	}
}

func TestServerAddressJoinsIPv4AndIPv6(t *testing.T) {
	tests := []struct {
		name string
		cfg  config.Runtime
		want string
	}{
		{name: "IPv4", cfg: config.Runtime{ListenAddr: "127.0.0.1", Port: 8080}, want: "127.0.0.1:8080"},
		{name: "IPv6", cfg: config.Runtime{ListenAddr: "::1", Port: 9000}, want: "[::1]:9000"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.ServerAddress(); got != tt.want {
				t.Fatalf("ServerAddress()=%q, want %q", got, tt.want)
			}
		})
	}
}

func TestDefaultAndLoadDoNotShareWebhookAllowCIDRs(t *testing.T) {
	first := config.Default()
	second := config.Default()
	if first.WebhookAllowCIDRs != nil || second.WebhookAllowCIDRs != nil {
		t.Fatalf("default allowlists must remain nil: %v %v", first.WebhookAllowCIDRs, second.WebhookAllowCIDRs)
	}

	env := mapEnv(map[string]string{"IPHONEBACKUP_WEBHOOK_ALLOW_CIDRS": "192.168.0.0/16,fd00::/8"})
	loadedA, err := config.Load(env)
	if err != nil {
		t.Fatal(err)
	}
	loadedB, err := config.Load(env)
	if err != nil {
		t.Fatal(err)
	}
	loadedA.WebhookAllowCIDRs[0] = mustPrefix("172.16.0.0/12")
	if loadedB.WebhookAllowCIDRs[0] == loadedA.WebhookAllowCIDRs[0] {
		t.Fatal("Load results share mutable allowlist backing storage")
	}
}

func TestNewPathsDerivesAllWritablePaths(t *testing.T) {
	paths := config.NewPaths(config.Runtime{
		ConfigsRoot: "/srv/config",
		BackupsRoot: "/srv/backup",
	})
	want := config.Paths{
		PairingDir:             "/srv/config/lockdown",
		RuntimeDir:             "/srv/config/run",
		USBMuxSocket:           "/srv/config/run/usbmuxd.sock",
		WiFiMuxSocket:          "/srv/config/run/netmuxd.sock",
		BackupJobsDir:          "/srv/config/backup-jobs/v1",
		ConfigsRoot:            "/srv/config",
		BackupsRoot:            "/srv/backup",
		BackupBase:             "/srv/backup",
		BackupConfigFile:       "/srv/config/backup_configs.json",
		NotificationConfigFile: "/srv/config/notification_configs.json",
		SecretsFile:            "/srv/config/secrets.enc",
		AuthCredentialsFile:    "/srv/config/auth_credentials.json",
		AuthSessionsFile:       "/srv/config/auth_sessions.json",
		AdminPasswordFile:      "/srv/config/admin_password",
		SecretKeyFile:          "/srv/config/secret_key",
		CSRFSecretFile:         "/srv/config/csrf_secret.json",
	}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths=%+v, want %+v", paths, want)
	}
}

func mapEnv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func mustPrefix(value string) netip.Prefix {
	return netip.MustParsePrefix(value)
}

func TestBackupTimeoutConfiguration(t *testing.T) {
	values := map[string]string{"IPHONEBACKUP_BACKUP_PREPARATION_TIMEOUT": "45m", "IPHONEBACKUP_BACKUP_INACTIVITY_TIMEOUT": "12m", "IPHONEBACKUP_BACKUP_AUTHORIZATION_TIMEOUT": "7m"}
	cfg, err := config.Load(func(key string) string { return values[key] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BackupPreparationTimeout != 45*time.Minute || cfg.BackupInactivityTimeout != 12*time.Minute || cfg.BackupAuthorizationTimeout != 7*time.Minute {
		t.Fatalf("timeouts not loaded: %+v", cfg)
	}
	for key := range values {
		for _, value := range []string{"0", "-1s", "25h", "bad"} {
			_, err := config.Load(func(k string) string {
				if k == key {
					return value
				}
				return ""
			})
			if err == nil {
				t.Errorf("%s=%s should fail startup validation", key, value)
			}
		}
	}
}

func TestSecretKeyRuntimeSources(t *testing.T) {
	for _, values := range []map[string]string{
		{}, {"IPHONEBACKUP_SECRET_KEY": "  ", "IPHONEBACKUP_SECRET_KEY_FILE": ""},
		{"IPHONEBACKUP_SECRET_KEY": "encoded-key"}, {"IPHONEBACKUP_SECRET_KEY_FILE": " /run/secrets/key "},
	} {
		cfg, err := config.Load(mapEnv(values))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.SecretKey != values["IPHONEBACKUP_SECRET_KEY"] || cfg.SecretKeyFile != strings.TrimSpace(values["IPHONEBACKUP_SECRET_KEY_FILE"]) {
			t.Fatal("配置源没有正确解析")
		}
	}
	for _, values := range []map[string]string{
		{"IPHONEBACKUP_SECRET_KEY": "encoded-key", "IPHONEBACKUP_SECRET_KEY_FILE": "/run/secrets/key"},
		{"IPHONEBACKUP_SECRET_KEY_FILE": "relative"}, {"IPHONEBACKUP_SECRET_KEY_FILE": "/"},
	} {
		if _, err := config.Load(mapEnv(values)); err == nil {
			t.Fatal("冲突或非法路径应被拒绝")
		}
	}
}

func TestExplicitSecretFileWhitespaceIsNotUnset(t *testing.T) {
	for _, name := range []string{"IPHONEBACKUP_ADMIN_PASSWORD_FILE", "IPHONEBACKUP_SECRET_KEY_FILE"} {
		t.Run(name, func(t *testing.T) {
			for _, value := range []string{" ", "\t\n"} {
				if _, err := config.Load(mapEnv(map[string]string{name: value})); err == nil {
					t.Fatalf("非空的非法显式%s不能回退默认生成", name)
				}
			}
			if _, err := config.Load(mapEnv(map[string]string{name: ""})); err != nil {
				t.Fatalf("只有空串视为未设置: %v", err)
			}
		})
	}
}
