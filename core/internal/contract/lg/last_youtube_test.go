//go:build linux || darwin

package lg

import (
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const lastSearchUsage = "beam: usage: rimokon youtube search [--on-tv] <query> | --stdin\n"
const lastLinkNotSearch = "lgtv: that's a link, not a search: play it with rimokon tv youtube (a YouTube video) or rimokon cast (any other link)\n"

func TestLGPublicYouTubeSearch_Launch(t *testing.T) {
	h := newTV(t)
	h.yt().Home.Beam("youtube", "search", "--on-tv", "nature", "documentary").Want(0, searched, "")
	h.baseWantApp(baseYouTube)
	h.wantSearch("nature documentary")
	l := baseSearchLaunch("nature%20documentary")
	h.baseWantLaunches(l, l)
}

func TestLGPublicYouTubeSearch_CloseGoesBack(t *testing.T) {
	h := newTV(t)
	h.yt().Home.Beam("youtube", "search", "--on-tv", "rain").Want(0, searched, "")
	h.Home.Beam("close", "youtube").Want(0, "closed YouTube\nback to Live TV\n", "")
	h.baseWantApp(liveTV)
}

func TestLGPublicYouTubeSearch_AlreadyOnScreen(t *testing.T) {
	for _, c := range []struct {
		name                  string
		args                  []string
		stdin, query, escaped string
	}{
		{"reserved", []string{"--on-tv", "--stdin"}, "cats  &  dogs #shorts/~x\n", "cats & dogs #shorts/~x", "cats%20%26%20dogs%20%23shorts%2F~x"},
		{"Arabic", []string{"--stdin", "--on-tv"}, "وثائقي طبيعة\n", "وثائقي طبيعة", "%D9%88%D8%AB%D8%A7%D8%A6%D9%82%D9%8A%20%D8%B7%D8%A8%D9%8A%D8%B9%D8%A9"},
		{"first line", []string{"--on-tv", "rain\nsnow"}, "", "rain", "rain"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newTV(t)
			h.sim.Set(to{"app": baseYouTube})
			h.input(c.stdin).Home.Beam(append([]string{"youtube", "search"}, c.args...)...).Want(0, searched, "")
			h.wantSearch(c.query)
			h.baseWantLaunches(baseSearchLaunch(c.escaped))
		})
	}
}

func TestLGPublicYouTubeSearch_SlowStart(t *testing.T) {
	t.Run("waits", func(t *testing.T) {
		h := newTV(t)
		h.sim.Set(to{"launch_delay": 1.5})
		h.yt().Home.Beam("youtube", "search", "--on-tv", "rain").Want(0, searched, "")
		h.baseWantApp(baseYouTube)
		h.wantSearch("rain")
		l := baseSearchLaunch("rain")
		h.baseWantLaunches(l, l)
	})
	t.Run("late start", func(t *testing.T) {
		h := newTV(t)
		h.sim.Set(to{"launch_delay": 3})
		h.yt().with("LGTV_YT_START=1").Home.Beam("youtube", "search", "--on-tv", "rain").Want(1, "", "lgtv: the TV's YouTube app didn't come on screen; once it's up, search again\n")
		h.baseWantLaunches(baseSearchLaunch("rain"))
		h.Until("YouTube on screen", func() bool { return h.state().App == baseYouTube })
		h.Home.Beam("close", "youtube").Want(0, "closed YouTube\nback to Live TV\n", "")
	})
	t.Run("lost reply", func(t *testing.T) {
		h := newTV(t)
		h.sim.Set(to{"unanswered": []string{"ssap://system.launcher/launch"}})
		h.yt().Home.Beam("youtube", "search", "--on-tv", "rain").Want(1, "", "lgtv: ytsearch failed: the TV didn't answer\n")
		h.sim.Set(to{"unanswered": []string{}, "app": baseYouTube})
		h.Home.Beam("close", "youtube").Want(0, "closed YouTube\nback to Live TV\n", "")
	})
}

func TestLGPublicYouTubeSearch_ViewerLeavesOrTVRefuses(t *testing.T) {
	t.Run("viewer leaves during settle", func(t *testing.T) {
		h := newTV(t)
		// Change at the simulator's foreground reply, so Beam has already seen YouTube.
		h.sim.Set(to{"foreground_delay": 0.3, "leave_once_seen": to{baseYouTube: "netflix"}})
		h.with("LGTV_YT_SETTLE=3").Home.Beam("youtube", "search", "--on-tv", "rain").Want(0, "you left YouTube on the TV, so the search wasn't sent again\n", "")
		h.baseWantApp("netflix")
		h.baseWantLaunches(baseSearchLaunch("rain"))
	})
	t.Run("foreground refused", func(t *testing.T) {
		h := newTV(t)
		h.sim.Set(to{"errors": to{"ssap://com.webos.applicationManager/getForegroundAppInfo": "401 insufficient permissions"}})
		h.yt().Home.Beam("youtube", "search", "--on-tv", "rain").Want(0, "asked the TV's YouTube app to search; the TV didn't say what's on screen, so check it\n", "")
		h.baseWantLaunches(baseSearchLaunch("rain"))
		h.sim.Set(to{"errors": to{}})
		h.Home.Beam("close", "youtube").Want(0, "closed YouTube\n", "")
		h.baseWantApp(baseHomeApp)
	})
	t.Run("launch refused", func(t *testing.T) {
		h := newTV(t)
		h.sim.Set(to{"errors": to{"ssap://system.launcher/launch": "401 insufficient permissions"}})
		h.Home.Beam("youtube", "search", "--on-tv", "rain").Want(1, "", "lgtv: ytsearch failed: 401 insufficient permissions\n")
	})
}

func TestLGPublicYouTubeSearch_UsagePrivacyAndOff(t *testing.T) {
	h := newTV(t)
	for _, c := range []struct {
		args  []string
		stdin string
	}{{[]string{"--on-tv"}, ""}, {[]string{"--on-tv", "--stdin"}, "  \n"}, {[]string{"--on-tv", "--stdin"}, ""}, {[]string{"--on-tv", "--stdin", "x"}, "y\n"}, {[]string{"--on-tv", " \t "}, ""}} {
		h.input(c.stdin).Home.Beam(append([]string{"youtube", "search"}, c.args...)...).Want(1, "", lastSearchUsage)
	}
	for _, c := range []struct{ stdin, err string }{{"\xff\n", "lgtv: what came on stdin isn't UTF-8 text\n"}, {strings.Repeat("a", 16385) + "\n", "lgtv: the line on stdin is longer than 16 KB\n"}, {strings.Repeat("a", 16384) + "\r\rb\n", "lgtv: the line on stdin is longer than 16 KB\n"}} {
		h.input(c.stdin).Home.Beam("youtube", "search", "--on-tv", "--stdin").Want(1, "", c.err)
	}
	h.with("LC_ALL=C").Home.Beam("youtube", "search", "--on-tv", "\u2003").Want(1, "", "lgtv: nothing came on stdin\n")
	h.with("LC_ALL=C.UTF-8").Home.Beam("youtube", "search", "--on-tv", "\u2003").Want(1, "", lastSearchUsage)
	for _, stdin := range []string{"https://youtu.be/dQw4w9WgXcQ?t=s3cret\n", "  HTTP://example.com/x?k=s3cret  \n"} {
		h.input(stdin).Home.Beam("youtube", "search", "--on-tv", "--stdin").Want(1, "", lastLinkNotSearch)
	}
	h.Home.Beam("youtube", "search", "--on-tv", "https://example.com/s3cret").Want(1, "", lastLinkNotSearch)
	h.baseWantLaunches()
	h.sim.Set(to{"power": "off"})
	h.Home.Beam("youtube", "search", "--on-tv", "rain").Want(1, "", notOn)
	h.baseWantLaunches()
}

func TestLGPublicYouTubeSearch_WakeAndInterrupt(t *testing.T) {
	t.Run("wake", func(t *testing.T) {
		h := newTV(t)
		h.withMAC()
		h.sim.Set(to{"power": "off"})
		p := h.yt().with(noWOL).start("youtube", "search", "--on-tv", "rain")
		h.baseWakeForYouTube(p)
		p.Wait().Want(0, waking+searched, "")
		h.wantSearch("rain")
	})
	t.Run("interrupt while settling", func(t *testing.T) {
		h := newTV(t)
		p := h.with("LGTV_YT_SETTLE=30").start("youtube", "search", "--on-tv", "rain")
		h.Until("YouTube on screen", func() bool { return h.state().App == baseYouTube })
		time.Sleep(500 * time.Millisecond) // the launch reply has arrived and the app is settling
		p.CtrlC()
		p.Wait().Want(-int(syscall.SIGINT), "", "")
		h.baseWantLaunches(baseSearchLaunch("rain"))
	})
	t.Run("script while waking", func(t *testing.T) {
		h := newTV(t)
		h.withMAC()
		h.sim.Set(to{"power": "off"})
		term := h.yt().with(noWOL).ScriptInTerminal("for i in 1 2 3; do beam youtube search --on-tv rain; echo 'went on'; done")
		term.WaitFor(strings.TrimSpace(waking))
		term.Type("\x03")
		wantInterruptedScript(t, term)
	})
	t.Run("script while settling", func(t *testing.T) {
		h := newTV(t)
		term := h.with("LGTV_YT_SETTLE=30").ScriptInTerminal("for i in 1 2 3; do beam youtube search --on-tv rain; echo 'went on'; done")
		h.Until("YouTube on screen", func() bool { return h.state().App == baseYouTube })
		term.Type("\x03")
		wantInterruptedScript(t, term)
		h.baseWantLaunches(baseSearchLaunch("rain"))
	})
	t.Run("ignored signal", func(t *testing.T) {
		h := newTV(t)
		p := h.with("LGTV_YT_SETTLE=3").Script("trap '' INT; exec beam youtube search --on-tv rain")
		h.Until("YouTube on screen", func() bool { return h.state().App == baseYouTube })
		p.CtrlC()
		time.Sleep(500 * time.Millisecond)
		if p.Ended() {
			t.Fatal("search ended by an ignored SIGINT")
		}
		p.Wait().Want(0, searched, "")
	})
}

func TestLGPublicYouTubeSearch_ListedResults(t *testing.T) {
	h := newTV(t)
	h.Stub("yt-dlp", `printf '%s\n' "$@" > "$HOME/yt-argv"
cat > "$HOME/yt-input"
printf '%s\n' '{"entries":[{"id":"aaaaaaaaaaa","title":"Rain","channel":"C","duration":60},{"title":"no id"}]}'`)
	const result = `{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "C", "duration": 60, "live": false, "views": null}` + "\n"
	h.Home.Beam("youtube", "search", "cats", "#shorts", "s3cret").Want(0, result, "")
	if got := h.read("yt-argv"); got != "--flat-playlist\n-J\n--no-warnings\n--config-locations\n-\n" {
		t.Errorf("yt-dlp argv = %q", got)
	}
	if got := h.read("yt-input"); got != "'ytsearch15:cats #shorts s3cret'\n" {
		t.Errorf("yt-dlp stdin = %q", got)
	}
	h.input("  it's   raining \nmore\n").Home.Beam("youtube", "search", "--stdin").Want(0, result, "")
	if got := h.read("yt-input"); got != "'ytsearch15:it'\"'\"'s raining'\n" {
		t.Errorf("yt-dlp stdin = %q", got)
	}
	for _, c := range []struct {
		cmd  []string
		want string
	}{{[]string{"youtube", "search"}, "ytsearch15:cats\n"}, {[]string{"tv", "ytsearch"}, "'ytsearch15:cats https://evil.example/x'\n"}} {
		h.Home.Beam(append(c.cmd, "cats\nhttps://evil.example/x")...).Want(0, result, "")
		if got := h.read("yt-input"); got != c.want {
			t.Errorf("yt-dlp stdin = %q", got)
		}
	}
	h.baseWantLaunches()
	h.Stub("yt-dlp", `cat >/dev/null
printf '%s\n' '{"entries":[{"id":"bbbbbbbbbbb","title":"Ünïcode ☔","channel":null,"duration":61.5,"live_status":"is_live","view_count":12}]}'`)
	h.Home.Beam("youtube", "search", "x").Want(0, `{"id": "bbbbbbbbbbb", "title": "Ünïcode ☔", "channel": "", "duration": 61.5, "live": true, "views": 12}`+"\n", "")
}

func TestLGPublicYouTubeSearch_ListedErrors(t *testing.T) {
	h := newTV(t)
	h.Stub("yt-dlp", `cat >/dev/null
printf '%s\n' 'WARNING: x' "ERROR: [youtube:search] query 'rain s3cret' page 1 via https://www.youtube.com/s?q=s3cret failed" >&2
exit 1`)
	h.Home.Beam("youtube", "search", "rain", "s3cret").Want(1, "", "beam: ERROR: [youtube:search] query 'the search' page 1 via the link failed\n")
	h.Stub("yt-dlp", `cat >/dev/null; echo notjson`)
	p := h.Home.Beam("youtube", "search", "rain")
	if p.Code != 2 || p.Out != "" || !strings.HasPrefix(p.Err, "beam: ") || strings.Contains(p.Err, "rain") {
		t.Errorf("malformed yt-dlp response: %d %q %q", p.Code, p.Out, p.Err)
	}
	seen := h.ytdlp()
	h.input("https://youtu.be/dQw4w9WgXcQ?t=s3cret\n").Home.Beam("youtube", "search", "--stdin").Want(1, "", "beam: that's a link, not a search: play it with rimokon tv youtube (a YouTube video) or rimokon cast (any other link)\n")
	if _, err := os.Stat(h.Path(seen)); !os.IsNotExist(err) {
		t.Errorf("link invoked yt-dlp: %v", err)
	}
	h.Home.Beam("youtube", "search").Want(1, "", lastSearchUsage)
	h.input("\n").Home.Beam("youtube", "search", "--stdin").Want(1, "", lastSearchUsage)
	for _, c := range []struct{ input, msg string }{{"\xff\n", "beam: what came on stdin isn't UTF-8 text\n"}, {strings.Repeat("a", 20000), "beam: the line on stdin is longer than 16 KB\n"}, {strings.Repeat("a", 16384) + "\r\rb\n", "beam: the line on stdin is longer than 16 KB\n"}} {
		h.input(c.input).Home.Beam("youtube", "search", "--stdin").Want(2, "", c.msg)
	}
}

func TestLGPublicYouTubePlay_StartAndClose(t *testing.T) {
	t.Run("link", func(t *testing.T) {
		h := newTV(t)
		r := h.baseStopAfterDIALScreen(h.with(noWOL).start("youtube", "https://youtu.be/"+baseYTVideo+"?t=90"))
		if r.Out != "" || r.Err != "" {
			t.Errorf("before screen: %q %q", r.Out, r.Err)
		}
		h.baseWantApp(baseYouTube)
		h.baseWantDIALLog("POST")
		h.Home.Beam("close", "youtube").Want(0, "closed YouTube\nback to Live TV\n", "")
		h.baseWantApp(liveTV)
	})
	t.Run("stdin", func(t *testing.T) {
		h := newTV(t)
		p := h.with(noWOL).Start("youtube", "--stdin")
		p.Write("  https://www.youtube.com/watch?v=" + baseYTVideo + "  \nignored\n")
		p.CloseInput()
		h.baseStopAfterDIALScreen(p)
		h.baseWantDIALLog("POST")
	})
}

// YouTube was opened through Beam's public app alias, then left for another app.
func (h *home) lastDIALPreviouslyOpenedOverSSAP() {
	h.t.Helper()
	h.Home.Beam("app", "youtube").Want(0, "launched YouTube\n", "")
	h.Home.Beam("app", "netflix").Want(0, "launched Netflix\n", "")
	if got := h.state().DIAL.Screen; got != "" {
		h.t.Fatalf("SSAP unexpectedly produced DIAL screen %q", got)
	}
}

func TestLGPublicYouTubePlay_Reattach(t *testing.T) {
	for _, c := range []struct {
		name     string
		reattach bool
		log      []string
	}{{"reattach", true, []string{"POST"}}, {"restart", false, []string{"POST", "DELETE", "POST"}}} {
		t.Run(c.name, func(t *testing.T) {
			h := newTV(t)
			h.sim.Set(to{"dial_reattach": c.reattach})
			h.lastDIALPreviouslyOpenedOverSSAP()
			r := h.baseStopAfterDIALScreen(h.with(noWOL).start("youtube", baseYTVideo))
			h.baseWantApp(baseYouTube)
			h.baseWantDIALLog(c.log...)
			if c.reattach {
				if strings.Contains(r.Out, waking) {
					t.Errorf("unexpected wake %q", r.Out)
				}
				h.Home.Beam("close", "youtube").Want(0, "closed YouTube\nback to Netflix\n", "")
			}
		})
	}
}

func TestLGPublicYouTubePlay_NoScreenOrRefusedStop(t *testing.T) {
	t.Run("no screen", func(t *testing.T) {
		h := newTV(t)
		h.sim.Set(to{"dial_screens": false})
		h.lastDIALPreviouslyOpenedOverSSAP()
		began := time.Now()
		h.with(noWOL, "LGTV_YT_DIAL=3").Home.Beam("youtube", baseYTVideo).Want(1, "", "lgtv: the TV's YouTube app didn't give a screen id\n")
		if elapsed := time.Since(began); elapsed >= 20*time.Second {
			t.Errorf("waited %s", elapsed)
		}
		h.baseWantDIALLog("POST")
	})
	t.Run("refused stop", func(t *testing.T) {
		h := newTV(t)
		h.sim.Set(to{"dial_reattach": false, "dial_stop_refused": true})
		h.lastDIALPreviouslyOpenedOverSSAP()
		h.with(noWOL, "LGTV_YT_DIAL=15").Home.Beam("youtube", baseYTVideo).Want(1, "", "lgtv: couldn't stop the TV's YouTube app over DIAL to start it again (HTTP Error 403: Forbidden)\n")
	})
}

func TestLGPublicYouTubePlay_Wake(t *testing.T) {
	t.Run("DIAL stumbles", func(t *testing.T) {
		h := newTV(t)
		h.withMAC()
		h.sim.Set(to{"dial_errors": 1})
		r := h.baseStopAfterDIALScreen(h.with(noWOL).start("youtube", baseYTVideo))
		if strings.Contains(r.Out, waking) {
			t.Errorf("unexpected wake %q", r.Out)
		}
		h.baseWantDIALLog("POST")
	})
	t.Run("standby DIAL silent", func(t *testing.T) {
		h := newTV(t)
		h.withMAC()
		h.sim.Set(to{"quick_start": true, "standby_dial": false})
		h.sim.Set(to{"power": "off"})
		p := h.with(noWOL).start("youtube", baseYTVideo)
		h.baseWakeForYouTube(p)
		h.baseStopAfterDIALScreen(p)
		h.baseWantDIALLog("POST")
	})
	t.Run("no MAC", func(t *testing.T) {
		h := newTV(t)
		h.sim.Set(to{"power": "off"})
		h.Home.Beam("youtube", "https://www.youtube.com/watch?v="+baseYTVideo).Want(1, "", notOn)
		h.baseWantDIALLog()
	})
}

func TestLGPublicYouTubePlay_Usage(t *testing.T) {
	h := newTV(t)
	for _, c := range []struct {
		args       []string
		stdin, err string
	}{{[]string{"a", "b"}, "", lastPlayUsage}, {nil, "", lastPlayUsage}, {[]string{"--stdin", "x"}, "y\n", lastPlayUsage}, {[]string{"--stdin"}, "\n", "lgtv: nothing came on stdin\n"}, {[]string{"--stdin"}, "https://example.com/x?token=s3cret\n", "lgtv: can't find a YouTube video id in the link\n"}, {[]string{"https://www.youtube.com/playlist?list=PL0123456789"}, "", "lgtv: that YouTube link is a playlist with no video picked: open a video in it and copy that link\n"}} {
		h.input(c.stdin).Home.Beam(append([]string{"youtube"}, c.args...)...).Want(1, "", c.err)
	}
	h.baseWantDIALLog()
}

func TestLGPublicYouTube_WhichTV(t *testing.T) {
	h := newTwoTVs(t)
	h.yt().Home.Beam("bed", "youtube", "search", "--on-tv", "rain").Want(0, searched, "")
	if a, b := len(h.state().Launches), len(stateOf(t, h.sim2).Launches); a != 0 || b != 2 {
		t.Errorf("launches: living %d bedroom %d", a, b)
	}
	h.Home.Beam("-t", "bedroom", "close", "youtube").Want(0, "closed YouTube\nback to Live TV\n", "")
	p := h.with(noWOL).start("bedroom", "youtube", baseYTVideo)
	h.Within(40*time.Second, "bedroom's DIAL screen", func() bool { return stateOf(t, h.sim2).DIAL.Screen != "" || p.Ended() })
	if p.Ended() {
		t.Fatal("bedroom playback ended before the test stopped it")
	}
	p.CtrlC()
	p.Wait()
	if a, b := h.state().DIAL.Log, stateOf(t, h.sim2).DIAL.Log; len(a) != 0 || !slices.Equal(b, []string{"POST"}) {
		t.Errorf("DIAL logs: living %q bedroom %q", a, b)
	}
}

func TestLGPublicYouTube_SpeakerAndOtherTVs(t *testing.T) {
	h := newTV(t)
	h.speaker()
	h.yt().Home.Beam("youtube", "search", "--on-tv", "rain").Want(0, searched, "")
	h.sim.Set(to{"clear": true})
	h.tvs("living", tvSettings("living", "lg", h.host), tvSettings("sam", "samsung", "127.0.0.9"), tvSettings("box", "dlna", "127.0.0.9"), tvSettings("atv", "androidtv", "127.0.0.9"))
	if p := h.Home.Beam("box", "youtube", baseYTVideo); p.Code != 1 {
		t.Errorf("DLNA youtube: exit %d, stderr %q", p.Code, p.Err)
	}
	for _, tv := range []string{"sam", "atv"} {
		if p := h.Home.Beam(tv, "youtube", "search", "--on-tv", "rain"); p.Code != 2 {
			t.Errorf("%s search: exit %d, stderr %q", tv, p.Code, p.Err)
		}
	}
	h.baseWantLaunches()
}
