package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"iphonebackup/internal/i18n"
)

var (
	homeTestBackground = color.RGBA{8, 18, 28, 255}
	homeTestRed        = color.RGBA{240, 20, 30, 255}
	homeTestGreen      = color.RGBA{20, 240, 30, 255}
	homeTestBlue       = color.RGBA{20, 30, 240, 255}
)

func homeTestPNG(t *testing.T, width, height int, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func homeTestApp(id string) map[string]any { return map[string]any{"displayIdentifier": id} }

func homeTestReply(t *testing.T) map[string]any {
	t.Helper()
	icon := func(id string, c color.Color) any {
		return map[string]any{"id": id, "png": base64.StdEncoding.EncodeToString(homeTestPNG(t, 64, 64, c))}
	}
	return map[string]any{
		"wallpaper": base64.StdEncoding.EncodeToString(homeTestPNG(t, 240, 480, homeTestBackground)),
		"screen":    nil,
		"state": []any{
			[]any{[]any{homeTestApp("blue"), nil, homeTestApp("red"), nil}},
			[]any{
				[]any{homeTestApp("red"), nil, map[string]any{"iconType": "widget", "displayIdentifier": "green"}, map[string]any{
					"displayName": "private folder name", "iconLists": []any{[]any{homeTestApp("green"), nil, homeTestApp("red")}},
				}},
				[]any{},
				[]any{nil, homeTestApp("green"), nil, homeTestApp("blue")},
			},
			[]any{[]any{homeTestApp("green")}}, // never draw the second screen
		},
		"icons": []any{icon("red", homeTestRed), icon("green", homeTestGreen), icon("blue", homeTestBlue)},
	}
}

func homeTestJSON(t *testing.T, reply any) []byte {
	t.Helper()
	data, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// No application/bootstrap fixture: no security/config/credential reads, no
// files written and no device discovery. The existing test executable is ONLY
// stat'ed for availability. Both command hooks prohibit real execution, and
// the stream hook only accepts the exact read-only home-preview invocation.
func homeTestFixture(t *testing.T, run func(context.Context, io.Writer) error) (*application, string, *atomic.Int32) {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 40)
	// 主屏预览只对已登记的设备开放，所以夹具带一份已登记配置。
	a := &application{
		rootCtx:          context.Background(),
		runtimeConfig:    runtimeConfig{LiveMediaTool: bin},
		devices:          map[string]*device{id: {UDID: id, IsOnline: true, Connection: "usb"}},
		configs:          map[string]*backupConfig{id: {UDID: id, RegistrationState: registrationRegistered}},
		backupInProgress: make(map[string]bool), pairingInProgress: make(map[string]bool),
		checkInProgress: make(map[string]bool), networkRegistrations: make(map[string]bool),
	}
	calls := new(atomic.Int32)
	a.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		t.Error("non-stream command prohibited")
		return nil, errors.New("command prohibited")
	}
	a.streamCmdRunner = streamRunnerFunc(func(ctx context.Context, tool string, args, _ []string, out, _ io.Writer) error {
		calls.Add(1)
		if tool != bin || strings.Join(args, "|") != "-u|"+id+"|home-preview" {
			t.Error("unexpected command, phone writes and extra reads are prohibited")
			return errors.New("command prohibited")
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 15*time.Second {
			t.Error("missing 15 second deadline")
			return errors.New("deadline missing")
		}
		a.mu.RLock()
		leased := a.liveMediaReaders[id] == 1 && a.connectionTasks == 2
		a.mu.RUnlock()
		if !leased {
			t.Error("helper ran without both media and connection leases")
		}
		if run == nil {
			t.Error("this request must not call any helper")
			return errors.New("helper prohibited")
		}
		return run(ctx, out)
	})
	t.Cleanup(func() {
		a.mu.RLock()
		defer a.mu.RUnlock()
		if len(a.liveMediaReaders) != 0 || a.connectionTasks != 0 || len(a.liveMediaSnapshots) != 0 {
			t.Error("lease or snapshot leaked")
		}
	})
	return a, id, calls
}

func homeTestRequest(a *application, id, method, query string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/devices/"+id+"/live-files/home-preview"+query, nil)
	w := httptest.NewRecorder()
	a.handleLiveHome(w, r, id, r.URL.Query())
	return w
}

func homeTestPixel(t *testing.T, img image.Image, x, y int, want color.RGBA) {
	t.Helper()
	if got := color.RGBAModel.Convert(img.At(x, y)).(color.RGBA); got != want {
		t.Errorf("pixel (%d,%d) = %v, want %v", x, y, got, want)
	}
}

func TestLiveHomeNativeHelperOutput(t *testing.T) {
	path := os.Getenv("IPHONEBACKUP_TEST_HOME_HELPER_JSON")
	if path == "" {
		t.Skip("set IPHONEBACKUP_TEST_HOME_HELPER_JSON to the synthetic C helper output")
	}
	for _, fixture := range []struct {
		name   string
		height int
	}{
		{"synthetic-home.json", 519},
		{"synthetic-dates.json", 519},
		{"synthetic-wallpaper-ssl.json", 519},
		{"synthetic-wallpaper-fallback.json", 519},
		{"synthetic-metrics-integer.json", 519},
		{"synthetic-metrics-invalid.json", 240},
		{"synthetic-metrics-unavailable.json", 240},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			file, err := os.Open(filepath.Join(filepath.Dir(path), fixture.name))
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			payload, err := io.ReadAll(io.LimitReader(file, liveHomeJSONLimit+1))
			if err != nil || len(payload) > liveHomeJSONLimit {
				t.Fatalf("invalid helper fixture: %v", err)
			}
			a, id, calls := homeTestFixture(t, func(_ context.Context, out io.Writer) error {
				_, err := out.Write(payload)
				return err
			})
			w := homeTestRequest(a, id, http.MethodGet, "")
			if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" ||
				w.Header().Get("Cache-Control") != "no-store" ||
				w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) ||
				w.Body.Len() > liveHomeOutputLimit || calls.Load() != 1 {
				t.Fatalf("C helper output rejected: status=%d headers=%v calls=%d", w.Code, w.Header(), calls.Load())
			}
			img, err := png.Decode(bytes.NewReader(w.Body.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			if img.Bounds() != image.Rect(0, 0, 240, fixture.height) {
				t.Fatalf("unexpected synthetic preview dimensions: %v", img.Bounds())
			}
		})
	}
}

func TestLiveHomeReconstructsOnlyRealFirstPageAndDock(t *testing.T) {
	payload := homeTestJSON(t, homeTestReply(t))
	a, id, calls := homeTestFixture(t, func(_ context.Context, out io.Writer) error {
		_, err := out.Write(payload)
		return err
	})
	for i := 0; i < 2; i++ { // each session request reads again, no image cache
		w := homeTestRequest(a, id, "GET", "")
		if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Body.Len() > liveHomeOutputLimit {
			t.Fatal("invalid image response", w.Code, w.Header())
		}
		img, err := png.Decode(bytes.NewReader(w.Body.Bytes()))
		if err != nil || img.Bounds() != image.Rect(0, 0, 240, 480) {
			t.Fatal("invalid PNG dimensions", err)
		}
		for _, pixel := range []struct {
			x, y int
			c    color.RGBA
		}{
			{39, 57, homeTestRed}, {93, 57, homeTestBackground}, // app, empty slot
			{147, 57, homeTestBackground},                                // widget ID is not an app icon
			{39, 119, homeTestBackground}, {93, 119, homeTestBackground}, // empty row
			{93, 181, homeTestGreen}, {201, 181, homeTestBlue}, // original third row
			{39, 440, homeTestBlue}, {147, 440, homeTestRed}, // dock, not page 0 as main
			{190, 46, homeTestGreen}, {212, 46, homeTestRed}, // actual folder children
			{20, 38, homeTestBackground},  // rounded app corner
			{120, 10, homeTestBackground}, // no invented status bar/labels
		} {
			homeTestPixel(t, img, pixel.x, pixel.y, pixel.c)
		}
		if color.RGBAModel.Convert(img.At(93, 440)) == homeTestRed || color.RGBAModel.Convert(img.At(93, 440)) == homeTestBlue {
			t.Fatal("dock empty slot collapsed")
		}
	}
	if calls.Load() != 2 {
		t.Fatal("preview must read once per GET")
	}
}

func TestLiveHomeFolderAndUnknownCells(t *testing.T) {
	icons := map[string]image.Image{
		"red":   liveHomeCover(image.NewUniform(homeTestRed), 64, 64),
		"green": liveHomeCover(image.NewUniform(homeTestGreen), 64, 64),
	}
	for _, first := range []any{
		[]any{homeTestApp("red"), nil, homeTestApp("green")},
		[]any{[]any{homeTestApp("red"), nil, homeTestApp("green")}},
	} {
		folder := liveHomeCellImage(map[string]any{"iconType": "folder", "iconLists": []any{first}}, icons)
		if folder == nil {
			t.Fatal("supported folder not rendered")
		}
		homeTestPixel(t, folder, 14, 14, homeTestRed)
		homeTestPixel(t, folder, 50, 14, homeTestGreen)
		_, _, _, alpha := folder.At(32, 14).RGBA()
		if alpha == 0xffff {
			t.Fatal("folder empty slot filled with invented child")
		}
	}
	for _, cell := range []any{
		nil, false, json.Number("0"), "red", map[string]any{},
		map[string]any{"displayIdentifier": "missing"},
		map[string]any{"displayIdentifier": "red", "type": "unknown"},
		map[string]any{"displayIdentifier": "red", "iconType": "widget"},
		map[string]any{"displayIdentifier": "red", "widgetIdentifier": "private"},
		map[string]any{"displayIdentifier": "red", "widgetFamily": 1},
		map[string]any{"displayIdentifier": "red", "iconType": "folder"},
		map[string]any{"iconLists": "bad"},
		map[string]any{"iconLists": []any{[]any{homeTestApp("missing")}}},
		map[string]any{"iconLists": []any{[]any{map[string]any{"iconLists": []any{[]any{homeTestApp("red")}}}}}},
	} {
		if liveHomeCellImage(cell, icons) != nil {
			t.Fatal("unknown/empty/nested-folder cell fabricated")
		}
	}
}

func TestLiveHomePartialAndUnsupportedLayouts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(map[string]any)
		ok     bool
	}{
		{"missing-some-icons", func(m map[string]any) { m["icons"] = m["icons"].([]any)[:1] }, true},
		{"dock-only", func(m map[string]any) { m["state"] = []any{[]any{[]any{homeTestApp("red")}}, []any{}} }, true},
		{"first-only", func(m map[string]any) { m["state"] = []any{[]any{}, []any{[]any{homeTestApp("red")}}} }, true},
		{"no-visible-icons", func(m map[string]any) { m["state"] = []any{[]any{}, []any{[]any{homeTestApp("missing")}}} }, false},
		{"widget-only", func(m map[string]any) {
			m["state"] = []any{[]any{}, []any{[]any{map[string]any{"iconType": "widget", "displayIdentifier": "red"}}}}
		}, false},
		{"empty-wallpaper-invalid", func(m map[string]any) { m["wallpaper"] = "" }, false},
		{"wallpaper-unavailable", func(m map[string]any) { m["wallpaper"] = nil }, true},
		{"wallpaper-field-required", func(m map[string]any) { delete(m, "wallpaper"); m["other"] = nil }, false},
		{"screen-field-required", func(m map[string]any) { delete(m, "screen"); m["other"] = nil }, false},
		{"dated-icon", func(m map[string]any) {
			m["state"].([]any)[1].([]any)[0].([]any)[0].(map[string]any)["iconModDate"] = map[string]any{"$appleDate": []any{123456, 789}}
		}, true},
		{"no-icons", func(m map[string]any) { m["icons"] = []any{} }, false},
		{"no-state", func(m map[string]any) { delete(m, "state") }, false},
		{"state-object", func(m map[string]any) { m["state"] = map[string]any{"pages": []any{}} }, false},
		{"no-boundaries", func(m map[string]any) { m["state"] = []any{homeTestApp("red"), homeTestApp("green")} }, false},
		{"no-row-boundaries", func(m map[string]any) { m["state"] = []any{[]any{homeTestApp("red")}, []any{homeTestApp("green")}} }, false},
		{"missing-first-page", func(m map[string]any) { m["state"] = []any{[]any{[]any{homeTestApp("red")}}} }, false},
		{"mixed-rows", func(m map[string]any) {
			m["state"] = []any{[]any{}, []any{[]any{homeTestApp("red")}, homeTestApp("green")}}
		}, false},
		{"nested-cell", func(m map[string]any) { m["state"] = []any{[]any{}, []any{[]any{[]any{homeTestApp("red")}}}} }, false},
		{"too-many-columns", func(m map[string]any) { m["state"] = []any{[]any{}, []any{make([]any, 17)}} }, false},
		{"too-many-rows", func(m map[string]any) { m["state"] = []any{[]any{}, make([]any, 17)} }, false},
		{"too-many-pages", func(m map[string]any) { m["state"] = make([]any, 65) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := homeTestReply(t)
			tc.mutate(reply)
			data, err := renderLiveHome(context.Background(), homeTestJSON(t, reply))
			if (err == nil && len(data) > 0) != tc.ok {
				t.Fatal("wrong partial/unsupported policy", err)
			}
		})
	}
}

func TestLiveHomeOptionalWallpaperAndScreen(t *testing.T) {
	for _, tc := range []struct {
		name       string
		screen     any
		wantHeight int
	}{
		{"unavailable", nil, 480},
		{"phone", map[string]any{"width": 390, "height": 844}, 519},
		{"wide", map[string]any{"width": 1000, "height": 300}, 240},
		{"tall", map[string]any{"width": 100, "height": 1000}, 640},
		{"zero", map[string]any{"width": 0, "height": 844}, 0},
		{"negative", map[string]any{"width": -390, "height": 844}, 0},
		{"huge", map[string]any{"width": 390, "height": 16385}, 0},
		{"fractional", map[string]any{"width": 390.5, "height": 844}, 0},
		{"string", map[string]any{"width": "390", "height": 844}, 0},
		{"missing", map[string]any{"width": 390}, 0},
		{"extra", map[string]any{"width": 390, "height": 844, "extra": 1}, 0},
		{"wrong-key", map[string]any{"width": 390, "other": 844}, 0},
		{"array", []any{390, 844}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, hasWallpaper := range []bool{false, true} {
				reply := homeTestReply(t)
				reply["screen"] = tc.screen
				if !hasWallpaper {
					reply["wallpaper"] = nil
				}
				data, err := renderLiveHome(context.Background(), homeTestJSON(t, reply))
				if tc.wantHeight == 0 {
					if err == nil {
						t.Fatal("invalid screen accepted")
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				img, err := png.Decode(bytes.NewReader(data))
				if err != nil || img.Bounds() != image.Rect(0, 0, 240, tc.wantHeight) {
					t.Fatal("wrong screen dimensions", err)
				}
				background := color.RGBA{32, 36, 44, 255}
				if hasWallpaper {
					background = homeTestBackground
				}
				homeTestPixel(t, img, 120, 10, background)
			}
		})
	}
}

func TestLiveHomeStrictJSONBounds(t *testing.T) {
	valid := homeTestJSON(t, homeTestReply(t))
	for name, data := range map[string][]byte{
		"empty":                nil,
		"null":                 []byte("null"),
		"malformed":            []byte(`{"state":`),
		"extra-json":           append(append([]byte{}, valid...), []byte(` {}`)...),
		"extra-bytes":          append(append([]byte{}, valid...), 0),
		"invalid-utf8":         []byte("{\"state\":\"\xff\"}"),
		"duplicate-key":        []byte(`{"state":[],"state":[]}`),
		"duplicate-nested-key": []byte(`{"state":[{"displayIdentifier":"red","displayIdentifier":"green"}]}`),
		"deep":                 []byte(`{"state":` + strings.Repeat("[", 26) + "0" + strings.Repeat("]", 26) + "}"),
		"wide":                 []byte(`{"state":[` + strings.Repeat("0,", 1024) + "0]}"),
		"nodes":                []byte(`{"state":[` + strings.Repeat("["+strings.Repeat("0,", 999)+"0],", 20) + "[]]}"),
		"oversize":             bytes.Repeat([]byte{' '}, liveHomeJSONLimit+1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := liveHomeJSON(context.Background(), data); err == nil {
				t.Fatal("bad JSON accepted")
			}
		})
	}
	if _, err := renderLiveHome(context.Background(), append(valid, '\n', ' ')); err != nil {
		t.Fatal("legal JSON whitespace rejected")
	}
	for _, change := range []func(map[string]any){
		func(m map[string]any) { m["extra"] = true },
		func(m map[string]any) { m["icons"] = map[string]any{} },
		func(m map[string]any) { m["icons"] = append(m["icons"].([]any), m["icons"].([]any)[0]) },
		func(m map[string]any) { m["icons"].([]any)[0].(map[string]any)["id"] = "../private" },
		func(m map[string]any) { m["icons"].([]any)[0].(map[string]any)["extra"] = true },
		func(m map[string]any) { m["icons"] = make([]any, 81) },
	} {
		m := homeTestReply(t)
		change(m)
		if _, err := renderLiveHome(context.Background(), homeTestJSON(t, m)); err == nil {
			t.Fatal("invalid envelope/icons accepted")
		}
	}
}

func TestLiveHomePNGSafety(t *testing.T) {
	valid := homeTestPNG(t, 64, 64, homeTestRed)
	b64 := func(data []byte) string { return base64.StdEncoding.EncodeToString(data) }
	bomb := func(width, height uint32) []byte {
		data := append([]byte{}, valid...)
		binary.BigEndian.PutUint32(data[16:20], width)
		binary.BigEndian.PutUint32(data[20:24], height)
		binary.BigEndian.PutUint32(data[29:33], crc32.ChecksumIEEE(data[12:29]))
		return data
	}
	badCRC := append([]byte{}, valid...)
	badCRC[len(badCRC)-1] ^= 1
	badChunk := append([]byte{}, valid...)
	binary.BigEndian.PutUint32(badChunk[33:37], ^uint32(0))
	for name, value := range map[string]any{
		"empty": "", "not-string": true, "invalid-base64": "!invalid!", "unpadded": "abc",
		"noncanonical-base64": "AB==", "base64-newline": b64(valid) + "\n",
		"wrong-signature": b64([]byte("not a PNG")),
		"signature-only":  b64(valid[:8]), "truncated": b64(valid[:len(valid)-1]),
		"extra-data":       b64(append(append([]byte{}, valid...), 0)),
		"concatenated-png": b64(append(append([]byte{}, valid...), valid...)),
		"bad-crc":          b64(badCRC), "huge-chunk": b64(badChunk),
		"zero-dimension": b64(bomb(0, 64)), "pixel-bomb": b64(bomb(8000, 4001)),
		"dimension-overflow": b64(bomb(^uint32(0), ^uint32(0))),
		"oversize-icon":      b64(make([]byte, liveHomeIconLimit+1)),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := liveHomePNG(context.Background(), value, liveHomeIconLimit); err == nil {
				t.Fatal("unsafe PNG accepted")
			}
		})
	}
	if _, err := liveHomePNG(context.Background(), b64(valid), liveHomeIconLimit); err != nil {
		t.Fatal("real PNG rejected", err)
	}
	if _, err := liveHomePNG(context.Background(), b64(make([]byte, liveHomeWallpaperLimit+1)), liveHomeWallpaperLimit); err == nil {
		t.Fatal("oversize wallpaper accepted")
	}
	// Corrupt even an unreferenced icon: it must not hide outside the first page.
	reply := homeTestReply(t)
	reply["icons"] = append(reply["icons"].([]any), map[string]any{"id": "unused", "png": b64(bomb(8000, 4001))})
	if _, err := renderLiveHome(context.Background(), homeTestJSON(t, reply)); err == nil {
		t.Fatal("unreferenced PNG bomb accepted")
	}
}

func TestLiveHomeDimensionsCoverAndOutputLimit(t *testing.T) {
	for _, tc := range []struct{ w, h, wantH int }{{300, 100, 240}, {240, 480, 480}, {100, 1000, 640}} {
		reply := homeTestReply(t)
		reply["wallpaper"] = base64.StdEncoding.EncodeToString(homeTestPNG(t, tc.w, tc.h, homeTestBackground))
		data, err := renderLiveHome(context.Background(), homeTestJSON(t, reply))
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != 240 || cfg.Height != tc.wantH || len(data) > liveHomeOutputLimit {
			t.Fatal("canvas clamp failed", cfg, err)
		}
	}
	wide := image.NewRGBA(image.Rect(0, 0, 300, 100))
	draw.Draw(wide, wide.Bounds(), image.NewUniform(homeTestRed), image.Point{}, draw.Src)
	draw.Draw(wide, image.Rect(100, 0, 200, 100), image.NewUniform(homeTestGreen), image.Point{}, draw.Src)
	cover := liveHomeCover(wide, 240, 240)
	homeTestPixel(t, cover, 0, 0, homeTestGreen)
	homeTestPixel(t, cover, 239, 239, homeTestGreen)
	// Deterministic high entropy forces the 160px fallback; use real PNG
	// encoding, not a fake encoder or a precomputed byte-count assertion.
	noise := image.NewRGBA(image.Rect(0, 0, 240, 640))
	seed := uint32(17)
	for i := 0; i < len(noise.Pix); i += 4 {
		for c := 0; c < 3; c++ {
			seed ^= seed << 13
			seed ^= seed >> 17
			seed ^= seed << 5
			noise.Pix[i+c] = byte(seed)
		}
		noise.Pix[i+3] = 255
	}
	var source bytes.Buffer
	if err := png.Encode(&source, noise); err != nil {
		t.Fatal(err)
	}
	reply := homeTestReply(t)
	reply["wallpaper"] = base64.StdEncoding.EncodeToString(source.Bytes())
	data, err := renderLiveHome(context.Background(), homeTestJSON(t, reply))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 160 || cfg.Height != 426 || len(data) > liveHomeOutputLimit {
		t.Fatal("PNG fallback/limit failed", cfg, len(data), err)
	}
}

func TestLiveHomeHeadValidationAuthAndAdmission(t *testing.T) {
	a, id, calls := homeTestFixture(t, nil)
	w := homeTestRequest(a, id, "HEAD", "")
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Content-Length") != "" {
		t.Fatal("HEAD must only advertise PNG", w.Code, w.Header())
	}
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		if w := homeTestRequest(a, id, method, ""); w.Code != 405 {
			t.Fatal("write method admitted", method, w.Code)
		}
	}
	for _, query := range []string{"?", "?a=", "?category=photos", "?refresh=1", "?x=1&x=2", "?%zz", "?;"} {
		if w := homeTestRequest(a, id, "GET", query); w.Code != 400 {
			t.Fatal("query admitted", query, w.Code)
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	w = httptest.NewRecorder()
	a.handleLiveHome(w, r, id, url.Values{"unexpected": {""}})
	if w.Code != 400 {
		t.Fatal("explicit query argument ignored")
	}
	w = httptest.NewRecorder()
	testAuthManager("synthetic-only").Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.handleLiveHome(w, r, id, nil)
	})).ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal("existing authentication middleware bypassed")
	}
	for _, method := range []string{"GET", "HEAD"} {
		for _, busy := range []map[string]bool{a.backupInProgress, a.pairingInProgress, a.checkInProgress, a.networkRegistrations} {
			busy[id] = true
			w = homeTestRequest(a, id, method, "")
			delete(busy, id)
			if w.Code != 409 || !strings.Contains(w.Body.String(), i18n.Busy) && method != "HEAD" || method == "HEAD" && w.Body.Len() != 0 {
				t.Fatal("busy contract lost", w.Code)
			}
		}
	}
	a.liveMediaReaders = map[string]int{id: 3}
	w = homeTestRequest(a, id, "GET", "")
	delete(a.liveMediaReaders, id)
	if w.Code != 409 {
		t.Fatal("reader cap bypassed")
	}
	a.devices[id].IsOnline = false
	w = homeTestRequest(a, id, "GET", "")
	if w.Code != 409 || !strings.Contains(w.Body.String(), i18n.DeviceOffline) {
		t.Fatal("offline contract lost")
	}
	delete(a.devices, id)
	w = homeTestRequest(a, id, "GET", "")
	if w.Code != 409 || !strings.Contains(w.Body.String(), i18n.DeviceNotFound) {
		t.Fatal("missing device contract lost")
	}
	a.runtimeConfig.LiveMediaTool += ".does-not-exist"
	if w = homeTestRequest(a, id, "GET", ""); w.Code != 503 {
		t.Fatal("missing tool contract lost")
	}
	if calls.Load() != 0 {
		t.Fatal("HEAD/invalid/auth/busy request read the phone")
	}
}

func TestLiveHomeHelperFailuresAndOversizeArePrivate204(t *testing.T) {
	payload := homeTestJSON(t, homeTestReply(t))
	for _, mode := range []string{"unsupported", "valid-then-fail", "malformed", "oversize", "extra", "no-wallpaper"} {
		t.Run(mode, func(t *testing.T) {
			a, id, _ := homeTestFixture(t, func(_ context.Context, out io.Writer) error {
				switch mode {
				case "unsupported":
					return errors.New("private device diagnostic")
				case "valid-then-fail":
					_, _ = out.Write(payload)
					return errors.New("private device diagnostic")
				case "malformed":
					_, _ = io.WriteString(out, "private malformed data")
				case "oversize":
					block := bytes.Repeat([]byte{' '}, 1<<20)
					for i := 0; i < 40; i++ {
						if _, err := out.Write(block); err != nil {
							return err
						}
					}
				case "extra":
					_, _ = out.Write(payload)
					_, _ = io.WriteString(out, "{}")
				case "no-wallpaper":
					_, _ = io.WriteString(out, `{"wallpaper":"","icons":[],"state":[]}`)
				}
				return nil
			})
			var logs bytes.Buffer
			a.runtimeLog = &logs
			w := homeTestRequest(a, id, "GET", "")
			if w.Code != 204 || w.Body.Len() != 0 || w.Header().Get("Content-Type") != "" || logs.Len() != 0 {
				t.Fatal("failure exposed data/image/logs", w.Code)
			}
		})
	}
}

func TestLiveHomeGenerationChangeNeverReturnsImage(t *testing.T) {
	payload := homeTestJSON(t, homeTestReply(t))
	for _, mode := range []string{"generation", "transport", "offline", "unknown", "missing"} {
		t.Run(mode, func(t *testing.T) {
			var a *application
			var id string
			a, id, _ = homeTestFixture(t, func(_ context.Context, out io.Writer) error {
				_, err := out.Write(payload)
				a.mu.Lock()
				defer a.mu.Unlock()
				switch mode {
				case "generation":
					a.invalidateLiveMediaUnsafe(id)
				case "transport":
					a.devices[id].Connection = "network"
				case "offline":
					a.devices[id].IsOnline = false
				case "unknown":
					a.devices[id].PresenceUnknown = true
				case "missing":
					delete(a.devices, id)
				}
				return err
			})
			w := homeTestRequest(a, id, "GET", "")
			if w.Code != 409 || w.Header().Get("Content-Type") == "image/png" {
				t.Fatal("stale generation returned image", w.Code)
			}
		})
	}
}

func TestLiveHomeWaitsForExitAndCancellation(t *testing.T) {
	payload := homeTestJSON(t, homeTestReply(t))
	for _, cancelRequest := range []bool{false, true} {
		t.Run(strconv.FormatBool(cancelRequest), func(t *testing.T) {
			written, exit, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			a, id, _ := homeTestFixture(t, func(ctx context.Context, out io.Writer) error {
				if _, err := out.Write(payload); err != nil {
					return err
				}
				close(written)
				<-exit
				return ctx.Err()
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			w := httptest.NewRecorder()
			go func() {
				defer close(done)
				a.handleLiveHome(w, httptest.NewRequest("GET", "/", nil).WithContext(ctx), id, nil)
			}()
			select {
			case <-written:
			case <-time.After(5 * time.Second):
				close(exit)
				t.Fatal("mock helper did not write")
			}
			if cancelRequest {
				cancel()
			}
			select {
			case <-done:
				t.Error("handler accepted data before helper exit")
			default:
			}
			a.mu.RLock()
			leased := a.liveMediaReaders[id] == 1 && a.connectionTasks == 2
			a.mu.RUnlock()
			if !leased {
				t.Error("lease released before helper exit")
			}
			close(exit)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("handler did not finish")
			}
			if cancelRequest {
				if w.Code != 204 || w.Body.Len() != 0 {
					t.Fatal("cancelled response returned image")
				}
			} else if w.Code != 200 {
				t.Fatal("successful helper rejected", w.Code)
			}
		})
	}
}

func TestLiveHomePreCancelledAndExpiredNeverRead(t *testing.T) {
	a, id, calls := homeTestFixture(t, nil)
	for _, expired := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		if expired {
			cancel()
			ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		} else {
			cancel()
		}
		w := httptest.NewRecorder()
		a.handleLiveHome(w, httptest.NewRequest("GET", "/", nil).WithContext(ctx), id, nil)
		cancel()
		if w.Code != 204 || w.Body.Len() != 0 {
			t.Fatal("cancelled context returned image")
		}
		if _, err := renderLiveHome(ctx, homeTestJSON(t, homeTestReply(t))); err == nil {
			t.Fatal("cancelled render accepted")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("cancelled request started helper")
	}
}

func TestLiveHomeIconCountBoundary(t *testing.T) {
	reply := homeTestReply(t)
	icons := reply["icons"].([]any)
	pngData := icons[0].(map[string]any)["png"]
	for i := len(icons); i < liveHomeMaxIcons; i++ {
		icons = append(icons, map[string]any{"id": fmt.Sprintf("unused.%d", i), "png": pngData})
	}
	reply["icons"] = icons
	if _, err := renderLiveHome(context.Background(), homeTestJSON(t, reply)); err != nil {
		t.Fatal("80 icons rejected", err)
	}
}
