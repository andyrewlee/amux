package app

import (
	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/ui/center"
	"github.com/andyrewlee/amux/internal/ui/common"
	"github.com/andyrewlee/amux/internal/ui/dashboard"
)

// The updateXMsg sub-dispatchers below carve App.update's message switch
// into themed groups so the central routing function stays under the complexity
// ratchet. Each returns true (and appends to cmds) when it handled the message;
// the message types are disjoint across dispatchers, so call order is irrelevant.
//
// Routing map — dispatcher → category → where its handlers live. Type names
// are deliberately NOT enumerated here: the switch bodies are the source of
// truth and hand-maintained lists drift (see MESSAGE_FLOW.md for the
// create/activate and delete sequences).
//
//	handlePreSwitchInput   dialog/file-picker/settings/toast/overlay input
//	                       → app_input_dialogs.go
//	updateUpgradeMsg       self-update lifecycle (check/trigger/complete)
//	                       → app_input_dialogs.go
//	updateTabMsg           center tab lifecycle, persistence debounce, and
//	                       input-verdict/bell results
//	                       → app_input_messages_center.go, app_persistence.go,
//	                         app_input_pty.go
//	updateTmuxMsg          tmux ticks, sync/discovery results, and background
//	                       GC/count results
//	                       → app_tmux*.go
//	updateWorkspaceLifecycleMsg  project/workspace lifecycle (load/create/
//	                       delete/rename/shelve/restore), git status, merge,
//	                       scripts, and file/state watcher events
//	                       → app_input_messages_workspace.go,
//	                         app_input_workspace*.go, app_workspace_*.go,
//	                         app_loaded_projects.go
//	updateDialogShowMsg    Show* dialog requests plus the async results
//	                       those dialogs and bespoke overlays consume
//	                       (status-ready, run-output, save results,
//	                       run-session enumeration)
//	                       → app_input_dialogs.go, app_input_messages_dialogs.go,
//	                         app_input_project_dialogs.go,
//	                         app_workspace_*.go, app_run_output*.go

// updateUpgradeMsg handles self-update / upgrade lifecycle messages.
func (a *App) updateUpgradeMsg(msg tea.Msg, cmds *[]tea.Cmd) bool {
	switch msg := msg.(type) {
	case messages.UpdateCheckComplete:
		appendCmd(cmds, a.handleUpdateCheckComplete(msg))
	case messages.TriggerUpgrade:
		appendCmd(cmds, a.handleTriggerUpgrade())
	case messages.UpgradeComplete:
		appendCmd(cmds, a.handleUpgradeComplete(msg))
	default:
		return false
	}
	return true
}

// updateTabMsg handles center tab lifecycle and tab-state persistence messages.
func (a *App) updateTabMsg(msg tea.Msg, cmds *[]tea.Cmd) bool {
	switch msg := msg.(type) {
	case messages.OpenDiff:
		appendCmd(cmds, a.handleOpenDiff(msg))
	case messages.CloseTab:
		*cmds = append(*cmds, a.center.CloseActiveTab())
	case messages.LaunchAgent:
		appendCmd(cmds, a.handleLaunchAgent(msg))
	case messages.TabCreated:
		appendCmd(cmds, a.handleTabCreated(msg))
		*cmds = append(*cmds, a.enforceAttachedAgentTabLimit()...)
		appendCmd(cmds, a.persistActiveWorkspaceTabs())
		// Eagerly rescan so a just-started agent's working indicator does not
		// wait up to one ticker interval (~5s) to appear.
		appendCmd(cmds, a.eagerScanTmuxActivity())
	case messages.TabClosed:
		logging.Info("Tab closed: %d", msg.Index)
		appendCmd(cmds, a.persistActiveWorkspaceTabs())
	case messages.TabDetached:
		logging.Info("Tab detached: %d", msg.Index)
		appendCmd(cmds, a.handleTabDetached(msg))
	case messages.TabReattached:
		*cmds = append(*cmds, a.enforceAttachedAgentTabLimit()...)
		*cmds = append(*cmds, a.persistWorkspaceTabs(msg.WorkspaceID))
		// Eagerly rescan so a reattached agent's working indicator does not
		// wait up to one ticker interval (~5s) to appear.
		appendCmd(cmds, a.eagerScanTmuxActivity())
	case messages.TabStateChanged:
		*cmds = append(*cmds, a.persistWorkspaceTabs(msg.WorkspaceID))
	case messages.TabSelectionChanged:
		*cmds = append(*cmds, a.persistWorkspaceTabs(msg.WorkspaceID))
	case persistDebounceMsg:
		*cmds = append(*cmds, a.handlePersistDebounce(msg))
	case persistSaveFailedMsg:
		*cmds = append(*cmds, a.handlePersistSaveFailed(msg))
	case center.TabInputFailed:
		*cmds = append(*cmds, a.handleTabInputFailed(msg)...)
	case center.TabInputRejected:
		// Admission rejection: warn only — the attachment stays healthy, so
		// no detach/persist side effect may hang off this message.
		logging.Warn("terminal input rejected for tab %s (gen %d): %s", msg.TabID, msg.Gen, msg.Reason)
		*cmds = append(*cmds, a.toast.ShowWarning("Dropped terminal input: "+msg.Reason))
	case center.TabBell:
		a.handleTabBell(msg)
	default:
		return false
	}
	return true
}

// updateTmuxMsg handles tmux activity/sync, orphan-GC, and background-tick
// messages.
func (a *App) updateTmuxMsg(msg tea.Msg, cmds *[]tea.Cmd) bool {
	switch msg := msg.(type) {
	case messages.CleanupTmuxSessions:
		appendCmd(cmds, a.cleanupAllTmuxSessions())
	case dashboard.SpinnerTickMsg:
		*cmds = append(*cmds, a.handleSpinnerTick(msg)...)
	case messages.GitStatusTick:
		*cmds = append(*cmds, a.handleGitStatusTick()...)
	case messages.OrphanGCTick:
		*cmds = append(*cmds, a.handleOrphanGCTick()...)
	case messages.PTYWatchdogTick:
		*cmds = append(*cmds, a.handlePTYWatchdogTick()...)
	case tmuxActivityTick:
		*cmds = append(*cmds, a.handleTmuxActivityTick(msg)...)
	case tmuxActivityScanRequest:
		appendCmd(cmds, a.handleTmuxActivityScanRequest(msg))
	case tmuxActivityResult:
		*cmds = append(*cmds, a.handleTmuxActivityResult(msg)...)
	case tmuxAvailableResult:
		*cmds = append(*cmds, a.handleTmuxAvailableResult(msg)...)
	case messages.TmuxSyncTick:
		*cmds = append(*cmds, a.handleTmuxSyncTick(msg)...)
	case tmuxTabsSyncResult:
		*cmds = append(*cmds, a.handleTmuxTabsSyncResult(msg)...)
	case tmuxTabsDiscoverResult:
		*cmds = append(*cmds, a.handleTmuxTabsDiscoverResult(msg)...)
	case tmuxSidebarDiscoverResult:
		*cmds = append(*cmds, a.handleTmuxSidebarDiscoverResult(msg)...)
	case orphanGCResult:
		a.handleOrphanGCResult(msg)
	case staleDetachedAgentGCResult:
		a.handleStaleDetachedAgentGCResult(msg)
	case sessionCountResult:
		a.handleSessionCountResult(msg)
	default:
		return false
	}
	return true
}

// updateWorkspaceLifecycleMsg handles project/workspace load, create, delete, and
// watcher messages.
func (a *App) updateWorkspaceLifecycleMsg(msg tea.Msg, cmds *[]tea.Cmd) bool {
	switch msg := msg.(type) {
	case messages.ProjectsLoaded:
		*cmds = append(*cmds, a.handleProjectsLoaded(msg)...)
	case messages.WorkspaceActivated:
		*cmds = append(*cmds, a.handleWorkspaceActivated(msg)...)
	case messages.RefreshDashboard:
		*cmds = append(*cmds, a.loadProjects())
	case messages.RescanWorkspaces:
		*cmds = append(*cmds, a.rescanWorkspaces())
	case messages.WorkspaceCreatedWithWarning:
		*cmds = append(*cmds, a.handleWorkspaceCreatedWithWarning(msg)...)
	case messages.WorkspaceCreated:
		*cmds = append(*cmds, a.handleWorkspaceCreated(msg)...)
	case messages.WorkspaceSetupComplete:
		appendCmd(cmds, a.handleWorkspaceSetupComplete(msg))
	case messages.WorkspaceCreateFailed:
		appendCmd(cmds, a.handleWorkspaceCreateFailed(msg))
	case messages.GitStatusRequest:
		appendCmd(cmds, a.requestGitStatusFull(msg.Root))
	case messages.GitStatusResult:
		appendCmd(cmds, a.handleGitStatusResult(msg))
		if msg.Tracked {
			appendCmd(cmds, a.gitStatusFollowUp(msg.Root))
		}
	case messages.GitStatusBatchResult:
		appendCmd(cmds, a.handleGitStatusBatchResult(msg))
	case messages.CreateWorkspace:
		*cmds = append(*cmds, a.handleCreateWorkspace(msg)...)
	case messages.DeleteWorkspace:
		*cmds = append(*cmds, a.handleDeleteWorkspace(msg)...)
	case messages.RenameWorkspace:
		*cmds = append(*cmds, a.handleRenameWorkspace(msg)...)
	case messages.AddProject:
		*cmds = append(*cmds, a.addProject(msg.Path))
	case messages.RemoveProject:
		*cmds = append(*cmds, a.removeProject(msg.Project))
	case messages.RenameProject:
		*cmds = append(*cmds, a.renameProject(msg.Project, msg.NewName))
	case messages.WorkspaceDeleted:
		*cmds = append(*cmds, a.handleWorkspaceDeleted(msg)...)
	case messages.ProjectRemoved:
		*cmds = append(*cmds, a.handleProjectRemoved(msg)...)
	case messages.ProjectRenamed:
		*cmds = append(*cmds, a.handleProjectRenamed(msg)...)
	case projectRenameFailedMsg:
		appendCmd(cmds, a.handleProjectRenameFailed(msg))
	case messages.WorkspaceDeleteFailed:
		appendCmd(cmds, a.handleWorkspaceDeleteFailed(msg))
	case messages.ShelveWorkspace:
		*cmds = append(*cmds, a.handleShelveWorkspace(msg)...)
	case messages.WorkspaceShelved:
		*cmds = append(*cmds, a.handleWorkspaceShelved(msg)...)
	case messages.WorkspaceShelveFailed:
		appendCmd(cmds, a.handleWorkspaceShelveFailed(msg))
	case messages.RestoreWorkspace:
		*cmds = append(*cmds, a.handleRestoreWorkspace(msg)...)
	case messages.WorkspaceRestored:
		*cmds = append(*cmds, a.handleWorkspaceRestored(msg)...)
	case messages.WorkspaceRestoreFailed:
		appendCmd(cmds, a.handleWorkspaceRestoreFailed(msg))
	case messages.WorkspaceRestoreSkipped:
		*cmds = append(*cmds, a.handleWorkspaceRestoreSkipped(msg)...)
	case messages.WorkspaceCommitted:
		appendCmd(cmds, a.handleWorkspaceCommitted(msg))
	case messages.MergeWorkspace:
		appendCmd(cmds, a.handleMergeWorkspace(msg))
	case messages.MergeWorkspaceRefused:
		appendCmd(cmds, a.handleMergeWorkspaceRefused(msg))
	case messages.WorkspaceMerged:
		appendCmd(cmds, a.handleWorkspaceMerged(msg))
	case messages.WorkspaceMergeAborted:
		appendCmd(cmds, a.handleWorkspaceMergeAborted(msg))
	case messages.ToggleWorkspaceScript:
		appendCmd(cmds, a.handleToggleWorkspaceScript(msg))
	case messages.RerunWorkspaceScript:
		appendCmd(cmds, a.handleRerunWorkspaceScript(msg))
	case messages.WorkspaceScriptStateChanged:
		appendCmd(cmds, a.handleWorkspaceScriptStateChanged(msg))
	case messages.WorkspaceOnDoneResult:
		appendCmd(cmds, a.handleWorkspaceOnDoneResult(msg))
	case messages.FileWatcherEvent:
		*cmds = append(*cmds, a.handleFileWatcherEvent(msg)...)
	case messages.StateWatcherEvent:
		*cmds = append(*cmds, a.handleStateWatcherEvent(msg)...)
	default:
		return false
	}
	return true
}

// updateDialogShowMsg handles dialog/palette/settings show messages.
func (a *App) updateDialogShowMsg(msg tea.Msg, cmds *[]tea.Cmd) bool {
	switch msg := msg.(type) {
	case messages.ShowWelcome:
		a.goHome()
	case messages.ShowCommandsPalette:
		appendCmd(cmds, a.openCommandsPalette())
	case messages.ShowQuitDialog:
		a.showQuitDialog()
	case messages.ShowAddProjectDialog:
		appendCmd(cmds, a.handleShowAddProjectDialog())
	case messages.ShowCreateWorkspaceDialog:
		a.handleShowCreateWorkspaceDialog(msg)
	case messages.ShowDeleteWorkspaceDialog:
		a.handleShowDeleteWorkspaceDialog(msg)
	case messages.ShowRenameWorkspaceDialog:
		a.handleShowRenameWorkspaceDialog(msg)
	case messages.ShowRenameProjectDialog:
		a.handleShowRenameProjectDialog(msg)
	case messages.ShowWorkspaceEnvDialog:
		a.handleShowWorkspaceEnvDialog(msg)
	case messages.ShowProjectEnvDialog:
		appendCmd(cmds, a.handleShowProjectEnvDialog(msg))
	case messages.ShowShelveWorkspaceDialog:
		a.handleShowShelveWorkspaceDialog(msg)
	case messages.ShowBulkShelveWorkspaceDialog:
		a.handleShowBulkShelveWorkspaceDialog(msg)
	case messages.ShowBulkRestoreWorkspaceDialog:
		a.handleShowBulkRestoreWorkspaceDialog(msg)
	case messages.ShowBulkPurgeWorkspaceDialog:
		a.handleShowBulkPurgeWorkspaceDialog(msg)
	case messages.ShowBulkDeleteWorkspaceDialog:
		a.handleShowBulkDeleteWorkspaceDialog(msg)
	case messages.ShowWorkspaceScriptsDialog:
		a.handleShowWorkspaceScriptsDialog(msg)
	case messages.ShowRunScriptOutput:
		appendCmd(cmds, a.handleShowRunScriptOutput(msg))
	case messages.ShowScriptOutput:
		appendCmd(cmds, a.handleShowScriptOutput(msg))
	case messages.ShowWorkspaceStatus:
		appendCmd(cmds, a.handleShowWorkspaceStatus(msg))
	case messages.ShowEventLog:
		appendCmd(cmds, a.handleShowEventLog())
	case lifecycleScriptExitedMsg:
		appendCmd(cmds, a.handleLifecycleScriptExited(msg))
	case messages.RunScriptStatusResult:
		appendCmd(cmds, a.handleRunScriptStatusResult(msg))
	case messages.ShowCommitWorkspaceDialog:
		a.handleShowCommitWorkspaceDialog(msg)
	case messages.ShowMergeWorkspaceDialog:
		a.handleShowMergeWorkspaceDialog(msg)
	case messages.ShowTrustScriptsDialog:
		a.handleShowTrustScriptsDialog(msg)
	case messages.ShowRemoveProjectDialog:
		a.handleShowRemoveProjectDialog(msg)
	case messages.ShowSelectAssistantDialog:
		a.handleShowSelectAssistantDialog()
	case messages.ShowLaunchTaskDialog:
		a.handleShowLaunchTaskDialog()
	case messages.ShowSettingsDialog:
		a.handleShowSettingsDialog()
	case messages.ShowCleanupTmuxDialog:
		a.handleShowCleanupTmuxDialog()
	case common.ThemePreview:
		appendCmd(cmds, a.handleThemePreview(msg))
	case common.SettingsResult:
		appendCmd(cmds, a.handleSettingsResult(msg))
	case common.EnvDialogResult:
		// The two env editors share the widget; the scope stamped on the
		// result (not which overlay pointer is live) routes it.
		if msg.Scope == common.EnvScopeProject {
			appendCmd(cmds, a.handleProjectEnvDialogResult(msg))
			return true
		}
		appendCmd(cmds, a.handleEnvDialogResult(msg))
	case common.ScriptsDialogResult:
		appendCmd(cmds, a.handleScriptsDialogResult(msg))
	case common.OutputDialogResult:
		a.closeRunOutputDialog()
	case runSessionsEnumeratedMsg:
		appendCmd(cmds, a.handleRunSessionsEnumerated(msg))
	case runOutputOpenedMsg:
		appendCmd(cmds, a.handleRunOutputOpened(msg))
	case workspaceStatusReadyMsg:
		appendCmd(cmds, a.handleWorkspaceStatusReady(msg))
	case reservationReleaseResultMsg:
		appendCmd(cmds, a.handleReservationReleaseResult(msg))
	case untrustResultMsg:
		appendCmd(cmds, a.handleUntrustResult(msg))
	case runAttachTargetMsg:
		appendCmd(cmds, a.handleRunAttachTarget(msg))
	case runOutputTickMsg:
		appendCmd(cmds, a.handleRunOutputTick(msg))
	case runOutputRefreshedMsg:
		appendCmd(cmds, a.handleRunOutputRefreshed(msg))
	case renameWorkspaceResultMsg:
		appendCmd(cmds, a.handleRenameWorkspaceResult(msg))
	case workspaceScriptsSavedMsg:
		appendCmd(cmds, a.handleWorkspaceScriptsSaved(msg))
	case workspaceEnvSavedMsg:
		appendCmd(cmds, a.handleWorkspaceEnvSaved(msg))
	case projectEnvReadyMsg:
		a.handleProjectEnvReady(msg)
	case projectEnvSavedMsg:
		appendCmd(cmds, a.handleProjectEnvSaved(msg))
	default:
		return false
	}
	return true
}

// appendCmd appends cmd unless it is nil.
func appendCmd(cmds *[]tea.Cmd, cmd tea.Cmd) {
	if cmd != nil {
		*cmds = append(*cmds, cmd)
	}
}
