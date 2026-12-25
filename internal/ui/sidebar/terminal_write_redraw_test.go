package sidebar

import (
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/testutil"
	"github.com/andyrewlee/amux/internal/vterm"
)

// TestSidebarWriteCompletion_RedrawIsCarriedByVersion pins what lets App leave
// a write completion out of its frame invalidation: by the time one arrives,
// the visible version has moved, even for a View that finds ts.mu held.
func TestSidebarWriteCompletion_RedrawIsCarriedByVersion(t *testing.T) {
	m := NewTerminalModel()
	ws := data.NewWorkspace("feature", "feature", "main", "/repo", "/repo/feature")
	m.SetWorkspacePreview(ws)
	wsID := m.workspaceID()
	ts := &TerminalState{VTerm: vterm.New(40, 10), tab: tabRunning}
	m.tabs.ByWorkspace[wsID] = []*TerminalTab{{ID: "t", State: ts}}
	results := make(chan SidebarTabWritten, 1)
	m.SetMsgSink(collectWritten(results))
	before := m.VisibleTerminalVersion()

	if !m.enqueueSidebarWrite(ts, sidebarWriteReq{chunk: []byte("hello"), workspaceID: wsID, tabID: "t"}) {
		t.Fatal("enqueue fell back")
	}
	select {
	case res := <-results:
		if res.RequestsRedraw() {
			t.Fatal("a write completion asked for a redraw: background output would rebuild the frame")
		}
	case <-time.After(testutil.FinishTimeout):
		t.Fatal("no write completion arrived")
	}

	ts.mu.Lock()
	defer ts.mu.Unlock()
	if got := m.VisibleTerminalVersion(); got == before {
		t.Fatalf("version under contention = %d, unchanged by the write: the cached frame would be served", got)
	}
}
