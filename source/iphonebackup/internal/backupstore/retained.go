package backupstore

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
)

// InspectRetainedWork 仅预检初始空目录簿中的唯一 work 事务，供保留原件的
// 手工登记使用。允许 Open 后的 uncertain 状态，但不会清除它，也不会发布、
// 恢复或写入任何记录。除同步原数据外不改变磁盘内容；返回值不代表已提交。
func (s *Store) InspectRetainedWork(ctx context.Context, workID string, point Point) (Point, error) {
	p, lock, err := s.InspectRetainedWorkHeld(ctx, workID, point)
	if lock != nil {
		if closeErr := lock.Close(); err == nil {
			err = closeErr
		}
	}
	return p, err
}

// InspectRetainedWorkHeld performs the same inspection but transfers the exclusive
// work-directory flock to the caller on success. Keep both Store and this file
// open through publication; closing the file releases the lock without cleanup.
func (s *Store) InspectRetainedWorkHeld(ctx context.Context, workID string, point Point) (result Point, held *os.File, retErr error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Point{}, nil, os.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return Point{}, nil, err
	}
	if !ValidID(workID) {
		return Point{}, nil, ErrInvalid
	}
	if err := s.checkIdentity(); err != nil {
		return Point{}, nil, err
	}
	if err := s.loadCatalog(); err != nil {
		return Point{}, nil, err
	}
	if s.catalog.Revision != 1 || len(s.catalog.Points) != 0 || len(s.catalog.Baselines) != 0 {
		return Point{}, nil, ErrUncertain
	}
	// 不忽略临时文件或未知条目，也不接纳目录入口的符号链接。
	for _, expected := range []struct{ dir, name string }{
		{"work", workID},
		{"transactions", workID + ".json"},
		{"objects", ""},
		{"descriptors", ""},
	} {
		if err := ctx.Err(); err != nil {
			return Point{}, nil, err
		}
		info, err := s.root.Lstat(expected.dir)
		if err != nil {
			return Point{}, nil, err
		}
		if !info.IsDir() {
			return Point{}, nil, ErrUnsafe
		}
		names, err := s.names(expected.dir)
		if err != nil {
			return Point{}, nil, err
		}
		if expected.name == "" {
			if len(names) != 0 {
				return Point{}, nil, ErrUncertain
			}
		} else if len(names) != 1 || names[0] != expected.name {
			return Point{}, nil, ErrUncertain
		}
	}
	tx, err := s.readTransaction(workID)
	if err != nil {
		return Point{}, nil, err
	}
	if tx.Phase != "work" || tx.Point != nil {
		return Point{}, nil, ErrConflict
	}
	writer, err := s.lockWork(workID, syscall.LOCK_EX)
	if err != nil {
		return Point{}, nil, err
	}
	defer func() {
		if held == nil {
			writer.Close()
		}
	}()
	point.ID, point.StoreID, point.UDID, point.JobID = workID, s.identity.ID, s.identity.UDID, tx.JobID
	point.CompletedAt = point.CompletedAt.UTC()
	point.Generation.CreatedAt = point.Generation.CreatedAt.UTC()
	point.Check.CheckedAt = point.Check.CheckedAt.UTC()
	point.CommittedAt = commitTime(point.CompletedAt)
	if err = point.Validate(s.identity); err != nil {
		return Point{}, nil, err
	}
	path := filepath.Join("work", workID)
	if err = s.checkObjectShape(path); err != nil {
		return Point{}, nil, err
	}
	root, err := s.root.OpenRoot(filepath.Join(path, s.identity.UDID))
	if err != nil {
		return Point{}, nil, err
	}
	stats, statErr := stampTree(ctx, root)
	closeErr := root.Close()
	if statErr != nil {
		return Point{}, nil, statErr
	}
	if closeErr != nil {
		return Point{}, nil, closeErr
	}
	// 目录簿为空，没有可共用文件的其它版本；带其它硬链接的文件一律不接纳。
	if err = s.stage("retained-sync", func() error { return s.syncObjectLinks(ctx, path, false) }); err != nil {
		return Point{}, nil, err
	}
	stamp, err := s.objectStamps(ctx, path)
	if err != nil {
		return Point{}, nil, err
	}
	if !stamp.same(stats) {
		return Point{}, nil, ErrChanged
	}
	if err = ctx.Err(); err != nil {
		return Point{}, nil, err
	}
	point.Bytes, point.BytesKnown = stats.Bytes, true
	return point, writer, nil
}
