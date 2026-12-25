package workspacesvc

import (
	"fmt"
	"os"
	"time"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/git"
	"github.com/andyrewlee/amux/internal/logging"
)

// statPath is the os.Stat seam; tests replace it to simulate non-NotExist
// errors that permission-bit fixtures cannot reproduce portably.
var statPath = os.Stat

// DirExists reports whether path is an existing directory.
func DirExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := statPath(path)
	return err == nil && info.IsDir()
}

// DirState classifies a worktree root for destructive-recovery authorization.
// Only DirAbsent authorizes cleanup; a permission or I/O error must never be
// treated as proof the worktree is gone.
type DirState int

const (
	DirPresent DirState = iota // stat succeeded and the path exists
	DirAbsent                  // os.IsNotExist — the only proven-absent case
	DirUnknown                 // any other stat error — treat as present
)

// ProbeDirState stats path and classifies it for destructive decisions. Empty
// paths and unknown errors resolve to DirUnknown so callers fail safe.
func ProbeDirState(path string) DirState {
	if path == "" {
		return DirUnknown
	}
	info, err := statPath(path)
	switch {
	case err == nil:
		if info.IsDir() {
			return DirPresent
		}
		return DirUnknown
	case os.IsNotExist(err):
		return DirAbsent
	default:
		return DirUnknown
	}
}

// markDeleteTombstone records a durable tombstone before a destructive delete.
// Once the store supports tombstones, failure must abort before the worktree is
// removed; otherwise an interrupted session cleanup has no durable retry key.
func (s *Service) markDeleteTombstone(id data.WorkspaceID) error {
	if s == nil || s.store == nil {
		return nil
	}
	if err := s.store.MarkDeleting(id); err != nil {
		logging.Error("workspace delete: failed to write tombstone workspace_id=%s error=%v", id, err)
		return fmt.Errorf("write delete tombstone: %w", err)
	}
	return nil
}

func (s *Service) markWorkspaceDeleteTombstones(ws *data.Workspace) error {
	for _, id := range WorkspaceMetadataIDs(ws) {
		if err := s.markDeleteTombstone(id); err != nil {
			return err
		}
	}
	return nil
}

// clearDeleteTombstone removes a workspace's delete tombstone.
func (s *Service) clearDeleteTombstone(id data.WorkspaceID) {
	if s == nil || s.store == nil {
		return
	}
	if err := s.store.ClearDeleting(id); err != nil {
		logging.Error("workspace delete: failed to clear tombstone workspace_id=%s error=%v", id, err)
	}
}

// hasDeleteTombstone reports whether a durable delete tombstone exists for ws.
// Used by RescanWorkspaces to avoid archiving a workspace whose recovery hasn't
// finished, which would exclude it from listByRepo and break the retry loop.
func (s *Service) hasDeleteTombstone(ws *data.Workspace) bool {
	if s == nil || s.store == nil || ws == nil {
		return false
	}
	for _, id := range WorkspaceMetadataIDs(ws) {
		if s.store.IsDeleting(id) {
			return true
		}
	}
	return false
}

func (s *Service) ClearWorkspaceDeleteTombstones(ws *data.Workspace) {
	for _, id := range WorkspaceMetadataIDs(ws) {
		s.clearDeleteTombstone(id)
	}
}

// abandonedTombstoneAge is how old a tombstone beside a surviving worktree must
// be before the delete that wrote it counts as abandoned. The marker is written
// just before the git removal, and what follows is bounded: the removal and its
// recovery by a few minutes, the branch delete by thirty seconds, and the wait
// for the repo lock by the other creates and deletes queued on it, minutes
// each. An hour is well above all of that together, so a marker this old
// belongs to no running delete, in this process or another.
const abandonedTombstoneAge = time.Hour

// deleteTombstoneExpirer is the optional age-checked clear of a real
// WorkspaceStore. It is asserted rather than declared on WorkspaceStore because
// its absence is safe: the marker stays, exactly as it did before expiry
// existed.
type deleteTombstoneExpirer interface {
	ClearDeletingOlderThan(id data.WorkspaceID, age time.Duration) (cleared bool, err error)
}

// expireDeleteTombstones drops ws's tombstones once they are too old to belong
// to a delete that is still running. The caller has seen the worktree survive,
// so the delete failed and the user kept the workspace; a marker left behind
// would later pair with a root missing for any other reason and authorize
// deleting the branch. Young markers stay, because another amux process may be
// mid-delete. This process's own deletes are excluded by the mutation guard,
// which is held across the clear.
func (s *Service) expireDeleteTombstones(ws *data.Workspace) {
	expirer, ok := s.store.(deleteTombstoneExpirer)
	if !ok {
		return
	}
	s.runUnlessMutationInFlight(ws, func() {
		for _, id := range WorkspaceMetadataIDs(ws) {
			cleared, err := expirer.ClearDeletingOlderThan(id, abandonedTombstoneAge)
			if err != nil {
				logging.Warn("startup recovery: failed to clear abandoned delete tombstone workspace_id=%s error=%v", id, err)
			} else if cleared {
				logging.Warn("startup recovery: cleared abandoned delete tombstone, worktree still present workspace_id=%s root=%s", id, ws.Root)
			}
		}
	})
}

// finishInterruptedDelete completes a delete that was tombstoned but interrupted
// (e.g. the process quit/crashed after the worktree was removed but before the
// metadata was). It only fires when a tombstone exists AND the worktree is gone,
// so a tombstone left by a delete that failed before removing the worktree (dir
// still present) keeps the workspace usable, and is itself dropped once it is
// too old to belong to a running delete. Returns true when the caller should
// skip surfacing the workspace (the delete finished or cleanup is in progress
// for already-removed state); returns false when the workspace should surface
// because the branch could not be deleted and the user needs to see it.
func (s *Service) finishInterruptedDelete(ws *data.Workspace) bool {
	if s == nil || s.store == nil || ws == nil {
		return false
	}
	deleting := false
	for _, id := range WorkspaceMetadataIDs(ws) {
		if s.store.IsDeleting(id) {
			deleting = true
			break
		}
	}
	if !deleting {
		return false
	}
	metadataID := ws.MetadataID()
	// The destructive decision runs through the checked authorization table:
	// finish-delete is reachable only with a tombstone AND proven absence;
	// present and unknown both fail safe.
	switch decideDeleteRecovery(true, ProbeDirState(ws.Root)) {
	case actionKeepWorkspace:
		// A surviving worktree means an earlier delete failed before removing it;
		// do not finish the delete — the workspace must stay usable.
		s.expireDeleteTombstones(ws)
		return false
	case actionDefer:
		// Absence is unproven (permission/transient stat error): keep the
		// tombstone and defer rather than destroy a root that may exist.
		logging.Warn("startup recovery: cannot verify worktree absence, deferring delete recovery workspace_id=%s root=%s", metadataID, ws.Root)
		return false
	}
	// actionFinishDelete: the prior process may have exited after removing
	// the worktree but before reaching the normal session cleanup. The
	// missing root plus durable tombstone proves deletion passed validation,
	// so no live agent for this workspace is safe to retain.
	if err := s.killWorkspaceSessionsForDeletedWorkspace(ws); err != nil {
		logging.Warn("startup recovery: failed to stop sessions for interrupted delete workspace_id=%s error=%v", metadataID, err)
		if markErr := s.markWorkspaceDeleteTombstones(ws); markErr != nil {
			logging.Warn("startup recovery: failed to preserve delete tombstone workspace_id=%s error=%v", metadataID, markErr)
		}
		return true
	}
	// Retry the branch deletion. The worktree is confirmed gone (checked above),
	// so the branch is no longer checked out and git branch -D is safe. The
	// tombstone proves this delete already passed validation, so the branch is
	// amux's own. A "branch not found" error means the branch was already
	// removed (e.g. a crash after branch delete), so it is treated as success.
	// The per-repo git lock is held for parity with
	// removeWorktreeAndBranchLocked so concurrent same-repo mutations don't
	// contend on packed-refs.
	if ws.Branch != "" && ws.Repo != "" {
		var branchErr error
		func() {
			unlock := s.lockRepoGit(ws.Repo)
			defer unlock()
			branchErr = s.gitOps.DeleteBranch(ws.Repo, ws.Branch)
		}()
		if branchErr != nil && !git.IsBranchNotFoundError(branchErr) {
			// Surface the workspace instead of suppressing it. The worktree is
			// gone but the branch and metadata survive, so hiding the workspace
			// creates a UI/disk mismatch (hidden now, reappears after restart).
			// Surfacing lets the user see the incomplete delete and retry it;
			// the tombstone stays so the next load retries the branch deletion.
			logging.Warn("startup recovery: failed to delete branch %s workspace_id=%s error=%v", ws.Branch, metadataID, branchErr)
			if markErr := s.markWorkspaceDeleteTombstones(ws); markErr != nil {
				logging.Warn("startup recovery: failed to preserve delete tombstone workspace_id=%s error=%v", metadataID, markErr)
			}
			return false
		}
	}
	if err := s.deleteWorkspaceMetadata(ws); err != nil {
		logging.Warn("startup recovery: failed to finish interrupted delete workspace_id=%s error=%v", metadataID, err)
		if markErr := s.markWorkspaceDeleteTombstones(ws); markErr != nil {
			logging.Warn("startup recovery: failed to preserve delete tombstone workspace_id=%s error=%v", metadataID, markErr)
		}
		return true
	}
	logging.Info("startup recovery: finished interrupted delete workspace_id=%s", metadataID)
	return true
}
