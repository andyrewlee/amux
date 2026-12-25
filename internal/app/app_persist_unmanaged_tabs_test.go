package app

import (
	"testing"

	"github.com/andyrewlee/amux/internal/app/workspacesvc"
	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/ui/center"
)

// TestPersist_KeepsTabsOfWorkspaceCenterNeverLoaded covers both save paths: a
// workspace the center pane has no tab state for keeps the tabs it has on
// record, in memory and on disk.
func TestPersist_KeepsTabsOfWorkspaceCenterNeverLoaded(t *testing.T) {
	saves := map[string]func(*testing.T, *App){
		"shutdown": func(_ *testing.T, app *App) { app.persistAllWorkspacesNow() },
		"debounce": func(t *testing.T, app *App) {
			if cmd := app.handlePersistDebounce(persistDebounceMsg{token: app.lifecycle.persistToken}); cmd != nil {
				if msg := cmd(); msg != nil {
					t.Fatalf("save reported %T", msg)
				}
			}
		},
	}
	for name, save := range saves {
		t.Run(name, func(t *testing.T) {
			ws := data.NewWorkspace("feature", "feature", "main", "/repo", "/repo/feature")
			ws.OpenTabs = []data.TabInfo{{Name: "agent", Assistant: "claude"}}
			store := data.NewWorkspaceStore(t.TempDir())
			if err := store.Save(ws); err != nil {
				t.Fatalf("seed workspace: %v", err)
			}
			wsID := string(ws.ID())

			app := &App{
				center:           center.New(nil),
				workspaceService: workspacesvc.New(nil, store, nil, ""),
				projects:         []data.Project{{Name: "repo", Path: "/repo", Workspaces: []data.Workspace{*ws}}},
				lifecycle:        newWorkspaceLifecycleState(),
			}
			app.lifecycle.persistToken = 1
			app.lifecycle.markDirty(wsID)

			save(t, app)

			if got := app.projects[0].Workspaces[0].OpenTabs; len(got) != 1 {
				t.Fatalf("in-memory tabs = %v, want the recorded tab kept", got)
			}
			loaded, err := store.Load(ws.ID())
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			if len(loaded.OpenTabs) != 1 {
				t.Fatalf("stored tabs = %v, want the recorded tab kept", loaded.OpenTabs)
			}
			if app.lifecycle.dirty[wsID] {
				t.Fatal("workspace stayed dirty with nothing to save")
			}
		})
	}
}
