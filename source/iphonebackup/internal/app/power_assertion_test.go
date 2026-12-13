package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakePowerAssertionLease struct {
	done        chan error
	releaseOnce sync.Once
	releases    int
	mu          sync.Mutex
	onRelease   func()
}

func newFakePowerAssertionLease() *fakePowerAssertionLease {
	return &fakePowerAssertionLease{done: make(chan error, 1)}
}

func (l *fakePowerAssertionLease) Done() <-chan error { return l.done }

func (l *fakePowerAssertionLease) Release() {
	l.releaseOnce.Do(func() {
		l.mu.Lock()
		l.releases++
		l.mu.Unlock()
		if l.onRelease != nil {
			l.onRelease()
		}
	})
}

func (l *fakePowerAssertionLease) releaseCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.releases
}

type fakePowerAssertionStarter struct {
	mu      sync.Mutex
	starts  int
	startFn func(int) (powerAssertionLease, error)
}

func (s *fakePowerAssertionStarter) Start(_ context.Context, _ string, _ []string) (powerAssertionLease, error) {
	s.mu.Lock()
	s.starts++
	call := s.starts
	s.mu.Unlock()
	return s.startFn(call)
}

func (s *fakePowerAssertionStarter) startCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starts
}

func waitForAssertion(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("等待 power assertion 状态超时")
}

func TestNativePowerAssertionExecRoutingAndRootCancellation(t *testing.T) {
	for _, acquiring := range []bool{false, true} {
		t.Run(map[bool]string{false: "active", true: "acquiring"}[acquiring], func(t *testing.T) {
			app := nativeTestApp(t)
			app.runtimeConfig.WiFiPowerAssertion = true
			root, cancel := context.WithCancel(context.Background())
			app.rootCtx = root
			defer cancel()
			dir := t.TempDir()
			trace := filepath.Join(dir, "assertion-trace")
			t.Setenv("IPHONEBACKUP_ASSERTION_TRACE", trace)
			t.Setenv("IPHONEBACKUP_EXPECT_MUX", "UNIX:"+app.paths.WiFiMuxSocket)
			t.Setenv("IPHONEBACKUP_EXPECT_SSL", opensslConfPath)
			t.Setenv("USBMUXD_SOCKET_ADDRESS", "foreign-mux")
			t.Setenv("OPENSSL_CONF", "foreign-openssl")
			helper := filepath.Join(dir, "assertion-helper")
			script := "#!/bin/sh\n" +
				`[ "$1" = '-n' ] && [ "$2" = '-u' ] && [ "$3" = 'NATIVE-WIFI' ] && [ "$4" = '--timeout' ] && [ "$5" = '1200' ] && [ "$6" = '--hold' ] && [ "$7" = '1200' ] || exit 21` + "\n" +
				`[ "$USBMUXD_SOCKET_ADDRESS" = "$IPHONEBACKUP_EXPECT_MUX" ] && [ "$OPENSSL_CONF" = "$IPHONEBACKUP_EXPECT_SSL" ] || exit 22` + "\n" +
				`trap 'exit 0' INT TERM` + "\n" +
				`printf 'started\n' >> "$IPHONEBACKUP_ASSERTION_TRACE"` + "\n"
			if !acquiring {
				script += "printf 'ASSERTION_ACQUIRED synthetic\\n'\n"
			}
			script += "while :; do sleep 0.02; done\n"
			if err := os.WriteFile(helper, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			old := cmdIdeviceAssertion
			cmdIdeviceAssertion = helper
			defer func() { cmdIdeviceAssertion = old }()
			app.powerAssertionRenewInterval = 20 * time.Millisecond
			type result struct {
				session *wifiPowerAssertionSession
				err     error
			}
			done := make(chan result, 1)
			go func() {
				session, err := app.startWiFiPowerAssertion(context.Background(), "NATIVE-WIFI", true)
				done <- result{session, err}
			}()
			if acquiring {
				waitForAssertion(t, func() bool { _, err := os.Stat(trace); return err == nil })
				cancel()
				select {
				case r := <-done:
					if r.session != nil || !errors.Is(r.err, context.Canceled) {
						t.Fatalf("root did not cancel helper acquisition: %v", r.err)
					}
				case <-time.After(6 * time.Second):
					t.Fatal("helper acquisition leaked after root cancellation")
				}
				return
			}
			var session *wifiPowerAssertionSession
			select {
			case r := <-done:
				if r.err != nil {
					t.Fatal(r.err)
				}
				session = r.session
			case <-time.After(time.Second):
				t.Fatal("exec assertion helper did not acquire")
			}
			defer session.Release()
			waitForAssertion(t, func() bool {
				data, _ := os.ReadFile(trace)
				return strings.Count(string(data), "started") >= 2
			})
			cancel()
			select {
			case <-session.workerDone:
			case <-time.After(6 * time.Second):
				t.Fatal("root did not stop active assertion helper and renewals")
			}
		})
	}
}

func TestExecPowerAssertionReleaseCapturesTail(t *testing.T) {
	app := newApplication()
	dir := t.TempDir()
	helper := filepath.Join(dir, "assertion-helper")
	var tail strings.Builder
	for i := range 600 {
		fmt.Fprintf(&tail, "TAIL-%04d\n", i)
	}
	tail.WriteString("TAIL-END") // EOF must also deliver the final unterminated line.
	script := "#!/bin/sh\n" +
		"trap 'printf \"%s\" \"" + tail.String() + "\"; exit 23' INT TERM\n" +
		"printf 'ASSERTION_ACQUIRED synthetic\\n'\n" +
		"while :; do sleep 0.02; done\n"
	if err := os.WriteFile(helper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	old := cmdIdeviceAssertion
	cmdIdeviceAssertion = helper
	defer func() { cmdIdeviceAssertion = old }()

	lease, err := (execPowerAssertionStarter{app: app, acquireTimeout: time.Second}).Start(context.Background(), "TAIL", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	released := make(chan struct{})
	go func() {
		lease.Release()
		close(released)
	}()
	select {
	case <-released:
	case <-time.After(powerAssertionShutdownTimeout + time.Second):
		t.Fatal("Release blocked while collecting assertion output")
	}
	select {
	case err := <-lease.Done():
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 23 {
			t.Fatalf("helper exit result = %v, want exit 23", err)
		}
	default:
		t.Fatal("Release returned before helper/output completion")
	}
	calls, _ := app.deviceTrace().snapshot(10)
	if len(calls) != 1 {
		t.Fatalf("trace calls = %d, want 1", len(calls))
	}
	call := calls[0]
	want := "ASSERTION_ACQUIRED synthetic\n" + tail.String()
	if call.Stdout != want || call.StdoutBytes != int64(len(want)) || call.Truncated {
		t.Fatalf("incomplete output: got %d captured/%d total bytes, want %d; truncated=%v", len(call.Stdout), call.StdoutBytes, len(want), call.Truncated)
	}
	if call.State != "cancelled" || call.FinishedAt == nil || call.ExitCode == nil || *call.ExitCode != 23 {
		t.Fatalf("unfinished/incorrect trace: state=%s finished=%v exit=%v", call.State, call.FinishedAt, call.ExitCode)
	}
}

func TestExecPowerAssertionScannerErrorDrainsOutput(t *testing.T) {
	for _, exitCode := range []int{0, 37} {
		t.Run(fmt.Sprintf("exit-%d", exitCode), func(t *testing.T) {
			app := newApplication()
			dir := t.TempDir()
			helper := filepath.Join(dir, "assertion-helper")
			gate := filepath.Join(dir, "continue")
			t.Setenv("IPHONEBACKUP_ASSERTION_CONTINUE", gate)
			// Much larger than both Scanner's token limit and the OS pipe buffer.
			// The helper cannot exit unless output is drained after scanning fails.
			chunk := strings.Repeat("x", 4096)
			const chunks = 512
			script := "#!/bin/sh\n" +
				"printf 'ASSERTION_ACQUIRED synthetic\\n'\n" +
				"while [ ! -f \"$IPHONEBACKUP_ASSERTION_CONTINUE\" ]; do sleep 0.02; done\n" +
				"i=0; while [ \"$i\" -lt 512 ]; do printf '%s' '" + chunk + "'; i=$((i + 1)); done\n" +
				"printf '\\nAFTER-SCANNER-ERROR\\n'\n" +
				fmt.Sprintf("exit %d\n", exitCode)
			if err := os.WriteFile(helper, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			old := cmdIdeviceAssertion
			cmdIdeviceAssertion = helper
			defer func() { cmdIdeviceAssertion = old }()

			lease, err := (execPowerAssertionStarter{app: app, acquireTimeout: time.Second}).Start(context.Background(), "SCAN-ERROR", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Release()
			if err := os.WriteFile(gate, nil, 0600); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-lease.Done():
				if exitCode == 0 {
					if err != nil {
						t.Fatalf("scanner error changed successful process result: %v", err)
					}
				} else {
					var exitErr *exec.ExitError
					if !errors.As(err, &exitErr) || exitErr.ExitCode() != exitCode {
						t.Fatalf("helper exit result = %v, want exit %d", err, exitCode)
					}
				}
			case <-time.After(3 * time.Second):
				t.Fatal("scanner error blocked helper exit/output completion")
			}
			lease.Release()
			calls, _ := app.deviceTrace().snapshot(10)
			if len(calls) != 1 {
				t.Fatalf("trace calls = %d, want 1", len(calls))
			}
			call := calls[0]
			wantState := "succeeded"
			if exitCode != 0 {
				wantState = "failed"
			}
			if call.State != wantState || call.FinishedAt == nil || call.ExitCode == nil || *call.ExitCode != exitCode {
				t.Fatalf("incorrect process trace: state=%s finished=%v exit=%v", call.State, call.FinishedAt, call.ExitCode)
			}
			if call.Metadata["stdout_read_error"] != bufio.ErrTooLong.Error() {
				t.Fatal("missing scanner error diagnostic")
			}
			if call.Stderr != "" || call.StderrBytes != 0 {
				t.Fatal("scanner error was mislabeled as helper stderr")
			}
			wantBytes := len("ASSERTION_ACQUIRED synthetic\n") + len(chunk)*chunks + len("\nAFTER-SCANNER-ERROR\n")
			if call.StdoutBytes != int64(wantBytes) || !call.Truncated {
				t.Fatalf("output not fully drained: got %d bytes, want %d; truncated=%v", call.StdoutBytes, wantBytes, call.Truncated)
			}
		})
	}
}

func TestWiFiPowerAssertionOnlyStartsWhenEnabledForNetwork(t *testing.T) {
	lease := newFakePowerAssertionLease()
	starter := &fakePowerAssertionStarter{startFn: func(int) (powerAssertionLease, error) {
		return lease, nil
	}}

	disabledCfg := defaultRuntimeConfig()
	disabledCfg.WiFiPowerAssertion = false
	app := newApplicationWithRuntime(context.Background(), disabledCfg)
	app.powerAssertionStarter = starter
	if session, err := app.startWiFiPowerAssertion(context.Background(), "NET-DISABLED", true); err != nil || session != nil {
		t.Fatalf("disabled network session=%v err=%v", session, err)
	}
	if starter.startCount() != 0 {
		t.Fatal("disabled assertion must not start helper")
	}

	cfg := defaultRuntimeConfig()
	cfg.WiFiPowerAssertion = true
	app = newApplicationWithRuntime(context.Background(), cfg)
	app.powerAssertionStarter = starter
	if session, err := app.startWiFiPowerAssertion(context.Background(), "USB", false); err != nil || session != nil {
		t.Fatalf("USB session=%v err=%v", session, err)
	}
	if starter.startCount() != 0 {
		t.Fatal("USB backup must not start assertion helper")
	}
}

func TestWiFiPowerAssertionAcquireFailureAborts(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.WiFiPowerAssertion = true
	app := newApplicationWithRuntime(context.Background(), cfg)
	want := errors.New("assertion rejected")
	app.powerAssertionStarter = &fakePowerAssertionStarter{startFn: func(int) (powerAssertionLease, error) {
		return nil, want
	}}

	if session, err := app.startWiFiPowerAssertion(context.Background(), "NET-FAIL", true); session != nil || !errors.Is(err, want) {
		t.Fatalf("session=%v err=%v", session, err)
	}
}

func TestWiFiPowerAssertionReleaseStopsCurrentLease(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.WiFiPowerAssertion = true
	app := newApplicationWithRuntime(context.Background(), cfg)
	lease := newFakePowerAssertionLease()
	app.powerAssertionStarter = &fakePowerAssertionStarter{startFn: func(int) (powerAssertionLease, error) {
		return lease, nil
	}}

	session, err := app.startWiFiPowerAssertion(context.Background(), "NET-RELEASE", true)
	if err != nil {
		t.Fatal(err)
	}
	session.Release()
	if lease.releaseCount() != 1 {
		t.Fatalf("release count=%d", lease.releaseCount())
	}
}

func TestWiFiPowerAssertionUnexpectedExitEndsSession(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.WiFiPowerAssertion = true
	app := newApplicationWithRuntime(context.Background(), cfg)
	lease := newFakePowerAssertionLease()
	app.powerAssertionStarter = &fakePowerAssertionStarter{startFn: func(int) (powerAssertionLease, error) {
		return lease, nil
	}}

	session, err := app.startWiFiPowerAssertion(context.Background(), "NET-EXIT", true)
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("helper exited")
	lease.done <- want
	if got := <-session.Done(); !errors.Is(got, want) {
		t.Fatalf("session error=%v", got)
	}
}

func TestWiFiPowerAssertionUnexpectedExitCancelsBackup(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.WiFiPowerAssertion = true
	app := newApplicationWithRuntime(context.Background(), cfg)
	lease := newFakePowerAssertionLease()
	app.powerAssertionStarter = &fakePowerAssertionStarter{startFn: func(int) (powerAssertionLease, error) {
		return lease, nil
	}}

	backupCtx, cancel := context.WithCancelCause(context.Background())
	release, err := app.guardWiFiBackupPowerAssertion(backupCtx, cancel, "NET-CANCEL", true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	lease.done <- errors.New("helper exited")
	waitForAssertion(t, func() bool { return errors.Is(context.Cause(backupCtx), errPowerAssertionLost) })
}

func TestWiFiPowerAssertionRenewsBeforeReleasingOldLease(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.WiFiPowerAssertion = true
	app := newApplicationWithRuntime(context.Background(), cfg)
	app.powerAssertionRenewInterval = 5 * time.Millisecond
	first := newFakePowerAssertionLease()
	second := newFakePowerAssertionLease()
	var orderMu sync.Mutex
	var order []string
	first.onRelease = func() {
		orderMu.Lock()
		order = append(order, "release-1")
		orderMu.Unlock()
	}
	starter := &fakePowerAssertionStarter{startFn: func(call int) (powerAssertionLease, error) {
		orderMu.Lock()
		order = append(order, "start-"+string(rune('0'+call)))
		orderMu.Unlock()
		if call == 1 {
			return first, nil
		}
		return second, nil
	}}
	app.powerAssertionStarter = starter

	session, err := app.startWiFiPowerAssertion(context.Background(), "NET-RENEW", true)
	if err != nil {
		t.Fatal(err)
	}
	waitForAssertion(t, func() bool { return starter.startCount() >= 2 && first.releaseCount() == 1 })
	if second.releaseCount() != 0 {
		t.Fatal("new lease must remain active after renewal")
	}
	orderMu.Lock()
	gotOrder := append([]string(nil), order...)
	orderMu.Unlock()
	if len(gotOrder) < 3 || gotOrder[0] != "start-1" || gotOrder[1] != "start-2" || gotOrder[2] != "release-1" {
		t.Fatalf("renewal order=%v", gotOrder)
	}
	session.Release()
}

func TestWiFiPowerAssertionRenewFailureKeepsOldLease(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.WiFiPowerAssertion = true
	app := newApplicationWithRuntime(context.Background(), cfg)
	app.powerAssertionRenewInterval = 5 * time.Millisecond
	first := newFakePowerAssertionLease()
	starter := &fakePowerAssertionStarter{startFn: func(call int) (powerAssertionLease, error) {
		if call == 1 {
			return first, nil
		}
		return nil, errors.New("renew failed")
	}}
	app.powerAssertionStarter = starter

	session, err := app.startWiFiPowerAssertion(context.Background(), "NET-KEEP", true)
	if err != nil {
		t.Fatal(err)
	}
	waitForAssertion(t, func() bool { return starter.startCount() >= 2 })
	if first.releaseCount() != 0 {
		t.Fatal("failed renewal must keep old lease")
	}
	session.Release()
	if first.releaseCount() != 1 {
		t.Fatal("session release must close retained lease")
	}
}
