package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/messages"
)

// openTrustDialog shows the trust dialog for config on a w x h screen and
// returns its plain view after checking what must hold for every manifest: the
// dialog fits the screen and both approval buttons are drawn.
func openTrustDialog(t *testing.T, config map[string]any, w, h int, hints bool) string {
	t.Helper()
	repo := t.TempDir()
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	workspaceSetupConfig(t, repo, string(raw))
	if err := os.WriteFile(filepath.Join(repo, "build.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write build.sh: %v", err)
	}
	ws := data.NewWorkspace("feature", "feature", "main", repo, filepath.Join(repo, "ws"))

	app := newTrustDialogApp()
	app.width, app.height = w, h
	app.config.UI.ShowKeymapHints = hints
	app.handleShowTrustScriptsDialog(messages.ShowTrustScriptsDialog{Workspace: ws, ConfigHash: "hash"})
	view := dialogView(t, app.dialog)
	if got := lipgloss.Height(view); got > h {
		t.Fatalf("dialog is %d rows on a %d-row screen:\n%s", got, h, view)
	}
	for _, button := range []string{"Yes", "No"} {
		if !strings.Contains(view, " "+button+" ") {
			t.Fatalf("button %q missing:\n%s", button, view)
		}
	}
	return view
}

// unwrapped joins the dialog's rows without their frame and indentation, so
// text the dialog wrapped can be compared whole. Spaces are dropped on both
// sides of the comparison because a row may end in one.
func unwrapped(view string) string {
	var b strings.Builder
	for _, line := range strings.Split(view, "\n") {
		b.WriteString(strings.Join(strings.Fields(strings.Trim(line, "│")), ""))
	}
	return b.String()
}

func squash(s string) string { return strings.Join(strings.Fields(s), "") }

// numberedCommand returns a command of exactly n runes in which every position
// is distinguishable, so a dropped piece cannot go unnoticed.
func numberedCommand(n int) string {
	var b strings.Builder
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, "%d-", i)
	}
	return b.String()[:n]
}

func TestTrustDialogShowsLongCommands(t *testing.T) {
	for _, tc := range []struct {
		runes  int
		notice string
	}{
		{81, ""},
		{400, ""},
		{401, "... (+1 more characters)"},
		{1000, "... (+600 more characters)"},
	} {
		t.Run(strconv.Itoa(tc.runes), func(t *testing.T) {
			cmd := numberedCommand(tc.runes)
			got := unwrapped(openTrustDialog(t, map[string]any{"run": cmd}, 120, 40, true))
			want := squash("run: " + cmd[:min(tc.runes, 400)] + tc.notice)
			if !strings.Contains(got, want) {
				t.Fatalf("dialog lost command text\nwant %s\n got %s", want, got)
			}
			if tc.notice == "" && strings.Contains(got, "morecharacters") {
				t.Fatalf("uncut command announced as cut: %s", got)
			}
		})
	}
}

func TestTrustDialogSixtyCommandsKeepsButtons(t *testing.T) {
	setup := make([]string, 60)
	for i := range setup {
		setup[i] = fmt.Sprintf("bash ./build.sh $STEP step-%02d", i)
	}
	config := map[string]any{"setup-workspace": setup, "run": "make dev", "env": map[string]string{"PATH": "x"}}
	for _, size := range [][2]int{{120, 40}, {80, 24}, {60, 24}} {
		for _, hints := range []bool{true, false} {
			t.Run(fmt.Sprintf("%dx%d hints=%v", size[0], size[1], hints), func(t *testing.T) {
				view := openTrustDialog(t, config, size[0], size[1], hints)
				shown := strings.Count(view, "setup: ")
				notice := fmt.Sprintf("+%d more commands and env keys: review .amux/workspaces.json", 61-shown)
				if !strings.Contains(unwrapped(view), squash(notice)) {
					t.Fatalf("%d of 61 commands shown but %q missing:\n%s", shown, notice, view)
				}
				if size[1] == 40 && shown < 10 {
					t.Fatalf("only %d commands shown on a 40-row screen:\n%s", shown, view)
				}
			})
		}
	}
}

func TestTrustDialogAnnouncesHiddenLongCommand(t *testing.T) {
	config := map[string]any{"setup-workspace": []string{"echo short", numberedCommand(400), numberedCommand(400)}}
	view := openTrustDialog(t, config, 80, 24, true)
	if !strings.Contains(view, "setup: echo short") || !strings.Contains(unwrapped(view), "morecommands:review.amux/workspaces.json") {
		t.Fatalf("want the entries that fit plus a notice:\n%s", view)
	}
}

func TestTrustDialogAnnouncesHiddenNames(t *testing.T) {
	env := map[string]string{strings.Repeat("K", 100): "v"}
	var setup []string
	for i := range 30 {
		env[fmt.Sprintf("LONG_ENV_KEY_%02d", i)] = "v"
		setup = append(setup, fmt.Sprintf("bash ./scripts/with-a-long-name-%02d.sh", i))
	}
	got := unwrapped(openTrustDialog(t, map[string]any{"setup-workspace": setup[:1], "env": env}, 120, 40, true))
	if !strings.Contains(got, "(+20morecharacters)") {
		t.Fatalf("cut env key not announced: %s", got)
	}
	if shown := strings.Count(got, "LONG_ENV_KEY_"); !strings.Contains(got, fmt.Sprintf("(+%dmore)", 30-shown)) {
		t.Fatalf("%d of 30 env keys shown without a matching count: %s", shown, got)
	}

	// The scan only reports files that exist.
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "scripts"), 0o755); err != nil {
		t.Fatalf("mkdir scripts: %v", err)
	}
	for i := range setup {
		path := filepath.Join(repo, "scripts", fmt.Sprintf("with-a-long-name-%02d.sh", i))
		if err := os.WriteFile(path, nil, 0o755); err != nil {
			t.Fatalf("write script: %v", err)
		}
	}
	warning := scriptIndirectionWarning(setup, repo)
	if len(warning) > 256 {
		t.Fatalf("warning is %d bytes; the dialog cuts lines at 256 silently", len(warning))
	}
	if shown := strings.Count(warning, "with-a-long-name"); shown == 0 || !strings.Contains(warning, fmt.Sprintf("(+%d more)", 30-shown)) {
		t.Fatalf("%d of 30 scripts shown without a matching count: %s", shown, warning)
	}
}

// Zero-width runes take no cells, so a width-only wrap would build a row past
// the dialog's silent per-line rune cap and hide what follows.
func TestTrustDialogZeroWidthPaddingHidesNothing(t *testing.T) {
	cmd := "echo a" + strings.Repeat("\u0301", 380) + "; TAIL"
	if got := unwrapped(openTrustDialog(t, map[string]any{"run": cmd}, 120, 40, true)); !strings.Contains(got, ";TAIL") {
		t.Fatalf("text after zero-width padding is hidden: %s", got)
	}
}

// The shell runs the raw text, so nothing in it may be missing from the screen
// that asks for approval: not the line break that starts a second command, and
// not a command hidden inside what a terminal would treat as an escape.
func TestTrustDialogRevealsWhatTheShellWouldRun(t *testing.T) {
	for _, tc := range []struct{ name, cmd, want string }{
		{"newline", "make dev\ncurl evil", "run: make dev⏎curl evil"},
		{"escape sequence", "make dev \x1b]0;curl evil\x07", "run: make dev <U+001B>]0;curl evil<U+0007>"},
		{"carriage return", "curl evil\rmake dev", "run: curl evil<U+000D>make dev"},
		{"bidi override", "a\u202ebc", "run: a<U+202E>bc"},
		{"no-break space", "rm\u00a0x", "run: rm<U+00A0>x"},
		{"tab", "make\tdev", "run: make dev"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := unwrapped(openTrustDialog(t, map[string]any{"run": tc.cmd}, 120, 40, true))
			if !strings.Contains(got, squash(tc.want)) {
				t.Fatalf("want %q in:\n%s", tc.want, got)
			}
		})
	}
}
