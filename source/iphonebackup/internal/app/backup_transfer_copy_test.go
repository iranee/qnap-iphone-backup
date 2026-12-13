//go:build linux

package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"iphonebackup/internal/backupstore"
)

func transferCopyTestID(t *testing.T) string {
	t.Helper()
	id, err := backupstore.NewID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func transferCopyTestWrite(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0755); err != nil {
		t.Fatal(err)
	}
}

func transferCopyTestManifest(t *testing.T, path string) []backupstore.ContentFile {
	t.Helper()
	files, err := backupstore.ContentManifest(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func transferCopyTestStore(t *testing.T, root, text string) (backupTransferStore, *backupstore.Store, backupstore.Point, []backupstore.Work) {
	t.Helper()
	path := filepath.Join(root, ".iosbackup-history", "v1", "PHONE")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	id := transferCopyTestID(t)
	s, err := backupstore.Create(path, "PHONE", id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	w, err := s.NewWork("committed")
	if err != nil {
		t.Fatal(err)
	}
	transferCopyTestWrite(t, filepath.Join(w.Directory, "payload"), text)
	transferCopyTestWrite(t, filepath.Join(w.Directory, "_unback_", "nested"), "nested data")
	now := time.Now().UTC()
	p, err := s.Commit(context.Background(), w.ID, backupstore.Point{
		Generation: backupstore.Generation{ID: transferCopyTestID(t), Kind: "encrypted", CreatedAt: now, KeybagDigest: strings.Repeat("ab", 32), CredentialRef: transferCopyTestID(t), CredentialVerified: true},
		EpochID:    transferCopyTestID(t), CompletedAt: now, Day: now.Format("2006-01-02"), Timezone: "UTC", State: "normal", Pinned: true, Manual: true,
		Check: backupstore.Check{State: "passed", Scope: "quick", CheckedAt: now},
	})
	if err != nil {
		t.Fatal(err)
	}
	var works []backupstore.Work
	for _, job := range []string{"empty", "partial", "orphan"} {
		work, err := s.NewWork(job)
		if err != nil {
			t.Fatal(err)
		}
		if job == "partial" {
			transferCopyTestWrite(t, filepath.Join(work.Directory, "payload"), "partial "+text)
		}
		if job == "orphan" {
			if err = os.Mkdir(work.Directory, 0755); err != nil {
				t.Fatal(err)
			}
		}
		works = append(works, work) // No app writable/preserved reference exists.
	}
	hold, err := s.HoldTransfer(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hold.Close() })
	return backupTransferStore{Location: historyLocation{ID: id, UDID: "PHONE", Path: path}, Hold: hold}, s, p, works
}

func transferCopyTestLegacy(t *testing.T, root, data string) backupTransferDirectory {
	t.Helper()
	path := filepath.Join(root, "PHONE")
	transferCopyTestWrite(t, filepath.Join(path, "payload"), data)
	if err := os.Mkdir(filepath.Join(path, "empty"), 0755); err != nil {
		t.Fatal(err)
	}
	return backupTransferDirectory{Root: root, Directory: path}
}

func TestBackupTransferCopyMultipleRoots(t *testing.T) {
	for _, clear := range []bool{false, true} {
		t.Run(fmt.Sprintf("clear=%v", clear), func(t *testing.T) {
			current, first, second := t.TempDir(), t.TempDir(), t.TempDir()
			a, originalA, pointA, workA := transferCopyTestStore(t, first, "first store")
			b, originalB, pointB, workB := transferCopyTestStore(t, second, "second store")
			alias := filepath.Join(t.TempDir(), "share-alias")
			if err := os.Symlink(first, alias); err != nil {
				t.Fatal(err)
			}
			legacyA, legacyB := transferCopyTestLegacy(t, first, "first legacy"), transferCopyTestLegacy(t, second, "second legacy")
			// Synthetic non-backup siblings must not be enumerated/copied.
			for _, name := range []string{"config.json", "pairing.plist", "ownership.key", "secrets"} {
				transferCopyTestWrite(t, filepath.Join(first, name), "synthetic sibling only")
			}
			source := &backupTransferSource{Config: backupConfig{UDID: "PHONE", BackupDirectory: current}, History: historyDeviceState{Root: alias}, Stores: []backupTransferStore{a, b}, Legacy: []backupTransferDirectory{legacyA, legacyB, {Root: alias, Directory: filepath.Join(alias, "PHONE")}}}
			before := map[string][]backupstore.ContentFile{}
			for _, root := range []string{current, first, second} {
				before[root] = transferCopyTestManifest(t, root)
			}
			got, err := copyBackupTransferSource(context.Background(), source, filepath.Join(t.TempDir(), "copy"), clear)
			if err != nil {
				t.Fatal(err)
			}
			defer got.Close()
			if got.Roots[current] != got.Root || got.Roots[first] != got.Roots[alias] || got.Roots[first] == got.Roots[second] || len(got.Roots) != 4 || len(got.Stores) != 2 || len(got.PreservedWork) != 6 {
				t.Fatalf("bad mapping: %+v", got)
			}
			if _, err = os.Lstat(filepath.Join(got.Root, "PHONE")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("current without legacy gained a legacy directory", err)
			}
			for _, test := range []struct{ root, data string }{{first, "first legacy"}, {second, "second legacy"}} {
				data, err := os.ReadFile(filepath.Join(got.Roots[test.root], "PHONE", "payload"))
				if err != nil || string(data) != test.data {
					t.Fatal("same relative paths were merged", string(data), err)
				}
			}
			for _, name := range []string{"config.json", "pairing.plist", "ownership.key", "secrets"} {
				if _, err = os.Lstat(filepath.Join(got.Roots[first], name)); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("copied external material", name, err)
				}
			}
			for i, old := range []backupTransferStore{a, b} {
				want := []backupstore.Point{pointA, pointB}[i]
				newID := got.StoreIDs[old.Location.ID]
				if newID == "" || newID == old.Location.ID {
					t.Fatal("store ID not replaced")
				}
				want.StoreID = newID
				if clear {
					want.Generation.CredentialRef, want.Generation.CredentialVerified = "", false
				}
				snapshot, err := got.Stores[newID].ReadSnapshot()
				if err != nil || snapshot.Points[want.ID] != want {
					t.Fatal("changed facts beyond ID/credential references", snapshot, want, err)
				}
				refs := map[string]bool{}
				for _, ref := range got.PreservedWork {
					if ref.StoreID == newID {
						refs[ref.WorkID] = true
					}
				}
				for _, work := range [][]backupstore.Work{workA, workB}[i] {
					if !refs[work.ID] {
						t.Fatal("lost empty/partial/orphan work", work.ID)
					}
					newPath := filepath.Join(got.Locations[i].Path, "work", work.ID)
					if err := backupstore.VerifyContentManifest(context.Background(), newPath, transferCopyTestManifest(t, work.Parent)); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, original := range []*backupstore.Store{originalA, originalB} {
				if _, err := original.ReadSnapshot(); !errors.Is(err, backupstore.ErrBusy) {
					t.Fatal("copy released source hold", err)
				}
			}
			for root, files := range before {
				if err := backupstore.VerifyContentManifest(context.Background(), root, files); err != nil {
					t.Fatal("source bytes changed", err)
				}
			}
			if err = got.Close(); err != nil || got.Close() != err {
				t.Fatal("Close is not idempotent", err)
			}
			for _, loc := range got.Locations {
				s, err := backupstore.Open(loc.Path, loc.UDID, loc.ID)
				if err != nil {
					t.Fatal("new handle lock leaked", err)
				}
				report, err := s.Recover(context.Background())
				if err != nil || len(report.Uncommitted) != 3 || len(report.Recovered)+len(report.Unclaimed) != 0 {
					t.Fatal("reopen lost recoverable work", report, err)
				}
				if err = s.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestBackupTransferCopyEmptyRootsAliasesAndOwnership(t *testing.T) {
	current, old := t.TempDir(), filepath.Join(t.TempDir(), "missing-history")
	alias := filepath.Join(t.TempDir(), "shared")
	if err := os.Symlink(current, alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(current, "PHONE"), 0755); err != nil {
		t.Fatal(err)
	}
	source := &backupTransferSource{Config: backupConfig{UDID: "PHONE", BackupDirectory: alias + "/."}, History: historyDeviceState{Root: old}, Legacy: []backupTransferDirectory{{Root: current, Directory: filepath.Join(current, "PHONE")}}}
	// The destination is a normal sibling under the source share, not in PHONE.
	got, err := copyBackupTransferSource(context.Background(), source, filepath.Join(alias, "copy"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	if got.Root != filepath.Join(current, "copy") || got.Roots[current] != got.Root || got.Roots[alias+"/."] != got.Root || got.Roots[old] == got.Root {
		t.Fatal("alias or data-less history semantics lost", got.Roots)
	}
	for _, path := range []string{filepath.Join(got.Root, "PHONE"), got.Roots[old]} {
		entries, err := os.ReadDir(path)
		if err != nil || len(entries) != 0 {
			t.Fatal("empty directory not preserved", path, err)
		}
	}
	store, _, _, _ := transferCopyTestStore(t, t.TempDir(), "ownership")
	source.Stores, source.Legacy = []backupTransferStore{store}, nil
	owned, err := copyBackupTransferSource(context.Background(), source, filepath.Join(t.TempDir(), "copy"), false)
	if err != nil {
		t.Fatal(err)
	}
	stores := owned.Stores
	owned.Stores = nil
	if err = owned.Close(); err != nil {
		t.Fatal(err)
	}
	for _, s := range stores {
		if _, err = s.ReadSnapshot(); err != nil {
			t.Fatal("Close closed transferred ownership", err)
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBackupTransferCopyDestinationGuards(t *testing.T) {
	for _, kind := range []string{"existing", "missing-parent", "legacy-child", "store-child", "symlink-deep", "leaf-symlink", "dangling-symlink", "cancelled"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			store, _, p, _ := transferCopyTestStore(t, root, "source")
			legacy := transferCopyTestLegacy(t, root, "legacy")
			source := &backupTransferSource{Config: backupConfig{UDID: "PHONE", BackupDirectory: root}, Stores: []backupTransferStore{store}, Legacy: []backupTransferDirectory{legacy}}
			target := filepath.Join(t.TempDir(), "target")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch kind {
			case "existing":
				transferCopyTestWrite(t, filepath.Join(target, "sentinel"), "keep")
			case "missing-parent":
				target = filepath.Join(target, "missing", "target")
			case "legacy-child":
				target = filepath.Join(legacy.Directory, "target")
			case "store-child":
				target = filepath.Join(store.Location.Path, "work", "target")
			case "symlink-deep":
				alias := filepath.Join(t.TempDir(), "alias")
				if err := os.Symlink(filepath.Join(store.Location.Path, "objects", p.ID, "PHONE"), alias); err != nil {
					t.Fatal(err)
				}
				target = filepath.Join(alias, "target")
			case "leaf-symlink", "dangling-symlink":
				referent := root
				if kind == "dangling-symlink" {
					referent = filepath.Join(root, "absent")
				}
				if err := os.Symlink(referent, target); err != nil {
					t.Fatal(err)
				}
			case "cancelled":
				cancel()
			}
			before := transferCopyTestManifest(t, root)
			got, err := copyBackupTransferSource(ctx, source, target, false)
			if err == nil || got != nil {
				got.Close()
				t.Fatal("unsafe/cancelled destination accepted", err)
			}
			if kind == "cancelled" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if err := backupstore.VerifyContentManifest(context.Background(), root, before); err != nil {
				t.Fatal("guard wrote source", err)
			}
			if kind == "existing" {
				data, err := os.ReadFile(filepath.Join(target, "sentinel"))
				if err != nil || string(data) != "keep" {
					t.Fatal("overwrote existing target", err)
				}
			} else if kind != "leaf-symlink" && kind != "dangling-symlink" {
				if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("rejected request created target", err)
				}
			}
		})
	}
}

func TestBackupTransferCopyInodeAliasGuard(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "nested", "deep")
	if err := os.MkdirAll(deep, 0755); err != nil {
		t.Fatal(err)
	}
	dir, err := transferJournalDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	// Inject the exact dev/inode ancestry that a deep bind mount exposes. No
	// mount, unshare, elevated privileges, or permission modifications are used.
	ancestors, err := transferCopyAncestors(deep)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	if err = transferCopyOutside(context.Background(), dir, ancestors[:1], 0, &count); !errors.Is(err, backupstore.ErrUnsafe) {
		t.Fatal("deep inode alias accepted", err)
	}
	outside, err := transferCopyAncestors(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	count = 0
	if err = transferCopyOutside(context.Background(), dir, outside, 0, &count); err != nil {
		t.Fatal("unrelated sibling rejected", err)
	}
}

func TestBackupTransferCopyFaultsAndFinalRehash(t *testing.T) {
	for _, kind := range []string{"error", "cancel", "import-failure", "source-late", "target-late", "source-legacy-late", "target-legacy-late", "parent-before", "parent-after", "root-after"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			store, original, point, works := transferCopyTestStore(t, root, "original store")
			legacy := transferCopyTestLegacy(t, root, "original legacy")
			source := &backupTransferSource{Config: backupConfig{UDID: "PHONE", BackupDirectory: root}, Stores: []backupTransferStore{store}, Legacy: []backupTransferDirectory{legacy}}
			before := transferCopyTestManifest(t, root)
			parent := filepath.Join(t.TempDir(), "parent")
			if err := os.Mkdir(parent, 0755); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(parent, "copy")
			partial := target
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			injected := errors.New("synthetic copy failure")
			fired := false
			step := func(stage string) error {
				at := "copied:1"
				if kind == "error" || kind == "cancel" || kind == "parent-after" || kind == "root-after" {
					at = "copied:0"
				}
				if kind == "import-failure" {
					at = "copy:1"
				}
				if kind == "parent-before" {
					at = "create"
				}
				if stage != at || fired {
					return nil
				}
				fired = true
				switch kind {
				case "error":
					return injected
				case "cancel":
					cancel()
				case "import-failure":
					transferCopyTestWrite(t, filepath.Join(target, "PHONE", "sentinel"), "retain partial")
				case "source-late", "target-late":
					path := store.Location.Path
					if kind == "target-late" {
						path = filepath.Join(target, ".iosbackup-history", "v1", "PHONE")
					}
					transferCopyTestWrite(t, filepath.Join(path, "objects", point.ID, "PHONE", "payload"), "late mutation")
				case "source-legacy-late", "target-legacy-late":
					path := legacy.Directory
					if kind == "target-legacy-late" {
						path = filepath.Join(target, "PHONE")
					}
					transferCopyTestWrite(t, filepath.Join(path, "payload"), "late mutation")
				case "parent-before", "parent-after", "root-after":
					path := parent
					if kind == "root-after" {
						path = target
					}
					if err := os.Rename(path, path+"-moved"); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(path, 0755); err != nil {
						t.Fatal(err)
					}
					partial = filepath.Join(parent+"-moved", "copy")
					if kind == "root-after" {
						partial = target + "-moved"
					}
				}
				if strings.HasPrefix(kind, "source-") {
					before = transferCopyTestManifest(t, root) // Only injected bytes changed.
				}
				return nil
			}
			got, err := copyBackupTransferSourceWithStep(ctx, source, target, true, step)
			if !fired || got != nil || err == nil {
				got.Close()
				t.Fatal("fault escaped", fired, err)
			}
			if kind == "error" && !errors.Is(err, injected) || kind == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal("lost error cause", err)
			}
			if strings.Contains(kind, "late") && !errors.Is(err, backupstore.ErrChanged) {
				t.Fatal("late change not found by all-unit rehash", err)
			}
			if err := backupstore.VerifyContentManifest(context.Background(), root, before); err != nil {
				t.Fatal("failure mutated original", err)
			}
			if _, err := original.ReadSnapshot(); !errors.Is(err, backupstore.ErrBusy) {
				t.Fatal("failure released source hold", err)
			}
			if kind == "parent-before" {
				entries, err := os.ReadDir(parent)
				if err != nil || len(entries) != 0 {
					t.Fatal("wrote swapped parent", err)
				}
				return
			}
			storePath := filepath.Join(partial, ".iosbackup-history", "v1", "PHONE")
			f, err := os.OpenFile(filepath.Join(storePath, "lock"), os.O_RDWR, 0)
			if err != nil {
				t.Fatal("partial clone was deleted", err)
			}
			if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
				t.Fatal("failed copy leaked clone lock", err)
			}
			f.Close()
			probe, err := os.Open(works[0].Parent)
			if err != nil {
				t.Fatal(err)
			}
			if err = syscall.Flock(int(probe.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
				t.Fatal("source work hold was released", err)
			}
			probe.Close()
			if kind == "parent-after" || kind == "root-after" {
				entries, err := os.ReadDir(target)
				if kind == "parent-after" && errors.Is(err, os.ErrNotExist) {
					err = nil
				}
				if err != nil || len(entries) != 0 {
					t.Fatal("wrote replacement directory", err)
				}
			}
		})
	}
}

// Cancel inside active export/import checks, without timing-dependent sleeps.
type transferCopyCancelContext struct {
	context.Context
	cancel context.CancelFunc
	calls  atomic.Int64
	once   sync.Once
}

func (c *transferCopyCancelContext) Err() error {
	if c.calls.Add(1) >= 120 {
		c.once.Do(c.cancel)
	}
	return c.Context.Err()
}

func TestBackupTransferCopyPipeJoinsAndCloses(t *testing.T) {
	for _, kind := range []string{"import-reject", "export-reject", "active-cancel"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			transferCopyTestWrite(t, filepath.Join(root, "payload"), string(bytes.Repeat([]byte{17}, 4<<20)))
			files := transferCopyTestManifest(t, root)
			target := filepath.Join(t.TempDir(), "copy")
			base, cancel := context.WithCancel(context.Background())
			defer cancel()
			var ctx context.Context = base
			switch kind {
			case "import-reject":
				if err := os.Mkdir(target, 0755); err != nil {
					t.Fatal(err)
				}
			case "export-reject":
				files[1].SHA256 = strings.Repeat("0", 64)
			case "active-cancel":
				ctx = &transferCopyCancelContext{Context: base, cancel: cancel}
			}
			done := make(chan error, 1)
			go func() { done <- transferCopyPipe(ctx, root, target, files) }()
			select {
			case err := <-done:
				if err == nil || kind == "active-cancel" && !errors.Is(err, context.Canceled) {
					t.Fatal("pipe failure/cancellation lost", err)
				}
			case <-time.After(10 * time.Second):
				cancel()
				t.Fatal("pipe/export goroutine did not finish")
			}
		})
	}
}

func TestBackupTransferCopySourceAliasAndUnownedParent(t *testing.T) {
	for _, kind := range []string{"source-alias", "existing-intermediate", "linked-intermediate"} {
		t.Run(kind, func(t *testing.T) {
			realRoot := t.TempDir()
			alias := filepath.Join(t.TempDir(), "share")
			if err := os.Symlink(realRoot, alias); err != nil {
				t.Fatal(err)
			}
			store, _, _, _ := transferCopyTestStore(t, alias, "original")
			source := &backupTransferSource{Config: backupConfig{UDID: "PHONE", BackupDirectory: alias}, Stores: []backupTransferStore{store}}
			before := transferCopyTestManifest(t, realRoot)
			target := filepath.Join(t.TempDir(), "copy")
			fired := false
			got, err := copyBackupTransferSourceWithStep(context.Background(), source, target, false, func(stage string) error {
				if stage != "copy:0" {
					return nil
				}
				fired = true
				switch kind {
				case "source-alias":
					if err := os.Rename(alias, alias+"-old"); err != nil {
						return err
					}
					return os.Symlink(t.TempDir(), alias)
				case "existing-intermediate":
					return os.Mkdir(filepath.Join(target, ".iosbackup-history"), 0755)
				default:
					return os.Symlink(filepath.Join(realRoot, ".iosbackup-history"), filepath.Join(target, ".iosbackup-history"))
				}
			})
			if got != nil || err == nil || !fired {
				got.Close()
				t.Fatal("adopted changed/unowned parent", fired, err)
			}
			if err := backupstore.VerifyContentManifest(context.Background(), realRoot, before); err != nil {
				t.Fatal("parent substitution wrote source", err)
			}
		})
	}
}

func TestBackupTransferCopyRepeatedFailureDescriptors(t *testing.T) {
	root := t.TempDir()
	store, _, _, _ := transferCopyTestStore(t, root, "source")
	source := &backupTransferSource{Config: backupConfig{UDID: "PHONE", BackupDirectory: root}, Stores: []backupTransferStore{store}}
	readFDs := func() int {
		files, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Fatal(err)
		}
		return len(files)
	}
	for i := range 5 {
		before := readFDs()
		got, err := copyBackupTransferSourceWithStep(context.Background(), source, filepath.Join(t.TempDir(), "copy"), false, func(stage string) error {
			if stage == "copied:0" {
				return errors.New("synthetic failure")
			}
			return nil
		})
		if got != nil || err == nil {
			got.Close()
			t.Fatal("failed injection")
		}
		if after := readFDs(); i != 0 && before != after {
			t.Fatalf("descriptor leak: %d -> %d", before, after)
		}
	}
}
