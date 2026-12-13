//go:build linux

package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"iphonebackup/internal/i18n"
)

// Same synthetic fixture as the commit tests: everything lives below t.TempDir.
func transferRouteRequest(app *application, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if method == http.MethodPost {
		req.Header.Set(csrfHeader, app.csrfManager.Token())
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func transferRouteStart(app *application, directory string, deviceFolder bool) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]any{"backup_directory": directory, "device_folder": deviceFolder})
	return transferRouteRequest(app, http.HandlerFunc(app.handleBackupTransfer), http.MethodPost, "/api/backup-transfer/CONTROL", string(body))
}

func transferRouteStatus(t *testing.T, app *application, handler http.Handler) backupTransferStatus {
	t.Helper()
	rr := transferRouteRequest(app, handler, http.MethodGet, "/api/backup-transfer/CONTROL", "")
	var status backupTransferStatus
	if rr.Code != http.StatusOK || rr.Header().Get("Cache-Control") != "no-store" || decodeStrictJSON(rr.Body.Bytes(), &status) != nil {
		t.Fatalf("status read failed: %d %s", rr.Code, rr.Body.String())
	}
	return status
}

func transferRouteCode(rr *httptest.ResponseRecorder) string {
	var reply struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &reply)
	return reply.Code
}

func transferRouteRuns(app *application) (runs, operations int) {
	app.mu.RLock()
	defer app.mu.RUnlock()
	return len(app.backupTransfers), len(app.nativeOperations)
}

func transferRouteRegister(app *application, destination, phase string) *backupTransferRun {
	run := &backupTransferRun{destination: destination, phase: phase}
	app.mu.Lock()
	app.backupTransfers = map[string]*backupTransferRun{"CONTROL": run}
	app.mu.Unlock()
	return run
}

func transferRouteCancel(app *application) *httptest.ResponseRecorder {
	return transferRouteRequest(app, http.HandlerFunc(app.handleBackupTransferCancel), http.MethodPost, "/api/backup-transfer-cancel/CONTROL", "")
}

func TestBackupTransferRouteMovesEveryBackup(t *testing.T) {
	for _, deviceFolder := range []bool{false, true} {
		name := "selected folder"
		if deviceFolder {
			name = "device folder"
		}
		t.Run(name, func(t *testing.T) {
			app, point, destination := transferCommitFixture(t)
			selected := destination
			if deviceFolder {
				selected = app.paths.BackupsRoot
				destination = filepath.Join(selected, "Test phone ONTROL")
			}
			status := transferRouteStatus(t, app, http.HandlerFunc(app.handleBackupTransfer))
			if status.Running || status.Operation != nil || status.UDID != "CONTROL" {
				t.Fatalf("idle status: %+v", status)
			}
			rr := transferRouteStart(app, selected+"/", deviceFolder)
			if rr.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("start reply may be cached")
			}
			op := waitNativeOperation(t, app, rr)
			if op.State != "succeeded" || op.Kind != "transfer" || op.UDID != "CONTROL" || op.ErrorCode != "" {
				t.Fatalf("operation: %+v", op)
			}
			status = transferRouteStatus(t, app, http.HandlerFunc(app.handleBackupTransfer))
			if status.Running || status.Phase != "" || status.CancelRequested || status.Operation == nil || status.Operation.ID != op.ID || status.Operation.State != "succeeded" {
				t.Fatalf("finished status: %+v", status)
			}
			if flags := transferCommitUncertainFlags(app); flags != [5]bool{} {
				t.Fatalf("successful transfer left a fence: %v", flags)
			}
			assertTransferSourceIdle(t, app)
			transferCommitMoved(t, app, point, destination)
		})
	}
}

func TestBackupTransferRouteRejectsBeforeStarting(t *testing.T) {
	app, _, destination := transferCommitFixture(t)
	source := app.configs["CONTROL"].BackupDirectory
	before, metadata := transferCommitTree(t, source), transferCommitMetadata(t, app)
	existing := filepath.Join(source, "existing")
	if err := os.Mkdir(existing, 0755); err != nil {
		t.Fatal(err)
	}
	before[existing] = ""
	handler := http.HandlerFunc(app.handleBackupTransfer)
	post := func(path, body string) *httptest.ResponseRecorder {
		return transferRouteRequest(app, handler, http.MethodPost, path, body)
	}
	start := func(directory string, deviceFolder bool) func() *httptest.ResponseRecorder {
		return func() *httptest.ResponseRecorder { return transferRouteStart(app, directory, deviceFolder) }
	}
	for name, tc := range map[string]struct {
		send   func() *httptest.ResponseRecorder
		status int
		code   string
	}{
		"method": {func() *httptest.ResponseRecorder {
			return transferRouteRequest(app, handler, http.MethodPut, "/api/backup-transfer/CONTROL", "{}")
		}, http.StatusMethodNotAllowed, i18n.MethodNotAllowed},
		"missing csrf": {func() *httptest.ResponseRecorder {
			rr := httptest.NewRecorder()
			handler(rr, httptest.NewRequest(http.MethodPost, "/api/backup-transfer/CONTROL", strings.NewReader(`{"backup_directory":"`+destination+`"}`)))
			return rr
		}, http.StatusForbidden, i18n.CSRFRequired},
		"invalid device": {func() *httptest.ResponseRecorder { return post("/api/backup-transfer/a_b", `{}`) }, http.StatusBadRequest, i18n.InvalidUDID},
		"status of invalid device": {func() *httptest.ResponseRecorder {
			return transferRouteRequest(app, handler, http.MethodGet, "/api/backup-transfer/a_b", "")
		}, http.StatusBadRequest, i18n.InvalidUDID},
		"status of unknown device": {func() *httptest.ResponseRecorder {
			return transferRouteRequest(app, handler, http.MethodGet, "/api/backup-transfer/MISSING", "")
		}, http.StatusNotFound, i18n.DeviceNotFound},
		"unregistered device": {func() *httptest.ResponseRecorder {
			return post("/api/backup-transfer/MISSING", `{"backup_directory":"`+destination+`"}`)
		}, http.StatusConflict, i18n.DeviceNotFound},
		"malformed json": {func() *httptest.ResponseRecorder { return post("/api/backup-transfer/CONTROL", `{`) }, http.StatusBadRequest, i18n.InvalidJSON},
		"unknown field": {func() *httptest.ResponseRecorder {
			return post("/api/backup-transfer/CONTROL", `{"backup_directory":"`+destination+`","delete_source":true}`)
		}, http.StatusBadRequest, i18n.InvalidJSON},
		"empty":              {start("  ", false), http.StatusBadRequest, i18n.DirectoryRequired},
		"relative":           {start("moved", false), http.StatusBadRequest, i18n.DirectoryAbsolute},
		"outside roots":      {start(filepath.Join(t.TempDir(), "outside"), false), http.StatusBadRequest, i18n.BackupDirectoryNotAllowed},
		"outside for folder": {start(t.TempDir(), true), http.StatusBadRequest, i18n.BackupDirectoryNotAllowed},
		"reserved name":      {start(filepath.Join(source, ".iosbackup-history", "moved"), false), http.StatusBadRequest, i18n.BackupDirectoryNotAllowed},
		"same location":      {start(source+"/nested/..", false), http.StatusConflict, i18n.TransferSameDirectory},
		"missing parent":     {start(filepath.Join(source, "absent", "moved"), false), http.StatusBadRequest, i18n.DirectoryCreateFailed},
		"existing folder":    {start(existing, false), http.StatusConflict, i18n.TransferDestinationExists},
	} {
		rr := tc.send()
		if rr.Code != tc.status || transferRouteCode(rr) != tc.code {
			t.Errorf("%s: %d %s", name, rr.Code, rr.Body.String())
		}
	}
	if rr := transferRouteStart(app, existing, false); !strings.Contains(rr.Body.String(), existing) {
		t.Errorf("existing folder is not named: %s", rr.Body.String())
	}

	app.mu.Lock()
	app.checkInProgress["CONTROL"] = true
	app.mu.Unlock()
	if rr := transferRouteStart(app, destination, false); rr.Code != http.StatusConflict || transferRouteCode(rr) != i18n.Busy {
		t.Errorf("busy device: %d %s", rr.Code, rr.Body.String())
	}
	app.mu.Lock()
	delete(app.checkInProgress, "CONTROL")
	app.mu.Unlock()
	if runs, operations := transferRouteRuns(app); runs != 0 || operations != 0 {
		t.Fatalf("rejected request registered work: runs=%d operations=%d", runs, operations)
	}

	transferRouteRegister(app, destination, transferPhaseCopying)
	if rr := transferRouteStart(app, filepath.Join(source, "second"), false); rr.Code != http.StatusConflict || transferRouteCode(rr) != i18n.Busy {
		t.Errorf("second transfer of one device: %d %s", rr.Code, rr.Body.String())
	}
	if runs, operations := transferRouteRuns(app); runs != 1 || operations != 0 {
		t.Fatalf("second transfer replaced the first: runs=%d operations=%d", runs, operations)
	}
	if !reflect.DeepEqual(before, transferCommitTree(t, source)) || !reflect.DeepEqual(metadata, transferCommitMetadata(t, app)) {
		t.Fatal("rejected request changed data or metadata")
	}
	assertTransferSourceIdle(t, app)
}

func TestBackupTransferRouteCancel(t *testing.T) {
	assertUnchanged := func(t *testing.T, app *application, source string, err error) {
		t.Helper()
		var failure *nativeOperationFailure
		if !errors.Is(err, context.Canceled) || errors.As(err, &failure) || errors.Is(err, errBackupTransferCommitUncertain) {
			t.Fatalf("cancelled transfer returned %v", err)
		}
		if flags := transferCommitUncertainFlags(app); flags != [5]bool{} {
			t.Fatalf("cancelled transfer fenced the application: %v", flags)
		}
		memory, store, disk := transferCommitDirectories(t, app)
		if memory != source || store != source || disk != source {
			t.Fatalf("cancelled transfer moved the location: %q %q %q", memory, store, disk)
		}
		assertTransferSourceIdle(t, app)
	}

	t.Run("nothing running", func(t *testing.T) {
		app, _, _ := transferCommitFixture(t)
		if rr := transferRouteCancel(app); rr.Code != http.StatusNotFound || transferRouteCode(rr) != i18n.NotFound {
			t.Fatalf("%d %s", rr.Code, rr.Body.String())
		}
		handler := http.HandlerFunc(app.handleBackupTransferCancel)
		if rr := transferRouteRequest(app, handler, http.MethodGet, "/api/backup-transfer-cancel/CONTROL", ""); rr.Code != http.StatusMethodNotAllowed {
			t.Fatalf("method: %d", rr.Code)
		}
		rr := httptest.NewRecorder()
		handler(rr, httptest.NewRequest(http.MethodPost, "/api/backup-transfer-cancel/CONTROL", nil))
		if rr.Code != http.StatusForbidden || transferRouteCode(rr) != i18n.CSRFRequired {
			t.Fatalf("missing csrf: %d %s", rr.Code, rr.Body.String())
		}
		if rr := transferRouteRequest(app, handler, http.MethodPost, "/api/backup-transfer-cancel/a_b", ""); rr.Code != http.StatusBadRequest {
			t.Fatalf("invalid device: %d", rr.Code)
		}
	})

	t.Run("final switch", func(t *testing.T) {
		app, _, destination := transferCommitFixture(t)
		cancelled := false
		run := transferRouteRegister(app, destination, transferPhaseCommitting)
		run.cancel = func() { cancelled = true }
		if rr := transferRouteCancel(app); rr.Code != http.StatusConflict || transferRouteCode(rr) != i18n.TransferNotCancellable {
			t.Fatalf("%d %s", rr.Code, rr.Body.String())
		}
		if cancelled || run.cancelRequested {
			t.Fatal("final switch was interrupted")
		}
	})

	t.Run("before the worker starts", func(t *testing.T) {
		app, point, destination := transferCommitFixture(t)
		source := app.configs["CONTROL"].BackupDirectory
		run := transferRouteRegister(app, destination, transferPhasePreparing)
		rr := transferRouteCancel(app)
		var status backupTransferStatus
		if rr.Code != http.StatusAccepted || decodeStrictJSON(rr.Body.Bytes(), &status) != nil || !status.Running || !status.CancelRequested || status.Phase != transferPhasePreparing || status.Destination != destination {
			t.Fatalf("%d %s", rr.Code, rr.Body.String())
		}
		assertUnchanged(t, app, source, app.runBackupTransfer(context.Background(), "CONTROL", run, nil))
		if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("cancelled before copying, yet the destination exists:", err)
		}
		app.mu.Lock()
		delete(app.backupTransfers, "CONTROL")
		app.mu.Unlock()
		if op := waitNativeOperation(t, app, transferRouteStart(app, destination, false)); op.State != "succeeded" {
			t.Fatalf("retry after cancel: %+v", op)
		}
		transferCommitMoved(t, app, point, destination)
	})

	// "commit" models a cancel that wins the lock before the context is observed.
	for _, at := range []string{"copy:0", "verify", "commit"} {
		t.Run("during "+at, func(t *testing.T) {
			app, _, destination := transferCommitFixture(t)
			source := app.configs["CONTROL"].BackupDirectory
			before, metadata := transferCommitTree(t, source), transferCommitMetadata(t, app)
			run := transferRouteRegister(app, destination, transferPhasePreparing)
			reached, phase := false, ""
			err := app.runBackupTransfer(context.Background(), "CONTROL", run, func(step string) error {
				if step != at {
					return nil
				}
				reached = true
				app.mu.Lock()
				phase = run.phase
				if at == "commit" {
					run.cancelRequested = true
				}
				app.mu.Unlock()
				if at != "commit" {
					if rr := transferRouteCancel(app); rr.Code != http.StatusAccepted {
						t.Errorf("cancel: %d %s", rr.Code, rr.Body.String())
					}
				}
				return nil
			})
			want := map[string]string{"copy:0": transferPhaseCopying, "verify": transferPhaseCopying, "commit": transferPhaseVerifying}[at]
			if !reached || phase != want {
				t.Fatalf("reached=%v phase=%q want %q", reached, phase, want)
			}
			assertUnchanged(t, app, source, err)
			if !reflect.DeepEqual(metadata, transferCommitMetadata(t, app)) || !reflect.DeepEqual(before, transferCommitTree(t, source, "moved")) {
				t.Fatal("cancelled transfer changed source data or saved metadata")
			}
			if run.phase == transferPhaseCommitting {
				t.Fatal("cancelled transfer reached the final switch")
			}
		})
	}
}

func TestBackupTransferRouteReportsUncertainSwitch(t *testing.T) {
	app, _, destination := transferCommitFixture(t)
	source := app.configs["CONTROL"].BackupDirectory
	run := transferRouteRegister(app, destination, transferPhasePreparing)
	phase := ""
	rr := httptest.NewRecorder()
	app.startNativeOperation(rr, "CONTROL", "transfer", time.Minute, func() {
		app.mu.Lock()
		delete(app.backupTransfers, "CONTROL")
		app.mu.Unlock()
	}, func(ctx context.Context) error {
		return app.runBackupTransfer(ctx, "CONTROL", run, func(step string) error {
			if step != "rename:backup_configs.json:after" {
				return nil
			}
			phase = run.phase // The worker itself wrote it; nothing else touches run here.
			return errors.New("injected")
		})
	})
	op := waitNativeOperation(t, app, rr)
	if op.State != "failed" || op.ErrorCode != "transfer_commit_uncertain" || phase != transferPhaseCommitting {
		t.Fatalf("operation=%+v phase=%q", op, phase)
	}
	if flags := transferCommitUncertainFlags(app); flags != [5]bool{true, true, true, true, true} {
		t.Fatalf("uncertain switch left a writer open: %v", flags)
	}
	app.mu.RLock()
	memory := app.configs["CONTROL"].BackupDirectory
	app.mu.RUnlock()
	if memory != source {
		t.Fatalf("uncertain switch published %q", memory)
	}

	// The fence answers 503 everywhere else; the outcome must stay readable.
	guarded := app.startupMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/native-operation/"):
			app.handleNativeOperation(w, r)
		case strings.HasPrefix(r.URL.Path, "/api/backup-transfer-cancel/"):
			app.handleBackupTransferCancel(w, r)
		default:
			app.handleBackupTransfer(w, r)
		}
	}))
	read := transferRouteRequest(app, guarded, http.MethodGet, "/api/native-operation/"+op.ID+"?udid=CONTROL", "")
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), `"error_code":"transfer_commit_uncertain"`) {
		t.Fatalf("operation unreadable after the fence: %d %s", read.Code, read.Body.String())
	}
	status := transferRouteStatus(t, app, guarded)
	if status.Running || status.Operation == nil || status.Operation.ErrorCode != "transfer_commit_uncertain" {
		t.Fatalf("status after the fence: %+v", status)
	}
	for _, path := range []string{"/api/backup-transfer/CONTROL", "/api/backup-transfer-cancel/CONTROL"} {
		if rr := transferRouteRequest(app, guarded, http.MethodPost, path, `{"backup_directory":"`+destination+`-again"}`); rr.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s admitted behind the fence: %d %s", path, rr.Code, rr.Body.String())
		}
	}
	if rr := transferRouteStart(app, destination+"-again", false); rr.Code != http.StatusConflict {
		t.Fatalf("handler admitted another transfer: %d %s", rr.Code, rr.Body.String())
	}
	if runs, operations := transferRouteRuns(app); runs != 0 || operations != 1 {
		t.Fatalf("runs=%d operations=%d", runs, operations)
	}
}

func TestBackupTransferRouteFailureCodes(t *testing.T) {
	t.Run("destination appeared", func(t *testing.T) {
		app, _, destination := transferCommitFixture(t)
		source := app.configs["CONTROL"].BackupDirectory
		if err := os.Mkdir(destination, 0755); err != nil {
			t.Fatal(err)
		}
		run := transferRouteRegister(app, destination, transferPhasePreparing)
		err := app.runBackupTransfer(context.Background(), "CONTROL", run, nil)
		var failure *nativeOperationFailure
		if !errors.As(err, &failure) || failure.code != "transfer_destination_exists" || !errors.Is(err, os.ErrExist) {
			t.Fatalf("err=%v", err)
		}
		if memory, store, disk := transferCommitDirectories(t, app); memory != source || store != source || disk != source {
			t.Fatalf("failed transfer moved the location: %q %q %q", memory, store, disk)
		}
		assertTransferSourceIdle(t, app)
	})

	t.Run("device taken meanwhile", func(t *testing.T) {
		app, _, destination := transferCommitFixture(t)
		run := transferRouteRegister(app, destination, transferPhasePreparing)
		app.mu.Lock()
		app.checkInProgress["CONTROL"] = true
		app.mu.Unlock()
		err := app.runBackupTransfer(context.Background(), "CONTROL", run, nil)
		var failure *nativeOperationFailure
		if !errors.As(err, &failure) || failure.code != "transfer_device_busy" {
			t.Fatalf("err=%v", err)
		}
		if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("busy device still created the destination:", err)
		}
	})

	t.Run("deadline", func(t *testing.T) {
		app, _, destination := transferCommitFixture(t)
		run := transferRouteRegister(app, destination, transferPhasePreparing)
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		err := app.runBackupTransfer(ctx, "CONTROL", run, nil)
		var failure *nativeOperationFailure
		if !errors.Is(err, context.DeadlineExceeded) || errors.As(err, &failure) {
			t.Fatalf("err=%v", err)
		}
		assertTransferSourceIdle(t, app)
	})

	// A specific code must not be replaced by the context error it wraps.
	t.Run("specific code wins", func(t *testing.T) {
		app, _, _ := transferCommitFixture(t)
		rr := httptest.NewRecorder()
		app.startNativeOperation(rr, "CONTROL", "transfer", time.Minute, func() {}, func(context.Context) error {
			return &nativeOperationFailure{code: "transfer_commit_uncertain", err: context.DeadlineExceeded}
		})
		if op := waitNativeOperation(t, app, rr); op.State != "failed" || op.ErrorCode != "transfer_commit_uncertain" {
			t.Fatalf("operation: %+v", op)
		}
	})
}
