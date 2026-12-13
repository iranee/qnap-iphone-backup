//go:build linux

package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

var transferJournalInjected = errors.New("synthetic journal boundary failure")

type transferJournalFixture struct {
	base, root, config, target string
	before, after              map[string][]byte
}

// Intentionally NOT t.TempDir: interrupted journals, copied targets, and every
// fault artifact are retained, including failed tests. No cleanup or chmod.
func newTransferJournalFixture(t *testing.T, missing bool) *transferJournalFixture {
	t.Helper()
	base, err := os.MkdirTemp(os.Getenv("TRANSFER_JOURNAL_TEST_ROOT"), "transfer-journal-")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("retained synthetic fixture: %s", base)
	f := &transferJournalFixture{base: base, root: filepath.Join(base, "configs"), target: filepath.Join(base, "copied-backup"), before: map[string][]byte{}, after: map[string][]byte{}}
	f.config = filepath.Join(f.root, "backup_configs.json")
	for _, path := range []string{f.root, f.target, filepath.Join(f.target, "sub")} {
		if err := os.Mkdir(path, 0750); err != nil {
			t.Fatal(err)
		}
	}
	transferJournalTestWrite(t, filepath.Join(f.target, "sub", "payload"), []byte("synthetic backup bytes"), 0640)
	transferJournalTestWrite(t, filepath.Join(f.root, "unrelated.bin"), []byte("unrelated synthetic state"), 0600)
	for i, name := range transferJournalOrder(f.config, "SYNTHETIC-DEVICE") {
		f.after[name] = []byte(fmt.Sprintf(`{"image":"after-%d","unrelated":"preserved"}`, i))
		if !missing {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(f.root, name)), 0750); err != nil {
				t.Fatal(err)
			}
			// In particular, main and last-good deliberately start unequal.
			f.before[name] = []byte(fmt.Sprintf(`{"image":"before-%d","unrelated":"preserved"}`, i))
			transferJournalTestWrite(t, filepath.Join(f.root, name), f.before[name], 0755)
		}
	}
	return f
}

func transferJournalTestWrite(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}

func (f *transferJournalFixture) prepare(t *testing.T) *backupTransferJournal {
	t.Helper()
	j, err := prepareBackupTransferJournal(context.Background(), f.root, f.config, "SYNTHETIC-DEVICE", f.after, []string{f.target})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func (f *transferJournalFixture) recover() error {
	return recoverBackupTransferJournals(context.Background(), f.root, f.config)
}

func (f *transferJournalFixture) check(t *testing.T, after bool) {
	t.Helper()
	want := f.before
	if after {
		want = f.after
	}
	for name := range f.after {
		data, err := os.ReadFile(filepath.Join(f.root, name))
		expected, exists := want[name]
		if !exists {
			if !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("%s should be absent, got %q / %v", name, data, err)
			}
		} else if err != nil || !bytes.Equal(data, expected) {
			t.Fatalf("%s mixed/incorrect image: %q, want %q: %v", name, data, expected, err)
		}
	}
	for path, want := range map[string]string{filepath.Join(f.root, "unrelated.bin"): "unrelated synthetic state", filepath.Join(f.target, "sub", "payload"): "synthetic backup bytes"} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("unrelated/target file lost: %s: %q %v", path, data, err)
		}
	}
}

func transferJournalTestLogDir(t *testing.T, f *transferJournalFixture) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.root, "backup-transfers/v1"))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		return ""
	}
	if len(entries) != 1 {
		t.Fatalf("unexpected log count: %d", len(entries))
	}
	return filepath.Join(f.root, "backup-transfers/v1", entries[0].Name())
}

func (f *transferJournalFixture) decided(t *testing.T) *backupTransferJournal {
	t.Helper()
	j := f.prepare(t)
	j.step = func(step string) error {
		if step == "publish:before" {
			return transferJournalInjected
		}
		return nil
	}
	if err := j.Commit(context.Background()); !errors.Is(err, errBackupTransferCommitUncertain) || !errors.Is(err, transferJournalInjected) {
		t.Fatalf("expected durable decision and preserved cause: %v", err)
	}
	return j
}

func transferJournalTestSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		st := info.Sys().(*syscall.Stat_t)
		value := fmt.Sprintf("%s:%d:%d:%d:%d", info.Mode(), st.Uid, st.Gid, st.Dev, st.Ino)
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			value += ":" + string(data)
		}
		out[path] = value
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestBackupTransferJournalRoundTrip(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprintf("missing-%t", missing), func(t *testing.T) {
			f := newTransferJournalFixture(t, missing)
			j := f.prepare(t)
			f.check(t, false)
			if err := f.recover(); err != nil {
				t.Fatal(err)
			}
			f.check(t, false) // No COMMIT: never redo copy or metadata.
			var order []string
			j.step = func(step string) error {
				if strings.HasPrefix(step, "rename:") && strings.HasSuffix(step, ":after") {
					order = append(order, strings.TrimSuffix(strings.TrimPrefix(step, "rename:"), ":after"))
				}
				return nil
			}
			if err := j.Commit(context.Background()); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(order, transferJournalOrder(f.config, "SYNTHETIC-DEVICE")) {
				t.Fatalf("publication order: %v", order)
			}
			f.check(t, true)
			for i := 0; i < 3; i++ {
				if err := f.recover(); err != nil {
					t.Fatal(err)
				}
			}
			// A valid DONE does not reapply old snapshots or require old targets.
			transferJournalTestWrite(t, f.config, []byte("later legitimate configuration"), 0755)
			if err := os.Rename(f.target, f.target+"-retained"); err != nil {
				t.Fatal(err)
			}
			before := transferJournalTestSnapshot(t, f.base)
			if err := f.recover(); err != nil {
				t.Fatal(err)
			}
			if err := j.Commit(context.Background()); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
				t.Fatal("DONE replay restored old state")
			}
		})
	}
}

// Each event is a BEFORE or AFTER hook around an actual mkdir/O_EXCL/write/
// file.Sync/Renameat/directory.Sync boundary, not a fabricated final state.
func TestBackupTransferJournalEveryPrepareCommitBoundary(t *testing.T) {
	baseline := newTransferJournalFixture(t, true)
	var trace []string
	record := func(step string) error { trace = append(trace, step); return nil }
	j, err := prepareBackupTransferJournalWithStep(context.Background(), baseline.root, baseline.config, "SYNTHETIC-DEVICE", baseline.after, []string{baseline.target}, record)
	if err != nil {
		t.Fatal(err)
	}
	prepareEvents := len(trace)
	if err := j.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Logf("injecting %d real boundary events (%d prepare, %d commit)", len(trace), prepareEvents, len(trace)-prepareEvents)
	for stop, label := range trace {
		t.Run(fmt.Sprintf("%03d-%s", stop, strings.ReplaceAll(label, "/", "_")), func(t *testing.T) {
			f := newTransferJournalFixture(t, true)
			index := 0
			hook := func(step string) error {
				if index >= len(trace) || step != trace[index] {
					t.Fatalf("non-deterministic trace %d: %s", index, step)
				}
				i := index
				index++
				if i == stop {
					return transferJournalInjected
				}
				return nil
			}
			j, err := prepareBackupTransferJournalWithStep(context.Background(), f.root, f.config, "SYNTHETIC-DEVICE", f.after, []string{f.target}, hook)
			if err == nil {
				err = j.Commit(context.Background())
			}
			if !errors.Is(err, transferJournalInjected) || index != stop+1 {
				t.Fatalf("injection not reached or cause lost: %v, %d", err, index)
			}
			if stop >= prepareEvents && !errors.Is(err, errBackupTransferCommitUncertain) {
				t.Fatalf("commit boundary error is not uncertain: %v", err)
			}
			transferJournalTestRestart(t, f)
		})
	}
}

// Interpret the real surviving marker bytes. Empty COMMIT/DONE files are NOT
// repaired: strict recovery blocks and preserves all artifacts for diagnosis.
func transferJournalTestRestart(t *testing.T, f *transferJournalFixture) {
	t.Helper()
	dir := transferJournalTestLogDir(t, f)
	if dir == "" {
		before := transferJournalTestSnapshot(t, f.base)
		if err := f.recover(); err != nil || !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
			t.Fatalf("no-journal recovery changed state: %v", err)
		}
		f.check(t, false)
		return
	}
	commit, commitErr := os.ReadFile(filepath.Join(dir, "COMMIT"))
	done, doneErr := os.ReadFile(filepath.Join(dir, "DONE"))
	before := transferJournalTestSnapshot(t, f.base)
	err := f.recover()
	if commitErr != nil {
		if !errors.Is(commitErr, os.ErrNotExist) || err != nil {
			t.Fatalf("no-decision recovery: %v / %v", commitErr, err)
		}
		f.check(t, false)
		if !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
			t.Fatal("uncommitted debris modified")
		}
		return
	}
	if len(commit) == 0 || doneErr == nil && len(done) == 0 {
		if !errors.Is(err, errBackupTransferCommitUncertain) {
			t.Fatalf("partial marker must block: %v", err)
		}
		if !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
			t.Fatal("partial marker recovery wrote files")
		}
		f.check(t, len(commit) != 0)
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	f.check(t, true)
	if err = f.recover(); err != nil {
		t.Fatal(err)
	}
	f.check(t, true)
}

func TestBackupTransferJournalEveryRecoveryBoundary(t *testing.T) {
	for _, alreadyAfter := range []bool{false, true} {
		t.Run(fmt.Sprintf("already-after-%t", alreadyAfter), func(t *testing.T) {
			setup := func(t *testing.T) *transferJournalFixture {
				f := newTransferJournalFixture(t, false)
				j := f.prepare(t)
				stop := "publish:before"
				if alreadyAfter {
					stop = "sync-published:" + filepath.Base(f.config) + ".last-good:before"
				}
				j.step = func(step string) error {
					if step == stop {
						return transferJournalInjected
					}
					return nil
				}
				if err := j.Commit(context.Background()); !errors.Is(err, errBackupTransferCommitUncertain) {
					t.Fatalf("expected interrupted commit: %v", err)
				}
				return f
			}
			baseline := setup(t)
			var trace []string
			if err := recoverBackupTransferJournalsWithStep(context.Background(), baseline.root, baseline.config, func(s string) error { trace = append(trace, s); return nil }); err != nil {
				t.Fatal(err)
			}
			t.Logf("injecting %d recovery boundary events", len(trace))
			for stop, label := range trace {
				t.Run(fmt.Sprintf("%03d-%s", stop, strings.ReplaceAll(label, "/", "_")), func(t *testing.T) {
					f := setup(t)
					index := 0
					err := recoverBackupTransferJournalsWithStep(context.Background(), f.root, f.config, func(s string) error {
						if index >= len(trace) || s != trace[index] {
							t.Fatalf("unexpected recovery event %d: %s", index, s)
						}
						i := index
						index++
						if i == stop {
							return transferJournalInjected
						}
						return nil
					})
					if !errors.Is(err, errBackupTransferCommitUncertain) || !errors.Is(err, transferJournalInjected) || index != stop+1 {
						t.Fatalf("recovery injection/cause: %v (%d)", err, index)
					}
					transferJournalTestRestart(t, f)
				})
			}
		})
	}
}

func TestBackupTransferJournalThirdImageWritesNothing(t *testing.T) {
	for _, committed := range []bool{false, true} {
		for _, name := range []string{"backup_configs.json", "backup_configs.json.last-good", "history-stores.json", "backup-generations/v1/SYNTHETIC-DEVICE.json"} {
			t.Run(fmt.Sprintf("committed-%t-%s", committed, strings.ReplaceAll(name, "/", "_")), func(t *testing.T) {
				f := newTransferJournalFixture(t, false)
				var j *backupTransferJournal
				if committed {
					j = f.decided(t)
				} else {
					j = f.prepare(t)
				}
				transferJournalTestWrite(t, filepath.Join(f.root, name), []byte("third party"), 0755)
				before := transferJournalTestSnapshot(t, f.base)
				writes := 0
				j.step = func(string) error { writes++; return nil }
				var err error
				if committed {
					err = recoverBackupTransferJournalsWithStep(context.Background(), f.root, f.config, j.step)
				} else {
					err = j.Commit(context.Background())
				}
				if err == nil || writes != 0 || !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
					t.Fatalf("third-party state was not rejected read-only: %v, writes=%d", err, writes)
				}
			})
		}
	}
}

func TestBackupTransferJournalTargetDrift(t *testing.T) {
	for _, mutation := range []string{"content", "missing", "same-content-new-directory", "extra", "symlink", "fifo"} {
		for _, phase := range []string{"before-decision", "after-decision", "before-DONE"} {
			t.Run(mutation+"-"+phase, func(t *testing.T) {
				f := newTransferJournalFixture(t, false)
				j := f.prepare(t)
				mutate := func() {
					switch mutation {
					case "content":
						transferJournalTestWrite(t, filepath.Join(f.target, "sub/payload"), []byte("changed backup bytes!"), 0640)
					case "missing", "same-content-new-directory", "symlink":
						if err := os.Rename(f.target, f.target+"-retained"); err != nil {
							t.Fatal(err)
						}
						if mutation == "symlink" {
							if err := os.Symlink(f.target+"-retained", f.target); err != nil {
								t.Fatal(err)
							}
						}
						if mutation == "same-content-new-directory" {
							if err := os.MkdirAll(filepath.Join(f.target, "sub"), 0750); err != nil {
								t.Fatal(err)
							}
							transferJournalTestWrite(t, filepath.Join(f.target, "sub/payload"), []byte("synthetic backup bytes"), 0640)
						}
					case "extra":
						transferJournalTestWrite(t, filepath.Join(f.target, "extra"), []byte("extra"), 0640)
					case "fifo":
						if err := syscall.Mkfifo(filepath.Join(f.target, "fifo"), 0600); err != nil {
							t.Fatal(err)
						}
					}
				}
				if phase == "before-decision" {
					mutate()
				} else {
					at := "publish:before"
					if phase == "before-DONE" {
						at = "sync-published:" + filepath.Base(f.config) + ".last-good:after"
					}
					j.step = func(step string) error {
						if step == at {
							mutate()
						}
						return nil
					}
				}
				err := j.Commit(context.Background())
				if err == nil || (phase != "before-decision" && !errors.Is(err, errBackupTransferCommitUncertain)) {
					t.Fatalf("target drift admitted: %v", err)
				}
				before := transferJournalTestSnapshot(t, f.base)
				err = f.recover()
				if phase != "before-decision" && err == nil {
					t.Fatal("committed target drift not blocked")
				}
				if !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
					t.Fatal("drift recovery modified files")
				}
			})
		}
	}
}

func TestBackupTransferJournalCancellation(t *testing.T) {
	f := newTransferJournalFixture(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := prepareBackupTransferJournal(ctx, f.root, f.config, "SYNTHETIC-DEVICE", f.after, []string{f.target}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	j := f.prepare(t)
	before := transferJournalTestSnapshot(t, f.base)
	if err := j.Commit(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := recoverBackupTransferJournals(ctx, f.root, f.config); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
		t.Fatal("canceled admission wrote files")
	}
	ctx, cancel = context.WithCancel(context.Background())
	j.step = func(step string) error {
		if step == "create:COMMIT:before" {
			cancel() // Decision attempt has begun; forward completion ignores this.
		}
		return nil
	}
	if err := j.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	f.check(t, true)
}

type transferJournalCancelAfterInspection struct {
	context.Context
	checks int
}

func (c *transferJournalCancelAfterInspection) Err() error {
	c.checks++
	if c.checks >= 3 {
		return context.Canceled
	}
	return nil
}

func TestBackupTransferJournalRecoveryCancellationAfterInspection(t *testing.T) {
	f := newTransferJournalFixture(t, false)
	f.decided(t)
	ctx := &transferJournalCancelAfterInspection{Context: context.Background()}
	if err := recoverBackupTransferJournals(ctx, f.root, f.config); err != nil {
		t.Fatal("durable decision was interrupted after inspection", err)
	}
	f.check(t, true)
	if err := f.recover(); err != nil {
		t.Fatal("completed recovery was not repeatable", err)
	}
}

func TestBackupTransferJournalMixedImagesAndInvalidDirectoryStayUncertain(t *testing.T) {
	f := newTransferJournalFixture(t, false)
	j := f.prepare(t)
	first := transferJournalOrder(f.config, "SYNTHETIC-DEVICE")[0]
	j.step = func(step string) error {
		if step == "rename:"+first+":after" {
			return transferJournalInjected
		}
		return nil
	}
	if err := j.Commit(context.Background()); !errors.Is(err, errBackupTransferCommitUncertain) {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(f.root, first)); err != nil || !bytes.Equal(data, f.after[first]) {
		t.Fatal("fixture did not reach mixed metadata", err)
	}
	if err := os.Mkdir(filepath.Join(f.root, "backup-transfers/v1/not-a-journal"), 0755); err != nil {
		t.Fatal(err)
	}
	before := transferJournalTestSnapshot(t, f.base)
	if err := f.recover(); !errors.Is(err, errBackupTransferCommitUncertain) {
		t.Fatal("scan failure lost uncertain commit classification", err)
	}
	if !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
		t.Fatal("invalid recovery changed files")
	}
}

func TestBackupTransferJournalInvalidInputs(t *testing.T) {
	for _, kind := range []string{"unknown", "traversal", "absolute-key", "alias-key", "bad-udid", "outside-config", "nested-config", "duplicate-target", "inside-config-target", "target-link", "ancestor-link", "metadata-link", "metadata-hardlink", "metadata-fifo", "oversized", "no-target", "no-replacement"} {
		t.Run(kind, func(t *testing.T) {
			f := newTransferJournalFixture(t, false)
			config, udid, targets := f.config, "SYNTHETIC-DEVICE", []string{f.target}
			switch kind {
			case "unknown":
				f.after["not-a-metadata-file"] = []byte("no")
			case "traversal":
				delete(f.after, "history-stores.json")
				f.after["../history-stores.json"] = []byte("no")
			case "absolute-key":
				delete(f.after, "history-stores.json")
				f.after[filepath.Join(f.root, "history-stores.json")] = []byte("no")
			case "alias-key":
				delete(f.after, "history-stores.json")
				f.after["./history-stores.json"] = []byte("no")
			case "bad-udid":
				udid = "../BAD"
			case "outside-config":
				config = filepath.Join(f.base, "elsewhere.json")
			case "nested-config":
				config = filepath.Join(f.root, "nested/config.json")
			case "duplicate-target":
				targets = append(targets, f.target)
			case "inside-config-target":
				targets = []string{filepath.Join(f.root, "backup-generations")}
			case "target-link":
				path := filepath.Join(f.base, "target-link")
				if err := os.Symlink(f.target, path); err != nil {
					t.Fatal(err)
				}
				targets = []string{path}
			case "ancestor-link":
				path := filepath.Join(f.base, "ancestor-link")
				if err := os.Symlink(f.base, path); err != nil {
					t.Fatal(err)
				}
				targets = []string{filepath.Join(path, "copied-backup")}
			case "metadata-link", "metadata-hardlink", "metadata-fifo":
				if err := os.Rename(f.config, f.config+".retained"); err != nil {
					t.Fatal(err)
				}
				var err error
				if kind == "metadata-link" {
					err = os.Symlink(f.config+".retained", f.config)
				} else if kind == "metadata-hardlink" {
					err = os.Link(f.config+".retained", f.config)
				} else {
					err = syscall.Mkfifo(f.config, 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
			case "oversized":
				f.after["history-stores.json"] = make([]byte, transferJournalMetadataLimit+1)
			case "no-target":
				targets = nil
			case "no-replacement":
				f.after = nil
			}
			before := transferJournalTestSnapshot(t, f.base)
			if _, err := prepareBackupTransferJournal(context.Background(), f.root, config, udid, f.after, targets); err == nil {
				t.Fatal("invalid input admitted")
			}
			if !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
				t.Fatal("invalid preparation changed files")
			}
		})
	}
}

func TestBackupTransferJournalMalformedRecovery(t *testing.T) {
	for _, kind := range []string{"bad-COMMIT", "bad-DONE", "DONE-other-plan", "plan-unknown", "plan-duplicate", "plan-traversal", "plan-identity", "plan-target-duplicate", "journal-link", "plan-link", "marker-hardlink", "marker-fifo", "unknown-log-name", "extra-file", "oversized-plan"} {
		t.Run(kind, func(t *testing.T) {
			f := newTransferJournalFixture(t, false)
			j := f.decided(t)
			dir := filepath.Join(f.root, "backup-transfers/v1", j.id)
			plan := filepath.Join(dir, "plan.json")
			data, err := os.ReadFile(plan)
			if err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "bad-COMMIT":
				transferJournalTestWrite(t, filepath.Join(dir, "COMMIT"), []byte("bad"), 0755)
			case "bad-DONE":
				transferJournalTestWrite(t, filepath.Join(dir, "DONE"), []byte("bad"), 0755)
			case "DONE-other-plan":
				transferJournalTestWrite(t, filepath.Join(dir, "DONE"), []byte("backup-transfer DONE v1 "+strings.Repeat("0", 64)+"\n"), 0755)
			case "plan-unknown":
				data = bytes.Replace(data, []byte(`"schema":1`), []byte(`"schema":1,"unknown":true`), 1)
			case "plan-duplicate":
				data = bytes.Replace(data, []byte(`"schema":1`), []byte(`"schema":1,"schema":1`), 1)
			case "plan-traversal":
				data = bytes.Replace(data, []byte(`"name":"history-stores.json"`), []byte(`"name":"../history-stores.json"`), 1)
			case "plan-identity":
				data = bytes.Replace(data, []byte(j.id), []byte(strings.Repeat("0", 32)), 1)
			case "plan-target-duplicate":
				root, err := transferJournalDirectory(f.root)
				if err != nil {
					t.Fatal(err)
				}
				d, err := transferJournalDirectory(dir)
				if err != nil {
					t.Fatal(err)
				}
				p, err := j.load(root, d)
				root.Close()
				d.Close()
				if err != nil {
					t.Fatal(err)
				}
				p.Targets = append(p.Targets, p.Targets[0])
				data, err = transferJournalMarshal(p)
				if err != nil {
					t.Fatal(err)
				}
			case "journal-link":
				retained := filepath.Join(f.base, "journal-retained")
				if err := os.Rename(dir, retained); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(retained, dir); err != nil {
					t.Fatal(err)
				}
			case "plan-link", "marker-hardlink", "marker-fifo":
				path := plan
				if kind != "plan-link" {
					path = filepath.Join(dir, "COMMIT")
				}
				retained := filepath.Join(f.base, "file-retained")
				if err := os.Rename(path, retained); err != nil {
					t.Fatal(err)
				}
				var err error
				if kind == "plan-link" {
					err = os.Symlink(retained, path)
				} else if kind == "marker-hardlink" {
					err = os.Link(retained, path)
				} else {
					err = syscall.Mkfifo(path, 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
			case "unknown-log-name":
				if err := os.Mkdir(filepath.Join(f.root, "backup-transfers/v1/not-a-journal"), 0755); err != nil {
					t.Fatal(err)
				}
			case "extra-file":
				transferJournalTestWrite(t, filepath.Join(dir, "extra"), []byte("unexpected"), 0755)
			case "oversized-plan":
				file, err := os.OpenFile(plan, os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				err = file.Truncate(transferJournalPlanLimit + 1)
				file.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			if strings.HasPrefix(kind, "plan-") && kind != "plan-link" {
				transferJournalTestWrite(t, plan, data, 0755)
				// Bind the mutated bytes to isolate strict plan parsing from hashing.
				j.hash = transferJournalHash(data)
				transferJournalTestWrite(t, filepath.Join(dir, "COMMIT"), j.marker("COMMIT"), 0755)
			}
			// Oversize is deliberately tested without copying the huge sparse file.
			var before map[string]string
			if kind != "oversized-plan" {
				before = transferJournalTestSnapshot(t, f.base)
			}
			writes := 0
			err = recoverBackupTransferJournalsWithStep(context.Background(), f.root, f.config, func(string) error { writes++; return nil })
			if !errors.Is(err, errBackupTransferCommitUncertain) || writes != 0 {
				t.Fatalf("malformed recovery lost uncertainty or wrote: %v, writes=%d", err, writes)
			}
			if before != nil && !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
				t.Fatal("malformed recovery changed files")
			}
			f.check(t, false)
		})
	}
}

func TestBackupTransferJournalMultiplePendingAndMissingDirectory(t *testing.T) {
	f := newTransferJournalFixture(t, false)
	missing := filepath.Join(f.base, "missing-configs")
	if err := recoverBackupTransferJournals(context.Background(), missing, filepath.Join(missing, "config.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recovery created root: %v", err)
	}
	before := transferJournalTestSnapshot(t, f.base)
	if err := f.recover(); err != nil || !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
		t.Fatalf("empty recovery not read-only: %v", err)
	}
	f.decided(t)
	f.decided(t)
	before = transferJournalTestSnapshot(t, f.base)
	writes := 0
	err := recoverBackupTransferJournalsWithStep(context.Background(), f.root, f.config, func(string) error { writes++; return nil })
	if !errors.Is(err, errBackupTransferCommitUncertain) || writes != 0 || !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
		t.Fatalf("multiple decisions guessed a replay order: %v, %d", err, writes)
	}
	f.check(t, false)
}

func TestBackupTransferJournalDoneSyncBoundaries(t *testing.T) {
	setup := func(t *testing.T) *transferJournalFixture {
		f := newTransferJournalFixture(t, false)
		j := f.prepare(t)
		j.step = func(step string) error {
			if step == "sync-file:DONE:before" {
				return transferJournalInjected
			}
			return nil
		}
		if err := j.Commit(context.Background()); !errors.Is(err, errBackupTransferCommitUncertain) {
			t.Fatalf("expected unsynced DONE: %v", err)
		}
		return f
	}
	baseline := setup(t)
	var trace []string
	if err := recoverBackupTransferJournalsWithStep(context.Background(), baseline.root, baseline.config, func(s string) error { trace = append(trace, s); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(trace) != 4 {
		t.Fatalf("DONE must resync only file and parent, got %v", trace)
	}
	for index, label := range trace {
		t.Run(label, func(t *testing.T) {
			f := setup(t)
			before := transferJournalTestSnapshot(t, f.base)
			count := 0
			err := recoverBackupTransferJournalsWithStep(context.Background(), f.root, f.config, func(s string) error {
				i := count
				count++
				if i == index {
					return transferJournalInjected
				}
				return nil
			})
			if !errors.Is(err, transferJournalInjected) || !errors.Is(err, errBackupTransferCommitUncertain) {
				t.Fatalf("lost DONE sync error: %v", err)
			}
			if !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
				t.Fatal("DONE resync reapplied metadata")
			}
			if err = f.recover(); err != nil {
				t.Fatal(err)
			}
			f.check(t, true)
		})
	}
}

func TestBackupTransferJournalExactAbsenceAndEmptyImages(t *testing.T) {
	for _, replaced := range []string{"main", "last-good"} {
		t.Run(replaced, func(t *testing.T) {
			f := newTransferJournalFixture(t, true)
			present := filepath.Base(f.config)
			if replaced == "last-good" {
				present += ".last-good"
			}
			f.before[present] = []byte{}
			transferJournalTestWrite(t, filepath.Join(f.root, present), nil, 0755)
			f.after["history-stores.json"] = []byte{}
			j := f.prepare(t)
			f.check(t, false)
			if err := j.Commit(context.Background()); err != nil {
				t.Fatal(err)
			}
			f.check(t, true)
		})
	}
	t.Run("absent-is-not-empty", func(t *testing.T) {
		f := newTransferJournalFixture(t, true)
		f.decided(t)
		transferJournalTestWrite(t, f.config, nil, 0755)
		before := transferJournalTestSnapshot(t, f.base)
		if err := f.recover(); err == nil || !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
			t.Fatalf("empty third image confused with absence: %v", err)
		}
	})
}

func TestBackupTransferJournalPlanIdentityAndMultipleTargets(t *testing.T) {
	f := newTransferJournalFixture(t, false)
	second := filepath.Join(f.base, "second-backup")
	if err := os.Mkdir(second, 0755); err != nil {
		t.Fatal(err)
	}
	transferJournalTestWrite(t, filepath.Join(second, "file"), []byte("second synthetic copy"), 0640)
	j, err := prepareBackupTransferJournal(context.Background(), f.root, f.config, "SYNTHETIC-DEVICE", f.after, []string{second, f.target})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.root, "backup-transfers/v1", j.id)
	root, err := transferJournalDirectory(f.root)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	d, err := transferJournalDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	p, err := j.load(root, d)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Targets) != 2 || p.Targets[0].Path != second || p.Targets[1].Path != f.target || p.Targets[0].Identity == p.Targets[1].Identity {
		t.Fatalf("target ordering/identities: %+v", p.Targets)
	}
	data, err := os.ReadFile(filepath.Join(dir, "plan.json"))
	if err != nil || bytes.Contains(data, []byte("second synthetic copy")) || bytes.Contains(data, []byte("synthetic backup bytes")) {
		t.Fatalf("plan embeds target file contents: %v", err)
	}
	// A valid but different plan cannot replace the plan originally prepared
	// by this in-memory handle, even before any decision marker exists.
	p.Replacements[0].After.Data = []byte("changed plan")
	data, err = transferJournalMarshal(p)
	if err != nil {
		t.Fatal(err)
	}
	transferJournalTestWrite(t, filepath.Join(dir, "plan.json"), data, 0755)
	before := transferJournalTestSnapshot(t, f.base)
	if err = j.Commit(context.Background()); err == nil || !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
		t.Fatalf("changed prepared plan was admitted: %v", err)
	}
	// A restart sees no COMMIT and leaves even a changed plan untouched.
	if err = f.recover(); err != nil || !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
		t.Fatalf("no-COMMIT plan was replayed: %v", err)
	}
}

func TestBackupTransferJournalRenameBoundaryDriftAndStickyUncertainty(t *testing.T) {
	t.Run("detached-decision-before-publish", func(t *testing.T) {
		f := newTransferJournalFixture(t, false)
		j := f.prepare(t)
		j.step = func(step string) error {
			if step == "publish:before" {
				if err := os.Rename(filepath.Join(f.root, "backup-transfers/v1", j.id), filepath.Join(f.base, "detached-journal-retained")); err != nil {
					t.Fatal(err)
				}
			}
			return nil
		}
		if err := j.Commit(context.Background()); !errors.Is(err, errBackupTransferCommitUncertain) {
			t.Fatalf("detached decision was published: %v", err)
		}
		f.check(t, false)
	})
	t.Run("third-image-at-rename", func(t *testing.T) {
		f := newTransferJournalFixture(t, false)
		j := f.prepare(t)
		name := "backup-generations/v1/SYNTHETIC-DEVICE.json"
		j.step = func(step string) error {
			if step == "rename:"+name+":before" {
				transferJournalTestWrite(t, filepath.Join(f.root, name), []byte("external writer"), 0755)
			}
			return nil
		}
		if err := j.Commit(context.Background()); !errors.Is(err, errBackupTransferCommitUncertain) {
			t.Fatalf("rename-boundary drift not blocked: %v", err)
		}
		data, err := os.ReadFile(filepath.Join(f.root, name))
		if err != nil || string(data) != "external writer" {
			t.Fatalf("third-party content overwritten: %q / %v", data, err)
		}
		before := transferJournalTestSnapshot(t, f.base)
		if err = f.recover(); err == nil || !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
			t.Fatalf("drift recovery wrote files: %v", err)
		}
	})
	t.Run("sticky-uncertainty", func(t *testing.T) {
		f := newTransferJournalFixture(t, false)
		j := f.prepare(t)
		j.step = func(step string) error {
			if step == "create:COMMIT:after" {
				return transferJournalInjected
			}
			return nil
		}
		if err := j.Commit(context.Background()); !errors.Is(err, errBackupTransferCommitUncertain) {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := j.Commit(ctx); !errors.Is(err, context.Canceled) || !errors.Is(err, errBackupTransferCommitUncertain) {
			t.Fatalf("retry forgot uncertain decision: %v", err)
		}
		if err := os.Rename(f.root, f.root+"-retained"); err != nil {
			t.Fatal(err)
		}
		if err := j.Commit(context.Background()); !errors.Is(err, os.ErrNotExist) || !errors.Is(err, errBackupTransferCommitUncertain) {
			t.Fatalf("retry lost root cause/uncertainty: %v", err)
		}
	})
}

func TestBackupTransferJournalBoundedExistingMetadata(t *testing.T) {
	f := newTransferJournalFixture(t, false)
	file, err := os.OpenFile(f.config, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	err = file.Truncate(transferJournalMetadataLimit + 1)
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = prepareBackupTransferJournal(context.Background(), f.root, f.config, "SYNTHETIC-DEVICE", f.after, []string{f.target}); err == nil {
		t.Fatal("unbounded existing metadata admitted")
	}
	if _, err = os.Lstat(filepath.Join(f.root, "backup-transfers")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oversized input caused journal writes: %v", err)
	}
}

func TestBackupTransferJournalPermissionsAndPinnedParent(t *testing.T) {
	t.Run("permissions", func(t *testing.T) {
		f := newTransferJournalFixture(t, false)
		paths := []string{f.root, f.target, filepath.Join(f.target, "sub"), filepath.Join(f.target, "sub/payload"), filepath.Join(f.root, "unrelated.bin"), filepath.Join(f.root, "backup-generations"), filepath.Join(f.root, "backup-generations/v1")}
		stats := map[string]syscall.Stat_t{}
		for _, path := range paths {
			var stat syscall.Stat_t
			if err := syscall.Stat(path, &stat); err != nil {
				t.Fatal(err)
			}
			stats[path] = stat
		}
		j := f.prepare(t)
		if err := j.Commit(context.Background()); err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			var stat syscall.Stat_t
			if err := syscall.Stat(path, &stat); err != nil {
				t.Fatal(err)
			}
			want := stats[path]
			if stat.Mode != want.Mode || stat.Uid != want.Uid || stat.Gid != want.Gid || stat.Ino != want.Ino {
				t.Fatalf("changed permissions/ownership/identity: %s", path)
			}
		}
		// A probe created with 0755 measures the existing umask without changing it.
		probe := filepath.Join(f.base, "umask-probe")
		transferJournalTestWrite(t, probe, nil, 0755)
		info, err := os.Stat(probe)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{f.config, f.config + ".last-good", filepath.Join(f.root, "history-stores.json"), filepath.Join(f.root, "backup-transfers"), filepath.Join(f.root, "backup-transfers/v1", j.id), filepath.Join(f.root, "backup-transfers/v1", j.id, "plan.json"), filepath.Join(f.root, "backup-transfers/v1", j.id, "COMMIT"), filepath.Join(f.root, "backup-transfers/v1", j.id, "DONE")} {
			got, err := os.Stat(path)
			if err != nil || got.Mode().Perm() != info.Mode().Perm() {
				t.Fatalf("new file/dir mode not 0755 & umask: %s: %v", path, err)
			}
		}
	})
	t.Run("pinned-parent-rename", func(t *testing.T) {
		f := newTransferJournalFixture(t, false)
		j := f.prepare(t)
		parent := filepath.Join(f.root, "backup-generations/v1")
		retained := filepath.Join(f.base, "detached-generation-parent")
		j.step = func(step string) error {
			if step == "rename:backup-generations/v1/SYNTHETIC-DEVICE.json:before" {
				if err := os.Rename(parent, retained); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(parent, 0750); err != nil {
					t.Fatal(err)
				}
				transferJournalTestWrite(t, filepath.Join(parent, "SYNTHETIC-DEVICE.json"), []byte("external replacement"), 0600)
			}
			return nil
		}
		if err := j.Commit(context.Background()); !errors.Is(err, errBackupTransferCommitUncertain) {
			t.Fatalf("parent replacement not blocked: %v", err)
		}
		data, err := os.ReadFile(filepath.Join(parent, "SYNTHETIC-DEVICE.json"))
		if err != nil || string(data) != "external replacement" {
			t.Fatalf("rename escaped pinned parent: %q, %v", data, err)
		}
		data, err = os.ReadFile(filepath.Join(retained, "SYNTHETIC-DEVICE.json"))
		if err != nil || !bytes.Equal(data, f.after["backup-generations/v1/SYNTHETIC-DEVICE.json"]) {
			t.Fatalf("real Renameat did not run in pinned parent: %q %v", data, err)
		}
		before := transferJournalTestSnapshot(t, f.base)
		if err = f.recover(); err == nil || !reflect.DeepEqual(before, transferJournalTestSnapshot(t, f.base)) {
			t.Fatalf("third-party parent recovery was not read-only: %v", err)
		}
	})
}
