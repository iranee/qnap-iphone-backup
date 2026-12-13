package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
	"iphonebackup/internal/wifidevice"
)

const (
	historyAlbumDomain   = "CameraRollDomain"
	historyAlbumPrefix   = "Media/DCIM/"
	historyAppDomain     = "AppDomain-"
	historyAppDocuments  = "Documents"
	historyAppFolderMax  = 1000
	historyAppIconMax    = 256 << 10
	historyAppNameMax    = 256
	historyFilesPageMax  = 100
	historyFilesPageSize = 1 << 20
	historyAppsCountMax  = 5000
	historyAppsPending   = 8
	historyAppsCached    = 32
	historyAppsTTL       = 5 * time.Minute
	historyAppsTimeout   = 10 * time.Minute
)

type historyAppEntry struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
	Icon  []byte `json:"icon,omitempty"`
}

type historyFolderEntry struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type historyAppInfo struct {
	name string
	icon []byte
}

func validHistoryAppDir(dir string) bool {
	if dir != historyAppDocuments && !strings.HasPrefix(dir, historyAppDocuments+"/") || len(dir) > 1024 || !utf8.ValidString(dir) {
		return false
	}
	for _, part := range strings.Split(dir, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return !strings.ContainsFunc(dir, func(r rune) bool { return r < 32 || r == 127 || r == '\\' })
}

func historyAppName(values map[string]any) string {
	for _, key := range []string{"bundleDisplayName", "itemName"} {
		name, _ := values[key].(string)
		name = strings.TrimSpace(name)
		if name != "" && len(name) <= historyAppNameMax && utf8.ValidString(name) && !strings.ContainsFunc(name, func(r rune) bool { return r < 32 || r == 127 }) {
			return name
		}
	}
	return ""
}

// 应用名称和图标只取备份自带的 Info.plist；读不到时列表照常返回，只是没有名称和图标。
func (limit plistReadLimit) historyAppInfo(ctx context.Context, root *os.Root) map[string]historyAppInfo {
	info, err := limit.readPlist(ctx, root, "Info.plist", nil)
	if err != nil {
		return nil
	}
	apps, _ := info["Applications"].(map[string]any)
	result := make(map[string]historyAppInfo, len(apps))
	for id, raw := range apps {
		item, ok := raw.(map[string]any)
		if !ok || !validLiveAppID(id) {
			continue
		}
		var entry historyAppInfo
		if meta, ok := item["iTunesMetadata"].([]byte); ok {
			var values map[string]any
			if bytes.HasPrefix(meta, []byte("bplist00")) {
				values, _ = wifidevice.DecodeBinaryPlist(meta)
			} else {
				values, _ = limit.parseBackupPlist(ctx, meta, nil)
			}
			entry.name = historyAppName(values)
		}
		if icon, ok := item["PlaceholderIcon"].([]byte); ok && len(icon) <= historyAppIconMax && bytes.HasPrefix(icon, []byte("\x89PNG\r\n\x1a\n")) {
			entry.icon = icon
		}
		result[id] = entry
	}
	return result
}

func historyAppPage(counts map[string]int, info map[string]historyAppInfo, needle string, offset int) ([]historyAppEntry, int, error) {
	list := make([]historyAppEntry, 0, len(counts))
	for id, count := range counts {
		item := historyAppEntry{ID: id, Name: info[id].name, Count: count, Icon: info[id].icon}
		if strings.Contains(strings.ToLower(item.Name+"\n"+id), needle) {
			list = append(list, item)
		}
	}
	label := func(item historyAppEntry) string {
		if item.Name != "" {
			return item.Name
		}
		return item.ID
	}
	sort.Slice(list, func(i, j int) bool {
		if a, b := label(list[i]), label(list[j]); a != b {
			return liveAppsNameLess(a, b)
		}
		return list[i].ID < list[j].ID
	})
	page, size := []historyAppEntry{}, 0
	for index := offset; index < len(list) && len(page) < historyFilesPageMax; index++ {
		encoded, err := json.Marshal(list[index])
		if err != nil {
			return nil, 0, err
		}
		if size+len(encoded) > historyFilesPageSize {
			break
		}
		size += len(encoded)
		page = append(page, list[index])
	}
	return page, len(list), nil
}

type historyAppsKey struct {
	PointID, StoreID, UDID, App, Dir, Search, Revision string
	Offset                                             int
}

func (key historyAppsKey) sourceKey() historyAlbumKey {
	return historyAlbumKey{PointID: key.PointID, UDID: key.UDID, Revision: key.Revision}
}

type historyAppsPage struct {
	entries          []historyFileEntry
	apps             []historyAppEntry
	folders          []historyFolderEntry
	counts           map[string]int
	total            int
	foldersTruncated bool
}

func (page historyAppsPage) reply(key historyAppsKey, revision, search string, scanned int64) map[string]any {
	next := 0
	if key.Offset+len(page.entries)+len(page.apps) < page.total {
		next = key.Offset + len(page.entries) + len(page.apps)
	}
	categories := []map[string]any{}
	for _, name := range historyFileCategories {
		categories = append(categories, map[string]any{"id": name, "count": page.counts[name]})
	}
	return map[string]any{
		"state": "ready", "point_id": key.PointID, "store_id": key.StoreID, "udid": key.UDID,
		"scope": "apps", "app": key.App, "dir": key.Dir, "category": "all", "q": search,
		"offset": key.Offset, "revision": revision, "scanned": scanned,
		"entries": page.entries, "apps": page.apps, "folders": page.folders,
		"categories": categories, "total": page.total, "next_offset": next, "folders_truncated": page.foldersTruncated,
	}
}

// Keep a prefix, never skip an item that did not fit: the next offset must retry it.
// Array brackets are already included in the response envelope's byte budget.
func historyAppsFit[T any](items []T, budget *int) ([]T, error) {
	n := 0
	for _, item := range items {
		encoded, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		size := len(encoded)
		if n > 0 {
			size++ // Comma between members.
		}
		if size > *budget {
			break
		}
		*budget -= size
		n++
	}
	clear(items[n:]) // Do not retain discarded icons/paths in the cached backing array.
	return items[:n:n], nil
}

func (page *historyAppsPage) fitResponse(key historyAppsKey, revision string, scanned int64) error {
	// The same envelope is used for HTTP delivery. Search is case-folded in the
	// cache key, but echoed verbatim; reserve the worst JSON encoding of any
	// legal 1024-byte query (six bytes per byte), including case variants.
	envelope := page.reply(key, revision, strings.Repeat("\x00", 1024), scanned)
	envelope["entries"], envelope["apps"], envelope["folders"] = []historyFileEntry{}, []historyAppEntry{}, []historyFolderEntry{}
	// Trimming can turn a final page into a nonfinal one. Reserve its largest
	// possible next offset, and false (one byte longer than true).
	envelope["next_offset"] = key.Offset + len(page.entries) + len(page.apps)
	envelope["folders_truncated"] = false
	encoded, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	budget := historyFilesPageSize - len(encoded) - 1 // json.Encoder's trailing newline.
	if budget < 0 {
		return errBackupIndexLimit
	}
	if page.entries, err = historyAppsFit(page.entries, &budget); err != nil {
		return err
	}
	if page.apps, err = historyAppsFit(page.apps, &budget); err != nil {
		return err
	}
	if key.Offset < page.total && len(page.entries)+len(page.apps) == 0 {
		return errBackupIndexLimit // Never publish a non-advancing page.
	}
	folders := len(page.folders)
	if page.folders, err = historyAppsFit(page.folders, &budget); err != nil {
		return err
	}
	page.foldersTruncated = page.foldersTruncated || len(page.folders) < folders
	return nil
}

type historyAppsJob struct {
	cancel  context.CancelFunc
	done    chan struct{}
	scanned atomic.Int64
	// Published under historyService.mu only after all source leases are released.
	finished      bool
	used, expires time.Time
	source        backupIndexSource
	page          historyAppsPage
	err           error
}

func (service *historyService) trimAppsJobs(now time.Time) {
	for key, job := range service.appsJobs {
		if job.finished && !job.expires.After(now) {
			delete(service.appsJobs, key)
		}
	}
	if len(service.appsJobs) < historyAppsCached {
		return
	}
	var oldest historyAppsKey
	var when time.Time
	for key, job := range service.appsJobs {
		if job.finished && (when.IsZero() || job.used.Before(when)) {
			oldest, when = key, job.used
		}
	}
	if !when.IsZero() {
		delete(service.appsJobs, oldest)
	}
}

func (app *application) handleHistoryApps(w http.ResponseWriter, r *http.Request, point backupstore.Point, udid, appID, dir, search, revision string, offset int) {
	service := app.historyService()
	key := historyAppsKey{PointID: point.ID, StoreID: point.StoreID, UDID: udid, App: appID, Dir: dir, Search: strings.ToLower(search), Revision: revision, Offset: offset}
	service.mu.Lock()
	if service.closed || app.rootCtx.Err() != nil {
		service.mu.Unlock()
		historyError(w, context.Canceled)
		return
	}
	now := time.Now()
	for k, job := range service.appsJobs {
		if job.finished && !job.expires.After(now) {
			delete(service.appsJobs, k)
		}
	}
	job := service.appsJobs[key]
	if job == nil {
		active := 0
		for _, existing := range service.appsJobs {
			if !existing.finished {
				active++
			}
		}
		if active >= historyAppsPending {
			service.mu.Unlock()
			historyError(w, backupstore.ErrBusy)
			return
		}
		service.trimAppsJobs(now)
		ctx, cancel := context.WithTimeout(app.rootCtx, historyAppsTimeout)
		job = &historyAppsJob{cancel: cancel, done: make(chan struct{}), used: now}
		service.appsJobs[key] = job
		go app.runHistoryApps(ctx, service, key, job)
	}
	job.used = now
	finished, page, source, jobErr := job.finished, job.page, job.source, job.err
	if finished && jobErr != nil {
		delete(service.appsJobs, key)
	}
	service.mu.Unlock()
	reply := map[string]any{"state": "loading", "point_id": point.ID, "store_id": point.StoreID, "udid": udid, "scope": "apps", "app": appID, "dir": dir, "category": "all", "q": search, "offset": offset, "revision": revision, "scanned": job.scanned.Load()}
	if !finished {
		writeJSON(w, http.StatusAccepted, reply)
		return
	}
	if jobErr != nil {
		historyAlbumError(w, jobErr)
		return
	}

	// The cache is not authorization: repeat current/historical source validation
	// on every delivery, including requests that did not specify a revision.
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
	current, releaseSource, err := app.acquireAlbumSource(ctx, cancel, key.sourceKey())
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
		if service.appsJobs[key] == job {
			delete(service.appsJobs, key)
		}
		service.mu.Unlock()
		historyAlbumError(w, err)
		return
	}
	if offset > page.total {
		writeError(w, http.StatusBadRequest, i18n.InvalidCursor)
		return
	}
	reply = page.reply(key, source.Fingerprint, search, job.scanned.Load())
	// A stalled HTTP writer must not retain a revalidation lease on shutdown.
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

func (app *application) runHistoryApps(ctx context.Context, service *historyService, key historyAppsKey, job *historyAppsJob) {
	defer job.cancel()
	page, source, err := func() (historyAppsPage, backupIndexSource, error) {
		// Share BOTH existing limits: no additional pool can bypass album/media
		// concurrency. Queued jobs hold no source/read lease.
		select {
		case service.albumSlot <- struct{}{}:
			defer func() { <-service.albumSlot }()
		case <-ctx.Done():
			return historyAppsPage{}, backupIndexSource{}, ctx.Err()
		}
		release, err := service.acquireFile(ctx, job.cancel, true)
		if release != nil {
			defer release()
		}
		if err != nil {
			return historyAppsPage{}, backupIndexSource{}, err
		}
		source, releaseSource, err := app.acquireAlbumSource(ctx, job.cancel, key.sourceKey())
		if releaseSource != nil {
			defer releaseSource()
		}
		if err != nil {
			return historyAppsPage{}, source, err
		}
		page, err := app.readHistoryAppsPage(ctx, source, key, &job.scanned)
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
	if err != nil {
		page = historyAppsPage{}
	}
	job.page, job.source, job.err = page, source, err
	job.finished, job.expires = true, time.Now().Add(historyAppsTTL)
	close(job.done)
}

// Exact Apps totals and directory counts require EOF. Only metadata is scanned;
// retained state is one bounded page, 1000 folder counters and 5000 App counters.
// Unlike album's 8192-row empty batches, Apps stays loading until this completes.
func (app *application) readHistoryAppsPage(ctx context.Context, source backupIndexSource, key historyAppsKey, scanned *atomic.Int64) (historyAppsPage, error) {
	page := historyAppsPage{entries: []historyFileEntry{}, apps: []historyAppEntry{}, counts: make(map[string]int, len(historyFileCategories))}
	appCounts, folderCounts := map[string]int{}, map[string]int{}
	pageBytes, pageFull := 0, false
	consume := func(row backupIndexRecord) error {
		if row.Flags != 1 {
			return nil
		}
		id, ok := strings.CutPrefix(row.Domain, historyAppDomain)
		if !ok {
			return nil
		}
		if key.App == "" {
			if validLiveAppID(id) && strings.HasPrefix(row.RelativePath, historyAppDocuments+"/") {
				if _, seen := appCounts[id]; !seen && len(appCounts) >= historyAppsCountMax {
					return errBackupIndexLimit
				}
				appCounts[id]++
			}
			return nil
		}
		rest, ok := strings.CutPrefix(row.RelativePath, key.Dir+"/")
		if id != key.App || !ok || rest == "" {
			return nil
		}
		entry := historyFileEntry{FileID: row.FileID, Domain: row.Domain, RelativePath: row.RelativePath, Flags: row.Flags, Category: historyFileCategory(row.Domain, row.RelativePath)}
		page.counts["all"]++
		page.counts[entry.Category]++
		if key.Search == "" {
			if name, _, nested := strings.Cut(rest, "/"); nested {
				if _, seen := folderCounts[name]; seen {
					folderCounts[name]++
				} else if len(folderCounts) < historyAppFolderMax {
					folderCounts[strings.Clone(name)] = 1
				} else {
					page.foldersTruncated = true
				}
				return nil
			}
		} else if !strings.Contains(strings.ToLower(rest), key.Search) {
			return nil
		}
		index := page.total
		page.total++
		if index < key.Offset || pageFull {
			return nil
		}
		encoded, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		if len(encoded) > historyFilesPageSize {
			return errBackupIndexLimit
		}
		if len(page.entries) >= historyFilesPageMax || pageBytes+len(encoded) > historyFilesPageSize {
			pageFull = true
			return nil
		}
		pageBytes += len(encoded)
		page.entries = append(page.entries, entry)
		return nil
	}
	cursor := ""
	for {
		query, err := historyManifestSQL(cursor)
		if err != nil {
			return page, err
		}
		streamer := historyFilteredRows(app.manifestRows, func(row backupManifestRow) bool { return row.FileID >= cursor }, historyAlbumChunk)
		rows, previous := 0, ""
		_, err = streamLocalBackupIndexQuery(ctx, source, nil, streamer, query, func(row backupIndexRecord) error {
			rows++
			if rows > historyAlbumChunk || !validHistoryFileID(row.FileID) || !utf8.ValidString(row.Domain) || !utf8.ValidString(row.RelativePath) || row.FileID < cursor || previous != "" && row.FileID <= previous {
				return errBackupIndexCorrupt
			}
			previous = row.FileID
			if rows == 1 && cursor != "" {
				if row.FileID != cursor {
					return backupstore.ErrConflict
				}
				return nil // Boundary revalidation must not double count.
			}
			scanned.Add(1)
			return consume(row)
		})
		if err != nil {
			return page, err
		}
		if rows == 0 && cursor != "" {
			return page, backupstore.ErrConflict
		}
		if rows < historyAlbumChunk {
			break
		}
		cursor = previous
	}
	page.folders = historyFolderList(folderCounts)
	if key.App == "" {
		root, err := openBackupIndexRoot(source)
		if err != nil {
			return page, err
		}
		defer root.Close()
		page.apps, page.total, err = historyAppPage(appCounts, app.plistLimit().historyAppInfo(ctx, root), key.Search, key.Offset)
		if err != nil {
			return page, err
		}
	}
	if err := page.fitResponse(key, source.Fingerprint, scanned.Load()); err != nil {
		return page, err
	}
	return page, ctx.Err()
}

func historyFolderList(counts map[string]int) []historyFolderEntry {
	list := make([]historyFolderEntry, 0, len(counts))
	for name, count := range counts {
		list = append(list, historyFolderEntry{Name: name, Count: count})
	}
	sort.Slice(list, func(i, j int) bool { return liveAppsNameLess(list[i].Name, list[j].Name) })
	return list
}
