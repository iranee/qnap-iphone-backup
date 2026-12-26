package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func captureStdLogs(t *testing.T) *lockedBuffer {
	t.Helper()
	buf := &lockedBuffer{}
	prev := log.Writer()
	log.SetOutput(buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	return buf
}

func stagePendingSealingWork(t *testing.T, app *application, udid string, store *backupstore.Store, basePoint backupstore.Point, payload string) backupstore.Work {
	t.Helper()
	work, err := store.NewWork("sealing-fixture")
	if err != nil {
		t.Fatalf("NewWork: %v", err)
	}
	writeHistoryBackup(t, work.Directory, "finished", payload)
	staged := basePoint
	staged.ID = ""
	staged.State = "pending"
	staged.Bytes = 0
	staged.BytesKnown = false
	staged.CompletedAt = time.Now().UTC()
	staged.Check = backupstore.Check{
		State:     "unavailable",
		Scope:     "quick",
		Reason:    "commit_pending",
		CheckedAt: staged.CompletedAt,
	}
	if err := store.StageSealing(work.ID, staged); err != nil {
		t.Fatalf("StageSealing: %v", err)
	}
	return work
}

func restartBackupStorage(t *testing.T, app *application) {
	t.Helper()
	app.closeBackupIndex()
	if err := app.backupStorage.close(); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	app.backupStorage = nil
	app.mu.Unlock()
	if err := app.recoverBackupStorage(context.Background()); err != nil {
		t.Fatalf("recoverBackupStorage after restart: %v", err)
	}
}

// 上游放在 hook_test.go 里，本地没有那个文件，原样搬到这里。
func waitForBackupIdle(t *testing.T, app *application, udid string) {
	t.Helper()
	for i := 0; i < 1000; i++ {
		app.mu.RLock()
		busy := app.backupInProgress[udid]
		job := app.backupJobs[udid]
		finished := job == nil || job.finished
		app.mu.RUnlock()
		if !busy && finished {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("设备 %s 的备份任务未在预期时间内结束", udid)
}

// 本地的策略开关切换和 policy-retry 是先存“待切换”再异步执行，接口返回 202。
// 这个辅助等异步任务结束并返回它的终态和错误码。
func waitHistoryPolicyRun(t *testing.T, app *application, udid string) (state, errorCode string) {
	t.Helper()
	service := app.historyService()
	service.mu.Lock()
	run := service.policies[udid]
	service.mu.Unlock()
	if run == nil {
		t.Fatalf("设备 %s 没有登记历史策略任务", udid)
	}
	select {
	case <-run.done:
	case <-time.After(10 * time.Second):
		t.Fatalf("设备 %s 的历史策略任务未在预期时间内结束", udid)
	}
	service.mu.Lock()
	defer service.mu.Unlock()
	return run.State, run.ErrorCode
}

func TestIssue62RestartPreservesSealingWork(t *testing.T) {
	logs := captureStdLogs(t)
	app, _, oldPoint := historyHTTPFixture(t)
	store, err := app.backupStorage.store(oldPoint.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	work := stagePendingSealingWork(t, app, "CONTROL", store, oldPoint, "large-sealing-payload")

	// 模拟 Issue #62：封存中途重启，触发 recoverBackupStorage -> reclaimHistoryWork。
	logs.Reset()
	restartBackupStorage(t, app)

	if !strings.Contains(logs.String(), "event=backup.history_sealing_work_preserved") {
		t.Fatalf("expected event=backup.history_sealing_work_preserved log on startup, got: %s", logs.String())
	}

	restartedStore, err := app.backupStorage.store(oldPoint.StoreID)
	if err != nil {
		t.Fatalf("store after restart: %v", err)
	}
	sealing, err := restartedStore.SealingWork()
	if err != nil {
		t.Fatalf("SealingWork after restart: %v", err)
	}
	if len(sealing) != 1 || sealing[0].ID != work.ID {
		t.Fatalf("sealing work lost after restart: %+v", sealing)
	}
	if data, err := os.ReadFile(filepath.Join(work.Directory, "payload")); err != nil || string(data) != "large-sealing-payload" {
		t.Fatalf("sealing payload lost after restart: %v %q", err, string(data))
	}
	if err := restartedStore.AbortWork(context.Background(), work.ID); !errors.Is(err, backupstore.ErrConflict) {
		t.Fatalf("AbortWork on sealing after restart = %v, want ErrConflict", err)
	}

	// 旧历史点仍完整可读。
	lease, err := restartedStore.Acquire(oldPoint.ID)
	if err != nil {
		t.Fatalf("old point unreadable after restart: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(lease.Directory, "payload"))
	_ = lease.Close()
	if err != nil || string(data) != "export me" {
		t.Fatalf("old point payload damaged: %v %q", err, string(data))
	}

	// 即使 locations.Devices 缺少该设备条目（仅存在于 locations.Stores），启动日志仍须覆盖并保留。
	logs.Reset()
	app.backupStorage.mu.Lock()
	delete(app.backupStorage.locations.Devices, "CONTROL")
	if err := app.backupStorage.save(); err != nil {
		app.backupStorage.mu.Unlock()
		t.Fatal(err)
	}
	app.backupStorage.mu.Unlock()
	restartBackupStorage(t, app)
	if !strings.Contains(logs.String(), "event=backup.history_sealing_work_preserved") {
		t.Fatalf("expected sealing preservation log for store-only device entry, got: %s", logs.String())
	}
}

func TestHistoryStageSealingSurvivesGenerationFailureAndRestart(t *testing.T) {
	app := historyTestApp(t)
	var seenWorkParent string
	// 在设备传输完成后、finishBackupHistory 写代际前制造落盘错误，验证 StageSealing 已提前落盘保护副本。
	// 本地的准备阶段在启动备份命令之前就要写一次代际，所以故障要等命令拿到工作目录之后再注入（上游在构造命令时注入）。
	app.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
		return historyBoundaryCommand(t, ctx, args, func(dest string) {
			seenWorkParent = dest
			writeHistoryBackup(t, filepath.Join(dest, "CONTROL"), "finished", "generation-fail-payload")
			app.generationRegistry().write = func(string, []byte, os.FileMode) error { return syscall.EROFS }
		}, "printf 'Backup Successful.\\n'")
	}

	if err := app.PerformBackup("CONTROL"); err != nil {
		t.Fatalf("PerformBackup returned error after device transfer succeeded: %v", err)
	}
	app.generationRegistry().write = nil

	if seenWorkParent == "" {
		t.Fatal("backup command did not run")
	}
	workID := filepath.Base(seenWorkParent)
	if data, err := os.ReadFile(filepath.Join(seenWorkParent, "CONTROL", "payload")); err != nil || string(data) != "generation-fail-payload" {
		t.Fatalf("work payload was deleted on generation failure: %v %q", err, string(data))
	}

	// 模拟重启恢复，副本仍应作为 sealing 被保留。
	restartBackupStorage(t, app)
	stores, err := app.backupStorage.deviceStores("CONTROL")
	if err != nil || len(stores) != 1 {
		t.Fatalf("deviceStores = %d, %v", len(stores), err)
	}
	sealing, err := stores[0].SealingWork()
	if err != nil {
		t.Fatalf("SealingWork: %v", err)
	}
	if len(sealing) != 1 || sealing[0].ID != workID {
		t.Fatalf("expected sealing work %s after restart, got %+v", workID, sealing)
	}
	if err := stores[0].AbortWork(context.Background(), workID); !errors.Is(err, backupstore.ErrConflict) {
		t.Fatalf("AbortWork on preserved sealing work = %v, want ErrConflict", err)
	}
	if data, err := os.ReadFile(filepath.Join(seenWorkParent, "CONTROL", "payload")); err != nil || string(data) != "generation-fail-payload" {
		t.Fatalf("payload missing after restart: %v %q", err, string(data))
	}
}

func TestHistoryStageSealingFailurePreservesWorkAndDoesNotAdvanceLastBackup(t *testing.T) {
	app := historyTestApp(t)
	if err := app.initializeSecurity(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.closeHistoryHTTP)
	h := app.setupRoutes()

	var seenWorkParent string
	var strayDesc string
	// 本地的备份命令要先走准备闸门才拿得到真正的工作目录，所以注入点放在闸门回调里。
	app.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
		return historyBoundaryCommand(t, ctx, args, func(dest string) {
			seenWorkParent = dest
			writeHistoryBackup(t, filepath.Join(dest, "CONTROL"), "finished", "stage-sealing-fail-payload")
			// 用 descriptors/<workID>.json 占位目录触发 StageSealing 返回 ErrUncertain，不依赖目录权限位（root 环境下同样有效）。
			workID := filepath.Base(dest)
			strayDesc = filepath.Join(filepath.Dir(filepath.Dir(dest)), "descriptors", workID+".json")
			if err := os.Mkdir(strayDesc, 0700); err != nil {
				t.Errorf("mkdir stray descriptor: %v", err)
			}
		}, "printf 'Backup Successful.\\n'")
	}
	t.Cleanup(func() {
		if strayDesc != "" {
			_ = os.Remove(strayDesc)
		}
	})

	err := app.PerformBackup("CONTROL")
	if !errors.Is(err, backupstore.ErrUncertain) {
		t.Fatalf("StageSealing failure must fail PerformBackup with ErrUncertain, got %v", err)
	}
	if !app.configs["CONTROL"].LastBackup.IsZero() {
		t.Fatalf("LastBackup must not advance when StageSealing fails, got %v", app.configs["CONTROL"].LastBackup)
	}
	app.mu.RLock()
	opState := app.deviceOperationStates["CONTROL"]
	app.mu.RUnlock()
	if opState.BackupErrorCode != "storage_unavailable" {
		t.Fatalf("BackupErrorCode = %s, want storage_unavailable", opState.BackupErrorCode)
	}
	if data, err := os.ReadFile(filepath.Join(seenWorkParent, "CONTROL", "payload")); err != nil || string(data) != "stage-sealing-fail-payload" {
		t.Fatalf("work payload was deleted on StageSealing failure: %v %q", err, string(data))
	}

	// 清除故障占位并执行同进程在线恢复与重试：副本不得被 reclaimHistoryWork 误删，新备份须返回 409。
	if err := os.Remove(strayDesc); err != nil {
		t.Fatal(err)
	}
	strayDesc = ""
	w := historyRequest(t, app, h, http.MethodPost, "/api/backup/CONTROL", map[string]any{"mode": "auto"})
	if w.Code != http.StatusConflict {
		t.Fatalf("backup retry after StageSealing failure = %d %s, want 409", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["code"] != i18n.HistoryPendingWork || resp["error_code"] != "history_pending_work" {
		t.Fatalf("unexpected retry response: %+v", resp)
	}
	if stores, sErr := app.backupStorage.deviceStores("CONTROL"); sErr != nil {
		t.Fatalf("deviceStores: %v", sErr)
	} else {
		for _, st := range stores {
			if _, rErr := st.Recover(context.Background()); rErr != nil {
				t.Fatalf("online store.Recover after clearing fault: %v", rErr)
			}
		}
	}
	if err := app.backupStorage.reclaimHistoryWork(context.Background(), "CONTROL"); err != nil {
		t.Fatalf("reclaimHistoryWork: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(seenWorkParent, "CONTROL", "payload")); err != nil || string(data) != "stage-sealing-fail-payload" {
		t.Fatalf("reclaimHistoryWork deleted preserved work after StageSealing failure: %v %q", err, string(data))
	}
}

func TestHistoryPolicyRecoversUncertainSealingStoreOnlyWithoutReaders(t *testing.T) {
	app, h, point := historyHTTPFixture(t)
	store, err := app.backupStorage.store(point.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := store.Acquire(point.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()

	work := stagePendingSealingWork(t, app, "CONTROL", store, point, "uncertain-sealing-payload")

	// 在已处于 sealing 后制造 Commit 故障，使 store 进入 uncertain。
	descPath := filepath.Join(filepath.Dir(filepath.Dir(work.Parent)), "descriptors", work.ID+".json")
	if err := os.Mkdir(descPath, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Commit(context.Background(), work.ID, point); !errors.Is(err, backupstore.ErrUncertain) {
		t.Fatalf("expected Commit to mark store uncertain, got %v", err)
	}
	if err := os.Remove(descPath); err != nil {
		t.Fatal(err)
	}

	app.configs["CONTROL"].HistoryPolicyPending = true
	policy := app.configs["CONTROL"].History

	// 存在活跃读租约时必须返回 ErrBusy，不得抢恢复。
	if err := app.applyHistoryPolicy(context.Background(), "CONTROL", policy, nil); !errors.Is(err, backupstore.ErrBusy) {
		t.Fatalf("with active reader expected ErrBusy, got %v", err)
	}

	// 释放读租约后：在线恢复成功，随后因发现 sealing 事务被拒绝。
	// 本地与上游的差别：policy-retry 是异步的。库还处于不确定状态时同步预检看不到里面的待整理事务，接口返回 202，
	// 由任务里的 prepareBackupHistory 先在线恢复、再以 api.history_pending_work 拒绝（上游是同步 409）。
	// 要点不变：恢复之后不能越过待整理的副本去应用策略。
	lease.Close()
	w := historyRequest(t, app, h, http.MethodPost, "/api/backup-history/CONTROL/policy-retry", map[string]any{})
	if w.Code != http.StatusAccepted {
		t.Fatalf("policy-retry after releasing reader = %d %s, want 202", w.Code, w.Body.String())
	}
	state, code := waitHistoryPolicyRun(t, app, "CONTROL")
	if state != "failed" || code != i18n.HistoryPendingWork {
		t.Fatalf("policy run after online recover ended as state=%q code=%q, want failed/%s", state, code, i18n.HistoryPendingWork)
	}
	app.mu.RLock()
	stillPending := app.configs["CONTROL"].HistoryPolicyPending
	app.mu.RUnlock()
	if !stillPending {
		t.Fatal("policy transition must stay pending while sealing work is waiting")
	}

	// 恢复完成后同步预检能看到待整理事务，再点一次重试就是 409 加短码，且不带 detail。
	w = historyRequest(t, app, h, http.MethodPost, "/api/backup-history/CONTROL/policy-retry", map[string]any{})
	if w.Code != http.StatusConflict {
		t.Fatalf("policy-retry with visible sealing work = %d %s, want 409", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["code"] != i18n.HistoryPendingWork || resp["error_code"] != "history_pending_work" {
		t.Fatalf("unexpected 409 payload: %+v", resp)
	}
	if _, hasDetail := resp["detail"]; hasDetail {
		t.Fatalf("admission error must not leak detail: %+v", resp)
	}

	// sealing 副本完好且 AbortWork 返回 ErrConflict。
	if sealing, err := store.SealingWork(); err != nil || len(sealing) != 1 || sealing[0].ID != work.ID {
		t.Fatalf("sealing work after online recover = %+v (%v)", sealing, err)
	}
	if err := store.AbortWork(context.Background(), work.ID); !errors.Is(err, backupstore.ErrConflict) {
		t.Fatalf("AbortWork on sealing = %v, want ErrConflict", err)
	}
}

func TestSealingAdmissionGatesAcrossEndpoints(t *testing.T) {
	logs := captureStdLogs(t)
	app, h, point := historyHTTPFixture(t)
	// 配置第二个健康设备 OTHER，验证同设备阻断不影响其他设备。
	otherDir := filepath.Join(app.paths.BackupsRoot, "other-device")
	otherCfg := app.defaultBackupConfig("OTHER", "Other Phone")
	otherCfg.BackupDirectory = otherDir
	otherCfg.History = backupstore.Policy{Enabled: true, Count: 2}
	// 本地只允许已登记的设备开始备份和保存设置，电量也要是确知的。
	otherCfg.RegistrationState = registrationRegistered
	app.mu.Lock()
	app.devices["OTHER"] = &device{UDID: "OTHER", Name: "Other Phone", IsOnline: true, Connection: connectionTypeDesc(connectTypeUSB), BatteryLevel: 95, IsCharging: true, BatteryKnown: true, ChargingKnown: true}
	app.configs["OTHER"] = otherCfg
	app.mu.Unlock()

	// 上游在这里还验了快捷指令钩子入口，本地没有引入钩子，相关断言不移植。

	// 先在干净状态下拿到一个合法的策略预览 token，再制造 sealing 事务，验证 PUT /policy 确认提交时也会被准入门禁以 409 history_pending_work 拦截。
	wPre := historyRequest(t, app, h, http.MethodPost, "/api/backup-history/CONTROL/policy-preview", map[string]any{
		"policy": map[string]any{"enabled": false, "count": 2},
	})
	if wPre.Code != http.StatusOK {
		t.Fatalf("initial policy-preview failed: %d %s", wPre.Code, wPre.Body.String())
	}
	var preResp map[string]any
	if err := json.Unmarshal(wPre.Body.Bytes(), &preResp); err != nil {
		t.Fatal(err)
	}
	validPolicyToken, _ := preResp["token"].(string)
	if validPolicyToken == "" {
		t.Fatalf("expected non-empty preview token: %+v", preResp)
	}

	store, err := app.backupStorage.store(point.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	stagePendingSealingWork(t, app, "CONTROL", store, point, "gate-sealing-payload")

	assertAdmission := func(t *testing.T, label string, w *httptest.ResponseRecorder, wantStatus int, wantCode, wantErrCode string) {
		t.Helper()
		if w.Code != wantStatus {
			t.Fatalf("%s: status = %d, want %d (body=%s)", label, w.Code, wantStatus, w.Body.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatalf("%s: invalid JSON: %v (%s)", label, err, w.Body.String())
		}
		if payload["code"] != wantCode || payload["error_code"] != wantErrCode {
			t.Fatalf("%s: payload = %+v, want code=%s error_code=%s", label, payload, wantCode, wantErrCode)
		}
		if _, hasDetail := payload["detail"]; hasDetail {
			t.Fatalf("%s: leaked private detail: %+v", label, payload)
		}
	}

	// 1. 手动备份 POST /api/backup/CONTROL -> 409 history_pending_work
	w := historyRequest(t, app, h, http.MethodPost, "/api/backup/CONTROL", map[string]any{"mode": "auto"})
	assertAdmission(t, "manual backup", w, http.StatusConflict, i18n.HistoryPendingWork, "history_pending_work")

	// 3. 策略预览（开启与关闭）-> 409 history_pending_work
	for _, enabled := range []bool{true, false} {
		w = historyRequest(t, app, h, http.MethodPost, "/api/backup-history/CONTROL/policy-preview", map[string]any{
			"policy": map[string]any{"enabled": enabled, "count": 2},
		})
		assertAdmission(t, "policy-preview", w, http.StatusConflict, i18n.HistoryPendingWork, "history_pending_work")
	}

	// 4. 策略修改 PUT /api/backup-history/CONTROL/policy（携带先前有效 token）-> 409 且不写 HistoryPolicyPending
	w = historyRequest(t, app, h, http.MethodPut, "/api/backup-history/CONTROL/policy", map[string]any{
		"policy": map[string]any{"enabled": false, "count": 2},
		"token":  validPolicyToken,
	})
	assertAdmission(t, "policy PUT", w, http.StatusConflict, i18n.HistoryPendingWork, "history_pending_work")
	app.mu.RLock()
	pendingAfterPut := app.configs["CONTROL"].HistoryPolicyPending
	app.mu.RUnlock()
	if pendingAfterPut {
		t.Fatal("rejected policy change must not persist HistoryPolicyPending")
	}

	// 5. 更改备份目录 POST /api/save-config/CONTROL -> 409 且不改目录、不失效索引缓存
	beforeDir := app.configs["CONTROL"].BackupDirectory
	mgr := app.backupIndexManager()
	mgr.mu.Lock()
	beforeEpoch := mgr.epochs["CONTROL"]
	mgr.mu.Unlock()
	app.mu.Lock()
	app.backupIndexStatuses["CONTROL"] = backupIndexBrief{OverviewStatus: "ready"}
	app.mu.Unlock()

	newDir := filepath.Join(app.paths.BackupsRoot, "relocated")
	w = historyRequest(t, app, h, http.MethodPost, "/api/save-config/CONTROL", map[string]any{
		"backup_directory": newDir,
	})
	assertAdmission(t, "save-config dir change", w, http.StatusConflict, i18n.HistoryPendingWork, "history_pending_work")
	if app.configs["CONTROL"].BackupDirectory != beforeDir {
		t.Fatalf("directory changed on 409: got %s, want %s", app.configs["CONTROL"].BackupDirectory, beforeDir)
	}
	mgr.mu.Lock()
	afterEpoch := mgr.epochs["CONTROL"]
	mgr.mu.Unlock()
	app.mu.RLock()
	brief, hasBrief := app.backupIndexStatuses["CONTROL"]
	app.mu.RUnlock()
	if afterEpoch != beforeEpoch || !hasBrief || brief.OverviewStatus != "ready" {
		t.Fatalf("rejected directory change invalidated index cache: epoch %d->%d hasBrief=%v brief=%+v", beforeEpoch, afterEpoch, hasBrief, brief)
	}

	// 6. 非改目录配置保存 -> 200 OK
	w = historyRequest(t, app, h, http.MethodPost, "/api/save-config/CONTROL", map[string]any{
		"min_battery_level": 35,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("non-directory save-config failed: %d %s", w.Code, w.Body.String())
	}
	if app.configs["CONTROL"].MinBatteryLevel != 35 {
		t.Fatalf("min_battery_level = %d, want 35", app.configs["CONTROL"].MinBatteryLevel)
	}

	// 7. 其他设备 OTHER 备份不受影响 -> 202 Accepted
	app.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
		return historyBoundaryCommand(t, ctx, args, func(dest string) {
			writeHistoryBackup(t, filepath.Join(dest, "OTHER"), "finished", "other-ok")
		}, "printf 'Backup Successful.\\n'")
	}
	w = historyRequest(t, app, h, http.MethodPost, "/api/backup/OTHER", map[string]any{"mode": "auto"})
	if w.Code != http.StatusAccepted {
		t.Fatalf("other device backup blocked: %d %s", w.Code, w.Body.String())
	}
	waitForBackupIdle(t, app, "OTHER")

	// 8. 多 Store：1 个 sealing + 1 个 unavailable -> 仍返回 409（优先保护待提交副本）并记录告警日志
	extraBrokenID, err := backupstore.NewID()
	if err != nil {
		t.Fatal(err)
	}
	app.backupStorage.mu.Lock()
	app.backupStorage.locations.Stores = append(app.backupStorage.locations.Stores, historyLocation{
		ID:   extraBrokenID,
		UDID: "CONTROL",
		Path: filepath.Join(app.paths.BackupsRoot, ".iosbackup-history", "v1", "missing-disk"),
	})
	app.backupStorage.unavailable[extraBrokenID] = os.ErrNotExist
	app.backupStorage.mu.Unlock()

	logs.Reset()
	w = historyRequest(t, app, h, http.MethodPost, "/api/backup/CONTROL", map[string]any{"mode": "auto"})
	assertAdmission(t, "multi-store sealing+unavailable", w, http.StatusConflict, i18n.HistoryPendingWork, "history_pending_work")
	if !strings.Contains(logs.String(), "event=backup.history_store_unavailable_with_sealing") {
		t.Fatalf("expected event=backup.history_store_unavailable_with_sealing log, got: %s", logs.String())
	}

	// 9. 空纪元但存在已确认 sealing 时，关闭历史仍必须返回 409（绝不绕过 confirmed sealing）
	savedState := app.backupStorage.locations.Devices["CONTROL"]
	app.backupStorage.mu.Lock()
	noEpoch := savedState
	noEpoch.EpochID = ""
	app.backupStorage.locations.Devices["CONTROL"] = noEpoch
	app.backupStorage.mu.Unlock()
	w = historyRequest(t, app, h, http.MethodPost, "/api/backup-history/CONTROL/policy-preview", map[string]any{
		"policy": map[string]any{"enabled": false, "count": 2},
	})
	assertAdmission(t, "empty-epoch with confirmed sealing", w, http.StatusConflict, i18n.HistoryPendingWork, "history_pending_work")
	app.backupStorage.mu.Lock()
	app.backupStorage.locations.Devices["CONTROL"] = savedState
	app.backupStorage.mu.Unlock()

	// 10. 仅存在 unavailable（内含 os.ErrNotExist）-> 503 history_unavailable，绝不被 historyError 误判为 404
	app.backupStorage.mu.Lock()
	app.backupStorage.unavailable[point.StoreID] = os.ErrNotExist
	app.backupStorage.mu.Unlock()

	w = historyRequest(t, app, h, http.MethodPost, "/api/backup-history/CONTROL/policy-preview", map[string]any{
		"policy": map[string]any{"enabled": true, "count": 2},
	})
	assertAdmission(t, "policy-preview unavailable os.ErrNotExist", w, http.StatusServiceUnavailable, i18n.HistoryUnavailable, "history_unavailable")

	// 本地与上游的差别：开始备份的同步预检只拦“确认有待整理保存的备份”。库不可用时接口仍返回 202，
	// 由任务里的 prepareBackupHistory 拒绝。要点不变：设备传输不会开始，任务以 storage_unavailable 失败。
	// 本地的备份进程会先启动并停在准备闸门上，闸门放行（回调被调用）才算传输开始，所以这里数的是放行次数。
	var unavailableCommandRuns atomic.Int32
	app.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
		return historyBoundaryCommand(t, ctx, args, func(string) {
			unavailableCommandRuns.Add(1)
		}, "exit 1")
	}
	w = historyRequest(t, app, h, http.MethodPost, "/api/backup/CONTROL", map[string]any{"mode": "auto"})
	if w.Code != http.StatusAccepted {
		t.Fatalf("manual backup with unavailable store = %d %s, want 202 followed by a failed job", w.Code, w.Body.String())
	}
	waitForBackupIdle(t, app, "CONTROL")
	app.mu.RLock()
	unavailableState := app.deviceOperationStates["CONTROL"]
	app.mu.RUnlock()
	if unavailableCommandRuns.Load() != 0 {
		t.Fatalf("backup transfer was released %d times against an unavailable history store", unavailableCommandRuns.Load())
	}
	if unavailableState.BackupState != backupStateFailed || unavailableState.BackupErrorCode != "storage_unavailable" {
		t.Fatalf("job against unavailable store ended as state=%q code=%q, want failed/storage_unavailable", unavailableState.BackupState, unavailableState.BackupErrorCode)
	}

	w = historyRequest(t, app, h, http.MethodPost, "/api/save-config/CONTROL", map[string]any{
		"backup_directory": newDir,
	})
	assertAdmission(t, "save-config dir unavailable", w, http.StatusServiceUnavailable, i18n.HistoryUnavailable, "history_unavailable")
}

func TestSchedulerSealingGateAndOnlineRecovery(t *testing.T) {
	setupSchedulerApp := func(t *testing.T) (*application, backupstore.Point, *atomic.Int32, *atomic.Int32) {
		t.Helper()
		app, _, point := historyHTTPFixture(t)
		app.mu.Lock()
		cfg := app.configs["CONTROL"]
		cfg.AutoBackupEnabled = true
		cfg.StartTime = "00:00"
		cfg.EndTime = "00:00"
		cfg.BackupInterval = 1
		cfg.LastBackup = time.Now().Add(-3 * time.Hour)
		app.devices["CONTROL"].LastBackup = cfg.LastBackup
		app.mu.Unlock()

		var pairCalls atomic.Int32
		var backupCalls atomic.Int32
		app.cmdRunner = func(_ context.Context, name string, args []string, _ []string) ([]byte, error) {
			if strings.Contains(name, "idevicepair") {
				pairCalls.Add(1)
				return []byte("SUCCESS: Validated pairing"), nil
			}
			// 本地开始备份前要先确认备份工具支持准备闸门。
			if name == cmdIdevicebackup2 && len(args) == 1 && args[0] == "--version" {
				return []byte(backupPrepareCapability + "\n"), nil
			}
			if strings.Contains(name, "ideviceinfo") {
				for _, a := range args {
					if a == "BatteryCurrentCapacity" {
						return []byte("90\n"), nil
					}
					if a == "ExternalConnected" || a == "BatteryIsCharging" {
						return []byte("true\n"), nil
					}
					if a == "DeviceName" {
						return []byte("Test phone\n"), nil
					}
				}
			}
			return []byte("ok\n"), nil
		}
		app.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
			backupCalls.Add(1)
			return historyBoundaryCommand(t, ctx, args, func(dest string) {
				writeHistoryBackup(t, filepath.Join(dest, "CONTROL"), "finished", "scheduled-ok")
			}, "printf 'Backup Successful.\\n'")
		}
		return app, point, &pairCalls, &backupCalls
	}

	t.Run("sealing skips silently before pairing probe", func(t *testing.T) {
		app, point, pairCalls, backupCalls := setupSchedulerApp(t)
		store, err := app.backupStorage.store(point.StoreID)
		if err != nil {
			t.Fatal(err)
		}
		stagePendingSealingWork(t, app, "CONTROL", store, point, "scheduler-skip")

		app.mu.Lock()
		cfg := *app.configs["CONTROL"]
		app.checkInProgress["CONTROL"] = true
		app.mu.Unlock()
		app.checkAndBackup("CONTROL", cfg, deviceStatus{UDID: "CONTROL", Connection: connectionTypeDesc(connectTypeUSB), IsOnline: true})

		if pairCalls.Load() != 0 || backupCalls.Load() != 0 {
			t.Fatalf("scheduler must skip before pairing when sealing exists: pair=%d backup=%d", pairCalls.Load(), backupCalls.Load())
		}
	})

	t.Run("unavailable skips silently before pairing probe", func(t *testing.T) {
		app, point, pairCalls, backupCalls := setupSchedulerApp(t)
		app.backupStorage.mu.Lock()
		app.backupStorage.unavailable[point.StoreID] = errors.New("disk offline")
		app.backupStorage.mu.Unlock()

		app.mu.Lock()
		cfg := *app.configs["CONTROL"]
		app.checkInProgress["CONTROL"] = true
		app.mu.Unlock()
		app.checkAndBackup("CONTROL", cfg, deviceStatus{UDID: "CONTROL", Connection: connectionTypeDesc(connectTypeUSB), IsOnline: true})

		if pairCalls.Load() != 0 || backupCalls.Load() != 0 {
			t.Fatalf("scheduler must skip before pairing when store unavailable: pair=%d backup=%d", pairCalls.Load(), backupCalls.Load())
		}
	})

	t.Run("opened uncertain store without sealing recovers online and runs backup", func(t *testing.T) {
		app, point, pairCalls, backupCalls := setupSchedulerApp(t)
		store, err := app.backupStorage.store(point.StoreID)
		if err != nil {
			t.Fatal(err)
		}
		// 构造一个无 sealing 但处于 uncertain 的已打开 Store。
		work, err := store.NewWork("uncertain-auto")
		if err != nil {
			t.Fatal(err)
		}
		writeHistoryBackup(t, work.Directory, "finished", "old-aborted")
		descPath := filepath.Join(filepath.Dir(filepath.Dir(work.Parent)), "descriptors", work.ID+".json")
		if err := os.Mkdir(descPath, 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Commit(context.Background(), work.ID, point); !errors.Is(err, backupstore.ErrUncertain) {
			t.Fatalf("expected ErrUncertain, got %v", err)
		}
		if err := os.Remove(descPath); err != nil {
			t.Fatal(err)
		}

		app.mu.Lock()
		cfg := *app.configs["CONTROL"]
		app.checkInProgress["CONTROL"] = true
		app.mu.Unlock()
		app.checkAndBackup("CONTROL", cfg, deviceStatus{UDID: "CONTROL", Connection: connectionTypeDesc(connectTypeUSB), IsOnline: true})

		if pairCalls.Load() == 0 || backupCalls.Load() != 1 {
			t.Fatalf("scheduler should recover uncertain store online and run backup: pair=%d backup=%d", pairCalls.Load(), backupCalls.Load())
		}
	})
}

// 本地与上游的差别：扫盘准入放在取设备占用和配置锁之前（上游是先占住设备再扫），
// beginBackupJob 没有 backupJobOptions，在线与电量由处理函数预检。所以这里不能等 backupInProgress 置位，
// 改为锁住 backupStorage.mu 让扫盘停住一小段时间，断言的要点不变：
// 扫盘期间不持配置锁、扫盘之后还要重新核对设备状态、并发修改不丢。
func TestSealingScanConcurrencyBarriers(t *testing.T) {
	// 让被测协程有时间走到扫盘入口并停在 backupStorage.mu 上。
	const scanStall = 150 * time.Millisecond

	t.Run("beginBackupJob re-verifies removal and auto-disabled after scan", func(t *testing.T) {
		cases := []struct {
			name      string
			automatic bool
			mutate    func(app *application)
			wantErr   func(error) bool
		}{
			{
				name: "device removal starts mid-scan",
				mutate: func(app *application) {
					app.mu.Lock()
					app.deviceRemovalPending["CONTROL"] = true
					app.mu.Unlock()
				},
				wantErr: func(err error) bool { return errors.Is(err, errDeviceRemovalPending) },
			},
			{
				name:      "auto backup disabled mid-scan",
				automatic: true,
				mutate: func(app *application) {
					app.mu.Lock()
					app.configs["CONTROL"].AutoBackupEnabled = false
					app.mu.Unlock()
				},
				wantErr: func(err error) bool {
					var te *i18n.Error
					return errors.As(err, &te) && te.Code == i18n.Busy
				},
			},
			{
				name: "another operation takes the device mid-scan",
				mutate: func(app *application) {
					app.mu.Lock()
					app.sealingInProgress["CONTROL"] = true
					app.mu.Unlock()
				},
				wantErr: func(err error) bool { return errors.Is(err, errDeviceBusy) },
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				app, _, _ := historyHTTPFixture(t)
				app.configs["CONTROL"].AutoBackupEnabled = true
				app.configs["CONTROL"].StartTime = "00:00"
				app.configs["CONTROL"].EndTime = "00:00"
				app.configs["CONTROL"].BackupInterval = 1
				app.configs["CONTROL"].LastBackup = time.Now().Add(-3 * time.Hour)

				// 夹具做过一次备份，留有一条已结束的任务记录。被拒绝的开始不能把它换掉。
				app.mu.RLock()
				jobBefore := app.backupJobs["CONTROL"]
				app.mu.RUnlock()

				// 锁住 backupStorage.mu，让 beginBackupJob 停在 scanSealingWork 入口。
				app.backupStorage.mu.Lock()
				errCh := make(chan error, 1)
				go func() {
					_, err := app.beginBackupJob("CONTROL", "", "", tc.automatic, backupRequest{Mode: "auto"})
					errCh <- err
				}()
				select {
				case err := <-errCh:
					app.backupStorage.mu.Unlock()
					t.Fatalf("beginBackupJob returned before the scan was released: %v", err)
				case <-time.After(scanStall):
				}
				// 扫盘停住期间设备不能已经被占住，否则说明扫盘跑到了占用之后。
				app.mu.RLock()
				busyDuringScan := app.backupInProgress["CONTROL"]
				app.mu.RUnlock()
				if busyDuringScan {
					app.backupStorage.mu.Unlock()
					t.Fatal("device was marked busy while the sealing scan was still running")
				}
				tc.mutate(app)
				app.backupStorage.mu.Unlock()

				err := <-errCh
				if !tc.wantErr(err) {
					t.Fatalf("unexpected error after mid-scan mutation: %v", err)
				}
				app.mu.RLock()
				stillBusy := app.backupInProgress["CONTROL"]
				jobAfter := app.backupJobs["CONTROL"]
				app.mu.RUnlock()
				if stillBusy || jobAfter != jobBefore {
					t.Fatalf("rejected start left state behind: busy=%v job replaced=%v", stillBusy, jobAfter != jobBefore)
				}
			})
		}
	})

	t.Run("save-config directory change does not hold configPersistMu during scan and merges concurrent edit", func(t *testing.T) {
		app, h, _ := historyHTTPFixture(t)
		newDir := filepath.Join(app.paths.BackupsRoot, "merged-dir")

		app.backupStorage.mu.Lock()
		dirDone := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			dirDone <- historyRequest(t, app, h, http.MethodPost, "/api/save-config/CONTROL", map[string]any{
				"backup_directory": newDir,
			})
		}()
		select {
		case w := <-dirDone:
			app.backupStorage.mu.Unlock()
			t.Fatalf("directory save returned before the scan was released: %d %s", w.Code, w.Body.String())
		case <-time.After(scanStall):
		}

		// 在目录变更扫描暂停期间，另一请求修改非目录字段必须立即成功（证明没有持 configPersistMu 扫盘）。
		otherDone := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			otherDone <- historyRequest(t, app, h, http.MethodPost, "/api/save-config/CONTROL", map[string]any{
				"min_battery_level": 44,
			})
		}()
		select {
		case wOther := <-otherDone:
			if wOther.Code != http.StatusOK {
				app.backupStorage.mu.Unlock()
				t.Fatalf("concurrent non-dir save failed: %d %s", wOther.Code, wOther.Body.String())
			}
		case <-time.After(2 * time.Second):
			app.backupStorage.mu.Unlock()
			t.Fatal("concurrent non-dir save was blocked by configPersistMu during sealing scan")
		}

		app.backupStorage.mu.Unlock()
		wDir := <-dirDone
		if wDir.Code != http.StatusOK {
			t.Fatalf("directory save failed: %d %s", wDir.Code, wDir.Body.String())
		}
		if app.configs["CONTROL"].BackupDirectory != newDir {
			t.Fatalf("backup_directory = %s, want %s", app.configs["CONTROL"].BackupDirectory, newDir)
		}
		if app.configs["CONTROL"].MinBatteryLevel != 44 {
			t.Fatalf("concurrent edit lost on merge: min_battery_level = %d, want 44", app.configs["CONTROL"].MinBatteryLevel)
		}
	})

	// 本地的策略准入扫盘在处理函数里做，prepareHistoryPolicyChange 只在配置锁内看内存状态，所以这里从接口进。
	t.Run("history policy preview does not hold configPersistMu during scan", func(t *testing.T) {
		app, h, _ := historyHTTPFixture(t)
		app.devices["OTHER"] = &device{UDID: "OTHER", Name: "Other Phone", IsOnline: true, Connection: connectionTypeDesc(connectTypeUSB), BatteryLevel: 90, IsCharging: true, BatteryKnown: true, ChargingKnown: true}
		app.configs["OTHER"] = app.defaultBackupConfig("OTHER", "Other Phone")
		app.configs["OTHER"].RegistrationState = registrationRegistered

		app.backupStorage.mu.Lock()
		policyDone := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			policyDone <- historyRequest(t, app, h, http.MethodPost, "/api/backup-history/CONTROL/policy-preview", map[string]any{
				"policy": map[string]any{"enabled": true, "count": 4},
			})
		}()
		select {
		case w := <-policyDone:
			app.backupStorage.mu.Unlock()
			t.Fatalf("policy preview returned before the scan was released: %d %s", w.Code, w.Body.String())
		case <-time.After(scanStall):
		}

		// 跨设备配置保存必须立刻完成，不被 policy 扫描阻塞。
		saveDone := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			saveDone <- historyRequest(t, app, h, http.MethodPost, "/api/save-config/OTHER", map[string]any{
				"min_battery_level": 55,
			})
		}()
		select {
		case w := <-saveDone:
			if w.Code != http.StatusOK {
				app.backupStorage.mu.Unlock()
				t.Fatalf("cross-device config save failed: %d %s", w.Code, w.Body.String())
			}
		case <-time.After(2 * time.Second):
			app.backupStorage.mu.Unlock()
			t.Fatal("history policy preview held configPersistMu during sealing scan")
		}

		app.backupStorage.mu.Unlock()
		if w := <-policyDone; w.Code != http.StatusOK {
			t.Fatalf("policy preview after scan = %d %s", w.Code, w.Body.String())
		}
	})
}

func TestPrepareBackupHistoryDefensiveRejectionKeepsJobStoreValid(t *testing.T) {
	app, _, point := historyHTTPFixture(t)
	jobsDir := filepath.Join(app.paths.ConfigsRoot, "jobs")
	jobStore := openJobTestStore(t, jobsDir, defaultBackupJobLimits())
	app.backupJobRecords = jobStore

	// 先通过准入登记任务，再在 prepareBackupHistory 前写入 sealing 事务，触发防御性延迟拒绝。
	job, err := app.beginBackupJob("CONTROL", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	store, err := app.backupStorage.store(point.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	stagePendingSealingWork(t, app, "CONTROL", store, point, "defensive-reject")

	err = app.runBackupJob(job)
	if err == nil {
		t.Fatal("expected defensive sealing rejection in prepareBackupHistory")
	}
	var translated *i18n.Error
	if !errors.As(err, &translated) || translated.Code != i18n.HistoryPendingWork {
		t.Fatalf("expected api.history_pending_work, got %v", err)
	}

	app.mu.RLock()
	opState := app.deviceOperationStates["CONTROL"]
	app.mu.RUnlock()
	if opState.BackupErrorCode != "storage_unavailable" || opState.LastBackupMessageCode != i18n.HistoryPendingWork {
		t.Fatalf("unexpected operation state: code=%s msg=%s", opState.BackupErrorCode, opState.LastBackupMessageCode)
	}

	syncJobs(t, jobStore)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := jobStore.close(ctx); err != nil {
		t.Fatal(err)
	}
	app.backupJobRecords = nil

	// 重新打开 backupJobStore，确认落盘记录完全符合白名单且无 Truncated / 隔离文件。
	reloaded := openJobTestStore(t, jobsDir, defaultBackupJobLimits())
	summary, events, ok := reloaded.events(job.id, 0, 100)
	if !ok {
		t.Fatal("expected persisted job record after reload")
	}
	if summary.ErrorCode != "storage_unavailable" || summary.Truncated || len(events) == 0 {
		t.Fatalf("unexpected reloaded job record: summary=%+v events=%d", summary, len(events))
	}
	entries, err := os.ReadDir(jobsDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "corrupt") || strings.Contains(entry.Name(), "quarantine") {
			t.Fatalf("unexpected quarantined job file: %s", entry.Name())
		}
	}
}

func TestEmptyEpochRejectsOpenedStoreBusyOnDisablePolicyPut(t *testing.T) {
	app, h, point := historyHTTPFixture(t)
	store, err := app.backupStorage.store(point.StoreID)
	if err != nil {
		t.Fatal(err)
	}

	// 清空 EpochID 模拟仅登记了已打开 Store 但无纪元的状态，先签发合法关闭历史预览 token。
	app.backupStorage.mu.Lock()
	delete(app.backupStorage.locations.Devices, "CONTROL")
	app.backupStorage.mu.Unlock()

	wPre := historyRequest(t, app, h, http.MethodPost, "/api/backup-history/CONTROL/policy-preview", map[string]any{
		"policy": map[string]any{"enabled": false, "count": 2},
	})
	if wPre.Code != http.StatusOK {
		t.Fatalf("initial disable preview failed: %d %s", wPre.Code, wPre.Body.String())
	}
	var preResp map[string]any
	if err := json.Unmarshal(wPre.Body.Bytes(), &preResp); err != nil {
		t.Fatal(err)
	}
	token, _ := preResp["token"].(string)
	if token == "" {
		t.Fatalf("missing preview token: %+v", preResp)
	}

	// 持有读租约并让已打开 Store 进入 uncertain：此时 PUT /policy 尝试在线恢复会得到 ErrBusy，
	// 空纪元例外绝不能放行已打开 Store 的恢复失败。
	lease, err := store.Acquire(point.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()

	work, err := store.NewWork("empty-epoch-busy")
	if err != nil {
		t.Fatal(err)
	}
	writeHistoryBackup(t, work.Directory, "finished", "busy-payload")
	descPath := filepath.Join(filepath.Dir(filepath.Dir(work.Parent)), "descriptors", work.ID+".json")
	if err := os.Mkdir(descPath, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Commit(context.Background(), work.ID, point); !errors.Is(err, backupstore.ErrUncertain) {
		t.Fatalf("expected ErrUncertain, got %v", err)
	}
	if err := os.Remove(descPath); err != nil {
		t.Fatal(err)
	}

	wPut := historyRequest(t, app, h, http.MethodPut, "/api/backup-history/CONTROL/policy", map[string]any{
		"policy": map[string]any{"enabled": false, "count": 2},
		"token":  token,
	})
	// 本地与上游的差别：开关切换是先存“待切换”再异步执行，接口返回 202（上游同步返回 409 api.busy，配置不动）。
	// 要点不变：已打开的库恢复不了时，空纪元例外不能让这次关闭历史算作完成。
	if wPut.Code != http.StatusAccepted {
		t.Fatalf("empty-epoch PUT with busy opened store = %d %s, want 202", wPut.Code, wPut.Body.String())
	}
	state, code := waitHistoryPolicyRun(t, app, "CONTROL")
	if state != "failed" {
		t.Fatalf("empty-epoch disable with busy opened store ended as state=%q code=%q, want failed", state, code)
	}

	app.mu.RLock()
	cfg := cloneBackupConfig(app.configs["CONTROL"])
	app.mu.RUnlock()
	if !cfg.HistoryPolicyPending {
		t.Fatalf("disable must stay pending after busy rejection: enabled=%v pending=%v", cfg.History.Enabled, cfg.HistoryPolicyPending)
	}

	// 额外覆盖启动阶段：Open 成功但 Recover 失败（磁盘上存在真实库且有异常事务/描述符）时，
	// 即使无纪元也不允许空纪元例外放行关闭历史。
	_ = lease.Close()
	strayDesc := filepath.Join(filepath.Dir(filepath.Dir(work.Parent)), "descriptors", work.ID+".json")
	if err := os.WriteFile(strayDesc, []byte(`{"bad":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	app.backupStorage.mu.Lock()
	delete(app.backupStorage.locations.Devices, "CONTROL")
	if err := app.backupStorage.save(); err != nil {
		app.backupStorage.mu.Unlock()
		t.Fatal(err)
	}
	app.backupStorage.mu.Unlock()
	restartBackupStorage(t, app)

	wPreview := historyRequest(t, app, h, http.MethodPost, "/api/backup-history/CONTROL/policy-preview", map[string]any{
		"policy": map[string]any{"enabled": false, "count": 2},
	})
	if wPreview.Code != http.StatusServiceUnavailable {
		t.Fatalf("empty-epoch preview with startup Recover failure = %d %s, want 503", wPreview.Code, wPreview.Body.String())
	}
	var previewResp map[string]any
	if err := json.Unmarshal(wPreview.Body.Bytes(), &previewResp); err != nil {
		t.Fatal(err)
	}
	if previewResp["code"] != i18n.HistoryUnavailable || previewResp["error_code"] != "history_unavailable" {
		t.Fatalf("unexpected 503 payload: %+v", previewResp)
	}
}

func TestMultiStoreAdmissionAggregatesDeterministicallyAcrossStoreIDs(t *testing.T) {
	// 交换两份 Store ID 顺序（一个为在线恢复 ErrBusy，一个为启动缺盘 os.ErrNotExist），
	// 验证准入聚合按原因优先级稳定返回 503 api.history_unavailable，不依赖随机 Store ID 排序。
	for _, tc := range []struct {
		name      string
		missingID string
	}{
		{name: "missing_id_sorts_before_busy_store", missingID: "00000000000000000000000000000001"},
		{name: "missing_id_sorts_after_busy_store", missingID: "fffffffffffffffffffffffffffffffe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, h, point := historyHTTPFixture(t)
			store, err := app.backupStorage.store(point.StoreID)
			if err != nil {
				t.Fatal(err)
			}
			lease, err := store.Acquire(point.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Close()

			work, err := store.NewWork("multi-store-busy")
			if err != nil {
				t.Fatal(err)
			}
			writeHistoryBackup(t, work.Directory, "finished", "busy")
			descPath := filepath.Join(filepath.Dir(filepath.Dir(work.Parent)), "descriptors", work.ID+".json")
			if err := os.Mkdir(descPath, 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Commit(context.Background(), work.ID, point); !errors.Is(err, backupstore.ErrUncertain) {
				t.Fatalf("expected ErrUncertain, got %v", err)
			}
			if err := os.Remove(descPath); err != nil {
				t.Fatal(err)
			}

			app.backupStorage.mu.Lock()
			app.backupStorage.locations.Stores = append(app.backupStorage.locations.Stores, historyLocation{
				ID:   tc.missingID,
				UDID: "CONTROL",
				Path: filepath.Join(app.paths.BackupsRoot, ".iosbackup-history", "v1", "missing-"+tc.name),
			})
			app.backupStorage.unavailable[tc.missingID] = os.ErrNotExist
			app.backupStorage.mu.Unlock()

			// 本地与上游的差别：开始备份的同步预检只拦确认待整理的备份，库不可用时返回 202。
			// 所以这里先直接验聚合函数，再从走全量准入的策略预览接口进。
			admissionErr := app.checkDeviceSealingAdmission(context.Background(), "CONTROL", false, true)
			var translated *i18n.Error
			if !errors.As(admissionErr, &translated) || translated.Code != i18n.HistoryUnavailable {
				t.Fatalf("checkDeviceSealingAdmission = %v, want %s", admissionErr, i18n.HistoryUnavailable)
			}
			w := historyRequest(t, app, h, http.MethodPost, "/api/backup-history/CONTROL/policy-preview", map[string]any{
				"policy": map[string]any{"enabled": true, "count": 2},
			})
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d %s, want 503", w.Code, w.Body.String())
			}
			var payload map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			if payload["code"] != i18n.HistoryUnavailable || payload["error_code"] != "history_unavailable" {
				t.Fatalf("unexpected payload: %+v", payload)
			}
		})
	}
}
