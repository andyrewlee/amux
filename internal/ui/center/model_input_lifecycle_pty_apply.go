package center

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// dispatchFlushChunk delivers a flush chunk either through the tab actor (the
// fast path) or via a synchronous apply, handling actor enqueue, send-failure
// rollback, the synchronous apply, and publishing the last-output activity tag.
// It returns the commands to batch (cursor refresh + tag write).
func (m *Model) dispatchFlushChunk(tab *Tab, msg PTYFlush, chunk []byte, hasMoreBuffered bool, visibleSeq uint64, catchUp bool) []tea.Cmd {
	var cmds []tea.Cmd
	tagSessionName := ""
	if m.isTabActorReady() {
		cmds, tagSessionName = m.dispatchFlushChunkViaActor(tab, msg, chunk, hasMoreBuffered, visibleSeq, catchUp)
	} else {
		var cmd tea.Cmd
		cmd, tagSessionName = m.applyFlushChunkSync(tab, msg.WorkspaceID, chunk, hasMoreBuffered, visibleSeq, false)
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if tagSessionName != "" {
		m.markActivityTagForFlush(tagSessionName)
	}
	return cmds
}

// dispatchFlushChunkViaActor enqueues the chunk and sends it to the tab actor.
// A successful send returns no commands (the actor applies it asynchronously).
// A failed send is rolled back; if the rollback leaves the chunk to apply, it is
// applied synchronously here. Returns any cursor-refresh command and the activity
// tag to publish.
func (m *Model) dispatchFlushChunkViaActor(tab *Tab, msg PTYFlush, chunk []byte, hasMoreBuffered bool, visibleSeq uint64, catchUp bool) (cmds []tea.Cmd, tagSessionName string) {
	prevEpoch, prevCarry, prevNoiseTrailing, filtered, noiseAfter := enqueueActorWrite(tab, chunk)
	if m.sendTabEvent(tabEvent{
		tab:             tab,
		workspaceID:     msg.WorkspaceID,
		tabID:           msg.TabID,
		kind:            tabEventWriteOutput,
		output:          chunk,
		filteredOutput:  filtered,
		noiseAfter:      noiseAfter,
		writeEpoch:      prevEpoch,
		catchUp:         catchUp,
		hasMoreBuffered: hasMoreBuffered,
		visibleSeq:      visibleSeq,
	}) {
		return nil, ""
	}
	var rebuffered, dropWrite bool
	chunk, hasMoreBuffered, rebuffered, dropWrite = recoverFailedActorSend(
		tab, chunk, prevEpoch, prevCarry, prevNoiseTrailing, catchUp, hasMoreBuffered,
	)
	if rebuffered || dropWrite {
		return nil, ""
	}
	cmd, tagSessionName := m.applyFlushChunkSync(tab, msg.WorkspaceID, chunk, hasMoreBuffered, visibleSeq, true)
	if cmd != nil {
		cmds = append(cmds, cmd)
	}
	return cmds, tagSessionName
}

// applyFlushChunkSync writes a flush chunk to the terminal on the UI goroutine
// (the synchronous fallback used when the actor is not ready, or after an actor
// send-failure rollback that leaves the chunk to apply directly). When
// updateActorCarry is set (post-rollback actor path) it also snapshots the actor
// queued carry/noise so a later actor write resumes from the applied state. It
// returns an optional cursor-refresh command and the activity tag to publish.
func (m *Model) applyFlushChunkSync(tab *Tab, workspaceID string, chunk []byte, hasMoreBuffered bool, visibleSeq uint64, updateActorCarry bool) (cmd tea.Cmd, tagSessionName string) {
	suppressRedraw := false
	withMu(&tab.mu, func() {
		if tab.Terminal != nil {
			// applyPTYChunkLocked emits the per-flush processed/filtered counters.
			_, suppressRedraw, tagSessionName = m.applyPTYChunkLocked(tab, chunk, hasMoreBuffered, visibleSeq)
			if updateActorCarry {
				tab.actorQueuedCarry = tab.Terminal.ParserCarryState()
				tab.actorQueuedNoiseTrailing = append(tab.actorQueuedNoiseTrailing[:0], tab.NoiseTrailing...)
			}
		}
	})
	if !suppressRedraw {
		cmd = m.scheduleChatCursorRefresh(tab, workspaceID, time.Now())
	}
	return cmd, tagSessionName
}

// applyPTYChunkLocked filters chunk for known PTY noise, writes it to the
// terminal, updates visible-activity state and catch-up accounting, and emits
// the per-flush perf counters. The caller must hold tab.mu and have verified
// tab.Terminal != nil. It returns the filtered byte count, whether the
// post-write redraw should be suppressed, and the activity tag to publish.
func (m *Model) applyPTYChunkLocked(tab *Tab, chunk []byte, hasMoreBuffered bool, visibleSeq uint64) (filteredLen int, suppressRedraw bool, tagSessionName string) {
	filtered := tab.State.WriteFilteredChunkLocked(tab.Terminal.Write, chunk)
	filteredLen = len(filtered)
	if !hasMoreBuffered {
		// Stream paused at the flush boundary: release a held `name(N)`
		// tail — far more likely a real prompt than a split diagnostic.
		filteredLen += tab.State.FlushNoiseTrailingLocked(tab.Terminal.Write)
	}
	// Activity state intentionally tracks visible terminal mutations only.
	// Noise-only chunks are filtered above and must not update activity tags.
	// We still run this to clear pending visible state when no mutation occurred.
	tagSessionName, _ = m.noteVisibleActivityLockedWithOutput(tab, hasMoreBuffered, visibleSeq, filtered)
	catchUpBefore, catchUpAfter := tab.settlePTYBytesLocked(len(chunk))
	suppressRedraw = catchUpBefore && catchUpAfter
	return filteredLen, suppressRedraw, tagSessionName
}
