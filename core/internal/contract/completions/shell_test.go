//go:build linux || darwin

package completions

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// test_completions.py's configuration, with its original hosts on loopback
// so no real TV, speaker or library can be reached.
const plain = `default = "bedroom"
[tv.living_room]
kind = "lg"
host = "127.0.0.20"
mac = "aa:bb:cc:dd:ee:ff"
speaker = "arc"
[tv.bedroom]
kind = "android"
host = "127.0.0.31"
[tv.box]
kind = "other"
host = "127.0.0.40"
[tv.kitchen]
kind = "chromecast"
host = "127.0.0.45"
[tv.desk]
kind = "hdmi"
host = "auto"
[speaker.arc]
kind = "sonos"
host = "127.0.0.50"
[speaker.den]
kind = "heos"
host = "127.0.0.51"
[library.home]
kind = "jellyfin"
url = "http://127.0.0.70:8096"
user = "u1"
# library.old is switched off, so completion ignores it.
[library.old]
kind = "jellyfin"
`
const learned = "BEAM_TV_office=\"tizen 127.0.0.60\"\nexport BEAM_LIBRARY_plex=\"plex http://127.0.0.71:32400\"\n"
const nonplain = "# echo \"* ran      lg\"; touch \"$HOME/ran\"\n"

var (
	tvs        = words("living_room bedroom box kitchen desk office")
	chromecast = words("status host on vol volume mute unmute play pause stop youtube cast")
	only       = map[string]string{"lg": "notify", "samsung": "find", "androidtv": "next", "dlna": "volume"}
)

type shellHome struct {
	*contract.Home
	t    *testing.T
	subs map[string]set
}

func newShellHome(t *testing.T) *shellHome {
	t.Helper()
	h := contract.New(t)
	for _, dir := range []string{"config/beam/scenes", "state/beam", "videos", "cwd"} {
		must(t, os.MkdirAll(h.Path(dir), 0o700))
	}
	h.File("config/beam/config.toml", plain, 0o600)
	h.File("state/beam/learned", learned, 0o600)
	h.File("config/beam/scenes/movie night", "tv on\n", 0o600)
	h.File("config/beam/scenes/morning", "tv on\n", 0o600)
	h.File("videos/movie.mkv", "", 0o600)
	h.File("videos/status", "", 0o600)
	subs := helpSets(t, h)
	h.File("config/beam/config.toml", plain+nonplain, 0o600)
	log := h.Path("state/beam/beam.log")
	before := ifPresent(t, log)
	t.Cleanup(func() {
		if _, err := os.Stat(h.Path("ran")); !os.IsNotExist(err) {
			t.Errorf("a completion ran the config: %v", err)
		}
		if got := ifPresent(t, log); got != before {
			t.Errorf("a completion logged: %q", got)
		}
	})
	return &shellHome{h, t, subs}
}

func ifPresent(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return ""
	}
	must(t, err)
	return string(b)
}

// The original Bash test simulates COMP_WORDBREAKS: = and : are separate words,
// and a trailing space is an empty current word.
func bashWords(line string) []string {
	w := strings.Fields(strings.NewReplacer("=", " = ", ":", " : ").Replace(line))
	if strings.HasSuffix(line, " ") || strings.HasSuffix(line, ":") {
		w = append(w, "")
	}
	return w
}

// The shell executable is an explicitly chosen local dependency, via a wrapper inside
// the scratch PATH. The shell's own configuration is disabled by its caller.
func (h *shellHome) installShell(name string) {
	h.t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		h.t.Skip(name + " isn't installed")
	}
	path, err = filepath.Abs(path)
	must(h.t, err)
	h.Stub(name, "exec '"+strings.ReplaceAll(path, "'", "'\"'\"'")+"' \"$@\"")
}

type complete func(line string, env ...string) set

func (h *shellHome) capture(shell string, line string, env ...string) set {
	h.t.Helper()
	args := []string{line}
	if shell == "bash" {
		args = bashWords(line)
	}
	r := h.With(env...).Run("capture-"+shell, args...)
	if r.Code != 0 {
		h.t.Fatalf("%s complete %q: exit %d, %q", shell, line, r.Code, r.Err)
	}
	out := set{}
	for _, row := range strings.Split(r.Out, "\n") {
		if shell == "fish" {
			row, _, _ = strings.Cut(row, "\t") // complete -C puts descriptions after the match
		}
		if row != "" {
			out[row] = true
		}
	}
	return out
}

func exact(t *testing.T, line string, got, want set) {
	t.Helper()
	if !slices.Equal(got.sorted(), want.sorted()) {
		t.Errorf("%s: got %q, want %q", line, got.sorted(), want.sorted())
	}
}

func noneOf(t *testing.T, line string, got, forbidden set) {
	t.Helper()
	for word := range forbidden {
		if got[word] {
			t.Errorf("%s: unexpectedly completed %q in %q", line, word, got.sorted())
		}
	}
}

func matches(t *testing.T, c complete, line, want string) {
	t.Helper()
	exact(t, line, c(line), words(want))
}

func checkShell(t *testing.T, h *shellHome, c complete) {
	t.Helper()
	for _, tool := range append(slices.Clone(tools), lg, samsung, android, cec) {
		subset(t, tool, c(tool+" "), h.subs[tool])
	}
	matches(t, c, "beam --ver", "--version")
	subset(t, "beam help topics", c("beam help "), union(h.subs["beam"], words("all config help")))
	matches(t, c, "beam help conf", "config")
	matches(t, c, "beam dem", "demo")
	matches(t, c, "beam demo --h", "--help")
	matches(t, c, "beam move", "move")
	matches(t, c, "beam move --o", "--off")
	matches(t, c, "beam -t office help confi", "config")
	matches(t, c, "beam help test-sc", "test-screen")
	matches(t, c, "beam pre", "present")
	matches(t, c, "rimokon present liv", "living_room")
	matches(t, c, "beam test-screen --panel", "--panel-care")
	matches(t, c, "beam mqt", "mqtt")
	matches(t, c, "beam mqtt ", "review install remove withdraw")
	exact(t, "beam mqtt re", c("beam mqtt re"), set{"review": true, "remove": true})
	matches(t, c, "beam agen", "agents")
	matches(t, c, "beam agents ", "install status remove")
	matches(t, c, "beam agents install co", "codex")
	matches(t, c, "beam agents remove ge", "gemini")
	matches(t, c, "beam mess", "message")
	matches(t, c, "beam message --sav", "--save")
	matches(t, c, "beam message --fo", "--for --font")
	matches(t, c, "beam message --ov", "--over")
	matches(t, c, "beam message --cle", "--clear")
	matches(t, c, "beam message --size me", "medium")
	matches(t, c, "beam settings ", "migrate move")
	matches(t, c, "beam settings migrate --", "--print")
	matches(t, c, "beam schedule ", "add list disable remove")
	matches(t, c, "beam schedule add ", "daily weekdays weekends")
	matches(t, c, "beam schedule list --", "--json")
	exact(t, "beam -t", c("beam -t "), tvs)
	exact(t, "beam --tv", c("beam --tv "), tvs)
	matches(t, c, "beam link ", "arc den none")
	matches(t, c, "beam --speaker ", "arc den")
	// Fish offers the complete --tv=word; Bash and Zsh just the part after =.
	office := set{}
	for word := range c("beam --tv=of") {
		office[word[strings.LastIndex(word, "=")+1:]] = true
	}
	exact(t, "beam --tv=of", office, words("office"))
	noneOf(t, "beam tv type -t", c("beam tv type -t "), tvs)
	subset(t, "beam mo", c("beam mo"), words("morning"))
	matches(t, c, "beam speaker ", "power input mode")

	for _, tc := range []struct{ line, kind string }{
		{"beam tv ", "androidtv"}, {"beam -t living_room tv ", "lg"}, {"beam -t liv tv ", "lg"},
		{"beam -t samsung tv ", "samsung"}, {"beam --tv office tv ", "samsung"}, {"beam --tv=office tv ", "samsung"},
		{"beam -t box tv ", "dlna"}, {"beam -t office -t bed tv ", "androidtv"},
	} {
		got := c(tc.line)
		subset(t, tc.line, got, words(only[tc.kind]))
		for kind, forbidden := range only {
			if kind != tc.kind {
				noneOf(t, tc.line, got, words(forbidden))
			}
		}
	}
	exact(t, "beam -t kitchen tv", c("beam -t kitchen tv "), chromecast)
	matches(t, c, "beam -t kitchen tv vol ", "up down")
	subset(t, "beam tv key VOL", c("beam tv key VOL"), words("VOLUMEUP VOLUMEDOWN"))
	matches(t, c, "beam tv off --", "--in --cancel")
	matches(t, c, "beam -t living_room tv off --", "--in --cancel")
	subset(t, "beam tv off --in", c("beam tv off --in "), words("45m 1h30m"))
	matches(t, c, "beam -t box tv off --", "")
	matches(t, c, "beam -t kitchen tv off --", "")
	noneOf(t, "beam -t desk tv", c("beam -t desk tv "), words("app notify youtube type"))
	subset(t, "beam -t desk tv key", c("beam -t desk tv key "), words("PLAYPAUSE GUIDE"))
	matches(t, c, cec+" find --", "--json")
	matches(t, c, "beam adapters --", "--json")
	matches(t, c, "beam status --", "--all --json")
	matches(t, c, "beam -t office status --", "--all --json")
	matches(t, c, "beam expl", "explain")
	matches(t, c, "beam explain --", "--json")
	matches(t, c, samsung+" find --", "")
	subset(t, samsung+" key", c(samsung+" key "), words("SOURCE RETURN CHUP"))
	matches(t, c, samsung+" vol ", "up down")
	matches(t, c, "beam screen audio ", "tv local toggle")
	const castOptions = "--transcode --no-subs --audio --from-start --folder --library --stdin --to --all"
	matches(t, c, "cast play --", castOptions)
	subset(t, "beam cast", c("beam cast "), h.subs["cast"].without(castInternal))
	subset(t, "cast controls", c("beam cast "), words("recent history sub-offset"))
	noneOf(t, "beam cast", c("beam cast "), castInternal)
	line := "beam cast " + h.Path("videos/mo")
	subset(t, line, fileNames(c(line)), words("movie.mkv"))
	matches(t, c, "beam cast --", castOptions+" --plan --window")
	matches(t, c, "beam cast --plan --", castOptions+" --json")
	// The standalone Linux windows get window-only options.
	matches(t, c, "beam remote --", "--window")
	matches(t, c, "beam remote --window --", "--toggle --check")
	matches(t, c, "beam -t box cast --window --", "--toggle --check")
	matches(t, c, "beam cast play --", castOptions)
	matches(t, c, "beam -t box cast status --", "--json")
	matches(t, c, "beam cast history --", "--clear")
	matches(t, c, "cast history --", "--clear")

	for _, tc := range []struct{ line, want string }{
		{"beam library ", "add list remove search recent browse discover"},
		{"beam library discover ", "dlna"},
		{"beam library discover dlna --", "--json"},
		{"beam library add dlna http://nas/description.xml --", "--name"},
		{"beam library browse --", "--library --container --json --offset --limit"},
		{"beam shows ", "add remove"},
		{"beam shows add family --", "--kind"},
		{"beam shows add family --kind ", "movie series episode"},
		{"beam shows remove family --", ""},
		{"beam library add ", "jellyfin plex dlna"},
		{"beam library add jellyfin http://jf:8096 --", "--name --user --api-key"},
		{"beam library add plex http://px:32400 --", "--name"},
		{"beam library remove ", "home plex"},
		{"beam library search news --library ", "home plex"},
		{"beam library recent --", "--json --library --limit"},
		{"beam library search --", "--json --library --limit --stdin"},
		{"beam apps --", "--json --refresh --all"},
		{"beam -t box apps --r", "--refresh"},
		{lg + " vol ", "up down"},
	} {
		matches(t, c, tc.line, tc.want)
	}
	// A similarly named file in the current directory cannot turn a cast command into a path.
	exact(t, "cast status in videos", c("beam -t box cast status --", "COMPLETE_CWD="+h.Path("videos")), words("--json"))
	for _, line := range []string{lg + " youtube --", android + " open --", android + " ytsearch --", samsung + " youtube --", "beam tv youtube --", "beam youtube --"} {
		matches(t, c, line, "--stdin")
	}
	matches(t, c, "beam -t living_room notify --", "--stdin")
	matches(t, c, "beam -t living_room tv notify --", "--stdin")
	matches(t, c, "beam -t samsung notify --", "")
	matches(t, c, "beam -t living_room alert --", "--stdin --for")
	matches(t, c, "beam -t living_room tv alert --", "--stdin --for")
	matches(t, c, "beam -t samsung alert --", "")
	matches(t, c, lg+" ytsearch --", "--stdin --on-tv")
	matches(t, c, "beam youtube search --", "--stdin --on-tv")
	matches(t, c, "beam youtube ", "search")
	matches(t, c, cec+" youtube --", "")
	matches(t, c, lg+" gridtype --", "--replace")
	matches(t, c, "beam devmode ", "renew status fetch set gui install")
	matches(t, c, "beam devmode install ", "moonlight")
	matches(t, c, lg+" devmode install ", "moonlight")
	matches(t, c, "beam setup --", "--yes")
	matches(t, c, lg+" gridtype hello --", "")
	matches(t, c, "dlna mute tv ", "on off")
	subset(t, "tv-screen toggle --m", c("tv-screen toggle --m"), words("--mirror --mode"))
	matches(t, c, "tv-screen headless --mode 1920x1080@60 ", "on off toggle")
	matches(t, c, "tv-screen headless --mode ", "3840x2160@60 2560x1440@60 1920x1080@60")
	matches(t, c, "beam headless --", "--mode --pos --scale")
	matches(t, c, "beam headless on --mode 1920x1080@60 --s", "--scale")
	matches(t, c, "beam headless ", "on off toggle")

	stale := []string{"BEAM_TV=removed", "BEAM_SONOS=missing"}
	exact(t, "stale TV", c("beam -t ", stale...), tvs)
	for _, line := range []string{"beam -s arc -t living_room tv ", "beam --speaker den -t living_room tv "} {
		got := c(line, stale...)
		subset(t, line, got, words(only["lg"]))
		noneOf(t, line, got, words(only["androidtv"]))
	}
	// Roku has its own native help and supported controls, independent of
	// the existing kinds and without running a receiver command.
	h.File("config/beam/config.toml", plain+nonplain+"\n[tv.roku_room]\nkind='roku'\nhost='127.0.0.1'\n", 0o600)
	subset(t, roku, c(roku+" "), h.subs[roku])
	noneOf(t, roku, c(roku+" "), words("cast shot peek adb notify gridtype"))
	matches(t, c, roku+" input ", "1 2 3 4 tuner av")
	matches(t, c, roku+" find --", "--json")
	matches(t, c, roku+" apps --", "--json")
	subset(t, roku+" key", c(roku+" key "), words("UP OK BACKSPACE InstantReplay"))

	h.File("config/beam/config.toml", plain+nonplain, 0o600)

	// The scenes are the new folder's once it's there. The callers look again after this.
	if len(c("beam mov")) == 0 {
		t.Error("beam mov, with the old folder: no scene")
	}
	// An empty one isn't one: beam still uses the old
	must(t, os.Mkdir(h.Path("config/rimokon"), 0o700))
	if len(c("beam mov")) == 0 {
		t.Error("beam mov, with an empty new folder: no scene")
	}
	must(t, os.Remove(h.Path("config/rimokon")))
	must(t, os.Rename(h.Path("config/beam"), h.Path("config/rimokon")))
}

func fileNames(s set) set {
	out := set{}
	for w := range s {
		out[filepath.Base(w)] = true
	}
	return out
}

func TestBash(t *testing.T) {
	h := newShellHome(t)
	// Some package builders provide a minimal Bash without programmable completion.
	r := h.Run("bash", "-c", "type -t complete && type -t compgen")
	if r.Code != 0 || r.Out != "builtin\nbuiltin\n" {
		t.Fatalf("completion tests need Bash's complete and compgen builtins: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	h.Stub("capture-bash", `cd "${COMPLETE_CWD:-$HOME/cwd}" || exit 1
exec bash -c '
source "$BASH_COMPLETIONS/beam" || exit 1
declare -F _beam >/dev/null || exit 1
COMP_WORDS=("$@")
COMP_CWORD=$((${#COMP_WORDS[@]} - 1))
_beam
printf "%s\n" "${COMPREPLY[@]}"
' _ "$@"`)
	t.Run("capture prerequisites", func(t *testing.T) {
		for _, tc := range []struct {
			name, source string
			code         int
			out          string
		}{
			{"invalid script", "(\n", 1, ""},
			{"source fails despite function", "_beam() { :; }\nfalse\n", 1, ""},
			{"missing function", ":\n", 1, ""},
			{"valid empty result", "_beam() { COMPREPLY=(); return 1; }\n", 0, "\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				must(t, os.WriteFile(filepath.Join(dir, "beam"), []byte(tc.source), 0o600))
				r := h.With("BASH_COMPLETIONS="+dir).Run("capture-bash", "beam", "zzzz")
				if r.Code != tc.code || r.Out != tc.out {
					t.Errorf("capture: exit %d, stdout %q, stderr %q; want exit %d, stdout %q", r.Code, r.Out, r.Err, tc.code, tc.out)
				}
			})
		}
	})
	c := func(line string, env ...string) set {
		return h.capture("bash", line, append(env, "BASH_COMPLETIONS="+contract.Repo(bashDir))...)
	}
	checkShell(t, h, c)
	exact(t, "rimokon -t", c("rimokon -t "), tvs)
	exact(t, "rimokon help", c("rimokon help "), c("beam help "))
	subset(t, "beam mov", c("beam mov"), set{`movie\ night`: true})
	exact(t, "beam --tv=", c("beam --tv="), tvs)
	matches(t, c, "beam --tv=of", "office")
}

func TestBashEachCommandHasAFile(t *testing.T) {
	h := newShellHome(t)
	if r := h.Run("bash", "-c", `source "$1" && complete -p rimokon && complete -p beam`, "_", contract.Repo(bashDir, "rimokon")); r.Code != 0 {
		t.Fatalf("both command names must register: %d, %q", r.Code, r.Err)
	}
	beam, err := filepath.EvalSymlinks(contract.Repo(bashDir, "beam"))
	must(t, err)
	for _, tool := range append(slices.Clone(tools), "rimokon") {
		path, err := filepath.EvalSymlinks(contract.Repo(bashDir, tool))
		must(t, err)
		if path != beam {
			t.Errorf("%s resolves to %s, want %s", tool, path, beam)
		}
	}
}

func TestFish(t *testing.T) {
	h := newShellHome(t)
	h.installShell("fish")
	for _, tool := range append(slices.Clone(tools), "rimokon") {
		st, err := os.Stat(contract.Repo(fishDir, tool+".fish"))
		must(t, err)
		if !st.Mode().IsRegular() {
			t.Errorf("fish completion for %s isn't a file", tool)
		}
	}
	// Fish autoloads only the selected command's file. That file must work
	// independently of beam's normal registration having been loaded before.
	h.Stub("capture-fish", `exec fish --no-config -c 'source "$argv[1]"; complete -C "$argv[2]"' "$FISH_COMPLETION" "$1"`)
	exact(t, "independent rimokon.fish", h.capture("fish", "rimokon -t ", "FISH_COMPLETION="+contract.Repo(fishDir, "rimokon.fish")), tvs)
	h.Stub("capture-fish", `cd "${COMPLETE_CWD:-$HOME/cwd}" || exit 1
exec fish --no-config -c 'for f in "$argv[1]"/*.fish; source $f; end; complete -C "$argv[2]"' "$FISH_COMPLETIONS" "$1"`)
	c := func(line string, env ...string) set {
		return h.capture("fish", line, append(env, "FISH_COMPLETIONS="+contract.Repo(fishDir))...)
	}
	checkShell(t, h, c)
	exact(t, "rimokon -t", c("rimokon -t "), tvs)
	exact(t, "rimokon help", c("rimokon help "), c("beam help "))
	subset(t, "beam mov", c("beam mov"), set{"movie night": true})
	noneOf(t, "tv-screen --audio", c("tv-screen --audio "), words("on extend"))
	line := "beam shot " + h.Path("videos/mo")
	subset(t, line, fileNames(c(line)), words("movie.mkv"))
	subset(t, "beam shot", c("beam shot "), words("-"))
}

func TestZsh(t *testing.T) {
	h := newShellHome(t)
	h.installShell("zsh")
	h.Run("zsh", "-n", contract.Repo(zshDir, "_beam")).Want(0, "", "")
	h.Run("zsh", "-n", contract.Repo(zshDir, "_rimokon")).Want(0, "", "")
	h.Stub("capture-zsh", `cd "${COMPLETE_CWD:-$HOME/cwd}" || exit 1
exec zsh -f "$ZSH_CAPTURE" "$ZSH_COMPLETIONS" "$1"`)
	c := func(line string, env ...string) set {
		return h.capture("zsh", line, append(env, "ZSH_CAPTURE="+contract.Repo("tests/zsh_complete.zsh"), "ZSH_COMPLETIONS="+contract.Repo(zshDir))...)
	}
	checkShell(t, h, c)
	exact(t, "rimokon -t", c("rimokon -t "), tvs)
	exact(t, "rimokon help", c("rimokon help "), c("beam help "))
	subset(t, "beam mov", c("beam mov"), set{`movie\ night`: true})
}

func TestInvalidTOMLDoesNotRunOrComplete(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'desk'\n[tv.desk]\nkind = 'cec'\nhost = 'auto'\n" + `touch "$HOME/ran"` + "\n")
	for _, list := range []string{"tvs", "speakers", "libraries"} {
		h.Beam("--complete", list).Want(1, "", "")
	}
	if _, err := os.Stat(h.Path("ran")); !os.IsNotExist(err) {
		t.Errorf("a completion ran the config: %v", err)
	}
	if _, err := os.Stat(h.Path("state/beam/beam.log")); !os.IsNotExist(err) {
		t.Errorf("a completion logged: %v", err)
	}
}
