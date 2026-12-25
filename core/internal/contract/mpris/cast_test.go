//go:build linux

package mpris

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/shared/dbus"
)

func TestCast_AServiceHomeRunsThePackagedLauncher(t *testing.T) {
	d := newDesk(t, dlnaTV)
	p := d.Script(`exec "$HOME/install/bin/cast" --help`)
	p.CloseInput()
	p.Wait().WantMatch(0, `(?s)cast — our own caster.*cast play <file\|dir\|url>.*`, "")
}

// While the caster plays, the player is the cast, whatever the TV shows: its title, its
// length and position, where it is in the queue, and the file (a file: URL).
func TestCast_ShowsWhatPlays(t *testing.T) {
	d := newDesk(t)
	d.startCaster(casting("playing"))
	started := time.Now()
	d.start()
	d.waitShown("Playing")
	// The TV's name, once it has been asked
	d.Until("the TV's name", func() bool { return d.prop(rootIface, "Identity") == simName })
	props := d.all(playerIface)
	// 1:00 when beam mpris last heard from the caster, which was after it started; counted on
	// from then, as it plays
	pos, _ := props["Position"].Value.(int64)
	if since := time.Since(started).Microseconds(); props["Position"].Sig != "x" || pos < 60_000_000 || pos > 60_000_000+since {
		t.Errorf("Position %#v, from 1:00 to %d µs past it", props["Position"], since)
	}
	delete(props, "Position")
	wantProps(t, props, map[string]prop{
		"PlaybackStatus": {"s", "Playing"}, "Rate": {"d", 1.0}, "MinimumRate": {"d", 1.0}, "MaximumRate": {"d", 1.0},
		"Metadata": {"a{sv}", map[any]any{
			"mpris:trackid": dbus.Variant{Sig: "o", Value: dbus.ObjectPath("/org/beam_tv/cast/0")},
			"xesam:title":   dbus.Variant{Sig: "s", Value: "My Movie"},
			"xesam:artist":  dbus.Variant{Sig: "as", Value: []any{simName}},
			"mpris:length":  dbus.Variant{Sig: "x", Value: int64(5400_000_000)},
			"xesam:url":     dbus.Variant{Sig: "s", Value: "file:///videos/My%20Movie.mkv"},
		}},
		"Volume":    {"d", 1.0}, // the TV's volume is offered only for its own apps
		"CanGoNext": {"b", true}, "CanGoPrevious": {"b", true}, "CanPlay": {"b", true}, "CanPause": {"b", true},
		"CanSeek": {"b", true}, "CanControl": {"b", true},
	})
}

// The position goes on while it plays, and stands while it's paused.
func TestCast_Position(t *testing.T) {
	d := newDesk(t, dlnaTV) // (a look at the TV counts from the caster's last word again)
	d.startCaster(casting("playing"))
	d.start()
	d.waitShown("Playing")
	// It moves as much as the time between the two samples: each is taken while its call is
	// on the way, so between the end of the first and the start of the second at least, and
	// the start of the first and the end of the second at most (and 50 ms either way, for
	// rounding)
	asked := time.Now()
	first := d.position()
	answered := time.Now()
	time.Sleep(1500 * time.Millisecond)
	askedAgain := time.Now()
	moved := d.position() - first
	lo, hi := askedAgain.Sub(answered)-50*time.Millisecond, time.Since(asked)+50*time.Millisecond
	if moved < lo.Microseconds() || moved > hi.Microseconds() {
		t.Errorf("it moved %d µs, in from %v to %v", moved, lo, hi)
	}
	d.setCast(casting("paused", "position", 600))
	d.waitShown("Paused")
	for range 2 {
		if pos := d.position(); pos != 600_000_000 {
			t.Errorf("paused at 10:00, Position %d", pos)
		}
		time.Sleep(time.Second)
	}
	// Never past the end
	d.setCast(casting("playing", "position", 5400))
	d.Until("the end", func() bool { return d.position() == 5400_000_000 })
	time.Sleep(time.Second)
	if pos := d.position(); pos != 5400_000_000 {
		t.Errorf("past the end: %d", pos)
	}
}

// The keys go to the caster.
func TestCast_TheKeys(t *testing.T) {
	d := newDesk(t, showing(netflix))
	d.startCaster(casting("playing"))
	d.start()
	d.waitShown("Playing")
	d.Until("the cast in the player", func() bool { return d.metadata()["xesam:title"] == "My Movie" })
	var sent []string
	for _, step := range []struct{ member, cmd string }{
		{"Pause", "pause"}, {"Play", "resume"}, {"PlayPause", "toggle"}, {"Next", "next"}, {"Previous", "prev"},
		{"Stop", "stop"},
	} {
		d.press(step.member, "")
		sent = append(sent, step.cmd)
		d.waitCastSent(sent...)
	}
	if keys := d.keys(); len(keys) > 0 {
		t.Errorf("the TV got keys %v", keys)
	}
}

// Seek moves by an offset from where it is now; SetPosition goes to a point of this video.
func TestCast_Seek(t *testing.T) {
	d := newDesk(t)
	d.startCaster(casting("paused"))
	d.start()
	d.waitShown("Paused")
	d.press("Seek", "x", int64(30_000_000))
	d.waitCastSent("seek 90")
	d.press("Seek", "x", int64(-120_000_000)) // not before the start
	d.waitCastSent("seek 90", "seek 0")
	d.press("SetPosition", "ox", dbus.ObjectPath("/org/beam_tv/cast/0"), int64(1234_500_000))
	d.waitCastSent("seek 90", "seek 0", "seek 1234")
	// Not another video's, nor past the end, nor before the start
	d.press("SetPosition", "ox", dbus.ObjectPath("/org/beam_tv/cast/1"), int64(100_000_000))
	d.press("SetPosition", "ox", dbus.ObjectPath("/org/beam_tv/cast/0"), int64(5401_000_000))
	d.press("SetPosition", "ox", dbus.ObjectPath("/org/beam_tv/cast/0"), int64(-1))
	quiet(2 * time.Second)
	d.waitCastSent("seek 90", "seek 0", "seek 1234")

	// While it plays, from the position it has reached: 1:40 when beam mpris heard it, after
	// it was said, and on from there
	said := time.Now()
	d.setCast(casting("playing", "position", 100))
	d.waitShown("Playing")
	d.press("Seek", "x", int64(10_000_000))
	since := int(time.Since(said).Seconds())
	d.Until("a seek", func() bool { return len(d.castSent()) == 4 })
	last := d.castSent()[3]
	secs, err := strconv.Atoi(strings.TrimPrefix(last, "seek "))
	if err != nil || secs < 110 || secs > 110+since {
		t.Errorf("sent %q, from seek 110 to seek %d", last, 110+since)
	}
}

// Where it can't seek or move in the queue, it says so, and a seek does nothing.
func TestCast_WhatItCantDo(t *testing.T) {
	for name, c := range map[string]struct {
		state                cast
		next, previous, seek bool
	}{
		// A video on its way can't be seeked in yet
		"preparing": {casting("preparing"), true, true, false},
		"starting":  {casting("starting"), true, true, false},
		// A stream of unknown length can't
		"no length": {casting("playing", "duration", 0), true, true, false},
		// Previous is there for the first video too, once it's past 0:10 (back to its start)
		"the first, at 0:05": {casting("playing", "position", 5), true, false, true},
		"the last":           {casting("playing", "index", 1), false, true, true},
		"alone, at 0:05":     {casting("playing", "position", 5, "queue", []any{map[string]any{"src": "/v.mkv"}}), false, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t)
			d.startCaster(c.state)
			d.start()
			d.waitShown("Playing")
			for prop, want := range map[string]bool{"CanGoNext": c.next, "CanGoPrevious": c.previous, "CanSeek": c.seek} {
				if got := d.prop(playerIface, prop); got != want {
					t.Errorf("%s %v", prop, got)
				}
			}
			if !c.seek {
				d.press("Seek", "x", int64(30_000_000))
				d.press("SetPosition", "ox", d.metadata()["mpris:trackid"], int64(30_000_000))
				quiet(2 * time.Second)
				if sent := d.castSent(); len(sent) > 0 {
					t.Errorf("sent %q", sent)
				}
			}
		})
	}
}

// A link is shown by its URL, and a video without a title by its file's name.
func TestCast_ALink(t *testing.T) {
	d := newDesk(t, dlnaTV)
	d.startCaster(casting("playing", "title", "", "src", "http://127.0.0.1:9/clips/clip.mp4"))
	d.start()
	d.waitShown("Playing")
	md := d.metadata()
	if md["xesam:title"] != "clip.mp4" || md["xesam:url"] != "http://127.0.0.1:9/clips/clip.mp4" {
		t.Errorf("metadata %#v", md)
	}
	if md["mpris:trackid"] != dbus.ObjectPath("/org/beam_tv/cast/0") {
		t.Errorf("trackid %#v", md["mpris:trackid"])
	}
}

// A file (file://, as it's written in a link) or a web link given to the player is cast, and anything else
// runs nothing; a file:// link is a path once it's decoded or it isn't cast. It goes on cast's stdin.
func TestCast_OpenUri(t *testing.T) {
	d := newDesk(t, dlnaTV)
	d.stubCast()
	d.startCaster(casting("playing"))
	d.start()
	d.waitShown("Playing")
	for _, uri := range []string{"ftp://example.com/a.mkv", "file://%2D-x", "file://relative.mkv", "-x", "x.mkv",
		"FILE:///x.mkv", "javascript:alert(1)", "", "file:///a%0A/b.mkv", "file:///a.mkv%0D"} {
		d.press("OpenUri", "s", uri)
	}
	d.press("OpenUri", "s", "file:///x%20y.mkv")
	d.press("OpenUri", "s", "https://example.com/a%20b?x=1&y=2")
	d.press("OpenUri", "s", "http://127.0.0.1:9/clip.mp4")
	want := []string{"play\t--stdin\t</x y.mkv>", "play\t--stdin\t<http://127.0.0.1:9/clip.mp4>",
		"play\t--stdin\t<https://example.com/a%20b?x=1&y=2>"}
	for end := time.Now().Add(20 * time.Second); len(d.castRuns()) < len(want); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("cast was run with %q; the log:\n%s", d.castRuns(), d.logged())
		}
	}
	quiet(time.Second)
	if got := d.castRuns(); !slices.Equal(got, want) {
		t.Errorf("cast was run with\n%q\nwant\n%q", got, want)
	}
	if sent := d.castSent(); len(sent) > 0 {
		t.Errorf("the caster's service was sent %q", sent)
	}
}

// What a video says of itself reaches the bus cleaned: a NUL, or bytes that aren't UTF-8, would
// make a message the bus refuses, and the player would answer nothing (a desktop's widget waits
// for an answer).
func TestCast_StrangeWords(t *testing.T) {
	d := newDesk(t, dlnaTV)
	d.startCaster(casting("playing", "title", "Night\x00Train"))
	d.start()
	d.waitShown("Playing")
	if md := d.metadata(); md["xesam:title"] != "NightTrain" {
		t.Errorf("title %q", md["xesam:title"])
	}
	// Bytes that aren't UTF-8, as they came in the caster's line
	d.File("cast-state.json.new", "{\"state\": \"playing\", \"title\": \"Caf\xe9 \xff\", \"src\": \"/v/a.mkv\"}", 0o600)
	must(t, os.Rename(d.caster+".new", d.caster))
	d.Until("the new title", func() bool {
		title, _ := d.metadata()["xesam:title"].(string)
		return strings.HasPrefix(title, "Caf")
	})
	if title := d.metadata()["xesam:title"].(string); !utf8.ValidString(title) || strings.Contains(title, "\x00") {
		t.Errorf("title %q", title)
	}
	d.all(playerIface) // answered
}

// Changes are signalled: what changed (PropertiesChanged), and a jump in the position (Seeked).
func TestCast_Signals(t *testing.T) {
	d := newDesk(t, dlnaTV)
	d.startCaster(casting("playing"))
	d.start()
	d.waitShown("Playing")
	sig := d.signals()
	d.setCast(casting("paused"))
	m := d.waitSignal(sig, "PropertiesChanged")
	if len(m.Body) != 3 || m.Body[0] != playerIface || m.Interface != propsIface {
		t.Fatalf("PropertiesChanged %#v", m)
	}
	changed := m.Body[1].(map[any]any)
	if changed["PlaybackStatus"] != (dbus.Variant{Sig: "s", Value: "Paused"}) {
		t.Errorf("changed %#v", changed)
	}
	if _, ok := changed["Metadata"]; ok {
		t.Errorf("Metadata is said to have changed: %#v", changed)
	}

	// A jump of more than 3 s, in the same video
	d.setCast(casting("paused", "position", 1000))
	m = d.waitSignal(sig, "Seeked")
	if m.Interface != playerIface || len(m.Body) != 1 || m.Body[0] != int64(1000_000_000) {
		t.Errorf("Seeked %#v", m)
	}
	// The next video: its metadata changes, and it isn't a seek
	d.setCast(casting("playing", "index", 1, "title", "Next", "src", "/videos/Next.mkv", "position", 0))
	m = d.waitSignal(sig, "PropertiesChanged")
	changed = m.Body[1].(map[any]any)
	md, _ := changed["Metadata"].(dbus.Variant)
	if title := md.Value.(map[any]any)["xesam:title"]; title != (dbus.Variant{Sig: "s", Value: "Next"}) {
		t.Errorf("changed %#v", changed)
	}
	quiet(time.Second)
	for {
		select {
		case m := <-sig:
			if m.Member == "Seeked" {
				t.Errorf("Seeked for the next video: %#v", m)
			}
			continue
		default:
		}
		break
	}
}

// When the cast ends, the TV's app has the player again, at once.
func TestCast_TheEndHandsBackToTheTV(t *testing.T) {
	d := newDesk(t, showing(netflix))
	d.startCaster(casting("playing"))
	d.start()
	d.Until("the cast in the player, and the TV asked", func() bool {
		return d.shown() && d.metadata()["xesam:title"] == "My Movie" && d.prop(rootIface, "Identity") == simName
	})
	d.setCast(cast{"state": "idle", "index": -1, "queue": []any{}, "title": "", "position": 0, "duration": 0, "message": ""})
	d.Within(5*time.Second, "Netflix in the player", func() bool { return d.metadata()["xesam:title"] == "Netflix" })
}

// When the cast ends with nothing on the TV to control, or the caster's service goes, so
// does the player.
func TestCast_TheEnd(t *testing.T) {
	d := newDesk(t)
	d.startCaster(casting("playing"))
	d.start()
	d.waitShown("Playing")
	d.setCast(casting("stopped"))
	d.waitGone()
	d.setCast(casting("playing"))
	d.waitShown("Playing")
	d.stopCaster()
	d.waitGone()
}

// Once the caster's service has ended, by itself say, beam mpris starts none: it follows the next one
// that somebody starts (#818).
func TestCast_TheServiceIsntStartedAgain(t *testing.T) {
	d := newDesk(t, dlnaTV)
	d.stubCast()
	d.startCaster(casting("paused"))
	d.start()
	d.waitShown("Paused")
	d.stopCaster() // its socket's file stays, as the service leaves it
	d.waitGone()
	quiet(5 * time.Second) // it has looked for one more than once
	if ran := d.castRuns(); len(ran) != 0 {
		t.Errorf("it ran cast: %q", ran)
	}
	if d.shown() {
		t.Error("the player is there with no service")
	}
	d.startCaster(casting("playing"))
	d.waitShown("Playing")
}

// A TV with no remote (DLNA, a Chromecast) shows only what's cast, and is never asked
// what it shows.
func TestCast_ATVWithNoRemote(t *testing.T) {
	d := newDesk(t, dlnaTV)
	d.Home = d.With("BEAM_LOG_DEBUG=1")
	d.startCaster(casting("idle"))
	d.start()
	quiet(2 * time.Second)
	if d.shown() {
		t.Error("the player is there with nothing cast")
	}
	d.setCast(casting("playing"))
	d.waitShown("Playing")
	if id, artist := d.prop(rootIface, "Identity"), d.metadata()["xesam:artist"]; id != "Living room TV" || len(artist.([]any)) != 1 || artist.([]any)[0] != "TV" {
		t.Errorf("Identity %q, artist %q", id, artist)
	}
	for _, line := range strings.Split(d.logged(), "\n") {
		if strings.Contains(line, " tv status: exit ") || strings.Contains(line, " beam DEBUG ") && strings.Contains(line, " status: exit ") {
			t.Errorf("beam mpris asked a casting-only TV: %s", line)
		}
	}
}

// ---------- helpers ----------

func (d *desk) position() int64 {
	d.t.Helper()
	return d.prop(playerIface, "Position").(int64)
}

func (d *desk) waitSignal(sig <-chan *dbus.Message, member string) *dbus.Message {
	d.t.Helper()
	timeout := time.After(20 * time.Second)
	for {
		select {
		case m := <-sig:
			if m.Member == member {
				return m
			}
		case <-timeout:
			d.t.Fatalf("no %s in 20 s", member)
		}
	}
}

// stopCaster ends the caster's stand-in, as if the service had crashed.
func (d *desk) stopCaster() {
	d.t.Helper()
	d.casterProc.Signal(syscall.SIGKILL)
	d.Until("the caster's stand-in to end", d.casterProc.Ended)
}
