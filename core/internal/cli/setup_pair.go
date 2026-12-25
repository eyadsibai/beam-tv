package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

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
		if err := b.asksTV(ctx, name, b.stderr); err != nil && ctx.Err() == nil {
			b.advise(ctx, d.Kind, d.IP, err)
			return b.quit("couldn't connect to %s; run rimokon setup again", d.Name)
		}
	case "samsung":
		if host := config.OtherAddress("samsung"); host != "" && host != d.IP {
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
		case errors.Is(err, device.ErrPairPromptTimeout):
			b.advise(ctx, d.Kind, d.IP, err)
			return b.quit("pairing prompt on %s timed out; run rimokon setup again", d.Name)
		case errors.Is(err, device.ErrNotPaired):
			fmt.Fprintln(b.stderr, prompt)
			return pairTV()
		case device.PairCauseOf(err) != device.PairUnknown:
			b.advise(ctx, d.Kind, d.IP, err)
			return b.quit("couldn't check pairing with %s (%s); run rimokon setup again", d.Name, err)
		default:
			b.advise(ctx, d.Kind, d.IP, err)
			return b.quit("couldn't check pairing with %s (%s). Is it on? Turn it on, then run rimokon setup again", d.Name, err)
		}
	case "androidtv":
		// The connection saves the fingerprint of the TV that's there now, as pairing does
		if err := os.Remove(pair.Path("androidtv", name, "fingerprint")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return b.quit("couldn't replace the TV's fingerprint: %s", config.Describe(err))
		}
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
		if device.About(d.Kind).ControlOnly {
			// No pairing is needed. Keep the profile even with mobile control
			// blocked, so the owner can enable it and try again.
			if c := b.openTV(name); c != nil {
				_, _ = c.tvStatusResult(ctx, io.Discard, b.stderr)
			}
			return ctx.Err()
		}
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
	cfg := device.Config{Kind: config.DefaultKind}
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
	return b.asksTV(ctx, name, stderr) == nil
}

var errNotAsked = errors.New("the TV wasn't asked")

// asksTV is answers, with what went wrong.
func (b *beam) asksTV(ctx context.Context, name string, stderr io.Writer) error {
	failed := make(chan error, 1)
	ok := soon(ctx, func() bool {
		if s, err := config.Settings(); err == nil {
			if _, all := config.TVs(s); all[name] != nil && all[name].Value("kind") == "dlna" {
				_, err := dlna.State(ctx, cmp.Or(config.OtherAddress("dlna"), all[name].Value("host")))
				return err == nil
			}
		}
		c := b.openTV(name)
		if c == nil {
			return false
		}
		_, err := c.tvStatusResult(ctx, io.Discard, stderr)
		if err != nil {
			failed <- err
		}
		return err == nil
	})
	if ok {
		return nil
	}
	select {
	case err := <-failed:
		return err
	default:
		return errNotAsked
	}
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
		case device.SetupPairer:
			line, err = p.PairForSetup(ctx, address, b.stderr)
		case device.AddressPairer:
			line, err = p.PairAt(ctx, address, b.stderr)
		default:
			return false
		}
		if err != nil {
			if ctx.Err() == nil {
				c.cantPairWith(ctx, address, err)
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
