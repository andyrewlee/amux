package center

import (
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/tmux"
)

func TestAddDetachedTab_SetsLastFocusedFromCreatedAt(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	createdAt := time.Now().Add(-time.Hour).Unix()

	m.addDetachedTab(ws, data.TabInfo{
		Assistant:   "claude",
		Name:        "Claude",
		SessionName: "sess-detached",
		CreatedAt:   createdAt,
	})

	tabs := m.tabs.ByWorkspace[wsID]
	if len(tabs) != 1 {
		t.Fatalf("expected 1 tab, got %d", len(tabs))
	}
	if tabs[0].lastFocusedAt != time.Unix(createdAt, 0) {
		t.Fatalf("expected lastFocusedAt=%s, got %s", time.Unix(createdAt, 0), tabs[0].lastFocusedAt)
	}
	if tabs[0].Terminal == nil {
		t.Fatal("expected detached tab terminal")
	}
	if tabs[0].Terminal.TreatLFAsCRLF {
		t.Fatal("expected chat detached tab to preserve native LF behavior")
	}
}

func TestAddPlaceholderTab_SetsLastFocusedFromCreatedAt(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	createdAt := time.Now().Add(-2 * time.Hour).Unix()

	_, _, _ = m.addPlaceholderTab(ws, data.TabInfo{
		Assistant: "claude",
		Name:      "Claude",
		CreatedAt: createdAt,
	})

	tabs := m.tabs.ByWorkspace[wsID]
	if len(tabs) != 1 {
		t.Fatalf("expected 1 tab, got %d", len(tabs))
	}
	if tabs[0].lastFocusedAt != time.Unix(createdAt, 0) {
		t.Fatalf("expected lastFocusedAt=%s, got %s", time.Unix(createdAt, 0), tabs[0].lastFocusedAt)
	}
	if tabs[0].Terminal == nil {
		t.Fatal("expected placeholder tab terminal")
	}
	if tabs[0].Terminal.TreatLFAsCRLF {
		t.Fatal("expected chat placeholder tab to preserve native LF behavior")
	}
}

func TestRestoreTabsFromWorkspace_MarksReattachInFlightForRunningTabs(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	ws.OpenTabs = []data.TabInfo{
		{
			Assistant:   "claude",
			Name:        "Claude",
			Status:      "running",
			SessionName: "sess-running",
		},
	}
	wsID := string(ws.ID())

	if cmd := m.RestoreTabsFromWorkspace(ws); cmd == nil {
		t.Fatalf("expected restore command for running tab")
	}

	tabs := m.tabs.ByWorkspace[wsID]
	if len(tabs) != 1 {
		t.Fatalf("expected 1 restored tab, got %d", len(tabs))
	}
	tab := tabs[0]
	tab.mu.Lock()
	inFlight := tab.Reattach.InFlight
	detached := tab.Detached
	tab.mu.Unlock()
	if !detached {
		t.Fatalf("expected restored placeholder tab to be detached before reattach result")
	}
	if !inFlight {
		t.Fatalf("expected restored placeholder tab to start with reattachInFlight=true")
	}
}

func TestAutoReattachActiveTabOnSelection_SkipsRestoreInFlightPlaceholder(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	ws.OpenTabs = []data.TabInfo{
		{
			Assistant:   "claude",
			Name:        "Claude",
			Status:      "running",
			SessionName: "sess-running",
		},
	}
	wsID := string(ws.ID())

	_ = m.RestoreTabsFromWorkspace(ws)
	m.workspace = ws
	m.tabs.ActiveByWorkspace[wsID] = 0

	if cmd := m.autoReattachActiveTabOnSelection(); cmd != nil {
		t.Fatalf("expected auto reattach to skip while restore reattach is in flight")
	}
}

// TestAddPlaceholderTab_RejectsHostileStoredSessionName: a corrupt or
// hand-edited SessionName carrying tmux target syntax must not be used as a
// tmux target — the tab falls back to a minted name, leaving the stored
// session untouched.
func TestAddPlaceholderTab_RejectsHostileStoredSessionName(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")

	for _, hostile := range []string{"a:b", "a.b", "a b", "%1", "$other", "sess\nname"} {
		_, sessionName, _ := m.addPlaceholderTab(ws, data.TabInfo{
			Assistant:   "claude",
			Name:        "Claude",
			SessionName: hostile,
		})
		if sessionName == hostile {
			t.Fatalf("hostile stored SessionName %q used verbatim", hostile)
		}
		if !tmux.ValidSessionName(sessionName) {
			t.Fatalf("fallback name %q is not a valid session name", sessionName)
		}
	}
}
