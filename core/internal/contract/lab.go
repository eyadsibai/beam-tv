//go:build linux || darwin

package contract

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// A lab is a network of its own for the tests of `beam discover` and `beam setup`, the only
// ones that turn Beam's searches of the network on (Linux only; lab_linux.go). It holds
// loopback and dummy interfaces on TEST-NET-1 (192.0.2.0/24, on no real network), with the
// host's name-service sockets covered, and simulated devices on it that can lose the first
// request, answer late, answer once or flood the searcher.
//
// Its runs alone get the lab's rules (seal.go's rules): the search may be on, and a run may be
// given the lab's addresses. They're held by the *Network that Lab(t) gives the test that
// asked, once the lab has checked its own namespace (labcheck.go), and nowhere else.

// Network is a lab: Lab(t) or BareLab(t).
type Network struct {
	checked bool   // the lab's check passed: what its runs' rules are given by
	owner   string // the test it's for, which it ends with
	mu      sync.Mutex
	cmd     *exec.Cmd
	in      io.WriteCloser
	out     *bufio.Reader
	said    output        // the lab's stderr
	limit   time.Duration // a run's, which a test of it makes shorter (0: limit)
}

// LabNets are the house's networks: this computer's address on each, and whether it's up.
// beam searches lan0 and lan1 only: the others are what docker, virtual machines, VPNs and an
// unplugged port leave on a computer.
var LabNets = []struct {
	Name, Addr string
	Up         bool
}{{"lan0", "192.0.2.1/27", true}, {"lan1", "192.0.2.33/28", true}, {"docker0", "192.0.2.49/28", true},
	{"tailscale0", "192.0.2.65/28", true}, {"wg0", "192.0.2.81/28", true}, {"eth9", "192.0.2.97/28", false},
	{"br-lab", "192.0.2.113/28", true}, {"tun0", "192.0.2.129/28", true}, {"virbr0", "192.0.2.145/28", true},
	{"veth9", "192.0.2.161/28", true}}

// LabOwn is this computer's address on lan0: a device there is a server of its own.
const LabOwn = "192.0.2.1"

// labDevices are the addresses a device may have, and the network each is on. Each but
// LabOwn has an interface of its own, as scripts/tv-emulator's devices do.
var labDevices = func() map[string]string {
	at := map[string]string{}
	for n := 9; n <= 30; n++ {
		at[fmt.Sprintf("192.0.2.%d", n)] = "lan0"
	}
	for ip, net := range map[string]string{"192.0.2.34": "lan1", "192.0.2.50": "docker0", "192.0.2.66": "tailscale0",
		"192.0.2.82": "wg0", "192.0.2.98": "eth9", "192.0.2.114": "br-lab", "192.0.2.130": "tun0", "192.0.2.146": "virbr0",
		"192.0.2.162": "veth9"} {
		at[ip] = net
	}
	return at
}()

// Device is one on a lab's network, for as long as a run takes. Only IP is needed.
type Device struct {
	IP          string
	SSDP        []SSDP          // what it answers a search for
	Pages       map[string]Page // served on HTTPPort
	HTTPPort    int             // 49152 when it's 0
	MDNS        [][]byte        // its answers to an mDNS question for _googlecast._tcp
	AndroidMDNS [][]byte        // its answers to an mDNS question for _androidtvremote2._tcp
	TCP         []int           // ports it only listens on
	// It doesn't hear requests sent this way
	NoMulticast, NoUnicast bool
	// For this long after the first request of each kind it hears no more of that kind, nor
	// that one. A kind is one search target, or the mDNS question, sent one way (multicast or
	// unicast): whatever order they go out in, the first of each is lost.
	Deaf time.Duration
	Once bool          // it answers only the first request of each kind it hears
	Late time.Duration // how long it takes to answer a request
	// How often it sends each answer (1). Fill: more than fill a socket's buffer, however big
	// this system's are, so what comes while nobody reads is lost, as on a busy network.
	Copies int
	Fill   bool
	// A program of the suite's (its Programs) that is the device too, run in the lab with
	// these arguments while the run takes; it's ready once it has printed a line that starts
	// with Ready. It has the device's address, and nothing else answers there unless asked.
	Run   []string
	Ready string
}

// SSDP is an answer to a search. ST is matched as a UPnP device does (ssdp:all too). A
// Location that starts with / is on the device's HTTPPort. Late is added to the device's.
type SSDP struct {
	ST, Location, Server string
	Late                 time.Duration
}

// Page is what the device serves at a path: Status 200 when it's 0. Headers are sent after
// Content-Type (text/xml) and Content-Length, or in their place under the same name.
type Page struct {
	Status  int
	Body    string
	Headers map[string]string
}

// Heard is what a device heard. A request lost to Deaf is there too, as "lost multicast" or
// "lost unicast". A search it won't answer has "not a search: ..." for its ST.
type Heard struct {
	SSDP []Search
	MDNS []Question
	HTTP []string    // paths
	TCP  map[int]int // connections, by port
}

// Search is a search a device heard: how ("multicast" or "unicast"), for what, and the port
// it came from.
type Search struct {
	How, ST string
	Port    int
}

// Question is an mDNS question a device heard.
type Question struct {
	How  string
	Data []byte
}

// LabResult is how a run in a lab ended, what each device heard, and how many UDP packets
// went out in the lab's network meanwhile.
type LabResult struct {
	*Result
	Heard   map[string]Heard
	UDPSent int
}

// labAsk is a run, as the test asks the lab for it, and labGot what the lab says.
type labAsk struct {
	Argv    []string
	Env     []string
	Dir     string
	Input   string
	Devices []Device
	Timeout time.Duration
}

type labGot struct {
	Code     int
	Out, Err string
	Heard    map[string]Heard
	UDPSent  int
	Error    string
}

// Beam runs beam in the lab, with these devices on its network.
func (n *Network) Beam(h *Home, devices []Device, args ...string) *LabResult {
	h.t.Helper()
	return n.Run(h, devices, append([]string{"beam"}, args...)...)
}

// Run runs argv in the lab, with these devices on its network: argv[0] is a program on the
// home's PATH (beam is the installed one), or a path in the home.
func (n *Network) Run(h *Home, devices []Device, argv ...string) *LabResult {
	h.t.Helper()
	return n.run(h, devices, 0, argv)
}

// run is Run, given more time than a run's limit (more for the questions it's asked).
func (n *Network) run(h *Home, devices []Device, more time.Duration, argv []string) *LabResult {
	h.t.Helper()
	path := argv[0]
	switch {
	case path == "beam":
		path = h.Path("install/bin/beam")
	case !filepath.IsAbs(path):
		path = h.Path("bin", path)
	}
	what := strings.Join(argv, " ")
	if name := h.t.Name(); name != n.owner && !strings.HasPrefix(name, n.owner+"/") {
		h.t.Fatalf("%s wasn't run in the lab: the lab is %s's, and the home %s's", what, n.owner, name)
	}
	if !strings.HasPrefix(filepath.Clean(path), h.Dir+"/") { // a link on its PATH is checked by sealed
		h.t.Fatalf("%s wasn't run in the lab: %s isn't in the home", what, path)
	}
	for _, d := range devices {
		if len(d.Run) > 0 && run.programs[d.Run[0]] == nil {
			h.t.Fatalf("%s wasn't run in the lab: its device at %s runs %q, which isn't one of the suite's programs", what, d.IP, d.Run[0])
		}
	}
	if err := sealed(h.Dir, argv[1:], h.input, h.env, n); err != nil {
		h.t.Fatalf("%s wasn't run in the lab, as it isn't sealed: %v", what, err)
	}
	ask := labAsk{Argv: append([]string{path}, argv[1:]...), Dir: h.Dir, Input: h.input, Devices: devices,
		Timeout: cmp.Or(n.limit, limit) + more}
	for k, v := range h.env {
		ask.Env = append(ask.Env, k+"="+v)
	}
	line, err := json.Marshal(ask)
	h.must(err)
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, err := n.in.Write(append(line, '\n')); err != nil {
		h.t.Fatalf("the lab has gone: %v\n%s", err, n.said.String())
	}
	var got labGot
	reply, err := n.out.ReadBytes('\n')
	if err == nil {
		err = json.Unmarshal(reply, &got)
	}
	if err != nil {
		h.t.Fatalf("the lab broke: %v: %s\n%s", err, reply, n.said.String())
	}
	if got.Error != "" {
		h.t.Fatalf("the lab: %s", got.Error)
	}
	return &LabResult{Result: &Result{Code: got.Code, Out: got.Out, Err: got.Err, t: h.t, what: what},
		Heard: got.Heard, UDPSent: got.UDPSent}
}
