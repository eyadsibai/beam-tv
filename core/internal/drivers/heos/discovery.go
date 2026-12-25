package heos

import (
	"context"
	"net/netip"

	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
)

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
