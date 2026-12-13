package notification

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAPIResponseContracts(t *testing.T) {
	for _, channel := range []struct{ name, field, success, failure string }{
		{"Telegram", "ok", "true", "false"}, {"WeCom", "errcode", "0", "40013"}, {"Bark", "code", "200", "400"}, {"Webhook", "code", "200", "400"},
	} {
		t.Run(channel.name, func(t *testing.T) {
			good := fmt.Sprintf(`{"%s":%s}`, channel.field, channel.success)
			for _, tc := range []struct {
				name, body string
				status     int
				success    bool
			}{
				{"success", good, 200, true}, {"business_failure", fmt.Sprintf(`{"%s":%s,"description":"fake-secret"}`, channel.field, channel.failure), 200, false},
				{"empty", "", 200, false}, {"bad_json", "fake-secret", 200, false}, {"missing", "{}", 200, false}, {"null", "null", 200, false}, {"array", "[]", 200, false},
				{"null_field", fmt.Sprintf(`{"%s":null}`, channel.field), 200, false}, {"wrong_type", fmt.Sprintf(`{"%s":"%s"}`, channel.field, channel.success), 200, false},
				{"duplicate", fmt.Sprintf(`{"%s":%s,"%s":%s}`, channel.field, channel.failure, channel.field, channel.success), 200, false},
				{"trailing", good + `{}`, 200, false}, {"oversized", good + strings.Repeat(" ", maxNotificationResponseBytes), 200, false},
				{"invalid_utf8", strings.TrimSuffix(good, "}") + ",\"message\":\"" + string([]byte{0xff}) + "\"}", 200, false},
				{"http_error", good, 502, false}, {"unauthorized", good, 401, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						if channel.name == "Telegram" {
							var payload map[string]any
							if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
								t.Fatal(err)
							}
							if _, exists := payload["parse_mode"]; exists {
								t.Error("must send plain text")
							}
							if !strings.Contains(payload["text"].(string), "iPhone_[x]*`<> &") {
								t.Error("special characters were altered")
							}
						}
						return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header)}, nil
					})}
					var n Notifier
					switch channel.name {
					case "Telegram":
						a := NewTelegramNotifier(TelegramConfig{BotToken: "fake-secret", ChatID: "local"})
						a.client = client
						n = a
					case "WeCom":
						a := NewWecomNotifier(WecomConfig{WebhookURL: "https://example.invalid/fake-secret"})
						a.client = client
						n = a
					case "Bark":
						a := NewBarkNotifier(BarkConfig{ServerURL: "https://example.invalid", DeviceKey: "fake-secret"})
						a.client = client
						n = a
					case "Webhook":
						a := NewWebhookNotifier(WebhookConfig{URL: "https://example.invalid/fake-secret"})
						a.client = client
						n = a
					}
					err := n.Send(&Message{Title: "iPhone_[x]*`<> &", Content: "local only", Timestamp: time.Now()})
					want := tc.success
					if channel.name == "Webhook" {
						want = tc.status >= 200 && tc.status < 300
					}
					if (err == nil) != want {
						t.Fatalf("success=%v error=%v", want, err)
					}
					if err != nil && (strings.Contains(err.Error(), "fake-secret") || strings.Contains(err.Error(), "example.invalid")) {
						t.Fatal("response leaked secret or URL")
					}
				})
			}
		})
	}
}

func TestSMTPMockTLSAuthenticationAndDATA(t *testing.T) {
	// httptest's certificate is used only as an in-memory local CA; no system trust changes.
	certServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	certificate := certServer.TLS.Certificates[0]
	certServer.Close()
	cert, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	for _, tc := range []struct {
		name                                                        string
		implicit, untrusted, rejectAuth, rejectDATA, rejectStartTLS bool
	}{
		{name: "starttls_success"}, {name: "implicit_tls_success", implicit: true}, {name: "data_rejected", rejectDATA: true},
		{name: "authentication_rejected", rejectAuth: true}, {name: "untrusted_certificate", untrusted: true}, {name: "starttls_rejected", rejectStartTLS: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			type observation struct {
				data                     string
				authenticated, clearAuth bool
				err                      error
			}
			observed := make(chan observation, 1)
			go func() {
				result := observation{}
				defer func() { observed <- result }()
				conn, err := listener.Accept()
				if err != nil {
					result.err = err
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
				secure := false
				upgrade := func() bool {
					tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})
					if err := tlsConn.Handshake(); err != nil {
						return false
					}
					conn = tlsConn
					secure = true
					return true
				}
				if tc.implicit && !upgrade() {
					return
				}
				_, _ = io.WriteString(conn, "220 localhost ESMTP\r\n")
				reader := textproto.NewReader(bufio.NewReader(conn))
				for {
					line, err := reader.ReadLine()
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO "):
						if secure {
							_, _ = io.WriteString(conn, "250-localhost\r\n250 AUTH PLAIN\r\n")
						} else {
							_, _ = io.WriteString(conn, "250-localhost\r\n250 STARTTLS\r\n")
						}
					case line == "STARTTLS":
						if tc.rejectStartTLS {
							_, _ = io.WriteString(conn, "454 fake-secret TLS unavailable\r\n")
							return
						}
						_, _ = io.WriteString(conn, "220 ready\r\n")
						if !upgrade() {
							return
						}
						reader = textproto.NewReader(bufio.NewReader(conn))
					case strings.HasPrefix(line, "AUTH PLAIN "):
						if !secure {
							result.clearAuth = true
							return
						}
						decoded, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(line, "AUTH PLAIN "))
						if string(decoded) != "\x00local-user\x00fake-secret" {
							result.err = fmt.Errorf("unexpected authentication payload")
							return
						}
						if tc.rejectAuth {
							_, _ = io.WriteString(conn, "535 fake-secret denied\r\n")
							return
						}
						result.authenticated = true
						_, _ = io.WriteString(conn, "235 authenticated\r\n")
					case strings.HasPrefix(line, "MAIL FROM:"), strings.HasPrefix(line, "RCPT TO:"):
						if !result.authenticated {
							result.err = fmt.Errorf("mail before authentication")
							return
						}
						_, _ = io.WriteString(conn, "250 accepted\r\n")
					case line == "DATA":
						_, _ = io.WriteString(conn, "354 data\r\n")
						data, err := reader.ReadDotBytes()
						if err != nil {
							result.err = err
							return
						}
						result.data = string(data)
						if tc.rejectDATA {
							_, _ = io.WriteString(conn, "550 fake-secret denied\r\n")
						} else {
							_, _ = io.WriteString(conn, "250 queued\r\n")
						}
						return
					default:
						result.err = fmt.Errorf("unexpected SMTP command")
						return
					}
				}
			}()
			host, portText, _ := net.SplitHostPort(listener.Addr().String())
			var port int
			_, _ = fmt.Sscan(portText, &port)
			n := NewEmailNotifier(EmailConfig{SMTPHost: host, SMTPPort: port, Username: "local-user", Password: "fake-secret", From: "from@example.test", To: "to@example.test"})
			n.timeout = 2 * time.Second
			if !tc.untrusted {
				n.rootCAs = roots
			}
			timestamp := time.Date(2026, 12, 3, 10, 20, 30, 0, time.UTC)
			if tc.implicit {
				n.config.SMTPPort = 465
				err = n.sendSMTP(listener.Addr().String(), []byte("From: from@example.test\r\nTo: to@example.test\r\n\r\nlocal test"))
			} else {
				err = n.Send(&Message{Title: "测试\r\nBcc: injected", Content: "local body", Timestamp: timestamp})
			}
			want := !tc.untrusted && !tc.rejectAuth && !tc.rejectDATA && !tc.rejectStartTLS
			if (err == nil) != want {
				t.Fatalf("success=%v err=%v", want, err)
			}
			if !tc.implicit && err != nil && strings.Contains(err.Error(), "fake-secret") {
				t.Fatal("SMTP response leaked secret")
			}
			result := <-observed
			if result.err != nil {
				t.Fatal(result.err)
			}
			if result.clearAuth {
				t.Fatal("credentials sent without TLS")
			}
			if want && !result.authenticated {
				t.Fatal("missing authenticated delivery")
			}
			if want && !tc.implicit {
				message, err := mail.ReadMessage(strings.NewReader(result.data))
				if err != nil {
					t.Fatal(err)
				}
				if message.Header.Get("From") != "from@example.test" || message.Header.Get("To") != "to@example.test" || message.Header.Get("Bcc") != "" {
					t.Fatal("invalid mail headers")
				}
				date, err := message.Header.Date()
				if err != nil || !date.Equal(timestamp) {
					t.Fatalf("invalid Date: %v", err)
				}
				decoded, err := (&mime.WordDecoder{}).DecodeHeader(message.Header.Get("Subject"))
				if err != nil || !strings.Contains(decoded, "测试") {
					t.Fatal("subject encoding invalid")
				}
			}
		})
	}
}

func TestCloseDrainsAcceptedQueueAndConcurrentWaiters(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	manager := NewManager(Options{WorkerCount: 1, QueueSize: 8, Logf: func(string, ...any) {}})
	n := &recordingNotifier{name: "local", enabled: true, started: started, unblock: release}
	if err := manager.AddNotifier(n); err != nil {
		t.Fatal(err)
	}
	manager.SetRules(map[string][]string{string(BackupSuccess): {"local"}})
	manager.Send(&Message{Type: BackupSuccess})
	<-started
	for i := 0; i < 5; i++ {
		manager.Send(&Message{Type: BackupSuccess})
	}
	resultCh := make(chan SendResult, 1)
	go func() { resultCh <- manager.SendAndWait(context.Background(), &Message{Type: BackupSuccess}) }()
	deadline := time.Now().Add(time.Second)
	for len(manager.queue) < 6 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(manager.queue) != 6 {
		close(release)
		manager.Close()
		t.Fatal("waiter was not accepted")
	}
	var closers sync.WaitGroup
	for i := 0; i < 8; i++ {
		closers.Add(1)
		go func() { defer closers.Done(); manager.Close() }()
	}
	close(release)
	closers.Wait()
	result := <-resultCh
	if result.Succeeded != 1 || result.Failed != 0 {
		t.Fatalf("accepted waiter lost: %+v", result)
	}
	if n.count.Load() != 7 {
		t.Fatalf("accepted queue lost or duplicated: %d", n.count.Load())
	}
}
