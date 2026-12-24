package app

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/data"
)

// rebindActiveSelectionForLoad points the active workspace and project at
// their records in a freshly loaded snapshot.
func (a *App) rebindActiveSelectionForLoad(loadToken projectsLoadToken) []tea.Cmd {
	previous := a.activeWorkspace
	if previous == nil {
		if a.activeProject != nil {
			a.activeProject = a.findProjectByPath(a.activeProject.Path)
		}
		return nil
	}
	wsID := string(previous.ID())
	ws, project := a.findWorkspaceAndProjectByID(wsID)
	if ws == nil {
		ws, project = a.findWorkspaceAndProjectByCanonicalPaths(previous.Repo, previous.Root)
	}
	if ws == nil {
		if !a.lifecycle.isMutatingWorkspace(wsID, previous.Root) &&
			!a.lifecycle.shouldRetainCreatedWorkspace(wsID, previous.Root, loadToken) {
			a.goHome()
			a.activeProject = nil
		}
		return nil
	}

	idChanged := wsID != string(ws.ID())
	// Read before the rebind below moves the old ID's state to the new one.
	hadState := a.center != nil && a.center.HasWorkspaceState(wsID)
	var cmds []tea.Cmd
	if idChanged {
		cmds = append(cmds, a.rebindActiveWorkspaceID(previous, ws)...)
	} else if !data.SamePath(previous.Root, ws.Root) {
		// Same record (stable store key) but a different root: a project
		// rename migrated the worktree. The watch would otherwise stay
		// on the moved-away path and leak — nothing re-arms it on the
		// ID-stability path.
		cmds = append(cmds, a.rebindActiveWorkspaceWatch(previous.Root, ws.Root)...)
	}
	a.activeWorkspace = ws
	a.activeProject = project
	if a.center != nil {
		a.center.SetWorkspace(ws)
		stateCarriedOver := idChanged && hadState
		if !stateCarriedOver && a.shouldHydrateTabs(string(ws.ID())) {
			appendCmd(&cmds, a.center.AddTabsFromWorkspace(ws, ws.OpenTabs))
		}
	}
	if a.sidebar != nil {
		appendCmd(&cmds, a.sidebar.SetWorkspace(ws))
	}
	if a.sidebarTerminal != nil {
		a.sidebarTerminal.SetWorkspacePreview(ws)
	}
	return cmds
}

// rebindActiveWorkspaceID moves everything keyed by the active workspace's old
// ID — dirty marker, file watch, center and terminal tabs — to its new one.
func (a *App) rebindActiveWorkspaceID(previous, ws *data.Workspace) []tea.Cmd {
	a.migrateDirtyWorkspaceID(string(previous.ID()), string(ws.ID()))
	cmds := a.rebindActiveWorkspaceWatch(previous.Root, ws.Root)
	if a.center != nil {
		appendCmd(&cmds, a.center.RebindWorkspaceID(previous, ws))
	}
	if a.sidebarTerminal != nil {
		appendCmd(&cmds, a.sidebarTerminal.RebindWorkspaceID(previous, ws))
	}
	return cmds
}

// shouldHydrateTabs reports whether a reload may add the workspace's persisted
// tabs to the center pane. Known state with no tabs means the user closed them
// all, and unsaved (dirty) tab state is newer than what the reload read.
func (a *App) shouldHydrateTabs(wsID string) bool {
	if a.lifecycle.dirty[wsID] {
		return false
	}
	if !a.center.HasWorkspaceState(wsID) {
		return true
	}
	tabs, _ := a.center.GetTabsInfoForWorkspace(wsID)
	return len(tabs) > 0
}

func (a *App) rebindActiveWorkspaceWatch(previousRoot, currentRoot string) []tea.Cmd {
	var cmds []tea.Cmd
	oldRoot := strings.TrimSpace(previousRoot)
	newRoot := strings.TrimSpace(currentRoot)
	if oldRoot == "" || newRoot == "" || oldRoot == newRoot {
		return cmds
	}

	if a.fileWatcher != nil {
		a.fileWatcher.Unwatch(oldRoot)
		appendCmd(&cmds, a.watchWorkspaceRoot(newRoot))
	}

	if a.gitStatus != nil {
		a.gitStatus.Invalidate(oldRoot)
		a.gitStatus.Invalidate(newRoot)
	}
	if a.dashboard != nil {
		a.dashboard.InvalidateStatus(oldRoot)
		a.dashboard.InvalidateStatus(newRoot)
	}

	return cmds
}
