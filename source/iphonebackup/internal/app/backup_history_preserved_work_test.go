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
	"testing"
)

// Use the existing synthetic backup pipeline, not a hand-built catalog or a
// relaxed device state. All stores, registries and payloads live in t.TempDir.
func preservedWorkTestApp(t *testing.T) (*application, historyDeviceState, *backupstore.Store) {
	t.Helper()
	a := historyTestApp(t)
	historyCommand(t, a, "finished", "committed baseline", 0, nil)
	if err := a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	st, err := a.backupStorage.deviceState("CONTROL")
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.backupStorage.store(st.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := s.ReadSnapshot()
	if err != nil || st.Phase != "active" || !st.MigrationDone || len(catalog.Points) != 1 || catalog.Points[st.LatestPoint].State != "normal" {
		t.Fatalf("invalid baseline fixture: %+v, %+v, %v", st, catalog, err)
	}
	return a, st, s
}

func preservedWorkTestID(t *testing.T) string {
	t.Helper()
	id, err := backupstore.NewID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func preservedWorkTestNew(t *testing.T, s *backupstore.Store, shape string) backupstore.Work {
	t.Helper()
	work, err := s.NewWork("preserved-" + shape)
	if err != nil {
		t.Fatal(err)
	}
	switch shape {
	case "empty": // Valid owned transaction before the device directory exists.
	case "empty-directory":
		if err = os.Mkdir(work.Directory, 0700); err != nil {
			t.Fatal(err)
		}
	case "partial":
		if err = os.Mkdir(work.Directory, 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(work.Directory, "Manifest.db"), []byte("SQLite format 3\x00partial"), 0600); err != nil {
			t.Fatal(err)
		}
	case "orphan":
		writeHistoryBackup(t, work.Directory, "finished", "unreferenced successful transfer")
	default:
		t.Fatalf("unsupported work fixture: %s", shape)
	}
	return work
}

func preservedWorkTestSave(t *testing.T, m *backupStorage, refs []historyWorkReference) {
	t.Helper()
	m.mu.Lock()
	m.locations.PreservedWork = append([]historyWorkReference(nil), refs...)
	err := m.save()
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
}

func preservedWorkTestRegistry(t *testing.T, m *backupStorage) historyLocations {
	t.Helper()
	data, err := os.ReadFile(m.registry)
	if err != nil {
		t.Fatal(err)
	}
	var loc historyLocations
	if err = decodeStrictJSON(data, &loc); err != nil {
		t.Fatal(err)
	}
	return loc
}

func preservedWorkTestRestart(t *testing.T, a *application) {
	t.Helper()
	a.closeBackupIndex()
	if err := a.backupStorage.close(); err != nil {
		t.Fatal(err)
	}
	if err := a.recoverBackupStorage(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryPreservedWorkRegistryValidationAndReload(t *testing.T) {
	for _, name := range []string{"omitted", "valid", "stale", "same-work-other-store", "duplicate", "empty-store", "empty-work", "invalid-store", "invalid-work", "unknown-store", "unknown-field"} {
		t.Run(name, func(t *testing.T) {
			a, st, s := preservedWorkTestApp(t)
			m := a.backupStorage
			work := preservedWorkTestNew(t, s, "empty")
			ref := historyWorkReference{StoreID: st.StoreID, WorkID: work.ID}
			refs := []historyWorkReference{ref}
			invalid := false
			switch name {
			case "omitted":
				refs = nil
			case "stale":
				refs[0].WorkID = preservedWorkTestID(t)
			case "same-work-other-store":
				other, err := m.create(context.Background(), t.TempDir(), "CONTROL")
				if err != nil {
					t.Fatal(err)
				}
				refs = append(refs, historyWorkReference{StoreID: other, WorkID: work.ID})
			case "duplicate":
				refs, invalid = append(refs, ref), true
			case "empty-store":
				refs[0].StoreID, invalid = "", true
			case "empty-work":
				refs[0].WorkID, invalid = "", true
			case "invalid-store":
				refs[0].StoreID, invalid = "../store", true
			case "invalid-work":
				refs[0].WorkID, invalid = "../work", true
			case "unknown-store":
				refs[0].StoreID, invalid = preservedWorkTestID(t), true
			}
			preservedWorkTestSave(t, m, refs)
			data, err := os.ReadFile(m.registry)
			if err != nil {
				t.Fatal(err)
			}
			var encoded map[string]json.RawMessage
			if err = json.Unmarshal(data, &encoded); err != nil {
				t.Fatal(err)
			}
			if name == "omitted" {
				if _, ok := encoded["preserved_work"]; ok {
					t.Fatal("empty preservation list was not omitted")
				}
			} else {
				var items []map[string]json.RawMessage
				if err = json.Unmarshal(encoded["preserved_work"], &items); err != nil || len(items) != len(refs) {
					t.Fatal("preserved_work must be a registry-level array", err)
				}
				for _, item := range items {
					if len(item) != 2 || item["store_id"] == nil || item["work_id"] == nil {
						t.Fatalf("reference fields changed: %s", encoded["preserved_work"])
					}
				}
				if name == "unknown-field" {
					items[0]["unexpected"] = json.RawMessage(`true`)
					encoded["preserved_work"], err = json.Marshal(items)
					if err != nil {
						t.Fatal(err)
					}
					data, err = json.Marshal(encoded)
					if err != nil {
						t.Fatal(err)
					}
					if err = os.WriteFile(m.registry, data, 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			a.closeBackupIndex()
			if err = m.close(); err != nil {
				t.Fatal(err)
			}
			unchanged := currentMediaUnchanged(t, filepath.Dir(filepath.Dir(work.Parent)))
			loaded := newBackupStorage(m.registry, testPlistLimit)
			t.Cleanup(func() { _ = loaded.close() })
			err = loaded.load(context.Background())
			if invalid || name == "unknown-field" {
				if err == nil || invalid && !errors.Is(err, backupstore.ErrInvalid) {
					t.Fatalf("invalid preservation reference accepted/misclassified: %v", err)
				}
				if len(loaded.stores) != 0 || len(loaded.recovery) != 0 || len(loaded.locations.Stores) != 0 {
					t.Fatal("invalid registry reached store recovery or installed state")
				}
				unchanged()
				return
			}
			if err != nil || !reflect.DeepEqual(loaded.locations.PreservedWork, refs) || len(loaded.unavailable) != 0 {
				t.Fatalf("preservation list did not reload: %+v, %v", loaded.locations, err)
			}
			// Replacing the device value must not discard registry-level references.
			if err = loaded.saveDevice("CONTROL", st); err != nil {
				t.Fatal(err)
			}
			if got := preservedWorkTestRegistry(t, loaded).PreservedWork; !reflect.DeepEqual(got, refs) {
				t.Fatalf("device save lost preservation list: %+v", got)
			}
			unchanged()
		})
	}
}

func TestHistoryPreservedWorkSurvivesRepeatedRecovery(t *testing.T) {
	for _, shape := range []string{"empty", "empty-directory", "partial", "orphan"} {
		t.Run(shape, func(t *testing.T) {
			a, st, s := preservedWorkTestApp(t)
			work := preservedWorkTestNew(t, s, shape)
			refs := []historyWorkReference{{StoreID: st.StoreID, WorkID: work.ID}}
			preservedWorkTestSave(t, a.backupStorage, refs)
			before := historyPoints(t, a)
			unchanged := currentMediaUnchanged(t, filepath.Dir(filepath.Dir(work.Parent)))
			for round := 0; round < 2; round++ {
				preservedWorkTestRestart(t, a)
				got, err := a.backupStorage.deviceState("CONTROL")
				if err != nil || got != st || !reflect.DeepEqual(historyPoints(t, a), before) {
					t.Fatalf("round %d promoted work or changed state: %+v, %v", round, got, err)
				}
				report := a.backupStorage.recovery[st.StoreID]
				if !reflect.DeepEqual(report.Uncommitted, []string{work.ID}) || len(report.Recovered) != 0 || len(report.Unclaimed) != 0 {
					t.Fatalf("round %d did not retain the owned work: %+v", round, report)
				}
				if got := preservedWorkTestRegistry(t, a.backupStorage).PreservedWork; !reflect.DeepEqual(got, refs) {
					t.Fatalf("round %d lost preservation list: %+v", round, got)
				}
				unchanged()
			}
		})
	}
}

func TestHistoryPreservedWorkStillRejectsUndeclaredWork(t *testing.T) {
	for _, name := range []string{"no-list", "other-work", "other-store", "declared-and-undeclared"} {
		t.Run(name, func(t *testing.T) {
			a, st, s := preservedWorkTestApp(t)
			work := preservedWorkTestNew(t, s, "partial")
			var refs []historyWorkReference
			switch name {
			case "other-work":
				refs = []historyWorkReference{{StoreID: st.StoreID, WorkID: preservedWorkTestID(t)}}
			case "other-store":
				other, err := a.backupStorage.create(context.Background(), t.TempDir(), "CONTROL")
				if err != nil {
					t.Fatal(err)
				}
				refs = []historyWorkReference{{StoreID: other, WorkID: work.ID}}
			case "declared-and-undeclared":
				declared := preservedWorkTestNew(t, s, "empty")
				refs = []historyWorkReference{{StoreID: st.StoreID, WorkID: declared.ID}}
			}
			preservedWorkTestSave(t, a.backupStorage, refs)
			unchanged := currentMediaUnchanged(t, filepath.Dir(filepath.Dir(work.Parent)))
			a.closeBackupIndex()
			if err := a.backupStorage.close(); err != nil {
				t.Fatal(err)
			}
			if err := a.recoverBackupStorage(context.Background()); !errors.Is(err, backupstore.ErrUncertain) {
				t.Fatalf("undeclared work was not blocked: %v", err)
			}
			unchanged()
		})
	}
}

func preservedWorkTestRetirement(t *testing.T, a *application, st historyDeviceState, work backupstore.Work, phase string) historyDeviceState {
	t.Helper()
	if phase == "retired" {
		st.RetiredStore, st.RetiredWork = st.StoreID, work.ID
	} else {
		point := historyPoints(t, a)[st.LatestPoint]
		st.Phase, st.MigrationDone = phase, true
		st.WritableStore, st.WritableID = st.StoreID, work.ID
		st.WritableGeneration, st.WritableCompletedAt = point.Generation, point.CompletedAt
	}
	if err := a.backupStorage.saveDevice("CONTROL", st); err != nil {
		t.Fatal(err)
	}
	return st
}

func preservedWorkTestReleased(t *testing.T, a *application, refs []historyWorkReference) {
	t.Helper()
	st, err := a.backupStorage.deviceState("CONTROL")
	if err != nil || st.RetiredStore != "" || st.RetiredWork != "" || st.WritableStore != "" || st.WritableID != "" || st.WritableGeneration != (backupstore.Generation{}) || !st.WritableCompletedAt.IsZero() {
		t.Fatalf("lifecycle references were not released: %+v, %v", st, err)
	}
	persisted := preservedWorkTestRegistry(t, a.backupStorage)
	if persisted.Devices["CONTROL"] != st || !reflect.DeepEqual(persisted.PreservedWork, refs) {
		t.Fatalf("release/list was not persisted: %+v", persisted)
	}
}

func TestHistoryPreservedWorkRetirement(t *testing.T) {
	for _, phase := range []string{"retired", "active", "enabling"} {
		for _, preserve := range []bool{false, true} {
			name := phase + map[bool]string{false: "/existing-cleanup", true: "/preserve"}[preserve]
			t.Run(name, func(t *testing.T) {
				a, st, s := preservedWorkTestApp(t)
				work := preservedWorkTestNew(t, s, "orphan")
				var refs []historyWorkReference
				if preserve {
					refs = []historyWorkReference{{StoreID: st.StoreID, WorkID: work.ID}}
				}
				preservedWorkTestSave(t, a.backupStorage, refs)
				preservedWorkTestRetirement(t, a, st, work, phase)
				before := historyPoints(t, a)
				unchanged := currentMediaUnchanged(t, filepath.Dir(filepath.Dir(work.Parent)))
				for round := 0; round < 2; round++ {
					preservedWorkTestRestart(t, a)
					preservedWorkTestReleased(t, a, refs)
					if !reflect.DeepEqual(historyPoints(t, a), before) {
						t.Fatal("retirement changed committed points")
					}
					if preserve {
						unchanged()
					} else {
						for _, path := range []string{work.Parent, filepath.Join(filepath.Dir(filepath.Dir(work.Parent)), "transactions", work.ID+".json")} {
							if _, err := os.Stat(path); !os.IsNotExist(err) {
								t.Fatalf("undeclared retired work was not cleaned: %s: %v", path, err)
							}
						}
					}
				}
			})
		}
	}
}

func TestHistoryPreservedWorkSaveFailureRetainsContent(t *testing.T) {
	for _, phase := range []string{"retired", "active", "enabling"} {
		stages := []string{"release"}
		if phase != "retired" {
			stages = append([]string{"intent"}, stages...)
		}
		for _, stage := range stages {
			for _, afterWrite := range []bool{false, true} {
				name := phase + "/" + stage + map[bool]string{false: "/before-save", true: "/after-save"}[afterWrite]
				t.Run(name, func(t *testing.T) {
					a, st, s := preservedWorkTestApp(t)
					m := a.backupStorage
					work := preservedWorkTestNew(t, s, "partial")
					refs := []historyWorkReference{{StoreID: st.StoreID, WorkID: work.ID}}
					preservedWorkTestSave(t, m, refs)
					preservedWorkTestRetirement(t, a, st, work, phase)
					unchanged := currentMediaUnchanged(t, filepath.Dir(filepath.Dir(work.Parent)))
					before, err := os.ReadFile(m.registry)
					if err != nil {
						t.Fatal(err)
					}
					injected := false
					m.write = func(path string, data []byte, mode os.FileMode) error {
						var loc historyLocations
						if err := decodeStrictJSON(data, &loc); err != nil {
							return err
						}
						state := loc.Devices["CONTROL"]
						fail := stage == "intent" && state.RetiredWork != "" || stage == "release" && state.RetiredWork == ""
						if !fail || afterWrite {
							if err := persistence.WriteFileAtomic(path, data, mode); err != nil {
								return err
							}
						}
						if fail {
							injected = true
							return errors.New("injected preserved work registry failure")
						}
						return nil
					}
					if err = m.reclaimHistoryWork(context.Background(), "CONTROL"); !injected || !errors.Is(err, backupstore.ErrUncertain) {
						t.Fatalf("save failure did not fail closed: injected=%v, %v", injected, err)
					}
					if _, err = m.deviceState("CONTROL"); !errors.Is(err, backupstore.ErrUncertain) {
						t.Fatal("uncertain manager still exposes writable state", err)
					}
					if err = m.reclaimHistoryWork(context.Background(), "CONTROL"); !errors.Is(err, backupstore.ErrUncertain) {
						t.Fatal("uncertain manager admitted another reclaim", err)
					}
					persisted := preservedWorkTestRegistry(t, m)
					if !reflect.DeepEqual(persisted.PreservedWork, refs) {
						t.Fatal("save failure lost preservation list")
					}
					durable := persisted.Devices["CONTROL"]
					wantRetired := stage == "intent" && afterWrite || stage == "release" && !afterWrite
					if (durable.RetiredWork == work.ID && durable.RetiredStore == st.StoreID) != wantRetired {
						t.Fatalf("unexpected durable retirement boundary: %+v", durable)
					}
					if !afterWrite && (phase == "retired" || stage == "intent") {
						after, err := os.ReadFile(m.registry)
						if err != nil || !bytes.Equal(before, after) {
							t.Fatal("failed first save changed durable registry", err)
						}
					}
					unchanged()
					for round := 0; round < 2; round++ {
						preservedWorkTestRestart(t, a)
						preservedWorkTestReleased(t, a, refs)
						unchanged()
					}
				})
			}
		}
	}
}

func TestHistoryPreservedWorkAllowsConsumedPoint(t *testing.T) {
	a, st, s := preservedWorkTestApp(t)
	work := preservedWorkTestNew(t, s, "orphan")
	refs := []historyWorkReference{{StoreID: st.StoreID, WorkID: work.ID}}
	preservedWorkTestSave(t, a.backupStorage, refs)
	point := historyPoints(t, a)[st.LatestPoint]
	committed, err := s.Commit(context.Background(), work.ID, point)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(work.Parent); !os.IsNotExist(err) {
		t.Fatal("commit did not consume the work directory", err)
	}
	before := historyPoints(t, a)
	unchanged := currentMediaUnchanged(t, filepath.Dir(filepath.Dir(work.Parent)))
	for round := 0; round < 2; round++ {
		preservedWorkTestRestart(t, a)
		state, err := a.backupStorage.deviceState("CONTROL")
		if err != nil || state.LatestPoint != committed.ID || !reflect.DeepEqual(historyPoints(t, a), before) {
			t.Fatal("stale preservation list blocked/changed committed point", err)
		}
		if got := preservedWorkTestRegistry(t, a.backupStorage).PreservedWork; !reflect.DeepEqual(got, refs) {
			t.Fatal("recovery unexpectedly changed stale preservation list")
		}
		if report := a.backupStorage.recovery[st.StoreID]; len(report.Uncommitted) != 0 {
			t.Fatalf("consumed point still treated as work: %+v", report)
		}
		unchanged()
	}
}
