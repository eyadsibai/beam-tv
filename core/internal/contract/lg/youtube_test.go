//go:build linux || darwin

package lg

// beam youtube: a video, a search listed here (yt-dlp, whatever the TV), or with --on-tv the
// search in the LG TV's own YouTube app.

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	fast     = "LGTV_YT_SETTLE=0"
	searched = "the results are on the TV: pick one with the arrows\n"
	notOn    = "lgtv: the TV doesn't answer; is it on?\n"
	waking   = "the TV is off: turning it on\n"
)

// yt is the home with YouTube's settling time left out.
func (h *home) yt() *home { return h.with(fast) }

// ytdlp is a stand-in yt-dlp that notes its stdin and finds one video; it's where it notes it.
func (h *home) ytdlp() string {
	h.t.Helper()
	const seen = "yt-dlp-stdin"
	h.Stub("yt-dlp", `cat >'`+h.Path(seen)+`'
echo '{"entries": [{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "C", "duration": 60}]}'`)
	return seen
}

func (h *home) wantSearch(want string) {
	h.t.Helper()
	if got := h.state().YouTubeSearch; got != want {
		h.t.Errorf("YouTube on the TV searched for %q, want %q", got, want)
	}
}

func TestYouTubeSearch_OnTheTV(t *testing.T) {
	h := newTV(t)
	h.yt().Beam("youtube", "search", "--on-tv", "nature", "documentary").Want(0, searched, "")
	h.wantSearch("nature documentary")
}

func TestYouTubeSearch_ASIGTERMWhileTheTVWakes(t *testing.T) {
	// It ends by the signal, with its line in the log (exit 143)
	h := newTV(t)
	h.withMAC()
	h.sim.Set(to{"power": "off"})
	p := h.yt().Start("youtube", "search", "--on-tv", "rain")
	const waking = "the TV is off: turning it on\n"
	h.Until("the TV to be woken", func() bool { return p.Out() == waking })
	p.Signal(syscall.SIGTERM)
	p.Wait().Want(-int(syscall.SIGTERM), waking, "")
	logged := regexp.MustCompile(` ERROR \[\d+\] youtube search: exit 143 in \S+(: stopped by a signal)?\n\z`)
	if b, _ := os.ReadFile(h.Path("state/beam/beam.log")); !logged.Match(b) {
		t.Errorf("beam.log is %q", b)
	}
}

func TestYouTubeSearch_OnTheTVFromTheBashBeam(t *testing.T) {
	// The bash beam has beam-core do it, with the search on its stdin, never an argument
	for _, c := range []struct {
		name string
		env  []string
	}{{"an LG TV", nil}, {"none set up", []string{"LGTV_HOST="}}} {
		t.Run(c.name, func(t *testing.T) {
			h := newTV(t)
			env := c.env
			if env != nil {
				h.tvs("")
				env = []string{"LGTV_HOST=" + h.host}
			}
			before := len(h.coreRuns())
			r := h.inBash().yt().with(env...).Home.Beam("youtube", "search", "--on-tv", "nature", "film")
			if r.Code != 0 || r.Out != searched {
				t.Errorf("beam youtube search --on-tv: exit %d, %q, %q", r.Code, r.Out, r.Err)
			}
			h.wantSearch("nature film")
			if ran := h.coreRuns()[before:]; !slices.Equal(ran, []string{"tv ytsearch --on-tv --stdin"}) {
				t.Errorf("beam-core ran as %q", ran)
			}
		})
	}
}

func TestYouTubeSearch_TheTVNamedFirstAndTheSearchOnStdin(t *testing.T) {
	h := newTV(t)
	h.yt().input("مطر وثائقي\n").Beam("living", "youtube", "search", "--stdin", "--on-tv").Want(0, searched, "")
	h.wantSearch("مطر وثائقي")
}

func TestYouTubeSearch_AnLGTVGivenByLgtvHostWithNoneSetUp(t *testing.T) {
	h := newTV(t)
	h.tvs("")
	h.yt().with("LGTV_HOST="+h.host).Beam("youtube", "search", "--on-tv", "rain").Want(0, searched, prompt)
	h.wantSearch("rain")
}

func TestYouTubeSearch_OnAnAwakeTVRegistersOnce(t *testing.T) {
	h := newTV(t)
	before := h.state().Registrations
	h.yt().Beam("youtube", "search", "--on-tv", "rain").Want(0, searched, "")
	if got := h.state().Registrations; got != before+1 {
		t.Errorf("the TV was registered with %d times, want once", got-before)
	}
}

func TestYouTubeSearch_AnAwakeTVThatForgotItsKeyPromptsOnce(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"forget": true})
	before := h.state().Prompts
	h.yt().Beam("youtube", "search", "--on-tv", "rain").Want(0, searched, prompt)
	if got := h.state().Prompts; got != before+1 {
		t.Errorf("the TV prompted %d times, want once", got-before)
	}
}

// standbys are the two ways a TV in Quick Start+ standby answers: DIAL as well as SSAP (as a
// real LG TV does), or SSAP only.
var standbys = []struct {
	name string
	dial bool
}{{"DIAL answers", true}, {"DIAL doesn't answer", false}}

func TestYouTubeSearch_QuickStartStandbyIsWokenBeforeTheSearch(t *testing.T) {
	for _, c := range standbys {
		t.Run(c.name, func(t *testing.T) {
			h := newTV(t)
			h.withMAC()
			h.sim.Set(to{"quick_start": true, "power": "Active Standby", "standby_dial": c.dial})
			p := h.yt().with(noWOL).start("youtube", "search", "--on-tv", "rain")
			h.Until("beam to say it wakes the TV", func() bool { return p.Out() != "" || p.Ended() })
			if s := h.state(); p.Out() != waking || s.Power != "Active Standby" || len(s.Launches) != 0 {
				t.Fatalf("before the TV woke: stdout %q, stderr %q, power %q, launches %v; want %q, Active Standby, none",
					p.Out(), p.Err(), s.Power, s.Launches, waking)
			}
			h.sim.Set(to{"power": "on"}) // the wake packet isn't sent (noWOL): the TV wakes here
			p.Wait().Want(0, waking+searched, "")
			h.wantSearch("rain")
		})
	}
}

func TestYouTubeSearch_ATVWokenWhoseDIALStaysSilentIsOnOnceItsPowerSaysSo(t *testing.T) {
	// Off, woken, and then on over SSAP while DIAL doesn't answer: the search goes on once the
	// TV's power state is Active, as it did when SSAP answering was enough
	h := newTV(t)
	h.withMAC()
	h.sim.Set(to{"power": "off"})
	p := h.yt().with(noWOL).start("youtube", "search", "--on-tv", "rain")
	h.Until("beam to say it wakes the TV", func() bool { return p.Out() != "" || p.Ended() })
	if p.Out() != waking {
		t.Fatalf("stdout %q, stderr %q; want %q", p.Out(), p.Err(), waking)
	}
	h.sim.Set(to{"power": "on", "dial_errors": 100000}) // DIAL answers 503 from now on
	h.Within(20*time.Second, "the search to end", p.Ended)
	p.Wait().Want(0, waking+searched, "")
	h.wantSearch("rain")
}

func TestYouTubeSearch_QuickStartStandbyWithoutAMACCantBeWoken(t *testing.T) {
	for _, c := range standbys {
		t.Run(c.name, func(t *testing.T) {
			h := newTV(t)
			h.sim.Set(to{"quick_start": true, "power": "Active Standby", "standby_dial": c.dial})
			h.yt().with(noWOL).Beam("youtube", "search", "--on-tv", "rain").Want(1, "", notOn)
			if got := h.state().Launches; len(got) != 0 {
				t.Errorf("launched %v", got)
			}
		})
	}
}

func TestYouTubeSearch_QuickStartStandbyGivenByLgtvHostIsntWoken(t *testing.T) {
	// The MAC saved is the configured TV's, not the one LGTV_HOST points at
	h := newTV(t)
	h.tvs("living", "living", "lg "+nowhere+" mac="+mac)
	h.sim.Set(to{"quick_start": true, "power": "Active Standby"})
	h.yt().with(noWOL, "LGTV_HOST="+h.host).Beam("youtube", "search", "--on-tv", "rain").Want(1, "",
		prompt+"lgtv: Wake-on-LAN needs the MAC address of the TV at "+h.host+
			", which is only saved for the configured TV (LGTV_HOST points elsewhere)\n")
	if got := h.state().Launches; len(got) != 0 {
		t.Errorf("launched %v", got)
	}
}

func TestYouTubeSearch_AnAwakeTVWithQuickStartIsntWoken(t *testing.T) {
	for _, power := range []string{"Active", "Screen Off"} {
		t.Run(power, func(t *testing.T) {
			h := newTV(t)
			h.withMAC()
			h.sim.Set(to{"quick_start": true, "power": power})
			h.yt().with(noWOL).Beam("youtube", "search", "--on-tv", "rain").Want(0, searched, "")
			h.wantSearch("rain")
		})
	}
}

func TestYouTubeSearch_Usage(t *testing.T) {
	h := newTV(t)
	const usage = "beam: usage: beam youtube search [--on-tv] <query> | --stdin\n"
	for _, c := range []struct {
		args  []string
		stdin string
	}{{[]string{"--on-tv"}, ""}, {[]string{"--on-tv", "--stdin"}, "  \n"}, {[]string{"--stdin", "x"}, "y\n"}, {nil, ""}} {
		h.yt().input(c.stdin).Beam(append([]string{"youtube", "search"}, c.args...)...).Want(1, "", usage)
	}
	if got := h.state().Launches; len(got) != 0 {
		t.Errorf("launched %v", got)
	}
}

func TestYouTubeSearch_ASearchListedHereForAnyKindOfTV(t *testing.T) {
	h := newTV(t)
	seen := h.ytdlp()
	h.tvs("living", "living", "lg "+h.host, "sam", "samsung 127.0.0.9", "cc", "chromecast 127.0.0.9", "box", "dlna 127.0.0.9")
	const line = `{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "C", "duration": 60, "live": false, "views": null}` + "\n"
	for _, tv := range []string{"living", "sam", "cc", "box"} {
		os.Remove(h.Path(seen)) // what yt-dlp read for the TV before
		h.yt().Beam(tv, "youtube", "search", "rain", "s3cret").Want(0, line, "")
		if got := h.read(seen); got != "'ytsearch15:rain s3cret'\n" {
			t.Errorf("%s: yt-dlp read %q", tv, got)
		}
	}
	if got := h.state().Launches; len(got) != 0 {
		t.Errorf("launched %v", got)
	}
}

func TestYouTubeSearch_AFailedSearchLeavesNoneOfItOrALink(t *testing.T) {
	// yt-dlp's error with the search in a link, a link in the search, and the search as a
	// link's scheme or one letter: none of the search and none of a link is said
	h := newTV(t)
	h.Stub("yt-dlp", `cat >/dev/null
echo "ERROR: no results for Cats https://example.test/?t=SeCrEt9 at https://www.youtube.com/results?search_query=cats&sp=SeCrEt9" >&2
exit 1`)
	h.tvs("living", "living", "lg "+h.host)
	for _, c := range []struct {
		search []string
		said   string
	}{{[]string{"cats", "https://example.test/?t=SeCrEt9"}, "the search at the link"},
		{[]string{"cats"}, "the search the link at the link"},
		{[]string{"https"}, "Cats the link at the link"},
		{[]string{"a"}, "Cats the link at the link"}} {
		h.yt().Beam(append([]string{"youtube", "search"}, c.search...)...).Want(1, "", "beam: ERROR: no results for "+c.said+"\n")
	}
}

func TestYouTubeSearch_AFailedSearchEdgeCases(t *testing.T) {
	h := newTV(t)
	h.Stub("yt-dlp", `cat >/dev/null
cat "$HOME/yt-dlp-err" >&2
exit 1`)
	h.tvs("living", "living", "lg "+h.host)
	run := func(t *testing.T, errLine, query, want string) {
		t.Helper()
		h.File("yt-dlp-err", errLine+"\n", 0o600)
		h.yt().input(query+"\n").Beam("youtube", "search", "--stdin").Want(1, "", "beam: "+want+"\n")
	}

	t.Run("Baseline", func(t *testing.T) {
		for _, c := range []struct{ err, query, want string }{
			{"ERROR: no results at https://www.youtube.com/results?search_query=cats&sp=SeCrEt9 now",
				"cats", "ERROR: no results at the link now"},
			{"ERROR: no results for cats at https://www.youtube.com/results?q=cats",
				"cats", "ERROR: no results for the search at the link"},
			{"ERROR: no results for Cats https://example.test/?t=SeCrEt9",
				"cats  https://example.test/?t=SeCrEt9", "ERROR: no results for the search"},
			{"ERROR: bad https://x.test/?token=SeCrEt9", "https", "ERROR: bad the link"},
			{"ERROR: no results for a at https://x.test/?a=1&k=SeCrEt9", "a",
				"ERROR: no results for the search at the link"},
			{"q=a%2Fb%20c a/b+c a%2fb+C a/b\u00a0c", "a/b c", "q=the search the search the search the search"},
			{"no results for cats dogs (catsdogs)", "cats dogs", "no results for the search (catsdogs)"},
		} {
			run(t, c.err, c.query, c.want)
		}
	})

	t.Run("EdgeCases", func(t *testing.T) {
		for _, c := range []struct{ err, query, want string }{
			{"ERROR: Unsupported URL: 'ytsearch15:cats https://example.test/?t=SeCrEt9'",
				"cats https://example.test/?t=SeCrEt9", "ERROR: Unsupported URL: 'ytsearch15:the search'"},
			{"ERROR: (cats)://x.test/?t=SeCrEt9", "(cats)", "ERROR: the link"},
			{"ERROR: (cats)+://x.test/?t=SeCrEt9", "(cats)", "ERROR: the link"},
			{"ERROR: top 10://x.test/?t=SeCrEt9", "top 10", "ERROR: the link"},
			{"ERROR: top 10-://x.test/?t=SeCrEt9", "top 10", "ERROR: the link"},
			{"ERROR: top 10.1://x.test/?t=SeCrEt9", "top 10", "ERROR: the link"},
			{"ERROR: https://x.test/?q=top 10&t=SeCrEt9", "top 10", "ERROR: the link"},
			{"ERROR: café://x.test/?t=SeCrEt9", "café", "ERROR: the link"},
			{"ERROR: café.://x.test/?t=SeCrEt9", "café", "ERROR: the link"},
			{"catséhttps://x.test/?t=SeCrEt9", "dogs", "catséthe link"},
			{"ERROR: cats https://example.test/a/SeCrEt9",
				"cats https://example.test/a", "ERROR: the link"},
			{"ERROR: no results for cats beamsearchmark0 at https://x.test/?q=cats%20dogs&k=SeCrEt9",
				"cats dogs", "ERROR: no results for cats beamsearchmark0 at the link"},
			{"ERROR: bad beamsearchmark0://x.test/?t=SeCrEt9 and BEAMSEARCHMARK0://y.test/?k=1",
				"cats", "ERROR: bad the link and the link"},
			{"ERROR: bad https://x.test/?t=SeCrEt9", "https://", "ERROR: bad the link"},
			{"ERROR: bad https://x.test/?t=SeCrEt9", "://", "ERROR: bad the link"},
			{"ERROR: bad https://x.test/?t=SeCrEt9", ":", "ERRORthe search bad the link"},
			{"ERROR: bad https://x.test/?t=SeCrEt9", "//", "ERROR: bad the link"},
			{"ERROR: bad https://x.test/?t=SeCrEt9", "://x.test", "ERROR: bad the link"},
			{"ERROR: bad cats https://x.test/?t=SeCrEt9", "cats https://", "ERROR: bad the link"},
			{"ERROR: bad https://x.test/?q=cats now", "cats now", "ERROR: bad the link"},
			{"a b", "a\x1cb", "the search"},
			{"x(cats)y and x%28cats%29y", "(cats)", "xthe searchy and xthe searchy"},
			{"x(cats) (catsy and (cats)y xcats)y", "(cats", "xthe search) (catsy and the search)y xcats)y"},
			{"(cats)y xcats)y", "cats)", "(the searchy xcats)y"},
			{"caféa", "\ufffd", "caféa"},
			{"ERROR: no results for ŞAHİD+cats and ŞAHİD%20cats", "ŞAHİD cats", "ERROR: no results for the search and the search"},
			{"ERROR: ŞAHİD+cats://x.test/?t=SeCrEt9", "ŞAHİD cats", "ERROR: the link"},
			{"ERROR: no results for café+bar and café%20bar", "café bar", "ERROR: no results for the search and the search"},
			{"ERROR: no results for 日本+語 and 日本%20語", "日本 語", "ERROR: no results for the search and the search"},
			{"ERROR: no results for naïve+x+y and naïve%20x%20y", "naïve x y", "ERROR: no results for the search and the search"},
		} {
			run(t, c.err, c.query, c.want)
		}

		// Debug logging hides raw non-ASCII +/%20 forms too (hide_search / hideSearch).
		_ = os.Remove(h.Path("state/beam/beam.log"))
		h.File("yt-dlp-err", "ERROR: no results for ŞAHİD+cats\nERROR: no results for ŞAHİD%20cats\n", 0o600)
		h.yt().with("BEAM_DEBUG=1").input("ŞAHİD cats\n").Beam("youtube", "search", "--stdin").
			Want(1, "", "beam: ERROR: no results for the search\n")
		logText := h.read("state/beam/beam.log")
		if strings.Contains(logText, "ŞAHİD") || strings.Contains(logText, "cats") {
			t.Errorf("search leaked into beam.log:\n%s", logText)
		}
	})
}

func TestYouTubeSearch_OtherKindsOfTVSayOnTheTVIsntSupported(t *testing.T) {
	h := newTV(t)
	h.tvs("living", "living", "lg "+h.host, "sam", "samsung 127.0.0.9", "cc", "chromecast 127.0.0.9", "box", "dlna 127.0.0.9")
	for _, c := range [][2]string{{"sam", "samsung"}, {"cc", "chromecast"}, {"box", "dlna"}} {
		h.yt().Beam(c[0], "youtube", "search", "--on-tv", "rain").Want(2, "", "beam: YouTube search on the TV isn't supported for "+
			c[1]+" TVs (LG only); without --on-tv it lists the results here\n")
	}
}

func TestYouTubeSearch_AVideoGoesToLgtvYouTube(t *testing.T) {
	// Playing goes over DIAL and YouTube's servers (not here): its errors show the route
	h := newTV(t)
	h.yt().input("https://example.com/x?token=s3cret\n").Beam("youtube", "--stdin").Want(1, "",
		"lgtv: can't find a YouTube video id in the link\n")
	h.sim.Set(to{"power": "off"})
	h.yt().Beam("youtube", "https://youtu.be/dQw4w9WgXcQ").Want(1, "", notOn)
}

func TestYouTubeSearch_ASceneCalledYouTubeStillRunsAloneAndIsWarnedAbout(t *testing.T) {
	h := newTV(t)
	h.scene("youtube", "vol 20\n")
	const warn = "beam: the scene 'youtube' has the name of a beam command: 'beam youtube' with nothing after it " +
		"still runs it, but beam web and the MCP server hide it; rename it: mv "
	r := h.yt().Home.Beam("youtube")
	if r.Code != 0 || r.Out != "> beam vol 20\n" || !strings.HasPrefix(r.Err, warn) {
		t.Errorf("beam youtube: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	h.wantVolume(20, false)
	r = h.yt().Home.Beam("scenes")
	if r.Code != 0 || r.Out != "youtube\n" || !strings.HasPrefix(r.Err, warn) {
		t.Errorf("beam scenes: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
}

func TestYouTubeSearch_ASceneCalledLikeANewCommandIsWarnedAbout(t *testing.T) {
	// notify became a beam command (#123): a scene of that name is warned about, as any
	h := newTV(t)
	h.scene("notify", "vol 20\n")
	r := h.yt().Home.Beam("scenes")
	if r.Code != 0 || r.Out != "notify\n" ||
		!strings.Contains(r.Err, "the scene 'notify' has the name of a beam command: 'beam notify' runs the command instead") ||
		!strings.Contains(r.Err, "rename it: mv ") || !strings.HasSuffix(strings.TrimRight(r.Err, " \n\t"), "/notify-scene") {
		t.Errorf("beam scenes: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
}
