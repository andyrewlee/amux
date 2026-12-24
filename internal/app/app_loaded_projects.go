package app

import (
	"slices"

	"github.com/andyrewlee/amux/internal/app/workspacesvc"
	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/ui/dashboard"
)

// This file edits the loaded project snapshot (a.projects) between reloads.
// Every edit builds fresh slices: the dashboard and in-flight commands hold
// pointers into the old backing arrays.

// filterDeletedWorkspacesFromProjectLoad drops live rows that a lifecycle
// mutation or tombstone says are out of date. A dropped row that belongs on
// the shelf moves there instead of vanishing — see belongsOnShelf.
func (a *App) filterDeletedWorkspacesFromProjectLoad(projects []data.Project, loadToken projectsLoadToken) []data.Project {
	for i := range projects {
		project := &projects[i]
		filtered := make([]data.Workspace, 0, len(project.Workspaces))
		for j := range project.Workspaces {
			ws := project.Workspaces[j]
			if a.lifecycle.shouldFilterDeletedWorkspace(string(ws.ID()), ws.Root, loadToken) {
				if a.belongsOnShelf(&ws) {
					addToShelf(project, ws)
				}
				continue
			}
			filtered = append(filtered, ws)
		}
		project.Workspaces = filtered
	}
	return projects
}

// belongsOnShelf reports whether a workspace that a stale load still lists as
// live is really shelved: it is being shelved now, or the current snapshot
// already has it on the shelf (just shelved, or mid-restore). Without this the
// workspace has no dashboard row until a fresh reload, and the cursor falls
// onto the project row above it.
func (a *App) belongsOnShelf(ws *data.Workspace) bool {
	if a.dashboard != nil && a.dashboard.WorkspaceBusyWith(ws.Root, dashboard.WorkspaceOpShelve) {
		return true
	}
	return slices.ContainsFunc(a.projects, func(p data.Project) bool {
		return shelfHolds(&p, ws.Root)
	})
}

func shelfHolds(project *data.Project, root string) bool {
	return slices.ContainsFunc(project.ShelvedWorkspaces, func(ws data.Workspace) bool {
		return ws.Root == root
	})
}

// addToShelf puts ws on the project's shelf unless it is already there.
func addToShelf(project *data.Project, ws data.Workspace) {
	if shelfHolds(project, ws.Root) {
		return
	}
	ws.Archived = true
	ws.Shelved = true
	project.ShelvedWorkspaces = append(slices.Clip(project.ShelvedWorkspaces), ws)
}

func projectLoadWorkspaceIdentities(projects []data.Project) map[string]bool {
	identities := make(map[string]bool)
	for i := range projects {
		for j := range projects[i].Workspaces {
			ws := projects[i].Workspaces[j]
			if id := string(ws.ID()); id != "" {
				identities[id] = true
			}
			if ws.Root != "" {
				identities[ws.Root] = true
			}
		}
	}
	return identities
}

// loadedWorkspaceMatcher matches loaded records of ws. stampedIDs is the
// pre-removal identity set the lifecycle stamped onto the message — ws.ID()
// drifts across worktree removal, so matching against the stamped set (with
// the candidate's computed alias as a second form) catches a loaded record
// still keyed under a legacy alias; WorkspaceIDsOrComputed falls back to the
// recomputed dual-form set for callers with no stamp.
func loadedWorkspaceMatcher(ws *data.Workspace, stampedIDs []string) func(data.Workspace) bool {
	ids := workspacesvc.WorkspaceIDsOrComputed(ws, stampedIDs)
	return func(candidate data.Workspace) bool {
		return candidate.Root == ws.Root ||
			slices.Contains(ids, string(candidate.ID())) ||
			slices.Contains(ids, string(candidate.ComputedID()))
	}
}

// removeWorkspaceFromLoadedProjects drops a deleted workspace's rows, live and
// shelved, ahead of the reload that confirms it.
func (a *App) removeWorkspaceFromLoadedProjects(ws *data.Workspace, stampedIDs []string) {
	if ws == nil {
		return
	}
	matches := loadedWorkspaceMatcher(ws, stampedIDs)
	for i := range a.projects {
		project := &a.projects[i]
		project.Workspaces = slices.DeleteFunc(slices.Clone(project.Workspaces), matches)
		project.ShelvedWorkspaces = slices.DeleteFunc(slices.Clone(project.ShelvedWorkspaces), matches)
	}
}

// shelveInLoadedProjects moves a shelved workspace's live row to the shelf
// ahead of the reload that confirms it, so it never lacks a row.
func (a *App) shelveInLoadedProjects(ws *data.Workspace, stampedIDs []string) {
	if ws == nil {
		return
	}
	matches := loadedWorkspaceMatcher(ws, stampedIDs)
	for i := range a.projects {
		project := &a.projects[i]
		idx := slices.IndexFunc(project.Workspaces, matches)
		if idx == -1 {
			continue
		}
		addToShelf(project, project.Workspaces[idx])
		project.Workspaces = slices.DeleteFunc(slices.Clone(project.Workspaces), matches)
	}
}
