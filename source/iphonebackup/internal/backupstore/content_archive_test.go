package backupstore

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

func archiveTestFile(name, data string) ContentFile {
	return ContentFile{Path: name, Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data)))}
}

func archiveTestFixture(t *testing.T) (string, []ContentFile) {
	t.Helper()
	source := t.TempDir()
	for _, name := range []string{"empty", "中文", "中文/empty", "nested", "nested/_unback_", "nested/.iosbackup-unback-job"} {
		if err := os.Mkdir(filepath.Join(source, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string]string{
		"zero": "", "中文/数据": "中文内容", "nested/_unback_/keep": "nested exclusion name",
		"nested/.iosbackup-unback-job/keep": "nested prefix", ".hidden": "hidden", "a.tmp": "temporary",
		"_unback_other": "near match", ".iosbackup-unback": "near prefix", "payload": strings.Repeat("abcd", 100_000),
	} {
		contentTestWrite(t, filepath.Join(source, name), []byte(data))
	}
	for _, name := range []string{"_unback_", ".iosbackup-unback-job"} {
		if err := os.Symlink("missing", filepath.Join(source, name)); err != nil {
			t.Fatal(err)
		}
	}
	return source, contentTestManifest(t, source)
}

func archiveTestExport(t *testing.T, source string, files []ContentFile) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := ExportContentTar(context.Background(), source, files, &out); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

type archiveTestEntry struct {
	header tar.Header
	data   string
}

func archiveTestEntryFor(name, data string, directory bool) archiveTestEntry {
	kind := byte(tar.TypeReg)
	if directory {
		kind = tar.TypeDir
	}
	return archiveTestEntry{header: tar.Header{Name: name, Typeflag: kind, Mode: 07777, Uid: 1234, Gid: 4321, Uname: "untrusted", Gname: "untrusted", Size: int64(len(data))}, data: data}
}

func archiveTestTar(t *testing.T, entries []archiveTestEntry, complete bool) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := tar.NewWriter(&out)
	if complete {
		entries = append(append([]archiveTestEntry(nil), entries...), archiveTestEntryFor(contentArchiveComplete, contentArchiveSchema, false))
	}
	for _, entry := range entries {
		if err := writer.WriteHeader(&entry.header); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(writer, entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func archiveTestSmall(t *testing.T) ([]ContentFile, []archiveTestEntry, []byte) {
	t.Helper()
	files := []ContentFile{{Path: ".", Directory: true}, archiveTestFile("file", "original")}
	entries := []archiveTestEntry{archiveTestEntryFor(".", "", true), archiveTestEntryFor("file", "original", false)}
	return files, entries, archiveTestTar(t, entries, true)
}

func TestContentArchiveRoundTrip(t *testing.T) {
	source, files := archiveTestFixture(t)
	before := contentTestSnapshotTree(t, source)
	for i := range files {
		files[i].SHA256 = strings.ToUpper(files[i].SHA256)
	}
	for i, j := 0, len(files)-1; i < j; i, j = i+1, j-1 {
		files[i], files[j] = files[j], files[i]
	}
	original := append([]ContentFile(nil), files...)
	data := archiveTestExport(t, source, files)
	reader := tar.NewReader(bytes.NewReader(data))
	count := 0
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		count++
		if h.Mode != 0755 || h.Uid != 0 || h.Gid != 0 || h.Uname != "" || h.Gname != "" {
			t.Fatalf("leaked metadata: %+v", h)
		}
		if h.Name == contentArchiveComplete && count != len(files)+1 {
			t.Fatal("marker not last")
		}
	}
	if count != len(files)+1 {
		t.Fatalf("members: %d", count)
	}
	destination := filepath.Join(t.TempDir(), "new")
	if err := ImportContentTar(context.Background(), destination, files, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if err := VerifyContentManifest(context.Background(), destination, files); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"_unback_", ".iosbackup-unback-job", contentArchiveComplete} {
		if _, err := os.Lstat(filepath.Join(destination, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("excluded/marker materialized: %s: %v", name, err)
		}
	}
	if !reflect.DeepEqual(files, original) {
		t.Fatal("caller manifest modified")
	}
	after := contentTestSnapshotTree(t, source)
	for name, old := range before {
		now := after[name]
		if !os.SameFile(old.info, now.info) || old.info.Mode() != now.info.Mode() || fileIdentity(old.info) != fileIdentity(now.info) || !bytes.Equal(old.data, now.data) {
			t.Fatalf("source changed: %s", name)
		}
	}
}

type archiveTestBoundedReader struct {
	in    io.Reader
	max   int
	bytes int64
}

func (r *archiveTestBoundedReader) Read(p []byte) (int, error) {
	if len(p) > r.max {
		return 0, fmt.Errorf("oversized read: %d", len(p))
	}
	n, err := r.in.Read(p)
	r.bytes += int64(n)
	return n, err
}

type archiveTestBoundedWriter struct {
	out io.Writer
	max int
}

func (w archiveTestBoundedWriter) Write(p []byte) (int, error) {
	if len(p) > w.max {
		return 0, fmt.Errorf("oversized write: %d", len(p))
	}
	return w.out.Write(p)
}

func TestContentArchiveLargeStreaming(t *testing.T) {
	source := t.TempDir()
	file, err := os.Create(filepath.Join(source, "large"))
	if err != nil {
		t.Fatal(err)
	}
	buffer := bytes.Repeat([]byte("streamed"), contentArchiveBufferSize/8)
	for range 256 {
		if _, err = file.Write(buffer); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = file.Write([]byte("end")); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	files := contentTestManifest(t, source)
	input, output := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := ExportContentTar(context.Background(), source, files, archiveTestBoundedWriter{out: output, max: contentArchiveBufferSize})
		output.CloseWithError(err)
		done <- err
	}()
	reader := &archiveTestBoundedReader{in: input, max: contentArchiveBufferSize}
	destination := filepath.Join(t.TempDir(), "new")
	err = ImportContentTar(context.Background(), destination, files, reader)
	input.CloseWithError(err)
	exportErr := <-done
	if err != nil || exportErr != nil {
		t.Fatalf("import=%v export=%v", err, exportErr)
	}
	if reader.bytes < 32<<20 || reader.bytes > (32<<20)+8192 {
		t.Fatalf("streamed bytes: %d", reader.bytes)
	}
	if err = VerifyContentManifest(context.Background(), destination, files); err != nil {
		t.Fatal(err)
	}
}

func TestContentArchiveLongPAXPath(t *testing.T) {
	source := t.TempDir()
	dir := strings.Repeat("长", 40)
	if err := os.Mkdir(filepath.Join(source, dir), 0700); err != nil {
		t.Fatal(err)
	}
	contentTestWrite(t, filepath.Join(source, dir, strings.Repeat("f", 180)), []byte("long path"))
	files := contentTestManifest(t, source)
	data := archiveTestExport(t, source, files)
	if err := ImportContentTar(context.Background(), filepath.Join(t.TempDir(), "new"), files, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
}

func TestContentArchiveInvalidManifestBeforeIO(t *testing.T) {
	root := ContentFile{Path: ".", Directory: true}
	file := archiveTestFile("a", "")
	huge := file
	huge.Size = math.MaxInt64
	cases := map[string][]ContentFile{
		"empty": nil, "missing-root": {file}, "duplicate": {root, file, file},
		"case": {root, file, archiveTestFile("A", "")}, "unicode-fold": {root, archiveTestFile("s", ""), archiveTestFile("ſ", "")},
		"parent": {root, archiveTestFile("missing/file", "")}, "bad-hash": {root, {Path: "a", SHA256: "x"}},
		"negative": {root, {Path: "a", Size: -1, SHA256: file.SHA256}}, "overflow": {root, huge, archiveTestFile("b", "x")},
		"reserved": {root, archiveTestFile(contentArchiveComplete, "")}, "reserved-case": {root, archiveTestFile(strings.ToUpper(contentArchiveComplete), "")},
		"reserved-tree": {root, {Path: contentArchiveComplete, Directory: true}, archiveTestFile(contentArchiveComplete+"/f", "")},
	}
	for _, name := range []string{"../escape", "/absolute", "a\\b", "C:/file", "./a", "a//b", "_unback_", ".iosbackup-unback-job", "a/"} {
		cases[name] = []ContentFile{root, archiveTestFile(name, "")}
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			destination := filepath.Join(t.TempDir(), "new")
			if err := ImportContentTar(context.Background(), destination, files, archiveTestPanicIO{}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("import validation: %v", err)
			}
			if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("invalid manifest created destination")
			}
			if err := ExportContentTar(context.Background(), destination, files, archiveTestPanicIO{}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("export validation: %v", err)
			}
		})
	}
}

type archiveTestPanicIO struct{}

func (archiveTestPanicIO) Read([]byte) (int, error)  { panic("unexpected read") }
func (archiveTestPanicIO) Write([]byte) (int, error) { panic("unexpected write") }

func TestContentArchiveExistingDestinationUntouched(t *testing.T) {
	files, _, _ := archiveTestSmall(t)
	for _, kind := range []string{"empty", "nonempty", "file", "symlink", "dangling", "parent-symlink"} {
		t.Run(kind, func(t *testing.T) {
			base := t.TempDir()
			destination := filepath.Join(base, "target")
			switch kind {
			case "empty", "nonempty":
				if err := os.Mkdir(destination, 0700); err != nil {
					t.Fatal(err)
				}
				if kind == "nonempty" {
					contentTestWrite(t, filepath.Join(destination, "keep"), []byte("unchanged"))
				}
			case "file":
				contentTestWrite(t, destination, []byte("unchanged"))
			case "symlink", "dangling", "parent-symlink":
				to := filepath.Join(base, "missing")
				if kind != "dangling" {
					to = t.TempDir()
				}
				if err := os.Symlink(to, destination); err != nil {
					t.Fatal(err)
				}
				if kind == "parent-symlink" {
					destination = filepath.Join(destination, "new")
				}
			}
			before := contentTestSnapshotTree(t, base)
			if err := ImportContentTar(context.Background(), destination, files, archiveTestPanicIO{}); err == nil {
				t.Fatal("existing/unsafe target accepted")
			}
			after := contentTestSnapshotTree(t, base)
			if len(before) != len(after) {
				t.Fatal("existing target modified")
			}
			for name, old := range before {
				now := after[name]
				if !os.SameFile(old.info, now.info) || fileIdentity(old.info) != fileIdentity(now.info) || !bytes.Equal(old.data, now.data) {
					t.Fatalf("changed %s", name)
				}
			}
		})
	}
}

func TestContentArchiveMaliciousMembers(t *testing.T) {
	files, initial, good := archiveTestSmall(t)
	cases := map[string][]byte{}
	for _, name := range []string{"../escape", "/absolute", "a\\b", "C:/file", "./file", "a/../file", "FILE", "extra", "_unback_", ".iosbackup-unback-job"} {
		entries := append([]archiveTestEntry(nil), initial...)
		entries[1].header.Name = name
		cases["path-"+name] = archiveTestTar(t, entries, true)
	}
	for _, kind := range []byte{tar.TypeSymlink, tar.TypeLink, tar.TypeFifo, tar.TypeChar, tar.TypeBlock, tar.TypeDir} {
		entries := append([]archiveTestEntry(nil), initial...)
		entries[1] = archiveTestEntryFor("file", "", kind == tar.TypeDir)
		entries[1].header.Typeflag = kind
		if kind == tar.TypeSymlink || kind == tar.TypeLink {
			entries[1].header.Linkname = "../outside"
		}
		cases[fmt.Sprintf("type-%c", kind)] = archiveTestTar(t, entries, true)
	}
	cases["duplicate"] = archiveTestTar(t, []archiveTestEntry{initial[0], initial[0], initial[1]}, true)
	cases["extra"] = archiveTestTar(t, append(initial, archiveTestEntryFor("extra", "x", false)), true)
	cases["missing"] = archiveTestTar(t, initial[:1], true)
	cases["no-marker"] = archiveTestTar(t, initial, false)
	cases["marker-too-early"] = archiveTestTar(t, nil, true)
	for _, data := range []string{"tampered", "short", "longer-than-original"} {
		cases["data-"+data] = archiveTestTar(t, []archiveTestEntry{initial[0], archiveTestEntryFor("file", data, false)}, true)
	}
	badMarker := append(append([]archiveTestEntry(nil), initial...), archiveTestEntryFor(contentArchiveComplete, strings.Repeat("x", len(contentArchiveSchema)), false))
	cases["bad-schema"] = archiveTestTar(t, badMarker, false)
	cases["after-marker"] = archiveTestTar(t, append(badMarker[:2], archiveTestEntryFor(contentArchiveComplete, contentArchiveSchema, false), archiveTestEntryFor("extra", "", false)), false)
	cases["trailing-byte"] = append(append([]byte(nil), good...), 'x')
	cases["trailing-zero"] = append(append([]byte(nil), good...), 0)
	cases["concatenated"] = append(append([]byte(nil), good...), good...)
	padding := append([]byte(nil), good...)
	padding[1024+len("original")] = 1
	cases["nonzero-padding"] = padding
	checksum := append([]byte(nil), good...)
	checksum[0] ^= 1
	cases["checksum"] = checksum
	trailingSlash := append([]byte(nil), good...)
	copy(trailingSlash[512:612], make([]byte, 100))
	copy(trailingSlash[512:612], "file/")
	archiveTestChecksum(trailingSlash[512:1024])
	cases["regular-trailing-slash"] = trailingSlash
	for _, kind := range []byte{tar.TypeGNUSparse, tar.TypeGNULongName, tar.TypeGNULongLink, tar.TypeXGlobalHeader} {
		data := append([]byte(nil), good...)
		data[512+156] = kind
		archiveTestChecksum(data[512:1024])
		cases[fmt.Sprintf("raw-type-%c", kind)] = data
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			destination := filepath.Join(t.TempDir(), "new")
			if err := ImportContentTar(context.Background(), destination, files, bytes.NewReader(data)); err == nil {
				t.Fatal("malicious stream accepted")
			}
			if info, err := os.Lstat(destination); err != nil || !info.IsDir() {
				t.Fatalf("failed copy removed: %v", err)
			}
		})
	}
}

func archiveTestChecksum(block []byte) {
	for i := 148; i < 156; i++ {
		block[i] = ' '
	}
	var sum int
	for _, b := range block {
		sum += int(b)
	}
	copy(block[148:156], fmt.Sprintf("%06o\x00 ", sum))
}

func archiveTestPAXRecord(key, value string) string {
	body := " " + key + "=" + value + "\n"
	n := len(body) + 1
	for {
		out := fmt.Sprintf("%d%s", n, body)
		if len(out) == n {
			return out
		}
		n = len(out)
	}
}

func archiveTestPAX(t *testing.T, body string, next []byte) []byte {
	t.Helper()
	data := archiveTestTar(t, []archiveTestEntry{archiveTestEntryFor("pax", body, false)}, false)
	data[156] = tar.TypeXHeader
	archiveTestChecksum(data[:512])
	return append(data[:len(data)-1024], next...)
}

func TestContentArchivePAXAndSizeBounds(t *testing.T) {
	files, _, good := archiveTestSmall(t)
	for _, key := range []string{"GNU.sparse.map", "GNU.sparse.size", "GNU.sparse.major", "SCHILY.realsize", "linkpath", "unknown"} {
		t.Run(key, func(t *testing.T) {
			data := append(append([]byte(nil), good[:512]...), archiveTestPAX(t, archiveTestPAXRecord(key, "0"), good[512:])...)
			if err := ImportContentTar(context.Background(), filepath.Join(t.TempDir(), "new"), files, bytes.NewReader(data)); err == nil {
				t.Fatal("unsafe PAX accepted")
			}
		})
	}
	for _, kind := range []string{"huge-size", "negative-size", "oversized-pax", "metadata-chain", "pax-size-mismatch", "pax-path-escape"} {
		t.Run(kind, func(t *testing.T) {
			data := append([]byte(nil), good...)
			switch kind {
			case "huge-size":
				copy(data[512+124:512+136], []byte("77777777777\x00"))
				archiveTestChecksum(data[512:1024])
			case "negative-size":
				for i := 512 + 124; i < 512+136; i++ {
					data[i] = 255
				}
				archiveTestChecksum(data[512:1024])
			case "oversized-pax":
				data[156] = tar.TypeXHeader
				copy(data[124:136], []byte("77777777777\x00"))
				archiveTestChecksum(data[:512])
			case "metadata-chain":
				data = archiveTestPAX(t, archiveTestPAXRecord("path", "."), archiveTestPAX(t, archiveTestPAXRecord("path", "."), good))
			case "pax-size-mismatch":
				data = append(append([]byte(nil), good[:512]...), archiveTestPAX(t, archiveTestPAXRecord("size", "9223372036854775807"), good[512:])...)
			case "pax-path-escape":
				data = append(append([]byte(nil), good[:512]...), archiveTestPAX(t, archiveTestPAXRecord("path", "../escape"), good[512:])...)
			}
			reader := &archiveTestBoundedReader{in: io.MultiReader(bytes.NewReader(data), archiveTestInfinite{}), max: contentArchiveBufferSize}
			if err := ImportContentTar(context.Background(), filepath.Join(t.TempDir(), "new"), files, reader); err == nil {
				t.Fatal("unbounded/invalid header accepted")
			}
			if reader.bytes > 4096 {
				t.Fatalf("read beyond header bound: %d", reader.bytes)
			}
		})
	}
	t.Run("pax-size-valid", func(t *testing.T) {
		data := append(append([]byte(nil), good[:512]...), archiveTestPAX(t, archiveTestPAXRecord("size", "8"), good[512:])...)
		if err := ImportContentTar(context.Background(), filepath.Join(t.TempDir(), "new"), files, bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	})
}

type archiveTestInfinite struct{}

func (archiveTestInfinite) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

func TestContentArchiveBoundedTail(t *testing.T) {
	files, _, good := archiveTestSmall(t)
	reader := &archiveTestBoundedReader{in: io.MultiReader(bytes.NewReader(good), archiveTestInfinite{}), max: contentArchiveBufferSize}
	if err := ImportContentTar(context.Background(), filepath.Join(t.TempDir(), "new"), files, reader); err == nil {
		t.Fatal("infinite tail accepted")
	}
	if reader.bytes != int64(len(good)+1) {
		t.Fatalf("unbounded tail consumed: %d", reader.bytes)
	}
}

func TestContentArchiveTruncation(t *testing.T) {
	files, _, good := archiveTestSmall(t)
	for _, cut := range []int{0, 1, 511, 512, 513, 1023, 1024, 1027, 1032, 1535, 1536, 2047, 2048, 2050, 2560, len(good) - 513, len(good) - 512, len(good) - 1} {
		t.Run(fmt.Sprint(cut), func(t *testing.T) {
			if err := ImportContentTar(context.Background(), filepath.Join(t.TempDir(), "new"), files, bytes.NewReader(good[:cut])); err == nil {
				t.Fatal("truncated stream accepted")
			}
		})
	}
}

type archiveTestHookWriter struct {
	out  io.Writer
	hook func([]byte)
}

func (w archiveTestHookWriter) Write(p []byte) (int, error) {
	if w.hook != nil {
		w.hook(p)
	}
	return w.out.Write(p)
}

type archiveTestHookReader struct {
	in   io.Reader
	hook func()
}

func (r *archiveTestHookReader) Read(p []byte) (int, error) {
	if r.hook != nil {
		hook := r.hook
		r.hook = nil
		hook()
	}
	return r.in.Read(p)
}

func TestContentArchiveSourceChanges(t *testing.T) {
	for _, kind := range []string{"hash-before", "same-length-during", "grow", "truncate", "replace", "extra", "missing", "root-replaced", "symlink", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			source := t.TempDir()
			name := filepath.Join(source, "file")
			contentTestWrite(t, name, bytes.Repeat([]byte("a"), 300_000))
			files := contentTestManifest(t, source)
			if kind == "hash-before" {
				contentTestWrite(t, name, bytes.Repeat([]byte("b"), 300_000))
			}
			var out bytes.Buffer
			changed := false
			writer := archiveTestHookWriter{out: &out, hook: func(p []byte) {
				if changed || len(p) < contentArchiveBufferSize || kind == "hash-before" {
					return
				}
				changed = true
				var err error
				switch kind {
				case "same-length-during":
					contentTestWrite(t, name, bytes.Repeat([]byte("b"), 300_000))
				case "grow":
					err = os.Truncate(name, 600_000)
				case "truncate":
					err = os.Truncate(name, 1)
				case "replace", "symlink", "fifo":
					err = os.Rename(name, filepath.Join(t.TempDir(), "old"))
					if err == nil {
						if kind == "replace" {
							contentTestWrite(t, name, bytes.Repeat([]byte("a"), 300_000))
						} else if kind == "symlink" {
							err = os.Symlink("missing", name)
						} else {
							err = syscall.Mkfifo(name, 0600)
						}
					}
				case "extra":
					contentTestWrite(t, filepath.Join(source, "extra"), nil)
				case "missing":
					err = os.Remove(name)
				case "root-replaced":
					err = os.Rename(source, source+"-detached")
					if err == nil {
						t.Cleanup(func() { os.RemoveAll(source + "-detached") })
						err = os.Mkdir(source, 0700)
					}
				}
				if err != nil {
					t.Fatal(err)
				}
			}}
			if err := ExportContentTar(context.Background(), source, files, writer); err == nil {
				t.Fatal("changed source accepted")
			}
			if bytes.Contains(out.Bytes(), []byte(contentArchiveComplete)) {
				t.Fatal("failed export emitted completion marker")
			}
			if err := ImportContentTar(context.Background(), filepath.Join(t.TempDir(), "partial"), files, bytes.NewReader(out.Bytes())); err == nil {
				t.Fatal("failed stream appeared complete")
			}
		})
	}
}

func TestContentArchiveSourceSetAndUnsafe(t *testing.T) {
	for _, kind := range []string{"extra-file", "extra-dir", "missing-file", "missing-dir", "case", "symlink", "fifo", "root-symlink"} {
		t.Run(kind, func(t *testing.T) {
			source := t.TempDir()
			contentTestWrite(t, filepath.Join(source, "file"), []byte("original"))
			if err := os.Mkdir(filepath.Join(source, "empty"), 0700); err != nil {
				t.Fatal(err)
			}
			files := contentTestManifest(t, source)
			var err error
			switch kind {
			case "extra-file":
				contentTestWrite(t, filepath.Join(source, "extra"), nil)
			case "extra-dir":
				err = os.Mkdir(filepath.Join(source, "extra"), 0700)
			case "missing-file":
				err = os.Remove(filepath.Join(source, "file"))
			case "missing-dir":
				err = os.Remove(filepath.Join(source, "empty"))
			case "case":
				err = os.Rename(filepath.Join(source, "file"), filepath.Join(source, "FILE"))
			case "symlink":
				err = os.Symlink("file", filepath.Join(source, "unsafe"))
			case "fifo":
				err = syscall.Mkfifo(filepath.Join(source, "unsafe"), 0600)
			case "root-symlink":
				link := filepath.Join(t.TempDir(), "link")
				err = os.Symlink(source, link)
				source = link + "/"
			}
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err = ExportContentTar(context.Background(), source, files, &out); err == nil {
				t.Fatal("unsafe/different source accepted")
			}
			if bytes.Contains(out.Bytes(), []byte(contentArchiveComplete)) {
				t.Fatal("unsafe export marked complete")
			}
		})
	}
}

func TestContentArchiveDestinationChanges(t *testing.T) {
	files := []ContentFile{{Path: ".", Directory: true}, {Path: "d", Directory: true}, archiveTestFile("d/file", "original")}
	entries := []archiveTestEntry{archiveTestEntryFor(".", "", true), archiveTestEntryFor("d/", "", true), archiveTestEntryFor("d/file", "original", false)}
	good := archiveTestTar(t, entries, true)
	for _, kind := range []string{"root", "parent", "directory-symlink", "file-symlink", "existing-file", "extra-file"} {
		t.Run(kind, func(t *testing.T) {
			base, outside := t.TempDir(), t.TempDir()
			parent := filepath.Join(base, "parent")
			if err := os.Mkdir(parent, 0700); err != nil {
				t.Fatal(err)
			}
			destination := filepath.Join(parent, "new")
			reader := &archiveTestHookReader{in: bytes.NewReader(good), hook: func() {
				var err error
				switch kind {
				case "root", "parent":
					name := destination
					if kind == "parent" {
						name = parent
					}
					err = os.Rename(name, name+"-old")
					if err == nil {
						err = os.Mkdir(name, 0700)
					}
				case "directory-symlink":
					name := filepath.Join(destination, "d")
					err = os.Rename(name, name+"-old")
					if err == nil {
						err = os.Symlink(outside, name)
					}
				case "file-symlink":
					err = os.Symlink(filepath.Join(outside, "file"), filepath.Join(destination, "d/file"))
				case "existing-file":
					contentTestWrite(t, filepath.Join(destination, "d/file"), []byte("keep"))
				case "extra-file":
					contentTestWrite(t, filepath.Join(destination, "extra"), nil)
				}
				if err != nil {
					t.Fatal(err)
				}
			}}
			if err := ImportContentTar(context.Background(), destination, files, reader); err == nil {
				t.Fatal("changed destination accepted")
			}
			if _, err := os.Lstat(filepath.Join(outside, "file")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("escaped destination")
			}
			if kind == "existing-file" {
				data, err := os.ReadFile(filepath.Join(destination, "d/file"))
				if err != nil || string(data) != "keep" {
					t.Fatal("preexisting file overwritten")
				}
			}
		})
	}
}

func TestContentArchiveCancellation(t *testing.T) {
	source := t.TempDir()
	contentTestWrite(t, filepath.Join(source, "file"), []byte("original"))
	files := contentTestManifest(t, source)
	good := archiveTestExport(t, source, files)
	for _, operation := range []string{"export", "import"} {
		t.Run(operation, func(t *testing.T) {
			run := func(ctx context.Context) error {
				if operation == "export" {
					return ExportContentTar(ctx, source, files, io.Discard)
				}
				return ImportContentTar(ctx, filepath.Join(t.TempDir(), "new"), files, bytes.NewReader(good))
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
					t.Fatalf("checkpoint %d/%d: %v", at, counter.calls, err)
				}
			}
			t.Logf("cancellation checkpoints: %d", counter.calls)
			expired, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
			defer cancel()
			if err := run(expired); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
		})
	}
}

type archiveTestErrorIO struct {
	err error
}

func (r archiveTestErrorIO) Read([]byte) (int, error)  { return 0, r.err }
func (r archiveTestErrorIO) Write([]byte) (int, error) { return 0, r.err }

func TestContentArchiveIOErrors(t *testing.T) {
	files, _, good := archiveTestSmall(t)
	sentinel := errors.New("synthetic I/O failure")
	for _, cut := range []int{0, 512, 1026, 2048, len(good)} {
		t.Run(fmt.Sprintf("read-%d", cut), func(t *testing.T) {
			in := io.MultiReader(bytes.NewReader(good[:cut]), archiveTestErrorIO{err: sentinel})
			if err := ImportContentTar(context.Background(), filepath.Join(t.TempDir(), "new"), files, in); !errors.Is(err, sentinel) {
				t.Fatalf("lost reader error: %v", err)
			}
		})
	}
	t.Run("no-progress", func(t *testing.T) {
		if err := ImportContentTar(context.Background(), filepath.Join(t.TempDir(), "new"), files, archiveTestErrorIO{}); !errors.Is(err, io.ErrNoProgress) {
			t.Fatal(err)
		}
	})
	source := t.TempDir()
	contentTestWrite(t, filepath.Join(source, "file"), []byte("original"))
	for _, kind := range []string{"error", "short", "mid-data", "cancel-data"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var out bytes.Buffer
			var writer io.Writer
			want := sentinel
			switch kind {
			case "error":
				writer = archiveTestErrorIO{err: sentinel}
			case "short":
				writer = archiveTestErrorIO{}
				want = io.ErrShortWrite
			case "mid-data":
				writer = &archiveTestFailWriter{out: &out, remaining: 1026, err: sentinel}
			case "cancel-data":
				writer = archiveTestHookWriter{out: &out, hook: func(p []byte) {
					if string(p) == "original" {
						cancel()
					}
				}}
				want = context.Canceled
			}
			if err := ExportContentTar(ctx, source, files, writer); !errors.Is(err, want) {
				t.Fatalf("lost writer error: %v", err)
			}
			if bytes.Contains(out.Bytes(), []byte(contentArchiveComplete)) {
				t.Fatal("failed stream marked complete")
			}
			if err := ImportContentTar(context.Background(), filepath.Join(t.TempDir(), "partial"), files, bytes.NewReader(out.Bytes())); err == nil {
				t.Fatal("failed stream accepted")
			}
		})
	}
}

type archiveTestFailWriter struct {
	out       io.Writer
	remaining int
	err       error
}

func (w *archiveTestFailWriter) Write(p []byte) (int, error) {
	if len(p) > w.remaining {
		n, _ := w.out.Write(p[:w.remaining])
		w.remaining = 0
		return n, w.err
	}
	n, err := w.out.Write(p)
	w.remaining -= n
	return n, err
}

func TestContentArchiveEmptyAndUnordered(t *testing.T) {
	t.Run("root-only", func(t *testing.T) {
		source := t.TempDir()
		files := contentTestManifest(t, source)
		data := archiveTestExport(t, source, files)
		if err := ImportContentTar(context.Background(), filepath.Join(t.TempDir(), "new"), files, bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("child-before-directory", func(t *testing.T) {
		files := []ContentFile{archiveTestFile("d/f", ""), {Path: "d", Directory: true}, {Path: ".", Directory: true}}
		entries := []archiveTestEntry{archiveTestEntryFor("d/f", "", false), archiveTestEntryFor("d/", "", true), archiveTestEntryFor("./", "", true)}
		destination := filepath.Join(t.TempDir(), "new")
		if err := ImportContentTar(context.Background(), destination, files, bytes.NewReader(archiveTestTar(t, entries, true))); err != nil {
			t.Fatal(err)
		}
		if err := VerifyContentManifest(context.Background(), destination, files); err != nil {
			t.Fatal(err)
		}
	})
}

type archiveTestAlignedErrorReader struct {
	in        io.Reader
	remaining int
	err       error
}

func (r *archiveTestAlignedErrorReader) Read(p []byte) (int, error) {
	n, err := r.in.Read(p)
	r.remaining -= n
	if r.remaining == 0 {
		return n, r.err
	}
	return n, err
}

func TestContentArchiveAlignedReaderErrors(t *testing.T) {
	files, _, good := archiveTestSmall(t)
	failure := errors.New("complete read with error")
	for _, boundary := range []int{512, 1024, 1032, 1536, 2048, 2048 + len(contentArchiveSchema), 2560, len(good)} {
		t.Run(fmt.Sprint(boundary), func(t *testing.T) {
			reader := &archiveTestAlignedErrorReader{in: bytes.NewReader(good), remaining: boundary, err: failure}
			if err := ImportContentTar(context.Background(), filepath.Join(t.TempDir(), "new"), files, reader); !errors.Is(err, failure) {
				t.Fatalf("ReadFull lost I/O failure: %v", err)
			}
		})
	}
}

func TestContentArchiveFinalWriterErrors(t *testing.T) {
	source := t.TempDir()
	contentTestWrite(t, filepath.Join(source, "file"), []byte("original"))
	files := contentTestManifest(t, source)
	good := archiveTestExport(t, source, files)
	failure := errors.New("final writer failure")
	for _, cut := range []int{1536, 1600, 2048, 2050, 2560, len(good) - 512, len(good) - 1} {
		t.Run(fmt.Sprint(cut), func(t *testing.T) {
			var output bytes.Buffer
			writer := &archiveTestFailWriter{out: &output, remaining: cut, err: failure}
			if err := ExportContentTar(context.Background(), source, files, writer); !errors.Is(err, failure) {
				t.Fatalf("lost final write error: %v", err)
			}
			if err := ImportContentTar(context.Background(), filepath.Join(t.TempDir(), "new"), files, bytes.NewReader(output.Bytes())); err == nil {
				t.Fatal("incomplete finalization accepted")
			}
		})
	}
}

func TestContentArchiveSourceAfterHash(t *testing.T) {
	for _, kind := range []string{"rewrite-restored-mtime", "same-content-replacement", "empty-dir-added", "root-renamed"} {
		t.Run(kind, func(t *testing.T) {
			source := t.TempDir()
			for _, name := range []string{"a", "b"} {
				contentTestWrite(t, filepath.Join(source, name), []byte(name+" payload"))
			}
			files := contentTestManifest(t, source)
			var output bytes.Buffer
			first, changed := "", false
			writer := archiveTestHookWriter{out: &output, hook: func(p []byte) {
				if len(p) != len("a payload") || !bytes.HasSuffix(p, []byte(" payload")) {
					return
				}
				if first == "" {
					first = string(p[:1])
					return
				}
				if changed {
					return
				}
				changed = true
				name := filepath.Join(source, first)
				var err error
				switch kind {
				case "rewrite-restored-mtime":
					info, statErr := os.Stat(name)
					if statErr != nil {
						t.Fatal(statErr)
					}
					time.Sleep(10 * time.Millisecond)
					contentTestWrite(t, name, []byte("rewritten"))
					err = os.Chtimes(name, info.ModTime(), info.ModTime())
				case "same-content-replacement":
					err = os.Rename(name, filepath.Join(t.TempDir(), "old"))
					if err == nil {
						contentTestWrite(t, name, []byte(first+" payload"))
					}
				case "empty-dir-added":
					err = os.Mkdir(filepath.Join(source, "extra"), 0700)
				case "root-renamed":
					err = os.Rename(source, filepath.Join(t.TempDir(), "detached"))
					if err == nil {
						err = os.Mkdir(source, 0700)
					}
				}
				if err != nil {
					t.Fatal(err)
				}
			}}
			if err := ExportContentTar(context.Background(), source, files, writer); !errors.Is(err, ErrChanged) || !changed {
				t.Fatalf("post-hash change missed: changed=%v err=%v", changed, err)
			}
			if bytes.Contains(output.Bytes(), []byte(contentArchiveComplete)) {
				t.Fatal("post-hash change marked complete")
			}
		})
	}
}

func TestContentArchiveNoChmod(t *testing.T) {
	if os.Getenv("IPHONEBACKUP_ARCHIVE_UMASK_CHILD") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestContentArchiveNoChmod$", "-test.v")
		cmd.Env = append(os.Environ(), "IPHONEBACKUP_ARCHIVE_UMASK_CHILD=1")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("umask child: %v\nstdout: %s\nstderr: %s", err, stdout.Bytes(), stderr.Bytes())
		}
		return
	}
	old := syscall.Umask(0077)
	defer syscall.Umask(old)
	files := []ContentFile{{Path: ".", Directory: true}, {Path: "empty", Directory: true}, archiveTestFile("file", "original")}
	entries := []archiveTestEntry{archiveTestEntryFor(".", "", true), archiveTestEntryFor("empty", "", true), archiveTestEntryFor("file", "original", false)}
	destination := filepath.Join(t.TempDir(), "new")
	if err := ImportContentTar(context.Background(), destination, files, bytes.NewReader(archiveTestTar(t, entries, true))); err != nil {
		t.Fatal(err)
	}
	for _, entry := range files {
		info, err := os.Stat(filepath.Join(destination, entry.Path))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0700 || info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
			t.Fatalf("mode restored/chmod used: %s %v", entry.Path, info.Mode())
		}
		stat := info.Sys().(*syscall.Stat_t)
		if int(stat.Uid) != os.Getuid() || int(stat.Gid) != os.Getgid() {
			t.Fatal("archive ownership applied")
		}
	}
}
