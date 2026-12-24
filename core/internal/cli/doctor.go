package cli

import (
	"bytes"
	"context"
	"fmt"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/doctor"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// doctor is beam doctor [--json] (internal/doctor). It reads the config itself, so it can say
// what's wrong with one that stops every other command.
func (b *beam) doctor(ctx context.Context, args []string) int {
	if err := config.LegacyPending(); err != nil {
		return b.failed(err)
	}
	if len(args) > 1 || len(args) == 1 && args[0] != "--json" {
		fmt.Fprintln(b.stderr, "usage: rimokon doctor [--json]")
		return 2
	}
	d := doctor.New()
	d.TV = b.wantTV
	d.Command = isCommand
	d.DevMode = b.devModeStatus
	d.InStandby = inStandby
	r := d.Run(ctx)
	if len(args) == 1 {
		fmt.Fprintln(b.stdout, r.JSON())
	} else {
		fmt.Fprintln(b.stdout, r.Text())
	}
	if !r.OK() {
		return 1
	}
	return 0
}

// inStandby is whether this TV says it's in standby, of a kind that tells anybody (Samsung).
func inStandby(ctx context.Context, tv *config.Dict) bool {
	drv, err := device.Open(tvConfig(tv.Value("name"), tv))
	if err != nil {
		return false
	}
	s, ok := drv.(device.StandbyTeller)
	return ok && s.InStandby(ctx)
}

// devModeStatus is what beam devmode status prints for this LG TV, and whether it went well.
// LG's server is asked, not the TV.
func (b *beam) devModeStatus(ctx context.Context, tv *config.Dict) (said string, ok bool) {
	if config.Plain() == nil { // a proxy the config sets is for this too
		_ = b.export(tv)
	}
	return b.tvSays(ctx, tv, func(c *command) int { return c.devmodeOn(ctx, c.drv, []string{"status"}) })
}

// tvSays is what a command prints for this TV, and whether it went well.
func (b *beam) tvSays(ctx context.Context, tv *config.Dict, do func(c *command) int) (said string, ok bool) {
	cfg := device.Config{Name: tv.Value("name"), Kind: tv.Value("kind"), Host: tv.Value("host"), Fields: map[string]string{}}
	for _, k := range tv.Keys() {
		cfg.Fields[k] = tv.Value(k)
	}
	type answer struct {
		said string
		ok   bool
	}
	a := asked(ctx, drivenTV{*b, cfg}, func(c *command) answer {
		var out bytes.Buffer
		own := *c.beam
		own.stdout, own.stderr = &out, &out
		c.beam = &own
		code := do(c)
		return answer{out.String(), code == 0}
	})
	return a.said, a.ok
}
