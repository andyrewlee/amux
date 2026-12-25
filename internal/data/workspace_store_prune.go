package data

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/andyrewlee/amux/internal/logging"
)

// WorkspacePruneOptions describes state that is safe for the metadata store to
// reconcile. Pruning only removes amux-owned metadata and lock files; it never
// removes a workspace root or repository.
type WorkspacePruneOptions struct {
	RegisteredRepos   []string
	ManagedRoot       string
	Now               time.Time
	OrphanGracePeriod time.Duration
	ArchivedRetention time.Duration
	// BeforeWorkspaceMetadataRemove runs while the workspace metadata is
	// still present — for missing_root and archived removals, whose
	// worktrees are gone, so their tmux sessions are orphaned dead work.
	// unregistered removals skip it deliberately: the repo is only absent
	// from THIS instance's registry, and sessions tagged with the workspace
	// ID may belong to another live instance. Returning an error retains
	// the record so cleanup can retry on a later reconciliation pass.
	BeforeWorkspaceMetadataRemove func(WorkspacePruneCleanup) error
}

// WorkspacePruneCleanup identifies sessions belonging to a workspace whose
// metadata record is about to be removed. Both the stored and canonical IDs
// are included when they differ.
type WorkspacePruneCleanup struct {
	WorkspaceIDs []WorkspaceID
	SessionNames []string
}

// WorkspacePruneResult reports what a reconciliation pass removed.
type WorkspacePruneResult struct {
	UnregisteredRemoved int
	MissingRootRemoved  int
	ArchivedRemoved     int
	OrphanLocksRemoved  int
}

// MetadataRemoved returns the total number of workspace metadata records
// removed by a reconciliation pass.
func (r WorkspacePruneResult) MetadataRemoved() int {
	return r.UnregisteredRemoved + r.MissingRootRemoved + r.ArchivedRemoved
}

// DeleteByRepo removes every metadata record for repoPath and returns the
// workspace IDs whose sessions should be cleaned. Workspace roots are
// deliberately untouched.
func (s *WorkspaceStore) DeleteByRepo(repoPath string) ([]WorkspaceID, error) {
	if s == nil {
		return nil, nil
	}
	targetRepo := canonicalLookupPath(repoPath)
	if targetRepo == "" {
		return nil, errors.New("repo path is required")
	}
	ids, err := s.List()
	if err != nil {
		return nil, err
	}

	removed := make([]WorkspaceID, 0)
	var errs []error
	for _, id := range ids {
		ws, loadErr := s.Load(id)
		if loadErr != nil {
			errs = append(errs, fmt.Errorf("load workspace %s: %w", id, loadErr))
			continue
		}
		if canonicalLookupPath(ws.Repo) != targetRepo {
			continue
		}
		if deleteErr := s.Delete(id); deleteErr != nil {
			errs = append(errs, fmt.Errorf("delete workspace metadata %s: %w", id, deleteErr))
			continue
		}
		removed = append(removed, id)
		// A loaded record can live under a legacy metadata directory while its
		// canonical repo/root identity produces a different hash. Sessions may
		// carry either value during migration, so return both for best-effort
		// cleanup. (ComputedID, not ID: ID() returns the persisted key itself.)
		if canonicalID := ws.ComputedID(); canonicalID != id {
			removed = append(removed, canonicalID)
		}
	}
	return removed, errors.Join(errs...)
}

// PruneStale removes metadata that can no longer be reached from the project
// registry, old archived records, metadata for missing amux-managed roots
// (unless the managed root itself is missing or empty), and lock files whose
// metadata no longer exists. The grace periods protect a
// concurrent project add or workspace create from a stale registry snapshot.
func (s *WorkspaceStore) PruneStale(options WorkspacePruneOptions) (WorkspacePruneResult, error) {
	var result WorkspacePruneResult
	if s == nil {
		return result, nil
	}
	now := options.Now
	if now.IsZero() {
		now = time.Now()
	}
	registered := make(map[string]struct{}, len(options.RegisteredRepos))
	for _, repo := range options.RegisteredRepos {
		if canonical := canonicalLookupPath(repo); canonical != "" {
			registered[canonical] = struct{}{}
		}
	}

	ids, err := s.List()
	if err != nil {
		return result, err
	}
	// One verdict serves the whole sweep: probing per record could flip halfway
	// through a mount. It is taken on first use, so a sweep with nothing to
	// reap by this rule stays silent.
	managedRootPopulated := sync.OnceValue(func() bool {
		return probeManagedRootPopulated(options.ManagedRoot)
	})
	var errs []error
	for _, id := range ids {
		reason, pruneErr := s.pruneWorkspaceIfStale(id, options, registered, now, managedRootPopulated)
		if errors.Is(pruneErr, fs.ErrNotExist) {
			// Another process already reconciled this snapshot entry.
			continue
		}
		if pruneErr != nil {
			// Unreadable metadata is retained: without a trustworthy repo/root we
			// cannot prove it is stale.
			errs = append(errs, fmt.Errorf("prune workspace %s: %w", id, pruneErr))
			continue
		}
		if reason == "" {
			continue
		}
		switch reason {
		case "unregistered":
			result.UnregisteredRemoved++
		case "archived":
			result.ArchivedRemoved++
		case "missing_root":
			result.MissingRootRemoved++
		}
	}

	removedLocks, lockErr := s.pruneOrphanLocks()
	result.OrphanLocksRemoved = removedLocks
	if lockErr != nil {
		errs = append(errs, lockErr)
	}
	return result, errors.Join(errs...)
}

// pruneWorkspaceIfStale evaluates and deletes one record while holding its
// flock. A concurrent AddProject/rescan can therefore either refresh metadata
// before this check (which makes it fresh) or recreate it after deletion; an
// old pre-lock observation can never delete a newly refreshed record.
func (s *WorkspaceStore) pruneWorkspaceIfStale(
	id WorkspaceID,
	options WorkspacePruneOptions,
	registered map[string]struct{},
	now time.Time,
	managedRootPopulated func() bool,
) (string, error) {
	locks, err := s.lockWorkspaceIDs(id)
	if err != nil {
		return "", err
	}
	defer unlockRegistryFiles(locks)

	ws, err := s.load(id, false)
	if err != nil {
		return "", err
	}
	modTime, err := s.metadataModTime(id)
	if err != nil {
		return "", err
	}

	// The dir probe doubles as the lifecycle input: pathMissing fails safe
	// (a permission error reads as present), so RecordLifecycleState never
	// sees a proven-absent dir that was merely unprovable.
	missing := pathMissing(ws.Root)
	presence := WorktreePresent
	if missing {
		presence = WorktreeAbsent
	}
	state := ws.RecordLifecycleState(presence)

	reason := ""
	repo := canonicalLookupPath(ws.Repo)
	_, repoRegistered := registered[repo]
	switch {
	case repo != "" && !repoRegistered && oldEnough(modTime, now, options.OrphanGracePeriod):
		reason = "unregistered"
	case state == RecordAccidentalArchived && oldEnough(archiveReferenceTime(ws, modTime), now, options.ArchivedRetention):
		// Intentional shelves never expire — only accidental archives (a
		// worktree that vanished under us) are bounded by ArchivedRetention.
		// The state gate IS the historical Archived && !Shelved comparison;
		// workspaceRecordMachine checks that retention purges never fire
		// from a shelved state.
		reason = "archived"
	case repoRegistered && !state.ShelvedFlag() && !ws.IsPrimaryCheckout() &&
		withinManagedRoot(options.ManagedRoot, ws.Root) &&
		missing && oldEnough(modTime, now, options.OrphanGracePeriod) &&
		managedRootPopulated():
		// A shelved workspace's root is missing by design; without the
		// !Shelved gate it would be reaped here before the archive check.
		// !state.ShelvedFlag() is that gate, table-checked: it exempts
		// live shelves AND ghost rows (Shelved && !Archived), exactly as
		// the historical !ws.Shelved comparison did — a ghost is
		// corruption, and a background sweep must not destructively
		// repair it.
		reason = "missing_root"
	}
	if reason == "" {
		return "", nil
	}
	// unregistered is exempt: its sessions may be foreign-owned (see the
	// option doc). missing_root and archived both mean the worktree is gone.
	if reason != "unregistered" && options.BeforeWorkspaceMetadataRemove != nil {
		cleanup := WorkspacePruneCleanup{WorkspaceIDs: []WorkspaceID{id}}
		// ws.ID() returns the store key for a loaded record — the missing
		// identity form is ComputedID(), the path-derived alias sessions
		// created under a drifted root may still be tagged with. Dedupe:
		// the store key can itself be the computed form for legacy records.
		if computedID := ws.ComputedID(); computedID != "" && computedID != id {
			cleanup.WorkspaceIDs = append(cleanup.WorkspaceIDs, computedID)
		}
		for _, tab := range ws.OpenTabs {
			if name := strings.TrimSpace(tab.SessionName); name != "" {
				cleanup.SessionNames = append(cleanup.SessionNames, name)
			}
		}
		if err := options.BeforeWorkspaceMetadataRemove(cleanup); err != nil {
			return "", fmt.Errorf("clean up %s workspace: %w", reason, err)
		}
	}
	if err := s.deleteWorkspaceDir(id); err != nil {
		return "", fmt.Errorf("delete %s metadata: %w", reason, err)
	}
	s.removeWorkspaceLockFile(id)
	return reason, nil
}

func (s *WorkspaceStore) metadataModTime(id WorkspaceID) (time.Time, error) {
	info, err := os.Stat(s.workspacePath(id))
	if err == nil {
		return info.ModTime(), nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, err
	}
	backupInfo, backupErr := os.Stat(s.workspaceBackupPath(id))
	if backupErr != nil {
		return time.Time{}, backupErr
	}
	return backupInfo.ModTime(), nil
}

func (s *WorkspaceStore) pruneOrphanLocks() (int, error) {
	entries, err := os.ReadDir(s.root)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	removed := 0
	var errs []error
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".lock") {
			continue
		}
		id := WorkspaceID(strings.TrimSuffix(entry.Name(), ".lock"))
		if validateErr := validateWorkspaceID(id); validateErr != nil {
			continue
		}
		locks, lockErr := s.lockWorkspaceIDs(id)
		if lockErr != nil {
			errs = append(errs, fmt.Errorf("lock orphan workspace %s: %w", id, lockErr))
			continue
		}
		if s.workspaceMetadataExists(id) {
			unlockRegistryFiles(locks)
			continue
		}
		s.removeWorkspaceLockFile(id)
		unlockRegistryFiles(locks)
		removed++
	}
	return removed, errors.Join(errs...)
}

func oldEnough(reference, now time.Time, grace time.Duration) bool {
	if reference.IsZero() || reference.After(now) {
		return false
	}
	if grace <= 0 {
		return true
	}
	return now.Sub(reference) >= grace
}

func archiveReferenceTime(ws *Workspace, fallback time.Time) time.Time {
	if ws != nil && !ws.ArchivedAt.IsZero() {
		return ws.ArchivedAt
	}
	return fallback
}

func withinManagedRoot(managedRoot, root string) bool {
	// Check the lexical pair first. On macOS, a missing child under /var cannot
	// be fully symlink-resolved to /private/var even though the existing managed
	// root can, so comparing only NormalizePath results would miss it.
	for _, pair := range [][2]string{
		{filepath.Clean(strings.TrimSpace(managedRoot)), filepath.Clean(strings.TrimSpace(root))},
		{canonicalLookupPath(managedRoot), canonicalLookupPath(root)},
	} {
		managed, target := pair[0], pair[1]
		if managed == "" || managed == "." || target == "" || target == "." {
			continue
		}
		if PathStrictlyWithin(managed, target) {
			return true
		}
	}
	return false
}

// probeManagedRootPopulated reports whether the managed root holds anything,
// which is what makes a missing workspace under it evidence of a removed
// worktree. When the workspaces volume is not mounted every root is missing at
// once, and startup has recreated the managed root as an empty directory, so a
// missing, unreadable, or empty root proves nothing about any one workspace.
func probeManagedRootPopulated(managedRoot string) bool {
	dir, err := os.Open(managedRoot)
	if err == nil {
		defer dir.Close()
		_, err = dir.Readdirnames(1)
	}
	if err == nil {
		return true
	}
	if errors.Is(err, io.EOF) {
		err = errors.New("directory is empty")
	}
	logging.Warn("Keeping workspaces with missing roots: the workspaces root %s may not be mounted: %v", managedRoot, err)
	return false
}

func pathMissing(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}
