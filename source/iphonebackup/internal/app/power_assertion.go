package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var cmdIdeviceAssertion = "/usr/local/bin/ideviceassertion"

const (
	powerAssertionSeconds         = 1200
	defaultPowerAssertionRenew    = 10 * time.Minute
	defaultPowerAssertionAcquire  = 35 * time.Second
	powerAssertionShutdownTimeout = 5 * time.Second
)

var errPowerAssertionExited = errors.New("Wi-Fi power assertion exited early")
var errPowerAssertionLost = errors.New("Wi-Fi power assertion lost")

type powerAssertionLease interface {
	Done() <-chan error
	Release()
}

type powerAssertionStarter interface {
	Start(ctx context.Context, udid string, env []string) (powerAssertionLease, error)
}

type execPowerAssertionStarter struct {
	acquireTimeout time.Duration
	app            *application
}

type execPowerAssertionLease struct {
	cancel      context.CancelFunc
	done        chan error
	processDone chan struct{}
	releaseOnce sync.Once
}

func (l *execPowerAssertionLease) Done() <-chan error { return l.done }

func (l *execPowerAssertionLease) Release() {
	l.releaseOnce.Do(l.cancel)
	select {
	case <-l.processDone:
	case <-time.After(powerAssertionShutdownTimeout):
	}
}

func (s execPowerAssertionStarter) Start(ctx context.Context, udid string, extraEnv []string) (powerAssertionLease, error) {
	acquireTimeout := s.acquireTimeout
	if acquireTimeout <= 0 {
		acquireTimeout = defaultPowerAssertionAcquire
	}

	procCtx, cancel := context.WithCancel(ctx)
	args := []string{
		"-n", "-u", udid,
		"--timeout", fmt.Sprint(powerAssertionSeconds),
		"--hold", fmt.Sprint(powerAssertionSeconds),
		"--name", "iPhoneBackup",
		"--detail", "mobilebackup2 Wi-Fi backup",
	}
	cmd := newExecCmd(procCtx, cmdIdeviceAssertion, args...)
	cmd.SetGracefulCancel(3 * time.Second)
	cmd.SetEnv(append(os.Environ(), extraEnv...))

	// 由 os/exec 排空 stdout 后再发布结束，避免 Wait 提前关闭读取端。
	stdout, stdoutWriter := io.Pipe()
	cmd.SetStdout(stdoutWriter)
	var call *deviceCall
	if s.app != nil {
		call = s.app.beginDeviceCall(nil, udid, cmdIdeviceAssertion, args, extraEnv, "wifi_power_assertion")
	}
	var stderr bytes.Buffer
	var stderrWriter io.Writer = &stderr
	var stdoutReader io.Reader = stdout
	if call != nil {
		stderrWriter = call.stderrWriter(stderrWriter)
		stdoutReader = io.TeeReader(stdoutReader, call.stdout)
	}
	cmd.SetStderr(stderrWriter)
	if err := cmd.Start(); err != nil {
		_ = stdoutWriter.Close()
		_ = stdout.Close()
		if call != nil {
			call.finish(err, procCtx.Err())
		}
		cancel()
		return nil, fmt.Errorf("start assertion helper: %w", err)
	}

	lease := &execPowerAssertionLease{
		cancel:      cancel,
		done:        make(chan error, 1),
		processDone: make(chan struct{}),
	}
	acquired := make(chan struct{}, 1)
	scannerDone := make(chan struct{})
	var readErr error
	go func() {
		defer close(scannerDone)
		defer stdout.Close()
		scanner := bufio.NewScanner(stdoutReader)
		for scanner.Scan() {
			if strings.HasPrefix(scanner.Text(), "ASSERTION_ACQUIRED ") {
				select {
				case acquired <- struct{}{}:
				default:
				}
			}
		}
		readErr = scanner.Err()
		if readErr != nil {
			// 扫描失败后仍排空输出，避免阻塞进程退出。
			_, drainErr := io.Copy(io.Discard, stdoutReader)
			readErr = errors.Join(readErr, drainErr)
		}
	}()

	waitResult := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		_ = stdoutWriter.Close()
		<-scannerDone
		if call != nil {
			if readErr != nil {
				// 读取错误仅影响诊断，不替换真实退出码或工具 stderr。
				call.trace.mu.Lock()
				metadata := make(map[string]any, len(call.record.Metadata)+1)
				for key, value := range call.record.Metadata {
					metadata[key] = value
				}
				metadata["stdout_read_error"] = readErr.Error()
				call.record.Metadata = metadata
				call.trace.mu.Unlock()
			}
			call.finish(err, procCtx.Err())
		}
		waitResult <- err
		lease.done <- err
		close(lease.processDone)
	}()

	timer := time.NewTimer(acquireTimeout)
	defer timer.Stop()
	select {
	case <-acquired:
		return lease, nil
	case err := <-waitResult:
		cancel()
		if err == nil {
			err = errPowerAssertionExited
		}
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = "helper exited before ASSERTION_ACQUIRED"
		}
		return nil, fmt.Errorf("acquire Wi-Fi power assertion: %s: %w", message, err)
	case <-timer.C:
		lease.Release()
		return nil, fmt.Errorf("acquire Wi-Fi power assertion timed out (%s)", acquireTimeout)
	case <-ctx.Done():
		lease.Release()
		return nil, context.Cause(ctx)
	}
}

type wifiPowerAssertionSession struct {
	cancel      context.CancelFunc
	done        chan error
	workerDone  chan struct{}
	releaseOnce sync.Once
	releasing   atomic.Bool
}

func (s *wifiPowerAssertionSession) Done() <-chan error { return s.done }

func (s *wifiPowerAssertionSession) Release() {
	if s == nil {
		return
	}
	s.releaseOnce.Do(func() {
		s.releasing.Store(true)
		s.cancel()
		<-s.workerDone
	})
}

func (app *application) startWiFiPowerAssertion(ctx context.Context, udid string, isNetwork bool) (*wifiPowerAssertionSession, error) {
	if !isNetwork || !app.runtimeConfig.WiFiPowerAssertion {
		return nil, nil
	}
	app.mu.Lock()
	d := &device{UDID: udid, Connection: connectTypeNetwork}
	if err := app.connectionModeAdmissionUnsafe(d); err != nil {
		app.mu.Unlock()
		return nil, err
	}
	releaseConnection := app.retainConnectionTaskUnsafe(d)
	app.mu.Unlock()
	starter := app.powerAssertionStarter
	if starter == nil {
		starter = execPowerAssertionStarter{app: app}
	}
	// assertion_agent 防休眠独立于 netmuxd heartbeat，获取、续租均随 root 退出。
	sessionCtx, cancel := context.WithCancel(ctx)
	stopRoot := context.AfterFunc(app.rootCtx, cancel)
	env := app.networkIdeviceEnvVars()
	first, err := starter.Start(sessionCtx, udid, env)
	if err != nil {
		stopRoot()
		cancel()
		releaseConnection()
		return nil, err
	}

	session := &wifiPowerAssertionSession{
		cancel:     cancel,
		done:       make(chan error, 1),
		workerDone: make(chan struct{}),
	}
	renewInterval := app.powerAssertionRenewInterval
	if renewInterval <= 0 {
		renewInterval = defaultPowerAssertionRenew
	}

	go func() {
		defer close(session.workerDone)
		defer releaseConnection()
		defer stopRoot()
		defer cancel()
		current := first
		defer func() { current.Release() }()
		ticker := time.NewTicker(renewInterval)
		defer ticker.Stop()

		for {
			select {
			case <-sessionCtx.Done():
				return
			case leaseErr := <-current.Done():
				if session.releasing.Load() || sessionCtx.Err() != nil {
					return
				}
				if leaseErr == nil {
					leaseErr = errPowerAssertionExited
				}
				session.done <- leaseErr
				return
			case <-ticker.C:
				next, renewErr := starter.Start(sessionCtx, udid, env)
				if renewErr != nil {
					app.addWarnLog(udid, fmt.Sprintf("event=power_assertion.renew_failed Keeping previous lease error=%v", renewErr))
					continue
				}
				old := current
				current = next
				old.Release()
				app.addInfoLog(udid, "event=power_assertion.renewed")
			}
		}
	}()

	app.addInfoLog(udid, "event=power_assertion.established")
	return session, nil
}

func (app *application) guardWiFiBackupPowerAssertion(
	ctx context.Context,
	cancel context.CancelCauseFunc,
	udid string,
	isNetwork bool,
) (func(), error) {
	session, err := app.startWiFiPowerAssertion(ctx, udid, isNetwork)
	if err != nil {
		return nil, fmt.Errorf("establish Wi-Fi power assertion: %w", err)
	}
	if session == nil {
		return func() {}, nil
	}
	go func() {
		select {
		case assertionErr := <-session.Done():
			if assertionErr == nil {
				assertionErr = errPowerAssertionExited
			}
			cancel(fmt.Errorf("%w: %v", errPowerAssertionLost, assertionErr))
		case <-ctx.Done():
		}
	}()
	return session.Release, nil
}
