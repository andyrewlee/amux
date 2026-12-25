package common

import (
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
)

// xtermModParam returns the xterm CSI modifier parameter (1 + shift(1) +
// alt(2) + ctrl(4)) for the encodable modifier bits, or 0 when no encodable
// modifier is held. Super/hyper/meta have no legacy CSI encoding and are
// ignored, matching what terminals actually emit for these sequences.
func xtermModParam(mod tea.KeyMod) int {
	param := 0
	if mod&tea.ModShift != 0 {
		param += 1
	}
	if mod&tea.ModAlt != 0 {
		param += 2
	}
	if mod&tea.ModCtrl != 0 {
		param += 4
	}
	if param == 0 {
		return 0
	}
	return param + 1
}

// csiKey renders a letter-form CSI navigation key (arrows 'A'-'D', 'H' home,
// 'F' end) in its unmodified or modifier-parameter form; csiKey('D', 2) is
// shift+left ("\x1b[1;2D"). Agent TUIs key off the exact sequence — e.g.
// plan-approval prompts answer to shift+arrow — so dropping the modifier
// changes which key the agent sees.
func csiKey(final byte, mod tea.KeyMod) []byte {
	if p := xtermModParam(mod); p != 0 {
		return []byte{0x1b, '[', '1', ';', '0' + byte(p), final}
	}
	return []byte{0x1b, '[', final}
}

// csiTildeKey renders a tilde-form CSI key ('2' insert, '3' delete, '5'
// pgup, '6' pgdown, and the F5-F12 finals) in its unmodified or
// modifier-parameter form; csiTildeKey("3", 5) is ctrl+delete ("\x1b[3;5~").
func csiTildeKey(num string, mod tea.KeyMod) []byte {
	seq := append([]byte{0x1b, '['}, num...)
	if p := xtermModParam(mod); p != 0 {
		seq = append(seq, ';', '0'+byte(p))
	}
	return append(seq, '~')
}

// fKeySS3 and fKeyTilde encode F1-F12 in xterm form. F1-F4 ride SS3 P/Q/R/S
// unmodified (SS3 cannot carry modifiers, so modified forms use CSI 1;mX);
// F5-F12 use tilde finals, which skip 16 and 22 — xterm reserved them
// against historical rxvt conflicts.
var (
	fKeySS3 = map[rune]byte{
		tea.KeyF1: 'P', tea.KeyF2: 'Q', tea.KeyF3: 'R', tea.KeyF4: 'S',
	}
	fKeyTilde = map[rune]string{
		tea.KeyF5: "15", tea.KeyF6: "17", tea.KeyF7: "18", tea.KeyF8: "19",
		tea.KeyF9: "20", tea.KeyF10: "21", tea.KeyF11: "23", tea.KeyF12: "24",
	}
)

// fKeyBytes returns the xterm encoding for an F-key, or ok=false for F13+:
// their legacy tilde finals (25-34) collide with shifted-F-key conventions
// that differ across terminals, and under the kitty keyboard protocol (which
// amux does not forward) they are distinct keys — either way there is no
// single byte form worth guessing, so they are dropped.
func fKeyBytes(code rune, mod tea.KeyMod) ([]byte, bool) {
	if final, ok := fKeySS3[code]; ok {
		if xtermModParam(mod) != 0 {
			return csiKey(final, mod), true
		}
		return []byte{0x1b, 'O', final}, true
	}
	if num, ok := fKeyTilde[code]; ok {
		return csiTildeKey(num, mod), true
	}
	return nil, false
}

// noLegacyMods are the modifiers no legacy byte form can carry. A character
// key held with one is a different key from the bare character, so it is
// dropped rather than sent without the modifier.
const noLegacyMods = tea.ModSuper | tea.ModHyper | tea.ModMeta

// shiftedCode returns the character a key produces with its Shift state
// applied. Terminals report the shifted character only sometimes, so a letter
// without one falls back to its uppercase form, as the decoder itself does for
// shifted text.
func shiftedCode(key tea.Key) rune {
	if key.Mod&tea.ModShift == 0 {
		return key.Code
	}
	if key.ShiftedCode != 0 {
		return key.ShiftedCode
	}
	return unicode.ToUpper(key.Code)
}

// ctrlByte returns the C0 control a Ctrl chord sends: the character's low five
// bits, over the @A-Z[\]^_ block and its lowercase letters. Terminals speaking
// the kitty protocol report ctrl+i, ctrl+m and ctrl+[ as those characters
// instead of Tab, Enter and Escape; the same rule gives their legacy bytes.
func ctrlByte(key tea.Key) (byte, bool) {
	if key.Mod&tea.ModCtrl == 0 || key.Mod&noLegacyMods != 0 {
		return 0, false
	}
	// The unshifted key is tried second: shift moves the @, ^ and _ keys into
	// the block on common layouts, but moves [ \ ] out of it.
	for _, r := range [...]rune{shiftedCode(key), key.Code} {
		if (r >= '@' && r <= '_') || (r >= 'a' && r <= 'z') {
			return byte(r) & 0x1f, true
		}
	}
	return 0, false
}

// altRuneBytes encodes an Alt chord whose event carries no text, which is how
// the input decoder reports every Alt+character key: ESC, then the character.
func altRuneBytes(key tea.Key) []byte {
	r := shiftedCode(key)
	if key.Mod&(noLegacyMods|tea.ModCtrl) != 0 || !unicode.IsPrint(r) {
		return nil
	}
	return utf8.AppendRune([]byte{0x1b}, r)
}

// KeyToBytes converts a key press message to bytes for the terminal. It is
// total over the legacy xterm key space — every key and modifier combination
// a terminal can distinguish becomes exactly the bytes that terminal would
// send — so an embedded agent TUI observes the same keyboard the user has.
// F13+ (ambiguous legacy finals) and characters held with super/hyper/meta
// have no legacy encoding and return nil.
func KeyToBytes(msg tea.KeyPressMsg) []byte {
	key := msg.Key()

	if c0, ok := ctrlByte(key); ok {
		if key.Mod&tea.ModAlt != 0 {
			return []byte{0x1b, c0}
		}
		return []byte{c0}
	}

	switch key.Code {
	case tea.KeyEnter, tea.KeyKpEnter:
		// Keypad Enter (SS3 M under DECKPAM) is Enter; CR is the form every
		// agent parser reads.
		if key.Mod&tea.ModAlt != 0 {
			return []byte{0x1b, '\r'}
		}
		return []byte{'\r'}
	case tea.KeyBackspace:
		if key.Mod&tea.ModAlt != 0 {
			return []byte{0x1b, 0x7f}
		}
		return []byte{0x7f}
	case tea.KeyTab:
		if key.Mod&tea.ModShift != 0 {
			if key.Mod&tea.ModAlt != 0 {
				return []byte{0x1b, 0x1b, '[', 'Z'}
			}
			return []byte{0x1b, '[', 'Z'}
		}
		if key.Mod&tea.ModAlt != 0 {
			return []byte{0x1b, '\t'}
		}
		return []byte{'\t'}
	case tea.KeySpace:
		// Terminals distinguish ctrl+space as NUL (bubbletea decodes 0x00 to
		// KeySpace+ModCtrl; ESC prefixes it when alt is also held); sending a
		// literal space would change the key the agent sees. The plain form
		// never reaches here through the TUI — amux binds it as the prefix
		// key — but ctrl+alt+space does, and non-TUI callers get the
		// faithful bytes.
		if key.Mod&tea.ModCtrl != 0 {
			if key.Mod&tea.ModAlt != 0 {
				return []byte{0x1b, 0x00}
			}
			return []byte{0x00}
		}
		if key.Mod&tea.ModAlt != 0 {
			return []byte{0x1b, ' '}
		}
		return []byte{' '}
	case tea.KeyEscape:
		if key.Mod&tea.ModAlt != 0 {
			return []byte{0x1b, 0x1b}
		}
		return []byte{0x1b}
	case tea.KeyUp:
		return csiKey('A', key.Mod)
	case tea.KeyDown:
		return csiKey('B', key.Mod)
	case tea.KeyRight:
		return csiKey('C', key.Mod)
	case tea.KeyLeft:
		return csiKey('D', key.Mod)
	case tea.KeyHome:
		return csiKey('H', key.Mod)
	case tea.KeyEnd:
		return csiKey('F', key.Mod)
	case tea.KeyInsert:
		return csiTildeKey("2", key.Mod)
	case tea.KeyDelete:
		return csiTildeKey("3", key.Mod)
	case tea.KeyPgUp:
		return csiTildeKey("5", key.Mod)
	case tea.KeyPgDown:
		return csiTildeKey("6", key.Mod)
	}

	if seq, ok := fKeyBytes(key.Code, key.Mod); ok {
		return seq
	}

	if key.Mod&tea.ModAlt != 0 {
		if key.Text != "" {
			return append([]byte{0x1b}, []byte(key.Text)...)
		}
		return altRuneBytes(key)
	}

	if key.Text != "" {
		return []byte(key.Text)
	}

	if s := msg.String(); len(s) == 1 {
		return []byte(s)
	}

	return nil
}
