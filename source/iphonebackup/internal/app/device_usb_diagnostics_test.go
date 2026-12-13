package app

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeUSBDiagnosticFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const usbDiagnosticProcNetUnixHeader = "Num       RefCount Protocol Flags    Type St Inode Path\n"

func TestUSBDiagnosticsProcNetUnixRequiresListeningFlagAndExactPath(t *testing.T) {
	proc := filepath.Join(t.TempDir(), "unix")
	writeUSBDiagnosticFile(t, proc, usbDiagnosticProcNetUnixHeader+
		"0000000000000000: 00000002 00000000 00010000 0001 01 1001 /var/run/usbmuxd.old\n"+
		"0000000000000000: 00000003 00000000 00000000 0001 03 1002 /var/run/usbmuxd\n"+
		"0000000000000000: 00000002 00000000 00010000 0001 01 1003 /tmp/with space/usbmuxd.sock\n"+
		"0000000000000000: 00000002 00000000 00010000 0001 01 1004\n")
	for path, want := range map[string]bool{
		"/var/run/usbmuxd":             false, // 存在条目但非 listen
		"/var/run/usbmuxd.old":         true,
		"/var/run/usbmux":              false, // 前缀不算匹配
		"/tmp/with space/usbmuxd.sock": true,
		"":                             false, // 匿名 socket 不匹配空路径
	} {
		got, err := unixSocketListening(proc, path)
		if err != nil || got != want {
			t.Fatalf("listening(%q) = %v, %v; want %v", path, got, err, want)
		}
	}
	flags, path, ok := parseProcNetUnixLine("0000000000000000: 00000002 00000000 00010000 0001 01 1003 /tmp/a  b")
	if !ok || flags != unixAcceptConnFlags || path != "/tmp/a  b" {
		t.Fatalf("parse = %q %q %v", flags, path, ok)
	}
	if _, _, ok := parseProcNetUnixLine("0000000000000000: 00000002 00000000"); ok {
		t.Fatal("short line parsed")
	}
}

func TestUSBDiagnosticsSocketMissingAndNonSocket(t *testing.T) {
	dir := t.TempDir()
	proc := filepath.Join(dir, "unix")
	writeUSBDiagnosticFile(t, proc, usbDiagnosticProcNetUnixHeader)
	missing := inspectUSBMuxSocket(filepath.Join(dir, "absent.sock"), proc)
	if missing.Exists || missing.Listening || missing.Mode != "" || !strings.Contains(missing.Error, "socket missing") {
		t.Fatalf("missing socket = %+v", missing)
	}
	regular := filepath.Join(dir, "regular.sock")
	writeUSBDiagnosticFile(t, regular, "")
	got := inspectUSBMuxSocket(regular, proc)
	if !got.Exists || got.Listening || !strings.HasPrefix(got.Mode, "-") || !strings.Contains(got.Error, "not a unix socket") {
		t.Fatalf("regular file = %+v", got)
	}
	unreadable := inspectUSBMuxSocket(regular, filepath.Join(dir, "no-proc"))
	if unreadable.Listening || !strings.Contains(unreadable.Error, "listen state unknown") {
		t.Fatalf("missing proc table = %+v", unreadable)
	}
}

func TestUSBDiagnosticsSocketLstatReportsListener(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("unix socket mode semantics are linux only")
	}
	dir := t.TempDir()
	socket := filepath.Join(dir, "mux.sock")
	listener, err := net.Listen("unix", socket) // 测试自建监听；被测代码不拨号。
	if err != nil {
		t.Skipf("unix listener unavailable: %v", err)
	}
	defer listener.Close()
	proc := filepath.Join(dir, "unix")
	writeUSBDiagnosticFile(t, proc, usbDiagnosticProcNetUnixHeader+
		"0000000000000000: 00000002 00000000 00010000 0001 01 2001 "+socket+"\n")
	got := inspectUSBMuxSocket(socket, proc)
	if !got.Exists || !got.Listening || !strings.HasPrefix(got.Mode, "S") || got.Error != "" {
		t.Fatalf("listener = %+v", got)
	}
}

func TestUSBDiagnosticsMountsFilterAndUnescape(t *testing.T) {
	mounts := filepath.Join(t.TempDir(), "mounts")
	writeUSBDiagnosticFile(t, mounts, strings.Join([]string{
		`proc /proc proc rw,nosuid 0 0`,
		`gphotofs /share/External/iPhone\040Photos fuse.gphotofs rw,nosuid,user_id=0 0 0`,
		`/dev/sdc1 /share/mtp_external/Apple\040iPhone fuse.mtp ro 0 0`,
		`/dev/sdd1 /share/mtp_externalX ext4 rw 0 0`,
		`usbfs /proc/bus/usb usbfs rw 0 0`,
		`tmpfs /run tmpfs rw 0 0`,
	}, "\n")+"\n")
	got := readUSBMounts(mounts)
	if got.Status != "found" || got.Error != "" || len(got.Items) != 3 {
		t.Fatalf("mounts = %+v", got)
	}
	if got.Items[0].Target != "/share/External/iPhone Photos" || got.Items[0].Filesystem != "fuse.gphotofs" || got.Items[0].Options != "rw,nosuid,user_id=0" {
		t.Fatalf("gphoto item = %+v", got.Items[0])
	}
	if got.Items[1].Target != "/share/mtp_external/Apple iPhone" || got.Items[2].Source != "usbfs" {
		t.Fatalf("items = %+v", got.Items)
	}
}

func TestUSBDiagnosticsMountsEmptyMissingAndTruncated(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty")
	writeUSBDiagnosticFile(t, empty, "proc /proc proc rw 0 0\n")
	got := readUSBMounts(empty)
	if got.Status != "not_found" || got.Items == nil {
		t.Fatalf("empty mounts = %+v", got)
	}
	encoded, _ := json.Marshal(got)
	if !strings.Contains(string(encoded), `"items":[]`) {
		t.Fatalf("items must encode as array: %s", encoded)
	}
	missing := readUSBMounts(filepath.Join(dir, "absent"))
	if missing.Status != "error" || missing.Items == nil || !strings.Contains(missing.Error, "mounts unreadable") {
		t.Fatalf("missing mounts = %+v", missing)
	}
	var many strings.Builder
	for i := 0; i < maxUSBMountItems+5; i++ {
		many.WriteString("usbfs /proc/bus/usb usbfs rw 0 0\n")
	}
	full := filepath.Join(dir, "many")
	writeUSBDiagnosticFile(t, full, many.String())
	if got := readUSBMounts(full); got.Status != "truncated" || len(got.Items) != maxUSBMountItems {
		t.Fatalf("item limit = %s %d", got.Status, len(got.Items))
	}
	if got := readUSBMounts(dir); got.Status != "error" || !strings.Contains(got.Error, "not a regular file") {
		t.Fatalf("directory mounts = %+v", got)
	}
}

func TestUSBDiagnosticsSysfsAppleDevicesOnlyAndNeverSerial(t *testing.T) {
	root := t.TempDir()
	devices := filepath.Join(root, "devices")
	apple := filepath.Join(devices, "1-1")
	for name, value := range map[string]string{
		"idVendor": "05ac\n", "idProduct": "12a8\n", "busnum": "1\n", "devnum": "7\n",
		"manufacturer": "Apple Inc.\n", "product": "iPhone\n", "speed": "480\n", "configuration": "\n",
		"serial": "SECRET-SERIAL-0001\n",
	} {
		writeUSBDiagnosticFile(t, filepath.Join(apple, name), value)
	}
	writeUSBDiagnosticFile(t, filepath.Join(apple, "1-1:1.0", "bInterfaceClass"), "06\n")
	writeUSBDiagnosticFile(t, filepath.Join(apple, "1-1:1.1", "bInterfaceClass"), "ff\n")
	driverTarget := filepath.Join(root, "drivers", "usbfs")
	if err := os.MkdirAll(driverTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	symlinked := os.Symlink(driverTarget, filepath.Join(apple, "1-1:1.0", "driver")) == nil
	writeUSBDiagnosticFile(t, filepath.Join(devices, "1-1:1.0", "bInterfaceClass"), "06\n")
	writeUSBDiagnosticFile(t, filepath.Join(devices, "1-2", "idVendor"), "1d6b\n")
	writeUSBDiagnosticFile(t, filepath.Join(devices, "usb1", "idVendor"), "1d6b\n")

	got := readAppleUSBDevices(devices)
	if len(got) != 1 {
		t.Fatalf("devices = %+v", got)
	}
	d := got[0]
	if d.VendorID != "05ac" || d.ProductID != "12a8" || d.Bus != "1" || d.Device != "7" || d.Manufacturer != "Apple Inc." ||
		d.Product != "iPhone" || d.Speed != "480" || d.Configuration != "" || d.Error != "" {
		t.Fatalf("device = %+v", d)
	}
	if len(d.Interfaces) != 2 || d.Interfaces[0].Name != "1-1:1.0" || d.Interfaces[1].Name != "1-1:1.1" || d.Interfaces[1].Driver != "" {
		t.Fatalf("interfaces = %+v", d.Interfaces)
	}
	if symlinked && d.Interfaces[0].Driver != "usbfs" {
		t.Fatalf("driver = %q", d.Interfaces[0].Driver)
	}
	encoded, _ := json.Marshal(got)
	if strings.Contains(string(encoded), "SECRET-SERIAL") || strings.Contains(string(encoded), "null") {
		t.Fatalf("encoded devices = %s", encoded)
	}
}

func TestUSBDiagnosticsSysfsErrorsStayArrays(t *testing.T) {
	root := t.TempDir()
	got := readAppleUSBDevices(filepath.Join(root, "absent"))
	if len(got) != 1 || got[0].Interfaces == nil || !strings.Contains(got[0].Error, "usb sysfs unreadable") {
		t.Fatalf("missing sysfs = %+v", got)
	}
	device := filepath.Join(root, "devices", "2-1")
	writeUSBDiagnosticFile(t, filepath.Join(device, "idVendor"), "05AC\n")
	got = readAppleUSBDevices(filepath.Join(root, "devices"))
	if len(got) != 1 || got[0].Interfaces == nil || !strings.Contains(got[0].Error, "busnum") {
		t.Fatalf("partial device = %+v", got)
	}
	empty := filepath.Join(root, "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := readAppleUSBDevices(empty); got == nil || len(got) != 0 {
		t.Fatalf("empty sysfs = %#v", got)
	}
}

func TestUSBDiagnosticsLogMissingAndNonRegular(t *testing.T) {
	dir := t.TempDir()
	missing := readUSBMuxLogTail(filepath.Join(dir, "usbmuxd-root.log"))
	if missing.Readable || missing.Output != "" || !strings.Contains(missing.Error, "log missing") {
		t.Fatalf("missing log = %+v", missing)
	}
	nonRegular := readUSBMuxLogTail(dir)
	if nonRegular.Readable || !strings.Contains(nonRegular.Error, "log unreadable") {
		t.Fatalf("directory log = %+v", nonRegular)
	}
}

func TestUSBDiagnosticsLogTailBoundsBytesAndLines(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small.log")
	writeUSBDiagnosticFile(t, small, "first\n\nlast\n")
	if got := readUSBMuxLogTail(small); !got.Readable || got.Truncated || got.Output != "first\n\nlast" || got.Error != "" {
		t.Fatalf("small log = %+v", got)
	}

	var lines strings.Builder
	for i := 0; i < 250; i++ {
		lines.WriteString("line-" + strings.Repeat("z", 3) + "-" + string(rune('A'+i%26)) + "\n")
	}
	manyLines := filepath.Join(dir, "lines.log")
	writeUSBDiagnosticFile(t, manyLines, lines.String())
	got := readUSBMuxLogTail(manyLines)
	if !got.Truncated || strings.Count(got.Output, "\n")+1 != maxUSBLogTailLines {
		t.Fatalf("line-bounded log truncated=%v lines=%d", got.Truncated, strings.Count(got.Output, "\n")+1)
	}

	var big strings.Builder
	for i := 0; i < 400; i++ {
		big.WriteString("row-")
		big.WriteString(strings.Repeat("z", 300))
		big.WriteString("-end\n")
	}
	big.WriteString("final-row\n")
	bigLog := filepath.Join(dir, "big.log")
	writeUSBDiagnosticFile(t, bigLog, big.String())
	got = readUSBMuxLogTail(bigLog)
	if !got.Truncated || len(got.Output) > maxUSBLogTailBytes || !strings.HasSuffix(got.Output, "final-row") {
		t.Fatalf("byte-bounded log truncated=%v bytes=%d", got.Truncated, len(got.Output))
	}
	for _, line := range strings.Split(got.Output, "\n") {
		if line != "final-row" && (!strings.HasPrefix(line, "row-") || !strings.HasSuffix(line, "-end")) {
			t.Fatalf("partial line kept: %q", line[:min(len(line), 40)])
		}
	}
}

func TestUSBDiagnosticsTextCapKeepsUTF8(t *testing.T) {
	got := capUSBDiagnosticText(strings.Repeat("界", 400), 256)
	if len(got) > 256 || !strings.HasSuffix(got, "...") || !utf8ValidUSBDiagnostic(got) {
		t.Fatalf("capped = %d bytes", len(got))
	}
}

func utf8ValidUSBDiagnostic(s string) bool { return strings.ToValidUTF8(s, "\uFFFD") == s }

func TestDeviceUSBDiagnosticsSelectsPathsAndEncodesArrays(t *testing.T) {
	dir := t.TempDir()
	app := &application{}
	app.runtimeConfig.ToolsDir = filepath.Join(dir, "tools")
	report := app.deviceUSBDiagnostics()
	if report.Socket.Path != usbmuxdSocketPath || report.Log.Path != filepath.Join(dir, "logs", "usbmuxd-root.log") {
		t.Fatalf("paths = %q %q", report.Socket.Path, report.Log.Path)
	}
	if report.Devices == nil || report.Mounts.Items == nil || report.Log.Error == "" {
		t.Fatalf("report = %+v", report)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, null := range []string{`"devices":null`, `"items":null`, `"interfaces":null`} {
		if strings.Contains(string(encoded), null) {
			t.Fatalf("encoded report contains %s: %s", null, encoded)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"socket", "mounts", "devices", "log"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("missing key %q in %s", key, encoded)
		}
	}

	app.runtimeConfig.WiFiBackend = wifiBackendNative
	app.paths.USBMuxSocket = filepath.Join(dir, "run", "usbmuxd.sock")
	if got := app.deviceUSBDiagnostics().Socket.Path; got != app.paths.USBMuxSocket {
		t.Fatalf("native socket path = %q", got)
	}
	if runtime.GOOS == "linux" {
		app.runtimeConfig.ToolsDir = ""
		if got := app.deviceUSBDiagnostics().Log; got.Readable || !strings.Contains(got.Error, "tools directory not configured") {
			t.Fatalf("unconfigured log = %+v", got)
		}
	}
}
