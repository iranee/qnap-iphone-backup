package backupstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestResumeWorkRetriesSealingWithoutReplacingData(t *testing.T) {
	for _, stage := range []string{"data.before", "data.after", "descriptor.before", "descriptor.after", "ready.before"} {
		for _, restart := range []bool{false, true} {
			name := stage + map[bool]string{false: "/recover", true: "/restart"}[restart]
			t.Run(name, func(t *testing.T) {
				ctx := context.Background()
				s := storeFixture(t)
				w, p := preparePoint(t, s)
				original, err := os.Stat(filepath.Join(w.Directory, "Info.plist"))
				if err != nil {
					t.Fatal(err)
				}
				s.step = func(name string) error {
					if name == stage {
						return errors.New("injected sealing failure")
					}
					return nil
				}
				if _, err = s.Commit(ctx, w.ID, p); !errors.Is(err, ErrUncertain) {
					t.Fatal("sealing fault not reached", err)
				}
				s.step = nil
				if _, err = s.ResumeWork(ctx, w.ID); !errors.Is(err, ErrUncertain) {
					t.Fatal("resumed before recovery", err)
				}
				if restart {
					path, id := s.path, s.identity.ID
					if err = s.Close(); err != nil {
						t.Fatal(err)
					}
					s, err = Open(path, "PHONE", id)
					if err != nil {
						t.Fatal(err)
					}
					defer s.Close()
				}
				if _, err = s.Recover(ctx); err != nil {
					t.Fatal(err)
				}
				resumed, err := s.ResumeWork(ctx, w.ID)
				if err != nil || resumed != w {
					t.Fatal("did not resume the same work", resumed, err)
				}
				if _, err = s.root.Lstat(filepath.Join("descriptors", w.ID+".json")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("sealing descriptor not removed", err)
				}
				if tx, err := s.readTransaction(w.ID); err != nil || tx.Phase != "work" || tx.Point != nil || tx.SourceStamp != "" {
					t.Fatal("work intent not reset", tx, err)
				}
				if _, err = s.ResumeWork(ctx, w.ID); err != nil {
					t.Fatal("resume not idempotent", err)
				}
				point, err := s.Commit(ctx, w.ID, p)
				if err != nil {
					t.Fatal(err)
				}
				lease, err := s.Acquire(point.ID)
				if err != nil {
					t.Fatal(err)
				}
				defer lease.Close()
				info, err := lease.Root.Stat("Info.plist")
				if err != nil || !os.SameFile(original, info) {
					t.Fatal("retry replaced the original file", err)
				}
				data, err := readLeaseFile(lease, "Info.plist")
				if err != nil || string(data) != "original" {
					t.Fatal("retry lost the original bytes", err)
				}
				catalog, err := s.Snapshot()
				if err != nil || len(catalog.Points) != 1 {
					t.Fatal("retry duplicated point", err)
				}
				if _, err = s.ResumeWork(ctx, w.ID); err == nil {
					t.Fatal("published point resumed as work")
				}
			})
		}
	}
}

func TestResumeWorkChecksWriterAndDescriptorBeforeRollback(t *testing.T) {
	s := storeFixture(t)
	w, p := preparePoint(t, s)
	s.step = func(name string) error {
		if name == "descriptor.after" {
			return errors.New("injected stop after descriptor")
		}
		return nil
	}
	ctx := context.Background()
	if _, err := s.Commit(ctx, w.ID, p); !errors.Is(err, ErrUncertain) {
		t.Fatal(err)
	}
	s.step = nil
	if _, err := s.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	tx, err := s.readTransaction(w.ID)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := os.Open(w.Parent)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err = syscall.Flock(int(writer.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ResumeWork(ctx, w.ID); !errors.Is(err, ErrBusy) {
		t.Fatal("live writer allowed rollback", err)
	}
	writer.Close()
	descriptor := filepath.Join("descriptors", w.ID+".json")
	changed := *tx.Point
	changed.Pinned = !changed.Pinned
	if err = s.writeJSON(descriptor, changed); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ResumeWork(ctx, w.ID); !errors.Is(err, ErrUncertain) {
		t.Fatal("mismatched descriptor allowed rollback", err)
	}
	var saved Point
	if err = s.readJSON(descriptor, &saved); err != nil || saved != changed {
		t.Fatal("mismatched descriptor was removed or rewritten", err)
	}
	if current, err := s.readTransaction(w.ID); err != nil || current.Phase != "sealing" || *current.Point != *tx.Point {
		t.Fatal("failed resume changed sealing intent", err)
	}
	if data, err := os.ReadFile(filepath.Join(w.Directory, "Info.plist")); err != nil || string(data) != "original" {
		t.Fatal("failed resume changed the only source", err)
	}
	if err = s.writeJSON(descriptor, *tx.Point); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ResumeWork(ctx, w.ID); err != nil {
		t.Fatal("matching descriptor did not resume", err)
	}
	if _, err = s.Commit(ctx, w.ID, p); err != nil {
		t.Fatal(err)
	}
}

func TestNewWorkWithIDDoesNotAdoptExistingData(t *testing.T) {
	s := storeFixture(t)
	if _, err := s.NewWorkWithID("registered-migration", "../escape"); !errors.Is(err, ErrInvalid) {
		t.Fatal("unsafe ID accepted", err)
	}
	id, err := NewID()
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.NewWorkWithID("registered-migration", id)
	if err != nil || w.ID != id {
		t.Fatal("registered ID not used", err)
	}
	if _, err = s.NewWorkWithID("registered-migration", id); !errors.Is(err, ErrConflict) {
		t.Fatal("existing transaction adopted", err)
	}
	// work 意图已落盘、空目录还没建立时中断，可恢复原 ID；不会移动或删除来源。
	if err = os.Remove(w.Parent); err != nil {
		t.Fatal(err)
	}
	if resumed, err := s.ResumeWork(context.Background(), id); err != nil || resumed != w {
		t.Fatal("missing empty work did not resume", err)
	}
	for _, dir := range []string{"work", "objects", "descriptors"} {
		t.Run(dir, func(t *testing.T) {
			id, err := NewID()
			if err != nil {
				t.Fatal(err)
			}
			name := id
			if dir == "descriptors" {
				name += ".json"
			}
			path := filepath.Join(s.path, dir, name)
			if err = os.WriteFile(path, []byte("unowned"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err = s.NewWorkWithID("registered-migration", id); !errors.Is(err, ErrConflict) {
				t.Fatal("unowned entry adopted", err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "unowned" {
				t.Fatal("unowned data altered", err)
			}
		})
	}
}
