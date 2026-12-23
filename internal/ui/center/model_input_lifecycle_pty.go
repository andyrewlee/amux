package center

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/perf"
	"github.com/andyrewlee/amux/internal/ui/common"
)

// updatePTYOutput handles PTYOutput.
func (m *Model) updatePTYOutput(msg PTYOutput) tea.Cmd {
	// Output read before a workspace rebind but delivered after it carries the
	// old ID; the exact-key lookup would miss and silently drop the payload —
	// a hole in the byte stream. Resolve like PTYFlush does.
	tab, wsID := m.resolveTabForResult(msg.WorkspaceID, msg.TabID, "PTYOutput")
	if tab == nil || tab.isClosed() {
		return nil
	}
	msg.WorkspaceID = wsID
	var stale bool
	withMu(&tab.mu, func() {
		stale = tab.State.ReaderGen != msg.Gen
	})
	if stale {
		logging.Debug("Dropping stale PTYOutput for tab %s: a newer reader already runs", msg.TabID)
		return nil
	}
	m.tracePTYOutput(tab, msg.Data)
	if detachCmd, consumed := m.handleBackgroundPTYPressure(msg, tab); consumed {
		return detachCmd
	}
	res := m.appendPTYOutput(tab, msg.Data)
	perf.Count("pty_output_bytes", int64(len(msg.Data)))
	now := time.Now()
	tab.LastOutputAt = now
	if m.isChatTab(tab) {
		tab.noteChatOutput(res, now)
	}
	if tab.FlushScheduled {
		return nil
	}
	tab.FlushScheduled = true
	tab.FlushPendingSince = tab.LastOutputAt
	quiet, _ := m.flushTiming(tab, m.isActiveTab(msg.WorkspaceID, msg.TabID))
	return common.SafeBatch(ptyFlushTick(msg.WorkspaceID, msg.TabID, quiet, false))
}

// handleBackgroundPTYPressure releases a hidden live view when its buffered
// output has remained above the pressure threshold. This is deliberately based
// on backlog rather than whether the agent itself is busy: detaching closes
// only amux's tmux client, while the tmux session and agent keep running.
//
// consumed reports that msg must not be appended. Besides a pressure detach,
// it also discards PTYOutput messages that were already queued when an earlier
// detach closed the reader.
func (m *Model) handleBackgroundPTYPressure(msg PTYOutput, tab *Tab) (detachCmd tea.Cmd, consumed bool) {
	if tab == nil {
		return nil, false
	}

	isActive := m.isActiveTab(msg.WorkspaceID, msg.TabID)
	now := time.Now()
	var (
		projectedBacklog int
		pressureSince    time.Time
		attached         bool
		sessionName      string
	)
	earlyConsumed := false
	earlyPass := false
	withMu(&tab.mu, func() {
		if tab.Detached && tab.discardDetachedPTYOutput {
			earlyConsumed = true
			return
		}
		if isActive {
			tab.backgroundPTYPressureSince = time.Time{}
			earlyPass = true
			return
		}

		projectedBacklog = len(tab.PendingOutput) + len(msg.Data)
		if projectedBacklog < ptyBackgroundDetachThreshold {
			tab.backgroundPTYPressureSince = time.Time{}
			earlyPass = true
			return
		}
		if tab.backgroundPTYPressureSince.IsZero() {
			tab.backgroundPTYPressureSince = now
		}
		pressureSince = tab.backgroundPTYPressureSince
		attached = tab.Running && tab.Agent != nil
		sessionName = tab.SessionName
		if sessionName == "" && tab.Agent != nil {
			sessionName = tab.Agent.Session
		}
	})
	if earlyConsumed {
		return nil, true
	}
	if earlyPass {
		return nil, false
	}

	// A single exceptionally large read must not pass through to the overflow
	// path merely to wait out the grace period.
	emergency := projectedBacklog >= ptyMaxBufferedBytes
	if !attached || sessionName == "" || (!emergency && now.Sub(pressureSince) < ptyBackgroundDetachGrace) {
		return nil, false
	}
	if !m.isChatTab(tab) {
		return nil, false
	}

	for index, candidate := range m.tabs.ByWorkspace[msg.WorkspaceID] {
		if candidate != tab {
			continue
		}
		logging.Warn(
			"detaching background tab %s after sustained PTY backlog: buffered %d bytes (agent continues in tmux session %s)",
			tab.ID,
			projectedBacklog,
			sessionName,
		)
		perf.Count("pty_background_pressure_detach", 1)
		detachCmd := m.detachTab(tab, index)
		if detachCmd == nil {
			return nil, false
		}
		withMu(&tab.mu, func() {
			tab.discardDetachedPTYOutput = true
		})
		return detachCmd, true
	}
	return nil, false
}

// updatePTYFlush handles PTYFlush.
func (m *Model) updatePTYFlush(msg PTYFlush) tea.Cmd {
	// A flush tick stamped before a workspace rebind carries the old ID; the
	// exact-key lookup would miss and leave FlushScheduled latched forever.
	tab, wsID := m.resolveTabForResult(msg.WorkspaceID, msg.TabID, "PTYFlush")
	if tab == nil || tab.isClosed() {
		return nil
	}
	msg.WorkspaceID = wsID
	isActive := m.isActiveTab(msg.WorkspaceID, msg.TabID)
	var catchUp bool
	withMu(&tab.mu, func() {
		if !isActive {
			tab.clearCatchUpLocked()
		} else {
			tab.expireCatchUpLocked()
		}
		catchUp = isActive && tab.catchUpActiveLocked()
	})
	quiet, maxInterval := m.flushTiming(tab, isActive)
	if delay, deferred := tab.State.FlushGate(time.Now(), quiet, maxInterval); deferred {
		return common.SafeBatch(ptyFlushTick(msg.WorkspaceID, msg.TabID, delay, catchUp))
	}
	if len(tab.PendingOutput) == 0 {
		return nil
	}

	take := m.takeFlushChunk(tab, isActive, catchUp)
	if take.parserResetPending {
		if take.actorWritesPending > 0 && m.isTabActorReady() {
			// The actor still owns writes parsed under the old state; retry
			// once it has drained them.
			tab.FlushScheduled = true
			tab.FlushPendingSince = time.Now()
			delay, _ := m.flushTiming(tab, isActive)
			return common.SafeBatch(ptyFlushTick(msg.WorkspaceID, msg.TabID, max(delay, time.Millisecond), catchUp))
		}
		tab.finishParserReset(take.actorWritesPending)
	}
	var cmds []tea.Cmd
	if len(take.chunk) > 0 {
		cmds = m.dispatchFlushChunk(tab, msg, take.chunk, take.hasMoreBuffered, take.visibleSeq, catchUp)
	}
	var catchUpStillActive bool
	withMu(&tab.mu, func() {
		catchUpStillActive = tab.catchUpActiveLocked()
	})
	if tab.State.RearmFlush(time.Now(), func() {
		withMu(&tab.mu, func() {
			tab.pendingOutputBytes = 0
		})
	}) {
		delay, _ := m.flushTiming(tab, isActive)
		cmds = append(cmds, ptyFlushTick(msg.WorkspaceID, msg.TabID, max(delay, time.Millisecond), catchUpStillActive))
	}
	return common.SafeBatch(cmds...)
}

// ptyFlushTick schedules the next flush attempt for a tab.
func ptyFlushTick(wsID string, tabID TabID, delay time.Duration, catchUp bool) tea.Cmd {
	return common.SafeTick(delay, func(time.Time) tea.Msg {
		return PTYFlush{WorkspaceID: wsID, TabID: tabID, CatchUp: catchUp}
	})
}
