//go:build linux || darwin

package setup

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

const (
	atvOld   = "192.0.2.15" // where the Android TV was
	atvElse  = "192.0.2.17"
	atvOther = "02:00:00:00:00:41"
	atvPrint = keys + "/den.androidtv-fingerprint"
	atvGone  = "androidtv: a different device answers at " + atvOld + " than the one saved for den. " +
		"If it's the right TV, pair it again with: rimokon -t den pair\n"
	atvOff = "androidtv: TV at " + atvOld + " not reachable (Couldn't connect to " + atvOld + ":6466). Is it on? Try: rimokon on\n"
)

// androidOptions are what a simulated Android TV has of its own (sim).
func androidOptions(opts *atvremote.Options, own map[string]string) error {
	opts.MAC = own["mac"]
	read := func(what string) (*pem.Block, error) {
		data, err := os.ReadFile(own[what])
		if err != nil {
			return nil, err
		}
		if b, _ := pem.Decode(data); b != nil {
			return b, nil
		}
		return nil, errors.New(what + ": no PEM in it")
	}
	if own["key"] != "" {
		b, err := read("key")
		if err != nil {
			return err
		}
		if opts.Key, err = x509.ParsePKCS1PrivateKey(b.Bytes); err != nil {
			return err
		}
	}
	if own["paired"] != "" {
		b, err := read("paired")
		if err != nil {
			return err
		}
		cert, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return err
		}
		opts.Paired = append(opts.Paired, cert)
	}
	if own["heard"] != "" {
		f, err := os.OpenFile(own["heard"], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		opts.Shown = func() { fmt.Fprintln(f, "certificate") }
		opts.AfterKey = func(int, int) { fmt.Fprintln(f, "key") }
	}
	return nil
}

// atvHouse is a home with two Android TVs saved, the current one and den, which was at atvOld, and
// this computer paired with them. The den's TV keeps its key from one run to the next.
type atvHouse struct {
	*home
	before string // the config
	saved  string // the fingerprint of the den's TV
}

func androidHome(t *testing.T) *atvHouse {
	t.Helper()
	h := &atvHouse{home: newHome(t)}
	h.before = "default = 'attic'\n[tv.attic]\nkind = 'androidtv'\nhost = '192.0.2.13'\nmac = '02:00:00:00:00:42'\n" +
		"[tv.den]\nkind = 'androidtv'\nhost = '" + atvOld + "'\nmac = '" + atvremote.DefaultMAC + "'\n"
	h.write(h.before)
	must(t, os.MkdirAll(h.Path(keys), 0o700))
	cert, key, err := remotev2.MakeIdentity("Rimokon")
	must(t, err)
	h.File(keys+"/androidtv-cert.pem", string(cert), 0o600)
	h.File(keys+"/androidtv-key.pem", string(key), 0o600)
	h.saved = h.newKey("den")
	h.File(atvPrint, h.saved, 0o600)
	return h
}

// newKey makes the key called name, and gives its fingerprint: the SHA-256 of the public key as a
// certificate has it.
func (h *atvHouse) newKey(name string) string {
	h.t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	must(h.t, err)
	h.File(name+".pem", string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})), 0o600)
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	must(h.t, err)
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])
}

// android is an Android TV at ip that's on and answers a search. It knows this computer; what it
// heard is in ip's file.
func (h *atvHouse) android(ip string, own ...string) contract.Device {
	const service = "_androidtvremote2._tcp.local"
	name := dnsName("Den." + service)
	d := tv("androidtv", ip, append([]string{"paired=" + h.Path(keys+"/androidtv-cert.pem"), "heard=" + h.Path(ip)}, own...)...)
	d.AndroidMDNS = [][]byte{slices.Concat([]byte{0, 0, 0x84, 0, 0, 0, 0, 1, 0, 0, 0, 1},
		dnsRecord(dnsName(service), 12, name),
		dnsRecord(name, 33, append([]byte{0, 0, 0, 0, 0x19, 0x42}, dnsName("den.local")...)))}
	return d
}

// theDens is the den's own TV, at ip. twin has its name and MAC address, and another key; other
// has its own of everything.
func (h *atvHouse) theDens(ip string) contract.Device {
	return h.android(ip, "key="+h.Path("den.pem"))
}
func (h *atvHouse) twin(ip string) contract.Device { return h.android(ip) }
func (h *atvHouse) other(ip string) contract.Device {
	return h.android(ip, "mac="+atvOther)
}

// heardAt is what the TV at ip heard, without the certificates after the first: one connection or two
// is the driver's business.
func (h *atvHouse) heardAt(ip string) string {
	return strings.Join(slices.Compact(h.lines(ip)), " ")
}

// An Android TV moved, and its old address went quiet or is another one's now. It's found by the
// multicast alone and by its key, and gets the command. Another TV sees no certificate of this
// computer's, so no key either, whatever it says it is.
func TestRelocation187FollowsTheSavedAndroidTV(t *testing.T) {
	type house = func(h *atvHouse) []contract.Device
	is := func(h *atvHouse) []contract.Device { return []contract.Device{h.theDens(atvIP)} }
	for name, tc := range map[string]struct {
		devices  house
		off      string
		print    string // "" for the den's
		found    bool
		searched bool
		err      string
	}{
		"old address silent": {is, "", "", true, true, ""},
		"old address reused": {func(h *atvHouse) []contract.Device {
			return []contract.Device{h.other(atvOld), h.theDens(atvIP)}
		}, "", "", true, true, ""},
		"reused, and another poses as it": {func(h *atvHouse) []contract.Device {
			return []contract.Device{h.other(atvOld), h.twin(atvElse), h.theDens(atvIP)}
		}, "", "", true, true, ""},
		"reused, and the TV is off": {func(h *atvHouse) []contract.Device {
			return []contract.Device{h.other(atvOld), h.twin(atvElse)}
		}, "", "", false, true, atvGone},
		"silent, and the TV is off": {func(h *atvHouse) []contract.Device {
			return []contract.Device{h.other(atvIP), h.twin(atvElse)}
		}, "", "", false, true, atvOff},
		"reused, and the search is off": {func(h *atvHouse) []contract.Device {
			return []contract.Device{h.other(atvOld), h.theDens(atvIP)}
		}, "1", "", false, false, atvGone},
		"silent, and the search is off":  {is, "1", "", false, false, atvOff},
		"silent, and no key is saved":    {is, "", "none", false, false, atvOff},
		"silent, and the key is garbled": {is, "", "?", false, false, atvOff},
	} {
		t.Run(name, func(t *testing.T) {
			h := androidHome(t)
			switch tc.print {
			case "none":
				must(t, os.Remove(h.Path(atvPrint)))
			case "?":
				h.File(atvPrint, tc.print, 0o600)
			}
			devices := tc.devices(h)
			r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="+tc.off), devices, "-t", "den", "key", "HOME")
			after := h.before
			if tc.found {
				after = strings.Replace(after, atvOld, atvIP, 1)
				want(t, r, 0, "", "")
			} else {
				want(t, r, 1, "", tc.err)
			}
			if h.conf() != after {
				t.Errorf("the config is %q", h.conf())
			}
			if tc.print == "" && h.read(atvPrint) != h.saved {
				t.Errorf("the fingerprint is %q", h.read(atvPrint))
			}
			for _, d := range devices {
				if asked := len(r.Heard[d.IP].MDNS) > 0; asked != tc.searched {
					t.Errorf("%s was searched for: %v", d.IP, r.Heard[d.IP].MDNS)
				}
				heard := ""
				if tc.found && d.IP == atvIP {
					heard = "certificate key"
				}
				if got := h.heardAt(d.IP); got != heard {
					t.Errorf("%s heard %q, want %q", d.IP, got, heard)
				}
			}
		})
	}
}

// At the saved address only another MAC address is another TV. A TV with another key is used as
// before, or says that it doesn't know this computer once it was reset; nothing is looked for, and
// the fingerprint stays.
func TestRelocation187AnotherKeyAtTheSavedAddress(t *testing.T) {
	for name, tc := range map[string]struct {
		tv    func(h *atvHouse) contract.Device
		code  int
		err   string
		heard string
	}{
		"it knows this computer": {func(h *atvHouse) contract.Device { return h.twin(atvOld) }, 0, "", "certificate key"},
		"it was reset": {func(h *atvHouse) contract.Device {
			d := h.twin(atvOld)
			d.Run = slices.DeleteFunc(d.Run, func(arg string) bool { return strings.HasPrefix(arg, "paired=") })
			return d
		}, 1, "androidtv: the TV doesn't know this machine any more; pair again: rimokon -t den pair\n", "certificate"},
	} {
		t.Run(name, func(t *testing.T) {
			h := androidHome(t)
			r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{tc.tv(h), h.theDens(atvIP)}, "-t", "den", "key", "HOME")
			want(t, r, tc.code, "", tc.err)
			if h.conf() != h.before || h.read(atvPrint) != h.saved || len(r.Heard[atvIP].MDNS) != 0 ||
				h.heardAt(atvOld) != tc.heard || h.heardAt(atvIP) != "" {
				t.Errorf("the config is %q; %s heard %q; %s heard %q and %v", h.conf(), atvOld, h.heardAt(atvOld), atvIP, h.heardAt(atvIP), r.Heard[atvIP].MDNS)
			}
		})
	}
}

// Status is asked every few seconds, so it never looks. Another TV there sees no certificate either.
func TestRelocation187AndroidStatusNeverSearches(t *testing.T) {
	h := androidHome(t)
	h.Stub("tv-screen", "exit 1")
	devices := []contract.Device{h.other(atvOld), h.theDens(atvIP)}
	for _, words := range [][]string{{"-t", "den", "status"}, {"-t", "den", "tv", "status"}, {"status", "--all"}, {"-t", "den", "status", "--json"}, {"tvs"}} {
		r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), devices, words...)
		for _, d := range devices {
			if len(r.Heard[d.IP].MDNS) != 0 || h.heardAt(d.IP) != "" {
				t.Errorf("%q: %s heard %v, %q", words, d.IP, r.Heard[d.IP].MDNS, h.heardAt(d.IP))
			}
		}
		if h.conf() != h.before {
			t.Fatalf("%q: the config is %q", words, h.conf())
		}
		if words[len(words)-1] == "status" && r.Err != atvGone {
			t.Errorf("%q: exit %d, %q, %q", words, r.Code, r.Out, r.Err)
		}
	}
}

// An address given for one command is never left for another.
func TestRelocation187AnAndroidTVsAddressGivenIsntLeft(t *testing.T) {
	h := androidHome(t)
	for _, address := range []string{atvOld, atvElse} {
		r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY=", "ANDROIDTV_HOST="+address), []contract.Device{h.theDens(atvIP)}, "-t", "den", "key", "HOME")
		want(t, r, 1, "", strings.ReplaceAll(atvOff, atvOld, address))
		if h.conf() != h.before || len(r.Heard[atvIP].MDNS) != 0 {
			t.Errorf("the config is %q; heard %v", h.conf(), r.Heard[atvIP].MDNS)
		}
	}
}

// A volume limit for the TV goes with it to its new address, also when that can't be saved.
func TestRelocation187TheLimitGoesWithTheAndroidTV(t *testing.T) {
	h := androidHome(t)
	h.readOnly(h.before + `[volume_limits]
timezone = "UTC"
[volume_limits.tv.den]
quiet_hours = [{from="00:00",to="12:00",max=20},{from="12:00",to="00:00",max=20}]
`)
	r := h.lab.Beam(h.With("BEAM_NO_DISCOVERY="), []contract.Device{h.theDens(atvIP)}, "-t", "den", "vol", "up")
	if r.Code != 1 || !strings.Contains(r.Err, "volume limit is 20 right now") || h.heardAt(atvIP) != "certificate" {
		t.Errorf("exit %d, %q, %q; the TV heard %q", r.Code, r.Out, r.Err, h.heardAt(atvIP))
	}
	if log := h.read(logFile); strings.Contains(log, "another address now; saved") {
		t.Errorf("the log says %q", log)
	}
}

// The first good connection to the saved address saves the fingerprint when there's none. One to
// an address given, or to another TV, saves nothing.
func TestRelocation187TheFirstConnectionSavesTheKey(t *testing.T) {
	for name, tc := range map[string]struct {
		device func(h *atvHouse, ip string) contract.Device
		ip     string
		env    string
		saves  bool
	}{
		"the saved address": {(*atvHouse).theDens, atvOld, "", true},
		"another TV there":  {(*atvHouse).other, atvOld, "", false},
		"an address given":  {(*atvHouse).theDens, atvElse, atvElse, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := androidHome(t)
			must(t, os.Remove(h.Path(atvPrint)))
			h.lab.Beam(h.With("BEAM_NO_DISCOVERY=", "ANDROIDTV_HOST="+tc.env), []contract.Device{tc.device(h, tc.ip)}, "-t", "den", "key", "HOME")
			st, err := os.Stat(h.Path(atvPrint))
			switch {
			case !tc.saves:
				if err == nil {
					t.Errorf("saved %q", h.read(atvPrint))
				}
			case err != nil:
				t.Error(err)
			case h.read(atvPrint) != h.saved || st.Mode().Perm() != 0o600:
				t.Errorf("saved %q, %v", h.read(atvPrint), st.Mode())
			}
		})
	}
}

// Setup saves the fingerprint of the TV it pairs, or finds paired, in place of the old one, and puts
// that back when pairing isn't finished. Removing the TV takes it along.
func TestRelocation187SetupSavesTheAndroidTVsKey(t *testing.T) {
	name := asked("(one word, like living_room) [androidtv] ", "den")
	adbNo := asked("what's playing and seeking [y/N] ", "")
	for tc, answers := range map[string][]contract.Answer{
		"pairs":                {code, adbNo},
		"is paired already":    {adbNo},
		"pairing is given up":  {asked("code: ", "\x04")},
		"the TV is taken out":  {code, adbNo},
		"it was at an address": {name, asked("Is this the same TV, at a new address? [y/N] ", "y"), code, adbNo},
	} {
		t.Run(tc, func(t *testing.T) {
			h := androidHome(t)
			fresh := h.newKey("new")
			conf := strings.Replace(h.before, atvOld, atvIP, 1)
			if tc == "it was at an address" {
				conf = strings.Replace(h.before, "mac = '"+atvremote.DefaultMAC+"'\n", "", 1)
			}
			h.write(conf)
			d := h.android(atvIP, "key="+h.Path("new.pem"))
			if tc != "is paired already" {
				d.Run = slices.DeleteFunc(d.Run, func(arg string) bool { return strings.HasPrefix(arg, "paired=") })
			}
			r := h.lab.RunOnATerminal(h.With("BEAM_NO_DISCOVERY=", "RIMOKON_CONTRACT_QUESTION_WAIT=30s"), []contract.Device{d}, answers,
				h.Path("install/bin/rimokon"), "setup", atvIP)
			if tc == "pairing is given up" {
				if r.Code != 1 || h.conf() != conf || h.read(atvPrint) != h.saved {
					t.Errorf("exit %d, the config is %q, the fingerprint %q", r.Code, h.conf(), h.read(atvPrint))
				}
				return
			}
			if r.Code != 0 {
				t.Fatalf("exit %d, the terminal shows %q", r.Code, r.Out)
			}
			st, err := os.Stat(h.Path(atvPrint))
			must(t, err)
			if h.read(atvPrint) != fresh || st.Mode().Perm() != 0o600 {
				t.Errorf("the fingerprint is %q (%v), want %q", h.read(atvPrint), st.Mode(), fresh)
			}
			if tc == "the TV is taken out" {
				want(t, h.lab.Beam(h.Home, nil, "forget", "den"), 0, regexp.MustCompile(""), "")
				if left, _ := filepath.Glob(h.Path(keys + "/den.*")); len(left) != 0 {
					t.Errorf("left: %q", left)
				}
			}
		})
	}
}
