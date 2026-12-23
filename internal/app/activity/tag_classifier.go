package activity

import (
	"time"

	"github.com/andyrewlee/amux/internal/tmux"
)

// tagClassifier accumulates the per-session routing decisions made while reading
// output tags: which sessions to push through pane-delta hysteresis (fallback),
// which to suppress capture for (recent input), preseeded baselines, the set
// seen this scan, and any workspaces already proven active by a visible delta.
type tagClassifier struct {
	infoBySession           map[string]SessionInfo
	recentActivityBySession map[string]bool
	states                  map[string]*SessionState
	opts                    tmux.Options
	captureFn               CaptureFn
	hashFn                  HashFn
	now                     time.Time

	active            map[string]bool
	fallback          []tmux.SessionActivity
	suppressedByInput map[string]bool
	preseededStates   map[string]*SessionState
	seenChatSessions  map[string]bool
}

func (c *tagClassifier) markSeenFallback(name string, session tmux.SessionActivity) {
	c.seenChatSessions[name] = true
	c.fallback = append(c.fallback, session)
}

// classify routes a single tagged session into the accumulators.
func (c *tagClassifier) classify(snapshot TaggedSession) {
	name := snapshot.Session.Name
	info, ok := c.infoBySession[name]
	if !IsChatSession(snapshot.Session, info, ok) {
		return
	}
	if !IsRunningSession(info, ok) {
		return
	}
	if !snapshot.HasLastOutput {
		if HasRecentUserInput(snapshot, c.now) {
			PrepareStaleTagFallbackState(name, c.states)
			c.suppressedByInput[name] = true
			c.markSeenFallback(name, snapshot.Session)
			return
		}
		c.markSeenFallback(name, snapshot.Session)
		return
	}
	age := c.now.Sub(snapshot.LastOutputAt)
	if age >= 0 && age <= OutputWindow {
		c.classifyFreshOutput(snapshot, info, ok)
		return
	}
	c.classifyStaleOutput(snapshot, age, ok)
}

// classifyFreshOutput handles sessions whose output tag is within OutputWindow.
func (c *tagClassifier) classifyFreshOutput(snapshot TaggedSession, info SessionInfo, ok bool) {
	name := snapshot.Session.Name
	if IsLikelyUserEcho(snapshot) {
		PrepareStaleTagFallbackState(name, c.states)
		c.suppressedByInput[name] = true
		c.markSeenFallback(name, snapshot.Session)
		return
	}
	// Fresh output tags without recent tmux window activity are often
	// control-sequence churn (no visible pane delta). Route these through
	// hysteresis fallback instead of immediate active.
	if !HasRecentWindowActivity(name, c.recentActivityBySession) {
		PrepareStaleTagFallbackState(name, c.states)
		// Seeds baseline hash (calls capture-pane for uninitialized states);
		// hysteresis will capture again — acceptable cost.
		SeedFreshTagFallbackBaseline(name, c.states, c.preseededStates, c.opts, c.captureFn, c.hashFn)
		c.markSeenFallback(name, snapshot.Session)
		return
	}
	// Known tabs are evaluated via pane-delta hysteresis even when tags are
	// fresh, which avoids persistent "active" false positives from non-meaningful
	// tag churn.
	//
	// Behavioral note: unlike stale-tag fallback (which clears the hold timer via
	// PrepareStaleTagFallbackState), this path preserves it. A session recently
	// above threshold stays active for HoldDuration even if the next hysteresis
	// capture fails or shows unchanged content, preventing a single transient
	// failure from immediately deactivating a known active tab.
	if ok {
		// Cap score only; SeedFreshTagFallbackBaseline resets score for
		// uninitialized states anyway, so capping is a no-op there.
		if state := c.states[name]; state != nil && state.Score > ScoreThreshold {
			state.Score = ScoreThreshold
		}
		// For uninitialized states this captures once to seed the baseline
		// hash; the hysteresis pass reuses that seed (via preseededStates)
		// instead of capturing the same pane again this scan.
		SeedFreshTagFallbackBaseline(name, c.states, c.preseededStates, c.opts, c.captureFn, c.hashFn)
		c.markSeenFallback(name, snapshot.Session)
		return
	}
	// Unknown sessions that fail visible-delta validation are intentionally
	// skipped from fallback; FreshTagVisibleActivity already decayed/updated state.
	if !FreshTagVisibleActivity(name, c.states, c.preseededStates, c.now, c.opts, c.captureFn, c.hashFn) {
		c.seenChatSessions[name] = true
		return
	}
	c.seenChatSessions[name] = true
	if workspaceID := WorkspaceIDForSession(snapshot.Session, info, ok); workspaceID != "" {
		if st := c.states[name]; st != nil {
			st.LastWorkingAt = c.now
		}
		c.active[workspaceID] = true
	}
}

// classifyStaleOutput handles sessions whose output tag is older than
// OutputWindow (or future-dated), routing them to pane-delta fallback when
// warranted.
func (c *tagClassifier) classifyStaleOutput(snapshot TaggedSession, age time.Duration, ok bool) {
	name := snapshot.Session.Name
	// Future-dated tags are suspicious (clock skew or stale writes); fall back to
	// pane-delta for safety.
	if age < 0 {
		PrepareStaleTagFallbackState(name, c.states)
		c.markSeenFallback(name, snapshot.Session)
		return
	}
	if HasRecentUserInput(snapshot, c.now) {
		PrepareStaleTagFallbackState(name, c.states)
		c.suppressedByInput[name] = true
		c.markSeenFallback(name, snapshot.Session)
		return
	}
	// Stale-tag fallback is gated by recent tmux activity to avoid capture-pane
	// work on long-idle sessions each scan.
	if HasRecentWindowActivity(name, c.recentActivityBySession) {
		PrepareStaleTagFallbackState(name, c.states)
		c.markSeenFallback(name, snapshot.Session)
		return
	}
	if ok {
		// Known sessions were observed in this scan but intentionally skipped for
		// expensive fallback capture. Mark them seen so we preserve hysteresis
		// state instead of hard-resetting it.
		PrepareStaleTagFallbackState(name, c.states)
		c.seenChatSessions[name] = true
	}
}
