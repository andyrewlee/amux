package app

import (
	"strconv"
	"strings"
	"testing"
)

// TestBuildPayload_FormatAndLength exercises the payload formatting across a
// range of sizes and frame numbers. Every payload must start with the framed
// header and be padded out to at least payloadBytes.
func TestBuildPayload_FormatAndLength(t *testing.T) {
	tests := []struct {
		name         string
		payloadBytes int
		newlineEvery int
		frame        int
	}{
		{name: "default size frame 0", payloadBytes: 64, frame: 0},
		{name: "default size mid frame", payloadBytes: 64, frame: 7},
		{name: "small payload", payloadBytes: 16, frame: 3},
		{name: "large frame number", payloadBytes: 32, frame: 123456},
		{name: "header longer than payload", payloadBytes: 1, frame: 999},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &Harness{
				payloadBytes: tt.payloadBytes,
				newlineEvery: tt.newlineEvery,
				payloadBuf:   make([]byte, 0, tt.payloadBytes+32),
				spinner:      []byte{'|', '/', '-', '\\'},
			}

			got := h.buildPayload(tt.frame)

			// Header: carriage-return + "frame <n> <spinner>".
			wantPrefix := "\rframe " + strconv.Itoa(tt.frame) + " "
			if !strings.HasPrefix(string(got), wantPrefix) {
				t.Fatalf("payload %q missing prefix %q", got, wantPrefix)
			}
			// Padding must bring it to at least payloadBytes; when the header
			// already exceeds payloadBytes there is no padding but the header
			// still survives in full.
			minLen := tt.payloadBytes
			if len(wantPrefix)+1 > minLen { // +1 for the spinner glyph
				minLen = len(wantPrefix) + 1
			}
			if len(got) < minLen {
				t.Fatalf("payload length = %d, want >= %d (%q)", len(got), minLen, got)
			}
		})
	}
}

// TestBuildPayload_SpinnerCycles confirms the spinner glyph advances with the
// frame counter, cycling through the four-glyph set deterministically.
func TestBuildPayload_SpinnerCycles(t *testing.T) {
	h := &Harness{
		payloadBytes: 16,
		payloadBuf:   make([]byte, 0, 48),
		spinner:      []byte{'|', '/', '-', '\\'},
	}

	wantGlyph := []byte{'|', '/', '-', '\\', '|', '/'}
	for frame, want := range wantGlyph {
		got := h.buildPayload(frame)
		// Glyph sits right after "\rframe <n> ".
		header := "\rframe " + strconv.Itoa(frame) + " "
		glyph := got[len(header)]
		if glyph != want {
			t.Errorf("frame %d spinner = %q, want %q", frame, string(glyph), string(want))
		}
	}
}

// TestBuildPayload_NewlineCadence verifies a trailing newline is appended only
// when newlineEvery is positive and evenly divides the frame, and is absent for
// the disabled (zero) and off-beat cases.
func TestBuildPayload_NewlineCadence(t *testing.T) {
	tests := []struct {
		name         string
		newlineEvery int
		frame        int
		wantNewline  bool
	}{
		{name: "disabled never appends", newlineEvery: 0, frame: 0, wantNewline: false},
		{name: "disabled mid frame", newlineEvery: 0, frame: 9, wantNewline: false},
		{name: "every-1 always appends", newlineEvery: 1, frame: 3, wantNewline: true},
		{name: "on the beat", newlineEvery: 4, frame: 8, wantNewline: true},
		{name: "frame zero is on every beat", newlineEvery: 4, frame: 0, wantNewline: true},
		{name: "off the beat", newlineEvery: 4, frame: 5, wantNewline: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &Harness{
				payloadBytes: 16,
				newlineEvery: tt.newlineEvery,
				payloadBuf:   make([]byte, 0, 48),
				spinner:      []byte{'|', '/', '-', '\\'},
			}

			got := h.buildPayload(tt.frame)

			hasNewline := strings.HasSuffix(string(got), "\n")
			if hasNewline != tt.wantNewline {
				t.Fatalf("frame %d newlineEvery %d: trailing newline = %v, want %v (%q)",
					tt.frame, tt.newlineEvery, hasNewline, tt.wantNewline, got)
			}
		})
	}
}

// TestBuildPayload_ReusesBackingBuffer documents the allocation contract: the
// returned slice aliases the harness's reusable payloadBuf, so successive calls
// reuse the same backing array (the last call's bytes overwrite the previous).
func TestBuildPayload_ReusesBackingBuffer(t *testing.T) {
	h := &Harness{
		payloadBytes: 32,
		payloadBuf:   make([]byte, 0, 64),
		spinner:      []byte{'|', '/', '-', '\\'},
	}

	first := h.buildPayload(0)
	firstCap := cap(first)
	second := h.buildPayload(1)

	// Same backing array: cap is preserved and no reallocation happened because
	// payloadBytes still fits the existing buffer.
	if cap(second) != firstCap {
		t.Errorf("buffer reallocated unexpectedly: cap %d -> %d", firstCap, cap(second))
	}
	if &first[:1][0] != &second[:1][0] {
		t.Error("expected buildPayload to reuse the same backing buffer across calls")
	}
}

// TestBuildPayload_GrowsBufferWhenPayloadExceedsCap covers the resize branch:
// when payloadBytes outgrows the current buffer capacity, buildPayload must
// allocate a larger buffer and still produce a well-formed payload.
func TestBuildPayload_GrowsBufferWhenPayloadExceedsCap(t *testing.T) {
	h := &Harness{
		payloadBytes: 256, // far larger than the seeded cap
		payloadBuf:   make([]byte, 0, 8),
		spinner:      []byte{'|', '/', '-', '\\'},
	}

	got := h.buildPayload(0)

	if len(got) < 256 {
		t.Fatalf("payload length = %d, want >= 256 after grow", len(got))
	}
	if cap(h.payloadBuf) < 256 {
		t.Fatalf("payloadBuf cap = %d, want >= 256 after grow", cap(h.payloadBuf))
	}
	if !strings.HasPrefix(string(got), "\rframe 0 ") {
		t.Fatalf("payload lost its header after grow: %q", got[:16])
	}
}

// TestBuildPayload_EmptySpinnerOmitsGlyph guards the defensive len(h.spinner)>0
// branch: with no spinner configured the header is emitted without a glyph and
// padding still fills the payload to size.
func TestBuildPayload_EmptySpinnerOmitsGlyph(t *testing.T) {
	h := &Harness{
		payloadBytes: 16,
		payloadBuf:   make([]byte, 0, 48),
		spinner:      nil,
	}

	got := h.buildPayload(2)

	// "\rframe 2 " then immediately padding 'x', no spinner glyph in between.
	if !strings.HasPrefix(string(got), "\rframe 2 x") {
		t.Fatalf("expected header followed directly by padding, got %q", got)
	}
	if len(got) < 16 {
		t.Fatalf("payload length = %d, want >= 16", len(got))
	}
}
