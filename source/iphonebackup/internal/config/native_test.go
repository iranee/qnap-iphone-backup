package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNativePaths(t *testing.T) {
	values := map[string]string{"IPHONEBACKUP_WIFI_BACKEND": "native", "IPHONEBACKUP_CONFIGS_DIR": "/data/configs", "IPHONEBACKUP_RUNTIME_DIR": "/application/run", "IPHONEBACKUP_PAIRING_DIR": "/data/lockdown"}
	cfg, err := Load(func(key string) string { return values[key] })
	if err != nil {
		t.Fatal(err)
	}
	paths := NewPaths(cfg)
	if paths.PairingDir != "/data/lockdown" || paths.RuntimeDir != "/application/run" || paths.USBMuxSocket != "/application/run/usbmuxd.sock" || paths.WiFiMuxSocket != "/application/run/netmuxd.sock" {
		t.Fatalf("private paths mismatch: %+v", paths)
	}
	delete(values, "IPHONEBACKUP_RUNTIME_DIR")
	delete(values, "IPHONEBACKUP_PAIRING_DIR")
	cfg, err = Load(func(key string) string { return values[key] })
	if err != nil {
		t.Fatal(err)
	}
	paths = NewPaths(cfg)
	if paths.PairingDir != filepath.Join(cfg.ConfigsRoot, "lockdown") || paths.RuntimeDir != filepath.Join(cfg.ConfigsRoot, "run") {
		t.Fatal("defaults escaped configs directory")
	}
}

func TestNativePathRejections(t *testing.T) {
	for _, test := range []struct{ key, value string }{
		{"IPHONEBACKUP_RUNTIME_DIR", "relative"}, {"IPHONEBACKUP_PAIRING_DIR", "/"}, {"IPHONEBACKUP_RUNTIME_DIR", "/" + strings.Repeat("x", 100)},
	} {
		values := map[string]string{"IPHONEBACKUP_WIFI_BACKEND": "native", test.key: test.value}
		if _, err := Load(func(key string) string { return values[key] }); err == nil {
			t.Fatalf("invalid %s accepted", test.key)
		}
	}
}
