package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/youtube"
)

// beam tv <command>: the TV's own commands, as the Python lgtv (and, for a Samsung TV,
// samsungtv) had them, whatever speaker is linked (beam tv vol is the TV's volume, beam vol
// the speaker's). The bash beam runs them too, for the TV's half of what it does itself (a
// scene's lines, beam setup, the status of a TV with a speaker): as beam-core tv <command>
// (TV, below).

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

// parseAndroidTV is the command for beam tv <words> on an Android TV (at least one word),
// but for on and off, which parse has: androidtv's commands.
func parseAndroidTV(words []string) (op, []string) {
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

// parseSamsung is the command for beam tv <args> on a Samsung TV (args past "tv", never
// none of them), but for on and off, which parse has: samsungtv's commands, and beam's own
// that Samsung can't do, which say so as beam does. Find is the bash beam's (opNone): it
// runs beam discover.
func parseSamsung(args []string) (op, []string) {
	switch args[0] {
	case "find":
		return opNone, nil
	case "foreground", "ytsearch", "devmode": // an LG TV's alone
		return opTVUnknown, args
	}
	return parseTV(args)
}

// parseChromecast is the command for beam tv <args> on a Google Cast device (never none of
// them), but for on and off, which parse has: beam's own words, but for these, and
// opTVUnknown for the rest, which the kind's voice says doesn't work (voice.wrapper). cast is
// the bash beam's (opNone): beam cast, with its own commands.
func parseChromecast(args []string) (op, []string) {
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
// for it (dlna_tv) took them: status, host, vol, mute and unmute; cast for the bash beam; and
// opTVUnknown for the rest, which the kind's voice says doesn't work (voice.wrapper).
func parseDLNA(args []string) (op, []string) {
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

// halfKinds are the kinds whose TV's half beam-core tv does: the bash beam has no tool of
// theirs to run.
var halfKinds = map[string]bool{"lg": true, "samsung": true, "cec": true, "androidtv": true, "chromecast": true}

// TV is beam-core tv <command>: beam tv <command> for the bash beam, which has worked out
// the TV (BEAM_TV) and exported the settings, for the TV's half of what it does itself.
// It never hands back to the bash beam, and logs no line of its own (the bash beam's line
// has the command): when it fails, its last error goes where the bash beam reads it from
// (BEAM_ERRFILE), as the Python lgtv's did.
func TV(args []string) int {
	errs := &beamlog.LastLine{W: os.Stderr}
	b := &beam{argv: args, env: os.Environ(), script: os.Getenv("BEAM_SCRIPT"), stdout: os.Stdout, stderr: errs,
		pythonExe: os.Getenv("BEAM_PYTHON"), start: time.Now(), half: true}
	os.Unsetenv("BEAM_SCRIPT")
	errfile := os.Getenv("BEAM_ERRFILE")
	os.Unsetenv("BEAM_ERRFILE") // only this process reports to the bash beam's line
	code := b.tvHalf(context.Background(), args)
	if code != 0 && errfile != "" {
		last := b.logErr
		if last == "" {
			last = errs.Last()
		}
		if last != "" {
			_ = config.WritePrivate(errfile, []byte(beamlog.Redact(last)+"\n"))
		}
	}
	if b.endBy != 0 {
		endBySignal(b.endBy)
	}
	return code
}

// halfOp is the command beam-core tv <args> does on a kind in halfKinds: beam tv on and off
// as beam's own (parse), the rest as its tool's (parseTool), and anything else its tool's
// "unknown command".
func halfOp(kind string, args []string) (op, []string) {
	words := append([]string{"tv"}, args...)
	o, rest := parse(words) // beam tv on and off
	if !tvOnOff(words) {
		o, rest = parseTool(kind, args)
	}
	if o == opNone { // beam tv off --in: the bash beam's sleep timer, never sent here
		o, rest = opTVUnknown, args
	}
	return o, rest
}

func (b *beam) tvHalf(ctx context.Context, args []string) int {
	b.wantTV = os.Getenv("BEAM_TV")
	var notPlain config.NotPlain
	if err := config.Plain(); errors.As(err, &notPlain) { // never run as shell: said, as by beam
		return b.failed(err)
	}
	s, err := config.Settings()
	if err != nil {
		voiceOf("lg").say(b.stderr, err)
		return 1
	}
	b.settings = s
	b.words = append([]string{"tv"}, args...)
	tv, err := config.ResolveTV(b.wantTV, s)
	if err != nil {
		fmt.Fprintf(b.stderr, "beam: %v\n", err)
		return 2
	}
	cfg := device.Config{}
	kind, name := "", ""
	if tv != nil {
		kind, name = tv.Value("kind"), tv.Value("name")
		cfg = device.Config{Name: name, Kind: kind, Host: tv.Value("host"), Fields: map[string]string{}}
		for _, k := range tv.Keys() {
			cfg.Fields[k] = tv.Value(k)
		}
	}
	if kind == "" { // none set up is an LG TV (run)
		cfg.Kind = "lg"
	}
	if !halfKinds[cfg.Kind] {
		fmt.Fprintf(b.stderr, "beam: %s is a %s TV; beam-core tv has LG, Samsung, Android, Google Cast and HDMI-CEC TVs only\n", name, kind)
		return 2
	}
	o, rest := halfOp(cfg.Kind, args)
	drv, err := device.Open(cfg)
	if err != nil {
		voiceOf(kind).say(b.stderr, err)
		return 1
	}
	verb := ""
	if len(args) > 0 {
		verb = args[0]
	}
	c := &command{beam: b, drv: drv, tv: name, kind: kind}
	return c.dispatch(ctx, o, rest, tv, verb, true)
}

// tvStatusOnly is beam tv status: the TV's lines only (no sleep timer), exit 1 when it
// didn't answer them all, as lgtv status.
func (c *command) tvStatusOnly(ctx context.Context) int {
	if _, ok := c.tvStatus(ctx, c.stdout, c.stderr); !ok {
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

const tvYtsearchUsage = "usage: beam tv ytsearch [--on-tv] <query> | --stdin"

// tvYtsearch is beam tv ytsearch [--on-tv] <query> | --stdin: a YouTube search listed
// here, one JSON line per video, or with --on-tv on the TV's own screen.
func (c *command) tvYtsearch(ctx context.Context, args []string) int {
	usage := tvYtsearchUsage
	if _, ok := c.voice().usages["ytsearch"]; ok {
		usage = c.voice().usage("ytsearch")
	}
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
		if len(words) != 1 {
			return c.usage(usage)
		}
		q, err := py.StdinLine(os.Stdin, false)
		if err != nil {
			return c.usage(err.Error())
		}
		query = q
	case len(words) == 0:
		return c.usage(usage)
	default:
		query = strings.Join(words, " ")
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
	fmt.Fprintln(c.stdout, a.ID)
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
		return c.usage("usage: beam tv screen off|on")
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
	return c.usage(fmt.Sprintf("can't run cast, Beam's player (%s); is Beam installed? (see: beam doctor)", why))
}

// tvUnknown is a beam tv <command> there's no such command for.
func (c *command) tvUnknown(args []string) int {
	return c.usage(fmt.Sprintf("unknown command %s; see: beam tv --help", py.Repr(args[0])))
}

func (c *command) tvHelp() int {
	h := c.voice().help
	if h == "" {
		h = tvHelpText
	}
	io.WriteString(c.stdout, h)
	return 0
}

// samsungHelp is samsungtv --help, with beam tv's name for each command.
const samsungHelp = `beam tv — the TV's own commands, whatever speaker is linked (beam tv vol is the
TV's volume, beam vol the speaker's). On a Samsung Tizen TV (2016+):

  beam tv status               model, power state, volume
  beam tv on | off             power on (Wake-on-LAN) / off
  beam tv vol [N|up|down]      show or set volume
  beam tv mute | unmute
  beam tv play|pause|stop|ff|rew
  beam tv input [N]            open the source menu, or jump to HDMI N (not every model)
  beam tv apps [--json]        list apps (or the IDs Beam knows if the TV won't list them)
  beam tv app <name|id>        launch an app (e.g. beam tv app netflix)
  beam tv open <url>           open a URL in the TV browser
  beam tv youtube <url|id>     play a video in the YouTube app
                               open and youtube take --stdin instead: the link on stdin's
                               first line, kept out of the process list
  beam tv key <KEY>...         press remote keys (UP DOWN LEFT RIGHT ENTER RETURN HOME ...)
  beam tv remote               interactive remote in this terminal
  beam tv cast <file|url>...   play videos on the TV (beam cast)
  beam tv pair [ip]            (re)pair; accept the prompt on the TV. With an address: the
                               TV there, which becomes the current one once it's paired
  beam tv find                 look for TVs on the local network (beam discover)
  beam tv host                 print the TV's address

Not available on Samsung: notify, screen, close, type, gridtype, shot, peek, pipe. Other
kinds of TV have their own set: see beam --help. SAMSUNGTV_HOST overrides a Samsung TV's
address.
`

const tvHelpText = `beam tv — the TV's own commands, whatever speaker is linked (beam tv vol is the
TV's volume, beam vol the speaker's). On an LG webOS TV:

  beam tv status                 power state, foreground app, volume
  beam tv on | off               power on (Wake-on-LAN) / off
  beam tv screen off|on          blank the panel, keep sound (and back)
  beam tv vol [N|up|down]        show or set volume
  beam tv mute | unmute
  beam tv play|pause|stop|ff|rew media controls
  beam tv input [N|name]         list inputs, or switch (beam tv input 2 = HDMI 2)
  beam tv apps [--json]          list installed apps
  beam tv app <name|id> [--params JSON]
                                 launch an app; --params passes launch parameters
  beam tv close [--home] <name|id>
                                 close an app; the TV goes back to what Beam opened it over
                                 (--home: to the Home screen)
  beam tv foreground             print the id of the app on screen
  beam tv open <url>             open a URL in the TV browser
  beam tv youtube <url|id>       play a video in the YouTube app
  beam tv ytsearch [--on-tv] <query>
                                 search YouTube: one JSON line per video, or with --on-tv
                                 the results on the TV's own screen
                                 open, youtube and ytsearch take --stdin instead: the link
                                 or search on stdin's first line
  beam tv notify <message>       show a toast on the TV
  beam tv shot [file|-]          save a screenshot of the TV
  beam tv peek [secs]            watch the TV's screen in a window (mpv)
  beam tv key <KEY>...           press remote keys (UP DOWN LEFT RIGHT ENTER BACK HOME ...)
  beam tv type [--enter] <text>  type into the TV's on-screen keyboard
  beam tv gridtype [--replace] <text>
                                 type on Plex's, Prime Video's or Shahid's own letter grid
  beam tv remote                 interactive remote in this terminal
  beam tv pipe                   one connection driven from stdin, for the remotes
  beam tv cast <file|url>...     play videos on the TV (beam cast)
  beam tv devmode [renew|status|fetch|set <tok>|gui]
                                 keep LG Developer Mode's timer alive (for Moonlight)
  beam tv pair                   (re)pair; accept the prompt on the TV
  beam tv host                   print the TV's address

Other kinds of TV have their own set: see beam --help. LGTV_HOST overrides an LG TV's address.
`
