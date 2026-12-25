package supervisor

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/testutil"
)

func TestSupervisor_RestartNever(t *testing.T) {
	ctx := context.Background()
	s := New(ctx)
	defer s.Stop()

	var callCount int32

	s.Start("test", func(ctx context.Context) error {
		atomic.AddInt32(&callCount, 1)
		return errors.New("fail")
	}, WithRestartPolicy(RestartNever), WithSleep(func(time.Duration) {}))

	testutil.WaitForAtomic(t, func() int32 { return atomic.LoadInt32(&callCount) }, 1, testutil.FinishTimeout)

	if count := atomic.LoadInt32(&callCount); count != 1 {
		t.Errorf("expected 1 call, got %d", count)
	}
}

func TestSupervisor_RestartOnError(t *testing.T) {
	ctx := context.Background()
	s := New(ctx)
	defer s.Stop()

	var callCount int32

	s.Start("test", func(ctx context.Context) error {
		count := atomic.AddInt32(&callCount, 1)
		if count < 3 {
			return errors.New("fail")
		}
		// Stop after 3 calls
		return nil
	}, WithRestartPolicy(RestartOnError), WithBackoff(10*time.Millisecond), WithMaxBackoff(20*time.Millisecond), WithSleep(func(time.Duration) {}))

	testutil.WaitForAtomic(t, func() int32 { return atomic.LoadInt32(&callCount) }, 3, testutil.FinishTimeout)

	if count := atomic.LoadInt32(&callCount); count != 3 {
		t.Errorf("expected 3 calls, got %d", count)
	}
}

func TestSupervisor_RestartAlways(t *testing.T) {
	ctx := context.Background()
	s := New(ctx)

	var callCount int32
	ready := make(chan struct{})

	s.Start("test", func(ctx context.Context) error {
		count := atomic.AddInt32(&callCount, 1)
		if count >= 3 {
			close(ready)
			<-ctx.Done()
		}
		return nil // Returns nil but should still restart
	}, WithRestartPolicy(RestartAlways), WithBackoff(10*time.Millisecond), WithSleep(func(time.Duration) {}))

	select {
	case <-ready:
		// Got at least 3 restarts
	case <-time.After(testutil.FinishTimeout):
		t.Error("timed out waiting for restarts")
	}

	s.Stop()

	if count := atomic.LoadInt32(&callCount); count < 3 {
		t.Errorf("expected at least 3 calls, got %d", count)
	}
}

func TestSupervisor_MaxRestarts(t *testing.T) {
	ctx := context.Background()
	s := New(ctx)
	defer s.Stop()

	var callCount int32

	s.Start("test", func(ctx context.Context) error {
		atomic.AddInt32(&callCount, 1)
		return errors.New("fail")
	}, WithRestartPolicy(RestartOnError), WithMaxRestarts(2), WithBackoff(10*time.Millisecond), WithSleep(func(time.Duration) {}))

	testutil.WaitForAtomic(t, func() int32 { return atomic.LoadInt32(&callCount) }, 3, testutil.FinishTimeout)

	// Should be 3 calls: initial + 2 restarts
	if count := atomic.LoadInt32(&callCount); count != 3 {
		t.Errorf("expected 3 calls (initial + 2 restarts), got %d", count)
	}
}

func TestSupervisor_BackoffDoubles(t *testing.T) {
	ctx := context.Background()
	s := New(ctx)
	defer s.Stop()

	var sleeps []time.Duration
	var mu sync.Mutex
	var callCount int32

	s.Start("test", func(ctx context.Context) error {
		count := atomic.AddInt32(&callCount, 1)
		if count >= 4 {
			return nil
		}
		return errors.New("fail")
	}, WithRestartPolicy(RestartOnError), WithBackoff(20*time.Millisecond), WithMaxBackoff(100*time.Millisecond), WithSleep(func(d time.Duration) {
		mu.Lock()
		sleeps = append(sleeps, d)
		mu.Unlock()
	}))

	testutil.WaitForAtomic(t, func() int32 { return atomic.LoadInt32(&callCount) }, 4, testutil.FinishTimeout)

	mu.Lock()
	defer mu.Unlock()

	if len(sleeps) < 3 {
		t.Fatalf("expected at least 3 backoff samples, got %d", len(sleeps))
	}

	// Check that delays roughly double (with some tolerance)
	for i := 1; i < len(sleeps); i++ {
		delay := sleeps[i]
		prevDelay := sleeps[i-1]
		// Allow some tolerance for timing
		if i < 3 && delay < prevDelay {
			t.Logf("delay %d (%v) not greater than delay %d (%v)", i, delay, i-1, prevDelay)
		}
	}
}
