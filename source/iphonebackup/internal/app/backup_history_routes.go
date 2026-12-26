package app

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

type historyPreviewToken struct {
	UDID     string
	Previous backupstore.Policy
	Preview  historyPolicyPreview
	Expires  time.Time
}
type historyReviewRun struct {
	ID     string            `json:"id"`
	Result backupCheckResult `json:"result"`
	Saved  bool              `json:"saved"`
	cancel context.CancelFunc
	done   chan struct{}
}

const (
	historyMediaRunning = 4
	historyMediaWaiting = 32
)

type historyMediaRun struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type historyService struct {
	closed      bool
	mu          sync.Mutex
	previews    map[string]historyPreviewToken
	pinPreviews map[string]historyPinPreview
	exports     map[string]*backupExport
	reviews     map[string]*historyReviewRun
	policies    map[string]*historyPolicyRun
	exportSlot  chan struct{}
	fileSlot    chan struct{}
	fileCancel  context.CancelFunc
	fileDone    chan struct{}
	mediaSlot   chan struct{}
	mediaRuns   map[*historyMediaRun]struct{}
	albumJobs   map[historyAlbumKey]*historyAlbumJob
	albumSlot   chan struct{} // Shared by album and Apps background scans.
	appsJobs    map[historyAppsKey]*historyAppsJob
	usage       map[string]*historyUsageEntry
}

func (app *application) historyService() *historyService {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.historyHTTP == nil {
		app.historyHTTP = &historyService{previews: map[string]historyPreviewToken{}, pinPreviews: map[string]historyPinPreview{}, exports: map[string]*backupExport{}, reviews: map[string]*historyReviewRun{}, exportSlot: make(chan struct{}, 1), fileSlot: make(chan struct{}, 1)}
		app.historyHTTP.policies = make(map[string]*historyPolicyRun)
		app.historyHTTP.mediaSlot = make(chan struct{}, historyMediaRunning)
		app.historyHTTP.mediaRuns = make(map[*historyMediaRun]struct{})
		app.historyHTTP.albumJobs = make(map[historyAlbumKey]*historyAlbumJob)
		app.historyHTTP.appsJobs = make(map[historyAppsKey]*historyAppsJob)
		app.historyHTTP.albumSlot = make(chan struct{}, historyAlbumRunning)
		app.historyHTTP.usage = make(map[string]*historyUsageEntry)
	}
	return app.historyHTTP
}

type historyPointView struct {
	JobID                  string            `json:"job_id"`
	ID                     string            `json:"id"`
	StoreID                string            `json:"store_id"`
	UDID                   string            `json:"udid"`
	Revision               uint64            `json:"revision"`
	CompletedAt            time.Time         `json:"completed_at"`
	CommittedAt            time.Time         `json:"committed_at"`
	CompletionUnknown      bool              `json:"completion_unknown"`
	Day                    string            `json:"day"`
	Timezone               string            `json:"timezone"`
	State                  string            `json:"state"`
	Encryption             string            `json:"encryption"`
	GenerationID           string            `json:"generation_id"`
	Check                  backupstore.Check `json:"check"`
	Review                 backupstore.Check `json:"review"`
	ReviewAttempt          backupstore.Check `json:"review_attempt"`
	Pinned                 bool              `json:"pinned"`
	Manual                 bool              `json:"manual"`
	Baseline               bool              `json:"baseline"`
	Reason                 string            `json:"reason"`
	InUse                  bool              `json:"in_use"`
	Bytes                  int64             `json:"bytes"`
	BytesKnown             bool              `json:"bytes_known"`
	AllocatedBytes         int64             `json:"allocated_bytes"`
	AddedBytes             int64             `json:"added_bytes"`
	ExclusiveBytes         int64             `json:"exclusive_bytes"`
	UsageKnown             bool              `json:"usage_known"`
	CanDelete              bool              `json:"can_delete"`
	DeleteBlockReason      string            `json:"delete_block_reason,omitempty"`
	CanPin                 bool              `json:"can_pin"`
	CanCheck               bool              `json:"can_check"`
	CheckScope             string            `json:"check_scope"`
	CheckUnavailableReason string            `json:"check_unavailable_reason,omitempty"`
	ReviewSaveFailed       bool              `json:"review_save_failed,omitempty"`
	CanExport              bool              `json:"can_export"`
}

func pointView(p backupstore.Point, c backupstore.Catalog, busy bool, reason string) historyPointView {
	v := historyPointView{JobID: p.JobID, ID: p.ID, StoreID: p.StoreID, UDID: p.UDID, Revision: c.Revision, CompletedAt: p.CompletedAt, CommittedAt: p.CommittedAt, CompletionUnknown: p.CompletionUnknown, Day: p.Day, Timezone: p.Timezone, State: p.State, Encryption: p.Generation.Kind, GenerationID: p.Generation.ID, Check: p.Check, Review: p.Review, ReviewAttempt: p.ReviewAttempt, Pinned: p.Pinned, Manual: p.Manual, Baseline: c.Baselines[p.Generation.ID] == p.ID, Reason: reason, InUse: busy, Bytes: p.Bytes, BytesKnown: p.BytesKnown, CanDelete: !busy, CanPin: true, CanCheck: !busy, CanExport: true, CheckScope: "manifest"}
	// 加密版本保存了备份密码才能解密清单；没有密码时只保留备份完成时的快速检查。
	if p.Generation.Kind != "unencrypted" && (p.Generation.Kind != "encrypted" || p.Generation.CredentialRef == "") {
		v.CanCheck = false
		v.CheckUnavailableReason = "encryption_unknown"
		if p.Generation.Kind == "encrypted" {
			v.CheckUnavailableReason = "encrypted_manifest"
		}
	}
	if busy && v.CheckUnavailableReason == "" {
		v.CheckUnavailableReason = "busy"
	}
	return v
}

// 最新版本是下次增量备份的基础，删掉后只能整份重备，所以不提供删除。
func blockLatestPointDelete(v *historyPointView, st historyDeviceState) {
	if st.Phase == "active" && st.LatestPoint == v.ID && st.LatestStore == v.StoreID {
		v.CanDelete = false
		v.DeleteBlockReason = "latest"
	}
}
func (app *application) overlayHistoryReview(v *historyPointView) {
	service := app.historyService()
	service.mu.Lock()
	defer service.mu.Unlock()
	if run := service.reviews[v.ID]; run != nil && run.Result.State != "running" && !run.Saved {
		v.ReviewAttempt = historyCheckEvidence(run.Result)
		v.ReviewSaveFailed = true
	}
}
func (app *application) historyLocations(udid string) []historyLocation {
	if app.backupStorage == nil {
		return nil
	}
	m := app.backupStorage
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []historyLocation
	for _, loc := range m.locations.Stores {
		if udid == "" || loc.UDID == udid {
			out = append(out, loc)
		}
	}
	return out
}
func (app *application) findHistoryPoint(id, udid string) (*backupstore.Store, backupstore.Catalog, backupstore.Point, error) {
	if !backupstore.ValidID(id) {
		return nil, backupstore.Catalog{}, backupstore.Point{}, os.ErrNotExist
	}
	unavailable := false
	for _, loc := range app.historyLocations(udid) {
		s, e := app.backupStorage.store(loc.ID)
		if e != nil {
			unavailable = true
			continue
		}
		c, e := s.Snapshot()
		if e != nil {
			unavailable = true
			continue
		}
		if p, ok := c.Points[id]; ok {
			_, e = s.InUse(id)
			return s, c, p, e
		}
	}
	if unavailable {
		return nil, backupstore.Catalog{}, backupstore.Point{}, backupstore.ErrUncertain
	}
	return nil, backupstore.Catalog{}, backupstore.Point{}, os.ErrNotExist
}
func historyError(w http.ResponseWriter, err error) {
	if status, code, ok := historyAdmissionHTTPStatus(err); ok {
		payload := operationErrorPayload(w, err, i18n.HistoryUnavailable)
		payload["error_code"] = code
		writeJSON(w, status, payload)
		return
	}
	if status, code, ok := historySealingHTTPStatus(err); ok {
		payload := operationErrorPayload(w, err, code)
		// 契约 5.1：code 是带 api. 前缀的长码，error_code 是不带前缀的短码，与准入类错误的形状一致。
		payload["error_code"] = strings.TrimPrefix(code, "api.")
		writeJSON(w, status, payload)
		return
	}
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, errDeviceNotFound):
		writeError(w, 404, i18n.NotFound)
	case errors.Is(err, backupstore.ErrInvalid):
		writeError(w, 400, i18n.InvalidJSON)
	case errors.Is(err, backupstore.ErrConflict):
		writeError(w, 409, i18n.HistoryConflict)
	case errors.Is(err, backupstore.ErrBusy), errors.Is(err, errDeviceBusy):
		writeError(w, 409, i18n.Busy)
	default:
		code := historyPolicyErrorCode(err, i18n.HistoryUnavailable)
		status := http.StatusServiceUnavailable
		if code == i18n.HistoryCapacity {
			status = http.StatusInsufficientStorage
		}
		writeError(w, status, code)
	}
}
func historyBody(w http.ResponseWriter, r *http.Request, target any) bool {
	if !csrfOK(r) {
		writeError(w, 403, i18n.CSRFRequired)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if decodeRequestJSON(r, target) != nil {
		writeError(w, 400, i18n.InvalidJSON)
		return false
	}
	return true
}
func (app *application) handleBackupHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/backup-history/"), "/")
	if len(parts) > 3 || !udidPattern.MatchString(parts[0]) {
		writeError(w, 404, i18n.NotFound)
		return
	}
	udid := parts[0]
	if len(parts) == 3 {
		if parts[1] != "sealing" || !backupstore.ValidID(parts[2]) {
			writeError(w, 404, i18n.NotFound)
			return
		}
		app.handleHistorySealingDiscard(w, r, udid, parts[2])
		return
	}
	if len(parts) == 2 {
		switch parts[1] {
		case "sealing-pause":
			app.handleHistorySealingPause(w, r, udid)
			return
		case "sealing-retry":
			app.handleHistorySealingRetry(w, r, udid)
			return
		default:
			app.handleHistoryPolicy(w, r, udid, parts[1])
			return
		}
	}
	if r.Method != http.MethodGet {
		writeError(w, 405, i18n.MethodNotAllowed)
		return
	}
	// 协调器的快照要在拿 app.mu 之前取，持 app.mu 时不能再进 sealingController()。
	sealingOp := app.sealingOperationSnapshot(udid)
	app.mu.RLock()
	cfg := cloneBackupConfig(app.configs[udid])
	sealingBusy := app.sealingInProgress[udid]
	busy := app.backupInProgress[udid] || sealingBusy || app.checkInProgress[udid]
	removed := app.isDeviceRemovedUnsafe(udid)
	app.mu.RUnlock()
	locations := app.historyLocations(udid)
	if cfg == nil && len(locations) == 0 {
		writeError(w, 404, i18n.NotFound)
		return
	}
	policy := backupstore.Policy{Count: 3}
	if cfg != nil {
		policy, _ = cfg.History.Normalize()
	}
	st := historyDeviceState{}
	if app.backupStorage != nil {
		var e error
		st, e = app.backupStorage.deviceState(udid)
		if e != nil {
			historyError(w, e)
			return
		}
	}
	generation := ""
	if reg, e := app.generationRegistry().load(udid); e == nil {
		generation = reg.Current
	}
	points := []historyPointView{}
	unavailable := []string{}
	var bytes, allocated int64
	allKnown := true
	usageStates := []string{}
	for _, loc := range locations {
		s, e := app.backupStorage.store(loc.ID)
		if e != nil {
			unavailable = append(unavailable, loc.ID)
			allKnown = false
			usageStates = append(usageStates, "unavailable")
			continue
		}
		plan, e := s.PlanGC(backupstore.RetentionRequest{Policy: backupstore.Policy{Enabled: policy.Enabled && st.Phase == "active", Count: policy.Count}, EpochID: st.EpochID, GenerationID: generation, Now: app.nowTime()})
		if e != nil {
			unavailable = append(unavailable, loc.ID)
			allKnown = false
			usageStates = append(usageStates, "unavailable")
			continue
		}
		c, e := s.Snapshot()
		if e != nil {
			unavailable = append(unavailable, loc.ID)
			usageStates = append(usageStates, "unavailable")
			continue
		}
		usage, usageState := app.historyUsage(loc.ID, s, c)
		usageStates = append(usageStates, usageState)
		allocated += usage.TotalBytes
		for _, p := range c.Points {
			used, e := s.InUse(p.ID)
			if e != nil {
				continue
			}
			v := pointView(p, c, used, plan.Retain[p.ID])
			if pu, ok := usage.Points[p.ID]; ok && usageState == "ready" {
				v.AllocatedBytes, v.AddedBytes, v.ExclusiveBytes, v.UsageKnown = pu.AllocatedBytes, pu.AddedBytes, pu.ExclusiveBytes, true
			}
			v.CanDelete = v.CanDelete && !busy
			blockLatestPointDelete(&v, st)
			v.CanPin = !busy
			v.CanCheck = v.CanCheck && !busy
			if busy && v.CheckUnavailableReason == "" {
				v.CheckUnavailableReason = "busy"
			}
			app.overlayHistoryReview(&v)
			points = append(points, v)
			bytes += p.Bytes
			allKnown = allKnown && p.BytesKnown
		}
	}
	sort.Slice(points, func(i, j int) bool {
		left, right := points[i].CompletedAt, points[j].CompletedAt
		if points[i].CompletionUnknown {
			left = points[i].CommittedAt
		}
		if points[j].CompletionUnknown {
			right = points[j].CommittedAt
		}
		if left.Equal(right) {
			return points[i].ID > points[j].ID
		}
		return left.After(right)
	})
	offset := 0
	if value := r.URL.Query().Get("offset"); value != "" {
		var e error
		offset, e = strconv.Atoi(value)
		if e != nil || offset < 0 || offset > len(points) {
			writeError(w, 400, i18n.InvalidCursor)
			return
		}
	}
	total := len(points)
	end := min(offset+100, total)
	next := 0
	if end < total {
		next = end
	}
	pending := cfg != nil && cfg.HistoryPolicyPending
	// 整理保存进行中时来源展示只看内存状态，避免 GET 被库的操作锁卡住。
	currentSource, _ := app.historyCurrentSourceNonBlocking(r.Context(), udid, cfg, st)
	canPauseSealing := sealingOp != nil && sealingOp.CanPause && !removed
	canRetrySealing := sealingOp != nil && sealingOp.CanRetry && !busy && !removed
	discardableWorkID := ""
	if sealingOp != nil && sealingOp.CanDiscard && !busy && !removed {
		discardableWorkID = sealingOp.WorkID
	}
	if sealingOp != nil {
		// 快照是副本，这里把对象里的三个 can_* 修正成与顶层字段、/api/status 一致的口径。
		sealingOp.CanPause, sealingOp.CanRetry, sealingOp.CanDiscard = canPauseSealing, canRetrySealing, discardableWorkID != ""
	}
	// 本地一向允许设备忙时改保留数量，这里只在有待整理工作时收紧，与保存入口的准入判断一致。
	canEditPolicy := !removed && sealingOp == nil && !sealingBusy
	resp := map[string]any{"udid": udid, "policy": policy, "policy_operation": app.historyPolicyStatus(udid, cfg), "phase": st.Phase, "points": points[offset:end], "total": total, "next_offset": next, "unavailable_stores": unavailable, "busy": busy, "can_retry_policy": pending && !busy && !removed, "can_edit_policy": canEditPolicy, "logical_bytes": bytes, "bytes_known": allKnown, "allocated_bytes": allocated, "usage_state": historyUsageState(usageStates...), "legacy_bytes": st.LegacyBytes, "current_source": currentSource, "storage": app.historyStorageStatus(cfg), "can_pause_sealing": canPauseSealing, "can_retry_sealing": canRetrySealing}
	if sealingOp != nil {
		resp["sealing_operation"] = sealingOp
	}
	if discardableWorkID != "" {
		resp["discardable_work_id"] = discardableWorkID
	}
	writeJSON(w, 200, resp)
}

func (app *application) handleHistorySealingPause(w http.ResponseWriter, r *http.Request, udid string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	var req struct {
		AttemptID string `json:"attempt_id"`
	}
	if !historyBody(w, r, &req) {
		return
	}
	op, err := app.requestSealingPause(udid, req.AttemptID)
	if err != nil {
		historyError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"operation": op})
}

func (app *application) handleHistorySealingRetry(w http.ResponseWriter, r *http.Request, udid string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	var req struct {
		WorkID string `json:"work_id"`
	}
	if !historyBody(w, r, &req) {
		return
	}
	op, err := app.requestSealingRetry(udid, req.WorkID)
	if err != nil {
		historyError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"operation": op})
}

func (app *application) handleHistorySealingDiscard(w http.ResponseWriter, r *http.Request, udid, workID string) {
	if r.Method != http.MethodDelete {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	var req struct {
		Confirm string `json:"confirm"`
	}
	if !historyBody(w, r, &req) {
		return
	}
	if req.Confirm != workID {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	op, err := app.startSealingDiscard(udid, workID)
	if err != nil {
		historyError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"operation": op})
}
func (app *application) handleHistoryPolicy(w http.ResponseWriter, r *http.Request, udid, action string) {
	if action != "policy-preview" && action != "policy" && action != "policy-retry" {
		writeError(w, 404, i18n.NotFound)
		return
	}
	expected := http.MethodPost
	if action == "policy" {
		expected = http.MethodPut
	}
	if r.Method != expected {
		writeError(w, 405, i18n.MethodNotAllowed)
		return
	}
	if action == "policy-retry" {
		var request struct{}
		if !historyBody(w, r, &request) {
			return
		}
		app.mu.RLock()
		cfg := cloneBackupConfig(app.configs[udid])
		app.mu.RUnlock()
		if cfg == nil {
			historyError(w, errDeviceNotFound)
			return
		}
		if !cfg.HistoryPolicyPending {
			historyError(w, backupstore.ErrConflict)
			return
		}
		// 只拦确认有待整理保存的情况。存储故障仍交给后台任务在设备独占下恢复。
		if err := app.sealingPendingWorkAdmission(r.Context(), udid); err != nil {
			historyError(w, err)
			return
		}
		operation, err := app.startHistoryPolicy(r.Context(), udid, cfg.History, nil)
		if err != nil {
			historyError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"policy": cfg.History, "operation": operation})
		return
	}
	var request struct {
		Policy backupstore.Policy `json:"policy"`
		Token  string             `json:"token"`
	}
	if !historyBody(w, r, &request) {
		return
	}
	policy, e := request.Policy.Normalize()
	if e != nil || request.Policy.Count < 1 {
		historyError(w, backupstore.ErrInvalid)
		return
	}
	service := app.historyService()
	app.mu.RLock()
	cfg := cloneBackupConfig(app.configs[udid])
	app.mu.RUnlock()
	if cfg == nil {
		historyError(w, errDeviceNotFound)
		return
	}
	previous, _ := cfg.History.Normalize()
	if action == "policy-preview" {
		if e := app.checkDeviceSealingAdmission(r.Context(), udid, false, !policy.Enabled); e != nil {
			historyError(w, e)
			return
		}
		preview, e := app.previewHistoryPolicy(r.Context(), udid, policy)
		if e != nil {
			historyError(w, e)
			return
		}
		token, e := backupstore.NewID()
		if e != nil {
			historyError(w, e)
			return
		}
		now := time.Now()
		service.mu.Lock()
		for k, p := range service.previews {
			if !p.Expires.After(now) {
				delete(service.previews, k)
			}
		}
		if len(service.previews) >= 64 {
			service.mu.Unlock()
			historyError(w, backupstore.ErrBusy)
			return
		}
		service.previews[token] = historyPreviewToken{udid, previous, preview, now.Add(10 * time.Minute)}
		service.mu.Unlock()
		count := 0
		for _, p := range preview.Stores {
			count += len(p.Delete)
		}
		writeJSON(w, 200, map[string]any{"token": token, "preview": preview, "affected_count": count})
		return
	}
	// 保存前先确认没有待整理保存的备份。存储故障不在这里拦，开关切换由后台任务恢复后再做。
	if e = app.sealingPendingWorkAdmission(r.Context(), udid); e != nil {
		historyError(w, e)
		return
	}
	service.mu.Lock()
	delete(service.previews, request.Token)
	service.mu.Unlock()
	if policy.Enabled == previous.Enabled {
		if e = app.saveHistoryPolicy(udid, policy, false); e != nil {
			historyError(w, e)
			return
		}
		writeJSON(w, 200, map[string]any{"policy": policy, "operation": historyPolicyRun{State: "succeeded", SettingsSaved: true, CleanupState: "not_needed"}})
		return
	}
	if app.historyPolicyRunning(udid) {
		historyError(w, errDeviceBusy)
		return
	}
	if e = app.saveHistoryPolicy(udid, policy, true); e != nil {
		historyError(w, e)
		return
	}
	operation, e := app.startHistoryPolicy(r.Context(), udid, policy, nil)
	if errors.Is(e, errDeviceBusy) || errors.Is(e, backupstore.ErrBusy) {
		// 设备正在备份时只保存开关，下次备份开始前切换。
		writeJSON(w, 200, map[string]any{"policy": policy, "operation": historyPolicyRun{State: "pending", SettingsSaved: true, CleanupState: "pending"}})
		return
	}
	if e != nil {
		historyError(w, e)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"policy": policy, "operation": operation})
}
func (app *application) acquireHistoryMutation(udid string) (func(), error) {
	app.mu.Lock()
	if app.backupInProgress[udid] || app.sealingInProgress[udid] || app.checkInProgress[udid] || app.deviceRemovalPending[udid] {
		app.mu.Unlock()
		return nil, errDeviceBusy
	}
	app.backupInProgress[udid] = true
	root := app.paths.BackupsRoot
	if cfg := app.configs[udid]; cfg != nil && cfg.BackupDirectory != "" {
		root = cfg.BackupDirectory
	}
	app.mu.Unlock()
	app.beginBackupIndexWrite(udid, root, true)
	return func() {
		manager := app.lockBackupIndexFinish()
		app.mu.Lock()
		delete(app.backupInProgress, udid)
		delete(app.historyReviewInProgress, udid)
		app.mu.Unlock()
		var lease *backupIndexWrite
		if manager != nil {
			lease = manager.releaseWriteUnsafe(udid)
			manager.mu.Unlock()
		}
		app.afterBackupIndexWrite(manager, lease, false)
		app.broadcastStatus()
	}, nil
}

var historyFileCategories = []string{"all", "photos", "videos", "audio", "documents", "databases", "app-data", "other"}

type historyFileEntry struct {
	FileID       string `json:"file_id"`
	Domain       string `json:"domain"`
	RelativePath string `json:"relative_path"`
	Flags        int    `json:"flags"`
	Category     string `json:"category"`
}

func historyFileCategory(domain, filename string) string {
	switch strings.ToLower(path.Ext(filename)) {
	case ".jpg", ".jpeg", ".png", ".heic", ".heif", ".gif", ".webp", ".tif", ".tiff", ".dng":
		return "photos"
	case ".mov", ".mp4", ".m4v", ".avi", ".3gp":
		return "videos"
	case ".mp3", ".m4a", ".aac", ".wav", ".aiff", ".caf", ".flac":
		return "audio"
	case ".pdf", ".txt", ".rtf", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".pages", ".numbers", ".key", ".epub":
		return "documents"
	case ".db", ".sqlite", ".sqlite3", ".sqlitedb":
		return "databases"
	}
	if strings.HasPrefix(domain, "AppDomain") {
		return "app-data"
	}
	return "other"
}

// acquireFile registers both running and queued requests before dropping the lock.
// Waiters hold no source lease; shutdown cancels and joins them just like readers.
func (service *historyService) acquireFile(ctx context.Context, cancel context.CancelFunc, inline bool) (func(), error) {
	service.mu.Lock()
	if service.closed || ctx.Err() != nil {
		service.mu.Unlock()
		return nil, context.Canceled
	}
	if !inline {
		select {
		case service.fileSlot <- struct{}{}:
		default:
			service.mu.Unlock()
			return nil, backupstore.ErrBusy
		}
		done := make(chan struct{})
		service.fileCancel, service.fileDone = cancel, done
		service.mu.Unlock()
		return func() {
			service.mu.Lock()
			defer service.mu.Unlock()
			service.fileCancel, service.fileDone = nil, nil
			<-service.fileSlot
			close(done)
		}, nil
	}
	if len(service.mediaRuns) >= historyMediaRunning+historyMediaWaiting {
		service.mu.Unlock()
		return nil, backupstore.ErrBusy
	}
	run := &historyMediaRun{cancel: cancel, done: make(chan struct{})}
	service.mediaRuns[run] = struct{}{}
	acquired := false
	select {
	case service.mediaSlot <- struct{}{}:
		acquired = true
	default:
	}
	service.mu.Unlock()
	release := func() {
		service.mu.Lock()
		defer service.mu.Unlock()
		if acquired {
			<-service.mediaSlot
		}
		delete(service.mediaRuns, run)
		close(run.done)
	}
	if !acquired {
		select {
		case service.mediaSlot <- struct{}{}:
			acquired = true
		case <-ctx.Done():
		}
	}
	// Cancellation may race a free slot: never start a canceled queued scan.
	if err := ctx.Err(); err != nil {
		return release, err
	}
	return release, nil
}

// Only sniff a bounded prefix, never decode or buffer the original media.
// ISO BMFF still-image brands (HEIC/AVIF) are deliberately not video brands.
func historyMediaType(filename string, header []byte) string {
	ext := strings.ToLower(path.Ext(filename))
	var expected string
	switch ext {
	case ".jpg", ".jpeg":
		expected = "image/jpeg"
	case ".png":
		expected = "image/png"
	case ".gif":
		expected = "image/gif"
	case ".webp":
		expected = "image/webp"
	case ".heic", ".heif":
		if len(header) < 16 || string(header[4:8]) != "ftyp" {
			return ""
		}
		size := binary.BigEndian.Uint32(header[:4])
		if size < 16 || size%4 != 0 || uint64(size) > uint64(len(header)) {
			return ""
		}
		hevc := func(brand string) bool {
			return brand == "heic" || brand == "heix" || brand == "hevc" || brand == "hevx"
		}
		major := string(header[8:12])
		if hevc(major) {
			return "image/heic"
		}
		if major != "mif1" && major != "msf1" {
			return ""
		}
		for offset := 16; offset < int(size); offset += 4 {
			if hevc(string(header[offset : offset+4])) {
				return "image/heic"
			}
		}
		return ""
	case ".mp4", ".mov":
		if len(header) < 16 || string(header[4:8]) != "ftyp" {
			return ""
		}
		size := binary.BigEndian.Uint32(header[:4])
		if size < 16 || size%4 != 0 || uint64(size) > uint64(len(header)) {
			return ""
		}
		brand := string(header[8:12])
		if ext == ".mov" {
			if brand == "qt  " {
				return "video/quicktime"
			}
			return ""
		}
		switch brand {
		case "isom", "iso2", "iso3", "iso4", "iso5", "iso6", "mp41", "mp42", "avc1", "M4V ", "M4VH", "M4VP", "MSNV":
			return "video/mp4"
		}
		return ""
	default:
		return ""
	}
	if http.DetectContentType(header) == expected {
		return expected
	}
	return ""
}

func (app *application) handleCurrentBackupFiles(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/backup-current/files":
		app.handleHistoryFiles(w, r, "", false)
	case "/api/backup-current/file":
		app.handleHistoryFiles(w, r, "", true)
	case "/api/backup-current/folder":
		app.handleHistoryFiles(w, r, "", false)
	default:
		writeError(w, http.StatusNotFound, i18n.NotFound)
	}
}

func (app *application) handleHistoryFiles(w http.ResponseWriter, r *http.Request, pointID string, download bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodGet && (r.Method != http.MethodPost || !r.URL.Query().Has("cache")) {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	folder := strings.HasSuffix(r.URL.Path, "/folder")
	allowed := map[string]bool{"udid": true, "revision": true}
	if folder {
		allowed["app"], allowed["dir"] = true, true
	} else if download {
		allowed["file_id"], allowed["inline"], allowed["cache"], allowed["thumb"] = true, true, true, true
	} else {
		allowed["category"], allowed["q"], allowed["offset"] = true, true, true
		allowed["scope"], allowed["app"], allowed["dir"] = true, true, true
		allowed["cursor"] = true
	}
	for key, values := range query {
		if !allowed[key] || len(values) != 1 {
			err = backupstore.ErrInvalid
		}
	}
	_, cache := query["cache"]
	if r.Method == http.MethodPost && !cache {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	_, inline := query["inline"]
	if cache && (query.Get("cache") != "1" || !download || !inline) {
		err = backupstore.ErrInvalid
	}
	if inline && query.Get("inline") != "1" {
		err = backupstore.ErrInvalid
	}
	_, thumb := query["thumb"]
	if thumb && (query.Get("thumb") != "1" || !download || !inline || cache) {
		err = backupstore.ErrInvalid
	}
	udid, revision, fileID := query.Get("udid"), query.Get("revision"), query.Get("file_id")
	if err != nil || !udidPattern.MatchString(udid) || revision != "" && (len(revision) != 64 || strings.Trim(revision, "0123456789abcdef") != "") || download && (revision == "" || !backupFileIDPattern.MatchString(fileID) || fileID != strings.ToLower(fileID)) {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	if folder && (revision == "" || !validLiveAppID(query.Get("app")) || !validHistoryAppDir(query.Get("dir"))) {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	if folder && len(r.Header.Values("Range")) != 0 {
		w.Header().Set("Accept-Ranges", "none")
		writeError(w, http.StatusRequestedRangeNotSatisfiable, i18n.HistoryExportNoResume)
		return
	}
	category, search, offset := query.Get("category"), query.Get("q"), 0
	if category == "" {
		category = "all"
	}
	counts := make(map[string]int, len(historyFileCategories))
	for _, name := range historyFileCategories {
		counts[name] = 0
	}
	if _, ok := counts[category]; !ok || len(search) > 1024 || !utf8.ValidString(search) {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	// 相册只看相机胶卷原件；应用只看各自的 Documents 文件夹。旧的八个分类保持原样。
	scope, appID, dir := query.Get("scope"), query.Get("app"), query.Get("dir")
	if folder {
		scope = "apps"
	}
	_, hasApp := query["app"]
	_, hasDir := query["dir"]
	if hasApp && dir == "" {
		dir = historyAppDocuments
	}
	if scope != "" && scope != "album" && scope != "apps" || (hasApp || hasDir) && scope != "apps" || hasDir && !hasApp ||
		scope == "apps" && category != "all" || hasApp && (!validLiveAppID(appID) || !validHistoryAppDir(dir)) {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return
	}
	if value := query.Get("offset"); value != "" {
		offset, err = strconv.Atoi(value)
		if err != nil || offset < 0 || offset > 1000000000 {
			writeError(w, http.StatusBadRequest, i18n.InvalidCursor)
			return
		}
	}
	cursor := query.Get("cursor")
	if query.Has("cursor") && scope != "album" || scope == "album" && (cursor != "" && !validHistoryFileID(cursor) || offset > 0 && (cursor == "" || revision == "") || cursor != "" && revision == "") {
		writeError(w, http.StatusBadRequest, i18n.InvalidCursor)
		return
	}
	var point backupstore.Point
	var store *backupstore.Store
	if pointID != "" {
		store, _, point, err = app.findHistoryPoint(pointID, udid)
		if err != nil {
			historyError(w, err)
			return
		}
		if point.State != "normal" || point.Generation.Kind != "unencrypted" {
			code := i18n.HistoryUnavailable
			if point.Generation.Kind == "encrypted" {
				code = i18n.BackupIndexEncrypted
			}
			writeError(w, http.StatusConflict, code)
			return
		}
	}
	if scope == "album" && !download && !folder {
		app.handleHistoryAlbum(w, r, point, udid, category, search, cursor, revision, offset)
		return
	}
	if scope == "apps" && !download && !folder {
		app.handleHistoryApps(w, r, point, udid, appID, dir, search, revision, offset)
		return
	}
	lifetime, end := context.WithCancel(r.Context())
	defer end()
	stop := context.AfterFunc(app.rootCtx, end)
	defer stop()
	ctx, cancel := context.WithTimeout(lifetime, 90*time.Second)
	defer cancel()
	release, err := app.historyService().acquireFile(ctx, end, inline)
	if release != nil {
		defer release()
	}
	if err != nil {
		historyError(w, err)
		return
	}
	var root *os.Root
	var src backupIndexSource
	if store != nil {
		lease, leaseErr := store.Acquire(point.ID)
		if leaseErr != nil {
			historyError(w, leaseErr)
			return
		}
		defer lease.Close()
		root = lease.Root
		info, statErr := root.Stat(".")
		if statErr != nil {
			historyError(w, statErr)
			return
		}
		src = backupIndexSource{UDID: udid, Directory: lease.Directory, Identity: indexDigest(filepath.Dir(lease.Directory) + "\x00" + indexFileIdentity(info))}
	} else {
		releaseRead, readErr := app.acquireCurrentBackupRead(udid, end)
		if readErr != nil {
			historyError(w, readErr)
			return
		}
		defer releaseRead()
		app.mu.RLock()
		cfg, known := app.configs[udid], app.devices[udid] != nil || app.configs[udid] != nil
		configuredRoot := app.paths.BackupsRoot
		if cfg != nil && cfg.BackupDirectory != "" {
			configuredRoot = cfg.BackupDirectory
		}
		app.mu.RUnlock()
		if !known {
			writeError(w, http.StatusNotFound, i18n.DeviceNotFound)
			return
		}
		actual, releaseSource, sourceErr := app.acquireHistoryRead(udid, configuredRoot)
		if sourceErr != nil {
			historyError(w, sourceErr)
			return
		}
		defer releaseSource()
		src, err = resolveBackupIndexSourceAt(ctx, udid, actual)
		if err == nil {
			root, err = openBackupIndexRoot(src)
		}
		if err != nil {
			historyError(w, err)
			return
		}
		defer root.Close()
	}
	src.Fingerprint, err = backupIndexSourceFingerprint(ctx, src)
	if err != nil {
		historyError(w, err)
		return
	}
	if revision != "" && revision != src.Fingerprint {
		writeError(w, http.StatusConflict, i18n.HistoryConflict)
		return
	}
	encrypted := false
	if !app.historyLookup.knownPlain(src) {
		metadata, err := app.plistLimit().readPlist(ctx, root, "Manifest.plist", nil)
		if err != nil {
			historyError(w, err)
			return
		}
		value, known := metadata["IsEncrypted"].(bool)
		if !known || value {
			writeError(w, http.StatusConflict, i18n.BackupIndexEncrypted)
			return
		}
		app.historyLookup.rememberPlain(src)
	}
	if folder {
		app.serveHistoryAppFolder(w, r, lifetime, ctx, src, root, appID, dir)
		return
	}
	entries := []historyFileEntry{}
	var selected *historyFileEntry
	total, pageBytes := 0, 0
	pageFull := false
	needle := strings.ToLower(search)
	if download {
		if known, ok := app.historyLookup.entry(src, fileID); ok {
			selected = &known
		} else if selected, err = app.historyFileByID(ctx, src, fileID); err == nil && selected != nil {
			app.historyLookup.remember(src, *selected)
		}
	} else {
		_, err = streamLocalBackupIndex(ctx, src, &encrypted, app.manifestRows, func(row backupIndexRecord) error {
			if row.Flags != 1 {
				return nil
			}
			if !backupFileIDPattern.MatchString(row.FileID) || !utf8.ValidString(row.Domain) || !utf8.ValidString(row.RelativePath) {
				return errBackupIndexCorrupt
			}
			entry := historyFileEntry{FileID: strings.ToLower(row.FileID), Domain: row.Domain, RelativePath: row.RelativePath, Flags: row.Flags, Category: historyFileCategory(row.Domain, row.RelativePath)}
			counts["all"]++
			counts[entry.Category]++
			if category != "all" && category != entry.Category || !strings.Contains(strings.ToLower(entry.Domain+"\n"+entry.RelativePath), needle) {
				return nil
			}
			index := total
			total++
			if index < offset || pageFull {
				return nil
			}
			encoded, e := json.Marshal(entry)
			if e != nil {
				return e
			}
			if len(encoded) > 1<<20 {
				return errBackupIndexLimit
			}
			if len(entries) >= 100 || pageBytes+len(encoded) > 1<<20 {
				pageFull = true
				return nil
			}
			pageBytes += len(encoded)
			entries = append(entries, entry)
			return nil
		})
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, backupIndexErrorCode(err))
		return
	}
	fingerprint, err := backupIndexSourceFingerprint(ctx, src)
	if err != nil || fingerprint != src.Fingerprint {
		writeError(w, http.StatusConflict, i18n.HistoryConflict)
		return
	}
	if download {
		if selected == nil {
			writeError(w, http.StatusNotFound, i18n.NotFound)
			return
		}
		file, fileInfo, err := openBackupIndexRegular(root, path.Join(fileID[:2], fileID))
		if errors.Is(err, os.ErrNotExist) {
			file, fileInfo, err = openBackupIndexRegular(root, fileID)
		}
		if err != nil {
			historyError(w, err)
			return
		}
		defer file.Close()
		controller := http.NewResponseController(w)
		var deadlineMu sync.Mutex
		var sent atomic.Int64
		deadlineDone := make(chan struct{})
		stopDownload := context.AfterFunc(lifetime, func() {
			defer close(deadlineDone)
			_ = file.Close()
			deadlineMu.Lock()
			defer deadlineMu.Unlock()
			_ = controller.SetWriteDeadline(time.Now())
		})
		defer func() {
			if !stopDownload() {
				<-deadlineDone
			}
			_ = controller.SetWriteDeadline(time.Time{})
		}()
		writer := &backupExportWriter{ctx: lifetime, w: w, controller: controller, bytes: &sent, deadlineMu: &deadlineMu}
		name := strings.Map(func(r rune) rune {
			if r < 32 || r == 127 || r == '\\' {
				return '_'
			}
			return r
		}, path.Base(selected.RelativePath))
		if name == "." || name == "/" || name == "" {
			name = "backup-file"
		}
		contentType, disposition := "application/octet-stream", "attachment"
		if cache && (liveMediaMIME(selected.RelativePath) == "" || strings.EqualFold(path.Ext(selected.RelativePath), ".m4v")) {
			writeError(w, http.StatusUnsupportedMediaType, i18n.HistoryUnavailable)
			return
		}
		if inline && (!cache || r.Method == http.MethodPost) {
			var header [512]byte
			n, err := file.ReadAt(header[:], 0)
			if err != nil && !errors.Is(err, io.EOF) {
				historyError(w, err)
				return
			}
			contentType = historyMediaType(selected.RelativePath, header[:n])
			if contentType == "" {
				writeError(w, http.StatusUnsupportedMediaType, i18n.HistoryUnavailable)
				return
			}
			disposition = "inline"
		}
		if lifetime.Err() != nil {
			historyError(w, lifetime.Err())
			return
		}
		key := backupPreviewCacheKey(src, fileID, fileInfo)
		if thumb {
			if strings.HasPrefix(contentType, "video/") {
				writeError(w, http.StatusUnsupportedMediaType, i18n.HistoryUnavailable)
				return
			}
			if app.serveMediaThumbnail(w, r, key, contentType, file, fileInfo.Size(), func() bool {
				latest, err := file.Stat()
				return lifetime.Err() == nil && err == nil && backupPreviewCacheKey(src, fileID, latest) == key
			}) {
				return
			}
		}
		if cache {
			app.servePreviewCache(w, r, key, func() bool {
				if lifetime.Err() != nil || ctx.Err() != nil {
					return false
				}
				latest, err := file.Stat()
				if err != nil || backupPreviewCacheKey(src, fileID, latest) != key {
					return false
				}
				fingerprint, err := backupIndexSourceFingerprint(ctx, src)
				return err == nil && fingerprint == src.Fingerprint
			})
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
		http.ServeContent(writer, r, name, fileInfo.ModTime(), file)
		if err := controller.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) || lifetime.Err() != nil {
			panic(http.ErrAbortHandler)
		}
		return
	}
	if offset > total {
		writeError(w, http.StatusBadRequest, i18n.InvalidCursor)
		return
	}
	next := 0
	if offset+len(entries) < total {
		next = offset + len(entries)
	}
	categories := []map[string]any{}
	for _, name := range historyFileCategories {
		categories = append(categories, map[string]any{"id": name, "count": counts[name]})
	}
	reply := map[string]any{"point_id": point.ID, "store_id": point.StoreID, "udid": udid, "revision": src.Fingerprint, "category": category, "q": search, "offset": offset, "total": total, "next_offset": next, "categories": categories, "entries": entries}
	if scope != "" {
		reply["scope"] = scope
	}
	writeJSON(w, http.StatusOK, reply)
}

func (app *application) handleBackupPoint(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/backup-point/"), "/")
	if len(parts) > 2 || !backupstore.ValidID(parts[0]) {
		writeError(w, 404, i18n.NotFound)
		return
	}
	action := ""
	if len(parts) == 2 {
		action = parts[1]
	}
	if action == "files" || action == "file" || action == "folder" {
		app.handleHistoryFiles(w, r, parts[0], action == "file")
		return
	}
	if action != "" && action != "pin" && action != "pin-preview" && action != "check" && action != "exports" {
		writeError(w, 404, i18n.NotFound)
		return
	}
	if (action == "" && r.Method != http.MethodGet && r.Method != http.MethodDelete) || (action != "" && r.Method != http.MethodPost && !(action == "check" && r.Method == http.MethodGet)) {
		writeError(w, 405, i18n.MethodNotAllowed)
		return
	}
	s, c, p, e := app.findHistoryPoint(parts[0], r.URL.Query().Get("udid"))
	if e != nil {
		historyError(w, e)
		return
	}
	if r.Method == http.MethodGet {
		if action == "check" {
			app.historyReviewStatus(w, p.ID)
			return
		}
		used, e := s.InUse(p.ID)
		if e != nil {
			historyError(w, e)
			return
		}
		v := pointView(p, c, used, "")
		if usage, state := app.historyUsage(p.StoreID, s, c); state == "ready" {
			if pu, ok := usage.Points[p.ID]; ok {
				v.AllocatedBytes, v.AddedBytes, v.ExclusiveBytes, v.UsageKnown = pu.AllocatedBytes, pu.AddedBytes, pu.ExclusiveBytes, true
			}
		}
		app.mu.RLock()
		busy := app.backupInProgress[p.UDID] || app.sealingInProgress[p.UDID] || app.checkInProgress[p.UDID] || app.deviceRemovalPending[p.UDID]
		app.mu.RUnlock()
		v.CanPin = !busy
		v.CanDelete = v.CanDelete && !busy
		if st, err := app.backupStorage.deviceState(p.UDID); err == nil {
			blockLatestPointDelete(&v, st)
		} else {
			v.CanDelete = false
		}
		v.CanCheck = v.CanCheck && !busy
		if busy && v.CheckUnavailableReason == "" {
			v.CheckUnavailableReason = "busy"
		}
		app.overlayHistoryReview(&v)
		writeJSON(w, 200, v)
		return
	}
	if action == "exports" {
		var request struct{}
		if !historyBody(w, r, &request) {
			return
		}
		app.createBackupExport(w, r, s, p)
		return
	}
	var request struct {
		Revision uint64 `json:"revision"`
		Pinned   *bool  `json:"pinned"`
		Token    string `json:"token"`
		Confirm  string `json:"confirm"`
		Action   string `json:"action"`
		ID       string `json:"id"`
		Depth    string `json:"depth"`
	}
	if !historyBody(w, r, &request) {
		return
	}
	if action == "check" && request.Action == "cancel" {
		app.cancelHistoryReview(w, p.ID, request.ID)
		return
	}
	if (action == "pin" || action == "pin-preview") && request.Pinned == nil || action == "" && request.Confirm != p.ID {
		writeError(w, 400, i18n.InvalidJSON)
		return
	}
	if action == "pin-preview" {
		if *request.Pinned {
			historyError(w, backupstore.ErrInvalid)
			return
		}
		app.mu.RLock()
		busy := app.backupInProgress[p.UDID] || app.sealingInProgress[p.UDID] || app.checkInProgress[p.UDID] || app.deviceRemovalPending[p.UDID]
		app.mu.RUnlock()
		if busy {
			historyError(w, errDeviceBusy)
			return
		}
		preview, err := app.previewHistoryUnpin(s, p, request.Revision)
		if err != nil {
			historyError(w, err)
			return
		}
		token, err := backupstore.NewID()
		if err != nil {
			historyError(w, err)
			return
		}
		service := app.historyService()
		service.mu.Lock()
		now := time.Now()
		for k, v := range service.pinPreviews {
			if !v.Expires.After(now) {
				delete(service.pinPreviews, k)
			}
		}
		if len(service.pinPreviews) >= 64 {
			service.mu.Unlock()
			historyError(w, backupstore.ErrBusy)
			return
		}
		preview.Expires = now.Add(10 * time.Minute)
		service.pinPreviews[token] = preview
		service.mu.Unlock()
		affected := []map[string]any{}
		for _, id := range preview.Plan.Delete {
			point := c.Points[id]
			affected = append(affected, map[string]any{"id": id, "completed_at": point.CompletedAt})
		}
		writeJSON(w, 200, map[string]any{"token": token, "revision": preview.Plan.Revision, "affected_count": len(affected), "points": affected})
		return
	}
	if action == "" || action == "pin" {
		// 有待整理保存的工作时不删除、不改固定状态，免得保留策略在新点登记前后算出两种结果。
		if app.sealingController().hasPendingOrActive(p.UDID) {
			historyError(w, newHistoryAdmissionError(i18n.HistoryPendingWork, errHistoryPendingWork))
			return
		}
	}
	release, e := app.acquireHistoryMutation(p.UDID)
	if e != nil {
		historyError(w, e)
		return
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	c, e = s.Snapshot()
	if e != nil {
		historyError(w, e)
		return
	}
	if c.Revision != request.Revision {
		historyError(w, backupstore.ErrConflict)
		return
	}
	switch action {
	case "pin":
		if !*request.Pinned {
			service := app.historyService()
			service.mu.Lock()
			previous, ok := service.pinPreviews[request.Token]
			delete(service.pinPreviews, request.Token)
			service.mu.Unlock()
			current, err := app.previewHistoryUnpin(s, p, c.Revision)
			if err != nil {
				historyError(w, err)
				return
			}
			if !ok || !previous.Expires.After(time.Now()) || !sameHistoryPinPreview(previous, current) {
				historyError(w, backupstore.ErrConflict)
				return
			}
		}
		e = s.SetPinned(r.Context(), p.ID, *request.Pinned, c.Revision)
	case "check":
		if request.Action != "" && request.Action != "start" {
			writeError(w, 400, i18n.InvalidJSON)
			return
		}
		depth, ok := backupCheckDepth(request.Depth)
		if !ok {
			writeError(w, 400, i18n.InvalidJSON)
			return
		}
		opts := app.backupCheckOptionsFor(depth)
		if p.Generation.Kind == "encrypted" {
			env, _ := app.historyGenerationPasswordEnv(p.UDID, p.Generation)
			opts.Password = backupPasswordFromEnv(env)
		}
		if p.Generation.Kind != "unencrypted" && opts.Password == "" {
			code := i18n.HistoryCheckUnknown
			if p.Generation.Kind == "encrypted" {
				code = i18n.HistoryCheckEncrypted
			}
			writeError(w, http.StatusUnprocessableEntity, code)
			return
		}
		var id string
		id, e = app.startHistoryReview(s, p, opts, release)
		release = nil // startHistoryReview 在成功和失败时均负责释放占用。
		if e == nil {
			writeJSON(w, 202, map[string]string{"id": id})
			return
		}
	case "":
		e = s.DeleteWithIntent(r.Context(), p.ID, c.Revision, func() error {
			st, err := app.backupStorage.deviceState(p.UDID)
			if err != nil {
				return err
			}
			if st.Phase == "active" && st.LatestPoint == p.ID && st.LatestStore == p.StoreID {
				return backupstore.ErrConflict
			}
			return nil
		})
		if e == nil {
			_, e = app.backupStorage.reconcileHistoryLatest(p.UDID)
		}
	}
	if e != nil {
		historyError(w, e)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// 调用即转移 release 所有权；所有早退及 worker 收尾均先关闭日志再释放来源。
func (app *application) startHistoryReview(s *backupstore.Store, p backupstore.Point, opts backupCheckOptions, release func()) (string, error) {
	started := false
	cleanup := release
	finishWorker := func() {}
	defer func() {
		if !started {
			cleanup()
			finishWorker()
		}
	}()
	lease, e := s.Acquire(p.ID)
	if e != nil {
		return "", e
	}
	cleanup = func() { lease.Close(); release() }
	ctx, cancel := context.WithTimeout(app.rootCtx, backupCheckTimeout(opts.depth()))
	run := &historyReviewRun{ID: newBackupSessionID(), Result: backupCheckResult{Kind: "manifest", Depth: opts.depth(), State: "running", StartedAt: app.nowTime(), Freshness: "unknown"}, cancel: cancel, done: make(chan struct{})}
	run.Result.ID = run.ID
	closeLog, e := app.startDeviceLog(p.UDID, run.ID, app.backupCheckLogDirectory(p.UDID, lease.Directory))
	if e != nil {
		cancel()
		return "", e
	}
	cleanup = func() { cancel(); closeLog(); lease.Close(); release() }
	manager := app.backupIndexManager()
	manager.mu.Lock()
	if manager.closed {
		manager.mu.Unlock()
		return "", context.Canceled
	}
	manager.workers.Add(1)
	manager.mu.Unlock()
	finishWorker = manager.workers.Done
	service := app.historyService()
	service.mu.Lock()
	if service.closed {
		service.mu.Unlock()
		return "", context.Canceled
	}
	if len(service.reviews) >= 256 {
		for id, old := range service.reviews {
			if old.Result.State != "running" {
				delete(service.reviews, id)
				break
			}
		}
	}
	if len(service.reviews) >= 256 {
		service.mu.Unlock()
		return "", backupstore.ErrBusy
	}
	service.reviews[p.ID] = run
	service.mu.Unlock()
	app.mu.Lock()
	if app.historyReviewInProgress == nil {
		app.historyReviewInProgress = make(map[string]bool)
	}
	app.historyReviewInProgress[p.UDID] = true
	name := app.backupTaskDeviceNameUnsafe(p.UDID)
	app.mu.Unlock()
	if app.backupJobRecords != nil {
		app.backupJobRecords.start(&backupJobSeed{ID: run.ID, UDID: p.UDID, DeviceName: name, PointID: p.ID, Source: "manual", RequestedMode: "auto", Operation: "check", StartedAt: run.Result.StartedAt})
		app.backupJobRecords.setCheck(run.ID, run.Result)
		app.backupJobRecords.transition(run.ID, backupStateRunning)
	}
	app.broadcastStatus()
	started = true
	go func() {
		defer finishWorker()
		defer close(run.done)
		defer cleanup()
		app.addLog(p.UDID, backupSessionLog(run.ID, fmt.Sprintf("event=history.review.queued point=%q kind=manifest depth=%s", p.ID, opts.depth())))
		var result backupCheckResult
		select {
		case manager.slot <- struct{}{}:
			if opts.Content {
				lowerBackupCheckPriority()
			}
			result = app.checkBackupSourceWith(ctx, p.UDID, filepath.Dir(lease.Directory), "manifest", opts, run.ID)
			<-manager.slot
		case <-ctx.Done():
			result = run.Result
			app.logBackupCheckObservation(p.UDID, run.ID, backupCheckObservation{Stage: "started", Outcome: "running", Result: result})
			result.State, result.Reason = backupCheckError(ctx.Err())
			result.CompletedAt = app.nowTime()
			app.logBackupCheckResult(p.UDID, result, ctx.Err())
		}
		result.ID = run.ID
		c, e := s.Snapshot()
		saveStage := "snapshot"
		if e == nil {
			saveStage = "record_review"
			e = s.RecordReview(context.Background(), p.ID, historyCheckEvidence(result), c.Revision)
		}
		state, code := backupCheckJobOutcome(result)
		if e != nil {
			state, code = backupStateFailed, "storage_unavailable"
			app.addLog(p.UDID, backupSessionLog(run.ID, fmt.Sprintf("event=history.review.save_failed point=%q stage=%s error=%q", p.ID, saveStage, e.Error())))
		}
		if app.backupJobRecords != nil {
			app.backupJobRecords.setCheck(run.ID, result)
			app.backupJobRecords.finish(run.ID, state, code, app.nowTime())
		}
		service.mu.Lock()
		run.Result = result
		run.Saved = e == nil
		service.mu.Unlock()
		app.addLog(p.UDID, backupSessionLog(run.ID, fmt.Sprintf("event=history.review.completed point=%q state=%s code=%q saved=%t check_state=%s check_reason=%q", p.ID, state, code, e == nil, result.State, result.Reason)))
	}()
	return run.ID, nil
}
func (app *application) historyReviewStatus(w http.ResponseWriter, id string) {
	s := app.historyService()
	s.mu.Lock()
	defer s.mu.Unlock()
	run := s.reviews[id]
	if run == nil {
		writeError(w, 410, i18n.HistorySessionExpired)
		return
	}
	writeJSON(w, 200, run)
}
func (app *application) cancelHistoryReview(w http.ResponseWriter, id, runID string) {
	s := app.historyService()
	s.mu.Lock()
	defer s.mu.Unlock()
	run := s.reviews[id]
	if run == nil || run.ID != runID || run.Result.State != "running" {
		writeError(w, 409, i18n.HistoryConflict)
		return
	}
	run.cancel()
	writeJSON(w, 202, map[string]string{"id": run.ID})
}
