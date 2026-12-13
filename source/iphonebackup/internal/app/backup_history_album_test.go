package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

type albumTestReply struct {
	historyFilesReply
	State      string `json:"state"`
	Scope      string `json:"scope"`
	Category   string `json:"category"`
	Q          string `json:"q"`
	TotalKnown bool   `json:"total_known"`
	HasMore    bool   `json:"has_more"`
	NextCursor string `json:"next_cursor"`
	Scanned    int64  `json:"scanned"`
}

func pollHistoryAlbum(t *testing.T, a *application, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		w := historyRequest(t, a, h, "GET", target, nil)
		if w.Code != http.StatusAccepted {
			return w
		}
		var loading map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &loading); err != nil || loading["state"] != "loading" || loading["scope"] != "album" || loading["entries"] != nil || loading["total"] != nil || loading["categories"] != nil {
			t.Fatalf("invalid loading protocol: %s (%v)", w.Body, err)
		}
		if scanned, ok := loading["scanned"].(float64); !ok || scanned < 0 {
			t.Fatal("invalid progress", loading)
		}
		if time.Now().After(deadline) {
			t.Fatal("album polling timed out", target)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func readyHistoryAlbum(t *testing.T, f currentMediaFixture, target string) albumTestReply {
	t.Helper()
	w := pollHistoryAlbum(t, f.a, f.h, target)
	var page albumTestReply
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil {
		t.Fatal(w.Code, w.Body)
	}
	if page.State != "ready" || page.Scope != "album" || page.TotalKnown == page.HasMore || page.Entries == nil || page.Categories == nil || len(page.Categories) != 0 || page.Total != page.Offset+len(page.Entries) || len(page.Entries) > 100 || w.Body.Len() > 1<<20 || len(page.Revision) != 64 || page.Scanned < 0 || page.Scanned > historyAlbumScanLimit {
		t.Fatalf("invalid ready protocol: %+v bytes=%d", page, w.Body.Len())
	}
	requestURL, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	previous := requestURL.Query().Get("cursor")
	for _, entry := range page.Entries {
		if !validHistoryFileID(entry.FileID) || entry.FileID <= previous {
			t.Fatal("entries did not advance beyond cursor", previous, entry)
		}
		previous = entry.FileID
	}
	if page.HasMore {
		if page.NextOffset != page.Total || !validHistoryFileID(page.NextCursor) || page.NextCursor <= requestURL.Query().Get("cursor") || page.NextCursor < previous {
			t.Fatal("invalid raw scan boundary", page)
		}
	} else if page.NextCursor != "" || page.NextOffset != 0 {
		t.Fatal("invalid terminal page", page)
	}
	return page
}

func albumRow(n int) backupManifestRow {
	return backupManifestRow{FileID: fmt.Sprintf("%040x", n), Domain: historyAlbumDomain, RelativePath: fmt.Sprintf("Media/DCIM/%06d.JPG", n), Flags: 1}
}
func albumRows(count int) backupManifestRowStreamer {
	return func(ctx context.Context, _ string, emit func(backupManifestRow) error) error {
		for i := 1; i <= count; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := emit(albumRow(i)); err != nil {
				return err
			}
		}
		return nil
	}
}
func waitAlbumSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("background worker did not signal")
	}
}
func albumNext(base string, page albumTestReply) string {
	return fmt.Sprintf("%s&offset=%d&cursor=%s&revision=%s", base, page.NextOffset, page.NextCursor, page.Revision)
}

func TestHistoryAlbumMillionRowsDetachedAndDeduplicated(t *testing.T) {
	f := newCurrentMediaFixture(t, nil)
	t.Cleanup(f.a.closeHistoryHTTP)
	defer currentMediaUnchanged(t, f.directory)()
	started, gate := make(chan struct{}), make(chan struct{})
	var calls, emitted atomic.Int64
	f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
		return albumRows(1000000)(ctx, source, func(row backupManifestRow) error { emitted.Add(1); return emit(row) })
	}
	base := f.listURL + "&scope=album&category=photos"
	ctx, cancel := context.WithCancel(context.Background())
	w := httptest.NewRecorder()
	before := time.Now()
	f.h.ServeHTTP(w, httptest.NewRequest("GET", base, nil).WithContext(ctx))
	cancel()
	if w.Code != 202 || time.Since(before) > time.Second {
		t.Fatal("request waited for manifest", w.Code, time.Since(before))
	}
	waitAlbumSignal(t, started)
	for i := 0; i < 10; i++ {
		if w := historyRequest(t, f.a, f.h, "GET", base, nil); w.Code != 202 {
			t.Fatal(w.Code, w.Body)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate work", calls.Load())
	}
	close(gate)
	page := readyHistoryAlbum(t, f, base)
	if len(page.Entries) != 100 || page.Entries[0].FileID != albumRow(1).FileID || !page.HasMore || emitted.Load() != 101 {
		t.Fatal("read entire million-row source", emitted.Load(), page)
	}
	for i := 0; i < 3; i++ {
		readyHistoryAlbum(t, f, base)
	}
	if calls.Load() != 1 {
		t.Fatal("refresh did not reattach to cached page", calls.Load())
	}
	assertCurrentMediaIdle(t, f)
}

func TestHistoryAlbumCursorPagesAndEmpty(t *testing.T) {
	for _, count := range []int{0, 100, 101, 205} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			f := newCurrentMediaFixture(t, nil)
			t.Cleanup(f.a.closeHistoryHTTP)
			f.a.manifestRows = albumRows(count)
			base := f.listURL + "&scope=album"
			target, seen := base, 0
			for {
				page := readyHistoryAlbum(t, f, target)
				if page.Offset != seen {
					t.Fatal("offset changed", page.Offset, seen)
				}
				for _, entry := range page.Entries {
					seen++
					if entry.FileID != albumRow(seen).FileID {
						t.Fatal("duplicate/missing cursor row", seen, entry)
					}
				}
				if !page.HasMore {
					break
				}
				target = albumNext(base, page)
			}
			if seen != count {
				t.Fatal("incomplete traversal", seen, count)
			}
			assertCurrentMediaIdle(t, f)
		})
	}
}

func TestHistoryAlbumByteBoundAndSparseUnicodeSearch(t *testing.T) {
	f := newCurrentMediaFixture(t, nil)
	t.Cleanup(f.a.closeHistoryHTTP)
	var calls atomic.Int64
	f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
		calls.Add(1)
		return albumRows(1800)(ctx, source, func(row backupManifestRow) error {
			row.RelativePath = strings.TrimSuffix(row.RelativePath, ".JPG") + ".txt"
			if row.FileID == albumRow(600).FileID || row.FileID == albumRow(1200).FileID || row.FileID == albumRow(1800).FileID {
				row.RelativePath += "照片Ä.JPG"
			}
			return emit(row)
		})
	}
	page := readyHistoryAlbum(t, f, f.listURL+"&scope=album&category=photos&q="+url.QueryEscape("照片ä"))
	if len(page.Entries) != 3 || page.HasMore || calls.Load() != 4 {
		t.Fatal("sparse chunk/search semantics", len(page.Entries), calls.Load())
	}
	for i, entry := range page.Entries {
		if entry.FileID != albumRow((i+1)*600).FileID {
			t.Fatal("missing sparse row", entry)
		}
	}
	// A new filter key isolates this second source injection from the first page.
	f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
		return albumRows(140)(ctx, source, func(row backupManifestRow) error {
			row.RelativePath = "Media/DCIM/" + strings.Repeat("<", 4000) + ".jpg"
			if strings.Contains("13579bdf", row.FileID[39:]) {
				row.Domain = "AppDomain-test"
			}
			return emit(row)
		})
	}
	base, seen := f.listURL+"&scope=album", 0
	for target := base; ; {
		page := readyHistoryAlbum(t, f, target)
		if len(page.Entries) >= 100 {
			t.Fatal("byte bound not exercised")
		}
		for _, entry := range page.Entries {
			seen++
			if entry.FileID != albumRow(seen*2).FileID {
				t.Fatal("byte-bound row lost")
			}
		}
		if !page.HasMore {
			break
		}
		target = albumNext(base, page)
	}
	if seen != 70 {
		t.Fatal("byte-bound pagination incomplete", seen)
	}
}

func TestHistoryAlbumRawScanBudgetAndSparseContinuation(t *testing.T) {
	firstHundred := make([]int, 100)
	for i := range firstHundred {
		firstHundred[i] = i + 1
	}
	for _, tc := range []struct {
		name, category, search                  string
		count, firstEntries, firstCursor, pages int
		hits                                    []int
	}{
		{name: "empty-first-all", category: "all", count: 8193, firstCursor: 8192, pages: 2, hits: []int{8193}},
		{name: "empty-search-batches", category: "photos", search: "照片ä", count: 16385, firstCursor: 8192, pages: 3, hits: []int{16385}},
		{name: "partial-videos", category: "videos", count: 8200, firstEntries: 2, firstCursor: 8192, pages: 2, hits: []int{1, 4096, 8193, 8200}},
		{name: "full-then-sparse", category: "all", count: 8193, firstEntries: 100, firstCursor: 8192, pages: 2, hits: append(append([]int{}, firstHundred...), 8193)},
		{name: "101st-at-budget", category: "photos", count: 8193, firstEntries: 100, firstCursor: 8191, pages: 2, hits: append(append([]int{}, firstHundred...), 8192, 8193)},
		{name: "full-then-short-eof", category: "all", count: 1000, firstEntries: 100, pages: 1, hits: firstHundred},
		{name: "exact-budget-empty-eof", category: "all", count: 8192, firstCursor: 8192, pages: 2},
		{name: "short-empty-eof", category: "all", count: 511, pages: 1},
		{name: "full-chunk-empty-eof", category: "all", count: 512, pages: 1},
		{name: "below-budget-empty-eof", category: "all", count: 8191, pages: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCurrentMediaFixture(t, nil)
			t.Cleanup(f.a.closeHistoryHTTP)
			defer currentMediaUnchanged(t, f.directory)()
			hits := make(map[string]bool)
			for _, n := range tc.hits {
				hits[albumRow(n).FileID] = true
			}
			f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
				return albumRows(tc.count)(ctx, source, func(row backupManifestRow) error {
					if hits[row.FileID] {
						if tc.category == "videos" {
							row.RelativePath += ".MOV"
						}
						if tc.search != "" {
							row.RelativePath += "照片Ä.JPG"
						}
					} else if tc.category == "all" || tc.category == "photos" && tc.search == "" {
						// Non-media camera-roll boundaries must be usable on subsequent requests.
						row.RelativePath += ".txt"
					}
					return emit(row)
				})
			}
			base := f.listURL + "&scope=album&category=" + tc.category + "&q=" + url.QueryEscape(tc.search)
			seen, pages := 0, 0
			for target := base; ; {
				page := readyHistoryAlbum(t, f, target)
				pages++
				if pages > tc.pages || page.Offset != seen {
					t.Fatal("non-advancing scan or wrong match offset", pages, page)
				}
				if pages == 1 {
					if len(page.Entries) != tc.firstEntries || page.HasMore != (tc.firstCursor != 0) {
						t.Fatal("partial matches not delivered", page)
					}
					if tc.firstCursor != 0 && (page.NextCursor != albumRow(tc.firstCursor).FileID || page.Scanned != historyAlbumScanLimit) {
						t.Fatal("raw scan did not stop at its budget/before the blocked match", page)
					}
				}
				for _, entry := range page.Entries {
					if seen >= len(tc.hits) || entry.FileID != albumRow(tc.hits[seen]).FileID {
						t.Fatal("lost/duplicated sparse match", seen, entry)
					}
					seen++
				}
				if !page.HasMore {
					if page.Total != len(tc.hits) || !page.TotalKnown {
						t.Fatal("incorrect EOF total", page)
					}
					break
				}
				target = albumNext(base, page)
			}
			if pages != tc.pages || seen != len(tc.hits) {
				t.Fatal("incomplete sparse traversal", pages, seen)
			}
			assertCurrentMediaIdle(t, f)
		})
	}
}

func TestHistoryAlbumAllFiltersRawRows(t *testing.T) {
	f := newCurrentMediaFixture(t, nil)
	t.Cleanup(f.a.closeHistoryHTTP)
	rows := make([]backupManifestRow, 10)
	for i := range rows {
		rows[i] = albumRow(i + 1)
	}
	rows[1].RelativePath += ".MOV"
	rows[2].Domain = "AppDomain-test"
	rows[3].Flags = 2
	rows[4].RelativePath = "Media/DCIM-other/photo.JPG"
	rows[5].RelativePath += ".txt"
	rows[6].RelativePath += ".mp3"
	rows[7].RelativePath += ".sqlite"
	rows[8].RelativePath += ".unknown"
	rows[9].Domain = "CameraRollDomain-other"
	f.a.manifestRows = checkRows(rows...)
	// Rows 3, 4, 5 and 10 are excluded by the SQL prefilter and never scanned.
	candidates := []int{1, 2, 6, 7, 8, 9}
	for _, tc := range []struct {
		category string
		ids      []int
	}{
		{"all", []int{1, 2}}, {"photos", []int{1}}, {"videos", []int{2}},
		{"documents", nil}, {"audio", nil}, {"databases", nil}, {"app-data", nil}, {"other", nil},
	} {
		page := readyHistoryAlbum(t, f, f.listURL+"&scope=album&category="+tc.category)
		if page.HasMore || len(page.Entries) != len(tc.ids) || page.Scanned != int64(len(candidates)) {
			t.Fatal("album raw filters", tc.category, page)
		}
		for i, id := range tc.ids {
			if page.Entries[i].FileID != albumRow(id).FileID {
				t.Fatal("non-media leaked into album", page)
			}
		}
	}
	// A camera-roll cursor need not match the requested category/q.
	for i, id := range candidates {
		target := fmt.Sprintf("%s&scope=album&category=photos&q=absent&offset=0&cursor=%s&revision=%s", f.listURL, albumRow(id).FileID, f.revision)
		page := readyHistoryAlbum(t, f, target)
		if page.HasMore || len(page.Entries) != 0 || page.Scanned != int64(len(candidates)-1-i) {
			t.Fatal("nonmatching cursor was not accepted", id, page)
		}
	}
	for _, id := range []int{3, 4, 5, 10} {
		target := fmt.Sprintf("%s&scope=album&category=photos&q=absent&offset=0&cursor=%s&revision=%s", f.listURL, albumRow(id).FileID, f.revision)
		if w := pollHistoryAlbum(t, f.a, f.h, target); w.Code != http.StatusBadRequest {
			t.Fatal("cursor outside the camera roll was accepted", id, w.Code, w.Body)
		}
	}
}

func TestHistoryAlbumDuplicateRawPageBoundary(t *testing.T) {
	for _, boundary := range []int{100, historyAlbumScanLimit} {
		t.Run(fmt.Sprint(boundary), func(t *testing.T) {
			f := newCurrentMediaFixture(t, nil)
			t.Cleanup(f.a.closeHistoryHTTP)
			f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
				return albumRows(boundary+1)(ctx, source, func(row backupManifestRow) error {
					if boundary == historyAlbumScanLimit {
						row.RelativePath += ".txt"
					}
					if err := emit(row); err != nil {
						return err
					}
					if row.FileID == albumRow(boundary).FileID {
						return emit(row)
					}
					return nil
				})
			}
			base := f.listURL + "&scope=album"
			if boundary == historyAlbumScanLimit {
				page := readyHistoryAlbum(t, f, base)
				if len(page.Entries) != 0 || page.NextCursor != albumRow(boundary).FileID {
					t.Fatal("expected empty raw boundary page", page)
				}
				base = albumNext(base, page)
			} else {
				base += "&offset=100&cursor=" + albumRow(boundary).FileID + "&revision=" + f.revision
			}
			if w := pollHistoryAlbum(t, f.a, f.h, base); w.Code != 503 {
				t.Fatal("duplicate raw page boundary accepted", w.Code, w.Body)
			}
			assertCurrentMediaIdle(t, f)
		})
	}
}

func TestHistoryAlbumRejectsMalformedOrderAndBoundaryDuplicates(t *testing.T) {
	badUTF := albumRow(1)
	badUTF.RelativePath += "\xff"
	badDomain := albumRow(1)
	badDomain.RelativePath += ".txt\xff"
	upper := albumRow(1)
	upper.FileID = strings.Repeat("A", 40)
	short := albumRow(1)
	short.FileID = "bad-id"
	rows := []backupManifestRow{}
	for i := 1; i <= 513; i++ {
		row := albumRow(i)
		row.RelativePath += ".txt"
		rows = append(rows, row)
	}
	rows[512] = rows[511] // duplicate across the 512-row SQL chunk boundary
	for name, input := range map[string][]backupManifestRow{
		"duplicate": {albumRow(1), albumRow(1)}, "descending": {albumRow(2), albumRow(1)},
		"uppercase": {upper}, "invalid": {short}, "utf8": {badUTF}, "nonmedia-utf8": {badDomain}, "boundary": rows,
	} {
		t.Run(name, func(t *testing.T) {
			f := newCurrentMediaFixture(t, nil)
			t.Cleanup(f.a.closeHistoryHTTP)
			f.a.manifestRows = checkRows(input...)
			w := pollHistoryAlbum(t, f.a, f.h, f.listURL+"&scope=album&category=photos")
			if w.Code != 503 {
				t.Fatal("corrupt manifest accepted", w.Code, w.Body)
			}
			assertCurrentMediaIdle(t, f)
		})
	}
}

func TestHistoryAlbumInvalidCursorAndCrossSource(t *testing.T) {
	f := newCurrentMediaFixture(t, nil)
	t.Cleanup(f.a.closeHistoryHTTP)
	f.a.manifestRows = albumRows(101)
	base := f.listURL + "&scope=album"
	page := readyHistoryAlbum(t, f, base)
	for _, query := range []string{"&offset=-1", "&offset=1", "&offset=1&revision=" + page.Revision, "&cursor=" + page.NextCursor, "&offset=1&cursor=abc&revision=" + page.Revision, "&offset=1&cursor=" + strings.Repeat("A", 40) + "&revision=" + page.Revision, "&offset=1&cursor=" + url.QueryEscape("' OR 1=1 --") + "&revision=" + page.Revision, "&cursor=&cursor="} {
		if w := historyRequest(t, f.a, f.h, "GET", base+query, nil); w.Code != 400 {
			t.Fatal(query, w.Code, w.Body)
		}
	}
	if w := historyRequest(t, f.a, f.h, "GET", f.listURL+"&cursor=", nil); w.Code != 400 {
		t.Fatal("legacy accepted cursor")
	}
	// Offset is display bookkeeping, not the seek position.
	zeroOffset := readyHistoryAlbum(t, f, base+"&cursor="+page.NextCursor+"&revision="+page.Revision)
	if zeroOffset.Offset != 0 || len(zeroOffset.Entries) != 1 || zeroOffset.Entries[0].FileID != albumRow(101).FileID {
		t.Fatal("offset influenced the fileID seek", zeroOffset)
	}
	missing := base + "&offset=100&cursor=" + fmt.Sprintf("%040x", 999) + "&revision=" + page.Revision
	if w := pollHistoryAlbum(t, f.a, f.h, missing); w.Code != 400 {
		t.Fatal("nonmember cursor accepted", w.Code, w.Body)
	}
	other := t.TempDir()
	writeHistoryBackup(t, filepath.Join(other, "CONTROL"), "finished", "another source")
	f.a.mu.Lock()
	f.a.configs["CONTROL"].BackupDirectory = other
	f.a.mu.Unlock()
	if w := pollHistoryAlbum(t, f.a, f.h, albumNext(base, page)); w.Code != 409 {
		t.Fatal("cross-source revision accepted", w.Code, w.Body)
	}
	if w := historyRequest(t, f.a, f.h, "GET", base, nil); w.Code != 409 {
		t.Fatal("cached old source delivered", w.Code, w.Body)
	}
}

func TestHistoryAlbumCacheRevalidatesSourceAndAuthorization(t *testing.T) {
	for _, mutation := range []string{"manifest", "encrypted", "directory", "unknown", "auth"} {
		t.Run(mutation, func(t *testing.T) {
			f := newCurrentMediaFixture(t, nil)
			t.Cleanup(f.a.closeHistoryHTTP)
			f.a.manifestRows = albumRows(2)
			base := f.listURL + "&scope=album"
			readyHistoryAlbum(t, f, base)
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
			case "unknown":
				f.a.mu.Lock()
				delete(f.a.configs, "CONTROL")
				f.a.mu.Unlock()
				want = 404
			case "auth":
				f.a.authManager.enabled = true
				want = 401
			}
			w := historyRequest(t, f.a, f.h, "GET", base, nil)
			if w.Code != want || strings.Contains(w.Body.String(), `"state":"ready"`) {
				t.Fatal("stale/unauthorized cache delivered", w.Code, w.Body)
			}
		})
	}
}

func TestHistoryAlbumEncryptedAndMidScanSourceChange(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run(fmt.Sprint(encrypted), func(t *testing.T) {
			f := newCurrentMediaFixture(t, nil)
			t.Cleanup(f.a.closeHistoryHTTP)
			var calls atomic.Int64
			f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
				calls.Add(1)
				if err := os.WriteFile(filepath.Join(f.directory, "Manifest.db"), []byte("SQLite format 3\x00changed during scan"), 0600); err != nil {
					return err
				}
				return emit(albumRow(1))
			}
			if encrypted {
				if err := os.WriteFile(filepath.Join(f.directory, "Manifest.plist"), []byte(`<plist><dict><key>IsEncrypted</key><true/></dict></plist>`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			w := pollHistoryAlbum(t, f.a, f.h, f.listURL+"&scope=album")
			if w.Code != 409 || encrypted && calls.Load() != 0 {
				t.Fatal("changed/encrypted source read", w.Code, w.Body, calls.Load())
			}
			assertCurrentMediaIdle(t, f)
		})
	}
}

func TestHistoryAlbumBoundedWorkersShutdownAndWriteCancellation(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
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
			base := f.listURL + "&scope=album"
			for i := 0; i < historyAlbumPending; i++ {
				if w := historyRequest(t, f.a, f.h, "GET", base+fmt.Sprintf("&q=%d", i), nil); w.Code != 202 {
					t.Fatal(w.Code, w.Body)
				}
			}
			waitAlbumSignal(t, started)
			if w := historyRequest(t, f.a, f.h, "GET", base+"&q=overflow", nil); w.Code != 409 {
				t.Fatal("unbounded admission", w.Code, w.Body)
			}
			if calls.Load() > historyAlbumRunning {
				t.Fatal("unbounded workers", calls.Load())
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
				t.Fatal("album worker leaked")
			}
			for _, job := range s.albumJobs {
				select {
				case <-job.done:
				default:
					t.Fatal("shutdown did not join worker")
				}
				if job.err == nil {
					t.Fatal("cancelled work published")
				}
			}
		})
	}
}

func TestHistoryAlbumCachedPageShutdownInterruptsBlockedWriter(t *testing.T) {
	f := newCurrentMediaFixture(t, nil)
	t.Cleanup(f.a.closeHistoryHTTP)
	f.a.manifestRows = albumRows(3)
	base := f.listURL + "&scope=album"
	readyHistoryAlbum(t, f, base)
	w := &historyBlockedWriter{ResponseRecorder: httptest.NewRecorder(), started: make(chan struct{}), expired: make(chan struct{})}
	defer w.expire.Do(func() { close(w.expired) })
	finished := make(chan struct{})
	go func() { defer close(finished); f.h.ServeHTTP(w, httptest.NewRequest("GET", base, nil)) }()
	waitAlbumSignal(t, w.started)
	closed := make(chan struct{})
	go func() { f.a.closeHistoryHTTP(); close(closed) }()
	waitAlbumSignal(t, closed)
	waitAlbumSignal(t, finished)
	assertCurrentMediaIdle(t, f)
}

func TestHistoryAlbumHistoricalLeaseAndTimeout(t *testing.T) {
	a, h, p := historyHTTPFixture(t)
	a.closeBackupIndex()
	started := make(chan struct{})
	a.manifestRows = func(ctx context.Context, _ string, _ func(backupManifestRow) error) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	base := "/api/backup-point/" + p.ID + "/files?udid=" + p.UDID + "&scope=album"
	if w := historyRequest(t, a, h, "GET", base, nil); w.Code != 202 {
		t.Fatal(w.Code, w.Body)
	}
	waitAlbumSignal(t, started)
	store, _ := a.backupStorage.store(p.StoreID)
	if used, err := store.InUse(p.ID); err != nil || !used {
		t.Fatal("missing background lease", used, err)
	}
	a.closeHistoryHTTP()
	if used, err := store.InUse(p.ID); err != nil || used {
		t.Fatal("shutdown lease leak", used, err)
	}

	f := newCurrentMediaFixture(t, nil)
	t.Cleanup(f.a.closeHistoryHTTP)
	f.a.manifestRows = func(ctx context.Context, _ string, _ func(backupManifestRow) error) error {
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, cancel := context.WithTimeout(f.a.rootCtx, 20*time.Millisecond)
	defer cancel()
	job := &historyAlbumJob{cancel: cancel, done: make(chan struct{})}
	f.a.runHistoryAlbum(ctx, f.a.historyService(), historyAlbumKey{UDID: "CONTROL", Category: "all"}, job)
	if !errors.Is(job.err, context.DeadlineExceeded) {
		t.Fatal("worker timeout not reported", job.err)
	}
	assertCurrentMediaIdle(t, f)
}

func TestHistoryAlbumCacheTTLAndLRU(t *testing.T) {
	f := newCurrentMediaFixture(t, nil)
	t.Cleanup(f.a.closeHistoryHTTP)
	var calls atomic.Int64
	f.a.manifestRows = func(context.Context, string, func(backupManifestRow) error) error { calls.Add(1); return nil }
	base := f.listURL + "&scope=album"
	readyHistoryAlbum(t, f, base)
	s := f.a.historyService()
	s.mu.Lock()
	for _, job := range s.albumJobs {
		job.expires = time.Now().Add(-time.Second)
	}
	s.mu.Unlock()
	readyHistoryAlbum(t, f, base)
	if calls.Load() != 2 {
		t.Fatal("expired page reused", calls.Load())
	}
	for i := 0; i < historyAlbumCached+2; i++ {
		readyHistoryAlbum(t, f, base+fmt.Sprintf("&q=%d", i))
	}
	s.mu.Lock()
	n := len(s.albumJobs)
	s.mu.Unlock()
	if n != historyAlbumCached {
		t.Fatal("unbounded page cache", n)
	}
	before := calls.Load()
	readyHistoryAlbum(t, f, base+"&q=0")
	if calls.Load() != before+1 {
		t.Fatal("LRU did not evict oldest page")
	}
}

func TestHistoryAlbumRealSQLiteIndexedPagesAndExactDownload(t *testing.T) {
	binary := os.Getenv("IPHONEBACKUP_TEST_SQLITE3")
	if binary == "" {
		t.Skip("set IPHONEBACKUP_TEST_SQLITE3 for real indexed SQL regression")
	}
	previous := cmdSQLite3
	cmdSQLite3 = binary
	t.Cleanup(func() { cmdSQLite3 = previous })
	sample := historyMediaSamples(t)[0]
	f := newCurrentMediaFixture(t, []historyMediaSample{sample})
	t.Cleanup(f.a.closeHistoryHTTP)
	f.a.manifestRows = nil
	db := filepath.Join(f.directory, "Manifest.db")
	if err := os.Remove(db); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// All indexes/statistics are created only in this disposable synthetic database.
	// Include one corrupt late row to prove bounded pages/exact lookups avoid it.
	create := `CREATE TABLE Files(fileID TEXT PRIMARY KEY, domain TEXT, relativePath TEXT, flags INTEGER);
WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<1807339)
INSERT INTO Files SELECT printf('%040x',n), CASE WHEN n%10=0 THEN 'CameraRollDomain' ELSE 'AppDomain-test' END, printf('Media/DCIM/%d.JPG',n), 1 FROM seq;
INSERT INTO Files VALUES('invalid-late-id','CameraRollDomain','Media/DCIM/corrupt.jpg',1);
CREATE INDEX files_domain ON Files(domain);
CREATE INDEX files_flags ON Files(flags);
CREATE INDEX files_path ON Files(relativePath);
CREATE INDEX files_domain_path_flags ON Files(domain,relativePath,flags);
ANALYZE;
SELECT count(*) FROM Files;`
	started := time.Now()
	out, err := newExecCmd(ctx, binary, db, create).Output()
	if err != nil || strings.TrimSpace(string(out)) != "1807340" {
		t.Fatalf("create real fixture: %s %v", out, err)
	}
	t.Logf("synthetic SQLite rows=1807340 indexes=fileID/domain/flags/path/domain_path_flags ANALYZE creation=%s", time.Since(started))
	defer currentMediaUnchanged(t, f.directory)()
	for _, cursor := range []string{"", albumRow(1000).FileID, albumRow(1500000).FileID} {
		query, err := historyAlbumSQL(cursor)
		if err != nil {
			t.Fatal(err)
		}
		out, err := newExecCmd(ctx, binary, "-readonly", db, "EXPLAIN QUERY PLAN "+query).Output()
		if err != nil || !strings.Contains(string(out), "SEARCH Files USING INDEX") || !strings.Contains(string(out), "(domain=?") || strings.Contains(string(out), "fileID>?") || strings.Contains(string(out), "flags=?") {
			t.Fatalf("not a camera-roll domain seek: %s %v", out, err)
		}
		t.Logf("album plan: %s", strings.TrimSpace(string(out)))
	}
	query, _ := historyFileSQL(albumRow(1).FileID)
	out, err = newExecCmd(ctx, binary, "-readonly", db, "EXPLAIN QUERY PLAN "+query).Output()
	if err != nil || !strings.Contains(string(out), "SEARCH Files USING INDEX") || !strings.Contains(string(out), "fileID=?") || strings.Contains(string(out), "TEMP B-TREE") {
		t.Fatalf("not an equality seek: %s %v", out, err)
	}
	t.Logf("download plan: %s", strings.TrimSpace(string(out)))
	base := f.listURL + "&scope=album"
	started = time.Now()
	page := readyHistoryAlbum(t, f, base)
	t.Logf("first page entries=%d scanned=%d elapsed=%s", len(page.Entries), page.Scanned, time.Since(started))
	if len(page.Entries) != 100 || !page.HasMore || page.Entries[0].FileID != albumRow(10).FileID || page.NextCursor != albumRow(1000).FileID || page.Scanned != 101 {
		t.Fatal("first page scanned beyond its batch", page)
	}
	started = time.Now()
	next := readyHistoryAlbum(t, f, albumNext(base, page))
	t.Logf("next page entries=%d scanned=%d elapsed=%s", len(next.Entries), next.Scanned, time.Since(started))
	if len(next.Entries) != 100 || next.Entries[0].FileID != albumRow(1010).FileID || next.NextCursor != albumRow(2000).FileID || next.Scanned != 101 {
		t.Fatal("real keyset page mismatch", next)
	}
	for i := 0; i < 100; i++ {
		if page.Entries[i].FileID != albumRow((i+1)*10).FileID || next.Entries[i].FileID != albumRow((i+101)*10).FileID {
			t.Fatal("real SQL lost/duplicated match", i)
		}
	}
	sparseBase := base + "&q=absent"
	started = time.Now()
	empty := readyHistoryAlbum(t, f, sparseBase)
	if len(empty.Entries) != 0 || empty.NextOffset != 0 || !empty.HasMore || empty.Scanned != historyAlbumScanLimit || empty.NextCursor != albumRow(81920).FileID {
		t.Fatal("real SQL sparse first batch did not publish progress", empty)
	}
	emptyNext := readyHistoryAlbum(t, f, albumNext(sparseBase, empty))
	if len(emptyNext.Entries) != 0 || emptyNext.NextOffset != 0 || !emptyNext.HasMore || emptyNext.Scanned != historyAlbumScanLimit || emptyNext.NextCursor != albumRow(163840).FileID {
		t.Fatal("real SQL sparse zero-offset continuation failed", emptyNext)
	}
	t.Logf("two empty search batches scanned=%d+%d elapsed=%s", empty.Scanned, emptyNext.Scanned, time.Since(started))
	started = time.Now()
	late := readyHistoryAlbum(t, f, base+"&offset=0&cursor="+albumRow(1500000).FileID+"&revision="+page.Revision)
	if len(late.Entries) != 100 || late.Entries[0].FileID != albumRow(1500010).FileID || late.Scanned != 101 {
		t.Fatal("late fileID seek failed", late)
	}
	t.Logf("late page entries=%d scanned=%d elapsed=%s", len(late.Entries), late.Scanned, time.Since(started))
	target := "/api/backup-current/file?udid=CONTROL&file_id=" + albumRow(1).FileID + "&revision=" + page.Revision
	started = time.Now()
	w := historyRequest(t, f.a, f.h, "GET", target, nil)
	if w.Code != 200 || w.Body.String() != string(sample.data) {
		t.Fatal("exact lookup touched unrelated corrupt row", w.Code, w.Body)
	}
	t.Logf("exact download bytes=%d elapsed=%s", w.Body.Len(), time.Since(started))
	w = historyRequest(t, f.a, f.h, "GET", target+"&inline=1", nil)
	if w.Code != 200 || w.Body.String() != string(sample.data) || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatal("inline lookup did not use the exact query", w.Code, w.Header())
	}
	cacheURL := target + "&inline=1&cache=1"
	if w := previewRequest(f.a, f.h, "GET", cacheURL, nil, true); w.Code != 204 {
		t.Fatal("real SQL cache miss", w.Code, w.Body)
	}
	preview := previewJPEG(t, 40, 30, 60)
	if w := previewRequest(f.a, f.h, "POST", cacheURL, preview, true); w.Code != 204 {
		t.Fatal("real SQL cache upload", w.Code, w.Body)
	}
	if w := previewRequest(f.a, f.h, "GET", cacheURL, nil, true); w.Code != 200 || w.Body.String() != string(preview) {
		t.Fatal("real SQL cache hit", w.Code, w.Body)
	}
	assertCurrentMediaIdle(t, f)
}

func TestHistoryAlbumRealSQLiteDuplicateLookup(t *testing.T) {
	binary := os.Getenv("IPHONEBACKUP_TEST_SQLITE3")
	if binary == "" {
		t.Skip("set IPHONEBACKUP_TEST_SQLITE3 for real duplicate SQL regression")
	}
	previous := cmdSQLite3
	cmdSQLite3 = binary
	t.Cleanup(func() { cmdSQLite3 = previous })
	f := newCurrentMediaFixture(t, nil)
	f.a.manifestRows = nil
	db := filepath.Join(f.directory, "Manifest.db")
	if err := os.Remove(db); err != nil {
		t.Fatal(err)
	}
	id := albumRow(1).FileID
	query := "CREATE TABLE Files(fileID TEXT,domain TEXT,relativePath TEXT,flags INTEGER); CREATE INDEX file_id ON Files(fileID); INSERT INTO Files VALUES('" + id + "','CameraRollDomain','Media/DCIM/photo.jpg',1),('" + id + "','CameraRollDomain','Media/DCIM/photo.jpg',2);"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := newExecCmd(ctx, binary, db, query).Output(); err != nil {
		t.Fatal(err)
	}
	defer currentMediaUnchanged(t, f.directory)()
	src, err := resolveBackupIndexSourceAt(ctx, "CONTROL", f.a.paths.BackupsRoot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.historyFileByID(ctx, src, id); !errors.Is(err, errBackupIndexCorrupt) {
		t.Fatal("SQL LIMIT 2 failed to reject duplicate membership", err)
	}
	if entry, err := f.a.historyFileByID(ctx, src, albumRow(2).FileID); err != nil || entry != nil {
		t.Fatal("exact lookup returned a different fileID", entry, err)
	}
}
