//go:build !windows

package data

import (
	"errors"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/testutil/testwait"
)

// awaitLockHeld waits until someone else holds the exclusive lock on path.
func awaitLockHeld(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(testwait.FinishTimeout)
	for !lockHeld(t, path) {
		if time.Now().After(deadline) {
			t.Fatalf("lock %s was never taken", path)
		}
		time.Sleep(time.Millisecond)
	}
}

// lockHeld probes path with a non-blocking flock, dropping it at once if it is
// granted.
func lockHeld(t *testing.T, path string) bool {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("open lock file: %v", err)
	}
	defer file.Close()
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true
	}
	if err != nil {
		t.Fatalf("probe lock: %v", err)
	}
	return false
}

func TestWorkspaceStore_LockWorkspaceIDsUsesDeterministicOrder(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewWorkspaceStore(root)
	lowID := WorkspaceID("a")
	highID := WorkspaceID("b")

	heldHigh, err := lockRegistryFile(store.workspaceLockPath(highID), false)
	if err != nil {
		t.Fatalf("lockRegistryFile(highID) error = %v", err)
	}
	defer func() {
		unlockRegistryFile(heldHigh)
	}()

	done := make(chan error, 1)
	go func() {
		locks, lockErr := store.lockWorkspaceIDs(highID, lowID)
		if lockErr != nil {
			done <- lockErr
			return
		}
		unlockRegistryFiles(locks)
		done <- nil
	}()

	// highID is held above, so lowID being held proves it was taken first.
	awaitLockHeld(t, store.workspaceLockPath(lowID))

	type lockResult struct {
		file *os.File
		err  error
	}
	lowAcquired := make(chan lockResult, 1)
	go func() {
		lowFile, lockErr := lockRegistryFile(store.workspaceLockPath(lowID), false)
		if lockErr != nil {
			lowAcquired <- lockResult{err: lockErr}
			return
		}
		lowAcquired <- lockResult{file: lowFile}
	}()

	select {
	case result := <-lowAcquired:
		if result.err != nil {
			t.Fatalf("lockRegistryFile(lowID) error = %v", result.err)
		}
		if result.file != nil {
			unlockRegistryFile(result.file)
		}
		t.Fatalf("expected lowID lock to be held while waiting on highID")
	case <-time.After(100 * time.Millisecond):
		// Expected: lowID lock is already held by lockWorkspaceIDs.
	}

	unlockRegistryFile(heldHigh)
	heldHigh = nil

	select {
	case lockErr := <-done:
		if lockErr != nil {
			t.Fatalf("lockWorkspaceIDs() error = %v", lockErr)
		}
	case <-time.After(testwait.FinishTimeout):
		t.Fatalf("lockWorkspaceIDs() did not complete after releasing highID lock")
	}

	select {
	case result := <-lowAcquired:
		if result.err != nil {
			t.Fatalf("lockRegistryFile(lowID) error = %v", result.err)
		}
		if result.file != nil {
			unlockRegistryFile(result.file)
		}
	case <-time.After(testwait.FinishTimeout):
		t.Fatalf("lockRegistryFile(lowID) did not complete after releasing ordered locks")
	}
}
