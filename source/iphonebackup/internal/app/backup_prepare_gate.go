package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const backupPrepareCapability = "IOSBACKUP_BACKUP_PREPARE_V1"

type backupPreparedCallback func(context.Context) (string, error)

// 只读取准备状态，不在设备进入文件交互前恢复或迁移旧数据。
func (app *application) backupNeedsPreparation(job *backupJob) (bool, error) {
	if job.config.History.Enabled || job.config.HistoryPolicyPending {
		return true, nil
	}
	app.mu.RLock()
	m := app.backupStorage
	app.mu.RUnlock()
	if m == nil {
		return false, nil
	}
	state, err := m.deviceState(job.udid)
	return state.EpochID != "", err
}

func (app *application) requireBackupPreparation(ctx context.Context) error {
	output, err := app.runIdeviceCmdBoundedEnv(ctx, cmdKindShort, nil, nil, cmdIdevicebackup2, "--version")
	if err != nil {
		return fmt.Errorf("backup preparation capability probe failed: %w", err)
	}
	for _, line := range strings.Split(string(output), "\n") {
		if strings.TrimSpace(line) == backupPrepareCapability {
			return nil
		}
	}
	return fmt.Errorf("backup tool lacks required capability %s", backupPrepareCapability)
}

type backupPreparationGate struct {
	parent, child    *os.File
	ctx              context.Context
	stop             context.CancelCauseFunc
	cancelJob        context.CancelCauseFunc
	done, readerDone chan struct{}
	mu               sync.Mutex
	ready            bool
	err              error
	releaseWriter    func()
}

func newBackupPreparationGate(ctx context.Context, cancel context.CancelCauseFunc) (*backupPreparationGate, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("create backup preparation socket: %w", err)
	}
	ctx, stop := context.WithCancelCause(ctx)
	return &backupPreparationGate{parent: os.NewFile(uintptr(fds[0]), "backup-prepare-parent"), child: os.NewFile(uintptr(fds[1]), "backup-prepare-child"), ctx: ctx, stop: stop, cancelJob: cancel, done: make(chan struct{}), readerDone: make(chan struct{})}, nil
}

func (g *backupPreparationGate) fail(err error) {
	g.mu.Lock()
	g.err = errors.Join(g.err, err)
	g.mu.Unlock()
	// 历史准备使用任务 context，必须一起取消才能收束在途复制。
	g.cancelJob(err)
	g.stop(err)
}

func (g *backupPreparationGate) serve(app *application, udid, sessionID string, activity *backupActivity, prepare backupPreparedCallback) {
	defer close(g.done)
	shutdownDone := make(chan struct{})
	stopShutdown := context.AfterFunc(g.ctx, func() {
		defer close(shutdownDone)
		_ = syscall.Shutdown(int(g.parent.Fd()), syscall.SHUT_RDWR)
	})
	defer func() {
		if !stopShutdown() {
			<-shutdownDone // Do not close/reuse the fd while shutdown is in flight.
		}
	}()
	events := make(chan error, 1)
	go func() {
		defer close(g.readerDone)
		for {
			payload := make([]byte, 2)
			oob := make([]byte, syscall.CmsgSpace(4))
			n, control, flags, _, err := syscall.Recvmsg(int(g.parent.Fd()), payload, oob, 0)
			if err == syscall.EINTR {
				continue
			}
			if control != 0 {
				messages, _ := syscall.ParseSocketControlMessage(oob[:control])
				for _, message := range messages {
					fds, _ := syscall.ParseUnixRights(&message)
					for _, fd := range fds {
						_ = syscall.Close(fd)
					}
				}
			}
			if err == nil {
				if n == 0 {
					err = io.EOF
				} else if n != 1 || payload[0] != 'R' || control != 0 || flags&(syscall.MSG_TRUNC|syscall.MSG_CTRUNC) != 0 {
					err = errors.New("invalid backup preparation event (expected one R packet without descriptors)")
				}
			}
			select {
			case events <- err:
			case <-g.ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() {
		g.stop(context.Canceled)
		_ = syscall.Shutdown(int(g.parent.Fd()), syscall.SHUT_RDWR)
		<-g.readerDone
	}()
	select {
	case err := <-events:
		if err != nil {
			g.fail(fmt.Errorf("backup preparation gate before request: %w", err))
			return
		}
	case <-g.ctx.Done():
		return
	}
	if err := context.Cause(g.ctx); err != nil {
		return
	}
	activity.publicationMu.Lock()
	activity.mu.Lock()
	activity.localPreparation = true
	activity.mu.Unlock()
	activity.publicationMu.Unlock()
	result := make(chan struct {
		parent string
		err    error
	}, 1)
	go func() {
		parent, err := invokeBackupPreparation(g.ctx, prepare)
		result <- struct {
			parent string
			err    error
		}{parent, err}
	}()
	var parent string
	select {
	case r := <-result:
		parent = r.parent
		if r.err != nil {
			g.fail(r.err)
			return
		}
	case err := <-events:
		if err == nil {
			err = errors.New("duplicate backup preparation request")
		}
		g.fail(fmt.Errorf("backup preparation gate during local preparation: %w", err))
		<-result
		return
	case <-g.ctx.Done():
		g.cancelJob(context.Cause(g.ctx))
		<-result
		return
	}
	if err := context.Cause(g.ctx); err != nil {
		return
	}
	select {
	case err := <-events:
		if err == nil {
			err = errors.New("duplicate backup preparation request")
		}
		g.fail(err)
		return
	default:
	}
	if !filepath.IsAbs(parent) || !utf8.ValidString(parent) || strings.ContainsRune(parent, 0) {
		g.fail(errors.New("backup preparation returned invalid absolute UTF-8 parent"))
		return
	}
	parent = filepath.Clean(parent)
	info, err := os.Stat(parent)
	if err != nil || !info.IsDir() {
		g.fail(fmt.Errorf("backup preparation parent is not a directory: %s: %v", parent, err))
		return
	}
	writerCtx, release, err := app.historyWorkWriterContext(g.ctx, udid, parent)
	if err != nil {
		g.fail(err)
		return
	}
	g.releaseWriter = release // Released only after process exit AND all output readers.
	packet := append([]byte{1, 0}, []byte(parent)...)
	packet = append(packet, 0)
	var rights []byte
	if writer := historyWorkWriter(writerCtx); writer != nil {
		packet[1] = 1
		rights = syscall.UnixRights(int(writer.Fd()))
	}
	g.mu.Lock()
	if err = context.Cause(g.ctx); err == nil {
		// 目录和锁发送成功后才恢复手机超时，复制不充当手机活动。
		activity.publicationMu.Lock()
		activity.mu.Lock()
		err = syscall.Sendmsg(int(g.parent.Fd()), packet, rights, nil, syscall.MSG_NOSIGNAL|syscall.MSG_DONTWAIT)
		if err == nil {
			g.ready = true
			at := time.Now()
			activity.phase, activity.last, activity.phaseStarted = "waiting_device", at, at
			app.finishBackupLocalPreparation(udid, sessionID, at)
			activity.localPreparation = false
		}
		activity.mu.Unlock()
		activity.publicationMu.Unlock()
	}
	g.mu.Unlock()
	if err != nil {
		g.fail(fmt.Errorf("send backup preparation directory and writer: %w", err))
		return
	}
	// 接受响应后的 EOF 正常；多余数据一律失败，不重试授权。
	select {
	case err := <-events:
		if err != io.EOF {
			if err == nil {
				err = errors.New("duplicate backup preparation request")
			}
			g.fail(err)
		}
	case <-g.ctx.Done():
	}
}

func invokeBackupPreparation(ctx context.Context, prepare backupPreparedCallback) (parent string, err error) {
	defer func() {
		if r := recover(); r != nil {
			parent, err = "", fmt.Errorf("backup preparation callback panic: %v", r)
		}
	}()
	return prepare(ctx)
}

func (g *backupPreparationGate) commandExited(err error) {
	g.mu.Lock()
	ready := g.ready
	g.mu.Unlock()
	if !ready {
		if err == nil {
			err = errors.New("backup tool exited before preparation gate completed")
		}
		g.fail(err)
	} else {
		// Drain any already queued packet before accepting success; cancelling
		// the reader here could hide a duplicate/illegal event racing tool exit.
		// Shutdown also wakes it if a descendant retained the socket peer.
		_ = syscall.Shutdown(int(g.parent.Fd()), syscall.SHUT_RD)
	}
}

func (g *backupPreparationGate) close() {
	g.stop(context.Canceled)
	_ = g.child.Close()
	_ = g.parent.Close()
	if g.releaseWriter != nil {
		g.releaseWriter()
	}
}

func (app *application) finishBackupLocalPreparation(udid, sessionID string, at time.Time) {
	app.mu.Lock()
	if job := app.backupJobs[udid]; job != nil && job.id == sessionID && !job.finished {
		p := app.backupProgress[udid]
		p.Local, p.Phase, p.State, p.UpdatedAt = nil, "waiting_device", backupProgressPreparing, app.inDeploymentTime(at)
		app.backupProgress[udid] = p
	}
	app.mu.Unlock()
	app.recordBackupActivity(sessionID, backupProgressUpdate{Phase: "waiting_device"})
	app.broadcastStatus()
}
