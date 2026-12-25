package app

import (
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/app/bulkops"
	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/messages"
)

// A project rename moves the project's worktrees and rebinds their records, so
// it must not overlap a create, restore, shelve or delete in that project: each
// of those works from paths captured when it was dispatched. Whichever starts
// first wins and the other is refused with a toast.

// projectRenameFailedMsg reports a rename that produced no ProjectRenamed,
// panics included. It names the project so the handler can release the rename's
// mark; a bare messages.Error could not.
type projectRenameFailedMsg struct {
	path string
	err  messages.Error
}

// renameProject renames a registered project; the service moves managed
// worktrees into the new container and rebinds records in place. Dispatch-time
// side effects wait for the confirmed ProjectRenamed result.
func (a *App) renameProject(project *data.Project, newName string) tea.Cmd {
	if project == nil {
		return func() tea.Msg {
			return messages.Error{Err: errors.New("missing project"), Context: errorContext(errorServiceWorkspace, "renaming project")}
		}
	}
	if a.workspaceService == nil {
		return nil
	}
	if a.projectRenameInFlight(project) {
		return a.toast.ShowWarning(project.Name + " is already being renamed")
	}
	if a.projectOperationInFlight(project) {
		return a.toast.ShowWarning("Cannot rename " + project.Name + " while one of its workspaces is being created or changed; try again when that finishes")
	}
	path := project.Path
	a.lifecycle.markProjectRenaming(path)
	rename := a.workspaceService.RenameProject(project, newName)
	return panicAsMsg(func() tea.Msg {
		switch result := rename().(type) {
		case messages.ProjectRenamed:
			return result
		case messages.Error:
			return projectRenameFailedMsg{path: path, err: result}
		default:
			return projectRenameFailedMsg{path: path, err: messages.Error{
				Err:     fmt.Errorf("unexpected rename result %T", result),
				Context: errorContext(errorServiceWorkspace, "renaming project"),
			}}
		}
	}, func(err error) tea.Msg {
		return projectRenameFailedMsg{path: path, err: messages.Error{
			Err:     err,
			Context: errorContext(errorServiceWorkspace, "renaming project"),
			Logged:  true,
		}}
	})
}

// handleProjectRenameFailed releases the rename's mark and surfaces the error.
func (a *App) handleProjectRenameFailed(msg projectRenameFailedMsg) tea.Cmd {
	a.lifecycle.clearProjectRenaming(msg.path)
	return a.handleErrorMessage(msg.err)
}

// projectRenameInFlight reports whether a rename of project is running.
func (a *App) projectRenameInFlight(project *data.Project) bool {
	return project != nil && a.lifecycle.isProjectRenaming(project.Path)
}

// refuseDuringProjectRename returns the toast that answers a workspace
// operation requested while its project's rename runs, or nil when the
// operation may proceed.
func (a *App) refuseDuringProjectRename(project *data.Project) tea.Cmd {
	if !a.projectRenameInFlight(project) {
		return nil
	}
	return a.toast.ShowWarning(project.Name + " is being renamed; try again when that finishes")
}

// skipDuringProjectRename is refuseDuringProjectRename for a bulk batch, whose
// driver would take the toast for an accepted operation and wait on it for
// ever. The batch summary counts the skipped workspace as failed.
func (a *App) skipDuringProjectRename(project *data.Project) bool {
	if !a.projectRenameInFlight(project) {
		return false
	}
	logging.Warn("bulk operation skipped a workspace: project %s is being renamed", project.Path)
	return true
}

// projectOperationInFlight reports whether any workspace of project is being
// created or mutated, or belongs to a bulk batch that is still draining. The
// whole batch counts until it ends: its queued members hold no mark yet.
func (a *App) projectOperationInFlight(project *data.Project) bool {
	if a.lifecycle.repoOperationInFlight(project.Path) {
		return true
	}
	if !a.bulk.Active() {
		return false
	}
	for _, target := range a.bulkTargets {
		if target.Project != nil && data.SamePath(target.Project.Path, project.Path) {
			return true
		}
	}
	return false
}

// startBulk starts a batch and records its targets for
// projectOperationInFlight. A batch the driver is about to reject must not
// replace the running one's record.
func (a *App) startBulk(kind bulkops.Kind, targets []bulkops.Target) tea.Cmd {
	if !a.bulk.Active() {
		a.bulkTargets = targets
	}
	return a.bulk.Start(kind, targets)
}

// handleProjectRenamed applies the confirmed-rename side effects: a success
// toast whose detail reflects the migration outcome, and a reload so rows,
// containers, and pane tags pick up the new name. A rename with skipped or
// failed worktrees still succeeded — the toast says exactly what remains.
func (a *App) handleProjectRenamed(msg messages.ProjectRenamed) []tea.Cmd {
	a.lifecycle.clearProjectRenaming(msg.Path)
	toast := fmt.Sprintf("Renamed %s to %s", msg.OldName, msg.NewName)
	switch {
	case msg.Err != nil:
		// Err is set for per-worktree failures (Failed > 0) and for
		// whole-migration failures that carry no per-worktree counts —
		// container creation and discovery errors return Failed == 0 with
		// nothing moved. Keying on the error (not the count) is what keeps
		// those from masquerading as success; the counts tell the user what
		// remains to retry.
		toast = fmt.Sprintf("Renamed %s to %s; %d moved, %d skipped, %d failed: %v",
			msg.OldName, msg.NewName, msg.Moved, msg.Skipped, msg.Failed, msg.Err)
		// A migration failure leaves worktrees behind: the app's convention
		// for a failed user-initiated operation is the error toast (the
		// service logs this at logging.Error, the CLI exits 1) — a warning
		// understates the work that remains to be retried.
		cmds := []tea.Cmd{a.toast.ShowError(toast)}
		return append(cmds, a.loadProjects())
	case msg.Skipped > 0:
		toast = fmt.Sprintf("Renamed %s to %s; %d worktree(s) skipped (scripts running — close and retry)", msg.OldName, msg.NewName, msg.Skipped)
	}
	cmds := []tea.Cmd{a.toast.ShowSuccess(toast)}
	return append(cmds, a.loadProjects())
}
