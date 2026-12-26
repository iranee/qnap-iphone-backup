//go:build linux

package backupstore

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func linkTestStat(t *testing.T, path string) *syscall.Stat_t {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("no inode information")
	}
	return stat
}

func linkTestRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// 在别处给文件建一个硬链接再移除：内容不变，变更时间会变。
func linkTestChurn(t *testing.T, path string) {
	t.Helper()
	// 别名放在被检查的目录树之外，目录本身不受影响。
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
}

var linkTestFiles = map[string]string{"Info.plist": "metadata", "Status.plist": "finished", ".hidden": "keep", "a.tmp": "keep-temp", "aa/file": "original-object"}

func TestCopyTreeLinksShareFilesAndIsolateReplacement(t *testing.T) {
	src, dst := copyFixture(t)
	report, err := CopyTree(context.Background(), src, dst, CopyOptions{PreferLink: true})
	if err != nil {
		t.Fatal(err)
	}
	if report.Mode != "link" || report.Files != int64(len(linkTestFiles)) || report.LinkedFiles != report.Files || report.AllocatedBytes != 0 {
		t.Fatalf("linked copy report: %+v", report)
	}
	for name := range linkTestFiles {
		a, b := linkTestStat(t, filepath.Join(src, name)), linkTestStat(t, filepath.Join(dst, name))
		if a.Ino != b.Ino || a.Dev != b.Dev || b.Nlink != 2 {
			t.Fatalf("%s is not shared: %d/%d links=%d", name, a.Ino, b.Ino, b.Nlink)
		}
	}
	// 备份工具的写法：移除旧名再新建、改名覆盖、删除、新增。
	if err = os.Remove(filepath.Join(dst, "Info.plist")); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dst, "Info.plist"), []byte("rewritten"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dst, "aa", "file.new"), []byte("replaced"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(filepath.Join(dst, "aa", "file.new"), filepath.Join(dst, "aa", "file")); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(dst, "a.tmp")); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dst, "aa", "added"), []byte("added"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, data := range linkTestFiles {
		if got := linkTestRead(t, filepath.Join(src, name)); got != data {
			t.Fatalf("source %s changed to %q", name, got)
		}
	}
	if _, err = os.Lstat(filepath.Join(src, "aa", "added")); !os.IsNotExist(err) {
		t.Fatal("new file appeared in the source", err)
	}
	if got := linkTestRead(t, filepath.Join(dst, "Info.plist")); got != "rewritten" {
		t.Fatalf("destination rewrite lost: %q", got)
	}
}

func TestCopyTreeLinkFallbacks(t *testing.T) {
	roomy := func(string) (Capacity, error) {
		return Capacity{BytesKnown: true, Bytes: 1 << 30, InodesKnown: true, Inodes: 1 << 20}, nil
	}
	tight := func(string) (Capacity, error) {
		return Capacity{BytesKnown: true, Bytes: 1 << 20, InodesKnown: true, Inodes: 1024}, nil
	}
	for _, tc := range []struct {
		name     string
		large    bool
		capacity func(string) (Capacity, error)
		mode     os.FileMode
		// fail 返回非 nil 时不建立链接。
		fail       func(name string) error
		want       error
		wantMode   string
		wantLinked int64
		wantCalls  int
	}{
		{name: "cross-device", capacity: roomy, fail: func(string) error { return syscall.EXDEV }, wantMode: "copy", wantCalls: 1},
		{name: "unsupported", capacity: roomy, fail: func(string) error { return syscall.EOPNOTSUPP }, wantMode: "copy", wantCalls: 1},
		{name: "cross-device-capacity", large: true, capacity: tight, fail: func(string) error { return syscall.EXDEV }, want: ErrCapacity},
		{name: "one-file-refused", capacity: roomy, fail: func(name string) error {
			if name == "file" {
				return syscall.EPERM
			}
			return nil
		}, wantMode: "mixed", wantLinked: 4, wantCalls: 5},
		{name: "refused-file-capacity", large: true, capacity: tight, fail: func(name string) error {
			if name == "large" {
				return syscall.EMLINK
			}
			return nil
		}, want: ErrCapacity},
		{name: "linked-within-tight-space", large: true, capacity: tight, fail: func(string) error { return nil }, wantMode: "link", wantLinked: 6, wantCalls: 6},
		{name: "destination-mode", capacity: roomy, mode: 0755, fail: func(string) error { return nil }, wantMode: "link", wantLinked: 5, wantCalls: 5},
		{name: "io-error", capacity: roomy, fail: func(string) error { return syscall.EIO }, want: syscall.EIO},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, dst := copyFixture(t)
			if tc.large {
				if err := os.WriteFile(filepath.Join(src, "large"), make([]byte, 2<<20), 0600); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			link := func(from, to *os.File, name string) error {
				calls++
				if err := tc.fail(name); err != nil {
					return err
				}
				return linkFile(from, to, name)
			}
			report, err := copyTreeLinked(context.Background(), src, dst, CopyOptions{PreferLink: true, ReserveBytes: 64 << 10, DestinationMode: tc.mode}, tc.capacity, cloneFile, link)
			if tc.want != nil {
				if !errors.Is(err, tc.want) {
					t.Fatalf("error=%v report=%+v", err, report)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if report.Mode != tc.wantMode || report.LinkedFiles != tc.wantLinked || calls != tc.wantCalls {
				t.Fatalf("report=%+v calls=%d", report, calls)
			}
			for name, data := range linkTestFiles {
				if got := linkTestRead(t, filepath.Join(dst, name)); got != data {
					t.Fatalf("%s copied as %q", name, got)
				}
			}
			shared := linkTestStat(t, filepath.Join(src, "aa", "file")).Ino == linkTestStat(t, filepath.Join(dst, "aa", "file")).Ino
			if shared != (tc.wantMode == "link") {
				t.Fatalf("aa/file shared=%v in mode %s", shared, tc.wantMode)
			}
		})
	}
}

func TestCopyTreeLinkRejectsDifferentFileUnderSameName(t *testing.T) {
	src, dst := copyFixture(t)
	link := func(from, to *os.File, name string) error {
		if name == "Status.plist" {
			// 同样大小的另一个文件：链接成功也不能算数。
			return os.Link(filepath.Join(src, "Info.plist"), filepath.Join(dst, "Status.plist"))
		}
		return linkFile(from, to, name)
	}
	if _, err := copyTreeLinked(context.Background(), src, dst, CopyOptions{PreferLink: true}, StorageCapacity, cloneFile, link); !errors.Is(err, ErrChanged) {
		t.Fatalf("mismatched link admitted: %v", err)
	}
}

func TestStoreLinkedWorkCommitsAndOutlivesOldVersion(t *testing.T) {
	ctx := context.Background()
	s := storeFixture(t)
	w, p := preparePoint(t, s)
	if err := os.Mkdir(filepath.Join(w.Directory, "ab"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Directory, "ab", "payload"), []byte("unchanged payload"), 0600); err != nil {
		t.Fatal(err)
	}
	old, err := s.Commit(ctx, w.ID, p)
	if err != nil {
		t.Fatal(err)
	}
	spare, next := preparePoint(t, s)
	if err = s.AbortWork(ctx, spare.ID); err != nil {
		t.Fatal(err)
	}
	next.Generation = p.Generation
	lease, err := s.Acquire(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	work, err := s.NewWork("linked-job")
	if err != nil {
		lease.Close()
		t.Fatal(err)
	}
	report, err := CopyTree(ctx, lease.Directory, work.Directory, CopyOptions{PreferLink: true})
	oldDirectory := lease.Directory
	lease.Close()
	if err != nil || report.Mode != "link" {
		t.Fatalf("linked work: %+v %v", report, err)
	}
	if err = os.Remove(filepath.Join(work.Directory, "Info.plist")); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(work.Directory, "Info.plist"), []byte("updated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(work.Directory, "ab", "added"), []byte("added"), 0600); err != nil {
		t.Fatal(err)
	}
	newer, err := s.Commit(ctx, work.ID, next)
	if err != nil {
		t.Fatal("work sharing files with a published version was refused: ", err)
	}
	if got := linkTestRead(t, filepath.Join(oldDirectory, "Info.plist")); got != "original" {
		t.Fatalf("old version rewritten: %q", got)
	}
	if _, err = os.Lstat(filepath.Join(oldDirectory, "ab", "added")); !os.IsNotExist(err) {
		t.Fatal("old version gained a file", err)
	}
	lease, err = s.Acquire(newer.ID)
	if err != nil {
		t.Fatal(err)
	}
	newDirectory := lease.Directory
	lease.Close()
	a, b := linkTestStat(t, filepath.Join(oldDirectory, "ab", "payload")), linkTestStat(t, filepath.Join(newDirectory, "ab", "payload"))
	if a.Ino != b.Ino || b.Nlink != 2 {
		t.Fatalf("unchanged payload stored twice: %d/%d links=%d", a.Ino, b.Ino, b.Nlink)
	}
	if linkTestStat(t, filepath.Join(oldDirectory, "Info.plist")).Ino == linkTestStat(t, filepath.Join(newDirectory, "Info.plist")).Ino {
		t.Fatal("rewritten file still shared")
	}
	c, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Delete(ctx, old.ID, c.Revision); err != nil {
		t.Fatal(err)
	}
	if got := linkTestRead(t, filepath.Join(newDirectory, "ab", "payload")); got != "unchanged payload" {
		t.Fatalf("deleting the old version damaged the new one: %q", got)
	}
	if got := linkTestRead(t, filepath.Join(newDirectory, "Info.plist")); got != "updated" {
		t.Fatalf("new version content: %q", got)
	}
	if links := linkTestStat(t, filepath.Join(newDirectory, "ab", "payload")).Nlink; links != 1 {
		t.Fatalf("old version still holds the payload: links=%d", links)
	}
}

func TestLinkChurnIsNotTreatedAsChange(t *testing.T) {
	src, _ := copyFixture(t)
	root, err := os.OpenRoot(src)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	path := filepath.Join(src, "aa", "file")
	before, err := stampTree(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	version, err := TreeVersion(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	changed := linkTestStat(t, path).Ctim
	time.Sleep(50 * time.Millisecond)
	linkTestChurn(t, path)
	if linkTestStat(t, path).Ctim == changed {
		t.Skip("filesystem did not record the link change")
	}
	after, err := stampTree(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if !before.same(after) {
		t.Fatal("link churn in another version counted as a content change")
	}
	if before.Digest == after.Digest {
		t.Fatal("legacy stamp no longer covers change time")
	}
	if again, err := TreeVersion(context.Background(), src); err != nil || again != version {
		t.Fatalf("tree version moved with link churn: %v", err)
	}
}

type linkChurnWriter struct{ churn func() }

func (w linkChurnWriter) Write(p []byte) (int, error) {
	w.churn()
	return len(p), nil
}

func TestExportToleratesLinkChurn(t *testing.T) {
	s, p, _ := exportFixture(t)
	lease, err := s.Acquire(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	time.Sleep(50 * time.Millisecond)
	var out io.Writer = linkChurnWriter{churn: func() { linkTestChurn(t, filepath.Join(lease.Directory, "ab", "object")) }}
	if err = lease.Export(context.Background(), out, p.UDID); err != nil {
		t.Fatalf("export failed while another version linked a shared file: %v", err)
	}
}

func TestReadyRecoveryToleratesLinkChurn(t *testing.T) {
	s := storeFixture(t)
	w, p := preparePoint(t, s)
	s.step = func(name string) error {
		if name == "ready.after" {
			return errors.New("crash")
		}
		return nil
	}
	if _, err := s.Commit(context.Background(), w.ID, p); err == nil {
		t.Fatal("fault not injected")
	}
	s.step = nil
	time.Sleep(50 * time.Millisecond)
	linkTestChurn(t, filepath.Join(w.Directory, "Info.plist"))
	if _, err := s.Recover(context.Background()); err != nil {
		t.Fatalf("recovery refused a prepared object after link churn: %v", err)
	}
	c, err := s.Snapshot()
	if err != nil || len(c.Points) != 1 {
		t.Fatalf("prepared point not published: %+v %v", c.Points, err)
	}
}

func TestSealToleratesLinkChurnBetweenPasses(t *testing.T) {
	for _, name := range []string{"Info.plist", "aa/file"} {
		t.Run(name, func(t *testing.T) {
			s := storeFixture(t)
			w, p := preparePoint(t, s)
			if err := os.MkdirAll(filepath.Join(w.Directory, "aa"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(w.Directory, "aa", "file"), []byte("object"), 0o600); err != nil {
				t.Fatal(err)
			}
			churned := false
			s.step = func(step string) error {
				if step == "data.after" {
					time.Sleep(50 * time.Millisecond)
					linkTestChurn(t, filepath.Join(w.Directory, filepath.FromSlash(name)))
					churned = true
				}
				return nil
			}
			saved, err := s.Commit(context.Background(), w.ID, p)
			if err != nil || !churned {
				t.Fatalf("seal treated link churn as a change: churned=%v err=%v", churned, err)
			}
			if got := linkTestRead(t, filepath.Join(s.path, "objects", saved.ID, s.identity.UDID, filepath.FromSlash(name))); got == "" {
				t.Fatal("published file is empty")
			}
		})
	}
}
