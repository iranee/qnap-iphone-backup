package wifidevice

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const maxProxyConnections = 32

const maxPendingServices = 16

type serviceGrant struct {
	conn    net.Conn
	timer   *time.Timer
	expires time.Time
}

type Proxy struct {
	client    *Client
	listener  net.Listener
	directory string
	socket    string
	pair      []byte
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	closed    bool
	conns     map[net.Conn]struct{}
	grants    map[uint16]*serviceGrant
	nextPort  uint16
	wg        sync.WaitGroup
	once      sync.Once
	closeErr  error
}

func StartProxy(parent context.Context, runtimeDir string, client *Client) (*Proxy, error) {
	if client == nil || !filepath.IsAbs(runtimeDir) {
		return nil, errors.New("invalid private Wi-Fi runtime")
	}
	info, err := os.Stat(runtimeDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("Wi-Fi runtime is not a directory")
	}
	control, err := client.Connect(parent)
	if err != nil {
		return nil, err
	}
	_ = control.Close()
	directory, err := os.MkdirTemp(runtimeDir, "w-")
	if err != nil {
		return nil, err
	}
	socket := filepath.Join(directory, "mux")
	if len(socket) > 103 {
		_ = os.Remove(directory)
		return nil, errors.New("private Wi-Fi socket path exceeds 103 bytes")
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		_ = os.Remove(directory)
		return nil, err
	}
	record := plist{"HostID": client.hostID, "SystemBUID": client.buid}
	if len(client.escrow) > 0 {
		record["EscrowBag"] = client.escrow
	}
	pair, err := encodePlist(record)
	if err != nil {
		_ = listener.Close()
		_ = os.Remove(directory)
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	proxy := &Proxy{
		client: client, listener: listener,
		directory: directory, socket: socket, pair: pair,
		ctx: ctx, cancel: cancel, conns: make(map[net.Conn]struct{}),
		grants: make(map[uint16]*serviceGrant), nextPort: 49152,
	}
	proxy.wg.Add(1)
	go proxy.accept()
	go func() {
		<-ctx.Done()
		_ = proxy.Close()
	}()
	return proxy, nil
}

func (p *Proxy) SocketAddress() string { return "UNIX:" + p.socket }

func (p *Proxy) Close() error {
	p.once.Do(func() {
		p.cancel()
		p.mu.Lock()
		p.closed = true
		connections := make([]net.Conn, 0, len(p.conns)+len(p.grants))
		for conn := range p.conns {
			connections = append(connections, conn)
		}
		for port, grant := range p.grants {
			grant.timer.Stop()
			connections = append(connections, grant.conn)
			delete(p.grants, port)
		}
		p.mu.Unlock()
		_ = p.listener.Close()
		for _, conn := range connections {
			_ = conn.Close()
		}
		p.wg.Wait()
		p.closeErr = os.Remove(p.directory)
	})
	return p.closeErr
}

func (p *Proxy) accept() {
	defer p.wg.Done()
	for {
		conn, err := p.listener.Accept()
		if err != nil {
			p.cancel()
			return
		}
		p.mu.Lock()
		if p.closed || len(p.conns) >= maxProxyConnections {
			p.mu.Unlock()
			_ = conn.Close()
			continue
		}
		p.conns[conn] = struct{}{}
		p.wg.Add(1)
		p.mu.Unlock()
		go func() {
			defer p.wg.Done()
			defer func() {
				_ = conn.Close()
				p.mu.Lock()
				delete(p.conns, conn)
				p.mu.Unlock()
			}()
			p.serve(conn)
		}()
	}
}

func readMux(r io.Reader) (uint32, plist, error) {
	var header [16]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	size := binary.LittleEndian.Uint32(header[:4])
	if size <= 16 || size > maxMessageBytes+16 || binary.LittleEndian.Uint32(header[4:8]) != 1 || binary.LittleEndian.Uint32(header[8:12]) != 8 {
		return 0, nil, ErrProtocol
	}
	body := make([]byte, size-16)
	if _, err := io.ReadFull(r, body); err != nil {
		return 0, nil, err
	}
	value, err := decodePlist(body)
	return binary.LittleEndian.Uint32(header[12:]), value, err
}

func writeMux(w io.Writer, tag uint32, message plist) error {
	body, err := encodePlist(message)
	if err != nil {
		return err
	}
	packet := make([]byte, 16+len(body))
	binary.LittleEndian.PutUint32(packet[:4], uint32(len(packet)))
	binary.LittleEndian.PutUint32(packet[4:8], 1)
	binary.LittleEndian.PutUint32(packet[8:12], 8)
	binary.LittleEndian.PutUint32(packet[12:16], tag)
	copy(packet[16:], body)
	for len(packet) > 0 {
		n, err := w.Write(packet)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		packet = packet[n:]
	}
	return nil
}

func muxResult(code uint64) plist { return plist{"MessageType": "Result", "Number": code} }

func (p *Proxy) device() plist {
	return plist{"DeviceID": uint64(1), "Properties": plist{
		"DeviceID": uint64(1), "SerialNumber": p.client.deviceID,
		// 仅在设备专属端点内兼容现有工具，实际传输始终为 Wi-Fi。
		"ConnectionType": "USB", "ProductID": uint64(1), "LocationID": uint64(1),
	}}
}

func (p *Proxy) serve(conn net.Conn) {
	_ = conn.SetDeadline(time.Now().Add(requestTimeout))
	tag, request, err := readMux(conn)
	if err != nil {
		return
	}
	switch request["MessageType"] {
	case "ListDevices":
		_ = writeMux(conn, tag, plist{"DeviceList": []any{p.device()}})
	case "Listen":
		if writeMux(conn, tag, muxResult(0)) != nil {
			return
		}
		device := p.device()
		device["MessageType"] = "Attached"
		if writeMux(conn, 0, device) != nil {
			return
		}
		_ = conn.SetDeadline(time.Time{})
		var end [1]byte
		_, _ = conn.Read(end[:])
	case "ReadBUID":
		_ = writeMux(conn, tag, plist{"BUID": p.client.buid})
	case "ReadPairRecord":
		if request["PairRecordID"] != p.client.deviceID {
			_ = writeMux(conn, tag, muxResult(2))
			return
		}
		_ = writeMux(conn, tag, plist{"PairRecordData": p.pair})
	case "Connect":
		port, ok := request["PortNumber"].(uint64)
		if request["DeviceID"] != uint64(1) || !ok || port > 65535 {
			_ = writeMux(conn, tag, muxResult(2))
			return
		}
		port = uint64(uint16(port)<<8 | uint16(port)>>8)
		if port == 62078 {
			if writeMux(conn, tag, muxResult(0)) == nil {
				p.localLockdown(conn)
			}
			return
		}
		service := p.takeGrant(uint16(port))
		if service == nil {
			_ = writeMux(conn, tag, muxResult(2))
			return
		}
		defer service.Close()
		stop := context.AfterFunc(p.ctx, func() { _ = service.Close() })
		defer stop()
		if writeMux(conn, tag, muxResult(0)) != nil {
			return
		}
		_ = conn.SetDeadline(time.Time{})
		done := make(chan struct{})
		go func() {
			_, _ = io.Copy(service, conn)
			_ = service.Close()
			_ = conn.Close()
			close(done)
		}()
		_, _ = io.Copy(conn, service)
		_ = service.Close()
		_ = conn.Close()
		<-done
	default:
		_ = writeMux(conn, tag, muxResult(2))
	}
}

func (p *Proxy) addGrant(conn net.Conn) (uint16, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || len(p.grants) >= maxPendingServices {
		return 0, ErrServicePolicy
	}
	for {
		port := p.nextPort
		p.nextPort++
		if p.nextPort < 49152 {
			p.nextPort = 49152
		}
		if port == 62078 || p.grants[port] != nil {
			continue
		}
		grant := &serviceGrant{conn: conn, expires: time.Now().Add(30 * time.Second)}
		grant.timer = time.AfterFunc(time.Until(grant.expires), func() {
			p.mu.Lock()
			if p.grants[port] == grant {
				delete(p.grants, port)
				p.mu.Unlock()
				_ = conn.Close()
				return
			}
			p.mu.Unlock()
		})
		p.grants[port] = grant
		return port, nil
	}
}

func (p *Proxy) takeGrant(port uint16) net.Conn {
	p.mu.Lock()
	grant := p.grants[port]
	if grant == nil || p.closed {
		p.mu.Unlock()
		return nil
	}
	delete(p.grants, port)
	stopped := grant.timer.Stop()
	valid := stopped && time.Now().Before(grant.expires)
	p.mu.Unlock()
	if !valid {
		_ = grant.conn.Close()
		return nil
	}
	return grant.conn
}

func (p *Proxy) localLockdown(conn net.Conn) {
	started := false
	for {
		_ = conn.SetDeadline(time.Now().Add(requestTimeout))
		request, err := readMessage(conn)
		if err != nil {
			return
		}
		name, _ := request["Request"].(string)
		response := plist{"Request": name, "Error": "InvalidRequest"}
		switch name {
		case "QueryType":
			response = plist{"Request": name, "Type": "com.apple.mobile.lockdown"}
		case "StartSession":
			if request["HostID"] == p.client.hostID && request["SystemBUID"] == p.client.buid {
				started = true
				response = plist{"Request": name, "SessionID": "iPhoneBackup-local", "EnableSessionSSL": false}
			}
		case "StopSession":
			if started && request["SessionID"] == "iPhoneBackup-local" {
				started = false
				response = plist{"Request": name, "Result": "Success"}
			}
		case "GetValue":
			domain, domainOK := optionalString(request, "Domain")
			key, keyOK := optionalString(request, "Key")
			if domainOK && keyOK {
				var session *Session
				session, err = p.client.Connect(p.ctx)
				if err == nil {
					var value any
					value, err = session.GetValue(p.ctx, domain, key)
					_ = session.Close()
					if err == nil {
						response = plist{"Request": name, "Value": value}
					}
				}
			}
		case "StartService":
			service, ok := request["Service"].(string)
			if started && ok {
				_, escrow := request["EscrowBag"]
				var stream net.Conn
				stream, err = p.client.OpenService(p.ctx, service, escrow)
				if err == nil {
					var port uint16
					port, err = p.addGrant(stream)
					if err != nil {
						_ = stream.Close()
					} else {
						response = plist{"Request": name, "Port": uint64(port), "EnableServiceSSL": false}
					}
				}
			}
		}
		if err != nil {
			code := "InvalidRequest"
			var rejected *DeviceError
			if errors.As(err, &rejected) {
				code = rejected.Code
			}
			response = plist{"Request": name, "Error": code}
		}
		if writeMessage(conn, response) != nil {
			return
		}
	}
}

func optionalString(message plist, key string) (string, bool) {
	value, exists := message[key]
	if !exists {
		return "", true
	}
	text, ok := value.(string)
	return text, ok && len(text) <= 255
}
