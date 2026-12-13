//go:build linux

package backupstore

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func usageBlocks(t *testing.T, paths ...string) int64 {
	t.Helper()
	var total int64
	for _, p := range paths {
		total += linkTestStat(t, p).Blocks * 512
	}
	return total
}

func TestUsageDeduplicatesHardLinkedVersions(t *testing.T) {
	ctx := context.Background()
	s := storeFixture(t)
	w, p := preparePoint(t, s)
	if err := os.Mkdir(filepath.Join(w.Directory, "ab"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Directory, "ab", "payload"), make([]byte, 1<<20), 0600); err != nil {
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
	oldDir := lease.Directory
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
	if err = os.WriteFile(filepath.Join(work.Directory, "ab", "added"), make([]byte, 64<<10), 0600); err != nil {
		t.Fatal(err)
	}
	newer, err := s.Commit(ctx, work.ID, next)
	if err != nil {
		t.Fatal(err)
	}
	lease, err = s.Acquire(newer.ID)
	if err != nil {
		t.Fatal(err)
	}
	newDir := lease.Directory
	lease.Close()
	// A name outside every version keeps "added" from being exclusive.
	external := filepath.Join(t.TempDir(), "external-link")
	if err = os.Link(filepath.Join(newDir, "ab", "added"), external); err != nil {
		t.Fatal(err)
	}

	usage, err := s.Usage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if usage.Revision != c.Revision || len(usage.Points) != 2 {
		t.Fatalf("usage scope: %+v revision=%d", usage, c.Revision)
	}
	payload := usageBlocks(t, filepath.Join(oldDir, "ab", "payload"))
	oldOwn := usageBlocks(t, oldDir, filepath.Join(oldDir, "ab"), filepath.Join(oldDir, "Info.plist"))
	newOwn := usageBlocks(t, newDir, filepath.Join(newDir, "ab"), filepath.Join(newDir, "Info.plist"))
	added := usageBlocks(t, filepath.Join(newDir, "ab", "added"))
	if payload == 0 || added == 0 {
		t.Fatalf("filesystem reports no allocated blocks: payload=%d added=%d", payload, added)
	}
	want := map[string]PointUsage{
		old.ID:   {AllocatedBytes: payload + oldOwn, AddedBytes: payload + oldOwn, ExclusiveBytes: oldOwn},
		newer.ID: {AllocatedBytes: payload + newOwn + added, AddedBytes: newOwn + added, ExclusiveBytes: newOwn},
	}
	for id, w := range want {
		if got := usage.Points[id]; got != w {
			t.Errorf("point %s usage %+v, want %+v", id, got, w)
		}
	}
	if usage.TotalBytes != payload+oldOwn+newOwn+added {
		t.Errorf("total %d, want %d", usage.TotalBytes, payload+oldOwn+newOwn+added)
	}

	if err = os.Remove(external); err != nil {
		t.Fatal(err)
	}
	if err = s.Delete(ctx, old.ID, c.Revision); err != nil {
		t.Fatal(err)
	}
	usage, err = s.Usage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c, err = s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	only := PointUsage{AllocatedBytes: payload + newOwn + added, AddedBytes: payload + newOwn + added, ExclusiveBytes: payload + newOwn + added}
	if usage.Revision != c.Revision || len(usage.Points) != 1 || usage.Points[newer.ID] != only || usage.TotalBytes != only.AddedBytes {
		t.Fatalf("usage after deleting the shared version: %+v, want %+v", usage, only)
	}
}

func TestUsageFailsWhenVersionDisappearsAndStopsOnCancel(t *testing.T) {
	ctx := context.Background()
	s := storeFixture(t)
	w, p := preparePoint(t, s)
	committed, err := s.Commit(ctx, w.ID, p)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = s.Usage(cancelled); err == nil {
		t.Fatal("cancelled usage computation succeeded")
	}
	if err = os.RemoveAll(filepath.Join(s.path, "objects", committed.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Usage(ctx); err == nil {
		t.Fatal("usage of a missing version succeeded")
	}
}
