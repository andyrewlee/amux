package agentstatus

import (
	"errors"
	"fmt"
	"math/rand"
	"regexp"
	"strings"
	"testing"

	"github.com/andyrewlee/amux/internal/fsm"
)

// TestPromptMachineFormallyChecked verifies the detector table's structural
// properties: every state reachable, emission only on the two completing
// edges (BEL after A or its parameters, ST after the ESC look-ahead), and — the
// property that keeps junk prefixes like "]3133;A" from false-positive — every
// declared edge out of a non-ground state either advances the match or drops to
// ground. pmParams is the one state that stays, and it leaves only on its
// terminators.
func TestPromptMachineFormallyChecked(t *testing.T) {
	alphabet := []promptEvent{
		pmEscByte, pmRBracket, pmOne, pmThree, pmSemicolon,
		pmLetterA, pmLetterOther, pmTerminator, pmBackslash, pmOther,
	}
	err := promptMachine.Check(fsm.Checker[promptState, promptEvent]{
		Alphabet:             alphabet,
		AllDeclaredReachable: true,
		Edge: func(from promptState, ev promptEvent, to promptState) error {
			if promptEmitting(from, ev) && to != pmGround {
				return fmt.Errorf("an emission edge must land in ground (got %v --%v--> %v)", from, ev, to)
			}
			if from != pmGround && to == from &&
				from != pmParams && !(from == pmEsc && ev == pmEscByte) {
				return fmt.Errorf("non-ground state %v must advance or drop, not stay", from)
			}
			if (from == pmLetter || from == pmParams) && ev == pmTerminator && !promptEmitting(from, ev) {
				return errors.New("BEL after A or its parameters must be an emission edge")
			}
			if to == pmParams && from != pmParams && !(from == pmLetter && ev == pmSemicolon) {
				return errors.New("parameters may only follow a matched section A")
			}
			if from == pmParams {
				want := pmParams
				switch ev {
				case pmTerminator:
					want = pmGround
				case pmEscByte:
					want = pmLetterEsc
				}
				if to != want {
					return fmt.Errorf("parameters --%v--> %v, want %v", ev, to, want)
				}
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("prompt machine check failed: %v", err)
	}
	// Check only visits DECLARED edges, so the table's core invariant —
	// every (non-ground, event) pair is declared and drops or advances —
	// needs its own sweep: an undeclared pair is a silent STAY, and a stay
	// in a matching state lets junk like "\x1b]133;;A BEL" false-positive.
	// (The scanner's model test has the same class of Next assertions; this
	// mirrors them for the prompt machine. pmEsc keeps its ESC self-loop.)
	for _, s := range []promptState{pmEsc, pmOsc, pm1, pm3a, pm3b, pmSemi, pmLetter, pmParams, pmLetterEsc} {
		for _, ev := range alphabet {
			_, ok := promptMachine.Next(s, ev)
			if !ok && !(s == pmEsc && ev == pmEscByte) {
				t.Fatalf("undeclared pair (%v, %v): a non-ground state must never stay", s, ev)
			}
		}
	}
}

// TestPromptDetectorRecognizesPromptMarks covers the positive and negative
// behavior cases, including chunk splits.
func TestPromptDetectorRecognizesPromptMarks(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want bool
	}{
		{"BEL terminated", "\x1b]133;A\x07", true},
		{"ST terminated", "\x1b]133;A\x1b\\", true},
		{"fish parameters, ST", "\x1b]133;A;click_events=1\x1b\\", true},
		{"parameters, BEL", "\x1b]133;A;k=s;aid=1\x07", true},
		{"empty parameters", "\x1b]133;A;\x07", true},
		{"unterminated parameters", "\x1b]133;A;click_events=1", false},
		{"ESC inside parameters abandons the mark", "\x1b]133;A;x\x1b[0m\x07", false},
		{"mark after abandoned parameters", "\x1b]133;A;x\x1b]133;A\x07", true},
		{"section C parameters are not a prompt", "\x1b]133;C;A\x07", false},
		{"letter after A is not a separator", "\x1b]133;Ax;\x07", false},
		{"section C is not a prompt", "\x1b]133;C\x07", false},
		{"OSC 0 title", "\x1b]0;prompt\x07", false},
		{"OSC 7 cwd", "\x1b]7;file://x\x07", false},
		{"prefix junk does not anchor", "]3133;A\x07", false},
		{"prefix junk does not anchor (2)", "]1133;A\x07", false},
		{"doubled semicolon is not a section marker", "\x1b]133;;A\x07", false},
		{"plain text", "133;A run this", false},
		{"unterminated", "\x1b]133;A", false},
		{"two prompts in one chunk", "\x1b]133;A\x07\x1b]133;A\x07", true},
		{"prompt after other output", "build ok\r\n\x1b]133;A\x07$ ", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &PromptDetector{}
			if got := d.Feed([]byte(tc.in)); got != tc.want {
				t.Fatalf("Feed(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

// TestPromptDetectorSurvivesChunkSplits feeds one prompt mark split at every
// boundary — pane output arrives in arbitrary slices.
func TestPromptDetectorSurvivesChunkSplits(t *testing.T) {
	for _, input := range []string{"\x1b]133;A\x07", "\x1b]133;A;click_events=1\x1b\\"} {
		for i := 1; i < len(input); i++ {
			d := &PromptDetector{}
			got := d.Feed([]byte(input[:i]))
			got = d.Feed([]byte(input[i:])) || got
			if !got {
				t.Fatalf("%q split at %d lost the prompt mark", input, i)
			}
		}
	}
}

// promptMarkModel is the naive oracle both differentials compare against: the
// input contains a complete prompt mark, with or without parameters.
var promptMarkModel = regexp.MustCompile(`\x1b\]133;A(;[^\x07\x1b]*)?(\x07|\x1b\\)`)

// TestPromptDetectorMatchesModel is the differential harness: every byte
// string over a small alphabet must agree with the naive model ("the input
// contains a complete prompt mark"). Brute-force length keeps the
// enumeration tractable while covering every interleaving the alphabet can
// express.
func TestPromptDetectorMatchesModel(t *testing.T) {
	alphabet := []string{"\x1b", "]", "1", "3", ";", "A", "C", "\x07", "\x1b\\", "x"}
	var build func(n int, prefix string, visit func(string))
	build = func(n int, prefix string, visit func(string)) {
		if n == 0 {
			visit(prefix)
			return
		}
		for _, a := range alphabet {
			build(n-1, prefix+a, visit)
		}
	}
	check := func(s string) {
		want := promptMarkModel.MatchString(s)
		d := &PromptDetector{}
		// Feed byte-at-a-time: the harshest chunking.
		var got bool
		for i := 0; i < len(s); i++ {
			if d.Feed([]byte{s[i]}) {
				got = true
			}
		}
		if got != want {
			t.Fatalf("input %q: detector=%v model=%v", s, got, want)
		}
	}
	const maxLen = 4 // 10^4 strings: full coverage of every 4-byte shape
	build(maxLen, "", check)
	// A whole mark is longer than that, so the same enumeration also runs
	// behind a matched section A, where the terminator and parameter edges are.
	build(maxLen, "\x1b]133;A", check)
}

// TestPromptDetectorRandomStreamsDifferential takes the differential past the
// brute-force length: random noise around planted prompt marks (the real
// sequence is 8 bytes; the enumeration above stops at 4), fed in random
// chunk sizes, must agree with the naive contains-model. Deterministic seed.
func TestPromptDetectorRandomStreamsDifferential(t *testing.T) {
	const noiseAlphabet = "\x1b]13;AC\x07\\abc$ "
	rng := rand.New(rand.NewSource(7501))
	marks := []string{
		"\x1b]133;A\x07", "\x1b]133;A\x1b\\",
		"\x1b]133;A;click_events=1\x07", "\x1b]133;A;click_events=1\x1b\\",
	}
	nearMisses := []string{"\x1b]133;C\x07", "\x1b]1333;A\x07", "\x1b]1133;A\x07", "]133;A\x07", "\x1b]133;A", "\x1b]133;;A\x07", "\x1b]133;A;x", "\x1b]133;C;A\x07"}
	for i := 0; i < 2000; i++ {
		var b strings.Builder
		pieces := rng.Intn(12)
		for p := 0; p < pieces; p++ {
			switch rng.Intn(3) {
			case 0: // planted real mark
				b.WriteString(marks[rng.Intn(len(marks))])
			case 1: // near-miss that must NOT match
				b.WriteString(nearMisses[rng.Intn(len(nearMisses))])
			default: // random noise
				n := rng.Intn(24)
				for j := 0; j < n; j++ {
					b.WriteByte(noiseAlphabet[rng.Intn(len(noiseAlphabet))])
				}
			}
		}
		stream := b.String()
		want := promptMarkModel.MatchString(stream)
		d := &PromptDetector{}
		var got bool
		for off := 0; off < len(stream); {
			n := 1 + rng.Intn(7) // arbitrary chunk boundaries
			end := off + n
			if end > len(stream) {
				end = len(stream)
			}
			if d.Feed([]byte(stream[off:end])) {
				got = true
			}
			off = end
		}
		if got != want {
			t.Fatalf("stream %q: detector=%v model=%v", stream, got, want)
		}
	}
}
