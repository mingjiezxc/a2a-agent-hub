package lark

import (
	"context"
	"sync"
	"time"
)

const (
	// DefaultThrottleInterval is the minimum spacing between two CardKit writes
	// for one card (300 ms).
	DefaultThrottleInterval = 300 * time.Millisecond
	// DefaultThrottlePerSecond caps card writes per second (10 QPS).
	DefaultThrottlePerSecond = 10
)

// Throttle enforces a minimum interval and a per-second cap for card updates.
// It supports both a blocking Wait and a non-blocking Allow so a fast token
// stream can skip intermediate frames instead of stalling the turn.
type Throttle struct {
	mu     sync.Mutex
	min    time.Duration
	max    int
	window time.Duration

	last        time.Time
	windowStart time.Time
	inWindow    int

	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

// NewThrottle builds a throttle with the given minimum interval and per-second
// cap. Zero or negative values fall back to the defaults.
func NewThrottle(minInterval time.Duration, perSecond int) *Throttle {
	if minInterval <= 0 {
		minInterval = DefaultThrottleInterval
	}
	if perSecond <= 0 {
		perSecond = DefaultThrottlePerSecond
	}
	return &Throttle{
		min:    minInterval,
		max:    perSecond,
		window: time.Second,
		now:    time.Now,
		sleep:  sleepContext,
	}
}

// NoopThrottle returns a throttle that never waits; used by tests.
func NoopThrottle() *Throttle {
	return &Throttle{min: 0, max: 1 << 30, window: time.Second, now: time.Now, sleep: sleepContext}
}

// Interval reports the configured minimum spacing.
func (t *Throttle) Interval() time.Duration {
	if t == nil {
		return 0
	}
	return t.min
}

// Allow reserves a slot when one is available right now.
func (t *Throttle) Allow() bool {
	if t == nil {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	t.rollWindowLocked(now)
	if t.inWindow >= t.max {
		return false
	}
	if !t.last.IsZero() && now.Sub(t.last) < t.min {
		return false
	}
	if t.windowStart.IsZero() {
		t.windowStart = now
	}
	t.inWindow++
	t.last = now
	return true
}

// Wait blocks until a slot is available or ctx is done.
func (t *Throttle) Wait(ctx context.Context) error {
	if t == nil {
		return nil
	}
	for {
		if t.Allow() {
			return nil
		}
		d := t.delay()
		if d <= 0 {
			d = time.Millisecond
		}
		if err := t.sleep(ctx, d); err != nil {
			return err
		}
	}
}

// delay reports how long the caller should wait for the next allowed slot.
func (t *Throttle) delay() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	t.rollWindowLocked(now)

	var d time.Duration
	if !t.last.IsZero() {
		if rest := t.min - now.Sub(t.last); rest > d {
			d = rest
		}
	}
	if t.inWindow >= t.max {
		if rest := t.window - now.Sub(t.windowStart); rest > d {
			d = rest
		}
	}
	return d
}

func (t *Throttle) rollWindowLocked(now time.Time) {
	if t.windowStart.IsZero() || now.Sub(t.windowStart) >= t.window {
		t.windowStart = now
		t.inWindow = 0
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
