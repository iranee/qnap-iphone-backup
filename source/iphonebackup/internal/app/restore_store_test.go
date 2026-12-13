package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func restoreStoreTestTask(n int) restoreTask {
	at := time.Date(2026, 11, 1, 2, 3, 4, 0, time.UTC)
	return restoreTask{ID: fmt.Sprintf("rst-%032x", n), DeviceID: "target-device", DeviceName: "Target phone", SourceDeviceID: "source-device", SourceDeviceName: "Source phone", BackupID: "latest:source-device", Transport: "usb", State: "queued", Phase: "preparing", CreatedAt: at, UpdatedAt: at, Persistence: "saved"}
}

func restoreStoreTestHash(n int) string {
	hash := sha256.Sum256([]byte(fmt.Sprintf("confirmation-%d", n)))
	return hex.EncodeToString(hash[:])
}

func restoreStoreTestOpen(t *testing.T, root string) *restoreTaskStore {
	t.Helper()
	s, err := openRestoreTaskStore(root, func() time.Time { return restoreStoreTestTask(1).CreatedAt.Add(time.Hour) })
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func restoreStoreTestRead(t *testing.T, root, id string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, id+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func restoreStoreTestLine(t *testing.T, task restoreTask, hash string) []byte {
	t.Helper()
	data, err := json.Marshal(restoreTaskRecord{task, hash})
	if err != nil {
		t.Fatal(err)
	}
	return append(data, '\n')
}

func restoreStoreTestTerminal(task restoreTask, state string) restoreTask {
	at := task.CreatedAt.Add(2 * time.Hour)
	task.State, task.Phase, task.UpdatedAt, task.FinishedAt = state, "finished", at, &at
	if state == "failed" {
		task.ErrorCode = "restore_device_failed"
	}
	if state == "interrupted" {
		task.ErrorCode = "restore_process_restarted"
	}
	return task
}

func TestRestoreStorePersistsAppendOnlyAndRestarts(t *testing.T) {
	root := filepath.Join(t.TempDir(), "nested", "restore-jobs")
	s := restoreStoreTestOpen(t, root)
	task := restoreStoreTestTask(1)
	if err := s.add(task, restoreStoreTestHash(1)); err != nil {
		t.Fatal(err)
	}
	initial := restoreStoreTestRead(t, root, task.ID)
	if !bytes.HasSuffix(initial, []byte{'\n'}) || bytes.Count(initial, []byte{'\n'}) != 1 {
		t.Fatal("add did not persist one complete line")
	}
	task.State, task.Phase = "running", "validating"
	task.UpdatedAt = task.CreatedAt.Add(time.Minute)
	if err := s.update(task); err != nil {
		t.Fatal(err)
	}
	beforeRestart := restoreStoreTestRead(t, root, task.ID)
	if !bytes.HasPrefix(beforeRestart, initial) {
		t.Fatal("update replaced history")
	}
	restarted := restoreStoreTestOpen(t, root)
	got, ok := restarted.get(task.ID)
	if !ok || got.State != "interrupted" || got.Phase != "finished" || got.ErrorCode != "restore_process_restarted" || got.FinishedAt == nil || got.Persistence != "saved" {
		t.Fatalf("incorrect restart state: %+v", got)
	}
	afterRestart := restoreStoreTestRead(t, root, task.ID)
	if !bytes.HasPrefix(afterRestart, beforeRestart) || bytes.Count(afterRestart, []byte{'\n'}) != 3 {
		t.Fatal("restart did not append exactly one interrupted record")
	}
	second := restoreStoreTestOpen(t, root)
	if second.status() != "available" || !bytes.Equal(afterRestart, restoreStoreTestRead(t, root, task.ID)) {
		t.Fatal("terminal restart rewrote the journal")
	}
	if byHash, ok := second.byConfirmation(restoreStoreTestHash(1)); !ok || byHash.ID != task.ID || byHash.State != "interrupted" {
		t.Fatal("confirmation index did not survive restart")
	}
}

func TestRestoreStorePreservesTerminalStatesAndReturnsIndependentCopies(t *testing.T) {
	for i, state := range []string{"succeeded", "failed", "interrupted"} {
		t.Run(state, func(t *testing.T) {
			root := t.TempDir()
			s := restoreStoreTestOpen(t, root)
			task := restoreStoreTestTerminal(restoreStoreTestTask(i+1), state)
			want := *task.FinishedAt
			if err := s.add(task, restoreStoreTestHash(i+1)); err != nil {
				t.Fatal(err)
			}
			*task.FinishedAt = time.Time{}
			before := restoreStoreTestRead(t, root, task.ID)
			s = restoreStoreTestOpen(t, root)
			for _, getter := range []func() (restoreTask, bool){func() (restoreTask, bool) { return s.get(task.ID) }, func() (restoreTask, bool) { return s.byConfirmation(restoreStoreTestHash(i + 1)) }} {
				copy, ok := getter()
				if !ok || copy.State != state || copy.FinishedAt == nil || !copy.FinishedAt.Equal(want) {
					t.Fatalf("terminal changed: %+v", copy)
				}
				*copy.FinishedAt = time.Time{}
			}
			list := s.list()
			*list[0].FinishedAt = time.Time{}
			list[0].State = "queued"
			got, _ := s.get(task.ID)
			if got.State != state || !got.FinishedAt.Equal(want) {
				t.Fatal("returned task aliases store memory")
			}
			if err := s.update(got); err == nil {
				t.Fatal("accepted mutation of terminal task")
			}
			s.progress(task.ID, 100, 100, 1, 1)
			if got, _ := s.get(task.ID); got.DoneBytes != 0 {
				t.Fatal("progress changed a terminal task")
			}
			if !bytes.Equal(before, restoreStoreTestRead(t, root, task.ID)) {
				t.Fatal("terminal history was modified")
			}
		})
	}
}

func TestRestoreStoreProgressOnlyMemoryAndNewestFirst(t *testing.T) {
	root := t.TempDir()
	s := restoreStoreTestOpen(t, root)
	for i := 1; i <= 3; i++ {
		task := restoreStoreTestTask(i)
		if i == 1 {
			task.CreatedAt = task.CreatedAt.Add(time.Minute)
			task.UpdatedAt = task.CreatedAt
		}
		if err := s.add(task, restoreStoreTestHash(i)); err != nil {
			t.Fatal(err)
		}
	}
	list := s.list()
	if list[0].ID != restoreStoreTestTask(1).ID || list[1].ID != restoreStoreTestTask(3).ID {
		t.Fatal("list not ordered by newest creation, then descending ID")
	}
	task := restoreStoreTestTask(2)
	before := restoreStoreTestRead(t, root, task.ID)
	s.progress(task.ID, 10, 100, 1, 10)
	s.progress(task.ID, 5, 50, 0, 5)
	s.progress(task.ID, -1, 1000, 100, 100)
	s.progress("absent", 1, 1, 1, 1)
	got, _ := s.get(task.ID)
	if got.DoneBytes != 10 || got.TotalBytes != 100 || got.DoneFiles != 1 || got.TotalFiles != 10 || !bytes.Equal(before, restoreStoreTestRead(t, root, task.ID)) {
		t.Fatal("progress regressed, accepted invalid data, or wrote to disk")
	}
	// The executor's local value is older than the in-memory progress snapshot.
	task = restoreStoreTestTerminal(task, "succeeded")
	if err := s.update(task); err != nil {
		t.Fatal(err)
	}
	got, _ = restoreStoreTestOpen(t, root).get(task.ID)
	if got.DoneBytes != 10 || got.TotalFiles != 10 || got.State != "succeeded" {
		t.Fatal("phase update discarded newer progress")
	}
}

func TestRestoreStoreConfirmationAndSecrets(t *testing.T) {
	root := t.TempDir()
	s := restoreStoreTestOpen(t, root)
	task := restoreStoreTestTask(1)
	const token = "raw-confirmation-token-must-not-be-saved"
	const password = "raw-password-must-not-be-saved"
	digest := sha256.Sum256([]byte(token))
	hash := hex.EncodeToString(digest[:])
	for _, invalid := range []string{token, password, "", strings.Repeat("x", 64), hash[:63], hash + "0"} {
		if err := s.add(task, invalid); err == nil {
			t.Fatal("accepted non-SHA256 confirmation")
		}
	}
	if err := s.add(task, strings.ToUpper(hash)); err != nil {
		t.Fatal(err)
	}
	before := restoreStoreTestRead(t, root, task.ID)
	if err := s.add(task, restoreStoreTestHash(2)); !errors.Is(err, errRestoreTaskDuplicate) {
		t.Fatal("duplicate ID accepted")
	}
	if err := s.add(restoreStoreTestTask(2), hash); !errors.Is(err, errRestoreTaskDuplicate) {
		t.Fatal("duplicate confirmation accepted")
	}
	for _, value := range []string{hash, strings.ToUpper(hash)} {
		if got, ok := s.byConfirmation(value); !ok || got.ID != task.ID {
			t.Fatal("confirmation lookup failed")
		}
	}
	if !bytes.Equal(before, restoreStoreTestRead(t, root, task.ID)) {
		t.Fatal("duplicate submission appended a record")
	}
	public, err := json.Marshal(s.list())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{token, password, "password", "confirmationToken"} {
		if bytes.Contains(before, []byte(secret)) || bytes.Contains(public, []byte(secret)) {
			t.Fatal("secret entered serialized task")
		}
	}
	if bytes.Contains(public, []byte(hash)) || bytes.Contains(public, []byte("confirmationHash")) || !bytes.Contains(before, []byte(hash)) {
		t.Fatal("confirmation hash is missing from journal or leaked into public task")
	}
}

func TestRestoreStoreRejectsInvalidTasks(t *testing.T) {
	mutations := map[string]func(*restoreTask){
		"id":                  func(v *restoreTask) { v.ID = "rst-abc" },
		"device":              func(v *restoreTask) { v.DeviceID = "../device" },
		"source":              func(v *restoreTask) { v.SourceDeviceID = "" },
		"backup":              func(v *restoreTask) { v.BackupID = "latest:another-device" },
		"name":                func(v *restoreTask) { v.DeviceName = strings.Repeat("x", 257) },
		"control":             func(v *restoreTask) { v.SourceDeviceName = "phone\nsecret" },
		"utf8":                func(v *restoreTask) { v.DeviceName = string([]byte{0xff}) },
		"transport":           func(v *restoreTask) { v.Transport = "auto" },
		"state":               func(v *restoreTask) { v.State = "unknown" },
		"phase":               func(v *restoreTask) { v.Phase = "copying" },
		"active-finished":     func(v *restoreTask) { v.FinishedAt = &v.CreatedAt },
		"terminal-unfinished": func(v *restoreTask) { v.State = "succeeded"; v.Phase = "finished" },
		"created":             func(v *restoreTask) { v.CreatedAt = time.Time{} },
		"updated":             func(v *restoreTask) { v.UpdatedAt = v.CreatedAt.Add(-time.Second) },
		"negative":            func(v *restoreTask) { v.DoneFiles = -1 },
		"raw-error": func(v *restoreTask) {
			*v = restoreStoreTestTerminal(*v, "failed")
			v.ErrorCode = "password=/private/path"
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			s := restoreStoreTestOpen(t, root)
			task := restoreStoreTestTask(1)
			mutate(&task)
			if err := s.add(task, restoreStoreTestHash(1)); err == nil {
				t.Fatal("accepted invalid task")
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 0 || len(s.list()) != 0 || s.status() != "available" {
				t.Fatal("invalid task affected storage")
			}
		})
	}
}

func TestRestoreStoreRejectsMalformedJSONWithoutChangingEvidence(t *testing.T) {
	task := restoreStoreTestTerminal(restoreStoreTestTask(1), "succeeded")
	valid := restoreStoreTestLine(t, task, restoreStoreTestHash(1))
	cases := map[string][]byte{
		"empty":                      nil,
		"garbage":                    []byte("not JSON\n"),
		"half-first-line":            valid[:len(valid)/2],
		"missing-newline":            valid[:len(valid)-1],
		"blank-line":                 []byte("\n"),
		"unknown-field":              bytes.Replace(valid, []byte(`"task":{`), []byte(`"password":"raw-password","task":{`), 1),
		"unknown-task-field":         bytes.Replace(valid, []byte(`"task":{`), []byte(`"task":{"confirmationToken":"raw-token",`), 1),
		"case-alias":                 bytes.Replace(valid, []byte(`"deviceId"`), []byte(`"DeviceId"`), 1),
		"duplicate":                  bytes.Replace(valid, []byte(`"state":"succeeded"`), []byte(`"state":"failed","state":"succeeded"`), 1),
		"missing-counter":            bytes.Replace(valid, []byte(`"doneBytes":0,`), nil, 1),
		"null":                       bytes.Replace(valid, []byte(`"doneBytes":0`), []byte(`"doneBytes":null`), 1),
		"bad-state":                  bytes.Replace(valid, []byte(`"state":"succeeded"`), []byte(`"state":"unknown"`), 1),
		"filename-mismatch":          bytes.Replace(valid, []byte(task.ID), []byte(restoreStoreTestTask(2).ID), 1),
		"bad-hash":                   bytes.Replace(valid, []byte(restoreStoreTestHash(1)), []byte("raw-token"), 1),
		"multiple-values":            append(append([]byte(nil), valid[:len(valid)-1]...), []byte(" {}\n")...),
		"overlong-line":              append(bytes.Repeat([]byte{' '}, restoreTaskMaxLineBytes), valid...),
		"oversize-file":              bytes.Repeat([]byte{'x'}, restoreTaskMaxFileBytes+1),
		"unexpected-terminal-append": append(append([]byte(nil), valid...), valid...),
	}
	for name, evidence := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, task.ID+".jsonl"), evidence, 0755); err != nil {
				t.Fatal(err)
			}
			s, err := openRestoreTaskStore(root, nil)
			if err == nil || s == nil || s.status() != "partial" {
				t.Fatal("corrupt journal did not fail closed")
			}
			if err := s.add(restoreStoreTestTask(2), restoreStoreTestHash(2)); err == nil {
				t.Fatal("corruption allowed another restore")
			}
			if !bytes.Equal(evidence, restoreStoreTestRead(t, root, task.ID)) {
				t.Fatal("corrupt evidence was changed or removed")
			}
		})
	}
}

func TestRestoreStoreRejectsRewrittenIdentityAndConfirmationHistory(t *testing.T) {
	for _, kind := range []string{"confirmation", "identity", "phase-regression", "duplicate-confirmation"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			first := restoreStoreTestTask(1)
			first.State, first.Phase = "running", "validating"
			hash := restoreStoreTestHash(1)
			prefix := restoreStoreTestLine(t, first, hash)
			second := first
			switch kind {
			case "confirmation":
				hash = restoreStoreTestHash(2)
			case "identity":
				second.DeviceID = "another-target"
			case "phase-regression":
				second.Phase = "preparing"
			case "duplicate-confirmation":
				second.ID = restoreStoreTestTask(2).ID
			}
			evidence := append(append([]byte(nil), prefix...), restoreStoreTestLine(t, second, hash)...)
			if kind == "duplicate-confirmation" {
				evidence = prefix
				if err := os.WriteFile(filepath.Join(root, second.ID+".jsonl"), restoreStoreTestLine(t, second, hash), 0755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(root, first.ID+".jsonl"), evidence, 0755); err != nil {
				t.Fatal(err)
			}
			s, err := openRestoreTaskStore(root, nil)
			if err == nil || s.status() != "partial" {
				t.Fatal("ambiguous history accepted")
			}
			got, ok := s.byConfirmation(restoreStoreTestHash(1))
			if !ok || got.ID != first.ID || got.State != "interrupted" || got.Persistence != "error" {
				t.Fatal("safe confirmation association lost")
			}
			if !bytes.Equal(evidence, restoreStoreTestRead(t, root, first.ID)) {
				t.Fatal("ambiguous history rewritten")
			}
		})
	}
}

func TestRestoreStoreIncompleteSuffixKeepsSafePrefixAndBlocksAllNewTasks(t *testing.T) {
	for _, state := range []string{"queued", "succeeded"} {
		t.Run(state, func(t *testing.T) {
			root := t.TempDir()
			task := restoreStoreTestTask(1)
			if state == "succeeded" {
				task = restoreStoreTestTerminal(task, state)
			}
			evidence := append(restoreStoreTestLine(t, task, restoreStoreTestHash(1)), []byte(`{"task":{"state":"failed"`)...)
			if err := os.WriteFile(filepath.Join(root, task.ID+".jsonl"), evidence, 0755); err != nil {
				t.Fatal(err)
			}
			s, err := openRestoreTaskStore(root, nil)
			if err == nil || s.status() != "partial" {
				t.Fatal("incomplete suffix was ignored")
			}
			got, ok := s.byConfirmation(restoreStoreTestHash(1))
			if !ok || got.Persistence != "error" || got.FinishedAt == nil || (state == "queued" && got.State != "interrupted") || (state == "succeeded" && got.State != state) {
				t.Fatalf("safe prefix lost or reported as durable: %+v", got)
			}
			if !bytes.Equal(evidence, restoreStoreTestRead(t, root, task.ID)) {
				t.Fatal("incomplete tail was truncated, replaced, or appended over")
			}
		})
	}
}

func TestRestoreStoreRejectsSymlinksAndNonRegularFiles(t *testing.T) {
	for _, kind := range []string{"root-link", "parent-link", "file-link", "contained-file-link", "directory-entry", "hard-link"} {
		t.Run(kind, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "records")
			outside := filepath.Join(base, "outside")
			if err := os.Mkdir(root, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(outside, 0755); err != nil {
				t.Fatal(err)
			}
			task := restoreStoreTestTerminal(restoreStoreTestTask(1), "succeeded")
			evidence := restoreStoreTestLine(t, task, restoreStoreTestHash(1))
			victim := filepath.Join(outside, task.ID+".jsonl")
			if err := os.WriteFile(victim, evidence, 0640); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(root, task.ID+".jsonl")
			var err error
			switch kind {
			case "root-link":
				root = filepath.Join(base, "linked-root")
				err = os.Symlink(outside, root)
			case "parent-link":
				err = os.Symlink(outside, filepath.Join(base, "linked-parent"))
				root = filepath.Join(base, "linked-parent", "new-records")
			case "file-link":
				err = os.Symlink(victim, link)
			case "contained-file-link":
				victim = filepath.Join(root, restoreStoreTestTask(2).ID+".jsonl")
				if err = os.WriteFile(victim, evidence, 0640); err == nil {
					err = os.Symlink(victim, link)
				}
			case "directory-entry":
				err = os.Mkdir(link, 0755)
			case "hard-link":
				err = os.Link(victim, link)
			}
			if err != nil {
				t.Skipf("link fixture unavailable: %v", err)
			}
			s, err := openRestoreTaskStore(root, nil)
			if err == nil || s.status() != "partial" {
				t.Fatal("unsafe filesystem object accepted")
			}
			after, err := os.ReadFile(victim)
			if err != nil || !bytes.Equal(evidence, after) {
				t.Fatal("unsafe target modified")
			}
			if kind == "parent-link" {
				if _, err := os.Lstat(filepath.Join(outside, "new-records")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("created through linked parent")
				}
			}
		})
	}
}

func TestRestoreStoreRejectsDirectoryReplacementAndFileTampering(t *testing.T) {
	for _, kind := range []string{"root", "file", "same-size-edit"} {
		t.Run(kind, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "records")
			s := restoreStoreTestOpen(t, root)
			task := restoreStoreTestTask(1)
			if err := s.add(task, restoreStoreTestHash(1)); err != nil {
				t.Fatal(err)
			}
			original := restoreStoreTestRead(t, root, task.ID)
			path := filepath.Join(root, task.ID+".jsonl")
			switch kind {
			case "root":
				if err := os.Rename(root, filepath.Join(base, "old-records")); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(root, 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, original, 0755); err != nil {
					t.Fatal(err)
				}
			case "file":
				if err := os.Rename(path, filepath.Join(base, "old-record")); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, original, 0755); err != nil {
					t.Fatal(err)
				}
			case "same-size-edit":
				original = bytes.Replace(original, []byte("Target phone"), []byte("Edited phone"), 1)
				if err := os.WriteFile(path, original, 0755); err != nil {
					t.Fatal(err)
				}
			}
			task = restoreStoreTestTerminal(task, "failed")
			if err := s.update(task); err == nil || s.status() != "partial" {
				t.Fatal("replacement accepted")
			}
			if !bytes.Equal(original, restoreStoreTestRead(t, root, task.ID)) {
				t.Fatal("replacement received an append")
			}
			got, _ := s.get(task.ID)
			if got.State != "failed" || got.Persistence != "error" {
				t.Fatal("execution state was lost")
			}
		})
	}
}

func TestRestoreStoreFailedWritesKeepStateAndNeverRetryUncertainTail(t *testing.T) {
	for _, stage := range []string{"before-write", "half-write", "sync"} {
		t.Run(stage, func(t *testing.T) {
			root := t.TempDir()
			s := restoreStoreTestOpen(t, root)
			task := restoreStoreTestTask(1)
			if err := s.add(task, restoreStoreTestHash(1)); err != nil {
				t.Fatal(err)
			}
			s.writeRecord = func(file *os.File, data []byte) error {
				switch stage {
				case "half-write":
					_, _ = file.Write(data[:len(data)/2])
				case "sync":
					_, _ = file.Write(data) // Emulate fsync failure after a complete write.
				}
				return io.ErrClosedPipe
			}
			task.State, task.Phase = "running", "validating"
			if err := s.update(task); err == nil {
				t.Fatal("failed write reported success")
			}
			got, _ := s.get(task.ID)
			if got.State != "running" || got.Phase != "validating" || got.Persistence != "error" || s.status() != "partial" {
				t.Fatal("new execution state not retained")
			}
			before := restoreStoreTestRead(t, root, task.ID)
			s.writeRecord = writeRestoreTaskRecord
			task = restoreStoreTestTerminal(task, "failed")
			if err := s.update(task); err == nil {
				t.Fatal("uncertain journal was retried")
			}
			got, _ = s.get(task.ID)
			if got.State != "failed" || got.FinishedAt == nil || got.Persistence != "error" {
				t.Fatal("failed terminal state not visible")
			}
			if !bytes.Equal(before, restoreStoreTestRead(t, root, task.ID)) {
				t.Fatal("appended after uncertain tail")
			}
			if err := s.add(restoreStoreTestTask(2), restoreStoreTestHash(2)); err == nil {
				t.Fatal("persistence failure allowed new task")
			}
		})
	}
}

func TestRestoreStoreFailedAddReservesConfirmationAndRetainsFile(t *testing.T) {
	root := t.TempDir()
	s := restoreStoreTestOpen(t, root)
	task := restoreStoreTestTask(1)
	s.writeRecord = func(file *os.File, data []byte) error {
		_, _ = file.Write(data[:len(data)/2])
		return io.ErrShortWrite
	}
	if err := s.add(task, restoreStoreTestHash(1)); err == nil {
		t.Fatal("failed add reported success")
	}
	got, ok := s.byConfirmation(restoreStoreTestHash(1))
	if !ok || got.State != "failed" || got.Persistence != "error" || got.FinishedAt == nil || s.status() != "partial" {
		t.Fatal("failed add could be mistaken for executable task")
	}
	evidence := restoreStoreTestRead(t, root, task.ID)
	if len(evidence) == 0 || bytes.HasSuffix(evidence, []byte{'\n'}) {
		t.Fatal("failure evidence missing")
	}
	if err := s.add(restoreStoreTestTask(2), restoreStoreTestHash(1)); !errors.Is(err, errRestoreTaskDuplicate) {
		t.Fatal("confirmation not reserved after uncertain write")
	}
	if _, err := openRestoreTaskStore(root, nil); err == nil {
		t.Fatal("half-written add accepted on restart")
	}
	if !bytes.Equal(evidence, restoreStoreTestRead(t, root, task.ID)) {
		t.Fatal("failed add file removed or rewritten")
	}
}

func TestRestoreStoreAddWaitsForSynchronousPersistence(t *testing.T) {
	s := restoreStoreTestOpen(t, t.TempDir())
	entered, release, returned := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	s.writeRecord = func(file *os.File, data []byte) error {
		close(entered)
		<-release
		return writeRestoreTaskRecord(file, data)
	}
	go func() { returned <- s.add(restoreStoreTestTask(1), restoreStoreTestHash(1)) }()
	<-entered
	select {
	case <-returned:
		t.Fatal("add returned before persistence completed")
	default:
	}
	close(release)
	if err := <-returned; err != nil {
		t.Fatal(err)
	}
}

func TestRestoreStoreCapacityNeverDeletesExistingRecords(t *testing.T) {
	root := t.TempDir()
	s := restoreStoreTestOpen(t, root)
	task := restoreStoreTestTerminal(restoreStoreTestTask(1), "succeeded")
	if err := s.add(task, restoreStoreTestHash(1)); err != nil {
		t.Fatal(err)
	}
	evidence := restoreStoreTestRead(t, root, task.ID)
	// Seed real journals directly to avoid 10,000 fsyncs in the fixture setup.
	for n := 2; n <= restoreTaskMaxRecords; n++ {
		v := restoreStoreTestTerminal(restoreStoreTestTask(n), "succeeded")
		data := restoreStoreTestLine(t, v, restoreStoreTestHash(n))
		if err := os.WriteFile(filepath.Join(root, v.ID+".jsonl"), data, 0755); err != nil {
			t.Fatal(err)
		}
	}
	s = restoreStoreTestOpen(t, root)
	if err := s.add(restoreStoreTestTask(restoreTaskMaxRecords+1), restoreStoreTestHash(restoreTaskMaxRecords+1)); !errors.Is(err, errRestoreTaskLimit) {
		t.Fatal("capacity did not reject new task")
	}
	if len(s.list()) != restoreTaskMaxRecords || !bytes.Equal(evidence, restoreStoreTestRead(t, root, task.ID)) {
		t.Fatal("capacity evicted history")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != restoreTaskMaxRecords {
		t.Fatal("capacity created or removed files")
	}
	// An over-limit directory also fails closed, without deleting the extra file.
	extra := restoreStoreTestTask(restoreTaskMaxRecords + 1)
	if err := os.WriteFile(filepath.Join(root, extra.ID+".jsonl"), restoreStoreTestLine(t, extra, restoreStoreTestHash(restoreTaskMaxRecords+1)), 0755); err != nil {
		t.Fatal(err)
	}
	loaded, err := openRestoreTaskStore(root, nil)
	if err == nil || loaded.status() != "partial" {
		t.Fatal("over-limit startup accepted")
	}
	entries, err = os.ReadDir(root)
	if err != nil || len(entries) != restoreTaskMaxRecords+1 || !bytes.Equal(evidence, restoreStoreTestRead(t, root, task.ID)) {
		t.Fatal("over-limit startup deleted history")
	}
}

func TestRestoreStoreFileBudgetStopsAppendingWithoutTruncation(t *testing.T) {
	root := t.TempDir()
	s := restoreStoreTestOpen(t, root)
	task := restoreStoreTestTask(1)
	if err := s.add(task, restoreStoreTestHash(1)); err != nil {
		t.Fatal(err)
	}
	task.State = "running"
	failed := false
	for i := 0; i < 200; i++ {
		before := restoreStoreTestRead(t, root, task.ID)
		if err := s.update(task); err != nil {
			failed = true
			if !errors.Is(err, errRestoreTaskLimit) || !bytes.Equal(before, restoreStoreTestRead(t, root, task.ID)) {
				t.Fatal("file limit changed old data")
			}
			break
		}
	}
	if !failed || len(restoreStoreTestRead(t, root, task.ID)) > restoreTaskMaxFileBytes || s.status() != "partial" {
		t.Fatal("file budget not enforced")
	}
	// Startup cannot pretend the active task's interrupted append was durable.
	loaded, err := openRestoreTaskStore(root, nil)
	if err == nil || loaded.status() != "partial" {
		t.Fatal("restart append failure was hidden")
	}
	got, _ := loaded.get(task.ID)
	if got.State != "interrupted" || got.Persistence != "error" {
		t.Fatal("restart lost safe execution state")
	}
}

func TestRestoreStoreModesAndConcurrentReadersWriters(t *testing.T) {
	root := filepath.Join(t.TempDir(), "records")
	s := restoreStoreTestOpen(t, root)
	info, err := os.Stat(root)
	if err != nil || info.Mode().Perm() != 0755 {
		t.Fatal("new directory mode is not 0755")
	}
	task := restoreStoreTestTask(1)
	if err := s.add(task, restoreStoreTestHash(1)); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, task.ID+".jsonl")
	info, err = os.Stat(file)
	if err != nil || info.Mode().Perm() != 0755 {
		t.Fatal("new task file mode is not 0755")
	}
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0640); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for i := 1; i <= 50; i++ {
				s.progress(task.ID, int64(i), 50, int64(i), 50)
				_, _ = s.get(task.ID)
				_, _ = s.byConfirmation(restoreStoreTestHash(1))
				_ = s.list()
				_ = s.status()
			}
		}()
	}
	group.Add(1)
	go func() {
		defer group.Done()
		value := task
		for _, phase := range []string{"preparing", "validating", "restoring"} {
			value.State, value.Phase = "running", phase
			if err := s.update(value); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	group.Wait()
	terminal := restoreStoreTestTerminal(task, "succeeded")
	if err := s.update(terminal); err != nil {
		t.Fatal(err)
	}
	got, _ := s.get(task.ID)
	if got.DoneBytes != 50 || got.DoneFiles != 50 || got.Persistence != "saved" {
		t.Fatal("concurrent updates lost progress")
	}
	_ = restoreStoreTestOpen(t, root)
	for path, want := range map[string]os.FileMode{root: 0700, file: 0640} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != want {
			t.Fatal("existing mode was forced")
		}
	}
}
