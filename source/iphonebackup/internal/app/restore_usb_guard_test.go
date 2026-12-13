package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRefreshDetailsLeavesPhoneBeingRestoredAlone(t *testing.T) {
	const udid = "SYNTHETIC-DETAILS"
	app := newDeviceDetailsTestApp()
	app.startupState = "ready"
	app.devices[udid] = &device{UDID: udid, Connection: connectTypeUSB, IsOnline: true, BatteryLevel: 80, BatteryKnown: true}
	app.backupInProgress[udid] = true
	app.restoreTargets[udid] = true
	var calls atomic.Int32
	details := deviceDetailsTestSuccessRunner(t)
	app.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
		calls.Add(1)
		return details(ctx, bin, args, env)
	}
	app.refreshDetails()
	if calls.Load() != 0 {
		t.Fatalf("还原期间仍向手机发了 %d 条查询", calls.Load())
	}
	if d := app.devices[udid]; d.BatteryLevel != 80 || !d.BatteryKnown {
		t.Fatalf("旧数值被清掉: %+v", d)
	}
	delete(app.restoreTargets, udid)
	app.refreshDetails()
	if calls.Load() == 0 {
		t.Fatal("备份占用期间的详情读取不应被一并停掉")
	}
}

func TestEncryptionStatusLeavesPhoneBeingRestoredAlone(t *testing.T) {
	app := nativeTestApp(t)
	id := "a" + strings.Repeat("0", 39)
	addOnlineDevice(app, id, connectionTypeDesc(connectTypeUSB))
	app.restoreTargets[id] = true
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		t.Error("还原期间不应查询加密状态")
		return []byte("true"), nil
	}
	w := httptest.NewRecorder()
	app.handleEncryptionStatus(w, httptest.NewRequest(http.MethodGet, "/api/encryption-status/"+id, nil))
	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result["online"] != true || result["unknown"] != true {
		t.Fatalf("status=%d %s: %v", w.Code, w.Body.String(), err)
	}
}

func TestUSBDiscoveryStartRefusedWhileRestoring(t *testing.T) {
	app := discoveryTestApp(t)
	post := func(action, token string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		body := fmt.Sprintf(`{"action":%q,"token":%q,"expected_token":""}`, action, token)
		app.handleUSBDiscovery(w, httptest.NewRequest(http.MethodPost, "/api/usb-discovery", strings.NewReader(body)))
		return w
	}
	app.restoreTargets["TARGET"] = true
	w := post("start", discoveryA)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"code":"usb_discovery_restore_busy"`) || !strings.Contains(w.Body.String(), `"usb_discovery"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	// 页面在开启失败后会补发一次停止；没有开着的窗口时它也不该惊动 USB 服务。
	if w = post("stop", discoveryA); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(app.paths.RuntimeDir, "usb-discovery.request")); !os.IsNotExist(err) {
		t.Fatalf("还原期间没有窗口却写入了发现请求: %v", err)
	}
	delete(app.restoreTargets, "TARGET")
	if w = post("start", discoveryA); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	app.restoreTargets["TARGET"] = true
	if w = post("stop", discoveryA); w.Code != 202 || discoveryRequestFile(t, app) != "0\n"+discoveryStopToken(discoveryA)+"\n" {
		t.Fatal(w.Code, w.Body.String(), discoveryRequestFile(t, app))
	}
}

func TestRestoreClosesOpenUSBDiscoveryWindow(t *testing.T) {
	app := discoveryTestApp(t)
	app.closeUSBDiscoveryForRestore()
	if _, err := os.Stat(filepath.Join(app.paths.RuntimeDir, "usb-discovery.request")); !os.IsNotExist(err) {
		t.Fatalf("没有窗口时不应写发现请求: %v", err)
	}
	mustDiscovery(t, app, "start", discoveryA, "")
	acknowledgeDiscovery(t, app)
	app.restoreTargets["TARGET"] = true
	app.closeUSBDiscoveryForRestore()
	if got := discoveryRequestFile(t, app); got != "0\n"+discoveryStopToken(discoveryA)+"\n" {
		t.Fatalf("窗口没有关闭: %q", got)
	}
	if status := app.usbDiscoverySnapshot(); status.Requested || status.ExpiresAt != 0 {
		t.Fatalf("%+v", status)
	}
}

func TestCompleteRestoreMarksTargetOnlyWhileRunning(t *testing.T) {
	a, _, _ := completeRestoreFixture(t)
	wrote, finish := make(chan struct{}), make(chan struct{})
	original := a.streamCmdRunner
	a.streamCmdRunner = streamRunnerFunc(func(ctx context.Context, name string, args, env []string, stdout, stderr io.Writer) error {
		if name != cmdIdevicebackup2 || len(args) == 1 && args[0] == "--version" {
			return original.Run(ctx, name, args, env, stdout, stderr)
		}
		close(wrote)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return original.Run(ctx, name, args, env, stdout, stderr)
	})
	marked := func() bool {
		a.mu.RLock()
		defer a.mu.RUnlock()
		return a.restoreTargets["TARGET"]
	}
	w := restoreJSONRequest(t, a, a.handleRestoreStart, "/api/restore-start", map[string]any{"confirmation": restorePreviewToken(t, a), "confirm": true})
	if w.Code != 202 || !marked() {
		t.Fatalf("start=%d marked=%t %s", w.Code, marked(), w.Body.String())
	}
	select {
	case <-wrote:
	case <-time.After(5 * time.Second):
		close(finish)
		t.Fatal("tool did not start")
	}
	stillMarked := marked()
	close(finish)
	a.restoreWorkers.Wait()
	if !stillMarked || marked() || len(a.restoreTargets) != 0 {
		t.Fatalf("running=%t after=%t", stillMarked, marked())
	}
}

func usbRestoreHoldPresent(t *testing.T, app *application) bool {
	t.Helper()
	info, err := os.Lstat(filepath.Join(app.paths.RuntimeDir, usbRestoreHoldFile))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil && info.Mode().IsRegular()
}

func TestUSBRestoreHoldFollowsRunningRestores(t *testing.T) {
	app := nativeTestApp(t)
	first := app.holdUSBForRestore()
	second := app.holdUSBForRestore()
	if !usbRestoreHoldPresent(t, app) {
		t.Fatal("写手机期间没有保持标记")
	}
	first()
	if !usbRestoreHoldPresent(t, app) {
		t.Fatal("还有一台在写，标记被提前删掉")
	}
	second()
	if usbRestoreHoldPresent(t, app) || app.usbRestoreHolds != 0 {
		t.Fatalf("写完后标记还在，计数 %d", app.usbRestoreHolds)
	}
}

func TestUSBRestoreHoldAlignedBeforeUSBStart(t *testing.T) {
	app := nativeTestApp(t)
	path := filepath.Join(app.paths.RuntimeDir, usbRestoreHoldFile)
	if err := os.WriteFile(path, []byte("1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := app.syncUSBRestoreHold(); err != nil || usbRestoreHoldPresent(t, app) {
		t.Fatalf("上次异常退出留下的标记没有删掉: %v", err)
	}
	release := app.holdUSBForRestore()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := app.syncUSBRestoreHold(); err != nil || !usbRestoreHoldPresent(t, app) {
		t.Fatalf("还原在写手机时重启 USB 服务，标记没有补回: %v", err)
	}
	release()
	if usbRestoreHoldPresent(t, app) {
		t.Fatal("写完后标记还在")
	}
}

func TestCompleteRestoreHoldsUSBOnlyWhileWritingPhone(t *testing.T) {
	a, _, _ := completeRestoreFixture(t)
	a.runtimeConfig.WiFiBackend = wifiBackendNative
	a.paths.RuntimeDir = t.TempDir()
	var beforeTool, duringTool atomic.Bool
	original := a.streamCmdRunner
	a.streamCmdRunner = streamRunnerFunc(func(ctx context.Context, name string, args, env []string, stdout, stderr io.Writer) error {
		if name == cmdIdevicebackup2 {
			if len(args) == 1 && args[0] == "--version" {
				beforeTool.Store(usbRestoreHoldPresent(t, a))
			} else {
				duringTool.Store(usbRestoreHoldPresent(t, a))
			}
		}
		return original.Run(ctx, name, args, env, stdout, stderr)
	})
	w := restoreJSONRequest(t, a, a.handleRestoreStart, "/api/restore-start", map[string]any{"confirmation": restorePreviewToken(t, a), "confirm": true})
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	a.restoreWorkers.Wait()
	if beforeTool.Load() || !duringTool.Load() || usbRestoreHoldPresent(t, a) {
		t.Fatalf("准备阶段=%t 写手机=%t 结束后=%t", beforeTool.Load(), duringTool.Load(), usbRestoreHoldPresent(t, a))
	}
}
