package app

import (
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/process"
	"github.com/andyrewlee/amux/internal/ui/common"
)

// lifecycleScriptExitedMsg reports a detached lifecycle script's non-zero
// exit — the runner's exit-listener callback enqueues it through the
// external pump. Today only on-done is detached (setup/archive return their
// outcome to a synchronous caller); the scriptType is carried so any future
// detached hook routes correctly.
type lifecycleScriptExitedMsg struct {
	workspace  *data.Workspace
	scriptType process.ScriptType
	err        error
}

// handleLifecycleScriptExited surfaces a detached lifecycle failure the
// user would otherwise never see: an on-done hook that exits non-zero used
// to die in a Debug log. The transcript is already recorded, so the toast
// points at the O viewer — phrased for whether the failed workspace is the
// one the sidebar is showing.
func (a *App) handleLifecycleScriptExited(msg lifecycleScriptExitedMsg) tea.Cmd {
	name := "workspace"
	active := false
	if msg.workspace != nil {
		name = msg.workspace.Name
		active = a.isActiveWorkspace(msg.workspace)
	}
	hint := "select it and press O for output"
	if active {
		hint = "press O for output"
	}
	return a.toast.ShowWarning(fmt.Sprintf("%s hook failed for %s (%s) — %s",
		msg.scriptType, name, msg.err, hint))
}

// handleWorkspaceScriptStateChanged reports a run-script start/stop outcome and
// syncs the sidebar indicator to the state the workspace actually ended up in.
//
// An untrusted repo script is not a failure: nothing ran, deliberately, so it
// gets the same warning-plus-trust-dialog treatment as setup rather than an
// error. A workspace with no run script configured is also not a failure — the
// user pressed a key for a feature this repo does not use, so it just says so.
func (a *App) handleWorkspaceScriptStateChanged(msg messages.WorkspaceScriptStateChanged) tea.Cmd {
	if msg.Workspace == nil {
		// Every producer names a workspace, but this handler is reachable from
		// the message dispatch, so it must not assume that.
		return nil
	}

	var cmds []tea.Cmd
	// The sidebar tracks one workspace's script state — the one it is showing —
	// so an outcome for any other workspace must not overwrite it. Toggles from
	// the sidebar always name the active workspace; this guards the case where a
	// state change lands after the user has already switched away, which would
	// otherwise blank a still-correct indicator until the next reconcile.
	if a.sidebar != nil && a.isActiveWorkspace(msg.Workspace) && sameWorkspaceRecord(msg.Workspace, a.activeWorkspace) {
		a.sidebar.SetScriptRunning(msg.Workspace.Root, msg.Running)
	}

	switch {
	case msg.Err == nil:
		if msg.Running {
			cmds = append(cmds, a.toast.ShowSuccess("Started run script"))
		} else {
			cmds = append(cmds, a.toast.ShowSuccess("Stopped run script"))
		}

	case errors.Is(msg.Err, process.ErrNoScriptConfigured):
		cmds = append(cmds, a.toast.ShowWarning(
			"No run script configured (set \"run\" in .amux/workspaces.json)",
		))

	case errors.Is(msg.Err, process.ErrWorkspaceTeardown):
		// The toggle raced a teardown — the removal reports its own outcome,
		// but the key press did nothing so say so.
		cmds = append(cmds, a.toast.ShowInfo(fmt.Sprintf(
			"Cannot start run script: %s is being removed", msg.Workspace.Name,
		)))

	case errors.Is(msg.Err, process.ErrScriptsNotTrusted):
		var trustErr *process.ScriptsNotTrustedError
		var configHash string
		if errors.As(msg.Err, &trustErr) {
			configHash = trustErr.ConfigHash
		}
		cmds = append(cmds, a.toast.ShowWarning(fmt.Sprintf(
			"Skipped the run script for %s: repo not trusted yet", msg.Workspace.Name,
		)))
		ws := msg.Workspace
		cmds = append(cmds, func() tea.Msg {
			return messages.ShowTrustScriptsDialog{Workspace: ws, ConfigHash: configHash}
		})

	default:
		cmds = append(cmds, common.ReportError(
			errorContext(errorServiceWorkspace, "running workspace script"),
			msg.Err,
			"Run script failed: "+msg.Err.Error(),
		))
	}

	return common.SafeBatch(cmds...)
}

// handleWorkspaceOnDoneResult surfaces an on-done hook spawn failure. The
// trust case mirrors the run script: skipping an unapproved repo hook is a
// deliberate security outcome, not an error — warn and offer the trust
// dialog so the user can approve it for the next edge. A genuine spawn
// failure gets the standard error path.
func (a *App) handleWorkspaceOnDoneResult(msg messages.WorkspaceOnDoneResult) tea.Cmd {
	if msg.Err == nil {
		return nil
	}
	if errors.Is(msg.Err, process.ErrScriptsNotTrusted) {
		var trustErr *process.ScriptsNotTrustedError
		var configHash string
		if errors.As(msg.Err, &trustErr) {
			configHash = trustErr.ConfigHash
		}
		name := "workspace"
		ws := msg.Workspace
		if ws != nil {
			name = ws.Name
		}
		var cmds []tea.Cmd
		cmds = append(cmds, a.toast.ShowWarning(fmt.Sprintf(
			"Skipped the on-done hook for %s: repo not trusted yet", name,
		)))
		if ws != nil {
			cmds = append(cmds, func() tea.Msg {
				return messages.ShowTrustScriptsDialog{Workspace: ws, ConfigHash: configHash}
			})
		}
		return common.SafeBatch(cmds...)
	}
	return common.ReportError(
		errorContext(errorServiceWorkspace, "running on-done hook"),
		msg.Err,
		"on-done hook failed: "+msg.Err.Error(),
	)
}

// attachRunViewerCmd re-validates the viewer's pinned run session and reports
// the attach target back for dispatch — the status read is a tmux call, so it
// runs off the UI goroutine. The pinned check is load-bearing: a session that
// exited between enumeration and `a` reports "no live session" rather than
// attaching a dead pane or silently retargeting a newer session the user
// wasn't viewing.
func (a *App) attachRunViewerCmd(ws *data.Workspace, session string) tea.Cmd {
	svc := a.workspaceService
	if ws == nil || svc == nil {
		return nil
	}
	// Stamp the viewer's generation: runOutputToken bumps on close, reopen,
	// and every new enumeration, so a result stamped by a viewer that has
	// since moved on can never close (or attach beside) the newer one.
	token := a.overlays.runOutputToken
	snap := cloneForCmd(ws)
	return func() tea.Msg {
		var name string
		var ok bool
		if session != "" {
			name, ok = session, svc.RunScriptSessionAlive(session)
		} else {
			name, ok = svc.RunScriptAttachTarget(snap)
		}
		return runAttachTargetMsg{token: token, ws: snap, name: name, ok: ok}
	}
}

// runAttachTargetMsg carries the attach-target lookup result back to the UI.
// token is the run-viewer generation at dispatch — the result is only valid
// while that same viewer generation is current.
type runAttachTargetMsg struct {
	token int
	ws    *data.Workspace
	name  string
	ok    bool
}

// handleRunAttachTarget closes the overlay and opens the interactive
// run-viewer tab — the tab replaces the read-only viewer's job. A stale
// result (viewer closed or superseded while the tmux lookup was in flight)
// is dropped: it must never close the viewer now on screen.
func (a *App) handleRunAttachTarget(msg runAttachTargetMsg) tea.Cmd {
	if msg.token != a.overlays.runOutputToken {
		logging.Debug("Dropping stale run-attach result: viewer generation moved on")
		return nil
	}
	if msg.ws == nil {
		return nil
	}
	if !msg.ok || msg.name == "" {
		return a.toast.ShowInfo("No live run session for " + msg.ws.Name)
	}
	a.closeRunOutputDialog()
	if a.center == nil {
		return nil
	}
	newCenter, cmd := a.center.Update(messages.AttachRunSession{Workspace: msg.ws, SessionName: msg.name})
	a.center = newCenter
	return cmd
}
