package diff

// scrollUp scrolls up by n lines
func (m *Model) scrollUp(n int) {
	m.scroll -= n
	if m.scroll < 0 {
		m.scroll = 0
	}
}

// scrollDown scrolls down by n lines
func (m *Model) scrollDown(n int) {
	m.scroll += n
	maxScroll := m.maxScroll()
	if m.scroll > maxScroll {
		m.scroll = maxScroll
	}
}

// scrollToBottom scrolls to the bottom of the diff
func (m *Model) scrollToBottom() {
	m.scroll = m.maxScroll()
}

// maxScroll returns the maximum scroll offset in visual rows. A zero content
// capacity has no scrollable behavior even when rows exist.
func (m *Model) maxScroll() int {
	if m.diff == nil {
		return 0
	}
	capacity := m.contentHeight()
	if capacity < 1 {
		return 0
	}
	if total := len(m.rows().rows); total > capacity {
		return total - capacity
	}
	return 0
}

// clampScroll bounds an offset to the scrollable visual-row range.
func (m *Model) clampScroll(scroll int) int {
	if limit := m.maxScroll(); scroll > limit {
		return limit
	}
	if scroll < 0 {
		return 0
	}
	return scroll
}

// contentHeight returns the display rows available for diff content:
// heights ≥3 reserve header/stats/footer; smaller heights are all chrome.
func (m *Model) contentHeight() int {
	h := m.height - 3
	if h < 0 {
		h = 0
	}
	return h
}

// nextHunk advances the hunk selection and scrolls to that hunk's first
// visual row, wrapping around. When the viewport is parked on the selected
// hunk the selection advances by index — comparing raw hunk tops against
// the clamped scroll would re-select the last hunk forever once its top
// lands past maxScroll. When the user has scrolled off the selected hunk
// (parked != scroll), position-derive instead: the next hunk is the first
// one below the viewport top, wrapping at the end.
func (m *Model) nextHunk() {
	if m.diff == nil || len(m.diff.Hunks) == 0 {
		return
	}
	rows := m.rows()

	if m.hunkIdx >= 0 && m.hunkIdx < len(m.diff.Hunks) &&
		m.scroll == m.clampScroll(rows.topFor(m.diff.Hunks[m.hunkIdx].StartLine)) {
		m.hunkIdx = (m.hunkIdx + 1) % len(m.diff.Hunks)
		m.scroll = m.clampScroll(rows.topFor(m.diff.Hunks[m.hunkIdx].StartLine))
		return
	}

	for i, hunk := range m.diff.Hunks {
		if rows.topFor(hunk.StartLine) > m.scroll {
			m.hunkIdx = i
			m.scroll = m.clampScroll(rows.topFor(hunk.StartLine))
			return
		}
	}

	m.hunkIdx = 0
	m.scroll = m.clampScroll(rows.topFor(m.diff.Hunks[0].StartLine))
}

// prevHunk retreats the hunk selection and scrolls to that hunk's first
// visual row, wrapping around — the mirror of nextHunk.
func (m *Model) prevHunk() {
	if m.diff == nil || len(m.diff.Hunks) == 0 {
		return
	}
	rows := m.rows()

	if m.hunkIdx >= 0 && m.hunkIdx < len(m.diff.Hunks) &&
		m.scroll == m.clampScroll(rows.topFor(m.diff.Hunks[m.hunkIdx].StartLine)) {
		m.hunkIdx = (m.hunkIdx - 1 + len(m.diff.Hunks)) % len(m.diff.Hunks)
		m.scroll = m.clampScroll(rows.topFor(m.diff.Hunks[m.hunkIdx].StartLine))
		return
	}

	for i := len(m.diff.Hunks) - 1; i >= 0; i-- {
		if rows.topFor(m.diff.Hunks[i].StartLine) < m.scroll {
			m.hunkIdx = i
			m.scroll = m.clampScroll(rows.topFor(m.diff.Hunks[i].StartLine))
			return
		}
	}

	m.hunkIdx = len(m.diff.Hunks) - 1
	m.scroll = m.clampScroll(rows.topFor(m.diff.Hunks[m.hunkIdx].StartLine))
}
