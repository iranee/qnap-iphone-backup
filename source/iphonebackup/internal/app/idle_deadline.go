package app

import (
	"context"
	"sync"
	"time"
)

// idleDeadline 只在连续 limit 时间没有进展时到期，到期错误与 context.WithTimeout 相同。
type idleDeadline struct {
	context.Context
	done     chan struct{}
	mu       sync.Mutex
	err      error
	timer    *time.Timer
	limit    time.Duration
	position int64
}

func withIdleDeadline(parent context.Context, limit time.Duration) (*idleDeadline, context.CancelFunc) {
	c := &idleDeadline{Context: parent, done: make(chan struct{}), limit: limit}
	c.timer = time.AfterFunc(limit, func() { c.finish(context.DeadlineExceeded) })
	stop := context.AfterFunc(parent, func() { c.finish(parent.Err()) })
	return c, func() {
		stop()
		c.finish(context.Canceled)
	}
}

func (c *idleDeadline) finish(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return
	}
	c.err = err
	c.timer.Stop()
	close(c.done)
}

func (c *idleDeadline) Done() <-chan struct{} { return c.done }
func (c *idleDeadline) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// advance 以累计处理量报告进展；数值没有变化不算进展。
func (c *idleDeadline) advance(position int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil || position == c.position {
		return
	}
	c.position = position
	c.timer.Reset(c.limit)
}
