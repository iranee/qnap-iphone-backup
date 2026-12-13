package backupstore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"syscall"
)

// PointUsage reports allocated blocks, de-duplicated by (device, inode), so a
// file shared through hard links by several versions is counted once.
type PointUsage struct {
	// AllocatedBytes is every block this version references, shared or not.
	AllocatedBytes int64 `json:"allocated_bytes"`
	// AddedBytes is the blocks first stored by this version in completion order.
	// The sum over all versions equals Usage.TotalBytes.
	AddedBytes int64 `json:"added_bytes"`
	// ExclusiveBytes is the blocks no other name references anywhere: the amount
	// deleting only this version would release.
	ExclusiveBytes int64 `json:"exclusive_bytes"`
}

type Usage struct {
	Revision   uint64
	TotalBytes int64
	Points     map[string]PointUsage
}

const maxUsageEntries = 8_000_000

type usageKey struct{ dev, ino uint64 }

type usageEntry struct {
	bytes  int64
	nlink  uint32
	names  uint32
	points uint32
	first  uint32
	dir    bool
}

// Usage walks every published version once without taking read leases, so
// retention and deletion are never blocked by statistics. A version removed
// during the walk fails the computation; callers recompute when the catalog
// revision differs from Usage.Revision. Clone-shared blocks are counted per
// file, not per extent.
func (s *Store) Usage(ctx context.Context) (Usage, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return Usage{}, os.ErrClosed
	}
	c := s.snapshotUnsafe()
	udid := s.identity.UDID
	s.mu.Unlock()

	order := make([]Point, 0, len(c.Points))
	for _, p := range c.Points {
		order = append(order, p)
	}
	sort.Slice(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if !a.CompletedAt.Equal(b.CompletedAt) {
			return a.CompletedAt.Before(b.CompletedAt)
		}
		if !a.CommittedAt.Equal(b.CommittedAt) {
			return a.CommittedAt.Before(b.CommittedAt)
		}
		return a.ID < b.ID
	})
	usage := Usage{Revision: c.Revision, Points: make(map[string]PointUsage, len(order))}
	entries := make(map[usageKey]usageEntry)
	seen := make(map[usageKey]struct{})
	for index, p := range order {
		if err := ctx.Err(); err != nil {
			return Usage{}, err
		}
		clear(seen)
		root, err := s.root.OpenRoot(filepath.Join("objects", p.ID, udid))
		if err != nil {
			return Usage{}, fmt.Errorf("usage of %s: %w", p.ID, err)
		}
		pu := PointUsage{}
		err = walkTree(ctx, root, func(name string, info os.FileInfo) error {
			st, ok := info.Sys().(*syscall.Stat_t)
			if !ok {
				return fmt.Errorf("no inode for %q: %w", name, ErrUnsafe)
			}
			key := usageKey{dev: uint64(st.Dev), ino: uint64(st.Ino)}
			entry, exists := entries[key]
			if !exists {
				if len(entries) >= maxUsageEntries {
					return ErrCapacity
				}
				entry = usageEntry{bytes: allocatedBytes(info), nlink: uint32(st.Nlink), first: uint32(index), dir: info.IsDir()}
				pu.AddedBytes += entry.bytes
				usage.TotalBytes += entry.bytes
			}
			entry.names++
			if _, dup := seen[key]; !dup {
				seen[key] = struct{}{}
				entry.points++
				pu.AllocatedBytes += entry.bytes
			}
			entries[key] = entry
			return nil
		})
		closeErr := root.Close()
		if err != nil {
			return Usage{}, fmt.Errorf("usage of %s: %w", p.ID, err)
		}
		if closeErr != nil {
			return Usage{}, closeErr
		}
		usage.Points[p.ID] = pu
	}
	// Directories are never shared between versions; a file is exclusive only
	// when every one of its links lives in that single version.
	for _, entry := range entries {
		if entry.points != 1 || !(entry.dir || entry.nlink == entry.names) {
			continue
		}
		id := order[entry.first].ID
		pu := usage.Points[id]
		pu.ExclusiveBytes += entry.bytes
		usage.Points[id] = pu
	}
	return usage, nil
}
