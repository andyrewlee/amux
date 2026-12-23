package center

import (
	"sync/atomic"
	"time"
)

// VisibleTerminalVersions returns the active terminal's visible-content version
// and its OSC title version. App's full-frame cache uses this small interface to
// observe actor writes without treating output from inactive tabs as a reason to
// rebuild the canvas. The title is reported separately because App renders it as
// the window title while the content version deliberately ignores title updates.
func (m *Model) VisibleTerminalVersions() (content, title uint64) {
	tabs := m.getTabs()
	activeIdx := m.getActiveTabIdx()
	if activeIdx < 0 || activeIdx >= len(tabs) {
		return 0, 0
	}
	tab := tabs[activeIdx]
	if tab == nil {
		return 0, 0
	}
	// A contended tab.mu means the actor is mid-write: the versions are about
	// to change, so serve the last-published pair rather than queue behind
	// the write (the previous frame is exactly what blocking callers ended
	// up rendering against anyway).
	if !tab.mu.TryLock() {
		return atomic.LoadUint64(&tab.frameContentVer), atomic.LoadUint64(&tab.frameTitleVer)
	}
	defer tab.mu.Unlock()
	if tab.Terminal == nil {
		return 0, 0
	}
	content, title = tab.Terminal.Version(), tab.Terminal.TitleVersion()
	atomic.StoreUint64(&tab.frameContentVer, content)
	atomic.StoreUint64(&tab.frameTitleVer, title)
	return content, title
}

// ActivityVersion fingerprints the frame inputs the center derives from tab
// activity rather than from terminal content: the tab bar's per-tab working
// highlight (bits 0..61, current workspace order) and, for the active chat
// tab, the two time-based cursor-policy inputs that a PTYCursorRefresh expiry
// recomputes without a vterm version bump — the local-input window (bit 62)
// and the cursor-trust window (bit 63). PTY paths that move them - buffered
// output, actor writes, refresh expiry - never touch a vterm version, so
// App's full-frame cache keys on this to avoid holding a stale frame. Tabs
// past the 62nd get no bit; the tab bar cannot show that many at once anyway.
func (m *Model) ActivityVersion() uint64 {
	tabs := m.getTabs()
	now := time.Now()
	var fingerprint uint64
	for i, tab := range tabs {
		if i >= 62 {
			break
		}
		if m.isTabActiveAt(tab, now) {
			fingerprint |= 1 << uint(i)
		}
	}
	if activeIdx := m.getActiveTabIdx(); activeIdx >= 0 && activeIdx < len(tabs) {
		active := tabs[activeIdx]
		if m.isTabRecentLocalInputAt(active, now) {
			fingerprint |= 1 << 62
		}
		if m.isTabCursorOutputActiveAt(active, now) {
			fingerprint |= 1 << 63
		}
	}
	return fingerprint
}
