package center

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/pty"
	"github.com/andyrewlee/amux/internal/tmux"
	"github.com/andyrewlee/amux/internal/vterm"
)

const (
	liveLineFeedCols    = 60
	liveLineFeedRows    = 16
	liveLineFeedTimeout = 30 * time.Second
)

// TestLiveChatTerminalMatchesTmuxScreen is the differential guard for the
// line-feed rule. A live tab parses what the tmux CLIENT writes, not what the
// agent wrote, and the client moves the cursor down with a bare LF (terminfo
// cud1), which keeps the column. The same pane is read two ways, the client's
// bytes through a chat tab's vterm and tmux's own capture-pane, and both must
// show the same screen.
func TestLiveChatTerminalMatchesTmuxScreen(t *testing.T) {
	if err := tmux.EnsureAvailable(); err != nil {
		t.Skipf("tmux unavailable: %v", err)
	}
	server := fmt.Sprintf("amux-lftest-%d", time.Now().UnixNano())
	runTmux := func(args ...string) (string, error) {
		out, err := exec.Command("tmux", append([]string{"-L", server, "-f", "/dev/null"}, args...)...).CombinedOutput()
		return string(out), err
	}
	t.Cleanup(func() { _, _ = runTmux("kill-server") })

	// The pane draws one round each time the test asks, so the drawing can wait
	// until the client is attached. Each round ends with a numbered marker.
	dir := t.TempDir()
	goFile := filepath.Join(dir, "go")
	script := filepath.Join(dir, "draw.sh")
	body := "stty raw -echo\n" +
		"printf 'WAITING'\n" +
		"n=1\n" +
		"while :; do\n" +
		"while [ ! -f '" + goFile + "'$n ]; do sleep 0.05; done\n" +
		"printf '\\033[2J'\n" +
		// Each cell sits one row below where the previous one left the cursor.
		"printf '\\033[3;10Ha\\033[4;11Hb\\033[5;12Hc\\033[6;13Hd'\n" +
		"printf '\\033[12;20HDONE%d' $n\n" +
		"n=$((n+1))\n" +
		"done\n"
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runTmux(
		"new-session", "-d", "-s", "lf",
		"-x", strconv.Itoa(liveLineFeedCols), "-y", strconv.Itoa(liveLineFeedRows),
		"sh '"+script+"'", ";", "set-option", "-g", "status", "off",
	); err != nil {
		t.Fatalf("start tmux session: %v\n%s", err, out)
	}

	client, err := pty.NewWithSize(
		"exec tmux -L "+server+" attach -t lf", dir, nil, liveLineFeedRows, liveLineFeedCols)
	if err != nil {
		t.Fatalf("attach tmux client: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	var (
		mu   sync.Mutex
		live []byte
	)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := client.Read(buf)
			mu.Lock()
			live = append(live, buf[:n]...)
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	// waitForLive returns the client's bytes up to and including want, looking
	// no earlier than from. Cutting at the marker keeps a later repaint out.
	waitForLive := func(want string, from int) []byte {
		t.Helper()
		deadline := time.Now().Add(liveLineFeedTimeout)
		for {
			mu.Lock()
			got := bytes.Clone(live)
			mu.Unlock()
			if i := bytes.Index(got[from:], []byte(want)); i >= 0 {
				return got[:from+i+len(want)]
			}
			if time.Now().After(deadline) {
				t.Fatalf("tmux client never wrote %q; got %q", want, got[from:])
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	// tmux may repaint the whole screen again shortly after an attach, and a
	// repaint starts each row with CRLF instead of moving relative to the
	// cursor. Without a bare LF in the stream the comparison would pass
	// vacuously, so ask for rounds until one has it.
	const maxRounds = 9 // single digits: no marker is a prefix of another
	stream := waitForLive("WAITING", 0)
	var drawn []byte
	for round := 1; ; round++ {
		before := len(stream)
		if err := os.WriteFile(goFile+strconv.Itoa(round), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		stream = waitForLive(fmt.Sprintf("DONE%d", round), before)
		drawn = stream[before:]
		if bytes.Contains(bytes.ReplaceAll(drawn, []byte("\r\n"), nil), []byte("\n")) {
			break
		}
		if round == maxRounds {
			t.Fatalf("tmux never moved down with a bare LF, so this test proves nothing: %q", drawn)
		}
	}

	m := newTestModel()
	term := vterm.New(liveLineFeedCols, liveLineFeedRows)
	tab := &Tab{Assistant: "claude", Workspace: newTestWorkspace("ws", "/repo/ws"), Terminal: term}
	if !m.isChatTab(tab) {
		t.Fatal("test setup: expected a chat tab")
	}
	tab.mu.Lock()
	m.applyTerminalCursorPolicyLocked(tab)
	term.Write(stream)
	tab.mu.Unlock()

	captured, err := runTmux("capture-pane", "-p", "-t", "lf")
	if err != nil {
		t.Fatalf("capture-pane: %v\n%s", err, captured)
	}
	got, want := liveScreenText(term), strings.TrimRight(captured, "\n")
	if got != want {
		t.Fatalf("live screen differs from tmux\n--- live\n%s\n--- tmux\n%s\n--- bytes\n%q", got, want, drawn)
	}
}

// liveScreenText renders the screen the way capture-pane -p prints it: one
// line per row with trailing blanks removed.
func liveScreenText(term *vterm.VTerm) string {
	rows := make([]string, 0, len(term.Screen))
	for _, row := range term.Screen {
		var b strings.Builder
		for _, cell := range row {
			if cell.Rune == 0 {
				b.WriteByte(' ')
				continue
			}
			b.WriteRune(cell.Rune)
		}
		rows = append(rows, strings.TrimRight(b.String(), " "))
	}
	return strings.TrimRight(strings.Join(rows, "\n"), "\n")
}
