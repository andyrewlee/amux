package git

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// LargeFileSizeThreshold is the size above which files are considered "large"
	LargeFileSizeThreshold = 2 * 1024 * 1024 // 2MB
	diffTimeout            = 15 * time.Second
)

// DiffLineKind represents the type of a diff line
type DiffLineKind int

const (
	DiffLineContext DiffLineKind = iota // Unchanged context line
	DiffLineAdd                         // Added line (green)
	DiffLineDelete                      // Deleted line (red)
	DiffLineHeader                      // File/hunk header
)

// DiffLine represents a single line in a diff
type DiffLine struct {
	Kind    DiffLineKind
	Content string
}

// Hunk represents a single hunk in a diff
type Hunk struct {
	OldStart  int    // Starting line in old file
	OldCount  int    // Number of lines in old file
	NewStart  int    // Starting line in new file
	NewCount  int    // Number of lines in new file
	StartLine int    // Line index in rendered output (for navigation)
	Header    string // The full @@ line
}

// DiffResult holds parsed diff information for a single file
type DiffResult struct {
	Path    string     // File path
	Content string     // Raw diff content
	Hunks   []Hunk     // Parsed hunks for navigation
	Lines   []DiffLine // Parsed lines for rendering
	Binary  bool       // True if this is a binary file
	Large   bool       // True if the file is too large to display
	Empty   bool       // True if there are no changes
	Error   string     // Error message if diff failed
}

// hunkPattern matches unified diff hunk headers
// @@ -OLD_START,OLD_COUNT +NEW_START,NEW_COUNT @@ optional context
var hunkPattern = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(.*)$`)

// GetFileDiff returns the diff for a specific file
func GetFileDiff(repoPath, path string, mode DiffMode) (*DiffResult, error) {
	var args []string

	switch mode {
	case DiffModeStaged:
		args = []string{"diff", "--cached", "--no-color", "--no-ext-diff", "--no-textconv", "-U3", "--", path}
	case DiffModeUnstaged:
		args = []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "-U3", "--", path}
	default:
		args = []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "-U3", "--", path}
	}

	ctx, cancel := context.WithTimeout(context.Background(), diffTimeout)
	defer cancel()
	output, err := RunGitCtx(ctx, repoPath, args...)
	if err != nil {
		return &DiffResult{
			Path:  path,
			Error: err.Error(),
		}, nil
	}

	return parseDiff(path, output), nil
}

// GetUntrackedFileContent returns the content of an untracked file formatted as a diff
func GetUntrackedFileContent(repoPath, path string) (*DiffResult, error) {
	// A repo-shipped untracked symlink (or FIFO/device/other non-regular
	// file) renders its target's bytes — display-only disclosure of any
	// user-readable path. Guard the same way countUntrackedLines does:
	// Lstat the repo-relative path under an os.Root (containment enforced,
	// so a hostile porcelain path cannot escape) and require a regular file
	// before handing git a filesystem path --no-index will follow.
	// A repo-shipped untracked symlink (or FIFO/device/other non-regular
	// file) renders its target's bytes — display-only disclosure of any
	// user-readable path. Guard the same way countUntrackedLines does:
	// Lstat the repo-relative path under an os.Root (containment enforced,
	// so a hostile porcelain path cannot escape) and require a regular file
	// before handing git a filesystem path --no-index will follow.
	root, err := os.OpenRoot(repoPath)
	if err != nil {
		return &DiffResult{Path: path, Error: err.Error()}, nil
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(filepath.FromSlash(path))
	if err != nil || !info.Mode().IsRegular() {
		return &DiffResult{Path: path, Error: "not a regular file"}, nil
	}

	fullPath := repoPath + "/" + path

	// Use RunGitAllowFailureCtx since --no-index returns exit code 1 when differences exist
	ctx, cancel := context.WithTimeout(context.Background(), diffTimeout)
	defer cancel()
	output, err := RunGitAllowFailureCtx(ctx, repoPath, "diff", "--no-index", "--no-color", "--no-ext-diff", "--no-textconv", "--", "/dev/null", fullPath)
	if err != nil {
		return &DiffResult{
			Path:  path,
			Error: err.Error(),
		}, nil
	}

	return parseDiff(path, output), nil
}

// parseDiff parses unified diff output into a DiffResult
func parseDiff(path, content string) *DiffResult {
	result := &DiffResult{
		Path:    path,
		Content: content,
		Hunks:   []Hunk{},
		Lines:   []DiffLine{},
		Empty:   content == "",
	}

	if content == "" {
		return result
	}

	// Check for large file
	if len(content) > LargeFileSizeThreshold {
		result.Large = true
		return result
	}

	var body hunkBody
	for lineIdx, line := range strings.Split(content, "\n") {
		// The hunk body is asked first: its lines are file content, and content
		// can look like anything, including a file header or a binary notice.
		if kind, ok := body.next(line); ok {
			result.Lines = append(result.Lines, DiffLine{Kind: kind, Content: line})
			continue
		}

		if isBinaryNotice(line) {
			result.Binary = true
			result.Hunks = []Hunk{}
			result.Lines = []DiffLine{}
			return result
		}

		diffLine := DiffLine{Kind: DiffLineContext, Content: line}
		if strings.HasPrefix(line, "@@") {
			diffLine.Kind = DiffLineHeader
			body = newHunkBody(line)
			if hunk, ok := parseHunkHeader(line); ok {
				hunk.StartLine = lineIdx
				result.Hunks = append(result.Hunks, hunk)
			}
		} else if isFileHeader(line) {
			diffLine.Kind = DiffLineHeader
		}
		result.Lines = append(result.Lines, diffLine)
	}

	return result
}

// parseHunkHeader parses a two-way hunk header. Combined diff headers (`@@@`)
// have several old ranges, which Hunk cannot represent, so they do not match.
func parseHunkHeader(line string) (Hunk, bool) {
	matches := hunkPattern.FindStringSubmatch(line)
	if matches == nil {
		return Hunk{}, false
	}
	hunk := Hunk{Header: line, OldCount: 1, NewCount: 1}
	hunk.OldStart, _ = strconv.Atoi(matches[1])
	if matches[2] != "" {
		hunk.OldCount, _ = strconv.Atoi(matches[2])
	}
	hunk.NewStart, _ = strconv.Atoi(matches[3])
	if matches[4] != "" {
		hunk.NewCount, _ = strconv.Atoi(matches[4])
	}
	return hunk, true
}

// isBinaryNotice reports whether a line outside any hunk is git's stand-in for
// a binary file's diff: "Binary files a/x and b/x differ", or just "Binary
// files differ" in a combined diff.
func isBinaryNotice(line string) bool {
	return strings.HasPrefix(line, "Binary files ") && strings.HasSuffix(line, " differ")
}

// fileHeaderPrefixes start the lines git prints before a file's first hunk.
var fileHeaderPrefixes = []string{
	"diff ", "index ", "---", "+++",
	"new file", "deleted file", "old mode", "new mode",
	"similarity index", "rename from", "rename to", "copy from", "copy to",
}

// isFileHeader reports whether a line outside any hunk is a file header.
func isFileHeader(line string) bool {
	for _, prefix := range fileHeaderPrefixes {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

// hunkBody counts down the lines a hunk header announced, which is the only way
// to tell a hunk's content from the headers that follow it: a deleted "-- x"
// and an added "++ x" are spelled exactly like file headers.
//
// The zero value is "not in a hunk". old has one entry per parent, because the
// combined diff git prints for an unmerged file starts every line with one
// marker column per parent instead of a single one.
type hunkBody struct {
	old []int
	new int
}

// newHunkBody reads the counts from a hunk header: `@@ -1,3 +1,4 @@`, or with N
// parents N+1 at-signs and N old ranges, `@@@ -1,3 -1,2 +1,4 @@@`. A header it
// cannot read opens no hunk.
func newHunkBody(header string) hunkBody {
	rest := strings.TrimLeft(header, "@")
	parents := len(header) - len(rest) - 1
	ranges := strings.Fields(rest)
	if parents < 1 || len(ranges) <= parents {
		return hunkBody{}
	}
	body := hunkBody{old: make([]int, parents)}
	for i, r := range ranges[:parents] {
		body.old[i] = rangeCount(r)
	}
	body.new = rangeCount(ranges[parents])
	return body
}

// rangeCount returns the line count of a hunk range such as "-1,3"; git omits a
// count of one.
func rangeCount(r string) int {
	_, count, found := strings.Cut(r, ",")
	if !found {
		return 1
	}
	n, _ := strconv.Atoi(count)
	return n
}

// next classifies line as the next one of the hunk. It returns false once the
// hunk is complete, or at a line that cannot belong to one, so a header whose
// counts are wrong costs the rest of that hunk and not the rest of the diff.
func (h *hunkBody) next(line string) (DiffLineKind, bool) {
	if !h.open() {
		return DiffLineContext, false
	}
	// "\ No newline at end of file" annotates the line above it and is not
	// counted. After a hunk's last line it falls outside, as context as well.
	if strings.HasPrefix(line, `\`) {
		return DiffLineContext, true
	}

	// diff.suppressBlankEmpty prints a blank context line with no marker at
	// all, so columns missing from a short line read as spaces.
	columns := line[:min(len(line), len(h.old))]
	if strings.Trim(columns, " +-") != "" {
		*h = hunkBody{}
		return DiffLineContext, false
	}
	marker := func(parent int) byte {
		if parent < len(columns) {
			return columns[parent]
		}
		return ' '
	}

	// A deleted line exists only in the parents marked '-'. Any other line is
	// in the result, and in every parent not marked '+'.
	inParent, kind := byte(' '), DiffLineContext
	switch {
	case strings.Contains(columns, "-"):
		inParent, kind = '-', DiffLineDelete
	case strings.Contains(columns, "+"):
		kind = DiffLineAdd
	}
	if kind != DiffLineDelete {
		h.new--
	}
	for i := range h.old {
		if marker(i) == inParent {
			h.old[i]--
		}
	}
	return kind, true
}

// open reports whether the header announced lines that have not been seen yet.
func (h *hunkBody) open() bool {
	if h.new > 0 {
		return true
	}
	for _, n := range h.old {
		if n > 0 {
			return true
		}
	}
	return false
}

// HunkCount returns the number of hunks in the diff
func (d *DiffResult) HunkCount() int {
	return len(d.Hunks)
}

// AddedLines returns the count of added lines
func (d *DiffResult) AddedLines() int {
	count := 0
	for _, line := range d.Lines {
		if line.Kind == DiffLineAdd {
			count++
		}
	}
	return count
}

// DeletedLines returns the count of deleted lines
func (d *DiffResult) DeletedLines() int {
	count := 0
	for _, line := range d.Lines {
		if line.Kind == DiffLineDelete {
			count++
		}
	}
	return count
}
