package git

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestParseStatusPorcelainRenamesInEitherColumn uses byte-exact `status
// --porcelain=v1 -z` output. Each fixture ends with an ordinary entry, so an
// old path left unread or one entry too many swallowed shows up as well.
func TestParseStatusPorcelainRenamesInEitherColumn(t *testing.T) {
	t.Parallel()
	tail := Change{Path: "tail.txt", Kind: ChangeUntracked}
	tests := []struct {
		name         string
		input        string
		wantStaged   []Change
		wantUnstaged []Change
	}{
		{
			name:         "work tree rename",
			input:        " R new.txt\x00old.txt\x00?? tail.txt\x00",
			wantStaged:   []Change{},
			wantUnstaged: []Change{{Path: "new.txt", OldPath: "old.txt", Kind: ChangeRenamed}},
		},
		{
			name:         "work tree copy",
			input:        " C copy.txt\x00src.txt\x00?? tail.txt\x00",
			wantStaged:   []Change{},
			wantUnstaged: []Change{{Path: "copy.txt", OldPath: "src.txt", Kind: ChangeCopied}},
		},
		{
			name:         "staged rename modified since",
			input:        "RM new.txt\x00old.txt\x00?? tail.txt\x00",
			wantStaged:   []Change{{Path: "new.txt", OldPath: "old.txt", Kind: ChangeRenamed, Staged: true}},
			wantUnstaged: []Change{{Path: "new.txt", Kind: ChangeModified}},
		},
		{
			name:         "old path that looks like an entry",
			input:        " R new.txt\x00?? old.txt\x00?? tail.txt\x00",
			wantStaged:   []Change{},
			wantUnstaged: []Change{{Path: "new.txt", OldPath: "?? old.txt", Kind: ChangeRenamed}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseStatusPorcelain([]byte(tt.input))
			if !reflect.DeepEqual(got.Staged, tt.wantStaged) {
				t.Errorf("Staged = %+v, want %+v", got.Staged, tt.wantStaged)
			}
			if !reflect.DeepEqual(got.Unstaged, tt.wantUnstaged) {
				t.Errorf("Unstaged = %+v, want %+v", got.Unstaged, tt.wantUnstaged)
			}
			if want := []Change{tail}; !reflect.DeepEqual(got.Untracked, want) {
				t.Errorf("Untracked = %+v, want %+v", got.Untracked, want)
			}
			if got.GetDirtyCount() != 2 {
				t.Errorf("GetDirtyCount() = %d, want 2", got.GetDirtyCount())
			}
		})
	}
}

// TestGetStatusFastIntentToAddRename produces a work tree rename with real git:
// moving a tracked file and marking the new path with `git add -N`.
func TestGetStatusFastIntentToAddRename(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	root := initRepo(t)
	commitFile(t, root, "old.txt", "one\ntwo\nthree\n", "add old")
	if err := os.Rename(filepath.Join(root, "old.txt"), filepath.Join(root, "new.txt")); err != nil {
		t.Fatalf("rename: %v", err)
	}
	runGit(t, root, "add", "-N", "new.txt")

	got, err := GetStatusFast(root)
	if err != nil {
		t.Fatalf("GetStatusFast: %v", err)
	}
	want := []Change{{Path: "new.txt", OldPath: "old.txt", Kind: ChangeRenamed}}
	if !reflect.DeepEqual(got.Unstaged, want) || len(got.Staged) != 0 || len(got.Untracked) != 0 {
		t.Fatalf("status = %+v, want only %+v unstaged", got, want)
	}
	if got.GetDirtyCount() != 1 {
		t.Fatalf("GetDirtyCount() = %d, want 1", got.GetDirtyCount())
	}
}
