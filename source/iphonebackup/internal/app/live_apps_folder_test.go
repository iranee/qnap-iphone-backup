package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strconv"
	"strings"
	"testing"
	"time"
)

const liveAppsFolderTestModified = "2026-11-30T01:00:00.123456789Z"

type liveAppsFolderFixture struct {
	*liveAppsFixture
	tree  map[string][]liveAppsItem
	files map[string][]byte
}

func liveAppsFolderTestItem(name, kind string, size int64) liveAppsItem {
	return liveAppsItem{Path: name, Name: path.Base(name), Kind: kind, Size: size, Modified: liveAppsFolderTestModified}
}

func liveAppsFolderTestNS() string {
	modified, _ := time.Parse(time.RFC3339Nano, liveAppsFolderTestModified)
	return strconv.FormatInt(modified.UnixNano(), 10)
}

func newLiveAppsFolderFixture(t *testing.T) *liveAppsFolderFixture {
	t.Helper()
	f := &liveAppsFolderFixture{
		liveAppsFixture: newLiveAppsFixture(t),
		tree: map[string][]liveAppsItem{
			"":    {liveAppsFolderTestItem("目录", "directory", 0), liveAppsFolderTestItem("空目录", "directory", 0)},
			"目录":  {liveAppsFolderTestItem("目录/深层", "directory", 0), liveAppsFolderTestItem("目录/空子目录", "directory", 0)},
			"空目录": {}, "目录/深层": {}, "目录/空子目录": {},
		},
		files: make(map[string][]byte),
	}
	f.addFile("root.bin", []byte{0, 1, 255, 13, 10})
	f.addFile("目录/中文.txt", []byte("中文文件\nsecond line\x00"))
	f.addFile("目录/zero", []byte{})
	f.addFile("目录/深层/payload.bin", bytes.Repeat([]byte{255, 0, 3}, 40000))
	f.a.cmdRunner = f.run
	return f
}

func (f *liveAppsFolderFixture) addFile(name string, data []byte) {
	dir := path.Dir(name)
	if dir == "." {
		dir = ""
	}
	f.files[name] = data
	f.tree[dir] = append(f.tree[dir], liveAppsFolderTestItem(name, "file", int64(len(data))))
}

// Like live_apps_test.go, this runner never executes a process. Unlike its flat
// pagination fixture, directories and file timestamps here represent a real tree.
func (f *liveAppsFolderFixture) run(ctx context.Context, bin string, args, _ []string) ([]byte, error) {
	if bin != f.a.liveMediaTool() {
		return nil, errors.New("unexpected tool")
	}
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 30*time.Minute {
		return nil, errors.New("missing download deadline")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.a.mu.RLock()
	readers := f.a.liveMediaReaders[f.id]
	f.a.mu.RUnlock()
	if readers != 1 {
		return nil, fmt.Errorf("want exactly one lease, got %d", readers)
	}
	ops, err := liveAppsArgs(args)
	if err != nil {
		return nil, err
	}
	if len(ops) < 3 || ops[1] != "org.a" && ops[1] != "org.b" || !validLiveAppPath(ops[2], ops[0] == "app-list") {
		return nil, errors.New("invalid app/path")
	}
	f.calls = append(f.calls, append([]string(nil), ops...))
	switch ops[0] {
	case "app-list":
		items, ok := f.tree[ops[2]]
		if len(ops) != 3 || !ok {
			return nil, errors.New("directory missing or not shared")
		}
		return json.Marshal(map[string]any{"items": items})
	case "app-stat", "app-read":
		data, ok := f.files[ops[2]]
		if !ok {
			return nil, errors.New("file missing")
		}
		if ops[0] == "app-stat" {
			if len(ops) != 3 {
				return nil, errors.New("bad stat args")
			}
			return json.Marshal(map[string]any{"size": len(data), "modified_ns": liveAppsFolderTestNS()})
		}
		if len(ops) != 5 || ops[3] != "0" || ops[4] != strconv.Itoa(len(data)) {
			return nil, errors.New("not an exact full-file read")
		}
		header, _ := json.Marshal(liveMediaMetadata{Size: int64(len(data)), ModifiedNS: liveAppsFolderTestNS(), Length: int64(len(data))})
		return append(append(header, '\n'), data...), nil
	}
	return nil, errors.New("non-folder verb prohibited")
}

func liveAppsFolderTestQuery(id, dir, revision string) string {
	return url.Values{"category": {"apps"}, "app": {id}, "path": {dir}, "revision": {revision}}.Encode()
}

func (f *liveAppsFolderFixture) revision(t *testing.T, id, dir string) string {
	t.Helper()
	query := url.Values{"category": {"apps"}, "app": {id}, "path": {dir}}.Encode()
	page := liveAppsReadPage(t, f.request("GET", "list", query, ""))
	f.calls = nil
	return page.Revision
}

func liveAppsFolderTestInvoke(f *liveAppsFolderFixture, w http.ResponseWriter, r *http.Request) (caught any) {
	defer func() { caught = recover() }()
	// Exercise the actual live-files dispatch, not just the private handler.
	f.a.handleLiveMedia(w, r)
	return nil
}

func (f *liveAppsFolderFixture) folderRequest(method, query string) *http.Request {
	return httptest.NewRequest(method, "/api/devices/"+f.id+"/live-files/folder-download?"+query, nil)
}

func liveAppsFolderRequireZIP(t *testing.T, w *httptest.ResponseRecorder, filename string, want map[string][]byte) {
	t.Helper()
	disposition, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/zip" || err != nil || disposition != "attachment" || params["filename"] != filename || w.Header().Get("Accept-Ranges") != "none" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(w.Code, w.Header(), err)
	}
	archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil || len(archive.File) != len(want) {
		t.Fatalf("archive: %v; want %d entries", err, len(want))
	}
	seen := make(map[string]bool)
	for _, file := range archive.File {
		data, ok := want[file.Name]
		if !ok || seen[file.Name] {
			t.Fatal("unexpected/duplicate member", file.Name)
		}
		seen[file.Name] = true
		if strings.HasSuffix(file.Name, "/") {
			if !file.FileInfo().IsDir() || file.Method != zip.Store || file.UncompressedSize64 != 0 {
				t.Fatal("directory not preserved", file.Name)
			}
			continue
		}
		if !file.Mode().IsRegular() || file.Method != zip.Deflate || file.UncompressedSize64 != uint64(len(data)) {
			t.Fatal("bad file metadata", file.Name)
		}
		modified, _ := time.Parse(time.RFC3339Nano, liveAppsFolderTestModified)
		if file.Modified.Unix() != modified.Unix() {
			t.Fatal("lost modification time", file.Name, file.Modified)
		}
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(reader)
		closeErr := reader.Close()
		if err != nil || closeErr != nil || !bytes.Equal(got, data) {
			t.Fatal("payload/CRC mismatch", file.Name, err, closeErr)
		}
	}
}

func TestLiveAppsFolderRecursiveZIP(t *testing.T) {
	for _, dir := range []string{"", "目录", "目录/深层", "空目录"} {
		t.Run(dir, func(t *testing.T) {
			f := newLiveAppsFolderFixture(t)
			revision := f.revision(t, "org.a", dir)
			query := liveAppsFolderTestQuery("org.a", dir, revision)
			w := httptest.NewRecorder()
			if caught := liveAppsFolderTestInvoke(f, w, f.folderRequest("GET", query)); caught != nil {
				t.Fatal(caught)
			}
			top := path.Base(dir)
			if dir == "" {
				top = "org.a-Documents"
			}
			want := map[string][]byte{top + "/": nil}
			lists := make(map[string]int)
			for name := range f.tree {
				if name == dir || dir == "" || strings.HasPrefix(name, dir+"/") {
					lists[name] = 0
					if name != dir {
						relative := name
						if dir != "" {
							relative = strings.TrimPrefix(name, dir+"/")
						}
						want[top+"/"+relative+"/"] = nil
					}
				}
			}
			for name, data := range f.files {
				if dir == "" || strings.HasPrefix(name, dir+"/") {
					relative := name
					if dir != "" {
						relative = strings.TrimPrefix(name, dir+"/")
					}
					want[top+"/"+relative] = data
				}
			}
			liveAppsFolderRequireZIP(t, w, top+".zip", want)
			firstFile := true
			for _, call := range f.calls {
				if call[1] != "org.a" || dir != "" && call[2] != dir && !strings.HasPrefix(call[2], dir+"/") {
					t.Fatal("escaped requested app/folder", call)
				}
				if call[0] == "app-list" {
					if _, ok := lists[call[2]]; !ok {
						t.Fatal("unexpected directory", call)
					}
					lists[call[2]]++
				} else if firstFile {
					for name, count := range lists {
						if count != 1 {
							t.Fatal("read before complete enumeration", name, count)
						}
					}
					firstFile = false
				}
			}
			for name, count := range lists {
				if count != 2 {
					t.Fatal("directory not rechecked", name, count)
				}
			}
			f.assertReleased(t)
		})
	}
}

func TestLiveAppsFolderEmptyRootAndHead(t *testing.T) {
	f := newLiveAppsFolderFixture(t)
	revision := f.revision(t, "org.a", "")
	query := liveAppsFolderTestQuery("org.a", "", revision)
	w := f.request("HEAD", "folder-download", query, "")
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Type") != "application/zip" || w.Header().Get("Accept-Ranges") != "none" || w.Header().Get("Content-Length") != "" || len(f.calls) != 1 || strings.Join(f.calls[0], "|") != "app-list|org.a|" {
		t.Fatal("HEAD read/recursed or invented length", w.Code, w.Header(), f.calls)
	}
	f.tree = map[string][]liveAppsItem{"": {}}
	f.files = map[string][]byte{}
	// A browse snapshot must not weaken the download's live revision check.
	liveAppsRequireCode(t, f.request("GET", "folder-download", query, ""), 409, "live_changed")
	liveBackgroundExpire(f.a)
	revision = f.revision(t, "org.a", "")
	// Omitting path is the same Documents root as an explicitly empty path.
	w = f.request("GET", "folder-download", "category=apps&app=org.a&revision="+revision, "")
	liveAppsFolderRequireZIP(t, w, "org.a-Documents.zip", map[string][]byte{"org.a-Documents/": nil})
	if len(f.calls) != 2 {
		t.Fatal("empty root not revalidated", f.calls)
	}
}

func TestLiveAppsFolderValidationAndRange(t *testing.T) {
	f := newLiveAppsFolderFixture(t)
	base := liveAppsFolderTestQuery("org.a", "", strings.Repeat("0", 64))
	for _, dir := range []string{"/absolute", "../x", "x/../y", "x/./y", "x//y", "x/", "x\\y", "x\x00y", "x\x7fy", "x\xff", strings.Repeat("x", 1025), strings.Repeat("x/", 24) + "x"} {
		liveAppsRequireCode(t, f.request("GET", "folder-download", liveAppsFolderTestQuery("org.a", dir, strings.Repeat("0", 64)), ""), 400, "live_invalid_request")
	}
	queries := []string{"category=apps&app=org.a", "category=apps&app=org.a&revision=", "category=apps&app=org.a&revision=" + strings.Repeat("A", 64), strings.Replace(base, "category=apps", "category=photos", 1), strings.Replace(base, "app=org.a", "app=-bad", 1)}
	for _, extra := range []string{"&after=0", "&q=x", "&cache=1", "&refresh=1", "&album=all", "&photo=1", "&unknown=", "&app=org.b", "&path=", "&revision=" + strings.Repeat("0", 64), "&category=apps"} {
		queries = append(queries, base+extra)
	}
	for _, query := range queries {
		liveAppsRequireCode(t, f.request("GET", "folder-download", query, ""), 400, "live_invalid_request")
	}
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		liveAppsRequireCode(t, f.request(method, "folder-download", base, ""), 405, "live_method_not_allowed")
	}
	if len(f.calls) != 0 {
		t.Fatal("invalid request reached helper", f.calls)
	}
	for _, method := range []string{"GET", "HEAD"} {
		for _, values := range [][]string{{"bytes=0-1"}, {""}, {"nonsense"}, {"bytes=0-1", "bytes=2-3"}} {
			r := f.folderRequest(method, base)
			r.Header["Range"] = values
			w := httptest.NewRecorder()
			if caught := liveAppsFolderTestInvoke(f, w, r); caught != nil || w.Code != 416 || len(f.calls) != 0 || w.Header().Get("Accept-Ranges") != "none" || method == "HEAD" && w.Body.Len() != 0 {
				t.Fatal("Range must fail before helper", caught, w.Code, f.calls)
			}
		}
	}
	// The new op must not fall through to the photos backend.
	w := httptest.NewRecorder()
	r := f.folderRequest("GET", strings.Replace(base, "category=apps", "category=photos", 1))
	if caught := liveAppsFolderTestInvoke(f, w, r); caught != nil {
		t.Fatal(caught)
	}
	liveAppsRequireCode(t, w, 400, "live_invalid_request")
}

func TestLiveAppsFolderRevisionScope(t *testing.T) {
	f := newLiveAppsFolderFixture(t)
	revision := f.revision(t, "org.a", "")
	for _, query := range []string{liveAppsFolderTestQuery("org.a", "", strings.Repeat("0", 64)), liveAppsFolderTestQuery("org.b", "", revision), liveAppsFolderTestQuery("org.a", "目录", revision)} {
		liveAppsRequireCode(t, f.request("GET", "folder-download", query, ""), 409, "live_changed")
	}
	for _, call := range f.calls {
		if call[0] != "app-list" {
			t.Fatal("mismatched revision read a file", call)
		}
	}
	f.a.mu.Lock()
	f.a.invalidateLiveMediaUnsafe(f.id)
	f.a.mu.Unlock()
	liveAppsRequireCode(t, f.request("GET", "folder-download", liveAppsFolderTestQuery("org.a", "", revision), ""), 409, "live_changed")
	otherRevision := f.revision(t, "org.b", "目录/深层")
	w := f.request("GET", "folder-download", liveAppsFolderTestQuery("org.b", "目录/深层", otherRevision), "")
	liveAppsFolderRequireZIP(t, w, "深层.zip", map[string][]byte{"深层/": nil, "深层/payload.bin": f.files["目录/深层/payload.bin"]})
	for _, call := range f.calls {
		if call[1] != "org.b" {
			t.Fatal("cross-app helper", call)
		}
	}
}

func TestLiveAppsFolderPreflightFailures(t *testing.T) {
	for _, failure := range []string{"root-error", "child-error", "symlink", "traversal", "backslash", "wrong-parent", "too-many", "zip-name"} {
		t.Run(failure, func(t *testing.T) {
			f := newLiveAppsFolderFixture(t)
			revision := f.revision(t, "org.a", "")
			original := f.a.cmdRunner
			f.a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
				data, err := original(ctx, bin, args, env)
				ops, _ := liveAppsArgs(args)
				if ops[0] != "app-list" {
					return nil, errors.New("file touched during failed preflight")
				}
				if failure == "root-error" || failure == "child-error" && ops[2] == "目录" {
					return []byte("private helper log"), errors.New("private read failure")
				}
				if ops[2] != "目录" {
					return data, err
				}
				item := liveAppsFolderTestItem("目录/file", "file", 0)
				switch failure {
				case "symlink":
					item.Kind = "symlink"
				case "traversal":
					item.Path, item.Name = "目录/../file", "file"
				case "backslash":
					item.Path, item.Name = "目录/a\\b", "a\\b"
				case "wrong-parent":
					item.Path = "other/file"
				case "zip-name":
					item.Path, item.Name = "目录/a:b", "a:b"
				case "too-many":
					items := make([]liveAppsItem, liveAppsMaxItems+1)
					for i := range items {
						items[i] = liveAppsFolderTestItem(fmt.Sprintf("目录/%d", i), "file", 0)
					}
					return json.Marshal(map[string]any{"items": items})
				default:
					return data, err
				}
				return json.Marshal(map[string]any{"items": []liveAppsItem{item}})
			}
			w := f.request("GET", "folder-download", liveAppsFolderTestQuery("org.a", "", revision), "")
			liveAppsRequireCode(t, w, 502, "live_read_failed")
			if strings.Contains(w.Body.String(), "private") || w.Header().Get("Content-Disposition") != "" {
				t.Fatal("committed ZIP or leaked helper error", w.Header(), w.Body)
			}
			for _, call := range f.calls {
				if call[0] != "app-list" {
					t.Fatal("preflight read a file", call)
				}
			}
		})
	}
}

func TestLiveAppsFolderPlanDoesNotTruncate(t *testing.T) {
	f := newLiveAppsFolderFixture(t)
	f.tree = map[string][]liveAppsItem{
		"": {liveAppsFolderTestItem("left", "directory", 0), liveAppsFolderTestItem("right", "directory", 0)},
	}
	for _, dir := range []string{"left", "right"} {
		items := make([]liveAppsItem, liveAppsMaxItems)
		for i := range items {
			items[i] = liveAppsFolderTestItem(fmt.Sprintf("%s/%04d", dir, i), "file", 0)
		}
		f.tree[dir] = items
	}
	d, release, err := f.a.acquireLiveMedia(f.id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	items, revision, err := f.a.liveAppsDirectory(ctx, d, "org.a", "")
	if err != nil {
		t.Fatal(err)
	}
	directories, members, err := f.a.liveAppsFolderPlan(ctx, d, "org.a", "", "org.a-Documents", revision, items)
	if err != nil || len(directories) != 3 || len(members) != 2*liveAppsMaxItems+2 || len(f.calls) != 3 {
		t.Fatal("per-directory boundary or total count truncated", err, len(directories), len(members), len(f.calls))
	}
	seen := make(map[string]bool)
	for _, member := range members {
		if seen[member.item.Path] {
			t.Fatal("duplicated member", member.item.Path)
		}
		seen[member.item.Path] = true
	}
	for _, dir := range []string{"left", "right"} {
		for i := 0; i < liveAppsMaxItems; i++ {
			if !seen[fmt.Sprintf("%s/%04d", dir, i)] {
				t.Fatal("missing member", dir, i)
			}
		}
	}
	release()
	f.assertReleased(t)
}

func TestLiveAppsFolderIncompleteNeverClosesZIP(t *testing.T) {
	for _, size := range []int{0, 1, 128 << 10} {
		for _, failure := range []string{"short", "extra", "exit", "stat-size", "stat-time", "read-size", "read-time", "read-length", "stat-error", "read-error"} {
			if size == 0 && failure == "short" {
				continue
			}
			t.Run(fmt.Sprintf("%d/%s", size, failure), func(t *testing.T) {
				f := newLiveAppsFolderFixture(t)
				f.tree = map[string][]liveAppsItem{"": {}}
				f.files = map[string][]byte{}
				payload := make([]byte, size)
				_, _ = rand.New(rand.NewSource(1)).Read(payload)
				f.addFile("a.bin", payload)
				f.addFile("z.bin", []byte("must not be read after a failed file"))
				revision := f.revision(t, "org.a", "")
				f.a.streamCmdRunner = liveAppsStreamRunner(func(ctx context.Context, bin string, args, env []string, out, _ io.Writer) error {
					data, err := f.run(ctx, bin, args, env)
					if err != nil {
						return err
					}
					ops, _ := liveAppsArgs(args)
					if ops[2] == "a.bin" && ops[0] == "app-stat" {
						switch failure {
						case "stat-size":
							data, _ = json.Marshal(map[string]any{"size": size + 1, "modified_ns": liveAppsFolderTestNS()})
						case "stat-time":
							data, _ = json.Marshal(map[string]any{"size": size, "modified_ns": "123"})
						case "stat-error":
							return errors.New("stat failed")
						}
					}
					if ops[2] == "a.bin" && ops[0] == "app-read" {
						switch failure {
						case "short":
							data = data[:len(data)-1]
						case "extra":
							data = append(data, 1)
						case "read-size", "read-time", "read-length":
							metadata := liveMediaMetadata{Size: int64(size), ModifiedNS: liveAppsFolderTestNS(), Length: int64(size)}
							if failure == "read-size" {
								metadata.Size++
							} else if failure == "read-time" {
								metadata.ModifiedNS = "123"
							} else {
								metadata.Length++
							}
							header, _ := json.Marshal(metadata)
							data = append(append(header, '\n'), f.files["a.bin"]...)
						case "read-error":
							return errors.New("read failed")
						}
					}
					if _, err := out.Write(data); err != nil {
						return err
					}
					if ops[0] == "app-read" && ops[2] == "a.bin" && failure == "exit" {
						return errors.New("synthetic exit 1 after all bytes")
					}
					return nil
				})
				w := httptest.NewRecorder()
				r := f.folderRequest("GET", liveAppsFolderTestQuery("org.a", "", revision))
				if caught := liveAppsFolderTestInvoke(f, w, r); caught != http.ErrAbortHandler {
					t.Fatal("failed read did not abort", caught, w.Code)
				}
				if _, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len())); err == nil {
					t.Fatal("failed read produced a complete ZIP")
				}
				if size == 128<<10 && (failure == "short" || failure == "extra" || failure == "exit") && w.Body.Len() == 0 {
					t.Fatal("fixture did not exercise a mid-stream failure")
				}
				for _, call := range f.calls {
					if call[0] != "app-list" && call[2] == "z.bin" {
						t.Fatal("advanced past failed EOF", call)
					}
				}
				f.assertReleased(t)
			})
		}
	}
}

func TestLiveAppsFolderFinalDirectoryRevision(t *testing.T) {
	for _, changedDir := range []string{"", "空目录", "目录/深层"} {
		for _, change := range []string{"add", "remove", "list-error"} {
			if change == "remove" && changedDir == "空目录" {
				continue
			}
			t.Run(changedDir+"/"+change, func(t *testing.T) {
				f := newLiveAppsFolderFixture(t)
				revision := f.revision(t, "org.a", "")
				lists := make(map[string]int)
				original := f.a.cmdRunner
				f.a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
					ops, _ := liveAppsArgs(args)
					if ops[0] == "app-list" {
						lists[ops[2]]++
						if ops[2] == changedDir && lists[ops[2]] == 2 {
							switch change {
							case "add":
								name := "new"
								if changedDir != "" {
									name = changedDir + "/new"
								}
								f.addFile(name, []byte("new"))
							case "remove":
								f.tree[changedDir] = f.tree[changedDir][1:]
							case "list-error":
								return nil, errors.New("final listing failed")
							}
						}
					}
					return original(ctx, bin, args, env)
				}
				w := httptest.NewRecorder()
				r := f.folderRequest("GET", liveAppsFolderTestQuery("org.a", "", revision))
				if caught := liveAppsFolderTestInvoke(f, w, r); caught != http.ErrAbortHandler {
					t.Fatal("changed directory completed ZIP", caught)
				}
				if _, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len())); err == nil {
					t.Fatal("central directory written after change")
				}
			})
		}
	}
}

func TestLiveAppsFolderCancellationReleasesHelperAndLease(t *testing.T) {
	for _, stage := range []string{"root-list", "child-list", "stat", "read-header", "read-body", "read-eof", "final-list"} {
		for _, reason := range []string{"request", "root", "generation", "transport"} {
			t.Run(stage+"/"+reason, func(t *testing.T) {
				f := newLiveAppsFolderFixture(t)
				rootCtx, cancelRoot := context.WithCancel(f.a.rootCtx)
				defer cancelRoot()
				f.a.rootCtx = rootCtx
				revision := f.revision(t, "org.a", "")
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				started, exited := make(chan struct{}), make(chan struct{})
				rootLists := 0
				f.a.streamCmdRunner = liveAppsStreamRunner(func(ctx context.Context, bin string, args, env []string, out, _ io.Writer) error {
					data, err := f.run(ctx, bin, args, env)
					if err != nil {
						return err
					}
					ops, _ := liveAppsArgs(args)
					if ops[0] == "app-list" && ops[2] == "" {
						rootLists++
					}
					block := stage == "root-list" && ops[0] == "app-list" && ops[2] == "" || stage == "child-list" && ops[0] == "app-list" && ops[2] == "目录" || stage == "stat" && ops[0] == "app-stat" || strings.HasPrefix(stage, "read-") && ops[0] == "app-read" || stage == "final-list" && ops[0] == "app-list" && ops[2] == "" && rootLists == 2
					if !block {
						_, err := out.Write(data)
						return err
					}
					defer close(exited)
					if stage == "read-body" || stage == "read-eof" {
						count := len(data)
						if stage == "read-body" {
							count = bytes.IndexByte(data, '\n') + 1
						}
						if _, err := out.Write(data[:count]); err != nil {
							return err
						}
					}
					close(started)
					<-ctx.Done()
					return ctx.Err()
				})
				w := httptest.NewRecorder()
				r := f.folderRequest("GET", liveAppsFolderTestQuery("org.a", "", revision)).WithContext(ctx)
				done := make(chan any, 1)
				go func() { done <- liveAppsFolderTestInvoke(f, w, r) }()
				select {
				case <-started:
				case <-time.After(5 * time.Second):
					t.Fatal("helper did not reach blocking stage")
				}
				f.a.mu.RLock()
				readers, tasks := f.a.liveMediaReaders[f.id], f.a.connectionTasks
				f.a.mu.RUnlock()
				if readers != 1 || tasks < 2 {
					t.Fatal("lease/helper not retained", readers, tasks)
				}
				switch reason {
				case "request":
					cancel()
				case "root":
					cancelRoot()
				case "generation":
					f.a.mu.Lock()
					f.a.invalidateLiveMediaUnsafe(f.id)
					f.a.mu.Unlock()
				case "transport":
					f.a.mu.Lock()
					f.a.devices[f.id].Connection = "network"
					f.a.mu.Unlock()
				}
				select {
				case caught := <-done:
					if stage == "root-list" || stage == "child-list" {
						status, code := 502, "live_read_failed"
						if reason == "generation" || reason == "transport" {
							status, code = 409, "live_changed"
						}
						if caught != nil {
							t.Fatal("preflight panicked", caught)
						}
						liveAppsRequireCode(t, w, status, code)
					} else if caught != http.ErrAbortHandler {
						t.Fatal("stream cancellation did not abort", caught)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("cancellation retained helper")
				}
				select {
				case <-exited:
				default:
					t.Fatal("lease released before helper exit")
				}
				if _, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len())); err == nil {
					t.Fatal("cancelled download produced complete ZIP")
				}
				f.assertReleased(t)
			})
		}
	}
}

type liveAppsFolderFailedWriter struct {
	*httptest.ResponseRecorder
}

func (w liveAppsFolderFailedWriter) Write([]byte) (int, error) {
	return 0, errors.New("synthetic client disconnect")
}

func TestLiveAppsFolderWriteFailureCancelsRead(t *testing.T) {
	f := newLiveAppsFolderFixture(t)
	f.tree = map[string][]liveAppsItem{"": {}}
	f.files = map[string][]byte{}
	data := make([]byte, 256<<10)
	_, _ = rand.New(rand.NewSource(1)).Read(data)
	f.addFile("large.bin", data)
	revision := f.revision(t, "org.a", "")
	exited := make(chan struct{})
	f.a.streamCmdRunner = liveAppsStreamRunner(func(ctx context.Context, bin string, args, env []string, out, _ io.Writer) error {
		data, err := f.run(ctx, bin, args, env)
		if err != nil {
			return err
		}
		ops, _ := liveAppsArgs(args)
		if ops[0] == "app-read" {
			defer close(exited)
		}
		if _, err := out.Write(data); err != nil {
			return err
		}
		if ops[0] == "app-read" {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	})
	w := liveAppsFolderFailedWriter{httptest.NewRecorder()}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r := f.folderRequest("GET", liveAppsFolderTestQuery("org.a", "", revision)).WithContext(ctx)
	if caught := liveAppsFolderTestInvoke(f, w, r); caught != http.ErrAbortHandler || ctx.Err() != nil {
		t.Fatal("write failure did not promptly abort", caught, ctx.Err())
	}
	select {
	case <-exited:
	default:
		t.Fatal("disconnected client retained read helper")
	}
	f.assertReleased(t)
}
