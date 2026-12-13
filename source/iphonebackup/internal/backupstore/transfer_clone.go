package backupstore

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
)

// Clone creates an unpublished, independent store; it never changes a registry.
// The caller must keep this valid hold open (and must not concurrently Close it)
// until Clone returns. Public hold snapshots are deliberately not trusted.
// The destination leaf must not exist and its parent must already exist outside
// the source, including filesystem aliases. Only ordinary files/directories are
// accepted. All new modes are 0755 subject to umask; no ownership, timestamps or
// permissions are copied. Failures leave the partial destination for inspection.
// clearCredentials removes references/verification, not encryption facts or data.
// Local I/O is bounded by the content-manifest limits; cancellation interrupts
// the owned pipe, but cannot interrupt a filesystem syscall blocked in the kernel.
func (h *TransferHold) Clone(ctx context.Context, destination, newStoreID string, clearCredentials bool) (*Store, error) {
	return h.clone(ctx, destination, newStoreID, clearCredentials, nil)
}

// CloneLinked 与 Clone 相同，但各单元优先以硬链接建立：不复制数据，各版本之间原有的
// 共用也随之保留。某个单元不能链接时只有它退回复制。linked 表示至少有一个单元用了
// 硬链接。调用方保证此后两处都只按“先移除旧名再新建”写入，否则改写会穿透到另一处。
func (h *TransferHold) CloneLinked(ctx context.Context, destination, newStoreID string, clearCredentials bool) (store *Store, linked bool, err error) {
	store, err = h.cloneMode(ctx, destination, newStoreID, clearCredentials, &linked, nil)
	return store, linked, err
}

// step is a per-call fault-injection seam, never a global or source-store hook.
func (h *TransferHold) clone(ctx context.Context, destination, newStoreID string, clearCredentials bool, step func(string) error) (*Store, error) {
	return h.cloneMode(ctx, destination, newStoreID, clearCredentials, nil, step)
}

// usedLink 非空时启用硬链接模式，并回报是否真的用上。
func (h *TransferHold) cloneMode(ctx context.Context, destination, newStoreID string, clearCredentials bool, usedLink *bool, step func(string) error) (result *Store, retErr error) {
	defer func() {
		if retErr != nil && result != nil {
			retErr = errors.Join(retErr, result.Close())
			result = nil
		}
	}()
	stage := func(name string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if step != nil {
			return step(name)
		}
		return nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if h == nil || h.store == nil || !ValidID(newStoreID) || destination == "" {
		return nil, ErrInvalid
	}
	s := h.store
	s.mu.Lock()
	valid := !h.released && s.transferHeld && !s.closed && !s.uncertain
	identity, catalog := s.identity, s.snapshotUnsafe()
	s.mu.Unlock()
	if !valid {
		return nil, ErrBusy
	}
	if newStoreID == identity.ID {
		return nil, ErrInvalid
	}
	plan, err := cloneInventory(ctx, s, catalog)
	if err != nil {
		return nil, err
	}
	// HoldTransfer locks work in sorted ID order. Check the held inode, not a
	// second flock, and do not reuse the already-consumed directory read cursor.
	if len(h.work) != len(plan.transactions) {
		return nil, ErrChanged
	}
	for i, tx := range plan.transactions {
		held, e := h.work[i].Stat()
		linked, le := s.root.Lstat(filepath.Join("work", tx.ID))
		if e != nil || le != nil || !os.SameFile(held, linked) {
			return nil, errors.Join(ErrChanged, e, le)
		}
	}
	// 建立硬链接会改来源文件的变更时间，链接模式下来源的前后印记不能含它。
	stampSource, tryLink := stampContentTree, usedLink != nil
	if tryLink {
		stampSource = stampLinkTree
	}
	before, err := stampSource(ctx, s.root)
	if err != nil {
		return nil, err
	}
	destination, err = filepath.Abs(destination)
	if err != nil {
		return nil, err
	}
	parentPath, err := filepath.EvalSymlinks(filepath.Dir(destination))
	if err != nil {
		return nil, err
	}
	destination = filepath.Join(parentPath, filepath.Base(destination))
	parent, err := openSafeRoot(parentPath)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	parentInfo, err := parent.Stat(".")
	if err != nil {
		return nil, err
	}
	if err = cloneOutsideSource(ctx, s, destination, parentPath, parentInfo); err != nil {
		return nil, err
	}
	if err = stage("create"); err != nil {
		return nil, err
	}
	base := filepath.Base(destination)
	if err = parent.Mkdir(base, 0755); err != nil {
		return nil, err
	}
	initial, err := parent.Lstat(base)
	if err != nil || !initial.IsDir() {
		return nil, errors.Join(ErrChanged, err)
	}
	root, err := parent.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	target := &Store{path: destination, root: root, identity: identity, leases: map[string]int{}}
	defer func() { retErr = errors.Join(retErr, target.Close()) }()
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(initial, actual) {
		return nil, errors.Join(ErrChanged, err)
	}
	target.identity.ID = newStoreID
	next := catalog
	next.Points, next.Baselines = maps.Clone(catalog.Points), maps.Clone(catalog.Baselines)
	next.StoreID = newStoreID
	for id, p := range next.Points {
		p.StoreID = newStoreID
		if clearCredentials {
			p.Generation.CredentialRef, p.Generation.CredentialVerified = "", false
		}
		next.Points[id] = p
	}
	if err = next.Validate(target.identity); err != nil {
		return nil, err
	}
	target.setCatalog(next)
	parents := map[string]os.FileInfo{".": initial}
	for _, dir := range []string{"objects", "work", "descriptors", "transactions"} {
		if err = root.Mkdir(dir, 0755); err != nil {
			return nil, err
		}
		parents[dir], err = root.Lstat(dir)
		if err != nil {
			return nil, err
		}
	}
	target.lock, err = root.OpenFile("lock", os.O_CREATE|os.O_EXCL|os.O_RDWR|syscall.O_NOFOLLOW, 0755)
	if err != nil {
		return nil, err
	}
	if err = target.lockStore(); err != nil {
		return nil, err
	}
	if err = target.lock.Sync(); err != nil {
		return nil, err
	}
	if err = stage("created"); err != nil {
		return nil, err
	}
	// Keep only a fixed-size digest per unit; never accumulate all manifests or
	// archive bytes. A unit includes its UDID directory, so nested _unback_ and
	// .iosbackup-unback-* are data, not silently excluded derived root entries.
	digests := make(map[string][sha256.Size]byte, len(plan.units))
	linked := make(map[string]bool, len(plan.units))
	for _, unit := range plan.units {
		if err = cloneParents(root, parents); err != nil {
			return nil, err
		}
		source := filepath.Join(s.path, unit)
		if tryLink {
			e := LinkContentTree(ctx, source, filepath.Join(destination, unit))
			if e == nil {
				if digests[unit], err = LinkTreeDigest(ctx, source); err != nil {
					return nil, err
				}
				linked[unit], *usedLink = true, true
				if err = stage("copied:" + unit); err != nil {
					return nil, err
				}
				continue
			}
			if !errors.Is(e, ErrLinkUnavailable) {
				return nil, fmt.Errorf("clone %s: %w", unit, e)
			}
			// 跨文件系统等整体不可用的情况，后面的单元不再尝试。
			tryLink = !linkUnavailable(e)
		}
		files, e := ContentManifest(ctx, source)
		if e != nil {
			return nil, e
		}
		digests[unit], err = cloneManifestDigest(ctx, files)
		if err != nil {
			return nil, err
		}
		if err = cloneContent(ctx, source, filepath.Join(destination, unit), files); err != nil {
			return nil, fmt.Errorf("clone %s: %w", unit, err)
		}
		if err = stage("copied:" + unit); err != nil {
			return nil, err
		}
	}
	if err = cloneParents(root, parents); err != nil {
		return nil, err
	}
	for _, p := range next.Points {
		if err = cloneWriteJSON(ctx, root, filepath.Join("descriptors", p.ID+".json"), p); err != nil {
			return nil, err
		}
	}
	for _, tx := range plan.transactions {
		tx.StoreID = newStoreID
		if err = cloneWriteJSON(ctx, root, filepath.Join("transactions", tx.ID+".json"), tx); err != nil {
			return nil, err
		}
	}
	if err = cloneWriteJSON(ctx, root, "catalog.json", next); err != nil {
		return nil, err
	}
	if err = cloneWriteJSON(ctx, root, "store.json", target.identity); err != nil {
		return nil, err
	}
	if err = stage("metadata"); err != nil {
		return nil, err
	}
	targetBefore, err := stampContentTree(ctx, root)
	if err != nil {
		return nil, err
	}
	// Rehash both sides after ALL units and metadata have been written. Earlier
	// units changing while a later one is copied must not escape verification.
	for _, unit := range plan.units {
		for _, path := range []string{filepath.Join(s.path, unit), filepath.Join(destination, unit)} {
			if linked[unit] {
				digest, e := LinkTreeDigest(ctx, path)
				if e != nil || digest != digests[unit] {
					return nil, errors.Join(ErrChanged, e)
				}
				continue
			}
			files, e := ContentManifest(ctx, path)
			if e != nil {
				return nil, e
			}
			digest, e := cloneManifestDigest(ctx, files)
			if e != nil || digest != digests[unit] {
				return nil, errors.Join(ErrChanged, e)
			}
		}
	}
	verify := func(candidate *Store) error {
		if err := cloneParents(candidate.root, parents); err != nil {
			return err
		}
		got, err := cloneInventory(ctx, candidate, next)
		if err != nil {
			return err
		}
		if !slices.Equal(plan.units, got.units) || len(got.transactions) != len(plan.transactions) {
			return ErrChanged
		}
		for i, tx := range plan.transactions {
			tx.StoreID = newStoreID
			if tx != got.transactions[i] {
				return ErrChanged
			}
		}
		return contentArchiveRootIdentity(parentPath, parentInfo)
	}
	if err = verify(target); err != nil {
		return nil, err
	}
	for name, info := range parents {
		if err = syncContentArchiveDirectory(root, name, info); err != nil {
			return nil, err
		}
	}
	if err = syncContentArchiveDirectory(parent, ".", parentInfo); err != nil {
		return nil, err
	}
	if err = stage("verified"); err != nil {
		return nil, err
	}
	// Actually exercise Open+Recover, not just assert that they would work.
	// The exact work-only transaction set prevents Recover publishing/deleting.
	if err = target.Close(); err != nil {
		return nil, err
	}
	result, err = Open(destination, identity.UDID, newStoreID)
	if err != nil {
		return nil, err
	}
	if err = verify(result); err != nil {
		return result, err
	}
	report, err := result.Recover(ctx)
	if err != nil {
		return result, err
	}
	if len(report.Recovered) != 0 || len(report.Unclaimed) != 0 || len(report.Uncommitted) != len(plan.transactions) {
		return result, ErrUncertain
	}
	if err = stage("recovered"); err != nil {
		return result, err
	}
	if err = verify(result); err != nil {
		return result, err
	}
	latest, err := cloneInventory(ctx, s, catalog)
	if err != nil {
		return result, err
	}
	if !slices.Equal(plan.units, latest.units) || !slices.Equal(plan.transactions, latest.transactions) {
		return result, ErrChanged
	}
	after, err := stampSource(ctx, s.root)
	if err != nil || before != after {
		return result, errors.Join(ErrChanged, err)
	}
	targetAfter, err := stampContentTree(ctx, result.root)
	if err != nil || targetBefore != targetAfter {
		return result, errors.Join(ErrChanged, err)
	}
	return result, ctx.Err()
}

type clonePlan struct {
	units        []string
	transactions []transaction
}

// Strict inventories intentionally reject unknown root entries (including
// ownership.key, secrets, pairing material and atomic leftovers), not skip them.
func cloneInventory(ctx context.Context, s *Store, want Catalog) (clonePlan, error) {
	var plan clonePlan
	if err := s.checkIdentity(); err != nil {
		return plan, err
	}
	var c Catalog
	if err := s.readJSON("catalog.json", &c); err != nil {
		return plan, err
	}
	if c.Validate(s.identity) != nil || c.Schema != want.Schema || c.StoreID != want.StoreID || c.Revision != want.Revision || !maps.Equal(c.Points, want.Points) || !maps.Equal(c.Baselines, want.Baselines) {
		return plan, ErrChanged
	}
	expected := map[string][]string{
		".":       {"catalog.json", "descriptors", "lock", "objects", "store.json", "transactions", "work"},
		"objects": {}, "descriptors": {}, "work": {}, "transactions": {},
	}
	for id, point := range c.Points {
		if err := ctx.Err(); err != nil {
			return plan, err
		}
		var descriptor Point
		if err := s.readJSON(filepath.Join("descriptors", id+".json"), &descriptor); err != nil {
			return plan, err
		}
		if descriptor != point {
			return plan, ErrUncertain
		}
		if err := s.checkObjectShape(filepath.Join("objects", id)); err != nil {
			return plan, err
		}
		expected["objects"] = append(expected["objects"], id)
		expected["descriptors"] = append(expected["descriptors"], id+".json")
		plan.units = append(plan.units, filepath.Join("objects", id))
	}
	names, err := s.transferNames(ctx, "transactions")
	if err != nil {
		return plan, err
	}
	for _, name := range names {
		id := strings.TrimSuffix(name, ".json")
		if name != id+".json" || !ValidID(id) {
			return plan, ErrUncertain
		}
		tx, err := s.readTransaction(id)
		if err != nil {
			return plan, err
		}
		if tx.Phase != "work" || tx.Point != nil || tx.Previous != nil || tx.Revision != 0 || tx.SourceStamp != "" || tx.ExplicitDelete {
			return plan, ErrUncertain
		}
		if _, exists := c.Points[id]; exists {
			return plan, ErrUncertain
		}
		work := filepath.Join("work", id)
		children, err := s.transferNames(ctx, work)
		if err != nil {
			return plan, err
		}
		if len(children) > 1 || (len(children) == 1 && children[0] != s.identity.UDID) {
			return plan, ErrUncertain
		}
		if len(children) == 1 {
			info, err := s.root.Lstat(filepath.Join(work, children[0]))
			if err != nil || !info.IsDir() {
				return plan, errors.Join(ErrUnsafe, err)
			}
		}
		plan.transactions = append(plan.transactions, tx)
		plan.units = append(plan.units, work)
		expected["work"] = append(expected["work"], id)
		expected["transactions"] = append(expected["transactions"], name)
	}
	for dir, wantNames := range expected {
		got, err := s.transferNames(ctx, dir)
		if err != nil {
			return plan, err
		}
		sort.Strings(wantNames)
		if !slices.Equal(got, wantNames) {
			return plan, fmt.Errorf("clone inventory %s: %w", dir, ErrUncertain)
		}
	}
	held, err := s.lock.Stat()
	linked, le := s.root.Lstat("lock")
	if err != nil || le != nil || !linked.Mode().IsRegular() || !os.SameFile(held, linked) {
		return plan, errors.Join(ErrChanged, err, le)
	}
	sort.Strings(plan.units)
	return plan, ctx.Err()
}

func cloneOutsideSource(ctx context.Context, s *Store, destination, parentPath string, parentInfo os.FileInfo) error {
	source, err := filepath.EvalSymlinks(s.path)
	if err != nil {
		return err
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return err
	}
	if below(destination, source) || below(source, destination) {
		return ErrUnsafe
	}
	// Canonical strings alone miss bind mounts and filesystem path aliases.
	// If the parent is inside an alias of any source subtree, one of its
	// ancestors is a directory inode reachable in the source inventory.
	ancestors := []os.FileInfo{parentInfo}
	for path := filepath.Dir(parentPath); ; path = filepath.Dir(path) {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		ancestors = append(ancestors, info)
		if filepath.Dir(path) == path {
			break
		}
	}
	return walkTree(ctx, s.root, func(_ string, info os.FileInfo) error {
		if info.IsDir() {
			for _, ancestor := range ancestors {
				if os.SameFile(info, ancestor) {
					return ErrUnsafe
				}
			}
		}
		return nil
	})
}

func cloneParents(root *os.Root, parents map[string]os.FileInfo) error {
	for name, before := range parents {
		after, err := root.Lstat(name)
		if err != nil || !after.IsDir() || !os.SameFile(before, after) {
			return errors.Join(ErrChanged, err)
		}
	}
	return nil
}

func cloneWriteJSON(ctx context.Context, root *os.Root, name string, value any) (retErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) > metadataLimit {
		return ErrCapacity
	}
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0755)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if n, err := file.Write(data); err != nil {
		return err
	} else if n != len(data) {
		return io.ErrShortWrite
	}
	if err = file.Sync(); err != nil {
		return err
	}
	return ctx.Err()
}

func cloneManifestDigest(ctx context.Context, files []ContentFile) ([sha256.Size]byte, error) {
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	for _, file := range files { // ContentManifest is path-sorted.
		if err := ctx.Err(); err != nil {
			return [sha256.Size]byte{}, err
		}
		if err := enc.Encode(file); err != nil {
			return [sha256.Size]byte{}, err
		}
	}
	var sum [sha256.Size]byte
	copy(sum[:], hash.Sum(nil))
	return sum, nil
}

func cloneContent(ctx context.Context, source, destination string, files []ContentFile) error {
	reader, writer := io.Pipe()
	stop := context.AfterFunc(ctx, func() {
		_ = reader.CloseWithError(ctx.Err())
		_ = writer.CloseWithError(ctx.Err())
	})
	defer stop()
	done := make(chan error, 1)
	go func() {
		err := ExportContentTar(ctx, source, files, writer)
		_ = writer.CloseWithError(err)
		done <- err
	}()
	err := ImportContentTar(ctx, destination, files, reader)
	// Import may reject before reading anything; always release a blocked export
	// and JOIN it before returning, closing the hold, or starting another unit.
	_ = reader.CloseWithError(err)
	exportErr := <-done
	return errors.Join(err, exportErr, ctx.Err())
}
