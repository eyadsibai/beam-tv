package screen

import (
	"context"
	"encoding/json"
	"hash/crc32"
	"os"
	"regexp"
	"strings"
	"time"
)

// TV is the TV's end of it, for one Beam can wake and open Moonlight on (an LG or Android TV).
// Nothing here stops the screen: what the TV didn't do is told, or let be.
type TV interface {
	App() string                           // Moonlight's id there
	On(ctx context.Context) bool           // is it on: false too when it doesn't answer
	Wake(ctx context.Context)              // turn it on
	Foreground(ctx context.Context) string // the app on its screen, "" when it doesn't say
	Close(ctx context.Context)             // Moonlight, with nothing opened in its place
	Launch(ctx context.Context, app string)
	Home(ctx context.Context) // after Close, when there's no app to go back to
	// Open opens Moonlight, going straight to the computer with that id ("": not known) and its
	// app, afresh by itself (OpensAfresh) or once Close has closed one left open. into is whether it's on
	// its way there; when it isn't, lines say what there's left to do.
	Open(ctx context.Context, host string, app int) (into bool, lines []string)
	OpensAfresh() bool
}

const (
	offPatience  = 12 * time.Second // for each thing asked of the TV on the way off
	onPatience   = 60 * time.Second // and on the way on, where it's what the user waits for
	wakePatience = 35 * time.Second // for the TV to wake
)

// tv does one thing with the TV, for so long at most.
func tv(ctx context.Context, patience time.Duration, do func(context.Context)) {
	ctx, stop := context.WithTimeout(ctx, patience)
	defer stop()
	do(ctx)
}

func (s *Screen) onScreen(ctx context.Context, patience time.Duration) (app string) {
	tv(ctx, patience, func(ctx context.Context) { app = s.TV.Foreground(ctx) })
	return app
}

var offWords = regexp.MustCompile(`[Ss]tandby|[Ss]uspend|[Oo]ff$`)

// SaysOn says whether a TV's status, as beam prints it, says it's on. Only its power line
// counts when it has one: an Android TV also says what plays, and a title like "Standby Me"
// isn't about the TV.
func SaysOn(status string) bool {
	status = strings.TrimRight(status, "\n")
	power := ""
	for _, line := range strings.Split(status, "\n") {
		if p, ok := strings.CutPrefix(line, "power:"); ok {
			power = strings.TrimSpace(p)
			break
		}
	}
	if power == "" {
		power = status
	}
	return power != "" && !offWords.MatchString(power)
}

// appID is what Sunshine calls an app without an image: the CRC32 of its name as a signed
// number, without the sign.
func appID(name string) int {
	v := int(int32(crc32.ChecksumIEEE([]byte(name))))
	return max(v, -v)
}

// hostID is this computer's id for Moonlight, "" before Sunshine's first run.
func (s *Screen) hostID() string {
	var st struct {
		Root     struct{ UniqueID string }
		UniqueID string
	}
	b, _ := os.ReadFile(s.sunDir() + "/sunshine_state.json")
	json.Unmarshal(b, &st)
	if st.Root.UniqueID != "" {
		return st.Root.UniqueID
	}
	return st.UniqueID
}

// ready waits until Sunshine listens: it tries every encoder first, and Moonlight says
// "Offline" if it's sooner. False when there's nothing to wait for any more: a signal, or the
// screen was turned off meanwhile.
func (s *Screen) ready(ctx context.Context) bool {
	for range 60 {
		if s.Sun.Listening(ctx) {
			return true
		}
		if !s.running(ctx) || !s.pause(ctx, 250*time.Millisecond) {
			return false
		}
	}
	s.warn("Sunshine isn't listening yet (see: journalctl --user -u tv-sunshine)")
	return true
}

// wakeTV turns the TV on if it isn't, and waits for it a while.
func (s *Screen) wakeTV(ctx context.Context) {
	on := func() (on bool) {
		tv(ctx, onPatience, func(ctx context.Context) { on = s.TV.On(ctx) })
		return on
	}
	if on() || ctx.Err() != nil {
		return
	}
	end := time.Now().Add(s.paced(wakePatience))
	tv(ctx, onPatience, s.TV.Wake)
	s.say("waiting for the TV...")
	for !on() {
		if ctx.Err() != nil {
			return
		}
		if time.Now().After(end) {
			s.warn("TV didn't answer yet; trying anyway")
			return
		}
		s.pause(ctx, 2*time.Second)
	}
}

// openMoonlight opens Moonlight on the TV, straight into the stream. It reads where to go
// only as it starts, so one left open (on its "Offline" page, say) is closed first; one
// that's streaming is let be. A signal leaves the screen on, and an off meanwhile ends this.
func (s *Screen) openMoonlight(ctx context.Context) error {
	if s.TV == nil {
		return ctx.Err()
	}
	s.wakeTV(ctx)
	fg := s.onScreen(ctx, onPatience)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if fg == s.TV.App() && s.connected(ctx) {
		s.say("Moonlight is already streaming")
		return nil
	}
	if !s.running(ctx) {
		return ctx.Err()
	}
	// What to go back to. Not the Home screen that's there because Moonlight was just closed
	// to start Sunshine again: then it's what was noted before
	if fg != "" && fg != s.TV.App() && !s.closed {
		if err := note(s.appFile(), fg); err != nil {
			return err
		}
	}
	host := s.hostID()
	if !s.TV.OpensAfresh() {
		// Also when it isn't on the screen: an LG TV keeps apps running behind the one shown
		tv(ctx, onPatience, s.TV.Close)
		s.pause(ctx, time.Second)
	}
	if !s.ready(ctx) {
		return ctx.Err()
	}
	into, lines := false, []string(nil)
	tv(ctx, onPatience, func(ctx context.Context) { into, lines = s.TV.Open(ctx, host, appID(streamApp)) })
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !s.running(ctx) && ctx.Err() == nil { // turned off while it was opening
		os.Remove(s.appFile())
		tv(ctx, offPatience, s.TV.Close)
		s.goBack(ctx, fg)
		return ctx.Err()
	}
	for _, l := range lines {
		s.say("%s", l)
	}
	if !into {
		return nil
	}
	if host == "" {
		s.say("Moonlight opened on the TV; pair it once (beam screen pair) and it will connect by itself after that")
		return nil
	}
	for range 40 {
		if s.connected(ctx) {
			s.say("streaming to the TV")
			return nil
		}
		if !s.pause(ctx, 500*time.Millisecond) {
			return ctx.Err()
		}
	}
	if s.running(ctx) {
		s.say("Moonlight opened on the TV but hasn't connected yet; if it shows Offline, check the firewall (beam firewall)")
	}
	return ctx.Err()
}

// leaveMoonlight puts back what the TV showed before the stream, unless it shows something
// else by now.
func (s *Screen) leaveMoonlight(ctx context.Context) {
	if s.TV == nil || s.onScreen(ctx, offPatience) != s.TV.App() {
		return
	}
	tv(ctx, offPatience, s.TV.Close)
	s.goBack(ctx, noted(s.appFile()))
}

func (s *Screen) goBack(ctx context.Context, app string) {
	if app != "" && app != s.TV.App() {
		tv(ctx, offPatience, func(ctx context.Context) { s.TV.Launch(ctx, app) })
	} else {
		tv(ctx, offPatience, s.TV.Home)
	}
}
