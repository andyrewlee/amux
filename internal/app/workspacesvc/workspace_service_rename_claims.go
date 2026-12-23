package workspacesvc

import (
	"path/filepath"
	"strings"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/logging"
)

// claimRecords serves every discovered worktree's exact record claim: the
// record already claiming a worktree's root is removed from the index and
// returned keyed by that worktree. Runs before any move so a later
// dead-root fallback can never take a record its owner still claims. It
// also marks every workspace leaf shared by more than one discovered
// worktree: their destination slots are contested, and nothing downstream
// may assume the directory that lands there belongs to any one of them.
func (s *Service) claimRecords(discovered []data.Workspace, old *data.Project, records *renameRecords) (map[*data.Workspace]*data.Workspace, map[string]bool) {
	claims := make(map[*data.Workspace]*data.Workspace)
	leafCounts := make(map[string]int)
	for i := range discovered {
		ws := &discovered[i]
		if ws.IsPrimaryCheckout() || !data.SamePath(ws.Repo, old.Path) {
			continue
		}
		leafCounts[filepath.Base(filepath.Clean(strings.TrimSpace(ws.Root)))]++
		if rec := records.claimExact(ws); rec != nil {
			claims[ws] = rec
		}
	}
	contestedLeaf := make(map[string]bool)
	for leaf, n := range leafCounts {
		if n > 1 {
			contestedLeaf[leaf] = true
		}
	}
	return claims, contestedLeaf
}

// migrateShelvedRecords rebinds the shelved records whose roots live in the
// project's migration sources: metadata-only, the restore path attaches at
// the new container. A listing failure fails the migration — the shelved
// records' roots would silently stay in the retired containers.
func (s *Service) migrateShelvedRecords(old, renamed *data.Project, newContainer string, claimed map[string]bool, prog *renameProgress) {
	shelved, listErr := s.listShelvedWorkspaces(nil, old.Path)
	if listErr != nil {
		prog.record("list shelved workspaces for %s: %w", old.Path, listErr)
		return
	}
	for i := range shelved {
		ws := &shelved[i]
		if !isManagedWorkspaceChildPathForProject(s.workspacesRoot, old, ws.Root) &&
			!s.isUnclaimedContainerChild(claimed, renamed.Name, ws.Root) {
			continue
		}
		dest := filepath.Join(newContainer, filepath.Base(ws.Root))
		if data.SamePath(ws.Root, dest) {
			// Already at the destination (a same-name retry) — no work, and
			// the moved count counts actual work.
			continue
		}
		if rebindErr := s.rebindWorkspaceRoot(ws, dest); rebindErr != nil {
			prog.failed++
			prog.record("%s", rebindErr)
		} else {
			prog.moved++
		}
	}
}

// claimedContainerSegments maps (lowercased) workspaces-root segments owned
// by OTHER registered projects: a worktree of this repo sitting under one of
// them is not ours to relocate. A registry read failure degrades to "nothing
// claimed" — the alias check still applies, so the extra migration sources
// just widen, never narrow, in that case.
func (s *Service) claimedContainerSegments(self *data.Project) map[string]bool {
	claimed := make(map[string]bool)
	if s.registry == nil {
		return claimed
	}
	entries, err := s.registry.Entries()
	if err != nil {
		logging.Warn("Rename migration could not read the registry to classify containers; migrating the documented aliases only: %v", err)
		return claimed
	}
	for _, entry := range entries {
		if data.SamePath(entry.Path, self.Path) {
			continue
		}
		claimed[strings.ToLower(strings.TrimSpace(entry.Name))] = true
	}
	return claimed
}

// isUnclaimedContainerChild reports whether root sits one level below an
// unclaimed project-shaped container: <workspaces-root>/<segment>/<leaf>
// where segment is neither the renamed project's new name nor a segment
// another registered project owns. Direct children of the workspaces root
// itself (the flat layout) are never container children — and neither is
// anything outside the workspaces root or nested deeper: discovery lists
// every worktree git has registered for the repo wherever it lives, so
// without the immediate-child bound the sweep would relocate a repo's
// out-of-root worktrees (~/Code/wip) into the renamed container.
func (s *Service) isUnclaimedContainerChild(claimed map[string]bool, renamedName, root string) bool {
	cleaned := filepath.Clean(strings.TrimSpace(root))
	parent := filepath.Dir(cleaned)
	if !pathWithinAliasesImmediateChild(workspacePathAliases(s.workspacesRoot), workspacePathAliases(parent)) {
		return false
	}
	segment := strings.ToLower(filepath.Base(parent))
	return segment != strings.ToLower(strings.TrimSpace(renamedName)) && !claimed[segment]
}
