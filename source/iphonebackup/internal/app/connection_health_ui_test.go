package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"
	"time"
)

func TestConnectionStatusAPIsExposeUnknownPresence(t *testing.T) {
	app := newApplication()
	app.devices["PHONE"] = &device{UDID: "PHONE", Name: "Phone", IsOnline: true, Connection: connectionTypeDesc(connectTypeUSB)}
	app.configs["PHONE"] = app.defaultBackupConfig("PHONE", "Phone")
	app.configs["PHONE"].RegistrationState = registrationRegistered
	app.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		return nil, errors.New("service broken")
	}
	app.refreshPresence()
	raw, _ := json.Marshal(app.buildStatusSnapshot())
	var snapshot map[string]json.RawMessage
	_ = json.Unmarshal(raw, &snapshot)
	if len(snapshot["connection_services"]) == 0 {
		t.Fatal("SSE 缺少连接服务状态")
	}
	var devices []map[string]interface{}
	_ = json.Unmarshal(snapshot["devices"], &devices)
	if len(devices) != 1 || devices[0]["presence_known"] != false || devices[0]["operations_available"] != false || devices[0]["conn"] != "unknown" {
		t.Fatalf("未知状态不应误报已确认在线: %s", raw)
	}
	w := httptest.NewRecorder()
	app.handleStatus(w, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	var status map[string]json.RawMessage
	_ = json.Unmarshal(w.Body.Bytes(), &status)
	if string(status["connection_services"]) != string(snapshot["connection_services"]) {
		t.Fatalf("HTTP 与 SSE 服务状态不同: %s / %s", status["connection_services"], snapshot["connection_services"])
	}
}

func TestConnectionPairRequestRejectedBeforeChangingState(t *testing.T) {
	app := newApplication()
	app.devices["PHONE"] = &device{UDID: "PHONE", IsOnline: true, PresenceUnknown: true, Connection: connectionTypeDesc(connectTypeUSB)}
	app.configs["PHONE"] = app.defaultBackupConfig("PHONE", "")
	app.configs["PHONE"].RegistrationState = registrationRegistered
	app.deviceOperationStates["PHONE"] = deviceOperationState{PairingState: pairingStateFailed, PairingErrorCode: "old_error"}
	w := httptest.NewRecorder()
	app.handlePairDevice(w, httptest.NewRequest(http.MethodPost, "/api/pair/PHONE", nil))
	if w.Code != http.StatusConflict {
		t.Fatalf("服务状态未知应同步拒绝配对，实际 %d", w.Code)
	}
	if app.deviceOperationStates["PHONE"].PairingErrorCode != "old_error" {
		t.Fatal("未执行验证不能清除旧配对错误")
	}
}

func TestConnectionObservationTimesDoNotForceSSE(t *testing.T) {
	app := newApplication()
	app.hub = newEventHub()
	ch := app.hub.Subscribe()
	defer app.hub.Unsubscribe(ch)
	now := nowBeijing()
	app.publishConnectionScan(0, connectionScan{sequence: 1, completed: now, devices: map[string]*device{}})
	<-ch
	app.publishConnectionScan(0, connectionScan{sequence: 2, completed: now.Add(4 * time.Second), devices: map[string]*device{}})
	select {
	case <-ch:
		t.Fatal("只更新时间不能强制每轮 SSE 推送")
	default:
	}
}

func TestConnectionPageMessagesAndJavaScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "--test", "--test-name-pattern=native connection service messages|connection service recovery stages|native additions have one English", "testdata/backup-browser.test.js", "testdata/native-api.test.js", "testdata/native-i18n.test.js")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("外置服务状态或多语言错误：%v\n%s", err, output)
	}
}

func TestConnectionOnboardingPrioritizesServiceFailure(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js 不可用")
	}
	// Execute the complete page and real template; never extract or replace business functions.
	cmd := exec.Command(node, "--test", "--test-name-pattern=multi-device choice, service failure and pairing errors", "testdata/console-i18n.test.js")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("向导健康提示错误: %v %s", err, output)
	}
}
