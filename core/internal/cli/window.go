package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// windowForm recognizes the desktop window commands before resolving a device. The
// window itself asks for status and setup, and can open even with no TV configured.
func (b *beam) windowForm(ctx context.Context, words []string) (int, bool) {
	isWindow := func(words []string) bool {
		return len(words) >= 2 && (words[0] == "remote" || words[0] == "cast") && words[1] == "--window"
	}
	if len(words) > 2 && isWindow(words[1:]) && !isCommand(words[0]) && !isScene(words[0]) {
		// A positional TV is a name or unique prefix, not a device to connect to.
		snapshot, err := config.ReadDispatchSettings()
		if err != nil {
			return b.failed(err), true
		}
		name, ok := config.TVNamed(words[0], snapshot.Values)
		if !ok {
			return b.die("no TV named " + words[0] + " (beam tvs lists them)"), true
		}
		b.wantTV, words = name, words[1:]
	}
	if len(words) > 0 && words[0] == "gui" {
		if len(words) != 1 {
			return b.die("usage: beam gui   (the caster window, as beam cast --window)"), true
		}
		words = []string{"cast", "--window"}
	} else if !isWindow(words) {
		return 0, false
	}
	b.words = words
	return b.openWindow(ctx, words[0], words[2:]), true
}

// openWindow finds the app's QML beside the program, or at the explicit override.
func (b *beam) openWindow(ctx context.Context, window string, args []string) int {
	if len(args) > 1 || len(args) == 1 && args[0] != "--toggle" && args[0] != "--check" {
		fmt.Fprintf(b.stderr, "usage: beam %s --window [--toggle | --check]\n", window)
		return 2
	}
	if runtime.GOOS == "darwin" {
		return b.die("on a Mac, the remote and the caster are in the Mac app (Beam, in the menu bar)")
	}
	bin := filepath.Dir(b.beamPath())
	for _, dir := range []string{os.Getenv("BEAM_APP_DIR"), filepath.Join(bin, "../../../share/beam-tv/apps/linux"), filepath.Join(bin, "../../apps/linux")} {
		if dir == "" {
			continue
		}
		if app, err := filepath.EvalSymlinks(dir); err == nil && hasWindowApp(app) {
			app, err = filepath.Abs(app)
			if err != nil {
				return b.failed(err)
			}
			// A newly started app uses the command's explicit choices. An app already
			// running keeps its environment, just as before.
			env := os.Environ()
			if b.wantTV != "" {
				env = append(env, "BEAM_TV="+b.wantTV)
			}
			if b.wantSp != "" {
				env = append(env, "BEAM_SPEAKER="+b.wantSp)
			}
			return launchWindow(ctx, app, window, args, env, b.stdout, b.stderr)
		}
	}
	fmt.Fprintln(b.stderr, "beam: the remote app isn't installed (share/beam-tv/apps/linux); update or reinstall Beam")
	return 5
}

func hasWindowApp(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "shell.qml"))
	return err == nil && info.Mode().IsRegular()
}
