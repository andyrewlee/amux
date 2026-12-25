package main

// The Program Status Protocol CLI surface: `amux report` (programs self-
// report from inside a pane), `amux wait` (agents and scripts block on a
// reported state), and the hidden `--internal-status-tap` helper that the
// pipe-pane install runs per hosted pane to harvest OSC 7501 sequences from
// the raw stream. Everything here runs without a TTY and must never
// initialize the TUI or logging — a pane has no terminal on stdin, exactly
// like the panelaunch helper. The config file is only read, and only to find
// the tmux server (cli_options.go).

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/andyrewlee/amux/internal/agentstatus"
	"github.com/andyrewlee/amux/internal/tmux"
)

const statusTapFlag = tmux.StatusTapInvocation

// HandleStatusCLI dispatches the status subcommands. It returns handled=false
// for any argv it does not own; a reserved tap invocation with malformed
// arguments is a handled failure (exit 2), so a stray helper argv can never
// fall through into TUI startup.
func HandleStatusCLI(args []string) (handled bool, exitCode int) {
	if len(args) == 0 {
		return false, 0
	}
	if args[0] == statusTapFlag {
		return tmux.HandleStatusTapInvocation(args, os.Stdin)
	}
	switch args[0] {
	case "report":
		return true, runReportCommand(args[1:])
	case "wait":
		return true, runWaitCommand(args[1:])
	default:
		return false, 0
	}
}

// runReportCommand implements `amux report`: print one OSC 7501 Program
// Status Protocol sequence on stdout. The pane's output stream IS the
// protocol's transport — amux installs a pipe-pane tap on every hosted
// pane that captures the sequence — so reporting needs no socket, no
// target flags, and works identically when the terminal itself grows
// protocol support. Well-behaved terminals ignore unknown OSCs, so the
// print is harmless everywhere else.
func runReportCommand(args []string) int {
	fs := flag.NewFlagSet("amux report", flag.ContinueOnError)
	state := fs.String("state", "", "state to report (idle, working, done, blocked, error)")
	kind := fs.String("kind", "", "with blocked: permission, question, or auth")
	app := fs.String("app", "", "reporter identity (e.g. claude-code, run-script)")
	message := fs.String("message", "", "one-line context, e.g. what decision is needed")
	progress := fs.Int("progress", -1, "with working/blocked: 0-100, or -1 for none")
	clearFlag := fs.Bool("clear", false, "remove every reported status for this program")
	if code, ok := parseVerbFlags(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "amux report: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *clearFlag {
		*state = agentstatus.StateClear
	}
	if *state == "" {
		fmt.Fprintln(os.Stderr, "amux report: --state is required (or pass --clear)")
		return 2
	}
	report := agentstatus.Report{
		State:    *state,
		Kind:     *kind,
		App:      *app,
		Message:  *message,
		Progress: *progress,
	}
	// Validate exactly like a spec consumer would: encode, parse, and
	// require the same report back. One comparison catches everything —
	// unknown state, malformed id, message cap or control runes, and the
	// flags whose values consumers treat as absent (kind/app grammar,
	// progress range) — so the CLI never emits a sequence that would be
	// silently dropped or half-read downstream. It also guarantees no
	// flag value can terminate the OSC early: control bytes fall outside
	// the value grammar, so the re-parse drops the pair and the round
	// trip diverges.
	parsed, ok := agentstatus.ParsePayload(report.EncodePayload())
	if !ok || parsed != report {
		fmt.Fprintf(os.Stderr, "amux report: invalid report (check --state/--kind/--app/--progress/--message values)\n")
		return 2
	}
	fmt.Printf("\x1b]7501;%s\x07", report.EncodePayload())
	return 0
}

func printReportMatch(m waitMatch) {
	parts := appendReportParts([]string{"session=" + m.Session}, m.Report)
	fmt.Println(strings.Join(parts, " "))
}

func appendReportParts(parts []string, r agentstatus.Report) []string {
	parts = append(parts, "state="+r.State)
	if r.Kind != "" {
		parts = append(parts, "kind="+r.Kind)
	}
	if r.App != "" {
		parts = append(parts, "app="+r.App)
	}
	if r.Message != "" {
		parts = append(parts, "message="+r.Message)
	}
	return parts
}
