package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/dlna"
	"github.com/eyadsibai/beam-tv/core/internal/drivers/samsung"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/screensetup"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/discover"
	"github.com/eyadsibai/beam-tv/core/internal/shared/naming"
	"github.com/eyadsibai/beam-tv/core/internal/shared/omarchy"
	"github.com/eyadsibai/beam-tv/core/internal/shared/pair"
	"github.com/eyadsibai/beam-tv/core/internal/shared/term"
)

// beam setup: finds the TVs and speakers on the network, pairs them, names them and saves them;
// and beam firewall and wait-tv (firewall.go).
//
// What a device calls itself comes from the network. It's printed only as discover.Clean leaves
// it, saved only as config.Slug makes a name of it, and never in a command.

const setupHelp = `rimokon setup [ip] [--yes]  find the TVs and speakers on this network, pair them, name them, save them

Finds LG webOS, Samsung Tizen and Android/Google TVs (full control), Chromecasts and Nest
displays (Google Cast), any other DLNA TV (casting only), and speakers: Sonos, Denon/Marantz
(HEOS) and Yamaha (MusicCast). An Android TV with Chromecast built-in is cast to over Google
Cast. On Linux with libcec's cec-client, it also offers the TV this computer is plugged into,
over HDMI-CEC. Set up one TV or all of them; run it again any time to add another. Nothing
found? The TV must be on and on the same network as this machine
(not a guest network); you can also give its address: rimokon setup 192.168.1.20, even when
it's on another network of your home that this machine can reach
For an LG with a saved, valid Developer Mode token, offers the weekly renewal timer.
--yes accepts that offer without prompting.
On Omarchy, without Rimokon's bar widget, it then offers to put it on the bar (asks first).
`

// kindWords say what Beam can do with each kind of TV, in setup's list ("": casting only).
var kindWords = map[string]string{
	"lg": "LG webOS: full control", "samsung": "Samsung: full control", "androidtv": "Android/Google TV: full control",
	"chromecast": "Google Cast: casting, volume",
	"cec":        "the TV this computer is plugged into: power, input, volume, keys",
}

// findDevices is search; the unit tests have their own.
var findDevices = search

// errNobody is the end of the input where an answer should be.
var errNobody = errors.New("stopped: no answer (the input ended)")

// setup is beam setup [ip]: its exit code.
func (b *beam) setup(ctx context.Context, args []string) int {
	want := ""
	renewYes := false
	for _, arg := range args {
		if arg == "--yes" {
			renewYes = true
			continue
		}
		if want != "" {
			return b.die("usage: rimokon setup [ip] [--yes]")
		}
		var err error
		if want, err = wanted(arg); err != nil {
			return b.die(err.Error())
		}
	}
	return b.withSetupUndo(ctx, func(ctx context.Context) int {
		err := b.setUp(ctx, want, renewYes)
		var quit exitCode
		switch {
		case err == nil || ctx.Err() != nil: // a signal: stoppably says how beam ends
			return 0
		case errors.As(err, &quit): // said already
			return int(quit)
		}
		return b.failed(err)
	})
}

func (b *beam) withSetupUndo(ctx context.Context, do func(context.Context) int) int {
	b.undo = &undoable{}
	return b.stoppablyThen(ctx, func(reset func()) {
		if b.undo.stop(reset) {
			b.announceSetupRollback()
		}
	}, do)
}

func (b *beam) announceSetupRollback() {
	if b.undo.announced.CompareAndSwap(false, true) {
		fmt.Fprintln(b.stderr, "\nstopping, and putting your settings back...")
	}
}

// undoable is the time beam setup has a TV half set up, from saving it until it's paired or
// everything is back as it was. A signal in it stops setup all the same, but further ones
// wait until it's over: closing a terminal can send two, and a second Ctrl-C comes easily.
type undoable struct {
	announced     atomic.Bool
	mu            sync.Mutex
	half, stopped bool
	reset         func() // what lets the next signal end beam outright, when that's still to do
}

// stop is for the first signal: whether something has to be undone first.
func (u *undoable) stop(reset func()) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.stopped = true
	if u.half {
		u.reset = reset
	} else {
		reset()
	}
	return u.half
}

// begin says whether it may: not once a signal has come.
func (u *undoable) begin() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.half = !u.stopped
	return u.half
}

func (u *undoable) end() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.half = false
	if u.reset != nil {
		u.reset()
		u.reset = nil
	}
}

// exitCode is an error that's been said: how beam exits.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit %d", int(e)) }

func (b *beam) quit(format string, args ...any) error {
	return exitCode(b.die(fmt.Sprintf(format, args...)))
}

func (b *beam) setUp(ctx context.Context, want string, renewYes bool) error {
	fmt.Fprintln(b.stdout, "searching the network for TVs and speakers...")
	found, err := findDevices(ctx, want, b.stderr)
	if err != nil {
		return err
	}
	found = append(found, b.onHDMI(ctx)...)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if want != "" {
		found = slices.DeleteFunc(found, func(d discover.Device) bool { return !d.AtAddress(want) })
	}
	s, err := config.Settings()
	if err != nil {
		return err
	}
	b.reportMissingSpeakers(s, found, want)
	if want != "" && len(found) == 0 {
		return b.quit("%s didn't answer as a TV or speaker. Is it on, and on this network?", discover.Clean(want))
	}
	setUpAs := namesOf(s)
	var tvs, speakers []discover.Device // the speakers: new ones
	for _, d := range found {
		if !isSpeaker(d) {
			tvs = append(tvs, d)
		} else if setUpAs(d) == "" {
			speakers = append(speakers, d)
		}
	}
	var names []string
	if len(tvs) > 0 {
		if names, err = b.setUpTVs(ctx, tvs, s); err != nil {
			return err
		}
	} else if len(found) == 0 {
		return b.quit("no TV found. Turn the TV on, make sure it's on the same network (not a guest one), then try again, or: rimokon setup <tv ip>")
	} else {
		fmt.Fprintln(b.stdout, "found speakers but no TV (a TV that's off doesn't answer)")
	}
	if err := b.saveSpeakers(ctx, speakers); err != nil {
		return err
	}
	toLink := names
	if len(names) == 0 { // no new TV: the current one
		if s, err = config.Settings(); err != nil {
			return err
		}
		if tv, err := config.ResolveTV(s.Value("BEAM_TV"), s); err == nil && tv != nil {
			toLink = []string{tv.Value("name")}
		}
	}
	for _, tv := range toLink {
		if err := b.offerSpeaker(ctx, tv); err != nil {
			return err
		}
	}
	if err := b.offerRenewal(ctx, toLink, renewYes); err != nil {
		return err
	}
	if err := b.offerFirewall(ctx, names); err != nil {
		return err
	}
	if exists(config.ConfigFile()) && !config.ConfigWritable() {
		learned, err := os.ReadFile(config.LearnedFile())
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fmt.Fprintf(b.stdout, "\n%s is managed by another tool, so this was saved in %s.\n", config.ConfigFile(), config.LearnedFile())
		native, err := config.EncodeSettings(config.ParseSettings(string(learned)))
		if err != nil {
			fmt.Fprintln(b.stdout, "Review the learned devices with rimokon tvs and rimokon speakers before adding their tables to your config.")
		} else {
			fmt.Fprintln(b.stdout, "To keep it with your config, put root keys before the first table and merge these fields into any existing tables:")
			for _, l := range strings.Split(strings.TrimSuffix(native, "\n"), "\n") {
				fmt.Fprintln(b.stdout, "  "+l)
			}
		}
	}
	if err := b.offerWidget(ctx); err != nil {
		return err
	}
	if s, err = config.Settings(); err != nil {
		return err
	}
	b.current(s.Value("BEAM_TV"))
	fmt.Fprintln(b.stdout)
	if err := config.ListTVs(false, b.stdout); err != nil {
		return err
	}
	fmt.Fprintln(b.stdout)
	switch {
	case len(names) > 1:
		fmt.Fprintf(b.stdout, "done. Commands go to %s; pick another with: rimokon -t <name> ..., or: rimokon use <name>\n", names[0])
	case len(toLink) == 0:
		fmt.Fprintln(b.stdout, "done. No TV is set up yet to send its volume to a speaker: turn it on, then rimokon setup again")
	default:
		fmt.Fprintln(b.stdout, "done. Try: rimokon status")
	}
	return nil
}

// offerRenewal checks the saved session of each selected LG. The timer is a
// single user service that renews all saved LG sessions, so one offer is enough.
func (b *beam) offerRenewal(ctx context.Context, names []string, accept bool) error {
	// Status uses an override if supplied, but the timer renews saved
	// sessions. Never mistake the override's session for another TV's.
	if os.Getenv("LGTV_DEVMODE_TOKEN") != "" {
		return nil
	}
	current := os.Getenv("BEAM_TV")
	defer func() { b.current(current) }()
	settings, err := config.Settings()
	if err != nil {
		return err
	}
	_, tvs := config.TVs(settings)
	for _, name := range names {
		tv := tvs[name]
		if tv == nil || tv.Value("kind") != "lg" {
			continue
		}
		st, err := os.Stat(pair.Path("lg", name, "devmode-token"))
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			continue
		}
		if _, ok := b.devModeStatus(ctx, tv); !ok || os.Getenv("LGTV_DEVMODE_TOKEN") != "" {
			continue
		}
		return screensetup.OfferRenewal(ctx, name, filepath.Join(filepath.Dir(b.beamPath()), "..", "..", "examples", "systemd"), b.stdout,
			func(ctx context.Context, question string) (bool, error) {
				if accept {
					return true, nil
				}
				return b.yes(ctx, question, false)
			})
	}
	return ctx.Err()
}

// setUpTVs lists the TVs found, asks which to set up, and does: their names, the first of them
// the current TV now. s are the settings they're known by.
func (b *beam) setUpTVs(ctx context.Context, tvs []discover.Device, s *config.Dict) ([]string, error) {
	as := make([]string, len(tvs))
	others := make([][]string, len(tvs))
	for i, d := range tvs {
		as[i], others[i] = savedAs(ctx, s, d)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	fmt.Fprintln(b.stdout)
	for i, d := range tvs {
		what := cmp.Or(kindWords[d.Kind], "casting only")
		if d.Kind == "androidtv" && d.Cast != "" {
			what += ", Google Cast"
		}
		row := fmt.Sprintf("  %d) %s — %s  (%s)", i+1, d.Name, d.IP, what)
		if as[i] != "" {
			row += "  [set up as " + as[i] + "]"
		}
		fmt.Fprintln(b.stdout, row)
	}
	fmt.Fprintln(b.stdout)
	var picked []int // all of them, but for one picked
	for i := range tvs {
		picked = append(picked, i)
	}
	if len(tvs) > 1 {
		if !onTerminal(os.Stdin) {
			return nil, b.quit("found %d TVs; pick one: rimokon setup <ip>", len(tvs))
		}
		answer, err := b.ask(ctx, fmt.Sprintf("Which TV? [1-%d, or a for all] ", len(tvs)))
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(strings.ToLower(answer), "a") {
			i := choice(answer, len(tvs))
			if i < 0 {
				return nil, b.quit("no TV %s", discover.Clean(answer))
			}
			picked = []int{i}
		}
	}
	var names []string
	for _, i := range picked {
		if as[i] == "" {
			for _, n := range others[i] {
				fmt.Fprintf(b.stderr, "%s was at this address, but this looks like another TV\n", n)
			}
		}
		name, err := b.setUpTV(ctx, tvs[i], as[i], names)
		if err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	if _, err := config.UseTV(names[0]); err != nil {
		return nil, b.cantSave(err, "BEAM_TV="+names[0])
	}
	return names, nil
}

// choice is which of n the answer picks, from 0; -1 for none.
func choice(answer string, n int) int {
	if i, err := strconv.Atoi(answer); err == nil && py.IsDigits(answer) && i >= 1 && i <= n {
		return i - 1
	}
	return -1
}

// cantSave is err, with the lines to add by hand where a config that only a shell reads can't
// safely be changed. Nothing of it was.
func (b *beam) cantSave(err error, lines ...string) error {
	if !errors.As(err, new(config.Unsafe)) {
		return err
	}
	code := b.failed(err)
	if text, convertErr := config.EncodeSettings(config.ParseSettings(strings.Join(lines, "\n"))); convertErr == nil && text != "" {
		fmt.Fprintf(b.stderr, "Add this to %s yourself, then run rimokon setup again:\n", config.ConfigFile())
		fmt.Fprint(b.stderr, text)
	}
	return exitCode(code)
}

// current makes name the TV that what runs after it here is for.
func (b *beam) current(name string) {
	s, err := config.Settings()
	tv := config.NewDict()
	if err == nil {
		if t, err := config.ResolveTV(name, s); err == nil && t != nil {
			tv = t
		}
	}
	os.Setenv("BEAM_TV", tv.Value("name"))
	os.Setenv("BEAM_TV_KIND", tv.Value("kind"))
	os.Setenv("BEAM_TV_HOST", tv.Value("host"))
}

// setUpTV pairs one TV and saves it: its name. as is the one it has already, "" for a new TV;
// taken are those given in this run. One that isn't paired in the end leaves the settings and
// the keys as they were.
func (b *beam) setUpTV(ctx context.Context, d discover.Device, as string, taken []string) (string, error) {
	name, err := b.keepName(ctx, d, as)
	if err != nil {
		return "", err
	}
	isNew := name == ""
	if isNew {
		if name, err = b.askName(ctx, d, taken); err != nil {
			return "", err
		}
	}
	before, err := config.Remember(name)
	if err != nil {
		return "", err
	}
	if !b.undo.begin() {
		return "", context.Canceled
	}
	defer b.undo.end()
	if err := config.AddTV(name, d.Kind, d.IP); err != nil {
		s, serr := config.Settings()
		if serr != nil {
			return "", err
		}
		lines := []string{config.TVPrefix + name + "=" + py.ShellQuote(config.FormatTV(config.NewTV(s, name, d.Kind, d.IP)))}
		if s.Value("BEAM_TV") == "" {
			lines = append(lines, "BEAM_TV="+name)
		}
		return "", b.cantSave(err, lines...)
	}
	b.current(name)
	fmt.Fprintf(b.stderr, "setting up %s (%s) as %s\n", d.Name, d.IP, name)
	if err := b.pairNew(ctx, d, name); err != nil {
		b.putBack(before.Restore, name, d.IP, isNew)
		// Pairing can finish restoring the settings before the watcher runs its callback.
		if stopped, ok := context.Cause(ctx).(gotSignal); ok && stopped.sig != syscall.SIGPIPE {
			b.undo.end()
			b.announceSetupRollback()
		}
		return "", err
	}
	b.undo.end()
	switch d.Kind {
	case "lg", "samsung", "androidtv":
	default:
		return name, nil
	}
	if d.Kind == "androidtv" {
		if err := b.offerADB(ctx, d, name); err != nil {
			return "", err
		}
		b.noteCast(name, d.Cast)
	}
	b.answers(ctx, name, io.Discard) // learns its MAC, for turning it on
	return name, ctx.Err()
}

// restoreTime is how long putting the settings back may take: another beam may hold them, or
// the disk may not answer.
var restoreTime = 10 * time.Second

// putBack undoes what setup saved of the TV name, at host, with restore, and says when it couldn't.
func (b *beam) putBack(restore func() error, name, host string, isNew bool) {
	done := make(chan error, 1)
	go func() { done <- restore() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(restoreTime):
		err = fmt.Errorf("they're still in use after %v", restoreTime)
	}
	if err == nil {
		return
	}
	fmt.Fprintf(b.stderr, "%s: couldn't put the settings back as they were: %s\n", naming.Command(), config.Describe(err))
	if isNew {
		fmt.Fprintf(b.stderr, "%s may still be there, half set up; to take it out: rimokon forget %s\n", name, name)
	} else {
		fmt.Fprintf(b.stderr, "%s may have to be paired again: rimokon setup %s\n", name, host)
	}
}

// sameTV says whether the TV found is surely the one saved as old, at another address.
func sameTV(old *config.Dict, d discover.Device) bool {
	if old.Value("kind") != d.Kind {
		return false
	}
	if len(d.Cast) > len("yes") && old.Value("cast") == d.Cast { // its id: not just that it's a Cast device
		return true
	}
	return old.Value("mac") != "" && discover.SameMAC(old.Value("mac"), macOf(d.IP))
}

// nameTaken asks about a name that's old's already, so that yes is right for a TV that only got
// a new address.
func nameTaken(name string, old *config.Dict, d discover.Device) string {
	kind := discover.Clean(cmp.Or(old.Value("kind"), "lg"))
	is := kind
	if host := old.Value("host"); host != "" {
		is += " at " + discover.Clean(host)
	}
	if kind == d.Kind {
		return fmt.Sprintf("%s is already saved (%s). Is this the same TV, at a new address?", name, is)
	}
	return fmt.Sprintf("you already have a TV named %s (%s). Replace it with this one?", name, is)
}

// macOf is discover.MAC; the unit tests have their own.
var macOf = discover.MAC

// keepName is as, the name the TV saved at this address has, or "" when this is another TV that
// isn't to replace it: the address is another's now.
func (b *beam) keepName(ctx context.Context, d discover.Device, as string) (string, error) {
	s, err := config.Settings()
	if err != nil {
		return "", err
	}
	_, all := config.TVs(s)
	if old := all[as]; old != nil && config.OtherTV(old, d.Kind) {
		if yes, err := b.yes(ctx, nameTaken(as, old, d), false); !yes || err != nil {
			return "", err
		}
	}
	return as, nil
}

// askName is the name for a new TV. A name of another TV's is that TV at its new address, or
// replaces it once the user has said so; but two TVs set up in one run can't have the same one.
func (b *beam) askName(ctx context.Context, d discover.Device, taken []string) (string, error) {
	s, err := config.Settings()
	if err != nil {
		return "", err
	}
	// A model name ("LG webOS TV OLED83C1PVA") makes a poor name; the kind is short and clear
	names, all := config.TVs(s)
	fresh := freshName(d.Kind, "tv", names)
	if !onTerminal(os.Stdin) {
		return fresh, nil
	}
	for {
		answer, err := b.ask(ctx, fmt.Sprintf("name for %s (%s)? (one word, like living_room) [%s] ", d.Name, d.IP, fresh))
		if err != nil {
			return "", err
		}
		name := fresh
		var folded, dropped, truncated bool
		if answer != "" {
			name, folded, dropped, truncated = config.SlugInfo(answer)
			if name == "" {
				fmt.Fprintln(b.stderr, "names are a-z, 0-9 and _; pick another name")
				continue
			}
		}
		if slices.Contains(taken, name) {
			fmt.Fprintf(b.stderr, "%s is the TV you've just set up; give this one another name\n", name)
			continue
		}
		if dropped || truncated {
			why := "names are a-z, 0-9 and _"
			switch {
			case dropped && truncated:
				why = "names are a-z, 0-9 and _ (up to 24 characters)"
			case truncated:
				why = "names are at most 24 characters"
			}
			yes, err := b.yes(ctx, fmt.Sprintf("%s; use %s?", why, name), false)
			if err != nil {
				return "", err
			}
			if !yes {
				continue
			}
		}
		old := all[name]
		if old != nil && !sameTV(old, d) {
			yes, err := b.yes(ctx, nameTaken(name, old, d), false)
			if err != nil {
				return "", err
			}
			if !yes {
				continue
			}
		}
		if folded && !dropped && !truncated {
			fmt.Fprintf(b.stderr, "using %s (names are a-z, 0-9 and _)\n", name)
		}
		return name, nil
	}
}

// freshName is a name nobody has yet, from what the device calls itself: "Living Room" is living_room.
func freshName(text, def string, taken []string) string {
	base := config.Slug(text, def)
	name := base
	for n := 2; slices.Contains(taken, name); n++ {
		name = base + strconv.Itoa(n)
	}
	return name
}

// pairNew pairs a TV that's just been saved, when it isn't yet.
func (b *beam) pairNew(ctx context.Context, d discover.Device, name string) error {
	pairTV := func() error {
		if b.pairAt(ctx, name, d.IP) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return b.quit("pairing didn't finish; run rimokon setup again")
	}
	switch d.Kind {
	case "lg":
		fmt.Fprintln(b.stderr, "connecting (if the TV asks whether to allow this machine, accept it)...")
		if !b.answers(ctx, name, b.stderr) && ctx.Err() == nil {
			return b.quit("couldn't connect to %s; run rimokon setup again", d.Name)
		}
	case "samsung":
		if host := os.Getenv("SAMSUNGTV_HOST"); host != "" && host != d.IP {
			return b.quit("SAMSUNGTV_HOST points at a different TV; unset it, then run rimokon setup again")
		}
		c := b.openTV(name)
		if c == nil {
			return b.quit("couldn't open %s; run rimokon setup again", d.Name)
		}
		// A TV that has forgotten its token can ask for approval during the check.
		const prompt = "accept the prompt on the TV to let this machine control it..."
		token, _ := pair.Load(pair.Path("samsung", name, "token"))
		if token != "" {
			fmt.Fprintln(b.stderr, "checking pairing: if the TV asks,", prompt)
		}
		s, err := c.drv.Connect(ctx, device.PairNever)
		switch {
		case err == nil:
			s.Close()
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, samsung.ErrPairPromptTimeout):
			return b.quit("pairing prompt on %s timed out; run rimokon setup again and accept it on the TV\n%s", d.Name, samsung.PairingHelp)
		case errors.Is(err, device.ErrNotPaired):
			fmt.Fprintln(b.stderr, prompt)
			return pairTV()
		default:
			return b.quit("couldn't check pairing with %s (%s). Is it on? Turn it on, then run rimokon setup again", d.Name, err)
		}
	case "androidtv":
		if !b.paired(ctx, name) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			fmt.Fprintln(b.stderr, "pairing: the TV shows a code; type it here")
			return pairTV()
		}
	case "chromecast":
		fmt.Fprintf(b.stderr, "%s is a Google Cast device: rimokon cast, vol and mute work\n", d.Name)
	case "cec": // nothing to pair; its status asks the TV over the cable
		if b.answers(ctx, name, io.Discard) {
			fmt.Fprintln(b.stderr, "the TV answers over HDMI-CEC")
		} else if ctx.Err() == nil {
			fmt.Fprintf(b.stderr, "the TV didn't answer over HDMI-CEC yet; turn on CEC in its settings (Anynet+, SimpLink, Bravia Sync, ...), then: rimokon -t %s tv status\n", name)
		}
	default:
		fmt.Fprintf(b.stderr, "%s can be cast to (rimokon cast <file|url>) but not controlled\n", d.Name)
	}
	return ctx.Err()
}

// openTV opens the TV set up under name ("": the LG TV that's there without one), nil when it can't.
func (b *beam) openTV(name string) *command {
	s, err := config.Settings()
	if err != nil {
		return nil
	}
	_, all := config.TVs(s)
	cfg := device.Config{Kind: "lg"}
	if tv := all[name]; tv != nil {
		cfg = tvConfig(name, tv)
	}
	drv, err := device.Open(cfg)
	if err != nil {
		return nil
	}
	return &command{beam: b, drv: drv, tv: name, kind: cfg.Kind}
}

// answers says whether the TV name does (beam tv status); why it doesn't goes to stderr.
func (b *beam) answers(ctx context.Context, name string, stderr io.Writer) bool {
	return soon(ctx, func() bool {
		if s, err := config.Settings(); err == nil {
			if _, all := config.TVs(s); all[name] != nil && all[name].Value("kind") == "dlna" {
				_, err := dlna.State(ctx, cmp.Or(os.Getenv("CAST_HOST"), all[name].Value("host")))
				return err == nil
			}
		}
		c := b.openTV(name)
		if c == nil {
			return false
		}
		_, ok := c.tvStatus(ctx, io.Discard, stderr)
		return ok
	})
}

// paired says whether the Android TV name lets this computer in. It has the time any command
// gives a TV to answer, where answers has status's, which is short: one that takes longer is
// paired all the same, and would show a code for nothing.
func (b *beam) paired(ctx context.Context, name string) bool {
	return soon(ctx, func() bool {
		c := b.openTV(name)
		if c == nil {
			return false
		}
		s, code := c.connect(ctx, io.Discard)
		if code != 0 {
			return false
		}
		s.Close()
		return true
	})
}

// pairAt pairs the TV name at address: whether it did. What it says goes to stderr.
func (b *beam) pairAt(ctx context.Context, name, address string) bool {
	return soon(ctx, func() bool {
		c := b.openTV(name)
		if c == nil {
			return false
		}
		var line string
		var err error
		switch p := c.drv.(type) { // not c.pair, which ends quietly at a signal: as if it had paired
		case device.CodePairer:
			line, err = p.PairWithCode(ctx, address, os.Stdin, b.stderr)
		case *samsung.Driver:
			line, err = p.PairForSetup(ctx, address, b.stderr)
		case device.AddressPairer:
			line, err = p.PairAt(ctx, address, b.stderr)
		default:
			return false
		}
		if err != nil {
			if ctx.Err() == nil {
				c.say(err)
			}
			return false
		}
		fmt.Fprintln(b.stderr, line)
		return true
	})
}

// soon is do's answer; false once ctx has been done for two seconds, whatever do waits for.
func soon(ctx context.Context, do func() bool) bool {
	done := make(chan bool, 1)
	go func() { done <- do() }()
	select {
	case ok := <-done:
		return ok
	case <-ctx.Done():
	}
	select {
	case ok := <-done:
		return ok
	case <-time.After(2 * time.Second):
		return false
	}
}

// offerADB offers an Android TV's network debugging: optional, like LG's Developer Mode.
func (b *beam) offerADB(ctx context.Context, d discover.Device, name string) error {
	s, err := config.Settings()
	if err != nil {
		return err
	}
	if _, all := config.TVs(s); !onTerminal(os.Stdin) || all[name].Value("adb") != "" {
		return nil
	}
	yes, err := b.yes(ctx, "also turn on network debugging (ADB) on "+d.Name+"? Optional: it adds screenshots, the installed apps, what's playing and seeking", false)
	if !yes || err != nil {
		return err
	}
	if !b.adbSetup(ctx, name) && ctx.Err() == nil {
		fmt.Fprintf(b.stderr, "skipped; any time later: rimokon -t %s tv adb setup\n", name)
	}
	return ctx.Err()
}

// adbSetup is beam tv adb setup for the TV name: whether it's set up. It asks on stderr, as
// setup does.
func (b *beam) adbSetup(ctx context.Context, name string) bool {
	return soon(ctx, func() bool {
		c := b.openTV(name)
		if c == nil {
			return false
		}
		t, ok := c.drv.(device.ToolCommander)
		if !ok {
			return false
		}
		if err := t.ToolCommand(ctx, "adb", []string{"setup"}, b.stderr); err != nil {
			if ctx.Err() == nil {
				c.say(err)
			}
			return false
		}
		return true
	})
}

// onTheTerminal runs a program that may ask the user something, what it prints to out.
func onTheTerminal(ctx context.Context, out *os.File, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, os.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 2 * time.Second
	return cmd.Run()
}

// noteCast has beam cast go over Google Cast to an Android TV with Chromecast built in (most
// don't do DLNA), unless it was set to go over DLNA (cast=no).
func (b *beam) noteCast(name, id string) {
	if id == "" {
		return
	}
	s, err := config.Settings()
	if err == nil {
		_, all := config.TVs(s)
		switch strings.ToLower(all[name].Value("cast")) {
		case "0", "no", "off", "false", "dlna":
			return
		}
		err = config.SetCast(name, id)
	}
	if err != nil {
		b.failed(err)
		fmt.Fprintf(b.stderr, "%s: couldn't note that %s takes Google Cast\n", naming.Command(), name)
	}
}

// onHDMI are the HDMI-CEC adapters on this computer, as found devices: a TV plugged into one
// is controlled through it, with no network. Linux only, and only with libcec's cec-client.
// One adapter is offered as "auto", which keeps working if its device name changes, unless a
// TV is already saved under its port (so setup knows that TV again).
func (b *beam) onHDMI(ctx context.Context) []discover.Device {
	if _, err := exec.LookPath("cec-client"); err != nil {
		return nil
	}
	drv, err := device.Open(device.Config{Kind: "cec"})
	if err != nil {
		return nil
	}
	if s, ok := drv.(device.Supporter); ok && s.Supported() != nil {
		return nil
	}
	var out bytes.Buffer
	if err := drv.(device.ToolCommander).ToolCommand(ctx, "find", []string{"--json"}, &out); err != nil {
		return nil
	}
	var adapters []struct {
		Port string `json:"com_port"`
		Type string `json:"type"`
	}
	if json.Unmarshal(out.Bytes(), &adapters) != nil {
		return nil
	}
	if len(adapters) == 1 {
		saved := false
		if s, err := config.Settings(); err == nil {
			_, all := config.TVs(s)
			for _, tv := range all {
				saved = saved || tv.Value("kind") == "cec" && tv.Value("host") == adapters[0].Port
			}
		}
		if !saved {
			adapters[0].Port = "auto"
		}
	}
	var found []discover.Device
	for _, a := range adapters {
		found = append(found, discover.Device{IP: a.Port, Kind: "cec", Name: "HDMI-CEC", Model: discover.Clean(a.Type), CanControl: true})
	}
	return found
}

// A missing speaker may be asleep or hidden by a firewall. Its saved
// settings (including any TV link) still belong to the user.
func (b *beam) reportMissingSpeakers(s *config.Dict, found []discover.Device, want string) {
	names, speakers := config.Speakers(s)
	for _, name := range names {
		sp := speakers[name]
		host := sp.Value("host")
		if want != "" && host != want {
			continue
		}
		if !slices.ContainsFunc(found, func(d discover.Device) bool {
			return isSpeaker(d) && d.Kind == sp.Value("kind") && d.AtAddress(host)
		}) {
			fmt.Fprintf(b.stdout, "saved speaker '%s' wasn't found; keeping it\n", discover.Clean(name))
		}
	}
}

// saveSpeakers saves the speakers found that aren't yet, each named after its room.
func (b *beam) saveSpeakers(ctx context.Context, found []discover.Device) error {
	if len(found) == 0 {
		return nil
	}
	var list []string
	for _, d := range found {
		list = append(list, d.Name+" "+d.IP)
	}
	if yes, err := b.yes(ctx, "save the speakers found ("+strings.Join(list, ", ")+")?", true); !yes || err != nil {
		return err
	}
	for _, d := range found {
		s, err := config.Settings()
		if err != nil {
			return err
		}
		taken, _ := config.Speakers(s)
		name := freshName(d.Name, d.Kind, taken)
		if err := config.AddSpeaker(name, d.Kind, d.IP); err != nil {
			key, value := config.SpeakerSetting(s, name, d.Kind, d.IP)
			return b.cantSave(err, key+"="+py.ShellQuote(value))
		}
	}
	return nil
}

// offerSpeaker asks which speaker plays a TV's sound, when it has none.
func (b *beam) offerSpeaker(ctx context.Context, tvName string) error {
	s, err := config.Settings()
	if err != nil {
		return err
	}
	names, speakers := config.Speakers(s)
	_, tvs := config.TVs(s)
	tv := tvs[tvName]
	if len(names) == 0 || tv == nil || config.LinkedSpeaker(tv) != "" {
		return nil
	}
	pick := names[0]
	if len(names) == 1 {
		if yes, err := b.yes(ctx, fmt.Sprintf("send %s's volume and mute to the speaker %s?", tvName, pick), true); !yes || err != nil {
			return err
		}
	} else {
		if !onTerminal(os.Stdin) {
			return nil
		}
		for i, n := range names {
			fmt.Fprintf(b.stdout, "  %d) %s — %s  (%s)\n", i+1, n, speakers[n].Value("host"), speakers[n].Value("kind"))
		}
		answer, err := b.ask(ctx, fmt.Sprintf("Which speaker plays %s's sound? [1-%d, Enter for the TV's own] ", tvName, len(names)))
		if err != nil {
			return err
		}
		i := choice(answer, len(names))
		if i < 0 {
			return nil
		}
		pick = names[i]
	}
	if err := config.LinkSpeaker(tvName, pick); err != nil {
		field := "speaker"
		if speakers[pick].Value("kind") == "sonos" {
			field = "sonos"
		}
		tv.Set(field, pick)
		return b.cantSave(err, config.TVPrefix+tvName+"="+py.ShellQuote(config.FormatTV(tv)))
	}
	return nil
}

// offerFirewall lets the TVs set up reach this computer, if a firewall is on: not one that's
// controlled over HDMI-CEC, which isn't cast to.
func (b *beam) offerFirewall(ctx context.Context, names []string) error {
	s, err := config.Settings()
	if err != nil {
		return err
	}
	_, all := config.TVs(s)
	var tvs []string
	for _, n := range names {
		if all[n] != nil && all[n].Value("kind") != "cec" {
			tvs = append(tvs, n)
		}
	}
	if len(tvs) == 0 || !ufwIsOn(ctx) {
		return ctx.Err()
	}
	yes := false
	if onTerminal(os.Stdin) {
		if yes, err = b.yes(ctx, "your firewall (ufw) would block casting; allow the TV to reach this machine? (asks for sudo)", true); err != nil {
			return err
		}
	}
	if !yes {
		fmt.Fprintln(b.stdout, "your firewall (ufw) may block casting; to let the TV in, run: rimokon firewall")
		return nil
	}
	for _, n := range tvs {
		b.firewall(ctx, n, "add")
	}
	return ctx.Err()
}

// widgetStatus is the installer's silent widget predicate, independent of TV settings.
func (b *beam) widgetStatus(ctx context.Context, showID bool) int {
	b.logAs = "-"
	id, state := omarchy.Read(ctx).Preferred()
	if showID {
		fmt.Fprintln(b.stdout, id)
		return 0
	}
	switch state {
	case omarchy.Enabled:
		return 0
	case omarchy.Missing, omarchy.Disabled:
		return 1
	default:
		return 2
	}
}

// widgetMigrate is an explicit user request to switch from the archived widget.
func (b *beam) widgetMigrate(ctx context.Context) int {
	b.logAs = "-"
	home, err := os.UserHomeDir()
	onBar := false
	if err == nil {
		onBar, err = omarchy.InstallAndMigrate(ctx, home, omarchy.Run)
	}
	if err != nil {
		return b.die(err.Error())
	}
	if !onBar {
		how := "To put it there: "
		if omarchy.Stopped(ctx, omarchy.Run) {
			how = "Start Omarchy's shell, then run: "
		}
		fmt.Fprintln(b.stdout, "Rimokon widget is installed, but it isn't on the bar. "+how+"omarchy plugin enable "+omarchy.ID)
		return 0
	}
	fmt.Fprintln(b.stdout, "Rimokon widget is installed; existing bar settings kept.")
	return 0
}

// offerWidget offers to put Rimokon's widget on Omarchy's bar, where it isn't yet (Rimokon installed
// first, from the AUR say). Only in a terminal (in and out: omarchy plugin add and enable ask
// their own questions there) and only on a yes, so the bar's config is never changed unasked;
// nothing at all when Omarchy's shell can't be asked.
func (b *beam) offerWidget(ctx context.Context) error {
	if !onTerminal(os.Stdin) || !onTerminal(os.Stdout) {
		return nil
	}
	args := []string{"plugin", "add", omarchy.Repo, "--enable"}
	question := "add Rimokon's widget to the Omarchy bar?"
	id, state := omarchy.Read(ctx).Preferred()
	switch state {
	case omarchy.Unknown, omarchy.Enabled:
		return ctx.Err()
	case omarchy.Disabled:
		args, question = []string{"plugin", "enable", id}, "put Rimokon's widget on the Omarchy bar?"
	}
	cmd := "omarchy " + strings.Join(args, " ")
	fmt.Fprintln(b.stdout)
	if yes, err := b.yes(ctx, question+" ("+cmd+")", true); !yes || err != nil {
		return err
	}
	if onTheTerminal(ctx, os.Stdout, "omarchy", args...) != nil && ctx.Err() == nil {
		fmt.Fprintln(b.stderr, naming.Command()+": that didn't work; try: "+cmd)
	}
	return ctx.Err()
}

// onTerminal says whether f is a terminal: there's somebody to ask.
func onTerminal(f *os.File) bool {
	_, err := term.Get(f.Fd())
	return err == nil
}

// yes asks a question with a default, which is the answer when there's nobody to ask.
func (b *beam) yes(ctx context.Context, question string, def bool) (bool, error) {
	if !onTerminal(os.Stdin) {
		return def, nil
	}
	hint := " [y/N] "
	if def {
		hint = " [Y/n] "
	}
	answer, err := b.ask(ctx, question+hint)
	if answer == "" {
		return def && err == nil, err
	}
	return strings.HasPrefix(strings.ToLower(answer), "y"), err
}

// ask asks the user something, and is the line they answer. It reads no further: what setup
// runs (a pairing, sudo) asks its own questions on the same terminal.
func (b *beam) ask(ctx context.Context, question string) (string, error) {
	fmt.Fprint(b.stderr, question)
	in, release := term.Interruptible(os.Stdin)
	defer context.AfterFunc(ctx, release)()
	defer release()
	var line []byte
	for c := []byte{0}; ; {
		n, err := in.Read(c)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if n == 0 || err != nil {
			fmt.Fprintln(b.stderr)
			return "", exitCode(b.die(errNobody.Error()))
		}
		if c[0] == '\n' {
			return strings.Trim(string(line), " \t\r"), nil
		}
		line = append(line, c[0])
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
