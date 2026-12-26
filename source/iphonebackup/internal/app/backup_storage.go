package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/persistence"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type historyLocation struct {
	ID   string `json:"id"`
	UDID string `json:"udid"`
	Path string `json:"path"`
}
type historyWorkReference struct {
	StoreID string `json:"store_id"`
	WorkID  string `json:"work_id"`
}
type historyLocations struct {
	Devices       map[string]historyDeviceState `json:"devices,omitempty"`
	Schema        int                           `json:"schema"`
	Stores        []historyLocation             `json:"stores"`
	PreservedWork []historyWorkReference        `json:"preserved_work,omitempty"`
}
type backupStorage struct {
	plistLimit    plistReadLimit
	recovery      map[string]backupstore.RecoveryReport
	mu            sync.Mutex
	uncertain     bool
	registry      string
	locations     historyLocations
	stores        map[string]*backupstore.Store
	unavailable   map[string]error
	recoverFailed map[string]bool
	// stagedWork 是进程内存里的保护表，与持久清单 locations.PreservedWork（见 preservedHistoryWork）不是一回事。
	stagedWork map[string]map[string]stagedWorkRecord
	slot       chan struct{}
	write      func(string, []byte, os.FileMode) error
}

func newBackupStorage(registry string, limit plistReadLimit) *backupStorage {
	return &backupStorage{
		plistLimit:    limit,
		recovery:      map[string]backupstore.RecoveryReport{},
		registry:      registry,
		slot:          make(chan struct{}, 1),
		stores:        map[string]*backupstore.Store{},
		unavailable:   map[string]error{},
		recoverFailed: map[string]bool{},
		stagedWork:    map[string]map[string]stagedWorkRecord{},
		locations:     historyLocations{Schema: 1},
	}
}

// stagedWork 仅在当前进程内存中登记首次 StageSealing 失败的已完成副本，
// 防止同进程在线恢复或回收误删，不落盘额外 sidecar 文件。
// 它对应上游的 preservedWork；本地改名以免与持久清单 PreservedWork 混淆。
func (m *backupStorage) markStagedWorkRecord(rec stagedWorkRecord) {
	if rec.StoreID == "" || rec.WorkID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stagedWork == nil {
		m.stagedWork = map[string]map[string]stagedWorkRecord{}
	}
	if m.stagedWork[rec.StoreID] == nil {
		m.stagedWork[rec.StoreID] = map[string]stagedWorkRecord{}
	}
	m.stagedWork[rec.StoreID][rec.WorkID] = rec
}

func (m *backupStorage) clearStagedWork(storeID, workID string) {
	if storeID == "" || workID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stagedWork[storeID] != nil {
		delete(m.stagedWork[storeID], workID)
		if len(m.stagedWork[storeID]) == 0 {
			delete(m.stagedWork, storeID)
		}
	}
}

func (m *backupStorage) isStagedWork(storeID, workID string) bool {
	if storeID == "" || workID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.stagedWork[storeID][workID]
	return ok
}

func (m *backupStorage) storePath(id string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, loc := range m.locations.Stores {
		if loc.ID == id {
			return loc.Path, true
		}
	}
	return "", false
}
func (m *backupStorage) load(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := persistence.ReadSecretFile(m.registry, 8<<20, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var locations historyLocations
	if err = decodeStrictJSON(data, &locations); err != nil {
		return err
	}
	if err = locations.validate(); err != nil {
		return err
	}
	// Resolve a prior atomic-save uncertainty before permitting lifecycle changes.
	f, err := os.Open(m.registry)
	if err != nil {
		return err
	}
	err = f.Sync()
	f.Close()
	if err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(m.registry))
	if err != nil {
		return err
	}
	err = d.Sync()
	d.Close()
	if err != nil {
		return err
	}
	m.locations = locations
	for _, location := range locations.Stores {
		if err = ctx.Err(); err != nil {
			return err
		}
		store, err := backupstore.Open(location.Path, location.UDID, location.ID)
		if err == nil {
			var report backupstore.RecoveryReport
			report, err = store.Recover(ctx)
			m.recovery[location.ID] = report
		}
		if err != nil {
			if store != nil {
				_ = store.Close()
				// Open 成功但 Recover 失败说明磁盘上存在真实库，绝不能被空纪元关闭历史例外放行。
				if m.recoverFailed == nil {
					m.recoverFailed = map[string]bool{}
				}
				m.recoverFailed[location.ID] = true
			}
			m.unavailable[location.ID] = err
			continue
		}
		m.stores[location.ID] = store
	}
	return nil
}

func (locations historyLocations) validate() error {
	if locations.Schema != 1 {
		return backupstore.ErrInvalid
	}
	ids := map[string]bool{}
	paths := map[string]bool{}
	for _, location := range locations.Stores {
		if !backupstore.ValidID(location.ID) || !udidPattern.MatchString(location.UDID) || !filepath.IsAbs(location.Path) || filepath.Clean(location.Path) != location.Path || filepath.Base(location.Path) != location.UDID || filepath.Base(filepath.Dir(location.Path)) != "v1" || filepath.Base(filepath.Dir(filepath.Dir(location.Path))) != ".iosbackup-history" || ids[location.ID] || paths[location.Path] {
			return backupstore.ErrInvalid
		}
		ids[location.ID] = true
		paths[location.Path] = true
	}
	preserved := map[historyWorkReference]bool{}
	for _, ref := range locations.PreservedWork {
		if !backupstore.ValidID(ref.StoreID) || !backupstore.ValidID(ref.WorkID) || !ids[ref.StoreID] || preserved[ref] {
			return backupstore.ErrInvalid
		}
		// 后续提交可将 work 消耗为 point；保留清单允许滞后，不要求目录仍在。
		preserved[ref] = true
	}
	for udid, st := range locations.Devices {
		if !udidPattern.MatchString(udid) || !backupstore.ValidID(st.EpochID) || !ids[st.StoreID] || st.Count < 1 || st.Count > 365 || !filepath.IsAbs(st.Root) || filepath.Clean(st.Root) != st.Root {
			return backupstore.ErrInvalid
		}
		if st.Phase != "enabling" && st.Phase != "active" && st.Phase != "disabling" && st.Phase != "disabled" {
			return backupstore.ErrInvalid
		}
		if st.CurrentDeleted && st.DeletedAt.IsZero() || st.CurrentReset && !st.CurrentDeleted {
			return backupstore.ErrInvalid
		}
		if st.TransitionSource != "" && st.TransitionSource != "current" && st.TransitionSource != "normal" && st.TransitionSource != "legacy" {
			return backupstore.ErrInvalid
		}
		if st.TransitionSource == "current" && (st.WritableStore == "" || st.WritableID == "") {
			return backupstore.ErrInvalid
		}
		if st.WritableGeneration.ID != "" && st.WritableGeneration.Validate() != nil {
			return backupstore.ErrInvalid
		}
		for _, location := range locations.Stores {
			if location.ID == st.StoreID && location.UDID != udid {
				return backupstore.ErrInvalid
			}
		}
		refs := [][2]string{{st.LatestStore, st.LatestPoint}, {st.WritableStore, st.WritableID}, {st.RetiredStore, st.RetiredWork}, {st.MigratingStore, st.MigratingWork}}
		// 迁移引用只存在于开启或关闭的转换中，完成转换的同一次登记必须解除。
		if (st.MigratingStore != "" || st.MigratingWork != "") && st.Phase != "enabling" && st.Phase != "disabling" {
			return backupstore.ErrInvalid
		}
		if pending := st.PointDeletion; pending != nil {
			if st.Phase != "active" || !st.CurrentDeleted || pending.Revision == 0 || pending.Generation.Validate() != nil {
				return backupstore.ErrInvalid
			}
			refs = append(refs, [2]string{pending.StoreID, pending.PointID})
		}
		for _, ref := range refs {
			if ref[0] == "" && ref[1] == "" {
				continue
			}
			if !ids[ref[0]] || !backupstore.ValidID(ref[1]) {
				return backupstore.ErrInvalid
			}
			for _, location := range locations.Stores {
				if location.ID == ref[0] && location.UDID != udid {
					return backupstore.ErrInvalid
				}
			}
		}
	}
	return nil
}

// transferStores replaces one device's stores with their verified clones. commit
// receives the exact registry bytes, or nil when the device has nothing recorded
// here. Memory is published, and the clone handles are taken over, only after
// commit accepts those bytes; replaced handles stay open for the source to retire.
func (m *backupStorage) transferStores(udid string, source *backupTransferSource, copied *backupTransferCopy, directory string, commit func([]byte) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.uncertain {
		return backupstore.ErrUncertain
	}
	state, tracked := m.locations.Devices[udid]
	if state != source.History {
		return backupstore.ErrChanged
	}
	if state.PointDeletion != nil {
		return backupstore.ErrBusy
	}
	replaced := make(map[string]historyLocation, len(source.Stores))
	for _, store := range source.Stores {
		replaced[store.Location.ID] = store.Location
	}
	if len(replaced) != len(source.Stores) || len(copied.Locations) != len(replaced) {
		return backupstore.ErrChanged
	}
	after := historyLocations{Schema: m.locations.Schema}
	matched := 0
	for _, location := range m.locations.Stores {
		if location.UDID != udid {
			after.Stores = append(after.Stores, location)
			continue
		}
		if original, ok := replaced[location.ID]; !ok || original != location || m.unavailable[location.ID] != nil || m.stores[location.ID] == nil {
			return backupstore.ErrChanged
		}
		matched++
	}
	if matched != len(replaced) {
		return backupstore.ErrChanged
	}
	published := func(err error) error {
		if errors.Is(err, errBackupTransferCommitUncertain) {
			m.uncertain = true
		}
		return err
	}
	if !tracked && matched == 0 {
		return published(commit(nil))
	}
	fresh := make(map[string]bool, len(copied.Locations))
	for _, location := range copied.Locations {
		if location.UDID != udid || fresh[location.ID] || copied.Stores[location.ID] == nil {
			return backupstore.ErrUncertain
		}
		fresh[location.ID] = true
		after.Stores = append(after.Stores, location)
	}
	for id := range replaced {
		if !fresh[copied.StoreIDs[id]] {
			return backupstore.ErrUncertain
		}
	}
	for _, ref := range m.locations.PreservedWork {
		if _, old := replaced[ref.StoreID]; !old {
			after.PreservedWork = append(after.PreservedWork, ref)
		}
	}
	after.PreservedWork = append(after.PreservedWork, copied.PreservedWork...)
	if m.locations.Devices != nil {
		after.Devices = make(map[string]historyDeviceState, len(m.locations.Devices))
		for key, value := range m.locations.Devices {
			after.Devices[key] = value
		}
	}
	if tracked {
		mapped, ok := copied.Roots[state.Root]
		if !ok {
			return backupstore.ErrUncertain
		}
		// The primary root keeps the spelling saved in the configuration.
		if mapped == copied.Root {
			mapped = directory
		}
		state.Root = mapped
		for _, id := range []*string{&state.StoreID, &state.LatestStore, &state.WritableStore, &state.RetiredStore, &state.MigratingStore} {
			if *id == "" {
				continue
			}
			next, ok := copied.StoreIDs[*id]
			if !ok {
				return backupstore.ErrUncertain
			}
			*id = next
		}
		after.Devices[udid] = state
	}
	if err := after.validate(); err != nil {
		return err
	}
	data, err := json.Marshal(after)
	if err != nil {
		return err
	}
	if len(data) > 8<<20 {
		return backupstore.ErrCapacity
	}
	if err = commit(data); err != nil {
		return published(err)
	}
	m.locations = after
	for id := range replaced {
		delete(m.stores, id)
		delete(m.unavailable, id)
		delete(m.recovery, id)
	}
	for id := range fresh {
		m.stores[id] = copied.Stores[id]
	}
	copied.Stores = nil
	return nil
}

// Caller holds m.mu.
func (m *backupStorage) save() error {
	if m.uncertain {
		return backupstore.ErrUncertain
	}
	data, err := json.Marshal(m.locations)
	if err != nil {
		return err
	}
	if len(data) > 8<<20 {
		return backupstore.ErrCapacity
	}
	write := m.write
	if write == nil {
		write = persistence.WriteFileAtomic
	}
	return write(m.registry, data, 0600)
}
func (m *backupStorage) create(ctx context.Context, backupRoot, udid string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.uncertain {
		return "", backupstore.ErrUncertain
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !udidPattern.MatchString(udid) || !filepath.IsAbs(backupRoot) {
		return "", backupstore.ErrInvalid
	}
	canonical, err := filepath.EvalSymlinks(backupRoot)
	if err != nil {
		return "", err
	}
	path := filepath.Join(canonical, ".iosbackup-history", "v1", udid)
	for _, location := range m.locations.Stores {
		if location.Path == path {
			if m.unavailable[location.ID] != nil {
				return "", m.unavailable[location.ID]
			}
			if m.stores[location.ID] == nil {
				return "", backupstore.ErrUncertain
			}
			return location.ID, nil
		}
	}
	if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return "", backupstore.ErrUncertain
	}
	id, err := backupstore.NewID()
	if err != nil {
		return "", err
	}
	// 先登记身份。即使 rename 后返回错误，也不创建或自动重新认领存储。
	m.locations.Stores = append(m.locations.Stores, historyLocation{ID: id, UDID: udid, Path: path})
	if err = m.save(); err != nil {
		m.unavailable[id] = err
		return "", err
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		m.unavailable[id] = err
		return "", err
	}
	defer root.Close()
	for _, dir := range []string{".iosbackup-history", filepath.Join(".iosbackup-history", "v1")} {
		if err = root.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			m.unavailable[id] = err
			return "", err
		}
		info, e := root.Lstat(dir)
		if e != nil || !info.IsDir() {
			m.unavailable[id] = backupstore.ErrUnsafe
			return "", backupstore.ErrUnsafe
		}
		f, e := root.Open(dir)
		if e != nil {
			m.unavailable[id] = e
			return "", e
		}
		e = f.Sync()
		f.Close()
		if e != nil {
			m.unavailable[id] = e
			return "", e
		}
	}
	// 刷盘新建管理目录的父入口，避免重启只留下配置登记而目录未持久化。
	for _, dir := range []string{".", ".iosbackup-history"} {
		f, e := root.Open(dir)
		if e != nil {
			return "", e
		}
		e = f.Sync()
		f.Close()
		if e != nil {
			return "", e
		}
	}
	store, err := backupstore.Create(path, udid, id, time.Now().UTC())
	if err != nil {
		m.unavailable[id] = err
		return "", err
	}
	m.stores[id] = store
	return id, nil
}
func (m *backupStorage) prepare(ctx context.Context, id, job, baseline string, options backupstore.CopyOptions) (backupstore.Work, backupstore.CopyReport, error) {
	return m.prepareFrom(ctx, id, job, id, baseline, options)
}
func (m *backupStorage) prepareFrom(ctx context.Context, id, job, sourceID, baseline string, options backupstore.CopyOptions) (backupstore.Work, backupstore.CopyReport, error) {
	var report backupstore.CopyReport
	// 实例共用一个大 I/O 槽；队列等待期间仍可取消。
	if options.Progress != nil {
		options.Progress(backupstore.CopyReport{Phase: "waiting"})
	}
	select {
	case <-ctx.Done():
		return backupstore.Work{}, report, ctx.Err()
	case m.slot <- struct{}{}:
	}
	defer func() { <-m.slot }()
	if err := ctx.Err(); err != nil {
		return backupstore.Work{}, report, err
	}
	m.mu.Lock()
	if m.uncertain {
		m.mu.Unlock()
		return backupstore.Work{}, report, backupstore.ErrUncertain
	}
	store, err := m.stores[id], m.unavailable[id]
	m.mu.Unlock()
	if err != nil {
		return backupstore.Work{}, report, err
	}
	if store == nil {
		return backupstore.Work{}, report, backupstore.ErrInvalid
	}
	var source *backupstore.Lease
	if baseline != "" {
		sourceStore, err := m.store(sourceID)
		if err != nil {
			return backupstore.Work{}, report, err
		}
		catalog, err := sourceStore.Snapshot()
		if err != nil {
			return backupstore.Work{}, report, err
		}
		if catalog.Points[baseline].State != "normal" {
			return backupstore.Work{}, report, backupstore.ErrInvalid
		}
		source, err = sourceStore.Acquire(baseline)
		if err != nil {
			return backupstore.Work{}, report, err
		}
		defer source.Close()
	}
	work, err := store.NewWork(job)
	if err != nil {
		return work, report, err
	}
	if source == nil {
		reserve := options.ReserveBytes
		if reserve == 0 {
			reserve = 16 << 20
		}
		var capacity backupstore.Capacity
		capacity, err = backupstore.StorageCapacity(work.Parent)
		if err == nil && (capacity.BytesKnown && capacity.Bytes < reserve || capacity.InodesKnown && capacity.Inodes < 33) {
			err = backupstore.ErrCapacity
		}
		if err == nil {
			err = os.Mkdir(work.Directory, 0700)
		}
	} else {
		report, err = backupstore.CopyTree(ctx, source.Directory, work.Directory, options)
	}
	if err != nil {
		cleanupErr := store.AbortWork(context.Background(), work.ID)
		return work, report, errors.Join(err, cleanupErr)
	}
	return work, report, nil
}
func (m *backupStorage) close() error {
	m.mu.Lock()
	stores := make([]*backupstore.Store, 0, len(m.stores))
	for _, s := range m.stores {
		stores = append(stores, s)
	}
	m.uncertain = true
	m.mu.Unlock()
	var result error
	for _, s := range stores {
		result = errors.Join(result, s.Close())
	}
	return result
}

func (app *application) recoverBackupStorage(ctx context.Context) error {
	generations := app.generationRegistry()
	if err := generations.recoverExisting(); err != nil {
		return fmt.Errorf("load backup generations: %w", err)
	}
	storage := newBackupStorage(filepath.Join(app.paths.ConfigsRoot, "history-stores.json"), app.plistLimit())
	if err := storage.load(ctx); err != nil {
		_ = storage.close()
		return err
	}
	// 整理保存的暂停、失败和可疑标记只在内存里，重新载入存储时一律清空，由下面的扫描重新登记为排队。
	app.sealingController().reset()
	for udid := range storage.locations.Devices {
		if _, err := storage.reconcileHistoryLatest(udid); err != nil {
			if storage.uncertain {
				_ = storage.close()
				return err
			}
			app.addErrorLog(udid, fmt.Sprintf("event=backup.history_reconcile_unavailable error=%v", err))
			continue
		}
		if err := storage.reclaimHistoryWork(ctx, udid); err != nil {
			_ = storage.close()
			return fmt.Errorf("retain uncommitted backup work: %w", err)
		}
	}
	// 存储可用之后，把盘上没有生命周期引用的待整理保存事务登记进内存快照，交给后台自动续做。
	// 只存在于库登记而没有设备登记的设备同样要覆盖。
	udidSet := make(map[string]struct{}, len(storage.locations.Devices)+len(storage.locations.Stores))
	for udid := range storage.locations.Devices {
		udidSet[udid] = struct{}{}
	}
	for _, loc := range storage.locations.Stores {
		udidSet[loc.UDID] = struct{}{}
	}
	udids := make([]string, 0, len(udidSet))
	for udid := range udidSet {
		udids = append(udids, udid)
	}
	sort.Strings(udids)
	for _, udid := range udids {
		scan, err := storage.scanSealingWork(ctx, udid, false)
		if err != nil {
			continue
		}
		for _, point := range scan.Sealing {
			app.addWarnLog(udid, fmt.Sprintf("event=backup.history_sealing_work_preserved store_id=%s work_id=%s job_id=%s", point.StoreID, point.ID, point.JobID))
		}
		app.seedSealingSnapshots(udid, scan.Sealing, scan.StagedWork)
	}
	app.mu.Lock()
	app.backupStorage = storage
	app.mu.Unlock()
	app.sealingController().wake()
	for id, err := range storage.unavailable {
		app.addErrorLog("SYSTEM", fmt.Sprintf("event=backup.history_store_unavailable store_id=%s error=%v", id, err))
	}
	return nil
}
