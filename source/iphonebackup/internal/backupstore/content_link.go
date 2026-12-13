package backupstore

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"syscall"
)

// ErrLinkUnavailable 表示来源与目标之间不能建立硬链接，调用方应改用复制。
var ErrLinkUnavailable = errors.New("backupstore: hard link unavailable")

// 建立或移除硬链接只改变更时间和链接数，所以这里不取这两项；目录只记路径，
// 目标目录是新建的，权限和时间本来就与来源不同。
func addLinkStamp(stamp *treeStamp, name string, info os.FileInfo) error {
	if stamp.Files+stamp.Directories >= maxContentManifestEntries {
		return fmt.Errorf("content link: more than %d entries: %w", maxContentManifestEntries, ErrInvalid)
	}
	if !validContentPath(filepath.ToSlash(name)) {
		return fmt.Errorf("content link: unrepresentable path %q: %w", name, ErrUnsafe)
	}
	entry := name + "\x00d"
	if info.IsDir() {
		stamp.Directories++
	} else {
		if info.Size() < 0 || stamp.Bytes > math.MaxInt64-info.Size() {
			return ErrCapacity
		}
		stamp.Files++
		stamp.Bytes += info.Size()
		entry = fmt.Sprintf("%s\x00f\x00%d\x00%d\x00%d\x00%s", name, info.Size(), info.Mode(), info.ModTime().UnixNano(), linkIdentity(info))
	}
	sum := sha256.Sum256([]byte(entry))
	for i := range stamp.Digest {
		stamp.Digest[i] ^= sum[i]
	}
	return nil
}

func stampLinkTree(ctx context.Context, root *os.Root) (treeStamp, error) {
	var stamp treeStamp
	err := walkTree(ctx, root, func(name string, info os.FileInfo) error {
		return addLinkStamp(&stamp, name, info)
	})
	return stamp, err
}

// LinkTreeDigest 只看路径、大小、修改时间和 inode，不读文件内容。硬链接两侧的
// 文件是同一个实体，结果相同；排除规则与 ContentManifest 一致。
func LinkTreeDigest(ctx context.Context, path string) (digest [sha256.Size]byte, retErr error) {
	if err := ctx.Err(); err != nil {
		return digest, err
	}
	root, err := openSafeRoot(path)
	if err != nil {
		return digest, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	initial, err := root.Lstat(".")
	if err != nil {
		return digest, err
	}
	stamp, err := stampLinkTree(ctx, root)
	if err != nil {
		return digest, err
	}
	if err = contentArchiveRootIdentity(path, initial); err != nil {
		return digest, err
	}
	return sha256.Sum256([]byte(fmt.Sprintf("%x\x00%d\x00%d\x00%d", stamp.Digest, stamp.Files, stamp.Directories, stamp.Bytes))), ctx.Err()
}

// LinkContentTree 在尚不存在的 destination 建立与 source 相同的目录结构，文件全部是
// 指向来源的硬链接，不复制数据。不能链接时移除本次新建的目录和链接（只是名字，
// 来源数据不受影响）并返回 ErrLinkUnavailable；其它失败与复制一样保留现场。
// 调用方持有来源占用，并保证此后目标只按“先移除旧名再新建”写入。
func LinkContentTree(ctx context.Context, source, destination string) error {
	return linkContentTree(ctx, source, destination, linkFile)
}

func linkContentTree(ctx context.Context, source, destination string, link func(*os.File, *os.File, string) error) (retErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	source, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	destination, err = filepath.Abs(destination)
	if err != nil {
		return err
	}
	src, err := openSafeRoot(source)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, src.Close()) }()
	initial, err := src.Lstat(".")
	if err != nil {
		return err
	}
	before, err := stampLinkTree(ctx, src)
	if err != nil {
		return err
	}
	parentPath, base := filepath.Dir(destination), filepath.Base(destination)
	parent, err := openSafeRoot(parentPath)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	parentInfo, err := parent.Lstat(".")
	if err != nil {
		return err
	}
	if err = parent.Mkdir(base, 0755); err != nil {
		return err
	}
	created, err := parent.Lstat(base)
	if err != nil || !created.IsDir() {
		return errors.Join(ErrChanged, err)
	}
	defer func() {
		if !errors.Is(retErr, ErrLinkUnavailable) {
			return
		}
		if current, err := parent.Lstat(base); err != nil || !os.SameFile(created, current) {
			retErr = errors.Join(retErr, ErrChanged, err)
		} else {
			retErr = errors.Join(retErr, parent.RemoveAll(base))
		}
	}()
	dst, err := parent.OpenRoot(base)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, dst.Close()) }()
	if actual, err := dst.Lstat("."); err != nil || !os.SameFile(created, actual) {
		return errors.Join(ErrChanged, err)
	}
	var linkSource, linkTarget *os.File
	linkDirectory := ""
	closeDirectories := func() {
		if linkSource != nil {
			linkSource.Close()
		}
		if linkTarget != nil {
			linkTarget.Close()
		}
		linkSource, linkTarget = nil, nil
	}
	defer closeDirectories()
	err = walkTree(ctx, src, func(path string, info os.FileInfo) error {
		if info.IsDir() {
			if path == "." {
				return nil
			}
			return dst.Mkdir(path, 0755)
		}
		directory := filepath.Dir(path)
		if linkSource == nil || directory != linkDirectory {
			closeDirectories()
			var err error
			if linkSource, err = src.OpenFile(directory, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0); err != nil {
				return err
			}
			if linkTarget, err = dst.OpenFile(directory, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0); err != nil {
				return err
			}
			linkDirectory = directory
		}
		if err := link(linkSource, linkTarget, filepath.Base(path)); err != nil {
			if linkUnavailable(err) || linkRefused(err) {
				return fmt.Errorf("content link: %q: %w: %w", path, ErrLinkUnavailable, err)
			}
			return err
		}
		// 按名称链接后核对链到的确实是刚才看到的那个文件。
		linked, err := dst.Lstat(path)
		if err != nil || !os.SameFile(info, linked) || !sameFileVersion(info, linked) {
			return errors.Join(ErrChanged, err)
		}
		return nil
	})
	closeDirectories()
	if err != nil {
		return err
	}
	// 文件数据早已落盘，这里只需要让新目录项落盘。
	err = walkTree(ctx, dst, func(path string, info os.FileInfo) error {
		if !info.IsDir() {
			return nil
		}
		return syncContentArchiveDirectory(dst, path, info)
	})
	if err != nil {
		return err
	}
	if err = syncContentArchiveDirectory(parent, ".", parentInfo); err != nil {
		return err
	}
	after, err := stampLinkTree(ctx, src)
	if err != nil {
		return err
	}
	target, err := stampLinkTree(ctx, dst)
	if err != nil {
		return err
	}
	if before != after || before != target {
		return ErrChanged
	}
	if err = contentArchiveRootIdentity(source, initial); err != nil {
		return err
	}
	if err = contentArchiveRootIdentity(destination, created); err != nil {
		return err
	}
	return ctx.Err()
}
