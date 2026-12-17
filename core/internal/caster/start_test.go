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

	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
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
	log, err := os.ReadFile(beamlog.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "starting: the TV says LG_TRANSITIONING") {
		t.Errorf("the known LG state is missing from the debug log: %s", log)
	}
	if strings.Contains(string(log), private) {
		t.Error("the unknown device state reached the Beam log")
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
	if k.mode != "stream" {
		t.Fatal("it's", k.mode)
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
	if k.at < 60 || k.at > 70 {
		t.Error("it's at", k.at)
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
	at := k.at
	tv.say.state = "PAUSED_PLAYBACK"
	for range 10 {
		k.after(time.Second)
	}
	if k.at != at {
		t.Error("paused, it went from", at, "to", k.at)
	}
	k.do("resume", nil)
	tv.say.state = "LG_TRANSITIONING"
	for range 3 {
		k.second(read)
	}
	if k.state != "playing" || k.at < at+2 || k.at > at+4 {
		t.Error(k.state, "at", k.at, "from", at)
	}
	k.do("seek", nil, "300")
	k.is("starting", "Jumping…")
	if k.at != 300 || !strings.Contains(tv.last.url, "?t=300&") {
		t.Fatal(k.at, tv.last.url)
	}
	read = pulling(t, tv.last.url)
	for k.state == "starting" {
		k.second(read)
	}
	if k.at < 300+15 || k.at > 300+20 {
		t.Error("after the jump it's at", k.at)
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
	k.is("error", "The TV didn't start playing. If it never fetched the video, run: beam firewall")
	k.told(tv, "load", "stop")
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
	if m := text(w.row("b").Get("message")); m != "The TV didn't start playing. If it never fetched the video, run: beam firewall" {
		t.Error(m)
	}
	if at := w.place("a"); at < 60 || at > 70 {
		t.Error("a is at", at)
	}
}
