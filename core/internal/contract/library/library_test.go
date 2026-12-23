//go:build linux || darwin

// Package library is beam library's contract: Jellyfin and Plex set up, listed, searched and
// removed, against a server of each kind on 127.0.0.1 (standins_test.go).
//
// After each test credential checks cover Beam's output and files, plus titles and queries
// in Beam's log.
package library

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/pelletier/go-toml/v2"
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
	return newLibrariesWith(t, jellyfin)
}

func newLibrariesWith(t *testing.T, jf func(*testing.T) *server) *libraries {
	t.Parallel()
	l := &libraries{t: t, jf: jf(t), px: plex(t)}
	l.h = contract.New(t).With("no_proxy=127.0.0.1", "NO_PROXY=127.0.0.1")
	// These commands don't control a TV or a speaker. Record any unexpected device tool.
	for _, tool := range []string{"lgtv", "samsungtv", "androidtv", "cectv", "cast", "dlna", "tv-screen", "sonos", "uv", "cec-client", "adb", "avahi-resolve"} {
		l.h.Stub(tool, `echo "`+tool+`" >> "$HOME/device-runs"; exit 99`)
	}
	t.Cleanup(l.nothingLeaked)
	return l
}

func (l *libraries) keys(elem ...string) string {
	return l.h.Path(append([]string{"config", "beam", "keys", "library"}, elem...)...)
}

// put sets up jf and px as beam library add leaves them, written rather than asked for, after
// the config's lines set.
func (l *libraries) put(set ...string) { l.putLibraries([]string{"jf", "px"}, set...) }

func (l *libraries) putOnly(names ...string) { l.putLibraries(names) }

func (l *libraries) putLibraries(names []string, set ...string) {
	l.t.Helper()
	lines := map[string]string{"jf": libraryTOML("jf", "jellyfin", l.jf.URL, "u1", "jf-1"),
		"px": libraryTOML("px", "plex", l.px.URL, "", "px-1")}
	urls := map[string]string{"jf": l.jf.URL, "px": l.px.URL}
	for _, name := range names {
		set = append(set, lines[name])
	}
	l.h.ConfigTOML(strings.Join(set, "\n") + "\n")
	if err := os.MkdirAll(l.keys(), 0o700); err != nil {
		l.t.Fatal(err)
	}
	for _, name := range names {
		l.token(name, object{"url": urls[name], "token": token})
	}
}

// libraryTOML is the native table emitted by library add.
func libraryTOML(name, kind, url, user, server string) string {
	text := fmt.Sprintf("[library.%s]\nkind = %s\nurl = %s\n", contract.TOMLKey(name), contract.TOMLString(kind), contract.TOMLString(url))
	if user != "" {
		text += "user = " + contract.TOMLString(user) + "\n"
	}
	if server != "" {
		text += "server = " + contract.TOMLString(server) + "\n"
	}
	return text
}

func (l *libraries) token(name string, o object) {
	l.t.Helper()
	b, _ := json.Marshal(o)
	l.h.File(filepath.Join("config", "beam", "keys", "library", name+".token"), string(b)+"\n", 0o600)
}

// beam runs beam library with these arguments, on home h (l's, or one With more).
func (l *libraries) beam(h *contract.Home, args ...string) *contract.Result {
	l.t.Helper()
	return l.call(h, append([]string{"library"}, args...)...)
}

func (l *libraries) call(h *contract.Home, args ...string) *contract.Result {
	l.t.Helper()
	r := h.Beam(args...)
	l.shown = append(l.shown, r.Out, r.Err)
	return r
}

// rows is what beam library <args> --json lists.
func (l *libraries) rows(h *contract.Home, args ...string) []object {
	l.t.Helper()
	return l.rowsWithError(h, "", args...)
}

func (l *libraries) rowsWithError(h *contract.Home, stderr string, args ...string) []object {
	l.t.Helper()
	r := l.beam(h, append(args, "--json")...)
	r.WantMatch(0, `\[.*\]\n`, regexp.QuoteMeta(stderr))
	var rows []object
	if err := json.Unmarshal([]byte(r.Out), &rows); r.Code != 0 || err != nil {
		l.t.Fatalf("beam library %s --json: exit %d, %v\nstdout %q\nstderr %q", strings.Join(args, " "), r.Code, err, r.Out, r.Err)
	}
	return rows
}

func (l *libraries) ids(args ...string) []string {
	l.t.Helper()
	return rowIDs(l.t, l.rows(l.h, args...))
}

func rowIDs(t *testing.T, rows []object) []string {
	t.Helper()
	var ids []string
	for _, row := range rows {
		id, ok := row["id"].(string)
		if !ok {
			t.Fatal("a library row is missing its ID")
		}
		ids = append(ids, id)
	}
	return ids
}

func (l *libraries) configPath() string    { return l.h.Path("config/beam/config.toml") }
func (l *libraries) learnedPath() string   { return l.h.Path("state/beam/learned") }
func (l *libraries) positionsPath() string { return l.h.Path("state/cast/positions.json") }

func (l *libraries) read(path string) string {
	l.t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		l.t.Fatal(err)
	}
	return string(b)
}

func (l *libraries) config() string {
	l.t.Helper()
	return l.read(l.configPath())
}

func (l *libraries) log() string {
	l.t.Helper()
	return l.read(l.h.Path("state/beam/beam.log"))
}

func (l *libraries) write(path, text string) {
	l.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		l.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		l.t.Fatal(err)
	}
}

func (l *libraries) writeJSON(path string, data any) {
	l.t.Helper()
	b, err := json.Marshal(data)
	if err != nil {
		l.t.Fatal(err)
	}
	l.write(path, string(b))
}

func (l *libraries) wantToken(name string, want object) {
	l.t.Helper()
	got := decodeObject(l.t, l.read(l.keys(name+".token")))
	if !reflect.DeepEqual(got, want) {
		l.t.Errorf("wrong saved credential record for %s", name)
	}
}

func decodeObject(t *testing.T, data string) object {
	t.Helper()
	var v object
	if err := json.Unmarshal([]byte(data), &v); err != nil || v == nil {
		t.Fatalf("invalid JSON object (%v)", err)
	}
	return v
}

func wantEqual(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: got %#v, want %#v", what, got, want)
	}
}

func absent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("%s should be absent (%v)", path, err)
	}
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
	absent(t, l.h.Path("device-runs"))
	for _, text := range l.shown {
		if strings.Contains(text, token) || strings.Contains(text, password) {
			t.Error("printed a library credential")
		}
	}
	if err := filepath.WalkDir(l.h.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), password) || filepath.Dir(path) != l.keys() && strings.Contains(string(b), token) {
			t.Errorf("saved a library credential in %s", path)
		}
		if strings.HasPrefix(d.Name(), "beam.log") {
			for _, word := range private {
				if strings.Contains(string(b), word) {
					t.Errorf("%q is in the log", word)
				}
			}
		}
		return nil
	}); err != nil {
		t.Errorf("checking the home for private data: %v", err)
	}
}

// ---------- plain settings ----------

const notPlain = "invalid TOML settings"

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
	conf := l.h.Path("config/beam/config.toml")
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
	if !ok || filepath.Dir(thumb) != filepath.Join(cache, "rimokon", "thumbs") {
		t.Errorf("recent did not use the selected cache: %v", rows)
	}
}

func TestReadOnlyLibraryRejectsShellCommands(t *testing.T) {
	l := newLibraries(t)
	l.put(`printf x >> "$HOME/library-config-runs"`)
	for _, args := range [][]string{{"list"}, {"search", "zanzibar"}, {"recent"}} {
		l.beam(l.h, args...).Want(2, "", "beam: "+l.h.Path("config/beam/config.toml")+":1: "+notPlain+"\n")
	}
	got, err := os.ReadFile(l.h.Path("library-config-runs"))
	if !os.IsNotExist(err) {
		t.Errorf("Go ran shell settings: %q (%v)", got, err)
	}
	if len(l.jf.paths()) != 0 || len(l.px.paths()) != 0 {
		t.Error("invalid settings reached a library server")
	}
}

func TestReadOnlyLibraryStopsAtShellConfigExit(t *testing.T) {
	l := newLibraries(t)
	l.put(`printf x >> "$HOME/library-config-runs"`, `printf 'Settings stopped\n' >&2`, "exit 7")
	l.beam(l.h, "list", "--json").Want(2, "", "beam: "+l.h.Path("config/beam/config.toml")+":1: "+notPlain+"\n")
	if _, err := os.Stat(l.h.Path("library-config-runs")); !os.IsNotExist(err) {
		t.Errorf("Go ran shell settings: %v", err)
	}
}

func TestLibraryShellPromptIsRejected(t *testing.T) {
	for _, args := range [][]string{{"list", "--json"}, {"remove", "jf"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			l := newLibraries(t)
			l.put(`printf x >> "$HOME/library-config-runs"`, `read -r -p 'Library config answer: ' reply`)
			want := "beam: " + l.h.Path("config/beam/config.toml") + ":1: " + notPlain
			l.beam(l.h, args...).Want(2, "", want+"\n")
			if _, err := os.Stat(l.h.Path("library-config-runs")); !os.IsNotExist(err) {
				t.Errorf("Go ran shell settings: %v", err)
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
	l.h.ConfigTOML("")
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
		r.Want(2, "", "beam: "+l.h.Path("config/beam/config.toml")+":1: "+notPlain+"\n")
	}
	if _, err := os.Stat(l.keys("jf.token")); err != nil {
		t.Errorf("jf's token: %v", err)
	}
}

func TestSceneUsingPlainSettingsCanRunLibrary(t *testing.T) {
	l := newLibraries(t)
	l.put("environment.WHO = 'u1'")
	if err := os.MkdirAll(l.h.Path("config", "beam", "scenes"), 0o700); err != nil {
		t.Fatal(err)
	}
	l.h.File("config/beam/scenes/library-example", "library list --json\n", 0o600)
	r := l.h.Beam("library-example")
	const command = "> rimokon library list --json\n"
	var rows []object
	if data, ok := strings.CutPrefix(r.Out, command); r.Code != 0 || r.Err != "" || !ok ||
		json.Unmarshal([]byte(data), &rows) != nil || len(rows) != 2 || rows[0]["name"] != "jf" {
		t.Errorf("scene: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
}

// Preserve the fixture input even when it includes an apostrophe, a quote,
// a backslash or a control character that TOML must escape.
func TestLibraryTOMLEscaping(t *testing.T) {
	value := "it's \"quoted\" \\new\nline\a\v\x7f🙂"
	for _, name := range []string{"fixture", "test.name'"} {
		var doc map[string]map[string]map[string]string
		if err := toml.Unmarshal([]byte(libraryTOML(name, value, value, value, value)), &doc); err != nil {
			t.Fatal(err)
		}
		record := doc["library"][name]
		for _, field := range []string{"kind", "url", "user", "server"} {
			if got := record[field]; got != value {
				t.Errorf("%s: got %q, want %q", field, got, value)
			}
		}
	}
}
