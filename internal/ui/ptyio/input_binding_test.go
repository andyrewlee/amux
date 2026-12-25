package ptyio

import (
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/testutil"
)

// recvOrFail waits for a worker step without letting a regression hang the run.
func recvOrFail(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(testutil.FinishTimeout):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// A request the worker has dequeued but not begun sending is in neither the
// channel nor a send; it must still occupy its slot in the request bound.
func TestInputWriterBoundCountsDequeuedRequest(t *testing.T) {
	dequeued, deliver := make(chan struct{}), make(chan struct{})
	sending, release := make(chan struct{}), make(chan struct{})
	completed := make(chan struct{})
	w := NewInputWriter(4, func(string) error {
		close(sending)
		<-release
		return nil
	}, 1, InputWriterHooks{
		Decide: func(InputRequest) bool {
			close(dequeued)
			<-deliver
			return true
		},
		Complete: func(InputRequest) { close(completed) },
		Fail:     func(InputRequest, error) {},
	})
	go w.Run()
	t.Cleanup(func() {
		RetireInputWriter(w)
		JoinInputWriter(w)
	})
	fits := func() bool { return AdmissionFits(w, 1, 1, 1<<10) }

	if !fits() || !EnqueueInput(w, InputRequest{Data: "a"}) {
		t.Fatal("an idle writer must admit")
	}
	recvOrFail(t, dequeued, "the dequeue")
	if fits() {
		t.Error("a dequeued, undelivered request did not count against the bound")
	}
	close(deliver)
	recvOrFail(t, sending, "the send")
	if fits() {
		t.Error("an in-flight send did not count against the bound")
	}
	close(release)
	recvOrFail(t, completed, "the completion")
	if !fits() {
		t.Error("a completed request still occupies the bound")
	}
}

// Requests that are never sent must give their slot back too, or the bound
// would shrink until the pane refused all input.
func TestInputWriterBoundReleasesUnsentRequests(t *testing.T) {
	delivered := make(chan struct{}, 1)
	w := NewInputWriter(1, func(string) error { return nil }, 1, InputWriterHooks{
		Fail: func(InputRequest, error) {},
		Complete: func(InputRequest) {
			delivered <- struct{}{}
		},
	})
	if !EnqueueInput(w, InputRequest{Data: "stale", Gen: 2}) {
		t.Fatal("an empty queue must accept")
	}
	if EnqueueInput(w, InputRequest{Data: "overflow"}) {
		t.Fatal("a full queue must refuse")
	}
	go w.Run()
	t.Cleanup(func() {
		RetireInputWriter(w)
		JoinInputWriter(w)
	})
	// The worker skips the stale request, so the next one it completes proves
	// the skip is behind it.
	deadline := time.Now().Add(testutil.FinishTimeout)
	for !EnqueueInput(w, InputRequest{Data: "live"}) {
		if time.Now().After(deadline) {
			t.Fatal("the stale request never left the queue")
		}
		time.Sleep(time.Millisecond)
	}
	recvOrFail(t, delivered, "the live request")
	if !AdmissionFits(w, 1, 1, 1<<10) {
		t.Fatal("skipped and refused requests still occupy the bound")
	}
}
