//go:build linux || darwin

// Package library is beam library's contract: Jellyfin and Plex set up, listed, searched and
// removed, against a server of each kind on 127.0.0.1 (standins_test.go). It's what of
// tests/contract/test_beam_library.py has moved here so far (#351 moves the rest): how beam
// library reads plain settings and refuses shell syntax.
//
// After each test the token is looked for where it mustn't be (anything beam printed, any file
// but its own), and the titles and the searches in Beam's log.
package library

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

// private are titles, and a search: none is ever in the log.
var private = []string{"Arrival", "Severance", "Dune", "The Bear", "Chapter", "zanzibar"}

// libraries is a home with the two servers, jf and px.
type libraries struct {
	t      *testing.T
	h      *contract.Home
	jf, px *server
	shown  []string
}

func newLibraries(t *testing.T) *libraries {
	t.Parallel()
	l := &libraries{t: t, jf: jellyfin(t), px: plex(t)}
	// The servers are on loopback, which the bash beam's Python reaches only past no proxy
	l.h = contract.New(t).With("no_proxy=127.0.0.1", "NO_PROXY=127.0.0.1")
	// python3 notes each time it's asked to run library.py, which the Go beam never hands it
	python, err := exec.LookPath("python3")
	contract.Need(t, err == nil, "the bash beam needs python3")
	l.h.Stub("python3", `case "$*" in *library.py*) echo "$*" >>'`+l.h.Path("library-py-runs")+`' ;; esac; exec '`+python+`' "$@"`)
	t.Cleanup(func() {
		if b, _ := os.ReadFile(l.h.Path("library-py-runs")); contract.InGo() && len(b) > 0 {
			t.Errorf("the Go beam handed beam library back, and library.py ran:\n%s", b)
		}
	})
	t.Cleanup(l.nothingLeaked)
	return l
}

func (l *libraries) keys(elem ...string) string {
	return l.h.Path(append([]string{"config", "beam", "keys", "library"}, elem...)...)
}

// put sets up jf and px as beam library add leaves them, written rather than asked for, after
// the config's lines set.
func (l *libraries) put(set ...string) {
	l.t.Helper()
	l.h.Config(append(set, `BEAM_LIBRARY_jf='jellyfin `+l.jf.URL+` user=u1 server=jf-1'`,
		`BEAM_LIBRARY_px='plex `+l.px.URL+` server=px-1'`)...)
	if err := os.MkdirAll(l.keys(), 0o700); err != nil {
		l.t.Fatal(err)
	}
	l.token("jf", object{"url": l.jf.URL, "token": token})
	l.token("px", object{"url": l.px.URL, "token": token})
}

func (l *libraries) token(name string, o object) {
	l.t.Helper()
	b, _ := json.Marshal(o)
	l.h.File(filepath.Join("config", "beam", "keys", "library", name+".token"), string(b)+"\n", 0o600)
}

// beam runs beam library with these arguments, on home h (l's, or one With more).
func (l *libraries) beam(h *contract.Home, args ...string) *contract.Result {
	l.t.Helper()
	r := h.Beam(append([]string{"library"}, args...)...)
	l.shown = append(l.shown, r.Out, r.Err)
	return r
}

// rows is what beam library <args> --json lists.
func (l *libraries) rows(h *contract.Home, args ...string) []object {
	l.t.Helper()
	r := l.beam(h, append(args, "--json")...)
	var rows []object
	if err := json.Unmarshal([]byte(r.Out), &rows); r.Code != 0 || err != nil {
		l.t.Fatalf("beam library %s --json: exit %d, %v\nstdout %q\nstderr %q", strings.Join(args, " "), r.Code, err, r.Out, r.Err)
	}
	return rows
}

// eachCommand: every command of beam library works, with both libraries.
func (l *libraries) eachCommand() {
	t := l.t
	t.Helper()
	var listed [][3]any
	for _, r := range l.rows(l.h, "list") {
		listed = append(listed, [3]any{r["name"], r["url"], r["signed_in"]})
	}
	if want := [][3]any{{"jf", l.jf.URL, true}, {"px", l.px.URL, true}}; !equal(listed, want) {
		t.Errorf("list: %v, want %v", listed, want)
	}
	if n := len(l.rows(l.h, "recent")); n != 5 {
		t.Errorf("recent: %d rows, want 5", n)
	}
	if n := len(l.rows(l.h.Input("zanzibar\n"), "search", "--stdin")); n != 7 {
		t.Errorf("search: %d rows, want 7", n)
	}
	// Beam's own session ends at the address the line comes to
	l.token("jf", object{"url": l.jf.URL, "token": token, "session": true})
	if r := l.beam(l.h, "remove", "jf"); r.Code != 0 || !strings.Contains(r.Out, "removed the library jf\n") {
		t.Errorf("remove jf: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	if paths := l.jf.paths(); len(paths) == 0 || paths[len(paths)-1] != "/Sessions/Logout" {
		t.Errorf("jf was asked for %v, last not /Sessions/Logout", paths)
	}
	if _, err := os.Stat(l.keys("jf.token")); !os.IsNotExist(err) {
		t.Errorf("jf's token is still there (%v)", err)
	}
	// Each command is handled by Go once, including through the compatibility launcher.
	want := []string{"beam library list --json", "beam library recent --json", "beam library search --stdin --json", "beam library remove jf"}
	if runs := l.h.CoreRuns(); !slices.Equal(runs, want) {
		t.Errorf("beam-core ran %q, want %q", runs, want)
	}
}

func equal(a, b [][3]any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// nothingLeaked: the token isn't in anything beam printed, nor in a file but its own; the
// titles and the searches aren't in the log.
func (l *libraries) nothingLeaked() {
	t := l.t
	for _, text := range l.shown {
		if strings.Contains(text, token) {
			t.Errorf("printed the token: %q", text)
		}
	}
	filepath.WalkDir(l.h.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || filepath.Dir(path) == l.keys() {
			return nil
		}
		b, _ := os.ReadFile(path)
		if strings.Contains(string(b), token) {
			t.Errorf("saved the token in %s", path)
		}
		if strings.HasPrefix(d.Name(), "beam.log") {
			for _, word := range private {
				if strings.Contains(string(b), word) {
					t.Errorf("%q is in the log", word)
				}
			}
		}
		return nil
	})
}

// ---------- plain settings and the remaining Bash compatibility route ----------

const notPlain = "settings are plain NAME=value lines, comments and blank lines, which Beam doesn't run as shell; this one isn't"

func TestPlainSettings(t *testing.T) {
	l := newLibraries(t)
	l.put()
	l.eachCommand()
}

func TestAConfigOnlyAShellReads(t *testing.T) {
	l := newLibraries(t)
	l.put("if true; then WHO=u1; fi")
	beforeJF, err := os.ReadFile(l.keys("jf.token"))
	if err != nil {
		t.Fatal(err)
	}
	beforePX, err := os.ReadFile(l.keys("px.token"))
	if err != nil {
		t.Fatal(err)
	}
	conf := l.h.Path("config/beam/config")
	before, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"list"}, {"recent"}, {"search", "x"}, {"remove", "jf"}, {"forget", "px"}, {"add", "jellyfin", l.jf.URL, "--name", "extra", "--user", user}} {
		l.beam(l.h, args...).Want(2, "", "beam: "+conf+":1: "+notPlain+"\n")
	}
	for path, want := range map[string][]byte{conf: before, l.keys("jf.token"): beforeJF, l.keys("px.token"): beforePX} {
		if got, err := os.ReadFile(path); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s changed (%v)", path, err)
		}
	}
	if len(l.jf.paths()) != 0 || len(l.px.paths()) != 0 {
		t.Error("invalid settings reached a library server")
	}
}

func TestLibraryCacheDirectoryFromEnvironment(t *testing.T) {
	l := newLibraries(t)
	l.put()
	cache := l.h.Path("elsewhere")
	rows := l.rows(l.h.With("XDG_CACHE_HOME="+cache), "recent", "--library", "jf")
	if len(rows) == 0 {
		t.Fatal("recent returned no videos")
	}
	thumb, ok := rows[0]["thumb"].(string)
	if !ok || filepath.Dir(thumb) != filepath.Join(cache, "beam", "thumbs") {
		t.Errorf("recent did not use the selected cache: %v", rows)
	}
}

func TestReadOnlyLibraryRejectsShellCommands(t *testing.T) {
	l := newLibraries(t)
	l.put(`printf x >> "$HOME/library-config-runs"`)
	for _, args := range [][]string{{"list"}, {"search", "zanzibar"}, {"recent"}} {
		l.beam(l.h, args...).Want(2, "", "beam: "+l.h.Path("config/beam/config")+":1: "+notPlain+"\n")
	}
	got, err := os.ReadFile(l.h.Path("library-config-runs"))
	if contract.InGo() {
		if !os.IsNotExist(err) {
			t.Errorf("Go ran shell settings: %q (%v)", got, err)
		}
	} else if err != nil || string(got) != "xxx" {
		t.Errorf("Bash compatibility settings ran %d times: %q (%v)", len(got), got, err)
	}
	if len(l.jf.paths()) != 0 || len(l.px.paths()) != 0 {
		t.Error("invalid settings reached a library server")
	}
}

func TestReadOnlyLibraryStopsAtShellConfigExit(t *testing.T) {
	l := newLibraries(t)
	l.put(`printf x >> "$HOME/library-config-runs"`, `printf 'Settings stopped\n' >&2`, "exit 7")
	if contract.InGo() {
		l.beam(l.h, "list", "--json").Want(2, "", "beam: "+l.h.Path("config/beam/config")+":1: "+notPlain+"\n")
		if _, err := os.Stat(l.h.Path("library-config-runs")); !os.IsNotExist(err) {
			t.Errorf("Go ran shell settings: %v", err)
		}
	} else {
		l.beam(l.h, "list", "--json").Want(7, "", "Settings stopped\n")
		if got, err := os.ReadFile(l.h.Path("library-config-runs")); err != nil || string(got) != "x" {
			t.Errorf("exiting shell config ran %d times: %q (%v)", len(got), got, err)
		}
	}
}

func TestLibraryShellPromptIsRejected(t *testing.T) {
	for _, args := range [][]string{{"list", "--json"}, {"remove", "jf"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			l := newLibraries(t)
			l.put(`printf x >> "$HOME/library-config-runs"`, `read -r -p 'Library config answer: ' reply`)
			want := "beam: " + l.h.Path("config/beam/config") + ":1: " + notPlain
			if contract.InGo() {
				l.beam(l.h, args...).Want(2, "", want+"\n")
				if _, err := os.Stat(l.h.Path("library-config-runs")); !os.IsNotExist(err) {
					t.Errorf("Go ran shell settings: %v", err)
				}
			} else {
				terminal := l.h.Terminal(append([]string{"library"}, args...)...)
				l.h.Within(5*time.Second, "the shell compatibility prompt", func() bool {
					return strings.Contains(terminal.Screen(), "Library config answer: ")
				})
				terminal.Type("okay\n")
				if r := terminal.End(); r.Code != 2 || !strings.Contains(terminal.Screen(), want) || strings.Count(terminal.Screen(), "Library config answer: ") != 1 {
					t.Errorf("exit %d, terminal %q", r.Code, terminal.Screen())
				}
			}
			if _, err := os.Stat(l.keys("jf.token")); err != nil {
				t.Errorf("library token changed: %v", err)
			}
		})
	}
}

// failSave makes the settings lock unavailable only after the server has
// authenticated the caller and Beam is about to commit the new token and config.
// A directory at the lock file's location fails deterministically, including as
// root. The existing config stays readable for the sign-out safety check.
func (l *libraries) failSave() {
	l.t.Helper()
	l.jf.mu.Lock()
	l.jf.beforeReply = func(a asked) {
		if a.Path != "/System/Info" {
			return
		}
		path := l.h.Path("state/beam/settings.lock")
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			l.t.Errorf("replace settings lock: %v", err)
			return
		}
		if err := os.MkdirAll(path, 0o700); err != nil {
			l.t.Errorf("make settings lock unavailable: %v", err)
		}
	}
	l.jf.mu.Unlock()
}

func TestLibraryAddSignsOutWhenTheSaveFails(t *testing.T) {
	l := newLibraries(t)
	l.h.Config()
	l.failSave()
	r := l.beam(l.h.Input(password+"\n"), "add", "jellyfin", l.jf.URL, "--name", "extra", "--user", user)
	const reason = "couldn't save the library"
	if r.Code != 1 || r.Out != "" || !strings.Contains(r.Err, reason) {
		t.Fatalf("add: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	if paths := l.jf.paths(); !slices.Contains(paths, "/Users/AuthenticateByName") ||
		len(paths) == 0 || paths[len(paths)-1] != "/Sessions/Logout" {
		t.Errorf("failed save did not end the password session: requests %v", paths)
	}
	if _, err := os.Stat(l.keys("extra.token")); !os.IsNotExist(err) {
		t.Errorf("extra token after the failed save: %v", err)
	}
}

func TestLibraryAddKeepsAReissuedTokenWhenTheSaveFails(t *testing.T) {
	l := newLibraries(t)
	l.put()
	l.failSave()
	r := l.beam(l.h.Input(password+"\n"), "add", "jellyfin", l.jf.URL, "--name", "extra", "--user", user)
	if r.Code != 1 || r.Out != "" || !strings.Contains(r.Err, "couldn't save the library") {
		t.Fatalf("add: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	if paths := l.jf.paths(); !slices.Equal(paths, []string{"/Users/AuthenticateByName", "/System/Info"}) {
		t.Errorf("failed add touched the saved library's session: requests %v", paths)
	}
}

func TestLibraryAddKeepsAnAPIKeyWhenTheSaveFails(t *testing.T) {
	l := newLibraries(t)
	l.put()
	l.failSave()
	r := l.beam(l.h.Input(token+"\n"), "add", "jellyfin", l.jf.URL, "--name", "extra", "--api-key")
	if r.Code != 1 || r.Out != "" || !strings.Contains(r.Err, "couldn't save the library") {
		t.Fatalf("add: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	if paths := l.jf.paths(); !slices.Equal(paths, []string{"/System/Info"}) {
		t.Errorf("adding an API key sent unexpected requests: %v", paths)
	}
}

// One not even bash can read: it says why, both ways, and nothing is changed.
func TestOneNotEvenAShellReads(t *testing.T) {
	l := newLibraries(t)
	l.put("if then")
	for _, args := range [][]string{{"list"}, {"recent"}, {"search", "x"}, {"remove", "jf"}} {
		r := l.beam(l.h, args...)
		if contract.InGo() {
			r.Want(2, "", "beam: "+l.h.Path("config/beam/config")+":1: "+notPlain+"\n")
		} else if r.Code == 0 || r.Out != "" || !strings.Contains(r.Err, "syntax error") || strings.Contains(r.Err, "Traceback") {
			t.Errorf("beam library %s: exit %d, stdout %q, stderr %q", strings.Join(args, " "), r.Code, r.Out, r.Err)
		}
	}
	if _, err := os.Stat(l.keys("jf.token")); err != nil {
		t.Errorf("jf's token: %v", err)
	}
}

// ---------- beam-core's alone ----------

// tooOld is what beam says when its beam-core is older than library needs.
func tooOld(h *contract.Home, api string) string {
	return "beam: the media libraries (beam library) need a newer beam-core (" + h.Path("install", "bin", "beam-core") +
		" offers " + api + ", they need 17); rebuild beam-core: ./install.sh in the checkout (it needs Go), or update " +
		"Beam's package\n"
}

func TestSceneChecksLibraryAPIBeforeRunningEarlierLines(t *testing.T) {
	t.Parallel()
	h := contract.New(t).With("BEAM_NO_CORE=1")
	if err := os.MkdirAll(h.Path("config", "beam", "scenes"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.File("config/beam/scenes/library-example", "tvs\nlibrary list\n", 0o600)
	h.File("install/bin/beam-core", "#!/bin/sh\n[ \"$1\" != --api ] || { echo 16; exit; }\nexit 127\n", 0o755)
	r := h.Beam("library-example")
	if r.Code != 1 || r.Out != "" || !strings.HasSuffix(r.Err, tooOld(h, "16")) {
		t.Errorf("the older core must stop the whole scene: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
}

func TestSceneUsingPlainSettingsCanRunLibrary(t *testing.T) {
	l := newLibraries(t)
	l.put("WHO=u1")
	if err := os.MkdirAll(l.h.Path("config", "beam", "scenes"), 0o700); err != nil {
		t.Fatal(err)
	}
	l.h.File("config/beam/scenes/library-example", "library list --json\n", 0o600)
	r := l.h.Beam("library-example")
	const command = "> beam library list --json\n"
	var rows []object
	if data, ok := strings.CutPrefix(r.Out, command); r.Code != 0 || r.Err != "" || !ok ||
		json.Unmarshal([]byte(data), &rows) != nil || len(rows) != 2 || rows[0]["name"] != "jf" {
		t.Errorf("scene: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
}

// An older beam-core, which hands a config only a shell reads back: beam says to rebuild it.
// One that hands it back all the same isn't run again.
func TestTheLibraryNeedsTheAPIThatBroughtAllOfIt(t *testing.T) {
	l := newLibraries(t)
	l.put()
	older := func(api string) {
		l.h.File("install/bin/beam-core", "#!/bin/sh\n"+
			`[ "$1" != --api ] || { echo '`+api+`'; exit; }`+"\n"+
			`echo "$*" >>'`+l.h.Path("core-runs")+"'\n"+
			`case "$*" in "beam library"*) shift; BEAM_CORE_DECLINED=1 exec "$BEAM_SCRIPT" "$@" ;; esac`+"\n"+
			"exit 127\n", 0o755)
	}
	for _, api := range []string{"no tool called --api", "13", "16"} {
		older(api)
		r := l.beam(l.h, "list")
		seen := api
		if api[0] == 'n' {
			seen = "0"
		}
		var said []string
		for _, line := range strings.SplitAfter(r.Err, "\n") {
			if !strings.Contains(line, "is from a different Beam") {
				said = append(said, line)
			}
		}
		if r.Code != 1 || r.Out != "" || strings.Count(r.Err, "is from a different Beam") != 1 ||
			strings.Join(said, "") != tooOld(l.h, seen) {
			t.Errorf("a beam-core of API %s: exit %d, stdout %q, stderr %q", api, r.Code, r.Out, r.Err)
		}
	}
	older("17")
	os.Remove(l.h.Path("core-runs"))
	r := l.beam(l.h, "list")
	var said []string
	for _, line := range strings.SplitAfter(r.Err, "\n") {
		if !strings.Contains(line, "is from a different Beam") {
			said = append(said, line)
		}
	}
	if r.Code != 1 || r.Out != "" || strings.Count(r.Err, "is from a different Beam") != 1 ||
		!strings.HasPrefix(strings.Join(said, ""), "beam: beam library can't read the settings (") ||
		!slices.Equal(l.h.CoreRuns(), []string{"beam library list"}) {
		t.Errorf("one that hands it back all the same: exit %d, stdout %q, stderr %q, beam-core ran %q",
			r.Code, r.Out, r.Err, l.h.CoreRuns())
	}
}
