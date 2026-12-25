// Command skipsync stands in for a shipped amux: an ordinary binary that asks
// fsatomic to stop syncing. TestSkipSyncInTestsPanicsInOrdinaryBinary runs it.
package main

import "github.com/andyrewlee/amux/internal/fsatomic"

func main() {
	fsatomic.SkipSyncInTests()
}
