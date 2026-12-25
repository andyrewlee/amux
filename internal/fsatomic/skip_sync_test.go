package fsatomic

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestSkipSyncInTestsPanicsInOrdinaryBinary builds a non-test binary, because
// the guard's answer inside this one is always "testing".
func TestSkipSyncInTestsPanicsInOrdinaryBinary(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "skipsync.exe")
	if out, err := exec.Command("go", "build", "-o", bin, "./testdata/skipsync").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	// Arguments and environment that make a process look like a test run.
	cmd := exec.Command(bin, "-test.v", "-test.run=.")
	cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "AMUX_E2E_RACE=1")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "SkipSyncInTests called outside a test binary") {
		t.Fatalf("ordinary binary was allowed to skip syncing: err = %v\n%s", err, out)
	}
}

// TestSkipSyncInTestsKeepsWritesAndErrors syncs a closed file to tell the two
// modes apart: a real sync of one fails.
func TestSkipSyncInTestsKeepsWritesAndErrors(t *testing.T) {
	if skipSync {
		t.Fatal("this package's tests must run with real syncing")
	}
	closed, err := os.Create(filepath.Join(t.TempDir(), "closed"))
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := syncFile(closed); err == nil {
		t.Fatal("syncFile() did not sync by default")
	}

	SkipSyncInTests()
	t.Cleanup(func() { skipSync = false })
	if err := syncFile(closed); err != nil {
		t.Fatalf("syncFile() = %v after SkipSyncInTests, want no sync", err)
	}

	path := filepath.Join(t.TempDir(), "f")
	if err := WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile() = %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "x" {
		t.Fatalf("ReadFile() = %q, %v", got, err)
	}
	if err := WriteFile(filepath.Join(path, "child"), []byte("x"), 0o600); err == nil {
		t.Fatal("WriteFile() under a regular file succeeded; errors must stay real")
	}
}
