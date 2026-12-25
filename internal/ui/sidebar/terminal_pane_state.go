package sidebar

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/ui/ptyio"
)

// paneStateProbe tracks the tab's reads of the pane's screen state from tmux.
// vterm keeps no scrollback while PaneAlternateScreen is set, and nothing in
// the PTY stream ever clears it (tmux absorbs the pane's own 1049l), so a flag
// left over from an exited vim or less would stop history being recorded for
// good. Guarded by ts.mu.
type paneStateProbe struct {
	// attemptedAt is stamped when a probe is dispatched and again when it
	// returns, whether or not it succeeded: a tmux server too busy to answer
	// must not be asked again on every scroll event.
	attemptedAt time.Time
	inFlight    bool
	// epoch is the reattachEpoch the last probe was dispatched under. A probe
	// of a previous attachment says nothing about this one, so it neither
	// counts as fresh nor blocks a new probe.
	epoch uint64
	// seq identifies the probe that owns inFlight, so one written off as lost
	// cannot settle its replacement if it does return.
	seq uint64
}

// beginPaneStateProbeLocked claims the tab's probe slot. It refuses while a
// probe is in flight or the last attempt is still fresh. Caller holds ts.mu.
func (ts *TerminalState) beginPaneStateProbeLocked(now time.Time) (seq uint64, ok bool) {
	if ts.Terminal == nil || ts.tab != tabRunning || ts.SessionName == "" {
		return 0, false
	}
	p := &ts.paneProbe
	if p.epoch == ts.reattachEpoch && !p.attemptedAt.IsZero() {
		hold := ptyio.PaneStateProbeFreshness
		if p.inFlight {
			// A command dropped by panic recovery never returns; give up on it
			// eventually rather than never probing this attachment again.
			hold = ptyio.ReattachStallTimeout
		}
		if now.Sub(p.attemptedAt) <= hold {
			return 0, false
		}
	}
	p.attemptedAt = now
	p.inFlight = true
	p.epoch = ts.reattachEpoch
	p.seq++
	return p.seq, true
}

// refreshPaneState returns a command that re-reads the pane's screen state from
// tmux, or nil when the cached state is fresh or a probe is already running.
//
// The command applies its result itself, under ts.mu, as the stream writer does
// for parsed output: the flag gates how the next output is recorded, so it
// should not wait behind queued Update messages.
func (m *TerminalModel) refreshPaneState(ts *TerminalState, wsID string, tabID TerminalTabID) tea.Cmd {
	if ts == nil {
		return nil
	}
	var (
		seq         uint64
		epoch       uint64
		sessionName string
		ok          bool
	)
	withMu(&ts.mu, func() {
		seq, ok = ts.beginPaneStateProbeLocked(time.Now())
		epoch = ts.reattachEpoch
		sessionName = ts.SessionName
	})
	if !ok {
		return nil
	}
	opts := m.tmuxOpts
	return func() tea.Msg {
		alt, known := ptyio.ProbePaneAlternateScreen(sessionName, opts)
		snapped := withMuVal(&ts.mu, func() bool {
			return ts.finishPaneStateProbeLocked(seq, epoch, alt, known)
		})
		if !snapped {
			return nil
		}
		// The view just moved without any message to redraw it. An epoch-less
		// write completion has no side effects of its own, but its arrival
		// re-runs View.
		return SidebarTabWritten{WorkspaceID: wsID, TabID: string(tabID)}
	}
}

// finishPaneStateProbeLocked settles a probe and applies what it read, unless
// the tab was detached, reattached, or probed again since it was dispatched. It
// reports whether the update snapped a scrolled view back to live. Caller holds
// ts.mu.
func (ts *TerminalState) finishPaneStateProbeLocked(seq, epoch uint64, alt, known bool) (snapped bool) {
	if ts.paneProbe.seq != seq || ts.reattachEpoch != epoch {
		return false
	}
	ts.paneProbe.inFlight = false
	ts.paneProbe.attemptedAt = time.Now()
	if !known || ts.VTerm == nil {
		return false
	}
	scrolled := ts.VTerm.IsScrolled()
	ts.VTerm.SetPaneAlternateScreen(alt)
	return scrolled && !ts.VTerm.IsScrolled()
}
