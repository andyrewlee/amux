package workspacesvc

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/testutil"
)

// TestFinishInterruptedDelete_TombstoneAge: beside a surviving worktree an old
// marker belongs to no running delete, and left in place it would authorize
// deleting the branch the day the worktree goes missing for another reason.
// Age never weakens the finish path: with the root gone, the delete completes.
func TestFinishInterruptedDelete_TombstoneAge(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		age           time.Duration
		rootMissing   bool
		mutating      bool
		wantMarker    bool
		wantFinished  bool
		wantBranchDel int
	}{
		{name: "young", age: abandonedTombstoneAge - 5*time.Minute, wantMarker: true},
		{name: "old", age: abandonedTombstoneAge + time.Minute},
		{name: "old while this process is deleting", age: abandonedTombstoneAge + time.Minute, mutating: true, wantMarker: true},
		{name: "old with missing root", age: abandonedTombstoneAge + time.Minute, rootMissing: true, wantFinished: true, wantBranchDel: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := t.TempDir()
			store := data.NewWorkspaceStore(metadata)
			root := t.TempDir()
			if tc.rootMissing {
				root = filepath.Join(root, "gone")
			}
			ws := data.NewWorkspace("feat", "feat", "main", "/repo", root)
			if err := store.Save(ws); err != nil {
				t.Fatal(err)
			}
			if err := store.MarkDeleting(ws.ID()); err != nil {
				t.Fatal(err)
			}
			at := time.Now().Add(-tc.age)
			if err := os.Chtimes(filepath.Join(metadata, string(ws.ID()), ".deleting"), at, at); err != nil {
				t.Fatal(err)
			}

			branchDeletes := 0
			svc := New(nil, store, nil, "")
			svc.gitOps = &testutil.FakeGitOps{DeleteBranchFunc: func(string, string) error {
				branchDeletes++
				return nil
			}}
			svc.mutationInFlight = func(*data.Workspace) bool { return tc.mutating }

			if got := svc.finishInterruptedDelete(ws); got != tc.wantFinished {
				t.Fatalf("finishInterruptedDelete = %v, want %v", got, tc.wantFinished)
			}
			if got := store.IsDeleting(ws.ID()); got != tc.wantMarker {
				t.Fatalf("tombstone present = %v, want %v", got, tc.wantMarker)
			}
			if branchDeletes != tc.wantBranchDel {
				t.Fatalf("branch deletes = %d, want %d", branchDeletes, tc.wantBranchDel)
			}
			if _, err := store.Load(ws.ID()); (err != nil) != tc.wantFinished {
				t.Fatalf("Load error = %v, want record gone = %v", err, tc.wantFinished)
			}
		})
	}
}
