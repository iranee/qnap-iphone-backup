package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func p4App(t *testing.T, udid, devName string) (*application, *mockRunner, chan struct{}) {
	app := newApplication()
	app.paths.ConfigsRoot = t.TempDir()
	runner := &mockRunner{}
	app.cmdRunner = runner.run
	store, err := newAESSecretStore(testKey32(), tempSecretsPath(t))
	if err != nil {
		t.Fatal(err)
	}
	app.secretStore = store
	app.mu.Lock()
	app.devices[udid] = &device{UDID: udid, Name: devName, Connection: connectionTypeDesc(connectTypeUSB), IsOnline: true}
	// 加密、改密与恢复只对已登记的设备开放。
	app.configs[udid] = &backupConfig{UDID: udid, Name: devName, BackupDirectory: "/backups", RegistrationState: registrationRegistered}
	app.mu.Unlock()
	done := make(chan struct{}, 1)
	runner.outputFn = func(name string, args []string, env []string) ([]byte, error) {
		select {
		case done <- struct{}{}:
		default:
		}
		return nil, nil
	}
	return app, runner, done
}

func withCSRF(req *http.Request) *http.Request {
	req.Header.Set(csrfHeader, "1")
	return req
}

// waitOpFinished 等后台 P4 操作彻底结束（backupInProgress 清空），避免其 secretStore 写入
// 与 t.TempDir() 清理相竞争（纯测试侧时序，非生产问题：生产 secrets.enc 在固定 /configs）。
func waitOpFinished(t *testing.T, app *application, udid string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		app.mu.RLock()
		busy := app.backupInProgress[udid]
		app.mu.RUnlock()
		if !busy {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("后台操作未在超时内完成（backupInProgress 未清）")
}

func TestHandleEncryptionRequiresCSRF(t *testing.T) {
	app, _, _ := p4App(t, "ENC-EP", "Dev")
	req := httptest.NewRequest(http.MethodPost, "/api/encryption/ENC-EP", strings.NewReader(`{"enable":true,"password":"pw"}`))
	rr := httptest.NewRecorder()
	app.handleEncryption(rr, req) // 无 CSRF 头
	if rr.Code != http.StatusForbidden {
		t.Errorf("缺 CSRF 头应 403，得到 %d", rr.Code)
	}
}

func TestHandleEncryptionOK(t *testing.T) {
	app, _, done := p4App(t, "ENC-EP2", "Dev")
	req := withCSRF(httptest.NewRequest(http.MethodPost, "/api/encryption/ENC-EP2", strings.NewReader(`{"enable":true,"password":"pw"}`)))
	rr := httptest.NewRecorder()
	app.handleEncryption(rr, req)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("应 200，得到 %d，body=%s", rr.Code, rr.Body.String())
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Error("加密操作后台未执行")
	}
	if op := waitNativeOperation(t, app, rr); op.State != "succeeded" || op.CompletedAt == nil {
		t.Fatalf("encryption terminal: %+v", op)
	}
}

func TestHandleEncryptionBoundedContext(t *testing.T) {
	app := newApplication()
	app.paths.ConfigsRoot = t.TempDir()
	store, err := newAESSecretStore(testKey32(), tempSecretsPath(t))
	if err != nil {
		t.Fatal(err)
	}
	app.secretStore = store
	app.mu.Lock()
	app.devices["BCTX"] = &device{UDID: "BCTX", Connection: connectionTypeDesc(connectTypeUSB), IsOnline: true}
	app.configs["BCTX"] = &backupConfig{UDID: "BCTX", BackupDirectory: "/backups", RegistrationState: registrationRegistered}
	app.mu.Unlock()

	done := make(chan bool, 1)
	app.cmdRunner = func(ctx context.Context, name string, args []string, env []string) ([]byte, error) {
		_, hasDeadline := ctx.Deadline()
		select {
		case done <- hasDeadline:
		default:
		}
		return nil, nil
	}

	req := withCSRF(httptest.NewRequest(http.MethodPost, "/api/encryption/BCTX", strings.NewReader(`{"enable":true,"password":"pw"}`)))
	rr := httptest.NewRecorder()
	app.handleEncryption(rr, req)

	select {
	case hasDeadline := <-done:
		if !hasDeadline {
			t.Error("P4 加密操作的 context 应有 deadline（防挂死锁定设备槽）")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("加密操作未在超时内执行")
	}
	waitOpFinished(t, app, "BCTX")
}

func TestHandleChangePasswordOK(t *testing.T) {
	app, _, done := p4App(t, "CHG-EP", "Dev")
	req := withCSRF(httptest.NewRequest(http.MethodPost, "/api/backup-changepw/CHG-EP", strings.NewReader(`{"old":"o","new":"n"}`)))
	rr := httptest.NewRecorder()
	app.handleChangePassword(rr, req)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("应 200，得到 %d", rr.Code)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Error("改密后台未执行")
	}
	if op := waitNativeOperation(t, app, rr); op.State != "succeeded" || op.CompletedAt == nil {
		t.Fatalf("password terminal: %+v", op)
	}
}

func TestHandleRestoreDisabledByDefault(t *testing.T) {
	app, _, _ := p4App(t, "RST-EP", "MyiPad")
	// RestoreEnabled 默认 false
	body := `{"confirmations":{"understand":true,"device_name":"MyiPad"}}`
	req := withCSRF(httptest.NewRequest(http.MethodPost, "/api/restore/RST-EP", strings.NewReader(body)))
	rr := httptest.NewRecorder()
	app.handleRestore(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Errorf("RestoreEnabled=false 应 403，得到 %d", rr.Code)
	}
}

func TestHandleRestoreRequiresCSRF(t *testing.T) {
	app, _, _ := p4App(t, "RST-CSRF", "MyiPad")
	req := httptest.NewRequest(http.MethodPost, "/api/restore/RST-CSRF", strings.NewReader(`{}`))
	rr := httptest.NewRecorder()
	app.handleRestore(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Errorf("缺 CSRF 应 403，得到 %d", rr.Code)
	}
}

func TestHandleRestoreWrongDeviceName(t *testing.T) {
	app, _, _ := p4App(t, "RST-WN", "MyiPad")
	app.mu.Lock()
	app.configs["RST-WN"].RestoreEnabled = true
	app.mu.Unlock()
	body := `{"confirmations":{"understand":true,"device_name":"WrongName"}}`
	req := withCSRF(httptest.NewRequest(http.MethodPost, "/api/restore/RST-WN", strings.NewReader(body)))
	rr := httptest.NewRecorder()
	app.handleRestore(rr, req)
	if rr.Code == http.StatusOK {
		t.Error("设备名不匹配不应放行")
	}
}

func TestHandleRestoreNeedsUnderstand(t *testing.T) {
	app, _, _ := p4App(t, "RST-U", "MyiPad")
	app.mu.Lock()
	app.configs["RST-U"].RestoreEnabled = true
	app.mu.Unlock()
	body := `{"confirmations":{"understand":false,"device_name":"MyiPad"}}`
	req := withCSRF(httptest.NewRequest(http.MethodPost, "/api/restore/RST-U", strings.NewReader(body)))
	rr := httptest.NewRecorder()
	app.handleRestore(rr, req)
	if rr.Code == http.StatusOK {
		t.Error("未确认 understand 不应放行")
	}
}

func operationReply(t *testing.T, rr *httptest.ResponseRecorder) nativeOperation {
	t.Helper()
	var op nativeOperation
	if rr.Code != http.StatusAccepted || json.Unmarshal(rr.Body.Bytes(), &op) != nil || len(op.ID) != 35 || !strings.HasPrefix(op.ID, "op-") || op.State != "running" || op.CompletedAt != nil {
		t.Fatalf("not an accepted operation: %d %s", rr.Code, rr.Body.String())
	}
	return op
}

func waitNativeOperation(t *testing.T, app *application, rr *httptest.ResponseRecorder) nativeOperation {
	t.Helper()
	op := operationReply(t, rr)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		w := httptest.NewRecorder()
		app.handleNativeOperation(w, httptest.NewRequest("GET", "/api/native-operation/"+op.ID+"?udid="+op.UDID, nil))
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &op) != nil {
			t.Fatalf("status read failed: %s", w.Body.String())
		}
		if op.State != "running" {
			return op
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("operation did not reach a terminal state")
	return op
}

func TestNativeCurrentDeleteConfirmationAndAdmission(t *testing.T) {
	for _, scenario := range []string{"wrong-name", "missing-device", "busy", "check", "missing-backup", "success"} {
		t.Run(scenario, func(t *testing.T) {
			a, path := newExperimentalOperationsTestApp(t, false)
			body := `{"confirm_name":"实验设备"}`
			want := 409
			switch scenario {
			case "wrong-name":
				body = `{"confirm_name":"wrong"}`
			case "missing-device":
				delete(a.devices, experimentalTestUDID)
				want = 404
			case "busy":
				a.backupInProgress[experimentalTestUDID] = true
			case "check":
				a.checkInProgress[experimentalTestUDID] = true
			case "missing-backup":
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
			case "success":
				want = 200
			}
			rr := experimentalOperationRequest(a, a.handleDeleteBackup, "/api/delete-backup/"+experimentalTestUDID, body)
			if rr.Code != want {
				t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
			}
			if want != 200 && strings.Contains(rr.Body.String(), "api.backup_deleted") {
				t.Fatal("failure reported success")
			}
			_, err := os.Stat(filepath.Join(path, "sentinel"))
			if scenario != "success" && scenario != "missing-backup" && err != nil {
				t.Fatal("rejected delete changed backup")
			}
		})
	}
}

func TestNativeOperationsTerminalMutualExclusionAndSafeFields(t *testing.T) {
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer func() {
		log.SetOutput(previous)
		if strings.Contains(logs.String(), "synthetic-secret") || strings.Contains(logs.String(), "synthetic-next") {
			t.Fatal("password entered operation logs")
		}
	}()
	for _, kind := range []string{"encryption", "password"} {
		t.Run(kind, func(t *testing.T) {
			a, runner, _ := p4App(t, "NATIVE-OP", "Synthetic phone")
			a.configs["NATIVE-OP"].RestoreEnabled = true
			entered, finish := make(chan struct{}), make(chan struct{})
			runner.outputFn = func(_ string, _ []string, _ []string) ([]byte, error) {
				close(entered)
				<-finish
				return []byte("synthetic-secret tool output"), errors.New("synthetic-secret diagnostic")
			}
			handler, path, body := a.handleEncryption, "/api/encryption/NATIVE-OP", `{"enable":true,"password":"synthetic-secret"}`
			if kind == "password" {
				handler, path, body = a.handleChangePassword, "/api/backup-changepw/NATIVE-OP", `{"old":"synthetic-secret","new":"synthetic-next"}`
			}
			request := func() *httptest.ResponseRecorder { return experimentalOperationRequest(a, handler, path, body) }
			rr := request()
			op := operationReply(t, rr)
			select {
			case <-entered:
			case <-time.After(time.Second):
				close(finish)
				t.Fatal("runner not entered")
			}
			second := request()
			if second.Code != 409 {
				close(finish)
				t.Fatalf("same-device concurrent submission accepted: %d", second.Code)
			}
			if _, _, _, err := a.acquireDeviceOp("NATIVE-OP"); err == nil {
				close(finish)
				t.Fatal("device slot not held")
			}
			close(finish)
			result := waitNativeOperation(t, a, rr)
			if result.State != "failed" || result.CompletedAt == nil || result.ErrorCode == "" {
				t.Fatalf("bad terminal state: %+v", result)
			}
			encoded, _ := json.Marshal(a.nativeOperations)
			if strings.Contains(string(encoded), "synthetic-secret") || strings.Contains(string(encoded), `"password":`) {
				t.Fatalf("sensitive operation record: %s", encoded)
			}
			for _, candidate := range []*application{a, newApplication()} {
				w := httptest.NewRecorder()
				udid := op.UDID
				if candidate == a {
					udid = "OTHER"
				}
				candidate.handleNativeOperation(w, httptest.NewRequest("GET", "/api/native-operation/"+op.ID+"?udid="+udid, nil))
				if w.Code != 404 {
					t.Fatal("restart or wrong device must give unknown, not success")
				}
			}
			if a.backupInProgress[op.UDID] {
				t.Fatal("terminal operation retained device slot")
			}
		})
	}
}

func TestNativeOperationCheckSlotAndUnpackFailure(t *testing.T) {
	a, _, _ := p4App(t, "CHECKING", "Synthetic")
	a.checkInProgress["CHECKING"] = true
	if _, _, _, err := a.acquireDeviceOp("CHECKING"); err == nil {
		t.Fatal("must reject check slot")
	}
	if a.backupInProgress["CHECKING"] {
		t.Fatal("rejected admission acquired slot")
	}
	a, path := newExperimentalOperationsTestApp(t, false)
	a.manifestRows = func(context.Context, string, func(backupManifestRow) error) error {
		return errors.New("synthetic manifest failure")
	}
	rr := experimentalOperationRequest(a, a.handleBackupUnback, "/api/backup-unback/"+experimentalTestUDID, "")
	op := waitNativeOperation(t, a, rr)
	if op.State != "failed" {
		t.Fatalf("unpack false success: %+v", op)
	}
	if _, err := os.Stat(filepath.Join(path, "_unback_")); !os.IsNotExist(err) {
		t.Fatal("failed unpack published output")
	}
}

func TestNativeOperationBoundedMemoryAndPanic(t *testing.T) {
	a := newApplication()
	a.nativeOperations = make(map[string]nativeOperation)
	at := time.Now().UTC()
	for i := 0; i < nativeOperationLimit; i++ {
		id := fmt.Sprintf("op-%032x", i)
		a.nativeOperations[id] = nativeOperation{ID: id, State: "succeeded", StartedAt: at, CompletedAt: &at}
	}
	rr := httptest.NewRecorder()
	released := make(chan struct{})
	a.startNativeOperation(rr, "SYNTHETIC", "unpack", time.Second, func() { close(released) }, func(context.Context) error { panic("synthetic-secret") })
	op := waitNativeOperation(t, a, rr)
	if op.State != "failed" || len(a.nativeOperations) != nativeOperationLimit {
		t.Fatalf("bad bounded panic record: %+v len=%d", op, len(a.nativeOperations))
	}
	select {
	case <-released:
	default:
		t.Fatal("panic did not release slot")
	}
	for id, item := range a.nativeOperations {
		item.State = "running"
		item.CompletedAt = nil
		a.nativeOperations[id] = item
	}
	rr = httptest.NewRecorder()
	didRelease := false
	a.startNativeOperation(rr, "OTHER", "unpack", time.Second, func() { didRelease = true }, func(context.Context) error { t.Error("capacity rejected operation ran"); return nil })
	if rr.Code != 503 || !didRelease || len(a.nativeOperations) != nativeOperationLimit {
		t.Fatal("capacity admission incorrect")
	}
}

func TestNativeRestoreSwitchDefaultAndExplicitSave(t *testing.T) {
	a := newConfigPersistenceTestApp(t)
	cfg := a.defaultBackupConfig("SYNTHETIC", "Synthetic phone")
	cfg.RegistrationState = registrationRegistered
	a.configs[cfg.UDID] = cfg
	if cfg.RestoreEnabled {
		t.Fatal("restore must default off")
	}
	policy := cfg.History
	for _, tc := range []struct {
		body string
		want bool
	}{{`{}`, false}, {`{"restore_enabled":true}`, true}, {`{"backup_interval":12}`, true}, {`{"restore_enabled":false}`, false}} {
		rr := experimentalOperationRequest(a, a.handleSaveConfig, "/api/save-config/SYNTHETIC", tc.body)
		if rr.Code != 200 {
			t.Fatalf("save=%d %s", rr.Code, rr.Body.String())
		}
		saved, err := a.configStore.Load()
		if err != nil || saved[cfg.UDID].RestoreEnabled != tc.want || a.configs[cfg.UDID].RestoreEnabled != tc.want {
			t.Fatalf("restore switch not persisted: %v", err)
		}
		if a.configs[cfg.UDID].History != policy {
			t.Fatal("restore switch must not change history policy")
		}
	}
}

func TestNativeOperationStatusAuthentication(t *testing.T) {
	a, cookie := webUITestApplication(t)
	op := nativeOperation{ID: "op-" + strings.Repeat("a", 32), UDID: "SYNTHETIC", Kind: "unpack", State: "running", StartedAt: time.Now().UTC()}
	a.nativeOperations = map[string]nativeOperation{op.ID: op}
	path := "/api/native-operation/" + op.ID + "?udid=SYNTHETIC"
	if w := webUITestRequest(t, a, a.handleNativeOperation, "GET", path, "", nil); w.Code != 401 {
		t.Fatalf("anonymous status=%d", w.Code)
	}
	w := webUITestRequest(t, a, a.handleNativeOperation, "GET", path, "", cookie)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status=%d headers=%v", w.Code, w.Header())
	}
}

func TestNativeRestoreRejectsHistoricalAndCrossDeviceSelectors(t *testing.T) {
	a, runner, _ := p4App(t, "SYNTHETIC", "Synthetic phone")
	a.configs["SYNTHETIC"].RestoreEnabled = true
	for _, field := range []string{`"point_id":"point"`, `"target_udid":"OTHER"`, `"backupId":"historical"`} {
		body := `{"confirmations":{"understand":true,"device_name":"Synthetic phone"},"options":{"reboot":false},` + field + `}`
		rr := experimentalOperationRequest(a, a.handleRestore, "/api/restore/SYNTHETIC", body)
		if rr.Code != 400 {
			t.Fatalf("invalid selector accepted: %d %s", rr.Code, rr.Body.String())
		}
	}
	if _, ok := runner.lastCall(); ok {
		t.Fatal("invalid restore reached command runner")
	}
}

func TestNativeOperationTimeoutIsNotSuccess(t *testing.T) {
	a := newApplication()
	rr := httptest.NewRecorder()
	a.startNativeOperation(rr, "SYNTHETIC", "restore", time.Millisecond, func() {}, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	op := waitNativeOperation(t, a, rr)
	if op.State != "failed" || op.ErrorCode != "operation_timeout" {
		t.Fatalf("timeout not reported: %+v", op)
	}
}

func TestLegacyRestoreRequiresNewPreflight(t *testing.T) {
	app, runner, _ := p4App(t, "RST-OK", "MyiPad")
	app.mu.Lock()
	app.configs["RST-OK"].RestoreEnabled = true
	app.mu.Unlock()
	// device_name 带空白，应 trim 后精确匹配
	body := `{"confirmations":{"understand":true,"device_name":"  MyiPad  "},"password":"pw","options":{"reboot":true}}`
	req := withCSRF(httptest.NewRequest(http.MethodPost, "/api/restore/RST-OK", strings.NewReader(body)))
	rr := httptest.NewRecorder()
	app.handleRestore(rr, req)
	if rr.Code != http.StatusGone || !strings.Contains(rr.Body.String(), "restore_preflight_required") {
		t.Fatalf("旧入口必须要求重新预检: %d %s", rr.Code, rr.Body.String())
	}
	if _, called := runner.lastCall(); called {
		t.Fatal("旧还原入口绕过预检启动工具")
	}
}
