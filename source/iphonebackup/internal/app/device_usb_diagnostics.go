package app

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"unicode/utf8"
)

// 仅开发期本机只读诊断；不拨号、不执行命令、不提权、不读 serial 或配对文件。
const (
	procSelfMountsPath      = "/proc/self/mounts"
	procNetUnixPath         = "/proc/net/unix"
	sysBusUSBDevicesPath    = "/sys/bus/usb/devices"
	appleUSBVendorID        = "05ac"
	unixAcceptConnFlags     = "00010000"
	maxProcNetUnixBytes     = 8 << 20
	maxProcNetUnixLineBytes = 64 << 10
	maxProcMountsBytes      = 1 << 20
	maxUSBMountItems        = 32
	maxUSBSysfsEntries      = 512
	maxUSBDeviceDirEntries  = 256
	maxUSBDiagnosticDevices = 16
	maxUSBInterfaces        = 32
	maxUSBAttributeBytes    = 256
	maxUSBDiagnosticText    = 4096
	maxUSBDiagnosticError   = 2048
	maxUSBLogTailBytes      = 64 << 10
	maxUSBLogTailLines      = 200
)

type deviceUSBDiagnosticsReport struct {
	Socket  usbSocketDiagnostics   `json:"socket"`
	Mounts  usbMountDiagnostics    `json:"mounts"`
	Devices []usbDeviceDiagnostics `json:"devices"`
	Log     usbLogDiagnostics      `json:"log"`
}

type usbSocketDiagnostics struct {
	Path      string `json:"path"`
	Exists    bool   `json:"exists"`
	Mode      string `json:"mode"`
	Listening bool   `json:"listening"`
	Error     string `json:"error"`
}

type usbMountDiagnostics struct {
	Source string         `json:"source"`
	Status string         `json:"status"`
	Items  []usbMountItem `json:"items"`
	Error  string         `json:"error"`
}

type usbMountItem struct {
	Source     string `json:"source"`
	Target     string `json:"target"`
	Filesystem string `json:"filesystem"`
	Options    string `json:"options"`
}

type usbDeviceDiagnostics struct {
	Bus           string                    `json:"bus"`
	Device        string                    `json:"device"`
	VendorID      string                    `json:"vendorId"`
	ProductID     string                    `json:"productId"`
	Manufacturer  string                    `json:"manufacturer"`
	Product       string                    `json:"product"`
	Speed         string                    `json:"speed"`
	Configuration string                    `json:"configuration"`
	Interfaces    []usbInterfaceDiagnostics `json:"interfaces"`
	Error         string                    `json:"error"`
}

type usbInterfaceDiagnostics struct {
	Name   string `json:"name"`
	Driver string `json:"driver"`
}

type usbLogDiagnostics struct {
	Path      string `json:"path"`
	Readable  bool   `json:"readable"`
	Output    string `json:"output"`
	Truncated bool   `json:"truncated"`
	Error     string `json:"error"`
}

func (app *application) deviceUSBDiagnostics() deviceUSBDiagnosticsReport {
	socketPath := usbmuxdSocketPath
	if app.usesNativeDevices() {
		socketPath = app.paths.USBMuxSocket
	}
	logPath := filepath.Join(filepath.Dir(app.runtimeConfig.ToolsDir), "logs", "usbmuxd-root.log")
	report := deviceUSBDiagnosticsReport{
		Socket:  usbSocketDiagnostics{Path: capUSBDiagnosticText(socketPath, maxUSBDiagnosticText)},
		Mounts:  usbMountDiagnostics{Source: procSelfMountsPath, Status: "error", Items: []usbMountItem{}},
		Devices: []usbDeviceDiagnostics{},
		Log:     usbLogDiagnostics{Path: capUSBDiagnosticText(logPath, maxUSBDiagnosticText)},
	}
	if runtime.GOOS != "linux" {
		unsupported := usbDiagnosticError("USB diagnostics unsupported on " + runtime.GOOS + "; linux only")
		report.Socket.Error, report.Mounts.Error, report.Log.Error = unsupported, unsupported, unsupported
		return report
	}
	if socketPath == "" {
		report.Socket.Error = usbDiagnosticError("socket path not configured")
	} else {
		report.Socket = inspectUSBMuxSocket(socketPath, procNetUnixPath)
	}
	report.Mounts = readUSBMounts(procSelfMountsPath)
	report.Devices = readAppleUSBDevices(sysBusUSBDevicesPath)
	if app.runtimeConfig.ToolsDir == "" {
		// 不在工作目录猜测日志，也不初始化任何业务目录。
		report.Log.Error = usbDiagnosticError("log unreadable: tools directory not configured")
	} else {
		report.Log = readUSBMuxLogTail(logPath)
	}
	return report
}

// Lstat 和 /proc/net/unix 分别报告文件和 listen 状态；不连接 socket。
func inspectUSBMuxSocket(path, procNetUnix string) usbSocketDiagnostics {
	result := usbSocketDiagnostics{Path: capUSBDiagnosticText(path, maxUSBDiagnosticText)}
	var problems []string
	info, err := os.Lstat(path)
	switch {
	case err == nil:
		result.Exists, result.Mode = true, info.Mode().String()
		if info.Mode()&os.ModeSocket == 0 {
			problems = append(problems, "path is not a unix socket")
		}
	case errors.Is(err, fs.ErrNotExist):
		problems = append(problems, "socket missing")
	default:
		problems = append(problems, "socket stat failed: "+err.Error())
	}
	result.Listening, err = unixSocketListening(procNetUnix, path)
	if err != nil {
		problems = append(problems, "listen state unknown: "+err.Error())
	} else if !result.Listening {
		problems = append(problems, "no listening entry in "+procNetUnix)
	}
	result.Error = usbDiagnosticError(strings.Join(problems, "; "))
	return result
}

func unixSocketListening(procNetUnix, socketPath string) (bool, error) {
	file, _, err := openUSBDiagnosticFile(procNetUnix)
	if err != nil {
		return false, err
	}
	defer file.Close()
	limited := &io.LimitedReader{R: file, N: maxProcNetUnixBytes + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), maxProcNetUnixLineBytes)
	malformed := false
	for scanner.Scan() {
		if limited.N <= 0 {
			return false, fmt.Errorf("unix socket table exceeds %d bytes; scan truncated", maxProcNetUnixBytes)
		}
		line := scanner.Text()
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "Num") {
			continue
		}
		flags, path, ok := parseProcNetUnixLine(line)
		if !ok {
			malformed = true
			continue
		}
		if socketPath != "" && flags == unixAcceptConnFlags && path == socketPath {
			return true, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return false, err
	}
	if malformed {
		return false, errors.New("malformed unix socket table")
	}
	return false, nil
}

// Path 是前七个字段之后的原样剩余部分：保留内部/尾部空格，不做前缀匹配。
func parseProcNetUnixLine(line string) (flags, path string, ok bool) {
	rest := strings.TrimRight(line, "\r\n")
	var fields [7]string
	for i := range fields {
		rest = strings.TrimLeft(rest, " \t")
		if rest == "" {
			return "", "", false
		}
		end := strings.IndexAny(rest, " \t")
		if end < 0 {
			end = len(rest)
		}
		fields[i], rest = rest[:end], rest[end:]
	}
	return fields[3], strings.TrimLeft(rest, " \t"), true
}

func readUSBMounts(path string) usbMountDiagnostics {
	result := usbMountDiagnostics{Source: capUSBDiagnosticText(path, maxUSBDiagnosticText), Status: "error", Items: []usbMountItem{}}
	data, truncated, err := readBoundedRegularFile(path, maxProcMountsBytes)
	if err != nil {
		result.Error = usbDiagnosticError("mounts unreadable: " + err.Error())
		return result
	}
	if truncated {
		// 不把字节上限处的残缺行误报为完整挂载。
		end := strings.LastIndexByte(string(data), '\n')
		data = data[:end+1]
	}
	malformed := false
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		item, ok := parseUSBMountLine(line)
		if !ok {
			malformed = true
			continue
		}
		if !usbMountRelevant(item) {
			continue
		}
		if len(result.Items) >= maxUSBMountItems {
			truncated = true
			break
		}
		for _, field := range []*string{&item.Source, &item.Target, &item.Filesystem, &item.Options} {
			if len(*field) > maxUSBDiagnosticText {
				truncated = true
			}
			*field = capUSBDiagnosticText(*field, maxUSBDiagnosticText)
		}
		result.Items = append(result.Items, item)
	}
	switch {
	case truncated:
		result.Status = "truncated"
		result.Error = usbDiagnosticError("mount listing truncated by byte, item or field limit")
	case malformed:
		result.Status = "error"
		result.Error = usbDiagnosticError("mount listing contains malformed lines")
	case len(result.Items) > 0:
		result.Status = "found"
	default:
		result.Status = "not_found"
	}
	return result
}

func parseUSBMountLine(line string) (usbMountItem, bool) {
	fields := strings.Fields(line)
	if len(fields) != 6 {
		return usbMountItem{}, false
	}
	return usbMountItem{
		Source:     unescapeMountField(fields[0]),
		Target:     unescapeMountField(fields[1]),
		Filesystem: unescapeMountField(fields[2]),
		Options:    unescapeMountField(fields[3]),
	}, true
}

func usbMountRelevant(item usbMountItem) bool {
	for _, value := range []string{item.Source, item.Target, item.Filesystem} {
		if strings.Contains(strings.ToLower(value), "gphoto") {
			return true
		}
	}
	return item.Target == "/share/mtp_external" || strings.HasPrefix(item.Target, "/share/mtp_external/") || item.Filesystem == "usbfs" || item.Source == "usbfs"
}

// 目录级错误用仅含 error 的条目报告（无顶层 devices.error），interfaces 始终为数组。
func readAppleUSBDevices(dir string) []usbDeviceDiagnostics {
	devices := []usbDeviceDiagnostics{}
	names, truncated, err := readDirNamesBounded(dir, maxUSBSysfsEntries)
	if err != nil {
		return append(devices, usbDeviceDiagnostics{Interfaces: []usbInterfaceDiagnostics{}, Error: usbDiagnosticError("usb sysfs unreadable: " + err.Error())})
	}
	sort.Strings(names)
	for _, name := range names {
		if strings.Contains(name, ":") {
			continue // 接口节点在所属设备下读取。
		}
		base := filepath.Join(dir, name)
		vendor, err := readUSBSysfsAttribute(base, "idVendor")
		if err != nil || !strings.EqualFold(vendor, appleUSBVendorID) {
			continue
		}
		if len(devices) >= maxUSBDiagnosticDevices {
			truncated = true
			break
		}
		devices = append(devices, readAppleUSBDevice(base, name, vendor))
	}
	if truncated {
		devices = append(devices, usbDeviceDiagnostics{Interfaces: []usbInterfaceDiagnostics{}, Error: usbDiagnosticError("usb device listing truncated by entry or device limit")})
	}
	return devices
}

func readAppleUSBDevice(base, name, vendor string) usbDeviceDiagnostics {
	device := usbDeviceDiagnostics{VendorID: vendor, Interfaces: []usbInterfaceDiagnostics{}}
	var problems []string
	// 显式白名单；不扫描属性内容，serial 永不打开。
	attributes := []struct {
		name     string
		target   *string
		required bool
	}{
		{"busnum", &device.Bus, true},
		{"devnum", &device.Device, true},
		{"idProduct", &device.ProductID, true},
		{"manufacturer", &device.Manufacturer, false},
		{"product", &device.Product, false},
		{"speed", &device.Speed, true},
		{"configuration", &device.Configuration, false},
	}
	for _, attribute := range attributes {
		value, err := readUSBSysfsAttribute(base, attribute.name)
		*attribute.target = value
		if err != nil && (attribute.required || !errors.Is(err, fs.ErrNotExist)) {
			problems = append(problems, attribute.name+": "+err.Error())
		}
	}
	entries, truncated, err := readDirNamesBounded(base, maxUSBDeviceDirEntries)
	if err != nil {
		problems = append(problems, "interfaces: "+err.Error())
	}
	sort.Strings(entries)
	for _, entry := range entries {
		if !strings.HasPrefix(entry, name+":") {
			continue
		}
		if len(device.Interfaces) >= maxUSBInterfaces {
			truncated = true
			break
		}
		iface := usbInterfaceDiagnostics{Name: capUSBDiagnosticText(entry, maxUSBDiagnosticText)}
		target, err := os.Readlink(filepath.Join(base, entry, "driver"))
		switch {
		case err == nil:
			iface.Driver = capUSBDiagnosticText(filepath.Base(target), maxUSBDiagnosticText)
		case !errors.Is(err, fs.ErrNotExist):
			problems = append(problems, entry+" driver: "+err.Error())
		}
		device.Interfaces = append(device.Interfaces, iface)
	}
	if truncated {
		problems = append(problems, "interface listing truncated by entry or interface limit")
	}
	device.Error = usbDiagnosticError(strings.Join(problems, "; "))
	return device
}

func readUSBSysfsAttribute(base, name string) (string, error) {
	data, truncated, err := readBoundedRegularFile(filepath.Join(base, name), maxUSBAttributeBytes)
	if err != nil {
		return "", err
	}
	value := capUSBDiagnosticText(strings.TrimSpace(string(data)), maxUSBAttributeBytes)
	if truncated {
		return value, fmt.Errorf("attribute exceeds %d bytes; truncated", maxUSBAttributeBytes)
	}
	return value, nil
}

func readUSBMuxLogTail(path string) usbLogDiagnostics {
	result := usbLogDiagnostics{Path: capUSBDiagnosticText(path, maxUSBDiagnosticText)}
	file, info, err := openUSBDiagnosticFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			result.Error = usbDiagnosticError("log missing: " + err.Error())
		} else {
			result.Error = usbDiagnosticError("log unreadable (no privilege elevation): " + err.Error())
		}
		return result
	}
	defer file.Close()
	offset := info.Size() - maxUSBLogTailBytes
	if offset < 0 {
		offset = 0
	}
	// 多读前一字节，只用于判断首行是否残缺；正文仍不超过 64KiB。
	start := offset
	if start > 0 {
		start--
	}
	data, err := io.ReadAll(io.NewSectionReader(file, start, info.Size()-start))
	if err != nil {
		result.Error = usbDiagnosticError("log unreadable: " + err.Error())
		return result
	}
	cutAtStart := false
	if offset > 0 && len(data) > 0 {
		cutAtStart = data[0] != '\n'
		data = data[1:]
	}
	if cutAtStart {
		// 残缺首行可能丢失凭据键名，必须在脱敏前丢弃。
		end := strings.IndexByte(string(data), '\n')
		if end < 0 {
			data = nil
		} else {
			data = data[end+1:]
		}
	}
	output, cut := usbLogTail([]byte(redactDeviceTrace(string(data))))
	result.Readable, result.Output, result.Truncated = true, output, offset > 0 || cut
	if int64(len(data)) == 0 && info.Size() > 0 && !cutAtStart {
		result.Error = usbDiagnosticError("log changed while reading; tail unavailable")
	}
	return result
}

// 脱敏及 UTF-8 修复可能扩大字节数，再次限制输出尾部字节和行数；保留空行。
func usbLogTail(data []byte) (string, bool) {
	text := strings.ToValidUTF8(string(data), "\uFFFD")
	truncated := false
	if len(text) > maxUSBLogTailBytes {
		start := len(text) - maxUSBLogTailBytes
		for start < len(text) && !utf8.RuneStart(text[start]) {
			start++
		}
		text, truncated = text[start:], true
	}
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return "", truncated
	}
	lines := strings.Split(text, "\n")
	if len(lines) > maxUSBLogTailLines {
		lines, truncated = lines[len(lines)-maxUSBLogTailLines:], true
	}
	return strings.Join(lines, "\n"), truncated
}

// 拒绝 FIFO/设备/最终符号链接；显式 O_NONBLOCK 防止替换为 FIFO 后的 open 等待。
// procfs/sysfs 的上级目录软链可正常遍历。普通本机文件不使用 goroutine 或网络 I/O。
func openUSBDiagnosticFile(path string) (*os.File, os.FileInfo, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s: not a regular file (%s)", path, before.Mode().Type())
	}
	flags := os.O_RDONLY
	if runtime.GOOS == "linux" {
		flags |= syscall.O_NONBLOCK
	}
	file, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return nil, nil, err
	}
	opened, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		file.Close()
		return nil, nil, fmt.Errorf("%s: changed while opening", path)
	}
	return file, opened, nil
}

func readBoundedRegularFile(path string, limit int64) ([]byte, bool, error) {
	file, _, err := openUSBDiagnosticFile(path)
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > limit {
		return data[:limit], true, nil
	}
	return data, false, nil
}

func readDirNamesBounded(dir string, limit int) ([]string, bool, error) {
	if limit <= 0 {
		return nil, false, errors.New("directory entry limit must be positive")
	}
	before, err := os.Stat(dir) // sysfs 设备目录本身是软链。
	if err != nil {
		return nil, false, err
	}
	if !before.IsDir() {
		return nil, false, fmt.Errorf("%s: not a directory", dir)
	}
	flags := os.O_RDONLY
	if runtime.GOOS == "linux" {
		flags |= syscall.O_NONBLOCK
	}
	handle, err := os.OpenFile(dir, flags, 0)
	if err != nil {
		return nil, false, err
	}
	defer handle.Close()
	opened, err := handle.Stat()
	if err != nil {
		return nil, false, err
	}
	if !opened.IsDir() || !os.SameFile(before, opened) {
		return nil, false, fmt.Errorf("%s: directory changed while opening", dir)
	}
	names, err := handle.Readdirnames(limit)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, err
	}
	if len(names) < limit {
		return names, false, nil
	}
	more, err := handle.Readdirnames(1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, err
	}
	return names, len(more) > 0, nil
}

func usbDiagnosticError(message string) string {
	return capUSBDiagnosticText(redactDeviceTrace(message), maxUSBDiagnosticError)
}

// JSON 可保留挂载转义后的控制字符；只修复 UTF-8 并限长，不改变路径语义。
func capUSBDiagnosticText(value string, limit int) string {
	value = strings.ToValidUTF8(value, "\uFFFD")
	if len(value) <= limit {
		return value
	}
	cut := limit - 3
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut] + "..."
}
