package app

import "github.com/andyrewlee/amux/internal/data"

// workspaceLifecycleState's project-wide view: which repos have a workspace
// operation in flight, and which projects are being renamed.

// recordOperationRepoLocked notes the repo behind a phase mark. A workspace
// being created is not in the projects list yet, and one being mutated is
// filtered out of reloads, so the mark itself has to say which project it
// belongs to. Entries are never removed on settle: repoOperationInFlight reads
// them only through a live phase and drops the rest. Caller holds phaseMu.
func (w *workspaceLifecycleState) recordOperationRepoLocked(wsID, repo string) {
	if w.operationRepo == nil {
		w.operationRepo = make(map[string]string)
	}
	w.operationRepo[wsID] = data.NormalizePath(repo)
}

// recordCreatingRepo notes the repo of a create accepted by
// markCreatingWorkspace, which sees only an ID and a root.
func (w *workspaceLifecycleState) recordCreatingRepo(ws *data.Workspace) {
	w.phaseMu.Lock()
	defer w.phaseMu.Unlock()
	w.recordOperationRepoLocked(string(ws.ID()), ws.Repo)
}

// repoOperationInFlight reports whether any workspace of repo is creating or
// mutating.
func (w *workspaceLifecycleState) repoOperationInFlight(repo string) bool {
	repo = data.NormalizePath(repo)
	w.phaseMu.Lock()
	defer w.phaseMu.Unlock()
	busy := false
	for id, opRepo := range w.operationRepo {
		if w.phases[id] == lifecycleActive {
			delete(w.operationRepo, id)
			continue
		}
		busy = busy || opRepo == repo
	}
	return busy
}

// markProjectRenaming, clearProjectRenaming and isProjectRenaming track
// in-flight project renames by repo path. Update goroutine only.
func (w *workspaceLifecycleState) markProjectRenaming(repo string) {
	if w.renamingProjects == nil {
		w.renamingProjects = make(map[string]bool)
	}
	w.renamingProjects[data.NormalizePath(repo)] = true
}

func (w *workspaceLifecycleState) clearProjectRenaming(repo string) {
	delete(w.renamingProjects, data.NormalizePath(repo))
}

func (w *workspaceLifecycleState) isProjectRenaming(repo string) bool {
	return len(w.renamingProjects) > 0 && w.renamingProjects[data.NormalizePath(repo)]
}
