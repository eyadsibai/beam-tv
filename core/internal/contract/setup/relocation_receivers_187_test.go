//go:build linux || darwin

package setup

import (
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// A Roku and a Denon or Marantz receiver are known by their MAC address: a Roku by the one in its settings, which
// it gives itself too, a receiver by the neighbour table alone, as it gives no id.

// receiverKind is a kind known by its MAC address, set up as den.
type receiverKind struct {
	knownKind
	do    []string // a command that changes something
	shows []string // what a status shows only of a device that answered
}

var receiverKinds = []receiverKind{
	{knownKind{kind: "roku", table: "tv", id: knownMAC, other: knownOther, search: "roku:ecp", port: 8060, what: "Roku", prefix: "beam"},
		[]string{"key", "home"}, []string{"Living Room Roku TV", `"reachable": true`}},
	{knownKind{kind: "denon-avr", table: "speaker", search: "urn:schemas-upnp-org:device:MediaRenderer:1", port: 2323, what: "speaker", prefix: "speaker"},
		[]string{"vol", "-30.5dB"}, []string{"-34.5", `"reachable": true`}},
}

func (k receiverKind) device(ip, id string) contract.Device {
	if k.kind == "denon-avr" { // found by its description
		d := upnp(ip, k.search, page(describe("Den", "Denon", "AVR-X1700H", "", "AVTransport", "RenderingControl")))
		d.Run, d.Ready = []string{"sim", k.kind, ip, "id="}, "ready"
		return d
	}
	return contract.Device{IP: ip, Run: []string{"sim", k.kind, ip, "id=" + id}, Ready: "ready",
		SSDP: []contract.SSDP{{ST: k.search, Location: "http://" + ip + ":8060/", Server: "Roku/14.1.4 UPnP/1.0 Roku/14.1.4"}}}
}

func (k receiverKind) conf(host string) string {
	conf := "[" + k.table + ".den]\nkind = '" + k.kind + "'\nhost = '" + host + "'\n"
	if k.table == "tv" {
		return conf + "mac = '" + knownMAC + "'\n"
	}
	return conf + "port = 2323\n" // a real one's is 23, which a simulator can't have here
}

func (k receiverKind) doIt() []string { return k.says(k.do...) }

func (k receiverKind) home(t *testing.T, more string) (h *home, before string) {
	t.Helper()
	h = newHome(t)
	before = k.conf(knownOld) + more
	h.write(before)
	h.macs(knownOld, knownMAC)
	want(t, h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{k.device(knownOld, k.id)}, k.doIt()...), 0, "", "")
	h.macs(knownOld, knownOther, knownNew, knownMAC, knownPose, knownOther)
	return h, before
}

func eachReceiver(t *testing.T, test func(t *testing.T, k receiverKind)) {
	for _, k := range receiverKinds {
		t.Run(k.kind, func(t *testing.T) { test(t, k) })
	}
}

func TestRelocation187FollowsAReceiver(t *testing.T) {
	eachReceiver(t, func(t *testing.T, k receiverKind) {
		is, was, posing := k.device(knownNew, k.id), k.device(knownOld, k.other), k.device(knownPose, k.id)
		for name, tc := range map[string]struct {
			devices     []contract.Device
			off         string
			found, gone bool
		}{
			"old address silent":                    {[]contract.Device{is}, "", true, false},
			"old address reused":                    {[]contract.Device{was, is}, "", true, false},
			"reused, and it's off":                  {[]contract.Device{was}, "", false, true},
			"reused, and the search is off":         {[]contract.Device{was, is}, "1", false, true},
			"silent, and the search is off":         {[]contract.Device{is}, "1", false, false},
			"silent, and another says it's the one": {[]contract.Device{posing}, "", false, false},
			"reused, and another says it's the one": {[]contract.Device{was, posing}, "", false, true},
		} {
			t.Run(name, func(t *testing.T) {
				h, before := k.home(t, "")
				r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="+tc.off), tc.devices, k.doIt()...)
				after := before
				if tc.found {
					after = k.conf(knownNew)
					want(t, r, 0, "", "")
				} else if r.Code != 1 || r.Out != "" || tc.gone != (r.Err == k.gone()) {
					t.Errorf("exit %d, %q, %q", r.Code, r.Out, r.Err)
				}
				if h.conf() != after {
					t.Errorf("the config is %q", h.conf())
				}
				for _, d := range tc.devices {
					how := k.searched(r.Heard[d.IP])
					if tc.off != "" && len(how) != 0 || tc.off == "" && !slices.Equal(how, []string{"multicast"}) {
						t.Errorf("%s heard a search by %q", d.IP, how)
					}
				}
				if tc.found { // and there it stays, with no search
					again := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{is}, k.doIt()...)
					want(t, again, 0, "", "")
					if how := k.searched(again.Heard[knownNew]); len(how) != 0 {
						t.Errorf("the next command searched by %q", how)
					}
				}
				if log := h.read(logFile); strings.Contains(log, knownMAC) || tc.found != strings.Contains(log, "has another address now; saved") {
					t.Errorf("the log says %q", log)
				}
			})
		}
	})
}

// Another device at the address is sent no command: a Roku there is asked who it is, a receiver is only connected
// to. Nothing connects to a receiver elsewhere whose MAC address is another.
func TestRelocation187AnotherReceiverIsSentNothing(t *testing.T) {
	const info = "/query/device-info"
	eachReceiver(t, func(t *testing.T, k receiverKind) {
		h, before := k.home(t, "")
		there := contract.Device{IP: knownOld, TCP: []int{k.port}}
		if k.kind == "roku" {
			there = contract.Device{IP: knownOld, HTTPPort: k.port, Pages: map[string]contract.Page{info: {Body: "<device-info><vendor-name>Roku</vendor-name><model-name>Roku TV</model-name>" +
				"<is-tv>true</is-tv><power-mode>PowerOn</power-mode><wifi-mac>" + knownOther + "</wifi-mac></device-info>"}}}
		}
		answers := contract.Device{IP: knownPose, TCP: []int{k.port}, SSDP: []contract.SSDP{{ST: k.search, Location: "http://" + knownPose + ":1/", Server: "device"}}}
		r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{there, answers}, k.doIt()...)
		want(t, r, 1, "", k.gone())
		if heard := r.Heard[knownOld]; k.kind == "roku" && !slices.Equal(heard.HTTP, []string{info}) || k.kind != "roku" && heard.TCP[k.port] != 1 {
			t.Errorf("it was asked for %q, and connected to: %v", heard.HTTP, heard.TCP)
		}
		if n := r.Heard[knownPose].TCP[k.port]; k.kind != "roku" && n != 0 {
			t.Errorf("another receiver was connected to %d times", n)
		}
		if h.conf() != before {
			t.Errorf("the config is %q", h.conf())
		}
	})
}

// A status never looks, shows nothing of another device, and connects to a receiver no more than it did.
func TestRelocation187StatusLeavesAReceiver(t *testing.T) {
	eachReceiver(t, func(t *testing.T, k receiverKind) {
		box := ""
		if k.table != "tv" { // with no TV at all, an LG one is looked for by its name
			box = "[tv.box]\nkind = 'chromecast'\nhost = '192.0.2.24'\n"
		}
		h, before := k.home(t, box)
		h.Stub("tv-screen", "exit 1")
		devices := []contract.Device{k.device(knownOld, k.other), k.device(knownNew, k.id)}
		for _, words := range [][]string{{"status"}, {"status", "--json"}, {"status", "--all"}, {"status", "--all", "--json"}} {
			all := k.says(words...)
			if slices.Contains(words, "--all") {
				all = words
			}
			r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), devices, all...)
			for _, d := range devices {
				if how := k.searched(r.Heard[d.IP]); len(how) != 0 {
					t.Errorf("%q: %s heard a search by %q", words, d.IP, how)
				}
			}
			if h.conf() != before {
				t.Fatalf("%q: the config is %q", words, h.conf())
			}
			for _, its := range k.shows {
				if strings.Contains(r.Out, its) {
					t.Errorf("%q shows another device's: %q", words, r.Out)
				}
			}
		}
		h.macs(knownOld, knownMAC) // and it shows the one that's its own
		if r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), devices[:1], k.says("status")...); k.table != "tv" && !strings.Contains(r.Out, k.shows[0]) {
			t.Errorf("exit %d, %q, %q", r.Code, r.Out, r.Err)
		}
		if k.table != "tv" {
			quiet := contract.Device{IP: knownOld, TCP: []int{k.port}}
			if n := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{quiet}, k.says("status")...).Heard[knownOld].TCP[k.port]; n != 1 {
				t.Errorf("a status connected to the receiver %d times", n)
			}
		}
	})
}

// Setup looks for a receiver on port 23 alone: for that see cli's TestSetupKnowsAReceiverByItsMACAddress.
func TestRelocation187SetupKnowsARoku(t *testing.T) {
	k := receiverKinds[0]
	t.Run("new", func(t *testing.T) { // setup has saved who it is
		h := newHome(t)
		h.macs(knownOld, knownMAC)
		ended(t, h.setup([]contract.Device{k.device(knownOld, k.id)}, nil))
		h.macs(knownNew, knownMAC)
		want(t, h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{k.device(knownNew, k.id)}, k.do...), 0, "", "")
		if !strings.Contains(h.conf(), "host = '"+knownNew+"'") {
			t.Errorf("the config is %q", h.conf())
		}
	})
	t.Run("moved", func(t *testing.T) {
		h, _ := k.home(t, "")
		r := h.setup([]contract.Device{k.device(knownNew, k.id)}, nil)
		ended(t, r)
		if !strings.Contains(r.Out, k.moved()) || !strings.Contains(h.conf(), k.conf(knownNew)) || strings.Contains(h.conf(), knownOld) {
			t.Errorf("the config is %q; setup said %q", h.conf(), r.Out)
		}
	})
	t.Run("another elsewhere", func(t *testing.T) { // which is a new one
		h, _ := k.home(t, "")
		r := h.setup([]contract.Device{k.device(knownPose, k.other)}, nil)
		if !strings.Contains(h.conf(), k.conf(knownOld)) || strings.Contains(r.Out, "has another address now") || !strings.Contains(h.conf(), "host = '"+knownPose+"'") {
			t.Errorf("the config is %q; setup said %q", h.conf(), r.Out)
		}
	})
	for _, answer := range []string{"y", "n"} {
		t.Run("another at its address, "+answer, func(t *testing.T) {
			h, _ := k.home(t, "")
			name := asked("[roku] ", "den")
			answers := []contract.Answer{name, asked("Replace it with this one? [y/N] ", answer)}
			if answer == "n" {
				answers = append(answers, asked(name.After, "\x04"))
			}
			said := h.setup([]contract.Device{k.device(knownOld, k.other)}, answers)
			r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{k.device(knownOld, k.other)}, k.doIt()...)
			if (r.Err == k.gone()) != (answer == "n") || (r.Code == 0) != (answer == "y") {
				t.Errorf("exit %d, %q, %q; setup said %q", r.Code, r.Out, r.Err, said.Out)
			}
		})
	}
}

// A Roku gives its MAC address to anybody, so one that isn't on this computer's own word is asked about.
func TestRelocation187SetupAsksAboutARoku(t *testing.T) {
	k := receiverKinds[0]
	for _, answer := range []string{"y", "", "no terminal"} {
		t.Run("answer "+answer, func(t *testing.T) {
			h, before := k.home(t, "")
			var answers []contract.Answer
			if answer != "no terminal" {
				answers = append(answers, asked("Is it 'den'? [y/N] ", answer))
			}
			if answer == "" {
				answers = append(answers, asked(k.asNew(), ""))
			}
			r := h.setup([]contract.Device{k.device(knownPose, k.id)}, answers)
			if !strings.Contains(r.Out, "but its MAC address isn't the one saved") {
				t.Errorf("setup said %q", r.Out)
			}
			if answer == "y" != strings.Contains(h.conf(), k.conf(knownPose)) || answer != "y" && h.conf() != before {
				t.Errorf("the config is %q; setup said %q", h.conf(), r.Out)
			}
		})
	}
}

func TestRelocation187AnAddressGivenForAReceiverIsUsedAsItIs(t *testing.T) {
	eachReceiver(t, func(t *testing.T, k receiverKind) {
		h, before := k.home(t, "")
		devices := []contract.Device{k.device(knownOld, k.other), k.device(knownNew, k.id)}
		run := func(env string, words ...string) *contract.LabResult {
			r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY=", env), devices, words...)
			for _, d := range devices {
				if how := k.searched(r.Heard[d.IP]); len(how) != 0 {
					t.Errorf("%s %q: %s heard a search by %q", env, words, d.IP, how)
				}
			}
			if h.conf() != before {
				t.Fatalf("%s %q: the config is %q", env, words, h.conf())
			}
			return r
		}
		if k.table == "tv" {
			want(t, run("ROKUTV_HOST="+knownOld, k.doIt()...), 1, "", k.gone())
			want(t, run("ROKUTV_HOST="+knownNew, k.doIt()...), 0, "", "")
			return
		}
		// Its kind isn't known from an address, so there's none to give: only the saved one's name
		if r := run("BEAM_SPEAKER=", "-s", knownNew, "vol", "-30.5dB"); r.Code == 0 {
			t.Errorf("exit %d, %q, %q", r.Code, r.Out, r.Err)
		}
	})
}

// A TV that turns its receiver on does it where that is now, and never turns on another one.
func TestRelocation187TheLinkedReceiverIsTurnedOnWhereItIs(t *testing.T) {
	k := receiverKinds[1]
	const hall = "192.0.2.30"
	table := "[tv.hall]\nkind = 'roku'\nhost = '" + hall + "'\nspeaker = 'den'\nspeaker_power = true\nspeaker_input = 'TV'\n"
	box := receiverKinds[0].device(hall, "02:00:00:00:00:60")
	for name, tc := range map[string]struct {
		there contract.Device
		moved bool
	}{
		"moved":   {k.device(knownNew, ""), true},
		"another": {k.device(knownOld, ""), false},
	} {
		t.Run(name, func(t *testing.T) {
			h, before := k.home(t, table)
			r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{box, tc.there}, "-t", "hall", "on")
			if tc.moved && (r.Code != 0 || h.conf() != strings.Replace(before, knownOld, knownNew, 1)) || !tc.moved && (!strings.Contains(r.Err, k.gone()) || h.conf() != before) {
				t.Errorf("exit %d, %q, %q; the config is %q", r.Code, r.Out, r.Err, h.conf())
			}
		})
	}
}

// Its power, input and sound mode are changed where it is now, and not on another receiver.
func TestRelocation187ReceiverControlsGoWhereItIs(t *testing.T) {
	k := receiverKinds[1]
	for _, words := range [][]string{{"power", "off"}, {"input", "TV"}, {"mode", "DIRECT"}} {
		t.Run(words[0], func(t *testing.T) {
			h, before := k.home(t, "")
			all := k.says(append([]string{"speaker"}, words...)...)
			want(t, h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{k.device(knownOld, "")}, all...), 1, "", k.gone())
			if h.conf() != before {
				t.Errorf("the config is %q", h.conf())
			}
			want(t, h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{k.device(knownNew, "")}, all...), 0, "", "")
			if h.conf() != k.conf(knownNew) {
				t.Errorf("the config is %q", h.conf())
			}
		})
	}
}
