package heos

import (
	"context"
	"errors"
	"net/netip"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/speaker"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
)

// Search is what a HEOS speaker answers a search for.
const Search = "urn:schemas-denon-com:device:ACT-Denon:1"

// ID asks the speaker at c.Host for its player's id, whichever player pid= names: "" when it lists several
// and none at its address, and false when it doesn't answer as a speaker does.
func ID(ctx context.Context, c device.SpeakerConfig) (id string, said bool) {
	port, err := speaker.Port(c, defaultPort)
	if err != nil {
		return "", false
	}
	s := &Speaker{host: c.Host, port: port}
	err = s.player(ctx, func(_ *conn, pid string) error { id = pid; return nil })
	return id, err == nil || errors.Is(err, device.ErrCantDo)
}

// DiscoveryPlayer is a player described by the HEOS CLI. A reply can list
// players at other addresses; callers must confirm each independently.
type DiscoveryPlayer struct {
	IP                      netip.Addr
	PID, Group, Name, Model string
}

// ReadPlayers asks one literal address for the player list, without sending
// any command that changes the speaker. Discovery supplies its own deadline.
func ReadPlayers(ctx context.Context, ip netip.Addr) []DiscoveryPlayer {
	s := &Speaker{host: ip.String(), port: defaultPort}
	c, err := s.connect(ctx)
	if err != nil {
		return nil
	}
	defer c.close()
	_, payload, err := c.command("player/get_players")
	list, ok := payload.([]any)
	if err != nil || !ok {
		return nil
	}
	var out []DiscoveryPlayer
	for _, v := range list {
		p := jsonv.AsObject(v)
		pid := jsonv.Str(p.Get("pid"))
		host, _ := p.Get("ip").(string)
		addr, err := netip.ParseAddr(host)
		name, _ := p.Get("name").(string)
		model, _ := p.Get("model").(string)
		if err != nil || !addr.Is4() || !pidPattern.MatchString(pid) || name == "" || model == "" {
			continue
		}
		group := jsonv.Str(p.Get("gid"))
		if !pidPattern.MatchString(group) {
			group = ""
		}
		out = append(out, DiscoveryPlayer{IP: addr, PID: pid, Group: group, Name: name, Model: model})
	}
	return out
}
