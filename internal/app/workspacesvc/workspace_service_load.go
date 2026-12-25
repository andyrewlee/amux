package workspacesvc

import (
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/git"
	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/messages"
)

// workspaceLookupKey is the canonical (repo, root) pair key — the same
// normalization the store's findStoredWorkspace matcher uses
// (canonicalLookupPath: TrimSpace + NormalizePath). Rescan membership keyed
// this way is immune to storeID drift, unlike an ID() comparison.
func workspaceLookupKey(repo, root string) string {
	return data.NormalizePath(strings.TrimSpace(repo)) + "\n" + data.NormalizePath(strings.TrimSpace(root))
}

// probeGitRepository is the repository-probe seam; tests replace it to
// simulate a git that cannot answer.
var probeGitRepository = git.ProbeRepository

// recordSetLister is the snapshot capability a real WorkspaceStore provides:
// one List+Load round shared across every project's ByRepo filter, instead of
// a full metadata re-read per project per reload. Fake stores that only
// implement the WorkspaceStore interface fall back to per-repo calls.
type recordSetLister interface {
	ListAll() (*data.WorkspaceRecordSet, error)
}

// listByRepoFromSet filters workspaces for one repo from the shared snapshot
// when available, else via the store's per-repo path — identical semantics.
func (s *Service) listByRepoFromSet(set *data.WorkspaceRecordSet, repoPath string, includeArchived bool) ([]*data.Workspace, error) {
	if set != nil {
		return set.ByRepo(repoPath, includeArchived)
	}
	if includeArchived {
		return s.store.ListByRepoIncludingArchived(repoPath)
	}
	return s.store.ListByRepo(repoPath)
}

func (s *Service) loadWorkspaceRecordSet() *data.WorkspaceRecordSet {
	if s.store == nil {
		return nil
	}
	lister, ok := s.store.(recordSetLister)
	if !ok {
		return nil
	}
	set, err := lister.ListAll()
	if err != nil {
		logging.Warn("Failed to snapshot workspace metadata; falling back to per-repo reads: %v", err)
		return nil
	}
	return set
}

// LoadProjects loads all registered projects and their workspaces.
func (s *Service) LoadProjects(loadToken int) tea.Cmd {
	return func() tea.Msg {
		if s == nil || s.registry == nil {
			return messages.ProjectsLoaded{LoadToken: loadToken}
		}
		// Fence against a concurrent rename migration (see migrationMu):
		// the reconciliation and record reads below must not interleave
		// with worktree moves whose records lag behind them.
		s.migrationMu.RLock()
		defer s.migrationMu.RUnlock()
		entries, err := s.registeredEntries()
		if err != nil {
			return messages.Error{Err: err, Context: workspaceErrContext("loading projects")}
		}
		paths := data.EntryPaths(entries)
		paths = s.pruneMissingTemporaryProjects(paths)
		// Metadata reconciliation scans every persisted record. Run it for the
		// initial dashboard load rather than on each UI refresh; explicit project
		// and workspace removals clean their own state immediately.
		if loadToken <= 1 {
			s.reconcileWorkspaceMetadata(paths)
		}
		// One metadata List+Load round serves every project's filter below —
		// previously each project re-read every record (O(projects × records)
		// JSON reads per reload).
		recordSet := s.loadWorkspaceRecordSet()

		var projects []data.Project
		for _, entry := range entries {
			path := entry.Path
			isRepo, probeErr := probeGitRepository(path)
			if probeErr != nil {
				// Not knowing is not a reason to drop the project: show it
				// from its stored records and let a later load check again.
				logging.Warn("Could not check whether %s is a git repository; showing its stored workspaces: %v", path, probeErr)
			} else if !isRepo {
				continue
			}

			// The registry's stored name is authoritative — it may be a
			// disambiguated or renamed value where the basename would
			// collide with another registered repo.
			project := data.NewProjectNamed(entry.Name, path)

			// Start from stored workspaces so metadata is authoritative.
			var storedWorkspaces []*data.Workspace
			if s.store != nil {
				storedWorkspaces, err = s.listByRepoFromSet(recordSet, path, false)
				if err != nil {
					logging.Error("Failed to load stored workspaces for %s: %v", path, err)
				}
			}

			var workspaces []data.Workspace
			for _, ws := range storedWorkspaces {
				// Finish any delete that was tombstoned but interrupted before the
				// metadata was removed, instead of surfacing a dir-less ghost.
				// It deletes a branch, so it waits for a repo git can read.
				if probeErr == nil && s.finishInterruptedDelete(ws) {
					continue
				}
				if !s.shouldSurfaceWorkspace(project, ws) {
					continue
				}
				ws.ProjectName = project.Name
				workspaces = append(workspaces, *ws)
			}

			// Stored workspaces not discovered on disk are already included (store-first).
			// These may be workspaces whose directories were deleted.

			// Add primary checkout as transient workspace if not present
			hasPrimary := false
			for _, ws := range workspaces {
				if ws.IsPrimaryCheckout() {
					hasPrimary = true
					break
				}
			}

			switch {
			case hasPrimary:
			case probeErr != nil:
				workspaces = s.prependPersistedPrimary(project, workspaces)
			default:
				workspaces = s.prependPrimaryCheckout(project, workspaces)
			}

			project.Workspaces = workspaces
			// Shelf entries ride alongside, not inside, Workspaces — the
			// sidebar tree and every live-set consumer must never see them.
			// The shared recordSet serves this too: a second full metadata
			// scan per project would undo the point of loading it.
			shelved, listErr := s.listShelvedWorkspaces(recordSet, path)
			if listErr != nil {
				logging.Error("Failed to list shelved workspaces for %s: %v", path, listErr)
			}
			project.ShelvedWorkspaces = shelved
			for i := range project.ShelvedWorkspaces {
				project.ShelvedWorkspaces[i].ProjectName = project.Name
			}
			projects = append(projects, *project)
		}

		return messages.ProjectsLoaded{Projects: projects, LoadToken: loadToken}
	}
}

// registeredEntries returns the registry's name+path entries.
func (s *Service) registeredEntries() ([]data.RegistryEntry, error) {
	return s.registry.Entries()
}

// importManagedWorkspaces discovers and persists amux-owned worktrees for one
// project. It is best-effort because registration has already succeeded; a
// transient git/store error should not roll back a valid project addition.
// It deliberately takes no migrationMu RLock: it is reachable from
// LoadProjects' prune path (pruneMissingTemporaryProjects →
// removeProjectMetadata → restoreMetadataIfProjectReadded), and Go's
// RWMutex does not admit recursive read locks.
func (s *Service) importManagedWorkspaces(project *data.Project) {
	if s == nil || s.store == nil || s.gitOps == nil || project == nil {
		return
	}
	isRepo, err := probeGitRepository(project.Path)
	if err != nil {
		logging.Warn("Could not check whether %s is a git repository; skipping workspace import: %v", project.Path, err)
		return
	}
	if !isRepo {
		return
	}
	discovered, err := s.gitOps.DiscoverWorkspaces(project)
	if err != nil {
		logging.Error("Failed to discover workspaces while adding %s: %v", project.Path, err)
		return
	}
	for i := range discovered {
		ws := &discovered[i]
		if !s.shouldSurfaceWorkspace(project, ws) {
			continue
		}
		if strings.TrimSpace(ws.Assistant) == "" {
			ws.Assistant = s.resolvedDefaultAssistant()
		}
		ws.ProjectName = project.Name
		var upsertErr error
		if !s.runUnlessMutationInFlight(ws, func() {
			upsertErr = s.store.UpsertFromDiscovery(ws)
		}) {
			continue
		}
		if upsertErr != nil {
			logging.Error("Failed to import workspace %s while adding %s: %v", ws.Name, project.Path, upsertErr)
		}
	}
}

// projectForPath rebuilds the registry-backed Project for a repository path —
// the stored name when the path is registered, the basename otherwise.
func (s *Service) projectForPath(path string) *data.Project {
	if s != nil && s.registry != nil {
		entries, err := s.registry.Entries()
		if err == nil {
			for _, entry := range entries {
				if data.NormalizePath(entry.Path) == data.NormalizePath(path) {
					return data.NewProjectNamed(entry.Name, entry.Path)
				}
			}
		}
	}
	return data.NewProject(path)
}

// prependPrimaryCheckout inserts the repo's primary checkout as a transient
// workspace at the front of workspaces, loading any persisted UI state. When
// the repo's branch can't be read it falls back to the persisted record and
// writes nothing: a failed read says nothing about the branch, so there is no
// value worth storing.
func (s *Service) prependPrimaryCheckout(project *data.Project, workspaces []data.Workspace) []data.Workspace {
	path := project.Path
	branch, err := git.GetCurrentBranch(path)
	if err != nil {
		logging.Warn("Failed to get current branch for %s: %v", path, err)
		return s.prependPersistedPrimary(project, workspaces)
	}
	primaryWs := data.NewWorkspace(
		filepath.Base(path), // name
		branch,              // branch
		"",                  // base
		path,                // repo
		path,                // root (same as repo for primary)
	)
	primaryWs.Assistant = s.resolvedDefaultAssistant()
	primaryWs.ProjectName = project.Name
	// Load any persisted UI state (OpenTabs, etc.) for the primary checkout.
	// SaveIfAbsent runs the load-or-create as one locked transaction: a record
	// committed between an unlocked lookup and the save is merged, never
	// overwritten by the sparse discovered snapshot.
	if s.store != nil {
		stored, created, saveErr := s.store.SaveIfAbsent(primaryWs)
		if saveErr != nil {
			logging.Error("Failed to persist primary checkout %s: %v", path, saveErr)
		} else if !created && stored != nil {
			if _, loadErr := s.store.LoadMetadataFor(primaryWs); loadErr != nil {
				logging.Error("Failed to load metadata for primary checkout %s: %v", path, loadErr)
			}
		}
	}
	return append([]data.Workspace{*primaryWs}, workspaces...)
}

// prependPersistedPrimary inserts the primary checkout exactly as its stored
// record describes it, for when git cannot be asked. It returns workspaces
// unchanged when there is no such record: without a branch from git or from
// the store, a row would have to invent one.
func (s *Service) prependPersistedPrimary(project *data.Project, workspaces []data.Workspace) []data.Workspace {
	if s.store == nil {
		return workspaces
	}
	stored, err := s.store.ListByRepoIncludingArchived(project.Path)
	if err != nil {
		logging.Warn("Failed to look up the stored primary checkout for %s: %v", project.Path, err)
		return workspaces
	}
	for _, ws := range stored {
		if ws == nil || !ws.IsPrimaryCheckout() {
			continue
		}
		primary := *ws
		primary.ProjectName = project.Name
		return append([]data.Workspace{primary}, workspaces...)
	}
	return workspaces
}

// RescanWorkspaces discovers git worktrees and updates the workspace store.
func (s *Service) RescanWorkspaces() tea.Cmd {
	return func() tea.Msg {
		if s == nil || s.registry == nil {
			return messages.RefreshDashboard{}
		}
		// Fence against a concurrent rename migration (see migrationMu):
		// a rescan must not mint a duplicate record at a moved worktree's
		// new root while the record still points at the old one.
		s.migrationMu.RLock()
		defer s.migrationMu.RUnlock()
		entries, err := s.registeredEntries()
		if err != nil {
			return messages.Error{Err: err, Context: workspaceErrContext("rescanning workspaces")}
		}

		// One snapshot serves every project's stored-workspace pass below; see
		// LoadProjects for why per-repo ListByRepo calls don't scale.
		recordSet := s.loadWorkspaceRecordSet()

		for _, entry := range entries {
			path := entry.Path
			isRepo, err := probeGitRepository(path)
			if err != nil {
				// Nothing below may run on a guess: an empty discovery would
				// archive every stored workspace of this project.
				logging.Warn("Could not check whether %s is a git repository; skipping its rescan: %v", path, err)
				continue
			}
			if !isRepo {
				continue
			}

			project := data.NewProjectNamed(entry.Name, path)
			discoveredWorkspaces, err := git.DiscoverWorkspaces(project)
			if err != nil {
				logging.Error("Failed to discover workspaces for %s: %v", path, err)
				continue
			}

			// discoveredSet keys on the canonical (repo, root) pair — the same
			// normalization findStoredWorkspace matches on — so a stored record
			// with a drifted storeID still matches its discovered worktree and
			// isn't flap-archived. The mutation probes below take the workspace
			// itself — every ID form drifts with path existence mid-mutation.
			discoveredSet := make(map[string]bool, len(discoveredWorkspaces))
			for i := range discoveredWorkspaces {
				ws := &discoveredWorkspaces[i]
				if !s.shouldSurfaceWorkspace(project, ws) {
					continue
				}
				discoveredSet[workspaceLookupKey(ws.Repo, ws.Root)] = true
				if s.isMutationInFlight(ws) {
					// A workspace being deleted must not be re-imported by a
					// concurrent rescan racing the delete; the delete flow owns it.
					continue
				}
				if s.hasDeleteTombstone(ws) {
					// A durable delete tombstone on a discovered path means the
					// delete hasn't finished reaping — re-importing now would
					// resurrect the row the delete flow is still owning.
					continue
				}
				// Set the default assistant for newly discovered workspaces. Note:
				// UpsertFromDiscovery below merges with stored metadata, where stored
				// metadata takes precedence if non-empty. This is intentional — stored
				// metadata is authoritative over the discovery default.
				if strings.TrimSpace(ws.Assistant) == "" {
					ws.Assistant = s.resolvedDefaultAssistant()
				}
				if s.store != nil {
					var upsertErr error
					imported := s.runUnlessMutationInFlight(ws, func() {
						upsertErr = s.store.UpsertFromDiscovery(ws)
					})
					if !imported {
						continue
					}
					if upsertErr != nil {
						logging.Error("Failed to import workspace %s: %v", ws.Name, upsertErr)
					}
				}
			}

			var storedWorkspaces []*data.Workspace
			if s.store != nil {
				storedWorkspaces, err = s.listByRepoFromSet(recordSet, path, true)
				if err != nil {
					logging.Error("Failed to load stored workspaces for %s: %v", path, err)
					continue
				}
			}

			for _, ws := range storedWorkspaces {
				if ws == nil {
					continue
				}
				if s.isMutationInFlight(ws) {
					// Leave a workspace mid-mutation untouched: neither archival Save
					// path below should run while the delete flow is removing it.
					continue
				}
				if s.hasDeleteTombstone(ws) {
					// A durable delete tombstone means recovery hasn't finished.
					// The worktree may be gone (finishInterruptedDelete surfaced
					// it), but archiving here would exclude it from listByRepo and
					// permanently break the recovery loop.
					continue
				}
				if !s.shouldSurfaceWorkspace(project, ws) {
					s.archiveWorkspaceRecord(ws, "unmanaged workspace")
					continue
				}
				if discoveredSet[workspaceLookupKey(ws.Repo, ws.Root)] {
					continue
				}
				s.archiveWorkspaceRecord(ws, "workspace")
			}
		}

		return messages.RefreshDashboard{}
	}
}

// archiveWorkspaceRecord marks ws archived and persists it under the mutation
// guard — the shared tail of the rescan's two stored-workspace archival paths
// (the record-lifecycle table's rescan-missing event). kind is the log label
// ("workspace" or "unmanaged workspace"). Returns false when the mutation
// guard rejected the write; the workspace is left untouched.
func (s *Service) archiveWorkspaceRecord(ws *data.Workspace, kind string) bool {
	if ws.Archived {
		return true
	}
	var saveErr error
	saved := s.runUnlessMutationInFlight(ws, func() {
		ws.Archived = true
		ws.ArchivedAt = time.Now()
		if s.store != nil {
			// Field transaction: only the archive flags change — writing the
			// caller's whole snapshot could resurrect stale fields a
			// concurrent setter committed after ws was loaded.
			saveErr = s.store.Update(ws.MetadataID(), func(stored *data.Workspace) (bool, error) {
				if stored.Archived {
					return false, nil
				}
				stored.Archived = true
				stored.ArchivedAt = ws.ArchivedAt
				return true, nil
			})
		}
	})
	if !saved {
		return false
	}
	if saveErr != nil {
		logging.Error("Failed to archive %s %s: %v", kind, ws.Name, saveErr)
	}
	return true
}
