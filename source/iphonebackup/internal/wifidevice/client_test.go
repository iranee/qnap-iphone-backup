package wifidevice

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/netip"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func testCertificate(t *testing.T, key *ecdsa.PrivateKey, serial int64) (tls.Certificate, []byte, []byte) {
	t.Helper()
	if key == nil {
		var err error
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: "synthetic-device"},
		NotBefore:    time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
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

func fixture(t *testing.T) (*Client, tls.Certificate, PairRecord) {
	t.Helper()
	_, host, private := testCertificate(t, nil, 1)
	peer, device, _ := testCertificate(t, nil, 2)
	record := PairRecord{HostID: "synthetic-host", SystemBUID: "synthetic-buid", RootCertificate: host, RootPrivateKey: private, DeviceCertificate: device, EscrowBag: []byte("synthetic-escrow")}
	client, err := NewClient(netip.MustParseAddrPort("192.0.2.1:62078"), "synthetic-device", record)
	if err != nil {
		t.Fatal(err)
	}
	return client, peer, record
}

type simulatedDevice struct {
	certificate   tls.Certificate
	identity      string
	queryType     string
	noSessionTLS  bool
	badSessionID  bool
	wrongRequest  bool
	deviceError   string
	servicePort   uint64
	noServiceTLS  bool
	blockIdentity bool
	seen          chan plist
}

func (d simulatedDevice) serve(raw net.Conn) error {
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(4 * time.Second))
	request, err := readMessage(raw)
	if err != nil {
		return err
	}
	if request["Request"] != "QueryType" {
		return ErrProtocol
	}
	queryType := d.queryType
	if queryType == "" {
		queryType = "com.apple.mobile.lockdown"
	}
	replyName := "QueryType"
	if d.wrongRequest {
		replyName = "Unrelated"
	}
	if err := writeMessage(raw, plist{"Request": replyName, "Type": queryType}); err != nil {
		return err
	}
	request, err = readMessage(raw)
	if err != nil {
		return err
	}
	if request["Request"] != "StartSession" || request["HostID"] != "synthetic-host" || request["SystemBUID"] != "synthetic-buid" {
		return ErrProtocol
	}
	if d.deviceError != "" {
		return writeMessage(raw, plist{"Request": "StartSession", "Error": d.deviceError})
	}
	sessionID := "synthetic-session"
	if d.badSessionID {
		sessionID = ""
	}
	if err := writeMessage(raw, plist{"Request": "StartSession", "SessionID": sessionID, "EnableSessionSSL": !d.noSessionTLS}); err != nil {
		return err
	}
	secure := tls.Server(raw, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{d.certificate}, ClientAuth: tls.RequireAnyClientCert})
	if err := secure.Handshake(); err != nil {
		return err
	}
	for {
		request, err := readMessage(secure)
		if err != nil {
			return err
		}
		if d.seen != nil {
			d.seen <- request
		}
		switch request["Request"] {
		case "GetValue":
			value := any("synthetic-value")
			switch request["Key"] {
			case "ProductVersion":
				value = "18.0"
			case "DeviceClass":
				value = "iPhone"
			}
			if request["Key"] == "UniqueDeviceID" {
				if d.blockIdentity {
					_, err = io.Copy(io.Discard, secure)
					return err
				}
				value = d.identity
				if value == "" {
					value = "synthetic-device"
				}
			}
			if err := writeMessage(secure, plist{"Request": "GetValue", "Value": value}); err != nil {
				return err
			}
		case "StartService":
			if err := writeMessage(secure, plist{"Request": "StartService", "Port": d.servicePort, "EnableServiceSSL": !d.noServiceTLS}); err != nil {
				return err
			}
		default:
			return ErrProtocol
		}
	}
}

func mockDial(t *testing.T, client *Client, handler func(string, net.Conn)) {
	t.Helper()
	var mu sync.Mutex
	var connections []net.Conn
	var wg sync.WaitGroup
	client.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if network != "tcp" {
			return nil, ErrProtocol
		}
		local, remote := net.Pipe()
		mu.Lock()
		connections = append(connections, local, remote)
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer remote.Close()
			handler(address, remote)
		}()
		return local, nil
	}
	t.Cleanup(func() {
		mu.Lock()
		for _, conn := range connections {
			_ = conn.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
}

func pairRecordPlist(record PairRecord) plist {
	return plist{
		"HostID": record.HostID, "SystemBUID": record.SystemBUID,
		"RootCertificate": record.RootCertificate, "RootPrivateKey": record.RootPrivateKey,
		"DeviceCertificate": record.DeviceCertificate, "EscrowBag": record.EscrowBag,
	}
}

func TestPairRecordFormats(t *testing.T) {
	_, _, record := fixture(t)
	for _, format := range []string{"XML", "binary"} {
		t.Run(format, func(t *testing.T) {
			values := pairRecordPlist(record)
			values["HostPrivateKey"] = []byte("ignored-synthetic-private-key")
			values["WiFiMACAddress"] = "02:00:00:00:00:01"
			data, err := encodePlist(values)
			if err != nil {
				t.Fatal(err)
			}
			if format == "binary" {
				data = binaryRecord(t, values)
			}
			loaded, err := parsePairRecord(data)
			clear(data)
			if err != nil || !reflect.DeepEqual(loaded, record) {
				t.Fatal("pairing fields changed or alias input bytes")
			}
			if _, err := NewClient(netip.MustParseAddrPort("192.0.2.1:62078"), "synthetic-device", loaded); err != nil {
				t.Fatal(err)
			}
		})
	}
	values := pairRecordPlist(record)
	delete(values, "EscrowBag")
	data, _ := encodePlist(values)
	loaded, err := parsePairRecord(data)
	if err != nil || len(loaded.EscrowBag) != 0 {
		t.Fatal("optional escrow bag became required")
	}
}

func TestPairRecordRejectsInvalidFields(t *testing.T) {
	_, _, record := fixture(t)
	for _, key := range []string{"HostID", "SystemBUID", "RootCertificate", "RootPrivateKey", "DeviceCertificate", "EscrowBag"} {
		t.Run(key, func(t *testing.T) {
			for _, bad := range []any{uint64(42), "SECRET_SENTINEL"} {
				values := pairRecordPlist(record)
				values[key] = bad
				data, _ := encodePlist(values)
				if _, err := parsePairRecord(data); !errors.Is(err, ErrPairing) || strings.Contains(err.Error(), "SECRET_SENTINEL") {
					t.Fatal("invalid pairing field accepted or exposed")
				}
			}
			if key != "EscrowBag" {
				values := pairRecordPlist(record)
				delete(values, key)
				data, _ := encodePlist(values)
				if _, err := parsePairRecord(data); !errors.Is(err, ErrPairing) {
					t.Fatal("missing identity field accepted")
				}
			}
		})
	}
	for _, data := range [][]byte{nil, []byte("SECRET_SENTINEL"), make([]byte, maxMessageBytes+1), []byte("bplist00SECRET_SENTINEL")} {
		if _, err := parsePairRecord(data); !errors.Is(err, ErrPairing) {
			t.Fatal("invalid record accepted")
		}
	}
}

func FuzzPairRecord(f *testing.F) {
	f.Add([]byte("<plist><dict/></plist>"))
	f.Add([]byte("bplist00"))
	seed, _ := encodePlist(plist{"HostID": "host", "SystemBUID": "buid", "RootCertificate": []byte("cert"), "RootPrivateKey": []byte("key"), "DeviceCertificate": []byte("device")})
	f.Add(seed)
	f.Fuzz(func(t *testing.T, data []byte) {
		record, err := parsePairRecord(data)
		if err != nil {
			if err != ErrPairing {
				t.Fatal("parser exposed unfiltered error")
			}
			return
		}
		if !validIdentifier(record.HostID) || !validIdentifier(record.SystemBUID) || len(record.RootPrivateKey) == 0 || len(record.RootCertificate) == 0 || len(record.DeviceCertificate) == 0 {
			t.Fatal("incomplete pairing identity accepted")
		}
	})
}

func TestConnectAndGetValue(t *testing.T) {
	client, peer, _ := fixture(t)
	seen := make(chan plist, 8)
	mockDial(t, client, func(address string, raw net.Conn) {
		if address != "192.0.2.1:62078" {
			t.Error("unexpected endpoint")
		}
		_ = (simulatedDevice{certificate: peer, identity: "SYNTHETIC-DEVICE", seen: seen}).serve(raw)
	})
	session, err := client.Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	value, err := session.GetValue(context.Background(), "com.apple.mobile.battery", "BatteryCurrentCapacity")
	if err != nil || value != "synthetic-value" {
		t.Fatalf("GetValue failed: %v", err)
	}
	identity, request := <-seen, <-seen
	if identity["Key"] != "UniqueDeviceID" || request["Domain"] != "com.apple.mobile.battery" || request["Key"] != "BatteryCurrentCapacity" {
		t.Fatal("incorrect authenticated request sequence")
	}
}

func TestAuthenticationRejections(t *testing.T) {
	tests := []struct {
		name   string
		change func(*simulatedDevice)
		want   error
	}{
		{"query-type", func(d *simulatedDevice) { d.queryType = "unexpected" }, ErrProtocol},
		{"response-name", func(d *simulatedDevice) { d.wrongRequest = true }, ErrProtocol},
		{"TLS-disabled", func(d *simulatedDevice) { d.noSessionTLS = true }, ErrTLSRequired},
		{"session-empty", func(d *simulatedDevice) { d.badSessionID = true }, ErrProtocol},
		{"wrong-device", func(d *simulatedDevice) { d.identity = "other-device" }, ErrDeviceID},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, peer, _ := fixture(t)
			device := simulatedDevice{certificate: peer}
			test.change(&device)
			mockDial(t, client, func(_ string, conn net.Conn) { _ = device.serve(conn) })
			if _, err := client.Connect(context.Background()); !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}
}

func TestPeerKeyPinning(t *testing.T) {
	for _, sameKey := range []bool{true, false} {
		t.Run(map[bool]string{true: "renewed-certificate", false: "unpaired-key"}[sameKey], func(t *testing.T) {
			client, paired, _ := fixture(t)
			var key *ecdsa.PrivateKey
			if sameKey {
				key = paired.PrivateKey.(*ecdsa.PrivateKey)
			}
			peer, _, _ := testCertificate(t, key, 3)
			mockDial(t, client, func(_ string, conn net.Conn) { _ = (simulatedDevice{certificate: peer}).serve(conn) })
			session, err := client.Connect(context.Background())
			if sameKey {
				if err != nil {
					t.Fatal(err)
				}
				_ = session.Close()
			} else if !errors.Is(err, ErrPeerIdentity) {
				t.Fatalf("unexpected peer result: %v", err)
			}
		})
	}
}

func TestDeviceRejectionAndRedaction(t *testing.T) {
	client, peer, _ := fixture(t)
	mockDial(t, client, func(_ string, conn net.Conn) {
		_ = (simulatedDevice{certificate: peer, deviceError: "PasswordProtected"}).serve(conn)
	})
	_, err := client.Connect(context.Background())
	var rejected *DeviceError
	if !errors.As(err, &rejected) || rejected.Code != "PasswordProtected" {
		t.Fatalf("device error lost: %v", err)
	}
	if bytes.Contains([]byte(err.Error()), []byte("synthetic-host")) {
		t.Fatal("pair identity leaked")
	}
	if _, err := exchangeErrorFixture("secret-value\nprivate-data"); !errors.Is(err, ErrProtocol) {
		t.Fatal("untrusted error text accepted")
	}
}

func exchangeErrorFixture(code string) (plist, error) {
	local, remote := net.Pipe()
	defer local.Close()
	go func() {
		defer remote.Close()
		_, _ = readMessage(remote)
		_ = writeMessage(remote, plist{"Request": "QueryType", "Error": code})
	}()
	return exchange(local, "QueryType", nil)
}

func TestCancellationClosesConnection(t *testing.T) {
	for _, stage := range []string{"query", "identity"} {
		t.Run(stage, func(t *testing.T) {
			client, peer, _ := fixture(t)
			mockDial(t, client, func(_ string, conn net.Conn) {
				if stage == "identity" {
					_ = (simulatedDevice{certificate: peer, blockIdentity: true}).serve(conn)
				} else {
					_, _ = io.Copy(io.Discard, conn)
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			if _, err := client.Connect(ctx); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("cancellation lost: %v", err)
			}
		})
	}
}

type delayedDeadlineContext struct {
	context.Context
	deadline time.Time
}

func (c delayedDeadlineContext) Deadline() (time.Time, bool) { return c.deadline, true }

func TestOperationErrorDeadlineOrdering(t *testing.T) {
	ctx := delayedDeadlineContext{Context: context.Background(), deadline: time.Now().Add(-time.Second)}
	if err := operationError(ctx, "query", os.ErrDeadlineExceeded); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("socket deadline before context timer was not recognized")
	}
	if err := operationError(ctx, "query", ErrProtocol); !errors.Is(err, ErrProtocol) {
		t.Fatal("protocol error was hidden by elapsed deadline")
	}
	ctx.deadline = time.Now().Add(time.Minute)
	if err := operationError(ctx, "query", os.ErrDeadlineExceeded); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("unrelated socket timeout was reclassified")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := operationError(canceled, "query", os.ErrDeadlineExceeded); !errors.Is(err, context.Canceled) {
		t.Fatal("explicit cancellation lost")
	}
}

func TestOpenServiceTLSAndEscrow(t *testing.T) {
	client, peer, record := fixture(t)
	seen := make(chan plist, 8)
	mockDial(t, client, func(address string, raw net.Conn) {
		switch address {
		case "192.0.2.1:62078":
			_ = (simulatedDevice{certificate: peer, servicePort: 49152, seen: seen}).serve(raw)
		case "192.0.2.1:49152":
			secure := tls.Server(raw, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{peer}, ClientAuth: tls.RequireAnyClientCert})
			var data [4]byte
			if _, err := io.ReadFull(secure, data[:]); err != nil {
				t.Error(err)
				return
			}
			_, _ = secure.Write(data[:])
		default:
			t.Error("service dial escaped selected device")
		}
	})
	record.EscrowBag[0] = 'X'
	conn, err := client.OpenService(context.Background(), "com.apple.mobilebackup2", true)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	var response [4]byte
	if _, err := io.ReadFull(conn, response[:]); err != nil || string(response[:]) != "ping" {
		t.Fatalf("TLS stream failed: %v", err)
	}
	<-seen
	request := <-seen
	if request["Service"] != "com.apple.mobilebackup2" || !bytes.Equal(request["EscrowBag"].([]byte), []byte("synthetic-escrow")) {
		t.Fatal("service or escrow altered")
	}
}

func TestServiceRejections(t *testing.T) {
	for _, test := range []struct {
		name  string
		port  uint64
		noTLS bool
		want  error
	}{
		{"zero", 0, false, ErrProtocol},
		{"overflow", 65536, false, ErrProtocol},
		{"lockdown", 62078, false, ErrProtocol},
		{"unencrypted", 49152, true, ErrTLSRequired},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, peer, _ := fixture(t)
			mockDial(t, client, func(address string, raw net.Conn) {
				if address != "192.0.2.1:62078" {
					t.Error("invalid service port dialed")
					return
				}
				_ = (simulatedDevice{certificate: peer, servicePort: test.port, noServiceTLS: test.noTLS}).serve(raw)
			})
			if _, err := client.OpenService(context.Background(), "com.apple.afc", false); !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}
}

func TestServicePolicyBeforeDial(t *testing.T) {
	client, _, _ := fixture(t)
	client.dial = func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("policy rejection attempted network")
		return nil, nil
	}
	for _, name := range []string{"com.apple.afc", "com.apple.mobile.notification_proxy", "com.apple.mobile.installation_proxy", ""} {
		if _, err := client.OpenService(context.Background(), name, true); !errors.Is(err, ErrServicePolicy) {
			t.Fatalf("service %q accepted", name)
		}
	}
	client.escrow = nil
	if _, err := client.OpenService(context.Background(), "com.apple.mobilebackup2", true); !errors.Is(err, ErrServicePolicy) {
		t.Fatal("missing escrow accepted")
	}
}

func TestInvalidPairRecord(t *testing.T) {
	_, _, record := fixture(t)
	for _, change := range []func(*PairRecord){
		func(r *PairRecord) { r.HostID = "" },
		func(r *PairRecord) { r.SystemBUID = "../outside" },
		func(r *PairRecord) { r.RootPrivateKey = []byte("not a key") },
		func(r *PairRecord) { r.DeviceCertificate = []byte("not a certificate") },
		func(r *PairRecord) {
			r.DeviceCertificate = append(bytes.Clone(r.DeviceCertificate), []byte("extra")...)
		},
	} {
		invalid := record
		change(&invalid)
		if _, err := NewClient(netip.MustParseAddrPort("192.0.2.1:62078"), "synthetic-device", invalid); !errors.Is(err, ErrPairing) {
			t.Fatal("invalid record accepted")
		}
	}
}
