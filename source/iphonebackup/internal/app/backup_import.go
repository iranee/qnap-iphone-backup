package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
	"iphonebackup/internal/persistence"
)

const (
	backupImportScanLimit  = 200
	backupImportPointLimit = 50
	backupImportStoreLimit = 16 << 20
	backupImportHistoryDir = ".iosbackup-history/v1"

	backupImportInspectTimeout = 2 * time.Minute
	backupImportApplyTimeout   = 10 * time.Minute
)

var (
	errBackupImportIncomplete = errors.New("backup store has uncommitted work")
	errBackupImportEmpty      = errors.New("backup store has no finished backup")
)

type backupImportPoint struct {
	ID          string    `json:"id"`
	CompletedAt time.Time `json:"completed_at"`
	Bytes       int64     `json:"bytes"`
	BytesKnown  bool      `json:"bytes_known"`
	State       string    `json:"state"`
	Kind        string    `json:"kind"`
	Pinned      bool      `json:"pinned"`
	Manual      bool      `json:"manual"`
}

type backupImportCandidate struct {
	UDID           string                `json:"udid"`
	Name           string                `json:"name"`
	DeviceType     string                `json:"device_type"`
	ProductVersion string                `json:"product_version,omitempty"`
	Path           string                `json:"path"`
	Layout         string                `json:"layout"` // history | flat | none
	HasSettings    bool                  `json:"has_settings"`
	Settings       *portableDeviceConfig `json:"settings,omitempty"`
	Points         []backupImportPoint   `json:"points"`
	PointCount     int                   `json:"point_count"`
	LatestAt       *time.Time            `json:"latest_at,omitempty"`
	Encrypted      bool                  `json:"encrypted"`
	Registered     bool                  `json:"registered"`
	Importable     bool                  `json:"importable"`
	Reason         string                `json:"reason,omitempty"`
	ReasonText     string                `json:"reason_text,omitempty"`

	storeID     string
	latest      backupstore.Point
	retained    int
	uncommitted bool
	unreadable  bool
	adopted     bool
	count       int
}

func importDirectoryNames(root *os.Root, dir string, limit int) []string {
	probe := ""
	for _, part := range strings.Split(dir, "/") {
		if part == "." {
			continue
		}
		probe = filepath.Join(probe, part)
		info, err := root.Lstat(probe)
		if err != nil || !info.IsDir() {
			return nil
		}
	}
	directory, err := root.Open(dir)
	if err != nil {
		return nil
	}
	defer directory.Close()
	entries, _ := directory.ReadDir(limit)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

func readImportFile(root *os.Root, name string, limit int64, target any) error {
	file, _, err := openBackupIndexRegular(root, name)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	if int64(len(data)) > limit {
		return backupstore.ErrCapacity
	}
	return decodeStrictJSON(data, target)
}

func latestNormalPoint(catalog backupstore.Catalog) backupstore.Point {
	var latest backupstore.Point
	for _, p := range catalog.Points {
		if p.State == "normal" && (latest.ID == "" || p.CommittedAt.After(latest.CommittedAt) || p.CommittedAt.Equal(latest.CommittedAt) && p.ID > latest.ID) {
			latest = p
		}
	}
	return latest
}

// 当前周期、当前备份代里按份数保留的备份点数，用来推算不会清掉旧版本的保留份数。
func retainedPointCount(catalog backupstore.Catalog, latest backupstore.Point) int {
	count := 0
	for _, p := range catalog.Points {
		if p.State == "normal" && !p.Pinned && !p.Manual && p.EpochID == latest.EpochID && p.Generation.ID == latest.Generation.ID {
			count++
		}
	}
	return count
}

func (app *application) fillImportHistory(ctx context.Context, root *os.Root, c *backupImportCandidate) {
	dir := backupImportHistoryDir + "/" + c.UDID
	var identity backupstore.Identity
	var catalog backupstore.Catalog
	if readImportFile(root, dir+"/store.json", backupImportStoreLimit, &identity) != nil ||
		readImportFile(root, dir+"/catalog.json", backupImportStoreLimit, &catalog) != nil ||
		identity.UDID != c.UDID || catalog.Validate(identity) != nil {
		c.unreadable = true
		return
	}
	c.storeID = identity.ID
	for _, name := range importDirectoryNames(root, dir+"/transactions", 4096) {
		if strings.HasPrefix(name, ".atomic-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		var transaction struct {
			Phase string `json:"phase"`
		}
		file, _, err := openBackupIndexRegular(root, dir+"/transactions/"+name)
		if err != nil {
			c.unreadable = true
			return
		}
		data, err := io.ReadAll(io.LimitReader(file, 1<<20))
		file.Close()
		if err != nil || json.Unmarshal(data, &transaction) != nil {
			c.unreadable = true
			return
		}
		if transaction.Phase == "work" || transaction.Phase == "sealing" {
			c.uncommitted = true
		}
	}
	points := make([]backupstore.Point, 0, len(catalog.Points))
	for _, p := range catalog.Points {
		points = append(points, p)
	}
	sort.Slice(points, func(i, j int) bool {
		if !points[i].CompletedAt.Equal(points[j].CompletedAt) {
			return points[i].CompletedAt.After(points[j].CompletedAt)
		}
		return points[i].ID > points[j].ID
	})
	c.PointCount = len(points)
	for i, p := range points {
		if i == backupImportPointLimit {
			break
		}
		c.Points = append(c.Points, backupImportPoint{ID: p.ID, CompletedAt: p.CompletedAt, Bytes: p.Bytes, BytesKnown: p.BytesKnown, State: p.State, Kind: p.Generation.Kind, Pinned: p.Pinned, Manual: p.Manual})
	}
	c.latest = latestNormalPoint(catalog)
	if c.latest.ID == "" {
		return
	}
	completed := c.latest.CompletedAt
	c.LatestAt = &completed
	c.Encrypted = c.latest.Generation.Kind == "encrypted"
	c.retained = retainedPointCount(catalog, c.latest)
	app.fillImportInfo(ctx, root, dir+"/objects/"+c.latest.ID+"/"+c.UDID, c)
}

func (app *application) fillImportInfo(ctx context.Context, root *os.Root, dir string, c *backupImportCandidate) {
	info, err := app.plistLimit().readPlist(ctx, root, dir+"/Info.plist", nil)
	if err != nil {
		return
	}
	if name, ok := info["Device Name"].(string); ok && c.Name == "" {
		c.Name = name
	}
	if product, ok := info["Product Type"].(string); ok && c.DeviceType == "" {
		c.DeviceType = product
	}
	if version, ok := info["Product Version"].(string); ok {
		c.ProductVersion = version
	}
	if c.LatestAt == nil {
		if date, ok := info["Last Backup Date"].(time.Time); ok {
			c.LatestAt = &date
		}
	}
}

func (app *application) importCandidate(ctx context.Context, root *os.Root, path, udid string) backupImportCandidate {
	c := backupImportCandidate{UDID: udid, Path: path, Layout: "none", Points: []backupImportPoint{}}
	portable, err := readPortableConfig(root, udid)
	if err == nil {
		c.HasSettings, c.Settings = true, &portable
		c.Name, c.DeviceType = portable.Name, portable.DeviceType
	}
	if info, err := root.Lstat(backupImportHistoryDir + "/" + udid); err == nil && info.IsDir() {
		c.Layout = "history"
		app.fillImportHistory(ctx, root, &c)
	} else if info, err := root.Lstat(udid + "/Manifest.plist"); err == nil && info.Mode().IsRegular() {
		c.Layout = "flat"
		c.PointCount = 1
		app.fillImportInfo(ctx, root, udid, &c)
		if manifest, err := app.plistLimit().readPlist(ctx, root, udid+"/Manifest.plist", nil); err == nil {
			c.Encrypted = manifest["IsEncrypted"] == true
		}
	}
	if c.Name == "" {
		if base, tail := filepath.Base(path), " "+deviceFolderTail(udid); strings.HasSuffix(base, tail) {
			c.Name = strings.TrimSuffix(base, tail)
		}
	}
	app.decideImport(&c)
	return c
}

func (app *application) decideImport(c *backupImportCandidate) {
	app.mu.RLock()
	cfg := cloneBackupConfig(app.configs[c.UDID])
	storage := app.backupStorage
	blocked := app.backupTransferUncertain || app.deviceRemovalPending[c.UDID]
	app.mu.RUnlock()
	c.Registered = cfg != nil && cfg.RegistrationState == registrationRegistered && cfg.RemovedAt == nil
	c.count = 2
	if c.Settings != nil && c.Settings.History.Count >= 1 && c.Settings.History.Count <= 365 {
		c.count = c.Settings.History.Count
	} else if c.retained+1 > c.count {
		c.count = min(c.retained+1, 365)
	}
	switch {
	case blocked:
		c.Reason = i18n.Busy
	case cfg != nil && cfg.RemovedAt != nil:
		c.Reason = i18n.ImportDeviceRemoved
	case c.unreadable:
		c.Reason = i18n.ImportUnreadable
	case c.uncommitted:
		c.Reason = i18n.ImportStoreIncomplete
	case c.Layout == "history" && c.latest.ID == "":
		c.Reason = i18n.ImportNoUsableBackup
	case c.Layout == "history" && c.Settings != nil && !c.Settings.History.Enabled:
		c.Reason = i18n.ImportHistoryDisabled
	case c.Layout == "history" && storage == nil:
		c.Reason = i18n.Busy
	case c.Layout != "history" && c.Registered && filepath.Clean(cfg.BackupDirectory) == c.Path:
		c.Reason = i18n.ImportAlreadyHere
	}
	if c.Reason != "" || storage == nil {
		c.Importable = c.Reason == ""
		return
	}
	state, used, err := storage.adoption(c.UDID, c.storeID)
	switch {
	case err != nil:
		c.Reason = i18n.Busy
	case c.Layout == "history" && state.EpochID != "" && state.StoreID == c.storeID && state.Root == c.Path && state.Phase == "active":
		// 上一次已经接回、只差设置没写完，允许接着做完。
		c.adopted, c.count = true, state.Count
		c.Reason = ""
		if c.Registered && filepath.Clean(cfg.BackupDirectory) == c.Path && cfg.History.Enabled {
			c.Reason = i18n.ImportAlreadyHere
		}
	case state.EpochID != "" || used == c.UDID:
		c.Reason = i18n.ImportDeviceHasHistory
	case used != "":
		c.Reason = i18n.ImportStoreInUse
	}
	c.Importable = c.Reason == ""
}

func (app *application) scanImportFolder(ctx context.Context, root *os.Root, path string) []backupImportCandidate {
	seen := map[string]bool{}
	var udids []string
	add := func(udid string) {
		if udidPattern.MatchString(udid) && !seen[udid] && len(udids) < backupImportScanLimit {
			seen[udid] = true
			udids = append(udids, udid)
		}
	}
	names := importDirectoryNames(root, ".", 4096)
	for _, name := range names {
		if udid, ok := strings.CutPrefix(name, "iphonebackup-device-"); ok && strings.HasSuffix(udid, ".json") {
			add(strings.TrimSuffix(udid, ".json"))
		}
	}
	for _, name := range importDirectoryNames(root, backupImportHistoryDir, 4096) {
		add(name)
	}
	for _, name := range names {
		if !udidPattern.MatchString(name) || seen[name] {
			continue
		}
		if info, err := root.Lstat(name + "/Manifest.plist"); err == nil && info.Mode().IsRegular() {
			add(name)
		}
	}
	found := make([]backupImportCandidate, 0, len(udids))
	for _, udid := range udids {
		if ctx.Err() != nil {
			break
		}
		c := app.importCandidate(ctx, root, path, udid)
		if c.Layout == "none" && !c.HasSettings {
			continue
		}
		found = append(found, c)
	}
	return found
}

// descend 为真时，所选文件夹里没有内容就再往下看一层。
func (app *application) inspectImportFolder(ctx context.Context, path string, descend bool) ([]backupImportCandidate, error) {
	parent, relative, _, err := app.openDirectoryRoot(path)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	root, err := parent.OpenRoot(relative)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	found := app.scanImportFolder(ctx, root, path)
	if len(found) != 0 || !descend {
		return found, ctx.Err()
	}
	scanned := 0
	for _, name := range importDirectoryNames(root, ".", 4096) {
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "@") {
			continue
		}
		if info, err := root.Lstat(name); err != nil || !info.IsDir() {
			continue
		}
		if scanned++; scanned > backupImportScanLimit || ctx.Err() != nil {
			break
		}
		child, err := root.OpenRoot(name)
		if err != nil {
			continue
		}
		found = append(found, app.scanImportFolder(ctx, child, filepath.Join(path, name))...)
		child.Close()
	}
	return found, ctx.Err()
}

// adoption 返回设备现有的历史状态，以及这份备份（或这台设备）已登记在哪台设备名下。
func (m *backupStorage) adoption(udid, storeID string) (historyDeviceState, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.uncertain {
		return historyDeviceState{}, "", backupstore.ErrUncertain
	}
	used := ""
	for _, location := range m.locations.Stores {
		if location.UDID == udid {
			used = udid
			break
		}
		if storeID != "" && location.ID == storeID {
			used = location.UDID
		}
	}
	return m.locations.Devices[udid], used, nil
}

func (m *backupStorage) adoptedLocations(udid, storeID string, add *historyLocation, state historyDeviceState) historyLocations {
	after := historyLocations{Schema: m.locations.Schema, Devices: make(map[string]historyDeviceState, len(m.locations.Devices)+1)}
	for id, device := range m.locations.Devices {
		if id != udid {
			after.Devices[id] = device
		}
	}
	for _, location := range m.locations.Stores {
		if location.ID != storeID {
			after.Stores = append(after.Stores, location)
		}
	}
	for _, ref := range m.locations.PreservedWork {
		if ref.StoreID != storeID {
			after.PreservedWork = append(after.PreservedWork, ref)
		}
	}
	if add != nil {
		after.Stores = append(after.Stores, *add)
		after.Devices[udid] = state
	}
	if len(after.Devices) == 0 {
		after.Devices = nil
	}
	return after
}

func (m *backupStorage) writeLocations(after historyLocations) error {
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
	write := m.write
	if write == nil {
		write = persistence.WriteFileAtomic
	}
	return write(m.registry, data, 0600)
}

// adopt 把一份已有的历史备份登记给还没有历史记录的设备。只做启动时同样的恢复检查，不改写备份点。
func (m *backupStorage) adopt(ctx context.Context, canonicalRoot, cleanRoot, udid, storeID string, count int) (backupstore.Point, []backupstore.Generation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var none backupstore.Point
	if m.uncertain {
		return none, nil, backupstore.ErrUncertain
	}
	path := filepath.Join(canonicalRoot, ".iosbackup-history", "v1", udid)
	if _, tracked := m.locations.Devices[udid]; tracked || m.stores[storeID] != nil {
		return none, nil, backupstore.ErrConflict
	}
	for _, location := range m.locations.Stores {
		if location.ID == storeID || location.Path == path || location.UDID == udid {
			return none, nil, backupstore.ErrConflict
		}
	}
	store, err := backupstore.Open(path, udid, storeID)
	if err != nil {
		return none, nil, err
	}
	keep := false
	defer func() {
		if !keep {
			store.Close()
		}
	}()
	report, err := store.Recover(ctx)
	if err != nil {
		return none, nil, err
	}
	work, err := store.UncommittedWork()
	if err != nil {
		return none, nil, err
	}
	if len(work) != 0 {
		return none, nil, errBackupImportIncomplete
	}
	// UncommittedWork 不含等待整理保存的备份，这里单独再看一次，有就同样不收编。
	sealing, err := store.SealingWork()
	if err != nil {
		return none, nil, err
	}
	if len(sealing) != 0 {
		return none, nil, errBackupImportIncomplete
	}
	catalog, err := store.Snapshot()
	if err != nil {
		return none, nil, err
	}
	latest := latestNormalPoint(catalog)
	if latest.ID == "" {
		return none, nil, errBackupImportEmpty
	}
	state := historyDeviceState{EpochID: latest.EpochID, Phase: "active", Count: count, Root: cleanRoot, StoreID: storeID, LatestStore: storeID, LatestPoint: latest.ID, MigrationDone: true}
	after := m.adoptedLocations(udid, storeID, &historyLocation{ID: storeID, UDID: udid, Path: path}, state)
	if err = m.writeLocations(after); err != nil {
		return none, nil, err
	}
	m.locations = after
	m.stores[storeID] = store
	m.recovery[storeID] = report
	delete(m.unavailable, storeID)
	keep = true
	seen := map[string]bool{}
	var generations []backupstore.Generation
	for _, p := range catalog.Points {
		if !seen[p.Generation.ID] {
			seen[p.Generation.ID] = true
			generations = append(generations, p.Generation)
		}
	}
	return latest, generations, nil
}

// unadopt 撤回刚做的登记；备份文件本身从不改动。
func (m *backupStorage) unadopt(udid, storeID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.uncertain {
		return backupstore.ErrUncertain
	}
	if state := m.locations.Devices[udid]; state.StoreID != storeID {
		return backupstore.ErrChanged
	}
	after := m.adoptedLocations(udid, storeID, nil, historyDeviceState{})
	if err := m.writeLocations(after); err != nil {
		return err
	}
	m.locations = after
	store := m.stores[storeID]
	delete(m.stores, storeID)
	delete(m.recovery, storeID)
	if store != nil {
		return store.Close()
	}
	return nil
}

func importErrorCode(err error) string {
	var coded *i18n.Error
	switch {
	case errors.As(err, &coded):
		return coded.Code
	case errors.Is(err, errBackupImportIncomplete):
		return i18n.ImportStoreIncomplete
	case errors.Is(err, errBackupImportEmpty):
		return i18n.ImportNoUsableBackup
	case errors.Is(err, backupstore.ErrConflict):
		return i18n.ImportDeviceHasHistory
	case errors.Is(err, backupstore.ErrBusy), errors.Is(err, errDeviceBusy):
		return i18n.Busy
	case errors.Is(err, os.ErrNotExist):
		return i18n.ImportNothingFound
	case errors.Is(err, backupstore.ErrInvalid), errors.Is(err, backupstore.ErrUnsafe), errors.Is(err, backupstore.ErrUncertain):
		return i18n.ImportUnreadable
	}
	return i18n.ImportFailed
}

func (app *application) importPasswordMatches(ctx context.Context, c backupImportCandidate, password string) bool {
	parent, relative, _, err := app.openDirectoryRoot(c.Path)
	if err != nil {
		return false
	}
	defer parent.Close()
	root, err := parent.OpenRoot(relative)
	if err != nil {
		return false
	}
	defer root.Close()
	manifest, err := app.plistLimit().readPlist(ctx, root, backupImportHistoryDir+"/"+c.UDID+"/objects/"+c.latest.ID+"/"+c.UDID+"/Manifest.plist", nil)
	if err != nil {
		return false
	}
	keybag, ok := manifest["BackupKeyBag"].([]byte)
	return ok && backupKeybagPasswordMatches(ctx, keybag, password)
}

func (app *application) importedConfig(c backupImportCandidate) backupConfig {
	app.mu.RLock()
	existing := cloneBackupConfig(app.configs[c.UDID])
	app.mu.RUnlock()
	var cfg backupConfig
	if existing != nil {
		cfg = *existing
	} else {
		cfg = *app.defaultBackupConfig(c.UDID, c.Name)
	}
	if !c.Registered {
		cfg.AutoBackupEnabled, cfg.RestoreEnabled = false, false
	}
	cfg.UDID, cfg.RegistrationState, cfg.RemovedAt, cfg.HistoryPolicyPending = c.UDID, registrationRegistered, nil, false
	cfg.BackupDirectory = c.Path
	if cfg.Name == "" {
		cfg.Name = c.Name
	}
	if cfg.DeviceType == "" {
		cfg.DeviceType = c.DeviceType
	}
	if s := c.Settings; s != nil {
		if validConnectionMode(s.ConnectionMode) {
			cfg.ConnectionMode = s.ConnectionMode
		}
		if validateClock("start_time", s.StartTime) == nil && validateClock("end_time", s.EndTime) == nil {
			cfg.StartTime, cfg.EndTime = s.StartTime, s.EndTime
		}
		if s.BackupInterval >= 1 && s.BackupInterval <= 720 {
			cfg.BackupInterval = s.BackupInterval
		}
		if s.MinBatteryLevel >= 0 && s.MinBatteryLevel <= 100 {
			cfg.MinBatteryLevel = s.MinBatteryLevel
		}
		cfg.OnlyWhenCharging = s.OnlyWhenCharging
	}
	switch c.Layout {
	case "history":
		cfg.History = backupstore.Policy{Enabled: true, Count: c.count}
		if cfg.LastBackup.IsZero() {
			cfg.LastBackup = c.latest.CompletedAt
		}
	case "flat":
		cfg.History = backupstore.Policy{Count: c.count}
		if cfg.LastBackup.IsZero() && c.LatestAt != nil {
			cfg.LastBackup = *c.LatestAt
		}
	default:
		cfg.History = backupstore.Policy{Enabled: c.Settings != nil && c.Settings.History.Enabled, Count: c.count}
	}
	app.applyBackupConfigDefaults(&cfg)
	return cfg
}

func (app *application) applyBackupImport(ctx context.Context, path, udid, password string) (backupImportCandidate, error) {
	// 这台设备还有等待整理保存的备份时不接受导入。扫盘要在取配置锁之前做。
	if err := app.sealingPendingWorkAdmission(ctx, udid); err != nil {
		return backupImportCandidate{}, err
	}
	app.configPersistMu.Lock()
	defer app.configPersistMu.Unlock()
	found, err := app.inspectImportFolder(ctx, path, false)
	if err != nil {
		return backupImportCandidate{}, err
	}
	var c backupImportCandidate
	for _, candidate := range found {
		if candidate.UDID == udid {
			c = candidate
		}
	}
	if c.UDID == "" {
		return c, i18n.NewError(i18n.ImportNothingFound, nil)
	}
	if !c.Importable {
		return c, i18n.NewError(c.Reason, nil)
	}
	if password != "" && c.Layout == "history" && c.Encrypted && !app.importPasswordMatches(ctx, c, password) {
		return c, i18n.NewError(i18n.BackupPasswordIncorrect, nil)
	}
	release, err := app.acquireHistoryMutation(udid)
	if err != nil {
		return c, err
	}
	defer release()
	if app.sealingController().hasPendingOrActive(udid) {
		return c, newHistoryAdmissionError(i18n.HistoryPendingWork, errHistoryPendingWork)
	}
	cfg := app.importedConfig(c)
	roots, err := app.backupDirectoryRoots()
	if err != nil {
		return c, err
	}
	if err = validateBackupConfig(cfg, roots); err != nil {
		return c, i18n.NewError(i18n.ConfigInvalid, nil)
	}
	if deviceMediaPath(app.volumeProbe().mounts(), cfg.BackupDirectory) {
		return c, i18n.NewError(i18n.BackupDirectoryNotAllowed, nil)
	}
	app.mu.RLock()
	storage := app.backupStorage
	app.mu.RUnlock()
	adopted := false
	if c.Layout == "history" && !c.adopted {
		canonical, err := filepath.EvalSymlinks(path)
		if err != nil {
			return c, err
		}
		latest, generations, err := storage.adopt(ctx, canonical, path, udid, c.storeID, c.count)
		if err != nil {
			return c, err
		}
		adopted = true
		if latest.Generation.Kind != "encrypted" {
			password = ""
		}
		if err = app.generationRegistry().adopt(udid, generations, latest.Generation.ID, password); err != nil {
			return c, errors.Join(err, storage.unadopt(udid, c.storeID))
		}
		if cfg.LastBackup.IsZero() || cfg.LastBackup.Before(latest.CompletedAt) {
			cfg.LastBackup = latest.CompletedAt
		}
	}
	if err = app.configStore.Put(cfg); err != nil {
		if adopted {
			err = errors.Join(err, storage.unadopt(udid, c.storeID))
		}
		return c, err
	}
	app.mu.Lock()
	app.overlayBackupHoldUnsafe(&cfg)
	app.configs[udid] = &cfg
	if app.devices[udid] == nil {
		d := restoredOfflineDevice(cfg)
		d.Connection = "offline"
		d.applyNameFallback("")
		if d.DeviceType == "" {
			d.DeviceType = "iPhone"
		}
		app.devices[udid] = d
	}
	app.mu.Unlock()
	app.invalidateBackupIndexDevice(udid)
	if c.Layout == "history" {
		if _, err := storage.reconcileHistoryLatest(udid); err != nil {
			app.addWarnLog(udid, fmt.Sprintf("event=backup.import_reconcile_failed error=%v", err))
		}
	}
	app.addInfoLog(udid, fmt.Sprintf("event=backup.imported layout=%s settings=%t points=%d", c.Layout, c.HasSettings, c.PointCount))
	c.Registered, c.Importable = true, false
	return c, nil
}

func (app *application) describeImport(w http.ResponseWriter, found []backupImportCandidate) {
	for i := range found {
		if found[i].Reason != "" {
			found[i].ReasonText = i18n.Text(w.Header().Get("Content-Language"), found[i].Reason, nil)
		}
	}
}

// POST /api/backup-import/inspect：只读地看一个文件夹里有哪些能导入的备份和设备设置。
func (app *application) handleBackupImportInspect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	path, _, _, ok := app.backupImportRequest(w, r, false)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), backupImportInspectTimeout)
	defer cancel()
	found, err := app.inspectImportFolder(ctx, path, true)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, apiMessage(w, importErrorCode(err), nil, true))
		return
	}
	if found == nil {
		found = []backupImportCandidate{}
	}
	app.describeImport(w, found)
	writeJSON(w, http.StatusOK, map[string]any{"path": path, "candidates": found})
}

// POST /api/backup-import/apply：把选中的备份文件夹登记为这台设备的保存位置，备份文件原地不动。
func (app *application) handleBackupImportApply(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	path, udid, password, ok := app.backupImportRequest(w, r, true)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), backupImportApplyTimeout)
	defer cancel()
	c, err := app.applyBackupImport(ctx, path, udid, password)
	if err != nil {
		if _, _, ok := historyAdmissionHTTPStatus(err); ok {
			writeHistoryAdmissionError(w, err, i18n.ImportFailed)
			return
		}
		code := importErrorCode(err)
		status := http.StatusConflict
		if code == i18n.ImportFailed {
			status = http.StatusInternalServerError
			app.addErrorLog(udid, fmt.Sprintf("event=backup.import_failed error=%v", err))
		}
		writeJSON(w, status, apiMessage(w, code, nil, true))
		return
	}
	payload := apiMessage(w, i18n.ImportDone, nil, false)
	payload["success"] = true
	payload["device"] = c
	writeJSON(w, http.StatusOK, payload)
	app.broadcastStatus()
}

func (app *application) backupImportRequest(w http.ResponseWriter, r *http.Request, apply bool) (string, string, string, bool) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return "", "", "", false
	}
	if !csrfOK(r) {
		writeError(w, http.StatusForbidden, i18n.CSRFRequired)
		return "", "", "", false
	}
	var request struct {
		Path     string `json:"path"`
		UDID     string `json:"udid"`
		Password string `json:"password"`
	}
	if err := decodeRequestJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
		return "", "", "", false
	}
	path := strings.TrimSpace(request.Path)
	if path == "" {
		writeError(w, http.StatusBadRequest, i18n.DirectoryRequired)
		return "", "", "", false
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		writeError(w, http.StatusBadRequest, i18n.BackupDirectoryNotAllowed)
		return "", "", "", false
	}
	if apply {
		if !udidPattern.MatchString(request.UDID) {
			writeError(w, http.StatusBadRequest, i18n.InvalidUDID)
			return "", "", "", false
		}
		// 没登记过的设备也能导入，所以这里只拦已移除和正在移除的。
		app.mu.RLock()
		blocked := app.deviceArchiveBlockedUnsafe(request.UDID)
		app.mu.RUnlock()
		if blocked != nil {
			writeOperationError(w, http.StatusConflict, blocked, i18n.ImportDeviceRemoved)
			return "", "", "", false
		}
	}
	return path, request.UDID, request.Password, true
}
