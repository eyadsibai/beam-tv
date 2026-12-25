package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

// counted is a TV that counts how often it's connected to. With an app it answers, and says that
// it's the one in front.
type counted struct {
	invented
	asked *atomic.Int32
	app   string
}

type inFront struct {
	device.Session
	app string
}

func (s inFront) Foreground(context.Context) (device.App, error) { return device.App{ID: s.app}, nil }
func (inFront) Close() error                                     { return nil }

func (d counted) Connect(ctx context.Context, mode device.PairMode) (device.Session, error) {
	d.asked.Add(1)
	if d.app == "" {
		return d.invented.Connect(ctx, mode)
	}
	return inFront{app: d.app}, nil
}

func (d counted) Inventory(context.Context, device.Config) device.Inventory {
	d.asked.Add(1)
	return device.Inventory{Reachable: true}
}

// countedKind registers a kind of TV that says this of itself, and counts how often it's asked.
func countedKind(about device.Kind, app string) (kind string, asked *atomic.Int32) {
	kind, asked = fmt.Sprintf("counted-%d", screenDriverNumber.Add(1)), new(atomic.Int32)
	about.New = func(c device.Config) device.Driver { return counted{invented{c}, asked, app} }
	device.Register(kind, about)
	return kind, asked
}

// Once it's paired, setup connects only to a TV that it controls over the network: there's no
// MAC address to learn from another.
func TestSetupAsksOnlyATVItControlsOverTheNetwork(t *testing.T) {
	for _, c := range []struct {
		remote, noNetwork, asked bool
	}{{false, false, false}, {true, true, false}, {true, false, true}} {
		kind, asked := countedKind(device.Kind{Remote: c.remote, NoNetwork: c.noNetwork}, "")
		setupBox(t, "default = 'box'\n[tv.box]\nkind = '"+kind+"'\nhost = '127.0.0.9'\n")
		b := &beam{stdout: io.Discard, stderr: io.Discard}
		if err := b.oncePaired(t.Context(), discover.Device{IP: "127.0.0.9", Kind: kind, Name: "Den"}, "box"); err != nil {
			t.Fatal(err)
		}
		if got := asked.Load() > 0; got != c.asked {
			t.Errorf("Remote %v, NoNetwork %v: asked %v, want %v", c.remote, c.noNetwork, got, c.asked)
		}
	}
}

// The inventory doesn't ask a TV that has no address, unless its kind needs none: whatever answered
// would be another.
func TestInventoryAsksNoTVWithoutAnAddress(t *testing.T) {
	setupBox(t, "")
	for _, noNetwork := range []bool{false, true} {
		kind, asked := countedKind(device.Kind{NoNetwork: noNetwork}, "")
		tv := config.NewDict()
		tv.Set("kind", kind)
		row := inventoryRow{ID: "box", Kind: kind}
		if row.askTV(t.Context(), tv); (asked.Load() > 0) != noNetwork || row.Reachable != noNetwork {
			t.Errorf("NoNetwork %v: asked %d times, reachable %v", noNetwork, asked.Load(), row.Reachable)
		}
	}
}

// Before a pattern or a message, only a TV that says which app is on is asked for it, and the
// apps that show a cast are its kind's.
func TestTheAppInFrontIsAskedOfAKindThatSaysIt(t *testing.T) {
	for _, says := range []bool{false, true} {
		about := device.Kind{SaysApp: says}
		if says {
			about.Players = []string{"player.one", "player.two"}
		}
		kind, asked := countedKind(about, "netflix")
		drv, err := device.Open(device.Config{Name: "box", Kind: kind, Host: "127.0.0.9"})
		if err != nil {
			t.Fatal(err)
		}
		got := (&command{beam: &beam{stdout: io.Discard, stderr: io.Discard}, drv: drv, kind: kind}).rememberScreen(t.Context())
		if (asked.Load() > 0) != says || (got.App == "netflix") != says || !slices.Equal(got.Players, about.Players) {
			t.Errorf("SaysApp %v: asked %d times, got %q, players %q", says, asked.Load(), got.App, got.Players)
		}
	}
}

// A message goes to an LG as one whose player speaks of the video before for a while, and to no
// other kind; and never to a TV that can't take a video, as one over HDMI-CEC or a Roku.
func TestHowEachKindTakesAMessage(t *testing.T) {
	for _, kind := range recordedKinds {
		if kind == "unknown" || kind == "cec" || kind == "roku" {
			continue
		}
		setupBox(t, "")
		t.Setenv(config.CastAddressVariable, "127.0.0.8") // so no TV is looked for
		conf := device.Config{Name: "box", Kind: kind, Host: "127.0.0.9"}
		drv, err := device.Open(conf)
		if err != nil {
			t.Fatal(err)
		}
		c := &command{beam: &beam{stdout: io.Discard, stderr: io.Discard}, drv: drv, tv: "box", kind: kind}
		if to, err := c.messageTo(t.Context(), conf, false); err != nil || to.LG != (kind == "lg") {
			t.Errorf("%s: as an LG: %v, %v", kind, to.LG, err)
		}
	}
	for kind, says := range map[string]string{"cec": "an HDMI-CEC TV can't receive a message video", "roku": "Roku can't receive a message video"} {
		setupBox(t, "default = 'box'\n[tv.box]\nkind = '"+kind+"'\nhost = '127.0.0.9'\n")
		if code, _, errs, _ := runBeam(t, "message", "hello"); code != 1 || !strings.Contains(errs, says) {
			t.Errorf("%s: exit %d, %q", kind, code, errs)
		}
	}
}

// Whose pairing explain speaks of is its kind's name for people.
func TestExplainNamesTheKindToPair(t *testing.T) {
	setupBox(t, "default = 'box'\n[tv.box]\nkind = 'androidtv'\nhost = '127.0.0.9'\n")
	about := device.About("androidtv")
	says := func(want string) {
		t.Helper()
		if _, out, _, _ := runBeam(t, "explain", "--json", "vol", "20"); !strings.Contains(out, want) {
			t.Errorf("no %q in %s", want, out)
		}
	}
	says("no pairing key for box is saved on this computer")
	for _, key := range about.SharedKeys {
		if err := pair.Save(config.SecretFile(key), "a key"); err != nil {
			t.Fatal(err)
		}
	}
	says("the " + about.Name + "'s pairing must be verified at execution")
}

// A broadcast's plan says so of a TV whose kind nobody knows.
func TestPlanOfABroadcastWithAnUnknownKind(t *testing.T) {
	setupBox(t, "default = 'box'\n[tv.box]\nkind = 'lg'\nhost = '127.0.0.9'\n[tv.odd]\nkind = 'toaster'\nhost = '127.0.0.8'\n")
	if got := planned(t, "cast", "--plan", "--json", "--all", "http://127.0.0.1/a.mp4"); !strings.Contains(got, "a selected broadcast TV has an unknown kind") {
		t.Errorf("%s", got)
	}
}

func TestScheduleRefusesASpeakerOfAnUnknownKind(t *testing.T) {
	setupBox(t, "[speaker.shelf]\nkind = 'toaster'\nhost = '127.0.0.9'\n")
	s, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if a, err := bindScheduleAction(s, schedule.Selection{Type: "speaker", Name: "shelf"}, []string{"vol", "20"}); err == nil || err.Error() != "the scheduled device has an unsupported kind" {
		t.Errorf("%+v, %v", a, err)
	}
}

// stuck is a TV that's connected to until the test lets it go, whatever the context says.
type stuck struct {
	invented
	reached, release chan struct{}
}

func (d stuck) Connect(ctx context.Context, mode device.PairMode) (device.Session, error) {
	close(d.reached)
	<-d.release
	return d.invented.Connect(ctx, mode)
}

// A signal ends a command of a TV on the network at once, even one that's stuck; only HDMI-CEC's,
// whose adapter has to be let go, is waited for.
func TestASignalDoesntWaitForATVOnTheNetwork(t *testing.T) {
	setupBox(t, "")
	takeSignals(t)
	for kind, waits := range map[string]bool{"lg": false, "cec": true} {
		drv := stuck{invented{device.Config{Name: "box", Kind: kind, Host: "127.0.0.9"}}, make(chan struct{}), make(chan struct{})}
		c := &command{beam: &beam{stdout: io.Discard, stderr: io.Discard}, drv: drv, tv: "box", kind: kind}
		ended := make(chan int, 1)
		go func() { ended <- c.dispatch(context.Background(), opTVStatus, nil, nil, "status", false) }()
		<-drv.reached
		syscall.Kill(syscall.Getpid(), syscall.SIGHUP) // (takeSignals keeps it from ending the tests)
		within := 10 * time.Second
		if waits {
			within = 500 * time.Millisecond
		}
		code, done := 0, false
		select {
		case code = <-ended:
			done = true
		case <-time.After(within):
		}
		close(drv.release)
		if !done {
			code = <-ended
		}
		if done == waits || code != 129 {
			t.Errorf("%s: ended while the TV was stuck: %v, exit %d", kind, done, code)
		}
	}
}
