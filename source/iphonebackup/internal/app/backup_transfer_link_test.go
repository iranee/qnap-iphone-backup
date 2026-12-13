//go:build linux

package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"iphonebackup/internal/backupstore"
)

func transferLinkTestInode(t *testing.T, path string) (uint64, uint64) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	stat := info.Sys().(*syscall.Stat_t)
	return uint64(stat.Dev), stat.Ino
}

func transferLinkTestShared(t *testing.T, a, b string) bool {
	t.Helper()
	deviceA, inodeA := transferLinkTestInode(t, a)
	deviceB, inodeB := transferLinkTestInode(t, b)
	return deviceA == deviceB && inodeA == inodeB
}

// 来源和目标都建在同一个临时目录下，保证同属一个文件系统。
func transferLinkTestSource(t *testing.T, base string) (*backupTransferSource, backupTransferStore, backupstore.Point, string) {
	t.Helper()
	current, old := filepath.Join(base, "current"), filepath.Join(base, "old")
	for _, path := range []string{current, old} {
		if err := os.Mkdir(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	store, _, point, _ := transferCopyTestStore(t, old, "store payload")
	legacy := transferCopyTestLegacy(t, old, "legacy payload")
	return &backupTransferSource{Config: backupConfig{UDID: "PHONE", BackupDirectory: current}, Stores: []backupTransferStore{store}, Legacy: []backupTransferDirectory{legacy}}, store, point, old
}

func TestBackupTransferCopyLinkedSharesFiles(t *testing.T) {
	base := t.TempDir()
	source, store, point, old := transferLinkTestSource(t, base)
	before := transferCopyTestManifest(t, old)
	var stages []string
	got, err := copyBackupTransferSourceMode(context.Background(), source, filepath.Join(base, "copy"), false, backupstore.LinkContentTree, func(stage string) error {
		stages = append(stages, stage)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	if !got.Linked || len(got.Stores) != 1 || len(stages) == 0 {
		t.Fatalf("linked copy did not report links: %+v %v", got, stages)
	}
	target := got.Roots[old]
	if !transferLinkTestShared(t, filepath.Join(old, "PHONE", "payload"), filepath.Join(target, "PHONE", "payload")) {
		t.Fatal("legacy payload was copied")
	}
	object := filepath.Join(".iosbackup-history", "v1", "PHONE", "objects", point.ID, "PHONE", "payload")
	if !transferLinkTestShared(t, filepath.Join(old, object), filepath.Join(target, object)) {
		t.Fatal("history payload was copied")
	}
	if info, err := os.Lstat(filepath.Join(target, "PHONE", "empty")); err != nil || !info.IsDir() {
		t.Fatal("empty directory lost", err)
	}
	newID := got.StoreIDs[store.Location.ID]
	want := point
	want.StoreID = newID
	snapshot, err := got.Stores[newID].ReadSnapshot()
	if err != nil || snapshot.Points[point.ID] != want {
		t.Fatal("history facts changed", snapshot, err)
	}
	if err = backupstore.VerifyContentManifest(context.Background(), old, before); err != nil {
		t.Fatal("source bytes changed", err)
	}
	// 新位置之后按“先移除旧名再新建”写入，原位置的文件不变。
	payload := filepath.Join(target, "PHONE", "payload")
	if err = os.Remove(payload); err != nil {
		t.Fatal(err)
	}
	transferCopyTestWrite(t, payload, "next backup")
	if data, err := os.ReadFile(filepath.Join(old, "PHONE", "payload")); err != nil || string(data) != "legacy payload" {
		t.Fatal("replacement reached the old location", string(data), err)
	}
}

// 个别目录不能链接时只有它退回复制，其余照常链接。
func TestBackupTransferCopyLinkedFallsBackPerUnit(t *testing.T) {
	base := t.TempDir()
	source, _, point, old := transferLinkTestSource(t, base)
	refused := 0
	got, err := copyBackupTransferSourceMode(context.Background(), source, filepath.Join(base, "copy"), false, func(context.Context, string, string) error {
		refused++
		return fmt.Errorf("%w: %w", backupstore.ErrLinkUnavailable, syscall.EPERM)
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	target := got.Roots[old]
	if refused != 1 || transferLinkTestShared(t, filepath.Join(old, "PHONE", "payload"), filepath.Join(target, "PHONE", "payload")) {
		t.Fatal("refused unit was not copied", refused)
	}
	if err = backupstore.VerifyContentManifest(context.Background(), filepath.Join(target, "PHONE"), transferCopyTestManifest(t, filepath.Join(old, "PHONE"))); err != nil {
		t.Fatal(err)
	}
	object := filepath.Join(".iosbackup-history", "v1", "PHONE", "objects", point.ID, "PHONE", "payload")
	if !got.Linked || !transferLinkTestShared(t, filepath.Join(old, object), filepath.Join(target, object)) {
		t.Fatal("history unit should still be linked")
	}
}

func TestBackupTransferCopyLinkedOtherFailureStops(t *testing.T) {
	base := t.TempDir()
	source, _, _, _ := transferLinkTestSource(t, base)
	got, err := copyBackupTransferSourceMode(context.Background(), source, filepath.Join(base, "copy"), false, func(context.Context, string, string) error {
		return syscall.EIO
	}, nil)
	if got != nil || !errors.Is(err, syscall.EIO) {
		t.Fatalf("link failure was swallowed: %v", err)
	}
}

// 目标在另一个文件系统时不尝试链接，行为与原来的完整复制一致。
func TestBackupTransferCopyLinkedAcrossFilesystemsCopies(t *testing.T) {
	other, err := os.MkdirTemp("/dev/shm", "iosbackup-transfer-")
	if err != nil {
		t.Skip("no second filesystem:", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(other) })
	base := t.TempDir()
	deviceA, _ := transferLinkTestInode(t, other)
	if deviceB, _ := transferLinkTestInode(t, base); deviceA == deviceB {
		t.Skip("temporary directory is on the same filesystem")
	}
	source, _, point, old := transferLinkTestSource(t, base)
	attempts := 0
	got, err := copyBackupTransferSourceMode(context.Background(), source, filepath.Join(other, "copy"), false, func(ctx context.Context, a, b string) error {
		attempts++
		return backupstore.LinkContentTree(ctx, a, b)
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	if got.Linked || attempts != 0 {
		t.Fatal("cross-filesystem transfer tried to link", got.Linked, attempts)
	}
	target := got.Roots[old]
	for _, unit := range []string{"PHONE", filepath.Join(".iosbackup-history", "v1", "PHONE", "objects", point.ID)} {
		if err = backupstore.VerifyContentManifest(context.Background(), filepath.Join(target, unit), transferCopyTestManifest(t, filepath.Join(old, unit))); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBackupTransferJournalLinkedTarget(t *testing.T) {
	prepare := func(t *testing.T, f *transferJournalFixture, linked bool) *backupTransferJournal {
		t.Helper()
		j, err := prepareBackupTransferJournalMode(context.Background(), f.root, f.config, "SYNTHETIC-DEVICE", f.after, []string{f.target}, linked, nil)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	recorded := func(t *testing.T, f *transferJournalFixture) bool {
		t.Helper()
		found := false
		err := filepath.WalkDir(transferJournalTestLogDir(t, f), func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			found = found || bytes.Contains(data, []byte(`"linked":true`))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	t.Run("commit-and-replay", func(t *testing.T) {
		f := newTransferJournalFixture(t, false)
		j := prepare(t, f, true)
		if !recorded(t, f) {
			t.Fatal("journal does not record the linked target")
		}
		if err := j.Commit(context.Background()); err != nil {
			t.Fatal(err)
		}
		f.check(t, true)
		if err := f.recover(); err != nil {
			t.Fatal(err)
		}
		f.check(t, true)
	})
	// 没有链接的迁移不写这个字段，旧版本留下的日志照常能读。
	t.Run("copied-target-keeps-old-format", func(t *testing.T) {
		f := newTransferJournalFixture(t, false)
		j := prepare(t, f, false)
		if recorded(t, f) {
			t.Fatal("copied target gained the linked field")
		}
		if err := j.Commit(context.Background()); err != nil {
			t.Fatal(err)
		}
		f.check(t, true)
	})
	for _, at := range []string{"publish:before", "sync-published:backup_configs.json.last-good:after"} {
		t.Run("restart-"+at, func(t *testing.T) {
			f := newTransferJournalFixture(t, false)
			j := prepare(t, f, true)
			j.step = func(step string) error {
				if step == at {
					return transferJournalInjected
				}
				return nil
			}
			if err := j.Commit(context.Background()); !errors.Is(err, transferJournalInjected) {
				t.Fatalf("boundary %s was not reached: %v", at, err)
			}
			transferJournalTestRestart(t, f)
		})
	}
	for _, mutation := range []string{"replaced", "extra", "missing"} {
		t.Run("drift-"+mutation, func(t *testing.T) {
			f := newTransferJournalFixture(t, false)
			j := prepare(t, f, true)
			payload := filepath.Join(f.target, "sub", "payload")
			switch mutation {
			case "replaced": // 内容相同但已是另一个文件。
				if err := os.Rename(payload, payload+".old"); err != nil {
					t.Fatal(err)
				}
				transferJournalTestWrite(t, payload, []byte("synthetic backup bytes"), 0640)
				if err := os.Remove(payload + ".old"); err != nil {
					t.Fatal(err)
				}
			case "extra":
				transferJournalTestWrite(t, filepath.Join(f.target, "extra"), []byte("extra"), 0640)
			case "missing":
				if err := os.Remove(payload); err != nil {
					t.Fatal(err)
				}
			}
			if err := j.Commit(context.Background()); err == nil {
				t.Fatal("linked target drift admitted")
			}
			if mutation != "missing" {
				f.check(t, false)
			}
		})
	}
}
