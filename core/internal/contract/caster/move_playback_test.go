//go:build linux || darwin

package caster

import (
	"fmt"
	"github.com/eyadsibai/rimokon/core/internal/contract"
	dlnasim "github.com/eyadsibai/rimokon/core/internal/sim/dlna"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMovePlaybackKeepsQueueAndTime(t *testing.T) {
	for _, conversion := range []bool{false, true} {
		t.Run(fmt.Sprintf("convert=%v", conversion), func(t *testing.T) {
			f := newFixture(t, "living", "bed")
			film := f.mediaFilm(nil, object{"srt": mediaSRT})
			next := f.video("next.mp4", nil, nil)
			args := []string{film, next}
			if conversion {
				args = append([]string{"--transcode"}, args...)
			}
			f.play(args...)
			r0 := f.cast("sub-offset", "+0.5")
			r0.Want(0, r0.Out, "")
			f.ok("seek", "101")
			f.until(object{"state": "playing"})
			from, to := f.tv, f.tvs["bed"]
			before := from.State()
			r := f.Run("rimokon", "-t", "=living", "move", "=bed")
			if r.Code != 0 || !strings.Contains(r.Out, "position difference") || !strings.Contains(r.Out, "living") || !strings.Contains(r.Out, "bed") || strings.Contains(r.Out+r.Err, film) || strings.Contains(r.Out+r.Err, before.URI) {
				t.Fatalf("move: code %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
			}
			st := f.status()
			got := to.State()
			if got.State != "PLAYING" || got.URI == before.URI || strings.Contains(got.URI, "film.mp4") || got.URI == "" || from.State().State != "STOPPED" || !slices.Contains(from.State().Actions[len(before.Actions):], "Stop") {
				t.Fatalf("source=%s destination=%s old token reused=%v", from.State().State, got.State, got.URI == before.URI)
			}
			if len(list(st["queue"])) != 2 || st["title"] != "film.mp4" || num(st["index"]) != 0 || num(st["subtitle_offset_ms"]) != 500 || st["subtitle_offset_pending"] != false || !inRange(st["position"], 100, 116) {
				t.Fatalf("queue or clock lost: %v", subset(st, "state", "title", "position", "index", "subtitle_offset_ms"))
			}
			if conversion && (!strings.Contains(got.URI, "/stream/") || !strings.Contains(got.URI, "?t=1")) {
				t.Fatal("conversion did not start at the film's second")
			}
			if !strings.Contains(r.Out, "position difference") {
				t.Fatal("missing measured difference")
			}
			if !conversion && !inRange(got.Position, 100, 116) {
				t.Fatalf("receiver plays at %d", got.Position)
			}
			if strings.Contains(f.daemonLog(), url.QueryEscape(film)) || strings.Contains(f.daemonLog(), got.URI) {
				t.Fatal("private media URL reached the log")
			}
			f.ok("next")
			f.until(object{"state": "playing", "index": 1})
			if to.State().URI == got.URI || from.State().State != "STOPPED" {
				t.Fatal("next returned to the old TV")
			}
		})
	}
}

func TestMovePlaybackRefusesUnprovenDestinations(t *testing.T) {
	for _, mode := range []string{"duplicate", "exact", "remote only", "not playing", "busy", "refused", "wrong video", "stopped", "cancelled", "killed", "settings", "new source"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, "living", "bed")
			dst := f.tvs["bed"]
			f.configure(tvConfig{"living", "dlna", f.tv.Host()}, tvConfig{"bed", "dlna", dst.Host()}, tvConfig{"also", "dlna", f.tv.Host()})
			f.play(f.three()...)
			original := f.tv.State().URI
			prior := len(f.tv.State().Actions)
			arg := "=bed"
			switch mode {
			case "duplicate":
				arg = "=also"
			case "exact":
				arg = "=be"
			case "remote only":
				f.configure(tvConfig{"living", "dlna", f.tv.Host()}, tvConfig{"bed", "roku", dst.Host()})
			case "busy":
				dst.Do("SetAVTransportURI", "<CurrentURI>someone-else</CurrentURI>")
				dst.Do("Play", "")
				dst.Do("Pause", "")
			case "refused":
				f.setTV(dst, object{"refuse": true})
			case "wrong video":
				dst.Names(func(uri string) string {
					if uri != "" {
						return "another-film"
					}
					return ""
				})
			default:
				dst.ReportTransitionBetween(0, 5000)
			}
			dstBefore := len(dst.State().Actions)
			proc := f.Program("rimokon", "-t", "=living", "move", arg)
			if slices.Contains([]string{"not playing", "stopped", "cancelled", "killed", "settings", "new source"}, mode) {
				f.Within(12*time.Second, "destination attempted", func() bool { return proc.Ended() || slices.Contains(dst.State().Actions, "Play") })
				if !slices.Contains(dst.State().Actions, "Play") {
					t.Fatalf("no load attempted: %s", proc.Err())
				}
				if f.tv.State().State != "PLAYING" || slices.Contains(f.tv.State().Actions[prior:], "Stop") {
					t.Fatal("source stopped on load acceptance")
				}
				switch mode {
				case "new source":
					f.tv.Do("SetAVTransportURI", "<CurrentURI>other-player</CurrentURI>")
					f.tv.Do("Play", "")
					dst.ReportTransitionBetween(0, 0)
					original = "other-player"
				case "stopped":
					f.tv.Do("Stop", "")
					prior = len(f.tv.State().Actions)
				case "cancelled":
					proc.Signal(syscall.SIGINT)
				case "settings":
					f.configure(tvConfig{"living", "dlna", dst.Host()}, tvConfig{"bed", "dlna", f.tv.Host()})
					dst.ReportTransitionBetween(0, 0)
				case "killed":
					f.signal(syscall.SIGKILL)
					if proc.Wait().Code == 0 {
						t.Fatal("success after daemon death")
					}
					f.setTV(dst, object{"clear": true})
					if !strings.Contains(f.cast("status", "--json").Out, "Check both TVs") {
						t.Fatal("missing warning after restart")
					}
					if slices.Contains(dst.State().Actions, "Stop") || slices.Contains(f.tv.State().Actions[prior:], "Stop") {
						t.Fatal("replayed a stop")
					}
					if _, err := os.Stat(f.Path("state/cast/move.json")); err != nil {
						t.Fatal("interrupted move lost its recovery record")
					}
					f.play(f.three()...)
					if _, e := os.Stat(f.Path("state/cast/move.json")); !os.IsNotExist(e) {
						t.Fatal("old warning survives a new cast")
					}
					return
				}
			}
			r := proc.Wait()
			if r.Code == 0 || r.Err == "" || strings.Contains(r.Err, original) {
				t.Fatalf("move %s: %d %q", mode, r.Code, r.Err)
			}
			if mode == "cancelled" || mode == "settings" || mode == "stopped" {
				f.Within(4*time.Second, "release my staged video", func() bool { return slices.Contains(dst.State().Actions[dstBefore:], "Stop") })
			}
			if mode == "remote only" && (!strings.Contains(r.Err, "video playback") || len(dst.State().Actions) != dstBefore) {
				t.Fatalf("a TV that takes no video was asked: %s, %v", r.Err, dst.State().Actions)
			}
			if mode == "busy" && !strings.Contains(r.Err, "already") {
				t.Fatalf("did not recognise another sender: %s", r.Err)
			}
			if mode == "busy" || mode == "duplicate" || mode == "exact" {
				if slices.Contains(dst.State().Actions, "Stop") || slices.Contains(dst.State().Actions[dstBefore:], "SetAVTransportURI") {
					t.Fatal("interrupted another sender")
				}
			}
			if f.tv.State().URI != original || slices.Contains(f.tv.State().Actions[prior:], "Stop") || mode != "stopped" && f.tv.State().State != "PLAYING" {
				t.Fatal("changed the source")
			}
			if mode == "wrong video" && slices.Contains(dst.State().Actions, "Stop") {
				t.Fatal("clean-up stopped a replacement")
			}
		})
	}
}

func TestMovePlaybackFromLibrary(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	f := newMediaLibrary(t)
	other, err := dlnasim.Start(dlnasim.Options{Host: contract.Loopback(t, 1900), Name: "bed"})
	must(t, err)
	t.Cleanup(func() { must(t, other.Close()) })
	f.configure(tvConfig{"living", "dlna", f.tv.Host()}, tvConfig{"bed", "dlna", other.Host()})
	f.add()
	f.play("library:jf:m1")
	f.Until("library position", func() bool { return inRange(f.status()["position"], 599, 618) })
	r := f.Run("rimokon", "-t", "=living", "move", "=bed")
	if r.Code != 0 || !strings.Contains(other.State().URI, "/stream/") || strings.Contains(other.State().URI, "token=") || strings.Contains(r.Out+r.Err, "library:jf") || f.tv.State().State != "STOPPED" || !inRange(f.status()["position"], 599, 626) {
		t.Fatalf("library transfer: %d %s", r.Code, r.Err)
	}
}

func TestMovePlaybackWithCast(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	for _, mode := range []string{"there and back", "another app", "standby", "inactive input", "paused without URL", "source replaced", "new media session"} {
		t.Run(mode, func(t *testing.T) {
			f, device := newCastFixture(t)
			other, err := dlnasim.Start(dlnasim.Options{Host: contract.Loopback(t, 1900), Name: "living"})
			must(t, err)
			t.Cleanup(func() { must(t, other.Close()) })
			f.configure(tvConfig{"living", "dlna", other.Host()}, tvConfig{"kitchen", "chromecast", device.Host()})
			f.play(f.video("mine.mp4", nil, nil))
			if mode == "another app" {
				device.Set(object{"foreign": "app"})
			}
			if mode == "paused without URL" {
				device.Set(object{"playing": object{"url": "", "state": "PAUSED"}})
			}
			if mode == "standby" || mode == "inactive input" {
				device.Set(object{strings.ReplaceAll(mode, " ", "_"): true})
			}
			// The Cast simulator reports the LOAD but doesn't fetch. Issue
			// its GET ourselves, strictly between the two simulator sockets.
			cmd := f.Program("rimokon", "-t", "=living", "move", "=kitchen")
			f.Within(8*time.Second, "load or refusal", func() bool { return cmd.Ended() || len(deviceLoads(device)) > 0 })
			if loads := deviceLoads(device); len(loads) == 1 {
				checkLoadFrom(t, device.Host(), text(obj(obj(loads[0])["media"])["contentId"]), 200)
			}
			r := cmd.Wait()
			if mode == "another app" || mode == "standby" || mode == "inactive input" || mode == "paused without URL" {
				if r.Code == 0 || other.State().State != "PLAYING" || len(deviceLoads(device)) != 0 {
					t.Fatal("interrupted another Cast app")
				}
				return
			}
			if r.Code != 0 || other.State().State != "STOPPED" || len(deviceLoads(device)) != 1 {
				t.Fatalf("to Cast: %d %s", r.Code, r.Err)
			}
			if mode == "new media session" {
				device.Set(object{"foreign": "load", "delay_foreign_announcement": true})
			} else if mode == "source replaced" {
				device.Set(object{"foreign": "app"})
			}
			r = f.Run("rimokon", "-t", "=kitchen", "move", "=living")
			if mode == "source replaced" || mode == "new media session" {
				if r.Code == 0 || other.State().State == "PLAYING" || slices.Contains(mediaMessageTypes(device), "STOP") {
					t.Fatal("stopped an unowned Cast session")
				}
				return
			}
			if r.Code != 0 || other.State().State != "PLAYING" || !slices.Contains(mediaMessageTypes(device), "STOP") {
				t.Fatalf("from Cast: %d %s", r.Code, r.Err)
			}
		})
	}
}

func TestMovePlaybackOnlyCommitsAConfirmedStop(t *testing.T) {
	f := newFixture(t, "living", "bed")
	f.play(f.three()...)
	f.tv.IgnoreStop(true)
	t.Cleanup(func() { f.tv.IgnoreStop(false) })
	r := f.Run("rimokon", "-t", "=living", "move", "=bed")
	if r.Code == 0 || !strings.Contains(r.Err, "both TVs may be playing") || !strings.Contains(r.Err, "cast stop") {
		t.Fatalf("missing stop warning: %d %q", r.Code, r.Err)
	}
	if f.tv.State().State != "PLAYING" || f.tvs["bed"].State().State != "PLAYING" {
		t.Fatal("a lost stop should leave both loads available")
	}
	if _, err := os.Stat(f.Path("state/cast/move.json")); err != nil {
		t.Fatal("lost uncertain stop record")
	}
	f.tv.IgnoreStop(false)
	f.ok("stop")
	if f.tv.State().State != "STOPPED" || f.tvs["bed"].State().State != "STOPPED" {
		t.Fatal("explicit stop didn't end both owned loads")
	}
}

func TestMovePlaybackDoesNotTrustAStaleClock(t *testing.T) {
	f := newFixture(t, "living", "bed")
	f.play(f.three()...)
	f.ok("seek", "88")
	f.until(object{"state": "playing"})
	d := f.tvs["bed"]
	d.ReportTransitionBetween(0, 5000)
	proc := f.Program("rimokon", "-t", "=living", "move", "=bed")
	f.Within(7*time.Second, "load", func() bool { return slices.Contains(d.State().Actions, "Play") })
	f.tv.Do("Seek", "<Unit>REL_TIME</Unit><Target>0:03:00</Target>")
	d.ReportTransitionBetween(0, 0)
	f.Within(7*time.Second, "one corrective seek", func() bool { return proc.Ended() || slices.Contains(d.State().Actions, "Seek") })

	if r := proc.Wait(); r.Code != 0 || !inRange(d.State().Position, 179, 195) {
		t.Fatalf("correction: %d %s", r.Code, r.Err)
	}
	if n := slicesCount(d.State().Actions, "Seek"); n != 1 {
		t.Fatalf("sent %d seeks", n)
	}
}

func TestMovePlaybackRefusesImplicitNamesAndPower(t *testing.T) {
	f := newFixture(t)
	f.play(f.three()...)
	for _, args := range [][]string{{"move", "=bed"}, {"-t", "living", "move", "=bed"}, {"-t", "=living", "move", "bed"}, {"-t", "living", "move", "=bed", "--off"}, {"-t", "=living", "move", "=bed", "--on"}} {
		r := f.Run("rimokon", args...)
		if r.Code == 0 || !strings.Contains(r.Err, "=FROM") || f.tv.State().State != "PLAYING" {
			t.Fatalf("unsafe selectors: %v %s", args, r.Err)
		}
	}
}

func TestMovePlaybackHelpDescribesBothTVs(t *testing.T) {
	f := newFixture(t)
	const syntax = "rimokon -t =FROM move =TO"
	for _, args := range [][]string{{"move", "--help"}, {"help", "move"}, {"help", "all"}, {"cast", "--help"}} {
		r := f.Run("rimokon", args...)
		if r.Code != 0 || !strings.Contains(r.Out, syntax) {
			t.Errorf("missing %s in %v (exit %d)", syntax, args, r.Code)
		}
		if args[0] == "cast" && !strings.Contains(r.Out, "move <n> <m>") {
			t.Fatal("lost queue reordering")
		}
	}
}

// The second TV is on the caster's allowlist during preparation. The
// original load's capability must still belong to the first TV alone.
func TestMovePlaybackSeparatesReceiversAndRevokesAfterCancellation(t *testing.T) {
	f := newFixture(t, "living", "bed")
	f.play(f.three()...)
	dst := f.tvs["bed"]
	dst.ReportTransitionBetween(0, 5000)
	srcURI := f.tv.State().URI
	proc := f.Program("rimokon", "-t", "=living", "move", "=bed")
	f.Within(9*time.Second, "overlap", func() bool { return proc.Ended() || slices.Contains(dst.State().Actions, "Play") })
	if proc.Ended() {
		t.Fatalf("load: %s", proc.Err())
	}
	dstURI := dst.State().URI
	checkLoadFrom(t, f.tv.Host(), dstURI, 403)
	checkLoadFrom(t, dst.Host(), srcURI, 403)
	checkLoadFrom(t, f.tv.Host(), srcURI, 200)
	proc.Signal(syscall.SIGINT)
	if r := proc.Wait(); r.Code == 0 {
		t.Fatal("success after cancellation")
	}
	f.Within(6*time.Second, "stage released", func() bool {
		_, err := os.Stat(f.Path("state/cast/move.json"))
		return os.IsNotExist(err)
	})
	checkLoadFrom(t, f.tv.Host(), srcURI, 200)
	if f.tv.State().State != "PLAYING" {
		t.Fatal("lost first load")
	}
}

func TestMovePlaybackRejectsChangedFile(t *testing.T) {
	f := newFixture(t, "living", "bed")
	file := f.video("one.mp4", nil, nil)
	f.play(file)
	must(t, os.WriteFile(file, []byte("different bytes"), 0600))
	result := f.Run("rimokon", "-t", "=living", "move", "=bed")
	if result.Code == 0 || slices.Contains(f.tvs["bed"].State().Actions, "SetAVTransportURI") || f.tv.State().State != "PLAYING" {
		t.Fatal("handed over a different version of the file")
	}
}

func TestMovePlaybackLeavesAReplacedLoadAfterAStopFailure(t *testing.T) {
	f := newFixture(t, "living", "bed")
	f.play(f.three()...)
	f.tv.IgnoreStop(true)
	r := f.Run("rimokon", "-t", "=living", "move", "=bed")
	if r.Code == 0 || !strings.Contains(r.Err, "both TVs may be playing") {
		t.Fatal("expected an uncertain stop")
	}
	f.tv.IgnoreStop(false)
	other := f.tvs["bed"]
	for _, d := range []*dlnasim.Sim{f.tv, other} {
		d.Do("SetAVTransportURI", "<CurrentURI>replacement</CurrentURI>")
		d.Do("Play", "")
	}
	f.ok("stop")
	for _, d := range []*dlnasim.Sim{f.tv, other} {
		if d.State().State != "PLAYING" || d.State().URI != "replacement" {
			t.Fatal("stopped a replacement")
		}
	}
}

// A receiver can say PLAYING with the new URI and advance a fake clock
// even when its firewall stops it reaching the staged video.
func TestMovePlaybackRequiresTheRendererToFetchItsVideo(t *testing.T) {
	f := newFixture(t, "living", "bed")
	f.play(f.three()...)
	d := f.tvs["bed"]
	d.ReportsOnly(true)
	p := f.Program("rimokon", "-t", "=living", "move", "=bed")
	f.Within(8*time.Second, "three ownership samples", func() bool {
		return p.Ended() || slicesCount(d.State().Actions, "GetMediaInfo") >= 5
	})
	if p.Ended() || f.tv.State().State != "PLAYING" {
		t.Fatal("believed the clock without a media request")
	}
	p.Signal(syscall.SIGINT)
	if r := p.Wait(); r.Code == 0 {
		t.Fatal("committed without the receiver retrieving its video")
	}
}

func slicesCount(actions []string, word string) int {
	n := 0
	for _, v := range actions {
		if v == word {
			n++
		}
	}
	return n
}

func checkLoadFrom(t *testing.T, host, link string, want int) {
	t.Helper()
	u, e := url.Parse(link)
	if e != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || !net.ParseIP(host).IsLoopback() {
		t.Fatal("expected a loopback media request")
	}

	tr := &http.Transport{DialContext: (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(host)}}).DialContext}
	defer tr.CloseIdleConnections()
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: tr, Timeout: time.Second}
	r, err := client.Get(link)
	if err != nil {
		t.Fatal("missing door")
	}
	defer r.Body.Close()
	if r.StatusCode != want {
		t.Fatalf("access got %d want %d", r.StatusCode, want)
	}
}

// A song goes to the other TV as a song, from where it is, and the rest of the queue with it.
func TestMovePlaybackCarriesASong(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	for _, tc := range []struct{ name, codec, link string }{{"song.mp3", "mp3", "/file/"}, {"song.flac", "flac", "/stream/"}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "living", "bed")
			next := f.video("next.mp3", nil, musicProbe("mp3", "mp3"))
			f.play(f.video(tc.name, nil, musicProbe(tc.codec, tc.codec)), next)
			f.ok("seek", "101")
			f.until(object{"state": "playing", "position": func(v any) bool { return num(v) >= 101 }})
			from, to := f.tv, f.tvs["bed"]
			f.Run("rimokon", "-t", "=living", "move", "=bed").WantMatch(0, `(?s).*position difference.*`, ``)
			st, got := f.status(), to.State()
			if got.State != "PLAYING" || !strings.Contains(got.URI, tc.link) || from.State().State != "STOPPED" {
				t.Fatalf("from %s to %s, %q", from.State().State, got.State, got.URI)
			}
			if st["title"] != tc.name || len(list(st["queue"])) != 2 || !inRange(st["position"], 101, 116) {
				t.Errorf("the queue or the clock is lost: %v", subset(st, "state", "title", "position"))
			}
			if m := f.metadata(); !strings.Contains(m, "object.item.audioItem") || !strings.Contains(m, "http-get:*:audio/mpeg:") || !strings.Contains(m, tc.name) {
				t.Errorf("the second TV isn't told that it's a song: %s", m)
			}
			f.ok("next")
			f.until(object{"state": "playing", "index": 1, "title": "next.mp3"})
			if to.State().State != "PLAYING" || from.State().State != "STOPPED" {
				t.Error("the next song plays on the first TV")
			}
		})
	}
}

// What history keeps of a video or a song goes on from the other TV: one entry, of the same file.
func TestMovePlaybackCarriesTheHistoryEntry(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	for _, tc := range []struct {
		name  string
		probe object
	}{{"film.mp4", nil}, {"film.avi", aviProbe()}, {"song.mp3", musicProbe("mp3", "mp3")}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "living", "bed")
			src := f.video(tc.name, nil, tc.probe)
			f.play(src)
			f.ok("seek", "101")
			f.until(object{"state": "playing", "position": func(v any) bool { return num(v) >= 101 }})
			f.Until("its place to be saved", func() bool { return num(obj(f.saved("positions.json")[src])["pos"]) >= 101 })
			was := obj(f.saved("positions.json")[src])
			f.Run("rimokon", "-t", "=living", "move", "=bed").WantMatch(0, `(?s).*position difference.*`, ``)
			f.ok("seek", "300")
			f.until(object{"state": "playing", "position": func(v any) bool { return num(v) >= 300 }})
			f.ok("stop")
			all := f.saved("positions.json")
			now := obj(all[src])
			if len(all) != 1 || !inRange(now["pos"], 300, 330) {
				t.Errorf("saved: %v", all)
			}
			for _, key := range []string{"dur", "title", "size", "mtime"} {
				if was[key] == nil || fmt.Sprint(now[key]) != fmt.Sprint(was[key]) {
					t.Errorf("%s was %v, and is %v", key, was[key], now[key])
				}
			}
			if h := f.cast("history"); strings.Count(h.Out, "\n") != 1 || !strings.Contains(h.Out, tc.name) {
				t.Errorf("history: %q", h.Out)
			}
		})
	}
}
