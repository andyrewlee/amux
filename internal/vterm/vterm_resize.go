package vterm

// makeScreen creates a blank screen buffer
func (v *VTerm) makeScreen(width, height int) [][]Cell {
	screen := make([][]Cell, height)
	for i := range screen {
		screen[i] = MakeBlankLine(width)
	}
	return screen
}

// resizeRows builds a new buffer of the given height from old, preserving each
// existing row's content. A row already at least width wide is reused as-is
// (it may stay wider than width, so resizing back up can restore content); a
// narrower row is expanded into a fresh blank line of the new width; rows with
// no source content are blank-filled. Used to resize the screen, alt screen,
// and synchronized-output snapshot identically.
func resizeRows(old [][]Cell, width, height int) [][]Cell {
	rows := make([][]Cell, height)
	for y := 0; y < height; y++ {
		if y < len(old) && len(old[y]) > 0 {
			// Preserve the original row content (may be wider than new width)
			// but ensure it's at least as wide as new width.
			if len(old[y]) >= width {
				rows[y] = old[y]
			} else {
				// Expand row to new width.
				rows[y] = MakeBlankLine(width)
				copy(rows[y], old[y])
			}
		} else {
			rows[y] = MakeBlankLine(width)
		}
	}
	return rows
}

// Resize handles terminal resize.
func (v *VTerm) Resize(width, height int) {
	v.resize(width, height, true)
}

// ResizeWithoutHistoryReveal resizes the terminal without pulling rows out of
// scrollback to fill newly revealed viewport space.
func (v *VTerm) ResizeWithoutHistoryReveal(width, height int) {
	v.resize(width, height, false)
}

func (v *VTerm) resize(width, height int, revealHistoryOnGrow bool) {
	oldWidth := v.Width
	oldHeight := v.Height
	hadPendingRestoredAltScreen := len(v.altScreenRestorePending) > 0
	// Enforce minimum dimensions to prevent negative cursor positions
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}

	if width == oldWidth && height == oldHeight {
		return
	}

	if v.scrollbackEnabled() {
		switch {
		case height < oldHeight:
			v.pushRowsToScrollback(oldHeight - height)
		case height > oldHeight && revealHistoryOnGrow && v.ViewOffset == 0:
			v.revealRowsFromScrollback(height - oldHeight)
		}
	}

	// Resize screen buffer - preserve full row content to allow restoring
	// on resize back to larger width
	v.Screen = resizeRows(v.Screen, width, height)

	// Update dimensions
	v.Width = width
	v.Height = height

	// Adjust scroll region
	if v.ScrollBottom > height || v.ScrollBottom == 0 {
		v.ScrollBottom = height
	}
	if v.ScrollTop >= v.ScrollBottom {
		v.ScrollTop = 0
	}

	// Clamp cursor
	if v.CursorX >= width {
		v.CursorX = width - 1
	}
	if v.CursorY >= height {
		v.CursorY = height - 1
	}
	v.clampCursor()
	v.clampSavedCursor()

	// Also resize alt screen if it exists - preserve full row content
	if v.altScreenBuf != nil {
		v.altScreenBuf = resizeRows(v.altScreenBuf, width, height)
	}
	v.clampAltSavedCursor()

	// Keep synchronized output snapshot aligned with new size - preserve full row content
	if v.syncScreen != nil {
		v.syncScreen = resizeRows(v.syncScreen, width, height)
	}
	if hadPendingRestoredAltScreen {
		if v.AltScreen {
			v.trackRestoredAltScreenFrame()
		} else {
			v.clearPendingRestoredAltScreenCapture()
		}
	}
	v.invalidateRenderCache()
	// Re-initialize dirty tracking for new size
	v.ensureRenderCache(height)
}

// pushRowsToScrollback moves the top rows of a shrinking screen into history.
func (v *VTerm) pushRowsToScrollback(overflow int) {
	added := min(overflow, len(v.Screen))
	for _, row := range v.Screen[:added] {
		v.Scrollback = append(v.Scrollback, copyLineTrimmed(row))
	}
	v.Screen = v.Screen[added:]
	if added > 0 {
		v.invalidateAltScreenCapture()
	}
	v.anchorViewOffsetForAddedLines(added)
	v.trimScrollback()
	// Rows moved to scrollback shift remaining content up; keep the cursor on
	// the same content row (mirrors revealRowsFromScrollback).
	v.CursorY = max(v.CursorY-added, 0)
}

// revealRowsFromScrollback pulls up to added rows of history back above a
// growing screen, matching native terminals. Rows reserved by a tracked
// alt-screen capture stay in scrollback.
func (v *VTerm) revealRowsFromScrollback(added int) {
	reserved := v.altCapture.frameLen + v.altCapture.endOffset
	if reserved > len(v.Scrollback) {
		reserved = 0
		v.altCapture.frameLen = 0
		v.altCapture.tracked = false
		v.altCapture.endOffset = 0
	}
	available := len(v.Scrollback) - reserved
	restore := min(added, available)
	if restore <= 0 {
		return
	}
	start := available - restore
	restored := make([][]Cell, restore)
	copy(restored, v.Scrollback[start:available])
	v.Scrollback = append(v.Scrollback[:start], v.Scrollback[available:]...)
	v.Screen = append(restored, v.Screen...)
	v.CursorY += restore
}
