package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"iphonebackup/internal/backupstore"
)

func newApplyFixture(t *testing.T) (registrationFixture, HistoryRegistrationApplyOptions) {
	t.Helper()
	f := newRegistrationFixture(t)
	cfg, err := os.ReadFile(filepath.Join(f.configs, "backup_configs.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(f.configs, "backup_configs.json.last-good"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	if err = PrepareHistoryRegistration(context.Background(), f.configs, f.store, f.work, f.check, f.output, f.plistutil); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(filepath.Dir(f.configs), "journal")
	if err = os.Mkdir(out, 0700); err != nil {
		t.Fatal(err)
	}
	service := filepath.Join(filepath.Dir(f.configs), "synthetic-offline-service")
	binary, err := os.ReadFile("/bin/sleep")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(service, binary, 0700); err != nil {
		t.Fatal(err)
	}
	return f, HistoryRegistrationApplyOptions{Configs: f.configs, Store: f.store, WorkID: f.work, Check: f.check, Candidate: f.output, Output: out, Plistutil: f.plistutil, ServiceBinary: service}
}

type applyInode struct{ Device, Inode uint64 }
type applyOriginal struct {
	Mode     fs.FileMode
	UID, GID uint32
	Links    uint64
	Content  string
}

func applyOriginals(t *testing.T, roots ...string) map[applyInode]applyOriginal {
	t.Helper()
	out := map[applyInode]applyOriginal{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			s := info.Sys().(*syscall.Stat_t)
			r := applyOriginal{Mode: info.Mode(), UID: s.Uid, GID: s.Gid, Links: s.Nlink}
			if info.Mode().IsRegular() {
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				r.Content = registrationSHA(data)
			} else if info.Mode()&os.ModeSymlink != 0 {
				r.Content, err = os.Readlink(path)
				if err != nil {
					return err
				}
			}
			// Directory link count legitimately changes when child dirs move.
			if info.IsDir() {
				r.Links = 0
			}
			out[applyInode{s.Dev, s.Ino}] = r
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func assertApplyPreserved(t *testing.T, before map[applyInode]applyOriginal, roots ...string) {
	t.Helper()
	after := applyOriginals(t, roots...)
	for inode, want := range before {
		if got, ok := after[inode]; !ok || got != want {
			t.Fatalf("original inode deleted/changed: %v want=%+v got=%+v exists=%v", inode, want, got, ok)
		}
	}
}

func applyJournal(t *testing.T, o HistoryRegistrationApplyOptions) []registrationJournalEntry {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(o.Output, "apply-"+o.WorkID+".jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var entries []registrationJournalEntry
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		var entry registrationJournalEntry
		if err = json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Sequence != len(entries)+1 || entry.Time.IsZero() {
			t.Fatal("invalid journal sequence/time")
		}
		entries = append(entries, entry)
	}
	if err = scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return entries
}

func assertApplyIncomplete(t *testing.T, o HistoryRegistrationApplyOptions, generationMustRemain bool) {
	t.Helper()
	for _, entry := range applyJournal(t, o) {
		if entry.State == "completed" {
			t.Fatal("failure wrote completed marker")
		}
	}
	if generationMustRemain {
		original, err := os.ReadFile(filepath.Join(o.Candidate, "generation.json.original"))
		if err != nil {
			t.Fatal(err)
		}
		current, err := os.ReadFile(filepath.Join(o.Configs, "backup-generations", "v1", filepath.Base(o.Store)+".json"))
		if err != nil || !bytes.Equal(original, current) {
			t.Fatalf("failure continued to generation: %v", err)
		}
	}
}

func TestApplyHistoryRegistrationEndToEnd(t *testing.T) {
	f, o := newApplyFixture(t)
	before := applyOriginals(t, f.configs, f.store)
	candidateBefore := registrationSnapshot(t, f.output)
	var expected backupstore.Point
	if _, _, err := readRegistrationJSON(filepath.Join(f.output, "descriptor.json"), &expected); err != nil {
		t.Fatal(err)
	}
	objectFile := filepath.Join(f.store, "work", f.work, f.udid, "aa", strings.Repeat("a", 40))
	payload, err := os.Stat(objectFile)
	if err != nil {
		t.Fatal(err)
	}
	if err = ApplyHistoryRegistration(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	assertApplyPreserved(t, before, f.configs, f.store)
	if !reflect.DeepEqual(candidateBefore, registrationSnapshot(t, f.output)) {
		t.Fatal("candidate modified")
	}
	moved, err := os.Stat(filepath.Join(f.store, "objects", f.work, f.udid, "aa", strings.Repeat("a", 40)))
	if err != nil || !os.SameFile(payload, moved) {
		t.Fatal("323GB container move did not preserve object inode", err)
	}
	main, err := os.ReadFile(filepath.Join(f.configs, "backup_configs.json"))
	if err != nil {
		t.Fatal(err)
	}
	last, err := os.ReadFile(filepath.Join(f.configs, "backup_configs.json.last-good"))
	if err != nil || !bytes.Equal(main, last) {
		t.Fatal("last-good is not exact new config", err)
	}
	var cfg backupConfigEnvelope
	if err = registrationDecode(main, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Configs) != 2 {
		t.Fatal("not exactly two devices")
	}
	for _, c := range cfg.Configs {
		if c.AutoBackupEnabled {
			t.Fatal("automatic backup enabled")
		}
	}
	var gen backupGenerations
	if _, _, err = readRegistrationJSON(filepath.Join(f.configs, "backup-generations", "v1", f.udid+".json"), &gen); err != nil || validateBackupGenerations(gen, f.udid) != nil {
		t.Fatal("invalid generation", err)
	}
	published := applyOriginals(t, f.configs, f.store)
	s, err := backupstore.Open(f.store, f.udid, strings.Repeat("a", 32))
	if err != nil {
		t.Fatal(err)
	}
	report, err := s.Recover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Recovered)+len(report.Uncommitted)+len(report.Unclaimed) != 0 {
		t.Fatalf("unexpected recovery work: %+v", report)
	}
	cat, err := s.ReadSnapshot()
	if err != nil || cat.Points[f.work] != expected || cat.Points[f.work].Bytes <= 0 {
		t.Fatalf("point/bytes mismatch: %+v %v", cat, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(published, applyOriginals(t, f.configs, f.store)) {
		t.Fatal("normal Open/Recover changed published files")
	}
	entries := applyJournal(t, o)
	if len(entries) == 0 || entries[len(entries)-1].State != "completed" {
		t.Fatal("no durable completion")
	}
	var done []string
	for _, e := range entries {
		if e.State == "done" {
			done = append(done, e.Step)
		}
	}
	want := []string{"publish-backup_configs.json", "publish-last-good", "move-work", "publish-descriptor.json", "publish-catalog.json", "publish-history-stores.json", "publish-summary.json", "retain-transaction", "publish-generation.json"}
	j := 0
	for _, step := range done {
		if j < len(want) && step == want[j] {
			j++
		}
	}
	if j != len(want) {
		t.Fatalf("publication order: %v", done)
	}
	if err = ApplyHistoryRegistration(context.Background(), o); err == nil {
		t.Fatal("completed apply silently resumed")
	}
	assertApplyPreserved(t, before, f.configs, f.store)
	if dir := os.Getenv("IPHONEBACKUP_PUBLISH_EVIDENCE"); dir != "" {
		if !filepath.IsAbs(dir) {
			t.Fatal("evidence directory must be absolute")
		}
		data, err := os.ReadFile(filepath.Join(o.Output, "apply-"+o.WorkID+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		if err = writeRegistrationFile(filepath.Join(dir, "synthetic-"+o.WorkID+".jsonl"), data, 0600); err != nil {
			t.Fatal(err)
		}
		proof := struct {
			Point                  backupstore.Point          `json:"point"`
			OriginalInodes         int                        `json:"original_inodes_preserved"`
			Recovery               backupstore.RecoveryReport `json:"recovery"`
			ConfigAndLastGoodEqual bool                       `json:"config_and_last_good_equal"`
			BothAutoDisabled       bool                       `json:"both_auto_disabled"`
		}{expected, len(before), report, true, true}
		data, err = json.MarshalIndent(proof, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err = writeRegistrationFile(filepath.Join(dir, "synthetic-"+o.WorkID+".json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("real store published and recovered; point=%s bytes=%d journal_entries=%d; all original inode/content/owner/mode preserved", expected.ID, expected.Bytes, len(entries))
}

func mutateApplyCandidate(t *testing.T, o HistoryRegistrationApplyOptions, name string, modify func([]byte) []byte) {
	t.Helper()
	path := filepath.Join(o.Candidate, name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = modify(data)
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var plan historyRegistrationPlan
	if _, _, err = readRegistrationJSON(filepath.Join(o.Candidate, "plan.json"), &plan); err != nil {
		t.Fatal(err)
	}
	for i := range plan.Files {
		if plan.Files[i].Name == name {
			plan.Files[i].AfterSHA256 = registrationSHA(data)
		}
	}
	writeRegistrationTestJSON(t, filepath.Join(o.Candidate, "plan.json"), plan)
}

func TestApplyHistoryRegistrationRejectsPreflight(t *testing.T) {
	cases := []string{"candidate-hash", "candidate-extra-field", "candidate-duplicate-field", "candidate-case-field", "candidate-cross-reference", "candidate-config-other-field", "candidate-bytes", "candidate-extra-file", "plan-duplicate-entry", "plan-extra-field", "plan-duplicate-field", "plan-extra-entry", "plan-escape", "plan-wrong-job", "plan-wrong-udid", "plan-before-hash", "plan-mode", "check-failed", "last-good-drift", "source-config-drift", "manifest-drift", "payload-size-drift", "candidate-symlink", "ancestor-symlink", "metadata-symlink", "candidate-hardlink", "source-hardlink", "payload-hardlink", "payload-symlink", "source-fifo", "destination-object", "destination-descriptor", "store-lock", "work-lock", "prior-journal", "prior-scene", "missing-path"}
	for _, kind := range cases {
		t.Run(kind, func(t *testing.T) {
			f, o := newApplyFixture(t)
			planPath := filepath.Join(f.output, "plan.json")
			var plan historyRegistrationPlan
			if _, _, err := readRegistrationJSON(planPath, &plan); err != nil {
				t.Fatal(err)
			}
			work := filepath.Join(f.store, "work", f.work)
			candidate := filepath.Join(f.output, "descriptor.json")
			config := filepath.Join(f.configs, "backup_configs.json")
			switch kind {
			case "candidate-hash":
				if err := os.WriteFile(candidate, []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
			case "candidate-extra-field":
				mutateApplyCandidate(t, o, "descriptor.json", func(b []byte) []byte { return append([]byte(`{"extra":1,`), b[1:]...) })
			case "candidate-duplicate-field":
				mutateApplyCandidate(t, o, "descriptor.json", func(b []byte) []byte { return append([]byte(`{"id":"bad",`), b[1:]...) })
			case "candidate-case-field":
				mutateApplyCandidate(t, o, "descriptor.json", func(b []byte) []byte { return bytes.Replace(b, []byte(`"id":`), []byte(`"ID":`), 1) })
			case "candidate-cross-reference":
				mutateApplyCandidate(t, o, "catalog.json", func(b []byte) []byte { return bytes.ReplaceAll(b, []byte(f.work), []byte(strings.Repeat("d", 32))) })
			case "candidate-config-other-field":
				mutateApplyCandidate(t, o, "backup_configs.json", func(b []byte) []byte { return bytes.ReplaceAll(b, []byte(`"count":3`), []byte(`"count":4`)) })
			case "candidate-bytes":
				mutateApplyCandidate(t, o, "descriptor.json", func(b []byte) []byte {
					var p backupstore.Point
					if err := json.Unmarshal(b, &p); err != nil {
						t.Fatal(err)
					}
					p.Bytes++
					data, _ := json.Marshal(p)
					return data
				})
				mutateApplyCandidate(t, o, "catalog.json", func(b []byte) []byte {
					var c backupstore.Catalog
					if err := json.Unmarshal(b, &c); err != nil {
						t.Fatal(err)
					}
					p := c.Points[f.work]
					p.Bytes++
					c.Points[f.work] = p
					data, _ := json.Marshal(c)
					return data
				})
			case "candidate-extra-file":
				historyInspectTestWrite(t, filepath.Join(f.output, "extra"), "x", 0600)
			case "plan-duplicate-entry":
				plan.Files[1] = plan.Files[0]
				writeRegistrationTestJSON(t, planPath, plan)
			case "plan-extra-field", "plan-duplicate-field":
				b, err := os.ReadFile(planPath)
				if err != nil {
					t.Fatal(err)
				}
				field := `{"extra":1,`
				if kind == "plan-duplicate-field" {
					field = `{"schema":1,`
				}
				if err = os.WriteFile(planPath, append([]byte(field), b[1:]...), 0600); err != nil {
					t.Fatal(err)
				}
			case "plan-extra-entry":
				plan.Files = append(plan.Files, plan.Files[0])
				writeRegistrationTestJSON(t, planPath, plan)
			case "plan-escape":
				plan.Files[2].Source = filepath.Join(filepath.Dir(f.store), "outside.json")
				writeRegistrationTestJSON(t, planPath, plan)
			case "plan-wrong-job":
				plan.JobID = "bkp-other"
				writeRegistrationTestJSON(t, planPath, plan)
			case "plan-wrong-udid":
				plan.UDID = "OTHER"
				writeRegistrationTestJSON(t, planPath, plan)
			case "plan-before-hash":
				plan.Files[0].BeforeSHA256 = strings.Repeat("0", 64)
				writeRegistrationTestJSON(t, planPath, plan)
			case "plan-mode":
				plan.Files[0].Mode = 0644
				writeRegistrationTestJSON(t, planPath, plan)
			case "check-failed":
				var c historyInspectionResult
				if _, _, err := readRegistrationJSON(f.check, &c); err != nil {
					t.Fatal(err)
				}
				c.Integrity = "failed"
				writeRegistrationTestJSON(t, f.check, c)
			case "last-good-drift":
				historyInspectTestWrite(t, config+".last-good", "{}", 0600)
			case "source-config-drift":
				historyInspectTestWrite(t, config, "{}", 0600)
			case "manifest-drift":
				historyInspectTestWrite(t, filepath.Join(work, f.udid, "Manifest.plist"), `<plist><dict><key>IsEncrypted</key><true/></dict></plist>`, 0600)
			case "payload-size-drift":
				historyInspectTestWrite(t, filepath.Join(work, f.udid, "aa", strings.Repeat("a", 40)), "changed-length", 0600)
			case "candidate-symlink", "metadata-symlink":
				path := candidate
				if kind == "metadata-symlink" {
					path = config
				}
				if err := os.Rename(path, path+".moved"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(path+".moved", path); err != nil {
					t.Fatal(err)
				}
			case "ancestor-symlink":
				if err := os.Rename(f.configs, f.configs+".moved"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(f.configs+".moved", f.configs); err != nil {
					t.Fatal(err)
				}
			case "candidate-hardlink", "source-hardlink", "payload-hardlink":
				path := candidate
				if kind == "source-hardlink" {
					path = config
				}
				if kind == "payload-hardlink" {
					path = filepath.Join(work, f.udid, "aa", strings.Repeat("a", 40))
				}
				if err := os.Link(path, filepath.Join(filepath.Dir(f.configs), "hardlink")); err != nil {
					t.Fatal(err)
				}
			case "payload-symlink":
				if err := os.Symlink(config, filepath.Join(work, f.udid, "linked")); err != nil {
					t.Fatal(err)
				}
			case "source-fifo":
				if err := syscall.Mkfifo(filepath.Join(work, f.udid, "pipe"), 0600); err != nil {
					t.Fatal(err)
				}
			case "destination-object":
				if err := os.Mkdir(filepath.Join(f.store, "objects", f.work), 0700); err != nil {
					t.Fatal(err)
				}
			case "destination-descriptor":
				historyInspectTestWrite(t, filepath.Join(f.store, "descriptors", f.work+".json"), "existing", 0600)
			case "store-lock":
				s, err := backupstore.Open(f.store, f.udid, strings.Repeat("a", 32))
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
			case "work-lock":
				lock, err := os.Open(work)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
				if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
					t.Fatal(err)
				}
			case "prior-journal":
				historyInspectTestWrite(t, filepath.Join(o.Output, "apply-"+o.WorkID+".jsonl"), "", 0600)
			case "prior-scene":
				historyInspectTestWrite(t, filepath.Join(f.store, ".history-publish-"+f.work+"-prior"), "retained", 0600)
			case "missing-path":
				o.ServiceBinary = ""
			}
			roots := []string{f.configs, f.store, f.output}
			if kind == "ancestor-symlink" {
				roots = append(roots, f.configs+".moved")
			}
			before := applyOriginals(t, roots...)
			if err := ApplyHistoryRegistration(context.Background(), o); err == nil {
				t.Fatal("unsafe preflight accepted")
			}
			assertApplyPreserved(t, before, roots...)
			assertApplyIncomplete(t, o, true)
		})
	}
}

func TestApplyHistoryRegistrationEveryStageFailure(t *testing.T) {
	_, success := newApplyFixture(t)
	var stages []string
	if err := applyHistoryRegistration(context.Background(), success, registrationApplyOps{step: func(name string) error { stages = append(stages, name); return nil }}); err != nil {
		t.Fatal(err)
	}
	for _, stage := range stages {
		t.Run(stage, func(t *testing.T) {
			f, o := newApplyFixture(t)
			before := applyOriginals(t, f.configs, f.store)
			injected := errors.New("synthetic stage interruption")
			hit := false
			err := applyHistoryRegistration(context.Background(), o, registrationApplyOps{step: func(name string) error {
				if name == stage {
					hit = true
					return injected
				}
				return nil
			}})
			if !hit || !errors.Is(err, injected) {
				t.Fatalf("fault not exercised: %v hit=%v", err, hit)
			}
			assertApplyPreserved(t, before, f.configs, f.store)
			beforeGeneration := !strings.HasPrefix(stage, "retain-generation.json") && !strings.HasPrefix(stage, "publish-generation.json") && !strings.HasPrefix(stage, "verify-final")
			assertApplyIncomplete(t, o, beforeGeneration)
			if err := ApplyHistoryRegistration(context.Background(), o); err == nil {
				t.Fatal("partial attempt resumed")
			}
			assertApplyPreserved(t, before, f.configs, f.store)
		})
	}
	t.Logf("injected before/after interruptions at %d checkpoints", len(stages))
}

func TestApplyHistoryRegistrationRenameUncertain(t *testing.T) {
	for _, kind := range []string{"unsupported", "retain-config", "work", "catalog", "transaction", "generation-original", "generation-publish"} {
		t.Run(kind, func(t *testing.T) {
			f, o := newApplyFixture(t)
			before := applyOriginals(t, f.configs, f.store)
			hit := false
			err := applyHistoryRegistration(context.Background(), o, registrationApplyOps{rename: func(from, to string) error {
				match := kind == "unsupported" || kind == "retain-config" && from == filepath.Join(f.configs, "backup_configs.json") || kind == "work" && from == filepath.Join(f.store, "work", f.work) || kind == "catalog" && to == filepath.Join(f.store, "catalog.json") || kind == "transaction" && from == filepath.Join(f.store, "transactions", f.work+".json") || kind == "generation-original" && from == filepath.Join(f.configs, "backup-generations", "v1", f.udid+".json") || kind == "generation-publish" && to == filepath.Join(f.configs, "backup-generations", "v1", f.udid+".json")
				if match {
					hit = true
					if kind == "unsupported" {
						return syscall.ENOSYS
					}
					if err := registrationRenameNoReplace(from, to); err != nil {
						return err
					}
					return syscall.EIO
				}
				if hit {
					t.Fatal("continued rename after uncertain outcome")
				}
				return registrationRenameNoReplace(from, to)
			}})
			if !hit || err == nil {
				t.Fatalf("missing injected rename failure: %v", err)
			}
			assertApplyPreserved(t, before, f.configs, f.store)
			assertApplyIncomplete(t, o, kind != "generation-original" && kind != "generation-publish")
		})
	}
}

func TestApplyHistoryRegistrationEveryFsyncFailure(t *testing.T) {
	_, success := newApplyFixture(t)
	count := 0
	if err := applyHistoryRegistration(context.Background(), success, registrationApplyOps{sync: func(f *os.File) error { count++; return f.Sync() }}); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= count; n++ {
		t.Run(fmt.Sprintf("sync-%03d", n), func(t *testing.T) {
			f, o := newApplyFixture(t)
			before := applyOriginals(t, f.configs, f.store)
			calls := 0
			failed := false
			generationPublished := false
			err := applyHistoryRegistration(context.Background(), o, registrationApplyOps{
				sync: func(file *os.File) error {
					calls++
					if calls == n {
						failed = true
						return syscall.EIO
					}
					return file.Sync()
				},
				rename: func(from, to string) error {
					if failed {
						t.Fatal("rename continued after fsync failure")
					}
					if to == filepath.Join(f.configs, "backup-generations", "v1", f.udid+".json") {
						generationPublished = true
					}
					return registrationRenameNoReplace(from, to)
				},
			})
			if !failed || !errors.Is(err, syscall.EIO) {
				t.Fatalf("fsync fault not exercised: %v", err)
			}
			assertApplyPreserved(t, before, f.configs, f.store)
			// A failure syncing the completion record can leave that final line in
			// the page cache. It is not a successful API return, and cannot be erased.
			if n < count {
				assertApplyIncomplete(t, o, false)
			}
			if !generationPublished {
				current, readErr := os.ReadFile(filepath.Join(f.configs, "backup-generations", "v1", f.udid+".json"))
				if readErr == nil {
					var gen backupGenerations
					if json.Unmarshal(current, &gen) == nil && validateBackupGenerations(gen, f.udid) == nil {
						t.Fatal("generation gate released after failed sync")
					}
				}
			}
		})
	}
	t.Logf("injected failure at all %d publisher/journal file and directory fsync calls", count)
}

func TestApplyHistoryRegistrationHoldsLocksThroughRename(t *testing.T) {
	f, o := newApplyFixture(t)
	checked := false
	err := applyHistoryRegistration(context.Background(), o, registrationApplyOps{rename: func(from, to string) error {
		if from == filepath.Join(f.store, "work", f.work) {
			checked = true
			s, err := backupstore.Open(f.store, f.udid, strings.Repeat("a", 32))
			if s != nil {
				s.Close()
			}
			if !errors.Is(err, backupstore.ErrBusy) {
				t.Fatalf("store lock not held: %v", err)
			}
			lock, err := os.Open(from)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
				t.Fatal("work lock not held")
			}
		}
		if err := registrationRenameNoReplace(from, to); err != nil {
			return err
		}
		if from == filepath.Join(f.store, "work", f.work) {
			moved, err := os.Open(to)
			if err != nil {
				t.Fatal(err)
			}
			defer moved.Close()
			if err = syscall.Flock(int(moved.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err == nil {
				t.Fatal("renamed work inode lost its exclusive lock")
			}
		}
		return nil
	}})
	if err != nil || !checked {
		t.Fatalf("locked apply: %v checked=%v", err, checked)
	}
}

func TestRegistrationRenameNoReplace(t *testing.T) {
	base := t.TempDir()
	a, b := filepath.Join(base, "from"), filepath.Join(base, "to")
	historyInspectTestWrite(t, a, "original", 0600)
	historyInspectTestWrite(t, b, "existing", 0600)
	before := applyOriginals(t, base)
	if err := registrationRenameNoReplace(a, b); !errors.Is(err, syscall.EEXIST) {
		t.Fatalf("did not use RENAME_NOREPLACE: %v", err)
	}
	assertApplyPreserved(t, before, base)
	if err := registrationRenameNoReplace(a, filepath.Join(base, "new")); err != nil {
		t.Fatal(err)
	}
	assertApplyPreserved(t, before, base)
}

func TestApplyHistoryRegistrationLateDrift(t *testing.T) {
	for _, kind := range []string{"candidate", "check", "manifest", "destination"} {
		t.Run(kind, func(t *testing.T) {
			f, o := newApplyFixture(t)
			before := applyOriginals(t, f.configs, f.store)
			hit := false
			err := applyHistoryRegistration(context.Background(), o, registrationApplyOps{step: func(name string) error {
				if name != "stage-last-good.after" {
					return nil
				}
				hit = true
				switch kind {
				case "candidate":
					return os.WriteFile(filepath.Join(f.output, "summary.json"), []byte("{}"), 0600)
				case "check":
					return os.WriteFile(f.check, []byte("{}"), 0600)
				case "manifest":
					path := filepath.Join(f.store, "work", f.work, f.udid, "Manifest.plist")
					// Intentionally modify the synthetic source, then snapshot it so
					// preservation assertions concern publisher changes only.
					if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
						return err
					}
					before = applyOriginals(t, f.configs, f.store)
				case "destination":
					return os.WriteFile(filepath.Join(f.store, "descriptors", f.work+".json"), []byte("existing destination"), 0600)
				}
				return nil
			}})
			if !hit || err == nil {
				t.Fatalf("late drift not rejected: %v", err)
			}
			assertApplyPreserved(t, before, f.configs, f.store)
			assertApplyIncomplete(t, o, true)
		})
	}
}

func TestApplyHistoryRegistrationPreservesModesUnderUmask(t *testing.T) {
	f, o := newApplyFixture(t)
	var plan historyRegistrationPlan
	planPath := filepath.Join(f.output, "plan.json")
	if _, _, err := readRegistrationJSON(planPath, &plan); err != nil {
		t.Fatal(err)
	}
	for n := range plan.Files {
		if plan.Files[n].Name == "backup_configs.json" {
			plan.Files[n].Mode = 0640
		}
	}
	writeRegistrationTestJSON(t, planPath, plan)
	for _, path := range []string{filepath.Join(f.configs, "backup_configs.json"), filepath.Join(f.output, "backup_configs.json"), filepath.Join(f.output, "backup_configs.json.original")} {
		if err := os.Chmod(path, 0640); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(f.configs, "backup_configs.json.last-good"), 0644); err != nil {
		t.Fatal(err)
	}
	before := applyOriginals(t, f.configs, f.store)
	old := syscall.Umask(0077)
	defer syscall.Umask(old)
	if err := ApplyHistoryRegistration(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	assertApplyPreserved(t, before, f.configs, f.store)
	for path, want := range map[string]os.FileMode{"backup_configs.json": 0640, "backup_configs.json.last-good": 0644} {
		info, err := os.Stat(filepath.Join(f.configs, path))
		if err != nil || info.Mode().Perm() != want {
			t.Fatalf("original mode not retained for %s: %v", path, err)
		}
	}
}

func TestApplyHistoryRegistrationCLI(t *testing.T) {
	binary := os.Getenv("IPHONEBACKUP_PUBLISH_CLI")
	if binary == "" {
		t.Skip("set IPHONEBACKUP_PUBLISH_CLI to the Windows-cross-compiled Linux publisher")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("CLI must be absolute")
	}
	for _, args := range [][]string{{"-mode", "apply"}, {"-mode", "invalid"}, {"-mode", "prepare", "-candidate", "/unused"}} {
		cmd := exec.Command(binary, args...)
		if err := cmd.Run(); err == nil {
			t.Fatal("invalid CLI arguments accepted")
		} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 2 {
			t.Fatalf("CLI argument failure: %v", err)
		}
	}
	f := newRegistrationFixture(t)
	before := applyOriginals(t, f.configs, f.store)
	args := []string{"-configs", f.configs, "-store", f.store, "-work", f.work, "-check", f.check, "-output", f.output, "-plistutil", f.plistutil}
	if out, err := exec.Command(binary, args...).CombinedOutput(); err != nil {
		t.Fatalf("default prepare: %s %v", out, err)
	}
	assertApplyPreserved(t, before, f.configs, f.store)
	cfg, err := os.ReadFile(filepath.Join(f.configs, "backup_configs.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(f.configs, "backup_configs.json.last-good"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	service := filepath.Join(filepath.Dir(f.configs), "synthetic-cli-service")
	data, err := os.ReadFile("/bin/sleep")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(service, data, 0700); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(filepath.Dir(f.configs), "journal")
	if err = os.Mkdir(output, 0700); err != nil {
		t.Fatal(err)
	}
	args = []string{"-mode", "apply", "-configs", f.configs, "-store", f.store, "-work", f.work, "-check", f.check, "-candidate", f.output, "-output", output, "-plistutil", f.plistutil, "-service-binary", service}
	if out, err := exec.Command(binary, args...).CombinedOutput(); err != nil {
		t.Fatalf("CLI apply: %s %v", out, err)
	}
	assertApplyPreserved(t, before, f.configs, f.store)
	if err := exec.Command(binary, args...).Run(); err == nil {
		t.Fatal("CLI resumed completed scene")
	}
	o := HistoryRegistrationApplyOptions{Output: output, WorkID: f.work}
	entries := applyJournal(t, o)
	if len(entries) == 0 || entries[len(entries)-1].State != "completed" {
		t.Fatal("CLI omitted completion")
	}
}

func TestRegistrationProcessStopped(t *testing.T) {
	dir := t.TempDir()
	service := filepath.Join(dir, "synthetic-offline-service")
	for _, name := range []string{service, filepath.Join(dir, "unrelated")} {
		if err := os.WriteFile(name, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(service)
	if err != nil {
		t.Fatal(err)
	}
	other, err := os.Stat(filepath.Join(dir, "unrelated"))
	if err != nil {
		t.Fatal(err)
	}
	const sameUID = "Uid:\t1000\t1000\t1000\t1000\n"
	const otherUID = "Uid:\t0\t0\t0\t0\n"
	type processCase struct {
		name, args, comm, status, exe string
		readErrors                    map[string]error
		linkErr, statErr, want        error
		sameInode, emptyArgs          bool
	}
	cases := []processCase{
		{name: "same-user-unrelated-readable", status: sameUID},
		{name: "other-user-unrelated-readable"},
		{name: "same-user-inode", status: sameUID, sameInode: true, want: backupstore.ErrBusy},
		{name: "other-user-visible-inode", sameInode: true, want: backupstore.ErrBusy},
		{name: "same-user-exe-name", status: sameUID, exe: "/tools/idevicebackup2", want: backupstore.ErrBusy},
		{name: "other-user-exe-name-before-stat", exe: "/tools/history-worker (deleted)", statErr: syscall.EACCES, want: backupstore.ErrBusy},
		{name: "same-user-cmdline-unreadable", status: sameUID, readErrors: map[string]error{"cmdline": syscall.EACCES}, want: syscall.EACCES},
		{name: "other-user-cmdline-unreadable", readErrors: map[string]error{"cmdline": syscall.EACCES}, linkErr: syscall.EACCES, want: syscall.EACCES},
		{name: "other-user-comm-unreadable", readErrors: map[string]error{"comm": syscall.EPERM}, linkErr: syscall.EACCES, want: syscall.EPERM},
		{name: "empty-cmdline-comm-unreadable", emptyArgs: true, readErrors: map[string]error{"comm": syscall.EACCES}, want: syscall.EACCES},
		{name: "empty-cmdline-blocked-comm", emptyArgs: true, comm: "idevicebackup2\n", want: backupstore.ErrBusy},
		{name: "empty-cmdline-unrelated", emptyArgs: true, linkErr: syscall.EIO},
		{name: "cmdline-disappeared", readErrors: map[string]error{"cmdline": syscall.ENOENT}, want: syscall.ENOENT},
		{name: "comm-disappeared", readErrors: map[string]error{"comm": syscall.ENOENT}, want: syscall.ENOENT},
		{name: "readlink-disappeared", linkErr: syscall.ENOENT, want: syscall.ENOENT},
		{name: "stat-disappeared", statErr: syscall.ENOENT, want: syscall.ENOENT},
		{name: "readlink-io-error", linkErr: syscall.EIO, want: syscall.EIO},
		{name: "stat-io-error", statErr: syscall.EIO, want: syscall.EIO},
		{name: "cmdline-io-error", readErrors: map[string]error{"cmdline": syscall.EIO}, want: syscall.EIO},
		{name: "comm-io-error", readErrors: map[string]error{"comm": syscall.EIO}, want: syscall.EIO},
		{name: "status-unreadable", linkErr: syscall.EACCES, readErrors: map[string]error{"status": syscall.EACCES}, want: syscall.EACCES},
		{name: "status-disappeared", linkErr: syscall.EACCES, readErrors: map[string]error{"status": syscall.ENOENT}, want: syscall.ENOENT},
		{name: "status-uid-missing", linkErr: syscall.EACCES, status: "Name:\tunrelated\n", want: backupstore.ErrInvalid},
		{name: "status-uid-incomplete", linkErr: syscall.EACCES, status: "Uid:\t0\t0\t0\n", want: backupstore.ErrInvalid},
		{name: "status-uid-invalid", linkErr: syscall.EACCES, status: "Uid:\t0\t0\tinvalid\t0\n", want: strconv.ErrSyntax},
	}
	for _, field := range []int{0, 1, 2, 3} {
		ids := []string{"0", "0", "0", "0"}
		ids[field] = "1000"
		cases = append(cases, processCase{name: fmt.Sprintf("same-user-uid-field-%d", field), status: "Uid:\t" + strings.Join(ids, "\t") + "\n", linkErr: syscall.EACCES, want: syscall.EACCES})
	}
	for _, user := range []struct{ name, status string }{{"same-user", sameUID}, {"other-user", otherUID}} {
		for _, permission := range []syscall.Errno{syscall.EACCES, syscall.EPERM} {
			for _, stage := range []string{"readlink", "stat"} {
				tc := processCase{name: fmt.Sprintf("%s-%s-%d", user.name, stage, permission), status: user.status}
				wrapped := &os.PathError{Op: stage, Path: "/proc/123/exe", Err: permission}
				if stage == "readlink" {
					tc.linkErr = wrapped
				} else {
					tc.statErr = wrapped
				}
				if user.status == sameUID {
					tc.want = permission
				}
				cases = append(cases, tc)
			}
		}
		for _, name := range []string{filepath.Base(service), "iphonebackup", "idevicebackup", "idevicebackup2", "idevicerestore", "backup", "restore", "history-synthetic"} {
			cases = append(cases,
				processCase{name: user.name + "-argv-" + name, status: user.status, args: "/bin/wrapper\x00/tools/" + name + "\x00", linkErr: syscall.EACCES, want: backupstore.ErrBusy},
				processCase{name: user.name + "-comm-" + name, status: user.status, comm: name + "\n", linkErr: syscall.EACCES, want: backupstore.ErrBusy})
		}
		cases = append(cases, processCase{name: user.name + "-comm-truncated-service", status: user.status, comm: filepath.Base(service)[:15] + "\n", linkErr: syscall.EACCES, want: backupstore.ErrBusy})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"cmdline": "/usr/sbin/usbmuxd-private\x00--foreground\x00", "comm": "usbmuxd-private\n", "status": otherUID}
			for name, value := range map[string]string{"cmdline": tc.args, "comm": tc.comm, "status": tc.status} {
				if value != "" {
					files[name] = value
				}
			}
			if tc.emptyArgs {
				files["cmdline"] = ""
			}
			exe := tc.exe
			if exe == "" {
				exe = "/usr/sbin/usbmuxd-private"
			}
			proc := registrationProcessFiles{
				readFile: func(path string) ([]byte, error) {
					name := filepath.Base(path)
					return []byte(files[name]), tc.readErrors[name]
				},
				readlink: func(string) (string, error) { return exe, tc.linkErr },
				stat: func(string) (os.FileInfo, error) {
					if tc.sameInode {
						return info, tc.statErr
					}
					return other, tc.statErr
				},
			}
			if err := registrationProcessStopped("/proc/123", service, info, 1000, proc); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestRegistrationSSHSessionAncestor(t *testing.T) {
	parent := os.Getppid()
	if parent <= 1 {
		t.Fatal("ancestor tests require a parent PID greater than 1")
	}
	procBase := func(pid int) string { return filepath.Join("/proc", strconv.Itoa(pid)) }
	statusPath := func(pid int) string { return filepath.Join(procBase(pid), "status") }
	status := func(pid int) string {
		return fmt.Sprintf("Name:\twrapper\nPPid:\t%d\nUid:\t1000\t1000\t1000\t1000\n", pid)
	}
	type ancestorCase struct {
		name, base, comm, args string
		files                  map[string]string
		readErr, wantErr       error
		want                   bool
		reads                  int
	}
	cases := []ancestorCase{
		{name: "direct-parent", want: true},
		{name: "argv-without-nul", args: "sshd: synthetic@notty", want: true},
		{name: "multi-level-ancestor", base: procBase(parent + 3), files: map[string]string{statusPath(parent): status(parent + 1), statusPath(parent + 1): status(parent + 2), statusPath(parent + 2): status(parent + 3)}, want: true, reads: 3},
		{name: "not-an-ancestor", base: procBase(parent + 9), files: map[string]string{statusPath(parent): status(parent + 1), statusPath(parent + 1): status(1)}, reads: 2},
		{name: "current-process-not-ancestor", base: procBase(os.Getpid()), files: map[string]string{statusPath(parent): status(1)}, reads: 1},
		{name: "init-not-session-ancestor", base: procBase(1), files: map[string]string{statusPath(parent): status(1)}, reads: 1},
		{name: "comm-mismatch", comm: "sshd-session"},
		{name: "comm-case-mismatch", comm: "SSHD"},
		{name: "argv-prefix-mismatch", args: "other: synthetic@notty\x00"},
		{name: "argv-missing-prefix-space", args: "sshd:synthetic@notty\x00"},
		{name: "argv-suffix-mismatch", args: "sshd: synthetic@pts/0\x00"},
		{name: "argv-suffix-extra-text", args: "sshd: synthetic@notty extra\x00"},
		{name: "argv-empty", args: "\x00"},
		{name: "argv-multiple", args: "sshd: synthetic@notty\x00--foreground\x00"},
		{name: "argv-multiple-notty-suffix", args: "sshd: synthetic@notty\x00second@notty\x00"},
		{name: "invalid-target-pid", base: "/proc/not-a-pid", wantErr: strconv.ErrSyntax},
		{name: "missing-ppid", base: procBase(parent + 9), files: map[string]string{statusPath(parent): "Name:\twrapper\n"}, wantErr: backupstore.ErrInvalid, reads: 1},
		{name: "negative-ppid", base: procBase(parent + 9), files: map[string]string{statusPath(parent): "PPid:\t-1\n"}, wantErr: backupstore.ErrInvalid, reads: 1},
		{name: "empty-ppid", base: procBase(parent + 9), files: map[string]string{statusPath(parent): "PPid:\t\n"}, wantErr: strconv.ErrSyntax, reads: 1},
		{name: "nonnumeric-ppid", base: procBase(parent + 9), files: map[string]string{statusPath(parent): "PPid:\tinvalid\n"}, wantErr: strconv.ErrSyntax, reads: 1},
		{name: "multiple-ppid-values", base: procBase(parent + 9), files: map[string]string{statusPath(parent): "PPid:\t2 3\n"}, wantErr: strconv.ErrSyntax, reads: 1},
		{name: "overflow-ppid", base: procBase(parent + 9), files: map[string]string{statusPath(parent): "PPid:\t999999999999999999999999999999\n"}, wantErr: strconv.ErrRange, reads: 1},
		{name: "zero-ppid-terminates", base: procBase(parent + 9), files: map[string]string{statusPath(parent): status(0)}, reads: 1},
		{name: "self-cycle", base: procBase(parent + 9), files: map[string]string{statusPath(parent): status(parent)}, wantErr: backupstore.ErrInvalid, reads: 1},
		{name: "multi-node-cycle", base: procBase(parent + 9), files: map[string]string{statusPath(parent): status(parent + 1), statusPath(parent + 1): status(parent)}, wantErr: backupstore.ErrInvalid, reads: 2},
	}
	for _, readErr := range []syscall.Errno{syscall.EACCES, syscall.EPERM, syscall.ENOENT, syscall.EIO} {
		cases = append(cases, ancestorCase{name: fmt.Sprintf("parent-status-error-%d", readErr), base: procBase(parent + 9), readErr: &os.PathError{Op: "read", Path: statusPath(parent), Err: readErr}, wantErr: readErr, reads: 1})
	}
	cases = append(cases, ancestorCase{name: "later-parent-status-error", base: procBase(parent + 9), files: map[string]string{statusPath(parent): status(parent + 1)}, readErr: syscall.EIO, wantErr: syscall.EIO, reads: 2})
	for _, depth := range []int{64, 65} {
		files := make(map[string]string)
		for n := 0; n < depth; n++ {
			next := parent + n + 1
			if n == depth-1 {
				next = 1
			}
			files[statusPath(parent+n)] = status(next)
		}
		tc := ancestorCase{name: fmt.Sprintf("parent-chain-%d-levels", depth), base: procBase(parent + 1000), files: files, reads: 64}
		if depth > 64 {
			tc.wantErr = backupstore.ErrInvalid
		}
		cases = append(cases, tc)
		if depth > 64 {
			tc.name, tc.base = "target-beyond-64-parent-links", procBase(parent+depth)
			files[statusPath(parent+depth-1)] = status(parent + depth)
			cases = append(cases, tc)
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base, comm, args := tc.base, tc.comm, tc.args
			if base == "" {
				base = procBase(parent)
			}
			if comm == "" {
				comm = "sshd"
			}
			if args == "" {
				args = "sshd: synthetic@notty\x00"
			}
			reads := 0
			readFile := func(path string) ([]byte, error) {
				reads++
				if data, ok := tc.files[path]; ok {
					return []byte(data), nil
				}
				if tc.readErr != nil {
					return nil, tc.readErr
				}
				t.Fatalf("unexpected proc read: %s", path)
				return nil, syscall.EIO
			}
			got, err := registrationSSHSessionAncestor(base, comm, []byte(args), readFile)
			if got != tc.want || !errors.Is(err, tc.wantErr) {
				t.Fatalf("got (%v, %v), want (%v, %v)", got, err, tc.want, tc.wantErr)
			}
			if reads != tc.reads {
				t.Fatalf("parent status reads = %d, want %d", reads, tc.reads)
			}
		})
	}
}

func TestRegistrationProcessStoppedSSHSessionAncestor(t *testing.T) {
	parent := os.Getppid()
	if parent <= 1 {
		t.Fatal("ancestor tests require a parent PID greater than 1")
	}
	service := filepath.Join(t.TempDir(), "synthetic-offline-service")
	if err := os.WriteFile(service, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(service)
	if err != nil {
		t.Fatal(err)
	}
	for _, permission := range []syscall.Errno{syscall.EACCES, syscall.EPERM} {
		for _, stage := range []string{"readlink", "stat"} {
			t.Run(fmt.Sprintf("%s-%d", stage, permission), func(t *testing.T) {
				for _, tc := range []struct {
					name, comm, args, parentStatus string
					target                         int
					parentErr, want                error
					parentReads                    int
					blocked                        bool
				}{
					{name: "direct-parent-allowed", target: parent},
					{name: "ancestor-allowed", target: parent + 1, parentStatus: fmt.Sprintf("PPid:\t%d\n", parent+1), parentReads: 1},
					{name: "non-ancestor-denied", target: parent + 1, parentStatus: "PPid:\t1\n", want: permission, parentReads: 1},
					{name: "comm-mismatch-denied", target: parent, comm: "sshd-session\n", want: permission},
					{name: "argv-mismatch-denied", target: parent, args: "sshd: synthetic@pts/0\x00", want: permission},
					{name: "multiple-args-denied", target: parent, args: "sshd: synthetic@notty\x00--foreground\x00", want: permission},
					{name: "idevicebackup2-arg-busy", target: parent, args: "sshd: synthetic@notty\x00/tools/idevicebackup2\x00", want: backupstore.ErrBusy, blocked: true},
					{name: "parent-read-error-denied", target: parent + 1, parentErr: syscall.EIO, want: syscall.EIO, parentReads: 1},
					{name: "bad-ppid-denied", target: parent + 1, parentStatus: "PPid:\tinvalid\n", want: strconv.ErrSyntax, parentReads: 1},
					{name: "parent-cycle-denied", target: parent + 1, parentStatus: fmt.Sprintf("PPid:\t%d\n", parent), want: backupstore.ErrInvalid, parentReads: 1},
				} {
					t.Run(tc.name, func(t *testing.T) {
						base := filepath.Join("/proc", strconv.Itoa(tc.target))
						files := map[string]string{
							filepath.Join(base, "cmdline"): "sshd: synthetic@notty\x00",
							filepath.Join(base, "comm"):    "sshd\n",
							filepath.Join(base, "status"):  "Uid:\t1000\t1000\t1000\t1000\n",
						}
						if tc.comm != "" {
							files[filepath.Join(base, "comm")] = tc.comm
						}
						if tc.args != "" {
							files[filepath.Join(base, "cmdline")] = tc.args
						}
						parentReads, linkReads, statReads := 0, 0, 0
						denial := &os.PathError{Op: stage, Path: filepath.Join(base, "exe"), Err: permission}
						proc := registrationProcessFiles{
							readFile: func(path string) ([]byte, error) {
								if data, ok := files[path]; ok {
									return []byte(data), nil
								}
								if path == filepath.Join("/proc", strconv.Itoa(parent), "status") {
									parentReads++
									return []byte(tc.parentStatus), tc.parentErr
								}
								t.Fatalf("unexpected proc read: %s", path)
								return nil, syscall.EIO
							},
							readlink: func(path string) (string, error) {
								linkReads++
								if path != filepath.Join(base, "exe") {
									t.Fatalf("unexpected readlink: %s", path)
								}
								if stage == "readlink" {
									return "", denial
								}
								return "/usr/sbin/sshd", nil
							},
							stat: func(path string) (os.FileInfo, error) {
								statReads++
								if path != filepath.Join(base, "exe") {
									t.Fatalf("unexpected stat: %s", path)
								}
								return nil, denial
							},
						}
						if err := registrationProcessStopped(base, service, info, 1000, proc); !errors.Is(err, tc.want) {
							t.Fatalf("got %v, want %v", err, tc.want)
						}
						wantLinks, wantStats := 1, 0
						if stage == "stat" {
							wantStats = 1
						}
						if tc.blocked {
							wantLinks, wantStats = 0, 0
						}
						if parentReads != tc.parentReads || linkReads != wantLinks || statReads != wantStats {
							t.Fatalf("reads parent/link/stat = %d/%d/%d, want %d/%d/%d", parentReads, linkReads, statReads, tc.parentReads, wantLinks, wantStats)
						}
					})
				}
			})
		}
	}
}

func TestRegistrationProcessStoppedCrossUIDProc(t *testing.T) {
	pid := os.Getenv("IPHONEBACKUP_PROC_CROSS_UID_PID")
	if pid == "" {
		t.Skip("set IPHONEBACKUP_PROC_CROSS_UID_PID to an unrelated process with an inaccessible exe")
	}
	if n, err := strconv.Atoi(pid); err != nil || n <= 0 || n == os.Getpid() || os.Geteuid() == 0 {
		t.Fatal("cross-UID proc test requires a different PID and a non-root test user")
	}
	base := filepath.Join("/proc", pid)
	if _, err := os.Readlink(filepath.Join(base, "exe")); !errors.Is(err, syscall.EACCES) && !errors.Is(err, syscall.EPERM) {
		t.Fatalf("expected actual cross-UID exe permission denial: %v", err)
	} else {
		t.Logf("uid=%d pid=%s exe denial: %v", os.Geteuid(), pid, err)
	}
	info, err := os.Stat("/bin/sleep")
	if err != nil {
		t.Fatal(err)
	}
	proc := registrationProcessFiles{os.ReadFile, os.Readlink, os.Stat}
	if err = registrationProcessStopped(base, "/synthetic-offline-service", info, os.Geteuid(), proc); err != nil {
		t.Fatal(err)
	}
}

func TestRegistrationProcessesStopped(t *testing.T) {
	_, o := newApplyFixture(t)
	if err := registrationProcessesStopped(o.ServiceBinary); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"service", "history-tool", "backup-tool", "restore-tool"} {
		t.Run(kind, func(t *testing.T) {
			path := o.ServiceBinary
			if kind != "service" {
				name := map[string]string{"history-tool": "history-synthetic", "backup-tool": "idevicebackup2", "restore-tool": "idevicerestore"}[kind]
				path = filepath.Join(filepath.Dir(o.ServiceBinary), name)
				data, err := os.ReadFile(o.ServiceBinary)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(path, data, 0700); err != nil {
					t.Fatal(err)
				}
			}
			// Harmless renamed sleep fixture, naturally exits; no process is killed.
			cmd := exec.Command(path, "1")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			err := registrationProcessesStopped(o.ServiceBinary)
			if waitErr := cmd.Wait(); waitErr != nil {
				t.Fatal(waitErr)
			}
			if !errors.Is(err, backupstore.ErrBusy) {
				t.Fatalf("running synthetic process not refused: %v", err)
			}
		})
	}
}
