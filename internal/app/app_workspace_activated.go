package app

import (
	"errors"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/git"
	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/messages"
)

// handleWorkspaceActivated processes the WorkspaceActivated message.
func (a *App) handleWorkspaceActivated(msg messages.WorkspaceActivated) []tea.Cmd {
	var cmds []tea.Cmd
	// Capture the previously-active workspace root before it is overwritten so
	// watchActivatedWorkspace can release its file watch.
	var previousRoot string
	if a.activeWorkspace != nil {
		previousRoot = a.activeWorkspace.Root
	}
	a.activeProject = msg.Project
	a.activeWorkspace = msg.Workspace
	a.showWelcome = false
	a.centerBtnFocused = false
	a.centerBtnIndex = 0
	a.center.SetWorkspace(msg.Workspace)
	appendCmd(&cmds, a.sidebar.SetWorkspace(msg.Workspace))
	// Bring the run-script indicator in line with the newly active workspace
	// immediately, rather than letting the periodic reconcile show the previous
	// workspace's state for up to a tick. Async: the check shells tmux.
	appendCmd(&cmds, a.requestRunScriptStatus())
	a.sidebarTerminal.SetWorkspacePreview(msg.Workspace)

	cmds = append(cmds, a.restoreActivatedWorkspaceTabs(msg.Workspace)...)
	focusCmd, centerFocused := a.focusActivatedWorkspace(msg.Workspace)
	appendCmd(&cmds, focusCmd)

	// Sync active workspaces to dashboard (fixes spinner race condition)
	appendCmd(&cmds, a.syncActiveWorkspacesToDashboard())
	newDashboard, cmd := a.dashboard.Update(msg)
	a.dashboard = newDashboard
	appendCmd(&cmds, cmd)

	if msg.Workspace != nil {
		// Refresh git status for sidebar (full mode for line stats)
		appendCmd(&cmds, a.requestGitStatusFull(msg.Workspace.Root))
		appendCmd(&cmds, a.watchActivatedWorkspace(previousRoot, msg.Workspace.Root))
	}
	// Ensure spinner starts if needed after sync
	appendCmd(&cmds, a.dashboard.StartSpinnerIfNeeded())
	// Seamless UX: if restored active tab is detached, auto-reattach on workspace
	// activation. Focusing the center pane already attempted the reattach.
	if !centerFocused {
		appendCmd(&cmds, a.center.ReattachActiveTabIfDetached())
	}
	cmds = append(cmds, a.enforceAttachedAgentTabLimit()...)
	// Re-check the terminal limit too: activation changes which workspace's
	// terminals are exempt, so a workspace that grew over the limit while
	// active becomes evictable only once the user switches away.
	a.enforceAttachedTerminalTabLimit()
	// Start the assistant picked during creation, now that this workspace owns
	// the center pane. The tab this creates re-runs the limit checks above via
	// TabCreated, so it is enforced against the new tab too.
	appendCmd(&cmds, a.launchPendingAgent(msg.Workspace))
	return cmds
}

// restoreActivatedWorkspaceTabs discovers the workspace's shared tmux tabs and
// terminals, then syncs and restores its persisted tabs.
func (a *App) restoreActivatedWorkspaceTabs(ws *data.Workspace) []tea.Cmd {
	var cmds []tea.Cmd
	if !a.hasPendingAgentLaunch(ws) {
		appendCmd(&cmds, a.discoverWorkspaceTabsFromTmux(ws))
	}
	appendCmd(&cmds, a.discoverSidebarTerminalsFromTmux(ws))
	appendCmd(&cmds, a.syncWorkspaceTabsFromTmux(ws))
	appendCmd(&cmds, a.center.RestoreTabsFromWorkspace(ws))
	return cmds
}

// focusActivatedWorkspace routes keyboard input for a newly active workspace.
// Mouse-first behavior: a workspace that already has center chat tabs takes
// input in its active chat tab immediately. centerFocused reports whether the
// center pane took focus, whatever the returned command.
func (a *App) focusActivatedWorkspace(ws *data.Workspace) (cmd tea.Cmd, centerFocused bool) {
	if ws == nil {
		return nil, false
	}
	if a.layout == nil || !a.layout.ShowCenter() {
		// Keep keyboard routing on the visible pane in dashboard-only layouts.
		return a.focusPane(messages.PaneDashboard), false
	}
	// In-memory tabs are available immediately for workspaces visited in this
	// process; persisted tab metadata counts too, so focus does not depend on
	// synchronous tab hydration timing.
	tabs, _ := a.center.GetTabsInfoForWorkspace(string(ws.ID()))
	if len(tabs) == 0 && len(ws.OpenTabs) == 0 {
		// Keep the current focus instead of forcing a dashboard/center jump.
		return nil, false
	}
	return a.focusPane(messages.PaneCenter), true
}

// watchActivatedWorkspace moves the file watch to the newly active workspace.
// The watcher follows the single active workspace: without releasing the
// previous root, switching leaks an OS watch descriptor per distinct workspace
// until the watch limit is hit and git-status watching is disabled app-wide.
// Unwatch is idempotent.
func (a *App) watchActivatedWorkspace(previousRoot, root string) tea.Cmd {
	if a.fileWatcher == nil {
		return nil
	}
	if previousRoot != "" && previousRoot != root {
		a.fileWatcher.Unwatch(previousRoot)
	}
	return a.watchWorkspaceRoot(root)
}

// watchWorkspaceRoot starts watching root, warning the user once if the OS
// watch limit is reached. The caller guarantees a.fileWatcher is set.
func (a *App) watchWorkspaceRoot(root string) tea.Cmd {
	err := a.fileWatcher.Watch(root)
	if err == nil {
		return nil
	}
	logging.Warn("File watcher error: %v", err)
	if !errors.Is(err, git.ErrWatchLimit) || a.fileWatcherErr != nil {
		return nil
	}
	a.fileWatcherErr = err
	if a.toast == nil {
		return nil
	}
	return a.toast.ShowWarning("File watching disabled (watch limit reached); git status may be stale")
}
