package sidebar

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/tmux"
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
	// trailing is the seq a trailing probe is waiting behind; see
	// refreshPaneStateOnOutput. Equal to seq means one is already scheduled.
	trailing uint64
}

// paneProbeSleep waits out the freshness window. A var so tests need not.
var paneProbeSleep = time.Sleep

// paneProbeHoldLocked reports how long the next probe must still wait, zero or
// less meaning it may start now. Caller holds ts.mu.
func (ts *TerminalState) paneProbeHoldLocked(now time.Time) time.Duration {
	p := &ts.paneProbe
	if p.epoch != ts.reattachEpoch || p.attemptedAt.IsZero() {
		return 0
	}
	hold := ptyio.PaneStateProbeFreshness
	if p.inFlight {
		// A command dropped by panic recovery never returns; give up on it
		// eventually rather than never probing this attachment again.
		hold = ptyio.ReattachStallTimeout
	}
	return hold - now.Sub(p.attemptedAt)
}

// paneProbeClaim is one granted probe: what to ask tmux, and what the answer
// must still match to apply.
type paneProbeClaim struct {
	seq         uint64
	epoch       uint64
	sessionName string
}

// beginPaneStateProbeLocked claims the tab's probe slot. It refuses while a
// probe is in flight or the last attempt is still fresh. Caller holds ts.mu.
func (ts *TerminalState) beginPaneStateProbeLocked(now time.Time) (paneProbeClaim, bool) {
	if ts.Terminal == nil || ts.tab != tabRunning || ts.SessionName == "" || ts.paneProbeHoldLocked(now) > 0 {
		return paneProbeClaim{}, false
	}
	p := &ts.paneProbe
	p.attemptedAt = now
	p.inFlight = true
	p.epoch = ts.reattachEpoch
	p.seq++
	return paneProbeClaim{seq: p.seq, epoch: p.epoch, sessionName: ts.SessionName}, true
}

// refreshPaneState returns a command that re-reads the pane's screen state from
// tmux, or nil when the cached state is fresh or a probe is already running.
func (m *TerminalModel) refreshPaneState(ts *TerminalState, wsID string, tabID TerminalTabID) tea.Cmd {
	if ts == nil {
		return nil
	}
	var claim paneProbeClaim
	var ok bool
	withMu(&ts.mu, func() {
		claim, ok = ts.beginPaneStateProbeLocked(time.Now())
	})
	if !ok {
		return nil
	}
	opts := m.tmuxOpts
	return func() tea.Msg {
		return probePaneState(ts, claim, opts, wsID, tabID)
	}
}

// refreshPaneStateOnOutput is refreshPaneState for output arriving while the
// pane is thought to be in the alternate screen. That output may be the last
// thing the app drew before exiting, and nothing need follow it, so when it is
// too soon to probe again the returned command waits until it is.
//
// There is one such trailing probe per dispatched probe. Any later dispatch
// already covers the output it was waiting for, and supersedes it.
func (m *TerminalModel) refreshPaneStateOnOutput(ts *TerminalState, wsID string, tabID TerminalTabID) tea.Cmd {
	if cmd := m.refreshPaneState(ts, wsID, tabID); cmd != nil {
		return cmd
	}
	var after, epoch uint64
	var wait time.Duration
	withMu(&ts.mu, func() {
		p := &ts.paneProbe
		if ts.tab != tabRunning || p.epoch != ts.reattachEpoch || p.trailing == p.seq {
			return
		}
		p.trailing = p.seq
		after, epoch = p.seq, p.epoch
		wait = ts.trailingProbeWaitLocked(time.Now())
	})
	if after == 0 {
		return nil
	}
	opts := m.tmuxOpts
	return func() tea.Msg {
		for {
			paneProbeSleep(wait)
			var claim paneProbeClaim
			var claimed, waiting bool
			withMu(&ts.mu, func() {
				if ts.reattachEpoch != epoch || ts.paneProbe.seq != after ||
					ts.VTerm == nil || !ts.VTerm.PaneAlternateScreen {
					return
				}
				now := time.Now()
				claim, claimed = ts.beginPaneStateProbeLocked(now)
				// Still held: the probe being waited on was slow, and the
				// window runs from its return.
				waiting = !claimed && ts.paneProbeHoldLocked(now) > 0
				wait = ts.trailingProbeWaitLocked(now)
			})
			if claimed {
				return probePaneState(ts, claim, opts, wsID, tabID)
			}
			if !waiting {
				return nil
			}
		}
	}
}

// trailingProbeWaitLocked is how long a trailing probe sleeps before trying
// again. An in-flight probe is checked on every window, since its hold is the
// much longer time after which it is presumed lost. Caller holds ts.mu.
func (ts *TerminalState) trailingProbeWaitLocked(now time.Time) time.Duration {
	return min(ts.paneProbeHoldLocked(now), ptyio.PaneStateProbeFreshness)
}

// probePaneState runs a claimed probe. It blocks on tmux, so only commands call
// it.
//
// It applies the result itself, under ts.mu, as the stream writer does for
// parsed output: the flag gates how the next output is recorded, so it should
// not wait behind queued Update messages.
func probePaneState(ts *TerminalState, claim paneProbeClaim, opts tmux.Options, wsID string, tabID TerminalTabID) tea.Msg {
	alt, known := ptyio.ProbePaneAlternateScreen(claim.sessionName, opts)
	snapped := withMuVal(&ts.mu, func() bool {
		return ts.finishPaneStateProbeLocked(claim, alt, known)
	})
	if !snapped {
		return nil
	}
	// The view just moved without any message to redraw it. An epoch-less write
	// completion has no side effects of its own, but its arrival re-runs View.
	return SidebarTabWritten{WorkspaceID: wsID, TabID: string(tabID)}
}

// finishPaneStateProbeLocked settles a probe and applies what it read, unless
// the tab was detached, reattached, or probed again since it was dispatched. It
// reports whether the update snapped a scrolled view back to live. Caller holds
// ts.mu.
func (ts *TerminalState) finishPaneStateProbeLocked(claim paneProbeClaim, alt, known bool) (snapped bool) {
	if ts.paneProbe.seq != claim.seq || ts.reattachEpoch != claim.epoch {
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
