//go:build linux || darwin

package setup

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

const (
	samsungOld   = "192.0.2.12" // where the Samsung TV was
	samsungOther = "02:00:00:00:00:31"
	samsungGone  = "samsungtv: another device answers at the TV's address. Run rimokon setup to confirm the TV\n"
	samsungKey   = keys + "/den.samsung-token"
)

// samsungHome has two Samsung TVs saved, the current one and den, which was at samsungOld, with a
// neighbour table that has both addresses.
func samsungHome(t *testing.T) (h *home, before string) {
	h = newHome(t)
	before = "default = 'attic'\n[tv.attic]\nkind = 'samsung'\nhost = '192.0.2.13'\nmac = '02:00:00:00:00:32'\n" +
		"[tv.den]\nkind = 'samsung'\nhost = '" + samsungOld + "'\nmac = '" + samsung.DefaultMAC + "'\n"
	h.write(before)
	must(t, os.MkdirAll(h.Path(keys), 0700))
	h.File(samsungKey, "saved-token", 0600)
	h.Stub("ip", `case "$3" in
`+samsungOld+`) echo "$3 dev lan0 lladdr `+samsungOther+` REACHABLE";;
`+samsungIP+`) echo "$3 dev lan0 lladdr `+samsung.DefaultMAC+` REACHABLE";;
192.0.2.14) echo "$3 dev lan0 lladdr `+samsungOther+` REACHABLE";;
esac`)
	return h, before
}

// moved is the den's TV at its new address, which answers a search by multicast too.
func moved() contract.Device {
	d := tv("samsung", samsungIP)
	d.SSDP = []contract.SSDP{{ST: samsungST, Location: "/", Server: "Samsung"}}
	return d
}

// anotherSamsung is one that's on, and notes who connects to its remote's and its volume's ports.
func anotherSamsung(ip string) contract.Device {
	return contract.Device{IP: ip, HTTPPort: 8001, TCP: []int{8002, 9197},
		SSDP: []contract.SSDP{{ST: samsungST, Location: "/", Server: "Samsung"}},
		Pages: map[string]contract.Page{"/api/v2/": {Body: `{"device": {"PowerState": "on", "name": "Other", "wifiMac": "` + samsungOther + `"}}`,
			Headers: map[string]string{"Content-Type": "application/json"}}}}
}

func searches(h contract.Heard) (all []string) {
	for _, s := range h.SSDP {
		if at := s.How + " " + s.ST; !slices.Contains(all, at) {
			all = append(all, at)
		}
	}
	return all
}

// A Samsung TV moved, and its old address went quiet or is another Samsung's now. It's found by the
// multicast alone, and gets the command; the other gets no token and no command.
func TestRelocation187FollowsTheSavedSamsung(t *testing.T) {
	was, is := anotherSamsung(samsungOld), moved()
	// It says that it's the TV, which the neighbour table doesn't. The TV on a cable, saved with its
	// Wi-Fi address, looks the same.
	posing := anotherSamsung("192.0.2.14")
	posing.Pages["/api/v2/"] = contract.Page{Body: strings.Replace(posing.Pages["/api/v2/"].Body, samsungOther, samsung.DefaultMAC, 1)}
	for name, tc := range map[string]struct {
		devices []contract.Device
		off     string
		found   bool
		err     string
	}{
		"old address silent":                 {[]contract.Device{is}, "", true, ""},
		"old address reused":                 {[]contract.Device{was, is}, "", true, ""},
		"reused, and the TV is off":          {[]contract.Device{was}, "", false, samsungGone},
		"reused, and the search is off":      {[]contract.Device{was, is}, "1", false, samsungGone},
		"silent, and the search is off":      {[]contract.Device{is}, "1", false, ""},
		"silent, and only another TV around": {[]contract.Device{anotherSamsung("192.0.2.14")}, "", false, ""},
		"silent, and another poses as it":    {[]contract.Device{posing}, "", false, ""},
		"reused, and another poses as it":    {[]contract.Device{was, posing}, "", false, samsungGone},
	} {
		t.Run(name, func(t *testing.T) {
			h, before := samsungHome(t)
			r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="+tc.off), tc.devices, "-t", "den", "vol", "30")
			after := before
			if tc.found {
				after = strings.Replace(before, samsungOld, samsungIP, 1)
				want(t, r, 0, "", "")
			} else if r.Code != 1 || r.Out != "" || tc.err != "" && r.Err != tc.err {
				t.Errorf("exit %d, %q, %q", r.Code, r.Out, r.Err)
			}
			if h.conf() != after || h.read(samsungKey) != "saved-token" {
				t.Errorf("the config is %q, the token %q", h.conf(), h.read(samsungKey))
			}
			for _, d := range tc.devices {
				heard := r.Heard[d.IP]
				asked := searches(heard)
				if tc.off != "" && len(asked) != 0 || tc.off == "" && !slices.Equal(asked, []string{"multicast " + samsungST}) {
					t.Errorf("%s heard %q", d.IP, asked)
				}
				if d.IP != samsungIP && (heard.TCP[8002] != 0 || heard.TCP[9197] != 0) {
					t.Errorf("%s, another TV, was connected to: %v", d.IP, heard.TCP)
				}
				for _, path := range heard.HTTP {
					if path != "/api/v2/" {
						t.Errorf("%s, another TV, was asked for %s", d.IP, path)
					}
				}
			}
		})
	}
}

// Status is asked every few seconds, so it never looks; it says what to do instead.
func TestRelocation187StatusNeverSearches(t *testing.T) {
	h, before := samsungHome(t)
	h.Stub("tv-screen", "exit 1")
	devices := []contract.Device{anotherSamsung(samsungOld), moved()}
	for _, words := range [][]string{{"-t", "den", "status"}, {"-t", "den", "tv", "status"}, {"status", "--all"}, {"-t", "den", "status", "--json"}, {"tvs"}} {
		r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), devices, words...)
		for _, d := range devices {
			if asked := searches(r.Heard[d.IP]); len(asked) != 0 {
				t.Errorf("%q: %s heard %q", words, d.IP, asked)
			}
		}
		if h.conf() != before {
			t.Fatalf("%q: the config is %q", words, h.conf())
		}
		if words[len(words)-1] == "status" && r.Err != samsungGone {
			t.Errorf("%q: exit %d, %q, %q", words, r.Code, r.Out, r.Err)
		}
	}
}

// What a schedule does is for the address it was made with: another TV there gets nothing, and the
// TV isn't looked for.
func TestRelocation187AnAddressGivenIsntLeft(t *testing.T) {
	h, before := samsungHome(t)
	devices := []contract.Device{anotherSamsung(samsungOld), moved()}
	r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY=", "SAMSUNGTV_HOST="+samsungOld), devices, "-t", "den", "vol", "30")
	want(t, r, 1, "", samsungGone)
	if h.conf() != before || len(searches(r.Heard[samsungIP])) != 0 {
		t.Errorf("the config is %q; heard %q", h.conf(), searches(r.Heard[samsungIP]))
	}
}

// A volume limit for the TV goes with it to its new address, also when that can't be saved: with a
// read-only config the settings still have the old one, so only the driver's word that it's the TV
// named den (ConfirmedName) has the limit apply. A level within the limit shows that the TV was
// reached there at all.
func TestRelocation187TheLimitGoesWithTheSamsung(t *testing.T) {
	const limits = `[volume_limits]
timezone = "UTC"
[volume_limits.tv.den]
quiet_hours = [{from="00:00",to="12:00",max=20},{from="12:00",to="00:00",max=20}]
`
	for name, readOnly := range map[string]bool{"saved": false, "read-only config": true} {
		t.Run(name, func(t *testing.T) {
			h, before := samsungHome(t)
			h.write(before + limits)
			if readOnly {
				if os.Geteuid() == 0 {
					t.Skip("root writes what's read-only")
				}
				file, dir := h.Path(config), h.Path("config/beam")
				must(t, os.Chmod(file, 0o400))
				must(t, os.Chmod(dir, 0o500))
				t.Cleanup(func() { os.Chmod(dir, 0o700) })
			}
			for _, tc := range []struct {
				level string
				code  int
				says  string
			}{{"15", 0, ""}, {"30", 1, "volume limit is 20 right now"}} {
				r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{moved()}, "-t", "den", "vol", tc.level)
				if r.Code != tc.code || !strings.Contains(r.Err, tc.says) || tc.says == "" && r.Err != "" {
					t.Errorf("vol %s: exit %d, %q, %q", tc.level, r.Code, r.Out, r.Err)
				}
				if asked := searches(r.Heard[samsungIP]); readOnly && len(asked) != 1 {
					t.Errorf("vol %s: the TV heard %q", tc.level, asked)
				}
			}
			if log := h.read(logFile); strings.Contains(log, "another address now; saved") == readOnly {
				t.Errorf("the log says %q", log)
			}
			if readOnly && h.conf() != before+limits {
				t.Errorf("the config is %q", h.conf())
			}
		})
	}
}

// What the message says to do works: setup puts the new TV in the old one's place, once it's asked,
// and pairs it without the old one's token.
func TestRelocation187ReplaceSamsungAtSameAddress(t *testing.T) {
	name := asked("(one word, like living_room) [samsung] ", "den")
	for tc, answer := range map[string]string{"yes": "y", "no": "n", "refused at the TV": "y"} {
		t.Run(tc, func(t *testing.T) {
			h, before := samsungHome(t)
			pairing := "accept"
			answers := []contract.Answer{name, asked("Replace it with this one? [y/N] ", answer)}
			switch tc {
			case "no":
				answers = append(answers, asked(name.After, "\x04"))
			case "refused at the TV":
				pairing = "deny"
			}
			h.Stub("replace", `"$1" setup "$2" && "$1" -t den vol 30 && echo volume-set`)
			// A question that never comes fails the test sooner than its usual 60 s
			r := h.lab.RunOnATerminal(h.With("BEAM_NO_DISCOVERY=", "RIMOKON_CONTRACT_QUESTION_WAIT=30s"), []contract.Device{tv("samsung", samsungOld, pairing, "mac="+samsungOther)},
				answers, "replace", h.Path("install/bin/rimokon"), samsungOld)
			if tc == "yes" {
				if r.Code != 0 || !strings.Contains(r.Out, "volume-set") {
					t.Fatalf("exit %d, terminal %q, stderr %q", r.Code, r.Out, r.Err)
				}
				if h.conf() != strings.Replace(strings.Replace(before, samsung.DefaultMAC, samsungOther, 1), "'attic'", "'den'", 1) ||
					h.read(samsungKey) == "saved-token" {
					t.Errorf("the config is %q, the token %q", h.conf(), h.read(samsungKey))
				}
				return
			}
			if r.Code != 1 || h.conf() != before || h.read(samsungKey) != "saved-token" {
				t.Errorf("exit %d, terminal %q; the config is %q, the token %q", r.Code, r.Out, h.conf(), h.read(samsungKey))
			}
		})
	}
}
