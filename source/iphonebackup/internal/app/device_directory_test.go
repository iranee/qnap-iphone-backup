package app

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareDeviceDirectoryCreatesExactConfiguredLocation(t *testing.T) {
	a, h, root, _ := sharedDirectoryFixture(t)
	cfg := a.defaultBackupConfig("NEW-DEVICE", "New phone")
	cfg.RegistrationState = registrationRegistered
	cfg.BackupDirectory = filepath.Join(root, "backups", "New phone DEVICE")
	a.configs[cfg.UDID] = cfg
	w := historyRequest(t, a, h, "GET", "/api/directories?path="+url.QueryEscape(cfg.BackupDirectory), nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing directory status: %d %s", w.Code, w.Body)
	}
	var missing map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &missing); err != nil || missing["code"] != "directory_not_found" {
		t.Fatalf("missing directory response: %s %v", w.Body, err)
	}
	if _, err := os.Stat(cfg.BackupDirectory); !os.IsNotExist(err) {
		t.Fatal("GET created a directory")
	}
	for range 2 {
		w = historyRequest(t, a, h, "POST", "/api/directories", map[string]string{"device_id": cfg.UDID, "expected_path": cfg.BackupDirectory})
		if w.Code != http.StatusOK {
			t.Fatalf("prepare: %d %s", w.Code, w.Body)
		}
		w = historyRequest(t, a, h, "GET", "/api/directories?path="+url.QueryEscape(cfg.BackupDirectory), nil)
		if w.Code != http.StatusOK {
			t.Fatalf("browse prepared directory: %d %s", w.Code, w.Body)
		}
	}
	entries, err := os.ReadDir(cfg.BackupDirectory)
	if err != nil || len(entries) != 1 || entries[0].Name() != portableConfigName(cfg.UDID) {
		t.Fatalf("preparation did not leave exactly the portable configuration: %v %v", entries, err)
	}
	if cfg.AutoBackupEnabled || cfg.RestoreEnabled {
		t.Fatal("preparation changed task permissions")
	}
}

func TestPrepareDeviceDirectoryRejectsStaleUnknownBusyAndOutside(t *testing.T) {
	for _, scenario := range []string{"stale", "unknown", "unregistered", "removed", "busy", "outside", "mixed-request"} {
		t.Run(scenario, func(t *testing.T) {
			a, h, root, outside := sharedDirectoryFixture(t)
			cfg := a.defaultBackupConfig("NEW-DEVICE", "New phone")
			cfg.RegistrationState = registrationRegistered
			cfg.BackupDirectory = filepath.Join(root, "not-created")
			a.configs[cfg.UDID] = cfg
			body := map[string]string{"device_id": cfg.UDID, "expected_path": cfg.BackupDirectory}
			switch scenario {
			case "stale":
				body["expected_path"] = filepath.Join(root, "old")
			case "unknown":
				delete(a.configs, cfg.UDID)
			case "unregistered":
				cfg.RegistrationState = ""
			case "removed":
				now := a.nowTime()
				cfg.RemovedAt = &now
			case "busy":
				a.backupInProgress[cfg.UDID] = true
			case "outside":
				cfg.BackupDirectory = filepath.Join(outside, "not-created")
				body["expected_path"] = cfg.BackupDirectory
			case "mixed-request":
				body["path"], body["name"] = root, "extra"
			}
			w := historyRequest(t, a, h, "POST", "/api/directories", body)
			if w.Code < 400 {
				t.Fatalf("invalid preparation accepted: %d %s", w.Code, w.Body)
			}
			for _, path := range []string{cfg.BackupDirectory, body["expected_path"], filepath.Join(root, "extra")} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("rejected request touched %s", path)
				}
			}
		})
	}
}
