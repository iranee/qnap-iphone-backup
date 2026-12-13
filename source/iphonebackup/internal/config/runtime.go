// Package config parses and validates immutable process configuration.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

const (
	defaultListenAddr        = "127.0.0.1"
	defaultPort              = 8080
	defaultConfigsRoot       = "/configs"
	defaultBackupsRoot       = "/backups"
	defaultMaxHeavyJobs      = 1
	maxHeavyJobs             = 2
	defaultPresenceInterval  = 4 * time.Second
	defaultDisconnectGrace   = 30 * time.Second
	defaultSchedulerInterval = 30 * time.Second
	defaultNetmuxdLogLevel   = "warn"
	defaultToolsDir          = "/usr/local/bin"
	defaultOpenSSLConfig     = "/etc/ssl/iphonebackup-openssl.cnf"
)

const (
	WiFiBackendNative   = "native"
	WiFiBackendNetmuxd  = "netmuxd"
	WiFiBackendUSBMuxD2 = "usbmuxd2"
)

// Runtime 是进程启动时一次性解析并校验的运行配置。
// 运行期间不得重新读取环境变量；后续模块只接收该不可变值。
type Runtime struct {
	Timezone                     string
	Location                     *time.Location
	ListenAddr                   string
	Port                         int
	ConfigsRoot                  string
	BackupsRoot                  string
	ShareConfigFile              string
	StorageConfigFile            string
	VolumeConfigFile             string
	WebUIDir                     string
	PairingDir                   string
	RuntimeDir                   string
	AuthEnabled                  bool
	EnableExperimentalOperations bool
	InsecureAllowRemote          bool
	AdminPasswordFile            string
	AccountFile                  string
	SecretKey                    string
	SecretKeyFile                string
	MaxHeavyJobs                 int
	PlistMaxMiB                  int
	PresenceInterval             time.Duration
	DeviceDisconnectGrace        time.Duration
	BackupPreparationTimeout     time.Duration
	BackupInactivityTimeout      time.Duration
	BackupAuthorizationTimeout   time.Duration
	SchedulerInterval            time.Duration
	NetmuxdLogLevel              string
	WiFiBackend                  string
	WiFiPowerAssertion           bool
	MinFreeBytes                 uint64
	WebhookAllowCIDRs            []netip.Prefix
	// ToolsDir 与 OpenSSLConfig 默认沿用容器镜像布局；非容器部署可指到应用私有目录。
	ToolsDir      string
	LiveMediaTool string
	OpenSSLConfig string
	// DefaultLocale 非空时，未显式选择语言的请求使用它，而不再按浏览器语言推断。
	DefaultLocale string
}

// Default 返回一份独立的默认运行配置。
func Default() Runtime {
	location, _ := time.LoadLocation("Asia/Shanghai")
	return Runtime{
		Timezone:                     "Asia/Shanghai",
		Location:                     location,
		ListenAddr:                   defaultListenAddr,
		Port:                         defaultPort,
		ConfigsRoot:                  defaultConfigsRoot,
		BackupsRoot:                  defaultBackupsRoot,
		WebUIDir:                     "webui",
		AuthEnabled:                  false,
		EnableExperimentalOperations: false,
		MaxHeavyJobs:                 defaultMaxHeavyJobs,
		PlistMaxMiB:                  64,
		PresenceInterval:             defaultPresenceInterval,
		DeviceDisconnectGrace:        defaultDisconnectGrace,
		BackupPreparationTimeout:     30 * time.Minute,
		BackupInactivityTimeout:      10 * time.Minute,
		BackupAuthorizationTimeout:   5 * time.Minute,
		SchedulerInterval:            defaultSchedulerInterval,
		NetmuxdLogLevel:              defaultNetmuxdLogLevel,
		WiFiBackend:                  WiFiBackendNetmuxd,
		WiFiPowerAssertion:           true,
		ToolsDir:                     defaultToolsDir,
		OpenSSLConfig:                defaultOpenSSLConfig,
	}
}

// Load 从给定的环境读取函数加载并校验运行配置。
func Load(getenv func(string) string) (Runtime, error) {
	cfg := Default()
	var err error

	if value := strings.TrimSpace(getenv("TZ")); value != "" {
		// 只接受明确的 IANA 名称，避免 Local 或文件路径依赖宿主机配置。
		if value == "Local" || strings.Contains(value, "..") || strings.HasPrefix(value, "/") || strings.Contains(value, "\\") {
			return Runtime{}, fmt.Errorf("TZ: expected an IANA timezone name, got %q", value)
		}
		cfg.Location, err = time.LoadLocation(value)
		if err != nil {
			return Runtime{}, fmt.Errorf("TZ: %w", err)
		}
		cfg.Timezone = value
	}

	if value := strings.TrimSpace(getenv("IPHONEBACKUP_LISTEN_ADDR")); value != "" {
		addr, parseErr := netip.ParseAddr(value)
		if parseErr != nil {
			return Runtime{}, fmt.Errorf("IPHONEBACKUP_LISTEN_ADDR: %w", parseErr)
		}
		cfg.ListenAddr = addr.String()
	}

	if value := strings.TrimSpace(getenv("PORT")); value != "" {
		cfg.Port, err = parseIntRange("PORT", value, 1, 65535)
		if err != nil {
			return Runtime{}, err
		}
	}

	if value := strings.TrimSpace(getenv("IPHONEBACKUP_CONFIGS_DIR")); value != "" {
		cfg.ConfigsRoot, err = cleanAbsolutePath("IPHONEBACKUP_CONFIGS_DIR", value, false)
		if err != nil {
			return Runtime{}, err
		}
	}
	if value := strings.TrimSpace(getenv("IPHONEBACKUP_BACKUPS_DIR")); value != "" {
		cfg.BackupsRoot, err = cleanAbsolutePath("IPHONEBACKUP_BACKUPS_DIR", value, false)
		if err != nil {
			return Runtime{}, err
		}
	}

	if value := strings.TrimSpace(getenv("IPHONEBACKUP_WEBUI_DIR")); value != "" {
		cfg.WebUIDir, err = cleanAbsolutePath("IPHONEBACKUP_WEBUI_DIR", value, false)
		if err != nil {
			return Runtime{}, err
		}
	}

	if value := strings.TrimSpace(getenv("IPHONEBACKUP_SHARE_CONFIG")); value != "" {
		cfg.ShareConfigFile, err = cleanAbsolutePath("IPHONEBACKUP_SHARE_CONFIG", value, true)
		if err != nil {
			return Runtime{}, err
		}
	}

	if value := strings.TrimSpace(getenv("IPHONEBACKUP_STORAGE_CONFIG")); value != "" {
		cfg.StorageConfigFile, err = cleanAbsolutePath("IPHONEBACKUP_STORAGE_CONFIG", value, true)
		if err != nil {
			return Runtime{}, err
		}
		if cfg.ShareConfigFile == "" {
			return Runtime{}, errors.New("IPHONEBACKUP_STORAGE_CONFIG requires IPHONEBACKUP_SHARE_CONFIG")
		}
	}

	if value := strings.TrimSpace(getenv("IPHONEBACKUP_VOLUME_CONFIG")); value != "" {
		cfg.VolumeConfigFile, err = cleanAbsolutePath("IPHONEBACKUP_VOLUME_CONFIG", value, true)
		if err != nil {
			return Runtime{}, err
		}
	}

	if value := strings.TrimSpace(getenv("IPHONEBACKUP_AUTH_ENABLED")); value != "" {
		cfg.AuthEnabled, err = parseStrictBool("IPHONEBACKUP_AUTH_ENABLED", value)
		if err != nil {
			return Runtime{}, err
		}
	}
	if value := strings.TrimSpace(getenv("IPHONEBACKUP_ENABLE_EXPERIMENTAL_OPERATIONS")); value != "" {
		cfg.EnableExperimentalOperations, err = parseStrictBool("IPHONEBACKUP_ENABLE_EXPERIMENTAL_OPERATIONS", value)
		if err != nil {
			return Runtime{}, err
		}
	}
	if value := strings.TrimSpace(getenv("IPHONEBACKUP_INSECURE_ALLOW_REMOTE")); value != "" {
		cfg.InsecureAllowRemote, err = parseStrictBool("IPHONEBACKUP_INSECURE_ALLOW_REMOTE", value)
		if err != nil {
			return Runtime{}, err
		}
	}

	if raw := getenv("IPHONEBACKUP_ADMIN_PASSWORD_FILE"); raw != "" {
		value := strings.TrimSpace(raw)
		cfg.AdminPasswordFile, err = cleanAbsolutePath("IPHONEBACKUP_ADMIN_PASSWORD_FILE", value, true)
		if err != nil {
			return Runtime{}, err
		}
	}
	// 设置后改由用户在网页里自建用户名和密码，不再生成管理员密码文件。
	if value := strings.TrimSpace(getenv("IPHONEBACKUP_ACCOUNT_FILE")); value != "" {
		cfg.AccountFile, err = cleanAbsolutePath("IPHONEBACKUP_ACCOUNT_FILE", value, true)
		if err != nil {
			return Runtime{}, err
		}
	}

	cfg.SecretKey = getenv("IPHONEBACKUP_SECRET_KEY")
	if raw := getenv("IPHONEBACKUP_SECRET_KEY_FILE"); raw != "" {
		value := strings.TrimSpace(raw)
		cfg.SecretKeyFile, err = cleanAbsolutePath("IPHONEBACKUP_SECRET_KEY_FILE", value, true)
		if err != nil {
			return Runtime{}, err
		}
	}
	if cfg.SecretKey != "" && cfg.SecretKeyFile != "" {
		return Runtime{}, errors.New("IPHONEBACKUP_SECRET_KEY and IPHONEBACKUP_SECRET_KEY_FILE cannot both be configured")
	}

	if value := strings.TrimSpace(getenv("IPHONEBACKUP_MAX_HEAVY_JOBS")); value != "" {
		cfg.MaxHeavyJobs, err = parseIntRange("IPHONEBACKUP_MAX_HEAVY_JOBS", value, 1, maxHeavyJobs)
		if err != nil {
			return Runtime{}, err
		}
	}

	if value := strings.TrimSpace(getenv("IPHONEBACKUP_PLIST_MAX_MIB")); value != "" {
		cfg.PlistMaxMiB, err = parseIntRange("IPHONEBACKUP_PLIST_MAX_MIB", value, 1, 256)
		if err != nil {
			return Runtime{}, err
		}
	}

	if value := strings.TrimSpace(getenv("IPHONEBACKUP_PRESENCE_INTERVAL")); value != "" {
		cfg.PresenceInterval, err = parseDurationRange("IPHONEBACKUP_PRESENCE_INTERVAL", value, time.Second, 10*time.Minute)
		if err != nil {
			return Runtime{}, err
		}
	}
	if value := strings.TrimSpace(getenv("IPHONEBACKUP_DEVICE_DISCONNECT_GRACE")); value != "" {
		cfg.DeviceDisconnectGrace, err = parseDurationRange("IPHONEBACKUP_DEVICE_DISCONNECT_GRACE", value, 5*time.Second, 10*time.Minute)
		if err != nil {
			return Runtime{}, err
		}
	}
	for _, item := range []struct {
		name   string
		target *time.Duration
	}{
		{"IPHONEBACKUP_BACKUP_PREPARATION_TIMEOUT", &cfg.BackupPreparationTimeout},
		{"IPHONEBACKUP_BACKUP_INACTIVITY_TIMEOUT", &cfg.BackupInactivityTimeout},
		{"IPHONEBACKUP_BACKUP_AUTHORIZATION_TIMEOUT", &cfg.BackupAuthorizationTimeout},
	} {
		if value := strings.TrimSpace(getenv(item.name)); value != "" {
			*item.target, err = parseDurationRange(item.name, value, time.Second, 24*time.Hour)
			if err != nil {
				return Runtime{}, err
			}
		}
	}
	if value := strings.TrimSpace(getenv("IPHONEBACKUP_SCHEDULER_INTERVAL")); value != "" {
		cfg.SchedulerInterval, err = parseDurationRange("IPHONEBACKUP_SCHEDULER_INTERVAL", value, time.Second, 24*time.Hour)
		if err != nil {
			return Runtime{}, err
		}
	}
	if value := strings.ToLower(strings.TrimSpace(getenv("IPHONEBACKUP_NETMUXD_LOG_LEVEL"))); value != "" {
		switch value {
		case "error", "warn", "info", "debug", "trace":
			cfg.NetmuxdLogLevel = value
		default:
			return Runtime{}, fmt.Errorf("IPHONEBACKUP_NETMUXD_LOG_LEVEL must be error/warn/info/debug/trace: %q", value)
		}
	}
	if value := strings.ToLower(strings.TrimSpace(getenv("IPHONEBACKUP_WIFI_BACKEND"))); value != "" {
		switch value {
		case WiFiBackendNative, WiFiBackendNetmuxd, WiFiBackendUSBMuxD2:
			cfg.WiFiBackend = value
		default:
			return Runtime{}, fmt.Errorf("IPHONEBACKUP_WIFI_BACKEND must be native/netmuxd/usbmuxd2: %q", value)
		}
	}
	if value := strings.TrimSpace(getenv("IPHONEBACKUP_WIFI_POWER_ASSERTION")); value != "" {
		cfg.WiFiPowerAssertion, err = parseStrictBool("IPHONEBACKUP_WIFI_POWER_ASSERTION", value)
		if err != nil {
			return Runtime{}, err
		}
	}

	if value := strings.TrimSpace(getenv("IPHONEBACKUP_MIN_FREE_BYTES")); value != "" {
		cfg.MinFreeBytes, err = strconv.ParseUint(value, 10, 64)
		if err != nil {
			return Runtime{}, fmt.Errorf("IPHONEBACKUP_MIN_FREE_BYTES: %w", err)
		}
	}
	if value := strings.TrimSpace(getenv("IPHONEBACKUP_WEBHOOK_ALLOW_CIDRS")); value != "" {
		for _, item := range strings.Split(value, ",") {
			prefix, parseErr := netip.ParsePrefix(strings.TrimSpace(item))
			if parseErr != nil || !prefix.Addr().IsPrivate() {
				return Runtime{}, fmt.Errorf("IPHONEBACKUP_WEBHOOK_ALLOW_CIDRS must contain only private CIDRs: %q", item)
			}
			cfg.WebhookAllowCIDRs = append(cfg.WebhookAllowCIDRs, prefix.Masked())
		}
	}

	if value := strings.TrimSpace(getenv("IPHONEBACKUP_TOOLS_DIR")); value != "" {
		cfg.ToolsDir, err = cleanAbsolutePath("IPHONEBACKUP_TOOLS_DIR", value, false)
		if err != nil {
			return Runtime{}, err
		}
	}
	if value := strings.TrimSpace(getenv("IPHONEBACKUP_LIVE_MEDIA_TOOL")); value != "" {
		cfg.LiveMediaTool, err = cleanAbsolutePath("IPHONEBACKUP_LIVE_MEDIA_TOOL", value, false)
		if err != nil {
			return Runtime{}, err
		}
	}
	if value := strings.TrimSpace(getenv("IPHONEBACKUP_OPENSSL_CONF")); value != "" {
		cfg.OpenSSLConfig, err = cleanAbsolutePath("IPHONEBACKUP_OPENSSL_CONF", value, true)
		if err != nil {
			return Runtime{}, err
		}
	}
	if value := strings.TrimSpace(getenv("IPHONEBACKUP_DEFAULT_LOCALE")); value != "" {
		switch value {
		case "zh-CN", "en":
			cfg.DefaultLocale = value
		default:
			return Runtime{}, fmt.Errorf("IPHONEBACKUP_DEFAULT_LOCALE must be zh-CN or en: %q", value)
		}
	}

	for _, item := range []struct {
		name   string
		target *string
	}{
		{"IPHONEBACKUP_PAIRING_DIR", &cfg.PairingDir},
		{"IPHONEBACKUP_RUNTIME_DIR", &cfg.RuntimeDir},
	} {
		if value := strings.TrimSpace(getenv(item.name)); value != "" {
			*item.target, err = cleanAbsolutePath(item.name, value, false)
			if err != nil {
				return Runtime{}, err
			}
		}
	}
	if cfg.WiFiBackend == WiFiBackendNative {
		paths := NewPaths(cfg)
		if len(filepath.Join(paths.RuntimeDir, "w-4294967295", "mux")) > 103 {
			return Runtime{}, errors.New("IPHONEBACKUP_RUNTIME_DIR is too long for private Unix sockets")
		}
	}

	listenAddr, _ := netip.ParseAddr(cfg.ListenAddr)
	if !cfg.AuthEnabled && !listenAddr.IsLoopback() && !cfg.InsecureAllowRemote {
		return Runtime{}, errors.New("Listening on a non-loopback address with authentication disabled requires IPHONEBACKUP_INSECURE_ALLOW_REMOTE=true")
	}
	return cfg, nil
}

// ServerAddress 返回适用于 net/http 的监听地址。
func (cfg Runtime) ServerAddress() string {
	return net.JoinHostPort(cfg.ListenAddr, strconv.Itoa(cfg.Port))
}

func parseStrictBool(name, value string) (bool, error) {
	switch strings.ToLower(value) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("%s must be true or false", name)
	}
}

func parseIntRange(name, value string, min, max int) (int, error) {
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	if parsed < min || parsed > max {
		return 0, fmt.Errorf("%s must be between %d and %d", name, min, max)
	}
	return parsed, nil
}

func parseDurationRange(name, value string, min, max time.Duration) (time.Duration, error) {
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	if parsed < min || parsed > max {
		return 0, fmt.Errorf("%s must be between %s and %s", name, min, max)
	}
	return parsed, nil
}

func cleanAbsolutePath(name, value string, allowFile bool) (string, error) {
	if !filepath.IsAbs(value) {
		return "", fmt.Errorf("%s must be an absolute path", name)
	}
	cleaned := filepath.Clean(value)
	if cleaned == string(filepath.Separator) {
		kind := "directory"
		if allowFile {
			kind = "file"
		}
		return "", fmt.Errorf("%s must not use the filesystem root as a %s", name, kind)
	}
	return cleaned, nil
}
