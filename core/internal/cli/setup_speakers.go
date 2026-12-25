package cli

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

// lookUpHost and speakerLookupTime, for all the names together, are changed by tests.
var (
	lookUpHost        = netdial.LookupIPAddr
	speakerLookupTime = 2 * time.Second
)

// savedHosts are the addresses now of the host names speakers are saved by. A search finds a
// speaker by its address, so without them one saved by name would look like another.
type savedHosts map[string][]string

// speakerHosts looks up the names the speakers in s are saved by: only those of a kind that was
// found, and none with discovery off, as a name may be asked of the whole network.
func speakerHosts(ctx context.Context, s *config.Dict, found []discover.Device) savedHosts {
	if discover.Off() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, speakerLookupTime)
	defer cancel()
	var (
		hosts = savedHosts{}
		asked = map[string]bool{}
		mu    sync.Mutex
		wg    sync.WaitGroup
	)
	_, speakers := config.Speakers(s)
	for _, sp := range speakers {
		host := sp.Value("host")
		if _, err := netip.ParseAddr(host); err == nil || host == "" || asked[host] ||
			!slices.ContainsFunc(found, func(d discover.Device) bool { return d.Kind == speakerKind(sp) }) {
			continue
		}
		asked[host] = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			ips, err := lookUpHost(ctx, host)
			if err != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, ip := range ips {
				hosts[host] = append(hosts[host], addressText(ip))
			}
		}()
	}
	wg.Wait()
	return hosts
}

// addressText is ip as a search writes it.
func addressText(ip net.IPAddr) string {
	a, _ := netip.AddrFromSlice(ip.IP)
	return a.Unmap().String()
}

// is says whether a speaker saved with host is at address.
func (h savedHosts) is(host, address string) bool {
	return host == address || slices.Contains(h[host], address)
}

// in says whether a speaker saved with host is d, or in the group d stands for.
func (h savedHosts) in(host string, d discover.Device) bool {
	return d.AtAddress(host) || slices.ContainsFunc(h[host], d.AtAddress)
}

// speakerKind is a saved speaker's kind: a Sonos when none is saved, as for its commands.
func speakerKind(sp *config.Dict) string { return or(sp.Value("kind"), config.DefaultSpeakerKind) }

// followSpeakers saves the new address of each saved speaker that was found at another one (moveOf), and asks
// about one whose address another speaker has now: whether any moved, and the addresses of those that give a
// saved one's id and aren't it.
func (b *beam) followSpeakers(ctx context.Context, s *config.Dict, found []discover.Device) (moved bool, doubtful []string, err error) {
	names, speakers := config.Speakers(s)
	var (
		known   []device.SpeakerConfig
		moves   []move
		another = map[string]bool{} // by name
	)
	for _, name := range names {
		c, ok := speakerOf(speakers[name])
		if !ok {
			continue
		}
		who := follow.KnownSpeaker(c)
		if who == nil {
			continue
		}
		var at []string // where speakers of its kind are
		for _, d := range found {
			if d.Kind == c.Kind && isSpeaker(d) {
				at = append(at, d.IP)
				for _, m := range d.Members {
					at = append(at, m.IP)
				}
			}
		}
		if slices.Contains(at, c.Host) {
			same, told := who.Is(ctx, c.Host)
			if !told {
				continue
			}
			another[name] = !same
		}
		known, moves = append(known, c), append(moves, moveOf(ctx, who, name, c.Kind, c.Host, at))
	}
	if ctx.Err() != nil {
		return false, nil, ctx.Err()
	}
	moves = settled(moves)
	doubtful = contested(moves)
	for i, m := range moves {
		c := known[i]
		if m.claims != nil {
			b.sayClaims(m)
			continue
		}
		if m.to != "" {
			yes, err := b.isMoved(ctx, m)
			if err != nil {
				return moved, nil, err
			}
			if yes {
				if _, err := config.MoveSpeaker(c.Kind, c.Name, m.from, m.to); err != nil {
					b.failed(err)
					continue
				}
				moved = true
				b.sayMoved(m)
				c.Host = m.to
				follow.LearnSpeaker(ctx, c)
				continue
			}
			doubtful = append(doubtful, m.to)
		}
		if another[c.Name] {
			yes, err := b.yes(ctx, fmt.Sprintf("another speaker answers at the address of '%s' (%s). Is it '%s' from now on?", c.Name, c.Host, c.Name), false)
			if err != nil {
				return moved, nil, err
			}
			if yes {
				follow.LearnSpeaker(ctx, c)
			}
		}
	}
	return moved, doubtful, nil
}

// A missing speaker may be asleep or hidden by a firewall. Its saved
// settings (including any TV link) still belong to the user.
func (b *beam) reportMissingSpeakers(s *config.Dict, hosts savedHosts, found []discover.Device, want string) {
	names, speakers := config.Speakers(s)
	for _, name := range names {
		sp := speakers[name]
		host := sp.Value("host")
		if want != "" && !hosts.is(host, want) {
			continue
		}
		if !slices.ContainsFunc(found, func(d discover.Device) bool {
			return isSpeaker(d) && d.Kind == speakerKind(sp) && hosts.in(host, d)
		}) {
			fmt.Fprintf(b.stdout, "saved speaker '%s' wasn't found; keeping it\n", discover.Clean(name))
		}
	}
}

// nameGroupedRooms names the rooms a search found but lists only as a group, which setup doesn't
// offer: nobody should think that they weren't found.
func (b *beam) nameGroupedRooms(found []discover.Device, setUpAs func(discover.Device) string) {
	for _, d := range found {
		rooms := groupedRooms(d)
		if len(rooms) == 0 {
			continue
		}
		group := d.Name
		if known := setUpAs(d); known != "" {
			group = discover.Clean(known) // so the one listed for the group isn't offered either
			rooms = append([]discover.Member{{IP: d.IP, Name: d.Name}}, rooms...)
		}
		var list []string
		add := ""
		for _, m := range rooms {
			if setUpAs(discover.Device{IP: m.IP, Kind: d.Kind}) == "" {
				list, add = append(list, m.Name+" ("+m.IP+")"), m.IP
			}
		}
		which := "it"
		if len(list) > 1 {
			which, add = "one", "<its address>"
		}
		if len(list) > 0 {
			fmt.Fprintf(b.stdout, "also found, grouped with %s: %s. To add %s: rimokon setup %s\n", group, strings.Join(list, ", "), which, add)
		}
	}
}

// groupedRooms are the other rooms in the group d stands for.
func groupedRooms(d discover.Device) []discover.Member {
	return slices.DeleteFunc(slices.Clone(d.Members), func(m discover.Member) bool { return m.Bonded })
}

// saveSpeakers saves the speakers found that aren't yet, each named after its room. Those at the doubtful
// addresses (followSpeakers) are asked about one by one.
func (b *beam) saveSpeakers(ctx context.Context, found []discover.Device, doubtful []string) error {
	var save []discover.Device
	var list []string
	for _, d := range found {
		if !slices.Contains(doubtful, d.IP) {
			save, list = append(save, d), append(list, d.Name+" "+d.IP)
		}
	}
	if len(save) > 0 {
		yes, err := b.yes(ctx, "save the speakers found ("+strings.Join(list, ", ")+")?", true)
		if err != nil {
			return err
		}
		if !yes {
			save = nil
		}
	}
	for _, d := range found {
		if !slices.Contains(doubtful, d.IP) {
			continue
		}
		yes, err := b.asNew(ctx, d, "speaker")
		if err != nil {
			return err
		}
		if yes {
			save = append(save, d)
		}
	}
	for _, d := range save {
		s, err := config.Settings()
		if err != nil {
			return err
		}
		taken, _ := config.Speakers(s)
		name := freshName(d.Name, d.Kind, taken)
		if err := config.AddSpeaker(name, d.Kind, d.IP); err != nil {
			key, value := config.SpeakerSetting(s, name, d.Kind, d.IP)
			return b.cantSave(err, key+"="+py.ShellQuote(value))
		}
		follow.LearnSpeaker(ctx, device.SpeakerConfig{Name: name, Kind: d.Kind, Host: d.IP})
	}
	return nil
}

// offerSpeakers asks which speaker plays the sound of the TVs set up now, or, without one, of the
// current TV: those it asked about.
func (b *beam) offerSpeakers(ctx context.Context, names []string) (tvs []string, err error) {
	if len(names) == 0 {
		s, err := config.Settings()
		if err != nil {
			return nil, err
		}
		if tv, err := config.ResolveTV(s.Value("BEAM_TV"), s); err == nil && tv != nil {
			names = []string{tv.Value("name")}
		}
	}
	for _, tv := range names {
		if err := b.offerSpeaker(ctx, tv); err != nil {
			return nil, err
		}
	}
	return names, nil
}

// offerSpeaker asks which speaker plays a TV's sound, when it has none.
func (b *beam) offerSpeaker(ctx context.Context, tvName string) error {
	s, err := config.Settings()
	if err != nil {
		return err
	}
	names, speakers := config.Speakers(s)
	_, tvs := config.TVs(s)
	tv := tvs[tvName]
	if len(names) == 0 || tv == nil || config.LinkedSpeaker(tv) != "" {
		return nil
	}
	pick := names[0]
	if len(names) == 1 {
		if yes, err := b.yes(ctx, fmt.Sprintf("send %s's volume and mute to the speaker %s?", tvName, pick), true); !yes || err != nil {
			return err
		}
	} else {
		if !onTerminal(os.Stdin) {
			return nil
		}
		for i, n := range names {
			fmt.Fprintf(b.stdout, "  %d) %s — %s  (%s)\n", i+1, n, speakers[n].Value("host"), speakers[n].Value("kind"))
		}
		answer, err := b.ask(ctx, fmt.Sprintf("Which speaker plays %s's sound? [1-%d, Enter for the TV's own] ", tvName, len(names)))
		if err != nil {
			return err
		}
		i := choice(answer, len(names))
		if i < 0 {
			return nil
		}
		pick = names[i]
	}
	if err := config.LinkSpeaker(tvName, pick); err != nil {
		field := "speaker"
		if speakers[pick].Value("kind") == "sonos" {
			field = "sonos"
		}
		tv.Set(field, pick)
		return b.cantSave(err, config.TVPrefix+tvName+"="+py.ShellQuote(config.FormatTV(tv)))
	}
	return nil
}
