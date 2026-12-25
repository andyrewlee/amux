package app

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/andyrewlee/amux/internal/process"
	"github.com/andyrewlee/amux/internal/ui/common"
)

// Bounds on repo-controlled text in the trust dialog. Whatever they cut is
// always announced: the user is approving the whole text, not the shown part.
const (
	trustMaxCommandRunes = 400
	trustMaxKeyRunes     = 80
	trustMaxRefRunes     = 120
	// trustMaxListRunes bounds a joined list of names (env keys, scripts).
	trustMaxListRunes = 160
	// trustMaxRowRunes keeps a row under the dialog's own per-line rune cap,
	// which cuts silently. A row that fits by width can still reach it when
	// the text is full of zero-width runes.
	trustMaxRowRunes = 200
)

// trustEntry is one reviewable item of the manifest.
type trustEntry struct {
	text  string
	isEnv bool
}

// trustReviewManifest renders what a repo-scripts approval actually covers —
// the approved commands (labeled, made visible, wrapped) and the repo env key
// NAMES (never values: repo env may carry secrets, and a name like PATH or
// LD_PRELOAD is itself the warning signal). Entries that would push the
// approval buttons off the screen are replaced by a count and the file to
// review. Returns "" when the config is absent/empty so the dialog keeps its
// one-line form.
func (a *App) trustReviewManifest(repo string) string {
	if a.workspaceService == nil || repo == "" {
		return ""
	}
	config, err := a.workspaceService.ScriptConfig(repo)
	if err != nil || config == nil {
		return ""
	}
	entries := trustEntries(config)
	if len(entries) == 0 {
		return ""
	}

	warning := scriptIndirectionWarning(a.repoScriptCommandsForTrust(repo), repo)
	width := common.DialogTextWidth(a.trustDialogProbe("", warning))
	if a.width > 0 {
		// The dialog has a minimum width; on a narrower screen its right edge
		// is off screen, so wrap to what is visible past the left frame.
		width = max(10, min(width, a.width-3))
	}
	shown := len(entries)
	if a.height > 0 {
		shown = min(shown, a.height) // each entry takes at least one row
	}
	for ; shown > 0; shown-- {
		manifest := trustManifestText(entries, shown, width)
		if a.height <= 0 || lipgloss.Height(a.trustDialogProbe(manifest, warning)) <= a.height {
			return manifest
		}
	}
	return trustManifestText(entries, 0, width)
}

// trustDialogProbe renders the trust dialog as it would open with manifest, so
// the manifest is fitted to the dialog's measured size instead of a guess at
// its chrome. The prompt mirrors handleShowTrustScriptsDialog.
func (a *App) trustDialogProbe(manifest, warning string) string {
	name := ""
	if a.dlg.workspace != nil {
		name = a.dlg.workspace.Name
	}
	message := fmt.Sprintf("Trust .amux/workspaces.json scripts for '%s' and run setup now?", name)
	probe := common.NewConfirmDialog(DialogTrustScripts, "Trust Project Scripts", message+"\n\n"+manifest)
	if warning != "" {
		probe.SetWarning(warning)
	}
	probe.SetSize(a.width, a.height)
	probe.SetShowKeymapHints(a.config != nil && a.config.UI.ShowKeymapHints)
	probe.Show()
	return probe.View()
}

// trustEntries lists the manifest's items in review order.
func trustEntries(config *process.WorkspaceConfig) []trustEntry {
	var entries []trustEntry
	add := func(label, cmd string) {
		if cmd != "" {
			entries = append(entries, trustEntry{text: label + ": " + trustText(cmd, trustMaxCommandRunes)})
		}
	}
	for _, cmd := range config.SetupWorkspace {
		add("setup", cmd)
	}
	add("run", config.RunScript)
	add("archive", config.ArchiveScript)
	add("on-done", config.OnDoneScript)

	if len(config.Env) > 0 {
		keys := make([]string, 0, len(config.Env))
		for k := range config.Env {
			keys = append(keys, k)
		}
		// Key names are attacker-controlled JSON object keys — trustList
		// makes them visible like the commands so ESC/newline bytes cannot
		// fabricate dialog lines or conceal the real manifest. Sort on the raw
		// keys: order is deterministic either way.
		sort.Strings(keys)
		entries = append(entries, trustEntry{text: "env: " + trustList(keys, trustMaxKeyRunes), isEnv: true})
	}
	return entries
}

// trustManifestText lays out the first shown entries plus, when any are left
// out, a row saying how many and where to read them.
func trustManifestText(entries []trustEntry, shown, width int) string {
	var rows []string
	for _, entry := range entries[:shown] {
		rows = append(rows, trustRows(entry.text, width)...)
	}
	if hidden := entries[shown:]; len(hidden) > 0 {
		commands, what := len(hidden), "env keys not shown"
		if hidden[len(hidden)-1].isEnv {
			commands--
		}
		if commands > 0 {
			what = fmt.Sprintf("+%d more commands", commands)
			if commands < len(hidden) {
				what += " and env keys"
			}
		}
		rows = append(rows, trustRows(what+": review .amux/workspaces.json", width)...)
	}
	return strings.Join(rows, "\n")
}

// trustRows breaks an entry into rows the dialog neither re-wraps nor cuts,
// with continuation rows indented past the label. The break is by cell, not by
// word: word wrap swallows spaces, and the text must show exactly as it is.
func trustRows(text string, width int) []string {
	const indent, continuation = "  ", "    "
	var rows []string
	for _, seg := range strings.Split(ansi.Hardwrap(text, max(1, width-len(continuation)), true), "\n") {
		runes := []rune(seg)
		for first := true; first || len(runes) > 0; first = false {
			n := min(len(runes), trustMaxRowRunes)
			prefix := continuation
			if len(rows) == 0 {
				prefix = indent
			}
			rows = append(rows, prefix+string(runes[:n]))
			runes = runes[n:]
		}
	}
	return rows
}

// trustText makes s safe to draw and cuts it to maxRunes, saying how much was
// cut. Invisible runes are shown, not dropped: the shell will still see them.
func trustText(s string, maxRunes int) string {
	runes := []rune(common.RevealInvisible(s))
	if len(runes) <= maxRunes {
		return string(runes)
	}
	return fmt.Sprintf("%s... (+%d more characters)", string(runes[:maxRunes]), len(runes)-maxRunes)
}

// trustList joins names up to trustMaxListRunes, saying how many were left out.
// The first name always shows.
func trustList(names []string, maxNameRunes int) string {
	var b strings.Builder
	used := 0
	for i, name := range names {
		name = trustText(name, maxNameRunes)
		n := utf8.RuneCountInString(name)
		if i > 0 {
			if used+n > trustMaxListRunes {
				fmt.Fprintf(&b, " (+%d more)", len(names)-i)
				break
			}
			b.WriteString(", ")
			n += 2
		}
		b.WriteString(name)
		used += n
	}
	return b.String()
}

// repoScriptCommandsForTrust returns the repo-supplied commands from repo's
// .amux/workspaces.json (setup-workspace/run/archive/on-done — the same
// commands the trust gate hashes), best-effort and read-only, for the trust
// dialog's indirection warning. It never gates: a nil service, empty repo, or
// load error simply yields no commands (and therefore no warning). It does not
// hash and so cannot disagree with what the gate hashed.
func (a *App) repoScriptCommandsForTrust(repo string) []string {
	if a.workspaceService == nil || repo == "" {
		return nil
	}
	config, err := a.workspaceService.ScriptConfig(repo)
	if err != nil || config == nil {
		return nil
	}
	commands := append([]string(nil), config.SetupWorkspace...)
	if config.RunScript != "" {
		commands = append(commands, config.RunScript)
	}
	if config.ArchiveScript != "" {
		commands = append(commands, config.ArchiveScript)
	}
	if config.OnDoneScript != "" {
		commands = append(commands, config.OnDoneScript)
	}
	return commands
}

// scriptIndirectionWarning builds the trust dialog's advisory text about
// commands that reach into in-repo files the manifest hash cannot pin. It runs
// the shipped, already-tested detector (process.ReferencesInRepoFiles /
// CommandIsUnresolvable) over the repo-supplied commands and reports what it
// found. It returns "" only when the detector found neither a referenced file
// nor an unresolvable construct — which is explicitly NOT a guarantee the
// commands run no repo code (the detector's contract), so the empty case renders
// nothing rather than any reassurance. It never authorizes or blocks anything.
func scriptIndirectionWarning(commands []string, repoRoot string) string {
	var refs []string
	seen := make(map[string]struct{})
	unresolvable := false
	for _, cmd := range commands {
		if process.CommandIsUnresolvable(cmd) {
			unresolvable = true
		}
		for _, ref := range process.ReferencesInRepoFiles(cmd, repoRoot) {
			if _, dup := seen[ref]; dup {
				continue
			}
			seen[ref] = struct{}{}
			refs = append(refs, ref)
		}
	}

	var lines []string
	if len(refs) > 0 {
		lines = append(lines, "Runs in-repo scripts amux can't re-verify after approval: "+trustList(refs, trustMaxRefRunes))
	}
	if unresolvable {
		lines = append(lines, "One or more commands use variables/globs — amux can't list every file they run.")
	}
	return strings.Join(lines, "\n")
}
