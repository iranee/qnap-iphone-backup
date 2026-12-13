package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
)

const (
	historyAlbumRunning = 2
	historyAlbumPending = 8
	historyAlbumCached  = 32
	historyAlbumTTL     = 5 * time.Minute
	historyAlbumTimeout = 10 * time.Minute
	historyAlbumChunk   = 512
	// Bound work even when the category/search has no matches in a large manifest.
	historyAlbumScanLimit = 8192
	// Leave space for JSON separators, identity and the (escaped) search string.
	historyAlbumPageBytes = (1 << 20) - (16 << 10)
)

var errHistoryPageComplete = errors.New("history page complete")

func validHistoryFileID(id string) bool {
	return len(id) == 40 && strings.Trim(id, "0123456789abcdef") == ""
}

// Only these internal builders can interpolate values, after strict hex validation.
func historyManifestSQL(cursor string) (string, error) {
	if cursor != "" && !validHistoryFileID(cursor) {
		return "", backupstore.ErrInvalid
	}
	// Re-read one boundary row to detect duplicates across chunks/pages. This is
	// still an indexed seek, not OFFSET or a sort of the whole manifest.
	return "SELECT fileID, domain, relativePath, flags FROM Files WHERE fileID >= '" + cursor + "' ORDER BY fileID LIMIT 512;", nil
}

func historyAlbumSQL(cursor string) (string, error) {
	if cursor != "" && !validHistoryFileID(cursor) {
		return "", backupstore.ErrInvalid
	}
	// Camera-roll rows are sparse in a large manifest; walking fileID order reads
	// one random table page per row. Seek the domain index instead (rowid order,
	// sequential pages) and sort only that domain. Unary plus keeps the planner
	// off the near-universal flags index and the whole-table fileID order.
	// Re-read one boundary row to detect duplicates across chunks/pages.
	return "SELECT fileID, domain, relativePath, flags FROM Files WHERE domain = '" + historyAlbumDomain + "' AND +flags = 1 AND +relativePath >= '" + historyAlbumPrefix + "' AND +relativePath < '" + historyAlbumPrefixEnd + "' AND +fileID >= '" + cursor + "' ORDER BY +fileID LIMIT 512;", nil
}

// historyAlbumPrefixEnd is the first string after every "Media/DCIM/..." path in binary collation.
const historyAlbumPrefixEnd = "Media/DCIM0"

func historyAlbumCandidate(row backupManifestRow) bool {
	return row.Domain == historyAlbumDomain && row.Flags == 1 && strings.HasPrefix(row.RelativePath, historyAlbumPrefix)
}

func historyFileSQL(id string) (string, error) {
	if !validHistoryFileID(id) {
		return "", backupstore.ErrInvalid
	}
	return "SELECT fileID, domain, relativePath, flags FROM Files WHERE fileID = '" + id + "' LIMIT 2;", nil
}

// The existing injection seam represents an unsliced manifest. Adapt it for
// synthetic tests only; production always executes the bounded indexed SQL.
func historyFilteredRows(streamer backupManifestRowStreamer, accept func(backupManifestRow) bool, limit int) backupManifestRowStreamer {
	if streamer == nil {
		return nil
	}
	return func(ctx context.Context, source string, emit func(backupManifestRow) error) error {
		n := 0
		err := streamer(ctx, source, func(row backupManifestRow) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !accept(row) {
				return nil
			}
			n++
			if err := emit(row); err != nil {
				return err
			}
			if n == limit {
				return errHistoryPageComplete
			}
			return nil
		})
		if errors.Is(err, errHistoryPageComplete) {
			return nil
		}
		return err
	}
}

func (app *application) historyFileByID(ctx context.Context, src backupIndexSource, id string) (*historyFileEntry, error) {
	query, err := historyFileSQL(id)
	if err != nil {
		return nil, err
	}
	streamer := historyFilteredRows(app.manifestRows, func(row backupManifestRow) bool { return strings.ToLower(row.FileID) == id }, 2)
	var selected *historyFileEntry
	count := 0
	_, err = streamLocalBackupIndexQuery(ctx, src, nil, streamer, query, func(row backupIndexRecord) error {
		count++
		if count > 1 || row.FileID != id || !validHistoryFileID(row.FileID) || !utf8.ValidString(row.Domain) || !utf8.ValidString(row.RelativePath) {
			return errBackupIndexCorrupt
		}
		if row.Flags == 1 {
			selected = &historyFileEntry{FileID: row.FileID, Domain: row.Domain, RelativePath: row.RelativePath, Flags: row.Flags, Category: historyFileCategory(row.Domain, row.RelativePath)}
		}
		return nil
	})
	return selected, err
}

type historyAlbumKey struct {
	PointID, UDID, Category, Search, Cursor, Revision string
}

type historyAlbumPage struct {
	entries    []historyFileEntry
	hasMore    bool
	nextCursor string // Last consumed raw row, which need not match the album filter.
}

type historyAlbumJob struct {
	cancel  context.CancelFunc
	done    chan struct{}
	scanned atomic.Int64
	// Everything below is published under historyService.mu, after releasing leases.
	finished      bool
	used, expires time.Time
	source        backupIndexSource
	page          historyAlbumPage
	err           error
}

// Only bounded pages, never manifests, live in this LRU. Running work cannot be
// evicted; its timeout and closeHistoryHTTP both cancel and join it.
func (service *historyService) trimAlbumJobs(now time.Time) {
	for key, job := range service.albumJobs {
		if job.finished && !job.expires.After(now) {
			delete(service.albumJobs, key)
		}
	}
	if len(service.albumJobs) < historyAlbumCached {
		return
	}
	var oldest historyAlbumKey
	var when time.Time
	for key, job := range service.albumJobs {
		if job.finished && (when.IsZero() || job.used.Before(when)) {
			oldest, when = key, job.used
		}
	}
	if !when.IsZero() {
		delete(service.albumJobs, oldest)
	}
}

func (app *application) handleHistoryAlbum(w http.ResponseWriter, r *http.Request, point backupstore.Point, udid, category, search, cursor, revision string, offset int) {
	service := app.historyService()
	key := historyAlbumKey{point.ID, udid, category, strings.ToLower(search), cursor, revision}
	service.mu.Lock()
	if service.closed || app.rootCtx.Err() != nil {
		service.mu.Unlock()
		historyError(w, context.Canceled)
		return
	}
	now := time.Now()
	// Do not expire other live readers' page objects: deletion only removes map ownership.
	for k, job := range service.albumJobs {
		if job.finished && !job.expires.After(now) {
			delete(service.albumJobs, k)
		}
	}
	job := service.albumJobs[key]
	if job == nil {
		active := 0
		for _, existing := range service.albumJobs {
			if !existing.finished {
				active++
			}
		}
		if active >= historyAlbumPending {
			service.mu.Unlock()
			historyError(w, backupstore.ErrBusy)
			return
		}
		service.trimAlbumJobs(now)
		ctx, cancel := context.WithTimeout(app.rootCtx, historyAlbumTimeout)
		job = &historyAlbumJob{cancel: cancel, done: make(chan struct{}), used: now}
		service.albumJobs[key] = job
		go app.runHistoryAlbum(ctx, service, key, job)
	}
	job.used = now
	finished, page, source, jobErr := job.finished, job.page, job.source, job.err
	if finished && jobErr != nil {
		delete(service.albumJobs, key)
	}
	service.mu.Unlock()
	reply := map[string]any{"state": "loading", "point_id": point.ID, "store_id": point.StoreID, "udid": udid, "category": category, "q": search, "scope": "album", "offset": offset, "revision": revision, "scanned": job.scanned.Load()}
	if !finished {
		writeJSON(w, http.StatusAccepted, reply)
		return
	}
	if jobErr != nil {
		historyAlbumError(w, jobErr)
		return
	}

	// A completed cache entry is not authorization. Reacquire the source lease,
	// resolve current configuration/catalog and hash metadata on EVERY delivery.
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	stop := context.AfterFunc(app.rootCtx, cancel)
	defer stop()
	release, err := service.acquireFile(ctx, cancel, false)
	if release != nil {
		defer release()
	}
	if err != nil {
		historyAlbumError(w, err)
		return
	}
	current, releaseSource, err := app.acquireAlbumSource(ctx, cancel, key)
	if releaseSource != nil {
		defer releaseSource()
	}
	if err == nil && (current.Identity != source.Identity || current.Fingerprint != source.Fingerprint || current.Directory != source.Directory) {
		err = backupstore.ErrConflict
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		service.mu.Lock()
		if service.albumJobs[key] == job {
			delete(service.albumJobs, key)
		}
		service.mu.Unlock()
		historyAlbumError(w, err)
		return
	}
	reply["state"], reply["revision"] = "ready", source.Fingerprint
	app.historyLookup.remember(source, page.entries...)
	reply["entries"], reply["categories"] = page.entries, []any{}
	reply["total_known"], reply["total"], reply["has_more"] = !page.hasMore, offset+len(page.entries), page.hasMore
	reply["next_cursor"], reply["next_offset"] = "", 0
	if page.hasMore {
		reply["next_cursor"], reply["next_offset"] = page.nextCursor, offset+len(page.entries)
	}
	// A slow client must not keep the revalidation lease alive after shutdown
	// or the short HTTP deadline, even though the page itself is already cached.
	controller := http.NewResponseController(w)
	writeDone := make(chan struct{})
	stopWrite := context.AfterFunc(ctx, func() {
		defer close(writeDone)
		_ = controller.SetWriteDeadline(time.Now())
	})
	defer func() {
		if !stopWrite() {
			<-writeDone
		}
		_ = controller.SetWriteDeadline(time.Time{})
	}()
	writeJSON(w, http.StatusOK, reply)
}

func historyAlbumError(w http.ResponseWriter, err error) {
	if errors.Is(err, errBackupIndexEncrypted) {
		writeError(w, http.StatusConflict, i18n.BackupIndexEncrypted)
	} else if errors.Is(err, errBackupIndexCorrupt) || errors.Is(err, errBackupIndexLimit) {
		writeError(w, http.StatusServiceUnavailable, backupIndexErrorCode(err))
	} else {
		historyError(w, err)
	}
}

func (app *application) runHistoryAlbum(ctx context.Context, service *historyService, key historyAlbumKey, job *historyAlbumJob) {
	defer job.cancel()
	page, source, err := func() (historyAlbumPage, backupIndexSource, error) {
		select {
		case service.albumSlot <- struct{}{}:
			defer func() { <-service.albumSlot }()
		case <-ctx.Done():
			return historyAlbumPage{}, backupIndexSource{}, ctx.Err()
		}
		release, err := service.acquireFile(ctx, job.cancel, true)
		if release != nil {
			defer release()
		}
		if err != nil {
			return historyAlbumPage{}, backupIndexSource{}, err
		}
		source, releaseSource, err := app.acquireAlbumSource(ctx, job.cancel, key)
		if releaseSource != nil {
			defer releaseSource()
		}
		if err != nil {
			return historyAlbumPage{}, source, err
		}
		page, err := app.readHistoryAlbumPage(ctx, source, key, &job.scanned)
		if err == nil {
			fingerprint, checkErr := backupIndexSourceFingerprint(ctx, source)
			if checkErr != nil || fingerprint != source.Fingerprint {
				err = backupstore.ErrConflict
			}
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return page, source, err
	}()
	service.mu.Lock()
	defer service.mu.Unlock()
	job.page, job.source, job.err = page, source, err
	job.finished, job.expires = true, time.Now().Add(historyAlbumTTL)
	close(job.done)
}

// The cleanup stack releases the root before its read/point leases. No source
// lease is held by queued jobs or by completed cached pages.
func (app *application) acquireAlbumSource(ctx context.Context, cancel context.CancelFunc, key historyAlbumKey) (src backupIndexSource, release func(), err error) {
	var cleanups []func()
	release = func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}
	var root *os.Root
	if key.PointID != "" {
		store, _, point, findErr := app.findHistoryPoint(key.PointID, key.UDID)
		if findErr != nil {
			return src, release, findErr
		}
		if point.UDID != key.UDID || point.State != "normal" {
			return src, release, backupstore.ErrConflict
		}
		if point.Generation.Kind != "unencrypted" {
			return src, release, errBackupIndexEncrypted
		}
		lease, leaseErr := store.Acquire(point.ID)
		if leaseErr != nil {
			return src, release, leaseErr
		}
		cleanups = append(cleanups, func() { lease.Close() })
		root = lease.Root
		info, statErr := root.Stat(".")
		if statErr != nil {
			return src, release, statErr
		}
		src = backupIndexSource{UDID: key.UDID, Directory: lease.Directory, Identity: indexDigest(filepath.Dir(lease.Directory) + "\x00" + indexFileIdentity(info))}
	} else {
		releaseRead, readErr := app.acquireCurrentBackupRead(key.UDID, cancel)
		if readErr != nil {
			return src, release, readErr
		}
		cleanups = append(cleanups, releaseRead)
		app.mu.RLock()
		cfg, known := app.configs[key.UDID], app.devices[key.UDID] != nil || app.configs[key.UDID] != nil
		configured := app.paths.BackupsRoot
		if cfg != nil && cfg.BackupDirectory != "" {
			configured = cfg.BackupDirectory
		}
		app.mu.RUnlock()
		if !known {
			return src, release, errDeviceNotFound
		}
		actual, releaseHistory, sourceErr := app.acquireHistoryRead(key.UDID, configured)
		if sourceErr != nil {
			return src, release, sourceErr
		}
		cleanups = append(cleanups, releaseHistory)
		src, err = locateBackupIndexSourceAt(ctx, key.UDID, actual)
		if err != nil {
			return src, release, err
		}
		root, err = openBackupIndexRoot(src)
		if err != nil {
			return src, release, err
		}
		cleanups = append(cleanups, func() { root.Close() })
	}
	src.Fingerprint, err = backupIndexSourceFingerprint(ctx, src)
	if err != nil {
		return src, release, err
	}
	if key.Revision != "" && key.Revision != src.Fingerprint {
		return src, release, backupstore.ErrConflict
	}
	if err = requireStableBackupManifest(root, "Manifest.db"); err != nil {
		return src, release, err
	}
	metadata, err := app.plistLimit().readPlist(ctx, root, "Manifest.plist", nil)
	if err != nil {
		return src, release, err
	}
	encrypted, known := metadata["IsEncrypted"].(bool)
	if !known || encrypted {
		return src, release, errBackupIndexEncrypted
	}
	return src, release, ctx.Err()
}

func (app *application) readHistoryAlbumPage(ctx context.Context, source backupIndexSource, key historyAlbumKey, scanned *atomic.Int64) (historyAlbumPage, error) {
	page := historyAlbumPage{entries: []historyFileEntry{}, nextCursor: key.Cursor}
	cursor, pageBytes, newRows := key.Cursor, 0, 0
	matches := func(row backupIndexRecord) bool {
		if row.Flags != 1 || row.Domain != historyAlbumDomain || !strings.HasPrefix(row.RelativePath, historyAlbumPrefix) {
			return false
		}
		category := historyFileCategory(row.Domain, row.RelativePath)
		return (category == "photos" || category == "videos") && (key.Category == "all" || key.Category == category) && strings.Contains(strings.ToLower(row.Domain+"\n"+row.RelativePath), key.Search)
	}
	for {
		query, err := historyAlbumSQL(cursor)
		if err != nil {
			return page, err
		}
		streamer := historyFilteredRows(app.manifestRows, func(row backupManifestRow) bool {
			return row.FileID >= cursor && historyAlbumCandidate(row)
		}, historyAlbumChunk)
		rows, previous, complete := 0, "", false
		_, err = streamLocalBackupIndexQuery(ctx, source, nil, streamer, query, func(row backupIndexRecord) error {
			rows++
			if rows > historyAlbumChunk || !validHistoryFileID(row.FileID) || !utf8.ValidString(row.Domain) || !utf8.ValidString(row.RelativePath) || row.FileID < cursor || previous != "" && row.FileID <= previous {
				return errBackupIndexCorrupt
			}
			previous = row.FileID
			if rows == 1 && cursor != "" {
				// A cursor is a camera-roll scan boundary, not necessarily a listed photo/video.
				if row.FileID != cursor {
					return backupstore.ErrInvalid
				}
				return nil
			}
			newRows++
			scanned.Add(1) // Boundary revalidation does not spend the new-row budget.
			if matches(row) {
				entry := historyFileEntry{FileID: row.FileID, Domain: row.Domain, RelativePath: row.RelativePath, Flags: row.Flags, Category: historyFileCategory(row.Domain, row.RelativePath)}
				encoded, err := json.Marshal(entry)
				if err != nil {
					return err
				}
				if len(encoded) > historyAlbumPageBytes {
					return errBackupIndexLimit
				}
				if len(page.entries) >= 100 || pageBytes+len(encoded)+1 > historyAlbumPageBytes {
					// Do not consume this match: the next job must still deliver it.
					page.hasMore, complete = true, true
					return errHistoryPageComplete
				}
				pageBytes += len(encoded) + 1
				page.entries = append(page.entries, entry)
			}
			page.nextCursor = row.FileID
			if newRows == historyAlbumScanLimit {
				// Publish progress, including empty batches, without seeking a match/EOF.
				page.hasMore, complete = true, true
				return errHistoryPageComplete
			}
			return nil
		})
		if err != nil && !errors.Is(err, errHistoryPageComplete) {
			return page, err
		}
		if complete {
			return page, nil
		}
		if rows == 0 && cursor != "" {
			return page, backupstore.ErrInvalid
		}
		if rows < historyAlbumChunk {
			return page, nil
		}
		cursor = previous
	}
}
