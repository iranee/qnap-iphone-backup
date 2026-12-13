package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBackupTransferUncertainBlocksPhoneAndArchiveAdmission(t *testing.T) {
	app := newBackupControlTestApp(t)
	app.mu.Lock()
	app.backupTransferUncertain = true
	app.startupState = "degraded"
	app.mu.Unlock()
	for _, udid := range []string{"CONTROL", "UNREGISTERED"} {
		app.mu.RLock()
		connectionErr := app.connectionAdmissionUnsafe(&device{UDID: udid})
		removalErr := app.deviceRemovalBlockedUnsafe(udid)
		archiveErr := app.deviceArchiveBlockedUnsafe(udid)
		app.mu.RUnlock()
		for name, err := range map[string]error{"phone": connectionErr, "device": removalErr, "archive": archiveErr} {
			if !errors.Is(err, errBackupTransferCommitUncertain) {
				t.Errorf("%s %s admitted or lost uncertainty: %v", udid, name, err)
			}
		}
	}
	if source, err := app.holdBackupTransferSource(context.Background(), "CONTROL"); source != nil || !errors.Is(err, errBackupTransferCommitUncertain) {
		t.Fatalf("another transfer admitted: source=%v err=%v", source, err)
	}
	if app.backupInProgress["CONTROL"] {
		t.Fatal("rejected transfer reserved the device")
	}
	for _, dev := range app.buildStatusSnapshot().Devices {
		if dev.OperationsAvailable {
			t.Fatal("status advertises available operations after uncertain commit")
		}
	}
}

func TestBackupTransferUncertainKeepsStatusButRejectsMutations(t *testing.T) {
	app := newBackupControlTestApp(t)
	app.backupTransferUncertain = true
	app.startupState = "degraded"
	called := false
	handler := app.startupMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tc := range []struct {
		method, path string
		allowed      bool
	}{
		{http.MethodGet, "/", true},
		{http.MethodGet, "/api/status", true},
		{http.MethodPost, "/api/save-config/CONTROL", false},
		{http.MethodPost, "/api/pair/CONTROL", false},
		{http.MethodPost, "/api/restore-start", false},
	} {
		called = false
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if called != tc.allowed || !tc.allowed && w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s: called=%t code=%d", tc.method, tc.path, called, w.Code)
		}
	}
}
