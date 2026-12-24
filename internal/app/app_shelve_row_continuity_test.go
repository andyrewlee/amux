package app

import (
	"testing"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/ui/dashboard"
)

// These tests pin row continuity: a workspace being shelved or restored keeps
// exactly one dashboard row through every projects reload, so the cursor stays
// on it. A gap would drop the cursor onto the project row, where the user's
// next Enter or D acts on the project instead of the workspace.

func shelveContinuityApp(t *testing.T) (*App, *data.Workspace, *data.Project) {
	t.Helper()
	app := lifecycleTestApp(t)
	ws, project := lifecycleTestWorkspace()
	app.projects = []data.Project{projectHolding(project, []data.Workspace{*ws}, nil)}
	app.dashboard.SetProjects(app.projects)
	app.dashboard.SelectWorkspace(string(ws.ID()))
	return app, ws, project
}

func projectHolding(project *data.Project, live, shelved []data.Workspace) data.Project {
	p := *project
	p.Workspaces, p.ShelvedWorkspaces = live, shelved
	return p
}

func shelvedCopy(ws *data.Workspace) data.Workspace {
	shelved := *ws
	shelved.Archived, shelved.Shelved = true, true
	return shelved
}

// reload applies a projects load carrying the next token.
func reload(app *App, p data.Project) {
	token := app.lifecycle.projectsLoadToken + 1
	app.lifecycle.projectsLoadToken = token
	app.handleProjectsLoaded(messages.ProjectsLoaded{Projects: []data.Project{p}, LoadToken: int(token)})
}

func requireCursorOn(t *testing.T, app *App, ws *data.Workspace, want dashboard.RowType, when string) {
	t.Helper()
	row := app.dashboard.SelectedRow()
	if row == nil || row.Type != want || row.Workspace == nil || row.Workspace.Root != ws.Root {
		t.Fatalf("%s: cursor on %+v, want row type %v for %s", when, row, want, ws.Root)
	}
	if want == dashboard.RowShelved && (!row.Workspace.Shelved || !row.Workspace.Archived) {
		t.Fatalf("%s: shelved row is not restorable: %+v", when, row.Workspace)
	}
	if n := len(app.projects[0].Workspaces) + len(app.projects[0].ShelvedWorkspaces); n != 1 {
		t.Fatalf("%s: workspace has %d records, want 1", when, n)
	}
}

func TestShelveKeepsCursorOnWorkspaceRow(t *testing.T) {
	app, ws, project := shelveContinuityApp(t)
	live := projectHolding(project, []data.Workspace{*ws}, nil)
	shelved := projectHolding(project, nil, []data.Workspace{shelvedCopy(ws)})

	app.handleShelveWorkspace(messages.ShelveWorkspace{Project: project, Workspace: ws})
	// Snapshots read before the shelve persisted still list the workspace live.
	for range 3 {
		reload(app, live)
		requireCursorOn(t, app, ws, dashboard.RowShelved, "stale reload mid-shelve")
	}

	stale := app.lifecycle.projectsLoadToken + 1
	app.lifecycle.projectsLoadToken = stale
	app.handleWorkspaceShelved(messages.WorkspaceShelved{Workspace: ws, WorkspaceIDs: []string{string(ws.ID())}})
	requireCursorOn(t, app, ws, dashboard.RowShelved, "shelve finished, reload pending")

	app.handleProjectsLoaded(messages.ProjectsLoaded{Projects: []data.Project{live}, LoadToken: int(stale)})
	requireCursorOn(t, app, ws, dashboard.RowShelved, "stale reload after shelve")

	reload(app, shelved)
	requireCursorOn(t, app, ws, dashboard.RowShelved, "reload carrying the shelf")
}

// The common case: no reload lands before the shelve finishes.
func TestShelveMovesLoadedRowToShelfImmediately(t *testing.T) {
	app, ws, project := shelveContinuityApp(t)
	app.handleShelveWorkspace(messages.ShelveWorkspace{Project: project, Workspace: ws})
	requireCursorOn(t, app, ws, dashboard.RowWorkspace, "shelve in flight")
	app.handleWorkspaceShelved(messages.WorkspaceShelved{Workspace: ws, WorkspaceIDs: []string{string(ws.ID())}})
	requireCursorOn(t, app, ws, dashboard.RowShelved, "shelve finished")
}

func TestFailedShelveReturnsRowToLive(t *testing.T) {
	app, ws, project := shelveContinuityApp(t)
	live := projectHolding(project, []data.Workspace{*ws}, nil)
	app.handleShelveWorkspace(messages.ShelveWorkspace{Project: project, Workspace: ws})
	reload(app, live)
	app.handleWorkspaceShelveFailed(messages.WorkspaceShelveFailed{Workspace: ws})
	reload(app, live)
	requireCursorOn(t, app, ws, dashboard.RowWorkspace, "reload after failed shelve")
}

func TestRestoreKeepsCursorOnWorkspaceRow(t *testing.T) {
	app, ws, project := shelveContinuityApp(t)
	live := projectHolding(project, []data.Workspace{*ws}, nil)
	record := shelvedCopy(ws)
	reload(app, projectHolding(project, nil, []data.Workspace{record}))

	app.handleRestoreWorkspace(messages.RestoreWorkspace{Project: project, Workspace: &record})
	// The record goes live in the store before the result message arrives.
	for range 3 {
		reload(app, live)
		requireCursorOn(t, app, ws, dashboard.RowShelved, "reload mid-restore")
	}
	app.handleWorkspaceRestored(messages.WorkspaceRestored{Workspace: &record})
	reload(app, live)
	requireCursorOn(t, app, ws, dashboard.RowWorkspace, "reload after restore")
}

// Deleting must not leave a record behind on either list, nor may a reload
// that started before the delete bring one back.
func TestDeleteDropsLiveAndShelvedRows(t *testing.T) {
	for _, shelved := range []bool{false, true} {
		app, ws, project := shelveContinuityApp(t)
		live := projectHolding(project, []data.Workspace{*ws}, nil)
		if shelved {
			reload(app, projectHolding(project, nil, []data.Workspace{shelvedCopy(ws)}))
		}
		app.handleDeleteWorkspace(messages.DeleteWorkspace{Project: project, Workspace: ws})
		stale := app.lifecycle.projectsLoadToken + 1
		app.lifecycle.projectsLoadToken = stale
		app.handleWorkspaceDeleted(messages.WorkspaceDeleted{Workspace: ws, WorkspaceIDs: []string{string(ws.ID())}})
		app.handleProjectsLoaded(messages.ProjectsLoaded{Projects: []data.Project{live}, LoadToken: int(stale)})
		if p := app.projects[0]; len(p.Workspaces) != 0 || len(p.ShelvedWorkspaces) != 0 {
			t.Fatalf("shelved=%v: deleted workspace still loaded: %+v", shelved, p)
		}
	}
}
