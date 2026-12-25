package app

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/testutil"
	"github.com/andyrewlee/amux/internal/ui/sidebar"
)

// writeSidebarOutput sends data to a sidebar tab through the real output, flush
// and writer path, and returns the writer's completion message undelivered.
func writeSidebarOutput(t *testing.T, app *App, written <-chan tea.Msg, wsID, tabID, data string) tea.Msg {
	t.Helper()
	app.Update(messages.SidebarPTYOutput{WorkspaceID: wsID, TabID: tabID, Data: []byte(data)})
	deadline := time.Now().Add(testutil.FinishTimeout)
	for time.Now().Before(deadline) {
		app.Update(messages.SidebarPTYFlush{WorkspaceID: wsID, TabID: tabID})
		select {
		case msg := <-written:
			return msg
		case <-time.After(5 * time.Millisecond):
		}
	}
	t.Fatalf("output for %s was never written", tabID)
	return nil
}

// TestFullFrameCache_SidebarWriteCompletion: a write to the visible sidebar
// terminal reaches the screen, a write to a background one costs no rebuild,
// and an explicit redraw request always rebuilds.
func TestFullFrameCache_SidebarWriteCompletion(t *testing.T) {
	h, err := NewHarness(HarnessOptions{Mode: HarnessSidebar, Width: 160, Height: 48})
	if err != nil {
		t.Fatalf("sidebar harness init: %v", err)
	}
	app := h.app
	app.ready = true
	app.syncPaneFocusFlags()
	written := make(chan tea.Msg, 16)
	app.sidebarTerminal.SetMsgSink(func(msg tea.Msg) {
		if _, ok := msg.(sidebar.SidebarTabWritten); ok {
			written <- msg
		}
	})
	wsID := string(harnessWorkspace().ID())
	for _, tabID := range []sidebar.TerminalTabID{"background", "visible"} {
		app.sidebarTerminal.HandleTerminalCreated(wsID, tabID, nil, "") // the last one created is active
	}

	first := app.view()
	cache := &app.renderCache.frame

	completion := writeSidebarOutput(t, app, written, wsID, "background", "hidden output")
	builds := cache.builds
	app.Update(completion)
	if got := app.view(); cache.builds != builds || got.Content != first.Content {
		t.Fatalf("background sidebar output rebuilt the frame: builds %d -> %d", builds, cache.builds)
	}

	completion = writeSidebarOutput(t, app, written, wsID, "visible", "shown output")
	cache.lastBuildAt = time.Now().Add(-frameRebuildWindow)
	builds = cache.builds
	app.Update(completion)
	if got := app.view(); cache.builds != builds+1 || got.Content == first.Content {
		t.Fatalf("visible sidebar output did not reach the frame: builds %d -> %d", builds, cache.builds)
	}

	builds = cache.builds
	app.Update(sidebar.SidebarTabWritten{WorkspaceID: wsID, TabID: "visible"})
	app.view()
	if cache.builds != builds+1 {
		t.Fatalf("a redraw request did not rebuild the frame: builds %d -> %d", builds, cache.builds)
	}
}
