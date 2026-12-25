package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCleanupStaleBuiltAmuxBinariesProtectsLiveAndFreshBuilds(t *testing.T) {
	root := t.TempDir()
	now := time.Now()

	live := makeE2EBuildDir(t, root, "live", "101", now.Add(-25*time.Hour))
	dead := makeE2EBuildDir(t, root, "dead", "202", now)
	legacyOld := makeE2EBuildDir(t, root, "legacy-old", "", now.Add(-25*time.Hour))
	legacyFresh := makeE2EBuildDir(t, root, "legacy-fresh", "", now)
	invalidFresh := makeE2EBuildDir(t, root, "invalid-fresh", "invalid", now)
	unrelated := filepath.Join(root, "unrelated")
	if err := os.Mkdir(unrelated, 0o700); err != nil {
		t.Fatal(err)
	}

	err := cleanupStaleBuiltAmuxBinariesWith(root, now, func(pid int) bool {
		return pid == 101
	})
	if err != nil {
		t.Fatalf("cleanupStaleBuiltAmuxBinariesWith: %v", err)
	}

	assertPathExists(t, live)
	assertPathMissing(t, dead)
	assertPathMissing(t, legacyOld)
	assertPathExists(t, legacyFresh)
	assertPathExists(t, invalidFresh)
	assertPathExists(t, unrelated)
}

type recordingTB struct{ errs []string }

func (r *recordingTB) Helper() {}

func (r *recordingTB) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

func TestConfirmExitReportsUnconfirmedExitAndKillErrors(t *testing.T) {
	exited := make(chan struct{})
	close(exited)
	running := make(chan struct{})

	for _, tt := range []struct {
		name     string
		procDone chan struct{}
		killErr  error
		timeout  time.Duration
		wantGone bool
		wantErrs int
	}{
		{"exited", exited, nil, exitConfirmTimeout, true, 0},
		{"zombie-only group answers EPERM", exited, syscall.EPERM, exitConfirmTimeout, true, 0},
		{"kill failed for another reason", exited, syscall.EINVAL, exitConfirmTimeout, true, 1},
		{"still running", running, nil, time.Millisecond, false, 1},
		{"still running and not killable", running, syscall.EPERM, time.Millisecond, false, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := &recordingTB{}
			if gone := confirmExit(rec, tt.procDone, tt.killErr, tt.timeout); gone != tt.wantGone {
				t.Errorf("confirmExit() = %v, want %v", gone, tt.wantGone)
			}
			if len(rec.errs) != tt.wantErrs {
				t.Errorf("reported %q, want %d failures", rec.errs, tt.wantErrs)
			}
		})
	}
}

func TestReportRacesFailsOnEveryReport(t *testing.T) {
	home := t.TempDir()
	rec := &recordingTB{}
	reportRaces(rec, home)
	if len(rec.errs) != 0 {
		t.Fatalf("reported %q for a home without race reports", rec.errs)
	}

	for _, pid := range []string{"101", "102"} {
		if err := os.WriteFile(filepath.Join(home, raceReportPrefix+"."+pid), []byte("race in "+pid), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reportRaces(rec, home)
	if got := strings.Join(rec.errs, "\n"); len(rec.errs) != 2 || !strings.Contains(got, "race in 101") || !strings.Contains(got, "race in 102") {
		t.Fatalf("reported %q, want both race reports", rec.errs)
	}
}

func makeE2EBuildDir(t *testing.T, root, suffix, owner string, modTime time.Time) string {
	t.Helper()
	dir := filepath.Join(root, e2eBuildDirPrefix+suffix)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if owner != "" {
		if err := os.WriteFile(filepath.Join(dir, e2eBuildOwnerFilename), []byte(owner), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(dir, modTime, modTime); err != nil {
		t.Fatal(err)
	}
	return dir
}

func assertPathExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected %s to exist: %v", path, err)
	}
}

func assertPathMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed, stat error: %v", path, err)
	}
}
