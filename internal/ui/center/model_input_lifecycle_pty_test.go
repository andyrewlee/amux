package center

import (
	"bytes"
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/ui/ptyio"
	"github.com/andyrewlee/amux/internal/vterm"
)

func TestUpdatePTYOutput_DoesNotTagControlOnlyOutput(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	tab := &Tab{
		ID:          TabID("tab-1"),
		Assistant:   "codex",
		Workspace:   ws,
		SessionName: "amux-test-session",
		Running:     true,
	}
	m.tabs.ByWorkspace[wsID] = []*Tab{tab}
	m.tabs.ActiveByWorkspace[wsID] = 0
	_ = m.updatePTYOutput(PTYOutput{
		WorkspaceID: wsID,
		TabID:       tab.ID,
		Data:        []byte("\x1b[?2004h\x1b[?2004l"),
	})
	if !tab.lastActivityTagAt.IsZero() {
		t.Fatalf("expected lastActivityTagAt to remain zero for control-only output, got %v", tab.lastActivityTagAt)
	}
	if !tab.lastVisibleOutput.IsZero() {
		t.Fatalf("expected lastVisibleOutput to remain zero for control-only output, got %v", tab.lastVisibleOutput)
	}
	if tab.pendingVisibleOutput {
		t.Fatalf("expected pendingVisibleOutput to remain false for control-only output")
	}
}

func TestUpdatePTYOutput_TagsVisibleOutput(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	before := time.Now().Add(-2 * activityTagThrottle)
	tab := &Tab{
		ID:          TabID("tab-1"),
		Assistant:   "codex",
		Workspace:   ws,
		SessionName: "amux-test-session",
		Running:     true,
		tabActivityState: tabActivityState{
			lastActivityTagAt: before,
		},
	}
	m.tabs.ByWorkspace[wsID] = []*Tab{tab}
	m.tabs.ActiveByWorkspace[wsID] = 0
	_ = m.updatePTYOutput(PTYOutput{
		WorkspaceID: wsID,
		TabID:       tab.ID,
		Data:        []byte("visible output"),
	})
	if !tab.lastVisibleOutput.IsZero() {
		t.Fatalf("expected lastVisibleOutput to remain zero until flush, got %v", tab.lastVisibleOutput)
	}
	if !tab.lastActivityTagAt.Equal(before) {
		t.Fatalf("expected lastActivityTagAt unchanged before flush, before=%v after=%v", before, tab.lastActivityTagAt)
	}
	if !tab.pendingVisibleOutput {
		t.Fatalf("expected pendingVisibleOutput to be set for visible output")
	}
}

func TestUpdatePTYOutput_ResetsActivityStateAfterOverflowCarryTrim(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	tab := &Tab{
		ID:        TabID("tab-1"),
		Assistant: "codex",
		Workspace: ws,
		Running:   true,
		State: ptyio.State{
			OverflowTrimCarry: vterm.ParserCarryState{Mode: vterm.ParserCarryCSI},
		},
		tabActivityState: tabActivityState{
			activityANSIState: ansiActivityCSI,
		},
	}
	m.tabs.ByWorkspace[wsID] = []*Tab{tab}
	m.tabs.ActiveByWorkspace[wsID] = 0
	_ = m.updatePTYOutput(PTYOutput{
		WorkspaceID: wsID,
		TabID:       tab.ID,
		Data:        []byte("31mX"),
	})
	if string(tab.PendingOutput) != "X" {
		t.Fatalf("expected overflow carry trim to retain visible suffix, got %q", tab.PendingOutput)
	}
	if tab.OverflowTrimCarry != (vterm.ParserCarryState{}) {
		t.Fatalf("expected overflow trim carry cleared, got %+v", tab.OverflowTrimCarry)
	}
	if tab.activityANSIState != ansiActivityText {
		t.Fatalf("expected activity ANSI state reset to text, got %v", tab.activityANSIState)
	}
	if !tab.pendingVisibleOutput {
		t.Fatal("expected trimmed visible byte to mark pending visible output")
	}
}

func TestUpdatePTYOutput_EndsBootstrapAfterQuietGap(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	tab := &Tab{
		ID:          TabID("tab-1"),
		Assistant:   "codex",
		Workspace:   ws,
		SessionName: "amux-test-session",
		Terminal:    vterm.New(80, 24),
		Running:     true,
		tabActivityState: tabActivityState{
			bootstrapActivity:     true,
			bootstrapLastOutputAt: time.Now().Add(-(bootstrapQuietGap + 200*time.Millisecond)),
		},
	}
	m.tabs.ByWorkspace[wsID] = []*Tab{tab}
	m.tabs.ActiveByWorkspace[wsID] = 0
	m.workspace = ws
	_ = m.updatePTYOutput(PTYOutput{
		WorkspaceID: wsID,
		TabID:       tab.ID,
		Data:        []byte("real output after quiet"),
	})

	tab.mu.Lock()
	bootstrap := tab.bootstrapActivity
	tab.mu.Unlock()
	if bootstrap {
		t.Fatal("expected bootstrapActivity to end after quiet gap before new output")
	}

	tab.LastOutputAt = time.Now().Add(-time.Second)
	tab.FlushPendingSince = tab.LastOutputAt
	m.tabEvents = nil
	_ = m.updatePTYFlush(PTYFlush{WorkspaceID: wsID, TabID: tab.ID})
	if tab.lastVisibleOutput.IsZero() {
		t.Fatal("expected output after bootstrap quiet gap to mark visible activity")
	}
}

func TestUpdatePTYFlush_TagsVisibleScreenDelta(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	before := time.Now().Add(-2 * activityTagThrottle)
	tab := &Tab{
		ID:          TabID("tab-1"),
		Assistant:   "codex",
		Workspace:   ws,
		SessionName: "amux-test-session",
		Terminal:    vterm.New(80, 24),
		Running:     true,
		tabActivityState: tabActivityState{
			lastActivityTagAt: before,
		},
	}
	m.tabs.ByWorkspace[wsID] = []*Tab{tab}
	m.tabs.ActiveByWorkspace[wsID] = 0
	m.workspace = ws
	_ = m.updatePTYOutput(PTYOutput{
		WorkspaceID: wsID,
		TabID:       tab.ID,
		Data:        []byte("visible output"),
	})
	tab.LastOutputAt = time.Now().Add(-time.Second)
	tab.FlushPendingSince = tab.LastOutputAt
	m.tabEvents = nil
	_ = m.updatePTYFlush(PTYFlush{WorkspaceID: wsID, TabID: tab.ID})
	if tab.lastVisibleOutput.IsZero() {
		t.Fatalf("expected first visible delta flush to set lastVisibleOutput")
	}
	if !tab.lastActivityTagAt.After(before) {
		t.Fatalf("expected first visible delta flush to move lastActivityTagAt, before=%v after=%v", before, tab.lastActivityTagAt)
	}
	_ = m.updatePTYOutput(PTYOutput{
		WorkspaceID: wsID,
		TabID:       tab.ID,
		Data:        []byte("\nmore visible output"),
	})
	tab.LastOutputAt = time.Now().Add(-time.Second)
	tab.FlushPendingSince = tab.LastOutputAt
	_ = m.updatePTYFlush(PTYFlush{WorkspaceID: wsID, TabID: tab.ID})
	if tab.lastVisibleOutput.IsZero() {
		t.Fatalf("expected second visible delta flush to set lastVisibleOutput")
	}
	if !tab.lastActivityTagAt.After(before) {
		t.Fatalf("expected second visible delta flush to move lastActivityTagAt, before=%v after=%v", before, tab.lastActivityTagAt)
	}
	if tab.pendingVisibleOutput {
		t.Fatalf("expected pendingVisibleOutput cleared after flush")
	}
}

func TestUpdatePTYFlush_DoesNotTagUnchangedVisibleScreen(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	tab := &Tab{
		ID:          TabID("tab-1"),
		Assistant:   "codex",
		Workspace:   ws,
		SessionName: "amux-test-session",
		Terminal:    vterm.New(80, 24),
		Running:     true,
	}
	m.tabs.ByWorkspace[wsID] = []*Tab{tab}
	m.tabs.ActiveByWorkspace[wsID] = 0
	m.workspace = ws
	_ = m.updatePTYOutput(PTYOutput{
		WorkspaceID: wsID,
		TabID:       tab.ID,
		Data:        []byte("stable"),
	})
	tab.LastOutputAt = time.Now().Add(-time.Second)
	tab.FlushPendingSince = tab.LastOutputAt
	m.tabEvents = nil
	_ = m.updatePTYFlush(PTYFlush{WorkspaceID: wsID, TabID: tab.ID})
	firstVisible := tab.lastVisibleOutput
	firstTag := tab.lastActivityTagAt
	if firstVisible.IsZero() {
		t.Fatalf("expected initial visible output to set activity timestamp")
	}
	if firstTag.IsZero() {
		t.Fatalf("expected initial visible output to set activity tag timestamp")
	}
	_ = m.updatePTYOutput(PTYOutput{
		WorkspaceID: wsID,
		TabID:       tab.ID,
		Data:        []byte("\rstable"),
	})
	tab.LastOutputAt = time.Now().Add(-time.Second)
	tab.FlushPendingSince = tab.LastOutputAt
	m.tabEvents = nil
	_ = m.updatePTYFlush(PTYFlush{WorkspaceID: wsID, TabID: tab.ID})
	if !tab.lastVisibleOutput.Equal(firstVisible) {
		t.Fatalf("expected unchanged rendered content not to refresh lastVisibleOutput: before=%v after=%v", firstVisible, tab.lastVisibleOutput)
	}
	if !tab.lastActivityTagAt.Equal(firstTag) {
		t.Fatalf("expected unchanged rendered content not to refresh lastActivityTagAt: before=%v after=%v", firstTag, tab.lastActivityTagAt)
	}
}

func TestUpdatePTYFlush_RebuffersChunkAfterActorFallbackWithOlderPendingWrites(t *testing.T) {
	m := newTestModel()
	m.setTabActorReady()
	m.tabEvents = make(chan tabEvent, 1)
	m.tabEvents <- tabEvent{kind: tabEventWriteOutput}
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	prevCarry := vterm.ParserCarryState{Mode: vterm.ParserCarryCSIParam}
	chunk := []byte("1mX\nproc(1) malloc")
	tab := &Tab{
		ID:        TabID("tab-1"),
		Assistant: "codex",
		Workspace: ws,
		Terminal:  vterm.New(80, 24),
		Running:   true,
		State: ptyio.State{
			PendingOutput: append([]byte(nil), chunk...),
		},
		tabActorWriteState: tabActorWriteState{
			actorWritesPending:       1,
			actorWriteEpoch:          11,
			actorQueuedCarry:         prevCarry,
			actorQueuedNoiseTrailing: []byte("queued-noise"),
		},
	}
	prevNoiseTrailing := append([]byte(nil), tab.actorQueuedNoiseTrailing...)
	m.tabs.ByWorkspace[wsID] = []*Tab{tab}
	m.tabs.ActiveByWorkspace[wsID] = 0
	m.workspace = ws
	_ = m.updatePTYFlush(PTYFlush{WorkspaceID: wsID, TabID: tab.ID})
	if tab.actorWritesPending != 1 {
		t.Fatalf("expected older queued write to remain pending, got %d", tab.actorWritesPending)
	}
	if tab.actorQueuedCarry != prevCarry {
		t.Fatalf("expected queued carry restored to %+v, got %+v", prevCarry, tab.actorQueuedCarry)
	}
	if !bytes.Equal(tab.actorQueuedNoiseTrailing, prevNoiseTrailing) {
		t.Fatalf("expected queued noise trailing restored to %q, got %q", prevNoiseTrailing, tab.actorQueuedNoiseTrailing)
	}
	if !bytes.Equal(tab.PendingOutput, chunk) {
		t.Fatalf("expected chunk to be rebuffered for in-order retry, got %q", tab.PendingOutput)
	}
	if len(tab.NoiseTrailing) != 0 {
		t.Fatalf("expected no synchronous fallback write while older actor writes remain, got trailing %q", tab.NoiseTrailing)
	}
	if tab.Terminal.ParserCarryState() != (vterm.ParserCarryState{}) {
		t.Fatalf("expected terminal parser state unchanged until actor backlog drains, got %+v", tab.Terminal.ParserCarryState())
	}
}

func TestUpdatePTYFlush_SuppressesImmediateUserInputEcho(t *testing.T) {
	m := newTestModel()
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())
	tab := &Tab{
		ID:          TabID("tab-1"),
		Assistant:   "codex",
		Workspace:   ws,
		SessionName: "amux-test-session",
		Terminal:    vterm.New(80, 24),
		Running:     true,
		tabActivityState: tabActivityState{
			lastUserInputAt: time.Now(),
		},
	}
	m.tabs.ByWorkspace[wsID] = []*Tab{tab}
	m.tabs.ActiveByWorkspace[wsID] = 0
	m.workspace = ws
	_ = m.updatePTYOutput(PTYOutput{
		WorkspaceID: wsID,
		TabID:       tab.ID,
		Data:        []byte("echoed input"),
	})
	tab.LastOutputAt = time.Now().Add(-time.Second)
	tab.FlushPendingSince = tab.LastOutputAt
	m.tabEvents = nil
	_ = m.updatePTYFlush(PTYFlush{WorkspaceID: wsID, TabID: tab.ID})
	_ = m.updatePTYOutput(PTYOutput{
		WorkspaceID: wsID,
		TabID:       tab.ID,
		Data:        []byte("still echoed input"),
	})
	tab.LastOutputAt = time.Now().Add(-time.Second)
	tab.FlushPendingSince = tab.LastOutputAt
	_ = m.updatePTYFlush(PTYFlush{WorkspaceID: wsID, TabID: tab.ID})
	if !tab.lastVisibleOutput.IsZero() {
		t.Fatalf("expected user-input echo not to set lastVisibleOutput, got %v", tab.lastVisibleOutput)
	}
	if !tab.lastActivityTagAt.IsZero() {
		t.Fatalf("expected user-input echo not to set lastActivityTagAt, got %v", tab.lastActivityTagAt)
	}
}

func TestUpdatePTYFlush_RebufferPreservesOrderWithTrailingPending(t *testing.T) {
	m := newTestModel()
	m.setTabActorReady()
	m.tabEvents = make(chan tabEvent, 1)
	m.tabEvents <- tabEvent{kind: tabEventWriteOutput} // fill queue so sendTabEvent fails
	ws := newTestWorkspace("ws", "/repo/ws")
	wsID := string(ws.ID())

	// head exceeds the active drain chunk so the flush leaves a non-empty
	// remainder; tail makes prepend-vs-append distinguishable (the existing
	// rebuffer test seeds pendingOutput==chunk, an empty tail that cannot).
	head := bytes.Repeat([]byte("H"), ptyFlushChunkSizeActive+8)
	tail := []byte("TAILxyz")
	original := append(append([]byte(nil), head...), tail...)
	tab := &Tab{
		ID:        TabID("tab-order"),
		Assistant: "codex",
		Workspace: ws,
		Terminal:  vterm.New(80, 24),
		Running:   true,
		State: ptyio.State{
			PendingOutput: append([]byte(nil), original...),
		},
		pendingOutputBytes: len(original),
		tabActorWriteState: tabActorWriteState{
			actorWritesPending: 1,
			actorWriteEpoch:    11,
		},
	}
	m.tabs.ByWorkspace[wsID] = []*Tab{tab}
	m.tabs.ActiveByWorkspace[wsID] = 0
	m.workspace = ws
	_ = m.updatePTYFlush(PTYFlush{WorkspaceID: wsID, TabID: tab.ID})
	if !bytes.Equal(tab.PendingOutput, original) {
		t.Fatalf("rebuffer must restore original stream order (prepend); len=%d endsWithTail=%v", len(tab.PendingOutput), bytes.HasSuffix(tab.PendingOutput, tail))
	}
	if !bytes.HasSuffix(tab.PendingOutput, tail) {
		t.Fatalf("tail no longer at the end — chunk was appended, reordering the stream")
	}
}
