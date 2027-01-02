package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/andyrewlee/amux/internal/data"
)

// DataDirEnvVar selects the directory for per-user state, including config.json.
const DataDirEnvVar = "AMUX_DATA_DIR"

// WorkspacesRootEnvVar overrides the worktree root under the data directory.
// There is no config-file key for workspaces_root. At startup
// amux re-exports the resolved root under the same name so leaf packages
// (e.g. internal/git) receive the effective value through the environment.
const WorkspacesRootEnvVar = "AMUX_WORKSPACES_ROOT"

// Paths holds the application's per-user paths.
type Paths struct {
	Home           string // Data directory, default ~/.amux
	WorkspacesRoot string
	RegistryPath   string
	MetadataRoot   string
	ConfigPath     string
}

// DataDir resolves the data directory before logging or config loading.
// Relative paths would give the TUI and commands run from a workspace
// different config files and project registries.
func DataDir() (string, error) {
	raw := strings.TrimSpace(os.Getenv(DataDirEnvVar))
	if raw == "" {
		return ExpandHomePath("~/.amux")
	}
	dir, err := ExpandHomePath(raw)
	if err != nil {
		return "", fmt.Errorf("%s: %w", DataDirEnvVar, err)
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%s must be an absolute path or start with ~/", DataDirEnvVar)
	}
	// A linked parent must work even on first launch. The lock files use
	// os.Root, which refuses to traverse absolute symlinks.
	dir = data.ResolveExistingAncestor(dir)
	// EnsureDirectories makes the entire directory private.
	home, _ := os.UserHomeDir()
	if filepath.Dir(dir) == dir || dir == data.NormalizePath(home) {
		return "", fmt.Errorf("%s must name a dedicated directory", DataDirEnvVar)
	}
	return dir, nil
}

// DefaultPaths derives all per-user paths from the data directory.
func DefaultPaths() (*Paths, error) {
	amuxHome, err := DataDir()
	if err != nil {
		return nil, err
	}

	workspacesRoot := filepath.Join(amuxHome, "workspaces")
	if override := strings.TrimSpace(os.Getenv(WorkspacesRootEnvVar)); override != "" {
		workspacesRoot = override
	}

	return &Paths{
		Home:           amuxHome,
		WorkspacesRoot: workspacesRoot,
		RegistryPath:   filepath.Join(amuxHome, "projects.json"),
		MetadataRoot:   filepath.Join(amuxHome, "workspaces-metadata"),
		ConfigPath:     filepath.Join(amuxHome, "config.json"),
	}, nil
}

// TranscriptsDir is the default destination for both saving and browsing transcripts.
func (p *Paths) TranscriptsDir() string {
	return filepath.Join(p.Home, "transcripts")
}

// EnsureDirectories creates all required directories if they don't exist.
// MkdirAll applies the requested mode only to directories it creates, so the
// amux-owned ones are chmodded on every call — a pre-existing permissive
// ~/.amux gets tightened rather than left as-is.
func (p *Paths) EnsureDirectories() error {
	dirs := []string{
		p.Home,
		p.WorkspacesRoot,
		p.MetadataRoot,
	}

	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}

	// WorkspacesRoot qualifies for the tighten only while it lives under
	// Home: AMUX_WORKSPACES_ROOT can relocate it to a path the user owns for
	// other purposes, and silently chmodding that would surprise them.
	owned := []string{p.Home, p.MetadataRoot}
	if strings.HasPrefix(p.WorkspacesRoot, p.Home+string(os.PathSeparator)) {
		owned = append(owned, p.WorkspacesRoot)
	}
	for _, dir := range owned {
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}

	return nil
}

// ExpandHomePath expands a leading "~" (or "~/" / "~\") to the user's home
// directory. Other prefixes pass through unchanged — "~other" user lookups are
// deliberately not supported. This is the single home-expansion helper; the
// filepicker/validation/workspacesvc sites predate it and are converged
// separately.
func ExpandHomePath(path string) (string, error) {
	if !strings.HasPrefix(path, "~") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch {
	case path == "~":
		return home, nil
	case strings.HasPrefix(path, "~/") || strings.HasPrefix(path, "~\\"):
		return filepath.Join(home, path[2:]), nil
	}
	return path, nil
}
