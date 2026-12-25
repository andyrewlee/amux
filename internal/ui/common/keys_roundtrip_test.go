package common

import (
	"fmt"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
)

// decodeKeyPress runs raw terminal input through the decoder Bubble Tea uses,
// so these tests see the messages the app really receives. Hand-built messages
// hid a bug here: they carried Text on Alt chords, which the decoder clears.
func decodeKeyPress(t *testing.T, raw string) tea.KeyPressMsg {
	t.Helper()
	var decoder uv.EventDecoder
	n, event := decoder.Decode([]byte(raw))
	press, ok := event.(uv.KeyPressEvent)
	if !ok || n != len(raw) {
		t.Fatalf("decoder read %d of %d bytes of %q as %T %v, want one key press", n, len(raw), raw, event, event)
	}
	return tea.KeyPressMsg(press)
}

// TestKeyToBytesRoundTripsLegacyInput pins the pass-through contract: input
// already in legacy form reaches the pane as the bytes the user's terminal sent.
func TestKeyToBytesRoundTripsLegacyInput(t *testing.T) {
	t.Parallel()

	var inputs []string
	// Every single byte: C0 controls, printable ASCII, DEL. BS is included:
	// it decodes as ctrl+h, which is the same byte.
	for b := 0; b <= 0x7f; b++ {
		inputs = append(inputs, string(rune(b)))
	}
	// The same bytes under Alt, minus the introducers that start a longer
	// sequence when more input follows. Alone they are Alt chords too.
	for b := 0; b <= 0x7f; b++ {
		switch b {
		case 'O', 'P', 'X', '[', ']', '^', '_':
			continue
		}
		inputs = append(inputs, "\x1b"+string(rune(b)))
	}
	inputs = append(inputs,
		"\x1bO", "\x1bP", "\x1bX", "\x1b[", "\x1b]", "\x1b^", "\x1b_",
		"é", "世", "\x1bé", "\x1b世",
		"\x1b[1;3D", "\x1b[1;5C", "\x1b[3;3~",
	)
	for _, raw := range inputs {
		t.Run(fmt.Sprintf("%q", raw), func(t *testing.T) {
			t.Parallel()
			msg := decodeKeyPress(t, raw)
			if got := KeyToBytes(msg); string(got) != raw {
				t.Errorf("KeyToBytes(%+v) = %q, want %q", msg.Key(), got, raw)
			}
		})
	}
}

// TestKeyToBytesMapsEnhancedInputToLegacy covers terminals that report keys in
// the kitty CSI-u or xterm modifyOtherKeys form. The pane never negotiated
// those protocols, so it must receive the legacy bytes.
func TestKeyToBytesMapsEnhancedInputToLegacy(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, raw, want string
	}{
		{"kitty alt+b", "\x1b[98;3u", "\x1bb"},
		{"kitty alt+shift+b without a shifted code", "\x1b[98;4u", "\x1bB"},
		{"kitty alt+shift+. with a shifted code", "\x1b[46:62;4u", "\x1b>"},
		{"modifyOtherKeys alt+b", "\x1b[27;3;98~", "\x1bb"},
		{"kitty ctrl+i", "\x1b[105;5u", "\t"},
		{"kitty ctrl+m", "\x1b[109;5u", "\r"},
		{"kitty ctrl+[", "\x1b[91;5u", "\x1b"},
		{"kitty ctrl+backslash", "\x1b[92;5u", "\x1c"},
		{"kitty ctrl+shift+2 is ctrl+@", "\x1b[50:64;6u", "\x00"},
		{"kitty ctrl+shift+6 is ctrl+^", "\x1b[54:94;6u", "\x1e"},
		{"kitty ctrl+shift+- is ctrl+_", "\x1b[45:95;6u", "\x1f"},
		{"kitty ctrl+shift+] keeps the bracket", "\x1b[93:125;6u", "\x1d"},
		{"kitty ctrl+shift+a", "\x1b[97:65;6u", "\x01"},
		{"modifyOtherKeys ctrl+shift+a", "\x1b[27;6;65~", "\x01"},
		{"kitty ctrl+alt+c", "\x1b[99;7u", "\x1b\x03"},

		// No legacy byte form carries these modifiers.
		{"super+c", "\x1b[99;9u", ""},
		{"alt+super+c", "\x1b[99;11u", ""},
		{"ctrl+super+c", "\x1b[99;13u", ""},
		{"alt+hyper+c", "\x1b[99;19u", ""},
		{"alt+meta+c", "\x1b[99;35u", ""},
		// Neither does a Ctrl chord outside the C0 block; dropping Ctrl would
		// send a different key.
		{"ctrl+alt+comma", "\x1b[44;7u", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			msg := decodeKeyPress(t, tt.raw)
			if got := KeyToBytes(msg); string(got) != tt.want {
				t.Errorf("KeyToBytes(%+v) = %q, want %q", msg.Key(), got, tt.want)
			}
		})
	}
}
