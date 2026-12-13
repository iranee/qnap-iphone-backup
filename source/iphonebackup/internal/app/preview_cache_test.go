package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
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

// All files and sources in these tests are synthetic and inside t.TempDir.
func previewJPEG(t *testing.T, width, height int, value uint8) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetGray(x, y, color.Gray{Y: value})
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func previewLiveSource(size int, modified int64) string {
	data, _ := json.Marshal(map[string]any{"revision": strings.Repeat("a", 64), "size": size, "modified": time.Unix(0, modified).UTC().Format(time.RFC3339Nano)})
	return string(data)
}

func previewRequest(a *application, h http.Handler, method, url string, data []byte, csrf bool, source ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, url, bytes.NewReader(data))
	r.Header.Set("Content-Type", "image/jpeg")
	if strings.Contains(url, "/live-files/") {
		var picture bytes.Buffer
		img := image.NewRGBA(image.Rect(0, 0, 640, 480))
		img.Set(0, 0, color.RGBA{255, 100, 50, 255})
		_ = png.Encode(&picture, img)
		header := previewLiveSource(picture.Len(), 123)
		if len(source) != 0 {
			header = source[0]
		}
		if header != "" {
			r.Header.Set("X-IPhoneBackup-Preview-Source", header)
		}
	}
	if csrf {
		r.Header.Set(csrfHeader, a.csrfManager.Token())
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestPreviewCacheHitMissRestartAndNoOverwrite(t *testing.T) {
	configs := t.TempDir()
	key := makePreviewCacheKey("../outside", "arbitrary/URL?not=a/path")
	var cache previewCache
	if data, err := cache.get(configs, key); data != nil || err != nil {
		t.Fatal("first miss", err)
	}
	if _, err := os.Stat(filepath.Join(configs, previewCacheDirectory)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("GET created cache directory", err)
	}
	data := previewJPEG(t, 320, 240, 40)
	if err := cache.put(configs, key, data); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(configs, previewCacheDirectory, key.filename())
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{file, filepath.Dir(file)} {
		info, err := os.Stat(name)
		if err != nil || info.Mode().Perm() != 0755 {
			t.Fatal("cache permissions", name, info, err)
		}
	}
	var restarted previewCache
	got, err := restarted.get(configs, key)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("restart failed", err)
	}
	if err := restarted.put(configs, key, previewJPEG(t, 80, 90, 120)); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(file)
	got, err = restarted.get(configs, key)
	if err != nil || !bytes.Equal(got, data) || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("existing good file was rewritten", err)
	}
	entries, err := os.ReadDir(filepath.Dir(file))
	if err != nil || len(entries) != 1 || len(entries[0].Name()) != 68 {
		t.Fatal("key became a path", entries, err)
	}
}

func TestPreviewCacheKeysTrackSourceIdentity(t *testing.T) {
	configs := t.TempDir()
	source := filepath.Join(t.TempDir(), "original")
	if err := os.WriteFile(source, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(source)
	src := backupIndexSource{UDID: "test", Identity: "identity", Directory: "/backup/test", Fingerprint: "revision"}
	key := backupPreviewCacheKey(src, "id", info)
	var cache previewCache
	if err := cache.put(configs, key, previewJPEG(t, 1, 1, 50)); err != nil {
		t.Fatal(err)
	}
	variants := []previewCacheKey{}
	for _, field := range []string{"identity", "directory", "fingerprint", "udid"} {
		changed := src
		switch field {
		case "identity":
			changed.Identity += "2"
		case "directory":
			changed.Directory += "2"
		case "fingerprint":
			changed.Fingerprint += "2"
		case "udid":
			changed.UDID += "2"
		}
		variants = append(variants, backupPreviewCacheKey(changed, "id", info))
	}
	variants = append(variants, backupPreviewCacheKey(src, "other-id", info))
	if err := os.Chtimes(source, time.Now(), info.ModTime().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	modified, _ := os.Stat(source)
	variants = append(variants, backupPreviewCacheKey(src, "id", modified))
	if err := os.WriteFile(source, []byte("different size"), 0600); err != nil {
		t.Fatal(err)
	}
	modified, _ = os.Stat(source)
	variants = append(variants, backupPreviewCacheKey(src, "id", modified))
	for _, variant := range variants {
		if got, err := cache.get(configs, variant); err != nil || got != nil || variant == key {
			t.Fatal("changed backup identity hit", err)
		}
	}
	metadata := liveMediaMetadata{Size: 100, ModifiedNS: "123"}
	live := livePreviewCacheKey("udid", "DCIM/a.jpg", metadata)
	for _, variant := range []previewCacheKey{
		livePreviewCacheKey("other", "DCIM/a.jpg", metadata),
		livePreviewCacheKey("udid", "DCIM/b.jpg", metadata),
		livePreviewCacheKey("udid", "DCIM/a.jpg", liveMediaMetadata{Size: 101, ModifiedNS: "123"}),
		livePreviewCacheKey("udid", "DCIM/a.jpg", liveMediaMetadata{Size: 100, ModifiedNS: "124"}),
	} {
		if variant == live {
			t.Fatal("changed live identity hit")
		}
	}
	if makePreviewCacheKey("a\x00b", "c") == makePreviewCacheKey("a", "b\x00c") {
		t.Fatal("ambiguous key fields")
	}
}

func TestPreviewCacheRejectInvalidImagesAndCorruptFiles(t *testing.T) {
	valid := previewJPEG(t, 10, 10, 80)
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"empty": nil, "not-image": []byte("<svg/>"), "png": pngData.Bytes(),
		"truncated": valid[:len(valid)-10], "large-width": previewJPEG(t, 321, 1, 30),
		"large-height": previewJPEG(t, 1, 321, 30), "too-many-bytes": bytes.Repeat([]byte{1}, previewCacheMaxJPEG+1),
	} {
		t.Run(name, func(t *testing.T) {
			configs, key := t.TempDir(), makePreviewCacheKey(name)
			var cache previewCache
			if err := cache.put(configs, key, data); !errors.Is(err, errPreviewCacheInvalid) {
				t.Fatal("invalid upload accepted", err)
			}
			root, err := openPreviewCacheRoot(configs, true)
			if err != nil {
				t.Fatal(err)
			}
			root.Close()
			file := filepath.Join(configs, previewCacheDirectory, key.filename())
			if err := os.WriteFile(file, data, 0755); err != nil {
				t.Fatal(err)
			}
			if got, err := cache.get(configs, key); got != nil || err != nil {
				t.Fatal("corrupt cache is not a miss", err)
			}
			if err := cache.put(configs, key, valid); !errors.Is(err, errPreviewCacheExists) {
				t.Fatal("failed file overwritten", err)
			}
			got, err := os.ReadFile(file)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatal("failed file changed", err)
			}
		})
	}
	// A decodable config is not sufficient: the truncated image above has one.
	if _, err := jpeg.DecodeConfig(bytes.NewReader(valid[:len(valid)-10])); err != nil {
		t.Fatal("fixture does not exercise decode-after-config", err)
	}
}

func TestPreviewCacheRejectLinksAndPaths(t *testing.T) {
	data := previewJPEG(t, 2, 2, 15)
	for _, kind := range []string{"root-link", "config-link", "ancestor-link", "file-link", "contained-link", "hard-link", "directory", "fifo", "relative", "unclean"} {
		t.Run(kind, func(t *testing.T) {
			configs, outside := t.TempDir(), t.TempDir()
			key := makePreviewCacheKey("key")
			target := filepath.Join(outside, "sentinel.jpg")
			if err := os.WriteFile(target, data, 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "root-link":
				err = os.Symlink(outside, filepath.Join(configs, previewCacheDirectory))
			case "config-link":
				link := filepath.Join(t.TempDir(), "configs")
				err = os.Symlink(configs, link)
				configs = link
			case "ancestor-link":
				err = os.Mkdir(filepath.Join(configs, "child"), 0755)
				link := filepath.Join(t.TempDir(), "parent")
				if err == nil {
					err = os.Symlink(configs, link)
				}
				configs = filepath.Join(link, "child")
			case "relative":
				configs = "relative/path"
			case "unclean":
				configs += "/../configs"
			default:
				root, openErr := openPreviewCacheRoot(configs, true)
				if openErr != nil {
					t.Fatal(openErr)
				}
				root.Close()
				name := filepath.Join(configs, previewCacheDirectory, key.filename())
				switch kind {
				case "contained-link":
					target = filepath.Join(configs, previewCacheDirectory, "other.jpg")
					if err = os.WriteFile(target, data, 0755); err == nil {
						err = os.Symlink(target, name)
					}
				case "file-link":
					err = os.Symlink(target, name)
				case "hard-link":
					err = os.Link(target, name)
				case "directory":
					err = os.Mkdir(name, 0755)
				case "fifo":
					err = syscall.Mkfifo(name, 0600)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			var cache previewCache
			if got, err := cache.get(configs, key); err == nil || got != nil {
				t.Fatal("unsafe read accepted", err)
			}
			if err := cache.put(configs, key, data); err == nil {
				t.Fatal("unsafe write accepted")
			}
			got, err := os.ReadFile(target)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatal("outside target changed", err)
			}
		})
	}
}

func previewSparseFile(t *testing.T, name string, size int64) {
	t.Helper()
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0755)
	if err != nil {
		t.Fatal(err)
	}
	err = f.Truncate(size)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
}

func TestPreviewCacheQuotaBytesAndConcurrentWriters(t *testing.T) {
	configs := t.TempDir()
	var cache previewCache
	data, key := previewJPEG(t, 2, 2, 50), makePreviewCacheKey("kept")
	if err := cache.put(configs, key, data); err != nil {
		t.Fatal(err)
	}
	// An abandoned sparse file consumes quota just like a partial failed write.
	dir := filepath.Join(configs, previewCacheDirectory)
	previewSparseFile(t, filepath.Join(dir, "failed-write"), previewCacheMaxBytes-3*int64(len(data)))
	// Usage is recounted after a restart; older entries then make room for new ones.
	cache = previewCache{}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := cache.put(configs, makePreviewCacheKey(fmt.Sprint(i)), data); err != nil {
				t.Errorf("concurrent write: %v", err)
			} else {
				successes.Add(1)
			}
		}(i)
	}
	wg.Wait()
	entries, err := os.ReadDir(dir)
	var used int64
	for _, entry := range entries {
		info, infoErr := entry.Info()
		if infoErr != nil {
			t.Fatal(infoErr)
		}
		used += info.Size()
	}
	if err != nil || successes.Load() != 16 || used > previewCacheMaxBytes || len(entries) < 2 || len(entries) > 4 {
		t.Fatal("eviction did not keep the byte quota", successes.Load(), used, len(entries), err)
	}
	// Space held by files this cache did not write is never reclaimed.
	previewSparseFile(t, filepath.Join(dir, "failed-write-2"), 3*int64(len(data)))
	var restarted previewCache
	if err := restarted.put(configs, makePreviewCacheKey("new"), data); !errors.Is(err, errPreviewCacheFull) {
		t.Fatal("restart lost byte quota", err)
	}
	if got, err := restarted.get(configs, key); err != nil || got != nil {
		t.Fatal("full cache stopped reads", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "failed-write")); err != nil {
		t.Fatal("foreign file was removed", err)
	}
}

func TestPreviewCacheQuotaFileCountAndConcurrentSameKey(t *testing.T) {
	configs, key := t.TempDir(), makePreviewCacheKey("concurrent")
	data := previewJPEG(t, 4, 4, 60)
	var cache previewCache
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := cache.put(configs, key, data); err != nil {
				t.Error(err)
			}
			if got, err := cache.get(configs, key); err != nil || !bytes.Equal(got, data) {
				t.Errorf("partial concurrent read: %v", err)
			}
		}()
	}
	wg.Wait()
	dir := filepath.Join(configs, previewCacheDirectory)
	for i := 0; i < previewCacheMaxFiles-2; i++ {
		previewSparseFile(t, filepath.Join(dir, fmt.Sprintf("failed-%d", i)), 0)
	}
	if err := cache.put(configs, makePreviewCacheKey("last-slot"), data); err != nil {
		t.Fatal("last slot refused", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != previewCacheMaxFiles {
		t.Fatal("unexpected file count", len(entries), err)
	}
	var restarted previewCache
	if err := restarted.put(configs, makePreviewCacheKey("over-count"), data); err != nil {
		t.Fatal("full file quota must evict older entries", err)
	}
	entries, err = os.ReadDir(dir)
	if err != nil || len(entries) != previewCacheMaxFiles-1 {
		t.Fatal("file count exceeded", len(entries), err)
	}
	if got, err := restarted.get(configs, makePreviewCacheKey("over-count")); err != nil || !bytes.Equal(got, data) {
		t.Fatal("full file quota stopped reads", err)
	}
	previewSparseFile(t, filepath.Join(dir, "failed-last"), 0)
	previewSparseFile(t, filepath.Join(dir, "failed-over"), 0)
	if err := os.Remove(filepath.Join(dir, makePreviewCacheKey("over-count").filename())); err != nil {
		t.Fatal(err)
	}
	restarted = previewCache{}
	if err := restarted.put(configs, makePreviewCacheKey("no-room"), data); !errors.Is(err, errPreviewCacheFull) {
		t.Fatal("foreign files must keep counting against the quota", err)
	}
}

func TestPreviewCacheHTTPBodyAndDiskErrors(t *testing.T) {
	a := &application{paths: appPaths{ConfigsRoot: t.TempDir()}}
	data, key := previewJPEG(t, 10, 10, 80), makePreviewCacheKey("http")
	for _, tc := range []struct {
		name, contentType string
		body              []byte
		want              int
	}{
		{"png-type", "image/png", data, 415},
		{"bad-content-type", "image/jpeg; =", data, 415},
		{"bad-image", "image/jpeg", []byte("bad"), 415},
		{"oversize", "image/jpeg", bytes.Repeat([]byte{1}, previewCacheMaxJPEG+1), 413},
		{"oversize-unknown-length", "image/jpeg", bytes.Repeat([]byte{1}, previewCacheMaxJPEG+1), 413},
		{"oversize-dimensions", "image/jpeg", previewJPEG(t, 321, 2, 50), 415},
		{"valid", "image/jpeg", data, 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/?cache=1", bytes.NewReader(tc.body))
			r.Header.Set("Content-Type", tc.contentType)
			if tc.name == "oversize-unknown-length" {
				r.ContentLength = -1
			}
			w := httptest.NewRecorder()
			a.servePreviewCache(w, r, key, func() bool { return true })
			if w.Code != tc.want {
				t.Fatal(w.Code, w.Body)
			}
		})
	}
	previewSparseFile(t, filepath.Join(a.paths.ConfigsRoot, previewCacheDirectory, "full"), previewCacheMaxBytes)
	a.previewCache = previewCache{} // Foreign files are noticed on the next recount.
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/?cache=1", bytes.NewReader(data))
	r.Header.Set("Content-Type", "image/jpeg")
	a.servePreviewCache(w, r, makePreviewCacheKey("full"), func() bool { return true })
	if w.Code != 507 {
		t.Fatal("full HTTP contract", w.Code)
	}
	// The failed write evicted every owned entry while looking for room; restore one.
	if err := os.Remove(filepath.Join(a.paths.ConfigsRoot, previewCacheDirectory, "full")); err != nil {
		t.Fatal(err)
	}
	if err := a.previewCache.put(a.paths.ConfigsRoot, key, data); err != nil {
		t.Fatal(err)
	}
	// A path failure must be 5xx, not a miss. No raw disk path is disclosed.
	a.paths.ConfigsRoot = filepath.Join(a.paths.ConfigsRoot, previewCacheDirectory, key.filename())
	w = httptest.NewRecorder()
	a.servePreviewCache(w, httptest.NewRequest("GET", "/?cache=1", nil), key, func() bool { return true })
	if w.Code != 500 || strings.Contains(w.Body.String(), a.paths.ConfigsRoot) {
		t.Fatal("disk failure contract", w.Code, w.Body)
	}
}

func TestPreviewCacheLiveRoutesAndSourceChecks(t *testing.T) {
	a, id, calls := liveMediaFixture(t)
	h := a.setupRoutes()
	url := "/api/devices/" + id + "/live-files/preview?category=photos&path=DCIM/a.png&cache=1"
	data := previewJPEG(t, 120, 90, 70)
	request := func(method, target string, body []byte) *httptest.ResponseRecorder {
		return previewRequest(a, h, method, target, body, true)
	}
	if w := request("GET", url, nil); w.Code != 204 || strings.Join(*calls, ",") != "stat" {
		t.Fatal("miss read original", w.Code, *calls)
	}
	if w := request("POST", url, data); w.Code != 204 {
		t.Fatal("live upload", w.Code, w.Body)
	}
	*calls = nil
	for _, target := range []string{url, strings.Replace(url, "/preview?", "/thumbnail?", 1)} {
		w := request("GET", target, nil)
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) || w.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatal("live hit", w.Code, w.Body)
		}
	}
	if strings.Join(*calls, ",") != "stat,stat" {
		t.Fatal("hit read original", *calls)
	}
	// A new application cache and changed connection generation reuse the JPEG.
	a.previewCache = previewCache{}
	a.mu.Lock()
	a.invalidateLiveMediaUnsafe(id)
	a.mu.Unlock()
	if w := request("GET", url, nil); w.Code != 200 {
		t.Fatal("reconnect/restart miss", w.Code)
	}
	for _, suffix := range []string{"&cache=1", "&unknown=1"} {
		if w := request("GET", url+suffix, nil); w.Code != 400 {
			t.Fatal("invalid query", suffix, w.Code)
		}
	}
	for _, value := range []string{"", "0", "true", "01", "2"} {
		if w := request("GET", strings.Replace(url, "cache=1", "cache="+value, 1), nil); w.Code != 400 {
			t.Fatal("invalid cache value", value, w.Code)
		}
	}
	for _, op := range []string{"list", "photo-library", "download"} {
		if w := request("POST", strings.Replace(url, "/preview?", "/"+op+"?", 1), data); w.Code != 400 {
			t.Fatal("cache allowed on non-preview", op, w.Code)
		}
	}
	if w := request("POST", strings.Replace(url, "&cache=1", "", 1), data); w.Code != 405 {
		t.Fatal("POST allowed without cache", w.Code)
	}
	if w := request("HEAD", url, nil); w.Code != 405 {
		t.Fatal("cache HEAD accepted", w.Code)
	}
	if w := previewRequest(a, h, "POST", url, data, false); w.Code != 403 {
		t.Fatal("CSRF bypass", w.Code)
	}
	a.authManager.enabled = true
	for _, method := range []string{"GET", "POST"} {
		if w := request(method, url, data); w.Code != 401 {
			t.Fatal("auth bypass", method, w.Code)
		}
	}
	a.authManager.enabled = false
	for _, method := range []string{"GET", "POST"} {
		a.backupInProgress[id] = true
		if w := request(method, url, data); w.Code != 409 {
			t.Fatal("backup lock bypass", w.Code)
		}
		delete(a.backupInProgress, id)
		a.devices[id].IsOnline = false
		if w := request(method, url, data); w.Code != 409 {
			t.Fatal("offline cache bypass", w.Code)
		}
		a.devices[id].IsOnline = true
	}
	original := a.cmdRunner
	a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
		data, err := original(ctx, bin, args, env)
		if argsHas(args, "stat") {
			data = bytes.ReplaceAll(data, []byte(`"modified_ns":"123"`), []byte(`"modified_ns":"124"`))
		}
		return data, err
	}
	for _, method := range []string{"GET", "POST"} {
		if w := request(method, url, data); w.Code != 409 {
			t.Fatal("stale listed source accepted", method, w.Code)
		}
	}
	a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
		data, err := original(ctx, bin, args, env)
		if argsHas(args, "stat") {
			a.mu.Lock()
			a.invalidateLiveMediaUnsafe(id)
			a.mu.Unlock()
		}
		return data, err
	}
	for _, method := range []string{"GET", "POST"} {
		if w := request(method, url, data); w.Code != 409 {
			t.Fatal("liveMediaCurrent bypass", method, w.Code)
		}
	}
	if a.connectionTasks != 0 || len(a.liveMediaReaders) != 0 {
		t.Fatal("live cache lease leaked")
	}
}

func TestPreviewCacheLiveVideoAndUploadInvalidation(t *testing.T) {
	a, id, _ := liveMediaFixture(t)
	h := a.setupRoutes()
	video := historyMediaSamples(t)[5].data
	a.cmdRunner = func(_ context.Context, _ string, args, _ []string) ([]byte, error) {
		metadata := liveMediaMetadata{Size: int64(len(video)), ModifiedNS: "123"}
		if argsHas(args, "stat") {
			return json.Marshal(metadata)
		}
		if argsHas(args, "read") {
			metadata.Length = int64(len(video))
			header, _ := json.Marshal(metadata)
			return append(append(header, '\n'), video...), nil
		}
		return nil, errors.New("only synthetic stat/probe allowed")
	}
	url := "/api/devices/" + id + "/live-files/thumbnail?category=photos&path=DCIM/a.mp4&cache=1"
	data := previewJPEG(t, 320, 180, 90)
	request := func(method, target string, body []byte) *httptest.ResponseRecorder {
		return previewRequest(a, h, method, target, body, true, previewLiveSource(len(video), 123))
	}
	if w := request("POST", url, data); w.Code != 204 {
		t.Fatal("browser video frame rejected", w.Code, w.Body)
	}
	if w := request("GET", url, nil); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatal("video frame miss", w.Code)
	}
	// Changing the live generation while reading the HTTP body cannot succeed.
	r := httptest.NewRequest("POST", strings.Replace(url, "a.mp4", "b.mp4", 1), nil)
	r.Header.Set("X-IPhoneBackup-Preview-Source", previewLiveSource(len(video), 123))
	r.Header.Set(csrfHeader, a.csrfManager.Token())
	r.Header.Set("Content-Type", "image/jpeg")
	r.Body = &previewMutatingBody{Reader: bytes.NewReader(data), mutate: func() {
		a.mu.Lock()
		a.invalidateLiveMediaUnsafe(id)
		a.mu.Unlock()
	}}
	w := httptest.NewRecorder()
	// Exercise mutation after lease acquisition; wrapRoutes eagerly buffers the
	// body before acquiring a lease. Auth/CSRF are covered through real routes.
	a.handleLiveMedia(w, r)
	if w.Code != 409 {
		t.Fatal("mid-upload invalidation accepted", w.Code, w.Body)
	}
	if w := request("GET", strings.Replace(url, "a.mp4", "b.mp4", 1), nil); w.Code != 204 {
		t.Fatal("invalidated upload persisted", w.Code)
	}
	video = []byte("not a video")
	if w := request("POST", url, data); w.Code != 415 {
		t.Fatal("source signature bypass", w.Code, w.Body)
	}
}

type previewMutatingBody struct {
	*bytes.Reader
	mutate func()
	once   sync.Once
}

func (body *previewMutatingBody) Read(p []byte) (int, error) {
	body.once.Do(body.mutate)
	return body.Reader.Read(p)
}
func (*previewMutatingBody) Close() error { return nil }

func TestPreviewCacheBackupRoutesAndSourceChecks(t *testing.T) {
	for _, history := range []bool{false, true} {
		t.Run(fmt.Sprintf("history=%v", history), func(t *testing.T) {
			samples := historyMediaSamples(t)
			var a *application
			var h http.Handler
			var directory, listURL, url, revision string
			if history {
				f := newHistoryMediaFixture(t, samples[:1])
				a, h, directory, listURL, url, revision = f.a, f.h, f.directory, f.listURL, f.urls[0], f.revision
				defer assertHistoryMediaIdle(t, f)
			} else {
				f := newCurrentMediaFixture(t, samples[:1])
				a, h, directory, listURL, url, revision = f.a, f.h, f.directory, f.listURL, f.urls[0], f.revision
			}
			url += "&inline=1&cache=1"
			data := previewJPEG(t, 120, 80, 60)
			request := func(method, target string, body []byte) *httptest.ResponseRecorder {
				return previewRequest(a, h, method, target, body, true)
			}
			before := currentMediaSnapshot(t, directory)
			if w := request("GET", url, nil); w.Code != 204 {
				t.Fatal("backup miss", w.Code, w.Body)
			}
			if w := request("POST", url, data); w.Code != 204 {
				t.Fatal("backup POST", w.Code, w.Body)
			}
			a.previewCache = previewCache{}
			w := request("GET", url, nil)
			if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) || w.Header().Get("Content-Type") != "image/jpeg" {
				t.Fatal("backup restart hit", w.Code, w.Body)
			}
			after := currentMediaSnapshot(t, directory)
			if !reflect.DeepEqual(before, after) {
				t.Fatal("cache changed original backup")
			}
			for _, method := range []string{"GET", "POST"} {
				for _, target := range []string{
					url + "&cache=1", strings.Replace(url, "cache=1", "cache=0", 1),
					strings.Replace(url, "cache=1", "cache=", 1), strings.Replace(url, "&inline=1", "", 1),
					listURL + "&cache=1", url + "&path=/etc/passwd",
				} {
					if w := request(method, target, data); w.Code != 400 {
						t.Fatal("backup query accepted", method, target, w.Code)
					}
				}
				if w := request(method, strings.Replace(url, revision, strings.Repeat("a", 64), 1), data); w.Code != 409 {
					t.Fatal("stale revision accepted", w.Code)
				}
				if w := request(method, strings.Replace(url, fmt.Sprintf("%040x", 1), fmt.Sprintf("%040x", 2), 1), data); w.Code != 404 {
					t.Fatal("missing manifest entry accepted", w.Code)
				}
			}
			if w := request("POST", strings.Replace(url, "&cache=1", "", 1), data); w.Code != 405 {
				t.Fatal("original method contract changed", w.Code)
			}
			if w := previewRequest(a, h, "POST", url, data, false); w.Code != 403 {
				t.Fatal("backup CSRF bypass", w.Code)
			}
			a.authManager.enabled = true
			for _, method := range []string{"GET", "POST"} {
				if w := request(method, url, data); w.Code != 401 {
					t.Fatal("backup auth bypass", w.Code)
				}
			}
			a.authManager.enabled = false
			if !history {
				a.backupInProgress["CONTROL"] = true
				for _, method := range []string{"GET", "POST"} {
					if w := request(method, url, data); w.Code != 409 {
						t.Fatal("current backup mutex bypass", w.Code)
					}
				}
				delete(a.backupInProgress, "CONTROL")
			}
			// Modifying the original invalidates the key, without a manifest change.
			file := filepath.Join(directory, "00", fmt.Sprintf("%040x", 1))
			info, _ := os.Stat(file)
			if err := os.Chtimes(file, time.Now(), info.ModTime().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			if w := request("GET", url, nil); w.Code != 204 {
				t.Fatal("modified original hit", w.Code, w.Body)
			}
			if err := os.WriteFile(file, []byte("not a JPEG"), 0600); err != nil {
				t.Fatal(err)
			}
			if w := request("POST", url, data); w.Code != 415 {
				t.Fatal("backup source signature bypass", w.Code)
			}
			// GET still must not sniff the corrupted original; it only misses.
			if w := request("GET", url, nil); w.Code != 204 {
				t.Fatal("GET read source image bytes", w.Code)
			}
			if err := os.Rename(file, file+".moved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(file+".moved", file); err != nil {
				t.Fatal(err)
			}
			for _, method := range []string{"GET", "POST"} {
				if w := request(method, url, data); w.Code < 400 {
					t.Fatal("backup source symlink accepted", method, w.Code)
				}
			}
		})
	}
}

func TestPreviewCacheBackupEncryptedAndUploadChange(t *testing.T) {
	f := newCurrentMediaFixture(t, historyMediaSamples(t)[:1])
	data := previewJPEG(t, 20, 20, 100)
	url := f.urls[0] + "&inline=1&cache=1"
	r := httptest.NewRequest("POST", url, nil)
	r.Header.Set(csrfHeader, f.a.csrfManager.Token())
	r.Header.Set("Content-Type", "image/jpeg")
	r.Body = &previewMutatingBody{Reader: bytes.NewReader(data), mutate: func() {
		file := filepath.Join(f.directory, "00", fmt.Sprintf("%040x", 1))
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, time.Now(), info.ModTime().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}}
	w := httptest.NewRecorder()
	// Bypass only the test's eager body buffering to mutate inside the lease.
	f.a.handleCurrentBackupFiles(w, r)
	if w.Code != 409 {
		t.Fatal("changed backup upload accepted", w.Code, w.Body)
	}
	manifest := filepath.Join(f.directory, "Manifest.plist")
	content, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	content = bytes.Replace(content, []byte("<false/>"), []byte("<true/>"), 1)
	if err := os.WriteFile(manifest, content, 0600); err != nil {
		t.Fatal(err)
	}
	revision, err := backupIndexSourceFingerprint(context.Background(), backupIndexSource{Directory: f.directory})
	if err != nil {
		t.Fatal(err)
	}
	url = strings.Replace(url, f.revision, revision, 1)
	for _, method := range []string{"GET", "POST"} {
		w := previewRequest(f.a, f.h, method, url, data, true)
		if w.Code != 409 || !strings.Contains(w.Body.String(), "backup_index_encrypted") {
			t.Fatal("encrypted backup cache accepted", method, w.Code, w.Body)
		}
	}
}

// Verify the separately integrated middleware limit through the real routes;
// the cache must not bypass body limits, authentication, or CSRF protection.
func TestPreviewCacheMiddlewareJPEGBodyLimit(t *testing.T) {
	a, id, _ := liveMediaFixture(t)
	img := image.NewGray(image.Rect(0, 0, 320, 320))
	var state uint32 = 1
	for i := range img.Pix {
		state = state*1664525 + 1013904223
		img.Pix[i] = byte(state >> 24)
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	if len(data) <= int(actionBodyLimit) || len(data) > previewCacheMaxJPEG {
		t.Fatal("fixture must be between global and cache limits", len(data))
	}
	key := makePreviewCacheKey("large-valid-JPEG")
	if err := a.previewCache.put(a.paths.ConfigsRoot, key, data); err != nil {
		t.Fatal("cache rejected permitted JPEG", err)
	}
	h := a.setupRoutes()
	url := "/api/devices/" + id + "/live-files/thumbnail?category=photos&path=DCIM/a.png&cache=1"
	if w := previewRequest(a, h, "POST", url, data, true); w.Code != 204 {
		t.Fatal("middleware rejected permitted JPEG", w.Code, w.Body)
	}
	if w := previewRequest(a, h, "POST", url, bytes.Repeat([]byte{1}, previewCacheMaxJPEG+1), true); w.Code != 413 {
		t.Fatal("middleware exceeded cache body limit", w.Code)
	}
	if w := previewRequest(a, h, "POST", strings.Replace(url, "&cache=1", "", 1), data, true); w.Code != 413 {
		t.Fatal("ordinary action body limit changed", w.Code)
	}
}

func TestPreviewCacheBackupVideoAndFailureDoesNotBreakOriginal(t *testing.T) {
	video := historyMediaSamples(t)[5]
	f := newCurrentMediaFixture(t, []historyMediaSample{video})
	url := f.urls[0] + "&inline=1&cache=1"
	data := previewJPEG(t, 320, 180, 70)
	if w := previewRequest(f.a, f.h, "POST", url, data, true); w.Code != 204 {
		t.Fatal("backup video frame upload", w.Code, w.Body)
	}
	if w := previewRequest(f.a, f.h, "GET", url, nil, true); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatal("backup video frame hit", w.Code)
	}
	// Cache configuration failure cannot change the original preview endpoint.
	f.a.paths.ConfigsRoot = filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(f.a.paths.ConfigsRoot, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	if w := previewRequest(f.a, f.h, "GET", url, nil, true); w.Code != 500 {
		t.Fatal("cache failure not surfaced", w.Code)
	}
	if w := previewRequest(f.a, f.h, "GET", strings.Replace(url, "&cache=1", "", 1), nil, true); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), video.data) {
		t.Fatal("cache failure broke original preview", w.Code)
	}
}

func TestPreviewCacheLiveRejectsStaleOrInvalidSource(t *testing.T) {
	a, id, calls := liveMediaFixture(t)
	h := a.setupRoutes()
	url := "/api/devices/" + id + "/live-files/thumbnail?category=photos&path=DCIM/a.png&cache=1"
	data := previewJPEG(t, 20, 20, 50)
	var picture bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 640, 480))
	img.Set(0, 0, color.RGBA{255, 100, 50, 255})
	if err := png.Encode(&picture, img); err != nil {
		t.Fatal(err)
	}
	valid := previewLiveSource(picture.Len(), 123)
	for _, method := range []string{"GET", "POST"} {
		for _, tc := range []struct {
			name, header string
			status       int
		}{
			{"missing", "", 400},
			{"empty", "{}", 400},
			{"extra-field", strings.TrimSuffix(valid, "}") + `,"unknown":1}`, 400},
			{"tail", valid + `{}`, 400},
			{"large-header", strings.Repeat("x", 513), 400},
			{"invalid-time", strings.Replace(valid, "1970-01-01T00:00:00.000000123Z", "bad", 1), 400},
			{"invalid-revision", strings.Replace(valid, strings.Repeat("a", 64), "bad", 1), 400},
			{"negative-size", previewLiveSource(-1, 123), 400},
			{"changed-size", previewLiveSource(picture.Len()+1, 123), 409},
			{"changed-time", previewLiveSource(picture.Len(), 124), 409},
		} {
			*calls = nil
			w := previewRequest(a, h, method, url, data, true, tc.header)
			if w.Code != tc.status || strings.Join(*calls, ",") != "stat" {
				t.Fatal(method, tc.name, w.Code, *calls, w.Body)
			}
		}
		r := httptest.NewRequest(method, url, bytes.NewReader(data))
		r.Header.Set(csrfHeader, a.csrfManager.Token())
		r.Header.Set("Content-Type", "image/jpeg")
		r.Header.Add("X-IPhoneBackup-Preview-Source", valid)
		r.Header.Add("X-IPhoneBackup-Preview-Source", valid)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Fatal("duplicate source header accepted", method, w.Code)
		}
	}
	if _, err := os.Stat(filepath.Join(a.paths.ConfigsRoot, previewCacheDirectory)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected sources created cache", err)
	}
	if w := previewRequest(a, h, "POST", url, data, true, valid); w.Code != 204 {
		t.Fatal("valid source rejected", w.Code, w.Body)
	}
	if w := previewRequest(a, h, "GET", url, nil, true, valid); w.Code != 200 {
		t.Fatal("valid source missed", w.Code)
	}
}

var _ io.ReadCloser = (*previewMutatingBody)(nil)
