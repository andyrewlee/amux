package workspacesvc

// Retry, interruption, and failure-shape tests for Service.RenameProject —
// split from workspace_service_rename_test.go under the 500-line cap. The
// fixture and helpers live there; these tests exercise what happens when a
// rename is interrupted, skipped, refused, or re-issued.

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/andyrewlee/amux/internal/data"
)

func TestRenameProjectSameNameRetryRebindsStrandedRecord(t *testing.T) {
	t.Parallel()
	f := newRenameFixture(t)
	// Reloaded-model retry shape: the registry already says "beta" (what
	// the CLI builds its project from and the TUI reloads into), the
	// worktree reached beta's container in a prior run, but the record
	// still claims the retired "alpha" spelling — the residue of a crash
	// between git's move and the rebind. The same-name retry must still
	// find the record by leaf and rebind it.
	f.registry.EntriesFunc = func() ([]data.RegistryEntry, error) {
		return []data.RegistryEntry{{Name: "beta", Path: f.repo}}, nil
	}
	wsRoot := filepath.Join(f.root, "beta", "feature-a")
	if err := os.MkdirAll(wsRoot, 0o755); err != nil {
		t.Fatalf("mkdir worktree: %v", err)
	}
	ws := data.NewWorkspace("feature-a", "feature-a", "main", f.repo, wsRoot)
	f.discoverFunc(ws)
	stranded := data.NewWorkspace("feature-a", "feature-a", "main", f.repo, filepath.Join(f.root, "alpha", "feature-a"))
	if err := f.store.Save(stranded); err != nil {
		t.Fatalf("save stranded record: %v", err)
	}

	msg := runRenameCmd(t, f.svc.RenameProject(data.NewProjectNamed("beta", f.repo), "beta"))
	renamed := asProjectRenamed(t, msg)
	if renamed.Err != nil || renamed.Failed != 0 || renamed.Moved != 1 {
		t.Fatalf("same-name retry must rebind the stranded record: %+v", renamed)
	}
	if len(*f.moves) != 0 {
		t.Fatalf("record-only reconciliation moves nothing: %v", *f.moves)
	}
	roots := f.savedRoots()
	if !roots[wsRoot] {
		t.Fatalf("stranded record must claim the live root: %v", roots)
	}
}

func TestRenameProjectChainRenameCarriesStrandedRecord(t *testing.T) {
	t.Parallel()
	f := newRenameFixture(t)
	// Two renames deep: the worktree sits in beta's container while its
	// record is still stranded in the retired alpha container. Renaming
	// beta→gamma must move the worktree and carry the stranded record to
	// gamma's container — not strand it a third time.
	f.registry.EntriesFunc = func() ([]data.RegistryEntry, error) {
		return []data.RegistryEntry{{Name: "beta", Path: f.repo}}, nil
	}
	wsRoot := filepath.Join(f.root, "beta", "feature-a")
	if err := os.MkdirAll(wsRoot, 0o755); err != nil {
		t.Fatalf("mkdir worktree: %v", err)
	}
	ws := data.NewWorkspace("feature-a", "feature-a", "main", f.repo, wsRoot)
	f.discoverFunc(ws)
	stranded := data.NewWorkspace("feature-a", "feature-a", "main", f.repo, filepath.Join(f.root, "alpha", "feature-a"))
	if err := f.store.Save(stranded); err != nil {
		t.Fatalf("save stranded record: %v", err)
	}

	msg := runRenameCmd(t, f.svc.RenameProject(data.NewProjectNamed("beta", f.repo), "gamma"))
	renamed := asProjectRenamed(t, msg)
	if renamed.Err != nil || renamed.Failed != 0 || renamed.Moved != 1 {
		t.Fatalf("chain rename must move the worktree and its record: %+v", renamed)
	}
	dest := filepath.Join(f.root, "gamma", "feature-a")
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("worktree must reach gamma's container: %v", err)
	}
	roots := f.savedRoots()
	if !roots[dest] {
		t.Fatalf("stranded record must follow to gamma's container: %v", roots)
	}
}

func TestRenameProjectRecordlessWorktreeDoesNotStealNeighborsRecord(t *testing.T) {
	t.Parallel()
	f := newRenameFixture(t)
	// A recorded workspace "w" whose scripts are running (skipped by the
	// migration), and a recordless worktree with the same leaf under an
	// unclaimed container — both migration sources, but the record belongs
	// to the busy worktree. The recordless sibling must move without
	// inheriting the neighbor's identity.
	busy := f.addWorktree(t, "w")
	scratchRoot := filepath.Join(f.root, "scratch", "w")
	if err := os.MkdirAll(scratchRoot, 0o755); err != nil {
		t.Fatalf("mkdir recordless worktree: %v", err)
	}
	plain := data.NewWorkspace("w", "w", "main", f.repo, scratchRoot)
	f.discoverFunc(plain, busy)
	f.svc.scriptsRunning = func(ws *data.Workspace) bool {
		return data.SamePath(ws.Root, busy.Root)
	}

	msg := runRenameCmd(t, f.svc.RenameProject(f.project, "gamma"))
	renamed := asProjectRenamed(t, msg)
	if renamed.Err != nil || renamed.Failed != 0 || renamed.Skipped != 1 || renamed.Moved != 1 {
		t.Fatalf("recordless sibling moves, busy worktree skips: %+v", renamed)
	}
	if _, err := os.Stat(filepath.Join(f.root, "gamma", "w")); err != nil {
		t.Fatalf("the recordless sibling itself must move: %v", err)
	}
	roots := f.savedRoots()
	if !roots[busy.Root] {
		t.Fatalf("the busy workspace's record must stay with its worktree: %v", roots)
	}
	if roots[filepath.Join(f.root, "gamma", "w")] {
		t.Fatalf("the recordless sibling must not inherit the busy workspace's record: %v", roots)
	}
}

func TestRenameProjectContestedLeafDefersRecordReconciliation(t *testing.T) {
	t.Parallel()
	f := newRenameFixture(t)
	// A recordless same-leaf sibling collides with the worktree already
	// sitting at the destination: the collision is reported loudly, and
	// with two same-named worktrees the code cannot tell whose record a
	// dead spelling is — the stranded record is left for a retry after the
	// user renames one of them, never silently attached to either.
	atDest := filepath.Join(f.root, "gamma", "w")
	if err := os.MkdirAll(atDest, 0o755); err != nil {
		t.Fatalf("mkdir worktree: %v", err)
	}
	ws := data.NewWorkspace("w", "w", "main", f.repo, atDest)
	strandedRoot := filepath.Join(f.root, "alpha", "w")
	stranded := data.NewWorkspace("w", "w", "main", f.repo, strandedRoot)
	if err := f.store.Save(stranded); err != nil {
		t.Fatalf("save stranded record: %v", err)
	}
	scratchRoot := filepath.Join(f.root, "scratch", "w")
	if err := os.MkdirAll(scratchRoot, 0o755); err != nil {
		t.Fatalf("mkdir sibling: %v", err)
	}
	sibling := data.NewWorkspace("w", "w", "main", f.repo, scratchRoot)
	f.discoverFunc(sibling, ws)

	msg := runRenameCmd(t, f.svc.RenameProject(f.project, "gamma"))
	renamed := asProjectRenamed(t, msg)
	if renamed.Err == nil || renamed.Failed != 1 {
		t.Fatalf("the sibling's destination collision must fail loudly: %+v", renamed)
	}
	if renamed.Moved != 0 {
		t.Fatalf("a contested leaf reconciles no record: %+v", renamed)
	}
	roots := f.savedRoots()
	if !roots[strandedRoot] {
		t.Fatalf("the stranded record must wait for disambiguation, not attach to either worktree: %v", roots)
	}
	if roots[atDest] {
		t.Fatalf("the record must not reach the contested destination: %v", roots)
	}
}

func TestRenameProjectRemovedWorktreeRecordDoesNotFollowSiblingToDestination(t *testing.T) {
	t.Parallel()
	f := newRenameFixture(t)
	// Out-of-band removal plus a recordless same-leaf sibling in an
	// unclaimed container, sibling first in discovery: the sibling moves,
	// but the removed worktree's record must not follow it to the
	// destination — with two same-named worktrees, the directory that lands
	// there cannot be assumed to be the removed one's own.
	owner := f.addWorktree(t, "w")
	if err := os.RemoveAll(owner.Root); err != nil {
		t.Fatalf("remove owner worktree: %v", err)
	}
	scratchRoot := filepath.Join(f.root, "scratch", "w")
	if err := os.MkdirAll(scratchRoot, 0o755); err != nil {
		t.Fatalf("mkdir sibling: %v", err)
	}
	sibling := data.NewWorkspace("w", "w", "main", f.repo, scratchRoot)
	f.discoverFunc(sibling, owner) // sibling first — the hostile order

	msg := runRenameCmd(t, f.svc.RenameProject(f.project, "gamma"))
	renamed := asProjectRenamed(t, msg)
	if renamed.Err == nil || renamed.Failed != 1 {
		t.Fatalf("the removed worktree's contested destination must fail loudly: %+v", renamed)
	}
	if renamed.Moved != 1 {
		t.Fatalf("the recordless sibling still moves: %+v", renamed)
	}
	roots := f.savedRoots()
	if !roots[owner.Root] {
		t.Fatalf("the removed worktree's record must stay with its stale registration: %v", roots)
	}
}

func TestRenameProjectRecordlessWorktreeDoesNotTakeContestedStrandedRecord(t *testing.T) {
	t.Parallel()
	f := newRenameFixture(t)
	// The normal branch's contested gate: a recordless worktree in the old
	// managed container and a same-leaf sibling whose record is stranded at
	// a dead spelling — the recordless one must move without inheriting the
	// stranded record, whichever order discovery reports. Recordless-first
	// is the hostile order.
	managedRoot := filepath.Join(f.root, f.project.Name, "w")
	if err := os.MkdirAll(managedRoot, 0o755); err != nil {
		t.Fatalf("mkdir worktree: %v", err)
	}
	plain := data.NewWorkspace("w", "w", "main", f.repo, managedRoot)
	strandedRoot := filepath.Join(f.root, "alpha", "w")
	stranded := data.NewWorkspace("w", "w", "main", f.repo, strandedRoot)
	if err := f.store.Save(stranded); err != nil {
		t.Fatalf("save stranded record: %v", err)
	}
	scratchRoot := filepath.Join(f.root, "scratch", "w")
	if err := os.MkdirAll(scratchRoot, 0o755); err != nil {
		t.Fatalf("mkdir sibling: %v", err)
	}
	sibling := data.NewWorkspace("w", "w", "main", f.repo, scratchRoot)
	f.discoverFunc(plain, sibling) // recordless first — the hostile order

	msg := runRenameCmd(t, f.svc.RenameProject(f.project, "gamma"))
	renamed := asProjectRenamed(t, msg)
	if renamed.Err == nil || renamed.Failed != 1 {
		t.Fatalf("the sibling's destination collision must fail loudly: %+v", renamed)
	}
	if renamed.Moved != 1 {
		t.Fatalf("the recordless worktree still moves: %+v", renamed)
	}
	roots := f.savedRoots()
	if !roots[strandedRoot] {
		t.Fatalf("the stranded record must stay at its dead spelling: %v", roots)
	}
	if roots[filepath.Join(f.root, "gamma", "w")] {
		t.Fatalf("no record may follow the recordless worktree to the contested destination: %v", roots)
	}
}
