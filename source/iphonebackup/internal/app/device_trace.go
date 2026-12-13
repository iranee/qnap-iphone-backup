package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"iphonebackup/internal/i18n"
	"net/http"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	deviceTraceCapacity     = 512
	deviceTraceDefaultLimit = 200
	deviceTraceStdoutLimit  = 16 << 10
	deviceTraceStderrLimit  = 4 << 10
)

var (
	traceIdentifierPattern = regexp.MustCompile(`[0-9a-fA-F][0-9a-fA-F-]{23,}[0-9a-fA-F]`)
	traceUDIDPattern       = regexp.MustCompile(`^(?:[0-9a-fA-F]{40}|[0-9a-fA-F]{8}-[0-9a-fA-F]{16})$`)
	traceDataPattern       = regexp.MustCompile(`(?s)<data>.*?(?:</data>|$)`)
	traceSecretKeyPattern  = regexp.MustCompile(`(?is)(<key>[^<]*(?:private|secret|token|password|escrow|certificate|hostid|systembuid|ticket)[^<]*</key>\s*<(?:string|integer|real)>)[^<]*`)
	traceSecretLinePattern = regexp.MustCompile(`(?im)^(\s*[A-Za-z0-9_]*(?:private|secret|token|password|escrow|certificate|hostid|systembuid|ticket)[A-Za-z0-9_]*\s*[:=]\s*).+$`)
)

// redactDeviceTrace 去掉设备标识、二进制字段和凭据类键值后再展示。
// 形似 UDID 的标识换成不可逆的设备代号，界面据此显示对应设备的型号。
func redactDeviceTrace(text string) string {
	text = traceDataPattern.ReplaceAllString(text, "<data>[二进制数据已省略]</data>")
	text = traceSecretKeyPattern.ReplaceAllString(text, "${1}[已脱敏]")
	text = traceSecretLinePattern.ReplaceAllString(text, "${1}[已脱敏]")
	return traceIdentifierPattern.ReplaceAllStringFunc(text, func(match string) string {
		if traceUDIDPattern.MatchString(match) {
			return "[" + traceDeviceID(match) + "]"
		}
		return "[标识已脱敏]"
	})
}

type deviceCallRecord struct {
	Sequence       uint64         `json:"sequence"`
	StartedAt      time.Time      `json:"startedAt"`
	FinishedAt     *time.Time     `json:"finishedAt"`
	FirstStartedAt *time.Time     `json:"firstStartedAt,omitempty"`
	DurationMs     int64          `json:"durationMs"`
	Repeat         int            `json:"repeat"`
	DeviceID       string         `json:"deviceId"`
	DeviceName     string         `json:"deviceName"`
	Connection     string         `json:"connection"`
	Operation      string         `json:"operation"`
	Arguments      []string       `json:"arguments"`
	Endpoint       string         `json:"endpoint"`
	State          string         `json:"state"`
	ExitCode       *int           `json:"exitCode"`
	Stdout         string         `json:"stdout"`
	Stderr         string         `json:"stderr"`
	StdoutBytes    int64          `json:"stdoutBytes"`
	StderrBytes    int64          `json:"stderrBytes"`
	Error          string         `json:"error"`
	Metadata       map[string]any `json:"metadata"`
	Truncated      bool           `json:"truncated"`
	stdoutCapture  *traceCapture
	stderrCapture  *traceCapture
	signature      [sha256.Size]byte
	stdoutDigest   [sha256.Size]byte
	stderrDigest   [sha256.Size]byte
}

type deviceTrace struct {
	mu       sync.Mutex
	records  []*deviceCallRecord
	sequence uint64
	dropped  bool
}

func (app *application) deviceTrace() *deviceTrace { return &app.deviceCalls }

type deviceCall struct {
	trace  *deviceTrace
	record *deviceCallRecord
	stdout *traceCapture
	stderr *traceCapture
}

func traceDeviceID(udid string) string {
	if udid == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(udid))
	return "device-" + hex.EncodeToString(sum[:])[:16]
}

func traceEndpoint(env []string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(env[i], "USBMUXD_SOCKET_ADDRESS="); ok {
			return value
		}
	}
	return "默认 " + usbmuxdSocketPath
}

func (app *application) beginDeviceCall(d *device, udid, bin string, args, env []string, purpose ...string) *deviceCall {
	record := &deviceCallRecord{
		StartedAt: time.Now(),
		Repeat:    1,
		Operation: filepath.Base(bin),
		Arguments: make([]string, len(args)),
		Endpoint:  redactDeviceTrace(traceEndpoint(env)),
		State:     "running",
		Metadata:  map[string]any{"program": bin},
	}
	for i, arg := range args {
		record.Arguments[i] = redactDeviceTrace(arg)
	}
	if len(purpose) > 0 {
		record.Metadata["purpose"] = purpose[0]
	}
	if d != nil {
		udid = d.UDID
		record.DeviceName, record.Connection = d.Name, d.Connection
	} else if udid != "" {
		app.mu.RLock()
		if known := app.devices[udid]; known != nil {
			record.DeviceName, record.Connection = known.Name, known.Connection
		}
		app.mu.RUnlock()
	}
	record.DeviceID = traceDeviceID(udid)
	record.signature = sha256.Sum256([]byte(strings.Join(append([]string{udid, bin, traceEndpoint(env)}, args...), "\x00")))
	record.DeviceName = redactDeviceTrace(record.DeviceName)
	record.stdoutCapture = &traceCapture{head: true, limit: deviceTraceStdoutLimit}
	record.stderrCapture = &traceCapture{limit: deviceTraceStderrLimit}
	trace := app.deviceTrace()
	trace.mu.Lock()
	trace.sequence++
	record.Sequence = trace.sequence
	trace.records = append(trace.records, record)
	if len(trace.records) > deviceTraceCapacity {
		trace.records = slices.Delete(trace.records, 0, len(trace.records)-deviceTraceCapacity)
		trace.dropped = true
	}
	trace.mu.Unlock()
	return &deviceCall{
		trace:  trace,
		record: record,
		stdout: record.stdoutCapture,
		stderr: record.stderrCapture,
	}
}

// recordRejectedDeviceCall 记录未进入外部程序就被连接准入拒绝的调用。
func (app *application) recordRejectedDeviceCall(d *device, bin string, args []string, err error) {
	app.beginDeviceCall(d, "", bin, args, nil).finish(err, nil)
}

func (call *deviceCall) stdoutWriter(w io.Writer) io.Writer { return call.stdout.tee(w) }
func (call *deviceCall) stderrWriter(w io.Writer) io.Writer { return call.stderr.tee(w) }

func (call *deviceCall) finishOutput(output []byte, err error, ctxErr error) {
	_, _ = call.stdout.Write(output)
	call.finish(err, ctxErr)
}

func (call *deviceCall) finish(err error, ctxErr error) {
	finished := time.Now()
	stdout, stdoutBytes, stdoutCut := call.stdout.snapshot()
	stderr, stderrBytes, stderrCut := call.stderr.snapshot()
	stdoutDigest, stderrDigest := call.stdout.checksum(), call.stderr.checksum()
	trace := call.trace
	trace.mu.Lock()
	defer trace.mu.Unlock()
	record := call.record
	record.FinishedAt = &finished
	record.DurationMs = finished.Sub(record.StartedAt).Milliseconds()
	record.Stdout, record.StdoutBytes = stdout, stdoutBytes
	record.Stderr, record.StderrBytes = stderr, stderrBytes
	record.Truncated = stdoutCut || stderrCut
	record.stdoutDigest, record.stderrDigest = stdoutDigest, stderrDigest
	record.stdoutCapture, record.stderrCapture = nil, nil
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		record.State = "succeeded"
		code := 0
		record.ExitCode = &code
	case errors.Is(ctxErr, context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		record.State, record.Error = "failed", "超时: "+err.Error()
	case errors.Is(ctxErr, context.Canceled) || errors.Is(err, context.Canceled):
		record.State, record.Error = "cancelled", err.Error()
	default:
		record.State, record.Error = "failed", err.Error()
	}
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		record.ExitCode = &code
	}
	record.Error = redactDeviceTrace(record.Error)
	trace.coalesceUnsafe(record)
}

// coalesceUnsafe 把与上一条完全相同的周期性结果合并为计数，避免挤掉其他记录。
func (trace *deviceTrace) coalesceUnsafe(record *deviceCallRecord) {
	index := slices.Index(trace.records, record)
	if index < 1 {
		return
	}
	var previous *deviceCallRecord
	for i := index - 1; i >= 0; i-- {
		if candidate := trace.records[i]; candidate.FinishedAt != nil && sameDeviceCallSignature(candidate, record) {
			previous = candidate
			break
		}
	}
	if previous == nil || !sameDeviceCallResult(previous, record) {
		return
	}
	first := previous.StartedAt
	if previous.FirstStartedAt != nil {
		first = *previous.FirstStartedAt
	}
	record.FirstStartedAt = &first
	record.Repeat = previous.Repeat + 1
	trace.records = slices.DeleteFunc(trace.records, func(item *deviceCallRecord) bool { return item == previous })
}

func sameDeviceCallSignature(a, b *deviceCallRecord) bool {
	return a.signature == b.signature
}

func sameDeviceCallResult(a, b *deviceCallRecord) bool {
	sameExit := (a.ExitCode == nil) == (b.ExitCode == nil) && (a.ExitCode == nil || *a.ExitCode == *b.ExitCode)
	return sameExit && a.State == b.State && a.Stdout == b.Stdout && a.Stderr == b.Stderr && a.Error == b.Error &&
		a.stdoutDigest == b.stdoutDigest && a.stderrDigest == b.stderrDigest && a.Truncated == b.Truncated
}

func (trace *deviceTrace) snapshot(limit int) ([]deviceCallRecord, map[string]any) {
	trace.mu.Lock()
	defer trace.mu.Unlock()
	calls := make([]deviceCallRecord, 0, min(limit, len(trace.records)))
	for i := len(trace.records) - 1; i >= 0 && len(calls) < limit; i-- {
		copy := *trace.records[i]
		if copy.State == "running" {
			copy.Stdout, copy.StdoutBytes, copy.Truncated = copy.stdoutCapture.snapshot()
			var stderrCut bool
			copy.Stderr, copy.StderrBytes, stderrCut = copy.stderrCapture.snapshot()
			copy.Truncated = copy.Truncated || stderrCut
			copy.DurationMs = time.Since(copy.StartedAt).Milliseconds()
		}
		copy.Arguments = slices.Clone(copy.Arguments)
		calls = append(calls, copy)
	}
	retention := map[string]any{"capacity": deviceTraceCapacity, "count": len(trace.records), "truncated": trace.dropped}
	if len(trace.records) > 0 {
		retention["firstSequence"] = trace.records[0].Sequence
		retention["lastSequence"] = trace.records[len(trace.records)-1].Sequence
	}
	return calls, retention
}

type traceCapture struct {
	mu     sync.Mutex
	head   bool
	limit  int
	data   []byte
	total  int64
	digest hash.Hash
}

func (c *traceCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.total += int64(len(p))
	if c.digest == nil {
		c.digest = sha256.New()
	}
	_, _ = c.digest.Write(p)
	if c.head {
		if room := c.limit - len(c.data); room > 0 {
			c.data = append(c.data, p[:min(room, len(p))]...)
		}
		return len(p), nil
	}
	if len(p) >= c.limit {
		c.data = append(c.data[:0], p[len(p)-c.limit:]...)
		return len(p), nil
	}
	if over := len(c.data) + len(p) - c.limit; over > 0 {
		copy(c.data, c.data[over:])
		c.data = c.data[:len(c.data)-over]
	}
	c.data = append(c.data, p...)
	return len(p), nil
}

func (c *traceCapture) tee(w io.Writer) io.Writer {
	return writerFunc(func(p []byte) (int, error) {
		n, err := w.Write(p)
		if n > 0 {
			_, _ = c.Write(p[:n])
		}
		return n, err
	})
}

func (c *traceCapture) checksum() [sha256.Size]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.digest == nil {
		return sha256.Sum256(nil)
	}
	var sum [sha256.Size]byte
	copy(sum[:], c.digest.Sum(nil))
	return sum
}

func (c *traceCapture) snapshot() (string, int64, bool) {
	c.mu.Lock()
	data, total := slices.Clone(c.data), c.total
	c.mu.Unlock()
	truncated := total > int64(len(data))
	if len(data) == 0 {
		return "", total, truncated
	}
	if slices.Contains(data, 0) || !utf8.Valid(trimPartialRune(data, c.head)) {
		return "[二进制输出，共 " + humanSize(total) + "，未显示]", total, truncated
	}
	return redactDeviceTrace(strings.ToValidUTF8(string(data), "")), total, truncated
}

// 截断位置可能落在多字节字符中间，只裁掉边缘残缺字符再判断编码。
func trimPartialRune(data []byte, head bool) []byte {
	for range utf8.UTFMax {
		if utf8.Valid(data) || len(data) == 0 {
			break
		}
		if head {
			data = data[:len(data)-1]
		} else {
			data = data[1:]
		}
	}
	return data
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

type deviceTraceDevice struct {
	DeviceID   string         `json:"deviceId"`
	Name       string         `json:"name"`
	Connection string         `json:"connection"`
	Online     bool           `json:"online"`
	Metadata   map[string]any `json:"metadata"`
}

func (app *application) deviceTraceDevices() []deviceTraceDevice {
	app.mu.RLock()
	defer app.mu.RUnlock()
	out := make([]deviceTraceDevice, 0, len(app.devices))
	for udid, d := range app.devices {
		details := d.Details
		details.OverviewFields = make(map[string]any, len(d.Details.OverviewFields))
		for key, value := range d.Details.OverviewFields {
			if text, ok := value.(string); ok {
				value = redactDeviceTrace(text)
			}
			details.OverviewFields[key] = value
		}
		metadata := map[string]any{
			"device_type":      redactDeviceTrace(d.DeviceType),
			"presence_unknown": d.PresenceUnknown,
			"details":          details,
		}
		if !d.LastSeen.IsZero() {
			metadata["last_seen"] = d.LastSeen
		}
		if d.BatteryKnown {
			metadata["battery_level"] = d.BatteryLevel
		}
		if d.ChargingKnown {
			metadata["is_charging"] = d.IsCharging
		}
		if state, ok := app.deviceOperationStates[udid]; ok {
			metadata["pairing_state"] = state.PairingState
			metadata["pairing_error"] = redactDeviceTrace(state.PairingError)
			metadata["backup_state"] = state.BackupState
		}
		out = append(out, deviceTraceDevice{
			DeviceID:   traceDeviceID(udid),
			Name:       redactDeviceTrace(d.Name),
			Connection: d.Connection,
			Online:     d.IsOnline,
			Metadata:   metadata,
		})
	}
	slices.SortFunc(out, func(a, b deviceTraceDevice) int { return strings.Compare(a.Name+a.DeviceID, b.Name+b.DeviceID) })
	return out
}

func (app *application) handleDeviceCallDiagnostics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
		return
	}
	limit := deviceTraceDefaultLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil && value > 0 {
			limit = min(value, deviceTraceDefaultLimit)
		}
	}
	calls, retention := app.deviceTrace().snapshot(limit)
	app.mu.RLock()
	services := app.connectionServicesUnsafe()
	app.mu.RUnlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"generatedAt": time.Now(),
		"retention":   retention,
		"devices":     app.deviceTraceDevices(),
		"services":    services,
		"usb":         app.deviceUSBDiagnostics(),
		"calls":       calls,
	})
}
