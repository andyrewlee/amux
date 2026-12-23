package center

import (
	"time"

	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/perf"
	"github.com/andyrewlee/amux/internal/ui/ptyio"
	"github.com/andyrewlee/amux/internal/vterm"
)

// appendPTYOutput buffers data for the next flush, trimming the oldest bytes
// when the tab is over its buffer cap.
func (m *Model) appendPTYOutput(tab *Tab, data []byte) ptyio.AppendResult {
	// parserReset bridges the actor-aware trim seed (SeedForTrim) to the
	// overflow noise-reset accounting (OnOverflowLocked): both run inside
	// AppendOutput and both need to know whether the terminal parser was
	// reset while computing the seed.
	parserReset := false
	return tab.State.AppendOutput(&tab.mu, data, ptyMaxBufferedBytes, ptyio.OutputHooks{
		OnCarryConsumed: func() {
			tab.activityANSIState = ansiActivityText
		},
		AfterAppendLocked: func(appendedLen int) {
			tab.pendingOutputBytes = len(tab.PendingOutput)
			tab.ptyBytesReceived += uint64(appendedLen)
		},
		SeedForTrim: func() (seed vterm.ParserCarryState) {
			seed, parserReset = tab.takeTrimSeed(m.isTabActorReady())
			return seed
		},
		OnOverflowLocked: func(overflow, retainedStart, prevPendingLen int) {
			tab.pendingOutputBytes = len(tab.PendingOutput)
			tab.settlePTYBytesLocked(overflow)
			if parserReset && retainedStart > prevPendingLen {
				tab.NoiseTrailing = nil
				tab.actorQueuedNoiseTrailing = tab.actorQueuedNoiseTrailing[:0]
			}
		},
		LogOverflow: func(droppedTotal int) {
			logging.Warn("PTY output overflow for tab %s: dropped %d bytes (buffer cap %d)", tab.ID, droppedTotal, ptyMaxBufferedBytes)
		},
		DropBytesCounter: "pty_output_drop_bytes",
		DropCounter:      "pty_output_drop",
	})
}

// takeTrimSeed returns the parser state at the start of the buffered output,
// for an overflow trim to resume from, and reports whether it reset the
// terminal parser to match. While a live actor still has writes queued the
// reset has to wait for them, so it is only marked pending.
func (t *Tab) takeTrimSeed(actorReady bool) (seed vterm.ParserCarryState, parserReset bool) {
	withMu(&t.mu, func() {
		if t.Terminal == nil {
			return
		}
		if actorReady && t.actorWritesPending > 0 {
			if !t.parserResetPending {
				seed = t.actorQueuedCarry
				t.parserResetPending = true
			}
			return
		}
		seed = t.Terminal.ParserCarryState()
		if t.actorWritesPending > 0 {
			t.abandonQueuedWritesLocked()
			t.clearActorQueueLocked()
		}
		t.Terminal.ResetParserState()
		parserReset = true
	})
	return seed, parserReset
}

// flushTake is what takeFlushChunk read under the tab lock.
type flushTake struct {
	chunk              []byte
	hasMoreBuffered    bool
	visibleSeq         uint64
	parserResetPending bool // no chunk is taken until the reset is finished
	actorWritesPending int
}

// takeFlushChunk removes the next chunk to write from the tab's buffer.
func (m *Model) takeFlushChunk(tab *Tab, isActive, catchUp bool) (take flushTake) {
	maxChunk := ptyio.PtyFlushChunkSize
	if isActive {
		maxChunk = ptyFlushChunkSizeActive
	}
	if catchUp && m.isTabActorReady() {
		maxChunk = max(maxChunk, ptyFlushChunkSizeCatchUp)
	}
	withMu(&tab.mu, func() {
		if tab.Terminal == nil {
			return
		}
		take.parserResetPending = tab.parserResetPending
		take.actorWritesPending = tab.actorWritesPending
		if take.parserResetPending {
			return
		}
		take.chunk = tab.State.TakeFlushChunkLocked(maxChunk)
		if len(take.chunk) > 0 {
			tab.pendingOutputBytes = len(tab.PendingOutput)
			take.hasMoreBuffered = len(tab.PendingOutput) > 0
			take.visibleSeq = tab.pendingVisibleSeq
		}
	})
	return take
}

// finishParserReset performs a reset takeTrimSeed left pending, once no live
// actor will drain the actorWritesPending writes that were blocking it.
func (t *Tab) finishParserReset(actorWritesPending int) {
	withMu(&t.mu, func() {
		if t.Terminal != nil {
			if actorWritesPending > 0 {
				t.abandonQueuedWritesLocked()
			}
			t.Terminal.ResetParserState()
			t.activityANSIState = ansiActivityText
		}
		t.clearActorQueueLocked()
	})
}

// abandonQueuedWritesLocked settles bytes queued to an actor that will never
// apply them; the epoch bump makes any late apply a no-op.
func (t *Tab) abandonQueuedWritesLocked() {
	t.settlePTYBytesLocked(t.actorQueuedBytes)
	t.actorQueuedBytes = 0
	t.actorWriteEpoch++
	t.NoiseTrailing = nil
}

// clearActorQueueLocked marks the actor queue empty with no reset owed.
func (t *Tab) clearActorQueueLocked() {
	t.parserResetPending = false
	t.actorWritesPending = 0
	t.actorQueuedCarry = vterm.ParserCarryState{}
	t.actorQueuedNoiseTrailing = t.actorQueuedNoiseTrailing[:0]
}

// noteChatOutput updates a chat tab's activity tracking for appended output.
func (t *Tab) noteChatOutput(res ptyio.AppendResult, now time.Time) {
	withMu(&t.mu, func() {
		if t.bootstrapActivity &&
			!t.bootstrapLastOutputAt.IsZero() &&
			now.Sub(t.bootstrapLastOutputAt) >= bootstrapQuietGap {
			t.bootstrapActivity = false
			t.bootstrapLastOutputAt = time.Time{}
		}
		if res.Overflowed {
			// The trim boundary is always parser-clean: retained bytes
			// begin in text (TrimOverflow only cuts at text/ESC-safe
			// points, or drops everything and carries the in-flight
			// sequence into the next append). Seed the new-bytes scan
			// from text instead of rescanning the retained prefix (up
			// to the full buffer cap) to reconstruct the activity state
			// at the new bytes' interior start. When retained old bytes
			// do sit ahead of them the true interior state may differ —
			// the error only over-counts visibility (mid-sequence bytes
			// read as text), the safe direction for an activity tracker.
			perf.Count("pty_overflow_carry_seed", 1)
			t.activityANSIState = ansiActivityText
		}
	})
	if t.consumeActivityVisibility(retainedNewOutput(res)) {
		withMu(&t.mu, func() {
			t.pendingVisibleOutput = true
			t.pendingVisibleSeq++
		})
	}
}

// retainedNewOutput returns the part of the appended bytes that survived an
// overflow trim.
func retainedNewOutput(res ptyio.AppendResult) []byte {
	if !res.Overflowed || res.RetainedStart <= res.PrevPendingLen {
		return res.Data
	}
	dropped := res.RetainedStart - res.PrevPendingLen
	if dropped >= len(res.Data) {
		return nil
	}
	return res.Data[dropped:]
}
