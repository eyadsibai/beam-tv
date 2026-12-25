//go:build linux || darwin

package discover

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

const ms = time.Millisecond

func TestNetwork_ASecondNetworkIsSearchedAndVirtualOnesNever(t *testing.T) {
	h := newHome(t)
	// docker's, a tailnet's, VPNs', virtual machines' and a port with no cable in it: not a packet
	var away []contract.Device
	for _, ip := range []string{"192.0.2.50", "192.0.2.66", "192.0.2.82", "192.0.2.98", "192.0.2.114", "192.0.2.130", "192.0.2.146", "192.0.2.162"} {
		away = append(away, upnp(ip, renderer, page(description("Away", "Sony", "X")), tcp(3001, 8001, 6466),
			func(d *contract.Device) { d.MDNS = [][]byte{cast{}.answer()} }))
	}
	near := upnp("192.0.2.34", renderer, page(description("Second", "Sony", "X")))
	// A server of this computer's own isn't a TV: nothing is sent to its address
	here := upnp(contract.LabOwn, renderer, page(description("Here", "Sony", "X")), tcp(3001),
		func(d *contract.Device) { d.MDNS, d.NoMulticast = [][]byte{cast{}.answer()}, true })
	got, heard := h.discover(append([]contract.Device{near, here}, away...)...)
	want(t, got, []found{dev("192.0.2.34", "dlna", "Second", "Sony", "X")})
	untouched(t, contract.LabOwn, heard[contract.LabOwn], 3001)
	for _, d := range away {
		untouched(t, d.IP, heard[d.IP], 3001, 8001, 6466)
	}
}

// untouched fails unless a device heard nothing, and nothing connected to its ports.
func untouched(t *testing.T, ip string, heard contract.Heard, ports ...int) {
	t.Helper()
	none := map[int]int{}
	for _, p := range ports {
		none[p] = 0
	}
	if len(heard.SSDP)+len(heard.MDNS)+len(heard.HTTP) > 0 || !maps.Equal(heard.TCP, none) {
		t.Errorf("%s heard %+v", ip, heard)
	}
}

// logged are the lines of beam's log.
func (h *home) logged() []string { return h.lines(logFile) }

func TestNetwork_NothingFound(t *testing.T) {
	h := newHome(t)
	h.beam(nil, "discover").Want(0, "nothing found (see: rimokon setup --help)\n", searching)
	h.beam(nil, "discover", "--json").Want(0, "[]\n", searching)
	// In beam's log, the second time left out as the same
	lines := h.logged()
	if len(lines) != 1 || !regexp.MustCompile(` beam INFO \[\d+\] discover: exit 0 in \d+\.\d\ds$`).MatchString(lines[0]) {
		t.Errorf("rimokon's log: %q", lines)
	}
}

func TestNetwork_NowhereToWriteTheList(t *testing.T) {
	h := newHome(t)
	for _, args := range [][]string{{"discover"}, {"discover", "--json"}} {
		r := h.lab.Run(h.on(), []contract.Device{bravia}, append([]string{"bash", "-c", `"$@" >/dev/full`, "bash", h.Path("install/bin/beam")}, args...)...)
		if r.Code != 1 || !strings.Contains(strings.ToLower(r.Err), "no space left on device") {
			t.Errorf("beam %s >/dev/full: exit %d, %q", strings.Join(args, " "), r.Code, r.Err)
		}
	}
}

func TestNetwork_Stopped(t *testing.T) {
	h := newHome(t)
	h.Install("stopped")
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		os.Remove(h.Path(logFile))
		r := h.lab.Run(h.on(), []contract.Device{bravia}, "stopped", strconv.Itoa(int(sig)), h.Path("install/bin/beam"), "discover")
		if r.Out != fmt.Sprintf("%d\n", -int(sig)) || r.Err != searching {
			t.Errorf("%v: %q, %q", sig, r.Out, r.Err)
		}
		lines := h.logged()
		if len(lines) != 1 || !regexp.MustCompile(fmt.Sprintf(` beam ERROR \[\d+\] discover: exit %d in \d\.\d\ds`, 128+int(sig))).MatchString(lines[0]) {
			t.Errorf("%v: rimokon's log: %q", sig, lines)
		}
	}
}

func TestNetwork_TheSwitchKeepsEveryPacketHome(t *testing.T) {
	h := newHome(t)
	for _, devices := range [][]contract.Device{nil, house} {
		r := h.lab.Beam(h.Home, devices, "discover", "--json") // BEAM_NO_DISCOVERY=1, as every home has it
		r.Want(0, "[]\n", searching+"discover: not searching the network (BEAM_NO_DISCOVERY is set)\n")
		for ip, heard := range r.Heard {
			connected := slices.ContainsFunc(slices.Collect(maps.Values(heard.TCP)), func(n int) bool { return n > 0 })
			if len(heard.SSDP)+len(heard.MDNS)+len(heard.HTTP) > 0 || connected {
				t.Errorf("%s heard %+v", ip, heard)
			}
		}
	}
}

// A Roku's `tv find` searches the network too, and what keeps it home is the search itself.
func TestNetwork_TheSwitchKeepsARokusFindHome(t *testing.T) {
	h := newHome(t)
	h.write("[tv.box]\nkind = 'roku'\nhost = '192.0.2.10'\n")
	asked := func(in *contract.Home) (n int) {
		r := h.lab.Beam(in, house, "tv", "find", "--json")
		if r.Code != 0 {
			t.Errorf("exit %d, %q", r.Code, r.Err)
		}
		for _, heard := range r.Heard {
			n += len(heard.SSDP) + len(heard.MDNS) + len(heard.HTTP)
			for _, connected := range heard.TCP {
				n += connected
			}
		}
		return n
	}
	if n := asked(h.Home); n > 0 { // BEAM_NO_DISCOVERY=1, as every home has it
		t.Errorf("the devices heard %d things with the search off", n)
	}
	if asked(h.on()) == 0 {
		t.Error("the devices heard nothing with the search on")
	}
}

// askedFrom are the ports the devices were searched from.
func askedFrom(heard map[string]contract.Heard) map[int]bool {
	from := map[int]bool{}
	for _, h := range heard {
		for _, s := range h.SSDP {
			from[s.Port] = true
		}
	}
	return from
}

func TestNetwork_TheSearchComesFromTheCastingPort(t *testing.T) {
	h := newHome(t)
	// The port `beam firewall` opens for the TV: a firewall lets an answer to it in
	for _, c := range []struct {
		env, conf string
		port      int
	}{{"", "", 8765}, {"DLNA_PORT=8799", "", 8799}, {"", "[cast]\ndlna_port = 8798\n", 8798}, {"DLNA_PORT=8799", "[cast]\ndlna_port = 8798\n", 8798}} {
		h.write(c.conf)
		in := h.on()
		if c.env != "" {
			in = h.on(c.env)
		}
		got, heard := h.discoverWith(in, bravia)
		if from := askedFrom(heard); !maps.Equal(from, map[int]bool{c.port: true}) {
			t.Errorf("%+v: searched from %v", c, from)
		}
		want(t, got, []found{braviaFound})
	}
}

// besides is what each of some searches finds with another program at these ports, which
// shares them with any that will, and what that program was sent there. It's there before the
// search, or takes them once the search has the casting port ("after"), or holds the casting
// port over TCP ("casting").
type besides struct {
	found  [][]found
	sent   map[string][]string
	from   map[int]bool // the ports the devices were searched from
	said   string
	failed map[int]int // exit codes of unsuccessful searches
}

var answerLate = []contract.Device{with(bravia, late(0.5)), with(chromecast, late(0.5))}

func (h *home) beside(when string, ports []int, beams int, devices []contract.Device, in *contract.Home) besides {
	h.t.Helper()
	h.Install("neighbour")
	list, _ := json.Marshal(ports)
	if ports == nil {
		list = []byte("[]")
	}
	r := h.lab.Run(in, devices, "neighbour", when, string(list), strconv.Itoa(beams), h.Path("install/bin/beam"), "discover", "--json")
	if r.Code != 0 {
		h.t.Fatalf("the neighbour: exit %d, %q", r.Code, r.Err)
	}
	var got struct {
		Found  [][]found
		Sent   map[string][]string
		Failed map[int]int
	}
	if err := json.Unmarshal([]byte(r.Out), &got); err != nil {
		h.t.Fatalf("the neighbour: %v: %q", err, r.Out)
	}
	if beams == 1 && len(got.Failed) != 0 {
		h.t.Fatalf("one search failed: %v, %q", got.Failed, r.Err)
	}
	return besides{found: got.Found, sent: got.Sent, from: askedFrom(r.Heard), said: r.Err, failed: got.Failed}
}

func both() []found { return []found{braviaFound, castFound} }

func TestNetwork_AnotherProgramHasTheCastingPort(t *testing.T) {
	h := newHome(t)
	// The search goes out from another port, and what's meant for either stays its own
	b := h.beside("before", []int{8765}, 1, answerLate, h.on())
	if !slices.EqualFunc(b.found, [][]found{both()}, slices.Equal) || !maps.EqualFunc(b.sent, map[string][]string{"8765": {}}, slices.Equal) {
		t.Errorf("found %+v, the other program was sent %v", b.found, b.sent)
	}
	if b.from[8765] {
		t.Error("searched from 8765")
	}
	if b.said != searching {
		t.Errorf("said %q", b.said)
	}
	if strings.Contains(h.read(logFile), "UDP") {
		t.Errorf("rimokon's log: %q", h.read(logFile))
	}
}

func TestNetwork_NothingFoundWhileAnotherProgramHasTheCastingPort(t *testing.T) {
	h := newHome(t)
	// A firewall lets an LG TV answer there only, so it's said, and kept with the log's DEBUG lines
	b := h.beside("before", []int{8765}, 1, nil, h.on("BEAM_LOG_DEBUG=1"))
	if !slices.EqualFunc(b.found, [][]found{{}}, slices.Equal) {
		t.Errorf("found %+v", b.found)
	}
	if w := searching + "beam: another program has UDP port 8765, which the search uses: a firewall may have hidden an LG TV\n"; b.said != w {
		t.Errorf("said %q, want %q", b.said, w)
	}
	log := h.read(logFile)
	if !strings.Contains(log, "DEBUG") || !strings.Contains(log, "discover: another program has UDP port 8765, so the search went out from any free one\n") {
		t.Errorf("rimokon's log: %q", log)
	}
}

func TestNetwork_BeamCastIsServingAVideo(t *testing.T) {
	h := newHome(t)
	b := h.beside("casting", nil, 1, answerLate, h.on())
	if !slices.EqualFunc(b.found, [][]found{both()}, slices.Equal) || !maps.Equal(b.from, map[int]bool{8765: true}) {
		t.Errorf("found %+v, searched from %v", b.found, b.from)
	}
}

func TestNetwork_AnotherProgramTakesTheCastingPortMeanwhile(t *testing.T) {
	h := newHome(t)
	b := h.beside("after", []int{8765}, 1, answerLate, h.on())
	if !slices.EqualFunc(b.found, [][]found{both()}, slices.Equal) || !maps.EqualFunc(b.sent, map[string][]string{"8765": {}}, slices.Equal) ||
		!maps.Equal(b.from, map[int]bool{8765: true}) {
		t.Errorf("found %+v, the other program was sent %v, searched from %v", b.found, b.sent, b.from)
	}
}

// A search takes the casting port in two steps: it binds it, then lets others share it (claim,
// in shared/discover). Another program that comes between the two, as it may on a busy
// computer, waits until it can share the port (#436). claims takes it as a search does, with
// a long moment between the steps.
func TestNetwork_AnotherProgramComesBeforeTheSearchSharesThePort(t *testing.T) {
	h := newHome(t)
	h.Install("neighbour")
	h.Install("claims")
	r := h.lab.Run(h.Home, nil, "neighbour", "after", "[8765]", "1", h.Path("bin/claims"))
	if r.Code != 0 || r.Out != "{\"found\":[[]],\"sent\":{\"8765\":[]}}\n" {
		t.Errorf("the neighbour: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
}

func TestNetwork_BesideAMediaServerAndABrowser(t *testing.T) {
	h := newHome(t)
	own := map[string]bool{} // this computer's addresses
	for _, n := range contract.LabNets {
		own[netip.MustParsePrefix(n.Addr).Addr().String()] = true
	}
	// They listen where searches go to, and share those ports: no answer to ours comes there
	for _, when := range []string{"before", "after"} {
		b := h.beside(when, []int{1900, 5353}, 1, answerLate, h.on())
		if !slices.EqualFunc(b.found, [][]found{both()}, slices.Equal) || !maps.Equal(b.from, map[int]bool{8765: true}) {
			t.Errorf("%s: found %+v, searched from %v", when, b.found, b.from)
		}
		for port, from := range b.sent {
			for _, ip := range from {
				if !own[ip] { // only the questions
					t.Errorf("%s: %s sent something to %s", when, ip, port)
				}
			}
		}
	}
}

func TestNetwork_TwoSearchesAtOnce(t *testing.T) {
	h := newHome(t)
	b := h.beside("before", nil, 2, answerLate, h.on())
	if len(b.found) != 2 || len(b.failed) != 1 {
		t.Fatalf("want one completed search and one failed search: %+v, %v", b.found, b.failed)
	}
	for i, code := range b.failed {
		if i < 0 || i > 1 || code != 1 || len(b.found[i]) != 0 || !slices.Equal(b.found[1-i], both()) {
			t.Errorf("want one result and one refusal: %+v, %v", b.found, b.failed)
		}
	}
	if !strings.Contains(b.said, "another network search is running; try again when it finishes") {
		t.Errorf("missing busy-search refusal: %q", b.said)
	}
	if !b.from[8765] || len(b.from) != 1 {
		t.Errorf("searched from %v", b.from)
	}
}

func TestNetwork_AnswersThatComeLate(t *testing.T) {
	h := newHome(t)
	// A search gives a device a second to answer (MX: 1), and some take a little longer
	got, _ := h.discover(with(bravia, late(1.5)), with(chromecast, late(1.5)))
	want(t, got, both())
}

func TestNetwork_ADeviceHeardOnlyOneWay(t *testing.T) {
	h := newHome(t)
	// A router that drops multicast, and a device that answers nothing else
	for _, way := range []string{"multicast", "unicast"} {
		deaf := func(d *contract.Device) { d.NoMulticast, d.NoUnicast = way == "multicast", way == "unicast" }
		got, heard := h.discover(with(bravia, deaf), with(chromecast, deaf))
		want(t, got, both())
		for _, s := range heard["192.0.2.9"].SSDP {
			if s.How == way {
				t.Errorf("deaf to %s, it heard %+v", way, s)
			}
		}
	}
}

func TestNetwork_ACurrentTVThatsGoneStopsIt(t *testing.T) {
	h := newHome(t)
	// Like every command but setup, use and forget
	h.write("default = 'garage'\n[tv.living]\nkind = 'lg'\nhost = '192.0.2.10'\n")
	r := h.beam([]contract.Device{bravia}, "discover")
	r.Want(2, "", "beam: no TV called 'garage' (known: living)\n")
	if s := r.Heard["192.0.2.9"].SSDP; len(s) > 0 {
		t.Errorf("searched: %+v", s)
	}
}
