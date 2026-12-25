package cli

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
)

// The router may give a saved TV's address to another TV (#252). Which TV it is there is told by
// the MAC address it gives, asked the way the saved line's mac= was got: each kind has its own
// (device.Identifier), and they don't compare across ways.

// identityTime is how long a TV has to say which it is.
const identityTime = 3 * time.Second

// identityOf is the MAC address the TV at the address of the saved TV c gives, asked the way
// c's line saved it: "" when it doesn't say, or its kind can't.
func identityOf(ctx context.Context, c device.Config) string {
	drv, err := device.Open(c)
	if err != nil {
		return ""
	}
	id, ok := drv.(device.Identifier)
	if !ok {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, identityTime)
	defer cancel()
	return id.Identity(ctx)
}

// isThe says whether the device found is the TV that c is, by the id it gives, and whether that can be told.
func isThe(ctx context.Context, c device.Config, d discover.Device) (same, told bool) {
	if c.Kind != d.Kind || ctx.Err() != nil {
		return false, false
	}
	if r := recogniser(c); r != nil {
		return r.Is(ctx, d.IP)
	}
	return false, false
}

// tvConfig is the TV saved as name, for its driver.
func tvConfig(name string, tv *config.Dict) device.Config {
	c := device.Config{Name: name, Kind: tv.Value("kind"), Host: tv.Value("host"), Fields: map[string]string{}}
	for _, k := range tv.Keys() {
		c.Fields[k] = tv.Value(k)
	}
	return c
}

// savedAs is the name the TV found is saved under in s, "" for a new one, and the TVs saved at
// its address that it isn't: they had it before. Of those saved there, it's the one whose MAC
// address it gives; one that saved another is another TV. With nothing to tell them apart, it's
// the first there of its kind, or else the first there (one saved for casting may be this TV,
// better recognised now). moves are those of the saved TVs that this one may be (tvMoves).
func savedAs(ctx context.Context, s *config.Dict, d discover.Device, moves []move) (name string, others []string) {
	names, all := config.TVs(s)
	var at []string
	for _, n := range names {
		if port := device.TVSetup().EndpointPort(all[n].Value("kind")); port != 0 && !config.DefaultAPIPort(all[n], port) {
			continue // discovery probes ECP at its standard port only
		}
		if all[n].Value("host") == d.IP {
			at = append(at, n)
		}
	}
	other := func(n string) int {
		if all[n].Value("kind") == d.Kind {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(at, func(a, b string) int { return cmp.Compare(other(a), other(b)) }) // its kind first
	nameOf := func(n string) string { return cmp.Or(all[n].Value("name"), n) }
	for _, n := range at {
		if same, told := isThe(ctx, tvConfig(n, all[n]), d); same {
			return nameOf(n), others
		} else if told {
			others = append(others, nameOf(n))
			continue
		}
		saved := all[n].Value("mac")
		if all[n].Value("kind") != d.Kind || config.NormMAC(saved) == "" {
			continue
		}
		switch got := identityOf(ctx, tvConfig(n, all[n])); {
		case got == "": // it doesn't say
		case discover.SameMAC(got, saved):
			return nameOf(n), others
		default:
			others = append(others, nameOf(n))
		}
	}
	if m := movedHere(d, moves); m != nil {
		return nameOf(m.name), others
	}
	for _, n := range at {
		if !slices.Contains(others, nameOf(n)) {
			return nameOf(n), others
		}
	}
	return "", others
}

// movedHere is the move that ends where d is, nil without one.
func movedHere(d discover.Device, moves []move) *move {
	i := slices.IndexFunc(moves, func(m move) bool { return m.to == d.IP && m.kind == d.Kind })
	if i < 0 {
		return nil
	}
	return &moves[i]
}

// knownAs gives the name a device found is set up under in s, "" for a new one: a TV by what it
// says it is (savedAs), unless setup would have to ask, a speaker by its address.
func knownAs(ctx context.Context, s *config.Dict, found []discover.Device) func(discover.Device) string {
	speakers := namesOf(s, speakerHosts(ctx, s, found))
	moves := slices.DeleteFunc(tvMoves(ctx, s, found), func(m move) bool { return m.ask })
	return func(d discover.Device) string {
		if isSpeaker(d) {
			return speakers(d)
		}
		name, _ := savedAs(ctx, s, d, moves)
		return name
	}
}
