package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"iphonebackup/internal/i18n"
)

const (
	liveAppsPageSize     = 90
	liveAppsMaxItems     = 5000
	liveAppsIconLimit    = 300 << 10
	liveAppsPreviewLimit = 32 << 20
)

var errLiveAppsData = errors.New("invalid live apps data")

type liveAppsApplication struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type liveAppsItem struct {
	Path     string `json:"path"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
}

func validLiveAppID(id string) bool {
	if len(id) < 1 || len(id) > 255 || id[0] == '-' {
		return false
	}
	for _, c := range []byte(id) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func liveAppsText(value string, limit int) bool {
	if !utf8.ValidString(value) || len(value) > limit {
		return false
	}
	for _, r := range value {
		if r < 32 || r >= 127 && r <= 159 {
			return false
		}
	}
	return true
}

// Paths are always relative to the HouseArrest VendDocuments root. Do not
// clean them: normalization would turn a rejected traversal into a valid path.
func validLiveAppPath(value string, root bool) bool {
	if value == "" {
		return root
	}
	if !liveAppsText(value, 1024) || strings.Contains(value, "\\") {
		return false
	}
	parts := strings.Split(value, "/")
	if len(parts) > 24 {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func liveAppsQuery(op string, q url.Values) (int, bool) {
	allowed := map[string]bool{"category": true}
	switch op {
	case "apps":
		allowed["prepare"] = true
	case "app-icon":
		allowed["app"] = true
	case "list":
		for _, key := range []string{"app", "path", "q", "after", "revision", "prepare"} {
			allowed[key] = true
		}
	case "download", "preview":
		allowed["app"], allowed["path"] = true, true
	case "folder-download":
		allowed["app"], allowed["path"], allowed["revision"] = true, true, true
		if !q.Has("revision") {
			return 0, false
		}
	default:
		return 0, false
	}
	for key, values := range q {
		if !allowed[key] || len(values) != 1 {
			return 0, false
		}
	}
	if q.Get("category") != "apps" && !(op == "app-icon" && !q.Has("category")) {
		return 0, false
	}
	if op != "apps" && !validLiveAppID(q.Get("app")) {
		return 0, false
	}
	if op == "list" || op == "download" || op == "preview" || op == "folder-download" {
		if !validLiveAppPath(q.Get("path"), op == "list" || op == "folder-download") {
			return 0, false
		}
	}
	if !liveListTokenValid(q) || !liveAppsText(q.Get("q"), 256) {
		return 0, false
	}
	if q.Has("revision") && (len(q.Get("revision")) != 64 || strings.Trim(q.Get("revision"), "0123456789abcdef") != "") {
		return 0, false
	}
	after := 0
	if q.Has("after") {
		value := q.Get("after")
		if len(value) == 0 || len(value) > 4 || strings.Trim(value, "0123456789") != "" {
			return 0, false
		}
		var err error
		after, err = strconv.Atoi(value)
		if err != nil || after > liveAppsMaxItems {
			return 0, false
		}
	}
	return after, true
}

func liveAppsJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err) // All callers pass bounded, JSON-compatible local structs.
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func liveAppsError(w http.ResponseWriter, r *http.Request, status int, code string) {
	liveAppsJSON(w, r, status, map[string]any{"error": true, "code": code})
}

// Reject duplicate object keys, invalid UTF-8, unknown fields and trailing
// JSON, rather than accepting the last of conflicting helper values.
func liveAppsDecode(data []byte, target any) error {
	if !utf8.Valid(data) {
		return errLiveAppsData
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var check func(int) error
	check = func(depth int) error {
		if depth > 8 {
			return errLiveAppsData
		}
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := make(map[string]bool)
			for decoder.More() {
				key, err := decoder.Token()
				if err != nil {
					return err
				}
				name, ok := key.(string)
				if !ok || seen[name] {
					return errLiveAppsData
				}
				seen[name] = true
				if err := check(depth + 1); err != nil {
					return err
				}
			}
		case '[':
			for decoder.More() {
				if err := check(depth + 1); err != nil {
					return err
				}
			}
		default:
			return errLiveAppsData
		}
		_, err = decoder.Token()
		return err
	}
	if err := check(0); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errLiveAppsData
	}
	decoder = json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

func (app *application) liveAppsOutput(ctx context.Context, d *device, limit int64, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	data, err := app.readLiveMediaOutput(ctx, d, limit, args...)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !app.liveMediaCurrent(d) {
		return nil, errLiveMediaChanged
	}
	return data, nil
}

func liveAppsNameLess(a, b string) bool {
	x, y := strings.ToLower(a), strings.ToLower(b)
	if x != y {
		return x < y
	}
	return a < b
}

func (app *application) liveAppsEnumerate(ctx context.Context, d *device) ([]liveAppsApplication, error) {
	data, err := app.liveAppsOutput(ctx, d, 8<<20, "apps")
	if err != nil {
		return nil, err
	}
	var reply struct {
		Items []liveAppsApplication `json:"items"`
	}
	if err := liveAppsDecode(data, &reply); err != nil || reply.Items == nil || len(reply.Items) > 1024 {
		return nil, errLiveAppsData
	}
	seen := make(map[string]bool)
	for _, item := range reply.Items {
		if !validLiveAppID(item.ID) || item.Name == "" || !liveAppsText(item.Name, 1024) || seen[item.ID] {
			return nil, errLiveAppsData
		}
		seen[item.ID] = true
	}
	sort.Slice(reply.Items, func(i, j int) bool {
		a, b := reply.Items[i], reply.Items[j]
		if a.Name != b.Name {
			return liveAppsNameLess(a.Name, b.Name)
		}
		return a.ID < b.ID
	})
	return reply.Items, nil
}

func (app *application) liveAppsDirectory(ctx context.Context, d *device, id, dir string) ([]liveAppsItem, string, error) {
	data, err := app.liveAppsOutput(ctx, d, 32<<20, "app-list", id, dir)
	if err != nil {
		return nil, "", err
	}
	var reply struct {
		Items []struct {
			Path     string `json:"path"`
			Name     string `json:"name"`
			Kind     string `json:"kind"`
			Size     *int64 `json:"size"`
			Modified string `json:"modified"`
		} `json:"items"`
	}
	if err := liveAppsDecode(data, &reply); err != nil || reply.Items == nil || len(reply.Items) > liveAppsMaxItems {
		return nil, "", errLiveAppsData
	}
	items := make([]liveAppsItem, 0, len(reply.Items))
	seen := make(map[string]bool)
	for _, item := range reply.Items {
		parent := path.Dir(item.Path)
		if parent == "." {
			parent = ""
		}
		if !validLiveAppPath(item.Path, false) || parent != dir || item.Name != path.Base(item.Path) || item.Kind != "file" && item.Kind != "directory" || item.Size == nil || *item.Size < 0 || seen[item.Path] {
			return nil, "", errLiveAppsData
		}
		if _, err := time.Parse(time.RFC3339Nano, item.Modified); err != nil {
			return nil, "", errLiveAppsData
		}
		seen[item.Path] = true
		items = append(items, liveAppsItem{item.Path, item.Name, item.Kind, *item.Size, item.Modified})
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Kind != b.Kind {
			return a.Kind == "directory"
		}
		if a.Name != b.Name {
			return liveAppsNameLess(a.Name, b.Name)
		}
		return a.Path < b.Path
	})
	canonical, _ := json.Marshal(struct {
		Device, Transport, App, Path string
		Generation                   uint64
		Items                        []liveAppsItem
	}{d.UDID, d.Connection, id, dir, d.liveMediaGeneration, items})
	sum := sha256.Sum256(canonical)
	return items, hex.EncodeToString(sum[:]), nil
}

// handleLiveApps owns validation and the complete response; the caller only
// dispatches to it after parsing the URL query. Listing snapshots are bounded and
// memory-only; downloads always revalidate through the original helper protocol.
func (app *application) handleLiveApps(w http.ResponseWriter, r *http.Request, udid, op string, q url.Values) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		liveAppsError(w, r, http.StatusMethodNotAllowed, "live_method_not_allowed")
		return
	}
	switch op {
	case "apps", "list", "download", "preview", "app-icon", "folder-download":
	default:
		liveAppsError(w, r, http.StatusNotFound, "live_not_found")
		return
	}
	after, valid := liveAppsQuery(op, q)
	if !valid || !udidPattern.MatchString(udid) || len(r.URL.RawQuery) > 8192 {
		liveAppsError(w, r, http.StatusBadRequest, "live_invalid_request")
		return
	}
	if op == "folder-download" && len(r.Header.Values("Range")) != 0 {
		w.Header().Set("Accept-Ranges", "none")
		liveAppsError(w, r, http.StatusRequestedRangeNotSatisfiable, "live_range_not_supported")
		return
	}
	if !app.liveMediaAvailable() {
		if op == "app-icon" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		liveAppsError(w, r, http.StatusServiceUnavailable, "live_unavailable")
		return
	}
	if op == "apps" || op == "list" {
		app.handleLiveAppsList(w, r, udid, op, q, after)
		return
	}
	d, release, err := app.acquireLiveMedia(udid)
	if err != nil {
		code := "live_unavailable"
		var localized *i18n.Error
		if errors.As(err, &localized) && localized.Code == i18n.Busy || errors.Is(err, errDeviceBusy) {
			code = "live_busy"
		}
		liveAppsError(w, r, http.StatusConflict, code)
		return
	}
	defer release()
	switch op {
	case "app-icon":
		app.serveLiveAppIcon(w, r, d, q.Get("app"))
	case "folder-download":
		app.serveLiveAppFolder(w, r, d, q.Get("app"), q.Get("path"), q.Get("revision"))
	default:
		app.serveLiveAppFile(w, r, d, q.Get("app"), q.Get("path"), op)
	}
}

func (app *application) handleLiveAppsList(w http.ResponseWriter, r *http.Request, udid, op string, q url.Values, after int) {
	operation := "apps"
	if op == "list" {
		operation = "app-dir"
	}
	var result liveListResult
	var err error
	if r.Method == http.MethodHead {
		app.mu.RLock()
		_, err = app.liveListDeviceUnsafe(udid)
		app.mu.RUnlock()
	} else {
		result, err = app.liveListPoll(udid, operation, q.Get("app"), q.Get("path"), q.Get("prepare"), false)
	}
	if err != nil {
		code, status := "live_unavailable", http.StatusConflict
		var localized *i18n.Error
		switch {
		case errors.Is(err, errLiveListFull):
			code, status = "live_queue_full", http.StatusServiceUnavailable
		case errors.Is(err, errLiveMediaChanged):
			code = "live_changed"
		case errors.As(err, &localized) && localized.Code == i18n.Busy || errors.Is(err, errDeviceBusy):
			code = "live_busy"
		}
		liveAppsError(w, r, status, code)
		return
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		return
	}
	if result.loading {
		liveListLoading(w, r, result, "apps", q.Get("app"), q.Get("path"))
		return
	}
	if app.liveAppsReplyError(w, r, result.device, result.err) {
		return
	}
	if op == "apps" {
		liveAppsJSON(w, r, http.StatusOK, map[string]any{"state": "ready", "items": result.apps})
		return
	}
	items, revision := result.items, result.revision
	if q.Has("after") && q.Get("revision") != revision || q.Has("revision") && q.Get("revision") != revision {
		liveAppsError(w, r, http.StatusConflict, "live_changed")
		return
	}
	filtered := make([]liveAppsItem, 0, len(items))
	term := strings.ToLower(q.Get("q"))
	for _, item := range items {
		if strings.Contains(strings.ToLower(item.Name), term) {
			filtered = append(filtered, item)
		}
	}
	if after > len(filtered) {
		liveAppsError(w, r, http.StatusBadRequest, "live_invalid_request")
		return
	}
	end := min(after+liveAppsPageSize, len(filtered))
	next := ""
	if end < len(filtered) {
		next = strconv.Itoa(end)
	}
	if app.liveAppsReplyError(w, r, result.device, nil) {
		return
	}
	liveAppsJSON(w, r, http.StatusOK, map[string]any{"state": "ready", "items": filtered[after:end], "total": len(filtered), "next": next, "revision": revision, "upload": false, "delete": false, "directories": false})
}

func (app *application) liveAppsReplyError(w http.ResponseWriter, r *http.Request, d *device, err error) bool {
	if errors.Is(err, errLiveMediaChanged) || !app.liveMediaCurrent(d) {
		liveAppsError(w, r, http.StatusConflict, "live_changed")
		return true
	}
	if err != nil || r.Context().Err() != nil {
		liveAppsError(w, r, http.StatusBadGateway, "live_read_failed")
		return true
	}
	return false
}

func liveAppsMetadata(data []byte, read bool) (liveMediaMetadata, error) {
	var wire struct {
		Size       *int64 `json:"size"`
		ModifiedNS string `json:"modified_ns"`
		Length     *int64 `json:"length,omitempty"`
	}
	if err := liveAppsDecode(data, &wire); err != nil || wire.Size == nil || *wire.Size < 0 || wire.ModifiedNS == "" || len(wire.ModifiedNS) > 20 || strings.Trim(wire.ModifiedNS, "0123456789") != "" || read && (wire.Length == nil || *wire.Length < 0) || !read && wire.Length != nil {
		return liveMediaMetadata{}, errLiveAppsData
	}
	if _, err := strconv.ParseUint(wire.ModifiedNS, 10, 64); err != nil {
		return liveMediaMetadata{}, errLiveAppsData
	}
	metadata := liveMediaMetadata{Size: *wire.Size, ModifiedNS: wire.ModifiedNS}
	if read {
		metadata.Length = *wire.Length
	}
	return metadata, nil
}

func (app *application) liveAppStat(ctx context.Context, d *device, id, name string) (liveMediaMetadata, error) {
	data, err := app.liveAppsOutput(ctx, d, 4096, "app-stat", id, name)
	if err != nil {
		return liveMediaMetadata{}, err
	}
	return liveAppsMetadata(data, false)
}

func (app *application) openLiveAppRange(ctx context.Context, d *device, id, name string, metadata liveMediaMetadata, start, length int64) (io.Reader, func(), error) {
	stream, closeStream := app.openLiveMediaOutput(ctx, d, "app-read", id, name, strconv.FormatInt(start, 10), strconv.FormatInt(length, 10))
	reader := bufio.NewReaderSize(stream, 4096)
	line, err := reader.ReadSlice('\n')
	var actual liveMediaMetadata
	if err == nil {
		actual, err = liveAppsMetadata(line, true)
	}
	if err == nil && (actual.Size != metadata.Size || actual.ModifiedNS != metadata.ModifiedNS || actual.Length != length) {
		err = errLiveMediaChanged
	}
	if err != nil {
		closeStream()
		return nil, nil, err
	}
	return reader, closeStream, nil
}

func liveAppsImage(data []byte, name string, pixels int64) bool {
	if !liveMediaSignature(name, data) {
		return false
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	return err == nil && "image/"+format == liveMediaMIME(name) && cfg.Width > 0 && cfg.Height > 0 && int64(cfg.Width) <= pixels && int64(cfg.Height) <= pixels && int64(cfg.Width)*int64(cfg.Height) <= pixels
}

func (app *application) serveLiveAppIcon(w http.ResponseWriter, r *http.Request, d *device, id string) {
	data, err := app.liveAppsOutput(r.Context(), d, liveAppsIconLimit, "app-icon", id)
	if err != nil || !liveAppsImage(data, "icon.png", 4_000_000) || !app.liveMediaCurrent(d) || r.Context().Err() != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (app *application) serveLiveAppFile(w http.ResponseWriter, r *http.Request, d *device, id, name, op string) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	metadata, err := app.liveAppStat(ctx, d, id, name)
	if app.liveAppsReplyError(w, r, d, err) {
		return
	}
	mimeType := "application/octet-stream"
	if op == "preview" {
		mimeType = liveMediaMIME(name)
		// Only formats with a standard-library dimension decoder are inlined.
		// HEIC/WebP and all active content remain attachment-only downloads.
		if metadata.Size == 0 || metadata.Size > liveAppsPreviewLimit || mimeType != "image/jpeg" && mimeType != "image/png" && mimeType != "image/gif" {
			liveAppsError(w, r, http.StatusUnsupportedMediaType, "live_unsupported")
			return
		}
	}
	start, length, partial, err := liveMediaRange(r.Header.Get("Range"), metadata.Size)
	if err != nil || len(r.Header.Values("Range")) > 1 {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", metadata.Size))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	setHeaders := func() {
		w.Header().Set("Content-Type", mimeType)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
		disposition := "attachment"
		if op == "preview" {
			disposition = "inline"
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": path.Base(name)}))
		if partial {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, metadata.Size))
			w.WriteHeader(http.StatusPartialContent)
		}
	}
	if r.Method == http.MethodHead {
		setHeaders()
		return
	}
	readStart, readLength := start, length
	if op == "preview" {
		readStart, readLength = 0, metadata.Size
	}
	stream, closeStream, err := app.openLiveAppRange(ctx, d, id, name, metadata, readStart, readLength)
	if app.liveAppsReplyError(w, r, d, err) {
		if closeStream != nil {
			closeStream()
		}
		return
	}
	defer closeStream() // Wait for exit/cancellation before releasing the lease.
	if op == "preview" {
		data, err := readLiveMediaExact(stream, readLength)
		if app.liveAppsReplyError(w, r, d, err) {
			return
		}
		if !liveAppsImage(data, name, 32_000_000) {
			liveAppsError(w, r, http.StatusUnsupportedMediaType, "live_unsupported")
			return
		}
		if app.liveAppsReplyError(w, r, d, ctx.Err()) {
			return
		}
		setHeaders()
		_, _ = w.Write(data[start : start+length])
		return
	}
	if length == 0 {
		if liveMediaEOF(stream) != nil || ctx.Err() != nil || !app.liveMediaCurrent(d) {
			panic(http.ErrAbortHandler)
		}
		setHeaders()
		return
	}
	// Hold the last byte until EOF means both exact length and helper exit 0.
	// Aborting on failure prevents a Content-Length-complete HTTP response.
	setHeaders()
	if _, err := io.CopyN(w, stream, length-1); err != nil {
		panic(http.ErrAbortHandler)
	}
	var last [1]byte
	if _, err := io.ReadFull(stream, last[:]); err != nil {
		panic(http.ErrAbortHandler)
	}
	if liveMediaEOF(stream) != nil || ctx.Err() != nil || !app.liveMediaCurrent(d) {
		panic(http.ErrAbortHandler)
	}
	if _, err := w.Write(last[:]); err != nil {
		panic(http.ErrAbortHandler)
	}
}
