//go:build linux || darwin

package setup

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	castsim "github.com/eyadsibai/rimokon/core/internal/sim/cast"
	"github.com/eyadsibai/rimokon/core/internal/sim/denonavr"
	"github.com/eyadsibai/rimokon/core/internal/sim/heos"
	"github.com/eyadsibai/rimokon/core/internal/sim/musiccast"
	"github.com/eyadsibai/rimokon/core/internal/sim/roku"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

// The devices that aren't paired: a Cast device and the speakers. Each is known by the id it gives and its
// MAC address together, saved the first time a command finds it.

const (
	knownOld, knownNew = "192.0.2.21", "192.0.2.22"
	knownPose          = "192.0.2.23"
	knownMAC           = "02:00:00:00:00:51"
	knownOther         = "02:00:00:00:00:52"
)

// knownSim starts a simulated device of a kind that isn't paired.
func knownSim(kind, ip, id string) (err error) {
	switch kind {
	case "chromecast":
		_, err = castsim.Start(castsim.Options{Host: ip, UDN: id, Network: true})
	case "sonos":
		_, err = sonos.Start(sonos.Options{Host: ip, UID: id, Network: true})
	case "musiccast":
		_, err = musiccast.Start(musiccast.Options{Host: ip, Port: 8080, ID: id, Network: true})
	case "heos":
		var s *heos.Sim
		if s, err = heos.Start(heos.Options{Host: ip, Network: true}); err == nil {
			err = s.Set(map[string]any{"players": []any{map[string]any{"name": "Den", "pid": id, "model": "HEOS 1", "ip": ip}}})
		}
	case "roku": // the lab answers the searches for it
		_, err = roku.Start(roku.Options{Host: ip, Join: ip, SSDPPort: roku.FreePort, MAC: id})
	case "denon-avr":
		_, err = denonavr.Start(denonavr.Options{Host: ip, Port: 2323, Network: true})
	default:
		err = fmt.Errorf("no such device: %s", kind)
	}
	return err
}

// knownKind is a kind of device that isn't paired, set up as den.
type knownKind struct {
	kind, table  string
	id, other    string
	search       string // what a search for it asks for
	port         int    // the one it's controlled on
	what, prefix string // what a message calls it, and starts with
}

var knownKinds = []knownKind{
	{"chromecast", "tv", "5bb2a2d0-7c3b-11ee-b962-0242ac120002", "5bb2a2d0-7c3b-11ee-b962-0242ac120003", "", 8009, "Cast device", "chromecast"},
	{"sonos", "speaker", "RINCON_020000000051", "RINCON_020000000052", "urn:schemas-upnp-org:device:ZonePlayer:1", 1400, "speaker", "sonos"},
	{"heos", "speaker", "-51", "52", heosST, 1255, "speaker", "speaker"},
	{"musiccast", "speaker", "020000000051", "020000000052", "urn:schemas-upnp-org:device:MediaRenderer:1", 8080, "speaker", "speaker"},
}

// device is one of the kind, with this id.
func (k knownKind) device(ip, id string) contract.Device {
	if k.kind == "musiccast" { // found by its description
		d := upnp(ip, k.search, kit.Pages["/dd.xml"])
		d.Run, d.Ready = []string{"sim", k.kind, ip, "id=" + id}, "ready"
		return d
	}
	d := contract.Device{IP: ip, Run: []string{"sim", k.kind, ip, "id=" + id}, Ready: "ready"}
	if k.search == "" {
		d.MDNS = [][]byte{cast{uid: strings.ReplaceAll(id, "-", "")}.answer()}
	} else {
		d.SSDP = []contract.SSDP{{ST: k.search, Location: "http://" + ip + ":1/", Server: "device"}}
	}
	return d
}

func (k knownKind) name() []string {
	if k.table == "tv" {
		return []string{"-t", "den"}
	}
	return []string{"-s", "den"}
}

func (k knownKind) says(words ...string) []string { return append(k.name(), words...) }

func (k knownKind) conf(host string) string {
	port := ""
	if k.port == 8080 { // a real MusicCast's is 80, which a simulator can't have here
		port = "port = 8080\n"
	}
	return "[" + k.table + ".den]\nkind = '" + k.kind + "'\nhost = '" + host + "'\n" + port
}

// moved is what setup says once den is saved at knownNew.
func (k knownKind) moved() string {
	return "'den' has another address now: " + knownNew + " (it was " + knownOld + ")\n"
}

// asNew is how setup asks about a device that gives den's id, and isn't den.
func (k knownKind) asNew() string {
	return "as a new " + map[string]string{"tv": "TV", "speaker": "speaker"}[k.table] + " all the same? [y/N] "
}

// said is what vol says once it has set this level: a TV's says it.
func (k knownKind) said(level string) string {
	if k.table == "tv" {
		return level + "\n"
	}
	return ""
}

func (k knownKind) gone() string {
	return k.prefix + ": another device answers at the " + k.what + "'s address. Run rimokon setup to confirm the " + k.what + "\n"
}

// searched is how the device was searched for.
func (k knownKind) searched(h contract.Heard) (all []string) {
	for _, s := range h.SSDP {
		if !slices.Contains(all, s.How) {
			all = append(all, s.How)
		}
		if s.ST != k.search {
			all = append(all, s.ST)
		}
	}
	for _, q := range h.MDNS {
		if !slices.Contains(all, q.How) {
			all = append(all, q.How)
		}
	}
	return all
}

// macs has the neighbour table say these, an address and its MAC address by turns.
func (h *home) macs(pairs ...string) {
	var cases strings.Builder
	for i := 0; i+1 < len(pairs); i += 2 {
		fmt.Fprintf(&cases, "%s) echo \"$3 dev lan0 lladdr %s REACHABLE\";;\n", pairs[i], pairs[i+1])
	}
	h.Stub("ip", "case \"$3\" in\n"+cases.String()+"esac")
}

// knownHome is a home with the kind's device set up as den at knownOld, where a command has found it once.
func knownHome(t *testing.T, k knownKind, more string) (h *home, before string) {
	t.Helper()
	h = newHome(t)
	before = k.conf(knownOld) + more
	h.write(before)
	h.macs(knownOld, knownMAC)
	want(t, h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{k.device(knownOld, k.id)}, k.says("vol", "10")...), 0, k.said("10"), "")
	h.macs(knownOld, knownOther, knownNew, knownMAC, knownPose, knownOther)
	return h, before
}

func eachKnown(t *testing.T, test func(t *testing.T, k knownKind)) {
	for _, k := range knownKinds {
		t.Run(k.kind, func(t *testing.T) { test(t, k) })
	}
}

func TestRelocation187FollowsADeviceThatIsntPaired(t *testing.T) {
	eachKnown(t, func(t *testing.T, k knownKind) {
		is, was, posing := k.device(knownNew, k.id), k.device(knownOld, k.other), k.device(knownPose, k.id)
		for name, tc := range map[string]struct {
			devices []contract.Device
			off     string
			found   bool
			gone    bool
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
				h, before := knownHome(t, k, "")
				r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="+tc.off), tc.devices, k.says("vol", "30")...)
				after := before
				if tc.found {
					after = k.conf(knownNew)
					want(t, r, 0, k.said("30"), "")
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
					again := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{is}, k.says("vol", "30")...)
					want(t, again, 0, k.said("30"), "")
					if how := k.searched(again.Heard[knownNew]); len(how) != 0 {
						t.Errorf("the next command searched by %q", how)
					}
				}
				if log := h.read(logFile); strings.Contains(log, k.id) || strings.Contains(log, knownMAC) || tc.found != strings.Contains(log, "has another address now; saved") {
					t.Errorf("the log says %q", log)
				}
			})
		}
	})
}

// A device that isn't the one saved is asked who it is and nothing else. The Cast device and the speakers whose
// protocol is HTTP are pages here, which note what they're asked for; HEOS has a protocol of its own.
func TestRelocation187AnotherDeviceIsOnlyAskedItsID(t *testing.T) {
	pages := map[string]struct {
		port int
		path string
		body func(id string) string
	}{
		"chromecast": {8008, "/setup/eureka_info?params=device_info,name", func(id string) string { return `{"device_info": {"ssdp_udn": "` + id + `"}}` }},
		"sonos": {1400, "/xml/device_description.xml", func(id string) string {
			return "<root><device><deviceType>urn:schemas-upnp-org:device:ZonePlayer:1</deviceType><UDN>uuid:" + id + "</UDN></device></root>"
		}},
		"musiccast": {8080, "/YamahaExtendedControl/v1/system/getDeviceInfo", func(id string) string { return `{"response_code": 0, "device_id": "` + id + `"}` }},
	}
	eachKnown(t, func(t *testing.T, k knownKind) {
		page, ok := pages[k.kind]
		if !ok {
			t.Skip("its protocol isn't HTTP")
		}
		h, before := knownHome(t, k, "")
		there := contract.Device{IP: knownOld, HTTPPort: page.port, Pages: map[string]contract.Page{page.path: {Body: page.body(k.other)}}}
		if k.kind == "chromecast" {
			there.TCP = []int{k.port}
		}
		r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{there}, k.says("vol", "30")...)
		want(t, r, 1, "", k.gone())
		if heard := r.Heard[knownOld]; !slices.Equal(heard.HTTP, []string{page.path}) || heard.TCP[8009] > 1 { // to see whether it answers
			t.Errorf("it was asked for %q, and connected to: %v", heard.HTTP, heard.TCP)
		}
		if h.conf() != before {
			t.Errorf("the config is %q", h.conf())
		}
	})
}

// Status is asked every few seconds: it never looks, and shows nothing of another device.
func TestRelocation187StatusLeavesADeviceThatIsntPaired(t *testing.T) {
	eachKnown(t, func(t *testing.T, k knownKind) {
		box := ""
		if k.table != "tv" { // with no TV at all, an LG one is looked for by its name
			box = "[tv.box]\nkind = 'chromecast'\nhost = '192.0.2.24'\n"
		}
		h, before := knownHome(t, k, box)
		h.Stub("tv-screen", "exit 1")
		devices := []contract.Device{k.device(knownOld, k.other), k.device(knownNew, k.id)}
		for _, words := range [][]string{{"status"}, {"status", "--json"}, {"status", "--all"}} {
			all := k.says(words...)
			if words[len(words)-1] == "--all" {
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
			for _, its := range []string{"volume 25", "volume 30", "volume 10", `"volume": 25`, `"volume": 30`, `"reachable": true`} {
				if strings.Contains(r.Out, its) {
					t.Errorf("%q shows another device's: %q", words, r.Out)
				}
			}
		}
	})
}

// The volume limit for the device goes with it, also when its new address can't be saved.
func TestRelocation187TheLimitGoesWithADeviceThatIsntPaired(t *testing.T) {
	eachKnown(t, func(t *testing.T, k knownKind) {
		for name, readOnly := range map[string]bool{"saved": false, "read-only config": true} {
			t.Run(name, func(t *testing.T) {
				h, before := knownHome(t, k, `[volume_limits]
timezone = "UTC"
[volume_limits.`+k.table+`.den]
quiet_hours = [{from="00:00",to="12:00",max=20},{from="12:00",to="00:00",max=20}]
`)
				if readOnly {
					h.readOnly(before)
				}
				for _, tc := range []struct {
					level string
					code  int
					says  string
				}{{"15", 0, ""}, {"30", 1, "volume limit is 20 right now"}} {
					r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{k.device(knownNew, k.id)}, k.says("vol", tc.level)...)
					if r.Code != tc.code || !strings.Contains(r.Err, tc.says) || tc.says == "" && r.Err != "" {
						t.Errorf("vol %s: exit %d, %q, %q", tc.level, r.Code, r.Out, r.Err)
					}
				}
				if readOnly != (h.conf() == before) {
					t.Errorf("the config is %q", h.conf())
				}
			})
		}
	})
}

// Setup knows the device at its new address by its id. Anything can claim one: so the address changes by
// itself only when the MAC address is the same, and otherwise once the user has said so.
func TestRelocation187SetupKnowsADeviceThatIsntPaired(t *testing.T) {
	eachKnown(t, func(t *testing.T, k knownKind) {
		t.Run("new", func(t *testing.T) { // no command has been sent yet: setup has saved who it is
			if k.port == 8080 {
				t.Skip("setup takes a MusicCast's port for 80, which a simulator can't have here")
			}
			h := newHome(t)
			h.macs(knownOld, knownMAC)
			ended(t, h.setup([]contract.Device{k.device(knownOld, k.id)}, nil))
			known, _ := filepath.Glob(h.Path("state/*/known/" + k.kind + ".*.json"))
			if len(known) == 0 {
				t.Fatalf("it isn't known; the config is %q", h.conf())
			}
			if who, _ := os.ReadFile(known[0]); !strings.Contains(string(who), knownMAC) || !strings.Contains(string(who), k.id) {
				t.Errorf("known as %s", who)
			}
		})
		t.Run("moved", func(t *testing.T) {
			h, _ := knownHome(t, k, "")
			r := h.setup([]contract.Device{k.device(knownNew, k.id)}, nil)
			ended(t, r)
			if !strings.Contains(r.Out, k.moved()) || !strings.Contains(h.conf(), k.conf(knownNew)) || strings.Contains(h.conf(), knownOld) {
				t.Errorf("the config is %q; setup said %q", h.conf(), r.Out)
			}
		})
		t.Run("moved, its MAC address unknown", func(t *testing.T) { // behind a router, say
			h, _ := knownHome(t, k, "")
			h.macs()
			r := h.setup([]contract.Device{k.device(knownNew, k.id)}, nil)
			ended(t, r)
			if !strings.Contains(r.Out, k.moved()) || !strings.Contains(h.conf(), k.conf(knownNew)) {
				t.Errorf("the config is %q; setup said %q", h.conf(), r.Out)
			}
		})
		const card = "but its MAC address isn't the one saved"
		t.Run("another MAC address, yes", func(t *testing.T) { // on another network card, say
			h, _ := knownHome(t, k, "")
			h.macs(knownNew, knownOther)
			r := h.setup([]contract.Device{k.device(knownNew, k.id)}, []contract.Answer{asked("Is it 'den'? [y/N] ", "y")})
			ended(t, r)
			if !strings.Contains(r.Out, card) || !strings.Contains(r.Out, k.moved()) || !strings.Contains(h.conf(), k.conf(knownNew)) || strings.Contains(h.conf(), knownOld) {
				t.Errorf("the config is %q; setup said %q", h.conf(), r.Out)
			}
			// It's learnt there: moved again, it's followed by its new MAC address
			h.macs(knownPose, knownOther)
			want(t, h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{k.device(knownPose, k.id)}, k.says("vol", "30")...), 0, k.said("30"), "")
		})
		t.Run("another MAC address, Enter", func(t *testing.T) {
			h, before := knownHome(t, k, "")
			h.macs(knownNew, knownOther)
			r := h.setup([]contract.Device{k.device(knownNew, k.id)}, []contract.Answer{asked("Is it 'den'? [y/N] ", ""), asked(k.asNew(), "")})
			ended(t, r)
			if h.conf() != before || strings.Contains(r.Out, k.moved()) {
				t.Errorf("the config is %q; setup said %q", h.conf(), r.Out)
			}
		})
		t.Run("another MAC address, no terminal", func(t *testing.T) {
			h, before := knownHome(t, k, "")
			h.macs(knownNew, knownOther)
			r := h.setup([]contract.Device{k.device(knownNew, k.id)}, nil)
			if h.conf() != before || strings.Contains(r.Out, k.moved()) {
				t.Errorf("the config is %q; setup said %q", h.conf(), r.Out)
			}
			if !strings.Contains(r.Out, card) || !strings.Contains(r.Out, "'den' keeps its address, "+knownOld) {
				t.Errorf("setup said %q", r.Out)
			}
		})
		// Two that claim one id: the address saved is one of them, or neither is there
		for name, there := range map[string][]contract.Device{
			"its address still answers":            {k.device(knownOld, k.id), k.device(knownNew, k.id)},
			"two at new addresses":                 {k.device(knownNew, k.id), k.device(knownPose, k.id)},
			"its address answers, asked by number": {k.device(knownOld, k.id), k.device(knownNew, k.id)},
		} {
			t.Run(name, func(t *testing.T) {
				h, before := knownHome(t, k, "")
				h.macs(knownOld, knownMAC, knownNew, knownMAC, knownPose, knownMAC)
				var args []string
				if strings.HasSuffix(name, "number") { // the search leaves the saved one out
					args = []string{knownNew}
				}
				r := h.setup(there, nil, args...)
				if h.conf() != before || strings.Contains(r.Out, "has another address now") {
					t.Errorf("the config is %q; setup said %q", h.conf(), r.Out)
				}
				if !strings.Contains(r.Out, "more than one device says it's 'den' (") || !strings.Contains(r.Out, "'den' keeps its address, "+knownOld) {
					t.Errorf("setup said %q", r.Out)
				}
			})
		}
		// On a terminal it can be a new device all the same, once the user has said so
		for _, answer := range []string{"y", ""} {
			t.Run("its address still answers, as a new one: "+answer, func(t *testing.T) {
				h, before := knownHome(t, k, "")
				answers := []contract.Answer{asked(k.asNew(), answer)}
				if answer == "y" && k.table == "tv" {
					answers = append(answers, asked("[chromecast] ", "hall"))
				}
				r := h.setup([]contract.Device{k.device(knownOld, k.id), k.device(knownNew, k.id)}, answers, knownNew)
				ended(t, r)
				if answer == "" && h.conf() != before || answer == "y" && (!strings.Contains(h.conf(), k.conf(knownOld)) || !strings.Contains(h.conf(), "host = '"+knownNew+"'")) {
					t.Errorf("the config is %q; setup said %q", h.conf(), r.Out)
				}
			})
		}
		// Two saved ones that give one id. With hall's address silent, a third doesn't become hall while den's
		// still gives the id; with hall there, it stays set up as it is
		for hall, says := range map[string]string{knownPose: "'hall' keeps its address, " + knownPose, knownNew: "more than one device says it's 'den'"} {
			t.Run("its address still answers, and hall is saved at "+hall, func(t *testing.T) {
				h, _ := knownHome(t, k, "")
				h.write("default = 'den'\n" + k.conf(knownOld) + strings.ReplaceAll(k.conf(hall), ".den]", ".hall]"))
				files, _ := filepath.Glob(h.Path("state/*/known/" + k.kind + ".den.json"))
				if len(files) != 1 {
					t.Fatalf("den is known in %q", files)
				}
				who, err := os.ReadFile(files[0])
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(strings.Replace(files[0], ".den.", ".hall.", 1), []byte(strings.ReplaceAll(string(who), knownOld, hall)), 0o600); err != nil {
					t.Fatal(err)
				}
				before := h.conf()
				r := h.setup([]contract.Device{k.device(knownOld, k.id), k.device(knownNew, k.id)}, nil, knownNew)
				ended(t, r)
				after := strings.Replace(h.conf(), "default = 'hall'", "default = 'den'", 1) // hall was the one asked for
				if after != before || h.conf() != before && hall != knownNew || !strings.Contains(r.Out, says) || strings.Contains(r.Out, "isn't set up") != (hall == knownPose) {
					t.Errorf("the config is %q; setup said %q", h.conf(), r.Out)
				}
			})
		}
		for _, answer := range []string{"y", "n"} {
			t.Run("another at its address, "+answer, func(t *testing.T) {
				h, _ := knownHome(t, k, "")
				answers := []contract.Answer{asked("Is it 'den' from now on? [y/N] ", answer)}
				if k.table == "tv" {
					name := asked("[chromecast] ", "den")
					answers = []contract.Answer{name, asked("Replace it with this one? [y/N] ", answer)}
					if answer == "n" {
						answers = append(answers, asked(name.After, "\x04"))
					}
				}
				h.setup([]contract.Device{k.device(knownOld, k.other)}, answers)
				r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{k.device(knownOld, k.other)}, k.says("vol", "30")...)
				if (r.Err == k.gone()) != (answer == "n") || (r.Code == 0) != (answer == "y") {
					t.Errorf("exit %d, %q, %q", r.Code, r.Out, r.Err)
				}
			})
		}
	})
}

// Casting goes to where the Cast device is, and never to another one at its address.
func TestRelocation187CastingGoesWhereTheDeviceIs(t *testing.T) {
	k := knownKinds[0]
	h, before := knownHome(t, k, "")
	h.Stub("add", `"$1" add "$2"; code=$?; "$1" quit >/dev/null 2>&1; exit $code`) // the caster it started ends with it
	add := func(d contract.Device) *contract.LabResult {
		return h.lab.Run(h.With("BEAM_NO_DISCOVERY=", "BEAM_TV=den"), []contract.Device{d},
			"add", h.Path("install/bin/cast"), "http://192.0.2.99/film.mp4")
	}
	if r := add(k.device(knownOld, k.other)); r.Code == 0 || !strings.Contains(r.Err, "another device answers at the Cast device's address") || h.conf() != before {
		t.Errorf("exit %d, %q, %q; the config is %q", r.Code, r.Out, r.Err, h.conf())
	}
	if r := add(k.device(knownNew, k.id)); strings.Contains(r.Err, "another device") || h.conf() != k.conf(knownNew) {
		t.Errorf("moved: exit %d, %q, %q; the config is %q", r.Code, r.Out, r.Err, h.conf())
	}
}

// An address given for one command is used as it is: never left for another, whatever is there. A Cast device
// at the address it was saved with is still told from another, as a schedule gives that one.
func TestRelocation187AnAddressGivenIsUsedAsItIs(t *testing.T) {
	eachKnown(t, func(t *testing.T, k knownKind) {
		h, before := knownHome(t, k, "")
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
			want(t, run("CAST_HOST="+knownOld, k.says("vol", "30")...), 1, "", k.gone())
			want(t, run("CAST_HOST="+knownNew, k.says("vol", "30")...), 0, k.said("30"), "")
			return
		}
		want(t, run("BEAM_SPEAKER=", "-s", knownOld, "vol", "30"), 0, "", "")
		want(t, run("BEAM_SPEAKER="+knownOld, "vol", "30"), 0, "", "")
	})
}

// An app's startup volume goes to the linked speaker where that is now, before the app opens.
func TestRelocation187TheStartupVolumeGoesWithTheSpeaker(t *testing.T) {
	k := knownKinds[1]
	h, before := knownHome(t, k, `[tv.hall]
kind = 'lg'
host = '`+lgIP+`'
speaker = 'den'
[volume_limits]
timezone = "UTC"
[volume_limits.tv.hall]
app_startup = {netflix = 20}
`)
	r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{tv("lg", lgIP), k.device(knownNew, k.id)}, "-t", "hall", "app", "netflix")
	if r.Code != 0 || h.conf() != strings.Replace(before, knownOld, knownNew, 1) {
		t.Errorf("exit %d, %q, %q; the config is %q", r.Code, r.Out, r.Err, h.conf())
	}
}
