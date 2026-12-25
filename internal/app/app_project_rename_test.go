package app

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/andyrewlee/amux/internal/app/bulkops"
	"github.com/andyrewlee/amux/internal/app/workspacesvc"
	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/testutil"
	"github.com/andyrewlee/amux/internal/ui/common"
)

func newRenameTestApp(t *testing.T, rename func(path, newName string) error) (*App, *testutil.FakeProjectRegistry) {
	t.Helper()
	registry := &testutil.FakeProjectRegistry{RenameProjectFunc: rename}
	app := newBulkTestApp()
	app.workspaceService = workspacesvc.New(registry, data.NewWorkspaceStore(t.TempDir()), nil, t.TempDir())
	return app, registry
}

// opsOnTarget are the four workspace operations a rename excludes.
func opsOnTarget(app *App) map[string]func(bulkops.Target) []tea.Cmd {
	return map[string]func(bulkops.Target) []tea.Cmd{
		"create": func(target bulkops.Target) []tea.Cmd {
			return app.handleCreateWorkspace(messages.CreateWorkspace{Project: target.Project, Name: target.Workspace.Name, Base: "main", Assistant: "claude"})
		},
		"restore": func(target bulkops.Target) []tea.Cmd {
			return app.handleRestoreWorkspace(messages.RestoreWorkspace{Project: target.Project, Workspace: target.Workspace})
		},
		"shelve": func(target bulkops.Target) []tea.Cmd {
			return app.handleShelveWorkspace(messages.ShelveWorkspace{Project: target.Project, Workspace: target.Workspace})
		},
		"delete": func(target bulkops.Target) []tea.Cmd {
			return app.handleDeleteWorkspace(messages.DeleteWorkspace{Project: target.Project, Workspace: target.Workspace})
		},
	}
}

func otherProjectTarget(name string) bulkops.Target {
	target := makeBulkTarget(name)
	target.Project = &data.Project{Name: "other", Path: "/other"}
	target.Workspace.Repo = "/other"
	target.Workspace.Root = "/other/.amux/workspaces/" + name
	target.MarkID = string(target.Workspace.MetadataID())
	return target
}

func toastText(app *App) string { return ansi.Strip(app.toast.View()) }

// TestProjectRename_RefusedWhileWorkspaceOperationRuns: every operation blocks
// a rename of its own project, and only of its own.
func TestProjectRename_RefusedWhileWorkspaceOperationRuns(t *testing.T) {
	for _, name := range []string{"create", "restore", "shelve", "delete"} {
		t.Run(name, func(t *testing.T) {
			app, _ := newRenameTestApp(t, nil)
			target := makeBulkTarget("feature")
			if cmds := opsOnTarget(app)[name](target); len(cmds) == 0 {
				t.Fatalf("%s was not admitted", name)
			}

			app.renameProject(target.Project, "renamed")
			if app.projectRenameInFlight(target.Project) {
				t.Fatalf("rename started while a %s was in flight", name)
			}
			if got := toastText(app); !strings.Contains(got, "Cannot rename repo") {
				t.Fatalf("toast = %q, want the refusal", got)
			}

			other := otherProjectTarget("x").Project
			app.renameProject(other, "renamed")
			if !app.projectRenameInFlight(other) {
				t.Fatalf("a %s in one project blocked another project's rename", name)
			}
		})
	}
}

// TestProjectRename_RefusedWhileBulkRestoreQueued: a queued member holds no
// lifecycle mark, so the batch itself has to block the rename until it ends.
func TestProjectRename_RefusedWhileBulkRestoreQueued(t *testing.T) {
	app, _ := newRenameTestApp(t, nil)
	head, queued := otherProjectTarget("head"), makeBulkTarget("queued")
	dialogResultBulkRestoreWorkspace(app, common.DialogResult{Confirmed: true}, dialogContext{bulkTargets: []bulkops.Target{head, queued}})
	if app.bulk.HeadID() != head.MarkID {
		t.Fatalf("batch head = %q, want %q", app.bulk.HeadID(), head.MarkID)
	}

	app.renameProject(queued.Project, "renamed")
	if app.projectRenameInFlight(queued.Project) {
		t.Fatal("rename started while a restore in its project was queued")
	}

	for _, target := range []bulkops.Target{head, queued} {
		app.handleWorkspaceRestoreFailed(messages.WorkspaceRestoreFailed{Project: target.Project, Workspace: target.Workspace, Err: errors.New("no branch")})
	}
	if app.bulk.Active() {
		t.Fatal("batch did not drain")
	}
	app.renameProject(queued.Project, "renamed")
	if !app.projectRenameInFlight(queued.Project) {
		t.Fatal("rename still refused after the batch ended")
	}
}

// TestProjectRename_RefusesWorkspaceOperations is the other direction, through
// the per-row handlers.
func TestProjectRename_RefusesWorkspaceOperations(t *testing.T) {
	for _, name := range []string{"create", "restore", "shelve", "delete"} {
		t.Run(name, func(t *testing.T) {
			app, _ := newRenameTestApp(t, nil)
			target := makeBulkTarget("feature")
			if cmd := app.renameProject(target.Project, "renamed"); cmd == nil {
				t.Fatal("rename was not admitted")
			}

			ops := opsOnTarget(app)
			ops[name](target)
			if app.lifecycle.repoOperationInFlight(target.Project.Path) {
				t.Fatalf("%s started while its project was being renamed", name)
			}
			if got := toastText(app); !strings.Contains(got, "repo is being renamed") {
				t.Fatalf("toast = %q, want the refusal", got)
			}

			ops[name](otherProjectTarget("feature"))
			if !app.lifecycle.repoOperationInFlight("/other") {
				t.Fatalf("a rename in one project blocked another project's %s", name)
			}
		})
	}
}

// TestProjectRename_BulkBatchDoesNotStall: the refusal toast must not reach the
// bulk driver, which would wait for a completion that never comes.
func TestProjectRename_BulkBatchDoesNotStall(t *testing.T) {
	app, _ := newRenameTestApp(t, nil)
	renaming, other := makeBulkTarget("a"), otherProjectTarget("b")
	app.renameProject(renaming.Project, "renamed")

	dialogResultBulkRestoreWorkspace(app, common.DialogResult{Confirmed: true}, dialogContext{bulkTargets: []bulkops.Target{renaming, other}})
	if app.bulk.HeadID() != other.MarkID {
		t.Fatalf("batch head = %q, want the other project's workspace %q", app.bulk.HeadID(), other.MarkID)
	}
	if _, _, failed := app.bulk.Counters(); failed != 1 {
		t.Fatalf("failed = %d, want the skipped workspace counted once", failed)
	}
}

// TestProjectRename_ReleasedOnEveryOutcome drives the command's result through
// Update: whatever the rename ends in, the project accepts operations again.
func TestProjectRename_ReleasedOnEveryOutcome(t *testing.T) {
	outcomes := map[string]struct {
		rename  func(path, newName string) error
		wantErr string
	}{
		"renamed": {},
		"refused": {rename: func(string, string) error { return errors.New("name taken") }, wantErr: "name taken"},
		"panic":   {rename: func(string, string) error { panic("injected panic") }, wantErr: "injected panic"},
	}
	for name, tc := range outcomes {
		t.Run(name, func(t *testing.T) {
			app, _ := newRenameTestApp(t, tc.rename)
			project := &data.Project{Name: "repo", Path: t.TempDir()}

			cmd := app.renameProject(project, "renamed")
			if cmd == nil || !app.projectRenameInFlight(project) {
				t.Fatal("rename was not admitted")
			}
			app.renameProject(project, "again")
			if got := toastText(app); !strings.Contains(got, "already being renamed") {
				t.Fatalf("toast = %q, want a second rename refused", got)
			}

			var cmds []tea.Cmd
			if msg := cmd(); !app.updateWorkspaceLifecycleMsg(msg, &cmds) {
				t.Fatalf("result %T was not dispatched", msg)
			}
			if app.projectRenameInFlight(project) {
				t.Fatal("the rename's mark outlived it")
			}
			if tc.wantErr != "" && (app.err == nil || !strings.Contains(app.err.Error(), tc.wantErr)) {
				t.Fatalf("app.err = %v, want %q", app.err, tc.wantErr)
			}
		})
	}
}
