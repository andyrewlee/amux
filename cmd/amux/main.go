//go:build !windows

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"runtime/pprof"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"

	"github.com/andyrewlee/amux/internal/app"
	"github.com/andyrewlee/amux/internal/config"
	"github.com/andyrewlee/amux/internal/logging"
	"github.com/andyrewlee/amux/internal/panelaunch"
	"github.com/andyrewlee/amux/internal/pprofhttp"
	"github.com/andyrewlee/amux/internal/safego"
)

// Version info set by GoReleaser via ldflags
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// releaseModuleVersion matches only a clean module release tag — what `go
// install module@latest` records in build info. Pseudo-versions
// (vX.Y.Z-0.yyyymmddhhmmss-shorthash, "+dirty") and "(devel)" — what a plain
// `go build` inside the repo produces — must stay "dev" so local builds keep
// the debug surface and updater exclusion.
var releaseModuleVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// effectiveVersion resolves the version every consumer sees. Release builds
// stamp `version` via ldflags; `go install module@latest` leaves the "dev"
// default but records the real module version in the binary's build info —
// recover it so those builds can self-update and skip the dev-only debug
// surface (signalDebugEnabled keys off "dev").
func effectiveVersion(stamp string) string {
	if stamp != "" && stamp != "dev" {
		return stamp
	}
	if info, ok := debug.ReadBuildInfo(); ok && info != nil {
		if v := info.Main.Version; releaseModuleVersion.MatchString(v) {
			return v
		}
	}
	return "dev"
}

func main() {
	version = effectiveVersion(version)
	args := os.Args[1:]

	// Private pane-launch bootstrap: the same executable consumes or discards
	// launch payloads inside managed panes. It must run before every public
	// gate — a pane has no TTY on stdin, and a helper invocation must never
	// initialize the TUI, logging, or config.
	if handled, code := panelaunch.HandleInvocation(args); handled {
		os.Exit(code)
	}

	// Program Status Protocol surface: the pane tap helper, `amux report`,
	// and `amux wait`. Same no-TTY rule as the pane-launch bootstrap, so it
	// also runs before any interactive gate.
	if handled, code := HandleStatusCLI(args); handled {
		os.Exit(code)
	}

	// Agent-facing surface (Phase B): `amux --skill`, `amux agent ls`,
	// `amux send`. Headless like the status verbs — a hosted agent or a
	// supervising script drives amux without a TTY.
	if handled, code := HandleAgentCLI(args); handled {
		os.Exit(code)
	}

	// Project-facing surface: `amux project ls`, `amux project rename`.
	// Headless; bootstraps the registry and workspace metadata, not the TUI.
	if handled, code := HandleProjectCLI(args); handled {
		os.Exit(code)
	}

	if isHelpInvocation(args) {
		printHelpSummary(os.Stdout)
		os.Exit(0)
	}

	if isVersionInvocation(args) {
		fmt.Printf("amux %s (commit: %s, built: %s)\n", version, commit, date)
		os.Exit(0)
	}

	if len(args) > 0 {
		fmt.Fprintln(os.Stderr, unsupportedInvocationMessage(args[0]))
		os.Exit(2)
	}

	if !shouldLaunchTUI(
		term.IsTerminal(os.Stdin.Fd()),
		term.IsTerminal(os.Stdout.Fd()),
		term.IsTerminal(os.Stderr.Fd()),
	) {
		fmt.Fprintln(os.Stderr, nonInteractiveMessage())
		os.Exit(1)
	}

	runTUI()
}

func isVersionInvocation(args []string) bool {
	return len(args) == 1 && (args[0] == "--version" || args[0] == "-v")
}

func shouldLaunchTUI(stdinIsTTY, stdoutIsTTY, stderrIsTTY bool) bool {
	return stdinIsTTY && stdoutIsTTY && stderrIsTTY
}

func unsupportedInvocationMessage(arg string) string {
	if arg == "tui" {
		return "run `amux` directly to start the terminal UI."
	}
	return fmt.Sprintf("unexpected argument %q. Run `amux` to start the terminal UI, `amux --help`, `amux --version`, `amux --skill`, or a status/agent/project verb (`amux report`, `amux wait`, `amux agent ls`, `amux send`, `amux project ls`, `amux project rename`).", arg)
}

func nonInteractiveMessage() string {
	return "amux starts an interactive terminal UI and requires stdin, stdout, and stderr to be TTYs."
}

func runTUI() {
	dataDir, err := config.DataDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "amux: %v\n", err)
		os.Exit(1)
	}

	// Initialize logging
	logDir := filepath.Join(dataDir, "logs")
	logLevel := logging.LevelInfo
	if raw := strings.TrimSpace(os.Getenv("AMUX_LOG_LEVEL")); raw != "" {
		if lvl, ok := logging.ParseLevel(raw); ok {
			logLevel = lvl
		} else {
			fmt.Fprintf(os.Stderr, "Warning: unrecognized AMUX_LOG_LEVEL %q — using info\n", raw)
		}
	}
	if err := logging.Initialize(logDir, logLevel); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not initialize logging: %v\n", err)
	}
	defer logging.Close()

	// Publish a stable pane launcher: dev workflows (git clean, rebuild to a
	// new path) can delete the running binary's file, and every pane spawned
	// afterwards would otherwise die before its first attach, surfacing only
	// as tmux's "can't find session". Best effort — on failure pane launches
	// keep the old single-path behavior.
	if err := panelaunch.EnsureStableLauncher(filepath.Join(dataDir, "var")); err != nil {
		logging.Warn("stable pane launcher not installed: %v", err)
	}

	// Sweep stale test/e2e tmux sockets off the launch-critical path: each stale
	// socket costs a blocking net.Dial (75ms timeout), so run the janitor in a
	// panic-safe background goroutine instead of before app.New/p.Run. Cleanup
	// still happens, just not before first paint.
	safego.Go("tmux_socket_janitor", cleanupStaleTestTmuxSockets)

	// Reclaim expired pane-launch payloads left behind by killed/interrupted
	// parents. The five-minute budget bounds consumability, not deletion:
	// attempts orphaned after this amux's last shutdown linger until some
	// later startup sweeps them.
	safego.Go("pane_launch_sweep", func() {
		panelaunch.SweepExpired(os.TempDir(), time.Now(), func(format string, args ...any) {
			logging.Warn(format, args...)
		})
	})

	logging.Info("Starting amux")

	startSignalDebug()

	a, err := app.New(version, commit, date)
	if err != nil {
		logging.Error("Failed to initialize app: %v", err)
		fmt.Fprintf(os.Stderr, "Error initializing app: %v\n", err)
		os.Exit(1)
	}
	startPprof()

	p := tea.NewProgram(
		a,
		tea.WithFilter(mouseEventFilter),
	)
	a.SetMsgSender(p.Send)

	if _, err := p.Run(); err != nil {
		logging.Error("App exited with error: %v", err)
		fmt.Fprintf(os.Stderr, "Error running app: %v\n", err)
		a.CleanupTmuxOnExit()
		a.Shutdown()
		os.Exit(1)
	}
	a.CleanupTmuxOnExit()
	a.Shutdown()

	logging.Info("amux shutdown complete")
}

var (
	lastMouseMotionEvent   time.Time
	lastMouseWheelEvent    time.Time
	lastMouseX, lastMouseY int
)

func mouseEventFilter(m tea.Model, msg tea.Msg) tea.Msg {
	switch msg := msg.(type) {
	case tea.MouseMotionMsg:
		// Always allow if position changed
		if msg.X != lastMouseX || msg.Y != lastMouseY {
			lastMouseX = msg.X
			lastMouseY = msg.Y
			lastMouseMotionEvent = time.Now()
			return msg
		}
		// Same position - apply time throttle
		now := time.Now()
		if now.Sub(lastMouseMotionEvent) < 15*time.Millisecond {
			return nil
		}
		lastMouseMotionEvent = now
	case tea.MouseWheelMsg:
		now := time.Now()
		if now.Sub(lastMouseWheelEvent) < 15*time.Millisecond {
			return nil
		}
		lastMouseWheelEvent = now
	}
	return msg
}

func startPprof() {
	addr, ok, warning := pprofhttp.AddrFromEnvValue(os.Getenv("AMUX_PPROF"))
	if warning != "" {
		logging.Warn("pprof: %s", warning)
	}
	if !ok {
		return
	}
	server := pprofhttp.NewServer(addr)

	safego.Go("pprof", func() {
		logging.Info("pprof listening on %s", addr)
		if err := server.ListenAndServe(); err != nil {
			logging.Warn("pprof server stopped: %v", err)
		}
	})
}

// signalDebugEnabled reports whether the SIGUSR1 goroutine-dump handler should
// be registered: only in dev builds or when AMUX_DEBUG_SIGNALS is explicitly
// set. A release binary must not grow a signal-driven dump surface silently.
func signalDebugEnabled(ver string) bool {
	return ver == "dev" || strings.TrimSpace(os.Getenv("AMUX_DEBUG_SIGNALS")) != ""
}

// startSignalDebug registers a SIGUSR1 handler for debug goroutine dumps.
// The goroutine and signal handler intentionally live for the process lifetime
// since this is only active in dev builds or when AMUX_DEBUG_SIGNALS is set.
func startSignalDebug() {
	if !signalDebugEnabled(version) {
		return
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGUSR1)
	safego.Go("signal-debug", func() {
		for range ch {
			var buf bytes.Buffer
			if err := pprof.Lookup("goroutine").WriteTo(&buf, 2); err != nil {
				logging.Warn("Failed to write goroutine dump: %v", err)
				continue
			}
			logging.Warn("GOROUTINE DUMP\n%s", buf.String())
		}
	})
}
