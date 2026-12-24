package dashboard

import (
	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/messages"
)

// isSelectable returns whether a row type can be selected
func isSelectable(rt RowType) bool {
	return rt != RowSpacer
}

// findSelectableRow finds a selectable row starting from 'from' in direction 'dir'.
// Returns -1 if none found.
func (m *Model) findSelectableRow(from, dir int) int {
	if dir == 0 {
		dir = 1 // Default to forward
	}
	for i := from; i >= 0 && i < len(m.rows); i += dir {
		if isSelectable(m.rows[i].Type) {
			return i
		}
	}
	return -1
}

// selectedWorkspaceIDAt returns the workspace ID of the row at idx, or "" if that
// row is not a workspace row. Read before SetProjects mutates m.rows.
func (m *Model) selectedWorkspaceIDAt(idx int) string {
	if idx < 0 || idx >= len(m.rows) {
		return ""
	}
	row := m.rows[idx]
	if (row.Type == RowWorkspace || row.Type == RowShelved) && row.Workspace != nil {
		return string(row.Workspace.ID())
	}
	return ""
}

// workspaceRowIndex returns the index of the workspace row with the given ID, or
// -1 if no such row exists in the current rows.
func (m *Model) workspaceRowIndex(wsID string) int {
	for i := range m.rows {
		row := m.rows[i]
		// RowShelved counts too: it is still the workspace's row — shelve
		// keeps the record and re-renders it in place — so cursor re-anchoring
		// after a shelve lands on it instead of walking up to the predecessor.
		if (row.Type == RowWorkspace || row.Type == RowShelved) && row.Workspace != nil && string(row.Workspace.ID()) == wsID {
			return i
		}
	}
	return -1
}

// armPendingSelection arms the debounce for wsID with a fresh load budget.
func (m *Model) armPendingSelection(wsID string) {
	m.pendingSelectID = wsID
	m.pendingSelectLoads = pendingSelectMaxLoads
	m.pendingSelectState = nextPendingSelect(m.pendingSelectState, pendingSelectArm)
}

// retirePendingSelection steps the machine back to Idle and drops the ID.
func (m *Model) retirePendingSelection(ev pendingSelectEvent) {
	m.pendingSelectState = nextPendingSelect(m.pendingSelectState, ev)
	m.pendingSelectID = ""
	m.pendingSelectLoads = 0
}

// SelectWorkspace moves the cursor onto the workspace row with the given ID. A
// workspace that has no row yet (its projects reload is still in flight, as is
// the case right after creation) is remembered and selected by the next
// rebuild instead of being dropped.
func (m *Model) SelectWorkspace(wsID string) {
	if wsID == "" {
		return
	}
	m.markContentDirty()
	m.armPendingSelection(wsID)
	m.applyPendingSelection()
}

// clearPendingSelection drops a selection that is still waiting on a row.
func (m *Model) clearPendingSelection() {
	if m.pendingSelectState != pendingSelectArmed {
		return
	}
	m.retirePendingSelection(pendingSelectClear)
}

// applyPendingSelection lands the cursor on the pending workspace if its row
// already exists. It reports whether the selection was consumed.
func (m *Model) applyPendingSelection() bool {
	if m.pendingSelectState != pendingSelectArmed {
		return false
	}
	idx := m.workspaceRowIndex(m.pendingSelectID)
	if idx == -1 {
		return false
	}
	m.cursor = idx
	m.retirePendingSelection(pendingSelectApply)
	return true
}

// applyPendingSelectionForLoad applies the pending selection against a freshly
// rebuilt row set, and spends one of its bounded waits when the row still is
// not there — so a row that never arrives cannot strand the ID (see the
// pendingSelectLoads field comment).
func (m *Model) applyPendingSelectionForLoad() {
	if m.pendingSelectState != pendingSelectArmed || m.applyPendingSelection() {
		return
	}
	if m.pendingSelectLoads--; m.pendingSelectLoads <= 0 {
		m.retirePendingSelection(pendingSelectExpire)
	}
}

// resolveCursorAfterRebuild re-anchors the cursor to the workspace selected
// before the rebuild. If that workspace is gone (deleted), it falls back to the
// nearest selectable row at or ABOVE the previous index — the predecessor — so
// repeated deletes walk upward instead of chasing the successor. A no-op when no
// workspace was selected; rebuildRows' clamp then governs.
func (m *Model) resolveCursorAfterRebuild(prevCursor int, selectedID string) {
	if selectedID == "" {
		return
	}
	if idx := m.workspaceRowIndex(selectedID); idx != -1 {
		m.cursor = idx
		return
	}
	// The selected workspace is gone. Remember its ID for the next few loads:
	// a row can drop out of one snapshot and return in the next, and pending
	// lets it re-take the cursor instead of stranding it on the predecessor.
	// (Shelve and restore do not rely on this: the app keeps their row in
	// every snapshot.) Deletes never reappear, so the ID simply expires.
	m.armPendingSelection(selectedID)
	// Land on the nearest selectable row strictly
	// ABOVE its old slot (the predecessor) — not the successor that shifted up into
	// that slot — so repeated deletes walk upward instead of chewing downward.
	start := prevCursor - 1
	if start > len(m.rows)-1 {
		start = len(m.rows) - 1
	}
	if start < 0 {
		return
	}
	if prev := m.findSelectableRow(start, -1); prev != -1 {
		m.cursor = prev
	}
}

// moveCursor moves the cursor by delta, skipping non-selectable rows
func (m *Model) moveCursor(delta int) {
	if len(m.rows) == 0 {
		return
	}

	// Determine direction and number of steps
	steps := delta
	if steps < 0 {
		steps = -steps
	}
	direction := 1
	if delta < 0 {
		direction = -1
	}

	// Walk row-by-row, skipping non-selectable rows
	for step := 0; step < steps; step++ {
		next := m.findSelectableRow(m.cursor+direction, direction)
		if next == -1 {
			// No more selectable rows in this direction
			break
		}
		m.cursor = next
	}
}

func rowLineCount(row Row) int {
	return 1
}

func (m *Model) rowIndexAt(screenX, screenY int) (int, bool) {
	borderTop := 1
	borderLeft := 1
	borderRight := 1
	paddingLeft := 0
	paddingRight := 1

	contentX := screenX - borderLeft - paddingLeft
	contentY := screenY - borderTop

	contentWidth := m.width - (borderLeft + borderRight + paddingLeft + paddingRight)
	innerHeight := m.height - 2
	if contentWidth <= 0 || innerHeight <= 0 {
		return -1, false
	}
	if contentX < 0 || contentX >= contentWidth {
		return -1, false
	}
	if contentY < 0 || contentY >= innerHeight {
		return -1, false
	}

	headerHeight := 0
	helpHeight := m.helpLineCount()
	toolbarHeight := m.toolbarHeight()
	rowAreaHeight := innerHeight - headerHeight - toolbarHeight - helpHeight
	if rowAreaHeight < 1 {
		rowAreaHeight = 1
	}

	if contentY < headerHeight || contentY >= headerHeight+rowAreaHeight {
		return -1, false
	}

	rowY := contentY - headerHeight
	line := 0
	for i := m.scrollOffset; i < len(m.rows); i++ {
		if line >= rowAreaHeight {
			break
		}
		rowLines := rowLineCount(m.rows[i])
		if rowY < line+rowLines {
			return i, true
		}
		line += rowLines
	}

	return -1, false
}

// JumpToNextAttention moves the cursor to the next row whose done badge is
// visible — the same predicate the renderer uses (row.ActivityWorkspaceID is
// the precomputed key, covering project main workspaces and shelved rows
// alike). The scan wraps once around the row list; landing reuses
// activateCurrentRow, so the jump also previews and acks the row. Returns nil
// when nothing needs attention (cursor unchanged).
func (m *Model) JumpToNextAttention() tea.Cmd {
	n := len(m.rows)
	if n == 0 {
		return nil
	}
	for step := 1; step <= n; step++ {
		i := (m.cursor + step) % n
		row := m.rows[i]
		if !isSelectable(row.Type) {
			continue
		}
		if m.doneBadgeVisible(row.ActivityWorkspaceID) {
			m.cursor = i
			m.syncScrollToCursor()
			return m.activateCurrentRow()
		}
	}
	return nil
}

// refresh requests a workspace rescan/import.
func (m *Model) refresh() tea.Cmd {
	return func() tea.Msg { return messages.RescanWorkspaces{} }
}
