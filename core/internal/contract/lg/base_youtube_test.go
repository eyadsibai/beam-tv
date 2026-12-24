//go:build linux || darwin

package lg

import (
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	lgsim "github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

const (
	baseYTVideo        = "jNQXAC9IVRw"
	baseWakeNotice     = "the TV is off: turning it on\n"
	baseDialCloseError = "lgtv: close failed: 403 access denied\n"
)

func baseSearchLaunch(query string) lgsim.Launch {
	return lgsim.Launch{
		ID:     baseYouTube,
		Params: map[string]any{"contentTarget": "https://www.youtube.com/tv?launch=search&q=" + query},
	}
}

func TestLGYouTubeSearch_StartsAndRepeats(t *testing.T) {
	h := newTV(t)
	h.yt().Beam("tv", "ytsearch", "--on-tv", "nature", "documentary").Want(0, searched, "")
	h.baseWantApp(baseYouTube)
	h.wantSearch("nature documentary")
	launch := baseSearchLaunch("nature%20documentary")
	h.baseWantLaunches(launch, launch)
}

func TestLGYouTubeSearch_AlreadyOnScreen(t *testing.T) {
	for _, test := range []struct{ name, input, query, escaped string }{
		{"reserved characters", "cats  &  dogs #shorts\n", "cats & dogs #shorts", "cats%20%26%20dogs%20%23shorts"},
		{"Arabic", "وثائقي طبيعة\n", "وثائقي طبيعة", "%D9%88%D8%AB%D8%A7%D8%A6%D9%82%D9%8A%20%D8%B7%D8%A8%D9%8A%D8%B9%D8%A9"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newTV(t)
			h.sim.Set(to{"app": baseYouTube})
			h.input(test.input).Beam("tv", "ytsearch", "--on-tv", "--stdin").Want(0, searched, "")
			h.wantSearch(test.query)
			h.baseWantLaunches(baseSearchLaunch(test.escaped))
		})
	}
}

func TestLGYouTubeSearch_ClosesBackToLiveTV(t *testing.T) {
	h := newTV(t)
	h.yt().Beam("tv", "ytsearch", "--on-tv", "rain").Want(0, searched, "")
	h.Beam("tv", "close", "youtube").Want(0, "closed YouTube\nback to Live TV\n", "")
	h.baseWantApp(liveTV)
}

func TestLGYouTubeSearch_WaitsForSlowStart(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"launch_delay": 1.5})
	h.yt().Beam("tv", "ytsearch", "--on-tv", "rain").Want(0, searched, "")
	h.baseWantApp(baseYouTube)
	h.wantSearch("rain")
	launch := baseSearchLaunch("rain")
	h.baseWantLaunches(launch, launch)
}

func TestLGYouTubeSearch_TimedOutStartStillGoesBackOnClose(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"launch_delay": 3})
	h.yt().with("LGTV_YT_START=1").Beam("tv", "ytsearch", "--on-tv", "rain").Want(1, "",
		"lgtv: the TV's YouTube app didn't come on screen; once it's up, search again\n")
	h.baseWantLaunches(baseSearchLaunch("rain"))
	h.Until("YouTube on screen", func() bool { return h.state().App == baseYouTube })
	h.Beam("tv", "close", "youtube").Want(0, "closed YouTube\nback to Live TV\n", "")
}

// The viewer switches apps once beam has seen YouTube come on screen, while it waits for the
// app to settle. The switch is the simulator's, right after its answer that named YouTube:
// one made when the test saw YouTube on screen could come before beam had (and the TV's
// answers here are slow, which made that likely).
func TestLGYouTubeSearch_ViewerSwitchesAppsDuringSettle(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"foreground_delay": 0.3, "leave_once_seen": to{baseYouTube: "netflix"}})
	h.with("LGTV_YT_SETTLE=3").Beam("tv", "ytsearch", "--on-tv", "rain").
		Want(0, "you left YouTube on the TV, so the search wasn't sent again\n", "")
	h.baseWantApp("netflix")
	h.baseWantLaunches(baseSearchLaunch("rain"))
}

func TestLGYouTubeSearch_ForegroundPermissionDenied(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"errors": to{"ssap://com.webos.applicationManager/getForegroundAppInfo": "401 insufficient permissions"}})
	h.yt().Beam("tv", "ytsearch", "--on-tv", "rain").Want(0,
		"asked the TV's YouTube app to search; the TV didn't say what's on screen, so check it\n", "")
	h.baseWantLaunches(baseSearchLaunch("rain"))
	h.sim.Set(to{"errors": to{}})
	h.Beam("tv", "close", "youtube").Want(0, "closed YouTube\n", "")
	h.baseWantApp(baseHomeApp)
}

func TestLGYouTubeSearch_UsageAndTVOff(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "ytsearch", "--on-tv").Want(1, "", "lgtv: usage: rimokon tv ytsearch [--on-tv] <query> | --stdin\n")
	h.input("\n").Beam("tv", "ytsearch", "--on-tv", "--stdin").Want(1, "", "lgtv: nothing came on stdin\n")
	h.sim.Set(to{"power": "off"})
	h.Beam("tv", "ytsearch", "--on-tv", "rain").Want(1, "", notOn)
	h.baseWantLaunches()
}

func TestLGYouTubeSearch_RefusesLinks(t *testing.T) {
	h := newTV(t)
	h.input("https://youtu.be/dQw4w9WgXcQ?t=s3cret\n").Beam("tv", "ytsearch", "--on-tv", "--stdin").Want(1, "",
		"lgtv: that's a link, not a search: play it with rimokon tv youtube (a YouTube video) or rimokon cast (any other link)\n")
	h.baseWantLaunches()
}

func (h *home) baseWakeForYouTube(p *contract.Process) {
	h.t.Helper()
	h.Within(30*time.Second, "the TV's wake notice", func() bool {
		return strings.Contains(p.Out(), "\n") || p.Ended()
	})
	first, _, _ := strings.Cut(p.Out(), "\n")
	if first+"\n" != baseWakeNotice {
		h.t.Fatalf("first line before waking: %q, stderr %q", first, p.Err())
	}
	h.sim.Set(to{"power": "on"})
}

func TestLGYouTubeSearch_WakesTheTV(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.sim.Set(to{"power": "off"})
	p := h.yt().with(noWOL).start("tv", "ytsearch", "--on-tv", "rain")
	h.baseWakeForYouTube(p)
	p.Wait().Want(0, baseWakeNotice+searched, "")
	h.wantSearch("rain")
}

func (h *home) baseDIAL(method string) (int, string) {
	h.t.Helper()
	req, err := http.NewRequest(method, "http://"+net.JoinHostPort(h.host, "36866")+"/apps/YouTube", nil)
	if err != nil {
		h.t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	if resp.StatusCode >= 400 {
		h.t.Fatalf("DIAL %s: %s: %s", method, resp.Status, body)
	}
	return resp.StatusCode, string(body)
}

func (h *home) baseDIALPreviouslyOpenedOverSSAP() {
	h.t.Helper()
	h.Beam("tv", "app", "youtube").Want(0, "launched YouTube\n", "")
	h.Beam("tv", "app", "netflix").Want(0, "launched Netflix\n", "")
	_, xml := h.baseDIAL(http.MethodGet)
	for _, fragment := range []string{"<state>running</state>", "<additionalData></additionalData>"} {
		if !strings.Contains(xml, fragment) {
			h.t.Errorf("DIAL XML %q lacks %q", xml, fragment)
		}
	}
}

// Playing next contacts YouTube's lounge service. The sealed test stops at DIAL's screen ID.
func (h *home) baseStopAfterDIALScreen(p *contract.Process) *contract.Result {
	h.t.Helper()
	h.Within(40*time.Second, "a screen id from DIAL", func() bool {
		return h.state().DIAL.Screen != "" || p.Ended()
	})
	ended := p.Ended()
	if !ended {
		p.CtrlC()
	}
	r := p.Wait()
	if ended {
		h.t.Fatalf("beam tv youtube ended before the test stopped it: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	return r
}

func (h *home) baseWantDIALLog(want ...string) {
	h.t.Helper()
	if got := h.state().DIAL.Log; !slices.Equal(got, want) {
		h.t.Errorf("DIAL log %v, want %v", got, want)
	}
}

func (h *home) baseWantYouTubeRunning(want bool) {
	h.t.Helper()
	if got := slices.Contains(h.state().Running, baseYouTube); got != want {
		h.t.Errorf("YouTube running: %v, want %v", got, want)
	}
}

func TestLGDIAL_CloseStopsAndGoesBack(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "app", "youtube").Want(0, "launched YouTube\n", "")
	if code, _ := h.baseDIAL(http.MethodPost); code != 201 {
		t.Errorf("DIAL POST returned %d, want 201", code)
	}
	h.Beam("tv", "close", "youtube").Want(0, "closed YouTube\nback to Live TV\n", "")
	h.baseWantApp(liveTV)
	h.baseWantDIALLog("POST", "DELETE")
	h.baseWantYouTubeRunning(false)
	_, xml := h.baseDIAL(http.MethodGet)
	if !strings.Contains(xml, "<state>stopped</state>") {
		t.Errorf("DIAL XML lacks stopped state: %q", xml)
	}
}

func TestLGDIAL_CloseInTheBackground(t *testing.T) {
	h := newTV(t)
	h.baseDIAL(http.MethodPost)
	h.Beam("tv", "app", "netflix").Want(0, "launched Netflix\n", "")
	h.Beam("tv", "close", "youtube").Want(0, "closed YouTube\n", "")
	h.baseWantApp("netflix")
	h.baseWantDIALLog("POST", "DELETE")
}

func TestLGDIAL_RefusedCloseOfUnsupportedApp(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "app", "netflix").Want(0, "launched Netflix\n", "")
	h.sim.Set(to{"errors": to{"ssap://system.launcher/close": "403 access denied"}})
	h.Beam("tv", "close", "netflix").Want(1, "", baseDialCloseError)
	h.baseWantDIALLog()
}

func TestLGDIAL_CloseReportsThe403WhenDIALCannotStopIt(t *testing.T) {
	for _, setting := range []struct {
		name   string
		values to
	}{
		{"unavailable", to{"dial_errors": 5}},
		{"garbled reply", to{"dial_garbled": 1}},
	} {
		t.Run(setting.name, func(t *testing.T) {
			h := newTV(t)
			h.baseDIAL(http.MethodPost)
			h.sim.Set(setting.values)
			h.Beam("tv", "close", "youtube").Want(1, "", baseDialCloseError)
			h.baseWantYouTubeRunning(true)
		})
	}
}

func TestLGDIAL_ReattachesToYouTubeWithoutAScreenID(t *testing.T) {
	h := newTV(t)
	h.baseDIALPreviouslyOpenedOverSSAP()
	r := h.baseStopAfterDIALScreen(h.with(noWOL).start("tv", "youtube", baseYTVideo))
	h.baseWantApp(baseYouTube)
	h.baseWantDIALLog("POST")
	if strings.Contains(r.Err, "screen id") || strings.Contains(r.Out, "turning it on") {
		t.Errorf("unexpected stdout %q or stderr %q", r.Out, r.Err)
	}
	h.Beam("tv", "close", "youtube").Want(0, "closed YouTube\nback to Netflix\n", "")
	h.baseWantApp("netflix")
	h.baseWantDIALLog("POST", "DELETE")
}

func TestLGDIAL_StopsAndStartsAppThatWillNotReattach(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"dial_reattach": false})
	h.baseDIALPreviouslyOpenedOverSSAP()
	h.baseStopAfterDIALScreen(h.with(noWOL).start("tv", "youtube", baseYTVideo))
	h.baseWantApp(baseYouTube)
	h.baseWantDIALLog("POST", "DELETE", "POST")
}

// YouTube quit between the last running-state poll and DELETE. The 404 on
// that stop is equivalent to a successful stop, and a fresh POST is needed.
func TestLGDIAL_RelaunchesAfterStopRace(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"dial_reattach": false, "dial_stop_race": true})
	h.baseDIALPreviouslyOpenedOverSSAP()
	h.baseStopAfterDIALScreen(h.with(noWOL).start("tv", "youtube", baseYTVideo))
	h.baseWantApp(baseYouTube)
	h.baseWantDIALLog("POST", "DELETE", "POST")
	h.baseWantYouTubeRunning(true)
}

func TestLGDIAL_TimesOutWaitingForScreenID(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"dial_screens": false})
	h.baseDIALPreviouslyOpenedOverSSAP()
	began := time.Now()
	h.with(noWOL, "LGTV_YT_DIAL=3").Beam("tv", "youtube", baseYTVideo).Want(1, "",
		"lgtv: the TV's YouTube app didn't give a screen id\n")
	if elapsed := time.Since(began); elapsed >= 20*time.Second {
		t.Errorf("waiting for a screen took %s, want under 20s", elapsed)
	}
	h.baseWantDIALLog("POST")
}

func TestLGDIAL_DIALFailureDoesNotWakeATVThatsOn(t *testing.T) {
	t.Run("paired recently", func(t *testing.T) {
		h := newTV(t)
		h.withMAC()
		h.sim.Set(to{"dial_errors": 1})
		r := h.baseStopAfterDIALScreen(h.with(noWOL).start("tv", "youtube", baseYTVideo))
		if strings.Contains(r.Out, "the TV is off") {
			t.Errorf("TV that's on reported off: stdout %q", r.Out)
		}
		h.baseWantDIALLog("POST")
	})
	t.Run("stale pairing key", func(t *testing.T) {
		h := newTV(t)
		h.withMAC()
		old := time.Now().Add(-8 * 24 * time.Hour)
		if err := os.Chtimes(h.Path(key), old, old); err != nil {
			t.Fatal(err)
		}
		h.sim.Set(to{"dial_errors": 2})
		r := h.baseStopAfterDIALScreen(h.with(noWOL).start("tv", "youtube", baseYTVideo))
		if strings.Contains(r.Out, "the TV is off") {
			t.Errorf("TV that's on reported off: stdout %q", r.Out)
		}
		h.baseWantDIALLog("POST")
	})
}

func TestLGDIAL_RefusedStop(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"dial_reattach": false, "dial_stop_refused": true})
	h.baseDIALPreviouslyOpenedOverSSAP()
	h.with(noWOL, "LGTV_YT_DIAL=15").Beam("tv", "youtube", baseYTVideo).Want(1, "",
		"lgtv: couldn't stop the TV's YouTube app over DIAL to start it again (HTTP Error 403: Forbidden)\n")
	h.baseWantDIALLog("POST", "DELETE")
}

func TestLGDIAL_MoreLaunchesDoNotGiveAScreen(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"dial_reattach": false})
	h.baseDIALPreviouslyOpenedOverSSAP()
	for range 2 {
		if code, _ := h.baseDIAL(http.MethodPost); code != 201 {
			t.Errorf("DIAL POST returned %d, want 201", code)
		}
	}
	if screen := h.state().DIAL.Screen; screen != "" {
		t.Errorf("DIAL screen ID %q, want none", screen)
	}
	_, xml := h.baseDIAL(http.MethodGet)
	if !strings.Contains(xml, "<additionalData></additionalData>") {
		t.Errorf("DIAL XML lacks empty additional data: %q", xml)
	}
}

func TestLGDIAL_InvalidWaitUsesDefault(t *testing.T) {
	for _, wait := range []string{"0", "-5", "nan"} {
		t.Run(wait, func(t *testing.T) {
			h := newTV(t)
			h.sim.Set(to{"dial_screens": false})
			p := h.with(noWOL, "LGTV_YT_DIAL="+wait).start("tv", "youtube", baseYTVideo)
			time.Sleep(4 * time.Second)
			if p.Ended() {
				r := p.Wait()
				t.Fatalf("gave up within four seconds: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
			}
			p.CtrlC()
			p.Wait()
		})
	}
}

func TestLGDIAL_WakesQuickStartStandbyWhenDIALIsSilent(t *testing.T) {
	h := newTV(t)
	h.withMAC()
	h.sim.Set(to{"quick_start": true, "standby_dial": false})
	h.sim.Set(to{"power": "off"})
	h.wantPower("Active Standby")
	p := h.with(noWOL).start("tv", "youtube", baseYTVideo)
	h.baseWakeForYouTube(p)
	h.baseStopAfterDIALScreen(p)
	h.baseWantDIALLog("POST")
}
