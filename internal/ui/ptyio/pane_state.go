package ptyio

import (
	"time"

	"github.com/andyrewlee/amux/internal/tmux"
)

// PaneStateProbeFreshness is how long a probed pane screen state stays
// authoritative. A pane's screen changes rarely (agents enter the alternate
// screen at startup and stay there), so probing on every scroll event would be
// waste; the cache only needs to be fresh enough that a pane which did switch
// screens is re-read on the next interaction.
const PaneStateProbeFreshness = 2 * time.Second

// ProbePaneAlternateScreen reads the pane's authoritative screen state
// (`alternate_on`) from tmux for vterm.SetPaneAlternateScreen. tmux absorbs the
// pane's own 1049h/1049l, so no parsed byte can stand in for this. ok=false
// means the state could not be read and the caller keeps what it had.
//
// It costs a tmux round-trip, which a busy server can stretch to hundreds of
// milliseconds: never call it on the Update goroutine or under a pane lock.
func ProbePaneAlternateScreen(sessionName string, opts tmux.Options) (alt, ok bool) {
	probe, err := ProbeSessionFn(sessionName, opts)
	if err != nil || !probe.Exists || !probe.PaneMeta.ModeState.HasState {
		return false, false
	}
	return probe.PaneMeta.ModeState.AltScreen, true
}
