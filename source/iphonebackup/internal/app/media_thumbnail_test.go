package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// All media in these tests is synthetic: generated pixels and hand-built boxes.
func thumbnailPicture(t *testing.T, format string, width, height, orientation int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			pixel := color.RGBA{220, 20, 20, 255}
			if x >= width/2 {
				pixel = color.RGBA{20, 20, 220, 255}
			}
			img.SetRGBA(x, y, pixel)
		}
	}
	var out bytes.Buffer
	if format == "png" {
		if err := png.Encode(&out, img); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	if orientation == 0 {
		return out.Bytes()
	}
	exif := []byte("Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00")
	exif[25] = byte(orientation)
	segment := binary.BigEndian.AppendUint16([]byte{0xff, 0xe1}, uint16(len(exif)+2))
	data := out.Bytes()
	return append(append(append([]byte{0xff, 0xd8}, segment...), exif...), data[2:]...)
}

func thumbnailHEIC(embedded bool, thumbWidth, thumbHeight uint32) (file, payload []byte) {
	payload = []byte("synthetic hevc thumbnail payload")
	zero := make([]byte, 4)
	u32 := func(values ...uint32) []byte {
		var out []byte
		for _, value := range values {
			out = binary.BigEndian.AppendUint32(out, value)
		}
		return out
	}
	infe := func(id byte, kind string) []byte {
		return heicBoxBytes("infe", []byte{2, 0, 0, 0, 0, id, 0, 0}, []byte(kind), []byte{0})
	}
	ftyp := heicBoxBytes("ftyp", []byte("heic"), zero, []byte("mif1heic"))
	build := func(base uint32) []byte {
		parts := [][]byte{zero,
			heicBoxBytes("pitm", zero, []byte{0, 1}),
			heicBoxBytes("iinf", zero, []byte{0, 2}, infe(1, "grid"), infe(2, "hvc1")),
			heicBoxBytes("iprp",
				heicBoxBytes("ipco",
					heicBoxBytes("hvcC", []byte("MASTER")), heicBoxBytes("ispe", zero, u32(4032, 3024)), heicBoxBytes("irot", []byte{3}),
					heicBoxBytes("hvcC", []byte("THUMBCFG")), heicBoxBytes("ispe", zero, u32(thumbWidth, thumbHeight))),
				heicBoxBytes("ipma", zero, u32(2), []byte{0, 1, 3, 0x81, 2, 0x83, 0, 2, 2, 0x84, 5})),
			heicBoxBytes("idat", []byte("gridgrid")),
			heicBoxBytes("iloc", []byte{1, 0, 0, 0, 0x44, 0x40, 0, 2},
				[]byte{0, 1, 0, 1, 0, 0}, u32(0), []byte{0, 1}, u32(0, 8),
				[]byte{0, 2, 0, 0, 0, 0}, u32(base), []byte{0, 2}, u32(0, 5, 5, uint32(len(payload)-5))),
		}
		if embedded {
			parts = append(parts, heicBoxBytes("iref", zero, heicBoxBytes("thmb", []byte{0, 2, 0, 1, 0, 1})))
		}
		return heicBoxBytes("meta", parts...)
	}
	meta := build(uint32(len(ftyp) + len(build(0)) + 8))
	return append(append(append([]byte(nil), ftyp...), meta...), heicBoxBytes("mdat", payload)...), payload
}

func TestMediaThumbnailScalesAndAppliesOrientation(t *testing.T) {
	for _, tc := range []struct {
		name          string
		data          []byte
		width, height int
		redAt         image.Point
		blueAt        image.Point
	}{
		{"jpeg", thumbnailPicture(t, "jpeg", 800, 600, 0), 320, 240, image.Pt(40, 120), image.Pt(280, 120)},
		{"jpeg-rotated", thumbnailPicture(t, "jpeg", 800, 600, 6), 240, 320, image.Pt(120, 40), image.Pt(120, 280)},
		{"jpeg-upside-down", thumbnailPicture(t, "jpeg", 800, 600, 3), 320, 240, image.Pt(280, 120), image.Pt(40, 120)},
		{"png-portrait", thumbnailPicture(t, "png", 300, 900, 0), 106, 320, image.Pt(20, 160), image.Pt(90, 160)},
		{"small", thumbnailPicture(t, "png", 40, 20, 0), 40, 20, image.Pt(5, 10), image.Pt(35, 10)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			thumb, err := scaleMediaThumbnail(tc.data)
			if err != nil || validatePreviewJPEG(thumb) != nil {
				t.Fatal(err)
			}
			img, err := jpeg.Decode(bytes.NewReader(thumb))
			if err != nil || img.Bounds().Dx() != tc.width || img.Bounds().Dy() != tc.height {
				t.Fatal("dimensions", img.Bounds(), err)
			}
			r, _, b, _ := img.At(tc.redAt.X, tc.redAt.Y).RGBA()
			r2, _, b2, _ := img.At(tc.blueAt.X, tc.blueAt.Y).RGBA()
			if r < 3*b || b2 < 3*r2 {
				t.Fatal("orientation was not applied", r, b, r2, b2)
			}
		})
	}
	transparent := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, transparent); err != nil {
		t.Fatal(err)
	}
	thumb, err := scaleMediaThumbnail(encoded.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	img, _ := jpeg.Decode(bytes.NewReader(thumb))
	if r, g, b, _ := img.At(4, 4).RGBA(); r < 0xf000 || g < 0xf000 || b < 0xf000 {
		t.Fatal("transparency must be flattened onto white", r, g, b)
	}
	huge := append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), 0, 0, 0x40, 0, 0, 0, 0x40, 0, 8, 2, 0, 0, 0, 0, 0, 0, 0)
	for _, data := range [][]byte{nil, []byte("not an image"), huge, thumbnailPicture(t, "jpeg", 64, 64, 0)[:200]} {
		if _, err := scaleMediaThumbnail(data); err == nil {
			t.Fatal("invalid picture produced a thumbnail")
		}
	}
}

func TestMediaThumbnailHEICEmbeddedItem(t *testing.T) {
	file, payload := thumbnailHEIC(true, 320, 240)
	out, err := heicEmbeddedThumbnail(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	if historyMediaType("photo.heic", out[:min(len(out), 512)]) != "image/heic" || len(out) > len(file) {
		t.Fatal("output is not a HEIC image", len(out))
	}
	top, err := heicBoxes(out)
	if err != nil || len(top) != 3 || top[0].kind != "ftyp" || top[1].kind != "meta" || top[2].kind != "mdat" || !bytes.Equal(top[2].body, payload) {
		t.Fatal("unexpected layout", top, err)
	}
	children, err := heicBoxes(top[1].body[4:])
	if err != nil {
		t.Fatal(err)
	}
	kinds := ""
	for _, child := range children {
		kinds += child.kind + " "
		if child.kind == "iloc" {
			offset, length := binary.BigEndian.Uint32(child.body[len(child.body)-8:]), binary.BigEndian.Uint32(child.body[len(child.body)-4:])
			if !bytes.Equal(out[offset:offset+length], payload) {
				t.Fatal("iloc does not address the thumbnail data")
			}
		}
		if child.kind == "iprp" {
			if !bytes.Contains(child.body, []byte("THUMBCFG")) || bytes.Contains(child.body, []byte("MASTER")) || !bytes.Contains(child.body, []byte("irot\x03")) {
				t.Fatal("properties must be the thumbnail's own plus the inherited rotation")
			}
			if !bytes.HasSuffix(child.body, []byte{0, 0, 0, 1, 0, 1, 3, 0x81, 2, 0x83}) {
				t.Fatalf("associations %x", child.body[len(child.body)-10:])
			}
		}
	}
	if kinds != "hdlr pitm iloc iinf iprp " {
		t.Fatal("meta children", kinds)
	}
	if bytes.Contains(out, []byte("gridgrid")) {
		t.Fatal("master image data leaked into the thumbnail")
	}

	rotated, _ := thumbnailHEIC(true, 240, 320)
	out, err = heicEmbeddedThumbnail(bytes.NewReader(rotated), int64(len(rotated)))
	if err != nil || bytes.Contains(out, []byte("irot")) {
		t.Fatal("an already rotated thumbnail must not be rotated again", err)
	}
	plain, _ := thumbnailHEIC(false, 320, 240)
	if _, err := heicEmbeddedThumbnail(bytes.NewReader(plain), int64(len(plain))); err == nil {
		t.Fatal("a file without a thumbnail item must be rejected")
	}
	for cut := 0; cut < len(file); cut += 7 {
		if _, err := heicEmbeddedThumbnail(bytes.NewReader(file[:cut]), int64(cut)); err == nil {
			t.Fatal("truncated file accepted", cut)
		}
	}
	for i := 0; i < len(file)-len(payload)-8; i++ {
		damaged := append([]byte(nil), file...)
		damaged[i] ^= 0xff
		_, _ = heicEmbeddedThumbnail(bytes.NewReader(damaged), int64(len(damaged)))
	}

	reads := []string{}
	ranges := &liveMediaRanges{size: int64(len(file)), read: func(offset, length int64) ([]byte, error) {
		reads = append(reads, fmt.Sprint(offset, "+", length))
		return file[offset : offset+length], nil
	}}
	if out, err := heicEmbeddedThumbnail(ranges, int64(len(file))); err != nil || !bytes.HasSuffix(out, payload) || len(reads) != 1 {
		t.Fatal("a small file must be served from one device read", reads, err)
	}
}

func TestMediaThumbnailBackupRoutes(t *testing.T) {
	heic, heicPayload := thumbnailHEIC(true, 320, 240)
	plainHEIC, _ := thumbnailHEIC(false, 320, 240)
	base := historyMediaSamples(t)
	samples := []historyMediaSample{
		{"big.JPG", thumbnailPicture(t, "jpeg", 800, 600, 6), "image/jpeg"},
		{"shot.PNG", thumbnailPicture(t, "png", 640, 480, 0), "image/png"},
		{"live.HEIC", heic, "image/heic"},
		{"plain.heic", plainHEIC, "image/heic"},
		base[4], base[5],
	}
	for _, history := range []bool{false, true} {
		t.Run(fmt.Sprintf("history=%v", history), func(t *testing.T) {
			var a *application
			var h http.Handler
			var directory, listURL, revision string
			var urls []string
			if history {
				f := newHistoryMediaFixture(t, samples)
				a, h, directory, listURL, urls, revision = f.a, f.h, f.directory, f.listURL, f.urls, f.revision
				defer assertHistoryMediaIdle(t, f)
			} else {
				f := newCurrentMediaFixture(t, samples)
				a, h, directory, listURL, urls, revision = f.a, f.h, f.directory, f.listURL, f.urls, f.revision
			}
			lookups := 0
			rows := a.manifestRows
			a.manifestRows = func(ctx context.Context, file string, yield func(backupManifestRow) error) error {
				lookups++
				return rows(ctx, file, yield)
			}
			request := func(method, target string, match ...string) *httptest.ResponseRecorder {
				r := httptest.NewRequest(method, target, nil)
				r.Header.Set(csrfHeader, a.csrfManager.Token())
				if len(match) != 0 {
					r.Header.Set("If-None-Match", match[0])
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				return w
			}
			before := currentMediaSnapshot(t, directory)
			thumb := urls[0] + "&inline=1&thumb=1"
			w := request("GET", thumb)
			cfg, format, err := image.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
			etag := w.Header().Get("ETag")
			if w.Code != 200 || err != nil || format != "jpeg" || cfg.Width != 240 || cfg.Height != 320 || w.Body.Len() >= len(samples[0].data) {
				t.Fatal("JPEG thumbnail", w.Code, cfg, format, err, w.Body.Len())
			}
			if w.Header().Get("Content-Type") != "image/jpeg" || w.Header().Get("Cache-Control") != "private, no-cache" || len(etag) < 10 || w.Header().Get(mediaThumbnailHeader) != "1" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatal("thumbnail headers", w.Header())
			}
			generated := w.Body.Bytes()
			entries, err := os.ReadDir(filepath.Join(a.paths.ConfigsRoot, previewCacheDirectory))
			if err != nil || len(entries) != 1 {
				t.Fatal("thumbnail was not stored on disk", entries, err)
			}
			if w := request("GET", thumb, etag); w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("ETag") != etag {
				t.Fatal("revalidation", w.Code, w.Body.Len())
			}
			a.previewCache = previewCache{}
			if w := request("GET", thumb, `"stale"`); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), generated) {
				t.Fatal("restart must serve the stored thumbnail", w.Code)
			}
			if lookups > 1 {
				t.Fatal("manifest lookup repeated for an unchanged source", lookups)
			}
			if w := request("GET", urls[1]+"&inline=1&thumb=1"); w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" {
				t.Fatal("PNG thumbnail", w.Code, w.Body)
			}
			w = request("GET", urls[2]+"&inline=1&thumb=1")
			if w.Code != 200 || w.Header().Get("Content-Type") != "image/heic" || !bytes.HasSuffix(w.Body.Bytes(), heicPayload) || w.Body.Len() >= len(heic) || w.Header().Get("ETag") == "" {
				t.Fatal("HEIC embedded thumbnail", w.Code, w.Body.Len())
			}
			if w := request("GET", urls[2]+"&inline=1&thumb=1", w.Header().Get("ETag")); w.Code != 304 {
				t.Fatal("HEIC revalidation", w.Code)
			}
			// Anything without a server-side thumbnail still answers with the original.
			for _, i := range []int{3, 4} {
				w := request("GET", urls[i]+"&inline=1&thumb=1")
				if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), samples[i].data) || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get(mediaThumbnailHeader) != "" {
					t.Fatal("fallback to original", samples[i].name, w.Code, w.Header())
				}
			}
			if w := request("GET", urls[5]+"&inline=1&thumb=1"); w.Code != 415 {
				t.Fatal("video thumbnail must not stream the video", w.Code)
			}
			for i, suffix := range []string{"&inline=1", ""} {
				w := request("GET", urls[0]+suffix)
				if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), samples[0].data) || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("ETag") != "" {
					t.Fatal("original changed", i, w.Code, w.Header())
				}
			}
			for _, target := range []string{
				urls[0] + "&thumb=1", urls[0] + "&inline=1&thumb=0", urls[0] + "&inline=1&thumb=", urls[0] + "&inline=1&thumb=1&thumb=1",
				urls[0] + "&inline=1&thumb=1&cache=1", listURL + "&thumb=1", thumb + "&path=/etc/passwd",
			} {
				if w := request("GET", target); w.Code != 400 {
					t.Fatal("query accepted", target, w.Code)
				}
			}
			if w := request("POST", thumb); w.Code != 405 {
				t.Fatal("thumbnail POST", w.Code)
			}
			if w := request("GET", strings.Replace(thumb, revision, strings.Repeat("a", 64), 1), etag); w.Code != 409 {
				t.Fatal("stale revision", w.Code)
			}
			if w := request("GET", strings.Replace(thumb, fmt.Sprintf("%040x", 1), fmt.Sprintf("%040x", 99), 1), etag); w.Code != 404 {
				t.Fatal("missing manifest entry", w.Code)
			}
			a.authManager.enabled = true
			if w := request("GET", thumb, etag); w.Code != 401 || w.Body.Len() > 512 {
				t.Fatal("signed-out revalidation must not succeed", w.Code)
			}
			a.authManager.enabled = false
			if !history {
				a.backupInProgress["CONTROL"] = true
				if w := request("GET", thumb, etag); w.Code != 409 {
					t.Fatal("busy protection bypassed", w.Code)
				}
				delete(a.backupInProgress, "CONTROL")
			}
			if after := currentMediaSnapshot(t, directory); fmt.Sprint(before) != fmt.Sprint(after) {
				t.Fatal("thumbnails changed the backup")
			}
			file := filepath.Join(directory, "00", fmt.Sprintf("%040x", 1))
			info, _ := os.Stat(file)
			if err := os.WriteFile(file, thumbnailPicture(t, "jpeg", 600, 800, 0), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(file, time.Now(), info.ModTime().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			w = request("GET", thumb, etag)
			cfg, _, err = image.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
			if w.Code != 200 || err != nil || w.Header().Get("ETag") == etag || bytes.Equal(w.Body.Bytes(), generated) {
				t.Fatal("changed original reused the old thumbnail", w.Code, cfg, err)
			}
			if err := os.Rename(file, file+".moved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(file+".moved", file); err != nil {
				t.Fatal(err)
			}
			if w := request("GET", thumb); w.Code < 400 {
				t.Fatal("symlinked source accepted", w.Code)
			}
		})
	}
}

func TestMediaThumbnailLiveCacheAndHEIC(t *testing.T) {
	a, id, calls := liveMediaFixture(t)
	if a.paths.ConfigsRoot == "" {
		a.paths.ConfigsRoot = t.TempDir()
	}
	query := "&path=DCIM/100APPLE/a.png"
	first := liveMediaRequest(a, id, "thumbnail", query, "")
	if first.Code != 200 || first.Header().Get("Content-Type") != "image/jpeg" || first.Header().Get("Cache-Control") != "no-store" || first.Header().Get("ETag") != "" {
		t.Fatal("live thumbnail", first.Code, first.Header())
	}
	reads := strings.Count(strings.Join(*calls, ","), "read")
	second := liveMediaRequest(a, id, "thumbnail", query, "")
	if second.Code != 200 || !bytes.Equal(first.Body.Bytes(), second.Body.Bytes()) || strings.Count(strings.Join(*calls, ","), "read") != reads {
		t.Fatal("stored live thumbnail must not read the phone again", second.Code, *calls)
	}
	if a.connectionTasks != 0 || len(a.liveMediaReaders) != 0 {
		t.Fatal("live readers leaked")
	}

	for _, embedded := range []bool{true, false} {
		payload, thumb := thumbnailHEIC(embedded, 320, 240)
		payload = append(payload, bytes.Repeat([]byte{7}, 600<<10)...)
		var ranges []string
		a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
			for i, arg := range args {
				switch arg {
				case "stat":
					return json.Marshal(liveMediaMetadata{Size: int64(len(payload)), ModifiedNS: "456"})
				case "read":
					start, _ := strconv.ParseInt(args[i+2], 10, 64)
					count, _ := strconv.ParseInt(args[i+3], 10, 64)
					if start < 0 || count < 0 || start+count > int64(len(payload)) {
						return nil, errors.New("invalid synthetic range")
					}
					ranges = append(ranges, fmt.Sprint(start, "+", count))
					header, _ := json.Marshal(liveMediaMetadata{Size: int64(len(payload)), ModifiedNS: "456", Length: count})
					return append(append(header, '\n'), payload[start:start+count]...), nil
				}
			}
			return nil, errors.New("unsupported synthetic operation")
		}
		w := liveMediaRequest(a, id, "thumbnail", "&path=DCIM/100APPLE/a.heic", "")
		if embedded {
			if w.Code != 200 || w.Header().Get("Content-Type") != "image/heic" || !bytes.HasSuffix(w.Body.Bytes(), thumb) || w.Body.Len() > 4096 || len(ranges) != 1 || ranges[0] != fmt.Sprint(0, "+", 256<<10) {
				t.Fatal("live HEIC thumbnail must read only the head of the file", w.Code, w.Body.Len(), ranges)
			}
		} else if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), payload) {
			t.Fatal("live HEIC without a thumbnail must still return the original", w.Code, w.Body.Len(), ranges)
		}
		if w := liveMediaRequest(a, id, "preview", "&path=DCIM/100APPLE/a.heic", ""); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), payload) {
			t.Fatal("live preview must stay the original", w.Code)
		}
		if a.connectionTasks != 0 || len(a.liveMediaReaders) != 0 {
			t.Fatal("live readers leaked")
		}
	}
}

func TestPreviewCacheEvictsOldestOwnedEntries(t *testing.T) {
	configs := t.TempDir()
	dir := filepath.Join(configs, previewCacheDirectory)
	data := previewJPEG(t, 4, 4, 60)
	var cache previewCache
	oldest, newer := makePreviewCacheKey("oldest"), makePreviewCacheKey("newer")
	for i, key := range []previewCacheKey{oldest, newer} {
		if err := cache.put(configs, key, data); err != nil {
			t.Fatal(err)
		}
		stamp := time.Now().Add(time.Duration(i-10) * time.Hour)
		if err := os.Chtimes(filepath.Join(dir, key.filename()), stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	// Foreign files are never deleted, so only one owned entry has to go.
	for i := 0; i < previewCacheMaxFiles-2; i++ {
		previewSparseFile(t, filepath.Join(dir, fmt.Sprintf("foreign-%d", i)), 0)
	}
	var restarted previewCache
	if err := restarted.put(configs, makePreviewCacheKey("incoming"), data); err != nil {
		t.Fatal("full cache must evict instead of failing", err)
	}
	if got, err := restarted.get(configs, oldest); got != nil || err != nil {
		t.Fatal("oldest entry survived", err)
	}
	if got, err := restarted.get(configs, makePreviewCacheKey("incoming")); !bytes.Equal(got, data) || err != nil {
		t.Fatal("incoming entry missing", err)
	}
	entries, err := os.ReadDir(dir)
	foreign := 0
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "foreign-") {
			foreign++
		}
	}
	if err != nil || len(entries) > previewCacheMaxFiles || foreign != previewCacheMaxFiles-2 {
		t.Fatal("quota or foreign files not preserved", len(entries), foreign, err)
	}
}

// Optional: repackages real HEIC files so an external decoder can check the output.
func TestMediaThumbnailHEICSamples(t *testing.T) {
	samples, out := os.Getenv("IPHONEBACKUP_TEST_HEIC_SAMPLES"), os.Getenv("IPHONEBACKUP_TEST_HEIC_OUT")
	if samples == "" || out == "" {
		t.Skip("set IPHONEBACKUP_TEST_HEIC_SAMPLES and IPHONEBACKUP_TEST_HEIC_OUT to repackage real HEIC files")
	}
	names, err := filepath.Glob(filepath.Join(samples, "*.heic"))
	if err != nil || len(names) == 0 {
		t.Fatal("no samples", err)
	}
	for _, name := range names {
		file, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		info, _ := file.Stat()
		thumb, err := heicEmbeddedThumbnail(file, info.Size())
		file.Close()
		if err != nil {
			t.Logf("%s: no embedded thumbnail (%d bytes)", filepath.Base(name), info.Size())
			continue
		}
		t.Logf("%s: %d -> %d bytes", filepath.Base(name), info.Size(), len(thumb))
		if err := os.WriteFile(filepath.Join(out, filepath.Base(name)+".thumb"), thumb, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func BenchmarkMediaThumbnailPhoto(b *testing.B) {
	picture := image.NewYCbCr(image.Rect(0, 0, 4032, 3024), image.YCbCrSubsampleRatio420)
	seed := uint32(1)
	for i := range picture.Y {
		seed = seed*1664525 + 1013904223
		picture.Y[i] = uint8(i%picture.YStride/16) + uint8(seed>>28)
	}
	for i := range picture.Cb {
		picture.Cb[i], picture.Cr[i] = uint8(i/picture.CStride/8), uint8(i%picture.CStride/8)
	}
	var source bytes.Buffer
	if err := jpeg.Encode(&source, picture, &jpeg.Options{Quality: 90}); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for b.Loop() {
		thumb, err := scaleMediaThumbnail(source.Bytes())
		if err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(source.Len()), "source-bytes")
		b.ReportMetric(float64(len(thumb)), "thumb-bytes")
	}
}
