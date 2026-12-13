package app

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type forgetCommandLog struct {
	mu    sync.Mutex
	calls []string
	err   error
}

func (l *forgetCommandLog) run(_ context.Context, name string, args, _ []string) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, filepath.Base(name)+" "+strings.Join(args, " "))
	return []byte("stub"), l.err
}

func (l *forgetCommandLog) unpairCalls() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	count := 0
	for _, call := range l.calls {
		if strings.HasPrefix(call, "idevicepair ") && strings.HasSuffix(call, " unpair") {
			count++
		}
	}
	return count
}

func newForgetTestApp(t *testing.T, udid string) (*application, *forgetCommandLog, string, string) {
	t.Helper()
	app, cfg := newDeviceRemovalTestApp(t, udid)
	app.paths.PairingDir = filepath.Join(t.TempDir(), "lockdown")
	if err := os.MkdirAll(app.paths.PairingDir, 0700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(app.paths.PairingDir, udid+".plist")
	for _, path := range []string{record, filepath.Join(app.paths.PairingDir, "OTHER-PHONE.plist"), filepath.Join(app.paths.PairingDir, "SystemConfiguration.plist")} {
		if err := os.WriteFile(path, []byte("record"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	backup := filepath.Join(cfg.BackupDirectory, udid, "Manifest.db")
	if err := os.MkdirAll(filepath.Dir(backup), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backup, []byte("backup"), 0600); err != nil {
		t.Fatal(err)
	}
	log := &forgetCommandLog{}
	app.cmdRunner = log.run
	return app, log, record, backup
}

func assertForgotten(t *testing.T, app *application, udid, record, backup string) {
	t.Helper()
	if _, err := os.Lstat(record); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("配对记录应已删除: %v", err)
	}
	for _, name := range []string{"OTHER-PHONE.plist", "SystemConfiguration.plist"} {
		if _, err := os.Lstat(filepath.Join(app.paths.PairingDir, name)); err != nil {
			t.Fatalf("不得动其他记录 %s: %v", name, err)
		}
	}
	if _, err := os.Lstat(backup); err != nil {
		t.Fatalf("备份文件必须保留: %v", err)
	}
	saved, err := app.configStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := saved[udid]; ok {
		t.Fatal("落盘配置里仍有这台设备")
	}
	app.mu.RLock()
	defer app.mu.RUnlock()
	if app.configs[udid] != nil || app.devices[udid] != nil || app.deviceRemovalPending[udid] {
		t.Fatalf("内存里仍有这台设备: config=%v device=%v pending=%v", app.configs[udid], app.devices[udid], app.deviceRemovalPending[udid])
	}
}

func TestForgetDeviceDeletesPairingRecordAndConfigButKeepsBackups(t *testing.T) {
	const udid = "FORGET-USB-ONLINE"
	app, log, record, backup := newForgetTestApp(t, udid)
	if err := app.forgetDevice(context.Background(), udid); err != nil {
		t.Fatal(err)
	}
	if log.unpairCalls() != 1 {
		t.Fatalf("USB 在线时应让手机解除信任一次: %v", log.calls)
	}
	assertForgotten(t, app, udid, record, backup)
	if err := app.forgetDevice(context.Background(), udid); !errors.Is(err, errDeviceNotFound) {
		t.Fatalf("已彻底移除的设备再次移除应提示找不到，得到 %v", err)
	}
}

func TestForgetDeviceSucceedsWhenPhoneRefusesUnpair(t *testing.T) {
	const udid = "FORGET-UNPAIR-FAILS"
	app, log, record, backup := newForgetTestApp(t, udid)
	log.err = errors.New("lockdown error")
	if err := app.forgetDevice(context.Background(), udid); err != nil {
		t.Fatalf("手机端解除失败不应挡住移除: %v", err)
	}
	assertForgotten(t, app, udid, record, backup)
}

func TestForgetHiddenOrOfflineDeviceDoesNotCallPhone(t *testing.T) {
	const udid = "FORGET-HIDDEN"
	app, log, record, backup := newForgetTestApp(t, udid)
	if _, err := app.removeDevice(udid); err != nil {
		t.Fatal(err)
	}
	if err := app.forgetDevice(context.Background(), udid); err != nil {
		t.Fatal(err)
	}
	if log.unpairCalls() != 0 {
		t.Fatalf("设备不在线时不应调用手机: %v", log.calls)
	}
	assertForgotten(t, app, udid, record, backup)
}

func TestForgetDeviceKnownOnlyByPairingRecord(t *testing.T) {
	const udid = "FORGET-RECORD-ONLY"
	app, _, record, backup := newForgetTestApp(t, udid)
	if err := app.configStore.Delete(udid); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	delete(app.configs, udid)
	delete(app.devices, udid)
	app.mu.Unlock()
	if err := app.forgetDevice(context.Background(), udid); err != nil {
		t.Fatal(err)
	}
	assertForgotten(t, app, udid, record, backup)
}

func TestForgetDeviceRefusesWhileBackupRuns(t *testing.T) {
	const udid = "FORGET-BUSY"
	app, log, record, _ := newForgetTestApp(t, udid)
	app.mu.Lock()
	app.backupInProgress[udid] = true
	app.mu.Unlock()
	if err := app.forgetDevice(context.Background(), udid); !errors.Is(err, errDeviceBusy) {
		t.Fatalf("备份进行中应拒绝，得到 %v", err)
	}
	if _, err := os.Lstat(record); err != nil {
		t.Fatalf("被拒绝时不得删除配对记录: %v", err)
	}
	app.mu.RLock()
	kept, pending := app.configs[udid] != nil, app.deviceRemovalPending[udid]
	app.mu.RUnlock()
	if !kept || pending || len(log.calls) != 0 {
		t.Fatalf("被拒绝时不得改动任何状态: kept=%v pending=%v calls=%v", kept, pending, log.calls)
	}
}

func TestForgetDeviceRejectsUnknownAndInvalid(t *testing.T) {
	app, _, _, _ := newForgetTestApp(t, "FORGET-KNOWN")
	if err := app.forgetDevice(context.Background(), "FORGET-UNKNOWN"); !errors.Is(err, errDeviceNotFound) {
		t.Fatalf("未知设备应提示找不到，得到 %v", err)
	}
	if err := app.forgetDevice(context.Background(), "../escape"); err == nil {
		t.Fatal("非法设备标识必须拒绝")
	}
}

func TestBackupConfigStoreDeleteLeavesOthersUntouched(t *testing.T) {
	const udid = "FORGET-STORE"
	app, cfg := newDeviceRemovalTestApp(t, udid)
	other := cfg
	other.UDID = "FORGET-STORE-OTHER"
	if err := app.configStore.Put(other); err != nil {
		t.Fatal(err)
	}
	if err := app.configStore.Delete(udid); err != nil {
		t.Fatal(err)
	}
	if err := app.configStore.Delete(udid); err != nil {
		t.Fatalf("重复删除应无事发生: %v", err)
	}
	saved, err := app.configStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := saved[udid]; ok || saved[other.UDID].UDID != other.UDID {
		t.Fatalf("只应去掉指定设备: %+v", saved)
	}
}

func TestHandleForgetDeviceContract(t *testing.T) {
	const udid = "FORGET-HTTP"
	app, _, record, backup := newForgetTestApp(t, udid)
	app.csrfManager = &csrfManager{token: removalTestCSRFToken}
	// 接口成功后会在后台刷新一次设备，等它结束再让临时目录清理。
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Sleep(100 * time.Millisecond); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			app.mu.RLock()
			idle := app.connectionTasks == 0
			app.mu.RUnlock()
			if idle {
				return
			}
		}
	})
	handler := app.setupRoutes()
	for _, tc := range []struct {
		name   string
		method string
		path   string
		csrf   bool
		status int
	}{
		{"错误方法", http.MethodGet, "/api/forget-device/" + udid, false, http.StatusMethodNotAllowed},
		{"缺少 CSRF", http.MethodPost, "/api/forget-device/" + udid, false, http.StatusForbidden},
		{"非法 UDID", http.MethodPost, "/api/forget-device/not%20valid", true, http.StatusBadRequest},
		{"不存在设备", http.MethodPost, "/api/forget-device/VALID-NOT-FOUND", true, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := deviceRemovalRequest(handler, tc.method, tc.path, tc.csrf)
			if rr.Code != tc.status {
				t.Fatalf("应返回 %d，得到 %d: %s", tc.status, rr.Code, rr.Body.String())
			}
		})
	}
	if _, err := os.Lstat(record); err != nil {
		t.Fatalf("被拒绝的请求不得删除配对记录: %v", err)
	}
	rr := deviceRemovalRequest(handler, http.MethodPost, "/api/forget-device/"+udid, true)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"message_code":"api.device_forgotten"`) {
		t.Fatalf("彻底移除应返回 200 和专用提示: %d %s", rr.Code, rr.Body.String())
	}
	assertForgotten(t, app, udid, record, backup)
}
