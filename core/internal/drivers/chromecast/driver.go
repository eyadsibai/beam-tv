// Package chromecast is the driver for a Google Cast device (kind chromecast: a
// Chromecast, a Google TV or Android TV with Chromecast built-in, a Nest display), over
// shared/castv2. It's a port of chromecast.py (pychromecast), which is gone, and of the
// bash beam's function for it: status, on, vol, mute, play, pause, stop, youtube and host,
// said as they said them; everything else a Cast device can't do (device.Unsupported),
// which beam words as that function did (the chromecast voice in cli).
//
// Where chromecast.py did something on the device that wasn't asked for, this doesn't
// (#180): status and play, pause or stop with no media app on the device don't launch the
// Default Media Receiver. Play and pause say when nothing is playing.
package chromecast

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
	"github.com/eyadsibai/rimokon/core/internal/shared/youtube"
)

func init() {
	device.Register("chromecast", device.Kind{New: New, Ports: []int{castv2.CastPort}, Cast: device.ByGoogleCast,
		Name: "Google Cast", SetupWords: "Google Cast: casting, volume", MediaKeys: true, YouTube: true})
}

// Driver is one Cast device, as set up.
type Driver struct {
	name, host string
	known      *follow.Known // nil for an address given in place of the one saved
	given      bool          // CAST_HOST gives the address saved, or it's pinned: it's never left for another
}

// New is the driver for a Cast device set up as BEAM_TV_<name>="chromecast <host>".
// CAST_HOST, when set, is its address instead (as the bash beam took it).
func New(c device.Config) device.Driver {
	other := config.OtherAddress("chromecast")
	d := &Driver{name: c.Name, host: cmp.Or(other, c.Host), given: other != "" || c.Pinned}
	if other == "" || other == c.Host {
		d.known = known(c)
	}
	return d
}

var errAnother = follow.AnotherOf("Cast device")

func known(c device.Config) *follow.Known {
	return &follow.Known{Kind: "chromecast", Name: c.Name, Host: c.Host, Port: castv2.CastPort, Another: errAnother,
		ID: func(ctx context.Context, host string) (string, bool) {
			info, said := castv2.DeviceInfo(ctx, host)
			return info.ID, said
		},
		Again: discover.CastAgain,
		Save:  func(from, to string) bool { return follow.Remember("chromecast", c.Name, from, to) }}
}

// Learn is follow.Known's (device.Recogniser).
func (d *Driver) Learn(ctx context.Context) {
	if d.known != nil {
		d.known.Learn(ctx)
	}
}

// Is is follow.Known's.
func (d *Driver) Is(ctx context.Context, host string) (same, told bool) {
	if d.known != nil {
		return d.known.Is(ctx, host)
	}
	return false, false
}

// SameCard is follow.Known's.
func (d *Driver) SameCard(host string) (same, told bool) {
	if d.known != nil {
		return d.known.SameCard(host)
	}
	return false, false
}

// where is the device's address now (follow.Known.Where).
func (d *Driver) where(ctx context.Context, look bool) (string, error) {
	if d.known == nil {
		return d.host, nil
	}
	return d.known.Where(ctx, look && !d.given)
}

// Info says which device it drives; Host is the address it reaches (CAST_HOST's, if set).
func (d *Driver) Info() device.Info {
	return device.Info{Kind: "chromecast", Name: d.name, Host: d.host}
}

// Host is where the device is now (device.Locator: beam tv host); without an address, beam has said so.
func (d *Driver) Host(ctx context.Context) (string, error) { return d.where(ctx, true) }

// Connect connects to the device and waits for its first status: there's no pairing.
func (d *Driver) Connect(ctx context.Context, mode device.PairMode) (device.Session, error) {
	return d.open(ctx, true)
}

// ConnectForStatus is Connect for what's asked every few seconds: the device isn't looked for.
func (d *Driver) ConnectForStatus(ctx context.Context) (device.Session, error) {
	return d.open(ctx, false)
}

func (d *Driver) open(ctx context.Context, look bool) (device.Session, error) {
	c, host, err := d.dial(ctx, look)
	if err != nil {
		return nil, err
	}
	s := &session{host: host, c: c}
	if d.known != nil && d.known.Moved() {
		s.name = d.name
	}
	return s, nil
}

func (d *Driver) dial(ctx context.Context, look bool) (c *castv2.Conn, host string, err error) {
	if d.host == "" {
		return nil, "", device.Errorf(device.ErrCantDo, "no address set up for the Cast device")
	}
	if host, err = d.where(ctx, look); err != nil {
		return nil, "", err
	}
	if c, err = castv2.Dial(ctx, host); err != nil {
		// chromecast.py's words, whatever went wrong (refused, silent, dropped)
		return nil, "", device.Wrap(device.ErrUnreachable, "can't reach the Cast device at "+host, err)
	}
	return c, host, nil
}

// session is a connection to the device, for one command.
type session struct {
	// What a Cast device can't do at all.
	device.NoKeys
	device.NoApps
	device.NoInputs

	host string
	name string // the TV's in the settings, when it was followed to host: they may still have the old address
	c    *castv2.Conn
}

func (s *session) Close() error { return s.c.Close() }

// level is the device's volume as chromecast.py rounded it: round(level * 100).
func level(st castv2.ReceiverStatus) int { return int(math.RoundToEven(st.Level * 100)) }

// Status is chromecast.py status: the device's own name (eureka_info's, else its
// address), power Active (it answered), the app on it, its volume.
func (s *session) Status(ctx context.Context) (device.Status, error) {
	name := s.host
	if info, ok := castv2.DeviceInfo(ctx, s.host); ok && info.NameKnown {
		name = info.Name
	}
	st := s.c.Receiver()
	app := st.DisplayName
	if app == "" {
		app = "idle"
	}
	return device.Status{Name: name, Power: "Active", App: app,
		Volume:   device.Volume{Level: level(st), Known: true, Muted: st.Muted},
		Answered: device.Answered{Power: true, App: true, Volume: true}}, nil
}

// Power: a Cast device is on while its TV is (answering is all on can check); it can't
// turn off.
func (s *session) Power(ctx context.Context, on bool) error {
	if !on {
		return device.Unsupported("turn off")
	}
	return nil
}

func (s *session) Volume(ctx context.Context) (device.Volume, error) {
	st := s.c.Receiver()
	return device.Volume{Level: level(st), Known: true, Muted: st.Muted}, nil
}

// SetVolume sets a level from 0 to 100, or steps by 5 from the level it has.
func (s *session) SetVolume(ctx context.Context, ch device.VolumeChange) error {
	return s.audioTarget().ChangeVolumeViaAbsolute(ctx, ch, 5, s.policyVolume, func(change device.VolumeChange, cap int, active bool) error {
		if active && change.Step != 0 {
			current, err := s.policyVolume(ctx)
			if err != nil {
				return err
			}
			if !current.Known {
				return device.Wrap(device.ErrCantDo, fmt.Sprintf("volume limit is %d right now; can't safely step an unknown level", cap), device.ErrVolumePolicy)
			}
			change = device.VolumeChange{To: current.Level + 5*change.Step}
		}
		return s.setVolume(ctx, change)
	})
}

func (s *session) setVolume(ctx context.Context, ch device.VolumeChange) error {
	to := ch.To
	if ch.Step != 0 {
		to = level(s.c.Receiver()) + 5*ch.Step
	}
	return setVolume(ctx, s.c, max(0, min(100, to)))
}

// setVolume sets the device's volume to to (0 to 100).
func setVolume(ctx context.Context, c *castv2.Conn, to int) error {
	if _, err := c.SetVolume(ctx, float64(to)/100); err != nil {
		return failed("change its volume", "set volume", err)
	}
	return nil
}

func (s *session) Mute(ctx context.Context, on bool) error {
	return s.audioTarget().MuteVolume(ctx, on, s.policyVolume, func(_ int, _ bool) error {
		return setMuted(ctx, s.c, on)
	})
}

func (s *session) audioTarget() device.AudioTarget {
	var host string
	if s.c != nil {
		if addr := s.c.RemoteAddr(); addr != nil {
			host, _, _ = net.SplitHostPort(addr.String())
		}
	}
	return device.AudioTarget{Output: "tv", Info: device.Info{Kind: "chromecast", Name: s.name, Host: s.host}, LockHost: host,
		ConfirmedName: s.name != ""}
}

func (s *session) policyVolume(ctx context.Context) (device.Volume, error) {
	st, err := s.c.GetStatus(ctx)
	if errors.Is(err, castv2.ErrClosed) {
		return device.Volume{}, device.Wrap(device.ErrUnreachable, "the connection to the Cast device was lost", err)
	}
	if err != nil {
		return device.Volume{}, err
	}
	upper, known := st.UpperVolumePercent()
	return device.Volume{Level: upper, Known: known, Muted: st.Muted}, nil
}

func setMuted(ctx context.Context, c *castv2.Conn, on bool) error {
	if _, err := c.SetMuted(ctx, on); err != nil {
		what := "mute"
		if !on {
			what = "unmute"
		}
		return failed(what, "mute volume", err)
	}
	return nil
}

// failed is a request the device didn't do, as chromecast.py said it: "the Cast device
// didn't <what> (<pychromecast's words>)", request being what pychromecast called it.
func failed(what, request string, err error) error {
	return device.Wrap(kindOf(err), fmt.Sprintf("the Cast device didn't %s (%s)", what, why(request, err)), err)
}

// mediaFailed reports a refusal using only a documented reason or the
// protocol's response type, or says when there is no session to play or pause.
func mediaFailed(c *castv2.Conn, transport, action, request string, err error) error {
	if errors.Is(err, castv2.ErrNoSession) && (action == "play" || action == "pause") {
		// An app that hasn't answered its media status isn't known to be idle.
		_, known := c.Media(transport)
		if c.Err() == nil && (transport == "" || known) {
			return device.Wrap(device.ErrCantDo, "nothing is playing on the Cast device", err)
		}
	}
	var re castv2.RefusedError
	if errors.As(err, &re) {
		return device.Wrap(device.ErrRefused, fmt.Sprintf("the Cast device's app refused to %s (%s)", action, refusal(re)), err)
	}
	return failed(action, request, err)
}

// why is pychromecast's message for a request that failed.
func why(request string, err error) string {
	var te castv2.TimeoutError
	var re castv2.RefusedError
	switch {
	case errors.As(err, &te):
		return fmt.Sprintf("Execution of %s timed out after %v s.", request, seconds(te.After))
	case errors.Is(err, castv2.ErrNoSession):
		return fmt.Sprintf("Failed to execute %s.", request)
	case errors.As(err, &re):
		return re.Error() // Beam's words: the device's reason is its own text (DRIVERS.md)
	case errors.Is(err, castv2.ErrClosed):
		return "the connection to it was lost"
	}
	return err.Error()
}

// seconds is a duration as Python printed a timeout given in seconds: 15, or 0.5.
func seconds(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprint(int(d / time.Second))
	}
	return fmt.Sprint(d.Seconds())
}

func kindOf(err error) error {
	var te castv2.TimeoutError
	if errors.As(err, &te) {
		return device.ErrNoAnswer
	}
	return device.ErrRefused
}

// mediaWait is how long play, pause and stop wait for the app's media status
// (chromecast.py's block_until_active(3)).
var mediaWait = 3 * time.Second

// Media is play, pause or stop on whatever the app on the device plays (its media
// namespace). With no media session, stop has nothing to do, and play and pause say
// nothing is playing. App refusals report a safe reason.
func (s *session) Media(ctx context.Context, action string) error {
	commands := map[string]string{"play": "PLAY", "pause": "PAUSE", "stop": "STOP"}
	command, ok := commands[action]
	if !ok {
		return device.Unsupported(action)
	}
	st := s.c.Receiver()
	if st.TransportID != "" && st.HasNamespace(castv2.NSMedia) {
		wait, cancel := context.WithTimeout(ctx, mediaWait)
		s.c.MediaStatus(wait, st.TransportID) // a session it has comes with the answer
		cancel()
	}
	if ms, _ := s.c.Media(st.TransportID); st.TransportID == "" || !ms.HasSession {
		if action == "stop" {
			return nil // nothing to stop, now that we've asked
		}
		return mediaFailed(s.c, st.TransportID, action, action, castv2.ErrNoSession)
	}
	_, err := s.c.MediaCommand(ctx, st.TransportID, command, nil)
	if err != nil {
		return mediaFailed(s.c, st.TransportID, action, action, err)
	}
	return nil
}

// PlayYouTube plays a YouTube video (a link, or its id) in the device's YouTube app: it
// starts the app if it isn't on, asks it for its lounge screen id (MDX), and has YouTube's
// lounge tell that screen what to play, once, as pychromecast (casttube) did. It prints nothing,
// as chromecast.py didn't.
func (d *Driver) PlayYouTube(ctx context.Context, link string, say func(string)) error {
	vid, err := youtube.ParseID(link)
	if err != nil {
		return device.Wrap(device.ErrCantDo, "", err)
	}
	c, _, err := d.dial(ctx, true)
	if err != nil {
		return err
	}
	defer c.Close()
	return playYouTube(ctx, c, vid, youtube.Start(link))
}

// playYouTube has the YouTube app on c's device play vid from start, in seconds.
func playYouTube(ctx context.Context, c *castv2.Conn, vid string, start int) error {
	didnt := func(why string, err error) error {
		return device.Wrap(device.ErrRefused, "the YouTube app didn't take the video ("+why+")", err)
	}
	st, err := c.Launch(ctx, castv2.YouTubeApp)
	if err != nil {
		return didnt(why("launch app", err), err)
	}
	screen, err := c.ScreenID(ctx, st.TransportID)
	if err != nil {
		if errors.Is(err, castv2.ErrNoScreen) {
			return didnt("it didn't say its screen id", err)
		}
		return didnt(why("get screen id", err), err)
	}
	// Told once, as pychromecast did: it doesn't wait for the app to say it plays
	if err := youtube.PlayOnce(ctx, screen, vid, start); err != nil {
		return didnt(err.Error(), err)
	}
	return nil
}
