package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

const historyInspectTestUDID = "SYNTHETIC-INSPECT-ONLY"

// 沿用已有集成测试配置；未显式提供工具时跳过，绝不查找 NAS/真实样本。
func historyInspectTestSQLite(t *testing.T) string {
	t.Helper()
	binary := os.Getenv("IPHONEBACKUP_TEST_SQLITE3")
	if binary == "" {
		t.Skip("set IPHONEBACKUP_TEST_SQLITE3 to use the existing local sqlite with synthetic fixtures")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("IPHONEBACKUP_TEST_SQLITE3 must be absolute")
	}
	return binary
}

func historyInspectTestPlistutil(t *testing.T) string {
	t.Helper()
	binary := os.Getenv("IPHONEBACKUP_TEST_PLISTUTIL")
	if binary == "" {
		t.Skip("set IPHONEBACKUP_TEST_PLISTUTIL to use the existing local plistutil with synthetic fixtures")
	}
	if err := validateHistoryPlistutil(binary); err != nil {
		t.Fatal("IPHONEBACKUP_TEST_PLISTUTIL must be an absolute executable:", err)
	}
	return binary
}

// 仅将合成 XML 转成真实二进制 plist；不依赖预制或真实备份样本。
func historyInspectTestBinaryPlists(t *testing.T, binary, directory string, names ...string) {
	t.Helper()
	for _, name := range names {
		path := filepath.Join(directory, name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := newExecCmd(ctx, binary, "-f", "bin", "-i", "-", "-o", "-")
		cmd.cmd.Stdin = bytes.NewReader(data)
		output, err := cmd.cmd.Output()
		cancel()
		if err != nil || !bytes.HasPrefix(output, []byte("bplist00")) {
			t.Fatalf("synthetic binary plist setup failed: %v", err)
		}
		if err := os.WriteFile(path, output, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func historyInspectTestWrite(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

func historyInspectTestSQL(t *testing.T, binary, db, query string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := newExecCmd(ctx, binary, "-init", os.DevNull, "-batch", db, query)
	if output, err := cmd.cmd.CombinedOutput(); err != nil {
		t.Fatalf("synthetic SQLite setup failed: %v %s", err, output)
	}
}

func historyInspectTestFixture(t *testing.T, binary string, missing bool) (string, string) {
	t.Helper()
	parent := t.TempDir()
	directory := filepath.Join(parent, historyInspectTestUDID)
	if err := os.MkdirAll(filepath.Join(directory, "aa"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"Manifest.plist": `<plist><dict><key>IsEncrypted</key><false/></dict></plist>`,
		"Info.plist":     `<plist><dict><key>Device Name</key><string>PRIVATE-DEVICE-NAME</string></dict></plist>`,
		"Status.plist":   `<plist><dict><key>SnapshotState</key><string>finished</string></dict></plist>`,
	} {
		historyInspectTestWrite(t, filepath.Join(directory, name), data, 0600)
	}
	if !missing {
		// 空对象也只要求可打开；通过绝不等于对象内容完整或可恢复。
		historyInspectTestWrite(t, filepath.Join(directory, "aa", strings.Repeat("a", 40)), "", 0600)
	}
	historyInspectTestWrite(t, filepath.Join(directory, strings.Repeat("d", 40)), "synthetic object, deliberately not hashed by inspector", 0600)
	query := `CREATE TABLE Files(fileID TEXT, domain TEXT, relativePath TEXT, flags INTEGER, file BLOB);`
	for i, flag := range []int{1, 2, 4, 1} {
		query += fmt.Sprintf("INSERT INTO Files VALUES('%s','PRIVATE-DOMAIN','PRIVATE-FILENAME-%d',%d,X'000102');", strings.Repeat(string(rune('a'+i)), 40), i, flag)
	}
	historyInspectTestSQL(t, binary, filepath.Join(directory, "Manifest.db"), query)
	return parent, directory
}

type historyInspectTestEvent struct {
	Event     string            `json:"event"`
	Scope     string            `json:"scope"`
	Integrity string            `json:"integrity_check"`
	Result    backupCheckResult `json:"result"`
	Records   int64             `json:"records_checked"`
	Objects   int64             `json:"objects_checked"`
	Stage     string            `json:"stage"`
	File      string            `json:"file"`
	Outcome   string            `json:"outcome"`
	Reason    string            `json:"reason"`
}

func historyInspectTestEvents(t *testing.T, output []byte) []historyInspectTestEvent {
	t.Helper()
	if len(output) == 0 || output[len(output)-1] != '\n' {
		t.Fatal("JSONL must end with newline")
	}
	var events []historyInspectTestEvent
	for _, line := range bytes.Split(bytes.TrimSuffix(output, []byte("\n")), []byte("\n")) {
		var event historyInspectTestEvent
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatal("invalid JSONL", err)
		}
		events = append(events, event)
	}
	if events[0].Event != "started" || events[len(events)-1].Event != "completed" {
		t.Fatalf("missing lifecycle events: %+v", events)
	}
	for _, event := range []historyInspectTestEvent{events[0], events[len(events)-1]} {
		if !strings.Contains(event.Scope, "不读取备份对象内容") || !strings.Contains(event.Scope, "不证明全内容可还原") {
			t.Fatal("missing scope disclaimer")
		}
	}
	for _, secret := range []string{historyInspectTestUDID, "PRIVATE-", strings.Repeat("a", 40), "relativePath", "fileID"} {
		if bytes.Contains(output, []byte(secret)) {
			t.Fatalf("JSONL leaked %q", secret)
		}
	}
	return events
}

func TestInspectHistoryWorkSyntheticResults(t *testing.T) {
	binary := historyInspectTestSQLite(t)
	for _, tc := range []struct {
		name, state, reason, integrity string
		missing, metadata, manifest    bool
		records, objects               int64
	}{
		{"passed", "passed", "", "passed", false, true, true, 4, 2},
		{"unfinished", "issues", "not_finished", "passed", false, false, false, 0, 0},
		{"encrypted", "unavailable", "encrypted_manifest", "passed", false, true, false, 0, 0},
		{"missing", "issues", "missing_objects", "passed", true, true, true, 4, 1},
		{"corrupt", "issues", "metadata_invalid", "failed", false, false, false, 0, 0},
		{"schema", "issues", "metadata_invalid", "passed", false, true, false, 0, 0},
		{"unsupported", "unavailable", "unsupported_records", "passed", false, true, false, 4, 1},
		{"invalid", "issues", "invalid_records", "passed", false, true, true, 4, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, directory := historyInspectTestFixture(t, binary, tc.missing)
			db := filepath.Join(directory, "Manifest.db")
			switch tc.name {
			case "unfinished":
				historyInspectTestWrite(t, filepath.Join(directory, "Status.plist"), `<plist><dict><key>SnapshotState</key><string>in_progress</string></dict></plist>`, 0600)
			case "encrypted":
				historyInspectTestWrite(t, filepath.Join(directory, "Manifest.plist"), `<plist><dict><key>IsEncrypted</key><true/></dict></plist>`, 0600)
			case "corrupt":
				file, err := os.OpenFile(db, os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				_, err = file.WriteAt([]byte{0xff}, 100) // 破坏合成 SQLite 第一页 B-tree 类型。
				closeErr := file.Close()
				if err != nil || closeErr != nil {
					t.Fatal(err, closeErr)
				}
			case "schema":
				historyInspectTestSQL(t, binary, db, "ALTER TABLE Files RENAME TO Other;")
			case "unsupported":
				historyInspectTestSQL(t, binary, db, "UPDATE Files SET flags=8 WHERE fileID='"+strings.Repeat("a", 40)+"';")
			case "invalid":
				historyInspectTestSQL(t, binary, db, "UPDATE Files SET fileID='../PRIVATE-INVALID' WHERE fileID='"+strings.Repeat("a", 40)+"';")
			}
			before := historyInspectTestSnapshot(t, parent)
			var out bytes.Buffer
			err := InspectHistoryWork(context.Background(), historyInspectTestUDID, parent, binary, historyInspectTestPlistutil(t), &out)
			events := historyInspectTestEvents(t, out.Bytes())
			last := events[len(events)-1]
			got := last.Result
			if (err == nil) != (tc.name == "passed") || got.State != tc.state || got.Reason != tc.reason || last.Integrity != tc.integrity || got.MetadataComplete != tc.metadata || got.ManifestComplete != tc.manifest || got.RecordsChecked != tc.records || got.ObjectsChecked != tc.objects {
				t.Fatalf("result=%+v integrity=%s err=%v", got, last.Integrity, err)
			}
			if tc.name == "passed" && got.Freshness != "current" || tc.missing && got.MissingObjects != 1 || got.StartedAt.IsZero() || got.CompletedAt.Before(got.StartedAt) {
				t.Fatalf("inaccurate final result: %+v", got)
			}
			wantMetadata := 8
			if tc.name == "corrupt" {
				wantMetadata = 0
			} else if tc.name == "unfinished" {
				wantMetadata = 6
			}
			if len(events) != 2+wantMetadata {
				t.Fatalf("unexpected lifecycle/metadata event count: %d", len(events))
			}
			for _, event := range events[1 : len(events)-1] {
				if event.Event != "metadata" || event.Stage != "metadata" || event.Reason != "" {
					t.Fatalf("short check should only report safe metadata events: %+v", event)
				}
			}
			if !reflect.DeepEqual(before, historyInspectTestSnapshot(t, parent)) {
				t.Fatal("inspection changed synthetic source content or metadata")
			}
		})
	}
}

type historyInspectFileSnapshot struct {
	Mode                 os.FileMode
	Size                 int64
	Modified             time.Time
	Changed              syscall.Timespec
	Device, Inode, Links uint64
	UID, GID             uint32
	Digest               [32]byte
}

// 仅对很小的合成 fixture 做内容摘要以证明核验未写入；访问时间由文件系统读策略决定。
func historyInspectTestSnapshot(t *testing.T, root string) map[string]historyInspectFileSnapshot {
	t.Helper()
	result := make(map[string]historyInspectFileSnapshot)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		stat := info.Sys().(*syscall.Stat_t)
		snapshot := historyInspectFileSnapshot{Mode: info.Mode(), Size: info.Size(), Modified: info.ModTime(), Changed: stat.Ctim, Device: uint64(stat.Dev), Inode: stat.Ino, Links: uint64(stat.Nlink), UID: stat.Uid, GID: stat.Gid}
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			snapshot.Digest = sha256.Sum256(data)
		}
		result[path] = snapshot
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestInspectHistoryWorkReadonlyAndNoSQLiteStartupConfig(t *testing.T) {
	binary := historyInspectTestSQLite(t)
	parent, directory := historyInspectTestFixture(t, binary, false)
	home := t.TempDir()
	historyInspectTestWrite(t, filepath.Join(home, ".sqliterc"), ".print PRIVATE-SQLITE-STARTUP\n", 0600)
	t.Setenv("HOME", home)
	// 检查启动参数与继承 fd 的真实只读状态，再交给已有的本地 SQLite。
	wrapper := filepath.Join(t.TempDir(), "sqlite-readonly-check")
	historyInspectTestWrite(t, wrapper, `#!/bin/sh
[ "$1" = '-init' ] && [ "$2" = '/dev/null' ] && [ "$3" = '-readonly' ] && [ "$4" = '-batch' ] && [ "$5" = '-noheader' ] || exit 91
[ "$7" = 'file:/dev/fd/3?mode=ro&immutable=1' ] || exit 92
while read key value; do
  if [ "$key" = 'flags:' ]; then
    [ $((0$value & 3)) -eq 0 ] || exit 93
  fi
done < /proc/self/fdinfo/3
exec "$IPHONEBACKUP_TEST_SQLITE3" "$@"
`, 0700)
	// 空侧车可以读取，但不应清理；其他文件同样不得删除或改写。
	for _, name := range []string{"Manifest.db-wal", "Manifest.db-journal", "Manifest.db-shm", "unmanaged-work-sentinel"} {
		historyInspectTestWrite(t, filepath.Join(directory, name), "", 0600)
	}
	before, beforeHome := historyInspectTestSnapshot(t, parent), historyInspectTestSnapshot(t, home)
	var out bytes.Buffer
	if err := InspectHistoryWork(context.Background(), historyInspectTestUDID, parent, wrapper, historyInspectTestPlistutil(t), &out); err != nil {
		t.Fatal(err, out.String())
	}
	historyInspectTestEvents(t, out.Bytes())
	if !reflect.DeepEqual(before, historyInspectTestSnapshot(t, parent)) || !reflect.DeepEqual(beforeHome, historyInspectTestSnapshot(t, home)) {
		t.Fatal("read-only inspection altered source or startup configuration")
	}
}

func TestInspectHistoryWorkValidation(t *testing.T) {
	parent := t.TempDir()
	tool := filepath.Join(t.TempDir(), "must-not-run")
	historyInspectTestWrite(t, tool, "#!/bin/sh\nprintf 'PRIVATE-UNEXPECTED-EXECUTION'\nexit 99\n", 0700)
	for _, tc := range []struct{ udid, parent, sqlite string }{
		{"", parent, tool}, {"../escape", parent, tool}, {"bad/id", parent, tool},
		{historyInspectTestUDID, "relative", tool}, {historyInspectTestUDID, "", tool},
		{historyInspectTestUDID, parent, "sqlite3"}, {historyInspectTestUDID, parent, ""},
		{historyInspectTestUDID, parent, parent}, {historyInspectTestUDID, parent, filepath.Join(parent, "absent")},
	} {
		var out bytes.Buffer
		if err := InspectHistoryWork(context.Background(), tc.udid, tc.parent, tc.sqlite, tool, &out); err == nil || out.Len() != 0 {
			t.Fatalf("invalid input not rejected before inspection: %v", err)
		}
	}
	if err := InspectHistoryWork(nil, historyInspectTestUDID, parent, tool, tool, io.Discard); err == nil {
		t.Fatal("nil context accepted")
	}
	if err := InspectHistoryWork(context.Background(), historyInspectTestUDID, parent, tool, tool, nil); err == nil {
		t.Fatal("nil writer accepted")
	}
}

func historyInvalidPlistutilPaths(t *testing.T) map[string]string {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "PRIVATE-nonexecutable")
	historyInspectTestWrite(t, file, "PRIVATE", 0600)
	return map[string]string{
		"missing-argument": "",
		"relative":         "PRIVATE-relative-plistutil",
		"missing-file":     filepath.Join(dir, "PRIVATE-absent"),
		"nonexecutable":    file,
		"directory":        dir,
		"nul":              filepath.Join(dir, "PRIVATE-\x00"),
	}
}

func TestInspectHistoryWorkRejectsPlistutilBeforeStartedAndSQLite(t *testing.T) {
	parent := t.TempDir()
	marker := filepath.Join(parent, "sqlite-ran")
	t.Setenv("IPHONEBACKUP_INSPECT_TEST_EXEC_MARKER", marker)
	tool := filepath.Join(parent, "sqlite-must-not-run")
	historyInspectTestWrite(t, tool, "#!/bin/sh\nprintf ran > \"$IPHONEBACKUP_INSPECT_TEST_EXEC_MARKER\"\nexit 99\n", 0700)
	for name, plistutil := range historyInvalidPlistutilPaths(t) {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			err := InspectHistoryWork(context.Background(), historyInspectTestUDID, parent, tool, plistutil, &out)
			if err == nil || !strings.Contains(err.Error(), "plistutil") || strings.Contains(err.Error(), "PRIVATE") || strings.Contains(err.Error(), parent) || out.Len() != 0 {
				t.Fatalf("invalid plistutil not rejected safely before started: %v %s", err, out.String())
			}
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("invalid plistutil allowed SQLite execution")
			}
		})
	}
}

func TestInspectHistoryWorkMetadataFailuresAreSafe(t *testing.T) {
	sqlite, plistutil := historyInspectTestSQLite(t), historyInspectTestPlistutil(t)
	for _, name := range []string{"Manifest.plist", "Info.plist", "Status.plist"} {
		t.Run(name, func(t *testing.T) {
			parent, directory := historyInspectTestFixture(t, sqlite, false)
			historyInspectTestBinaryPlists(t, plistutil, directory, "Manifest.plist", "Info.plist", "Status.plist")
			historyInspectTestWrite(t, filepath.Join(directory, name), "bplist00PRIVATE-CORRUPT-DATA", 0600)
			var out bytes.Buffer
			err := InspectHistoryWork(context.Background(), historyInspectTestUDID, parent, sqlite, plistutil, &out)
			events := historyInspectTestEvents(t, out.Bytes())
			if err == nil || strings.Contains(err.Error(), "PRIVATE") || strings.Contains(err.Error(), parent) || bytes.Contains(out.Bytes(), []byte(parent)) {
				t.Fatalf("unsafe metadata failure: %v %s", err, out.String())
			}
			failed, completed := events[len(events)-2], events[len(events)-1]
			if failed.Event != "metadata" || failed.Stage != "metadata" || failed.File != name || failed.Outcome != "failed" || failed.Reason != "metadata_invalid" || completed.Integrity != "passed" || completed.Result.Reason != failed.Reason || completed.Result.RecordsChecked != 0 {
				t.Fatalf("failure not localized: %+v %+v", failed, completed)
			}
		})
	}
}

func TestInspectHistoryWorkPlistutilFailureIsSafe(t *testing.T) {
	sqlite, plistutil := historyInspectTestSQLite(t), historyInspectTestPlistutil(t)
	for _, tc := range []struct{ name, script, reason string }{
		{"exit", "#!/bin/sh\nprintf 'PRIVATE-TOOL-DETAIL' >&2\nexit 23\n", "metadata_invalid"},
		{"interpreter", "#!/PRIVATE-missing-interpreter\n", "read_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, directory := historyInspectTestFixture(t, sqlite, false)
			historyInspectTestBinaryPlists(t, plistutil, directory, "Manifest.plist", "Info.plist", "Status.plist")
			tool := filepath.Join(t.TempDir(), "PRIVATE-broken-plistutil")
			historyInspectTestWrite(t, tool, tc.script, 0700)
			var out bytes.Buffer
			err := InspectHistoryWork(context.Background(), historyInspectTestUDID, parent, sqlite, tool, &out)
			events := historyInspectTestEvents(t, out.Bytes())
			if err == nil || strings.Contains(err.Error(), "PRIVATE") || strings.Contains(err.Error(), parent) || bytes.Contains(out.Bytes(), []byte(parent)) {
				t.Fatalf("unsafe converter failure: %v %s", err, out.String())
			}
			failed, completed := events[len(events)-2], events[len(events)-1]
			if failed.Stage != "metadata" || failed.File != "Manifest.plist" || failed.Outcome != "failed" || failed.Reason != tc.reason || completed.Integrity != "passed" || completed.Result.RecordsChecked != 0 || completed.Result.Reason != tc.reason {
				t.Fatalf("converter failure not localized: %+v %+v", failed, completed)
			}
		})
	}
}

func TestInspectHistoryWorkMetadataObservationPrivacy(t *testing.T) {
	var out bytes.Buffer
	p := historyInspectProgress{encoder: json.NewEncoder(&out), cancel: func() { t.Fatal("unexpected cancel") }}
	observation := backupCheckObservation{Stage: "metadata", File: "Manifest.plist", Outcome: "failed", Error: errors.New("PRIVATE-TOOL-ERROR"), Result: backupCheckResult{SourceKey: "PRIVATE-SOURCE"}, Record: &backupIndexRecord{}}
	p.metadata(observation)
	var fields map[string]string
	if err := json.Unmarshal(out.Bytes(), &fields); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"event": "metadata", "stage": "metadata", "file": "Manifest.plist", "outcome": "failed", "reason": "read_failed"}
	if !reflect.DeepEqual(fields, want) {
		t.Fatalf("unexpected observation fields: %v", fields)
	}
	out.Reset()
	observation.File = "/PRIVATE/user-file"
	p.metadata(observation)
	observation.File, observation.Outcome = "Info.plist", "PRIVATE-OUTCOME"
	p.metadata(observation)
	observation.Stage, observation.Outcome = "record", "read"
	p.metadata(observation)
	if out.Len() != 0 {
		t.Fatal("observation allowed non-metadata/private fields")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failure := errors.New("PRIVATE-WRITER")
	p = historyInspectProgress{encoder: json.NewEncoder(historyInspectBrokenWriter{failure}), cancel: cancel}
	p.metadata(backupCheckObservation{Stage: "metadata", File: "Info.plist", Outcome: "reading"})
	if !errors.Is(p.err, failure) || ctx.Err() != context.Canceled {
		t.Fatal("metadata output failure did not cancel inspection")
	}
}

func TestInspectHistoryWorkIntegrityMustOnlyBeOK(t *testing.T) {
	binary := historyInspectTestSQLite(t)
	for _, tc := range []struct{ output, ending string }{
		{"", ""}, {"not ok\n", ""}, {"ok\nok\n", ""}, {"ok\nPRIVATE-TOOL-DETAIL\n", ""},
		{" ok\n", ""}, {strings.Repeat("x", 10000), ""},
		{"ok\n", "exit 1\n"}, {"ok\n", "printf 'PRIVATE-STDERR' >&2\n"},
	} {
		t.Run(fmt.Sprintf("bytes-%d", len(tc.output)), func(t *testing.T) {
			parent, _ := historyInspectTestFixture(t, binary, false)
			tool := filepath.Join(t.TempDir(), "invalid-integrity-output")
			historyInspectTestWrite(t, tool, "#!/bin/sh\nprintf '%s' '"+tc.output+"'\n"+tc.ending, 0700)
			var out bytes.Buffer
			err := InspectHistoryWork(context.Background(), historyInspectTestUDID, parent, tool, historyInspectTestPlistutil(t), &out)
			events := historyInspectTestEvents(t, out.Bytes())
			last := events[len(events)-1]
			if err == nil || last.Integrity != "failed" || last.Result.RecordsChecked != 0 || last.Result.ManifestComplete || last.Result.MetadataComplete {
				t.Fatalf("bad integrity output admitted a scan: %+v %v", last, err)
			}
		})
	}
}

func TestInspectHistoryWorkCancellation(t *testing.T) {
	binary := historyInspectTestSQLite(t)
	for _, phase := range []string{"before", "integrity", "records"} {
		t.Run(phase, func(t *testing.T) {
			parent, _ := historyInspectTestFixture(t, binary, false)
			tool := filepath.Join(t.TempDir(), "blocking-sqlite")
			script := "#!/bin/sh\ntrap 'exit 130' INT TERM\n"
			if phase == "records" {
				script += "case \"$*\" in *'PRAGMA integrity_check;'*) printf 'ok\\n'; exit 0;; esac\n"
				script += "printf '" + strings.Repeat("a", 40) + ",PRIVATE-DOMAIN,PRIVATE-FILENAME,1\\n'\n"
			}
			script += "while :; do sleep 0.02; done\n"
			historyInspectTestWrite(t, tool, script, 0700)
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			if phase == "before" {
				cancel()
			}
			started := time.Now()
			var out bytes.Buffer
			err := InspectHistoryWork(ctx, historyInspectTestUDID, parent, tool, historyInspectTestPlistutil(t), &out)
			events := historyInspectTestEvents(t, out.Bytes())
			result := events[len(events)-1].Result
			wantErr, wantReason := context.DeadlineExceeded, "timeout"
			if phase == "before" {
				wantErr, wantReason = context.Canceled, "cancelled"
			}
			if !errors.Is(err, wantErr) || result.Reason != wantReason || result.State != "unavailable" || result.ManifestComplete || time.Since(started) > 3*time.Second {
				t.Fatalf("cancellation not bounded/preserved: %+v %v", result, err)
			}
			if phase == "records" && (result.RecordsChecked != 1 || result.ObjectsChecked != 1) {
				t.Fatalf("partial counts lost: %+v", result)
			}
		})
	}
}

func TestInspectHistoryWorkRejectsSidecarsAndPlistLimit(t *testing.T) {
	binary := historyInspectTestSQLite(t)
	for _, name := range []string{"Manifest.db-wal", "Manifest.db-journal", "Info.plist"} {
		t.Run(name, func(t *testing.T) {
			parent, directory := historyInspectTestFixture(t, binary, false)
			path := filepath.Join(directory, name)
			wantReason := "read_failed"
			if name == "Info.plist" {
				file, err := os.OpenFile(path, os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				err = file.Truncate(int64(historyInspectPlistLimit) + 1)
				closeErr := file.Close()
				if err != nil || closeErr != nil {
					t.Fatal(err, closeErr)
				}
				wantReason = "resource_limit"
			} else {
				historyInspectTestWrite(t, path, "synthetic nonempty transaction", 0600)
			}
			var out bytes.Buffer
			err := InspectHistoryWork(context.Background(), historyInspectTestUDID, parent, binary, historyInspectTestPlistutil(t), &out)
			events := historyInspectTestEvents(t, out.Bytes())
			last := events[len(events)-1]
			if err == nil || last.Integrity != "not_run" || last.Result.Reason != wantReason || last.Result.ManifestComplete {
				t.Fatalf("unsafe/over-budget source accepted: %+v %v", last, err)
			}
			if name == "Info.plist" && last.Result.PlistLimitMiB != 64 {
				t.Fatal("wrong plist budget")
			}
		})
	}
}

func TestInspectHistoryWorkDetectsIntegrityWindowMutation(t *testing.T) {
	binary := historyInspectTestSQLite(t)
	parent, directory := historyInspectTestFixture(t, binary, false)
	t.Setenv("IPHONEBACKUP_INSPECT_SYNTHETIC_STATUS", filepath.Join(directory, "Status.plist"))
	tool := filepath.Join(t.TempDir(), "mutating-synthetic-sqlite")
	historyInspectTestWrite(t, tool, `#!/bin/sh
case "$*" in
  *'PRAGMA integrity_check;'*)
    printf '<plist><dict><key>SnapshotState</key><string>finished</string><key>Changed</key><true/></dict></plist>' > "$IPHONEBACKUP_INSPECT_SYNTHETIC_STATUS"
    ;;
esac
exec "$IPHONEBACKUP_TEST_SQLITE3" "$@"
`, 0700)
	var out bytes.Buffer
	err := InspectHistoryWork(context.Background(), historyInspectTestUDID, parent, tool, historyInspectTestPlistutil(t), &out)
	events := historyInspectTestEvents(t, out.Bytes())
	result := events[len(events)-1].Result
	if err == nil || result.State != "unavailable" || result.Reason != "source_changed" || result.Freshness != "stale" || result.ManifestComplete {
		t.Fatalf("integrity window change escaped detection: %+v %v", result, err)
	}
}

func TestInspectHistoryWorkProgressThrottleAndSuccessGate(t *testing.T) {
	var out bytes.Buffer
	start := time.Now()
	p := historyInspectProgress{encoder: json.NewEncoder(&out), last: start, cancel: func() { t.Fatal("unexpected cancel") }}
	result := backupCheckResult{State: "passed", Freshness: "current", MetadataComplete: true, ManifestComplete: true, RecordsChecked: 9, ObjectsChecked: 4, SourceKey: "PRIVATE-SOURCE", PlistFile: "PRIVATE-FILE"}
	for _, elapsed := range []time.Duration{0, time.Second, 5*time.Second - 1, 5 * time.Second, 5 * time.Second, 9 * time.Second, 10 * time.Second} {
		p.report(start.Add(elapsed), result)
	}
	if bytes.Count(out.Bytes(), []byte("\n")) != 2 || strings.Contains(out.String(), "PRIVATE") || !strings.Contains(out.String(), `"records_checked":9,"objects_checked":4`) {
		t.Fatalf("progress not throttled/count-only: %s", out.String())
	}
	if !historyInspectPassed(result) {
		t.Fatal("complete current pass rejected")
	}
	for _, mutate := range []func(*backupCheckResult){
		func(r *backupCheckResult) { r.State = "issues" },
		func(r *backupCheckResult) { r.MetadataComplete = false },
		func(r *backupCheckResult) { r.ManifestComplete = false },
		func(r *backupCheckResult) { r.Freshness = "stale" },
		func(r *backupCheckResult) { r.Freshness = "unknown" },
	} {
		copy := result
		mutate(&copy)
		if historyInspectPassed(copy) {
			t.Fatalf("incomplete success admitted: %+v", copy)
		}
	}
}

type historyInspectBrokenWriter struct{ err error }

func (w historyInspectBrokenWriter) Write([]byte) (int, error) { return 0, w.err }

func TestInspectHistoryWorkOutputFailure(t *testing.T) {
	failure := errors.New("PRIVATE-WRITER-DETAIL")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := historyInspectProgress{encoder: json.NewEncoder(historyInspectBrokenWriter{failure}), last: time.Now().Add(-time.Minute), cancel: cancel}
	p.report(time.Now(), backupCheckResult{RecordsChecked: 1})
	if !errors.Is(p.err, failure) || ctx.Err() != context.Canceled {
		t.Fatal("progress write failure did not cancel scan")
	}
	tool := filepath.Join(t.TempDir(), "must-not-run")
	historyInspectTestWrite(t, tool, "#!/bin/sh\nexit 99\n", 0700)
	err := InspectHistoryWork(context.Background(), historyInspectTestUDID, t.TempDir(), tool, tool, historyInspectBrokenWriter{failure})
	if !errors.Is(err, failure) || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatalf("output error not safely propagated: %v", err)
	}
}
