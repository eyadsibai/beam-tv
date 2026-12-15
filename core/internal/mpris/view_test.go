package mpris

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

var tvNetflix = tvStatus{known: true, reachable: true, on: true, app: "netflix", name: "Living room", volume: 20, hasVolume: true}

func casting(state string, changes ...any) castState {
	c := castState{"state": state, "index": 0.0, "title": "Movie", "src": "/v/My Movie.mkv", "position": 60.0,
		"duration": 5400.0, "queue": []any{map[string]any{"src": "/v/My Movie.mkv"}, map[string]any{"src": "/v/Next.mkv"}}}
	for i := 0; i+1 < len(changes); i += 2 {
		c[changes[i].(string)] = changes[i+1]
	}
	return c
}

func TestParseTVStatus(t *testing.T) {
	for _, c := range []struct {
		text string
		code int
		want tvStatus
	}{
		{"power:   Active\napp:     netflix\nvolume:  12 (muted)\n", 0,
			tvStatus{known: true, reachable: true, on: true, app: "netflix", volume: 12, hasVolume: true, muted: true}},
		// The panel is dark but the sound plays (#131)
		{"power: Screen Off\napp: netflix\n", 0, tvStatus{known: true, reachable: true, on: true, app: "netflix"}},
		{"", 1, tvStatus{known: true}},
		// Samsung says no app
		{"tv:      Samsung Q80 QE55\npower:   on\nvolume:  8\n", 0,
			tvStatus{known: true, reachable: true, on: true, name: "Samsung Q80 QE55", volume: 8, hasVolume: true}},
		// The first of a field counts
		{"app: a\napp: b\nvolume: x\n", 0, tvStatus{known: true, reachable: true, on: true, app: "a"}},
	} {
		if got := parseTVStatus(c.text, c.code); got != c.want {
			t.Errorf("%q, %d:\n got %+v\nwant %+v", c.text, c.code, got, c.want)
		}
	}
	// Quick Start+ standby answers, but the TV is off
	for _, power := range []string{"Active Standby", "Suspend", "Power Off", "OFF"} {
		if parseTVStatus("power: "+power+"\napp: ?\n", 0).on {
			t.Errorf("%s is on", power)
		}
	}
}

func TestApps(t *testing.T) {
	for id, want := range map[string]string{"youtube.leanback.v4": "YouTube", "com.webos.app.hdmi2": "HDMI 2",
		"com.example.coolStream": "CoolStream", "?": "", "": "", " netflix ": "Netflix", "plain": "Plain",
		"com.example.élan": "Élan"} {
		if got := prettyApp(id); got != want {
			t.Errorf("prettyApp(%q) = %q, want %q", id, got, want)
		}
	}
	for _, id := range []string{"netflix", "", "?", "com.disney.disneyplus"} { // "": Samsung's, the TV is on
		if !isMediaApp(id) {
			t.Errorf("%q isn't a media app", id)
		}
	}
	for _, id := range []string{"com.webos.app.home", "com.webos.app.hdmi1", "com.limelight.webos",
		"com.webos.app.externalinput.av1", "com.google.android.tvlauncher", "com.sony.dtv.HDMI3"} {
		if isMediaApp(id) {
			t.Errorf("%q is a media app", id)
		}
	}
}

func TestDecide_NothingToControl(t *testing.T) {
	for _, c := range []struct {
		cast castState
		tv   tvStatus
		kind string
	}{
		{nil, tvStatus{}, "lg"},
		{castState{"state": "idle"}, tvStatus{known: true, reachable: true, app: "netflix"}, "lg"},
		{castState{"state": "stopped"}, tvStatus{known: true, reachable: true, on: true, app: "com.limelight.webos"}, "lg"},
		{nil, tvNetflix, "dlna"}, // a TV with no remote shows only what's cast
		{nil, tvNetflix, "chromecast"},
	} {
		if v := decide(c.cast, c.tv, c.kind, "Playing", false); v != nil {
			t.Errorf("%v, %+v, %s: %+v", c.cast, c.tv, c.kind, v)
		}
	}
	if v := decide(casting("playing"), tvStatus{}, "dlna", "Playing", false); v == nil || v.source != "cast" {
		t.Errorf("a cast on a DLNA TV: %+v", v)
	}
}

func TestDecide_TheCastWinsOverTheTV(t *testing.T) {
	v := decide(casting("playing"), tvNetflix, "lg", "Paused", false)
	want := &view{source: "cast", status: "Playing", title: "Movie", artist: "Living room", track: "/org/beam_tv/cast/0",
		length: 5400_000_000, position: 60_000_000, url: "file:///v/My%20Movie.mkv", canSeek: true, canNext: true,
		canPrev: true} // past 0:10, previous goes back to the start
	if !reflect.DeepEqual(v, want) {
		t.Errorf("got  %+v\nwant %+v", v, want)
	}
}

func TestDecide_CastStates(t *testing.T) {
	if v := decide(casting("paused"), tvStatus{}, "lg", "Playing", false); v.status != "Paused" || v.artist != "TV" {
		t.Errorf("paused: %+v", v)
	}
	starting := decide(casting("starting", "position", 0.0, "duration", 0.0), tvStatus{}, "lg", "Playing", false)
	if starting.status != "Playing" || starting.canSeek || starting.length != 0 {
		t.Errorf("starting: %+v", starting)
	}
	last := decide(casting("playing", "index", 1.0, "src", "https://example.com/x", "title", ""), tvStatus{}, "lg", "", false)
	if last.canNext || last.url != "https://example.com/x" || last.track != "/org/beam_tv/cast/1" || last.title != "x" {
		t.Errorf("last: %+v", last)
	}
	odd := decide(castState{"state": "playing", "src": "rel/a b.mkv", "position": "12", "duration": 7.9, "index": -3.0},
		tvStatus{}, "lg", "", false)
	if odd.url != "" || odd.title != "a b.mkv" || odd.position != 12_000_000 || odd.length != 7_000_000 ||
		odd.track != "/org/beam_tv/cast/0" || !odd.canNext || !odd.canPrev { // (-3+1 < 0 items: next, as Python had it)
		t.Errorf("odd: %+v", odd)
	}
	if v := decide(castState{"state": "preparing"}, tvStatus{}, "lg", "", false); v.title != "Casting" || v.track != "/org/beam_tv/cast/0" {
		t.Errorf("nothing said: %+v", v)
	}
}

// A length or a position too long for its microseconds to fit an int64 is the longest that
// does, never below 0.
func TestDecide_HugeTimes(t *testing.T) {
	for _, secs := range []float64{9223372036855, 1e13, 1e300} { // (Inf, as NaN, is no number: 0)
		v := decide(castState{"state": "playing", "duration": secs, "position": secs}, tvStatus{}, "lg", "", false)
		if v.length <= 0 || v.position <= 0 || v.position > v.length {
			t.Errorf("%g s: length %d, position %d", secs, v.length, v.position)
		}
	}
}

func TestDecide_TheTV(t *testing.T) {
	v := decide(nil, tvNetflix, "lg", "Paused", false)
	want := &view{source: "tv", status: "Paused", title: "Netflix", artist: "Living room", track: "/org/beam_tv/tv",
		canNext: true, canPrev: true, volume: 0.2, hasVol: true}
	if !reflect.DeepEqual(v, want) {
		t.Errorf("got  %+v\nwant %+v", v, want)
	}
	if v := decide(nil, tvNetflix, "lg", "Playing", true); v.hasVol { // a speaker: beam vol is the speaker's
		t.Errorf("a speaker, and volume: %+v", v)
	}
	noVolume := tvNetflix
	noVolume.hasVolume = false
	if v := decide(nil, noVolume, "lg", "Playing", false); v.hasVol {
		t.Errorf("no volume said, and volume: %+v", v)
	}
	loud := tvNetflix
	loud.volume, loud.app = 150, ""
	if v := decide(nil, loud, "samsung", "Playing", false); v.volume != 1 || v.title != "TV" {
		t.Errorf("%+v", v)
	}
}

func TestMetadataFields(t *testing.T) {
	got := metadataFields(decide(casting("playing"), tvStatus{}, "lg", "", false))
	want := []field{{"mpris:trackid", "o", "/org/beam_tv/cast/0"}, {"xesam:title", "s", "Movie"},
		{"xesam:artist", "as", []string{"TV"}}, {"mpris:length", "x", int64(5400_000_000)},
		{"xesam:url", "s", "file:///v/My%20Movie.mkv"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %#v\nwant %#v", got, want)
	}
	for _, f := range metadataFields(decide(nil, tvNetflix, "lg", "Playing", false)) {
		if f.key == "mpris:length" || f.key == "xesam:url" {
			t.Errorf("the TV's has %s", f.key)
		}
	}
}

func TestCommands(t *testing.T) {
	for _, c := range [][4]string{
		{"PlayPause", "Playing", "pause", "Paused"}, {"PlayPause", "Paused", "play", "Playing"},
		{"PlayPause", "Stopped", "play", "Playing"}, {"Stop", "Playing", "stop", "Stopped"},
		{"Next", "Paused", "ff", "Paused"}, {"Previous", "Playing", "rew", "Playing"},
		{"Play", "Paused", "play", "Playing"}, {"Pause", "Playing", "pause", "Paused"},
	} {
		if verb, after := tvCommand(c[0], c[1]); verb != c[2] || after != c[3] {
			t.Errorf("%s when %s: %s, %s", c[0], c[1], verb, after)
		}
	}
	for action, want := range map[string]string{"PlayPause": "toggle", "Play": "resume", "Previous": "prev",
		"Next": "next", "Stop": "stop", "Pause": "pause"} {
		if castCommand[action] != want {
			t.Errorf("%s: %s", action, castCommand[action])
		}
	}
}

func TestBackoff(t *testing.T) {
	b := newBackoff(15, 120)
	var got []float64
	for range 6 {
		got = append(got, b.next())
	}
	if !reflect.DeepEqual(got, []float64{15, 30, 60, 120, 120, 120}) {
		t.Errorf("%v", got)
	}
	b.reset()
	if b.next() != 15 {
		t.Error("reset didn't")
	}
}

func TestQuote(t *testing.T) {
	if got := quote("/v/My Movie (2001) é?#.mkv"); got != "/v/My%20Movie%20%282001%29%20%C3%A9%3F%23.mkv" {
		t.Errorf("quote: %s", got)
	}
	for in, want := range map[string]string{"/v/My%20Movie.mkv": "/v/My Movie.mkv", "/a%zz%2": "/a%zz%2",
		"/%C3%A9": "/é", "/%ff": "/\uFFFD"} {
		if got := unquote(in); got != want {
			t.Errorf("unquote(%q) = %q", in, got)
		}
	}
}

// ---------- the player's name ----------

type nameTest struct {
	t        *testing.T
	now      time.Time
	free     bool
	requests int
	releases int
	logged   []string
	pending  func() // the retry it scheduled
	waits    []time.Duration
	n        *ownedName
}

func newNameTest(t *testing.T) *nameTest {
	nt := &nameTest{t: t, now: time.Unix(1000, 0)}
	nt.n = &ownedName{name: "org.example", backoff: newBackoff(30, 600), clock: func() time.Time { return nt.now },
		request: func() (bool, error) { nt.requests++; return nt.free, nil },
		release: func() error { nt.releases++; return nil },
		log:     func(s string) { nt.logged = append(nt.logged, s) },
		schedule: func(d time.Duration, f func()) func() {
			nt.waits = append(nt.waits, d)
			nt.pending = f
			return func() { nt.pending = nil }
		}}
	return nt
}

func (nt *nameTest) want(w bool) {
	nt.n.set(w)
	nt.n.settleNow()
}

func (nt *nameTest) retry() {
	f := nt.pending
	if f == nil {
		nt.t.Fatal("no retry pending")
	}
	f()
}

func TestName_OwnsAndReleases(t *testing.T) {
	nt := newNameTest(t)
	nt.free = true
	nt.want(true)
	nt.want(true)
	nt.want(false)
	if nt.requests != 1 || nt.releases != 1 || len(nt.logged) > 0 {
		t.Errorf("requests %d, releases %d, logged %q", nt.requests, nt.releases, nt.logged)
	}
}

func TestName_TakenIsSaidOnceAndAskedForAgainLater(t *testing.T) {
	nt := newNameTest(t)
	for range 20 {
		nt.want(true)
	}
	if nt.requests != 1 { // not on every update
		t.Errorf("%d requests", nt.requests)
	}
	if want := []string{"org.example is taken by something else; trying again now and then"}; !reflect.DeepEqual(nt.logged, want) {
		t.Errorf("logged %q", nt.logged)
	}
	nt.now = nt.now.Add(31 * time.Second)
	for range 5 {
		nt.want(true)
	}
	if nt.requests != 2 || len(nt.logged) != 1 { // said once already
		t.Errorf("%d requests, logged %q", nt.requests, nt.logged)
	}
	nt.now = nt.now.Add(59 * time.Second) // the next wait is 60 s
	nt.want(true)
	if nt.requests != 2 {
		t.Errorf("%d requests", nt.requests)
	}
	nt.free, nt.now = true, nt.now.Add(2*time.Second)
	nt.want(true)
	if nt.requests != 3 || !nt.n.owned || !nt.n.retryAt.IsZero() || nt.pending != nil {
		t.Errorf("%d requests, owned %v, retry at %v", nt.requests, nt.n.owned, nt.n.retryAt)
	}
	// Taken again later: said again, and the wait is back at the first
	nt.want(false)
	nt.free = false
	nt.want(true)
	if len(nt.logged) != 2 || nt.waits[len(nt.waits)-1] != 30*time.Second {
		t.Errorf("logged %q, waits %v", nt.logged, nt.waits)
	}
}

// A paused cast sends nothing new: the retry can't wait for the next update.
func TestName_AskedForAgainWithoutAnotherUpdate(t *testing.T) {
	nt := newNameTest(t)
	nt.want(true)
	nt.now = nt.now.Add(30 * time.Second)
	nt.retry()
	nt.free = true
	nt.now = nt.now.Add(60 * time.Second)
	nt.retry()
	if !reflect.DeepEqual(nt.waits, []time.Duration{30 * time.Second, 60 * time.Second}) || nt.requests != 3 || !nt.n.owned {
		t.Errorf("waits %v, %d requests, owned %v", nt.waits, nt.requests, nt.n.owned)
	}
}

func TestName_ARequestThatFails(t *testing.T) {
	nt := newNameTest(t)
	nt.n.request = func() (bool, error) { nt.requests++; return false, errors.New("bus gone") }
	for range 5 {
		nt.want(true)
	}
	if nt.n.owned || nt.requests != 1 || len(nt.logged) != 1 || !strings.Contains(nt.logged[0], "org.example couldn't be requested (bus gone)") {
		t.Errorf("owned %v, %d requests, logged %q", nt.n.owned, nt.requests, nt.logged)
	}
	nt.n.request = func() (bool, error) { return true, nil }
	nt.now = nt.now.Add(31 * time.Second)
	nt.want(true)
	if !nt.n.owned {
		t.Error("not owned")
	}
}

// A request that timed out may have been granted all the same: given up, the name is
// released, owned or not; once.
func TestName_ARequestThatTimedOutIsReleased(t *testing.T) {
	nt := newNameTest(t)
	nt.n.request = func() (bool, error) { nt.requests++; return false, context.DeadlineExceeded }
	nt.want(true)
	nt.want(false)
	nt.want(false)
	if nt.releases != 1 || nt.n.owned {
		t.Errorf("%d releases, owned %v", nt.releases, nt.n.owned)
	}
	// One that was answered "taken" leaves nothing to release
	nt = newNameTest(t)
	nt.want(true)
	nt.want(false)
	if nt.releases != 0 {
		t.Errorf("%d releases of a name that was taken", nt.releases)
	}
}

func TestName_AReleaseThatFails(t *testing.T) {
	nt := newNameTest(t)
	nt.free = true
	nt.n.release = func() error { return errors.New("bus gone") }
	nt.want(true)
	nt.want(false)
	if nt.n.owned || len(nt.logged) != 1 || !strings.Contains(nt.logged[0], "couldn't release org.example: bus gone") {
		t.Errorf("owned %v, logged %q", nt.n.owned, nt.logged)
	}
}

// Given up while the request is out: it's released once it's granted, not before.
func TestName_ReleasedWhileTheRequestIsOut(t *testing.T) {
	nt := newNameTest(t)
	var mu sync.Mutex
	var events []string
	asked, answer := make(chan struct{}), make(chan struct{})
	nt.n.request = func() (bool, error) {
		close(asked)
		<-answer
		mu.Lock()
		events = append(events, "granted")
		mu.Unlock()
		return true, nil
	}
	nt.n.release = func() error {
		mu.Lock()
		events = append(events, "released")
		mu.Unlock()
		return nil
	}
	done := make(chan struct{})
	nt.n.set(true)
	go func() { nt.n.settleNow(); close(done) }()
	<-asked
	nt.n.want(false)
	close(answer)
	<-done
	nt.n.settleNow()
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(events, []string{"granted", "released"}) || nt.n.owned {
		t.Errorf("events %q, owned %v", events, nt.n.owned)
	}
}

func TestName_CloseDropsTheRetry(t *testing.T) {
	nt := newNameTest(t)
	nt.want(true)
	f := nt.pending
	nt.n.close()
	if nt.pending != nil {
		t.Error("the retry is still pending")
	}
	f() // one that fires all the same does nothing
	nt.want(true)
	if nt.requests != 1 {
		t.Errorf("%d requests", nt.requests)
	}
}

func TestClean(t *testing.T) {
	for in, want := range map[string]string{"Night\x00Train": "NightTrain", "Caf\xe9": "Caf\uFFFD", "é ok": "é ok",
		"\x00": ""} {
		if got := clean(in); got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
	}
	// What beam tv status said, as it came, reaches the bus cleaned
	st := parseTVStatus("tv: Den\xff\x00TV\napp: com.example.b\xe4d\x00\n", 0)
	v := decide(nil, st, "lg", "Playing", false)
	for _, f := range metadataFields(v) {
		var words []string
		switch value := f.value.(type) {
		case string:
			words = []string{value}
		case []string:
			words = value
		}
		for _, w := range words {
			if !utf8.ValidString(w) || strings.Contains(w, "\x00") {
				t.Errorf("%s: %q", f.key, w)
			}
		}
	}
}

func TestSeekTo(t *testing.T) {
	for _, c := range []struct{ pos, offset, want int64 }{
		{60_000_000, 30_000_000, 90},
		{60_000_000, -90_000_000, 0},
		{60_000_000, -1, 59},
		{60_000_000, math.MaxInt64, math.MaxInt64 / 1_000_000}, // not wrapped round to a negative, then 0
		{60_000_000, math.MaxInt64 - 1, math.MaxInt64 / 1_000_000},
		{60_000_000, math.MinInt64, 0},
		{0, math.MinInt64, 0},
	} {
		if got := seekTo(c.pos, c.offset); got != c.want {
			t.Errorf("seekTo(%d, %d) = %d, want %d", c.pos, c.offset, got, c.want)
		}
	}
}

// Once closed (beam mpris is ending), the name is neither asked for nor given up: giving it up
// then fails ("couldn't release"), with the bus going too. Run closes it before it stops the rest.
func TestName_NothingAfterClose(t *testing.T) {
	nt := newNameTest(t)
	nt.free = true
	nt.want(true)
	nt.n.close()
	nt.want(false)
	nt.want(true)
	if nt.requests != 1 || nt.releases != 0 || len(nt.logged) > 0 {
		t.Errorf("requests %d, releases %d, logged %q", nt.requests, nt.releases, nt.logged)
	}
}
