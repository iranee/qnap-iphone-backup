package backupstore

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"testing"
	"time"
)

func transferHold(t *testing.T, s *Store) *TransferHold {
	t.Helper()
	h, err := s.HoldTransfer(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Close(); err != nil {
			t.Error(err)
		}
	})
	return h
}

func transferResult(t *testing.T, fn func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(time.Second):
		t.Fatal("operation did not return promptly")
		return nil
	}
}

func transferProbe(t *testing.T, directory string, busy bool) {
	t.Helper()
	f, err := os.Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if busy {
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Fatalf("expected protected work, got %v", err)
		}
	} else if err != nil {
		t.Fatalf("work lock leaked: %v", err)
	}
}

func transferCommitted(t *testing.T, s *Store) Point {
	t.Helper()
	w, p := preparePoint(t, s)
	p, err := s.Commit(context.Background(), w.ID, p)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTransferExistingLeaseRefused(t *testing.T) {
	s := storeFixture(t)
	p := transferCommitted(t, s)
	lease, err := s.Acquire(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if h, err := s.HoldTransfer(context.Background()); h != nil || !errors.Is(err, ErrBusy) {
		t.Fatalf("existing lease admitted: %v %v", h, err)
	}
	if err = lease.Close(); err != nil {
		t.Fatal(err)
	}
	transferHold(t, s)
}

func TestTransferProtectsWorkAndKeepsIndependentCache(t *testing.T) {
	s := storeFixture(t)
	p := transferCommitted(t, s)
	empty, err := s.NewWork("empty")
	if err != nil {
		t.Fatal(err)
	}
	partial, _ := preparePoint(t, s)
	h := transferHold(t, s)
	if h.Identity != s.identity || h.Directory != s.path || h.Catalog.Points[p.ID] != p {
		t.Fatal("incorrect transfer snapshot")
	}
	for _, w := range []Work{empty, partial} {
		transferProbe(t, w.Parent, true)
	}
	if err = transferResult(t, func() error {
		_, err := s.Acquire(p.ID)
		return err
	}); !errors.Is(err, ErrBusy) {
		t.Fatal("new lease not refused", err)
	}
	if err = transferResult(t, func() error {
		_, err := s.ReadSnapshot()
		return err
	}); !errors.Is(err, ErrBusy) {
		t.Fatal("live read not refused", err)
	}
	if other, err := s.HoldTransfer(context.Background()); other != nil || !errors.Is(err, ErrBusy) {
		t.Fatal("second hold admitted", err)
	}
	h.Identity.UDID = "changed"
	delete(h.Catalog.Points, p.ID)
	h.Catalog.Baselines[p.Generation.ID] = "changed"
	if err = transferResult(t, func() error {
		c, err := s.Snapshot()
		if err != nil {
			return err
		}
		if c.Points[p.ID] != p || c.Baselines[p.Generation.ID] != p.ID || s.identity.UDID != "PHONE" {
			return errors.New("snapshot aliases store")
		}
		delete(c.Points, p.ID)
		cached, ok := s.CachedPoint(p.ID)
		if !ok || cached != p {
			return errors.New("cached point lost")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = h.Close(); err != nil {
		t.Fatal(err)
	}
	for _, w := range []Work{empty, partial} {
		transferProbe(t, w.Parent, false)
	}
	lease, err := s.Acquire(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	lease.Close()
}

func TestTransferChildWriterRefusedWithoutLeakingLocks(t *testing.T) {
	s := storeFixture(t)
	var works []Work
	for range 2 {
		w, err := s.NewWork("child")
		if err != nil {
			t.Fatal(err)
		}
		works = append(works, w)
	}
	sort.Slice(works, func(i, j int) bool { return works[i].ID < works[j].ID })
	writer, err := s.HoldWorkWriter(works[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "printf ready; read answer")
	cmd.ExtraFiles = []*os.File{writer}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { in.Close(); cmd.Wait() }()
	if _, err = io.ReadFull(out, make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if h, err := s.HoldTransfer(ctx); h != nil || !errors.Is(err, ErrBusy) {
			t.Fatal("child writer not protected", err)
		}
		transferProbe(t, works[0].Parent, false)
		transferProbe(t, works[1].Parent, true)
		if _, err = s.ReadSnapshot(); err != nil {
			t.Fatal("failed hold left state set", err)
		}
	}
	if _, err = io.WriteString(in, "done\n"); err != nil {
		t.Fatal(err)
	}
	in.Close()
	if err = cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	transferHold(t, s)
}

func TestTransferInFlightMutatorRefusedPromptly(t *testing.T) {
	s := storeFixture(t)
	w, p := preparePoint(t, s)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	s.step = func(stage string) error {
		if stage == "data.before" {
			close(entered)
			<-release
		}
		return nil
	}
	done := make(chan error, 1)
	go func() { _, err := s.Commit(context.Background(), w.ID, p); done <- err }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal("commit failed before hook", err)
	case <-time.After(5 * time.Second):
		t.Fatal("commit never reached hook")
	}
	if err := transferResult(t, func() error {
		h, err := s.HoldTransfer(context.Background())
		if h != nil {
			h.Close()
		}
		return err
	}); !errors.Is(err, ErrBusy) {
		t.Fatal("in-flight commit not refused", err)
	}
	once.Do(func() { close(release) })
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	transferHold(t, s)
}

func TestTransferMutatorsAndStoreCloseWait(t *testing.T) {
	for _, operation := range []string{"new", "commit", "abort", "recover", "close"} {
		t.Run(operation, func(t *testing.T) {
			s := storeFixture(t)
			w, p := preparePoint(t, s)
			h := transferHold(t, s)
			started, done := make(chan struct{}), make(chan error, 1)
			go func() {
				close(started)
				var err error
				switch operation {
				case "new":
					_, err = s.NewWork("waiting")
				case "commit":
					_, err = s.Commit(context.Background(), w.ID, p)
				case "abort":
					err = s.AbortWork(context.Background(), w.ID)
				case "recover":
					_, err = s.Recover(context.Background())
				case "close":
					err = s.Close()
				}
				done <- err
			}()
			<-started
			select {
			case err := <-done:
				t.Fatal("operation passed active hold", err)
			case <-time.After(30 * time.Millisecond):
			}
			transferProbe(t, w.Parent, true)
			if err := h.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("operation did not resume after close")
			}
		})
	}
}

func TestTransferRetireRejectsQueuedOperationsWithoutChangingSource(t *testing.T) {
	for _, operation := range []string{"new", "commit", "abort", "recover", "writer", "close"} {
		t.Run(operation, func(t *testing.T) {
			s := storeFixture(t)
			point := transferCommitted(t, s)
			work, candidate := preparePoint(t, s)
			h := transferHold(t, s)
			before, err := ContentManifest(context.Background(), s.path)
			if err != nil {
				t.Fatal(err)
			}
			started, done := make(chan struct{}), make(chan error, 1)
			go func() {
				close(started)
				var err error
				switch operation {
				case "new":
					_, err = s.NewWork("stale")
				case "commit":
					_, err = s.Commit(context.Background(), work.ID, candidate)
				case "abort":
					err = s.AbortWork(context.Background(), work.ID)
				case "recover":
					_, err = s.Recover(context.Background())
				case "writer":
					var writer *os.File
					writer, err = s.HoldWorkWriter(work.ID)
					if writer != nil {
						_ = writer.Close()
					}
				case "close":
					err = s.Close()
				}
				done <- err
			}()
			<-started
			select {
			case err := <-done:
				t.Fatal("旧操作越过迁移锁", err)
			case <-time.After(30 * time.Millisecond):
			}
			if err = h.Retire(); err != nil {
				t.Fatal(err)
			}
			select {
			case err = <-done:
				if operation == "close" {
					if err != nil {
						t.Fatal(err)
					}
				} else if !errors.Is(err, os.ErrClosed) {
					t.Fatalf("旧操作未被关闭状态拒绝: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("封退存储后旧操作仍阻塞")
			}
			if _, err = s.Acquire(point.ID); !errors.Is(err, os.ErrClosed) {
				t.Fatal("旧存储仍可建立读租约", err)
			}
			if _, err = s.Snapshot(); !errors.Is(err, os.ErrClosed) {
				t.Fatal("旧存储仍发布快照", err)
			}
			if _, ok := s.CachedPoint(point.ID); ok {
				t.Fatal("旧存储仍发布缓存")
			}
			if err = h.Close(); err != nil {
				t.Fatal(err)
			}
			if err = h.Retire(); err != nil {
				t.Fatal("重复封退失败", err)
			}
			transferProbe(t, work.Parent, false)
			if err = VerifyContentManifest(context.Background(), s.path, before); err != nil {
				t.Fatal("封退改变了源内容", err)
			}
			reopened, err := Open(s.path, s.identity.UDID, s.identity.ID)
			if err != nil {
				t.Fatal("封退泄漏了存储锁", err)
			}
			if err = reopened.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTransferRetireAfterReleaseDoesNotClaimRetirement(t *testing.T) {
	s := storeFixture(t)
	h := transferHold(t, s)
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if err := h.Retire(); !errors.Is(err, ErrInvalid) {
		t.Fatal("已释放的迁移锁不能再封退存储", err)
	}
	if _, err := s.ReadSnapshot(); err != nil {
		t.Fatal("错误封退改变了存储状态", err)
	}
}

// Cancel deterministically once acquisition has locked the first work directory.
type transferCancelOnLock struct {
	context.Context
	probe  *os.File
	cancel context.CancelFunc
}

func (c transferCancelOnLock) Err() error {
	if c.Context.Err() == nil {
		err := syscall.Flock(int(c.probe.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			c.cancel()
		} else if err == nil {
			_ = syscall.Flock(int(c.probe.Fd()), syscall.LOCK_UN)
		}
	}
	return c.Context.Err()
}

func TestTransferCancellation(t *testing.T) {
	t.Run("before", func(t *testing.T) {
		s := storeFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if h, err := s.HoldTransfer(ctx); h != nil || !errors.Is(err, context.Canceled) {
			t.Fatal("cancellation ignored", err)
		}
		transferHold(t, s)
	})
	t.Run("during", func(t *testing.T) {
		s := storeFixture(t)
		w, err := s.NewWork("cancel")
		if err != nil {
			t.Fatal(err)
		}
		probe, err := os.Open(w.Parent)
		if err != nil {
			t.Fatal(err)
		}
		defer probe.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h, err := s.HoldTransfer(transferCancelOnLock{ctx, probe, cancel})
		if h != nil || !errors.Is(err, context.Canceled) {
			t.Fatal("mid-acquisition cancellation ignored", err)
		}
		transferProbe(t, w.Parent, false)
		transferHold(t, s)
	})
	t.Run("after-does-not-unlock", func(t *testing.T) {
		s := storeFixture(t)
		w, err := s.NewWork("copy")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h, err := s.HoldTransfer(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		cancel()
		transferProbe(t, w.Parent, true)
		if _, err = s.Acquire(w.ID); !errors.Is(err, ErrBusy) {
			t.Fatal("cancelled active hold released readers", err)
		}
		if err = h.Close(); err != nil {
			t.Fatal(err)
		}
		transferProbe(t, w.Parent, false)
	})
}

func TestTransferRejectsUnrecoveredTransactions(t *testing.T) {
	for _, phase := range []string{"ready", "sealing", "deleting", "metadata", "unknown"} {
		t.Run(phase, func(t *testing.T) {
			s := storeFixture(t)
			w, p := preparePoint(t, s)
			p.ID, p.StoreID, p.UDID, p.JobID = w.ID, s.identity.ID, s.identity.UDID, "test-job"
			p.CommittedAt = time.Now().UTC()
			tx := transaction{Schema: 1, ID: w.ID, StoreID: s.identity.ID, JobID: p.JobID, Phase: phase, Point: &p}
			if phase == "metadata" {
				previous := p
				tx.Previous, tx.Revision = &previous, s.catalog.Revision
			}
			if err := s.saveTransaction(tx); err != nil {
				t.Fatal(err)
			}
			if h, err := s.HoldTransfer(context.Background()); h != nil || !errors.Is(err, ErrUncertain) {
				t.Fatal("unrecovered transaction accepted", err)
			}
			transferProbe(t, w.Parent, false)
			tx.Phase, tx.Point, tx.Previous, tx.Revision = "work", nil, nil, 0
			if err := s.saveTransaction(tx); err != nil {
				t.Fatal(err)
			}
			transferHold(t, s)
		})
	}
}

func TestTransferRejectsUnknownInventoryWithoutMutation(t *testing.T) {
	for _, kind := range []string{"transaction-name", "atomic-transaction", "malformed", "foreign-store", "unknown-field", "work-fields", "missing-work", "unknown-work", "work-file", "work-link", "udid-file", "udid-link", "wrong-child", "extra-child", "object-conflict", "descriptor-conflict"} {
		t.Run(kind, func(t *testing.T) {
			s := storeFixture(t)
			w, err := s.NewWork("inventory")
			if err != nil {
				t.Fatal(err)
			}
			bad := w.Parent
			switch kind {
			case "transaction-name", "atomic-transaction":
				name := "unknown"
				if kind == "atomic-transaction" {
					name = ".atomic-leftover"
				}
				bad = filepath.Join(s.path, "transactions", name)
				err = os.WriteFile(bad, []byte("evidence"), 0600)
			case "malformed", "foreign-store", "unknown-field", "work-fields":
				bad = filepath.Join(s.path, "transactions", w.ID+".json")
				if kind == "malformed" {
					err = os.WriteFile(bad, []byte("not json"), 0600)
				} else if kind == "unknown-field" {
					err = s.writeJSON(filepath.Join("transactions", w.ID+".json"), map[string]any{"unknown": true})
				} else {
					tx, readErr := s.readTransaction(w.ID)
					if readErr != nil {
						t.Fatal(readErr)
					}
					if kind == "foreign-store" {
						tx.StoreID = "00000000000000000000000000000000"
					} else {
						tx.Revision = 1
					}
					err = s.saveTransaction(tx)
				}
			case "missing-work", "work-file", "work-link":
				err = os.Remove(w.Parent)
				if err == nil && kind == "work-file" {
					err = os.WriteFile(bad, []byte("evidence"), 0600)
				}
				if err == nil && kind == "work-link" {
					err = os.Symlink(t.TempDir(), bad)
				}
			case "unknown-work":
				bad = filepath.Join(s.path, "work", "00000000000000000000000000000000")
				err = os.Mkdir(bad, 0700)
			case "udid-file":
				bad = w.Directory
				err = os.WriteFile(bad, []byte("evidence"), 0600)
			case "udid-link":
				bad = w.Directory
				err = os.Symlink(t.TempDir(), bad)
			case "wrong-child", "extra-child":
				bad = filepath.Join(w.Parent, "unknown")
				err = os.Mkdir(bad, 0700)
				if err == nil && kind == "extra-child" {
					err = os.Mkdir(w.Directory, 0700)
				}
			case "object-conflict":
				bad = filepath.Join(s.path, "objects", w.ID)
				err = os.Mkdir(bad, 0700)
			case "descriptor-conflict":
				bad = filepath.Join(s.path, "descriptors", w.ID+".json")
				err = os.WriteFile(bad, []byte("evidence"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			before, statErr := os.Lstat(bad)
			var content []byte
			if statErr == nil && before.Mode().IsRegular() {
				content, err = os.ReadFile(bad)
				if err != nil {
					t.Fatal(err)
				}
			}
			if h, err := s.HoldTransfer(context.Background()); h != nil || err == nil {
				t.Fatal("unknown inventory accepted", err)
			}
			after, afterErr := os.Lstat(bad)
			if statErr != nil {
				if !errors.Is(statErr, os.ErrNotExist) || !errors.Is(afterErr, os.ErrNotExist) {
					t.Fatal("missing work changed", statErr, afterErr)
				}
			} else {
				if afterErr != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
					t.Fatal("evidence modified", afterErr)
				}
				if before.Mode().IsRegular() {
					got, err := os.ReadFile(bad)
					if err != nil || string(got) != string(content) {
						t.Fatal("evidence contents changed", err)
					}
				}
			}
			if info, err := os.Lstat(w.Parent); err == nil && info.IsDir() {
				transferProbe(t, w.Parent, false)
			}
			if _, err = s.ReadSnapshot(); err != nil {
				t.Fatal("failed hold left state set", err)
			}
			if err = transferResult(t, s.Close); err != nil {
				t.Fatal("failed hold leaked operation lock", err)
			}
		})
	}
}

func TestTransferCloseConcurrentAndIdempotent(t *testing.T) {
	s := storeFixture(t)
	w, err := s.NewWork("close")
	if err != nil {
		t.Fatal(err)
	}
	h := transferHold(t, s)
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if err := h.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	transferProbe(t, w.Parent, false)
	next := transferHold(t, s)
	if err = h.Close(); err != nil {
		t.Fatal(err)
	}
	transferProbe(t, w.Parent, true)
	if _, err = s.ReadSnapshot(); !errors.Is(err, ErrBusy) {
		t.Fatal("old close released new hold", err)
	}
	if err = next.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestTransferCloseErrorMarksUncertain(t *testing.T) {
	s := storeFixture(t)
	w, err := s.NewWork("close-error")
	if err != nil {
		t.Fatal(err)
	}
	h, err := s.HoldTransfer(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err = h.work[0].Close(); err != nil {
		t.Fatal(err)
	}
	first := h.Close()
	if !errors.Is(first, ErrUncertain) || !errors.Is(first, os.ErrClosed) || h.Close() != first {
		t.Fatal("close failure not retained", first)
	}
	transferProbe(t, w.Parent, false)
	if _, err = s.ReadSnapshot(); !errors.Is(err, ErrUncertain) {
		t.Fatal("close failure did not require recovery", err)
	}
	if err = transferResult(t, s.Close); err != nil {
		t.Fatal(err)
	}
}
