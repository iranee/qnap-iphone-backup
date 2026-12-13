package wifidevice

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLoadClientAuthentication(t *testing.T) {
	_, peer, record := fixture(t)
	for _, format := range []string{"XML", "binary"} {
		t.Run(format, func(t *testing.T) {
			directory := t.TempDir()
			data, err := encodePlist(pairRecordPlist(record))
			if err != nil {
				t.Fatal(err)
			}
			if format == "binary" {
				data = binaryRecord(t, pairRecordPlist(record))
			}
			path := filepath.Join(directory, "synthetic-device.plist")
			if err := os.WriteFile(path, data, 0644); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(directory, "other-device.plist"), []byte("must-not-be-selected"), 0600); err != nil {
				t.Fatal(err)
			}
			client, err := LoadClient(directory, netip.MustParseAddrPort("192.0.2.1:62078"), "synthetic-device")
			if err != nil {
				t.Fatal(err)
			}
			mockDial(t, client, func(_ string, conn net.Conn) { _ = (simulatedDevice{certificate: peer}).serve(conn) })
			session, err := client.Connect(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			value, err := session.GetValue(context.Background(), "", "DeviceName")
			_ = session.Close()
			if err != nil || value != "synthetic-value" {
				t.Fatal("loaded identity could not authenticate")
			}
			after, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			unchanged, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(unchanged, data) || after.Mode() != before.Mode() || !after.ModTime().Equal(before.ModTime()) {
				t.Fatal("loading modified pairing file or permissions")
			}
			if _, err := LoadClient(directory, netip.MustParseAddrPort("192.0.2.1:62078"), "other-device"); !errors.Is(err, ErrPairing) {
				t.Fatal("another device reused the valid record")
			}
		})
	}
}

func TestLoadClientRejectsDifferentDevice(t *testing.T) {
	_, peer, record := fixture(t)
	for _, mismatch := range []string{"device-id", "peer-key"} {
		t.Run(mismatch, func(t *testing.T) {
			directory := t.TempDir()
			deviceID := "synthetic-device"
			selected := record
			if mismatch == "device-id" {
				deviceID = "other-device"
			} else {
				_, selected.DeviceCertificate, _ = testCertificate(t, nil, 3)
			}
			data := binaryRecord(t, pairRecordPlist(selected))
			if err := os.WriteFile(filepath.Join(directory, deviceID+".plist"), data, 0600); err != nil {
				t.Fatal(err)
			}
			client, err := LoadClient(directory, netip.MustParseAddrPort("192.0.2.1:62078"), deviceID)
			if err != nil {
				t.Fatal(err)
			}
			mockDial(t, client, func(_ string, conn net.Conn) { _ = (simulatedDevice{certificate: peer}).serve(conn) })
			_, err = client.Connect(context.Background())
			want := ErrDeviceID
			if mismatch == "peer-key" {
				want = ErrPeerIdentity
			}
			if !errors.Is(err, want) {
				t.Fatalf("wrong device accepted: %v", err)
			}
		})
	}
}

func TestLoadClientRejectsUnsafeFiles(t *testing.T) {
	_, _, record := fixture(t)
	data, err := encodePlist(pairRecordPlist(record))
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"missing", "directory", "FIFO", "symlink-inside", "symlink-outside", "oversized", "empty", "malformed", "bad-private-key"} {
		t.Run(kind, func(t *testing.T) {
			directory := t.TempDir()
			path := filepath.Join(directory, "selected-device.plist")
			switch kind {
			case "missing":
			case "directory":
				err = os.Mkdir(path, 0700)
			case "FIFO":
				err = syscall.Mkfifo(path, 0600)
			case "symlink-inside", "symlink-outside":
				target := filepath.Join(directory, "other-device.plist")
				if kind == "symlink-outside" {
					target = filepath.Join(t.TempDir(), "other-device.plist")
				}
				if err = os.WriteFile(target, data, 0600); err == nil {
					err = os.Symlink(target, path)
				}
			case "oversized":
				err = os.WriteFile(path, make([]byte, maxMessageBytes+1), 0600)
			case "empty":
				err = os.WriteFile(path, nil, 0600)
			case "malformed":
				err = os.WriteFile(path, []byte("SECRET_SENTINEL"), 0600)
			case "bad-private-key":
				bad := record
				bad.RootPrivateKey = []byte("SECRET_SENTINEL")
				err = os.WriteFile(path, binaryRecord(t, pairRecordPlist(bad)), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			_, loadErr := LoadClient(directory, netip.MustParseAddrPort("192.0.2.1:62078"), "selected-device")
			if !errors.Is(loadErr, ErrPairing) {
				t.Fatal("unsafe pairing file accepted")
			}
			if strings.Contains(loadErr.Error(), directory) || strings.Contains(loadErr.Error(), "selected-device") || strings.Contains(loadErr.Error(), "SECRET_SENTINEL") {
				t.Fatal("pairing file error exposed private values")
			}
			if kind == "missing" && !errors.Is(loadErr, fs.ErrNotExist) {
				t.Fatal("missing record classification lost")
			}
		})
	}
}

func TestLoadedClientProxyIsolation(t *testing.T) {
	directory := t.TempDir()
	runtimeDir, err := os.MkdirTemp("", "wifi-load-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(runtimeDir) })
	for _, deviceID := range []string{"synthetic-first", "synthetic-second"} {
		_, peer, record := fixture(t)
		path := filepath.Join(directory, deviceID+".plist")
		if err := os.WriteFile(path, binaryRecord(t, pairRecordPlist(record)), 0600); err != nil {
			t.Fatal(err)
		}
		client, err := LoadClient(directory, netip.MustParseAddrPort("192.0.2.1:62078"), deviceID)
		if err != nil {
			t.Fatal(err)
		}
		mockDial(t, client, func(_ string, conn net.Conn) {
			_ = (simulatedDevice{certificate: peer, identity: deviceID}).serve(conn)
		})
		proxy, err := StartProxy(context.Background(), runtimeDir, client)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = proxy.Close() })
		_, reply := muxRequest(t, proxy, plist{"MessageType": "ListDevices"})
		devices, ok := reply["DeviceList"].([]any)
		if !ok || len(devices) != 1 || devices[0].(plist)["Properties"].(plist)["SerialNumber"] != deviceID {
			t.Fatal("loaded proxy advertised another device")
		}
		_, reply = muxRequest(t, proxy, plist{"MessageType": "ReadPairRecord", "PairRecordID": deviceID})
		minimal, err := decodePlist(reply["PairRecordData"].([]byte))
		if err != nil || minimal["RootPrivateKey"] != nil || minimal["DeviceCertificate"] != nil {
			t.Fatal("loaded secret exposed to local mux client")
		}
		_, reply = muxRequest(t, proxy, plist{"MessageType": "ReadPairRecord", "PairRecordID": "another-device"})
		if reply["Number"] != uint64(2) {
			t.Fatal("loaded proxy exposed another pairing record")
		}
		control := localSession(t, proxy)
		reply, err = exchange(control, "GetValue", plist{"Key": "UniqueDeviceID"})
		if err != nil || reply["Value"] != deviceID {
			t.Fatal("loaded proxy routed to another device")
		}
	}
}

func TestLoadedClientExistingTools(t *testing.T) {
	toolDir := os.Getenv("IPHONEBACKUP_TEST_WIFI_TOOLS")
	if toolDir == "" {
		t.Skip("explicit private tool directory not configured")
	}
	for _, format := range []string{"XML", "binary"} {
		t.Run(format, func(t *testing.T) {
			_, peer, record := fixture(t)
			directory := t.TempDir()
			data, err := encodePlist(pairRecordPlist(record))
			if err != nil {
				t.Fatal(err)
			}
			if format == "binary" {
				data = binaryRecord(t, pairRecordPlist(record))
			}
			if err := os.WriteFile(filepath.Join(directory, "synthetic-device.plist"), data, 0600); err != nil {
				t.Fatal(err)
			}
			client, err := LoadClient(directory, netip.MustParseAddrPort("192.0.2.1:62078"), "synthetic-device")
			if err != nil {
				t.Fatal(err)
			}
			mockDial(t, client, func(_ string, conn net.Conn) { _ = (simulatedDevice{certificate: peer}).serve(conn) })
			runtimeDir, err := os.MkdirTemp("", "wifi-load-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Remove(runtimeDir) })
			proxy, err := StartProxy(context.Background(), runtimeDir, client)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = proxy.Close() })
			for _, test := range []struct {
				name string
				args []string
				want string
			}{
				{"idevice_id", []string{"-l"}, "synthetic-device"},
				{"idevicepair", []string{"systembuid"}, "synthetic-buid"},
				{"ideviceinfo", []string{"-u", "synthetic-device", "-k", "DeviceName"}, "synthetic-value"},
			} {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				cmd := exec.CommandContext(ctx, filepath.Join(toolDir, test.name), test.args...)
				cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C", "USBMUXD_SOCKET_ADDRESS=" + proxy.SocketAddress()}
				output, err := cmd.CombinedOutput()
				cancel()
				if err != nil || strings.TrimSpace(string(output)) != test.want {
					t.Fatalf("loaded identity tool integration failed: %s: %v", test.name, err)
				}
			}
		})
	}
}

func TestLoadClientDirectorySymlink(t *testing.T) {
	_, _, record := fixture(t)
	directory := t.TempDir()
	records := filepath.Join(directory, "records")
	if err := os.Mkdir(records, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(directory, "lockdown")
	if err := os.Symlink(records, link); err != nil {
		t.Fatal(err)
	}
	data := binaryRecord(t, pairRecordPlist(record))
	if err := os.WriteFile(filepath.Join(records, "synthetic-device.plist"), data, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadClient(link, netip.MustParseAddrPort("192.0.2.1:62078"), "synthetic-device"); err != nil {
		t.Fatal("configured directory symlink rejected", err)
	}
}

func TestLoadClientSelectionAndErrors(t *testing.T) {
	endpoint := netip.MustParseAddrPort("192.0.2.1:62078")
	for _, id := range []string{"", "../other", "/absolute", "other/file", "other\\file", "SystemConfiguration", "systemconfiguration", strings.Repeat("a", 129)} {
		if _, err := LoadClient(t.TempDir(), endpoint, id); !errors.Is(err, ErrPairing) {
			t.Fatal("unsafe device record name accepted")
		}
	}
	if _, err := LoadClient("relative", endpoint, "synthetic-device"); !errors.Is(err, ErrPairing) {
		t.Fatal("relative pairing directory accepted")
	}
	if _, err := LoadClient(filepath.Join(t.TempDir(), "missing"), endpoint, "synthetic-device"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("missing directory classification lost")
	}
	wrapped := pairingFileError(&os.PathError{Op: "open", Path: "private-identity", Err: fs.ErrPermission})
	if !errors.Is(wrapped, fs.ErrPermission) || strings.Contains(wrapped.Error(), "private-identity") {
		t.Fatal("permission error classification or redaction failed")
	}
}
