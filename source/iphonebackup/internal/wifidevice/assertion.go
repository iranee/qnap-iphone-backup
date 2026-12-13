package wifidevice

import (
	"context"
	"net"
	"time"
)

func (c *Client) AcquirePowerAssertion(parent context.Context, seconds uint32) (net.Conn, error) {
	if seconds == 0 || seconds > 1200 {
		return nil, ErrServicePolicy
	}
	ctx, cancel := context.WithTimeout(parent, 35*time.Second)
	defer cancel()
	conn, err := c.OpenService(ctx, "com.apple.mobile.assertion_agent", false)
	if err != nil {
		return nil, err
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
	request := plist{
		"CommandKey":          "CommandCreateAssertion",
		"AssertionTypeKey":    "AMDPowerAssertionTypeWirelessSync",
		"AssertionNameKey":    "iPhoneBackup",
		"AssertionDetailKey":  "mobilebackup2 Wi-Fi backup",
		"AssertionTimeoutKey": float64(seconds),
	}
	if err := writeMessage(conn, request); err != nil {
		return nil, operationError(ctx, "assertion send", err)
	}
	response, err := readMessage(conn)
	if err != nil {
		return nil, operationError(ctx, "assertion receive", err)
	}
	if _, rejected := response["Error"]; rejected {
		return nil, &DeviceError{Request: "power assertion", Code: "Rejected"}
	}
	disarm()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	ready = true
	return conn, nil
}
