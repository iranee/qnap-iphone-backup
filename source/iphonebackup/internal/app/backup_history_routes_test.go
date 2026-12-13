package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"iphonebackup/internal/backupstore"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func historyHTTPFixture(t *testing.T) (*application, http.Handler, backupstore.Point) {
	t.Helper()
	a := historyTestApp(t)
	historyCommand(t, a, "finished", "export me", 0, nil)
	if e := a.PerformBackup("CONTROL"); e != nil {
		t.Fatal(e)
	}
	if e := a.initializeSecurity(); e != nil {
		t.Fatal(e)
	}
	var p backupstore.Point
	for _, v := range historyPoints(t, a) {
		p = v
	}
	t.Cleanup(a.closeHistoryHTTP)
	return a, a.setupRoutes(), p
}
func historyRequest(t *testing.T, a *application, h http.Handler, method, url string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var data []byte
	if body != nil {
		var e error
		data, e = json.Marshal(body)
		if e != nil {
			t.Fatal(e)
		}
	}
	r := httptest.NewRequest(method, url, bytes.NewReader(data))
	r.Header.Set(csrfHeader, a.csrfManager.Token())
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

type historyFilesReply struct {
	PointID    string             `json:"point_id"`
	StoreID    string             `json:"store_id"`
	UDID       string             `json:"udid"`
	Revision   string             `json:"revision"`
	Total      int                `json:"total"`
	Offset     int                `json:"offset"`
	NextOffset int                `json:"next_offset"`
	Entries    []historyFileEntry `json:"entries"`
	Categories []struct {
		ID    string `json:"id"`
		Count int    `json:"count"`
	} `json:"categories"`
}

func TestHistoryFilesSelectedPointPaginationAndLease(t *testing.T) {
	a, h, p := historyHTTPFixture(t)
	historyCommand(t, a, "finished", "newer backup", 0, nil)
	if err := a.PerformBackup(p.UDID); err != nil {
		t.Fatal(err)
	}
	a.closeBackupIndex()
	s, _ := a.backupStorage.store(p.StoreID)
	lease, err := s.Acquire(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	directory := lease.Directory
	lease.Close()
	before, err := os.ReadFile(filepath.Join(directory, "Manifest.db"))
	if err != nil {
		t.Fatal(err)
	}
	a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
		if source != filepath.Join(directory, "Manifest.db") {
			t.Fatal("historical source switched", source)
		}
		c, _ := s.Snapshot()
		if err := s.Delete(ctx, p.ID, c.Revision); err != backupstore.ErrBusy {
			t.Fatal("source was not protected from deletion", err)
		}
		for i := 0; i < 125; i++ {
			if err := emit(backupManifestRow{FileID: fmt.Sprintf("%040x", i), Domain: "CameraRollDomain", RelativePath: fmt.Sprintf("Media/DCIM/%03d.HEIC", i), Flags: 1}); err != nil {
				return err
			}
		}
		return emit(backupManifestRow{FileID: strings.Repeat("a", 40), RelativePath: "directory", Flags: 2})
	}
	base := "/api/backup-point/" + p.ID + "/files?udid=" + p.UDID
	read := func(query string) historyFilesReply {
		w := historyRequest(t, a, h, "GET", base+query, nil)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		for _, private := range []string{a.paths.BackupsRoot, "/objects/", "ownership.key"} {
			if strings.Contains(w.Body.String(), private) {
				t.Fatal("private storage exposed")
			}
		}
		var result historyFilesReply
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := read("")
	if first.PointID != p.ID || first.StoreID != p.StoreID || first.UDID != p.UDID || len(first.Revision) != 64 || first.Total != 125 || len(first.Entries) != 100 || first.NextOffset != 100 {
		t.Fatalf("wrong historical page: %+v", first)
	}
	last := read("&offset=100&revision=" + first.Revision)
	if last.Total != 125 || len(last.Entries) != 25 || last.NextOffset != 0 || last.Entries[0].RelativePath != "Media/DCIM/100.HEIC" {
		t.Fatalf("wrong last page: %+v", last)
	}
	search := read("&category=photos&q=123")
	if search.Total != 1 || search.Entries[0].Category != "photos" {
		t.Fatal("search/classification failed", search)
	}
	if empty := read("&category=videos"); empty.Total != 0 || len(empty.Entries) != 0 {
		t.Fatal("empty category", empty)
	}
	for _, count := range first.Categories {
		if (count.ID == "all" || count.ID == "photos") && count.Count != 125 {
			t.Fatal("incorrect category count", count)
		}
	}
	if used, err := s.InUse(p.ID); err != nil || used {
		t.Fatal("read lease not released", used, err)
	}
	after, _ := os.ReadFile(filepath.Join(directory, "Manifest.db"))
	if !bytes.Equal(before, after) {
		t.Fatal("browsing modified source manifest")
	}
}

func TestHistoryFilesRejectInvalidRequestsAndSourceChanges(t *testing.T) {
	a, h, p := historyHTTPFixture(t)
	a.closeBackupIndex()
	a.manifestRows = checkRows()
	base := "/api/backup-point/" + p.ID + "/files"
	for _, tc := range []struct {
		method, query string
		status        int
	}{
		{"POST", "?udid=CONTROL", 405}, {"GET", "", 400}, {"GET", "?udid=OTHER", 404},
		{"GET", "?udid=CONTROL&category=not-a-category", 400}, {"GET", "?udid=CONTROL&offset=-1", 400},
		{"GET", "?udid=CONTROL&offset=1", 400}, {"GET", "?udid=CONTROL&path=/etc/passwd", 400},
		{"GET", "?udid=CONTROL&revision=bad", 400}, {"GET", "?udid=CONTROL&udid=CONTROL", 400},
		{"GET", "?udid=CONTROL&q=" + strings.Repeat("x", 1025), 400}, {"GET", "?udid=CONTROL&q=%ZZ", 400},
		{"GET", "?udid=CONTROL&revision=" + strings.Repeat("a", 64), 409},
	} {
		w := historyRequest(t, a, h, tc.method, base+tc.query, nil)
		if w.Code != tc.status {
			t.Errorf("%s %s = %d, want %d: %s", tc.method, tc.query, w.Code, tc.status, w.Body)
		}
	}
	s, _ := a.backupStorage.store(p.StoreID)
	lease, err := s.Acquire(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	dir := lease.Directory
	lease.Close()
	a.manifestRows = func(_ context.Context, _ string, _ func(backupManifestRow) error) error {
		return os.WriteFile(filepath.Join(dir, "Manifest.db"), []byte("SQLite format 3\x00changed externally"), 0600)
	}
	w := historyRequest(t, a, h, "GET", base+"?udid=CONTROL", nil)
	if w.Code != 409 {
		t.Fatal("changed source published", w.Code, w.Body)
	}
	a.manifestRows = checkRows()
	if err := os.WriteFile(filepath.Join(dir, "Manifest.plist"), []byte(`<plist><dict><key>IsEncrypted</key><true/></dict></plist>`), 0600); err != nil {
		t.Fatal(err)
	}
	w = historyRequest(t, a, h, "GET", base+"?udid=CONTROL", nil)
	if w.Code != 409 {
		t.Fatal("encrypted metadata accepted", w.Code)
	}
}

func TestHistoryFileDownloadOnlySelectedManifestMembers(t *testing.T) {
	a, h, p := historyHTTPFixture(t)
	a.closeBackupIndex()
	s, _ := a.backupStorage.store(p.StoreID)
	lease, err := s.Acquire(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	directory := lease.Directory
	lease.Close()
	id := strings.Repeat("a", 40)
	if err := os.MkdirAll(filepath.Join(directory, "aa"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "aa", id), []byte("synthetic photo"), 0600); err != nil {
		t.Fatal(err)
	}
	a.manifestRows = checkRows(backupManifestRow{FileID: id, Domain: "CameraRollDomain", RelativePath: "Media/DCIM/photo.jpg", Flags: 1})
	base := "/api/backup-point/" + p.ID
	w := historyRequest(t, a, h, "GET", base+"/files?udid=CONTROL", nil)
	var page historyFilesReply
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != 200 {
		t.Fatal(w.Code, w.Body, err)
	}
	url := base + "/file?udid=CONTROL&file_id=" + id + "&revision=" + page.Revision
	w = historyRequest(t, a, h, "GET", url, nil)
	if w.Code != 200 || w.Body.String() != "synthetic photo" || w.Header().Get("Content-Type") != "application/octet-stream" || !strings.Contains(w.Header().Get("Content-Disposition"), "photo.jpg") {
		t.Fatal("download failed", w.Code, w.Header(), w.Body)
	}
	for _, tc := range []struct {
		query string
		code  int
	}{
		{"?udid=CONTROL&file_id=" + id, 400},
		{"?udid=CONTROL&file_id=../ownership.key&revision=" + page.Revision, 400},
		{"?udid=OTHER&file_id=" + id + "&revision=" + page.Revision, 404},
		{"?udid=CONTROL&file_id=" + strings.Repeat("b", 40) + "&revision=" + page.Revision, 404},
	} {
		w = historyRequest(t, a, h, "GET", base+"/file"+tc.query, nil)
		if w.Code != tc.code {
			t.Fatal(tc.query, w.Code, w.Body)
		}
	}
	if err := os.Remove(filepath.Join(directory, "aa", id)); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("must not escape"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(directory, "aa", id)); err != nil {
		t.Fatal(err)
	}
	w = historyRequest(t, a, h, "GET", url, nil)
	if w.Code == 200 || strings.Contains(w.Body.String(), "must not escape") {
		t.Fatal("symlink escaped backup root")
	}
	if used, err := s.InUse(p.ID); used || err != nil {
		t.Fatal("download leaked lease", used, err)
	}
}

func TestHistoryFilesCancellationAndBusy(t *testing.T) {
	a, h, p := historyHTTPFixture(t)
	a.closeBackupIndex()
	base := "/api/backup-point/" + p.ID + "/files?udid=CONTROL"
	service := a.historyService()
	service.fileSlot <- struct{}{}
	if w := historyRequest(t, a, h, "GET", base, nil); w.Code != 409 {
		t.Fatal("unbounded concurrent scan", w.Code)
	}
	<-service.fileSlot
	a.manifestRows = func(ctx context.Context, _ string, _ func(backupManifestRow) error) error {
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequest("GET", base, nil).WithContext(ctx)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code == 200 {
		t.Fatal("cancelled scan accepted")
	}
	s, _ := a.backupStorage.store(p.StoreID)
	if used, err := s.InUse(p.ID); used || err != nil {
		t.Fatal("cancelled read leaked lease", used, err)
	}
	a.authManager.enabled = true
	if w := historyRequest(t, a, h, "GET", base, nil); w.Code != 401 {
		t.Fatal("history file endpoint skipped auth", w.Code)
	}
}

func TestHistoryFilesShutdownReleasesSource(t *testing.T) {
	a, h, p := historyHTTPFixture(t)
	a.closeBackupIndex()
	started, finished := make(chan struct{}), make(chan struct{})
	a.manifestRows = func(ctx context.Context, _ string, _ func(backupManifestRow) error) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	go func() {
		defer close(finished)
		historyRequest(t, a, h, "GET", "/api/backup-point/"+p.ID+"/files?udid=CONTROL", nil)
	}()
	<-started
	a.closeHistoryHTTP()
	<-finished
	s, _ := a.backupStorage.store(p.StoreID)
	if used, err := s.InUse(p.ID); used || err != nil {
		t.Fatal("shutdown left a source lease", used, err)
	}
	if w := historyRequest(t, a, h, "GET", "/api/backup-point/"+p.ID+"/files?udid=CONTROL", nil); w.Code == 200 {
		t.Fatal("closed history service admitted a scan")
	}
}

type historyBlockedWriter struct {
	*httptest.ResponseRecorder
	started, expired chan struct{}
	start, expire    sync.Once
}

func (w *historyBlockedWriter) SetWriteDeadline(deadline time.Time) error {
	if !deadline.IsZero() && !deadline.After(time.Now()) {
		w.expire.Do(func() { close(w.expired) })
	}
	return nil
}

func (w *historyBlockedWriter) Write([]byte) (int, error) {
	w.start.Do(func() { close(w.started) })
	<-w.expired
	return 0, os.ErrDeadlineExceeded
}

func TestHistoryFileShutdownInterruptsBlockedDownload(t *testing.T) {
	a, h, p := historyHTTPFixture(t)
	a.closeBackupIndex()
	store, err := a.backupStorage.store(p.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.Acquire(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 40)
	err = os.WriteFile(filepath.Join(lease.Directory, id), []byte("synthetic file"), 0600)
	lease.Close()
	if err != nil {
		t.Fatal(err)
	}
	a.manifestRows = checkRows(backupManifestRow{FileID: id, Domain: "HomeDomain", RelativePath: "file.txt", Flags: 1})
	page := historyRequest(t, a, h, "GET", "/api/backup-point/"+p.ID+"/files?udid=CONTROL", nil)
	var files historyFilesReply
	if page.Code != 200 || json.Unmarshal(page.Body.Bytes(), &files) != nil {
		t.Fatal(page.Code, page.Body)
	}
	w := &historyBlockedWriter{ResponseRecorder: httptest.NewRecorder(), started: make(chan struct{}), expired: make(chan struct{})}
	defer w.expire.Do(func() { close(w.expired) })
	finished := make(chan any, 1)
	go func() {
		defer func() { finished <- recover() }()
		r := httptest.NewRequest("GET", "/api/backup-point/"+p.ID+"/file?udid=CONTROL&file_id="+id+"&revision="+files.Revision, nil)
		h.ServeHTTP(w, r)
	}()
	select {
	case <-w.started:
	case <-time.After(5 * time.Second):
		t.Fatal("download never reached the slow client")
	}
	shutdown := make(chan struct{})
	go func() { a.closeHistoryHTTP(); close(shutdown) }()
	select {
	case <-shutdown:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown stayed blocked in network write")
	}
	select {
	case panicValue := <-finished:
		if panicValue != http.ErrAbortHandler {
			t.Fatal("cancelled download was not aborted", panicValue)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled download did not finish")
	}
	if used, err := store.InUse(p.ID); used || err != nil {
		t.Fatal("slow download retained a source lease", used, err)
	}
}

func TestHistoryFileCategory(t *testing.T) {
	for _, tc := range []struct{ domain, file, category string }{
		{"CameraRollDomain", "photo.HEIC", "photos"}, {"MediaDomain", "clip.MOV", "videos"},
		{"MediaDomain", "voice.m4a", "audio"}, {"HomeDomain", "document.pdf", "documents"},
		{"HomeDomain", "Library/SMS/sms.db", "databases"}, {"AppDomain-example", "preferences.plist", "app-data"},
		{"HomeDomain", "misc.bin", "other"},
	} {
		if actual := historyFileCategory(tc.domain, tc.file); actual != tc.category {
			t.Errorf("%s: %s, want %s", tc.file, actual, tc.category)
		}
	}
}

func TestBackupHistoryHTTP(t *testing.T) {
	a, h, p := historyHTTPFixture(t)
	base := "/api/backup-point/" + p.ID
	w := historyRequest(t, a, h, "GET", "/api/backup-history/CONTROL", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), p.ID) {
		t.Fatalf("list %d %s", w.Code, w.Body)
	}
	for _, secret := range []string{"credential_ref", a.paths.BackupsRoot, "/objects/"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatal("private storage exposed")
		}
	}
	for _, tc := range []struct {
		method, url string
		body        any
		want        int
	}{
		{"POST", base, nil, 405}, {"GET", "/api/backup-point/not-an-id", nil, 404}, {"GET", base + "?udid=OTHER", nil, 404},
		{"POST", base + "/pin", map[string]any{"pinned": true, "revision": 0}, 409},
		{"DELETE", base, map[string]any{"revision": 2}, 400},
		{"POST", base + "/pin", map[string]any{"pinned": true, "revision": 2, "path": "/etc/passwd"}, 400},
	} {
		w = historyRequest(t, a, h, tc.method, tc.url, tc.body)
		if w.Code != tc.want {
			t.Errorf("%s %s: %d %s", tc.method, tc.url, w.Code, w.Body)
		}
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", base+"/pin", strings.NewReader(`{"pinned":true,"revision":2}`)))
	if w.Code != 403 {
		t.Fatalf("csrf %d", w.Code)
	}
	a.mu.Lock()
	a.devices["CONTROL"].IsOnline = false
	a.mu.Unlock()
	w = historyRequest(t, a, h, "GET", base, nil)
	if w.Code != 200 {
		t.Fatal("offline source not readable", w.Code)
	}
	s, _ := a.backupStorage.store(p.StoreID)
	c, _ := s.Snapshot()
	w = historyRequest(t, a, h, "POST", base+"/pin", map[string]any{"pinned": true, "revision": c.Revision})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	c, _ = s.Snapshot()
	if !c.Points[p.ID].Pinned {
		t.Fatal("pin not persisted")
	}
	lease, e := s.Acquire(p.ID)
	if e != nil {
		t.Fatal(e)
	}
	w = historyRequest(t, a, h, "DELETE", base, map[string]any{"revision": c.Revision, "confirm": p.ID})
	if w.Code != 409 {
		t.Fatal("busy deletion", w.Code)
	}
	lease.Close()
	w = historyRequest(t, a, h, "DELETE", base, map[string]any{"revision": c.Revision, "confirm": p.ID})
	if w.Code != 409 || len(historyPoints(t, a)) != 1 {
		t.Fatal("latest point deleted", w.Code, w.Body)
	}
	old := olderHistoryPoint(t, a, 1, false)
	c, _ = s.Snapshot()
	w = historyRequest(t, a, h, "DELETE", "/api/backup-point/"+old.ID, map[string]any{"revision": c.Revision, "confirm": old.ID})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if len(historyPoints(t, a)) != 1 {
		t.Fatal("not deleted")
	}
}
func TestBackupHistoryHTTPPolicy(t *testing.T) {
	a, h, _ := historyHTTPFixture(t)
	before := len(historyPoints(t, a))
	body := map[string]any{"policy": backupstore.Policy{Enabled: true, Count: 1}}
	var response struct {
		Operation historyPolicyRun `json:"operation"`
	}
	w := historyRequest(t, a, h, "PUT", "/api/backup-history/CONTROL/policy", body)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Operation.State != "succeeded" || response.Operation.CleanupState != "not_needed" {
		t.Fatal("count change not saved directly", w.Code, w.Body)
	}
	if a.configs["CONTROL"].History.Count != 1 || a.configs["CONTROL"].HistoryPolicyPending || a.historyPolicyRunning("CONTROL") || len(historyPoints(t, a)) != before {
		t.Fatal("count change started work or deleted points")
	}
	body = map[string]any{"policy": backupstore.Policy{Enabled: false, Count: 1}}
	w = historyRequest(t, a, h, "PUT", "/api/backup-history/CONTROL/policy", body)
	if w.Code != http.StatusAccepted {
		t.Fatal(w.Code, w.Body)
	}
	service := a.historyService()
	service.mu.Lock()
	done := service.policies["CONTROL"].done
	service.mu.Unlock()
	<-done
	if a.configs["CONTROL"].History.Enabled || a.configs["CONTROL"].HistoryPolicyPending {
		t.Fatal("toggle not applied")
	}
}

func TestBackupHistoryHTTPPolicyToggleWhileBusyStaysPending(t *testing.T) {
	a, h, _ := historyHTTPFixture(t)
	a.mu.Lock()
	a.backupInProgress["CONTROL"] = true
	a.mu.Unlock()
	var response struct {
		Operation historyPolicyRun `json:"operation"`
	}
	w := historyRequest(t, a, h, "PUT", "/api/backup-history/CONTROL/policy", map[string]any{"policy": backupstore.Policy{Enabled: false, Count: 4}})
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Operation.State != "pending" || !response.Operation.SettingsSaved {
		t.Fatal(w.Code, w.Body)
	}
	cfg := a.configs["CONTROL"]
	if cfg.History.Enabled || cfg.History.Count != 4 || !cfg.HistoryPolicyPending || a.historyPolicyRunning("CONTROL") {
		t.Fatal("busy toggle not saved as pending")
	}
	a.mu.Lock()
	delete(a.backupInProgress, "CONTROL")
	a.mu.Unlock()
}

func TestBackupExportHTTP(t *testing.T) {
	a, h, p := historyHTTPFixture(t)
	w := historyRequest(t, a, h, "POST", "/api/backup-point/"+p.ID+"/exports", map[string]any{})
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}
	var export struct {
		ID string `json:"id"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &export); e != nil {
		t.Fatal(e)
	}
	s, _ := a.backupStorage.store(p.StoreID)
	c, _ := s.Snapshot()
	if e := s.Delete(context.Background(), p.ID, c.Revision); e != backupstore.ErrBusy {
		t.Fatal("ready export lost lease", e)
	}
	w = historyRequest(t, a, h, "GET", "/api/backup-export/"+export.ID+"/download", nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if !strings.Contains(w.Header().Get("Content-Disposition"), ".tar") {
		t.Fatal("filename")
	}
	w = historyRequest(t, a, h, "GET", "/api/backup-export/"+export.ID, nil)
	if !strings.Contains(w.Body.String(), `"state":"transferred"`) {
		t.Fatal(w.Body)
	}
	if e := s.Delete(context.Background(), p.ID, c.Revision); e != nil {
		t.Fatal("completed export leaked lease", e)
	}
}
func TestBackupHistoryAuth(t *testing.T) {
	a, h, p := historyHTTPFixture(t)
	a.authManager.enabled = true
	for _, url := range []string{"/api/backup-history/CONTROL", "/api/backup-point/" + p.ID, "/api/backup-export/" + p.ID + "/download"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if w.Code != 401 {
			t.Fatal(url, w.Code)
		}
	}
}
