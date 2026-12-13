package backupstore

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
)

// TransferHold 固定存储及合作写者；快照独立，Directory 仅在 Close 前受保护。
// 不可复制此值；调用方须在全部复制操作结束后关闭它。
type TransferHold struct {
	Identity  Identity
	Catalog   Catalog
	Directory string

	store    *Store
	work     []*os.File
	once     sync.Once
	err      error
	retired  bool
	released bool
}

// HoldTransfer 不等待读者或在途事务；成功后取消 ctx 不会提前解除保护。
func (s *Store) HoldTransfer(ctx context.Context) (_ *TransferHold, retErr error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !s.opMu.TryLock() {
		return nil, ErrBusy
	}
	s.mu.Lock()
	err := s.checkReady()
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && len(s.leases) > 0 {
		err = ErrBusy
	}
	if err != nil {
		s.mu.Unlock()
		s.opMu.Unlock()
		return nil, err
	}
	h := &TransferHold{Identity: s.identity, Catalog: s.snapshotUnsafe(), Directory: s.path, store: s}
	s.transferHeld = true
	s.mu.Unlock()
	ok := false
	defer func() {
		if !ok {
			retErr = errors.Join(retErr, h.Close())
		}
	}()
	if err = s.holdTransferWork(ctx, h); err != nil {
		return nil, err
	}
	if err = s.checkIdentity(); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	ok = true
	return h, nil
}

func (s *Store) holdTransferWork(ctx context.Context, h *TransferHold) error {
	names, err := s.transferNames(ctx, "transactions")
	if err != nil {
		return err
	}
	known := make(map[string]bool, len(names))
	for _, name := range names {
		if err = ctx.Err(); err != nil {
			return err
		}
		id := strings.TrimSuffix(name, ".json")
		if name != id+".json" || !ValidID(id) {
			return ErrUncertain
		}
		tx, err := s.readTransaction(id)
		if err != nil {
			return errors.Join(ErrUncertain, err)
		}
		if tx.Phase != "work" || tx.Point != nil || tx.Previous != nil || tx.Revision != 0 || tx.SourceStamp != "" || tx.ExplicitDelete {
			return ErrUncertain
		}
		if _, exists := h.Catalog.Points[id]; exists {
			return ErrUncertain
		}
		for _, path := range []string{filepath.Join("objects", id), filepath.Join("descriptors", id+".json")} {
			if _, err = s.root.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				return errors.Join(ErrUncertain, err)
			}
		}
		known[id] = true
	}
	names, err = s.transferNames(ctx, "work")
	if err != nil {
		return err
	}
	if len(names) != len(known) {
		return ErrUncertain
	}
	for _, id := range names {
		if err = ctx.Err(); err != nil {
			return err
		}
		if !known[id] {
			return ErrUncertain
		}
		f, err := s.lockWork(id, syscall.LOCK_EX)
		if err != nil {
			return err
		}
		h.work = append(h.work, f)
		if err = s.transferWorkShape(id, f); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (s *Store) transferWorkShape(id string, f *os.File) error {
	path := filepath.Join("work", id)
	held, err := f.Stat()
	if err != nil {
		return err
	}
	linked, err := s.root.Lstat(path)
	if err != nil || !linked.IsDir() || !os.SameFile(held, linked) {
		return errors.Join(ErrUncertain, err)
	}
	names, err := f.Readdirnames(2)
	if err != nil && err != io.EOF {
		return err
	}
	// NewWork 尚未创建 UDID 子目录时，空目录同样合法。
	if len(names) == 0 {
		return nil
	}
	if len(names) != 1 || names[0] != s.identity.UDID {
		return ErrUncertain
	}
	info, err := s.root.Lstat(filepath.Join(path, names[0]))
	if err != nil || !info.IsDir() {
		return errors.Join(ErrUncertain, err)
	}
	return nil
}

func (s *Store) transferNames(ctx context.Context, path string) (_ []string, retErr error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := s.root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	info, err := f.Stat()
	if err != nil || !info.IsDir() {
		return nil, errors.Join(ErrUnsafe, err)
	}
	var names []string
	for {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		batch, err := f.Readdirnames(256)
		names = append(names, batch...)
		if len(names) > 100000 {
			return nil, ErrCapacity
		}
		if err == io.EOF {
			sort.Strings(names)
			return names, ctx.Err()
		}
		if err != nil {
			return nil, err
		}
	}
}

// Close 只关闭自身句柄；全部 work 锁释放后才允许新读写及存储关闭。
func (h *TransferHold) Close() error {
	return h.close(false)
}

// Retire 在释放迁移锁前关闭旧存储，阻止已排队的旧句柄操作重新写入来源。
func (h *TransferHold) Retire() error {
	err := h.close(true)
	if !h.retired {
		return errors.Join(ErrInvalid, err)
	}
	return err
}

func (h *TransferHold) close(retire bool) error {
	h.once.Do(func() {
		var err error
		for i := len(h.work) - 1; i >= 0; i-- {
			err = errors.Join(err, h.work[i].Close())
		}
		h.work = nil
		s := h.store
		s.mu.Lock()
		if err != nil {
			h.err = s.uncertainError(err)
		}
		if retire {
			h.err = errors.Join(h.err, s.closeUnsafe())
			h.retired = s.closed
		}
		h.released = true
		s.transferHeld = false
		s.mu.Unlock()
		s.opMu.Unlock()
	})
	return h.err
}
