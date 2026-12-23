package app

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/andyrewlee/amux/internal/app/workspacesvc"
	"github.com/andyrewlee/amux/internal/process"
)

// renderWorkspaceStatus lays the snapshot out as grouped plain text for the
// scrollable OutputDialog — read-only, additive sections only.
func renderWorkspaceStatus(st workspaceStatus) string {
	var b statusText
	b.identity(st)
	b.runtime(st)
	b.scripts(st)
	b.env(st)
	b.cleanup(st)
	return b.String()
}

// statusText accumulates the status dialog's sections.
type statusText struct{ strings.Builder }

func (b *statusText) kv(k, v string) {
	fmt.Fprintf(b, "%-12s %s\n", k+":", v)
}

func (b *statusText) identity(st workspaceStatus) {
	b.WriteString("identity\n")
	b.kv("branch", orDash(st.branch))
	b.kv("path", orDash(st.root))
	if st.project != "" {
		b.kv("project", st.project)
	}
	state := "active"
	switch {
	case st.shelved:
		state = "shelved"
	case st.archived:
		state = "archived " + st.archivedAt
	}
	b.kv("state", state)
	b.kv("open tabs", strconv.Itoa(st.tabsOpen))
}

func (b *statusText) runtime(st workspaceStatus) {
	b.WriteString("\nruntime\n")
	if st.portAllocated {
		b.kv("port range", fmt.Sprintf("%d-%d", st.portBase, st.portEnd))
	} else {
		b.kv("port range", "none allocated")
	}
	switch {
	case st.runAlive:
		b.kv("run script", "running")
	case st.runLastExit >= 0:
		b.kv("run script", fmt.Sprintf("stopped (last exit %d)", st.runLastExit))
	default:
		b.kv("run script", "not running")
	}
	if len(st.lifecycleOutputs) > 0 {
		types := make([]string, len(st.lifecycleOutputs))
		for i, t := range st.lifecycleOutputs {
			types[i] = string(t)
		}
		b.kv("recorded", strings.Join(types, ", ")+" — press O")
	}
}

func (b *statusText) scripts(st workspaceStatus) {
	b.WriteString("\nscripts\n")
	for _, stType := range []process.ScriptType{
		process.ScriptSetup, process.ScriptRun, process.ScriptArchive, process.ScriptOnDone,
	} {
		src, ok := st.scriptSources[stType]
		if !ok {
			src = "—"
		}
		b.kv(string(stType), src)
	}
	trust := "no repo config"
	if st.repoConfig {
		if st.repoTrusted {
			trust = "trusted — press U to revoke"
		} else {
			trust = "NOT trusted — repo scripts gated"
		}
	}
	b.kv("repo trust", trust)
}

func (b *statusText) env(st workspaceStatus) {
	b.WriteString("\nenv keys\n")
	if len(st.envKeys) == 0 {
		b.WriteString("  (none)\n")
	}
	for _, k := range st.envKeys {
		fmt.Fprintf(b, "  %-28s %s\n", k, st.envKeySource[k])
	}
}

func (b *statusText) cleanup(st workspaceStatus) {
	// The cleanup section renders only when a delete tombstone exists, the
	// probe couldn't read identity, or orphaned port reservations were
	// counted — the tombstone is a boolean and the reservation count is
	// read-only, so the text states honest facts rather than fabricating a
	// stage or offering a release action.
	if st.cleanup != workspacesvc.WorkspaceCleanupNone || st.reclaimablePorts > 0 {
		b.WriteString("\ncleanup\n")
		switch st.cleanup {
		case workspacesvc.WorkspaceCleanupInterrupted:
			b.kv("state", "interrupted — worktree still present; workspace remains usable")
			b.kv("detail", `warn-level "workspace delete" log`)
		case workspacesvc.WorkspaceCleanupPending:
			b.kv("state", "pending — worktree already removed; retry automatic on next load")
			b.kv("detail", `warn-level "startup recovery" log`)
		case workspacesvc.WorkspaceCleanupUnknown:
			b.kv("state", "unknown — could not read recovery state")
		}
		if st.reclaimablePorts > 0 {
			b.kv("port reservations", fmt.Sprintf("%d held by deleted workspaces — press R to release", st.reclaimablePorts))
		}
	}
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
