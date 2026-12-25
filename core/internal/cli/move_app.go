package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/speaker"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// Waits of a move (vars for the tests).
var (
	moveOpens = 25 * time.Second // for the app, or the video, to be on the second TV
	moveLook  = time.Second      // between two looks at it
)

// movePair are the two TVs of a move. What their commands say goes to words, not to the user.
type movePair struct {
	from, to *command
	words    bytes.Buffer
}

func (b *beam) movePair(from, to string) (*movePair, error) {
	cfg, err := config.Settings()
	if err != nil {
		return nil, err
	}
	_, tvs := config.TVs(cfg)
	m := &movePair{}
	if m.from, err = m.command(b, cfg, from, tvs[from]); err != nil {
		return nil, err
	}
	if m.to, err = m.command(b, cfg, to, tvs[to]); err != nil {
		return nil, err
	}
	for _, key := range []string{"host", "mac"} {
		if a := tvs[from].Value(key); from != to && a != "" && strings.EqualFold(a, tvs[to].Value(key)) {
			return nil, errors.New("both names are the same TV")
		}
	}
	return m, nil
}

func (m *movePair) command(b *beam, cfg *config.Dict, name string, line *config.Dict) (*command, error) {
	if line == nil {
		return nil, fmt.Errorf("no TV is called %s; see: %s tvs", name, naming.Command())
	}
	kind := line.Value("kind")
	if other := config.OtherAddress(kind); other != "" && other != line.Value("host") { // it would be both TVs' address
		return nil, fmt.Errorf("%s says another address than %s's; move goes by the saved TVs, so unset it", config.AddressVariable(kind), name)
	}
	drv, err := device.Open(tvConfig(name, line))
	if err != nil {
		return nil, err
	}
	if s, ok := drv.(device.Supporter); ok {
		if err := s.Supported(); err != nil {
			return nil, err
		}
	}
	quiet := *b
	quiet.settings, quiet.stdout, quiet.stderr = cfg, io.Discard, &m.words
	return &command{beam: &quiet, drv: drv, tv: name, kind: kind}, nil
}

// why is what a command of one of the TVs said last, without its tool's name.
func (m *movePair) why() string {
	lines := strings.Split(strings.TrimSpace(m.words.String()), "\n")
	last := lines[len(lines)-1]
	if _, rest, ok := strings.Cut(last, ": "); ok {
		last = rest
	}
	return cmp.Or(last, "it didn't say why")
}

// session is a connection to a TV that's on. Nothing here turns one on.
func (c *command) session(ctx context.Context) (device.Session, error) {
	s, err := c.openBy(ctx, c.stderr, func(ctx context.Context) (device.Session, error) { return c.drv.Connect(ctx, device.PairNever) })
	if err != nil {
		return nil, fmt.Errorf("%s: %w", c.tv, err)
	}
	st, err := s.Status(ctx)
	if (err == nil || errors.Is(err, device.ErrOff)) && st.Answered.Power && !slices.Contains([]string{"active", "screen off", "on"}, strings.ToLower(st.Power)) {
		s.Close()
		return nil, fmt.Errorf("%s is off; turn it on first", c.tv)
	}
	if err != nil {
		s.Close()
		return nil, fmt.Errorf("%s: %w", c.tv, err)
	}
	return s, nil
}

// openID opens an app by its ID alone: whatever another TV said, it can't be read as a name or a link.
func (c *command) openID(ctx context.Context, id string) error {
	if !c.isAppID(id) {
		return errors.New("that isn't an app's ID")
	}
	if o, ok := c.drv.(device.AppIDOpener); ok {
		if w, ok := c.drv.(device.Prompter); ok {
			w.PromptTo(c.stderr)
		}
		return o.OpenAppID(ctx, id, c.appWithStartupVolume)
	}
	s, err := c.session(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	a := device.App{ID: id, Name: id}
	return c.appWithStartupVolume(ctx, s, a, func(ctx context.Context) error { return s.Launch(ctx, a, nil) })
}

func (c *command) isAppID(id string) bool {
	is := device.About(c.kind).AppID
	return is != nil && is.MatchString(id)
}

// movedApp is an app on the first TV's screen.
type movedApp struct {
	id, name string
	known    *apps.App // nil for one that Rimokon doesn't know
}

func (a movedApp) youtube() bool { return a.known != nil && a.known.Label == "YouTube" }

// is says whether an ID that a TV of this kind gives is the same app's.
func (a movedApp) is(id, kind string) bool {
	return id != "" && (id == a.id || a.known != nil && slices.Contains(a.known.IDs(kind), id))
}

func appOf(kind, id, name string) movedApp {
	a := movedApp{id: id, name: name}
	for i := range apps.Catalog {
		if slices.Contains(apps.Catalog[i].IDs(kind), id) {
			a.known = &apps.Catalog[i]
			a.name = a.known.Label
			return a
		}
	}
	if a.name == "" || a.name == id {
		a.name, _ = apps.ScreenName(id)
	}
	return a
}

// androidInputs are the apps that show an Android TV's tuner and its inputs.
var androidInputs = []string{"com.google.android.tv", "com.android.tv", "com.sony.dtv.tvx", "org.droidtv.playtv", "com.tcl.tv", "com.mediatek.wwtv.tvcenter"}

// movable is the app on the first TV, or why what's there can't be moved.
func (c *command) movable(ctx context.Context, s device.Session) (movedApp, error) {
	about := device.About(c.kind)
	fg, err := s.Foreground(ctx)
	if err != nil {
		return movedApp{}, fmt.Errorf("%s didn't say what's on its screen: %w", c.tv, err)
	}
	id := fg.ID
	if id != "" && !c.isAppID(id) {
		return movedApp{}, fmt.Errorf("what %s says is on its screen isn't an app's ID, so nothing was opened", c.tv)
	}
	name, builtin := apps.ScreenName(id)
	input := strings.HasPrefix(name, "HDMI ") || slices.Contains(about.HDMIApps, id) || strings.HasPrefix(id, "com.webos.app.externalinput")
	switch {
	case input || builtin == "liveTv" || strings.HasPrefix(id, "tvinput.") || slices.Contains(androidInputs, id):
		what := cmp.Or(map[bool]string{true: name}[input], map[bool]string{true: "live TV"}[builtin == "liveTv" || id == "tvinput.dtv"], fg.Name, "one of its inputs")
		return movedApp{}, fmt.Errorf("%s shows %s, which can't be moved: only what's connected to a TV can show there. Pick the input or the channel on the other TV", c.tv, what)
	case builtin == "home" || strings.Contains(id, "launcher") || id == "":
		return movedApp{}, fmt.Errorf("%s shows no app, so there's nothing to move", c.tv)
	case slices.Contains(about.Players, id) || builtin == "casting" || builtin == "screenShare":
		return movedApp{}, fmt.Errorf("%s shows what another program or a phone sent it; move it from there", c.tv)
	case builtin != "":
		return movedApp{}, fmt.Errorf("%s on %s can't be moved", name, c.tv)
	}
	return appOf(c.kind, id, fg.Name), nil
}

// moveApp moves what Rimokon didn't cast: the video in a TV's YouTube app, or another app. The first
// TV is left alone until the second shows it.
func (b *beam) moveApp(ctx context.Context, from, to string, off bool) (string, error) {
	said, err := b.movingApp(ctx, from, to, off)
	if err != nil {
		err = printable{err}
	}
	return speaker.Printable(said), err
}

// printable is an error whose words may be a TV's, for a terminal.
type printable struct{ error }

func (p printable) Error() string { return speaker.Printable(p.error.Error()) }
func (p printable) Unwrap() error { return p.error }

func (b *beam) movingApp(ctx context.Context, from, to string, off bool) (string, error) {
	m, err := b.movePair(from, to)
	if err != nil {
		return "", err
	}
	if on, _ := caster.On(to); on {
		return "", fmt.Errorf("%s already plays a cast; stop it first", to)
	}
	if device.About(m.from.kind).SaysApp {
		s, err := m.from.session(ctx)
		if err != nil {
			return "", err
		}
		defer s.Close()
		app, err := m.from.movable(ctx, s)
		if err != nil {
			return "", err
		}
		if app.youtube() {
			if f, ok := m.from.drv.(device.YouTubeFollower); ok {
				return m.youtube(ctx, f, off)
			}
		}
		return m.app(ctx, s, app, off)
	}
	if f, ok := m.from.drv.(device.YouTubeFollower); ok {
		return m.youtube(ctx, f, off)
	}
	return "", fmt.Errorf("Rimokon casts nothing to %s, and that TV can't say what's on its screen", from)
}

// youtube opens the video that plays in the first TV's YouTube app on the second one, from where it is.
func (m *movePair) youtube(ctx context.Context, f device.YouTubeFollower, off bool) (string, error) {
	from, to := m.from.tv, m.to.tv
	player, ok := m.to.drv.(device.YouTubePlayer)
	if !ok {
		return "", fmt.Errorf("Rimokon can't open YouTube on %s", to)
	}
	app, err := f.FollowYouTube(ctx)
	if err != nil {
		return "", fmt.Errorf("%s: %w", from, err)
	}
	defer app.Close()
	video, err := app.Now(ctx)
	if err != nil {
		return "", fmt.Errorf("%s: %w", from, err)
	}
	switch {
	case video == nil:
		return "", fmt.Errorf("no YouTube video plays on %s", from)
	case video.State == "ad":
		return "", fmt.Errorf("an ad plays on %s; try again after it", from)
	}
	if err := m.free(ctx); err != nil {
		return "", err
	}
	// Setting it up may have taken a while
	if video, err = sameVideo(ctx, app, video.ID); err != nil {
		return "", fmt.Errorf("%s %w", from, err)
	}
	at := int(video.Position / time.Second)
	link := "https://www.youtube.com/watch?" + url.Values{"v": {video.ID}, "t": {fmt.Sprint(at)}}.Encode()
	if err := player.PlayYouTube(ctx, link, func(string) {}); err != nil {
		return "", fmt.Errorf("%s didn't take the video, and %s goes on: %w", to, from, err)
	}
	clock := device.Clock(time.Duration(at) * time.Second)
	plays, err := m.playsYouTube(ctx, video.ID, at)
	if err != nil {
		return "", err
	}
	if !plays {
		return "", fmt.Errorf("the video was opened on %s, but Rimokon couldn't confirm that it plays there from %s, so %s was left as it is. If it does: %s -t '=%s' pause",
			to, clock, from, naming.Command(), from)
	}
	if video, err = sameVideo(ctx, app, video.ID); err != nil {
		return "", fmt.Errorf("the video plays on %s; %s was left alone, as it %w", to, from, err)
	}
	if video.State != "paused" {
		err = app.Pause(ctx)
	}
	return m.done(ctx, fmt.Sprintf("The YouTube video goes on at %s on %s", clock, to), err, off)
}

// sameVideo is where the app is now, in the video that it was in.
func sameVideo(ctx context.Context, app device.YouTubeApp, id string) (*device.Playing, error) {
	now, err := app.Now(ctx)
	if err != nil {
		return nil, fmt.Errorf("didn't say what it plays now: %w", err)
	}
	if now == nil || now.ID != id {
		return nil, errors.New("went on to something else meanwhile")
	}
	return now, nil
}

// free is an error for a second TV that's off, or that says it's playing something.
func (m *movePair) free(ctx context.Context) error {
	s, err := m.to.session(ctx)
	if err != nil {
		return err
	}
	s.Close()
	if p := m.playing(ctx); p != nil && p.State != "paused" {
		return fmt.Errorf("%s already plays something in %s; pause it first", m.to.tv, p.App)
	}
	return nil
}

// playing is what the second TV says it plays: nil for nothing, or when it can't say.
func (m *movePair) playing(ctx context.Context) *device.Playing {
	if k, ok := m.to.drv.(device.Seeker); ok {
		p, _ := k.Playing(ctx)
		return p
	}
	f, ok := m.to.drv.(device.YouTubeFollower)
	if !ok {
		return nil
	}
	if device.About(m.to.kind).SaysApp { // a link shows on the TV: only for the app in front
		s, err := m.to.session(ctx)
		if err != nil {
			return nil
		}
		fg, err := s.Foreground(ctx)
		s.Close()
		if err != nil || !appOf(m.to.kind, fg.ID, "").youtube() {
			return nil
		}
	}
	app, err := f.FollowYouTube(ctx)
	if err != nil {
		return nil
	}
	defer app.Close()
	p, _ := app.Now(ctx)
	return p
}

// playsYouTube waits until the second TV says that it plays the video, from about at. A TV that can't
// say never does.
func (m *movePair) playsYouTube(ctx context.Context, id string, at int) (bool, error) {
	return m.until(ctx, func() bool {
		p := m.playing(ctx)
		if p == nil || p.State != "playing" && p.State != "ad" {
			return false
		}
		if p.ID != "" && p.ID != id || p.ID == "" && !appOf(m.to.kind, p.Package, "").youtube() {
			return false
		}
		where := int(p.Position / time.Second)
		return p.State == "ad" || where >= at-10 && where <= at+int(2*moveOpens/time.Second)
	})
}

// until looks again and again, for moveOpens at most.
func (m *movePair) until(ctx context.Context, is func() bool) (bool, error) {
	if _, can := m.to.drv.(device.Seeker); !can {
		if _, can = m.to.drv.(device.YouTubeFollower); !can && !device.About(m.to.kind).SaysApp {
			return false, nil
		}
	}
	for end := time.Now().Add(moveOpens); ; {
		if is() {
			return true, nil
		}
		if time.Now().After(end) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(moveLook):
		}
	}
}

// app opens the first TV's app on the second one. Which show it's at is known only to the app.
func (m *movePair) app(ctx context.Context, s device.Session, app movedApp, off bool) (string, error) {
	from, to := m.from.tv, m.to.tv
	id, err := m.appThere(ctx, app)
	if err != nil {
		return "", err
	}
	if err := m.free(ctx); err != nil {
		return "", err
	}
	if id != "" {
		err = m.to.openID(ctx, id)
	} else if m.to.app(ctx, []string{app.known.Label}) != 0 { // the driver tries each of its IDs
		err = errors.New(m.why())
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("%s didn't open %s, and %s goes on: %w", to, app.name, from, err)
	}
	opened := false
	if device.About(m.to.kind).SaysApp {
		there, err := m.to.session(ctx)
		if err != nil {
			return "", err
		}
		defer there.Close()
		opened, err = m.until(ctx, func() bool {
			fg, err := there.Foreground(ctx)
			return err == nil && (id != "" && fg.ID == id || app.is(fg.ID, m.to.kind))
		})
		if err != nil {
			return "", err
		}
	}
	if !opened {
		return "", fmt.Errorf("%s was asked to open %s but didn't say that it's on its screen, so %s was left as it is. If it is: %s -t '=%s' pause",
			to, app.name, from, naming.Command(), from)
	}
	if fg, err := s.Foreground(ctx); err != nil || fg.ID != app.id {
		return "", fmt.Errorf("%s is open on %s; %s was left alone, as something else is on its screen now", app.name, to, from)
	}
	err = device.Unsupported("pause")
	if k, ok := s.(device.MediaKeys); ok {
		err = k.Media(ctx, "pause")
	}
	said := fmt.Sprintf("%s is open on %s. Find the show in its own list of what to continue watching", app.name, to)
	if app.youtube() {
		said = fmt.Sprintf("YouTube is open on %s, but %s didn't say which video it's at. Find it in YouTube's history", to, from)
	}
	return m.done(ctx, said, err, off)
}

// appThere is the app's ID on the second TV, or an error when it hasn't got it: "" for one that Rimokon
// knows by several, which that TV doesn't say it has.
func (m *movePair) appThere(ctx context.Context, app movedApp) (string, error) {
	about := device.About(m.to.kind)
	if !about.OpensApps {
		return "", fmt.Errorf("Rimokon can't open apps on %s, so %s can't move there", m.to.tv, app.name)
	}
	var ids []string
	if app.known != nil {
		ids = app.known.IDs(m.to.kind)
	}
	if m.from.kind == m.to.kind {
		ids = append([]string{app.id}, ids...)
	}
	hasnt := fmt.Errorf("%s hasn't got %s", m.to.tv, app.name)
	if !about.ListsApps {
		if len(ids) == 0 {
			return "", fmt.Errorf("Rimokon doesn't know %s on a TV like %s", app.name, m.to.tv)
		}
		return ids[0], nil
	}
	s, err := m.to.session(ctx)
	if err != nil {
		return "", err
	}
	defer s.Close()
	list, err := s.Apps(ctx)
	if errors.Is(err, device.ErrUnsupported) {
		if len(ids) == 0 {
			return "", hasnt
		}
		if app.known != nil {
			return "", nil
		}
		return ids[0], nil
	}
	if err != nil {
		return "", fmt.Errorf("%s didn't list its apps: %w", m.to.tv, err)
	}
	listed := []apps.Listed{}
	for _, a := range list {
		listed = append(listed, apps.Listed{ID: a.ID, Name: a.Name})
	}
	hit, ok := apps.Match(app.name, listed, ids)
	if !ok {
		return "", hasnt
	}
	return hit.ID, nil
}

// done is what's said once the second TV has it: the first one is paused (paused is why it isn't), and
// off when that was asked for.
func (m *movePair) done(ctx context.Context, said string, paused error, off bool) (string, error) {
	from := m.from.tv
	if off {
		if m.from.off(ctx) != 0 {
			return "", fmt.Errorf("%s. But %s didn't turn off: %s", said, from, m.why())
		}
		return fmt.Sprintf("%s. %s is off.", said, from), nil
	}
	if paused != nil {
		return "", fmt.Errorf("%s. But %s may go on, as it didn't pause: %w", said, from, paused)
	}
	return fmt.Sprintf("%s. %s is paused.", said, from), nil
}

// movedCast is what's said once a cast has moved (said), with the first TV off when that was asked for.
func (b *beam) movedCast(ctx context.Context, from, said string, off bool) (string, error) {
	if !off {
		return said, nil
	}
	m, err := b.movePair(from, from)
	if err != nil {
		return "", fmt.Errorf("%s But %s didn't turn off: %w", said, from, err)
	}
	if m.from.off(ctx) != 0 {
		return "", fmt.Errorf("%s But %s didn't turn off: %s", said, from, m.why())
	}
	return fmt.Sprintf("%s %s is off.", said, from), nil
}

// turnsOff is an error for a TV that Rimokon can't turn off: said before anything is moved.
func (b *beam) turnsOff(tv string) error {
	m, err := b.movePair(tv, tv)
	if err == nil && !device.About(m.from.kind).Remote {
		err = fmt.Errorf("Rimokon can't turn %s off; move without --off", tv)
	}
	return err
}
