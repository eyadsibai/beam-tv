package caster

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// The player with a TV and a clock of the tests' own. What it does with a (simulated) TV over
// the network is in the contract tests.

// table is a player on a bench: its goroutine is the test's, which does what's posted (settle).
type table struct {
	*queuePlayer
	t        *testing.T
	dir      string
	posted   chan func()
	clock    time.Time
	shown    atomic.Int64      // the clock, for the server's goroutines
	tvs      map[string]*stage // by address
	model    string
	settings map[string]*tv // the TVs in them
	runs     []string       // of beam
	lines    []string
}

// stage is a TV's player. Its position and state are what a test says.
type stage struct {
	t       *table
	told    []string
	last    handed
	say     looked
	at      float64
	length  float64
	refuse  error
	off     bool
	noSeeks int
	closed  chan bool
	slow    time.Duration // how long it takes to say where it is
	unknown bool          // it doesn't say where it is
	said    toPlay        // to the last Play
}

func (s *stage) tell(what string) { s.told = append(s.told, what) }

func (s *stage) load(v handed) error {
	s.tell("load")
	if s.refuse != nil {
		return s.refuse
	}
	s.last, s.say, s.at, s.length = v, looked{state: "TRANSITIONING"}, 0, 0
	return nil
}
func (s *stage) stop()              { s.tell("stop"); s.say = looked{state: "STOPPED", why: "CANCELLED"} }
func (s *stage) stopOurs()          { s.stop() }
func (s *stage) others() bool       { return false }
func (s *stage) pause()             { s.tell("pause"); s.say.state = "PAUSED_PLAYBACK" }
func (s *stage) play(time.Duration) { s.tell("play") }
func (s *stage) played() toPlay     { return s.said }
func (s *stage) look() looked       { return s.say }
func (s *stage) place() (float64, bool, float64) {
	if s.slow > 0 && s.t != nil {
		s.t.clock = s.t.clock.Add(s.slow)
	}
	return s.at, !s.unknown, s.length
}
func (s *stage) answers(context.Context) bool { return !s.off }
func (s *stage) close()                       { s.closed <- true }
func (s *stage) seek(to float64) bool {
	s.tell(fmt.Sprint("seek ", to))
	if s.noSeeks > 0 {
		s.noSeeks--
		return false
	}
	s.at = to
	return true
}

const probed = `for path in "$@"; do :; done
case "${path##*/}" in
*broken*) echo "broken: Invalid data found" >&2; exit 1 ;;
*slow*) : >"${0%/*}/probing"; exec sleep 30 ;;
*old*) v='"codec_name":"mpeg4","width":640,"height":480' ;;
*tall*) v='"codec_name":"h264","pix_fmt":"yuv420p","width":3840,"height":2160' ;;
*) v='"codec_name":"h264","pix_fmt":"yuv420p","width":1920,"height":1080' ;;
esac
echo '{"streams":[{"index":0,"codec_type":"video",'"$v"',"avg_frame_rate":"25/1"},{"index":1,"codec_type":"audio","codec_name":"aac"}],"format":{"format_name":"mov,mp4","duration":"600"}}'`

func TestProbeFixtureUsesTheFileName(t *testing.T) {
	k := newTable(t)
	// On macOS, t.TempDir's path normally contains "folders".
	if err := os.Mkdir(filepath.Join(k.dir, "folders"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, film := range []struct{ name, codec string }{
		{"a.mp4", "h264"},
		{"old.mp4", "mpeg4"},
	} {
		path := k.film(filepath.Join("folders", film.name))
		got, err := Probe(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		if v := got.first("video"); v == nil || v.Codec != film.codec {
			t.Errorf("%s: video is %+v, want codec %s", film.name, v, film.codec)
		}
	}
}

func newTable(t *testing.T) *table {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("CAST_HWENC", "off")
	bin := filepath.Join(dir, "bin")
	os.Mkdir(bin, 0o700)
	script(t, bin, "ffprobe", probed)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	k := &table{t: t, dir: dir, posted: make(chan func(), 1000), clock: time.Unix(1_800_000_000, 0), tvs: map[string]*stage{},
		settings: map[string]*tv{"tv1": {name: "tv1", host: "192.0.2.1", via: "chromecast"}, "tv2": {name: "tv2", host: "192.0.2.2", via: "dlna"}, "tv3": {name: "tv3", host: "192.0.2.3", via: "dlna"}}}
	for _, host := range []string{"192.0.2.1", "192.0.2.2", "192.0.2.3"} {
		k.tvs[host] = &stage{t: k, closed: make(chan bool, 9)}
	}
	k.shown.Store(k.clock.UnixNano())
	k.begin()
	return k
}

// begin makes the player, as a service that starts does.
func (k *table) begin() {
	positions := &Positions{Path: filepath.Join(k.dir, "positions.json")}
	open := func(host string) (screen, error) {
		if s := k.tvs[host]; s != nil && !s.off {
			return s, nil
		}
		return nil, errors.New(host + " didn't answer")
	}
	server := &Server{now: func() time.Time { return time.Unix(0, k.shown.Load()) }}
	k.queuePlayer = newPlayer(&queuePlayer{
		post: func(_ string, do func()) { k.posted <- do }, positions: positions,
		log:    func(_, line string) { k.lines = append(k.lines, line) },
		crash:  func(what string, why any, stack []byte) { k.t.Errorf("%s crashed: %v\n%s", what, why, stack) },
		server: server,
		finder: &finder{
			dlna: func(_ context.Context, host string, _ int) (screen, error) { return open(host) },
			cast: func(_ context.Context, host string) (screen, string, error) {
				s, err := open(host)
				return s, k.model, err
			},
			beam: func(_ context.Context, name, _ string, _ time.Duration, args ...string) bool {
				k.posted <- func() { k.runs = append(k.runs, name+"|"+strings.Join(args, " ")) }
				return true
			},
			kind:  func(string) string { return "androidtv" },
			known: func(name string) bool { return k.settings[name] != nil },
			where: func(_ context.Context, name string) (tv, error) {
				if t := k.settings[cmp.Or(name, "tv3")]; t != nil {
					return *t, nil
				}
				return tv{}, noTV("")
			},
			facing: func(context.Context, string) (string, error) { return "127.0.0.1", nil },
			stands: func(_ context.Context, host string) []string { return []string{host} },
		},
		prep: &preparer{positions: positions, runtime: k.dir, encoders: &Encoders{}, kind: func(string) string { return "androidtv" }, visit: nowhere, resolve: ResolveLink,
			port: server.port},
		queueFile: filepath.Join(k.dir, "queue.json"), now: func() time.Time { return k.clock },
		nap: func(d time.Duration) { k.clock = k.clock.Add(d); k.shown.Store(k.clock.UnixNano()) },
	})
	k.pace = pace{look: 2 * time.Millisecond, command: 2 * time.Second, models: time.Second}
	k.t.Cleanup(k.queuePlayer.End)
}

func (k *table) film(name string) string {
	path := filepath.Join(k.dir, name)
	if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
		k.t.Fatal(err)
	}
	return path
}

func on(host string) *py.Object {
	return py.NewObject().Set("host", host).Set("tv", "tv"+host[len(host)-1:])
}

func (k *table) do(cmd string, opts *py.Object, args ...string) {
	k.t.Helper()
	var list []any
	for _, a := range args {
		list = append(list, a)
	}
	if err := k.Do(cmd, list, opts); err != nil {
		k.t.Fatalf("%s: %v", cmd, err)
	}
}

// refused is a jump the TV doesn't take, which the command says.
func (k *table) refused(cmd string, args ...string) {
	k.t.Helper()
	var list []any
	for _, a := range args {
		list = append(list, a)
	}
	var no refusal
	if err := k.Do(cmd, list, nil); !errors.As(err, &no) || no != "the TV didn't take the jump" {
		k.t.Errorf("%s %q: %v", cmd, args, err)
	}
}

// settle does what's posted until the video is ready, or has failed.
func (k *table) settle() {
	k.t.Helper()
	late := time.After(20 * time.Second)
	for k.state == "preparing" {
		select {
		case do := <-k.posted:
			do()
		case <-late:
			k.t.Fatal("it's still", k.message)
		}
	}
}

// after has time go by, and then one look at the TV.
func (k *table) after(d time.Duration) {
	k.clock = k.clock.Add(d)
	k.shown.Store(k.clock.UnixNano())
	k.Poll()
}

// plays starts these on a TV, and has the first playing there.
func (k *table) plays(opts *py.Object, films ...string) *stage {
	k.t.Helper()
	k.do("play", opts, films...)
	k.settle()
	tv := k.tvs[text(opts.Get("host"))]
	k.begins(tv)
	return tv
}

func (k *table) begins(tv *stage) {
	k.t.Helper()
	k.is("starting", "Starting on the TV…")
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	k.is("playing", "")
	k.after(9 * time.Second) // past the time a TV still says what it did before
	tv.told = nil
}

func (k *table) is(state, message string) {
	k.t.Helper()
	if k.state != state || k.message != message {
		k.t.Fatalf("it's %s (%s), not %s (%s)", k.state, k.message, state, message)
	}
}

func (k *table) told(tv *stage, want ...string) {
	k.t.Helper()
	if !slices.Equal(tv.told, want) {
		k.t.Errorf("the TV was told %q, not %q", tv.told, want)
	}
	tv.told = nil
}

// stopsBy: three looks in a row find it stopped.
func (k *table) stopsBy(tv *stage, why string) {
	tv.say = looked{state: "STOPPED", why: why}
	for range 3 {
		k.after(time.Second)
	}
}

func cast(o *py.Object) *py.Object { return o.Set("via", "chromecast") }

// A competitor can claim the table's candidate before the asynchronous player opens it.
func TestTablePlayerDoesNotSelectAndReleaseAPort(t *testing.T) {
	k := newTable(t)
	if k.server.Port != 0 {
		other, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(k.server.Port)))
		if err != nil {
			t.Fatal(err)
		}
		defer other.Close()
	}
	k.plays(on("192.0.2.1"), k.film("a.mp4"))
	if k.server.Port != 0 {
		t.Fatal("the table selected a port before opening its listener")
	}
}

func TestWhereItGoesOnFrom(t *testing.T) {
	k := newTable(t)
	a := k.film("a.mp4")
	tv := k.plays(on("192.0.2.1"), a)
	tv.at, tv.length = 200, 600
	k.after(time.Second)
	k.do("stop", nil)
	k.told(tv, "stop")
	k.do("resume", nil)
	k.settle()
	if k.on.resumed != 200 || k.pos.at != 200 {
		t.Error(k.on.resumed, k.pos.at)
	}
	// A DLNA TV is told to jump once it plays, and may need telling more than once
	tv.noSeeks = 2
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	k.told(tv, "load", "seek 200", "seek 200", "seek 200")
	k.do("restart", nil)
	k.settle()
	if k.on.resumed != 0 || k.positions.Has(a) {
		t.Error("it didn't start over")
	}
	// A Cast device is told where to start with the video
	k.do("stop", nil)
	k.positions.Remember(a, 300, 600)
	k.do("play", cast(on("192.0.2.2")), a)
	k.settle()
	if got := k.tvs["192.0.2.2"].last.start; got != 300 {
		t.Error("the Cast device was told to start at", got)
	}
	tv = k.tvs["192.0.2.2"]
	tv.told, tv.say = nil, looked{state: "PLAYING"}
	k.after(time.Second)
	k.told(tv)
}

// A jump before the video plays is made once it does: a TV takes none before.
func TestAJumpBeforeItPlays(t *testing.T) {
	k := newTable(t)
	a := k.film("a.mp4")
	k.positions.Remember(a, 300, 600)
	k.do("play", on("192.0.2.1"), a)
	k.settle()
	tv := k.tvs["192.0.2.1"]
	k.do("seek", nil, "100")
	k.told(tv, "load")
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	k.told(tv, "seek 100")
}

func TestAJumpInAConversionOfUnknownLength(t *testing.T) {
	k := newTable(t)
	tv := k.plays(on("192.0.2.1"), k.film("old.mp4"))
	k.on.length = 0
	was := k.attempt.sent
	k.do("seek", nil, "100")
	k.is("starting", "Jumping…")
	if k.pos.at != 100 || !strings.Contains(tv.last.url, "/video.mkv?t=100&n=") {
		t.Error(k.pos.at, tv.last.url)
	}
	if was == k.attempt.sent || k.server.find(was.token) != nil {
		t.Error("the old conversion is still there to fetch")
	}
	// What the TV says is from there on
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	tv.at = 7
	k.after(9 * time.Second)
	if k.pos.at != 107 {
		t.Error("it's at", k.pos.at)
	}
}

func TestHowAVideoEnds(t *testing.T) {
	const gone, failed = "Stopped on the TV", "The Cast device stopped playing the video"
	for _, c := range []struct {
		name           string
		cast, app      bool
		at             float64
		l              looked
		state, message string
	}{
		{"DLNA, near the end", false, false, 580, looked{state: "STOPPED"}, "idle", "Finished"},
		{"DLNA, in the middle", false, false, 300, looked{state: "STOPPED"}, "stopped", gone},
		{"DLNA, nothing there", false, false, 300, looked{state: "NO_MEDIA_PRESENT"}, "stopped", gone},
		{"Cast, the end", true, false, 300, looked{state: "STOPPED", why: "FINISHED"}, "idle", "Finished"},
		{"Cast, another's video near the end", true, false, 590, looked{state: "STOPPED", why: "INTERRUPTED"}, "stopped", gone},
		{"Cast, no reason near the end", true, false, 590, looked{state: "STOPPED"}, "stopped", gone},
		{"Cast, an error", true, false, 300, looked{state: "STOPPED", why: "ERROR"}, "error", failed},
		{"YouTube's app, no reason near the end", true, true, 590, looked{state: "STOPPED"}, "idle", "Finished"},
		{"YouTube's app, no reason in the middle", true, true, 300, looked{state: "STOPPED"}, "stopped", gone},
		{"YouTube's app, another app near the end", true, true, 590, looked{state: "STOPPED", taken: true}, "stopped", gone},
	} {
		t.Run(c.name, func(t *testing.T) {
			k := newTable(t)
			opts := on("192.0.2.1")
			if c.cast {
				cast(opts)
			}
			a := k.film("a.mp4")
			tv := k.plays(opts, a)
			if c.app {
				k.on.mode = "app"
			}
			tv.at, tv.length = c.at, 600
			k.after(time.Second)
			tv.say = c.l
			k.after(time.Second)
			k.after(time.Second)
			k.is("playing", "") // not yet: some TVs say so for a moment
			k.after(time.Second)
			k.is(c.state, c.message)
			if c.state == "idle" && k.positions.Has(a) || c.at >= 540 && k.positions.Has(a) ||
				c.state != "idle" && c.at < 540 && k.positions.Saved(a) != int(c.at) {
				t.Error("what's remembered of it:", k.positions.get(a))
			}
			if k.attempt != nil || len(k.server.doors) != 0 {
				t.Error("it can still be fetched")
			}
		})
	}
}

func TestOneLookAtAStoppedTVIsNotTheEnd(t *testing.T) {
	k := newTable(t)
	tv := k.plays(on("192.0.2.1"), k.film("a.mp4"))
	for range 3 {
		tv.say = looked{state: "STOPPED"}
		k.after(time.Second)
		k.after(time.Second)
		tv.say = looked{state: "PLAYING"}
		k.after(time.Second)
	}
	k.is("playing", "")
}

func TestAShortOneOnACastDevice(t *testing.T) {
	k := newTable(t)
	k.do("play", cast(on("192.0.2.1")), k.film("a.mp4"), k.film("b.mp4"))
	k.settle()
	tv := k.tvs["192.0.2.1"]
	tv.say = looked{state: "STOPPED", why: "FINISHED"}
	k.after(time.Second)
	k.is("starting", "Starting on the TV…") // it may still mean the one before
	k.after(8 * time.Second)
	k.is("preparing", "Getting ready…")
	if k.index != 1 {
		t.Error("it's at", k.index)
	}
}

func TestATVThatDoesntStart(t *testing.T) {
	k := newTable(t)
	k.do("play", on("192.0.2.1"), k.film("a.mp4"))
	k.settle()
	k.after(60 * time.Second)
	k.is("starting", "Starting on the TV…")
	k.after(time.Second)
	k.is("error", "The TV didn't start playing. If it never fetched the video, run: rimokon firewall")
	k.told(k.tvs["192.0.2.1"], "load", "stop")
}

// A TV playing a stream that comes slower than it plays (a 4K60 link converted) may never say
// PLAYING, only TRANSITIONING, as the LG did in the trial; its clock moving is what says it plays.
func TestATVThatPlaysButSaysTransitioning(t *testing.T) {
	k := newTable(t)
	k.do("play", on("192.0.2.1"), k.film("a.mp4"))
	k.settle()
	tv := k.tvs["192.0.2.1"]
	k.after(5 * time.Second)
	k.is("starting", "Starting on the TV…")
	for range 2 {
		tv.at++
		k.after(time.Second)
	}
	k.is("playing", "")
	if k.pos.at != 2 { // where the TV's clock was
		t.Errorf("the player at %v", k.pos.at)
	}
}

// With CAST_DEBUG=1, what a TV says while it starts is logged as it changes, to see why one
// that plays isn't taken for playing.
func TestWhatATVSaysWhileItStarts(t *testing.T) {
	k := newTable(t)
	k.server.Debug = true
	k.do("play", on("192.0.2.1"), k.film("a.mp4"))
	k.settle()
	tv := k.tvs["192.0.2.1"]
	k.after(time.Second)
	k.after(time.Second)
	tv.say.state = "LG_TRANSITIONING"
	k.after(time.Second)
	tv.at = 1
	k.after(time.Second)
	tv.say.state = "PLAYING"
	k.after(time.Second)
	var said []string
	for _, l := range k.lines {
		if strings.HasPrefix(l, "starting: ") {
			said = append(said, l)
		}
	}
	want := []string{"starting: the TV says TRANSITIONING, at 0:00", "starting: the TV says LG_TRANSITIONING, at 0:00",
		"starting: the TV says LG_TRANSITIONING, at 0:01", "starting: the TV says PLAYING"}
	if !slices.Equal(said, want) {
		t.Errorf("%q", said)
	}
}

// A clock that stands still, or comes back to 0 as a TV's does while it fetches, isn't playing.
func TestATVWhoseClockStandsStill(t *testing.T) {
	k := newTable(t)
	k.do("play", on("192.0.2.1"), k.film("a.mp4"))
	k.settle()
	tv := k.tvs["192.0.2.1"]
	tv.at = 4
	k.after(10 * time.Second)
	tv.at = 0
	k.after(10 * time.Second)
	tv.at = 1
	k.after(time.Second)
	k.is("starting", "Starting on the TV…")
}

func TestATVThatIsLost(t *testing.T) {
	k := newTable(t)
	a := k.film("a.mp4")
	tv := k.plays(on("192.0.2.1"), a)
	tv.at, tv.length = 100, 600
	k.after(time.Second)
	for range 2 { // not for answers that are missing now and then
		tv.say = looked{state: "?"}
		for range 20 {
			k.after(time.Second)
		}
		tv.say = looked{state: "PLAYING"}
		k.after(time.Second)
	}
	tv.say = looked{state: "?"}
	for range 30 {
		k.after(time.Second)
	}
	k.is("playing", "")
	k.after(time.Second)
	k.is("stopped", "Lost the TV")
	if k.positions.Saved(a) != 100 {
		t.Error(k.positions.Saved(a))
	}

	// A Cast device whose connection can't be made again is lost at once, and found again next time
	tv = k.plays(cast(on("192.0.2.2")), a)
	tv.say = looked{state: "?", gone: true}
	k.after(time.Second)
	k.is("stopped", "Lost the TV")
}

func TestTheTVsOwnRemote(t *testing.T) {
	k := newTable(t)
	tv := k.plays(on("192.0.2.1"), k.film("a.mp4"))
	tv.say.state = "PAUSED_PLAYBACK"
	k.after(time.Second)
	k.is("paused", "")
	// Resumed from here, the TV may take a while to say so
	k.do("resume", nil)
	k.after(time.Second)
	k.is("playing", "")
	tv.say.state = "PLAYING"
	k.after(5 * time.Second)
	k.do("pause", nil)
	tv.say.state = "PLAYING"
	k.after(time.Second)
	k.is("paused", "")
	k.after(5 * time.Second)
	k.is("playing", "")
}

// Above 1080p a Cast device that isn't known to play it is tried, and given 1080p when it can't.
func TestACastDeviceThatDoesntPlay4K(t *testing.T) {
	for _, refused := range []bool{true, false} {
		k := newTable(t)
		tall := k.film("tall.mp4")
		tv := k.tvs["192.0.2.1"]
		if refused {
			tv.refuse = errors.New("LOAD_FAILED")
		}
		k.do("play", cast(on("192.0.2.1")), tall)
		for k.state == "preparing" && k.message != "Converting it to 1080p for this Cast device…" {
			(<-k.posted)()
		}
		if !refused {
			if !strings.Contains(tv.last.url, "/file/") {
				t.Fatal(tv.last.url)
			}
			tv.say = looked{state: "STOPPED", why: "ERROR"}
			k.after(time.Second)
		}
		k.is("preparing", "Converting it to 1080p for this Cast device…")
		tv.refuse = nil
		k.settle()
		k.begins(tv)
		if !strings.Contains(tv.last.url, "/video.mp4?") || tv.last.mime != "video/mp4" {
			t.Error(tv.last)
		}
		// From now on, without another try
		k.do("restart", nil)
		k.settle()
		k.told(tv, "stop", "load")
		if !strings.Contains(tv.last.url, "/video.mp4?") {
			t.Error(tv.last.url)
		}
		tv.say = looked{state: "STOPPED", why: "ERROR"}
		k.after(time.Second)
		k.is("error", "The Cast device couldn't play the video")
	}
}

func TestACastDeviceThatRefuses(t *testing.T) {
	k := newTable(t)
	k.tvs["192.0.2.1"].refuse = errors.New("LOAD_FAILED at http://127.0.0.1:1/file/secret/a.mp4")
	k.do("play", cast(on("192.0.2.1")), k.film("a.mp4"))
	k.settle()
	k.is("error", "The Cast device refused the video: LOAD_FAILED at the link")
}

func TestAnotherTV(t *testing.T) {
	k := newTable(t)
	a, b := k.film("a.mp4"), k.film("b.mp4")
	one := k.plays(on("192.0.2.1"), a, b)
	one.at, one.length = 200, 600
	k.after(time.Second)
	// next from the bar is for the current TV, but the queue that's going stays where it is
	k.do("next", on("192.0.2.2"))
	k.settle()
	k.told(one, "stop", "load")
	k.begins(one)
	// play goes where it says
	two := k.plays(on("192.0.2.2"), a)
	k.told(one, "stop")
	if k.on.resumed != 200 || k.Status().Host != "192.0.2.2" || k.Status().TV != "tv2" {
		t.Error(k.on.resumed, k.Status())
	}
	<-one.closed
	if !reflect.DeepEqual(k.server.tvs, map[string]int{"192.0.2.2": 1}) {
		t.Error("these may fetch from us:", k.server.tvs)
	}
	// and so does resume, of what has stopped
	k.do("stop", nil)
	k.do("resume", on("192.0.2.1"))
	k.settle()
	k.told(one, "load")
	k.told(two, "stop")
	// The same TV, over Google Cast now
	k.do("play", cast(on("192.0.2.1")), a)
	k.settle()
	if k.Status().Via != "chromecast" || k.tvs["192.0.2.1"].last.mime != "video/mp4" {
		t.Error(k.Status())
	}
}

// A newer command wins, whatever the older one was at, and the older one's TV isn't kept.
func TestANewerCommand(t *testing.T) {
	k := newTable(t)
	k.do("play", cast(on("192.0.2.1")), k.film("slow.mp4"))
	for k.tv.screen == nil {
		(<-k.posted)()
	}
	// The older one's ffprobe is under way: one that was never started can't be left running
	probing := filepath.Join(k.dir, "bin", "probing")
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := os.Stat(probing); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("ffprobe never started")
		}
	}
	began := time.Now()
	k.do("play", on("192.0.2.2"), k.film("b.mp4"))
	k.settle()
	k.getting.Wait()
	if took := time.Since(began); took > 10*time.Second {
		t.Error("the older one's ffprobe was waited for:", took)
	}
	k.told(k.tvs["192.0.2.1"])
	k.told(k.tvs["192.0.2.2"], "load")
	<-k.tvs["192.0.2.1"].closed

	// One that's ready just after it was replaced lets go of its TV, and of its files
	k.do("play", cast(on("192.0.2.3")), k.film("a.mp4"))
	k.getting.Wait()
	k.do("stop", nil)
	for len(k.posted) > 0 {
		(<-k.posted)()
	}
	k.is("stopped", "")
	select {
	case <-k.tvs["192.0.2.3"].closed:
	case <-time.After(10 * time.Second):
		t.Error("the TV that was found wasn't let go of")
	}
	left, _ := filepath.Glob(filepath.Join(k.dir, "item*"))
	if len(left) != 0 {
		t.Error("left behind:", left)
	}
}

func TestWakingATV(t *testing.T) {
	k := newTable(t)
	tv := k.tvs["192.0.2.1"]
	tv.off = true
	k.do("play", on("192.0.2.1"), k.film("a.mp4"))
	k.settle()
	k.is("error", "192.0.2.1 didn't answer")
	want := []string{"tv1|tv on", "tv1|wait-tv 45"}
	if !slices.Equal(k.runs, want) {
		t.Error(k.runs)
	}
	// A Chromecast isn't woken: it's on while its TV is
	k.runs = nil
	k.finder.kind = func(string) string { return "chromecast" }
	k.do("play", cast(on("192.0.2.1")), k.film("a.mp4"))
	k.settle()
	k.is("error", "192.0.2.1 didn't answer")
	if len(k.runs) != 0 {
		t.Error(k.runs)
	}
}

func TestTheQueue(t *testing.T) {
	k := newTable(t)
	names := func() string {
		var s []string
		for i, it := range k.items {
			if i == k.index {
				it.Title = "[" + it.Title + "]"
			}
			s = append(s, it.Title)
		}
		return strings.Join(s, " ")
	}
	opts := on("192.0.2.1")
	k.plays(opts, k.film("a"), k.film("b"), k.film("c"), k.film("d"))
	k.do("jump", nil, "2")
	k.settle()
	for _, c := range []struct{ cmd, args, want string }{
		{"move", "2 4", "a c d [b]"}, {"move", "4 1", "[b] a c d"}, {"move", "3 1", "c [b] a d"},
		{"move", "1 3", "[b] a c d"}, {"move", "1 2", "a [b] c d"}, {"move", "1 2", "[b] a c d"}, {"move", "1 2", "a [b] c d"}, {"move", "3 4", "a [b] d c"},
		{"move", "1 9", "a [b] d c"}, {"move", "0 1", "a [b] d c"}, {"remove", "1", "[b] d c"},
		{"remove", "3", "[b] d"}, {"remove", "7", "[b] d"}, {"remove", "1", "[d]"}, {"remove", "1", ""},
	} {
		k.do(c.cmd, nil, strings.Fields(c.args)...)
		if got := names(); got != c.want {
			t.Errorf("%s %s: %q, not %q", c.cmd, c.args, got, c.want)
		}
	}
	k.is("idle", "")
	for _, c := range []struct {
		cmd  string
		args []any
		want string
	}{
		{"jump", []any{"two"}, "can't read 'two' as a video's number; cast status lists them"},
		{"jump", nil, "something is missing from that command; see: cast --help"},
		{"seek", nil, "something is missing from that command; see: cast --help"},
		{"play", nil, "there's nothing to play"},
		{"dance", nil, "unknown command 'dance'"},
	} {
		var no refusal
		if err := k.Do(c.cmd, c.args, nil); !errors.As(err, &no) || err.Error() != c.want {
			t.Error(c.cmd, err)
		}
	}
	if err := k.Do("play", []any{k.film("a")}, on("192.0.2.1").Set("start", py.Number("4"))); err == nil || err.Error() != "there's no video 5 to start with" || k.state != "idle" {
		t.Error(err, k.state)
	}
}

// What's removed while it plays is remembered: it was seen that far.
func TestRemovingTheOneThatPlays(t *testing.T) {
	k := newTable(t)
	a, b := k.film("a.mp4"), k.film("b.mp4")
	tv := k.plays(on("192.0.2.1"), a, b)
	tv.at, tv.length = 100, 600
	k.after(time.Second)
	k.do("remove", nil, "1")
	k.settle()
	k.told(tv, "stop", "load")
	if k.positions.Saved(a) != 100 || k.current().Src != b {
		t.Error(k.positions.Saved(a), k.current())
	}
}

// A service that starts has the queue of the one before.
func TestTheQueueIsKept(t *testing.T) {
	k := newTable(t)
	a := k.film("a.mp4")
	k.plays(on("192.0.2.1").Set("no_subs", true), a, k.film("b.mp4"))
	was := k.items
	was[0].Duration = 600
	k.End()
	os.Mkdir(filepath.Join(k.dir, "item123"), 0o700) // one that was killed leaves these
	k.begin()
	if !reflect.DeepEqual(k.items, was) || k.index != 0 || k.state != "idle" {
		t.Errorf("%+v, not %+v; at %d", k.items, was, k.index)
	}
	if _, err := os.Stat(filepath.Join(k.dir, "item123")); err == nil {
		t.Error("what a killed one left is still there")
	}
	for text, want := range map[string]int{
		`[]`: 0, `{"items": 4, "index": "x"}`: 0, `{"items": [7, {"kind": "file"}], "index": 4}`: 0,
		`{"items": [{"src": "library:home:1", "kind": "file"}], "index": -8}`: 1, `{"it`: 0, `{"items": [{"src": "/a"}], "index": 1e99}`: 1,
	} {
		os.WriteFile(k.queueFile, []byte(text), 0o600)
		k.begin()
		if len(k.items) != want || k.index < -1 || k.index >= max(1, len(k.items)) {
			t.Errorf("%s: %+v at %d", text, k.items, k.index)
		}
	}
	os.WriteFile(k.queueFile, []byte(`{"items": [{"src": "library:home:1", "kind": "file"}]}`), 0o600)
	k.begin()
	if k.items[0].Kind != "library" || !k.items[0].Subs {
		t.Error(k.items)
	}
}

func TestAFileItCantRead(t *testing.T) {
	k := newTable(t)
	k.do("play", on("192.0.2.1"), k.film("broken.mp4"))
	k.settle()
	k.is("error", "can't read broken.mp4: broken: Invalid data found")
	k.do("play", on("192.0.2.1"), filepath.Join(k.dir, "nothing.mp4"))
	k.settle()
	k.is("error", "file is gone: "+filepath.Join(k.dir, "nothing.mp4"))
	log, _ := os.ReadFile(filepath.Join(k.dir, "state", "rimokon", "beam.log"))
	if !strings.Contains(string(log), "error (file, 1 of 1): can't read the file") ||
		!strings.Contains(string(log), "error (file, 1 of 1): the file is gone") || strings.Contains(string(log), ".mp4") {
		t.Errorf("%s", log)
	}
}

// Where a Cast device was told to start isn't where a jump meanwhile goes, the start included.
func TestAJumpToTheStartOnACastDevice(t *testing.T) {
	k := newTable(t)
	a := k.film("a.mp4")
	k.positions.Remember(a, 300, 600)
	k.do("play", cast(on("192.0.2.1")), a)
	k.settle()
	tv := k.tvs["192.0.2.1"]
	k.do("seek", nil, "0")
	tv.say = looked{state: "PLAYING"}
	k.after(time.Second)
	k.told(tv, "load", "seek 0")
}

// A jump the TV refuses leaves the video where it was, and that's where it goes on from.
func TestARefusedJump(t *testing.T) {
	k := newTable(t)
	a := k.film("a.mp4")
	tv := k.plays(on("192.0.2.1"), a)
	tv.at, tv.length = 100, 600
	k.after(time.Second)
	tv.noSeeks = 1
	k.refused("seek", "200")
	k.do("stop", nil)
	if at := k.positions.Saved(a); at != 100 {
		t.Error("it goes on from", at)
	}
}

// Nor does it hold up what the TV says: a pause from its own remote shows at the next look (#782), with
// no 4 s of not believing it. It's the same for a jump to the start, and for a paused TV.
func TestARefusedJumpHidesNothing(t *testing.T) {
	for _, words := range [][]string{{"seek", "70"}, {"seek", "+30"}, {"prev"}} {
		for _, paused := range []bool{false, true} {
			k := newTable(t)
			tv := k.plays(on("192.0.2.1"), k.film("a.mp4"))
			tv.at, tv.length = 116, 600
			k.after(graceLoad)
			if paused {
				k.do("pause", nil)
				k.after(graceSeek + time.Second)
			}
			state, at := k.state, k.pos.at
			tv.noSeeks = 1
			k.refused(words[0], words[1:]...)
			if k.state != state || k.pos.at != at || !k.now().After(k.heard.graceEnd) {
				t.Errorf("%q, paused %t: it's %s at %v, not %s at %v; its grace ends at %v", words, paused, k.state, k.pos.at, state, at, k.heard.graceEnd)
			}
			tv.say = looked{state: "PAUSED_PLAYBACK"}
			for range 2 {
				k.after(time.Second)
			}
			k.is("paused", "")
			if got, _ := k.Status().State.Get("position").(int); got != 116 && got != 117 { // a second ahead at most, as after any pause
				t.Errorf("%q, paused %t: status says %d", words, paused, got)
			}
			tv.say = looked{state: "PLAYING"}
			k.after(time.Second)
			k.do("seek", nil, "70") // and the next one goes there
			if k.pos.at != 70 {
				t.Errorf("%q, paused %t: then it's at %v", words, paused, k.pos.at)
			}
		}
	}
}

// Got ready again for another way of playing it, a video goes on from where it was to be.
func TestAJumpIsKeptWhenItsGotReadyAgain(t *testing.T) {
	k := newTable(t)
	k.do("play", cast(on("192.0.2.1")), k.film("tall.mp4"))
	k.settle()
	k.do("seek", nil, "200")
	tv := k.tvs["192.0.2.1"]
	tv.say = looked{state: "STOPPED", why: "ERROR"}
	k.after(time.Second)
	k.settle()
	if k.on.mode != "stream" || k.pos.at != 200 || !strings.Contains(tv.last.url, "?t=200&") {
		t.Error(k.on.mode, k.pos.at, tv.last.url)
	}
}

// nowhere is a visit that reaches nothing, the tests' own (newTable): one that needs the real one, against
// its own DNS server and sites (named), sets it.
func nowhere(_ context.Context, link string) *Page { return &Page{URL: link} }

func TestYouTubeOnACastDevice(t *testing.T) {
	was := oembed
	oembed = "http://127.0.0.1:9/?"
	defer func() { oembed = was }()
	const link = "https://youtu.be/dQw4w9WgXcQ?t=70"
	k := newTable(t)
	k.prep.visit = nowhere
	looks := 0
	k.prep.resolve = func(context.Context, string, *Encoder) (*Link, error) {
		looks++
		return &Link{Title: "A song", Duration: "100"}, nil
	}
	tv := k.plays(cast(on("192.0.2.1")), link)
	if tv.last.app != "dQw4w9WgXcQ" || tv.last.url != "" || k.on.mode != "app" || k.pos.at != 70 || looks != 0 {
		t.Error(tv.last, k.on.mode, k.pos.at, looks)
	}
	k.do("restart", nil) // from the start means it
	k.settle()
	if k.pos.at != 0 || k.asked.pending != 0 || tv.last.start != 0 {
		t.Error(k.pos.at, k.asked.pending, tv.last)
	}
	// Its app doesn't take it: the link is streamed, from there
	tv.refuse = errors.New("no")
	k.do("play", cast(on("192.0.2.1")), link)
	for k.on.mode != "stream" && k.state != "error" {
		(<-k.posted)()
		if k.on.mode == "app" || k.message == "Streaming the link instead…" {
			tv.refuse = nil
		}
	}
	if looks != 1 || !strings.Contains(tv.last.url, "/stream/") || !strings.Contains(tv.last.url, "?t=70&") || k.current().Title != "A song" {
		t.Error(looks, tv.last, k.message)
	}
	// Nor is it asked to when a conversion is
	k.do("play", cast(on("192.0.2.1")).Set("transcode", true), link)
	k.settle()
	if tv.last.app != "" || looks != 2 {
		t.Error(tv.last, looks)
	}
	// A live one has no place to go on from
	k.prep.resolve = func(context.Context, string, *Encoder) (*Link, error) { return &Link{Title: "Live", Live: true}, nil }
	k.do("play", on("192.0.2.1"), link)
	k.settle()
	if k.pos.at != 0 || !tv.last.live {
		t.Error(k.pos.at, tv.last)
	}
	// nor anywhere to jump to: it starts over where the stream is now, which the TV counts from 0
	k.do("seek", nil, "100")
	if k.pos.at != 0 || k.on.offset != 0 || !strings.Contains(tv.last.url, "?t=0&") {
		t.Error(k.pos.at, k.on.offset, tv.last.url)
	}
	tv.say, tv.at = looked{state: "PLAYING"}, 7
	k.after(time.Second)
	k.after(10 * time.Second)
	if k.pos.at != 7 {
		t.Error("it's at", k.pos.at)
	}
}

// deaf is a Cast device that takes nothing, and says so with a link in it.
type deaf struct{}

func (deaf) Do(time.Duration, *py.Object) (*py.Object, error) {
	return nil, errors.New("it can't get http://192.0.2.9/secret")
}
func (deaf) Gone() bool { return false }
func (deaf) Close()     {}

func TestWhatTheLogHasOfACastDevice(t *testing.T) {
	log := ""
	c := &castScreen{s: deaf{}, log: func(level, line string) { log += level + " " + line + "\n" }}
	c.pause()
	c.look()
	c.load(handed{url: "http://192.0.2.9/secret"})
	if log != "WARN cast pause: it can't get the link\n" {
		t.Errorf("%q", log)
	}
}

func TestSubtitlesOfAFile(t *testing.T) {
	k := newTable(t)
	a := k.film("a.mp4")
	os.WriteFile(strings.TrimSuffix(a, ".mp4")+".srt", []byte("1\n00:00:01,000 --> 00:00:02,000\nhi\n"), 0o600)
	tv := k.plays(on("192.0.2.1"), a)
	if !strings.HasSuffix(tv.last.subs, "/subtitles.srt") {
		t.Error(tv.last.subs)
	}
	k.do("stop", nil)
	if !py.Truthy(k.Status().State.Get("subtitles")) {
		t.Error("it had none, it says once it's stopped")
	}
	k.plays(on("192.0.2.1").Set("no_subs", true), a)
	if tv.last.subs != "" || py.Truthy(k.Status().State.Get("subtitles")) {
		t.Error(tv.last.subs)
	}
}

// oneVideo is a library with one video.
type oneVideo struct {
	video  *LibraryVideo
	same   bool
	server string
}

func (s *oneVideo) Describe(context.Context, []string, bool) ([]Titled, error) { return nil, nil }
func (s *oneVideo) Server(string) (string, error)                              { return "one", nil }
func (s *oneVideo) SameServer(_, rec string) (bool, string, error) {
	s.server = rec
	return s.same, "films", nil
}
func (s *oneVideo) Playable(context.Context, string) (*LibraryVideo, error) {
	v := *s.video
	return &v, nil
}
func (s *oneVideo) FetchSubs(_ context.Context, _ *LibrarySubs, dir string) string {
	path := filepath.Join(dir, "subs.srt")
	os.WriteFile(path, []byte("1\n"), 0o600)
	return path
}

// faulty is a library whose subtitles bring out a fault in Beam.
type faulty struct{ oneVideo }

func (*faulty) FetchSubs(_ context.Context, _ *LibrarySubs, dir string) string {
	os.WriteFile(filepath.Join(dir, "subs.srt"), []byte("1\n"), 0o600)
	panic("a bug")
}

// A fault while a video is got ready leaves none of its files behind.
func TestAFaultWhileGettingReady(t *testing.T) {
	dir := t.TempDir()
	s := &faulty{oneVideo{same: true, video: &LibraryVideo{Title: "A film", MIME: "video/mp4", Subs: &LibrarySubs{Format: "srt"}}}}
	p := &preparer{library: s, positions: &Positions{Path: filepath.Join(dir, "positions.json")}, runtime: dir, encoders: &Encoders{},
		kind: func(string) string { return "androidtv" }}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("no fault")
			}
		}()
		p.prepareFor(context.Background(), item{Src: LibraryPrefix + "films/1", Kind: "library", Subs: true}, nil, Target{}, 0, false, func(string) {})
	}()
	if left, _ := filepath.Glob(filepath.Join(dir, "item*")); len(left) != 0 {
		t.Error("left:", left)
	}
}

func TestALibrarysVideo(t *testing.T) {
	k := newTable(t)
	s := &oneVideo{same: true, video: &LibraryVideo{Title: "A film", Duration: 600, Position: 120, MIME: "video/mp4",
		TVURL: "http://192.0.2.9/video?token=secret", Media: Media{URL: "http://192.0.2.9/video"},
		Info: &Info{Duration: 600, Streams: []Stream{}}, Subs: &LibrarySubs{Format: "srt"}}}
	k.library, k.prep.library = s, s
	src := LibraryPrefix + "films/1"
	tv := k.plays(on("192.0.2.1"), src)
	if s.server != "one" || k.current().Title != "A film" || k.pos.at != 120 || k.on.resumed != 120 || tv.last.subs == "" {
		t.Error(s.server, k.current(), k.pos.at, k.on.resumed, tv.last)
	}
	// Where it was stopped here counts for more, and from the start means it
	k.do("stop", nil)
	k.positions.Remember(src, 200, 600)
	k.plays(on("192.0.2.1"), src)
	if k.on.resumed != 200 {
		t.Error(k.on.resumed)
	}
	k.do("restart", nil)
	k.settle()
	if k.on.resumed != 0 {
		t.Error(k.on.resumed)
	}
	s.same = false
	k.do("restart", nil)
	k.settle()
	k.is("error", "the library films is another server now; find this video there again")
}

func TestStepsThroughTheQueue(t *testing.T) {
	k := newTable(t)
	a, b := k.film("a.mp4"), k.film("b.mp4")
	tv := k.plays(on("192.0.2.1"), a, b)
	tv.at, tv.length = 200, 600
	k.after(time.Second)
	k.do("jump", nil, "2")
	if k.positions.Saved(a) != 200 {
		t.Error("a jump forgot where the first was")
	}
	k.settle()
	k.begins(tv)
	tv.at, tv.length = 50, 600
	k.after(time.Second)
	k.do("prev", nil) // to its start first
	k.told(tv, "seek 0")
	if k.index != 1 {
		t.Error(k.index)
	}
	// The TV says where it was for a moment after a jump
	tv.at = 50
	k.after(time.Second)
	if k.pos.at != 0 {
		t.Error("it's back at", k.pos.at)
	}
	k.do("seek", nil, "599") // a TV asked for the very end may not answer
	k.told(tv, "seek 597")
	k.do("seek", nil, "-900")
	k.told(tv, "seek 0")
	k.do("clear", nil)
	k.told(tv, "stop")
	k.is("idle", "")
}

func TestTheEndOfAConversionInTheQueue(t *testing.T) {
	k := newTable(t)
	script(t, filepath.Join(k.dir, "bin"), "ffmpeg", "echo converted")
	k.finder.stands = func(context.Context, string) []string { return []string{"192.0.2.1", "127.0.0.1"} }
	a := k.film("old.mp4")
	tv := k.plays(on("192.0.2.1"), a)
	tv.at, tv.length = 100, 9 // what a TV says of a stream's length is what it has so far
	k.after(time.Second)
	k.after(saveEvery + time.Second)
	if k.on.length != 600 || k.positions.Saved(a) != 100 {
		t.Error(k.on.length, k.positions.Saved(a))
	}
	resp, err := http.Get(tv.last.url)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	k.stopsBy(tv, "")
	k.is("idle", "Finished")
}

func TestTheEndOfThePlayer(t *testing.T) {
	k := newTable(t)
	script(t, filepath.Join(k.dir, "bin"), "ffmpeg", "echo $$ >'"+k.dir+"/pid'; echo converted; exec sleep 60")
	k.finder.stands = func(context.Context, string) []string { return []string{"192.0.2.1", "127.0.0.1"} }
	a := k.film("old.mp4")
	tv := k.plays(on("192.0.2.1"), a)
	tv.at = 100
	k.after(time.Second)
	resp, err := http.Get(tv.last.url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	io.ReadFull(resp.Body, make([]byte, 4))
	k.End()
	k.told(tv, "stop")
	if len(tv.closed) != 1 || k.positions.Saved(a) != 100 {
		t.Error(len(tv.closed), k.positions.Saved(a))
	}
	data, _ := os.ReadFile(filepath.Join(k.dir, "pid"))
	if pid, _ := strconv.Atoi(strings.TrimSpace(string(data))); pid == 0 || syscall.Kill(pid, 0) == nil {
		t.Error("ffmpeg is still there:", pid)
	}
	if left, _ := filepath.Glob(filepath.Join(k.dir, "item*")); len(left) > 0 {
		t.Error(left)
	}
}

func TestAConnectionThatWasLost(t *testing.T) {
	k := newTable(t)
	a := k.film("a.mp4")
	one, two := k.tvs["192.0.2.1"], &stage{t: k, closed: make(chan bool, 9)}
	k.plays(on("192.0.2.1"), a)
	k.tvs["192.0.2.1"] = two
	one.off = true
	k.do("play", on("192.0.2.1"), a)
	k.settle()
	<-one.closed
	k.told(two, "load")

	// This computer's address can't be told just now: the last one serves. With none, the
	// connection isn't kept
	k.finder.facing = func(context.Context, string) (string, error) { return "", errors.New("no route") }
	k.do("restart", nil)
	k.settle()
	k.told(two, "stop", "load")
	k.do("play", on("192.0.2.3"), a)
	k.settle()
	k.is("error", "no route")
	<-k.tvs["192.0.2.3"].closed
}

// A command that was replaced wakes no TV.
func TestAReplacedCommandWakesNothing(t *testing.T) {
	k := newTable(t)
	ctx, cancel := context.WithCancel(context.Background())
	k.finder.dlna = func(context.Context, string, int) (screen, error) { cancel(); return nil, errors.New("no answer") }
	if _, err := k.finder.find(ctx, tv{host: "192.0.2.1", via: "dlna"}, func(string) {}); err != context.Canceled {
		t.Error(err)
	}
	if len(k.posted) != 0 {
		t.Error("rimokon was run")
	}
}

func TestAQueueThatCantBeKept(t *testing.T) {
	k := newTable(t)
	k.queueFile = filepath.Join(k.film("a file"), "queue.json")
	k.plays(on("192.0.2.1"), k.film("a.mp4"))
	if n := len(slices.DeleteFunc(k.lines, func(l string) bool { return !strings.HasPrefix(l, "can't keep the queue") })); n != 1 {
		t.Errorf("it's said %d times", n)
	}
}
