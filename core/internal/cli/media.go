package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

// The media keys, pairing and LG's Developer Mode: beam play|pause|stop|ff|rew, beam pair
// and beam devmode.

// media is beam play, pause, stop, ff or rew: the TV's media controls.
func (c *command) media(ctx context.Context, action string) int {
	s, code := c.connect(ctx, c.stderr)
	if code != 0 {
		return code
	}
	defer s.Close()
	m, ok := s.(device.MediaKeys)
	if !ok {
		return c.cantDo(action)
	}
	if err := m.Media(ctx, action); err != nil {
		return c.gone(action, err)
	}
	return 0
}

// pair is beam pair: pair with the TV again, even with a key it takes (the TV asks). A
// driver with its own pairing (Pairer) pairs its way; with an address, it pairs the TV
// there and adds it to the config (AddressPairer). A kind that can't refuses the address,
// rather than pair with the current TV instead.
func (c *command) pair(ctx context.Context, args []string) int {
	if p, ok := c.drv.(device.CodePairer); ok {
		return c.pairWithCode(ctx, p, args)
	}
	a, at := c.drv.(device.AddressPairer)
	if len(args) > 0 && !at {
		name := c.tv
		if name == "" {
			name = "current TV"
		}
		how := "to set up the TV at an address: rimokon setup <ip>"
		if there := c.tvAt(args[0]); there != "" {
			how = fmt.Sprintf("the TV at %s is the %s: rimokon -t %s pair", args[0], there, there)
		}
		fmt.Fprintf(c.stderr, "%s: rimokon pair takes no address for the %s (%s); %s\n", naming.Command(), name, c.drv.Info().Kind, how)
		return 2
	}
	if p, ok := c.drv.(device.Pairer); ok {
		pair, address := p.Pair, ""
		if len(args) > 0 {
			address = args[0]
			pair = func(ctx context.Context, out io.Writer) (string, error) { return a.PairAt(ctx, address, out) }
		}
		// Ctrl-C, a SIGTERM or a SIGHUP ends the pairing, so its own clean-up runs (the
		// file it pairs into, which may hold the new token), then beam. The next signals wait
		// for that clean-up: one Ctrl-C can come twice (from the process group, and from the
		// bash beam's supervisor passing it on), and the second at SIGINT's default used to end
		// beam before it (#391)
		ctx, catching := untilSignalWithCleanUp(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer catching.stop()
		line, err := pair(ctx, c.stdout)
		if err != nil {
			catching.last()
			if ctx.Err() != nil { // ended by the signal, not the TV
				return c.stopped(ctx)
			}
			return c.cantPairWith(ctx, address, err)
		}
		fmt.Fprintln(c.stdout, line)
		return 0
	}
	if w, ok := c.drv.(device.Prompter); ok {
		w.PromptTo(c.stderr)
	}
	s, err := c.drv.Connect(ctx, device.PairAgain)
	if err != nil {
		return c.cantPairWith(ctx, "", err)
	}
	s.Close()
	fmt.Fprintln(c.stdout, "paired.")
	return 0
}

// tvAt is the name of another TV than this one that's set up at address, "" when there's none.
func (c *command) tvAt(address string) string {
	if c.settings == nil {
		return ""
	}
	names, tvs := config.TVs(c.settings)
	for _, n := range names {
		if n != c.tv && tvs[n].Value("host") == address {
			return n
		}
	}
	return ""
}

// pairWithCode is beam pair [address] on a TV that shows a code to type (device.
// CodePairer): the code is read from stdin. Ctrl-C, a SIGTERM or a SIGHUP ends it, then beam by the
// signal, so that beam setup and a script's loop around it don't go on as if the TV were paired.
func (c *command) pairWithCode(ctx context.Context, p device.CodePairer, args []string) int {
	ctx, catching := untilSignal(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer catching.stop()
	address := ""
	if len(args) > 0 {
		address = args[0]
	}
	line, err := p.PairWithCode(ctx, address, os.Stdin, c.stdout)
	if err != nil {
		catching.last()
		if ctx.Err() != nil { // ended by the signal, not the TV
			return c.stopped(ctx)
		}
		return c.cantPairWith(ctx, address, err)
	}
	fmt.Fprintln(c.stdout, line)
	return 0
}

// devmode is beam devmode [renew [--quiet] | status | fetch | set <token> | gui | install moonlight]: LG
// Developer Mode's session. beam devmode renew with no TV named (the weekly timer's)
// renews every LG TV with a token saved, and the current TV when none has one.
func (c *command) devmode(ctx context.Context, args []string) int {
	if len(args) > 0 && args[0] == "renew" && c.wantTV == "" {
		names, tvs := config.TVs(c.settings)
		code, found := 0, false
		for _, name := range names {
			tv := tvs[name]
			kind := tv.Value("kind")
			if !device.About(kind).DevMode {
				continue
			}
			if st, err := os.Stat(pair.Path(kind, name, "devmode-token")); err != nil || st.Size() == 0 {
				continue
			}
			found = true
			cfg := device.Config{Name: name, Kind: kind, Host: tv.Value("host"), Fields: map[string]string{}}
			for _, k := range tv.Keys() {
				cfg.Fields[k] = tv.Value(k)
			}
			// Said as this TV's, whatever the current one is
			its := &command{beam: c.beam, tv: name, kind: kind, spk: c.spk}
			drv, err := device.Open(cfg)
			if err != nil {
				code = max(code, its.say(err))
				continue
			}
			its.drv = drv
			if its.devmodeOn(ctx, drv, args) != 0 {
				code = 1
			}
		}
		if found {
			return code
		}
	}
	if c.kind != "" && !device.About(c.kind).DevMode {
		return c.die("devmode is for LG webOS TVs only")
	}
	return c.devmodeOn(ctx, c.drv, args)
}

func (c *command) devmodeOn(ctx context.Context, drv device.Driver, args []string) int {
	d, ok := drv.(device.DevModer)
	if !ok {
		return c.cantDo("renew a developer mode")
	}
	if err := d.DevMode(ctx, args, c.stdout); err != nil {
		return c.say(err)
	}
	return 0
}
