package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andyrewlee/amux/internal/data"
)

func TestDefaultPathsDataDir(t *testing.T) {
	home := data.NormalizePath(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv(WorkspacesRootEnvVar, "")
	custom := filepath.Join(data.NormalizePath(t.TempDir()), "amux data")
	for _, tt := range []struct{ name, raw, want string }{
		{"default", "", filepath.Join(home, ".amux")},
		{"blank", "  ", filepath.Join(home, ".amux")},
		{"absolute", custom, custom},
		{"cleaned", custom + "/nested/..", custom},
		{"home relative", "~/.local/share/amux", filepath.Join(home, ".local", "share", "amux")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(DataDirEnvVar, tt.raw)
			paths, err := DefaultPaths()
			if err != nil {
				t.Fatal(err)
			}
			want := Paths{
				Home:           tt.want,
				WorkspacesRoot: filepath.Join(tt.want, "workspaces"),
				MetadataRoot:   filepath.Join(tt.want, "workspaces-metadata"),
				ConfigPath:     filepath.Join(tt.want, "config.json"),
				RegistryPath:   filepath.Join(tt.want, "projects.json"),
			}
			if *paths != want {
				t.Errorf("DefaultPaths() = %+v, want %+v", *paths, want)
			}
		})
	}
}

func TestDataDirRejectsRelativeAndSharedRoots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	alias := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{".", "relative/path", "~", home, alias, filepath.VolumeName(home) + string(os.PathSeparator)} {
		t.Setenv(DataDirEnvVar, input)
		if _, err := DefaultPaths(); err == nil || !strings.Contains(err.Error(), DataDirEnvVar) {
			t.Errorf("DefaultPaths() with %q: want an error naming %s, got %v", input, DataDirEnvVar, err)
		}
	}
}

func TestPathsEnsureDirectories(t *testing.T) {
	tmp := t.TempDir()
	paths := &Paths{
		Home:           filepath.Join(tmp, "amux"),
		WorkspacesRoot: filepath.Join(tmp, "amux", "workspaces"),
		RegistryPath:   filepath.Join(tmp, "amux", "projects.json"),
		MetadataRoot:   filepath.Join(tmp, "amux", "workspaces-metadata"),
		ConfigPath:     filepath.Join(tmp, "amux", "config.json"),
	}

	if err := paths.EnsureDirectories(); err != nil {
		t.Fatalf("EnsureDirectories() error = %v", err)
	}

	for _, dir := range []string{paths.Home, paths.WorkspacesRoot, paths.MetadataRoot} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("expected directory %s to exist: %v", dir, err)
		}
		if !info.IsDir() {
			t.Fatalf("expected %s to be a directory", dir)
		}
		if mode := info.Mode().Perm(); mode&0o077 != 0 {
			t.Fatalf("expected %s to be private, got mode %03o", dir, mode)
		}
	}
}

// TestPathsEnsureDirectoriesTightensExisting proves a pre-existing permissive
// amux dir is chmodded to 0700 — MkdirAll alone leaves it at its old mode.
func TestPathsEnsureDirectoriesTightensExisting(t *testing.T) {
	tmp := t.TempDir()
	paths := &Paths{
		Home:           filepath.Join(tmp, "amux"),
		WorkspacesRoot: filepath.Join(tmp, "amux", "workspaces"),
		RegistryPath:   filepath.Join(tmp, "amux", "projects.json"),
		MetadataRoot:   filepath.Join(tmp, "amux", "workspaces-metadata"),
		ConfigPath:     filepath.Join(tmp, "amux", "config.json"),
	}
	for _, dir := range []string{paths.Home, paths.WorkspacesRoot, paths.MetadataRoot} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("seed %s: %v", dir, err)
		}
	}

	if err := paths.EnsureDirectories(); err != nil {
		t.Fatalf("EnsureDirectories() error = %v", err)
	}
	for _, dir := range []string{paths.Home, paths.WorkspacesRoot, paths.MetadataRoot} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("Stat(%s): %v", dir, err)
		}
		if mode := info.Mode().Perm(); mode != 0o700 {
			t.Fatalf("expected %s tightened to 0700, got %03o", dir, mode)
		}
	}
}

// TestPathsEnsureDirectoriesLeavesRelocatedWorkspacesRoot proves the chmod
// does not reach a WorkspacesRoot relocated outside Home by
// AMUX_WORKSPACES_ROOT — that path may be shared or owned for other purposes.
func TestPathsEnsureDirectoriesLeavesRelocatedWorkspacesRoot(t *testing.T) {
	tmp := t.TempDir()
	outside := filepath.Join(tmp, "shared-worktrees")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatalf("seed outside root: %v", err)
	}
	paths := &Paths{
		Home:           filepath.Join(tmp, "amux"),
		WorkspacesRoot: outside,
		RegistryPath:   filepath.Join(tmp, "amux", "projects.json"),
		MetadataRoot:   filepath.Join(tmp, "amux", "workspaces-metadata"),
		ConfigPath:     filepath.Join(tmp, "amux", "config.json"),
	}

	if err := paths.EnsureDirectories(); err != nil {
		t.Fatalf("EnsureDirectories() error = %v", err)
	}
	info, err := os.Stat(outside)
	if err != nil {
		t.Fatalf("Stat(%s): %v", outside, err)
	}
	if mode := info.Mode().Perm(); mode != 0o755 {
		t.Fatalf("relocated WorkspacesRoot must keep its mode, got %03o", mode)
	}
}

func TestDefaultPathsWorkspacesRootEnvOverride(t *testing.T) {
	t.Setenv(DataDirEnvVar, filepath.Join(t.TempDir(), "amux"))
	custom := filepath.Join(t.TempDir(), "custom-workspaces")
	t.Setenv(WorkspacesRootEnvVar, custom)
	paths, err := DefaultPaths()
	if err != nil {
		t.Fatalf("DefaultPaths() error = %v", err)
	}
	if paths.WorkspacesRoot != custom {
		t.Errorf("WorkspacesRoot = %q, want env override %q", paths.WorkspacesRoot, custom)
	}

	t.Setenv(WorkspacesRootEnvVar, "   ")
	paths, err = DefaultPaths()
	if err != nil {
		t.Fatalf("DefaultPaths() error = %v", err)
	}
	if want := filepath.Join(paths.Home, "workspaces"); paths.WorkspacesRoot != want {
		t.Errorf("blank env should fall back: WorkspacesRoot = %q, want %q", paths.WorkspacesRoot, want)
	}
}
