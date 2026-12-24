package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// windowForm recognizes the desktop window commands before connecting to a device.
// The window asks for status and setup, and can open without a configured TV.
func (b *beam) windowForm(ctx context.Context, words []string) (int, bool) {
	isWindow := func(words []string) bool {
		return len(words) >= 2 && (words[0] == "remote" || words[0] == "cast") && words[1] == "--window"
	}
	var positional string
	if len(words) > 2 && isWindow(words[1:]) && !isCommand(words[0]) && !isScene(words[0]) {
		positional, words = words[0], words[1:]
	}
	if len(words) > 0 && words[0] == "gui" {
		if len(words) != 1 {
			return b.die("usage: rimokon gui   (the caster window, as rimokon cast --window)"), true
		}
		words = []string{"cast", "--window"}
	} else if !isWindow(words) {
		return 0, false
	}
	b.words = words
	args := words[2:]
	// A window action reads the same validated settings as the rest of Beam. With no TV
	// named (-t, BEAM_TV or first), a running app stays on its TV and a new one binds to
	// the default; a named TV goes to the app as a typed reference it must acknowledge.
	// An ordinary capability check needs no settings, even if -t names a stale TV.
	if positional != "" || validWindowArgs(args) && !(len(args) == 1 && args[0] == "--check") {
		snapshot, err := config.ReadDispatchSettings()
		if err != nil {
			return b.failed(err), true
		}
		if positional != "" {
			name, ok := config.TVNamed(positional, snapshot.Values)
			if !ok {
				return b.die("no TV named " + positional + " (rimokon tvs lists them)"), true
			}
			b.wantTV = name
			if tv, err := config.ResolveTV(name, snapshot.Values); err == nil && tv != nil {
				b.windowKind = tv.Value("kind")
			}
		} else if b.wantTV != "" {
			tv, err := config.ResolveTV(b.wantTV, snapshot.Values)
			if err == nil && tv == nil {
				// ResolveTV permits an unset configuration for the ordinary first
				// run. An explicit name still needs to name an actual TV.
				_, err = config.Pick(b.wantTV, nil, "TV")
			}
			if err != nil {
				fmt.Fprintf(b.stderr, "%s: %s\n", naming.Command(), err)
				var lookup config.LookupError
				if errors.As(err, &lookup) {
					b.logErr = lookup.ForLog()
				}
				return 2, true
			}
			b.wantTV, b.windowKind = tv.Value("name"), tv.Value("kind")
		} else if tv, err := config.ResolveTV("", snapshot.Values); err == nil && tv != nil {
			// A new app starts on the default and stays on it; one running is left alone
			b.windowDefault = tv.Value("name")
		}
	}
	return b.openWindow(ctx, words[0], args), true
}

func validWindowArgs(args []string) bool {
	return len(args) == 0 || len(args) == 1 && (args[0] == "--toggle" || args[0] == "--check")
}

// openWindow finds the app's QML beside the program, or at the explicit override.
func (b *beam) openWindow(ctx context.Context, window string, args []string) int {
	if !validWindowArgs(args) {
		fmt.Fprintf(b.stderr, "usage: rimokon %s --window [--toggle | --check]\n", window)
		return 2
	}
	if runtime.GOOS == "darwin" {
		return b.die("on a Mac, the remote and the caster are in the Mac app (Rimokon, in the menu bar)")
	}
	executable := b.beamPath()
	bin := filepath.Dir(executable)
	for _, dir := range []string{os.Getenv("BEAM_APP_DIR"), filepath.Join(bin, "../../../share/beam-tv/apps/linux"), filepath.Join(bin, "../../apps/linux")} {
		if dir == "" {
			continue
		}
		if app, err := filepath.EvalSymlinks(dir); err == nil && hasWindowApp(app) {
			app, err = filepath.Abs(app)
			if err != nil {
				return b.failed(err)
			}
			// A newly started app uses the command's choices, or the default TV, and keeps
			// that TV. An app already running is asked about a named TV (launchWindow).
			env := os.Environ()
			if b.wantTV != "" {
				env = append(env, "BEAM_TV="+b.wantTV)
			} else if b.windowDefault != "" {
				env = append(env, "BEAM_TV="+b.windowDefault)
			}
			if b.wantSp != "" {
				env = append(env, "BEAM_SPEAKER="+b.wantSp)
			}
			device := windowDevice{Name: b.wantTV, Kind: b.windowKind}
			return launchWindow(ctx, app, window, args, device, env, windowToolBin(app, b.startedAs, executable), b.stdout, b.stderr)
		}
	}
	fmt.Fprintln(b.stderr, naming.Command()+": "+missingWindowApp(bin))
	return 5
}

// missingWindowApp says why there's no app beside the program in bin. Only the .deb and .rpm
// packages put the program itself in /usr/bin, and they don't have the app: a reinstall wouldn't help.
func missingWindowApp(bin string) string {
	if bin == "/usr/bin" {
		return "the remote and caster windows aren't in the .deb and .rpm packages yet (https://github.com/eyadsibai/rimokon/issues/773); for a remote in a browser, run: rimokon web"
	}
	return "the remote app isn't installed (share/beam-tv/apps/linux); update or reinstall Rimokon"
}

func hasWindowApp(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "shell.qml"))
	return err == nil && info.Mode().IsRegular()
}

// windowToolBin keeps commands in a new app tied to the installation that opened it.
// Prefer stable invocation links (including Homebrew's bin) when both are this
// executable. Nix's app and wrappers live in a different output from the native
// executable, so verify the app package's native links before preferring its wrappers.
func windowToolBin(app, invoked, executable string) string {
	bin := filepath.Dir(executable)
	if invoked != "" && filepath.Dir(invoked) != bin && sameWindowTools(filepath.Dir(invoked), executable) {
		return filepath.Dir(invoked)
	}
	prefix := app
	for _, part := range []string{"linux", "apps", "beam-tv", "share"} {
		if filepath.Base(prefix) != part {
			return bin
		}
		prefix = filepath.Dir(prefix)
	}
	packageBin := filepath.Join(prefix, "bin")
	for _, native := range []string{filepath.Join(prefix, "lib/beam-tv/bin"), filepath.Join(prefix, "libexec/.local/bin")} {
		if sameWindowTools(native, executable) && executableFile(filepath.Join(packageBin, "beam")) && executableFile(filepath.Join(packageBin, "cast")) {
			return packageBin
		}
	}
	return bin
}

func sameWindowTools(bin, executable string) bool {
	actual, err := os.Stat(executable)
	if err != nil {
		return false
	}
	for _, tool := range []string{"beam", "cast"} {
		info, err := os.Stat(filepath.Join(bin, tool))
		if err != nil || !os.SameFile(actual, info) {
			return false
		}
	}
	return true
}

func executableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}
