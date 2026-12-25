package app

import (
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
)

// TestTmuxActivityCadence_OneScanPerInterval drives the real tick, request and
// result handlers through eight intervals of fake time. The cadence matters
// because the shared-scan owner lease outlives one interval but not two: a
// skipped interval hands ownership to another instance.
func TestTmuxActivityCadence_OneScanPerInterval(t *testing.T) {
	const intervals = 8
	synctest.Test(t, func(t *testing.T) {
		app := &App{tmuxAvailable: true, tmuxActivity: newTmuxActivityState()}
		msgs := make(chan tea.Msg)
		stop := make(chan struct{})
		run := func(cmds ...tea.Cmd) {
			for _, cmd := range cmds {
				if cmd == nil {
					continue
				}
				go func() {
					select {
					case msgs <- cmd():
					case <-stop:
					}
				}()
			}
		}

		start := time.Now()
		var scans, ticks []time.Duration
		// The startup pair from App.Init.
		run(app.startTmuxActivityTicker(), app.triggerTmuxActivityScan())
		deadline := time.After(intervals*tmuxActivityInterval + tmuxActivityInterval/2)
	loop:
		for {
			select {
			case msg := <-msgs:
				switch msg.(type) {
				case tmuxActivityResult:
					// No tmux service is wired, so each scan reports an error result.
					scans = append(scans, time.Since(start))
				case tmuxActivityTick:
					ticks = append(ticks, time.Since(start))
				}
				var cmds []tea.Cmd
				if !app.updateTmuxMsg(msg, &cmds) {
					t.Fatalf("message %T was not dispatched", msg)
				}
				run(cmds...)
			case <-deadline:
				break loop
			}
		}
		close(stop)
		// Let the one outstanding tick fire so the bubble can exit.
		time.Sleep(2 * tmuxActivityInterval)

		// One startup scan, then one per interval.
		if len(scans) != intervals+1 {
			t.Fatalf("scans at %v, want one at startup and one per %s interval", scans, tmuxActivityInterval)
		}
		for i, at := range scans {
			if want := time.Duration(i) * tmuxActivityInterval; at != want {
				t.Fatalf("scan %d ran at %s, want %s (all: %v)", i, at, want, scans)
			}
		}
		// Every handled tick schedules exactly one, so one tick per interval
		// means one is outstanding at any time.
		if len(ticks) != intervals {
			t.Fatalf("ticks at %v, want exactly one per interval: more than one chain is running", ticks)
		}
	})
}
