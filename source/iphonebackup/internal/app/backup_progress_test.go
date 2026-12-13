package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestParseBackupProgressLine(t *testing.T) {
	tests := []struct {
		name             string
		line             string
		wantMatch        bool
		wantPhase        string
		wantOverall      *float64
		wantFilePercent  *float64
		wantCurrentBytes *int64
		wantTotalBytes   *int64
	}{
		{
			name:        "overall percentage with ansi and carriage refresh",
			line:        "stale\r\x1b[2K\x1b[1GBackup     [########........]  81%",
			wantMatch:   true,
			wantOverall: float64Ptr(81),
		},
		{
			name:             "current file megabytes",
			line:             "           [====>           ]  47.5% 209 MB / 440 MB",
			wantMatch:        true,
			wantFilePercent:  float64Ptr(47.5),
			wantCurrentBytes: int64Ptr(209_000_000),
			wantTotalBytes:   int64Ptr(440_000_000),
		},
		{
			name:             "decimal gigabytes and kilobytes",
			line:             "[========>] 75.0% 1.5 GB / 2000 MB",
			wantMatch:        true,
			wantFilePercent:  float64Ptr(75),
			wantCurrentBytes: int64Ptr(1_500_000_000),
			wantTotalBytes:   int64Ptr(2_000_000_000),
		},
		{
			name:             "bytes and lowercase kilobytes",
			line:             "[=>] 25% 512 Bytes / 2 kB",
			wantMatch:        true,
			wantFilePercent:  float64Ptr(25),
			wantCurrentBytes: int64Ptr(512),
			wantTotalBytes:   int64Ptr(2_000),
		},
		{
			name:      "new receiving file keeps last file counters until replacement",
			line:      "Receiving Library/Private/secret.db",
			wantMatch: true,
			wantPhase: "receiving",
		},
		{
			name:      "new sending file keeps last file counters until replacement",
			line:      "Sending   Snapshot/Manifest.db",
			wantMatch: true,
			wantPhase: "sending",
		},
		{
			name:      "percentage over one hundred is rejected",
			line:      "Backup [########] 101%",
			wantMatch: false,
		},
		{
			name:      "negative bytes are rejected",
			line:      "[=>] 25% -1 MB / 2 MB",
			wantMatch: false,
		},
		{
			name:      "ordinary log does not match",
			line:      "Backup command started successfully",
			wantMatch: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, matched := parseBackupProgressLine(tt.line)
			if matched != tt.wantMatch {
				t.Fatalf("matched = %v, want %v (update: %+v)", matched, tt.wantMatch, got)
			}
			if !matched {
				return
			}
			if got.Phase != tt.wantPhase {
				t.Errorf("Phase = %q, want %q", got.Phase, tt.wantPhase)
			}
			assertOptionalFloat(t, "OverallPercent", got.OverallPercent, tt.wantOverall)
			assertOptionalFloat(t, "CurrentFilePercent", got.CurrentFilePercent, tt.wantFilePercent)
			assertOptionalInt64(t, "CurrentBytes", got.CurrentBytes, tt.wantCurrentBytes)
			assertOptionalInt64(t, "CurrentTotalBytes", got.CurrentTotalBytes, tt.wantTotalBytes)
		})
	}
}

func assertOptionalFloat(t *testing.T, name string, got, want *float64) {
	t.Helper()
	if got == nil || want == nil {
		if got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
		return
	}
	if math.Abs(*got-*want) > 0.0001 {
		t.Errorf("%s = %v, want %v", name, *got, *want)
	}
}

func assertOptionalInt64(t *testing.T, name string, got, want *int64) {
	t.Helper()
	if got == nil || want == nil {
		if got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
		return
	}
	if *got != *want {
		t.Errorf("%s = %v, want %v", name, *got, *want)
	}
}

func TestBackupProgressLifecycle(t *testing.T) {
	app := newApplication()
	udid := "U-PROGRESS"
	t0 := time.Date(2026, 8, 14, 18, 30, 0, 0, time.FixedZone("UTC+8", 8*60*60))

	app.startBackupProgress(udid, t0)
	assertBackupProgressState(t, app, udid, backupProgressPreparing, "preparing", nil, nil)

	app.applyBackupProgressUpdate(udid, backupProgressUpdate{
		Phase:              "receiving",
		OverallPercent:     float64Ptr(42),
		CurrentFilePercent: float64Ptr(50),
		CurrentBytes:       int64Ptr(5_000_000),
		CurrentTotalBytes:  int64Ptr(10_000_000),
	}, t0.Add(time.Second))
	assertBackupProgressState(t, app, udid, backupProgressRunning, "receiving", float64Ptr(42), float64Ptr(50))

	// 新文件只有方向行时继续展示上一个文件的完成值，直到下一个文件进度到达后原位替换。
	app.applyBackupProgressUpdate(udid, backupProgressUpdate{Phase: "receiving"}, t0.Add(2*time.Second))
	assertBackupProgressState(t, app, udid, backupProgressRunning, "receiving", float64Ptr(42), float64Ptr(50))

	app.applyBackupProgressUpdate(udid, backupProgressUpdate{
		CurrentFilePercent: float64Ptr(10),
		CurrentBytes:       int64Ptr(2_000_000),
		CurrentTotalBytes:  int64Ptr(20_000_000),
	}, t0.Add(2500*time.Millisecond))
	assertBackupProgressState(t, app, udid, backupProgressRunning, "receiving", float64Ptr(42), float64Ptr(10))

	app.finishBackupProgress(udid, nil, t0.Add(3*time.Second))
	assertBackupProgressState(t, app, udid, backupProgressCompleted, "completed", float64Ptr(100), nil)

	// 新任务必须清掉上一轮的完成值和文件进度。
	app.startBackupProgress(udid, t0.Add(4*time.Second))
	assertBackupProgressState(t, app, udid, backupProgressPreparing, "preparing", nil, nil)
}

func TestBackupProgressFailureAndInterruptionKeepLastOverall(t *testing.T) {
	app := newApplication()
	t0 := nowBeijing()

	app.startBackupProgress("FAILED", t0)
	app.applyBackupProgressUpdate("FAILED", backupProgressUpdate{OverallPercent: float64Ptr(63)}, t0.Add(time.Second))
	app.finishBackupProgress("FAILED", errors.New("disk unavailable"), t0.Add(2*time.Second))
	assertBackupProgressState(t, app, "FAILED", backupProgressFailed, "failed", float64Ptr(63), nil)

	app.startBackupProgress("INTERRUPTED", t0)
	app.applyBackupProgressUpdate("INTERRUPTED", backupProgressUpdate{OverallPercent: float64Ptr(27)}, t0.Add(time.Second))
	app.finishBackupProgress("INTERRUPTED", errDeviceDisconnected, t0.Add(2*time.Second))
	assertBackupProgressState(t, app, "INTERRUPTED", backupProgressInterrupted, "interrupted", float64Ptr(27), nil)
}

func TestReadBackupOutputUpdatesProgressOnlyFromStdout(t *testing.T) {
	app := newApplication()
	udid := "U-OUTPUT"
	app.startBackupProgress(udid, nowBeijing())

	app.readBackupOutput(udid, "test-session", strings.NewReader("Receiving private/path.db\n[====>] 47.5% 209 MB / 440 MB\nBackup [########] 81%\n"), "STDOUT")
	assertBackupProgressState(t, app, udid, backupProgressRunning, "receiving", float64Ptr(81), float64Ptr(47.5))

	app.readBackupOutput(udid, "test-session", strings.NewReader("Backup [########] 99%\n"), "STDERR")
	assertBackupProgressState(t, app, udid, backupProgressRunning, "receiving", float64Ptr(81), float64Ptr(47.5))
}

func TestNetworkBackupProgressEntersAndLeavesReconnectGrace(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.DeviceDisconnectGrace = 30 * time.Second
	app := newApplicationWithRuntime(nil, cfg)
	udid := "U-WIFI-PROGRESS"
	app.devices[udid] = &device{UDID: udid, IsOnline: true, Connection: connectionTypeDesc(connectTypeNetwork)}
	app.configs[udid] = &backupConfig{UDID: udid, RegistrationState: registrationRegistered}
	app.startBackupProgress(udid, nowBeijing())
	app.applyBackupProgressUpdate(udid, backupProgressUpdate{Phase: "receiving", OverallPercent: float64Ptr(31)}, nowBeijing())

	_, cancel := contextWithCancelCauseForProgressTest()
	release := app.registerActiveDeviceCommand(udid, connectTypeNetwork, cancel)
	defer release()

	t0 := time.Date(2026, 8, 14, 10, 0, 0, 0, time.UTC)
	app.applyPresenceSnapshot(map[string]*device{}, t0)
	assertBackupProgressState(t, app, udid, backupProgressReconnecting, "receiving", float64Ptr(31), nil)

	online := map[string]*device{
		udid: {UDID: udid, IsOnline: true, Connection: connectionTypeDesc(connectTypeNetwork)},
	}
	app.applyPresenceSnapshot(online, t0.Add(5*time.Second))
	assertBackupProgressState(t, app, udid, backupProgressRunning, "receiving", float64Ptr(31), nil)
}

func contextWithCancelCauseForProgressTest() (done <-chan struct{}, cancel func(error)) {
	ctx, cancelCause := context.WithCancelCause(context.Background())
	return ctx.Done(), cancelCause
}

func assertBackupProgressState(t *testing.T, app *application, udid string, wantState backupProgressState, wantPhase string, wantOverall, wantFile *float64) {
	t.Helper()
	app.mu.RLock()
	got, ok := app.backupProgress[udid]
	app.mu.RUnlock()
	if !ok {
		t.Fatalf("设备 %s 缺少备份进度状态", udid)
	}
	if got.State != wantState || got.Phase != wantPhase {
		t.Errorf("state/phase = %q/%q, want %q/%q", got.State, got.Phase, wantState, wantPhase)
	}
	assertOptionalFloat(t, "OverallPercent", got.OverallPercent, wantOverall)
	assertOptionalFloat(t, "CurrentFilePercent", got.CurrentFilePercent, wantFile)
	if wantFile == nil && (got.CurrentBytes != nil || got.CurrentTotalBytes != nil) {
		t.Errorf("当前文件进度应已清空: %+v", got)
	}
}

func float64Ptr(v float64) *float64 { return &v }
func int64Ptr(v int64) *int64       { return &v }

func TestBackupTransferProtocolAndWatchdogIsolation(t *testing.T) {
	at := time.Now()
	activity := &backupActivity{last: at, phase: "receiving"}
	for _, line := range []string{
		"IOSBK_TRANSFER 1", "IOSBK_TRANSFER 2 0 0 0 0", "IOSBK_TRANSFER 1 -1 0 0 0",
		"IOSBK_TRANSFER 1 1.5 0 0 0", "IOSBK_TRANSFER 1 9223372036854775808 0 0 0",
		"IOSBK_TRANSFER 1 1 2 3 4 private/path", "IOSBK_TRANSFER 1 NaN 0 0 0",
	} {
		update, internal := activity.observe(line, "STDERR", at.Add(time.Second))
		if !internal || update.Transfer != nil {
			t.Fatalf("invalid transfer accepted: %q %+v", line, update)
		}
	}
	for _, line := range []string{"IOSBK_TRANSFER 1 0 0 0 0", "IOSBK_TRANSFER 1 123456789 17 2 1"} {
		update, internal := activity.observe(line, "STDERR", at.Add(time.Second))
		if !internal || update.Transfer == nil || update.Phase != "receiving" || !update.LastActivityAt.IsZero() {
			t.Fatalf("transfer not recognized: %+v", update)
		}
	}
	for _, line := range []string{"IOSBK_TRANSFER 1 123456789 17 2 1", "IOSBK_TRANSFER 1 123456788 17 2 1", "IOSBK_TRANSFER 1 123456790 17 1 1"} {
		update, internal := activity.observe(line, "STDERR", at.Add(time.Second))
		if !internal || update.Transfer != nil {
			t.Fatalf("duplicate/regressing counter accepted: %+v", update)
		}
	}
	update, internal := activity.observe("IOSBK_TRANSFER 1 999999999 999 9 9", "STDOUT", at.Add(time.Second))
	if internal || update.Transfer != nil || !activity.last.Equal(at) {
		t.Fatal("display or counter output renewed watchdog activity")
	}
	update, _ = activity.observe("IOSBK_ACTIVITY 123 receiving", "STDERR", at.Add(2*time.Second))
	if !update.LastActivityAt.Equal(at.Add(2 * time.Second)) {
		t.Fatal("real protocol activity no longer renews watchdog")
	}
}

func TestBackupTransferLifecycleAndStatusSnapshot(t *testing.T) {
	app := newApplication()
	id := "PHONE"
	app.devices[id] = &device{UDID: id}
	app.configs[id] = &backupConfig{UDID: id, RegistrationState: registrationRegistered}
	app.backupJobs = map[string]*backupJob{id: {id: "current"}}
	at := time.Now()
	app.startBackupProgress(id, at)
	transfer := &backupTransferProgress{ReceivedBytes: 200, SentBytes: 30, ReceivedFiles: 2, SentFiles: 1}
	app.applyBackupProgressUpdate(id, backupProgressUpdate{Transfer: transfer}, at, "previous")
	if app.backupProgress[id].Transfer != nil {
		t.Fatal("old session updated transfer counters")
	}
	app.applyBackupProgressUpdate(id, backupProgressUpdate{Transfer: transfer}, at, "current")
	transfer.ReceivedBytes = 999
	if app.backupProgress[id].Transfer.ReceivedBytes != 200 {
		t.Fatal("mutable input retained")
	}
	app.applyBackupProgressUpdate(id, backupProgressUpdate{Transfer: &backupTransferProgress{ReceivedBytes: 100}}, at, "current")
	snapshot := app.buildStatusSnapshot()
	if len(snapshot.Devices) != 1 {
		t.Fatalf("expected one registered device in snapshot, got %d", len(snapshot.Devices))
	}
	got := snapshot.Devices[0].BackupProgress.Transfer
	if got == nil || got.ReceivedBytes != 200 || got.ReceivedFiles != 2 || got.SentBytes != 30 || got.SentFiles != 1 {
		t.Fatalf("status lost exact transfer: %+v", got)
	}
	got.ReceivedBytes = 500
	app.finishBackupProgress(id, errDeviceDisconnected, at)
	app.applyBackupProgressUpdate(id, backupProgressUpdate{Transfer: transfer}, at, "current")
	if app.backupProgress[id].Transfer.ReceivedBytes != 200 {
		t.Fatal("snapshot mutation or late output changed terminal counter")
	}
	app.startBackupProgress(id, at)
	if app.backupProgress[id].Transfer != nil {
		t.Fatal("new session inherited previous transfer counters")
	}
}

func TestBackupTransferRateUsesCumulativeBytesAndActualWindow(t *testing.T) {
	app := newApplication()
	id := "RATE"
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	app.startBackupProgress(id, at)
	apply := func(offset time.Duration, counters backupTransferProgress) {
		app.applyBackupProgressUpdate(id, backupProgressUpdate{Transfer: &counters}, at.Add(offset))
	}
	// 四字段位置字面量仍兼容。首帧已有累计量也不能猜测开始前的速度。
	apply(0, backupTransferProgress{10_000, 2_000, 1, 1})
	assertTransferRate(t, app.backupProgress[id].transferRateSnapshot(at), &at, nil, nil)
	apply(250*time.Millisecond, backupTransferProgress{10_500, 2_125, 1, 1})
	assertTransferRate(t, app.backupProgress[id].TransferRate, &at, nil, nil)
	apply(750*time.Millisecond, backupTransferProgress{11_500, 2_375, 2, 1})
	// 实际窗口为 1.25 秒，不是固定假设的一秒，也不是任务开始以来的平均值。
	end := at.Add(1250 * time.Millisecond)
	apply(1250*time.Millisecond, backupTransferProgress{12_500, 2_625, 3, 1})
	assertTransferRate(t, app.backupProgress[id].TransferRate, &end, float64Ptr(2_000), float64Ptr(500))

	// 百分比和单文件字节/总量不能改变累计速度，亦不能推算手机内容总量。
	app.applyBackupProgressUpdate(id, backupProgressUpdate{OverallPercent: float64Ptr(50), CurrentBytes: int64Ptr(999_000_000), CurrentTotalBytes: int64Ptr(1_000_000_000)}, end.Add(100*time.Millisecond))
	assertTransferRate(t, app.backupProgress[id].TransferRate, &end, float64Ptr(2_000), float64Ptr(500))
	apply(1500*time.Millisecond, backupTransferProgress{12_499, 2_625, 3, 1})
	apply(1750*time.Millisecond, backupTransferProgress{-1, 2_625, 3, 1})
	apply(1250*time.Millisecond, backupTransferProgress{12_500, 2_625, 3, 1})
	assertTransferRate(t, app.backupProgress[id].TransferRate, &end, float64Ptr(2_000), float64Ptr(500))
	if got := app.backupProgress[id].Transfer; *got != (backupTransferProgress{12_500, 2_625, 3, 1}) {
		t.Fatalf("invalid samples changed cumulative counters: %+v", got)
	}

	// 真实窗口内只有文件计数增长，字节不增长：速度 0 有实测依据。
	end = at.Add(2250 * time.Millisecond)
	apply(2250*time.Millisecond, backupTransferProgress{12_500, 2_625, 4, 2})
	assertTransferRate(t, app.backupProgress[id].TransferRate, &end, float64Ptr(0), float64Ptr(0))
	end = at.Add(3250 * time.Millisecond)
	apply(3250*time.Millisecond, backupTransferProgress{12_500, 2_625, 4, 2})
	assertTransferRate(t, app.backupProgress[id].TransferRate, &end, float64Ptr(0), float64Ptr(0))
}

func assertTransferRate(t *testing.T, got backupTransferRate, timestamp *time.Time, receive, send *float64) {
	t.Helper()
	if got.Timestamp == nil || timestamp == nil {
		if got.Timestamp != timestamp {
			t.Errorf("rate timestamp=%v want=%v", got.Timestamp, timestamp)
		}
	} else if !got.Timestamp.Equal(*timestamp) {
		t.Errorf("rate timestamp=%v want=%v", *got.Timestamp, *timestamp)
	}
	assertOptionalFloat(t, "ReceiveBytesPerSecond", got.ReceiveBytesPerSecond, receive)
	assertOptionalFloat(t, "SendBytesPerSecond", got.SendBytesPerSecond, send)
}

func TestBackupTransferRateStaleNativeActivityAndResume(t *testing.T) {
	app := newApplication()
	id := "RATE-STALE"
	at := time.Now().Add(-time.Minute)
	app.startBackupProgress(id, at)
	activity := &backupActivity{last: at, phase: "receiving"}
	observe := func(line string, offset time.Duration) {
		update, _ := activity.observe(line, "STDERR", at.Add(offset))
		app.applyBackupProgressUpdate(id, update, at.Add(offset))
	}
	observe("IOSBK_TRANSFER 1 0 0 0 0", 0)
	observe("IOSBK_TRANSFER 1 10000000 1000000 1 1", time.Second)
	end := at.Add(time.Second)
	p := app.backupProgress[id]
	assertTransferRate(t, p.transferRateSnapshot(end.Add(backupTransferRateStaleAfter-time.Nanosecond)), &end, float64Ptr(10_000_000), float64Ptr(1_000_000))
	for i := 2; i <= 10; i++ {
		// 原生工具过滤重复计数；协议活动心跳不能替代字节采样来续期速度。
		observe("IOSBK_TRANSFER 1 10000000 1000000 1 1", time.Duration(i)*time.Second)
		observe(fmt.Sprintf("IOSBK_ACTIVITY %d waiting_device", i), time.Duration(i)*time.Second)
	}
	p = app.backupProgress[id]
	assertTransferRate(t, p.transferRateSnapshot(end.Add(backupTransferRateStaleAfter)), &end, nil, nil)
	assertTransferRate(t, p.transferRateSnapshot(at.Add(time.Hour)), &end, nil, nil)
	assertTransferRate(t, p.transferRateSnapshot(at), &end, nil, nil)
	if !p.LastActivityAt.Equal(at.Add(10 * time.Second)) {
		t.Fatal("native activity tracking lost while rate expired")
	}
	// 陈旧失效通过现有快照发生，不需要新工具输出，也不制造计数或活动。
	app.devices[id] = &device{UDID: id}
	app.configs[id] = &backupConfig{UDID: id, RegistrationState: registrationRegistered}
	assertTransferRate(t, app.buildStatusSnapshot().Devices[0].BackupProgress.TransferRate, &end, nil, nil)

	observe("IOSBK_TRANSFER 1 11000000 1100000 2 1", 11*time.Second)
	end = at.Add(11 * time.Second)
	assertTransferRate(t, app.backupProgress[id].TransferRate, &end, nil, nil)
	observe("IOSBK_TRANSFER 1 12000000 1200000 3 1", 12*time.Second)
	end = at.Add(12 * time.Second)
	assertTransferRate(t, app.backupProgress[id].TransferRate, &end, float64Ptr(1_000_000), float64Ptr(100_000))
}

func TestBackupTransferRateStatusJSONAndSnapshotIsolation(t *testing.T) {
	app := newApplication()
	id := "RATE-JSON"
	app.devices[id] = &device{UDID: id}
	app.configs[id] = &backupConfig{UDID: id, RegistrationState: registrationRegistered}
	at := time.Now().Add(-2 * time.Second)
	app.startBackupProgress(id, at)
	assertTransferRate(t, app.buildStatusSnapshot().Devices[0].BackupProgress.TransferRate, nil, nil, nil)
	assertJSONRate := func(wantReceive, wantSend string, wantTimestamp *time.Time) {
		t.Helper()
		data, err := json.Marshal(app.buildStatusSnapshot().Devices[0].BackupProgress)
		if err != nil {
			t.Fatal(err)
		}
		var fields struct {
			TransferRate map[string]json.RawMessage `json:"transfer_rate"`
		}
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]string{"receive_bytes_per_second": wantReceive, "send_bytes_per_second": wantSend} {
			if string(fields.TransferRate[key]) != want {
				t.Fatalf("JSON %s=%s want=%s: %s", key, fields.TransferRate[key], want, data)
			}
		}
		if wantTimestamp == nil {
			if string(fields.TransferRate["timestamp"]) != "null" {
				t.Fatalf("unknown timestamp invented: %s", data)
			}
		} else {
			var stamp time.Time
			if err := json.Unmarshal(fields.TransferRate["timestamp"], &stamp); err != nil || !stamp.Equal(*wantTimestamp) {
				t.Fatalf("sample timestamp missing or rounded: %s (%v)", data, err)
			}
		}
	}
	assertJSONRate("null", "null", nil)
	app.applyBackupProgressUpdate(id, backupProgressUpdate{Transfer: &backupTransferProgress{100, 10, 1, 1}}, at)
	assertJSONRate("null", "null", &at)
	end := at.Add(time.Second)
	app.applyBackupProgressUpdate(id, backupProgressUpdate{Transfer: &backupTransferProgress{2_000_100, 250_010, 2, 1}}, end)
	assertJSONRate("2000000", "250000", &end)
	got := app.buildStatusSnapshot().Devices[0].BackupProgress.TransferRate
	*got.ReceiveBytesPerSecond = 99
	*got.SendBytesPerSecond = 88
	*got.Timestamp = time.Time{}
	assertTransferRate(t, app.backupProgress[id].TransferRate, &end, float64Ptr(2_000_000), float64Ptr(250_000))
}

func TestBackupTransferRateTerminalReconnectAndSessionReset(t *testing.T) {
	for _, err := range []error{nil, errors.New("disk failed"), errDeviceDisconnected} {
		app := newApplication()
		id := "RATE-LIFECYCLE"
		at := time.Now()
		app.backupJobs = map[string]*backupJob{id: {id: "current"}}
		app.startBackupProgress(id, at)
		app.applyBackupProgressUpdate(id, backupProgressUpdate{Transfer: &backupTransferProgress{0, 0, 0, 0}}, at, "current")
		end := at.Add(time.Second)
		latest := backupTransferProgress{1_000, 100, 1, 1}
		app.applyBackupProgressUpdate(id, backupProgressUpdate{Transfer: &latest}, end, "previous")
		assertTransferRate(t, app.backupProgress[id].TransferRate, &at, nil, nil)
		app.applyBackupProgressUpdate(id, backupProgressUpdate{Transfer: &latest}, end, "current")
		assertTransferRate(t, app.backupProgress[id].TransferRate, &end, float64Ptr(1_000), float64Ptr(100))
		app.mu.Lock()
		app.setBackupProgressConnectionUnsafe(id, false, end)
		app.setBackupProgressConnectionUnsafe(id, true, end)
		app.mu.Unlock()
		assertTransferRate(t, app.backupProgress[id].TransferRate, &end, nil, nil)
		end = at.Add(2 * time.Second)
		app.applyBackupProgressUpdate(id, backupProgressUpdate{Transfer: &latest}, end, "current")
		assertTransferRate(t, app.backupProgress[id].TransferRate, &end, nil, nil)
		end = at.Add(3 * time.Second)
		app.applyBackupProgressUpdate(id, backupProgressUpdate{Transfer: &backupTransferProgress{2_000, 200, 2, 1}}, end, "current")
		assertTransferRate(t, app.backupProgress[id].TransferRate, &end, float64Ptr(1_000), float64Ptr(100))
		app.finishBackupProgress(id, err, end)
		app.applyBackupProgressUpdate(id, backupProgressUpdate{Transfer: &backupTransferProgress{3_000, 300, 3, 1}}, at.Add(4*time.Second), "current")
		assertTransferRate(t, app.backupProgress[id].TransferRate, &end, nil, nil)
		if *app.backupProgress[id].Transfer != (backupTransferProgress{2_000, 200, 2, 1}) {
			t.Fatal("late terminal output changed counters")
		}
		app.startBackupProgress(id, at.Add(5*time.Second))
		assertTransferRate(t, app.backupProgress[id].TransferRate, nil, nil, nil)
		if !app.backupProgress[id].transferSampleAt.IsZero() || app.backupProgress[id].Transfer != nil {
			t.Fatal("new session retained sampler or cumulative counters")
		}
	}
}
