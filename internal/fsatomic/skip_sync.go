package fsatomic

import (
	"os"
	"testing"
)

// skipSync is set only by SkipSyncInTests.
var skipSync bool

// SkipSyncInTests turns the flush to disk into a no-op for the rest of the
// process. A flush protects against power loss, which no test simulates, and it
// is most of the run time of a store-heavy test package. Writing, renaming,
// locking and their errors are unaffected. Call it from TestMain.
//
// It panics outside a test binary: there it would trade the user's workspace
// records for speed. testing.Testing reports a value the linker sets for
// `go test` alone, so no flag, environment variable or caller can satisfy it in
// a shipped amux.
func SkipSyncInTests() {
	if !testing.Testing() {
		panic("fsatomic: SkipSyncInTests called outside a test binary")
	}
	skipSync = true
}

func syncFile(f *os.File) error {
	if skipSync {
		return nil
	}
	return f.Sync()
}
