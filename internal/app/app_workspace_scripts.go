package app

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/app/workspacesvc"
	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/process"
	"github.com/andyrewlee/amux/internal/ui/common"
)

// handleToggleWorkspaceScript starts the workspace's `run` script, or stops it
// when one is already running. The decision lives here rather than in the
// sidebar because the App owns the ScriptRunner and so is the only component
// that can answer "is it running right now?" without duplicating that state.
func (a *App) handleToggleWorkspaceScript(msg messages.ToggleWorkspaceScript) tea.Cmd {
	if msg.Workspace == nil || a.workspaceService == nil {
		return nil
	}
	return a.workspaceService.ToggleScriptAsync(cloneForCmd(msg.Workspace))
}

// handleRerunWorkspaceScript re-runs a lifecycle script on demand — today only
// setup is reachable this way (the sidebar's `u` key). It reuses
// RunSetupAsync, so the trust gate applies identically to the create-time run;
// the completion is tagged Rerun so the handler can confirm a run the user
// explicitly asked for rather than staying silent like the initial run.
func (a *App) handleRerunWorkspaceScript(msg messages.RerunWorkspaceScript) tea.Cmd {
	if msg.Workspace == nil || a.workspaceService == nil || msg.Script != process.ScriptSetup {
		return nil
	}
	inner := a.workspaceService.RunSetupAsync(cloneForCmd(msg.Workspace))
	if inner == nil {
		return nil
	}
	return func() tea.Msg {
		out := inner()
		if done, ok := out.(messages.WorkspaceSetupComplete); ok {
			done.Rerun = true
			return done
		}
		return out
	}
}

// isActiveWorkspace reports whether ws is the workspace the UI is showing,
// matching on root the way the rest of the app does so a rebound pointer for
// the same workspace still counts.
func (a *App) isActiveWorkspace(ws *data.Workspace) bool {
	if ws == nil || a.activeWorkspace == nil {
		return false
	}
	return rootsReferToSameWorkspace(ws.Root, a.activeWorkspace.Root)
}

// sameWorkspaceRecord reports whether a and b are the same workspace RECORD —
// not merely the same location. Path-derived identity (ID/MetadataID/
// ComputedID) is deliberately identical across delete-and-recreate at the same
// root, so it cannot distinguish a result stamped by a dead record from one
// stamped by its replacement; Created is the persisted record-instance
// discriminator. Records with no Created data (unsaved fixtures) fall back to
// the caller's location check.
func sameWorkspaceRecord(a, b *data.Workspace) bool {
	if a == nil || b == nil {
		return false
	}
	if a.Created.IsZero() || b.Created.IsZero() {
		return true
	}
	return a.Created.Equal(b.Created)
}

// cloneForCmd snapshots a workspace for handoff into a background Cmd —
// Bubble Tea Cmds run off the Update loop, and a live *data.Workspace read
// there races the loop's own writes (Env edits, scripts confirmation) with
// torn Scripts/Env/Repo state as the consequence. Clone preserves store
// identity, so fencing and persistence keys are unaffected. Nil-safe so
// dispatch sites keep their pass-through shape.
func cloneForCmd(ws *data.Workspace) *data.Workspace {
	if ws == nil {
		return nil
	}
	snap := ws.Clone()
	return &snap
}

// requestRunScriptStatus emits the run-script status check as a Cmd rather
// than running it inline: RunScriptStatus shells `tmux list-sessions` plus a
// display-message per session, and a wedged tmux would otherwise freeze the
// Update loop for up to the tmux timeout every tick. It returns nil when a
// check is already in flight so a wedged server degrades to stale indicators
// instead of piling up goroutines.
func (a *App) requestRunScriptStatus() tea.Cmd {
	if a.sidebar == nil || a.activeWorkspace == nil || a.workspaceService == nil {
		return nil
	}
	if a.runScriptStatusInFlight {
		return nil
	}
	ws := cloneForCmd(a.activeWorkspace)
	a.runScriptStatusInFlight = true
	stampedIDs := workspacesvc.WorkspaceIDStrings(ws)
	svc := a.workspaceService
	// panicAsMsg: the panic fallback must carry the stamped identity so the
	// handler's stale-check still runs and runScriptStatusInFlight clears;
	// LastExit -1 = unknown, so a dead check never reads as a crash exit.
	return panicAsMsg(func() tea.Msg {
		alive, lastExit := svc.RunScriptStatus(ws)
		return messages.RunScriptStatusResult{
			Workspace:    ws,
			WorkspaceIDs: stampedIDs,
			Alive:        alive,
			LastExit:     lastExit,
		}
	}, func(error) tea.Msg {
		return messages.RunScriptStatusResult{
			Workspace:    ws,
			WorkspaceIDs: stampedIDs,
			Alive:        false,
			LastExit:     -1,
		}
	})
}

// handleRunScriptStatusResult reconciles the sidebar's [run] marker with the
// status result. Stale results — the user switched or shelved the workspace
// while the check was in flight — are dropped by identity so they cannot
// clobber the current workspace's indicator.
//
// Start and stop both report their outcome, but a run script can also end on
// its own — a dev server that crashes, or a command that simply finishes — and
// nothing tells the UI when it does. Without this the marker would claim a live
// script indefinitely. It rides the existing git-status tick rather than adding
// a ticker of its own.
func (a *App) handleRunScriptStatusResult(msg messages.RunScriptStatusResult) tea.Cmd {
	a.runScriptStatusInFlight = false
	if a.sidebar == nil || a.activeWorkspace == nil || msg.Workspace == nil {
		return nil
	}
	current := workspacesvc.WorkspaceIDsOrComputed(a.activeWorkspace, nil)
	relevant := false
	for _, want := range current {
		for _, got := range msg.WorkspaceIDs {
			if got == want {
				relevant = true
				break
			}
		}
	}
	if !relevant {
		return nil
	}
	ws := msg.Workspace
	alive, lastExit := msg.Alive, msg.LastExit
	a.sidebar.SetScriptRunning(ws.Root, alive)

	// Surface a crashed run instead of silently clearing the badge: when the
	// tracked state flips running→stopped for this workspace with a non-zero
	// exit, say so and point at the captured output. Tracked per-root so
	// switching workspaces reseeds rather than misfiring.
	root := data.NormalizePath(ws.Root)
	if a.lastRunScriptRoot != root {
		a.lastRunScriptRoot = root
		a.lastRunScriptAlive = alive
		return nil
	}
	if a.lastRunScriptAlive && !alive && lastExit > 0 {
		a.lastRunScriptAlive = false
		return a.toast.ShowWarning(fmt.Sprintf(
			"Run script for %s exited with status %d — press R for output", ws.Name, lastExit,
		))
	}
	a.lastRunScriptAlive = alive
	return nil
}

// handleShowScriptOutput opens the read-only viewer with the workspace's
// lifecycle-script output — the last setup, archive, and on-done
// transcripts, each bounded by the runner's tail buffer. While a setup is
// in-flight the viewer also shows that run's live tail and refreshes on
// runOutputTickInterval — the setup script's long silent stretch is exactly
// the case the recorded-transcript view renders like a hang. Once the setup
// finishes the loop lands the recorded transcript and disarms, so an idle
// viewer stays static as before.
func (a *App) handleShowScriptOutput(msg messages.ShowScriptOutput) tea.Cmd {
	if msg.Workspace == nil || a.workspaceService == nil {
		return nil
	}
	liveText, live := a.workspaceService.LiveSetupOutput(msg.Workspace)
	content := composeScriptOutputView(a.workspaceService.LastScriptOutputs(msg.Workspace), liveText, live)
	if content == "" {
		return a.toast.ShowInfo("No lifecycle script output for " + msg.Workspace.Name)
	}
	a.presentWorkspaceOverlay(msg.Workspace, func(ws *data.Workspace) {
		a.overlays.beginRunOutputFlavor(runOutputFlavorScript)
		a.overlays.runOutputWorkspace = ws
		a.overlays.runOutputToken++
		a.overlays.runOutput = common.NewOutputDialog("Script output — "+ws.Name, content)
		a.overlays.runOutput.SetSearchable(true)
		a.overlays.runOutput.SetSize(a.width, a.height)
		a.overlays.runOutput.Show()
		if live {
			// Arm the refresh at present time, matching the run viewer's
			// deferred-open contract: a tick scheduled at request time could
			// fire on a viewer that doesn't exist yet, drop, and never
			// recover. drainPendingOverlayOpens returns this cmd for Update
			// to batch (also covers the synchronous fast path).
			a.drainedOverlayCmds = append(a.drainedOverlayCmds,
				a.scheduleRunOutputTick(a.overlays.runOutputToken))
		}
	})
	return nil
}

// composeScriptOutputView renders the lifecycle transcripts as one
// scrollable document: a section per script type in lifecycle order, each
// headed by its outcome and finish time. While a setup is in-flight
// (setupLive) its section shows the in-progress tail instead of the last
// recorded run — the live bytes are fresher and the running sequence has no
// FinishedAt yet.
func composeScriptOutputView(outputs map[process.ScriptType]process.ScriptOutput, liveText string, setupLive bool) string {
	var b strings.Builder
	for _, st := range []process.ScriptType{process.ScriptSetup, process.ScriptArchive, process.ScriptOnDone} {
		if st == process.ScriptSetup && setupLive {
			if b.Len() > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString("── setup ── running\n\n")
			if liveText == "" {
				b.WriteString("(no output yet)")
			} else {
				b.WriteString(liveText)
			}
			continue
		}
		entry, ok := outputs[st]
		if !ok {
			continue
		}
		outcome := "ok"
		if entry.Err != "" {
			outcome = "failed — " + entry.Err
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "── %s ── %s · %s\n\n", st, outcome, entry.FinishedAt.Format("15:04:05"))
		b.WriteString(entry.Text)
	}
	return b.String()
}
