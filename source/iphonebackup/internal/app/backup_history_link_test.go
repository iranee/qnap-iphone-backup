//go:build linux

package app

import (
	"context"
	"errors"
	"io"
	"iphonebackup/internal/backupstore"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

const historyLinkToolVersion = "IOSBACKUP_BACKUP_TRANSFER_V1\nidevicebackup2 1.4.0-git-fa0f791\nIOSBACKUP_RESTORE_PRESERVE_V1\nIOSBACKUP_BACKUP_PREPARE_V1\n"

func historyLinkTool(app *application, output string, fail bool, calls *int) {
	app.streamCmdRunner = streamRunnerFunc(func(_ context.Context, name string, args, _ []string, stdout, _ io.Writer) error {
		if name != cmdIdevicebackup2 || len(args) != 1 || args[0] != "--version" {
			return errors.New("unexpected command")
		}
		if calls != nil {
			*calls++
		}
		_, _ = io.WriteString(stdout, output)
		if fail {
			return errors.New("tool unavailable")
		}
		return nil
	})
}

func TestHistoryLinkOptionsFollowToolCapability(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		fail, want   bool
	}{
		{"replacing-tool", historyLinkToolVersion + "IOSBACKUP_COPY_REPLACE_V1\n", false, true},
		{"older-tool", historyLinkToolVersion, false, false},
		{"tool-failed", historyLinkToolVersion + "IOSBACKUP_COPY_REPLACE_V1\n", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newBackupControlTestApp(t)
			calls := 0
			historyLinkTool(app, tc.output, tc.fail, &calls)
			job := &backupJob{udid: "CONTROL", id: newBackupSessionID(), config: cloneBackupConfig(app.configs["CONTROL"]), ctx: context.Background(), request: backupRequest{Mode: "auto"}, historyPolicyOnly: true}
			options := app.historyLinkOptions(context.Background(), job)
			if options.PreferLink != tc.want || calls != 1 {
				t.Fatalf("link=%v calls=%d", options.PreferLink, calls)
			}
			if !options.PreferClone || options.Progress == nil || options.DestinationMode != 0 {
				t.Fatalf("ordinary copy options lost: %+v", options)
			}
			if plain := app.historyCopyOptions(job); plain.PreferLink || calls != 1 {
				t.Fatal("copy without a published source must not link or probe the tool")
			}
		})
	}
}

func historyLinkPoint(t *testing.T, app *application, payload string) (string, map[string]*syscall.Stat_t) {
	t.Helper()
	for id, p := range historyPoints(t, app) {
		lease, err := app.backupStorage.stores[p.StoreID].Acquire(id)
		if err != nil {
			t.Fatal(err)
		}
		directory := lease.Directory
		lease.Close()
		data, err := os.ReadFile(filepath.Join(directory, "payload"))
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != payload {
			continue
		}
		stats := map[string]*syscall.Stat_t{}
		for _, name := range []string{"Manifest.db", "Manifest.plist", "Info.plist", "Status.plist", "payload"} {
			info, err := os.Lstat(filepath.Join(directory, name))
			if err != nil {
				t.Fatal(err)
			}
			stats[name] = info.Sys().(*syscall.Stat_t)
		}
		return id, stats
	}
	t.Fatalf("no version holds payload %q", payload)
	return "", nil
}

func TestBackupHistorySharesUnchangedFilesWithPreviousVersion(t *testing.T) {
	for _, tc := range []struct {
		name, marker string
		shared       bool
	}{
		{"replacing-tool", "IOSBACKUP_COPY_REPLACE_V1\n", true},
		{"older-tool", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := historyTestApp(t)
			historyCommand(t, app, "finished", "base", 0, nil)
			if err := app.PerformBackup("CONTROL"); err != nil {
				t.Fatal(err)
			}
			historyLinkTool(app, historyLinkToolVersion+tc.marker, false, nil)
			full := true
			// 与备份工具一致：有变化的文件先移除旧名再新建，其余文件不碰。
			app.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
				full = argsHas(args, "--full")
				return historyBoundaryCommand(t, ctx, args, func(parent string) {
					path := filepath.Join(parent, "CONTROL", "payload")
					if err := os.Remove(path); err != nil {
						t.Error(err)
					}
					if err := os.WriteFile(path, []byte("next"), 0600); err != nil {
						t.Error(err)
					}
				}, "printf 'Backup Successful.\\n'")
			}
			if err := app.PerformBackup("CONTROL"); err != nil {
				t.Fatal(err)
			}
			if full {
				t.Fatal("previous version was not offered as the incremental source")
			}
			oldID, old := historyLinkPoint(t, app, "base")
			newID, next := historyLinkPoint(t, app, "next")
			if oldID == newID || len(historyPoints(t, app)) != 2 {
				t.Fatal("versions not kept apart")
			}
			if old["payload"].Ino == next["payload"].Ino {
				t.Fatal("changed file still shared with the previous version")
			}
			for _, name := range []string{"Manifest.db", "Manifest.plist", "Info.plist", "Status.plist"} {
				same := old[name].Ino == next[name].Ino
				if same != tc.shared {
					t.Fatalf("%s shared=%v, want %v", name, same, tc.shared)
				}
				if want := map[bool]uint64{false: 1, true: 2}[tc.shared]; uint64(next[name].Nlink) != want {
					t.Fatalf("%s links=%d, want %d", name, next[name].Nlink, want)
				}
			}
		})
	}
}

func TestHistoryReenableSharesCurrentBackupFiles(t *testing.T) {
	for _, tc := range []struct {
		name, marker string
		shared       bool
	}{
		{"replacing-tool", "IOSBACKUP_COPY_REPLACE_V1\n", true},
		{"older-tool", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := historyTestApp(t)
			historyCommand(t, a, "finished", "base", 0, nil)
			if err := a.PerformBackup("CONTROL"); err != nil {
				t.Fatal(err)
			}
			historyLinkTool(a, historyLinkToolVersion+tc.marker, false, nil)
			ctx := context.Background()
			if err := a.applyHistoryPolicy(ctx, "CONTROL", backupstore.Policy{Count: 3}, nil); err != nil {
				t.Fatal(err)
			}
			st, _ := a.backupStorage.deviceState("CONTROL")
			s, _ := a.backupStorage.store(st.WritableStore)
			current, err := s.WorkLocation(st.WritableID)
			if err != nil {
				t.Fatal(err)
			}
			if err = a.applyHistoryPolicy(ctx, "CONTROL", backupstore.Policy{Enabled: true, Count: 3}, nil); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(current.Parent); !os.IsNotExist(err) {
				t.Fatal("imported current backup was not released", err)
			}
			points := historyPoints(t, a)
			if len(points) != 2 {
				t.Fatalf("points: %d", len(points))
			}
			var files []*syscall.Stat_t
			for id, p := range points {
				lease, err := a.backupStorage.stores[p.StoreID].Acquire(id)
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(lease.Directory, "payload")
				lease.Close()
				data, err := os.ReadFile(path)
				if err != nil || string(data) != "base" {
					t.Fatalf("version content %q: %v", data, err)
				}
				info, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}
				files = append(files, info.Sys().(*syscall.Stat_t))
			}
			if same := files[0].Ino == files[1].Ino; same != tc.shared {
				t.Fatalf("shared=%v, want %v", same, tc.shared)
			}
			// 被回收的当前备份不再占用链接计数。
			if want := map[bool]uint64{false: 1, true: 2}[tc.shared]; uint64(files[0].Nlink) != want || uint64(files[1].Nlink) != want {
				t.Fatalf("links=%d/%d, want %d", files[0].Nlink, files[1].Nlink, want)
			}
		})
	}
}

func TestBackupHistoryReportsDeduplicatedUsage(t *testing.T) {
	a := historyTestApp(t)
	a.backupJobRecords = openJobTestStore(t, t.TempDir(), defaultBackupJobLimits())
	historyCommand(t, a, "finished", "base", 0, nil)
	if err := a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	historyLinkTool(a, historyLinkToolVersion+"IOSBACKUP_COPY_REPLACE_V1\n", false, nil)
	a.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
		return historyBoundaryCommand(t, ctx, args, func(parent string) {
			path := filepath.Join(parent, "CONTROL", "payload")
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
			if err := os.WriteFile(path, make([]byte, 64<<10), 0600); err != nil {
				t.Error(err)
			}
		}, "printf 'Backup Successful.\\n'")
	}
	if err := a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	if err := a.initializeSecurity(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.closeHistoryHTTP)
	h := a.setupRoutes()
	var body map[string]any
	deadline := time.Now().Add(10 * time.Second)
	for {
		body = consoleResponse(t, a, h, "/api/backup-history/CONTROL")
		if body["usage_state"] == "ready" {
			break
		}
		if body["usage_state"] != "computing" || time.Now().After(deadline) {
			t.Fatalf("usage not computed: %v", body["usage_state"])
		}
		time.Sleep(20 * time.Millisecond)
	}
	points := body["points"].([]any)
	if len(points) != 2 {
		t.Fatalf("points: %d", len(points))
	}
	var added, referenced float64
	for _, item := range points {
		p := item.(map[string]any)
		if p["usage_known"] != true {
			t.Fatalf("usage missing: %#v", p)
		}
		allocated, add, exclusive := p["allocated_bytes"].(float64), p["added_bytes"].(float64), p["exclusive_bytes"].(float64)
		if allocated <= 0 || add <= 0 || exclusive <= 0 || add > allocated || exclusive > allocated {
			t.Fatalf("inconsistent usage: %#v", p)
		}
		added += add
		referenced += allocated
	}
	total := body["allocated_bytes"].(float64)
	if total != added {
		t.Fatalf("total %v != sum of added %v", total, added)
	}
	// Four metadata files are shared through hard links, so the real
	// footprint is below the sum of what each version references.
	if total >= referenced {
		t.Fatalf("shared files counted twice: allocated %v, referenced %v", total, referenced)
	}
	newest := points[0].(map[string]any)
	if newest["added_bytes"].(float64) >= newest["allocated_bytes"].(float64) {
		t.Fatalf("newest version does not reuse the previous one: %#v", newest)
	}
	detail := consoleResponse(t, a, h, "/api/backup-point/"+newest["id"].(string))
	for _, key := range []string{"allocated_bytes", "added_bytes", "exclusive_bytes", "usage_known"} {
		if detail[key] != newest[key] {
			t.Fatalf("point detail %s = %v, list has %v", key, detail[key], newest[key])
		}
	}
}
