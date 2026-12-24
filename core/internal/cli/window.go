package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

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
		// The remote on a speaker (-s with no TV named). One given by its address has no name to
		// ask for, and a home with none set up has none to be wrong about: as for a TV, then.
		if names, _ := config.Speakers(snapshot.Values); words[0] == "remote" && b.explicitSpSet && b.wantSp != "" &&
			!b.explicitTVSet && positional == "" && len(names) > 0 {
			spk, err := config.ResolveSpeaker(b.wantSp, nil, snapshot.Values, false)
			if err != nil {
				fmt.Fprintf(b.stderr, "%s: %s\n", naming.Command(), err)
				var lookup config.LookupError
				if errors.As(err, &lookup) {
					b.logErr = lookup.ForLog()
				}
				return 2, true
			}
			b.windowSpeaker, b.windowSpeakerKind = spk.Value("name"), spk.Value("kind")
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
	for _, dir := range []string{
		os.Getenv("BEAM_APP_DIR"),
		filepath.Join(bin, "../../../share/beam-tv/apps/linux"), // lib/beam-tv/bin: the AUR, Homebrew and Nix
		filepath.Join(bin, "../../apps/linux"),                  // .local/bin: a checkout
		filepath.Join(bin, "../share/rimokon/apps/linux"),       // /usr/bin: the .deb and .rpm
	} {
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
			device := windowDevice{Name: b.wantTV, Kind: b.windowKind}
			if b.windowSpeaker != "" {
				// The app says -s itself. Left in what its commands inherit, the speaker would get the
				// TV's volume too once the remote is back on a TV.
				env = slices.DeleteFunc(env, func(kv string) bool {
					name, _, _ := strings.Cut(kv, "=")
					return slices.Contains([]string{"BEAM_SPEAKER", "BEAM_SONOS", "RIMOKON_SPEAKER", "RIMOKON_SONOS"}, name)
				})
				env = append(env, "BEAM_WINDOW_SPEAKER="+b.windowSpeaker)
				device = windowDevice{Name: b.windowSpeaker, Kind: b.windowSpeakerKind, speaker: true}
			} else if b.wantSp != "" {
				env = append(env, "BEAM_SPEAKER="+b.wantSp)
			}
			return launchWindow(ctx, app, window, args, device, env, windowToolBin(app, b.startedAs, executable), b.stdout, b.stderr)
		}
	}
	fmt.Fprintln(b.stderr, naming.Command()+": "+missingWindowApp)
	return 5
}

const missingWindowApp = "the remote app isn't installed; update or reinstall Rimokon"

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
