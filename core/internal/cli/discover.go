package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strings"
	"unicode"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/discover"
)

// Discover is beam-core discover, which the bash beam runs for beam setup and for a config that
// only a shell reads: what's on the network, or at the address given, as JSON, without the names it's set up under.
func Discover(args []string) int {
	if _, err := os.Stdout.WriteString(devicesJSON(search(context.Background(), strings.Join(args, " "), os.Stderr), nil)); err != nil {
		fmt.Fprintf(os.Stderr, "beam: %s\n", config.Describe(err))
		return 1
	}
	return 0
}

// discover is beam discover: the TVs and speakers on the network, each with the name it's set
// up under. s is the config.
func (b *beam) discover(asJSON bool, s *config.Dict) error {
	ctx, stop, caught := b.untilStopped(context.Background())
	defer stop()
	fmt.Fprintln(b.stderr, "searching the network...")
	devices := search(ctx, "", b.stderr)
	if sig := caught(); sig != 0 {
		return stopped(sig)
	}
	setUpAs := namesOf(s)
	var out string
	switch {
	case asJSON:
		out = devicesJSON(devices, setUpAs)
	case len(devices) == 0:
		out = "nothing found (see: beam setup --help)\n"
	default:
		rows := make([][]string, len(devices))
		for i, d := range devices {
			rows[i] = []string{d.IP, d.Kind, d.Name, d.Maker + " " + d.Model, ""}
			if n := setUpAs(d); n != "" {
				rows[i][4] = "(set up as " + n + ")"
			}
		}
		out = columns(rows)
	}
	_, err := io.WriteString(b.stdout, out)
	if sig := caught(); sig != 0 {
		return stopped(sig)
	}
	return err
}

// stopped is the error of a command that a signal ended, by its number.
type stopped int

func (stopped) Error() string { return "stopped by a signal" }

// isSpeaker says whether a device found is a speaker, not a TV.
func isSpeaker(d discover.Device) bool {
	return d.Kind == "sonos" || d.Kind == "heos" || d.Kind == "musiccast"
}

// namesOf gives the name a device is set up under in s, "" for a new one.
func namesOf(s *config.Dict) func(discover.Device) string {
	tvNames, tvs := config.TVs(s)
	spkNames, spks := config.Speakers(s)
	return func(d discover.Device) string {
		names, set := tvNames, tvs
		if isSpeaker(d) {
			names, set = spkNames, spks
		}
		for _, n := range names {
			if set[n].Value("host") == d.IP {
				return cmp.Or(set[n].Value("name"), n)
			}
		}
		return ""
	}
}

// search looks for devices, only for the one at want when that's an address, and says on stderr
// what it couldn't do.
func search(ctx context.Context, want string, stderr io.Writer) []discover.Device {
	addr, bad := netip.ParseAddr(want)
	if discover.Off() && (bad != nil || !addr.IsLoopback()) {
		fmt.Fprintln(stderr, "discover: not searching the network (BEAM_NO_DISCOVERY is set)")
		return nil
	}
	nets, err := discover.Networks()
	if bad == nil {
		if nets, err = discover.At(addr); err == nil && len(nets) == 0 {
			return nil // beam setup says that nothing answered there
		}
	}
	if err == nil && len(nets) == 0 {
		fmt.Fprintln(stderr, "beam: this computer isn't on a home network now (no Wi-Fi or cable with a private address)")
		return nil
	}
	var devices []discover.Device
	var short discover.Shortfall
	if err == nil {
		devices, short, err = discover.Find(ctx, nets)
	}
	if ctx.Err() != nil {
		return nil
	}
	if short.PortTaken {
		beamlog.LogSafe("beam-core", "DEBUG", fmt.Sprintf("discover: another program has UDP port %d, so the search went out from any free one", discover.CastingPort()), "")
	}
	if err != nil {
		fmt.Fprintln(stderr, "beam: couldn't search the network:", err)
	} else if short.PortTaken && len(devices) == 0 {
		fmt.Fprintf(stderr, "beam: another program has UDP port %d, which the search uses: a firewall may have hidden an LG TV\n", discover.CastingPort())
	}
	if short.Unasked > 0 {
		fmt.Fprintf(stderr, "beam: this network is large, so %d of its addresses weren't asked one by one; if a device is missing, search again: each time it starts at another place\n", short.Unasked)
	}
	return devices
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
