package backupstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unicode"
)

// ContentFile describes portable content, not inode, timestamps or permissions.
// Directories (including the root ".") have Size == 0 and SHA256 == "".
// Regular files, including empty files, always have a SHA-256 digest.
type ContentFile struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Directory bool   `json:"directory,omitempty"`
}

// Four million records, including directories, accommodates million-file backups
// while bounding the manifest/index allocations. Paths are limited to 32 KiB and
// 128 components (the existing walkTree depth limit). File I/O uses one 128 KiB
// buffer per scan; memory for the returned manifest and its index is O(entries).
const maxContentManifestEntries = 4_000_000
const maxContentManifestPathBytes = 32 << 10

// ContentManifest returns a path-sorted, read-only content inventory. Like
// CopyTree/walkTree, it excludes ONLY root-level "_unback_" and entries prefixed
// ".iosbackup-unback-" (including their subtrees). Nested names are NOT excluded.
// Callers requiring those derived artifacts must inventory them separately.
//
// The caller should hold the source read lease: before/during/after tree stamps
// and per-file version checks detect changes, but do not provide a filesystem
// snapshot or prevent writes after this function returns. Reading may update
// filesystem-managed access times; no contents, modes or mtimes are written.
func ContentManifest(ctx context.Context, source string) ([]ContentFile, error) {
	files := make([]ContentFile, 0)
	if err := scanContentManifest(ctx, source, func(file ContentFile) error {
		files = append(files, file)
		return nil
	}); err != nil {
		return nil, err
	}
	if _, err := contentManifestIndex(ctx, files); err != nil {
		return nil, err
	}
	// Use a cancellable in-place sort rather than allowing a million-entry
	// standard-library sort to ignore cancellation.
	if err := sortContentManifest(ctx, files); err != nil {
		return nil, err
	}
	return files, nil
}

// VerifyContentManifest validates the entire manifest BEFORE opening destination,
// then checks the complete included tree: missing/extra files or directories,
// links, special files and content changes all fail. It uses the exact same
// root-level exclusions and four-million-record limit as ContentManifest.
// Manifest records for excluded paths are invalid, not silently ignored.
// Record order is immaterial; the caller's slice is never modified.
func VerifyContentManifest(ctx context.Context, destination string, files []ContentFile) error {
	index, err := contentManifestIndex(ctx, files)
	if err != nil {
		return err
	}
	err = scanContentManifest(ctx, destination, func(actual ContentFile) error {
		key := contentPathFold(actual.Path)
		i, ok := index[key]
		if !ok || files[i].Path != actual.Path {
			return fmt.Errorf("content manifest: extra entry %q: %w", actual.Path, ErrChanged)
		}
		want := files[i]
		if want.Directory != actual.Directory || want.Size != actual.Size || !strings.EqualFold(want.SHA256, actual.SHA256) {
			return fmt.Errorf("content manifest: mismatch at %q: %w", actual.Path, ErrChanged)
		}
		delete(index, key)
		return nil
	})
	if err != nil {
		return err
	}
	if len(index) != 0 {
		return fmt.Errorf("content manifest: %d missing entries: %w", len(index), ErrChanged)
	}
	return ctx.Err()
}

func validContentPath(name string) bool {
	if len(name) > maxContentManifestPathBytes || !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	// POSIX validity alone permits Windows drive paths such as C:/backup.
	if len(name) >= 2 && name[1] == ':' && ((name[0] >= 'a' && name[0] <= 'z') || (name[0] >= 'A' && name[0] <= 'Z')) {
		return false
	}
	first, _, _ := strings.Cut(name, "/")
	return originalEntry(first) && (name == "." || strings.Count(name, "/") < 128)
}

// Canonicalize Unicode simple-fold equivalence, including sigma/long-s/Kelvin
// variants missed by strings.ToLower. No Unicode normalization is implied.
func contentPathFold(name string) string {
	return strings.Map(func(r rune) rune {
		least := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < least {
				least = next
			}
		}
		return least
	}, name)
}

func contentManifestIndex(ctx context.Context, files []ContentFile) (map[string]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(files) == 0 || len(files) > maxContentManifestEntries {
		return nil, fmt.Errorf("content manifest: record count must be 1..%d: %w", maxContentManifestEntries, ErrInvalid)
	}
	index := make(map[string]int, len(files))
	for i, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !validContentPath(file.Path) || file.Size < 0 {
			return nil, fmt.Errorf("content manifest: invalid path or size at record %d: %w", i, ErrInvalid)
		}
		if file.Directory {
			if file.Size != 0 || file.SHA256 != "" {
				return nil, fmt.Errorf("content manifest: directory fields at %q: %w", file.Path, ErrInvalid)
			}
		} else {
			var digest [sha256.Size]byte
			if len(file.SHA256) != hex.EncodedLen(len(digest)) {
				return nil, fmt.Errorf("content manifest: invalid hash at %q: %w", file.Path, ErrInvalid)
			}
			if _, err := hex.Decode(digest[:], []byte(file.SHA256)); err != nil {
				return nil, fmt.Errorf("content manifest: invalid hash at %q: %w", file.Path, ErrInvalid)
			}
		}
		key := contentPathFold(file.Path)
		if _, exists := index[key]; exists {
			return nil, fmt.Errorf("content manifest: duplicate or case conflict at %q: %w", file.Path, ErrInvalid)
		}
		index[key] = i
	}
	root, ok := index["."]
	if !ok || !files[root].Directory {
		return nil, fmt.Errorf("content manifest: missing root directory: %w", ErrInvalid)
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if file.Path == "." {
			continue
		}
		parent := path.Dir(file.Path)
		i, ok := index[contentPathFold(parent)]
		if !ok || files[i].Path != parent || !files[i].Directory {
			return nil, fmt.Errorf("content manifest: missing or conflicting parent of %q: %w", file.Path, ErrInvalid)
		}
	}
	return index, nil
}

// This stamp is deliberately ephemeral: it detects replaced or rewritten files
// during a scan, but none of its metadata is exported or compared across
// source/dest. Change time takes part: a transfer holds its source, so no
// other version links or unlinks these files meanwhile.
// Unlike stampTree, it does not special-case plist contents or allocate per-file
// I/O buffers. All file contents are hashed once in the middle pass.
func addContentStamp(stamp *treeStamp, name string, info os.FileInfo) error {
	if stamp.Files+stamp.Directories >= maxContentManifestEntries {
		return fmt.Errorf("content manifest: more than %d entries: %w", maxContentManifestEntries, ErrInvalid)
	}
	if !validContentPath(filepath.ToSlash(name)) {
		return fmt.Errorf("content manifest: unrepresentable path %q: %w", name, ErrUnsafe)
	}
	if info.IsDir() {
		stamp.Directories++
	} else {
		if info.Size() < 0 || stamp.Bytes > math.MaxInt64-info.Size() {
			return ErrCapacity
		}
		stamp.Files++
		stamp.Bytes += info.Size()
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d\x00%d\x00%s", name, info.Size(), info.Mode(), info.ModTime().UnixNano(), fileIdentity(info))))
	for i := range stamp.Digest {
		stamp.Digest[i] ^= sum[i]
	}
	return nil
}

// sameContentVersion also compares change time, which catches an in-place
// rewrite that restores the modification time.
func sameContentVersion(a, b os.FileInfo) bool {
	return sameFileVersion(a, b) && fileIdentity(a) == fileIdentity(b)
}

func stampContentTree(ctx context.Context, root *os.Root) (treeStamp, error) {
	var stamp treeStamp
	err := walkTree(ctx, root, func(name string, info os.FileInfo) error {
		return addContentStamp(&stamp, name, info)
	})
	return stamp, err
}

func scanContentManifest(ctx context.Context, source string, visit func(ContentFile) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := openSafeRoot(source)
	if err != nil {
		return err
	}
	defer root.Close()
	initialRoot, err := root.Lstat(".")
	if err != nil {
		return err
	}
	before, err := stampContentTree(ctx, root)
	if err != nil {
		return err
	}
	buffer := make([]byte, 128<<10)
	var during treeStamp
	err = walkTree(ctx, root, func(name string, info os.FileInfo) error {
		if err := addContentStamp(&during, name, info); err != nil {
			return err
		}
		file := ContentFile{Path: filepath.ToSlash(name), Directory: info.IsDir()}
		if !file.Directory {
			file.Size = info.Size()
			var err error
			file.SHA256, err = hashContentFile(ctx, root, name, info, buffer)
			if err != nil {
				return fmt.Errorf("content manifest: hash %q: %w", name, err)
			}
		}
		return visit(file)
	})
	if err != nil {
		return err
	}
	after, err := stampContentTree(ctx, root)
	if err != nil {
		return err
	}
	if before != during || before != after {
		return ErrChanged
	}
	// A root descriptor survives rename/unlink; also check the supplied pathname
	// so an intact detached tree cannot validate its replacement at that path.
	finalRoot, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !finalRoot.IsDir() || !os.SameFile(initialRoot, finalRoot) {
		return ErrChanged
	}
	return ctx.Err()
}

func hashContentFile(ctx context.Context, root *os.Root, name string, observed os.FileInfo, buffer []byte) (digest string, retErr error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	opened, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !sameContentVersion(observed, opened) {
		return "", ErrChanged
	}
	hash := sha256.New()
	// Bound reads to the observed size even if another writer keeps appending.
	reader := &io.LimitedReader{R: file, N: opened.Size()}
	if err = copyBytes(ctx, hash, reader, buffer); err != nil {
		return "", err
	}
	if reader.N != 0 {
		return "", ErrChanged
	}
	after, err := file.Stat()
	if err != nil {
		return "", err
	}
	linked, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if !sameContentVersion(opened, after) || !sameContentVersion(opened, linked) {
		return "", ErrChanged
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func sortContentManifest(ctx context.Context, files []ContentFile) error {
	// Use the standard sorter for small manifests, otherwise a cancellable
	// in-place heap sort with O(1) extra storage.
	if len(files) <= 4096 {
		if err := ctx.Err(); err != nil {
			return err
		}
		sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
		return ctx.Err()
	}
	sift := func(root, end int) {
		for child := root*2 + 1; child < end; child = root*2 + 1 {
			if child+1 < end && files[child].Path < files[child+1].Path {
				child++
			}
			if files[root].Path >= files[child].Path {
				return
			}
			files[root], files[child] = files[child], files[root]
			root = child
		}
	}
	for i := len(files)/2 - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		sift(i, len(files))
	}
	for end := len(files) - 1; end > 0; end-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		files[0], files[end] = files[end], files[0]
		sift(0, end)
	}
	return ctx.Err()
}
