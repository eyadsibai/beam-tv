package screen

import (
	"context"
	"os"
	"strings"
)

func ours(sink string) bool { return strings.HasPrefix(sink, sunPrefix) }

// sink is the first one that's Sunshine's, or the first that isn't; "" when there's none.
func (s *Screen) sink(ctx context.Context, sunshines bool) string {
	for _, k := range s.Sound.Sinks(ctx) {
		if ours(k.Name) == sunshines {
			return k.Name
		}
	}
	return ""
}

func (s *Screen) hasSink(ctx context.Context, name string) bool {
	for _, k := range s.Sound.Sinks(ctx) {
		if k.Name == name {
			return true
		}
	}
	return false
}

// noteSink notes where the sound goes now, before Sunshine makes a sink of its own the
// default, so that off never leaves it on one that's gone.
func (s *Screen) noteSink(ctx context.Context) error {
	if !s.Sound.Up(ctx) {
		return nil
	}
	cur := s.Sound.DefaultSink(ctx)
	if cur == "" || ours(cur) {
		if exists(s.sinkFile()) {
			return nil
		}
		cur = s.sink(ctx, false)
	}
	if cur == "" { // no output at all: nothing to go back to
		return nil
	}
	return note(s.sinkFile(), cur)
}

// moveTo makes a sink the default, and moves what's playing to it.
func (s *Screen) moveTo(ctx context.Context, sink string) error {
	s.moved = true
	if err := s.Sound.SetDefault(ctx, sink); err != nil {
		return failure("couldn't set the default sound sink (pactl)")
	}
	for _, p := range s.Sound.Streams(ctx) {
		if err := s.Sound.Move(ctx, p.ID, sink); err != nil {
			return failure("couldn't move the sound stream (pactl)")
		}
	}
	return ctx.Err()
}

// soundBack gives the sound back to this computer: to the sink noted, or the first there is.
// It is false when the sound server does not answer, and returns an error when a move fails.
func (s *Screen) soundBack(ctx context.Context) (bool, error) {
	if !s.Sound.Up(ctx) {
		return false, nil
	}
	to := noted(s.sinkFile())
	if to == "" || !s.hasSink(ctx, to) {
		to = s.sink(ctx, false)
	}
	if to != "" {
		err := s.moveTo(ctx, to)
		return err == nil, err
	}
	return true, nil
}

// dropSinks removes the sinks Sunshine left.
func (s *Screen) dropSinks(ctx context.Context) {
	for _, m := range s.Sound.NullSinks(ctx) {
		if ours(m.Sink) {
			s.Sound.Unload(ctx, m.ID)
		}
	}
}

// keepSound is an undo that puts the default sink, and what plays, back where they are now.
func (s *Screen) keepSound(ctx context.Context) func(context.Context) {
	if !s.Sound.Up(ctx) {
		return func(context.Context) {}
	}
	was, streams := s.Sound.DefaultSink(ctx), map[string]string{}
	for _, p := range s.Sound.Streams(ctx) {
		streams[p.ID] = p.Sink
	}
	return func(ctx context.Context) {
		back := s.Sound.Up(ctx)
		var routeErr error
		defer func() {
			s.mute = !back || ctx.Err() != nil
			if !back && ctx.Err() == nil {
				if routeErr != nil {
					s.warn("couldn't put back the sound: pactl couldn't restore routing (beam screen off tries again)")
				} else {
					s.notBack(theSound)
				}
			}
		}()
		if !back {
			return
		}
		if ours(was) && !s.connected(ctx) { // nobody hears that one any more
			back, routeErr = s.soundBack(ctx)
			return
		}
		if was != "" && s.Sound.DefaultSink(ctx) != was && s.hasSink(ctx, was) {
			routeErr = s.Sound.SetDefault(ctx, was)
			back = routeErr == nil
		}
		for _, p := range s.Sound.Streams(ctx) {
			if sink, ok := streams[p.ID]; ok && sink != p.Sink {
				if err := s.Sound.Move(ctx, p.ID, sink); err != nil {
					routeErr = err
					back = false
				}
			}
		}
	}
}

// audioNow is where the sound goes: tv or local.
func (s *Screen) audioNow(ctx context.Context) string {
	if s.Sound.Up(ctx) && ours(s.Sound.DefaultSink(ctx)) {
		return "tv"
	}
	if exists(s.audioFile()) {
		return noted(s.audioFile())
	}
	return s.Defaults.Audio
}

// audio switches the sound between the TV and this computer; while the screen is off, for
// the next one.
func (s *Screen) audio(ctx context.Context, args []string) error {
	to := "toggle"
	if len(args) > 0 && args[0] != "" {
		to = args[0]
	}
	switch to {
	case "toggle", "tv", "local":
	case "on":
		to = "tv"
	case "off":
		to = "local"
	default:
		return failure("usage: tv-screen audio [tv|local|toggle]")
	}
	return s.locked(ctx, func(letGo func()) error {
		if to == "toggle" {
			to = "tv"
			if s.audioNow(ctx) == "tv" {
				to = "local"
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if to == "local" {
			undo := s.begin(ctx)
			if err := note(s.audioFile(), to); err != nil {
				return err
			}
			_, err := s.soundBack(ctx)
			if err == nil {
				err = ctx.Err()
			}
			if err != nil {
				s.tell(ctx, err)
				s.undo(ctx, "couldn't send the sound to local speakers", undo)
				return errSaid
			}
			s.say("audio routed to local speakers")
			return nil
		}
		return s.audioToTV(ctx, letGo)
	})
}

func (s *Screen) audioToTV(ctx context.Context, letGo func()) error {
	undo := s.begin(ctx)
	putNotesBack := s.keepNotes(s.audioFile(), s.sinkFile())
	if err := note(s.audioFile(), "tv"); err != nil {
		putNotesBack(ctx)
		return err
	}
	if err := s.noteSink(ctx); err != nil {
		putNotesBack(ctx)
		return err
	}
	sink := s.sink(ctx, true)
	if err := ctx.Err(); err != nil {
		putNotesBack(ctx)
		return err
	}
	if sink != "" {
		if err := s.moveTo(ctx, sink); err != nil {
			s.tell(ctx, err)
			s.undo(ctx, "couldn't send the sound to the TV", undo)
			return errSaid
		}
		s.say("audio routed to TV (%s)", sink)
		return nil
	}
	out := noted(s.streamFile())
	if out == "" {
		out = s.output(ctx)
	}
	conf, _ := os.ReadFile(s.confFile())
	// Sunshine reads that setting as it starts: start it again, then Moonlight
	restart := out != "" && strings.Contains("\n"+string(conf), "\nstream_audio = disabled") && s.running(ctx)
	if restart {
		err := s.writeConf(out, "tv")
		if err == nil {
			err = s.stream(ctx, undo)
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			s.tell(ctx, err)
			s.undo(ctx, "couldn't send the sound to the TV", undo)
			s.reopen(ctx, letGo)
			return errSaid
		}
	} else if err := ctx.Err(); err != nil {
		putNotesBack(ctx)
		return err
	}
	s.handOver(letGo)
	if restart {
		if err := s.openMoonlight(ctx); err != nil {
			return err
		}
	}
	on, connected := s.running(ctx), s.connected(ctx)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case !on:
		s.say("audio default set to TV for next 'tv-screen on'")
	case connected:
		s.say("audio routed to TV")
	default:
		s.say("audio set to TV (switches once Moonlight connects)")
	}
	return nil
}
