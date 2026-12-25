package androidtv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/image"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// What network debugging adds to the remote: the installed apps, opening any of them,
// closing one, screenshots, what plays, seeking, typing as key presses, and Moonlight
// straight into a stream.

// adb says whether network debugging is set up for the TV this command is about: adb=1 (or
// any value but 0, no, false or off) on the line of the TV set up, which ANDROIDTV_HOST
// doesn't point away from.
func (d *Driver) adb() bool { return d.host != "" && config.FlagOn(d.fields["adb"]) && !d.elsewhere() }

func (d *Driver) needsAdb(what string) error {
	return device.Errorf(device.ErrCantDo, what+" needs network debugging (ADB) on the TV. Set it up once with: "+
		d.beam("tv adb setup"))
}

// adbPort is the port adb connects to: adbport= on the TV's line, else 5555.
func (d *Driver) adbPort() (int, error) {
	if p := d.fields["adbport"]; p != "" {
		return checkAdbPort(p)
	}
	return adbDefaultPort, nil
}

// adbDevice is adbHere, also when the TV's address has changed and no session has found that out.
func (d *Driver) adbDevice(ctx context.Context, what string, timeout time.Duration) (*adbTV, error) {
	t, err := d.adbHere(ctx, what, timeout)
	d.at.mu.Lock()
	met := d.at.met
	d.at.mu.Unlock()
	if met || !errors.Is(err, device.ErrUnreachable) {
		return t, err
	}
	was, _ := d.now()
	there, another := d.where(ctx)
	switch {
	case another != nil:
		return nil, another
	case there == was:
		return nil, err
	}
	return d.adbHere(ctx, what, timeout)
}

// adbHere is the TV over adb, connected; what is what needs it, for when it isn't set up.
// Wireless debugging (Android 11+) picks a new port each time it's turned on, so when the
// saved one doesn't answer, adb's mDNS is asked for the new one, which is then saved.
// timeout is for each adb call.
func (d *Driver) adbHere(ctx context.Context, what string, timeout time.Duration) (*adbTV, error) {
	if !d.adb() {
		return nil, d.needsAdb(what)
	}
	if d.dbg != nil {
		return d.dbg, nil
	}
	port, err := d.adbPort()
	if err != nil {
		return nil, err
	}
	t, err := d.newAdbTV(port, timeout)
	if err != nil {
		return nil, err
	}
	err = t.connect(ctx)
	// gone, or a stale connection adb still lists
	if d.fields["adbport"] != "" && (errors.Is(err, device.ErrUnreachable) || errors.Is(err, device.ErrRefused)) {
		if found := adbMDNSPort(ctx, t.host, min(mdnsWait, timeout)); found != 0 && found != port {
			t.disconnect(ctx) // adb's list shouldn't keep the old one
			t = &adbTV{t.host, found, timeout, d.info.Name}
			if err = t.connect(ctx); err == nil {
				// found again next time; only while it's still set up (beam tv adb off may
				// have run meanwhile). A read-only config that says another can't be helped
				config.SetOpenedTVFields(d.opened(t.host), "adb", config.Field{Key: "adbport", Value: portField(found)})
			}
		}
	}
	if err != nil {
		return nil, err
	}
	d.dbg = t
	return t, nil
}

// portField is a port as the TV's line keeps it: not at all when it's the usual one.
func portField(port int) string {
	if port == adbDefaultPort {
		return ""
	}
	return fmt.Sprint(port)
}

// ---------- apps ----------

// knownLabels is the apps Beam knows: their name by package.
func knownLabels() map[string]string {
	out := map[string]string{}
	for _, a := range apps.Known("androidtv") {
		out[a.AndroidTV] = a.Label
	}
	return out
}

// installedApps is the apps the TV's launcher shows.
func (t *adbTV) installedApps(ctx context.Context) ([]device.App, error) {
	pkgs, err := t.launchable(ctx)
	if err != nil {
		return nil, err
	}
	known := knownLabels()
	out := []device.App{}
	for _, p := range pkgs {
		out = append(out, device.App{ID: p, Name: labelFor(p, known)})
	}
	return out, nil
}

var squashRe = regexp.MustCompile(`[^a-z0-9+]`)

func squash(s string) string { return squashRe.ReplaceAllString(textfmt.Lower(s), "") }

// findInstalled is the package among the installed apps that name means: the same package,
// else the only app with that name, else the only one whose name or package contains it.
// Names made from packages can repeat (com.a.player and org.b.player are both "Player"), so
// a name counts only when it's one app's.
func (d *Driver) findInstalled(name string, installed []device.App) (string, error) {
	want := squash(name)
	var same, has []string
	for _, a := range installed {
		if a.ID == name {
			return name, nil
		}
		if want == "" {
			continue
		}
		label := squash(a.Name)
		if label == want {
			same = append(same, a.ID)
		}
		if strings.Contains(label, want) || strings.Contains(squash(a.ID), want) {
			has = append(has, a.ID)
		}
	}
	hits := same
	if hits == nil {
		hits = has
	}
	switch len(hits) {
	case 0:
		return "", device.Errorf(device.ErrCantDo, fmt.Sprintf("no app called %s is installed on the TV (see: %s)", textfmt.Repr(name), d.beam("tv apps")))
	case 1:
		return hits[0], nil
	}
	return "", device.Errorf(device.ErrCantDo, fmt.Sprintf("%s could be %s; give the package name", textfmt.Repr(name),
		strings.Join(hits[:min(6, len(hits))], ", ")))
}

// ListApps is the apps installed (device.AppLister); without network debugging, the ones
// Beam knows by name, saying so.
func (d *Driver) ListApps(ctx context.Context, installed bool) ([]device.App, string, error) {
	const what = "listing the installed apps"
	if !d.adb() {
		if installed {
			return nil, "", d.needsAdb(what)
		}
		var out []device.App
		for _, a := range apps.Known("androidtv") {
			out = append(out, device.App{ID: a.AndroidTV, Name: a.Label})
		}
		return out, "(the apps Rimokon knows by name; with network debugging it lists what's installed: " +
			d.beam("tv adb setup") + ")", nil
	}
	t, err := d.adbDevice(ctx, what, adbTimeout)
	if err != nil {
		return nil, "", err
	}
	out, err := t.installedApps(ctx)
	return out, "", err
}

// OpenApp opens the app the words name (device.AppOpener): one Beam knows, a package or a
// link, through the remote (findApp); with network debugging, a package the remote can't
// open is tried over adb too (the remote opens apps through the Play Store, which doesn't
// know a system or sideloaded one), and any other name is looked for among the installed
// apps, with no remote connection at all.
func (d *Driver) OpenApp(ctx context.Context, words []string) error {
	return d.OpenAppPrepared(ctx, words, nil)
}

func (d *Driver) OpenAppPrepared(ctx context.Context, words []string, prepare func(context.Context, device.Session, device.App, func(context.Context) error) error) error {
	a, err := d.findApp(words)
	if err != nil {
		if !d.adb() {
			return err
		}
		t, err := d.adbDevice(ctx, "opening an app by name", adbTimeout)
		if err != nil {
			return err
		}
		installed, err := t.installedApps(ctx)
		if err != nil {
			return err
		}
		pkg, err := d.findInstalled(strings.Join(words, " "), installed)
		if err != nil {
			return err
		}
		if prepare != nil {
			return prepare(ctx, nil, device.App{ID: pkg}, func(ctx context.Context) error {
				return t.launch(ctx, pkg)
			})
		}
		return t.launch(ctx, pkg)
	}
	return d.openFound(ctx, a, prepare)
}

// OpenAppID opens a package, and nothing else (device.AppIDOpener).
func (d *Driver) OpenAppID(ctx context.Context, id string, prepare func(context.Context, device.Session, device.App, func(context.Context) error) error) error {
	if !packageRe.MatchString(id) {
		return device.Errorf(device.ErrCantDo, "that isn't an app's package name")
	}
	return d.openFound(ctx, device.App{ID: id}, prepare)
}

func (d *Driver) openFound(ctx context.Context, a device.App, prepare func(context.Context, device.Session, device.App, func(context.Context) error) error) error {
	var fallback func() error
	if packageRe.MatchString(a.ID) { // (without network debugging it fails, and the remote's failure is said)
		fallback = func() error {
			t, err := d.adbDevice(ctx, "opening an app", adbTimeout)
			if err != nil {
				return err
			}
			return t.launch(ctx, a.ID)
		}
	}
	s, err := d.open(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	if prepare != nil {
		return prepare(ctx, s, a, func(ctx context.Context) error {
			return s.launch(ctx, a.ID, a.Name, fallback)
		})
	}
	return s.launch(ctx, a.ID, a.Name, fallback)
}

// CloseApp stops the app the words name (force-stop), and returns its package.
func (d *Driver) CloseApp(ctx context.Context, words []string) (string, error) {
	t, err := d.adbDevice(ctx, "close", adbTimeout)
	if err != nil {
		return "", err
	}
	pkg := ""
	if a, err := d.findApp(words); err == nil {
		pkg = a.ID
	} else {
		installed, err := t.installedApps(ctx)
		if err != nil {
			return "", err
		}
		if pkg, err = d.findInstalled(strings.Join(words, " "), installed); err != nil {
			return "", err
		}
	}
	return pkg, t.forceStop(ctx, pkg)
}

// ---------- the screen, and what plays ----------

// Shot is the TV's screen as its PNG file (device.Screenshotter).
func (d *Driver) Shot(ctx context.Context) (*image.Shot, error) {
	t, err := d.adbDevice(ctx, "shot", adbTimeout)
	if err != nil {
		return nil, err
	}
	png, err := t.screencap(ctx)
	if err != nil {
		return nil, err
	}
	return &image.Shot{Data: png}, nil
}

// CheckPeek reaches the TV over adb, before beam peek opens its window (device.PeekChecker).
func (d *Driver) CheckPeek(ctx context.Context) error {
	_, err := d.adbDevice(ctx, "peek", adbTimeout)
	return err
}

// Playing is what plays on the TV (device.Seeker).
func (d *Driver) Playing(ctx context.Context) (*device.Playing, error) {
	t, err := d.adbDevice(ctx, "what's playing", adbTimeout)
	if err != nil {
		return nil, err
	}
	return t.nowPlaying(ctx, t.timeout)
}

// Seek seeks in what plays (device.Seeker), in the app's fast-forward and rewind steps.
func (d *Driver) Seek(ctx context.Context, to time.Duration, relative bool) (time.Duration, error) {
	t, err := d.adbDevice(ctx, "seek", adbTimeout)
	if err != nil {
		return -1, err
	}
	target := int(to / time.Second)
	if relative {
		p, err := t.nowPlaying(ctx, t.timeout)
		if err != nil {
			return -1, err
		}
		if p == nil {
			return -1, device.Errorf(device.ErrCantDo, notPlaying)
		}
		target = max(0, int(p.Position/time.Second)+target)
	}
	at, err := t.seek(ctx, target)
	if err != nil {
		return -1, err
	}
	landed := time.Duration(at) * time.Second
	if off := at - target; max(off, -off) > seekTolerance {
		// Stepping is bounded, so a long way can fall short
		return landed, device.Errorf(device.ErrCantDo, fmt.Sprintf("got to %s, not %s: the app jumps too little for that "+
			"distance; seek again, or seek in the app", device.Clock(landed), device.Clock(time.Duration(target)*time.Second)))
	}
	return landed, nil
}

// status's adb calls have less time: the bar and beam screen wait on status, and it never
// fails over them. The bar asks every 5 s while its remote is open, and an adb that hangs (the
// TV asleep, network debugging switched off) is commoner than a TV this slow to say what plays.
// So statusPlayingWait is for all of them together: a changed wireless port that isn't found in
// that time is found by the next command that isn't status.
var (
	statusAdbWait     = 3 * time.Second
	statusPlayingWait = 4 * time.Second
)

// statusPlaying is what plays, for status: nil when nothing does, or adb can't say, which
// only the log tells apart.
func (d *Driver) statusPlaying(ctx context.Context) *device.Playing {
	actx, cancel := context.WithTimeout(ctx, statusPlayingWait)
	defer cancel()
	t, err := d.adbDevice(actx, "", statusAdbWait)
	if err == nil {
		var p *device.Playing
		if p, err = t.nowPlaying(actx, statusPlayingWait); err == nil {
			return p
		}
	}
	if ctx.Err() == nil {
		rimokonlog.LogSafe("beam-core", "DEBUG", "androidtv: status leaves out what plays: "+adbWhy(err), "")
	}
	return nil
}

// adbWhy is why adb couldn't, in words of Beam's own (adb's may name the TV's address, or
// what's on it).
func adbWhy(err error) string {
	switch {
	case errors.Is(err, device.ErrNotPaired):
		return "the TV hasn't allowed this computer"
	case errors.Is(err, device.ErrRefused):
		return "the TV is offline to adb"
	case errors.Is(err, device.ErrUnreachable), errors.Is(err, context.DeadlineExceeded):
		return "no answer over adb in time"
	case errors.Is(err, device.ErrCantDo):
		return "adb can't run"
	}
	return "adb failed"
}

// ---------- typing ----------

// enterGap is the pause before Enter, for the text to land.
var enterGap = 200 * time.Millisecond

// TypeText types into the field with focus (device.TextTyper), through the remote's
// keyboard; or with asKeys, as key presses through adb, which reach any field. Those are
// used as well when the TV hasn't reported a field, which the keyboard then can't reach:
// but then an adb that can't be reached leaves the keyboard to try.
func (d *Driver) TypeText(ctx context.Context, text string, enter, asKeys bool) error {
	if asKeys && !typeable(text) {
		return device.Errorf(device.ErrCantDo, asciiOnly)
	}
	s, err := d.open(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	viaAdb := asKeys
	var field remotev2.State
	if !asKeys {
		var ready bool
		field, ready = s.waitForEditor(ctx)
		if err := ctx.Err(); err != nil {
			return err
		}
		if !ready && field.FieldAnnounced {
			return device.Wrap(device.ErrCantDo, "", remotev2.ErrEditorChanged)
		}
		viaAdb = !ready && d.adb() && typeable(text)
	}
	var t *adbTV
	if viaAdb {
		if t, err = d.adbDevice(ctx, "typing with --adb", adbTimeout); err != nil && asKeys {
			return err
		}
	}
	if t != nil {
		err = t.inputText(ctx, text)
	} else if !asKeys {
		err = s.textToEditor(text, field)
	} else {
		err = s.text(ctx, text)
	}
	if err == nil && enter {
		sleep(ctx, enterGap)
		err = s.send(remotev2.KeyDpadCenter)
	}
	return err
}

// ---------- commands of its own ----------

// ToolCommand runs what beam has no word of its own for (device.ToolCommander): adb, which
// sets network debugging up, and moonlight, which beam screen uses.
func (d *Driver) ToolCommand(ctx context.Context, verb string, args []string, out io.Writer) error {
	switch verb {
	case "adb":
		return d.adbCommand(ctx, args, out)
	case "moonlight":
		return d.moonlight(ctx, args, out)
	}
	return device.Unsupported(verb)
}

// moonlight is beam tv moonlight [<host-uuid> <app-id>] (OpenMoonlight).
func (d *Driver) moonlight(ctx context.Context, args []string, out io.Writer) error {
	if len(args) != 0 && len(args) != 2 {
		return device.Errorf(device.ErrCantDo, "usage: rimokon tv moonlight [<host-uuid> <app-id>]")
	}
	into, _, err := d.OpenMoonlight(ctx, args...)
	switch {
	case err != nil:
		return err
	case into:
		fmt.Fprintln(out, "opened Moonlight into the stream")
	case len(args) == 2:
		fmt.Fprintln(out, "opened Moonlight; on the TV, pick this computer, then Desktop")
	default:
		fmt.Fprintln(out, "opened Moonlight")
	}
	return nil
}

// OpenMoonlight opens Moonlight: with network debugging and a host (its UUID and the app's
// id), straight into that host's app; else its own screen, through the remote. into is
// whether it's in the stream, and noAdb why network debugging, though it's set up for the
// TV, couldn't be used (nil when it isn't set up).
func (d *Driver) OpenMoonlight(ctx context.Context, host ...string) (into bool, noAdb, err error) {
	t, err := d.adbDevice(ctx, "moonlight", adbTimeout)
	if err != nil {
		if d.adb() {
			noAdb = err
		}
	} else {
		there, err := t.installed(ctx, moonlightPkg)
		if err != nil {
			return false, nil, err
		}
		if !there {
			return false, nil, device.Errorf(device.ErrCantDo, "Moonlight isn't installed on the TV; install it from Google Play "+
				"(Moonlight Game Streaming)")
		}
		if len(host) == 2 {
			// Moonlight reads where to go only as it starts, so one left open is stopped first
			if err := t.forceStop(ctx, moonlightPkg); err != nil {
				return false, nil, err
			}
			return true, nil, t.openMoonlight(ctx, host[0], host[1])
		}
	}
	s, err := d.open(ctx)
	if err != nil {
		return false, noAdb, err
	}
	defer s.Close()
	return false, noAdb, s.launch(ctx, moonlightPkg, "Moonlight", nil)
}

// UsesADB says whether network debugging is set up for the TV.
func (d *Driver) UsesADB() bool { return d.adb() }

// Host is the TV's address (device.Locator), as a connection uses it.
func (d *Driver) Host(ctx context.Context) (string, error) { return d.where(ctx) }
