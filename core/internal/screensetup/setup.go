// Package screensetup is the wireless screen's one-time setup, from the terminal: beam screen
// setup checks each piece in order, says what to do next, and does the steps that are safe and
// can be undone, after a yes; beam screen pair pairs Moonlight on the TV with Sunshine.
//
// Pairing talks to Sunshine's web API on this computer alone, and checks that it's Sunshine
// answering before it sends anything. The PIN and Sunshine's password are never stored, logged
// or put on a command line.
package screensetup

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/doctor"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/discover"
)

// How long each thing may take; the tests' are shorter.
var (
	apiLimit  = 10 * time.Second
	pinLimit  = 40 * time.Second // Sunshine answers a PIN once Moonlight has finished (its ping_timeout)
	startWait = 20 * time.Second // for Sunshine's web API to answer after beam screen on
)

const (
	runLimit  = 10 * time.Second
	appsLimit = 30 * time.Second // for the TV's list of apps
	timer     = "lgtv-devmode-renew.timer"
)

// moonlight is Moonlight's id on each kind of TV that the wireless screen works with.
var moonlight = map[string]string{"lg": "com.limelight.webos", "androidtv": "com.limelight"}

var kinds = map[string]string{"lg": "LG webOS", "androidtv": "Android TV"}

// Setup is what it's told, and what it does things with.
type Setup struct {
	TV       *config.Dict // nil when none is set up
	Sunshine string       // Sunshine's config folder
	Units    string       // where the renewal timer's files are, in a checkout
	In       *os.File
	Out      io.Writer
	// Screen is beam screen on or off, which says how it went: whether it went well. It turns
	// the screen off even once ctx is done
	Screen func(ctx context.Context, word string) bool
	// Apps are the ids of the TV's apps, or what it said when it can't be asked
	Apps    func(ctx context.Context, tv *config.Dict) (ids []string, said string, ok bool)
	DevMode func(ctx context.Context, tv *config.Dict) (said string, ok bool) // doctor.Doctor's

	conf map[string]string // sunshine.conf's settings
	done []doctor.Check
}

// add says a check, and keeps it for the end.
func (s *Setup) add(status doctor.Status, title, detail, fix string) doctor.Status {
	return s.check(doctor.Check{Status: status, Title: title, Detail: detail, Fix: fix})
}

func (s *Setup) check(c doctor.Check) doctor.Status {
	s.done = append(s.done, c)
	s.say(c.Line())
	return c.Status
}

// now is how a check stands: a later line of the same check (paired just now) wins.
func (s *Setup) now(title string) (status doctor.Status) {
	for _, c := range s.done {
		if c.Title == title {
			status = c.Status
		}
	}
	return status
}

func (s *Setup) fails() int {
	failing := map[string]bool{}
	for _, c := range s.done {
		if s.now(c.Title) == doctor.Fail {
			failing[c.Title] = true
		}
	}
	return len(failing)
}

// Guide is beam screen setup: whether everything's in place. An error is a question that got
// no answer, or ctx's.
func (s *Setup) Guide(ctx context.Context) (bool, error) {
	if err := s.steps(ctx); err != nil {
		return false, err
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if n := s.fails(); n > 0 {
		s.say(strconv.Itoa(n) + " to fix; then run beam screen setup again")
		return false, nil
	}
	s.say("all set: beam screen on (or the bar's screen row) streams to the TV")
	return true, nil
}

func (s *Setup) steps(ctx context.Context) error {
	s.say("beam screen setup: the TV as a wireless screen")
	s.add(doctor.OK, "linux", "", "") // (elsewhere, beam screen says it needs it)
	if doctor.Installed("hyprctl") {
		s.add(doctor.OK, "hyprland", "", "")
	} else {
		s.add(doctor.Fail, "hyprland", "not installed; extend and mirror both need it", "install Hyprland (Omarchy has it)")
	}
	s.conf = sunshineConf(s.Sunshine)
	sunshine := doctor.Installed("sunshine")
	if sunshine {
		s.add(doctor.OK, "sunshine", "installed", "")
		s.checkLogin()
	} else {
		release, _ := os.ReadFile("/etc/os-release")
		s.add(doctor.Fail, "sunshine", "not installed", installHint(string(release), doctor.Installed("brew")))
	}
	if s.TV == nil {
		s.add(doctor.Fail, "tv", "no TV set up yet", "beam setup")
		return nil
	}
	name, kind := s.TV.Value("name"), s.TV.Value("kind")
	if kinds[kind] == "" {
		s.add(doctor.Fail, "tv", name+" is a "+kind+" TV; the wireless screen needs an LG or Android TV",
			"beam -t <tv> screen setup, for another TV (see: beam tvs)")
		return nil
	}
	s.add(doctor.OK, "tv", name+" ("+kinds[kind]+")", "")
	// After a signal, no more lines: what's asked then fails, and would say what isn't so
	if kind == "lg" {
		if c := doctor.DevMode(ctx, s.TV, s.DevMode); ctx.Err() == nil {
			s.check(c)
		}
	}
	if err := s.checkMoonlight(ctx, name, kind); err != nil {
		return err
	}
	if kind == "lg" {
		if err := s.checkTimer(ctx, name); err != nil {
			return err
		}
	}
	if sunshine && s.checkPaired(name) == doctor.Fail {
		if err := s.offerToPair(ctx); err != nil {
			return err
		}
	}
	if s.fails() > 0 {
		return ctx.Err()
	}
	if yes, err := s.yes(ctx, "try it: turn the screen on, then off?"); !yes {
		return err
	}
	return s.try(ctx)
}

func (s *Setup) checkLogin() {
	const title = "sunshine login"
	switch set, err := s.loginSet(); {
	case err != nil:
		s.add(doctor.Warn, title, "can't read "+s.credsFile(), "")
	case set:
		s.add(doctor.OK, title, "set (Beam asks for it when it pairs, and doesn't keep it)", "")
	default:
		s.add(doctor.Fail, title, "none yet; Sunshine needs one to pair",
			"beam screen pair offers to make one (or open https://localhost:47990 while the screen is on)")
	}
}

// installHint is how to install Sunshine on this Linux, from its /etc/os-release.
func installHint(release string, brew bool) string {
	field := func(key string) string {
		for _, line := range strings.Split(release, "\n") {
			if v, ok := strings.CutPrefix(line, key+"="); ok {
				return strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
		return ""
	}
	like := append(strings.Fields(field("ID_LIKE")), field("ID"))
	is := func(ids ...string) bool {
		return slices.ContainsFunc(ids, func(id string) bool { return slices.Contains(like, id) })
	}
	switch {
	case field("ID") == "nixos":
		return "services.sunshine.enable = true; in your NixOS configuration (it sets up what Sunshine needs)"
	case is("arch"):
		return "sudo pacman -S sunshine on Omarchy; on other Arch Linux, the AUR's sunshine (yay -S sunshine)"
	case is("fedora", "rhel"):
		return "sudo dnf copr enable lizardbyte/stable && sudo dnf install Sunshine"
	case is("debian", "ubuntu"):
		return "download the .deb for your release from https://github.com/LizardByte/Sunshine/releases, " +
			"then: sudo apt install ./sunshine-*.deb"
	case brew:
		return "brew install lizardbyte/homebrew/sunshine"
	}
	return "see https://docs.lizardbyte.dev/projects/sunshine/ for your distribution"
}

func (s *Setup) checkMoonlight(ctx context.Context, name, kind string) error {
	const title = "moonlight on the TV"
	want := moonlight[kind]
	install := "install it from the Homebrew Channel (https://repo.webosbrew.org/apps/com.limelight.webos/), " +
		"or with webOS Dev Manager: beam devmode gui"
	if kind == "androidtv" {
		install = "install Moonlight Game Streaming from Google Play on the TV"
		if !config.FlagOn(s.TV.Value("adb")) {
			s.add(doctor.Warn, title, "Beam can't see the TV's apps without its network debugging",
				install+"; to let Beam check (and open it straight into the stream): beam -t "+name+" tv adb setup")
			return nil
		}
	}
	asked, stop := context.WithTimeout(ctx, appsLimit)
	defer stop()
	switch ids, said, ok := s.Apps(asked, s.TV); {
	case ctx.Err() != nil:
		return ctx.Err()
	case !ok:
		s.add(doctor.Warn, title, "couldn't ask the TV ("+or(lastLine(said), "no answer")+")",
			"turn the TV on, then run beam screen setup again")
	case slices.Contains(ids, want):
		s.add(doctor.OK, title, want, "")
	default:
		s.add(doctor.Fail, title, "not installed ("+want+")", install)
	}
	return nil
}

func lastLine(said string) string {
	said = strings.TrimSpace(said)
	return discover.Clean(said[strings.LastIndexByte(said, '\n')+1:])
}

// systemctl is the last line of what systemctl --user <args> says, and whether it went well;
// ctx's error once it's done, as what it says then is no answer.
func systemctl(ctx context.Context, args ...string) (string, bool, error) {
	limited, stop := context.WithTimeout(ctx, runLimit)
	defer stop()
	cmd := exec.CommandContext(limited, "systemctl", append([]string{"--user"}, args...)...)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	return lastLine(string(out)), err == nil, ctx.Err()
}

// checkTimer is about the weekly renewal of an LG TV's Developer Mode, a systemd user timer:
// turned on here after a yes.
func (s *Setup) checkTimer(ctx context.Context, name string) error {
	const title, enable = "renewal timer", "systemctl --user enable --now " + timer
	const goesAway = "so Developer Mode, and Moonlight with it, goes away after 1000 hours"
	if !doctor.Installed("systemctl") {
		s.add(doctor.Skip, title, "no systemd here", "renew by hand before 1000 hours: beam devmode renew")
		return nil
	}
	state, on, err := systemctl(ctx, "is-enabled", timer)
	if err != nil {
		return err
	}
	switch {
	case on && slices.Contains([]string{"enabled", "enabled-runtime", "static", "linked", "alias"}, state):
		return s.startTimer(ctx, title)
	case state == "masked":
		s.add(doctor.Warn, title, timer+" is masked", "systemctl --user unmask "+timer+" && "+enable)
		return nil
	case state != "disabled": // not-found: its files come first
		units := s.Units
		if st, err := os.Stat(units); err != nil || !st.IsDir() {
			units = "<beam-tv>/examples/systemd"
		}
		s.add(doctor.Warn, title, timer+" isn't installed, "+goesAway, "mkdir -p ~/.config/systemd/user && cp "+units+
			"/lgtv-devmode-renew.* ~/.config/systemd/user/ && systemctl --user daemon-reload && "+enable)
		return nil
	}
	token, err := os.Stat(filepath.Join(config.KeysDir(), name+".lg-devmode-token"))
	if err != nil || !token.Mode().IsRegular() {
		s.add(doctor.Warn, title, "off; it renews with the Developer Mode token, which isn't saved yet",
			"beam -t "+name+" devmode fetch, then: "+enable)
		return nil
	}
	if yes, err := s.yes(ctx, "turn on the weekly renewal timer ("+enable+")?"); err != nil {
		return err
	} else if !yes {
		s.add(doctor.Warn, title, "off, "+goesAway, enable)
	} else if said, ok, err := systemctl(ctx, "enable", "--now", timer); err != nil {
		return err
	} else if ok {
		s.add(doctor.OK, title, "turned on (to turn it off: systemctl --user disable --now "+timer+")", "")
	} else {
		s.add(doctor.Fail, title, "couldn't turn it on ("+or(said, "?")+")", enable)
	}
	return nil
}

// startTimer is for a timer that's enabled, which isn't running: one enabled without --now, or
// stopped since, renews nothing.
func (s *Setup) startTimer(ctx context.Context, title string) error {
	const start = "systemctl --user start " + timer
	if _, active, err := systemctl(ctx, "is-active", "-q", timer); err != nil {
		return err
	} else if active {
		s.add(doctor.OK, title, timer+" renews Developer Mode weekly", "")
		return nil
	}
	if yes, err := s.yes(ctx, "the renewal timer is enabled but stopped; start it ("+start+")?"); err != nil {
		return err
	} else if !yes {
		s.add(doctor.Warn, title, "enabled but stopped, so it renews nothing until the next login", start)
	} else if said, ok, err := systemctl(ctx, "start", timer); err != nil {
		return err
	} else if ok {
		s.add(doctor.OK, title, "started (to stop it: systemctl --user disable --now "+timer+")", "")
	} else {
		s.add(doctor.Fail, title, "couldn't start it ("+or(said, "?")+")", start)
	}
	return nil
}

func (s *Setup) checkPaired(name string) doctor.Status {
	const title = "paired"
	clients, err := s.pairedClients()
	switch {
	case err != nil:
		return s.add(doctor.Warn, title, "can't read "+s.stateFile(), "beam screen pair")
	case slices.Contains(clients, name):
		return s.add(doctor.OK, title, "Sunshine knows the TV as "+name, "")
	case len(clients) > 0:
		return s.add(doctor.OK, title, "Sunshine knows "+strings.Join(clients, ", ")+
			" (if the TV isn't one of them: beam screen pair)", "")
	}
	return s.add(doctor.Fail, title, "Moonlight on the TV isn't paired with Sunshine yet", "beam screen pair")
}

// offerToPair pairs after a yes, once what it needs is there.
func (s *Setup) offerToPair(ctx context.Context) error {
	if s.now("hyprland") != doctor.OK || s.now("moonlight on the TV") == doctor.Fail {
		s.say("    (pair once the steps above are done)")
		return nil
	}
	if yes, err := s.yes(ctx, "pair now? (Beam opens Moonlight on the TV and asks for the PIN it shows)"); !yes {
		return err
	}
	paired, err := s.Pair(ctx)
	if why := (*Error)(nil); errors.As(err, &why) {
		s.say("beam screen pair: " + why.Message)
		return nil
	} else if err != nil || !paired {
		return err
	}
	s.add(doctor.OK, "paired", "just now", "")
	if set, _ := s.loginSet(); set && s.now("sunshine login") == doctor.Fail {
		s.add(doctor.OK, "sunshine login", "made just now", "")
	}
	return nil
}

// try turns the screen on, then off: off whatever happens in between (it failed, Ctrl-C).
func (s *Setup) try(ctx context.Context) error {
	on := s.Screen(ctx, "on")
	var err error
	if on {
		_, err = s.ask(ctx, "the TV should show this computer's extra screen; press Enter to turn it off ")
	}
	off := s.Screen(ctx, "off")
	if err != nil && !errors.Is(err, ErrNoAnswer) { // (Ctrl-D turns it off too)
		return err
	}
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case !on:
		s.add(doctor.Fail, "test", "beam screen on failed (see what it said above)", "beam screen on, then: beam screen setup")
	case !off:
		s.add(doctor.Fail, "test", "beam screen off failed (see what it said above)", "beam screen off")
	default:
		s.add(doctor.OK, "test", "on, then off", "")
	}
	return nil
}
