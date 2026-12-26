package backupstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// HoldWorkWriter 的目录锁可经 ExtraFiles 传给写入工具；应用退出后仍由
// 存活的子进程持有。只关闭文件，不显式解锁共享的 open file description。
func (s *Store) HoldWorkWriter(id string) (*os.File, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkReady(); err != nil {
		return nil, err
	}
	tx, err := s.readTransaction(id)
	if err != nil {
		return nil, err
	}
	if tx.Phase != "work" {
		return nil, ErrConflict
	}
	return s.lockWork(id, syscall.LOCK_SH)
}

func (s *Store) lockWork(id string, mode int) (*os.File, error) {
	f, err := s.root.OpenFile(filepath.Join("work", id), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.IsDir() {
		f.Close()
		return nil, ErrUnsafe
	}
	if err = syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.Join(ErrBusy, err)
	}
	return f, nil
}

// ScanWork 在单次持读锁下扫描 transactions/，原子返回待封存、待收尾丢弃与普通 work 事务。
func (s *Store) ScanWork() (WorkScan, error) {
	s.opMu.RLock()
	defer s.opMu.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scanWorkLocked()
}

// TryScanWork 在不阻塞等待长写事务的前提下扫描 transactions/；有写事务持锁立即返回 ErrBusy，并发只读探测可共享读锁。
func (s *Store) TryScanWork() (WorkScan, error) {
	if !s.opMu.TryRLock() {
		return WorkScan{}, ErrBusy
	}
	defer s.opMu.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scanWorkLocked()
}

// UncommittedWork 仅列出未进入封存的普通 work 事务。由应用层核对持久引用后回收。
func (s *Store) UncommittedWork() ([]string, error) {
	scan, err := s.ScanWork()
	return scan.Uncommitted, err
}

// SealingWork 列出处于 sealing 阶段的待提交事务，用于保护已完成传输的副本不被误删或覆盖。
func (s *Store) SealingWork() ([]Point, error) {
	scan, err := s.ScanWork()
	return scan.Sealing, err
}

func (s *Store) scanWorkLocked() (WorkScan, error) {
	if err := s.checkReady(); err != nil {
		return WorkScan{}, err
	}
	names, err := s.names("transactions")
	if err != nil {
		return WorkScan{}, err
	}
	var scan WorkScan
	for _, name := range names {
		if strings.HasPrefix(name, ".atomic-") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if name != id+".json" {
			return WorkScan{}, ErrUncertain
		}
		tx, err := s.readTransaction(id)
		if err != nil {
			return WorkScan{}, err
		}
		switch tx.Phase {
		case "work":
			scan.Uncommitted = append(scan.Uncommitted, id)
			if tx.ExplicitDelete {
				scan.PendingDiscard = append(scan.PendingDiscard, id)
			}
		case "sealing":
			if tx.Point != nil {
				scan.Sealing = append(scan.Sealing, *tx.Point)
			}
		}
	}
	return scan, nil
}

// WorkLocation only returns an existing, owned, unpublished writable transaction.
func (s *Store) WorkLocation(id string) (Work, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkReady(); err != nil {
		return Work{}, err
	}
	tx, err := s.readTransaction(id)
	if err != nil {
		return Work{}, err
	}
	if tx.Phase != "work" {
		return Work{}, ErrConflict
	}
	if _, ok := s.catalog.Points[id]; ok {
		return Work{}, ErrConflict
	}
	parent := filepath.Join(s.path, "work", id)
	if err = s.checkObjectShape(filepath.Join("work", id)); err != nil {
		return Work{}, err
	}
	return Work{ID: id, Parent: parent, Directory: filepath.Join(parent, s.identity.UDID)}, nil
}

// ResumeWork 返回仍归属本库、尚未发布的事务，供提交失败后重试。sealing 意图在持有
// 独占写入锁并核对描述符归属后退回 work；数据目录原样保留，从不删除。
// 只回退直接 Commit 留下的意图（transfer_unconfirmed 或旧版 BytesKnown 意图）；
// StageSealing 登记过的封存由 ResumeCommit 续做或 DiscardSealingWork 丢弃，这里返回 ErrConflict。
// 不做目录形状检查：调用方可能尚未把来源移入，提交前 Commit 会再次检查。
func (s *Store) ResumeWork(ctx context.Context, id string) (Work, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkReady(); err != nil {
		return Work{}, err
	}
	if err := ctx.Err(); err != nil {
		return Work{}, err
	}
	tx, err := s.readTransaction(id)
	if err != nil {
		return Work{}, err
	}
	if tx.Phase != "work" && tx.Phase != "sealing" || tx.ExplicitDelete {
		return Work{}, ErrConflict
	}
	if tx.Phase == "sealing" && !tx.Point.BytesKnown && tx.Point.Check.Reason != SealingReasonTransferUnconfirmed {
		return Work{}, ErrConflict
	}
	if _, ok := s.catalog.Points[id]; ok {
		return Work{}, ErrConflict
	}
	if _, err = s.root.Lstat(filepath.Join("objects", id)); !errors.Is(err, os.ErrNotExist) {
		return Work{}, ErrUncertain
	}
	path := filepath.Join("work", id)
	if _, err = s.root.Lstat(path); errors.Is(err, os.ErrNotExist) {
		// 只有 work 意图可能在建目录前中断；封存意图缺目录说明数据去向不明。
		if tx.Phase != "work" {
			return Work{}, ErrUncertain
		}
		if err = s.root.Mkdir(path, 0700); err != nil {
			return Work{}, s.uncertainError(err)
		}
		if err = s.syncDirs("work"); err != nil {
			return Work{}, s.uncertainError(err)
		}
	} else if err != nil {
		return Work{}, err
	}
	writer, err := s.lockWork(id, syscall.LOCK_EX)
	if err != nil {
		return Work{}, err
	}
	defer writer.Close()
	descriptor := filepath.Join("descriptors", id+".json")
	if tx.Phase == "work" {
		if _, err = s.root.Lstat(descriptor); !errors.Is(err, os.ErrNotExist) {
			return Work{}, ErrUncertain
		}
	}
	if tx.Phase == "sealing" {
		var saved Point
		switch err = s.readJSON(descriptor, &saved); {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return Work{}, errors.Join(ErrUncertain, err)
		// 描述符是最终点，意图只存传输证据，两者内容不同，只能核对归属。
		case saved.ID != id || saved.StoreID != s.identity.ID || saved.UDID != s.identity.UDID || saved.JobID != tx.JobID || saved.EpochID != tx.Point.EpochID:
			return Work{}, ErrUncertain
		default:
			if err = s.root.Remove(descriptor); err != nil {
				return Work{}, s.uncertainError(err)
			}
			if err = s.syncDirs("descriptors"); err != nil {
				return Work{}, s.uncertainError(err)
			}
		}
		tx.Phase, tx.Point, tx.SourceStamp = "work", nil, ""
		if err = s.saveTransaction(tx); err != nil {
			return Work{}, s.uncertainError(err)
		}
		if err = s.syncDirs("transactions"); err != nil {
			return Work{}, s.uncertainError(err)
		}
	}
	parent := filepath.Join(s.path, "work", id)
	return Work{ID: id, Parent: parent, Directory: filepath.Join(parent, s.identity.UDID)}, nil
}
func (s *Store) SyncWork(ctx context.Context, id string) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkReady(); err != nil {
		return err
	}
	tx, err := s.readTransaction(id)
	if err != nil {
		return err
	}
	if tx.Phase != "work" {
		return ErrConflict
	}
	return s.syncObject(ctx, filepath.Join("work", id))
}
