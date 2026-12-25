package workspacesvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/testutil"
)

func stubRepositoryProbe(t *testing.T, isRepo bool, err error) {
	t.Helper()
	orig := probeGitRepository
	probeGitRepository = func(string) (bool, error) { return isRepo, err }
	t.Cleanup(func() { probeGitRepository = orig })
}

// unprovenRepoFixture is a registered project with a stored primary checkout,
// one live workspace, one shelf, and one workspace whose delete was interrupted
// after its worktree went away.
func unprovenRepoFixture(t *testing.T) (*Service, *data.WorkspaceStore, map[string]*data.Workspace) {
	t.Helper()
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	managed := filepath.Join(root, "workspaces")
	store := data.NewWorkspaceStore(filepath.Join(root, "metadata"))
	records := map[string]*data.Workspace{
		"primary": data.NewWorkspace("repo", "trunk", "", repo, repo),
		"feat":    data.NewWorkspace("feat", "feat", "main", repo, filepath.Join(managed, "repo", "feat")),
		"shelf":   data.NewWorkspace("shelf", "shelf", "main", repo, filepath.Join(managed, "repo", "shelf")),
		"doomed":  data.NewWorkspace("doomed", "doomed", "main", repo, filepath.Join(managed, "repo", "doomed")),
	}
	records["shelf"].Archived = true
	records["shelf"].Shelved = true
	for _, dir := range []string{repo, records["feat"].Root} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, ws := range records {
		if err := store.Save(ws); err != nil {
			t.Fatalf("Save(%s): %v", name, err)
		}
	}
	if err := store.MarkDeleting(records["doomed"].ID()); err != nil {
		t.Fatal(err)
	}
	registry := &testutil.FakeProjectRegistry{ProjectsFunc: func() ([]string, error) { return []string{repo}, nil }}
	svc := New(registry, store, nil, managed)
	svc.gitOps = &testutil.FakeGitOps{DeleteBranchFunc: func(_, branch string) error {
		t.Errorf("deleted branch %s in a repo git could not read", branch)
		return nil
	}}
	return svc, store, records
}

// TestLoadProjects_ProbeErrorKeepsProjectVisible: a git too slow to answer must
// not make a registered project vanish, and must not authorize anything
// destructive in it either.
func TestLoadProjects_ProbeErrorKeepsProjectVisible(t *testing.T) {
	svc, store, records := unprovenRepoFixture(t)
	stubRepositoryProbe(t, false, context.DeadlineExceeded)

	loaded, ok := svc.LoadProjects(2)().(messages.ProjectsLoaded)
	if !ok || len(loaded.Projects) != 1 {
		t.Fatalf("LoadProjects = %+v, want the one project", loaded)
	}
	project := loaded.Projects[0]
	branches := map[string]string{}
	for _, ws := range project.Workspaces {
		branches[ws.Name] = ws.Branch
	}
	if branches["repo"] != "trunk" || branches["feat"] != "feat" {
		t.Fatalf("workspaces = %v, want the stored primary and feat", branches)
	}
	if len(project.ShelvedWorkspaces) != 1 {
		t.Fatalf("shelved = %d, want 1", len(project.ShelvedWorkspaces))
	}
	if !store.IsDeleting(records["doomed"].ID()) {
		t.Fatal("the interrupted delete must wait for a repo git can read")
	}
}

// TestLoadProjects_ProvenNonRepositoryIsSkipped keeps the other half: a
// definite no still hides the project.
func TestLoadProjects_ProvenNonRepositoryIsSkipped(t *testing.T) {
	svc, _, _ := unprovenRepoFixture(t)
	stubRepositoryProbe(t, false, nil)
	loaded, ok := svc.LoadProjects(2)().(messages.ProjectsLoaded)
	if !ok || len(loaded.Projects) != 0 {
		t.Fatalf("LoadProjects = %+v, want no projects", loaded)
	}
}

// TestRescanWorkspaces_ProbeErrorArchivesNothing uses a real repo in which
// "missing" is a genuinely vanished worktree, so a rescan that ran past the
// failed probe would archive it.
func TestRescanWorkspaces_ProbeErrorArchivesNothing(t *testing.T) {
	repo := testutil.InitRepo(t)
	managed := t.TempDir()
	store := data.NewWorkspaceStore(t.TempDir())
	ws := data.NewWorkspace("missing", "missing", "main", repo, filepath.Join(managed, "repo", "missing"))
	if err := store.Save(ws); err != nil {
		t.Fatal(err)
	}
	registry := &testutil.FakeProjectRegistry{ProjectsFunc: func() ([]string, error) { return []string{repo}, nil }}
	svc := New(registry, store, nil, managed)
	archived := func() bool {
		t.Helper()
		loaded, err := store.Load(ws.ID())
		if err != nil {
			t.Fatal(err)
		}
		return loaded.Archived
	}

	t.Run("unproven", func(t *testing.T) {
		stubRepositoryProbe(t, false, context.DeadlineExceeded)
		_ = svc.RescanWorkspaces()()
		if archived() {
			t.Fatal("a rescan that could not check the repo archived a workspace")
		}
	})
	t.Run("control", func(t *testing.T) {
		_ = svc.RescanWorkspaces()()
		if !archived() {
			t.Fatal("control rescan did not archive the vanished workspace")
		}
	})
}

func TestAddProject_ProbeErrorReportsCause(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	stubRepositoryProbe(t, false, context.DeadlineExceeded)
	registry := &testutil.FakeProjectRegistry{AddProjectFunc: func(string) error {
		t.Error("an unchecked path must not be registered")
		return nil
	}}
	msg, ok := New(registry, nil, nil, t.TempDir()).AddProject(repo)().(messages.Error)
	if !ok {
		t.Fatal("AddProject must report an error")
	}
	if !errors.Is(msg.Err, context.DeadlineExceeded) || !strings.Contains(msg.Err.Error(), "could not check") {
		t.Fatalf("error = %v, want \"could not check\" with the cause", msg.Err)
	}
}

// TestPrependPrimaryCheckout_BranchReadFailure: with the branch unreadable the
// stored primary is shown as stored, and nothing is written — a made-up or
// empty branch in the record would outlive the failure.
func TestPrependPrimaryCheckout_BranchReadFailure(t *testing.T) {
	t.Parallel()
	repo := t.TempDir() // not a git repository, so the branch read fails
	project := &data.Project{Name: "renamed", Path: repo}
	others := []data.Workspace{*data.NewWorkspace("feat", "feat", "main", repo, "/elsewhere/feat")}

	t.Run("stored record", func(t *testing.T) {
		store := data.NewWorkspaceStore(t.TempDir())
		primary := data.NewWorkspace("repo", "trunk", "", repo, repo)
		primary.OpenTabs = []data.TabInfo{{Name: "work"}}
		if err := store.Save(primary); err != nil {
			t.Fatal(err)
		}
		out := New(nil, store, nil, t.TempDir()).prependPrimaryCheckout(project, others)
		if len(out) != 2 || !out[0].IsPrimaryCheckout() {
			t.Fatalf("rows = %+v, want the stored primary first", out)
		}
		if out[0].Branch != "trunk" || len(out[0].OpenTabs) != 1 || out[0].ProjectName != "renamed" {
			t.Fatalf("primary = %+v, want the stored branch and tabs", out[0])
		}
	})
	t.Run("no record", func(t *testing.T) {
		store := data.NewWorkspaceStore(t.TempDir())
		out := New(nil, store, nil, t.TempDir()).prependPrimaryCheckout(project, others)
		if len(out) != 1 {
			t.Fatalf("rows = %+v, want no invented primary", out)
		}
		if ids, err := store.List(); err != nil || len(ids) != 0 {
			t.Fatalf("records = %v, %v; want none written", ids, err)
		}
	})
}
