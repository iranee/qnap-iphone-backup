package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func liveBackgroundTestLifetime(t *testing.T, a *application) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(a.rootCtx)
	a.rootCtx = ctx
	t.Cleanup(func() {
		cancel()
		liveBackgroundWait(t, a)
	})
	return cancel
}

func liveBackgroundWait(t *testing.T, a *application) {
	t.Helper()
	done := make(chan struct{})
	go func() { a.connectionRecoveryWorkers.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("background lifecycle did not drain")
	}
}

// Existing read-only contract tests await preparation, retaining all final
// status/data assertions. Polls use the returned token and never repeat refresh.
func liveBackgroundPollRequest(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	deadline := time.Now().Add(5 * time.Second)
	for {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusAccepted || time.Now().After(deadline) {
			return w
		}
		var reply struct {
			Prepare string `json:"prepare"`
		}
		if json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Prepare == "" {
			return w
		}
		q := r.URL.Query()
		q.Del("refresh")
		q.Set("prepare", reply.Prepare)
		r = r.Clone(r.Context())
		r.URL.RawQuery = q.Encode()
		time.Sleep(time.Millisecond)
	}
}

func liveBackgroundExpire(a *application) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.liveLists != nil {
		for _, task := range a.liveLists.entries {
			if task.state == "ready" || task.state == "failed" {
				task.until = time.Now().Add(-time.Second)
			}
		}
	}
	for id, snapshot := range a.liveMediaSnapshots {
		snapshot.Until = time.Now().Add(-time.Second)
		a.liveMediaSnapshots[id] = snapshot
	}
}

func liveBackgroundRequest(a *application, id, op string, q url.Values) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	a.handleLiveMedia(w, httptest.NewRequest("GET", "/api/devices/"+id+"/live-files/"+op+"?"+q.Encode(), nil))
	return w
}

func liveBackgroundLoading(t *testing.T, w *httptest.ResponseRecorder, id, category, app, path string) string {
	t.Helper()
	var fields map[string]any
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &fields) != nil {
		t.Fatalf("not loading: %d %s", w.Code, w.Body)
	}
	if len(fields) != 6 || fields["state"] != "loading" || fields["udid"] != id || fields["category"] != category || fields["app"] != app || fields["path"] != path || w.Header().Get("Retry-After") != "1" {
		t.Fatalf("invalid loading protocol (must not contain page fields): %+v", fields)
	}
	token, ok := fields["prepare"].(string)
	if !ok || token == "" {
		t.Fatal("preparation token missing")
	}
	return token
}

func liveBackgroundUntil(t *testing.T, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !predicate() {
		if time.Now().After(deadline) {
			t.Fatal("background condition timed out")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestLiveBackgroundDetachedReuseAndPaging(t *testing.T) {
	for _, operation := range []string{"media", "apps", "app-dir"} {
		t.Run(operation, func(t *testing.T) {
			a, id, _ := liveMediaFixture(t)
			mediaRunner := a.cmdRunner
			var calls atomic.Int32
			started, gate := make(chan context.Context, 1), make(chan struct{})
			a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
				calls.Add(1)
				started <- ctx
				select {
				case <-gate:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				switch operation {
				case "media":
					return mediaRunner(ctx, bin, args, env)
				case "apps":
					items := make([]liveAppsApplication, 1024)
					for i := range items {
						items[i] = liveAppsApplication{fmt.Sprintf("org.a%d", i), fmt.Sprintf("App %04d", i)}
					}
					return json.Marshal(map[string]any{"items": items})
				default:
					items := make([]liveAppsItem, 95)
					for i := range items {
						name := fmt.Sprintf("file-%03d", i)
						items[i] = liveAppsItem{"dir/" + name, name, "file", 0, "2026-12-03T00:00:00Z"}
					}
					return json.Marshal(map[string]any{"items": items})
				}
			}
			op, category, appID, dir := "list", "apps", "org.a", "dir"
			if operation == "media" {
				op, category, appID, dir = "photo-library", "photos", "", ""
			}
			if operation == "apps" {
				op, appID, dir = "apps", "", ""
			}
			q := url.Values{"category": {category}}
			if operation == "app-dir" {
				q.Set("app", appID)
				q.Set("path", dir)
			}
			requestCtx, cancelRequest := context.WithCancel(context.Background())
			r := httptest.NewRequest("GET", "/api/devices/"+id+"/live-files/"+op+"?"+q.Encode(), nil).WithContext(requestCtx)
			w := httptest.NewRecorder()
			a.handleLiveMedia(w, r)
			token := liveBackgroundLoading(t, w, id, category, appID, dir)
			cancelRequest()
			var taskCtx context.Context
			select {
			case taskCtx = <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("scan not started")
			}
			if taskCtx.Err() != nil {
				t.Fatal("HTTP cancellation cancelled background")
			}
			// Fill remaining reader slots: polls must not acquire a fourth lease.
			for range 2 {
				_, release, err := a.acquireLiveMedia(id)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
			}
			for i := range 12 {
				if operation == "media" {
					q.Set("album", []string{"all", "videos", "folders", "DCIM/100APPLE"}[i%4])
					q.Set("q", fmt.Sprint(i))
				}
				if operation == "app-dir" {
					q.Set("q", fmt.Sprint(i))
				}
				if got := liveBackgroundLoading(t, liveBackgroundRequest(a, id, op, q), id, category, appID, dir); got != token {
					t.Fatal("projection created another task")
				}
			}
			if calls.Load() != 1 {
				t.Fatal("duplicate scan", calls.Load())
			}
			q.Del("q")
			q.Del("album")
			q.Set("prepare", token)
			close(gate)
			// Completion is driven by the root worker, with no browser poll needed.
			liveBackgroundUntil(t, func() bool {
				a.mu.RLock()
				defer a.mu.RUnlock()
				for _, task := range a.liveLists.entries {
					if task.token == token {
						return task.state == "ready"
					}
				}
				return false
			})
			w = liveBackgroundPollRequest(http.HandlerFunc(a.handleLiveMedia), httptest.NewRequest("GET", r.URL.Path+"?"+q.Encode(), nil))
			var page struct {
				State          string
				Items          []json.RawMessage
				Total          int
				Next, Revision string
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || page.State != "ready" {
				t.Fatal(w.Code, w.Body)
			}
			want := 90
			if operation == "apps" {
				want = 1024
			}
			if len(page.Items) != want {
				t.Fatal("page size", len(page.Items))
			}
			if operation != "apps" {
				if page.Total != 95 || page.Next != "90" {
					t.Fatal("page metadata", page)
				}
				q.Set("after", page.Next)
				q.Set("revision", page.Revision)
				w = liveBackgroundRequest(a, id, op, q)
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Items) != 5 || page.Next != "" {
					t.Fatal("cached second page", w.Code, w.Body)
				}
			}
			if calls.Load() != 1 {
				t.Fatal("ready page enumerated again")
			}
			a.mu.RLock()
			readers := a.liveMediaReaders[id]
			a.mu.RUnlock()
			if readers != 2 {
				t.Fatal("task lease not released", readers)
			}
		})
	}
}

func TestLiveBackgroundCategorySwitchKeepsPreparing(t *testing.T) {
	a, id, _ := liveMediaFixture(t)
	mediaRunner := a.cmdRunner
	started, gate := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
		calls.Add(1)
		if argsHas(args, "list") {
			close(started)
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return mediaRunner(ctx, bin, args, env)
		}
		return []byte(`{"items":[]}`), nil
	}
	photos := url.Values{"category": {"photos"}}
	mediaToken := liveBackgroundLoading(t, liveBackgroundRequest(a, id, "list", photos), id, "photos", "", "")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("media did not start")
	}
	apps := url.Values{"category": {"apps"}}
	appsToken := liveBackgroundLoading(t, liveBackgroundRequest(a, id, "apps", apps), id, "apps", "", "")
	dir := url.Values{"category": {"apps"}, "app": {"org.a"}, "path": {"sub"}}
	dirToken := liveBackgroundLoading(t, liveBackgroundRequest(a, id, "list", dir), id, "apps", "org.a", "sub")
	if mediaToken == appsToken || appsToken == dirToken {
		t.Fatal("different operations aliased")
	}
	photos.Set("album", "videos")
	if token := liveBackgroundLoading(t, liveBackgroundRequest(a, id, "photo-library", photos), id, "photos", "", ""); token != mediaToken {
		t.Fatal("album did not share media enumeration")
	}
	if calls.Load() != 1 {
		t.Fatal("same device scanned concurrently")
	}
	close(gate)
	// Never poll any HTTP endpoint while the queued categories finish.
	liveBackgroundUntil(t, func() bool {
		a.mu.RLock()
		defer a.mu.RUnlock()
		if len(a.liveLists.entries) != 3 {
			return false
		}
		for _, task := range a.liveLists.entries {
			if task.state != "ready" {
				return false
			}
		}
		return true
	})
	for _, request := range []struct {
		op string
		q  url.Values
	}{{"photo-library", photos}, {"apps", apps}, {"list", dir}} {
		if w := liveBackgroundRequest(a, id, request.op, request.q); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
	}
	if calls.Load() != 3 {
		t.Fatal("switching category recreated scans", calls.Load())
	}
}

func TestLiveBackgroundInflightInvalidationWaitsForExit(t *testing.T) {
	for _, change := range []string{"generation", "transport", "offline"} {
		t.Run(change, func(t *testing.T) {
			f := newLiveAppsFixture(t)
			started, cancelled, exit := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			f.a.cmdRunner = func(ctx context.Context, _ string, _, _ []string) ([]byte, error) {
				if calls.Add(1) == 1 {
					close(started)
					<-ctx.Done()
					close(cancelled)
					<-exit
					// Even a helper reporting successful output after cancellation
					// must not publish this old generation.
					return []byte(`{"items":[{"id":"org.old","name":"OLD"}]}`), nil
				}
				return []byte(`{"items":[]}`), nil
			}
			q := url.Values{"category": {"apps"}}
			token := liveBackgroundLoading(t, liveBackgroundRequest(f.a, f.id, "apps", q), f.id, "apps", "", "")
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("helper did not start")
			}
			f.a.mu.Lock()
			switch change {
			case "generation":
				f.a.invalidateLiveMediaUnsafe(f.id)
			case "transport":
				f.a.devices[f.id].Connection = "network"
			case "offline":
				f.a.devices[f.id].IsOnline = false
			}
			f.a.mu.Unlock()
			q.Set("prepare", token)
			if w := liveBackgroundRequest(f.a, f.id, "apps", q); w.Code != 409 {
				t.Fatal("old generation poll accepted", w.Code)
			}
			select {
			case <-cancelled:
			case <-time.After(5 * time.Second):
				t.Fatal("identity change did not cancel helper")
			}
			f.a.mu.RLock()
			leased := f.a.liveMediaReaders[f.id]
			f.a.mu.RUnlock()
			if leased != 1 {
				t.Fatal("lease released before cancelled helper exit")
			}
			if _, _, _, err := f.a.acquireDeviceOp(f.id); err == nil {
				t.Fatal("write entered cancelled helper lease")
			}
			if change == "offline" {
				f.a.mu.Lock()
				f.a.devices[f.id].IsOnline = true
				f.a.invalidateLiveMediaUnsafe(f.id)
				f.a.mu.Unlock()
			}
			q.Del("prepare")
			newToken := liveBackgroundLoading(t, liveBackgroundRequest(f.a, f.id, "apps", q), f.id, "apps", "", "")
			if newToken == token || calls.Load() != 1 {
				t.Fatal("new generation overlapped old helper")
			}
			close(exit)
			q.Set("prepare", newToken)
			w := f.request("GET", "apps", q.Encode(), "")
			if w.Code != 200 || w.Body.String() != `{"items":[],"state":"ready"}` || calls.Load() != 2 {
				t.Fatal("old output delivered or new generation not prepared", w.Code, w.Body, calls.Load())
			}
		})
	}
}

func TestLiveBackgroundRefreshOnce(t *testing.T) {
	a, id, calls := liveMediaFixture(t)
	if w := liveMediaRequest(a, id, "list", "", ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
	original := a.cmdRunner
	gate := make(chan struct{})
	a.cmdRunner = func(ctx context.Context, bin string, args, env []string) ([]byte, error) {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return original(ctx, bin, args, env)
	}
	q := url.Values{"category": {"photos"}, "refresh": {"1"}}
	token := liveBackgroundLoading(t, liveBackgroundRequest(a, id, "list", q), id, "photos", "", "")
	for range 3 {
		if got := liveBackgroundLoading(t, liveBackgroundRequest(a, id, "list", q), id, "photos", "", ""); got != token {
			t.Fatal("refresh duplicated active scan")
		}
	}
	q.Del("refresh")
	if got := liveBackgroundLoading(t, liveBackgroundRequest(a, id, "photo-library", q), id, "photos", "", ""); got != token {
		t.Fatal("served old snapshot over active replacement")
	}
	close(gate)
	q.Set("prepare", token)
	q.Set("refresh", "1")
	liveBackgroundUntil(t, func() bool { return liveBackgroundRequest(a, id, "list", q).Code != 202 })
	for range 5 {
		w := liveBackgroundRequest(a, id, "list", q)
		if w.Code != 200 || len(*calls) != 2 {
			t.Fatal("refresh poll restarted completed scan", w.Code, *calls)
		}
	}
	q.Del("prepare")
	newToken := liveBackgroundLoading(t, liveBackgroundRequest(a, id, "list", q), id, "photos", "", "")
	if newToken == token {
		t.Fatal("new explicit refresh did not replace")
	}
	q.Set("prepare", token)
	if w := liveBackgroundRequest(a, id, "list", q); w.Code != 409 {
		t.Fatal("obsolete token accepted", w.Code)
	}
	q.Set("prepare", newToken)
	q.Del("refresh")
	w := liveBackgroundPollRequest(http.HandlerFunc(a.handleLiveMedia), httptest.NewRequest("GET", "/api/devices/"+id+"/live-files/list?"+q.Encode(), nil))
	if w.Code != 200 || len(*calls) != 3 {
		t.Fatal("new refresh missing", w.Code, *calls)
	}
}

func TestLiveBackgroundQueueLimitsAndShutdown(t *testing.T) {
	a, id, _ := liveMediaFixture(t)
	cancelRoot := liveBackgroundTestLifetime(t, a)
	other := strings.Repeat("c", 40)
	a.devices[other] = &device{UDID: other, IsOnline: true, Connection: "usb"}
	a.configs[other] = a.defaultBackupConfig(other, "other")
	a.configs[other].RegistrationState = registrationRegistered
	started, cancelled, exit := make(chan struct{}, 2), make(chan struct{}, 2), make(chan struct{})
	var calls atomic.Int32
	a.cmdRunner = func(ctx context.Context, _ string, _, _ []string) ([]byte, error) {
		calls.Add(1)
		started <- struct{}{}
		<-ctx.Done()
		cancelled <- struct{}{}
		<-exit // Cancellation must not release ownership before helper exit.
		return nil, ctx.Err()
	}
	for i := range liveListLimit {
		deviceID := id
		if i == 2 {
			deviceID = other
		}
		q := url.Values{"category": {"apps"}, "app": {"org.a"}, "path": {fmt.Sprint(i)}}
		liveBackgroundLoading(t, liveBackgroundRequest(a, deviceID, "list", q), deviceID, "apps", "org.a", fmt.Sprint(i))
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("two devices did not run concurrently")
		}
	}
	q := url.Values{"category": {"apps"}, "app": {"org.a"}, "path": {"overflow"}}
	liveAppsRequireCode(t, liveBackgroundRequest(a, id, "list", q), 503, "live_queue_full")
	a.mu.RLock()
	entries, running, queued := len(a.liveLists.entries), len(a.liveLists.running), len(a.liveLists.queue)
	readers := a.liveMediaReaders[id]
	a.mu.RUnlock()
	if entries != 32 || running != 2 || queued != 30 || readers != 1 || calls.Load() != 2 {
		t.Fatal(entries, running, queued, readers, calls.Load())
	}
	// Queued work has an absolute deadline, independent of further HTTP polls.
	a.mu.Lock()
	expired := a.liveLists.queue[0]
	expired.until = time.Now().Add(-time.Second)
	a.liveLists.signal()
	a.mu.Unlock()
	liveBackgroundUntil(t, func() bool { a.mu.RLock(); defer a.mu.RUnlock(); return expired.state == "failed" })
	if calls.Load() != 2 {
		t.Fatal("expired queued work executed")
	}
	cancelRoot()
	for range 2 {
		select {
		case <-cancelled:
		case <-time.After(5 * time.Second):
			t.Fatal("root did not cancel helper")
		}
	}
	a.mu.RLock()
	readers = len(a.liveMediaReaders)
	a.mu.RUnlock()
	if readers != 2 {
		t.Fatal("lease released before helper exit", readers)
	}
	done := make(chan struct{})
	go func() { a.connectionRecoveryWorkers.Wait(); close(done) }()
	select {
	case <-done:
		t.Fatal("shutdown ignored active helpers")
	case <-time.After(10 * time.Millisecond):
	}
	close(exit)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not drain")
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.connectionTasks != 0 || len(a.liveMediaReaders) != 0 || len(a.liveLists.entries) != 0 || len(a.liveLists.queue) != 0 || len(a.liveLists.running) != 0 {
		t.Fatal("shutdown retained task, lease or cache")
	}
}

func TestLiveBackgroundFailureTTLAndCacheBound(t *testing.T) {
	f := newLiveAppsFixture(t)
	var calls atomic.Int32
	f.a.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		calls.Add(1)
		return nil, errors.New("synthetic failure")
	}
	for range 5 {
		liveAppsRequireCode(t, f.request("GET", "apps", "category=apps", ""), 502, "live_read_failed")
	}
	if calls.Load() != 1 {
		t.Fatal("failed tasks recreated by polling", calls.Load())
	}
	f.a.mu.RLock()
	for _, task := range f.a.liveLists.entries {
		if time.Until(task.until) > liveListFailureTTL {
			t.Fatal("failure TTL too long")
		}
	}
	f.a.mu.RUnlock()
	liveBackgroundExpire(f.a)
	liveAppsRequireCode(t, f.request("GET", "apps", "category=apps", ""), 502, "live_read_failed")
	if calls.Load() != 2 {
		t.Fatal("failure TTL did not permit retry")
	}
	liveBackgroundExpire(f.a)
	f.a.cmdRunner = f.run
	for i := range 40 {
		liveAppsReadPage(t, f.request("GET", "list", "category=apps&app=org.a&path="+fmt.Sprint(i), ""))
		f.a.mu.RLock()
		size := len(f.a.liveLists.entries)
		f.a.mu.RUnlock()
		if size > 32 {
			t.Fatal("unbounded cache", size)
		}
	}
	before := len(f.calls)
	liveBackgroundExpire(f.a)
	liveAppsReadPage(t, f.request("GET", "list", "category=apps&app=org.a&path=39", ""))
	if len(f.calls) != before+1 {
		t.Fatal("expired files cached forever")
	}
}

func TestLiveBackgroundDeviceIdentity(t *testing.T) {
	for _, op := range []string{"apps", "list"} {
		for _, change := range []string{"offline", "generation", "transport", "unknown"} {
			t.Run(op+"/"+change, func(t *testing.T) {
				f := newLiveAppsFixture(t)
				q := url.Values{"category": {"apps"}}
				if op == "list" {
					q.Set("app", "org.a")
				}
				token := liveBackgroundLoading(t, liveBackgroundRequest(f.a, f.id, op, q), f.id, "apps", q.Get("app"), "")
				q.Set("prepare", token)
				if w := f.request("GET", op, q.Encode(), ""); w.Code != 200 {
					t.Fatal(w.Code, w.Body)
				}
				f.a.mu.Lock()
				switch change {
				case "offline":
					f.a.devices[f.id].IsOnline = false
				case "generation":
					f.a.invalidateLiveMediaUnsafe(f.id)
				case "transport":
					f.a.devices[f.id].Connection = "network"
				case "unknown":
					f.a.devices[f.id].PresenceUnknown = true
				}
				f.a.mu.Unlock()
				if w := liveBackgroundRequest(f.a, f.id, op, q); w.Code != 409 {
					t.Fatal("stale generation delivered", w.Code, w.Body)
				}
				if len(f.calls) != 1 {
					t.Fatal("poll enumerated stale device")
				}
			})
		}
	}
}

func TestLiveBackgroundMediaCacheStillEight(t *testing.T) {
	a, _, _ := liveMediaFixture(t)
	for i := range 10 {
		id := fmt.Sprintf("%040x", i+100)
		a.mu.Lock()
		a.devices[id] = &device{UDID: id, IsOnline: true, Connection: "usb"}
		a.configs[id] = a.defaultBackupConfig(id, "synthetic")
		a.configs[id].RegistrationState = registrationRegistered
		a.mu.Unlock()
		if w := liveMediaRequest(a, id, "list", "", ""); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		a.mu.RLock()
		size := len(a.liveMediaSnapshots)
		a.mu.RUnlock()
		if size > 8 {
			t.Fatal("media snapshot cap exceeded", size)
		}
	}
	liveBackgroundExpire(a)
	a.mu.Lock()
	a.pruneLiveListsUnsafe(a.liveLists, time.Now())
	if len(a.liveMediaSnapshots) != 0 || len(a.liveLists.entries) != 0 {
		t.Error("expired caches retained")
	}
	a.mu.Unlock()
}
