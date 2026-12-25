package app

import (
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/coalesce"
	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/git"
	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/ui/common"
)

// loadProjects loads all registered projects and their workspaces.
func (a *App) loadProjects() tea.Cmd {
	if a.workspaceService == nil {
		return nil
	}
	a.lifecycle.projectsLoadToken++
	return a.workspaceService.LoadProjects(int(a.lifecycle.projectsLoadToken))
}

// rescanWorkspaces discovers git worktrees and updates the workspace store.
func (a *App) rescanWorkspaces() tea.Cmd {
	if a.workspaceService == nil {
		return nil
	}
	return a.workspaceService.RescanWorkspaces()
}

// commitWorkspaceAsync stages and commits every change in ws.Root with message,
// off the UI goroutine, reporting the outcome as messages.WorkspaceCommitted.
// The commit runs on ws's own branch through the hardened git.CommitAll; it
// never merges, pushes, or checks out the base branch. commitAllFn is a seam so
// tests can assert the wiring without touching a real repo.
func (a *App) commitWorkspaceAsync(ws *data.Workspace, message string) tea.Cmd {
	if ws == nil {
		return nil
	}
	commit := a.commitAllFn
	if commit == nil {
		commit = git.CommitAll
	}
	ctx := a.ctx
	root := ws.Root
	return func() tea.Msg {
		return messages.WorkspaceCommitted{Workspace: ws, Err: commit(ctx, root, message)}
	}
}

// handleWorkspaceCommitted reports a commit-all outcome: on failure via
// ReportError; on success a toast plus a full git-status refresh so the sidebar
// diff/status view reflects the now-clean tree.
func (a *App) handleWorkspaceCommitted(msg messages.WorkspaceCommitted) tea.Cmd {
	if msg.Err != nil {
		return common.ReportError("committing workspace changes", msg.Err, "Commit failed: "+msg.Err.Error())
	}
	var cmds []tea.Cmd
	cmds = append(cmds, a.toast.ShowSuccess("Committed changes"))
	if msg.Workspace != nil {
		cmds = append(cmds, a.requestGitStatusFull(msg.Workspace.Root))
		// A commit moves HEAD, which changes how far ahead of base it is; refresh
		// the sidebar's ahead/behind badge so it doesn't show a stale count.
		if a.sidebar != nil {
			cmds = append(cmds, a.sidebar.RefreshAheadBehind())
		}
	}
	return common.SafeBatch(cmds...)
}

// gitStatusWant is the coalesced payload for a git-status refresh: whether
// any waiter wanted full line stats. Merged with boolean OR.
type gitStatusWant struct{ full bool }

func mergeGitStatusWant(a, b gitStatusWant) gitStatusWant {
	return gitStatusWant{full: a.full || b.full}
}

// enqueueGitStatus coalesces status refreshes per root through the formally
// verified internal/coalesce machine: while a refresh is in flight the
// request merges into the pending obligation instead of forking another git
// status. The result handler discharges the obligation into a single
// follow-up.
func (a *App) enqueueGitStatus(root string, full bool) tea.Cmd {
	if root == "" {
		return nil
	}
	entry := a.gitStatusDedupEntry(root)
	if start, want := entry.Admit(gitStatusWant{full: full}); start {
		return a.gitStatusCmd(root, want.full)
	}
	return nil
}

func (a *App) gitStatusDedupEntry(root string) *coalesce.Entry[gitStatusWant] {
	if a.gitStatusCoalesce == nil {
		a.gitStatusCoalesce = make(map[string]*coalesce.Entry[gitStatusWant])
	}
	entry := a.gitStatusCoalesce[root]
	if entry == nil {
		entry = coalesce.New(mergeGitStatusWant)
		a.gitStatusCoalesce[root] = entry
	}
	return entry
}

func (a *App) gitStatusCmd(root string, full bool) tea.Cmd {
	svc := a.gitStatus
	return func() tea.Msg {
		result := refreshGitStatus(svc, root, full)
		result.Tracked = true
		return result
	}
}

// refreshGitStatus runs one status refresh off-loop. A panic becomes an error
// result: every refresh must report its root, or the root's in-flight mark
// stays set forever and the status column freezes.
func refreshGitStatus(svc GitStatusService, root string, full bool) (result messages.GitStatusResult) {
	defer func() {
		if r := recover(); r != nil {
			logging.Error("panic refreshing git status for %s: %v\n%s", root, r, debug.Stack())
			result = messages.GitStatusResult{Root: root, Err: fmt.Errorf("git status panic: %v", r)}
		}
	}()
	if svc == nil {
		return messages.GitStatusResult{Root: root}
	}
	refresh := svc.RefreshFast
	if full {
		refresh = svc.Refresh
	}
	status, err := refresh(root)
	if err == nil {
		svc.UpdateCache(root, status)
	}
	return messages.GitStatusResult{Root: root, Status: status, Err: err}
}

// gitStatusFollowUp runs on the Update goroutine when a tracked result lands:
// it discharges the root's coalescer and, if requests coalesced meanwhile,
// emits exactly one follow-up refresh — full if any waiter asked for it.
func (a *App) gitStatusFollowUp(root string) tea.Cmd {
	want, owed := a.admitGitStatusFollowUp(root)
	if !owed {
		return nil
	}
	return a.gitStatusCmd(root, want.full)
}

// admitGitStatusFollowUp is gitStatusFollowUp without the command, so that a
// batch can gather its follow-ups into another batch. When it reports true the
// root is marked in flight again and the caller must refresh it.
func (a *App) admitGitStatusFollowUp(root string) (gitStatusWant, bool) {
	entry := a.gitStatusCoalesce[root]
	if entry == nil {
		return gitStatusWant{}, false
	}
	rerun, want := entry.Complete()
	if !rerun {
		return gitStatusWant{}, false
	}
	start, want := entry.Admit(want)
	return want, start
}

// requestGitStatus requests git status for a workspace using fast mode (skips line stats).
func (a *App) requestGitStatus(root string) tea.Cmd {
	return a.enqueueGitStatus(root, false)
}

// requestGitStatusBatch refreshes fast-mode status for every root in one Cmd
// and returns a single GitStatusBatchResult — the reload path's alternative to
// one goroutine + one message per workspace. Roots already being refreshed
// coalesce into pending follow-ups instead of joining this batch.
func (a *App) requestGitStatusBatch(roots []string) tea.Cmd {
	run := make([]gitStatusBatchItem, 0, len(roots))
	for _, root := range roots {
		if root == "" {
			continue
		}
		// Fast-mode batch admits: a root already refreshing coalesces into
		// its pending obligation rather than joining the batch.
		if start, want := a.gitStatusDedupEntry(root).Admit(gitStatusWant{full: false}); start {
			run = append(run, gitStatusBatchItem{root: root, want: want})
		}
	}
	return a.gitStatusBatchCmd(run)
}

// gitStatusBatchItem is one admitted root of a batch refresh.
type gitStatusBatchItem struct {
	root string
	want gitStatusWant
}

// gitStatusBatchWorkers bounds how many git subprocesses one batch runs at
// once: enough that a slow worktree does not hold up the rest, few enough that
// a reload with dozens of workspaces does not swamp the disk.
const gitStatusBatchWorkers = 4

// gitStatusBatchCmd refreshes already-admitted roots, the active workspace's
// first, and reports exactly one result per item so that
// handleGitStatusBatchResult can clear every in-flight mark.
func (a *App) gitStatusBatchCmd(items []gitStatusBatchItem) tea.Cmd {
	if len(items) == 0 {
		return nil
	}
	if a.activeWorkspace != nil {
		// Exact match only: this is ordering, not identity, and resolving
		// symlinks for every root would put disk I/O on the Update loop.
		active := slices.IndexFunc(items, func(item gitStatusBatchItem) bool {
			return item.root == a.activeWorkspace.Root
		})
		if active > 0 {
			first := items[active]
			copy(items[1:active+1], items[:active])
			items[0] = first
		}
	}
	svc := a.gitStatus
	return func() tea.Msg {
		results := make([]messages.GitStatusResult, len(items))
		var next atomic.Int64
		var workers sync.WaitGroup
		for range min(gitStatusBatchWorkers, len(items)) {
			workers.Go(func() {
				for {
					i := int(next.Add(1)) - 1
					if i >= len(items) {
						return
					}
					results[i] = refreshGitStatus(svc, items[i].root, items[i].want.full)
				}
			})
		}
		workers.Wait()
		return messages.GitStatusBatchResult{Results: results}
	}
}

// requestGitStatusFull requests git status with full line stats (for sidebar display).
func (a *App) requestGitStatusFull(root string) tea.Cmd {
	return a.enqueueGitStatus(root, true)
}

// requestGitStatusCached requests git status using cache if available.
// On cache miss, it falls back to full mode when fallbackToFull is true,
// otherwise fast mode. Cache hits intentionally bypass the dedup maps — they
// fork no subprocess, and their result must not clear a real refresh's
// in-flight mark.
func (a *App) requestGitStatusCached(root string, fallbackToFull bool) tea.Cmd {
	if a.gitStatus != nil {
		if cached := a.gitStatus.GetCached(root); cached != nil {
			return func() tea.Msg {
				return messages.GitStatusResult{Root: root, Status: cached}
			}
		}
	}
	if fallbackToFull {
		return a.requestGitStatusFull(root)
	}
	return a.requestGitStatus(root)
}

// addProject adds a new project to the registry.
func (a *App) addProject(path string) tea.Cmd {
	if a.workspaceService == nil {
		return nil
	}
	return a.workspaceService.AddProject(path)
}

// createWorkspace creates a new workspace.
func (a *App) createWorkspace(project *data.Project, name, base, assistant string) tea.Cmd {
	if a.workspaceService == nil {
		return nil
	}
	return a.workspaceService.CreateWorkspace(project, name, base, assistant)
}

// runSetupAsync runs setup scripts asynchronously and returns a WorkspaceSetupComplete message.
func (a *App) runSetupAsync(ws *data.Workspace) tea.Cmd {
	if a.workspaceService == nil {
		return nil
	}
	return a.workspaceService.RunSetupAsync(cloneForCmd(ws))
}

// trustRepoScriptsAndRunSetupAsync trusts the reviewed repo script config and retries setup.
func (a *App) trustRepoScriptsAndRunSetupAsync(ws *data.Workspace, expectedHash string) tea.Cmd {
	if a.workspaceService == nil {
		return nil
	}
	return a.workspaceService.TrustRepoScriptsAndRunSetupAsync(cloneForCmd(ws), expectedHash)
}

// deleteWorkspace deletes a workspace. The user is NOT navigated home here: that
// happens only once the delete is confirmed (handleWorkspaceDeleted), so a
// rejected or failed delete does not bounce the user out of a workspace it left
// intact.
func (a *App) deleteWorkspace(project *data.Project, ws *data.Workspace) tea.Cmd {
	if a.workspaceService == nil {
		return nil
	}
	snap := cloneForCmd(ws)
	return wrapLifecycleCmd(a.workspaceService.DeleteWorkspace(project, snap), lifecycleOpDelete, project, snap)
}

// shelveWorkspace shelves a workspace — remove the worktree, keep branch and
// metadata for a later restore.
func (a *App) shelveWorkspace(project *data.Project, ws *data.Workspace) tea.Cmd {
	if a.workspaceService == nil {
		return nil
	}
	snap := cloneForCmd(ws)
	return wrapLifecycleCmd(a.workspaceService.ShelveWorkspace(project, snap), lifecycleOpShelve, project, snap)
}

// restoreWorkspace recreates a shelved workspace's worktree from its branch.
func (a *App) restoreWorkspace(project *data.Project, ws *data.Workspace) tea.Cmd {
	if a.workspaceService == nil {
		return nil
	}
	snap := cloneForCmd(ws)
	return wrapLifecycleCmd(a.workspaceService.RestoreWorkspace(project, snap), lifecycleOpRestore, project, snap)
}

// removeProject removes a project from the registry (does not delete files).
// The user is NOT navigated home here: that happens only once the removal is
// confirmed (handleProjectRemoved) — dispatch-time side effects must never
// preempt an async outcome.
func (a *App) removeProject(project *data.Project) tea.Cmd {
	if project == nil {
		return func() tea.Msg {
			return messages.Error{Err: errors.New("missing project"), Context: errorContext(errorServiceWorkspace, "removing project")}
		}
	}
	if a.workspaceService == nil {
		return nil
	}
	return a.workspaceService.RemoveProject(project)
}

// handleProjectRemoved applies the confirmed-removal side effects: the success
// toast, navigation home when the removed project hosted the active workspace,
// and a registry reload. A failed removal emits messages.Error instead, so a
// removal that did not happen leaves the user's context intact.
func (a *App) handleProjectRemoved(msg messages.ProjectRemoved) []tea.Cmd {
	cmds := []tea.Cmd{a.toast.ShowSuccess("Project removed")}
	if a.activeWorkspace != nil && a.activeWorkspace.Repo == msg.Path {
		a.goHome()
	}
	cmds = append(cmds, a.loadProjects())
	return cmds
}

// goHome is the explicit "no active workspace" state transition: it clears the
// active workspace and resets every pane that renders workspace-scoped state.
// It runs only from message handlers (workspace deleted, project removed,
// selection rebind), never from view code.
func (a *App) goHome() {
	if a.fileWatcher != nil && a.activeWorkspace != nil {
		a.fileWatcher.Unwatch(a.activeWorkspace.Root)
	}
	a.showWelcome = true
	a.activeWorkspace = nil
	if a.center != nil {
		a.center.SetWorkspace(nil)
	}
	if a.sidebar != nil {
		a.sidebar.SetWorkspace(nil)
		a.sidebar.SetGitStatus(nil)
		a.sidebarGitStatusRoot = ""
	}
	if a.sidebarTerminal != nil {
		_ = a.sidebarTerminal.SetWorkspace(nil)
	}
	if a.dashboard != nil {
		a.dashboard.ClearActiveRoot()
	}
	a.centerBtnFocused = false
	a.centerBtnIndex = 0
}
