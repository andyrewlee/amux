package sidebar

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/ui/common"
	"github.com/andyrewlee/amux/internal/ui/ptyio"
	"github.com/andyrewlee/amux/internal/vterm"
)

// handlePTYOutput buffers incoming PTY data and schedules a flush.
func (m *TerminalModel) handlePTYOutput(msg messages.SidebarPTYOutput) tea.Cmd {
	tabID := TerminalTabID(msg.TabID)
	// Output read before a workspace rebind but delivered after it carries the
	// old ID; the exact-key lookup would miss and silently drop the payload —
	// a hole in the byte stream. Resolve like the flush handler does.
	tab, wsID := m.resolveTabForResult(msg.WorkspaceID, tabID, "sidebar PTY output")
	if tab == nil || tab.State == nil {
		return nil
	}
	ts := tab.State
	var stale bool
	withMu(&ts.mu, func() {
		stale = ts.State.ReaderGen != msg.Gen
	})
	if stale {
		logging.Debug("Dropping stale sidebar PTY output for workspace %s tab %s: a newer reader already runs", wsID, tabID)
		return nil
	}
	withMu(&ts.mu, func() {
		// Conservative reservation published before the unlocked append: the
		// writer must never observe an empty stream while bytes are in flight,
		// so pendingBufferedBytes covers the buffer plus the incoming chunk for
		// the whole AppendOutput window. The exact length is republished after.
		ts.pendingBufferedBytes = len(ts.PendingOutput) + len(msg.Data)
	})
	ts.State.AppendOutput(&ts.mu, msg.Data, ptyMaxBufferedBytes, ptyio.OutputHooks{
		SeedForTrim: func() vterm.ParserCarryState {
			seed := vterm.ParserCarryState{}
			withMu(&ts.mu, func() {
				if ts.VTerm != nil {
					seed = ts.VTerm.ParserCarryState()
					ts.VTerm.ResetParserState()
				}
			})
			return seed
		},
		OnOverflowLocked: func(_, retainedStart, prevPendingLen int) {
			if retainedStart > prevPendingLen {
				ts.NoiseTrailing = nil
			}
		},
		LogOverflow: func(droppedTotal int) {
			logging.Warn("Sidebar PTY output overflow for workspace %s tab %s: dropped %d bytes (buffer cap %d)", wsID, tabID, droppedTotal, ptyMaxBufferedBytes)
		},
		DropBytesCounter: "sidebar_pty_drop_bytes",
		DropCounter:      "sidebar_pty_drop",
	})
	// Written under ts.mu because EnforceAttachedTerminalTabLimit reads it
	// from under the same lock; FlushScheduled/FlushPendingSince also sit
	// under ts.mu now — the writer goroutine mutates sibling State fields
	// there, so Update-goroutine access needs the same discipline.
	now := time.Now()
	var quiet time.Duration
	scheduled := false
	altPane := false
	withMu(&ts.mu, func() {
		altPane = ts.VTerm != nil && ts.VTerm.PaneAlternateScreen
		ts.LastOutputAt = now
		// Exact count after append/trim — the reservation above was conservative.
		ts.pendingBufferedBytes = len(ts.PendingOutput)
		if !ts.FlushScheduled {
			ts.FlushScheduled = true
			ts.FlushPendingSince = now
			quiet, _ = m.flushTimingForLocked(ts)
			scheduled = true
		}
	})
	var flush, refresh tea.Cmd
	if scheduled {
		flush = common.SafeTick(quiet, func(t time.Time) tea.Msg {
			return messages.SidebarPTYFlush{WorkspaceID: wsID, TabID: msg.TabID}
		})
	}
	if altPane {
		// Nothing is recorded while the flag is set, and the stream never says
		// when the app leaves: output is the only sign that it might have.
		refresh = m.refreshPaneStateOnOutput(ts, wsID, tabID)
	}
	return common.SafeBatch(flush, refresh)
}

// handlePTYFlush writes buffered PTY data to the vterm when the quiet period expires.
func (m *TerminalModel) handlePTYFlush(msg messages.SidebarPTYFlush) tea.Cmd {
	tabID := TerminalTabID(msg.TabID)
	// A flush tick stamped before a workspace rebind carries the old ID; the
	// exact-key lookup would miss and leave FlushScheduled latched forever.
	tab, wsID := m.resolveTabForResult(msg.WorkspaceID, tabID, "sidebar PTY flush")
	if tab == nil || tab.State == nil {
		return nil
	}
	ts := tab.State
	now := time.Now()
	var pendingClip []byte
	var rearm bool
	var delay time.Duration
	var deferred bool
	var failedReq sidebarWriteReq
	var queueFull bool
	withMu(&ts.mu, func() {
		quiet, maxInterval := m.flushTimingForLocked(ts)
		delay, deferred = ts.State.FlushGate(now, quiet, maxInterval)
		if !deferred && len(ts.PendingOutput) > 0 && ts.VTerm != nil {
			chunk := ts.State.TakeFlushChunkLocked(ptyio.PtyFlushChunkSize)
			req := sidebarWriteReq{chunk: chunk, workspaceID: wsID, tabID: string(tabID)}
			if !m.enqueueSidebarWriteLocked(ts, req) {
				// The backpressure fallback runs after this hold releases:
				// draining cap+1 chunks under one acquisition is the stall
				// this split removes. The rejected request still applies
				// after every older queued one.
				failedReq, queueFull = req, true
			}
			rearm = ts.State.RearmFlush(now, nil)
			// The take above (and RearmFlush's drain truncation) shrank the
			// buffer — republish the worker-visible count under the same hold.
			ts.pendingBufferedBytes = len(ts.PendingOutput)
		}
	})
	if deferred {
		return common.SafeTick(delay, func(t time.Time) tea.Msg {
			return messages.SidebarPTYFlush{WorkspaceID: wsID, TabID: msg.TabID}
		})
	}
	if queueFull {
		pendingClip = drainSidebarWriteQueue(ts, failedReq)
	}
	m.drainSidebarClipboard(pendingClip)
	if !rearm {
		return nil
	}
	delay, _ = m.flushTimingFor(ts)
	if delay < time.Millisecond {
		delay = time.Millisecond
	}
	return common.SafeTick(delay, func(t time.Time) tea.Msg {
		return messages.SidebarPTYFlush{WorkspaceID: wsID, TabID: msg.TabID}
	})
}

// handlePTYStopped handles PTY reader exit, restarting with backoff or marking detached.
func (m *TerminalModel) handlePTYStopped(msg messages.SidebarPTYStopped) tea.Cmd {
	tabID := TerminalTabID(msg.TabID)
	tab, wsID := m.resolveTabForResult(msg.WorkspaceID, tabID, "sidebar PTY stopped")
	if tab == nil || tab.State == nil {
		return nil
	}
	ts := tab.State
	var stale bool
	withMu(&ts.mu, func() {
		stale = ts.State.ReaderGen != msg.Gen
	})
	if stale {
		logging.Debug("Dropping stale sidebar PTY stopped for workspace %s tab %s: a newer reader already runs", wsID, tabID)
		return nil
	}
	termAlive := ts.Terminal != nil && !ts.Terminal.IsClosed()
	// Stream-end ordering: every still-queued writer request precedes the
	// buffered chunks, and the held noise tail follows all of them — the
	// tail must not parse ahead of stream bytes. Synchronous on purpose:
	// this drain belongs to the dead stream and must be ordered before a
	// restart's VTerm swap, so it does not go through the writer queue.
	// Split into per-request and per-chunk holds: the backlog is unbounded
	// (up to ptyMaxBufferedBytes), but no single ts.mu acquisition is.
	drainSidebarWriterQueue(ts, false)
	for {
		drained := true
		withMu(&ts.mu, func() {
			chunk := ts.State.TakeFlushChunkLocked(ptyio.PtyFlushChunkSize)
			if len(chunk) == 0 {
				return
			}
			drained = false
			applySidebarWriteLocked(ts, sidebarWriteReq{chunk: chunk, workspaceID: wsID, tabID: string(tabID)}, true)
		})
		if drained {
			break
		}
	}
	withMu(&ts.mu, func() {
		ts.pendingBufferedBytes = len(ts.PendingOutput)
		if ts.VTerm != nil && len(ts.NoiseTrailing) > 0 {
			applySidebarWriteLocked(ts, sidebarWriteReq{drainTrailing: true}, false)
		}
	})
	m.stopPTYReader(ts)
	var backoff time.Duration
	var shouldRestart bool
	withMu(&ts.mu, func() {
		shouldRestart, backoff = ts.State.DecidePTYRestartLocked(termAlive, ptyio.PtyRestartWindow, ptyio.PtyRestartMax)
		if !shouldRestart {
			// The give-up detach is automatic (the restart limit): the tab
			// keeps its tmux session, so the landing state is retryable.
			// Invalidate any in-flight reattach first, like every other
			// detach site: a stopped-reader message can be processed after
			// an attempt began (StopReader does not bump ReaderGen), and
			// leaving the attempt current would let its late result accept
			// a terminal the tab can no longer run — the attached-but-
			// detached wedge.
			ts.invalidateReattachLocked()
			ts.stepTabLocked(evDetachAuto)
		}
	})
	if shouldRestart {
		restartTab := msg.TabID
		restartWt := wsID
		logging.Warn("Sidebar PTY stopped for workspace %s tab %s; restarting in %s: %v", wsID, tabID, backoff, msg.Err)
		return common.SafeTick(backoff, func(time.Time) tea.Msg {
			return messages.SidebarPTYRestart{WorkspaceID: restartWt, TabID: restartTab, Gen: msg.Gen}
		})
	}
	if termAlive {
		logging.Error("Sidebar PTY stopped for workspace %s tab %s; restart limit reached, marking detached: %v", wsID, tabID, msg.Err)
	} else {
		logging.Info("Sidebar PTY stopped for workspace %s tab %s, marking detached: %v", wsID, tabID, msg.Err)
	}
	return nil
}

// handlePTYRestart re-starts the PTY reader after a backoff delay.
func (m *TerminalModel) handlePTYRestart(msg messages.SidebarPTYRestart) tea.Cmd {
	tab, wsID := m.resolveTabForResult(msg.WorkspaceID, TerminalTabID(msg.TabID), "sidebar PTY restart")
	if tab == nil || tab.State == nil {
		return nil
	}
	ts := tab.State
	var stale bool
	withMu(&ts.mu, func() {
		stale = ts.State.ReaderGen != msg.Gen
	})
	if stale {
		logging.Debug("Dropping stale sidebar PTY restart for workspace %s tab %s: a newer reader already runs", wsID, msg.TabID)
		return nil
	}
	if ts.Terminal == nil || ts.Terminal.IsClosed() {
		withMu(&ts.mu, func() {
			ts.RestartBackoff = 0
		})
		return nil
	}
	return m.startPTYReader(wsID, tab.ID)
}
