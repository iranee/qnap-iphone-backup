package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"iphonebackup/internal/backupstore"
)

type registrationFixture struct{ configs, store, work, check, output, udid, job, plistutil string }

func newRegistrationFixture(t *testing.T) registrationFixture {
	t.Helper()
	base := t.TempDir()
	f := registrationFixture{configs: filepath.Join(base, "configs"), udid: "REPAIR-TEST", job: "bkp-123456789abc", check: filepath.Join(base, "check.json"), output: filepath.Join(base, "candidate")}
	f.plistutil = filepath.Join(base, "xml-only-plistutil-must-not-run")
	historyInspectTestWrite(t, f.plistutil, "#!/bin/sh\nexit 99\n", 0700)
	deviceRoot := filepath.Join(base, "device")
	f.store = filepath.Join(deviceRoot, ".iosbackup-history", "v1", f.udid)
	for _, dir := range []string{filepath.Dir(f.store), filepath.Join(f.configs, "backup-generations", "v1"), filepath.Join(f.configs, "backup-jobs", "v1")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC().Add(-time.Hour)
	id, epoch, generation := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	store, err := backupstore.Create(f.store, f.udid, id, now)
	if err != nil {
		t.Fatal(err)
	}
	work, err := store.NewWork(f.job)
	if err != nil {
		t.Fatal(err)
	}
	f.work = work.ID
	if err := os.Mkdir(work.Directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	fileID := strings.Repeat("a", 40)
	if err := os.Mkdir(filepath.Join(work.Directory, "aa"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"Manifest.plist": `<plist><dict><key>IsEncrypted</key><false/><key>BackupKeyBag</key><data>AQID</data></dict></plist>`,
		"Info.plist":     `<plist><dict><key>Device Name</key><string>Fixture</string></dict></plist>`,
		"Status.plist":   `<plist><dict><key>SnapshotState</key><string>finished</string></dict></plist>`,
		"Manifest.db":    "SQLite format 3\x00fixture", "aa/" + fileID: "unchanged original",
	} {
		if err := os.WriteFile(filepath.Join(work.Directory, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	gen := backupstore.Generation{ID: generation, Kind: "unencrypted", CreatedAt: now, KeybagDigest: registrationSHA([]byte{1, 2, 3})}
	writeRegistrationTestJSON(t, filepath.Join(f.configs, "backup-generations", "v1", f.udid+".json"), backupGenerations{Schema: 1, UDID: f.udid, Current: generation, Generations: map[string]backupstore.Generation{generation: gen}})
	writeRegistrationTestJSON(t, filepath.Join(f.configs, "history-stores.json"), historyLocations{Schema: 1, Stores: []historyLocation{{ID: id, UDID: f.udid, Path: f.store}}, Devices: map[string]historyDeviceState{f.udid: {EpochID: epoch, Phase: "active", Count: 3, Root: deviceRoot, StoreID: id, MigrationDone: true, LegacyState: "missing"}}})
	writeRegistrationTestJSON(t, filepath.Join(f.configs, "backup_configs.json"), backupConfigEnvelope{SchemaVersion: 1, Configs: map[string]backupConfig{f.udid: {UDID: f.udid, History: backupstore.Policy{Enabled: true, Count: 3}, BackupDirectory: deviceRoot, AutoBackupEnabled: true}, "SECOND": {UDID: "SECOND", AutoBackupEnabled: true}}})
	src, err := locateBackupIndexSourceAt(context.Background(), f.udid, work.Parent)
	if err != nil {
		t.Fatal(err)
	}
	check := testPlistLimit.runBackupCheck(context.Background(), src, "manifest", nil, checkRows(backupManifestRow{FileID: fileID, Flags: 1}))
	if check.State != "passed" {
		t.Fatalf("check=%+v", check)
	}
	writeRegistrationTestJSON(t, f.check, historyInspectionResult{Event: "completed", Integrity: "passed", Result: check})
	summary := backupJobSummary{ID: f.job, UDID: f.udid, DeviceName: "Fixture", Source: "automatic", RequestedMode: "auto", ObservedMode: "full", State: "succeeded", ExecutionState: "succeeded", ExecutionCompletedAt: now, StartedAt: now.Add(-time.Hour), CompletedAt: now, HistoryState: "failed", HistoryPhase: "commit", PointLinkVersion: 1, Check: &backupCheckResult{Kind: "quick", State: "passed", Freshness: "stale", MetadataComplete: true}, Revision: 5}
	writeRegistrationTestJSON(t, filepath.Join(f.configs, "backup-jobs", "v1", f.job+".summary.json"), summary)
	return f
}

func writeRegistrationTestJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func registrationSnapshot(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	result := map[string]string{}
	for _, root := range roots {
		err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				result[path] = "directory"
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			result[path] = registrationSHA(data)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return result
}

func TestHistoryRegistrationAcceptsInspectorEvidence(t *testing.T) {
	binary, plistutil := historyInspectTestSQLite(t), historyInspectTestPlistutil(t)
	for _, format := range []string{"xml", "binary"} {
		t.Run(format, func(t *testing.T) {
			f := newRegistrationFixture(t)
			f.plistutil = plistutil
			parent := filepath.Join(f.store, "work", f.work)
			directory := filepath.Join(parent, f.udid)
			db := filepath.Join(directory, "Manifest.db")
			if err := os.WriteFile(db, nil, 0600); err != nil {
				t.Fatal(err)
			}
			historyInspectTestSQL(t, binary, db, "CREATE TABLE Files(fileID TEXT, domain TEXT, relativePath TEXT, flags INTEGER); INSERT INTO Files VALUES('"+strings.Repeat("a", 40)+"','HomeDomain','object',1);")
			if format == "binary" {
				historyInspectTestBinaryPlists(t, plistutil, directory, "Manifest.plist", "Info.plist", "Status.plist")
			}
			before := historyInspectTestSnapshot(t, parent)
			originals := registrationSnapshot(t, f.configs, f.store)
			globalPlistutil := cmdPlistutil
			var out bytes.Buffer
			if err := InspectHistoryWork(context.Background(), f.udid, parent, binary, plistutil, &out); err != nil {
				t.Fatal(err)
			}
			lines := bytes.Split(bytes.TrimSpace(out.Bytes()), []byte("\n"))
			var evidence historyInspectionResult
			if err := json.Unmarshal(lines[len(lines)-1], &evidence); err != nil {
				t.Fatal(err)
			}
			check := evidence.Result
			if evidence.Event != "completed" || evidence.Integrity != "passed" || !historyInspectPassed(check) || check.RecordsChecked != 1 || check.ObjectsChecked != 1 || check.SourceKey == "" || check.SourceIdentity == "" || check.SourceFingerprint == "" {
				t.Fatalf("incomplete inspector evidence: %+v", evidence)
			}
			// 登记只接受完整 completed 包装，不接受 JSONL、裸 result 或未知字段。
			bare, err := json.Marshal(check)
			if err != nil {
				t.Fatal(err)
			}
			unknown := append([]byte(`{"unexpected":true,`), lines[len(lines)-1][1:]...)
			for _, invalid := range [][]byte{out.Bytes(), bare, unknown, lines[len(lines)-1][:len(lines[len(lines)-1])-1]} {
				if err := os.WriteFile(f.check, invalid, 0600); err != nil {
					t.Fatal(err)
				}
				if err := PrepareHistoryRegistration(context.Background(), f.configs, f.store, f.work, f.check, f.output, plistutil); err == nil {
					t.Fatal("non-completed evidence accepted")
				}
				if _, err := os.Lstat(f.output); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("invalid evidence created output")
				}
			}
			if err := os.WriteFile(f.check, lines[len(lines)-1], 0600); err != nil {
				t.Fatal(err)
			}
			if err := PrepareHistoryRegistration(context.Background(), f.configs, f.store, f.work, f.check, f.output, plistutil); err != nil {
				t.Fatal(err)
			}
			if cmdPlistutil != globalPlistutil || !reflect.DeepEqual(before, historyInspectTestSnapshot(t, parent)) || !reflect.DeepEqual(originals, registrationSnapshot(t, f.configs, f.store)) {
				t.Fatal("inspector and registration changed original files or global plistutil")
			}
		})
	}
}

func TestHistoryRegistrationRejectsPlistutilBeforeSourceAccess(t *testing.T) {
	parent := t.TempDir()
	for name, plistutil := range historyInvalidPlistutilPaths(t) {
		t.Run(name, func(t *testing.T) {
			// 来源刻意不存在；工具错误必须先于读取配置、历史库或证据。
			output := filepath.Join(parent, "candidate")
			err := PrepareHistoryRegistration(context.Background(), filepath.Join(parent, "PRIVATE-configs"), filepath.Join(parent, "PRIVATE-store"), strings.Repeat("a", 32), filepath.Join(parent, "PRIVATE-check"), output, plistutil)
			if err == nil || !strings.Contains(err.Error(), "plistutil") || strings.Contains(err.Error(), "PRIVATE") || strings.Contains(err.Error(), parent) {
				t.Fatalf("invalid plistutil not rejected safely before source access: %v", err)
			}
			if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("invalid plistutil created output")
			}
		})
	}
}

func TestHistoryRegistrationPlistutilFailureIsSafe(t *testing.T) {
	plistutil := historyInspectTestPlistutil(t)
	for _, script := range []string{"#!/bin/sh\nprintf 'PRIVATE-TOOL-DETAIL' >&2\nexit 23\n", "#!/PRIVATE-missing-interpreter\n"} {
		f := newRegistrationFixture(t)
		directory := filepath.Join(f.store, "work", f.work, f.udid)
		historyInspectTestBinaryPlists(t, plistutil, directory, "Manifest.plist")
		tool := filepath.Join(t.TempDir(), "PRIVATE-broken-plistutil")
		historyInspectTestWrite(t, tool, script, 0700)
		before := registrationSnapshot(t, f.configs, f.store)
		err := PrepareHistoryRegistration(context.Background(), f.configs, f.store, f.work, f.check, f.output, tool)
		if err == nil || !strings.Contains(err.Error(), "读取登记元数据失败") || strings.Contains(err.Error(), "PRIVATE") || strings.Contains(err.Error(), tool) || strings.Contains(err.Error(), directory) {
			t.Fatalf("tool error leaked or did not propagate: %v", err)
		}
		if !reflect.DeepEqual(before, registrationSnapshot(t, f.configs, f.store)) {
			t.Fatal("conversion failure changed sources")
		}
		if _, err := os.Lstat(f.output); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("conversion failure created output")
		}
	}
}

func TestHistoryRegistrationPreparesWithoutChangingSources(t *testing.T) {
	f := newRegistrationFixture(t)
	before := registrationSnapshot(t, f.configs, f.store)
	if err := PrepareHistoryRegistration(context.Background(), f.configs, f.store, f.work, f.check, f.output, f.plistutil); err != nil {
		t.Fatal(err)
	}
	if after := registrationSnapshot(t, f.configs, f.store); !reflect.DeepEqual(before, after) {
		t.Fatal("preparation changed originals")
	}
	var plan historyRegistrationPlan
	if _, _, err := readRegistrationJSON(filepath.Join(f.output, "plan.json"), &plan); err != nil {
		t.Fatal(err)
	}
	if len(plan.Files) != 6 {
		t.Fatalf("files=%d", len(plan.Files))
	}
	var cfg backupConfigEnvelope
	if _, _, err := readRegistrationJSON(filepath.Join(f.output, "backup_configs.json"), &cfg); err != nil {
		t.Fatal(err)
	}
	for _, c := range cfg.Configs {
		if c.AutoBackupEnabled {
			t.Fatal("automatic backup remains enabled")
		}
	}
	if err := PrepareHistoryRegistration(context.Background(), f.configs, f.store, f.work, f.check, f.output, f.plistutil); err == nil {
		t.Fatal("overwrote prior output")
	}
}

func TestHistoryRegistrationPublishedLayoutRecoversWithoutCleanup(t *testing.T) {
	f := newRegistrationFixture(t)
	if err := PrepareHistoryRegistration(context.Background(), f.configs, f.store, f.work, f.check, f.output, f.plistutil); err != nil {
		t.Fatal(err)
	}
	var plan historyRegistrationPlan
	if _, _, err := readRegistrationJSON(filepath.Join(f.output, "plan.json"), &plan); err != nil {
		t.Fatal(err)
	}
	generationPath := filepath.Join(f.configs, "backup-generations", "v1", f.udid+".json")
	registry := &generationStore{root: filepath.Dir(generationPath)}
	for _, entry := range plan.Files {
		if entry.Name == "generation.json" {
			continue
		}
		if _, err := registry.load(f.udid); err == nil {
			t.Fatal("partial repair released generation gate")
		}
		if entry.BeforeSHA256 != "" {
			if err := os.Rename(entry.Source, filepath.Join(filepath.Dir(entry.Source), ".registration-original-"+filepath.Base(entry.Source))); err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(filepath.Join(f.output, entry.Name))
		if err != nil {
			t.Fatal(err)
		}
		if err := writeRegistrationFile(entry.Source, data, os.FileMode(entry.Mode)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(filepath.Join(f.store, "work", f.work), filepath.Join(f.store, "objects", f.work)); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(f.store, "transactions", f.work+".json"), filepath.Join(f.store, ".registration-transaction-original.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(generationPath, filepath.Join(filepath.Dir(generationPath), ".registration-generation-original")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(f.output, "generation.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeRegistrationFile(generationPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	before := registrationSnapshot(t, f.configs, f.store)
	if err := registry.recoverExisting(); err != nil {
		t.Fatal(err)
	}
	storage := newBackupStorage(filepath.Join(f.configs, "history-stores.json"), testPlistLimit)
	defer storage.close()
	if err := storage.load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.reconcileHistoryLatest(f.udid); err != nil {
		t.Fatal(err)
	}
	if err := storage.reclaimHistoryWork(context.Background(), f.udid); err != nil {
		t.Fatal(err)
	}
	if after := registrationSnapshot(t, f.configs, f.store); !reflect.DeepEqual(before, after) {
		t.Fatal("startup changed or deleted retained files")
	}
	state, err := storage.deviceState(f.udid)
	if err != nil {
		t.Fatal(err)
	}
	if state.LatestPoint != f.work {
		t.Fatal("latest point not repaired")
	}
	s, err := storage.store(state.StoreID)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.ReadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	p := c.Points[f.work]
	if p.Check.Scope != "manifest" || !p.Check.ManifestComplete || p.Bytes <= 0 || !p.BytesKnown {
		t.Fatalf("point=%+v", p)
	}
}

func TestHistoryRegistrationRejectsUnverifiedSources(t *testing.T) {
	for _, kind := range []string{"integrity-failed", "incomplete", "stale", "quick", "issues", "wrong-source", "wrong-keybag", "cancelled", "extra-work"} {
		t.Run(kind, func(t *testing.T) {
			f := newRegistrationFixture(t)
			ctx := context.Background()
			var evidence historyInspectionResult
			if _, _, err := readRegistrationJSON(f.check, &evidence); err != nil {
				t.Fatal(err)
			}
			check := evidence.Result
			switch kind {
			case "integrity-failed":
				evidence.Integrity = "failed"
			case "incomplete":
				evidence.Event = "progress"
			case "stale":
				check.Freshness = "stale"
			case "quick":
				check.Kind = "quick"
			case "issues":
				check.State = "issues"
				check.MissingObjects = 1
			case "wrong-source":
				check.SourceFingerprint = strings.Repeat("a", 64)
			case "wrong-keybag":
				path := filepath.Join(f.configs, "backup-generations", "v1", f.udid+".json")
				var gs backupGenerations
				if _, _, err := readRegistrationJSON(path, &gs); err != nil {
					t.Fatal(err)
				}
				g := gs.Generations[gs.Current]
				g.KeybagDigest = strings.Repeat("a", 64)
				gs.Generations[gs.Current] = g
				writeRegistrationTestJSON(t, path, gs)
			case "cancelled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "extra-work":
				if err := os.Mkdir(filepath.Join(f.store, "work", strings.Repeat("d", 32)), 0700); err != nil {
					t.Fatal(err)
				}
			}
			evidence.Result = check
			writeRegistrationTestJSON(t, f.check, evidence)
			before := registrationSnapshot(t, f.configs, f.store)
			if err := PrepareHistoryRegistration(ctx, f.configs, f.store, f.work, f.check, f.output, f.plistutil); err == nil {
				t.Fatal("invalid source admitted")
			}
			if after := registrationSnapshot(t, f.configs, f.store); !reflect.DeepEqual(before, after) {
				t.Fatal("failure changed source")
			}
			if _, err := os.Lstat(f.output); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("failure created candidate output")
			}
		})
	}
}
