package backupstore

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

// 用普通文件写入构造真实存储，不借助任何会发布、恢复或清理的 API。
func retainedFixture(t *testing.T) (*Store, Work, Point) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "store")
	now := time.Now().Add(-time.Hour).In(time.FixedZone("fixture", 8*60*60))
	identity := Identity{Schema: 1, ID: strings.Repeat("1", 32), UDID: "PHONE", CreatedAt: now.UTC()}
	id := strings.Repeat("2", 32)
	w := Work{ID: id, Parent: filepath.Join(path, "work", id), Directory: filepath.Join(path, "work", id, identity.UDID)}
	for _, dir := range []string{path, filepath.Join(path, "work"), filepath.Join(path, "objects"), filepath.Join(path, "descriptors"), filepath.Join(path, "transactions"), w.Parent, w.Directory, filepath.Join(w.Directory, "ab"), filepath.Join(w.Directory, "empty")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	retainedWriteJSON(t, filepath.Join(path, "store.json"), identity)
	retainedWriteJSON(t, filepath.Join(path, "catalog.json"), Catalog{Schema: 1, StoreID: identity.ID, Revision: 1, Points: map[string]Point{}, Baselines: map[string]string{}})
	retainedWriteJSON(t, filepath.Join(path, "transactions", id+".json"), transaction{Schema: 1, ID: id, StoreID: identity.ID, JobID: "retained-job", Phase: "work"})
	for name, data := range map[string]string{
		filepath.Join(path, "lock"):                 "",
		filepath.Join(w.Directory, "Info.plist"):    "original metadata",
		filepath.Join(w.Directory, "ab", "payload"): "payload\x00bytes",
	} {
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	before := retainedSnapshot(t, path)
	s, err := Open(path, identity.UDID, identity.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path, identity.UDID, identity.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	if !reflect.DeepEqual(before, retainedSnapshot(t, path)) {
		t.Fatal("Open/Close changed fixture")
	}
	if !s.uncertain {
		t.Fatal("reopened store must remain uncertain")
	}
	p := Point{
		Generation: Generation{ID: strings.Repeat("3", 32), Kind: "unencrypted", CreatedAt: now},
		EpochID:    strings.Repeat("4", 32), CompletedAt: now,
		Day: now.UTC().Format("2006-01-02"), Timezone: "UTC", State: "normal",
		Check: Check{State: "passed", Scope: "quick", CheckedAt: now},
	}
	return s, w, p
}

func retainedWriteJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

type retainedEntry struct {
	Mode          fs.FileMode
	UID, GID      uint32
	Links         uint64
	Identity      string
	Modified      time.Time
	BytesOrTarget string
}

// 包含目录集合、全部文件字节、链接目标、inode、属主及权限；忽略读取造成的 atime。
func retainedSnapshot(t *testing.T, path string) map[string]retainedEntry {
	t.Helper()
	result := map[string]retainedEntry{}
	err := filepath.WalkDir(path, func(name string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := os.Lstat(name)
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			t.Fatal("fixture requires Unix stat")
		}
		entry := retainedEntry{Mode: info.Mode(), UID: stat.Uid, GID: stat.Gid, Links: uint64(stat.Nlink), Identity: fileIdentity(info), Modified: info.ModTime()}
		if info.Mode().IsRegular() {
			data, readErr := os.ReadFile(name)
			if readErr != nil {
				return readErr
			}
			entry.BytesOrTarget = string(data)
		} else if info.Mode()&os.ModeSymlink != 0 {
			entry.BytesOrTarget, err = os.Readlink(name)
			if err != nil {
				return err
			}
		}
		rel, err := filepath.Rel(path, name)
		if err != nil {
			return err
		}
		result[rel] = entry
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func retainedMustNotChange(t *testing.T, s *Store) {
	t.Helper()
	before := retainedSnapshot(t, s.path)
	t.Cleanup(func() {
		after := retainedSnapshot(t, s.path)
		if !reflect.DeepEqual(before, after) {
			t.Errorf("inspection changed store entries, bytes or metadata: before=%#v after=%#v", before, after)
		}
		if !s.uncertain {
			t.Error("inspection cleared uncertain")
		}
		// Commit 的第一个守卫；遵守本测试不实际调用 Commit 的约束。
		if !s.closed && !errors.Is(s.checkReady(), ErrUncertain) {
			t.Error("inspection enabled committing")
		}
	})
}

func TestInspectRetainedWorkValidGenerationAndRepeat(t *testing.T) {
	for _, kind := range []string{"unencrypted", "encrypted", "unknown"} {
		t.Run(kind, func(t *testing.T) {
			s, w, p := retainedFixture(t)
			retainedMustNotChange(t, s)
			p.Generation.Kind = kind
			if kind == "encrypted" {
				p.Generation.KeybagDigest = strings.Repeat("a", 64)
			}
			p.ID, p.StoreID, p.UDID, p.JobID = "wrong", "wrong", "wrong", "wrong"
			p.Bytes, p.BytesKnown = 999, true
			input := p
			for i := 0; i < 2; i++ {
				start := time.Now().UTC()
				got, err := s.InspectRetainedWork(context.Background(), w.ID, p)
				if err != nil {
					t.Fatal(err)
				}
				expected := p
				expected.ID, expected.StoreID, expected.UDID, expected.JobID = w.ID, s.identity.ID, s.identity.UDID, "retained-job"
				expected.CompletedAt = p.CompletedAt.UTC()
				expected.Generation.CreatedAt = p.Generation.CreatedAt.UTC()
				expected.Check.CheckedAt = p.Check.CheckedAt.UTC()
				expected.CommittedAt = got.CommittedAt
				expected.Bytes, expected.BytesKnown = int64(len("original metadata")+len("payload\x00bytes")), true
				if got != expected || got.Validate(s.identity) != nil || got.CommittedAt.Location() != time.UTC || got.CommittedAt.Before(start) || got.CommittedAt.After(time.Now().UTC()) {
					t.Fatalf("unexpected inspected point: %+v", got)
				}
				if p != input {
					t.Fatal("caller point changed")
				}
			}
		})
	}
}

func TestInspectRetainedWorkInvalidGeneration(t *testing.T) {
	for _, kind := range []string{"unencrypted", "unknown", "encrypted", "invalid"} {
		t.Run(kind, func(t *testing.T) {
			s, w, p := retainedFixture(t)
			retainedMustNotChange(t, s)
			p.Generation.Kind = kind
			p.Generation.KeybagDigest = strings.Repeat("a", 64)
			if kind == "encrypted" {
				p.Generation.KeybagDigest = "bad-digest"
			}
			got, err := s.InspectRetainedWork(context.Background(), w.ID, p)
			if !errors.Is(err, ErrInvalid) || got != (Point{}) {
				t.Fatalf("invalid generation accepted: %+v, %v", got, err)
			}
			p.Generation.Kind, p.Generation.KeybagDigest = "unencrypted", ""
			if _, err = s.InspectRetainedWork(context.Background(), w.ID, p); err != nil {
				t.Fatal("invalid input poisoned retry", err)
			}
		})
	}
}

func TestInspectRetainedWorkRejectsOtherState(t *testing.T) {
	for _, state := range []string{"revision", "point", "baseline", "other-work", "other-tx", "atomic-tx", "object", "descriptor", "extra-payload-entry", "sealing", "ready", "deleting", "work-point", "wrong-tx-store", "wrong-tx-id", "wrong-identity", "invalid-id", "closed"} {
		t.Run(state, func(t *testing.T) {
			s, w, p := retainedFixture(t)
			full := p
			full.ID, full.StoreID, full.UDID, full.JobID, full.CommittedAt = w.ID, s.identity.ID, s.identity.UDID, "retained-job", time.Now().UTC()
			want := ErrUncertain
			switch state {
			case "revision", "point", "baseline":
				c := s.snapshotUnsafe()
				if state == "revision" {
					c.Revision = 2
				} else if state == "point" {
					c.Points[w.ID] = full
				} else {
					c.Baselines[p.Generation.ID] = w.ID
					want = ErrInvalid
				}
				retainedWriteJSON(t, filepath.Join(s.path, "catalog.json"), c)
			case "other-work", "object":
				dir := "work"
				if state == "object" {
					dir = "objects"
				}
				if err := os.Mkdir(filepath.Join(s.path, dir, strings.Repeat("5", 32)), 0700); err != nil {
					t.Fatal(err)
				}
			case "other-tx", "atomic-tx", "descriptor", "extra-payload-entry":
				path := filepath.Join(s.path, "transactions", strings.Repeat("5", 32)+".json")
				if state == "atomic-tx" {
					path = filepath.Join(s.path, "transactions", ".atomic-retained")
				} else if state == "descriptor" {
					path = filepath.Join(s.path, "descriptors", w.ID+".json")
				} else if state == "extra-payload-entry" {
					path = filepath.Join(w.Parent, "extra")
				}
				retainedWriteJSON(t, path, full)
			case "sealing", "ready", "deleting", "work-point", "wrong-tx-store", "wrong-tx-id":
				tx, err := s.readTransaction(w.ID)
				if err != nil {
					t.Fatal(err)
				}
				want = ErrConflict
				if state == "wrong-tx-store" {
					tx.StoreID, want = strings.Repeat("5", 32), ErrInvalid
				} else if state == "wrong-tx-id" {
					tx.ID, want = strings.Repeat("5", 32), ErrInvalid
				} else {
					tx.Phase, tx.Point = state, &full
					if state == "work-point" {
						tx.Phase, want = "work", ErrInvalid
					}
				}
				retainedWriteJSON(t, filepath.Join(s.path, "transactions", w.ID+".json"), tx)
			case "wrong-identity":
				identity := s.identity
				identity.ID = strings.Repeat("5", 32)
				retainedWriteJSON(t, filepath.Join(s.path, "store.json"), identity)
			case "invalid-id":
				w.ID, want = "../objects", ErrInvalid
			case "closed":
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				want = os.ErrClosed
			}
			retainedMustNotChange(t, s)
			if got, err := s.InspectRetainedWork(context.Background(), w.ID, p); !errors.Is(err, want) || got != (Point{}) {
				t.Fatalf("unexpected result for %s: %+v, %v (want %v)", state, got, err, want)
			}
		})
	}
}

func TestInspectRetainedWorkRejectsLinks(t *testing.T) {
	for _, kind := range []string{"hard", "symbolic", "symbolic-directory"} {
		t.Run(kind, func(t *testing.T) {
			s, w, p := retainedFixture(t)
			target := filepath.Join(w.Directory, "Info.plist")
			link := filepath.Join(w.Directory, "linked")
			var err error
			if kind == "hard" {
				err = os.Link(target, link)
			} else {
				if kind == "symbolic-directory" {
					target = filepath.Join(w.Directory, "ab")
				}
				err = os.Symlink(target, link)
			}
			if err != nil {
				t.Fatal(err)
			}
			retainedMustNotChange(t, s)
			if got, err := s.InspectRetainedWork(context.Background(), w.ID, p); !errors.Is(err, ErrUnsafe) || got != (Point{}) {
				t.Fatalf("link accepted: %+v, %v", got, err)
			}
		})
	}
}

func TestInspectRetainedWorkHonorsWriterLock(t *testing.T) {
	s, w, p := retainedFixture(t)
	retainedMustNotChange(t, s)
	writer, err := s.lockWork(w.ID, syscall.LOCK_SH)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if got, err := s.InspectRetainedWork(context.Background(), w.ID, p); !errors.Is(err, ErrBusy) || got != (Point{}) {
		t.Fatalf("active writer accepted: %+v, %v", got, err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = s.InspectRetainedWork(context.Background(), w.ID, p); err != nil {
		t.Fatal("writer release did not permit inspection", err)
	}
}

// 在每个取消检查点依次取消，覆盖初始扫描、fsync 和复查，避免时序竞争测试。
type retainedCancelContext struct {
	context.Context
	remaining int
	cancel    context.CancelFunc
}

func (c *retainedCancelContext) Err() error {
	c.remaining--
	if c.remaining == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestInspectRetainedWorkCancellation(t *testing.T) {
	s, w, p := retainedFixture(t)
	retainedMustNotChange(t, s)
	for checkpoint := 1; checkpoint <= 100; checkpoint++ {
		ctx, cancel := context.WithCancel(context.Background())
		probe := &retainedCancelContext{Context: ctx, remaining: checkpoint, cancel: cancel}
		got, err := s.InspectRetainedWork(probe, w.ID, p)
		cancel()
		if err == nil {
			if checkpoint < 10 || !got.BytesKnown {
				t.Fatal("tree cancellation checks not exercised")
			}
			t.Logf("cancellation preserved store at all %d checkpoints", checkpoint-1)
			return
		}
		if !errors.Is(err, context.Canceled) || got != (Point{}) {
			t.Fatalf("checkpoint %d: %+v, %v", checkpoint, got, err)
		}
	}
	t.Fatal("inspection never completed after cancellation probes")
}

func TestInspectRetainedWorkHeldTransfersLock(t *testing.T) {
	s, w, p := retainedFixture(t)
	retainedMustNotChange(t, s)
	point, held, err := s.InspectRetainedWorkHeld(context.Background(), w.ID, p)
	if err != nil || held == nil || !point.BytesKnown {
		t.Fatalf("held inspection: %+v %v", point, err)
	}
	defer held.Close()
	if another, err := s.lockWork(w.ID, syscall.LOCK_EX); !errors.Is(err, ErrBusy) {
		if another != nil {
			another.Close()
		}
		t.Fatalf("exclusive lock was released: %v", err)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	another, err := s.lockWork(w.ID, syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	another.Close()
}

func TestInspectRetainedWorkHeldSyncFailureReleasesLock(t *testing.T) {
	for _, checkpoint := range []string{"retained-sync.before", "retained-sync.after"} {
		t.Run(checkpoint, func(t *testing.T) {
			s, w, p := retainedFixture(t)
			retainedMustNotChange(t, s)
			s.step = func(name string) error {
				if name == checkpoint {
					return syscall.EIO
				}
				return nil
			}
			point, held, err := s.InspectRetainedWorkHeld(context.Background(), w.ID, p)
			if !errors.Is(err, syscall.EIO) || held != nil || point != (Point{}) {
				t.Fatalf("sync failure did not stop inspection: %+v %v", point, err)
			}
			s.step = nil
			_, held, err = s.InspectRetainedWorkHeld(context.Background(), w.ID, p)
			if err != nil {
				t.Fatal("failed inspection leaked lock", err)
			}
			held.Close()
		})
	}
}

func TestInspectRetainedWorkHeldDetectsEqualLengthDrift(t *testing.T) {
	s, w, p := retainedFixture(t)
	s.step = func(name string) error {
		if name == "retained-sync.after" {
			return os.WriteFile(filepath.Join(w.Directory, "ab", "payload"), []byte("changed\x00bytes"), 0600)
		}
		return nil
	}
	point, held, err := s.InspectRetainedWorkHeld(context.Background(), w.ID, p)
	if !errors.Is(err, ErrChanged) || held != nil || point != (Point{}) {
		t.Fatalf("equal-length source change accepted: %+v %v", point, err)
	}
}
