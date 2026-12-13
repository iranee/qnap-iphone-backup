//go:build linux

package backupstore

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func linkTreeFixture(t *testing.T) (string, string) {
	t.Helper()
	base := t.TempDir()
	src := filepath.Join(base, "source")
	for name, data := range map[string]string{"Info.plist": "metadata", "aa/file": "object", "aa/bb/deep": "deep object", "zero": ""} {
		path := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		cloneTestWrite(t, path, []byte(data))
	}
	if err := os.Mkdir(filepath.Join(src, "empty"), 0755); err != nil {
		t.Fatal(err)
	}
	return src, filepath.Join(base, "linked")
}

func linkTreeDigest(t *testing.T, path string) [32]byte {
	t.Helper()
	sum, err := LinkTreeDigest(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

// 两棵树里的每个普通文件都是同一个 inode。
func linkTreeShared(t *testing.T, source, target string) int {
	t.Helper()
	count := 0
	err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		a, b := linkTestStat(t, path), linkTestStat(t, filepath.Join(target, rel))
		if a.Ino != b.Ino || a.Dev != b.Dev || a.Nlink < 2 {
			t.Fatalf("%s is not shared: inode %d/%d links %d", rel, a.Ino, b.Ino, a.Nlink)
		}
		count++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return count
}

func TestLinkContentTreeSharesFilesAndIsolatesReplacement(t *testing.T) {
	src, dst := linkTreeFixture(t)
	files, before := cloneTestManifest(t, src), linkTreeDigest(t, src)
	if err := LinkContentTree(context.Background(), src, dst); err != nil {
		t.Fatal(err)
	}
	if linkTreeShared(t, src, dst) != 4 {
		t.Fatal("not every file was linked")
	}
	if info, err := os.Lstat(filepath.Join(dst, "empty")); err != nil || !info.IsDir() {
		t.Fatal("empty directory lost", err)
	}
	if err := VerifyContentManifest(context.Background(), dst, files); err != nil {
		t.Fatal(err)
	}
	if linkTreeDigest(t, src) != before || linkTreeDigest(t, dst) != before {
		t.Fatal("link fingerprint differs between the two sides")
	}
	// 之后新位置按“先移除旧名再新建”写入，旧位置不受影响。
	changed := filepath.Join(dst, "aa", "file")
	if err := os.Remove(changed); err != nil {
		t.Fatal(err)
	}
	cloneTestWrite(t, changed, []byte("new backup"))
	if linkTestRead(t, filepath.Join(src, "aa", "file")) != "object" {
		t.Fatal("replacement reached the source")
	}
	if linkTreeDigest(t, src) != before || linkTreeDigest(t, dst) == before {
		t.Fatal("fingerprint did not follow the replacement")
	}
	// 删掉整个旧位置，新位置的数据还在。
	if err := os.RemoveAll(src); err != nil {
		t.Fatal(err)
	}
	if linkTestRead(t, filepath.Join(dst, "aa", "bb", "deep")) != "deep object" {
		t.Fatal("removing the old location lost data")
	}
}

func TestLinkContentTreeUnavailableRemovesOnlyNewNames(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.EXDEV, syscall.EPERM, syscall.EMLINK} {
		t.Run(errno.Error(), func(t *testing.T) {
			src, dst := linkTreeFixture(t)
			files, before := cloneTestManifest(t, src), linkTreeDigest(t, src)
			calls := 0
			err := linkContentTree(context.Background(), src, dst, func(source, target *os.File, name string) error {
				if calls++; calls == 3 {
					return errno
				}
				return linkFile(source, target, name)
			})
			if !errors.Is(err, ErrLinkUnavailable) || !errors.Is(err, errno) || linkUnavailable(err) != (errno == syscall.EXDEV) {
				t.Fatalf("unexpected error: %v", err)
			}
			if _, err = os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("partial links were left behind", err)
			}
			if err = VerifyContentManifest(context.Background(), src, files); err != nil || linkTreeDigest(t, src) != before {
				t.Fatal("source changed", err)
			}
			if stat := linkTestStat(t, filepath.Join(src, "Info.plist")); stat.Nlink != 1 {
				t.Fatalf("source keeps %d links", stat.Nlink)
			}
		})
	}
}

func TestLinkContentTreeGuards(t *testing.T) {
	t.Run("other-failure-keeps-scene", func(t *testing.T) {
		src, dst := linkTreeFixture(t)
		err := linkContentTree(context.Background(), src, dst, func(*os.File, *os.File, string) error { return syscall.EIO })
		if !errors.Is(err, syscall.EIO) || errors.Is(err, ErrLinkUnavailable) {
			t.Fatalf("unexpected error: %v", err)
		}
		if info, err := os.Lstat(dst); err != nil || !info.IsDir() {
			t.Fatal("failure scene was removed", err)
		}
	})
	t.Run("existing-destination", func(t *testing.T) {
		src, dst := linkTreeFixture(t)
		cloneTestWrite(t, dst, []byte("already here"))
		err := LinkContentTree(context.Background(), src, dst)
		if err == nil || errors.Is(err, ErrLinkUnavailable) {
			t.Fatalf("existing destination admitted: %v", err)
		}
		if linkTestRead(t, dst) != "already here" {
			t.Fatal("existing destination was touched")
		}
	})
	t.Run("symlink-in-source", func(t *testing.T) {
		src, dst := linkTreeFixture(t)
		if err := os.Symlink("Info.plist", filepath.Join(src, "alias")); err != nil {
			t.Fatal(err)
		}
		if err := LinkContentTree(context.Background(), src, dst); err == nil || errors.Is(err, ErrLinkUnavailable) {
			t.Fatalf("symlink admitted: %v", err)
		}
	})
	t.Run("source-changes-while-linking", func(t *testing.T) {
		src, dst := linkTreeFixture(t)
		calls := 0
		err := linkContentTree(context.Background(), src, dst, func(source, target *os.File, name string) error {
			if calls++; calls == 1 {
				cloneTestWrite(t, filepath.Join(src, "late"), []byte("appeared during the walk"))
			}
			return linkFile(source, target, name)
		})
		if !errors.Is(err, ErrChanged) {
			t.Fatalf("source change admitted: %v", err)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		src, dst := linkTreeFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := LinkContentTree(ctx, src, dst); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation ignored: %v", err)
		}
		if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("cancelled call created the destination", err)
		}
	})
}

// 链接指纹不读内容，也不受“在别处建过又删掉硬链接”的影响。
func TestLinkTreeDigestIgnoresLinkChurn(t *testing.T) {
	src, _ := linkTreeFixture(t)
	before := linkTreeDigest(t, src)
	linkTestChurn(t, filepath.Join(src, "aa", "file"))
	if linkTreeDigest(t, src) != before {
		t.Fatal("link churn changed the fingerprint")
	}
	cloneTestWrite(t, filepath.Join(src, "aa", "file"), []byte("object grown"))
	if linkTreeDigest(t, src) == before {
		t.Fatal("size change was not noticed")
	}
}

func TestTransferCloneLinkedSharesEveryUnit(t *testing.T) {
	s, works := cloneTestFixture(t)
	original := cloneTestManifest(t, s.path)
	h := transferHold(t, s)
	id, destination := cloneTestID(t), filepath.Join(filepath.Dir(s.path), "clone")
	got, linked, err := h.CloneLinked(context.Background(), destination, id, true)
	if err != nil || !linked {
		t.Fatal("linked clone failed", linked, err)
	}
	t.Cleanup(func() { _ = got.Close() })
	points := 0
	for _, dir := range []string{"objects", "work"} {
		points += linkTreeShared(t, filepath.Join(s.path, dir), filepath.Join(destination, dir))
	}
	if points == 0 {
		t.Fatal("fixture has no files")
	}
	want := s.snapshotUnsafe()
	catalog, err := got.ReadSnapshot()
	if err != nil || catalog.StoreID != id || len(catalog.Points) != len(want.Points) {
		t.Fatal("catalog facts changed", err)
	}
	for pid, p := range catalog.Points {
		if p.StoreID != id || p.Generation.CredentialRef != "" || p.Generation.CredentialVerified {
			t.Fatalf("point %s kept old identity or credentials: %+v", pid, p)
		}
		unit := filepath.Join("objects", pid)
		if err = VerifyContentManifest(context.Background(), filepath.Join(destination, unit), cloneTestManifest(t, filepath.Join(s.path, unit))); err != nil {
			t.Fatal(err)
		}
	}
	// 清单、描述和锁是新写的，不能与来源共用。
	for _, name := range []string{"catalog.json", "store.json", "lock"} {
		a, b := linkTestStat(t, filepath.Join(s.path, name)), linkTestStat(t, filepath.Join(destination, name))
		if a.Ino == b.Ino || b.Nlink != 1 {
			t.Fatalf("%s is shared with the source", name)
		}
	}
	if err = got.Close(); err != nil {
		t.Fatal(err)
	}
	got, err = Open(destination, s.identity.UDID, id)
	if err != nil {
		t.Fatal(err)
	}
	report, err := got.Recover(context.Background())
	if err != nil || len(report.Uncommitted) != len(works) || len(report.Recovered)+len(report.Unclaimed) != 0 {
		t.Fatal("recovery lost work", report, err)
	}
	if err = VerifyContentManifest(context.Background(), s.path, original); err != nil {
		t.Fatal("source bytes changed", err)
	}
}

// 目标在另一个文件系统时自动退回完整复制，结果与 Clone 相同。
func TestTransferCloneLinkedFallsBackAcrossFilesystems(t *testing.T) {
	other, err := os.MkdirTemp("/dev/shm", "iosbackup-clone-")
	if err != nil {
		t.Skip("no second filesystem:", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(other) })
	s, works := cloneTestFixture(t)
	if linkTestStat(t, other).Dev == linkTestStat(t, s.path).Dev {
		t.Skip("temporary directory is on the same filesystem")
	}
	original := cloneTestManifest(t, s.path)
	h := transferHold(t, s)
	id, destination := cloneTestID(t), filepath.Join(other, "clone")
	got, linked, err := h.CloneLinked(context.Background(), destination, id, false)
	if err != nil || linked {
		t.Fatal("cross-filesystem clone", linked, err)
	}
	t.Cleanup(func() { _ = got.Close() })
	for pid := range s.snapshotUnsafe().Points {
		unit := filepath.Join("objects", pid)
		if err = VerifyContentManifest(context.Background(), filepath.Join(destination, unit), cloneTestManifest(t, filepath.Join(s.path, unit))); err != nil {
			t.Fatal(err)
		}
	}
	for _, work := range works {
		if err = VerifyContentManifest(context.Background(), filepath.Join(destination, "work", work.ID), cloneTestManifest(t, work.Parent)); err != nil {
			t.Fatal(err)
		}
	}
	if err = VerifyContentManifest(context.Background(), s.path, original); err != nil {
		t.Fatal("source bytes changed", err)
	}
	if stat := linkTestStat(t, filepath.Join(s.path, "catalog.json")); stat.Nlink != 1 {
		t.Fatal("source gained links")
	}
}
