package tmux

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andyrewlee/amux/internal/shellutil"
	"github.com/andyrewlee/amux/internal/testutil"
)

// TestClientCommandKeepsTrailingSemicolons runs the real create command with
// names and a working directory ending in ';'. An unescaped one ends the tmux
// command there: a tag loses its last byte, and a directory splits new-session
// in two so no session is created at all.
func TestClientCommandKeepsTrailingSemicolons(t *testing.T) {
	opts := realTmuxServerWithKeepalive(t)
	workDir := filepath.Join(t.TempDir(), "repo;")
	if err := os.Mkdir(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	workDir, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		t.Fatal(err)
	}
	cwdFile := filepath.Join(t.TempDir(), "cwd")
	const session = "create-semi"

	prepared, err := NewClientCommand(session, ClientCommandParams{
		WorkDir: workDir,
		Command: "pwd -P > " + shellutil.ShellQuote(cwdFile) + "; exec sleep 300",
		Options: opts,
		Tags: SessionTags{
			WorkspaceID: "ws-semi", TabID: "tab-semi", Type: "agent",
			WorkspaceName: "feature;", ProjectName: `name\;`,
		},
	})
	if err != nil {
		t.Fatalf("NewClientCommand() error = %v", err)
	}
	t.Cleanup(prepared.AbortBeforeStart)
	// The final attach fails without a terminal; everything before it ran.
	_ = exec.Command("sh", "-c", prepared.Command).Run()
	waitForSessionExists(t, opts, session)

	rows, err := SessionsWithTags(map[string]string{"@amux_workspace": "ws-semi"},
		[]string{"@amux_type", "@amux_workspace_name", "@amux_project"}, opts)
	if err != nil || len(rows) != 1 {
		t.Fatalf("SessionsWithTags = %+v, %v; want one session", rows, err)
	}
	// @amux_project is set after @amux_workspace_name, so it also proves the
	// chain went on past the first semicolon.
	for key, want := range map[string]string{
		"@amux_type": "agent", "@amux_workspace_name": "feature;", "@amux_project": `name\;`,
	} {
		if got := rows[0].Tags[key]; got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}

	readCwd := func() string {
		data, _ := os.ReadFile(cwdFile)
		return strings.TrimSuffix(string(data), "\n")
	}
	if !eventually(testutil.FinishTimeout, func() bool { return readCwd() == workDir }) {
		t.Errorf("pane cwd = %q, want %q", readCwd(), workDir)
	}
}

// TestSettingsScriptKeepsTrailingSemicolons runs the chained invocation and
// the one-at-a-time fallback separately. Run together, the fallback would
// repair a broken chain and hide it; both must store the same values.
func TestSettingsScriptKeepsTrailingSemicolons(t *testing.T) {
	opts := realTmuxServerWithKeepalive(t)
	for _, half := range []string{"chained", "fallback"} {
		for i, text := range semicolonTexts {
			session := SessionName(half, string(rune('a'+i)))
			createSession(t, opts, session, "sleep 300")
			target := shellutil.ShellQuote(exactSessionOptionTarget(session))
			settings := append(
				sessionSettingArgs(target, opts, SessionTags{WorkspaceID: "ws", WorkspaceName: text, ProjectName: text}),
				[]string{"-t", target, "@amux_last", "set"})

			chained, fallback, ok := strings.Cut(settingsScript(tmuxBase(opts), settings), " || ")
			if !ok {
				t.Fatal("settings script has no fallback half")
			}
			script := chained
			if half == "fallback" {
				script = fallback
			}
			if out, err := exec.Command("sh", "-c", script).CombinedOutput(); err != nil {
				t.Errorf("%s half with %q: %v\n%s", half, text, err, out)
			}
			for key, want := range map[string]string{
				"@amux_workspace_name": text, "@amux_project": text, "@amux_last": "set",
			} {
				if got := showSessionOption(t, opts, session, key); got != want {
					t.Errorf("%s half: %s = %q, want %q", half, key, got, want)
				}
			}
		}
	}
}

// TestDetachedSessionsStartInDirectoryEndingInSemicolon covers the two run
// script creators, which build their own new-session command.
func TestDetachedSessionsStartInDirectoryEndingInSemicolon(t *testing.T) {
	opts := realTmuxServerWithKeepalive(t)
	workDir := filepath.Join(t.TempDir(), "repo;")
	if err := os.Mkdir(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	workDir, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		t.Fatal(err)
	}
	for name, create := range map[string]func(string, string, string, []string, Options, SessionTags) error{
		"create-detached": CreateDetachedSession,
		"ensure-detached": EnsureDetachedSession,
	} {
		cwdFile := filepath.Join(t.TempDir(), "cwd")
		command := "pwd -P > " + shellutil.ShellQuote(cwdFile) + "; exec sleep 300"
		if err := create(name, workDir, command, nil, opts, SessionTags{WorkspaceID: "ws", Type: "run"}); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		readCwd := func() string {
			data, _ := os.ReadFile(cwdFile)
			return strings.TrimSuffix(string(data), "\n")
		}
		if !eventually(testutil.FinishTimeout, func() bool { return readCwd() == workDir }) {
			t.Errorf("%s: pane cwd = %q, want %q", name, readCwd(), workDir)
		}
	}
}
