package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"iphonebackup/internal/i18n"
)

func TestApplyRuntimeConfigRelocatesTools(t *testing.T) {
	saved := []string{cmdIdeviceID, cmdIdevicePair, cmdIdeviceInfo, cmdIdevicebackup2, cmdIdeviceAssertion, cmdUSBMuxd, cmdNetmuxd, cmdAddDevice, cmdPlistutil, cmdSQLite3, opensslConfPath}
	savedDirs := []string{dirConfigs, dirBackups, dirBackupBase, configFile, notificationConfigFile}
	t.Cleanup(func() {
		cmdIdeviceID, cmdIdevicePair, cmdIdeviceInfo, cmdIdevicebackup2, cmdIdeviceAssertion = saved[0], saved[1], saved[2], saved[3], saved[4]
		cmdUSBMuxd, cmdNetmuxd, cmdAddDevice, cmdPlistutil, cmdSQLite3, opensslConfPath = saved[5], saved[6], saved[7], saved[8], saved[9], saved[10]
		dirConfigs, dirBackups, dirBackupBase, configFile, notificationConfigFile = savedDirs[0], savedDirs[1], savedDirs[2], savedDirs[3], savedDirs[4]
		i18n.SetDefaultLocale("")
	})

	cfg, err := loadRuntimeConfig(mapEnv(map[string]string{
		"IPHONEBACKUP_TOOLS_DIR":      "/opt/app/bin",
		"IPHONEBACKUP_OPENSSL_CONF":   "/opt/app/etc/iphonebackup-openssl.cnf",
		"IPHONEBACKUP_DEFAULT_LOCALE": "zh-CN",
	}))
	if err != nil {
		t.Fatal(err)
	}
	previousLocale := i18n.DefaultLocale()
	applyRuntimeConfig(cfg)

	for name, got := range map[string]string{
		"idevice_id": cmdIdeviceID, "idevicepair": cmdIdevicePair, "ideviceinfo": cmdIdeviceInfo,
		"idevicebackup2": cmdIdevicebackup2, "ideviceassertion": cmdIdeviceAssertion, "usbmuxd": cmdUSBMuxd,
		"netmuxd": cmdNetmuxd, "add_device": cmdAddDevice, "plistutil": cmdPlistutil, "sqlite3": cmdSQLite3,
	} {
		if want := "/opt/app/bin/" + name; got != want {
			t.Errorf("%s path=%q, want %q", name, got, want)
		}
	}
	if opensslConfPath != "/opt/app/etc/iphonebackup-openssl.cnf" {
		t.Errorf("openssl config=%q", opensslConfPath)
	}
	if i18n.DefaultLocale() != previousLocale {
		t.Errorf("runtime config mutated global locale: %q", i18n.DefaultLocale())
	}
}

func TestLocaleMiddlewarePublishesDeploymentDefault(t *testing.T) {
	t.Cleanup(func() { i18n.SetDefaultLocale("") })
	handler := localeMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	serve := func(method, cookie string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/", nil)
		r.Header.Set("Accept-Language", "en-US")
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "iphonebackup_lang", Value: cookie})
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, r)
		return rr
	}

	if rr := serve(http.MethodGet, ""); rr.Header().Get("Content-Language") != "en" || rr.Header().Get("Set-Cookie") != "" {
		t.Fatalf("without a deployment default the browser language applies and no cookie is set: %v", rr.Header())
	}

	i18n.SetDefaultLocale("zh-CN")
	rr := serve(http.MethodGet, "")
	if rr.Header().Get("Content-Language") != "zh-CN" {
		t.Fatalf("content language=%q", rr.Header().Get("Content-Language"))
	}
	cookies := rr.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "iphonebackup_lang" || cookies[0].Value != "zh-CN" || cookies[0].Path != "/" || cookies[0].HttpOnly {
		t.Fatalf("cookies=%v", cookies)
	}
	if rr := serve(http.MethodGet, "en"); rr.Header().Get("Content-Language") != "en" || rr.Header().Get("Set-Cookie") != "" {
		t.Fatalf("an explicit choice must win and stay untouched: %v", rr.Header())
	}
	if rr := serve(http.MethodPost, ""); rr.Header().Get("Set-Cookie") != "" {
		t.Fatalf("only page loads publish the default: %v", rr.Header())
	}
}

func TestDevicesNeverShareABackupDirectory(t *testing.T) {
	root := t.TempDir()
	app := &application{configs: map[string]*backupConfig{}}
	udids := []string{"00008110-000A1B2C3D4E801E", "00008120-001C2D3E4F5A601F", "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678"}
	seen := map[string]string{}
	for _, udid := range udids {
		app.configs[udid] = &backupConfig{BackupDirectory: root}
		path := app.deviceBackupPath(udid)
		if path == "" || filepath.Base(path) != udid {
			t.Fatalf("backup path for %s = %q", udid, path)
		}
		if rel, err := filepath.Rel(root, path); err != nil || rel == "." || filepath.IsAbs(rel) || rel[:1] == "." {
			t.Fatalf("backup path %q escapes %q", path, root)
		}
		if other, ok := seen[path]; ok {
			t.Fatalf("%s and %s share %q", udid, other, path)
		}
		seen[path] = udid
	}
}
