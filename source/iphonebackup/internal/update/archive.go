package update

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxArchiveEntries  = 5000
	maxUnpackedBytes   = 512 << 20
	maxEntryNameBytes  = 512
	archiveBinaryEntry = "bin/iphonebackup"
)

func packageRequiredf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrPackageRequired, fmt.Sprintf(format, args...))
}

// archiveEntryName 规范化条目名；绝对路径、".."、空段和反斜杠一律拒绝。
func archiveEntryName(name string) (string, error) {
	if name == "" || len(name) > maxEntryNameBytes {
		return "", invalidf("archive entry name is empty or too long")
	}
	if strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\\x00") {
		return "", packageRequiredf("archive entry has an absolute or unsupported path")
	}
	name = strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/")
	if name == "" {
		return "", nil
	}
	for _, segment := range strings.Split(name, "/") {
		if segment == ".." {
			return "", packageRequiredf("archive entry escapes the package root")
		}
		if segment == "" || segment == "." {
			return "", packageRequiredf("archive entry has an unsupported path")
		}
	}
	return name, nil
}

// extractArchive 把热更新包解到 stageDir（必须是空目录），返回包里是否带主程序。
// 只接受普通文件和目录，且只接受 webui/ 下的内容与 bin/iphonebackup。
func extractArchive(archivePath, stageDir string) (hasBinary bool, err error) {
	file, err := os.Open(archivePath)
	if err != nil {
		return false, fmt.Errorf("open update package: %w", err)
	}
	defer file.Close()
	compressed, err := gzip.NewReader(file)
	if err != nil {
		return false, invalidf("update package is not gzip: %v", err)
	}
	defer compressed.Close()
	reader := tar.NewReader(compressed)
	var entries int
	var total int64
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return false, invalidf("update package is not a readable tar: %v", err)
		}
		entries++
		if entries > maxArchiveEntries {
			return false, invalidf("update package has more than %d entries", maxArchiveEntries)
		}
		isDir := header.Typeflag == tar.TypeDir
		if !isDir && header.Typeflag != tar.TypeReg {
			return false, packageRequiredf("archive entry type %q is not a regular file or directory", header.Typeflag)
		}
		name, err := archiveEntryName(header.Name)
		if err != nil {
			return false, err
		}
		if name == "" {
			if isDir {
				continue
			}
			return false, packageRequiredf("archive entry has an unsupported path")
		}
		target := filepath.Join(stageDir, filepath.FromSlash(name))
		if isDir {
			if name != "webui" && name != "bin" && !strings.HasPrefix(name, "webui/") {
				return false, packageRequiredf("archive directory is outside the hot update scope")
			}
			if err := os.MkdirAll(target, 0o755); err != nil {
				return false, stageWriteError(err)
			}
			continue
		}
		if name != archiveBinaryEntry && !strings.HasPrefix(name, "webui/") {
			return false, packageRequiredf("archive file is outside the hot update scope")
		}
		if header.Size < 0 || header.Size > maxUnpackedBytes-total {
			return false, invalidf("update package unpacks to more than %d bytes", maxUnpackedBytes)
		}
		total += header.Size
		mode := os.FileMode(0o644)
		if name == archiveBinaryEntry {
			mode = 0o755
			hasBinary = true
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return false, stageWriteError(err)
		}
		if err := writeArchiveFile(target, reader, header.Size, mode); err != nil {
			return false, err
		}
	}
	return hasBinary, nil
}

func writeArchiveFile(target string, reader io.Reader, size int64, mode os.FileMode) (err error) {
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return stageWriteError(err)
	}
	defer func() {
		if closeErr := out.Close(); err == nil && closeErr != nil {
			err = stageWriteError(closeErr)
		}
	}()
	written, err := io.Copy(out, io.LimitReader(reader, size))
	if err != nil {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			return stageWriteError(err)
		}
		return invalidf("update package is truncated or corrupt: %v", err)
	}
	if written != size {
		return invalidf("update package entry is truncated")
	}
	return nil
}

// stageWriteError 归类暂存目录里的写入错误：重复条目、文件与目录冲突属于包内容不合法，
// 权限类问题需要安装包，其余原样返回。
func stageWriteError(err error) error {
	if errors.Is(err, os.ErrExist) || isNotDirectory(err) {
		return invalidf("update package has conflicting entries: %v", err)
	}
	return wrapWriteError(fmt.Errorf("write staged file: %w", err))
}
