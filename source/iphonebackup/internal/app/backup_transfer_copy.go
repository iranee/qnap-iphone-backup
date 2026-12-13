//go:build linux

package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"iphonebackup/internal/backupstore"
)

// This owns only unpublished clone handles. The caller keeps the source holds
// and destination exclusion until publication, and transfers ownership by
// setting Stores = nil before Close (not concurrently with Close).
type backupTransferCopy struct {
	Root          string
	Roots         map[string]string
	Locations     []historyLocation
	Stores        map[string]*backupstore.Store
	StoreIDs      map[string]string
	PreservedWork []historyWorkReference
	// Linked 表示至少一个单元是用硬链接建立的，目标只做元数据核对。
	Linked bool

	once sync.Once
	err  error
}

func (c *backupTransferCopy) Close() error {
	if c == nil {
		return nil
	}
	c.once.Do(func() {
		for _, store := range c.Stores {
			c.err = errors.Join(c.err, store.Close())
		}
	})
	return c.err
}

type transferCopyUnit struct {
	source, target string
	original       string
	hold           *backupstore.TransferHold
	oldID, newID   string
	pin            *os.File
	targetPin      *os.File
	before, after  [sha256.Size]byte
	copied         bool
}

type transferCopyDirectory struct {
	path string
	file *os.File
}

func copyBackupTransferSource(ctx context.Context, source *backupTransferSource, destination string, clearCredentials bool) (*backupTransferCopy, error) {
	return copyBackupTransferSourceWithStep(ctx, source, destination, clearCredentials, nil)
}

// step is per invocation, for deterministic faults at actual copy boundaries.
// Neither this helper nor Close releases/retires any source hold or publishes
// configuration, registry, generation records, or portable credentials.
func copyBackupTransferSourceWithStep(ctx context.Context, source *backupTransferSource, destination string, clearCredentials bool, step func(string) error) (*backupTransferCopy, error) {
	return copyBackupTransferSourceMode(ctx, source, destination, clearCredentials, nil, step)
}

// link 非空时启用硬链接模式，且只在目标与全部来源同属一个文件系统时生效：建目录加
// 硬链接，不复制数据，核对改用不读内容的元数据指纹。正式调用传
// backupstore.LinkContentTree，并保证备份工具按“先移除旧名再新建”写文件。
func copyBackupTransferSourceMode(ctx context.Context, source *backupTransferSource, destination string, clearCredentials bool, link func(context.Context, string, string) error, step func(string) error) (result *backupTransferCopy, retErr error) {
	preferLink := link != nil
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if source == nil || !udidPattern.MatchString(source.Config.UDID) || destination == "" || len(source.Stores)+len(source.Legacy) > 4096 {
		return nil, backupstore.ErrInvalid
	}
	destination, err := filepath.Abs(destination)
	if err != nil || destination == "/" {
		return nil, errors.Join(backupstore.ErrInvalid, err)
	}
	parentPath, err := filepath.EvalSymlinks(filepath.Dir(destination))
	if err != nil {
		return nil, err // Never create a missing destination parent.
	}
	destination = filepath.Join(parentPath, filepath.Base(destination))
	parent, err := transferJournalDirectory(parentPath)
	if err != nil {
		return nil, err
	}
	pins := []transferCopyDirectory{{parentPath, parent}}
	var units []*transferCopyUnit
	var c *backupTransferCopy
	defer func() {
		for _, u := range units {
			if u.pin != nil {
				retErr = errors.Join(retErr, u.pin.Close())
			}
			if u.targetPin != nil {
				retErr = errors.Join(retErr, u.targetPin.Close())
			}
		}
		for i := len(pins) - 1; i >= 0; i-- {
			retErr = errors.Join(retErr, pins[i].file.Close())
		}
		if retErr != nil {
			retErr = errors.Join(retErr, c.Close())
			result = nil
		}
	}()
	// O_NOFOLLOW also rejects dangling symlinks; Mkdirat repeats exclusion at
	// creation, relative to the pinned parent rather than a re-resolved path.
	probe, err := transferJournalOpenAt(parent, filepath.Base(destination), syscall.O_RDONLY, 0)
	if probe != nil {
		probe.Close()
		return nil, os.ErrExist
	}
	if !errors.Is(err, syscall.ENOENT) {
		return nil, err
	}
	c = &backupTransferCopy{Root: destination, Roots: map[string]string{}, Stores: map[string]*backupstore.Store{}, StoreIDs: map[string]string{}}
	rootPaths := []string{source.Config.BackupDirectory}
	if source.History.Root != "" {
		rootPaths = append(rootPaths, source.History.Root)
	}
	for _, s := range source.Stores {
		rootPaths = append(rootPaths, filepath.Dir(filepath.Dir(filepath.Dir(s.Location.Path))))
	}
	for _, l := range source.Legacy {
		rootPaths = append(rootPaths, l.Root)
	}
	canonicalRoots := map[string]string{}
	var roots []string
	for _, original := range rootPaths {
		if _, ok := c.Roots[original]; ok {
			continue
		}
		canonical, err := transferCopyCanonicalRoot(original)
		if err != nil {
			return nil, err
		}
		mapped, ok := canonicalRoots[canonical]
		if !ok {
			mapped = destination
			if len(roots) != 0 {
				id, err := backupstore.NewID()
				if err != nil {
					return nil, err
				}
				mapped = filepath.Join(destination, "previous-locations", id)
			}
			canonicalRoots[canonical] = mapped
			roots = append(roots, mapped)
		}
		c.Roots[original] = mapped
	}
	seenTargets := map[string]*transferCopyUnit{}
	add := func(path, target string, hold *backupstore.TransferHold, oldID string) error {
		canonical, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		if !transferJournalAbsolute(canonical) {
			return backupstore.ErrInvalid
		}
		if previous := seenTargets[target]; previous != nil {
			// Multiple root spellings may enumerate the very same legacy unit.
			if hold == nil && previous.hold == nil && previous.source == canonical {
				return nil
			}
			return backupstore.ErrConflict // Never merge same-name UDID trees.
		}
		pin, err := transferJournalDirectory(canonical)
		if err != nil {
			return err
		}
		u := &transferCopyUnit{source: canonical, target: target, original: path, hold: hold, oldID: oldID, pin: pin}
		units = append(units, u)
		seenTargets[target] = u
		if hold != nil {
			u.newID, err = backupstore.NewID()
		}
		return err
	}
	udid := source.Config.UDID
	ids := map[string]bool{}
	for _, s := range source.Stores {
		root := filepath.Dir(filepath.Dir(filepath.Dir(s.Location.Path)))
		if s.Hold == nil || !backupstore.ValidID(s.Location.ID) || ids[s.Location.ID] || s.Location.UDID != udid || s.Location.Path != filepath.Join(root, ".iosbackup-history", "v1", udid) || s.Hold.Directory != s.Location.Path || s.Hold.Identity.ID != s.Location.ID || s.Hold.Identity.UDID != udid {
			return nil, backupstore.ErrInvalid
		}
		ids[s.Location.ID] = true
		if err = add(s.Location.Path, filepath.Join(c.Roots[root], ".iosbackup-history", "v1", udid), s.Hold, s.Location.ID); err != nil {
			return nil, err
		}
	}
	for _, l := range source.Legacy {
		expected, err := filepath.EvalSymlinks(filepath.Join(l.Root, udid))
		if err != nil {
			return nil, err
		}
		actual, err := filepath.EvalSymlinks(l.Directory)
		if err != nil || expected != actual {
			return nil, errors.Join(backupstore.ErrInvalid, err)
		}
		if err = add(l.Directory, filepath.Join(c.Roots[l.Root], udid), nil, ""); err != nil {
			return nil, err
		}
	}
	ancestors, err := transferCopyAncestors(parentPath)
	if err != nil {
		return nil, err
	}
	if preferLink {
		target, err := transferJournalStat(parent)
		if err != nil {
			return nil, err
		}
		for _, u := range units {
			id, err := transferJournalStat(u.pin)
			if err != nil {
				return nil, err
			}
			preferLink = preferLink && id.Device == target.Device
		}
	}
	digest := transferCopyDigest
	if preferLink {
		digest = transferLinkDigest
	}
	// ALL actual source trees, including otherwise excluded derived directories,
	// must be disjoint before the first write. A shared root itself is not a unit.
	for _, u := range units {
		if transferCopyBelow(destination, u.source) || transferCopyBelow(u.source, destination) {
			return nil, backupstore.ErrUnsafe
		}
		count := 0
		if err = transferCopyOutside(ctx, u.pin, ancestors, 0, &count); err != nil {
			return nil, err
		}
		u.before, err = digest(ctx, u.source, u.pin)
		if err != nil {
			return nil, err
		}
	}
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, p := range pins {
			if err := transferJournalSameDirectory(p.path, p.file); err != nil {
				return errors.Join(backupstore.ErrChanged, err)
			}
		}
		for _, u := range units {
			actual, err := filepath.EvalSymlinks(u.original)
			if err != nil || actual != u.source {
				return errors.Join(backupstore.ErrChanged, err)
			}
			if err := transferJournalSameDirectory(u.source, u.pin); err != nil {
				return errors.Join(backupstore.ErrChanged, err)
			}
			if u.targetPin != nil {
				if err := transferJournalSameDirectory(u.target, u.targetPin); err != nil {
					return errors.Join(backupstore.ErrChanged, err)
				}
			}
		}
		return nil
	}
	stage := func(name string) error {
		if step != nil {
			if err := step(name); err != nil {
				return err
			}
		}
		return check()
	}
	if err = stage("create"); err != nil {
		return nil, err
	}
	if err = syscall.Mkdirat(int(parent.Fd()), filepath.Base(destination), 0755); err != nil {
		return nil, err
	}
	rootPin, err := transferJournalOpenAt(parent, filepath.Base(destination), syscall.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	pins = append(pins, transferCopyDirectory{destination, rootPin})
	if err = stage("created"); err != nil {
		return nil, err
	}
	// Each needed intermediate is exclusively created, pinned separately and
	// rechecked before every unit. No existing unowned directory is adopted.
	dirs := map[string]*os.File{destination: rootPin}
	var ensure func(string) error
	ensure = func(path string) error {
		if dirs[path] != nil {
			return check()
		}
		if !transferCopyBelow(path, destination) {
			return backupstore.ErrUnsafe
		}
		if err := ensure(filepath.Dir(path)); err != nil {
			return err
		}
		parent := dirs[filepath.Dir(path)]
		if err := syscall.Mkdirat(int(parent.Fd()), filepath.Base(path), 0755); err != nil {
			return err
		}
		f, err := transferJournalOpenAt(parent, filepath.Base(path), syscall.O_RDONLY|syscall.O_DIRECTORY, 0)
		if err != nil {
			return err
		}
		dirs[path] = f
		pins = append(pins, transferCopyDirectory{path, f})
		return check()
	}
	for _, root := range roots {
		if err = ensure(root); err != nil {
			return nil, err
		}
	}
	for i, u := range units {
		if err = stage(fmt.Sprintf("copy:%d", i)); err != nil {
			return nil, err
		}
		if err = ensure(filepath.Dir(u.target)); err != nil {
			return nil, err
		}
		if u.hold != nil {
			var clone *backupstore.Store
			if preferLink {
				var linked bool
				clone, linked, err = u.hold.CloneLinked(ctx, u.target, u.newID, clearCredentials)
				c.Linked = c.Linked || linked
			} else {
				clone, err = u.hold.Clone(ctx, u.target, u.newID, clearCredentials)
			}
			if err != nil {
				return nil, err
			}
			c.Stores[u.newID] = clone
			c.StoreIDs[u.oldID] = u.newID
			c.Locations = append(c.Locations, historyLocation{ID: u.newID, UDID: udid, Path: u.target})
			works, err := clone.UncommittedWork()
			if err != nil {
				return nil, err
			}
			for _, id := range works {
				c.PreservedWork = append(c.PreservedWork, historyWorkReference{StoreID: u.newID, WorkID: id})
			}
		} else if preferLink {
			err = link(ctx, u.source, u.target)
			if errors.Is(err, backupstore.ErrLinkUnavailable) {
				u.copied = true
				err = transferCopyLegacyVerified(ctx, u.source, u.target)
			} else if err == nil {
				c.Linked = true
			}
			if err != nil {
				return nil, err
			}
		} else if err = transferCopyLegacy(ctx, u.source, u.target, u.before); err != nil {
			return nil, err
		}
		u.targetPin, err = transferJournalDirectory(u.target)
		if err != nil {
			return nil, err
		}
		u.after, err = digest(ctx, u.target, u.targetPin)
		if err != nil {
			return nil, err
		}
		// 链接模式下退回复制的单元已按内容清单核对，元数据指纹本来就与来源不同。
		if u.hold == nil && !u.copied && u.before != u.after {
			return nil, backupstore.ErrChanged
		}
		if err = stage(fmt.Sprintf("copied:%d", i)); err != nil {
			return nil, err
		}
	}
	if err = stage("verify"); err != nil {
		return nil, err
	}
	// Only fixed digests survive each scan. Rehash ALL sources and targets after
	// the last copy, including store metadata (whose new IDs differ by design).
	for _, u := range units {
		for _, v := range []struct {
			path string
			pin  *os.File
			want [sha256.Size]byte
		}{{u.source, u.pin, u.before}, {u.target, u.targetPin, u.after}} {
			got, err := digest(ctx, v.path, v.pin)
			if err != nil || got != v.want {
				return nil, errors.Join(backupstore.ErrChanged, err)
			}
		}
	}
	for i := len(pins) - 1; i >= 0; i-- {
		if err = check(); err != nil {
			return nil, err
		}
		if err = pins[i].file.Sync(); err != nil {
			return nil, err
		}
	}
	return c, check()
}

// Missing data-less history/current roots still have a canonical mapping. Only
// missing suffixes are allowed; dangling symlinks and non-directories are errors.
func transferCopyCanonicalRoot(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", backupstore.ErrInvalid
	}
	path = filepath.Clean(path)
	if !transferJournalAbsolute(path) {
		return "", backupstore.ErrInvalid
	}
	var suffix []string
	for {
		info, err := os.Lstat(path)
		if err == nil {
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil {
				return "", err
			}
			info, err = os.Stat(resolved)
			if err != nil || !info.IsDir() {
				return "", errors.Join(backupstore.ErrUnsafe, err)
			}
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, os.ErrNotExist) || path == "/" {
			return "", err
		}
		suffix = append(suffix, filepath.Base(path))
		path = filepath.Dir(path)
	}
}

func transferCopyBelow(path, root string) bool {
	return path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/")
}

func transferCopyAncestors(path string) ([]transferJournalIdentity, error) {
	var result []transferJournalIdentity
	for {
		dir, err := transferJournalDirectory(path)
		if err != nil {
			return nil, err
		}
		id, err := transferJournalStat(dir)
		err = errors.Join(err, dir.Close())
		if err != nil {
			return nil, err
		}
		result = append(result, id)
		if path == "/" {
			return result, nil
		}
		path = filepath.Dir(path)
	}
}

// Compare every source directory inode with every target-parent ancestor. This
// catches bind aliases of deep subdirectories without inspecting the whole share.
// Batch/depth/count bounds also prevent cycles in hostile mount topologies.
func transferCopyOutside(ctx context.Context, dir *os.File, ancestors []transferJournalIdentity, depth int, count *int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if depth > 128 || *count >= 4_000_000 {
		return backupstore.ErrUnsafe
	}
	*count++
	id, err := transferJournalStat(dir)
	if err != nil {
		return err
	}
	for _, other := range ancestors {
		if id == other {
			return backupstore.ErrUnsafe
		}
	}
	// Open a fresh description: reading must not consume the retained pin cursor.
	read, err := transferJournalOpenAt(dir, ".", syscall.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer read.Close()
	for {
		entries, readErr := read.ReadDir(128)
		for _, entry := range entries {
			if err = ctx.Err(); err != nil {
				return err
			}
			if !entry.IsDir() {
				continue
			}
			child, err := transferJournalOpenAt(dir, entry.Name(), syscall.O_RDONLY|syscall.O_DIRECTORY, 0)
			if err != nil {
				return err
			}
			err = transferCopyOutside(ctx, child, ancestors, depth+1, count)
			err = errors.Join(err, child.Close())
			if err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

func transferCopyManifestDigest(ctx context.Context, files []backupstore.ContentFile) ([sha256.Size]byte, error) {
	h := sha256.New()
	encoder := json.NewEncoder(h)
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return [sha256.Size]byte{}, err
		}
		if err := encoder.Encode(file); err != nil {
			return [sha256.Size]byte{}, err
		}
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

func transferCopyDigest(ctx context.Context, path string, pin *os.File) ([sha256.Size]byte, error) {
	if err := transferJournalSameDirectory(path, pin); err != nil {
		return [sha256.Size]byte{}, err
	}
	files, err := backupstore.ContentManifest(ctx, path)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	sum, err := transferCopyManifestDigest(ctx, files)
	return sum, errors.Join(err, transferJournalSameDirectory(path, pin))
}

func transferLinkDigest(ctx context.Context, path string, pin *os.File) ([sha256.Size]byte, error) {
	if err := transferJournalSameDirectory(path, pin); err != nil {
		return [sha256.Size]byte{}, err
	}
	sum, err := backupstore.LinkTreeDigest(ctx, path)
	return sum, errors.Join(err, transferJournalSameDirectory(path, pin))
}

func transferCopyLegacyVerified(ctx context.Context, source, target string) error {
	files, err := backupstore.ContentManifest(ctx, source)
	if err != nil {
		return err
	}
	if err = transferCopyPipe(ctx, source, target, files); err != nil {
		return err
	}
	return backupstore.VerifyContentManifest(ctx, target, files)
}

func transferCopyLegacy(ctx context.Context, source, target string, want [sha256.Size]byte) error {
	files, err := backupstore.ContentManifest(ctx, source)
	if err != nil {
		return err
	}
	got, err := transferCopyManifestDigest(ctx, files)
	if err != nil || got != want {
		return errors.Join(backupstore.ErrChanged, err)
	}
	return transferCopyPipe(ctx, source, target, files)
}

func transferCopyPipe(ctx context.Context, source, target string, files []backupstore.ContentFile) error {
	reader, writer := io.Pipe()
	stop := context.AfterFunc(ctx, func() {
		_ = reader.CloseWithError(ctx.Err())
		_ = writer.CloseWithError(ctx.Err())
	})
	defer stop()
	done := make(chan error, 1)
	go func() {
		err := backupstore.ExportContentTar(ctx, source, files, writer)
		_ = writer.CloseWithError(err)
		done <- err
	}()
	err := backupstore.ImportContentTar(ctx, target, files, reader)
	// Import can reject without reading a byte. Close BOTH ends and join export
	// even on early rejection/cancellation; never outlive the caller's source hold.
	_ = reader.CloseWithError(err)
	_ = writer.CloseWithError(err)
	exportErr := <-done
	return errors.Join(err, exportErr, ctx.Err())
}
