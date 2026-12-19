package screen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/installhint"
)

// on starts the screen, or switches the one that's on.
func (s *Screen) on(ctx context.Context, args []string) error {
	if _, _, err := parse(args, s.Defaults, false); err != nil { // said at once, not in its turn
		return err
	}
	return s.locked(ctx, func(letGo func()) error {
		o, _, _ := parse(args, s.settings(), false)
		return s.start(ctx, o, letGo)
	})
}

// begin is the undo every change to a running or starting stream begins with. What's put on
// it later runs first: our Sunshine, then the monitor; then, here, the sound, the files, and
// last the user's own services, which need the ports (and the monitors) as they were.
func (s *Screen) begin(before soundState) *undoList {
	undo, noted := &undoList{}, s.users()
	undo.add(unitsLimit+soundLimit+monitorLimit, func() string {
		if len(s.stopped) > 0 {
			return ownSunshine
		}
		return ""
	}, func(ctx context.Context) {
		if s.lost { // nothing of the stream from before stays
			s.warn("the screen from before didn't start again: it's off now")
			s.tearDown(ctx) // (it has the user's services from their note)
			return
		}
		// Only now is the note as it was: killed before this, the next off starts them
		s.noteUsers(append(noted, s.startUsers(ctx, s.stopped)...))
	})
	undo.add(filesLimit, named(""), s.keepNotes(s.outFile(), s.sinkFile(), s.audioFile(), s.appFile(), s.layoutFile(),
		s.streamFile(), s.runningFile(), s.confFile()))
	undo.add(soundLimit, func() string {
		if s.moved || s.ran {
			return theSound
		}
		return ""
	}, s.keepSound(before))
	return undo
}

func (s *Screen) start(ctx context.Context, o Options, letGo func()) error {
	if o.Audio != "tv" && o.Audio != "local" {
		return failf("TV_SCREEN_AUDIO must be tv or local, not '%s'", o.Audio)
	}
	if o.Layout != "extend" && o.Layout != "mirror" {
		return failf("TV_SCREEN_LAYOUT must be extend or mirror, not '%s'", o.Layout)
	}
	if !s.Sun.Installed() {
		return failf("sunshine isn't installed. %s", installhint.SunshineHint())
	}
	s.stale = !exists(s.streamFile()) && s.waitsForMoonlight()
	before, err := s.readSound(ctx)
	if err != nil {
		return err
	}
	undo := s.begin(before)
	out, err := s.desktop(ctx, o, undo, before)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		s.tell(ctx, err)
		s.undo(ctx, "couldn't start the wireless screen", undo)
		s.reopen(ctx, letGo)
		return errSaid
	}
	// Sunshine runs: from here on, off is the way back
	if o.Layout == "mirror" { // the monitor of its own goes only now: had Sunshine not started, its windows would have moved for nothing
		through(ctx, nil, func(ctx context.Context) { s.within(ctx, monitorLimit, theMonitors, s.dropMonitor) })
	}
	through(ctx, nil, func(ctx context.Context) {
		size := s.sizeOf(ctx, out)
		if ctx.Err() != nil {
			return
		}
		if o.Layout == "mirror" {
			s.say("mirroring %s (%s) to the TV, audio: %s", out, size, o.Audio)
		} else {
			s.say("TV is an extra screen: %s (%s, scale %s) beside your display, audio: %s", out, size, o.Scale, o.Audio)
		}
	})
	s.handOver(letGo)
	return s.openMoonlight(ctx)
}

// desktop does this computer's part of on: the monitor, the sound and Sunshine.
func (s *Screen) desktop(ctx context.Context, o Options, undo *undoList, before soundState) (out string, err error) {
	if err := s.noteSink(before); err != nil {
		return "", err
	}
	if o.Layout == "mirror" {
		out, err = s.mirrored(ctx)
	} else {
		out, err = s.extend(ctx, o, undo)
	}
	if err != nil {
		return "", err
	}
	for _, f := range [][2]string{{s.audioFile(), o.Audio}, {s.layoutFile(), o.Layout}, {s.streamFile(), out}} {
		if err := note(f[0], f[1]); err != nil {
			return "", err
		}
	}
	if err := s.writeConf(out, o.Audio); err != nil {
		return "", err
	}
	if o.Audio == "local" {
		if _, err := s.soundBack(ctx, before); err != nil {
			return "", err
		}
	}
	// Starting one that's streaming again would drop the stream for nothing
	conf, _ := os.ReadFile(s.confFile())
	running, _ := os.ReadFile(s.runningFile())
	if s.connected(ctx) && bytes.Equal(logLine.ReplaceAll(conf, nil), logLine.ReplaceAll(running, nil)) {
		return out, nil
	}
	return out, s.stream(ctx, undo)
}

// stream starts Sunshine with the settings written, in place of the one that runs.
func (s *Screen) stream(ctx context.Context, undo *undoList) error {
	was, earlier := s.running(ctx), []byte(nil)
	if was {
		earlier, _ = os.ReadFile(s.runningFile())
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	undo.add(unitsLimit, func() string {
		if was && s.touched {
			return theStream
		}
		return ""
	}, func(ctx context.Context) {
		if !s.touched || !was && !s.ran {
			return
		}
		stopped := s.stopOurs(ctx)
		if !was {
			if !stopped {
				s.warn("%s", stuck)
			}
			return
		}
		if !stopped || len(earlier) == 0 || writePrivate(s.confFile(), earlier) != nil ||
			s.runOurs(ctx) != nil {
			s.lost = true
			return
		}
		if errors.Is(s.up(ctx), errDied) {
			s.stopOurs(ctx)
			s.lost = true
		}
	})
	if err := s.stopSunshine(ctx, true); err != nil {
		return err
	}
	if busy := s.busy(ctx); busy != "" {
		return failure(busy + "; close it, or try again in a minute")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.ran = true
	if err := s.runOurs(ctx); err != nil {
		return failf("couldn't start Sunshine: %v", err)
	}
	conf, err := os.ReadFile(s.confFile())
	if err != nil {
		return err
	}
	if err := os.WriteFile(s.runningFile(), conf, 0o600); err != nil {
		return err
	}
	return s.up(ctx)
}

// runOurs starts Sunshine, with a log of its own: the last one's may say that Moonlight is
// connected.
func (s *Screen) runOurs(ctx context.Context) error {
	os.Remove(s.sunLog())
	return s.Sun.Run(ctx, unit, s.confFile())
}

var sunPort = regexp.MustCompile(`(?m)^\s*port\s*=\s*(\d{1,5})\s*$`)

// port is the one Sunshine's settings name.
func (s *Screen) port() int {
	conf, _ := os.ReadFile(s.confFile())
	if all := sunPort.FindAllSubmatch(conf, -1); len(all) > 0 {
		if n, _ := strconv.Atoi(string(all[len(all)-1][1])); n > 0 {
			return n
		}
	}
	return 47989
}

// busy waits a moment for the ports Sunshine needs, and says which one isn't free. Any
// connection out may have been given one of them, and Sunshine crashes then.
func (s *Screen) busy(ctx context.Context) (why string) {
	for range 12 {
		if why = s.Sun.Busy(ctx, s.port()); why == "" || !s.pause(ctx, 250*time.Millisecond) {
			break
		}
	}
	return why
}

const errDied = failure("Sunshine stopped as soon as it started (see: journalctl --user -u tv-sunshine)")

// up waits until Sunshine listens: it tries every encoder first, and Moonlight says "Offline"
// if it's sooner. One that ends as it starts is started again by systemd a few times, which
// may help (the ports may just have been let go); errDied if it doesn't.
func (s *Screen) up(ctx context.Context) error {
	ended := false
	for range 60 {
		on := s.running(ctx)
		if on && s.Sun.Listening(ctx) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !on {
			ended = true
			if gone, _ := s.Units.Gone(ctx, unit); gone {
				return errDied
			}
		}
		if !s.pause(ctx, 250*time.Millisecond) {
			return ctx.Err()
		}
	}
	if ended {
		return errDied
	}
	s.warn("Sunshine isn't listening yet (see: journalctl --user -u tv-sunshine)")
	return nil
}

// over says whether there's no stream any more, though one was started: turned off meanwhile
// (that's no failure), or Sunshine ended and systemd has given it up. Then the desktop is
// put back here, as by off.
func (s *Screen) over(ctx context.Context) (over bool, err error) {
	if s.running(ctx) && !s.taken() {
		return false, nil
	}
	return s.endIf(ctx, "Sunshine stopped by itself", func(ctx context.Context) bool {
		gone, ok := s.Units.Gone(ctx, unit)
		return gone && ok // else it's being started again
	})
}

// endIf puts the desktop back, as by off, if what ended says is so: over's part, and that of a
// Sunshine that systemd starts again and again.
func (s *Screen) endIf(ctx context.Context, failed string, ended func(ctx context.Context) bool) (over bool, err error) {
	err = s.locked(ctx, func(func()) error { // an off may be halfway
		if s.taken() {
			over = true
			return nil
		}
		if !exists(s.streamFile()) {
			over = true
			s.endAtTheTV(ctx)
			return nil
		}
		if !ended(ctx) || ctx.Err() != nil {
			return nil
		}
		over = true
		failed += " (see: journalctl --user -u tv-sunshine)"
		s.Reason = failed
		if what := s.notes(); len(what) > 0 {
			failed += "; putting back " + listed(what)
		}
		s.warn("%s", failed)
		through(ctx, nil, func(ctx context.Context) {
			s.within(ctx, unitsLimit, "", func(ctx context.Context) { // systemd may be at starting it again
				if !s.stopOurs(ctx) {
					s.warn("%s", stuck)
				}
			})
		})
		through(ctx, nil, s.tearDown)
		s.endAtTheTV(ctx)
		return errSaid
	})
	if ctx.Err() != nil { // then it isn't known, unless it was settled before
		err = ctx.Err()
	}
	return over, err
}

// endAtTheTV is tvOff where another command waits its turn: the one after an off would have
// its own Moonlight closed.
func (s *Screen) endAtTheTV(ctx context.Context) {
	if (!s.closed && !s.opened) || s.putBack(ctx, s.before, s.tvOff) {
		os.Remove(s.appFile())
	}
	s.closed, s.opened = false, false // that's seen to
}

// notes are what there's to put back, by the notes there are.
func (s *Screen) notes() (what []string) {
	for _, f := range [][2]string{{s.sinkFile(), theSound}, {s.outFile(), theMonitors}, {s.usersFile(), ownSunshine}} {
		if exists(f[0]) {
			what = append(what, f[1])
		}
	}
	return what
}

// writePrivate writes a file that only the user may read: the user's own settings are in it.
func writePrivate(path string, text []byte) error {
	// First: an earlier Beam's could be read by anyone
	if err := os.Chmod(path, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.WriteFile(path, text, 0o600)
}

// reopen sees to Moonlight when the stream from before is on again (or still), if it was closed
// for the new one: one that Beam had opened (it noted what the TV showed before) is opened
// again, but not after a signal, when the user wants the terminal back.
func (s *Screen) reopen(ctx context.Context, letGo func()) {
	if !s.closed {
		return
	}
	if s.lost { // all is off: the TV too goes back to what it showed
		app := noted(s.appFile())
		if s.putBack(ctx, app, func(ctx context.Context) error { return s.goBack(ctx, app) }) {
			os.Remove(s.appFile())
		}
		return
	}
	if ctx.Err() != nil || !exists(s.appFile()) {
		s.warn("the screen from before is on again, but Moonlight was closed on the TV: beam screen on opens it")
		if app := noted(s.appFile()); app != "" {
			s.putBack(ctx, app, func(ctx context.Context) error { return s.goBack(ctx, app) })
		}
		return
	}
	s.warn("the screen from before is on again; opening Moonlight on the TV again")
	s.handOver(letGo)
	s.openMoonlight(ctx)
}

// stuck is what's said of a Sunshine of ours that doesn't stop.
const stuck = "tv-sunshine.service didn't stop (see: systemctl --user status tv-sunshine)"

// ownSettings are the lines of the user's sunshine.conf that beam screen has its own of.
var ownSettings = regexp.MustCompile(`^\s*(capture|output_name|sunshine_name|stream_audio|file_apps|log_path)\s*=`)

// writeConf writes Sunshine's settings for this stream: the user's own, with beam screen's.
func (s *Screen) writeConf(out, audio string) error {
	if err := os.MkdirAll(s.sunDir(), 0o755); err != nil {
		return err
	}
	apps := s.confFile()[:len(s.confFile())-len(".conf")] + "-apps.json"
	// One app with no image, so its id is known beforehand and Moonlight can be told to open it
	if err := os.WriteFile(apps, []byte(`{"env": {}, "apps": [{"name": "`+streamApp+`"}]}`+"\n"), 0o644); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# Generated by tv-screen; persistent settings in sunshine.conf are preserved.\n")
	if mine, _ := os.ReadFile(s.sunDir() + "/sunshine.conf"); len(mine) > 0 {
		for _, line := range strings.Split(strings.TrimSuffix(string(mine), "\n"), "\n") {
			if !ownSettings.MatchString(line) {
				b.WriteString(line + "\n")
			}
		}
	}
	host, _ := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	sound := "enabled"
	if audio == "local" {
		sound = "disabled"
	}
	fmt.Fprintf(&b, "sunshine_name = %s\nlog_path = %s\ncapture = wlr\noutput_name = %s\nstream_audio = %s\nfile_apps = %s\n",
		host, s.sunLog(), out, sound, apps) // (log_path: connected reads it there)
	return writePrivate(s.confFile(), []byte(b.String()))
}

// stopSunshine stops ours and, with users, the user's own, noting which of those ran.
func (s *Screen) stopSunshine(ctx context.Context, users bool) error {
	// It takes some 10 s to stop while Moonlight is connected; closing that first, none. (After
	// a signal the TV, which may take longer to answer, is let be.)
	if s.TV != nil && !late(ctx) && !s.backgroundCloseHandled && s.connected(ctx) {
		fg := s.onScreen(ctx, offPatience)
		closed := s.closed || fg == "" || fg == s.TV.App()
		canClose := true
		_, configured := s.backgroundClose()
		if closed && !configured && exists(s.appFile()) && ctx.Err() == nil {
			if err := note(s.closedFile(), "yes"); err != nil {
				if users { // a switch cannot safely close Moonlight before its note
					return err
				}
				canClose = false // off must still stop Sunshine, without closing the TV's app
			}
		}
		if canClose {
			if err, safe := s.closeMoonlight(ctx, configured && closed); !safe {
				if users {
					return err
				}
				s.warn("couldn't close Moonlight: %v (beam screen off tries again)", err)
			} else {
				s.closed = closed
			}
		}
	}
	if users {
		for _, u := range userUnits {
			if !s.Units.Active(ctx, u) {
				continue
			}
			if l := s.users(); !slices.Contains(l, u) {
				if err := s.noteUsers(append(l, u)); err != nil {
					return err
				}
			}
			s.stopped = append(s.stopped, u)
			s.Units.Stop(ctx, u)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.touched = true
	if !s.stopOurs(ctx) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return failure(stuck)
	}
	return nil
}

// stopOurs stops our Sunshine, and says whether it's gone: systemd can't run it again until
// it has cleared the last one away. All of it has one limit, and it's given up when systemd
// doesn't answer.
func (s *Screen) stopOurs(ctx context.Context) bool {
	ctx, done := context.WithTimeout(ctx, s.limited(stopLimit))
	defer done()
	for range 2 {
		s.Units.Stop(ctx, unit)
		s.Units.ResetFailed(ctx, unit)
		for range 40 {
			gone, ok := s.Units.Gone(ctx, unit)
			if gone {
				return true
			}
			if !ok {
				return false
			}
			if !s.pause(ctx, 100*time.Millisecond) {
				return false
			}
		}
	}
	return false
}

// users are the user's own services noted as stopped.
func (s *Screen) users() []string { return strings.Fields(noted(s.usersFile())) }

func (s *Screen) noteUsers(units []string) error {
	if len(units) == 0 {
		return os.RemoveAll(s.usersFile())
	}
	var l []string
	for _, u := range units {
		if !slices.Contains(l, u) {
			l = append(l, u)
		}
	}
	return note(s.usersFile(), strings.Join(l, "\n"))
}

// startUsers starts them again, and returns those that wouldn't.
func (s *Screen) startUsers(ctx context.Context, units []string) (failed []string) {
	for _, u := range units {
		if err := s.Units.Start(ctx, u); err != nil {
			if ctx.Err() == nil {
				s.warn("couldn't start %s again", u)
			}
			failed = append(failed, u)
		}
	}
	return failed
}

// off puts everything back. Once begun it's finished, signal or not: the TV, which may take
// a while to answer, is let be then.
func (s *Screen) off(ctx context.Context) error {
	if s.leaveMoonlight(ctx) {
		s.clearCompletedBackgroundClose()
		os.Remove(s.appFile())
		os.Remove(s.closedFile())
	}
	cut := sync.OnceFunc(func() {
		if what := s.notes(); len(what) > 0 {
			s.warn("turning the wireless screen off first; putting back %s", listed(what))
		}
	})
	var err error
	through(ctx, cut, func(ctx context.Context) {
		limit := 2*offPatience + stopLimit // the TV's part first
		if late(ctx) {
			limit = unitsLimit
		}
		if !s.within(ctx, limit, "", func(ctx context.Context) { err = s.stopSunshine(ctx, false) }) {
			err = failure(stuck)
		}
	})
	if err != nil { // the rest is done all the same
		s.tell(context.WithoutCancel(ctx), err)
		s.Reason = ""
	}
	through(ctx, cut, s.tearDown)
	s.say("wireless screen off")
	return nil
}

// tearDown undoes all that's noted, after our Sunshine stopped.
func (s *Screen) tearDown(ctx context.Context) {
	for _, f := range []string{s.runningFile(), s.layoutFile(), s.streamFile()} {
		os.Remove(f)
	}
	did := true
	var routeErr error
	back := s.within(ctx, soundLimit, theSound, func(ctx context.Context) {
		did, routeErr = s.restoreSound(ctx)
	})
	if ctx.Err() != nil {
		return
	}
	if back && !did {
		if routeErr != nil {
			s.warn("couldn't put back the sound: %v (beam screen off tries again)", routeErr)
		} else if exists(s.sinkFile()) {
			s.notBack(theSound)
		}
		back = false
	}
	if back {
		os.Remove(s.sinkFile())
	}
	os.Remove(s.audioFile())
	s.within(ctx, monitorLimit, theMonitors, s.dropMonitor)
	if len(s.users()) == 0 {
		return
	}
	var failed []string
	s.within(ctx, unitsLimit, ownSunshine, func(ctx context.Context) { failed = s.startUsers(ctx, s.users()) })
	if ctx.Err() == nil {
		s.noteUsers(failed)
	}
}
