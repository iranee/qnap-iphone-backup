package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOfflineDeviceStatusPreservesBackupAndPairingEvidence(t *testing.T) {
	app := newApplication()
	lastBackup := time.Date(2026, 6, 1, 2, 0, 0, 0, beijingLocation)
	app.devices["U-OFF"] = &device{UDID: "U-OFF", Name: "旧iPad", IsOnline: false, LastBackup: lastBackup}
	app.devices["U-ON"] = &device{UDID: "U-ON", Name: "在线iPhone", IsOnline: true, Connection: connectionTypeDesc(connectTypeUSB), BatteryLevel: 80, BatteryKnown: true}
	app.deviceOperationStates["U-OFF"] = deviceOperationState{PairingState: pairingStatePaired}
	// 只有已登记的设备才进入状态快照。
	for _, udid := range []string{"U-OFF", "U-ON"} {
		app.configs[udid] = &backupConfig{UDID: udid, RegistrationState: registrationRegistered}
	}
	w := httptest.NewRecorder()
	app.handleStatus(w, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	var snapshot statusSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || len(snapshot.Devices) != 2 {
		t.Fatalf("设备状态错误：%d %s", w.Code, w.Body.String())
	}
	for _, status := range snapshot.Devices {
		switch status.UDID {
		case "U-OFF":
			if status.Online || status.OperationsAvailable || status.LastBackupAt != app.formatTimestamp(lastBackup) || status.PairingState != pairingStatePaired || status.BatteryKnown {
				t.Fatalf("离线设备证据被改变：%+v", status)
			}
		case "U-ON":
			if !status.Online || status.Battery != 80 || !status.BatteryKnown || status.LastBackupAt != "" {
				t.Fatalf("不同设备状态混合：%+v", status)
			}
		default:
			t.Fatalf("出现未登记设备：%+v", status)
		}
	}
}

func TestHomeDoesNotEmbedPrivateDeviceCache(t *testing.T) {
	app := newLoginTestApp(t)
	app.devices["U-PRIVATE"] = &device{UDID: "U-PRIVATE", Name: "PRIVATE-PHONE"}
	app.configs["U-PRIVATE"] = &backupConfig{UDID: "U-PRIVATE", BackupDirectory: "/private/path"}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.SetBasicAuth("iPhoneBackup", "correct-password")
	w := httptest.NewRecorder()
	app.setupRoutes().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("首页应正常打开，得到 %d", w.Code)
	}
	for _, private := range []string{"U-PRIVATE", "PRIVATE-PHONE", "/private/path"} {
		if strings.Contains(w.Body.String(), private) {
			t.Errorf("首页壳泄漏设备缓存 %q", private)
		}
	}
}

func TestClassicPageIsRemoved(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/classic", nil)
	r.SetBasicAuth("iPhoneBackup", "correct-password")
	w := httptest.NewRecorder()
	newLoginTestApp(t).setupRoutes().ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("/classic 应返回 404，得到 %d", w.Code)
	}
}
