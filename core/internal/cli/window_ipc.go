package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	beamruntime "github.com/eyadsibai/beam-tv/core/internal/shared/runtime"
)

// OpenWindow runs the app's native compatibility entry, a link to the Beam binary
// beside shell.qml. Ordinary users open the same app with beam remote --window.
func OpenWindow(args []string) int {
	if len(args) == 0 || len(args) > 2 || args[0] != "remote" && args[0] != "cast" ||
		len(args) == 2 && args[1] != "--toggle" && args[1] != "--check" {
		fmt.Fprintln(os.Stderr, "usage: open-window <remote|cast> [--toggle | --check]")
		return 2
	}
	if runtime.GOOS == "darwin" {
		fmt.Fprintln(os.Stderr, "beam: on a Mac, the remote and the caster are in the Mac app (Beam, in the menu bar)")
		return 1
	}
	if filepath.Base(os.Args[0]) == "beam-core" {
		// The multi-call compatibility command uses the ordinary app discovery,
		// since beam-core itself is not located alongside the app's QML.
		b := &beam{stdout: os.Stdout, stderr: os.Stderr, executable: executablePath(), startedAs: invocationPath()}
		return b.openWindow(context.Background(), args[0], args[1:])
	}
	entry, err := exec.LookPath(os.Args[0])
	if err == nil {
		var dir string
		dir, err = filepath.EvalSymlinks(filepath.Dir(entry))
		if err == nil {
			dir, err = filepath.Abs(dir)
		}
		if err == nil && hasWindowApp(dir) {
			return launchWindow(context.Background(), dir, args[0], args[1:], os.Environ(), windowToolBin(dir, invocationPath(), executablePath()), os.Stdout, os.Stderr)
		}
	}
	fmt.Fprintln(os.Stderr, "beam: the remote app isn't installed (share/beam-tv/apps/linux); update or reinstall Beam")
	return 5
}

func launchWindow(ctx context.Context, dir, window string, args, env []string, toolBin string, stdout, stderr io.Writer) int {
	qs, err := exec.LookPath("qs")
	if err != nil {
		qs, err = exec.LookPath("quickshell")
	}
	if err != nil {
		fmt.Fprintf(stderr, "beam: the %s window needs Quickshell (the qs command); install it from your distribution (Arch: pacman -S quickshell)\n", window)
		return 4
	}
	call := "open"
	if len(args) == 1 {
		if args[0] == "--check" {
			fmt.Fprintf(stdout, "the %s window opens with %s\n", window, qs)
			return 0
		}
		call = "toggle"
	}
	// An IPC command has a deadline even if the desktop is wedged. The first call
	// distinguishes no copy (Quickshell's exit 255) from one which didn't answer.
	command := func(ctx context.Context, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, qs, args...)
		cmd.Env = env
		return cmd
	}
	ask := func(call string) int {
		attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		err := command(attempt, "-p", dir, "ipc", "call", "beam", call, window).Run()
		if err == nil {
			return 0
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 255 {
			return 255
		}
		fmt.Fprintf(stderr, "beam: the remote app is running but not answering; see: qs log -p %s\n", dir)
		return 1
	}
	if code := ask(call); code != 255 {
		return code
	}
	// Two callers that found no app must not both start it. The lock is in a private
	// runtime folder and its file is close-on-exec. A toggle waiting for a new app
	// opens its requested window rather than closing the one just started.
	if path, err := beamruntime.Dir("beam-app"); err == nil {
		unlock, err := beamruntime.LockContext(ctx, filepath.Join(path, "open.lock"), 20*time.Second)
		if err == nil {
			defer unlock()
			if code := ask("open"); code != 255 {
				return code
			}
		} else if errors.Is(err, beamruntime.ErrBusy) || ctx.Err() != nil {
			fmt.Fprintf(stderr, "beam: Quickshell didn't start the %s window; see: qs log -p %s\n", window, dir)
			return 1
		}
	}
	// The startup parent must finish; the daemon retains neither its output pipes
	// nor its lock. The requested window must actually appear in the app's state.
	startup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := command(startup, "--no-duplicate", "--daemonize", "-p", dir)
	path := os.Getenv("PATH")
	if path == "" {
		path = "/bin:/usr/bin"
	}
	cmd.Env = append(slices.Clone(env), "BEAM_WINDOW="+window, "PATH="+toolBin+string(os.PathListSeparator)+path)
	// Another launcher can win --no-duplicate when the lock was unavailable.
	// Regardless of the daemonize status, ask an existing app to open the missing
	// window. Repeating open is safe here; repeating toggle would close it.
	_ = cmd.Run()
	for startup.Err() == nil {
		var state struct {
			Windows []string `json:"windows"`
		}
		out, err := command(startup, "-p", dir, "ipc", "call", "beam", "state").Output()
		if err == nil && json.Unmarshal(out, &state) == nil {
			if slices.Contains(state.Windows, window) {
				return 0
			}
			_ = command(startup, "-p", dir, "ipc", "call", "beam", "open", window).Run()
		}
		select {
		case <-startup.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
	fmt.Fprintf(stderr, "beam: Quickshell didn't start the %s window; see: qs log -p %s\n", window, dir)
	return 1
}
