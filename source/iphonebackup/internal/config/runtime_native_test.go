package config_test

import (
	"strings"
	"testing"

	"iphonebackup/internal/config"
)

func TestNativeDeploymentDefaultsKeepContainerLayout(t *testing.T) {
	cfg, err := config.Load(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ToolsDir != "/usr/local/bin" || cfg.OpenSSLConfig != "/etc/ssl/iphonebackup-openssl.cnf" || cfg.DefaultLocale != "" {
		t.Fatalf("defaults: tools=%q openssl=%q locale=%q", cfg.ToolsDir, cfg.OpenSSLConfig, cfg.DefaultLocale)
	}
}

func TestNativeDeploymentOverrides(t *testing.T) {
	cfg, err := config.Load(mapEnv(map[string]string{
		"IPHONEBACKUP_TOOLS_DIR":       "/share/vol/.qpkg/iPhoneBackup/bin/",
		"IPHONEBACKUP_LIVE_MEDIA_TOOL": "/share/vol/.qpkg/iPhoneBackup/bin/idevicemedia",
		"IPHONEBACKUP_OPENSSL_CONF":    "/share/vol/.qpkg/iPhoneBackup/etc/iphonebackup-openssl.cnf",
		"IPHONEBACKUP_DEFAULT_LOCALE":  "zh-CN",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ToolsDir != "/share/vol/.qpkg/iPhoneBackup/bin" {
		t.Fatalf("tools dir=%q", cfg.ToolsDir)
	}
	if cfg.OpenSSLConfig != "/share/vol/.qpkg/iPhoneBackup/etc/iphonebackup-openssl.cnf" {
		t.Fatalf("openssl config=%q", cfg.OpenSSLConfig)
	}
	if cfg.LiveMediaTool != "/share/vol/.qpkg/iPhoneBackup/bin/idevicemedia" {
		t.Fatalf("live media tool=%q", cfg.LiveMediaTool)
	}
	if cfg.DefaultLocale != "zh-CN" {
		t.Fatalf("default locale=%q", cfg.DefaultLocale)
	}
}

func TestNativeDeploymentLocaleIsBilingual(t *testing.T) {
	for _, value := range []string{"zh-CN", "en", "ja", "de", "fr", "es", "corrupt", "%E0%A4%A", "auto"} {
		t.Run(value, func(t *testing.T) {
			cfg, err := config.Load(mapEnv(map[string]string{"IPHONEBACKUP_DEFAULT_LOCALE": value}))
			if value == "zh-CN" || value == "en" {
				if err != nil || cfg.DefaultLocale != value {
					t.Fatalf("locale=%q error=%v, want %q", cfg.DefaultLocale, err, value)
				}
			} else if err == nil || !strings.Contains(err.Error(), "IPHONEBACKUP_DEFAULT_LOCALE must be zh-CN or en") {
				t.Fatalf("unsupported locale %q: error=%v", value, err)
			}
		})
	}
}

func TestNativeDeploymentRejectsInvalidValues(t *testing.T) {
	for name, tc := range map[string]struct{ key, value, want string }{
		"relative tools dir":   {"IPHONEBACKUP_TOOLS_DIR", "bin", "IPHONEBACKUP_TOOLS_DIR must be an absolute path"},
		"root tools dir":       {"IPHONEBACKUP_TOOLS_DIR", "/", "IPHONEBACKUP_TOOLS_DIR must not use the filesystem root"},
		"relative media tool":  {"IPHONEBACKUP_LIVE_MEDIA_TOOL", "bin/idevicemedia", "IPHONEBACKUP_LIVE_MEDIA_TOOL must be an absolute path"},
		"root media tool":      {"IPHONEBACKUP_LIVE_MEDIA_TOOL", "/", "IPHONEBACKUP_LIVE_MEDIA_TOOL must not use the filesystem root"},
		"relative openssl":     {"IPHONEBACKUP_OPENSSL_CONF", "openssl.cnf", "IPHONEBACKUP_OPENSSL_CONF must be an absolute path"},
		"unsupported locale":   {"IPHONEBACKUP_DEFAULT_LOCALE", "fr", "IPHONEBACKUP_DEFAULT_LOCALE must be zh-CN or en"},
		"non canonical locale": {"IPHONEBACKUP_DEFAULT_LOCALE", "zh", "IPHONEBACKUP_DEFAULT_LOCALE must be zh-CN or en"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := config.Load(mapEnv(map[string]string{tc.key: tc.value}))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v, want %q", err, tc.want)
			}
		})
	}
}
