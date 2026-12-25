package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// setUpTVs lists the TVs found, asks which to set up, and does: their names, the first of them
// the current TV now. s are the settings they're known by.
func (b *beam) setUpTVs(ctx context.Context, tvs []discover.Device, s *config.Dict) ([]string, error) {
	as := make([]string, len(tvs))
	others := make([][]string, len(tvs))
	moves := tvMoves(ctx, s, tvs)
	moved := make([]*move, len(tvs))
	labels := make([]string, len(tvs))
	for i, d := range tvs {
		as[i], others[i] = savedAs(ctx, s, d, moves)
		labels[i] = as[i]
		if m := movedHere(d, moves); m != nil && m.name == as[i] {
			moved[i] = m
			if m.ask {
				labels[i] = ""
			}
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	for _, m := range moves {
		if m.claims != nil {
			b.sayClaims(m)
		}
	}
	b.showTVs(tvs, labels)
	picked, err := b.pickTVs(ctx, len(tvs))
	if err != nil {
		return nil, err
	}
	var names []string
	doubtful := contested(moves)
	for _, i := range picked {
		doubt := slices.Contains(doubtful, tvs[i].IP)
		if moved[i] != nil {
			yes, err := b.isMoved(ctx, *moved[i])
			if err != nil {
				return nil, err
			}
			if !yes {
				moved[i], doubt = nil, true
				as[i], others[i] = savedAs(ctx, s, tvs[i], nil)
			}
		}
		// It would be the current TV from now on. One that's saved here already stays as it is
		if doubt && !savedHere(s, as[i], tvs[i]) {
			yes, err := b.asNew(ctx, tvs[i], "TV")
			if err != nil {
				return nil, err
			}
			if !yes {
				continue
			}
		}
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
		if moved[i] != nil && name == as[i] {
			b.sayMoved(*moved[i])
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	if _, err := config.UseTV(names[0]); err != nil {
		return nil, b.cantSave(err, "BEAM_TV="+names[0])
	}
	return names, nil
}

// savedHere says whether name is a TV of d's kind saved at d's address.
func savedHere(s *config.Dict, name string, d discover.Device) bool {
	_, all := config.TVs(s)
	tv := all[name]
	return tv != nil && tv.Value("kind") == d.Kind && tv.Value("host") == d.IP
}

// showTVs lists the TVs found, a numbered row each, with the names as they're saved under.
func (b *beam) showTVs(tvs []discover.Device, as []string) {
	fmt.Fprintln(b.stdout)
	for i, d := range tvs {
		about := device.About(d.Kind)
		what := cmp.Or(about.SetupWords, "casting only")
		if about.Cast == device.ByCastField && d.Cast != "" {
			what += ", Google Cast"
		}
		row := fmt.Sprintf("  %d) %s — %s  (%s)", i+1, d.Name, d.IP, what)
		if as[i] != "" {
			row += "  [set up as " + as[i] + "]"
		}
		fmt.Fprintln(b.stdout, row)
	}
	fmt.Fprintln(b.stdout)
}

// pickTVs asks which of the n TVs listed to set up, from 0: the only one isn't asked about.
func (b *beam) pickTVs(ctx context.Context, n int) (picked []int, err error) {
	for i := range n {
		picked = append(picked, i)
	}
	if n == 1 {
		return picked, nil
	}
	if !onTerminal(os.Stdin) {
		return nil, b.quit("found %d TVs; pick one: rimokon setup <ip>", n)
	}
	answer, err := b.ask(ctx, fmt.Sprintf("Which TV? [1-%d, or a for all] ", n))
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(strings.ToLower(answer), "a") {
		return picked, nil
	}
	i := choice(answer, n)
	if i < 0 {
		return nil, b.quit("no TV %s", discover.Clean(answer))
	}
	return []int{i}, nil
}

// setUpTV pairs one TV and saves it: its name. as is the one it has already, "" for a new TV;
// taken are those given in this run. One that isn't paired in the end leaves the settings and
// the keys as they were.
func (b *beam) setUpTV(ctx context.Context, d discover.Device, as string, taken []string) (string, error) {
	name, err := b.keepName(ctx, d, as)
	if err != nil {
		return "", err
	}
	var replacementMAC string
	isNew := name == ""
	if isNew {
		if name, replacementMAC, err = b.askName(ctx, d, taken); err != nil {
			return "", err
		}
	}
	err = b.orPutBack(ctx, name, d.IP, isNew, func() error {
		if replacementMAC != "" {
			return config.SetTVFields(d.Kind, name, "", config.Field{Key: "mac", Value: replacementMAC})
		}
		if isNew && device.About(d.Kind).ConfirmEndpoint {
			return device.TVSetup().AddTV(name, d.Kind, d.IP, true)
		}
		return b.saveTV(d, name)
	}, func() error {
		b.current(name)
		fmt.Fprintf(b.stderr, "setting up %s (%s) as %s\n", d.Name, d.IP, name)
		if replacementMAC != "" {
			// Pair afresh. The previous TV's key must not go to its replacement.
			c := b.openTV(name)
			if c == nil {
				return b.quit("couldn't open %s; run rimokon setup again", d.Name)
			}
			if code := c.pair(ctx, nil); code != 0 {
				return exitCode(code)
			}
			return nil
		}
		return b.pairNew(ctx, d, name)
	})
	if err != nil {
		return "", err
	}
	return name, b.oncePaired(ctx, d, name)
}

// saveTV saves the TV found as name; where it can't, nothing is.
func (b *beam) saveTV(d discover.Device, name string) error {
	err := device.TVSetup().AddTV(name, d.Kind, d.IP)
	if err == nil {
		return nil
	}
	s, serr := config.Settings()
	if serr != nil {
		return err
	}
	lines := []string{config.TVPrefix + name + "=" + py.ShellQuote(config.FormatTV(device.TVSetup().NewTV(s, name, d.Kind, d.IP)))}
	if s.Value("BEAM_TV") == "" {
		lines = append(lines, "BEAM_TV="+name)
	}
	return b.cantSave(err, lines...)
}

// oncePaired is what a TV that's set up is asked: whatever ends it here, the TV stays.
func (b *beam) oncePaired(ctx context.Context, d discover.Device, name string) error {
	about := device.About(d.Kind)
	if !about.Remote || !about.Casts() {
		b.learn(ctx, name)
		return ctx.Err()
	}
	if about.NetworkDebugging {
		if err := b.offerADB(ctx, d, name); err != nil {
			return err
		}
	}
	if about.Cast == device.ByCastField {
		b.noteCast(name, d.Cast)
	}
	b.answers(ctx, name, io.Discard) // learns its MAC, for turning it on
	return ctx.Err()
}

// learn has a TV that isn't paired known by its id from now on (device.Recogniser).
func (b *beam) learn(ctx context.Context, name string) {
	s, err := config.Settings()
	if err != nil {
		return
	}
	_, all := config.TVs(s)
	drv, err := device.Open(tvConfig(name, all[name]))
	if err != nil {
		return
	}
	if r, ok := drv.(device.Recogniser); ok {
		r.Learn(ctx)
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

// noteCast has beam cast go over Google Cast to an Android TV with Chromecast built in (most
// don't do DLNA), unless it was set to go over DLNA (cast=no).
func (b *beam) noteCast(name, id string) {
	if id == "" {
		return
	}
	s, err := config.Settings()
	if err == nil {
		_, all := config.TVs(s)
		if said := all[name].Value("cast"); said != "" && !config.CastOn(said) {
			return
		}
		err = config.SetCast(name, id)
	}
	if err != nil {
		b.failed(err)
		fmt.Fprintf(b.stderr, "%s: couldn't note that %s takes Google Cast\n", naming.Command(), name)
	}
}
