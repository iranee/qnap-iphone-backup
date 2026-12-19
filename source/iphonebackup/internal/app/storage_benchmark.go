package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"iphonebackup/internal/i18n"
	"iphonebackup/internal/persistence"
)

const (
	storageBenchmarkBytes   = 32 << 20
	storageBenchmarkChunk   = 1 << 20
	storageBenchmarkTimeout = 2 * time.Minute
	storageBenchmarkSchema  = 1
	storageBenchmarkMaxSize = 64 << 10
	storageBenchmarkFolder  = "storage-benchmarks"
	// 手机到备份目录这一步的总时限、读取时限和最小有效字节数。
	// 手机休眠时这些调用只会空等，时限收紧到秒级，不让它拖住目录测速。
	storageBenchmarkDeviceBudget = 20 * time.Second
	storageBenchmarkDeviceRead   = 8 * time.Second
	storageBenchmarkDeviceMin    = 1 << 20
	storageBenchmarkNotice  = "写入速度包含文件 fsync；读取可能命中系统缓存，不代表裸盘速度。此测试仅验证所选目录的小规模读写与数据一致性，不能判断整块磁盘健康。"
)

// One explicit user-requested benchmark per process, including multiple application instances.
var storageBenchmarkMu sync.Mutex

// 页面不再等待后，服务端那次测速可能还在跑；读取接口据此告诉页面“还没结束”。
var storageBenchmarkActive atomic.Bool

type storageBenchmarkMetric struct {
	Bytes           int64   `json:"bytes"`
	DurationSeconds float64 `json:"duration_seconds"`
	BytesPerSecond  float64 `json:"bytes_per_second"`
}

type storageBenchmarkCleanup struct {
	Status string `json:"status"` // not_needed, removed, failed
	Error  string `json:"error,omitempty"`
	File   string `json:"file,omitempty"` // Only exposed when precise cleanup failed.
}

type storageBenchmarkDevice struct {
	Status          string  `json:"status"`           // measured, skipped, failed
	Reason          string  `json:"reason,omitempty"` // offline, busy, unsupported, no_media, failed
	Transport       string  `json:"transport,omitempty"`
	Bytes           int64   `json:"bytes,omitempty"`
	DurationSeconds float64 `json:"duration_seconds,omitempty"`
	BytesPerSecond  float64 `json:"bytes_per_second,omitempty"`
	File            string  `json:"file,omitempty"` // 仅在专用文件未能清理时给出。
}

type storageBenchmarkResult struct {
	OK               bool                    `json:"ok"`
	UDID             string                  `json:"udid,omitempty"`
	Directory        string                  `json:"directory,omitempty"`
	CompletedAt      time.Time               `json:"completed_at"`
	ResultSaved      bool                    `json:"result_saved"`
	SaveError        string                  `json:"save_error,omitempty"`
	Bytes            int64                   `json:"bytes"`
	DurationSeconds  float64                 `json:"duration_seconds"`
	Write            storageBenchmarkMetric  `json:"write"`
	Read             storageBenchmarkMetric  `json:"read"`
	WriteSynced      bool                    `json:"write_synced"`
	ChecksumVerified bool                    `json:"checksum_verified"`
	SHA256           string                  `json:"sha256,omitempty"`
	ReadMayBeCached  bool                    `json:"read_may_be_cached"`
	Notice           string                  `json:"notice"`
	Cleanup          storageBenchmarkCleanup `json:"cleanup"`
	Device           *storageBenchmarkDevice `json:"device,omitempty"`
	Code             string                  `json:"code,omitempty"`
	Error            string                  `json:"error,omitempty"`
}

type storageBenchmarkFailure struct {
	code, message string
	status        int
}

func (e *storageBenchmarkFailure) Error() string { return e.message }

func storageBenchmarkProblem(code, message string, status int) error {
	return &storageBenchmarkFailure{code, message, status}
}

func newStorageBenchmarkResult() storageBenchmarkResult {
	return storageBenchmarkResult{Bytes: storageBenchmarkBytes, ReadMayBeCached: true, Notice: storageBenchmarkNotice, Cleanup: storageBenchmarkCleanup{Status: "not_needed"}}
}

func storageBenchmarkReply(w http.ResponseWriter, result storageBenchmarkResult, err error) {
	status := http.StatusOK
	if err != nil {
		failure := &storageBenchmarkFailure{"storage_benchmark_failed", "存储测速失败：" + err.Error(), http.StatusInternalServerError}
		var known *storageBenchmarkFailure
		if errors.As(err, &known) {
			failure = known
		} else if errors.Is(err, context.DeadlineExceeded) {
			failure = &storageBenchmarkFailure{"storage_benchmark_timeout", "存储测速超时，已停止后续读写；请检查目标目录及存储连接。", http.StatusRequestTimeout}
		} else if errors.Is(err, context.Canceled) {
			failure = &storageBenchmarkFailure{"storage_benchmark_cancelled", "存储测速已取消，已停止后续读写。", http.StatusRequestTimeout}
		}
		status, result.Code, result.Error = failure.status, failure.code, failure.message
	}
	result.OK = err == nil && result.Cleanup.Status == "removed" && result.ChecksumVerified && result.WriteSynced
	writeJSON(w, status, result)
}

func (app *application) handleStorageBenchmark(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	result := newStorageBenchmarkResult()
	if r.Method == http.MethodGet {
		app.handleStorageBenchmarkLast(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		storageBenchmarkReply(w, result, storageBenchmarkProblem("storage_benchmark_method", "存储测速仅支持 GET、POST 请求。", http.StatusMethodNotAllowed))
		return
	}
	if app.csrfManager == nil || !constantTokenEqual(r.Header.Get(csrfHeader), app.csrfManager.Token()) {
		storageBenchmarkReply(w, result, storageBenchmarkProblem("storage_benchmark_csrf", "存储测速授权已失效，请刷新页面后重试。", http.StatusForbidden))
		return
	}
	udid := extractUDIDFromPath(r.URL.Path, "/api/storage-benchmark/")
	if !udidPattern.MatchString(udid) {
		storageBenchmarkReply(w, result, storageBenchmarkProblem("storage_benchmark_udid", "设备标识无效，无法定位已保存的备份配置。", http.StatusBadRequest))
		return
	}
	// No client-selected paths, sizes, query parameters or automatic execution.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	if err != nil || r.URL.RawQuery != "" {
		storageBenchmarkReply(w, result, storageBenchmarkProblem("storage_benchmark_request", "存储测速不接受查询参数，且请求体只能为空或空 JSON 对象。", http.StatusBadRequest))
		return
	}
	body = bytes.TrimSpace(body)
	if len(body) != 0 {
		var fields map[string]json.RawMessage
		if json.Unmarshal(body, &fields) != nil || fields == nil || len(fields) != 0 {
			storageBenchmarkReply(w, result, storageBenchmarkProblem("storage_benchmark_request", "存储测速不接受路径、大小等请求字段；请先保存设备的备份目录。", http.StatusBadRequest))
			return
		}
	}
	result.UDID = udid
	path, release, err := app.acquireStorageBenchmark(udid)
	if err != nil {
		storageBenchmarkReply(w, result, err)
		return
	}
	defer release()
	result.Directory = path
	ctx, cancel := context.WithTimeout(r.Context(), storageBenchmarkTimeout)
	defer cancel()
	if app.rootCtx != nil {
		stop := context.AfterFunc(app.rootCtx, cancel)
		defer stop()
	}
	root, err := app.openStorageBenchmarkRoot(path)
	if err != nil {
		storageBenchmarkReply(w, result, err)
		return
	}
	defer root.Close()
	result, err = runStorageBenchmark(ctx, root, nil)
	result.UDID, result.Directory = udid, path
	// 剩余时间不够时不测手机这一段，目录测速结果照常返回。
	if deadline, ok := ctx.Deadline(); err == nil && ok && time.Until(deadline) > storageBenchmarkDeviceBudget+10*time.Second {
		result.Device = app.measureStorageBenchmarkDevice(ctx, root, udid)
	}
	result, err = app.finishStorageBenchmark(ctx, result, err)
	deviceFile := ""
	if result.Device != nil {
		deviceFile = result.Device.File
	}
	if result.Cleanup.Status == "failed" || deviceFile != "" || ctx.Err() != nil {
		// A disconnected HTTP client cannot receive cleanup status; keep it in the runtime log too.
		log.Printf("event=storage_benchmark.finished udid=%q cleanup=%s cleanup_file=%q cleanup_error=%q device_file=%q cancelled=%t", udid, result.Cleanup.Status, result.Cleanup.File, result.Cleanup.Error, deviceFile, ctx.Err() != nil)
	}
	storageBenchmarkReply(w, result, err)
}

type storageBenchmarkRecord struct {
	SchemaVersion int                    `json:"schema_version"`
	Key           string                 `json:"key"`
	Result        storageBenchmarkResult `json:"result"`
}

type storageBenchmarkLast struct {
	UDID       string                  `json:"udid"`
	Directory  string                  `json:"directory"`
	LastResult *storageBenchmarkResult `json:"last_result"`
	Running    bool                    `json:"running"`
}

func storageBenchmarkKey(udid, directory string) string {
	// The separator cannot occur in either validated component; paths are never reduced to basenames.
	key := sha256.Sum256([]byte(udid + "\x00" + directory))
	return hex.EncodeToString(key[:])
}

func (app *application) finishStorageBenchmark(ctx context.Context, result storageBenchmarkResult, err error) (storageBenchmarkResult, error) {
	if err == nil {
		err = ctx.Err()
	}
	if err != nil || result.Cleanup.Status != "removed" || !result.ChecksumVerified || !result.WriteSynced {
		return result, err
	}
	// runStorageBenchmark has returned, including close/cleanup and fsync verification.
	result.OK, result.CompletedAt = true, app.nowTime()
	if saveErr := app.saveStorageBenchmarkResult(result); saveErr != nil {
		// A directory fsync error can also mean publication was not confirmed. Never turn
		// this into a failed measurement or publish an in-memory last-success replacement.
		result.SaveError = "测速已成功，但结果持久保存未确认：" + saveErr.Error()
	} else {
		result.ResultSaved = true
	}
	return result, nil
}

func (app *application) handleStorageBenchmarkLast(w http.ResponseWriter, r *http.Request) {
	failure := newStorageBenchmarkResult()
	udid := extractUDIDFromPath(r.URL.Path, "/api/storage-benchmark/")
	if !udidPattern.MatchString(udid) {
		storageBenchmarkReply(w, failure, storageBenchmarkProblem("storage_benchmark_udid", "设备标识无效，无法定位已保存的备份配置。", http.StatusBadRequest))
		return
	}
	// GET has no path selector or CSRF write requirement, and takes no benchmark/admission lease.
	body, err := io.ReadAll(io.LimitReader(r.Body, 1))
	if err != nil || len(body) != 0 || r.URL.RawQuery != "" || r.URL.ForceQuery {
		storageBenchmarkReply(w, failure, storageBenchmarkProblem("storage_benchmark_request", "读取测速结果不接受请求体或查询参数。", http.StatusBadRequest))
		return
	}
	failure.UDID = udid
	path, err := app.storageBenchmarkSavedDirectory(udid)
	if err != nil {
		storageBenchmarkReply(w, failure, err)
		return
	}
	failure.Directory = path
	root, err := app.openStorageBenchmarkRoot(path) // Authorization only; never a writable probe.
	if err != nil {
		storageBenchmarkReply(w, failure, err)
		return
	}
	root.Close()
	last, err := app.loadStorageBenchmarkResult(udid, path)
	if err != nil {
		storageBenchmarkReply(w, failure, storageBenchmarkProblem("storage_benchmark_result_read", "读取已保存的测速结果失败（原文件已保留）："+err.Error(), http.StatusInternalServerError))
		return
	}
	writeJSON(w, http.StatusOK, storageBenchmarkLast{UDID: udid, Directory: path, LastResult: last, Running: storageBenchmarkActive.Load()})
}

func (app *application) storageBenchmarkSavedDirectory(udid string) (string, error) {
	if app.configStore == nil {
		return "", storageBenchmarkProblem("storage_benchmark_config", "设备没有已保存的备份配置，请先保存目标目录。", http.StatusConflict)
	}
	app.configStore.mu.Lock()
	saved, exists := app.configStore.configs[udid]
	app.configStore.mu.Unlock()
	if !exists {
		return "", storageBenchmarkProblem("storage_benchmark_config", "设备没有已保存的备份配置，请先保存目标目录。", http.StatusConflict)
	}
	app.mu.RLock()
	unavailable := app.configs[udid] == nil || app.deviceRemovalBlockedUnsafe(udid) != nil || saved.RemovedAt != nil
	app.mu.RUnlock()
	if unavailable {
		return "", storageBenchmarkProblem("storage_benchmark_device", "设备配置不可用或设备已移除，无法读取测速结果。", http.StatusConflict)
	}
	path := saved.BackupDirectory
	if path == "" {
		path = app.paths.BackupsRoot // Same legacy saved-empty convention as acquireStorageBenchmark.
	}
	return path, nil
}

// Open only this application's result directory, rejecting symlinks and pinning both levels.
// GET never creates directories; existing directory permissions remain unchanged.
func (app *application) storageBenchmarkResultsRoot(create bool) (*os.Root, error) {
	path := app.paths.ConfigsRoot
	if !filepath.IsAbs(path) || filepath.Dir(filepath.Clean(path)) == filepath.Clean(path) {
		return nil, errors.New("测速结果配置根必须是专用绝对目录")
	}
	if create {
		if err := os.MkdirAll(path, 0755); err != nil {
			return nil, err
		}
	}
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, errors.New("测速结果配置根不是普通目录")
	}
	parent, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	pinned, err := parent.Stat(".")
	if err != nil || !os.SameFile(before, pinned) {
		return nil, errors.New("测速结果配置根在打开时发生变化")
	}
	if create {
		err := parent.Mkdir(storageBenchmarkFolder, 0755)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		// Confirm the new directory entry before acknowledging any result as saved.
		if err == nil {
			dir, err := parent.Open(".")
			if err != nil {
				return nil, err
			}
			syncErr := dir.Sync()
			closeErr := dir.Close()
			if err := errors.Join(syncErr, closeErr); err != nil {
				return nil, err
			}
		}
	}
	before, err = parent.Lstat(storageBenchmarkFolder)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, errors.New("测速结果目录不是普通目录（不允许符号链接）")
	}
	root, err := parent.OpenRoot(storageBenchmarkFolder)
	if err != nil {
		return nil, err
	}
	pinned, err = root.Stat(".")
	if err != nil || !os.SameFile(before, pinned) {
		root.Close()
		return nil, errors.New("测速结果目录在打开时发生变化")
	}
	return root, nil
}

func validateStorageBenchmarkRecord(record storageBenchmarkRecord, udid, directory string) error {
	r := record.Result
	if record.SchemaVersion != storageBenchmarkSchema || record.Key != storageBenchmarkKey(udid, directory) || r.UDID != udid || r.Directory != directory || !udidPattern.MatchString(udid) || !filepath.IsAbs(directory) || strings.ContainsRune(directory, 0) {
		return errors.New("测速结果版本、设备或目录与文件键不一致")
	}
	if !r.OK || !r.ResultSaved || r.SaveError != "" || r.CompletedAt.IsZero() || !r.WriteSynced || !r.ChecksumVerified || r.Cleanup.Status != "removed" || r.Cleanup.Error != "" || r.Cleanup.File != "" || r.Code != "" || r.Error != "" || r.Bytes != storageBenchmarkBytes || !r.ReadMayBeCached || r.Notice == "" {
		return errors.New("测速结果不是完整成功记录")
	}
	positive := func(value float64) bool { return value > 0 && !math.IsInf(value, 0) && !math.IsNaN(value) }
	for _, metric := range []storageBenchmarkMetric{r.Write, r.Read} {
		if metric.Bytes != storageBenchmarkBytes || !positive(metric.DurationSeconds) || !positive(metric.BytesPerSecond) || math.Abs(metric.BytesPerSecond-float64(metric.Bytes)/metric.DurationSeconds) > metric.BytesPerSecond*1e-9 {
			return errors.New("测速结果读写指标无效")
		}
	}
	digest, err := hex.DecodeString(r.SHA256)
	if err != nil || len(digest) != sha256.Size || !positive(r.DurationSeconds) || r.DurationSeconds < r.Write.DurationSeconds+r.Read.DurationSeconds {
		return errors.New("测速结果校验值或总耗时无效")
	}
	return nil
}

func (app *application) saveStorageBenchmarkResult(result storageBenchmarkResult) error {
	// Work on a copy: only the caller that receives nil may report ResultSaved=true.
	result.ResultSaved, result.SaveError = true, ""
	record := storageBenchmarkRecord{SchemaVersion: storageBenchmarkSchema, Key: storageBenchmarkKey(result.UDID, result.Directory), Result: result}
	if err := validateStorageBenchmarkRecord(record, result.UDID, result.Directory); err != nil {
		return err
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(data) > storageBenchmarkMaxSize {
		return errors.New("测速结果超过 64 KiB 大小限制")
	}
	root, err := app.storageBenchmarkResultsRoot(true)
	if err != nil {
		return err
	}
	defer root.Close()
	return persistence.WriteFileAtomicRoot(root, record.Key+".json", data, 0755)
}

func (app *application) loadStorageBenchmarkResult(udid, directory string) (*storageBenchmarkResult, error) {
	root, err := app.storageBenchmarkResultsRoot(false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.OpenFile(storageBenchmarkKey(udid, directory)+".json", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > storageBenchmarkMaxSize {
		return nil, errors.New("测速结果必须是 64 KiB 以内的普通文件")
	}
	data, err := io.ReadAll(io.LimitReader(file, storageBenchmarkMaxSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > storageBenchmarkMaxSize {
		return nil, errors.New("测速结果超过 64 KiB 大小限制")
	}
	var record storageBenchmarkRecord
	if err := decodeStrictJSON(data, &record); err != nil {
		return nil, err
	}
	if err := validateStorageBenchmarkRecord(record, udid, directory); err != nil {
		return nil, err
	}
	return &record.Result, nil
}

// 测速只在已固定的目录里读写专用小文件，不与备份、检查或索引扫描互斥；只限制同时一个测速。
func (app *application) acquireStorageBenchmark(udid string) (path string, release func(), retErr error) {
	if !storageBenchmarkMu.TryLock() {
		return "", nil, storageBenchmarkProblem("storage_benchmark_busy", "已有测速正在运行，请等它结束后再试。", http.StatusConflict)
	}
	storageBenchmarkActive.Store(true)
	release = sync.OnceFunc(func() {
		storageBenchmarkActive.Store(false)
		storageBenchmarkMu.Unlock()
	})
	defer func(cleanup func()) {
		if retErr != nil {
			cleanup()
		}
	}(release)
	if app.configStore == nil {
		return "", nil, storageBenchmarkProblem("storage_benchmark_config", "设备没有已保存的备份配置，请先保存目标目录。", http.StatusConflict)
	}
	app.configStore.mu.Lock()
	saved, exists := app.configStore.configs[udid]
	app.configStore.mu.Unlock()
	if !exists {
		return "", nil, storageBenchmarkProblem("storage_benchmark_config", "设备没有已保存的备份配置，请先保存目标目录。", http.StatusConflict)
	}
	if saved.RemovedAt != nil {
		return "", nil, storageBenchmarkProblem("storage_benchmark_device", "设备已移除，不能对其备份目录测速。", http.StatusConflict)
	}
	app.mu.RLock()
	unavailable := app.deviceRemovalBlockedUnsafe(udid) != nil || app.configs[udid] == nil
	app.mu.RUnlock()
	if unavailable {
		return "", nil, storageBenchmarkProblem("storage_benchmark_device", "设备配置不可用或设备正在移除，请刷新设备列表后重试。", http.StatusConflict)
	}
	path = saved.BackupDirectory
	if path == "" {
		path = app.paths.BackupsRoot
	}
	return path, release, nil
}

// 只读手机上已有的一个媒体文件，写进备份目录的专用临时文件后删除；不向手机写入。
func (app *application) measureStorageBenchmarkDevice(ctx context.Context, root *os.Root, udid string) *storageBenchmarkDevice {
	out := &storageBenchmarkDevice{Status: "skipped", Reason: "unsupported"}
	if !app.liveMediaAvailable() {
		return out
	}
	d, release, err := app.acquireLiveMedia(udid)
	if err != nil {
		out.Reason = "busy"
		var coded *i18n.Error
		if errors.As(err, &coded) && (coded.Code == i18n.DeviceOffline || coded.Code == i18n.DeviceNotFound) {
			out.Reason = "offline"
		}
		return out
	}
	defer release()
	out.Status, out.Reason, out.Transport = "failed", "failed", connTypeFromDesc(d.Connection)
	ctx, cancel := context.WithTimeout(ctx, storageBenchmarkDeviceBudget)
	defer cancel()
	snapshot, err := app.liveMediaList(ctx, d, false)
	if err != nil {
		return out
	}
	var pick liveMediaItem
	for _, item := range snapshot.Items {
		if item.Size > pick.Size {
			pick = item
		}
	}
	if pick.Size < storageBenchmarkDeviceMin {
		out.Status, out.Reason = "skipped", "no_media"
		return out
	}
	statCtx, stopStat := context.WithTimeout(ctx, storageBenchmarkDeviceRead)
	metadata, err := app.liveMediaStat(statCtx, d, pick.Path)
	stopStat()
	if err != nil || metadata.Size < storageBenchmarkDeviceMin {
		return out
	}
	length := min(metadata.Size, storageBenchmarkBytes)
	readCtx, stop := context.WithTimeout(ctx, storageBenchmarkDeviceRead)
	defer stop()
	reader, closeRead, err := app.openLiveMediaRange(readCtx, d, pick.Path, metadata, 0, length)
	if err != nil {
		return out
	}
	defer closeRead()
	name := ".iphonebackup-speed-" + rand.Text()
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return out
	}
	started := time.Now()
	// 读取到时限就停，按已传字节计算，慢连接也能给出结果。
	copied, _ := io.Copy(file, io.LimitReader(reader, length))
	syncErr := file.Sync()
	elapsed := time.Since(started).Seconds()
	closeErr := file.Close()
	if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		out.File = name
		return out
	}
	if syncErr != nil || closeErr != nil || copied < storageBenchmarkDeviceMin || elapsed <= 0 {
		return out
	}
	out.Status, out.Reason = "measured", ""
	out.Bytes, out.DurationSeconds, out.BytesPerSecond = copied, elapsed, float64(copied)/elapsed
	return out
}

// Pin the selected directory itself; subsequent rename/symlink/mount-path changes cannot
// redirect file creation, reads or cleanup through a re-resolved absolute pathname.
// os.Root does not detect disk health or prevent privileged mount changes before admission.
func (app *application) openStorageBenchmarkRoot(path string) (*os.Root, error) {
	before, err := os.Stat(path)
	if err != nil {
		return nil, storageBenchmarkProblem("storage_benchmark_directory", fmt.Sprintf("目标备份目录不存在或无法读取（不会自动创建）：%s；%v", path, err), http.StatusBadRequest)
	}
	if !before.IsDir() {
		return nil, storageBenchmarkProblem("storage_benchmark_directory", "目标备份路径不是目录："+path, http.StatusBadRequest)
	}
	shared, relative, _, err := app.openDirectoryRoot(path)
	if err != nil {
		return nil, storageBenchmarkProblem("storage_benchmark_directory", fmt.Sprintf("目标备份目录不在允许的共享根内或无法打开：%s；%v", path, err), http.StatusBadRequest)
	}
	defer shared.Close()
	root, err := shared.OpenRoot(relative)
	if err != nil {
		return nil, storageBenchmarkProblem("storage_benchmark_directory", fmt.Sprintf("无法安全打开目标备份目录：%s；%v", path, err), http.StatusBadRequest)
	}
	pinned, statErr := root.Stat(".")
	after, afterErr := os.Stat(path)
	if statErr != nil || afterErr != nil || !os.SameFile(before, pinned) || !os.SameFile(pinned, after) {
		root.Close()
		return nil, storageBenchmarkProblem("storage_benchmark_directory_changed", "目标备份目录或挂载路径在打开时发生变化，请检查存储连接后重试："+path, http.StatusConflict)
	}
	return root, nil
}

// This small file boundary enables deterministic short-I/O, fsync, corruption and cancellation
// tests. Production always opens via os.Root; no test hook or user path enters the HTTP API.
type storageBenchmarkFile interface {
	io.Reader
	io.Writer
	io.Seeker
	Sync() error
	Stat() (os.FileInfo, error)
	Close() error
}

type storageBenchmarkIO struct {
	open   func(string) (storageBenchmarkFile, error)
	lstat  func(string) (os.FileInfo, error)
	remove func(string) error
	random io.Reader
}

func runStorageBenchmark(ctx context.Context, root *os.Root, testIO *storageBenchmarkIO) (result storageBenchmarkResult, retErr error) {
	result = newStorageBenchmarkResult()
	started := time.Now()
	defer func() { result.DurationSeconds = time.Since(started).Seconds() }()
	ops := storageBenchmarkIO{
		open: func(name string) (storageBenchmarkFile, error) {
			return root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		},
		lstat: root.Lstat, remove: root.Remove, random: rand.Reader,
	}
	if testIO != nil {
		ops = *testIO
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	// Generate and hash outside the timed write: cryptographic randomness defeats compression.
	data := make([]byte, storageBenchmarkBytes)
	for offset := 0; offset < len(data); offset += storageBenchmarkChunk {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if _, err := io.ReadFull(ops.random, data[offset:offset+storageBenchmarkChunk]); err != nil {
			return result, fmt.Errorf("生成随机测速数据失败：%w", err)
		}
	}
	expected := sha256.Sum256(data)
	result.SHA256 = hex.EncodeToString(expected[:])
	if err := ctx.Err(); err != nil {
		return result, err
	}
	name := ".iphonebackup-speed-" + rand.Text()
	file, err := ops.open(name)
	if err != nil {
		return result, fmt.Errorf("在目标根创建专用测速文件失败（%s）：%w", name, err)
	}
	identity, identityErr := file.Stat()
	defer func() {
		closeErr := file.Close()
		info, statErr := ops.lstat(name)
		var cleanupErr error
		switch {
		case errors.Is(statErr, os.ErrNotExist):
			result.Cleanup.Status = "removed"
		case statErr != nil:
			cleanupErr = fmt.Errorf("无法核对专用测速文件：%w", statErr)
		case identityErr != nil || !info.Mode().IsRegular() || !os.SameFile(identity, info):
			cleanupErr = errors.New("专用测速文件身份发生变化，为避免误删已拒绝清理")
		default:
			cleanupErr = ops.remove(name) // Exactly the owned name, never a glob or backup path.
			if cleanupErr == nil || errors.Is(cleanupErr, os.ErrNotExist) {
				result.Cleanup.Status = "removed"
				cleanupErr = nil
			}
		}
		if cleanupErr != nil {
			result.Cleanup = storageBenchmarkCleanup{Status: "failed", File: name, Error: "专用测速文件清理失败：" + cleanupErr.Error()}
			retErr = errors.Join(retErr, errors.New(result.Cleanup.Error))
		}
		if closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("关闭专用测速文件失败：%w", closeErr))
		}
	}()
	if identityErr != nil || !identity.Mode().IsRegular() {
		return result, fmt.Errorf("无法核对新建专用测速文件：%v", identityErr)
	}
	measure := func(metric *storageBenchmarkMetric, action func() error) error {
		start := time.Now()
		err := action()
		metric.DurationSeconds = time.Since(start).Seconds()
		if metric.DurationSeconds > 0 {
			metric.BytesPerSecond = float64(metric.Bytes) / metric.DurationSeconds
		}
		return err
	}
	err = measure(&result.Write, func() error {
		for offset := 0; offset < len(data); {
			if err := ctx.Err(); err != nil {
				return err
			}
			end := min(offset+storageBenchmarkChunk, len(data))
			n, err := file.Write(data[offset:end])
			if n < 0 || n > end-offset {
				return errors.New("测速写入返回了无效字节数")
			}
			offset += n
			result.Write.Bytes += int64(n)
			if err != nil {
				return fmt.Errorf("写入专用测速文件失败：%w", err)
			}
			if n == 0 {
				return fmt.Errorf("写入专用测速文件失败：%w", io.ErrShortWrite)
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// Never claim durable throughput until Sync has returned successfully.
		if err := file.Sync(); err != nil {
			return fmt.Errorf("专用测速文件 fsync 刷盘失败：%w", err)
		}
		result.WriteSynced = true
		return ctx.Err()
	})
	if err != nil {
		return result, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return result, fmt.Errorf("定位专用测速文件以读取失败：%w", err)
	}
	// Read the same exclusively-created handle; no reopening through a replaceable symlink.
	actual := sha256.New()
	buffer := make([]byte, storageBenchmarkChunk)
	err = measure(&result.Read, func() error {
		for result.Read.Bytes < storageBenchmarkBytes {
			if err := ctx.Err(); err != nil {
				return err
			}
			n, err := file.Read(buffer[:min(int64(len(buffer)), storageBenchmarkBytes-result.Read.Bytes)])
			if n < 0 || n > len(buffer) || int64(n) > storageBenchmarkBytes-result.Read.Bytes {
				return errors.New("测速读取返回了无效字节数")
			}
			result.Read.Bytes += int64(n)
			_, _ = actual.Write(buffer[:n])
			if err != nil && !(errors.Is(err, io.EOF) && result.Read.Bytes == storageBenchmarkBytes) {
				return fmt.Errorf("读取专用测速文件失败：%w", err)
			}
			if n == 0 {
				return fmt.Errorf("读取专用测速文件失败：%w", io.ErrNoProgress)
			}
		}
		info, err := file.Stat()
		if err != nil {
			return fmt.Errorf("核对专用测速文件长度失败：%w", err)
		}
		if info.Size() != storageBenchmarkBytes || !bytes.Equal(actual.Sum(nil), expected[:]) {
			return storageBenchmarkProblem("storage_benchmark_checksum", "专用测速文件长度或 SHA-256 校验不一致，不能确认目标存储读写正常。", http.StatusUnprocessableEntity)
		}
		result.ChecksumVerified = true
		return ctx.Err()
	})
	return result, err
}
