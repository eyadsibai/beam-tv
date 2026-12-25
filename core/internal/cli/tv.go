package cli

import (
	"context"
	"errors"
	"fmt"
	"github.com/eyadsibai/rimokon/core/internal/caster"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/commandlist"
	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/speaker"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/route"
	"github.com/eyadsibai/rimokon/core/internal/shared/youtube"
)

// beam tv <command>: the TV's own commands, as the Python lgtv (and, for a Samsung TV,
// samsungtv) had them, whatever speaker is linked (beam tv vol is the TV's volume, beam vol
// the speaker's).

// tvForm says whether the words are beam tv <command>.
func tvForm(words []string) bool { return len(words) > 0 && words[0] == "tv" }

// tvOnOff says whether the words are beam tv on or beam tv off: beam's own, for every kind.
func tvOnOff(words []string) bool {
	return tvForm(words) && len(words) > 1 && (words[1] == "on" || words[1] == "off")
}

// parseTV is the command for beam tv <args> (args past "tv"), but for on and off, which
// parse has.
func parseTV(args []string) (op, []string) {
	if len(args) == 0 {
		return opTVHelp, nil
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "-h", "--help", "help":
		return opTVHelp, nil
	case "status":
		return opTVStatus, rest
	case "vol", "volume":
		return opVol, rest
	case "mute":
		return opMute, rest
	case "unmute":
		return opUnmute, rest
	case "pipe":
		return opPipe, rest
	case "remote":
		return opRemote, rest
	case "app":
		return opApp, rest
	case "close":
		return opClose, rest
	case "input", "hdmi":
		return opInput, rest
	case "key":
		return opKey, rest
	case "notify":
		return opNotify, rest
	case "open":
		return opOpen, rest
	case "type":
		return opType, rest
	case "gridtype":
		return opGridType, rest
	case "shot":
		return opShot, rest
	case "peek":
		return opPeek, rest
	case "play", "pause", "stop", "ff", "rew":
		return opMedia, args // the action first
	case "pair":
		return opPair, rest
	case "devmode":
		return opTVDevmode, rest
	case "youtube", "yt":
		return opYoutube, rest
	case "ytsearch":
		return opTVYtsearch, rest
	case "apps":
		return opTVApps, rest
	case "foreground":
		return opTVForeground, rest
	case "screen":
		return opTVScreen, rest
	case "host":
		return opTVHost, rest
	case "cast":
		return opTVCast, rest
	}
	return opTVUnknown, args
}

// parseAndroidTV is the command for beam tv <words> on an Android TV, but for on and off, which
// parse has: androidtv's commands.
func parseAndroidTV(words []string) (op, []string) {
	if len(words) == 0 {
		return opToolHelp, nil
	}
	rest := words[1:]
	switch words[0] {
	case "-h", "--help", "help":
		return opToolHelp, nil
	case "status": // its own exit code: 1 when the TV isn't on
		return opToolStatus, rest
	case "next", "prev":
		return opMedia, words
	case "launch":
		return opApp, rest
	case "adb", "moonlight":
		return opToolCommand, words
	case "playing":
		return opTVPlaying, rest
	case "seek":
		return opTVSeek, rest
	case "devmode": // an LG TV's alone (verbs refuses it)
		return opNone, nil
	}
	return parseTV(words)
}

// parseSamsung is the command for beam tv <args> on a Samsung TV (args past "tv"),
// but for on and off, which parse has: samsungtv's commands, and beam's own that Samsung
// can't do, which say so as beam does. Main handles find via beam discover (voice.discovers).
func parseSamsung(args []string) (op, []string) {
	if len(args) == 0 {
		return opTVHelp, nil
	}
	switch args[0] {
	case "find":
		return opNone, nil
	case "foreground", "ytsearch", "devmode": // an LG TV's alone
		return opTVUnknown, args
	}
	return parseTV(args)
}

// parseChromecast is the command for beam tv <args> on a Google Cast device, but for on and
// off, which parse has: beam's own words, but for these, and opTVUnknown for the rest
// (for none, too: it has no help of its own), which the kind's voice says doesn't work
// (voice.wrapper). Main handles cast via the caster's ordinary command dispatch (voice.casts).
func parseChromecast(args []string) (op, []string) {
	if len(args) == 0 {
		return opTVUnknown, []string{""}
	}
	switch args[0] {
	case "cast":
		return opNone, nil
	case "status":
		return opTVStatus, args[1:]
	case "host":
		return opTVHost, args[1:]
	case "youtube": // one argument, whatever it is (search too)
		return opYoutube, args[1:]
	case "tv", "apps", "devmode": // beam's, not the device's
		return opTVUnknown, args
	}
	if o, rest := parse(args); o != opNone {
		return o, rest
	}
	return opTVUnknown, args
}

// parseDLNA is beam tv <args> on a TV set up for casting only, as the bash beam's function
// for it (dlna_tv) took them: status, host, vol, mute and unmute. Main handles cast.
// The kind's voice refuses the remaining commands, and none (voice.wrapper).
func parseDLNA(args []string) (op, []string) {
	if len(args) == 0 {
		return opTVUnknown, []string{""}
	}
	switch args[0] {
	case "cast":
		return opNone, nil
	case "status":
		return opTVStatus, args[1:]
	case "host":
		return opTVHost, args[1:]
	case "vol", "volume":
		return opVol, args[1:]
	case "mute":
		return opMute, args[1:]
	case "unmute":
		return opUnmute, args[1:]
	}
	return opTVUnknown, args
}

// tvStatusOnly is beam tv status: the TV's lines only (no sleep timer), exit 1 when it
// didn't answer them all, as lgtv status.
func (c *command) tvStatusOnly(ctx context.Context) int {
	if _, err := c.tvStatusResult(ctx, c.stdout, c.stderr); err != nil {
		if c.voice().statusWhy {
			c.report(c.stderr, "status", err, true)
		}
		return 1
	}
	return 0
}

// tvApps is beam tv apps [--json]: the TV's apps by name, or with --json alone as
// [{"id", "name"}] on one line (Python's json.dumps), as lgtv apps. A TV that may not
// list them (device.FallbackApps) gives the apps Beam knows IDs for instead, and as JSON
// says which it was, {"listed", "apps"}, as samsungtv apps.
func (c *command) tvApps(ctx context.Context, args []string) int {
	if l, ok := c.drv.(device.AppLister); ok {
		for _, a := range args {
			if a != "--json" {
				return c.usage(c.voice().usage("apps"))
			}
		}
		return c.driverApps(ctx, l, len(args) > 0, func(apps []device.App) {
			list := []any{}
			for _, a := range apps {
				list = append(list, py.NewObject().Set("id", a.ID).Set("name", a.Name))
			}
			fmt.Fprintln(c.stdout, py.Dumps(list, false))
		})
	}
	s, code := c.connect(ctx, c.stderr)
	if code != 0 {
		return code
	}
	defer s.Close()
	if !slices.Equal(args, []string{"--json"}) {
		return c.listApps(ctx, s, "apps", true)
	}
	apps, err := s.Apps(ctx)
	f, mayNot := s.(device.FallbackApps)
	listed := err == nil
	if _, cant := unsupported(err); mayNot && cant {
		apps, err = f.FallbackApps(), nil
	}
	if err != nil {
		return c.gone("apps", err)
	}
	list := []any{}
	for _, a := range apps {
		list = append(list, py.NewObject().Set("id", a.ID).Set("name", a.Name))
	}
	if mayNot {
		fmt.Fprintln(c.stdout, py.Dumps(py.NewObject().Set("listed", listed).Set("apps", list), false))
		return 0
	}
	fmt.Fprintln(c.stdout, py.Dumps(list, false))
	return 0
}

// driverApps is the TV's apps as its driver lists them without a session (device.AppLister):
// by name, or with asJSON given to print. The apps Beam knows, when the TV can't say what's
// installed, come as they are, with the driver's note on stderr.
func (c *command) driverApps(ctx context.Context, l device.AppLister, asJSON bool, print func([]device.App)) int {
	apps, note, err := l.ListApps(ctx, asJSON)
	switch {
	case err != nil:
		return c.say(err)
	case asJSON:
		print(apps)
	case note != "":
		for _, a := range apps {
			fmt.Fprintf(c.stdout, "%s %s\n", ljust(a.Name, 14), a.ID)
		}
		fmt.Fprintln(c.stderr, note)
	default:
		slices.SortStableFunc(apps, func(a, b device.App) int { return strings.Compare(py.Lower(a.Name), py.Lower(b.Name)) })
		for _, a := range apps {
			fmt.Fprintf(c.stdout, "%s %s\n", ljust(a.Name, 24), a.ID)
		}
	}
	return 0
}

const tvYtsearchUsage = "usage: rimokon tv ytsearch [--on-tv] <query> | --stdin"

// tvYtsearch is beam tv ytsearch [--on-tv] <query> | --stdin: a YouTube search listed
// here, one JSON line per video, or with --on-tv on the TV's own screen.
func (c *command) tvYtsearch(ctx context.Context, args []string) int {
	usage := tvYtsearchUsage
	if _, ok := c.voice().usages["ytsearch"]; ok {
		usage = c.voice().usage("ytsearch")
	}
	args, literal := splitAtDelimiter(args)
	onTV := slices.Contains(args, "--on-tv")
	var words []string
	for _, a := range args {
		if a != "--on-tv" {
			words = append(words, a)
		}
	}
	var query string
	switch {
	case slices.Contains(words, "--stdin"):
		if len(words) != 1 || len(literal) != 0 {
			return c.usage(usage)
		}
		q, err := py.StdinLine(os.Stdin, false)
		if err != nil {
			return c.usage(err.Error())
		}
		query = q
	case len(words) == 0 && len(literal) == 0:
		return c.usage(usage)
	default:
		query = strings.Join(append(words, literal...), " ")
	}
	if youtube.IsLink(query) { // a search for the words of a link finds junk
		c.say(youtube.ErrLink)
		return 1
	}
	if onTV {
		return c.searchOnTV(ctx, query)
	}
	code, err := c.listSearch(ctx, query)
	if code != 0 {
		return code
	}
	if err != nil {
		c.say(err)
		return 1
	}
	return 0
}

// foreground is beam tv foreground: the id of the app on screen.
func (c *command) foreground(ctx context.Context) int {
	s, code := c.connect(ctx, c.stderr)
	if code != 0 {
		return code
	}
	defer s.Close()
	a, err := s.Foreground(ctx)
	if err != nil {
		return c.gone("foreground", err)
	}
	fmt.Fprintln(c.stdout, speaker.Printable(a.ID))
	return 0
}

// screen is beam tv screen off|on: the panel dark while the sound plays on, and back.
// Like lgtv's commands it connects first, then checks its argument; a TV that can't says so
// whatever the argument.
func (c *command) screen(ctx context.Context, args []string) int {
	s, code := c.connect(ctx, c.stderr)
	if code != 0 {
		return code
	}
	defer s.Close()
	b, ok := s.(device.Blanker)
	if !ok {
		return c.cantDo("turn its screen off or on")
	}
	if len(args) == 0 || args[0] != "on" && args[0] != "off" {
		return c.usage("usage: rimokon tv screen off|on")
	}
	if err := b.Screen(ctx, args[0] == "on"); err != nil {
		return c.gone("screen", err)
	}
	return 0
}

// host is beam tv host: the TV's address, as a connection would find it.
func (c *command) host(ctx context.Context) int {
	l, ok := c.drv.(device.Locator)
	if !ok {
		return c.cantDo("say its address")
	}
	h, err := l.Host(ctx)
	if err != nil {
		c.say(err)
		return 1
	}
	fmt.Fprintln(c.stdout, h)
	return 0
}

// playing is beam tv playing [--json]: what plays in the app on the TV, when it says: exit 1
// for nothing.
func (c *command) playing(ctx context.Context, args []string) int {
	k, ok := c.drv.(device.Seeker)
	if !ok {
		return c.cantDo("say what's playing")
	}
	p, err := k.Playing(ctx)
	if err != nil {
		return c.say(err)
	}
	if slices.Contains(args, "--json") {
		fmt.Fprintln(c.stdout, py.Dumps(device.PlayingJSON(p), false))
		return 0
	}
	if p == nil {
		fmt.Fprintln(c.stdout, "nothing is playing (or the app doesn't say)")
		return 1
	}
	fmt.Fprintf(c.stdout, "app:      %s (%s)\ntitle:    %s\n", p.App, p.Package, or(p.Title, "?"))
	if p.Channel != "" {
		fmt.Fprintln(c.stdout, "channel: ", p.Channel)
	}
	fmt.Fprintf(c.stdout, "state:    %s\nposition: %s\n", p.State, device.Clock(p.Position))
	return 0
}

// seek is beam tv seek <secs|M:SS|H:MM:SS|+N|-N>: there in what plays, as near as the app
// gets, saying where it got to.
func (c *command) seek(ctx context.Context, args []string) int {
	k, ok := c.drv.(device.Seeker)
	if !ok {
		return c.cantDo("seek")
	}
	if len(args) != 1 {
		return c.usage(c.voice().usage("seek"))
	}
	to, relative, ok := parseClock(args[0])
	if !ok {
		return c.usage("not a time: " + py.Repr(py.Strip(args[0])) + " (seconds, M:SS or H:MM:SS)")
	}
	landed, err := k.Seek(ctx, to, relative)
	if landed >= 0 {
		fmt.Fprintln(c.stdout, device.Clock(landed))
	}
	if err != nil {
		return c.say(err)
	}
	return 0
}

// parseClock is a time: 90, 1:30 or 1:02:03, or +N and -N seconds, relative.
func parseClock(s string) (d time.Duration, relative, ok bool) {
	s = py.Strip(s)
	sign := 1
	if rest, plus := strings.CutPrefix(s, "+"); plus {
		s, relative = rest, true
	} else if rest, minus := strings.CutPrefix(s, "-"); minus {
		s, relative, sign = rest, true, -1
	}
	parts := strings.Split(s, ":")
	if len(parts) > 3 || relative && len(parts) > 1 {
		return 0, false, false
	}
	secs := 0
	for i, p := range parts {
		if !py.IsDigits(p) || i > 0 && len([]rune(p)) > 2 {
			return 0, false, false
		}
		n := 0
		for _, r := range p {
			n = min(n*10+max(0, py.DigitValue(r)), 1e8) // (years: no film is that long)
		}
		secs = secs*60 + n
	}
	return time.Duration(sign*secs) * time.Second, relative, true
}

// tvCast is beam tv cast <file|dir|url>...: Beam's player (cast play), which this
// process becomes.
func (c *command) tvCast(args []string) int {
	if device.About(c.kind).ControlOnly {
		return c.cantDo("cast media")
	}
	if route.Remote(c.drv.Info().Host) && !caster.AppOnly(args) {
		return c.say(route.ErrMedia)
	}
	if len(args) == 0 {
		return c.usage("usage: " + c.voice().named() + " cast <file|dir|url>...   (see: cast --help)")
	}
	path, err := exec.LookPath("cast")
	if err == nil {
		err = syscall.Exec(path, append([]string{"cast", "play"}, args...), os.Environ())
	}
	var errno syscall.Errno
	why := py.Strerror(syscall.ENOENT)
	if errors.As(err, &errno) {
		why = py.Strerror(errno)
	}
	return c.usage(fmt.Sprintf("can't run cast, Rimokon's player (%s); is Rimokon installed? (see: rimokon doctor)", why))
}

// tvUnknown is a beam tv <command> there's no such command for.
func (c *command) tvUnknown(args []string) int {
	code := c.usage(fmt.Sprintf("unknown command %s; see: rimokon tv --help", py.Repr(args[0])))
	if device.About(c.kind).ControlOnly {
		return 2
	}
	return code
}

func (c *command) tvHelp() int {
	io.WriteString(c.stdout, tvHelpForKind(c.kind))
	return 0
}

func tvHelpForKind(kind string) string {
	if h := voiceOf(kind).help; h != "" {
		return h
	}
	return lgHelp()
}

const dlnaHelp = `rimokon tv — a TV set up for DLNA casting.

= status: the TV's player and volume
  rimokon tv status            player state and volume
= host: the TV's address
  rimokon tv host              the TV's address
= vol: show or set the volume
= volume: show or set the volume
  rimokon tv vol [N]           show or set the volume (alias: volume)
= mute
= unmute
  rimokon tv mute | unmute     mute or unmute
= cast: play videos on the TV
  rimokon tv cast <file|dir|url>...  play videos (see: rimokon cast --help)
`

const chromecastHelp = `rimokon tv — a Google Cast device.

= status: the app on it and its volume
  rimokon tv status            the app on it and its volume
= host: its address
  rimokon tv host              the TV's address
= on: check that it answers
  rimokon tv on                check that it answers
= vol: show or set the volume
= volume: show or set the volume
  rimokon tv vol [N|up|down]   show or set the volume (alias: volume)
= mute
= unmute
  rimokon tv mute | unmute     mute or unmute
= play: play what's on it
= pause: pause what's on it
= stop: stop what's on it
  rimokon tv play | pause | stop  control playback
= youtube: play a video in its YouTube app
  rimokon tv youtube <url|id>  play a YouTube video
= cast: play videos on it
  rimokon tv cast <file|dir|url>...  play videos (see: rimokon cast --help)
`

// samsungHelp is samsungtv --help, with beam tv's name for each command.
const samsungHelp = `rimokon tv — the TV's own commands, whatever speaker is linked (rimokon tv vol is the
TV's volume, rimokon vol the speaker's). On a Samsung Tizen TV (2016+):

= status: model, power state, volume
  rimokon tv status            model, power state, volume
= on: turn the TV on (Wake-on-LAN) | zsh: turn the TV on
= off: turn the TV off
  rimokon tv on | off          power on (Wake-on-LAN) / off
= vol: show or set the volume
  rimokon tv vol [N|up|down]   show or set volume
= mute: mute | zsh:
= unmute: unmute | zsh:
  rimokon tv mute | unmute
= play: play
= pause: pause
= stop: stop
= ff: fast forward
= rew: rewind
  rimokon tv play|pause|stop|ff|rew
= input: source menu, or HDMI N
  rimokon tv input [N]         open the source menu, or jump to HDMI N (not every model)
= apps: list apps
  rimokon tv apps [--json]     list apps (or the IDs Rimokon knows if the TV won't list them)
= app: launch an app
  rimokon tv app <name|id>     launch an app (e.g. rimokon tv app netflix)
= open: open a URL in the TV browser
  rimokon tv open <url>        open a URL in the TV browser
= youtube: play a YouTube video
  rimokon tv youtube <url|id>  play a video in the YouTube app
                               open and youtube take --stdin instead: the link on stdin's
                               first line, kept out of the process list
= key: press remote keys
  rimokon tv key <KEY>...      press remote keys (UP DOWN LEFT RIGHT ENTER RETURN HOME ...)
= remote: interactive remote in this terminal
  rimokon tv remote            interactive remote in this terminal
= cast: play videos on the TV
  rimokon tv cast <file|url>...  play videos on the TV (rimokon cast)
= pair: pair with a TV
  rimokon tv pair [ip]         (re)pair; accept the prompt on the TV. With an address: the
                               TV there, which becomes the current one once it's paired
= find: look for TVs on the network
  rimokon tv find              look for TVs on the local network (rimokon discover)
= host: the TV's address
  rimokon tv host              print the TV's address

Not available on Samsung: notify, alert, screen, close, type, gridtype, shot, peek, pipe. Other
kinds of TV have their own set: see rimokon --help. SAMSUNGTV_HOST overrides a Samsung TV's
address.
`

// lgHelp is an LG TV's, as it's printed.
func lgHelp() string { return commandlist.Text(tvHelpText) }

const tvHelpText = `rimokon tv — the TV's own commands, whatever speaker is linked (rimokon tv vol is the
TV's volume, rimokon vol the speaker's). On an LG webOS TV:

= status: power state, app on screen, volume
  rimokon tv status              power state, foreground app, volume
= on: turn the TV on (Wake-on-LAN) | zsh: turn the TV on
= off: turn the TV off
  rimokon tv on | off            power on (Wake-on-LAN) / off
= screen: blank the panel, keep the sound (off|on) | zsh: blank the panel, keep the sound
  rimokon tv screen off|on       blank the panel, keep sound (and back)
= vol: show or set the volume
  rimokon tv vol [N|up|down]     show or set volume
= mute: mute | zsh:
= unmute: unmute | zsh:
  rimokon tv mute | unmute
= play: play
= pause: pause
= stop: stop
= ff: fast forward
= rew: rewind
  rimokon tv play|pause|stop|ff|rew  media controls
= input: list inputs, or switch to one
  rimokon tv input [N|name]      list inputs, or switch (rimokon tv input 2 = HDMI 2)
= apps: list installed apps
  rimokon tv apps [--json]       list installed apps
= app: launch an app
  rimokon tv app <name|id> [--params JSON]
                                 launch an app; --params passes launch parameters
= close: close an app
  rimokon tv close [--home] <name|id>
                                 close an app; the TV goes back to what Rimokon opened it over
                                 (--home: to the Home screen)
= foreground: the app on screen
  rimokon tv foreground          print the id of the app on screen
= open: open a URL in the TV browser
  rimokon tv open <url>          open a URL in the TV browser
= youtube: play a YouTube video
  rimokon tv youtube <url|id>    play a video in the YouTube app
= ytsearch: search YouTube
  rimokon tv ytsearch [--on-tv] <query>
                                 search YouTube: one JSON line per video, or with --on-tv
                                 the results on the TV's own screen
                                 open, youtube and ytsearch take --stdin instead: the link
                                 or search on stdin's first line
= notify: show a toast on the TV
  rimokon tv notify [--wake] <message> | --stdin
                                 show a toast on the TV
                                 the TV must already be paired and its screen on
                                 --wake turns the TV or its screen on first, and waits for it
                                 exits 3 if it's off or can't be reached
                                 --stdin reads one line (up to 160 characters)
                                 and requires an explicit, exact TV name
= alert: show a message with an OK button
  rimokon tv alert [--for <duration>] [--wake] <message> | --stdin
                                 a small window with an OK button, low on the screen,
                                 on an already paired TV; --for closes just this one
                                 --wake turns the TV or its screen on first, and waits for it
                                 exits 3 if the TV is off or can't be reached
                                 --stdin requires an explicit, exact TV name
= shot: save a screenshot of the TV
  rimokon tv shot [file|-]       save a screenshot of the TV
= peek: watch the TV's screen in a window
  rimokon tv peek [secs]         watch the TV's screen in a window (mpv)
= key: press remote keys
  rimokon tv key <KEY>...        press remote keys (UP DOWN LEFT RIGHT ENTER BACK HOME ...)
= type: type into the TV's keyboard
  rimokon tv type [--enter] <text>  type into the TV's on-screen keyboard
= gridtype: type on Plex, Prime Video or Shahid's letter grid
  rimokon tv gridtype [--replace] <text>
                                 type on Plex's, Prime Video's or Shahid's own letter grid
= remote: interactive remote in this terminal
  rimokon tv remote              interactive remote in this terminal
= pipe: drive one connection from stdin
  rimokon tv pipe                one connection driven from stdin, for the remotes
= cast: play videos on the TV
  rimokon tv cast <file|url>...  play videos on the TV (rimokon cast)
= devmode: keep LG Developer Mode alive
  rimokon tv devmode [renew|status|fetch|set <tok>|gui]
                                 keep LG Developer Mode's timer alive (for Moonlight)
  rimokon tv devmode install moonlight
                                 install verified Moonlight over Developer Mode SSH
= pair: pair again
  rimokon tv pair                (re)pair; accept the prompt on the TV
= host: the TV's address
  rimokon tv host                print the TV's address

Other kinds of TV have their own set: see rimokon --help. LGTV_HOST overrides an LG TV's address.
`
