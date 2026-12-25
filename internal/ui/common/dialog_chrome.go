package common

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// dialogBorderStyle returns the shared bordered dialog chrome style used by
// Dialog, SettingsDialog, and FilePicker: a rounded border in the primary
// color with (1,2) padding. width is the whole box: Lip Gloss v2 counts the
// border and padding inside Width, so the text area is dialogInnerWidth(width).
func dialogBorderStyle(width int) lipgloss.Style {
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(ColorPrimary()).
		Padding(1, 2).
		Width(width)
}

// dialogFrameOffsets returns the frame size (border + padding) of the given
// dialog style and the corresponding half-offsets used to align content
// within that frame.
func dialogFrameOffsets(style lipgloss.Style) (frameX, frameY, offsetX, offsetY int) {
	frameX, frameY = style.GetFrameSize()
	offsetX = frameX / 2
	offsetY = frameY / 2
	return frameX, frameY, offsetX, offsetY
}

// dialogInnerWidth returns the cells available to text inside a dialog box of
// the given total width. Anything wider is wrapped by the style, which moves
// every row below it away from its recorded hit region.
func dialogInnerWidth(width int) int {
	frameX, _ := dialogBorderStyle(width).GetFrameSize()
	return max(1, width-frameX)
}

// DialogTextWidth returns the cells available to text in a rendered dialog
// view, for callers that must lay out rows the dialog will not re-wrap.
func DialogTextWidth(view string) int {
	width, _ := viewDimensions(view)
	return dialogInnerWidth(width)
}

// fitDialogRows truncates every row (ANSI-aware, with a visible ellipsis) to
// the inner width, so one entry in lines is always exactly one rendered row —
// the property hit regions and centerDialogBounds rely on.
func fitDialogRows(lines []string, innerWidth int) []string {
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, innerWidth, "…")
	}
	return lines
}

// wrapDialogText wraps prose that must stay readable in full (hints, errors)
// into rows no wider than width, each its own entry so row counts stay exact.
func wrapDialogText(s string, width int) []string {
	return strings.Split(ansi.Wrap(SanitizeDisplayText(s, dialogMaxLineRunes), max(1, width), ""), "\n")
}

// centerDialogBounds centers a dialog with contentHeight rows of content
// within a screen of screenW x screenH, clamping the resulting position to be
// non-negative. The width is measured from the rendered style rather than
// summed from its parts, so it cannot disagree with what View draws. Callers
// must pass rows through fitDialogRows: a wrapped row would make the box
// taller than contentHeight says.
func centerDialogBounds(screenW, screenH int, style lipgloss.Style, contentHeight int) (x, y, w, h int) {
	_, frameY := style.GetFrameSize()
	w = lipgloss.Width(style.Render(""))
	h = contentHeight + frameY
	x = (screenW - w) / 2
	y = (screenH - h) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	return x, y, w, h
}
