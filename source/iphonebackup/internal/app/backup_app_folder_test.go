package app

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const backupAppFolderTestID = "com.example.notes"

// Both existing fixtures put synthetic metadata and real hash-addressed payloads
// in t.TempDir. Manifest rows are injected; no SQLite/device/SSH command is used
// by these requests. The historical fixture's backup command is a local stub.
type backupAppFolderFixture struct {
	a                             *application
	h                             http.Handler
	directory, endpoint, revision string
	rows                          []backupManifestRow
	current                       *currentMediaFixture
	history                       *historyMediaFixture
}

func newBackupAppFolderFixture(t *testing.T, historical bool, samples []historyMediaSample) *backupAppFolderFixture {
	t.Helper()
	f := &backupAppFolderFixture{}
	var listURL string
	if historical {
		h := newHistoryMediaFixture(t, samples)
		f.a, f.h, f.directory, f.revision, f.history = h.a, h.h, h.directory, h.revision, &h
		listURL = h.listURL
	} else {
		c := newCurrentMediaFixture(t, samples)
		f.a, f.h, f.directory, f.revision, f.current = c.a, c.h, c.directory, c.revision, &c
		listURL = c.listURL
	}
	base, _, _ := strings.Cut(listURL, "?")
	f.endpoint = strings.TrimSuffix(base, "/files") + "/folder"
	for i, sample := range samples {
		f.rows = append(f.rows, backupAppFolderRow(i+1, "Documents/"+sample.name, 1))
	}
	f.a.manifestRows = checkRows(f.rows...)
	// Unexpected helper calls must fail locally rather than contact a device.
	f.a.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		return nil, fmt.Errorf("unexpected command during backup folder request")
	}
	return f
}

func backupAppFolderRow(id int, name string, flags int) backupManifestRow {
	return backupManifestRow{FileID: fmt.Sprintf("%040x", id), Domain: "AppDomain-" + backupAppFolderTestID, RelativePath: name, Flags: flags}
}

func (f *backupAppFolderFixture) query(dir string) url.Values {
	return url.Values{"udid": {"CONTROL"}, "revision": {f.revision}, "app": {backupAppFolderTestID}, "dir": {dir}}
}

func (f *backupAppFolderFixture) request(method, dir string) *http.Request {
	r := httptest.NewRequest(method, f.endpoint+"?"+f.query(dir).Encode(), nil)
	r.Header.Set(csrfHeader, f.a.csrfManager.Token())
	return r
}

func (f *backupAppFolderFixture) payload(index int) string {
	id := fmt.Sprintf("%040x", index+1)
	if index%2 == 0 {
		return filepath.Join(f.directory, id[:2], id)
	}
	return filepath.Join(f.directory, id)
}

func (f *backupAppFolderFixture) assertIdle(t *testing.T) {
	t.Helper()
	if f.history != nil {
		assertHistoryMediaIdle(t, *f.history)
	} else {
		assertCurrentMediaIdle(t, *f.current)
	}
}

func (f *backupAppFolderFixture) assertLease(t *testing.T) {
	t.Helper()
	if f.history != nil {
		if used, err := f.history.store.InUse(f.history.p.ID); err != nil || !used {
			t.Fatal("historical stream has no source lease", used, err)
		}
	} else {
		m := f.a.backupIndexManager()
		m.mu.Lock()
		readers := len(m.currentReads)
		m.mu.Unlock()
		if readers != 1 {
			t.Fatal("current stream has no exclusive source registration", readers)
		}
	}
}

func backupAppFolderInvoke(f *backupAppFolderFixture, w http.ResponseWriter, r *http.Request) (caught any) {
	defer func() { caught = recover() }()
	// Use actual current/point routing, not the private ZIP helper.
	f.h.ServeHTTP(w, r)
	return nil
}

func backupAppFolderRequireZIP(t *testing.T, w *httptest.ResponseRecorder, filename string, want map[string][]byte) {
	t.Helper()
	kind, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
	if w.Code != http.StatusOK || err != nil || kind != "attachment" || params["filename"] != filename ||
		w.Header().Get("Content-Type") != "application/zip" || w.Header().Get("Accept-Ranges") != "none" ||
		w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("invalid ZIP response", w.Code, w.Header(), err)
	}
	archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal("invalid ZIP", err)
	}
	if len(archive.File) != len(want) {
		t.Fatalf("ZIP has %d entries, want %d", len(archive.File), len(want))
	}
	seen := make(map[string]bool)
	for _, file := range archive.File {
		expected, ok := want[file.Name]
		if !ok || seen[file.Name] {
			t.Fatal("unexpected or duplicate ZIP member", file.Name)
		}
		seen[file.Name] = true
		if strings.HasSuffix(file.Name, "/") {
			if !file.FileInfo().IsDir() || file.Method != zip.Store || file.UncompressedSize64 != 0 {
				t.Fatal("empty/inferred directory not preserved", file.Name)
			}
		} else if !file.Mode().IsRegular() || file.Method != zip.Deflate || file.UncompressedSize64 != uint64(len(expected)) {
			t.Fatal("invalid file metadata", file.Name)
		}
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, readErr := io.ReadAll(reader)
		closeErr := reader.Close()
		if readErr != nil || closeErr != nil || !bytes.Equal(data, expected) {
			t.Fatal("decompressed content/CRC mismatch", file.Name, readErr, closeErr)
		}
	}
}

func backupAppFolderRequireInvalidZIP(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if _, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len())); err == nil {
		t.Fatal("failed request produced a ZIP with a valid central directory")
	}
}

func backupAppFolderRequireStatus(t *testing.T, f *backupAppFolderFixture, r *http.Request, status int) {
	t.Helper()
	w := httptest.NewRecorder()
	if caught := backupAppFolderInvoke(f, w, r); caught != nil || w.Code != status {
		t.Fatal(r.Method, r.URL, "status", w.Code, "want", status, "panic", caught, w.Body.String())
	}
	if w.Header().Get("Content-Disposition") != "" || w.Header().Get("Content-Type") == "application/zip" {
		t.Fatal("rejected request committed ZIP headers", w.Header())
	}
	if status == http.StatusMethodNotAllowed && w.Header().Get("Allow") != "GET" {
		t.Fatal("wrong allowed methods", w.Header())
	}
	backupAppFolderRequireInvalidZIP(t, w)
	f.assertIdle(t)
}

func TestBackupAppFolderRecursiveZIP(t *testing.T) {
	for _, historical := range []bool{false, true} {
		t.Run(fmt.Sprintf("historical=%t", historical), func(t *testing.T) {
			samples := []historyMediaSample{
				{name: "root.bin", data: []byte{0, 255, 13, 10}},
				{name: "目录/中文.txt", data: []byte("中文内容\nsecond line\x00")},
				{name: "目录/深层/payload.bin", data: bytes.Repeat([]byte{255, 0, 42}, 40000)},
				{name: "目录/zero", data: []byte{}},
				{name: "目录相邻/private.txt", data: []byte("adjacent subtree")},
			}
			for i := 0; i < 125; i++ {
				samples = append(samples, historyMediaSample{name: fmt.Sprintf("entry-%03d.txt", i), data: []byte(fmt.Sprintf("complete manifest entry %d\x00", i))})
			}
			included := len(samples)
			for i := 0; i < 6; i++ {
				samples = append(samples, historyMediaSample{name: fmt.Sprintf("excluded-%d.txt", i), data: []byte("must not cross app/domain/Documents boundary")})
			}
			f := newBackupAppFolderFixture(t, historical, samples)
			f.rows[included].RelativePath = "Documents-other/private.txt"
			f.rows[included+1].RelativePath = "Library/private.txt"
			for i, domain := range []string{"AppDomain-com.example.notes.other", "AppDomainPlugin-" + backupAppFolderTestID, "AppDomainGroup-" + backupAppFolderTestID, "CameraRollDomain"} {
				f.rows[included+2+i].Domain = domain
				f.rows[included+2+i].RelativePath = "Documents/root.bin"
			}
			// Child rows precede explicit parents; 深层 and Documents are inferred.
			for i, dir := range []string{"Documents/空目录", "Documents/目录/空子目录", "Documents/目录"} {
				f.rows = append(f.rows, backupAppFolderRow(10000+i, dir, 2))
			}
			f.a.manifestRows = checkRows(f.rows...)
			defer currentMediaUnchanged(t, f.directory)()
			for _, dir := range []string{"Documents", "Documents/目录", "Documents/目录/深层", "Documents/空目录", "Documents/目录/空子目录"} {
				t.Run(dir, func(t *testing.T) {
					top := path.Base(dir)
					if dir == "Documents" {
						top = backupAppFolderTestID + "-Documents"
					}
					want := map[string][]byte{top + "/": nil}
					for i, sample := range samples[:included] {
						name := "Documents/" + sample.name
						if !strings.HasPrefix(name, dir+"/") {
							continue
						}
						member := top + "/" + strings.TrimPrefix(name, dir+"/")
						want[member] = sample.data
						for parent := path.Dir(member); parent != "."; parent = path.Dir(parent) {
							want[parent+"/"] = nil
						}
						// Logical manifest paths are never created on disk.
						if _, err := os.Stat(f.payload(i)); err != nil {
							t.Fatal("missing synthetic hash payload", err)
						}
					}
					for _, empty := range []string{"Documents/空目录", "Documents/目录/空子目录"} {
						if strings.HasPrefix(empty, dir+"/") {
							want[top+"/"+strings.TrimPrefix(empty, dir+"/")+"/"] = nil
						}
					}
					w := httptest.NewRecorder()
					if caught := backupAppFolderInvoke(f, w, f.request("GET", dir)); caught != nil {
						t.Fatal("download panicked", caught)
					}
					backupAppFolderRequireZIP(t, w, top+".zip", want)
					f.assertIdle(t)
				})
			}
		})
	}
}

func TestBackupAppFolderEmptyAndMissing(t *testing.T) {
	for _, historical := range []bool{false, true} {
		t.Run(fmt.Sprintf("historical=%t", historical), func(t *testing.T) {
			f := newBackupAppFolderFixture(t, historical, nil)
			defer currentMediaUnchanged(t, f.directory)()
			backupAppFolderRequireStatus(t, f, f.request("GET", "Documents"), http.StatusNotFound)
			f.a.manifestRows = checkRows(backupAppFolderRow(1, "Documents", 2), backupAppFolderRow(2, "Documents/空目录", 2))
			backupAppFolderRequireStatus(t, f, f.request("GET", "Documents/不存在"), http.StatusNotFound)
			r := f.request("GET", "Documents")
			q := r.URL.Query()
			q.Set("app", "com.example.absent")
			r.URL.RawQuery = q.Encode()
			backupAppFolderRequireStatus(t, f, r, http.StatusNotFound)
			for _, dir := range []string{"Documents", "Documents/空目录"} {
				// A directory-only manifest must not attempt to open a fileID.
				f.a.manifestRows = checkRows(backupAppFolderRow(1, dir, 2))
				top := path.Base(dir)
				if dir == "Documents" {
					top = backupAppFolderTestID + "-Documents"
				}
				w := httptest.NewRecorder()
				if caught := backupAppFolderInvoke(f, w, f.request("GET", dir)); caught != nil {
					t.Fatal(caught)
				}
				backupAppFolderRequireZIP(t, w, top+".zip", map[string][]byte{top + "/": nil})
				f.assertIdle(t)
			}
		})
	}
}

func TestBackupAppFolderStrictRequests(t *testing.T) {
	for _, historical := range []bool{false, true} {
		t.Run(fmt.Sprintf("historical=%t", historical), func(t *testing.T) {
			f := newBackupAppFolderFixture(t, historical, []historyMediaSample{{name: "file", data: []byte("synthetic")}})
			defer currentMediaUnchanged(t, f.directory)()
			f.a.manifestRows = func(context.Context, string, func(backupManifestRow) error) error {
				t.Error("rejected request reached manifest scan")
				return nil
			}
			for _, method := range []string{"HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
				backupAppFolderRequireStatus(t, f, f.request(method, "Documents"), http.StatusMethodNotAllowed)
			}
			for _, dir := range []string{"", "/Documents", "Library", "Documents-other", "Documents/", "Documents//x", "Documents/./x", "Documents/../x", "Documents/a/../../x", "Documents/a\\b", "Documents/a\x00b", "Documents/a\x7fb", "Documents/\xff", "Documents/" + strings.Repeat("x", 1025)} {
				backupAppFolderRequireStatus(t, f, f.request("GET", dir), http.StatusBadRequest)
			}
			for _, key := range []string{"udid", "revision", "app", "dir"} {
				for _, mutation := range []string{"missing", "empty", "duplicate", "conflicting"} {
					r := f.request("GET", "Documents")
					q := r.URL.Query()
					switch mutation {
					case "missing":
						q.Del(key)
					case "empty":
						q.Set(key, "")
					case "duplicate":
						q.Add(key, q.Get(key))
					case "conflicting":
						q.Add(key, "different")
					}
					r.URL.RawQuery = q.Encode()
					backupAppFolderRequireStatus(t, f, r, http.StatusBadRequest)
				}
			}
			for _, suffix := range []string{"&unknown=1", "&offset=100", "&q=x", "&category=all", "&scope=apps", "&inline=1", "&cache=1", "&file_id=" + f.rows[0].FileID, "&path=Documents", "&dir=%ZZ", "&unknown=1&unknown=2"} {
				r := f.request("GET", "Documents")
				r.URL.RawQuery += suffix
				backupAppFolderRequireStatus(t, f, r, http.StatusBadRequest)
			}
			for _, invalid := range []struct{ key, value string }{
				{"udid", ".."}, {"app", "-bad"}, {"app", "com.example/other"}, {"app", "中文"},
				{"revision", "invalid"}, {"revision", strings.Repeat("A", 64)}, {"revision", strings.Repeat("0", 63)}, {"revision", strings.Repeat("0", 65)},
			} {
				r := f.request("GET", "Documents")
				q := r.URL.Query()
				q.Set(invalid.key, invalid.value)
				r.URL.RawQuery = q.Encode()
				backupAppFolderRequireStatus(t, f, r, http.StatusBadRequest)
			}
			for _, value := range []string{"bytes=0-1", "bytes=0-", "bytes=999999-", "bytes=0-1,3-4", "nonsense"} {
				r := f.request("GET", "Documents")
				r.Header.Set("Range", value)
				backupAppFolderRequireStatus(t, f, r, http.StatusRequestedRangeNotSatisfiable)
			}
			r := f.request("GET", "Documents")
			q := r.URL.Query()
			// Flip one hex digit rather than assuming a fixed stale digest differs.
			stale := "0" + f.revision[1:]
			if f.revision[0] == '0' {
				stale = "1" + f.revision[1:]
			}
			q.Set("revision", stale)
			r.URL.RawQuery = q.Encode()
			backupAppFolderRequireStatus(t, f, r, http.StatusConflict)
		})
	}
}

func TestBackupAppFolderRejectsCorruptManifest(t *testing.T) {
	for _, historical := range []bool{false, true} {
		t.Run(fmt.Sprintf("historical=%t", historical), func(t *testing.T) {
			f := newBackupAppFolderFixture(t, historical, []historyMediaSample{{name: "file", data: []byte("synthetic")}})
			defer currentMediaUnchanged(t, f.directory)()
			valid := f.rows[0]
			cases := map[string][]backupManifestRow{
				"duplicate-file":      {valid, valid},
				"duplicate-path":      {valid, backupAppFolderRow(2, valid.RelativePath, 1)},
				"duplicate-directory": {backupAppFolderRow(2, "Documents/empty", 2), backupAppFolderRow(3, "Documents/empty", 2)},
				"root-is-file":        {backupAppFolderRow(1, "Documents", 1)},
				"file-then-directory": {valid, backupAppFolderRow(2, valid.RelativePath, 2)},
				"directory-then-file": {backupAppFolderRow(2, valid.RelativePath, 2), valid},
				"file-then-child":     {valid, backupAppFolderRow(2, valid.RelativePath+"/child", 1)},
				"child-then-file":     {backupAppFolderRow(2, valid.RelativePath+"/child", 1), valid},
			}
			for _, flags := range []int{-1, 0, 3, 4} {
				cases[fmt.Sprintf("flags=%d", flags)] = []backupManifestRow{backupAppFolderRow(1, "Documents/file", flags)}
			}
			for i, name := range []string{"Documents/../outside", "Documents/./file", "Documents//file", "Documents/file/", "Documents/a\\b", "Documents/C:drive", "Documents/a\x00b", "Documents/a\x7fb", "Documents/\xff"} {
				for _, flags := range []int{1, 2} {
					cases[fmt.Sprintf("unsafe-path-%d-flags-%d", i, flags)] = []backupManifestRow{backupAppFolderRow(1, name, flags)}
				}
			}
			for i, id := range []string{"", "../Manifest.db", strings.Repeat("a", 39), strings.Repeat("a", 41), strings.Repeat("g", 40)} {
				row := valid
				row.FileID = id
				cases[fmt.Sprintf("unsafe-fileID-%d", i)] = []backupManifestRow{row}
			}
			for name, rows := range cases {
				t.Run(name, func(t *testing.T) {
					f.a.manifestRows = checkRows(rows...)
					backupAppFolderRequireStatus(t, f, f.request("GET", "Documents"), http.StatusServiceUnavailable)
				})
			}
		})
	}
}

// Incompressible data forces the ZIP writer to reach HTTP before source checks
// finish. Tiny/compressible payloads could defer all writes until archive.Close.
func backupAppFolderLargeSamples() []historyMediaSample {
	data := make([]byte, 256<<10)
	_, _ = rand.New(rand.NewSource(37)).Read(data)
	return []historyMediaSample{{name: "a.bin", data: data}, {name: "z.bin", data: []byte("last file")}}
}

type backupAppFolderHookWriter struct {
	*httptest.ResponseRecorder
	hook    func() error
	called  bool
	hookErr error
}

func (w *backupAppFolderHookWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(data)
	if n > 0 && err == nil && !w.called {
		w.called = true
		w.hookErr = w.hook()
		if w.hookErr != nil {
			return n, w.hookErr
		}
	}
	return n, err
}

func TestBackupAppFolderMissingOrNonregularPayloadAborts(t *testing.T) {
	for _, historical := range []bool{false, true} {
		for _, failure := range []string{"missing-first", "missing-last", "directory"} {
			t.Run(fmt.Sprintf("historical=%t/%s", historical, failure), func(t *testing.T) {
				f := newBackupAppFolderFixture(t, historical, backupAppFolderLargeSamples())
				index := 0
				if failure == "missing-last" {
					index = 1 // Flat fallback path, after a sharded file streamed.
				}
				name := f.payload(index)
				if err := os.Remove(name); err != nil {
					t.Fatal(err)
				}
				if failure == "directory" {
					if err := os.Mkdir(name, 0700); err != nil {
						t.Fatal(err)
					}
				}
				defer currentMediaUnchanged(t, f.directory)()
				w := httptest.NewRecorder()
				if caught := backupAppFolderInvoke(f, w, f.request("GET", "Documents")); caught != http.ErrAbortHandler {
					t.Fatal("unreadable payload did not abort", caught, w.Code)
				}
				backupAppFolderRequireInvalidZIP(t, w)
				if failure == "missing-last" && w.Body.Len() == 0 {
					t.Fatal("fixture failed to exercise a partially streamed ZIP")
				}
				f.assertIdle(t)
			})
		}
	}
}

func TestBackupAppFolderSymlinkAborts(t *testing.T) {
	for _, historical := range []bool{false, true} {
		for _, target := range []string{"payload", "shard", "flat"} {
			for _, contained := range []bool{false, true} {
				t.Run(fmt.Sprintf("historical=%t/%s/contained=%t", historical, target, contained), func(t *testing.T) {
					f := newBackupAppFolderFixture(t, historical, backupAppFolderLargeSamples())
					name := f.payload(0)
					if target == "shard" {
						name = filepath.Dir(name)
					} else if target == "flat" {
						name = f.payload(1)
					}
					destination := filepath.Join(t.TempDir(), "synthetic-target")
					linkTarget := destination
					if contained {
						destination = filepath.Join(filepath.Dir(name), "synthetic-target")
						linkTarget = "synthetic-target"
					}
					if err := os.Rename(name, destination); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(linkTarget, name); err != nil {
						if runtime.GOOS == "windows" {
							t.Skipf("Windows symlink unavailable: %v", err)
						}
						t.Fatal(err)
					}
					defer currentMediaUnchanged(t, f.directory)()
					defer currentMediaUnchanged(t, destination)()
					w := httptest.NewRecorder()
					if caught := backupAppFolderInvoke(f, w, f.request("GET", "Documents")); caught != http.ErrAbortHandler {
						t.Fatal("symlink payload did not abort", caught, w.Code)
					}
					backupAppFolderRequireInvalidZIP(t, w)
					f.assertIdle(t)
				})
			}
		}
	}
}

func TestBackupAppFolderCancellationReleasesLease(t *testing.T) {
	for _, historical := range []bool{false, true} {
		for _, stage := range []string{"before-request", "scan", "stream"} {
			t.Run(fmt.Sprintf("historical=%t/%s", historical, stage), func(t *testing.T) {
				f := newBackupAppFolderFixture(t, historical, backupAppFolderLargeSamples())
				defer currentMediaUnchanged(t, f.directory)()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				scanned := false
				f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
					scanned = true
					f.assertLease(t)
					if stage == "scan" {
						cancel()
						return ctx.Err()
					}
					return checkRows(f.rows...)(ctx, source, emit)
				}
				if stage == "before-request" {
					cancel()
				}
				w := &backupAppFolderHookWriter{ResponseRecorder: httptest.NewRecorder(), hook: func() error {
					if stage == "stream" {
						f.assertLease(t)
						cancel()
					}
					return nil
				}}
				caught := backupAppFolderInvoke(f, w, f.request("GET", "Documents").WithContext(ctx))
				if stage == "stream" {
					if caught != http.ErrAbortHandler || !w.called || w.Body.Len() == 0 {
						t.Fatal("mid-stream cancellation not exercised/aborted", caught, w.called, w.Body.Len())
					}
				} else if caught != nil || w.Code != http.StatusServiceUnavailable || w.called && w.Header().Get("Content-Type") == "application/zip" {
					t.Fatal("preflight cancellation committed ZIP", caught, w.Code, w.Header())
				}
				if scanned != (stage != "before-request") {
					t.Fatal("unexpected manifest scan", scanned, stage)
				}
				backupAppFolderRequireInvalidZIP(t, w.ResponseRecorder)
				f.assertIdle(t)
			})
		}
	}
}

func TestBackupAppFolderSourceChangesNeverCompleteZIP(t *testing.T) {
	for _, historical := range []bool{false, true} {
		for _, stage := range []string{"scan", "stream-manifest", "stream-truncate", "stream-grow", "stream-mtime"} {
			t.Run(fmt.Sprintf("historical=%t/%s", historical, stage), func(t *testing.T) {
				f := newBackupAppFolderFixture(t, historical, backupAppFolderLargeSamples())
				var unchangedAfterMutation func()
				mutate := func() error {
					f.assertLease(t)
					var err error
					switch stage {
					case "scan", "stream-manifest":
						err = os.WriteFile(filepath.Join(f.directory, "Manifest.db"), []byte("SQLite format 3\x00synthetic mutation after initial fingerprint"), 0600)
					case "stream-truncate":
						err = os.Truncate(f.payload(0), 1)
					case "stream-grow":
						err = os.Truncate(f.payload(0), (256<<10)+1)
					case "stream-mtime":
						var info os.FileInfo
						info, err = os.Stat(f.payload(0))
						if err == nil {
							changed := info.ModTime().Add(2 * time.Second)
							err = os.Chtimes(f.payload(0), changed, changed)
						}
					}
					if err == nil {
						// Deliberate test mutation is excluded; the handler stays read-only.
						unchangedAfterMutation = currentMediaUnchanged(t, f.directory)
					}
					return err
				}
				if stage == "scan" {
					var mutationErr error
					f.a.manifestRows = func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
						if err := checkRows(f.rows...)(ctx, source, emit); err != nil {
							return err
						}
						mutationErr = mutate()
						return mutationErr
					}
					backupAppFolderRequireStatus(t, f, f.request("GET", "Documents"), http.StatusConflict)
					if mutationErr != nil {
						t.Fatal("fixture mutation failed", mutationErr)
					}
				} else {
					w := &backupAppFolderHookWriter{ResponseRecorder: httptest.NewRecorder(), hook: mutate}
					caught := backupAppFolderInvoke(f, w, f.request("GET", "Documents"))
					if !w.called || w.hookErr != nil || w.Body.Len() == 0 || caught != http.ErrAbortHandler {
						t.Fatal("source mutation not exercised/aborted", caught, w.called, w.hookErr, w.Body.Len())
					}
					backupAppFolderRequireInvalidZIP(t, w.ResponseRecorder)
				}
				if unchangedAfterMutation == nil {
					t.Fatal("source mutation was never reached")
				}
				unchangedAfterMutation()
				f.assertIdle(t)
			})
		}
	}
}
