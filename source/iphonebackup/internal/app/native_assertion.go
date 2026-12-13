package app

import (
	"context"
	"io"
	"time"
)

type nativePowerAssertionStarter struct {
	app *application
}

func (s nativePowerAssertionStarter) Start(parent context.Context, udid string, _ []string) (powerAssertionLease, error) {
	release, err := s.app.beginConnectionTask(&device{UDID: udid, Connection: connectTypeNetwork})
	if err != nil {
		return nil, err
	}
	started := false
	defer func() {
		if !started {
			release()
		}
	}()
	ctx, cancel := context.WithTimeout(parent, powerAssertionSeconds*time.Second)
	stopRoot := context.AfterFunc(s.app.rootCtx, cancel)
	client, err := s.app.wifiClient(ctx, udid)
	if err != nil {
		stopRoot()
		cancel()
		return nil, err
	}
	conn, err := client.AcquirePowerAssertion(ctx, powerAssertionSeconds)
	if err != nil {
		stopRoot()
		cancel()
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	lease := &execPowerAssertionLease{cancel: cancel, done: make(chan error, 1), processDone: make(chan struct{})}
	started = true
	go func() {
		defer close(lease.processDone)
		defer release()
		defer stopRoot()
		defer stop()
		defer cancel()
		defer conn.Close()
		_, err := io.Copy(io.Discard, conn)
		if ctx.Err() != nil {
			err = ctx.Err()
		} else if err == nil {
			err = errPowerAssertionExited
		}
		lease.done <- err
	}()
	return lease, nil
}
