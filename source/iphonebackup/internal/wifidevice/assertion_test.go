package wifidevice

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestPowerAssertionProtocolAndRelease(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(map[bool]string{false: "accepted", true: "rejected"}[reject], func(t *testing.T) {
			client, peer, _ := fixture(t)
			closed := make(chan struct{})
			mockDial(t, client, func(address string, raw net.Conn) {
				if address == "192.0.2.1:62078" {
					_ = (simulatedDevice{certificate: peer, servicePort: 49153}).serve(raw)
					return
				}
				defer close(closed)
				secure := tls.Server(raw, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{peer}, ClientAuth: tls.RequireAnyClientCert})
				request, err := readMessage(secure)
				if err != nil {
					t.Error(err)
					return
				}
				if request["CommandKey"] != "CommandCreateAssertion" || request["AssertionTypeKey"] != "AMDPowerAssertionTypeWirelessSync" || request["AssertionTimeoutKey"] != float64(1200) {
					t.Error("power assertion contract changed")
				}
				if request["AssertionNameKey"] != "iPhoneBackup" {
					t.Error("保持唤醒请求未使用 iPhoneBackup 应用名")
				}
				response := plist{}
				if reject {
					response["Error"] = "synthetic-secret-not-for-logs"
				}
				if err := writeMessage(secure, response); err != nil {
					t.Error(err)
					return
				}
				_, _ = io.Copy(io.Discard, secure)
			})
			conn, err := client.AcquirePowerAssertion(context.Background(), 1200)
			if reject {
				var rejected *DeviceError
				if !errors.As(err, &rejected) || rejected.Code != "Rejected" {
					t.Fatal("rejection was not sanitized")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				_ = conn.Close()
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("assertion stream leaked")
			}
		})
	}
}

func TestPowerAssertionPolicyAndCancellation(t *testing.T) {
	client, peer, _ := fixture(t)
	client.dial = func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("invalid duration dialed")
		return nil, nil
	}
	for _, seconds := range []uint32{0, 1201} {
		if _, err := client.AcquirePowerAssertion(context.Background(), seconds); !errors.Is(err, ErrServicePolicy) {
			t.Fatal(err)
		}
	}
	mockDial(t, client, func(address string, raw net.Conn) {
		if address == "192.0.2.1:62078" {
			_ = (simulatedDevice{certificate: peer, servicePort: 49153}).serve(raw)
			return
		}
		secure := tls.Server(raw, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{peer}, ClientAuth: tls.RequireAnyClientCert})
		_, _ = readMessage(secure)
		_, _ = io.Copy(io.Discard, secure)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := client.AcquirePowerAssertion(ctx, 1200); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("assertion cancellation lost: %v", err)
	}
}
