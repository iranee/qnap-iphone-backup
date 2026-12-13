package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
)

func runtimeLogContents(t *testing.T, directory string, limit int64) ([]byte, map[string][]byte) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var joined []byte
	volumes := make(map[string][]byte, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() || info.Size() > limit {
			t.Fatalf("invalid volume %s: mode=%s bytes=%d", entry.Name(), info.Mode(), info.Size())
		}
		data, err := os.ReadFile(filepath.Join(directory, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		volumes[entry.Name()] = data
		joined = append(joined, data...)
	}
	return joined, volumes
}

func newRuntimeLogForTest(t *testing.T) (*rotatingLogWriter, string) {
	t.Helper()
	root := t.TempDir()
	writer, err := openRuntimeLog(storageRuntime(defaultRuntimeConfig(), root))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { writer.Close() })
	return writer, filepath.Join(root, "logs", "runtime")
}

func writeRuntimeLogForTest(t *testing.T, writer io.Writer, data []byte) {
	t.Helper()
	if n, err := writer.Write(data); n != len(data) || err != nil {
		t.Fatalf("write: n=%d want=%d err=%v", n, len(data), err)
	}
}

func TestRuntimeLogManyVolumesPreserveEveryByte(t *testing.T) {
	writer, directory := newRuntimeLogForTest(t)
	if writer.limit != 2*1024*1024 {
		t.Fatalf("volume limit: %d", writer.limit)
	}
	input := make([]byte, 20*runtimeLogVolumeLimit+321)
	for i := range input {
		input[i] = byte(i*37 + i/251)
	}
	for offset := 0; offset < len(input); {
		end := min(len(input), offset+1+offset%300001)
		writeRuntimeLogForTest(t, writer, input[offset:end])
		offset = end
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	joined, volumes := runtimeLogContents(t, directory, runtimeLogVolumeLimit)
	if len(volumes) < 21 || !bytes.Equal(joined, input) {
		t.Fatalf("preservation: volumes=%d bytes=%d want=%d", len(volumes), len(joined), len(input))
	}
	for sequence := uint64(1); sequence <= writer.sequence; sequence++ {
		if _, ok := volumes[fmt.Sprintf("%s-%020d.log", writer.prefix, sequence)]; !ok {
			t.Fatalf("missing sequence %d", sequence)
		}
	}
}

func TestRuntimeLogKeepsOrdinaryWritesWhole(t *testing.T) {
	writer, directory := newRuntimeLogForTest(t)
	writer.limit = 16
	chunks := [][]byte{[]byte("first\n"), []byte("second line\n"), []byte("0123456789abcdef"), []byte("last\n")}
	for _, chunk := range chunks {
		writeRuntimeLogForTest(t, writer, chunk)
	}
	writeRuntimeLogForTest(t, writer, nil)
	joined, volumes := runtimeLogContents(t, directory, writer.limit)
	if len(volumes) != len(chunks) || !bytes.Equal(joined, bytes.Join(chunks, nil)) {
		t.Fatalf("record boundaries: volumes=%d bytes=%q", len(volumes), joined)
	}
	for i, chunk := range chunks {
		name := fmt.Sprintf("%s-%020d.log", writer.prefix, i+1)
		if !bytes.Equal(volumes[name], chunk) {
			t.Fatalf("record split: volume=%s bytes=%q", name, volumes[name])
		}
	}
}

func TestRuntimeLogOversizedWriteSpansVolumes(t *testing.T) {
	writer, directory := newRuntimeLogForTest(t)
	prefix, suffix := []byte("prefix\n"), []byte("suffix\n")
	input := bytes.Repeat([]byte{0, 1, 255, '\n'}, runtimeLogVolumeLimit+73)
	writeRuntimeLogForTest(t, writer, prefix)
	writeRuntimeLogForTest(t, writer, input)
	writeRuntimeLogForTest(t, writer, suffix)
	joined, volumes := runtimeLogContents(t, directory, runtimeLogVolumeLimit)
	want := bytes.Join([][]byte{prefix, input, suffix}, nil)
	if len(volumes) != 5 || !bytes.Equal(joined, want) {
		t.Fatalf("oversized write: volumes=%d bytes=%d want=%d", len(volumes), len(joined), len(want))
	}
}

func TestRuntimeLogConcurrentWritesStayOrderedAndWhole(t *testing.T) {
	writer, directory := newRuntimeLogForTest(t)
	writer.limit = 127
	var wg sync.WaitGroup
	for worker := 0; worker < 16; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for record := 0; record < 100; record++ {
				data := []byte(fmt.Sprintf("%02d:%03d:synthetic log\n", worker, record))
				if n, err := writer.Write(data); n != len(data) || err != nil {
					t.Errorf("concurrent write: n=%d err=%v", n, err)
				}
			}
		}()
	}
	wg.Wait()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	joined, volumes := runtimeLogContents(t, directory, writer.limit)
	next := make([]int, 16)
	for _, line := range strings.Split(strings.TrimSuffix(string(joined), "\n"), "\n") {
		var worker, record int
		if n, err := fmt.Sscanf(line, "%02d:%03d:synthetic log", &worker, &record); n != 2 || err != nil || worker < 0 || worker >= len(next) {
			t.Fatalf("corrupt record: %q (%v)", line, err)
		}
		if record != next[worker] || line != fmt.Sprintf("%02d:%03d:synthetic log", worker, record) {
			t.Fatalf("out-of-order or corrupt record: %q expected=%d", line, next[worker])
		}
		next[worker]++
	}
	for worker, count := range next {
		if count != 100 {
			t.Fatalf("worker %d lost records: %d", worker, count)
		}
	}
	for name, data := range volumes {
		if !bytes.HasSuffix(data, []byte("\n")) {
			t.Fatalf("record split in %s", name)
		}
	}
}

func TestRuntimeLogRestartPreservesOldVolumesAndLegacyLog(t *testing.T) {
	root := t.TempDir()
	cfg := storageRuntime(defaultRuntimeConfig(), root)
	if err := os.Mkdir(filepath.Join(root, "logs"), 0700); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(root, "logs", "iphonebackup.log")
	old := bytes.Repeat([]byte("old log\n"), (16<<20)/8)
	if err := os.WriteFile(legacy, old, 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(legacy)
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(root, "logs", "runtime")
	var previous map[string][]byte
	for restart := 0; restart < 10; restart++ {
		writer, err := openRuntimeLog(cfg)
		if err != nil {
			t.Fatal(err)
		}
		writer.limit = 32
		writeRuntimeLogForTest(t, writer, bytes.Repeat([]byte(fmt.Sprintf("restart %d\n", restart)), 10))
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		_, current := runtimeLogContents(t, directory, 32)
		if len(current) != len(previous)+4 {
			t.Fatalf("restart reused volumes: previous=%d current=%d", len(previous), len(current))
		}
		for name, data := range previous {
			if !bytes.Equal(data, current[name]) {
				t.Fatalf("old volume changed: %s", name)
			}
		}
		previous = current
	}
	after, err := os.Stat(legacy)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(legacy)
	if err != nil || !bytes.Equal(data, old) || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("legacy log changed: %v", err)
	}
}

func TestRuntimeLogRoutesServerAndChildToStorage(t *testing.T) {
	root := t.TempDir()
	cfg := storageRuntime(defaultRuntimeConfig(), root)
	cfg.StorageConfigFile = filepath.Join(t.TempDir(), "storage.json")
	app := newApplicationWithRuntime(context.Background(), cfg)
	closeLog, err := app.setupRuntimeLogging()
	if err != nil {
		t.Fatal(err)
	}
	defer closeLog()
	log.Print("event=server.synthetic")
	if _, err := io.WriteString(app.muxLogOutput(), "child synthetic\n"); err != nil {
		t.Fatal(err)
	}
	writer := app.runtimeLog.(*rotatingLogWriter)
	writer.limit = 256
	for i := 0; i < 20; i++ {
		log.Printf("event=server.synthetic index=%d", i)
		writeRuntimeLogForTest(t, app.muxLogOutput(), []byte(fmt.Sprintf("child synthetic %d\n", i)))
	}
	data, volumes := runtimeLogContents(t, filepath.Join(root, "logs", "runtime"), writer.limit)
	if len(volumes) < 2 || bytes.Count(data, []byte("event=server.synthetic")) != 21 || bytes.Count(data, []byte("child synthetic")) != 21 {
		t.Fatalf("routing: volumes=%d bytes=%s", len(volumes), data)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(cfg.StorageConfigFile), "logs")); !os.IsNotExist(err) {
		t.Fatal("runtime log created beside app config")
	}
}

func TestRuntimeLogRejectsDirectoryLinksAndSpecialFiles(t *testing.T) {
	for _, component := range []string{"logs", "logs/runtime"} {
		for _, kind := range []string{"outside-link", "inside-link", "file", "fifo"} {
			t.Run(component+"/"+kind, func(t *testing.T) {
				root, outside := t.TempDir(), t.TempDir()
				path := filepath.Join(root, component)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				target := outside
				if kind == "inside-link" {
					target = filepath.Join(root, "inside")
					if err := os.Mkdir(target, 0700); err != nil {
						t.Fatal(err)
					}
				}
				var err error
				switch kind {
				case "outside-link", "inside-link":
					err = os.Symlink(target, path)
				case "file":
					err = os.WriteFile(path, []byte("untouched"), 0600)
				case "fifo":
					err = syscall.Mkfifo(path, 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
				writer, err := openRuntimeLog(storageRuntime(defaultRuntimeConfig(), root))
				if err == nil {
					writer.Close()
					t.Fatal("invalid directory accepted")
				}
				entries, err := os.ReadDir(target)
				if err != nil || len(entries) != 0 {
					t.Fatalf("link target modified: %v", err)
				}
				if kind == "file" {
					data, err := os.ReadFile(path)
					if err != nil || string(data) != "untouched" {
						t.Fatalf("directory blocker changed: %v", err)
					}
				}
			})
		}
	}
}

func TestRuntimeLogLeavesLegacyLinksUntouched(t *testing.T) {
	for _, kind := range []string{"symlink", "hardlink"} {
		t.Run(kind, func(t *testing.T) {
			root, outside := t.TempDir(), t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "logs"), 0700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(outside, "preserve")
			if err := os.WriteFile(target, []byte("untouched"), 0600); err != nil {
				t.Fatal(err)
			}
			legacy := filepath.Join(root, "logs", "iphonebackup.log")
			link := os.Symlink
			if kind == "hardlink" {
				link = os.Link
			}
			if err := link(target, legacy); err != nil {
				t.Fatal(err)
			}
			before, err := os.Lstat(legacy)
			if err != nil {
				t.Fatal(err)
			}
			writer, err := openRuntimeLog(storageRuntime(defaultRuntimeConfig(), root))
			if err != nil {
				t.Fatal(err)
			}
			writeRuntimeLogForTest(t, writer, []byte("new log\n"))
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			after, err := os.Lstat(legacy)
			if err != nil || !os.SameFile(before, after) {
				t.Fatalf("legacy link replaced: %v", err)
			}
			data, err := os.ReadFile(target)
			if err != nil || string(data) != "untouched" {
				t.Fatalf("legacy target changed: %v", err)
			}
		})
	}
}

func TestRuntimeLogExclusiveCreationFailureAndRecovery(t *testing.T) {
	for _, kind := range []string{"file", "symlink", "hardlink", "directory", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			writer, directory := newRuntimeLogForTest(t)
			writer.limit = 16
			target := filepath.Join(t.TempDir(), "preserve")
			if err := os.WriteFile(target, []byte("untouched"), 0600); err != nil {
				t.Fatal(err)
			}
			blocker := filepath.Join(directory, fmt.Sprintf("%s-%020d.log", writer.prefix, writer.sequence+1))
			var err error
			switch kind {
			case "file":
				err = os.WriteFile(blocker, []byte("untouched"), 0600)
			case "symlink":
				err = os.Symlink(target, blocker)
			case "hardlink":
				err = os.Link(target, blocker)
			case "directory":
				err = os.Mkdir(blocker, 0700)
			case "fifo":
				err = syscall.Mkfifo(blocker, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.Lstat(blocker)
			if err != nil {
				t.Fatal(err)
			}
			input := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
			n, err := writer.Write(input)
			if n != 16 || !errors.Is(err, os.ErrExist) {
				t.Fatalf("creation failure hid bytes or error: n=%d err=%v", n, err)
			}
			writeRuntimeLogForTest(t, writer, input[n:])
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			after, err := os.Lstat(blocker)
			if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
				t.Fatalf("collision replaced or modified existing entry: %v", err)
			}
			data, err := os.ReadFile(target)
			if err != nil || string(data) != "untouched" {
				t.Fatalf("link target changed: %v", err)
			}
			if kind == "file" || kind == "hardlink" || kind == "symlink" {
				data, err := os.ReadFile(blocker)
				if err != nil || string(data) != "untouched" {
					t.Fatalf("collision entry changed: %v", err)
				}
			}
			var joined []byte
			for _, sequence := range []int{1, 3, 4} {
				data, err := os.ReadFile(filepath.Join(directory, fmt.Sprintf("%s-%020d.log", writer.prefix, sequence)))
				if err != nil || len(data) > 16 {
					t.Fatalf("recovery volume: bytes=%d err=%v", len(data), err)
				}
				joined = append(joined, data...)
			}
			if !bytes.Equal(joined, input) {
				t.Fatalf("retry lost or duplicated bytes: %q", joined)
			}
		})
	}
}

func TestRuntimeLogPinnedDirectoryDoesNotFollowReplacementLink(t *testing.T) {
	writer, directory := newRuntimeLogForTest(t)
	writer.limit = 16
	outside, moved := t.TempDir(), directory+"-moved"
	if err := os.Rename(directory, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, directory); err != nil {
		t.Fatal(err)
	}
	input := bytes.Repeat([]byte("record\n"), 20)
	writeRuntimeLogForTest(t, writer, input)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	joined, _ := runtimeLogContents(t, moved, writer.limit)
	if !bytes.Equal(joined, input) {
		t.Fatal("pinned directory lost data")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("replacement link followed: %v", err)
	}
}

type runtimeLogFaultFile struct {
	io.WriteCloser
	writeOnce bool
	writeN    int
	writeErr  error
	closeErr  error
	closes    int
}

func (f *runtimeLogFaultFile) Write(p []byte) (int, error) {
	if f.writeOnce {
		f.writeOnce = false
		n, err := f.WriteCloser.Write(p[:min(f.writeN, len(p))])
		return n, errors.Join(err, f.writeErr)
	}
	return f.WriteCloser.Write(p)
}

func (f *runtimeLogFaultFile) Close() error {
	f.closes++
	return errors.Join(f.WriteCloser.Close(), f.closeErr)
}

func TestRuntimeLogWriteErrorsReportActualBytesAndRecover(t *testing.T) {
	for _, tc := range []struct {
		name string
		n    int
		err  error
		want error
	}{
		{"disk-full", 0, syscall.ENOSPC, syscall.ENOSPC},
		{"partial-error", 3, syscall.EIO, syscall.EIO},
		{"short-write", 3, nil, io.ErrShortWrite},
		{"zero-write", 0, nil, io.ErrShortWrite},
		{"full-chunk-error", 10, syscall.EIO, syscall.EIO},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writer, directory := newRuntimeLogForTest(t)
			writer.limit = 16
			prefix := []byte("prefix")
			writeRuntimeLogForTest(t, writer, prefix)
			writer.file = &runtimeLogFaultFile{WriteCloser: writer.file, writeOnce: true, writeN: tc.n, writeErr: tc.err}
			input := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
			n, err := writer.Write(input)
			if n != tc.n || !errors.Is(err, tc.want) {
				t.Fatalf("write failure: n=%d want=%d err=%v", n, tc.n, err)
			}
			writeRuntimeLogForTest(t, writer, input[n:])
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			joined, _ := runtimeLogContents(t, directory, writer.limit)
			if !bytes.Equal(joined, append(prefix, input...)) {
				t.Fatalf("retry lost or duplicated bytes: %q", joined)
			}
		})
	}
}

func TestRuntimeLogRotationCloseFailureAndRecovery(t *testing.T) {
	for _, size := range []int{8, 40} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			writer, directory := newRuntimeLogForTest(t)
			writer.limit = 16
			prefix := []byte("prefix data\n")
			writeRuntimeLogForTest(t, writer, prefix)
			fault := &runtimeLogFaultFile{WriteCloser: writer.file, closeErr: syscall.EIO}
			writer.file = fault
			input := bytes.Repeat([]byte("x"), size)
			n, err := writer.Write(input)
			want := 0
			if size > 16 {
				want = 16 - len(prefix)
			}
			if n != want || !errors.Is(err, syscall.EIO) || fault.closes != 1 {
				t.Fatalf("rotation close: n=%d want=%d err=%v closes=%d", n, want, err, fault.closes)
			}
			writeRuntimeLogForTest(t, writer, input[n:])
			if err := writer.Close(); err != nil || fault.closes != 1 {
				t.Fatalf("recovery reclosed old handle: err=%v closes=%d", err, fault.closes)
			}
			joined, _ := runtimeLogContents(t, directory, writer.limit)
			if !bytes.Equal(joined, append(prefix, input...)) {
				t.Fatalf("close recovery lost bytes: %q", joined)
			}
		})
	}
}

func TestRuntimeLogCloseIsIdempotentAndRejectsWrites(t *testing.T) {
	for _, closeErr := range []error{nil, syscall.EIO} {
		t.Run(fmt.Sprint(closeErr), func(t *testing.T) {
			writer, directory := newRuntimeLogForTest(t)
			writeRuntimeLogForTest(t, writer, []byte("preserve\n"))
			fault := &runtimeLogFaultFile{WriteCloser: writer.file, closeErr: closeErr}
			writer.file = fault
			for i := 0; i < 2; i++ {
				if err := writer.Close(); !errors.Is(err, closeErr) {
					t.Fatalf("close error: %v want=%v", err, closeErr)
				}
			}
			if fault.closes != 1 {
				t.Fatalf("file closed %d times", fault.closes)
			}
			for _, input := range [][]byte{nil, []byte("discard forbidden")} {
				if n, err := writer.Write(input); n != 0 || !errors.Is(err, os.ErrClosed) {
					t.Fatalf("write after close: n=%d err=%v", n, err)
				}
			}
			if _, err := writer.root.Stat("."); !errors.Is(err, os.ErrClosed) {
				t.Fatalf("directory handle not closed: %v", err)
			}
			joined, _ := runtimeLogContents(t, directory, writer.limit)
			if string(joined) != "preserve\n" {
				t.Fatalf("close changed records: %q", joined)
			}
		})
	}
}

func TestRuntimeLogConcurrentCloseAccountsForSuccessfulWrites(t *testing.T) {
	writer, directory := newRuntimeLogForTest(t)
	writer.limit = 64
	start := make(chan struct{})
	written := make(chan string, 200)
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			line := fmt.Sprintf("%03d\n", i)
			n, err := io.WriteString(writer, line)
			if err == nil && n == len(line) {
				written <- line
			} else if n != 0 || !errors.Is(err, os.ErrClosed) {
				t.Errorf("concurrent close/write: n=%d err=%v", n, err)
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := writer.Close(); err != nil {
				t.Errorf("concurrent close: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(written)
	joined, _ := runtimeLogContents(t, directory, writer.limit)
	count := 0
	for line := range written {
		count++
		if bytes.Count(joined, []byte(line)) != 1 {
			t.Fatalf("acknowledged record lost or duplicated: %q", line)
		}
	}
	if len(joined) != count*4 {
		t.Fatalf("close/write accounting: bytes=%d want=%d", len(joined), count*4)
	}
}

func TestBackupOutputSamplesFileSpamButKeepsErrors(t *testing.T) {
	previous, level := log.Writer(), currentLogLevel
	defer func() { log.SetOutput(previous); currentLogLevel = level }()
	currentLogLevel = logLevelInfo
	var output bytes.Buffer
	log.SetOutput(&output)
	app := newApplication()
	input := strings.Repeat("Receiving private/photos/file.jpg\r[====] 10% 1 MB / 10 MB\nSending private/db\n", 10000) + "ERROR: synthetic failure\nBackup Successful.\n"
	observed := 0
	app.readBackupOutput("SYNTHETIC", "session", strings.NewReader(input), "STDOUT", func(string, string) bool { observed++; return false })
	if observed != 30002 {
		t.Fatalf("observer lost updates: %d", observed)
	}
	text := output.String()
	if strings.Contains(text, "private/") || strings.Count(text, "event=backup.progress") != 1 || !strings.Contains(text, "ERROR: synthetic failure") || !strings.Contains(text, "Backup Successful.") || len(text) > 2048 {
		t.Fatalf("unbounded or missing diagnostics: %s", text)
	}
}

func TestBackupJobTransferChatterIsSampled(t *testing.T) {
	s := openJobTestStore(t, t.TempDir(), defaultBackupJobLimits())
	job := jobFixture(1)
	s.start(job)
	for i := 0; i < 10000; i++ {
		phase := []string{"sending", "receiving", "waiting_device"}[i%3]
		at := jobTestNow.Add(time.Duration(i) * time.Microsecond)
		s.activity(job.ID, backupProgressUpdate{Phase: phase, LastActivityAt: at}, at)
	}
	_, events, _ := s.events(job.ID, 0, 100)
	if len(events) != 2 {
		t.Fatalf("transfer event flood: %d", len(events))
	}
	at := jobTestNow.Add(time.Second)
	s.activity(job.ID, backupProgressUpdate{Phase: "waiting_authorization"}, at)
	s.finish(job.ID, "failed", "device_locked", at)
	summary, events, _ := s.events(job.ID, 0, 100)
	if len(events) != 4 || events[2].Phase != "waiting_authorization" || events[3].Code != "failed" || !summary.LastActivityAt.After(jobTestNow) {
		t.Fatalf("critical events or activity lost: %+v", events)
	}
}

func TestBackupJobIdenticalProgressNotAppended(t *testing.T) {
	s := openJobTestStore(t, t.TempDir(), defaultBackupJobLimits())
	job := jobFixture(1)
	s.start(job)
	percent := 12.0
	for i := 0; i < 100; i++ {
		at := jobTestNow.Add(time.Duration(i) * 6 * time.Second)
		s.activity(job.ID, backupProgressUpdate{Phase: "receiving", OverallPercent: &percent, LastActivityAt: at}, at)
	}
	_, events, _ := s.events(job.ID, 0, 1000)
	if len(events) != 2 {
		t.Fatalf("duplicate events: %d", len(events))
	}
}

func startDeviceLogForTest(t *testing.T, app *application, udid, id, directory string) (*deviceOperationLog, func()) {
	t.Helper()
	closeLog, err := app.startDeviceLog(udid, id, directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeLog)
	return app.activeDeviceLog(udid), closeLog
}

func deviceLogContents(t *testing.T, directory, prefix string) []byte {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var joined []byte
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), prefix+"-") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(directory, entry.Name()))
		if err != nil || len(data) > runtimeLogVolumeLimit {
			t.Fatalf("invalid device log volume %s: bytes=%d err=%v", entry.Name(), len(data), err)
		}
		joined = append(joined, data...)
	}
	return joined
}

func captureDeviceLogStderr(t *testing.T) (*os.File, func() string) {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stderr
	os.Stderr = file
	t.Cleanup(func() { os.Stderr = previous; file.Close() })
	return file, func() string {
		data, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
}

func TestDeviceLogSelectedDirectoryIsolationAndReplacement(t *testing.T) {
	app := newApplication()
	defaultRoot := filepath.Join(t.TempDir(), "default-backups")
	app.paths.BackupsRoot, app.runtimeConfig.BackupsRoot = defaultRoot, defaultRoot
	first, second, next := t.TempDir(), t.TempDir(), t.TempDir()
	previous, level := log.Writer(), currentLogLevel
	defer func() { log.SetOutput(previous); currentLogLevel = level }()
	var global bytes.Buffer
	log.SetOutput(&global)
	currentLogLevel = logLevelError
	app.addLog("A", "no-operation")
	if err := app.readBackupOutput("A", "none", strings.NewReader("no active operation\r\n"), "STDOUT"); err != nil {
		t.Fatal(err)
	}
	a, closeA := startDeviceLogForTest(t, app, "A", "old", first)
	b, closeB := startDeviceLogForTest(t, app, "B", "second", second)
	// addLog must be safe under app.mu, and ignore the global level for device events.
	app.mu.Lock()
	app.addDebugLog("A", "debug-only-A")
	app.mu.Unlock()
	app.addInfoLog("B", "info-only-B")
	app.addErrorLog("A", "error-both-A")
	app.addLog("", "system-only")
	oldRaw, err := app.deviceRawLog("A", "old", "STDOUT")
	if err != nil {
		t.Fatal(err)
	}
	writeRuntimeLogForTest(t, oldRaw, []byte("old raw\r\n"))
	_, before := runtimeLogContents(t, a.directory, runtimeLogVolumeLimit)
	n, closeNext := startDeviceLogForTest(t, app, "A", "new", next)
	app.addLog("A", backupSessionLog("old", "stale event"))
	if err := app.readBackupOutput("A", "old", strings.NewReader("stale raw"), "STDOUT"); err == nil {
		t.Fatal("old session silently accepted by new session")
	}
	closeA()
	closeA()
	if app.activeDeviceLog("A") != n {
		t.Fatal("late close unregistered the replacement")
	}
	if _, err := oldRaw.Write([]byte("late raw")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("old raw handle not closed: %v", err)
	}
	if _, err := a.rawWriter("STDERR"); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("closed operation opened another handle: %v", err)
	}
	app.addLog("A", "only-new-A")
	if err := app.readBackupOutput("A", "new", strings.NewReader("new raw\r\n"), "STDOUT"); err != nil {
		t.Fatal(err)
	}
	closeNext()
	closeB()
	_, after := runtimeLogContents(t, a.directory, runtimeLogVolumeLimit)
	if len(before) != len(after) {
		t.Fatal("old directory gained volumes")
	}
	for name, data := range before {
		if !bytes.Equal(data, after[name]) {
			t.Fatalf("old volume changed: %s", name)
		}
	}
	aText := string(deviceLogContents(t, a.directory, a.events.prefix))
	bText := string(deviceLogContents(t, b.directory, b.events.prefix))
	nText := string(deviceLogContents(t, n.directory, n.events.prefix))
	if !strings.Contains(aText, "DEBUG A: debug-only-A") || !strings.Contains(aText, "ERROR A: error-both-A") || strings.Contains(aText, "only-B") || strings.Contains(aText, "system-only") {
		t.Fatalf("first device isolation: %s", aText)
	}
	if !strings.Contains(bText, "INFO B: info-only-B") || strings.Contains(bText, "only-A") {
		t.Fatalf("second device isolation: %s", bText)
	}
	if !strings.Contains(nText, "only-new-A") || strings.Contains(nText, "stale") || strings.Contains(nText, "debug-only-A") {
		t.Fatalf("replacement isolation: %s", nText)
	}
	if strings.Contains(global.String(), "debug-only-A") || !strings.Contains(global.String(), "error-both-A") {
		t.Fatalf("global level changed: %s", global.String())
	}
	if _, err := os.Stat(defaultRoot); !os.IsNotExist(err) {
		t.Fatalf("unexpected default directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(defaultRoot), "logs")); !os.IsNotExist(err) {
		t.Fatalf("unexpected global fallback: %v", err)
	}
}

func TestDeviceLogEventsRotateWithoutDroppingRecords(t *testing.T) {
	app := newApplication()
	s, closeLog := startDeviceLogForTest(t, app, "PHONE", "events-large", t.TempDir())
	previous := log.Writer()
	log.SetOutput(io.Discard)
	defer log.SetOutput(previous)
	message := strings.Repeat("event payload ", (5<<20)/14+1)
	app.addInfoLog("PHONE", message)
	app.addWarnLog("PHONE", "last event")
	closeLog()
	data := deviceLogContents(t, s.directory, s.events.prefix)
	if s.events.sequence < 3 || bytes.Count(data, []byte(message)) != 1 || !bytes.Contains(data, []byte("WARN PHONE: last event")) {
		t.Fatalf("events dropped/split incorrectly: volumes=%d bytes=%d", s.events.sequence, len(data))
	}
	stamp, _, ok := strings.Cut(strings.TrimPrefix(string(data), "["), "]")
	if _, err := time.Parse(time.RFC3339, stamp); !ok || err != nil {
		t.Fatalf("event lost timestamp: %q %v", stamp, err)
	}
}

func TestDeviceLogRepeatedOperationIDNeverOverwritesVolumes(t *testing.T) {
	app, directory := newApplication(), t.TempDir()
	old, closeOld := startDeviceLogForTest(t, app, "PHONE", "same-ID", directory)
	app.addLog("PHONE", "preserved")
	_, before := runtimeLogContents(t, old.directory, runtimeLogVolumeLimit)
	next, closeNext := startDeviceLogForTest(t, app, "PHONE", "same-ID", directory)
	if next.prefix == old.prefix {
		t.Fatal("reused operation filename prefix")
	}
	closeOld()
	app.addLog("PHONE", "replacement")
	closeNext()
	_, after := runtimeLogContents(t, old.directory, runtimeLogVolumeLimit)
	if len(after) != len(before)+1 {
		t.Fatal("operation reused existing volumes")
	}
	for name, data := range before {
		if !bytes.Equal(after[name], data) {
			t.Fatal("existing volume overwritten", name)
		}
	}
	if text := string(deviceLogContents(t, next.directory, next.events.prefix)); !strings.Contains(text, "replacement") || strings.Contains(text, "preserved") {
		t.Fatal(text)
	}
}

func TestBackupOutputRawDualStreamsBeyondLegacyLimit(t *testing.T) {
	app := newApplication()
	s, closeLog := startDeviceLogForTest(t, app, "PHONE", "raw-large", t.TempDir())
	previous := log.Writer()
	log.SetOutput(io.Discard)
	defer log.SetOutput(previous)
	inputs := map[string][]byte{
		"STDOUT": append(bytes.Repeat([]byte("long\x00\bstdout"), (17<<20)/12+1), []byte("\r\nReceiving private/file\rBackup Successful.\ntrailing\r")...),
		"STDERR": append(bytes.Repeat([]byte("long\x00\bstderr"), (17<<20)/12+1), []byte("\r\nIOSBK_ACTIVITY 5 receiving\r\nERROR: final\nunterminated")...),
	}
	var wg sync.WaitGroup
	for stream, input := range inputs {
		if len(input) <= 16<<20 {
			t.Fatalf("test input too small: %d", len(input))
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Internal activity filtering must also happen after persistence.
			err := app.readBackupOutput("PHONE", "raw-large", bytes.NewReader(input), stream, func(line, kind string) bool {
				return strings.HasPrefix(line, "IOSBK_ACTIVITY")
			})
			if err != nil {
				t.Errorf("read %s: %v", stream, err)
			}
		}()
	}
	wg.Wait()
	closeLog()
	for stream, input := range inputs {
		writer := s.raw[stream]
		if writer == nil || writer.sequence < 9 {
			t.Fatalf("missing raw volumes for %s", stream)
		}
		data := deviceLogContents(t, s.directory, writer.prefix)
		if !bytes.Equal(data, input) {
			t.Fatalf("%s raw changed: bytes=%d want=%d", stream, len(data), len(input))
		}
	}
}

func TestBackupOutputSamplingDoesNotAffectRaw(t *testing.T) {
	previous, level := log.Writer(), currentLogLevel
	defer func() { log.SetOutput(previous); currentLogLevel = level }()
	currentLogLevel = logLevelInfo
	var global bytes.Buffer
	log.SetOutput(&global)
	app := newApplication()
	s, closeLog := startDeviceLogForTest(t, app, "PHONE", "sampled", t.TempDir())
	input := strings.Repeat("Receiving private/photos/file.jpg\r[====] 10% 1 MB / 10 MB\nSending private/db\n", 10000) + "ERROR: synthetic failure\nBackup Successful.\n"
	observed := 0
	if err := app.readBackupOutput("PHONE", "sampled", strings.NewReader(input), "STDOUT", func(string, string) bool { observed++; return false }); err != nil {
		t.Fatal(err)
	}
	closeLog()
	if observed != 30002 || !bytes.Equal(deviceLogContents(t, s.directory, s.raw["STDOUT"].prefix), []byte(input)) {
		t.Fatalf("raw or observer lost bytes/updates: observed=%d", observed)
	}
	if text := global.String(); strings.Contains(text, "private/") || strings.Count(text, "event=backup.progress") != 1 || !strings.Contains(text, "ERROR: synthetic failure") || len(text) > 2048 {
		t.Fatalf("global sampling changed: %s", text)
	}
}

func TestBackupOutputLogFailureCancelsCommandWithOriginalError(t *testing.T) {
	for _, failure := range []string{"disk-full", "short-write", "open-collision"} {
		t.Run(failure, func(t *testing.T) {
			app := newBackupControlTestApp(t)
			directory := t.TempDir()
			app.configs["CONTROL"].BackupDirectory = directory
			job, err := app.beginBackupJob("CONTROL", "", "", false)
			if err != nil {
				t.Fatal(err)
			}
			_, stderr := captureDeviceLogStderr(t)
			want := error(syscall.ENOSPC)
			if failure == "short-write" {
				want = io.ErrShortWrite
			} else if failure == "open-collision" {
				want = syscall.EEXIST
			}
			var session *deviceOperationLog
			var blocker string
			app.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
				session = app.activeDeviceLog("CONTROL")
				if failure == "open-collision" {
					blocker = filepath.Join(session.directory, fmt.Sprintf("%s-stdout-%020d.log", session.prefix, 1))
					if err := os.WriteFile(blocker, []byte("untouched"), 0600); err != nil {
						t.Fatal(err)
					}
				} else {
					raw, err := session.rawWriter("STDOUT")
					if err != nil {
						t.Fatal(err)
					}
					fault := &runtimeLogFaultFile{WriteCloser: raw.file, writeOnce: true, writeN: len("Backup Successful.\n"), writeErr: syscall.ENOSPC}
					if failure == "short-write" {
						fault.writeN, fault.writeErr = 3, nil
					}
					raw.file = fault
				}
				return newExecCmd(ctx, "/bin/sh", "-c", "printf 'Backup Successful.\\n'")
			}
			err = app.runBackupJob(job)
			if !errors.Is(err, want) || !errors.Is(context.Cause(job.ctx), want) {
				t.Fatalf("logging error not propagated: err=%v cause=%v want=%v", err, context.Cause(job.ctx), want)
			}
			if state := app.deviceOperationStates["CONTROL"]; state.BackupState != backupStateFailed {
				t.Fatalf("log failure reported success: %+v", state)
			}
			text := string(deviceLogContents(t, session.directory, session.events.prefix))
			for _, marker := range []string{"event=backup.output_read_failed stream=STDOUT", "event=backup.operation_finished", "state=failed", want.Error()} {
				if !strings.Contains(text, marker) {
					t.Fatalf("missing diagnostic %q: %s", marker, text)
				}
			}
			if !strings.Contains(stderr(), "stream=STDOUT") || !strings.Contains(stderr(), want.Error()) {
				t.Fatal("write/open failure not reported directly to stderr")
			}
			if blocker != "" {
				data, err := os.ReadFile(blocker)
				if err != nil || string(data) != "untouched" {
					t.Fatalf("exclusive collision changed old file: %q %v", data, err)
				}
			}
		})
	}
}

func TestDeviceLogEventWriteFailureReportsStderr(t *testing.T) {
	app := newApplication()
	s, _ := startDeviceLogForTest(t, app, "PHONE", "events-fail", t.TempDir())
	_, stderr := captureDeviceLogStderr(t)
	s.events.file = &runtimeLogFaultFile{WriteCloser: s.events.file, writeOnce: true, writeErr: syscall.ENOSPC}
	previous, level := log.Writer(), currentLogLevel
	defer func() { log.SetOutput(previous); currentLogLevel = level }()
	log.SetOutput(io.Discard)
	currentLogLevel = logLevelError
	app.addDebugLog("PHONE", "must-not-hide-error")
	if text := stderr(); !strings.Contains(text, "event=logging.device_write_failed") || !strings.Contains(text, syscall.ENOSPC.Error()) || !strings.Contains(text, `operation_id="events-fail"`) {
		t.Fatalf("missing direct write error: %s", text)
	}
}

func TestDeviceLogBackupLifecycleSelectedDirectoryAndTerminalHistory(t *testing.T) {
	for _, scenario := range []string{"success", "command-failed", "history-prepare-failed", "history-success", "history-command-failed", "history-save-failed"} {
		t.Run(scenario, func(t *testing.T) {
			var app *application
			if scenario == "history-success" || scenario == "history-command-failed" || scenario == "history-save-failed" {
				app = historyTestApp(t)
			} else {
				app = newBackupControlTestApp(t)
			}
			selected := t.TempDir()
			app.configs["CONTROL"].BackupDirectory = selected
			var workDirectory string
			if scenario == "history-prepare-failed" {
				app.configs["CONTROL"].History.Enabled = true
				app.configs["CONTROL"].History.Count = 3
				app.cmdRunner = (&mockRunner{}).run
				app.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
					return historyBoundaryCommand(t, ctx, args, func(string) {
						t.Error("failed preparation replied and allowed transfer")
					}, "printf 'Backup Successful.\\n'")
				}
			} else if strings.HasPrefix(scenario, "history-") {
				exit := 0
				if scenario == "history-command-failed" {
					exit = 1
				}
				historyCommand(t, app, "finished", "synthetic backup", exit, &workDirectory)
				if scenario == "history-save-failed" {
					app.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
						return historyBoundaryCommand(t, ctx, args, func(parent string) {
							workDirectory = parent
							writeHistoryBackup(t, filepath.Join(parent, "CONTROL"), "finished", "synthetic backup")
							// The real gate and transferred writer succeeded; fail publication only.
							app.backupStorage.mu.Lock()
							app.backupStorage.uncertain = true
							app.backupStorage.mu.Unlock()
						}, "printf 'Backup Successful.\\n'")
					}
				}
			} else if scenario == "command-failed" {
				app.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
					return newExecCmd(ctx, "/bin/sh", "-c", "printf 'native failed\\r\\n' >&2; exit 1")
				}
			}
			job, err := app.beginBackupJob("CONTROL", "", "", false, backupRequest{Mode: "full"})
			if err != nil {
				t.Fatal(err)
			}
			var terminal []byte
			release := job.release
			job.release = func() {
				defer release()
				if app.activeDeviceLog("CONTROL") != nil {
					t.Error("finishBackupJob released ownership before closing device log")
				}
				terminal, _ = runtimeLogContents(t, filepath.Join(selected, "logs"), runtimeLogVolumeLimit)
				if !bytes.Contains(terminal, []byte("event=backup.operation_finished")) || !bytes.Contains(terminal, []byte(fmt.Sprintf("history_state=%q", job.historyState))) {
					t.Error("terminal/history result was not persisted before release", string(terminal))
				}
				app.addLog("CONTROL", "event=test.finish_backup_job_untagged")
				app.addLog("CONTROL", backupSessionLog(job.id, "event=test.finish_backup_job_old_session"))
				app.addLog("CONTROL", backupSessionLog("next-job", "event=test.finish_backup_job_next_session"))
			}
			err = app.runBackupJob(job)
			failed := strings.HasSuffix(scenario, "failed") && scenario != "history-save-failed"
			if (err != nil) != failed {
				t.Fatalf("result=%v scenario=%s", err, scenario)
			}
			if terminal == nil || app.activeDeviceLog("CONTROL") != nil {
				t.Fatal("release hook was not called or device log leaked")
			}
			data, _ := runtimeLogContents(t, filepath.Join(selected, "logs"), runtimeLogVolumeLimit)
			if !bytes.Equal(data, terminal) || bytes.Contains(data, []byte("event=test.finish_backup_job")) {
				t.Fatal("finishBackupJob logs contaminated the completed operation", string(data))
			}
			text := string(data)
			state := "state=succeeded"
			if failed {
				state = "state=failed"
			}
			for _, marker := range []string{"event=backup.operation_started", "event=backup.operation_finished", fmt.Sprintf("directory=%q", selected), fmt.Sprintf("job_id=%q", job.id), `requested_mode="full"`, fmt.Sprintf("history_state=%q", job.historyState), state} {
				if !strings.Contains(text, marker) {
					t.Fatalf("missing terminal/lifecycle marker %q: %s", marker, text)
				}
			}
			if failed && !strings.Contains(text, "event=backup.failed") {
				t.Fatal("failure event missing", text)
			}
			if scenario == "history-save-failed" && (!strings.Contains(text, "event=backup.history_save_failed") || (job.historyState != "failed" && job.historyState != "uncertain")) {
				t.Fatalf("post-execution history failure not saved: %s", text)
			}
			if scenario == "history-prepare-failed" {
				if job.historyState != "failed" {
					t.Fatalf("history preparation failure not recorded: %s", text)
				}
				// Native output now precedes local preparation by design. The failure
				// must still be the real history error, not a capability/fixture failure.
				if !errors.Is(err, backupstore.ErrUncertain) {
					t.Fatalf("history error lost at the socket gate: %v", err)
				}
			}
			if workDirectory != "" {
				if workDirectory == selected || job.backupRoot != workDirectory {
					t.Fatal("test did not exercise isolated history work")
				}
				if _, err := os.Stat(filepath.Join(workDirectory, "logs")); !os.IsNotExist(err) {
					t.Fatalf("device logs leaked into history work: %v", err)
				}
			}
			if _, err := os.Stat(filepath.Join(app.paths.BackupsRoot, "logs")); !os.IsNotExist(err) {
				t.Fatalf("device logs leaked into default root: %v", err)
			}
		})
	}
}

func TestDeviceLogBackupStartupFailuresUseSelectedDirectory(t *testing.T) {
	for _, scenario := range []string{"cancelled", "stopped", "low-battery"} {
		t.Run(scenario, func(t *testing.T) {
			app := newBackupControlTestApp(t)
			selected := filepath.Join(t.TempDir(), "selected") // The log setup must create this root.
			cfg := app.configs["CONTROL"]
			cfg.BackupDirectory = selected
			// 自动备份的条件不影响手动备份，手动备份只看自己的最低电量。
			cfg.OnlyWhenCharging, cfg.MinBatteryLevel = true, 90
			app.manualMinBatteryLevels = map[string]int{"CONTROL": 50}
			wantCode := ""
			if scenario == "low-battery" {
				// 接着电源时不看最低电量，这里用未接电源的场景。
				app.devices["CONTROL"].IsCharging = false
				app.devices["CONTROL"].BatteryLevel = 20
				wantCode = i18n.LowBattery
			}
			called := false
			app.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
				called = true
				return newExecCmd(ctx, "/bin/sh", "-c", "exit 1")
			}
			manager := app.backupIndexManager()
			app.backupCheckResults = map[string]backupCheckResult{"CONTROL": {Freshness: "current"}}
			job, err := app.beginBackupJob("CONTROL", "", "", false)
			if err != nil {
				t.Fatal(err)
			}
			var cause error
			if scenario == "cancelled" || scenario == "stopped" {
				cause = context.Canceled
				if scenario == "stopped" {
					cause = errBackupStoppedByUser
				}
				job.cancel(cause)
			}
			release := job.release
			job.release = func() {
				defer release()
				manager.mu.Lock()
				lease, epoch := manager.writes["CONTROL"], manager.epochs["CONTROL"]
				manager.mu.Unlock()
				if lease != nil || epoch != 0 {
					t.Error("startup failure acquired an index write lease")
				}
				if app.activeDeviceLog("CONTROL") != nil {
					t.Error("startup failure released ownership before closing its log")
				}
				if text := backupCheckLogText(t, selected, job.id); !strings.Contains(text, "event=backup.operation_finished") {
					t.Error("startup failure terminal log missing at release", text)
				}
			}
			err = app.runBackupJob(job)
			if err == nil || cause != nil && !errors.Is(err, cause) {
				t.Fatalf("unexpected startup result: %v (cause=%v)", err, cause)
			}
			if wantCode != "" {
				var translated *i18n.Error
				if !errors.As(err, &translated) || translated.Code != wantCode {
					t.Fatalf("startup check semantics changed: %v want %s", err, wantCode)
				}
				if scenario == "low-battery" && (translated.Params["battery"] != 20 || translated.Params["min_battery"] != 50) {
					t.Fatal("battery error parameters changed", translated.Params)
				}
			}
			if called || job.backupRoot != "" || app.backupCheckResults["CONTROL"].Freshness != "current" {
				t.Fatal("startup failure ran native backup or changed backup/index state")
			}
			text := backupCheckLogText(t, selected, job.id)
			state, code := backupFailureState(err)
			terminal := "event=backup.failed"
			if scenario == "stopped" {
				terminal = "event=backup.stopped"
			}
			for _, marker := range []string{"event=backup.operation_started", "event=backup.operation_finished", terminal, fmt.Sprintf("directory=%q", selected), "state=" + state, fmt.Sprintf("error_code=%q", code), err.Error()} {
				if !strings.Contains(text, marker) {
					t.Fatalf("missing startup failure marker %q: %s", marker, text)
				}
			}
			entries, err := os.ReadDir(selected)
			if err != nil || len(entries) != 1 || entries[0].Name() != "logs" {
				t.Fatalf("startup failure modified backup data: %v %v", entries, err)
			}
			if _, err := os.Stat(filepath.Join(app.paths.BackupsRoot, "logs")); !os.IsNotExist(err) {
				t.Fatalf("startup failure logged into default root: %v", err)
			}
		})
	}
}

func TestDeviceLogBackupUnavailableDirectoryReportsWithoutFallback(t *testing.T) {
	for _, blocker := range []string{"root", "logs"} {
		t.Run(blocker, func(t *testing.T) {
			app := newBackupControlTestApp(t)
			selected := filepath.Join(t.TempDir(), "selected")
			blocked := selected
			if blocker == "logs" {
				if err := os.Mkdir(selected, 0700); err != nil {
					t.Fatal(err)
				}
				blocked = filepath.Join(selected, "logs")
			}
			if err := os.WriteFile(blocked, []byte("untouched"), 0600); err != nil {
				t.Fatal(err)
			}
			app.configs["CONTROL"].BackupDirectory = selected
			var public bytes.Buffer
			previous, level := log.Writer(), currentLogLevel
			defer func() { log.SetOutput(previous); currentLogLevel = level }()
			log.SetOutput(&public)
			currentLogLevel = logLevelInfo
			called := false
			app.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
				called = true
				return newExecCmd(ctx, "/bin/sh", "-c", "exit 1")
			}
			manager := app.backupIndexManager()
			err := app.PerformBackup("CONTROL")
			if err == nil || called || app.activeDeviceLog("CONTROL") != nil {
				t.Fatalf("unavailable directory did not fail cleanly: %v", err)
			}
			for _, marker := range []string{"event=backup.operation_finished", "event=backup.failed", fmt.Sprintf("directory=%q", selected), err.Error()} {
				if !strings.Contains(public.String(), marker) {
					t.Fatalf("public log missing %q: %s", marker, public.String())
				}
			}
			manager.mu.Lock()
			epoch := manager.epochs["CONTROL"]
			manager.mu.Unlock()
			if epoch != 0 {
				t.Fatal("unavailable directory modified index state")
			}
			if data, err := os.ReadFile(blocked); err != nil || string(data) != "untouched" {
				t.Fatalf("directory blocker modified: %q %v", data, err)
			}
			if _, err := os.Stat(filepath.Join(app.paths.BackupsRoot, "logs")); !os.IsNotExist(err) {
				t.Fatalf("unavailable directory fell back to default root: %v", err)
			}
		})
	}
}

func TestDeviceLogRejectsDirectoryLinksWithoutFallback(t *testing.T) {
	for _, kind := range []string{"outside-link", "inside-link", "file", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			app, selected, target := newApplication(), t.TempDir(), t.TempDir()
			app.paths.BackupsRoot = filepath.Join(t.TempDir(), "default")
			path := filepath.Join(selected, "logs")
			if kind == "inside-link" {
				target = filepath.Join(selected, "inside")
				if err := os.Mkdir(target, 0700); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			switch kind {
			case "outside-link", "inside-link":
				err = os.Symlink(target, path)
			case "file":
				err = os.WriteFile(path, []byte("untouched"), 0600)
			case "fifo":
				err = syscall.Mkfifo(path, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			closeLog, err := app.startDeviceLog("PHONE", "reject-link", selected)
			if err == nil || closeLog != nil || app.activeDeviceLog("PHONE") != nil {
				t.Fatal("unsafe directory accepted", err)
			}
			app.addLog("PHONE", "must not create fallback")
			if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
				t.Fatalf("target modified: %v", err)
			}
			if _, err := os.Stat(app.paths.BackupsRoot); !os.IsNotExist(err) {
				t.Fatal("fallback created", err)
			}
			if kind == "file" {
				data, err := os.ReadFile(path)
				if err != nil || string(data) != "untouched" {
					t.Fatal("blocker changed", err)
				}
			}
		})
	}
}

func TestDeviceLogPinnedDirectoryAndExistingMode(t *testing.T) {
	app, selected := newApplication(), t.TempDir()
	path := filepath.Join(selected, "logs")
	if err := os.Mkdir(path, 0750); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	s, closeLog := startDeviceLogForTest(t, app, "PHONE", "pinned", selected)
	after, err := os.Stat(path)
	if err != nil || after.Mode() != before.Mode() || !os.SameFile(before, after) {
		t.Fatalf("existing directory changed: %v", err)
	}
	moved, outside := path+"-moved", t.TempDir()
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	// Lazy raw opening must use the original pinned root, not the path string.
	input := strings.Repeat("pinned\r\n", 400000)
	if err := app.readBackupOutput("PHONE", "pinned", strings.NewReader(input), "STDOUT", func(string, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	app.addLog("PHONE", "pinned event")
	closeLog()
	if string(deviceLogContents(t, moved, s.raw["STDOUT"].prefix)) != input {
		t.Fatal("raw output escaped pinned directory")
	}
	if text := string(deviceLogContents(t, moved, s.events.prefix)); !strings.Contains(text, "pinned event") {
		t.Fatal("event output escaped pinned directory")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("replacement link followed: %v", err)
	}
}

func TestDeviceLogConcurrentRawOpenCloseAndReplacement(t *testing.T) {
	app := newApplication()
	old, closeOld := startDeviceLogForTest(t, app, "PHONE", "concurrent-old", t.TempDir())
	var wg sync.WaitGroup
	writers := make(chan *rotatingLogWriter, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			writer, err := app.deviceRawLog("PHONE", "concurrent-old", "STDOUT")
			if err != nil {
				t.Error(err)
				return
			}
			writers <- writer
		}()
	}
	wg.Wait()
	close(writers)
	var raw *rotatingLogWriter
	for writer := range writers {
		if raw != nil && raw != writer {
			t.Fatal("concurrent getter created duplicate stream handles")
		}
		raw = writer
	}
	next, closeNext := startDeviceLogForTest(t, app, "PHONE", "concurrent-new", t.TempDir())
	start := make(chan struct{})
	successful := make(chan string, 100)
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			line := fmt.Sprintf("%03d\n", i)
			n, err := io.WriteString(raw, line)
			if err == nil && n == len(line) {
				successful <- line
			} else if n != 0 || !errors.Is(err, os.ErrClosed) {
				t.Errorf("concurrent write: n=%d err=%v", n, err)
			}
		}()
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; closeOld() }()
	}
	close(start)
	wg.Wait()
	close(successful)
	if app.activeDeviceLog("PHONE") != next {
		t.Fatal("concurrent late close removed new operation")
	}
	app.addLog("PHONE", "new operation survives")
	closeNext()
	data := deviceLogContents(t, old.directory, raw.prefix)
	count := 0
	for line := range successful {
		count++
		if bytes.Count(data, []byte(line)) != 1 {
			t.Fatalf("successful concurrent write missing: %q", line)
		}
	}
	if len(data) != count*4 {
		t.Fatal("concurrent write accounting mismatch")
	}
	if text := string(deviceLogContents(t, next.directory, next.events.prefix)); !strings.Contains(text, "new operation survives") {
		t.Fatal(text)
	}
	for _, s := range []*deviceOperationLog{old, next} {
		if _, err := s.root.Stat("."); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("operation root leaked: %v", err)
		}
		if _, err := s.events.root.Stat("."); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("event root leaked: %v", err)
		}
	}
}

func TestBackupOutputClosedWriterAndSourceErrors(t *testing.T) {
	for _, sourceError := range []bool{false, true} {
		t.Run(fmt.Sprint(sourceError), func(t *testing.T) {
			app := newApplication()
			s, _ := startDeviceLogForTest(t, app, "PHONE", "closed", t.TempDir())
			writer, err := app.deviceRawLog("PHONE", "closed", "STDOUT")
			if err != nil {
				t.Fatal(err)
			}
			var input io.Reader = strings.NewReader("Backup Successful.\n")
			want := error(os.ErrClosed)
			if sourceError {
				r, w := io.Pipe()
				w.CloseWithError(syscall.EIO)
				input, want = r, syscall.EIO
			} else if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			if err := app.readBackupOutput("PHONE", "closed", input, "STDOUT"); !errors.Is(err, want) {
				t.Fatalf("reader lost original error: %v want %v", err, want)
			}
			if text := string(deviceLogContents(t, s.directory, s.events.prefix)); !strings.Contains(text, "event=backup.output_read_failed") {
				t.Fatal("missing readable event diagnostic")
			}
		})
	}
}
