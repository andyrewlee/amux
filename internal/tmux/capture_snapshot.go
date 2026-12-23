package tmux

import (
	"strconv"
)

func paneSnapshotInfoForPane(
	paneID string,
	opts Options,
	coversVisibleWindow func(string, Options) (bool, error),
	metadata func(string, Options) (PaneSnapshotMeta, error),
) (int, int, bool, error) {
	if paneID == "" {
		return 0, 0, false, nil
	}
	supported, err := coversVisibleWindow(paneID, opts)
	if err != nil {
		return 0, 0, false, err
	}
	if !supported {
		return 0, 0, false, nil
	}
	meta, err := metadata(paneID, opts)
	if err != nil {
		return 0, 0, false, err
	}
	if !meta.HasSize || meta.Cols <= 0 || meta.Rows <= 0 {
		return 0, 0, false, nil
	}
	if !meta.ModeState.HasState {
		return 0, 0, false, nil
	}
	return meta.Cols, meta.Rows, true, nil
}

func paneSnapshotMetadataForPane(paneID string, opts Options) (PaneSnapshotMeta, error) {
	if paneID == "" {
		return PaneSnapshotMeta{}, nil
	}
	cmd, cancel := tmuxCommand(
		opts,
		"list-panes",
		"-t",
		paneID,
		"-F",
		"#{pane_id}\t#{pane_width}\t#{pane_height}\t#{cursor_x}\t#{cursor_y}\t#{alternate_on}\t#{alternate_saved_x}\t#{alternate_saved_y}\t#{cursor_flag}\t#{origin_flag}\t#{scroll_region_upper}\t#{scroll_region_lower}",
	)
	defer cancel()
	output, err := runTmuxCmd(cmd)
	if err != nil {
		return PaneSnapshotMeta{}, err
	}
	for _, line := range parseOutputLines(output) {
		parts, err := parseTabFields(line, 12)
		if err != nil || parts[0] != paneID {
			continue
		}
		meta := PaneSnapshotMeta{}
		cols, errCols := strconv.Atoi(parts[1])
		rows, errRows := strconv.Atoi(parts[2])
		if errCols == nil && errRows == nil && cols > 0 && rows > 0 {
			meta.Cols = cols
			meta.Rows = rows
			meta.HasSize = true
		}
		cursorX, errCursorX := strconv.Atoi(parts[3])
		cursorY, errCursorY := strconv.Atoi(parts[4])
		if errCursorX == nil && errCursorY == nil {
			meta.CursorX = cursorX
			meta.CursorY = cursorY
			meta.HasCursor = true
		}
		modeState, _ := parsePaneModeState([]string{
			parts[0],
			parts[5],
			parts[6],
			parts[7],
			parts[8],
			parts[9],
			parts[10],
			parts[11],
		}, paneID)
		meta.ModeState = modeState
		return meta, nil
	}
	return PaneSnapshotMeta{}, nil
}
