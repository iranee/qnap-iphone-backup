package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
)

type backupTransferDirectory struct {
	Root      string
	Directory string
}

type backupTransferStore struct {
	Location historyLocation
	Hold     *backupstore.TransferHold
}

type backupTransferSource struct {
	Config      backupConfig
	History     historyDeviceState
	Generations backupGenerations
	Stores      []backupTransferStore
	Legacy      []backupTransferDirectory

	release func()
	once    sync.Once
	err     error
}

func (app *application) holdBackupTransferSource(ctx context.Context, udid string) (_ *backupTransferSource, retErr error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !udidPattern.MatchString(udid) {
		return nil, backupstore.ErrInvalid
	}
	// 还有等待整理保存的备份时不切换保存位置。扫盘要在取配置锁之前做。
	if err := app.sealingPendingWorkAdmission(ctx, udid); err != nil {
		return nil, err
	}
	app.configPersistMu.Lock()
	app.mu.Lock()
	if err := app.deviceArchiveBlockedUnsafe(udid); err != nil {
		app.mu.Unlock()
		app.configPersistMu.Unlock()
		return nil, err
	}
	cfg := cloneBackupConfig(app.configs[udid])
	if cfg == nil {
		app.mu.Unlock()
		app.configPersistMu.Unlock()
		return nil, errDeviceNotFound
	}
	if app.deviceRemovalBusyUnsafe(udid) {
		app.mu.Unlock()
		app.configPersistMu.Unlock()
		return nil, errDeviceBusy
	}
	if app.sealing != nil && app.sealing.hasPendingOrActive(udid) {
		app.mu.Unlock()
		app.configPersistMu.Unlock()
		return nil, newHistoryAdmissionError(i18n.HistoryPendingWork, errHistoryPendingWork)
	}
	if err := app.connectionAdmissionUnsafe(nil); err != nil {
		app.mu.Unlock()
		app.configPersistMu.Unlock()
		return nil, err
	}
	storage, generations := app.backupStorage, app.backupGenerations
	if cfg.BackupDirectory == "" {
		cfg.BackupDirectory = app.paths.BackupsRoot
	}
	app.backupInProgress[udid] = true
	app.mu.Unlock()
	resumePortable := app.configStore.holdPortableSync(udid)
	previousDirectories := app.configStore.previousDirectoriesFor(udid)
	app.configPersistMu.Unlock()

	source := &backupTransferSource{Config: *cfg}
	source.release = func() {
		app.configPersistMu.Lock()
		resumePortable()
		manager := app.lockBackupIndexFinish()
		app.mu.Lock()
		delete(app.backupInProgress, udid)
		app.mu.Unlock()
		if manager != nil {
			manager.releaseWriteUnsafe(udid)
			manager.mu.Unlock()
		}
		app.configPersistMu.Unlock()
		app.broadcastStatus()
	}
	ok := false
	defer func() {
		if !ok {
			retErr = errors.Join(retErr, source.Close())
		}
	}()
	// 设备已经占住，后台续做进不来，这里再看一次盘上有没有等待整理保存的备份。
	if err := app.sealingPendingWorkAdmission(ctx, udid); err != nil {
		return nil, err
	}
	// Current readers must finish before either legacy trees or writable work are copied.
	app.beginBackupIndexWrite(udid, cfg.BackupDirectory, false)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if storage != nil {
		if err := storage.holdTransferStores(ctx, udid, source); err != nil {
			return nil, err
		}
	}
	source.Generations = backupGenerations{Schema: 1, UDID: udid, Generations: map[string]backupstore.Generation{}}
	if generations != nil {
		var err error
		source.Generations, err = generations.load(udid)
		if err != nil {
			return nil, err
		}
		if source.Generations.Pending != nil || len(source.Generations.Unresolved) != 0 {
			return nil, errGenerationUncertain
		}
	}
	roots := append([]string{cfg.BackupDirectory}, previousDirectories...)
	if source.History.Root != "" {
		roots = append(roots, source.History.Root)
	}
	for _, store := range source.Stores {
		roots = append(roots, filepath.Dir(filepath.Dir(filepath.Dir(store.Location.Path))))
	}
	var err error
	source.Legacy, err = backupTransferLegacyDirectories(ctx, udid, roots)
	if err != nil {
		return nil, err
	}
	ok = true
	return source, nil
}

func (m *backupStorage) holdTransferStores(ctx context.Context, udid string, source *backupTransferSource) error {
	m.mu.Lock()
	if m.uncertain {
		m.mu.Unlock()
		return backupstore.ErrUncertain
	}
	source.History = m.locations.Devices[udid]
	if source.History.Phase == "enabling" || source.History.Phase == "disabling" || source.History.PointDeletion != nil || source.History.MigratingWork != "" {
		m.mu.Unlock()
		return backupstore.ErrBusy
	}
	locations := make([]historyLocation, 0)
	stores := make(map[string]*backupstore.Store)
	for _, location := range m.locations.Stores {
		if location.UDID != udid {
			continue
		}
		if err := m.unavailable[location.ID]; err != nil {
			m.mu.Unlock()
			return err
		}
		store := m.stores[location.ID]
		if store == nil || stores[location.ID] != nil || filepath.Base(location.Path) != udid || filepath.Base(filepath.Dir(location.Path)) != "v1" || filepath.Base(filepath.Dir(filepath.Dir(location.Path))) != ".iosbackup-history" {
			m.mu.Unlock()
			return backupstore.ErrUncertain
		}
		locations = append(locations, location)
		stores[location.ID] = store
	}
	m.mu.Unlock()
	sort.Slice(locations, func(i, j int) bool { return locations[i].ID < locations[j].ID })
	for _, location := range locations {
		hold, err := stores[location.ID].HoldTransfer(ctx)
		if err != nil {
			return err
		}
		source.Stores = append(source.Stores, backupTransferStore{Location: location, Hold: hold})
		if hold.Identity.ID != location.ID || hold.Identity.UDID != udid || hold.Directory != location.Path {
			return backupstore.ErrUncertain
		}
	}
	state := source.History
	for _, id := range []string{state.StoreID, state.LatestStore, state.WritableStore, state.RetiredStore, state.MigratingStore} {
		if id != "" && stores[id] == nil {
			return backupstore.ErrUncertain
		}
	}
	if state.LatestPoint != "" {
		found := false
		for _, store := range source.Stores {
			if store.Location.ID == state.LatestStore {
				_, found = store.Hold.Catalog.Points[state.LatestPoint]
			}
		}
		if !found {
			return backupstore.ErrUncertain
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.uncertain {
		return backupstore.ErrUncertain
	}
	if m.locations.Devices[udid] != state {
		return backupstore.ErrChanged
	}
	matched := 0
	for _, location := range m.locations.Stores {
		if location.UDID != udid {
			continue
		}
		if m.unavailable[location.ID] != nil || m.stores[location.ID] != stores[location.ID] {
			return backupstore.ErrChanged
		}
		found := false
		for _, original := range locations {
			if original == location {
				found = true
				break
			}
		}
		if !found {
			return backupstore.ErrChanged
		}
		matched++
	}
	if matched != len(locations) {
		return backupstore.ErrChanged
	}
	return ctx.Err()
}

func backupTransferLegacyDirectories(ctx context.Context, udid string, roots []string) ([]backupTransferDirectory, error) {
	var result []backupTransferDirectory
	var identities []os.FileInfo
	seen := make(map[string]bool)
	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !filepath.IsAbs(root) {
			return nil, backupstore.ErrInvalid
		}
		root = filepath.Clean(root)
		if seen[root] {
			continue
		}
		seen[root] = true
		directory := filepath.Join(root, udid)
		info, err := os.Lstat(directory)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, backupstore.ErrUnsafe
		}
		resolved, err := filepath.EvalSymlinks(directory)
		if err != nil {
			return nil, err
		}
		actual, err := os.Lstat(resolved)
		if err != nil {
			return nil, err
		}
		if !actual.IsDir() || !os.SameFile(info, actual) {
			return nil, backupstore.ErrChanged
		}
		duplicate := false
		for _, other := range identities {
			if os.SameFile(other, actual) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			identities = append(identities, actual)
			result = append(result, backupTransferDirectory{Root: root, Directory: resolved})
		}
	}
	return result, ctx.Err()
}

func (s *backupTransferSource) Close() error {
	s.once.Do(func() {
		for i := len(s.Stores) - 1; i >= 0; i-- {
			s.err = errors.Join(s.err, s.Stores[i].Hold.Close())
		}
		s.release()
	})
	return s.err
}

// Retire closes the replaced in-process store handles before queued operations
// can resume on them. It touches no source data on disk.
func (s *backupTransferSource) Retire() error {
	s.once.Do(func() {
		for i := len(s.Stores) - 1; i >= 0; i-- {
			s.err = errors.Join(s.err, s.Stores[i].Hold.Retire())
		}
		s.release()
	})
	return s.err
}
