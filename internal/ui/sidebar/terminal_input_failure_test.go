package sidebar

import (
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/messages"
)

// One failed send is one lost session and one message: input typed between the
// failure and its report adds nothing, and neither does a repeated report.
func TestSidebarInputFailureToastsOnce(t *testing.T) {
	m, _, _, sink := inputBoundModel(t, func(string) error { return errors.New("pty exploded") })
	m.Update(tea.KeyPressMsg{Code: 'x'})
	failure := awaitInputFailure(t, sink)

	m.Update(tea.KeyPressMsg{Code: 'y'})
	m.Update(tea.PasteMsg{Content: "z"})
	m.SendToTerminal("\x00")
	if len(sink) != 0 {
		t.Fatalf("input refused by a failed binding surfaced %#v", <-sink)
	}

	_, cmd := m.Update(failure)
	if cmd == nil {
		t.Fatal("the detach was not reported to the user")
	}
	want := messages.Toast{Level: messages.ToastWarning, Message: "Session disconnected - scroll history preserved"}
	if got := cmd(); got != want {
		t.Fatalf("toast = %#v, want %#v", got, want)
	}
	if _, again := m.Update(failure); again != nil {
		t.Fatal("a failure from a retired binding must not toast")
	}
	if len(sink) != 0 {
		t.Fatalf("the detach surfaced a second message: %#v", <-sink)
	}
}
