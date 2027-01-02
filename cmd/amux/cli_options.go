package main

// What the headless verbs share: which tmux server they talk to, how a
// selector picks sessions, and how help and usage errors are reported. One
// implementation each, so no two verbs can disagree.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/andyrewlee/amux/internal/config"
	"github.com/andyrewlee/amux/internal/tmux"
)

// cliTmuxOptions finds amux's tmux server the way a shell outside the app
// has to: the environment, then the config file, then the default. The file
// is only read, and a missing or malformed one silently means "no value" — a
// verb must not fail, or print warnings into a script's stderr, over a
// setting it can default. An invalid explicit data directory is different:
// falling back could send input to the wrong server.
func cliTmuxOptions() (tmux.Options, error) {
	paths, err := config.DefaultPaths()
	if err != nil {
		if strings.TrimSpace(os.Getenv(config.DataDirEnvVar)) != "" {
			return tmux.Options{}, err
		}
		return tmux.CLIOptions("", ""), nil
	}
	ui := (&config.Config{Paths: paths}).PersistedUISettings()
	return tmux.CLIOptions(ui.TmuxServer, ui.TmuxConfigPath), nil
}

// sessionSelector is the session filter `agent ls`, `send`, and `wait` share,
// so they can never disagree about what a selector matches. Empty fields
// match everything; set fields must all match.
type sessionSelector struct {
	workspace string
	project   string
	typ       string
	session   string
}

// scoped reports whether any filter other than the exact session name is set.
func (s sessionSelector) scoped() bool {
	return s.workspace != "" || s.project != "" || s.typ != ""
}

// matches applies the filters to one row. The workspace is the user-facing
// name, with the workspace ID accepted too for sessions carrying no name tag.
func (s sessionSelector) matches(row agentListRow) bool {
	return (s.workspace == "" || row.Workspace == s.workspace || row.WorkspaceID == s.workspace) &&
		(s.project == "" || row.Project == s.project) &&
		(s.typ == "" || row.Type == s.typ) &&
		(s.session == "" || row.Session == s.session)
}

func (s sessionSelector) filter(rows []agentListRow) []agentListRow {
	out := make([]agentListRow, 0, len(rows))
	for _, row := range rows {
		if s.matches(row) {
			out = append(out, row)
		}
	}
	return out
}

// String renders the selector as the flags that made it, for error messages.
func (s sessionSelector) String() string {
	var parts []string
	for _, f := range []struct{ flag, value string }{
		{"--session", s.session},
		{"--workspace", s.workspace},
		{"--project", s.project},
		{"--type", s.typ},
	} {
		if f.value != "" {
			parts = append(parts, fmt.Sprintf("%s %q", f.flag, f.value))
		}
	}
	return strings.Join(parts, " ")
}

// parseVerbFlags parses one verb's flags. ok=false means the verb is finished
// and must exit with code: 0 after printing requested help to stdout, 2 after
// reporting a usage error on stderr. The flag package prints usage before it
// says which of the two happened, so its own printing is disabled here.
func parseVerbFlags(fs *flag.FlagSet, args []string) (code int, ok bool) {
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {}
	err := fs.Parse(args)
	switch {
	case err == nil:
		return 0, true
	case errors.Is(err, flag.ErrHelp):
		printVerbUsage(fs, os.Stdout)
		return 0, false
	default:
		printVerbUsage(fs, os.Stderr)
		return 2, false
	}
}

func printVerbUsage(fs *flag.FlagSet, w io.Writer) {
	fmt.Fprintf(w, "Usage of %s:\n", fs.Name())
	fs.SetOutput(w)
	fs.PrintDefaults()
}

func isHelpInvocation(args []string) bool {
	return len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help")
}

func printHelpSummary(w io.Writer) {
	fmt.Fprint(w, `amux runs coding agents in parallel, each in its own git worktree.

Usage:
  amux                   start the terminal UI
  amux agent ls          list hosted sessions and their state
  amux send              send text or keys to one hosted session
  amux wait              block until a session reports a state or exits
  amux report            report this program's status from inside a pane
  amux project ls        list registered projects
  amux project rename    rename a project and move its worktrees
  amux --skill           print the manual for agents running inside amux
  amux --version         print the version
  amux --help            print this summary

Run a verb with --help for its flags.
`)
}
