package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// diffKinds renders a result as one letter per line (Header, Add, Delete,
// Context) so a test can state the whole classification at once.
func diffKinds(result *DiffResult) string {
	letters := map[DiffLineKind]byte{
		DiffLineHeader: 'H', DiffLineAdd: 'A', DiffLineDelete: 'D', DiffLineContext: 'C',
	}
	var b strings.Builder
	for _, line := range result.Lines {
		b.WriteByte(letters[line.Kind])
	}
	return b.String()
}

// TestParseDiffClassifiesHunkContentByPosition covers content spelled like the
// lines git prints around hunks.
func TestParseDiffClassifiesHunkContentByPosition(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		lines     []string
		wantKinds string
		wantHunks int
	}{
		{
			name: "content that looks like headers and a binary notice",
			lines: []string{
				"diff --git a/q.sql b/q.sql", "index 1..2 100644", "--- a/q.sql", "+++ b/q.sql",
				"@@ -1,3 +1,4 @@", "--- x", "-Binary files a/x and b/x differ", "+++x", "+++ b/x", "+@@ -1 +1 @@", " ctx",
			},
			wantKinds: "HHHHHDDAAAC",
			wantHunks: 1,
		},
		{
			name: "headers are recognized again after a complete hunk",
			lines: []string{
				"diff --git a/l b/l", "deleted file mode 100644", "--- a/l", "+++ /dev/null",
				"@@ -1 +0,0 @@", "-old", `\ No newline at end of file`,
				"diff --git a/l b/l", "new file mode 120000", "--- /dev/null", "+++ b/l",
				"@@ -0,0 +1 @@", "+target", `\ No newline at end of file`,
			},
			wantKinds: "HHHHHDCHHHHHAC",
			wantHunks: 2,
		},
		{
			name: "no-newline marker inside a hunk is not counted",
			lines: []string{
				"--- a/f", "+++ b/f", "@@ -1,2 +1,2 @@", " same",
				"-- x", `\ No newline at end of file`, "+++ x", `\ No newline at end of file`,
			},
			wantKinds: "HHHCDCAC",
			wantHunks: 1,
		},
		{
			name: "blank context printed without its marker",
			lines: []string{
				"--- a/f", "+++ b/f", "@@ -1,3 +1,3 @@", " a", "", "--- b", "+++ b",
			},
			wantKinds: "HHHCCDA",
			wantHunks: 1,
		},
		{
			name: "combined diff has a column per parent",
			lines: []string{
				"diff --cc s", "index 1,2..0", "--- a/s", "+++ b/s",
				"@@@ -1,3 -1,2 +1,3 @@@", " -A", " --- q", " +M", "- ", "- k", "+++plus", "++end",
				"diff --cc t", "index 3,4..0", "--- a/t", "+++ b/t",
				"@@@ -1,1 -1,1 +1,1 @@@", "- b", " -c", "++d",
			},
			wantKinds: "HHHHHDDADDAAHHHHHDDA",
		},
		{
			name: "a wrong count does not swallow the next hunk",
			lines: []string{
				"--- a/f", "+++ b/f", "@@ -1,9 +1,9 @@", "-a", "@@ -20 +20 @@", "-b", "+c",
			},
			wantKinds: "HHHDHDA",
			wantHunks: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := parseDiff("f", strings.Join(tt.lines, "\n"))
			if result.Binary {
				t.Fatal("text diff was reported as binary")
			}
			if got := diffKinds(result); got != tt.wantKinds {
				t.Errorf("kinds = %s, want %s", got, tt.wantKinds)
			}
			if len(result.Hunks) != tt.wantHunks {
				t.Errorf("got %d hunks, want %d", len(result.Hunks), tt.wantHunks)
			}
			for _, hunk := range result.Hunks {
				if result.Lines[hunk.StartLine].Content != hunk.Header {
					t.Errorf("StartLine %d is %q, want %q", hunk.StartLine, result.Lines[hunk.StartLine].Content, hunk.Header)
				}
			}
		})
	}
}

// TestFileDiffsWithDeceptiveContent runs real git over both call sites: text
// that mentions "Binary files" stays a text diff.
func TestFileDiffsWithDeceptiveContent(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	root := initRepo(t)
	commitFile(t, root, "q.sql", "-- drop it\nkeep\n", "add q")
	content := "keep\n++ added\nBinary files a and b differ\n"
	for _, name := range []string{"q.sql", "untracked.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	tracked, err := GetFileDiff(root, "q.sql", DiffModeUnstaged)
	if err != nil || tracked.Error != "" || tracked.Binary {
		t.Fatalf("GetFileDiff = %+v, %v; want a text diff", tracked, err)
	}
	if tracked.AddedLines() != 2 || tracked.DeletedLines() != 1 {
		t.Errorf("tracked: +%d -%d, want +2 -1", tracked.AddedLines(), tracked.DeletedLines())
	}

	untracked, err := GetUntrackedFileContent(root, "untracked.txt")
	if err != nil || untracked.Error != "" || untracked.Binary {
		t.Fatalf("GetUntrackedFileContent = %+v, %v; want a text diff", untracked, err)
	}
	if untracked.AddedLines() != 3 {
		t.Errorf("untracked: +%d, want +3", untracked.AddedLines())
	}
}

// TestGetFileDiffRealBinary covers both spellings of git's binary notice: the
// ordinary one and the one in the combined diff of a conflicted file.
func TestGetFileDiffRealBinary(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	root := initRepo(t)
	commitFile(t, root, "blob", "base\x00", "add blob")
	runGit(t, root, "checkout", "-b", "feature")
	commitFile(t, root, "blob", "feature\x00", "feature blob")
	runGit(t, root, "checkout", "main")

	assertBinary := func(when string) {
		t.Helper()
		result, err := GetFileDiff(root, "blob", DiffModeUnstaged)
		if err != nil || result.Error != "" {
			t.Fatalf("%s: GetFileDiff = %+v, %v", when, result, err)
		}
		if !result.Binary || len(result.Lines) != 0 {
			t.Fatalf("%s: Binary = %v with %d lines, want a binary result", when, result.Binary, len(result.Lines))
		}
	}

	if err := os.WriteFile(filepath.Join(root, "blob"), []byte("main\x00"), 0o600); err != nil {
		t.Fatalf("write blob: %v", err)
	}
	assertBinary("modified")

	runGit(t, root, "commit", "-am", "main blob")
	if err := MergeWorkspaceBranch(context.Background(), root, "feature"); !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("setup: got %v, want a conflict", err)
	}
	assertBinary("conflicted")
}

// TestGetFileDiffRealCombinedDiff checks the counting against git's own
// combined diff rather than a transcription of one.
func TestGetFileDiffRealCombinedDiff(t *testing.T) {
	t.Parallel()
	skipIfNoGit(t)
	root := initRepo(t)
	commitFile(t, root, "s.txt", "base\n", "add s")
	runGit(t, root, "checkout", "-b", "feature")
	commitFile(t, root, "s.txt", "A\n-- q", "feature s")
	runGit(t, root, "checkout", "main")
	commitFile(t, root, "s.txt", "M\n\nk", "main s")
	if err := MergeWorkspaceBranch(context.Background(), root, "feature"); !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("setup: got %v, want a conflict", err)
	}
	if err := os.WriteFile(filepath.Join(root, "s.txt"), []byte("M\n+plus\nend"), 0o600); err != nil {
		t.Fatalf("write s.txt: %v", err)
	}

	result, err := GetFileDiff(root, "s.txt", DiffModeUnstaged)
	if err != nil || result.Error != "" {
		t.Fatalf("GetFileDiff = %+v, %v", result, err)
	}
	// Four file headers, the @@@ line, then two lines only in feature, one
	// taken from main, two only in main, and two in neither.
	if got, want := diffKinds(result), "HHHHHDDADDAA"; got != want {
		t.Fatalf("kinds = %s, want %s for:\n%s", got, want, result.Content)
	}
}
