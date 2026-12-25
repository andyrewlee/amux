package data

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/logging"
)

// populateManagedRoot gives a managed root one unrelated project directory. The
// missing-root rule trusts an absent workspace only under a root that holds
// something; an empty one looks like an unmounted volume.
func populateManagedRoot(t *testing.T, managedRoot string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(managedRoot, "another-project"), 0o700); err != nil {
		t.Fatal(err)
	}
}

// TestPruneStaleKeepsRecordsWhenManagedRootIsNotMounted: with the workspaces
// volume gone every root is missing at once, and startup has recreated the
// managed root as an empty directory. No record may be reaped on that evidence,
// no session may be killed, and the sweep says so once, not once per record.
func TestPruneStaleKeepsRecordsWhenManagedRootIsNotMounted(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, managedRoot string)
		want  int
	}{
		{"missing", func(*testing.T, string) {}, 0},
		{"empty", func(t *testing.T, managedRoot string) {
			if err := os.MkdirAll(managedRoot, 0o700); err != nil {
				t.Fatal(err)
			}
		}, 0},
		{"unreadable", func(t *testing.T, managedRoot string) {
			// Searchable but not listable: a missing child still reads as
			// missing, so only the listing failure can hold the rule back.
			if err := os.MkdirAll(managedRoot, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(managedRoot, 0o300); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(managedRoot, 0o700) })
			if _, err := os.ReadDir(managedRoot); err == nil {
				t.Skip("permission bits do not stop this user from listing")
			}
		}, 0},
		{"populated", populateManagedRoot, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logDir := t.TempDir()
			if err := logging.Initialize(logDir, logging.LevelWarn); err != nil {
				t.Fatalf("logging init: %v", err)
			}
			defer logging.Close()

			root := t.TempDir()
			repo := filepath.Join(root, "repo")
			if err := os.MkdirAll(repo, 0o700); err != nil {
				t.Fatal(err)
			}
			managedRoot := filepath.Join(root, "workspaces")
			store := NewWorkspaceStore(filepath.Join(root, "metadata"))
			for _, name := range []string{"one", "two"} {
				ws := NewWorkspace(name, name, "main", repo, filepath.Join(managedRoot, "repo", name))
				if err := store.Save(ws); err != nil {
					t.Fatal(err)
				}
			}
			tc.setup(t, managedRoot)

			cleanups := 0
			result, err := store.PruneStale(WorkspacePruneOptions{
				RegisteredRepos:   []string{repo},
				ManagedRoot:       managedRoot,
				Now:               time.Now().Add(2 * time.Hour),
				OrphanGracePeriod: time.Hour,
				BeforeWorkspaceMetadataRemove: func(WorkspacePruneCleanup) error {
					cleanups++
					return nil
				},
			})
			if err != nil {
				t.Fatalf("PruneStale: %v", err)
			}
			if result.MissingRootRemoved != tc.want || cleanups != tc.want {
				t.Fatalf("removed=%d cleanups=%d, want %d", result.MissingRootRemoved, cleanups, tc.want)
			}

			logging.Close()
			wantWarns := 1
			if tc.want > 0 {
				wantWarns = 0
			}
			if got := countWarnings(t, logDir, "may not be mounted"); got != wantWarns {
				t.Fatalf("not-mounted warnings = %d, want %d", got, wantWarns)
			}
		})
	}
}

func countWarnings(t *testing.T, logDir, needle string) int {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(logDir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		count += strings.Count(string(raw), needle)
	}
	return count
}
