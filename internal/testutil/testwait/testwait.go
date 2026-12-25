// Package testwait holds the shared test deadline on its own, importing only
// "time", for the packages testutil depends on: their in-package tests cannot
// import testutil without a cycle.
package testwait

import "time"

// FinishTimeout bounds a wait for something that must eventually happen, where
// expiry fails the test. Such a wait returns as soon as the event arrives, so
// the length costs nothing on success; a tight one only fails healthy code on a
// loaded machine.
//
// It is wrong for a "must still be blocked" check, which always waits the whole
// window, and for a fault that clears itself in less than this.
const FinishTimeout = 30 * time.Second
