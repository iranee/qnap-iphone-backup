package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandleHomeRendersFromCache(t *testing.T) {
	app := newApplication()
	if err := app.loadWebUI(); err != nil {
		t.Fatal(err)
	}
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		t.Fatal("首页及状态读取不得同步执行设备命令")
		return nil, nil
	}
	app.networkIPLookup = func(context.Context) (map[string]string, error) {
		t.Fatal("首页及状态读取不得同步查找网络设备")
		return nil, nil
	}
	app.devices["U-CACHE"] = &device{UDID: "U-CACHE", Name: "缓存里的iPad", DeviceType: "iPad", IsOnline: true, BatteryLevel: 77, BatteryKnown: true}
	app.configs["U-CACHE"] = &backupConfig{UDID: "U-CACHE", BackupDirectory: "/backups", RegistrationState: registrationRegistered}
	w := httptest.NewRecorder()
	app.handleNext(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `src="/static/js/app.js`) {
		t.Fatalf("首页未返回外置入口：%d", w.Code)
	}
	if strings.Contains(w.Body.String(), "U-CACHE") || strings.Contains(w.Body.String(), "缓存里的iPad") {
		t.Fatal("首页壳不得内嵌设备状态；状态必须从 API 缓存读取")
	}
	w = httptest.NewRecorder()
	app.handleStatus(w, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	var snapshot statusSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || len(snapshot.Devices) != 1 {
		t.Fatalf("缓存状态未返回：%d %s", w.Code, w.Body.String())
	}
	device := snapshot.Devices[0]
	if device.UDID != "U-CACHE" || device.Name != "缓存里的iPad" || device.Battery != 77 || !device.BatteryKnown {
		t.Fatalf("缓存设备字段改变：%+v", device)
	}
}
