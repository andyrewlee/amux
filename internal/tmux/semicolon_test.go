package tmux

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andyrewlee/amux/internal/agentstatus"
	"github.com/andyrewlee/amux/internal/testutil"
)

// semicolonTexts are the shapes tmux treats specially at the end of an argv
// element, plus the neighbors it must leave alone.
var semicolonTexts = []string{
	"SELECT 1;", `SELECT 1\;`, "SELECT 1;;", ";", `\;`, `a\\;`, "a;b", `a;\`, "a ;",
}

// TestSendSessionTextTrailingSemicolon checks the bytes a raw-mode program
// reads, not the rendered screen: tmux drops an unescaped trailing ';' with
// exit 0, so only the receiving end can tell.
func TestSendSessionTextTrailingSemicolon(t *testing.T) {
	skipIfNoTmux(t)
	opts := testServer(t)
	out := filepath.Join(t.TempDir(), "bytes")
	createSession(t, opts, "send-semi", "stty raw -echo; exec cat > "+out)
	waitForPaneReady(t, opts, "send-semi")

	var want strings.Builder
	for _, text := range semicolonTexts {
		if err := SendSessionText("send-semi", text, opts); err != nil {
			t.Fatalf("SendSessionText(%q): %v", text, err)
		}
		if err := SendSessionKeys("send-semi", []string{"cr"}, opts); err != nil {
			t.Fatalf("SendSessionKeys cr after %q: %v", text, err)
		}
		want.WriteString(text + "\r")
	}
	read := func() string {
		data, _ := os.ReadFile(out)
		return string(data)
	}
	if !eventually(testutil.FinishTimeout, func() bool { return read() == want.String() }) {
		t.Fatalf("pane received %q, want %q", read(), want.String())
	}
}

// TestOptionValuesTrailingSemicolon covers every writer of free-text options.
// In a chain a lost ';' also risks the options after it, so each case checks
// a later value too.
func TestOptionValuesTrailingSemicolon(t *testing.T) {
	skipIfNoTmux(t)
	opts := testServer(t)
	createSession(t, opts, "semi-tags", "sleep 300")

	for _, text := range semicolonTexts {
		read := func(key string) string {
			t.Helper()
			rows, err := SessionsWithTags(nil, []string{key}, opts)
			if err != nil {
				t.Fatalf("SessionsWithTags: %v", err)
			}
			for _, row := range rows {
				if row.Name == "semi-tags" {
					return row.Tags[key]
				}
			}
			t.Fatal("session semi-tags not listed")
			return ""
		}

		if err := SetSessionTagValues("semi-tags", []OptionValue{
			{Key: "@amux_project", Value: text},
			{Key: "@amux_type", Value: "after " + text},
		}, opts); err != nil {
			t.Fatalf("SetSessionTagValues(%q): %v", text, err)
		}
		if got := read("@amux_project"); got != text {
			t.Errorf("tag = %q, want %q", got, text)
		}
		if got := read("@amux_type"); got != "after "+text {
			t.Errorf("chained tag = %q, want %q", got, "after "+text)
		}

		if err := SetSessionTagValueForSessions([]string{"semi-tags"}, "@amux_project", "batch "+text, opts); err != nil {
			t.Fatalf("SetSessionTagValueForSessions(%q): %v", text, err)
		}
		if got := read("@amux_project"); got != "batch "+text {
			t.Errorf("batch tag = %q, want %q", got, "batch "+text)
		}

		report := agentstatus.Report{State: "blocked", App: text, Message: text, AtMS: 42}
		if err := WritePaneReport("semi-tags", report, opts); err != nil {
			t.Fatalf("WritePaneReport(%q): %v", text, err)
		}
		reports, err := PaneReports(opts)
		if err != nil {
			t.Fatalf("PaneReports: %v", err)
		}
		if got := reports["semi-tags"]; got.App != text || got.Message != text || got.AtMS != 42 {
			t.Errorf("report = %+v, want app and message %q", got, text)
		}
	}
}
