package cli

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
)

// A device that isn't paired is known by the id it gives (device.Recogniser), and anything on the network can
// give that one. So setup, which looks further than the MAC address, moves a saved device only when nothing
// speaks against it: its saved address doesn't answer with the id any more, one device alone claims it, and
// that one has the MAC address known, or none that can be told. With another MAC address the user is asked.
// Whatever gives the id and isn't the device saved isn't set up as a new one either, unless the user says so.

// move is what setup makes of a saved device's id being given at another address.
type move struct {
	name, kind string
	from, to   string   // to is "" when it stays where it is
	ask        bool     // it has another MAC address
	claims     []string // the addresses of those that claim to be it, when that's more than one
}

// moveOf is who's move among the addresses at which devices of its kind answered: the zero one when none of
// them gives its id.
func moveOf(ctx context.Context, who device.Recogniser, name, kind, host string, at []string) move {
	var claims []string
	for _, ip := range at {
		if ip == host || slices.Contains(claims, ip) {
			continue
		}
		if same, _ := who.Is(ctx, ip); same {
			claims = append(claims, ip)
		}
	}
	if len(claims) == 0 {
		return move{}
	}
	if same, _ := who.Is(ctx, host); same { // asked there itself: the search may have missed it
		claims = append([]string{host}, claims...)
	}
	m := move{name: name, kind: kind, from: host}
	if len(claims) > 1 {
		m.claims = claims
		return m
	}
	m.to = claims[0]
	same, told := who.SameCard(m.to)
	m.ask = told && !same
	return m
}

// contested are the addresses that claim to be a saved device, and aren't where it's saved, in the moves that
// come to nothing.
func contested(moves []move) (at []string) {
	for _, m := range moves {
		for _, ip := range m.claims {
			if ip != m.from {
				at = append(at, ip)
			}
		}
	}
	return at
}

// settled is moves without those to a contested address: a device saved twice may be looked for from an address
// that nothing answers at, while its other one still gives the id.
func settled(moves []move) []move {
	at := contested(moves)
	for i, m := range moves {
		if m.to == "" || !slices.Contains(at, m.to) {
			continue
		}
		for _, other := range moves {
			if slices.Contains(other.claims, m.to) {
				moves[i].to, moves[i].ask, moves[i].claims = "", false, other.claims
				break
			}
		}
	}
	return moves
}

// tvMoves are the moves of the saved TVs that aren't paired, among those found.
func tvMoves(ctx context.Context, s *config.Dict, found []discover.Device) (moves []move) {
	names, all := config.TVs(s)
	for _, n := range names {
		c := tvConfig(n, all[n])
		var at []string
		for _, d := range found {
			if d.Kind == c.Kind {
				at = append(at, d.IP)
			}
		}
		who := recogniser(c)
		if who == nil || len(at) == 0 || ctx.Err() != nil {
			continue
		}
		if m := moveOf(ctx, who, n, c.Kind, c.Host, at); m.name != "" {
			moves = append(moves, m)
		}
	}
	return settled(moves)
}

// recogniser is the TV's driver when it tells its TV by an id, nil for another.
func recogniser(c device.Config) device.Recogniser {
	drv, err := device.Open(c)
	if err != nil {
		return nil
	}
	r, _ := drv.(device.Recogniser)
	return r
}

// sayClaims says that more than one device claims to be the one saved, which moves nothing.
func (b *beam) sayClaims(m move) {
	fmt.Fprintf(b.stdout, "more than one device says it's '%s' (%s), so '%s' keeps its address, %s\n", m.name, strings.Join(m.claims, ", "), m.name, m.from)
}

// asNew asks whether a device that gives a saved one's id, and isn't that one, is to be set up all the same.
// what is "TV" or "speaker". Without a terminal it isn't.
func (b *beam) asNew(ctx context.Context, d discover.Device, what string) (bool, error) {
	yes, err := b.yes(ctx, fmt.Sprintf("set up %s (%s) as a new %s all the same?", d.Name, d.IP, what), false)
	if yes || err != nil {
		return yes, err
	}
	skipped := fmt.Sprintf("%s (%s) isn't set up", d.Name, d.IP)
	if !onTerminal(os.Stdin) {
		skipped += ". If it's a " + what + " of yours, run rimokon setup in a terminal"
	}
	fmt.Fprintln(b.stdout, skipped)
	return false, nil
}

func (b *beam) sayMoved(m move) {
	fmt.Fprintf(b.stdout, "'%s' has another address now: %s (it was %s)\n", m.name, m.to, m.from)
}

// isMoved asks about a device with another MAC address: whether it's the one saved. Without a terminal it isn't.
func (b *beam) isMoved(ctx context.Context, m move) (bool, error) {
	if !m.ask {
		return true, nil
	}
	fmt.Fprintf(b.stdout, "%s gives the ID of '%s', but its MAC address isn't the one saved. That's right if '%s' went from Wi-Fi to a cable, or back.\n", m.to, m.name, m.name)
	yes, err := b.yes(ctx, "Is it '"+m.name+"'?", false)
	if yes || err != nil {
		return yes, err
	}
	stays := fmt.Sprintf("'%s' keeps its address, %s", m.name, m.from)
	if !onTerminal(os.Stdin) {
		stays += ". To change it, run rimokon setup in a terminal"
	}
	fmt.Fprintln(b.stdout, stays)
	return false, nil
}
