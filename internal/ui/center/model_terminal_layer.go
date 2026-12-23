package center

import (
	"sync/atomic"
	"time"

	"github.com/andyrewlee/amux/internal/perf"
	"github.com/andyrewlee/amux/internal/ui/compositor"
)

// TerminalLayerWithCursorOwner returns a VTermLayer for the active terminal while
// enforcing whether this pane currently owns cursor rendering.
func (m *Model) TerminalLayerWithCursorOwner(cursorOwner bool) *compositor.VTermLayer {
	tabs := m.getTabs()
	activeIdx := m.getActiveTabIdx()
	if len(tabs) == 0 || activeIdx >= len(tabs) {
		return nil
	}
	tab := tabs[activeIdx]
	tab.mu.Lock()
	defer tab.mu.Unlock()
	if tab.Terminal == nil {
		return nil
	}
	m.applyTerminalCursorPolicyLocked(tab)
	version := tab.Terminal.Version()
	showCursor := m.focused && cursorOwner
	if !m.isChatTabLocked(tab) {
		return tab.State.CachedSnapshotLayerLocked(tab.Terminal, version, showCursor)
	}
	inputs := chatCursorInputs{}
	if showCursor && !tab.Terminal.AltScreen {
		now := time.Now()
		inputs.visibleOutputActive = isTabVisiblyActiveLocked(tab, now)
		inputs.cursorOutputActive = isTabCursorOutputActiveLocked(tab, now)
		inputs.recentLocalInput = recentLocalChatInputLocked(tab, now)
		inputs.restrictCursor = !inputs.recentLocalInput && (inputs.visibleOutputActive || inputs.cursorOutputActive)
	}
	var recentInputBit uint32
	if inputs.recentLocalInput {
		recentInputBit = 1
	}
	atomic.StoreUint32(&tab.recentInputBit, recentInputBit)
	// Cache key: (version, showCursor, recentLocalInput, restrictCursor).
	// Both recent local input and recent PTY activity can change cursor
	// policy without a PTY version bump.
	if tab.CachedSnap != nil &&
		tab.CachedVersion == version &&
		tab.CachedShowCursor == showCursor &&
		tab.cachedRecentLocalInput == inputs.recentLocalInput &&
		tab.cachedRestrictCursor == inputs.restrictCursor {
		// Reuse cached snapshot
		perf.Count("vterm_snapshot_cache_hit", 1)
		return compositor.NewVTermLayer(tab.CachedSnap)
	}

	var snap *compositor.VTermSnapshot
	if tab.Terminal.ViewOffset != 0 {
		// Scrolled chat history replaces snap.Screen wholesale
		// (applyScrolledChatHistoryViewLocked), which is incompatible with
		// buffer row reuse. Take a throwaway snapshot and restart reuse when
		// the view returns to the live tail.
		snap = compositor.NewVTermSnapshot(tab.Terminal, showCursor)
		tab.SnapshotBuffer.Reset()
	} else {
		// SnapshotDoubleBuffer reuses rows; post-creation cell mutations must
		// go through MarkRowStale (see chat cursor sanitize below).
		snap = tab.SnapshotBuffer.Snapshot(tab.Terminal, showCursor)
	}
	if snap == nil {
		return nil
	}

	m.finishChatSnapshotLocked(tab, snap, version, showCursor, inputs)
	perf.Count("vterm_snapshot_cache_miss", 1)

	// Cache the snapshot
	tab.CachedSnap = snap
	tab.CachedVersion = version
	tab.CachedShowCursor = showCursor
	tab.cachedRecentLocalInput = inputs.recentLocalInput
	tab.cachedRestrictCursor = inputs.restrictCursor

	return compositor.NewVTermLayer(snap)
}

// chatCursorInputs are the time-based inputs to a chat tab's cursor policy.
type chatCursorInputs struct {
	recentLocalInput    bool
	restrictCursor      bool
	visibleOutputActive bool
	cursorOutputActive  bool
}

// finishChatSnapshotLocked applies the chat-only rendering rules to a fresh
// snapshot: scrolled history, cursor ownership and placement, synthetic cursor
// cleanup, and blink suppression. The caller holds tab.mu.
func (m *Model) finishChatSnapshotLocked(tab *Tab, snap *compositor.VTermSnapshot, version uint64, showCursor bool, inputs chatCursorInputs) {
	applyScrolledChatHistoryViewLocked(tab.Terminal, snap)
	liveCursorX, liveCursorY := snap.CursorX, snap.CursorY
	appOwnsCursor := showCursor &&
		!tab.Terminal.AltScreen &&
		snap.CursorHidden &&
		hasChatOwnedCursorGlyph(
			snap,
			liveCursorX,
			liveCursorY,
			tab.stableCursorSet,
			tab.stableCursorX,
			tab.stableCursorY,
		)
	if showCursor && !tab.Terminal.AltScreen {
		if appOwnsCursor {
			snap.ShowCursor = false
		} else {
			m.learnStableChatCursorLocked(tab, snap, version, liveCursorX, liveCursorY, inputs.recentLocalInput, inputs.restrictCursor, inputs.visibleOutputActive, inputs.cursorOutputActive)
		}
	}

	// Some assistants paint a synthetic block cursor glyph in the buffer; sanitize it
	// before global blink cleanup, but skip scrollback/history views.
	if snap.ViewOffset == 0 && !appOwnsCursor {
		sanitizeChatCursorCell(snap, liveCursorX, liveCursorY)
		if snap.ShowCursor &&
			tab.stableCursorSet &&
			(tab.stableCursorX != liveCursorX || tab.stableCursorY != liveCursorY) {
			sanitizeStoredChatCursorCell(snap, tab.stableCursorX, tab.stableCursorY)
		}
		// These sanitize calls mutate snapshot rows in place; mark them so the
		// double buffer re-copies the rows next frame instead of reusing the
		// mutated versions.
		tab.SnapshotBuffer.MarkRowStale(liveCursorY)
		if snap.ShowCursor && tab.stableCursorSet &&
			(tab.stableCursorX != liveCursorX || tab.stableCursorY != liveCursorY) {
			tab.SnapshotBuffer.MarkRowStale(tab.stableCursorY)
		}
	}

	// Prevent residual flicker from SGR blink attributes in assistant output.
	snap.SuppressBlink = true
}
