package vterm

// SetResponseWriter sets the callback for terminal query responses
func (v *VTerm) SetResponseWriter(w ResponseWriter) {
	v.responseWriter = w
}

// respond sends a response back to the PTY (for terminal queries)
func (v *VTerm) respond(data []byte) {
	if v.responseWriter != nil {
		v.responseWriter(data)
	}
}

// Title returns the most recent window/tab title reported via OSC 0/1/2.
func (v *VTerm) Title() string { return v.oscTitle }

// TitleVersion returns a counter that increments whenever the OSC title changes.
// A title update leaves every cell alone, so Version() deliberately ignores it;
// render caches that surface the title separately key on this instead.
func (v *VTerm) TitleVersion() uint64 { return v.titleVersion }

// WorkingDir returns the most recent working directory reported via OSC 7
// (raw payload, e.g. "file://host/path").
func (v *VTerm) WorkingDir() string { return v.oscWorkingDir }

// TakePendingClipboard returns and clears any clipboard payload captured from an
// OSC 52 write. Returns nil when none is pending.
func (v *VTerm) TakePendingClipboard() []byte {
	b := v.pendingClipboard
	v.pendingClipboard = nil
	return b
}

// TakePendingBell returns and clears the pending bell flag, set when the
// stream contained BEL (0x07). BELs coalesce — multiple bells in one parse
// chunk still report a single edge; the flag is the signal, not a count.
func (v *VTerm) TakePendingBell() bool {
	b := v.pendingBell
	v.pendingBell = false
	return b
}

func (v *VTerm) setOSCTitle(s string) {
	if v.oscTitle == s {
		return
	}
	v.oscTitle = s
	v.titleVersion++
}

func (v *VTerm) setOSCWorkingDir(s string)    { v.oscWorkingDir = s }
func (v *VTerm) setPendingClipboard(b []byte) { v.pendingClipboard = b }
func (v *VTerm) notePendingBell()             { v.pendingBell = true }
