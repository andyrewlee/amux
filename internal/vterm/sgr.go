package vterm

func (p *Parser) executeSGR() {
	if len(p.params) == 0 {
		p.params = []int{0}
	}

	for i := 0; i < len(p.params); i++ {
		param := p.params[i]
		if i < len(p.subParams) && p.subParams[i] != nil {
			// Colon-grouped parameter: its subparameters belong to this code —
			// they are never independent SGR values.
			i = p.executeSGRSubParam(i, param)
			continue
		}
		switch param {
		case 0: // Reset
			p.vt.CurrentStyle = Style{}
		case 1:
			p.vt.CurrentStyle.Bold = true
		case 2:
			p.vt.CurrentStyle.Dim = true
		case 3:
			p.vt.CurrentStyle.Italic = true
		case 4:
			p.vt.CurrentStyle.Underline = true
		case 5, 6:
			p.vt.CurrentStyle.Blink = true
		case 7:
			p.vt.CurrentStyle.Reverse = true
		case 8:
			p.vt.CurrentStyle.Hidden = true
		case 9:
			p.vt.CurrentStyle.Strike = true
		case 21:
			p.vt.CurrentStyle.Bold = false
		case 22:
			p.vt.CurrentStyle.Bold = false
			p.vt.CurrentStyle.Dim = false
		case 23:
			p.vt.CurrentStyle.Italic = false
		case 24:
			p.vt.CurrentStyle.Underline = false
		case 25:
			p.vt.CurrentStyle.Blink = false
		case 27:
			p.vt.CurrentStyle.Reverse = false
		case 28:
			p.vt.CurrentStyle.Hidden = false
		case 29:
			p.vt.CurrentStyle.Strike = false
		case 30, 31, 32, 33, 34, 35, 36, 37: // FG colors 0-7
			p.vt.CurrentStyle.Fg = Color{Type: ColorIndexed, Value: uint32(param - 30)}
		case 38: // Extended FG
			i = p.parseExtendedColor(i, &p.vt.CurrentStyle.Fg)
		case 39: // Default FG
			p.vt.CurrentStyle.Fg = Color{Type: ColorDefault}
		case 40, 41, 42, 43, 44, 45, 46, 47: // BG colors 0-7
			p.vt.CurrentStyle.Bg = Color{Type: ColorIndexed, Value: uint32(param - 40)}
		case 48: // Extended BG
			i = p.parseExtendedColor(i, &p.vt.CurrentStyle.Bg)
		case 49: // Default BG
			p.vt.CurrentStyle.Bg = Color{Type: ColorDefault}
		case 58: // Underline color: consumed and discarded, like the colon form.
			// Left unhandled, its arguments would run as styles of their own
			// (the 5 of "58;5;N" is blink).
			var discarded Color
			i = p.parseExtendedColor(i, &discarded)
		case 59: // Default underline color: nothing is stored, so nothing to reset.
		case 90, 91, 92, 93, 94, 95, 96, 97: // Bright FG
			p.vt.CurrentStyle.Fg = Color{Type: ColorIndexed, Value: uint32(param - 90 + 8)}
		case 100, 101, 102, 103, 104, 105, 106, 107: // Bright BG
			p.vt.CurrentStyle.Bg = Color{Type: ColorIndexed, Value: uint32(param - 100 + 8)}
		}
	}
}

// executeSGRSubParam applies one colon-grouped SGR parameter. subs is the
// full subparameter list for the parameter (subs[0] equals param). The flat
// loop consumes no additional params — the whole group lives in subParams[i].
func (p *Parser) executeSGRSubParam(i, param int) int {
	subs := p.subParams[i]
	switch param {
	case 4: // underline style: 4:0 off; 4:n (single/double/curly/dotted/dashed) on
		if len(subs) > 1 {
			p.vt.CurrentStyle.Underline = subs[1] != 0
		} else {
			p.vt.CurrentStyle.Underline = true
		}
	case 38:
		p.parseExtendedColorSub(subs, &p.vt.CurrentStyle.Fg)
	case 48:
		p.parseExtendedColorSub(subs, &p.vt.CurrentStyle.Bg)
	case 58:
		// Underline color: parsed and discarded — Style has no underline-color
		// channel. Consuming the group keeps its interior values (e.g. the 2/0
		// of "58:2::r:g:b") from being executed as standalone codes.
	default:
		// Unknown colon form — consume the group without executing any
		// subparameter as a standalone code.
	}
	return i
}

// parseExtendedColorSub resolves the colon form of extended color sequences:
// "x:5:n" indexed, "x:2:r:g:b" RGB, and the ITU "x:2::r:g:b" form whose empty
// colorspace-ID subparameter is skipped.
func (p *Parser) parseExtendedColorSub(subs []int, color *Color) {
	if len(subs) < 2 {
		return
	}
	switch subs[1] {
	case 2: // RGB
		rest := subs[2:]
		if len(rest) >= 4 {
			rest = rest[1:] // skip the (usually empty) colorspace-ID subparam
		}
		if len(rest) >= 3 {
			color.Type = ColorRGB
			color.Value = clampColorComponent(rest[0])<<16 | clampColorComponent(rest[1])<<8 | clampColorComponent(rest[2])
		}
	case 5: // 256 color
		if len(subs) >= 3 {
			color.Type = ColorIndexed
			color.Value = uint32(subs[2])
		}
	}
}

func (p *Parser) parseExtendedColor(i int, color *Color) int {
	if i+1 >= len(p.params) {
		return i
	}

	switch p.params[i+1] {
	case 2: // RGB
		if i+4 < len(p.params) {
			r := p.params[i+2]
			g := p.params[i+3]
			b := p.params[i+4]
			color.Type = ColorRGB
			color.Value = clampColorComponent(r)<<16 | clampColorComponent(g)<<8 | clampColorComponent(b)
			return i + 4
		}
	case 5: // 256 color
		if i+2 < len(p.params) {
			color.Type = ColorIndexed
			color.Value = uint32(p.params[i+2])
			return i + 2
		}
	}
	return i + 1
}

// clampColorComponent clamps a parsed SGR truecolor component to [0,255]
// before it is packed into a Color.Value, mirroring the string-render path's
// sgrColorComponent (internal/ui/compositor/canvas_drawable.go). Without this,
// an out-of-range component (e.g. `\x1b[38;2;255;300;0m`) overflows into
// adjacent channels when shifted and packed.
func clampColorComponent(v int) uint32 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint32(v)
}
