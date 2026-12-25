package androidtv

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

const (
	emptied  = "127.0.0.2" // where nothing listens on the TV's ports
	otherMAC = "02:00:00:00:00:41"
)

// moved is a TV that this computer is paired with, saved at the address was with its fingerprint. answers
// are who answers a search, each asked who it is; searches is how often one was made.
func moved(t *testing.T, was string, answers ...string) (sim *atvremote.Sim, d *Driver, searches *int) {
	t.Helper()
	sim, d = aTV(t, nil)
	key := keyOf(t, sim)
	if err := pair.Save(fingerprintFile("living"), key); err != nil {
		t.Fatal(err)
	}
	if err := config.WritePrivate(config.ConfigFile(), []byte(savedAt(d, was))); err != nil {
		t.Fatal(err)
	}
	d.host, d.info.Host = was, was
	return sim, d, network(t, answers...)
}

func savedAt(d *Driver, host string) string {
	return "default = 'living'\n[tv.living]\nkind = 'androidtv'\nhost = '" + host + "'\nmac = '" + d.fields["mac"] +
		"'\napi_port = " + d.fields["api_port"] + "\npair_port = " + d.fields["pair_port"] + "\n"
}

// network stands in for it: answers are who answers a search.
func network(t *testing.T, answers ...string) *int {
	t.Helper()
	was := again
	t.Cleanup(func() { again = was })
	t.Setenv("BEAM_NO_DISCOVERY", "0") // nothing is asked: again is the test's
	searches := 0
	again = func(ctx context.Context, is func(context.Context, string) bool) string {
		searches++
		if i := slices.IndexFunc(answers, func(host string) bool { return is(ctx, host) }); i >= 0 {
			return answers[i]
		}
		return ""
	}
	return &searches
}

func keyOf(t *testing.T, sim *atvremote.Sim) string {
	t.Helper()
	p, err := remotev2.Ask(bg, sim.Host()+":"+strconv.Itoa(sim.APIPort()), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return p.Key
}

// onTheSamePorts is another TV at host, on the ports sim has.
func onTheSamePorts(t *testing.T, sim *atvremote.Sim, host string, o atvremote.Options) *atvremote.Sim {
	t.Helper()
	o.Host, o.APIPort, o.PairPort = host, sim.APIPort(), sim.PairPort()
	other, err := atvremote.Start(o)
	if err != nil {
		t.Skip("one loopback address, or the port is taken: ", err)
	}
	t.Cleanup(func() { other.Close() })
	return other
}

func confText(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(config.ConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func savedPrint(t *testing.T) string {
	t.Helper()
	key, _ := pair.Load(fingerprintFile("living"))
	return key
}

func TestATVThatMovedIsFollowed(t *testing.T) {
	sim, d, searches := moved(t, emptied, "127.0.0.1")
	s := open(t, d)
	if s.host != sim.Host() || !s.AudioDestination().ConfirmedName {
		t.Errorf("at %s, its name confirmed: %v", s.host, s.AudioDestination().ConfirmedName)
	}
	s.Close()
	if got := confText(t); got != savedAt(d, sim.Host()) {
		t.Errorf("the config is %q", got)
	}
	open(t, d).Close() // where it was found
	if h, err := d.Host(bg); h != sim.Host() || err != nil || *searches != 1 {
		t.Errorf("the address is %q, %v, after %d searches", h, err, *searches)
	}
	if tv, err := d.newAdbTV(5555, adbTimeout); err != nil || tv.host != sim.Host() {
		t.Errorf("adb goes to %v, %v", tv, err)
	}
}

// At the address where the TV was found, another key is another TV, also with the same MAC address.
func TestOnlyTheKeyCountsWhereItWasFound(t *testing.T) {
	sim, d, searches := moved(t, emptied, "127.0.0.1")
	open(t, d).Close()
	shown := sim.State().Shown
	set(t, sim, map[string]any{"factory_reset": true})
	_, err := d.open(bg)
	if !errors.Is(err, follow.ErrAnother) || device.KindOf(err) != device.ErrNotPaired || *searches != 1 {
		t.Errorf("%v, after %d searches", err, *searches)
	}
	if got := sim.State().Shown; got != shown {
		t.Errorf("it was shown %d certificates", got-shown)
	}
	was := searchEvery
	t.Cleanup(func() { searchEvery = was })
	searchEvery = 0
	if _, err = d.open(bg); !errors.Is(err, follow.ErrAnother) || *searches != 2 || sim.State().Shown != shown {
		t.Errorf("%v, after %d searches", err, *searches)
	}
}

// Another TV at the address, or one that only says it's the TV, never sees this computer's certificate,
// with TLS 1.2 or 1.3. (In a run with one loopback address there's nowhere for a second.)
func TestAnotherTVSeesNoCertificate(t *testing.T) {
	for _, version := range []uint16{0, 0x0303} {
		sim, d, searches := moved(t, emptied, "127.0.0.3", "127.0.0.1")
		other := onTheSamePorts(t, sim, emptied, atvremote.Options{MAC: otherMAC, MaxTLS: version})
		twin := onTheSamePorts(t, sim, "127.0.0.3", atvremote.Options{MaxTLS: version})
		if _, err := d.ConnectForStatus(bg); !errors.Is(err, follow.ErrAnother) || *searches != 0 {
			t.Errorf("status: %v, after %d searches", err, *searches)
		}
		if got := d.Identity(bg); got != otherMAC {
			t.Errorf("the identity is %q", got)
		}
		s := open(t, d)
		if s.host != sim.Host() || *searches != 1 {
			t.Errorf("at %s, after %d searches", s.host, *searches)
		}
		s.Close()
		for _, tv := range []*atvremote.Sim{other, twin} {
			if st := tv.State(); st.Shown != 0 || st.Refused != 0 || st.PairRequests != 0 {
				t.Errorf("TLS %x: %s was shown %d certificates", version, tv.Host(), st.Shown)
			}
		}
	}
}

// Without a fingerprint, or with an address given for one command, nothing is looked for. Nor is it
// with another MAC address in the certificate, whose key alone matches.
func TestNotFollowed(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, d *Driver) (searches int){
		"no fingerprint": func(t *testing.T, _ *Driver) int {
			if err := os.Remove(fingerprintFile("living")); err != nil {
				t.Fatal(err)
			}
			return 0
		},
		"garbled": func(t *testing.T, _ *Driver) int {
			if err := pair.Save(fingerprintFile("living"), "x"); err != nil {
				t.Fatal(err)
			}
			return 0
		},
		"an address given": func(t *testing.T, _ *Driver) int { t.Setenv("ANDROIDTV_HOST", emptied); return 0 },
		"the search off":   func(t *testing.T, _ *Driver) int { t.Setenv("BEAM_NO_DISCOVERY", "1"); return 0 },
		"pinned":           func(_ *testing.T, d *Driver) int { d.pinned = true; return 0 },
		"another MAC":      func(_ *testing.T, d *Driver) int { d.fields["mac"] = otherMAC; return 1 },
	} {
		t.Run(name, func(t *testing.T) {
			sim, d, searches := moved(t, emptied, "127.0.0.1")
			before, shown := confText(t), sim.State().Shown
			want := change(t, d)
			if _, err := d.open(bg); !errors.Is(err, device.ErrUnreachable) {
				t.Errorf("open: %v", err)
			}
			if h, err := d.Host(bg); h != emptied || err != nil {
				t.Errorf("the address is %q, %v", h, err)
			}
			if *searches != want || confText(t) != before || sim.State().Shown != shown {
				t.Errorf("%d searches; the config is %q", *searches, confText(t))
			}
		})
	}
}

// A TV that's off is looked for once in a while, not each time a program that stays open asks.
func TestATVThatsOffIsLookedForOnce(t *testing.T) {
	_, d, searches := moved(t, emptied)
	for range 3 {
		if _, err := d.open(bg); !errors.Is(err, device.ErrUnreachable) || errors.Is(err, follow.ErrAnother) {
			t.Error(err)
		}
	}
	if *searches != 1 {
		t.Errorf("%d searches", *searches)
	}
}

// The command's own end isn't the TV's silence.
func TestStoppedWhileLooking(t *testing.T) {
	_, d, _ := moved(t, emptied, "127.0.0.1")
	ctx, stop := context.WithCancel(bg)
	found := again
	again = func(c context.Context, is func(context.Context, string) bool) string {
		defer stop()
		return found(c, is)
	}
	if _, err := d.open(ctx); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

// Pairing saves the fingerprint in place of the old one. A connection saves one only when there's none.
func TestTheFingerprintIsSaved(t *testing.T) {
	sim, d := unpaired(t, nil)
	if err := config.WritePrivate(config.ConfigFile(), []byte(savedAt(d, sim.Host()))); err != nil {
		t.Fatal(err)
	}
	if err := pair.Save(fingerprintFile("living"), strings.Repeat("0", 64)); err != nil {
		t.Fatal(err)
	}
	in, out := typing(sim, right)
	if _, err := d.PairWithCode(bg, "", in, out); err != nil {
		t.Fatal(err)
	}
	key := keyOf(t, sim)
	if got := savedPrint(t); got != key || d.fingerprint() != key {
		t.Errorf("pairing saved %q, not %q", got, key)
	}
	if st, err := os.Stat(fingerprintFile("living")); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", st, err)
	}
	for was, want := range map[string]string{strings.Repeat("0", 64): strings.Repeat("0", 64), "": key} {
		if err := os.Remove(fingerprintFile("living")); err != nil {
			t.Fatal(err)
		}
		if was != "" {
			if err := pair.Save(fingerprintFile("living"), was); err != nil {
				t.Fatal(err)
			}
		}
		open(t, d).Close()
		if got := savedPrint(t); got != want {
			t.Errorf("with %q saved, a connection left %q", was, got)
		}
	}
}

// Only the connection to the TV set up, and one that it takes, says which it is.
func TestTheFingerprintIsntSaved(t *testing.T) {
	for name, change := range map[string]func(d *Driver, sim *atvremote.Sim){
		"an address given":  func(d *Driver, sim *atvremote.Sim) { d.host = emptied; t.Setenv("ANDROIDTV_HOST", sim.Host()) },
		"another TV":        func(d *Driver, _ *atvremote.Sim) { d.fields["mac"] = otherMAC },
		"it isn't paired":   func(_ *Driver, sim *atvremote.Sim) { set(t, sim, map[string]any{"forget_client": true}) },
		"no name in config": func(d *Driver, _ *atvremote.Sim) { d.info.Name = "" },
	} {
		t.Run(name, func(t *testing.T) {
			sim, d := aTV(t, nil)
			t.Setenv("ANDROIDTV_HOST", "")
			change(d, sim)
			if s, err := d.open(bg); err == nil {
				s.Close()
			}
			if got := savedPrint(t); got != "" {
				t.Errorf("saved %q", got)
			}
		})
	}
}

// A command that only adb does (shot, say) follows the TV too, or says that another is there. Whether
// adb is set up right (status) is about the address as it's saved.
func TestADBFollows(t *testing.T) {
	gone := adbSays{Out: "failed to connect to " + emptied + ":5555\n"}
	says := map[string][]adbSays{"connect " + emptied + ":5555": {gone},
		"devices": {{Out: "List of devices attached\n127.0.0.1:5555\tdevice\n"}}}
	sim, d, searches := moved(t, emptied, "127.0.0.1")
	d.fields["adb"] = "1"
	withAdb(t, says)
	if _, err := d.adbHere(bg, "this", adbTimeout); !errors.Is(err, device.ErrUnreachable) || *searches != 0 {
		t.Errorf("status: %v, after %d searches", err, *searches)
	}
	if tv, err := d.adbDevice(bg, "shot", adbTimeout); err != nil || tv.host != sim.Host() || *searches != 1 {
		t.Errorf("%v, %v, after %d searches", tv, err, *searches)
	}

	_, d, searches = moved(t, emptied)
	d.fields["adb"] = "1"
	if _, err := d.adbDevice(bg, "shot", adbTimeout); !errors.Is(err, device.ErrUnreachable) || *searches != 1 {
		t.Errorf("the TV is off: %v, after %d searches", err, *searches)
	}
	onTheSamePorts(t, sim, emptied, atvremote.Options{MAC: otherMAC})
	d.fields["api_port"], d.fields["mac"] = strconv.Itoa(sim.APIPort()), sim.MAC()
	if _, err := d.adbDevice(bg, "shot", adbTimeout); !errors.Is(err, follow.ErrAnother) {
		t.Errorf("another TV is there: %v", err)
	}
}

// A status after the TV was followed says nothing of its address to the TV that's the current one.
func TestStatusOfATVThatMoved(t *testing.T) {
	const den = "default = 'den'\n[tv.den]\nkind = 'androidtv'\nhost = '192.0.2.9'\n"
	sim, d, _ := moved(t, emptied, "127.0.0.1")
	living := func(host string) string { return strings.Replace(savedAt(d, host), "default = 'living'\n", den, 1) }
	if err := config.WritePrivate(config.ConfigFile(), []byte(living(emptied))); err != nil {
		t.Fatal(err)
	}
	s := open(t, d)
	defer s.Close()
	if _, err := s.Status(bg); err != nil {
		t.Fatal(err)
	}
	if got := confText(t); got != living(sim.Host()) {
		t.Errorf("the config is %q", got)
	}
}

// What a limit needs a connection of its own for goes to the TV under the address it was opened by: a name's
// address is no other one, which would be let be as one given.
func TestAFreshConnectionIsToTheSameTV(t *testing.T) {
	sim, d := aTV(t, nil)
	d.host, d.info.Host = "localhost", "localhost"
	if err := config.WritePrivate(config.ConfigFile(), []byte(savedAt(d, "localhost")+`[volume_limits]
timezone = "UTC"
[volume_limits.tv.living]
quiet_hours = [{from="00:00",to="12:00",max=20},{from="12:00",to="00:00",max=20}]
`)); err != nil {
		t.Fatal(err)
	}
	s := open(t, d)
	defer s.Close()
	if err := s.withFreshSession(bg, func(_ context.Context, f *session, fresh bool) error {
		if !fresh || f.host != "localhost" || f.AudioDestination().ConfirmedName {
			t.Errorf("fresh: %v, to %q, its name confirmed: %v", fresh, f.host, f.AudioDestination().ConfirmedName)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	d.fields["mac"] = otherMAC // as if another TV had come there
	shown := sim.State().Shown
	err := s.withFreshSession(bg, func(context.Context, *session, bool) error { return nil })
	if !errors.Is(err, follow.ErrAnother) || sim.State().Shown != shown {
		t.Errorf("%v; it was shown %d certificates", err, sim.State().Shown-shown)
	}
}

// Whether adb is set up right is about the address as it's saved.
func TestADBStatusDoesntSearch(t *testing.T) {
	_, d, searches := moved(t, emptied, "127.0.0.1")
	d.fields["adb"] = "1"
	withAdb(t, map[string][]adbSays{"connect " + emptied + ":5555": {{Out: "failed to connect to " + emptied + ":5555\n"}}})
	var out strings.Builder
	if err := d.adbStatus(bg, &out); !errors.Is(err, device.ErrUnreachable) || *searches != 0 || !strings.Contains(out.String(), emptied+":5555") {
		t.Errorf("%v, after %d searches: %q", err, *searches, out.String())
	}
}
