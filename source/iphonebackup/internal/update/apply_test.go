package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

type tarEntry struct {
	name     string
	body     string
	typeflag byte
	linkname string
	size     int64 // 非零时覆盖头部里的大小（用于伪造超大条目）
}

func fakeELF(t *testing.T, machine elf.Machine, kind elf.Type) []byte {
	t.Helper()
	header := elf.Header64{
		Type: uint16(kind), Machine: uint16(machine), Version: uint32(elf.EV_CURRENT),
		Ehsize: 64, Phentsize: 56, Shentsize: 64,
	}
	copy(header.Ident[:], []byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)})
	var out bytes.Buffer
	if err := binary.Write(&out, binary.LittleEndian, header); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func buildArchive(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var out bytes.Buffer
	compressed := gzip.NewWriter(&out)
	writer := tar.NewWriter(compressed)
	for _, entry := range entries {
		header := &tar.Header{Name: entry.name, Mode: 0o777, Typeflag: entry.typeflag, Linkname: entry.linkname}
		if header.Typeflag == 0 {
			header.Typeflag = tar.TypeReg
			if strings.HasSuffix(entry.name, "/") {
				header.Typeflag = tar.TypeDir
			}
		}
		if header.Typeflag == tar.TypeReg {
			header.Size = int64(len(entry.body))
		}
		if entry.size != 0 {
			header.Size = entry.size
		}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if header.Typeflag == tar.TypeReg && entry.size == 0 {
			if _, err := writer.Write([]byte(entry.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// 伪造大小的条目写不满，Close 会报错；测试只需要已写出的字节。
	_ = writer.Close()
	_ = compressed.Close()
	return out.Bytes()
}

func webUIEntries(version string) []tarEntry {
	entries := []tarEntry{{name: "webui/"}, {name: "webui/css/"}, {name: "webui/js/"}, {name: "webui/images/"}}
	for _, name := range []string{"index.html", "next.html", "login.html", "onboarding.html", "notifications.html"} {
		entries = append(entries, tarEntry{name: "webui/" + name, body: "new " + name})
	}
	return append(entries,
		tarEntry{name: "webui/ui-messages.json", body: `{"en":{},"zh-CN":{}}`},
		tarEntry{name: "webui/app-version.json", body: `{"version":"` + version + `"}`},
		tarEntry{name: "webui/css/app.css", body: "body{}"},
		tarEntry{name: "webui/js/app.js", body: "void 0"},
	)
}

func writeFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// fakeRoot 造一个已安装 1.227 的应用根目录。
func fakeRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "webui", "index.html"), "old index", 0o644)
	writeFile(t, filepath.Join(root, "webui", "app-version.json"), `{"version":"1.227"}`, 0o644)
	writeFile(t, filepath.Join(root, "bin", "iphonebackup"), "old program", 0o755)
	if err := os.MkdirAll(filepath.Join(root, "var"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func writeArchive(t *testing.T, entries []tarEntry) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "package.tar.gz")
	if err := os.WriteFile(path, buildArchive(t, entries), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func assertUnchangedRoot(t *testing.T, root string) {
	t.Helper()
	if got := readFile(t, filepath.Join(root, "webui", "index.html")); got != "old index" {
		t.Fatalf("webui/index.html = %q, want the installed copy", got)
	}
	if got := readFile(t, filepath.Join(root, "bin", "iphonebackup")); got != "old program" {
		t.Fatalf("bin/iphonebackup = %q, want the installed copy", got)
	}
	if _, err := os.Lstat(filepath.Join(root, "bin", "iphonebackup.new")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bin/iphonebackup.new still exists: %v", err)
	}
}

func TestStageRejectsEntriesOutsideHotUpdateScope(t *testing.T) {
	tests := []struct {
		name  string
		entry tarEntry
	}{
		{"symlink", tarEntry{name: "webui/link", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"}},
		{"hardlink", tarEntry{name: "webui/hard", typeflag: tar.TypeLink, linkname: "webui/index.html"}},
		{"char device", tarEntry{name: "webui/dev", typeflag: tar.TypeChar}},
		{"block device", tarEntry{name: "webui/blk", typeflag: tar.TypeBlock}},
		{"fifo", tarEntry{name: "webui/fifo", typeflag: tar.TypeFifo}},
		{"absolute path", tarEntry{name: "/webui/evil.html", body: "x"}},
		{"parent traversal", tarEntry{name: "../evil", body: "x"}},
		{"nested traversal", tarEntry{name: "webui/../../evil", body: "x"}},
		{"backslash", tarEntry{name: "webui\\evil", body: "x"}},
		{"other top level file", tarEntry{name: "etc/passwd", body: "x"}},
		{"other bin file", tarEntry{name: "bin/helper", body: "x"}},
		{"other top level directory", tarEntry{name: "lib/"}},
		{"file named webui", tarEntry{name: "webui", body: "x"}},
		{"binary path as directory", tarEntry{name: "bin/iphonebackup/"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := fakeRoot(t)
			archive := writeArchive(t, append([]tarEntry{test.entry}, webUIEntries("1.228")...))
			if _, err := Stage(root, archive, "1.228"); !errors.Is(err, ErrPackageRequired) {
				t.Fatalf("Stage error = %v, want ErrPackageRequired", err)
			}
			if _, err := Apply(root, archive, "1.228"); !errors.Is(err, ErrPackageRequired) {
				t.Fatalf("Apply error = %v, want ErrPackageRequired", err)
			}
			assertUnchangedRoot(t, root)
			if _, err := os.Lstat(filepath.Join(root, "var", "update", "stage")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("stage directory was left behind: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(filepath.Dir(root), "evil")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("archive wrote outside the application root: %v", err)
			}
		})
	}
}

func TestStageRejectsInvalidPackages(t *testing.T) {
	without := func(name string) []tarEntry {
		var entries []tarEntry
		for _, entry := range webUIEntries("1.228") {
			if entry.name != name {
				entries = append(entries, entry)
			}
		}
		return entries
	}
	tooMany := webUIEntries("1.228")
	for len(tooMany) <= maxArchiveEntries {
		tooMany = append(tooMany, tarEntry{name: "webui/css/"})
	}
	tests := []struct {
		name    string
		entries []tarEntry
	}{
		{"missing app-version", without("webui/app-version.json")},
		{"missing template", without("webui/login.html")},
		{"missing images directory", without("webui/images/")},
		{"version mismatch", webUIEntries("1.229")},
		{"duplicate file", append(webUIEntries("1.228"), tarEntry{name: "webui/index.html", body: "again"})},
		{"file below a file", append(webUIEntries("1.228"), tarEntry{name: "webui/index.html/child", body: "x"})},
		{"too many entries", tooMany},
		{"unpacked size over the limit", append(webUIEntries("1.228"), tarEntry{name: "webui/huge.bin", size: maxUnpackedBytes + 1})},
		{"truncated entry", append(webUIEntries("1.228"), tarEntry{name: "webui/short.bin", size: 4096})},
		{"program is not ELF", append(webUIEntries("1.228"), tarEntry{name: "bin/iphonebackup", body: "#!/bin/sh\n"})},
		{"program for another architecture", append(webUIEntries("1.228"), tarEntry{name: "bin/iphonebackup", body: string(fakeELF(t, elf.EM_AARCH64, elf.ET_EXEC))})},
		{"program is a relocatable object", append(webUIEntries("1.228"), tarEntry{name: "bin/iphonebackup", body: string(fakeELF(t, elf.EM_X86_64, elf.ET_REL))})},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := fakeRoot(t)
			if _, err := Apply(root, writeArchive(t, test.entries), "1.228"); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Apply error = %v, want ErrInvalid", err)
			}
			assertUnchangedRoot(t, root)
		})
	}
	t.Run("not gzip", func(t *testing.T) {
		root := fakeRoot(t)
		path := filepath.Join(t.TempDir(), "package.tar.gz")
		writeFile(t, path, "plain text", 0o600)
		if _, err := Apply(root, path, "1.228"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Apply error = %v, want ErrInvalid", err)
		}
		assertUnchangedRoot(t, root)
	})
	t.Run("invalid manifest version", func(t *testing.T) {
		root := fakeRoot(t)
		if _, err := Apply(root, writeArchive(t, webUIEntries("1.228")), "v1.228"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Apply error = %v, want ErrInvalid", err)
		}
	})
}

func TestApplyReplacesOnlyWebUI(t *testing.T) {
	root := fakeRoot(t)
	writeFile(t, filepath.Join(root, "webui.old", "stale.html"), "stale", 0o644)
	writeFile(t, filepath.Join(root, "var", "update", "stage", "leftover"), "leftover", 0o644)
	writeFile(t, filepath.Join(root, "var", "keep.txt"), "keep", 0o644)

	replaced, err := Apply(root, writeArchive(t, webUIEntries("1.228")), "1.228")
	if err != nil {
		t.Fatal(err)
	}
	if replaced {
		t.Fatal("Apply reported a program replacement for a webui-only package")
	}
	if got := readFile(t, filepath.Join(root, "webui", "index.html")); got != "new index.html" {
		t.Fatalf("webui/index.html = %q", got)
	}
	if version, err := ReadInstalledVersion(filepath.Join(root, "webui")); err != nil || version != "1.228" {
		t.Fatalf("installed version = %q, %v", version, err)
	}
	if got := readFile(t, filepath.Join(root, "webui.old", "index.html")); got != "old index" {
		t.Fatalf("webui.old/index.html = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(root, "webui.old", "stale.html")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("previous webui.old content survived: %v", err)
	}
	if got := readFile(t, filepath.Join(root, "bin", "iphonebackup")); got != "old program" {
		t.Fatalf("bin/iphonebackup = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(root, "bin", "iphonebackup.old")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bin/iphonebackup.old was created for a webui-only package: %v", err)
	}
	if got := readFile(t, filepath.Join(root, "var", "keep.txt")); got != "keep" {
		t.Fatalf("file outside the staging directory changed: %q", got)
	}
	info, err := os.Stat(filepath.Join(root, "webui", "index.html"))
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("webui/index.html mode = %v, %v; archive modes must not be trusted", info.Mode(), err)
	}
}

func TestApplyReplacesWebUIAndProgram(t *testing.T) {
	root := fakeRoot(t)
	program := fakeELF(t, elf.EM_X86_64, elf.ET_EXEC)
	entries := append(webUIEntries("1.228"), tarEntry{name: "bin/"}, tarEntry{name: "./bin/iphonebackup", body: string(program)})

	replaced, err := Apply(root, writeArchive(t, entries), "1.228")
	if err != nil {
		t.Fatal(err)
	}
	if !replaced {
		t.Fatal("Apply did not report the program replacement")
	}
	binary := filepath.Join(root, "bin", "iphonebackup")
	if got := readFile(t, binary); got != string(program) {
		t.Fatal("bin/iphonebackup was not replaced")
	}
	if info, err := os.Stat(binary); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("bin/iphonebackup mode = %v, %v", info.Mode(), err)
	}
	if got := readFile(t, binary+".old"); got != "old program" {
		t.Fatalf("bin/iphonebackup.old = %q", got)
	}
	if _, err := os.Lstat(binary + ".new"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bin/iphonebackup.new still exists: %v", err)
	}
	if got := readFile(t, filepath.Join(root, "webui", "index.html")); got != "new index.html" {
		t.Fatalf("webui/index.html = %q", got)
	}
	if got := readFile(t, filepath.Join(root, "webui.old", "index.html")); got != "old index" {
		t.Fatalf("webui.old/index.html = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(root, "var", "update", "stage")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stage directory was left behind: %v", err)
	}
}

func TestApplyAcceptsPositionIndependentProgram(t *testing.T) {
	root := fakeRoot(t)
	entries := append(webUIEntries("1.228"), tarEntry{name: "bin/iphonebackup", body: string(fakeELF(t, elf.EM_X86_64, elf.ET_DYN))})
	if replaced, err := Apply(root, writeArchive(t, entries), "1.228"); err != nil || !replaced {
		t.Fatalf("Apply = %v, %v", replaced, err)
	}
}

// failRename 让第 n 次 rename（从 1 起）返回 failure，其余照常执行。
func failRename(t *testing.T, n int, failure error) {
	t.Helper()
	original := renamePath
	t.Cleanup(func() { renamePath = original })
	calls := 0
	renamePath = func(from, to string) error {
		calls++
		if calls == n {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: failure}
		}
		return original(from, to)
	}
}

func TestApplyRollsBackWhenSwitchFails(t *testing.T) {
	program := string(fakeELF(t, elf.EM_X86_64, elf.ET_EXEC))
	tests := []struct {
		name        string
		failAt      int
		failure     error
		wantPackage bool
	}{
		{"moving webui aside fails", 1, syscall.EIO, false},
		{"installing webui fails", 2, syscall.EIO, false},
		{"installing program fails", 3, syscall.EIO, false},
		{"permission denied", 1, syscall.EACCES, true},
		{"read-only file system", 2, syscall.EROFS, true},
		{"cross-device rename", 2, syscall.EXDEV, true},
		{"program directory not writable", 3, syscall.EACCES, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := fakeRoot(t)
			archive := writeArchive(t, append(webUIEntries("1.228"), tarEntry{name: "bin/iphonebackup", body: program}))
			failRename(t, test.failAt, test.failure)
			replaced, err := Apply(root, archive, "1.228")
			if err == nil || replaced {
				t.Fatalf("Apply = %v, %v; want a failure", replaced, err)
			}
			if got := errors.Is(err, ErrPackageRequired); got != test.wantPackage {
				t.Fatalf("errors.Is(%v, ErrPackageRequired) = %v, want %v", err, got, test.wantPackage)
			}
			if !errors.Is(err, test.failure) && !test.wantPackage {
				t.Fatalf("error %v does not keep the cause", err)
			}
			assertUnchangedRoot(t, root)
			if version, err := ReadInstalledVersion(filepath.Join(root, "webui")); err != nil || version != "1.227" {
				t.Fatalf("installed version after rollback = %q, %v", version, err)
			}
		})
	}
}

func TestApplyReportsFailedRollback(t *testing.T) {
	root := fakeRoot(t)
	archive := writeArchive(t, webUIEntries("1.228"))
	original := renamePath
	t.Cleanup(func() { renamePath = original })
	calls := 0
	renamePath = func(from, to string) error {
		calls++
		if calls >= 2 {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EACCES}
		}
		return original(from, to)
	}
	_, err := Apply(root, archive, "1.228")
	if err == nil || !strings.Contains(err.Error(), "rollback failed") {
		t.Fatalf("Apply error = %v, want a rollback failure", err)
	}
	if errors.Is(err, ErrPackageRequired) {
		t.Fatalf("a failed rollback must not be reported as package-required: %v", err)
	}
}

func TestApplyFailsBeforeSwitchWhenPreviousWebUICannotBeRemoved(t *testing.T) {
	root := fakeRoot(t)
	original := removeAllPath
	t.Cleanup(func() { removeAllPath = original })
	removeAllPath = func(path string) error {
		return &os.PathError{Op: "unlinkat", Path: path, Err: syscall.EACCES}
	}
	if _, err := Apply(root, writeArchive(t, webUIEntries("1.228")), "1.228"); !errors.Is(err, ErrPackageRequired) {
		t.Fatalf("Apply error = %v, want ErrPackageRequired", err)
	}
	assertUnchangedRoot(t, root)
}

func TestApplyRequiresInstalledLayout(t *testing.T) {
	t.Run("relative root", func(t *testing.T) {
		if _, err := Apply("relative/root", "package.tar.gz", "1.228"); !errors.Is(err, ErrPackageRequired) {
			t.Fatalf("Apply error = %v, want ErrPackageRequired", err)
		}
	})
	t.Run("missing webui", func(t *testing.T) {
		root := fakeRoot(t)
		if err := os.RemoveAll(filepath.Join(root, "webui")); err != nil {
			t.Fatal(err)
		}
		if _, err := Apply(root, writeArchive(t, webUIEntries("1.228")), "1.228"); err == nil {
			t.Fatal("Apply succeeded without an installed webui directory")
		}
	})
	t.Run("missing program", func(t *testing.T) {
		root := fakeRoot(t)
		if err := os.Remove(filepath.Join(root, "bin", "iphonebackup")); err != nil {
			t.Fatal(err)
		}
		entries := append(webUIEntries("1.228"), tarEntry{name: "bin/iphonebackup", body: string(fakeELF(t, elf.EM_X86_64, elf.ET_EXEC))})
		if _, err := Apply(root, writeArchive(t, entries), "1.228"); err == nil {
			t.Fatal("Apply succeeded without an installed program")
		}
		if got := readFile(t, filepath.Join(root, "webui", "index.html")); got != "old index" {
			t.Fatalf("webui/index.html = %q after a failed apply", got)
		}
	})
}

func TestPrepareStagingClearsOnlyItsOwnDirectory(t *testing.T) {
	root := fakeRoot(t)
	writeFile(t, filepath.Join(root, "var", "update", "package.tar.gz"), "old download", 0o600)
	writeFile(t, filepath.Join(root, "var", "update", "stage", "webui", "index.html"), "old stage", 0o644)
	writeFile(t, filepath.Join(root, "var", "state.json"), "{}", 0o600)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeFile(t, outside, "outside", 0o600)
	if err := os.Symlink(outside, filepath.Join(root, "var", "update", "link")); err != nil {
		t.Fatal(err)
	}

	dir, err := PrepareStaging(root)
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(root, "var", "update") {
		t.Fatalf("staging directory = %q", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("staging directory entries = %v, %v", entries, err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("staging directory mode = %v, %v", info.Mode(), err)
	}
	if got := readFile(t, filepath.Join(root, "var", "state.json")); got != "{}" {
		t.Fatalf("var/state.json = %q", got)
	}
	if got := readFile(t, outside); got != "outside" {
		t.Fatalf("symlink target was modified: %q", got)
	}
}

func TestPrepareStagingRefusesDirectoryOutsideRoot(t *testing.T) {
	root := fakeRoot(t)
	elsewhere := t.TempDir()
	writeFile(t, filepath.Join(elsewhere, "precious.txt"), "precious", 0o600)
	if err := os.Symlink(elsewhere, filepath.Join(root, "var", "update")); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareStaging(root); !errors.Is(err, ErrPackageRequired) {
		t.Fatalf("PrepareStaging error = %v, want ErrPackageRequired", err)
	}
	if _, err := Stage(root, writeArchive(t, webUIEntries("1.228")), "1.228"); !errors.Is(err, ErrPackageRequired) {
		t.Fatalf("Stage error = %v, want ErrPackageRequired", err)
	}
	if got := readFile(t, filepath.Join(elsewhere, "precious.txt")); got != "precious" {
		t.Fatalf("file outside the application root changed: %q", got)
	}
}

func TestReadInstalledVersion(t *testing.T) {
	dir := t.TempDir()
	if version, err := ReadInstalledVersion(dir); err == nil || version != "" {
		t.Fatalf("missing file = %q, %v", version, err)
	}
	for _, body := range []string{"", "not json", `{"version":""}`, `{"version":"v1.227"}`, `{"version":1.227}`, `{"version":"1..2"}`, strings.Repeat(" ", installedVersionMaxBytes+1)} {
		writeFile(t, filepath.Join(dir, "app-version.json"), body, 0o644)
		if version, err := ReadInstalledVersion(dir); err == nil || version != "" {
			t.Fatalf("ReadInstalledVersion(%q) = %q, %v; want an error", body, version, err)
		}
	}
	writeFile(t, filepath.Join(dir, "app-version.json"), `{"version":"1.227","build":"ignored"}`, 0o644)
	if version, err := ReadInstalledVersion(dir); err != nil || version != "1.227" {
		t.Fatalf("ReadInstalledVersion = %q, %v", version, err)
	}
}
