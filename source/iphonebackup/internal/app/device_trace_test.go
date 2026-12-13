package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const traceTestUDID = "00008110-001A2B3C4D5E6F70"

func TestDeviceTraceRecordsRedactedCommand(t *testing.T) {
	app := newApplication()
	addOnlineDevice(app, traceTestUDID, connectionTypeDesc(connectTypeUSB))
	runner := &mockRunner{outputFn: func(string, []string, []string) ([]byte, error) {
		return []byte("DeviceName: 测试手机\nUniqueDeviceID: " + traceTestUDID + "\nHostID: SECRET\n"), nil
	}}
	app.cmdRunner = runner.run
	device := app.devicesSnapshot()[traceTestUDID]
	device.Name = "测试手机"
	if _, err := app.runIdeviceCmdEnv(context.Background(), cmdKindShort, device, []string{"BACKUP_PASSWORD=hunter2"}, cmdIdeviceInfo, "-k", "DeviceName"); err != nil {
		t.Fatal(err)
	}
	calls, _ := app.deviceTrace().snapshot(10)
	if len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	call := calls[0]
	encoded, _ := json.Marshal(call)
	if strings.Contains(string(encoded), traceTestUDID) || strings.Contains(string(encoded), "hunter2") || strings.Contains(string(encoded), "SECRET") {
		t.Fatalf("trace leaked sensitive data: %s", encoded)
	}
	if call.State != "succeeded" || call.ExitCode == nil || *call.ExitCode != 0 || call.Operation != "ideviceinfo" {
		t.Fatalf("unexpected call %+v", call)
	}
	if !strings.Contains(call.Stdout, "测试手机") || call.DeviceID != traceDeviceID(traceTestUDID) || call.DeviceName == "" {
		t.Fatalf("missing visible output or device: %+v", call)
	}
	// ideviceinfo 一律带 -s，读取详情不得隐式配对。
	if strings.Join(call.Arguments, " ") != "-u ["+traceDeviceID(traceTestUDID)+"] -k DeviceName -s" {
		t.Fatalf("arguments = %q", call.Arguments)
	}
	if !strings.Contains(call.Stdout, "UniqueDeviceID: ["+call.DeviceID+"]") {
		t.Fatalf("stdout = %q", call.Stdout)
	}
}

func TestDeviceTraceStreamCapturesFailureAndBinaryOutput(t *testing.T) {
	app := newApplication()
	var forwarded bytes.Buffer
	err := app.runIdeviceCmdStreamEnv(context.Background(), cmdKindShort, nil, nil, "/bin/sh", &forwarded, io.Discard,
		"-c", `printf 'a\000b'; echo 'ERROR: Could not connect to lockdownd' >&2; exit 3`)
	if err == nil {
		t.Fatal("expected failure")
	}
	if forwarded.Len() != 3 {
		t.Fatalf("caller stdout not preserved: %q", forwarded.Bytes())
	}
	calls, _ := app.deviceTrace().snapshot(10)
	call := calls[0]
	if call.State != "failed" || call.ExitCode == nil || *call.ExitCode != 3 {
		t.Fatalf("unexpected state %+v", call)
	}
	if !strings.Contains(call.Stderr, "lockdownd") || !strings.Contains(call.Stdout, "二进制输出") || call.StdoutBytes != 3 {
		t.Fatalf("stream capture = %+v", call)
	}
}

func TestDeviceTraceCoalescesIdenticalResults(t *testing.T) {
	app := newApplication()
	runner := &mockRunner{outputFn: func(string, []string, []string) ([]byte, error) { return nil, nil }}
	app.cmdRunner = runner.run
	for range 3 {
		app.scanConnection(context.Background(), connectionUSB, false)
	}
	calls, retention := app.deviceTrace().snapshot(10)
	if len(calls) != 1 || calls[0].Repeat != 3 || calls[0].FirstStartedAt == nil || retention["count"] != 1 {
		t.Fatalf("calls = %+v retention = %v", calls, retention)
	}
	if calls[0].Metadata["purpose"] != "usb_discovery" {
		t.Fatalf("metadata = %v", calls[0].Metadata)
	}
}

func TestDeviceTraceCapacityIsBounded(t *testing.T) {
	app := newApplication()
	for i := range deviceTraceCapacity + 20 {
		call := app.beginDeviceCall(nil, "", "/usr/local/bin/idevice_id", []string{"-l", strings.Repeat("x", i)}, nil)
		call.finish(nil, nil)
	}
	calls, retention := app.deviceTrace().snapshot(1000)
	if len(calls) != deviceTraceCapacity || retention["count"] != deviceTraceCapacity || retention["truncated"] != true {
		t.Fatalf("retention = %v", retention)
	}
	if calls[0].Sequence <= calls[len(calls)-1].Sequence {
		t.Fatal("calls must be newest first")
	}
}

func TestRedactDeviceTracePlist(t *testing.T) {
	input := "<key>DevicePublicKey</key><data>AAAA</data><key>EscrowBag</key><string>x</string><key>ProductVersion</key><string>18.1</string><data>truncated-secret"
	got := redactDeviceTrace(input)
	if strings.Contains(got, "AAAA") || strings.Contains(got, "<string>x</string>") || strings.Contains(got, "truncated-secret") || !strings.Contains(got, "18.1") {
		t.Fatalf("redacted = %s", got)
	}
}

func TestRedactDeviceTraceKeepsDeviceReference(t *testing.T) {
	legacy := strings.Repeat("a", 40)
	other := strings.Repeat("b", 32)
	got := redactDeviceTrace("-u " + traceTestUDID + " " + legacy + " " + other)
	want := "-u [" + traceDeviceID(traceTestUDID) + "] [" + traceDeviceID(legacy) + "] [标识已脱敏]"
	if got != want {
		t.Fatalf("redacted = %q, want %q", got, want)
	}
	if redactDeviceTrace(got) != got {
		t.Fatalf("redaction is not stable: %q", redactDeviceTrace(got))
	}
}

func TestDeviceCallDiagnosticsEndpoint(t *testing.T) {
	app := newApplication()
	addOnlineDevice(app, traceTestUDID, connectionTypeDesc(connectTypeUSB))
	app.beginDeviceCall(nil, traceTestUDID, cmdIdeviceID, []string{"-l"}, nil).finish(nil, nil)
	rr := httptest.NewRecorder()
	app.handleDeviceCallDiagnostics(rr, httptest.NewRequest(http.MethodGet, "/api/diagnostics/device-calls?limit=5", nil))
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), traceTestUDID) {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"generatedAt", "retention", "devices", "services", "usb", "calls"} {
		if _, ok := body[key]; !ok {
			t.Fatalf("missing %s", key)
		}
	}
	rr = httptest.NewRecorder()
	app.handleDeviceCallDiagnostics(rr, httptest.NewRequest(http.MethodPost, "/api/diagnostics/device-calls", nil))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d", rr.Code)
	}
}

func TestDeviceTraceRunningSnapshotsAndOutputBounds(t *testing.T) {
	app := newApplication()
	call := app.beginDeviceCall(nil, "", cmdIdeviceInfo, nil, nil)
	data := bytes.Repeat([]byte("x"), 100<<10)
	_, _ = call.stdout.Write(data)
	_, _ = call.stderr.Write(data)
	calls, _ := app.deviceTrace().snapshot(1)
	if calls[0].State != "running" || calls[0].FinishedAt != nil || !calls[0].Truncated || calls[0].StdoutBytes != int64(len(data)) {
		t.Fatalf("running snapshot = %+v", calls[0])
	}
	if len(calls[0].Stdout) != deviceTraceStdoutLimit || len(calls[0].Stderr) != deviceTraceStderrLimit {
		t.Fatal("capture not bounded")
	}
	call.finish(context.DeadlineExceeded, context.DeadlineExceeded)
	calls, _ = app.deviceTrace().snapshot(1)
	if calls[0].State != "failed" || !strings.Contains(calls[0].Error, "超时") {
		t.Fatalf("timeout = %+v", calls[0])
	}
}

func TestDeviceTraceKeepsCallerWriterError(t *testing.T) {
	call := newApplication().beginDeviceCall(nil, "", cmdIdeviceInfo, nil, nil)
	errStop := errors.New("caller stopped")
	w := call.stdoutWriter(writerFunc(func([]byte) (int, error) { return 1, errStop }))
	n, err := w.Write([]byte("abc"))
	if n != 1 || err != errStop {
		t.Fatal("writer contract changed")
	}
	text, total, _ := call.stdout.snapshot()
	if text != "a" || total != 1 {
		t.Fatalf("captured %q bytes %d", text, total)
	}
}

func TestDeviceTraceDoesNotCoalesceDifferentHiddenOutput(t *testing.T) {
	for _, test := range []struct {
		name          string
		first, second []byte
	}{
		{"redacted_identifier", []byte("Device: " + strings.Repeat("a", 40)), []byte("Device: " + strings.Repeat("b", 40))},
		{"binary", []byte{0, 1}, []byte{0, 2}},
		{"truncated", append(bytes.Repeat([]byte("x"), deviceTraceStdoutLimit), 'a'), append(bytes.Repeat([]byte("x"), deviceTraceStdoutLimit), 'b')},
	} {
		t.Run(test.name, func(t *testing.T) {
			app := newApplication()
			for _, output := range [][]byte{test.first, test.second} {
				app.beginDeviceCall(nil, "", cmdIdeviceID, []string{"-l"}, nil).finishOutput(output, nil, nil)
			}
			calls, _ := app.deviceTrace().snapshot(10)
			if len(calls) != 2 || calls[0].Repeat != 1 {
				t.Fatal("different raw results were coalesced")
			}
		})
	}
}

func TestDeviceTraceShortCommandKeepsSeparateOutput(t *testing.T) {
	app := newApplication()
	output, err := app.runIdeviceCmd(context.Background(), cmdKindShort, nil, "/bin/sh", "-c", "printf 'stdout-value'; printf 'stderr-value' >&2; exit 7")
	if err == nil || !bytes.Contains(output, []byte("stdout-value")) || !bytes.Contains(output, []byte("stderr-value")) {
		t.Fatal("combined caller output changed")
	}
	calls, _ := app.deviceTrace().snapshot(1)
	if calls[0].Stdout != "stdout-value" || calls[0].Stderr != "stderr-value" || calls[0].ExitCode == nil || *calls[0].ExitCode != 7 {
		t.Fatal("trace mixed stdout and stderr")
	}
}

func TestDeviceTraceDoesNotCoalesceRedactedArguments(t *testing.T) {
	app := newApplication()
	for _, id := range []string{strings.Repeat("a", 40), strings.Repeat("b", 40)} {
		app.beginDeviceCall(nil, "", cmdIdeviceInfo, []string{"-u", id}, nil).finish(nil, nil)
	}
	calls, _ := app.deviceTrace().snapshot(10)
	if len(calls) != 2 {
		t.Fatal("different command arguments were coalesced")
	}
}

func TestDeviceTraceConcurrentSnapshots(t *testing.T) {
	app := newApplication()
	var workers sync.WaitGroup
	for range 5 {
		workers.Go(func() {
			for range 25 {
				call := app.beginDeviceCall(nil, "", cmdIdeviceInfo, nil, nil)
				_, _ = call.stdout.Write([]byte("DeviceName: test"))
				app.deviceTrace().snapshot(10)
				call.finish(nil, nil)
			}
		})
	}
	workers.Wait()
	calls, _ := app.deviceTrace().snapshot(deviceTraceCapacity)
	for _, call := range calls {
		if call.State == "running" {
			t.Fatal("unfinished record")
		}
	}
}
