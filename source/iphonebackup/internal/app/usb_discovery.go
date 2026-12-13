package app

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"iphonebackup/internal/i18n"
)

const usbDiscoveryWindow = 10 * time.Minute

type usbDiscoveryStatus struct {
	Protocol        int    `json:"protocol"`
	Token           string `json:"token"`
	Requested       bool   `json:"requested"`
	Active          bool   `json:"active"`
	ExpiresAt       int64  `json:"expires_at"`
	RetainedDevices int    `json:"retained_devices"`
	UpdatedAt       int64  `json:"updated_at"`
	USBRunning      bool   `json:"usb_running"`
	Error           string `json:"error"`
	Supported       bool   `json:"supported"`
	Confirmed       bool   `json:"confirmed"`
}

// Overridden by tests. Only vendor, class and product name are read, never the serial number.
var usbSysfsDevices = "/sys/bus/usb/devices"

const appleUSBVendor = "05ac"

type usbDiagnosis struct {
	CheckedAt     int64    `json:"checked_at"`
	Service       string   `json:"service"`
	PortsReadable bool     `json:"ports_readable"`
	AppleDevices  []string `json:"apple_devices"`
	OtherDevices  int      `json:"other_devices"`
}

type usbDiscoveryReply struct {
	usbDiscoveryStatus
	Diagnosis usbDiagnosis `json:"diagnosis"`
}

func readUSBAttribute(device, name string) string {
	file, err := os.Open(filepath.Join(device, name))
	if err != nil {
		return ""
	}
	defer file.Close()
	data, _ := io.ReadAll(io.LimitReader(file, 128))
	value := strings.Map(func(c rune) rune {
		if c < 0x20 || c == 0x7f || c == 0xfffd {
			return -1
		}
		return c
	}, strings.ToValidUTF8(string(data), ""))
	return strings.TrimSpace(value)
}

func scanUSBPorts() (readable bool, apple []string, others int) {
	apple = []string{}
	entries, err := os.ReadDir(usbSysfsDevices)
	if err != nil {
		return false, apple, 0
	}
	for _, entry := range entries {
		device := filepath.Join(usbSysfsDevices, entry.Name())
		vendor := readUSBAttribute(device, "idVendor")
		if vendor == "" || readUSBAttribute(device, "bDeviceClass") == "09" {
			continue // interfaces and hubs
		}
		if !strings.EqualFold(vendor, appleUSBVendor) {
			others++
			continue
		}
		if len(apple) < 8 {
			name := readUSBAttribute(device, "product")
			if name == "" {
				name = "Apple"
			}
			apple = append(apple, name)
		}
	}
	return true, apple, others
}

func (app *application) usbDiagnosis() usbDiagnosis {
	result := usbDiagnosis{CheckedAt: time.Now().Unix()}
	switch status := app.readUSBDiscoveryStatus(); {
	case status.Supported:
		result.Service = "ok"
	case status.Error == "usb_discovery_invalid_status":
		result.Service = "invalid"
	case status.Error == "usb_discovery_stale_status":
		result.Service = "stale"
	default:
		result.Service = "missing"
	}
	result.PortsReadable, result.AppleDevices, result.OtherDevices = scanUSBPorts()
	return result
}

func (app *application) usbDiscoveryReply(status usbDiscoveryStatus) usbDiscoveryReply {
	return usbDiscoveryReply{usbDiscoveryStatus: status, Diagnosis: app.usbDiagnosis()}
}

// One line per "start adding" click, so the log shows whether the click reached the
// service and what was on the USB ports at that moment.
func (app *application) logUSBDiscoveryStart(reply usbDiscoveryReply, result string) {
	d := reply.Diagnosis
	app.addLog("SYSTEM", fmt.Sprintf("event=usb.discovery.start result=%s service=%s ports_readable=%t apple_devices=%d apple_products=%q other_usb_devices=%d",
		result, d.Service, d.PortsReadable, len(d.AppleDevices), strings.Join(d.AppleDevices, ","), d.OtherDevices))
}

func discoveryTokenValid(token string) bool {
	if len(token) != 32 {
		return false
	}
	_, err := hex.DecodeString(token)
	return err == nil
}

func (app *application) readUSBDiscoveryStatus() usbDiscoveryStatus {
	result := usbDiscoveryStatus{Error: "usb_discovery_unavailable"}
	if !app.usesNativeDevices() || app.paths.RuntimeDir == "" {
		return result
	}
	path := filepath.Join(app.paths.RuntimeDir, "usb-discovery.status")
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() > 4096 {
		return result
	}
	file, err := os.Open(path)
	if err != nil {
		return result
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil || !os.SameFile(before, after) {
		return result
	}
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &result) != nil {
		return usbDiscoveryStatus{Error: "usb_discovery_invalid_status"}
	}
	now := time.Now().Unix()
	if result.Protocol != 1 || result.Token != "" && !discoveryTokenValid(result.Token) || result.RetainedDevices < 0 || result.ExpiresAt < 0 || result.Active && (!result.Requested || !result.USBRunning || result.ExpiresAt == 0) {
		return usbDiscoveryStatus{Error: "usb_discovery_invalid_status"}
	}
	if result.UpdatedAt < now-5 || result.UpdatedAt > now+2 {
		return usbDiscoveryStatus{Error: "usb_discovery_stale_status"}
	}
	result.Supported = true
	result.Confirmed = true
	return result
}

func (app *application) usbDiscoverySnapshot() usbDiscoveryStatus {
	app.usbDiscoveryMu.Lock()
	defer app.usbDiscoveryMu.Unlock()
	return app.usbDiscoveryStatusUnsafe()
}

var errUSBDiscoveryConflict = errors.New("usb_discovery_conflict")
var errUSBDiscoveryRestoreBusy = errors.New("usb_discovery_restore_busy")

func (app *application) restoreRunning() bool {
	app.mu.RLock()
	defer app.mu.RUnlock()
	return len(app.restoreTargets) > 0
}

// 每个新发现请求都会让 USB 服务重新枚举一次，窗口内还会接管新插入的苹果设备；
// 还原写手机前先把仍开着的窗口关掉。调用前已登记 restoreTargets，之后不会再有新窗口。
func (app *application) closeUSBDiscoveryForRestore() {
	app.usbDiscoveryMu.Lock()
	token, deadline, _, err := app.usbDiscoveryOwnerUnsafe(app.usbDiscoveryStatusUnsafe())
	app.usbDiscoveryMu.Unlock()
	if err != nil || token == "" || deadline <= time.Now().Unix() {
		return
	}
	if _, err := app.requestUSBDiscovery("stop", token, ""); err != nil {
		app.addErrorLog("SYSTEM", fmt.Sprintf("event=usb.discovery.restore_close_failed error=%v", err))
		return
	}
	app.addLog("SYSTEM", "event=usb.discovery.closed_for_restore")
	app.broadcastStatus()
}

const usbRestoreHoldFile = "usb-restore.hold"

// USB 服务每秒看一次这个标记：在，就不接管新设备、不重新扫描，已连接的手机照常收发。
// 调用时持有 usbRestoreHoldMu。
func (app *application) syncUSBRestoreHoldUnsafe() error {
	if !app.usesNativeDevices() || app.paths.RuntimeDir == "" {
		return nil
	}
	path := filepath.Join(app.paths.RuntimeDir, usbRestoreHoldFile)
	if app.usbRestoreHolds > 0 {
		return writeFileAtomic(path, []byte("1\n"), 0755)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// USB 服务启动前对齐一次：上次异常退出留下的标记在这里删掉，还原仍在写手机时保留。
func (app *application) syncUSBRestoreHold() error {
	app.usbRestoreHoldMu.Lock()
	defer app.usbRestoreHoldMu.Unlock()
	return app.syncUSBRestoreHoldUnsafe()
}

// 写手机期间保持，返回的函数在写完后解除。标记写不进去只记日志，不让还原失败。
func (app *application) holdUSBForRestore() func() {
	change := func(delta int, event string) {
		app.usbRestoreHoldMu.Lock()
		app.usbRestoreHolds += delta
		err := app.syncUSBRestoreHoldUnsafe()
		app.usbRestoreHoldMu.Unlock()
		if err != nil {
			app.addErrorLog("SYSTEM", fmt.Sprintf("event=usb.restore_hold.%s_failed error=%v", event, err))
		}
	}
	change(1, "set")
	return func() { change(-1, "clear") }
}

// C ignores every repeated token, even a changed deadline. A stop therefore
// needs a different wire token. This involution preserves all 32 hex digits
// (including case) and lets the two-line request itself recover the tombstone.
func discoveryStopToken(token string) string {
	const from, to = "0123456789abcdefABCDEF", "89abcdef01234567BADCFE"
	return strings.Map(func(c rune) rune { return rune(to[strings.IndexRune(from, c)]) }, token)
}

// The last accepted request outranks a lagging C acknowledgement. In particular,
// a Go restart must not discard an unacknowledged stop or reopen its token.
// Call only under usbDiscoveryMu. Reading never changes the in-memory owner.
func (app *application) usbDiscoveryOwnerUnsafe(status usbDiscoveryStatus) (string, int64, bool, error) {
	if app.usbDiscoveryToken != "" {
		return app.usbDiscoveryToken, app.usbDiscoveryDeadline, app.usbDiscoveryDeadline == 0, nil
	}
	path := filepath.Join(app.paths.RuntimeDir, "usb-discovery.request")
	before, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return status.Token, status.ExpiresAt, false, nil
	}
	if err != nil {
		return "", 0, false, err
	}
	if !before.Mode().IsRegular() || before.Size() > 128 {
		return "", 0, false, errors.New("invalid_usb_discovery_request")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", 0, false, err
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil || !os.SameFile(before, after) {
		return "", 0, false, errors.New("invalid_usb_discovery_request")
	}
	data, err := io.ReadAll(io.LimitReader(file, 129))
	lines := strings.Split(string(data), "\n")
	if err != nil || len(data) > 128 || len(lines) != 3 || lines[2] != "" || !discoveryTokenValid(lines[1]) {
		return "", 0, false, errors.New("invalid_usb_discovery_request")
	}
	deadline, err := strconv.ParseInt(lines[0], 10, 64)
	if err != nil || deadline < 0 {
		return "", 0, false, errors.New("invalid_usb_discovery_request")
	}
	token := lines[1]
	if deadline == 0 {
		token = discoveryStopToken(token)
	}
	return token, deadline, deadline == 0, nil
}

func (app *application) usbDiscoveryStatusUnsafe() usbDiscoveryStatus {
	result := app.readUSBDiscoveryStatus()
	token, deadline, stopped, err := app.usbDiscoveryOwnerUnsafe(result)
	if err != nil {
		result.Supported, result.Confirmed = false, false
		result.Error = "usb_discovery_unavailable"
		return result
	}
	wireToken := token
	if stopped {
		wireToken = discoveryStopToken(token)
	}
	if token != "" && (!result.Supported || result.Token != wireToken || deadline == 0 && (result.Requested || result.ExpiresAt != 0)) {
		result.Confirmed = false
		result.Requested = deadline > time.Now().Unix()
		result.ExpiresAt = deadline
		if deadline != 0 {
			result.Active = false
		}
	}
	result.Token = token
	return result
}

func (app *application) requestUSBDiscovery(action, token, expectedToken string) (usbDiscoveryStatus, error) {
	app.usbDiscoveryMu.Lock()
	defer app.usbDiscoveryMu.Unlock()
	status := app.usbDiscoveryStatusUnsafe()
	if action != "start" && action != "stop" || !discoveryTokenValid(token) || expectedToken != "" && !discoveryTokenValid(expectedToken) {
		return status, errors.New("invalid_usb_discovery_request")
	}
	restoring := app.restoreRunning()
	if action == "start" && restoring {
		return status, errUSBDiscoveryRestoreBusy
	}
	if !status.Supported {
		return status, errors.New("usb_discovery_unavailable")
	}
	current, deadline, _, err := app.usbDiscoveryOwnerUnsafe(status)
	if err != nil {
		return status, err
	}
	if current == token {
		if action == "start" {
			if deadline <= time.Now().Unix() || status.Confirmed && !status.Requested {
				return status, errUSBDiscoveryConflict
			}
			return status, nil // Idempotent, never renew or rewrite.
		}
		if deadline == 0 {
			return status, nil
		}
	} else if current != expectedToken {
		return status, errUSBDiscoveryConflict
	}
	// 还原期间只有真正开着的窗口才写停止请求：每个新请求都会让 USB 服务重新枚举一次。
	if restoring && deadline <= time.Now().Unix() {
		return status, nil
	}
	wireToken := token
	if action == "start" {
		deadline = time.Now().Add(usbDiscoveryWindow).Unix()
	} else {
		deadline = 0
		wireToken = discoveryStopToken(token)
	}
	data := []byte(fmt.Sprintf("%d\n%s\n", deadline, wireToken))
	if err := writeFileAtomic(filepath.Join(app.paths.RuntimeDir, "usb-discovery.request"), data, 0755); err != nil {
		return status, err
	}
	app.usbDiscoveryToken, app.usbDiscoveryDeadline = token, deadline
	return app.usbDiscoveryStatusUnsafe(), nil
}

func (app *application) handleUSBDiscovery(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, app.usbDiscoveryReply(app.usbDiscoverySnapshot()))
	case http.MethodPost:
		var body struct {
			Action        string  `json:"action"`
			Token         string  `json:"token"`
			ExpectedToken *string `json:"expected_token"`
		}
		decodeErr := decodeRequestJSON(r, &body)
		// The page sends "check" when the service is already known to be unavailable,
		// so that click is recorded too. It never touches the discovery request.
		if decodeErr == nil && body.Action == "check" && body.Token == "" && body.ExpectedToken == nil {
			reply := app.usbDiscoveryReply(app.usbDiscoverySnapshot())
			result := "unavailable"
			if reply.Supported {
				result = "not_requested"
			}
			app.logUSBDiscoveryStart(reply, result)
			writeJSON(w, http.StatusOK, reply)
			return
		}
		if decodeErr != nil || body.Action != "start" && body.Action != "stop" ||
			!discoveryTokenValid(body.Token) || body.ExpectedToken == nil || *body.ExpectedToken != "" && !discoveryTokenValid(*body.ExpectedToken) {
			writeError(w, http.StatusBadRequest, i18n.InvalidJSON)
			return
		}
		status, err := app.requestUSBDiscovery(body.Action, body.Token, *body.ExpectedToken)
		reply := app.usbDiscoveryReply(status)
		code, message, result := http.StatusServiceUnavailable, "usb_discovery_unavailable", "unavailable"
		if errors.Is(err, errUSBDiscoveryConflict) {
			code, message, result = http.StatusConflict, "usb_discovery_conflict", "conflict"
		} else if errors.Is(err, errUSBDiscoveryRestoreBusy) {
			code, message, result = http.StatusConflict, "usb_discovery_restore_busy", "restore_busy"
		} else if err == nil {
			result = "started"
		}
		if body.Action == "start" {
			app.logUSBDiscoveryStart(reply, result)
		}
		if err != nil {
			writeJSON(w, code, map[string]any{"error": message, "code": message, "usb_discovery": reply})
			return
		}
		writeJSON(w, http.StatusAccepted, reply)
		app.broadcastStatus()
	default:
		writeError(w, http.StatusMethodNotAllowed, i18n.MethodNotAllowed)
	}
}
