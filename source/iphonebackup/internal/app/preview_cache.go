package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	previewCacheDirectory = ".preview-cache"
	previewCacheMaxJPEG   = 256 << 10
	previewCacheMaxSide   = 320
	previewCacheMaxBytes  = 512 << 20
	previewCacheMaxFiles  = 20000
	previewCacheRescan    = 64
)

var (
	errPreviewCacheFull    = errors.New("preview cache full")
	errPreviewCacheUnsafe  = errors.New("unsafe preview cache entry")
	errPreviewCacheInvalid = errors.New("invalid preview JPEG")
	errPreviewCacheExists  = errors.New("unusable preview cache entry already exists")
)

// No persistent handles, startup hooks, or changes to backup storage.
// The mutex covers the entire read/write, including quota accounting and Close.
// Usage is recounted after a restart, every previewCacheRescan writes and whenever
// the cache looks full; failed/foreign files always count and are never removed.
// At the limit the oldest entries written by this cache are evicted first.
// Scans are bounded by the quota and never follow links or descend directories.
type previewCache struct {
	mu     sync.Mutex
	root   string
	files  int
	bytes  int64
	writes int
}
type previewCacheKey [sha256.Size]byte

func makePreviewCacheKey(parts ...string) previewCacheKey {
	data, _ := json.Marshal(parts) // Length-delimited fields, never path interpolation.
	return sha256.Sum256(data)
}

func (key previewCacheKey) filename() string { return hex.EncodeToString(key[:]) + ".jpg" }

func backupPreviewCacheKey(src backupIndexSource, fileID string, info os.FileInfo) previewCacheKey {
	return makePreviewCacheKey("backup-preview-v1", src.UDID, src.Identity, src.Directory,
		src.Fingerprint, fileID, indexFileIdentity(info), strconv.FormatInt(info.Size(), 10),
		strconv.FormatInt(info.ModTime().UnixNano(), 10), info.Mode().String())
}

func livePreviewCacheKey(udid, name string, metadata liveMediaMetadata) previewCacheKey {
	// Generation/transport/revision are intentionally absent: identical originals
	// survive reconnects and restarts, but every request still validates its lease.
	return makePreviewCacheKey("live-preview-v1", udid, name,
		strconv.FormatInt(metadata.Size, 10), metadata.ModifiedNS)
}

func validatePreviewJPEG(data []byte) error {
	if len(data) == 0 || len(data) > previewCacheMaxJPEG {
		return errPreviewCacheInvalid
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > previewCacheMaxSide || cfg.Height > previewCacheMaxSide {
		return errPreviewCacheInvalid
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Dx() != cfg.Width || img.Bounds().Dy() != cfg.Height {
		return errPreviewCacheInvalid
	}
	return nil
}

// Anchor each component, reject even contained symlinks, and compare the opened
// directory to both Lstats. A renamed directory cannot redirect the held Root.
func openPreviewCacheChild(parent *os.Root, name string) (*os.Root, error) {
	before, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return nil, errPreviewCacheUnsafe
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	after, afterErr := parent.Lstat(name)
	if err != nil || afterErr != nil || !after.IsDir() || after.Mode()&os.ModeSymlink != 0 || !os.SameFile(before, opened) || !os.SameFile(after, opened) {
		root.Close()
		return nil, errors.Join(errPreviewCacheUnsafe, err, afterErr)
	}
	return root, nil
}

func openPreviewCacheRoot(configs string, create bool) (*os.Root, error) {
	if !filepath.IsAbs(configs) || filepath.Clean(configs) != configs {
		return nil, errPreviewCacheUnsafe
	}
	base := filepath.VolumeName(configs) + string(filepath.Separator)
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	for _, component := range strings.Split(strings.TrimPrefix(configs, base), string(filepath.Separator)) {
		if component == "" {
			continue
		}
		next, openErr := openPreviewCacheChild(root, component)
		root.Close()
		if openErr != nil {
			return nil, openErr
		}
		root = next
	}
	defer root.Close()
	created := false
	if create {
		err = root.Mkdir(previewCacheDirectory, 0755)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		created = err == nil
	}
	cache, err := openPreviewCacheChild(root, previewCacheDirectory)
	if err == nil && created {
		err = cache.Chmod(".", 0755)
		if err != nil {
			cache.Close()
			return nil, err
		}
	}
	return cache, err
}

// Missing, truncated, oversized, and undecodable files are misses. Unsafe nodes
// and real disk errors are failures, not silently converted into cache misses.
func readPreviewCacheFile(root *os.Root, key previewCacheKey) ([]byte, error) {
	f, info, err := openBackupIndexRegular(root, key.filename())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Nlink != 1 {
		return nil, errPreviewCacheUnsafe
	}
	if info.Size() <= 0 || info.Size() > previewCacheMaxJPEG {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, previewCacheMaxJPEG+1))
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) || validatePreviewJPEG(data) != nil {
		return nil, nil
	}
	return data, nil
}

func (cache *previewCache) get(configs string, key previewCacheKey) ([]byte, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	root, err := openPreviewCacheRoot(configs, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readPreviewCacheFile(root, key)
}

type previewCacheEntry struct {
	name     string
	size     int64
	modified time.Time
}

func previewCacheOwned(name string) bool {
	return len(name) == 2*sha256.Size+4 && strings.HasSuffix(name, ".jpg") && strings.Trim(name[:2*sha256.Size], "0123456789abcdef") == ""
}

func (cache *previewCache) reserve(root *os.Root, configs string, incoming int64) error {
	if cache.root == configs && cache.writes%previewCacheRescan != 0 && cache.files < previewCacheMaxFiles && incoming <= previewCacheMaxBytes-cache.bytes {
		return nil
	}
	cache.root = ""
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	var owned []previewCacheEntry
	var used int64
	files := 0
	for {
		entries, readErr := dir.ReadDir(128)
		for _, entry := range entries {
			info, err := entry.Info() // Lstat: do not follow links.
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return errPreviewCacheUnsafe
			}
			files++
			if files > 2*previewCacheMaxFiles || info.Size() < 0 || info.Size() > 1<<62-used {
				return errPreviewCacheFull
			}
			used += info.Size()
			if previewCacheOwned(entry.Name()) {
				owned = append(owned, previewCacheEntry{entry.Name(), info.Size(), info.ModTime()})
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if files >= previewCacheMaxFiles || incoming > previewCacheMaxBytes-used {
		sort.Slice(owned, func(i, j int) bool { return owned[i].modified.Before(owned[j].modified) })
		for _, entry := range owned {
			if files < previewCacheMaxFiles/10*9 && incoming <= previewCacheMaxBytes/10*9-used {
				break
			}
			if err := root.Remove(entry.name); err != nil {
				return err
			}
			files, used = files-1, used-entry.size
		}
	}
	if files >= previewCacheMaxFiles || incoming > previewCacheMaxBytes-used {
		return errPreviewCacheFull
	}
	cache.root, cache.files, cache.bytes = configs, files, used
	return nil
}

func (cache *previewCache) put(configs string, key previewCacheKey, data []byte) error {
	if err := validatePreviewJPEG(data); err != nil {
		return err
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	root, err := openPreviewCacheRoot(configs, true)
	if err != nil {
		return err
	}
	defer root.Close()
	existing, err := readPreviewCacheFile(root, key)
	if err != nil || existing != nil {
		return err // Never rewrite a good file, even when the quota is full.
	}
	if _, err := root.Lstat(key.filename()); err == nil {
		return errPreviewCacheExists // Failed files stay and consume capacity.
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := cache.reserve(root, configs, int64(len(data))); err != nil {
		return err
	}
	f, err := root.OpenFile(key.filename(), os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0755)
	if err != nil {
		cache.root = ""
		return err
	}
	cache.files, cache.bytes, cache.writes = cache.files+1, cache.bytes+int64(len(data)), cache.writes+1
	// Every failure intentionally leaves the file in place; the next quota scan
	// counts its actual size. The lock remains held until Close finishes.
	writeErr := f.Chmod(0755)
	if writeErr == nil {
		var n int
		n, writeErr = f.Write(data)
		if writeErr == nil && n != len(data) {
			writeErr = io.ErrShortWrite
		}
	}
	if writeErr == nil {
		writeErr = f.Sync()
	}
	if writeErr = errors.Join(writeErr, f.Close()); writeErr != nil {
		cache.root = ""
	}
	return writeErr
}

func previewCacheError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]any{"error": true, "code": code})
}

// Called only inside the original source lease, after its normal validation.
// POST callers additionally check the bounded source signature. GET must never
// read source media bytes, generate thumbnails, or extract video frames.
func (app *application) servePreviewCache(w http.ResponseWriter, r *http.Request, key previewCacheKey, current func() bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	var data []byte
	var err error
	if r.Method == http.MethodPost {
		contentType, _, parseErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if parseErr != nil || contentType != "image/jpeg" {
			previewCacheError(w, http.StatusUnsupportedMediaType, "preview_cache_invalid_jpeg")
			return
		}
		if r.ContentLength > previewCacheMaxJPEG {
			previewCacheError(w, http.StatusRequestEntityTooLarge, "preview_cache_too_large")
			return
		}
		data, err = io.ReadAll(io.LimitReader(r.Body, previewCacheMaxJPEG+1))
		if len(data) > previewCacheMaxJPEG {
			previewCacheError(w, http.StatusRequestEntityTooLarge, "preview_cache_too_large")
			return
		}
		if err != nil {
			previewCacheError(w, http.StatusBadRequest, "preview_cache_body_failed")
			return
		}
		if validatePreviewJPEG(data) != nil {
			previewCacheError(w, http.StatusUnsupportedMediaType, "preview_cache_invalid_jpeg")
			return
		}
	}
	if r.Context().Err() != nil || !current() {
		previewCacheError(w, http.StatusConflict, "preview_cache_source_changed")
		return
	}
	if r.Method == http.MethodPost {
		err = app.previewCache.put(app.paths.ConfigsRoot, key, data)
	} else {
		data, err = app.previewCache.get(app.paths.ConfigsRoot, key)
	}
	if err != nil {
		status, code := http.StatusInternalServerError, "preview_cache_unavailable"
		if errors.Is(err, errPreviewCacheFull) {
			status, code = http.StatusInsufficientStorage, "preview_cache_full"
		}
		previewCacheError(w, status, code)
		return
	}
	if r.Context().Err() != nil || !current() {
		previewCacheError(w, http.StatusConflict, "preview_cache_source_changed")
		return
	}
	if r.Method == http.MethodPost || data == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename=\"%s\"", key.filename()))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Write(data)
}
