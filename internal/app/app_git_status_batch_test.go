package app

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/git"
	"github.com/andyrewlee/amux/internal/messages"
	"github.com/andyrewlee/amux/internal/ui/dashboard"
	"github.com/andyrewlee/amux/internal/ui/sidebar"
)

// slowGitStatus holds every refresh for a moment and records what ran, in what
// order, and how many at once.
type slowGitStatus struct {
	panicOn string

	mu            sync.Mutex
	started       []string
	full          []string
	running, peak int
}

func (s *slowGitStatus) GetCached(string) *git.StatusResult    { return nil }
func (s *slowGitStatus) UpdateCache(string, *git.StatusResult) {}
func (s *slowGitStatus) Invalidate(string)                     {}

func (s *slowGitStatus) Refresh(root string) (*git.StatusResult, error) {
	s.mu.Lock()
	s.full = append(s.full, root)
	s.mu.Unlock()
	return s.run(root)
}

func (s *slowGitStatus) RefreshFast(root string) (*git.StatusResult, error) { return s.run(root) }

func (s *slowGitStatus) run(root string) (*git.StatusResult, error) {
	s.mu.Lock()
	s.started = append(s.started, root)
	s.running++
	s.peak = max(s.peak, s.running)
	s.mu.Unlock()
	time.Sleep(time.Second)
	s.mu.Lock()
	s.running--
	s.mu.Unlock()
	if root == s.panicOn {
		panic("injected panic")
	}
	return &git.StatusResult{Clean: true}, nil
}

func batchTestApp(svc GitStatusService) *App {
	return &App{gitStatus: svc, dashboard: dashboard.New(), sidebar: sidebar.NewTabbedSidebar()}
}

func batchRoots(n int) []string {
	roots := make([]string, n)
	for i := range roots {
		roots[i] = fmt.Sprintf("/repo/ws-%d", i)
	}
	return roots
}

func runGitStatusBatch(t *testing.T, cmd tea.Cmd) messages.GitStatusBatchResult {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a batch command")
	}
	msg := cmd()
	batch, ok := msg.(messages.GitStatusBatchResult)
	if !ok {
		t.Fatalf("batch emitted %T, want one messages.GitStatusBatchResult", msg)
	}
	return batch
}

func TestGitStatusBatch_BoundedWorkersActiveFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := &slowGitStatus{}
		app := batchTestApp(svc)
		roots := batchRoots(10)
		app.activeWorkspace = &data.Workspace{Name: "ws-7", Repo: "/repo", Root: roots[7]}

		start := time.Now()
		batch := runGitStatusBatch(t, app.requestGitStatusBatch(roots))

		if svc.peak != 4 {
			t.Fatalf("peak concurrent refreshes = %d, want 4", svc.peak)
		}
		// Ten one-second refreshes on four workers.
		if took := time.Since(start); took != 3*time.Second {
			t.Fatalf("batch took %s, want 3s", took)
		}
		if !slices.Contains(svc.started[:4], roots[7]) {
			t.Fatalf("active workspace not among the first refreshes: %v", svc.started)
		}
		if batch.Results[0].Root != roots[7] {
			t.Fatalf("first result = %s, want the active workspace %s", batch.Results[0].Root, roots[7])
		}
		seen := map[string]int{}
		for _, result := range batch.Results {
			seen[result.Root]++
		}
		for _, root := range roots {
			if seen[root] != 1 {
				t.Fatalf("results per root = %v, want exactly one each", seen)
			}
		}
	})
}

// TestGitStatusBatch_FollowUpsRunAsOneBatch: requests that arrive while a batch
// runs come back as one more batch, each at the detail it asked for.
func TestGitStatusBatch_FollowUpsRunAsOneBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := &slowGitStatus{}
		app := batchTestApp(svc)
		roots := batchRoots(6)

		first := app.requestGitStatusBatch(roots)
		if cmd := app.requestGitStatusBatch(roots[:3]); cmd != nil {
			t.Fatal("roots already in flight must coalesce")
		}
		if cmd := app.requestGitStatusFull(roots[1]); cmd != nil {
			t.Fatal("a full request for a root in flight must coalesce")
		}

		followUp := runGitStatusBatch(t, app.handleGitStatusBatchResult(runGitStatusBatch(t, first)))

		var got []string
		for _, result := range followUp.Results {
			got = append(got, result.Root)
		}
		if !slices.Equal(got, roots[:3]) {
			t.Fatalf("follow-up batch covered %v, want %v", got, roots[:3])
		}
		if !slices.Equal(svc.full, roots[1:2]) {
			t.Fatalf("full refreshes = %v, want only %s", svc.full, roots[1])
		}
		for i, root := range roots {
			if want := i < 3; app.gitStatusDedupEntry(root).InFlight() != want {
				t.Fatalf("%s in flight = %v during the follow-up, want %v", root, !want, want)
			}
		}
		if cmd := app.handleGitStatusBatchResult(followUp); cmd != nil {
			t.Fatal("a drained batch must not start another")
		}
	})
}

// TestGitStatusBatch_PanicCostsOnlyItsRoot: the panicking root reports an
// error, the others keep their status.
func TestGitStatusBatch_PanicCostsOnlyItsRoot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		roots := batchRoots(5)
		app := batchTestApp(&slowGitStatus{panicOn: roots[2]})

		batch := runGitStatusBatch(t, app.requestGitStatusBatch(roots))
		if len(batch.Results) != len(roots) {
			t.Fatalf("results = %d, want one per root", len(batch.Results))
		}
		for _, result := range batch.Results {
			if failed := result.Err != nil; failed != (result.Root == roots[2]) {
				t.Fatalf("%s: err = %v", result.Root, result.Err)
			}
		}
		app.handleGitStatusBatchResult(batch)
		for _, root := range roots {
			if app.gitStatusDedupEntry(root).InFlight() {
				t.Fatalf("%s is still marked in flight", root)
			}
		}
	})
}
