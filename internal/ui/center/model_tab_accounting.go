package center

import (
	"time"

	"github.com/andyrewlee/amux/internal/vterm"
)

func (t *Tab) normalizePTYAccountingLocked() {
	if t == nil {
		return
	}
	if t.ptyBytesReceived < t.ptyBytesSettled {
		t.ptyBytesReceived = t.ptyBytesSettled
	}
	outstanding := nonNegativeByteCount(t.pendingOutputBytes)
	outstanding += nonNegativeByteCount(t.actorQueuedBytes)
	minReceived := t.ptyBytesSettled + outstanding
	if t.ptyBytesReceived < minReceived {
		t.ptyBytesReceived = minReceived
	}
}

func nonNegativeByteCount(v int) uint64 {
	if v <= 0 {
		return 0
	}
	return uint64(v)
}

func (t *Tab) resetPTYStateLocked() {
	if t == nil {
		return
	}
	t.PendingOutput = nil
	t.pendingOutputBytes = 0
	t.clearCatchUpLocked()
	t.ptyBytesReceived = 0
	t.ptyBytesSettled = 0
	t.backgroundPTYPressureSince = time.Time{}
	t.NoiseTrailing = nil
	t.actorQueuedBytes = 0
}

func (t *Tab) clearCatchUpLocked() {
	if t == nil {
		return
	}
	t.catchUpPendingOutput = false
	t.catchUpTargetBytes = 0
}

// resetActorWriteStateLocked resets all per-(re)attach actor-write and parser
// state for a terminal that is being attached or recreated. The caller must
// hold t.mu and t.Terminal must be non-nil (the final line reads
// t.Terminal.ParserCarryState()). This sequence was duplicated byte-for-byte at
// the reattach and recreate sites; a field addition or ordering fix now happens
// once rather than being mirrored across both.
func (t *Tab) resetActorWriteStateLocked() {
	t.parserResetPending = false
	t.settlePTYBytesLocked(t.actorQueuedBytes)
	t.actorQueuedBytes = 0
	t.actorWritesPending = 0
	t.actorWriteEpoch++
	t.clearCatchUpLocked()
	t.pendingOutputBytes = len(t.PendingOutput)
	t.OverflowTrimCarry = vterm.ParserCarryState{}
	t.NoiseTrailing = nil
	t.actorQueuedNoiseTrailing = t.actorQueuedNoiseTrailing[:0]
	t.actorQueuedCarry = t.Terminal.ParserCarryState()
	t.pendingInitialTask = ""
}

func (t *Tab) expireCatchUpLocked() {
	if t == nil {
		return
	}
	if t.catchUpPendingOutput && t.ptyBytesSettled >= t.catchUpTargetBytes {
		t.clearCatchUpLocked()
	}
}

func (t *Tab) catchUpActiveLocked() bool {
	if t == nil {
		return false
	}
	t.normalizePTYAccountingLocked()
	return t.catchUpPendingOutput && t.ptyBytesSettled < t.catchUpTargetBytes
}

func (t *Tab) latchCatchUpLocked() bool {
	if t == nil {
		return false
	}
	t.normalizePTYAccountingLocked()
	t.expireCatchUpLocked()
	if t.ptyBytesSettled >= t.ptyBytesReceived {
		t.clearCatchUpLocked()
		return false
	}
	t.catchUpPendingOutput = true
	t.catchUpTargetBytes = t.ptyBytesReceived
	return true
}

func (t *Tab) settlePTYBytesLocked(n int) (before, after bool) {
	if t == nil {
		return false, false
	}
	before = t.catchUpActiveLocked()
	if n > 0 {
		t.normalizePTYAccountingLocked()
		t.ptyBytesSettled += uint64(n)
		if t.ptyBytesSettled > t.ptyBytesReceived {
			t.ptyBytesSettled = t.ptyBytesReceived
		}
	}
	t.expireCatchUpLocked()
	after = t.catchUpActiveLocked()
	return before, after
}
