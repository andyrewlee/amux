package e2e

import (
	"time"

	"github.com/andyrewlee/amux/internal/testutil"
)

// Timeouts and poll intervals shared across the e2e suite. Each constant
// documents the real-world event it bounds so individual tests don't grow
// their own slightly-different numbers.
const (
	// exitConfirmTimeout bounds the wait for a killed app to be reaped. SIGKILL
	// is not negotiable, so only a badly loaded machine comes near it.
	exitConfirmTimeout = testutil.FinishTimeout

	// closeLoopTimeout bounds one full close-the-loop pass: app start, UI
	// render, fake-agent spawn inside tmux, and the keystroke bytes landing in
	// the agent's log file.
	closeLoopTimeout = testutil.FinishTimeout

	// workspaceAgentTimeout bounds workspace creation (git worktree add) plus
	// agent tab spawn and the matching tmux session appearing.
	workspaceAgentTimeout = testutil.FinishTimeout

	// persistenceTimeout bounds an app start/quit cycle around persisted tmux
	// sessions.
	persistenceTimeout = testutil.FinishTimeout

	// prefixInterKeyDelay spaces the keys of a leader-key sequence far enough
	// apart for the app's prefix-mode state machine to observe each key.
	prefixInterKeyDelay = 15 * time.Millisecond

	// prefixArmTimeout bounds the wait for the prefix palette after the
	// leader byte. The palette's footer is the only screen proof that
	// prefix mode armed — sending the command key before then types it into
	// the pane.
	prefixArmTimeout = testutil.FinishTimeout

	// dialogGestureTimeout bounds the wait for a confirmed dialog's title to
	// leave the screen.
	dialogGestureTimeout = testutil.FinishTimeout

	// wheelThrottleDelay paces wheel events past the app's 15ms wheel
	// throttle (mouseEventFilter in cmd/amux) so neither event is dropped.
	wheelThrottleDelay = 50 * time.Millisecond

	// sessionPollInterval paces tmux list-sessions polling; tmux session
	// state changes at human speed, so 200ms keeps subprocess churn low.
	sessionPollInterval = 200 * time.Millisecond

	// screenPollInterval paces rendered-screen polling for helpers that watch
	// the PTY screen without an update signal (e.g. never-contains checks).
	screenPollInterval = 150 * time.Millisecond

	// condPollInterval paces in-process condition polling (file contents,
	// in-memory flags) where checks are cheap.
	condPollInterval = 10 * time.Millisecond
)
