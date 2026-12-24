//go:build linux || darwin

package rimokon

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
	castsim "github.com/eyadsibai/rimokon/core/internal/sim/cast"
	dlnasim "github.com/eyadsibai/rimokon/core/internal/sim/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/heos"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/musiccast"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

// Extra arguments cover the acting forms of the commands in the live help
// catalog, including verbs which do work without first reading their options.
var actingHelpForms = map[string][]string{
	"settings": {"migrate", "migrate --print", "move"},
	"setup":    {"127.0.0.1", "--yes"},
	"discover": {"--json"},
	"use":      {"living"},
	"link":     {"arc", "none"},
	"forget":   {"living"},
	"status":   {"--json"},
	"explain":  {"tv off"},
	"logs":     {"--bundle", "--debug-on", "--debug-off"},
	"log":      {"beam INFO message"},
	"off":      {"--in 45m", "--cancel"},
	"tv": {
		"off", "on", "off --in 45m", "off --cancel", "screen off", "screen on", "vol 20",
		"volume up", "mute", "unmute", "play", "pause", "stop", "ff", "rew", "input 2",
		"apps --json", "app netflix", "close netflix", "foreground", "open https://example.com",
		"youtube aaaaaaaaaaa", "ytsearch --on-tv rain", "notify hello", "shot", "peek", "key UP",
		"type hello", "gridtype hello", "remote", "pipe", "pair", "devmode renew",
		"devmode set token", "host", "find", "adb status", "adb setup", "adb pair",
		"adb connect", "adb off", "moonlight host app",
		"cast movie.mp4", "cast stop", "playing", "seek 20", "hdmi", "next", "prev",
	},
	"apps":        {"--all", "--refresh"},
	"app":         {"netflix"},
	"close":       {"netflix"},
	"input":       {"2"},
	"key":         {"UP", "--hold 1s RIGHT"},
	"notify":      {"hello", "--stdin"},
	"open":        {"https://example.com", "--stdin"},
	"type":        {"hello", "--enter hello", "--stdin"},
	"gridtype":    {"--replace hello"},
	"youtube":     {"aaaaaaaaaaa", "--stdin", "search rain", "search --on-tv rain", "search --stdin"},
	"shot":        {"shot.png"},
	"peek":        {"1"},
	"pair":        {"127.0.0.1"},
	"test-screen": {"--panel-care"},
	"sonos": {
		"volume 20", "relative_volume 5", "mute on", "playback", "state", "play", "pause", "stop",
		"track", "party_mode",
	},
	"vol":    {"20", "up", "down"},
	"volume": {"20"},
	"remote": {"--window", "--window --toggle", "--window --check"},
	"cast": {
		"movie.mp4", "play movie.mp4", "add movie.mp4", "pause", "resume", "toggle", "next",
		"prev", "jump 2", "restart", "remove 1", "move 1 2", "clear", "stop", "status --json",
		"quit", "resync", "seek 20", "--stdin", "--library jf:movie", "--window",
		"--plan movie.mp4", "play --folder movie.mp4", "play --library jf:movie",
		"add --stdin", "watch", "daemon", "videos", "thumbs", "--all movie.mp4",
	},
	"seek":    {"20"},
	"library": {"add jellyfin http://127.0.0.1:8096", "search rain", "recent", "list", "remove jf"},
	"screen": {
		"on", "off", "toggle", "extend", "mirror", "audio", "headless", "status", "setup", "pair",
	},
	"headless": {"on", "off", "toggle"},
	"devmode": {
		"renew", "status", "fetch", "set token", "gui",
	},
	"wait-tv":  {"1"},
	"firewall": {"remove"},
	"menu":     {"install", "remove", "print"},
	"web":      {"--new-token"},
	"doctor":   {"--json"},
	"adapters": {"--json"},
}

func helpFixture(t *testing.T, tvConfig string) *contract.Home {
	t.Helper()
	h := contract.New(t)
	h.ConfigTOML(tvConfig)
	h.ForbidTools("adb", "cec-client", "sonos", "ffmpeg", "ffprobe", "yt-dlp", "mpv",
		"sudo", "ufw", "hyprctl", "qs", "omarchy-shell", "ssh", "qrencode", "systemctl",
		"omarchy", "yay", "paru", "pacman", "brew", "nix")
	return h
}

func helpTVConfig(kind, host string) string {
	return fmt.Sprintf("default = 'living'\n[tv.living]\nkind = %s\nhost = %s\n", contract.TOMLString(kind), contract.TOMLString(host))
}

func helpConfigState(t *testing.T, h *contract.Home) map[string]string {
	t.Helper()
	files := map[string]string{}
	must(t, filepath.WalkDir(h.Path("config"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(path)
			files[path] = target
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = string(data)
		return err
	}))
	return files
}

func checkHelpDoesNothing(t *testing.T, h *contract.Home, snapshot func() any, args []string, want string) {
	t.Helper()
	before := snapshot()
	config := helpConfigState(t, h)
	for _, flag := range []string{"--help", "-h"} {
		words := append(slices.Clone(args), flag)
		r := h.Beam(words...)
		if !reflect.DeepEqual(before, snapshot()) {
			t.Fatalf("beam %v contacted or changed a simulator (exit %d)", words, r.Code)
		}
		if !reflect.DeepEqual(config, helpConfigState(t, h)) {
			t.Fatalf("beam %v changed scratch configuration", words)
		}
		if r.Code != 0 || r.Err != "" || r.Out != want {
			t.Fatalf("beam %v: exit %d, stdout %q, stderr %q; want the command's help", words, r.Code, r.Out, r.Err)
		}
	}
}

func helpFor(t *testing.T, h *contract.Home, cache map[string]string, words []string) string {
	t.Helper()
	topic := words[0]
	if topic == "tv" && len(words) > 1 {
		switch words[1] {
		case "notify", "devmode":
			topic = words[1]
		}
	}
	if text, ok := cache[topic]; ok {
		return text
	}
	r := h.Beam("help", topic)
	if r.Code != 0 || r.Err != "" || r.Out == "" {
		t.Fatalf("help %s: exit %d, stdout %q, stderr %q", topic, r.Code, r.Out, r.Err)
	}
	cache[topic] = r.Out
	return r.Out
}

func TestHelpNeverActs(t *testing.T) {
	t.Run("catalog", func(t *testing.T) {
		tv, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true})
		must(t, err)
		t.Cleanup(func() { must(t, tv.Close()) })
		h := helpFixture(t, helpTVConfig("lg", tv.Host()))
		h.Beam("tv", "vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
		// A linked speaker simulator exercises both routes without another fixed-port lease.
		sp, err := sonos.Start(sonos.Options{Host: "127.0.0.1", Port: sonos.FreePort})
		must(t, err)
		t.Cleanup(func() { sp.Close() })
		h = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", sp.Port()))
		h.ConfigTOML(helpTVConfig("lg", tv.Host()) + "speaker = 'arc'\n[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.1'\n")
		state := func() any { return []any{tv.State(), sp.State()} }
		cache := map[string]string{}
		// The issue's regression must fail before the larger catalog is checked.
		checkHelpDoesNothing(t, h, state, []string{"tv", "off"}, helpFor(t, h, cache, []string{"tv"}))
		catalog := h.Beam("--complete", "help")
		if catalog.Code != 0 || catalog.Err != "" || len(strings.Fields(catalog.Out)) < 50 {
			t.Fatalf("couldn't read full command catalog: %+v", catalog)
		}
		for _, topic := range strings.Fields(catalog.Out) {
			if topic == "all" || topic == "config" { // help topics, not acting commands
				continue
			}
			for _, tail := range append([]string{""}, actingHelpForms[topic]...) {
				words := append([]string{topic}, strings.Fields(tail)...)
				checkHelpDoesNothing(t, h, state, words, helpFor(t, h, cache, words))
			}
		}
		for _, words := range [][]string{{"--sleep-timer", "off", "living"}, {"--widget-status"}, {"--complete", "tvs"}, {"--version"}} {
			checkHelpDoesNothing(t, h, state, words, helpFor(t, h, cache, words))
		}
		must(t, os.MkdirAll(h.Path("config/beam/scenes"), 0o700))
		h.File("config/beam/scenes/movie", "tv off\n", 0600)
		const sceneHelp = "rimokon <scene> runs the commands in a saved scene (rimokon scenes lists them).\n"
		for _, words := range [][]string{{"movie"}, {"-t", "living", "movie"}, {"living", "movie"}, {"liv", "movie"}} {
			checkHelpDoesNothing(t, h, state, words, sceneHelp)
		}
		before := state()
		configBefore := helpConfigState(t, h)
		for _, flag := range []string{"--help", "-h"} {
			h.Beam("living", "unknownscene", flag).Want(2, "", "beam: no such command: unknownscene; rimokon help all lists them\n")
		}
		if !reflect.DeepEqual(before, state()) || !reflect.DeepEqual(configBefore, helpConfigState(t, h)) {
			t.Fatal("unknown scene help contacted a simulator or changed settings")
		}
		h.Beam("tv", "type", "--help", "--", "-h").Want(0, helpFor(t, h, cache, []string{"tv"}), "")
		if !reflect.DeepEqual(before, state()) {
			t.Fatal("help before -- contacted a simulator")
		}
		for _, words := range [][]string{{"-t", "living", "tv", "off"}, {"living", "tv", "off"}, {"living", "cast", "stop"}, {"-s", "arc", "sonos", "pause"}} {
			index := 1
			if strings.HasPrefix(words[0], "-") {
				index = 2
			}
			checkHelpDoesNothing(t, h, state, words, helpFor(t, h, cache, words[index:]))
		}
	})

	// Every TV's own help must still work when its native device is reachable.
	for _, kind := range []string{"samsung", "androidtv", "chromecast", "dlna", "cec"} {
		t.Run(kind, func(t *testing.T) {
			var host, extra string
			state := func() any { return nil } // HDMI-CEC is guarded by the forbidden cec-client stand-in.
			switch kind {
			case "samsung":
				tv, err := samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...)})
				must(t, err)
				t.Cleanup(func() { tv.Close() })
				host = tv.Host()
				state = func() any { return tv.State() }
			case "androidtv":
				tv, err := atvremote.Start(atvremote.Options{Host: "127.0.0.1"})
				must(t, err)
				t.Cleanup(func() { tv.Close() })
				host = tv.Host()
				state = func() any { return tv.State() }
				extra = fmt.Sprintf("api_port = %d\npair_port = %d\nadb = true\n", tv.APIPort(), tv.PairPort())
			case "chromecast":
				tv, err := castsim.Start(castsim.Options{Host: contract.Loopback(t, 8008, 8009, 8443)})
				must(t, err)
				t.Cleanup(func() { tv.Close() })
				host = tv.Host()
				state = func() any { return tv.State() }
			case "dlna":
				tv, err := dlnasim.Start(dlnasim.Options{Host: contract.Loopback(t, 1900)})
				must(t, err)
				t.Cleanup(func() { tv.Close() })
				host = tv.Host()
				state = func() any { return tv.State() }
			case "cec":
				host = "auto"
			}
			h := helpFixture(t, helpTVConfig(kind, host)+extra)
			cache := map[string]string{}
			for _, tail := range actingHelpForms["tv"] {
				words := append([]string{"tv"}, strings.Fields(tail)...)
				checkHelpDoesNothing(t, h, state, words, helpFor(t, h, cache, words))
			}
			for _, words := range [][]string{{"off"}, {"vol", "20"}, {"mute"}, {"cast", "stop"}, {"remote", "--window"}} {
				checkHelpDoesNothing(t, h, state, words, helpFor(t, h, cache, words))
			}
		})
	}

	for _, kind := range []string{"heos", "musiccast"} {
		t.Run(kind, func(t *testing.T) {
			var port int
			var state func() any
			if kind == "heos" {
				sp, err := heos.Start(heos.Options{Host: "127.0.0.1", Port: heos.FreePort, ControlPort: heos.FreePort})
				must(t, err)
				t.Cleanup(func() { sp.Close() })
				port = sp.Port()
				state = func() any { return sp.State() }
			} else {
				sp, err := musiccast.Start(musiccast.Options{Host: "127.0.0.1"})
				must(t, err)
				t.Cleanup(func() { sp.Close() })
				port = sp.Port()
				state = func() any { return sp.State() }
			}
			cache := map[string]string{}
			h := helpFixture(t, fmt.Sprintf("[speaker.room]\nkind = %s\nhost = '127.0.0.1'\nport = %d\n", contract.TOMLString(kind), port))
			for _, words := range [][]string{{"vol", "20"}, {"vol", "up"}, {"mute"}, {"unmute"}, {"sonos", "pause"}, {"status", "--json"}} {
				checkHelpDoesNothing(t, h, state, append([]string{"-s", "room"}, words...), helpFor(t, h, cache, words))
			}
		})
	}
}

func TestHelpFlagAfterDelimiterIsText(t *testing.T) {
	tv, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	must(t, err)
	t.Cleanup(func() { tv.Close() })
	h := helpFixture(t, helpTVConfig("lg", tv.Host())).With("LGTV_YT_SETTLE=0")
	h.Beam("tv", "vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
	must(t, tv.Set(map[string]any{"keyboard": true}))
	h.Beam("tv", "type", "--", "--help").Want(0, "", "")
	if got := tv.State().Text; got != "--help" {
		t.Fatalf("typed %q, want literal --help", got)
	}
	must(t, tv.Set(map[string]any{"text": "", "clear": true, "keyboard": true}))
	h.Beam("tv", "type", "--", "-h", "--stdin", "--enter").Want(0, "", "")
	if got := tv.State(); got.Text != "-h --stdin --enter" || len(got.Keys) != 0 {
		t.Fatalf("literal typing parsed an option: %q, keys %q", got.Text, got.Keys)
	}
	h.Beam("tv", "notify", "--", "--help").Want(0, "", "")
	if got := tv.State().Toasts; !slices.Equal(got, []string{"--help"}) {
		t.Fatalf("toasts = %q", got)
	}
	h.Beam("tv", "notify", "hello", "--", "--stdin", "-h").Want(0, "", "")
	if got := tv.State().Toasts; !slices.Equal(got, []string{"--help", "hello --stdin -h"}) {
		t.Fatalf("notification parsed literal options: %q", got)
	}
	h.Beam("youtube", "search", "--on-tv", "--", "-h").Want(0, "the results are on the TV: pick one with the arrows\n", "")
	if got := tv.State().YouTubeSearch; got != "-h" {
		t.Fatalf("search = %q, want literal -h", got)
	}
	h.Beam("tv", "ytsearch", "--on-tv", "--", "--help").Want(0, "the results are on the TV: pick one with the arrows\n", "")
	if got := tv.State().YouTubeSearch; got != "--help" {
		t.Fatalf("search = %q, want literal --help", got)
	}
	// Local search must also preserve the text and only send it on stdin.
	h.Stub("yt-dlp", `cat > "$HOME/query"; printf '%s\n' '{"entries":[]}'`)
	before := tv.State()
	h.Beam("youtube", "search", "--", "--help", "--on-tv", "--stdin").Want(0, "", "")
	query, err := os.ReadFile(h.Path("query"))
	must(t, err)
	if string(query) != "'ytsearch15:--help --on-tv --stdin'\n" || !reflect.DeepEqual(before, tv.State()) {
		t.Fatalf("literal search query = %q or TV contacted", query)
	}
}

func TestLateHelpWithoutSettings(t *testing.T) {
	h := helpFixture(t, "default = [\n")
	state := func() any { return nil }
	cache := map[string]string{}
	for _, words := range [][]string{{"tv", "off"}, {"cast", "stop"}, {"screen", "off"}, {"settings", "move"}, {"web", "--new-token"}, {"sonos", "pause"}} {
		want := helpFor(t, h, cache, words)
		checkHelpDoesNothing(t, h, state, words, want)
		checkHelpDoesNothing(t, h, state, append([]string{"living"}, words...), want)
	}
}
