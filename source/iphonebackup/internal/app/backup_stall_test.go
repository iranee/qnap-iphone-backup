package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// 真实备份入口 + 真实子进程，替换的只有外部设备工具。
func TestBackupSilentOnlineDeviceStopsAndCanRetry(t *testing.T) {
	for _, explicitConnection := range []bool{false, true} {
		name := "manual"
		if explicitConnection {
			name = "manual_explicit_connection"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			cfg := defaultRuntimeConfig()
			cfg.ConfigsRoot = t.TempDir()
			cfg.BackupsRoot = t.TempDir()
			cfg.WiFiPowerAssertion = false
			cfg.BackupPreparationTimeout = 150 * time.Millisecond
			cfg.BackupInactivityTimeout = 150 * time.Millisecond
			cfg.BackupAuthorizationTimeout = 150 * time.Millisecond
			app := newApplicationWithRuntime(ctx, cfg)
			t.Cleanup(app.closeBackupIndex)
			app.devices["TEST-DEVICE"] = &device{UDID: "TEST-DEVICE", Name: "Test phone", IsOnline: true, Connection: connectionTypeDesc(connectTypeNetwork), BatteryLevel: 90}
			app.configs["TEST-DEVICE"] = &backupConfig{UDID: "TEST-DEVICE", BackupDirectory: cfg.BackupsRoot, RegistrationState: registrationRegistered}
			script := filepath.Join(t.TempDir(), "backup-tool.sh")
			if err := os.WriteFile(script, []byte("#!/bin/sh\ntrap 'exit 1' INT\nprintf 'IOSBK_ACTIVITY 189 waiting_device\\n' >&2\nwhile :; do sleep 0.05; done\n"), 0700); err != nil {
				t.Fatal(err)
			}
			app.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd { return newExecCmd(ctx, "/bin/sh", script) }
			run := func() error {
				if explicitConnection {
					return app.PerformBackupWithConnection("TEST-DEVICE", connectionTypeDesc(connectTypeNetwork))
				}
				return app.PerformBackup("TEST-DEVICE")
			}
			if err := run(); err == nil {
				t.Fatal("silent backup reported success")
			}
			snapshot := app.buildStatusSnapshot()
			d := snapshot.Devices[0]
			if d.LastBackupErrorCode != "backup_stalled" || d.BackingUp || snapshot.BackupInProgress != 0 || d.LastBackup != "" {
				t.Fatalf("silent online session must fail, release task and preserve last success: %+v", d)
			}
			if err := ctx.Err(); err != nil {
				t.Fatalf("only outer test deadline stopped the task: %v", err)
			}
			if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf 'Backup Successful.\\n'\n"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := run(); err != nil {
				t.Fatalf("retry after timeout: %v", err)
			}
			d = app.buildStatusSnapshot().Devices[0]
			if d.BackupState != backupStateSucceeded || d.LastBackup == "" || d.BackingUp {
				t.Fatalf("retry did not complete: %+v", d)
			}
		})
	}
}

// These tests use the scheduler's automatic entry, not the manual connection override.
func automaticPolicyTestApp(t *testing.T) *application {
	t.Helper()
	a := newBackupControlTestApp(t)
	a.runtimeConfig.BackupPreparationTimeout = 150 * time.Millisecond
	a.runtimeConfig.BackupAuthorizationTimeout = 150 * time.Millisecond
	a.runtimeConfig.BackupInactivityTimeout = 150 * time.Millisecond
	a.devices["CONTROL"].Connection = connectionTypeDesc(connectTypeNetwork)
	a.configs["CONTROL"].AutoBackupEnabled = true
	old := time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)
	a.devices["CONTROL"].LastBackup = old
	a.configs["CONTROL"].LastBackup = old
	return a
}

func startPolicyTestBackup(t *testing.T, a *application, run func() error) (<-chan error, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(a.rootCtx, 10*time.Second)
	a.rootCtx = ctx
	result, finished := make(chan error, 1), make(chan struct{})
	go func() { defer close(finished); result <- run() }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Error("backup worker did not release after root cancellation")
		}
	})
	return result, cancel
}

func waitPolicyTestPhase(t *testing.T, a *application, result <-chan error, phase string) deviceStatusDTO {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		d := a.buildStatusSnapshot().Devices[0]
		if d.BackingUp && d.BackupProgress != nil && d.BackupProgress.Phase == phase {
			return d
		}
		select {
		case err := <-result:
			t.Fatalf("backup exited before phase %s: %v", phase, err)
		case <-deadline.C:
			t.Fatalf("backup did not reach %s: %+v", phase, d)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func assertPolicyTestAlive(t *testing.T, a *application, result <-chan error, old time.Time) {
	t.Helper()
	select {
	case err := <-result:
		t.Fatalf("automatic backup cancelled by policy timeout: %v", err)
	case <-time.After(450 * time.Millisecond): // Three times every configured watchdog limit.
	}
	d := a.buildStatusSnapshot().Devices[0]
	a.mu.RLock()
	job := a.backupJobs["CONTROL"]
	alive := job != nil && job.automatic && job.ctx.Err() == nil && !job.resultSet
	last := a.configs["CONTROL"].LastBackup
	a.mu.RUnlock()
	if !alive || !d.BackingUp || d.LastBackup != lastBackupStr(old) || !last.Equal(old) {
		t.Fatalf("active automatic job or previous success lost: %+v", d)
	}
}

func releasePolicyTestGate(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestAutomaticBackupPolicyTimeoutsDoNotCancel(t *testing.T) {
	for _, phase := range []string{"preparing", "waiting_authorization", "waiting_device", "sending", "receiving"} {
		for _, stop := range []bool{false, true} {
			t.Run(phase+map[bool]string{false: "/success", true: "/user_stop"}[stop], func(t *testing.T) {
				a := automaticPolicyTestApp(t)
				old := a.configs["CONTROL"].LastBackup
				gate := filepath.Join(t.TempDir(), "finish")
				a.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
					return newExecCmd(ctx, "/bin/sh", "-c", `trap 'exit 1' INT
printf 'IOSBK_ACTIVITY 1 %s\n' "$1" >&2
while [ ! -f "$2" ]; do sleep 0.01; done
printf 'Backup Successful.\n'`, "backup", phase, gate)
				}
				result, _ := startPolicyTestBackup(t, a, func() error {
					return a.performBackupWithConnection("CONTROL", connectionTypeDesc(connectTypeNetwork), "")
				})
				d := waitPolicyTestPhase(t, a, result, phase)
				assertPolicyTestAlive(t, a, result, old)
				if stop {
					if err := a.stopBackup("CONTROL", d.BackupJobID); err != nil {
						t.Fatal(err)
					}
				} else {
					releasePolicyTestGate(t, gate)
				}
				err := <-result
				snapshot := a.buildStatusSnapshot()
				d = snapshot.Devices[0]
				if d.BackingUp || snapshot.BackupInProgress != 0 {
					t.Fatalf("completed worker retained its slot: %+v", d)
				}
				if stop {
					if !errors.Is(err, errBackupStoppedByUser) || d.BackupState != backupStateStopped || d.LastBackup != lastBackupStr(old) || !a.configs["CONTROL"].LastBackup.Equal(old) {
						t.Fatalf("user stop changed previous success: %v %+v", err, d)
					}
				} else if err != nil || d.BackupState != backupStateSucceeded || d.LastBackup == lastBackupStr(old) {
					t.Fatalf("automatic backup did not succeed: %v %+v", err, d)
				}
			})
		}
	}
}

func TestAutomaticBackupStillFailsOnRealTermination(t *testing.T) {
	for _, reason := range []string{"disconnect", "shutdown", "tool_error", "missing_confirmation", "output_read"} {
		t.Run(reason, func(t *testing.T) {
			a := automaticPolicyTestApp(t)
			old := a.configs["CONTROL"].LastBackup
			gate := filepath.Join(t.TempDir(), "finish")
			exit := "exit 0"
			if reason == "tool_error" {
				exit = "exit 7"
			} else if reason == "output_read" {
				exit = "printf 'Backup Successful.\\n'; while :; do sleep 0.01; done"
			}
			a.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
				if reason == "output_read" {
					raw, err := a.activeDeviceLog("CONTROL").rawWriter("STDOUT")
					if err != nil {
						t.Error(err)
					} else {
						raw.file = &runtimeLogFaultFile{WriteCloser: raw.file, writeOnce: true, writeErr: syscall.ENOSPC}
					}
				}
				return newExecCmd(ctx, "/bin/sh", "-c", `trap 'exit 1' INT
printf 'IOSBK_ACTIVITY 1 receiving\n' >&2
while [ ! -f "$1" ]; do sleep 0.01; done
`+exit, "backup", gate)
			}
			result, shutdown := startPolicyTestBackup(t, a, func() error {
				return a.performBackupWithConnection("CONTROL", connectionTypeDesc(connectTypeNetwork), "")
			})
			waitPolicyTestPhase(t, a, result, "receiving")
			assertPolicyTestAlive(t, a, result, old)
			switch reason {
			case "disconnect":
				at := time.Now()
				a.applyPresenceSnapshot(map[string]*device{}, at)
				a.applyPresenceSnapshot(map[string]*device{}, at.Add(a.runtimeConfig.DeviceDisconnectGrace))
			case "shutdown":
				shutdown()
			default:
				releasePolicyTestGate(t, gate)
			}
			err := <-result
			if err == nil || errors.Is(err, errBackupStalled) || errors.Is(err, errBackupStoppedByUser) {
				t.Fatalf("real termination lost: %v", err)
			}
			if reason == "disconnect" && !errors.Is(err, errDeviceDisconnected) || reason == "shutdown" && !errors.Is(err, context.Canceled) || reason == "missing_confirmation" && !strings.Contains(err.Error(), "without confirming backup completion") || reason == "output_read" && !errors.Is(err, syscall.ENOSPC) {
				t.Fatalf("wrong failure cause: %v", err)
			}
			d := a.buildStatusSnapshot().Devices[0]
			wantState := backupStateFailed
			if reason == "disconnect" || reason == "shutdown" {
				wantState = backupStateInterrupted
			}
			if d.BackingUp || d.BackupState != wantState || d.LastBackup != lastBackupStr(old) || !a.configs["CONTROL"].LastBackup.Equal(old) {
				t.Fatalf("failure changed last success or leaked worker: %+v", d)
			}
		})
	}
}

func installPolicyTestDeviceInfo(a *application) {
	a.cmdRunner = func(_ context.Context, bin string, args, _ []string) ([]byte, error) {
		if bin == cmdIdevicePair {
			return nil, nil
		}
		if argsHas(args, "BatteryCurrentCapacity") {
			return []byte("90"), nil
		}
		if argsHas(args, "ExternalConnected") {
			return []byte("true"), nil
		}
		if argsHas(args, "DeviceName") {
			return []byte("Test phone"), nil
		}
		return []byte("<plist><dict></dict></plist>"), nil
	}
}

func TestAutomaticBackupWindowOnlyGatesStart(t *testing.T) {
	a := automaticPolicyTestApp(t)
	a.runtimeConfig.Location = time.UTC
	var clock atomic.Int64
	start := time.Date(2026, 8, 10, 5, 59, 0, 0, time.UTC)
	clock.Store(start.Unix())
	a.now = func() time.Time { return time.Unix(clock.Load(), 0) }
	cfg := a.configs["CONTROL"]
	cfg.StartTime, cfg.EndTime = "01:00", "06:00"
	cfg.OnlyWhenCharging, cfg.MinBatteryLevel, cfg.BackupInterval = true, 80, 24
	old := cfg.LastBackup
	installPolicyTestDeviceInfo(a)
	authorized, finish := filepath.Join(t.TempDir(), "authorized"), filepath.Join(t.TempDir(), "finish")
	a.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
		return newExecCmd(ctx, "/bin/sh", "-c", `trap 'exit 1' INT
printf 'IOSBK_ACTIVITY 0 waiting_authorization\n' >&2
while [ ! -f "$1" ]; do sleep 0.01; done
printf 'IOSBK_ACTIVITY 1 receiving\n' >&2
while [ ! -f "$2" ]; do sleep 0.01; done
printf 'Backup Successful.\n'`, "backup", authorized, finish)
	}
	if !a.tryBeginAutoBackupCheck("CONTROL") {
		t.Fatal("05:59 scheduler check rejected")
	}
	accepted := *cfg
	status := deviceStatus{UDID: "CONTROL", Connection: connectionTypeDesc(connectTypeNetwork), IsOnline: true}
	result, _ := startPolicyTestBackup(t, a, func() error { a.checkAndBackup("CONTROL", accepted, status); return nil })
	waitPolicyTestPhase(t, a, result, "waiting_authorization")
	a.mu.RLock()
	startedAt := a.backupJobs["CONTROL"].startedAt
	a.mu.RUnlock()
	if !startedAt.Equal(start) {
		t.Fatalf("not accepted at 05:59: %s", startedAt)
	}
	clock.Store(start.Add(2 * time.Minute).Unix()) // Authorization arrives after 06:00.
	assertPolicyTestAlive(t, a, result, old)
	releasePolicyTestGate(t, authorized)
	waitPolicyTestPhase(t, a, result, "receiving")
	a.mu.Lock()
	a.devices["CONTROL"].IsCharging = false
	a.devices["CONTROL"].BatteryLevel = 1
	cfg.AutoBackupEnabled = false
	cfg.StartTime, cfg.EndTime, cfg.MinBatteryLevel, cfg.BackupInterval = "22:00", "23:00", 100, 720
	a.mu.Unlock()
	if len(a.autoBackupCandidates()) != 0 || a.tryBeginAutoBackupCheck("CONTROL") {
		t.Fatal("disabled schedule admitted another job")
	}
	completed := time.Date(2026, 8, 10, 10, 0, 0, 0, time.UTC)
	clock.Store(completed.Unix())
	assertPolicyTestAlive(t, a, result, old)
	releasePolicyTestGate(t, finish)
	<-result
	d := a.buildStatusSnapshot().Devices[0]
	if d.BackupState != backupStateSucceeded || d.BackingUp || d.LastBackup != lastBackupStr(completed) || !a.configs["CONTROL"].LastBackup.Equal(completed) || a.configs["CONTROL"].AutoBackupEnabled {
		t.Fatalf("accepted job did not finish at 10:00 with edited schedule preserved: %+v", d)
	}
}

func TestAutomaticBackupWindowAdmissionBoundaries(t *testing.T) {
	for _, tc := range []struct {
		window, at string
		want       bool
	}{
		{"day", "00:59", false}, {"day", "01:00", true}, {"day", "05:59", true}, {"day", "06:00", false}, {"day", "10:00", false},
		{"midnight", "21:59", false}, {"midnight", "22:00", true}, {"midnight", "23:59", true}, {"midnight", "00:00", true}, {"midnight", "05:59", true}, {"midnight", "06:00", false},
	} {
		t.Run(tc.window+"/"+tc.at, func(t *testing.T) {
			a := automaticPolicyTestApp(t)
			a.runtimeConfig.Location = time.UTC
			at, err := time.Parse("2006-01-02 15:04", "2026-08-10 "+tc.at)
			if err != nil {
				t.Fatal(err)
			}
			a.now = func() time.Time { return at }
			cfg := a.configs["CONTROL"]
			cfg.StartTime, cfg.EndTime = "01:00", "06:00"
			if tc.window == "midnight" {
				cfg.StartTime = "22:00"
			}
			installPolicyTestDeviceInfo(a)
			var calls atomic.Int32
			a.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
				calls.Add(1)
				return newExecCmd(ctx, "/bin/sh", "-c", "printf 'Backup Successful.\\n'")
			}
			if !a.tryBeginAutoBackupCheck("CONTROL") {
				t.Fatal("scheduler check unexpectedly blocked")
			}
			a.checkAndBackup("CONTROL", *cfg, deviceStatus{UDID: "CONTROL", Connection: connectionTypeDesc(connectTypeNetwork), IsOnline: true})
			if got := calls.Load() == 1; got != tc.want {
				t.Fatalf("admission=%v want %v", got, tc.want)
			}
			if tc.want && a.buildStatusSnapshot().Devices[0].BackupState != backupStateSucceeded {
				t.Fatal("admitted backup did not succeed")
			}
		})
	}
}

func TestBackupWatchdogDoesNotBorrowOtherSessionAutomaticFlag(t *testing.T) {
	a := automaticPolicyTestApp(t)
	a.backupJobs = map[string]*backupJob{"CONTROL": {id: "later-automatic", automatic: true}}
	a.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
		return newExecCmd(ctx, "/bin/sh", "-c", `trap 'exit 1' INT
printf 'IOSBK_ACTIVITY 1 waiting_device\n' >&2
while :; do sleep 0.01; done`)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	deadline := time.AfterFunc(3*time.Second, func() { cancel(context.DeadlineExceeded) })
	defer deadline.Stop()
	if err := a.runBackupCommand(ctx, cancel, "CONTROL", "old-manual", a.paths.BackupsRoot, true); !errors.Is(err, errBackupStalled) {
		t.Fatalf("another session disabled the manual watchdog: %v", err)
	}
}

func TestBackupRepeatedDisplayDoesNotKeepDeadSessionAlive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cfg := defaultRuntimeConfig()
	cfg.ConfigsRoot = t.TempDir()
	cfg.BackupsRoot = t.TempDir()
	cfg.WiFiPowerAssertion = false
	cfg.BackupPreparationTimeout = 150 * time.Millisecond
	cfg.BackupInactivityTimeout = 150 * time.Millisecond
	cfg.BackupAuthorizationTimeout = 150 * time.Millisecond
	app := newApplicationWithRuntime(ctx, cfg)
	t.Cleanup(app.closeBackupIndex)
	app.devices["TEST-DEVICE"] = &device{UDID: "TEST-DEVICE", IsOnline: true, BatteryLevel: 90, Connection: connectionTypeDesc(connectTypeNetwork)}
	app.configs["TEST-DEVICE"] = &backupConfig{UDID: "TEST-DEVICE", BackupDirectory: cfg.BackupsRoot, RegistrationState: registrationRegistered}
	script := `trap 'exit 1' INT
for i in 1 2 3 4 5 6 7 8 9 10; do
printf 'Backup [....] 0%%\nSending TEST-DEVICE/Status.plist\n[====] 100.0%% 189 Bytes / 189 Bytes\n'
sleep 0.04
done
printf 'Backup Successful.\n'
`
	app.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
		return newExecCmd(ctx, "/bin/sh", "-c", script)
	}
	_ = app.PerformBackup("TEST-DEVICE")
	d := app.buildStatusSnapshot().Devices[0]
	if d.LastBackupErrorCode != "backup_stalled" {
		t.Fatalf("repeated rendering incorrectly extends liveness: %+v", d)
	}
}

func TestBackupRealActivitySurvivesUnchangedPercentAndDeviceProcessing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cfg := defaultRuntimeConfig()
	cfg.ConfigsRoot = t.TempDir()
	cfg.BackupsRoot = t.TempDir()
	cfg.WiFiPowerAssertion = false
	cfg.BackupInactivityTimeout = 150 * time.Millisecond
	cfg.BackupPreparationTimeout = time.Second
	app := newApplicationWithRuntime(ctx, cfg)
	t.Cleanup(app.closeBackupIndex)
	app.devices["TEST-DEVICE"] = &device{UDID: "TEST-DEVICE", IsOnline: true, BatteryLevel: 90, Connection: connectionTypeDesc(connectTypeNetwork)}
	app.configs["TEST-DEVICE"] = &backupConfig{UDID: "TEST-DEVICE", BackupDirectory: cfg.BackupsRoot, RegistrationState: registrationRegistered}
	script := `for i in 1 2 3 4 5 6 7 8; do
printf 'IOSBK_ACTIVITY %s receiving\n' "$i" >&2
printf 'Backup [....] 0%%\n'
sleep 0.05
done
printf 'IOSBK_ACTIVITY 8 waiting_device\n' >&2
sleep 0.3
printf 'Backup Successful.\n'
`
	app.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
		return newExecCmd(ctx, "/bin/sh", "-c", script)
	}
	if err := app.PerformBackup("TEST-DEVICE"); err != nil {
		t.Fatalf("real transfer or legitimate processing was cancelled: %v", err)
	}
	snapshot := app.buildStatusSnapshot()
	b, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"last_activity_at":"20`) {
		t.Fatalf("completed task must preserve its last real activity timestamp: %s", b)
	}
}

func TestBackupNativeCounterIgnoresLogsAndRequiresSuccess(t *testing.T) {
	for _, tc := range []struct{ name, script, want string }{
		{"duplicate protocol count", `trap 'exit 1' INT
for i in 1 2 3 4 5 6 7 8 9 10; do
printf 'IOSBK_ACTIVITY 189 waiting_device\n' >&2
printf 'Backup [....] %s%%\nheartbeat still online\n' "$i"
sleep 0.04
done
printf 'Backup Successful.\n'`, "backup_stalled"},
		{"authorization wait", `trap 'exit 1' INT
printf 'IOSBK_ACTIVITY 0 waiting_authorization\n' >&2
sleep 2`, "backup_stalled"},
		{"exit zero without acknowledgement", `printf 'Backup [====] 100%%\n'`, "backup_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			cfg := defaultRuntimeConfig()
			cfg.ConfigsRoot = t.TempDir()
			cfg.BackupsRoot = t.TempDir()
			cfg.WiFiPowerAssertion = false
			cfg.BackupInactivityTimeout = 150 * time.Millisecond
			cfg.BackupPreparationTimeout = 150 * time.Millisecond
			cfg.BackupAuthorizationTimeout = 150 * time.Millisecond
			app := newApplicationWithRuntime(ctx, cfg)
			t.Cleanup(app.closeBackupIndex)
			old := time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)
			app.devices["TEST-DEVICE"] = &device{UDID: "TEST-DEVICE", IsOnline: true, BatteryLevel: 90, LastBackup: old, Connection: connectionTypeDesc(connectTypeNetwork)}
			app.configs["TEST-DEVICE"] = &backupConfig{UDID: "TEST-DEVICE", BackupDirectory: cfg.BackupsRoot, LastBackup: old, RegistrationState: registrationRegistered}
			app.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
				return newExecCmd(ctx, "/bin/sh", "-c", tc.script)
			}
			if err := app.PerformBackup("TEST-DEVICE"); err == nil {
				t.Fatal("incorrect success")
			}
			d := app.buildStatusSnapshot().Devices[0]
			if d.LastBackupErrorCode != tc.want || d.LastBackup != lastBackupStr(old) || d.BackingUp {
				t.Fatalf("unexpected result: %+v", d)
			}
		})
	}
}

func TestBackupStallKillsUnresponsiveProcessGroup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := defaultRuntimeConfig()
	cfg.ConfigsRoot = t.TempDir()
	cfg.BackupsRoot = t.TempDir()
	cfg.WiFiPowerAssertion = false
	cfg.BackupPreparationTimeout = 150 * time.Millisecond
	app := newApplicationWithRuntime(ctx, cfg)
	t.Cleanup(app.closeBackupIndex)
	app.devices["TEST-DEVICE"] = &device{UDID: "TEST-DEVICE", IsOnline: true, BatteryLevel: 90, Connection: connectionTypeDesc(connectTypeNetwork)}
	app.configs["TEST-DEVICE"] = &backupConfig{UDID: "TEST-DEVICE", BackupDirectory: cfg.BackupsRoot, RegistrationState: registrationRegistered}
	process := make(chan *execCmd, 1)
	app.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
		cmd := newExecCmd(ctx, "/bin/sh", "-c", `trap '' INT; sleep 30 & wait`)
		process <- cmd
		return cmd
	}
	result := make(chan error, 1)
	go func() { result <- app.PerformBackup("TEST-DEVICE") }()
	cmd := <-process
	select {
	case err := <-result:
		if !errors.Is(err, errBackupStalled) {
			t.Fatalf("wrong cancellation: %v", err)
		}
	case <-time.After(6 * time.Second):
		cancel()
		if cmd.cmd.Process != nil {
			_ = syscall.Kill(-cmd.cmd.Process.Pid, syscall.SIGKILL)
		}
		<-result
		t.Fatal("unresponsive process group was not terminated within grace period")
	}
	if d := app.buildStatusSnapshot().Devices[0]; d.BackingUp || d.LastBackupErrorCode != "backup_stalled" {
		t.Fatalf("task not released: %+v", d)
	}
}

func TestBackupIdleStatusIsAlwaysTerminalDuringConcurrentRetry(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cfg := defaultRuntimeConfig()
	cfg.ConfigsRoot = t.TempDir()
	cfg.BackupsRoot = t.TempDir()
	cfg.WiFiPowerAssertion = false
	app := newApplicationWithRuntime(ctx, cfg)
	t.Cleanup(app.closeBackupIndex)
	app.devices["TEST-DEVICE"] = &device{UDID: "TEST-DEVICE", IsOnline: true, BatteryLevel: 90, Connection: connectionTypeDesc(connectTypeNetwork)}
	app.configs["TEST-DEVICE"] = &backupConfig{UDID: "TEST-DEVICE", BackupDirectory: cfg.BackupsRoot, RegistrationState: registrationRegistered}
	app.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
		return newExecCmd(ctx, "/bin/sh", "-c", "printf 'Backup Successful.\\n'")
	}
	stop := make(chan struct{})
	violations := make(chan deviceStatusDTO, 1)
	var observers sync.WaitGroup
	for i := 0; i < 4; i++ {
		observers.Add(1)
		go func() {
			defer observers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				d := app.buildStatusSnapshot().Devices[0]
				if !d.BackingUp && d.BackupState == backupStateRunning {
					select {
					case violations <- d:
					default:
					}
					return
				}
				runtime.Gosched()
			}
		}()
	}
	for i := 0; i < 150; i++ {
		if err := app.PerformBackup("TEST-DEVICE"); err != nil {
			close(stop)
			observers.Wait()
			t.Fatal(err)
		}
	}
	close(stop)
	observers.Wait()
	select {
	case d := <-violations:
		t.Fatalf("idle state exposed before old task finished: %+v", d)
	default:
	}
}
