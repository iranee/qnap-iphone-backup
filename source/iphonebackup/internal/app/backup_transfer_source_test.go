package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"syscall"
	"testing"
	"time"

	"iphonebackup/internal/backupstore"
)

func transferSourceFixture(t *testing.T) (*application, backupstore.Point) {
	t.Helper()
	app := historyTestApp(t)
	historyCommand(t, app, "finished", "transfer source", 0, nil)
	if err := app.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	for _, point := range historyPoints(t, app) {
		return app, point
	}
	t.Fatal("missing saved point")
	return nil, backupstore.Point{}
}

func assertTransferSourceIdle(t *testing.T, app *application) {
	t.Helper()
	app.mu.RLock()
	busy := app.backupInProgress["CONTROL"]
	app.mu.RUnlock()
	if busy {
		t.Fatal("device reservation leaked")
	}
	app.configStore.mu.Lock()
	_, deferred := app.configStore.portableDeferred["CONTROL"]
	app.configStore.mu.Unlock()
	if deferred {
		t.Fatal("portable synchronization reservation leaked")
	}
	if app.backupStorage != nil {
		for _, store := range app.backupStorage.stores {
			if _, err := store.ReadSnapshot(); err != nil {
				t.Fatalf("store reservation leaked: %v", err)
			}
		}
	}
}

func TestBackupTransferSourceIncludesEveryStoreAndLegacyLocation(t *testing.T) {
	app, point := transferSourceFixture(t)
	firstRoot := app.configs["CONTROL"].BackupDirectory
	secondRoot, currentRoot := t.TempDir(), t.TempDir()
	secondID, err := app.backupStorage.create(context.Background(), secondRoot, "CONTROL")
	if err != nil {
		t.Fatal(err)
	}
	work, err := app.backupStorage.stores[secondID].NewWork("unfinished-transfer")
	if err != nil {
		t.Fatal(err)
	}
	writeHistoryBackup(t, work.Directory, "in_progress", "partial data")
	for _, root := range []string{firstRoot, secondRoot, currentRoot} {
		writeHistoryBackup(t, filepath.Join(root, "CONTROL"), "finished", root)
	}
	app.configs["CONTROL"].BackupDirectory = currentRoot
	beforeConfig := *app.configs["CONTROL"]
	beforeHistory, err := app.backupStorage.deviceState("CONTROL")
	if err != nil {
		t.Fatal(err)
	}
	source, err := app.holdBackupTransferSource(context.Background(), "CONTROL")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if len(source.Stores) != 2 || len(source.Legacy) != 3 || source.History != beforeHistory || source.Config != beforeConfig {
		t.Fatalf("incomplete inventory: stores=%d legacy=%d", len(source.Stores), len(source.Legacy))
	}
	if source.Generations.UDID != "CONTROL" || source.Generations.Generations[point.Generation.ID].ID == "" {
		t.Fatal("generation metadata omitted")
	}
	roots := make(map[string]bool)
	for _, legacy := range source.Legacy {
		roots[legacy.Root] = true
		if data, err := os.ReadFile(filepath.Join(legacy.Directory, "payload")); err != nil || string(data) != legacy.Root {
			t.Fatal("legacy contents not preserved", err)
		}
	}
	for _, root := range []string{firstRoot, secondRoot, currentRoot} {
		if !roots[root] {
			t.Fatal("old location omitted")
		}
	}
	if _, err := app.backupStorage.stores[point.StoreID].Acquire(point.ID); !errors.Is(err, backupstore.ErrBusy) {
		t.Fatal("history reader admitted during transfer", err)
	}
	probe, err := os.Open(work.Parent)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	if err := syscall.Flock(int(probe.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatal("work writer admitted during transfer", err)
	}
	if _, err := app.acquireCurrentBackupRead("CONTROL", func() {}); !errors.Is(err, backupstore.ErrBusy) {
		t.Fatal("current reader admitted during transfer", err)
	}
	if _, err := app.beginBackupJob("CONTROL", "", "", false); err == nil {
		t.Fatal("backup admitted during transfer")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := source.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	assertTransferSourceIdle(t, app)
	if *app.configs["CONTROL"] != beforeConfig {
		t.Fatal("source acquisition changed configuration")
	}
	state, _ := app.backupStorage.deviceState("CONTROL")
	if state != beforeHistory {
		t.Fatal("source acquisition changed history registration")
	}
}

func TestBackupTransferSourceRejectsLeasedAndUnavailableStores(t *testing.T) {
	for _, mode := range []string{"leased", "unavailable", "missing-store", "switching", "deleting", "missing-reference"} {
		t.Run(mode, func(t *testing.T) {
			app, point := transferSourceFixture(t)
			storage := app.backupStorage
			state := storage.locations.Devices["CONTROL"]
			originalStore := storage.stores[point.StoreID]
			var lease *backupstore.Lease
			switch mode {
			case "leased":
				var err error
				lease, err = originalStore.Acquire(point.ID)
				if err != nil {
					t.Fatal(err)
				}
				defer lease.Close()
			case "unavailable":
				storage.unavailable[point.StoreID] = os.ErrNotExist
			case "missing-store":
				delete(storage.stores, point.StoreID)
			case "switching":
				state.Phase = "disabling"
			case "deleting":
				state.PointDeletion = &historyPointDeletion{}
			case "missing-reference":
				state.LatestStore = "00000000000000000000000000000000"
			}
			storage.locations.Devices["CONTROL"] = state
			if source, err := app.holdBackupTransferSource(context.Background(), "CONTROL"); err == nil || source != nil {
				if source != nil {
					source.Close()
				}
				t.Fatal("unsafe transfer admitted", err)
			}
			if lease != nil {
				lease.Close()
			}
			storage.stores[point.StoreID] = originalStore
			assertTransferSourceIdle(t, app)
		})
	}
}

func TestBackupTransferSourceClosesEarlierHoldsOnLaterFailure(t *testing.T) {
	app, point := transferSourceFixture(t)
	secondID, err := app.backupStorage.create(context.Background(), t.TempDir(), "CONTROL")
	if err != nil {
		t.Fatal(err)
	}
	lastID := secondID
	if point.StoreID > lastID {
		lastID = point.StoreID
	}
	work, err := app.backupStorage.stores[lastID].NewWork("blocked-work")
	if err != nil {
		t.Fatal(err)
	}
	writer, err := app.backupStorage.stores[lastID].HoldWorkWriter(work.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if source, err := app.holdBackupTransferSource(context.Background(), "CONTROL"); source != nil || !errors.Is(err, backupstore.ErrBusy) {
		if source != nil {
			source.Close()
		}
		t.Fatal("active work writer accepted", err)
	}
	assertTransferSourceIdle(t, app)
}

func TestBackupTransferSourceWaitsForCurrentReaders(t *testing.T) {
	app := newBackupControlTestApp(t)
	cancelled := make(chan struct{})
	release, err := app.acquireCurrentBackupRead("CONTROL", func() { close(cancelled) })
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	defer once.Do(release)
	type result struct {
		source *backupTransferSource
		err    error
	}
	done := make(chan result, 1)
	go func() {
		source, err := app.holdBackupTransferSource(context.Background(), "CONTROL")
		done <- result{source, err}
	}()
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("current reader was not cancelled")
	}
	select {
	case got := <-done:
		if got.source != nil {
			got.source.Close()
		}
		t.Fatal("source exposed before reader completed", got.err)
	default:
	}
	once.Do(release)
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal(got.err)
		}
		got.source.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("source acquisition did not resume")
	}
	assertTransferSourceIdle(t, app)
}

func TestBackupTransferSourceCancellationAndAdmission(t *testing.T) {
	for _, mode := range []string{"cancelled", "unknown", "invalid", "busy", "removed", "removing", "command", "closed", "root_cancelled", "recovering", "waiting"} {
		t.Run(mode, func(t *testing.T) {
			app := newBackupControlTestApp(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			udid := "CONTROL"
			switch mode {
			case "cancelled":
				cancel()
			case "unknown":
				udid = "UNKNOWN"
			case "invalid":
				udid = "../CONTROL"
			case "busy":
				app.backupInProgress[udid] = true
			case "removed":
				now := time.Now()
				app.configs[udid].RemovedAt = &now
			case "removing":
				app.deviceRemovalPending[udid] = true
			case "command":
				app.pairingInProgress = map[string]bool{udid: true}
			case "closed":
				app.connectionClosed = true
			case "root_cancelled":
				root, stop := context.WithCancel(app.rootCtx)
				stop()
				app.rootCtx = root
			case "recovering":
				app.connectionRecoveryActive = true
			case "waiting":
				app.connectionServices[0].phase = "waiting_busy"
			}
			if source, err := app.holdBackupTransferSource(ctx, udid); err == nil || source != nil {
				if source != nil {
					source.Close()
				}
				t.Fatal("blocked transfer admitted", err)
			}
			if app.backupInProgress["CONTROL"] != (mode == "busy") {
				t.Fatal("failed admission changed existing reservation")
			}
		})
	}
}

func TestBackupTransferSourceDefersPortableWithoutLosingSettings(t *testing.T) {
	app := newBackupControlTestApp(t)
	if err := app.configStore.Put(*app.configs["CONTROL"]); err != nil {
		t.Fatal(err)
	}
	assertUnchanged := currentMediaUnchanged(t, app.paths.BackupsRoot)
	source, err := app.holdBackupTransferSource(context.Background(), "CONTROL")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	response := historyRequest(t, app, app.setupRoutes(), "POST", "/api/save-config/CONTROL", map[string]any{"min_battery_level": 37})
	if response.Code != 200 {
		t.Fatal("ordinary settings blocked during transfer", response.Code, response.Body)
	}
	app.mu.RLock()
	updated := *app.configs["CONTROL"]
	app.mu.RUnlock()
	if updated.MinBatteryLevel != 37 || source.Config.MinBatteryLevel == 37 {
		t.Fatal("source snapshot or latest settings changed incorrectly")
	}
	if err := app.configStore.Replace(map[string]backupConfig{"CONTROL": updated}); err != nil {
		t.Fatal(err)
	}
	assertUnchanged()
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	assertTransferSourceIdle(t, app)
	data, err := os.ReadFile(filepath.Join(app.paths.BackupsRoot, portableConfigName("CONTROL")))
	var portable portableDeviceConfig
	if err != nil || decodeStrictJSON(data, &portable) != nil || portable.MinBatteryLevel != 37 {
		t.Fatal("latest deferred settings not synchronized", err)
	}
}

func TestBackupTransferSourceWaitsForConfigPublication(t *testing.T) {
	app := newBackupControlTestApp(t)
	app.configPersistMu.Lock()
	type result struct {
		source *backupTransferSource
		err    error
	}
	started, done := make(chan struct{}), make(chan result, 1)
	go func() {
		close(started)
		source, err := app.holdBackupTransferSource(context.Background(), "CONTROL")
		done <- result{source, err}
	}()
	<-started
	select {
	case got := <-done:
		app.configPersistMu.Unlock()
		if got.source != nil {
			got.source.Close()
		}
		t.Fatal("source bypassed configuration publication", got.err)
	case <-time.After(20 * time.Millisecond):
	}
	app.mu.Lock()
	app.configs["CONTROL"].MinBatteryLevel = 41
	app.mu.Unlock()
	app.configPersistMu.Unlock()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal(got.err)
		}
		defer got.source.Close()
		if got.source.Config.MinBatteryLevel != 41 {
			t.Fatal("source captured unpublished settings")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("source did not resume after configuration publication")
	}
}

func TestBackupTransferLegacyPathsDoNotFollowDeviceLinks(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "CONTROL"), 0755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(other, "share")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	paths, err := backupTransferLegacyDirectories(context.Background(), "CONTROL", []string{root, root, alias, filepath.Join(other, "new-device")})
	want := []backupTransferDirectory{{Root: root, Directory: filepath.Join(root, "CONTROL")}}
	if err != nil || !reflect.DeepEqual(paths, want) {
		t.Fatal("shared root alias did not deduplicate", err)
	}
	if err := os.Symlink(filepath.Join(root, "CONTROL"), filepath.Join(other, "CONTROL")); err != nil {
		t.Fatal(err)
	}
	if _, err := backupTransferLegacyDirectories(context.Background(), "CONTROL", []string{other}); !errors.Is(err, backupstore.ErrUnsafe) {
		t.Fatal("device directory link accepted", err)
	}
}
