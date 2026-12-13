package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"iphonebackup/internal/backupstore"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type historyMediaSample struct {
	name string
	data []byte
	mime string
}

func historyMediaSamples(t *testing.T) []historyMediaSample {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var jpg, pngData, gifData bytes.Buffer
	for _, err := range []error{jpeg.Encode(&jpg, img, nil), png.Encode(&pngData, img), gif.Encode(&gifData, img, nil)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	webp, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	if err != nil {
		t.Fatal(err)
	}
	// Container-header fixtures, not a claim of browser codec/playback support.
	video := func(brand string, compatible ...string) []byte {
		if len(compatible) == 0 {
			compatible = []string{brand, brand}
		}
		size := 16 + 4*len(compatible)
		data := make([]byte, size+8)
		binary.BigEndian.PutUint32(data, uint32(size))
		copy(data[4:], "ftyp"+brand+"\x00\x00\x00\x00"+strings.Join(compatible, ""))
		binary.BigEndian.PutUint32(data[size:], 8)
		copy(data[size+4:], "mdat")
		return data
	}
	return []historyMediaSample{
		{"photo.JPG", jpg.Bytes(), "image/jpeg"},
		{"photo.jpeg", jpg.Bytes(), "image/jpeg"},
		{"photo.PNG", pngData.Bytes(), "image/png"},
		{"animation.gif", gifData.Bytes(), "image/gif"},
		{"photo.webp", webp, "image/webp"},
		{"video.mp4", video("mp42"), "video/mp4"},
		{"video.MOV", video("qt  "), "video/quicktime"},
		{"photo.HEIC", video("heic"), "image/heic"},
		{"photo.heif", video("heix"), "image/heic"},
		{"apple.heic", video("heic", "mif1", "MiHE", "MiPr", "miaf", "MiHB", "heic"), "image/heic"},
		{"apple.heif", video("mif1", "MiHE", "MiPr", "miaf", "MiHB", "heic"), "image/heic"},
	}
}

func TestHistoryHEICBrandBoundaries(t *testing.T) {
	box := func(major string, compatible ...string) []byte {
		data := []byte("\x00\x00\x00\x00ftyp" + major + "\x00\x00\x00\x00" + strings.Join(compatible, ""))
		binary.BigEndian.PutUint32(data, uint32(len(data)))
		return data
	}
	for _, major := range []string{"heic", "heix", "hevc", "hevx"} {
		t.Run(major, func(t *testing.T) {
			if got := historyMediaType("image.heic", box(major)); got != "image/heic" {
				t.Fatalf("HEVC main brand rejected: %q", got)
			}
		})
	}
	for _, major := range []string{"mif1", "msf1"} {
		t.Run(major, func(t *testing.T) {
			if got := historyMediaType("image.heif", box(major, "MiHE", "miaf", "heic")); got != "image/heic" {
				t.Fatalf("HEVC compatibility brand rejected: %q", got)
			}
			if got := historyMediaType("image.heif", box(major, "MiHE", "miaf", "avif")); got != "" {
				t.Fatalf("generic HEIF without HEVC accepted: %q", got)
			}
		})
	}
	minor := box("mif1", "miaf")
	copy(minor[12:16], "heic")
	outside := append(box("mif1", "miaf"), []byte("heic")...)
	truncated := box("heic", "mif1")[:19]
	oversized := box("heic", "mif1")
	binary.BigEndian.PutUint32(oversized, 516)
	unaligned := box("heic", "mif1")
	binary.BigEndian.PutUint32(unaligned, 19)
	zero := box("heic", "mif1")
	binary.BigEndian.PutUint32(zero, 0)
	extended := box("heic", "mif1")
	binary.BigEndian.PutUint32(extended, 1)
	for name, data := range map[string][]byte{
		"avif_major": box("avif", "heic"), "video_major": box("isom", "heic"),
		"apple_constraint_major": box("MiHE", "heic"), "minor_version": minor,
		"outside_box": outside, "truncated": truncated, "oversized": oversized,
		"unaligned": unaligned, "size_zero": zero, "extended_size": extended,
	} {
		t.Run(name, func(t *testing.T) {
			if got := historyMediaType("image.heic", data); got != "" {
				t.Fatalf("invalid HEVC brand evidence accepted: %q", got)
			}
		})
	}
}

type historyMediaFixture struct {
	a         *application
	h         http.Handler
	p         backupstore.Point
	store     *backupstore.Store
	directory string
	listURL   string
	urls      []string
	revision  string
}

func newHistoryMediaFixture(t *testing.T, samples []historyMediaSample) historyMediaFixture {
	t.Helper()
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
	directory := lease.Directory
	lease.Close()
	var rows []backupManifestRow
	for i, sample := range samples {
		id := fmt.Sprintf("%040x", i+1)
		name := filepath.Join(directory, id)
		if i%2 == 0 {
			if err := os.MkdirAll(filepath.Join(directory, id[:2]), 0700); err != nil {
				t.Fatal(err)
			}
			name = filepath.Join(directory, id[:2], id)
		}
		if err := os.WriteFile(name, sample.data, 0600); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, backupManifestRow{FileID: id, Domain: "CameraRollDomain", RelativePath: "Media/DCIM/" + sample.name, Flags: 1})
	}
	a.manifestRows = checkRows(rows...)
	base := "/api/backup-point/" + p.ID
	f := historyMediaFixture{a: a, h: h, p: p, store: store, directory: directory, listURL: base + "/files?udid=" + p.UDID}
	w := historyRequest(t, a, h, "GET", f.listURL, nil)
	var page historyFilesReply
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil {
		t.Fatal(w.Code, w.Body)
	}
	f.revision = page.Revision
	for _, row := range rows {
		f.urls = append(f.urls, base+"/file?udid="+p.UDID+"&revision="+page.Revision+"&file_id="+row.FileID)
	}
	return f
}

func assertHistoryMediaIdle(t *testing.T, f historyMediaFixture) {
	t.Helper()
	service := f.a.historyService()
	service.mu.Lock()
	defer service.mu.Unlock()
	if len(service.mediaRuns) != 0 || len(service.mediaSlot) != 0 || len(service.fileSlot) != 0 || service.fileCancel != nil || service.fileDone != nil {
		t.Fatal("request registration or slot leaked")
	}
	if used, err := f.store.InUse(f.p.ID); used || err != nil {
		t.Fatal("source lease leaked", used, err)
	}
}

func TestHistoryMediaInlineAndAttachmentRange(t *testing.T) {
	samples := historyMediaSamples(t)
	f := newHistoryMediaFixture(t, samples)
	before, err := os.ReadFile(filepath.Join(f.directory, "Manifest.db"))
	if err != nil {
		t.Fatal(err)
	}
	for i, sample := range samples {
		t.Run(sample.name, func(t *testing.T) {
			for _, inline := range []bool{false, true} {
				url, contentType, disposition := f.urls[i], "application/octet-stream", "attachment"
				if inline {
					url += "&inline=1"
					contentType, disposition = sample.mime, "inline"
				}
				for _, partial := range []bool{false, true} {
					r := httptest.NewRequest("GET", url, nil)
					status, want := http.StatusOK, sample.data
					if partial {
						r.Header.Set("Range", "bytes=2-9")
						status, want = http.StatusPartialContent, sample.data[2:10]
					}
					w := httptest.NewRecorder()
					f.h.ServeHTTP(w, r)
					kind, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
					if w.Code != status || !bytes.Equal(w.Body.Bytes(), want) || w.Header().Get("Content-Type") != contentType || kind != disposition || err != nil || params["filename"] != sample.name {
						t.Fatalf("inline=%v range=%v: %d %v (%d body bytes)", inline, partial, w.Code, w.Header(), w.Body.Len())
					}
					if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("Accept-Ranges") != "bytes" {
						t.Fatal("missing stream safety/range headers", w.Header())
					}
					if partial && w.Header().Get("Content-Range") != fmt.Sprintf("bytes 2-9/%d", len(sample.data)) {
						t.Fatal("wrong range", w.Header())
					}
				}
			}
		})
	}
	after, err := os.ReadFile(filepath.Join(f.directory, "Manifest.db"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("media requests changed the manifest", err)
	}
	for i, sample := range samples {
		id := fmt.Sprintf("%040x", i+1)
		name := filepath.Join(f.directory, id)
		if i%2 == 0 {
			name = filepath.Join(f.directory, id[:2], id)
		}
		data, err := os.ReadFile(name)
		if err != nil || !bytes.Equal(data, sample.data) {
			t.Fatal("media request changed the original", sample.name, err)
		}
	}
	assertHistoryMediaIdle(t, f)
}

func TestHistoryMediaRejectsSpoofsAndUnsupportedFormats(t *testing.T) {
	real := historyMediaSamples(t)
	forgedMP4 := bytes.Clone(real[5].data)
	copy(forgedMP4[8:12], "heic")
	forgedHEIC := bytes.Clone(real[7].data)
	copy(forgedHEIC[8:12], "avif")
	oversized := bytes.Clone(real[5].data)
	binary.BigEndian.PutUint32(oversized, 1024)
	samples := []historyMediaSample{
		{"html.jpg", []byte("<!doctype html><script>alert(1)</script>"), ""},
		{"svg.jpg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script/></svg>`), ""},
		{"wrong.png", real[0].data, ""},
		{"wrong.jpg", real[2].data, ""},
		{"photo.heic", forgedHEIC, ""},
		{"photo.tiff", []byte("II\x2a\x00"), ""},
		{"photo.dng", []byte("II\x2a\x00"), ""},
		{"photo.bin", real[0].data, ""},
		{"photo.svg", real[0].data, ""},
		{"still.mp4", forgedMP4, ""},
		{"wrong.mov", real[5].data, ""},
		{"wrong.mp4", real[6].data, ""},
		{"truncated.mp4", real[5].data[:12], ""},
		{"oversized.mp4", oversized, ""},
		{"empty.jpg", nil, ""},
	}
	f := newHistoryMediaFixture(t, samples)
	for i, sample := range samples {
		t.Run(sample.name, func(t *testing.T) {
			w := historyRequest(t, f.a, f.h, "GET", f.urls[i]+"&inline=1", nil)
			if w.Code != 415 || strings.HasPrefix(w.Header().Get("Content-Disposition"), "inline") {
				t.Fatal("unsafe/unsupported format served inline", w.Code, w.Header())
			}
			w = historyRequest(t, f.a, f.h, "GET", f.urls[i], nil)
			if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), sample.data) || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") || w.Header().Get("Content-Type") != "application/octet-stream" {
				t.Fatal("unsupported media lost attachment download", w.Code, w.Header())
			}
			assertHistoryMediaIdle(t, f)
		})
	}
}

func TestHistoryMediaQueryAuthAndSourceSafety(t *testing.T) {
	f := newHistoryMediaFixture(t, historyMediaSamples(t)[:1])
	url := f.urls[0]
	for _, suffix := range []string{"&inline=", "&inline", "&inline=0", "&inline=true", "&inline=2", "&inline=01", "&inline=1&inline=1", "&inline=1&inline=0", "&inline=1&unknown=1", "&inline=%ZZ"} {
		if w := historyRequest(t, f.a, f.h, "GET", url+suffix, nil); w.Code != 400 {
			t.Fatal(suffix, w.Code, w.Body)
		}
	}
	for _, suffix := range []string{"&inline=1", "&inline=0", "&inline=1&inline=1"} {
		if w := historyRequest(t, f.a, f.h, "GET", f.listURL+suffix, nil); w.Code != 400 {
			t.Fatal("list accepted inline", suffix, w.Code)
		}
	}
	for _, method := range []string{"HEAD", "POST"} {
		if w := historyRequest(t, f.a, f.h, method, url+"&inline=1", nil); w.Code != 405 || w.Header().Get("Allow") != "GET" {
			t.Fatal("method contract changed", method, w.Code)
		}
	}
	for _, bad := range []string{
		strings.Replace(url, "&revision="+f.revision, "", 1),
		strings.Replace(url, f.revision, "invalid", 1),
		strings.Replace(url, "file_id="+fmt.Sprintf("%040x", 1), "file_id=../Manifest.db", 1),
	} {
		if w := historyRequest(t, f.a, f.h, "GET", bad+"&inline=1", nil); w.Code != 400 {
			t.Fatal("unsafe media URL accepted", w.Code)
		}
	}
	stale := strings.Replace(url, f.revision, strings.Repeat("a", 64), 1)
	if w := historyRequest(t, f.a, f.h, "GET", stale+"&inline=1", nil); w.Code != 409 {
		t.Fatal("stale media revision accepted", w.Code)
	}
	for _, bad := range []string{strings.Replace(url, "udid=CONTROL", "udid=OTHER", 1), strings.Replace(url, fmt.Sprintf("%040x", 1), fmt.Sprintf("%040x", 2), 1)} {
		if w := historyRequest(t, f.a, f.h, "GET", bad+"&inline=1", nil); w.Code != 404 {
			t.Fatal("media identity escaped manifest", w.Code)
		}
	}
	f.a.authManager.enabled = true
	if w := historyRequest(t, f.a, f.h, "GET", url+"&inline=1", nil); w.Code != 401 {
		t.Fatal("inline route skipped authentication", w.Code)
	}
	f.a.authManager.enabled = false
	f.a.manifestRows = func(_ context.Context, _ string, _ func(backupManifestRow) error) error {
		return os.WriteFile(filepath.Join(f.directory, "Manifest.db"), []byte("SQLite format 3\x00changed during scan"), 0600)
	}
	if w := historyRequest(t, f.a, f.h, "GET", url+"&inline=1", nil); w.Code != 409 {
		t.Fatal("changed source was served inline", w.Code)
	}
	if err := os.WriteFile(filepath.Join(f.directory, "Manifest.plist"), []byte(`<plist><dict><key>IsEncrypted</key><true/></dict></plist>`), 0600); err != nil {
		t.Fatal(err)
	}
	revision, err := backupIndexSourceFingerprint(context.Background(), backupIndexSource{Directory: f.directory})
	if err != nil {
		t.Fatal(err)
	}
	f.a.manifestRows = func(_ context.Context, _ string, _ func(backupManifestRow) error) error {
		t.Error("encrypted manifest must never be scanned")
		return nil
	}
	url = strings.Replace(url, f.revision, revision, 1)
	if w := historyRequest(t, f.a, f.h, "GET", url+"&inline=1", nil); w.Code != 409 || !strings.Contains(w.Body.String(), "api.backup_index_encrypted") {
		t.Fatal("encrypted metadata accepted", w.Code, w.Body)
	}
	assertHistoryMediaIdle(t, f)
}

func TestHistoryMediaRejectsSymlink(t *testing.T) {
	samples := historyMediaSamples(t)[:1]
	f := newHistoryMediaFixture(t, samples)
	id := fmt.Sprintf("%040x", 1)
	file := filepath.Join(f.directory, id[:2], id)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.jpg")
	if err := os.WriteFile(outside, samples[0].data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, file); err != nil {
		t.Fatal(err)
	}
	if w := historyRequest(t, f.a, f.h, "GET", f.urls[0]+"&inline=1", nil); w.Code == 200 || bytes.Equal(w.Body.Bytes(), samples[0].data) {
		t.Fatal("inline source escaped via symlink", w.Code)
	}
	assertHistoryMediaIdle(t, f)
}

func waitHistoryMedia(t *testing.T, description string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("timeout: " + description)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestHistoryMediaQueuedRequestResumesWithoutEarlyLease(t *testing.T) {
	f := newHistoryMediaFixture(t, historyMediaSamples(t)[:1])
	service := f.a.historyService()
	var releases []func()
	defer func() {
		for _, release := range releases {
			if release != nil {
				release()
			}
		}
	}()
	for i := 0; i < historyMediaRunning; i++ {
		release, err := service.acquireFile(context.Background(), func() {}, true)
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, httptest.NewRequest("GET", f.urls[0]+"&inline=1", nil))
		done <- w
	}()
	waitHistoryMedia(t, "request queues behind running slots", func() bool {
		service.mu.Lock()
		defer service.mu.Unlock()
		return len(service.mediaRuns) == historyMediaRunning+1
	})
	if used, err := f.store.InUse(f.p.ID); used || err != nil {
		t.Fatal("queued preview acquired a source lease early", used, err)
	}
	releases[0]()
	releases[0] = nil
	waitHistoryMedia(t, "queued preview resumes when slot is released", func() bool { return len(done) == 1 })
	if w := <-done; w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatal("resumed preview failed", w.Code, w.Body)
	}
	for i := 1; i < len(releases); i++ {
		releases[i]()
		releases[i] = nil
	}
	assertHistoryMediaIdle(t, f)
}

func TestHistoryMediaBoundedQueueCancellationAndShutdown(t *testing.T) {
	f := newHistoryMediaFixture(t, historyMediaSamples(t)[:1])
	service := f.a.historyService()
	started, canceled := make(chan struct{}, 4), make(chan struct{}, 4)
	finish := make(chan struct{})
	defer func() {
		select {
		case <-finish:
		default:
			close(finish)
		}
	}()
	var scans atomic.Int32
	f.a.manifestRows = func(ctx context.Context, _ string, _ func(backupManifestRow) error) error {
		scans.Add(1)
		started <- struct{}{}
		<-ctx.Done()
		canceled <- struct{}{}
		<-finish
		return ctx.Err()
	}
	results := make(chan int, 37)
	start := func(ctx context.Context) {
		go func() {
			w := httptest.NewRecorder()
			f.h.ServeHTTP(w, httptest.NewRequest("GET", f.urls[0]+"&inline=1", nil).WithContext(ctx))
			results <- w.Code
		}()
	}
	count := func(want int) bool {
		service.mu.Lock()
		defer service.mu.Unlock()
		return len(service.mediaRuns) == want
	}
	for i := 0; i < 4; i++ {
		start(context.Background())
	}
	waitHistoryMedia(t, "four concurrent manifest scans", func() bool { return len(started) == 4 })
	queuedCtx, cancelQueued := context.WithCancel(context.Background())
	defer cancelQueued()
	start(queuedCtx)
	for i := 1; i < 32; i++ {
		start(context.Background())
	}
	waitHistoryMedia(t, "32 bounded waiters", func() bool { return count(36) })
	if w := historyRequest(t, f.a, f.h, "GET", f.urls[0]+"&inline=1", nil); w.Code != 409 || !strings.Contains(w.Body.String(), "api.busy") {
		t.Fatal("preview overflow not busy", w.Code, w.Body)
	}
	cancelQueued()
	waitHistoryMedia(t, "queued page-close cancellation", func() bool { return count(35) && len(results) == 1 })
	if status := <-results; status == 200 {
		t.Fatal("canceled waiter succeeded")
	}
	if len(service.mediaSlot) != 4 || scans.Load() != 4 {
		t.Fatal("canceled waiter consumed/released a running slot", scans.Load(), len(service.mediaSlot))
	}
	start(context.Background())
	waitHistoryMedia(t, "canceled queue position reused", func() bool { return count(36) })
	closed := make(chan struct{})
	go func() { f.a.closeHistoryHTTP(); close(closed) }()
	waitHistoryMedia(t, "shutdown cancels all running and waiting previews", func() bool { return len(canceled) == 4 && count(4) })
	select {
	case <-closed:
		t.Fatal("shutdown failed to wait for running scans")
	default:
	}
	close(finish)
	waitHistoryMedia(t, "shutdown joins every preview", func() bool {
		select {
		case <-closed:
			return len(results) == 36
		default:
			return false
		}
	})
	for i := 0; i < 36; i++ {
		if status := <-results; status == 200 {
			t.Fatal("shutdown request succeeded")
		}
	}
	if scans.Load() != 4 {
		t.Fatal("queued canceled request started a scan", scans.Load())
	}
	if w := historyRequest(t, f.a, f.h, "GET", f.urls[0]+"&inline=1", nil); w.Code != 503 {
		t.Fatal("closed service admitted preview", w.Code)
	}
	assertHistoryMediaIdle(t, f)
}

func TestHistoryMediaBlockedStreamsCancellationAndSlotIsolation(t *testing.T) {
	for _, shutdown := range []string{"history", "root"} {
		t.Run(shutdown, func(t *testing.T) {
			f := newHistoryMediaFixture(t, historyMediaSamples(t)[:1])
			root, cancelRoot := context.WithCancel(f.a.rootCtx)
			defer cancelRoot()
			f.a.rootCtx = root
			service := f.a.historyService()
			start := func(inline bool, ctx context.Context) <-chan any {
				w := &historyBlockedWriter{ResponseRecorder: httptest.NewRecorder(), started: make(chan struct{}), expired: make(chan struct{})}
				t.Cleanup(func() { w.expire.Do(func() { close(w.expired) }) })
				done := make(chan any, 1)
				url := f.urls[0]
				if inline {
					url += "&inline=1"
				}
				go func() {
					defer func() { done <- recover() }()
					f.h.ServeHTTP(w, httptest.NewRequest("GET", url, nil).WithContext(ctx))
				}()
				waitHistoryMedia(t, "stream reaches blocked client", func() bool {
					select {
					case <-w.started:
						return true
					default:
						return false
					}
				})
				return done
			}
			client, cancelClient := context.WithCancel(context.Background())
			defer cancelClient()
			first := start(true, client)
			var remaining []<-chan any
			for i := 1; i < 4; i++ {
				remaining = append(remaining, start(true, context.Background()))
			}
			// Attachments still have their own single slot even while all preview slots run.
			remaining = append(remaining, start(false, context.Background()))
			for _, url := range []string{f.listURL, f.urls[0]} {
				if w := historyRequest(t, f.a, f.h, "GET", url, nil); w.Code != 409 {
					t.Fatal("ordinary request lost single-slot semantics", w.Code)
				}
			}
			cancelClient()
			waitHistoryMedia(t, "client cancellation interrupts stream", func() bool { return len(first) == 1 })
			if value := <-first; value != http.ErrAbortHandler {
				t.Fatal("canceled stream not aborted", value)
			}
			if len(service.mediaSlot) != 3 || len(service.fileSlot) != 1 {
				t.Fatal("preview cancellation released the wrong slot")
			}
			if used, err := f.store.InUse(f.p.ID); err != nil || !used {
				t.Fatal("one canceled preview released other readers' leases", used, err)
			}
			if w := historyRequest(t, f.a, f.h, "GET", f.urls[0]+"&inline=1", nil); w.Code != 200 {
				t.Fatal("freed running preview slot not reusable", w.Code, w.Body)
			}
			closed := make(chan struct{})
			go func() {
				if shutdown == "root" {
					cancelRoot()
				} else {
					f.a.closeHistoryHTTP()
				}
				close(closed)
			}()
			for _, done := range remaining {
				waitHistoryMedia(t, "shutdown interrupts blocked stream", func() bool { return len(done) == 1 })
				if value := <-done; value != http.ErrAbortHandler {
					t.Fatal("shutdown stream not aborted", value)
				}
			}
			waitHistoryMedia(t, "shutdown returns", func() bool {
				select {
				case <-closed:
					return true
				default:
					return false
				}
			})
			assertHistoryMediaIdle(t, f)
		})
	}
}

func TestHistoryMediaCancellationJoinsDeadlineCallback(t *testing.T) {
	f := newHistoryMediaFixture(t, historyMediaSamples(t)[:1])
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &delayedDeadlineWriter{ResponseRecorder: httptest.NewRecorder(), cancel: cancel, started: make(chan struct{}), release: make(chan struct{})}
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		f.h.ServeHTTP(w, httptest.NewRequest("GET", f.urls[0]+"&inline=1", nil).WithContext(ctx))
	}()
	select {
	case <-w.started:
	case <-time.After(5 * time.Second):
		close(w.release)
		t.Fatal("no inline cancellation callback")
	}
	select {
	case <-done:
		close(w.release)
		t.Fatal("inline handler returned while callback still uses its writer")
	case <-time.After(30 * time.Millisecond):
		close(w.release)
	}
	waitHistoryMedia(t, "deadline callback joined", func() bool { return len(done) == 1 })
	if value := <-done; value != http.ErrAbortHandler {
		t.Fatal("canceled inline stream was not aborted", value)
	}
	assertHistoryMediaIdle(t, f)
}
