package wifidevice

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testProxy(t *testing.T) (*Proxy, string) {
	t.Helper()
	client, peer, _ := fixture(t)
	mockDial(t, client, func(address string, raw net.Conn) {
		if address == "192.0.2.1:62078" {
			_ = (simulatedDevice{certificate: peer, servicePort: 49153}).serve(raw)
			return
		}
		if address != "192.0.2.1:49153" {
			t.Error("unexpected device endpoint")
			return
		}
		secure := tls.Server(raw, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{peer}, ClientAuth: tls.RequireAnyClientCert})
		if err := secure.Handshake(); err != nil {
			return
		}
		buffer := make([]byte, 1024)
		for {
			n, err := secure.Read(buffer)
			if err != nil {
				return
			}
			if _, err := secure.Write(buffer[:n]); err != nil {
				return
			}
		}
	})
	directory, err := os.MkdirTemp("", "wifi-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(directory) })
	proxy, err := StartProxy(context.Background(), directory, client)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Close() })
	return proxy, directory
}

func muxRequest(t *testing.T, proxy *Proxy, message plist) (net.Conn, plist) {
	t.Helper()
	conn, err := net.Dial("unix", proxy.socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if err := writeMux(conn, 73, message); err != nil {
		t.Fatal(err)
	}
	tag, result, err := readMux(conn)
	if err != nil || tag != 73 {
		t.Fatalf("invalid mux response: %v", err)
	}
	return conn, result
}

func muxConnect(t *testing.T, proxy *Proxy, port uint16) (net.Conn, plist) {
	t.Helper()
	return muxRequest(t, proxy, plist{"MessageType": "Connect", "DeviceID": uint64(1), "PortNumber": uint64(port<<8 | port>>8)})
}

func localSession(t *testing.T, proxy *Proxy) net.Conn {
	t.Helper()
	conn, result := muxConnect(t, proxy, 62078)
	if result["Number"] != uint64(0) {
		t.Fatal("local lockdown rejected")
	}
	if _, err := exchange(conn, "QueryType", nil); err != nil {
		t.Fatal(err)
	}
	result, err := exchange(conn, "StartSession", plist{"HostID": "synthetic-host", "SystemBUID": "synthetic-buid"})
	if err != nil || result["EnableSessionSSL"] != false {
		t.Fatalf("local session failed: %v", err)
	}
	return conn
}

func TestProxyEnumerationAndPairIsolation(t *testing.T) {
	proxy, _ := testProxy(t)
	_, result := muxRequest(t, proxy, plist{"MessageType": "ListDevices"})
	devices, ok := result["DeviceList"].([]any)
	if !ok || len(devices) != 1 || devices[0].(plist)["Properties"].(plist)["SerialNumber"] != "synthetic-device" {
		t.Fatal("proxy did not enumerate exactly the selected device")
	}
	_, result = muxRequest(t, proxy, plist{"MessageType": "ReadPairRecord", "PairRecordID": "synthetic-device"})
	record, err := decodePlist(result["PairRecordData"].([]byte))
	if err != nil || record["HostID"] != "synthetic-host" || record["SystemBUID"] != "synthetic-buid" {
		t.Fatal("invalid local pair identity")
	}
	if _, exists := record["RootPrivateKey"]; exists {
		t.Fatal("private key exposed to local tool")
	}
	for _, message := range []plist{
		{"MessageType": "ReadPairRecord", "PairRecordID": "other-device"},
		{"MessageType": "SavePairRecord", "PairRecordID": "synthetic-device"},
		{"MessageType": "DeletePairRecord", "PairRecordID": "synthetic-device"},
		{"MessageType": "UnsupportedStartService", "DeviceUDID": "synthetic-device"},
	} {
		_, result = muxRequest(t, proxy, message)
		if result["Number"] != uint64(2) {
			t.Fatal("unsupported or cross-device operation accepted")
		}
	}
	conn, result := muxRequest(t, proxy, plist{"MessageType": "Listen"})
	if result["Number"] != uint64(0) {
		t.Fatal("listen rejected")
	}
	tag, event, err := readMux(conn)
	if err != nil || tag != 0 || event["MessageType"] != "Attached" {
		t.Fatal("missing selected-device event")
	}
}

func TestProxyStandardStartServiceAndOneShotGrant(t *testing.T) {
	proxy, _ := testProxy(t)
	control := localSession(t, proxy)
	value, err := exchange(control, "GetValue", plist{"Key": "DeviceName"})
	if err != nil || value["Value"] != "synthetic-value" {
		t.Fatalf("control request failed: %v", err)
	}
	result, err := exchange(control, "StartService", plist{"Service": "com.apple.mobilebackup2", "EscrowBag": []byte("synthetic-escrow")})
	if err != nil || result["EnableServiceSSL"] != false {
		t.Fatalf("standard service request failed: %v", err)
	}
	port := uint16(result["Port"].(uint64))
	stream, result := muxConnect(t, proxy, port)
	if result["Number"] != uint64(0) {
		t.Fatal("authorized stream rejected")
	}
	if _, err := stream.Write([]byte("synthetic-backup-stream")); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, len("synthetic-backup-stream"))
	if _, err := io.ReadFull(stream, data); err != nil || string(data) != "synthetic-backup-stream" {
		t.Fatalf("TLS relay failed: %v", err)
	}
	_, result = muxConnect(t, proxy, port)
	if result["Number"] != uint64(2) {
		t.Fatal("service grant reused")
	}
	_, result = muxConnect(t, proxy, 12345)
	if result["Number"] != uint64(2) {
		t.Fatal("unauthorized port accepted")
	}
	if _, err := exchange(control, "StartService", plist{"Service": "com.apple.mobile.installation_proxy"}); err == nil {
		t.Fatal("unrelated service accepted")
	}
	if _, err := exchange(control, "StopSession", plist{"SessionID": "iPhoneBackup-local"}); err != nil {
		t.Fatal(err)
	}
	if _, err := exchange(control, "StartService", plist{"Service": "com.apple.afc"}); err == nil {
		t.Fatal("service started after local session ended")
	}
}

func TestProxyClosePreservesParent(t *testing.T) {
	proxy, directory := testProxy(t)
	marker := filepath.Join(directory, "keep")
	if err := os.WriteFile(marker, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(marker) })
	conn, _ := muxRequest(t, proxy, plist{"MessageType": "Listen"})
	_, _, _ = readMux(conn)
	if err := proxy.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(proxy.directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("owned temporary directory remained")
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "untouched" {
		t.Fatal("parent content changed")
	}
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("listener connection survived cancellation")
	}
	if err := proxy.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestMuxFramingRejections(t *testing.T) {
	for _, mutation := range []func([]byte){
		func(h []byte) { binary.LittleEndian.PutUint32(h[:4], 16) },
		func(h []byte) { binary.LittleEndian.PutUint32(h[:4], maxMessageBytes+17) },
		func(h []byte) { binary.LittleEndian.PutUint32(h[4:8], 0) },
		func(h []byte) { binary.LittleEndian.PutUint32(h[8:12], 6) },
	} {
		var buffer bytes.Buffer
		if err := writeMux(&buffer, 73, plist{"MessageType": "ListDevices"}); err != nil {
			t.Fatal(err)
		}
		mutation(buffer.Bytes())
		if _, _, err := readMux(&buffer); !errors.Is(err, ErrProtocol) {
			t.Fatal("invalid mux header accepted")
		}
	}
}

func TestGrantCapacityExpiryAndConcurrentConsume(t *testing.T) {
	proxy, _ := testProxy(t)
	var ports []uint16
	var peers []net.Conn
	for range maxPendingServices {
		local, remote := net.Pipe()
		t.Cleanup(func() { _ = local.Close(); _ = remote.Close() })
		port, err := proxy.addGrant(local)
		if err != nil {
			t.Fatal(err)
		}
		ports = append(ports, port)
		peers = append(peers, remote)
	}
	extra, remote := net.Pipe()
	defer extra.Close()
	defer remote.Close()
	if _, err := proxy.addGrant(extra); !errors.Is(err, ErrServicePolicy) {
		t.Fatal("pending service limit not enforced")
	}
	proxy.mu.Lock()
	proxy.grants[ports[0]].expires = time.Now().Add(-time.Second)
	proxy.mu.Unlock()
	if conn := proxy.takeGrant(ports[0]); conn != nil {
		t.Fatal("expired grant accepted before timer callback")
	}
	_ = peers[0].SetReadDeadline(time.Now().Add(time.Second))
	if _, err := peers[0].Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatal("expired stream remained open")
	}
	proxy.mu.Lock()
	proxy.grants[ports[1]].timer.Reset(time.Millisecond)
	proxy.mu.Unlock()
	_ = peers[1].SetReadDeadline(time.Now().Add(time.Second))
	if _, err := peers[1].Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatal("expiry callback did not close unused stream")
	}
	if proxy.takeGrant(ports[1]) != nil {
		t.Fatal("timer-expired grant accepted")
	}
	results := make(chan net.Conn, 24)
	var wg sync.WaitGroup
	for range cap(results) {
		wg.Add(1)
		go func() { defer wg.Done(); results <- proxy.takeGrant(ports[2]) }()
	}
	wg.Wait()
	close(results)
	accepted := 0
	for conn := range results {
		if conn != nil {
			accepted++
			_ = conn.Close()
		}
	}
	if accepted != 1 {
		t.Fatalf("concurrent grant consumed %d times", accepted)
	}
	if err := proxy.Close(); err != nil {
		t.Fatal(err)
	}
	for _, peer := range peers[3:] {
		_ = peer.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatal("pending stream survived proxy close")
		}
	}
}

func TestProxyConcurrentClose(t *testing.T) {
	proxy, _ := testProxy(t)
	conn, _ := muxRequest(t, proxy, plist{"MessageType": "Listen"})
	_, _, _ = readMux(conn)
	var wg sync.WaitGroup
	for range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := proxy.Close(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}

func TestProxyExistingIdeviceTools(t *testing.T) {
	toolDir := os.Getenv("IPHONEBACKUP_TEST_WIFI_TOOLS")
	if toolDir == "" {
		t.Skip("explicit private tool directory not configured")
	}
	proxy, _ := testProxy(t)
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"idevice_id", []string{"-l"}, "synthetic-device"},
		{"idevicepair", []string{"systembuid"}, "synthetic-buid"},
		{"idevicepair", []string{"-u", "synthetic-device", "validate"}, "SUCCESS: Validated pairing with device synthetic-device"},
		{"ideviceinfo", []string{"-u", "synthetic-device", "-k", "DeviceName"}, "synthetic-value"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, filepath.Join(toolDir, test.name), test.args...)
			cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C", "USBMUXD_SOCKET_ADDRESS=" + proxy.SocketAddress()}
			output, err := cmd.CombinedOutput()
			if err != nil || strings.TrimSpace(string(output)) != test.want {
				debug := exec.CommandContext(ctx, cmd.Path, append([]string{"-d"}, test.args...)...)
				debug.Env = cmd.Env
				trace, _ := debug.CombinedOutput()
				t.Fatalf("synthetic tool integration failed: %v, %q\n%s", err, output, trace)
			}
		})
	}
}
