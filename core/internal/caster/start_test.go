package caster

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

func TestStartLogKeepsUnknownTransportStateOutOfBeamLog(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("BEAM_LOG_DEBUG", "1")

	const private = "PRIVATE_TRANSPORT_STATE"
	var watch clockWatch
	logger := serviceLog{w: io.Discard}
	watch.note(looked{state: "LG_TRANSITIONING"}, logger.line)
	watch.note(looked{state: private}, logger.line)
	log, err := os.ReadFile(rimokonlog.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "starting: the TV says LG_TRANSITIONING") {
		t.Errorf("the known LG state is missing from the debug log: %s", log)
	}
	if strings.Contains(string(log), private) {
		t.Error("the unknown device state reached the Rimokon log")
	}
	if !strings.Contains(string(log), "starting: the TV says an unrecognized playback state") {
		t.Error("the debug log omitted the unrecognized playback state")
	}
}

// What an LG did in the trial (and in the probe after it), with a YouTube 4K60 link converted
// for it: STOPPED while the conversion got ready, one look with no answer, TRANSITIONING for
// about 28 s, then LG_TRANSITIONING; never PLAYING, and its clock at 0:00 throughout, while it
// played the film and kept fetching the stream. That is how a TV that plays it is known.

// streaming makes the table's conversions an ffmpeg that sends a little all the time, as a
// real one does while its TV reads; or, with enough set, that much and then nothing more.
func streaming(k *table, enough int) {
	body := `while :; do printf '%01024d' 0; sleep 0.01; done`
	if enough > 0 {
		body = `head -c ` + strconv.Itoa(enough) + ` /dev/zero; exec sleep 600`
	}
	script(k.t, filepath.Join(k.dir, "bin"), "ffmpeg", body)
	k.finder.stands = func(context.Context, string) []string { return []string{"192.0.2.1", "127.0.0.1"} }
}

// pulling is the TV fetching its stream, as one that plays it does: it reads all it's sent. It
// counts what it has read.
func pulling(t *testing.T, url string) *atomic.Int64 {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	read := new(atomic.Int64)
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := resp.Body.Read(buf)
			read.Add(int64(n))
			if err != nil {
				return
			}
		}
	}()
	return read
}

// more waits until the TV has read more of the stream, so that each of the tests' seconds has
// some of it.
func more(t *testing.T, read *atomic.Int64) {
	t.Helper()
	was := read.Load()
	for end := time.Now().Add(5 * time.Second); read.Load() == was; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the stream doesn't flow")
		}
	}
}

// second is one of the tests' seconds, in which the TV reads some more.
func (k *table) second(read *atomic.Int64) {
	k.t.Helper()
	more(k.t, read)
	k.after(time.Second)
}

func TestTheTrialsLG(t *testing.T) {
	k := newTable(t)
	streaming(k, 0)
	tv := k.tvs["192.0.2.1"]
	k.do("play", on("192.0.2.1"), k.film("old.mp4"))
	k.settle()
	k.is("starting", "Starting on the TV…")
	if k.on.mode != "stream" {
		t.Fatal("it's", k.on.mode)
	}
	tv.say = looked{state: "?"} // one look with no answer
	k.after(time.Second)
	tv.say = looked{state: "TRANSITIONING"}
	read := pulling(t, tv.last.url)
	for s := 0; k.state == "starting"; s++ {
		if s > 20 {
			t.Fatal("it's still starting")
		}
		k.second(read)
	}
	k.is("playing", "")
	for s := 0; s < 50; s++ {
		if s == 27 {
			tv.say = looked{state: "LG_TRANSITIONING"}
		}
		k.second(read)
	}
	k.is("playing", "")
	k.told(tv, "load")
	// Where it is is the stream's own clock: from when the TV began fetching it
	if k.pos.at < 60 || k.pos.at > 70 {
		t.Error("it's at", k.pos.at)
	}
}

// A pause, a resume, a jump and a stop all work with a TV that never says PLAYING, and the
// clock stops while it's paused.
func TestATVThatNeverSaysPlaying(t *testing.T) {
	k := newTable(t)
	streaming(k, 0)
	tv := k.tvs["192.0.2.1"]
	k.do("play", on("192.0.2.1"), k.film("old.mp4"))
	k.settle()
	tv.say = looked{state: "TRANSITIONING"}
	read := pulling(t, tv.last.url)
	for k.state == "starting" {
		k.second(read)
	}
	for range 5 {
		k.second(read)
	}
	k.do("pause", nil)
	k.is("paused", "")
	at := k.pos.at
	tv.say.state = "PAUSED_PLAYBACK"
	for range 10 {
		k.after(time.Second)
	}
	if k.pos.at != at {
		t.Error("paused, it went from", at, "to", k.pos.at)
	}
	k.do("resume", nil)
	tv.say.state = "LG_TRANSITIONING"
	for range 3 {
		k.second(read)
	}
	if k.state != "playing" || k.pos.at < at+2 || k.pos.at > at+4 {
		t.Error(k.state, "at", k.pos.at, "from", at)
	}
	k.do("seek", nil, "300")
	k.is("starting", "Jumping…")
	if k.pos.at != 300 || !strings.Contains(tv.last.url, "?t=300&") {
		t.Fatal(k.pos.at, tv.last.url)
	}
	read = pulling(t, tv.last.url)
	for k.state == "starting" {
		k.second(read)
	}
	if k.pos.at < 300+15 || k.pos.at > 300+20 {
		t.Error("after the jump it's at", k.pos.at)
	}
	k.told(tv, "load", "pause", "play", "load")
	k.do("stop", nil)
	k.told(tv, "stop")
	k.is("stopped", "")
}

// A TV that fetches the start of the stream and then nothing more isn't playing it: after the
// start's time it's an error, which says it fetched it (it isn't the firewall).
func TestATVThatStopsFetching(t *testing.T) {
	k := newTable(t)
	streaming(k, 256*1024)
	tv := k.tvs["192.0.2.1"]
	k.do("play", on("192.0.2.1"), k.film("old.mp4"))
	k.settle()
	tv.say = looked{state: "TRANSITIONING"}
	read := pulling(t, tv.last.url)
	for read.Load() < 256*1024 {
		time.Sleep(5 * time.Millisecond)
	}
	for range 60 {
		k.after(time.Second)
	}
	k.is("starting", "Starting on the TV…")
	k.after(time.Second)
	k.is("error", "The TV fetched the start of the video but didn't play it")
	k.told(tv, "load", "stop")
}

// One that never fetches a thing is the firewall's, as it was.
func TestATVThatNeverFetches(t *testing.T) {
	k := newTable(t)
	streaming(k, 0)
	tv := k.tvs["192.0.2.1"]
	k.do("play", on("192.0.2.1"), k.film("old.mp4"))
	k.settle()
	tv.say = looked{state: "TRANSITIONING"}
	for range 61 {
		k.after(time.Second)
	}
	k.is("error", "The TV didn't start playing. If it never fetched the video, run: rimokon firewall")
	k.told(tv, "load", "stop")
}

// This computer's firewall plays no part in a video the TV fetches from elsewhere: in its YouTube app
// from the internet, or from a media library.
func TestATVThatNeverPlaysWhatItFetchesElsewhere(t *testing.T) {
	was := oembed
	oembed = "http://127.0.0.1:9/?"
	defer func() { oembed = was }()
	for _, c := range []struct {
		name, src, mode string
		to              *py.Object
	}{{"in its YouTube app", "https://youtu.be/dQw4w9WgXcQ", "app", cast(on("192.0.2.1"))},
		{"from the library", LibraryPrefix + "films/1", "direct", on("192.0.2.1")}} {
		t.Run(c.name, func(t *testing.T) {
			k := newTable(t)
			k.prep.visit = nowhere
			lib := homeLibrary{LibraryVideo{Title: "Film", MIME: "video/mp4", Info: &Info{Format: "mov,mp4,m4a,3gp,3g2,mj2", Duration: 600, Streams: []Stream{{Type: "video", Codec: "h264", PixFmt: "yuv420p", Width: 1280, Height: 720, FPS: 24}, {Type: "audio", Codec: "aac"}}},
				TVURL: "http://192.0.2.9/video", Media: Media{URL: "http://192.0.2.9/video"}}}
			k.library, k.prep.library = lib, lib
			tv := k.tvs["192.0.2.1"]
			k.do("play", c.to, c.src)
			k.settle()
			if k.on.mode != c.mode || strings.Contains(tv.last.url, "/file/") {
				t.Fatalf("it's %s: %+v", k.on.mode, tv.last)
			}
			tv.say = looked{state: "TRANSITIONING"}
			k.after(startWait + time.Second)
			k.is("error", "The TV didn't start playing")
		})
	}
}

// A TV that says it's stopped isn't playing, however its stream flows.
func TestAStoppedTVWhoseStreamFlows(t *testing.T) {
	k := newTable(t)
	streaming(k, 0)
	tv := k.tvs["192.0.2.1"]
	k.do("play", on("192.0.2.1"), k.film("old.mp4"))
	k.settle()
	tv.say = looked{state: "NO_MEDIA_PRESENT"}
	read := pulling(t, tv.last.url)
	for range 20 {
		k.second(read)
	}
	k.is("starting", "Starting on the TV…")
}

func TestLoadingPositionTracksTVClockAfterStartup(t *testing.T) {
	for name, stuck := range map[string]bool{"started by TV clock": false, "started by stream flow": true} {
		t.Run(name, func(t *testing.T) {
			now := time.Unix(1_800_000_000, 0)
			clock := func() time.Time { return now }
			screen := &stage{say: looked{state: "LG_TRANSITIONING"}, at: 76, length: 600}
			watch := clockWatch{from: 2, have: true}
			p := &queuePlayer{tv: tv{screen: screen}, state: "playing", on: queueOn{offset: 30}, pos: queuePosition{at: 32, ticked: now},
				now: clock, saves: queueSaves{last: now}, heard: heard{clock: watch, stuck: stuck}}
			m := &member{tv: tv{screen: screen}, state: "playing", on: memberOn{offset: 30}, pos: memberPosition{at: 32, seen: now},
				g: &broadcast{now: clock}, heard: heard{clock: watch, stuck: stuck}}

			now = now.Add(time.Second)
			p.Poll()
			m.look()
			if p.pos.at != 106 || p.heard.stuck || p.state != "playing" {
				t.Errorf("queue skipped the loading TV clock: position=%g local=%v state=%s", p.pos.at, p.heard.stuck, p.state)
			}
			if m.pos.at != 106 || m.heard.stuck || m.state != "playing" {
				t.Errorf("broadcast skipped the loading TV clock: position=%g local=%v state=%s", m.pos.at, m.heard.stuck, m.state)
			}
		})
	}
}

type delayedStartStage struct {
	*stage
	statusDelay, positionDelay func()
}

func (s delayedStartStage) look() looked {
	s.statusDelay()
	return s.stage.look()
}

func (s delayedStartStage) place() (float64, bool, float64) {
	s.positionDelay()
	return s.stage.place()
}

const flowFixtureIP = "192.0.2.1"

func sustainedFetch(now time.Time) *Fetch {
	return &Fetch{Bytes: 1024 * 1024, First: now.Add(-flowFor), Last: now}
}

func TestStreamStartupMeasuresFlowAfterTVQueries(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, tc := range []struct {
		name          string
		statusDelay   time.Duration
		positionDelay time.Duration
		plays         bool
	}{
		{name: "expired during status", statusDelay: flowGap + time.Second},
		{name: "expired during position", positionDelay: flowGap + time.Second},
		{name: "still fresh", statusDelay: time.Second, positionDelay: time.Second, plays: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			atLastRead := time.Unix(1_800_000_000, 0)
			now := atLastRead
			screen := delayedStartStage{
				stage:         &stage{say: looked{state: "LG_TRANSITIONING"}},
				statusDelay:   func() { now = now.Add(tc.statusDelay) },
				positionDelay: func() { now = now.Add(tc.positionDelay) },
			}
			server := &Server{}
			sent := &Sent{fetches: map[string]*Fetch{flowFixtureIP: sustainedFetch(atLastRead)}}
			server.Send(sent)
			p := &queuePlayer{tv: tv{screen: screen}, state: "starting", on: queueOn{mode: "stream"}, server: server,
				attempt: &attempt{sent: sent, cancel: func() {}}, now: func() time.Time { return now },
				heard: heard{deadline: atLastRead.Add(10 * time.Second)}, log: func(string, string) {}}

			p.Poll()
			if !tc.plays {
				if p.state != "starting" || p.heard.stuck {
					t.Fatalf("expired stream run started playback: state=%s local=%v", p.state, p.heard.stuck)
				}
				now = p.heard.deadline.Add(time.Second)
				p.Poll()
				if p.state != "error" || p.message != "The TV fetched the start of the video but didn't play it" {
					t.Errorf("startup timeout: state=%s message=%q", p.state, p.message)
				}
				return
			}
			want := (flowFor + tc.statusDelay + tc.positionDelay).Seconds()
			if p.state != "playing" || !p.heard.stuck || p.pos.at != want || p.pos.ticked != now {
				t.Errorf("fresh run: state=%s local=%v position=%g (want %g) tick=%s (want %s)",
					p.state, p.heard.stuck, p.pos.at, want, p.pos.ticked, now)
			}
		})
	}
}

func TestStalledStreamKeepsTheQueueCheckpoint(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	now := time.Unix(1_800_000_000, 0)
	server := &Server{}
	sent := &Sent{fetches: map[string]*Fetch{flowFixtureIP: sustainedFetch(now)}}
	server.Send(sent)
	screen := &stage{say: looked{state: "LG_TRANSITIONING"}}
	src := LibraryPrefix + "example:1"
	positions := &Positions{Path: filepath.Join(dir, "positions.json")}
	p := &queuePlayer{tv: tv{screen: screen}, state: "starting", on: queueOn{mode: "stream", offset: 100, length: 200}, server: server,
		attempt: &attempt{sent: sent, cancel: func() {}}, now: func() time.Time { return now },
		items: []item{{Src: src}}, positions: positions}
	p.Poll()
	p.savePosition()
	if got := positions.Saved(src); got != 115 {
		t.Fatalf("fresh flow checkpoint = %d, want 115", got)
	}

	now = now.Add(2 * time.Second)
	p.Poll()
	if p.pos.at != 117 {
		t.Errorf("brief buffering reset the estimate: %g, want 117", p.pos.at)
	}
	now = now.Add(28 * time.Second)
	p.Poll()
	if p.state != "playing" {
		t.Errorf("a buffered stream stopped on fetch silence: %s", p.state)
	}
	if got := positions.Saved(src); got != 117 {
		t.Errorf("stalled flow replaced the queue checkpoint: %d, want 117", got)
	}

	now = now.Add(30 * time.Second)
	sent.fetches[flowFixtureIP] = sustainedFetch(now)
	p.Poll()
	p.savePosition()
	if got := positions.Saved(src); p.pos.at != 133 || got != 133 {
		t.Errorf("resumed queue carried over time without flow: position=%g checkpoint=%d, want 133", p.pos.at, got)
	}

	now = now.Add(time.Minute)
	screen.say.state = "STOPPED"
	for range looksIdle {
		p.Poll()
	}
	if got := positions.Saved(src); p.state != "stopped" || got != 133 {
		t.Errorf("stopped with an expired estimate: state=%s checkpoint=%d, want stopped at 133", p.state, got)
	}
}

func TestStalledBroadcastCannotLeadOrReplaceTheCheckpoint(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	sent := &Sent{File: "movie.mp4", fetches: map[string]*Fetch{flowFixtureIP: sustainedFetch(now)}}
	positions := &Positions{Path: filepath.Join(t.TempDir(), "positions.json")}
	src := LibraryPrefix + "example:2"
	g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), server: &Server{},
		formats: map[bool]*format{false: {sent: sent, video: &prepared{length: 200, file: sent.File}}},
		length:  200, item: item{Src: src}, positions: positions, seen: true, changed: func() {},
		kept: func(err error) {
			if err != nil {
				t.Fatal(err)
			}
		}, log: func(string, string) {}}
	screen := &stage{say: looked{state: "LG_TRANSITIONING"}}
	m := &member{g: g, name: "loading", tv: tv{screen: screen}, state: "starting", on: memberOn{mode: "stream", offset: 100, length: 200}, device: memberDevice{ips: []string{flowFixtureIP}}}
	g.members = []*member{m}
	m.look()
	g.savePosition()
	if got := positions.Saved(src); got != 115 || g.leader() != m {
		t.Fatalf("fresh flow did not lead from its checkpoint: %d, want 115", got)
	}

	now = now.Add(30 * time.Second)
	m.look()
	g.savePosition()
	if got := positions.Saved(src); got != 115 {
		t.Errorf("stalled flow replaced the broadcast checkpoint: %d, want 115", got)
	}
	if lead := g.leader(); lead != nil {
		t.Errorf("broadcast still follows stalled receiver %s", lead.name)
	}

	join := &member{g: g, name: "late", tv: tv{screen: &stage{}}}
	if err := join.load(true); err != nil || join.asked.pending != 0 {
		t.Errorf("late receiver used the stalled estimate: position=%g error=%v", join.asked.pending, err)
	}

	now = now.Add(30 * time.Second)
	sent.fetches[flowFixtureIP] = sustainedFetch(now)
	m.look()
	if lead := g.leader(); lead != m {
		t.Error("new sustained flow did not restore the receiver as leader")
	}
	g.savePosition()
	if got := positions.Saved(src); g.where(m) != 133 || got != 133 {
		t.Errorf("resumed leader carried over time without flow: position=%g checkpoint=%d, want 133", g.where(m), got)
	}
	if err := join.load(true); err != nil || join.asked.pending != 133 {
		t.Errorf("late receiver didn't use the resumed leader: position=%g error=%v", join.asked.pending, err)
	}

	now = now.Add(flowGap + time.Second)
	healthy := &member{g: g, name: "healthy", state: "playing", on: memberOn{mode: "direct"}, pos: memberPosition{at: 42, seen: now}}
	g.members = append(g.members, healthy)
	if err := g.resync(); err != nil || g.from != 42 {
		t.Errorf("resync didn't use the healthy receiver: position=%g error=%v", g.from, err)
	}
}

func TestSharedConversionFailureBeatsEstimatedEnd(t *testing.T) {
	for name, estimated := range map[string]bool{"estimated clock": true, "TV clock": false} {
		t.Run(name, func(t *testing.T) {
			now := time.Unix(1_800_000_000, 0)
			shared := &sharing{}
			sent := &Sent{Shared: shared, fetches: map[string]*Fetch{flowFixtureIP: sustainedFetch(now)}}
			g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), server: &Server{},
				formats: map[bool]*format{false: {sent: sent}}, changed: func() {}, log: func(string, string) {}}
			screen := &stage{say: looked{state: "PLAYING"}, at: 15}
			m := &member{g: g, tv: tv{screen: screen}, state: "starting", on: memberOn{mode: "stream", offset: 120, length: 150}, device: memberDevice{ips: []string{flowFixtureIP}}}
			if estimated {
				screen.say.state, screen.at = "LG_TRANSITIONING", 0
			}
			m.look()
			m.look()
			if m.state != "playing" || m.pos.at != 135 || m.heard.stuck != estimated {
				t.Fatalf("before failure: state=%s position=%g local=%v", m.state, m.pos.at, m.heard.stuck)
			}

			shared.done, shared.failed = true, true
			screen.say.state = "STOPPED"
			for range looksIdle {
				m.look()
			}
			if estimated {
				if m.state != "error" || m.message != "The conversion stopped partway through" {
					t.Errorf("estimated near-end position masked conversion failure: state=%s message=%q", m.state, m.message)
				}
			} else if m.state != "finished" {
				t.Errorf("verified near-end playback ended as %s", m.state)
			}
		})
	}
}

func TestResumingAllowsBriefBufferingWithoutFreshFlow(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	now := time.Unix(1_800_000_000, 0)
	clock := func() time.Time { return now }
	expired := flowClock{until: now.Add(-time.Second)}
	screen := &stage{say: looked{state: "LG_TRANSITIONING"}}
	p := &queuePlayer{tv: tv{screen: screen}, state: "paused", pos: queuePosition{at: 65, ticked: now, flow: expired}, now: clock,
		saves: queueSaves{last: now}, heard: heard{stuck: true}}
	g := &broadcast{now: clock, changed: func() {}}
	m := &member{g: g, tv: tv{screen: screen}, state: "paused", pos: memberPosition{at: 65, seen: now, flow: expired}, heard: heard{stuck: true}, asked: memberAsked{owes: true}}
	g.members = []*member{m}
	if err := p.Do("resume", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.catchUp(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []float64{67, 68} {
		now = now.Add(2 * time.Second)
		p.Poll()
		m.look()
		if p.pos.at != want || g.where(m) != want {
			t.Errorf("buffered resume positions: queue=%g broadcast=%g, want %g", p.pos.at, g.where(m), want)
		}
		if p.positionTrusted() || g.leader() != nil {
			t.Error("resuming made a position usable without any fresh stream evidence")
		}
	}
}

// In a broadcast, each TV is known to play by what it fetches itself. One that fetches nothing
// is the firewall's.
func TestABroadcastToATVThatNeverSaysPlaying(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna")
	streaming(w.table, 0)
	w.finder.stands = func(_ context.Context, host string) []string {
		if host == "192.0.2.1" {
			return []string{host, "127.0.0.1"} // what the tests fetch from
		}
		return []string{host}
	}
	w.tvs["a"].stays, w.tvs["b"].stays = true, true
	w.do("play", to, w.film("old.mp4"))
	w.states("a starting", "b starting")
	w.put(func() { w.tvs["a"].say.state, w.tvs["b"].say.state = "TRANSITIONING", "TRANSITIONING" })
	read := pulling(t, w.last("a").url)
	for s := 0; text(w.row("a").Get("state")) != "playing"; s++ {
		if s > 20 {
			t.Fatal("a is", text(w.row("a").Get("state")))
		}
		more(t, read)
		w.pass(time.Second)
		w.until("a look", func() bool { return true })
		time.Sleep(20 * time.Millisecond) // for each TV to have looked
	}
	if s := text(w.row("b").Get("state")); s != "starting" {
		t.Error("b is", s)
	}
	w.put(func() { w.tvs["a"].say.state = "LG_TRANSITIONING" })
	for range 50 {
		more(t, read)
		w.pass(time.Second)
	}
	w.states("a playing", "b error")
	if m := text(w.row("b").Get("message")); m != "The TV didn't start playing. If it never fetched the video, run: rimokon firewall" {
		t.Error(m)
	}
	if at := w.place("a"); at < 60 || at > 70 {
		t.Error("a is at", at)
	}
}
