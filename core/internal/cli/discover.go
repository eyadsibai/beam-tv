package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"time"
	"unicode"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

// wanted is what's given to beam setup, without the spaces around it: an address in numbers, or
// an HDMI-CEC adapter (auto, or its device). The error says it's neither.
func wanted(given string) (string, error) {
	want := strings.TrimSpace(given)
	if want == "" || isAdapter(want) {
		return want, nil
	}
	if a, err := netip.ParseAddr(want); err != nil || !a.Is4() {
		return "", fmt.Errorf("'%s' isn't an address Rimokon can ask; give the TV's in numbers, like 192.168.1.20", discover.Clean(want))
	}
	return want, nil
}

func isAdapter(want string) bool { return want == "auto" || strings.HasPrefix(want, "/") }

// discover is beam discover: the TVs and speakers on the network, each with the name it's set
// up under. s is the config.
func (b *beam) discover(asJSON bool, s *config.Dict) error {
	var err error
	code := b.stoppably(context.Background(), func(ctx context.Context) int {
		err = b.discoverUntil(ctx, asJSON, s)
		return 0
	})
	if code != 0 { // by a signal
		return stopped(code)
	}
	return err
}

func (b *beam) discoverUntil(ctx context.Context, asJSON bool, s *config.Dict) error {
	fmt.Fprintln(b.stderr, "searching the network...")
	devices, _, err := findDevices(ctx, "", b.stderr)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	setUpAs := knownAs(ctx, s, devices)
	var out string
	switch {
	case asJSON:
		out = devicesJSON(devices, setUpAs)
	case len(devices) == 0:
		out = "nothing found (see: rimokon setup --help)\n"
	default:
		rows := make([][]string, len(devices))
		for i, d := range devices {
			rows[i] = []string{d.IP, d.Kind, d.Name, d.Maker + " " + d.Model, ""}
			if n := setUpAs(d); n != "" {
				rows[i][4] = "(set up as " + n + ")"
			}
			if rooms := groupedRooms(d); len(rooms) > 0 {
				names := make([]string, len(rooms))
				for j, m := range rooms {
					names[j] = m.Name + " " + m.IP
				}
				rows[i][4] = strings.TrimSpace(rows[i][4] + " (grouped with " + strings.Join(names, ", ") + ")")
			}
		}
		out = columns(rows)
	}
	_, err = io.WriteString(b.stdout, out)
	return err
}

// stopped is the error of a command that a signal ended: beam's exit code.
type stopped int

func (stopped) Error() string { return "stopped by a signal" }

// isSpeaker says whether a device found is a speaker, not a TV.
func isSpeaker(d discover.Device) bool {
	return device.HasSpeaker(d.Kind)
}

// namesOf gives the name a device is set up under in s, "" for a new one. hosts are what the
// speakers' names stand for (speakerHosts).
func namesOf(s *config.Dict, hosts savedHosts) func(discover.Device) string {
	tvNames, tvs := config.TVs(s)
	spkNames, spks := config.Speakers(s)
	return func(d discover.Device) string {
		names, set := tvNames, tvs
		if isSpeaker(d) {
			names, set = spkNames, spks
		}
		found, member := "", ""
		for _, n := range names {
			host := set[n].Value("host")
			name := cmp.Or(set[n].Value("name"), n)
			kind := set[n].Value("kind")
			if isSpeaker(d) {
				kind = speakerKind(set[n])
			}
			if !hosts.is(host, d.IP) {
				if isSpeaker(d) && kind == d.Kind && hosts.in(host, d) {
					member = cmp.Or(member, name)
				}
				continue
			}
			if kind == d.Kind { // where two are saved at the address, this is the one
				return name
			}
			found = cmp.Or(found, name)
		}
		return cmp.Or(member, found)
	}
}

// search looks for devices, only for the one at want (wanted) when there's one, and says on
// stderr what it couldn't do. quiet is whether it looked, and nothing at all answered. An HDMI-CEC
// adapter isn't on the network.
func search(ctx context.Context, want string, stderr io.Writer) (devices []discover.Device, quiet bool, err error) {
	if isAdapter(want) {
		return nil, false, nil
	}
	addr, bad := netip.ParseAddr(want)
	if discover.Off() && (bad != nil || !addr.IsLoopback()) {
		fmt.Fprintln(stderr, "discover: not searching the network (BEAM_NO_DISCOVERY is set)")
		return nil, false, nil
	}
	nets, err := discover.Networks()
	if bad == nil {
		if nets, err = discover.At(addr); err == nil && len(nets) == 0 {
			return nil, false, nil // beam setup says that nothing answered there
		}
	}
	if err == nil && len(nets) == 0 {
		fmt.Fprintln(stderr, naming.Command()+": this computer isn't on a home network now (no Wi-Fi or cable with a private address)")
		return nil, false, nil
	}
	var short discover.Shortfall
	if err == nil {
		// Limit explicit searches per profile, without making a second setup or
		// discover wait for all of the first search's network timeouts.
		lockCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		unlock, lockErr := config.LockState(lockCtx, "discovery.lock")
		cancel()
		// The lock is best-effort when state cannot be written. Discovery
		// itself doesn't need a writable state or settings directory.
		if lockErr == nil {
			defer unlock()
		}
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		if errors.Is(lockErr, context.DeadlineExceeded) {
			return nil, false, errors.New("another network search is running; try again when it finishes")
		}
		devices, short, err = discover.Find(ctx, nets)
		if bad == nil && ctx.Err() == nil {
			if receiver, ok := explicitReceiver(ctx, addr, devices); ok {
				devices, err = []discover.Device{receiver}, nil
			}
		}
	}
	if ctx.Err() != nil {
		return nil, false, nil
	}
	if short.PortTaken {
		rimokonlog.LogSafe("beam-core", "DEBUG", fmt.Sprintf("discover: another program has UDP port %d, so the search went out from any free one", discover.CastingPort()), "")
	}
	if err != nil {
		fmt.Fprintln(stderr, naming.Command()+": couldn't search the network:", err)
	} else if short.PortTaken && len(devices) == 0 {
		fmt.Fprintf(stderr, "%s: another program has UDP port %d, which the search uses: a firewall may have hidden an LG TV\n", naming.Command(), discover.CastingPort())
	}
	io.WriteString(stderr, unasked(short))
	return devices, err == nil && !short.Answered && !short.PortTaken && !short.TimedOut, nil
}

// unasked says which addresses weren't asked one by one, and what to do when a device is
// missing: a search for those it leaves out by turns, its address for those it always does.
func unasked(short discover.Shortfall) (says string) {
	if short.Outside > 0 {
		says = fmt.Sprintf("%s: this network is large: only the part of it near this computer is asked one by one, and %d addresses weren't; "+
			"if a device is missing, run: rimokon setup <its address>\n", naming.Command(), short.Outside)
	}
	if short.Unasked > 0 {
		says += fmt.Sprintf("%s: this computer's networks are large together: %d addresses weren't asked one by one; "+
			"if a device is missing, search again (each time it starts at another place) or run: rimokon setup <its address>\n", naming.Command(), short.Unasked)
	}
	if short.TimedOut {
		says += naming.Command() + ": the network search reached its time limit; if a device is missing, run: rimokon setup <its address>\n"
	}
	return says
}

// devicesJSON is them as JSON, as jq lays it out; setUpAs may be nil.
func devicesJSON(devices []discover.Device, setUpAs func(discover.Device) string) string {
	var objects []string
	for _, d := range devices {
		text := func(key, value string) string { return fmt.Sprintf("    %q: %s", key, py.DumpsUnicode(value)) }
		fields := []string{text("ip", d.IP), text("kind", d.Kind), text("name", d.Name), text("manufacturer", d.Maker),
			text("model", d.Model), fmt.Sprintf("    \"can_cast\": %v", d.CanCast),
			fmt.Sprintf("    \"can_control\": %v", d.CanControl), text("cast", d.Cast)}
		if setUpAs != nil {
			fields = append(fields, text("setup_as", setUpAs(d)))
		}
		objects = append(objects, "  {\n"+strings.Join(fields, ",\n")+"\n  }")
	}
	if objects == nil {
		return "[]\n"
	}
	return fmt.Sprintf("[\n%s\n]\n", strings.Join(objects, ",\n"))
}

// columns is rows as a table, two spaces between its columns.
func columns(rows [][]string) string {
	var out strings.Builder
	wide := make([]int, len(rows[0]))
	for _, row := range rows {
		for i, cell := range row {
			wide[i] = max(wide[i], width(cell))
		}
	}
	for _, row := range rows {
		var line strings.Builder
		for i, cell := range row {
			line.WriteString(cell + strings.Repeat(" ", wide[i]-width(cell)+2))
		}
		out.WriteString(strings.TrimRight(line.String(), " ") + "\n")
	}
	return out.String()
}

// wideChars are the ranges of characters a terminal gives two cells.
var wideChars = &unicode.RangeTable{
	R16: []unicode.Range16{{Lo: 0x1100, Hi: 0x115F, Stride: 1}, {Lo: 0x2E80, Hi: 0x303E, Stride: 1}, {Lo: 0x3041, Hi: 0x4DBF, Stride: 1},
		{Lo: 0x4E00, Hi: 0xA4CF, Stride: 1}, {Lo: 0xAC00, Hi: 0xD7A3, Stride: 1}, {Lo: 0xF900, Hi: 0xFAFF, Stride: 1},
		{Lo: 0xFE30, Hi: 0xFE6F, Stride: 1}, {Lo: 0xFF00, Hi: 0xFF60, Stride: 1}, {Lo: 0xFFE0, Hi: 0xFFE6, Stride: 1}},
	R32: []unicode.Range32{{Lo: 0x1F300, Hi: 0x1F64F, Stride: 1}, {Lo: 0x1F900, Hi: 0x1F9FF, Stride: 1}, {Lo: 0x20000, Hi: 0x3FFFD, Stride: 1}},
}

// width is how many of a terminal's cells s takes.
func width(s string) int {
	n := 0
	for _, r := range s {
		switch {
		case unicode.In(r, unicode.Mn, unicode.Me):
		case unicode.Is(wideChars, r):
			n += 2
		default:
			n++
		}
	}
	return n
}

var probeReceiver = func(ctx context.Context, addr netip.Addr, profile device.SpeakerKind) bool {
	return profile.Probe(ctx, addr, profile.Port)
}

func explicitReceiver(ctx context.Context, addr netip.Addr, devices []discover.Device) (discover.Device, bool) {
	found := discover.Device{IP: addr.String()}
	for _, d := range devices {
		if d.IP != found.IP {
			continue
		}
		// A generic DLNA renderer might be a legacy AVR. Preserve any
		// discovered identity, but never replace a recognized TV or HEOS.
		if !device.About(d.Kind).GenericRenderer {
			return discover.Device{}, false
		}
		found.Name, found.Maker, found.Model = or(d.Name, found.Name), d.Maker, d.Model
	}
	if discover.Allowed(addr.String()) {
		for _, kind := range device.SpeakerKinds() {
			k := device.AboutSpeaker(kind)
			if k.Probe != nil && probeReceiver(ctx, addr, k) {
				found.Kind, found.Name = kind, or(found.Name, k.ProbeName)
				return found, true
			}
		}
	}
	return discover.Device{}, false
}
