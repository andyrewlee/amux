package panelaunch

import (
	"fmt"
)

// attemptFacts are the observable inputs to the attempt classification —
// exactly what sweepAttempt looks at, stated as booleans so the decision
// can be swept exhaustively without a filesystem. Note the asymmetry with
// the in-band paths: checkAttemptDir/removeOwnedPayload additionally enforce
// 0700/0600 modes at consume and discard time, but the sweep's ownership
// test is type + euid only, so the modeled — and swept — predicates are the
// sweep's looser ones; modeling the stricter in-band gates here would
// verify a policy the sweep does not enforce.
type attemptFacts struct {
	dirPresent     bool // attempt directory exists
	dirOwned       bool // dir passes sweepAttempt's gate: real dir (not a symlink), euid-owned
	payloadPresent bool // payload file exists
	payloadOwned   bool // payload passes sweepAttempt's gate: regular file, euid-owned
	withinBudget   bool // latest mtime (dir or payload) is within launchBudget of now
}

// attemptClass is the disk-shape classification of one attempt.
type attemptClass uint8

const (
	classAbsent attemptClass = iota
	classPartialFresh
	classPartialExpired
	classPreparedFresh
	classPreparedExpired
	classForeign
)

func (c attemptClass) String() string {
	switch c {
	case classAbsent:
		return "absent"
	case classPartialFresh:
		return "partial-fresh"
	case classPartialExpired:
		return "partial-expired"
	case classPreparedFresh:
		return "prepared-fresh"
	case classPreparedExpired:
		return "prepared-expired"
	default:
		return "foreign"
	}
}

// machineState maps a classification onto the lifecycle machine's states:
// the machine merges the fresh/expired payload-less shapes into partial and
// expired because their transitions are identical.
func (c attemptClass) machineState() payloadState {
	switch c {
	case classAbsent:
		return payloadAbsent
	case classPartialFresh:
		return payloadPartial
	case classPartialExpired, classPreparedExpired:
		return payloadExpired
	case classPreparedFresh:
		return payloadPrepared
	default:
		return payloadForeign
	}
}

// classifyAttempt derives the attempt class from observable facts,
// mirroring sweepAttempt's decision inputs: absent wins, then ownership
// (fail closed on any unproven artifact, payload included), then payload
// presence, then age.
func classifyAttempt(f attemptFacts) attemptClass {
	if !f.dirPresent {
		return classAbsent
	}
	if !f.dirOwned || (f.payloadPresent && !f.payloadOwned) {
		return classForeign
	}
	if f.payloadPresent {
		if f.withinBudget {
			return classPreparedFresh
		}
		return classPreparedExpired
	}
	if f.withinBudget {
		return classPartialFresh
	}
	return classPartialExpired
}

// sweepAction is what SweepExpired may do to an attempt class.
type sweepAction uint8

const (
	// actionNone: nothing on disk — nothing to do.
	actionNone sweepAction = iota
	// actionRefuse: the sweep must touch nothing — off-limits or fresh.
	actionRefuse
	// actionRemove: unlink the owned payload (if present) and rmdir the
	// attempt; never recursive, so unrelated children survive.
	actionRemove
)

func (a sweepAction) String() string {
	switch a {
	case actionNone:
		return "none"
	case actionRefuse:
		return "refuse"
	default:
		return "remove"
	}
}

// sweepActionForClass is the sweep's per-class intent.
func sweepActionForClass(c attemptClass) sweepAction {
	switch c {
	case classAbsent:
		return actionNone
	case classForeign, classPartialFresh, classPreparedFresh:
		return actionRefuse
	default:
		return actionRemove
	}
}

// payloadClassifySweep sweeps the classification's full input space (five
// booleans, thirty-two combinations) and checks it against the sweep rule
// stated independently from the classifier, in the style of the git
// package's removal decision sweeps.
func payloadClassifySweep() error {
	for _, dirPresent := range []bool{false, true} {
		for _, dirOwned := range []bool{false, true} {
			for _, payloadPresent := range []bool{false, true} {
				for _, payloadOwned := range []bool{false, true} {
					for _, withinBudget := range []bool{false, true} {
						f := attemptFacts{
							dirPresent:     dirPresent,
							dirOwned:       dirOwned,
							payloadPresent: payloadPresent,
							payloadOwned:   payloadOwned,
							withinBudget:   withinBudget,
						}
						if err := payloadClassifyProbes(f); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	return nil
}

// payloadClassifyProbes checks one facts combination against the
// independently stated sweep rule and the fresh-untouchable property.
func payloadClassifyProbes(f attemptFacts) error {
	got := classifyAttempt(f)
	// The sweep rule, derived from the facts directly (sweepAttempt's own
	// decision order): absent does nothing; unproven ownership of any
	// artifact refuses; a fresh attempt refuses; otherwise remove.
	var want sweepAction
	switch {
	case !f.dirPresent:
		want = actionNone
	case !f.dirOwned || (f.payloadPresent && !f.payloadOwned):
		want = actionRefuse
	case f.withinBudget:
		want = actionRefuse
	default:
		want = actionRemove
	}
	if sweepActionForClass(got) != want {
		return fmt.Errorf("facts %+v classified %v: sweep intent %v, want %v",
			f, got, sweepActionForClass(got), want)
	}
	// A fresh attempt is never removable, whatever else is true.
	if f.withinBudget && f.dirPresent && sweepActionForClass(got) == actionRemove {
		return fmt.Errorf("facts %+v classified %v: a fresh attempt must be untouchable", f, got)
	}
	// Unproven ownership is always off-limits, fresh or not.
	if f.dirPresent && (!f.dirOwned || (f.payloadPresent && !f.payloadOwned)) && got != classForeign {
		return fmt.Errorf("facts %+v classified %v: unproven ownership must classify foreign (fail closed)", f, got)
	}
	// The machine echoes the sweep intent: only the expired machine state
	// is sweepable (the table's sweep-expire edge invariant), foreign maps
	// onto the absorbing fail-closed state, absence onto the initial one.
	ms := got.machineState()
	if sweepActionForClass(got) == actionRemove && ms != payloadExpired {
		return fmt.Errorf("facts %+v classified %v (%v): a removable attempt must map onto expired", f, got, ms)
	}
	if got == classForeign && ms != payloadForeign {
		return fmt.Errorf("facts %+v: foreign must map onto the fail-closed state", f)
	}
	if got == classAbsent && ms != payloadAbsent {
		return fmt.Errorf("facts %+v: absence must map onto the initial state", f)
	}
	return nil
}
