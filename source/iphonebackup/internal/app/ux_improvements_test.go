package app

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #1：被限制时 handleBackup 同步返回 409 + error_code（不再静默"已开始"）。
func TestHandleBackupGatedReturnsCode(t *testing.T) {
	app := newApplication()
	app.devices["U"] = &device{UDID: "U", IsOnline: true, IsCharging: false, BatteryLevel: 10, BatteryKnown: true, ChargingKnown: true}
	app.configs["U"] = &backupConfig{UDID: "U", OnlyWhenCharging: true, MinBatteryLevel: 20, RegistrationState: registrationRegistered}
	req := httptest.NewRequest("POST", "/api/backup/U", nil)
	rr := httptest.NewRecorder()
	app.handleBackup(rr, req)
	if rr.Code != 409 {
		t.Fatalf("被限制应 409，得到 %d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "low_battery") {
		t.Errorf("响应应含 error_code=low_battery，得到: %s", rr.Body.String())
	}
}

// #1：手动备份的即时拦截原因码（供 handleBackup 同步预检反馈）。
// 自动备份的条件固定设成最严（仅充电、不低于 90%），手动备份只看自己的最低电量。
func TestBackupGateReason(t *testing.T) {
	mk := func(online, charging bool, batt, manualMin int, busy bool) *application {
		app := newApplication()
		app.devices["U"] = &device{UDID: "U", IsOnline: online, IsCharging: charging, BatteryLevel: batt, BatteryKnown: true, ChargingKnown: true}
		app.configs["U"] = &backupConfig{UDID: "U", MinBatteryLevel: 90, OnlyWhenCharging: true, RegistrationState: registrationRegistered}
		if manualMin >= 0 {
			app.manualMinBatteryLevels = map[string]int{"U": manualMin}
		}
		if busy {
			app.backupInProgress["U"] = true
		}
		return app
	}
	cases := []struct {
		name string
		app  *application
		want string
	}{
		{"离线", mk(false, false, 50, 20, false), "offline"},
		{"正忙", mk(true, true, 50, 20, true), "busy"},
		{"未充电但电量够", mk(true, false, 50, 20, false), ""},
		{"电量不足(未接电源)", mk(true, false, 29, 30, false), "low_battery"},
		{"电量刚好够", mk(true, false, 30, 30, false), ""},
		{"电量不足但接着电源", mk(true, true, 10, 30, false), ""},
		{"不限制电量", mk(true, false, 1, 0, false), ""},
		{"没设过按默认 20%：不足", mk(true, false, 19, -1, false), "low_battery"},
		{"没设过按默认 20%：够", mk(true, false, 20, -1, false), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, _, minBattery := c.app.backupGateReason("U")
			if code != c.want {
				t.Errorf("got %q, want %q", code, c.want)
			}
			if code == "low_battery" && minBattery == 90 {
				t.Error("手动备份报出了自动备份的最低电量")
			}
		})
	}
	// 读不到电量和充电状态时不拦
	unknown := mk(true, false, 0, 20, false)
	unknown.devices["U"].BatteryKnown, unknown.devices["U"].ChargingKnown = false, false
	if code, _, _ := unknown.backupGateReason("U"); code != "" {
		t.Errorf("电量和充电状态未知时不应拦截，得到 %q", code)
	}
	// 缺设备 → missing
	if code, _, _ := newApplication().backupGateReason("NOPE"); code != "missing" {
		t.Errorf("缺设备应 missing，得到 %q", code)
	}
}

// #3：备份目录占用空间计算 + 人类可读格式。
func TestDirSizeAndHuman(t *testing.T) {
	dir := t.TempDir()
	// 写两个文件共 3000 字节，含子目录
	if err := os.WriteFile(filepath.Join(dir, "a.bin"), make([]byte, 1000), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "sub")
	os.MkdirAll(sub, 0o755)
	if err := os.WriteFile(filepath.Join(sub, "b.bin"), make([]byte, 2000), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := dirSizeBytes(dir); got != 3000 {
		t.Errorf("dirSizeBytes=%d，期望 3000", got)
	}
	if got := dirSizeBytes(filepath.Join(dir, "nonexistent")); got != 0 {
		t.Errorf("不存在目录应 0，得到 %d", got)
	}

	for _, c := range []struct {
		n    int64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1536, "1.5 KB"},
		{3000, "2.9 KB"},
		{5 * 1024 * 1024, "5.0 MB"},
		{2 * 1024 * 1024 * 1024, "2.0 GB"},
	} {
		if got := humanSize(c.n); got != c.want {
			t.Errorf("humanSize(%d)=%q，期望 %q", c.n, got, c.want)
		}
	}
}
