package app

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"debug/elf"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func syntheticPlist(value any) []byte {
	var out bytes.Buffer
	out.WriteString(`<?xml version="1.0"?><plist version="1.0">`)
	var write func(any)
	text := func(tag, value string) {
		out.WriteString("<" + tag + ">")
		_ = xml.EscapeText(&out, []byte(value))
		out.WriteString("</" + tag + ">")
	}
	write = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			out.WriteString("<dict>")
			for key, item := range v {
				text("key", key)
				write(item)
			}
			out.WriteString("</dict>")
		case []any:
			out.WriteString("<array>")
			for _, item := range v {
				write(item)
			}
			out.WriteString("</array>")
		case []byte:
			text("data", base64.StdEncoding.EncodeToString(v))
		case string:
			text("string", v)
		case bool:
			fmt.Fprintf(&out, "<%t/>", v)
		case int:
			text("integer", fmt.Sprint(v))
		default:
			panic("unsupported synthetic plist value")
		}
	}
	write(value)
	out.WriteString("</plist>")
	return out.Bytes()
}

func syntheticRead(conn net.Conn) (map[string]any, error) {
	var header [4]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > 1<<20 {
		return nil, errors.New("invalid synthetic frame")
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(conn, body); err != nil {
		return nil, err
	}
	value, err := decodePlist(body)
	if err != nil {
		return nil, err
	}
	dict, ok := value.(map[string]interface{})
	if !ok {
		return nil, errors.New("invalid synthetic dictionary")
	}
	return dict, nil
}

func syntheticWrite(conn net.Conn, value map[string]any) error {
	body := syntheticPlist(value)
	packet := make([]byte, 4, len(body)+4)
	binary.BigEndian.PutUint32(packet, uint32(len(body)))
	packet = append(packet, body...)
	_, err := io.Copy(conn, bytes.NewReader(packet))
	return err
}

func syntheticTLSIdentity(t *testing.T) (tls.Certificate, []byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return cert, certPEM, keyPEM
}

func TestNativeRealToolsAuthenticatedDeviceChain(t *testing.T) {
	toolDir := os.Getenv("IPHONEBACKUP_TEST_WIFI_TOOLS")
	if toolDir == "" {
		t.Skip("requires isolated synthetic tool environment")
	}
	toolDir, err := filepath.Abs(toolDir)
	if err != nil {
		t.Fatal(err)
	}
	// These are the shipped static tools, not shell substitutes for their protocols.
	for _, name := range []string{"idevicepair", "ideviceinfo", "ideviceassertion"} {
		binary, err := elf.Open(filepath.Join(toolDir, name))
		if err != nil {
			t.Fatal(err)
		}
		libraries, err := binary.ImportedLibraries()
		for _, program := range binary.Progs {
			if program.Type == elf.PT_INTERP {
				t.Errorf("%s has a dynamic interpreter", name)
			}
		}
		binary.Close()
		if err != nil || len(libraries) != 0 {
			t.Fatalf("%s is not self-contained: libraries=%v error=%v", name, libraries, err)
		}
	}
	app := nativeTestApp(t)
	app.runtimeConfig.ToolsDir = toolDir
	oldAssertion := cmdIdeviceAssertion
	cmdIdeviceAssertion = filepath.Join(toolDir, "ideviceassertion")
	t.Cleanup(func() { cmdIdeviceAssertion = oldAssertion })
	// Do not run in parallel: the real exec assertion starter uses this package global.
	t.Setenv("USBMUXD_SOCKET_ADDRESS", "127.0.0.1:1")
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	app.rootCtx = ctx
	defer cancel()
	const udid = "SYNTHETIC-DEVICE-A"
	app.configs[udid] = &backupConfig{UDID: udid, RegistrationState: registrationRegistered}
	certificate, certPEM, keyPEM := syntheticTLSIdentity(t)
	record := map[string]any{"HostID": "synthetic-host", "SystemBUID": "synthetic-buid", "RootCertificate": certPEM, "RootPrivateKey": keyPEM, "DeviceCertificate": certPEM, "HostCertificate": certPEM, "HostPrivateKey": keyPEM, "WiFiMACAddress": "02:00:00:00:00:01", "UDID": udid, "EscrowBag": []byte("synthetic-escrow")}
	if err := os.WriteFile(filepath.Join(app.paths.PairingDir, udid+".plist"), syntheticPlist(record), 0600); err != nil {
		t.Fatal(err)
	}
	// libimobiledevice reads SystemBUID through the mux, not from the device record.
	if err := os.WriteFile(filepath.Join(app.paths.PairingDir, "SystemConfiguration.plist"), syntheticPlist(map[string]any{"HostID": "synthetic-host", "SystemBUID": "synthetic-buid"}), 0600); err != nil {
		t.Fatal(err)
	}
	var listeners []net.Listener
	listen := func(address string) net.Listener {
		t.Helper()
		listener, err := net.Listen("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		listeners = append(listeners, listener)
		return listener
	}
	var wg sync.WaitGroup
	var rejectSessions atomic.Bool
	var rejectedSessions, untrustedOperations, detailQueries atomic.Int32
	var serviceCount, assertions, assertionsCreated, assertionsReleased atomic.Int32
	var heartbeatStarts, heartbeatPolos, heartbeatActive atomic.Int32
	var dropAssertion atomic.Bool
	assertionDisconnect := make(chan struct{})
	var mu sync.Mutex
	var closing bool
	connections := map[net.Conn]struct{}{}
	var processMu sync.Mutex
	var processes []*execCmd
	t.Cleanup(func() {
		cancel()
		app.StopNetmuxd()
		app.StopUSBMuxD()
		for _, listener := range listeners {
			listener.Close()
		}
		mu.Lock()
		closing = true
		for conn := range connections {
			conn.Close()
		}
		mu.Unlock()
		wg.Wait()
		processMu.Lock()
		defer processMu.Unlock()
		for _, process := range processes {
			if process.cmd.Process == nil {
				continue // Start failed; there is no child to reap.
			}
			select {
			case <-process.done:
			case <-time.After(time.Second):
				t.Errorf("owned mux process was not reaped: %s", process.cmd.Path)
			}
		}
		if assertions.Load() != 0 || heartbeatActive.Load() != 0 {
			t.Error("synthetic service connection leaked during cleanup")
		}
		mu.Lock()
		remaining := len(connections)
		mu.Unlock()
		if remaining != 0 {
			t.Errorf("synthetic connections leaked: %d", remaining)
		}
		t.Logf("cleanup: closed %d listeners, checked %d owned mux processes, remaining connections=%d", len(listeners), len(processes), remaining)
	})
	control := listen("127.0.0.1:62078")
	service := listen("127.0.0.1:0")
	heartbeat := listen("127.0.0.1:0")
	serve := func(listener net.Listener, handler func(net.Conn)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				mu.Lock()
				if closing {
					mu.Unlock()
					conn.Close()
					return
				}
				connections[conn] = struct{}{}
				mu.Unlock()
				wg.Add(1)
				go func() {
					defer wg.Done()
					defer conn.Close()
					defer func() { mu.Lock(); delete(connections, conn); mu.Unlock() }()
					_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
					handler(conn)
				}()
			}
		}()
	}
	secureConfig := &tls.Config{
		MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{certificate}, ClientAuth: tls.RequireAnyClientCert,
		VerifyPeerCertificate: func(certs [][]byte, _ [][]*x509.Certificate) error {
			if len(certs) == 0 || !bytes.Equal(certs[0], certificate.Certificate[0]) {
				return errors.New("untrusted synthetic host certificate")
			}
			return nil
		},
	}
	valuesByDomain := map[string]map[string]any{
		"":                                   {"UniqueDeviceID": udid, "ProductVersion": "18.0", "DeviceClass": "iPhone", "DeviceName": "合成测试手机", "ProductType": "iPhone17,1"},
		"com.apple.mobile.battery":           {"BatteryCurrentCapacity": 87, "ExternalConnected": true},
		"com.apple.disk_usage":               {"TotalDiskCapacity": 128000000000, "AmountDataAvailable": 64000000000},
		"com.apple.mobile.wireless_lockdown": {"EnableWifiConnections": true},
	}
	serve(control, func(raw net.Conn) {
		var conn net.Conn = raw
		var secure *tls.Conn
		for {
			request, err := syntheticRead(conn)
			if err != nil {
				return
			}
			response := map[string]any{"Request": request["Request"]}
			switch request["Request"] {
			case "QueryType":
				// C clients may query again after ProductVersion/DeviceClass discovery.
				response["Type"] = "com.apple.mobile.lockdown"
			case "GetValue":
				key, hasKey := request["Key"].(string)
				domain, _ := request["Domain"].(string)
				if secure == nil && (domain != "" || !hasKey || (key != "ProductVersion" && key != "DeviceClass")) {
					untrustedOperations.Add(1)
					response["Error"] = "SessionInactive"
					break
				}
				if secure != nil {
					detailQueries.Add(1)
				}
				values, ok := valuesByDomain[domain]
				if !ok {
					response["Error"] = "InvalidDomain"
				} else if !hasKey {
					response["Value"] = values
				} else if value, ok := values[key]; ok {
					response["Value"] = value
				} else {
					response["Error"] = "MissingValue" // Never return the whole dictionary for an unknown key.
				}
			case "StartSession":
				if secure != nil {
					response["Error"] = "SessionActive"
					break
				}
				if rejectSessions.Load() || request["HostID"] != "synthetic-host" || request["SystemBUID"] != "synthetic-buid" {
					rejectedSessions.Add(1)
					response["Error"] = "InvalidHostID"
					break
				}
				response["SessionID"], response["EnableSessionSSL"] = "synthetic-session", true
				if syntheticWrite(raw, response) != nil {
					return
				}
				secure = tls.Server(raw, secureConfig)
				if err := secure.HandshakeContext(ctx); err != nil {
					if ctx.Err() == nil {
						t.Errorf("synthetic lockdown TLS: %v", err)
					}
					return
				}
				conn = secure
				continue
			case "StartService":
				if secure == nil {
					untrustedOperations.Add(1)
					response["Error"] = "SessionInactive"
					break
				}
				switch request["Service"] {
				case "com.apple.mobile.assertion_agent":
					serviceCount.Add(1)
					response["Port"] = service.Addr().(*net.TCPAddr).Port
					response["EnableServiceSSL"] = true
				case "com.apple.mobile.heartbeat":
					heartbeatStarts.Add(1)
					response["Port"] = heartbeat.Addr().(*net.TCPAddr).Port
					response["EnableServiceSSL"] = true
				default:
					response["Error"] = "InvalidService"
				}
			case "StopSession":
				if secure == nil || request["SessionID"] != "synthetic-session" {
					response["Error"] = "InvalidSessionID"
					break
				}
				if syntheticWrite(conn, response) != nil || secure.CloseWrite() != nil {
					return
				}
				// Consume the peer's TLS close_notify before accepting plaintext again.
				if n, err := io.Copy(io.Discard, secure); err != nil || n != 0 {
					return
				}
				secure, conn = nil, raw
				continue
			case "Goodbye":
				_ = syntheticWrite(conn, response)
				return
			default:
				t.Errorf("unexpected synthetic lockdown request: %v", request["Request"])
				response["Error"] = "InvalidRequest"
			}
			if syntheticWrite(conn, response) != nil {
				return
			}
		}
	})
	// netmuxd v0.4.3 heartbeat.rs uses a separate TLS service. idevice 0.1.64
	// receives {Command: Marco, Interval: seconds} and answers {Command: Polo}.
	serve(heartbeat, func(raw net.Conn) {
		conn := tls.Server(raw, secureConfig)
		heartbeatActive.Add(1)
		defer heartbeatActive.Add(-1)
		for {
			_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
			if syntheticWrite(conn, map[string]any{"Command": "Marco", "Interval": 1}) != nil {
				return
			}
			response, err := syntheticRead(conn)
			if err != nil {
				return
			}
			if response["Command"] != "Polo" {
				t.Errorf("invalid heartbeat response: %v", response)
				return
			}
			heartbeatPolos.Add(1)
			if !sleepOrDone(ctx, time.Second) {
				return
			}
		}
	})
	serve(service, func(raw net.Conn) {
		conn := tls.Server(raw, secureConfig)
		request, err := syntheticRead(conn)
		if err != nil {
			return
		}
		if request["CommandKey"] != "CommandCreateAssertion" || request["AssertionTypeKey"] != "AMDPowerAssertionTypeWirelessSync" {
			t.Error("invalid assertion request")
			return
		}
		assertions.Add(1)
		assertionsCreated.Add(1)
		defer func() { assertions.Add(-1); assertionsReleased.Add(1) }()
		if syntheticWrite(conn, map[string]any{}) != nil {
			return
		}
		if dropAssertion.Load() {
			select {
			case <-assertionDisconnect:
			case <-ctx.Done():
			}
			conn.Close()
			return
		}
		_, _ = io.Copy(io.Discard, conn)
	})
	app.cmdRunner = func(ctx context.Context, name string, args, env []string) ([]byte, error) {
		endpoint := envGet(env, "USBMUXD_SOCKET_ADDRESS")
		if strings.TrimPrefix(endpoint, "UNIX:") != app.paths.WiFiMuxSocket {
			return nil, fmt.Errorf("%s escaped unified endpoint: %q", name, endpoint)
		}
		output, err := defaultCmdRunner(ctx, filepath.Join(toolDir, filepath.Base(name)), args, env)
		if err != nil {
			t.Logf("real %s %v: %s (%v)", filepath.Base(name), args, strings.TrimSpace(string(output)), err)
		}
		return output, err
	}
	app.muxProcFactory = func(ctx context.Context, name string, args ...string) muxProcess {
		if filepath.Base(name) == "usbmuxd-private" {
			name = filepath.Join(toolDir, "../../verification/native-tests/protocol-test-daemon")
		} else {
			name = filepath.Join(toolDir, "netmuxd")
			args = append(args, "--disable-mdns") // Only physical discovery is disabled; heartbeat stays enabled.
		}
		process := newExecCmd(ctx, name, args...)
		processMu.Lock()
		processes = append(processes, process)
		processMu.Unlock()
		return process
	}
	if err := app.StartUSBMuxD(); err != nil {
		t.Fatal(err)
	}
	defer app.StopUSBMuxD()
	if err := app.StartNetmuxd(); err != nil {
		t.Fatal(err)
	}
	defer app.StopNetmuxd()
	for _, socket := range []string{app.paths.USBMuxSocket, app.paths.WiFiMuxSocket} {
		if !waitForDialReadyContext(ctx, "unix", socket, 3*time.Second) {
			t.Fatal("private discovery service did not become ready")
		}
	}
	if err := app.callAddDeviceContext(ctx, udid, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	ips, err := app.lookupNetworkIPs(ctx)
	if err != nil || ips[udid] != "127.0.0.1" {
		t.Fatalf("real discovery did not return selected device: %v", err)
	}
	usb, wifi := app.listDevicesFromBothSockets()
	if len(usb) != 0 || len(wifi) != 1 || wifi[udid] == nil {
		t.Fatal("real tool enumeration mixed transports")
	}
	dev := wifi[udid]
	if state := app.attemptPairingInTask(dev, app.pairingStatePublisher(dev), false); state != pairingStatePaired {
		t.Fatal("real idevicepair did not validate authenticated session")
	}
	if !app.getDeviceInfoInTask(dev) || dev.Name != "合成测试手机" || dev.DeviceType != "iPhone17,1" || dev.Details.ProductVersion != "18.0" || !dev.BatteryKnown || dev.BatteryLevel != 87 || !dev.ChargingKnown || !dev.IsCharging || dev.Connection != connectionTypeDesc(connectTypeNetwork) {
		t.Fatalf("device details or outer transport mismatch: %+v", dev)
	}
	if dev.Details.StorageTotal == nil || *dev.Details.StorageTotal != 128000000000 || dev.Details.WiFiEnabled == nil || !*dev.Details.WiFiEnabled {
		t.Fatalf("authenticated domain details missing: %+v", dev.Details)
	}
	t.Logf("real idevicepair/ideviceinfo: product_version=%s battery_known=%t charging_known=%t", dev.Details.ProductVersion, dev.BatteryKnown, dev.ChargingKnown)
	waitFor := func(description string, ready func() bool) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for !ready() {
			if time.Now().After(deadline) || ctx.Err() != nil {
				t.Fatalf("timed out waiting for %s", description)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitFor("real heartbeat Marco/Polo exchanges", func() bool { return heartbeatPolos.Load() >= 2 })
	if heartbeatStarts.Load() != 1 || heartbeatActive.Load() != 1 {
		t.Fatal("heartbeat did not maintain its independent service")
	}
	app.powerAssertionRenewInterval = 100 * time.Millisecond
	lease, err := app.startWiFiPowerAssertion(ctx, udid, true)
	if err != nil || lease == nil {
		t.Fatalf("real assertion acquisition failed: %v", err)
	}
	defer lease.Release()
	waitFor("assertion renewal and old lease release", func() bool {
		return assertionsCreated.Load() >= 2 && assertionsReleased.Load() >= 1 && assertions.Load() >= 1
	})
	lease.Release()
	waitFor("all assertion leases to release", func() bool { return assertions.Load() == 0 })
	if serviceCount.Load() < 2 || assertionsCreated.Load() != assertionsReleased.Load() {
		t.Fatal("native assertion renewal/release mismatch")
	}
	t.Logf("real ideviceassertion: acquired=%d released=%d", assertionsCreated.Load(), assertionsReleased.Load())

	dropAssertion.Store(true)
	app.powerAssertionRenewInterval = time.Minute
	backupCtx, cancelBackup := context.WithCancelCause(ctx)
	defer cancelBackup(nil)
	releaseGuard, err := app.guardWiFiBackupPowerAssertion(backupCtx, cancelBackup, udid, true)
	if err != nil {
		t.Fatalf("real assertion guard acquisition failed: %v", err)
	}
	defer releaseGuard()
	if !sleepOrDone(backupCtx, 1200*time.Millisecond) {
		t.Fatalf("idle assertion connection cancelled backup: %v", context.Cause(backupCtx))
	}
	close(assertionDisconnect)
	waitFor("assertion service disconnect to cancel backup guard", func() bool { return backupCtx.Err() != nil })
	if !errors.Is(context.Cause(backupCtx), errPowerAssertionLost) {
		t.Fatalf("wrong backup guard cancellation: %v", context.Cause(backupCtx))
	}
	releaseGuard()
	waitFor("disconnected assertion to release", func() bool { return assertions.Load() == 0 })
	t.Log("real assertion service EOF cancelled backup guard before renewal")

	// This tests the C library's real InvalidHostID path, NOT the removed Go
	// proxy's additional UniqueDeviceID equality check (wifidevice.ErrDeviceID).
	rejectSessions.Store(true)
	queriesBefore, servicesBefore := detailQueries.Load(), serviceCount.Load()
	rejectionsBefore := rejectedSessions.Load()
	output, err := app.runIdeviceCmd(ctx, cmdKindShort, dev, cmdIdeviceInfo, "-k", "DeviceName")
	if err == nil || !strings.Contains(strings.ToLower(string(output)), "invalid host") || rejectedSessions.Load() != rejectionsBefore+1 {
		t.Fatalf("ideviceinfo did not report InvalidHostID: %s (%v)", output, err)
	}
	rejectionsBefore = rejectedSessions.Load()
	if state := app.attemptPairingInTask(dev, func(_, state, _, _ string) bool { return true }, false); state != pairingStateFailed || rejectedSessions.Load() != rejectionsBefore+1 {
		t.Fatalf("idevicepair did not fail through session refusal: %s", state)
	}
	if app.getDeviceInfoInTask(dev) || dev.Details.ProductVersion != "" || dev.BatteryKnown || dev.ChargingKnown {
		t.Fatal("refused sessions produced trusted/current device details")
	}
	rejectionsBefore = rejectedSessions.Load()
	refusedLease, err := app.startWiFiPowerAssertion(ctx, udid, true)
	if refusedLease != nil {
		refusedLease.Release()
		t.Fatal("assertion started despite InvalidHostID")
	}
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "invalid host") || rejectedSessions.Load() != rejectionsBefore+1 {
		t.Fatalf("assertion did not report InvalidHostID: %v", err)
	}
	if detailQueries.Load() != queriesBefore || serviceCount.Load() != servicesBefore || untrustedOperations.Load() != 0 || assertions.Load() != 0 {
		t.Fatal("commands continued details/services without a trusted session")
	}
	polosBefore := heartbeatPolos.Load()
	waitFor("heartbeat after command rejection and assertion release", func() bool { return heartbeatPolos.Load() > polosBefore })
	if heartbeatStarts.Load() != 1 || heartbeatActive.Load() != 1 {
		t.Fatal("command/assertion lifecycle disturbed independent heartbeat")
	}
	t.Logf("InvalidHostID rejected %d sessions; no untrusted details/services; heartbeat polos=%d", rejectedSessions.Load(), heartbeatPolos.Load())
	entries, err := os.ReadDir(app.paths.RuntimeDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "w-") {
			t.Fatal("per-command proxy directory leaked")
		}
	}
}
