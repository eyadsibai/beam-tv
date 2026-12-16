//go:build linux || darwin

package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type args = map[string]any

// realPath is path with its links followed.
func realPath(t *testing.T, path string) string {
	t.Helper()
	p, err := filepath.EvalSymlinks(path)
	must(t, err)
	return p
}

// rejected calls a tool that must refuse, saying says; it runs nothing but the lookups (beam
// tvs and beam scenes).
func rejected(t *testing.T, h *home, c *client, name string, a args, says string) {
	t.Helper()
	before := len(h.calls())
	r := c.call(name, a)
	if r["isError"] != true || !strings.Contains(text(r), says) {
		t.Errorf("%s %v: %v, want an error saying %q", name, a, r, says)
	}
	for _, argv := range h.calls()[before:] {
		if !(len(argv) >= 2 && slices.Equal(argv[len(argv)-2:], []string{"tvs", "--json"})) && argv[len(argv)-1] != "scenes" {
			t.Errorf("%s %v ran beam %q", name, a, argv)
		}
	}
}

func TestToolsRunTheseBeamCommands(t *testing.T) {
	h, c := newTools(t)
	video := h.Path("film.mkv")
	h.File("film.mkv", "x", 0o600)
	for _, cs := range []struct {
		name string
		args args
		argv []string
	}{
		{"status", nil, []string{"status", "--json"}},
		{"list_tvs", nil, []string{"tvs", "--json"}},
		{"list_speakers", nil, []string{"speakers", "--json"}},
		{"power_on", nil, []string{"tv", "on"}},
		{"power_on", args{"wait": false}, []string{"tv", "on"}},
		{"power_off", args{"tv": "bedroom"}, []string{"-t", "bedroom", "tv", "off"}},
		{"power_on", args{"wait": true}, []string{"wait-tv", "40"}},
		{"volume", args{"action": "set", "level": 0}, []string{"vol", "0"}},
		{"volume", args{"action": "set", "level": 100}, []string{"vol", "100"}},
		{"volume", args{"action": "up"}, []string{"vol", "up"}},
		{"volume", args{"action": "down"}, []string{"vol", "down"}},
		{"volume", args{"action": "mute"}, []string{"mute"}},
		{"volume", args{"action": "unmute", "tv": "living_room"}, []string{"-t", "living_room", "unmute"}},
		{"open_app", args{"app": "prime video"}, []string{"tv", "app", "prime video"}},
		{"press_key", args{"keys": []string{"DOWN", "DOWN", "ENTER"}}, []string{"tv", "key", "DOWN", "DOWN", "ENTER"}},
		{"type_text", args{"text": "dune part two"}, typed("dune part two")},
		{"type_text", args{"text": "dune ", "enter": true}, typed("dune ", "--enter")},
		{"run_scene", args{"name": "movie"}, []string{"movie"}},
		{"cast", args{"source": video}, []string{"cast", "--stdin", "<stdin>", realPath(t, video) + "\n"}},
		{"cast", args{"source": "https://example.com/v?a=1&b=2"}, []string{"cast", "--stdin", "<stdin>", "https://example.com/v?a=1&b=2\n"}},
		{"cast_control", args{"action": "pause"}, []string{"cast", "pause"}},
		{"cast_control", args{"action": "next"}, []string{"cast", "next"}},
		{"cast_control", args{"action": "stop"}, []string{"cast", "stop"}},
		{"cast_control", args{"action": "status"}, []string{"cast", "status", "--json"}},
		// Links, paths and searches go on stdin, never in a command line (any program can read those)
		{"youtube_search", args{"query": "lofi"}, []string{"tv", "ytsearch", "--stdin", "<stdin>", "lofi\n"}},
		{"youtube_play", args{"video": "dQw4w9WgXcQ"}, []string{"tv", "youtube", "--stdin", "<stdin>", "dQw4w9WgXcQ\n"}},
		{"youtube_play", args{"video": "https://youtu.be/dQw4w9WgXcQ"}, []string{"tv", "youtube", "--stdin", "<stdin>", "https://youtu.be/dQw4w9WgXcQ\n"}},
	} {
		c.ok(cs.name, cs.args)
		if got := h.lastCall(); !slices.Equal(got, cs.argv) {
			t.Errorf("%s %v ran beam %q, want %q", cs.name, cs.args, got, cs.argv)
		}
	}
}

func TestTVMapsToBeamTAndIsCheckedAgainstTheTVs(t *testing.T) {
	h, c := newTools(t)
	c.ok("status", args{"tv": "bedroom"})
	h.wantLastCall("-t", "bedroom", "status", "--json")
	rejected(t, h, c, "status", args{"tv": "kitchen"}, "no TV called 'kitchen'")
	rejected(t, h, c, "status", args{"tv": "bed"}, "no TV called") // no prefixes: exact names
	rejected(t, h, c, "status", args{"tv": "-x"}, "tv")
	rejected(t, h, c, "status", args{"tv": "Bedroom"}, "tv")
	rejected(t, h, c, "status", args{"tv": 3}, "tv must be a string")
}

func TestJSONComesBackAsBeamPrintedIt(t *testing.T) {
	_, c := newTools(t)
	var tvs []map[string]any
	must(t, json.Unmarshal([]byte(c.ok("list_tvs", nil)), &tvs))
	var status map[string]map[string]any
	must(t, json.Unmarshal([]byte(c.ok("status", nil)), &status))
	if len(tvs) < 2 || tvs[1]["name"] != "bedroom" || status["tv"]["on"] != true {
		t.Errorf("%v, %v", tvs, status)
	}
	var rows []map[string]any
	must(t, json.Unmarshal([]byte(c.ok("youtube_search", args{"query": "lofi", "limit": 3})), &rows))
	var ids []any
	for _, r := range rows {
		ids = append(ids, r["id"])
	}
	if !slices.Equal(ids, []any{"abcdefghij0", "abcdefghij1", "abcdefghij2"}) || len(rows[0]) != 4 ||
		rows[0]["title"] == nil || rows[0]["channel"] == nil || rows[0]["duration"] == nil {
		t.Errorf("%v", rows)
	}
	must(t, json.Unmarshal([]byte(c.ok("youtube_search", args{"query": "lofi"})), &rows))
	if len(rows) != 10 {
		t.Errorf("%d rows, want 10", len(rows))
	}
}

func TestAFailingCommandIsAnErrorResult(t *testing.T) {
	_, c := newTools(t)
	if r := c.call("open_app", args{"app": "broken"}); r["isError"] != true || !strings.Contains(text(r), "lgtv: no app called broken") {
		t.Errorf("%v", r)
	}
}

func TestAMissingBeamIsAnErrorResultNotACrash(t *testing.T) {
	h, c := newTools(t)
	must(t, os.Remove(h.Path("install/bin/beam")))
	if r := c.call("status", nil); r["isError"] != true || !strings.Contains(text(r), "can't run") {
		t.Errorf("%v", r)
	}
	c.pong()
}

func TestArgumentChecks(t *testing.T) {
	h, c := newTools(t)
	video := h.Path("film.mkv")
	h.File("film.mkv", "x", 0o600)
	must(t, os.Mkdir(h.Path("folder"), 0o700))
	h.File("notes.txt", "secret", 0o600)
	h.File("film.mkv.key", "secret", 0o600)
	must(t, os.Symlink(video, h.Path("link.mkv")))
	for _, cs := range []struct {
		name string
		args args
		says string
	}{
		{"status", args{"nope": 1}, "unknown argument"},
		{"list_tvs", args{"tv": "bedroom"}, "unknown argument"},
		{"power_on", args{"wait": "yes"}, "wait must be true or false"},
		{"power_on", args{"state": "on"}, "unknown argument 'state'"},
		{"power_off", args{"wait": true}, "unknown argument 'wait'"},
		{"volume", args{"action": "set"}, "level goes with action set"},
		{"volume", args{"action": "up", "level": 5}, "level goes with action set"},
		{"volume", args{"action": "set", "level": 101}, "level must be 0 to 100"},
		{"volume", args{"action": "set", "level": -1}, "level must be 0 to 100"},
		{"volume", args{"action": "set", "level": 5.5}, "whole number"},
		{"volume", args{"action": "set", "level": true}, "whole number"},
		{"volume", args{"action": "set", "level": "20"}, "whole number"},
		{"volume", args{"action": "louder"}, "action must be one of"},
		{"open_app", args{"app": ""}, "app must be"},
		{"open_app", args{"app": "--help"}, "can't start with '-'"},
		{"open_app", args{"app": " -x"}, "can't start with '-'"},
		{"open_app", args{"app": "net\nflix"}, "control characters"},
		{"open_app", args{"app": strings.Repeat("x", 101)}, "app must be"},
		{"press_key", args{"keys": []string{}}, "keys must have 1 to 20"},
		{"press_key", args{"keys": []string{"POWER"}}, "keys must be one of"},
		{"press_key", args{"keys": []string{"up"}}, "keys must be one of"},
		{"press_key", args{"keys": slices.Repeat([]string{"UP"}, 21)}, "keys must have 1 to 20"},
		{"press_key", args{"keys": "UP"}, "keys must be a list"},
		{"type_text", args{"text": "-n"}, "can't start with '-'"},
		{"type_text", args{"text": "a\tb"}, "control characters"},
		{"type_text", args{"text": "   "}, "text is empty"},
		{"type_text", args{"text": strings.Repeat("x", 301)}, "text must be"},
		{"run_scene", args{"name": "party"}, "no scene called 'party'"},
		{"run_scene", args{"name": "status"}, "no scene called 'status'"},
		{"run_scene", args{"name": "mcp"}, "no scene called 'mcp'"},
		{"cast_control", args{"action": "pause", "tv": "bedroom"}, "unknown argument 'tv'"},
		{"run_scene", args{"name": "../movie"}, "name isn't a valid value"},
		{"run_scene", args{"name": "-t"}, "name isn't a valid value"},
		{"cast", args{"source": "film.mkv"}, "absolute path"},
		{"cast", args{"source": "-x"}, "can't start with '-'"},
		{"cast", args{"source": h.Path("missing.mkv")}, "no such file"},
		{"cast", args{"source": h.Path("folder")}, "not a regular file"},
		{"cast", args{"source": "/dev/null"}, "not a regular file"},
		{"cast", args{"source": h.Path("notes.txt")}, "not a video file"},
		{"cast", args{"source": h.Path("film.mkv.key")}, "not a video file"},
		{"cast", args{"source": "ftp://example.com/v"}, "absolute path"},
		{"cast", args{"source": "file:///etc/passwd"}, "absolute path"},
		{"cast", args{"source": "https://exa mple.com"}, "absolute path"},
		{"cast_control", args{"action": "quit"}, "action must be one of"},
		{"cast_control", args{"action": "jump"}, "action must be one of"},
		{"youtube_search", args{"query": "--exec"}, "can't start with '-'"},
		{"youtube_search", args{"query": "a", "limit": 0}, "limit must be 1 to 15"},
		{"youtube_play", args{"video": "short"}, "11-character"},
		{"youtube_play", args{"video": "--help"}, "11-character"},
		{"youtube_play", args{"video": "-dQw4w9WgXcQ"}, "11-character"},
		{"youtube_play", args{"video": "https://evil.example/watch?v=dQw4w9WgXcQ"}, "11-character"},
		{"youtube_play", args{"video": "http://youtube.com/watch?v=dQw4w9WgXcQ"}, "11-character"},
	} {
		rejected(t, h, c, cs.name, cs.args, cs.says)
	}
	// A link to a regular file is fine: it's cast by the path given
	c.ok("cast", args{"source": h.Path("link.mkv")})
	h.wantLastCall("cast", "--stdin", "<stdin>", realPath(t, video)+"\n")
}

func TestCastGetsTheFileThatWasChecked(t *testing.T) {
	h, c := newTools(t)
	// media -> real/sub, so media/../clip.mkv is real/clip.mkv, not the clip.mkv beside media
	must(t, os.MkdirAll(h.Path("real/sub"), 0o700))
	h.File("real/clip.mkv", "x", 0o600)
	h.File("clip.mkv", "decoy", 0o600)
	must(t, os.Symlink(h.Path("real/sub"), h.Path("media")))
	c.ok("cast", args{"source": h.Dir + "/media/../clip.mkv"})
	h.wantLastCall("cast", "--stdin", "<stdin>", realPath(t, h.Path("real/clip.mkv"))+"\n")
	// A link to something that isn't a video is checked as what it points to
	h.File("key", "secret", 0o600)
	must(t, os.Symlink(h.Path("key"), h.Path("key.mkv")))
	rejected(t, h, c, "cast", args{"source": h.Path("key.mkv")}, "not a video file")
	// A link to a name with a line break: cast reads one path a line, so it would be two
	h.File("two\nlines.mkv", "x", 0o600)
	must(t, os.Symlink(h.Path("two\nlines.mkv"), h.Path("link.mkv")))
	rejected(t, h, c, "cast", args{"source": h.Path("link.mkv")}, "control characters")
}

func TestAYouTubeIDStartingWithADashGoesAsALink(t *testing.T) {
	h, c := newTools(t)
	c.ok("youtube_play", args{"video": "-dQw4w9WgXc"})
	h.wantLastCall("tv", "youtube", "--stdin", "<stdin>", "https://www.youtube.com/watch?v=-dQw4w9WgXc\n")
}

func TestTVNamesListTVsReturnsAreAccepted(t *testing.T) {
	h, c := newTools(t)
	long := strings.Repeat("a", 65)
	c.ok("status", args{"tv": long})
	h.wantLastCall("-t", long, "status", "--json")
}

func TestCastControlHasNoTV(t *testing.T) {
	h, c := newTools(t)
	_, all := tools(t, c)
	if _, ok := all["cast_control"]["inputSchema"].(map[string]any)["properties"].(map[string]any)["tv"]; ok {
		t.Error("cast_control has a tv")
	}
	c.ok("cast_control", args{"action": "pause"})
	h.wantLastCall("cast", "pause")
}

// ---- what a call runs in, and what comes back ----

func TestTheEnvironmentAToolRunsIn(t *testing.T) {
	// The one the app gave the server, and beam's own folder on PATH, after the rest: an app's
	// PATH may not have Beam's other tools
	h, c := newTools(t)
	c.ok("list_tvs", nil)
	env, err := h.environment()
	must(t, err)
	if env["PATH"] != h.Path("bin")+":"+h.Path("install/bin") || env["HOME"] != h.Dir {
		t.Errorf("PATH %v, HOME %v", env["PATH"], env["HOME"])
	}
	// Each run asks: the server may outlive an update of beam-core
	for _, v := range []string{"BEAM_SCRIPT", "BEAM_CORE_DECLINED", "BEAM_ERRFILE", "BEAM_LOG_CMD", "BEAM_LOG_START", "BEAM_CORE_API_SEEN"} {
		if _, ok := env[v]; ok {
			t.Errorf("%s is set: %v", v, env[v])
		}
	}
}

func TestALongAnswerIsCutShort(t *testing.T) {
	h, c := newTools(t)
	h.beamScript(`head -c 200000 /dev/zero | tr '\0' x`)
	if got, want := c.ok("status", nil), strings.Repeat("x", 65536)+"\n[cut short]"; got != want {
		t.Errorf("%d bytes, ending %q; want %d", len(got), got[max(0, len(got)-20):], len(want))
	}
}

func TestWhatAFailureSays(t *testing.T) {
	h, c := newTools(t)
	var last20 []string
	for i := 11; i <= 30; i++ {
		last20 = append(last20, fmt.Sprint(i))
	}
	for _, cs := range []struct{ script, says string }{
		{"seq 30 >&2; exit 3", "beam status --json failed: " + strings.Join(last20, "\n")},
		{"echo on stdout; exit 1", "beam status --json failed: on stdout"},
		{"exit 7", "beam status --json failed: exit status 7"},
		{"kill -9 $$", "beam status --json failed: exit status -9"},
		{"exit 0", "done"},
	} {
		h.beamScript(cs.script)
		r := c.call("status", nil)
		if content, _ := json.Marshal(r["content"]); string(content) != `[{"text":`+quote(cs.says)+`,"type":"text"}]` {
			t.Errorf("%s: %s", cs.script, content)
		}
	}
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
