package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"iphonebackup/internal/i18n"
)

const (
	liveListLimit       = 32 // Includes queued, running, ready and failed entries.
	liveListConcurrency = 2
	liveListTTL         = 2 * time.Minute
	liveListFailureTTL  = 5 * time.Second
)

var errLiveListFull = errors.New("live listing queue full")

// Search, album and cursor are projections, never part of a scan identity.
type liveListKey struct {
	udid, transport, operation, app, path string
	generation                            uint64
}

type liveListTask struct {
	key      liveListKey
	device   *device
	token    string
	state    string
	until    time.Time
	ctx      context.Context
	cancel   context.CancelFunc
	apps     []liveAppsApplication
	items    []liveAppsItem
	revision string
	err      error
}

type liveListService struct {
	entries map[liveListKey]*liveListTask
	queue   []*liveListTask
	running map[string]*liveListTask
	wake    chan struct{}
	next    uint64
}

type liveListResult struct {
	device   *device
	token    string
	loading  bool
	media    liveMediaSnapshot
	apps     []liveAppsApplication
	items    []liveAppsItem
	revision string
	err      error
}

// No reader increment: polling must still work while a scan owns its lease or
// while downloads occupy the other reader slots. Never trust an offline cache.
func (app *application) liveListDeviceUnsafe(udid string) (*device, error) {
	if app.deviceRemovalBlockedUnsafe(udid) != nil {
		return nil, errDeviceRemoved
	}
	d := app.devices[udid]
	if d == nil {
		return nil, i18n.NewError(i18n.DeviceNotFound, nil)
	}
	if !d.IsOnline {
		return nil, i18n.NewError(i18n.DeviceOffline, nil)
	}
	if err := app.connectionAdmissionUnsafe(d); err != nil {
		return nil, err
	}
	copy := cloneDevice(d)
	copy.liveMediaGeneration = app.liveMediaGenerations[udid]
	if !app.liveMediaCurrentUnsafe(copy) {
		return nil, errLiveMediaChanged
	}
	return copy, nil
}

func liveListTokenValid(q url.Values) bool {
	return !q.Has("prepare") || len(q.Get("prepare")) > 0 && len(q.Get("prepare")) <= 16 && strings.Trim(q.Get("prepare"), "0123456789abcdef") == ""
}

func (s *liveListService) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// All mutations, including creation/WaitGroup.Add, are inside app.mu and the
// connection admission boundary. The existing shutdown waits for this service
// and every child through connectionRecoveryWorkers after cancelling rootCtx.
func (app *application) liveListPoll(udid, operation, id, dir, token string, refresh bool) (liveListResult, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	d, err := app.liveListDeviceUnsafe(udid)
	if err != nil {
		return liveListResult{}, err
	}
	if app.liveLists == nil {
		app.liveLists = &liveListService{entries: make(map[liveListKey]*liveListTask), running: make(map[string]*liveListTask), wake: make(chan struct{}, 1)}
		app.connectionRecoveryWorkers.Add(1)
		go app.runLiveLists(app.liveLists)
	}
	s := app.liveLists
	now := time.Now()
	app.pruneLiveListsUnsafe(s, now)
	key := liveListKey{udid, d.Connection, operation, id, dir, d.liveMediaGeneration}
	task := s.entries[key]
	if token != "" && (task == nil || task.token != token) {
		return liveListResult{}, errLiveMediaChanged
	}
	if task != nil {
		if task.state == "queued" || task.state == "running" {
			return liveListResult{device: d, token: task.token, loading: true}, nil
		}
		// A refresh is an initial request, not a poll. Supplying the preparation
		// token makes even refresh=1 idempotent after completion. Failures retain
		// their short TTL rather than allowing refresh to hammer a broken helper.
		if !refresh || token != "" || task.err != nil {
			result := liveListResult{device: d, token: task.token, apps: task.apps, items: task.items, revision: task.revision, err: task.err}
			if operation != "media" || task.err != nil {
				return result, nil
			}
			// Media data lives ONLY in the original eight-entry snapshot cache.
			snapshot := app.liveMediaSnapshots[udid]
			if snapshot.Generation == key.generation && snapshot.Transport == key.transport && snapshot.Revision == task.revision && now.Before(snapshot.Until) {
				result.media = snapshot
				return result, nil
			}
			if token != "" {
				return liveListResult{}, errLiveMediaChanged
			}
		}
	}
	// Only new work needs read admission. Existing polls never borrow a lease.
	if app.backupInProgress[udid] || app.sealingInProgress[udid] || app.pairingInProgress[udid] || app.checkInProgress[udid] || app.networkRegistrations[udid] || app.activeDeviceCommands[udid] != nil || app.liveMediaReaders[udid] >= 3 {
		return liveListResult{}, i18n.NewError(i18n.Busy, nil)
	}
	if task == nil && len(s.entries) >= liveListLimit {
		// Evict the oldest successful result, never active work or a failure's
		// anti-retry window. The queue itself is also bounded by this same cap.
		var oldest *liveListTask
		for _, entry := range s.entries {
			if entry.state == "ready" && (oldest == nil || entry.until.Before(oldest.until)) {
				oldest = entry
			}
		}
		if oldest == nil {
			return liveListResult{}, errLiveListFull
		}
		delete(s.entries, oldest.key)
	}
	s.next++
	ctx, cancel := context.WithTimeout(app.rootCtx, liveListTTL) // Queue + scan deadline.
	task = &liveListTask{key: key, device: d, token: fmt.Sprintf("%x", s.next), state: "queued", until: now.Add(liveListTTL), ctx: ctx, cancel: cancel}
	s.entries[key] = task
	s.queue = append(s.queue, task)
	s.signal()
	// Always 202 on creation, even if a synthetic/fast helper finishes at once.
	return liveListResult{device: d, token: task.token, loading: true}, nil
}

func (app *application) pruneLiveListsUnsafe(s *liveListService, now time.Time) {
	for key, task := range s.entries {
		current := app.liveMediaCurrentUnsafe(task.device)
		if task.state == "queued" || task.state == "running" {
			if !current || !now.Before(task.until) {
				task.cancel()
			}
			continue // Running slots remain owned until helper exit and lease release.
		}
		if !current || !now.Before(task.until) {
			delete(s.entries, key)
		}
	}
	for id, snapshot := range app.liveMediaSnapshots {
		if !now.Before(snapshot.Until) {
			delete(app.liveMediaSnapshots, id)
		}
	}
}

func (app *application) runLiveLists(s *liveListService) {
	defer app.connectionRecoveryWorkers.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-app.rootCtx.Done():
			app.mu.Lock()
			for _, task := range s.entries {
				task.cancel()
			}
			clear(s.entries)
			s.queue = nil
			clear(app.liveMediaSnapshots)
			app.mu.Unlock()
			return
		case <-s.wake:
		case <-ticker.C:
		}
		app.mu.Lock()
		app.pruneLiveListsUnsafe(s, time.Now())
		queue := s.queue[:0]
		for _, task := range s.queue {
			if task.ctx.Err() != nil || !app.liveMediaCurrentUnsafe(task.device) {
				app.finishLiveListUnsafe(task, errLiveMediaChanged)
				continue
			}
			if len(s.running) >= liveListConcurrency || s.running[task.key.udid] != nil {
				queue = append(queue, task)
				continue
			}
			d, release, err := app.acquireLiveMediaUnsafe(task.key.udid)
			if err != nil {
				app.finishLiveListUnsafe(task, err)
				continue
			}
			task.state = "running"
			s.running[task.key.udid] = task
			app.connectionRecoveryWorkers.Add(1)
			go app.runLiveList(s, task, d, release)
		}
		// Drop references in the backing array to completed queue entries.
		clear(s.queue[len(queue):])
		s.queue = queue
		app.mu.Unlock()
	}
}

func (app *application) finishLiveListUnsafe(task *liveListTask, err error) {
	task.cancel()
	task.err = err
	task.state = "ready"
	task.until = time.Now().Add(liveListTTL)
	if err != nil {
		task.state = "failed"
		task.until = time.Now().Add(liveListFailureTTL)
		task.apps, task.items, task.revision = nil, nil, ""
	}
}

func (app *application) runLiveList(s *liveListService, task *liveListTask, d *device, release func()) {
	defer app.connectionRecoveryWorkers.Done()
	ctx, cancel := context.WithTimeout(task.ctx, 90*time.Second)
	defer cancel()
	var apps []liveAppsApplication
	var items []liveAppsItem
	var revision string
	var err error
	switch task.key.operation {
	case "media":
		var snapshot liveMediaSnapshot
		snapshot, err = app.liveMediaList(ctx, d, true)
		revision = snapshot.Revision
	case "apps":
		apps, err = app.liveAppsEnumerate(ctx, d)
	case "app-dir":
		items, revision, err = app.liveAppsDirectory(ctx, d, task.key.app, task.key.path)
	}
	// Every helper has exited before its lease is released. Do not publish ready
	// until release, so subsequent downloads cannot overlap a finished scan.
	release()
	app.mu.Lock()
	defer app.mu.Unlock()
	if !app.liveMediaCurrentUnsafe(d) {
		err = errLiveMediaChanged
	} else if ctx.Err() != nil {
		err = ctx.Err()
	}
	task.apps, task.items, task.revision = apps, items, revision
	app.finishLiveListUnsafe(task, err)
	delete(s.running, task.key.udid)
	s.signal()
}

func liveListLoading(w http.ResponseWriter, r *http.Request, result liveListResult, category, id, dir string) {
	w.Header().Set("Retry-After", "1")
	liveAppsJSON(w, r, http.StatusAccepted, map[string]any{"state": "loading", "udid": result.device.UDID, "category": category, "app": id, "path": dir, "prepare": result.token})
}
