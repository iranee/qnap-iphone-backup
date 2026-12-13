package app

import (
	"context"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type backupProgressState string

const (
	backupProgressPreparing    backupProgressState = "preparing"
	backupProgressRunning      backupProgressState = "running"
	backupProgressReconnecting backupProgressState = "reconnecting"
	backupProgressInterrupted  backupProgressState = "interrupted"
	backupProgressCompleted    backupProgressState = "completed"
	backupProgressFailed       backupProgressState = "failed"
)

type backupTransferProgress struct {
	ReceivedBytes int64 `json:"received_bytes"`
	SentBytes     int64 `json:"sent_bytes"`
	ReceivedFiles int64 `json:"received_files"`
	SentFiles     int64 `json:"sent_files"`
}

func validBackupTransfer(p *backupTransferProgress) bool {
	return p == nil || (p.ReceivedBytes >= 0 && p.SentBytes >= 0 && p.ReceivedFiles >= 0 && p.SentFiles >= 0)
}

func cloneBackupTransfer(p *backupTransferProgress) *backupTransferProgress {
	if p == nil {
		return nil
	}
	copy := *p
	return &copy
}

func backupTransferAdvanced(previous, next *backupTransferProgress) bool {
	return next != nil && validBackupTransfer(next) && (previous == nil ||
		(*next != *previous && next.ReceivedBytes >= previous.ReceivedBytes && next.SentBytes >= previous.SentBytes &&
			next.ReceivedFiles >= previous.ReceivedFiles && next.SentFiles >= previous.SentFiles))
}

func parseBackupTransferLine(line string) *backupTransferProgress {
	fields := strings.Fields(line)
	if len(fields) != 6 || fields[0] != "IOSBK_TRANSFER" || fields[1] != "1" {
		return nil
	}
	var values [4]int64
	for i, field := range fields[2:] {
		value, err := strconv.ParseUint(field, 10, 63)
		if err != nil {
			return nil
		}
		values[i] = int64(value)
	}
	return &backupTransferProgress{values[0], values[1], values[2], values[3]}
}

// backupTransferRate 使用本机观测时间和累计字节差；不从文件进度或百分比推算。
// nil 表示没有足够的新鲜样本，只有实际窗口内字节未增长时才返回 0。
type backupTransferRate struct {
	Timestamp             *time.Time `json:"timestamp"`
	ReceiveBytesPerSecond *float64   `json:"receive_bytes_per_second"`
	SendBytesPerSecond    *float64   `json:"send_bytes_per_second"`
}

const (
	backupTransferRateWindow     = time.Second
	backupTransferRateStaleAfter = 5 * time.Second
)

type backupProgress struct {
	Transfer           *backupTransferProgress
	TransferRate       backupTransferRate
	transferSample     backupTransferProgress
	transferSampleAt   time.Time
	transferObservedAt time.Time
	Local              *backupLocalProgress
	State              backupProgressState
	Phase              string
	OverallPercent     *float64
	CurrentFilePercent *float64
	CurrentBytes       *int64
	CurrentTotalBytes  *int64
	UpdatedAt          time.Time
	LastActivityAt     time.Time
}

// backupProgressUpdate 只包含一行输出能够确认的事实。文件路径不会进入结构化状态，
// 避免通过状态接口暴露照片、应用或其他私有目录名称。
type backupProgressUpdate struct {
	Transfer           *backupTransferProgress
	LastActivityAt     time.Time
	Phase              string
	OverallPercent     *float64
	CurrentFilePercent *float64
	CurrentBytes       *int64
	CurrentTotalBytes  *int64
}

// sampleTransferRate 只接收有效、单调的累计计数。短间隔输出合并到至少一秒的
// 实际采样窗口；长时间无计数观测后重建基线，不把历史高速带到恢复后的首帧。
func (p *backupProgress) sampleTransferRate(transfer *backupTransferProgress, at time.Time) bool {
	if at.IsZero() || (!p.transferObservedAt.IsZero() && !at.After(p.transferObservedAt)) {
		return false
	}
	reset := p.transferSampleAt.IsZero() || at.Sub(p.transferObservedAt) >= backupTransferRateStaleAfter
	p.transferObservedAt = at
	if reset {
		p.resetTransferRate()
		p.transferObservedAt = at
		p.transferSample, p.transferSampleAt = *transfer, at
		p.TransferRate.Timestamp = &at
		return true
	}
	elapsed := at.Sub(p.transferSampleAt)
	if elapsed < backupTransferRateWindow {
		return false
	}
	receive := float64(transfer.ReceivedBytes-p.transferSample.ReceivedBytes) / elapsed.Seconds()
	send := float64(transfer.SentBytes-p.transferSample.SentBytes) / elapsed.Seconds()
	p.TransferRate = backupTransferRate{Timestamp: &at, ReceiveBytesPerSecond: &receive, SendBytesPerSecond: &send}
	p.transferSample, p.transferSampleAt = *transfer, at
	return true
}

func (p *backupProgress) resetTransferRate() {
	p.TransferRate.ReceiveBytesPerSecond = nil
	p.TransferRate.SendBytesPerSecond = nil
	p.transferSampleAt = time.Time{}
	p.transferObservedAt = time.Time{}
}

// transferRateSnapshot 在读快照时失效陈旧速度；即使工具不再输出，现有状态轮询
// 也会发布 null。时间戳仍是原始观测时间，避免读取接口制造虚假活动。
func (p backupProgress) transferRateSnapshot(at time.Time) backupTransferRate {
	rate := p.TransferRate
	if rate.Timestamp != nil {
		stamp := *rate.Timestamp
		rate.Timestamp = &stamp
	}
	if p.State != backupProgressRunning || rate.Timestamp == nil || at.Before(*rate.Timestamp) || at.Sub(*rate.Timestamp) >= backupTransferRateStaleAfter {
		rate.ReceiveBytesPerSecond, rate.SendBytesPerSecond = nil, nil
	} else {
		rate.ReceiveBytesPerSecond = cloneOptionalFloat64(rate.ReceiveBytesPerSecond)
		rate.SendBytesPerSecond = cloneOptionalFloat64(rate.SendBytesPerSecond)
	}
	return rate
}

const backupProgressBroadcastInterval = 500 * time.Millisecond

var (
	backupOverallProgressRE = regexp.MustCompile(`\bBackup\s+\[[^\]]*\]\s*([0-9]+(?:\.[0-9]+)?)%`)
	backupFileProgressRE    = regexp.MustCompile(`\[[^\]]*\]\s*([0-9]+(?:\.[0-9]+)?)%\s+([0-9]+(?:\.[0-9]+)?)\s*(Bytes|kB|KB|MB|GB)\s*/\s*([0-9]+(?:\.[0-9]+)?)\s*(Bytes|kB|KB|MB|GB)\b`)
	backupDirectionRE       = regexp.MustCompile(`^(Receiving|Sending)\s+\S`)
)

// parseBackupProgressLine 从 idevicebackup2 的规范化输出中提取进度。
// 不认识或数值越界的行直接忽略，不能影响实际备份命令。
func parseBackupProgressLine(line string) (backupProgressUpdate, bool) {
	line = ansiRE.ReplaceAllString(line, "")
	if i := strings.LastIndexByte(line, '\r'); i >= 0 {
		line = line[i+1:]
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return backupProgressUpdate{}, false
	}

	if matches := backupOverallProgressRE.FindStringSubmatch(line); matches != nil {
		percent, ok := parseProgressPercent(matches[1])
		if !ok {
			return backupProgressUpdate{}, false
		}
		return backupProgressUpdate{OverallPercent: &percent}, true
	}

	if matches := backupFileProgressRE.FindStringSubmatch(line); matches != nil {
		percent, ok := parseProgressPercent(matches[1])
		if !ok {
			return backupProgressUpdate{}, false
		}
		current, ok := parseDisplayedBytes(matches[2], matches[3])
		if !ok {
			return backupProgressUpdate{}, false
		}
		total, ok := parseDisplayedBytes(matches[4], matches[5])
		if !ok || current > total {
			return backupProgressUpdate{}, false
		}
		return backupProgressUpdate{
			CurrentFilePercent: &percent,
			CurrentBytes:       &current,
			CurrentTotalBytes:  &total,
		}, true
	}

	if matches := backupDirectionRE.FindStringSubmatch(line); matches != nil {
		return backupProgressUpdate{
			Phase: strings.ToLower(matches[1]),
		}, true
	}

	return backupProgressUpdate{}, false
}

func parseProgressPercent(raw string) (float64, bool) {
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 100 {
		return 0, false
	}
	return value, true
}

func parseDisplayedBytes(raw, unit string) (int64, bool) {
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, false
	}
	multiplier := float64(1)
	switch strings.ToUpper(unit) {
	case "BYTES":
	case "KB":
		multiplier = 1_000
	case "MB":
		multiplier = 1_000_000
	case "GB":
		multiplier = 1_000_000_000
	default:
		return 0, false
	}
	bytes := value * multiplier
	if bytes > math.MaxInt64 {
		return 0, false
	}
	return int64(math.Round(bytes)), true
}

func cloneOptionalFloat64(value *float64) *float64 {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func cloneOptionalInt64(value *int64) *int64 {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func (app *application) startBackupProgress(udid string, at time.Time) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.backupProgress == nil {
		app.backupProgress = make(map[string]backupProgress)
	}
	if app.backupProgressBroadcast == nil {
		app.backupProgressBroadcast = make(map[string]time.Time)
	}
	app.backupProgress[udid] = backupProgress{
		State:     backupProgressPreparing,
		Phase:     "preparing",
		UpdatedAt: app.inDeploymentTime(at),
	}
	app.backupProgressBroadcast[udid] = at
}

// applyBackupProgressUpdate 合并一行输出提供的局部事实。终态不会被迟到的输出协程覆盖。
func (app *application) applyBackupProgressUpdate(udid string, update backupProgressUpdate, at time.Time, sessionIDs ...string) bool {
	app.mu.Lock()
	if len(sessionIDs) > 0 {
		if job := app.backupJobs[udid]; job != nil && job.id != sessionIDs[0] {
			app.mu.Unlock()
			return false
		}
	}

	progress, ok := app.backupProgress[udid]
	if !ok || progress.State == backupProgressCompleted || progress.State == backupProgressFailed || progress.State == backupProgressInterrupted {
		app.mu.Unlock()
		return false
	}

	// The socket gate's real local copy progress owns the presentation until
	// the prepared directory has been handed to the same native session.
	if progress.Local != nil {
		app.mu.Unlock()
		return false
	}
	changed := false
	if update.Transfer != nil && validBackupTransfer(update.Transfer) && (progress.Transfer == nil || *update.Transfer == *progress.Transfer || backupTransferAdvanced(progress.Transfer, update.Transfer)) {
		changed = progress.sampleTransferRate(update.Transfer, at)
	}
	if backupTransferAdvanced(progress.Transfer, update.Transfer) {
		progress.Transfer = cloneBackupTransfer(update.Transfer)
		changed = true
	}
	if !update.LastActivityAt.IsZero() && update.LastActivityAt.After(progress.LastActivityAt) {
		progress.LastActivityAt = app.inDeploymentTime(update.LastActivityAt)
		changed = true
	}
	forceBroadcast := progress.State != backupProgressRunning || (update.Phase != "" && progress.Phase != update.Phase)
	if progress.State != backupProgressRunning {
		progress.State = backupProgressRunning
		changed = true
	}
	if update.Phase != "" && progress.Phase != update.Phase {
		progress.Phase = update.Phase
		changed = true
	}
	if update.OverallPercent != nil && (progress.OverallPercent == nil || *update.OverallPercent >= *progress.OverallPercent) {
		if progress.OverallPercent == nil || *progress.OverallPercent != *update.OverallPercent {
			changed = true
		}
		progress.OverallPercent = cloneOptionalFloat64(update.OverallPercent)
	}
	if update.CurrentFilePercent != nil {
		if progress.CurrentFilePercent == nil || *progress.CurrentFilePercent != *update.CurrentFilePercent {
			changed = true
		}
		progress.CurrentFilePercent = cloneOptionalFloat64(update.CurrentFilePercent)
	}
	if update.CurrentBytes != nil {
		if progress.CurrentBytes == nil || *progress.CurrentBytes != *update.CurrentBytes {
			changed = true
		}
		progress.CurrentBytes = cloneOptionalInt64(update.CurrentBytes)
	}
	if update.CurrentTotalBytes != nil {
		if progress.CurrentTotalBytes == nil || *progress.CurrentTotalBytes != *update.CurrentTotalBytes {
			changed = true
		}
		progress.CurrentTotalBytes = cloneOptionalInt64(update.CurrentTotalBytes)
	}
	if changed {
		progress.UpdatedAt = app.inDeploymentTime(at)
		app.backupProgress[udid] = progress
	}
	lastBroadcast := app.backupProgressBroadcast[udid]
	shouldBroadcast := changed && (forceBroadcast || lastBroadcast.IsZero() || at.Sub(lastBroadcast) >= backupProgressBroadcastInterval)
	if shouldBroadcast {
		app.backupProgressBroadcast[udid] = at
	}
	app.mu.Unlock()

	if shouldBroadcast {
		app.broadcastStatus()
	}
	return shouldBroadcast
}

func (app *application) finishBackupProgress(udid string, err error, at time.Time) {
	app.mu.Lock()
	defer app.mu.Unlock()
	app.finishBackupProgressUnsafe(udid, err, at)
}

// 调用者持有 app.mu，以便终态与任务占用一起提交。
func (app *application) finishBackupProgressUnsafe(udid string, err error, at time.Time) {
	progress, ok := app.backupProgress[udid]
	if !ok {
		return
	}

	progress.resetTransferRate()
	progress.CurrentFilePercent = nil
	progress.CurrentBytes = nil
	progress.CurrentTotalBytes = nil
	progress.UpdatedAt = app.inDeploymentTime(at)
	app.backupProgressBroadcast[udid] = at
	if err == nil {
		complete := float64(100)
		progress.State = backupProgressCompleted
		progress.Phase = "completed"
		progress.OverallPercent = &complete
	} else if errors.Is(err, errBackupStoppedByUser) || errors.Is(err, errDeviceDisconnected) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		progress.State = backupProgressInterrupted
		progress.Phase = "interrupted"
	} else {
		progress.State = backupProgressFailed
		progress.Phase = "failed"
	}
	app.backupProgress[udid] = progress
}

// setBackupProgressConnectionUnsafe 记录 Wi-Fi 任务处于断线宽限期或已恢复。
// 调用者必须持有 app.mu。原传输阶段保留在 Phase 中，便于恢复后继续展示。
func (app *application) setBackupProgressConnectionUnsafe(udid string, online bool, at time.Time) {
	progress, ok := app.backupProgress[udid]
	if !ok {
		return
	}
	if online {
		if progress.State != backupProgressReconnecting {
			return
		}
		progress.State = backupProgressRunning
	} else {
		if progress.State != backupProgressPreparing && progress.State != backupProgressRunning {
			return
		}
		progress.State = backupProgressReconnecting
		progress.resetTransferRate()
	}
	progress.UpdatedAt = app.inDeploymentTime(at)
	app.backupProgress[udid] = progress
}
