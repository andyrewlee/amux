package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// repoConfig is what a repository's own config defines that could make git run
// a command. It is the one enumeration behind both the read-path overrides
// (filter_neutralize.go) and the mutation gate (filter_drivers.go), so the two
// cannot disagree about which drivers exist.
type repoConfig struct {
	filters map[string]struct{} // <name> of every filter.<name>.<driver key>
	hooks   map[string]struct{} // <name> of every hook.<name>.*

	// files are the inputs a cached answer depends on: every repo-scoped file
	// that set something, and every include target whether or not it exists or
	// sets anything yet — it can gain a driver later.
	files []string
	// volatile means the answer can also change without any of files changing,
	// so it must not be cached.
	volatile bool
}

// configEntry is one record of `config --list -z --show-scope --show-origin`.
type configEntry struct {
	scope string // local, worktree, global, system or command
	file  string // absolute path of the defining file; "" when not a file
	key   string // section and variable lowercased by git, subsection verbatim
	value string
}

// readRepoConfig enumerates dir's repo-scoped config: .git/config, its include
// chain, and config.worktree. Entries from the user's own system and global
// config are dropped — a `git lfs install` there is legitimate.
//
// Git resolves everything and labels each entry with its scope; amux only
// filters by that label. Asking for one scope at a time is not equivalent:
// `--worktree` reads config.worktree alone, and an includeIf
// "hasconfig:remote.*.url:" in .git/config can match a remote defined in
// another scope, which `--local` never sees. The list is matched here rather
// than with --get-regexp because the C library's regex refuses to match names
// that are not valid text in the current locale, and git runs those drivers
// like any other.
func readRepoConfig(ctx context.Context, dir string) (repoConfig, error) {
	entries, err := listConfig(ctx, dir)
	if err != nil {
		return repoConfig{}, err
	}

	rc := repoConfig{filters: make(map[string]struct{}), hooks: make(map[string]struct{})}
	for _, e := range entries {
		if e.scope != "local" && e.scope != "worktree" {
			continue
		}
		if e.file != "" {
			rc.files = append(rc.files, e.file)
		}
		section, name, variable, named := splitConfigKey(e.key)
		switch {
		case (section == "include" || section == "includeif") && variable == "path":
			if target, ok := includeTarget(e); ok {
				rc.files = append(rc.files, target)
			} else {
				rc.volatile = true
			}
			// A gitdir condition is fixed for a given repo. The others turn on
			// the checked-out branch or on remotes in any scope, including the
			// user's global config, which files does not list.
			if section == "includeif" && !strings.HasPrefix(name, "gitdir:") && !strings.HasPrefix(name, "gitdir/i:") {
				rc.volatile = true
			}
		case !named:
		case section == "filter" && isFilterDriverKey(variable):
			rc.filters[name] = struct{}{}
		case section == "hook":
			// Any key counts: the repo may supply only the command or only the
			// event of a hook whose other half is in the user's config.
			rc.hooks[name] = struct{}{}
		}
	}
	return rc, nil
}

// listConfig returns every config entry in effect for dir, from all scopes and
// with includes resolved.
func listConfig(ctx context.Context, dir string) ([]configEntry, error) {
	if err := checkRepoConfigReadable(ctx, dir); err != nil {
		return nil, err
	}
	raw, err := RunGitRawCtx(ctx, dir, "config", "--includes", "--list", "-z", "--show-scope", "--show-origin")
	if err != nil {
		return nil, err
	}
	return parseConfigList(dir, raw)
}

// checkRepoConfigReadable fails unless git accepts dir as a repository. The
// unscoped list needs this in front of it: when git rejects the repository (it
// is hollow, or owned by someone else) that command still succeeds and simply
// omits the repo's entries, which must not be taken for "nothing configured".
//
// The key it reads decides whether config.worktree applies. Git parses it as a
// boolean from .git/config alone, without following includes, and so does
// this; a value that is not a boolean is an error here as it is for git.
func checkRepoConfigReadable(ctx context.Context, dir string) error {
	_, err := RunGitAllowFailureCtx(ctx, dir, "config", "--local", "--no-includes",
		"--type=bool", "--get", "extensions.worktreeConfig")
	return err
}

// parseConfigList splits the NUL-separated scope, origin and "key\nvalue"
// fields of a config listing. A key without a value has no newline.
func parseConfigList(dir string, raw []byte) ([]configEntry, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	text, terminated := strings.CutSuffix(string(raw), "\x00")
	fields := strings.Split(text, "\x00")
	if !terminated || len(fields)%3 != 0 {
		return nil, errors.New("git config --list: truncated output")
	}
	entries := make([]configEntry, 0, len(fields)/3)
	for i := 0; i < len(fields); i += 3 {
		e := configEntry{scope: fields[i]}
		if e.scope == "" || fields[i+2] == "" {
			return nil, fmt.Errorf("git config --list: malformed record %q", fields[i:i+3])
		}
		if file, ok := strings.CutPrefix(fields[i+1], "file:"); ok && file != "" {
			if !filepath.IsAbs(file) {
				file = filepath.Join(dir, file)
			}
			e.file = file
		}
		e.key, e.value, _ = strings.Cut(fields[i+2], "\n")
		entries = append(entries, e)
	}
	return entries, nil
}

// splitConfigKey splits section.<name>.variable at the outermost dots. The
// name may contain dots, and may be empty: `[filter ""]` is a driver that
// `filter=` in .gitattributes selects. ok is false for a two-part key, which
// has no name at all.
func splitConfigKey(key string) (section, name, variable string, ok bool) {
	section, rest, _ := strings.Cut(key, ".")
	i := strings.LastIndexByte(rest, '.')
	if i < 0 {
		return section, "", rest, false
	}
	return section, rest[:i], rest[i+1:], true
}

// includeTarget resolves an include's path the way git does: relative to the
// file that names it, with ~/ as $HOME. ok is false for the forms only git can
// expand (~user/, %(prefix)/).
func includeTarget(e configEntry) (path string, ok bool) {
	home := os.Getenv("HOME")
	rest, inHome := strings.CutPrefix(e.value, "~/")
	switch {
	case inHome && home != "":
		return filepath.Join(home, rest), true
	case filepath.IsAbs(e.value):
		return e.value, true
	case e.file == "" || strings.HasPrefix(e.value, "~") || strings.HasPrefix(e.value, "%(") || strings.HasPrefix(e.value, ":("):
		return "", false
	}
	return filepath.Join(filepath.Dir(e.file), e.value), true
}

// isFilterDriverKey reports whether a filter.<name>.<key> variable marks the
// driver as configured.
func isFilterDriverKey(key string) bool {
	switch key {
	case "clean", "smudge", "process", "command", "required":
		return true
	}
	return false
}
