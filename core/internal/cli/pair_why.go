package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/doctor"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

// cantPairWith says why this TV, at address ("": the one it's set up with), didn't pair, and what
// to do about it (#758): the exit code.
func (c *command) cantPairWith(ctx context.Context, address string, err error) int {
	code := c.say(err)
	if address == "" {
		address = config.OtherAddress(c.kind)
	}
	if address == "" && c.settings != nil {
		_, tvs := config.TVs(c.settings)
		if tv := tvs[c.tv]; tv != nil {
			address = tv.Value("host")
		}
	}
	c.advise(ctx, c.kind, address, err)
	return code
}

// advise adds what to do about err, from pairing or connecting with the TV of this kind ("": it
// isn't known) at address. It goes past the log, whose line is the last one that was said: err.
func (b *beam) advise(ctx context.Context, kind, address string, err error) {
	var way func() device.Way
	if err == nil || errors.Is(err, device.ErrUnreachable) || errors.Is(err, device.ErrNoAnswer) {
		way = func() device.Way { return doctor.WayTo(ctx, kind, address) }
	}
	b.sayAdvice(device.PairFailed(kind, err, way))
}

func (b *beam) sayAdvice(lines []string) {
	out := b.stderr
	if last, ok := out.(*rimokonlog.LastLine); ok {
		out = last.W
	}
	for _, line := range lines {
		fmt.Fprintln(out, line)
	}
}
