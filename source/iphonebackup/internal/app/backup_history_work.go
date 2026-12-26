package app

import (
	"context"
	"errors"
	"fmt"
	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"
)

var (
	errHistoryPendingWork = errors.New("history sealing work pending")
)

func newHistoryAdmissionError(code string, cause error) error {
	err := i18n.NewError(code, nil)
	err.Cause = cause
	return err
}

func historyAdmissionHTTPStatus(err error) (status int, errorCode string, matched bool) {
	var translated *i18n.Error
	if !errors.As(err, &translated) {
		return 0, "", false
	}
	switch translated.Code {
	case i18n.HistoryPendingWork:
		return http.StatusConflict, "history_pending_work", true
	case i18n.HistoryUnavailable:
		return http.StatusServiceUnavailable, "history_unavailable", true
	default:
		return 0, "", false
	}
}

// writeHistoryAdmissionError 把准入错误写回请求方。有待整理保存的备份是 409，
// 备份历史暂不可用是 503，两者都带短码 error_code。其它准入错误按 409 返回。
func writeHistoryAdmissionError(w http.ResponseWriter, err error, fallbackCode string) {
	status := http.StatusConflict
	payload := operationErrorPayload(w, err, fallbackCode)
	if admissionStatus, code, ok := historyAdmissionHTTPStatus(err); ok {
		status = admissionStatus
		payload["error_code"] = code
	}
	writeJSON(w, status, payload)
}

// sealingPendingWorkAdmission 只在确认有待整理保存的备份时拦截，供后面另有独占检查或
// 不该被存储故障挡住的入口做同步预检。备份历史暂时读不出、库正被占用这些情况不在这里报错。
// 与 checkDeviceSealingAdmission 一样，禁止在持有 app.mu、backupStorage.mu 或 configPersistMu 时调用。
func (app *application) sealingPendingWorkAdmission(ctx context.Context, udid string) error {
	err := app.checkDeviceSealingAdmission(ctx, udid, false, true)
	var translated *i18n.Error
	if errors.As(err, &translated) && translated.Code == i18n.HistoryPendingWork {
		return err
	}
	return nil
}

type pendingDiscardRecord struct {
	StoreID string
	WorkID  string
}

type sealingWorkScan struct {
	EpochID              string
	Sealing              []backupstore.Point
	StagedWork           []stagedWorkRecord
	PendingDiscard       []pendingDiscardRecord
	RecoverableUncertain []string
	StartupUnavailable   map[string]error
	OpenStoreErrors      map[string]error
}

// historyWorkOwnedUnsafe 判断工作副本是否另有主人：被设备登记的生命周期引用
// （可写当前备份、已退役副本、迁移中的唯一来源）指着，或在持久保留清单 PreservedWork 里。
// 这类副本由迁移、策略切换和存储位置切换各自的路径负责，整理保存协调器一律不碰。
// storeID 为空表示不限定库：工作副本 ID 是随机数，跨库匹配只会更保守。调用方持 m.mu。
func (m *backupStorage) historyWorkOwnedUnsafe(udid, storeID, workID string) bool {
	if workID == "" {
		return false
	}
	match := func(s, w string) bool { return w == workID && (storeID == "" || s == storeID) }
	if st, ok := m.locations.Devices[udid]; ok {
		if match(st.WritableStore, st.WritableID) || match(st.RetiredStore, st.RetiredWork) || match(st.MigratingStore, st.MigratingWork) {
			return true
		}
	}
	for _, ref := range m.locations.PreservedWork {
		if match(ref.StoreID, ref.WorkID) {
			return true
		}
	}
	return false
}

// sealingWorkProtected 是本地独有的归属判定入口，禁止在持有 m.mu 或协调器锁时调用。
func (m *backupStorage) sealingWorkProtected(udid, storeID, workID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.historyWorkOwnedUnsafe(udid, storeID, workID)
}

// scanSealingWork 在释放 backupStorage.mu 后扫描该设备全部已登记 Store，
// 遵守锁顺序（禁止 backupStorage.mu → Store.*），单趟原子读取 transactions/ 并区分启动未打开与运行时故障。
// 本地增补：另有主人的事务（见 historyWorkOwnedUnsafe）不进 Sealing 与 PendingDiscard，
// 因此不进候选、不触发准入拦截，也不能被暂停、重试、丢弃。
func (m *backupStorage) scanSealingWork(ctx context.Context, udid string, allowRecover bool) (sealingWorkScan, error) {
	type target struct {
		id            string
		store         *backupstore.Store
		unavailable   error
		recoverFailed bool
		staged        []stagedWorkRecord
	}
	m.mu.Lock()
	if m.uncertain {
		m.mu.Unlock()
		return sealingWorkScan{}, backupstore.ErrUncertain
	}
	epochID := m.locations.Devices[udid].EpochID
	var targets []target
	for _, location := range m.locations.Stores {
		if location.UDID != udid {
			continue
		}
		var staged []stagedWorkRecord
		for _, rec := range m.stagedWork[location.ID] {
			if rec.UDID == "" {
				rec.UDID = udid
			}
			staged = append(staged, rec)
		}
		sort.Slice(staged, func(i, j int) bool { return staged[i].WorkID < staged[j].WorkID })
		targets = append(targets, target{
			id:            location.ID,
			store:         m.stores[location.ID],
			unavailable:   m.unavailable[location.ID],
			recoverFailed: m.recoverFailed[location.ID],
			staged:        staged,
		})
	}
	m.mu.Unlock()

	sort.Slice(targets, func(i, j int) bool { return targets[i].id < targets[j].id })
	scan := sealingWorkScan{EpochID: epochID}
	recordStartupUnavailable := func(id string, err error) {
		if scan.StartupUnavailable == nil {
			scan.StartupUnavailable = map[string]error{}
		}
		if err == nil {
			err = backupstore.ErrUncertain
		}
		scan.StartupUnavailable[id] = err
	}
	recordOpenError := func(id string, err error) {
		if scan.OpenStoreErrors == nil {
			scan.OpenStoreErrors = map[string]error{}
		}
		if err == nil {
			err = backupstore.ErrUncertain
		}
		scan.OpenStoreErrors[id] = err
	}
	for _, t := range targets {
		if t.unavailable != nil || t.store == nil {
			if t.recoverFailed {
				recordOpenError(t.id, t.unavailable)
			} else {
				recordStartupUnavailable(t.id, t.unavailable)
			}
			scan.StagedWork = append(scan.StagedWork, t.staged...)
			continue
		}
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				recordOpenError(t.id, err)
				scan.StagedWork = append(scan.StagedWork, t.staged...)
				continue
			}
		}
		var workScan backupstore.WorkScan
		var err error
		if allowRecover {
			workScan, err = t.store.ScanWork()
		} else {
			// 非独占探测使用非阻塞 TryScanWork，单次加锁扫描 transactions/，避免阻塞写准入与调度器。
			workScan, err = t.store.TryScanWork()
		}
		if errors.Is(err, backupstore.ErrUncertain) {
			if !allowRecover {
				scan.RecoverableUncertain = append(scan.RecoverableUncertain, t.id)
				scan.StagedWork = append(scan.StagedWork, t.staged...)
				continue
			}
			recCtx := ctx
			if recCtx == nil {
				recCtx = context.Background()
			}
			if _, recErr := t.store.Recover(recCtx); recErr != nil {
				recordOpenError(t.id, recErr)
				scan.StagedWork = append(scan.StagedWork, t.staged...)
				continue
			}
			workScan, err = t.store.ScanWork()
		}
		if err != nil {
			recordOpenError(t.id, err)
			scan.StagedWork = append(scan.StagedWork, t.staged...)
			continue
		}
		// 归属在读完事务目录之后判定，与登记落盘的先后无关：登记先于事务产生，读到的引用只会更全。
		m.mu.Lock()
		for _, p := range workScan.Sealing {
			if !m.historyWorkOwnedUnsafe(udid, t.id, p.ID) {
				scan.Sealing = append(scan.Sealing, p)
			}
		}
		for _, id := range workScan.PendingDiscard {
			if !m.historyWorkOwnedUnsafe(udid, t.id, id) {
				scan.PendingDiscard = append(scan.PendingDiscard, pendingDiscardRecord{StoreID: t.id, WorkID: id})
			}
		}
		m.mu.Unlock()
		if len(t.staged) > 0 {
			sealingSet := make(map[string]struct{}, len(workScan.Sealing))
			for _, p := range workScan.Sealing {
				sealingSet[p.ID] = struct{}{}
			}
			uncommittedSet := make(map[string]struct{}, len(workScan.Uncommitted))
			for _, id := range workScan.Uncommitted {
				uncommittedSet[id] = struct{}{}
			}
			// 仅核对快照时的 t.staged，绝不影响扫描后新登记的内存保护记录。
			for _, rec := range t.staged {
				if _, inSealing := sealingSet[rec.WorkID]; inSealing {
					m.clearStagedWork(t.id, rec.WorkID)
					continue
				}
				if _, present := uncommittedSet[rec.WorkID]; present {
					scan.StagedWork = append(scan.StagedWork, rec)
					continue
				}
				m.clearStagedWork(t.id, rec.WorkID)
			}
		}
	}
	return scan, nil
}

func firstSortedError(errs map[string]error) error {
	if len(errs) == 0 {
		return nil
	}
	ids := make([]string, 0, len(errs))
	for id := range errs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return errs[ids[0]]
}

// checkDeviceSealingAdmission 禁止在持有 app.mu、backupStorage.mu 或 configPersistMu 时调用。
// allowRecover=true 仅可在已持有该设备独占写预占时传入。
// allowUnavailableWithoutEpoch=true 仅在目标为关闭/未启用历史时允许：当设备从未建立过历史纪元
// （EpochID == ""）、无已封存或待保副本，且没有已打开 Store 处于待恢复或恢复失败状态时，
// 仅放行启动时无法打开的初始建库失败记录。
func (app *application) checkDeviceSealingAdmission(ctx context.Context, udid string, allowRecover bool, allowUnavailableWithoutEpoch bool) error {
	// 优先读取纯内存封存快照，避免整理持 opMu 期间所有写接口挂起数小时。
	if app.sealingController().hasPendingOrActive(udid) {
		return newHistoryAdmissionError(i18n.HistoryPendingWork, errHistoryPendingWork)
	}
	app.mu.RLock()
	m := app.backupStorage
	app.mu.RUnlock()
	if m == nil {
		return nil
	}
	scan, err := m.scanSealingWork(ctx, udid, allowRecover)
	if err != nil {
		return newHistoryAdmissionError(i18n.HistoryUnavailable, err)
	}
	if len(scan.Sealing) > 0 || len(scan.StagedWork) > 0 || len(scan.PendingDiscard) > 0 {
		if totalUnavailable := len(scan.StartupUnavailable) + len(scan.OpenStoreErrors); totalUnavailable > 0 {
			app.addWarnLog(udid, fmt.Sprintf("event=backup.history_store_unavailable_with_sealing count=%d", totalUnavailable))
		}
		return newHistoryAdmissionError(i18n.HistoryPendingWork, errHistoryPendingWork)
	}
	if allowUnavailableWithoutEpoch && scan.EpochID == "" && len(scan.RecoverableUncertain) == 0 && len(scan.OpenStoreErrors) == 0 {
		return nil
	}
	// 按原因聚合而非按随机 Store ID 截断：真实存储不可用优先于活跃读租约阻塞，确保多库响应确定。
	if startupErr := firstSortedError(scan.StartupUnavailable); startupErr != nil {
		return newHistoryAdmissionError(i18n.HistoryUnavailable, startupErr)
	}
	if len(scan.OpenStoreErrors) > 0 {
		ids := make([]string, 0, len(scan.OpenStoreErrors))
		for id := range scan.OpenStoreErrors {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		var firstBusy error
		for _, id := range ids {
			openErr := scan.OpenStoreErrors[id]
			if !errors.Is(openErr, backupstore.ErrBusy) {
				return newHistoryAdmissionError(i18n.HistoryUnavailable, openErr)
			}
			if firstBusy == nil {
				firstBusy = openErr
			}
		}
		if !allowRecover && len(scan.RecoverableUncertain) > 0 {
			return newHistoryAdmissionError(i18n.HistoryUnavailable, backupstore.ErrUncertain)
		}
		return newHistoryAdmissionError(i18n.Busy, firstBusy)
	}
	if !allowRecover && len(scan.RecoverableUncertain) > 0 {
		return newHistoryAdmissionError(i18n.HistoryUnavailable, backupstore.ErrUncertain)
	}
	return nil
}

// schedulerSealingReady 供自动调度在配对探测前检查：
// 已确认封存副本或启动不可用库直接静默跳过；仅对已打开的 ErrUncertain 库做一次独占在线恢复。
func (app *application) schedulerSealingReady(udid string) bool {
	// 内存快照显示该设备正处于排队、整理中、暂停、失败或可疑态时，直接静默跳过，不碰 Store.opMu。
	if app.sealingController().hasPendingOrActive(udid) {
		return false
	}
	app.mu.RLock()
	m := app.backupStorage
	cfg := cloneBackupConfig(app.configs[udid])
	sealingBusy := app.sealingInProgress[udid]
	app.mu.RUnlock()
	if sealingBusy {
		return false
	}
	if m == nil {
		return true
	}
	allowUnavailableWithoutEpoch := cfg != nil && !cfg.History.Enabled
	scan, err := m.scanSealingWork(app.rootCtx, udid, false)
	if err != nil || len(scan.Sealing) > 0 || len(scan.StagedWork) > 0 || len(scan.PendingDiscard) > 0 || len(scan.OpenStoreErrors) > 0 {
		return false
	}
	if allowUnavailableWithoutEpoch && scan.EpochID == "" && len(scan.RecoverableUncertain) == 0 {
		return true
	}
	if len(scan.StartupUnavailable) > 0 {
		return false
	}
	if len(scan.RecoverableUncertain) == 0 {
		return true
	}
	app.mu.Lock()
	if app.deviceRemovalBlockedUnsafe(udid) != nil || app.backupInProgress[udid] || app.sealingInProgress[udid] {
		app.mu.Unlock()
		return false
	}
	app.backupInProgress[udid] = true
	app.mu.Unlock()
	defer func() {
		app.mu.Lock()
		delete(app.backupInProgress, udid)
		app.mu.Unlock()
	}()
	scan, err = m.scanSealingWork(app.rootCtx, udid, true)
	if err != nil || len(scan.Sealing) > 0 || len(scan.StagedWork) > 0 || len(scan.PendingDiscard) > 0 || len(scan.OpenStoreErrors) > 0 {
		return false
	}
	if allowUnavailableWithoutEpoch && scan.EpochID == "" {
		return true
	}
	return len(scan.StartupUnavailable) == 0
}

// stageBackupHistorySealing 在手机传输确认成功后、写最近备份时间与快速检查之前，
// 把工作副本从 work 翻到 sealing。此后回收、重启和 AbortWork 都不会再删它。
func (app *application) stageBackupHistorySealing(job *backupJob, run *backupHistoryRun, at time.Time, confirmedSuccess bool) error {
	if run == nil || !run.active {
		return nil
	}
	reason := backupstore.SealingReasonTransferUnconfirmed
	if confirmedSuccess {
		reason = backupstore.SealingReasonTransferConfirmed
	}
	preliminaryCheck := backupCheckResult{
		Kind:        "quick",
		State:       "unavailable",
		Reason:      reason,
		StartedAt:   at,
		CompletedAt: at,
	}
	point := app.historyPoint(run.state, run.generation, at, preliminaryCheck)
	err := run.store.StageSealing(run.work.ID, point)
	if errors.Is(err, backupstore.ErrUncertain) {
		recCtx := app.rootCtx
		if recCtx == nil {
			recCtx = context.Background()
		}
		if _, recErr := run.store.Recover(recCtx); recErr == nil {
			err = run.store.StageSealing(run.work.ID, point)
		}
	}
	if err != nil {
		app.mu.RLock()
		m := app.backupStorage
		app.mu.RUnlock()
		if m != nil {
			// StageSealing 落盘失败时在当前进程内存中登记保护记录，防止同进程在线恢复或回收误删。
			stagedPoint := point
			stagedPoint.JobID = job.id
			m.markStagedWorkRecord(stagedWorkRecord{
				UDID:              job.udid,
				StoreID:           run.state.StoreID,
				WorkID:            run.work.ID,
				Point:             stagedPoint,
				TransferConfirmed: confirmedSuccess,
			})
		}
		code := historyPolicyErrorCode(err, i18n.HistoryUnavailable)
		c := app.sealingController()
		c.mu.Lock()
		st := c.deviceUnsafe(job.udid)
		st.failedWork[run.work.ID] = code
		st.op = historySealingOperation{
			StoreID:      run.state.StoreID,
			WorkID:       run.work.ID,
			EpochID:      run.state.EpochID,
			JobID:        job.id,
			State:        sealingStateFailed,
			PendingCount: max(1, st.op.PendingCount),
			ErrorCode:    code,
			CanRetry:     true,
			CanDiscard:   true,
			UpdatedAt:    app.sealingUpdatedAt(),
		}
		c.mu.Unlock()
		app.broadcastStatus()

		state := "failed"
		if errors.Is(err, backupstore.ErrUncertain) {
			state = "uncertain"
		}
		app.setHistoryJobState(job, state)
		app.addErrorLog(job.udid, fmt.Sprintf("event=backup.history_sealing_stage_failed job_id=%s store_id=%s work_id=%s error=%v", job.id, run.state.StoreID, run.work.ID, err))
		return err
	}
	if !confirmedSuccess {
		// OutputDamaged 已成功落盘为 transfer_unconfirmed sealing，登记入内存快照并唤醒后台以 pending 自动归档。
		c := app.sealingController()
		c.mu.Lock()
		st := c.deviceUnsafe(job.udid)
		st.op = historySealingOperation{
			StoreID:      run.state.StoreID,
			WorkID:       run.work.ID,
			EpochID:      run.state.EpochID,
			JobID:        job.id,
			State:        sealingStateQueued,
			Phase:        "preparing",
			PendingCount: max(1, st.op.PendingCount),
			CanPause:     true,
			UpdatedAt:    app.sealingUpdatedAt(),
		}
		c.mu.Unlock()
		app.broadcastStatus()
		c.wake()
	}
	return nil
}

// 只在设备写入互斥内，或启动时执行。事务恢复必须先完成。
func (m *backupStorage) reclaimHistoryWork(ctx context.Context, udid string) error {
	st, err := m.deviceState(udid)
	if err != nil || st.EpochID == "" {
		return err
	}
	stores, err := m.deviceStores(udid)
	if err != nil {
		return err
	}
	m.mu.Lock()
	preserved := make(map[historyWorkReference]bool, len(m.locations.PreservedWork))
	for _, ref := range m.locations.PreservedWork {
		preserved[ref] = true
	}
	m.mu.Unlock()
	for _, s := range stores {
		catalog, err := s.ReadSnapshot()
		if err != nil {
			return err
		}
		// 整理保存中的事务不在未提交列表里，由整理保存协调器或各自的引用负责。
		workScan, err := s.ScanWork()
		if err != nil {
			return err
		}
		discarding := make(map[string]bool, len(workScan.PendingDiscard))
		for _, id := range workScan.PendingDiscard {
			discarding[id] = true
		}
		for _, id := range workScan.Uncommitted {
			if catalog.StoreID == st.WritableStore && id == st.WritableID || catalog.StoreID == st.RetiredStore && id == st.RetiredWork || catalog.StoreID == st.MigratingStore && id == st.MigratingWork || preserved[historyWorkReference{StoreID: catalog.StoreID, WorkID: id}] {
				continue
			}
			// 两种有主的情形不算无引用：本进程翻到整理保存失败后登记保护的副本，
			// 以及用户已确认丢弃、删到一半的事务（由后台续删）。
			if m.isStagedWork(catalog.StoreID, id) || discarding[id] {
				continue
			}
			// 无引用不代表无用，可能是传输成功但历史提交失败的唯一备份。
			return backupstore.ErrUncertain
		}
	}
	if st.MigrationDone && (st.Phase == "active" || st.Phase == "enabling") && st.WritableID != "" {
		// 迁移引用仍在时可写 work 可能就是迁移来源，不能退役。
		if st.RetiredWork != "" || st.MigratingWork != "" {
			return backupstore.ErrUncertain
		}
		st.RetiredStore, st.RetiredWork = st.WritableStore, st.WritableID
		st.WritableStore, st.WritableID = "", ""
		st.WritableGeneration, st.WritableCompletedAt = backupstore.Generation{}, time.Time{}
		// 已提交导入点的登记与释放旧引用先落盘，之后才允许删除源。
		if err = m.saveDevice(udid, st); err != nil {
			return err
		}
	}
	if st.RetiredWork != "" {
		if st.RetiredStore == st.WritableStore && st.RetiredWork == st.WritableID || st.RetiredStore == st.MigratingStore && st.RetiredWork == st.MigratingWork {
			return backupstore.ErrUncertain
		}
		if !preserved[historyWorkReference{StoreID: st.RetiredStore, WorkID: st.RetiredWork}] {
			s, err := m.store(st.RetiredStore)
			if err != nil {
				return err
			}
			if err = s.AbortWork(ctx, st.RetiredWork); err != nil {
				return err
			}
		}
		// 解除生命周期引用仍须可靠落盘；显式保留的 work 及其清单不随之删除。
		st.RetiredStore, st.RetiredWork = "", ""
		if err = m.saveDevice(udid, st); err != nil {
			return err
		}
	}
	return nil
}

type historyWorkWriterKey struct{}

// 把工作目录锁交给外部写工具。父进程异常退出也不能让恢复清理越过子进程。
func (app *application) historyWorkWriterContext(ctx context.Context, udid, directory string) (context.Context, func(), error) {
	app.mu.RLock()
	m := app.backupStorage
	app.mu.RUnlock()
	if m == nil {
		return ctx, func() {}, nil
	}
	m.mu.Lock()
	locations := append([]historyLocation(nil), m.locations.Stores...)
	m.mu.Unlock()
	for _, loc := range locations {
		if loc.UDID != udid || filepath.Dir(directory) != filepath.Join(loc.Path, "work") {
			continue
		}
		s, err := m.store(loc.ID)
		if err != nil {
			return ctx, nil, err
		}
		writer, err := s.HoldWorkWriter(filepath.Base(directory))
		if err != nil {
			return ctx, nil, err
		}
		return context.WithValue(ctx, historyWorkWriterKey{}, writer), func() { _ = writer.Close() }, nil
	}
	return ctx, func() {}, nil
}

func historyWorkWriter(ctx context.Context) *os.File {
	writer, _ := ctx.Value(historyWorkWriterKey{}).(*os.File)
	return writer
}
