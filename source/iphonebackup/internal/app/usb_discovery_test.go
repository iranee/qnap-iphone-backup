package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const discoveryA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const discoveryB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const discoveryC = "cccccccccccccccccccccccccccccccc"

func putDiscoveryStatus(t *testing.T, app *application, status usbDiscoveryStatus) {
	t.Helper()
	data, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(filepath.Join(app.paths.RuntimeDir, "usb-discovery.status"), data, 0755); err != nil {
		t.Fatal(err)
	}
}

func discoveryTestApp(t *testing.T) *application {
	t.Helper()
	app := nativeTestApp(t)
	putDiscoveryStatus(t, app, usbDiscoveryStatus{Protocol: 1, UpdatedAt: time.Now().Unix()})
	return app
}

func discoveryRequestFile(t *testing.T, app *application) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(app.paths.RuntimeDir, "usb-discovery.request"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Model discovery_accept exactly: C ignores equal tokens even if deadline changes.
func acknowledgeDiscovery(t *testing.T, app *application) {
	t.Helper()
	parts := strings.Split(discoveryRequestFile(t, app), "\n")
	if len(parts) != 3 || parts[2] != "" || !discoveryTokenValid(parts[1]) {
		t.Fatal(parts)
	}
	deadline, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	status := app.readUSBDiscoveryStatus()
	if status.Token != parts[1] {
		status.Token, status.ExpiresAt = parts[1], deadline
		status.Requested = deadline > time.Now().Unix()
		status.Active = status.Requested
	}
	status.USBRunning, status.RetainedDevices, status.UpdatedAt = true, 1, time.Now().Unix()
	putDiscoveryStatus(t, app, status)
}

func mustDiscovery(t *testing.T, app *application, action, token, expected string) usbDiscoveryStatus {
	t.Helper()
	status, err := app.requestUSBDiscovery(action, token, expected)
	if err != nil {
		t.Fatalf("%s %s expected %s: %v %+v", action, token, expected, err, status)
	}
	return status
}

func conflictDiscovery(t *testing.T, app *application, action, token, expected string) {
	t.Helper()
	before := discoveryRequestFile(t, app)
	owner, deadline := app.usbDiscoveryToken, app.usbDiscoveryDeadline
	if _, err := app.requestUSBDiscovery(action, token, expected); !errors.Is(err, errUSBDiscoveryConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if discoveryRequestFile(t, app) != before || app.usbDiscoveryToken != owner || app.usbDiscoveryDeadline != deadline {
		t.Fatal("conflict mutated ownership")
	}
}

func TestUSBDiscoveryRequiresDaemonAcknowledgement(t *testing.T) {
	app := discoveryTestApp(t)
	pending := mustDiscovery(t, app, "start", discoveryA, "")
	if pending.Active || pending.Confirmed || !pending.Requested || !pending.Supported || pending.Token != discoveryA {
		t.Fatalf("fabricated activation: %+v", pending)
	}
	if discoveryRequestFile(t, app) != fmt.Sprintf("%d\n%s\n", pending.ExpiresAt, discoveryA) || pending.ExpiresAt < time.Now().Add(usbDiscoveryWindow-time.Second).Unix() {
		t.Fatal("invalid two-line request")
	}
	acknowledgeDiscovery(t, app)
	active := app.usbDiscoverySnapshot()
	if !active.Active || !active.Confirmed || active.RetainedDevices != 1 {
		t.Fatalf("lost acknowledgement: %+v", active)
	}
	before := discoveryRequestFile(t, app)
	replay := mustDiscovery(t, app, "start", discoveryA, "")
	if replay.ExpiresAt != active.ExpiresAt || discoveryRequestFile(t, app) != before {
		t.Fatal("replay extended window")
	}
	stop := mustDiscovery(t, app, "stop", discoveryA, "")
	if stop.Confirmed || !stop.Active || stop.Requested || stop.Token != discoveryA || stop.ExpiresAt != 0 {
		t.Fatalf("false stop acknowledgement: %+v", stop)
	}
	if discoveryRequestFile(t, app) != "0\n"+discoveryStopToken(discoveryA)+"\n" {
		t.Fatal("C stop must change wire token")
	}
	acknowledgeDiscovery(t, app)
	stopped := app.usbDiscoverySnapshot()
	if !stopped.Confirmed || stopped.Active || stopped.Requested || stopped.Token != discoveryA || stopped.RetainedDevices != 1 || !stopped.USBRunning {
		t.Fatalf("bad tombstone/retained connection: %+v", stopped)
	}
	mustDiscovery(t, app, "stop", discoveryA, "")
	conflictDiscovery(t, app, "start", discoveryA, "")
	conflictDiscovery(t, app, "start", discoveryA, discoveryA)
}

func TestUSBDiscoveryOwnershipOrdering(t *testing.T) {
	t.Run("old page cannot close new window or replay", func(t *testing.T) {
		app := discoveryTestApp(t)
		mustDiscovery(t, app, "start", discoveryA, "")
		mustDiscovery(t, app, "start", discoveryB, discoveryA)
		conflictDiscovery(t, app, "stop", discoveryA, "")
		conflictDiscovery(t, app, "start", discoveryA, "")
		mustDiscovery(t, app, "stop", discoveryB, discoveryA)
		conflictDiscovery(t, app, "start", discoveryB, discoveryA)
	})
	t.Run("stop before start fences delayed request", func(t *testing.T) {
		app := discoveryTestApp(t)
		mustDiscovery(t, app, "stop", discoveryA, "")
		conflictDiscovery(t, app, "start", discoveryA, "")
		acknowledgeDiscovery(t, app)
		mustDiscovery(t, app, "start", discoveryB, discoveryA)
		conflictDiscovery(t, app, "stop", discoveryA, "")
	})
	t.Run("cancel replaces expected existing window", func(t *testing.T) {
		app := discoveryTestApp(t)
		mustDiscovery(t, app, "start", discoveryA, "")
		mustDiscovery(t, app, "stop", discoveryB, discoveryA)
		conflictDiscovery(t, app, "start", discoveryB, discoveryA)
		conflictDiscovery(t, app, "stop", discoveryC, discoveryA)
	})
}

func TestUSBDiscoveryCASConcurrentWindows(t *testing.T) {
	app := discoveryTestApp(t)
	gate := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, token := range []string{discoveryA, discoveryB} {
		wg.Add(1)
		go func(token string) {
			defer wg.Done()
			<-gate
			_, err := app.requestUSBDiscovery("start", token, "")
			results <- err
		}(token)
	}
	close(gate)
	wg.Wait()
	close(results)
	accepted, conflicts := 0, 0
	for err := range results {
		if err == nil {
			accepted++
		} else if errors.Is(err, errUSBDiscoveryConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if accepted != 1 || conflicts != 1 {
		t.Fatalf("CAS winners=%d conflicts=%d", accepted, conflicts)
	}
}

func TestUSBDiscoveryRecoversRequestBeforeLaggingDaemon(t *testing.T) {
	for _, stop := range []bool{false, true} {
		for _, ack := range []bool{false, true} {
			t.Run(fmt.Sprintf("stop=%v/ack=%v", stop, ack), func(t *testing.T) {
				app := discoveryTestApp(t)
				mustDiscovery(t, app, "start", discoveryA, "")
				if stop {
					mustDiscovery(t, app, "stop", discoveryA, "")
				}
				if ack {
					acknowledgeDiscovery(t, app)
				}
				app.usbDiscoveryToken, app.usbDiscoveryDeadline = "", 0 // Go restart, same two files.
				if app.usbDiscoverySnapshot().Token != discoveryA {
					t.Fatal("lost request owner")
				}
				conflictDiscovery(t, app, "start", discoveryB, "")
				if stop {
					conflictDiscovery(t, app, "start", discoveryA, "")
				} else {
					mustDiscovery(t, app, "start", discoveryA, "")
				}
				mustDiscovery(t, app, "start", discoveryB, discoveryA)
			})
		}
	}
}

func TestUSBDiscoveryUsesCStateWithoutMemoryOrRequest(t *testing.T) {
	app := discoveryTestApp(t)
	putDiscoveryStatus(t, app, usbDiscoveryStatus{Protocol: 1, Token: discoveryA, UpdatedAt: time.Now().Unix()})
	if status := app.usbDiscoverySnapshot(); status.Token != discoveryA || !status.Confirmed {
		t.Fatalf("C fallback: %+v", status)
	}
	if _, err := app.requestUSBDiscovery("start", discoveryA, discoveryA); !errors.Is(err, errUSBDiscoveryConflict) {
		t.Fatal("reopened expired C token", err)
	}
	mustDiscovery(t, app, "start", discoveryB, discoveryA)
}

func TestUSBDiscoveryFailedWriteKeepsOwnership(t *testing.T) {
	for _, action := range []string{"start", "stop"} {
		app := discoveryTestApp(t)
		mustDiscovery(t, app, "start", discoveryA, "")
		owner, deadline := app.usbDiscoveryToken, app.usbDiscoveryDeadline
		request := filepath.Join(app.paths.RuntimeDir, "usb-discovery.request")
		if err := os.Remove(request); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(request, 0755); err != nil {
			t.Fatal(err)
		} // No permission changes needed.
		if _, err := app.requestUSBDiscovery(action, discoveryB, discoveryA); err == nil {
			t.Fatal("write unexpectedly succeeded")
		}
		if app.usbDiscoveryToken != owner || app.usbDiscoveryDeadline != deadline {
			t.Fatal("failed write committed memory")
		}
		if err := os.Remove(request); err != nil {
			t.Fatal(err)
		}
		mustDiscovery(t, app, action, discoveryB, discoveryA)
	}
}

func TestUSBDiscoveryRejectsInvalidAndStaleStatus(t *testing.T) {
	for _, status := range []usbDiscoveryStatus{
		{Protocol: 2, UpdatedAt: time.Now().Unix()},
		{Protocol: 1, UpdatedAt: time.Now().Add(-6 * time.Second).Unix()},
		{Protocol: 1, UpdatedAt: time.Now().Add(time.Minute).Unix()},
		{Protocol: 1, UpdatedAt: time.Now().Unix(), Token: "invalid"},
		{Protocol: 1, UpdatedAt: time.Now().Unix(), Active: true},
		{Protocol: 1, UpdatedAt: time.Now().Unix(), RetainedDevices: -1},
	} {
		app := nativeTestApp(t)
		putDiscoveryStatus(t, app, status)
		result, err := app.requestUSBDiscovery("start", discoveryA, "")
		if err == nil || result.Supported || result.Active || result.Confirmed {
			t.Fatalf("untrusted status accepted: %+v", result)
		}
		if _, err := os.Stat(filepath.Join(app.paths.RuntimeDir, "usb-discovery.request")); !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

func TestUSBDiscoveryStopWireTokenRoundTrip(t *testing.T) {
	for _, token := range []string{discoveryA, "0123456789abcdefABCDEF0123456789"} {
		wire := discoveryStopToken(token)
		if !discoveryTokenValid(wire) || wire == token || discoveryStopToken(wire) != token {
			t.Fatalf("invalid reversible stop token: %s -> %s", token, wire)
		}
		app := discoveryTestApp(t)
		mustDiscovery(t, app, "start", token, "")
		acknowledgeDiscovery(t, app)
		mustDiscovery(t, app, "stop", token, "")
		acknowledgeDiscovery(t, app)
		app.usbDiscoveryToken, app.usbDiscoveryDeadline = "", 0
		if status := app.usbDiscoverySnapshot(); status.Token != token || !status.Confirmed || status.Active || status.Requested {
			t.Fatalf("lost stop tombstone: %+v", status)
		}
		conflictDiscovery(t, app, "start", token, token)
	}
}

func TestUSBDiscoveryExpiredOrDaemonClosedTokenCannotRenew(t *testing.T) {
	for _, expiry := range []bool{false, true} {
		app := discoveryTestApp(t)
		mustDiscovery(t, app, "start", discoveryA, "")
		if expiry {
			app.usbDiscoveryDeadline = time.Now().Add(-time.Second).Unix()
		} else {
			// C may close early on restart or error even before the Go deadline.
			putDiscoveryStatus(t, app, usbDiscoveryStatus{Protocol: 1, Token: discoveryA, UpdatedAt: time.Now().Unix()})
		}
		conflictDiscovery(t, app, "start", discoveryA, "")
		conflictDiscovery(t, app, "start", discoveryA, discoveryA)
	}
}

func TestUSBDiscoveryInvalidPersistedRequestFailsClosed(t *testing.T) {
	for _, content := range []string{"", "0\ninvalid\n", "-1\n" + discoveryA + "\n", "0\n" + discoveryA + "\nextra", strings.Repeat("x", 129)} {
		app := discoveryTestApp(t)
		path := filepath.Join(app.paths.RuntimeDir, "usb-discovery.request")
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := app.requestUSBDiscovery("start", discoveryA, ""); err == nil {
			t.Fatal("accepted malformed ownership")
		}
		if app.usbDiscoveryToken != "" || app.usbDiscoveryDeadline != 0 || discoveryRequestFile(t, app) != content {
			t.Fatal("failed request changed state")
		}
	}
}

func TestUSBDiscoveryHTTPContract(t *testing.T) {
	app := discoveryTestApp(t)
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		app.handleUSBDiscovery(w, httptest.NewRequest(http.MethodPost, "/api/usb-discovery", strings.NewReader(body)))
		return w
	}
	for _, body := range []string{`{}`, `{"action":"start"}`, `{"action":"stop"}`, `{"action":"other"}`, `{"action":"start","token":"` + discoveryA + `"}`, `{"action":"start","token":"` + discoveryA + `","expected_token":null}`, `{"action":"start","token":"bad","expected_token":""}`, `{"action":"start","token":"` + discoveryA + `","expected_token":"bad"}`, `{"action":"start","token":"` + discoveryA + `","expected_token":"","extra":1}`, `{"action":"start","token":"` + discoveryA + `","expected_token":""} {}`} {
		if w := post(body); w.Code != 400 {
			t.Fatalf("invalid body accepted: %s: %d", body, w.Code)
		}
	}
	w := httptest.NewRecorder()
	app.handleUSBDiscovery(w, httptest.NewRequest(http.MethodGet, "/api/usb-discovery", nil))
	var initial usbDiscoveryStatus
	if json.Unmarshal(w.Body.Bytes(), &initial) != nil || initial.Token != "" || w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w = post(fmt.Sprintf(`{"action":"start","token":%q,"expected_token":%q}`, discoveryA, initial.Token))
	var status usbDiscoveryStatus
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.Active || status.Confirmed || !status.Requested || status.Token != discoveryA {
		t.Fatal(w.Code, w.Body.String())
	}
	if app.buildStatusSnapshot().USBDiscovery.Token != status.Token {
		t.Fatal("SSE and HTTP diverged")
	}
	w = post(fmt.Sprintf(`{"action":"start","token":%q,"expected_token":""}`, discoveryB))
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"code":"usb_discovery_conflict"`) {
		t.Fatal(w.Code, w.Body.String())
	}
}

func fakeUSBPorts(t *testing.T, devices map[string][3]string) {
	t.Helper()
	root := t.TempDir()
	for name, attributes := range devices {
		directory := filepath.Join(root, name)
		if err := os.MkdirAll(directory, 0755); err != nil {
			t.Fatal(err)
		}
		for index, file := range []string{"idVendor", "bDeviceClass", "product"} {
			if attributes[index] == "" {
				continue
			}
			if err := os.WriteFile(filepath.Join(directory, file), []byte(attributes[index]+"\n"), 0644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(directory, "serial"), []byte("SERIALMUSTSTAYPRIVATE\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	previous := usbSysfsDevices
	usbSysfsDevices = root
	t.Cleanup(func() { usbSysfsDevices = previous })
}

func getDiscoveryReply(t *testing.T, app *application) (usbDiscoveryReply, string) {
	t.Helper()
	w := httptest.NewRecorder()
	app.handleUSBDiscovery(w, httptest.NewRequest(http.MethodGet, "/api/usb-discovery", nil))
	var reply usbDiscoveryReply
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	return reply, w.Body.String()
}

func TestUSBDiagnosisTellsCableProblemFromServiceProblem(t *testing.T) {
	app := discoveryTestApp(t)
	status := filepath.Join(app.paths.RuntimeDir, "usb-discovery.status")

	// 服务正常、没有接手机：只看到集线器和一台别的设备。
	fakeUSBPorts(t, map[string][3]string{"usb1": {"1d6b", "09", "xHCI Host Controller"}, "1-5": {"0665", "00", "USB to Serial"}, "1-5_1.0": {}})
	reply, body := getDiscoveryReply(t, app)
	if !reply.Supported || reply.Diagnosis.Service != "ok" || !reply.Diagnosis.PortsReadable || len(reply.Diagnosis.AppleDevices) != 0 || reply.Diagnosis.OtherDevices != 1 || reply.Diagnosis.CheckedAt == 0 {
		t.Fatalf("%+v", reply)
	}
	if !strings.Contains(body, `"apple_devices":[]`) {
		t.Fatal("没有 Apple 设备时必须是空数组:", body)
	}

	// 服务没有响应、手机已经接上：是应用的问题，不是数据线的问题。
	if err := os.Remove(status); err != nil {
		t.Fatal(err)
	}
	fakeUSBPorts(t, map[string][3]string{"usb1": {"1d6b", "09", "xHCI Host Controller"}, "1-2": {"05AC", "00", "iPhone"}, "1-5": {"0665", "00", "USB to Serial"}})
	reply, body = getDiscoveryReply(t, app)
	if reply.Supported || reply.Error != "usb_discovery_unavailable" || reply.Diagnosis.Service != "missing" || len(reply.Diagnosis.AppleDevices) != 1 || reply.Diagnosis.AppleDevices[0] != "iPhone" || reply.Diagnosis.OtherDevices != 1 {
		t.Fatalf("%+v", reply)
	}
	if strings.Contains(body, "SERIALMUSTSTAYPRIVATE") {
		t.Fatal("检测结果不能带出设备序列号")
	}

	w := httptest.NewRecorder()
	app.handleUSBDiscovery(w, httptest.NewRequest(http.MethodPost, "/api/usb-discovery", strings.NewReader(fmt.Sprintf(`{"action":"start","token":%q,"expected_token":""}`, discoveryA))))
	var failed struct {
		Error        string            `json:"error"`
		USBDiscovery usbDiscoveryReply `json:"usb_discovery"`
	}
	if w.Code != 503 || json.Unmarshal(w.Body.Bytes(), &failed) != nil || failed.Error != "usb_discovery_unavailable" || failed.USBDiscovery.Diagnosis.Service != "missing" || len(failed.USBDiscovery.Diagnosis.AppleDevices) != 1 {
		t.Fatal(w.Code, w.Body.String())
	}

	// 服务没响应时页面不会发 start，改发 check：这次点击同样要留一行日志，且不能写出请求文件。
	var logged bytes.Buffer
	previousOutput := log.Writer()
	log.SetOutput(&logged)
	w = httptest.NewRecorder()
	app.handleUSBDiscovery(w, httptest.NewRequest(http.MethodPost, "/api/usb-discovery", strings.NewReader(`{"action":"check"}`)))
	log.SetOutput(previousOutput)
	var checked usbDiscoveryReply
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &checked) != nil || checked.Supported || checked.Diagnosis.Service != "missing" {
		t.Fatal(w.Code, w.Body.String())
	}
	if !strings.Contains(logged.String(), `event=usb.discovery.start result=unavailable service=missing ports_readable=true apple_devices=1 apple_products="iPhone" other_usb_devices=1`) || strings.Contains(logged.String(), "SERIALMUSTSTAYPRIVATE") {
		t.Fatal("点击记录不完整:", logged.String())
	}
	if _, err := os.Lstat(filepath.Join(app.paths.RuntimeDir, "usb-discovery.request")); !os.IsNotExist(err) {
		t.Fatal("check 不能写出发现请求:", err)
	}
	w = httptest.NewRecorder()
	app.handleUSBDiscovery(w, httptest.NewRequest(http.MethodPost, "/api/usb-discovery", strings.NewReader(fmt.Sprintf(`{"action":"check","token":%q}`, discoveryA))))
	if w.Code != 400 {
		t.Fatal("带令牌的 check 应被拒绝:", w.Code)
	}

	putDiscoveryStatus(t, app, usbDiscoveryStatus{Protocol: 1, UpdatedAt: time.Now().Unix() - 60})
	if reply, _ = getDiscoveryReply(t, app); reply.Diagnosis.Service != "stale" {
		t.Fatalf("%+v", reply)
	}
	putDiscoveryStatus(t, app, usbDiscoveryStatus{Protocol: 2, UpdatedAt: time.Now().Unix()})
	if reply, _ = getDiscoveryReply(t, app); reply.Diagnosis.Service != "invalid" {
		t.Fatalf("%+v", reply)
	}

	// 读不到 USB 口时如实说明，不能当成“没有接设备”。
	previous := usbSysfsDevices
	usbSysfsDevices = filepath.Join(t.TempDir(), "missing")
	defer func() { usbSysfsDevices = previous }()
	reply, body = getDiscoveryReply(t, app)
	if reply.Diagnosis.PortsReadable || reply.Diagnosis.OtherDevices != 0 || !strings.Contains(body, `"apple_devices":[]`) {
		t.Fatal(body)
	}
}
