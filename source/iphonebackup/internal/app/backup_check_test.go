package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEncryptedCurrentCheckCreatesNoTask(t *testing.T) {
	app, _, dir := checkFixture(t)
	t.Cleanup(app.closeBackupIndex)
	app.backupJobRecords = openJobTestStore(t, t.TempDir(), defaultBackupJobLimits())
	if err := os.WriteFile(filepath.Join(dir, "Manifest.plist"), []byte(`<plist><dict><key>IsEncrypted</key><true/></dict></plist>`), 0600); err != nil {
		t.Fatal(err)
	}
	previous := backupCheckResult{Kind: "quick", State: "passed", Freshness: "unknown"}
	app.backupCheckResults = map[string]backupCheckResult{"OFFLINE": previous}
	for attempt := 0; attempt < 3; attempt++ {
		id, err := app.startBackupCheck("OFFLINE", "manifest")
		if id != "" || !errors.Is(err, errBackupIndexEncrypted) {
			t.Fatalf("unsupported encrypted file check was admitted: id=%q err=%v", id, err)
		}
		if records := app.backupJobRecords.list("OFFLINE"); len(records) != 0 {
			t.Fatal("unsupported check created task history")
		}
		if app.backupChecks["OFFLINE"] != nil || app.backupInProgress["OFFLINE"] {
			t.Fatal("rejected check left the backup busy")
		}
		if app.backupCheckResults["OFFLINE"] != previous {
			t.Fatal("rejected check replaced existing status evidence")
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/api/backup-check/OFFLINE", strings.NewReader(`{"action":"start"}`))
	r.Header.Set(csrfHeader, "test")
	w := httptest.NewRecorder()
	app.handleBackupCheck(w, r)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"code":"api.history_check_encrypted"`) {
		t.Fatalf("unsupported capability should be rejected synchronously: %d %s", w.Code, w.Body.String())
	}
	if len(app.backupJobRecords.list("OFFLINE")) != 0 {
		t.Fatal("API retry created a task")
	}
}

func TestCurrentCheckKeepsRealMetadataFailure(t *testing.T) {
	app, _, dir := checkFixture(t)
	t.Cleanup(app.closeBackupIndex)
	app.backupJobRecords = openJobTestStore(t, t.TempDir(), defaultBackupJobLimits())
	if err := os.WriteFile(filepath.Join(dir, "Manifest.plist"), []byte(`<plist><dict><key>IsEncrypted</key><string>invalid</string></dict></plist>`), 0600); err != nil {
		t.Fatal(err)
	}
	manager := app.backupIndexManager()
	manager.slot <- struct{}{}
	id, err := app.startBackupCheck("OFFLINE", "manifest")
	if err != nil {
		<-manager.slot
		t.Fatal(err)
	}
	app.mu.RLock()
	run := app.backupChecks["OFFLINE"]
	app.mu.RUnlock()
	<-manager.slot
	<-run.done
	record, _, ok := app.backupJobRecords.events(id, 0, 10)
	if !ok || record.Check == nil || record.Check.State != "issues" || record.Check.Reason != "metadata_invalid" {
		t.Fatal("invalid metadata was hidden as an unsupported encrypted check")
	}
}

func checkFixture(t *testing.T) (*application, backupIndexSource, string) {
	t.Helper()
	app, dir := indexSourceTestApp(t)
	for name, data := range map[string]string{
		"Manifest.plist": `<plist><dict><key>IsEncrypted</key><false/></dict></plist>`,
		"Info.plist":     `<plist><dict><key>Device Name</key><string>Phone</string></dict></plist>`,
		"Status.plist":   `<plist><dict><key>SnapshotState</key><string>finished</string></dict></plist>`,
		"Manifest.db":    "SQLite format 3\x00fixture",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	src, err := app.resolveBackupIndexSource(context.Background(), "OFFLINE")
	if err != nil {
		t.Fatal(err)
	}
	return app, src, dir
}
func checkRows(rows ...backupManifestRow) backupManifestRowStreamer {
	return func(_ context.Context, _ string, emit func(backupManifestRow) error) error {
		for _, row := range rows {
			if err := emit(row); err != nil {
				return err
			}
		}
		return nil
	}
}
func TestBackupCheckQuickAndDetailedCoverage(t *testing.T) {
	_, src, dir := checkFixture(t)
	quick := testPlistLimit.runBackupCheck(context.Background(), src, "quick", nil, nil)
	if quick.State != "passed" || !quick.MetadataComplete || quick.ManifestComplete {
		t.Fatalf("quick=%+v", quick)
	}
	id := strings.Repeat("a", 40)
	if err := os.Mkdir(filepath.Join(dir, "aa"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "aa", id), []byte("bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	full := testPlistLimit.runBackupCheck(context.Background(), src, "manifest", nil, checkRows(backupManifestRow{FileID: id, Flags: 1}, backupManifestRow{FileID: strings.Repeat("b", 40), Flags: 2}, backupManifestRow{FileID: strings.Repeat("c", 40), Flags: 4}))
	if full.State != "passed" || !full.ManifestComplete || full.RecordsChecked != 3 || full.ObjectsChecked != 1 {
		t.Fatalf("full=%+v", full)
	}
	if err := os.Remove(filepath.Join(dir, "aa", id)); err != nil {
		t.Fatal(err)
	}
	missing := testPlistLimit.runBackupCheck(context.Background(), src, "manifest", nil, checkRows(backupManifestRow{FileID: id, Flags: 1}))
	if missing.State != "issues" || missing.MissingObjects != 1 || !missing.ManifestComplete {
		t.Fatalf("missing=%+v", missing)
	}
}
func TestBackupCheckMetadataDistinguishesMissingFalseAndIncomplete(t *testing.T) {
	for _, tc := range []struct{ name, file, body, state string }{
		{"missing encryption", "Manifest.plist", `<plist><dict/></plist>`, "issues"},
		{"bad encryption", "Manifest.plist", `<plist><dict><key>IsEncrypted</key><string>false</string></dict></plist>`, "issues"},
		{"unfinished", "Status.plist", `<plist><dict><key>SnapshotState</key><string>in_progress</string></dict></plist>`, "issues"},
		{"missing state", "Status.plist", `<plist><dict/></plist>`, "issues"},
		{"invalid xml", "Info.plist", `broken`, "issues"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, src, dir := checkFixture(t)
			if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			got := testPlistLimit.runBackupCheck(context.Background(), src, "quick", nil, nil)
			if got.State != tc.state {
				t.Fatalf("result=%+v", got)
			}
		})
	}
}
func TestBackupCheckEncryptedAndUnsupportedRecords(t *testing.T) {
	_, src, dir := checkFixture(t)
	if err := os.WriteFile(filepath.Join(dir, "Manifest.plist"), []byte(`<plist><dict><key>IsEncrypted</key><true/></dict></plist>`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := testPlistLimit.runBackupCheck(context.Background(), src, "quick", nil, nil); got.State != "passed" {
		t.Fatalf("encrypted quick=%+v", got)
	}
	if got := testPlistLimit.runBackupCheck(context.Background(), src, "manifest", nil, nil); got.State != "unavailable" || got.Reason != "encrypted_manifest" || !got.MetadataComplete {
		t.Fatalf("encrypted scan=%+v", got)
	}
	_, src, _ = checkFixture(t)
	got := testPlistLimit.runBackupCheck(context.Background(), src, "manifest", nil, checkRows(backupManifestRow{FileID: strings.Repeat("a", 40), Flags: 8}))
	if got.State != "unavailable" || got.UnsupportedRecords != 1 || got.ManifestComplete {
		t.Fatalf("unknown flags=%+v", got)
	}
	got = testPlistLimit.runBackupCheck(context.Background(), src, "manifest", nil, checkRows(backupManifestRow{FileID: "../escape", Flags: 1}))
	if got.State != "issues" || got.InvalidRecords != 1 {
		t.Fatalf("invalid fileID=%+v", got)
	}
}
func TestBackupCheckCancellationAndSourceSafety(t *testing.T) {
	_, src, dir := checkFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := testPlistLimit.runBackupCheck(ctx, src, "manifest", nil, nil); got.State != "unavailable" || got.Reason != "cancelled" || got.ManifestComplete {
		t.Fatalf("cancel=%+v", got)
	}
	if err := os.Remove(filepath.Join(dir, "Info.plist")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "outside"), filepath.Join(dir, "Info.plist")); err != nil {
		t.Fatal(err)
	}
	if got := testPlistLimit.runBackupCheck(context.Background(), src, "quick", nil, nil); got.State == "passed" {
		t.Fatalf("unsafe=%+v", got)
	}
}

func TestBackupCheckBinaryMetadataAndBoundedRead(t *testing.T) {
	_, src, dir := checkFixture(t)
	xml, err := os.ReadFile(filepath.Join(dir, "Status.plist"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "Status.plist"), []byte("bplist00fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	converted := 0
	converter := func(ctx context.Context, data []byte) ([]byte, error) { converted++; return xml, nil }
	if got := testPlistLimit.runBackupCheck(context.Background(), src, "quick", converter, nil); got.State != "passed" || converted != 1 {
		t.Fatalf("binary=%+v conversions=%d", got, converted)
	}
	converter = func(ctx context.Context, data []byte) ([]byte, error) {
		return make([]byte, int(testPlistLimit)+1), nil
	}
	if got := testPlistLimit.runBackupCheck(context.Background(), src, "quick", converter, nil); got.State != "unavailable" || got.Reason != "resource_limit" {
		t.Fatalf("oversize=%+v", got)
	}
}

func TestBackupCheckPartialScanAndChangedSource(t *testing.T) {
	_, src, dir := checkFixture(t)
	streamer := func(ctx context.Context, _ string, emit func(backupManifestRow) error) error {
		if err := emit(backupManifestRow{FileID: strings.Repeat("a", 40), Flags: 2}); err != nil {
			return err
		}
		return context.DeadlineExceeded
	}
	got := testPlistLimit.runBackupCheck(context.Background(), src, "manifest", nil, streamer)
	if got.State != "unavailable" || got.Reason != "timeout" || got.RecordsChecked != 1 || got.ManifestComplete {
		t.Fatalf("partial=%+v", got)
	}
	streamer = func(ctx context.Context, _ string, emit func(backupManifestRow) error) error {
		return os.WriteFile(filepath.Join(dir, "Status.plist"), []byte(`<plist><dict><key>SnapshotState</key><string>unfinished</string></dict></plist>`), 0600)
	}
	got = testPlistLimit.runBackupCheck(context.Background(), src, "manifest", nil, streamer)
	if got.State != "unavailable" || got.Reason != "source_changed" || got.Freshness != "stale" {
		t.Fatalf("changed=%+v", got)
	}
}

func TestBackupCheckManualBlocksWritesAndCanCancel(t *testing.T) {
	app, _, _ := checkFixture(t)
	t.Cleanup(app.closeBackupIndex)
	app.backupJobRecords = openJobTestStore(t, t.TempDir(), defaultBackupJobLimits())
	started := make(chan struct{})
	app.manifestRows = func(ctx context.Context, _ string, _ func(backupManifestRow) error) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	id, err := app.startBackupCheck("OFFLINE", "manifest")
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if _, _, err := app.acquireLocalBackupOp("OFFLINE", true); err == nil {
		t.Fatal("write admitted during check")
	}
	app.mu.RLock()
	run := app.backupChecks["OFFLINE"]
	app.mu.RUnlock()
	if run.id != id {
		t.Fatal("identity changed")
	}
	run.cancel()
	<-run.done
	app.mu.RLock()
	busy := app.backupInProgress["OFFLINE"]
	result := app.backupCheckResults["OFFLINE"]
	app.mu.RUnlock()
	if busy || result.State != "unavailable" || result.Reason != "cancelled" {
		t.Fatalf("busy=%t result=%+v", busy, result)
	}
	syncJobs(t, app.backupJobRecords)
	records := app.backupJobRecords.list("OFFLINE")
	if len(records) != 1 || records[0].Operation != "check" || records[0].Check == nil {
		t.Fatalf("record=%+v", records)
	}
}

func TestBackupCheckShutdownCancelsManualScan(t *testing.T) {
	app, _, _ := checkFixture(t)
	started := make(chan struct{})
	app.manifestRows = func(ctx context.Context, _ string, _ func(backupManifestRow) error) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	if _, err := app.startBackupCheck("OFFLINE", "manifest"); err != nil {
		t.Fatal(err)
	}
	<-started
	app.closeBackupIndex()
	app.mu.RLock()
	defer app.mu.RUnlock()
	if app.backupInProgress["OFFLINE"] {
		t.Fatal("shutdown left check busy")
	}
}

func TestBackupCheckMissingToolsAreUnavailable(t *testing.T) {
	_, src, dir := checkFixture(t)
	missing := &os.PathError{Op: "exec", Path: "missing-tool", Err: os.ErrNotExist}
	got := testPlistLimit.runBackupCheck(context.Background(), src, "manifest", nil, func(context.Context, string, func(backupManifestRow) error) error { return missing })
	if got.State != "unavailable" || got.Reason != "read_failed" {
		t.Fatalf("sqlite missing=%+v", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "Status.plist"), []byte("bplist00fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	got = testPlistLimit.runBackupCheck(context.Background(), src, "quick", func(context.Context, []byte) ([]byte, error) { return nil, missing }, nil)
	if got.State != "unavailable" || got.Reason != "read_failed" {
		t.Fatalf("plistutil missing=%+v", got)
	}
}

func TestBackupCheckKeepsFrozenBackupSource(t *testing.T) {
	app, src, _ := checkFixture(t)
	original := cloneBackupConfig(app.configs["OFFLINE"])
	app.configs["OFFLINE"].BackupDirectory = t.TempDir()
	result := app.quickCheckBackup(&backupJob{id: "bkp-000000000001", udid: "OFFLINE", config: original})
	if result.State != "passed" || result.SourceKey != src.Key || result.Freshness != "stale" {
		t.Fatalf("frozen source=%+v", result)
	}
}

func TestBackupCheckSourceSwitchDuringManualScan(t *testing.T) {
	app, src, _ := checkFixture(t)
	t.Cleanup(app.closeBackupIndex)
	app.backupJobRecords = openJobTestStore(t, t.TempDir(), defaultBackupJobLimits())
	started, release := make(chan struct{}), make(chan struct{})
	app.manifestRows = func(context.Context, string, func(backupManifestRow) error) error {
		close(started)
		<-release
		return nil
	}
	id, err := app.startBackupCheck("OFFLINE", "manifest")
	if err != nil {
		t.Fatal(err)
	}
	<-started
	app.mu.Lock()
	run := app.backupChecks["OFFLINE"]
	app.configs["OFFLINE"].BackupDirectory = t.TempDir()
	app.mu.Unlock()
	app.invalidateBackupIndexDevice("OFFLINE")
	close(release)
	<-run.done
	records := app.backupJobRecords.list("OFFLINE")
	if len(records) != 1 || records[0].ID != id || records[0].Check.SourceKey != src.Key || records[0].Check.Freshness != "stale" {
		t.Fatalf("records=%+v", records)
	}
}

func TestBackupCheckSubprocessCancellationPreservesReason(t *testing.T) {
	_, src, dir := checkFixture(t)
	tool := filepath.Join(t.TempDir(), "wait-sqlite")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\ntrap 'exit 1' INT\nwhile :; do sleep 0.02; done\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	result := testPlistLimit.runBackupCheck(ctx, src, "manifest", nil, func(ctx context.Context, _ string, emit func(backupManifestRow) error) error {
		return streamBackupManifestRowsCommand(ctx, tool, filepath.Join(dir, "Manifest.db"), emit)
	})
	if result.State != "unavailable" || result.Reason != "timeout" {
		t.Fatalf("subprocess=%+v", result)
	}
}

func TestBackupCheckHTTPProtectionAndIdentity(t *testing.T) {
	app, _, _ := checkFixture(t)
	t.Cleanup(app.closeBackupIndex)
	app.authManager = testAuthManager("check-test")
	handler := app.setupRoutes()
	for _, authorized := range []bool{false, true} {
		req := httptest.NewRequest("POST", "/api/backup-check/OFFLINE", strings.NewReader(`{"action":"start"}`))
		if authorized {
			req.SetBasicAuth("iPhoneBackup", "check-test")
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		want := 401
		if authorized {
			want = 403
		}
		if rr.Code != want {
			t.Fatalf("auth status=%d", rr.Code)
		}
	}
	rr := backupControlRequest(t, app, "/api/backup-check/OFFLINE", `{"action":"cancel","id":"bkp-000000000001"}`)
	if rr.Code != 409 {
		t.Fatalf("stale cancel=%d", rr.Code)
	}
}

func TestBackupCheckCorruptSQLiteIsAnIssue(t *testing.T) {
	_, src, dir := checkFixture(t)
	tool := filepath.Join(t.TempDir(), "bad-sqlite")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\nprintf 'Error: database disk image is malformed\\n' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	result := testPlistLimit.runBackupCheck(context.Background(), src, "manifest", nil, func(ctx context.Context, _ string, emit func(backupManifestRow) error) error {
		return streamBackupManifestRowsCommand(ctx, tool, filepath.Join(dir, "Manifest.db"), emit)
	})
	if result.State != "issues" || result.Reason != "metadata_invalid" || result.ManifestComplete {
		t.Fatalf("corrupt=%+v", result)
	}
}

func backupCheckLogText(t *testing.T, root, id string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "logs", "*events*"))
	if err != nil || len(files) == 0 {
		t.Fatalf("missing check logs in %s: %v", root, err)
	}
	var lines []string
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, "[session="+id+"]") {
				lines = append(lines, line)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func TestBackupCheckLogDirectoryUsesActualHistoryRoot(t *testing.T) {
	root, previous := t.TempDir(), t.TempDir()
	loc := filepath.Join(root, ".iosbackup-history", "v1", "OFFLINE")
	oldLoc := filepath.Join(previous, ".iosbackup-history", "v1", "OFFLINE")
	app := newApplication()
	app.backupStorage = &backupStorage{locations: historyLocations{Stores: []historyLocation{
		{UDID: "OFFLINE", Path: loc}, {UDID: "OFFLINE", Path: oldLoc},
	}}}
	for _, tc := range []struct{ name, udid, path, want string }{
		{"ordinary", "OFFLINE", filepath.Join(root, "OFFLINE"), root},
		{"history root", "OFFLINE", loc, root},
		{"work", "OFFLINE", filepath.Join(loc, "work", "work-id", "OFFLINE"), root},
		{"objects", "OFFLINE", filepath.Join(loc, "objects", "point-id", "OFFLINE"), root},
		{"previous location", "OFFLINE", filepath.Join(oldLoc, "objects", "point-id", "OFFLINE"), previous},
		{"prefix sibling", "OFFLINE", loc + "-other", filepath.Dir(loc)},
		{"outside", "OFFLINE", filepath.Join(loc, "..", "OTHER"), filepath.Dir(loc)},
		{"other device", "OTHER", filepath.Join(loc, "objects", "point-id", "OFFLINE"), filepath.Join(loc, "objects", "point-id")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := app.backupCheckLogDirectory(tc.udid, tc.path); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestBackupCheckObserverReportsActualCoverage(t *testing.T) {
	_, src, dir := checkFixture(t)
	id := strings.Repeat("a", 40)
	if err := os.WriteFile(filepath.Join(dir, id), []byte("not a content hash"), 0600); err != nil {
		t.Fatal(err)
	}
	var observations []backupCheckObservation
	got := testPlistLimit.runBackupCheck(context.Background(), src, "manifest", nil, checkRows(
		backupManifestRow{FileID: id, Flags: 1},
		backupManifestRow{FileID: strings.Repeat("b", 40), Flags: 1},
		backupManifestRow{FileID: "bad\n\"id", Flags: 1},
		backupManifestRow{FileID: strings.Repeat("c", 40), Flags: 8},
		backupManifestRow{FileID: strings.Repeat("d", 40), Flags: 2},
	), nil, func(observation backupCheckObservation) { observations = append(observations, observation) })
	if observations[0].Stage != "started" || observations[0].Result.State != "running" || observations[0].Result.MetadataComplete {
		t.Fatal("invalid start observation", observations[0])
	}
	last := observations[len(observations)-1]
	if last.Stage != "completed" || last.Result != got || got.CompletedAt.IsZero() || !got.MetadataComplete || got.ManifestComplete || got.RecordsChecked != 5 || got.ObjectsChecked != 1 || got.MissingObjects != 1 || got.InvalidRecords != 1 || got.UnsupportedRecords != 1 {
		t.Fatalf("inaccurate result: %+v", got)
	}
	outcomes := []string{"object_opened", "missing_object", "invalid_record", "unsupported_record", "metadata_only"}
	records, metadata, completed := 0, 0, 0
	for _, observation := range observations {
		switch observation.Stage {
		case "metadata":
			metadata++
		case "completed":
			completed++
		case "record":
			if observation.Record == nil || observation.Outcome != outcomes[records] || observation.Result.RecordsChecked != int64(records+1) {
				t.Fatalf("invalid record observation: %+v", observation)
			}
			if records == 1 && !errors.Is(observation.Error, os.ErrNotExist) {
				t.Fatal("missing object error was discarded")
			}
			records++
		}
	}
	if records != 5 || metadata != 8 || completed != 1 {
		t.Fatalf("records=%d metadata=%d completed=%d", records, metadata, completed)
	}
}

func TestBackupCheckObserverCancellationAndPartialError(t *testing.T) {
	for _, preCancelled := range []bool{true, false} {
		t.Run(fmt.Sprint(preCancelled), func(t *testing.T) {
			_, src, _ := checkFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if preCancelled {
				cancel()
			}
			var completed backupCheckObservation
			count := 0
			result := testPlistLimit.runBackupCheck(ctx, src, "manifest", nil, func(ctx context.Context, _ string, emit func(backupManifestRow) error) error {
				if err := emit(backupManifestRow{FileID: strings.Repeat("a", 40), Flags: 2}); err != nil {
					return err
				}
				cancel()
				return ctx.Err()
			}, func(observation backupCheckObservation) {
				if observation.Stage == "completed" {
					completed = observation
					count++
				}
			})
			wantRecords := int64(1)
			if preCancelled {
				wantRecords = 0
			}
			if count != 1 || completed.Result != result || !errors.Is(completed.Error, context.Canceled) || result.Reason != "cancelled" || result.ManifestComplete || result.RecordsChecked != wantRecords {
				t.Fatalf("inaccurate cancelled observation: %+v", completed)
			}
		})
	}
}

func TestBackupCheckDeviceLogEscapesRecordsAndOmitsBlobs(t *testing.T) {
	app, _, dir := checkFixture(t)
	root := filepath.Dir(dir)
	id := "bkp-000000000901"
	closeLog, err := app.startDeviceLog("OFFLINE", id, root)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLog()
	level := currentLogLevel
	currentLogLevel = logLevelInfo
	defer func() { currentLogLevel = level }()
	row := backupManifestRow{FileID: "bad\n\"id", Domain: "Home\r\nDomain", RelativePath: "Documents/\"name\"\tline\n", Flags: 1}
	app.manifestRows = checkRows(row)
	result := app.checkBackupSourceAt(context.Background(), "OFFLINE", root, "manifest", id)
	// 即使有调用方传入 Fields，也不允许观察日志序列化 blob。
	app.logBackupCheckObservation("OFFLINE", id, backupCheckObservation{Stage: "record", Record: &backupIndexRecord{Fields: []string{"SECRET-BLOB"}}, Result: result})
	closeLog()
	text := backupCheckLogText(t, root, id)
	for _, want := range []string{fmt.Sprintf("FileID=%q Domain=%q RelativePath=%q Flags=1", row.FileID, row.Domain, row.RelativePath), " DEBUG ", "event=backup.check.metadata", "outcome=\"invalid_record\"", "records_checked=1 objects_checked=0 missing_objects=0 invalid_records=1", "metadata_complete=true manifest_complete=true", "content_hash_checked=false"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}
	if strings.Contains(text, "SECRET-BLOB") || strings.Contains(text, row.RelativePath) || strings.Count(text, "event=backup.check.completed ") != 1 || strings.Count(text, "event=backup.check.started ") != 1 {
		t.Fatal("unsafe or duplicate observation log", text)
	}
}

func TestBackupCheckQueuedCancellationLogsOnceAndCloses(t *testing.T) {
	app, _, dir := checkFixture(t)
	t.Cleanup(app.closeBackupIndex)
	manager := app.backupIndexManager()
	manager.slot <- struct{}{}
	defer func() { <-manager.slot }()
	id, err := app.startBackupCheck("OFFLINE", "manifest")
	if err != nil {
		t.Fatal(err)
	}
	app.mu.RLock()
	run := app.backupChecks["OFFLINE"]
	app.mu.RUnlock()
	run.cancel()
	select {
	case <-run.done:
	case <-time.After(5 * time.Second):
		t.Fatal("queued cancellation did not finish")
	}
	text := backupCheckLogText(t, filepath.Dir(dir), id)
	if app.activeDeviceLog("OFFLINE") != nil || app.backupInProgress["OFFLINE"] || strings.Count(text, "event=backup.check.completed ") != 1 || !strings.Contains(text, "reason=\"cancelled\"") || !strings.Contains(text, "metadata_complete=false manifest_complete=false records_checked=0") {
		t.Fatal("cancellation log/lifetime mismatch", text)
	}
}

func TestBackupCheckSourceFailuresLogSingleResult(t *testing.T) {
	for _, mode := range []string{"cancelled", "metadata_missing", "read_failed"} {
		t.Run(mode, func(t *testing.T) {
			app, _, dir := checkFixture(t)
			root := filepath.Dir(dir)
			id := "bkp-000000000904"
			closeLog, err := app.startDeviceLog("OFFLINE", id, root)
			if err != nil {
				t.Fatal(err)
			}
			defer closeLog()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch mode {
			case "cancelled":
				cancel()
			case "metadata_missing":
				if err := os.Remove(filepath.Join(dir, "Info.plist")); err != nil {
					t.Fatal(err)
				}
			case "read_failed":
				app.manifestRows = func(context.Context, string, func(backupManifestRow) error) error {
					return errors.New("reader failure\nsecond line")
				}
			}
			result := app.checkBackupSourceAt(ctx, "OFFLINE", root, "manifest", id)
			closeLog()
			text := backupCheckLogText(t, root, id)
			if result.Reason != mode || strings.Count(text, "event=backup.check.started ") != 1 || strings.Count(text, "event=backup.check.completed ") != 1 || !strings.Contains(text, fmt.Sprintf("reason=%q", mode)) || !strings.Contains(text, "event=backup.check.error") {
				t.Fatalf("failure evidence mismatch: %+v\n%s", result, text)
			}
			if strings.Contains(text, "reader failure\nsecond line") {
				t.Fatal("unescaped error injected a log line")
			}
		})
	}
}

func TestQuickCheckUsesBoundLogAndPreservesCoverage(t *testing.T) {
	app, _, dir := checkFixture(t)
	id := "bkp-000000000902"
	root := filepath.Dir(dir)
	closeLog, err := app.startDeviceLog("OFFLINE", id, root)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLog()
	sink := app.activeDeviceLog("OFFLINE")
	app.manifestRows = func(context.Context, string, func(backupManifestRow) error) error {
		t.Error("quick check scanned manifest rows")
		return nil
	}
	result := app.quickCheckBackup(&backupJob{id: id, udid: "OFFLINE", backupRoot: root})
	if result.State != "passed" || !result.MetadataComplete || result.ManifestComplete || result.RecordsChecked != 0 || app.activeDeviceLog("OFFLINE") != sink {
		t.Fatalf("quick check changed log binding or coverage: %+v", result)
	}
	closeLog()
	text := backupCheckLogText(t, root, id)
	if strings.Count(text, "event=backup.check.completed ") != 1 || !strings.Contains(text, "kind=quick") || !strings.Contains(text, "metadata_complete=true manifest_complete=false records_checked=0") || !strings.Contains(text, "content_hash_checked=false") {
		t.Fatal("quick summary mismatch", text)
	}
}

func TestBackupCheckUnregisteredOfflineLocalArchive(t *testing.T) {
	for _, tc := range []struct{ name, state, reason string }{
		{"complete", "passed", ""},
		{"missing_metadata", "issues", "metadata_missing"},
		{"missing_backup", "issues", "metadata_missing"},
		{"invalid_metadata", "issues", "metadata_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _, dir := checkFixture(t)
			t.Cleanup(app.closeBackupIndex)
			if app.configs["OFFLINE"].RegistrationState != "" || app.devices["OFFLINE"] != nil {
				t.Fatal("regression requires an unregistered, config-only offline archive")
			}
			assertLocalOnly := guardLocalArchiveOnly(t, app, "OFFLINE")
			defer assertLocalOnly()
			app.backupJobRecords = openJobTestStore(t, t.TempDir(), defaultBackupJobLimits())
			app.manifestRows = checkRows()
			switch tc.name {
			case "missing_metadata":
				if err := os.Remove(filepath.Join(dir, "Info.plist")); err != nil {
					t.Fatal(err)
				}
			case "missing_backup":
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
			case "invalid_metadata":
				if err := os.WriteFile(filepath.Join(dir, "Manifest.plist"), []byte(`<plist><dict><key>IsEncrypted</key><string>invalid</string></dict></plist>`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// Hold the scan slot so the accepted task and local lease are observable.
			manager := app.backupIndexManager()
			manager.slot <- struct{}{}
			id, err := app.startBackupCheck("OFFLINE", "manifest")
			if err != nil {
				<-manager.slot
				t.Fatalf("local check was rejected before reading its metadata: %v", err)
			}
			app.mu.RLock()
			run, busy := app.backupChecks["OFFLINE"], app.backupInProgress["OFFLINE"]
			app.mu.RUnlock()
			accepted, _, ok := app.backupJobRecords.events(id, 0, 10)
			assertLocalOnly()
			<-manager.slot
			if run == nil {
				t.Fatal("accepted check has no run")
			}
			select {
			case <-run.done:
			case <-time.After(5 * time.Second):
				t.Fatal("local check did not finish")
			}
			if id == "" || !busy || !ok || accepted.Operation != "check" || accepted.Transport != "" {
				t.Fatalf("check did not retain a transport-free local lease: %+v busy=%v", accepted, busy)
			}
			completed, _, ok := app.backupJobRecords.events(id, 0, 10)
			if !ok || completed.Transport != "" || completed.Check == nil || completed.Check.State != tc.state || completed.Check.Reason != tc.reason {
				t.Fatalf("local metadata result was lost: %+v", completed)
			}
			app.mu.RLock()
			busy, run = app.backupInProgress["OFFLINE"], app.backupChecks["OFFLINE"]
			app.mu.RUnlock()
			if busy || run != nil {
				t.Fatal("completed check retained local admission")
			}
		})
	}
}
