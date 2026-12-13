package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPortableConfigSavedBesideBackupAndUpdated(t *testing.T) {
	a, _, root, _ := sharedDirectoryFixture(t)
	cfg := a.defaultBackupConfig("PORTABLE-DEVICE", "Travel phone")
	cfg.RegistrationState = registrationRegistered
	cfg.BackupDirectory = root
	cfg.AutoBackupEnabled, cfg.RestoreEnabled = true, true
	cfg.NetworkAddress = "192.0.2.123"
	cfg.LastBackup = a.nowTime()
	for _, name := range []string{"Travel phone", "New name"} {
		cfg.Name = name
		if err := a.configStore.Put(*cfg); err != nil {
			t.Fatal(err)
		}
		if err := a.configStore.portableError(cfg.UDID); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(root, portableConfigName(cfg.UDID)))
		if err != nil {
			t.Fatal(err)
		}
		var portable portableDeviceConfig
		if err := decodeStrictJSON(data, &portable); err != nil || portable.Name != name || portable.SchemaVersion != 1 || portable.Format != "iphonebackup.device" {
			t.Fatalf("portable settings mismatch: %+v %v", portable, err)
		}
		var fields map[string]any
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"registration_state", "backup_directory", "network_address", "auto_backup_enabled", "restore_enabled", "last_backup", "credential_ref", "password"} {
			if _, exists := fields[field]; exists {
				t.Fatalf("nonportable field exported: %s", field)
			}
		}
		if strings.Contains(string(data), root) || strings.Contains(string(data), cfg.NetworkAddress) {
			t.Fatal("host-specific settings leaked")
		}
	}
	other := *cfg
	other.UDID = "PORTABLE-OTHER"
	if err := a.configStore.Put(other); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, portableConfigName(cfg.UDID))); err != nil {
		t.Fatal("another device overwrote portable settings")
	}
}

func TestPortableConfigMissingDirectoryDoesNotCreateIt(t *testing.T) {
	a, _, root, _ := sharedDirectoryFixture(t)
	cfg := a.defaultBackupConfig("PORTABLE-MISSING", "Phone")
	cfg.RegistrationState = registrationRegistered
	cfg.BackupDirectory = filepath.Join(root, "not-created")
	if err := a.configStore.Put(*cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.BackupDirectory); !os.IsNotExist(err) {
		t.Fatal("configuration save created a missing backup directory")
	}
	if err := a.configStore.portableError(cfg.UDID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing directory not recorded: %v", err)
	}
}

func TestPortableConfigFailureDoesNotUndoMainSaveAndCanRetry(t *testing.T) {
	a, h, root, _ := sharedDirectoryFixture(t)
	cfg := a.defaultBackupConfig("PORTABLE-FAILURE", "Phone")
	cfg.RegistrationState = registrationRegistered
	cfg.BackupDirectory = root
	a.configs[cfg.UDID] = cfg
	write := a.configStore.syncPortable
	a.configStore.syncPortable = func(backupConfig) error { return errors.New("synthetic write failure") }
	if err := a.configStore.Put(*cfg); err != nil {
		t.Fatalf("portable failure reported committed primary save as failed: %v", err)
	}
	data, err := os.ReadFile(a.configStore.path)
	if err != nil || !strings.Contains(string(data), cfg.UDID) {
		t.Fatal("primary configuration not saved")
	}
	w := historyRequest(t, a, h, "GET", "/api/webui-config/"+cfg.UDID, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "portable_config_error") {
		t.Fatalf("portable save failure is invisible: %d %s", w.Code, w.Body)
	}
	a.configStore.syncPortable = write
	if err := a.configStore.Put(*cfg); err != nil || a.configStore.portableError(cfg.UDID) != nil {
		t.Fatalf("retry did not clear failure: %v", err)
	}
	w = historyRequest(t, a, h, "GET", "/api/webui-config/"+cfg.UDID, nil)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "portable_config_error") {
		t.Fatalf("stale warning after successful retry: %d %s", w.Code, w.Body)
	}
}

func TestPortableConfigRejectsSymlinkAndDoesNotTouchUnregistered(t *testing.T) {
	a, _, root, outside := sharedDirectoryFixture(t)
	cfg := a.defaultBackupConfig("PORTABLE-LINK", "Phone")
	cfg.RegistrationState = registrationRegistered
	cfg.BackupDirectory = root
	evidence := filepath.Join(outside, "evidence")
	if err := os.WriteFile(evidence, []byte("unchanged"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(evidence, filepath.Join(root, portableConfigName(cfg.UDID))); err != nil {
		t.Fatal(err)
	}
	if err := a.syncPortableConfig(*cfg); err == nil {
		t.Fatal("portable symlink accepted")
	}
	data, err := os.ReadFile(evidence)
	if err != nil || string(data) != "unchanged" {
		t.Fatal("symlink destination modified")
	}
	cfg.UDID, cfg.RegistrationState = "PORTABLE-UNKNOWN", ""
	if err := a.syncPortableConfig(*cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, portableConfigName(cfg.UDID))); !os.IsNotExist(err) {
		t.Fatal("unregistered configuration exported")
	}
	cfg.RegistrationState = registrationRegistered
	now := a.nowTime()
	cfg.RemovedAt = &now
	if err := a.syncPortableConfig(*cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, portableConfigName(cfg.UDID))); !os.IsNotExist(err) {
		t.Fatal("removed device configuration exported")
	}
}
