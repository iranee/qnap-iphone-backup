package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"iphonebackup/internal/i18n"
)

const (
	liveHomeJSONLimit      = 32 << 20
	liveHomeWallpaperLimit = 8 << 20
	liveHomeIconLimit      = 300 << 10
	liveHomeOutputLimit    = 300 << 10
	liveHomePixelLimit     = 32_000_000
	liveHomeMaxIcons       = 80
)

var errLiveHomeData = errors.New("unsupported home layout data")

// Authentication belongs to the existing live-media route middleware. This
// handler only reads SpringBoard's wallpaper, icon state and icon PNGs; it is
// a layout reconstruction, not a screenshot or video capture. Nothing is saved.
func (app *application) handleLiveHome(w http.ResponseWriter, r *http.Request, udid string, q url.Values) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		liveAppsJSON(w, r, http.StatusMethodNotAllowed, apiMessage(w, i18n.MethodNotAllowed, nil, true))
		return
	}
	if len(q) != 0 || r.URL.RawQuery != "" || r.URL.ForceQuery || !udidPattern.MatchString(udid) {
		liveAppsJSON(w, r, http.StatusBadRequest, apiMessage(w, i18n.InvalidForm, nil, true))
		return
	}
	if !app.liveMediaAvailable() {
		liveAppsError(w, r, http.StatusServiceUnavailable, "live_media_unavailable")
		return
	}
	d, release, err := app.acquireLiveMedia(udid)
	if err != nil {
		// Preserve existing admission codes, but never send diagnostic details.
		payload := operationErrorPayload(w, err, i18n.OperationFailed)
		delete(payload, "detail")
		delete(payload, "message_context")
		liveAppsJSON(w, r, http.StatusConflict, payload)
		return
	}
	defer release()
	current := func() bool {
		if !app.liveMediaCurrent(d) {
			liveAppsError(w, r, http.StatusConflict, "live_media_changed")
			return false
		}
		return true
	}
	if !current() {
		return
	}
	if r.Method == http.MethodHead {
		// Do not invoke even a capability probe or stat for HEAD.
		w.Header().Set("Content-Type", "image/png")
		w.WriteHeader(http.StatusOK)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// readLiveMediaOutput waits for complete EOF AND helper exit 0. A helper
	// that emits a valid JSON prefix and then fails must not produce an image.
	data, err := app.readLiveMediaOutput(ctx, d, liveHomeJSONLimit, "home-preview")
	if !current() {
		return
	}
	if err != nil || ctx.Err() != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	preview, err := renderLiveHome(ctx, data)
	if !current() {
		return
	}
	if err != nil || ctx.Err() != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(preview)))
	_, _ = w.Write(preview)
}

// Bounded token parsing avoids materializing a deeply nested/wide plist. It
// also rejects duplicate keys, invalid UTF-8 and trailing JSON. Unknown state
// fields remain data (not instructions); the envelope is checked separately.
func liveHomeJSON(ctx context.Context, data []byte) (map[string]any, error) {
	if len(data) == 0 || len(data) > liveHomeJSONLimit || !utf8.Valid(data) {
		return nil, errLiveHomeData
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	nodes := 0
	var value func(int) (any, error)
	value = func(depth int) (any, error) {
		nodes++
		if depth > 24 || nodes > 20000 || ctx.Err() != nil {
			return nil, errLiveHomeData
		}
		token, err := decoder.Token()
		if err != nil {
			return nil, errLiveHomeData
		}
		delim, container := token.(json.Delim)
		if !container {
			return token, nil
		}
		switch delim {
		case '{':
			object := make(map[string]any)
			for decoder.More() {
				key, err := decoder.Token()
				name, ok := key.(string)
				if err != nil || !ok || len(name) > 1024 || len(object) >= 128 {
					return nil, errLiveHomeData
				}
				if _, exists := object[name]; exists {
					return nil, errLiveHomeData
				}
				object[name], err = value(depth + 1)
				if err != nil {
					return nil, err
				}
			}
			if end, err := decoder.Token(); err != nil || end != json.Delim('}') {
				return nil, errLiveHomeData
			}
			return object, nil
		case '[':
			array := make([]any, 0)
			for decoder.More() {
				if len(array) >= 1024 {
					return nil, errLiveHomeData
				}
				item, err := value(depth + 1)
				if err != nil {
					return nil, err
				}
				array = append(array, item)
			}
			if end, err := decoder.Token(); err != nil || end != json.Delim(']') {
				return nil, errLiveHomeData
			}
			return array, nil
		}
		return nil, errLiveHomeData
	}
	root, err := value(0)
	object, ok := root.(map[string]any)
	if err != nil || !ok {
		return nil, errLiveHomeData
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errLiveHomeData
	}
	return object, nil
}

type liveHomeGrid [][]any

// Only explicit row arrays establish screen geometry. Do not guess a default
// four-column desktop for flattened or newer, unsupported icon-state formats.
func liveHomeRows(value any) (liveHomeGrid, bool) {
	rows, ok := value.([]any)
	if !ok || len(rows) > 16 {
		return nil, false
	}
	grid := make(liveHomeGrid, len(rows))
	for i, row := range rows {
		cells, ok := row.([]any)
		if !ok || len(cells) > 16 {
			return nil, false
		}
		for _, cell := range cells {
			if _, nested := cell.([]any); nested {
				return nil, false
			}
		}
		grid[i] = cells
	}
	return grid, true
}

func liveHomeLayout(state any) (dock, page liveHomeGrid, ok bool) {
	pages, valid := state.([]any)
	if !valid || len(pages) < 2 || len(pages) > 64 {
		return nil, nil, false
	}
	// Validate page boundaries even on pages that are not rendered.
	for i, raw := range pages {
		grid, valid := liveHomeRows(raw)
		if !valid {
			return nil, nil, false
		}
		if i == 0 {
			dock = grid
		} else if i == 1 {
			page = grid
		}
	}
	return dock, page, true
}

type liveHomeContextReader struct {
	ctx context.Context
	io.Reader
}

func (r liveHomeContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func liveHomePNG(ctx context.Context, value any, limit int) (image.Image, error) {
	encoded, ok := value.(string)
	if !ok || len(encoded) == 0 || len(encoded) > base64.StdEncoding.EncodedLen(limit) || strings.ContainsAny(encoded, "\r\n") {
		return nil, errLiveHomeData
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(data) > limit || len(data) < 33 || string(data[:8]) != "\x89PNG\r\n\x1a\n" {
		return nil, errLiveHomeData
	}
	// Check IHDR dimensions before even DecodeConfig, never allocate from an
	// unchecked image header. Check complete chunk framing, including IEND,
	// because png.Decode itself accepts trailing bytes after a valid image.
	if binary.BigEndian.Uint32(data[8:12]) != 13 || string(data[12:16]) != "IHDR" {
		return nil, errLiveHomeData
	}
	width, height := uint64(binary.BigEndian.Uint32(data[16:20])), uint64(binary.BigEndian.Uint32(data[20:24]))
	if width == 0 || height == 0 || width > liveHomePixelLimit || height > liveHomePixelLimit || width*height > liveHomePixelLimit {
		return nil, errLiveHomeData
	}
	ended := false
	for at := 8; at < len(data); {
		if len(data)-at < 12 {
			return nil, errLiveHomeData
		}
		n := uint64(binary.BigEndian.Uint32(data[at : at+4]))
		if n > uint64(len(data)-at-12) {
			return nil, errLiveHomeData
		}
		kind := string(data[at+4 : at+8])
		at += int(n) + 12
		if kind == "acTL" || kind == "fcTL" || kind == "fdAT" {
			return nil, errLiveHomeData
		}
		if kind == "IEND" {
			if n != 0 || at != len(data) {
				return nil, errLiveHomeData
			}
			ended = true
		}
	}
	if !ended || ctx.Err() != nil {
		return nil, errLiveHomeData
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != int(width) || cfg.Height != int(height) {
		return nil, errLiveHomeData
	}
	img, err := png.Decode(liveHomeContextReader{ctx, bytes.NewReader(data)})
	if err != nil || ctx.Err() != nil {
		return nil, errLiveHomeData
	}
	return img, nil
}

// Nearest-neighbour, centered cover sampling uses only the standard library.
// Retain only small copies of icons, never 80 full decoded source images.
func liveHomeCover(src image.Image, width, height int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	cw, ch := sw, sh
	if int64(sw)*int64(height) > int64(sh)*int64(width) {
		cw = max(1, sh*width/height)
	} else {
		ch = max(1, sw*height/width)
	}
	ox, oy := b.Min.X+(sw-cw)/2, b.Min.Y+(sh-ch)/2
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			dst.Set(x, y, src.At(ox+x*cw/width, oy+y*ch/height))
		}
	}
	return dst
}

func renderLiveHome(ctx context.Context, data []byte) ([]byte, error) {
	reply, err := liveHomeJSON(ctx, data)
	if err != nil || len(reply) != 4 {
		return nil, errLiveHomeData
	}
	for _, key := range []string{"wallpaper", "screen", "state", "icons"} {
		if _, exists := reply[key]; !exists {
			return nil, errLiveHomeData
		}
	}
	dock, page, ok := liveHomeLayout(reply["state"])
	entries, iconsOK := reply["icons"].([]any)
	if !ok || !iconsOK || len(entries) == 0 || len(entries) > liveHomeMaxIcons {
		return nil, errLiveHomeData
	}
	var wallpaper image.Image
	height := 480
	if reply["wallpaper"] != nil {
		wallpaper, err = liveHomePNG(ctx, reply["wallpaper"], liveHomeWallpaperLimit)
		if err != nil {
			return nil, err
		}
		height = int(int64(wallpaper.Bounds().Dy()) * 240 / int64(wallpaper.Bounds().Dx()))
	}
	if reply["screen"] != nil {
		screen, valid := reply["screen"].(map[string]any)
		if !valid || len(screen) != 2 {
			return nil, errLiveHomeData
		}
		widthValue, widthOK := screen["width"].(json.Number)
		heightValue, heightOK := screen["height"].(json.Number)
		width, widthErr := strconv.Atoi(string(widthValue))
		screenHeight, heightErr := strconv.Atoi(string(heightValue))
		if !widthOK || !heightOK || widthErr != nil || heightErr != nil || width < 1 || screenHeight < 1 || width > 16384 || screenHeight > 16384 {
			return nil, errLiveHomeData
		}
		height = screenHeight * 240 / width
	}
	height = max(240, min(640, height))
	var canvas *image.RGBA
	if wallpaper != nil {
		canvas = liveHomeCover(wallpaper, 240, height)
	} else {
		canvas = image.NewRGBA(image.Rect(0, 0, 240, height))
		draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.RGBA{32, 36, 44, 255}), image.Point{}, draw.Src)
	}
	wallpaper = nil
	icons := make(map[string]image.Image, len(entries))
	for _, entry := range entries {
		item, ok := entry.(map[string]any)
		id, _ := item["id"].(string)
		if !ok || len(item) != 2 || !validLiveAppID(id) || icons[id] != nil {
			return nil, errLiveHomeData
		}
		icon, err := liveHomePNG(ctx, item["png"], liveHomeIconLimit)
		if err != nil {
			return nil, err
		}
		icons[id] = liveHomeCover(icon, 64, 64)
	}
	visible := liveHomeDrawGrid(canvas, page, image.Rect(12, 26, 228, height-88), icons, false)
	visible += liveHomeDrawGrid(canvas, dock, image.Rect(12, height-68, 228, height-12), icons, true)
	if visible == 0 || ctx.Err() != nil {
		return nil, errLiveHomeData
	}
	return liveHomeEncode(ctx, canvas)
}

// Unknown/widget cells are deliberately blank, even when they carry an app
// identifier. Do not collapse their slots or invent their text/content/spans.
func liveHomeCellImage(value any, icons map[string]image.Image) image.Image {
	cell, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	for key := range cell {
		if strings.Contains(strings.ToLower(key), "widget") {
			return nil
		}
	}
	for _, key := range []string{"iconType", "type"} {
		if kind, exists := cell[key]; exists && kind != "application" && kind != "app" && kind != "folder" {
			return nil
		}
	}
	if lists, exists := cell["iconLists"]; exists {
		// iconLists are folder pages. Support an explicitly row-structured
		// first page, or its ordered icon list (SpringBoard's 3x3 miniature).
		pages, ok := lists.([]any)
		if !ok || len(pages) == 0 || len(pages) > 64 {
			return nil
		}
		first, ok := pages[0].([]any)
		if !ok || len(first) > 256 {
			return nil
		}
		grid, rows := liveHomeRows(first)
		if !rows {
			grid = make(liveHomeGrid, 3)
			for i, child := range first[:min(9, len(first))] {
				if _, nested := child.([]any); nested {
					return nil
				}
				grid[i/3] = append(grid[i/3], child)
			}
		}
		folder := image.NewRGBA(image.Rect(0, 0, 64, 64))
		count := 0
		for y, row := range grid[:min(3, len(grid))] {
			for x, raw := range row[:min(3, len(row))] {
				child, ok := raw.(map[string]any)
				if !ok || child["iconLists"] != nil {
					continue // No recursive/synthetic nested folder icons.
				}
				icon := liveHomeCellImage(child, icons)
				if icon == nil {
					continue
				}
				if count == 0 {
					liveHomeRoundDraw(folder, folder.Bounds(), image.NewUniform(color.NRGBA{255, 255, 255, 90}), 12)
				}
				r := image.Rect(6+x*18, 6+y*18, 22+x*18, 22+y*18)
				liveHomeRoundDraw(folder, r, liveHomeCover(icon, 16, 16), 3)
				count++
			}
		}
		if count > 0 {
			return folder
		}
		return nil
	}
	if cell["iconType"] == "folder" || cell["type"] == "folder" {
		return nil
	}
	id, _ := cell["displayIdentifier"].(string)
	return icons[id]
}

func liveHomeDrawGrid(dst *image.RGBA, grid liveHomeGrid, area image.Rectangle, icons map[string]image.Image, dock bool) int {
	columns := 0
	for _, row := range grid {
		columns = max(columns, len(row))
	}
	if columns == 0 || len(grid) == 0 {
		return 0
	}
	cw, ch := area.Dx()/columns, min(62, area.Dy()/len(grid))
	size := min(38, min(cw-8, ch-8))
	if size < 1 {
		return 0
	}
	count := 0
	for y, row := range grid {
		for x, cell := range row {
			icon := liveHomeCellImage(cell, icons)
			if icon == nil {
				continue
			}
			if dock && count == 0 {
				liveHomeRoundDraw(dst, area.Inset(-4), image.NewUniform(color.NRGBA{255, 255, 255, 68}), 15)
			}
			left, top := area.Min.X+x*cw+(cw-size)/2, area.Min.Y+y*ch+(ch-size)/2
			r := image.Rect(left, top, left+size, top+size)
			liveHomeRoundDraw(dst, r, liveHomeCover(icon, size, size), max(1, size/5))
			count++
		}
	}
	return count
}

func liveHomeRoundDraw(dst draw.Image, rect image.Rectangle, src image.Image, radius int) {
	mask := image.NewAlpha(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	for y := 0; y < rect.Dy(); y++ {
		for x := 0; x < rect.Dx(); x++ {
			dx := max(0, max(radius-x-1, x-(rect.Dx()-radius)))
			dy := max(0, max(radius-y-1, y-(rect.Dy()-radius)))
			if dx*dx+dy*dy <= radius*radius {
				mask.SetAlpha(x, y, color.Alpha{255})
			}
		}
	}
	draw.DrawMask(dst, rect, src, src.Bounds().Min, mask, image.Point{}, draw.Over)
}

func liveHomeEncode(ctx context.Context, canvas *image.RGBA) ([]byte, error) {
	encoder := png.Encoder{CompressionLevel: png.BestCompression}
	for _, width := range []int{240, 160} {
		if ctx.Err() != nil {
			return nil, errLiveHomeData
		}
		if width != canvas.Bounds().Dx() {
			canvas = liveHomeCover(canvas, width, canvas.Bounds().Dy()*width/canvas.Bounds().Dx())
		}
		var out bytes.Buffer
		if err := encoder.Encode(&out, canvas); err != nil {
			return nil, errLiveHomeData
		}
		if out.Len() <= liveHomeOutputLimit && ctx.Err() == nil {
			return out.Bytes(), nil
		}
	}
	return nil, errLiveHomeData
}
