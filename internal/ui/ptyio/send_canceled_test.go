package ptyio

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

// TestSendPTYMsgNeverSendsAfterCancel repeats because a plain select between a
// closed cancel and a channel with room picks either one at random.
func TestSendPTYMsgNeverSendsAfterCancel(t *testing.T) {
	cancel := make(chan struct{})
	close(cancel)
	for range 200 {
		msgCh := make(chan tea.Msg, 1)
		if SendPTYMsg(msgCh, cancel, "stopped") || len(msgCh) != 0 {
			t.Fatal("SendPTYMsg() delivered a message for a canceled reader")
		}
	}
}
