package main

// The agent-facing CLI surface (Phase B): `amux --skill` (one-read docs for
// a program hosted in an amux pane), `amux agent ls` (the live fleet with
// reported state), and `amux send` (cli_send.go). Same headless rules as
// the status verbs: no TTY, no TUI, no logging initialization, and the config
// file is only ever read (cli_options.go) — a pane script must be able to run
// all of these.

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/andyrewlee/amux/internal/tmux"
)

// skillDoc is the one-read manual for a hosted agent: everything a program
// inside an amux pane needs to drive its host and its siblings, in a
// single output. Kept factual and current with the real verbs — it is the
// contract an agent can act on without reading the repo.
//
//go:embed skill.md
var skillFS embed.FS

// HandleAgentCLI dispatches the agent-facing subcommands. It returns
// handled=false for any argv it does not own, so it composes with the
// other pre-TTY dispatchers in main.
func HandleAgentCLI(args []string) (handled bool, exitCode int) {
	if len(args) == 0 {
		return false, 0
	}
	switch args[0] {
	case "--skill":
		return true, runSkillCommand(args[1:])
	case "agent":
		return true, runAgentCommand(args[1:])
	case "send":
		return true, runSendCommand(args[1:])
	default:
		return false, 0
	}
}

// runSkillCommand prints the one-read agent docs. It takes no flags: the
// whole point is one command, one read.
func runSkillCommand(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "amux --skill takes no arguments")
		return 2
	}
	doc, err := skillFS.ReadFile("skill.md")
	if err != nil {
		fmt.Fprintf(os.Stderr, "amux: skill doc missing: %v\n", err)
		return 1
	}
	os.Stdout.Write(doc)
	return 0
}

func runAgentCommand(args []string) int {
	const usage = "usage: amux agent ls [--json] [--workspace NAME] [--project NAME] [--type TYPE]"
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	if isHelpInvocation(args) {
		fmt.Println(usage)
		return 0
	}
	if args[0] != "ls" {
		fmt.Fprintf(os.Stderr, "amux agent: unknown subcommand %q (only 'ls')\n", args[0])
		return 2
	}
	return runAgentListCommand(args[1:])
}

// agentListRow is one hosted session as `amux agent ls` reports it. The
// JSON field names are a seam for scripts (same discipline as the tmux tag
// keys: change them only with docs and release notes).
type agentListRow struct {
	Workspace   string `json:"workspace"`
	WorkspaceID string `json:"workspace_id"`
	Project     string `json:"project,omitempty"`
	Type        string `json:"type"`
	Assistant   string `json:"assistant,omitempty"`
	Session     string `json:"session"`
	State       string `json:"state,omitempty"`
	StateSource string `json:"state_source,omitempty"`
	// paneDead records the consumer-side liveness annotation from the
	// report read: the pane's process has exited, so nothing can read
	// input. Deliberately unexported and off the JSON seam — it is a
	// routing fact for `amux send`, not fleet telemetry.
	paneDead bool
}

// runAgentListCommand implements `amux agent ls`: every amux-hosted session
// on the server (agent tabs and run sessions alike) with the strongest
// state signal available — a Program Status Protocol report first, the
// activity scan's published @amux_agent_state second, unknown last. This
// is read-only telemetry; nothing here mutates session or workspace state.
func runAgentListCommand(args []string) int {
	fs := flag.NewFlagSet("amux agent ls", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print one JSON object per session")
	var sel sessionSelector
	fs.StringVar(&sel.workspace, "workspace", "", "only sessions of this workspace name")
	fs.StringVar(&sel.project, "project", "", "only sessions of this project name")
	fs.StringVar(&sel.typ, "type", "", "only sessions of this type (e.g. agent, run)")
	if code, ok := parseVerbFlags(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "amux agent ls: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	var rows []agentListRow
	opts, err := cliTmuxOptions()
	if err == nil {
		rows, err = hostedAgentRows(opts)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "amux agent ls: %v\n", err)
		if *asJSON {
			code := "error"
			if tmux.IsUnavailableError(err) {
				code = "unavailable"
			}
			printJSONErrorEnvelope(code, err.Error())
		}
		if tmux.IsUnavailableError(err) {
			return 4
		}
		return 1
	}
	rows = sel.filter(rows)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		for _, row := range rows {
			if err := enc.Encode(row); err != nil {
				fmt.Fprintf(os.Stderr, "amux agent ls: %v\n", err)
				return 1
			}
		}
		return 0
	}
	w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(w, "WORKSPACE\tTYPE\tSTATE\tSESSION")
	for _, row := range rows {
		state := row.State
		if state == "" {
			state = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", row.Workspace, row.Type, state, row.Session)
	}
	w.Flush()
	return 0
}

// printJSONErrorEnvelope writes the machine error envelope to stderr for
// the --json mode of the agent verbs: {"error":{"code":…,"message":…}}.
// The code pairs with the process exit code (unavailable=4, error=1) so
// a script branches on the exit code and never parses the message.
func printJSONErrorEnvelope(code, message string) {
	payload := struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}{}
	payload.Error.Code = code
	payload.Error.Message = message
	_ = json.NewEncoder(os.Stderr).Encode(payload)
}

// hostedRowTags are the session tags hostedRow reads, plus the scan state
// hostedAgentRows layers on top.
var hostedRowTags = []string{
	"@amux_workspace", "@amux_workspace_name", "@amux_project", "@amux_type",
	"@amux_assistant", tmux.TagAgentState,
}

// hostedRow builds the identity half of a row from a session's tags — the one
// place that decides whether a session is amux-hosted and what its workspace
// is called. ok=false means the session is not amux's.
func hostedRow(session tmux.SessionTagValues) (row agentListRow, ok bool) {
	row = agentListRow{
		Workspace:   session.Tags["@amux_workspace_name"],
		WorkspaceID: session.Tags["@amux_workspace"],
		Project:     session.Tags["@amux_project"],
		Type:        session.Tags["@amux_type"],
		Assistant:   session.Tags["@amux_assistant"],
		Session:     session.Name,
	}
	if row.Workspace == "" {
		row.Workspace = row.WorkspaceID
	}
	return row, row.WorkspaceID != "" || row.Type != ""
}

// hostedAgentRows reads every amux-hosted session (tagged @amux_workspace
// or @amux_type) and resolves its state, deterministically ordered. Pane
// liveness is authoritative: row.paneDead is set when the batched
// liveness scan says the session's process has exited (report options
// only exist for panes that spoke the protocol — a dead pane that never
// reported must still refuse input), or when a stored report is annotated
// dead; a failed liveness scan degrades to the report-annotated flag
// rather than failing the whole read.
func hostedAgentRows(opts tmux.Options) ([]agentListRow, error) {
	sessions, err := tmux.SessionsWithTags(nil, hostedRowTags, opts)
	if err != nil {
		return nil, err
	}
	reports, reportsErr := tmux.PaneReports(opts)
	if reportsErr != nil && !tmux.IsUnavailableError(reportsErr) {
		return nil, reportsErr
	}
	states, statesErr := tmux.AllSessionStates(opts)
	rows := make([]agentListRow, 0, len(sessions))
	for _, session := range sessions {
		row, hosted := hostedRow(session)
		if !hosted {
			continue
		}
		// Strongest signal first: a protocol report (honoring the
		// process-exit lifetime — a dead pane's transient working/blocked
		// report is void), then the scan's published heuristic state.
		if r, ok := reports[session.Name]; ok {
			if r.PaneDead {
				row.paneDead = true
			}
			if r.SurvivesProcessExit() {
				row.State, row.StateSource = r.State, "reported"
			}
		}
		if row.State == "" {
			if tagged := strings.TrimSpace(session.Tags[tmux.TagAgentState]); tagged != "" {
				row.State, row.StateSource = tagged, "scan"
			}
		}
		if statesErr == nil {
			if st, ok := states[session.Name]; ok && st.Exists && !st.HasLivePane {
				row.paneDead = true
			}
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Workspace != rows[j].Workspace {
			return rows[i].Workspace < rows[j].Workspace
		}
		return rows[i].Session < rows[j].Session
	})
	return rows, nil
}
