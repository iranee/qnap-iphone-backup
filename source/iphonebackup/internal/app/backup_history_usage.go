package app

import (
	"context"
	"log"
	"time"

	"iphonebackup/internal/backupstore"
)

// Statistics retry sooner than the catalog changes only after a failure.
const historyUsageRetry = time.Minute

type historyUsageEntry struct {
	usage    backupstore.Usage
	ready    bool
	running  bool
	failedAt time.Time
	cancel   context.CancelFunc
	done     chan struct{}
}

// historyUsage returns the de-duplicated storage statistics for a catalog
// revision, or starts computing them. State is ready, computing or unavailable.
func (app *application) historyUsage(storeID string, s *backupstore.Store, c backupstore.Catalog) (backupstore.Usage, string) {
	service := app.historyService()
	service.mu.Lock()
	defer service.mu.Unlock()
	entry := service.usage[storeID]
	if entry == nil {
		entry = &historyUsageEntry{}
		service.usage[storeID] = entry
	}
	if entry.ready && entry.usage.Revision == c.Revision {
		return entry.usage, "ready"
	}
	if entry.running {
		return backupstore.Usage{}, "computing"
	}
	if service.closed || app.rootCtx.Err() != nil {
		return backupstore.Usage{}, "unavailable"
	}
	if !entry.failedAt.IsZero() && app.nowTime().Sub(entry.failedAt) < historyUsageRetry {
		return backupstore.Usage{}, "unavailable"
	}
	ctx, cancel := context.WithTimeout(app.rootCtx, historyIOTimeout)
	entry.running, entry.cancel, entry.done = true, cancel, make(chan struct{})
	go func() {
		defer cancel()
		defer close(entry.done)
		usage, err := s.Usage(ctx)
		service.mu.Lock()
		defer service.mu.Unlock()
		entry.running, entry.cancel = false, nil
		if err != nil {
			entry.failedAt = app.nowTime()
			if ctx.Err() == nil {
				log.Printf("历史备份占用统计失败：%s %v", storeID, err)
			}
			return
		}
		entry.usage, entry.ready, entry.failedAt = usage, true, time.Time{}
	}()
	return backupstore.Usage{}, "computing"
}

func historyUsageState(states ...string) string {
	state := "ready"
	for _, s := range states {
		switch {
		case s == "computing":
			return "computing"
		case s == "unavailable":
			state = "unavailable"
		}
	}
	return state
}
