package wifidevice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const requestTimeout = 12 * time.Second

var (
	ErrPairing       = errors.New("invalid Wi-Fi pairing identity")
	ErrPeerIdentity  = errors.New("Wi-Fi peer key does not match pairing identity")
	ErrDeviceID      = errors.New("Wi-Fi device identity does not match selected device")
	ErrProtocol      = errors.New("invalid Wi-Fi device response")
	ErrServicePolicy = errors.New("Wi-Fi service request is not allowed")
	ErrTLSRequired   = errors.New("Wi-Fi device did not enable TLS")
)

type PairRecord struct {
	HostID            string
	SystemBUID        string
	RootCertificate   []byte
	RootPrivateKey    []byte
	DeviceCertificate []byte
	EscrowBag         []byte
}

type Client struct {
	endpoint netip.AddrPort
	deviceID string
	hostID   string
	buid     string
	escrow   []byte
	tls      *tls.Config
	dial     func(context.Context, string, string) (net.Conn, error)
}

type Session struct {
	client *Client
	conn   net.Conn
	mu     sync.Mutex
}

type DeviceError struct {
	Request string
	Code    string
}

func (e *DeviceError) Error() string { return "device rejected " + e.Request + ": " + e.Code }

func NewClient(endpoint netip.AddrPort, deviceID string, record PairRecord) (*Client, error) {
	if !endpoint.IsValid() || endpoint.Port() == 0 || endpoint.Addr().IsUnspecified() || endpoint.Addr().IsMulticast() {
		return nil, errors.New("invalid Wi-Fi endpoint")
	}
	if !validIdentifier(deviceID) || !validIdentifier(record.HostID) || !validIdentifier(record.SystemBUID) || len(record.EscrowBag) > maxMessageBytes {
		return nil, ErrPairing
	}
	if len(record.RootCertificate) > maxMessageBytes || len(record.RootPrivateKey) > maxMessageBytes || len(record.DeviceCertificate) > maxMessageBytes {
		return nil, ErrPairing
	}
	identity, err := tls.X509KeyPair(record.RootCertificate, record.RootPrivateKey)
	if err != nil {
		return nil, ErrPairing
	}
	block, rest := pem.Decode(record.DeviceCertificate)
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, ErrPairing
	}
	deviceCert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, ErrPairing
	}
	pin := sha256.Sum256(deviceCert.RawSubjectPublicKeyInfo)
	config := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{identity},
		// 配对身份使用公钥绑定而非 DNS 名称；下面的校验不可省略。
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 {
				return ErrPeerIdentity
			}
			actual := sha256.Sum256(state.PeerCertificates[0].RawSubjectPublicKeyInfo)
			if subtle.ConstantTimeCompare(pin[:], actual[:]) != 1 {
				return ErrPeerIdentity
			}
			return nil
		},
	}
	return &Client{
		endpoint: endpoint,
		deviceID: deviceID,
		hostID:   record.HostID,
		buid:     record.SystemBUID,
		escrow:   bytes.Clone(record.EscrowBag),
		tls:      config,
		dial:     (&net.Dialer{}).DialContext,
	}, nil
}

func parsePairRecord(data []byte) (PairRecord, error) {
	var values plist
	var err error
	if bytes.HasPrefix(data, []byte("bplist00")) {
		values, err = decodeBinaryPlist(data)
	} else {
		values, err = decodePlist(data)
	}
	if err != nil {
		return PairRecord{}, ErrPairing
	}
	hostID, hostOK := values["HostID"].(string)
	buid, buidOK := values["SystemBUID"].(string)
	root, rootOK := values["RootCertificate"].([]byte)
	private, privateOK := values["RootPrivateKey"].([]byte)
	device, deviceOK := values["DeviceCertificate"].([]byte)
	if !hostOK || !buidOK || !validIdentifier(hostID) || !validIdentifier(buid) || !rootOK || !privateOK || !deviceOK || len(root) == 0 || len(private) == 0 || len(device) == 0 {
		return PairRecord{}, ErrPairing
	}
	var escrow []byte
	if value, exists := values["EscrowBag"]; exists {
		var ok bool
		escrow, ok = value.([]byte)
		if !ok {
			return PairRecord{}, ErrPairing
		}
	}
	return PairRecord{HostID: hostID, SystemBUID: buid, RootCertificate: root, RootPrivateKey: private, DeviceCertificate: device, EscrowBag: escrow}, nil
}

func validIdentifier(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, char := range value {
		if !((char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || char == '-') {
			return false
		}
	}
	return true
}

func armContext(ctx context.Context, conn net.Conn) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
		close(done)
	})
	var once sync.Once
	return func() {
		once.Do(func() {
			if !stop() {
				<-done
			}
		})
	}, nil
}

func exchange(conn net.Conn, request string, fields plist) (plist, error) {
	message := plist{"Label": "iPhoneBackup", "Request": request}
	for key, value := range fields {
		message[key] = value
	}
	if err := writeMessage(conn, message); err != nil {
		return nil, err
	}
	result, err := readMessage(conn)
	if err != nil {
		return nil, err
	}
	if result["Request"] != request {
		return nil, ErrProtocol
	}
	if code, exists := result["Error"]; exists {
		text, ok := code.(string)
		if !ok || len(text) == 0 || len(text) > 128 {
			return nil, ErrProtocol
		}
		for _, char := range text {
			if !((char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || char == '_') {
				return nil, ErrProtocol
			}
		}
		return nil, &DeviceError{Request: request, Code: text}
	}
	return result, nil
}

func operationError(ctx context.Context, stage string, err error) error {
	if canceled := ctx.Err(); canceled != nil {
		err = canceled
	} else {
		var timeout net.Error
		if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) && errors.As(err, &timeout) && timeout.Timeout() {
			err = context.DeadlineExceeded
		}
	}
	return fmt.Errorf("Wi-Fi %s: %w", stage, err)
}

func (c *Client) Connect(parent context.Context) (_ *Session, err error) {
	ctx, cancel := context.WithTimeout(parent, requestTimeout)
	defer cancel()
	conn, err := c.dial(ctx, "tcp", c.endpoint.String())
	if err != nil {
		return nil, operationError(ctx, "connect", err)
	}
	ready := false
	defer func() {
		if !ready {
			_ = conn.Close()
		}
	}()
	disarm, err := armContext(ctx, conn)
	if err != nil {
		return nil, err
	}
	defer disarm()
	result, err := exchange(conn, "QueryType", nil)
	if err != nil {
		return nil, operationError(ctx, "query", err)
	}
	if result["Type"] != "com.apple.mobile.lockdown" {
		return nil, ErrProtocol
	}
	result, err = exchange(conn, "StartSession", plist{"HostID": c.hostID, "SystemBUID": c.buid})
	if err != nil {
		return nil, operationError(ctx, "session", err)
	}
	if result["EnableSessionSSL"] != true {
		return nil, ErrTLSRequired
	}
	id, ok := result["SessionID"].(string)
	if !ok || len(id) == 0 || len(id) > 1024 {
		return nil, ErrProtocol
	}
	secure := tls.Client(conn, c.tls.Clone())
	if err := secure.HandshakeContext(ctx); err != nil {
		return nil, operationError(ctx, "TLS", err)
	}
	result, err = exchange(secure, "GetValue", plist{"Key": "UniqueDeviceID"})
	if err != nil {
		return nil, operationError(ctx, "identity", err)
	}
	deviceID, ok := result["Value"].(string)
	if !ok || !strings.EqualFold(deviceID, c.deviceID) {
		return nil, ErrDeviceID
	}
	disarm()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := secure.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	ready = true
	return &Session{client: c, conn: secure}, nil
}

func (s *Session) Close() error { return s.conn.Close() }

func (s *Session) request(parent context.Context, name string, fields plist) (plist, error) {
	ctx, cancel := context.WithTimeout(parent, requestTimeout)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	disarm, err := armContext(ctx, s.conn)
	if err != nil {
		return nil, err
	}
	defer disarm()
	result, err := exchange(s.conn, name, fields)
	disarm()
	if ctx.Err() != nil {
		_ = s.conn.Close()
		return nil, ctx.Err()
	}
	if err != nil {
		var rejected *DeviceError
		if !errors.As(err, &rejected) {
			_ = s.conn.Close()
		}
		return nil, operationError(ctx, name, err)
	}
	if err := s.conn.SetDeadline(time.Time{}); err != nil {
		_ = s.conn.Close()
		return nil, err
	}
	return result, nil
}

func (s *Session) GetValue(ctx context.Context, domain, key string) (any, error) {
	if len(domain) > 255 || len(key) > 255 {
		return nil, ErrServicePolicy
	}
	fields := plist{}
	if domain != "" {
		fields["Domain"] = domain
	}
	if key != "" {
		fields["Key"] = key
	}
	result, err := s.request(ctx, "GetValue", fields)
	if err != nil {
		return nil, err
	}
	value, ok := result["Value"]
	if !ok {
		return nil, ErrProtocol
	}
	return value, nil
}

func allowedService(name string, escrow bool) bool {
	switch name {
	case "com.apple.mobilebackup2":
		return true
	case "com.apple.afc", "com.apple.mobile.notification_proxy", "com.apple.mobile.assertion_agent":
		return !escrow
	default:
		return false
	}
}

func (c *Client) OpenService(parent context.Context, name string, escrow bool) (net.Conn, error) {
	if !allowedService(name, escrow) || (escrow && len(c.escrow) == 0) {
		return nil, ErrServicePolicy
	}
	ctx, cancel := context.WithTimeout(parent, requestTimeout)
	defer cancel()
	session, err := c.Connect(ctx)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	fields := plist{"Service": name}
	if escrow {
		fields["EscrowBag"] = c.escrow
	}
	result, err := session.request(ctx, "StartService", fields)
	if err != nil {
		return nil, err
	}
	port, ok := result["Port"].(uint64)
	if !ok || port == 0 || port > 65535 || port == 62078 || port == uint64(c.endpoint.Port()) {
		return nil, ErrProtocol
	}
	if result["EnableServiceSSL"] != true {
		return nil, ErrTLSRequired
	}
	endpoint := netip.AddrPortFrom(c.endpoint.Addr(), uint16(port))
	conn, err := c.dial(ctx, "tcp", endpoint.String())
	if err != nil {
		return nil, operationError(ctx, "service connect", err)
	}
	ready := false
	defer func() {
		if !ready {
			_ = conn.Close()
		}
	}()
	disarm, err := armContext(ctx, conn)
	if err != nil {
		return nil, err
	}
	defer disarm()
	secure := tls.Client(conn, c.tls.Clone())
	if err := secure.HandshakeContext(ctx); err != nil {
		return nil, operationError(ctx, "service TLS", err)
	}
	disarm()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := secure.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	ready = true
	return secure, nil
}
