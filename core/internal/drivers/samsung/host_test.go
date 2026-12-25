package samsung

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

const (
	tvMAC    = "02:00:00:00:00:30" // the fake TV's
	otherMAC = "02:00:00:00:00:31"
	emptied  = "127.0.0.2" // where nothing listens on the fake TV's ports
)

// lan stands in for the network: macs are the neighbour table, and found is who answers a search,
// which is then asked who it is. It returns how often one was made.
func lan(t *testing.T, found string, macs map[string]string) *int {
	t.Helper()
	wasMAC, wasAgain := macOf, again
	t.Cleanup(func() { macOf, again = wasMAC, wasAgain })
	t.Setenv("BEAM_NO_DISCOVERY", "0") // nothing is asked: again is the test's
	macOf = func(host string) string { return macs[host] }
	searches := 0
	again = func(ctx context.Context, is func(context.Context, string) bool) string {
		searches++
		if found == "" || !is(ctx, found) {
			return ""
		}
		return found
	}
	return &searches
}

func (tv *fakeTV) at(host, mac string) *Driver {
	d := tv.driver()
	d.host, d.mac = host, mac
	return d
}

func savedAt(host, mac string) string {
	return "default = 'living'\n[tv.living]\nkind = 'samsung'\nhost = '" + host + "'\nmac = '" + mac + "'\n"
}

func conf(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(config.ConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// everything is each way a command gets to the TV.
var everything = map[string]func(ctx context.Context, d *Driver, s *session) error{
	"volume": func(ctx context.Context, _ *Driver, s *session) error { _, err := s.Volume(ctx); return err },
	"set volume": func(ctx context.Context, _ *Driver, s *session) error {
		return s.SetVolume(ctx, device.VolumeChange{To: 20})
	},
	"step": func(ctx context.Context, _ *Driver, s *session) error {
		return s.SetVolume(ctx, device.VolumeChange{Step: 1})
	},
	"mute": func(ctx context.Context, _ *Driver, s *session) error { return s.Mute(ctx, true) },
	"key":  func(ctx context.Context, _ *Driver, s *session) error { return s.Key(ctx, "home") },
	"hold": func(ctx context.Context, d *Driver, _ *session) error {
		return d.HoldKey(ctx, "up", time.Millisecond)
	},
	"off":  func(ctx context.Context, d *Driver, _ *session) error { _, err := d.TurnOff(ctx); return err },
	"apps": func(ctx context.Context, _ *Driver, s *session) error { _, err := s.installedAppsErr(ctx); return err },
	"prepare": func(ctx context.Context, d *Driver, _ *session) error {
		return d.PrepareAppLaunch(ctx, func(string) {})
	},
	"resolve": func(ctx context.Context, _ *Driver, s *session) error {
		_, err := s.Resolve(ctx, []string{"youtube"})
		return err
	},
	"launch": func(ctx context.Context, _ *Driver, s *session) error {
		return s.Launch(ctx, device.App{ID: "111299001912", Name: "YouTube"}, nil)
	},
	"host": func(ctx context.Context, d *Driver, _ *session) error { _, err := d.Host(ctx); return err },
	"connect": func(ctx context.Context, d *Driver, _ *session) error {
		_, err := d.Connect(ctx, device.PairNever)
		return err
	},
}

func (s *session) installedAppsErr(ctx context.Context) ([]device.App, error) {
	list, _, err := s.installedApps(ctx)
	return list, err
}

// Another TV at the saved address gets nothing: no token, key, volume or launch.
func TestAnotherTVGetsNothing(t *testing.T) {
	for name, do := range everything {
		for how, override := range map[string]string{"": "", ", its own address given": "127.0.0.1"} {
			t.Run(name+how, func(t *testing.T) {
				before := savedAt("127.0.0.1", otherMAC)
				fresh(t, before)
				t.Setenv("SAMSUNGTV_HOST", override)
				searches := lan(t, "", map[string]string{"127.0.0.1": tvMAC})
				tv := newFakeTV(t)
				token(t, "12345678")
				d := tv.at("127.0.0.1", otherMAC)
				touched := 0
				d.volume = func(context.Context, string) (int, bool, error) { touched++; return 15, true, nil }
				d.setVolume = func(context.Context, string, int) error { touched++; return nil }
				d.setMute = func(context.Context, string, bool) error { touched++; return nil }
				s := connect(t, d)
				for range 2 { // the second is no other: neither is it searched for again
					if err := do(context.Background(), d, s); !errors.Is(err, follow.ErrAnother) {
						t.Errorf("%v", err)
					}
				}
				tv.mu.Lock()
				defer tv.mu.Unlock()
				if tv.opens+touched+len(tv.keys)+len(tv.launches)+len(tv.probes) != 0 {
					t.Errorf("the other TV got %d connections, %d volumes, keys %q, launches %q, probes %q",
						tv.opens, touched, tv.keys, tv.launches, tv.probes)
				}
				want := 1
				if override != "" {
					want = 0
				}
				if *searches != want || conf(t) != before {
					t.Errorf("%d searches (want %d), the config %q", *searches, want, conf(t))
				}
			})
		}
	}
}

// The TV has another address: it's found once, and gets the command, its token and nothing twice.
func TestFollowsTheTV(t *testing.T) {
	fresh(t, savedAt(emptied, tvMAC)+"[tv.other]\nkind = 'samsung'\nhost = '127.0.0.9'\nmac = '"+otherMAC+"'\n")
	searches := lan(t, "127.0.0.1", map[string]string{"127.0.0.1": tvMAC})
	tv := newFakeTV(t)
	token(t, "12345678")
	tv.tokens["12345678"] = true
	d := tv.at(emptied, tvMAC)
	asked := ""
	d.volume = func(_ context.Context, host string) (int, bool, error) { asked = host; return 15, true, nil }
	s := connect(t, d)
	ctx := context.Background()
	if _, err := s.Volume(ctx); err != nil || asked != "127.0.0.1" {
		t.Fatalf("the volume at %q: %v", asked, err)
	}
	for range 2 {
		if err := s.Key(ctx, "home"); err != nil {
			t.Fatal(err)
		}
	}
	if h, err := d.Host(ctx); h != "127.0.0.1" || err != nil {
		t.Errorf("host %q, %v", h, err)
	}
	keys, _, _, prompts, _ := tv.state()
	for end := time.Now().Add(10 * time.Second); len(keys) < 2 && time.Now().Before(end); keys, _, _, prompts, _ = tv.state() {
		time.Sleep(5 * time.Millisecond)
	}
	if len(keys) != 2 || prompts != 0 {
		t.Errorf("keys %q, %d prompts", keys, prompts)
	}
	if *searches != 1 {
		t.Errorf("%d searches", *searches)
	}
	if got := conf(t); got != savedAt("127.0.0.1", tvMAC)+"[tv.other]\nkind = 'samsung'\nhost = '127.0.0.9'\nmac = '"+otherMAC+"'\n" {
		t.Errorf("the config is %q", got)
	}
	if log := logged(t); strings.Contains(log, "127.0.0") || strings.Contains(log, tvMAC) ||
		!strings.Contains(log, "samsung: the TV has another address now; saved") {
		t.Errorf("the log: %q", log)
	}
	if !s.audioTarget("127.0.0.1").ConfirmedName || s.audioTarget(emptied).ConfirmedName {
		t.Error("the limits for the TV aren't told that it's the one named")
	}
}

// A pinned TV that moved is only one that doesn't answer: nothing goes to where it is now.
func TestAPinnedTVIsntFollowed(t *testing.T) {
	fresh(t, savedAt(emptied, tvMAC))
	searches := lan(t, "127.0.0.1", map[string]string{"127.0.0.1": tvMAC})
	tv := newFakeTV(t)
	token(t, "12345678")
	tv.tokens["12345678"] = true
	d := tv.at(emptied, tvMAC)
	d.pinned = true
	if _, err := d.Connect(t.Context(), device.PairNever); err == nil {
		t.Error("it was found")
	}
	if h, err := d.Host(t.Context()); h != emptied || err != nil {
		t.Errorf("host %q, %v", h, err)
	}
	if *searches != 0 || conf(t) != savedAt(emptied, tvMAC) {
		t.Errorf("%d searches; the config is %q", *searches, conf(t))
	}
}

// What answers a search is used only when the neighbour table says that it's the TV saved: what a
// device says of itself, anything on the network can say while the TV is off.
func TestDoesntFollowAnotherTV(t *testing.T) {
	nobody := device.ErrUnreachable
	if runtime.GOOS != "linux" { // a Mac has only 127.0.0.1: nothing answers at the others
		nobody = device.ErrNoAnswer
	}
	was := dialWait
	t.Cleanup(func() { dialWait = was })
	dialWait = time.Second
	for name, tc := range map[string]struct{ saved, neighbour string }{
		"another":                             {otherMAC, tvMAC},
		"not in the neighbour table":          {otherMAC, ""},
		"one that says it's the TV":           {tvMAC, otherMAC},
		"one that says so, not in the table":  {tvMAC, ""},
		"the TV, on a cable, its Wi-Fi saved": {tvMAC, "02:00:00:00:00:33"}, // can't be told from the one above
	} {
		t.Run(name, func(t *testing.T) {
			before := savedAt(emptied, tc.saved)
			fresh(t, before)
			lan(t, "127.0.0.1", map[string]string{"127.0.0.1": tc.neighbour})
			tv := newFakeTV(t)
			token(t, "12345678")
			if err := connect(t, tv.at(emptied, tc.saved)).Key(context.Background(), "home"); !errors.Is(err, nobody) || !strings.Contains(err.Error(), emptied) {
				t.Errorf("%v", err)
			}
			if tv.opened() != 0 || conf(t) != before {
				t.Errorf("%d connections, the config %q", tv.opened(), conf(t))
			}
		})
	}
}

// A program that stays open asks who's there before each connection that shows the token: the
// address may be another TV's since the last one.
func TestTheTokenIsntShownToALaterTV(t *testing.T) {
	for name, saved := range map[string]string{"at the saved address": "127.0.0.1", "at the one it was found at": emptied} {
		t.Run(name, func(t *testing.T) {
			fresh(t, savedAt(saved, tvMAC))
			macs := map[string]string{"127.0.0.1": tvMAC}
			lan(t, "127.0.0.1", macs)
			tv := newFakeTV(t)
			token(t, "12345678")
			tv.tokens["12345678"] = true
			d := tv.at(saved, tvMAC)
			ctx := context.Background()
			for range 2 {
				s := connect(t, d)
				if err := s.Key(ctx, "home"); err != nil {
					t.Fatal(err)
				}
				s.Close()
			}
			opened := tv.opened()
			macs["127.0.0.1"] = otherMAC
			tv.set(func() { tv.info = `={"device": {"PowerState": "on", "wifiMac": "` + otherMAC + `"}}` })
			if err := connect(t, d).Key(ctx, "home"); !errors.Is(err, follow.ErrAnother) {
				t.Errorf("%v", err)
			}
			if tv.opened() != opened {
				t.Error("the token went to another TV")
			}
			// and what needs no token, before long
			was := trusted
			trusted = 0
			defer func() { trusted = was }()
			if err := connect(t, d).Mute(ctx, true); !errors.Is(err, follow.ErrAnother) {
				t.Errorf("mute: %v", err)
			}
		})
	}
}

// Such a program finds the TV again when it moves once more, but doesn't search at each key while
// it's off.
func TestAnotherMoveLater(t *testing.T) {
	fresh(t, savedAt("127.0.0.3", tvMAC))
	macs := map[string]string{"127.0.0.1": tvMAC}
	searches := lan(t, "", macs)
	tv := newFakeTV(t)
	d := tv.at("127.0.0.3", tvMAC)
	ctx := context.Background()
	for range 3 {
		if h, err := d.Host(ctx); h != "127.0.0.3" || err != nil {
			t.Fatalf("%q, %v", h, err)
		}
	}
	if *searches != 1 {
		t.Errorf("%d searches", *searches)
	}
	was := searchEvery
	searchEvery = 0
	defer func() { searchEvery = was }()
	again = func(ctx context.Context, is func(context.Context, string) bool) string {
		if is(ctx, "127.0.0.1") {
			return "127.0.0.1"
		}
		return ""
	}
	if h, err := d.Host(ctx); h != "127.0.0.1" || err != nil {
		t.Errorf("%q, %v", h, err)
	}
	if conf(t) != savedAt("127.0.0.1", tvMAC) {
		t.Errorf("the config is %q", conf(t))
	}
}

// Status is asked every few seconds: it says that another TV is there, or that none is, and doesn't
// look any further. Nor does it take another's MAC address for the TV's.
func TestStatusNeverSearches(t *testing.T) {
	for name, tc := range map[string]struct {
		host, mac, saved string
		want             error
	}{
		"another":  {"127.0.0.1", otherMAC, otherMAC, follow.ErrAnother},
		"silent":   {emptied, tvMAC, tvMAC, device.ErrUnreachable},
		"its own":  {"127.0.0.1", tvMAC, tvMAC, nil},
		"none yet": {"127.0.0.1", "", tvMAC, nil},
	} {
		t.Run(name, func(t *testing.T) {
			fresh(t, strings.Replace(savedAt(tc.host, tc.mac), "mac = ''\n", "", 1))
			searches := lan(t, "127.0.0.1", map[string]string{"127.0.0.1": tvMAC})
			tv := newFakeTV(t)
			if _, err := connect(t, tv.at(tc.host, tc.mac)).Status(context.Background()); !errors.Is(err, tc.want) {
				t.Errorf("%v", err)
			}
			if *searches != 0 || conf(t) != savedAt(tc.host, tc.saved) {
				t.Errorf("%d searches, the config %q", *searches, conf(t))
			}
		})
	}
}

// A TV that can't be told from another is used as it always was.
func TestATVThatCantBeTold(t *testing.T) {
	for name, tc := range map[string]struct {
		mac, info string
		macs      map[string]string
		infos     int
	}{
		"no MAC address saved":           {"", "", map[string]string{"127.0.0.1": otherMAC}, 0},
		"not a MAC address":              {"living", "", map[string]string{"127.0.0.1": otherMAC}, 0},
		"its cable's, typed in":          {otherMAC, "", map[string]string{"127.0.0.1": otherMAC}, 0},
		"its Wi-Fi's, but it's on cable": {tvMAC, "", map[string]string{"127.0.0.1": otherMAC}, 1},
		"not in the neighbour table":     {otherMAC, "", nil, 1},
		"it doesn't say":                 {otherMAC, "no_device", map[string]string{"127.0.0.1": tvMAC}, 1},
		"it says none":                   {otherMAC, `={"device": {"wifiMac": "00:00:00:00:00:00"}}`, map[string]string{"127.0.0.1": tvMAC}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			fresh(t, living)
			searches := lan(t, "", tc.macs)
			tv := newFakeTV(t)
			tv.info = tc.info
			token(t, "12345678")
			tv.tokens["12345678"] = true
			s := connect(t, tv.at("127.0.0.1", tc.mac))
			for range 2 { // it's asked who it is once for a connection
				if err := s.Key(context.Background(), "home"); err != nil {
					t.Fatal(err)
				}
			}
			if *searches != 0 || tv.infos != tc.infos {
				t.Errorf("%d searches, asked who it is %d times", *searches, tv.infos)
			}
		})
	}
}

// An address given for one command is used as it is.
func TestAnAddressGivenIsntChecked(t *testing.T) {
	before := savedAt(emptied, otherMAC)
	fresh(t, before)
	t.Setenv("SAMSUNGTV_HOST", "127.0.0.1")
	searches := lan(t, "", map[string]string{"127.0.0.1": tvMAC})
	tv := newFakeTV(t)
	if err := connect(t, tv.at(emptied, otherMAC)).Key(context.Background(), "home"); err != nil {
		t.Error(err)
	}
	if *searches != 0 || tv.infos != 0 || conf(t) != before {
		t.Errorf("%d searches, asked who it is %d times, the config %q", *searches, tv.infos, conf(t))
	}
}

// With the search off, the saved address is all there is, and another TV there still gets nothing.
func TestNoSearchWhenOff(t *testing.T) {
	fresh(t, living)
	lan(t, "", map[string]string{"127.0.0.1": tvMAC})
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	tv := newFakeTV(t)
	if err := connect(t, tv.at("127.0.0.1", otherMAC)).Key(context.Background(), "home"); !errors.Is(err, follow.ErrAnother) || tv.opens != 0 {
		t.Errorf("%v, %d connections", err, tv.opens)
	}
}

// Another TV that's on doesn't mean that this one is.
func TestWakeWhereAnotherTVIsOn(t *testing.T) {
	fresh(t, living)
	searches := lan(t, "", map[string]string{"127.0.0.1": tvMAC})
	tv := newFakeTV(t)
	if note, err := tv.at("127.0.0.1", otherMAC).Wake(context.Background()); note != wakeNote || err != nil {
		t.Errorf("%q, %v", note, err)
	}
	if note, err := tv.at("127.0.0.1", tvMAC).Wake(context.Background()); note != "already on" || err != nil {
		t.Errorf("its own: %q, %v", note, err)
	}
	if *searches != 0 {
		t.Errorf("%d searches", *searches)
	}
}

// A search is over as soon as the command is.
func TestStoppedWhileLooking(t *testing.T) {
	fresh(t, savedAt(emptied, tvMAC))
	lan(t, "", nil)
	ctx, stop := context.WithCancel(context.Background())
	again = func(context.Context, func(context.Context, string) bool) string { stop(); return "127.0.0.1" }
	tv := newFakeTV(t)
	if h, err := tv.at(emptied, tvMAC).Host(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("%q, %v", h, err)
	}
	if conf(t) != savedAt(emptied, tvMAC) {
		t.Errorf("the config is %q", conf(t))
	}
}

// token saves text as the pairing token of living.
func token(t *testing.T, text string) {
	t.Helper()
	if err := config.WritePrivate(pair.Path("samsung", "living", "token"), []byte(text)); err != nil {
		t.Fatal(err)
	}
}

func logged(t *testing.T) string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(config.StateDir(), "beam.log"))
	return string(b)
}

// Off says of another TV in standby that it's another, not that this one is off, and turns the TV off where
// it is now.
func TestOffIsForThisTV(t *testing.T) {
	fresh(t, savedAt("127.0.0.1", otherMAC))
	lan(t, "", map[string]string{"127.0.0.1": tvMAC})
	tv := newFakeTV(t)
	tv.set(func() { tv.power = "standby" })
	if note, err := tv.at("127.0.0.1", otherMAC).TurnOff(context.Background()); !errors.Is(err, follow.ErrAnother) {
		t.Errorf("another: %q, %v", note, err)
	}

	fresh(t, savedAt(emptied, tvMAC))
	lan(t, "127.0.0.1", map[string]string{"127.0.0.1": tvMAC})
	tv = newFakeTV(t)
	if note, err := tv.at(emptied, tvMAC).TurnOff(context.Background()); note == "already off" || errors.Is(err, follow.ErrAnother) {
		t.Errorf("moved: %q, %v", note, err)
	}
	if conf(t) != savedAt("127.0.0.1", tvMAC) {
		t.Errorf("the config is %q", conf(t))
	}
}

// A TV on a cable is known by the cable's MAC address, which its device info doesn't have: status keeps it,
// and tvs shows the TV.
func TestATVOnACable(t *testing.T) {
	const cable = "02:00:00:00:00:32"
	fresh(t, savedAt("127.0.0.1", cable))
	lan(t, "", map[string]string{"127.0.0.1": cable})
	d := newFakeTV(t).at("127.0.0.1", cable)
	if _, err := connect(t, d).Status(context.Background()); err != nil {
		t.Error(err)
	}
	if conf(t) != savedAt("127.0.0.1", cable) {
		t.Errorf("the config is %q", conf(t))
	}
	if !d.Inventory(context.Background(), device.Config{Host: "127.0.0.1", Fields: map[string]string{"mac": cable}}).Reachable {
		t.Error("tvs takes it for another TV")
	}
}

// A command that was stopped while it asked who's there has learnt nothing: the next asks again.
func TestStoppedWhileAskingWhoItIs(t *testing.T) {
	fresh(t, savedAt("127.0.0.1", otherMAC))
	lan(t, "", nil)
	ctx, stop := context.WithCancel(context.Background())
	macOf = func(string) string { stop(); return tvMAC }
	d := newFakeTV(t).at("127.0.0.1", otherMAC)
	d.Host(ctx)
	if _, err := d.Host(context.Background()); !errors.Is(err, follow.ErrAnother) {
		t.Errorf("another TV is there: %v", err)
	}
}

// SAMSUNGTV_HOST is the address, also when it's the one saved and the TV has been found elsewhere.
func TestTheSavedAddressGiven(t *testing.T) {
	fresh(t, savedAt(emptied, tvMAC))
	lan(t, "127.0.0.1", map[string]string{"127.0.0.1": tvMAC})
	d := newFakeTV(t).at(emptied, tvMAC)
	if h, err := d.Host(context.Background()); h != "127.0.0.1" || err != nil {
		t.Fatalf("%q, %v", h, err)
	}
	t.Setenv("SAMSUNGTV_HOST", emptied)
	if h, err := d.Host(context.Background()); h != emptied || err != nil {
		t.Errorf("%q, %v", h, err)
	}
}

// Pairing is with whichever TV is at the address: it's how another one takes the saved one's place. And
// it stays at that address, though the saved TV was found elsewhere before.
func TestPairingWithAnotherTV(t *testing.T) {
	fresh(t, savedAt("127.0.0.1", otherMAC))
	lan(t, "", map[string]string{"127.0.0.1": tvMAC})
	tv := newFakeTV(t)
	d := tv.at("127.0.0.1", otherMAC)
	d.at = &spot{moved: "127.0.0.9", asked: time.Now()}
	if _, err := d.PairAt(context.Background(), "127.0.0.1", io.Discard); err != nil {
		t.Error(err)
	}
	if _, _, _, prompts, _ := tv.state(); prompts != 1 {
		t.Errorf("prompts %d", prompts)
	}
}
