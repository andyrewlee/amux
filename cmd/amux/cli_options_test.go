package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andyrewlee/amux/internal/config"
)

func TestCLITmuxOptionsDataDir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AMUX_TMUX_SERVER", "")
	dir := t.TempDir()
	t.Setenv(config.DataDirEnvVar, dir)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"ui":{"tmux_server":"custom"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if opts, err := cliTmuxOptions(); err != nil || opts.ServerName != "custom" {
		t.Fatalf("expected custom tmux server, got %+v, err=%v", opts, err)
	}
	t.Setenv(config.DataDirEnvVar, "relative")
	if _, err := cliTmuxOptions(); err == nil {
		t.Fatal("invalid data directory must not fall back to the default server")
	}
}

func TestCLITmuxOptions(t *testing.T) {
	const missing = "\x00missing"
	tests := []struct {
		name       string
		file       string
		envServer  string
		wantServer string
		wantConfig string
	}{
		{"no file", missing, "", "amux", "/dev/null"},
		{"malformed file", "{not json", "", "amux", "/dev/null"},
		{"wrong type", `{"ui": {"tmux_server": 7}}`, "", "amux", "/dev/null"},
		{"file values", `{"ui": {"tmux_server": "mine", "tmux_config": "/my.conf"}}`, "", "mine", "/my.conf"},
		{"broken sibling section", `{"assistants": 3, "ui": {"tmux_server": "mine"}}`, "", "mine", "/dev/null"},
		{"environment wins", `{"ui": {"tmux_server": "mine", "tmux_config": "/my.conf"}}`, "env", "env", "/my.conf"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("AMUX_TMUX_SERVER", tt.envServer)
			t.Setenv("AMUX_TMUX_CONFIG", "")
			t.Setenv("TMUX", "/tmp/tmux-501/default,1,0")
			if tt.file != missing {
				if err := os.Mkdir(filepath.Join(home, ".amux"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(home, ".amux", "config.json"), []byte(tt.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := cliTmuxOptions()
			if err != nil {
				t.Fatal(err)
			}
			if got.ServerName != tt.wantServer || got.ConfigPath != tt.wantConfig {
				t.Fatalf("server, config = %q, %q; want %q, %q", got.ServerName, got.ConfigPath, tt.wantServer, tt.wantConfig)
			}
			if _, err := os.Stat(filepath.Join(home, ".amux")); tt.file == missing && err == nil {
				t.Fatal("resolving options must not create ~/.amux")
			}
		})
	}
}

func TestPickSendTarget(t *testing.T) {
	rows := []agentListRow{
		{Session: "a-agent", Workspace: "feat", WorkspaceID: "id1", Project: "alpha", Type: "agent", State: "working"},
		{Session: "a-run-old", Workspace: "feat", WorkspaceID: "id1", Project: "alpha", Type: "run", paneDead: true},
		{Session: "b-agent", Workspace: "feat", WorkspaceID: "id2", Project: "beta", Type: "agent"},
		{Session: "b-run", Workspace: "feat", WorkspaceID: "id2", Project: "beta", Type: "run"},
		{Session: "c-dead-1", Workspace: "done", WorkspaceID: "id3", Project: "gamma", Type: "run", paneDead: true},
		{Session: "c-dead-2", Workspace: "done", WorkspaceID: "id3", Project: "gamma", Type: "agent", paneDead: true},
	}
	tests := []struct {
		name string
		sel  sessionSelector
		want string // resolved session, when code is 0
		code int
		says []string
	}{
		{name: "dead sibling does not compete with the live match", sel: sessionSelector{workspace: "id1"}, want: "a-agent"},
		{name: "project separates same-named workspaces", sel: sessionSelector{workspace: "feat", project: "alpha"}, want: "a-agent"},
		{name: "project alone", sel: sessionSelector{project: "alpha"}, want: "a-agent"},
		{name: "type narrows", sel: sessionSelector{project: "beta", typ: "run"}, want: "b-run"},
		{name: "exact session", sel: sessionSelector{session: "b-agent"}, want: "b-agent"},
		{
			name: "ambiguity lists live candidates with type and state", sel: sessionSelector{workspace: "feat"}, code: 3,
			says: []string{"3 sessions match", "a-agent  type=agent  state=working", "b-agent  type=agent  state=-", "b-run  type=run  state=-"},
		},
		{name: "lone dead match", sel: sessionSelector{session: "c-dead-1"}, code: 4, says: []string{"exited"}},
		{name: "lone dead match after narrowing", sel: sessionSelector{workspace: "feat", project: "alpha", typ: "run"}, code: 4, says: []string{"exited"}},
		{name: "several dead matches", sel: sessionSelector{workspace: "done"}, code: 3, says: []string{"c-dead-1  type=run  state=exited", "c-dead-2"}},
		{name: "no match names the selector", sel: sessionSelector{workspace: "feat", project: "nope"}, code: 3, says: []string{`--workspace "feat" --project "nope"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := pickSendTarget(rows, tt.sel)
			if tt.code == 0 {
				if err != nil || got != tt.want {
					t.Fatalf("pickSendTarget = %q, %v; want %q", got, err, tt.want)
				}
				return
			}
			var se *sendExitError
			if !errors.As(err, &se) || se.code != tt.code {
				t.Fatalf("error = %v, want exit code %d", err, tt.code)
			}
			for _, want := range tt.says {
				if !strings.Contains(se.msg, want) {
					t.Errorf("message missing %q:\n%s", want, se.msg)
				}
			}
			if tt.sel.workspace == "feat" && tt.sel.project == "" && strings.Contains(se.msg, "a-run-old") {
				t.Errorf("a dead session must not be offered beside live ones:\n%s", se.msg)
			}
		})
	}
}

// dispatchCLI runs argv through the same headless dispatchers, in the same
// order, as main.
func dispatchCLI(t *testing.T, args []string) int {
	t.Helper()
	for _, handle := range []func([]string) (bool, int){HandleStatusCLI, HandleAgentCLI, HandleProjectCLI} {
		if handled, code := handle(args); handled {
			return code
		}
	}
	t.Fatalf("no dispatcher handled %q", args)
	return 0
}

// Requested help is an answer: stdout, exit 0. A usage error is a failure:
// nothing on stdout, exit 2.
func TestVerbHelpExitCodes(t *testing.T) {
	verbs := [][]string{
		{"report"},
		{"wait"},
		{"send"},
		{"agent", "ls"},
		{"project", "ls"},
		{"project", "rename"},
	}
	for _, verb := range verbs {
		for flagArg, want := range map[string]int{"--help": 0, "-h": 0, "--no-such-flag": 2} {
			args := append(append([]string{}, verb...), flagArg)
			t.Run(strings.Join(args, " "), func(t *testing.T) {
				stdout := captureStdout(t)
				code := dispatchCLI(t, args)
				out := stdout()
				if code != want {
					t.Fatalf("exit = %d, want %d", code, want)
				}
				if hasUsage := strings.Contains(out, "Usage of amux "+strings.Join(verb, " ")); hasUsage != (want == 0) {
					t.Fatalf("stdout = %q for exit %d", out, want)
				}
			})
		}
	}
	for _, group := range []string{"agent", "project"} {
		for _, tt := range []struct {
			args []string
			want int
		}{{[]string{group}, 2}, {[]string{group, "--help"}, 0}, {[]string{group, "bogus"}, 2}} {
			stdout := captureStdout(t)
			code := dispatchCLI(t, tt.args)
			out := stdout()
			if code != tt.want || (out != "") != (tt.want == 0) {
				t.Errorf("%q: exit = %d, stdout = %q; want exit %d", tt.args, code, out, tt.want)
			}
		}
	}
}

func TestHelpSummary(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"-h"}, {"help"}} {
		if !isHelpInvocation(args) {
			t.Errorf("isHelpInvocation(%q) = false", args)
		}
	}
	for _, args := range [][]string{nil, {"status"}, {"--help", "extra"}} {
		if isHelpInvocation(args) {
			t.Errorf("isHelpInvocation(%q) = true", args)
		}
	}
	var out strings.Builder
	printHelpSummary(&out)
	for _, verb := range []string{"agent ls", "send", "wait", "report", "project ls", "project rename", "--skill", "--version"} {
		if !strings.Contains(out.String(), "amux "+verb) {
			t.Errorf("summary does not list %q", verb)
		}
	}
}
