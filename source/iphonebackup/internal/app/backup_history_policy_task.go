package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"iphonebackup/internal/backupstore"
	"iphonebackup/internal/i18n"
)

type historyPolicyRun struct {
	Progress      *backupLocalProgress `json:"progress,omitempty"`
	ID            string               `json:"id,omitempty"`
	State         string               `json:"state"`
	Phase         string               `json:"phase,omitempty"`
	ErrorCode     string               `json:"error_code,omitempty"`
	SettingsSaved bool                 `json:"settings_saved"`
	CleanupState  string               `json:"cleanup_state,omitempty"`
	cancel        context.CancelFunc
	done          chan struct{}
	startedAt     time.Time
}

// 状态快照里的历史策略摘要：只在运行中或尚未完成时出现。
type historyPolicyBrief struct {
	Progress  *backupLocalProgress `json:"progress,omitempty"`
	ID        string               `json:"id,omitempty"`
	State     string               `json:"state"` // running | pending
	StartedAt string               `json:"started_at,omitempty"`
}

// historyService 自己会取 app.mu，调用方不得持有 app.mu。
func (app *application) runningHistoryPolicies() map[string]historyPolicyBrief {
	service := app.historyService()
	service.mu.Lock()
	defer service.mu.Unlock()
	var running map[string]historyPolicyBrief
	for udid, run := range service.policies {
		if run == nil || run.State != "running" {
			continue
		}
		if running == nil {
			running = make(map[string]historyPolicyBrief)
		}
		running[udid] = historyPolicyBrief{ID: run.ID, State: "running", Progress: run.Progress, StartedAt: app.formatTimestamp(run.startedAt)}
	}
	return running
}

// 状态只暴露任务结果；目标策略与 pending 标记在配置中持久化，重启后可重试。
func (app *application) historyPolicyStatus(udid string, cfg *backupConfig) historyPolicyRun {
	view := historyPolicyRun{State: "idle"}
	if cfg != nil && cfg.HistoryPolicyPending {
		// 开关已保存，等设备空闲或下次备份开始时切换。
		view.State = "pending"
		view.SettingsSaved, view.CleanupState = true, "pending"
	}
	service := app.historyService()
	service.mu.Lock()
	defer service.mu.Unlock()
	if run := service.policies[udid]; run != nil {
		view.ID, view.State, view.ErrorCode = run.ID, run.State, run.ErrorCode
		view.SettingsSaved, view.CleanupState = run.SettingsSaved, run.CleanupState
		view.Progress, view.Phase = run.Progress, run.Phase
	}
	return view
}

func (app *application) historyPolicyRunning(udid string) bool {
	service := app.historyService()
	service.mu.Lock()
	defer service.mu.Unlock()
	run := service.policies[udid]
	return run != nil && run.State == "running"
}

func historyPolicyErrorCode(err error, fallback string) string {
	var translated *i18n.Error
	switch {
	case errors.As(err, &translated):
		return translated.Code
	case errors.Is(err, backupstore.ErrCapacity), errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return i18n.HistoryCapacity
	case errors.Is(err, os.ErrPermission), errors.Is(err, syscall.EROFS):
		return i18n.HistoryStoragePermission
	default:
		return fallback
	}
}

func (app *application) startHistoryPolicy(requestCtx context.Context, udid string, policy backupstore.Policy, confirmed *historyPolicyPreview) (historyPolicyRun, error) {
	service := app.historyService()
	ctx, cancel := context.WithCancel(app.rootCtx)
	run := &historyPolicyRun{ID: newBackupSessionID(), State: "running", cancel: cancel, done: make(chan struct{}), startedAt: app.nowTime()}
	service.mu.Lock()
	if service.closed || service.policies[udid] != nil && service.policies[udid].State == "running" {
		service.mu.Unlock()
		cancel()
		return historyPolicyRun{}, backupstore.ErrBusy
	}
	service.policies[udid] = run
	service.mu.Unlock()
	work, err := app.prepareHistoryPolicyChange(requestCtx, udid, policy, confirmed)
	if err != nil {
		service.mu.Lock()
		delete(service.policies, udid)
		close(run.done)
		service.mu.Unlock()
		cancel()
		return historyPolicyRun{}, err
	}
	work.job.ctx = ctx
	work.job.id = run.ID
	service.mu.Lock()
	run.SettingsSaved, run.CleanupState = true, "pending"
	service.mu.Unlock()
	go func() {
		defer cancel()
		app.addInfoLog(udid, fmt.Sprintf("event=backup.history_policy_started job_id=%s enabled=%t count=%d", run.ID, policy.Enabled, policy.Count))
		err := app.runHistoryPolicy(work)
		if err != nil {
			app.addWarnLog(udid, fmt.Sprintf("event=backup.history_policy_failed job_id=%s error=%v", run.ID, err))
		} else {
			app.addInfoLog(udid, fmt.Sprintf("event=backup.history_policy_completed job_id=%s", run.ID))
		}
		service.mu.Lock()
		run.CleanupState = work.job.historyCleanup
		if run.CleanupState == "" {
			run.CleanupState = "not_needed"
		}
		run.State = "succeeded"
		if err != nil {
			run.State, run.ErrorCode = "failed", historyPolicyErrorCode(err, i18n.HistoryUnavailable)
			if errors.Is(err, errHistoryImport) {
				run.Phase = "import"
			}
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				run.State = "interrupted"
			}
		}
		close(run.done)
		service.mu.Unlock()
		app.broadcastStatus()
	}()
	return historyPolicyRun{ID: run.ID, State: "running", SettingsSaved: true, CleanupState: "pending"}, nil
}
