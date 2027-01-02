package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/ui/common"
)

// activeTranscript returns the focused terminal pane's full transcript
// (scrollback + screen), captured under the pane's lock by ActiveTranscript.
// Empty when the focused pane has no transcript (dashboard, empty pane).
func (a *App) activeTranscript() string {
	switch a.focusedPane {
	case messages.PaneCenter:
		if a.center != nil {
			return a.center.ActiveTranscript()
		}
	case messages.PaneSidebarTerminal:
		if a.sidebarTerminal != nil {
			return a.sidebarTerminal.ActiveTranscript()
		}
	}
	return ""
}

// copyTranscriptCommand copies the focused terminal pane's transcript to the
// clipboard. The clipboard write runs inside the returned cmd — off the Update
// goroutine and off any tab lock, per the CopyToClipboardE contract — and the
// toast reports the real result instead of pre-claiming success.
// User-initiated, so the OSC52 env gate does not apply.
func (a *App) copyTranscriptCommand() tea.Cmd {
	text := a.activeTranscript()
	if text == "" {
		return a.toast.ShowWarning("No transcript to copy")
	}
	text, truncated := common.TruncateTranscriptTail(text)
	copyFn := a.copyToClipboardFn
	if copyFn == nil {
		copyFn = common.CopyToClipboardE
	}
	return func() tea.Msg {
		if err := copyFn(text, "transcript"); err != nil {
			return messages.Toast{
				Message: fmt.Sprintf("Copy transcript failed: %v", err),
				Level:   messages.ToastError,
			}
		}
		if truncated {
			return messages.Toast{
				Message: fmt.Sprintf("Copied transcript — truncated to last %d chars", len(text)),
				Level:   messages.ToastSuccess,
			}
		}
		return messages.Toast{
			Message: fmt.Sprintf("Copied transcript — %d chars", len(text)),
			Level:   messages.ToastSuccess,
		}
	}
}

// saveTranscriptCommand opens an input dialog for a destination path and
// snapshots the focused pane's transcript NOW — the terminal keeps scrolling
// while the dialog is up, so the confirm handler writes the captured bytes,
// not a re-read. Unlike the clipboard path there is no size cap: a file sink
// can hold the full scrollback.
func (a *App) saveTranscriptCommand() tea.Cmd {
	text := a.activeTranscript()
	if text == "" {
		return a.toast.ShowWarning("No transcript to save")
	}
	if a.config == nil || a.config.Paths == nil {
		return a.toast.ShowError("Save transcript: amux paths not initialized")
	}
	a.requestOverlayOpen(func() {
		a.dlg.transcript = text
		name := "transcript"
		if a.activeWorkspace != nil && a.activeWorkspace.Name != "" {
			// ValidateWorkspaceName already restricts to [a-zA-Z0-9._-],
			// so the name is filename-safe as-is.
			name = a.activeWorkspace.Name
		}
		filename := fmt.Sprintf("%s-%s.txt", name, time.Now().UTC().Format("20060102-150405"))
		defaultPath := filepath.Join(a.config.Paths.TranscriptsDir(), filename)
		// Keep the usual ~/... spelling in the narrow input field.
		if home, err := os.UserHomeDir(); err == nil {
			if rel, ok := strings.CutPrefix(defaultPath, filepath.Clean(home)+string(filepath.Separator)); ok {
				defaultPath = filepath.Join("~", rel)
			}
		}
		a.dialog = common.NewInputDialog(DialogSaveTranscript, "Save Transcript", "file path...").SetInputCharLimit(0)
		a.dialog.SetInputValidate(func(s string) string {
			if strings.TrimSpace(s) == "" {
				return "path cannot be empty"
			}
			return ""
		})
		a.presentDialog(a.dialog)
		// presentDialog → Show() resets the input; prefill after presenting.
		a.dialog.SetInputValue(defaultPath)
	})
	return nil
}

// browseTranscriptsCommand opens a file picker at the default save directory.
// The configured file viewer needs a workspace to host its tmux session.
func (a *App) browseTranscriptsCommand() tea.Cmd {
	if a.activeWorkspace == nil {
		return a.requireWorkspaceSelection("open transcript")
	}
	if a.config == nil || a.config.Paths == nil {
		return a.toast.ShowError("Open transcript: amux paths not initialized")
	}
	dir := a.config.Paths.TranscriptsDir()
	entries, err := os.ReadDir(dir)
	hasFile := false
	if err == nil {
		for _, e := range entries {
			if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				hasFile = true
				break
			}
		}
	}
	if !hasFile {
		return a.toast.ShowInfo("No transcripts saved yet")
	}
	a.requestOverlayOpen(func() {
		a.filePicker = common.NewFilePicker(DialogBrowseTranscripts, dir, false)
		a.filePicker.SetTitle("Open transcript")
		a.filePicker.SetPrimaryActionLabel("Open")
		a.presentFilePicker(a.filePicker)
	})
	if a.filePicker != nil && a.filePicker.Visible() {
		return a.filePicker.LoadCmd()
	}
	return nil
}
