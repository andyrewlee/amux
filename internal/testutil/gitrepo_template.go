package testutil

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// A repo template is an in-memory copy of a freshly initialized repository.
// Writing one out costs a few dozen small files and one git process, where
// building the repository costs five processes; internal/git asks for hundreds.
//
// The copies share nothing: every file is written from bytes, so there are no
// hard links, no alternates and no template directory to clean up.
type repoTemplate struct {
	mu    sync.Mutex // held while building, so parallel first callers build once
	files []templateFile
}

type templateFile struct {
	path string // slash-separated, relative to the repository root
	mode fs.FileMode
	data []byte // nil for a directory
}

var (
	repoTemplatesMu sync.Mutex
	repoTemplates   = map[string]*repoTemplate{}
)

// repoTemplateFor returns the template for branch under the current
// environment. git reads its config from HOME and XDG_CONFIG_HOME, and GIT_*
// overrides it, so a test that points those elsewhere gets a repository built
// under its own settings and cannot pass them on to other tests.
func repoTemplateFor(branch string) *repoTemplate {
	key := []string{branch}
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GIT_") || strings.HasPrefix(kv, "HOME=") || strings.HasPrefix(kv, "XDG_CONFIG_HOME=") {
			key = append(key, kv)
		}
	}
	id := strings.Join(key, "\x00")

	repoTemplatesMu.Lock()
	defer repoTemplatesMu.Unlock()
	tmpl := repoTemplates[id]
	if tmpl == nil {
		tmpl = &repoTemplate{}
		repoTemplates[id] = tmpl
	}
	return tmpl
}

// materialize fills the empty directory root with a repository. The first call
// for a template builds it with git and keeps a copy; build may fail the test,
// in which case the next caller builds again.
func (r *repoTemplate) materialize(t gitTB, root string, build func()) {
	t.Helper()
	files := func() []templateFile {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.files != nil {
			return r.files
		}
		build()
		files, err := readTemplate(root)
		if err != nil {
			t.Fatalf("read repo template: %v", err)
		}
		r.files = files
		return nil // root already holds the repository just built
	}()
	if files == nil {
		return
	}
	for _, f := range files {
		if err := f.writeTo(root); err != nil {
			t.Fatalf("copy repo template: %v", err)
		}
	}
	// The copied index records the template's inode numbers and times, which
	// git reads as a possibly modified worktree. Refreshing makes it as clean
	// as the one `git commit` leaves.
	RunGit(t, root, "update-index", "--refresh")
}

func readTemplate(root string) ([]templateFile, error) {
	var files []templateFile
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		f := templateFile{path: filepath.ToSlash(rel), mode: info.Mode()}
		if !d.IsDir() {
			if f.data, err = os.ReadFile(path); err != nil {
				return err
			}
		}
		files = append(files, f)
		return nil
	})
	return files, err
}

func (f templateFile) writeTo(root string) error {
	path := filepath.Join(root, filepath.FromSlash(f.path))
	if f.mode.IsDir() {
		return os.Mkdir(path, f.mode.Perm())
	}
	return os.WriteFile(path, f.data, f.mode.Perm())
}
