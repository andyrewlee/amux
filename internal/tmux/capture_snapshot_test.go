package tmux

import "testing"

func TestPaneSnapshotInfoForPane_RequiresModeMetadata(t *testing.T) {
	cols, rows, supported, err := paneSnapshotInfoForPane(
		"%1",
		Options{},
		func(paneID string, opts Options) (bool, error) {
			return true, nil
		},
		func(paneID string, opts Options) (PaneSnapshotMeta, error) {
			return PaneSnapshotMeta{Cols: 91, Rows: 27, HasSize: true}, nil
		},
	)
	if err != nil {
		t.Fatalf("paneSnapshotInfoForPane: %v", err)
	}
	if supported || cols != 0 || rows != 0 {
		t.Fatalf("expected missing mode metadata to mark pane snapshot info unsupported, got supported=%v size=%dx%d", supported, cols, rows)
	}
}

func TestPaneSnapshotInfoForPane_PreservesAuthoritativeSize(t *testing.T) {
	cols, rows, supported, err := paneSnapshotInfoForPane(
		"%1",
		Options{},
		func(paneID string, opts Options) (bool, error) {
			return true, nil
		},
		func(paneID string, opts Options) (PaneSnapshotMeta, error) {
			return PaneSnapshotMeta{
				Cols:      91,
				Rows:      27,
				HasSize:   true,
				ModeState: PaneModeState{HasState: true},
			}, nil
		},
	)
	if err != nil {
		t.Fatalf("paneSnapshotInfoForPane: %v", err)
	}
	if !supported || cols != 91 || rows != 27 {
		t.Fatalf("expected authoritative pane size to be preserved, got supported=%v size=%dx%d", supported, cols, rows)
	}
}
