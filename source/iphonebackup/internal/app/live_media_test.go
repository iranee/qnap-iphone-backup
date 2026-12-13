package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func liveMediaFixture(t *testing.T) (*application, string, *[]string) {
	t.Helper()
	a, _, _, _ := sharedDirectoryFixture(t)
	liveBackgroundTestLifetime(t, a)
	id := strings.Repeat("a", 40)
	a.devices[id] = &device{UDID: id, Name: "合成手机", IsOnline: true, Connection: "usb"}
	a.configs[id] = a.defaultBackupConfig(id, "合成手机")
	// 实时读取只对已登记的设备开放。
	a.configs[id].RegistrationState = registrationRegistered
	for backend := range a.connectionServices {
		a.connectionServices[backend].health = "healthy"
		a.connectionServices[backend].phase = "idle"
	}
	a.runtimeConfig.ToolsDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(a.runtimeConfig.ToolsDir, "idevicemedia"), []byte("synthetic only"), 0700); err != nil {
		t.Fatal(err)
	}
	var picture bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 640, 480))
	img.Set(0, 0, color.RGBA{255, 100, 50, 255})
	if err := png.Encode(&picture, img); err != nil {
		t.Fatal(err)
	}
	payload := picture.Bytes()
	calls := []string{}
	a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
		if bin != a.liveMediaTool() {
			return nil, errors.New("non-media command prohibited")
		}
		at := -1
		for i, arg := range args {
			if arg == "list" || arg == "stat" || arg == "read" {
				at = i
				break
			}
		}
		if at < 0 {
			return nil, errors.New("missing operation")
		}
		args = args[at:]
		calls = append(calls, args[0])
		switch args[0] {
		case "list":
			items := make([]liveMediaItem, 95)
			for i := range items {
				items[i] = liveMediaItem{Path: fmt.Sprintf("DCIM/100APPLE/test-%03d.png", i), Name: fmt.Sprintf("test-%03d.png", i), Kind: "file", Size: int64(len(payload)), Modified: "2026-11-30T01:00:00Z", Media: "photos"}
			}
			return json.Marshal(map[string]any{"items": items, "directories": []liveMediaDirectory{{Path: "DCIM/100APPLE", Name: "100APPLE"}, {Path: "DCIM/143APPLE", Name: "143APPLE"}, {Path: "DCIM/2APPLE", Name: "2APPLE"}}})
		case "stat":
			return json.Marshal(liveMediaMetadata{Size: int64(len(payload)), ModifiedNS: "123"})
		case "read":
			start, e1 := strconv.ParseInt(args[2], 10, 64)
			count, e2 := strconv.ParseInt(args[3], 10, 64)
			if e1 != nil || e2 != nil || start < 0 || count < 0 || start+count > int64(len(payload)) {
				return nil, errors.New("invalid synthetic range")
			}
			header, _ := json.Marshal(liveMediaMetadata{Size: int64(len(payload)), ModifiedNS: "123", Length: count})
			return append(append(header, '\n'), payload[start:start+count]...), nil
		}
		return nil, errors.New("unsupported synthetic operation")
	}
	return a, id, &calls
}

func liveMediaRequest(a *application, id, op, query, byteRange string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/api/devices/"+id+"/live-files/"+op+"?category=photos"+query, nil)
	if byteRange != "" {
		r.Header.Set("Range", byteRange)
	}
	return liveBackgroundPollRequest(http.HandlerFunc(a.handleLiveMedia), r)
}

func TestLiveMediaAlbums(t *testing.T) {
	a, id, calls := liveMediaFixture(t)
	var page struct {
		Items    []liveMediaItem  `json:"items"`
		Albums   []liveMediaAlbum `json:"albums"`
		Total    int              `json:"total"`
		Revision string           `json:"revision"`
	}
	w := liveMediaRequest(a, id, "photo-library", "&album=folders", "")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Items) != 0 || page.Total != 0 || len(page.Albums) != 3 {
		t.Fatalf("album directory page: %d %s", w.Code, w.Body)
	}
	if page.Albums[0].ID != "DCIM/100APPLE" || page.Albums[0].Count != 95 || page.Albums[1].Count != 0 {
		t.Fatalf("album counts/empty directory: %+v", page.Albums)
	}
	for _, tc := range []struct {
		album         string
		status, total int
	}{
		{"DCIM/100APPLE", 200, 95}, {"DCIM/143APPLE", 200, 0}, {"DCIM/2APPLE", 200, 0},
		{"DCIM/absent", 404, 0}, {"DCIM/../escape", 400, 0}, {"DCIM/100APPLE/nested", 400, 0},
	} {
		w = liveMediaRequest(a, id, "photo-library", "&album="+url.QueryEscape(tc.album), "")
		if w.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.album, w.Code, w.Body)
		}
		if tc.status == 200 && (json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Total != tc.total) {
			t.Fatalf("album filter: %s", w.Body)
		}
	}
	if len(*calls) != 1 {
		t.Fatalf("album navigation should reuse snapshot: %v", *calls)
	}
}

func TestLiveMediaAlbumDirectoryValidation(t *testing.T) {
	for _, dirs := range [][]liveMediaDirectory{
		nil, {}, {{Path: "DCIM/100APPLE", Name: "wrong"}},
		{{Path: "DCIM/100APPLE", Name: "100APPLE"}, {Path: "DCIM/100APPLE", Name: "100APPLE"}},
		{{Path: "DCIM/../escape", Name: "escape"}}, {{Path: "DCIM/100APPLE/child", Name: "child"}},
	} {
		t.Run(fmt.Sprint(dirs), func(t *testing.T) {
			a, id, _ := liveMediaFixture(t)
			original := a.cmdRunner
			a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
				data, err := original(ctx, bin, args, env)
				if err != nil || !argsHas(args, "list") {
					return data, err
				}
				var reply map[string]any
				if err = json.Unmarshal(data, &reply); err != nil {
					return nil, err
				}
				reply["directories"] = dirs
				return json.Marshal(reply)
			}
			w := liveMediaRequest(a, id, "photo-library", "&album=folders", "")
			if w.Code != 502 {
				t.Fatalf("invalid directories accepted: %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestLiveMediaExplicitToolPath(t *testing.T) {
	a, _, _ := liveMediaFixture(t)
	original := a.liveMediaTool()
	a.runtimeConfig.LiveMediaTool = filepath.Join(t.TempDir(), "idevicemedia")
	if a.liveMediaAvailable() || a.liveMediaTool() == original {
		t.Fatal("显式媒体工具缺失时不得改用其他路径")
	}
	if err := os.WriteFile(a.runtimeConfig.LiveMediaTool, []byte("synthetic only"), 0700); err != nil {
		t.Fatal(err)
	}
	if !a.liveMediaAvailable() {
		t.Fatal("显式媒体工具未生效")
	}
}

func TestLiveMediaPaginationAndFingerprint(t *testing.T) {
	a, id, calls := liveMediaFixture(t)
	w := liveMediaRequest(a, id, "photo-library", "", "")
	var first struct {
		Items    []liveMediaItem `json:"items"`
		Total    int             `json:"total"`
		Next     string          `json:"next"`
		Revision string          `json:"revision"`
		Upload   bool            `json:"upload"`
		Delete   bool            `json:"delete"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &first) != nil || len(first.Items) != 90 || first.Total != 95 || first.Next != "90" || first.Upload || first.Delete {
		t.Fatalf("first page: %d %s", w.Code, w.Body)
	}
	w = liveMediaRequest(a, id, "photo-library", "&after=90&revision="+first.Revision, "")
	var last struct {
		Items []liveMediaItem `json:"items"`
		Next  string          `json:"next"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &last) != nil || len(last.Items) != 5 || last.Next != "" || len(*calls) != 1 {
		t.Fatalf("last page/cache: %d %s %v", w.Code, w.Body, *calls)
	}
	w = liveMediaRequest(a, id, "photo-library", "&after=90&revision="+strings.Repeat("0", 64), "")
	if w.Code != 409 {
		t.Fatal("stale cursor accepted", w.Code)
	}
	w = liveMediaRequest(a, id, "photo-library", "&q=094", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"total":1`) {
		t.Fatal("filename filter", w.Code, w.Body)
	}
	w = liveMediaRequest(a, id, "photo-library", "&album=videos", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatal("video filter", w.Code, w.Body)
	}
	w = liveMediaRequest(a, id, "photo-library", "&refresh=1", "")
	if w.Code != 200 || len(*calls) != 2 {
		t.Fatal("explicit refresh", w.Code, *calls)
	}
	if a.connectionTasks != 0 || len(a.liveMediaReaders) != 0 {
		t.Fatal("read ownership leaked")
	}
}

func TestLiveMediaReadOnlyBoundary(t *testing.T) {
	a, id, calls := liveMediaFixture(t)
	for _, method := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		w := httptest.NewRecorder()
		a.handleLiveMedia(w, httptest.NewRequest(method, "/api/devices/"+id+"/live-files/list?category=photos", nil))
		if w.Code != 405 {
			t.Fatal(method, w.Code)
		}
	}
	for _, op := range []string{"upload", "delete", "rename", "mkdir", "archive"} {
		if w := liveMediaRequest(a, id, op, "", ""); w.Code != 404 {
			t.Fatal(op, w.Code)
		}
	}
	for _, name := range []string{"/DCIM/a.jpg", "DCIM/../a.jpg", "DCIM//a.jpg", "DCIM/a/../../a.jpg", "DCIM/a\\b.jpg", "DCIM/a\nb.jpg", "Documents/a.jpg", "DCIM/a.txt", "DCIM/a/b/c/d.jpg"} {
		w := liveMediaRequest(a, id, "download", "&path="+url.QueryEscape(name), "")
		if w.Code != 400 {
			t.Fatal(name, w.Code)
		}
	}
	for _, query := range []string{"&category=photos", "&app=private", "&unknown=1", "&path=x&path=y", "&photo=2"} {
		if w := liveMediaRequest(a, id, "list", query, ""); w.Code != 400 {
			t.Fatal(query, w.Code)
		}
	}
	if len(*calls) != 0 {
		t.Fatal("invalid request reached phone helper", *calls)
	}
}

func TestLiveMediaRangeAndThumbnail(t *testing.T) {
	a, id, _ := liveMediaFixture(t)
	query := "&path=DCIM/100APPLE/test-000.png&photo=1"
	full := liveMediaRequest(a, id, "download", query, "")
	if full.Code != 200 || !strings.HasPrefix(full.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal(full.Code, full.Header())
	}
	for _, op := range []string{"preview", "download"} {
		w := liveMediaRequest(a, id, op, query, "bytes=0-7")
		if w.Code != 206 || !bytes.Equal(w.Body.Bytes(), full.Body.Bytes()[:8]) || w.Header().Get("Accept-Ranges") != "bytes" {
			t.Fatal(op, w.Code, w.Body)
		}
		w = liveMediaRequest(a, id, op, query, "bytes=-8")
		if w.Code != 206 || !bytes.Equal(w.Body.Bytes(), full.Body.Bytes()[full.Body.Len()-8:]) {
			t.Fatal("suffix", op, w.Code)
		}
	}
	for _, value := range []string{"bytes=999999999-", "bytes=0-1,2-3", "bytes=-0", "bytes=8-2", "bytes=+1-2", "x=0-3", "bytes=0-999999999999999999999999"} {
		w := liveMediaRequest(a, id, "preview", query, value)
		if w.Code != 416 {
			t.Fatal(value, w.Code)
		}
	}
	w := liveMediaRequest(a, id, "thumbnail", query, "")
	cfg, format, err := image.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
	if w.Code != 200 || err != nil || format != "jpeg" || cfg.Width != 320 || cfg.Height != 240 || w.Body.Len() > 256<<10 {
		t.Fatal("thumbnail", w.Code, cfg, format, err)
	}
	if a.connectionTasks != 0 || len(a.liveMediaReaders) != 0 {
		t.Fatal("media lease leaked")
	}
}

func TestLiveMediaPreviewNeedsSlotBeyondThumbnails(t *testing.T) {
	a, id, _ := liveMediaFixture(t)
	var releases []func()
	for range 3 {
		_, release, err := a.acquireLiveMedia(id)
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
		t.Cleanup(release)
	}
	w := liveMediaRequest(a, id, "preview", "&path=DCIM/a.png", "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "api.busy") {
		t.Fatal("full thumbnail readers must explain the rejected preview", w.Code, w.Body.String())
	}
	releases[2]()
	if w = liveMediaRequest(a, id, "preview", "&path=DCIM/a.png", ""); w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" {
		t.Fatal("two thumbnail readers must leave a usable preview slot", w.Code)
	}
}

func TestLiveMediaBusyCancellationAndChangedHeader(t *testing.T) {
	a, id, _ := liveMediaFixture(t)
	a.backupInProgress[id] = true
	if w := liveMediaRequest(a, id, "list", "", ""); w.Code != 409 {
		t.Fatal("backup not exclusive", w.Code)
	}
	delete(a.backupInProgress, id)
	a.checkInProgress[id] = true
	if w := liveMediaRequest(a, id, "list", "", ""); w.Code != 409 {
		t.Fatal("check not exclusive", w.Code)
	}
	delete(a.checkInProgress, id)
	a.configs[id].AutoBackupEnabled = true
	_, release, err := a.acquireLiveMedia(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := a.acquireDeviceOp(id); err == nil {
		t.Fatal("write entered an active media read")
	}
	if a.tryBeginAutoBackupCheck(id) {
		t.Fatal("scheduler entered an active media read")
	}
	release()
	release()
	if a.connectionTasks != 0 || len(a.liveMediaReaders) != 0 {
		t.Fatal("release must be idempotent")
	}
	original := a.cmdRunner
	a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
		data, err := original(ctx, bin, args, env)
		if argsHas(args, "read") {
			data = bytes.Replace(data, []byte(`"modified_ns":"123"`), []byte(`"modified_ns":"124"`), 1)
		}
		return data, err
	}
	if w := liveMediaRequest(a, id, "preview", "&path=DCIM/a.png", ""); w.Code != 409 {
		t.Fatal("changed source not rejected", w.Code)
	}
	a.cmdRunner = func(ctx context.Context, _ string, _, _ []string) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	reader, closeRead := a.openLiveMediaOutput(ctx, a.devices[id], "list")
	cancel()
	if _, err := io.ReadAll(reader); err == nil {
		t.Fatal("cancellation became success")
	}
	closeRead()
	if a.connectionTasks != 0 {
		t.Fatal("cancelled command retained connection")
	}
}

func requireMediaAbort(t *testing.T, run func()) {
	t.Helper()
	defer func() {
		if got := recover(); got != http.ErrAbortHandler {
			t.Errorf("wanted AbortHandler, got %v", got)
		}
	}()
	run()
}

// An error after all advertised bytes is not success. Also check real HTTP
// framing, not only ResponseRecorder (which does not enforce Content-Length).
func TestLiveMediaHTTPIncompleteNeverSucceeds(t *testing.T) {
	for _, size := range []int64{0, 1, 128 << 10} {
		for _, failure := range []string{"ok", "changed", "short", "extra"} {
			if size == 0 && failure == "short" {
				continue
			}
			t.Run(fmt.Sprintf("%d/%s", size, failure), func(t *testing.T) {
				a, id, _ := liveMediaFixture(t)
				a.streamCmdRunner = streamRunnerFunc(func(_ context.Context, _ string, args, _ []string, out, _ io.Writer) error {
					if argsHas(args, "stat") {
						return json.NewEncoder(out).Encode(liveMediaMetadata{Size: size, ModifiedNS: "123"})
					}
					if !argsHas(args, "read") {
						return errors.New("only synthetic stat/read allowed")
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
					if _, err := out.Write(bytes.Repeat([]byte{42}, int(count))); err != nil {
						return err
					}
					if failure == "changed" {
						return errLiveMediaChanged
					}
					return nil
				})
				server := httptest.NewServer(http.HandlerFunc(a.handleLiveMedia))
				defer server.Close()
				client := &http.Client{Timeout: 5 * time.Second}
				response, err := client.Get(server.URL + "/api/devices/" + id + "/live-files/download?category=photos&path=DCIM/a.jpg")
				complete := false
				if err == nil {
					body, readErr := io.ReadAll(response.Body)
					response.Body.Close()
					complete = response.StatusCode == 200 && readErr == nil && int64(len(body)) == size
				}
				if complete != (failure == "ok") {
					t.Fatalf("complete=%v, error=%v", complete, err)
				}
				server.Close()
				a.mu.RLock()
				defer a.mu.RUnlock()
				if len(a.liveMediaReaders) != 0 || a.connectionTasks != 0 {
					t.Fatal("lease leaked")
				}
			})
		}
	}
}

func TestLiveMediaLastByteHeldUntilExit(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(strconv.FormatBool(failure), func(t *testing.T) {
			a, id, _ := liveMediaFixture(t)
			written := make(chan int, 4)
			gate, done := make(chan struct{}), make(chan struct{})
			a.streamCmdRunner = streamRunnerFunc(func(_ context.Context, _ string, args, _ []string, out, _ io.Writer) error {
				meta := liveMediaMetadata{Size: 8, ModifiedNS: "123", Length: 8}
				if err := json.NewEncoder(out).Encode(meta); err != nil {
					return err
				}
				if argsHas(args, "read") {
					if _, err := io.WriteString(out, "12345678"); err != nil {
						return err
					}
					<-gate
					if failure {
						return errLiveMediaChanged
					}
				}
				return nil
			})
			w := &liveMediaObservedWriter{ResponseRecorder: httptest.NewRecorder(), written: written}
			go func() {
				defer close(done)
				defer func() {
					got := recover()
					if failure && got != http.ErrAbortHandler || !failure && got != nil {
						t.Errorf("unexpected panic: %v", got)
					}
				}()
				a.handleLiveMedia(w, httptest.NewRequest("GET", "/api/devices/"+id+"/live-files/download?category=photos&path=DCIM/a.jpg", nil))
			}()
			select {
			case n := <-written:
				if n != 7 {
					t.Errorf("sent %d bytes before exit, wanted 7", n)
				}
			case <-time.After(5 * time.Second):
				t.Error("prefix not streamed")
			}
			select {
			case n := <-written:
				t.Errorf("premature tail: %d", n)
			default:
			}
			close(gate)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("helper did not exit")
			}
			want := 8
			if failure {
				want = 7
			}
			if w.Body.Len() != want {
				t.Fatal("wrong final response size", w.Body.Len(), want)
			}
		})
	}
}

type liveMediaObservedWriter struct {
	*httptest.ResponseRecorder
	written chan int
}

func (w *liveMediaObservedWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(data)
	w.written <- n
	return n, err
}

func TestLiveMediaProbeAndThumbnailExactEOF(t *testing.T) {
	for _, op := range []string{"preview", "thumbnail"} {
		for _, failure := range []string{"changed", "short", "extra"} {
			t.Run(op+"/"+failure, func(t *testing.T) {
				a, id, _ := liveMediaFixture(t)
				original := a.cmdRunner
				a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
					data, err := original(ctx, bin, args, env)
					if argsHas(args, "read") {
						switch failure {
						case "short":
							data = data[:len(data)-1]
						case "extra":
							data = append(data, 1)
						case "changed":
							err = errLiveMediaChanged
						}
					}
					return data, err
				}
				requireMediaAbort(t, func() { liveMediaRequest(a, id, op, "&path=DCIM/a.png", "") })
				if len(a.liveMediaReaders) != 0 || a.connectionTasks != 0 {
					t.Fatal("lease leaked")
				}
			})
		}
	}
}

func TestLiveMediaHeadDoesNotRead(t *testing.T) {
	a, id, calls := liveMediaFixture(t)
	for _, op := range []string{"preview", "download", "thumbnail", "list", "photo-library"} {
		for _, byteRange := range []string{"", "bytes=0-7"} {
			*calls = nil
			query := ""
			if op != "list" && op != "photo-library" {
				query = "&path=DCIM/a.png"
			}
			r := httptest.NewRequest("HEAD", "/api/devices/"+id+"/live-files/"+op+"?category=photos"+query, nil)
			r.Header.Set("Range", byteRange)
			w := httptest.NewRecorder()
			a.handleLiveMedia(w, r)
			if w.Code != 200 && w.Code != 206 || w.Body.Len() != 0 {
				t.Fatal(op, w.Code, w.Body)
			}
			want := "stat"
			if query == "" {
				want = ""
			}
			if strings.Join(*calls, ",") != want {
				t.Fatal(op, *calls)
			}
		}
	}
}

func TestLiveMediaMutualExclusion(t *testing.T) {
	a, id, _ := liveMediaFixture(t)
	a.configs[id].AutoBackupEnabled = true
	_, release, err := a.acquireLiveMedia(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, automatic := range []bool{false, true} {
		if _, err := a.beginBackupJob(id, "", "", automatic); !errors.Is(err, errDeviceBusy) {
			t.Fatal("backup admitted", automatic, err)
		}
	}
	if _, _, _, err := a.acquireDeviceOp(id); err == nil {
		t.Fatal("restore/encryption admitted")
	}
	if err := a.Restore(context.Background(), id, "", restoreOptions{}); err == nil {
		t.Fatal("restore entered media lease")
	}
	if err := a.SetBackupEncryption(context.Background(), id, false, "synthetic-password"); err == nil {
		t.Fatal("encryption entered media lease")
	}
	if _, err := a.removeDevice(id); !errors.Is(err, errDeviceBusy) {
		t.Fatal("removal admitted", err)
	}
	if !a.deviceRemovalBusyUnsafe(id) || a.tryBeginAutoBackupCheck(id) {
		t.Fatal("network registration/scheduler admitted")
	}
	release()
	if !a.tryBeginAutoBackupCheck(id) {
		t.Fatal("enabled scheduler did not resume")
	}
	if _, _, err := a.acquireLiveMedia(id); err == nil {
		t.Fatal("reader admitted during scheduler check")
	}
	delete(a.checkInProgress, id)
	a.networkRegistrations = map[string]bool{id: true}
	if _, _, err := a.acquireLiveMedia(id); err == nil {
		t.Fatal("reader admitted during network registration")
	}
	delete(a.networkRegistrations, id)
	_, _, endOp, err := a.acquireDeviceOp(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.acquireLiveMedia(id); err == nil {
		t.Fatal("reader admitted during device operation")
	}
	endOp()
	job, err := a.beginBackupJob(id, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.acquireLiveMedia(id); err == nil {
		t.Fatal("reader admitted during automatic backup")
	}
	job.cancel(nil)
	job.release()
}

func TestLiveMediaLeaseWaitsForHelperExit(t *testing.T) {
	a, id, _ := liveMediaFixture(t)
	original := a.cmdRunner
	started, exit, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	a.streamCmdRunner = streamRunnerFunc(func(ctx context.Context, bin string, args, env []string, out, _ io.Writer) error {
		data, err := original(ctx, bin, args, env)
		if err != nil {
			return err
		}
		if _, err := out.Write(data); err != nil {
			return err
		}
		if argsHas(args, "read") {
			close(started)
			<-exit
		}
		return nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		defer close(done)
		defer func() {
			if got := recover(); got != nil && got != http.ErrAbortHandler {
				t.Errorf("unexpected panic %v", got)
			}
		}()
		r := httptest.NewRequest("GET", "/api/devices/"+id+"/live-files/download?category=photos&path=DCIM/a.png", nil).WithContext(ctx)
		a.handleLiveMedia(httptest.NewRecorder(), r)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("helper not started")
	}
	cancel()
	a.mu.RLock()
	leased := a.liveMediaReaders[id] == 1
	a.mu.RUnlock()
	if !leased {
		t.Error("lease released before command exit")
	}
	if _, _, _, err := a.acquireDeviceOp(id); err == nil {
		t.Error("write overlapped child")
	}
	close(exit)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not finish")
	}
	if len(a.liveMediaReaders) != 0 || a.connectionTasks != 0 {
		t.Fatal("lease leaked after exit")
	}
}

func TestLiveMediaCacheConnectionIdentity(t *testing.T) {
	for _, change := range []string{"usb-reconnect", "wifi-grace", "transport", "unknown", "other-device", "other-reconnect", "unchanged", "remove"} {
		t.Run(change, func(t *testing.T) {
			a, id, calls := liveMediaFixture(t)
			if change == "wifi-grace" {
				a.devices[id].Connection = connectTypeNetwork
			}
			w := liveMediaRequest(a, id, "list", "", "")
			var first struct {
				Revision string `json:"revision"`
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &first) != nil {
				t.Fatal(w.Code)
			}
			now := time.Now()
			online := map[string]*device{id: cloneDevice(a.devices[id])}
			switch change {
			case "usb-reconnect", "wifi-grace":
				a.applyPresenceSnapshotValid(nil, nil, now, [2]bool{true, true}, 0)
				a.applyPresenceSnapshotValid(online, online, now.Add(time.Second), [2]bool{true, true}, 0)
			case "transport":
				online[id].Connection = connectTypeNetwork
				a.applyPresenceSnapshotValid(online, online, now, [2]bool{true, true}, 0)
			case "unknown":
				a.applyPresenceSnapshotValid(nil, nil, now, [2]bool{}, 0)
				a.applyPresenceSnapshotValid(online, online, now.Add(time.Second), [2]bool{true, true}, 0)
			case "other-device":
				id = strings.Repeat("b", 40)
				a.devices[id] = &device{UDID: id, IsOnline: true, Connection: connectTypeUSB}
				a.configs[id] = a.defaultBackupConfig(id, "other")
				a.configs[id].RegistrationState = registrationRegistered
			case "other-reconnect":
				other := strings.Repeat("b", 40)
				both := map[string]*device{id: online[id], other: {UDID: other, IsOnline: true, Connection: connectTypeUSB}}
				a.applyPresenceSnapshotValid(both, nil, now, [2]bool{true, true}, 0)
				a.applyPresenceSnapshotValid(online, nil, now.Add(time.Second), [2]bool{true, true}, 0)
				a.applyPresenceSnapshotValid(both, nil, now.Add(2*time.Second), [2]bool{true, true}, 0)
			case "unchanged":
				a.applyPresenceSnapshotValid(online, online, now, [2]bool{true, true}, 0)
			case "remove":
				if _, err := a.removeDevice(id); err != nil {
					t.Fatal(err)
				}
				if _, ok := a.liveMediaSnapshots[id]; ok {
					t.Fatal("removed cache survived")
				}
				// 已移除的设备不能靠“恢复”回来，也读不到手机；只能重新登记。
				if err := a.restoreRemovedDevice(id); !errors.Is(err, errDiscoveryRequired) {
					t.Fatal("removed device restored without discovery", err)
				}
				a.applyPresenceSnapshotValid(online, online, now, [2]bool{true, true}, 0)
				if w := liveMediaRequest(a, id, "list", "", ""); w.Code == 200 || len(*calls) != 1 {
					t.Fatal("removed device still readable", w.Code, *calls)
				}
				a.mu.Lock()
				a.configs[id].RemovedAt, a.configs[id].RegistrationState = nil, registrationRegistered
				a.mu.Unlock()
				a.applyPresenceSnapshotValid(online, online, now.Add(time.Second), [2]bool{true, true}, 0)
			}
			w = liveMediaRequest(a, id, "list", "&revision="+first.Revision, "")
			if change == "unchanged" || change == "other-reconnect" {
				if w.Code != 200 || len(*calls) != 1 {
					t.Fatal("stable presence lost cache", w.Code, *calls)
				}
			} else if w.Code != 409 || len(*calls) != 2 {
				t.Fatal("stale cache/cursor accepted", w.Code, *calls)
			}
		})
	}
}

func TestLiveMediaInflightListInvalidated(t *testing.T) {
	a, id, _ := liveMediaFixture(t)
	original := a.cmdRunner
	a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
		data, err := original(ctx, bin, args, env)
		if argsHas(args, "list") {
			online := map[string]*device{id: cloneDevice(a.devices[id])}
			a.applyPresenceSnapshotValid(nil, nil, time.Now(), [2]bool{true, true}, 0)
			a.applyPresenceSnapshotValid(online, online, time.Now(), [2]bool{true, true}, 0)
		}
		return data, err
	}
	if w := liveMediaRequest(a, id, "list", "", ""); w.Code != 409 {
		t.Fatal(w.Code)
	}
	if len(a.liveMediaSnapshots) != 0 {
		t.Fatal("stale in-flight listing cached")
	}
}

func TestLiveMediaSignaturesAndHEICPassthrough(t *testing.T) {
	box := func(major, compatible string) []byte {
		data := []byte("\x00\x00\x00\x14ftyp" + major + "\x00\x00\x00\x00" + compatible)
		return data
	}
	for _, tc := range []struct {
		name, major, compatible string
		ok                      bool
	}{
		{"a.mp4", "isom", "mp42", true}, {"a.mov", "qt  ", "qt  ", true}, {"a.m4v", "M4V ", "isom", true},
		{"a.mp4", "heic", "isom", false}, {"a.mov", "isom", "qt  ", false},
		{"a.heic", "heic", "mif1", true}, {"a.heif", "mif1", "heic", true},
		{"a.heic", "mif1", "avif", false}, {"a.heic", "avif", "heic", false}, {"a.png", "heic", "mif1", false},
	} {
		t.Run(tc.name+tc.major+tc.compatible, func(t *testing.T) {
			data := box(tc.major, tc.compatible)
			if liveMediaSignature(tc.name, data) != tc.ok {
				t.Fatal("wrong brand policy")
			}
			if liveMediaSignature(tc.name, data[:len(data)-1]) {
				t.Fatal("truncated ftyp accepted")
			}
			data[3] = 19
			if liveMediaSignature(tc.name, data) {
				t.Fatal("unaligned ftyp accepted")
			}
		})
	}
	a, id, _ := liveMediaFixture(t)
	payload := box("heic", "mif1")
	a.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
		meta := liveMediaMetadata{Size: int64(len(payload)), ModifiedNS: "123", Length: int64(len(payload))}
		header, _ := json.Marshal(meta)
		if argsHas(args, "read") {
			return append(append(header, '\n'), payload...), nil
		}
		return header, nil
	}
	for _, op := range []string{"preview", "thumbnail"} {
		w := liveMediaRequest(a, id, op, "&path=DCIM/a.heic", "")
		if w.Code != 200 || w.Header().Get("Content-Type") != "image/heic" || !bytes.Equal(w.Body.Bytes(), payload) {
			t.Fatal(op, w.Code, w.Body)
		}
	}
}

// Spawn only this test binary, never idevicemedia or a device command. This
// exercises exec.Cmd.Wait through the production streaming runner.
func TestLiveMediaSyntheticChild(t *testing.T) {
	if os.Getenv("IPHONEBACKUP_SYNTHETIC_MEDIA_CHILD") != "1" {
		return
	}
	if argsHas(os.Args, "stat") {
		fmt.Fprintln(os.Stdout, `{"size":65536,"modified_ns":"123"}`)
		os.Exit(0)
	}
	fmt.Fprintln(os.Stdout, `{"size":65536,"modified_ns":"123","length":65536}`)
	if _, err := os.Stdout.Write(bytes.Repeat([]byte{77}, 65536)); err != nil {
		os.Exit(5)
	}
	exit, _ := strconv.Atoi(os.Getenv("IPHONEBACKUP_SYNTHETIC_MEDIA_EXIT"))
	os.Exit(exit)
}

func TestLiveMediaRealChildExitControlsHTTPSuccess(t *testing.T) {
	for _, exit := range []int{0, 5, 6} {
		t.Run(strconv.Itoa(exit), func(t *testing.T) {
			a, id, _ := liveMediaFixture(t)
			a.streamCmdRunner = streamRunnerFunc(func(ctx context.Context, _ string, args, env []string, out, diagnostic io.Writer) error {
				childArgs := append([]string{"-test.run=^TestLiveMediaSyntheticChild$", "--"}, args...)
				env = append(env, "IPHONEBACKUP_SYNTHETIC_MEDIA_CHILD=1", fmt.Sprintf("IPHONEBACKUP_SYNTHETIC_MEDIA_EXIT=%d", exit))
				return (defaultStreamCmdRunner{}).Run(ctx, os.Args[0], childArgs, env, out, diagnostic)
			})
			server := httptest.NewServer(http.HandlerFunc(a.handleLiveMedia))
			defer server.Close()
			response, err := (&http.Client{Timeout: 5 * time.Second}).Get(server.URL + "/api/devices/" + id + "/live-files/download?category=photos&path=DCIM/a.jpg")
			complete := false
			if err == nil {
				data, readErr := io.ReadAll(response.Body)
				response.Body.Close()
				complete = response.StatusCode == 200 && readErr == nil && len(data) == 65536
			}
			if complete != (exit == 0) {
				t.Fatal("child exit did not control completion", exit, complete, err)
			}
		})
	}
}

func TestLiveMediaNetworkRegistrationCannotOverlap(t *testing.T) {
	a, id, _ := liveMediaFixture(t)
	a.cmdRunner = func(_ context.Context, bin string, _, _ []string) ([]byte, error) {
		if bin == cmdIdeviceID {
			return nil, nil
		} // empty synthetic registration table
		t.Errorf("unexpected registration helper: %s", bin)
		return nil, errors.New("helper prohibited")
	}
	a.reachProbe = func(string) (bool, string) { t.Error("registration probed while reading"); return false, "" }
	_, release, err := a.acquireLiveMedia(id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := a.callAddDevice(id, "192.0.2.1"); !errors.Is(err, errDeviceBusy) {
		t.Fatal("network registration was not blocked", err)
	}
	if a.networkRegistrations[id] {
		t.Fatal("registration lease acquired")
	}
}

func TestLiveMediaRoutesCapabilityAndAuth(t *testing.T) {
	a, id, _ := liveMediaFixture(t)
	h := a.setupRoutes()
	for _, op := range []string{"list", "photo-library", "preview", "thumbnail", "download"} {
		query := "?category=photos"
		if op != "list" && op != "photo-library" {
			query += "&path=DCIM/a.png"
		}
		for _, method := range []string{"GET", "HEAD"} {
			w := liveBackgroundPollRequest(h, httptest.NewRequest(method, "/api/devices/"+id+"/live-files/"+op+query, nil))
			if w.Code != 200 {
				t.Fatal(method, op, w.Code, w.Body)
			}
		}
	}
	assertCapability := func(want bool) {
		t.Helper()
		data, err := json.Marshal(a.buildStatusSnapshot())
		if err != nil || !strings.Contains(string(data), fmt.Sprintf(`"liveMediaAvailable":%t`, want)) {
			t.Fatal(string(data), err)
		}
	}
	assertCapability(true)
	// A missing helper and a non-executable regular file must both hide support.
	a.runtimeConfig.ToolsDir = t.TempDir()
	assertCapability(false)
	if err := os.WriteFile(a.liveMediaTool(), []byte("not executable"), 0600); err != nil {
		t.Fatal(err)
	}
	assertCapability(false)
	if w := liveMediaRequest(a, id, "list", "", ""); w.Code != 503 {
		t.Fatal(w.Code)
	}
	a.runtimeConfig.AuthEnabled = true
	manager, _, err := newAuthManager(a.runtimeConfig, a.paths)
	if err != nil {
		t.Fatal(err)
	}
	a.authManager = manager
	w := httptest.NewRecorder()
	a.setupRoutes().ServeHTTP(w, httptest.NewRequest("GET", "/api/devices/"+id+"/live-files/list?category=photos", nil))
	if w.Code != 401 {
		t.Fatal("live media bypassed authentication", w.Code)
	}
}
