package app

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestIdleDeadlineExpiresOnlyWithoutProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := withIdleDeadline(context.Background(), time.Hour)
		defer cancel()
		for i := int64(1); i <= 10; i++ {
			time.Sleep(50 * time.Minute)
			ctx.advance(i)
			synctest.Wait()
			if ctx.Err() != nil {
				t.Fatalf("expired after %d steps of steady progress: %v", i, ctx.Err())
			}
		}
		// 同一数值重复上报不是进展。
		time.Sleep(50 * time.Minute)
		ctx.advance(10)
		time.Sleep(11 * time.Minute)
		synctest.Wait()
		select {
		case <-ctx.Done():
		default:
			t.Fatal("stalled work was not stopped")
		}
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) || !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			t.Fatalf("err=%v cause=%v", ctx.Err(), context.Cause(ctx))
		}
		ctx.advance(11)
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatal("progress revived an expired deadline")
		}
	})
}

func TestIdleDeadlineFollowsParentAndCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopped := errors.New("stopped")
		parent, stop := context.WithCancelCause(context.Background())
		ctx, cancel := withIdleDeadline(parent, time.Hour)
		defer cancel()
		child, release := context.WithCancel(ctx)
		defer release()
		stop(stopped)
		synctest.Wait()
		if !errors.Is(ctx.Err(), context.Canceled) || !errors.Is(context.Cause(ctx), stopped) {
			t.Fatalf("err=%v cause=%v", ctx.Err(), context.Cause(ctx))
		}
		if child.Err() == nil {
			t.Fatal("derived context outlived its parent")
		}

		own, cancelOwn := withIdleDeadline(context.Background(), time.Hour)
		cancelOwn()
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		if !errors.Is(own.Err(), context.Canceled) {
			t.Fatalf("released deadline reports %v", own.Err())
		}
	})
}
