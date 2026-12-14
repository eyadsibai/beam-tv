package androidtv

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

func dumped(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "tests", "fixtures", "adb", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPlayingFromTheDumps(t *testing.T) {
	up := dumped(t, "uptime.txt")
	for name, want := range map[string]device.Playing{
		"12": {App: "Youtube", Package: "com.google.android.youtube.tv", Title: "Never Gonna Give You Up", Channel: "Rick Astley",
			State: "playing", Position: 75 * time.Second},
		"13": {App: "Netflix", Package: "com.netflix.ninja", Title: "Stranger Things, Chapter One: The Vanishing", Channel: "Season 1",
			State: "paused", Position: 1834 * time.Second},
	} {
		got := playingFrom(up+dumped(t, "dumpsys-media_session-"+name+".txt"), map[string]string{
			"com.netflix.ninja": "Netflix", "com.google.android.youtube.tv": "Youtube"})
		if got == nil || *got != want {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := playingFrom(up+dumped(t, "dumpsys-media_session-14.txt"), nil); got == nil || got.State == "" || got.Package == "" {
		t.Errorf("14: %+v", got)
	}
}

// session is one app's session as the dump writes it.
func session1(pkg string, active bool, state, pos, updated int, speed, desc string) string {
	return fmt.Sprintf("    My Player %s/My Player (userId=0)\n      active=%v\n      state=PlaybackState {state=%d, position=%d, "+
		"buffered position=9, speed=%s, updated=%d}\n      metadata: size=1, description=%s\n", pkg, active, state, pos, speed, updated, desc)
}

func TestPlayingFrom(t *testing.T) {
	const none = ", null, null"
	one := func(s string) *device.Playing { return playingFrom("100.5 1\n"+s, nil) }
	if p := one(session1("a.b", false, 3, 1000, 0, "1.0", "x"+none) + session1("a.c", true, 1, 1000, 0, "1.0", "x"+none)); p != nil {
		t.Errorf("inactive, and stopped: %+v", p)
	}
	// one that plays before one that's paused, whatever the order; the first of each
	both := session1("a.paused", true, 2, 0, 0, "0", "p"+none) + session1("a.one", true, 3, 0, 0, "0", "1"+none) + session1("a.two", true, 3, 0, 0, "0", "2"+none)
	if p := one(both); p == nil || p.Package != "a.one" {
		t.Errorf("playing first: %+v", p)
	}
	if p := one(session1("a.buf", true, 6, 0, 0, "0", "b"+none) + session1("a.paused", true, 2, 0, 0, "0", "p"+none)); p == nil || p.Package != "a.buf" || p.State != "buffering" {
		t.Errorf("waiting: %+v", p)
	}
	// the position moves on at its speed since it was updated, while it plays
	for _, c := range []struct {
		state, pos, updated int
		speed               string
		want                int
	}{{3, 1000, 90500, "1.0", 11}, {3, 1000, 90500, "2.0", 21}, {2, 1000, 90500, "1.0", 1}, {3, 1000, 0, "1.0", 1},
		{3, 1000, 200000, "1.0", 1}, {3, -5000, 0, "1.0", 0}} {
		if p := one(session1("a.b", true, c.state, c.pos, c.updated, c.speed, "x"+none)); p == nil || p.Position != time.Duration(c.want)*time.Second {
			t.Errorf("%+v: %+v", c, p)
		}
	}
	// titles: commas, null, and no escape sequences for a terminal
	for desc, want := range map[string][2]string{"a, b, c, d": {"a, b", "c"}, "null, null, null": {"", ""}, "only": {"only", ""}, "a, b": {"a, b", ""},
		"\x1b[31mred\x07, \u009bwho, null": {"[31mred", "who"}} {
		if p := one(session1("a.b", true, 3, 0, 0, "1.0", desc)); p == nil || p.Title != want[0] || p.Channel != want[1] {
			t.Errorf("%q: %+v", desc, p)
		}
	}
	if one(session1("nodots", true, 3, 0, 0, "1.0", "x"+none)) != nil {
		t.Error("not a package")
	}
	// what comes after the sessions isn't the last one's
	if p := one(session1("a.b", true, 3, 0, 0, "1.0", "x"+none) + "Audio playback (x)\n  active=false\n"); p == nil {
		t.Error("the dump's next part changed the session")
	}
	for line, want := range map[string]int64{"100.5 1": 100500, "": 0, "x": 0, "-1": 0, "nan": 0, "1e99": 0} {
		if parseUptime(line) != want {
			t.Errorf("uptime %q: %d", line, parseUptime(line))
		}
	}
}

func TestRecordPackage(t *testing.T) {
	for line, want := range map[string]string{"  T a.b/T (userId=0)": "a.b", "  My / Player a.b/My / Player (userId=10)  ": "a.b", " a a.b/a/a (userId=0)": "",
		"  T a.b/T (userId=x)": "", "  T a.b/T": "", "  T a.b/U (userId=0)": "", "  T 1a.b/T (userId=0)": "", "Media button session is a.b/T (userId=0)": "",
		" a.b/ (userId=0)": "", "/ (userId=0)": ""} {
		if got, ok := recordPackage(line); got != want || ok != (want != "") {
			t.Errorf("%q: %q %v", line, got, ok)
		}
	}
}

// film is what dumpsys says with the film paused at secs.
func film(secs int) adbSays {
	return adbSays{Out: "1.0 1\n" + session1("a.film", true, 2, secs*1000, 0, "0", "A Film, null, null")}
}

func TestSeek(t *testing.T) {
	a := withAdb(t, nil)
	const ff, rew = "cmd media_session dispatch fast-forward", "cmd media_session dispatch rewind"
	tv := &adbTV{"127.0.0.9", 5555, adbTimeout, ""}
	seek := func(target int, says map[string][]adbSays) (int, error) {
		a.set(says)
		return tv.seek(bg, target)
	}
	script := sh(nowPlayingScript)
	// one step to learn its size (10 s), then the steps that are left
	if at, err := seek(150, map[string][]adbSays{script: {film(100), film(110), film(150)}}); at != 150 || err != nil {
		t.Errorf("%d %v", at, err)
	}
	a.called(script, sh(ff), script, sh(ff), sh(ff), sh(ff), sh(ff), script)
	if at, err := seek(70, map[string][]adbSays{script: {film(100), film(70)}}); at != 70 || err != nil {
		t.Errorf("back: %d %v", at, err)
	}
	a.called(script, sh(rew), script)
	if at, err := seek(106, map[string][]adbSays{script: {film(100)}}); at != 100 || err != nil || len(a.calls()) != 1 {
		t.Errorf("close enough: %d %v %v", at, err, a.calls())
	}
	if at, err := seek(107, map[string][]adbSays{script: {film(100), film(107)}}); at != 107 || err != nil {
		t.Errorf("just too far: %d %v", at, err)
	}
	if at, err := seek(100000, map[string][]adbSays{script: {film(0), film(10), film(410), film(810), film(1210)}}); at != 1210 || err != nil || len(a.calls()) != 5+1+3*seekSteps {
		t.Errorf("a long way: %d %v, %d runs", at, err, len(a.calls()))
	}
	says(t, second(seek(500, map[string][]adbSays{script: {film(100)}})), device.ErrNoAnswer, "a.film doesn't jump with fast-forward and rewind, so it can't seek")
	says(t, second(seek(500, nil)), device.ErrNoAnswer, notPlaying)
	// its session goes meanwhile: where it was last
	says(t, second(seek(500, map[string][]adbSays{script: {film(100), {}}})), device.ErrNoAnswer, "a.film doesn't jump with fast-forward and rewind, so it can't seek")
	// the second that passes while it plays isn't a jump; in a paused film it is
	seekSettle = 500 * time.Millisecond
	plays := func(secs int) adbSays {
		return adbSays{Out: "1.0 1\n" + session1("a.film", true, 3, secs*1000, 0, "1.0", "A Film, null, null")}
	}
	says(t, second(seek(150, map[string][]adbSays{script: {plays(100), plays(101)}})), device.ErrNoAnswer, "a.film doesn't jump with fast-forward and rewind, so it can't seek")
	if n := len(a.calls()); n != 3 {
		t.Errorf("stepped on: %d runs", n)
	}
	if at, err := seek(150, map[string][]adbSays{script: {film(100), film(101), film(150)}}); at != 150 || err != nil {
		t.Errorf("small steps: %d %v", at, err)
	}
	seekSettle = time.Millisecond
	// Android 9 has no media_session command
	a.set(map[string][]adbSays{sh(ff): {{Out: "No shell command implementation."}}, sh(rew): {{Err: "Can't find service", Code: 20}}})
	tv.mediaKey(bg, "fast-forward")
	tv.mediaKey(bg, "rewind")
	a.called(sh(ff), sh("input keyevent KEYCODE_MEDIA_FAST_FORWARD"), sh(rew), sh("input keyevent KEYCODE_MEDIA_REWIND"))
}

func TestSeekFromTheDriver(t *testing.T) {
	a := withAdb(t, nil)
	script := sh(nowPlayingScript)
	with := func(says ...adbSays) map[string][]adbSays {
		return map[string][]adbSays{"devices": connected["devices"], script: says}
	}
	for _, c := range []struct {
		to       time.Duration
		relative bool
		says     []adbSays
		landed   time.Duration
		err      string
	}{
		{150 * time.Second, false, []adbSays{film(100), film(150)}, 150 * time.Second, ""},
		{30 * time.Second, true, []adbSays{film(100), film(100), film(130)}, 130 * time.Second, ""},
		{-300 * time.Second, true, []adbSays{film(100), film(100), film(0)}, 0, ""},
		{10 * time.Second, true, []adbSays{{}}, -1, notPlaying},
	} {
		a.set(with(c.says...))
		landed, err := adbDriver(nil).Seek(bg, c.to, c.relative)
		if landed != c.landed && !(c.landed < 0 && landed < 0) || c.err == "" && err != nil || c.err != "" && (err == nil || err.Error() != c.err) {
			t.Errorf("%v %v: %v %v", c.to, c.relative, landed, err)
		}
	}
	// it ends where the steps did, said too
	a.set(with(film(0), film(10), film(410), film(810), film(1210)))
	if landed, err := adbDriver(nil).Seek(bg, time.Hour, false); landed != 1210*time.Second || err == nil || !strings.Contains(err.Error(), "20:10") {
		t.Errorf("short: %v %v", landed, err)
	}
	a.set(with(film(100)))
	if p, err := adbDriver(nil).Playing(bg); err != nil || p == nil || p.Title != "A Film" {
		t.Errorf("playing %+v %v", p, err)
	}
	if _, err := adbDriver(map[string]string{"adb": "0"}).Playing(bg); err == nil {
		t.Error("playing without adb")
	}
}

func TestWhatIsntASessionsFirstLine(t *testing.T) {
	if pkg, ok := recordPackage("  t a.b/t (userId=0) "); pkg != "a.b" || !ok {
		t.Errorf("%q %v", pkg, ok)
	}
	for _, line := range []string{"", ")", "a line that ends so)", "t a.b/t (userId=0x", "t a.b/t (userId=x)", "t a.b:t (userId=0)", "t a.b/u (userId=0)", "a.b/ (userId=0)", "a.b/t (userId=0)"} {
		if pkg, ok := recordPackage(line); ok {
			t.Errorf("%q: %s", line, pkg)
		}
	}
}

func TestNumbersInADump(t *testing.T) {
	for s, want := range map[string]int64{"{state=2, position=1500, x": 1500, "{state=2}": 0, " position=99999999999999999999,": 0, " position=1.5,": 0, "position=-1,": -1} {
		if got := intIn(positionRe, s); got != want {
			t.Errorf("%s: %d", s, got)
		}
	}
}

// What a dump leaves out doesn't stop the rest being read.
func TestASessionWithPartsMissing(t *testing.T) {
	const head = "    t a.b/t (userId=0)\n      active=true\n"
	got := playingFrom("100.5 1\n"+head+"      state=PlaybackState {state=3, position=5000}\n      metadata: size=0\n", nil)
	if got == nil || *got != (device.Playing{App: "B", Package: "a.b", State: "playing", Position: 5 * time.Second}) {
		t.Errorf("%+v", got)
	}
	// with no uptime, or no time it was updated, the position is as it's told
	if p := playingFrom("\n"+session1("a.b", true, 3, 1000, 90000, "1.0", "x"), nil); p == nil || p.Position != time.Second {
		t.Errorf("no uptime: %+v", p)
	}
	if p := playingFrom("100.5 1\n"+session1("a.b", true, 3, 1000, 0, "1.0", "x"), nil); p == nil || p.Position != time.Second {
		t.Errorf("never updated: %+v", p)
	}
}
