package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// 把缓存设成插电前的旧值，再让设备查询返回给定的电量和电源状态；返回查询次数。
func stalePowerTestApp(t *testing.T, battery string, plugged string, readErr error) (*application, *atomic.Int32) {
	t.Helper()
	app := newBackupControlTestApp(t)
	d := app.devices["CONTROL"]
	d.BatteryLevel, d.IsCharging = 17, false
	// 自动备份的条件设成最严；手动备份不看它们，按自己的默认 20% 判断。
	app.configs["CONTROL"].MinBatteryLevel, app.configs["CONTROL"].OnlyWhenCharging = 90, true
	var reads atomic.Int32
	app.cmdRunner = func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
		if bin != cmdIdeviceInfo {
			return nil, nil
		}
		reads.Add(1)
		if readErr != nil {
			return nil, readErr
		}
		if argsHasPair(args, "-k", "BatteryCurrentCapacity") {
			return []byte(battery + "\n"), nil
		}
		if argsHasPair(args, "-k", "ExternalConnected") {
			return []byte(plugged + "\n"), nil
		}
		return nil, nil
	}
	return app, &reads
}

func TestRefreshDevicePowerReplacesStaleCache(t *testing.T) {
	for _, onlyWhenCharging := range []bool{false, true} {
		app, reads := stalePowerTestApp(t, "18", "true", nil)
		app.configs["CONTROL"].OnlyWhenCharging = onlyWhenCharging
		if code, _, _ := app.backupGateReason("CONTROL"); code != "low_battery" {
			t.Fatalf("旧缓存应被拦为 low_battery，得到 %q", code)
		}
		app.refreshDevicePower(context.Background(), "CONTROL")
		d := app.devices["CONTROL"]
		if reads.Load() != 2 || d.BatteryLevel != 18 || !d.IsCharging || !d.BatteryKnown || !d.ChargingKnown {
			t.Fatalf("现读结果没有写回：reads=%d device=%+v", reads.Load(), d)
		}
		if code, battery, _ := app.backupGateReason("CONTROL"); code != "" || battery != 18 {
			t.Fatalf("接上电源后 18%% 仍被拦：code=%q battery=%d", code, battery)
		}
	}
}

func TestRefreshDevicePowerKeepsCacheWhenUnreadable(t *testing.T) {
	app, reads := stalePowerTestApp(t, "", "", errors.New("device busy"))
	app.refreshDevicePower(context.Background(), "CONTROL")
	d := app.devices["CONTROL"]
	if reads.Load() != 2 || d.BatteryLevel != 17 || d.IsCharging || !d.BatteryKnown || !d.ChargingKnown {
		t.Fatalf("读不到时改写了缓存：reads=%d device=%+v", reads.Load(), d)
	}

	app, reads = stalePowerTestApp(t, "18", "true", nil)
	app.devices["CONTROL"].IsOnline = false
	app.refreshDevicePower(context.Background(), "CONTROL")
	if reads.Load() != 0 || app.devices["CONTROL"].BatteryLevel != 17 {
		t.Fatalf("离线设备不应查询：reads=%d", reads.Load())
	}
	app.refreshDevicePower(context.Background(), "MISSING")
}

func TestManualBackupRereadsPowerBeforeBlocking(t *testing.T) {
	post := func(app *application) (*httptest.ResponseRecorder, map[string]any) {
		rr := httptest.NewRecorder()
		app.handleBackup(rr, httptest.NewRequest(http.MethodPost, "/api/backup/CONTROL", nil))
		var body map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("响应不是 JSON：%s", rr.Body.String())
		}
		return rr, body
	}

	// 仍然没接电源：现读后按新电量拦下，不启动任务。
	app, reads := stalePowerTestApp(t, "18", "false", nil)
	rr, body := post(app)
	if rr.Code != http.StatusConflict || body["error_code"] != "low_battery" || body["battery"] != float64(18) || body["min_battery"] != float64(20) {
		t.Fatalf("未接电源应按现读电量拦下：%d %v", rr.Code, body)
	}
	if reads.Load() != 2 || app.backupInProgress["CONTROL"] || app.backupSem.inUse() != 0 {
		t.Fatalf("拦下前没有现读，或留下了任务占用：reads=%d", reads.Load())
	}

	// 已接上电源而缓存还是旧值：现读后放行。
	app, reads = stalePowerTestApp(t, "18", "true", nil)
	rr, body = post(app)
	if rr.Code != http.StatusAccepted || body["backup_job_id"] == "" {
		t.Fatalf("接上电源后应开始备份：%d %v", rr.Code, body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for app.backupSem.inUse() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("备份任务没有结束")
		}
		time.Sleep(time.Millisecond)
	}
	if got := app.buildStatusSnapshot().Devices[0]; got.BackupState != backupStateSucceeded || got.LastBackupMessageCode != "" {
		t.Fatalf("接着电源的低电量手动备份没有完成：%+v", got)
	}

	// 缓存本来就放行时不额外查询设备。
	app, reads = stalePowerTestApp(t, "18", "true", nil)
	app.devices["CONTROL"].BatteryLevel = 60
	if code, _, _ := app.backupGateReason("CONTROL"); code != "" || reads.Load() != 0 {
		t.Fatalf("放行判断不应查询设备：code=%q reads=%d", code, reads.Load())
	}
}
