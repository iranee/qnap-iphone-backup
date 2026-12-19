package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestManualCheckTaskOutcomeMatchesAttempt(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		err         error
	}{
		{"passed", backupStateSucceeded, nil},
		{"issues", backupStateSucceeded, nil},
		{"cancelled", backupStateStopped, context.Canceled},
		{"timeout", backupStateInterrupted, context.DeadlineExceeded},
		{"read_failed", backupStateFailed, errors.New("unreadable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _, _ := checkFixture(t)
			t.Cleanup(app.closeBackupIndex)
			app.configs["OFFLINE"].Name = "Saved test phone"
			app.backupJobRecords = openJobTestStore(t, t.TempDir(), defaultBackupJobLimits())
			app.manifestRows = func(context.Context, string, func(backupManifestRow) error) error { return tc.err }
			if tc.name == "issues" {
				app.manifestRows = checkRows(backupManifestRow{FileID: strings.Repeat("a", 40), Flags: 1})
			}
			manager := app.backupIndexManager()
			manager.slot <- struct{}{}
			id, err := app.startBackupCheck("OFFLINE", "manifest")
			if err != nil {
				t.Fatal(err)
			}
			app.mu.RLock()
			run := app.backupChecks["OFFLINE"]
			app.mu.RUnlock()
			<-manager.slot
			<-run.done
			summary, _, ok := app.backupJobRecords.events(id, 0, 100)
			if !ok || summary.State != tc.state {
				t.Fatal("wrong check task outcome", summary.State, summary.Check)
			}
			if summary.DeviceName != "Saved test phone" {
				t.Fatal("saved device name ignored", summary.DeviceName)
			}
			if tc.name == "issues" && (summary.Check.State != "issues" || summary.Check.MissingObjects != 1) {
				t.Fatal("completed scan lost its missing-file conclusion", summary.Check)
			}
		})
	}
}

func TestHistoryReviewTimeoutIsInterruptedAndKeepsReason(t *testing.T) {
	app, _, point := historyHTTPFixture(t)
	app.backupIndexManager().close()
	app.mu.Lock()
	app.backupIndex = nil
	app.mu.Unlock()
	app.backupJobRecords = openJobTestStore(t, t.TempDir(), defaultBackupJobLimits())
	app.mu.Lock()
	app.devices[point.UDID] = nil
	app.configs[point.UDID].Name = "Offline history phone"
	app.mu.Unlock()
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	app.rootCtx = ctx
	store, err := app.backupStorage.store(point.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	release, err := app.acquireHistoryMutation(point.UDID)
	if err != nil {
		t.Fatal(err)
	}
	manager := app.backupIndexManager()
	manager.slot <- struct{}{}
	id, err := app.startHistoryReview(store, point, backupCheckOptions{}, release)
	if err != nil {
		<-manager.slot
		release()
		t.Fatal(err)
	}
	service := app.historyService()
	service.mu.Lock()
	run := service.reviews[point.ID]
	service.mu.Unlock()
	<-run.done
	<-manager.slot
	summary, _, _ := app.backupJobRecords.events(id, 0, 100)
	if summary.State != backupStateInterrupted || summary.Check.Reason != "timeout" || summary.Check.Freshness != "unknown" || run.Result.Freshness != "unknown" {
		t.Fatal("timeout was presented as cancellation or success", summary)
	}
	if summary.DeviceName != "Offline history phone" {
		t.Fatal("history check ignored saved device name", summary.DeviceName)
	}
}

func TestCancelledCurrentCheckRetainsCompletedEvidence(t *testing.T) {
	app, source, _ := checkFixture(t)
	app.backupJobRecords = openJobTestStore(t, t.TempDir(), defaultBackupJobLimits())
	job := jobFixture(40)
	job.UDID = "OFFLINE"
	job.Operation = "check"
	app.backupJobRecords.start(job)
	passed := backupCheckResult{ID: job.ID, Kind: "manifest", State: "passed", Freshness: "current", StartedAt: jobTestNow, CompletedAt: jobTestNow, SourceKey: source.Key, SourceIdentity: source.Identity, SourceFingerprint: source.Fingerprint}
	app.backupJobRecords.setCheck(job.ID, passed)
	app.backupJobRecords.finish(job.ID, backupStateSucceeded, "", jobTestNow)
	latest := passed
	latest.ID = "bkp-000000000099"
	latest.State = "unavailable"
	latest.Reason = "cancelled"
	app.backupCheckResults = map[string]backupCheckResult{"OFFLINE": latest}
	app.mu.RLock()
	view := app.backupCheckSnapshotUnsafe("OFFLINE")
	app.mu.RUnlock()
	data, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err = json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	previous, ok := decoded["last_completed"].(map[string]any)
	if !ok || previous["state"] != "passed" || decoded["reason"] != "cancelled" {
		t.Fatal("latest attempt or prior evidence lost", decoded)
	}
}

func TestHistoryReviewLogRootResultAndReleaseOrder(t *testing.T) {
	for _, mode := range []string{"passed", "save-failed", "cancelled", "source-missing", "source-changed"} {
		t.Run(mode, func(t *testing.T) {
			app, _, point := historyHTTPFixture(t)
			app.backupJobRecords = openJobTestStore(t, t.TempDir(), defaultBackupJobLimits())
			store, err := app.backupStorage.store(point.StoreID)
			if err != nil {
				t.Fatal(err)
			}
			var location string
			for _, loc := range app.historyLocations(point.UDID) {
				if loc.ID == point.StoreID {
					location = loc.Path
				}
			}
			root := filepath.Dir(filepath.Dir(filepath.Dir(location)))
			otherRoot := t.TempDir()
			app.configs[point.UDID].BackupDirectory = otherRoot
			app.manifestRows = checkRows(backupManifestRow{FileID: strings.Repeat("a", 40), Flags: 2})
			identity := filepath.Join(location, "store.json")
			if mode == "save-failed" {
				app.manifestRows = func(context.Context, string, func(backupManifestRow) error) error {
					// 仅移走本测试临时存储的身份文件，使 RecordReview 而非 reader 失败。
					return os.Rename(identity, identity+".away")
				}
			} else if mode == "source-changed" {
				app.manifestRows = func(_ context.Context, source string, _ func(backupManifestRow) error) error {
					return os.WriteFile(filepath.Join(filepath.Dir(source), "Status.plist"), []byte(`<plist><dict><key>SnapshotState</key><string>unfinished</string></dict></plist>`), 0600)
				}
			}
			var missingDirectory string
			if mode == "source-missing" {
				lease, err := store.Acquire(point.ID)
				if err != nil {
					t.Fatal(err)
				}
				missingDirectory = lease.Directory
				lease.Close()
			}
			release, err := app.acquireHistoryMutation(point.UDID)
			if err != nil {
				t.Fatal(err)
			}
			manager := app.backupIndexManager()
			manager.slot <- struct{}{}
			var sink *deviceOperationLog
			released := false
			id, err := app.startHistoryReview(store, point, backupCheckOptions{}, func() {
				if app.activeDeviceLog(point.UDID) != nil {
					t.Error("source released while log still bound")
				}
				if sink != nil {
					sink.mu.Lock()
					closed := sink.closed
					sink.mu.Unlock()
					if !closed {
						t.Error("source released before log closed")
					}
				}
				released = true
				release()
			})
			if err != nil {
				<-manager.slot
				t.Fatal(err)
			}
			sink = app.activeDeviceLog(point.UDID)
			if sink == nil || sink.directory != filepath.Join(root, "logs") {
				t.Fatal("review log bound to wrong root")
			}
			service := app.historyService()
			service.mu.Lock()
			run := service.reviews[point.ID]
			service.mu.Unlock()
			queued, _, ok := app.backupJobRecords.events(id, 0, 100)
			if !ok || queued.Check == nil || queued.Check.Freshness != "unknown" || run.Result.Freshness != "unknown" {
				t.Error("queued review claimed current evidence", queued.Check, run.Result)
			}
			if mode == "source-missing" {
				if err := os.Rename(missingDirectory, missingDirectory+".away"); err != nil {
					<-manager.slot
					t.Fatal(err)
				}
			}
			if mode == "cancelled" {
				run.cancel()
			} else {
				<-manager.slot
			}
			select {
			case <-run.done:
			case <-time.After(5 * time.Second):
				t.Fatal("review did not finish")
			}
			if mode == "cancelled" {
				<-manager.slot
			}
			if mode == "save-failed" {
				if err := os.Rename(identity+".away", identity); err != nil {
					t.Fatal(err)
				}
			} else if mode == "source-missing" {
				if err := os.Rename(missingDirectory+".away", missingDirectory); err != nil {
					t.Fatal(err)
				}
				// Missing objects also block review publication. Restore the fixture and
				// recover normally; Recover rejects any leaked source lease with ErrBusy.
				if _, err := store.Recover(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			inUse, err := store.InUse(point.ID)
			if err != nil || inUse || !released || app.backupInProgress[point.UDID] || app.historyReviewInProgress[point.UDID] {
				t.Fatalf("done closed before cleanup: leased=%t released=%t err=%v", inUse, released, err)
			}
			text := backupCheckLogText(t, root, id)
			for _, event := range []string{"backup.check.started", "backup.check.completed", "history.review.completed"} {
				if strings.Count(text, "event="+event+" ") != 1 {
					t.Fatalf("wrong count for %s: %s", event, text)
				}
			}
			if !strings.Contains(text, "content_hash_checked=false") || !strings.Contains(text, fmt.Sprintf("point=%q", point.ID)) {
				t.Fatal("missing scope or point", text)
			}
			if _, err := os.Stat(filepath.Join(otherRoot, "logs")); !os.IsNotExist(err) {
				t.Fatal("review wrote logs into current config instead of selected history", err)
			}
			if err := filepath.WalkDir(location, func(path string, entry os.DirEntry, err error) error {
				if err == nil && entry.IsDir() && entry.Name() == "logs" {
					t.Errorf("review logs inside historical objects/work: %s", path)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			summary, _, _ := app.backupJobRecords.events(id, 0, 100)
			wantFreshness := "current"
			if mode == "cancelled" || mode == "source-missing" {
				wantFreshness = "unknown"
			} else if mode == "source-changed" {
				wantFreshness = "stale"
			}
			response := httptest.NewRecorder()
			app.historyReviewStatus(response, point.ID)
			var status struct {
				Result backupCheckResult `json:"result"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
				t.Fatal(err)
			}
			if response.Code != 200 || run.Result.Freshness != wantFreshness || summary.Check == nil || summary.Check.Freshness != wantFreshness || status.Result.Freshness != wantFreshness {
				t.Fatalf("review freshness changed: want=%s run=%+v task=%+v response=%s", wantFreshness, run.Result, summary.Check, response.Body.String())
			}
			for _, result := range []backupCheckResult{run.Result, *summary.Check, status.Result} {
				if !strings.Contains(text, "event=backup.check.completed "+backupCheckLogSummary(result)) {
					t.Fatalf("logged result differs from review/task/response: %+v\n%s", result, text)
				}
			}
			switch mode {
			case "passed":
				if !run.Saved || run.Result.State != "passed" || summary.State != backupStateSucceeded || !strings.Contains(text, "saved=true check_state=passed") {
					t.Fatal("passed review not recorded", text)
				}
			case "save-failed":
				if run.Saved || run.Result.State != "passed" || summary.State != backupStateFailed || !strings.Contains(text, "event=history.review.save_failed") || !strings.Contains(text, "stage=record_review") || !strings.Contains(text, "saved=false check_state=passed") {
					t.Fatal("save failure hidden or check result changed", text)
				}
			case "cancelled":
				if !run.Saved || run.Result.Reason != "cancelled" || summary.State != backupStateStopped || !strings.Contains(text, "metadata_complete=false manifest_complete=false records_checked=0") {
					t.Fatal("queued cancellation was misreported", text)
				}
			case "source-missing":
				if run.Saved || run.Result.State != "issues" || run.Result.Reason != "metadata_missing" || run.Result.MetadataComplete || summary.State != backupStateFailed || !strings.Contains(text, "event=history.review.save_failed") || !strings.Contains(text, "stage=record_review") {
					t.Fatal("missing source evidence or publication failure was changed", text)
				}
			case "source-changed":
				if !run.Saved || run.Result.State != "unavailable" || run.Result.Reason != "source_changed" || run.Result.ManifestComplete || summary.State != backupStateFailed {
					t.Fatal("changed source evidence was changed", text)
				}
			}
		})
	}
}

func TestHistoryReviewEarlyFailuresReleaseOwnership(t *testing.T) {
	for _, mode := range []string{"acquire", "log", "manager", "service", "capacity"} {
		t.Run(mode, func(t *testing.T) {
			app, _, point := historyHTTPFixture(t)
			store, err := app.backupStorage.store(point.StoreID)
			if err != nil {
				t.Fatal(err)
			}
			originalID := point.ID
			manager := app.backupIndexManager()
			service := app.historyService()
			switch mode {
			case "acquire":
				point.ID = strings.Repeat("f", 32)
			case "log":
				lease, err := store.Acquire(point.ID)
				if err != nil {
					t.Fatal(err)
				}
				root := app.backupCheckLogDirectory(point.UDID, lease.Directory)
				lease.Close()
				logs := filepath.Join(root, "logs")
				if err := os.Rename(logs, logs+"-previous"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(logs, []byte("not a directory"), 0600); err != nil {
					t.Fatal(err)
				}
			case "manager":
				manager.mu.Lock()
				manager.closed = true
				manager.mu.Unlock()
				defer func() { manager.mu.Lock(); manager.closed = false; manager.mu.Unlock() }()
			case "service":
				service.closed = true
				defer func() { service.closed = false }()
			case "capacity":
				for i := 0; i < 256; i++ {
					service.reviews[fmt.Sprint(i)] = &historyReviewRun{Result: backupCheckResult{State: "running"}}
				}
				defer clear(service.reviews)
			}
			releases := 0
			id, err := app.startHistoryReview(store, point, backupCheckOptions{}, func() {
				releases++
				if app.activeDeviceLog(point.UDID) != nil {
					t.Error("early failure released source before closing log")
				}
			})
			if err == nil || id != "" || releases != 1 || app.activeDeviceLog(point.UDID) != nil {
				t.Fatalf("bad rejection cleanup: id=%s err=%v releases=%d", id, err, releases)
			}
			if inUse, err := store.InUse(originalID); err != nil || inUse {
				t.Fatalf("rejected review leaked lease: %t %v", inUse, err)
			}
			joined := make(chan struct{})
			go func() { manager.workers.Wait(); close(joined) }()
			select {
			case <-joined:
			case <-time.After(time.Second):
				t.Fatal("rejected review leaked worker")
			}
		})
	}
}

func TestBackupCheckHistoryPhaseLogsWithoutJobStore(t *testing.T) {
	for _, withStore := range []bool{false, true} {
		t.Run(fmt.Sprint(withStore), func(t *testing.T) {
			app, _, dir := checkFixture(t)
			root := filepath.Dir(dir)
			id := "bkp-000000000903"
			if withStore {
				app.backupJobRecords = openJobTestStore(t, t.TempDir(), defaultBackupJobLimits())
				app.backupJobRecords.start(&backupJobSeed{ID: id, UDID: "OFFLINE", StartedAt: app.nowTime()})
			}
			closeLog, err := app.startDeviceLog("OFFLINE", id, root)
			if err != nil {
				t.Fatal(err)
			}
			defer closeLog()
			point := strings.Repeat("a", 32)
			app.setHistoryJobPhase(&backupJob{id: id, udid: "OFFLINE"}, "reference", point)
			closeLog()
			text := backupCheckLogText(t, root, id)
			if !strings.Contains(text, fmt.Sprintf("event=backup.history.phase phase=%q point=%q", "reference", point)) {
				t.Fatal("missing phase/point", text)
			}
			if withStore {
				summary, _, _ := app.backupJobRecords.events(id, 0, 10)
				if summary.HistoryPhase != "reference" || summary.PointID != point || !summary.HistoryCommitted {
					t.Fatal("phase update was not persisted", summary)
				}
			}
		})
	}
}
