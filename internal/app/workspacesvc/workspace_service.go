package workspacesvc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/validation"
)

// AddProject adds a new project to the registry.
func (s *Service) AddProject(path string) tea.Cmd {
	return func() tea.Msg {
		logging.Info("Adding project: %s", path)

		// Expand path
		if strings.HasPrefix(path, "~") {
			home, err := os.UserHomeDir()
			if err == nil {
				switch {
				case path == "~":
					path = home
				case strings.HasPrefix(path, "~/") || strings.HasPrefix(path, "~\\"):
					path = filepath.Join(home, path[2:])
				}
				logging.Debug("Expanded project path to: %s", path)
			}
		}

		// Validate path exists and has .git
		if err := validation.ValidateProjectPath(path); err != nil {
			logging.Warn("Path is not a git repository: %s", path)
			return messages.Error{
				Err:     err,
				Context: workspaceErrContext("adding project"),
			}
		}

		// Verify it's a real git repo (not just a .git directory)
		isRepo, err := probeGitRepository(path)
		if err != nil {
			logging.Error("Could not check whether %s is a git repository: %v", path, err)
			return messages.Error{
				Err:     fmt.Errorf("could not check whether %s is a git repository: %w", path, err),
				Context: workspaceErrContext("adding project"),
			}
		}
		if !isRepo {
			logging.Warn("Path failed git repository validation: %s", path)
			return messages.Error{
				Err: &validation.ValidationError{
					Field:   "path",
					Message: "path is not a git repository",
				},
				Context: workspaceErrContext("adding project"),
			}
		}

		if s == nil || s.registry == nil {
			return messages.Error{Err: errors.New("registry unavailable"), Context: workspaceErrContext("adding project")}
		}

		// Add to registry
		if err := s.registry.AddProject(path); err != nil {
			logging.Error("Failed to add project to registry: %v", err)
			return messages.Error{Err: err, Context: workspaceErrContext("adding project")}
		}
		// Restore managed worktrees automatically when a previously removed
		// project is re-added; removing it left those files on disk.
		s.importManagedWorkspaces(s.projectForPath(path))

		logging.Info("Project added successfully: %s", path)
		return messages.RefreshDashboard{}
	}
}

// CreateWorkspace creates a new workspace.
func (s *Service) CreateWorkspace(project *data.Project, name, base string, assistant ...string) tea.Cmd {
	return func() (msg tea.Msg) {
		var ws *data.Workspace
		defer func() {
			if r := recover(); r != nil {
				logging.Error("panic in createWorkspace: %v\n%s", r, debug.Stack())
				msg = messages.WorkspaceCreateFailed{
					Workspace: ws,
					Err:       fmt.Errorf("create workspace panicked: %v", r),
				}
			}
		}()

		if project == nil {
			return messages.WorkspaceCreateFailed{
				Err: errors.New("missing project or workspace name"),
			}
		}
		name = strings.TrimSpace(name)
		if name == "" {
			return messages.WorkspaceCreateFailed{
				Err: errors.New("missing project or workspace name"),
			}
		}
		ws = s.PendingWorkspace(project, name, base)
		if ws == nil {
			return messages.WorkspaceCreateFailed{
				Err: errors.New("missing project or workspace name"),
			}
		}
		name = ws.Name

		if err := validation.ValidateWorkspaceName(name); err != nil {
			return messages.WorkspaceCreateFailed{
				Workspace: ws,
				Err:       err,
			}
		}

		workspacePath := ws.Root
		branch := name
		selectedAssistant := strings.TrimSpace(ws.Assistant)
		if len(assistant) > 0 {
			selectedAssistant = strings.TrimSpace(assistant[0])
		}
		if selectedAssistant == "" {
			return messages.WorkspaceCreateFailed{
				Workspace: ws,
				Err:       errors.New("assistant is required"),
			}
		}
		if err := validation.ValidateAssistant(selectedAssistant); err != nil {
			return messages.WorkspaceCreateFailed{
				Workspace: ws,
				Err:       err,
			}
		}
		ws.Assistant = selectedAssistant

		if !isManagedWorkspaceChildPathForProject(s.workspacesRoot, project, workspacePath) {
			return messages.WorkspaceCreateFailed{
				Workspace: ws,
				Err:       fmt.Errorf("workspace path %s is outside managed project root", workspacePath),
			}
		}

		branchCreated, err := s.createWorkspaceLocked(project.Path, ws, branch, base)
		if err != nil {
			return messages.WorkspaceCreateFailed{
				Workspace: ws,
				Err:       err,
			}
		}

		// Wait for .git file to exist (race condition from workspace creation)
		gitPath := filepath.Join(workspacePath, ".git")
		if err := waitForGitPath(gitPath, s.gitPathWaitTimeout); err != nil {
			s.rollbackWorkspaceCreation(project, project.Path, workspacePath, branch, branchCreated)
			return messages.WorkspaceCreateFailed{
				Workspace: ws,
				Err:       err,
			}
		}

		// Save unified workspace
		if s.store != nil {
			if err := s.store.Save(ws); err != nil {
				s.rollbackWorkspaceCreation(project, project.Path, workspacePath, branch, branchCreated)
				return messages.WorkspaceCreateFailed{
					Workspace: ws,
					Err:       err,
				}
			}
		}

		// Return immediately for async setup
		return messages.WorkspaceCreated{Workspace: ws}
	}
}

// createWorkspaceLocked runs the git create under the per-repo lock and
// reports whether that call created the branch (vs attaching to a
// pre-existing one) — the ownership provenance rollback needs.
//
// The shelf check comes first, before any git command, and shares the lock
// with the create so a shelve finishing in between cannot slip past it. The
// base is resolved after it, and stamped onto ws, because resolving runs git.
func (s *Service) createWorkspaceLocked(repoPath string, ws *data.Workspace, branch, base string) (bool, error) {
	unlock := s.lockRepoGit(repoPath)
	defer unlock()

	if err := s.refuseShelvedCollision(repoPath, ws); err != nil {
		return false, err
	}
	ws.Base = ResolveBase(repoPath, base)
	if err := validation.ValidateBaseRef(ws.Base); err != nil {
		return false, err
	}
	return s.gitOps.CreateWorkspace(repoPath, ws.Root, branch, ws.Base)
}

// refuseShelvedCollision rejects a create whose root belongs to a shelved
// workspace. The new workspace would attach to the shelf's kept branch and its
// first Save would replace the shelved record, so the shelf would be lost
// without anyone deleting it. Roots are compared across their symlink aliases:
// a shelved root is missing on disk, so the stored spelling (possibly the one
// git resolved) and the freshly built one cannot be normalized to match.
// Accidental archives and other leftovers are not shelves; creating over them
// still works.
func (s *Service) refuseShelvedCollision(repoPath string, ws *data.Workspace) error {
	shelved, err := s.listShelvedWorkspaces(nil, repoPath)
	if err != nil {
		return fmt.Errorf("could not check whether %q belongs to a shelved workspace: %w", ws.Name, err)
	}
	roots := workspacePathAliases(ws.Root)
	for i := range shelved {
		for _, alias := range workspacePathAliases(shelved[i].Root) {
			if !slices.Contains(roots, alias) {
				continue
			}
			if shelved[i].Name != ws.Name {
				// A rename changes only the label, so the shelf row the user
				// has to find may carry another name.
				return fmt.Errorf("the name %q belongs to a shelved workspace (now called %q); restore or delete it first", ws.Name, shelved[i].Name)
			}
			return fmt.Errorf("the name %q belongs to a shelved workspace; restore or delete it first", ws.Name)
		}
	}
	return nil
}

// DeleteWorkspace deletes a workspace.
func (s *Service) DeleteWorkspace(project *data.Project, ws *data.Workspace) tea.Cmd {
	// Defensive nil checks
	if project == nil || ws == nil {
		wsID := ""
		wsRoot := ""
		projectPath := ""
		if ws != nil {
			wsID = string(ws.ID())
			wsRoot = ws.Root
		}
		if project != nil {
			projectPath = project.Path
		}
		logging.Error(
			"workspace delete failed workspace_id=%s stage=validate_nil workspace_root=%s project_path=%s error=%v",
			wsID,
			wsRoot,
			projectPath,
			errors.New("missing project or workspace"),
		)
		return func() tea.Msg {
			return messages.WorkspaceDeleteFailed{
				Project:   project,
				Workspace: ws,
				Err:       errors.New("missing project or workspace"),
			}
		}
	}

	return func() tea.Msg {
		wsID := string(ws.ID())
		// Stamp the identity keys now, while the worktree still exists and
		// ws.ID() still equals the resolved form the UI keyed its state under —
		// recomputing post-removal yields the unresolved form and misses them.
		stampedIDs := WorkspaceIDStrings(ws)
		logging.Info(
			"workspace delete start workspace_id=%s workspace_name=%s workspace_root=%s project_path=%s branch=%s",
			wsID,
			ws.Name,
			ws.Root,
			project.Path,
			ws.Branch,
		)
		fail := func(stage string, err error) tea.Msg {
			logging.Error(
				"workspace delete failed workspace_id=%s stage=%s workspace_name=%s workspace_root=%s project_path=%s error=%v",
				wsID,
				stage,
				ws.Name,
				ws.Root,
				project.Path,
				err,
			)
			return messages.WorkspaceDeleteFailed{
				Project:      project,
				Workspace:    ws,
				Err:          err,
				WorkspaceIDs: stampedIDs,
			}
		}

		projectPath, failMsg := s.validateWorkspaceDeleteInputs(project, ws, fail)
		if failMsg != nil {
			return failMsg
		}

		// Teardown gate: seize lifecycle admission, drain every local lifecycle
		// process (in-flight setup, detached on-done hooks) and stop the run
		// script BEFORE anything is removed — the tree must not go away while a
		// child is still writing it. The gate rejects new starts until Finish.
		guard, err := s.beginWorkspaceTeardown(ws)
		if err != nil {
			return fail("stop_scripts", err)
		}
		removed := false
		defer func() { guard.Finish(removed) }()

		// The archive script is the workspace's teardown hook, so it runs here:
		// after the run script has been stopped (nothing is still writing) and
		// while the worktree it operates on still exists. It is deliberately
		// best-effort — a repo whose archive script is broken, or one the user has
		// not trusted, must not make its workspaces undeletable.
		//
		// Delivery is at-least-once by construction. The script has to run before
		// the worktree is removed, but removal can still fail afterwards, and the
		// retried delete runs it again. There is no earlier point that is both
		// after "this delete will definitely proceed" and before "the directory
		// the script needs is gone", so archive scripts should be written to
		// tolerate a repeat rather than assume exactly-once.
		archiveWarning := s.runArchiveScriptForDelete(ws, guard)

		// Validation passed, so this delete will proceed. Write a durable tombstone
		// FIRST so that if the process quits/crashes between here and the metadata
		// removal, startup recovery can finish the delete rather than surfacing a
		// dir-less ghost workspace. store.Delete removes the whole metadata dir,
		// clearing the tombstone on success.
		if err := s.markWorkspaceDeleteTombstones(ws); err != nil {
			return fail("mark_deleting", err)
		}

		if failMsg := s.removeWorktreeAndBranchLocked(project, ws, projectPath, wsID, fail); failMsg != nil {
			return failMsg
		}
		removed = true
		warning := archiveWarning
		if s.store != nil {
			if err := s.deleteWorkspaceMetadata(ws); err != nil {
				// Worktree and branch are already gone; because loading is store-
				// first and shouldSurfaceWorkspace never stats the root, a surviving
				// metadata dir resurfaces the just-deleted workspace on the next load,
				// pointing at a missing worktree. Archive the surviving metadata as a
				// durable fallback, then return the deleted message so UI cleanup still
				// runs, with the metadata error attached for reporting.
				logging.Error("workspace delete metadata cleanup failed workspace_id=%s error=%v", wsID, err)
				if archiveErr := s.archiveDeletedWorkspaceMetadata(ws); archiveErr != nil {
					return fail("remove_metadata", errors.Join(err, archiveErr))
				}
				return messages.WorkspaceDeleted{
					Project:      project,
					Workspace:    ws,
					Err:          err,
					Warning:      warning,
					WorkspaceIDs: stampedIDs,
				}
			}
		}
		logging.Info(
			"workspace delete succeeded workspace_id=%s workspace_name=%s workspace_root=%s project_path=%s",
			wsID,
			ws.Name,
			ws.Root,
			project.Path,
		)

		return messages.WorkspaceDeleted{
			Project:      project,
			Workspace:    ws,
			Warning:      warning,
			WorkspaceIDs: stampedIDs,
		}
	}
}

func (s *Service) Save(workspace *data.Workspace) error {
	if s == nil || s.store == nil {
		return nil
	}
	return s.store.Save(workspace)
}
