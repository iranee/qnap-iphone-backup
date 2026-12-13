package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHistoryFilesAlbumAndAppScopes(t *testing.T) {
	a, h, p := historyHTTPFixture(t)
	historyCommand(t, a, "finished", "newer backup", 0, nil)
	if err := a.PerformBackup(p.UDID); err != nil {
		t.Fatal(err)
	}
	a.closeBackupIndex()
	rows := []backupManifestRow{
		{Domain: "AppDomain-com.example.empty", RelativePath: "Library/only.png"},
		{Domain: "AppDomain-com.example.game", RelativePath: "Documents/save.dat"},
		{Domain: "AppDomain-com.example.game", RelativePath: "Library/tex.png"},
		{Domain: "AppDomain-com.example.notes", RelativePath: "Documents/Sub/Deep/c.png"},
		{Domain: "AppDomain-com.example.notes", RelativePath: "Documents/Sub/b.pdf"},
		{Domain: "AppDomain-com.example.notes", RelativePath: "Documents/a.txt"},
		{Domain: "AppDomain-com.example.notes", RelativePath: "Library/Preferences/x.plist"},
		{Domain: "CameraRollDomain", RelativePath: "Media/DCIM/100APPLE/IMG_0001.HEIC"},
		{Domain: "CameraRollDomain", RelativePath: "Media/DCIM/100APPLE/IMG_0002.MOV"},
		{Domain: "CameraRollDomain", RelativePath: "Media/PhotoData/Thumbnails/x.JPG"},
		{Domain: "MediaDomain", RelativePath: "Library/SMS/v.mp4"},
	}
	a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
		for i, row := range rows {
			row.FileID, row.Flags = strings.Repeat("0", 38)+string("0123456789abcdef"[i/16])+string("0123456789abcdef"[i%16]), 1
			if err := emit(row); err != nil {
				return err
			}
		}
		return nil
	}
	type reply struct {
		historyFilesReply
		Scope      *string              `json:"scope"`
		State      string               `json:"state"`
		TotalKnown bool                 `json:"total_known"`
		HasMore    bool                 `json:"has_more"`
		NextCursor string               `json:"next_cursor"`
		App        string               `json:"app"`
		Dir        string               `json:"dir"`
		Apps       []historyAppEntry    `json:"apps"`
		Folders    []historyFolderEntry `json:"folders"`
	}
	base := "/api/backup-point/" + p.ID + "/files?udid=" + p.UDID
	read := func(query string) reply {
		t.Helper()
		var w *httptest.ResponseRecorder
		if strings.Contains(query, "scope=apps") {
			w = pollHistoryApps(t, a, h, base+query)
		} else {
			w = pollHistoryAlbum(t, a, h, base+query)
		}
		if w.Code != 200 {
			t.Fatal(query, w.Code, w.Body)
		}
		var result reply
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	names := func(entries []historyFileEntry) string {
		list := []string{}
		for _, entry := range entries {
			list = append(list, entry.RelativePath)
		}
		return strings.Join(list, ",")
	}
	count := func(r reply, id string) int {
		for _, item := range r.Categories {
			if item.ID == id {
				return item.Count
			}
		}
		return -1
	}
	if legacy := read(""); legacy.Scope != nil || legacy.Total != len(rows) || count(legacy, "photos") != 5 {
		t.Fatalf("legacy listing changed: %+v", legacy)
	}
	album := read("&scope=album&category=photos")
	if album.Scope == nil || *album.Scope != "album" || album.Total != 1 || names(album.Entries) != "Media/DCIM/100APPLE/IMG_0001.HEIC" || album.State != "ready" || !album.TotalKnown || album.HasMore || album.NextCursor != "" || album.Categories == nil || len(album.Categories) != 0 {
		t.Fatalf("album scope: %+v", album)
	}
	if videos := read("&scope=album&category=videos"); videos.Total != 1 || names(videos.Entries) != "Media/DCIM/100APPLE/IMG_0002.MOV" {
		t.Fatalf("album videos: %+v", videos)
	}
	apps := read("&scope=apps")
	if apps.Total != 2 || len(apps.Entries) != 0 || len(apps.Apps) != 2 || apps.Apps[0].ID != "com.example.game" || apps.Apps[0].Count != 1 || apps.Apps[1].ID != "com.example.notes" || apps.Apps[1].Count != 3 || apps.NextOffset != 0 {
		t.Fatalf("app list: %+v", apps)
	}
	if found := read("&scope=apps&q=NOTES"); found.Total != 1 || found.Apps[0].ID != "com.example.notes" {
		t.Fatalf("app search: %+v", found)
	}
	top := read("&scope=apps&app=com.example.notes")
	if top.App != "com.example.notes" || top.Dir != "Documents" || top.Total != 1 || names(top.Entries) != "Documents/a.txt" || len(top.Folders) != 1 || top.Folders[0] != (historyFolderEntry{Name: "Sub", Count: 2}) || count(top, "all") != 3 {
		t.Fatalf("app folder: %+v", top)
	}
	sub := read("&scope=apps&app=com.example.notes&dir=Documents%2FSub")
	if sub.Dir != "Documents/Sub" || names(sub.Entries) != "Documents/Sub/b.pdf" || len(sub.Folders) != 1 || sub.Folders[0] != (historyFolderEntry{Name: "Deep", Count: 1}) {
		t.Fatalf("nested folder: %+v", sub)
	}
	if search := read("&scope=apps&app=com.example.notes&q=C.PNG"); search.Total != 1 || names(search.Entries) != "Documents/Sub/Deep/c.png" || len(search.Folders) != 0 {
		t.Fatalf("folder search: %+v", search)
	}
	for _, query := range []string{"&scope=x", "&app=com.example.notes", "&scope=album&app=com.example.notes", "&scope=apps&dir=Documents", "&scope=apps&category=photos",
		"&scope=apps&app=-bad", "&scope=apps&app=com.example.notes&dir=Library", "&scope=apps&app=com.example.notes&dir=Documents%2F..%2FLibrary", "&scope=apps&app=com.example.notes&dir=Documents%2F"} {
		if w := historyRequest(t, a, h, "GET", base+query, nil); w.Code != 400 {
			t.Fatal(query, w.Code, w.Body)
		}
	}
}

func TestHistoryAppInfoFromBackupInfoPlist(t *testing.T) {
	// 根字典只有一组键值：bundleDisplayName → “微信”（UTF-16）。
	binaryMeta := append([]byte("bplist00\xd1\x01\x02\x5f\x10\x11bundleDisplayName\x62\x5f\xae\x4f\xe1\x08\x0b\x1f"), make([]byte, 32)...)
	trailer := binaryMeta[len(binaryMeta)-32:]
	trailer[6], trailer[7], trailer[15], trailer[31] = 1, 1, 3, 36
	xmlMeta := []byte(`<plist version="1.0"><dict><key>itemName</key><string> Notes+ </string></dict></plist>`)
	png := append([]byte("\x89PNG\r\n\x1a\n"), 1, 2, 3)
	data := func(value []byte) string { return "<data>" + base64.StdEncoding.EncodeToString(value) + "</data>" }
	info := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>Applications</key><dict>` +
		`<key>com.example.chat</key><dict><key>iTunesMetadata</key>` + data(binaryMeta) + `<key>PlaceholderIcon</key>` + data(png) + `</dict>` +
		`<key>com.example.notes</key><dict><key>iTunesMetadata</key>` + data(xmlMeta) + `<key>PlaceholderIcon</key>` + data([]byte("GIF89a")) + `</dict>` +
		`<key>bad id</key><dict/><key>com.example.text</key><string>x</string>` +
		`</dict></dict></plist>`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Info.plist"), []byte(info), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	apps := plistReadLimit(1<<20).historyAppInfo(context.Background(), root)
	if len(apps) != 2 || apps["com.example.chat"].name != "微信" || string(apps["com.example.chat"].icon) != string(png) || apps["com.example.notes"].name != "Notes+" || apps["com.example.notes"].icon != nil {
		t.Fatalf("app info: %+v", apps)
	}
	page, total, err := historyAppPage(map[string]int{"com.example.chat": 2, "com.example.notes": 1, "com.example.zeta": 4, "com.example.alpha": 5}, apps, "", 1)
	if err != nil || total != 4 || len(page) != 3 || page[0].ID != "com.example.zeta" || page[1].Name != "Notes+" || page[2].Name != "微信" || string(page[2].Icon) != string(png) {
		t.Fatalf("app page: %v %d %+v", err, total, page)
	}
	if page, total, _ := historyAppPage(map[string]int{"com.example.chat": 2, "com.example.notes": 1}, apps, "微", 0); total != 1 || page[0].ID != "com.example.chat" {
		t.Fatalf("app name search: %d %+v", total, page)
	}
	if missing := plistReadLimit(1<<20).historyAppInfo(context.Background(), mustOpenRoot(t, t.TempDir())); len(missing) != 0 {
		t.Fatalf("missing Info.plist: %+v", missing)
	}
}

type appsTestReply struct {
	historyFilesReply
	State            string               `json:"state"`
	Scope            string               `json:"scope"`
	Category         string               `json:"category"`
	Q                string               `json:"q"`
	App              string               `json:"app"`
	Dir              string               `json:"dir"`
	Apps             []historyAppEntry    `json:"apps"`
	Folders          []historyFolderEntry `json:"folders"`
	FoldersTruncated bool                 `json:"folders_truncated"`
	Scanned          int64                `json:"scanned"`
}

func checkHistoryAppsLoading(t *testing.T, w *httptest.ResponseRecorder, target string) {
	t.Helper()
	var body map[string]any
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &body) != nil {
		t.Fatal("not loading", w.Code, w.Body)
	}
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	dir := q.Get("dir")
	if q.Get("app") != "" && dir == "" {
		dir = historyAppDocuments
	}
	for k, want := range map[string]string{"state": "loading", "scope": "apps", "category": "all", "udid": q.Get("udid"), "app": q.Get("app"), "dir": dir, "q": q.Get("q"), "revision": q.Get("revision")} {
		if body[k] != want {
			t.Fatal("loading identity", k, body)
		}
	}
	for _, k := range []string{"point_id", "store_id"} {
		if _, ok := body[k].(string); !ok {
			t.Fatal("missing identity", k, body)
		}
	}
	if n, ok := body["scanned"].(float64); !ok || n < 0 {
		t.Fatal("invalid progress", body)
	}
	if n, ok := body["offset"].(float64); !ok || fmt.Sprint(n) != q.Get("offset") && !(n == 0 && q.Get("offset") == "") {
		t.Fatal("invalid offset", body)
	}
	for _, k := range []string{"entries", "apps", "folders", "categories", "total", "next_offset", "next_cursor", "total_known", "has_more"} {
		if _, exists := body[k]; exists {
			t.Fatal("page field leaked into loading", k, body)
		}
	}
}

func pollHistoryApps(t *testing.T, a *application, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		w := historyRequest(t, a, h, "GET", target, nil)
		if w.Body.Len() > historyFilesPageSize {
			t.Fatalf("Apps HTTP status=%d body=%d bytes exceeds 1 MiB", w.Code, w.Body.Len())
		}
		if w.Code != 202 {
			return w
		}
		checkHistoryAppsLoading(t, w, target)
		if time.Now().After(deadline) {
			t.Fatal("Apps polling timed out", target)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func readyHistoryApps(t *testing.T, a *application, h http.Handler, target string) appsTestReply {
	t.Helper()
	w := pollHistoryApps(t, a, h, target)
	var page appsTestReply
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil {
		t.Fatal(w.Code, w.Body)
	}
	if page.State != "ready" || page.Scope != "apps" || page.Category != "all" || len(page.Revision) != 64 || page.Entries == nil || page.Apps == nil || page.Folders == nil || len(page.Categories) != len(historyFileCategories) || len(page.Entries)+len(page.Apps) > 100 || page.Scanned < 0 {
		t.Fatalf("invalid Apps ready protocol: %+v", page)
	}
	var fields map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"next_cursor", "total_known", "has_more"} {
		if _, exists := fields[k]; exists {
			t.Fatal("album-only field in Apps", k)
		}
	}
	return page
}

func historyAppsRows(count int) backupManifestRowStreamer {
	return func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
		for n := 1; n <= count; n++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := emit(backupAppFolderRow(n, fmt.Sprintf("Documents/%06d.txt", n), 1)); err != nil {
				return err
			}
		}
		return nil
	}
}

func TestHistoryAppsDetachedProgressAndReuse(t *testing.T) {
	f := newCurrentMediaFixture(t, nil)
	t.Cleanup(f.a.closeHistoryHTTP)
	defer currentMediaUnchanged(t, f.directory)()
	started, gate := make(chan struct{}), make(chan struct{})
	var calls atomic.Int64
	f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
		calls.Add(1)
		if err := emit(backupAppFolderRow(1, "Documents/000001.txt", 1)); err != nil {
			return err
		}
		close(started)
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
		return historyAppsRows(200)(ctx, source, func(row backupManifestRow) error {
			if row.FileID == albumRow(1).FileID {
				return nil
			}
			return emit(row)
		})
	}
	base := f.listURL + "&scope=apps&app=" + backupAppFolderTestID
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := httptest.NewRecorder()
	before := time.Now()
	f.h.ServeHTTP(w, httptest.NewRequest("GET", base, nil).WithContext(ctx))
	checkHistoryAppsLoading(t, w, base)
	if time.Since(before) > time.Second {
		t.Fatal("HTTP waited for full aggregation")
	}
	waitAlbumSignal(t, started)
	cancel()
	for i := 0; i < 10; i++ {
		w := historyRequest(t, f.a, f.h, "GET", base, nil)
		checkHistoryAppsLoading(t, w, base)
		var progress appsTestReply
		if json.Unmarshal(w.Body.Bytes(), &progress) != nil || progress.Scanned != 1 {
			t.Fatal("progress unavailable before EOF", w.Body)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("polling restarted work", calls.Load())
	}
	close(gate)
	page := readyHistoryApps(t, f.a, f.h, base)
	if page.Total != 200 || len(page.Entries) != 100 || page.NextOffset != 100 || page.Scanned != 200 {
		t.Fatal("inexact aggregate", page)
	}
	for i := 0; i < 3; i++ {
		readyHistoryApps(t, f.a, f.h, base)
	}
	if calls.Load() != 1 {
		t.Fatal("completed page not reused", calls.Load())
	}
	assertCurrentMediaIdle(t, f)
}

func TestHistoryAppsSwitchDirectoryKeepsBothJobs(t *testing.T) {
	f := newCurrentMediaFixture(t, nil)
	t.Cleanup(f.a.closeHistoryHTTP)
	started, gate := make(chan struct{}), make(chan struct{})
	var calls atomic.Int64
	f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
		if calls.Add(1) == 2 {
			close(started)
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
		return checkRows(backupAppFolderRow(1, "Documents/A/a.txt", 1), backupAppFolderRow(2, "Documents/B/b.txt", 1))(ctx, source, emit)
	}
	base := f.listURL + "&scope=apps&app=" + backupAppFolderTestID + "&dir=Documents%2F"
	for _, dir := range []string{"A", "B"} {
		ctx, cancel := context.WithCancel(context.Background())
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, httptest.NewRequest("GET", base+dir, nil).WithContext(ctx))
		cancel()
		checkHistoryAppsLoading(t, w, base+dir)
	}
	waitAlbumSignal(t, started)
	for _, dir := range []string{"A", "B"} {
		checkHistoryAppsLoading(t, historyRequest(t, f.a, f.h, "GET", base+dir, nil), base+dir)
	}
	close(gate)
	for i, dir := range []string{"A", "B"} {
		page := readyHistoryApps(t, f.a, f.h, base+dir)
		if page.Total != 1 || page.Entries[0].FileID != albumRow(i+1).FileID {
			t.Fatal("directory job replaced", page)
		}
	}
	if calls.Load() != 2 {
		t.Fatal("switching restarted work", calls.Load())
	}
	assertCurrentMediaIdle(t, f)
}

func TestHistoryAppsSharesMediaAdmission(t *testing.T) {
	f := newCurrentMediaFixture(t, nil)
	t.Cleanup(f.a.closeHistoryHTTP)
	s := f.a.historyService()
	ctx, cancel := context.WithCancel(f.a.rootCtx)
	defer cancel()
	var releases []func()
	defer func() {
		for _, release := range releases {
			release()
		}
	}()
	for n := 0; n < historyMediaRunning; n++ {
		release, err := s.acquireFile(ctx, cancel, true)
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	var calls atomic.Int64
	f.a.manifestRows = func(context.Context, string, func(backupManifestRow) error) error { calls.Add(1); return nil }
	base := f.listURL + "&scope=apps"
	checkHistoryAppsLoading(t, historyRequest(t, f.a, f.h, "GET", base, nil), base)
	deadline := time.Now().Add(time.Second)
	for {
		s.mu.Lock()
		waiting := len(s.mediaRuns) == historyMediaRunning+1
		s.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Apps did not register with shared media admission")
		}
		time.Sleep(time.Millisecond)
	}
	if calls.Load() != 0 {
		t.Fatal("Apps bypassed media slots")
	}
	m := f.a.backupIndexManager()
	m.mu.Lock()
	readers := len(m.currentReads)
	m.mu.Unlock()
	if readers != 0 {
		t.Fatal("queued Apps acquired a source lease")
	}
	for _, release := range releases {
		release()
	}
	releases = nil
	readyHistoryApps(t, f.a, f.h, base)
	assertCurrentMediaIdle(t, f)
}

func TestHistoryAppsChunkedExactPagesAndFolderBound(t *testing.T) {
	f := newCurrentMediaFixture(t, nil)
	t.Cleanup(f.a.closeHistoryHTTP)
	defer currentMediaUnchanged(t, f.directory)()
	var calls atomic.Int64
	f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
		calls.Add(1)
		return historyAppsRows(1220)(ctx, source, func(row backupManifestRow) error {
			var n int
			fmt.Sscanf(row.FileID, "%x", &n)
			if n > 205 && n <= 1206 {
				row.RelativePath = fmt.Sprintf("Documents/F%04d/child.txt", n-205)
			} else if n > 1206 {
				row.RelativePath = fmt.Sprintf("Documents/F0001/%d.txt", n)
			}
			return emit(row)
		})
	}
	base := f.listURL + "&scope=apps&app=" + backupAppFolderTestID
	seen := 0
	for _, offset := range []int{0, 100, 200} {
		page := readyHistoryApps(t, f.a, f.h, fmt.Sprintf("%s&offset=%d", base, offset))
		if page.Total != 205 || page.Offset != offset || page.Scanned != 1220 || !page.FoldersTruncated || len(page.Folders) != 1000 || page.Folders[0] != (historyFolderEntry{Name: "F0001", Count: 15}) || page.Categories[0].Count != 1220 {
			t.Fatal("incorrect exact folder aggregate", page)
		}
		for _, entry := range page.Entries {
			seen++
			if entry.FileID != albumRow(seen).FileID {
				t.Fatal("lost/duplicate offset entry", seen, entry)
			}
		}
		if offset < 200 && page.NextOffset != offset+100 || offset == 200 && page.NextOffset != 0 {
			t.Fatal("wrong next_offset", page)
		}
	}
	if seen != 205 || calls.Load() != 9 {
		t.Fatal("not three raw chunks per page", seen, calls.Load())
	}
	if w := pollHistoryApps(t, f.a, f.h, base+"&offset=206"); w.Code != 400 {
		t.Fatal("invalid offset accepted", w.Code, w.Body)
	}
	search := readyHistoryApps(t, f.a, f.h, base+"&q=F0001")
	if search.Total != 15 || len(search.Folders) != 0 || search.FoldersTruncated || search.Categories[0].Count != 1220 {
		t.Fatal("search/count contract changed", search)
	}
	sub := readyHistoryApps(t, f.a, f.h, base+"&dir=Documents%2FF0001")
	if sub.Total != 15 || len(sub.Folders) != 0 {
		t.Fatal("directory key not isolated", sub)
	}
	assertCurrentMediaIdle(t, f)
}

func TestHistoryAppsCacheRevalidatesSourceAndAuthorization(t *testing.T) {
	for _, mutation := range []string{"manifest", "encrypted", "directory", "configuration", "unknown", "auth", "revision"} {
		t.Run(mutation, func(t *testing.T) {
			f := newCurrentMediaFixture(t, nil)
			t.Cleanup(f.a.closeHistoryHTTP)
			f.a.manifestRows = historyAppsRows(2)
			base := f.listURL + "&scope=apps&app=" + backupAppFolderTestID
			readyHistoryApps(t, f.a, f.h, base)
			want := 409
			switch mutation {
			case "manifest":
				if err := os.WriteFile(filepath.Join(f.directory, "Manifest.db"), []byte("SQLite format 3\x00different"), 0600); err != nil {
					t.Fatal(err)
				}
			case "encrypted":
				if err := os.WriteFile(filepath.Join(f.directory, "Manifest.plist"), []byte(`<plist><dict><key>IsEncrypted</key><true/></dict></plist>`), 0600); err != nil {
					t.Fatal(err)
				}
			case "directory":
				if err := os.Rename(f.directory, f.directory+".old"); err != nil {
					t.Fatal(err)
				}
				writeHistoryBackup(t, f.directory, "finished", "replacement")
			case "configuration":
				other := t.TempDir()
				writeHistoryBackup(t, filepath.Join(other, "CONTROL"), "finished", "other")
				f.a.mu.Lock()
				f.a.configs["CONTROL"].BackupDirectory = other
				f.a.mu.Unlock()
			case "unknown":
				f.a.mu.Lock()
				delete(f.a.configs, "CONTROL")
				f.a.mu.Unlock()
				want = 404
			case "auth":
				f.a.authManager.enabled = true
				want = 401
			case "revision":
				base += "&revision=" + strings.Repeat("0", 64)
			}
			w := pollHistoryApps(t, f.a, f.h, base)
			if w.Code != want || strings.Contains(w.Body.String(), `"state":"ready"`) {
				t.Fatal("stale/unauthorized cache delivered", w.Code, w.Body)
			}
			assertCurrentMediaIdle(t, f)
		})
	}
}

func TestHistoryAppsFailureReleasesLeases(t *testing.T) {
	for _, mode := range []string{"scan-error", "mid-scan-change", "duplicate-boundary", "app-limit"} {
		t.Run(mode, func(t *testing.T) {
			f := newCurrentMediaFixture(t, nil)
			t.Cleanup(f.a.closeHistoryHTTP)
			f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
				switch mode {
				case "scan-error":
					return errors.New("synthetic scan failure")
				case "mid-scan-change":
					return os.WriteFile(filepath.Join(f.directory, "Manifest.db"), []byte("SQLite format 3\x00mid-scan-change"), 0600)
				case "app-limit":
					return historyAppsRows(historyAppsCountMax+1)(ctx, source, func(row backupManifestRow) error {
						row.Domain = historyAppDomain + "com.example.a" + row.FileID
						return emit(row)
					})
				default:
					return historyAppsRows(513)(ctx, source, func(row backupManifestRow) error {
						if row.FileID == albumRow(513).FileID {
							row.FileID = albumRow(512).FileID
						}
						return emit(row)
					})
				}
			}
			w := pollHistoryApps(t, f.a, f.h, f.listURL+"&scope=apps")
			want := 503
			if mode == "mid-scan-change" {
				want = 409
			}
			if w.Code != want {
				t.Fatal("failed scan published", w.Code, w.Body)
			}
			assertCurrentMediaIdle(t, f)
			s := f.a.historyService()
			s.mu.Lock()
			n := len(s.appsJobs)
			s.mu.Unlock()
			if n != 0 {
				t.Fatal("failed task not removed after error delivery", n)
			}
		})
	}
}

func TestHistoryAppsSharedSlotsShutdownAndWriteCancellation(t *testing.T) {
	for _, shutdown := range []bool{true, false} {
		t.Run(fmt.Sprint(shutdown), func(t *testing.T) {
			f := newCurrentMediaFixture(t, nil)
			t.Cleanup(f.a.closeHistoryHTTP)
			started := make(chan struct{})
			var once sync.Once
			var calls atomic.Int64
			f.a.manifestRows = func(ctx context.Context, _ string, _ func(backupManifestRow) error) error {
				calls.Add(1)
				once.Do(func() { close(started) })
				<-ctx.Done()
				return ctx.Err()
			}
			// Occupy one shared slot with an album job before admitting Apps.
			if w := historyRequest(t, f.a, f.h, "GET", f.listURL+"&scope=album", nil); w.Code != 202 {
				t.Fatal(w.Code, w.Body)
			}
			waitAlbumSignal(t, started)
			base := f.listURL + "&scope=apps"
			for n := 0; n < historyAppsPending; n++ {
				w := historyRequest(t, f.a, f.h, "GET", fmt.Sprintf("%s&q=%d", base, n), nil)
				if w.Code != 202 {
					t.Fatal(w.Code, w.Body)
				}
			}
			if w := historyRequest(t, f.a, f.h, "GET", base+"&q=overflow", nil); w.Code != 409 {
				t.Fatal("unbounded pending jobs", w.Code)
			}
			time.Sleep(20 * time.Millisecond)
			if calls.Load() != historyAlbumRunning {
				t.Fatal("Apps bypassed shared scan limit", calls.Load())
			}
			if shutdown {
				f.a.closeHistoryHTTP()
			} else {
				f.a.mu.Lock()
				f.a.backupInProgress["CONTROL"] = true
				f.a.mu.Unlock()
				f.a.beginBackupIndexWrite("CONTROL", f.a.paths.BackupsRoot, true)
				f.a.closeHistoryHTTP()
				m := f.a.backupIndexManager()
				m.mu.Lock()
				m.releaseWriteUnsafe("CONTROL")
				m.mu.Unlock()
				f.a.mu.Lock()
				delete(f.a.backupInProgress, "CONTROL")
				f.a.mu.Unlock()
			}
			assertCurrentMediaIdle(t, f)
			s := f.a.historyService()
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.albumSlot) != 0 {
				t.Fatal("scan slot leak")
			}
			for _, job := range s.appsJobs {
				select {
				case <-job.done:
				default:
					t.Fatal("shutdown failed to join Apps")
				}
				if job.err == nil {
					t.Fatal("cancelled job published ready")
				}
			}
		})
	}
}

func TestHistoryAppsCacheTTLAndLRU(t *testing.T) {
	f := newCurrentMediaFixture(t, nil)
	t.Cleanup(f.a.closeHistoryHTTP)
	var calls atomic.Int64
	f.a.manifestRows = func(context.Context, string, func(backupManifestRow) error) error { calls.Add(1); return nil }
	base := f.listURL + "&scope=apps"
	readyHistoryApps(t, f.a, f.h, base)
	s := f.a.historyService()
	s.mu.Lock()
	for _, job := range s.appsJobs {
		job.expires = time.Now().Add(-time.Second)
	}
	s.mu.Unlock()
	readyHistoryApps(t, f.a, f.h, base)
	if calls.Load() != 2 {
		t.Fatal("expired page reused", calls.Load())
	}
	for i := 0; i < historyAppsCached+2; i++ {
		readyHistoryApps(t, f.a, f.h, fmt.Sprintf("%s&q=%d", base, i))
	}
	s.mu.Lock()
	n := len(s.appsJobs)
	s.mu.Unlock()
	if n != historyAppsCached {
		t.Fatal("unbounded cache", n)
	}
	before := calls.Load()
	readyHistoryApps(t, f.a, f.h, base+"&q=0")
	if calls.Load() != before+1 {
		t.Fatal("oldest cache not evicted")
	}
}

func TestHistoryAppsHistoricalLeaseTimeoutAndBlockedWriter(t *testing.T) {
	a, h, p := historyHTTPFixture(t)
	a.closeBackupIndex()
	started := make(chan struct{})
	a.manifestRows = func(ctx context.Context, _ string, _ func(backupManifestRow) error) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	base := "/api/backup-point/" + p.ID + "/files?udid=" + p.UDID + "&scope=apps"
	w := historyRequest(t, a, h, "GET", base, nil)
	checkHistoryAppsLoading(t, w, base)
	var loading appsTestReply
	if json.Unmarshal(w.Body.Bytes(), &loading) != nil || loading.PointID != p.ID || loading.StoreID != p.StoreID {
		t.Fatal("historical loading identity", w.Body)
	}
	waitAlbumSignal(t, started)
	store, _ := a.backupStorage.store(p.StoreID)
	if used, err := store.InUse(p.ID); err != nil || !used {
		t.Fatal("missing point lease", used, err)
	}
	a.closeHistoryHTTP()
	if used, err := store.InUse(p.ID); err != nil || used {
		t.Fatal("point lease leak", used, err)
	}

	f := newCurrentMediaFixture(t, nil)
	t.Cleanup(f.a.closeHistoryHTTP)
	f.a.manifestRows = func(ctx context.Context, _ string, _ func(backupManifestRow) error) error {
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(f.a.rootCtx, 20*time.Millisecond)
	defer cancel()
	job := &historyAppsJob{cancel: cancel, done: make(chan struct{})}
	f.a.runHistoryApps(ctx, f.a.historyService(), historyAppsKey{UDID: "CONTROL"}, job)
	if !errors.Is(job.err, context.DeadlineExceeded) {
		t.Fatal("timeout not reported", job.err)
	}
	assertCurrentMediaIdle(t, f)
	f.a.manifestRows = historyAppsRows(3)
	base = f.listURL + "&scope=apps"
	readyHistoryApps(t, f.a, f.h, base)
	blocked := &historyBlockedWriter{ResponseRecorder: httptest.NewRecorder(), started: make(chan struct{}), expired: make(chan struct{})}
	defer blocked.expire.Do(func() { close(blocked.expired) })
	finished := make(chan struct{})
	go func() { defer close(finished); f.h.ServeHTTP(blocked, httptest.NewRequest("GET", base, nil)) }()
	waitAlbumSignal(t, blocked.started)
	closed := make(chan struct{})
	go func() { f.a.closeHistoryHTTP(); close(closed) }()
	waitAlbumSignal(t, closed)
	waitAlbumSignal(t, finished)
	assertCurrentMediaIdle(t, f)
}

func TestHistoryAppsReadyStillProtectsOriginalAndFolderZIP(t *testing.T) {
	for _, historical := range []bool{false, true} {
		t.Run(fmt.Sprint(historical), func(t *testing.T) {
			samples := []historyMediaSample{{name: "a.txt", data: []byte("original top file")}, {name: "Sub/b.txt", data: []byte("original nested file")}}
			f := newBackupAppFolderFixture(t, historical, samples)
			t.Cleanup(f.a.closeHistoryHTTP)
			defer currentMediaUnchanged(t, f.directory)()
			base := strings.TrimSuffix(f.endpoint, "/folder")
			page := readyHistoryApps(t, f.a, f.h, base+"/files?udid=CONTROL&scope=apps&app="+backupAppFolderTestID)
			if page.Total != 1 || len(page.Entries) != 1 || len(page.Folders) != 1 || page.Folders[0].Count != 1 {
				t.Fatal("bad page", page)
			}
			f.revision = page.Revision
			w := historyRequest(t, f.a, f.h, "GET", base+"/file?udid=CONTROL&file_id="+page.Entries[0].FileID+"&revision="+page.Revision, nil)
			if w.Code != 200 || w.Body.String() != string(samples[0].data) {
				t.Fatal("original download changed", w.Code, w.Body)
			}
			w = httptest.NewRecorder()
			if caught := backupAppFolderInvoke(f, w, f.request("GET", "Documents")); caught != nil {
				t.Fatal(caught)
			}
			top := backupAppFolderTestID + "-Documents"
			backupAppFolderRequireZIP(t, w, top+".zip", map[string][]byte{top + "/": nil, top + "/a.txt": samples[0].data, top + "/Sub/": nil, top + "/Sub/b.txt": samples[1].data})
			f.assertIdle(t)
		})
	}
}

func TestHistoryAppsRealSQLiteRawSeekAndExactTotals(t *testing.T) {
	binary := os.Getenv("IPHONEBACKUP_TEST_SQLITE3")
	if binary == "" {
		t.Skip("set IPHONEBACKUP_TEST_SQLITE3 for real Apps SQLite regression")
	}
	previous := cmdSQLite3
	cmdSQLite3 = binary
	t.Cleanup(func() { cmdSQLite3 = previous })
	f := newCurrentMediaFixture(t, []historyMediaSample{{name: "original.txt", data: []byte("original content")}})
	t.Cleanup(f.a.closeHistoryHTTP)
	f.a.manifestRows = nil
	db := filepath.Join(f.directory, "Manifest.db")
	if err := os.Remove(db); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	create := `CREATE TABLE Files(fileID TEXT PRIMARY KEY,domain TEXT,relativePath TEXT,flags INTEGER);
WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<10037)
INSERT INTO Files SELECT printf('%040x',n), CASE WHEN n%5=0 THEN 'CameraRollDomain' ELSE 'AppDomain-com.example.notes' END, CASE WHEN n%7=0 THEN printf('Documents/Sub/%d.txt',n) ELSE printf('Documents/%d.txt',n) END, 1 FROM seq;
CREATE INDEX files_domain ON Files(domain);
CREATE INDEX files_domain_path_flags ON Files(domain,relativePath,flags);
ANALYZE; SELECT count(*) FROM Files;`
	out, err := newExecCmd(ctx, binary, db, create).Output()
	if err != nil || strings.TrimSpace(string(out)) != "10037" {
		t.Fatal("SQLite setup", string(out), err)
	}
	defer currentMediaUnchanged(t, f.directory)()
	for _, cursor := range []string{"", albumRow(512).FileID, albumRow(9000).FileID} {
		query, err := historyManifestSQL(cursor)
		if err != nil {
			t.Fatal(err)
		}
		out, err := newExecCmd(ctx, binary, "-readonly", db, "EXPLAIN QUERY PLAN "+query).Output()
		if err != nil || !strings.Contains(string(out), "SEARCH Files USING INDEX") || !strings.Contains(string(out), "fileID>?") || strings.Contains(string(out), "TEMP B-TREE") || strings.Contains(query, "domain =") || !strings.Contains(query, "LIMIT 512") {
			t.Fatal("not raw indexed seek", query, string(out), err)
		}
		t.Logf("Apps raw seek plan: %s", strings.TrimSpace(string(out)))
	}
	total, all, nested := 0, 0, 0
	var ids []string
	for n := 1; n <= 10037; n++ {
		if n%5 == 0 {
			continue
		}
		all++
		if n%7 == 0 {
			nested++
			continue
		}
		total++
		if len(ids) < 200 {
			ids = append(ids, albumRow(n).FileID)
		}
	}
	base := f.listURL + "&scope=apps&app=" + backupAppFolderTestID
	started := time.Now()
	page := readyHistoryApps(t, f.a, f.h, base)
	if page.Total != total || page.Scanned != 10037 || len(page.Entries) != 100 || page.NextOffset != 100 || len(page.Folders) != 1 || page.Folders[0].Count != nested || page.Categories[0].Count != all {
		t.Fatal("inexact real aggregate", page)
	}
	next := readyHistoryApps(t, f.a, f.h, base+"&offset=100&revision="+page.Revision)
	for i := 0; i < 100; i++ {
		if page.Entries[i].FileID != ids[i] || next.Entries[i].FileID != ids[i+100] {
			t.Fatal("real seek lost/duplicated file", i)
		}
	}
	apps := readyHistoryApps(t, f.a, f.h, f.listURL+"&scope=apps")
	if apps.Total != 1 || len(apps.Apps) != 1 || apps.Apps[0].Count != all {
		t.Fatal("real app totals", apps)
	}
	w := historyRequest(t, f.a, f.h, "GET", "/api/backup-current/file?udid=CONTROL&file_id="+albumRow(1).FileID+"&revision="+page.Revision, nil)
	if w.Code != 200 || w.Body.String() != "original content" {
		t.Fatal("exact original lookup", w.Code, w.Body)
	}
	t.Logf("real SQLite raw rows=10037 direct=%d nested=%d all=%d first/second/apps pages elapsed=%s", total, nested, all, time.Since(started))
	assertCurrentMediaIdle(t, f)
}

// Exercise actual HTTP framing/encoding as well as routing, using only the
// existing disposable synthetic backup fixtures (no device or remote service).
func historyAppsHTTPPage(t *testing.T, server *httptest.Server, target string) (appsTestReply, int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		response, err := server.Client().Get(server.URL + target)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, historyFilesPageSize+1))
		response.Body.Close()
		if err != nil || len(data) > historyFilesPageSize {
			t.Fatalf("Apps HTTP status=%d bytes=%d read error=%v", response.StatusCode, len(data), err)
		}
		var page appsTestReply
		if err := json.Unmarshal(data, &page); err != nil {
			t.Fatal("invalid complete HTTP JSON", err)
		}
		u, err := url.Parse(target)
		if err != nil {
			t.Fatal(err)
		}
		if page.Q != u.Query().Get("q") || page.UDID != "CONTROL" || page.Scope != "apps" || page.Category != "all" {
			t.Fatal("HTTP identity/query changed")
		}
		if response.StatusCode == http.StatusAccepted {
			if page.State != "loading" || time.Now().After(deadline) {
				t.Fatal("Apps HTTP loading timed out or invalid")
			}
			time.Sleep(2 * time.Millisecond)
			continue
		}
		if response.StatusCode != http.StatusOK || page.State != "ready" || page.Entries == nil || page.Apps == nil || page.Folders == nil || len(page.Categories) != len(historyFileCategories) || len(page.Revision) != 64 || len(page.Entries)+len(page.Apps) > historyFilesPageMax {
			t.Fatalf("invalid Apps HTTP page: status=%d bytes=%d state=%q", response.StatusCode, len(data), page.State)
		}
		end := page.Offset + len(page.Entries) + len(page.Apps)
		if end > page.Total || end < page.Total && (end == page.Offset || page.NextOffset != end) || end == page.Total && page.NextOffset != 0 {
			t.Fatalf("non-contiguous HTTP page offset=%d end=%d total=%d next=%d", page.Offset, end, page.Total, page.NextOffset)
		}
		return page, len(data)
	}
}

func checkHistoryAppsCachedBytes(t *testing.T, a *application) {
	t.Helper()
	service := a.historyService()
	service.mu.Lock()
	defer service.mu.Unlock()
	for key, job := range service.appsJobs {
		if !job.finished || job.err != nil {
			t.Fatal("unfinished/failed job in byte regression", job.err)
		}
		// Test the cached page itself, not just an HTTP-time truncation, including
		// the largest escaped query that can reuse a case-folded cache entry.
		encoded, err := json.Marshal(job.page.reply(key, job.source.Fingerprint, strings.Repeat("\x00", 1024), job.scanned.Load()))
		if err != nil || len(encoded)+1 > historyFilesPageSize {
			t.Fatalf("cached page exceeds complete JSON budget: bytes=%d err=%v", len(encoded)+1, err)
		}
	}
}

func TestHistoryAppsHTTPBytesIconsAndPagination(t *testing.T) {
	for _, historical := range []bool{false, true} {
		t.Run(fmt.Sprintf("historical=%t", historical), func(t *testing.T) {
			f := newBackupAppFolderFixture(t, historical, nil)
			t.Cleanup(f.a.closeHistoryHTTP)
			const appCount = 7
			var plist strings.Builder
			plist.WriteString(`<plist><dict><key>Applications</key><dict>`)
			items := make([]historyAppEntry, appCount)
			rows := make([]backupManifestRow, appCount)
			for n := range items {
				iconSize := historyAppIconMax - 144
				if n%3 == 0 {
					iconSize = historyAppIconMax // A legal maximum icon must survive unchanged.
				}
				icon := bytes.Repeat([]byte{byte(n + 1)}, iconSize)
				copy(icon, "\x89PNG\r\n\x1a\n")
				id := fmt.Sprintf("com.example.bytes%02d", n)
				// Display-name ordering is deliberately the reverse of ID ordering.
				name := fmt.Sprintf("App<&>\" %02d", appCount-n)
				items[n] = historyAppEntry{ID: id, Name: name, Count: 1, Icon: icon}
				meta := fmt.Sprintf(`<plist><dict><key>itemName</key><string>App&lt;&amp;&gt;&quot; %02d</string></dict></plist>`, appCount-n)
				fmt.Fprintf(&plist, `<key>%s</key><dict><key>iTunesMetadata</key><data>%s</data><key>PlaceholderIcon</key><data>%s</data></dict>`, id, base64.StdEncoding.EncodeToString([]byte(meta)), base64.StdEncoding.EncodeToString(icon))
				rows[n] = backupAppFolderRow(n+1, "Documents/a.txt", 1)
				rows[n].Domain = historyAppDomain + id
			}
			plist.WriteString(`</dict></dict></plist>`)
			if err := os.WriteFile(filepath.Join(f.directory, "Info.plist"), []byte(plist.String()), 0600); err != nil {
				t.Fatal(err)
			}
			defer currentMediaUnchanged(t, f.directory)()
			var calls atomic.Int64
			f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
				calls.Add(1)
				return checkRows(rows...)(ctx, source, emit)
			}
			// Before this fix, all three members fit but their complete reply did not.
			members := 0
			for _, item := range items[4:] {
				data, err := json.Marshal(item)
				if err != nil {
					t.Fatal(err)
				}
				members += len(data)
			}
			if members > historyFilesPageSize || members < historyFilesPageSize-512 {
				t.Fatal("icons do not exercise the envelope boundary", members)
			}
			server := httptest.NewServer(f.h)
			defer server.Close()
			base := strings.TrimSuffix(f.endpoint, "/folder") + "/files?udid=CONTROL&scope=apps"
			query := "APP<&>\""
			seen, offset := 0, 0
			for {
				target := fmt.Sprintf("%s&q=%s&offset=%d", base, url.QueryEscape(query), offset)
				page, size := historyAppsHTTPPage(t, server, target)
				if page.Total != appCount || page.Offset != offset || len(page.Entries) != 0 || len(page.Folders) != 0 || page.FoldersTruncated || page.Scanned != appCount || historical != (page.PointID != "" && page.StoreID != "") {
					t.Fatal("inexact Apps aggregate or identity")
				}
				if offset == 0 && len(page.Apps) != 2 {
					t.Fatal("oversized first page was not trimmed", len(page.Apps))
				}
				for _, category := range page.Categories {
					if category.Count != 0 {
						t.Fatal("Apps category count changed", category)
					}
				}
				for _, item := range page.Apps {
					want := items[appCount-1-seen]
					if item.ID != want.ID || item.Name != want.Name || item.Count != want.Count || !bytes.Equal(item.Icon, want.Icon) {
						t.Fatalf("lost/repeated/reordered App or altered icon at %d: %s", seen, item.ID)
					}
					seen++
				}
				before := calls.Load()
				cached, cachedSize := historyAppsHTTPPage(t, server, fmt.Sprintf("%s&q=%s&offset=%d", base, url.QueryEscape(strings.ToLower(query)), offset))
				if calls.Load() != before || cached.NextOffset != page.NextOffset || len(cached.Apps) != len(page.Apps) || cachedSize != size {
					t.Fatal("case-folded cached page was changed or rescanned")
				}
				t.Logf("HTTP icons offset=%d count=%d bytes=%d", offset, len(page.Apps), size)
				if page.NextOffset == 0 {
					break
				}
				offset = page.NextOffset
			}
			if seen != appCount {
				t.Fatal("missing Apps", seen)
			}
			checkHistoryAppsCachedBytes(t, f.a)
			f.assertIdle(t)
		})
	}
}

func TestHistoryAppsHTTPBytesPathsFoldersAndQueries(t *testing.T) {
	f := newBackupAppFolderFixture(t, false, nil)
	t.Cleanup(f.a.closeHistoryHTTP)
	defer currentMediaUnchanged(t, f.directory)()
	const direct, folders = 205, historyAppFolderMax
	dir := "Documents/" + strings.Repeat("<", 590)
	pathFor := func(n int) string {
		if n <= direct {
			prefix := fmt.Sprintf("%s/%04d", dir, n)
			return prefix + strings.Repeat("<", 1024-len(prefix)-len(".txt")) + ".txt"
		}
		prefix := fmt.Sprintf("%s/F%04d", dir, n-direct)
		return prefix + strings.Repeat("<", 1024-len(prefix)-len("/child.txt")) + "/child.txt"
	}
	f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
		return historyAppsRows(direct+folders)(ctx, source, func(row backupManifestRow) error {
			var n int
			fmt.Sscanf(row.FileID, "%x", &n)
			row.RelativePath = pathFor(n)
			return emit(row)
		})
	}
	server := httptest.NewServer(f.h)
	defer server.Close()
	base := strings.TrimSuffix(f.endpoint, "/folder") + "/files?udid=CONTROL&scope=apps&app=" + backupAppFolderTestID
	seen, offset := 0, 0
	for {
		page, size := historyAppsHTTPPage(t, server, fmt.Sprintf("%s&dir=%s&offset=%d", base, url.QueryEscape(dir), offset))
		if page.Dir != dir || page.Total != direct || page.Offset != offset || !page.FoldersTruncated || len(page.Folders) == 0 || len(page.Folders) >= folders || len(page.Apps) != 0 || page.Scanned != direct+folders || size < historyFilesPageSize-16384 {
			t.Fatalf("bad bounded folder page: bytes=%d folders=%d total=%d truncated=%t", size, len(page.Folders), page.Total, page.FoldersTruncated)
		}
		for _, category := range page.Categories {
			want := 0
			if category.ID == "all" || category.ID == "documents" {
				want = direct + folders
			}
			if category.Count != want {
				t.Fatal("inexact category count after truncation", category, want)
			}
		}
		folderTotal := 0
		for n, folder := range page.Folders {
			want := strings.TrimSuffix(strings.TrimPrefix(pathFor(direct+n+1), dir+"/"), "/child.txt")
			if folder.Name != want || folder.Count != 1 {
				t.Fatal("folder prefix/order/count changed", n)
			}
			folderTotal += folder.Count
		}
		if page.Total+folderTotal >= page.Categories[0].Count {
			t.Fatal("truncated folders violate frontend counts relation")
		}
		for _, entry := range page.Entries {
			seen++
			if entry.FileID != albumRow(seen).FileID || entry.RelativePath != pathFor(seen) || len(entry.RelativePath) != 1024 {
				t.Fatal("lost/repeated/altered maximum-length path", seen)
			}
		}
		t.Logf("HTTP paths offset=%d entries=%d folders=%d bytes=%d", offset, len(page.Entries), len(page.Folders), size)
		if page.NextOffset == 0 {
			break
		}
		offset = page.NextOffset
	}
	if seen != direct {
		t.Fatal("missing direct files", seen)
	}
	// Maximum-length directory and worst-case escaped query are legal even
	// when they have no matches; they must still fit both loading and ready.
	maxDir := "Documents/" + strings.Repeat("<", 1024-len("Documents/"))
	for _, query := range []string{strings.Repeat("\x00", 1024), strings.Repeat("<&>\"", 256)} {
		page, _ := historyAppsHTTPPage(t, server, base+"&dir="+url.QueryEscape(maxDir)+"&q="+url.QueryEscape(query))
		if page.Dir != maxDir || page.Total != 0 || len(page.Entries)+len(page.Folders) != 0 || page.FoldersTruncated {
			t.Fatal("legal maximum directory/query rejected or altered")
		}
	}
	checkHistoryAppsCachedBytes(t, f.a)
	f.assertIdle(t)
}

func mustOpenRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}
