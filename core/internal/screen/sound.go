package screen

import (
	"context"
	"os"
	"strings"
)

func ours(sink string) bool { return strings.HasPrefix(sink, sunPrefix) }

// soundState is a complete, successful inventory read before a routing change. An
// unavailable sound server is distinct from a failed read and from an empty inventory.
type soundState struct {
	up      bool
	def     string
	sinks   []Sink
	streams []Stream
}

func (s *Screen) readSound(ctx context.Context) (state soundState, err error) {
	if state.up, err = s.Sound.Up(ctx); err != nil || !state.up {
		return state, err
	}
	if state.sinks, err = s.Sound.Sinks(ctx); err != nil {
		return state, err
	}
	if state.streams, err = s.Sound.Streams(ctx); err != nil {
		return state, err
	}
	if len(state.sinks) != 0 || len(state.streams) != 0 {
		state.def, err = s.Sound.DefaultSink(ctx)
	}
	return state, err
}

// sink is the first one that's Sunshine's, or the first that isn't; "" when there's none.
func (state soundState) sink(sunshines bool) string {
	for _, k := range state.sinks {
		if ours(k.Name) == sunshines {
			return k.Name
		}
	}
	return ""
}

func (state soundState) hasSink(name string) bool {
	for _, k := range state.sinks {
		if k.Name == name {
			return true
		}
	}
	return false
}

// noteSink notes where the sound goes now, before Sunshine makes a sink of its own the
// default, so that off never leaves it on one that's gone.
func (s *Screen) noteSink(state soundState) error {
	cur := state.def
	if cur == "" || ours(cur) {
		if exists(s.sinkFile()) {
			return nil
		}
		cur = state.sink(false)
	}
	if cur == "" { // no output at all: nothing to go back to
		return nil
	}
	return note(s.sinkFile(), cur)
}

// moveTo makes a sink the default and moves the streams from the verified snapshot.
func (s *Screen) moveTo(ctx context.Context, sink string, streams []Stream) error {
	s.moved = true
	if err := s.Sound.SetDefault(ctx, sink); err != nil {
		return failure("couldn't set the default sound sink (pactl)")
	}
	for _, p := range streams {
		if err := s.Sound.Move(ctx, p.ID, sink); err != nil {
			return failure("couldn't move the sound stream (pactl)")
		}
	}
	return ctx.Err()
}

// soundBack gives the sound back to this computer: to the sink noted, or the first there is.
func (s *Screen) soundBack(ctx context.Context, state soundState) (bool, error) {
	if !state.up {
		return false, nil
	}
	to := noted(s.sinkFile())
	if to == "" || !state.hasSink(to) {
		to = state.sink(false)
	}
	if to != "" {
		err := s.moveTo(ctx, to, state.streams)
		return err == nil, err
	}
	return true, nil
}

// restoreSound reads everything needed for off before moving anything, then removes the
// sinks Sunshine left. A failed read or write keeps the recovery note for the next off.
func (s *Screen) restoreSound(ctx context.Context) (bool, error) {
	state, err := s.readSound(ctx)
	if err != nil || !state.up {
		return false, err
	}
	mods, err := s.Sound.NullSinks(ctx)
	if err != nil {
		return false, err
	}
	if back, err := s.soundBack(ctx, state); !back {
		return false, err
	}
	for _, m := range mods {
		if ours(m.Sink) {
			if err := s.Sound.Unload(ctx, m.ID); err != nil {
				return false, failure("couldn't remove Sunshine's sound sink (pactl)")
			}
		}
	}
	return true, ctx.Err()
}

// keepSound is an undo that puts the default sink and what plays back where they were.
func (s *Screen) keepSound(before soundState) func(context.Context) {
	if !before.up {
		return func(context.Context) {}
	}
	streams := map[string]string{}
	for _, p := range before.streams {
		streams[p.ID] = p.Sink
	}
	return func(ctx context.Context) {
		current, routeErr := s.readSound(ctx)
		back := routeErr == nil && current.up
		defer func() {
			s.mute = !back || ctx.Err() != nil
			if !back && ctx.Err() == nil {
				if routeErr != nil {
					s.warn("couldn't put back the sound: pactl couldn't restore routing (rimokon screen off tries again)")
				} else {
					s.notBack(theSound)
				}
			}
		}()
		if !back {
			return
		}
		if ours(before.def) && !s.connected(ctx) { // nobody hears that one any more
			back, routeErr = s.soundBack(ctx, current)
			return
		}
		if before.def != "" && current.def != before.def {
			if current.hasSink(before.def) {
				routeErr = s.Sound.SetDefault(ctx, before.def)
			} else {
				routeErr = failure("the previous sound sink is gone")
			}
			back = routeErr == nil
		}
		for _, p := range current.streams {
			if sink, ok := streams[p.ID]; ok && sink != p.Sink {
				if err := s.Sound.Move(ctx, p.ID, sink); err != nil {
					routeErr = err
					back = false
				}
			}
		}
	}
}

func (s *Screen) audioPreference(def string) string {
	if ours(def) {
		return "tv"
	}
	if exists(s.audioFile()) {
		return noted(s.audioFile())
	}
	return s.Defaults.Audio
}

// audioNow is a best-effort status observation, not the snapshot used to change routing.
func (s *Screen) audioNow(ctx context.Context) string {
	if up, err := s.Sound.Up(ctx); err == nil && up {
		if def, err := s.Sound.DefaultSink(ctx); err == nil {
			return s.audioPreference(def)
		}
	}
	return s.audioPreference("")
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
		before, err := s.readSound(ctx)
		if err != nil {
			return err
		}
		if to == "toggle" {
			to = "tv"
			if s.audioPreference(before.def) == "tv" {
				to = "local"
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if to == "local" {
			undo := s.begin(before)
			if err := note(s.audioFile(), to); err != nil {
				return err
			}
			_, err := s.soundBack(ctx, before)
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
		return s.audioToTV(ctx, letGo, before)
	})
}

func (s *Screen) audioToTV(ctx context.Context, letGo func(), before soundState) error {
	undo := s.begin(before)
	putNotesBack := s.keepNotes(s.audioFile(), s.sinkFile())
	if err := note(s.audioFile(), "tv"); err != nil {
		putNotesBack(ctx)
		return err
	}
	if err := s.noteSink(before); err != nil {
		putNotesBack(ctx)
		return err
	}
	sink := before.sink(true)
	if err := ctx.Err(); err != nil {
		putNotesBack(ctx)
		return err
	}
	if sink != "" {
		if err := s.moveTo(ctx, sink, before.streams); err != nil {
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
