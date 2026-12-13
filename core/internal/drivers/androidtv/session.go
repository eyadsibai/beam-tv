package androidtv

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// session is one remote connection to the TV, as androidtv's TV(): it says what the TV
// said, presses keys and opens links.
type session struct {
	d       *Driver
	host    string
	r       *remotev2.Remote
	ev      events
	pressed atomic.Bool // keys went out: wait longer before closing
}

// event takes in what the TV says as it says it (the connection's reader goroutine).
func (s *session) event(e remotev2.Event) {
	if e.Kind != remotev2.EventError && e.Kind != remotev2.EventUnsupported {
		return
	}
	s.ev.mu.Lock()
	defer s.ev.mu.Unlock()
	if e.RefusedLink() {
		s.ev.refused++
		return
	}
	for _, text := range e.Unsupported {
		s.ev.errs = append(s.ev.errs, ": "+text)
	}
	if e.Kind == remotev2.EventError {
		s.ev.errs = append(s.ev.errs, " (it refused "+strings.Join(e.Refused, ", ")+")")
	}
}

// Close waits for the TV to take what was sent, closes the connection, then says what
// else the TV reported as an error: by the refused request's fields alone, never what
// was in it (androidtvremote2's log line, which androidtv printed, carried a link or the
// text typed).
func (s *session) Close() error {
	wait := closeQuiet
	if s.pressed.Load() {
		wait = closeAfter
	}
	time.Sleep(wait)
	s.r.Close()
	s.ev.mu.Lock()
	errs := s.ev.errs
	s.ev.errs = nil
	s.ev.mu.Unlock()
	if s.d.stderr != nil {
		for _, e := range errs {
			fmt.Fprintf(s.d.stderr, "androidtv: the TV reported an error%s\n", e)
		}
	}
	return nil
}

// send presses a key.
func (s *session) send(code remotev2.KeyCode) error {
	s.pressed.Store(true)
	if err := s.r.SendKey(code, remotev2.Short); err != nil {
		return s.lost(err)
	}
	return nil
}

// lost is a connection that went away under a request.
func (s *session) lost(err error) error {
	return device.Wrap(device.ErrUnreachable, "the connection to the TV closed", err)
}

// settle waits for the TV's first word of something after connecting (up to settleWait),
// as androidtv's settle: true once it's said.
func (s *session) settle(ctx context.Context, said func(remotev2.State) bool) bool {
	end := time.Now().Add(settleWait)
	for {
		if said(s.r.State()) {
			return true
		}
		if !time.Now().Before(end) || ctx.Err() != nil {
			return false
		}
		sleep(ctx, pollEvery)
	}
}

func hasVolume(st remotev2.State) bool { return st.Volume != nil }

// volume is the TV's volume once it has said it (up to settleWait), nil if it hasn't.
func (s *session) volume(ctx context.Context) *remotev2.Volume {
	s.settle(ctx, hasVolume)
	return s.r.State().Volume
}

// Status is androidtv status's: the vendor and model (or the address), the power, the
// app (or "?") and the volume (once it's said; else no line). A TV in
// standby answers with its lines and ErrOff. The address is saved.
func (s *session) Status(ctx context.Context) (device.Status, error) {
	s.settle(ctx, hasVolume) // (not the app: one it hasn't said is "?", at once)
	st := s.r.State()
	var name []string
	for _, w := range []string{st.Device.Vendor, st.Device.Model} {
		if w != "" {
			name = append(name, w)
		}
	}
	out := device.Status{Name: strings.Join(name, " "), Power: "Standby", App: st.App,
		Answered: device.Answered{Power: true, App: true}}
	if out.Name == "" {
		out.Name = s.host
	}
	if st.On {
		out.Power = "Active"
	}
	if v := st.Volume; v != nil {
		out.Volume = device.Volume{Level: v.Level, Known: true, Muted: v.Muted}
		out.Answered.Volume = true
	}
	s.d.remember(s.host)
	if !st.On {
		return out, device.Errorf(device.ErrOff, "the TV is in standby")
	}
	return out, nil
}

// Power presses POWER, which toggles: only knowing the TV is the other way.
func (s *session) Power(ctx context.Context, on bool) error {
	if s.r.State().On == on {
		return nil
	}
	return s.send(remotev2.KeyPower)
}

// Volume is the volume the TV says, unknown when it hasn't said it.
func (s *session) Volume(ctx context.Context) (device.Volume, error) {
	v := s.volume(ctx)
	if v == nil {
		return device.Volume{}, nil
	}
	return device.Volume{Level: v.Level, Known: true, Muted: v.Muted}, nil
}

// SetVolume steps it once (the protocol has only the volume keys), or to a level.
func (s *session) SetVolume(ctx context.Context, change device.VolumeChange) error {
	switch {
	case change.Step > 0:
		return s.send(remotev2.KeyVolumeUp)
	case change.Step < 0:
		return s.send(remotev2.KeyVolumeDown)
	}
	_, err := s.SetLevel(ctx, change.To)
	return err
}

// Volume steps, as androidtv vol N: 60 ms between keys, a 600 ms wait for the TV to say
// where it got to, up to three rounds.
var (
	stepGap   = 60 * time.Millisecond
	roundWait = 600 * time.Millisecond
)

const rounds = 3

// SetLevel steps the volume to a level (no more than the TV's most), then returns the
// level it says it got to (device.Leveler).
func (s *session) SetLevel(ctx context.Context, to int) (int, error) {
	v := s.volume(ctx)
	if v == nil {
		return 0, device.Errorf(device.ErrCantDo, "the TV didn't say its volume, so it can't be set to a number; use vol up / down")
	}
	want := max(0, min(to, v.Max))
	for range rounds {
		level := s.r.State().Volume.Level
		if level == want {
			break
		}
		k, n := remotev2.KeyVolumeUp, want-level
		if n < 0 {
			k, n = remotev2.KeyVolumeDown, -n
		}
		for range n {
			if err := s.send(k); err != nil {
				return 0, err
			}
			sleep(ctx, stepGap)
			if ctx.Err() != nil { // no more waits: don't rush the rest of the keys out
				return 0, ctx.Err()
			}
		}
		sleep(ctx, roundWait)
	}
	return s.r.State().Volume.Level, nil
}

// Mute presses VOLUME_MUTE, which toggles: unless the TV said it's that way already.
func (s *session) Mute(ctx context.Context, on bool) error {
	if v := s.volume(ctx); v != nil && v.Muted == on {
		return nil
	}
	return s.send(remotev2.KeyVolumeMute)
}

// keyGap is the wait after every key, the last included, as androidtv key's.
var keyGap = 120 * time.Millisecond

// PacesKeys: Key waits keyGap itself (device.KeyPacer).
func (s *session) PacesKeys() {}

// Key presses a key by beam's name for it, or Android's (keyCode), then waits keyGap.
func (s *session) Key(ctx context.Context, k device.Key) error {
	code, ok := keyCode(string(k))
	if !ok {
		name := string(k)
		// androidtvremote2 types what follows text: (it may be a password), however it's
		// spelled: " text:", KEYCODE_text:
		if strings.Contains(strings.ToLower(name), "text:") {
			name = "text:..."
		}
		return device.Errorf(device.ErrCantDo, "unknown key "+py.Repr(name))
	}
	if err := s.send(code); err != nil {
		return err
	}
	sleep(ctx, keyGap)
	return nil
}

// Media presses a media key: play, pause, stop, ff or rew (device.MediaKeys).
func (s *session) Media(ctx context.Context, action string) error {
	name, ok := mediaVerbs[action]
	if !ok {
		return device.Unsupported(action)
	}
	code, _ := keyCode(name)
	return s.send(code)
}

// Apps: the remote can't list what's installed (with network debugging, the Python
// androidtv can, until #100's part 4).
func (s *session) Apps(ctx context.Context) ([]device.App, error) {
	return nil, device.Unsupported("list its apps")
}

// Launch opens an app by package, or a link (Driver.FindApp's), and fails when the TV
// says it can't.
func (s *session) Launch(ctx context.Context, a device.App, _ device.Params) error {
	return s.launch(ctx, a.ID, a.Name)
}

// Quit: closing an app needs network debugging (the Python androidtv's, for now).
func (s *session) Quit(ctx context.Context, a device.App) error {
	return device.Unsupported("close an app")
}

// Foreground is the app the TV says is in front ("" when it hasn't said).
func (s *session) Foreground(ctx context.Context) (device.App, error) {
	app := s.r.State().App
	return device.App{ID: app, Name: app}, nil
}

// Inputs: the remote can't list them; input alone opens the TV's own menu (InputMenu).
func (s *session) Inputs(ctx context.Context) ([]device.Input, error) {
	return nil, device.Unsupported("list its inputs")
}

// InputMenu opens the TV's menu of inputs (TV_INPUT).
func (s *session) InputMenu(ctx context.Context) error {
	code, _ := keyCode("TV_INPUT")
	return s.send(code)
}

// inputUsage is what androidtv input said for an input it can't switch to.
const inputUsage = "usage: androidtv input [1-4]"

// SetInput switches to HDMI 1 to 4 (beam input <n> asks for "HDMI_<n>", n as typed), as
// androidtv input <n>: TV_INPUT_HDMI_<n>, n as typed, for a number from 1 to 4.
func (s *session) SetInput(ctx context.Context, in device.Input) error {
	n, ok := strings.CutPrefix(in.ID, "HDMI_")
	if !ok {
		return device.Errorf(device.ErrCantDo, inputUsage)
	}
	v := 0
	for _, r := range n {
		if v = v*10 + py.DigitValue(r); v > 4 { // (what isn't a digit is -1: never from 1 to 4)
			break
		}
	}
	if v < 1 || v > 4 {
		return device.Errorf(device.ErrCantDo, inputUsage)
	}
	name := "TV_INPUT_HDMI_" + n
	code, ok := keyCode(name)
	if !ok { // "04": a number from 1 to 4, but no key of that name
		return device.Errorf(device.ErrCantDo, "unknown key "+py.Repr(name))
	}
	return s.send(code)
}

// Open opens a link (device.Opener), never quoting it when the TV can't: it may carry a
// token.
func (s *session) Open(ctx context.Context, link string) error {
	return s.launch(ctx, link, "the link")
}
