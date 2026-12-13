package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"iphonebackup/internal/backupstore"
)

func restoreSourceTestInfo(version string) string {
	return `<plist><dict><key>Device Name</key><string>Source phone</string><key>Product Version</key><string>` + version + `</string></dict></plist>`
}

func restoreSourceTestWrite(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func restoreSourceTestFixture(t *testing.T) (*application, string) {
	t.Helper()
	app, _, dir := checkFixture(t)
	restoreSourceTestWrite(t, dir, "Info.plist", restoreSourceTestInfo("18.2.1"))
	restoreSourceTestWrite(t, dir, "ab/object", "nested payload")
	return app, dir
}

// Capture all synthetic source bytes, including metadata, to prove resolution
// and repeated Release calls neither copy into nor mutate/delete the source.
func restoreSourceTestTree(t *testing.T, dir string) (map[string]string, int64) {
	t.Helper()
	files := map[string]string{}
	var size int64
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		files[rel] = string(data)
		size += int64(len(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files, size
}

func TestResolveRestoreSourceCurrent(t *testing.T) {
	for _, configured := range []bool{false, true} {
		for _, encrypted := range []bool{false, true} {
			name := "fallback"
			if configured {
				name = "configured"
			}
			if encrypted {
				name += "/encrypted"
			}
			t.Run(name, func(t *testing.T) {
				app, dir := restoreSourceTestFixture(t)
				if configured {
					app.configs["OFFLINE"].BackupDirectory = filepath.Dir(dir)
					app.paths.BackupsRoot = t.TempDir()
				}
				if encrypted {
					restoreSourceTestWrite(t, dir, "Manifest.plist", `<plist><dict><key>IsEncrypted</key><true/></dict></plist>`)
				}
				before, size := restoreSourceTestTree(t, dir)
				// The caller's reservation is already held; the helper must not
				// reject it, clear it, or acquire a separate backup reservation.
				app.backupInProgress["OFFLINE"] = true
				got, err := app.resolveRestoreSource(context.Background(), "OFFLINE", "latest:OFFLINE")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(got.Release)
				canonical, err := filepath.EvalSymlinks(dir)
				if err != nil {
					t.Fatal(err)
				}
				if got.Source.UDID != "OFFLINE" || got.Source.Directory != canonical || got.Version != "18.2.1" || got.Encrypted != encrypted || got.Bytes != size || got.DeviceName != "Source phone" {
					t.Fatalf("source=%+v size=%d", got, size)
				}
				if got.Source.Key == "" || got.Source.Identity == "" || got.Source.Fingerprint == "" {
					t.Fatalf("missing source identity: %+v", got.Source)
				}
				fingerprint, err := backupIndexSourceFingerprint(context.Background(), got.Source)
				if err != nil || fingerprint != got.Source.Fingerprint {
					t.Fatalf("fingerprint changed: %s %v", fingerprint, err)
				}
				got.Release()
				got.Release()
				after, _ := restoreSourceTestTree(t, dir)
				if !reflect.DeepEqual(before, after) || !app.backupInProgress["OFFLINE"] {
					t.Fatal("resolution or release changed the source/reservation")
				}
			})
		}
	}
}

func TestResolveRestoreSourceKnownDeviceWithoutConfig(t *testing.T) {
	app, _ := restoreSourceTestFixture(t)
	delete(app.configs, "OFFLINE")
	app.devices["OFFLINE"] = &device{UDID: "OFFLINE", Name: "Live name must not replace backup name"}
	source, err := app.resolveRestoreSource(context.Background(), "OFFLINE", "latest:OFFLINE")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Release()
	if source.DeviceName != "Source phone" || app.backupInProgress["OFFLINE"] {
		t.Fatalf("source=%+v busy=%v", source, app.backupInProgress)
	}
}

func TestResolveRestoreSourceRejectsIDsAndDevices(t *testing.T) {
	for _, id := range []string{"", "latest", "latest:OTHER", "latest:OFFLINE/../OTHER", "point:" + strings.Repeat("a", 32), strings.Repeat("a", 31), strings.Repeat("g", 32), "../OFFLINE", "D:/backups/OFFLINE"} {
		t.Run(id, func(t *testing.T) {
			app, _ := restoreSourceTestFixture(t)
			got, err := app.resolveRestoreSource(context.Background(), "OFFLINE", id)
			if got != nil || !errors.Is(err, errRestoreSourceInvalid) {
				t.Fatalf("accepted id %q: %+v %v", id, got, err)
			}
		})
	}
	app, _ := restoreSourceTestFixture(t)
	if got, err := app.resolveRestoreSource(context.Background(), "OFFLINE", strings.Repeat("a", 32)); got != nil || !errors.Is(err, errBackupIndexMissing) {
		t.Fatalf("nil storage: %+v %v", got, err)
	}
	for _, tc := range []struct {
		udid string
		want error
	}{{"UNKNOWN", errDeviceNotFound}, {"../OFFLINE", errBackupIndexUnsafeSource}} {
		if got, err := app.resolveRestoreSource(context.Background(), tc.udid, "latest:"+tc.udid); got != nil || !errors.Is(err, tc.want) {
			t.Fatalf("device %q: %+v %v", tc.udid, got, err)
		}
	}
	now := time.Now()
	app.configs["OFFLINE"].RemovedAt = &now
	if _, err := app.resolveRestoreSource(context.Background(), "OFFLINE", "latest:OFFLINE"); !errors.Is(err, errDeviceRemoved) {
		t.Fatalf("removed: %v", err)
	}
	app.configs["OFFLINE"].RemovedAt = nil
	app.deviceRemovalPending["OFFLINE"] = true
	if _, err := app.resolveRestoreSource(context.Background(), "OFFLINE", "latest:OFFLINE"); !errors.Is(err, errDeviceRemovalPending) {
		t.Fatalf("removal pending: %v", err)
	}
	app.deviceRemovalPending["OFFLINE"] = false
	app.paths.BackupsRoot = ""
	if _, err := app.resolveRestoreSource(context.Background(), "OFFLINE", "latest:OFFLINE"); !errors.Is(err, errRestoreSourceInvalid) {
		t.Fatalf("empty root: %v", err)
	}
}

func TestResolveRestoreSourceRejectsMetadata(t *testing.T) {
	for _, tc := range []struct{ name, file, body string }{
		{"unfinished", "Status.plist", `<plist><dict><key>SnapshotState</key><string>in_progress</string></dict></plist>`},
		{"unknown encryption", "Manifest.plist", `<plist><dict/></plist>`},
		{"string encryption", "Manifest.plist", `<plist><dict><key>IsEncrypted</key><string>false</string></dict></plist>`},
		{"empty version", "Info.plist", restoreSourceTestInfo("")},
		{"invalid version", "Info.plist", restoreSourceTestInfo("18.2 beta")},
		{"leading version whitespace", "Info.plist", restoreSourceTestInfo(" 18.2")},
		{"trailing version whitespace", "Info.plist", restoreSourceTestInfo("18.2 ")},
		{"missing version", "Info.plist", `<plist><dict/></plist>`},
		{"numeric version", "Info.plist", `<plist><dict><key>Product Version</key><integer>18</integer></dict></plist>`},
		{"invalid plist", "Info.plist", "invalid"},
		{"empty database", "Manifest.db", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, dir := restoreSourceTestFixture(t)
			restoreSourceTestWrite(t, dir, tc.file, tc.body)
			got, err := app.resolveRestoreSource(context.Background(), "OFFLINE", "latest:OFFLINE")
			if got != nil || !errors.Is(err, errRestoreSourceInvalid) {
				t.Fatalf("source=%+v err=%v", got, err)
			}
		})
	}
	for _, name := range []string{"Info.plist", "Status.plist", "Manifest.plist", "Manifest.db"} {
		t.Run("missing "+name, func(t *testing.T) {
			app, dir := restoreSourceTestFixture(t)
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
			got, err := app.resolveRestoreSource(context.Background(), "OFFLINE", "latest:OFFLINE")
			if got != nil || !errors.Is(err, errRestoreSourceInvalid) {
				t.Fatalf("source=%+v err=%v", got, err)
			}
		})
	}
}

// The history fixture uses only local temporary files and store APIs. It does
// not run a backup command, contact a device, or load persistent configuration.
func restoreSourceTestHistory(t *testing.T, state, version string) (*application, *backupstore.Store, backupstore.Point, string) {
	t.Helper()
	app, _ := restoreSourceTestFixture(t)
	id, err := backupstore.NewID()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "store")
	store, err := backupstore.Create(path, "OFFLINE", id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	work, err := store.NewWork("restore-source-fixture")
	if err != nil {
		t.Fatal(err)
	}
	writeHistoryBackup(t, work.Directory, "finished", "historical payload")
	restoreSourceTestWrite(t, work.Directory, "Info.plist", restoreSourceTestInfo(version))
	restoreSourceTestWrite(t, work.Directory, "aa/object", "historical nested payload")
	now := time.Now().UTC()
	checkState := "passed"
	if state != "normal" {
		checkState = "issues"
	}
	point, err := store.Commit(context.Background(), work.ID, backupstore.Point{
		Generation: backupstore.Generation{ID: strings.Repeat("b", 32), Kind: "unencrypted", CreatedAt: now},
		EpochID:    strings.Repeat("c", 32), CompletedAt: now, Day: now.Format("2006-01-02"), Timezone: "UTC", State: state,
		Check: backupstore.Check{State: checkState, Scope: "quick", CheckedAt: now},
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := newBackupStorage(filepath.Join(t.TempDir(), "unused-registry.json"), testPlistLimit)
	manager.stores[id] = store
	manager.locations.Stores = []historyLocation{{ID: id, UDID: "OFFLINE", Path: path}}
	manager.locations.Devices = map[string]historyDeviceState{"OFFLINE": {
		Root: app.paths.BackupsRoot, Phase: "active", StoreID: id, LatestStore: id, LatestPoint: point.ID, EpochID: point.EpochID,
	}}
	app.backupStorage = manager
	return app, store, point, filepath.Join(path, "objects", point.ID, "OFFLINE")
}

func TestResolveRestoreSourceHistoryLease(t *testing.T) {
	for _, latest := range []bool{false, true} {
		name := "point"
		if latest {
			name = "latest"
		}
		t.Run(name, func(t *testing.T) {
			app, store, point, dir := restoreSourceTestHistory(t, "normal", "17.7.2")
			id := point.ID
			if latest {
				id = "latest:OFFLINE"
			} else {
				// Explicit points are independent of the current configured root.
				app.configs["OFFLINE"].BackupDirectory = t.TempDir()
			}
			before, size := restoreSourceTestTree(t, dir)
			catalog, err := store.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			got, err := app.resolveRestoreSource(context.Background(), "OFFLINE", id)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(got.Release)
			canonical, err := filepath.EvalSymlinks(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got.Source.Directory != canonical || got.Version != "17.7.2" || got.Bytes != size || got.Bytes != point.Bytes {
				t.Fatalf("wrong history source: %+v", got)
			}
			if busy, err := store.InUse(point.ID); err != nil || !busy {
				t.Fatalf("source not pinned: %v %v", busy, err)
			}
			got.Release()
			got.Release()
			if busy, err := store.InUse(point.ID); err != nil || busy {
				t.Fatalf("lease not released: %v %v", busy, err)
			}
			after, _ := restoreSourceTestTree(t, dir)
			afterCatalog, err := store.Snapshot()
			if err != nil || !reflect.DeepEqual(before, after) || !reflect.DeepEqual(catalog, afterCatalog) {
				t.Fatalf("read mutated history: %v", err)
			}
		})
	}
}

func TestResolveRestoreSourceHistoryFailureReleases(t *testing.T) {
	for _, tc := range []struct{ name, state, version string }{
		{"pending", "pending", "18.2"},
		{"bad version", "normal", "invalid"},
	} {
		for _, latest := range []bool{false, true} {
			name := tc.name + "/point"
			if latest {
				name = tc.name + "/latest"
			}
			t.Run(name, func(t *testing.T) {
				app, store, point, dir := restoreSourceTestHistory(t, tc.state, tc.version)
				before, _ := restoreSourceTestTree(t, dir)
				id := point.ID
				if latest {
					id = "latest:OFFLINE"
				}
				got, err := app.resolveRestoreSource(context.Background(), "OFFLINE", id)
				if got != nil || !errors.Is(err, errRestoreSourceInvalid) {
					t.Fatalf("source=%+v err=%v", got, err)
				}
				if busy, err := store.InUse(point.ID); err != nil || busy {
					t.Fatalf("failed resolution leaked lease: %v %v", busy, err)
				}
				after, _ := restoreSourceTestTree(t, dir)
				if !reflect.DeepEqual(before, after) {
					t.Fatal("failure deleted or modified source")
				}
			})
		}
	}
}

func TestResolveRestoreSourceHistoryCannotCrossDevices(t *testing.T) {
	app, store, point, _ := restoreSourceTestHistory(t, "normal", "18.2")
	app.configs["OTHER"] = &backupConfig{UDID: "OTHER"}
	if got, err := app.resolveRestoreSource(context.Background(), "OTHER", point.ID); got != nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cross-device point accepted: %+v %v", got, err)
	}
	if busy, err := store.InUse(point.ID); err != nil || busy {
		t.Fatalf("unexpected lease: %v %v", busy, err)
	}
}

func TestReadRestoreSourceDetectsChanges(t *testing.T) {
	for _, stage := range []string{"before quick", "during quick", "during overview", "during version"} {
		t.Run(stage, func(t *testing.T) {
			_, dir := restoreSourceTestFixture(t)
			restoreSourceTestWrite(t, dir, "Info.plist", "bplist00fixture")
			mutate := func() {
				path := filepath.Join(dir, "Status.plist")
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				// Equal-length mutation with the original mtime still has to
				// change the content fingerprint, not only stat information.
				restoreSourceTestWrite(t, dir, "Status.plist", `<plist><dict><key>SnapshotState</key><string>finished</string><key>x</key><string>b</string></dict></plist>`)
				if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
					t.Fatal(err)
				}
			}
			// Start with a matching-sized status before capturing the source.
			restoreSourceTestWrite(t, dir, "Status.plist", `<plist><dict><key>SnapshotState</key><string>finished</string><key>x</key><string>a</string></dict></plist>`)
			src, err := resolveBackupIndexSourceAt(context.Background(), "OFFLINE", filepath.Dir(dir))
			if err != nil {
				t.Fatal(err)
			}
			if stage == "before quick" {
				mutate()
			}
			calls := 0
			converter := func(context.Context, []byte) ([]byte, error) {
				calls++
				if stage == "during quick" && calls == 1 || stage == "during overview" && calls == 2 || stage == "during version" && calls == 3 {
					mutate()
				}
				return []byte(restoreSourceTestInfo("18.2")), nil
			}
			got, err := testPlistLimit.readRestoreSource(context.Background(), src, converter)
			if got != nil || !errors.Is(err, errRestoreSourceChanged) {
				t.Fatalf("change accepted: %+v %v (converter calls=%d)", got, err, calls)
			}
		})
	}
}

func TestReadRestoreSourceDetectsDirectoryReplacement(t *testing.T) {
	_, dir := restoreSourceTestFixture(t)
	src, err := resolveBackupIndexSourceAt(context.Background(), "OFFLINE", filepath.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	writeHistoryBackup(t, dir, "finished", "replacement")
	restoreSourceTestWrite(t, dir, "Info.plist", restoreSourceTestInfo("18.2.1"))
	if got, err := testPlistLimit.readRestoreSource(context.Background(), src, nil); got != nil || !errors.Is(err, errRestoreSourceChanged) {
		t.Fatalf("replacement accepted: %+v %v", got, err)
	}
}

func TestResolveRestoreSourceCancellation(t *testing.T) {
	app, store, point, _ := restoreSourceTestHistory(t, "normal", "18.2")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := app.resolveRestoreSource(ctx, "OFFLINE", point.ID); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %+v %v", got, err)
	}
	if busy, err := store.InUse(point.ID); err != nil || busy {
		t.Fatalf("cancelled source leased: %v %v", busy, err)
	}
}

func TestRestoreVersionCompatible(t *testing.T) {
	for _, tc := range []struct {
		source, target string
		want           bool
	}{
		{"18.2.1", "18.2.1", true}, {"18.2.1", "18.2.2", true},
		{"18.2.1", "18.2", false}, {"18.2", "18.2.0", true},
		{"18.2.0", "18.2", true}, {"18.10", "18.9", false},
		{"18.9", "18.10", true}, {"18.9.9", "19", true},
		{"19", "18.99.99", false}, {"018.002", "18.2", true},
		{"18", "18.0.0.1", true}, {"18.0.0.1", "18", false},
		{"0", "0.0", true},
		{"18.9999999999999999999999999999", "18.10000000000000000000000000000", true},
		{"18.10000000000000000000000000000", "18.9999999999999999999999999999", false},
	} {
		if got := restoreVersionCompatible(tc.source, tc.target); got != tc.want {
			t.Errorf("source=%q target=%q got=%v want=%v", tc.source, tc.target, got, tc.want)
		}
	}
	for _, invalid := range []string{"", " 18.2", "18.2 ", ".18", "18.", "18..2", "18.-2", "+18", "v18.2", "18.2beta", "18.2 (22C)", "18.2\n", "１８.２", "18/2", "1e2", "18.2+build"} {
		if restoreVersionCompatible(invalid, "99") || restoreVersionCompatible("0", invalid) || restoreVersionCompatible(invalid, invalid) {
			t.Errorf("accepted invalid version %q", invalid)
		}
	}
}
