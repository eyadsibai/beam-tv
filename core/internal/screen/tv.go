package screen

import (
	"context"
	"encoding/json"
	"errors"
	"hash/crc32"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// TV is the TV's end of it, for one Beam can wake and open Moonlight on (an LG or Android TV).
// Nothing here stops the screen: what the TV didn't do is told, or let be.
type TV interface {
	App() string                           // Moonlight's id there
	AtHome(app string) bool                // is that app its Home screen
	On(ctx context.Context) bool           // is it on: false too when it doesn't answer
	Wake(ctx context.Context)              // turn it on
	Foreground(ctx context.Context) string // the app on its screen, "" when it doesn't say
	// Close closes Moonlight, with nothing opened in its place. Like Launch and Home it says whether
	// the TV did it: a refusal is one of package device's, and any other error is no answer. An
	// Android TV without configured network debugging cannot close Moonlight this way.
	Close(ctx context.Context) error
	Launch(ctx context.Context, app string) error
	Home(ctx context.Context) error // after Close, when there's no app to go back to
	// Open opens Moonlight, going straight to the computer with that id ("": not known) and its
	// app, afresh by itself (OpensAfresh) or once Close has closed one left open. open is whether it did,
	// and into whether it's on its way there; when it isn't, lines say what there's left to do.
	Open(ctx context.Context, host string, app int) (open, into bool, lines []string)
	OpensAfresh() bool
}

const (
	offPatience     = 12 * time.Second // for each thing asked of the TV on the way off
	hurriedPatience = 5 * time.Second  // for all of it after a signal, when the terminal waits
	onPatience      = 60 * time.Second // and on the way on, where it's what the user waits for
	openPatience    = 30 * time.Second // for opening Moonlight, while an off waits its turn
	wakePatience    = 35 * time.Second // for the TV to wake
)

// tv does one thing with the TV, for so long at most.
func (s *Screen) tv(ctx context.Context, patience time.Duration, do func(context.Context)) {
	if ctx.Err() != nil { // after a signal the TV is let be
		return
	}
	ctx, stop := s.withTimeout(ctx, patience)
	defer stop()
	do(ctx)
}

// did is tv for what the TV says it did: no error only if that was in time. After a signal it's
// the signal's, as the TV wasn't waited for.
func (s *Screen) did(ctx context.Context, patience time.Duration, do func(context.Context) error) error {
	err := ctx.Err()
	s.tv(ctx, patience, func(ctx context.Context) {
		if err = do(ctx); err == nil {
			err = ctx.Err()
		}
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// refused says whether the TV answered, and won't: asking it again wouldn't help.
func refused(err error) bool {
	return errors.Is(err, device.ErrRefused) || errors.Is(err, device.ErrCantDo) || errors.Is(err, device.ErrUnsupported)
}

func (s *Screen) onScreen(ctx context.Context, patience time.Duration) (app string) {
	s.tv(ctx, patience, func(ctx context.Context) { app = s.TV.Foreground(ctx) })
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

// wakeTV turns the TV on if it isn't, and waits for it a while.
func (s *Screen) wakeTV(ctx context.Context) {
	on := func() (on bool) {
		s.tv(ctx, onPatience, func(ctx context.Context) { on = s.TV.On(ctx) })
		return on
	}
	if on() || ctx.Err() != nil {
		return
	}
	all := ctx
	ctx, stop := s.withTimeout(all, s.paced(wakePatience)) // for each thing asked of it too
	defer stop()
	s.tv(ctx, onPatience, s.TV.Wake)
	s.say("waiting for the TV...")
	for !on() {
		if all.Err() != nil || !s.running(all) { // (turned off meanwhile)
			return
		}
		if !s.pause(ctx, 2*time.Second) && all.Err() == nil {
			s.warn("TV didn't answer yet; trying anyway")
			return
		}
	}
}

// openMoonlight opens Moonlight on the TV, straight into the stream. It reads where to go
// only as it starts, so one left open (on its "Offline" page, say) is closed first; one
// that's streaming is let be. A signal leaves the screen on, and an off meanwhile ends this,
// as does another on, which opens Moonlight itself (over). It runs after handOver: the
// other commands don't wait for the TV.
func (s *Screen) openMoonlight(ctx context.Context) error {
	if s.TV == nil {
		return ctx.Err()
	}
	defer s.stoppedAtTheTV(ctx)
	s.wakeTV(ctx)
	fg := s.onScreen(ctx, onPatience)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if fg == s.TV.App() && s.connected(ctx) {
		return s.locked(ctx, func(func()) error {
			if s.taken() || !exists(s.streamFile()) {
				return nil
			}
			if err := s.clearBackgroundClose(); err != nil {
				return err
			}
			os.Remove(s.closedFile())
			s.say("Moonlight is already streaming")
			return nil
		})
	}
	s.shown = fg
	if over, err := s.over(ctx); over || err != nil {
		return err
	}
	host, open, into, lines := s.hostID(), false, false, []string(nil)
	// In its turn, short as it is: an off or another on finds Moonlight open or not asked for,
	// and what's closed here is never the next command's
	err := s.locked(ctx, func(func()) error {
		if s.taken() || !exists(s.streamFile()) {
			return nil // over sees to it
		}
		// What to go back to. Not the Home screen that's there because Moonlight was just closed
		// to start Sunshine again, or that an off left there as the TV didn't answer it (stale):
		// then it's what was noted before
		if fg != "" && fg != s.TV.App() && !s.closed && !(s.stale && s.TV.AtHome(fg)) {
			if err := note(s.appFile(), fg); err != nil {
				return err
			}
			s.before = fg
			os.Remove(s.closedFile())
		}
		if !s.TV.OpensAfresh() {
			// Also when it isn't on the screen: an LG TV keeps apps running behind the one shown
			if fg == s.TV.App() {
				if s.before != "" {
					if err := note(s.closedFile(), "yes"); err != nil {
						return err
					}
				}
				s.closed = true
			}
			s.did(ctx, offPatience, s.TV.Close)
			s.pause(ctx, time.Second)
			if fg == s.TV.App() {
				s.shown = s.onScreen(ctx, offPatience)
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// This explicit new open supersedes a previous stream's pending background close.
		if err := s.clearBackgroundClose(); err != nil {
			return err
		}
		s.opened = true
		s.tv(ctx, openPatience, func(ctx context.Context) { open, into, lines = s.TV.Open(ctx, host, appID(streamApp)) })
		if open {
			os.Remove(s.closedFile())
		}
		return ctx.Err()
	})
	if err != nil {
		return err
	}
	if over, err := s.over(ctx); over || err != nil { // while it was opening
		return err
	}
	for _, l := range lines {
		s.say("%s", l)
	}
	if s.Pairing && (!into || host == "") {
		s.notReached(ctx, "")
		return ctx.Err()
	}
	if !into {
		return nil
	}
	if host == "" {
		s.say("Moonlight opened on the TV; pair it once (rimokon screen pair) and it will connect by itself after that")
		return nil
	}
	up, stops := true, 0 // how often it was seen to stop
	for range 40 {
		if on := s.running(ctx); on != up {
			if up = on; !on {
				stops++
			}
		}
		if s.connected(ctx) {
			s.say("streaming to the TV")
			return nil
		}
		if !s.pause(ctx, 500*time.Millisecond) {
			return ctx.Err()
		}
		if over, err := s.over(ctx); over || err != nil {
			return err
		}
	}
	if ctx.Err() == nil && (stops > 1 || !s.running(ctx)) {
		failed := "Sunshine keeps stopping"
		if !s.running(ctx) { // else the ports are its own
			if busy := s.Sun.Busy(ctx, s.port()); busy != "" {
				failed += ": " + busy
			}
		}
		_, err := s.endIf(ctx, failed, func(ctx context.Context) bool { return !s.connected(ctx) })
		return err
	}
	if ctx.Err() == nil {
		s.notReached(ctx, "Moonlight opened on the TV but hasn't connected yet")
	}
	return ctx.Err()
}

// handOver ends the desktop's part of a command: other commands may go on, and this one goes
// on with the TV. It keeps what tells this stream from the next one's, and what the TV showed.
func (s *Screen) handOver(letGo func()) {
	s.mine, s.before = s.stamp(), noted(s.appFile())
	// The command before may not have opened the Moonlight it closed yet
	s.closed = s.closed || !s.stale && s.waitsForMoonlight()
	letGo()
}

// stamp tells one command's stream from another's, also with the same settings.
func (s *Screen) stamp() (at [2]time.Time) {
	for i, f := range []string{s.streamFile(), s.runningFile()} {
		if st, err := os.Stat(f); err == nil {
			at[i] = st.ModTime()
		}
	}
	return at
}

// taken says whether another command has changed the stream since handOver: then Moonlight
// is that one's to open and close. (One that failed gives the files their times back.)
func (s *Screen) taken() bool { return exists(s.streamFile()) && s.stamp() != s.mine }

// closedFile is there from when Moonlight is closed to start Sunshine again until it's open
// again: what the TV shows meanwhile isn't what anyone went to, so off goes back from there.
func (s *Screen) closedFile() string { return s.Runtime + "/tv-closed" }

func (s *Screen) waitsForMoonlight() bool { return exists(s.closedFile()) && exists(s.appFile()) }

// stoppedAtTheTV puts the TV back when a signal ended openMoonlight: to the app from before
// if Moonlight was closed and isn't there again (the next off would take the Home screen for
// something the user went to), and all of it if the screen was turned off meanwhile.
func (s *Screen) stoppedAtTheTV(ctx context.Context) {
	needsRestore := func() bool { return !s.taken() && (s.closed || s.opened && !exists(s.streamFile())) }
	if ctx.Err() == nil || !needsRestore() {
		return
	}
	// The old command must not close Moonlight or edit the retry notes after a newer
	// command takes over. Acquiring the lock is part of the same hurried TV deadline.
	s.within(later(ctx), hurriedPatience, theApp, func(ctx context.Context) {
		err := s.locked(ctx, func(func()) error {
			if !needsRestore() {
				return nil
			}
			var err error
			off := !exists(s.streamFile())
			if off {
				err = s.tvOff(ctx)
			} else if fg := s.onScreen(ctx, offPatience); fg != s.TV.App() && fg != s.before {
				err = s.goBack(ctx, s.before)
			}
			if s.finishPutBack(s.before, err, ctx.Err() != nil) && off {
				os.Remove(s.appFile())
			}
			return nil
		})
		if err != nil && ctx.Err() == nil {
			s.notBack(theApp)
		}
	})
}

// tvOff undoes this command's part on the TV once the screen is off: Moonlight goes if this
// opened it, and the app from before comes back, unless the user went to another one.
func (s *Screen) tvOff(ctx context.Context) error {
	fg := s.onScreen(ctx, offPatience)
	if fg == "" || fg == s.TV.App() {
		_, configured := s.backgroundClose()
		if configured {
			if s.before != "" {
				if err := note(s.appFile(), s.before); err != nil {
					return err
				}
			}
		}
		closed, safe := s.closeMoonlight(ctx, configured)
		if !safe {
			return closed
		}
		return s.goBackFrom(ctx, s.before, closed)
	}
	if s.opened { // it may be on its way to the screen
		if err, safe := s.closeMoonlight(ctx, false); !safe {
			return err
		}
		if fg = s.onScreen(ctx, offPatience); fg == "" {
			return device.ErrNoAnswer
		}
	}
	if fg == s.shown && fg != s.before {
		return s.goBack(ctx, s.before)
	}
	return nil
}

// leaveMoonlight puts back what the TV showed before the stream, unless it shows something
// else by now. It says whether that's settled: if not, the next off needs the notes.
func (s *Screen) leaveMoonlight(ctx context.Context) bool {
	if s.TV == nil {
		return true
	}
	streaming := s.connected(ctx) // (a TV that was turned off isn't asked again)
	fg, app := s.onScreen(ctx, offPatience), noted(s.appFile())
	path, configured := s.backgroundClose()
	completed := s.closeWasCompleted()
	pending := path != "" && exists(path) && !completed
	forePending := s.waitsForMoonlight() || path != "" && exists(s.closedFile())
	if completed {
		s.backgroundCloseHandled = true
	}
	if completed && path != "" && exists(path) {
		// A close completed before the marker could be removed. Keep its result
		// while foreground recovery is still outstanding, then clear the marker.
		if !forePending || noted(s.closedFile()) == completedCloseNote(path) {
			if err := s.clearBackgroundClose(); err != nil {
				s.warn("couldn't clear Moonlight's close note: %v", err)
			}
		}
	}
	if pending {
		switch {
		case fg == "":
			s.backgroundCloseHandled = true
			if ctx.Err() == nil {
				s.warn("couldn't close Moonlight: no answer in time (rimokon screen off tries again)")
			}
			return false
		case fg == s.TV.App() && !exists(s.streamFile()) && !forePending:
			s.backgroundCloseHandled = true
			// Restoration was settled, and the user has since chosen Moonlight. The
			// old background-close intent no longer owns this foreground app.
			if err := s.clearBackgroundClose(); err != nil {
				s.warn("couldn't clear Moonlight's close note: %v", err)
			}
			return true
		case fg != s.TV.App():
			if configured {
				if err, safe := s.closeMoonlight(ctx, false); !safe {
					s.warn("couldn't close Moonlight: %v (rimokon screen off tries again)", err)
				}
			}
		}
	}
	if path != "" && fg != "" && fg != s.TV.App() && (!forePending || fg == app || !s.TV.AtHome(fg) || app == "") {
		// A foreground app the user chose must not be replaced by old restore
		// notes, even when the background close succeeded. Home left by an
		// incomplete restore can still need the old app.
		return true
	}
	if completed && fg == s.TV.App() {
		// The background close was settled. A fresh foreground Moonlight is the
		// user's choice, not the app whose foreground restoration was interrupted.
		s.backgroundCloseHandled = true
		return true
	}
	var closed error
	switch {
	case fg == s.TV.App():
		var safe bool
		closed, safe = s.closeMoonlight(ctx, app != "" || configured)
		if !safe {
			s.warn("couldn't put back %s: %v (rimokon screen off tries again)", theApp, closed)
			return false
		}
	case fg == "" && (streaming || forePending):
		if ctx.Err() == nil {
			s.notBack(theApp)
			if streaming && configured && !pending && !completed {
				// Sunshine must still stop. Record the outstanding close before
				// the foreground note even though the TV did not answer.
				if err := note(path, "yes"); err != nil {
					s.warn("couldn't save Moonlight's close note: %v (rimokon screen off tries again)", err)
					return false
				}
			}
			if !completed && (app != "" || configured && streaming) { // Moonlight may end with the stream
				note(s.closedFile(), "yes")
			}
		}
		return false
	case fg == app || !forePending:
		return ctx.Err() == nil // after a signal Moonlight may still be there
	}
	back := s.putBack(ctx, app, func(ctx context.Context) error { return s.goBackFrom(ctx, app, closed) })
	return back && (ctx.Err() == nil || configured || pending)
}

// putBack does the TV's part of putting things back, also after a signal, with
// hurriedPatience for all of it then. If the TV doesn't answer that's told, and noted for
// the next off.
func (s *Screen) putBack(ctx context.Context, app string, do func(ctx context.Context) error) bool {
	var err error
	if ctx.Err() == nil {
		err = do(ctx)
	}
	told := false
	if ctx.Err() != nil {
		told = !s.within(later(ctx), hurriedPatience, theApp, func(ctx context.Context) { err = do(ctx) })
	}
	return s.finishPutBack(app, err, told)
}

func (s *Screen) finishPutBack(app string, err error, told bool) bool {
	if err == nil && !told {
		s.clearCompletedBackgroundClose()
		os.Remove(s.closedFile())
		return true
	}
	if !told {
		s.notBack(theApp)
	}
	if app != "" {
		note(s.appFile(), app)
		if !s.closeWasCompleted() {
			note(s.closedFile(), "yes")
		}
	}
	return false
}

// goBackFrom is goBack after Close, which gave closed: with no app to go back to, a TV that
// didn't answer it may still show Moonlight.
func (s *Screen) goBackFrom(ctx context.Context, app string, closed error) error {
	err := s.goBack(ctx, app)
	if err == nil && app == "" && !refused(closed) && !errors.Is(closed, context.Canceled) {
		return closed
	}
	return err
}

// goBack puts that app on the TV, or the Home screen, once Moonlight was closed. An app that
// the TV won't open (it was removed, say) is told, and Home has to do. An error is a TV that
// didn't answer.
func (s *Screen) goBack(ctx context.Context, app string) error {
	return s.did(ctx, offPatience, func(ctx context.Context) error {
		if app == "" || app == s.TV.App() {
			return s.TV.Home(ctx)
		}
		err := s.TV.Launch(ctx, app)
		if !refused(err) {
			return err
		}
		if err := s.TV.Home(ctx); err != nil || ctx.Err() != nil {
			return err
		}
		s.warn("couldn't put back %s: it won't open %s, so it's on its Home screen", theApp, app)
		return nil
	})
}
