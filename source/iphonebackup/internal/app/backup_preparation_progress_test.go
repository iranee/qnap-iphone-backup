package app

import (
	"context"
	"errors"
	"iphonebackup/internal/backupstore"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestHistoryPreparationHasLocalPhaseAfterPhoneCommand(t *testing.T) {
	a := historyTestApp(t)
	historyCommand(t, a, "finished", "base", 0, nil)
	if err := a.PerformBackup("CONTROL"); err != nil {
		t.Fatal(err)
	}
	job, err := a.beginBackupJob("CONTROL", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	a.backupStorage.slot <- struct{}{}
	done := make(chan error, 1)
	started := make(chan struct{}, 1)
	command := a.backupCommand
	a.backupCommand = func(ctx context.Context, name string, args ...string) *execCmd {
		started <- struct{}{}
		return command(ctx, name, args...)
	}
	go func() { done <- a.runBackupJob(job) }()
	deadline := time.Now().Add(2 * time.Second)
	seen := false
	for time.Now().Before(deadline) {
		snapshot := a.buildStatusSnapshot()
		for _, d := range snapshot.Devices {
			if d.UDID == "CONTROL" && d.BackupProgress != nil && d.BackupProgress.Phase == "local_waiting" {
				seen = true
			}
		}
		if seen {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-started:
	default:
		t.Error("local preparation started before the phone command/socket gate")
	}
	if !seen {
		t.Error("waiting local I/O has no distinct phase")
	}
	if err = a.stopBackup("CONTROL", job.id); err != nil {
		t.Error(err)
	}
	<-a.backupStorage.slot
	<-done
}

func TestHistoryPreparationAutomaticDeadlinePolicy(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		automatic, pendingPolicy bool
		stop                     string
	}{
		{name: "automatic_complete", automatic: true},
		{name: "automatic_user_stop", automatic: true, stop: "user"},
		{name: "automatic_root_stop", automatic: true, stop: "root"},
		{name: "automatic_pending_policy", automatic: true, pendingPolicy: true},
		{name: "manual_deadline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := historyTestApp(t)
				root, shutdown := context.WithCancel(context.Background())
				defer shutdown()
				a.rootCtx = root
				a.configs["CONTROL"].AutoBackupEnabled = true
				writeHistoryBackup(t, filepath.Join(a.paths.BackupsRoot, "CONTROL"), "finished", "original")
				a.configs["CONTROL"].HistoryPolicyPending = tc.pendingPolicy
				job, err := a.beginBackupJob("CONTROL", "", "", tc.automatic)
				if err != nil {
					t.Fatal(err)
				}
				a.backupStorage.slot <- struct{}{}
				held := true
				done, finished := make(chan error, 1), make(chan struct{})
				go func() {
					defer close(finished)
					run, err := a.prepareBackupHistory(job, a.paths.BackupsRoot)
					if run != nil && run.work.ID != "" {
						err = errors.Join(err, run.store.AbortWork(context.Background(), run.work.ID))
					}
					a.finishBackupJob(job, err)
					done <- err
				}()
				defer func() {
					shutdown()
					if held {
						<-a.backupStorage.slot
					}
					<-finished
				}()
				synctest.Wait() // The real preparation is now queued on the shared I/O slot.
				select {
				case err := <-done:
					t.Fatalf("preparation did not wait for local I/O: %v", err)
				default:
				}
				time.Sleep(historyIOTimeout + time.Hour)
				synctest.Wait()
				if !tc.automatic {
					select {
					case err := <-done:
						if !errors.Is(err, context.DeadlineExceeded) {
							t.Fatalf("manual preparation lost deadline: %v", err)
						}
					default:
						t.Fatal("manual preparation exceeded six-hour limit")
					}
				} else {
					select {
					case err := <-done:
						t.Fatalf("automatic preparation expired at six hours: %v", err)
					default:
					}
					if job.ctx.Err() != nil {
						t.Fatal("automatic job cancelled before explicit stop", job.ctx.Err())
					}
					switch tc.stop {
					case "user":
						if err := a.stopBackup("CONTROL", job.id); err != nil {
							t.Fatal(err)
						}
					case "root":
						shutdown()
					}
					<-a.backupStorage.slot
					held = false
					err := <-done
					if tc.stop == "" && err != nil || tc.stop != "" && !errors.Is(err, context.Canceled) {
						t.Fatalf("unexpected preparation result after release/stop: %v", err)
					}
					if tc.stop == "user" && !errors.Is(context.Cause(job.ctx), errBackupStoppedByUser) {
						t.Fatal("user cancellation cause lost", context.Cause(job.ctx))
					}
					if tc.stop == "" && a.configs["CONTROL"].HistoryPolicyPending {
						t.Fatal("automatic pending policy was not completed")
					}
				}
				<-finished
				if a.buildStatusSnapshot().Devices[0].BackingUp {
					t.Fatal("preparation retained device ownership")
				}
				if !a.backupSem.tryAcquire() {
					t.Fatal("preparation did not release backup capacity")
				}
				a.backupSem.release()
			})
		})
	}
}

func TestHistoryPreparationDeadlineCountsIdleTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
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
		done, finished := make(chan error, 1), make(chan struct{})
		go func() {
			defer close(finished)
			run, err := a.prepareBackupHistory(job, a.paths.BackupsRoot)
			if run != nil && run.work.ID != "" {
				err = errors.Join(err, run.store.AbortWork(context.Background(), run.work.ID))
			}
			a.finishBackupJob(job, err)
			done <- err
		}()
		defer func() { <-a.backupStorage.slot; <-finished }()
		synctest.Wait()
		// 持续有进展的大备份复制可以超过六小时。
		for i := int64(1); i <= 9; i++ {
			time.Sleep(time.Hour)
			a.reportHistoryPreparation(job, backupstore.CopyReport{Phase: "copying", Bytes: i << 30, Files: i})
			synctest.Wait()
			select {
			case err := <-done:
				t.Fatalf("progressing preparation stopped after %d hours: %v", i, err)
			default:
			}
		}
		time.Sleep(historyIOTimeout + time.Minute)
		synctest.Wait()
		select {
		case err := <-done:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("stalled preparation ended with %v", err)
			}
		default:
			t.Fatal("stalled preparation was not stopped")
		}
	})
}

func TestHistoryPolicyPreparationReportsLocalProgress(t *testing.T) {
	a := historyTestApp(t)
	a.configs["CONTROL"].History = backupstore.Policy{Count: 3}
	writeHistoryBackup(t, filepath.Join(a.paths.BackupsRoot, "CONTROL"), "finished", "legacy")
	a.backupStorage.slot <- struct{}{}
	op, err := a.startHistoryPolicy(context.Background(), "CONTROL", backupstore.Policy{Enabled: true, Count: 3}, nil)
	if err != nil {
		<-a.backupStorage.slot
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	seen := false
	for time.Now().Before(deadline) {
		a.mu.RLock()
		cfg := cloneBackupConfig(a.configs["CONTROL"])
		a.mu.RUnlock()
		status := a.historyPolicyStatus("CONTROL", cfg)
		if status.ID == op.ID && status.Progress != nil && status.Progress.Phase == "waiting" {
			seen = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	service := a.historyService()
	service.mu.Lock()
	run := service.policies["CONTROL"]
	run.cancel()
	service.mu.Unlock()
	<-a.backupStorage.slot
	<-run.done
	if !seen {
		t.Fatal("policy migration did not expose local waiting phase")
	}
}
