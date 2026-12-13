package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSockaddrToIPv4(t *testing.T) {
	// 真机实测格式：family(LE)=0x0002(AF_INET) + port(2) + IPv4(4)
	b := []byte{0x02, 0x00, 0x00, 0x00, 192, 0, 2, 249, 0, 0, 0, 0}
	if got := sockaddrToIP(b); got != "192.0.2.249" {
		t.Errorf("应解出 192.0.2.249，得到 %q", got)
	}
}

func TestQueryNetworkIPsDistinguishesEmptyFromFailure(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		wantErr    bool
	}{
		{"empty", `<plist><dict><key>DeviceList</key><array></array></dict></plist>`, false},
		{"missing list", `<plist><dict><key>Result</key><integer>1</integer></dict></plist>`, true},
		{"malformed", `not plist`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(time.Second))
				header := make([]byte, 16)
				if _, err := io.ReadFull(conn, header); err != nil {
					return
				}
				body := make([]byte, int(binary.LittleEndian.Uint32(header))-16)
				if _, err := io.ReadFull(conn, body); err != nil {
					return
				}
				binary.LittleEndian.PutUint32(header, uint32(16+len(tc.body)))
				_, _ = conn.Write(append(header, []byte(tc.body)...))
			}()
			ips, err := queryNetworkIPs(context.Background(), ln.Addr().String())
			<-done
			if (err != nil) != tc.wantErr || len(ips) != 0 {
				t.Fatalf("不能把查询失败解释为全部掉线：ips=%v err=%v", ips, err)
			}
		})
	}
}

func TestQueryNetworkIPsCancellationInterruptsRead(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		cancel() // 对端不发送响应，取消必须中断 ReadFull。
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		_, _ = io.Copy(io.Discard, conn)
	}()
	started := time.Now()
	_, err = queryNetworkIPs(ctx, ln.Addr().String())
	<-done
	if err == nil || time.Since(started) > time.Second {
		t.Fatalf("取消未及时中断查询：err=%v elapsed=%s", err, time.Since(started))
	}
}

func TestSockaddrToIPTooShort(t *testing.T) {
	if got := sockaddrToIP([]byte{0x02}); got != "" {
		t.Errorf("过短应返回空，得到 %q", got)
	}
}

func TestSockaddrToIPNonInet(t *testing.T) {
	// 未知 family → 空
	b := []byte{0xff, 0x00, 0, 0, 1, 2, 3, 4}
	if got := sockaddrToIP(b); got != "" {
		t.Errorf("未知 family 应返回空，得到 %q", got)
	}
}

func TestParseNetworkIPs(t *testing.T) {
	addr := base64.StdEncoding.EncodeToString([]byte{0x02, 0x00, 0x00, 0x00, 192, 0, 2, 249})
	xml := `<?xml version="1.0"?><plist version="1.0"><dict>` +
		`<key>DeviceList</key><array>` +
		`<dict><key>DeviceID</key><integer>5</integer>` +
		`<key>Properties</key><dict>` +
		`<key>ConnectionType</key><string>Network</string>` +
		`<key>SerialNumber</key><string>UDID-1</string>` +
		`<key>NetworkAddress</key><data>` + addr + `</data>` +
		`</dict></dict>` +
		`</array></dict></plist>`
	m := parseNetworkIPs([]byte(xml))
	if m["UDID-1"] != "192.0.2.249" {
		t.Errorf("应解出 UDID-1 -> 192.0.2.249，得到 %v", m)
	}
}

func TestParseNetworkIPsMultipleAndUSBSkipped(t *testing.T) {
	addr := base64.StdEncoding.EncodeToString([]byte{0x02, 0x00, 0x00, 0x00, 192, 168, 1, 50})
	xml := `<?xml version="1.0"?><plist version="1.0"><dict>` +
		`<key>DeviceList</key><array>` +
		// 网络设备（有 NetworkAddress）
		`<dict><key>Properties</key><dict>` +
		`<key>SerialNumber</key><string>NET-DEV</string>` +
		`<key>NetworkAddress</key><data>` + addr + `</data>` +
		`</dict></dict>` +
		// USB 设备（无 NetworkAddress）→ 应跳过
		`<dict><key>Properties</key><dict>` +
		`<key>ConnectionType</key><string>USB</string>` +
		`<key>SerialNumber</key><string>USB-DEV</string>` +
		`</dict></dict>` +
		`</array></dict></plist>`
	m := parseNetworkIPs([]byte(xml))
	if m["NET-DEV"] != "192.168.1.50" {
		t.Errorf("网络设备应解出 IP，得到 %v", m)
	}
	if _, ok := m["USB-DEV"]; ok {
		t.Errorf("无 NetworkAddress 的设备不应出现，得到 %v", m)
	}
}

func TestParseNetworkIPsWrappedDataAndDoctype(t *testing.T) {
	// 真机响应：带 DOCTYPE，且 <data> 的 base64 带换行/缩进(plist 常见)
	addr := base64.StdEncoding.EncodeToString([]byte{0x02, 0x00, 0x00, 0x00, 192, 0, 2, 249})
	wrapped := "\n\t\t\t\t" + addr[:4] + "\n\t\t\t\t" + addr[4:] + "\n\t\t\t" // 内部换行+缩进
	xml := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` +
		`<plist version="1.0"><dict><key>DeviceList</key><array><dict>` +
		`<key>MessageType</key><string>Attached</string>` +
		`<key>Properties</key><dict>` +
		`<key>ConnectionType</key><string>Network</string>` +
		`<key>SerialNumber</key><string>UDID-W</string>` +
		`<key>NetworkAddress</key><data>` + wrapped + `</data>` +
		`</dict></dict></array></dict></plist>`
	m := parseNetworkIPs([]byte(xml))
	if m["UDID-W"] != "192.0.2.249" {
		t.Errorf("带 DOCTYPE + 换行 base64 应正常解析，得到 %v", m)
	}
}

func TestParseNetworkIPsGarbage(t *testing.T) {
	if m := parseNetworkIPs([]byte("not a plist")); len(m) != 0 {
		t.Errorf("非法输入应返回空 map，得到 %v", m)
	}
}

const discoveryTraceUDID = "00008110-001A2B3C4D5E6F70"

func discoveryTestListen(t *testing.T, network string) net.Listener {
	t.Helper()
	addr := "127.0.0.1:0"
	if network == "unix" {
		if runtime.GOOS == "windows" {
			t.Skip("unix 合成服务在 Linux 运行")
		}
		// 短路径避免长测试名导致 sockaddr_un 路径超限。
		dir, err := os.MkdirTemp("", "iphonebackup-discovery-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		addr = filepath.Join(dir, "mux.sock")
	}
	ln, err := net.Listen(network, addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func discoveryTestServe(t *testing.T, network string, respond func(net.Conn) error) (string, func()) {
	t.Helper()
	ln := discoveryTestListen(t, network)
	if deadline, ok := ln.(interface{ SetDeadline(time.Time) error }); ok {
		if err := deadline.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			done <- err
			return
		}
		header := make([]byte, 16)
		if _, err := io.ReadFull(conn, header); err != nil {
			done <- err
			return
		}
		total := binary.LittleEndian.Uint32(header)
		if total < 16 || total > 4096 || binary.LittleEndian.Uint32(header[4:]) != 1 || binary.LittleEndian.Uint32(header[8:]) != 8 || binary.LittleEndian.Uint32(header[12:]) != 1 {
			done <- fmt.Errorf("unexpected ListDevices request header: %x", header)
			return
		}
		body := make([]byte, total-16)
		if _, err := io.ReadFull(conn, body); err != nil {
			done <- err
			return
		}
		root, err := decodePlist(body)
		if err != nil {
			done <- err
			return
		}
		dict, ok := root.(map[string]interface{})
		if !ok || dict["MessageType"] != "ListDevices" {
			done <- fmt.Errorf("unexpected ListDevices request: %s", body)
			return
		}
		done <- respond(conn)
	}()
	return ln.Addr().String(), func() {
		t.Helper()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("合成服务失败: %v", err)
			}
		case <-time.After(6 * time.Second):
			t.Fatal("合成服务未及时结束")
		}
	}
}

func discoveryTestResponse(body string) []byte {
	header := make([]byte, 16)
	binary.LittleEndian.PutUint32(header, uint32(16+len(body)))
	binary.LittleEndian.PutUint32(header[4:], 1)
	binary.LittleEndian.PutUint32(header[8:], 8)
	binary.LittleEndian.PutUint32(header[12:], 1)
	return append(header, []byte(body)...)
}

func discoveryTestApplication(addr string) *application {
	app := newApplication()
	// discoveryAddress 原样返回原生后端的端点；查询本身支持 unix 和 tcp。
	app.runtimeConfig.WiFiBackend = wifiBackendNative
	app.paths.WiFiMuxSocket = addr
	return app
}

func discoveryTestFinishedCall(t *testing.T, app *application, endpoint, state string) deviceCallRecord {
	t.Helper()
	calls, _ := app.deviceTrace().snapshot(10)
	if len(calls) != 1 {
		t.Fatalf("应有一条 ListDevices 诊断，得到 %+v", calls)
	}
	call := calls[0]
	if call.State != state || call.FinishedAt == nil || call.Operation != "usbmux.ListDevices" || call.Endpoint != endpoint || len(call.Arguments) != 0 || call.Metadata["purpose"] != "network_addresses" || call.Metadata["request"] != usbmuxListDevicesRequest {
		t.Fatalf("ListDevices 诊断不完整或仍 running: %+v", call)
	}
	encoded, err := json.Marshal(call)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), discoveryTraceUDID) || strings.Contains(string(encoded), "discovery-host-secret") {
		t.Fatalf("诊断泄漏原始敏感值: %s", encoded)
	}
	return call
}

func TestLookupNetworkIPsTraceResponse(t *testing.T) {
	address := base64.StdEncoding.EncodeToString([]byte{2, 0, 0, 0, 192, 0, 2, 249})
	body := `<?xml version="1.0"?><plist><dict><key>DeviceList</key><array><dict>` +
		`<key>DeviceID</key><integer>5</integer><key>Properties</key><dict>` +
		`<key>ConnectionType</key><string>Network</string>` +
		`<key>SerialNumber</key><string>` + discoveryTraceUDID + `</string>` +
		`<key>HostID</key><string>discovery-host-secret</string>` +
		`<key>NetworkAddress</key><data>` + address + `</data>` +
		`<key>ProductVersion</key><string>18.1</string>` +
		`</dict></dict></array></dict></plist>`
	for _, network := range []string{"tcp", "unix"} {
		t.Run(network, func(t *testing.T) {
			addr, wait := discoveryTestServe(t, network, func(conn net.Conn) error {
				// 分片发送，覆盖 ReadFull 的正常拼接路径。
				for _, b := range discoveryTestResponse(body) {
					if _, err := conn.Write([]byte{b}); err != nil {
						return err
					}
				}
				return nil
			})
			app := discoveryTestApplication(addr)
			ips, err := app.lookupNetworkIPs(context.Background())
			wait()
			if err != nil || len(ips) != 1 || ips[discoveryTraceUDID] != "192.0.2.249" {
				t.Fatalf("业务 map 不应被脱敏或改写: ips=%v err=%v", ips, err)
			}
			endpoint := addr
			if network == "unix" {
				endpoint = "UNIX:" + addr
			}
			call := discoveryTestFinishedCall(t, app, endpoint, "succeeded")
			if call.Stdout != redactDeviceTrace(body) || call.StdoutBytes != int64(len(body)) || call.ExitCode == nil || *call.ExitCode != 0 || call.Error != "" {
				t.Fatalf("应原样捕获响应再由 trace 脱敏: %+v", call)
			}
			addresses, ok := call.Metadata["network_addresses"].([]map[string]string)
			if !ok || len(addresses) != 1 || addresses[0]["address"] != "192.0.2.249" {
				t.Fatal("decoded network address missing from metadata")
			}
			for _, field := range []string{"DeviceList", "DeviceID", "Properties", "NetworkAddress", "ProductVersion", "18.1"} {
				if !strings.Contains(call.Stdout, field) {
					t.Errorf("响应字段 %q 丢失: %s", field, call.Stdout)
				}
			}
			if strings.Contains(call.Stdout, "ListDevices") || strings.Contains(call.Stdout, address) {
				t.Fatalf("请求不应混入 stdout，二进制地址应由 trace 脱敏: %s", call.Stdout)
			}
		})
	}
}

func TestQueryNetworkIPsWithOutputPreservesRawPlist(t *testing.T) {
	body := `<plist><dict><key>DeviceList</key><array></array><key>SerialNumber</key><string>` + discoveryTraceUDID + `</string></dict></plist>`
	addr, wait := discoveryTestServe(t, "tcp", func(conn net.Conn) error {
		_, err := io.Copy(conn, bytes.NewReader(discoveryTestResponse(body)))
		return err
	})
	var output bytes.Buffer
	ips, err := queryNetworkIPsWithOutput(context.Background(), addr, &output)
	wait()
	if err != nil || ips == nil || len(ips) != 0 || output.String() != body {
		t.Fatalf("查询层不应预先脱敏或混入请求: ips=%v err=%v output=%q", ips, err, output.String())
	}
}

func TestLookupNetworkIPsTraceFailures(t *testing.T) {
	partial := `<plist><dict><key>SerialNumber</key><string>` + discoveryTraceUDID + `</string>`
	shortBody := discoveryTestResponse(partial)
	binary.LittleEndian.PutUint32(shortBody, uint32(len(shortBody)+4))
	shortLength := discoveryTestResponse("")
	binary.LittleEndian.PutUint32(shortLength, 15)
	oversized := discoveryTestResponse("")
	binary.LittleEndian.PutUint32(oversized, 10*1024*1024+1)
	for _, network := range []string{"tcp", "unix"} {
		t.Run(network, func(t *testing.T) {
			for _, tc := range []struct {
				name, stage, body string
				response          []byte
				cause             error
			}{
				{"no header", "read response header", "", nil, io.EOF},
				{"short header", "read response header", "", []byte{1, 2, 3}, io.ErrUnexpectedEOF},
				{"invalid length", "parse response header: invalid netmuxd response length: 15", "", shortLength, nil},
				{"oversized length", "parse response header: invalid netmuxd response length:", "", oversized, nil},
				{"short body", "read response body", partial, shortBody, io.ErrUnexpectedEOF},
				{"malformed plist", "parse response plist", "not plist", discoveryTestResponse("not plist"), io.EOF},
				{"wrong root", "parse response plist: invalid netmuxd response", "<plist><array></array></plist>", discoveryTestResponse("<plist><array></array></plist>"), nil},
				{"missing list", "parse response plist: netmuxd response is missing DeviceList", "<plist><dict></dict></plist>", discoveryTestResponse("<plist><dict></dict></plist>"), nil},
				{"wrong list type", "parse response plist: netmuxd response is missing DeviceList", "<plist><dict><key>DeviceList</key><string>bad</string></dict></plist>", discoveryTestResponse("<plist><dict><key>DeviceList</key><string>bad</string></dict></plist>"), nil},
			} {
				t.Run(tc.name, func(t *testing.T) {
					addr, wait := discoveryTestServe(t, network, func(conn net.Conn) error {
						_, err := io.Copy(conn, bytes.NewReader(tc.response))
						return err
					})
					app := discoveryTestApplication(addr)
					ips, err := app.lookupNetworkIPs(context.Background())
					wait()
					if err == nil || ips != nil || !strings.Contains(err.Error(), "usbmux ListDevices "+tc.stage) || (tc.cause != nil && !errors.Is(err, tc.cause)) {
						t.Fatalf("查询错误应保留阶段及原始 cause: ips=%v err=%v cause=%v", ips, err, tc.cause)
					}
					endpoint := addr
					if network == "unix" {
						endpoint = "UNIX:" + addr
					}
					call := discoveryTestFinishedCall(t, app, endpoint, "failed")
					if call.Error != redactDeviceTrace(err.Error()) || call.Stdout != redactDeviceTrace(tc.body) || call.StdoutBytes != int64(len(tc.body)) {
						t.Fatalf("失败诊断应保留精确原因及已读正文: %+v", call)
					}
				})
			}
		})
	}
}

func TestLookupNetworkIPsTraceDialFailure(t *testing.T) {
	for _, network := range []string{"tcp", "unix"} {
		t.Run(network, func(t *testing.T) {
			ln := discoveryTestListen(t, network)
			addr := ln.Addr().String()
			if err := ln.Close(); err != nil {
				t.Fatal(err)
			}
			if network == "tcp" {
				// 端口转发可能暂时继续接纳已关闭端口；用无效端口保证拨号阶段失败。
				addr = "127.0.0.1:invalid-port"
			}
			app := discoveryTestApplication(addr)
			ips, err := app.lookupNetworkIPs(context.Background())
			var opErr *net.OpError
			if ips != nil || !errors.As(err, &opErr) || !strings.Contains(err.Error(), "usbmux ListDevices dial "+network+" "+addr) {
				t.Fatalf("拨号错误应保留网络类型、地址及 cause: ips=%v err=%v", ips, err)
			}
			endpoint := addr
			if network == "unix" {
				endpoint = "UNIX:" + addr
			}
			call := discoveryTestFinishedCall(t, app, endpoint, "failed")
			if call.Error != redactDeviceTrace(err.Error()) || call.Stdout != "" {
				t.Fatalf("拨号失败诊断不完整: %+v", call)
			}
		})
	}
}

func TestLookupNetworkIPsTraceCanceledDial(t *testing.T) {
	app := discoveryTestApplication("/unused/discovery.sock")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ips, err := app.lookupNetworkIPs(ctx)
	if ips != nil || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "usbmux ListDevices dial unix") {
		t.Fatalf("拨号取消应保留阶段与 errors.Is: ips=%v err=%v", ips, err)
	}
	call := discoveryTestFinishedCall(t, app, "UNIX:/unused/discovery.sock", "cancelled")
	if call.Error != err.Error() {
		t.Fatalf("拨号取消必须完成并保存原因: %+v", call)
	}
}

func TestLookupNetworkIPsTraceInjectedSemantics(t *testing.T) {
	sentinel := errors.New("injected discovery failure")
	for _, tc := range []struct {
		name, state string
		err         error
	}{
		{"success", "succeeded", nil},
		{"failure", "failed", sentinel},
		{"cancelled", "cancelled", context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newApplication()
			app.runtimeConfig.WiFiBackend = wifiBackendNetmuxd
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			want := map[string]string{discoveryTraceUDID: "192.0.2.249"}
			invoked := 0
			app.networkIPLookup = func(gotCtx context.Context) (map[string]string, error) {
				invoked++
				if gotCtx != ctx || app.connectionTasks != 1 {
					t.Fatal("注入调用应保留 context 与连接任务准入")
				}
				return want, tc.err
			}
			got, err := app.lookupNetworkIPs(ctx)
			if err != tc.err || invoked != 1 || app.connectionTasks != 0 || got[discoveryTraceUDID] != want[discoveryTraceUDID] {
				t.Fatalf("注入原语义被改变: ips=%v err=%v calls=%d tasks=%d", got, err, invoked, app.connectionTasks)
			}
			got["same-map"] = "yes"
			if want["same-map"] != "yes" {
				t.Fatal("注入返回的 map 不应被复制或改写")
			}
			call := discoveryTestFinishedCall(t, app, netmuxdAddr, tc.state)
			if call.Stdout != "" || call.StdoutBytes != 0 || (tc.err != nil && call.Error != tc.err.Error()) {
				t.Fatalf("注入不应伪造真实响应: %+v", call)
			}
		})
	}
}

func TestLookupNetworkIPsTraceAdmissionRejected(t *testing.T) {
	app := discoveryTestApplication("/unused/discovery.sock")
	app.connectionClosed = true
	app.networkIPLookup = func(context.Context) (map[string]string, error) {
		t.Fatal("连接关闭后不得调用注入函数")
		return nil, nil
	}
	ips, err := app.lookupNetworkIPs(context.Background())
	if ips != nil || !errors.Is(err, context.Canceled) || app.connectionTasks != 0 {
		t.Fatalf("准入拒绝原语义被改变: ips=%v err=%v tasks=%d", ips, err, app.connectionTasks)
	}
	call := discoveryTestFinishedCall(t, app, "UNIX:/unused/discovery.sock", "cancelled")
	if call.Error == "" {
		t.Fatal("准入失败也应保存错误，不能遗留 running")
	}
}
