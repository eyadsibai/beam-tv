//go:build linux || darwin

package web

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func tvStatus(id, backend string) object {
	return object{"tv": object{"id": id, "backend": backend}}
}

func (w *remote) tv(id, backend string) {
	w.t.Helper()
	w.answer(object{"beam status --json --remote-controls": tvStatus(id, backend)})
}

func TestTheCommandEachRuns(t *testing.T) {
	w := running(t)
	w.answer(object{"beam status --json --remote-controls": plus(tvStatus("living", "samsung"), object{"tvs": []any{}, "scenes": []any{}})})
	w.scene("movie")
	w.statusWithApps()
	for i, tc := range []struct {
		action string
		body   object
		argv   string
		in     string
	}{
		{"power", object{"on": true}, "beam tv on", ""},
		{"power", object{"on": false}, "beam tv off", ""},
		{"sleep", object{"cancel": true}, "beam tv off --cancel", ""},
		{"key", object{"key": "ok"}, "beam tv key ENTER", ""},
		{"key", object{"key": "back"}, "beam tv key BACK", ""},
		{"media", object{"cmd": "pause"}, "beam tv pause", ""},
		{"volume", object{"step": "up"}, "beam vol up", ""},
		{"volume", object{"mute": true}, "beam mute", ""},
		{"volume", object{"mute": false}, "beam unmute", ""},
		{"app", object{"app": "amazon"}, "beam tv app amazon", ""},
		{"scene", object{"name": "movie"}, "beam movie", ""},
		{"cast", object{"cmd": "next"}, "cast next", ""},
		{"cast", object{"cmd": "resync"}, "cast resync", ""},
		{"use", object{"tv": "bedroom"}, "beam use bedroom", ""},
		{"type", object{"text": "s3cret ", "enter": true}, "beam tv type --enter --stdin", "s3cret \n"},
		{"type", object{"text": "-x"}, "beam tv type --stdin", "-x\n"},
		{"youtube", object{"id": "dQw4w9WgXcQ"}, "beam tv youtube --stdin", "dQw4w9WgXcQ\n"},
		{"search", object{"q": "s3cret search"}, "beam tv ytsearch --stdin", "s3cret search\n"},
		{"tvsearch", object{"q": "s3cret search"}, "beam youtube search --on-tv --stdin", "s3cret search\n"},
		{"link", object{"url": "https://example.com/v?token=s3cret"}, "beam cast --stdin", "https://example.com/v?token=s3cret\n"},
		{"link", object{"url": "https://example.com/s3cret", "all": true}, "beam cast --all --stdin", "https://example.com/s3cret\n"},
		{"move", object{"from": "living", "to": "bedroom"}, "beam -t =living move =bedroom", ""},
	} {
		t.Logf("case %d: %s", i+1, tc.action)
		w.accepted(tc.action, tc.body)
		w.lastCommand(strings.Fields(tc.argv), tc.in)
	}
}

func TestWhatIsRefusedRunsNothing(t *testing.T) {
	w := running(t)
	w.scene("setup", "doctor", "off")
	for i, tc := range []struct {
		action string
		body   object
	}{
		{"power", object{"on": "yes"}}, {"power", object{}}, {"sleep", object{}}, {"sleep", object{"cancel": "yes"}}, {"sleep", object{"in": "45m"}},
		{"key", object{"key": "POWER"}}, {"key", object{}}, {"key", object{"key": []any{}}}, {"media", object{"cmd": "rm"}},
		{"media", object{"cmd": []string{"play"}}}, {"volume", object{"step": 50}}, {"volume", object{"step": []string{"up"}}},
		{"volume", object{"mute": "1"}}, {"volume", object{}}, {"app", object{"app": "prime video"}}, {"app", object{"app": "netflix; rm"}},
		{"app", object{"app": ""}}, {"app", object{"app": object{}}}, {"type", object{"text": ""}}, {"type", object{"text": "a\nb"}},
		{"type", object{"text": strings.Repeat("x", 301)}}, {"type", object{"text": 5}},
		{"type", object{"text": "https://example.com/v?token=s3cret"}}, {"search", object{"q": "a\x1b"}},
		{"search", object{"q": strings.Repeat("x", 121)}}, {"tvsearch", object{"q": "a\x1b"}}, {"tvsearch", object{"q": ""}},
		{"youtube", object{"id": "not-an-id"}}, {"youtube", object{"id": "--help"}}, {"youtube", object{}},
		{"link", object{"url": "file:///etc/passwd"}}, {"link", object{"url": "https://a b"}}, {"link", object{"url": "-x"}},
		{"link", object{"url": "https://a/" + strings.Repeat("x", 2000)}}, {"link", object{}}, {"link", object{"url": "https://a/", "all": 1}},
		{"link", object{"url": "https://a/", "all": true, "tv": "bedroom"}}, {"cast", object{"cmd": "play"}}, {"cast", object{"cmd": "quit"}},
		{"cast", object{"cmd": 1}}, {"scene", object{"name": "setup"}}, {"scene", object{"name": "doctor"}}, {"scene", object{"name": "off"}},
		{"scene", object{"name": "../scenes/off"}}, {"scene", object{"name": "movie"}}, {"scene", object{"name": "-t"}}, {"scene", object{}},
		{"use", object{"tv": "garage"}}, {"use", object{"tv": "-t"}}, {"use", object{"tv": "liv"}}, {"use", object{}},
		{"move", object{"from": "living"}}, {"move", object{"to": "bedroom"}}, {"move", object{"from": "living", "to": "bed"}},
		{"move", object{"from": "living", "to": "living"}}, {"move", object{"from": "living", "to": "--off"}},
	} {
		t.Logf("case %d: %s", i+1, tc.action)
		lacks(t, w.refused(tc.action, tc.body), "s3cret")
	}
}

func TestTheStatus(t *testing.T) {
	w := running(t)
	s := w.statusWithApps()
	jsonEqual(t, s, plus(w.answers["beam status --json --remote-controls"].(object), object{"cast": object{"state": "idle"}, "pinned": false, "apps": buttons}))
	if w.count("beam", "-t", "living", "apps", "--json") == 0 {
		t.Fatal("no app lookup for the TV named by status")
	}
	movie := object{"name": "movie", "description": "lights down"}
	w.answer(object{"beam status --json --remote-controls": plus(tvStatus("living", "lg"), object{"scenes": []any{
		object{"name": "mcp", "description": ""}, movie, "x",
	}})})
	jsonEqual(t, w.status()["scenes"], []any{movie, "x"})
}

func TestAStatusThatCannotBeHad(t *testing.T) {
	w := running(t)
	for _, tc := range []struct {
		says any
		err  string
	}{
		{"[1, 2]", notJSON}, {"not json", notJSON},
		{object{"fails": "beam: no TV set up"}, "beam: no TV set up"},
	} {
		w.answer(object{"beam status --json --remote-controls": tc.says, "cast status --json": "nonsense"})
		s := w.status()
		equals(t, s["error"], tc.err)
		jsonEqual(t, s["cast"], object{})
		equals(t, s["pinned"], false)
	}
}

func TestAStatusIsKeptForTwoSeconds(t *testing.T) {
	w := running(t)
	w.status()
	asked := w.count("beam", "status", "--json", "--remote-controls")
	w.api("status", nil)
	equals(t, w.count("beam", "status", "--json", "--remote-controls"), asked)
}

func TestTheAppButtonsFollowTheTV(t *testing.T) {
	w := running(t)
	w.statusWithApps()
	defaults := defaultAnswers()
	for _, said := range []any{
		object{"tv": "living", "apps": defaults["beam -t living apps --json"].(object)["apps"]}, []int{1}, "nonsense",
		object{"tv": "bedroom", "apps": 5}, object{"apps": []any{5, "x", object{"id": 3}}},
	} {
		w.answer(object{"beam status --json --remote-controls": tvStatus("bedroom", "lg"), "beam -t bedroom apps --json": said})
		before := w.count("beam", "-t", "bedroom", "apps", "--json")
		jsonEqual(t, w.status()["apps"], []any{})
		w.Until("the question", func() bool { return w.count("beam", "-t", "bedroom", "apps", "--json") > before })
		time.Sleep(200 * time.Millisecond)
		jsonEqual(t, w.status()["apps"], []any{})
		w.refused("app", object{"app": "netflix"})
		w.answer(object{"beam status --json --remote-controls": defaults["beam status --json --remote-controls"]})
		w.statusWithApps()
	}
}

func TestATVOverHDMICECHasNoAppsAndAPipe(t *testing.T) {
	w := running(t)
	w.tv("desk", "cec")
	jsonEqual(t, w.status()["apps"], []any{})
	w.api("key", object{"key": "ok"})
	w.Until("the key", func() bool { return slices.Equal(w.piped(), []string{"key ENTER\n"}) })
	for _, c := range w.calls() {
		equals(t, slices.Contains(c.Argv, "apps"), false)
	}
}

func TestKeysAndTextGoThroughOnePipe(t *testing.T) {
	w := running(t)
	w.status()
	n := len(w.commands())
	w.api("key", object{"key": "left"})
	w.api("type", object{"text": "s3cret", "enter": true})
	w.Until("the lines", func() bool { return slices.Equal(w.piped(), []string{"key LEFT\n", "text s3cret\n", "enter\n"}) })
	equals(t, w.count("beam", "tv", "pipe"), 1)
	equals(t, len(w.commands()), n)
	w.api("use", object{"tv": "bedroom"})
	lastLine := func() string {
		lines := w.piped()
		return lines[len(lines)-1]
	}
	w.Until("the pipe to close", func() bool { return lastLine() == "closed" || !w.pipesRunning() })
	w.tv("bedroom", "lg")
	w.status()
	w.api("key", object{"key": "down"})
	w.Until("the key", func() bool { return lastLine() == "key DOWN\n" })
	w.answer(object{"beam status --json --remote-controls": defaultAnswers()["beam status --json --remote-controls"]})
	w.status()
	w.api("key", object{"key": "up"})
	w.Until("the key", func() bool { return lastLine() == "key UP\n" })
	equals(t, w.count("beam", "tv", "pipe"), 3)
}

func TestAKeyTheTVDidntTakeIsToldSo(t *testing.T) {
	w := running(t)
	w.status()
	w.File("stand-in/pipe-not-sent", "", 0o600)
	for action, body := range map[string]object{"key": {"key": "up"}, "type": {"text": "dune", "enter": true}} {
		j := w.api(action, body)
		equals(t, j["ok"], false)
		equals(t, j["error"], "The TV isn't answering")
	}
	if got := w.piped(); slices.Contains(got, "enter\n") || len(got) != 2 {
		t.Errorf("the pipe got %q", got)
	}
	must(t, os.Remove(w.Path("stand-in/pipe-not-sent")))
	w.accepted("key", object{"key": "down"})
}

func TestTextThatMayBeLostIsNotTypedAgain(t *testing.T) {
	w := running(t)
	w.File("stand-in/pipe-breaks-at", "text dune\n", 0o600)
	w.status()
	w.api("key", object{"key": "up"})
	w.Until("the key", func() bool { return slices.Equal(w.piped(), []string{"key UP\n"}) })
	n := len(w.commands())
	for range 2 {
		j := w.api("type", object{"text": "dune", "enter": true})
		equals(t, j["error"], "The TV isn't answering")
	}
	var times int
	for _, line := range w.piped() {
		if line == "text dune\n" {
			times++
		}
	}
	if times != 2 || slices.Contains(w.piped(), "enter\n") {
		t.Fatalf("for two requests, the pipe got %q", w.piped())
	}
	for _, c := range w.commands()[n:] {
		equals(t, slices.Contains(c.Argv, "type"), false)
	}
}

func TestAYoutubeLinkPlaysInTheTVsYoutubeApp(t *testing.T) {
	w := running(t)
	play := []string{"beam", "tv", "youtube", "--stdin"}
	for _, url := range []string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=1&token=s3cret", " https://youtu.be/dQw4w9WgXcQ\n",
		"HTTPS://M.YOUTUBE.COM/shorts/dQw4w9WgXcQ",
	} {
		w.accepted("link", object{"url": url})
		w.lastCommand(play, strings.TrimSpace(url)+"\n")
	}
	const url = "https://youtu.be/dQw4w9WgXcQ"
	for _, tc := range []struct {
		action string
		data   any
	}{{"search", []any{}}, {"tvsearch", nil}} {
		j := w.accepted(tc.action, object{"q": " " + url})
		jsonEqual(t, j["data"], tc.data)
		w.lastCommand(play, url+"\n")
	}
	for _, kind := range []string{"dlna", "cec"} {
		w.tv(kind, kind)
		w.status()
		w.api("link", object{"url": url})
		w.lastCommand([]string{"beam", "cast", "--stdin"}, url+"\n")
	}
}

func TestAYoutubeLinkWithNoVideoSaysSoAndRunsNothing(t *testing.T) {
	w := running(t)
	for _, kind := range []string{"lg", "dlna"} {
		w.tv("living", kind)
		w.status()
		before := len(w.commands())
		for _, tc := range []struct{ url, why string }{
			{"https://www.youtube.com/playlist?list=PLs3cret", "playlist"},
			{"https://www.youtube.com/embed/videoseries?list=PLx", "playlist"},
			{"https://www.youtube.com/@s3cret?dev=abcdefghijk", "channel"},
		} {
			j := w.api("link", object{"url": tc.url})
			equals(t, j["ok"], false)
			msg := j["error"].(string)
			contains(t, msg, tc.why)
			lacks(t, msg, "s3cret")
		}
		equals(t, len(w.commands()), before)
	}
}

func TestASearchKeepsOnlyVideos(t *testing.T) {
	w := running(t)
	lines := []string{"not json", "{\"id\": \"x\"}", "[1]"}
	var rows []object
	for i := range 14 {
		row := object{"id": fmt.Sprintf("abcdefghij%d", i%10), "title": fmt.Sprintf("t%d", i), "channel": "c", "duration": 60}
		lines = append(lines, asJSON(plus(row, object{"live": false})))
		rows = append(rows, row)
	}
	w.answer(object{"beam tv ytsearch --stdin": strings.Join(lines, "\n")})
	jsonEqual(t, w.api("search", object{"q": "rick"})["data"], rows[:12])
	w.answer(object{"beam tv ytsearch --stdin": object{"fails": "beam: YouTube search needs yt-dlp"}})
	jsonEqual(t, w.api("search", object{"q": "rick"}), object{"ok": false, "error": "beam: YouTube search needs yt-dlp", "data": nil})
}

func TestASearchOnTheTVSaysHowItWent(t *testing.T) {
	w := running(t)
	for _, tc := range []struct{ said, how string }{
		{"looking\nthe results are on the TV: pick one with the arrows", "shown"},
		{"you left YouTube on the TV, so the search wasn't sent again", "left"},
		{"asked the TV's YouTube app to search; the TV didn't say what's on screen, so check it", "unsure"},
	} {
		w.answer(object{"beam youtube search --on-tv --stdin": tc.said})
		jsonEqual(t, w.api("tvsearch", object{"q": "rain"}), successful(object{"outcome": tc.how}))
	}
}

func TestAFailedCommandSaysWhy(t *testing.T) {
	w := running(t)
	const msg = "beam: the TV isn't answering"
	w.answer(object{"beam tv play": object{"fails": msg}})
	jsonEqual(t, w.api("media", object{"cmd": "play"}), object{"ok": false, "error": msg, "data": nil})
}

func TestTheEnvironmentACommandRunsIn(t *testing.T) {
	w := running(t)
	w.api("power", object{"on": true})
	env := w.env()
	for _, k := range []string{
		"BEAM_TV", "BEAM_TV_KIND", "BEAM_TV_HOST", "BEAM_SONOS", "BEAM_SPEAKER", "BEAM_SPEAKER_KIND",
		"BEAM_SCRIPT", "BEAM_ERRFILE", "BEAM_LOG_CMD", "BEAM_WEB_NO_CORE",
	} {
		_, ok := env[k]
		if ok {
			t.Errorf("unexpected %s in command environment", k)
		}
	}
	_, legacy := env["BEAM_NO_CORE"]
	equals(t, legacy, false)
	equals(t, slices.Contains(strings.Split(env["PATH"], ":"), w.Path("bin")), true)
}
