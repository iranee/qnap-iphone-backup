package app

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	_ "image/gif"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"iphonebackup/internal/i18n"
)

const liveMediaPageSize = 90

var errLiveMediaChanged = errors.New("live media changed")

type liveMediaItem struct {
	Path     string `json:"path"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
	Media    string `json:"media"`
}

type liveMediaAlbum struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Count int    `json:"count"`
}

type liveMediaDirectory struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

type liveMediaSnapshot struct {
	Albums     []liveMediaAlbum
	Items      []liveMediaItem
	Revision   string
	Until      time.Time
	Generation uint64
	Transport  string
}

type liveMediaMetadata struct {
	Size       int64  `json:"size"`
	ModifiedNS string `json:"modified_ns"`
	Length     int64  `json:"length"`
}

func (app *application) liveMediaTool() string {
	if app.runtimeConfig.LiveMediaTool != "" {
		return app.runtimeConfig.LiveMediaTool
	}
	return filepath.Join(filepath.Dir(app.wifiSetupTool()), "idevicemedia")
}

func (app *application) liveMediaAvailable() bool {
	st, err := os.Stat(app.liveMediaTool())
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	_, err = exec.LookPath(app.liveMediaTool())
	return err == nil
}

func liveMediaMIME(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".heic", ".heif":
		return "image/heic"
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	}
	return ""
}

func validLiveMediaPath(value string) bool {
	return liveMediaMIME(value) != "" && validLiveDCIMPath(value, 4)
}

func validLiveDCIMPath(value string, depth int) bool {
	if !utf8.ValidString(value) || len(value) > 1024 || !strings.HasPrefix(value, "DCIM/") || strings.Contains(value, "\\") || path.Clean(value) != value {
		return false
	}
	parts := strings.Split(value, "/")
	if len(parts) < 2 || len(parts) > depth {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
		for _, r := range part {
			if r < 32 || r >= 127 && r <= 159 {
				return false
			}
		}
	}
	return true
}

func (app *application) acquireLiveMedia(udid string) (*device, func(), error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.acquireLiveMediaUnsafe(udid)
}

// Caller holds app.mu. Polling uses liveListDeviceUnsafe instead of taking a lease.
func (app *application) acquireLiveMediaUnsafe(udid string) (*device, func(), error) {
	if app.deviceRemovalPending[udid] || app.isDeviceRemovedUnsafe(udid) {
		return nil, nil, errDeviceRemoved
	}
	d := app.devices[udid]
	if d == nil {
		return nil, nil, i18n.NewError(i18n.DeviceNotFound, nil)
	}
	if !d.IsOnline {
		return nil, nil, i18n.NewError(i18n.DeviceOffline, nil)
	}
	if app.backupInProgress[udid] || app.sealingInProgress[udid] || app.pairingInProgress[udid] || app.checkInProgress[udid] || app.networkRegistrations[udid] || app.activeDeviceCommands[udid] != nil || app.liveMediaReaders[udid] >= 3 {
		return nil, nil, i18n.NewError(i18n.Busy, nil)
	}
	if err := app.connectionAdmissionUnsafe(d); err != nil {
		return nil, nil, err
	}
	if app.liveMediaReaders == nil {
		app.liveMediaReaders = make(map[string]int)
	}
	app.liveMediaReaders[udid]++
	end := app.retainConnectionTaskUnsafe()
	var once sync.Once
	release := func() {
		once.Do(func() {
			app.mu.Lock()
			app.liveMediaReaders[udid]--
			if app.liveMediaReaders[udid] == 0 {
				delete(app.liveMediaReaders, udid)
			}
			app.mu.Unlock()
			end()
		})
	}
	copy := cloneDevice(d)
	copy.liveMediaGeneration = app.liveMediaGenerations[udid]
	return copy, release, nil
}

// Caller holds app.mu. This generation belongs to one device, not a mux service.
func (app *application) invalidateLiveMediaUnsafe(udid string) {
	if app.liveMediaGenerations == nil {
		app.liveMediaGenerations = make(map[string]uint64)
	}
	app.liveMediaGenerations[udid]++
	delete(app.liveMediaSnapshots, udid)
	if app.liveLists != nil {
		for _, task := range app.liveLists.entries {
			if task.key.udid == udid {
				task.cancel()
			}
		}
		app.liveLists.signal()
	}
}

func (app *application) liveMediaCurrentUnsafe(d *device) bool {
	current := app.devices[d.UDID]
	return current != nil && current.IsOnline && !current.PresenceUnknown &&
		current.Connection == d.Connection && app.liveMediaGenerations[d.UDID] == d.liveMediaGeneration &&
		app.devicePresenceMissingSince[d.UDID].IsZero() && app.deviceRemovalBlockedUnsafe(d.UDID) == nil
}

func (app *application) liveMediaCurrent(d *device) bool {
	app.mu.RLock()
	defer app.mu.RUnlock()
	return app.liveMediaCurrentUnsafe(d)
}

func (app *application) readLiveMediaOutput(ctx context.Context, d *device, limit int64, args ...string) ([]byte, error) {
	reader, closeRead := app.openLiveMediaOutput(ctx, d, args...)
	defer closeRead()
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("media output limit exceeded")
	}
	return data, nil
}

func (app *application) openLiveMediaOutput(ctx context.Context, d *device, args ...string) (io.Reader, func()) {
	ctx, cancel := context.WithCancel(ctx)
	r, w := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := app.runIdeviceCmdStreamEnv(ctx, cmdKindLong, d, nil, app.liveMediaTool(), w, io.Discard, args...)
		if err == nil {
			err = ctx.Err()
		}
		w.CloseWithError(err)
	}()
	return r, func() { cancel(); r.Close(); <-done }
}

func (app *application) liveMediaList(ctx context.Context, d *device, refresh bool) (liveMediaSnapshot, error) {
	app.mu.RLock()
	snapshot := app.liveMediaSnapshots[d.UDID]
	current := app.liveMediaCurrentUnsafe(d)
	app.mu.RUnlock()
	if !current {
		return liveMediaSnapshot{}, errLiveMediaChanged
	}
	if !refresh && snapshot.Generation == d.liveMediaGeneration && snapshot.Transport == d.Connection && time.Now().Before(snapshot.Until) {
		return snapshot, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	data, err := app.readLiveMediaOutput(ctx, d, 32<<20, "list")
	if err != nil {
		return liveMediaSnapshot{}, err
	}
	var reply struct {
		Items       []liveMediaItem      `json:"items"`
		Directories []liveMediaDirectory `json:"directories"`
	}
	if err = json.Unmarshal(data, &reply); err != nil || reply.Items == nil || len(reply.Items) > 50000 || reply.Directories == nil || len(reply.Directories) > 1023 {
		return liveMediaSnapshot{}, errors.New("invalid media list")
	}
	sort.Slice(reply.Directories, func(i, j int) bool { return reply.Directories[i].Path < reply.Directories[j].Path })
	directories := make(map[string]bool, len(reply.Directories))
	albums := make([]liveMediaAlbum, 0, len(reply.Directories))
	for _, directory := range reply.Directories {
		if !validLiveDCIMPath(directory.Path, 3) || directory.Name != path.Base(directory.Path) || directories[directory.Path] {
			return liveMediaSnapshot{}, errors.New("invalid media directory")
		}
		parent := path.Dir(directory.Path)
		if parent != "DCIM" && !directories[parent] {
			return liveMediaSnapshot{}, errors.New("missing media directory parent")
		}
		directories[directory.Path] = true
		if parent == "DCIM" {
			albums = append(albums, liveMediaAlbum{ID: directory.Path, Title: directory.Name})
		}
	}
	sort.Slice(reply.Items, func(i, j int) bool { return reply.Items[i].Path < reply.Items[j].Path })
	for i, item := range reply.Items {
		if !validLiveMediaPath(item.Path) || item.Name != path.Base(item.Path) || item.Kind != "file" || item.Size < 0 || i > 0 && reply.Items[i-1].Path == item.Path {
			return liveMediaSnapshot{}, errors.New("invalid media entry")
		}
		parent := path.Dir(item.Path)
		if directories[item.Path] || parent != "DCIM" && !directories[parent] {
			return liveMediaSnapshot{}, errors.New("invalid media parent")
		}
		if _, err = time.Parse(time.RFC3339Nano, item.Modified); err != nil {
			return liveMediaSnapshot{}, errors.New("invalid media date")
		}
		if strings.HasPrefix(liveMediaMIME(item.Path), "video/") {
			reply.Items[i].Kind, reply.Items[i].Media = "video", "videos"
		} else {
			reply.Items[i].Kind, reply.Items[i].Media = "image", "photos"
		}
	}
	counts := make(map[string]int, len(albums))
	for _, item := range reply.Items {
		parts := strings.Split(item.Path, "/")
		if len(parts) > 2 {
			counts[strings.Join(parts[:2], "/")]++
		}
	}
	for i := range albums {
		albums[i].Count = counts[albums[i].ID]
	}
	canonical, _ := json.Marshal(reply)
	sum := sha256.Sum256(append([]byte(fmt.Sprintf("%s\x00%s\x00%d\x00", d.UDID, d.Connection, d.liveMediaGeneration)), canonical...))
	snapshot = liveMediaSnapshot{Items: reply.Items, Albums: albums, Revision: hex.EncodeToString(sum[:]), Until: time.Now().Add(2 * time.Minute), Generation: d.liveMediaGeneration, Transport: d.Connection}
	app.mu.Lock()
	defer app.mu.Unlock()
	if !app.liveMediaCurrentUnsafe(d) {
		return liveMediaSnapshot{}, errLiveMediaChanged
	}
	if err := ctx.Err(); err != nil {
		return liveMediaSnapshot{}, err
	}
	if app.liveMediaSnapshots == nil {
		app.liveMediaSnapshots = make(map[string]liveMediaSnapshot)
	}
	for id, saved := range app.liveMediaSnapshots {
		if time.Now().After(saved.Until) {
			delete(app.liveMediaSnapshots, id)
		}
	}
	if len(app.liveMediaSnapshots) >= 8 {
		for id := range app.liveMediaSnapshots {
			delete(app.liveMediaSnapshots, id)
			break
		}
	}
	app.liveMediaSnapshots[d.UDID] = snapshot
	return snapshot, nil
}

func liveMediaError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]any{"error": true, "code": code, "message": "手机媒体读取未完成，请检查连接后重试。"})
}

func liveMediaQuery(r *http.Request) (url.Values, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, err
	}
	for key, entries := range values {
		switch key {
		case "category", "app", "path", "q", "photo", "album", "after", "revision", "refresh", "cache", "prepare":
		default:
			return nil, errors.New("invalid media query")
		}
		if len(entries) != 1 {
			return nil, errors.New("duplicate media query")
		}
	}
	return values, nil
}

func (app *application) handleLiveMedia(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodGet && r.Method != http.MethodHead && (r.Method != http.MethodPost || !r.URL.Query().Has("cache")) {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/devices/"), "/")
	if len(parts) != 3 || !udidPattern.MatchString(parts[0]) || parts[1] != "live-files" {
		writeError(w, http.StatusNotFound, i18n.NotFound)
		return
	}
	op := parts[2]
	if op != "photo-library" && op != "list" && op != "preview" && op != "thumbnail" && op != "download" && op != "apps" && op != "app-icon" && op != "home-preview" && op != "folder-download" {
		writeError(w, http.StatusNotFound, i18n.NotFound)
		return
	}
	q, err := liveMediaQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, i18n.InvalidForm)
		return
	}
	if op == "home-preview" {
		app.handleLiveHome(w, r, parts[0], q)
		return
	}
	if q.Get("category") == "apps" || op == "apps" || op == "app-icon" || op == "folder-download" {
		app.handleLiveApps(w, r, parts[0], op, q)
		return
	}
	if q.Get("category") != "photos" || q.Get("app") != "" || len(q.Get("q")) > 256 || q.Get("photo") != "" && q.Get("photo") != "1" {
		writeError(w, http.StatusBadRequest, i18n.InvalidForm)
		return
	}
	_, cache := q["cache"]
	if cache && (q.Get("cache") != "1" || op != "preview" && op != "thumbnail") {
		writeError(w, http.StatusBadRequest, i18n.InvalidForm)
		return
	}
	if r.Method == http.MethodPost && !cache || r.Method == http.MethodHead && cache {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	if !app.liveMediaAvailable() {
		liveMediaError(w, http.StatusServiceUnavailable, "live_media_unavailable")
		return
	}
	if !liveListTokenValid(q) || q.Has("prepare") && op != "photo-library" && op != "list" {
		writeError(w, http.StatusBadRequest, i18n.InvalidForm)
		return
	}
	if op == "photo-library" || op == "list" {
		album := q.Get("album")
		if q.Get("path") != "" || album != "" && album != "all" && album != "videos" && album != "folders" && (!validLiveDCIMPath(album, 2)) || q.Get("refresh") != "" && q.Get("refresh") != "1" || q.Get("refresh") == "1" && (q.Get("after") != "" || q.Get("revision") != "") {
			writeError(w, http.StatusBadRequest, i18n.InvalidForm)
			return
		}
		if r.Method == http.MethodHead {
			// HEAD validates availability but never starts an enumeration.
			app.mu.RLock()
			_, err := app.liveListDeviceUnsafe(parts[0])
			app.mu.RUnlock()
			if err != nil {
				writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			return
		}
		result, err := app.liveListPoll(parts[0], "media", "", "", q.Get("prepare"), q.Get("refresh") == "1")
		if err != nil {
			switch {
			case errors.Is(err, errLiveListFull):
				liveMediaError(w, http.StatusServiceUnavailable, "live_queue_full")
			case errors.Is(err, errLiveMediaChanged):
				liveMediaError(w, http.StatusConflict, "live_media_changed")
			default:
				writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
			}
			return
		}
		if result.loading {
			liveListLoading(w, r, result, "photos", "", "")
			return
		}
		if errors.Is(result.err, errLiveMediaChanged) || !app.liveMediaCurrent(result.device) {
			liveMediaError(w, http.StatusConflict, "live_media_changed")
			return
		}
		if result.err != nil {
			liveMediaError(w, http.StatusBadGateway, "live_media_read_failed")
			return
		}
		snapshot := result.media
		after := 0
		if cursor := q.Get("after"); cursor != "" {
			after, err = strconv.Atoi(cursor)
			if err != nil || after < 0 || after > 50000 || q.Get("revision") != snapshot.Revision {
				liveMediaError(w, http.StatusConflict, "live_media_changed")
				return
			}
		}
		if revision := q.Get("revision"); revision != "" && revision != snapshot.Revision {
			liveMediaError(w, http.StatusConflict, "live_media_changed")
			return
		}
		if strings.HasPrefix(album, "DCIM/") && !directoriesContainAlbum(snapshot.Albums, album) {
			liveMediaError(w, http.StatusNotFound, "live_album_missing")
			return
		}
		items := make([]liveMediaItem, 0)
		for _, item := range snapshot.Items {
			if album == "folders" || album == "videos" && item.Media != "videos" || strings.HasPrefix(album, "DCIM/") && !strings.HasPrefix(item.Path, album+"/") || !strings.Contains(strings.ToLower(item.Name), strings.ToLower(q.Get("q"))) {
				continue
			}
			items = append(items, item)
		}
		if after > len(items) {
			writeError(w, http.StatusBadRequest, i18n.InvalidForm)
			return
		}
		end := min(after+liveMediaPageSize, len(items))
		next := ""
		if end < len(items) {
			next = strconv.Itoa(end)
		}
		if !app.liveMediaCurrent(result.device) {
			liveMediaError(w, http.StatusConflict, "live_media_changed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"state": "ready", "items": items[after:end], "total": len(items), "next": next, "revision": snapshot.Revision, "albums": snapshot.Albums, "upload": false, "delete": false, "directories": false})
		return
	}
	if !validLiveMediaPath(q.Get("path")) {
		writeError(w, http.StatusBadRequest, i18n.InvalidForm)
		return
	}
	d, release, err := app.acquireLiveMedia(parts[0])
	if err != nil {
		writeOperationError(w, http.StatusConflict, err, i18n.OperationFailed)
		return
	}
	defer release()
	app.serveLiveMedia(w, r, d, q.Get("path"), op)
}

func directoriesContainAlbum(albums []liveMediaAlbum, id string) bool {
	for _, album := range albums {
		if album.ID == id {
			return true
		}
	}
	return false
}

func (app *application) liveMediaStat(ctx context.Context, d *device, name string) (liveMediaMetadata, error) {
	data, err := app.readLiveMediaOutput(ctx, d, 4096, "stat", name)
	var metadata liveMediaMetadata
	if err == nil {
		err = json.Unmarshal(data, &metadata)
	}
	if err == nil && (metadata.Size < 0 || metadata.ModifiedNS == "") {
		err = errors.New("invalid media metadata")
	}
	return metadata, err
}

func (app *application) openLiveMediaRange(ctx context.Context, d *device, name string, metadata liveMediaMetadata, offset, length int64) (io.Reader, func(), error) {
	stream, closeStream := app.openLiveMediaOutput(ctx, d, "read", name, strconv.FormatInt(offset, 10), strconv.FormatInt(length, 10))
	reader := bufio.NewReaderSize(stream, 4096)
	line, err := reader.ReadSlice('\n')
	var actual liveMediaMetadata
	if err == nil {
		err = json.Unmarshal(line, &actual)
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

func liveMediaRange(value string, size int64) (start, length int64, partial bool, err error) {
	if value == "" {
		return 0, size, false, nil
	}
	if !strings.HasPrefix(value, "bytes=") || strings.Contains(value, ",") || size == 0 {
		return 0, 0, false, errors.New("invalid range")
	}
	pieces := strings.Split(strings.TrimPrefix(value, "bytes="), "-")
	if len(pieces) != 2 {
		return 0, 0, false, errors.New("invalid range")
	}
	parse := func(s string) (int64, error) {
		if s == "" || strings.Trim(s, "0123456789") != "" {
			return 0, errors.New("invalid range")
		}
		return strconv.ParseInt(s, 10, 64)
	}
	if pieces[0] == "" {
		n, e := parse(pieces[1])
		if e != nil || n == 0 {
			return 0, 0, false, errors.New("invalid range")
		}
		n = min(n, size)
		return size - n, n, true, nil
	}
	start, err = parse(pieces[0])
	if err != nil || start >= size {
		return 0, 0, false, errors.New("invalid range")
	}
	end := size - 1
	if pieces[1] != "" {
		end, err = parse(pieces[1])
	}
	if err != nil || end < start {
		return 0, 0, false, errors.New("invalid range")
	}
	return start, min(end, size-1) - start + 1, true, nil
}

func liveMediaSignature(name string, data []byte) bool {
	expected := liveMediaMIME(name)
	if expected == "image/heic" {
		// A complete, bounded ftyp box is required. Generic HEIF alone does not
		// identify HEVC images (it can also contain AV1 or other codecs).
		if len(data) < 16 || string(data[4:8]) != "ftyp" {
			return false
		}
		size := binary.BigEndian.Uint32(data[:4])
		if size < 16 || size%4 != 0 || uint64(size) > uint64(len(data)) {
			return false
		}
		hevc := func(brand string) bool {
			return brand == "heic" || brand == "heix" || brand == "hevc" || brand == "hevx"
		}
		major := string(data[8:12])
		if hevc(major) {
			return true
		}
		if major != "mif1" && major != "msf1" {
			return false
		}
		for at := 16; at < int(size); at += 4 {
			if hevc(string(data[at : at+4])) {
				return true
			}
		}
		return false
	}
	// Share the backup browser's strict signatures without changing its policy.
	if strings.EqualFold(path.Ext(name), ".m4v") {
		name = strings.TrimSuffix(name, path.Ext(name)) + ".mp4"
	}
	return expected != "" && historyMediaType(name, data) == expected
}

// The pipe reaches EOF only after runIdeviceCmdStreamEnv has waited for the
// process. Read at most one extra byte: never drain an unbounded bad helper.
func liveMediaEOF(reader io.Reader) error {
	var extra [1]byte
	n, err := io.ReadFull(reader, extra[:])
	if n == 0 && err == io.EOF {
		return nil
	}
	if err != nil && err != io.EOF {
		return err
	}
	return errors.New("extra media bytes")
}

func readLiveMediaExact(reader io.Reader, length int64) ([]byte, error) {
	if length < 0 || length > 32<<20 {
		return nil, errors.New("media buffer limit exceeded")
	}
	data := make([]byte, int(length))
	if _, err := io.ReadFull(reader, data); err != nil {
		return nil, err
	}
	if err := liveMediaEOF(reader); err != nil {
		return nil, err
	}
	return data, nil
}

func validateLivePreviewSource(r *http.Request, metadata liveMediaMetadata) error {
	values := r.Header.Values("X-IPhoneBackup-Preview-Source")
	if len(values) != 1 || len(values[0]) == 0 || len(values[0]) > 512 {
		return errors.New("invalid preview source")
	}
	var source struct {
		Revision string `json:"revision"`
		Size     *int64 `json:"size"`
		Modified string `json:"modified"`
	}
	decoder := json.NewDecoder(strings.NewReader(values[0]))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&source); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) || source.Size == nil || *source.Size < 0 || len(source.Revision) != 64 || strings.Trim(source.Revision, "0123456789abcdef") != "" {
		return errors.New("invalid preview source")
	}
	modified, err := time.Parse(time.RFC3339Nano, source.Modified)
	if err != nil || modified.Year() < 1970 || modified.Year() > 2261 {
		return errors.New("invalid preview source time")
	}
	if *source.Size != metadata.Size || strconv.FormatInt(modified.UnixNano(), 10) != metadata.ModifiedNS {
		return errLiveMediaChanged
	}
	return nil
}

func (app *application) serveLiveMedia(w http.ResponseWriter, r *http.Request, d *device, name, op string) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	metadata, err := app.liveMediaStat(ctx, d, name)
	if err != nil {
		liveMediaError(w, http.StatusBadGateway, "live_media_read_failed")
		return
	}
	mimeType := liveMediaMIME(name)
	if r.URL.Query().Get("cache") == "1" {
		if err := validateLivePreviewSource(r, metadata); err != nil {
			if errors.Is(err, errLiveMediaChanged) {
				liveMediaError(w, http.StatusConflict, "live_media_changed")
			} else {
				writeError(w, http.StatusBadRequest, i18n.InvalidForm)
			}
			return
		}
		if !app.liveMediaCurrent(d) {
			liveMediaError(w, http.StatusConflict, "live_media_changed")
			return
		}
		if r.Method == http.MethodPost {
			// Validate the same bounded signature as a normal preview. Never read
			// the original on a cache GET, and never generate a video frame here.
			probeLength := min(metadata.Size, 512)
			probe, closeProbe, err := app.openLiveMediaRange(ctx, d, name, metadata, 0, probeLength)
			if err != nil {
				liveMediaError(w, http.StatusConflict, "live_media_changed")
				return
			}
			data, readErr := readLiveMediaExact(probe, probeLength)
			closeProbe()
			if readErr != nil || !app.liveMediaCurrent(d) {
				liveMediaError(w, http.StatusConflict, "live_media_changed")
				return
			}
			if !liveMediaSignature(name, data) {
				liveMediaError(w, http.StatusUnsupportedMediaType, "live_media_unsupported")
				return
			}
		}
		app.servePreviewCache(w, r, livePreviewCacheKey(d.UDID, name, metadata), func() bool {
			if ctx.Err() != nil || !app.liveMediaCurrent(d) {
				return false
			}
			if r.Method == http.MethodPost {
				latest, err := app.liveMediaStat(ctx, d, name)
				return err == nil && latest.Size == metadata.Size && latest.ModifiedNS == metadata.ModifiedNS && app.liveMediaCurrent(d)
			}
			return true
		})
		return
	}
	start, length, partial, err := liveMediaRange(r.Header.Get("Range"), metadata.Size)
	if err != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", metadata.Size))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if !app.liveMediaCurrent(d) {
		liveMediaError(w, http.StatusConflict, "live_media_changed")
		return
	}
	if op == "thumbnail" && mimeType != "image/heic" {
		app.serveLiveMediaThumbnail(w, r, ctx, d, name, metadata)
		return
	}
	// HEVC cannot be decoded here: send the embedded thumbnail item when the file
	// has one, otherwise the original, and let the browser decode either.
	if op == "thumbnail" && r.Method == http.MethodGet && !partial && app.serveLiveHEICThumbnail(w, r, ctx, d, name, metadata) {
		return
	}
	setHeaders := func() {
		w.Header().Set("Content-Type", mimeType)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
		disposition := "inline"
		if op == "download" {
			disposition = "attachment"
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": path.Base(name)}))
		if partial {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, metadata.Size))
			w.WriteHeader(http.StatusPartialContent)
		}
	}
	// HEAD never opens a read/probe, even for previews and ranges.
	if r.Method == http.MethodHead {
		setHeaders()
		return
	}
	if op != "download" {
		probeLength := min(metadata.Size, 512)
		probe, closeProbe, err := app.openLiveMediaRange(ctx, d, name, metadata, 0, probeLength)
		if err != nil {
			liveMediaError(w, http.StatusConflict, "live_media_changed")
			return
		}
		data, readErr := readLiveMediaExact(probe, probeLength)
		closeProbe()
		if readErr != nil || !app.liveMediaCurrent(d) {
			panic(http.ErrAbortHandler)
		}
		if !liveMediaSignature(name, data) {
			liveMediaError(w, http.StatusUnsupportedMediaType, "live_media_unsupported")
			return
		}
	}
	stream, closeStream, err := app.openLiveMediaRange(ctx, d, name, metadata, start, length)
	if err != nil {
		liveMediaError(w, http.StatusConflict, "live_media_changed")
		return
	}
	defer closeStream() // waits for command exit before the handler releases its lease
	if length == 0 {
		// Do not commit Content-Length: 0 until EOF and exit status are known.
		if liveMediaEOF(stream) != nil || !app.liveMediaCurrent(d) {
			panic(http.ErrAbortHandler)
		}
		setHeaders()
		return
	}
	setHeaders()
	if _, err := io.CopyN(w, stream, length-1); err != nil {
		panic(http.ErrAbortHandler)
	}
	var last [1]byte
	if _, err := io.ReadFull(stream, last[:]); err != nil {
		panic(http.ErrAbortHandler)
	}
	if liveMediaEOF(stream) != nil || !app.liveMediaCurrent(d) {
		panic(http.ErrAbortHandler)
	}
	if _, err := w.Write(last[:]); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func (app *application) serveLiveMediaThumbnail(w http.ResponseWriter, r *http.Request, ctx context.Context, d *device, name string, metadata liveMediaMetadata) {
	if metadata.Size > 32<<20 || metadata.Size == 0 || strings.HasPrefix(liveMediaMIME(name), "video/") {
		liveMediaError(w, http.StatusUnsupportedMediaType, "live_media_unsupported")
		return
	}
	if r.Method == http.MethodHead {
		// The transformed size cannot be inferred from stat; omit it rather than
		// starting a read just to calculate a thumbnail's Content-Length.
		w.Header().Set("Content-Type", "image/jpeg")
		w.WriteHeader(http.StatusOK)
		return
	}
	key := livePreviewCacheKey(d.UDID, name, metadata)
	if cached, err := app.previewCache.get(app.paths.ConfigsRoot, key); err == nil && cached != nil && app.liveMediaCurrent(d) {
		writeMediaThumbnail(w, r, &mediaThumbnail{data: cached, contentType: "image/jpeg"}, false)
		return
	}
	reader, closeRead, err := app.openLiveMediaRange(ctx, d, name, metadata, 0, metadata.Size)
	if err != nil {
		liveMediaError(w, http.StatusConflict, "live_media_changed")
		return
	}
	defer closeRead()
	data, err := readLiveMediaExact(reader, metadata.Size)
	if err != nil || !app.liveMediaCurrent(d) {
		panic(http.ErrAbortHandler)
	}
	if !liveMediaSignature(name, data[:min(len(data), 512)]) {
		liveMediaError(w, http.StatusUnsupportedMediaType, "live_media_unsupported")
		return
	}
	thumb, err := scaleMediaThumbnail(data)
	if err != nil {
		liveMediaError(w, http.StatusUnsupportedMediaType, "live_media_unsupported")
		return
	}
	_ = app.previewCache.put(app.paths.ConfigsRoot, key, thumb)
	writeMediaThumbnail(w, r, &mediaThumbnail{data: thumb, contentType: "image/jpeg"}, false)
}

type liveMediaRanges struct {
	read   func(offset, length int64) ([]byte, error)
	size   int64
	prefix []byte
	loaded bool
	reads  int
}

func (ranges *liveMediaRanges) ReadAt(p []byte, offset int64) (int, error) {
	if !ranges.loaded {
		ranges.loaded = true
		prefix, err := ranges.read(0, min(ranges.size, 256<<10))
		if err != nil {
			return 0, err
		}
		ranges.prefix = prefix
	}
	if offset < 0 || offset >= ranges.size {
		return 0, io.EOF
	}
	length := min(int64(len(p)), ranges.size-offset)
	var data []byte
	if offset+length <= int64(len(ranges.prefix)) {
		data = ranges.prefix[offset : offset+length]
	} else {
		// Every extra range is another device round trip; a well-formed photo needs at most one.
		if ranges.reads++; ranges.reads > 4 {
			return 0, errMediaThumbnail
		}
		var err error
		if data, err = ranges.read(offset, length); err != nil {
			return 0, err
		}
	}
	if n := copy(p, data); n < len(p) {
		return n, io.EOF
	}
	return len(p), nil
}

func (app *application) serveLiveHEICThumbnail(w http.ResponseWriter, r *http.Request, ctx context.Context, d *device, name string, metadata liveMediaMetadata) bool {
	if metadata.Size <= 0 || metadata.Size > mediaThumbnailSource {
		return false
	}
	ranges := &liveMediaRanges{size: metadata.Size, read: func(offset, length int64) ([]byte, error) {
		reader, closeRead, err := app.openLiveMediaRange(ctx, d, name, metadata, offset, length)
		if err != nil {
			return nil, err
		}
		defer closeRead()
		return readLiveMediaExact(reader, length)
	}}
	thumb, err := heicEmbeddedThumbnail(ranges, metadata.Size)
	if err != nil || !liveMediaSignature(name, ranges.prefix[:min(len(ranges.prefix), 512)]) || !app.liveMediaCurrent(d) {
		return false
	}
	writeMediaThumbnail(w, r, &mediaThumbnail{data: thumb, contentType: "image/heic"}, false)
	return true
}
