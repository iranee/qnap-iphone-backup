package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func saveManualBatteryRequest(app *application, udid, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	app.handleSaveConfig(rr, httptest.NewRequest(http.MethodPost, "/api/save-config/"+udid, bytes.NewBufferString(body)))
	return rr
}

func TestManualMinBatterySavedApartFromDeviceConfig(t *testing.T) {
	app := newConfigPersistenceTestApp(t)
	app.mu.Lock()
	for _, udid := range []string{"MANUAL-A", "MANUAL-B"} {
		app.configs[udid] = &backupConfig{UDID: udid, MinBatteryLevel: 60, OnlyWhenCharging: true, RegistrationState: registrationRegistered}
	}
	app.mu.Unlock()

	if rr := saveManualBatteryRequest(app, "MANUAL-A", `{"manual_min_battery_level":35}`); rr.Code != http.StatusOK {
		t.Fatalf("保存应成功，得到 %d: %s", rr.Code, rr.Body)
	}
	if got := app.manualMinBattery("MANUAL-A"); got != 35 {
		t.Fatalf("手动备份最低电量 = %d，期望 35", got)
	}
	if got := app.manualMinBattery("MANUAL-B"); got != defaultManualMinBattery {
		t.Fatalf("另一台设备被改成 %d", got)
	}
	app.mu.RLock()
	cfg := *app.configs["MANUAL-A"]
	app.mu.RUnlock()
	if cfg.MinBatteryLevel != 60 || !cfg.OnlyWhenCharging {
		t.Fatalf("自动备份的条件被改动：%+v", cfg)
	}

	// 设备配置文件里不能出现这个键，否则旧版本读不了。
	data, err := os.ReadFile(app.configStore.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "manual_min_battery") {
		t.Fatalf("手动备份电量写进了设备配置文件：%s", data)
	}
	var file manualBatteryFile
	data, err = os.ReadFile(app.manualBatteryPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &file); err != nil || file.MinBattery["MANUAL-A"] != 35 || len(file.MinBattery) != 1 {
		t.Fatalf("单独的文件内容不对：%s (%v)", data, err)
	}

	// 0 表示不限制，也要能存、能读回。
	if rr := saveManualBatteryRequest(app, "MANUAL-B", `{"manual_min_battery_level":0}`); rr.Code != http.StatusOK {
		t.Fatalf("保存 0 应成功，得到 %d: %s", rr.Code, rr.Body)
	}
	levels := app.readManualBattery()
	if levels["MANUAL-A"] != 35 || levels["MANUAL-B"] != 0 || len(levels) != 2 {
		t.Fatalf("重新读取结果不对：%v", levels)
	}

	// 重新加载配置后仍然生效。
	app.mu.Lock()
	app.manualMinBatteryLevels = nil
	app.mu.Unlock()
	if err := app.loadConfigs(); err != nil {
		t.Fatal(err)
	}
	if app.manualMinBattery("MANUAL-A") != 35 || app.manualMinBattery("MANUAL-B") != 0 {
		t.Fatal("重新加载后手动备份电量丢失")
	}
}

func TestManualMinBatteryRejectsInvalidValue(t *testing.T) {
	app := newConfigPersistenceTestApp(t)
	app.mu.Lock()
	app.configs["MANUAL-A"] = &backupConfig{UDID: "MANUAL-A", BackupInterval: 24, RegistrationState: registrationRegistered}
	app.mu.Unlock()
	for _, body := range []string{
		`{"manual_min_battery_level":-1}`,
		`{"manual_min_battery_level":101}`,
		`{"manual_min_battery_level":"30"}`,
		`{"manual_min_battery_level":30.5}`,
		`{"manual_min_battery_level":101,"backup_interval":8}`,
	} {
		if rr := saveManualBatteryRequest(app, "MANUAL-A", body); rr.Code != http.StatusBadRequest {
			t.Fatalf("%s 应返回 400，得到 %d: %s", body, rr.Code, rr.Body)
		}
	}
	if _, err := os.Stat(app.manualBatteryPath()); !os.IsNotExist(err) {
		t.Fatalf("无效值不应落盘：%v", err)
	}
	app.mu.RLock()
	interval := app.configs["MANUAL-A"].BackupInterval
	app.mu.RUnlock()
	if interval != 24 || app.manualMinBattery("MANUAL-A") != defaultManualMinBattery {
		t.Fatal("无效请求改动了已有设置")
	}
}

func TestManualMinBatteryLoadToleratesBadFile(t *testing.T) {
	app := newConfigPersistenceTestApp(t)
	if got := app.readManualBattery(); len(got) != 0 {
		t.Fatalf("没有文件时应为空：%v", got)
	}
	for _, content := range []string{"", "not json", `{"min_battery":"oops"}`, `[]`} {
		if err := os.WriteFile(app.manualBatteryPath(), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if got := app.readManualBattery(); len(got) != 0 {
			t.Fatalf("损坏内容 %q 读出了 %v", content, got)
		}
		if err := app.loadConfigs(); err != nil {
			t.Fatalf("损坏的手动备份电量文件拦住了启动：%v", err)
		}
	}
	if err := os.WriteFile(app.manualBatteryPath(), []byte(`{"min_battery":{"GOOD":40,"LOW":-5,"HIGH":150,"bad udid!":30},"future":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	got := app.readManualBattery()
	if len(got) != 1 || got["GOOD"] != 40 {
		t.Fatalf("应只保留有效项：%v", got)
	}
}
