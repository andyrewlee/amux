package app

import (
	"errors"

	"github.com/andyrewlee/amux/internal/fsm"
	"github.com/andyrewlee/amux/internal/logging"
)

// dialogSlotState is the registry-dialog slot's lifecycle. dialogSeq and
// dialogOpenSeq (the instance stamp a bound result must match) are extended
// state; this is the control shape around them.
type dialogSlotState uint8

const (
	// dialogSlotClosed: no app dialog visible (dialogOpenSeq == 0).
	dialogSlotClosed dialogSlotState = iota
	// dialogSlotOpen: an app dialog is visible under one instance's seq.
	dialogSlotOpen
)

func (s dialogSlotState) String() string {
	if s == dialogSlotOpen {
		return "open"
	}
	return "closed"
}

// dialogSlotEvent is the dialog-slot machine's alphabet.
type dialogSlotEvent uint8

const (
	// slotEvtPresent: a dialog is shown while the slot is closed.
	slotEvtPresent dialogSlotEvent = iota
	// slotEvtReplace: a dialog is shown over an open one (seq bumped — the
	// displaced instance's results become stale).
	slotEvtReplace
	// slotEvtResultBound: a result whose seq matches the open instance —
	// the only event that may close the slot.
	slotEvtResultBound
	// slotEvtResultStale: a result whose seq does not match — dropped; the
	// live dialog must survive it.
	slotEvtResultStale
	// slotEvtResultUnbound: a result produced outside the dialog slot (the
	// FilePicker's DialogAddProject); the slot is untouched either way.
	slotEvtResultUnbound
)

func (e dialogSlotEvent) String() string {
	switch e {
	case slotEvtPresent:
		return "present"
	case slotEvtReplace:
		return "replace"
	case slotEvtResultBound:
		return "result-bound"
	case slotEvtResultStale:
		return "result-stale"
	default:
		return "result-unbound"
	}
}

// dialogSlotMachine is the dialog open/replace/stale-drop table: presenting
// opens or replaces; only a bound (seq-matching) result closes the slot; a
// stale result leaves the live dialog exactly as it was. The closed
// stale-drop self-loop is the late-arriving straggler: a result landing
// after its dialog already resolved is dropped, not applied.
var dialogSlotMachine = fsm.MustCompile(fsm.Machine[dialogSlotState, dialogSlotEvent]{
	Name:    "dialog-slot",
	Initial: dialogSlotClosed,
	Steps: []fsm.Step[dialogSlotState, dialogSlotEvent]{
		{From: dialogSlotClosed, Event: slotEvtPresent, To: dialogSlotOpen},
		{From: dialogSlotOpen, Event: slotEvtReplace, To: dialogSlotOpen},
		{From: dialogSlotOpen, Event: slotEvtResultBound, To: dialogSlotClosed},
		{From: dialogSlotOpen, Event: slotEvtResultStale, To: dialogSlotOpen},
		{From: dialogSlotOpen, Event: slotEvtResultUnbound, To: dialogSlotOpen},
		{From: dialogSlotClosed, Event: slotEvtResultUnbound, To: dialogSlotClosed},
		{From: dialogSlotClosed, Event: slotEvtResultStale, To: dialogSlotClosed},
	},
})

// dialogSlotCheck formally verifies the dialog-slot table: only a bound
// result closes the slot, a stale result never does (the live dialog must
// survive a displaced instance's late result), and a replace keeps the slot
// open under the newer instance's seq.
func dialogSlotCheck() error {
	return dialogSlotMachine.Check(fsm.Checker[dialogSlotState, dialogSlotEvent]{
		Alphabet: []dialogSlotEvent{
			slotEvtPresent, slotEvtReplace, slotEvtResultBound,
			slotEvtResultStale, slotEvtResultUnbound,
		},
		AllDeclaredReachable: true,
		Edge: func(from dialogSlotState, event dialogSlotEvent, to dialogSlotState) error {
			switch event {
			case slotEvtResultStale, slotEvtResultUnbound:
				if to != from {
					return errors.New("a stale or unbound result must leave the dialog slot untouched")
				}
			case slotEvtResultBound:
				if to != dialogSlotClosed {
					return errors.New("a bound result must close the dialog slot")
				}
			case slotEvtReplace:
				if to != dialogSlotOpen {
					return errors.New("a replace must keep the slot open under the newer seq")
				}
			case slotEvtPresent:
				if to != dialogSlotOpen {
					return errors.New("presenting must open the dialog slot")
				}
			}
			return nil
		},
	})
}

// stepDialogSlot applies one dialog-slot event, warning on a rejected move
// (a control bug such as a bound result arriving while the slot is closed).
func (a *App) stepDialogSlot(e dialogSlotEvent) {
	if next, ok := dialogSlotMachine.Next(a.dialogSlot, e); ok {
		a.dialogSlot = next
	} else {
		logging.Warn("dialog slot: rejected event %s in state %s", e, a.dialogSlot)
	}
}
