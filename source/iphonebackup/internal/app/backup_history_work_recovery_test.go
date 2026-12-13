package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/persistence"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestHistoryRecoveryPreservesUnreferencedOwnedWork(t *testing.T) {
	for _, status := range []string{"finished", "unfinished"} {
		t.Run(status, func(t *testing.T) {
			a := historyTestApp(t)
			historyCommand(t, a, "finished", "base", 0, nil)
			if err := a.PerformBackup("CONTROL"); err != nil {
				t.Fatal(err)
			}
			if err := a.applyHistoryPolicy(context.Background(), "CONTROL", backupstore.Policy{Count: 3}, nil); err != nil {
				t.Fatal(err)
			}
			st, err := a.backupStorage.deviceState("CONTROL")
			if err != nil {
				t.Fatal(err)
			}
			s, err := a.backupStorage.store(st.WritableStore)
			if err != nil {
				t.Fatal(err)
			}
			current, err := s.WorkLocation(st.WritableID)
			if err != nil {
				t.Fatal(err)
			}
			orphan, err := s.NewWork("interrupted-backup")
			if err != nil {
				t.Fatal(err)
			}
			payload := "unreferenced-" + status
			writeHistoryBackup(t, orphan.Directory, status, payload)
			a.closeBackupIndex()
			if err = a.backupStorage.close(); err != nil {
				t.Fatal(err)
			}
			storePath := filepath.Dir(filepath.Dir(current.Parent))
			before, _ := restoreSourceTestTree(t, storePath)
			if err = a.recoverBackupStorage(context.Background()); !errors.Is(err, backupstore.ErrUncertain) {
				t.Errorf("unreferenced %s work must block writes: %v", status, err)
			}
			for directory, want := range map[string]string{current.Directory: "base", orphan.Directory: payload} {
				if info, err := os.Stat(directory); err != nil || !info.IsDir() {
					t.Errorf("backup work lost: %s: %v", directory, err)
					continue
				}
				data, err := os.ReadFile(filepath.Join(directory, "payload"))
				if err != nil || string(data) != want {
					t.Errorf("work payload changed: %s: got %q, want %q: %v", directory, data, want, err)
				}
			}
			after, _ := restoreSourceTestTree(t, storePath)
			if !reflect.DeepEqual(before, after) {
				t.Error("rejected recovery changed store files, work metadata or payloads")
			}
		})
	}
}

// storage.load checks Err immediately before opening each registered store.
// Record that boundary without cancelling recovery or hiding its side effects.
type historyRecoveryStorageProbeContext struct {
	context.Context
	storeChecks int
}

func (c *historyRecoveryStorageProbeContext) Err() error {
	c.storeChecks++
	return c.Context.Err()
}

func TestHistoryRecoveryRejectsInvalidGenerationBeforeOpeningStore(t *testing.T) {
	a := historyTestApp(t)
	historyCommand(t, a, "finished", "base", 0, nil)
	if err := a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	if err := a.applyHistoryPolicy(context.Background(), "CONTROL", backupstore.Policy{Count: 3}, nil); err != nil {
		t.Fatal(err)
	}
	st, err := a.backupStorage.deviceState("CONTROL")
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.backupStorage.store(st.WritableStore)
	if err != nil {
		t.Fatal(err)
	}
	current, err := s.WorkLocation(st.WritableID)
	if err != nil {
		t.Fatal(err)
	}
	orphan, err := s.NewWork("unpublished-success")
	if err != nil {
		t.Fatal(err)
	}
	writeHistoryBackup(t, orphan.Directory, "finished", "successful-transfer")
	catalog, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	previous, ok := catalog.Points[st.LatestPoint]
	if !ok {
		t.Fatal("fixture has no committed history point")
	}
	next := previous
	next.Pinned = !previous.Pinned
	storePath := filepath.Dir(filepath.Dir(current.Parent))
	transactionPath := filepath.Join(storePath, "transactions", previous.ID+".json")
	// Unlike a work-only transaction, this valid intent would change the
	// descriptor/catalog and disappear if store recovery ran too early.
	transaction, err := json.Marshal(map[string]any{
		"schema": 1, "id": previous.ID, "store_id": catalog.StoreID,
		"job_id": previous.JobID, "phase": "metadata", "revision": catalog.Revision,
		"previous": previous, "point": next,
	})
	if err != nil {
		t.Fatal(err)
	}
	generations := a.generationRegistry()
	state, err := generations.load("CONTROL")
	if err != nil {
		t.Fatal(err)
	}
	generation := state.Generations[state.Current]
	if generation.Kind != "unencrypted" || generation.Validate() != nil {
		t.Fatal("fixture needs a valid unencrypted generation")
	}
	generation.KeybagDigest = strings.Repeat("ab", 32)
	state.Generations[generation.ID] = generation
	if !errors.Is(validateBackupGenerations(state, "CONTROL"), backupstore.ErrInvalid) {
		t.Fatal("unencrypted generation with a 64-hex keybag digest was accepted")
	}
	invalidGeneration, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	generationPath := filepath.Join(generations.root, "CONTROL.json")
	storage := a.backupStorage
	a.closeBackupIndex()
	if err = storage.close(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(transactionPath, transaction, 0600); err != nil {
		t.Fatal(err)
	}
	// Bypass generationStore.save only to reproduce the invalid persisted record.
	if err = os.WriteFile(generationPath, invalidGeneration, 0600); err != nil {
		t.Fatal(err)
	}
	a.backupGenerations = nil // Simulate restart without cached verification.
	before, _ := restoreSourceTestTree(t, storePath)
	storeUnchanged := currentMediaUnchanged(t, storePath)
	registryBefore := map[string][]byte{}
	for _, path := range []string{storage.registry, generationPath} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		registryBefore[path] = data
	}
	probe := &historyRecoveryStorageProbeContext{Context: context.Background()}
	err = a.recoverBackupStorage(probe)
	if !errors.Is(err, backupstore.ErrInvalid) || !strings.HasPrefix(err.Error(), "load backup generations: ") {
		t.Errorf("invalid generation must be rejected before store recovery: %v", err)
	}
	if probe.storeChecks != 0 {
		t.Errorf("reached store open/recovery before rejecting generation: %d context checks", probe.storeChecks)
	}
	if a.backupStorage != storage {
		t.Error("failed generation recovery installed a new storage manager")
	}
	if a.generationRegistry().verified["CONTROL"] {
		t.Error("invalid generation was marked recovered")
	}
	after, _ := restoreSourceTestTree(t, storePath)
	if !reflect.DeepEqual(before, after) {
		t.Error("invalid generation recovery changed work, transactions, descriptors or catalog bytes")
	}
	storeUnchanged()
	for path, want := range registryBefore {
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("invalid generation recovery changed registry bytes: %s: %v", path, err)
		}
	}

	// Positive control, after the no-mutation assertions: explicitly bypass the
	// generation gate to prove the store is openable and the intent is replayable.
	control := newBackupStorage(storage.registry, a.plistLimit())
	t.Cleanup(func() {
		if err := control.close(); err != nil {
			t.Error(err)
		}
	})
	controlProbe := &historyRecoveryStorageProbeContext{Context: context.Background()}
	if err = control.load(controlProbe); err != nil {
		t.Fatal(err)
	}
	if controlProbe.storeChecks == 0 {
		t.Fatal("positive control did not reach the store-open boundary")
	}
	recovered := control.recovery[catalog.StoreID].Recovered
	if len(recovered) != 1 || recovered[0] != previous.ID {
		t.Fatalf("fixture intent was not recovered: %+v (unavailable: %v)", recovered, control.unavailable[catalog.StoreID])
	}
	reopened, err := control.store(catalog.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := reopened.ReadSnapshot()
	if err != nil || replayed.Revision != catalog.Revision+1 || replayed.Points[previous.ID] != next {
		t.Fatal("positive control did not publish the metadata change", err)
	}
	if _, err = os.Stat(transactionPath); !os.IsNotExist(err) {
		t.Fatal("positive control did not consume the transaction", err)
	}
}

func TestHistoryReenableCommitsWritableInPlace(t *testing.T) {
	a := historyTestApp(t)
	historyCommand(t, a, "finished", "base", 0, nil)
	if err := a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := a.applyHistoryPolicy(ctx, "CONTROL", backupstore.Policy{Count: 3}, nil); err != nil {
		t.Fatal(err)
	}
	retired := false
	a.backupStorage.write = func(path string, data []byte, mode os.FileMode) error {
		var loc historyLocations
		if err := json.Unmarshal(data, &loc); err != nil {
			return err
		}
		retired = retired || loc.Devices["CONTROL"].RetiredWork != ""
		return persistence.WriteFileAtomic(path, data, mode)
	}
	if err := a.applyHistoryPolicy(ctx, "CONTROL", backupstore.Policy{Enabled: true, Count: 3}, nil); err != nil {
		t.Fatal(err)
	}
	a.backupStorage.write = nil
	if retired {
		t.Fatal("re-enable copied the current backup and retired the original")
	}
	if len(historyPoints(t, a)) != 2 {
		t.Fatal("frozen point lost or current backup not committed")
	}
}

func TestHistoryReenableReleasesSupersededWritable(t *testing.T) {
	a := historyTestApp(t)
	historyCommand(t, a, "finished", "base", 0, nil)
	if err := a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := a.applyHistoryPolicy(ctx, "CONTROL", backupstore.Policy{Count: 3}, nil); err != nil {
		t.Fatal(err)
	}
	st, _ := a.backupStorage.deviceState("CONTROL")
	s, _ := a.backupStorage.store(st.WritableStore)
	old, err := s.WorkLocation(st.WritableID)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.applyHistoryPolicy(ctx, "CONTROL", backupstore.Policy{Enabled: true, Count: 3}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(old.Parent); !os.IsNotExist(err) {
		t.Fatal("superseded writable retained", err)
	}
	st, _ = a.backupStorage.deviceState("CONTROL")
	if st.WritableID != "" || st.WritableStore != "" {
		t.Fatal("stale writable reference retained")
	}
	if err = a.applyHistoryPolicy(ctx, "CONTROL", backupstore.Policy{Count: 3}, nil); err != nil {
		t.Fatal(err)
	}
	st, _ = a.backupStorage.deviceState("CONTROL")
	s, _ = a.backupStorage.store(st.WritableStore)
	if _, err = s.WorkLocation(st.WritableID); err != nil {
		t.Fatal("new writable missing", err)
	}
}
