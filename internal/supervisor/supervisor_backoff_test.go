package supervisor

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/andyrewlee/amux/internal/testutil"
)

func TestSupervisor_BackoffIsCancellable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(context.Background())

		// Real timer (no WithSleep stub) with a large backoff. A worker
		// mid-backoff must observe context cancellation and return promptly
		// instead of sleeping out the full backoff.
		s.Start("flapping", func(ctx context.Context) error {
			return errors.New("fail")
		}, WithRestartPolicy(RestartOnError), WithBackoff(10*time.Second), WithMaxBackoff(10*time.Second))

		// The worker has failed once and is inside the backoff.
		synctest.Wait()

		start := time.Now()
		if !s.StopWithTimeout(2 * time.Second) {
			t.Fatalf("StopWithTimeout returned false; backoff wait was not cancellable")
		}
		if waited := time.Since(start); waited != 0 {
			t.Fatalf("StopWithTimeout took %v of backoff time, want an immediate cancel", waited)
		}
	})
}

func TestSupervisor_BackoffResetsAfterRecovery(t *testing.T) {
	ctx := context.Background()
	s := New(ctx)
	defer s.Stop()

	var (
		mu     sync.Mutex
		sleeps []time.Duration
		// virtual clock advanced by the worker body to simulate a long-running
		// (recovered) run between failures, deterministically.
		clock = time.Unix(0, 0)
	)
	now := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return clock
	}
	advance := func(d time.Duration) {
		mu.Lock()
		clock = clock.Add(d)
		mu.Unlock()
	}

	var callCount int32
	s.Start("recovering", func(ctx context.Context) error {
		count := atomic.AddInt32(&callCount, 1)
		switch count {
		case 1:
			// First failure: short-lived, should escalate the backoff.
			return errors.New("fail-1")
		case 2:
			// Survived a long time before failing again: this should reset
			// backoff to the base value rather than keeping the escalated one.
			advance(10 * time.Second)
			return errors.New("fail-2")
		default:
			return nil // stop the loop
		}
	},
		WithRestartPolicy(RestartOnError),
		WithBackoff(20*time.Millisecond),
		WithMaxBackoff(2*time.Second),
		withNow(now),
		WithSleep(func(d time.Duration) {
			mu.Lock()
			sleeps = append(sleeps, d)
			mu.Unlock()
		}),
	)

	testutil.WaitForAtomic(t, func() int32 { return atomic.LoadInt32(&callCount) }, 3, testutil.FinishTimeout)

	mu.Lock()
	defer mu.Unlock()
	if len(sleeps) < 2 {
		t.Fatalf("expected at least 2 backoff samples, got %d: %v", len(sleeps), sleeps)
	}
	// After the first (short) failure the backoff escalates to 2x base = 40ms.
	if sleeps[0] != 20*time.Millisecond {
		t.Errorf("expected first backoff to be base 20ms, got %v", sleeps[0])
	}
	// After the second failure (which followed a long run) the backoff must
	// have reset to the base value instead of doubling further.
	if sleeps[1] != 20*time.Millisecond {
		t.Errorf("expected backoff to reset to base 20ms after recovery, got %v", sleeps[1])
	}
}

func TestSupervisor_BackoffRecoveryKeepsMaxRestartsCumulative(t *testing.T) {
	ctx := context.Background()
	s := New(ctx)
	defer s.Stop()

	var (
		mu     sync.Mutex
		clock  = time.Unix(0, 0)
		tooFar = make(chan struct{})
		once   sync.Once
	)
	now := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return clock
	}
	advance := func(d time.Duration) {
		mu.Lock()
		clock = clock.Add(d)
		mu.Unlock()
	}

	var callCount int32
	s.Start("recovering", func(ctx context.Context) error {
		count := atomic.AddInt32(&callCount, 1)
		if count > 3 {
			once.Do(func() { close(tooFar) })
		}
		advance(10 * time.Second)
		return errors.New("fail")
	},
		WithRestartPolicy(RestartOnError),
		WithMaxRestarts(2),
		WithBackoff(20*time.Millisecond),
		WithMaxBackoff(2*time.Second),
		withNow(now),
		WithSleep(func(time.Duration) {}),
	)

	testutil.WaitForAtomic(t, func() int32 { return atomic.LoadInt32(&callCount) }, 3, testutil.FinishTimeout)

	select {
	case <-tooFar:
		t.Fatalf("expected max restarts to stop after 3 calls, got at least %d", atomic.LoadInt32(&callCount))
	case <-time.After(50 * time.Millisecond):
	}
}
