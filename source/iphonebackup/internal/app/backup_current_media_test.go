package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"iphonebackup/internal/backupstore"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// All sources are disposable synthetic backups. No device command is executed.
// Reuse history media encoders, manifest row injection, and deadline writers.
type currentMediaFixture struct {
	a                            *application
	h                            http.Handler
	directory, listURL, revision string
	urls                         []string
	rows                         []backupManifestRow
}

func newCurrentMediaFixture(t *testing.T, samples []historyMediaSample) currentMediaFixture {
	t.Helper()
	a := newBackupControlTestApp(t)
	delete(a.devices, "CONTROL") // A saved offline config must be sufficient.
	if err := a.recoverBackupStorage(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		a.closeBackupIndex()
		if err := a.backupStorage.close(); err != nil {
			t.Error(err)
		}
	})
	if err := a.initializeSecurity(); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(a.paths.BackupsRoot, "CONTROL")
	writeHistoryBackup(t, directory, "finished", "synthetic current backup")
	f := currentMediaFixture{a: a, h: a.setupRoutes(), directory: directory, listURL: "/api/backup-current/files?udid=CONTROL"}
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
		f.rows = append(f.rows, backupManifestRow{FileID: id, Domain: "CameraRollDomain", RelativePath: "Media/DCIM/" + sample.name, Flags: 1})
	}
	a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
		if source != filepath.Join(directory, "Manifest.db") {
			return fmt.Errorf("unexpected manifest source: %s", source)
		}
		return checkRows(f.rows...)(ctx, source, emit)
	}
	defer currentMediaUnchanged(t, a.paths.BackupsRoot)()
	page := currentMediaPage(t, f, f.listURL)
	f.revision = page.Revision
	for _, row := range f.rows {
		f.urls = append(f.urls, "/api/backup-current/file?udid=CONTROL&revision="+page.Revision+"&file_id="+row.FileID)
	}
	state, err := a.backupStorage.deviceState("CONTROL")
	if err != nil || state.EpochID != "" || a.configs["CONTROL"].History.Enabled || len(historyPoints(t, a)) != 0 {
		t.Fatal("fixture unexpectedly enrolled in history", state, err)
	}
	return f
}

func currentMediaPage(t *testing.T, f currentMediaFixture, url string) historyFilesReply {
	t.Helper()
	w := historyRequest(t, f.a, f.h, "GET", url, nil)
	var page historyFilesReply
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil {
		t.Fatal(w.Code, w.Body)
	}
	if page.PointID != "" || page.StoreID != "" || len(page.Revision) != 64 {
		t.Fatalf("current source identity: %+v", page)
	}
	for _, private := range []string{f.a.paths.BackupsRoot, f.directory, "ownership.key", "/objects/"} {
		if private != "" && strings.Contains(w.Body.String(), private) {
			t.Fatal("source path leaked", private)
		}
	}
	return page
}

// Compare names, inode identity, modes, mtimes, sizes and content; exclude atime,
// which a legitimate read can update. Includes directories to catch new files.
type currentMediaFileState struct {
	Mode           fs.FileMode
	Size           int64
	ModTime        time.Time
	Identity, Link string
	Digest         [32]byte
}

func currentMediaSnapshot(t *testing.T, root string) map[string]currentMediaFileState {
	t.Helper()
	result := map[string]currentMediaFileState{}
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(name)
		if err != nil {
			return err
		}
		state := currentMediaFileState{Mode: info.Mode(), Size: info.Size(), ModTime: info.ModTime(), Identity: indexFileIdentity(info)}
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			state.Digest = sha256.Sum256(data)
		} else if info.Mode()&os.ModeSymlink != 0 {
			state.Link, err = os.Readlink(name)
			if err != nil {
				return err
			}
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		result[rel] = state
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}
func currentMediaUnchanged(t *testing.T, root string) func() {
	t.Helper()
	before := currentMediaSnapshot(t, root)
	return func() {
		t.Helper()
		if !reflect.DeepEqual(before, currentMediaSnapshot(t, root)) {
			t.Error("requests changed the source tree", root)
		}
	}
}
func assertCurrentMediaIdle(t *testing.T, f currentMediaFixture) {
	t.Helper()
	service := f.a.historyService()
	service.mu.Lock()
	leaked := len(service.mediaRuns) != 0 || len(service.mediaSlot) != 0 || len(service.fileSlot) != 0 || service.fileCancel != nil || service.fileDone != nil
	service.mu.Unlock()
	m := f.a.backupIndexManager()
	m.mu.Lock()
	readers, writes := len(m.currentReads), len(m.writes)
	m.mu.Unlock()
	if leaked || readers != 0 || writes != 0 {
		t.Fatalf("registration leak: service=%v readers=%d writes=%d", leaked, readers, writes)
	}
}

func TestCurrentMediaNoHistoryInlineAttachmentAndRange(t *testing.T) {
	samples := historyMediaSamples(t)
	f := newCurrentMediaFixture(t, samples)
	defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
	page := currentMediaPage(t, f, f.listURL)
	if page.UDID != "CONTROL" || page.Total != len(samples) || len(page.Entries) != len(samples) || page.Offset != 0 || page.NextOffset != 0 {
		t.Fatalf("bad page: %+v", page)
	}
	for i, sample := range samples {
		t.Run(sample.name, func(t *testing.T) {
			for _, inline := range []bool{false, true} {
				for _, partial := range []bool{false, true} {
					url, contentType, disposition := f.urls[i], "application/octet-stream", "attachment"
					if inline {
						url += "&inline=1"
						contentType, disposition = sample.mime, "inline"
					}
					r := httptest.NewRequest("GET", url, nil)
					status, want := 200, sample.data
					if partial {
						r.Header.Set("Range", "bytes=2-9")
						status, want = 206, sample.data[2:10]
					}
					w := httptest.NewRecorder()
					f.h.ServeHTTP(w, r)
					kind, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
					if w.Code != status || !bytes.Equal(w.Body.Bytes(), want) || w.Header().Get("Content-Type") != contentType || err != nil || kind != disposition || params["filename"] != sample.name {
						t.Fatalf("inline=%v range=%v: %d %v", inline, partial, w.Code, w.Header())
					}
					if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("Accept-Ranges") != "bytes" {
						t.Fatal("missing safety/range headers", w.Header())
					}
					if partial && w.Header().Get("Content-Range") != fmt.Sprintf("bytes 2-9/%d", len(sample.data)) {
						t.Fatal("incorrect range", w.Header())
					}
				}
			}
		})
	}
	for _, rangeValue := range []string{"bytes=999999-", "bytes=10-2"} {
		r := httptest.NewRequest("GET", f.urls[0]+"&inline=1", nil)
		r.Header.Set("Range", rangeValue)
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		if w.Code != 416 {
			t.Fatal("invalid range accepted", rangeValue, w.Code)
		}
	}
	assertCurrentMediaIdle(t, f)
}

func TestCurrentMediaUnsupportedInlineKeepsAttachment(t *testing.T) {
	real := historyMediaSamples(t)
	samples := []historyMediaSample{
		{"spoof.jpg", []byte("<!doctype html><script>alert(1)</script>"), ""},
		{"mismatch.png", real[0].data, ""},
		{"photo.heic", []byte("synthetic unsupported HEIC fixture"), ""},
		{"photo.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), ""},
	}
	f := newCurrentMediaFixture(t, samples)
	defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
	for i, sample := range samples {
		t.Run(sample.name, func(t *testing.T) {
			if w := historyRequest(t, f.a, f.h, "GET", f.urls[i]+"&inline=1", nil); w.Code != 415 || strings.HasPrefix(w.Header().Get("Content-Disposition"), "inline") {
				t.Fatal("unsupported inline accepted", w.Code, w.Header())
			}
			if w := historyRequest(t, f.a, f.h, "GET", f.urls[i], nil); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), sample.data) || w.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") {
				t.Fatal("attachment unavailable", w.Code, w.Header())
			}
		})
	}
	assertCurrentMediaIdle(t, f)
}

func TestCurrentMediaPaginationAndFilters(t *testing.T) {
	f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
	defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
	var rows []backupManifestRow
	for i := 0; i < 125; i++ {
		rows = append(rows, backupManifestRow{FileID: fmt.Sprintf("%040x", i+1), Domain: "CameraRollDomain", RelativePath: fmt.Sprintf("Media/DCIM/%03d.JPG", i), Flags: 1})
	}
	rows = append(rows, backupManifestRow{FileID: strings.Repeat("b", 40), RelativePath: "directory", Flags: 2})
	f.a.manifestRows = checkRows(rows...)
	first := currentMediaPage(t, f, f.listURL)
	last := currentMediaPage(t, f, f.listURL+"&offset=100&revision="+first.Revision)
	if first.Total != 125 || len(first.Entries) != 100 || first.NextOffset != 100 || last.Total != 125 || len(last.Entries) != 25 || last.NextOffset != 0 || last.Entries[0].RelativePath != "Media/DCIM/100.JPG" {
		t.Fatalf("bad pagination: %+v %+v", first, last)
	}
	search := currentMediaPage(t, f, f.listURL+"&category=photos&q=123.jpg")
	if search.Total != 1 || search.Entries[0].Category != "photos" {
		t.Fatal("bad filtered page", search)
	}
	if empty := currentMediaPage(t, f, f.listURL+"&category=videos"); empty.Total != 0 || len(empty.Entries) != 0 {
		t.Fatal("nonempty videos", empty)
	}
	for _, category := range first.Categories {
		if (category.ID == "all" || category.ID == "photos") && category.Count != 125 {
			t.Fatal("wrong count", category)
		}
	}
	if w := historyRequest(t, f.a, f.h, "GET", f.listURL+"&offset=126", nil); w.Code != 400 {
		t.Fatal("offset beyond total", w.Code)
	}
	assertCurrentMediaIdle(t, f)
}

func TestCurrentMediaStrictQueryAuthAndMembership(t *testing.T) {
	f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
	defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
	for _, base := range []string{f.listURL, f.urls[0]} {
		for _, suffix := range []string{"&unknown=1", "&udid=CONTROL", "&revision=" + f.revision + "&revision=" + f.revision, "&q=%ZZ", "&path=/etc/passwd"} {
			if w := historyRequest(t, f.a, f.h, "GET", base+suffix, nil); w.Code != 400 {
				t.Error(base+suffix, w.Code, w.Body)
			}
		}
		for _, method := range []string{"HEAD", "POST", "PUT", "DELETE"} {
			if w := historyRequest(t, f.a, f.h, method, base, nil); w.Code != 405 || w.Header().Get("Allow") != "GET" {
				t.Error(method, w.Code, w.Header())
			}
		}
	}
	for _, suffix := range []string{"&inline=", "&inline", "&inline=0", "&inline=true", "&inline=2", "&inline=01", "&inline=1&inline=1", "&inline=1&inline=0", "&inline=%ZZ", "&offset=0", "&category=photos", "&file_id=" + f.rows[0].FileID} {
		if w := historyRequest(t, f.a, f.h, "GET", f.urls[0]+suffix, nil); w.Code != 400 {
			t.Error(suffix, w.Code, w.Body)
		}
	}
	for _, suffix := range []string{"&inline=1", "&inline=0", "&file_id=" + f.rows[0].FileID, "&category=invalid", "&offset=-1", "&offset=1000000001", "&offset=nan", "&q=" + strings.Repeat("x", 1025), "&q=%ff"} {
		if w := historyRequest(t, f.a, f.h, "GET", f.listURL+suffix, nil); w.Code != 400 {
			t.Error(suffix, w.Code, w.Body)
		}
	}
	for _, url := range []string{
		"/api/backup-current/files", "/api/backup-current/files?udid=..",
		strings.Replace(f.urls[0], "&revision="+f.revision, "", 1),
		strings.Replace(f.urls[0], f.revision, "invalid", 1),
		strings.Replace(f.urls[0], f.revision, strings.Repeat("A", 64), 1),
		strings.Replace(f.urls[0], f.rows[0].FileID, "../Manifest.db", 1),
		strings.Replace(f.urls[0], f.rows[0].FileID, strings.Repeat("A", 40), 1),
	} {
		if w := historyRequest(t, f.a, f.h, "GET", url, nil); w.Code != 400 {
			t.Error(url, w.Code)
		}
	}
	for _, action := range []string{"", "file/", "files/", "files/extra", "export", "review", "delete"} {
		if w := historyRequest(t, f.a, f.h, "GET", "/api/backup-current/"+action+"?udid=CONTROL", nil); w.Code != 404 {
			t.Error(action, w.Code)
		}
	}
	for _, url := range []string{f.listURL + "&revision=" + strings.Repeat("a", 64), strings.Replace(f.urls[0], f.revision, strings.Repeat("a", 64), 1)} {
		if w := historyRequest(t, f.a, f.h, "GET", url, nil); w.Code != 409 {
			t.Error("stale revision", w.Code)
		}
	}
	missing := strings.Replace(f.urls[0], f.rows[0].FileID, fmt.Sprintf("%040x", 99), 1)
	if w := historyRequest(t, f.a, f.h, "GET", missing+"&inline=1", nil); w.Code != 404 {
		t.Fatal("nonmember served", w.Code)
	}
	f.a.manifestRows = checkRows(f.rows[0], f.rows[0])
	if w := historyRequest(t, f.a, f.h, "GET", f.urls[0]+"&inline=1", nil); w.Code != 503 {
		t.Fatal("ambiguous fileID accepted", w.Code)
	}
	f.a.manifestRows = checkRows(f.rows...)
	f.a.authManager.enabled = true
	defer func() { f.a.authManager.enabled = false }()
	token, err := f.a.authManager.createSession(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{f.listURL, f.urls[0], f.urls[0] + "&inline=1"} {
		if w := historyRequest(t, f.a, f.h, "GET", url, nil); w.Code != 401 {
			t.Fatal("unauthenticated route", w.Code)
		}
		r := httptest.NewRequest("GET", url, nil)
		r.AddCookie(&http.Cookie{Name: authSessionCookieName, Value: token})
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal("valid session rejected", w.Code, w.Body)
		}
	}
	assertCurrentMediaIdle(t, f)
}

func TestCurrentMediaEncryptedOrUnknownEncryptionRejected(t *testing.T) {
	for _, value := range []string{"<true/>", "<string>false</string>", ""} {
		t.Run(value, func(t *testing.T) {
			f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
			metadata := "<plist><dict>"
			if value != "" {
				metadata += "<key>IsEncrypted</key>" + value
			}
			metadata += "</dict></plist>"
			if err := os.WriteFile(filepath.Join(f.directory, "Manifest.plist"), []byte(metadata), 0600); err != nil {
				t.Fatal(err)
			}
			revision, err := backupIndexSourceFingerprint(context.Background(), backupIndexSource{Directory: f.directory})
			if err != nil {
				t.Fatal(err)
			}
			f.a.manifestRows = func(context.Context, string, func(backupManifestRow) error) error {
				t.Error("encrypted/unknown manifest scanned")
				return nil
			}
			defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
			for _, url := range []string{f.listURL, strings.Replace(f.urls[0], f.revision, revision, 1), strings.Replace(f.urls[0], f.revision, revision, 1) + "&inline=1"} {
				if w := historyRequest(t, f.a, f.h, "GET", url, nil); w.Code != 409 || !strings.Contains(w.Body.String(), "api.backup_index_encrypted") {
					t.Fatal(w.Code, w.Body)
				}
			}
			assertCurrentMediaIdle(t, f)
		})
	}
}

func TestCurrentMediaRejectsSymlinks(t *testing.T) {
	for _, target := range []string{"payload", "shard", "Manifest.db", "Manifest.plist", "device"} {
		t.Run(target, func(t *testing.T) {
			f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
			name := filepath.Join(f.directory, target)
			switch target {
			case "payload":
				name = filepath.Join(f.directory, "00", f.rows[0].FileID)
			case "shard":
				name = filepath.Join(f.directory, "00")
			case "device":
				name = f.directory
			}
			outside := filepath.Join(t.TempDir(), "outside")
			if err := os.Rename(name, outside); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, name); err != nil {
				t.Fatal(err)
			}
			defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
			defer currentMediaUnchanged(t, outside)()
			for _, url := range []string{f.urls[0], f.urls[0] + "&inline=1"} {
				w := historyRequest(t, f.a, f.h, "GET", url, nil)
				if w.Code != 503 || bytes.Equal(w.Body.Bytes(), historyMediaSamples(t)[0].data) {
					t.Fatal("symlink not rejected", w.Code, w.Body)
				}
			}
			if target != "payload" && target != "shard" {
				if w := historyRequest(t, f.a, f.h, "GET", f.listURL, nil); w.Code != 503 {
					t.Fatal("symlink list admitted", w.Code)
				}
			}
			assertCurrentMediaIdle(t, f)
		})
	}
}

func TestCurrentMediaRejectsContainedShardSymlink(t *testing.T) {
	for _, target := range []string{"shard", "payload"} {
		t.Run(target, func(t *testing.T) {
			f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
			linked := filepath.Join(f.directory, "00")
			if target == "payload" {
				linked = filepath.Join(linked, f.rows[0].FileID)
			}
			inside := filepath.Join(filepath.Dir(linked), "inside")
			if err := os.Rename(linked, inside); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("inside", linked); err != nil {
				t.Fatal(err)
			}
			defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
			for _, suffix := range []string{"", "&inline=1"} {
				w := historyRequest(t, f.a, f.h, "GET", f.urls[0]+suffix, nil)
				if w.Code != http.StatusServiceUnavailable {
					t.Errorf("contained symlink accepted: target=%s inline=%v status=%d body_bytes=%d", target, suffix != "", w.Code, w.Body.Len())
				}
			}
			assertCurrentMediaIdle(t, f)
		})
	}
}

func TestCurrentMediaConfiguredRootAndDeviceOnly(t *testing.T) {
	for _, mode := range []string{"device-only", "custom-root", "no-storage-manager"} {
		t.Run(mode, func(t *testing.T) {
			f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
			switch mode {
			case "device-only":
				delete(f.a.configs, "CONTROL")
				f.a.devices["CONTROL"] = &device{UDID: "CONTROL", Name: "Offline synthetic device"}
			case "custom-root":
				root := t.TempDir()
				f.directory = filepath.Join(root, "CONTROL")
				writeHistoryBackup(t, f.directory, "finished", "custom current backup")
				if err := os.WriteFile(filepath.Join(f.directory, f.rows[0].FileID), historyMediaSamples(t)[0].data, 0600); err != nil {
					t.Fatal(err)
				}
				f.a.configs["CONTROL"].BackupDirectory = root
			case "no-storage-manager":
				storage := f.a.backupStorage
				f.a.backupStorage = nil
				defer func() { f.a.backupStorage = storage }()
			}
			defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
			defer currentMediaUnchanged(t, f.directory)()
			f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
				if source != filepath.Join(f.directory, "Manifest.db") {
					return fmt.Errorf("wrong current source: %s", source)
				}
				return checkRows(f.rows...)(ctx, source, emit)
			}
			page := currentMediaPage(t, f, f.listURL)
			url := strings.Replace(f.urls[0], f.revision, page.Revision, 1)
			if w := historyRequest(t, f.a, f.h, "GET", url+"&inline=1", nil); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), historyMediaSamples(t)[0].data) {
				t.Fatal("source selection failed", w.Code, w.Body)
			}
			assertCurrentMediaIdle(t, f)
		})
	}
}

func TestCurrentMediaSourceFingerprintChangesRejected(t *testing.T) {
	for _, download := range []bool{false, true} {
		t.Run(fmt.Sprint(download), func(t *testing.T) {
			f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
			f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
				if err := checkRows(f.rows...)(ctx, source, emit); err != nil {
					return err
				}
				return os.WriteFile(filepath.Join(f.directory, "Manifest.db"), []byte("SQLite format 3\x00synthetic external mutation during scan"), 0600)
			}
			url := f.listURL
			if download {
				url = f.urls[0] + "&inline=1"
			}
			if w := historyRequest(t, f.a, f.h, "GET", url, nil); w.Code != 409 {
				t.Fatal("changed source served", w.Code, w.Body)
			}
			assertCurrentMediaIdle(t, f)
		})
	}
}

func TestCurrentMediaUnknownDeviceDoesNotOpenSource(t *testing.T) {
	f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
	unknown := filepath.Join(f.a.paths.BackupsRoot, "UNKNOWN")
	writeHistoryBackup(t, unknown, "finished", "not a registered device")
	defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
	fd, err := syscall.InotifyInit1(syscall.IN_NONBLOCK | syscall.IN_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	for _, name := range []string{f.a.paths.BackupsRoot, unknown, filepath.Join(unknown, "Manifest.db"), filepath.Join(unknown, "Manifest.plist")} {
		if _, err := syscall.InotifyAddWatch(fd, name, syscall.IN_OPEN|syscall.IN_ACCESS); err != nil {
			t.Fatal(err)
		}
	}
	f.a.manifestRows = func(context.Context, string, func(backupManifestRow) error) error {
		t.Error("unknown device scanned")
		return nil
	}
	for _, url := range []string{f.listURL, f.urls[0], f.urls[0] + "&inline=1"} {
		if w := historyRequest(t, f.a, f.h, "GET", strings.Replace(url, "CONTROL", "UNKNOWN", 1), nil); w.Code != 404 {
			t.Fatal("unknown device", w.Code, w.Body)
		}
	}
	var events [4096]byte
	if n, err := syscall.Read(fd, events[:]); n > 0 || !errors.Is(err, syscall.EAGAIN) {
		t.Fatal("unknown device opened/read backup paths", n, err)
	}
	assertCurrentMediaIdle(t, f)
}

func TestCurrentMediaBusyWriteAndCheckRejectBeforeScan(t *testing.T) {
	for _, kind := range []string{"backup", "check", "write-lease"} {
		t.Run(kind, func(t *testing.T) {
			f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
			defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
			switch kind {
			case "backup":
				f.a.backupInProgress["CONTROL"] = true
			case "check":
				f.a.checkInProgress["CONTROL"] = true
			case "write-lease":
				if f.a.beginBackupIndexWrite("CONTROL", "", false) == nil {
					t.Fatal("no write lease")
				}
			}
			f.a.manifestRows = func(context.Context, string, func(backupManifestRow) error) error {
				t.Error("busy source scanned")
				return nil
			}
			for _, url := range []string{f.listURL, f.urls[0], f.urls[0] + "&inline=1"} {
				if w := historyRequest(t, f.a, f.h, "GET", url, nil); w.Code != 409 || !strings.Contains(w.Body.String(), "api.busy") {
					t.Fatal(w.Code, w.Body)
				}
			}
			delete(f.a.backupInProgress, "CONTROL")
			delete(f.a.checkInProgress, "CONTROL")
			f.a.finishBackupIndexWrite("CONTROL", false, false)
			f.a.manifestRows = checkRows(f.rows...)
			if w := historyRequest(t, f.a, f.h, "GET", f.urls[0]+"&inline=1", nil); w.Code != 200 {
				t.Fatal("read did not resume", w.Code)
			}
			assertCurrentMediaIdle(t, f)
		})
	}
}

// Hold a canceled socket write until explicitly released, proving that writers
// and shutdown join the full handler rather than merely firing cancellation.
type currentMediaGatedWriter struct {
	*historyBlockedWriter
	gate chan struct{}
	once sync.Once
}

func (w *currentMediaGatedWriter) Write([]byte) (int, error) {
	w.start.Do(func() { close(w.started) })
	<-w.expired
	<-w.gate
	return 0, os.ErrDeadlineExceeded
}
func (w *currentMediaGatedWriter) unblock() { w.once.Do(func() { close(w.gate) }) }
func startCurrentMediaStream(t *testing.T, f currentMediaFixture, url string, ctx context.Context) (*currentMediaGatedWriter, <-chan any) {
	t.Helper()
	w := &currentMediaGatedWriter{historyBlockedWriter: &historyBlockedWriter{ResponseRecorder: httptest.NewRecorder(), started: make(chan struct{}), expired: make(chan struct{})}, gate: make(chan struct{})}
	done := make(chan any, 1)
	t.Cleanup(func() { w.expire.Do(func() { close(w.expired) }); w.unblock() })
	go func() {
		defer func() { done <- recover() }()
		f.h.ServeHTTP(w, httptest.NewRequest("GET", url, nil).WithContext(ctx))
	}()
	waitHistoryMedia(t, "current stream reaches client", func() bool { return currentMediaClosed(w.started) })
	return w, done
}
func currentMediaClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
func currentMediaAborted(t *testing.T, done <-chan any) {
	t.Helper()
	select {
	case value := <-done:
		if value != http.ErrAbortHandler {
			t.Fatal("stream not aborted", value)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not finish")
	}
}
func addCurrentMediaOtherDevice(t *testing.T, f currentMediaFixture) string {
	t.Helper()
	dir := filepath.Join(f.a.paths.BackupsRoot, "OTHER")
	writeHistoryBackup(t, dir, "finished", "other device synthetic backup")
	if err := os.WriteFile(filepath.Join(dir, f.rows[0].FileID), historyMediaSamples(t)[0].data, 0600); err != nil {
		t.Fatal(err)
	}
	f.a.configs["OTHER"] = f.a.defaultBackupConfig("OTHER", "Other offline device")
	f.a.manifestRows = checkRows(f.rows...)
	page := currentMediaPage(t, f, "/api/backup-current/files?udid=OTHER")
	return "/api/backup-current/file?udid=OTHER&file_id=" + f.rows[0].FileID + "&revision=" + page.Revision + "&inline=1"
}

func TestCurrentMediaWriteCancelsAndWaitsOnlySameDevice(t *testing.T) {
	for _, inline := range []bool{true, false} {
		t.Run(fmt.Sprint(inline), func(t *testing.T) {
			f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
			otherURL := addCurrentMediaOtherDevice(t, f)
			defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
			otherCtx, cancelOther := context.WithCancel(context.Background())
			defer cancelOther()
			other, otherDone := startCurrentMediaStream(t, f, otherURL, otherCtx)
			url := f.urls[0]
			if inline {
				url += "&inline=1"
			}
			w, done := startCurrentMediaStream(t, f, url, context.Background())
			f.a.mu.Lock()
			f.a.backupInProgress["CONTROL"] = true
			f.a.mu.Unlock()
			admitted := make(chan *backupIndexWrite, 1)
			go func() { admitted <- f.a.beginBackupIndexWrite("CONTROL", "", false) }()
			waitHistoryMedia(t, "write cancels current stream", func() bool { return currentMediaClosed(w.expired) })
			select {
			case <-admitted:
				t.Fatal("write admitted before stream released")
			case <-time.After(30 * time.Millisecond):
			}
			if currentMediaClosed(other.expired) {
				t.Fatal("write canceled another device")
			}
			if response := historyRequest(t, f.a, f.h, "GET", f.urls[0]+"&inline=1", nil); response.Code != 409 {
				t.Fatal("new reader during write", response.Code)
			}
			if response := historyRequest(t, f.a, f.h, "GET", otherURL, nil); response.Code != 200 {
				t.Fatal("other device blocked", response.Code, response.Body)
			}
			w.unblock()
			currentMediaAborted(t, done)
			select {
			case lease := <-admitted:
				if lease == nil {
					t.Fatal("missing write lease")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("write did not resume")
			}
			m := f.a.backupIndexManager()
			m.mu.Lock()
			readers := len(m.currentReads)
			m.mu.Unlock()
			if readers != 1 {
				t.Fatal("wrong readers after write admission", readers)
			}
			f.a.mu.Lock()
			delete(f.a.backupInProgress, "CONTROL")
			f.a.mu.Unlock()
			f.a.finishBackupIndexWrite("CONTROL", false, false)
			cancelOther()
			other.unblock()
			currentMediaAborted(t, otherDone)
			if response := historyRequest(t, f.a, f.h, "GET", f.urls[0]+"&inline=1", nil); response.Code != 200 {
				t.Fatal("post-write read failed", response.Code)
			}
			assertCurrentMediaIdle(t, f)
		})
	}
}

func TestCurrentMediaConfigAndRemovalInvalidateStreams(t *testing.T) {
	for _, action := range []string{"invalidate", "save-config", "remove-device"} {
		t.Run(action, func(t *testing.T) {
			f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
			otherURL := addCurrentMediaOtherDevice(t, f)
			newRoot := t.TempDir()
			f.a.runtimeConfig.ShareConfigFile = filepath.Join(t.TempDir(), "smb.conf")
			shares := fmt.Sprintf("[source]\npath = %s\n[destination]\npath = %s\n", f.a.paths.BackupsRoot, newRoot)
			if err := os.WriteFile(f.a.runtimeConfig.ShareConfigFile, []byte(shares), 0600); err != nil {
				t.Fatal(err)
			}
			f.a.configStore.rootsProvider = f.a.backupDirectoryRoots
			defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
			otherCtx, cancelOther := context.WithCancel(context.Background())
			defer cancelOther()
			other, otherDone := startCurrentMediaStream(t, f, otherURL, otherCtx)
			w, done := startCurrentMediaStream(t, f, f.urls[0]+"&inline=1", context.Background())
			w.unblock()
			switch action {
			case "invalidate":
				f.a.invalidateBackupIndexDevice("CONTROL")
			case "save-config":
				response := historyRequest(t, f.a, f.h, "POST", "/api/save-config/CONTROL", map[string]any{"backup_directory": newRoot})
				if response.Code != 200 {
					t.Fatal("config update failed", response.Code, response.Body)
				}
				if f.a.configs["CONTROL"].BackupDirectory != newRoot {
					t.Fatal("config not changed")
				}
				entries, err := os.ReadDir(newRoot)
				if err != nil || len(entries) != 1 || entries[0].Name() != portableConfigName("CONTROL") {
					t.Fatal("unexpected destination changes", entries, err)
				}
				data, err := os.ReadFile(filepath.Join(newRoot, portableConfigName("CONTROL")))
				var portable portableDeviceConfig
				if err != nil || json.Unmarshal(data, &portable) != nil || !reflect.DeepEqual(portable, portableConfigSnapshot(*f.a.configs["CONTROL"])) {
					t.Fatal("portable config not synchronized", err)
				}
			case "remove-device":
				if _, err := f.a.removeDevice("CONTROL"); err != nil {
					t.Fatal(err)
				}
			}
			currentMediaAborted(t, done)
			if currentMediaClosed(other.expired) {
				t.Fatal("unrelated stream canceled")
			}
			if response := historyRequest(t, f.a, f.h, "GET", otherURL, nil); response.Code != 200 {
				t.Fatal("other device unavailable", response.Code)
			}
			if action != "invalidate" {
				if response := historyRequest(t, f.a, f.h, "GET", f.urls[0]+"&inline=1", nil); response.Code == 200 {
					t.Fatal("stale source still served")
				}
			}
			cancelOther()
			other.unblock()
			currentMediaAborted(t, otherDone)
			assertCurrentMediaIdle(t, f)
		})
	}
}

func TestCurrentMediaCoordinatorAndApplicationCloseJoinStreams(t *testing.T) {
	for _, action := range []string{"coordinator", "application"} {
		t.Run(action, func(t *testing.T) {
			f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
			defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
			descriptors, err := os.ReadDir("/proc/self/fd")
			if err != nil {
				t.Fatal(err)
			}
			w, done := startCurrentMediaStream(t, f, f.urls[0]+"&inline=1", context.Background())
			closed := make(chan struct{})
			go func() {
				if action == "coordinator" {
					f.a.backupIndexManager().close()
				} else {
					f.a.closeBackupIndex()
				}
				close(closed)
			}()
			waitHistoryMedia(t, "shutdown cancels current stream", func() bool { return currentMediaClosed(w.expired) })
			select {
			case <-closed:
				t.Fatal("close returned before handler joined")
			case <-time.After(30 * time.Millisecond):
			}
			w.unblock()
			currentMediaAborted(t, done)
			waitHistoryMedia(t, "close joins current stream", func() bool { return currentMediaClosed(closed) })
			for _, url := range []string{f.listURL, f.urls[0] + "&inline=1"} {
				if response := historyRequest(t, f.a, f.h, "GET", url, nil); response.Code != 503 {
					t.Fatal("closed coordinator admitted request", response.Code)
				}
			}
			after, err := os.ReadDir("/proc/self/fd")
			if err != nil || len(after) != len(descriptors) {
				t.Fatalf("stream/shutdown descriptor leak: before=%d after=%d error=%v", len(descriptors), len(after), err)
			}
			assertCurrentMediaIdle(t, f)
		})
	}
}

func TestCurrentMediaQueuedRequestResumesWithoutEarlyReader(t *testing.T) {
	f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
	defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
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
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, httptest.NewRequest("GET", f.urls[0]+"&inline=1", nil).WithContext(ctx))
		done <- w
	}()
	waitHistoryMedia(t, "current request queued", func() bool {
		service.mu.Lock()
		defer service.mu.Unlock()
		return len(service.mediaRuns) == historyMediaRunning+1
	})
	m := f.a.backupIndexManager()
	m.mu.Lock()
	readers := len(m.currentReads)
	m.mu.Unlock()
	if readers != 0 {
		t.Fatal("queued request touched current source", readers)
	}
	releases[0]()
	releases[0] = nil
	select {
	case w := <-done:
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), historyMediaSamples(t)[0].data) {
			t.Fatal("queued request failed to resume", w.Code, w.Body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queued request never resumed")
	}
	for i := 1; i < len(releases); i++ {
		releases[i]()
		releases[i] = nil
	}
	assertCurrentMediaIdle(t, f)
}

func TestCurrentMediaBoundedQueueCancellationAndShutdown(t *testing.T) {
	f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
	defer currentMediaUnchanged(t, f.a.paths.BackupsRoot)()
	service := f.a.historyService()
	started, canceled := make(chan struct{}, 4), make(chan struct{}, 4)
	finish := make(chan struct{})
	var finishOnce sync.Once
	defer finishOnce.Do(func() { close(finish) })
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
	count := func(n int) bool { service.mu.Lock(); defer service.mu.Unlock(); return len(service.mediaRuns) == n }
	for i := 0; i < 4; i++ {
		start(context.Background())
	}
	waitHistoryMedia(t, "four running current scans", func() bool { return len(started) == 4 })
	queued, cancelQueued := context.WithCancel(context.Background())
	defer cancelQueued()
	start(queued)
	for i := 1; i < 32; i++ {
		start(context.Background())
	}
	waitHistoryMedia(t, "32 current waiters", func() bool { return count(36) })
	m := f.a.backupIndexManager()
	m.mu.Lock()
	readers := len(m.currentReads)
	m.mu.Unlock()
	if readers != 4 {
		t.Fatal("queued request registered a source reader", readers)
	}
	if response := historyRequest(t, f.a, f.h, "GET", f.urls[0]+"&inline=1", nil); response.Code != 409 || !strings.Contains(response.Body.String(), "api.busy") {
		t.Fatal("queue overflow", response.Code)
	}
	cancelQueued()
	waitHistoryMedia(t, "queued client cancellation", func() bool { return count(35) && len(results) == 1 })
	if status := <-results; status == 200 {
		t.Fatal("canceled waiter succeeded")
	}
	start(context.Background())
	waitHistoryMedia(t, "queue slot reusable", func() bool { return count(36) })
	closed := make(chan struct{})
	go func() { f.a.closeBackupIndex(); close(closed) }()
	waitHistoryMedia(t, "shutdown cancels running and queued readers", func() bool { return len(canceled) == 4 && count(4) })
	if currentMediaClosed(closed) {
		t.Fatal("close did not wait for scans")
	}
	finishOnce.Do(func() { close(finish) })
	waitHistoryMedia(t, "all current handlers joined", func() bool { return currentMediaClosed(closed) && len(results) == 36 })
	for i := 0; i < 36; i++ {
		if status := <-results; status == 200 {
			t.Fatal("shutdown reader succeeded")
		}
	}
	if scans.Load() != 4 {
		t.Fatal("queued reader scanned after cancellation", scans.Load())
	}
	assertCurrentMediaIdle(t, f)
}

func TestCurrentMediaManagedSourceLeaseHeldThroughStream(t *testing.T) {
	// Reuse the historical fixture after it has quiesced all index workers;
	// reopen only its in-memory test services so the current route can be tested.
	history := newHistoryMediaFixture(t, historyMediaSamples(t)[:1])
	history.a.mu.Lock()
	history.a.backupIndex = nil
	history.a.backupIndexClosed = false
	history.a.historyHTTP = nil
	history.a.mu.Unlock()
	f := currentMediaFixture{a: history.a, h: history.h, directory: history.directory, listURL: "/api/backup-current/files?udid=CONTROL"}
	defer currentMediaUnchanged(t, history.directory)()
	page := currentMediaPage(t, f, f.listURL)
	if page.Total != 1 || page.Revision != history.revision {
		t.Fatal("current route did not select managed source", page)
	}
	url := "/api/backup-current/file?udid=CONTROL&revision=" + page.Revision + "&file_id=" + fmt.Sprintf("%040x", 1) + "&inline=1"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, done := startCurrentMediaStream(t, f, url, ctx)
	if used, err := history.store.InUse(history.p.ID); err != nil || !used {
		t.Fatal("current stream failed to pin managed source", used, err)
	}
	catalog, err := history.store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := history.store.Delete(context.Background(), history.p.ID, catalog.Revision); !errors.Is(err, backupstore.ErrBusy) {
		t.Fatal("managed source not protected", err)
	}
	cancel()
	waitHistoryMedia(t, "managed stream canceled", func() bool { return currentMediaClosed(w.expired) })
	if used, err := history.store.InUse(history.p.ID); err != nil || !used {
		t.Fatal("lease released before handler ended", used, err)
	}
	w.unblock()
	currentMediaAborted(t, done)
	if used, err := history.store.InUse(history.p.ID); err != nil || used {
		t.Fatal("managed lease leaked", used, err)
	}
	assertCurrentMediaIdle(t, f)
}
