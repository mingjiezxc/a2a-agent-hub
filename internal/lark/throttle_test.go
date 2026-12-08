package lark

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeClock makes the throttle deterministic without sleeping.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(_ context.Context, d time.Duration) error {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
	return nil
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)}
}

func newTestThrottle(min time.Duration, perSecond int) (*Throttle, *fakeClock) {
	clock := newFakeClock()
	th := NewThrottle(min, perSecond)
	th.now = clock.Now
	th.sleep = clock.Sleep
	return th, clock
}

func TestThrottleMinInterval(t *testing.T) {
	th, clock := newTestThrottle(300*time.Millisecond, 10)

	if !th.Allow() {
		t.Fatal("first Allow must succeed")
	}
	if th.Allow() {
		t.Fatal("second Allow within the interval must fail")
	}
	clock.now = clock.now.Add(299 * time.Millisecond)
	if th.Allow() {
		t.Fatal("Allow at 299ms must fail")
	}
	clock.now = clock.now.Add(1 * time.Millisecond)
	if !th.Allow() {
		t.Fatal("Allow at 300ms must succeed")
	}
}

func TestThrottlePerSecondCap(t *testing.T) {
	th, clock := newTestThrottle(time.Millisecond, 3)
	start := clock.Now()
	for i := 0; i < 3; i++ {
		if !th.Allow() {
			t.Fatalf("Allow %d must succeed", i)
		}
		clock.now = clock.now.Add(2 * time.Millisecond)
	}
	if th.Allow() {
		t.Fatal("fourth Allow inside the one second window must fail")
	}
	// Still inside the window after 500ms: the cap must hold.
	clock.now = start.Add(500 * time.Millisecond)
	if th.Allow() {
		t.Fatal("Allow must stay capped for one second")
	}
	clock.now = start.Add(time.Second + time.Millisecond)
	if !th.Allow() {
		t.Fatal("Allow after the window must succeed")
	}
}

func TestThrottleWaitBlocksUntilSlot(t *testing.T) {
	th, clock := newTestThrottle(300*time.Millisecond, 10)
	if err := th.Wait(context.Background()); err != nil {
		t.Fatalf("first Wait: %v", err)
	}
	before := clock.Now()
	if err := th.Wait(context.Background()); err != nil {
		t.Fatalf("second Wait: %v", err)
	}
	if elapsed := clock.Now().Sub(before); elapsed < 300*time.Millisecond {
		t.Fatalf("Wait returned after %v, want >= 300ms", elapsed)
	}
}

func TestThrottleWaitHonorsContext(t *testing.T) {
	th := NewThrottle(time.Hour, 10)
	if err := th.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := th.Wait(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Wait error = %v, want context.Canceled", err)
	}
}

func TestNoopThrottleNeverBlocks(t *testing.T) {
	th := NoopThrottle()
	for i := 0; i < 100; i++ {
		if !th.Allow() {
			t.Fatalf("NoopThrottle Allow %d failed", i)
		}
	}
	if err := th.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestNilThrottleIsSafe(t *testing.T) {
	var th *Throttle
	if !th.Allow() {
		t.Fatal("nil throttle Allow must return true")
	}
	if err := th.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if th.Interval() != 0 {
		t.Fatal("nil throttle interval must be zero")
	}
}
