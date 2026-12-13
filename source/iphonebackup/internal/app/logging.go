package app

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const runtimeLogVolumeLimit = 2 * 1024 * 1024

type rotatingLogWriter struct {
	mu          sync.Mutex
	root        *os.Root
	file        io.WriteCloser
	prefix      string
	sequence    uint64
	size, limit int64
	closed      bool
	closeErr    error
}

func openRuntimeLogDirectory(parent *os.Root, name string) (*os.Root, error) {
	if err := parent.Mkdir(name, 0755); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("log directory must not be a link or special file")
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	if !os.SameFile(info, opened) {
		return nil, errors.Join(errors.New("log directory changed while opening"), root.Close())
	}
	return root, nil
}

func openRuntimeLog(cfg runtimeConfig) (*rotatingLogWriter, error) {
	root, err := os.OpenRoot(filepath.Dir(cfg.BackupsRoot))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	logs, err := openRuntimeLogDirectory(root, "logs")
	if err != nil {
		return nil, err
	}
	defer logs.Close()
	runtime, err := openRuntimeLogDirectory(logs, "runtime")
	if err != nil {
		return nil, err
	}
	writer := &rotatingLogWriter{
		root:   runtime,
		prefix: "iphonebackup-" + time.Now().UTC().Format("20060102T150405.000000000Z") + "-" + rand.Text(),
		limit:  runtimeLogVolumeLimit,
	}
	if err := writer.openNextVolume(); err != nil {
		return nil, errors.Join(err, writer.Close())
	}
	return writer, nil
}

func (w *rotatingLogWriter) openNextVolume() error {
	if w.file != nil {
		file := w.file
		w.file = nil
		if err := file.Close(); err != nil {
			return fmt.Errorf("close runtime log volume: %w", err)
		}
	}
	if w.sequence == ^uint64(0) {
		return errors.New("runtime log volume sequence exhausted")
	}
	w.sequence++
	name := fmt.Sprintf("%s-%020d.log", w.prefix, w.sequence)
	file, err := w.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0755)
	if err != nil {
		return fmt.Errorf("create runtime log volume: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		return errors.Join(err, file.Close())
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || (ok && stat.Nlink != 1) {
		return errors.Join(errors.New("log file must be a regular file without hard links"), file.Close())
	}
	w.file, w.size = file, 0
	return nil
}

func (w *rotatingLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}
	if int64(len(p)) <= w.limit && w.size > 0 && int64(len(p)) > w.limit-w.size {
		if err := w.openNextVolume(); err != nil {
			return 0, err
		}
	}
	written := 0
	for len(p) > 0 {
		if w.file == nil || w.size == w.limit {
			if err := w.openNextVolume(); err != nil {
				return written, err
			}
		}
		chunk := p[:min(int64(len(p)), w.limit-w.size)]
		n, err := w.file.Write(chunk)
		w.size += int64(n)
		written += n
		if err != nil {
			return written, err
		}
		if n != len(chunk) {
			return written, io.ErrShortWrite
		}
		p = p[n:]
	}
	return written, nil
}

func (w *rotatingLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.closed {
		w.closed = true
		if w.file != nil {
			w.closeErr = w.file.Close()
			w.file = nil
		}
		w.closeErr = errors.Join(w.closeErr, w.root.Close())
	}
	return w.closeErr
}

// deviceOperationLog owns pinned directory handles for exactly one operation.
// Replacing the active entry never transfers handles to the replacement.
type deviceOperationLog struct {
	mu          sync.Mutex
	operationID string
	directory   string
	prefix      string
	root        *os.Root
	events      *rotatingLogWriter
	raw         map[string]*rotatingLogWriter
	closed      bool
	closeErr    error
}

func deviceLogID(id string) string {
	// Keep filenames bounded and path-free; the full ID remains in event records.
	var name strings.Builder
	for _, c := range id {
		if name.Len() >= 80 {
			break
		}
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			name.WriteRune(c)
		} else {
			name.WriteByte('_')
		}
	}
	return name.String()
}

func (s *deviceOperationLog) openWriter(kind string) (*rotatingLogWriter, error) {
	root, err := s.root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	writer := &rotatingLogWriter{root: root, prefix: s.prefix + "-" + kind, limit: runtimeLogVolumeLimit}
	if err := writer.openNextVolume(); err != nil {
		return nil, errors.Join(err, writer.Close())
	}
	return writer, nil
}

func (s *deviceOperationLog) rawWriter(stream string) (*rotatingLogWriter, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, os.ErrClosed
	}
	if stream != "STDOUT" && stream != "STDERR" {
		return nil, fmt.Errorf("invalid backup log stream %q", stream)
	}
	if writer := s.raw[stream]; writer != nil {
		return writer, nil
	}
	writer, err := s.openWriter(strings.ToLower(stream))
	if err != nil {
		return nil, fmt.Errorf("open device raw log directory=%q operation_id=%q stream=%s: %w", s.directory, s.operationID, stream, err)
	}
	s.raw[stream] = writer
	return writer, nil
}

func (s *deviceOperationLog) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		for _, writer := range s.raw {
			s.closeErr = errors.Join(s.closeErr, writer.Close())
		}
		if s.events != nil {
			s.closeErr = errors.Join(s.closeErr, s.events.Close())
		}
		s.closeErr = errors.Join(s.closeErr, s.root.Close())
	}
	return s.closeErr
}

// startDeviceLog is the only admission point. Ordinary log calls never mkdir/open.
func (app *application) startDeviceLog(udid, operationID, directory string) (func(), error) {
	if strings.TrimSpace(udid) == "" || strings.TrimSpace(operationID) == "" || strings.TrimSpace(directory) == "" {
		return nil, errors.New("device log requires udid, operation ID and selected directory")
	}
	parent, err := os.OpenRoot(directory)
	if err != nil {
		return nil, fmt.Errorf("open device log parent %q: %w", directory, err)
	}
	defer parent.Close()
	root, err := openRuntimeLogDirectory(parent, "logs")
	if err != nil {
		return nil, fmt.Errorf("open device logs in %q: %w", directory, err)
	}
	s := &deviceOperationLog{
		operationID: operationID, directory: filepath.Join(directory, "logs"), root: root,
		prefix: "device-" + time.Now().UTC().Format("20060102T150405.000000000Z") + "-" + deviceLogID(operationID) + "-" + rand.Text(),
		raw:    make(map[string]*rotatingLogWriter),
	}
	s.events, err = s.openWriter("events")
	if err != nil {
		return nil, fmt.Errorf("open device event log in %q: %w", directory, errors.Join(err, s.Close()))
	}
	app.deviceLogsMu.Lock()
	if app.deviceLogs == nil {
		app.deviceLogs = make(map[string]*deviceOperationLog)
	}
	app.deviceLogs[udid] = s
	app.deviceLogsMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			app.deviceLogsMu.Lock()
			if app.deviceLogs[udid] == s {
				delete(app.deviceLogs, udid)
			}
			app.deviceLogsMu.Unlock()
			if err := s.Close(); err != nil {
				fmt.Fprintf(os.Stderr, "event=logging.device_close_failed udid=%q operation_id=%q directory=%q error=%v\n", udid, operationID, s.directory, err)
			}
		})
	}, nil
}

func (app *application) activeDeviceLog(udid string) *deviceOperationLog {
	app.deviceLogsMu.Lock()
	defer app.deviceLogsMu.Unlock()
	return app.deviceLogs[udid]
}

func (app *application) deviceRawLog(udid, operationID, stream string) (*rotatingLogWriter, error) {
	s := app.activeDeviceLog(udid)
	if s == nil {
		return nil, nil // Standalone parsers do not create directories or files.
	}
	if s.operationID != operationID {
		return nil, fmt.Errorf("device log operation mismatch: udid=%q operation_id=%q active_operation_id=%q", udid, operationID, s.operationID)
	}
	return s.rawWriter(stream)
}

func (app *application) muxLogOutput() io.Writer {
	if app.runtimeLog != nil {
		return app.runtimeLog
	}
	return os.Stdout
}

func (app *application) setupRuntimeLogging() (func(), error) {
	output := io.Writer(os.Stdout)
	var file *rotatingLogWriter
	if app.runtimeConfig.StorageConfigFile != "" {
		var err error
		file, err = openRuntimeLog(app.runtimeConfig)
		if err != nil {
			return nil, fmt.Errorf("open storage runtime log: %w", err)
		}
		output = file
	}
	previous, flags := log.Writer(), log.Flags()
	app.runtimeLog = output
	log.SetFlags(0)
	log.SetOutput(deploymentLogWriter{output: output, now: app.nowTime})
	return func() {
		log.SetOutput(previous)
		log.SetFlags(flags)
		if file != nil {
			if err := file.Close(); err != nil {
				log.Printf("event=logging.close_failed error=%v", err)
			}
		}
	}, nil
}

// 日志级别定义
type logLevel int

const (
	logLevelDebug logLevel = iota
	logLevelInfo
	logLevelWarn
	logLevelError
)

// 日志级别字符串映射
var logLevelNames = map[logLevel]string{
	logLevelDebug: "DEBUG",
	logLevelInfo:  "INFO",
	logLevelWarn:  "WARN",
	logLevelError: "ERROR",
}

// 全局日志级别配置
var currentLogLevel logLevel

// 初始化日志级别（从环境变量读取）
func initLogLevel() {
	logLevelStr := strings.ToUpper(os.Getenv("LOG_LEVEL"))
	switch logLevelStr {
	case "DEBUG":
		currentLogLevel = logLevelDebug
	case "INFO":
		currentLogLevel = logLevelInfo
	case "WARN":
		currentLogLevel = logLevelWarn
	case "ERROR":
		currentLogLevel = logLevelError
	default:
		currentLogLevel = logLevelInfo // 默认级别
	}
	log.Printf("event=logging.configured level=%s", logLevelNames[currentLogLevel])
}

// 设置东八区时区
var beijingLocation *time.Location

func init() {
	var err error
	beijingLocation, err = time.LoadLocation("Asia/Shanghai")
	if err != nil {
		// 如果加载时区失败，手动创建东八区时区
		beijingLocation = time.FixedZone("CST", 8*60*60)
	}
}

// 获取北京时间的now
func nowBeijing() time.Time {
	return time.Now().In(beijingLocation)
}

// 将任意时间转换为北京时间
func toBeijingTime(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.In(beijingLocation)
}

// addLog 添加日志并输出到标准输出
func (app *application) addLog(udid, message string) {
	app.addLogWithLevel(udid, message, logLevelInfo)
}

// addLogWithLevel 添加指定级别的日志
func (app *application) addLogWithLevel(udid, message string, level logLevel) {
	defer func() {
		// 防止日志记录导致panic
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "event=logging.panic udid=%q error=%v\n", udid, r)
		}
	}()

	entry := fmt.Sprintf("[%s] %s %s: %s", app.nowTime().Format(time.RFC3339), logLevelNames[level], udid, message)
	if s := app.activeDeviceLog(udid); s != nil {
		// Session-tagged late output must never enter a newer operation's log.
		session, tagged := strings.CutPrefix(message, "[session=")
		matches := !tagged
		if tagged {
			id, _, ok := strings.Cut(session, "]")
			matches = ok && id == s.operationID
		}
		if matches {
			if _, err := io.WriteString(s.events, entry+"\n"); err != nil {
				fmt.Fprintf(os.Stderr, "event=logging.device_write_failed udid=%q operation_id=%q directory=%q error=%v\n", udid, s.operationID, s.directory, err)
			}
		}
	}
	// Device records are complete regardless of the global summary log level.
	if level >= currentLogLevel {
		if err := log.Output(2, entry); err != nil {
			fmt.Fprintf(os.Stderr, "event=logging.global_write_failed udid=%q error=%v\n", udid, err)
		}
	}
}

// 便捷方法
func (app *application) addDebugLog(udid, message string) {
	app.addLogWithLevel(udid, message, logLevelDebug)
}

func (app *application) addInfoLog(udid, message string) {
	app.addLogWithLevel(udid, message, logLevelInfo)
}

func (app *application) addWarnLog(udid, message string) {
	app.addLogWithLevel(udid, message, logLevelWarn)
}

func (app *application) addErrorLog(udid, message string) {
	app.addLogWithLevel(udid, message, logLevelError)
}
