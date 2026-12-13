package backupstore

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"iphonebackup/internal/boundedio"
)

type CopyOptions struct {
	PreferClone bool
	// PreferLink 让目标与来源共用未变文件；只适用于之后按“先移除旧名再新建”写入的目标。
	PreferLink      bool
	ReserveBytes    uint64
	Progress        func(CopyReport)
	DestinationMode os.FileMode
	SourceVersion   string
}
type CopyReport struct {
	Phase          string
	TotalsKnown    bool
	TotalFiles     int64
	TotalBytes     int64
	ScannedFiles   int64
	Files          int64
	Bytes          int64
	AllocatedBytes int64
	ClonedFiles    int64
	LinkedFiles    int64
	Mode           string
}

func (r *CopyReport) settleMode() {
	switch {
	case r.Files > 0 && r.LinkedFiles == r.Files:
		r.Mode = "link"
	case r.Files > 0 && r.ClonedFiles == r.Files:
		r.Mode = "clone"
	case r.LinkedFiles > 0 || r.ClonedFiles > 0:
		r.Mode = "mixed"
	default:
		r.Mode = "copy"
	}
}

type Capacity struct {
	Bytes       uint64
	Inodes      uint64
	BytesKnown  bool
	InodesKnown bool
	QuotaKnown  bool
}
type treeStamp struct {
	Digest           [32]byte
	PersistentDigest [32]byte
	// LinkDigest 不含变更时间和设备号：其它版本建立或移除硬链接不算本目录变化。
	LinkDigest  [32]byte
	Files       int64
	Directories int64
	Bytes       int64
}

func (s treeStamp) same(other treeStamp) bool {
	return s.LinkDigest == other.LinkDigest && s.Files == other.Files && s.Directories == other.Directories && s.Bytes == other.Bytes
}

func openSafeRoot(path string) (*os.Root, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return nil, ErrUnsafe
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	after, err := root.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		root.Close()
		return nil, ErrChanged
	}
	return root, nil
}
func originalEntry(path string) bool {
	return path != "_unback_" && !strings.HasPrefix(path, ".iosbackup-unback-")
}

// walkTree 使用有界目录批次；拒绝链接和特殊文件。调用方持有来源读占用。
func walkTree(ctx context.Context, root *os.Root, visit func(string, os.FileInfo) error) error {
	return walkTreeDepth(ctx, root, 0, visit)
}

func walkTreeDepth(ctx context.Context, root *os.Root, initialDepth int, visit func(string, os.FileInfo) error) error {
	var walk func(string, int) error
	walk = func(path string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if depth > 128 {
			return ErrUnsafe
		}
		info, err := root.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
			return ErrUnsafe
		}
		if err = visit(path, info); err != nil {
			return err
		}
		if !info.IsDir() {
			return nil
		}
		file, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer file.Close()
		actual, err := file.Stat()
		if err != nil || !os.SameFile(info, actual) || !actual.IsDir() {
			return ErrChanged
		}
		for {
			entries, readErr := file.ReadDir(256)
			for _, entry := range entries {
				child := filepath.Join(path, entry.Name())
				if path == "." && !originalEntry(entry.Name()) {
					continue
				}
				if err := walk(child, depth+1); err != nil {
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
	return walk(".", initialDepth)
}
func stampTree(ctx context.Context, root *os.Root) (treeStamp, error) {
	return stampTreeProgress(ctx, root, nil)
}

func stampTreeProgress(ctx context.Context, root *os.Root, progress func(treeStamp)) (treeStamp, error) {
	var stamp treeStamp
	err := walkTree(ctx, root, func(path string, info os.FileInfo) error {
		// 目录枚举顺序不参与摘要。三种摘要只差实体标识：含变更时间的两种留给旧事务核对。
		metadata := ""
		if filepath.Dir(path) == "." && (path == "Info.plist" || path == "Status.plist" || path == "Manifest.plist") {
			// 以原始字节校验元数据，摘要格式须兼容已有提交事务。
			file, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
			if err != nil {
				return err
			}
			opened, err := file.Stat()
			if err != nil || !sameFileVersion(info, opened) {
				file.Close()
				return ErrChanged
			}
			metadata, err = boundedio.FileSHA256(ctx, file, opened.Size())
			if err == nil {
				var after os.FileInfo
				after, err = file.Stat()
				if err == nil && !sameFileVersion(opened, after) {
					err = ErrChanged
				}
			}
			closeErr := file.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d\x00%d\x00%s\x00%s", path, info.Size(), info.Mode(), info.ModTime().UnixNano(), fileIdentity(info), metadata)))
		stable := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d\x00%d\x00%s\x00%s", path, info.Size(), info.Mode(), info.ModTime().UnixNano(), persistentFileIdentity(info), metadata)))
		linked := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d\x00%d\x00%s\x00%s", path, info.Size(), info.Mode(), info.ModTime().UnixNano(), linkIdentity(info), metadata)))
		for i := range stamp.Digest {
			stamp.Digest[i] ^= sum[i]
			stamp.PersistentDigest[i] ^= stable[i]
			stamp.LinkDigest[i] ^= linked[i]
		}
		if info.IsDir() {
			stamp.Directories++
			return nil
		}
		if info.Size() < 0 || stamp.Bytes > math.MaxInt64-info.Size() {
			return ErrCapacity
		}
		stamp.Bytes += info.Size()
		stamp.Files++
		if progress != nil {
			progress(stamp)
		}
		return nil
	})
	return stamp, err
}
func TreeVersion(ctx context.Context, source string) (string, error) {
	root, err := openSafeRoot(source)
	if err != nil {
		return "", err
	}
	defer root.Close()
	stamp, err := stampTree(ctx, root)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", stamp.LinkDigest), nil
}

func below(path, parent string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && (rel == "." || (!filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}

// CopyTree 只创建新的目标。错误时留下未发布副本，由持有工作事务的调用方清理。
// 仅在 PreferLink 时使用硬链接；链接、克隆和普通复制失败均不会改写来源。
func CopyTree(ctx context.Context, source, destination string, options CopyOptions) (CopyReport, error) {
	return copyTreeLinked(ctx, source, destination, options, StorageCapacity, cloneFile, linkFile)
}

func copyTreeWith(ctx context.Context, source, destination string, options CopyOptions, capacity func(string) (Capacity, error), cloneFile func(*os.File, *os.File) error) (report CopyReport, retErr error) {
	return copyTreeLinked(ctx, source, destination, options, capacity, cloneFile, linkFile)
}

// linkUnavailable 表示目标与来源之间整体不能建立硬链接，后续文件不再尝试。
func linkUnavailable(err error) bool {
	return errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOSYS)
}

// linkRefused 表示仅这一个文件不能链接，例如归属不同或链接数已满。
func linkRefused(err error) bool {
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EMLINK)
}

func copyTreeLinked(ctx context.Context, source, destination string, options CopyOptions, capacity func(string) (Capacity, error), cloneFile func(*os.File, *os.File) error, linkFile func(*os.File, *os.File, string) error) (report CopyReport, retErr error) {
	report = CopyReport{Mode: "copy", Phase: "scanning"}
	lastAt, lastBytes := time.Time{}, int64(0)
	emit := func(force bool) {
		if options.Progress == nil {
			return
		}
		now := time.Now()
		if !force && now.Sub(lastAt) < 250*time.Millisecond && report.Bytes-lastBytes < 16<<20 {
			return
		}
		lastAt, lastBytes = now, report.Bytes
		options.Progress(report)
	}
	defer func() {
		report.Phase = "completed"
		if retErr != nil {
			report.Phase = "failed"
			if errors.Is(retErr, context.Canceled) || errors.Is(retErr, context.DeadlineExceeded) {
				report.Phase = "cancelled"
			}
		}
		emit(true)
	}()
	emit(true)
	if err := ctx.Err(); err != nil {
		return report, err
	}
	srcPath, err := filepath.EvalSymlinks(source)
	if err != nil {
		return report, err
	}
	srcPath, err = filepath.Abs(srcPath)
	if err != nil {
		return report, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(destination))
	if err != nil {
		return report, err
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		return report, err
	}
	dstPath := filepath.Join(parent, filepath.Base(destination))
	if below(dstPath, srcPath) || below(srcPath, dstPath) {
		return report, ErrUnsafe
	}
	src, err := openSafeRoot(source)
	if err != nil {
		return report, err
	}
	defer src.Close()
	before, err := stampTreeProgress(ctx, src, func(st treeStamp) { report.ScannedFiles = st.Files; emit(false) })
	if err != nil {
		return report, err
	}
	if options.SourceVersion != "" && options.SourceVersion != fmt.Sprintf("%x", before.LinkDigest) {
		return report, ErrChanged
	}
	report.TotalBytes, report.TotalFiles, report.TotalsKnown = before.Bytes, before.Files, true
	reserve := options.ReserveBytes
	if reserve == 0 {
		reserve = 16 << 20
	}
	cap, err := capacity(parent)
	if err != nil {
		return report, err
	}
	entries := uint64(before.Files + before.Directories)
	// 先仅检查探测与目录所需余量；克隆能力确认前不按整份逻辑大小拒绝。
	if err = checkCapacity(cap, 0, entries, reserve); err != nil {
		return report, err
	}
	directoryMode := os.FileMode(0700)
	if options.DestinationMode != 0 {
		directoryMode = options.DestinationMode.Perm()
	}
	if err = os.Mkdir(dstPath, directoryMode); err != nil {
		return report, err
	}
	dst, err := openSafeRoot(dstPath)
	if err != nil {
		return report, err
	}
	defer dst.Close()
	if options.DestinationMode != 0 {
		if err = chmodCopyDirectory(dst, ".", directoryMode); err != nil {
			return report, err
		}
	}
	clone := false
	if options.PreferClone {
		clone, err = probeCloneWith(dst, cloneFile, dst.Remove)
		if err != nil {
			return report, err
		}
	}
	// 链接出来的就是来源那个文件，权限随来源；DestinationMode 只管目录和退回复制的文件。
	link := options.PreferLink && linkFile != nil
	needed := uint64(before.Bytes)
	if clone || link {
		// 为新目录项、共享块引用和后续写入留余量；实际配额仍由写入错误确认。
		needed = saturatedProduct(entries, 4096)
	}
	// budgeted 表示开头已按整份逻辑大小确认过空间；否则每个需要实际复制的文件单独确认。
	budgeted := !clone && !link
	var linkSource, linkTarget *os.File
	linkDirectory := ""
	closeLinkDirectories := func() {
		if linkSource != nil {
			linkSource.Close()
		}
		if linkTarget != nil {
			linkTarget.Close()
		}
		linkSource, linkTarget = nil, nil
	}
	defer closeLinkDirectories()
	cap, err = capacity(parent)
	if err != nil {
		return report, err
	}
	if err = checkCapacity(cap, needed, entries, reserve); err != nil {
		return report, err
	}
	buffer := make([]byte, 128<<10)
	report.Phase = "copying"
	emit(true)
	err = walkTree(ctx, src, func(path string, info os.FileInfo) error {
		if info.IsDir() {
			if path != "." {
				if err := dst.Mkdir(path, directoryMode); err != nil {
					return err
				}
				if options.DestinationMode != 0 {
					return chmodCopyDirectory(dst, path, directoryMode)
				}
				return nil
			}
			return nil
		}
		in, err := src.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer in.Close()
		initial, err := in.Stat()
		if err != nil || !sameFileVersion(info, initial) {
			return ErrChanged
		}
		if link {
			directory := filepath.Dir(path)
			if linkSource == nil || directory != linkDirectory {
				closeLinkDirectories()
				if linkSource, err = src.OpenFile(directory, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0); err != nil {
					return err
				}
				if linkTarget, err = dst.OpenFile(directory, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0); err != nil {
					return err
				}
				linkDirectory = directory
			}
			err = linkFile(linkSource, linkTarget, filepath.Base(path))
			if err == nil {
				// 按名称链接后核对确实是刚才打开并核对过的那个文件。
				linked, err := dst.Lstat(path)
				if err != nil || !sameFileVersion(initial, linked) {
					return ErrChanged
				}
				report.Files++
				report.LinkedFiles++
				report.Bytes += info.Size()
				report.settleMode()
				emit(false)
				return nil
			}
			if linkUnavailable(err) {
				link = false
				closeLinkDirectories()
				if !clone {
					available, err := capacity(parent)
					if err != nil {
						return err
					}
					if err = checkCapacity(available, uint64(before.Bytes-report.Bytes), 0, reserve); err != nil {
						return err
					}
					budgeted = true
				}
			} else if !linkRefused(err) {
				return err
			}
		}
		out, err := dst.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
		if err != nil {
			return err
		}
		defer out.Close()
		cloned := false
		if clone {
			err = cloneFile(out, in)
			cloned = err == nil
			if err != nil {
				if err = out.Truncate(0); err != nil {
					return err
				}
				if _, err = out.Seek(0, 0); err != nil {
					return err
				}
			}
		}
		if !cloned {
			if !budgeted {
				// 单文件可能跨存储或不支持克隆、链接；回退复制前重新按实际文件大小检查。
				available, err := capacity(parent)
				if err != nil {
					return err
				}
				if err = checkCapacity(available, uint64(info.Size()), 0, reserve); err != nil {
					return err
				}
			}
			writer := copyProgressWriter{out: out, advance: func(n int) { report.Bytes += int64(n); emit(false) }}
			if report.ClonedFiles > 0 || report.LinkedFiles > 0 {
				report.Mode = "mixed"
			} else {
				report.Mode = "copy"
			}
			if err = copyBytes(ctx, writer, in, buffer); err != nil {
				return err
			}
		}
		final, err := in.Stat()
		if err != nil || !sameFileVersion(initial, final) {
			return ErrChanged
		}
		fileMode := info.Mode().Perm()
		if options.DestinationMode != 0 {
			fileMode = options.DestinationMode.Perm()
		}
		if err = out.Chmod(fileMode); err != nil {
			return err
		}
		if err = setFileTime(out, info.ModTime()); err != nil {
			return err
		}
		output, err := out.Stat()
		if err != nil {
			return err
		}
		if output.Size() != info.Size() {
			return io.ErrUnexpectedEOF
		}
		if err = out.Close(); err != nil {
			return err
		}
		report.Files++
		report.AllocatedBytes += allocatedBytes(output)
		if cloned {
			report.Bytes += info.Size()
			report.ClonedFiles++
		}
		report.settleMode()
		emit(false)
		return nil
	})
	closeLinkDirectories()
	if err != nil {
		return report, err
	}
	report.Phase, report.ScannedFiles = "verifying", 0
	emit(true)
	after, err := stampTreeProgress(ctx, src, func(st treeStamp) { report.ScannedFiles = st.Files; emit(false) })
	if err != nil {
		return report, err
	}
	if !before.same(after) {
		return report, ErrChanged
	}
	// 子目录完成后恢复目录时间，避免随后创建子项改变时间。
	err = walkTree(ctx, src, func(path string, info os.FileInfo) error {
		if !info.IsDir() {
			return nil
		}
		f, err := dst.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		mode := info.Mode().Perm()
		if options.DestinationMode != 0 {
			mode = directoryMode
		}
		if err = f.Chmod(mode); err != nil {
			return err
		}
		return setFileTime(f, info.ModTime())
	})
	report.settleMode()
	return report, err
}

func chmodCopyDirectory(root *os.Root, path string, mode os.FileMode) error {
	// QTS kernels can reject Root.Chmod's fchmodat2 syscall with EFAULT.
	file, err := root.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	err = file.Chmod(mode)
	return errors.Join(err, file.Close())
}

type copyProgressWriter struct {
	out     io.Writer
	advance func(int)
}

func (w copyProgressWriter) Write(p []byte) (int, error) {
	n, err := w.out.Write(p)
	if n > 0 {
		w.advance(n)
	}
	return n, err
}
func sameFileVersion(a, b os.FileInfo) bool {
	// 不比较变更时间：其它版本对同一文件建立或移除硬链接会改它，内容并未变化。
	return a != nil && b != nil && a.Mode().IsRegular() && b.Mode().IsRegular() && os.SameFile(a, b) && a.Size() == b.Size() && a.Mode() == b.Mode() && a.ModTime() == b.ModTime()
}
func copyBytes(ctx context.Context, out io.Writer, in io.Reader, buffer []byte) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := in.Read(buffer)
		if n > 0 {
			written, e := out.Write(buffer[:n])
			if e != nil {
				return e
			}
			if written != n {
				return io.ErrShortWrite
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
func checkCapacity(c Capacity, bytes, inodes, reserve uint64) error {
	if bytes > math.MaxUint64-reserve {
		return ErrCapacity
	}
	if c.BytesKnown && c.Bytes < bytes+reserve {
		return ErrCapacity
	}
	if c.InodesKnown && (inodes > math.MaxUint64-32 || c.Inodes < inodes+32) {
		return ErrCapacity
	}
	return nil
}

// probeClone 在实际目标目录创建探针，确认改写、截断和删除后的源字节不变。
func probeClone(root *os.Root) (bool, error) { return probeCloneWith(root, cloneFile, root.Remove) }
func probeCloneWith(root *os.Root, clone func(*os.File, *os.File) error, remove func(string) error) (supported bool, retErr error) {
	id, err := NewID()
	if err != nil {
		return false, err
	}
	a, b := ".clone-probe-"+id, ".clone-copy-"+id
	source, err := root.OpenFile(a, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return false, err
	}
	defer func() {
		retErr = errors.Join(retErr, source.Close())
		if e := remove(a); e != nil && !errors.Is(e, os.ErrNotExist) {
			retErr = errors.Join(retErr, e)
		}
	}()
	target, err := root.OpenFile(b, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return false, err
	}
	targetClosed := false
	defer func() {
		if !targetClosed {
			retErr = errors.Join(retErr, target.Close())
		}
		if e := remove(b); e != nil && !errors.Is(e, os.ErrNotExist) {
			retErr = errors.Join(retErr, e)
		}
	}()
	content := strings.Repeat("isolation-test", 512)
	if _, err = source.WriteString(content); err != nil {
		return false, err
	}
	if err = clone(target, source); err != nil {
		if errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.ENOTTY) || errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			return false, nil
		}
		return false, err
	}
	if _, err = target.WriteAt([]byte("changed"), 0); err != nil {
		return false, err
	}
	if err = target.Truncate(8); err != nil {
		return false, err
	}
	targetClosed = true
	if err = target.Close(); err != nil {
		return false, err
	}
	if err = remove(b); err != nil {
		return false, err
	}
	got := make([]byte, len(content))
	if _, err = source.ReadAt(got, 0); err != nil {
		return false, err
	}
	if string(got) != content {
		return false, ErrUnsafe
	}
	return true, nil
}

// syncTree 对提交数据刷盘，不忽略应用产物，也不接受符号链接或特殊文件。
// 与其它版本共用的硬链接文件属于正常情况。
func syncTree(ctx context.Context, root *os.Root) error { return syncTreeLinks(ctx, root, true) }

// shared 为假时拒绝还有其它硬链接的文件，用于尚无任何版本可共用的存储。
func syncTreeLinks(ctx context.Context, root *os.Root, shared bool) error {
	base, err := root.Open(".")
	if err != nil {
		return err
	}
	baseMount, err := mountIdentity(base)
	base.Close()
	if err != nil {
		return err
	}
	// 此处根目录是对象容器，UDID 目录才对应复制和摘要扫描的深度零。
	return walkTreeDepth(ctx, root, -1, func(path string, info fs.FileInfo) error {
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !shared && !info.IsDir() && stat.Nlink != 1 {
			return ErrUnsafe
		}
		f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		actual, err := f.Stat()
		if err != nil || !os.SameFile(info, actual) {
			return ErrChanged
		}
		mount, err := mountIdentity(f)
		if err != nil {
			return err
		}
		if mount != baseMount {
			return ErrUnsafe
		}
		return f.Sync()
	})
}
