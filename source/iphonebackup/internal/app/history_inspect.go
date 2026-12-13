package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const historyInspectPlistLimit = plistReadLimit(64 << 20)

const historyInspectScope = "只读核验：SQLite integrity_check、备份元数据、Files 清单结构及普通对象存在且可只读打开；不读取备份对象内容、不校验对象 SHA、不证明全内容可还原。未占用生产写锁，来源必须保持静止；current 仅表示检查期间元数据指纹未变化。"

var errHistoryInspectIntegrity = errors.New("数据库完整性检查未仅返回 ok")

type historyInspectionResult struct {
	Event     string            `json:"event"`
	Scope     string            `json:"scope"`
	Integrity string            `json:"integrity_check"`
	Result    backupCheckResult `json:"result"`
}

// 独立只读核验；不加载应用配置或启动恢复流程。
func InspectHistoryWork(ctx context.Context, udid, parent, sqlite, plistutil string, out io.Writer) error {
	if ctx == nil || out == nil {
		return errors.New("核验上下文和输出不能为空")
	}
	if !udidPattern.MatchString(udid) {
		return errors.New("UDID 格式无效")
	}
	if !filepath.IsAbs(parent) || strings.ContainsRune(parent, 0) {
		return errors.New("parent 必须是备份设备目录的绝对父路径")
	}
	if !filepath.IsAbs(sqlite) || strings.ContainsRune(sqlite, 0) {
		return errors.New("必须用 sqlite 显式指定可执行文件的绝对路径")
	}
	tool, err := os.Stat(sqlite)
	if err != nil || !tool.Mode().IsRegular() || tool.Mode().Perm()&0111 == 0 {
		return errors.New("指定的 sqlite 不存在或不是可执行普通文件")
	}

	if err := validateHistoryPlistutil(plistutil); err != nil {
		return err
	}

	checkCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	encoder := json.NewEncoder(out)
	started := time.Now().UTC()
	if err := encoder.Encode(struct {
		Event     string    `json:"event"`
		Scope     string    `json:"scope"`
		StartedAt time.Time `json:"started_at"`
	}{"started", historyInspectScope, started}); err != nil {
		return &historyInspectError{"写入核验 JSONL 失败", err}
	}
	progress := historyInspectProgress{encoder: encoder, last: time.Now(), cancel: cancel}
	result, integrity := inspectHistoryWork(checkCtx, udid, filepath.Clean(parent), sqlite, plistutil, func(observation backupCheckObservation) {
		switch observation.Stage {
		case "record":
			progress.report(time.Now(), observation.Result)
		case "metadata":
			progress.metadata(observation)
		}
	})
	result.StartedAt = started
	result.CompletedAt = time.Now().UTC()
	if err := checkCtx.Err(); err != nil {
		result.State, result.Reason = backupCheckError(err)
		result.ManifestComplete = false
		result.Freshness = "unknown"
	}
	if progress.err != nil {
		return &historyInspectError{"写入核验 JSONL 失败", progress.err}
	}
	// 保留来源摘要，供登记前验证核验结果仍对应同一份备份。
	result.PlistFile = ""
	result.ID, result.LastCompleted = "", nil
	if err := encoder.Encode(historyInspectionResult{"completed", historyInspectScope, integrity, result}); err != nil {
		return &historyInspectError{"写入核验 JSONL 失败", err}
	}
	if historyInspectPassed(result) && integrity == "passed" {
		return nil
	}
	return &historyInspectError{fmt.Sprintf("历史 work 核验未通过（状态=%s，原因=%s，新鲜度=%s）", result.State, result.Reason, result.Freshness), checkCtx.Err()}
}

// 独立 CLI 在输出 started 或访问来源前校验工具，不依赖应用全局配置。
func validateHistoryPlistutil(plistutil string) error {
	if !filepath.IsAbs(plistutil) || strings.ContainsRune(plistutil, 0) {
		return errors.New("必须用 plistutil 显式指定可执行文件的绝对路径")
	}
	tool, err := os.Stat(plistutil)
	if err != nil || !tool.Mode().IsRegular() || tool.Mode().Perm()&0111 == 0 {
		return errors.New("指定的 plistutil 不存在或不是可执行普通文件")
	}
	return nil
}

// 错误文本不暴露底层工具诊断、来源路径或设备信息；仍支持 errors.Is 检查取消等原因。
type historyInspectError struct {
	message string
	cause   error
}

func (e *historyInspectError) Error() string { return e.message }
func (e *historyInspectError) Unwrap() error { return e.cause }

func historyInspectPassed(result backupCheckResult) bool {
	return result.State == "passed" && result.ManifestComplete && result.MetadataComplete && result.Freshness == "current"
}

type historyInspectProgress struct {
	encoder *json.Encoder
	last    time.Time
	cancel  context.CancelFunc
	err     error
}

// 按观察到的记录节流，不额外启动扫描；没有新记录时不伪造进度。
func (p *historyInspectProgress) report(now time.Time, result backupCheckResult) {
	if p.err != nil || now.Sub(p.last) < 5*time.Second {
		return
	}
	p.last = now
	p.err = p.encoder.Encode(struct {
		Event   string `json:"event"`
		Records int64  `json:"records_checked"`
		Objects int64  `json:"objects_checked"`
	}{"progress", result.RecordsChecked, result.ObjectsChecked})
	if p.err != nil {
		p.cancel()
	}
}

// 只发布固定元数据名与枚举状态；不序列化 observation 中的记录、来源或底层错误。
func (p *historyInspectProgress) metadata(observation backupCheckObservation) {
	if p.err != nil || observation.Stage != "metadata" {
		return
	}
	switch observation.File {
	case "Manifest.plist", "Info.plist", "Status.plist", "Manifest.db":
	default:
		return
	}
	switch observation.Outcome {
	case "reading", "read", "failed", "opening", "nonempty_regular_file":
	default:
		return
	}
	reason := ""
	if observation.Error != nil {
		_, reason = backupCheckError(observation.Error)
	}
	p.err = p.encoder.Encode(struct {
		Event   string `json:"event"`
		Stage   string `json:"stage"`
		File    string `json:"file"`
		Outcome string `json:"outcome"`
		Reason  string `json:"reason,omitempty"`
	}{"metadata", "metadata", observation.File, observation.Outcome, reason})
	if p.err != nil {
		p.cancel()
	}
}

func inspectHistoryWork(ctx context.Context, udid, parent, sqlite, plistutil string, observe func(backupCheckObservation)) (result backupCheckResult, integrity string) {
	result = backupCheckResult{Kind: "manifest", State: "unavailable", Freshness: "unknown"}
	integrity = "not_run"
	fail := func(err error) {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		result.State, result.Reason = backupCheckError(err)
		var sizeErr *plistLimitError
		if errors.As(err, &sizeErr) {
			result.PlistLimitMiB = int(sizeErr.limit >> 20)
		}
	}
	src, err := locateBackupIndexSourceAt(ctx, udid, parent)
	if err != nil {
		fail(err)
		return
	}
	root, err := openBackupIndexRoot(src)
	if err != nil {
		fail(err)
		return
	}
	defer root.Close()
	// 指纹也会读取 plist；先检查大小，避免解析前就读取超预算元数据。
	for _, name := range []string{"Manifest.plist", "Info.plist", "Status.plist"} {
		info, err := root.Lstat(name)
		if err == nil && info.Size() > int64(historyInspectPlistLimit) {
			fail(&plistLimitError{file: name, limit: historyInspectPlistLimit})
			return
		}
	}
	before, err := backupIndexSourceFingerprint(ctx, src)
	if err != nil {
		fail(err)
		return
	}
	if err := requireStableBackupManifest(root, "Manifest.db"); err != nil {
		fail(err)
		return
	}
	file, _, err := openBackupIndexRegular(root, "Manifest.db")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = errors.Join(errBackupCheckMetadataMissing, err)
		}
		fail(err)
		return
	}
	defer file.Close()
	integrity = "failed"
	if err := historyInspectSQLite(ctx, sqlite, file, "-list", "PRAGMA integrity_check;", func(_ context.Context, stdout io.Reader) error {
		// 合法结果最多四字节，错误页列表不能造成无界输出或内存增长。
		data, err := io.ReadAll(io.LimitReader(stdout, 5))
		if err != nil {
			return err
		}
		if !bytes.Equal(data, []byte("ok\n")) && !bytes.Equal(data, []byte("ok\r\n")) && !bytes.Equal(data, []byte("ok")) {
			return errHistoryInspectIntegrity
		}
		return nil
	}); err != nil {
		fail(err)
		if errors.Is(err, errHistoryInspectIntegrity) {
			result.State, result.Reason = "issues", "metadata_invalid"
		}
		return
	}
	integrity = "passed"
	if err := requireStableBackupManifest(root, "Manifest.db"); err != nil {
		fail(err)
		return
	}
	// 不在完整性检查与枚举之间重新打开数据库；两个 sqlite 子进程继承同一个只读 fd。
	// 核验无需排序，避免为 ORDER BY 生成磁盘临时文件。
	streamer := func(ctx context.Context, _ string, emit func(backupManifestRow) error) error {
		return historyInspectSQLite(ctx, sqlite, file, "-csv", "SELECT fileID, domain, relativePath, flags FROM Files;", func(ctx context.Context, stdout io.Reader) error {
			return readBackupManifestCSV(ctx, stdout, emit)
		})
	}
	converter := func(ctx context.Context, data []byte) ([]byte, error) {
		return historyInspectPlistLimit.convertBackupBinaryPlistCommand(ctx, plistutil, data)
	}
	result = historyInspectPlistLimit.runBackupCheck(ctx, src, "manifest", converter, streamer, observe)
	// runBackupCheck 自行比较枚举前后；这里补上 integrity_check 所在时间窗口。
	if result.SourceFingerprint != "" && before != result.SourceFingerprint {
		result.State, result.Reason, result.Freshness = "unavailable", "source_changed", "stale"
		result.ManifestComplete = false
	}
	return
}

// 只供独立核验 CLI 使用；禁止读取 sqlite 启动配置或创建数据库/事务侧车/磁盘临时表。
// 不使用 application、store 或全局 sqlite 路径，不把工具 stderr 转发到 JSONL。
func historyInspectSQLite(ctx context.Context, binary string, file *os.File, format, query string, read func(context.Context, io.Reader) error) error {
	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := newExecCmd(cmdCtx, binary, "-init", os.DevNull, "-readonly", "-batch", "-noheader", format,
		"file:/dev/fd/3?mode=ro&immutable=1", "PRAGMA query_only=ON; PRAGMA temp_store=MEMORY; "+query)
	cmd.cmd.ExtraFiles = []*os.File{file}
	cmd.SetGracefulCancel(time.Second)
	stderr := newTailBuffer(256)
	cmd.SetStderr(stderr)
	stdout, err := cmd.cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	readErr := read(cmdCtx, stdout)
	if readErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if readErr != nil {
		return readErr
	}
	if waitErr != nil {
		return plistCorrupt(waitErr)
	}
	if stderr.String() != "" {
		return plistCorrupt(errors.New("SQLite 返回额外诊断，不能认定核验通过"))
	}
	return nil
}
