package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// This fixture does not initialize security, discover devices, read system
// configuration, or execute a binary. Only the new read-only CLI verbs exist.
type liveAppsFixture struct {
	a       *application
	id      string
	calls   [][]string
	payload []byte
	items   []liveAppsItem
	apps    []liveAppsApplication
}

func newLiveAppsFixture(t *testing.T) *liveAppsFixture {
	t.Helper()
	cfg := defaultRuntimeConfig()
	cfg.ConfigsRoot, cfg.BackupsRoot, cfg.ToolsDir = t.TempDir(), t.TempDir(), t.TempDir()
	cfg.ShareConfigFile = ""
	cfg.LiveMediaTool = filepath.Join(cfg.ToolsDir, "synthetic-idevicemedia")
	if runtime.GOOS == "windows" {
		cfg.LiveMediaTool += ".exe"
	}
	if err := os.WriteFile(cfg.LiveMediaTool, []byte("never execute: synthetic fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	a := newApplicationWithRuntime(context.Background(), cfg)
	liveBackgroundTestLifetime(t, a)
	id := strings.Repeat("b", 40)
	a.devices[id] = &device{UDID: id, Name: "Synthetic App Phone", IsOnline: true, Connection: "usb"}
	a.configs[id] = a.defaultBackupConfig(id, "Synthetic App Phone")
	// 实时读取只对已登记的设备开放。
	a.configs[id].RegistrationState = registrationRegistered
	for backend := range a.connectionServices {
		a.connectionServices[backend].health = "healthy"
		a.connectionServices[backend].phase = "idle"
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
		t.Fatal(err)
	}
	f := &liveAppsFixture{a: a, id: id, payload: picture.Bytes(), apps: []liveAppsApplication{{"org.z", "zeta"}, {"org.b", "Alpha"}, {"org.a", "Alpha"}}}
	for i := 94; i >= 0; i-- {
		name := fmt.Sprintf("file-%03d.png", i)
		f.items = append(f.items, liveAppsItem{name, name, "file", int64(len(f.payload)), "2026-11-30T01:00:00.123456789Z"})
	}
	f.items = append(f.items, liveAppsItem{"Z directory", "Z directory", "directory", 0, "2026-11-30T01:00:00Z"})
	a.cmdRunner = f.run
	t.Cleanup(func() { f.assertReleased(t) })
	return f
}

func liveAppsArgs(args []string) ([]string, error) {
	for i, arg := range args {
		switch arg {
		case "apps", "app-list", "app-stat", "app-read", "app-icon":
			return args[i:], nil
		}
	}
	return nil, errors.New("non-app command prohibited")
}

func (f *liveAppsFixture) run(ctx context.Context, bin string, args, env []string) ([]byte, error) {
	if bin != f.a.liveMediaTool() {
		return nil, errors.New("non-app tool prohibited")
	}
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("helper deadline missing")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	args, err := liveAppsArgs(args)
	if err != nil {
		return nil, err
	}
	f.calls = append(f.calls, append([]string(nil), args...))
	switch args[0] {
	case "apps":
		if len(args) != 1 {
			return nil, errors.New("invalid apps arguments")
		}
		return json.Marshal(map[string]any{"items": f.apps})
	case "app-icon":
		if len(args) != 2 || !validLiveAppID(args[1]) {
			return nil, errors.New("invalid icon arguments")
		}
		return f.payload, nil
	case "app-list":
		if len(args) != 3 || !validLiveAppID(args[1]) || !validLiveAppPath(args[2], true) {
			return nil, errors.New("invalid list arguments")
		}
		items := append([]liveAppsItem{}, f.items...)
		if args[2] != "" {
			for i := range items {
				items[i].Path = args[2] + "/" + items[i].Name
			}
		}
		return json.Marshal(map[string]any{"items": items})
	case "app-stat", "app-read":
		if len(args) < 3 || !validLiveAppID(args[1]) || !validLiveAppPath(args[2], false) {
			return nil, errors.New("invalid file arguments")
		}
		if args[0] == "app-stat" {
			if len(args) != 3 {
				return nil, errors.New("invalid stat arguments")
			}
			return json.Marshal(map[string]any{"size": len(f.payload), "modified_ns": "123"})
		}
		if len(args) != 5 {
			return nil, errors.New("invalid read arguments")
		}
		start, e1 := strconv.ParseInt(args[3], 10, 64)
		length, e2 := strconv.ParseInt(args[4], 10, 64)
		if e1 != nil || e2 != nil || start < 0 || length < 0 || start > int64(len(f.payload)) || length > int64(len(f.payload))-start {
			return nil, errors.New("invalid synthetic range")
		}
		header, _ := json.Marshal(liveMediaMetadata{Size: int64(len(f.payload)), ModifiedNS: "123", Length: length})
		return append(append(header, '\n'), f.payload[start:start+length]...), nil
	}
	return nil, errors.New("write command prohibited")
}

func (f *liveAppsFixture) request(method, op, query, byteRange string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/devices/"+f.id+"/live-files/"+op+"?"+query, nil)
	if byteRange != "" {
		r.Header.Set("Range", byteRange)
	}
	return liveBackgroundPollRequest(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			panic(err)
		}
		f.a.handleLiveApps(w, r, f.id, op, q)
	}), r)
}

func (f *liveAppsFixture) assertReleased(t *testing.T) {
	t.Helper()
	f.a.mu.RLock()
	defer f.a.mu.RUnlock()
	if len(f.a.liveMediaReaders) != 0 || f.a.connectionTasks != 0 {
		t.Error("app lease or helper process retained")
	}
	if len(f.a.liveMediaSnapshots) != 0 {
		t.Error("app browse used a media cache")
	}
}

func liveAppsRequireCode(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var reply struct {
		Code string `json:"code"`
	}
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Code != code {
		t.Fatalf("status/code: %d %s, want %d %s", w.Code, w.Body, status, code)
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("unsafe response headers")
	}
}

func TestLiveAppsEnumerate(t *testing.T) {
	f := newLiveAppsFixture(t)
	w := f.request("GET", "apps", "category=apps", "")
	want := `{"items":[{"id":"org.a","name":"Alpha"},{"id":"org.b","name":"Alpha"},{"id":"org.z","name":"zeta"}],"state":"ready"}`
	if w.Code != 200 || w.Body.String() != want {
		t.Fatal(w.Code, w.Body)
	}
	f.apps[0], f.apps[2] = f.apps[2], f.apps[0]
	if w := f.request("GET", "apps", "category=apps", ""); w.Body.String() != want || len(f.calls) != 1 {
		t.Fatal("unstable sort or missing apps cache", w.Body)
	}
	liveBackgroundExpire(f.a)
	if w := f.request("GET", "apps", "category=apps", ""); w.Body.String() != want || len(f.calls) != 2 {
		t.Fatal("helper order changed sorting after expiry", w.Body)
	}
	f.apps = []liveAppsApplication{}
	liveBackgroundExpire(f.a)
	if w := f.request("GET", "apps", "category=apps", ""); w.Body.String() != `{"items":[],"state":"ready"}` {
		t.Fatal("empty apps", w.Body)
	}
}

type liveAppsPage struct {
	Items       []liveAppsItem `json:"items"`
	Total       int            `json:"total"`
	Next        string         `json:"next"`
	Revision    string         `json:"revision"`
	Upload      bool           `json:"upload"`
	Delete      bool           `json:"delete"`
	Directories bool           `json:"directories"`
}

func liveAppsReadPage(t *testing.T, w *httptest.ResponseRecorder) liveAppsPage {
	t.Helper()
	var page liveAppsPage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil {
		t.Fatal(w.Code, w.Body)
	}
	var fields map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &fields)
	if len(fields) != 8 || fields["state"] != "ready" || fields["upload"] != false || fields["delete"] != false || fields["directories"] != false {
		t.Fatal("unexpected HTTP fields", fields)
	}
	return page
}

func TestLiveAppsPaginationSearchAndRevision(t *testing.T) {
	f := newLiveAppsFixture(t)
	base := "category=apps&app=org.a&path="
	first := liveAppsReadPage(t, f.request("GET", "list", base, ""))
	if first.Total != 96 || len(first.Items) != 90 || first.Items[0].Kind != "directory" || first.Items[1].Name != "file-000.png" || first.Next != "90" || len(first.Revision) != 64 {
		t.Fatal(first)
	}
	last := liveAppsReadPage(t, f.request("GET", "list", base+"&after=90&revision="+first.Revision, ""))
	if len(last.Items) != 6 || last.Next != "" || last.Revision != first.Revision || len(f.calls) != 1 {
		t.Fatal("pagination or cache", last, f.calls)
	}
	for i, j := 0, len(f.items)-1; i < j; i, j = i+1, j-1 {
		f.items[i], f.items[j] = f.items[j], f.items[i]
	}
	liveBackgroundExpire(f.a)
	stable := liveAppsReadPage(t, f.request("GET", "list", base, ""))
	if stable.Revision != first.Revision {
		t.Fatal("helper order changed revision")
	}
	filtered := liveAppsReadPage(t, f.request("GET", "list", base+"&q=FILE-094", ""))
	if filtered.Total != 1 || filtered.Items[0].Name != "file-094.png" || filtered.Revision != first.Revision {
		t.Fatal(filtered)
	}
	empty := liveAppsReadPage(t, f.request("GET", "list", base+"&q=missing", ""))
	if empty.Items == nil || empty.Total != 0 || empty.Next != "" {
		t.Fatal(empty)
	}
	for _, query := range []string{base + "&after=0", base + "&after=90&revision=" + strings.Repeat("0", 64), base + "&revision=" + strings.Repeat("0", 64)} {
		liveAppsRequireCode(t, f.request("GET", "list", query, ""), 409, "live_changed")
	}
	liveAppsRequireCode(t, f.request("GET", "list", base+"&after=97&revision="+first.Revision, ""), 400, "live_invalid_request")
	for _, query := range []string{"category=apps&app=org.other", "category=apps&app=org.a&path=sub"} {
		if page := liveAppsReadPage(t, f.request("GET", "list", query, "")); page.Revision == first.Revision {
			t.Fatal("unbound app/path")
		}
	}
	f.a.devices[f.id].Connection = "network"
	transport := liveAppsReadPage(t, f.request("GET", "list", base, ""))
	if transport.Revision == first.Revision {
		t.Fatal("unbound transport")
	}
	f.a.devices[f.id].Connection = "usb"
	f.a.mu.Lock()
	f.a.invalidateLiveMediaUnsafe(f.id)
	f.a.mu.Unlock()
	generation := liveAppsReadPage(t, f.request("GET", "list", base, ""))
	if generation.Revision == first.Revision {
		t.Fatal("unbound generation")
	}
	f.items[0].Size++
	liveBackgroundExpire(f.a)
	liveAppsRequireCode(t, f.request("GET", "list", base+"&after=90&revision="+generation.Revision, ""), 409, "live_changed")
	f.items = []liveAppsItem{}
	liveBackgroundExpire(f.a)
	empty = liveAppsReadPage(t, f.request("GET", "list", base, ""))
	if empty.Items == nil || empty.Total != 0 {
		t.Fatal("empty directory", empty)
	}
}

func TestLiveAppsReadOnlyAndQueryBoundary(t *testing.T) {
	f := newLiveAppsFixture(t)
	base := "category=apps&app=org.a"
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		liveAppsRequireCode(t, f.request(method, "list", base, ""), 405, "live_method_not_allowed")
	}
	for _, op := range []string{"upload", "delete", "mkdir", "rename", "cache", "thumbnail", "app-read"} {
		liveAppsRequireCode(t, f.request("GET", op, base, ""), 404, "live_not_found")
	}
	for _, name := range []string{"", "/a", "a/", "a//b", "a/./b", "../a", "a/../b", "a\\b", "a\x00b", "a\x1fb", "a\x7fb", "a\u0080b", "a\u009fb", "a\xffb", strings.Repeat("a", 1025), strings.Repeat("a/", 24) + "a"} {
		liveAppsRequireCode(t, f.request("GET", "download", base+"&path="+url.QueryEscape(name), ""), 400, "live_invalid_request")
	}
	for _, id := range []string{"", "-a", "a/b", "a\\b", "a b", "a\n", "中文", strings.Repeat("a", 256)} {
		liveAppsRequireCode(t, f.request("GET", "list", "category=apps&app="+url.QueryEscape(id), ""), 400, "live_invalid_request")
	}
	for _, query := range []string{base + "&cache=1", base + "&cache=", base + "&refresh=1", base + "&album=all", base + "&photo=1", base + "&unknown=", base + "&category=apps", base + "&app=org.b", base + "&path=&path=", base + "&q=" + strings.Repeat("x", 257), base + "&q=%FF", base + "&q=%00", base + "&after=-1", base + "&after=+1", base + "&after=5001", base + "&after=99999999999999999999999", base + "&after=", base + "&revision=x", base + "&revision=", "app=org.a", "category=photos&app=org.a"} {
		liveAppsRequireCode(t, f.request("GET", "list", query, ""), 400, "live_invalid_request")
	}
	for _, extra := range []string{"&app=", "&path=", "&q=", "&after=0", "&cache=1"} {
		liveAppsRequireCode(t, f.request("GET", "apps", "category=apps"+extra, ""), 400, "live_invalid_request")
	}
	liveAppsRequireCode(t, f.request("GET", "app-icon", base+"&path=", ""), 400, "live_invalid_request")
	liveAppsRequireCode(t, f.request("GET", "download", base+"&path=file&q=x", ""), 400, "live_invalid_request")
	if len(f.calls) != 0 {
		t.Fatal("invalid/write request reached helper", f.calls)
	}
	for _, name := range []string{strings.Repeat("a", 1024), strings.Repeat("a/", 23) + "a", "目录/照片.png", "-file"} {
		if !validLiveAppPath(name, false) {
			t.Fatal("valid boundary rejected", name)
		}
	}
	if !validLiveAppID(strings.Repeat("a", 255)) || !validLiveAppID("App.ID_123-x") || !validLiveAppPath("", true) {
		t.Fatal("valid ID/root rejected")
	}
}

func TestLiveAppsRejectInvalidHelperData(t *testing.T) {
	validItem := `{"path":"a","name":"a","kind":"file","size":0,"modified":"2026-11-30T01:00:00Z"}`
	tests := []struct{ op, data string }{
		{"apps", `null`}, {"apps", `{}`}, {"apps", `{"items":null}`}, {"apps", `{"items":[]} {}`},
		{"apps", `{"items":[],"items":[]}`}, {"apps", `{"items":[],"extra":true}`},
		{"apps", `{"items":[{"id":"org.a","name":"x"},{"id":"org.a","name":"y"}]}`},
		{"apps", `{"items":[{"id":"-a","name":"x"}]}`}, {"apps", `{"items":[{"id":"a","name":""}]}`},
		{"apps", "{\"items\":[{\"id\":\"a\",\"name\":\"\xff\"}]}"},
		{"list", `{"items":null}`}, {"list", `{"items":[` + validItem + `,` + validItem + `]}`},
	}
	for _, replacement := range [][2]string{{`"path":"a"`, `"path":"../a"`}, {`"path":"a"`, `"path":"dir/a"`}, {`"name":"a"`, `"name":"b"`}, {`"kind":"file"`, `"kind":"symlink"`}, {`"size":0`, `"size":-1`}, {`"size":0`, `"size":null`}, {`"size":0,`, ``}, {`"size":0`, `"size":0,"size":1`}, {`2026-11-30T01:00:00Z`, `invalid`}} {
		tests = append(tests, struct{ op, data string }{"list", `{"items":[` + strings.Replace(validItem, replacement[0], replacement[1], 1) + `]}`})
	}
	for i, test := range tests {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			f := newLiveAppsFixture(t)
			f.a.cmdRunner = func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
				if bin != f.a.liveMediaTool() {
					return nil, errors.New("unexpected tool")
				}
				return []byte(test.data), nil
			}
			query := "category=apps"
			if test.op == "list" {
				query += "&app=org.a"
			}
			liveAppsRequireCode(t, f.request("GET", test.op, query, ""), 502, "live_read_failed")
		})
	}
	for _, op := range []string{"apps", "list"} {
		t.Run(op+"-limit", func(t *testing.T) {
			f := newLiveAppsFixture(t)
			query := "category=apps"
			if op == "apps" {
				f.apps = make([]liveAppsApplication, 1025)
				for i := range f.apps {
					f.apps[i] = liveAppsApplication{fmt.Sprintf("org.a%d", i), "name"}
				}
			} else {
				f.items = make([]liveAppsItem, 5001)
				for i := range f.items {
					name := fmt.Sprint(i)
					f.items[i] = liveAppsItem{name, name, "file", 0, "2026-11-30T01:00:00Z"}
				}
				query += "&app=org.a"
			}
			liveAppsRequireCode(t, f.request("GET", op, query, ""), 502, "live_read_failed")
		})
	}
}

func TestLiveAppsNonSharedAndChanged(t *testing.T) {
	for _, op := range []string{"apps", "list", "download", "preview", "app-icon"} {
		f := newLiveAppsFixture(t)
		f.a.cmdRunner = func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
			if bin != f.a.liveMediaTool() {
				return nil, errors.New("unexpected tool")
			}
			return []byte("private helper log: org.secret /private/data"), errors.New("UIFileSharingEnabled false: org.secret /private/data")
		}
		query := "category=apps"
		if op != "apps" {
			query += "&app=org.a"
		}
		if op == "preview" || op == "download" {
			query += "&path=file.png"
		}
		w := f.request("GET", op, query, "")
		if op == "app-icon" {
			if w.Code != 204 || w.Body.Len() != 0 {
				t.Fatal(w.Code, w.Body)
			}
		} else {
			liveAppsRequireCode(t, w, 502, "live_read_failed")
		}
		if strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "secret") {
			t.Fatal("helper data leaked")
		}
	}
	for _, op := range []string{"apps", "list", "download"} {
		f := newLiveAppsFixture(t)
		original := f.a.cmdRunner
		f.a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
			data, err := original(ctx, bin, args, env)
			f.a.mu.Lock()
			f.a.invalidateLiveMediaUnsafe(f.id)
			f.a.mu.Unlock()
			return data, err
		}
		query := "category=apps"
		if op != "apps" {
			query += "&app=org.a"
		}
		if op == "download" {
			query += "&path=file.png"
		}
		liveAppsRequireCode(t, f.request("GET", op, query, ""), 409, "live_changed")
	}
}

func TestLiveAppsDownloadRangesAndHead(t *testing.T) {
	f := newLiveAppsFixture(t)
	query := "category=apps&app=org.a&path=folder%2Ffile.html"
	w := f.request("GET", "download", query, "")
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), f.payload) || w.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(w.Code, w.Header())
	}
	for _, test := range []struct {
		value      string
		start, end int
	}{{"bytes=0-7", 0, 8}, {"bytes=-8", len(f.payload) - 8, len(f.payload)}, {"bytes=8-", 8, len(f.payload)}, {"bytes=0-9999", 0, len(f.payload)}} {
		w := f.request("GET", "download", query, test.value)
		if w.Code != 206 || !bytes.Equal(w.Body.Bytes(), f.payload[test.start:test.end]) || w.Header().Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", test.start, test.end-1, len(f.payload)) {
			t.Fatal(test, w.Code, w.Header())
		}
	}
	for _, value := range []string{"bytes=99999-", "bytes=0-1,2-3", "bytes=-0", "bytes=8-2", "bytes=+1-2", "x=0-3", "bytes=0-999999999999999999999"} {
		f.calls = nil
		if w := f.request("GET", "download", query, value); w.Code != 416 || len(f.calls) != 1 || f.calls[0][0] != "app-stat" {
			t.Fatal(value, w.Code, f.calls)
		}
	}
	for _, op := range []string{"download", "preview"} {
		for _, byteRange := range []string{"", "bytes=0-7"} {
			f.calls = nil
			w := f.request("HEAD", op, "category=apps&app=org.a&path=file.png", byteRange)
			if w.Code != 200 && w.Code != 206 || w.Body.Len() != 0 || len(f.calls) != 1 || f.calls[0][0] != "app-stat" {
				t.Fatal("HEAD read payload", op, w.Code, f.calls)
			}
		}
	}
	if got := f.calls[0]; strings.Join(got, "|") != "app-stat|org.a|file.png" {
		t.Fatal(got)
	}
}

// Dedicated stream adapter; no dependency on another agent's test helpers.
type liveAppsStreamRunner func(context.Context, string, []string, []string, io.Writer, io.Writer) error

func (f liveAppsStreamRunner) Run(ctx context.Context, bin string, args, env []string, out, stderr io.Writer) error {
	return f(ctx, bin, args, env, out, stderr)
}

func TestLiveAppsHTTPIncompleteNeverSucceeds(t *testing.T) {
	for _, size := range []int64{0, 1, 128 << 10} {
		for _, failure := range []string{"ok", "short", "extra", "exit", "generation", "transport"} {
			if size == 0 && failure == "short" {
				continue
			}
			t.Run(fmt.Sprintf("%d/%s", size, failure), func(t *testing.T) {
				f := newLiveAppsFixture(t)
				f.a.streamCmdRunner = liveAppsStreamRunner(func(ctx context.Context, bin string, args, _ []string, out, _ io.Writer) error {
					if bin != f.a.liveMediaTool() {
						return errors.New("unexpected tool")
					}
					args, err := liveAppsArgs(args)
					if err != nil {
						return err
					}
					if args[0] == "app-stat" {
						return json.NewEncoder(out).Encode(map[string]any{"size": size, "modified_ns": "123"})
					}
					if args[0] != "app-read" {
						return errors.New("non-read command prohibited")
					}
					if err := json.NewEncoder(out).Encode(liveMediaMetadata{Size: size, ModifiedNS: "123", Length: size}); err != nil {
						return err
					}
					count := size
					if failure == "short" {
						count--
					}
					if failure == "extra" {
						count++
					}
					if _, err := out.Write(bytes.Repeat([]byte{'x'}, int(count))); err != nil {
						return err
					}
					switch failure {
					case "exit":
						return errors.New("synthetic exit 1")
					case "generation":
						f.a.mu.Lock()
						f.a.invalidateLiveMediaUnsafe(f.id)
						f.a.mu.Unlock()
					case "transport":
						f.a.mu.Lock()
						f.a.devices[f.id].Connection = "network"
						f.a.mu.Unlock()
					}
					return nil
				})
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					f.a.handleLiveApps(w, r, f.id, "download", r.URL.Query())
				}))
				defer server.Close()
				client := &http.Client{Timeout: 5 * time.Second}
				request, _ := http.NewRequest("GET", server.URL+"/?category=apps&app=org.a&path=file", nil)
				if size > 0 {
					request.Header.Set("Range", "bytes=0-"+strconv.FormatInt(size-1, 10))
				}
				response, err := client.Do(request)
				complete := false
				if err == nil {
					body, readErr := io.ReadAll(response.Body)
					response.Body.Close()
					complete = (response.StatusCode == 200 || response.StatusCode == 206) && readErr == nil && int64(len(body)) == size
				}
				server.Close()
				if complete != (failure == "ok") {
					t.Fatalf("complete=%v err=%v", complete, err)
				}
			})
		}
	}
}

type liveAppsObservedWriter struct {
	*httptest.ResponseRecorder
	written chan int
}

func (w *liveAppsObservedWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(data)
	w.written <- n
	return n, err
}

func TestLiveAppsLastByteAndLeaseWaitForExit(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(strconv.FormatBool(failure), func(t *testing.T) {
			f := newLiveAppsFixture(t)
			gate, done, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
			f.a.streamCmdRunner = liveAppsStreamRunner(func(ctx context.Context, bin string, args, _ []string, out, _ io.Writer) error {
				if bin != f.a.liveMediaTool() {
					return errors.New("unexpected tool")
				}
				ops, err := liveAppsArgs(args)
				if err != nil {
					return err
				}
				if ops[0] == "app-stat" {
					return json.NewEncoder(out).Encode(map[string]any{"size": 8, "modified_ns": "123"})
				}
				if ops[0] != "app-read" {
					return errors.New("non-read prohibited")
				}
				defer close(exited)
				if err := json.NewEncoder(out).Encode(liveMediaMetadata{Size: 8, ModifiedNS: "123", Length: 8}); err != nil {
					return err
				}
				if _, err := io.WriteString(out, "12345678"); err != nil {
					return err
				}
				select {
				case <-gate:
				case <-ctx.Done():
					return ctx.Err()
				}
				if failure {
					return errors.New("exit 1")
				}
				return nil
			})
			w := &liveAppsObservedWriter{httptest.NewRecorder(), make(chan int, 4)}
			r := httptest.NewRequest("GET", "/?category=apps&app=org.a&path=file", nil)
			go func() {
				defer close(done)
				defer func() {
					got := recover()
					if failure && got != http.ErrAbortHandler || !failure && got != nil {
						t.Errorf("unexpected panic: %v", got)
					}
				}()
				f.a.handleLiveApps(w, r, f.id, "download", r.URL.Query())
			}()
			select {
			case n := <-w.written:
				if n != 7 {
					t.Errorf("sent %d before exit; want 7", n)
				}
			case <-time.After(5 * time.Second):
				t.Error("prefix not streamed")
			}
			select {
			case n := <-w.written:
				t.Errorf("premature last byte: %d", n)
			default:
			}
			f.a.mu.RLock()
			if f.a.liveMediaReaders[f.id] != 1 || f.a.connectionTasks < 1 {
				t.Error("lease released before exit")
			}
			f.a.mu.RUnlock()
			close(gate)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("helper did not exit")
			}
			select {
			case <-exited:
			default:
				t.Fatal("handler ended before helper")
			}
			want := 8
			if failure {
				want = 7
			}
			if w.Body.Len() != want {
				t.Fatal("wrong body size", w.Body.Len())
			}
		})
	}
}

func TestLiveAppsOutputLimitCancelsHelper(t *testing.T) {
	f := newLiveAppsFixture(t)
	exited := make(chan struct{})
	f.a.streamCmdRunner = liveAppsStreamRunner(func(ctx context.Context, bin string, args, _ []string, out, _ io.Writer) error {
		defer close(exited)
		if bin != f.a.liveMediaTool() {
			return errors.New("unexpected tool")
		}
		if _, err := liveAppsArgs(args); err != nil {
			return err
		}
		if _, err := out.Write(bytes.Repeat([]byte{'x'}, 4096)); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	})
	d, release, err := f.a.acquireLiveMedia(f.id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := f.a.liveAppsOutput(context.Background(), d, 16, "apps"); err == nil {
		t.Fatal("oversized output accepted")
	}
	select {
	case <-exited:
	default:
		t.Fatal("oversized helper retained")
	}
}

func TestLiveAppsUnavailableAndHeadJSON(t *testing.T) {
	f := newLiveAppsFixture(t)
	for _, op := range []string{"apps", "list"} {
		query := "category=apps"
		if op == "list" {
			query += "&app=org.a"
		}
		w := f.request("HEAD", op, query, "")
		if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Type") != "application/json" {
			t.Fatal(op, w.Code)
		}
	}
	if len(f.calls) != 0 {
		t.Fatal("HEAD enumeration started a helper", f.calls)
	}
	f.a.runtimeConfig.LiveMediaTool = filepath.Join(t.TempDir(), "missing-app-tool")
	liveAppsRequireCode(t, f.request("GET", "apps", "category=apps", ""), 503, "live_unavailable")
	if w := f.request("GET", "app-icon", "app=org.a", ""); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatal("missing icon tool", w.Code)
	}
}

func TestLiveAppsMetadataValidation(t *testing.T) {
	for _, raw := range []string{`{}`, `{"size":null,"modified_ns":"123"}`, `{"size":-1,"modified_ns":"123"}`, `{"size":1,"modified_ns":123}`, `{"size":1,"modified_ns":""}`, `{"size":1,"modified_ns":"-1"}`, `{"size":1,"modified_ns":"18446744073709551616"}`, `{"size":1,"modified_ns":"123","length":1}`, `{"size":1,"size":2,"modified_ns":"123"}`} {
		f := newLiveAppsFixture(t)
		f.a.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) { return []byte(raw), nil }
		liveAppsRequireCode(t, f.request("GET", "download", "category=apps&app=org.a&path=file", ""), 502, "live_read_failed")
	}
	for _, raw := range []string{`{"size":1,"modified_ns":"124","length":1}`, `{"size":1,"modified_ns":"123","length":2}`, `{"size":1,"modified_ns":"123"}`, strings.Repeat("x", 4097)} {
		f := newLiveAppsFixture(t)
		f.payload = []byte{'x'}
		original := f.a.cmdRunner
		f.a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
			data, err := original(ctx, bin, args, env)
			ops, _ := liveAppsArgs(args)
			if ops[0] == "app-read" {
				data = []byte(raw + "\nx")
			}
			return data, err
		}
		w := f.request("GET", "download", "category=apps&app=org.a&path=file", "")
		if w.Code != 409 && w.Code != 502 {
			t.Fatal("invalid read header accepted", w.Code)
		}
	}
}

func liveAppsLargePNG(data []byte) []byte {
	data = bytes.Clone(data)
	binary.BigEndian.PutUint32(data[16:20], 100000)
	binary.BigEndian.PutUint32(data[20:24], 100000)
	binary.BigEndian.PutUint32(data[29:33], crc32.ChecksumIEEE(data[12:29]))
	return data
}

func TestLiveAppsIconAndPreview(t *testing.T) {
	f := newLiveAppsFixture(t)
	for _, method := range []string{"GET", "HEAD"} {
		w := f.request(method, "app-icon", "app=org.a", "")
		if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Cache-Control") != "no-store" || method == "HEAD" && w.Body.Len() != 0 || method == "GET" && !bytes.Equal(w.Body.Bytes(), f.payload) {
			t.Fatal(w.Code, w.Header())
		}
	}
	w := f.request("GET", "preview", "category=apps&app=org.a&path=file.png", "bytes=0-7")
	if w.Code != 206 || !bytes.Equal(w.Body.Bytes(), f.payload[:8]) || w.Header().Get("Content-Type") != "image/png" {
		t.Fatal(w.Code, w.Body)
	}
	if got := f.calls[len(f.calls)-1]; got[0] != "app-read" || got[3] != "0" || got[4] != strconv.Itoa(len(f.payload)) {
		t.Fatal("preview was not fully verified", got)
	}
	for _, name := range []string{"file.html", "file.svg", "file.txt", "file.mp4", "file.heic", "file.webp"} {
		liveAppsRequireCode(t, f.request("GET", "preview", "category=apps&app=org.a&path="+name, ""), 415, "live_unsupported")
	}
	original := bytes.Clone(f.payload)
	for _, data := range [][]byte{nil, []byte("not PNG"), original[:12], liveAppsLargePNG(original), bytes.Repeat([]byte{'x'}, liveAppsIconLimit+1)} {
		f.payload = data
		if w := f.request("GET", "app-icon", "category=apps&app=org.a", ""); w.Code != 204 || w.Body.Len() != 0 {
			t.Fatal("icon fallback", w.Code)
		}
		liveAppsRequireCode(t, f.request("GET", "preview", "category=apps&app=org.a&path=file.png", ""), 415, "live_unsupported")
	}
	f.payload = original
	originalRunner := f.a.cmdRunner
	f.a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
		data, err := originalRunner(ctx, bin, args, env)
		ops, _ := liveAppsArgs(args)
		if ops[0] == "app-icon" {
			err = errors.New("exit 1")
		}
		return data, err
	}
	if w := f.request("GET", "app-icon", "app=org.a", ""); w.Code != 204 {
		t.Fatal(w.Code)
	}
}

func TestLiveAppsPreviewExactAndBounded(t *testing.T) {
	for _, mode := range []string{"short", "extra", "exit", "too-large"} {
		f := newLiveAppsFixture(t)
		original := f.a.cmdRunner
		f.a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
			data, err := original(ctx, bin, args, env)
			ops, _ := liveAppsArgs(args)
			if ops[0] == "app-stat" && mode == "too-large" {
				return json.Marshal(map[string]any{"size": liveAppsPreviewLimit + 1, "modified_ns": "123"})
			}
			if ops[0] == "app-read" {
				switch mode {
				case "short":
					data = data[:len(data)-1]
				case "extra":
					data = append(data, 0)
				case "exit":
					err = errors.New("exit 1")
				}
			}
			return data, err
		}
		w := f.request("GET", "preview", "category=apps&app=org.a&path=file.png", "")
		if mode == "too-large" {
			liveAppsRequireCode(t, w, 415, "live_unsupported")
		} else {
			liveAppsRequireCode(t, w, 502, "live_read_failed")
		}
		if w.Header().Get("Content-Type") == "image/png" {
			t.Fatal("failed preview committed image headers")
		}
	}
}

func TestLiveAppsBusyAndCancellation(t *testing.T) {
	f := newLiveAppsFixture(t)
	for _, busy := range []map[string]bool{f.a.backupInProgress, f.a.checkInProgress} {
		busy[f.id] = true
		liveAppsRequireCode(t, f.request("GET", "list", "category=apps&app=org.a", ""), 409, "live_busy")
		delete(busy, f.id)
	}
	f.a.pairingInProgress = map[string]bool{f.id: true}
	liveAppsRequireCode(t, f.request("GET", "list", "category=apps&app=org.a", ""), 409, "live_busy")
	delete(f.a.pairingInProgress, f.id)
	f.a.liveMediaReaders = map[string]int{f.id: 3}
	liveAppsRequireCode(t, f.request("GET", "list", "category=apps&app=org.a", ""), 409, "live_busy")
	delete(f.a.liveMediaReaders, f.id)
	if len(f.calls) != 0 {
		t.Fatal("busy device reached helper")
	}
	_, release, err := f.a.acquireLiveMedia(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := f.a.acquireDeviceOp(f.id); err == nil {
		t.Fatal("write operation admitted during read lease")
	}
	release()
	release()
	started := make(chan struct{})
	f.a.cmdRunner = func(ctx context.Context, bin string, args, _ []string) ([]byte, error) {
		if bin != f.a.liveMediaTool() {
			return nil, errors.New("unexpected tool")
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 90*time.Second {
			return nil, errors.New("unbounded helper context")
		}
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Downloads retain request cancellation; background listings are covered separately.
	r := httptest.NewRequest("GET", "/?category=apps&app=org.a&path=file", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); f.a.handleLiveApps(w, r, f.id, "download", r.URL.Query()) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("helper never started")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not release helper")
	}
	liveAppsRequireCode(t, w, 502, "live_read_failed")
	f.assertReleased(t)
}
