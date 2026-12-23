package app

import (
	"fmt"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/fsm"
	"github.com/andyrewlee/amux/internal/logging"
)

// Staged dialog handoffs are two-slot control state: the create→agent-picker
// handoff (pendingWorkspaceCreate) and the picker→task-dialog handoff
// (pendingLaunchTask). Each crosses two dialog results by design, which is
// exactly why they are dangerous as bare data: a stale binding the next
// unrelated dialog would consume — e.g. an agent pick silently creating a
// workspace. dialogHandoffState is the checked control state; the project
// pointer, name, base ref, assistant, and workspace the slots carry are
// extended state written only through the stage/consume/cancel helpers.
type dialogHandoffState uint8

const (
	// handoffNone: neither handoff is armed.
	handoffNone dialogHandoffState = iota
	// handoffCreateStaged: a confirmed create dialog armed the picker
	// handoff (pendingWorkspaceCreate), awaiting the agent-picker result.
	handoffCreateStaged
	// handoffLaunchStaged: a ctrl+t picker pick armed the task-dialog
	// handoff (pendingLaunchTask), awaiting the launch-task result.
	handoffLaunchStaged
)

func (s dialogHandoffState) String() string {
	switch s {
	case handoffCreateStaged:
		return "create-staged"
	case handoffLaunchStaged:
		return "launch-staged"
	default:
		return "none"
	}
}

// dialogHandoffEvent is the handoff machine's alphabet. "Consumed" collapses
// back to none inside the same Update turn — the consuming result handler
// clears the slot and emits the follow-up message (CreateWorkspace /
// LaunchAgent) atomically, so there is no lingering consumed state to model.
type dialogHandoffEvent uint8

const (
	handoffEvtStageCreate dialogHandoffEvent = iota
	handoffEvtConsumeCreate
	handoffEvtCancelCreate
	handoffEvtStageLaunch
	handoffEvtConsumeLaunch
	handoffEvtCancelLaunch
	handoffEvtClearAll
)

func (e dialogHandoffEvent) String() string {
	switch e {
	case handoffEvtStageCreate:
		return "stage-create"
	case handoffEvtConsumeCreate:
		return "consume-create"
	case handoffEvtCancelCreate:
		return "cancel-create"
	case handoffEvtStageLaunch:
		return "stage-launch"
	case handoffEvtConsumeLaunch:
		return "consume-launch"
	case handoffEvtCancelLaunch:
		return "cancel-launch"
	default:
		return "clear-all"
	}
}

// dialogHandoffMachine is the staged-handoff table. Staging is legal only
// from none: re-staging is a re-entry bug (a second create confirm or ctrl+t
// pick while a handoff is armed), and cross-staging (arming one handoff
// while the other is armed) is the stale-binding hazard the guards exist to
// prevent — both are rejected by omission, fail-closed. Cancels from none
// are declared no-op self-loops because the clear paths run unconditionally
// (every dialog present clears the create handoff; panic recovery clears
// both). Consumes are strict: a consume arriving with nothing staged is a
// control bug worth a warning, not a silent pass.
var dialogHandoffMachine = fsm.MustCompile(fsm.Machine[dialogHandoffState, dialogHandoffEvent]{
	Name:    "dialog-handoff",
	Initial: handoffNone,
	Steps: []fsm.Step[dialogHandoffState, dialogHandoffEvent]{
		{From: handoffNone, Event: handoffEvtStageCreate, To: handoffCreateStaged},
		{From: handoffNone, Event: handoffEvtStageLaunch, To: handoffLaunchStaged},
		{From: handoffCreateStaged, Event: handoffEvtConsumeCreate, To: handoffNone},
		{From: handoffCreateStaged, Event: handoffEvtCancelCreate, To: handoffNone},
		{From: handoffCreateStaged, Event: handoffEvtClearAll, To: handoffNone},
		{From: handoffLaunchStaged, Event: handoffEvtConsumeLaunch, To: handoffNone},
		{From: handoffLaunchStaged, Event: handoffEvtCancelLaunch, To: handoffNone},
		{From: handoffLaunchStaged, Event: handoffEvtClearAll, To: handoffNone},
		{From: handoffNone, Event: handoffEvtCancelCreate, To: handoffNone},
		{From: handoffNone, Event: handoffEvtCancelLaunch, To: handoffNone},
		{From: handoffNone, Event: handoffEvtClearAll, To: handoffNone},
	},
})

// dialogHandoffCheck formally verifies the handoff table: every handoff
// state is reachable, staging lands on exactly its own slot, and every
// consume/cancel/clear edge lands on none — a handoff never half-arms or
// morphs into the other handoff.
func dialogHandoffCheck() error {
	return dialogHandoffMachine.Check(fsm.Checker[dialogHandoffState, dialogHandoffEvent]{
		Alphabet: []dialogHandoffEvent{
			handoffEvtStageCreate, handoffEvtConsumeCreate, handoffEvtCancelCreate,
			handoffEvtStageLaunch, handoffEvtConsumeLaunch, handoffEvtCancelLaunch,
			handoffEvtClearAll,
		},
		AllDeclaredReachable: true,
		Edge: func(_ dialogHandoffState, event dialogHandoffEvent, to dialogHandoffState) error {
			switch event {
			case handoffEvtStageCreate:
				if to != handoffCreateStaged {
					return fmt.Errorf("staging a create must arm the create slot, got %s", to)
				}
			case handoffEvtStageLaunch:
				if to != handoffLaunchStaged {
					return fmt.Errorf("staging a launch must arm the launch slot, got %s", to)
				}
			default:
				if to != handoffNone {
					return fmt.Errorf("event %s must return to none, got %s", event, to)
				}
			}
			return nil
		},
	})
}

// stepDialogHandoff applies one handoff event. A rejection is a control-flow
// bug (staging over an armed handoff, consuming an unarmed one); the state
// is left untouched and the caller is told so it can skip the data write —
// writing the slot anyway would be the stale binding this machine exists to
// make impossible.
func (a *App) stepDialogHandoff(e dialogHandoffEvent) bool {
	next, ok := dialogHandoffMachine.Next(a.dialogHandoff, e)
	if !ok {
		logging.Warn("dialog handoff: rejected event %s in state %s", e, a.dialogHandoff)
		return false
	}
	a.dialogHandoff = next
	return true
}

// stagePendingWorkspaceCreate arms the create→picker handoff. The data write
// happens only when the table accepts the staging.
func (a *App) stagePendingWorkspaceCreate(project *data.Project, name, base string) {
	if !a.stepDialogHandoff(handoffEvtStageCreate) {
		return
	}
	a.pendingWorkspaceCreate = pendingWorkspaceCreateState{project: project, name: name, base: base}
}

// consumePendingWorkspaceCreate drains the staged create handoff (the picker
// result accepted it). The data slot is cleared unconditionally to preserve
// the historical defensive behavior; the machine step warns if nothing was
// staged.
func (a *App) consumePendingWorkspaceCreate() pendingWorkspaceCreateState {
	pending := a.pendingWorkspaceCreate
	a.pendingWorkspaceCreate = pendingWorkspaceCreateState{}
	a.stepDialogHandoff(handoffEvtConsumeCreate)
	return pending
}

// stagePendingLaunch arms the picker→task-dialog handoff. The data write
// happens only when the table accepts the staging.
func (a *App) stagePendingLaunch(assistant string, workspace *data.Workspace) {
	if !a.stepDialogHandoff(handoffEvtStageLaunch) {
		return
	}
	a.pendingLaunchTask = pendingLaunchTaskState{assistant: assistant, workspace: workspace}
}

// consumePendingLaunch drains the staged launch handoff (the task dialog
// resolved). The data slot is cleared unconditionally; the machine step warns
// if nothing was staged.
func (a *App) consumePendingLaunch() pendingLaunchTaskState {
	pending := a.pendingLaunchTask
	a.pendingLaunchTask = pendingLaunchTaskState{}
	a.stepDialogHandoff(handoffEvtConsumeLaunch)
	return pending
}

// cancelPendingLaunch drops the staged launch handoff and reports whether
// one was armed (the task-dialog cancel path reopens the picker only when a
// pick was actually dropped).
func (a *App) cancelPendingLaunch() (armed bool) {
	armed = a.pendingLaunchTask.assistant != ""
	a.pendingLaunchTask = pendingLaunchTaskState{}
	a.stepDialogHandoff(handoffEvtCancelLaunch)
	return armed
}

// clearPendingHandoffs drops every staged dialog handoff — the create→
// agent-picker binding and the picker→task binding. Called on paths that
// abandon all in-flight flows at once (panic recovery); per-field clears
// that run conditionally (the displaced-result path binds each to its own
// dialog ID) stay manual at their sites.
func (a *App) clearPendingHandoffs() {
	a.pendingWorkspaceCreate = pendingWorkspaceCreateState{}
	a.pendingLaunchTask = pendingLaunchTaskState{}
	a.stepDialogHandoff(handoffEvtClearAll)
}
