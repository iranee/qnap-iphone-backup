//go:build linux

package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
	"iphonebackup/internal/persistence"
)

// 解出错误响应里的长码和短码
func localSealingCodes(t *testing.T, rr *httptest.ResponseRecorder) (code, short string) {
	t.Helper()
	var body struct {
		Code      string `json:"code"`
		ErrorCode string `json:"error_code"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是 JSON：%v %s", err, rr.Body.String())
	}
	return body.Code, body.ErrorCode
}

// 断言接口返回 409 和指定错误码
func localSealingWantConflict(t *testing.T, rr *httptest.ResponseRecorder, want, wantShort string) {
	t.Helper()
	code, short := localSealingCodes(t, rr)
	if rr.Code != http.StatusConflict || code != want || short != wantShort {
		t.Fatalf("期望 409 %s/%s，实际 %d %s/%s %s", want, wantShort, rr.Code, code, short, rr.Body.String())
	}
}

// 读出事务文件里的阶段和显式删除标记
func localSealingTransaction(t *testing.T, app *application, storeID, workID string) (phase string, explicit, exists bool) {
	t.Helper()
	root, ok := app.backupStorage.storePath(storeID)
	if !ok {
		t.Fatalf("找不到存储库 %s", storeID)
	}
	data, err := os.ReadFile(filepath.Join(root, "transactions", workID+".json"))
	if os.IsNotExist(err) {
		return "", false, false
	}
	if err != nil {
		t.Fatal(err)
	}
	var tx struct {
		Phase          string `json:"phase"`
		ExplicitDelete bool   `json:"explicit_delete"`
	}
	if err = json.Unmarshal(data, &tx); err != nil {
		t.Fatal(err)
	}
	return tx.Phase, tx.ExplicitDelete, true
}

// 按状态列出某设备的备份点 ID
func localSealingPointIDs(t *testing.T, app *application, state string) []string {
	t.Helper()
	var ids []string
	for id, p := range historyPoints(t, app) {
		if p.State == state {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

func localSealingLastBackup(app *application) time.Time {
	app.mu.RLock()
	defer app.mu.RUnlock()
	return app.configs["CONTROL"].LastBackup
}

// 情形 1：1.2.0 留下的 sealing 事务在重启后自动发布为待确认点
func TestLocalSealingLegacy120WorkPublishesAsPendingAfterRestart(t *testing.T) {
	app, h, oldPoint := historyHTTPFixture(t)
	store, err := app.backupStorage.store(oldPoint.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	work, err := store.NewWork("legacy-v120-job")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(work.Directory, 0700); err != nil {
		t.Fatal(err)
	}
	writeHistoryBackup(t, work.Directory, "finished", "legacy-v120-payload")
	before := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Second)
	app.mu.Lock()
	app.configs["CONTROL"].LastBackup = before
	app.mu.Unlock()
	now := time.Now().UTC().Add(-time.Minute)
	// 1.2.0 形态：BytesKnown 为真，Reason 为空
	legacy := backupstore.Point{
		ID: work.ID, StoreID: oldPoint.StoreID, UDID: "CONTROL", Generation: oldPoint.Generation, EpochID: oldPoint.EpochID,
		JobID: "legacy-v120-job", CompletedAt: now, CommittedAt: now,
		Day: now.In(app.deploymentLocation()).Format("2006-01-02"), Timezone: app.deploymentLocation().String(),
		State: "normal", Bytes: 1234, BytesKnown: true,
		Check: backupstore.Check{State: "passed", Scope: "quick", CheckedAt: now},
	}
	root, ok := app.backupStorage.storePath(oldPoint.StoreID)
	if !ok {
		t.Fatal("找不到存储库路径")
	}
	payload, err := json.Marshal(map[string]any{"schema": 1, "id": work.ID, "store_id": oldPoint.StoreID, "job_id": "legacy-v120-job", "phase": "sealing", "point": legacy})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "transactions", work.ID+".json"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	// 登记里没有任何引用指向它
	app.backupStorage.mu.Lock()
	owned := app.backupStorage.historyWorkOwnedUnsafe("CONTROL", oldPoint.StoreID, work.ID)
	app.backupStorage.mu.Unlock()
	if owned {
		t.Fatal("夹具错误：遗留事务不应被登记引用")
	}

	// 启动恢复返回空错误时 bootstrap 把状态置为 ready，否则置为 degraded
	app.closeBackupIndex()
	if err = app.backupStorage.close(); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	app.backupStorage = nil
	app.mu.Unlock()
	if historyErr := app.recoverBackupStorage(context.Background()); historyErr != nil {
		t.Fatalf("遗留 sealing 事务让启动恢复失败，状态会变成 degraded：%v", historyErr)
	}
	if app.backupStorage == nil {
		t.Fatal("启动后存储不可用")
	}
	op := app.sealingOperationSnapshot("CONTROL")
	if op == nil || op.State != sealingStateQueued || op.WorkID != work.ID || op.CanDiscard {
		t.Fatalf("启动后应登记为排队续做且不可丢弃：%+v", op)
	}
	if rr := historyRequest(t, app, h, http.MethodGet, "/api/backup-history/CONTROL", nil); rr.Code != http.StatusOK {
		t.Fatalf("启动后历史接口不可用：%d %s", rr.Code, rr.Body.String())
	}

	loopCtx, cancelLoop := context.WithCancel(context.Background())
	loopDone := make(chan struct{})
	go func() { defer close(loopDone); app.historySealingResumeLoop(loopCtx) }()
	t.Cleanup(func() { cancelLoop(); <-loopDone })
	waitCondition(t, 10*time.Second, "遗留事务自动发布", func() bool {
		return historyPoints(t, app)[work.ID].ID == work.ID && app.sealingOperationSnapshot("CONTROL") == nil
	})
	if p := historyPoints(t, app)[work.ID]; p.State != "pending" {
		t.Fatalf("遗留事务应发布为待确认点：%+v", p)
	}
	if _, _, exists := localSealingTransaction(t, app, oldPoint.StoreID, work.ID); exists {
		t.Fatal("发布后事务文件应已清除")
	}
	if got := localSealingLastBackup(app); !got.Equal(before) {
		t.Fatalf("待确认点不应推进最近备份时间：之前 %v 之后 %v", before, got)
	}
	if err = app.checkDeviceSealingAdmission(context.Background(), "CONTROL", false, true); err != nil {
		t.Fatalf("发布后不应再拦新备份：%v", err)
	}
}

// 方案 9.4：续做成功后的保留清理不把待确认点算进保留数量
func TestLocalSealingRetentionAfterResumeDoesNotCountPendingPoints(t *testing.T) {
	app, _, first := historyHTTPFixture(t)
	for _, payload := range []string{"second normal", "third normal"} {
		historyCommand(t, app, "finished", payload, 0, nil)
		if err := app.PerformBackup("CONTROL"); err != nil {
			t.Fatal(err)
		}
	}
	normal := localSealingPointIDs(t, app, "normal")
	if len(normal) != 3 {
		t.Fatalf("夹具错误：保留数量 3 应正好有 3 个正常点，实际 %v", normal)
	}
	store, err := app.backupStorage.store(first.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	base := historyPoints(t, app)[normal[0]]
	older := stageSealingWorkWithReason(t, store, base, "pending one", backupstore.SealingReasonSyncStarted, time.Now().UTC().Add(-2*time.Minute))
	app.runSealingResumePass(context.Background())
	if p := historyPoints(t, app)[older.ID]; p.State != "pending" {
		t.Fatalf("第一个续做结果应是待确认点：%+v", p)
	}
	// 待确认点不占名额，3 个正常点一个都不能少
	if got := localSealingPointIDs(t, app, "normal"); strings.Join(got, ",") != strings.Join(normal, ",") {
		t.Fatalf("待确认点挤掉了正常点：之前 %v 之后 %v", normal, got)
	}

	newer := stageSealingWorkWithReason(t, store, base, "pending two", backupstore.SealingReasonSyncStarted, time.Now().UTC().Add(-time.Minute))
	app.runSealingResumePass(context.Background())
	points := historyPoints(t, app)
	if p := points[newer.ID]; p.State != "pending" {
		t.Fatalf("第二个续做结果应是待确认点：%+v", p)
	}
	if got := localSealingPointIDs(t, app, "normal"); strings.Join(got, ",") != strings.Join(normal, ",") {
		t.Fatalf("第二个待确认点挤掉了正常点：之前 %v 之后 %v", normal, got)
	}
	// 同一代际只留最新的待确认点，更早的那个被清理
	if _, ok := points[older.ID]; ok {
		t.Fatalf("更早的待确认点应被保留清理删掉：%+v", points[older.ID])
	}
	if got := localSealingPointIDs(t, app, "pending"); len(got) != 1 || got[0] != newer.ID {
		t.Fatalf("应只剩最新的待确认点 %s，实际 %v", newer.ID, got)
	}
}

// 受保护的 sealing 事务：协调器看不见，不拦新备份，暂停重试丢弃都被拒，盘上一个文件不少
func localSealingAssertProtected(t *testing.T, app *application, h http.Handler, storeID, workID string) {
	t.Helper()
	root, ok := app.backupStorage.storePath(storeID)
	if !ok {
		t.Fatalf("找不到存储库 %s", storeID)
	}
	if op := app.sealingOperationSnapshot("CONTROL"); op != nil {
		t.Fatalf("受保护事务不应登记为待整理：%+v", op)
	}
	scan, err := app.backupStorage.scanSealingWork(context.Background(), "CONTROL", false)
	if err != nil || len(scan.Sealing) != 0 || len(scan.StagedWork) != 0 || len(scan.PendingDiscard) != 0 {
		t.Fatalf("受保护事务进了候选：%+v %v", scan, err)
	}
	if err = app.checkDeviceSealingAdmission(context.Background(), "CONTROL", false, true); err != nil {
		t.Fatalf("受保护事务拦住了新备份：%v", err)
	}
	if !app.schedulerSealingReady("CONTROL") {
		t.Fatal("受保护事务拦住了定时备份")
	}
	unchanged := currentMediaUnchanged(t, root)
	app.runSealingResumePass(context.Background())
	if op := app.sealingOperationSnapshot("CONTROL"); op != nil {
		t.Fatalf("续做扫描把受保护事务登记成了待整理：%+v", op)
	}
	rr := historyRequest(t, app, h, http.MethodGet, "/api/backup-history/CONTROL", nil)
	var view map[string]any
	if err = json.Unmarshal(rr.Body.Bytes(), &view); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("历史接口：%d %v %s", rr.Code, err, rr.Body.String())
	}
	if view["sealing_operation"] != nil || view["discardable_work_id"] != nil || view["can_pause_sealing"] == true || view["can_retry_sealing"] == true {
		t.Fatalf("历史接口不应给出整理保存操作：%s", rr.Body.String())
	}
	rr = historyRequest(t, app, h, http.MethodPost, "/api/backup-history/CONTROL/sealing-pause", map[string]any{"attempt_id": workID})
	localSealingWantConflict(t, rr, i18n.HistoryConflict, "")
	rr = historyRequest(t, app, h, http.MethodPost, "/api/backup-history/CONTROL/sealing-retry", map[string]any{"work_id": workID})
	localSealingWantConflict(t, rr, i18n.HistoryConflict, "")
	rr = historyRequest(t, app, h, http.MethodDelete, "/api/backup-history/CONTROL/sealing/"+workID, map[string]any{"confirm": workID})
	localSealingWantConflict(t, rr, i18n.HistorySealingNotDiscardable, strings.TrimPrefix(i18n.HistorySealingNotDiscardable, "api."))
	// 丢弃被拒是同步返回的，等所有后台协程退出后再核对盘面
	app.sealingWorkers.Wait()
	if phase, explicit, exists := localSealingTransaction(t, app, storeID, workID); !exists || phase != "sealing" || explicit {
		t.Fatalf("受保护事务被改动：存在=%v 阶段=%q 显式删除=%v", exists, phase, explicit)
	}
	unchanged()
}

// 让旧版目录的迁移提交停在 sealing，事务由 MigratingWork 引用
func localSealingMigratingFixture(t *testing.T) (*application, http.Handler, string, uint64, historyDeviceState) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Fatal("root 下目录权限拦不住写入，造不出停在 sealing 的迁移事务")
	}
	a := historyTestApp(t)
	legacy, inode := historyLegacyFixture(t, a)
	descriptors := ""
	registry := a.generationRegistry()
	registry.write = func(path string, data []byte, mode os.FileMode) error {
		if descriptors == "" {
			st, err := a.backupStorage.deviceState("CONTROL")
			if err != nil {
				return err
			}
			if st.MigratingWork == "" {
				return persistence.WriteFileAtomic(path, data, mode)
			}
			storePath, err := a.backupStorage.historyStorePath(st.MigratingStore)
			if err != nil {
				return err
			}
			descriptors = filepath.Join(storePath, "descriptors")
			if err = os.Chmod(descriptors, 0500); err != nil {
				return err
			}
		}
		return persistence.WriteFileAtomic(path, data, mode)
	}
	t.Cleanup(func() {
		if descriptors != "" {
			_ = os.Chmod(descriptors, 0700)
		}
	})
	if err := a.applyHistoryPolicy(context.Background(), "CONTROL", historyEnabledPolicy, nil); !errors.Is(err, backupstore.ErrUncertain) || descriptors == "" {
		t.Fatalf("迁移提交没有停在 sealing：%v", err)
	}
	registry.write = nil
	if err := os.Chmod(descriptors, 0700); err != nil {
		t.Fatal(err)
	}
	st, parent := historyMigratingWorkDir(t, a)
	if phase := historyMigratingPhase(t, a); phase != "sealing" {
		t.Fatalf("迁移事务阶段是 %q，应为 sealing", phase)
	}
	if got := historyInode(t, filepath.Join(parent, "CONTROL", "payload")); got != inode {
		t.Fatal("夹具错误：迁移来源不是原来的文件")
	}
	if err := a.initializeSecurity(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.closeHistoryHTTP)
	return a, a.setupRoutes(), legacy, inode, st
}

// 情形 2、4：被 MigratingWork 引用的 sealing 事务
func TestLocalSealingMigratingWorkIsNotSealingCandidate(t *testing.T) {
	t.Run("重启后不进候选且拒绝暂停重试丢弃", func(t *testing.T) {
		a, h, _, inode, st := localSealingMigratingFixture(t)
		historyRestart(t, a)
		localSealingAssertProtected(t, a, h, st.MigratingStore, st.MigratingWork)
		now, parent := historyMigratingWorkDir(t, a)
		if now.MigratingStore != st.MigratingStore || now.MigratingWork != st.MigratingWork {
			t.Fatalf("迁移引用被改动：%+v", now)
		}
		if got := historyInode(t, filepath.Join(parent, "CONTROL", "payload")); got != inode || len(historyPoints(t, a)) != 0 {
			t.Fatalf("迁移的唯一来源被改动或被提前发布：inode %d/%d 点数 %d", got, inode, len(historyPoints(t, a)))
		}
	})
	t.Run("策略重试仍能把迁移做完", func(t *testing.T) {
		a, h, legacy, inode, st := localSealingMigratingFixture(t)
		if err := a.saveHistoryPolicy("CONTROL", historyEnabledPolicy, true); err != nil {
			t.Fatal(err)
		}
		historyRestart(t, a)
		// 关索引时历史服务一并关闭，真实重启后的进程里它是新建的
		a.mu.Lock()
		a.historyHTTP = nil
		a.mu.Unlock()
		rr := historyRequest(t, a, h, http.MethodPost, "/api/backup-history/CONTROL/policy-retry", map[string]any{})
		if rr.Code != http.StatusAccepted {
			t.Fatalf("策略重试被拦：%d %s", rr.Code, rr.Body.String())
		}
		if state, code := waitHistoryPolicyRun(t, a, "CONTROL"); state != "succeeded" {
			t.Fatalf("策略重试没有做完：%s %s", state, code)
		}
		assertHistoryLegacyMoved(t, a, legacy, inode)
		if _, _, exists := localSealingTransaction(t, a, st.MigratingStore, st.MigratingWork); exists {
			t.Fatal("迁移完成后事务文件应已清除")
		}
		if now, err := a.backupStorage.deviceState("CONTROL"); err != nil || now.MigratingWork != "" || !now.MigrationDone {
			t.Fatalf("迁移引用没有解除：%+v %v", now, err)
		}
	})
	t.Run("新备份不被拦", func(t *testing.T) {
		a, _, legacy, inode, st := localSealingMigratingFixture(t)
		historyRestart(t, a)
		historyCommand(t, a, "finished", "after migration", 0, nil)
		if err := a.PerformBackup("CONTROL"); err != nil {
			t.Fatalf("停在 sealing 的迁移事务拦住了新备份：%v", err)
		}
		// 备份先把迁移做完再写新版本，旧数据作为一个正常点保留
		if _, err := os.Lstat(legacy); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("旧目录应已移入版本库：%v", err)
		}
		if now, err := a.backupStorage.deviceState("CONTROL"); err != nil || now.MigratingWork != "" || !now.MigrationDone {
			t.Fatalf("迁移引用没有解除：%+v %v", now, err)
		}
		if _, _, exists := localSealingTransaction(t, a, st.MigratingStore, st.MigratingWork); exists {
			t.Fatal("迁移完成后事务文件应已清除")
		}
		contents := map[string]uint64{}
		for id, p := range historyPoints(t, a) {
			if p.State != "normal" {
				t.Fatalf("备份点 %s 状态是 %q", id, p.State)
			}
			lease, err := a.backupStorage.stores[p.StoreID].Acquire(id)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(lease.Directory, "payload"))
			if err != nil {
				lease.Close()
				t.Fatal(err)
			}
			contents[string(data)] = historyInode(t, filepath.Join(lease.Directory, "payload"))
			lease.Close()
		}
		if len(contents) != 2 || contents["legacy"] != inode || contents["after migration"] == 0 {
			t.Fatalf("应有旧数据和新备份两个版本且旧数据仍是原文件：%v 原 inode %d", contents, inode)
		}
	})
}

// 情形 5：丢弃做到一半重启，启动成功并自动把剩下的删完
func TestLocalSealingInterruptedDiscardFinishesAfterRestart(t *testing.T) {
	app, h, oldPoint := historyHTTPFixture(t)
	store, err := app.backupStorage.store(oldPoint.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	work := stageSealingWorkWithReason(t, store, oldPoint, "half discarded payload", backupstore.SealingReasonSyncWritebackFailed, time.Now().UTC().Add(-time.Minute))
	root, _ := app.backupStorage.storePath(oldPoint.StoreID)
	workRoot := filepath.Join(root, "work", work.ID)
	// 超深目录让丢弃停在删目录那一步，事务已降级为带显式删除标记的 work
	deep := filepath.Join(work.Directory, "deep-fail")
	cur := deep
	for i := 0; i < 136; i++ {
		cur = filepath.Join(cur, "d")
	}
	if err = os.MkdirAll(cur, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(deep) })
	if err = store.DiscardSealingWork(context.Background(), work.ID); err == nil {
		t.Fatal("夹具错误：丢弃应在删目录时失败")
	}
	if phase, explicit, exists := localSealingTransaction(t, app, oldPoint.StoreID, work.ID); !exists || phase != "work" || !explicit {
		t.Fatalf("夹具错误：事务应停在带显式删除标记的 work：存在=%v 阶段=%q 显式删除=%v", exists, phase, explicit)
	}
	if err = os.RemoveAll(deep); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(workRoot); err != nil {
		t.Fatalf("夹具错误：工作目录应还在：%v", err)
	}
	before := localSealingLastBackup(app)

	// 启动恢复返回空错误时状态是 ready，不会因为这个事务变成 degraded
	app.closeBackupIndex()
	if err = app.backupStorage.close(); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	app.backupStorage, app.historyHTTP = nil, nil
	app.mu.Unlock()
	if historyErr := app.recoverBackupStorage(context.Background()); historyErr != nil {
		t.Fatalf("丢弃到一半的事务让启动恢复失败：%v", historyErr)
	}
	if rr := historyRequest(t, app, h, http.MethodGet, "/api/backup-history/CONTROL", nil); rr.Code != http.StatusOK {
		t.Fatalf("启动后历史接口不可用：%d %s", rr.Code, rr.Body.String())
	}
	// 删完之前仍按待整理工作拦新备份
	var pending *i18n.Error
	if err = app.checkDeviceSealingAdmission(context.Background(), "CONTROL", false, true); !errors.As(err, &pending) || pending.Code != i18n.HistoryPendingWork {
		t.Fatalf("删完之前应拦新备份：%v", err)
	}

	loopCtx, cancelLoop := context.WithCancel(context.Background())
	loopDone := make(chan struct{})
	go func() { defer close(loopDone); app.historySealingResumeLoop(loopCtx) }()
	t.Cleanup(func() { cancelLoop(); <-loopDone })
	waitCondition(t, 10*time.Second, "续删完成", func() bool {
		_, _, exists := localSealingTransaction(t, app, oldPoint.StoreID, work.ID)
		_, statErr := os.Lstat(workRoot)
		return !exists && os.IsNotExist(statErr) && app.sealingOperationSnapshot("CONTROL") == nil
	})
	points := historyPoints(t, app)
	if _, published := points[work.ID]; published || len(points) != 1 || points[oldPoint.ID].State != "normal" {
		t.Fatalf("续删不应发布也不应动已有备份点：%+v", points)
	}
	if got := localSealingLastBackup(app); !got.Equal(before) {
		t.Fatalf("续删不应改最近备份时间：%v %v", before, got)
	}
	if err = app.checkDeviceSealingAdmission(context.Background(), "CONTROL", false, true); err != nil {
		t.Fatalf("续删完成后不应再拦新备份：%v", err)
	}
	historyCommand(t, app, "finished", "backup after discard", 0, nil)
	if err = app.PerformBackup("CONTROL"); err != nil {
		t.Fatalf("续删完成后新备份失败：%v", err)
	}
}

// 从历史接口和状态接口各取一次 sealing_operation
func localSealingOperations(t *testing.T, app *application, h http.Handler) (history, status *historySealingOperation) {
	t.Helper()
	rr := historyRequest(t, app, h, http.MethodGet, "/api/backup-history/CONTROL", nil)
	var view struct {
		SealingOperation *historySealingOperation `json:"sealing_operation"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("历史接口：%d %v %s", rr.Code, err, rr.Body.String())
	}
	rr = historyRequest(t, app, h, http.MethodGet, "/api/status", nil)
	var snapshot struct {
		Devices []struct {
			UDID             string                   `json:"udid"`
			SealingOperation *historySealingOperation `json:"sealing_operation"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &snapshot); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("状态接口：%d %v %s", rr.Code, err, rr.Body.String())
	}
	for _, device := range snapshot.Devices {
		if device.UDID == "CONTROL" {
			status = device.SealingOperation
		}
	}
	return view.SealingOperation, status
}

// 情形 10：sealing_operation 带 job_id，前台与后台各验一次
func TestLocalSealingOperationCarriesJobID(t *testing.T) {
	t.Run("前台", func(t *testing.T) {
		app, h, oldPoint := historyHTTPFixture(t)
		store, err := app.backupStorage.store(oldPoint.StoreID)
		if err != nil {
			t.Fatal(err)
		}
		work := stageSealingWorkWithReason(t, store, oldPoint, "foreground job id", backupstore.SealingReasonTransferConfirmed, time.Now().UTC().Add(-time.Minute))
		st, err := app.backupStorage.deviceState("CONTROL")
		if err != nil {
			t.Fatal(err)
		}
		// 占住槽位让前台整理保存停在等待阶段
		app.backupStorage.slot <- struct{}{}
		held := true
		release := func() {
			if held {
				<-app.backupStorage.slot
				held = false
			}
		}
		defer release()
		job := &backupJob{id: "bkp-0a1b2c3d4e5f", udid: "CONTROL", commandFinished: true, resultSet: true}
		app.mu.Lock()
		app.backupJobs["CONTROL"] = job
		app.backupInProgress["CONTROL"] = true
		app.mu.Unlock()
		t.Cleanup(func() {
			app.mu.Lock()
			delete(app.backupJobs, "CONTROL")
			delete(app.backupInProgress, "CONTROL")
			app.mu.Unlock()
		})
		run := &backupHistoryRun{active: true, store: store, state: st, work: work, generation: oldPoint.Generation}
		check := &backupCheckResult{Kind: "quick", State: "passed", CompletedAt: time.Now().UTC()}
		done := make(chan struct{})
		go func() {
			defer close(done)
			app.runForegroundHistorySealing(job, run, check, time.Now().UTC())
		}()
		waitCondition(t, 5*time.Second, "前台整理保存运行", func() bool {
			op := app.sealingOperationSnapshot("CONTROL")
			return op != nil && op.State == sealingStateRunning
		})
		history, status := localSealingOperations(t, app, h)
		if history == nil || history.JobID != job.id || history.WorkID != work.ID || history.State != sealingStateRunning {
			t.Fatalf("历史接口的 sealing_operation 应带前台任务号 %s：%+v", job.id, history)
		}
		if status == nil || status.JobID != job.id || status.WorkID != work.ID {
			t.Fatalf("状态接口的 sealing_operation 应带前台任务号 %s：%+v", job.id, status)
		}
		// 放开槽位让它做完，发布的备份点带同一个任务号
		release()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("前台整理保存没有结束")
		}
		if p := historyPoints(t, app)[work.ID]; p.State != "normal" {
			t.Fatalf("前台整理保存应发布正常点：%+v", p)
		}
		if op := app.sealingOperationSnapshot("CONTROL"); op != nil {
			t.Fatalf("做完后不应再有 sealing_operation：%+v", op)
		}
	})
	t.Run("后台", func(t *testing.T) {
		app, h, oldPoint := historyHTTPFixture(t)
		store, err := app.backupStorage.store(oldPoint.StoreID)
		if err != nil {
			t.Fatal(err)
		}
		// 夹具用 sealing-pr2-job 建事务，后台路径的任务号来自事务里的 Point.JobID
		work := stageSealingWorkWithReason(t, store, oldPoint, "background job id", backupstore.SealingReasonTransferConfirmed, time.Now().UTC().Add(-time.Minute))
		staged, err := store.SealingWork()
		if err != nil || len(staged) != 1 || staged[0].JobID == "" {
			t.Fatalf("夹具错误：事务里应有任务号：%+v %v", staged, err)
		}
		jobID := staged[0].JobID
		restartBackupStorage(t, app)
		history, status := localSealingOperations(t, app, h)
		if history == nil || history.JobID != jobID || history.WorkID != work.ID || history.State != sealingStateQueued {
			t.Fatalf("排队时历史接口的 sealing_operation 应带任务号 %s：%+v", jobID, history)
		}
		if status == nil || status.JobID != jobID {
			t.Fatalf("排队时状态接口的 sealing_operation 应带任务号 %s：%+v", jobID, status)
		}
		// 占住槽位让后台续做停在运行状态，整体替换快照后任务号不能丢
		app.backupStorage.slot <- struct{}{}
		held := true
		release := func() {
			if held {
				<-app.backupStorage.slot
				held = false
			}
		}
		loopCtx, cancelLoop := context.WithCancel(context.Background())
		loopDone := make(chan struct{})
		go func() { defer close(loopDone); app.historySealingResumeLoop(loopCtx) }()
		t.Cleanup(func() { release(); cancelLoop(); <-loopDone })
		waitCondition(t, 5*time.Second, "后台整理保存运行", func() bool {
			op := app.sealingOperationSnapshot("CONTROL")
			return op != nil && op.State == sealingStateRunning
		})
		history, status = localSealingOperations(t, app, h)
		if history == nil || history.JobID != jobID || history.State != sealingStateRunning {
			t.Fatalf("运行时历史接口的 sealing_operation 应带任务号 %s：%+v", jobID, history)
		}
		if status == nil || status.JobID != jobID {
			t.Fatalf("运行时状态接口的 sealing_operation 应带任务号 %s：%+v", jobID, status)
		}
		release()
		waitCondition(t, 10*time.Second, "后台整理保存完成", func() bool {
			return app.sealingOperationSnapshot("CONTROL") == nil && historyPoints(t, app)[work.ID].State == "normal"
		})
		if p := historyPoints(t, app)[work.ID]; p.JobID != jobID {
			t.Fatalf("发布的备份点任务号应是 %s：%+v", jobID, p)
		}
	})
}

// 情形 11：整理保存正持有库锁时历史接口 1 秒内返回
func TestLocalSealingHistoryReadDoesNotWaitForRunningSealing(t *testing.T) {
	app, h, oldPoint := historyHTTPFixture(t)
	store, err := app.backupStorage.store(oldPoint.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	work := stageSealingWorkWithReason(t, store, oldPoint, "sealing holds the store lock", backupstore.SealingReasonTransferConfirmed, time.Now().UTC().Add(-time.Minute))
	restartBackupStorage(t, app)
	if store, err = app.backupStorage.store(oldPoint.StoreID); err != nil {
		t.Fatal(err)
	}
	app.backupStorage.slot <- struct{}{}
	slotHeld := true
	releaseSlot := func() {
		if slotHeld {
			<-app.backupStorage.slot
			slotHeld = false
		}
	}
	publishHeld := false
	releasePublish := func() {
		if publishHeld {
			app.statusPublishMu.Unlock()
			publishHeld = false
		}
	}
	loopCtx, cancelLoop := context.WithCancel(context.Background())
	loopDone := make(chan struct{})
	go func() { defer close(loopDone); app.historySealingResumeLoop(loopCtx) }()
	t.Cleanup(func() { releasePublish(); releaseSlot(); cancelLoop(); <-loopDone })
	waitCondition(t, 5*time.Second, "整理保存运行", func() bool {
		op := app.sealingOperationSnapshot("CONTROL")
		return op != nil && op.State == sealingStateRunning
	})
	// 卡住状态广播：提交过程的进度回调会停在广播上，此时提交仍持有库的操作锁
	app.statusPublishMu.Lock()
	publishHeld = true
	releaseSlot()
	waitCondition(t, 5*time.Second, "提交持有库锁", func() bool {
		_, scanErr := store.TryScanWork()
		return errors.Is(scanErr, backupstore.ErrBusy)
	})

	for _, url := range []string{"/api/backup-history/CONTROL", "/api/status"} {
		type reply struct {
			rr      *httptest.ResponseRecorder
			elapsed time.Duration
		}
		got := make(chan reply, 1)
		go func() {
			start := time.Now()
			rr := historyRequest(t, app, h, http.MethodGet, url, nil)
			got <- reply{rr, time.Since(start)}
		}()
		select {
		case r := <-got:
			if r.rr.Code != http.StatusOK || r.elapsed >= time.Second {
				t.Fatalf("%s 在整理保存运行中返回 %d 用时 %v", url, r.rr.Code, r.elapsed)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s 在整理保存运行中 1 秒内没有返回", url)
		}
	}
	history, _ := localSealingOperations(t, app, h)
	if history == nil || history.State != sealingStateRunning || history.WorkID != work.ID {
		t.Fatalf("运行中历史接口应给出 running 的 sealing_operation：%+v", history)
	}
	// 读接口返回之后提交仍卡在原处，说明它没有等锁
	if _, scanErr := store.TryScanWork(); !errors.Is(scanErr, backupstore.ErrBusy) {
		t.Fatalf("提交应仍持有库锁：%v", scanErr)
	}
	releasePublish()
	waitCondition(t, 10*time.Second, "整理保存完成", func() bool {
		return app.sealingOperationSnapshot("CONTROL") == nil && historyPoints(t, app)[work.ID].State == "normal"
	})
}

// 情形 7：历史状态为 paused 的任务记录重新载入后仍在
func TestLocalSealingPausedJobRecordSurvivesReload(t *testing.T) {
	root := filepath.Join(t.TempDir(), "records")
	limits := defaultBackupJobLimits()
	s := openJobTestStore(t, root, limits)
	job := jobFixture(1)
	s.start(job)
	s.activity(job.ID, backupProgressUpdate{LastActivityAt: jobTestNow, Phase: "receiving"}, jobTestNow)
	s.finish(job.ID, "succeeded", "", jobTestNow)
	// 与产品代码同一入口：整理保存被暂停时 setHistoryJobState 调的就是它
	s.setHistory(job.ID, "paused")
	syncJobs(t, s)
	if err := s.close(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, job.ID+".summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var onDisk backupJobSummary
	if err = json.Unmarshal(data, &onDisk); err != nil || onDisk.HistoryState != "paused" {
		t.Fatalf("盘上的任务摘要应记着 paused：%+v %v", onDisk, err)
	}
	if !validBackupJobSummary(onDisk) {
		t.Fatalf("paused 的任务摘要被判为无效，重新载入时会被丢掉：%+v", onDisk)
	}
	restored := openJobTestStore(t, root, limits)
	summary, events, ok := restored.events(job.ID, 0, 100)
	if !ok || summary.HistoryState != "paused" || summary.State != "succeeded" || len(events) == 0 {
		t.Fatalf("重新载入后任务记录丢失或状态变了：存在=%v %+v 事件数 %d", ok, summary, len(events))
	}
	if list := restored.list(job.UDID); len(list) != 1 || list[0].ID != job.ID || list[0].HistoryState != "paused" {
		t.Fatalf("重新载入后任务列表不对：%+v", list)
	}
}

// 情形 8：有待整理工作时切换存储位置、导入备份、忘记设备都被拒
func TestLocalSealingPendingWorkBlocksTransferImportAndForget(t *testing.T) {
	app, h, oldPoint := historyHTTPFixture(t)
	store, err := app.backupStorage.store(oldPoint.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	work := stageSealingWorkWithReason(t, store, oldPoint, "pending work blocks", backupstore.SealingReasonTransferConfirmed, time.Now().UTC().Add(-time.Minute))
	registryBefore := preservedWorkTestRegistry(t, app.backupStorage)
	short := strings.TrimPrefix(i18n.HistoryPendingWork, "api.")

	t.Run("切换存储位置", func(t *testing.T) {
		destination := filepath.Join(app.paths.BackupsRoot, "moved")
		rr := transferRouteStart(app, destination, false)
		localSealingWantConflict(t, rr, i18n.HistoryPendingWork, short)
		if runs, operations := transferRouteRuns(app); runs != 0 || operations != 0 {
			t.Fatalf("被拒的切换不应登记任务：%d %d", runs, operations)
		}
		if _, statErr := os.Lstat(destination); !os.IsNotExist(statErr) {
			t.Fatalf("被拒的切换不应建目标目录：%v", statErr)
		}
	})
	t.Run("导入备份", func(t *testing.T) {
		folder := filepath.Join(app.paths.BackupsRoot, "Old phone "+deviceFolderTail("CONTROL"))
		importTestStore(t, folder, "CONTROL", "normal", false)
		rr := historyRequest(t, app, h, http.MethodPost, "/api/backup-import/apply", map[string]string{"path": folder, "udid": "CONTROL"})
		localSealingWantConflict(t, rr, i18n.HistoryPendingWork, short)
	})
	t.Run("忘记设备", func(t *testing.T) {
		rr := historyRequest(t, app, h, http.MethodPost, "/api/forget-device/CONTROL", nil)
		localSealingWantConflict(t, rr, i18n.HistoryPendingWork, short)
		app.mu.RLock()
		cfg, removed := app.configs["CONTROL"], app.isDeviceRemovedUnsafe("CONTROL")
		app.mu.RUnlock()
		if cfg == nil || removed {
			t.Fatalf("被拒的忘记设备不应动设备配置：%+v 已移除=%v", cfg, removed)
		}
	})
	// 三次被拒之后待整理工作和登记都原样
	if phase, explicit, exists := localSealingTransaction(t, app, oldPoint.StoreID, work.ID); !exists || phase != "sealing" || explicit {
		t.Fatalf("待整理事务被改动：存在=%v 阶段=%q 显式删除=%v", exists, phase, explicit)
	}
	if after := preservedWorkTestRegistry(t, app.backupStorage); !reflect.DeepEqual(registryBefore, after) {
		t.Fatalf("存储登记被改动：之前 %+v 之后 %+v", registryBefore, after)
	}
}

// 情形 9：来源库里有 sealing 事务时底层拒绝持有，切换走不到克隆和登记 PreservedWork 那一步
func TestLocalSealingTransferRefusesStoreWithSealingWork(t *testing.T) {
	t.Run("底层拒绝持有带 sealing 事务的库", func(t *testing.T) {
		root := t.TempDir()
		ts, s, point, _ := transferCopyTestStore(t, root, "store with sealing work")
		if err := ts.Hold.Close(); err != nil {
			t.Fatal(err)
		}
		work := stageSealingWorkWithReason(t, s, point, "sealing during transfer", backupstore.SealingReasonTransferConfirmed, time.Now().UTC().Add(-time.Minute))
		unchanged := currentMediaUnchanged(t, filepath.Join(ts.Location.Path, "work", work.ID))
		hold, err := s.HoldTransfer(context.Background())
		if err == nil {
			_ = hold.Close()
			t.Fatal("带 sealing 事务的库现在可以被持有了，切换流程要先补上把这类事务登记进 PreservedWork")
		}
		if !errors.Is(err, backupstore.ErrUncertain) {
			t.Fatalf("持有应以需要恢复拒绝：%v", err)
		}
		unchanged()
		if sealing, err := s.SealingWork(); err != nil || len(sealing) != 1 || sealing[0].ID != work.ID {
			t.Fatalf("被拒后 sealing 事务应原样保留：%+v %v", sealing, err)
		}
	})
	t.Run("受保护事务所在的库切换被拒且数据不动", func(t *testing.T) {
		app, _, oldPoint := historyHTTPFixture(t)
		store, err := app.backupStorage.store(oldPoint.StoreID)
		if err != nil {
			t.Fatal(err)
		}
		work := stageSealingWorkWithReason(t, store, oldPoint, "preserved sealing during transfer", backupstore.SealingReasonTransferConfirmed, time.Now().UTC().Add(-time.Minute))
		ref := historyWorkReference{StoreID: oldPoint.StoreID, WorkID: work.ID}
		preservedWorkTestSave(t, app.backupStorage, []historyWorkReference{ref})
		root, _ := app.backupStorage.storePath(oldPoint.StoreID)
		unchanged := currentMediaUnchanged(t, filepath.Join(root, "work", work.ID))
		registryBefore := preservedWorkTestRegistry(t, app.backupStorage)
		// 事务在 PreservedWork 里，准入放行，拦下它的是底层的持有检查
		if err = app.sealingPendingWorkAdmission(context.Background(), "CONTROL"); err != nil {
			t.Fatalf("夹具错误：受保护事务不应触发准入：%v", err)
		}
		source, err := app.holdBackupTransferSource(context.Background(), "CONTROL")
		if err == nil {
			_ = source.Close()
			t.Fatal("带 sealing 事务的库现在可以被切换流程持有了，切换流程要先补上把这类事务登记进 PreservedWork")
		}
		if !errors.Is(err, backupstore.ErrUncertain) {
			t.Fatalf("切换应以需要恢复拒绝：%v", err)
		}
		assertTransferSourceIdle(t, app)
		unchanged()
		if phase, explicit, exists := localSealingTransaction(t, app, oldPoint.StoreID, work.ID); !exists || phase != "sealing" || explicit {
			t.Fatalf("被拒的切换改动了事务：存在=%v 阶段=%q 显式删除=%v", exists, phase, explicit)
		}
		if after := preservedWorkTestRegistry(t, app.backupStorage); !reflect.DeepEqual(registryBefore, after) {
			t.Fatalf("被拒的切换改动了存储登记：之前 %+v 之后 %+v", registryBefore, after)
		}
	})
}

// 情形 3、4：持久 PreservedWork 里的 sealing 事务
func TestLocalSealingPreservedWorkIsNotSealingCandidate(t *testing.T) {
	app, h, oldPoint := historyHTTPFixture(t)
	store, err := app.backupStorage.store(oldPoint.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	work := stageSealingWorkWithReason(t, store, oldPoint, "preserved sealing payload", backupstore.SealingReasonTransferConfirmed, time.Now().UTC().Add(-time.Minute))
	ref := historyWorkReference{StoreID: oldPoint.StoreID, WorkID: work.ID}
	preservedWorkTestSave(t, app.backupStorage, []historyWorkReference{ref})
	root, _ := app.backupStorage.storePath(oldPoint.StoreID)
	unchanged := currentMediaUnchanged(t, filepath.Join(root, "work", work.ID))
	before := localSealingLastBackup(app)

	restartBackupStorage(t, app)
	// 启动后登记和事务原样保留
	if loc := preservedWorkTestRegistry(t, app.backupStorage); len(loc.PreservedWork) != 1 || loc.PreservedWork[0] != ref {
		t.Fatalf("启动改动了 PreservedWork 登记：%+v", loc.PreservedWork)
	}
	localSealingAssertProtected(t, app, h, oldPoint.StoreID, work.ID)
	unchanged()
	if loc := preservedWorkTestRegistry(t, app.backupStorage); len(loc.PreservedWork) != 1 || loc.PreservedWork[0] != ref {
		t.Fatalf("接口调用改动了 PreservedWork 登记：%+v", loc.PreservedWork)
	}
	if _, published := historyPoints(t, app)[work.ID]; published {
		t.Fatal("受保护事务被发布成了备份点")
	}

	// 策略重试与新备份照常走通，受保护事务不受影响
	if err = app.saveHistoryPolicy("CONTROL", historyEnabledPolicy, true); err != nil {
		t.Fatal(err)
	}
	rr := historyRequest(t, app, h, http.MethodPost, "/api/backup-history/CONTROL/policy-retry", map[string]any{})
	if rr.Code != http.StatusAccepted {
		t.Fatalf("策略重试被拦：%d %s", rr.Code, rr.Body.String())
	}
	if state, code := waitHistoryPolicyRun(t, app, "CONTROL"); state != "succeeded" {
		t.Fatalf("策略重试没有做完：%s %s", state, code)
	}
	historyCommand(t, app, "finished", "backup beside preserved work", 0, nil)
	if err = app.PerformBackup("CONTROL"); err != nil {
		t.Fatalf("受保护事务拦住了新备份：%v", err)
	}
	if got := localSealingLastBackup(app); !got.After(before) {
		t.Fatalf("新备份没有推进最近备份时间：%v %v", before, got)
	}
	if phase, explicit, exists := localSealingTransaction(t, app, oldPoint.StoreID, work.ID); !exists || phase != "sealing" || explicit {
		t.Fatalf("新备份后受保护事务被改动：存在=%v 阶段=%q 显式删除=%v", exists, phase, explicit)
	}
	unchanged()
	if loc := preservedWorkTestRegistry(t, app.backupStorage); len(loc.PreservedWork) != 1 || loc.PreservedWork[0] != ref {
		t.Fatalf("新备份改动了 PreservedWork 登记：%+v", loc.PreservedWork)
	}
}
