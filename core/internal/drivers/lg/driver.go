package lg

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	"github.com/eyadsibai/rimokon/core/internal/shared/image"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/shows"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
)

func init() {
	device.Register("lg", device.Kind{New: New, PairWords: pairWords, Searched: true, WakeOnLAN: true, Activities: true,
		Ports: []int{3001, 3000}, LatePlayer: true,
		Name: "LG webOS", SetupWords: "LG webOS: full control", Key: clientKey, Moonlight: moonlightID,
		Remote: true, MediaKeys: true, OpensApps: true, AppID: appID, ListsApps: true, SaysApp: true, TypesText: true, QuickPipe: true,
		YouTube: true, TitleLink: canLinkTitle, YouTubeSearch: true, Messages: true, Alerts: true, DevMode: true,
		Players:  []string{"com.webos.app.mediaplayer", "com.webos.app.mediadiscovery", "com.webos.app.photovideo"},
		HDMIApps: []string{"com.webos.app.hdmi1", "com.webos.app.hdmi2", "com.webos.app.hdmi3", "com.webos.app.hdmi4"}})
}

// appID is what webOS takes for an app's ID, in the store's and in its own.
var appID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// Driver is an LG webOS TV, as set up (or, with none set up, the one LGTV_HOST or mDNS
// finds).
type Driver struct {
	conf tvConf
	info device.Info
	port string // the TV's TLS port: 3001 (tests change it)
	// Stderr is where the pairing prompt's "Accept the pairing prompt on the TV..." goes.
	Stderr io.Writer
}

// New is the driver for an LG TV as set up. A Config of another kind (or none) is an LG
// TV that isn't set up: LGTV_HOST or mDNS finds it.
func New(c device.Config) device.Driver {
	port := "3001"
	if demo := demomode.Active(); demo != nil {
		port = fmt.Sprint(demo.Endpoints().LGTLS.Port())
	}
	return &Driver{conf: confOf(c), info: device.Info{Kind: "lg", Name: c.Name, Host: c.Host}, port: port}
}

// Info says which TV this is.
func (d *Driver) Info() device.Info { return d.info }

// WakeTarget binds an automatic wake to a status snapshot. The fingerprint
// contains only the receiver identity and wake configuration, with no raw
// addresses or credentials passed back in command arguments.
func (d *Driver) WakeTarget(endpoint string) string {
	effective := override()
	if effective == "" {
		effective = d.conf.host
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{d.conf.name, d.conf.host, effective, d.conf.mac, d.port, endpoint}, "\x00"))))
}

// PromptTo says where the pairing prompt goes (device.Prompter).
func (d *Driver) PromptTo(w io.Writer) { d.Stderr = w }

// Wake sends the Wake-on-LAN packet saved for the TV: a TV that's off doesn't answer
// SSAP, so turning it on needs no session.
// A TV in Screen Off answers, and the packet wouldn't light its panel (#131), so Wake
// first turns such a TV's screen on, and then sends no packet, as lgtv on does.
func (d *Driver) Wake(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !d.conf.elsewhere() && d.conf.mac != "" && d.lightScreen(ctx) {
		return screenLit, nil
	}
	if err := ctx.Err(); err != nil {
		return "", err // cancellation during the screen probe must not wake the TV
	}
	return d.conf.wake()
}

const screenLit = "the screen was off: turned it on"

// lightScreen turns on the screen of a TV that answers in Screen Off: false when it
// doesn't answer at once (2 s to connect, 6 s in all, or ctx's end), isn't paired, or
// isn't in Screen Off. Like peekForeground, it doesn't connect without a key the TV took
// in the last week, or with one it has refused (keyRecentlyTaken). A saved key the TV has
// forgotten since makes it show its pairing prompt that once; register(true) hangs up at the
// TV's first word rather than wait for it (SSAP can't check a key otherwise).
func (d *Driver) lightScreen(ctx context.Context) bool {
	if d.conf.host == "" {
		return false
	}
	if keyfile, err := d.conf.keyFile(); err != nil {
		return false
	} else if !keyRecentlyTaken(keyfile, d.conf.host) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	tv := &TV{conf: d.conf, host: d.conf.host, port: d.port, say: io.Discard}
	var mu sync.Mutex
	gaveUp, open := false, false
	done := make(chan bool, 1)
	go func() {
		if err := tv.connect(2 * time.Second); err != nil {
			done <- false
			return
		}
		mu.Lock()
		if gaveUp {
			mu.Unlock()
			tv.ws.Abort()
			return
		}
		open = true
		mu.Unlock()
		defer tv.close()
		if err := tv.register(context.WithoutCancel(ctx), true); err != nil {
			done <- false
			return
		}
		p, err := tv.callWait("ssap://com.webos.service.tvpower/power/getPowerState", nil, 2*time.Second)
		if err != nil || py.Str(p.Get("state")) != "Screen Off" {
			done <- false
			return
		}
		done <- setScreen(tv, true) == nil
	}()
	select {
	case ok := <-done:
		return ok
	case <-ctx.Done():
		mu.Lock()
		gaveUp = true
		if open {
			tv.ws.Abort() // what the goroutine waits on fails, and it ends
		}
		mu.Unlock()
		return false
	}
}

// Host is the TV's address as a connection finds it (beam tv host): LGTV_HOST, else the
// configured one if it answers, or a matching TV found by mDNS.
func (d *Driver) Host(ctx context.Context) (string, error) { return d.conf.findHost() }

// Off says the TV set up (or LGTV_HOST) doesn't take a connection on its port (the one
// Connect uses) within 0.7 s.
func (d *Driver) Off(ctx context.Context) bool { return d.conf.off(d.port) }

// Connect finds the TV, connects and pairs (PairIfNeeded may prompt on the TV).
func (d *Driver) Connect(ctx context.Context, mode device.PairMode) (device.Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var session device.Session
	err := d.conf.withHost(ctx, func(host string) error {
		var err error
		session, err = d.connectAt(ctx, host, mode)
		return err
	})
	return session, err
}

func (d *Driver) connectAt(ctx context.Context, host string, mode device.PairMode) (device.Session, error) {
	tv := &TV{began: time.Now(), conf: d.conf, host: host, port: d.port, forcePair: mode == device.PairAgain, say: d.Stderr}
	tv.audioSettings.Prime()
	if mode == device.PairNever {
		if err := tv.connectWithin(ctx, 14*time.Second); err != nil {
			return nil, device.Wrap(device.ErrUnreachable, "", err)
		}
		if err := tv.registerWithin(ctx, true); err != nil {
			tv.close()
			if errors.Is(err, errNotPaired) {
				return nil, device.Wrap(device.ErrNotPaired, "", err)
			}
			return nil, err
		}
		return &session{tv: tv}, nil
	}
	if err := tv.dial(ctx); err != nil {
		return nil, err
	}
	return &session{tv: tv}, nil
}

// session is a connection to the TV, and the pointer socket once a key has needed it.
type session struct {
	tv   *TV
	sock *ws.Conn
}

// typed is a request's failure as a device error, saying what lgtv says after
// "<command> failed: ".
func typed(err error) error {
	if why, lost := keypress.TextLostWith(err); lost {
		return keypress.Ended(typed(why), true)
	}
	var te tvError
	var lost errLost
	switch {
	case err == nil:
		return nil
	case errors.As(err, &te):
		return device.Wrap(device.ErrRefused, te.text, err)
	case errors.Is(err, errNoAnswer):
		return device.Wrap(device.ErrNoAnswer, "the TV didn't answer", err)
	case errors.As(err, &lost):
		return device.Wrap(device.ErrUnreachable, "lost the connection to the TV", err)
	}
	var gone errTVGone
	if errors.As(err, &gone) {
		return device.Wrap(device.ErrUnreachable, gone.Error(), err)
	}
	return err
}

func (s *session) call(uri string, payload any) (*py.Object, error) {
	p, err := s.tv.call(uri, payload)
	return p, typed(err)
}

// Status is the power state (left out when the TV won't say), the app on screen and
// the volume, asked in that order.
func (s *session) Status(ctx context.Context) (device.Status, error) {
	var st device.Status
	p, err := s.tv.call("ssap://com.webos.service.tvpower/power/getPowerState", nil)
	var te tvError
	switch {
	case err == nil:
		st.Answered.Power = true
		if p.Has("state") {
			st.Power = py.Str(p.Get("state"))
		}
	case !errors.As(err, &te): // a refusal leaves the power out; anything else fails
		return st, typed(err)
	}
	app, err := s.call("ssap://com.webos.applicationManager/getForegroundAppInfo", nil)
	if err != nil {
		return st, err
	}
	st.Answered.App = true
	if py.Truthy(app.Get("appId")) {
		st.App = py.Str(app.Get("appId"))
	}
	if st.Volume, err = s.Volume(ctx); err != nil {
		return st, err
	}
	st.Answered.Volume = true
	return st, nil
}

// Screen turns the panel off, the sound playing on, or back on (beam tv screen off|on).
func (s *session) Screen(ctx context.Context, on bool) error { return typed(setScreen(s.tv, on)) }

// Power turns the TV off, or on: a TV that answers is on already, but its screen may be
// off, so on sends the wake packet as lgtv on does.
func (s *session) Power(ctx context.Context, on bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if on {
		_, err := s.tv.conf.wake()
		return err
	}
	_, err := s.call("ssap://system/turnOff", nil)
	return err
}

// Volume is the TV's volume and whether it's muted, from getVolume's answer (newer
// firmware puts it in volumeStatus).
func (s *session) Volume(ctx context.Context) (device.Volume, error) {
	return s.volume(15 * time.Second)
}

// volume is Volume, waiting up to wait for the answer.
func (s *session) volume(wait time.Duration) (device.Volume, error) {
	vol, _, err := s.volumeState(context.Background(), wait)
	return vol, err
}

// volumeState also reports whether the TV explicitly answered its mute state.
func (s *session) volumeState(ctx context.Context, wait time.Duration) (device.Volume, bool, error) {
	v, err := s.tv.callWithin(ctx, "ssap://audio/getVolume", nil, wait)
	err = typed(err)
	if err != nil {
		return device.Volume{}, false, err
	}
	return volumeStateOf(v)
}

// volumeOf reads getVolume's answer, a reply or what its subscribers hear: the level and
// whether it's muted, in volumeStatus (webOS 5 and later) or at the top (before). A level
// that isn't a whole number from 0 to 100 isn't known.
func volumeOf(v *py.Object) (device.Volume, error) {
	vol, _, err := volumeStateOf(v)
	return vol, err
}

func volumeStateOf(v *py.Object) (device.Volume, bool, error) {
	st := v
	if v.Has("volumeStatus") {
		if st = py.AsObject(v.Get("volumeStatus")); st == nil {
			return device.Volume{}, false, fmt.Errorf("the TV's volumeStatus isn't an object")
		}
	}
	var muted any
	if st.Has("muteStatus") {
		muted = st.Get("muteStatus")
	} else if st.Has("muted") {
		muted = st.Get("muted")
	}
	vol := device.Volume{Muted: py.Truthy(muted)}
	if n, ok := st.Get("volume").(py.Number); ok {
		if level, isInt := pyInt(string(n)); isInt && level >= 0 && level <= 100 {
			vol.Level, vol.Known = level, true
		}
	}
	_, muteKnown := muted.(bool)
	return vol, muteKnown, nil
}

// ObservedMute distinguishes a missing answer from a confirmed unmute.
func (s *session) ObservedMute(ctx context.Context) (bool, error) {
	v, answered, err := s.volumeState(ctx, 4*time.Second)
	if err == nil && !answered {
		return false, errors.New("the TV did not report mute")
	}
	return v.Muted, err
}

// SetVolume sets the level, or steps it up or down one.
func (s *session) SetVolume(ctx context.Context, c device.VolumeChange) error {
	return s.AudioDestination().ChangeVolume(ctx, c, 1, s.policyVolume, func(ch device.VolumeChange, _ int, _ bool) error {
		return s.setVolume(ctx, ch)
	})
}

func (s *session) setVolume(ctx context.Context, c device.VolumeChange) error {
	switch {
	case c.Step > 0:
		return s.audioWrite(ctx, "ssap://audio/volumeUp", nil, nil)
	case c.Step < 0:
		return s.audioWrite(ctx, "ssap://audio/volumeDown", nil, nil)
	default:
		return s.audioWrite(ctx, "ssap://audio/setVolume", map[string]any{"volume": max(0, min(100, c.To))}, nil)
	}
}

// muteConfirm is how long Mute waits for the TV to say it took the change; lockWait how
// long it waits its turn before going ahead anyway.
var muteConfirm, lockWait = 3 * time.Second, 10 * time.Second

// Mute mutes or unmutes. A TV answers setMute before it has taken the change, so a mute
// and an unmute straight after it could land in the wrong order and leave it muted
// (#132). So Mute sends it once accepted (a second accepted ask could land after the next command) and
// reads the state back, each read up to a second, until the TV reports the change or
// muteConfirm is up; and takes turns with other beam processes (lg-<host>.lock), where
// the last one asked wins: one that finds a later request
// (lg-<host>.want) when its turn comes leaves the TV to it.
func (s *session) Mute(ctx context.Context, on bool) error {
	target := s.AudioDestination()
	want := s.muteIntentFile()
	var n int64
	var reservation config.WantReservation
	if on {
		// A safe explicit mute must be visible even before the policy lock
		// is available, so it can supersede a refused unmute's retry.
		n = config.Want(want, "mute")
	} else {
		// Preserve request order, without canceling any admitted action
		// until this potentially unsafe unmute is authorized.
		reservation = config.ReserveWant(want)
	}
	return target.MuteVolume(ctx, on, s.policyVolume, func(_ int, _ bool) error {
		protectMute := false
		if !on {
			settings, err := target.SettingsSnapshot()
			if err != nil {
				return err
			}
			protectMute = device.Limited(ctx, settings)
			var admitted bool
			n, admitted, err = admitMute(want, "unmute", reservation, protectMute)
			if err != nil {
				return err
			}
			if !admitted {
				return nil
			}
		}
		return s.mute(ctx, on, want, n, protectMute)
	})
}

func (s *session) muteIntentFile() string {
	host := s.tv.host
	target := s.AudioDestination()
	if settings, err := target.SettingsSnapshot(); err == nil && settings.VolumeLimits() != nil {
		// Safe mute may proceed when the output policy lock is held. All
		// aliases must then preserve the same request order as well.
		if addr, err := netip.ParseAddr(target.LockHost); err == nil {
			host = addr.Unmap().String()
		}
	}
	return "lg-" + host + ".want"
}

func muteOrderBusy(err error) error {
	return device.Wrap(device.ErrCantDo, "mute ordering lock is busy; try again", errors.Join(device.ErrVolumePolicy, err))
}

func admitMute(want, what string, reservation config.WantReservation, protectMute bool) (int64, bool, error) {
	n, admitted, err := config.AdmitWant(want, what, reservation, protectMute)
	if err != nil {
		err = muteOrderBusy(err)
	}
	return n, admitted, err
}

func (s *session) mute(ctx context.Context, on bool, want string, n int64, protectMute bool) error {
	wait, cancel := context.WithTimeout(ctx, lockWait)
	lock := strings.TrimSuffix(want, ".want") + ".lock"
	unlock, err := config.LockState(wait, lock)
	cancel()
	if err != nil {
		debug(fmt.Sprintf("couldn't lock %s: %v", lock, err))
	} else {
		defer unlock()
	}
	// A direct mute can still be sent if ordering is unavailable. For
	// unmute, active contention means a newer mute may be admitting.
	var orderingErr error
	superseded := func() bool {
		newer, err := config.CheckAskedSince(want, n, protectMute)
		if !on && errors.Is(err, config.ErrWantBusy) {
			orderingErr = muteOrderBusy(err)
			return true
		}
		return newer
	}
	if superseded() {
		return orderingErr // a known later request speaks for both
	}
	// Refused after a wake, and replaced while it waited to retry, it wasn't taken:
	// device.ErrSuperseded, which beam says and exits 1 for
	err = s.audioWrite(ctx, "ssap://audio/setMute", map[string]any{"mute": on}, superseded)
	if orderingErr != nil {
		return orderingErr
	}
	if err != nil {
		return err
	}
	// Sent: while this was the last one asked, the TV ends as it said, so a command that
	// waited before it leaves the TV be, even once this one has gone
	config.Settled(want, n)
	end := time.Now().Add(muteConfirm)
	for {
		left := time.Until(end)
		if left <= 0 {
			return device.ErrUnconfirmed
		}
		v, err := s.volume(min(time.Second, left))
		if err != nil {
			debug(fmt.Sprintf("reading the mute back: %v", err))
			return device.ErrUnconfirmed // refused, no answer, the connection gone: no way to tell
		}
		if v.Muted == on {
			return nil
		}
		t := time.NewTimer(min(100*time.Millisecond, time.Until(end)))
		select {
		case <-ctx.Done():
			t.Stop()
			return device.ErrUnconfirmed
		case <-t.C:
		}
	}
}

// Key presses a remote key on the pointer socket, which the session opens for its first
// key and keeps for the rest. The name goes to webOS as it is (uppercased): LG's names
// are the shared vocabulary's (UP, ENTER, VOLUMEUP, ...).
func (s *session) Key(ctx context.Context, key device.Key) error {
	name := strings.ToUpper(string(key))
	return s.policyKey(ctx, name, nil, func() error {
		return s.rawKey(ctx, name)
	})
}

func (s *session) rawKey(ctx context.Context, name string) error {
	if s.sock == nil {
		sock, err := s.tv.buttonsCtx(ctx)
		if err != nil {
			return typed(err)
		}
		s.sock = sock
	}
	if err := keypress.Once(ctx, s.sock.NetConn()); err != nil {
		return err
	}
	if err := press(s.sock, name); err != nil {
		return typed(errLost{err})
	}
	return typed(keypress.Arrived(ctx, s.sock.NetConn()))
}

// Apps are the TV's launch points, by title.
func (s *session) Apps(ctx context.Context) ([]device.App, error) {
	apps, err := listApps(ctx, s.tv)
	if err != nil {
		return nil, typed(err)
	}
	out := make([]device.App, 0, len(apps))
	for _, a := range apps {
		out = append(out, device.App{ID: a.id, Name: a.title})
	}
	return out, nil
}

// Launch opens an app (with params, if any), noting what was on screen for close.
func (s *session) Launch(ctx context.Context, app device.App, params device.Params) error {
	return s.launchWithContent(ctx, app, params, "")
}

func canLinkTitle(t shows.Title) bool {
	kind, _ := t.Parts()
	return t.Service == "Netflix" && kind == "movie"
}

// OpenShow follows Connect SDK's WebOSTVService.launchNetflix. Its movie
// catalogue identifier is a literal string for the app, never fetched.
func (s *session) OpenShow(ctx context.Context, t shows.Title) error {
	if !t.Valid() || !canLinkTitle(t) {
		return device.Unsupported("open that title")
	}
	_, id := t.Parts()
	const prefix = "m=http%3A%2F%2Fapi.netflix.com%2Fcatalog%2Ftitles%2Fmovies%2F"
	content := prefix + id + "&source_type=4"
	return s.launchWithContent(ctx, device.App{ID: "netflix", Name: t.Service}, device.Params{"contentId": content}, content)
}

func (s *session) launchWithContent(ctx context.Context, app device.App, params device.Params, content string) error {
	before, err := foregroundOrBlank(s.tv, 2*time.Second)
	if err != nil {
		return typed(err)
	}
	if ctx.Err() != nil { // given up on: it mustn't open over what's asked of the TV next
		return ctx.Err()
	}
	payload := map[string]any{"id": app.ID}
	if content != "" {
		payload["contentId"] = content
	}
	if len(params) > 0 {
		payload["params"] = map[string]any(params)
	}
	r, err := s.call("ssap://system.launcher/launch", payload)
	if err != nil {
		return err
	}
	opened := app.ID
	if py.Truthy(r.Get("id")) {
		opened = py.Str(r.Get("id"))
	}
	noteLaunch(s.tv.conf, opened, before)
	return nil
}

// Quit closes an app (over DIAL when the TV won't let SSAP close what DIAL launched:
// closeApp). Going back to what was on before it is beam close's (the previous store),
// not the TV's.
func (s *session) Quit(ctx context.Context, app device.App) error {
	return typed(closeApp(s.tv, app.ID))
}

// Foreground is the app on screen, by its id ("" when the TV doesn't say). It waits for
// the TV's answer until ctx's deadline, if that's sooner than a request's 15 s.
func (s *session) Foreground(ctx context.Context) (device.App, error) {
	wait := 15 * time.Second
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) < wait {
		wait = max(time.Until(dl), time.Millisecond)
	}
	p, err := s.tv.callWait("ssap://com.webos.applicationManager/getForegroundAppInfo", nil, wait)
	if err != nil {
		return device.App{}, typed(err)
	}
	if p.Has("appId") {
		return device.App{ID: py.Str(p.Get("appId"))}, nil
	}
	return device.App{}, nil
}

// Recall forgets and returns what was on screen before app was opened with Launch, for
// beam close to go back to: "" when nothing was noted, the note is over 12 hours old, or
// it was the Home screen (where webOS goes by itself).
func (s *session) Recall(app device.App) string {
	if prev := takePrevious(s.tv.conf, app.ID); prev != homeApp {
		return prev
	}
	return ""
}

// Reopen opens an app or input again, noting nothing (beam close going back).
func (s *session) Reopen(ctx context.Context, id string) error {
	_, err := s.call("ssap://system.launcher/launch", map[string]any{"id": id})
	return err
}

// AppLabel is how to name an app or input to the user: HDMI N for an input, the title
// the TV lists it under, Live TV or Home, or else its id.
func (s *session) AppLabel(id string, apps []device.App) string {
	list := make([]app, 0, len(apps))
	for _, a := range apps {
		list = append(list, app{a.ID, a.Name})
	}
	return appLabel(id, list)
}

// Inputs are the TV's external inputs.
func (s *session) Inputs(ctx context.Context) ([]device.Input, error) {
	p, err := s.call("ssap://tv/getExternalInputList", nil)
	if err != nil {
		return nil, err
	}
	var out []device.Input
	if list, ok := p.Get("devices").([]any); ok {
		for _, d := range list {
			if o := py.AsObject(d); o != nil {
				out = append(out, device.Input{ID: py.Str(o.Get("id")), Label: strOr(o, "label", ""), Connected: inputConnected(o)})
			}
		}
	}
	return out, nil
}

// SetInput switches to an input.
func (s *session) SetInput(ctx context.Context, in device.Input) error {
	_, err := s.call("ssap://tv/switchInput", map[string]any{"inputId": in.ID})
	return err
}

// Open opens a link in the TV's web browser, noting what was on screen for close.
func (s *session) Open(ctx context.Context, url string) error {
	before, err := foregroundOrBlank(s.tv, 2*time.Second)
	if err != nil {
		return typed(err)
	}
	r, err := s.call("ssap://system.launcher/open", map[string]any{"target": url})
	if err != nil {
		return err
	}
	if py.Truthy(r.Get("id")) { // the browser, usually
		noteLaunch(s.tv.conf, py.Str(r.Get("id")), before)
	}
	return nil
}

// KeyboardOpen says whether the webOS system keyboard has focus, asked within 0.8 s:
// apps that draw their own letter grid (Plex, YouTube, ...) don't open it.
func (s *session) KeyboardOpen(ctx context.Context) (bool, error) {
	open, err := tvKeyboardOpen(s.tv)
	return open, typed(err)
}

// Type types into the TV's system keyboard, then presses its Enter.
func (s *session) Type(ctx context.Context, text string, enter bool) error {
	if text != "" {
		if _, err := s.call("ssap://com.webos.service.ime/insertText", map[string]any{"text": text, "replace": 0}); err != nil {
			return err
		}
	}
	if enter {
		_, err := s.call("ssap://com.webos.service.ime/sendEnterKey", nil)
		return err
	}
	return nil
}

// GridType types on the letter grid of Plex, Prime Video or Shahid (grid_type.go), when one
// of them is on screen: with replace, the search box is cleared first.
func (s *session) GridType(ctx context.Context, text string, replace bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fg, err := foregroundApp(s.tv)
	if err != nil {
		return typed(err)
	}
	if gridApp(fg) == nil {
		var titles []string
		for _, g := range gridApps {
			titles = append(titles, g.title)
		}
		if fg == "" {
			fg = "none"
		}
		return fmt.Errorf("the app on screen (%s) isn't one whose letter grid I know: %s", fg, strings.Join(titles, ", "))
	}
	if s.sock == nil {
		sock, err := s.tv.buttons()
		if err != nil {
			return typed(err)
		}
		s.sock = sock
	}
	var ops []op
	if replace {
		ops = append(ops, op{kind: "clear"})
	}
	units := gridUnits(append(ops, op{kind: "text", text: text}))
	msg, err := gridType(ctx, tvCaller(s.tv), s.sock, fg, &units, nil)
	if err != nil {
		return typed(err)
	}
	if msg != "" {
		return errors.New(msg)
	}
	return nil
}

// Media presses a media control: play, pause, stop, ff or rew.
func (s *session) Media(ctx context.Context, action string) error {
	uri, ok := media[action]
	if !ok {
		return device.Errorf(device.ErrCantDo, "no media control called "+action)
	}
	return s.tv.link.Send(ctx, func() error {
		_, err := s.call("ssap://media.controls/"+uri, nil)
		return err
	})
}

// Shot is a picture of the TV's screen: the file it sent (a JPEG), and its pixels. A
// failed capture or fetch is tried once more.
func (s *session) Shot(ctx context.Context) (*image.Shot, error) {
	shot, err := tvScreenshot(tvCaller(s.tv))
	var ke keyError
	if errors.As(err, &ke) { // the TV answered without the picture
		return nil, device.Wrap(device.ErrRefused, ke.Error(), err)
	}
	return shot, typed(err)
}

// Pipe is beam pipe on this connection (pipe.go): the bar's live connection.
func (s *session) Pipe(ctx context.Context, in <-chan keypress.Line, out io.Writer) error {
	return typed(runPipe(ctx, s.tv, in, out, false))
}

func (s *session) ConnectedEndpoint() string {
	if s.tv.ws != nil {
		if addr := s.tv.ws.RemoteAddr(); addr != nil {
			return addr.String()
		}
	}
	return ""
}

func (s *session) PipeWithWakeOnOpen(ctx context.Context, in <-chan keypress.Line, out io.Writer) error {
	return typed(runPipe(ctx, s.tv, in, out, true))
}

// Remote is beam remote on this connection (remote.go): the remote in a terminal.
func (s *session) Remote(ctx context.Context, term *os.File, out io.Writer) error {
	return typed(runRemote(ctx, s.tv, term, out))
}

// Close ends the connection (and the pointer socket, if a key opened it).
func (s *session) Close() error {
	if s.sock != nil {
		closeSock(s.sock)
		s.sock = nil
	}
	s.tv.close()
	return nil
}
