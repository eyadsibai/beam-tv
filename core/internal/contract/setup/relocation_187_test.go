//go:build linux || darwin

package setup

import (
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func TestRelocation187AnotherLGAtSavedAddress(t *testing.T) {
	h := newHome(t)
	h.write("default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '" + lgIP + "'\nmac = 'aa:bb:cc:dd:ee:ff'\n")
	must(t, os.MkdirAll(h.Path(keys), 0700))
	h.File(keys+"/den.lg-client-key", "saved-pairing", 0600)
	h.Stub("ip", `echo "$3 dev lan0 lladdr `+lg.DefaultMAC+` REACHABLE"`)
	r := h.lab.Beam(h.Home, []contract.Device{tv("lg", lgIP)}, "-t", "den", "vol", "30")
	want(t, r, 1, "", "lgtv: another device answers at the TV's address. Run rimokon setup to confirm the TV\n")
	if h.read(keys+"/den.lg-client-key") != "saved-pairing" {
		t.Error("the replacement changed the pairing")
	}
}

// An LG moved and the old address either went quiet or now belongs to a
// different TV. Only the matching receiver may be paired and remembered.
func TestRelocation187FollowsTheSavedLG(t *testing.T) {
	const old = "192.0.2.11"
	for _, tc := range []struct {
		name            string
		occupied, match bool
	}{
		{"old address silent", false, true},
		{"old address reused", true, true},
		{"neither matches", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHome(t)
			before := "default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '" + old + "'\nmac = '" + lg.DefaultMAC + "'\n"
			h.write(before)
			devices := []contract.Device{tv("lg", lgIP)}
			if tc.occupied {
				devices = append(devices, tv("lg", old, "deny"))
			}
			claim := "aa:bb:cc:dd:ee:ff"
			if tc.match {
				claim = lg.DefaultMAC
			}
			h.Stub("ip", `case "$3" in
            `+old+`) echo "$3 dev lan0 lladdr aa:bb:cc:dd:ee:ff REACHABLE";;
            `+lgIP+`) echo "$3 dev lan0 lladdr `+claim+` REACHABLE";;
            esac`)
			h.Stub("avahi-resolve", `echo query >>'`+h.Path("queries")+`'; printf '%s\t`+lgIP+`\n' "$3"`)
			r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), devices, "-t", "den", "vol", "30")
			if n := len(h.lines("queries")); n != 1 {
				t.Errorf("mDNS queries: %d, want one", n)
			}
			if tc.match {
				want(t, r, 0, "", "Accept the pairing prompt on the TV...\n")
				if !strings.Contains(h.conf(), "host = '"+lgIP+"'") || !strings.Contains(h.conf(), lg.DefaultMAC) {
					t.Fatal("did not remember the matching TV's new address")
				}
			} else {
				want(t, r, 1, "", "lgtv: another device answers at the TV's address. Run rimokon setup to confirm the TV\n")
				if h.conf() != before || len(h.keyFiles()) != 0 {
					t.Fatal("changed settings or paired another device")
				}
			}
		})
	}
}

// The recovery suggested after a MAC mismatch has to work even if the
// address, kind and TV name are all unchanged.
func TestRelocation187ReplaceAtSameAddress(t *testing.T) {
	const before = "default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '" + lgIP + "'\nmac = 'aa:bb:cc:dd:ee:ff' # identity\ncast = 'dlna'\n"
	const key = keys + "/den.lg-client-key"
	name := asked("name for "+lgName+" ("+lgIP+")? (one word, like living_room) [lg] ", "den")
	for _, tc := range []string{"yes", "no", "denied by TV", "pair"} {
		t.Run(tc, func(t *testing.T) {
			h := newHome(t)
			h.write(before)
			must(t, os.MkdirAll(h.Path(keys), 0700))
			h.File(key, "old-pairing", 0600)
			h.Stub("ip", `echo "$3 dev lan0 lladdr `+lg.DefaultMAC+` REACHABLE"`)
			devices := []contract.Device{tv("lg", lgIP)}
			if tc == "pair" {
				r := h.lab.Beam(h.Home, devices, "-t", "den", "pair")
				if r.Code != 1 || !strings.Contains(r.Err, "Run rimokon setup") {
					t.Fatalf("pair exit %d, stderr %q", r.Code, r.Err)
				}
			} else {
				answers := []contract.Answer{name, asked("Replace it with this one? [y/N] ", "y")}
				if tc == "no" {
					answers[1].Type = "n"
					answers = append(answers, asked(name.After, "\x04"))
				}
				if tc == "denied by TV" {
					devices = []contract.Device{tv("lg", lgIP, "deny")}
				}
				// Keep the same simulated LG (and its pairing) alive for both commands.
				const run = `"$1" setup "$2" && "$1" -t den vol 30 && echo volume-set`
				if tc == "yes" {
					// Give this simulator a working key before its identity changes.
					// Reusing it for the replacement would skip the second prompt.
					h.Stub("ip", `mac=aa:bb:cc:dd:ee:ff
[ ! -f "$HOME/replaced" ] || mac=`+lg.DefaultMAC+`
echo "$3 dev lan0 lladdr $mac REACHABLE"`)
					h.Stub("replace-lg", `"$1" -t den pair && : > "$HOME/replaced" && `+run)
				} else {
					h.Stub("replace-lg", run)
				}
				r := h.lab.RunOnATerminal(h.With("BEAM_NO_DISCOVERY="), devices, answers, "replace-lg", h.Path("install/bin/rimokon"), lgIP)
				if tc == "yes" {
					if r.Code != 0 || !strings.Contains(r.Out, "volume-set") {
						t.Fatalf("exit %d, terminal %q, stderr %q", r.Code, r.Out, r.Err)
					}
					if strings.Count(r.Out, "Accept the pairing prompt") != 2 {
						t.Fatal("replacement reused the old key or volume prompted again")
					}
					if h.conf() != strings.Replace(before, "aa:bb:cc:dd:ee:ff", lg.DefaultMAC, 1) || h.read(key) == "old-pairing" {
						t.Fatal("setup did not replace just the identity and pairing")
					}
					return
				}
				if r.Code != 1 || (tc == "denied by TV" && !strings.Contains(r.Out, "Accept the pairing prompt")) {
					t.Fatalf("exit %d, terminal %q, stderr %q", r.Code, r.Out, r.Err)
				}
			}
			if h.conf() != before || h.read(key) != "old-pairing" {
				t.Error("settings or pairing changed without a successful replacement")
			}
		})
	}
}
