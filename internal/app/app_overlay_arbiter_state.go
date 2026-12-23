package app

import (
	"errors"

	"github.com/andyrewlee/amux/internal/fsm"
)

// overlayArbiterState is the deferred-open arbiter's control state: whether
// opens are queued, and whether any modal overlay is currently visible. The
// queue itself (and the drainedOverlayCmds follow-up batch) is extended
// state; this is the legality shape around them.
type overlayArbiterState uint8

const (
	// arbFreeHidden: queue empty, nothing modal visible — opens apply now.
	arbFreeHidden overlayArbiterState = iota
	// arbFreeShown: queue empty, a modal is visible — a new open defers.
	arbFreeShown
	// arbQueuedShown: opens queued behind a visible modal.
	arbQueuedShown
	// arbQueuedHidden: opens queued but nothing visible — the transient
	// window between a modal closing and the once-per-Update drain.
	arbQueuedHidden
)

func (s overlayArbiterState) String() string {
	switch s {
	case arbFreeShown:
		return "free-shown"
	case arbQueuedShown:
		return "queued-shown"
	case arbQueuedHidden:
		return "queued-hidden"
	default:
		return "free-hidden"
	}
}

// overlayArbiterEvent is the arbiter machine's alphabet. Open events are
// split by whether the applied open presented a modal, because both outcomes
// are legal and the machine must stay deterministic.
type overlayArbiterEvent uint8

const (
	// arbEvtOpenPresented: an open applied immediately and showed a modal.
	arbEvtOpenPresented overlayArbiterEvent = iota
	// arbEvtOpenQuiet: an open applied immediately and showed nothing (a
	// no-op closure or an open that failed its own drain-time fence).
	arbEvtOpenQuiet
	// arbEvtDefer: an open queued behind a visible modal.
	arbEvtDefer
	// arbEvtOverflowDrop: the queue was at pendingOverlayOpenCap, so the
	// open was dropped — never applied.
	arbEvtOverflowDrop
	// arbEvtModalClosed: the visible modal went away (drain may proceed).
	arbEvtModalClosed
	// arbEvtDrainCompleted: a drain pass applied the queued opens and
	// emptied the queue.
	arbEvtDrainCompleted
	// arbEvtDrainBlocked: a drain pass applied at least one open but one of
	// them presented a modal, so the remainder stays queued.
	arbEvtDrainBlocked
	// arbEvtSlotRefresh: a runOutput-slot open arrived while its own viewer
	// was visible and applied immediately without queueing — the
	// self-deadlock avoidance in requestRunOutputOpen.
	arbEvtSlotRefresh
)

func (e overlayArbiterEvent) String() string {
	switch e {
	case arbEvtOpenPresented:
		return "open-presented"
	case arbEvtOpenQuiet:
		return "open-quiet"
	case arbEvtDefer:
		return "defer"
	case arbEvtOverflowDrop:
		return "overflow-drop"
	case arbEvtModalClosed:
		return "modal-closed"
	case arbEvtDrainCompleted:
		return "drain-completed"
	case arbEvtDrainBlocked:
		return "drain-blocked"
	default:
		return "slot-refresh"
	}
}

// overlayArbiterMachine is the overlay-arbitration table: an open applies
// immediately only when nothing modal is visible, defers behind a visible
// modal, is dropped at the cap, and drains once nothing is visible. A
// runOutput-slot refresh never queues (it would wait behind itself).
var overlayArbiterMachine = fsm.MustCompile(fsm.Machine[overlayArbiterState, overlayArbiterEvent]{
	Name:    "overlay-arbiter",
	Initial: arbFreeHidden,
	Steps: []fsm.Step[overlayArbiterState, overlayArbiterEvent]{
		{From: arbFreeHidden, Event: arbEvtOpenPresented, To: arbFreeShown},
		{From: arbFreeHidden, Event: arbEvtOpenQuiet, To: arbFreeHidden},
		{From: arbFreeShown, Event: arbEvtDefer, To: arbQueuedShown},
		{From: arbQueuedShown, Event: arbEvtDefer, To: arbQueuedShown},
		{From: arbQueuedShown, Event: arbEvtOverflowDrop, To: arbQueuedShown},
		{From: arbQueuedHidden, Event: arbEvtOpenPresented, To: arbQueuedShown},
		{From: arbQueuedHidden, Event: arbEvtOpenQuiet, To: arbQueuedHidden},
		{From: arbFreeShown, Event: arbEvtModalClosed, To: arbFreeHidden},
		{From: arbQueuedShown, Event: arbEvtModalClosed, To: arbQueuedHidden},
		{From: arbQueuedHidden, Event: arbEvtDrainCompleted, To: arbFreeHidden},
		{From: arbQueuedHidden, Event: arbEvtDrainBlocked, To: arbQueuedShown},
		{From: arbFreeHidden, Event: arbEvtSlotRefresh, To: arbFreeHidden},
		{From: arbFreeShown, Event: arbEvtSlotRefresh, To: arbFreeShown},
		{From: arbQueuedShown, Event: arbEvtSlotRefresh, To: arbQueuedShown},
		{From: arbQueuedHidden, Event: arbEvtSlotRefresh, To: arbQueuedHidden},
	},
})

// overlayArbiterCheck formally verifies the arbiter table: a deferred open
// always stays queued (never applied under a visible modal), a drop can only
// happen from a queued state (the cap cannot be hit on an empty queue),
// drains run only when nothing is visible, and a slot refresh never changes
// the arbiter state — the queued-behind-itself deadlock is unwritable. The
// immediate-open events being absent from both shown states is the table
// itself speaking: an undeclared (state, event) pair is a rejection, so an
// open can never apply while a modal is visible.
func overlayArbiterCheck() error {
	return overlayArbiterMachine.Check(fsm.Checker[overlayArbiterState, overlayArbiterEvent]{
		Alphabet: []overlayArbiterEvent{
			arbEvtOpenPresented, arbEvtOpenQuiet, arbEvtDefer, arbEvtOverflowDrop,
			arbEvtModalClosed, arbEvtDrainCompleted, arbEvtDrainBlocked, arbEvtSlotRefresh,
		},
		AllDeclaredReachable: true,
		Edge: func(from overlayArbiterState, event overlayArbiterEvent, to overlayArbiterState) error {
			switch event {
			case arbEvtDefer:
				if to != arbQueuedShown {
					return errors.New("a deferred open must stay queued behind the visible modal")
				}
			case arbEvtOverflowDrop:
				if from != arbQueuedShown || to != arbQueuedShown {
					return errors.New("a drop requires a full queue, which is always queued-shown")
				}
			case arbEvtDrainCompleted:
				if from != arbQueuedHidden || to != arbFreeHidden {
					return errors.New("a completed drain starts from a visible-free queue and empties it")
				}
			case arbEvtDrainBlocked:
				if from != arbQueuedHidden || to != arbQueuedShown {
					return errors.New("a blocked drain starts from a visible-free queue and leaves the remainder queued")
				}
			case arbEvtSlotRefresh:
				if from != to {
					return errors.New("a slot refresh must never change arbiter state (self-deadlock avoidance)")
				}
			}
			return nil
		},
	})
}
