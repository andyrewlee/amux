package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/data"
	"github.com/andyrewlee/amux/internal/tmux"
)

func TestTmuxPersistenceKeepsSessions(t *testing.T) {
	skipIfNoGit(t)
	skipIfNoTmux(t)

	home := t.TempDir()
	repo := initRepo(t)
	writeRegistry(t, home, repo)
	binDir := writeStubAssistant(t, home, "claude")
	server := fmt.Sprintf("amux-e2e-%d", time.Now().UnixNano())
	opts := tmux.Options{ServerName: server, ConfigPath: "/dev/null"}
	defer killTmuxServer(t, server)

	env := sessionEnv(binDir, server)
	session, cleanup, err := StartPTYSession(t, PTYOptions{
		Home: home,
		Env:  env,
	})
	if err != nil {
		t.Fatalf("start session: %v", err)
	}
	defer cleanup()

	waitForUIContains(t, session, filepath.Base(repo), persistenceTimeout)
	activatePrimaryWorkspace(t, session)
	waitForUIContains(t, session, "[New agent]", persistenceTimeout)
	createAgentTab(t, session)
	waitForUIContains(t, session, "claude", persistenceTimeout)

	waitForSessionTypes(t, opts, map[string]bool{"agent": true, "terminal": true}, persistenceTimeout)

	quitApp(t, session)
	if err := session.WaitForExit(persistenceTimeout); err != nil {
		t.Fatalf("waiting for exit: %v", err)
	}

	waitForSessionTypes(t, opts, map[string]bool{"agent": true, "terminal": true}, persistenceTimeout)

	restart, restartCleanup, err := StartPTYSession(t, PTYOptions{
		Home: home,
		Env:  env,
	})
	if err != nil {
		t.Fatalf("restart session: %v", err)
	}
	defer restartCleanup()

	waitForUIContains(t, restart, filepath.Base(repo), persistenceTimeout)
	activatePrimaryWorkspace(t, restart)
	waitForUIContains(t, restart, "claude", persistenceTimeout)
	quitApp(t, restart)
	if err := restart.WaitForExit(persistenceTimeout); err != nil {
		t.Fatalf("waiting for restart exit: %v", err)
	}
}

func activatePrimaryWorkspace(t *testing.T, session *PTYSession) {
	t.Helper()
	if err := session.SendString("j"); err != nil {
		t.Fatalf("send j: %v", err)
	}
	if err := session.SendString("\r"); err != nil {
		t.Fatalf("send enter: %v", err)
	}
}

func createAgentTab(t *testing.T, session *PTYSession) {
	t.Helper()
	sendPrefixSequence(t, session, "t", "a")
	waitForUIContains(t, session, "New Agent", persistenceTimeout)
	if err := session.SendString("\r"); err != nil {
		t.Fatalf("select agent: %v", err)
	}
}

func quitApp(t *testing.T, session *PTYSession) {
	t.Helper()
	sendPrefixCommand(t, session, "q")
	waitForUIContains(t, session, "Quit AMUX", persistenceTimeout)
	// One write for select+confirm: both bytes land on the dialog, so Enter
	// can't confirm the default before "h" moves the cursor to Yes.
	if err := session.SendString("h\r"); err != nil {
		t.Fatalf("confirm quit: %v", err)
	}
}

func sendPrefixCommand(t *testing.T, session *PTYSession, cmd string) {
	t.Helper()
	if err := session.SendBytes([]byte{0}); err != nil {
		t.Fatalf("send prefix: %v", err)
	}
	waitForPrefixPalette(t, session)
	if err := session.SendString(cmd); err != nil {
		t.Fatalf("send command %q: %v", cmd, err)
	}
}

func sendPrefixSequence(t *testing.T, session *PTYSession, keys ...string) {
	t.Helper()
	if err := session.SendBytes([]byte{0}); err != nil {
		t.Fatalf("send prefix: %v", err)
	}
	// Once armed, prefix mode stays armed for the rest of the sequence — the
	// wait only needs to happen after the leader byte, not between keys.
	waitForPrefixPalette(t, session)
	for _, key := range keys {
		if err := session.SendString(key); err != nil {
			t.Fatalf("send command key %q: %v", key, err)
		}
		time.Sleep(prefixInterKeyDelay)
	}
}

func writeRegistry(t *testing.T, home, repo string) {
	t.Helper()
	registryPath := filepath.Join(home, ".amux", "projects.json")
	registry := data.NewRegistry(registryPath)
	if err := registry.AddProject(repo); err != nil {
		t.Fatalf("add project: %v", err)
	}
}

// writeConfig creates an empty config file. The persistence parameter is ignored
// since sessions are always persisted now.
func writeConfig(t *testing.T, home string, _ bool) {
	t.Helper()
	configPath := filepath.Join(home, ".amux", "config.json")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	payload := map[string]any{
		"ui": map[string]any{},
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(configPath, data, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

func writeStubAssistant(t *testing.T, home, name string) string {
	t.Helper()
	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	scriptPath := filepath.Join(binDir, name)
	script := "#!/bin/sh\nsleep 1000\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write stub assistant: %v", err)
	}
	return binDir
}

func sessionEnv(binDir, server string) []string {
	path := os.Getenv("PATH")
	if path == "" {
		path = "/usr/bin:/bin"
	}
	return []string{
		"PATH=" + binDir + string(os.PathListSeparator) + path,
		"AMUX_TMUX_SERVER=" + server,
		"AMUX_TMUX_CONFIG=/dev/null",
		"SHELL=/bin/sh",
	}
}

func initRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "main")
	runGit(t, repo, "config", "user.email", "amux@example.com")
	runGit(t, repo, "config", "user.name", "amux")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("ok\n"), 0o644); err != nil {
		t.Fatalf("write readme: %v", err)
	}
	runGit(t, repo, "add", "README.md")
	runGit(t, repo, "commit", "-m", "init")
	return repo
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = stripTestEnv(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, string(out))
	}
}

func skipIfNoGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

func skipIfNoTmux(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	ensureTmuxServer(t)
}

func ensureTmuxServer(t *testing.T) {
	t.Helper()
	server := fmt.Sprintf("amux-e2e-check-%d", time.Now().UnixNano())
	args := []string{"-L", server, "-f", "/dev/null", "new-session", "-d", "-s", "_keepalive", "sleep", "300"}
	cmd := exec.Command("tmux", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Skipf("tmux server socket unavailable: %v\n%s", err, out)
	}
	args = []string{"-L", server, "-f", "/dev/null", "set-option", "-s", "exit-empty", "off"}
	cmd = exec.Command("tmux", args...)
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Skipf("tmux server option unavailable: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		killTmuxServer(t, server)
	})
	args = []string{"-L", server, "-f", "/dev/null", "show-options", "-g"}
	cmd = exec.Command("tmux", args...)
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Skipf("tmux server socket unreachable: %v\n%s", err, out)
	}
	args = []string{"-L", server, "-f", "/dev/null", "kill-session", "-t", "_keepalive"}
	cmd = exec.Command("tmux", args...)
	_ = cmd.Run()
}

func killTmuxServer(t *testing.T, server string) {
	t.Helper()
	cmd := exec.Command("tmux", "-L", server, "kill-server")
	_ = cmd.Run()
}
