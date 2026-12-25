package androidtv

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
	"github.com/eyadsibai/rimokon/core/internal/shared/shows"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
	"github.com/eyadsibai/rimokon/core/internal/shared/wol"
	"github.com/eyadsibai/rimokon/core/internal/shared/youtube"
)

// Apps, links and YouTube go to the TV as app links: a package as the Play Store's
// market://launch?id=<package>, which opens it; any other link as it is. The TV says
// nothing when it opens one, and an error when it can't: so each waits a moment for that.

// marketLaunch opens a package (androidtvremote2 puts it before anything with no scheme).
const marketLaunch = "market://launch?id="

// refusalChecks is how many times a launch looks for the TV's refusal, pollEvery apart:
// androidtv's second of them, and once more as it closed.
const refusalChecks = 21

// findApp is the app the user's words name: an exact known app, then a
// unique substring of a displayed name, then a literal package or link.
// Other name spellings and unique prefixes (any case, spaces aside) still
// work. Its Name is how a failure names it: "" for the package itself,
// "the link" for a link, which may carry a token.
func (d *Driver) findApp(words []string) (device.App, error) {
	name := strings.Join(words, " ")
	lower := textfmt.Lower(name)
	want := strings.ReplaceAll(lower, " ", "")
	link := hasScheme(name)
	literal := packageRe.MatchString(name) || link
	known := apps.Known("androidtv")
	found := apps.Find(name)
	if a := found; a != nil && a.AndroidTV != "" {
		// An exact displayed name or ID can match, but normalizing
		// punctuation must not turn Prime.Video into Prime Video.
		if a.AndroidTV == name || slices.Contains(a.LG, name) || slices.Contains(a.Samsung, name) ||
			slices.ContainsFunc(a.Names(), func(n string) bool { return strings.EqualFold(n, name) }) {
			return device.App{ID: a.AndroidTV}, nil
		}
	}
	if lower != "" {
		var matches []string
		for _, a := range known {
			if strings.Contains(textfmt.Lower(a.Label), lower) {
				matches = append(matches, a.AndroidTV)
			}
		}
		if len(matches) == 1 {
			return device.App{ID: matches[0]}, nil
		}
	}
	if !literal {
		if found != nil && found.AndroidTV != "" {
			return device.App{ID: found.AndroidTV}, nil
		}
		var starts []string
		for _, a := range known {
			if strings.HasPrefix(strings.ReplaceAll(textfmt.Lower(a.Label), " ", ""), want) {
				starts = append(starts, a.AndroidTV)
			}
		}
		if len(starts) == 1 {
			return device.App{ID: starts[0]}, nil
		}
	}
	if literal || strings.Contains(name, ".") || strings.Contains(name, ":") {
		a := device.App{ID: name}
		if link { // spotify:track:... too, not only https://...
			a.Name = "the link"
		}
		return a, nil
	}
	return device.App{}, device.Errorf(device.ErrCantDo, fmt.Sprintf("no app called %s that Rimokon knows; "+
		"give its package name (e.g. com.example.app; see: %s), or set up network debugging "+
		"(%s) so any installed app opens by name", textfmt.Repr(name), d.beam("tv apps"), d.beam("tv adb setup")))
}

// hasScheme says whether a link starts with a URL scheme, as urlparse finds one: a letter,
// then letters, digits, +, - or ., then a colon. It leaves out what urlparse does: spaces
// and control characters before the link, and tabs and line ends anywhere.
func hasScheme(link string) bool {
	link = strings.TrimLeftFunc(link, func(r rune) bool { return r <= ' ' })
	link = strings.NewReplacer("\t", "", "\r", "", "\n", "").Replace(link)
	i := strings.IndexByte(link, ':')
	if i <= 0 || !(link[0] >= 'a' && link[0] <= 'z' || link[0] >= 'A' && link[0] <= 'Z') {
		return false
	}
	for _, c := range []byte(link[:i]) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

// launch opens an app (a package) or a link, and fails as androidtv did when the TV says
// it can't: naming what, or else the link itself (a package's name). fallback, when there is
// one, is tried first then; an adb that can't open it either leaves the remote's failure.
func (s *session) launch(ctx context.Context, link, what string, fallback func() error) error {
	s.ev.mu.Lock()
	s.ev.refused, s.ev.errs = 0, nil // what it said before this launch isn't this launch's
	s.ev.mu.Unlock()
	full := link
	if !hasScheme(link) {
		full = marketLaunch + link
	}
	if err := s.r.LaunchApp(full); err != nil {
		return s.lost(err)
	}
	for range refusalChecks {
		sleep(ctx, pollEvery)
		s.ev.mu.Lock()
		refused := s.ev.refused > 0
		if refused {
			s.ev.refused, s.ev.errs = 0, nil // said by how this ends; one that comes later isn't
		}
		s.ev.mu.Unlock()
		if refused {
			if fallback != nil {
				err := fallback()
				if err == nil || ctx.Err() != nil {
					return err
				}
			}
			return failLaunch(link, what)
		}
	}
	return nil
}

// failLaunch is the TV refusing to open link: by what (else the link: a package), with
// a hint when it went through the Play Store.
func failLaunch(link, what string) error {
	hint := ""
	if !strings.Contains(link, "://") || strings.HasPrefix(link, "market:") {
		hint = "; Android TV opens apps by package through the Play Store, so it has to be there and know the app"
	}
	if what == "" {
		what = link
	}
	return device.Errorf(device.ErrCantDo, "the TV couldn't open "+what+hint)
}

// PlayYouTube opens a YouTube video in the TV's YouTube app, as a link (device.
// YouTubePlayer): https://www.youtube.com/watch?v=<id>, with &t=<n>s where the link
// says to start. A link with no video says why, without quoting it.
func (d *Driver) PlayYouTube(ctx context.Context, arg string, _ func(string)) error {
	start := youtube.Start(arg)
	id, err := youtube.ParseID(arg)
	if err != nil {
		return device.Errorf(device.ErrCantDo, err.Error())
	}
	link := "https://www.youtube.com/watch?v=" + id
	if start > 0 {
		link += fmt.Sprintf("&t=%ds", start)
	}
	s, err := d.open(ctx)
	if err != nil {
		return err
	}
	err = s.launch(ctx, link, "the YouTube link", nil)
	s.Close()
	return err
}

// wakeNote is what on says once the wake packet is out: the TV setting it needs.
const wakeNote = "wake packet sent (needs the TV's network standby / Wake-on-LAN setting)"

// Wake turns the TV on, as androidtv on: a TV that answers gets POWER only if it says it's
// in standby (POWER toggles); one that doesn't answer at all (deep standby) gets a
// Wake-on-LAN packet, with the MAC address saved for the TV set up.
func (d *Driver) Wake(ctx context.Context) (string, error) {
	s, err := d.open(ctx)
	if err == nil {
		defer s.Close()
		if !s.r.State().On {
			if err := s.send(remotev2.KeyPower); err != nil {
				return "", err
			}
		}
		return "on", nil
	}
	if !errors.Is(err, device.ErrUnreachable) {
		return "", err
	}
	h, _ := d.address() // (open had one)
	return d.wakePacket(h)
}

// wakePacket sends the TV at h, which doesn't answer, a Wake-on-LAN packet.
func (d *Driver) wakePacket(h string) (string, error) {
	if route.Remote(h) {
		return "", route.ErrWake
	}
	if d.elsewhere() {
		return "", device.Errorf(device.ErrCantDo, fmt.Sprintf("the TV at %s doesn't answer, and Wake-on-LAN needs "+
			"its MAC address, which is only saved for the configured TV (ANDROIDTV_HOST points elsewhere)", h))
	}
	mac := d.fields["mac"]
	if mac == "" {
		return "", device.Errorf(device.ErrCantDo, "the TV doesn't answer and no MAC address is saved for Wake-on-LAN")
	}
	if loopback(h) { // an emulator (or a tunnel) on this machine: a wake packet would leave it
		return "", device.Errorf(device.ErrCantDo, fmt.Sprintf("the TV at %s doesn't answer; it's on this machine, "+
			"so there's nothing to wake over the network", h))
	}
	if err := wol.Send(mac, d.host); err != nil {
		return "", device.Wrap(device.ErrCantDo, err.Error(), err)
	}
	return wakeNote, nil
}

// loopback says whether h is this machine (127.x, ::1, localhost).
func loopback(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip.IsLoopback() // (nil, for a name, isn't)
}

func canLinkTitle(t shows.Title) bool { return t.Service == "Netflix" }

// OpenShow takes no link or package from the caller. The source parameter
// distinguishes a title request from resuming the last programme.
func (d *Driver) OpenShowPrepared(ctx context.Context, t shows.Title, prepare func(context.Context, device.Session, device.App, func(context.Context) error) error) error {
	if !t.Valid() {
		return device.Unsupported("open that title")
	}
	_, id := t.Parts()
	var link string
	switch t.Service {
	case "Netflix":
		link = "https://www.netflix.com/title/" + id + "?source=30"
	case "YouTube":
		link = "https://www.youtube.com/watch?v=" + id
	default:
		return device.Unsupported("open that title")
	}
	if d.adb() {
		tv, err := d.adbDevice(ctx, "opening a show", adbTimeout)
		if ctx.Err() != nil {
			return err
		}
		// Debugging is often off again after an update or a restart. Nothing was sent then: the remote can
		if err != nil {
			return d.openShowLink(ctx, t, link, prepare)
		}
		a := device.App{ID: apps.Find(t.Service).AndroidTV, Name: t.Service}
		return prepare(ctx, nil, a, func(ctx context.Context) error {
			pkg := a.ID
			// Only this package may handle VIEW. Never retry an unscoped intent.
			cmd := shellLine([]string{"am", "start", "-a", "android.intent.action.VIEW", "-d", link, "-p", pkg})
			reply, err := tv.runWith(ctx, tv.timeout, cmd+" </dev/null; exit $?\n", "shell", "sh")
			if err != nil {
				return err
			}
			if amErrorRe.Match(reply.stdout) || amErrorRe.Match(reply.stderr) {
				return errAdb("the TV refused the show link")
			}
			return nil
		})
	}
	return d.openShowLink(ctx, t, link, prepare)
}

// openShowLink opens a show through the remote. Remote v2 has no package field: link is the canonical one.
func (d *Driver) openShowLink(ctx context.Context, t shows.Title, link string, prepare func(context.Context, device.Session, device.App, func(context.Context) error) error) error {
	s, err := d.open(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	return prepare(ctx, s, device.App{ID: apps.Find(t.Service).AndroidTV, Name: t.Service}, func(ctx context.Context) error {
		return s.launch(ctx, link, "the saved show", nil)
	})
}
