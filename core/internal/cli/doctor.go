package cli

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/doctor"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// API is what this beam-core offers the bash beam (main's api), which beam doctor compares
// with what the bash beam needs.
var API int

// doctor is beam doctor [--json] (internal/doctor). It reads the config itself, so it can say
// what's wrong with one that stops every other command.
func (b *beam) doctor(ctx context.Context, args []string) int {
	if len(args) > 1 || len(args) == 1 && args[0] != "--json" {
		fmt.Fprintln(b.stderr, "usage: beam doctor [--json]")
		return 2
	}
	d := doctor.New()
	d.TV, d.Python = b.wantTV, cmp.Or(b.pythonExe, d.Python)
	d.API, d.Want = API, apiWanted(b.bashBeam())
	d.Command = func(word string) bool { return slices.Contains(bashCommands, word) }
	d.DevMode = b.devModeStatus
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

var coreAPI = regexp.MustCompile(`(?m)^BEAM_CORE_API=([0-9]+)$`)

// apiWanted is what the bash beam at script needs of beam-core, 0 when that can't be told.
func apiWanted(script string) int {
	text, err := os.ReadFile(script)
	if err != nil {
		return 0
	}
	m := coreAPI.FindSubmatch(text)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}

// devModeStatus is what beam devmode status prints for this LG TV, and whether it went well.
// LG's server is asked, not the TV.
func (b *beam) devModeStatus(ctx context.Context, tv *config.Dict) (said string, ok bool) {
	if plain, err := config.Source(); err == nil && plain { // a proxy the config sets is for this too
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
