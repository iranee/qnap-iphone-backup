package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"iphonebackup/internal/backupstore"
	"os"
	"os/exec"
	"syscall"
	"testing"
)

// This is a real child-side socket gate, not a replacement for the Go gate.
// The second socket only lets fixtures inspect/mutate the prepared directory
// after recvmsg, while the child retains the transferred writer until exit.
func historyBoundaryCommand(t *testing.T, ctx context.Context, args []string, action func(string), command string) *execCmd {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal("socket gate fixtures require python3:", err)
	}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	parent, child := os.NewFile(uintptr(fds[0]), "fixture-parent"), os.NewFile(uintptr(fds[1]), "fixture-child")
	script := `import os,sys,socket,array,subprocess
parent=sys.argv[1]
gated='IOSBK_BACKUP_PREPARE_FD' in os.environ
writer=[]
if gated:
 assert os.environ['IOSBK_BACKUP_PREPARE_FD']=='3'
 assert not os.listdir(parent), 'bootstrap contains source data'
 g=socket.socket(fileno=3)
 g.send(b'R')
 packet,anc,flags,addr=g.recvmsg(65536,socket.CMSG_SPACE(4))
 assert not flags and len(packet)>3 and packet[0]==1 and packet[1] in (0,1) and packet[-1]==0
 parent=packet[2:-1].decode('utf-8')
 assert os.path.isabs(parent) and '\x00' not in parent
 for level,kind,data in anc:
  assert level==socket.SOL_SOCKET and kind==socket.SCM_RIGHTS
  f=array.array('i'); f.frombytes(data); writer.extend(f)
 assert len(writer)==packet[1]
 if writer:
  a=os.fstat(writer[0]); b=os.stat(parent)
  assert (a.st_dev,a.st_ino)==(b.st_dev,b.st_ino), 'writer protects another directory'
 g.close()
f=socket.socket(fileno=4 if gated else 3)
f.send(parent.encode())
assert f.recv(1)==b'A'
f.close()
sys.exit(subprocess.call(['/bin/sh','-c',sys.argv[2]]))
`
	cmd := newExecCmd(ctx, python, "-c", script, args[len(args)-1], command)
	cmd.cmd.ExtraFiles = []*os.File{child}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 65536)
		n, _, _, _, err := syscall.Recvmsg(fds[0], buf, nil, 0)
		if err != nil || n == 0 {
			return
		}
		action(string(buf[:n]))
		_ = syscall.Sendmsg(fds[0], []byte{'A'}, nil, nil, syscall.MSG_NOSIGNAL)
	}()
	shutdown := func() { _ = syscall.Shutdown(fds[0], syscall.SHUT_RDWR) }
	stop := context.AfterFunc(ctx, shutdown)
	go func() { <-cmd.done; shutdown() }()
	t.Cleanup(func() {
		stop()
		shutdown()
		<-done
		_ = parent.Close()
		_ = child.Close()
	})
	return cmd
}

func TestBackupPrepareNoSocketRequestPreservesSource(t *testing.T) {
	for _, script := range []string{
		"print('R'); print('dismiss'); print('Backup Successful.')",
		"import socket; socket.socket(fileno=3).close()",
		"import sys; print('authorization refused'); sys.exit(48)",
	} {
		t.Run(script, func(t *testing.T) {
			a := historyTestApp(t)
			dir := filepath.Join(a.paths.BackupsRoot, "CONTROL")
			writeHistoryBackup(t, dir, "finished", "untouched")
			a.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
				bootstrap := args[len(args)-1]
				if bootstrap == a.paths.BackupsRoot || !strings.Contains(filepath.Base(bootstrap), ".iosbk-bootstrap-") {
					t.Error("source passed before preparation")
				}
				return gatePythonCommand(t, ctx, script)
			}
			if err := a.PerformBackup("CONTROL"); err == nil {
				t.Fatal("tool without R succeeded")
			}
			if len(historyPoints(t, a)) != 0 {
				t.Fatal("source imported before R")
			}
			state, _ := a.backupStorage.deviceState("CONTROL")
			if state.EpochID != "" {
				t.Fatal("history changed before R", state)
			}
			data, err := os.ReadFile(filepath.Join(dir, "payload"))
			if err != nil || string(data) != "untouched" {
				t.Fatal("source modified before request", err)
			}
			assertNoBootstrap(t, a.paths.BackupsRoot)
			if a.buildStatusSnapshot().Devices[0].BackingUp {
				t.Fatal("ownership leaked")
			}
		})
	}
}

func assertNoBootstrap(t *testing.T, directory string) {
	t.Helper()
	entries, err := filepath.Glob(filepath.Join(directory, ".iosbk-bootstrap-*"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary bootstrap leaked: %v %v", entries, err)
	}
}

func TestBackupPrepareOneRequestOneCallbackOneCommand(t *testing.T) {
	for _, mode := range []string{"auto", "full"} {
		t.Run(mode, func(t *testing.T) {
			a := newBackupControlTestApp(t)
			a.cmdRunner = (&mockRunner{}).run
			parent := t.TempDir()
			var copies, commands, transfers atomic.Int32
			a.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
				commands.Add(1)
				if argsHas(args, "--full") != (mode == "full") {
					t.Error("initial request mode changed")
				}
				entries, err := os.ReadDir(args[len(args)-1])
				if err != nil || len(entries) != 0 || args[len(args)-1] == parent {
					t.Error("initial directory not empty bootstrap")
				}
				return historyBoundaryCommand(t, ctx, args, func(actual string) {
					if actual != parent {
						t.Error("wrong prepared parent", actual)
					}
					if copies.Load() != 1 {
						t.Error("transfer before copy")
					}
					transfers.Add(1)
				}, "printf 'Backup Successful.\\n'")
			}
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			err := a.runBackupCommandPrepared(ctx, cancel, "CONTROL", "one", a.paths.BackupsRoot, false, backupRequest{Mode: mode}, func(context.Context) (string, error) {
				copies.Add(1)
				return parent, nil
			})
			if err != nil || copies.Load() != 1 || commands.Load() != 1 || transfers.Load() != 1 {
				t.Fatal(err, copies.Load(), commands.Load(), transfers.Load())
			}
			assertNoBootstrap(t, a.paths.BackupsRoot)
		})
	}
}

func TestBackupPrepareBlocksBeyondPhoneWatchdogAndOwnsLocalProgress(t *testing.T) {
	a := historyTestApp(t)
	a.runtimeConfig.BackupPreparationTimeout = 200 * time.Millisecond
	a.runtimeConfig.BackupAuthorizationTimeout = 200 * time.Millisecond
	a.runtimeConfig.BackupInactivityTimeout = 200 * time.Millisecond
	writeHistoryBackup(t, filepath.Join(a.paths.BackupsRoot, "CONTROL"), "finished", "original")
	job, err := a.beginBackupJob("CONTROL", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	a.backupStorage.slot <- struct{}{}
	done := make(chan error, 1)
	historyCommand(t, a, "finished", "next", 0, nil)
	go func() { done <- a.runBackupJob(job) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		a.mu.RLock()
		p := a.backupProgress["CONTROL"]
		a.mu.RUnlock()
		if p.Local != nil {
			break
		}
		if time.Now().After(deadline) {
			<-a.backupStorage.slot
			t.Fatal("copy did not start after R")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// A delayed native stage must not replace genuine local progress.
	a.applyBackupProgressUpdate("CONTROL", backupProgressUpdate{Phase: "receiving"}, time.Now(), job.id)
	time.Sleep(600 * time.Millisecond)
	a.mu.RLock()
	p := a.backupProgress["CONTROL"]
	a.mu.RUnlock()
	if p.Local == nil || !strings.HasPrefix(p.Phase, "local_") {
		t.Error("native overwrote local stage", p.Phase)
	}
	select {
	case err := <-done:
		t.Error("phone watchdog killed local preparation", err)
	default:
	}
	<-a.backupStorage.slot
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	a.mu.RLock()
	p = a.backupProgress["CONTROL"]
	a.mu.RUnlock()
	if p.Local != nil || p.Phase != "completed" {
		t.Fatal("local progress not cleared", p.Phase)
	}
}

func TestBackupPrepareFailureDoesNotReplyOrTransfer(t *testing.T) {
	a := newBackupControlTestApp(t)
	a.cmdRunner = (&mockRunner{}).run
	var transfer atomic.Bool
	a.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
		return historyBoundaryCommand(t, ctx, args, func(string) { transfer.Store(true) }, "printf 'Backup Successful.\\n'")
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	failure := errors.New("copy failed")
	err := a.runBackupCommandPrepared(ctx, cancel, "CONTROL", "failure", a.paths.BackupsRoot, false, backupRequest{Mode: "auto"}, func(context.Context) (string, error) { return "", failure })
	if !errors.Is(err, failure) || transfer.Load() {
		t.Fatal("failed preparation transmitted", err, transfer.Load())
	}
	assertNoBootstrap(t, a.paths.BackupsRoot)
}

func TestBackupPrepareCancellationWaitsForCallback(t *testing.T) {
	for _, reason := range []string{"user", "root", "tool_exit", "socket_disconnect", "duplicate", "reader_error"} {
		t.Run(reason, func(t *testing.T) {
			a := newBackupControlTestApp(t)
			a.cmdRunner = (&mockRunner{}).run
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			started, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			marker := filepath.Join(t.TempDir(), "trigger")
			script := "import socket,time,os\ng=socket.socket(fileno=3)\ng.send(b'R')\nwhile not os.path.exists(" + fmt.Sprintf("%q", marker) + "): time.sleep(.005)\n"
			switch reason {
			case "tool_exit":
				script += "os._exit(17)\n"
			case "socket_disconnect":
				script += "g.close()\ntime.sleep(30)\n"
			case "duplicate":
				script += "g.send(b'R')\ntime.sleep(30)\n"
			case "reader_error":
				script += "print('force reader failure',flush=True)\ntime.sleep(30)\n"
			default:
				script += "time.sleep(30)\n"
			}
			if reason == "reader_error" {
				closeLog, err := a.startDeviceLog("CONTROL", "cancel", a.paths.BackupsRoot)
				if err != nil {
					t.Fatal(err)
				}
				defer closeLog()
				raw, err := a.activeDeviceLog("CONTROL").rawWriter("STDOUT")
				if err != nil {
					t.Fatal(err)
				}
				raw.file = &runtimeLogFaultFile{WriteCloser: raw.file, writeOnce: true, writeN: 1, writeErr: syscall.ENOSPC}
			}
			a.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd { return gatePythonCommand(t, ctx, script) }
			done := make(chan error, 1)
			go func() {
				done <- a.runBackupCommandPrepared(ctx, cancel, "CONTROL", "cancel", a.paths.BackupsRoot, false, backupRequest{Mode: "auto"}, func(copyCtx context.Context) (string, error) {
					close(started)
					<-copyCtx.Done()
					close(cancelled)
					<-release // Terminal/cleanup must wait even after cancellation.
					return "", context.Cause(copyCtx)
				})
			}()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				cancel(context.DeadlineExceeded)
				close(release)
				t.Fatal("callback not started")
			}
			if reason == "user" {
				cancel(errBackupStoppedByUser)
			} else if reason == "root" {
				cancel(context.Canceled)
			} else {
				if err := os.WriteFile(marker, []byte("go"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-cancelled:
			case <-time.After(3 * time.Second):
				cancel(context.DeadlineExceeded)
				t.Error("copy not cancelled by child/reader failure")
			}
			select {
			case err := <-done:
				t.Error("returned while callback still running", err)
			default:
			}
			close(release)
			select {
			case err := <-done:
				if err == nil {
					t.Error("cancelled copy succeeded")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("callback/reader/socket cleanup deadlocked")
			}
			assertNoBootstrap(t, a.paths.BackupsRoot)
		})
	}
}

func TestBackupPrepareInvalidProtocolAndCapability(t *testing.T) {
	for _, event := range []string{"b'X'", "b'RR'", "b'R'*10000", "b''"} {
		t.Run(event, func(t *testing.T) {
			a := newBackupControlTestApp(t)
			a.cmdRunner = (&mockRunner{}).run
			var copies atomic.Int32
			a.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
				return gatePythonCommand(t, ctx, "import socket\ng=socket.socket(fileno=3)\ng.send("+event+")\ng.close()")
			}
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			err := a.runBackupCommandPrepared(ctx, cancel, "CONTROL", "invalid", a.paths.BackupsRoot, false, backupRequest{Mode: "auto"}, func(context.Context) (string, error) { copies.Add(1); return a.paths.BackupsRoot, nil })
			if err == nil || copies.Load() != 0 {
				t.Fatal("invalid event reached copy", err, copies.Load())
			}
		})
	}
	a := newBackupControlTestApp(t)
	a.cmdRunner = func(context.Context, string, []string, []string) ([]byte, error) {
		return []byte("no prepare capability"), nil
	}
	a.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
		t.Error("unsupported tool started")
		return newExecCmd(ctx, "/bin/false")
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	err := a.runBackupCommandPrepared(ctx, cancel, "CONTROL", "unsupported", a.paths.BackupsRoot, false, backupRequest{Mode: "auto"}, func(context.Context) (string, error) { t.Error("unsupported tool prepared history"); return "", nil })
	if err == nil || !strings.Contains(err.Error(), backupPrepareCapability) {
		t.Fatal("missing capability not explicit", err)
	}
}

func TestBackupPrepareWriterFDProtectsWorkAfterParentRelease(t *testing.T) {
	a := historyTestApp(t)
	job, err := a.beginBackupJob("CONTROL", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer a.finishBackupJob(job, context.Canceled)
	run, err := a.prepareBackupHistory(job, a.paths.BackupsRoot)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(job.ctx)
	defer cancel(nil)
	gate, err := newBackupPreparationGate(ctx, cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.close()
	activity := &backupActivity{last: time.Now(), phase: "preparing"}
	marker := filepath.Join(t.TempDir(), "received")
	script := "import socket,array,os,time\ng=socket.socket(fileno=3)\ng.send(b'R')\np,a,f,_=g.recvmsg(65536,socket.CMSG_SPACE(4))\nassert p[1]==1 and len(a)==1\nfd=array.array('i'); fd.frombytes(a[0][2]); assert len(fd)==1\nx=os.fstat(fd[0]); y=os.stat(p[2:-1].decode()); assert (x.st_dev,x.st_ino)==(y.st_dev,y.st_ino)\nopen(" + fmt.Sprintf("%q", marker) + ",'w').close()\ng.close()\ntime.sleep(30)\n"
	cmd := gatePythonCommand(t, ctx, script)
	cmd.cmd.ExtraFiles = []*os.File{gate.child}
	cmd.SetGracefulCancel(100 * time.Millisecond)
	go gate.serve(a, "CONTROL", job.id, activity, func(context.Context) (string, error) { return run.work.Parent, nil })
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = gate.child.Close()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel(context.DeadlineExceeded)
			t.Fatal("child did not receive writer")
		}
		time.Sleep(5 * time.Millisecond)
	}
	<-gate.done
	gate.releaseWriter() // Simulate disappearance of the parent's descriptor.
	if err := run.store.AbortWork(context.Background(), run.work.ID); !errors.Is(err, backupstore.ErrBusy) {
		t.Error("child writer failed to protect work", err)
	}
	cancel(context.Canceled)
	_ = cmd.Wait()
	if err := run.store.AbortWork(context.Background(), run.work.ID); err != nil {
		t.Fatal("writer not released at child exit", err)
	}
}

func TestBackupPrepareRealJobStopAndRootCancellationReleaseResources(t *testing.T) {
	for _, reason := range []string{"user", "root", "tool_exit"} {
		t.Run(reason, func(t *testing.T) {
			a := historyTestApp(t)
			root, shutdown := context.WithCancel(context.Background())
			defer shutdown()
			a.rootCtx = root
			writeHistoryBackup(t, filepath.Join(a.paths.BackupsRoot, "CONTROL"), "finished", "original")
			job, err := a.beginBackupJob("CONTROL", "", "", false)
			if err != nil {
				t.Fatal(err)
			}
			a.backupStorage.slot <- struct{}{}
			held := true
			defer func() {
				if held {
					<-a.backupStorage.slot
				}
			}()
			trigger := filepath.Join(t.TempDir(), "exit")
			if reason == "tool_exit" {
				a.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
					return gatePythonCommand(t, ctx, "import socket,os,time\ng=socket.socket(fileno=3)\ng.send(b'R')\nwhile not os.path.exists("+fmt.Sprintf("%q", trigger)+"):time.sleep(.005)\nos._exit(19)")
				}
			} else {
				historyCommand(t, a, "finished", "must not transfer", 0, nil)
			}
			done := make(chan error, 1)
			go func() { done <- a.runBackupJob(job) }()
			deadline := time.Now().Add(3 * time.Second)
			for {
				a.mu.RLock()
				p := a.backupProgress["CONTROL"]
				a.mu.RUnlock()
				if p.Local != nil {
					break
				}
				if time.Now().After(deadline) {
					shutdown()
					t.Fatal("history did not queue after R")
				}
				time.Sleep(5 * time.Millisecond)
			}
			switch reason {
			case "user":
				if err := a.stopBackup("CONTROL", job.id); err != nil {
					t.Fatal(err)
				}
			case "root":
				shutdown()
			case "tool_exit":
				if err := os.WriteFile(trigger, []byte("exit"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-done:
				if err == nil || reason == "user" && !errors.Is(err, errBackupStoppedByUser) || reason == "root" && !errors.Is(err, context.Canceled) {
					t.Fatal("wrong cancellation result", reason, err)
				}
			case <-time.After(5 * time.Second):
				shutdown()
				t.Fatal("real preparation was not cancelled")
			}
			<-a.backupStorage.slot
			held = false
			if a.buildStatusSnapshot().Devices[0].BackingUp || !a.backupSem.tryAcquire() {
				t.Fatal("job resources leaked")
			}
			a.backupSem.release()
			if len(historyPoints(t, a)) != 0 {
				t.Fatal("cancelled preparation published a point")
			}
			data, err := os.ReadFile(filepath.Join(a.paths.BackupsRoot, "CONTROL", "payload"))
			if err != nil || string(data) != "original" {
				t.Fatal("cancelled migration destroyed source", err)
			}
			assertNoBootstrap(t, a.paths.BackupsRoot)
		})
	}
}

type blockingBackupRawFile struct {
	io.WriteCloser
	once             sync.Once
	entered, release chan struct{}
}

func (f *blockingBackupRawFile) Write(p []byte) (int, error) {
	f.once.Do(func() { close(f.entered); <-f.release })
	return f.WriteCloser.Write(p)
}

func TestBackupPrepareParentWriterHeldUntilChildExitAndOutputDrained(t *testing.T) {
	a := historyTestApp(t)
	job, err := a.beginBackupJob("CONTROL", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer a.finishBackupJob(job, context.Canceled)
	closeLog, err := a.startDeviceLog("CONTROL", job.id, a.paths.BackupsRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLog()
	raw, err := a.activeDeviceLog("CONTROL").rawWriter("STDOUT")
	if err != nil {
		t.Fatal(err)
	}
	blocked := &blockingBackupRawFile{WriteCloser: raw.file, entered: make(chan struct{}), release: make(chan struct{})}
	raw.file = blocked
	created := make(chan *execCmd, 1)
	a.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
		cmd := historyBoundaryCommand(t, ctx, args, func(string) {}, "printf 'Backup Successful.\\n'")
		created <- cmd
		return cmd
	}
	prepared := make(chan *backupHistoryRun, 1)
	done := make(chan error, 1)
	go func() {
		done <- a.runBackupCommandPrepared(job.ctx, job.cancel, "CONTROL", job.id, a.paths.BackupsRoot, false, job.request, func(context.Context) (string, error) {
			run, err := a.prepareBackupHistory(job, a.paths.BackupsRoot)
			if err != nil {
				return "", err
			}
			prepared <- run
			return run.work.Parent, nil
		})
	}()
	cmd := <-created
	run := <-prepared
	select {
	case <-blocked.entered:
	case <-time.After(3 * time.Second):
		job.cancel(context.DeadlineExceeded)
		close(blocked.release)
		t.Fatal("output reader did not block")
	}
	select {
	case <-cmd.done:
	case <-time.After(3 * time.Second):
		job.cancel(context.DeadlineExceeded)
		close(blocked.release)
		t.Fatal("child did not exit before reader drained")
	}
	if err := run.store.AbortWork(context.Background(), run.work.ID); !errors.Is(err, backupstore.ErrBusy) {
		t.Error("parent writer released before output drain", err)
	}
	select {
	case err := <-done:
		t.Error("command returned before output drain", err)
	default:
	}
	close(blocked.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := run.store.AbortWork(context.Background(), run.work.ID); err != nil {
		t.Fatal("parent writer leaked after output drain", err)
	}
}

func TestBackupPrepareRejectsAncillaryFD(t *testing.T) {
	a := newBackupControlTestApp(t)
	a.cmdRunner = (&mockRunner{}).run
	var copies atomic.Int32
	a.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
		return gatePythonCommand(t, ctx, "import socket,array,os,time\ng=socket.socket(fileno=3)\nf=os.open('/dev/null',os.O_RDONLY)\ng.sendmsg([b'R'],[(socket.SOL_SOCKET,socket.SCM_RIGHTS,array.array('i',[f]))])\ntime.sleep(30)")
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	err := a.runBackupCommandPrepared(ctx, cancel, "CONTROL", "rights", a.paths.BackupsRoot, false, backupRequest{Mode: "auto"}, func(context.Context) (string, error) { copies.Add(1); return a.paths.BackupsRoot, nil })
	if err == nil || copies.Load() != 0 || !strings.Contains(err.Error(), "invalid backup preparation event") {
		t.Fatal("ancillary descriptor accepted", err, copies.Load())
	}
}

func TestBackupPrepareSendFailureCancelsSession(t *testing.T) {
	a := newBackupControlTestApp(t)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	gate, err := newBackupPreparationGate(ctx, cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.close()
	activity := &backupActivity{phase: "preparing", last: time.Now()}
	go gate.serve(a, "CONTROL", "send-failed", activity, func(context.Context) (string, error) {
		// Force the actual sendmsg path to fail without changing production code.
		_ = syscall.Shutdown(int(gate.parent.Fd()), syscall.SHUT_WR)
		return a.paths.BackupsRoot, nil
	})
	if err := syscall.Sendmsg(int(gate.child.Fd()), []byte{'R'}, nil, nil, 0); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gate.done:
	case <-time.After(3 * time.Second):
		cancel(context.DeadlineExceeded)
		t.Fatal("send failure deadlocked")
	}
	if gate.ready || gate.err == nil || !strings.Contains(gate.err.Error(), "send backup preparation") {
		t.Fatal("sendmsg failure did not abort", gate.err)
	}
	if context.Cause(ctx) == nil {
		t.Fatal("send failure did not cancel session")
	}
}

func TestBackupPrepareRestoresPhoneWatchdogAfterReply(t *testing.T) {
	a := newBackupControlTestApp(t)
	a.cmdRunner = (&mockRunner{}).run
	a.runtimeConfig.BackupPreparationTimeout = 200 * time.Millisecond
	a.runtimeConfig.BackupInactivityTimeout = 200 * time.Millisecond
	a.runtimeConfig.BackupAuthorizationTimeout = 200 * time.Millisecond
	a.backupCommand = func(ctx context.Context, _ string, args ...string) *execCmd {
		return historyBoundaryCommand(t, ctx, args, func(string) {}, "trap 'exit 1' INT; while :; do printf 'ordinary log R dismiss\\n'; sleep .02; done")
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	err := a.runBackupCommandPrepared(ctx, cancel, "CONTROL", "restore-watchdog", a.paths.BackupsRoot, false, backupRequest{Mode: "auto"}, func(ctx context.Context) (string, error) {
		select {
		case <-time.After(400 * time.Millisecond):
			return a.paths.BackupsRoot, nil
		case <-ctx.Done():
			return "", context.Cause(ctx)
		}
	})
	if !errors.Is(err, errBackupStalled) || !strings.Contains(err.Error(), "waiting_device") {
		t.Fatal("phone watchdog not resumed after local preparation", err)
	}
	assertNoBootstrap(t, a.paths.BackupsRoot)
}

func TestBackupPreparePreservesNativeLockedDiagnosisBeforeRequest(t *testing.T) {
	a := historyTestApp(t)
	a.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
		return newExecCmd(ctx, "/bin/sh", "-c", "printf 'ErrorCode 208: Device locked (MBErrorDomain/208)\\n'; exit 48")
	}
	err := a.PerformBackup("CONTROL")
	if err == nil || a.buildStatusSnapshot().Devices[0].LastBackupErrorCode != "device_locked" {
		t.Fatal("gate masked native device locked diagnosis", err)
	}
	state, _ := a.backupStorage.deviceState("CONTROL")
	if state.EpochID != "" {
		t.Fatal("locked device reached preparation")
	}
}

func TestBackupPrepareDuplicateAtToolExitIsNotSuccess(t *testing.T) {
	for i := 0; i < 12; i++ {
		a := newBackupControlTestApp(t)
		a.cmdRunner = (&mockRunner{}).run
		var copies atomic.Int32
		a.backupCommand = func(ctx context.Context, _ string, _ ...string) *execCmd {
			return gatePythonCommand(t, ctx, "import socket,os\ng=socket.socket(fileno=3)\ng.send(b'R')\nassert g.recv(65536)\ng.send(b'R')\nprint('Backup Successful.',flush=True)\nos._exit(0)")
		}
		ctx, cancel := context.WithCancelCause(context.Background())
		err := a.runBackupCommandPrepared(ctx, cancel, "CONTROL", "duplicate-exit", a.paths.BackupsRoot, false, backupRequest{Mode: "auto"}, func(context.Context) (string, error) { copies.Add(1); return a.paths.BackupsRoot, nil })
		cancel(nil)
		if err == nil || copies.Load() != 1 || !strings.Contains(err.Error(), "duplicate backup preparation") {
			t.Fatal("duplicate racing tool exit hidden", err, copies.Load())
		}
	}
}

func gatePythonCommand(t *testing.T, ctx context.Context, script string) *execCmd {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(fmt.Errorf("socket gate tests require python3: %w", err))
	}
	return newExecCmd(ctx, python, "-c", script)
}
