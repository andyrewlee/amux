package app

import (
	"testing"
)

// These tests cover the two ticker/trigger entry points in app_tmux_activity.go:
//   - startTmuxActivityTicker: advances the ticker generation and returns a
//     (non-nil) scheduling command.
//   - triggerTmuxActivityScan: returns a command that, when run, yields a
//     tmuxActivityScanRequest stamped with the scan generation captured at
//     trigger time.
//
// Both functions only manipulate in-memory bookkeeping and build tea.Cmds; they
// do not exec tmux/git or require a live Bubble Tea program, so they are fully
// unit-testable here. The command produced by startTmuxActivityTicker wraps a
// 5s tea.Tick, so we assert its synchronous side effect (the token bump) and
// that a command is returned, rather than running the tick. The cadence the
// pieces add up to is covered in app_tmux_activity_cadence_test.go.

func TestStartTmuxActivityTicker_BumpsTokenAndSchedules(t *testing.T) {
	tests := []struct {
		name       string
		startToken activityTickerToken
		wantToken  activityTickerToken
	}{
		{name: "from zero", startToken: 0, wantToken: 1},
		{name: "from positive", startToken: 41, wantToken: 42},
		{name: "from negative", startToken: -3, wantToken: -2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := &App{tmuxActivity: tmuxActivityState{tickerToken: tt.startToken, token: 6}}

			cmd := app.startTmuxActivityTicker()

			if cmd == nil {
				t.Fatal("expected a non-nil scheduling command")
			}
			if app.tmuxActivity.tickerToken != tt.wantToken {
				t.Fatalf("ticker token = %d, want %d (must bump by exactly one)", app.tmuxActivity.tickerToken, tt.wantToken)
			}
			if app.tmuxActivity.token != 6 {
				t.Fatalf("scan token = %d, want unchanged 6 (a ticker start must not orphan a running scan)", app.tmuxActivity.token)
			}
		})
	}
}

func TestStartTmuxActivityTicker_MonotonicAcrossCalls(t *testing.T) {
	app := &App{}

	for i := 1; i <= 4; i++ {
		cmd := app.startTmuxActivityTicker()
		if cmd == nil {
			t.Fatalf("call %d: expected a non-nil scheduling command", i)
		}
		if got := app.tmuxActivity.tickerToken; got != activityTickerToken(i) {
			t.Fatalf("call %d: ticker token = %d, want %d", i, got, i)
		}
	}
}

func TestTriggerTmuxActivityScan_EmitsRequestWithCurrentToken(t *testing.T) {
	tests := []struct {
		name  string
		token activityScanToken
	}{
		{name: "zero token", token: 0},
		{name: "positive token", token: 9},
		{name: "negative token", token: -7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := &App{tmuxActivity: tmuxActivityState{token: tt.token}}

			cmd := app.triggerTmuxActivityScan()
			if cmd == nil {
				t.Fatal("expected a non-nil trigger command")
			}

			// triggerTmuxActivityScan must NOT advance the generation token; the
			// scan it asks for does that when it starts.
			if app.tmuxActivity.token != tt.token {
				t.Fatalf("token mutated to %d, want unchanged %d", app.tmuxActivity.token, tt.token)
			}

			msg := cmd()
			request, ok := msg.(tmuxActivityScanRequest)
			if !ok {
				t.Fatalf("expected tmuxActivityScanRequest, got %T", msg)
			}
			if request.Token != tt.token {
				t.Fatalf("request token = %d, want %d", request.Token, tt.token)
			}
		})
	}
}

func TestTriggerTmuxActivityScan_CapturesTokenAtTriggerTime(t *testing.T) {
	// The closure must snapshot the token when triggerTmuxActivityScan is called,
	// not when the returned command runs. Mutating the token afterwards must not
	// change the request that was already queued.
	app := &App{tmuxActivity: tmuxActivityState{token: 5}}

	cmd := app.triggerTmuxActivityScan()
	if cmd == nil {
		t.Fatal("expected a non-nil trigger command")
	}

	// A later scan generation begins before the queued command is delivered.
	app.tmuxActivity.token = 99

	msg := cmd()
	request, ok := msg.(tmuxActivityScanRequest)
	if !ok {
		t.Fatalf("expected tmuxActivityScanRequest, got %T", msg)
	}
	if request.Token != 5 {
		t.Fatalf("request token = %d, want 5 (token captured at trigger time)", request.Token)
	}
}

func TestHandleTmuxActivityTick_StaleTickerGenerationOnlyReschedules(t *testing.T) {
	// A tick from a replaced ticker generation is dropped by
	// handleTmuxActivityTick, which the handler signals by only rescheduling the
	// ticker (one cmd) without starting a scan.
	app := &App{
		tmuxActivity:  tmuxActivityState{tickerToken: 3, token: 8},
		tmuxAvailable: true,
	}
	stale := tmuxActivityTick{Token: app.tmuxActivity.tickerToken}

	// Generation advances (a fresh ticker started) before the stale tick lands.
	app.startTmuxActivityTicker()
	if app.tmuxActivity.tickerToken != 4 {
		t.Fatalf("ticker token = %d, want 4 after ticker restart", app.tmuxActivity.tickerToken)
	}

	cmds := app.handleTmuxActivityTick(stale)
	if len(cmds) != 1 {
		t.Fatalf("expected only ticker reschedule for stale tick, got %d cmds", len(cmds))
	}
	if app.tmuxActivity.scanEntry().InFlight() {
		t.Fatal("expected no scan to start for a stale tick")
	}
	if app.tmuxActivity.token != 8 {
		t.Fatalf("scan token = %d, want unchanged 8", app.tmuxActivity.token)
	}
}

func TestTriggerTmuxActivityScan_StaleRequestIgnoredByHandler(t *testing.T) {
	// A scan that started after the trigger already did what it asked for, so
	// the request must neither start another nor schedule a tick.
	app := &App{
		tmuxActivity:  tmuxActivityState{token: 3},
		tmuxAvailable: true,
	}
	request, ok := app.triggerTmuxActivityScan()().(tmuxActivityScanRequest)
	if !ok {
		t.Fatal("expected tmuxActivityScanRequest from trigger command")
	}

	app.tmuxActivity.token = 4
	if cmd := app.handleTmuxActivityScanRequest(request); cmd != nil {
		t.Fatal("expected no command for a stale request")
	}
	if app.tmuxActivity.scanEntry().InFlight() {
		t.Fatal("expected no scan to start for a stale request")
	}
}

func TestHandleTmuxActivityTick_FreshTickStartsScan(t *testing.T) {
	// Counterpart to the stale case: a tick whose token matches the current
	// ticker generation (and tmux is available, no scan in flight) starts a scan,
	// so the handler returns both the reschedule and the scan command.
	app := &App{
		tmuxActivity:  tmuxActivityState{tickerToken: 2, token: 8},
		tmuxAvailable: true,
	}

	cmds := app.handleTmuxActivityTick(tmuxActivityTick{Token: 2})
	if len(cmds) != 2 {
		t.Fatalf("expected reschedule + scan for fresh tick, got %d cmds", len(cmds))
	}
	if !app.tmuxActivity.scanEntry().InFlight() {
		t.Fatal("expected scan to be marked in flight for a fresh tick")
	}
	if app.tmuxActivity.token != 9 {
		t.Fatalf("expected scan generation token to advance to 9, got %d", app.tmuxActivity.token)
	}
	if app.tmuxActivity.tickerToken != 2 {
		t.Fatalf("ticker token = %d, want unchanged 2: a scan must not make its own ticker's next tick stale",
			app.tmuxActivity.tickerToken)
	}
}

func TestTriggerTmuxActivityScan_FreshRequestStartsScan(t *testing.T) {
	app := &App{
		tmuxActivity:  tmuxActivityState{tickerToken: 2, token: 8},
		tmuxAvailable: true,
	}

	request, ok := app.triggerTmuxActivityScan()().(tmuxActivityScanRequest)
	if !ok {
		t.Fatal("expected tmuxActivityScanRequest from trigger command")
	}

	if cmd := app.handleTmuxActivityScanRequest(request); cmd == nil {
		t.Fatal("expected a scan command for a fresh request")
	}
	if !app.tmuxActivity.scanEntry().InFlight() {
		t.Fatal("expected scan to be marked in flight for a fresh request")
	}
	if app.tmuxActivity.token != 9 {
		t.Fatalf("expected scan generation token to advance to 9, got %d", app.tmuxActivity.token)
	}
}
