package backupstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
)

func contentTestWrite(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func contentTestFixture(t *testing.T) (string, string) {
	t.Helper()
	base := t.TempDir()
	source, destination := filepath.Join(base, "source"), filepath.Join(base, "destination")
	for _, name := range []string{"", "empty", "nested", "nested/empty"} {
		if err := os.Mkdir(filepath.Join(source, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string][]byte{
		"Info.plist": []byte("metadata"),
		"payload":    bytes.Repeat([]byte{0, 1, 127, 255}, 100_000),
		"zero":       {},
		".hidden":    []byte("keep hidden"),
		"a.tmp":      []byte("keep temporary"),
		"nested/f":   []byte("original"),
	} {
		contentTestWrite(t, filepath.Join(source, name), data)
	}
	// Synthetic plain copies: distinct inodes, modes and mtimes, no app needed.
	err := filepath.WalkDir(source, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, name)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, rel)
		if entry.IsDir() {
			return os.Mkdir(target, 0755)
		}
		data, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if err = os.WriteFile(target, data, 0644); err != nil {
			return err
		}
		return os.Chtimes(target, time.Unix(100, 0), time.Unix(100, 0))
	})
	if err != nil {
		t.Fatal(err)
	}
	return source, destination
}

func contentTestManifest(t *testing.T, source string) []ContentFile {
	t.Helper()
	files, err := ContentManifest(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

type contentTestSnapshot struct {
	info os.FileInfo
	data []byte
}

func contentTestSnapshotTree(t *testing.T, root string) map[string]contentTestSnapshot {
	t.Helper()
	result := make(map[string]contentTestSnapshot)
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		snapshot := contentTestSnapshot{info: info}
		if info.Mode().IsRegular() {
			snapshot.data, err = os.ReadFile(name)
			if err != nil {
				return err
			}
		}
		result[name] = snapshot
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestContentManifestPortableCopyAndReadOnly(t *testing.T) {
	source, destination := contentTestFixture(t)
	before := contentTestSnapshotTree(t, source)
	files := contentTestManifest(t, source)
	if len(files) != 10 || files[0] != (ContentFile{Path: ".", Directory: true}) {
		t.Fatalf("root/entry count: %+v", files)
	}
	if !sort.SliceIsSorted(files, func(i, j int) bool { return files[i].Path < files[j].Path }) {
		t.Fatal("manifest not path-sorted")
	}
	zeroHash := sha256.Sum256(nil)
	for _, file := range files {
		if file.Directory {
			if file.Size != 0 || file.SHA256 != "" {
				t.Fatalf("directory contains filesystem metadata: %+v", file)
			}
			continue
		}
		data := before[filepath.Join(source, file.Path)].data
		wantHash := sha256.Sum256(data)
		if file.Size != int64(len(data)) || file.SHA256 != hex.EncodeToString(wantHash[:]) {
			t.Fatalf("incorrect hash/size: %+v", file)
		}
		if file.Path == "zero" && file.SHA256 != hex.EncodeToString(zeroHash[:]) {
			t.Fatal("zero-byte file omitted or not hashed")
		}
	}
	copied := contentTestManifest(t, destination)
	if !reflect.DeepEqual(files, copied) {
		t.Fatal("content manifests depend on inode/mode/mtime")
	}
	a, err := TreeVersion(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	b, err := TreeVersion(context.Background(), destination)
	if err != nil || a == b {
		t.Fatalf("fixture should have different inode stamps: %v", err)
	}
	if err = VerifyContentManifest(context.Background(), destination, files); err != nil {
		t.Fatal(err)
	}
	// Unsorted input and upper-case hex are valid; verification must not mutate it.
	shuffled := append([]ContentFile(nil), files...)
	for i := range shuffled {
		shuffled[i].SHA256 = strings.ToUpper(shuffled[i].SHA256)
	}
	rand.New(rand.NewSource(1)).Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
	unchanged := append([]ContentFile(nil), shuffled...)
	if err = VerifyContentManifest(context.Background(), destination, shuffled); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(shuffled, unchanged) {
		t.Fatal("verification modified the supplied manifest")
	}
	// Even a failed verification must leave the original tree intact.
	bad := append([]ContentFile(nil), files...)
	for i := range bad {
		if !bad[i].Directory {
			bad[i].SHA256 = strings.Repeat("0", 64)
			break
		}
	}
	if err = VerifyContentManifest(context.Background(), source, bad); err == nil {
		t.Fatal("incorrect hash accepted")
	}
	if again := contentTestManifest(t, source); !reflect.DeepEqual(files, again) {
		t.Fatal("repeated manifest not stable")
	}
	after := contentTestSnapshotTree(t, source)
	if len(before) != len(after) {
		t.Fatal("source entries changed")
	}
	for name, old := range before {
		now, ok := after[name]
		if !ok || !os.SameFile(old.info, now.info) || old.info.Mode() != now.info.Mode() || old.info.Size() != now.info.Size() || !old.info.ModTime().Equal(now.info.ModTime()) || fileIdentity(old.info) != fileIdentity(now.info) || !bytes.Equal(old.data, now.data) {
			t.Fatalf("original modified: %s", name)
		}
	}
	encoded, err := json.Marshal([]ContentFile{{Path: ".", Directory: true}, {Path: "zero", SHA256: hex.EncodeToString(zeroHash[:])}})
	if err != nil || string(encoded) != `[{"path":".","size":0,"sha256":"","directory":true},{"path":"zero","size":0,"sha256":"`+hex.EncodeToString(zeroHash[:])+`"}]` {
		t.Fatalf("JSON contract: %s, %v", encoded, err)
	}
}

func TestContentManifestRejectsDestinationDifferences(t *testing.T) {
	for _, kind := range []string{"equal-length", "replaced", "extra-file", "extra-empty-dir", "extra-hidden", "extra-tmp", "missing-file", "missing-empty-dir", "directory-for-file", "file-for-directory", "case-renamed"} {
		t.Run(kind, func(t *testing.T) {
			source, destination := contentTestFixture(t)
			files := contentTestManifest(t, source)
			name := filepath.Join(destination, "nested/f")
			switch kind {
			case "equal-length", "replaced":
				info, err := os.Stat(name)
				if err != nil {
					t.Fatal(err)
				}
				if kind == "replaced" {
					if err = os.Rename(name, filepath.Join(t.TempDir(), "old")); err != nil {
						t.Fatal(err)
					}
				}
				contentTestWrite(t, name, []byte("tampered"))
				if err = os.Chtimes(name, info.ModTime(), info.ModTime()); err != nil {
					t.Fatal(err)
				}
			case "extra-file", "extra-hidden", "extra-tmp":
				extra := map[string]string{"extra-file": "extra", "extra-hidden": ".extra", "extra-tmp": "extra.tmp"}[kind]
				contentTestWrite(t, filepath.Join(destination, extra), nil)
			case "extra-empty-dir":
				if err := os.Mkdir(filepath.Join(destination, "extra"), 0700); err != nil {
					t.Fatal(err)
				}
			case "missing-file":
				if err := os.Remove(name); err != nil {
					t.Fatal(err)
				}
			case "missing-empty-dir":
				if err := os.Remove(filepath.Join(destination, "empty")); err != nil {
					t.Fatal(err)
				}
			case "directory-for-file":
				if err := os.Remove(name); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(name, 0700); err != nil {
					t.Fatal(err)
				}
			case "file-for-directory":
				name = filepath.Join(destination, "empty")
				if err := os.Remove(name); err != nil {
					t.Fatal(err)
				}
				contentTestWrite(t, name, nil)
			case "case-renamed":
				if err := os.Rename(name, filepath.Join(destination, "nested/F")); err != nil {
					t.Fatal(err)
				}
			}
			if err := VerifyContentManifest(context.Background(), destination, files); !errors.Is(err, ErrChanged) {
				t.Fatalf("difference not detected: %v", err)
			}
		})
	}
}

func TestContentManifestRejectsLinksAndSpecialFiles(t *testing.T) {
	for _, kind := range []string{"file-link", "directory-link", "dangling-link", "root-link", "fifo", "socket"} {
		t.Run(kind, func(t *testing.T) {
			source, destination := contentTestFixture(t)
			files := contentTestManifest(t, source)
			name := filepath.Join(destination, "unsafe")
			var err error
			switch kind {
			case "file-link":
				err = os.Symlink("zero", name)
			case "directory-link":
				err = os.Symlink("nested", name)
			case "dangling-link":
				err = os.Symlink("missing", name)
			case "root-link":
				name = filepath.Join(t.TempDir(), "link")
				err = os.Symlink(destination, name)
				destination = name
			case "fifo":
				err = syscall.Mkfifo(name, 0600)
			case "socket":
				var listener net.Listener
				listener, err = net.Listen("unix", name)
				if err == nil {
					defer listener.Close()
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if got, err := ContentManifest(ctx, destination); !errors.Is(err, ErrUnsafe) || got != nil {
				t.Fatalf("unsafe inventory: %v, %v", got, err)
			}
			if err := VerifyContentManifest(ctx, destination, files); !errors.Is(err, ErrUnsafe) {
				t.Fatalf("unsafe verification: %v", err)
			}
		})
	}
}

func TestContentManifestExplicitExclusions(t *testing.T) {
	source, destination := contentTestFixture(t)
	files := contentTestManifest(t, source)
	for _, root := range []string{source, destination} {
		for _, excluded := range []string{"_unback_", ".iosbackup-unback-job"} {
			// The existing walker skips even unsafe excluded entries at root.
			if err := os.Symlink("missing", filepath.Join(root, excluded)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := contentTestManifest(t, source); !reflect.DeepEqual(got, files) {
		t.Fatal("existing root exclusions changed")
	}
	if err := VerifyContentManifest(context.Background(), destination, files); err != nil {
		t.Fatal(err)
	}
	for _, included := range []string{"nested/_unback_", "nested/.iosbackup-unback-job", "_unback_other", ".iosbackup-unback"} {
		contentTestWrite(t, filepath.Join(source, included), []byte("must include"))
	}
	got := contentTestManifest(t, source)
	if len(got) != len(files)+4 {
		t.Fatal("exclusion rules were expanded")
	}
	if err := VerifyContentManifest(context.Background(), destination, got); !errors.Is(err, ErrChanged) {
		t.Fatalf("missing nested/near-match names not detected: %v", err)
	}
}

func TestContentManifestInvalidRecordsBeforeIO(t *testing.T) {
	digest := sha256.Sum256(nil)
	empty := hex.EncodeToString(digest[:])
	root := ContentFile{Path: ".", Directory: true}
	file := func(name string) ContentFile { return ContentFile{Path: name, SHA256: empty} }
	dir := func(name string) ContentFile { return ContentFile{Path: name, Directory: true} }
	cases := map[string][]ContentFile{
		"empty":               nil,
		"no-root":             {file("a")},
		"root-file":           {file(".")},
		"duplicate":           {root, file("a"), file("a")},
		"case-collision":      {root, file("a"), file("A")},
		"unicode-collision":   {root, file("s"), file("ſ")},
		"unicode-sigma":       {root, file("Σ"), file("ς")},
		"file-dir-conflict":   {root, file("a"), dir("a")},
		"file-parent":         {root, file("a"), file("a/b")},
		"missing-parent":      {root, file("a/b")},
		"parent-case":         {root, dir("A"), file("a/b")},
		"negative-size":       {root, {Path: "a", Size: -1, SHA256: empty}},
		"no-hash":             {root, {Path: "a"}},
		"short-hash":          {root, {Path: "a", SHA256: "abc"}},
		"non-hex":             {root, {Path: "a", SHA256: strings.Repeat("z", 64)}},
		"long-hash":           {root, {Path: "a", SHA256: strings.Repeat("a", 66)}},
		"directory-hash":      {root, {Path: "d", Directory: true, SHA256: empty}},
		"directory-size":      {root, {Path: "d", Directory: true, Size: 1}},
		"directory-negative":  {root, {Path: "d", Directory: true, Size: -1}},
		"excluded":            {root, dir("_unback_")},
		"excluded-descendant": {root, file("_unback_/a")},
		"excluded-prefix":     {root, file(".iosbackup-unback-job")},
	}
	for i, name := range []string{"", "/abs", "//server/share", "../escape", "a/../b", "./a", "a//b", "a/", "a/.", "a\\b", "C:/abs", "C:relative", "\\\\server\\share", "nul\x00x", "bad\xff", strings.Repeat("d/", 128) + "f", strings.Repeat("x", maxContentManifestPathBytes+1)} {
		cases[fmt.Sprintf("path-%d", i)] = []ContentFile{root, file(name)}
	}
	// A nonexistent destination proves malformed manifests are rejected first.
	destination := filepath.Join(t.TempDir(), "does-not-exist")
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			if err := VerifyContentManifest(context.Background(), destination, files); !errors.Is(err, ErrInvalid) {
				t.Fatalf("malformed manifest not rejected before I/O: %v", err)
			}
		})
	}
}

// A deterministic synchronous cancellation context avoids timing-dependent races.
// Err is only called by the scan goroutine in these tests.
type contentTestContext struct {
	context.Context
	calls int
	at    int
	hook  func()
}

func (c *contentTestContext) Err() error {
	c.calls++
	if c.calls == c.at && c.hook != nil {
		c.hook()
	}
	return c.Context.Err()
}

func TestContentManifestCancellation(t *testing.T) {
	source, destination := contentTestFixture(t)
	files := contentTestManifest(t, source)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := ContentManifest(ctx, source); !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("cancelled inventory: %v, %v", got, err)
	}
	if err := VerifyContentManifest(ctx, destination, files); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	expired, done := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer done()
	if _, err := ContentManifest(expired, source); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	// Cancel independently at every cooperative boundary, including validation,
	// all three tree passes, empty/nonempty file reads and sorting.
	for _, verify := range []bool{false, true} {
		run := func(ctx context.Context) error {
			if verify {
				return VerifyContentManifest(ctx, destination, files)
			}
			got, err := ContentManifest(ctx, source)
			if err != nil && got != nil {
				t.Fatal("partial manifest returned on failure")
			}
			return err
		}
		counter := &contentTestContext{Context: context.Background()}
		if err := run(counter); err != nil {
			t.Fatal(err)
		}
		for at := 1; at <= counter.calls; at++ {
			parent, cancel := context.WithCancel(context.Background())
			ctx := &contentTestContext{Context: parent, at: at, hook: cancel}
			err := run(ctx)
			cancel()
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("verify=%v cancellation checkpoint %d/%d: %v", verify, at, counter.calls, err)
			}
		}
	}
}

func TestContentManifestDetectsScanChanges(t *testing.T) {
	for _, kind := range []string{"before-hash", "after-hash", "same-content-replacement", "added", "removed", "root-replaced"} {
		t.Run(kind, func(t *testing.T) {
			source, _ := contentTestFixture(t)
			changed := false
			err := scanContentManifest(context.Background(), source, func(file ContentFile) error {
				trigger := file.Path == "nested/f"
				if kind == "before-hash" {
					trigger = file.Path == "."
				}
				if changed || !trigger {
					return nil
				}
				changed = true
				name := filepath.Join(source, "nested/f")
				switch kind {
				case "before-hash", "after-hash":
					info, err := os.Stat(name)
					if err != nil {
						return err
					}
					// Linux ctime updates can share one clock tick; advance it
					// before testing a restored-mtime mutation (no snapshot lease).
					time.Sleep(10 * time.Millisecond)
					contentTestWrite(t, name, []byte("tampered"))
					return os.Chtimes(name, info.ModTime(), info.ModTime())
				case "same-content-replacement":
					if err := os.Rename(name, filepath.Join(t.TempDir(), "old")); err != nil {
						return err
					}
					contentTestWrite(t, name, []byte("original"))
				case "added":
					contentTestWrite(t, filepath.Join(source, "nested/new"), nil)
				case "removed":
					return os.Remove(name)
				case "root-replaced":
					if err := os.Rename(source, source+"-detached"); err != nil {
						return err
					}
					return os.Mkdir(source, 0700)
				}
				return nil
			})
			if !changed || !errors.Is(err, ErrChanged) {
				t.Fatalf("scan change not detected: changed=%v, %v", changed, err)
			}
		})
	}
}

func TestContentManifestFileVersionAndNonblocking(t *testing.T) {
	for _, kind := range []string{"rewrite", "truncate", "grow", "replace", "symlink", "fifo", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			source := t.TempDir()
			name := filepath.Join(source, "file")
			contentTestWrite(t, name, bytes.Repeat([]byte("a"), 300_000))
			root, err := openSafeRoot(source)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			observed, err := root.Lstat("file")
			if err != nil {
				t.Fatal(err)
			}
			parent, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			ctx := &contentTestContext{Context: parent, at: 3, hook: func() {
				// Third Err call occurs between the first and second read.
				switch kind {
				case "rewrite":
					// Separate ctime ticks while restoring mtime, as in the
					// package's existing sameFileVersion mutation tests.
					time.Sleep(10 * time.Millisecond)
					contentTestWrite(t, name, bytes.Repeat([]byte("b"), 300_000))
					if err := os.Chtimes(name, observed.ModTime(), observed.ModTime()); err != nil {
						t.Fatal(err)
					}
				case "truncate":
					if err := os.Truncate(name, 0); err != nil {
						t.Fatal(err)
					}
				case "grow":
					if err := os.Truncate(name, 600_000); err != nil {
						t.Fatal(err)
					}
				case "replace", "symlink", "fifo":
					if err := os.Rename(name, filepath.Join(source, "old")); err != nil {
						t.Fatal(err)
					}
					if kind == "replace" {
						contentTestWrite(t, name, bytes.Repeat([]byte("a"), 300_000))
					} else if kind == "symlink" {
						if err := os.Symlink("old", name); err != nil {
							t.Fatal(err)
						}
					} else if err := syscall.Mkfifo(name, 0600); err != nil {
						t.Fatal(err)
					}
				case "cancel":
					cancel()
				}
			}}
			if kind == "symlink" || kind == "fifo" {
				ctx.at = 1 // Swap after Lstat, BEFORE OpenFile: must not follow/block.
			}
			got, err := hashContentFile(ctx, root, "file", observed, make([]byte, 128<<10))
			if err == nil || got != "" {
				t.Fatalf("file race accepted: %q, %v", got, err)
			}
			if kind == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if kind != "cancel" && errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("nonblocking race timed out")
			}
		})
	}
}

func TestContentManifestRejectsUnportableSource(t *testing.T) {
	for _, kind := range []string{"case", "backslash", "depth"} {
		t.Run(kind, func(t *testing.T) {
			source := t.TempDir()
			switch kind {
			case "case":
				contentTestWrite(t, filepath.Join(source, "a"), nil)
				contentTestWrite(t, filepath.Join(source, "A"), nil)
			case "backslash":
				contentTestWrite(t, filepath.Join(source, "a\\b"), nil)
			case "depth":
				if err := os.MkdirAll(filepath.Join(source, strings.Repeat("d/", 129)), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if got, err := ContentManifest(context.Background(), source); err == nil || got != nil {
				t.Fatalf("unrepresentable source accepted: %v", err)
			}
		})
	}
}

func TestContentManifestLimitsAndMillionRecords(t *testing.T) {
	if maxContentManifestEntries < 2_000_000 {
		t.Fatal("limit must accommodate million-entry backups")
	}
	tooMany := make([]ContentFile, maxContentManifestEntries+1)
	if _, err := contentManifestIndex(context.Background(), tooMany); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized record set accepted: %v", err)
	}
	tooMany = nil
	if testing.Short() {
		t.Skip("million-record validation in full test run")
	}
	files := make([]ContentFile, 1_000_001)
	files[0] = ContentFile{Path: ".", Directory: true}
	sum := sha256.Sum256(nil)
	digest := hex.EncodeToString(sum[:])
	for i := 1; i < len(files); i++ {
		files[i] = ContentFile{Path: fmt.Sprintf("%08d", i), SHA256: digest}
	}
	index, err := contentManifestIndex(context.Background(), files)
	if err != nil || len(index) != len(files) {
		t.Fatalf("million-entry manifest rejected: %v", err)
	}
}

func TestContentManifestLargeSort(t *testing.T) {
	files := make([]ContentFile, 10_000)
	for i := range files {
		files[i] = ContentFile{Path: fmt.Sprintf("%08d", len(files)-i)}
	}
	want := append([]ContentFile(nil), files...)
	sort.Slice(want, func(i, j int) bool { return want[i].Path < want[j].Path })
	if err := sortContentManifest(context.Background(), files); err != nil || !reflect.DeepEqual(files, want) {
		t.Fatalf("large manifest sort failed: %v", err)
	}
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &contentTestContext{Context: parent, at: 100, hook: cancel}
	if err := sortContentManifest(ctx, files); !errors.Is(err, context.Canceled) {
		t.Fatalf("large sort did not cancel: %v", err)
	}
}
