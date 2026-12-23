package app

import (
	"strings"
	"testing"
)

// newCenterHarnessForStep builds a center-mode harness with the supplied
// hot-tab / payload knobs. It is a thin convenience over NewHarness used by the
// Step tests, which need direct access to the per-tab terminals.
func newCenterHarnessForStep(t *testing.T, tabs, hotTabs, payloadBytes, newlineEvery int) *Harness {
	t.Helper()
	h, err := NewHarness(HarnessOptions{
		Mode:         HarnessCenter,
		Tabs:         tabs,
		Width:        120,
		Height:       40,
		HotTabs:      hotTabs,
		PayloadBytes: payloadBytes,
		NewlineEvery: newlineEvery,
	})
	if err != nil {
		t.Fatalf("center harness init: %v", err)
	}
	return h
}

// TestNewMonitorHarness_ReusesSidebarWiringWithMonitorMode verifies the monitor
// harness is a sidebar harness with only the mode switched: it shares the
// sidebar terminal wiring (no center tabs) but reports HarnessMonitor so callers
// can distinguish it.
func TestNewMonitorHarness_ReusesSidebarWiringWithMonitorMode(t *testing.T) {
	h, err := NewHarness(HarnessOptions{
		Mode:    HarnessMonitor,
		Tabs:    4,
		Width:   120,
		Height:  40,
		HotTabs: 2,
	})
	if err != nil {
		t.Fatalf("monitor harness init: %v", err)
	}

	if h.mode != HarnessMonitor {
		t.Fatalf("mode = %q, want %q", h.mode, HarnessMonitor)
	}
	// Monitor reuses the sidebar harness, which streams into a single sidebar
	// terminal rather than per-center tabs.
	if h.sidebarTerm == nil {
		t.Fatal("expected sidebar terminal wiring on monitor harness, got nil")
	}
	if len(h.tabs) != 0 {
		t.Fatalf("monitor harness should not build center tabs, got %d", len(h.tabs))
	}
	if h.app == nil {
		t.Fatal("expected app to be wired on monitor harness")
	}
}

// TestNewMonitorHarness_InheritsHarnessOptions confirms the monitor harness
// carries through the configurable knobs (hot tabs, payload sizing, newline
// cadence) onto the Harness it produces, since it delegates to the sidebar
// constructor before flipping the mode.
func TestNewMonitorHarness_InheritsHarnessOptions(t *testing.T) {
	const (
		hot          = 3
		payloadBytes = 48
		newlineEvery = 5
	)
	h, err := NewHarness(HarnessOptions{
		Mode:         HarnessMonitor,
		Tabs:         8,
		Width:        100,
		Height:       30,
		HotTabs:      hot,
		PayloadBytes: payloadBytes,
		NewlineEvery: newlineEvery,
	})
	if err != nil {
		t.Fatalf("monitor harness init: %v", err)
	}

	if h.hotTabs != hot {
		t.Errorf("hotTabs = %d, want %d", h.hotTabs, hot)
	}
	if h.payloadBytes != payloadBytes {
		t.Errorf("payloadBytes = %d, want %d", h.payloadBytes, payloadBytes)
	}
	if h.newlineEvery != newlineEvery {
		t.Errorf("newlineEvery = %d, want %d", h.newlineEvery, newlineEvery)
	}
	// The payload buffer is pre-sized for payloadBytes plus headroom and the
	// spinner glyphs are seeded; both are inherited from the sidebar path.
	if cap(h.payloadBuf) < payloadBytes {
		t.Errorf("payloadBuf cap = %d, want >= %d", cap(h.payloadBuf), payloadBytes)
	}
	if string(h.spinner) != `|/-\` {
		t.Errorf("spinner = %q, want %q", string(h.spinner), `|/-\`)
	}
}

// TestNewMonitorHarness_DiffersFromSidebarOnlyInMode pins the documented
// invariant that monitor and sidebar harnesses are identically wired apart from
// the mode tag, which is what lets the golden test diverge them on render input
// rather than structure.
func TestNewMonitorHarness_DiffersFromSidebarOnlyInMode(t *testing.T) {
	opts := HarnessOptions{
		Mode:    HarnessSidebar,
		Tabs:    6,
		Width:   120,
		Height:  40,
		HotTabs: 1,
	}
	sidebar, err := NewHarness(opts)
	if err != nil {
		t.Fatalf("sidebar harness init: %v", err)
	}

	opts.Mode = HarnessMonitor
	monitor, err := NewHarness(opts)
	if err != nil {
		t.Fatalf("monitor harness init: %v", err)
	}

	if sidebar.mode != HarnessSidebar {
		t.Fatalf("sidebar mode = %q, want %q", sidebar.mode, HarnessSidebar)
	}
	if monitor.mode != HarnessMonitor {
		t.Fatalf("monitor mode = %q, want %q", monitor.mode, HarnessMonitor)
	}
	if (monitor.sidebarTerm == nil) != (sidebar.sidebarTerm == nil) {
		t.Fatal("monitor and sidebar should agree on sidebar-terminal wiring")
	}
	if len(monitor.tabs) != len(sidebar.tabs) {
		t.Fatalf("monitor tabs = %d, sidebar tabs = %d; expected identical structure",
			len(monitor.tabs), len(sidebar.tabs))
	}
}

func TestNewHarness_RejectsUnknownOverlay(t *testing.T) {
	_, err := NewHarness(HarnessOptions{
		Mode:    HarnessCenter,
		Overlay: "setting",
	})
	if err == nil {
		t.Fatal("expected unknown overlay to fail harness init")
	}
	if !strings.Contains(err.Error(), `unknown overlay "setting"`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

// TestStep_NilHarnessAndZeroHotTabsAreNoops covers the two early-return guards:
// a nil receiver and a harness with no hot tabs must both return without writing
// or panicking.
func TestStep_NilHarnessAndZeroHotTabsAreNoops(t *testing.T) {
	t.Run("nil harness", func(t *testing.T) {
		var h *Harness
		h.Step(0) // must not panic
	})

	t.Run("zero hot tabs leaves terminals untouched", func(t *testing.T) {
		h := newCenterHarnessForStep(t, 3, 0, 64, 0)
		versionsBefore := make([]uint64, len(h.tabs))
		for i, tab := range h.tabs {
			versionsBefore[i] = tab.Terminal.Version()
		}

		h.Step(0)

		for i, tab := range h.tabs {
			if got := tab.Terminal.Version(); got != versionsBefore[i] {
				t.Fatalf("tab %d version changed (%d -> %d); Step with hotTabs=0 must be inert",
					i, versionsBefore[i], got)
			}
		}
	})
}

// TestStep_CenterWritesOnlyHotTabs verifies center-mode Step streams the frame
// payload into exactly the first hotTabs terminals and leaves the cold tabs
// blank.
func TestStep_CenterWritesOnlyHotTabs(t *testing.T) {
	const (
		tabs = 4
		hot  = 2
	)
	h := newCenterHarnessForStep(t, tabs, hot, 64, 0)

	h.Step(0)

	for i, tab := range h.tabs {
		rendered := tab.Terminal.Render()
		contains := strings.Contains(rendered, "frame 0")
		if i < hot {
			if !contains {
				t.Errorf("hot tab %d should contain streamed payload, got %q", i, rendered)
			}
		} else if contains {
			t.Errorf("cold tab %d should be blank, got %q", i, rendered)
		}
	}
}

// TestStep_CenterClampsHotTabsToTabCount checks the i < len(h.tabs) bound: a
// hotTabs value larger than the number of tabs must write every tab without
// indexing past the slice.
func TestStep_CenterClampsHotTabsToTabCount(t *testing.T) {
	const tabs = 2
	h := newCenterHarnessForStep(t, tabs, 10 /* more hot than tabs */, 64, 0)

	h.Step(0) // must not panic on the out-of-range hot count

	for i, tab := range h.tabs {
		if rendered := tab.Terminal.Render(); !strings.Contains(rendered, "frame 0") {
			t.Errorf("tab %d should have received payload when hotTabs exceeds tab count, got %q", i, rendered)
		}
	}
}

// TestStep_CenterAccumulatesAcrossFrames confirms successive Step calls feed
// distinct frame payloads into the same terminal, so the latest frame number is
// visible.
func TestStep_CenterAccumulatesAcrossFrames(t *testing.T) {
	h := newCenterHarnessForStep(t, 1, 1, 64, 0)

	versionStart := h.tabs[0].Terminal.Version()
	h.Step(0)
	h.Step(1)
	h.Step(2)

	if h.tabs[0].Terminal.Version() <= versionStart {
		t.Fatal("expected terminal version to advance after Step writes")
	}
	if rendered := h.tabs[0].Terminal.Render(); !strings.Contains(rendered, "frame 2") {
		t.Fatalf("expected latest frame 2 to be visible, got %q", rendered)
	}
}

// TestStep_SidebarAndMonitorStreamPayloadIntoSidebarTerminal verifies the
// sidebar/monitor branch streams the frame payload into the single sidebar
// terminal. The payload pads with a run of 'x' glyphs, so a fresh (blank)
// terminal must gain that signature after Step while changing the rendered
// view. Each write begins with a carriage return that rewrites the header line,
// so the stable observable is the padding run, not the (overwritten) header.
func TestStep_SidebarAndMonitorStreamPayloadIntoSidebarTerminal(t *testing.T) {
	for _, mode := range []string{HarnessSidebar, HarnessMonitor} {
		t.Run(mode, func(t *testing.T) {
			h, err := NewHarness(HarnessOptions{
				Mode:         mode,
				Tabs:         1,
				Width:        120,
				Height:       40,
				HotTabs:      3,
				PayloadBytes: 64,
			})
			if err != nil {
				t.Fatalf("%s harness init: %v", mode, err)
			}
			if h.sidebarTerm == nil {
				t.Fatalf("%s harness missing sidebar terminal", mode)
			}

			// The fresh sidebar terminal has no streamed payload glyphs yet; its
			// chrome ("Terminal 1", "+ New") contains no 'x'.
			before := h.sidebarTerm.View()
			if strings.ContainsRune(before, 'x') {
				t.Fatalf("%s sidebar terminal already contained payload before Step:\n%s", mode, before)
			}

			h.Step(0)

			after := h.sidebarTerm.View()
			if after == before {
				t.Fatalf("%s sidebar terminal view unchanged after Step; payload was not streamed", mode)
			}
			// The 'x' padding glyph is the deterministic signature of
			// buildPayload's output landing in the active VTerm.
			if !strings.ContainsRune(after, 'x') {
				t.Fatalf("%s sidebar terminal missing streamed payload padding after Step:\n%s",
					mode, after)
			}
		})
	}
}

// TestStep_SidebarNilTerminalIsSafe guards the h.sidebarTerm != nil branch in
// the sidebar/monitor path: a harness whose sidebar terminal is nil must skip
// the write rather than panic.
func TestStep_SidebarNilTerminalIsSafe(t *testing.T) {
	h := &Harness{
		mode:         HarnessSidebar,
		hotTabs:      2,
		payloadBytes: 64,
		payloadBuf:   make([]byte, 0, 96),
		spinner:      []byte{'|', '/', '-', '\\'},
		sidebarTerm:  nil,
	}

	h.Step(0) // must not panic with a nil sidebar terminal
}

// TestStep_CenterNilTabIsSkipped feeds Step a harness whose hot tab slot is nil
// to exercise the tab == nil continue guard.
func TestStep_CenterNilTabIsSkipped(t *testing.T) {
	h := newCenterHarnessForStep(t, 2, 2, 64, 0)
	// Null out the first hot tab; Step must skip it and still write the second.
	h.tabs[0] = nil

	h.Step(0) // must not panic on the nil tab

	if rendered := h.tabs[1].Terminal.Render(); !strings.Contains(rendered, "frame 0") {
		t.Fatalf("expected surviving tab to receive payload, got %q", rendered)
	}
}
