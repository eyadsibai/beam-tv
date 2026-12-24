//go:build linux || darwin

package mcp

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func typed(text string, options ...string) []string {
	return append(append([]string{"tv", "type"}, options...), "--stdin", "<stdin>", text+"\n")
}

func TestToolsRunTheseBeamCommands(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	f.File("film.mkv", "x", 0o600)
	video := f.Path("film.mkv")
	for _, tt := range []struct {
		name string
		args object
		want []string
	}{
		{"status", nil, []string{"status", "--json"}},
		{"list_tvs", nil, []string{"tvs", "--json"}},
		{"list_speakers", nil, []string{"speakers", "--json"}},
		{"power_on", nil, []string{"tv", "on"}},
		{"power_on", object{"wait": false}, []string{"tv", "on"}},
		{"power_off", object{"tv": "bedroom"}, []string{"-t", "bedroom", "tv", "off"}},
		{"power_on", object{"wait": true}, []string{"wait-tv", "40"}},
		{"volume", object{"action": "set", "level": 0}, []string{"vol", "0"}},
		{"volume", object{"action": "set", "level": 100}, []string{"vol", "100"}},
		{"volume", object{"action": "up"}, []string{"vol", "up"}},
		{"volume", object{"action": "down"}, []string{"vol", "down"}},
		{"volume", object{"action": "mute"}, []string{"mute"}},
		{"volume", object{"action": "unmute", "tv": "living_room"}, []string{"-t", "living_room", "unmute"}},
		{"open_app", object{"app": "prime video"}, []string{"tv", "app", "prime video"}},
		{"press_key", object{"keys": []string{"DOWN", "DOWN", "ENTER"}}, []string{"tv", "key", "DOWN", "DOWN", "ENTER"}},
		{"type_text", object{"text": "dune part two"}, typed("dune part two")},
		{"type_text", object{"text": "dune ", "enter": true}, typed("dune ", "--enter")},
		{"run_scene", object{"name": "movie"}, []string{"movie"}},
		{"cast", object{"source": video}, []string{"cast", "--stdin", "<stdin>", video + "\n"}},
		{"cast", object{"source": "https://example.com/v?a=1&b=2"},
			[]string{"cast", "--stdin", "<stdin>", "https://example.com/v?a=1&b=2\n"}},
		{"cast_control", object{"action": "pause"}, []string{"cast", "pause"}},
		{"cast_control", object{"action": "next"}, []string{"cast", "next"}},
		{"cast_control", object{"action": "stop"}, []string{"cast", "stop"}},
		{"cast_control", object{"action": "status"}, []string{"cast", "status", "--json"}},
		{"youtube_search", object{"query": "lofi"}, []string{"tv", "ytsearch", "--stdin", "<stdin>", "lofi\n"}},
		{"youtube_play", object{"video": "dQw4w9WgXcQ"}, []string{"tv", "youtube", "--stdin", "<stdin>", "dQw4w9WgXcQ\n"}},
		{"youtube_play", object{"video": "https://youtu.be/dQw4w9WgXcQ"},
			[]string{"tv", "youtube", "--stdin", "<stdin>", "https://youtu.be/dQw4w9WgXcQ\n"}},
	} {
		c.ok(tt.name, tt.args)
		f.last(tt.want...)
	}
}

func TestTVNamesMapToBeamTAndAreCheckedAgainstTheList(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	c.ok("status", object{"tv": "bedroom"})
	f.last("-t", "bedroom", "status", "--json")
	for _, tt := range []struct {
		tv  any
		why string
	}{
		{"kitchen", "no TV called 'kitchen'"}, {"bed", "no TV called"},
		{"-x", "tv"}, {"Bedroom", "tv"}, {3, "tv must be a string"},
	} {
		f.reject(c, "status", object{"tv": tt.tv}, tt.why)
	}
	name := strings.Repeat("a", 65)
	c.ok("status", object{"tv": name})
	f.last("-t", name, "status", "--json")
}

func TestJSONComesBackAsBeamPrintedIt(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	var tvs []object
	decode(t, []byte(c.ok("list_tvs", nil)), &tvs)
	if len(tvs) < 2 || tvs[1]["name"] != "bedroom" {
		t.Errorf("TVs in the result: %+v", tvs)
	}
	var st object
	decode(t, []byte(c.ok("status", nil)), &st)
	same(t, st["tv"].(object)["on"], true)
	var rows []object
	decode(t, []byte(c.ok("youtube_search", object{"query": "lofi", "limit": 3})), &rows)
	var ids []any
	for _, row := range rows {
		ids = append(ids, row["id"])
	}
	same(t, ids, []string{"abcdefghij0", "abcdefghij1", "abcdefghij2"})
	if len(rows) > 0 {
		same(t, rows[0], object{"id": "abcdefghij0", "title": "t0", "channel": "c", "duration": 60})
	}
	decode(t, []byte(c.ok("youtube_search", object{"query": "lofi"})), &rows)
	same(t, len(rows), 10)
}

func TestFailingOrMissingBeamIsAnErrorResult(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	r := c.call("open_app", object{"app": "broken"})
	same(t, r["isError"], true)
	if got := content(t, r); !strings.Contains(got, "lgtv: no app called broken") {
		t.Errorf("missing reason in %q", got)
	}
	must(t, os.Remove(f.Path("install/bin/beam")))
	r = c.call("status", nil)
	same(t, r["isError"], true)
	if got := content(t, r); !strings.Contains(got, "can't run") {
		t.Errorf("missing reason in %q", got)
	}
	c.ping()
}

func TestToolArgumentChecks(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	f.File("film.mkv", "x", 0o600)
	f.File("notes.txt", "secret", 0o600)
	f.File("film.mkv.key", "secret", 0o600)
	must(t, os.Mkdir(f.Path("folder"), 0o700))
	must(t, os.Symlink(f.Path("film.mkv"), f.Path("link.mkv")))
	excessKeys := make([]string, 21)
	for i := range excessKeys {
		excessKeys[i] = "UP"
	}
	for _, tt := range []struct {
		name string
		args object
		why  string
	}{
		{"status", object{"nope": 1}, "unknown argument"},
		{"list_tvs", object{"tv": "bedroom"}, "unknown argument"},
		{"power_on", object{"wait": "yes"}, "wait must be true or false"},
		{"power_on", object{"state": "on"}, "unknown argument 'state'"},
		{"power_off", object{"wait": true}, "unknown argument 'wait'"},
		{"volume", object{"action": "set"}, "level goes with action set"},
		{"volume", object{"action": "up", "level": 5}, "level goes with action set"},
		{"volume", object{"action": "set", "level": 101}, "level must be 0 to 100"},
		{"volume", object{"action": "set", "level": -1}, "level must be 0 to 100"},
		{"volume", object{"action": "set", "level": json.Number("55e-1")}, "whole number"},
		{"volume", object{"action": "set", "level": true}, "whole number"},
		{"volume", object{"action": "set", "level": "20"}, "whole number"},
		{"volume", object{"action": "louder"}, "action must be one of"},
		{"open_app", object{"app": ""}, "app must be"},
		{"open_app", object{"app": "--help"}, "can't start with '-'"},
		{"open_app", object{"app": " -x"}, "can't start with '-'"},
		{"open_app", object{"app": "net\nflix"}, "control characters"},
		{"open_app", object{"app": strings.Repeat("x", 101)}, "app must be"},
		{"press_key", object{"keys": []string{}}, "keys must have 1 to 20"},
		{"press_key", object{"keys": []string{"POWER"}}, "keys must be one of"},
		{"press_key", object{"keys": []string{"up"}}, "keys must be one of"},
		{"press_key", object{"keys": excessKeys}, "keys must have 1 to 20"},
		{"press_key", object{"keys": "UP"}, "keys must be a list"},
		{"type_text", object{"text": "-n"}, "can't start with '-'"},
		{"type_text", object{"text": "a\tb"}, "control characters"},
		{"type_text", object{"text": "   "}, "text is empty"},
		{"type_text", object{"text": strings.Repeat("x", 301)}, "text must be"},
		{"run_scene", object{"name": "party"}, "no scene called 'party'"},
		{"run_scene", object{"name": "status"}, "no scene called 'status'"},
		{"run_scene", object{"name": "mcp"}, "no scene called 'mcp'"},
		{"cast_control", object{"action": "pause", "tv": "bedroom"}, "unknown argument 'tv'"},
		{"run_scene", object{"name": "../movie"}, "name isn't a valid value"},
		{"run_scene", object{"name": "-t"}, "name isn't a valid value"},
		{"cast", object{"source": "film.mkv"}, "absolute path"},
		{"cast", object{"source": "-x"}, "can't start with '-'"},
		{"cast", object{"source": f.Path("missing.mkv")}, "no such file"},
		{"cast", object{"source": f.Path("folder")}, "not a regular file"},
		{"cast", object{"source": "/dev/null"}, "not a regular file"},
		{"cast", object{"source": f.Path("notes.txt")}, "not a video file"},
		{"cast", object{"source": f.Path("film.mkv.key")}, "not a video file"},
		{"cast", object{"source": "ftp://example.com/v"}, "absolute path"},
		{"cast", object{"source": "file:///etc/passwd"}, "absolute path"},
		{"cast", object{"source": "https://exa mple.com"}, "absolute path"},
		{"cast_control", object{"action": "quit"}, "action must be one of"},
		{"cast_control", object{"action": "jump"}, "action must be one of"},
		{"youtube_search", object{"query": "--exec"}, "can't start with '-'"},
		{"youtube_search", object{"query": "a", "limit": 0}, "limit must be 1 to 15"},
		{"youtube_play", object{"video": "short"}, "11-character"},
		{"youtube_play", object{"video": "--help"}, "11-character"},
		{"youtube_play", object{"video": "-dQw4w9WgXcQ"}, "11-character"},
		{"youtube_play", object{"video": "https://evil.example/watch?v=dQw4w9WgXcQ"}, "11-character"},
		{"youtube_play", object{"video": "http://youtube.com/watch?v=dQw4w9WgXcQ"}, "11-character"},
	} {
		f.reject(c, tt.name, tt.args, tt.why)
	}
	c.ok("cast", object{"source": f.Path("link.mkv")})
	f.last("cast", "--stdin", "<stdin>", f.Path("film.mkv")+"\n")
}

func TestCastUsesTheFileThatWasChecked(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	must(t, os.MkdirAll(f.Path("real/sub"), 0o700))
	f.File("real/clip.mkv", "x", 0o600)
	f.File("clip.mkv", "decoy", 0o600)
	must(t, os.Symlink(f.Path("real/sub"), f.Path("media")))
	c.ok("cast", object{"source": f.Path("media") + "/../clip.mkv"})
	f.last("cast", "--stdin", "<stdin>", f.Path("real/clip.mkv")+"\n")
	f.File("key", "secret", 0o600)
	must(t, os.Symlink(f.Path("key"), f.Path("key.mkv")))
	f.reject(c, "cast", object{"source": f.Path("key.mkv")}, "not a video file")
	f.File("two\nlines.mkv", "x", 0o600)
	must(t, os.Symlink(f.Path("two\nlines.mkv"), f.Path("link.mkv")))
	f.reject(c, "cast", object{"source": f.Path("link.mkv")}, "control characters")
}

func TestYouTubeIDStartingWithDashGoesAsALink(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	c.ok("youtube_play", object{"video": "-dQw4w9WgXc"})
	f.last("tv", "youtube", "--stdin", "<stdin>", "https://www.youtube.com/watch?v=-dQw4w9WgXc\n")
}

func TestCastControlHasNoTV(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	c.ok("cast_control", object{"action": "pause"})
	f.last("cast", "pause")
	// The tools/list contract asserts the absence of tv from this tool's schema.
}

func TestToolEnvironment(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	c.ok("list_tvs", nil)
	v, ok := f.lookup()
	if !ok {
		t.Fatal("the stand-in did not record its environment")
	}
	same(t, v.Env["PATH"], f.Path("bin")+string(os.PathListSeparator)+f.Path("install/bin"))
	same(t, v.Env["HOME"], f.Dir)
	for _, name := range []string{"RIMOKON_SCRIPT", "BEAM_CORE_DECLINED", "BEAM_ERRFILE", "BEAM_LOG_CMD", "BEAM_LOG_START", "BEAM_CORE_API_SEEN"} {
		if _, ok := v.Env[name]; ok {
			t.Errorf("tool inherited %s", name)
		}
	}
}

func TestLongToolAnswerIsCutShort(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	f.replaceBeam("#!/bin/sh\nhead -c 200000 /dev/zero | tr '\\0' x\n")
	want := strings.Repeat("x", 65536) + "\n[cut short]"
	if got := c.ok("status", nil); got != want {
		t.Errorf("long response length %d (want %d) or content differs, cut marker: %t",
			len(got), len(want), strings.HasSuffix(got, "[cut short]"))
	}
}

func TestWhatAToolFailureSays(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	lines := strings.Split("11 12 13 14 15 16 17 18 19 20 21 22 23 24 25 26 27 28 29 30", " ")
	for _, tt := range []struct{ script, text string }{
		{"seq 30 >&2; exit 3", "rimokon status --json failed: " + strings.Join(lines, "\n")},
		{"echo on stdout; exit 1", "rimokon status --json failed: on stdout"},
		{"exit 7", "rimokon status --json failed: exit status 7"},
		{"kill -9 $$", "rimokon status --json failed: exit status -9"},
		{"exit 0", "done"},
	} {
		f.replaceBeam("#!/bin/sh\n" + tt.script + "\n")
		r := c.call("status", nil)
		same(t, r["content"], []object{{"type": "text", "text": tt.text}})
		same(t, r["isError"], tt.script != "exit 0")
	}
}

// A failure with nothing on stderr says the last 2000 characters of what it printed (#408).
func TestAFailureSaysTheEndOfItsOutput(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	end := strings.Repeat("é", 1999) + "b"
	f.replaceBeam("#!/bin/sh\nprintf '%s' '" + strings.Repeat("a", 500) + end + "'\nexit 1\n")
	r := c.call("status", nil)
	same(t, r["content"], []object{{"type": "text", "text": "rimokon status --json failed: " + end}})
	same(t, r["isError"], true)
}

func TestCallsRunAlongsideOneAnotherAndCancel(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	f.hold("movie")
	c.sendRequest("slow", "tools/call", tool("run_scene", object{"name": "movie"}))
	var running int
	f.Until("the slow scene to start", func() bool {
		v, ok := f.lookup()
		if ok && slices.Equal(v.Argv, []string{"movie"}) {
			running = v.PID
			return true
		}
		return false
	})
	c.ping()
	c.notify("notifications/cancelled", object{"requestId": "slow"})
	c.ping()
	waitForExit(f.Home, running)
	c.p.CloseInput()
	r := c.p.Wait()
	if r.Code != 0 || len(r.Out) != c.read {
		t.Errorf("a cancelled call replied or stopped the server: exit %d, extra output %q", r.Code, r.Out[c.read:])
	}
}

func TestAlertMCPPrivateExactTarget(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	c.ok("alert", object{"tv": "bedroom", "message": "--private"})
	f.last("-t", "=bedroom", "alert", "--stdin", "<stdin>", "--private\n")
	c.ok("alert", object{"tv": "bedroom", "message": "hello", "seconds": 30})
	f.last("-t", "=bedroom", "alert", "--stdin", "--for", "30s", "<stdin>", "hello\n")
	for _, tc := range []struct {
		args object
		why  string
	}{
		{object{"message": "hello"}, "tv is required"},
		{object{"tv": "bed", "message": "hello"}, "no TV called"},
		{object{"tv": "bedroom", "message": "hello\nworld"}, "control characters"},
		{object{"tv": "bedroom", "message": "hello\u202eworld"}, "control characters"},
		{object{"tv": "bedroom", "message": "hello\u0085world"}, "control characters"},
		{object{"tv": "bedroom", "message": "hello", "seconds": 31}, "seconds must be"},
		{object{"tv": "bedroom", "message": "hello", "title": "private"}, "unknown argument"},
	} {
		f.reject(c, "alert", tc.args, tc.why)
	}
}
