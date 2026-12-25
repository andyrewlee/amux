package vterm

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Parser states
type parseState int

const (
	stateGround parseState = iota
	stateEscape
	stateCSI
	stateCSIParam
	stateOSC
	stateDCS
	stateCharset
	stateCSIIgnore
	stateOSCIgnore
	stateOSCEscape
	stateOSCIgnoreEscape
	stateDCSEscape
)

// Parser handles ANSI escape sequence parsing
type Parser struct {
	vt    *VTerm
	state parseState

	// CSI sequence building
	params   []int
	paramBuf strings.Builder
	// subParams is index-aligned with params: element i holds the full
	// colon-separated subparameter list for parameter i (first element equals
	// params[i]), or nil when the parameter had no colons. params keeps only
	// the leading value so semicolon-era consumers are untouched; grouped
	// consumers (SGR) read subParams.
	subParams       [][]int
	intermediate    byte
	csiIntermediate byte

	// OSC sequence building
	oscBuf strings.Builder

	// UTF-8 decoding state
	utf8Buf [4]byte
	utf8Len int // expected length
	utf8Pos int // current position
}

type ParserCarryMode uint8

const (
	ParserCarryText ParserCarryMode = iota
	ParserCarryEscape
	ParserCarryCSI
	ParserCarryCSIParam
	ParserCarryOSC
	ParserCarryDCS
	ParserCarryCharset
	ParserCarryOSCEscape
	ParserCarryDCSEscape
)

type ParserCarryState struct {
	Mode          ParserCarryMode
	UTF8Remaining int
}

// AdvanceParserCarryState models parser continuity across chunk boundaries.
// It is the single shared state machine for this: PTY overflow trimming
// (internal/ui/ptyio) and speculative actor carry previews both consume it
// directly rather than maintaining copies.
func AdvanceParserCarryState(seed ParserCarryState, data []byte) ParserCarryState {
	state := seed
	for i := 0; i < len(data); i++ {
		b := data[i]
		if state.UTF8Remaining > 0 {
			if b >= 0x80 && b <= 0xBF {
				state.UTF8Remaining--
				continue
			}
			state.UTF8Remaining = 0
		}

		switch state.Mode {
		case ParserCarryText:
			switch {
			case b == 0x1b:
				state.Mode = ParserCarryEscape
			case b >= 0xC0 && b <= 0xDF:
				state.UTF8Remaining = 1
			case b >= 0xE0 && b <= 0xEF:
				state.UTF8Remaining = 2
			case b >= 0xF0 && b <= 0xF7:
				state.UTF8Remaining = 3
			}
		case ParserCarryEscape:
			switch b {
			case '[':
				state.Mode = ParserCarryCSI
			case ']':
				state.Mode = ParserCarryOSC
			case 'P':
				state.Mode = ParserCarryDCS
			case '(', ')':
				state.Mode = ParserCarryCharset
			default:
				state.Mode = ParserCarryText
			}
		case ParserCarryCSI:
			switch {
			case b >= '0' && b <= '9':
				state.Mode = ParserCarryCSIParam
			case b == ';':
				state.Mode = ParserCarryCSIParam
			case b == '?', b == '>', b == '!', b == '<':
				state.Mode = ParserCarryCSIParam
			case b >= 0x20 && b <= 0x2f:
				state.Mode = ParserCarryCSIParam
			case b >= 0x40 && b <= 0x7e:
				state.Mode = ParserCarryText
			case b == 0x1b:
				state.Mode = ParserCarryEscape
			}
		case ParserCarryCSIParam:
			switch {
			case b >= '0' && b <= '9':
			case b == ';':
			case b == ':':
			case b >= 0x20 && b <= 0x2f:
			case b >= 0x40 && b <= 0x7e:
				state.Mode = ParserCarryText
			case b == 0x1b:
				state.Mode = ParserCarryEscape
			default:
				state.Mode = ParserCarryText
			}
		case ParserCarryOSC:
			switch b {
			case 0x07, 0x9c:
				state.Mode = ParserCarryText
			case 0x1b:
				state.Mode = ParserCarryOSCEscape
			}
		case ParserCarryOSCEscape:
			switch b {
			case '\\':
				state.Mode = ParserCarryText
			case 0x1b:
				state.Mode = ParserCarryEscape
			case '[':
				state.Mode = ParserCarryCSI
			case ']':
				state.Mode = ParserCarryOSC
			case 'P':
				state.Mode = ParserCarryDCS
			case '(', ')':
				state.Mode = ParserCarryCharset
			default:
				state.Mode = ParserCarryText
			}
		case ParserCarryDCS:
			switch b {
			case 0x1b:
				state.Mode = ParserCarryDCSEscape
			case 0x9c:
				state.Mode = ParserCarryText
			}
		case ParserCarryDCSEscape:
			switch b {
			case '\\':
				state.Mode = ParserCarryText
			case 0x1b:
				state.Mode = ParserCarryDCSEscape
			default:
				state.Mode = ParserCarryDCS
			}
		case ParserCarryCharset:
			state.Mode = ParserCarryText
		}
	}
	return state
}

func (p *Parser) Reset() {
	p.state = stateGround
	p.params = p.params[:0]
	p.subParams = p.subParams[:0]
	p.paramBuf.Reset()
	p.intermediate = 0
	p.csiIntermediate = 0
	p.oscBuf.Reset()
	p.utf8Len = 0
	p.utf8Pos = 0
}

func (p *Parser) CarryState() ParserCarryState {
	mode := ParserCarryText
	switch p.state {
	case stateEscape:
		mode = ParserCarryEscape
	case stateCSI:
		mode = ParserCarryCSI
	case stateCSIParam:
		mode = ParserCarryCSIParam
	case stateOSC, stateOSCIgnore:
		mode = ParserCarryOSC
	case stateOSCEscape, stateOSCIgnoreEscape:
		mode = ParserCarryOSCEscape
	case stateDCS:
		mode = ParserCarryDCS
	case stateDCSEscape:
		mode = ParserCarryDCSEscape
	case stateCharset:
		mode = ParserCarryCharset
	case stateCSIIgnore:
		mode = ParserCarryCSIParam
	}

	remaining := 0
	if p.utf8Len > p.utf8Pos {
		remaining = p.utf8Len - p.utf8Pos
	}
	return ParserCarryState{
		Mode:          mode,
		UTF8Remaining: remaining,
	}
}

// NewParser creates a new parser for the given VTerm
func NewParser(vt *VTerm) *Parser {
	return &Parser{
		vt:     vt,
		state:  stateGround,
		params: make([]int, 0, 16),
	}
}

// Parse processes bytes from PTY output
func (p *Parser) Parse(data []byte) {
	for _, b := range data {
		p.parseByte(b)
	}
}

func (p *Parser) parseByte(b byte) {
	switch p.state {
	case stateGround:
		p.parseGround(b)
	case stateEscape:
		p.parseEscape(b)
	case stateCSI:
		p.parseCSI(b)
	case stateCSIParam:
		p.parseCSIParam(b)
	case stateOSC:
		p.parseOSC(b)
	case stateOSCEscape:
		p.parseOSCEscape(b)
	case stateCSIIgnore:
		p.parseCSIIgnore(b)
	case stateOSCIgnore:
		p.parseOSCIgnore(b)
	case stateOSCIgnoreEscape:
		p.parseOSCIgnoreEscape(b)
	case stateDCS:
		p.parseDCS(b)
	case stateDCSEscape:
		p.parseDCSEscape(b)
	case stateCharset:
		// Ignore the charset designation byte (e.g., ESC ( B).
		p.state = stateGround
	}
}

func (p *Parser) parseGround(b byte) {
	if b != 0x1b {
		p.vt.preserveScrollbackOnNextClear3 = false
	}
	// Handle UTF-8 continuation if we're in the middle of a sequence
	if p.utf8Len > 0 {
		if b >= 0x80 && b <= 0xBF {
			// Valid continuation byte
			p.utf8Buf[p.utf8Pos] = b
			p.utf8Pos++
			if p.utf8Pos == p.utf8Len {
				// Complete UTF-8 sequence - decode it
				p.putDecodedRune(p.utf8Buf[:p.utf8Len])
				p.utf8Len = 0
				p.utf8Pos = 0
			}
			return
		}
		// Invalid continuation - reset and process this byte normally
		p.utf8Len = 0
		p.utf8Pos = 0
	}

	switch {
	case b == 0x1b: // ESC
		p.state = stateEscape
	case b == '\n': // LF
		if p.vt.TreatLFAsCRLF {
			p.vt.carriageReturn()
		}
		p.vt.newline()
	case b == '\r': // CR
		p.vt.carriageReturn()
	case b == '\t': // Tab
		p.vt.tab()
	case b == '\b': // Backspace
		p.vt.backspace()
	case b == 0x07: // Bell
		p.vt.notePendingBell()
	case b == 0x0e, b == 0x0f: // SI/SO (charset switching)
		// Ignore
	case b >= 0x20 && b < 0x7f: // Printable ASCII
		p.vt.putChar(rune(b))
	case b >= 0xC0 && b <= 0xDF: // 2-byte UTF-8 start
		p.utf8Buf[0] = b
		p.utf8Len = 2
		p.utf8Pos = 1
	case b >= 0xE0 && b <= 0xEF: // 3-byte UTF-8 start
		p.utf8Buf[0] = b
		p.utf8Len = 3
		p.utf8Pos = 1
	case b >= 0xF0 && b <= 0xF7: // 4-byte UTF-8 start
		p.utf8Buf[0] = b
		p.utf8Len = 4
		p.utf8Pos = 1
	}
}

// putDecodedRune draws the rune encoded by one complete multi-byte sequence.
//
// Decoding is strict: an overlong form, a surrogate or a value past U+10FFFF
// becomes a single U+FFFD, so no encoding can smuggle a byte past the control
// handling in parseGround. The C1 controls (U+0080-U+009F) are validly encoded
// but are not glyphs. A cell holding one would be written back to the user's
// terminal, which may execute it, so they are dropped. Combining marks, ZWJ and
// variation selectors are not control characters and pass through.
func (p *Parser) putDecodedRune(seq []byte) {
	r, _ := utf8.DecodeRune(seq)
	if unicode.IsControl(r) {
		return
	}
	p.vt.putChar(r)
}

func (p *Parser) parseEscape(b byte) {
	if b != '[' {
		p.vt.preserveScrollbackOnNextClear3 = false
	}
	switch b {
	case '[': // CSI
		p.state = stateCSI
		p.resetCSI()
	case ']': // OSC
		p.state = stateOSC
		p.oscBuf.Reset()
	case 'P': // DCS
		p.state = stateDCS
	case '(', ')': // Charset designation
		p.state = stateCharset
	case '7': // DECSC - save cursor
		p.vt.saveCursor()
		p.state = stateGround
	case '8': // DECRC - restore cursor
		p.vt.restoreCursor()
		p.state = stateGround
	case 'M': // RI - reverse index (scroll down)
		if p.vt.CursorY == p.vt.ScrollTop {
			p.vt.scrollDown(1)
		} else if p.vt.CursorY > 0 {
			p.vt.CursorY--
		}
		p.state = stateGround
	case 'D': // IND - index (scroll up)
		p.vt.newline()
		p.state = stateGround
	case 'E': // NEL - next line
		p.vt.carriageReturn()
		p.vt.newline()
		p.state = stateGround
	case 'c': // RIS - reset
		p.vt.CurrentStyle = Style{}
		p.vt.PendingWrap = false
		p.vt.CursorX = 0
		p.vt.CursorY = 0
		p.vt.mouseTrackingMode = 0
		p.vt.mouseSGRMode = false
		p.vt.altScrollMode = false
		p.vt.applicationCursorKeys = false
		p.vt.preserveScrollbackOnNextClear3 = false
		p.state = stateGround
	case '=', '>': // DECKPAM/DECKPNM (keypad modes)
		p.state = stateGround
	default:
		p.state = stateGround
	}
}
