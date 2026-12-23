package workspacesvc

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/git"
	"github.com/andyrewlee/amux/internal/logging"
)

// validateWorkspaceDeleteInputs runs the pre-delete checks that reject a
// delete before any destructive step. It returns the normalized project path
// for the caller's later stages, or a fail message to return immediately.
func (s *Service) validateWorkspaceDeleteInputs(
	project *data.Project,
	ws *data.Workspace,
	fail func(string, error) tea.Msg,
) (string, tea.Msg) {
	if ws.IsPrimaryCheckout() {
		return "", fail("validate_primary_checkout", errors.New("cannot delete primary checkout"))
	}

	projectPath := data.NormalizePath(project.Path)
	if projectPath == "" {
		return "", fail("validate_project_path", errors.New("project path is empty"))
	}

	workspaceRepo := data.NormalizePath(ws.Repo)
	if workspaceRepo == "" {
		return "", fail("validate_workspace_repo", errors.New("workspace repo is empty"))
	}

	if projectPath != workspaceRepo {
		return "", fail(
			"validate_repo_match",
			fmt.Errorf("workspace repo %s does not match project path %s", ws.Repo, project.Path),
		)
	}

	if !isManagedWorkspaceChildPathForProject(s.workspacesRoot, project, ws.Root) {
		return "", fail("validate_managed_root", fmt.Errorf("workspace root %s is outside managed project root", ws.Root))
	}
	return projectPath, nil
}

func (s *Service) killWorkspaceSessionsForDelete(wsID string) error {
	if s != nil && s.killWorkspaceSessions != nil {
		return s.killWorkspaceSessions(wsID)
	}
	return nil
}

func workspacePathGone(path string) bool {
	_, err := os.Stat(path)
	return os.IsNotExist(err)
}

func (s *Service) archiveDeletedWorkspaceMetadata(ws *data.Workspace) error {
	if s == nil || s.store == nil || ws == nil {
		return nil
	}
	archivedAt := time.Now()
	// Field transaction when the record still exists — the delete failure
	// that brought us here can leave the dir partially removed, and only the
	// archive flags should change on whatever survived.
	err := s.store.Update(ws.MetadataID(), func(stored *data.Workspace) (bool, error) {
		stored.Archived = true
		stored.ArchivedAt = archivedAt
		return true, nil
	})
	if err == nil {
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("archive deleted workspace metadata: %w", err)
	}
	// The record is gone entirely: fall back to archiving the snapshot, the
	// pre-Update behavior, so the delete's error path still leaves a record
	// that reports what happened.
	archived := *ws
	archived.Archived = true
	archived.ArchivedAt = archivedAt
	if err := s.store.Save(&archived); err != nil {
		return fmt.Errorf("archive deleted workspace metadata: %w", err)
	}
	return nil
}

// removeWorktreeAndBranchLocked runs the git mutations (worktree remove + branch
// delete) under the per-repo lock so concurrent same-repo deletes do not contend
// on .git locks. It returns nil on full success, or a failure message when
// worktree removal, session cleanup, or branch deletion fails. A branch-delete
// failure is treated as an incomplete delete (not a silent warning) so the
// tombstone and metadata survive for finishInterruptedDelete to retry.
func (s *Service) removeWorktreeAndBranchLocked(
	project *data.Project, ws *data.Workspace, projectPath, wsID string,
	fail func(stage string, err error) tea.Msg,
) tea.Msg {
	unlock := s.lockRepoGit(projectPath)
	defer unlock()

	if err := s.gitOps.RemoveWorkspace(projectPath, ws.Root); err != nil {
		if failMsg := s.handleStaleRemoveError(project, ws, wsID, err, fail); failMsg != nil {
			return failMsg
		}
	}

	// The worktree removal has succeeded or an owned stale path was cleaned up.
	// Tear down any remaining workspace tmux sessions before metadata deletion,
	// but never kill sessions for a delete that failed and left the workspace.
	if err := s.killWorkspaceSessionsForDeletedWorkspace(ws); err != nil {
		return fail("stop_sessions", err)
	}

	if err := s.gitOps.DeleteBranch(projectPath, ws.Branch); err != nil && !git.IsBranchNotFoundError(err) {
		return fail("delete_branch", err)
	}
	return nil
}

// handleStaleRemoveError resolves a RemoveWorkspace error. It returns a non-nil
// failure message when the removal genuinely failed, or nil when an unregistered
// worktree path was reconciled by a managed stale-path cleanup.
func (s *Service) handleStaleRemoveError(
	project *data.Project, ws *data.Workspace, wsID string, err error,
	fail func(stage string, err error) tea.Msg,
) tea.Msg {
	if !git.IsUnregisteredWorkspacePathError(err) {
		if workspacePathGone(ws.Root) {
			return nil
		}
		return fail("remove_worktree", err)
	}
	if _, statErr := os.Stat(ws.Root); statErr != nil {
		if os.IsNotExist(statErr) {
			return nil
		}
		return fail("remove_worktree", errors.Join(err, statErr))
	}
	if !isManagedWorkspaceChildPathForProject(s.workspacesRoot, project, ws.Root) {
		return fail("remove_worktree", err)
	}
	if cleanupErr := cleanupStaleWorkspacePath(ws.Root); cleanupErr != nil {
		return fail("remove_worktree", errors.Join(err, cleanupErr))
	}
	logging.Error("workspace delete stale cleanup workspace_id=%s workspace_root=%s remove_error=%v", wsID, ws.Root, err)
	return nil
}
