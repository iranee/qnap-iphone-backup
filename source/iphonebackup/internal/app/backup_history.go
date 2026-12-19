package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
)

const historyIOTimeout = 6 * time.Hour

var errHistoryImport = errors.New("importing existing backup")

type historyDeviceState struct {
	PointDeletion *historyPointDeletion `json:"point_deletion,omitempty"`
	RetiredStore  string                `json:"retired_store,omitempty"`
	RetiredWork   string                `json:"retired_work,omitempty"`
	// Migrating 先于建立 work 和移动来源落盘：迁移中断后该 work 是唯一来源，只能续做或接管。
	MigratingStore      string                 `json:"migrating_store,omitempty"`
	MigratingWork       string                 `json:"migrating_work,omitempty"`
	WritableCompletedAt time.Time              `json:"writable_completed_at,omitempty"`
	CurrentReset        bool                   `json:"current_reset,omitempty"`
	DeletedAt           time.Time              `json:"deleted_at,omitempty"`
	TransitionSource    string                 `json:"transition_source,omitempty"`
	CurrentDeleted      bool                   `json:"current_deleted,omitempty"`
	EpochID             string                 `json:"epoch_id"`
	Phase               string                 `json:"phase"` // enabling | active | disabling | disabled
	Count               int                    `json:"count"`
	Root                string                 `json:"root"`
	StoreID             string                 `json:"store_id"`
	LatestStore         string                 `json:"latest_store,omitempty"`
	LatestPoint         string                 `json:"latest_point,omitempty"`
	WritableStore       string                 `json:"writable_store,omitempty"`
	WritableID          string                 `json:"writable_id,omitempty"`
	WritableGeneration  backupstore.Generation `json:"writable_generation,omitempty"`
	MigrationDone       bool                   `json:"migration_done"`
	LegacyState         string                 `json:"legacy_state,omitempty"`
	LegacyBytes         int64                  `json:"legacy_bytes,omitempty"`
}
type backupHistoryRun struct {
	forceFull  bool
	state      historyDeviceState
	store      *backupstore.Store
	work       backupstore.Work
	generation backupstore.Generation
	active     bool
}

func (m *backupStorage) deviceState(udid string) (historyDeviceState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.uncertain {
		return historyDeviceState{}, backupstore.ErrUncertain
	}
	return m.locations.Devices[udid], nil
}
func (m *backupStorage) saveDevice(udid string, state historyDeviceState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.uncertain {
		return backupstore.ErrUncertain
	}
	if m.locations.Devices == nil {
		m.locations.Devices = map[string]historyDeviceState{}
	}
	m.locations.Devices[udid] = state
	if err := m.save(); err != nil {
		m.uncertain = true
		return errors.Join(backupstore.ErrUncertain, err)
	}
	return nil
}
func (m *backupStorage) store(id string) (*backupstore.Store, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.uncertain {
		return nil, backupstore.ErrUncertain
	}
	if err := m.unavailable[id]; err != nil {
		return nil, err
	}
	if s := m.stores[id]; s != nil {
		return s, nil
	}
	return nil, backupstore.ErrUncertain
}
func (m *backupStorage) deviceStores(udid string) ([]*backupstore.Store, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.uncertain {
		return nil, backupstore.ErrUncertain
	}
	var stores []*backupstore.Store
	for _, location := range m.locations.Stores {
		if location.UDID == udid {
			if err := m.unavailable[location.ID]; err != nil {
				return nil, err
			}
			s := m.stores[location.ID]
			if s == nil {
				return nil, backupstore.ErrUncertain
			}
			stores = append(stores, s)
		}
	}
	return stores, nil
}

// 调用方必须独占设备写入；读租约由 Recover 再次检查，不能越过仍在使用的来源。
func (m *backupStorage) recoverDevice(ctx context.Context, udid string) error {
	stores, err := m.deviceStores(udid)
	if err != nil {
		return err
	}
	for _, store := range stores {
		if _, err := store.ReadSnapshot(); errors.Is(err, backupstore.ErrUncertain) {
			if _, err = store.Recover(ctx); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	return nil
}

// sourceRoot is a memory-only lookup. The actual reader still validates identity.
func (m *backupStorage) sourceRoot(udid, root string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.locations.Devices[udid]
	if !ok || filepath.Clean(root) != st.Root {
		return root, nil
	}
	if m.uncertain {
		return "", backupstore.ErrUncertain
	}
	id, object, dir := st.LatestStore, st.LatestPoint, "objects"
	if st.Phase == "disabled" {
		id, object, dir = st.WritableStore, st.WritableID, "work"
	}
	if st.CurrentDeleted {
		return "", os.ErrNotExist
	}
	if st.Phase == "enabling" || st.Phase == "disabling" {
		return "", backupstore.ErrBusy
	}
	if id == "" || object == "" {
		return "", os.ErrNotExist
	}
	if err := m.unavailable[id]; err != nil {
		return "", err
	}
	for _, location := range m.locations.Stores {
		if location.ID == id && location.UDID == udid {
			return filepath.Join(location.Path, dir, object), nil
		}
	}
	return "", backupstore.ErrUncertain
}
func (app *application) historySourceRoot(udid, root string) (string, error) {
	app.mu.RLock()
	m := app.backupStorage
	app.mu.RUnlock()
	if m == nil {
		return root, nil
	}
	return m.sourceRoot(udid, filepath.Clean(root))
}

// Called only while the common device admission and index writer are held.
func (app *application) prepareBackupHistory(job *backupJob, root string) (*backupHistoryRun, error) {
	if job.config.HistoryPolicyPending && !job.historyPolicyOnly {
		// 重启或迁移中断后先完成已保存的目标策略，不能按旧来源模式开始写手机数据。
		transition := *job
		transition.historyPolicyOnly = true
		if _, err := app.prepareBackupHistory(&transition, root); err != nil {
			return nil, err
		}
		if err := app.completeHistoryPolicy(&transition); err != nil {
			return nil, err
		}
		job.config.HistoryPolicyPending = false
	}
	policy, err := job.config.History.Normalize()
	if err != nil {
		return nil, err
	}
	app.mu.RLock()
	m := app.backupStorage
	app.mu.RUnlock()
	if m == nil {
		if policy.Enabled {
			return nil, backupstore.ErrUncertain
		}
		return nil, nil
	}
	if err := m.recoverDevice(job.ctx, job.udid); err != nil {
		return nil, err
	}
	st, err := m.reconcileHistoryLatest(job.udid)
	if err != nil {
		return nil, err
	}
	if err = m.reclaimHistoryWork(job.ctx, job.udid); err != nil {
		return nil, err
	}
	st, err = m.deviceState(job.udid)
	if err != nil {
		return nil, err
	}
	if !policy.Enabled && st.EpochID == "" {
		return nil, nil
	}
	if !job.historyPolicyOnly {
		app.setHistoryJobState(job, "preparing")
	}
	app.reportHistoryPreparation(job, backupstore.CopyReport{Phase: "waiting"})
	ctx := job.ctx
	// 自动备份（包括恢复待处理策略）的准备不设政策截止；独立策略管理任务不是 automatic。
	// 截止按“连续无进展”计：大备份整份复制本身可超过六小时，只要仍在推进就不中断。
	if !job.automatic {
		idle, cancel := withIdleDeadline(ctx, historyIOTimeout)
		defer cancel()
		job.historyIdle, ctx = idle, idle
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	root = filepath.Clean(root)
	if !safeBackupRoot(root) {
		return nil, backupstore.ErrUnsafe
	}
	if !policy.Enabled {
		if st.Phase != "disabled" || st.Root != root {
			st, err = app.disableBackupHistory(ctx, job, root, st)
			if err != nil {
				return nil, err
			}
		}
		store, err := m.store(st.WritableStore)
		if err != nil {
			return nil, err
		}
		if st.CurrentDeleted && !st.CurrentReset {
			if err = store.AbortWork(ctx, st.WritableID); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			work, _, err := m.prepareFrom(ctx, st.StoreID, job.id, "", "", app.historyCopyOptions(job))
			if err != nil {
				return nil, err
			}
			if err = store.SyncWork(ctx, work.ID); err != nil {
				return nil, err
			}
			st.WritableID = work.ID
			st.WritableStore = st.StoreID
			st.CurrentReset = true
			st.WritableGeneration = backupstore.Generation{}
			st.WritableCompletedAt = time.Time{}
			if err = m.saveDevice(job.udid, st); err != nil {
				return nil, err
			}
		}
		work, err := store.WorkLocation(st.WritableID)
		if err != nil {
			return nil, err
		}
		return &backupHistoryRun{state: st, store: store, work: work, forceFull: st.CurrentDeleted}, nil
	}
	// 保留数量只是目标值：缩小不在此拒绝，也不在设置时清理，只由成功备份后的回收执行。
	if st.Phase == "disabling" {
		st, err = app.disableBackupHistory(ctx, job, root, st)
		if err != nil {
			return nil, err
		}
	}
	id, err := m.create(ctx, root, job.udid)
	if err != nil {
		return nil, err
	}
	if st.EpochID == "" || st.Phase == "disabled" {
		st.EpochID, err = backupstore.NewID()
		if err != nil {
			return nil, err
		}
		st.Phase = "enabling"
		if st.CurrentDeleted {
			st.LatestStore, st.LatestPoint = "", ""
		}
		st.MigrationDone = false
	}
	st.StoreID, st.Root, st.Count = id, root, policy.Count
	if err = m.saveDevice(job.udid, st); err != nil {
		return nil, err
	}
	gen, err := app.generationRegistry().historyGeneration(job.udid, "")
	if err != nil {
		return nil, err
	}
	if !st.MigrationDone {
		st, err = app.migrateHistorySource(ctx, job, st, gen)
		if err != nil {
			return nil, operationError(historyPolicyErrorCode(err, i18n.HistoryImportFailed), fmt.Errorf("%w: %w", errHistoryImport, err), "")
		}
	}
	st.Phase = "active"
	if err = m.saveDevice(job.udid, st); err != nil {
		return nil, err
	}
	gen, err = app.generationRegistry().historyGeneration(job.udid, "")
	if err != nil {
		return nil, err
	}
	store, err := m.store(id)
	if err != nil {
		return nil, err
	}
	if job.historyPolicyOnly {
		// 设置或转换只登记策略；超出数量的点在下一次成功备份提交后回收。
		return &backupHistoryRun{state: st, store: store, generation: gen, active: true}, nil
	}
	baseline, sourceStore := "", ""
	if !st.CurrentDeleted && job.request.Mode != "full" && st.LatestPoint != "" {
		source, err := m.store(st.LatestStore)
		if err != nil {
			return nil, err
		}
		catalog, err := source.Snapshot()
		if err != nil {
			return nil, err
		}
		point, ok := catalog.Points[st.LatestPoint]
		if ok && sameBackupGeneration(point.Generation, gen) && point.State == "normal" && gen.Kind != "unknown" {
			state, err := app.generationRegistry().load(job.udid)
			if err != nil {
				return nil, err
			}
			if state.compatibleBaseline(point, true) {
				metadataOK := app.plistLimit().historyBaselineMetadata(ctx, source, point, gen)
				if metadataOK {
					baseline, sourceStore = point.ID, point.StoreID
				}
			}
		}
	}
	options := app.historyCopyOptions(job)
	if baseline != "" {
		options = app.historyLinkOptions(ctx, job)
	}
	work, _, err := m.prepareFrom(ctx, id, job.id, sourceStore, baseline, options)
	if err != nil {
		return nil, err
	}
	return &backupHistoryRun{state: st, store: store, work: work, generation: gen, active: true, forceFull: baseline == ""}, nil
}
func (limit plistReadLimit) historyBaselineMetadata(ctx context.Context, store *backupstore.Store, p backupstore.Point, g backupstore.Generation) bool {
	if !sameBackupGeneration(p.Generation, g) {
		return false
	}
	lease, err := store.Acquire(p.ID)
	if err != nil {
		return false
	}
	defer lease.Close()
	metadata, err := limit.readPlist(ctx, lease.Root, "Manifest.plist", nil)
	if err != nil {
		return false
	}
	encrypted, ok := metadata["IsEncrypted"].(bool)
	if !ok || encrypted != (g.Kind == "encrypted") {
		return false
	}
	if encrypted {
		return p.Generation.KeybagDigest != "" && historyKeybagDigest(metadata) == p.Generation.KeybagDigest
	}
	return true
}
func (app *application) collectBackupHistory(ctx context.Context, udid string, st historyDeviceState, gen backupstore.Generation) error {
	_, err := app.collectBackupHistoryResult(ctx, udid, st, gen)
	return err
}

func (app *application) collectBackupHistoryResult(ctx context.Context, udid string, st historyDeviceState, gen backupstore.Generation) (bool, error) {
	deferred := false
	stores, err := app.backupStorage.deviceStores(udid)
	if err != nil {
		return false, err
	}
	for _, store := range stores {
		if err = ctx.Err(); err != nil {
			return deferred, err
		}
		req := backupstore.RetentionRequest{Policy: backupstore.Policy{Enabled: st.Phase == "active", Count: st.Count}, EpochID: st.EpochID, GenerationID: gen.ID, Now: app.nowTime()}
		plan, err := store.PlanGC(req)
		if err != nil {
			return deferred, err
		}
		for _, reason := range plan.Retain {
			deferred = deferred || reason == "in_use"
		}
		if len(plan.Delete) > 0 {
			removed, err := store.GC(ctx, req, plan.Revision)
			if err != nil {
				return deferred, err
			}
			deferred = deferred || len(removed) < len(plan.Delete)
		}
	}
	return deferred, nil
}
func (app *application) disableBackupHistory(ctx context.Context, job *backupJob, root string, st historyDeviceState) (historyDeviceState, error) {
	m := app.backupStorage
	if st.Phase != "disabling" {
		st.TransitionSource = "normal"
		if st.Phase == "enabling" && !st.MigrationDone && st.LatestPoint == "" && st.WritableID == "" {
			st.TransitionSource = "legacy"
		}
		// 开启未完成时库内当前备份仍是最新来源，不能退回旧周期的点并回收它。
		if (st.Phase == "disabled" || st.Phase == "enabling" && !st.MigrationDone) && st.WritableID != "" && !st.CurrentDeleted {
			st.TransitionSource = "current"
		}
	}
	previous := st
	st.Phase = "disabling"
	if err := m.saveDevice(job.udid, st); err != nil {
		return st, err
	}
	stores, err := m.deviceStores(job.udid)
	if err != nil {
		return st, err
	}
	for _, s := range stores {
		if err = s.Freeze(ctx); err != nil {
			return st, err
		}
	}
	id, err := m.create(ctx, root, job.udid)
	if err != nil {
		return st, err
	}
	if previous.TransitionSource == "legacy" || st.MigratingWork != "" {
		// 迁移中的唯一来源直接接管为可写当前备份；旧目录已移动时不能再从原路径复制。
		if st, err = app.adoptHistoryMigration(ctx, job, st); err != nil {
			return st, err
		}
		previous = st
	}
	sourceStore, baseline := st.LatestStore, st.LatestPoint
	if st.CurrentDeleted {
		sourceStore, baseline = "", ""
	}
	var work backupstore.Work
	if previous.TransitionSource == "current" && previous.WritableID != "" && !previous.CurrentDeleted {
		oldStore, e := m.store(previous.WritableStore)
		if e != nil {
			return st, e
		}
		oldWork, e := oldStore.WorkLocation(previous.WritableID)
		if e != nil {
			return st, e
		}
		if previous.WritableStore == id {
			// 同一库内直接沿用，不复制也不回收唯一来源。
			work = oldWork
		} else {
			target, e := m.store(id)
			if e != nil {
				return st, e
			}
			work, e = target.NewWork(job.id)
			if e != nil {
				return st, e
			}
			options := app.historyCopyOptions(job)
			select {
			case m.slot <- struct{}{}:
			case <-ctx.Done():
				_ = target.AbortWork(context.Background(), work.ID)
				return st, ctx.Err()
			}
			_, err = backupstore.CopyTree(ctx, oldWork.Directory, work.Directory, options)
			<-m.slot
			if err != nil {
				_ = target.AbortWork(context.Background(), work.ID)
				return st, err
			}
		}
	} else {
		options := app.historyCopyOptions(job)
		if baseline != "" {
			options = app.historyLinkOptions(ctx, job)
		}
		work, _, err = m.prepareFrom(ctx, id, job.id, sourceStore, baseline, options)
		if err != nil {
			return st, err
		}
	}
	store, err := m.store(id)
	if err != nil {
		return st, err
	}
	if err = store.SyncWork(ctx, work.ID); err != nil {
		return st, err
	}
	st.Phase, st.Root, st.StoreID = "disabled", root, id
	st.TransitionSource = ""
	st.WritableStore, st.WritableID = id, work.ID
	if previous.WritableID != "" && previous.WritableID != work.ID {
		st.RetiredStore, st.RetiredWork = previous.WritableStore, previous.WritableID
	}
	st.CurrentReset = st.CurrentDeleted
	// 旧目录来源已在接管时记录代与完成时间，这里与库内当前备份一样沿用。
	if previous.TransitionSource != "current" && st.LatestPoint != "" {
		source, e := m.store(st.LatestStore)
		if e != nil {
			return st, e
		}
		c, e := source.Snapshot()
		if e != nil {
			return st, e
		}
		st.WritableGeneration = c.Points[st.LatestPoint].Generation
		st.WritableCompletedAt = c.Points[st.LatestPoint].CompletedAt
	}
	if err = m.saveDevice(job.udid, st); err != nil {
		return st, err
	}
	if err = m.reclaimHistoryWork(ctx, job.udid); err != nil {
		return st, err
	}
	return m.deviceState(job.udid)
}
func (app *application) migrateHistorySource(ctx context.Context, job *backupJob, st historyDeviceState, gen backupstore.Generation) (historyDeviceState, error) {
	m := app.backupStorage
	if st.CurrentDeleted {
		if st.MigratingWork != "" {
			return st, backupstore.ErrUncertain
		}
		st.MigrationDone = true
		st.LegacyState = "deleted"
		return st, m.saveDevice(job.udid, st)
	}
	if st.MigratingWork == "" {
		if err := ctx.Err(); err != nil {
			return st, err
		}
		switch {
		case st.WritableID == "":
			// 旧普通目录与同一备份根下的库同盘，整目录移动进 work，不复制。
			source, err := m.historyLegacySource(st.StoreID, job.udid)
			if err != nil {
				return st, err
			}
			info, err := os.Lstat(source)
			if errors.Is(err, os.ErrNotExist) {
				st.MigrationDone = true
				st.LegacyState = "missing"
				return st, m.saveDevice(job.udid, st)
			} else if err != nil {
				return st, err
			}
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return st, backupstore.ErrUnsafe
			}
			if st.MigratingWork, err = backupstore.NewID(); err != nil {
				return st, err
			}
			st.MigratingStore = st.StoreID
		case st.WritableStore == st.StoreID && !m.preservedHistoryWork(st.WritableStore, st.WritableID):
			// 库内当前备份直接提交为导入点；保留清单中的 work 不能被消耗。
			st.MigratingStore, st.MigratingWork = st.WritableStore, st.WritableID
		default:
			id, err := backupstore.NewID()
			if err != nil {
				return st, err
			}
			st.MigratingStore, st.MigratingWork = st.StoreID, id
		}
		// 引用先于建立 work 和移动来源落盘，中断后该 work 有归属，不会被当作无主数据。
		if err := m.saveDevice(job.udid, st); err != nil {
			return st, err
		}
	}
	store, err := m.store(st.MigratingStore)
	if err != nil {
		return st, err
	}
	catalog, err := store.ReadSnapshot()
	if err != nil {
		return st, err
	}
	if saved, ok := catalog.Points[st.MigratingWork]; ok {
		return m.finishHistoryMigration(ctx, job.udid, st, saved)
	}
	var work backupstore.Work
	switch {
	case st.WritableID == "":
		work, err = app.moveHistoryLegacySource(ctx, job, st)
		if errors.Is(err, errHistoryLegacyMissing) {
			// 来源和目标都不存在：只回收本次建立的空 work。
			if err = store.AbortWork(ctx, work.ID); err != nil {
				return st, err
			}
			st.MigratingStore, st.MigratingWork = "", ""
			st.MigrationDone, st.LegacyState = true, "missing"
			return st, m.saveDevice(job.udid, st)
		}
	case st.WritableStore == st.MigratingStore && st.WritableID == st.MigratingWork:
		if m.preservedHistoryWork(st.WritableStore, st.WritableID) {
			return st, backupstore.ErrConflict
		}
		work, err = store.ResumeWork(ctx, st.MigratingWork)
	default:
		work, err = app.copyHistoryWritable(ctx, job, st, store)
	}
	if err != nil {
		return st, err
	}
	app.reportHistoryPreparation(job, backupstore.CopyReport{Phase: "scanning"})
	result := app.checkBackupSourceAt(ctx, job.udid, work.Parent, "quick")
	st.LegacyBytes, _ = originalBackupSize(ctx, work.Directory)
	gen, err = app.importHistoryGeneration(ctx, job.udid, work.Directory, st)
	if err != nil {
		return st, err
	}
	at := app.historyImportCompletion(ctx, work.Directory, st)
	unknownTime := at.IsZero() || at.After(app.nowTime())
	if unknownTime {
		at = app.nowTime()
		result.State = "unavailable"
		if result.PlistFile == "" {
			result.Reason = "unknown_source_time"
		}
	}
	st.LegacyState = result.State
	point := app.historyPoint(st, gen, at, result)
	point.CompletionUnknown = unknownTime
	if st.LegacyState != "passed" {
		point.Manual = true
	}
	// 失败时引用和数据都保留；sealing 中断由下一次 Recover 与 ResumeWork 续做。
	saved, err := store.Commit(ctx, work.ID, point)
	if err != nil {
		return st, err
	}
	return m.finishHistoryMigration(ctx, job.udid, st, saved)
}

var errHistoryLegacyMissing = errors.New("legacy backup source and migration target are both missing")

// finishHistoryMigration 在同一次登记中记录导入点并解除迁移引用；被提交的可写 work
// 同时解除，避免回收已发布的数据。
func (m *backupStorage) finishHistoryMigration(ctx context.Context, udid string, st historyDeviceState, saved backupstore.Point) (historyDeviceState, error) {
	st.MigrationDone = true
	if st.LegacyState == "" {
		st.LegacyState = saved.Check.State
	}
	if saved.State == "normal" {
		st.LatestStore, st.LatestPoint = saved.StoreID, saved.ID
	}
	if st.WritableStore == st.MigratingStore && st.WritableID == st.MigratingWork {
		st.WritableStore, st.WritableID = "", ""
		st.WritableGeneration, st.WritableCompletedAt = backupstore.Generation{}, time.Time{}
	}
	st.MigratingStore, st.MigratingWork = "", ""
	if err := m.saveDevice(udid, st); err != nil {
		return st, err
	}
	if err := m.reclaimHistoryWork(ctx, udid); err != nil {
		return st, err
	}
	return m.deviceState(udid)
}

// moveHistoryLegacySource 续做已登记的旧目录移动：同盘 rename 后同步两侧父目录。
// 跨盘等失败原样返回且来源不动，不复制兜底。
func (app *application) moveHistoryLegacySource(ctx context.Context, job *backupJob, st historyDeviceState) (backupstore.Work, error) {
	m := app.backupStorage
	store, err := m.store(st.MigratingStore)
	if err != nil {
		return backupstore.Work{}, err
	}
	source, err := m.historyLegacySource(st.MigratingStore, job.udid)
	if err != nil {
		return backupstore.Work{}, err
	}
	work, err := store.ResumeWork(ctx, st.MigratingWork)
	if errors.Is(err, os.ErrNotExist) {
		work, err = store.NewWorkWithID(job.id, st.MigratingWork)
	}
	if err != nil {
		return work, err
	}
	if info, err := os.Lstat(work.Directory); err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return work, backupstore.ErrUnsafe
		}
		// 已移动：重新同步父目录，弥补上次 rename 后同步失败。
		return work, syncRegistrationDirs(filepath.Dir(source), work.Parent)
	} else if !errors.Is(err, os.ErrNotExist) {
		return work, err
	}
	info, err := os.Lstat(source)
	if errors.Is(err, os.ErrNotExist) {
		return work, errHistoryLegacyMissing
	} else if err != nil {
		return work, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return work, backupstore.ErrUnsafe
	}
	// 与其它本地重 I/O 共用槽位；等待中取消时引用和空 work 原样保留，来源未动。
	select {
	case m.slot <- struct{}{}:
	case <-ctx.Done():
		return work, ctx.Err()
	}
	defer func() { <-m.slot }()
	if err = ctx.Err(); err != nil {
		return work, err
	}
	if err = os.Rename(source, work.Directory); err != nil {
		return work, err
	}
	return work, syncRegistrationDirs(filepath.Dir(source), work.Parent)
}

// copyHistoryWritable 只在可写来源受保留清单保护或位于其它库时使用：来源确认可用后
// 才丢弃本迁移自己的未完成副本并重建，来源本身始终不动。
func (app *application) copyHistoryWritable(ctx context.Context, job *backupJob, st historyDeviceState, store *backupstore.Store) (backupstore.Work, error) {
	m := app.backupStorage
	sourceStore, err := m.store(st.WritableStore)
	if err != nil {
		return backupstore.Work{}, err
	}
	source, err := sourceStore.WorkLocation(st.WritableID)
	if err != nil {
		return backupstore.Work{}, err
	}
	if err = store.AbortWork(ctx, st.MigratingWork); err != nil {
		return backupstore.Work{}, err
	}
	work, err := store.NewWorkWithID(job.id, st.MigratingWork)
	if err != nil {
		return work, err
	}
	select {
	case m.slot <- struct{}{}:
	case <-ctx.Done():
		_ = store.AbortWork(context.Background(), work.ID)
		return work, ctx.Err()
	}
	_, err = backupstore.CopyTree(ctx, source.Directory, work.Directory, app.historyLinkOptions(ctx, job))
	<-m.slot
	if err != nil {
		_ = store.AbortWork(context.Background(), work.ID)
		return work, err
	}
	return work, nil
}

// adoptHistoryMigration 在关闭版本管理时接管迁移中的唯一来源为可写当前备份：
// 旧目录续做同盘移动，库内 work 原样沿用；只有复制目标在确认来源可用后丢弃。
func (app *application) adoptHistoryMigration(ctx context.Context, job *backupJob, st historyDeviceState) (historyDeviceState, error) {
	m := app.backupStorage
	reuse := st.WritableID != "" && st.WritableStore == st.MigratingStore && st.WritableID == st.MigratingWork
	if st.MigratingWork != "" {
		store, err := m.store(st.MigratingStore)
		if err != nil {
			return st, err
		}
		catalog, err := store.ReadSnapshot()
		if err != nil {
			return st, err
		}
		if _, ok := catalog.Points[st.MigratingWork]; ok {
			return st, backupstore.ErrUncertain
		}
		if st.WritableID != "" {
			if reuse {
				if _, err = store.ResumeWork(ctx, st.MigratingWork); err != nil {
					return st, err
				}
			} else {
				source, err := m.store(st.WritableStore)
				if err != nil {
					return st, err
				}
				if _, err = source.WorkLocation(st.WritableID); err != nil {
					return st, err
				}
				if err = store.AbortWork(ctx, st.MigratingWork); err != nil {
					return st, err
				}
			}
			st.MigratingStore, st.MigratingWork = "", ""
			st.TransitionSource = "current"
			return st, m.saveDevice(job.udid, st)
		}
	} else {
		// 原目录所在根的库与它同盘；先登记再移动。
		storeID, err := m.create(ctx, st.Root, job.udid)
		if err != nil {
			return st, err
		}
		source, err := m.historyLegacySource(storeID, job.udid)
		if err != nil {
			return st, err
		}
		info, err := os.Lstat(source)
		if err != nil {
			return st, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return st, backupstore.ErrUnsafe
		}
		if err = ctx.Err(); err != nil {
			return st, err
		}
		if st.MigratingWork, err = backupstore.NewID(); err != nil {
			return st, err
		}
		st.MigratingStore = storeID
		if err = m.saveDevice(job.udid, st); err != nil {
			return st, err
		}
	}
	work, err := app.moveHistoryLegacySource(ctx, job, st)
	if errors.Is(err, errHistoryLegacyMissing) {
		err = os.ErrNotExist
	}
	if err != nil {
		return st, err
	}
	gen, err := app.importHistoryGeneration(ctx, job.udid, work.Directory, st)
	if err != nil {
		return st, err
	}
	st.WritableGeneration = gen
	st.WritableCompletedAt = app.historyImportCompletion(ctx, work.Directory, st)
	st.WritableStore, st.WritableID = st.MigratingStore, st.MigratingWork
	st.MigratingStore, st.MigratingWork = "", ""
	st.TransitionSource = "current"
	return st, m.saveDevice(job.udid, st)
}

func (m *backupStorage) historyStorePath(id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.uncertain {
		return "", backupstore.ErrUncertain
	}
	if err := m.unavailable[id]; err != nil {
		return "", err
	}
	for _, location := range m.locations.Stores {
		if location.ID == id {
			return location.Path, nil
		}
	}
	return "", backupstore.ErrUncertain
}

// 库位于 <根>/.iosbackup-history/v1/<udid>；同一根下的旧目录据此确定，恢复时不依赖可变配置。
func (m *backupStorage) historyLegacySource(storeID, udid string) (string, error) {
	path, err := m.historyStorePath(storeID)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(path))), udid), nil
}

func (m *backupStorage) preservedHistoryWork(storeID, workID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ref := range m.locations.PreservedWork {
		if ref.StoreID == storeID && ref.WorkID == workID {
			return true
		}
	}
	return false
}
func (app *application) historyPoint(st historyDeviceState, gen backupstore.Generation, at time.Time, check backupCheckResult) backupstore.Point {
	state := "pending"
	if check.State == "passed" {
		state = "normal"
	}
	return backupstore.Point{Generation: gen, EpochID: st.EpochID, CompletedAt: at, Day: at.In(app.deploymentLocation()).Format("2006-01-02"), Timezone: app.deploymentLocation().String(), State: state, Check: historyCheckEvidence(check)}
}
func (app *application) generationForHistoryResult(ctx context.Context, udid, dir string, fallback backupstore.Generation) (backupstore.Generation, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fallback, err
	}
	defer root.Close()
	manifest, err := app.plistLimit().readPlist(ctx, root, "Manifest.plist", nil)
	if err != nil {
		return fallback, err
	}
	encrypted, ok := manifest["IsEncrypted"].(bool)
	if !ok {
		return fallback, backupstore.ErrInvalid
	}
	kind := "unencrypted"
	if encrypted {
		kind = "encrypted"
	}
	digest := historyKeybagDigest(manifest)
	if encrypted && digest != "" && digest != fallback.KeybagDigest && app.sameHistoryEncryption(ctx, udid, manifest, fallback) {
		gen, continued, err := app.generationRegistry().continueHistoryGeneration(udid, fallback, digest)
		if err != nil {
			return fallback, err
		}
		if continued {
			return gen, nil
		}
	}
	return app.generationRegistry().historyBackupGeneration(udid, kind, digest)
}

// 原始摘要继续保护每点来源，规范化身份只消除条目排序差异。
// 全量重建密钥包时，必须用同一历史密码分别验证前后来源，不能仅凭保存的密码猜测。
func (app *application) sameHistoryEncryption(ctx context.Context, udid string, manifest map[string]any, previous backupstore.Generation) bool {
	if previous.Kind != "encrypted" || previous.KeybagDigest == "" {
		return false
	}
	newData, ok := manifest["BackupKeyBag"].([]byte)
	if !ok {
		return false
	}
	newBag, ok := parseBackupKeybag(newData)
	if !ok {
		return false
	}
	st, err := app.backupStorage.deviceState(udid)
	if err != nil || st.Phase != "active" || st.CurrentDeleted || st.LatestPoint == "" {
		return false
	}
	store, err := app.backupStorage.store(st.LatestStore)
	if err != nil {
		return false
	}
	catalog, err := store.Snapshot()
	if err != nil {
		return false
	}
	point, ok := catalog.Points[st.LatestPoint]
	if !ok || point.State != "normal" || !sameBackupGeneration(point.Generation, previous) {
		return false
	}
	lease, err := store.Acquire(point.ID)
	if err != nil {
		return false
	}
	defer lease.Close()
	oldManifest, err := app.plistLimit().readPlist(ctx, lease.Root, "Manifest.plist", nil)
	if err != nil || oldManifest["IsEncrypted"] != true || historyKeybagDigest(oldManifest) != point.Generation.KeybagDigest {
		return false
	}
	oldData, ok := oldManifest["BackupKeyBag"].([]byte)
	if !ok {
		return false
	}
	oldBag, ok := parseBackupKeybag(oldData)
	if !ok {
		return false
	}
	if oldBag.identity() == newBag.identity() {
		return ctx.Err() == nil
	}
	password, err := app.generationRegistry().password(udid, previous.CredentialRef)
	if err != nil || password == "" {
		return false
	}
	return backupKeybagPasswordMatches(ctx, oldData, password) && backupKeybagPasswordMatches(ctx, newData, password)
}

func historyKeybagDigest(manifest map[string]any) string {
	keybag, ok := manifest["BackupKeyBag"].([]byte)
	if !ok || len(keybag) == 0 {
		return ""
	}
	digest := sha256.Sum256(keybag)
	return hex.EncodeToString(digest[:])
}
func (app *application) finishBackupHistory(job *backupJob, run *backupHistoryRun, check *backupCheckResult, at time.Time) {
	if run == nil {
		return
	}
	if !run.active {
		if check.State == "passed" {
			gen, err := app.generationForHistoryResult(job.ctx, job.udid, run.work.Directory, run.state.WritableGeneration)
			if err == nil {
				run.state.WritableGeneration = gen
				run.state.WritableCompletedAt = at
				run.state.CurrentDeleted = false
				run.state.CurrentReset = false
				err = app.backupStorage.saveDevice(job.udid, run.state)
			}
			if err != nil {
				app.setHistoryJobState(job, "uncertain")
				app.addErrorLog(job.udid, fmt.Sprintf("event=backup.current_metadata_failed error=%v", err))
			} else {
				check.Freshness = "current"
				app.bindCurrentHistoryCheck(job.udid, run.work.Parent, check)
				app.mu.Lock()
				app.markCheckSourceUnsafe(job.udid, check)
				app.backupCheckResults[job.udid] = *check
				app.mu.Unlock()
				if app.backupJobRecords != nil {
					app.backupJobRecords.setCheck(job.id, *check)
				}
			}
		}
		return
	}
	ctx, cancel := context.WithTimeout(app.rootCtx, historyIOTimeout)
	defer cancel()
	gen := run.generation
	app.setHistoryJobPhase(job, "commit", "")
	var err error
	if check.State == "passed" {
		gen, err = app.generationForHistoryResult(ctx, job.udid, run.work.Directory, gen)
	}
	var saved backupstore.Point
	if err == nil {
		saved, err = run.store.Commit(ctx, run.work.ID, app.historyPoint(run.state, gen, at, *check))
	}
	if err == nil {
		// 可靠提交后立即记录点 ID，后续引用保存或清理失败不能抹去已保存的事实。
		app.setHistoryJobPhase(job, "reference", saved.ID)
		if saved.State == "normal" {
			run.state.LatestStore, run.state.LatestPoint = saved.StoreID, saved.ID
			run.state.CurrentDeleted = false
			run.state.CurrentReset = false
			err = app.backupStorage.saveDevice(job.udid, run.state)
		}
		if err == nil {
			app.setHistoryJobPhase(job, "cleanup", saved.ID)
			err = app.collectBackupHistory(ctx, job.udid, run.state, gen)
		}
	}
	if err != nil {
		state := "failed"
		if errors.Is(err, backupstore.ErrUncertain) {
			state = "uncertain"
		}
		app.setHistoryJobState(job, state)
		app.addErrorLog(job.udid, fmt.Sprintf("event=backup.history_save_failed job_id=%s error=%v", job.id, err))
		return // Uncertain publication is retained for recovery, never aborted.
	}
	state := "saved"
	if saved.State == "pending" {
		state = "pending"
	}
	app.setHistoryJobPhase(job, "completed", saved.ID)
	app.setHistoryJobState(job, state)
	// The immutable point replaces the work source identity in the check result.
	src, sourceErr := resolveBackupIndexSourceAt(ctx, job.udid, filepath.Join(filepath.Dir(filepath.Dir(run.work.Parent)), "objects", saved.ID))
	if sourceErr == nil {
		check.SourceRef = "point:" + saved.ID
		check.SourceKey = indexDigest(filepath.Clean(run.state.Root) + "\x00" + job.udid)
		check.SourceIdentity = src.Identity
		check.SourceFingerprint = src.Fingerprint
		check.Freshness = "stale"
		if saved.State == "normal" {
			check.Freshness = "current"
		}
	}
	app.mu.Lock()
	app.markCheckSourceUnsafe(job.udid, check)
	app.backupCheckResults[job.udid] = *check
	app.mu.Unlock()
	if app.backupJobRecords != nil {
		app.backupJobRecords.setCheck(job.id, *check)
	}
}
func (app *application) setHistoryJobState(job *backupJob, state string) {
	job.historyState = state
	if app.backupJobRecords != nil {
		app.backupJobRecords.setHistory(job.id, state)
	}
}
func (s *backupJobStore) setHistory(id, state string) {
	s.mu.Lock()
	if r := s.records[id]; r != nil && !s.closed {
		r.Summary.HistoryState = state
		s.changedUnsafe(r)
	}
	s.mu.Unlock()
	s.signal()
}

// reconcileHistoryLatest repairs the application reference after a store commit
// completed but the registry save did not. It never invents or republishes data.
func (m *backupStorage) reconcileHistoryLatest(udid string) (historyDeviceState, error) {
	st, err := m.deviceState(udid)
	if err != nil || st.EpochID == "" || st.Phase == "disabled" || st.Phase == "disabling" {
		return st, err
	}
	if st.PointDeletion != nil {
		ctx, cancel := context.WithTimeout(context.Background(), historyIOTimeout)
		defer cancel()
		st, err = m.finishHistoryPointDeletion(ctx, udid, st)
		if err != nil {
			return st, err
		}
	}
	stores, err := m.deviceStores(udid)
	if err != nil {
		return st, err
	}
	changed := false
	if st.Phase == "enabling" && st.MigratingWork != "" {
		s, err := m.store(st.MigratingStore)
		if err != nil {
			return st, err
		}
		c, err := s.Snapshot()
		if err != nil {
			return st, err
		}
		if _, ok := c.Points[st.MigratingWork]; ok {
			// 迁移提交已落盘而登记未保存：只解除引用，已提交点不再回收或重做。
			if st.WritableStore == st.MigratingStore && st.WritableID == st.MigratingWork {
				st.WritableStore, st.WritableID = "", ""
				st.WritableGeneration, st.WritableCompletedAt = backupstore.Generation{}, time.Time{}
			}
			st.MigratingStore, st.MigratingWork = "", ""
			changed = true
		}
	}
	var latest backupstore.Point
	migrationCommitted := false
	for _, s := range stores {
		c, err := s.Snapshot()
		if err != nil {
			return st, err
		}
		for _, p := range c.Points {
			// 开启周期的首个结果只能由迁移提交；正常和待确认结果均证明
			// 导入已落盘。登记失败后不能再次复制来源，旧周期不参与对账。
			if st.Phase == "enabling" && p.EpochID == st.EpochID {
				migrationCommitted = true
			}
			if p.State == "normal" && p.EpochID == st.EpochID && (st.DeletedAt.IsZero() || p.CommittedAt.After(st.DeletedAt)) && (latest.ID == "" || p.CommittedAt.After(latest.CommittedAt) || p.CommittedAt.Equal(latest.CommittedAt) && p.ID > latest.ID) {
				latest = p
			}
		}
	}
	if migrationCommitted && st.MigratingWork != "" {
		// 本周期已有点而迁移引用未提交：来源归属不明，阻断而不是猜测。
		return st, backupstore.ErrUncertain
	}
	if migrationCommitted && !st.MigrationDone {
		st.MigrationDone = true
		changed = true
	}
	if latest.ID != "" && (st.LatestPoint != latest.ID || st.LatestStore != latest.StoreID) {
		st.LatestPoint, st.LatestStore = latest.ID, latest.StoreID
		st.CurrentDeleted = false
		st.CurrentReset = false
		changed = true
	}
	if changed {
		err = m.saveDevice(udid, st)
	}
	return st, err
}

func (app *application) historyUnpackRoot(udid, source string) (string, error) {
	app.mu.RLock()
	m := app.backupStorage
	app.mu.RUnlock()
	if m == nil {
		return source, nil
	}
	st, err := m.deviceState(udid)
	if err != nil {
		return "", err
	}
	if st.EpochID == "" {
		return source, nil
	}
	// Derived files are outside both immutable objects and writable backup sets.
	root := filepath.Join(st.Root, ".iosbackup-unpacked", "v1", udid, indexDigest(source))
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	return root, nil
}

// acquireHistoryRead pins an immutable source for a complete external query.
// The configured root is never replaced with an old legacy source on an error.
func (app *application) acquireHistoryRead(udid, configuredRoot string) (string, func(), error) {
	root, release, _, err := app.acquireHistorySource(udid, configuredRoot)
	return root, release, err
}

// 来源身份与读取租约一次解析，避免把旧代基线误标为当前数据。
func (app *application) acquireHistorySource(udid, configuredRoot string) (string, func(), historyCurrentSourceView, error) {
	app.mu.RLock()
	m := app.backupStorage
	app.mu.RUnlock()
	noop := func() {}
	source := historyCurrentSourceView{Kind: "current"}
	if m == nil {
		return configuredRoot, noop, source, nil
	}
	st, err := m.deviceState(udid)
	if err != nil {
		return "", nil, source, err
	}
	if st.EpochID == "" || st.Root != filepath.Clean(configuredRoot) {
		return configuredRoot, noop, source, nil
	}
	if st.CurrentDeleted {
		source.Kind = "missing"
		return "", nil, source, os.ErrNotExist
	}
	if st.MigratingWork != "" && (st.WritableID == "" || st.WritableStore == st.MigratingStore && st.WritableID == st.MigratingWork) {
		// 迁移中的唯一来源：已移入 work 时读取 work，尚未移动时仍读取原目录。
		path, err := m.historyStorePath(st.MigratingStore)
		if err != nil {
			return "", nil, source, err
		}
		parent := filepath.Join(path, "work", st.MigratingWork)
		if info, err := os.Lstat(filepath.Join(parent, udid)); err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			source.StoreID = st.MigratingStore
			return parent, noop, source, nil
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", nil, source, err
		} else if err == nil || st.WritableID != "" {
			return "", nil, source, backupstore.ErrUncertain
		}
		return configuredRoot, noop, source, nil
	}
	if st.Phase == "disabled" || (st.Phase == "enabling" && !st.MigrationDone && st.WritableID != "") || (st.Phase == "disabling" && st.TransitionSource == "current") {
		source.StoreID = st.WritableStore
		store, err := m.store(st.WritableStore)
		if err != nil {
			return "", nil, source, err
		}
		work, err := store.WorkLocation(st.WritableID)
		if err != nil {
			return "", nil, source, err
		}
		return work.Parent, noop, source, nil
	}
	if (st.Phase == "enabling" && !st.MigrationDone && st.LatestPoint == "") || (st.Phase == "disabling" && st.TransitionSource == "legacy") {
		return configuredRoot, noop, source, nil
	}
	if st.LatestPoint == "" {
		source.Kind = "missing"
		return "", nil, source, backupstore.ErrBusy
	}
	source.Kind, source.PointID, source.StoreID = "point", st.LatestPoint, st.LatestStore
	s, err := m.store(st.LatestStore)
	if err != nil {
		return "", nil, source, err
	}
	lease, err := s.Acquire(st.LatestPoint)
	if err != nil {
		return "", nil, source, err
	}
	return filepath.Dir(lease.Directory), func() { _ = lease.Close() }, source, nil
}

// Restore may update backup metadata. A managed source is therefore copied to
// a disposable work set, and only that set is ever passed to the device tool.
func (app *application) prepareHistoryRestore(ctx context.Context, udid, configuredRoot string) (string, func(), error) {
	app.mu.RLock()
	m := app.backupStorage
	app.mu.RUnlock()
	if m == nil {
		return configuredRoot, func() {}, nil
	}
	st, err := m.deviceState(udid)
	if err != nil {
		return "", nil, err
	}
	if st.EpochID == "" || st.Root != filepath.Clean(configuredRoot) {
		return configuredRoot, func() {}, nil
	}
	sourceRoot, release, err := app.acquireHistoryRead(udid, configuredRoot)
	if err != nil {
		return "", nil, err
	}
	defer release()
	s, err := m.store(st.StoreID)
	if err != nil {
		return "", nil, err
	}
	work, err := s.NewWork(newBackupSessionID())
	if err != nil {
		return "", nil, err
	}
	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), historyIOTimeout)
		defer cancel()
		if err := s.AbortWork(ctx, work.ID); err != nil {
			app.addErrorLog(udid, fmt.Sprintf("event=backup.history_cleanup_failed error=%v", err))
		}
	}
	select {
	case m.slot <- struct{}{}:
	case <-ctx.Done():
		cleanup()
		return "", nil, ctx.Err()
	}
	_, err = backupstore.CopyTree(ctx, filepath.Join(sourceRoot, udid), work.Directory, backupstore.CopyOptions{PreferClone: true})
	<-m.slot
	if err != nil {
		cleanup()
		return "", nil, err
	}
	return work.Parent, cleanup, nil
}

// Translate a captured managed source to the configured current-backup key only
// while it still refers to that exact source; never re-label an old result.
func (app *application) bindCurrentHistoryCheck(udid, actualRoot string, result *backupCheckResult) {
	app.mu.RLock()
	root := app.paths.BackupsRoot
	if cfg := app.configs[udid]; cfg != nil && cfg.BackupDirectory != "" {
		root = cfg.BackupDirectory
	}
	app.mu.RUnlock()
	actual, err := app.historySourceRoot(udid, root)
	if err == nil && filepath.Clean(actual) == filepath.Clean(actualRoot) {
		absolute, err := filepath.Abs(root)
		if err == nil {
			result.SourceKey = indexDigest(filepath.Clean(absolute) + "\x00" + udid)
		}
		app.mu.RLock()
		if source := app.currentCheckSourceUnsafe(udid); source.managed {
			result.SourceRef = source.ref
		}
		app.mu.RUnlock()
	}
}

// Query credentials follow the captured source, not the device's current alias.
func (app *application) backupPasswordEnvAt(udid, sourceRoot string) ([]string, error) {
	app.mu.RLock()
	m := app.backupStorage
	app.mu.RUnlock()
	if m == nil {
		return app.backupPasswordEnv(udid), nil
	}
	m.mu.Lock()
	var storeID, pointID string
	for _, location := range m.locations.Stores {
		if location.UDID != udid {
			continue
		}
		if filepath.Dir(sourceRoot) == filepath.Join(location.Path, "objects") {
			storeID, pointID = location.ID, filepath.Base(sourceRoot)
			break
		}
	}
	m.mu.Unlock()
	if storeID != "" {
		store, err := m.store(storeID)
		if err != nil {
			return nil, err
		}
		c, err := store.Snapshot()
		if err != nil {
			return nil, err
		}
		p, ok := c.Points[pointID]
		if !ok {
			return nil, backupstore.ErrConflict
		}
		return app.historyGenerationPasswordEnv(udid, p.Generation)
	}
	st, err := m.deviceState(udid)
	if err != nil {
		return nil, err
	}
	if st.Phase == "disabled" && st.WritableID != "" && !st.CurrentDeleted {
		store, err := m.store(st.WritableStore)
		if err != nil {
			return nil, err
		}
		w, err := store.WorkLocation(st.WritableID)
		if err != nil {
			return nil, err
		}
		if w.Parent == filepath.Clean(sourceRoot) {
			return app.historyGenerationPasswordEnv(udid, st.WritableGeneration)
		}
	}
	return app.backupPasswordEnv(udid), nil
}
func (app *application) historyGenerationPasswordEnv(udid string, g backupstore.Generation) ([]string, error) {
	if g.Kind != "encrypted" || g.CredentialRef == "" {
		return nil, nil
	}
	pw, err := app.generationRegistry().password(udid, g.CredentialRef)
	if err != nil {
		return nil, err
	}
	if pw == "" {
		return nil, nil
	}
	return []string{"BACKUP_PASSWORD=" + pw}, nil
}

// The legacy delete action may delete only the isolated writable current set.
func (app *application) deleteHistoryCurrent(udid, path string) (bool, error) {
	app.mu.RLock()
	m := app.backupStorage
	app.mu.RUnlock()
	if m == nil {
		return false, nil
	}
	st, err := m.deviceState(udid)
	if err != nil {
		return false, err
	}
	if st.EpochID == "" {
		return false, nil
	}
	if st.Phase != "disabled" {
		return true, backupstore.ErrConflict
	}
	store, err := m.store(st.WritableStore)
	if err != nil {
		return true, err
	}
	work, err := store.WorkLocation(st.WritableID)
	if err != nil {
		return true, err
	}
	if work.Directory != path {
		return false, nil
	}
	// Save delete intent first. A restart can finish this owned cleanup, but cannot
	// silently rebuild the deleted current set from a retained historical point.
	st.CurrentDeleted = true
	st.CurrentReset = false
	st.DeletedAt = app.nowTime().UTC()
	if err = m.saveDevice(udid, st); err != nil {
		return true, err
	}
	ctx, cancel := context.WithTimeout(app.rootCtx, historyIOTimeout)
	defer cancel()
	return true, store.AbortWork(ctx, work.ID)
}

func (app *application) historyImportCompletion(ctx context.Context, dir string, st historyDeviceState) time.Time {
	if st.WritableID != "" {
		return st.WritableCompletedAt
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return time.Time{}
	}
	defer root.Close()
	for _, field := range [][2]string{{"Status.plist", "Date"}, {"Info.plist", "Last Backup Date"}} {
		if ctx.Err() != nil {
			return time.Time{}
		}
		values, err := app.plistLimit().readPlist(ctx, root, field[0], nil)
		if err != nil {
			continue
		}
		if value, ok := values[field[1]]; ok {
			if at, ok := value.(time.Time); ok && !at.IsZero() {
				return at
			}
		}
	}
	return time.Time{}
}
func (app *application) importHistoryGeneration(ctx context.Context, udid, dir string, st historyDeviceState) (backupstore.Generation, error) {
	kind := "unknown"
	keybag := ""
	root, err := os.OpenRoot(dir)
	if err == nil {
		values, e := app.plistLimit().readPlist(ctx, root, "Manifest.plist", nil)
		root.Close()
		if e == nil {
			keybag = historyKeybagDigest(values)
			if encrypted, ok := values["IsEncrypted"].(bool); ok {
				kind = "unencrypted"
				if encrypted {
					kind = "encrypted"
				}
			}
		}
	}
	if st.WritableID != "" && st.WritableGeneration.Validate() == nil && st.WritableGeneration.Kind == kind && (kind != "encrypted" || keybag != "" && keybag == st.WritableGeneration.KeybagDigest) {
		return st.WritableGeneration, nil
	}
	return app.generationRegistry().historyImportGeneration(udid, kind)
}

// In-place writes to the isolated current set invalidate its previous completion
// and credential evidence before the tool can mutate any file.
func (app *application) startHistoryCurrentWrite(job *backupJob, run *backupHistoryRun) error {
	if run == nil || run.active {
		return nil
	}
	if err := job.ctx.Err(); err != nil {
		return err
	}
	run.state.WritableCompletedAt = time.Time{}
	run.state.WritableGeneration = backupstore.Generation{}
	if err := app.backupStorage.saveDevice(job.udid, run.state); err != nil {
		app.setHistoryJobState(job, "uncertain")
		return err
	}
	return nil
}

func historyCheckEvidence(r backupCheckResult) backupstore.Check {
	return backupstore.Check{State: r.State, Scope: r.Kind, CheckedAt: r.CompletedAt, PlistFile: r.PlistFile, PlistLimitMiB: r.PlistLimitMiB, Reason: r.Reason, MetadataComplete: r.MetadataComplete, ManifestComplete: r.ManifestComplete, RecordsChecked: r.RecordsChecked, ObjectsChecked: r.ObjectsChecked, MissingObjects: r.MissingObjects, InvalidRecords: r.InvalidRecords, UnsupportedRecords: r.UnsupportedRecords,
		Depth: r.Depth, SizesChecked: r.SizesChecked, SizeMismatches: r.SizeMismatches, ObjectsHashed: r.ObjectsHashed, DigestMismatches: r.DigestMismatches, ObjectsWithoutDigest: r.ObjectsWithoutDigest}
}
