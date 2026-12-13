package backupstore

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const contentArchiveComplete = ".iphonebackup-transfer-complete"
const contentArchiveSchema = "iphonebackup-content-tar-v1\n"
const contentArchiveBufferSize = 128 << 10

func contentArchiveIndex(ctx context.Context, files []ContentFile) (map[string]int, int64, error) {
	index, err := contentManifestIndex(ctx, files)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	reserved := contentPathFold(contentArchiveComplete)
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		first, _, _ := strings.Cut(file.Path, "/")
		if contentPathFold(first) == reserved || total > math.MaxInt64-file.Size {
			return nil, 0, fmt.Errorf("content archive: reserved path or total size overflow: %w", ErrInvalid)
		}
		total += file.Size
	}
	return index, total, nil
}

// ExportContentTar requires the caller's source lease/transfer; it hashes only the bytes being exported.
func ExportContentTar(ctx context.Context, source string, files []ContentFile, out io.Writer) (retErr error) {
	index, _, err := contentArchiveIndex(ctx, files)
	if err != nil {
		return err
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return err
	}
	root, err := openSafeRoot(source)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	initial, err := root.Lstat(".")
	if err != nil {
		return err
	}
	before, err := stampContentTree(ctx, root)
	if err != nil {
		return err
	}
	archive := tar.NewWriter(contentArchiveWriter{ctx: ctx, out: out})
	buffer := make([]byte, contentArchiveBufferSize)
	var during treeStamp
	err = walkTree(ctx, root, func(name string, info os.FileInfo) error {
		if err := addContentStamp(&during, name, info); err != nil {
			return err
		}
		key := contentPathFold(filepath.ToSlash(name))
		i, ok := index[key]
		if !ok || files[i].Path != filepath.ToSlash(name) {
			return fmt.Errorf("content archive: extra entry %q: %w", name, ErrChanged)
		}
		want := files[i]
		if want.Directory != info.IsDir() || (!want.Directory && want.Size != info.Size()) {
			return fmt.Errorf("content archive: type/size at %q: %w", name, ErrChanged)
		}
		delete(index, key)
		if want.Directory {
			return archive.WriteHeader(contentArchiveHeader(want))
		}
		return exportContentFile(ctx, root, name, info, want, archive, buffer)
	})
	if err != nil {
		return err
	}
	if len(index) != 0 {
		return fmt.Errorf("content archive: missing entries: %w", ErrChanged)
	}
	after, err := stampContentTree(ctx, root)
	if err != nil {
		return err
	}
	if before != during || before != after {
		return ErrChanged
	}
	if err = contentArchiveRootIdentity(source, initial); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = archive.WriteHeader(contentArchiveHeader(ContentFile{Path: contentArchiveComplete, Size: int64(len(contentArchiveSchema))})); err != nil {
		return err
	}
	if _, err = io.WriteString(archive, contentArchiveSchema); err != nil {
		return err
	}
	// Never close a failed tar writer: only a verified stream gets its end blocks.
	return archive.Close()
}

func contentArchiveHeader(file ContentFile) *tar.Header {
	kind := byte(tar.TypeReg)
	if file.Directory {
		kind = tar.TypeDir
	}
	return &tar.Header{Name: file.Path, Typeflag: kind, Size: file.Size, Mode: 0755, Format: tar.FormatPAX}
}

func exportContentFile(ctx context.Context, root *os.Root, name string, observed os.FileInfo, want ContentFile, archive *tar.Writer, buffer []byte) (retErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	opened, err := file.Stat()
	if err != nil {
		return err
	}
	if !sameContentVersion(observed, opened) {
		return ErrChanged
	}
	if err = archive.WriteHeader(contentArchiveHeader(want)); err != nil {
		return err
	}
	hash := sha256.New()
	reader := &io.LimitedReader{R: file, N: want.Size}
	if err = copyBytes(ctx, io.MultiWriter(archive, hash), reader, buffer); err != nil {
		return err
	}
	if reader.N != 0 || !strings.EqualFold(want.SHA256, hex.EncodeToString(hash.Sum(nil))) {
		return fmt.Errorf("content archive: content at %q: %w", name, ErrChanged)
	}
	after, err := file.Stat()
	if err != nil {
		return err
	}
	linked, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !sameContentVersion(opened, after) || !sameContentVersion(opened, linked) {
		return ErrChanged
	}
	return ctx.Err()
}

// ImportContentTar leaves failures unpublished; modes obey umask; PAX is limited to path/size, followed by two zero blocks and EOF.
func ImportContentTar(ctx context.Context, destination string, files []ContentFile, in io.Reader) (retErr error) {
	index, remaining, err := contentArchiveIndex(ctx, files)
	if err != nil {
		return err
	}
	ordered := append([]ContentFile(nil), files...)
	if err = sortContentManifest(ctx, ordered); err != nil {
		return err
	}
	destination, err = filepath.Abs(destination)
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
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = parent.Mkdir(base, 0755); err != nil {
		return err
	}
	initial, err := parent.Lstat(base)
	if err != nil {
		return err
	}
	if !initial.IsDir() {
		return ErrUnsafe
	}
	root, err := parent.OpenRoot(base)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	actual, err := root.Lstat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(initial, actual) {
		return ErrChanged
	}
	observed := make(map[string]os.FileInfo, len(files))
	observed["."] = initial
	for _, file := range ordered {
		if err = ctx.Err(); err != nil {
			return err
		}
		if !file.Directory || file.Path == "." {
			continue
		}
		if err = contentArchiveParents(root, file.Path, observed); err != nil {
			return err
		}
		if err = root.Mkdir(file.Path, 0755); err != nil {
			return err
		}
		info, err := root.Lstat(file.Path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return ErrChanged
		}
		observed[file.Path] = info
	}
	reader := &contentArchiveReader{ctx: ctx, in: in}
	buffer := make([]byte, contentArchiveBufferSize)
	for range files {
		header, err := readContentArchiveHeader(reader)
		if err != nil {
			return err
		}
		name := header.Name
		if header.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
		}
		if !validContentPath(name) {
			return fmt.Errorf("content archive: invalid member path: %w", ErrInvalid)
		}
		key := contentPathFold(name)
		i, ok := index[key]
		if !ok || files[i].Path != name {
			return fmt.Errorf("content archive: duplicate/extra/aliased member %q: %w", name, ErrInvalid)
		}
		want := files[i]
		if want.Directory != (header.Typeflag == tar.TypeDir) || want.Size != header.Size || header.Size > remaining {
			return fmt.Errorf("content archive: member type/size %q: %w", name, ErrInvalid)
		}
		if err = contentArchiveParents(root, name, observed); err != nil {
			return err
		}
		if !want.Directory {
			info, err := importContentFile(ctx, root, want, reader, buffer)
			if err != nil {
				return err
			}
			observed[name] = info
		}
		if err = readContentArchivePadding(reader, want.Size); err != nil {
			return err
		}
		remaining -= want.Size
		delete(index, key)
	}
	if remaining != 0 || len(index) != 0 {
		return ErrInvalid
	}
	header, err := readContentArchiveHeader(reader)
	if err != nil {
		return err
	}
	if header.Name != contentArchiveComplete || header.Typeflag != tar.TypeReg || header.Size != int64(len(contentArchiveSchema)) || len(header.PAXRecords) != 0 {
		return fmt.Errorf("content archive: missing completion marker: %w", ErrInvalid)
	}
	var schema [len(contentArchiveSchema)]byte
	if _, err = io.ReadFull(reader, schema[:]); err != nil {
		return err
	}
	if string(schema[:]) != contentArchiveSchema {
		return fmt.Errorf("content archive: invalid completion schema: %w", ErrInvalid)
	}
	if err = readContentArchivePadding(reader, header.Size); err != nil {
		return err
	}
	var end [1024]byte
	if _, err = io.ReadFull(reader, end[:]); err != nil {
		return err
	}
	if end != [1024]byte{} {
		return fmt.Errorf("content archive: invalid end blocks: %w", ErrInvalid)
	}
	var probe [1]byte
	if n, err := reader.Read(probe[:]); n != 0 || err != io.EOF {
		if err != nil && err != io.EOF {
			return err
		}
		return fmt.Errorf("content archive: trailing data: %w", ErrInvalid)
	}
	err = walkTree(ctx, root, func(name string, info os.FileInfo) error {
		key := filepath.ToSlash(name)
		old, ok := observed[key]
		if !ok || (!info.IsDir() && !sameContentVersion(old, info)) || (info.IsDir() && (!old.IsDir() || !os.SameFile(old, info))) {
			return ErrChanged
		}
		delete(observed, key)
		if info.IsDir() {
			return syncContentArchiveDirectory(root, name, info)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(observed) != 0 {
		return ErrChanged
	}
	if err = syncContentArchiveDirectory(parent, ".", parentInfo); err != nil {
		return err
	}
	if err = contentArchiveRootIdentity(destination, initial); err != nil {
		return err
	}
	if err = contentArchiveRootIdentity(parentPath, parentInfo); err != nil {
		return err
	}
	return ctx.Err()
}

func contentArchiveParents(root *os.Root, name string, observed map[string]os.FileInfo) error {
	for parent := path.Dir(name); ; parent = path.Dir(parent) {
		info, err := root.Lstat(parent)
		if err != nil {
			return err
		}
		old := observed[parent]
		if old == nil || !info.IsDir() || !os.SameFile(old, info) {
			return ErrChanged
		}
		if parent == "." {
			return nil
		}
	}
}

func importContentFile(ctx context.Context, root *os.Root, want ContentFile, in io.Reader, buffer []byte) (info os.FileInfo, retErr error) {
	file, err := root.OpenFile(want.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0755)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	hash := sha256.New()
	reader := &io.LimitedReader{R: in, N: want.Size}
	if err = copyBytes(ctx, io.MultiWriter(file, hash), reader, buffer); err != nil {
		return nil, err
	}
	if reader.N != 0 {
		return nil, io.ErrUnexpectedEOF
	}
	if !strings.EqualFold(want.SHA256, hex.EncodeToString(hash.Sum(nil))) {
		return nil, fmt.Errorf("content archive: hash at %q: %w", want.Path, ErrChanged)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = file.Sync(); err != nil {
		return nil, err
	}
	info, err = file.Stat()
	if err != nil {
		return nil, err
	}
	linked, err := root.Lstat(want.Path)
	if err != nil {
		return nil, err
	}
	if info.Size() != want.Size || !sameContentVersion(info, linked) {
		return nil, ErrChanged
	}
	return info, ctx.Err()
}

func syncContentArchiveDirectory(root *os.Root, name string, observed os.FileInfo) error {
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	info, statErr := file.Stat()
	if statErr != nil || !info.IsDir() || !os.SameFile(observed, info) {
		return errors.Join(ErrChanged, statErr, file.Close())
	}
	return errors.Join(file.Sync(), file.Close())
}

func contentArchiveRootIdentity(name string, initial os.FileInfo) error {
	current, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !current.IsDir() || !os.SameFile(initial, current) {
		return ErrChanged
	}
	return nil
}

// Next sees only one bounded envelope, never payload, sparse maps or an unbounded metadata chain.
func readContentArchiveHeader(in io.Reader) (*tar.Header, error) {
	var block [512]byte
	if _, err := io.ReadFull(in, block[:]); err != nil {
		return nil, err
	}
	envelope := block[:]
	if block[156] == tar.TypeXHeader {
		size, err := strconv.ParseInt(strings.Trim(string(block[124:136]), " \x00"), 8, 64)
		if err != nil || size <= 0 || size > maxContentManifestPathBytes+1024 {
			return nil, fmt.Errorf("content archive: oversized PAX header: %w", ErrInvalid)
		}
		padded := size + (-size & 511)
		envelope = make([]byte, 512+int(padded)+512)
		copy(envelope, block[:])
		if _, err = io.ReadFull(in, envelope[512:]); err != nil {
			return nil, err
		}
		for _, b := range envelope[512+int(size) : 512+int(padded)] {
			if b != 0 {
				return nil, fmt.Errorf("content archive: nonzero PAX padding: %w", ErrInvalid)
			}
		}
		copy(block[:], envelope[len(envelope)-512:])
	}
	if block == [512]byte{} || (block[156] != tar.TypeReg && block[156] != tar.TypeRegA && block[156] != tar.TypeDir) {
		return nil, fmt.Errorf("content archive: unsupported member type: %w", ErrInvalid)
	}
	header, err := tar.NewReader(bytes.NewReader(envelope)).Next()
	if err != nil {
		return nil, err
	}
	for key := range header.PAXRecords {
		if key != "path" && key != "size" {
			return nil, fmt.Errorf("content archive: unsupported PAX key %q: %w", key, ErrInvalid)
		}
	}
	if header.Size < 0 || (header.Typeflag == tar.TypeDir && header.Size != 0) || header.Linkname != "" {
		return nil, fmt.Errorf("content archive: invalid member fields: %w", ErrInvalid)
	}
	return header, nil
}

func readContentArchivePadding(in io.Reader, size int64) error {
	var padding [512]byte
	n := int(-size & 511)
	if _, err := io.ReadFull(in, padding[:n]); err != nil {
		return err
	}
	if padding != [512]byte{} {
		return fmt.Errorf("content archive: nonzero padding: %w", ErrInvalid)
	}
	return nil
}

// Context is checked around I/O; an already blocked plain Reader/Writer needs caller-owned interruption.
type contentArchiveReader struct {
	ctx context.Context
	in  io.Reader
	err error
}

func (r *contentArchiveReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.err != nil {
		return 0, r.err
	}
	n, err := r.in.Read(p)
	if cancel := r.ctx.Err(); cancel != nil {
		err = cancel
	}
	if n == 0 && err == nil && len(p) != 0 {
		err = io.ErrNoProgress
	}
	r.err = err
	return n, err
}

type contentArchiveWriter struct {
	ctx context.Context
	out io.Writer
}

func (w contentArchiveWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	n, err := w.out.Write(p)
	if err != nil {
		return n, err
	}
	if n != len(p) {
		return n, io.ErrShortWrite
	}
	return n, w.ctx.Err()
}
