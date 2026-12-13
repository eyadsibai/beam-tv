package screen

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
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
func (s *Screen) begin(ctx context.Context) *undoList {
	undo := &undoList{}
	undo.add(func(ctx context.Context) {
		if s.lost { // the stream from before didn't come back: nothing of it stays
			s.noteUsers(append(s.users(), s.stopped...))
			s.tearDown(ctx)
			return
		}
		if failed := s.startUsers(ctx, s.stopped); len(failed) > 0 {
			s.noteUsers(append(s.users(), failed...)) // for the next off
		}
	})
	undo.add(keepFiles(s.outFile(), s.sinkFile(), s.audioFile(), s.appFile(), s.layoutFile(), s.streamFile(),
		s.usersFile(), s.runningFile(), s.confFile()))
	undo.add(s.keepSound(ctx))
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
		return failure("sunshine isn't installed")
	}
	undo := s.begin(ctx)
	out, err := s.desktop(ctx, o, undo)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		s.tell(ctx, err)
		s.warn("couldn't start the wireless screen; undoing")
		undo.run(ctx)
		return errSaid
	}
	// Sunshine runs: from here on, off is the way back
	if o.Layout == "mirror" { // the monitor of its own goes only now: had Sunshine not started, its windows would have moved for nothing
		through(ctx, s.dropMonitor)
	}
	through(ctx, func(ctx context.Context) {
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
	letGo()
	return s.openMoonlight(ctx)
}

// desktop does this computer's part of on: the monitor, the sound and Sunshine.
func (s *Screen) desktop(ctx context.Context, o Options, undo *undoList) (out string, err error) {
	if err := s.noteSink(ctx); err != nil {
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
		s.soundBack(ctx)
	}
	// Starting one that's streaming again would drop the stream for nothing
	conf, _ := os.ReadFile(s.confFile())
	running, _ := os.ReadFile(s.runningFile())
	if s.connected(ctx) && bytes.Equal(conf, running) {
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
	undo.add(func(ctx context.Context) {
		if !s.touched || !was && !s.ran {
			return
		}
		stopped := s.stopOurs(ctx)
		if !was {
			return
		}
		if !stopped || len(earlier) == 0 || os.WriteFile(s.confFile(), earlier, 0o644) != nil ||
			s.Sun.Run(ctx, unit, s.confFile()) != nil {
			s.lost = true
			return
		}
		if s.closed {
			s.warn("the screen from before is on again, but Moonlight was closed on the TV: beam screen on opens it")
		}
	})
	if err := s.stopSunshine(ctx, true); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.ran = true
	if err := s.Sun.Run(ctx, unit, s.confFile()); err != nil {
		return failf("couldn't start Sunshine: %v", err)
	}
	conf, err := os.ReadFile(s.confFile())
	if err != nil {
		return err
	}
	return os.WriteFile(s.runningFile(), conf, 0o600)
}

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
	return os.WriteFile(s.confFile(), []byte(b.String()), 0o644)
}

// stopSunshine stops ours and, with users, the user's own, noting which of those ran.
func (s *Screen) stopSunshine(ctx context.Context, users bool) error {
	// It takes some 10 s to stop while Moonlight is connected; closing that first, none
	if s.TV != nil && s.connected(ctx) {
		fg := s.onScreen(ctx, offPatience)
		s.closed = s.closed || fg == "" || fg == s.TV.App()
		tv(ctx, offPatience, s.TV.Close)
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
		return failure("tv-sunshine.service didn't stop (see: systemctl --user status tv-sunshine)")
	}
	return nil
}

// stopOurs stops our Sunshine, and says whether it's gone: systemd can't run it again until
// it has cleared the last one away.
func (s *Screen) stopOurs(ctx context.Context) bool {
	for range 2 {
		s.Units.Stop(ctx, unit)
		s.Units.ResetFailed(ctx, unit)
		for range 40 {
			if s.Units.Gone(ctx, unit) {
				return true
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
	s.leaveMoonlight(ctx)
	os.Remove(s.appFile())
	var err error
	through(ctx, func(ctx context.Context) { err = s.stopSunshine(ctx, false) })
	if err != nil { // the rest is done all the same
		s.tell(context.WithoutCancel(ctx), err)
		s.Reason = ""
	}
	through(ctx, s.tearDown)
	s.say("wireless screen off")
	return nil
}

// tearDown undoes all that's noted, after our Sunshine stopped.
func (s *Screen) tearDown(ctx context.Context) {
	for _, f := range []string{s.runningFile(), s.layoutFile(), s.streamFile()} {
		os.Remove(f)
	}
	s.soundBack(ctx)
	s.dropSinks(ctx)
	if ctx.Err() != nil {
		return
	}
	os.Remove(s.sinkFile())
	os.Remove(s.audioFile())
	s.dropMonitor(ctx)
	if failed := s.startUsers(ctx, s.users()); ctx.Err() == nil {
		s.noteUsers(failed)
	}
}
