package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestPairingStatusAvailableWithoutEventStream(t *testing.T) {
	app := newApplication()
	app.devices["PHONE"] = &device{UDID: "PHONE", IsOnline: true}
	// 只有已登记的设备才进入状态快照。
	app.configs["PHONE"] = &backupConfig{UDID: "PHONE", RegistrationState: registrationRegistered}
	app.setPairingState("PHONE", pairingStateFailed, "device_unavailable", "当前连接中找不到设备")
	w := httptest.NewRecorder()
	app.handleStatus(w, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	var response struct {
		Devices []struct {
			UDID             string `json:"udid"`
			PairingState     string `json:"pairing_state"`
			PairingErrorCode string `json:"pairing_error_code"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Devices) != 1 || response.Devices[0].PairingState != pairingStateFailed || response.Devices[0].PairingErrorCode != "device_unavailable" {
		t.Fatalf("暂停实时更新后仍需读取配对结果: %s", w.Body.String())
	}
}

func TestPairingPageShowsAsyncResult(t *testing.T) {
	for name, fragments := range map[string][]string{
		"connections.js": {`state === 'checking'`, `state === 'waiting_for_trust'`, `state === 'paired'`, `state === 'failed'`, `device.pairingErrorCode`, `device.trustMessage`},
		"native-api.js":  {`pairingErrorCode:d.pairing_error_code`, `result.pairing_state !== 'checking'`},
	} {
		data, err := os.ReadFile("webui/js/" + name)
		if err != nil {
			t.Fatal(err)
		}
		for _, fragment := range fragments {
			if !strings.Contains(string(data), fragment) {
				t.Errorf("%s 缺少配对结果契约 %s", name, fragment)
			}
		}
		if strings.Contains(string(data), "配对请求已提交，请在手机上确认信任") {
			t.Errorf("%s 不能将请求已接纳视为等待手机信任", name)
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js 不可用，未运行配对前端行为测试")
	}
	if output, err := exec.Command(node, "--test", "testdata/native-connections.test.js").CombinedOutput(); err != nil {
		t.Fatalf("配对异步反馈错误: %v %s", err, output)
	}
}
