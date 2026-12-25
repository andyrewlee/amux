package e2e

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/andyrewlee/amux/internal/testutil"
	"github.com/andyrewlee/amux/internal/tmux"
)

func TestMultiInstanceOrphanGCDoesNotKillNewWorkspace(t *testing.T) {
	skipIfNoGit(t)
	skipIfNoTmux(t)

	repo := initRepo(t)
	server := fmt.Sprintf("amux-e2e-%d", time.Now().UnixNano())
	defer killTmuxServer(t, server)

	homeA := t.TempDir()
	homeB := t.TempDir()
	writeRegistry(t, homeA, repo)
	writeRegistry(t, homeB, repo)
	writeConfig(t, homeA, false)
	writeConfig(t, homeB, false)

	binDirA := writeStubAssistant(t, homeA, "claude")
	binDirB := writeStubAssistant(t, homeB, "claude")

	envA := append(sessionEnv(binDirA, server), "AMUX_TMUX_SYNC_INTERVAL=1s")
	envB := append(sessionEnv(binDirB, server), "AMUX_TMUX_SYNC_INTERVAL=1s")

	sessionB, cleanupB, err := StartPTYSession(t, PTYOptions{
		Home: homeB,
		Env:  envB,
	})
	if err != nil {
		t.Fatalf("start session B: %v", err)
	}
	defer cleanupB()

	waitForUIContains(t, sessionB, filepath.Base(repo), testutil.FinishTimeout)

	sessionA, cleanupA, err := StartPTYSession(t, PTYOptions{
		Home: homeA,
		Env:  envA,
	})
	if err != nil {
		t.Fatalf("start session A: %v", err)
	}
	defer cleanupA()

	waitForUIContains(t, sessionA, filepath.Base(repo), testutil.FinishTimeout)

	opts := tmux.Options{ServerName: server, ConfigPath: "/dev/null"}
	createWorkspaceWithAgent(t, sessionA, "feature-gc", opts, testutil.FinishTimeout)
	waitForUIContains(t, sessionA, "claude", testutil.FinishTimeout)
	assertAgentSessionsStayLive(t, opts, 8*time.Second)
}
