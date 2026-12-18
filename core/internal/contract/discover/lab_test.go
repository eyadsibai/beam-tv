//go:build linux || darwin

package discover

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestNoNetwork_ItSaysSo(t *testing.T) {
	h := newHome(t, goDoes)
	h.Install("alone")
	// In the lab's network, in one of its own without even loopback
	r := h.lab.Run(h.on(), nil, "alone", h.Path("install/bin/beam"), "discover", "--json")
	r.Want(0, "[]\n", searching+"beam: this computer isn't on a home network now (no Wi-Fi or cable with a private address)\n")
}

func TestWithoutTheCore_ItSaysHowToGetIt(t *testing.T) {
	t.Parallel()
	h := newHomeIn(t, bashRuns, nil)
	// Before anything is asked or written
	if err := os.Remove(h.Path("install/bin/beam-core")); err != nil {
		t.Fatal(err)
	}
	why := "in beam-core, which isn't installed beside " + h.Path("install/bin/beam") + "; install Go " +
		"and run ./install.sh in the checkout, or install Beam's package\n"
	search := "beam: the searches of the network are "
	for _, c := range []struct {
		args []string
		err  string
	}{{[]string{"discover"}, searching + search}, {[]string{"discover", "--json"}, searching + search},
		{[]string{"setup"}, "beam: beam setup is "}, {[]string{"firewall"}, "beam: beam firewall is "},
		{[]string{"wait-tv"}, "beam: beam wait-tv is "}} {
		h.Input(strings.Repeat("y\n", 9)).Beam(c.args...).Want(1, "", c.err+why)
		if _, err := os.Stat(h.Path(config)); err == nil {
			t.Errorf("beam %s wrote a config", strings.Join(c.args, " "))
		}
	}
}

func TestNobody_EveryAddressOfANetworkWhereNobodyAnswers(t *testing.T) {
	t.Parallel()
	// What's sent to an address nobody has stays in the socket's buffer while the system asks
	// who has it, so one socket can't ask a whole network. The house's interfaces don't ask (a
	// dummy sends everything at once), so this is a lab with one network, whose does. Of 126
	// addresses: enough to fill one socket, and few of the system's list of neighbours, which
	// it counts for all networks together, this computer's real one too
	lab := contract.BareLab(t)
	h := newHomeIn(t, goDoes, lab)
	r := lab.Beam(h.on(), nil, "discover", "--json")
	r.Want(0, "[]\n", searching)
	// Three times, every address but this computer's own, and the multicast: four searches and a question
	if w := 3 * (4 + 1) * (125 + 1); r.UDPSent != w {
		t.Errorf("sent %d UDP packets, want %d", r.UDPSent, w)
	}
}

// The lab's devices lose, delay and ignore what they're told to, shown with a searcher that
// asks again: AsksAgain alone couldn't tell which part failed.

var search = []byte("M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\n" +
	"ST: " + renderer + "\r\n\r\n")

type answered struct {
	when float64
	from string
}

// asks is a run of the ask program.
type asks struct {
	times    []float64
	readFrom float64
	text     []byte
	proto    string
}

// ask is when each answer came and from whom, and how the first device heard each request:
// [how, what] (what is the search's target, or the mDNS question as hex).
func (h *home) ask(a asks, devices ...contract.Device) ([]answered, [][2]string) {
	h.t.Helper()
	if a.times == nil {
		a.times = []float64{0}
	}
	if a.text == nil {
		a.text, a.proto = search, "ssdp"
	}
	h.Install("ask")
	arg, _ := json.Marshal([]any{a.times, a.readFrom, hex.EncodeToString(a.text), a.proto})
	r := h.lab.Run(h.Home, devices, "ask", string(arg))
	if r.Code != 0 || r.Err != "" {
		h.t.Fatalf("ask: exit %d, %q", r.Code, r.Err)
	}
	var list [][]any
	if err := json.Unmarshal([]byte(r.Out), &list); err != nil {
		h.t.Fatalf("ask: %v: %q", err, r.Out)
	}
	var got []answered
	for _, a := range list {
		got = append(got, answered{a[0].(float64), a[1].(string)})
	}
	var heard [][2]string
	first := r.Heard[devices[0].IP]
	if a.proto == "mdns" {
		for _, q := range first.MDNS {
			heard = append(heard, [2]string{q.How, hex.EncodeToString(q.Data)})
		}
	} else {
		for _, s := range first.SSDP {
			heard = append(heard, [2]string{s.How, s.ST})
		}
	}
	return got, heard
}

func TestTheLab_AFirstRoundLostAndTheNextAnswered(t *testing.T) {
	h := newHome(t, goDoes)
	deaf := with(bravia, func(d *contract.Device) { d.Deaf = 400 * ms })
	got, heard := h.ask(asks{times: []float64{0, 0.02, 0.9}}, deaf)
	if !slices.Equal(heard, [][2]string{{"lost multicast", renderer}, {"lost multicast", renderer}, {"multicast", renderer}}) {
		t.Errorf("heard %q", heard)
	}
	if len(got) != 1 || got[0].when <= 0.89 {
		t.Errorf("answered %+v", got)
	}
	if got, _ := h.ask(asks{}, deaf); len(got) > 0 {
		t.Errorf("asked once, answered %+v", got)
	}
}

func TestTheLab_ALateAnswer(t *testing.T) {
	h := newHome(t, goDoes)
	got, _ := h.ask(asks{}, with(bravia, late(1)))
	if len(got) != 1 || got[0].when <= 0.99 {
		t.Errorf("answered %+v", got)
	}
}

func TestTheLab_AnAnswerLostToAFullBuffer(t *testing.T) {
	h := newHome(t, goDoes)
	busy := with(bravia, func(d *contract.Device) { d.IP, d.Fill = "192.0.2.20", true })
	first := with(bravia, func(d *contract.Device) { d.Late, d.Once = 150*ms, true })
	from := func(got []answered) (n int) {
		for _, a := range got {
			if a.from == "192.0.2.9" {
				n++
			}
		}
		return n
	}
	if got, _ := h.ask(asks{times: []float64{0, 0.5}}, first, busy); from(got) != 1 {
		t.Errorf("read at once: 192.0.2.9 answered %d times", from(got))
	}
	if got, _ := h.ask(asks{times: []float64{0, 0.5}, readFrom: 0.6}, first, busy); from(got) != 0 {
		t.Errorf("read late: 192.0.2.9 answered %d times", from(got))
	}
}

func TestTheLab_WhatADeviceIgnores(t *testing.T) {
	h := newHome(t, goDoes)
	for _, without := range []string{"HOST: 239.255.255.250:1900\r\n", `"`, "MX: 1\r\n", "ST: ", "\r\n\r\n"} {
		got, heard := h.ask(asks{text: bytes.ReplaceAll(search, []byte(without), nil)}, bravia)
		if len(got) > 0 || len(heard) != 1 || !strings.HasPrefix(heard[0][1], "not a search:") {
			t.Errorf("without %q: answered %+v, heard %q", without, got, heard)
		}
	}
	for _, question := range [][]byte{slices.Concat(castQuestion[:len(castQuestion)-4], []byte{0, 1, 0x80, 1}),
		slices.Concat([]byte{0, 0, 0x84, 0}, castQuestion[4:])} {
		got, heard := h.ask(asks{text: question, proto: "mdns"}, chromecast)
		if len(got) > 0 || !slices.Equal(heard, [][2]string{{"multicast", hex.EncodeToString(question)}}) {
			t.Errorf("%x: answered %+v, heard %q", question, got, heard)
		}
	}
	if got, _ := h.ask(asks{text: castQuestion, proto: "mdns"}, chromecast); len(got) != 1 {
		t.Errorf("the question: answered %+v", got)
	}
}
