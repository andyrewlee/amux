package workspacesvc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/testutil"
)

// shelfSafetyHarness is a service whose managed root is reached through a
// symlink, with creates that succeed on disk.
func shelfSafetyHarness(t *testing.T) (svc *Service, project *data.Project, store *data.WorkspaceStore, managed, realManaged string, creates *int) {
	t.Helper()
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	realManaged = filepath.Join(root, "real")
	for _, dir := range []string{repo, realManaged} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	managed = filepath.Join(root, "link")
	if err := os.Symlink(realManaged, managed); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	store = data.NewWorkspaceStore(filepath.Join(root, "metadata"))
	creates = new(int)
	svc = New(nil, store, nil, managed)
	svc.gitOps = &testutil.FakeGitOps{CreateWorkspaceFunc: func(_, workspacePath, _, _ string) (bool, error) {
		*creates++
		return false, os.MkdirAll(filepath.Join(workspacePath, ".git"), 0o700)
	}}
	return svc, data.NewProject(repo), store, managed, realManaged, creates
}

// TestCreateWorkspace_RefusesShelvedName: creating over a shelf would attach to
// its kept branch and then replace its record.
func TestCreateWorkspace_RefusesShelvedName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		label    string
		resolved bool // stored under the spelling git reports, not the configured one
		want     string
	}{
		{"same spelling", "feat", false, `"feat" belongs to a shelved workspace; restore or delete it first`},
		{"root stored through the resolved path", "feat", true, `"feat" belongs to a shelved workspace; restore or delete it first`},
		{"renamed shelf", "Login rework", false, `now called "Login rework"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, project, store, managed, realManaged, creates := shelfSafetyHarness(t)
			parent := managed
			if tc.resolved {
				parent = realManaged
			}
			shelf := data.NewWorkspace(tc.label, "feat", "main", project.Path, filepath.Join(parent, project.Name, "feat"))
			shelf.Archived = true
			shelf.Shelved = true
			shelf.Env = map[string]string{"TOKEN": "kept"}
			if err := store.Save(shelf); err != nil {
				t.Fatal(err)
			}

			failed, ok := svc.CreateWorkspace(project, "feat", "main")().(messages.WorkspaceCreateFailed)
			if !ok {
				t.Fatal("create over a shelved name must fail")
			}
			if !strings.Contains(failed.Err.Error(), tc.want) {
				t.Fatalf("error = %q, want it to contain %q", failed.Err, tc.want)
			}
			if *creates != 0 {
				t.Fatal("git ran before the shelf check")
			}
			kept, err := store.Load(shelf.ID())
			if err != nil || !kept.Shelved || kept.Env["TOKEN"] != "kept" {
				t.Fatalf("shelved record = %+v, %v; want it untouched", kept, err)
			}
		})
	}
}

// TestCreateWorkspace_AllowsNonShelvedLeftover: an accidental archive (its
// worktree vanished) does not reserve the name.
func TestCreateWorkspace_AllowsNonShelvedLeftover(t *testing.T) {
	t.Parallel()
	svc, project, store, managed, _, creates := shelfSafetyHarness(t)
	leftover := data.NewWorkspace("feat", "feat", "main", project.Path, filepath.Join(managed, project.Name, "feat"))
	leftover.Archived = true
	if err := store.Save(leftover); err != nil {
		t.Fatal(err)
	}
	if msg, ok := svc.CreateWorkspace(project, "feat", "main")().(messages.WorkspaceCreated); !ok {
		t.Fatalf("create over a leftover = %+v, want WorkspaceCreated", msg)
	}
	if *creates != 1 {
		t.Fatalf("creates = %d, want 1", *creates)
	}
}

// TestCreateWorkspace_RefusesWhenShelfUnknown: if the records cannot be listed
// the name may be a shelf's, so the create stops.
func TestCreateWorkspace_RefusesWhenShelfUnknown(t *testing.T) {
	t.Parallel()
	listErr := errors.New("metadata unreadable")
	store := &testutil.FakeWorkspaceStore{
		ListByRepoIncludingArchivedFunc: func(string) ([]*data.Workspace, error) { return nil, listErr },
	}
	svc := New(nil, store, nil, t.TempDir())
	svc.gitOps = &testutil.FakeGitOps{CreateWorkspaceFunc: func(_, _, _, _ string) (bool, error) {
		t.Error("git ran without knowing whether the name is shelved")
		return false, nil
	}}
	failed, ok := svc.CreateWorkspace(data.NewProject(t.TempDir()), "feat", "main")().(messages.WorkspaceCreateFailed)
	if !ok || !errors.Is(failed.Err, listErr) {
		t.Fatalf("create = %+v, want the listing failure", failed)
	}
}

// TestShelveWorkspace_RefusesWithoutBranch: restore is attach-only, so shelving
// a record with no branch would be a delete that calls itself a shelve. The
// stored record decides, whatever the caller's snapshot says.
func TestShelveWorkspace_RefusesWithoutBranch(t *testing.T) {
	t.Parallel()
	for _, snapshotBranch := range []string{"", "stale"} {
		t.Run("snapshot branch "+snapshotBranch, func(t *testing.T) {
			svc, project, ws, store := newShelveHarness(t, &testutil.FakeGitOps{RemoveWorkspaceFunc: func(_, _ string) error {
				t.Error("removed the worktree of a workspace that cannot be restored")
				return nil
			}})
			ws.Branch = ""
			if err := store.Save(ws); err != nil {
				t.Fatal(err)
			}
			ws.Branch = snapshotBranch
			failed, ok := svc.ShelveWorkspace(project, ws)().(messages.WorkspaceShelveFailed)
			if !ok || !errors.Is(failed.Err, errShelveWithoutBranch) {
				t.Fatalf("shelve = %+v, want errShelveWithoutBranch", failed)
			}
			loaded, err := store.Load(ws.MetadataID())
			if err != nil || loaded.Shelved || loaded.Archived {
				t.Fatalf("record = %+v, %v; want it still live", loaded, err)
			}
		})
	}
}
