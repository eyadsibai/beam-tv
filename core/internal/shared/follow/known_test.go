package follow

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

const (
	was, is          = "192.0.2.12", "192.0.2.15"
	itsMAC, its      = "02:00:00:00:00:01", "its-id"
	otherMAC, others = "02:00:00:00:00:02", "another-id"
)

// at is what's at an address: nothing answers at one that isn't there.
type at struct{ mac, id string }

// lan is a network of devices, for a Known called den that was saved at was.
type lan struct {
	devices  map[string]at
	asked    []string // who was asked its id
	looked   int
	readOnly bool
	saved    []string // the addresses saved
}

func (l *lan) known(t *testing.T, name string) *Known {
	t.Helper()
	oldKnock, oldMAC := knock, macOf
	t.Cleanup(func() { knock, macOf = oldKnock, oldMAC })
	knock = func(host, port string, _ time.Duration) bool {
		if port != "8009" {
			t.Errorf("knocked at port %s", port)
		}
		_, there := l.devices[host]
		return there
	}
	macOf = func(host string) string { return l.devices[host].mac }
	return &Known{Kind: "chromecast", Name: name, Host: was, Port: 8009, Another: ErrAnother,
		ID: func(_ context.Context, host string) (string, bool) {
			l.asked = append(l.asked, host)
			d := l.devices[host]
			return d.id, d.id != "silent"
		},
		Again: func(ctx context.Context, itsThat func(context.Context, string) bool) string {
			l.looked++
			for _, host := range []string{"192.0.2.13", "192.0.2.14", is} {
				if _, there := l.devices[host]; there && itsThat(ctx, host) {
					return host
				}
			}
			return ""
		},
		Save: func(from, to string) bool {
			l.saved = append(l.saved, from+">"+to)
			return !l.readOnly
		}}
}

func sandbox(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_NO_DISCOVERY", "0")
}

func TestKnown(t *testing.T) {
	for name, tc := range map[string]struct {
		now    map[string]at
		off    bool
		status bool
		host   string
		err    error
		looked int
	}{
		"there":                                 {now: map[string]at{was: {itsMAC, its}}, host: was},
		"there, by another network card":        {now: map[string]at{was: {otherMAC, its}}, host: was},
		"there, and its MAC address isn't seen": {now: map[string]at{was: {"", others}}, host: was},
		"there, and it doesn't say its id":      {now: map[string]at{was: {otherMAC, "silent"}}, host: was},
		"there, and it has no id":               {now: map[string]at{was: {otherMAC, ""}}, host: was},
		"moved":                                 {now: map[string]at{is: {itsMAC, its}}, host: is, looked: 1},
		"moved, another there":                  {now: map[string]at{was: {otherMAC, others}, is: {itsMAC, its}}, host: is, looked: 1},
		"off":                                   {host: was, looked: 1},
		"off, another there":                    {now: map[string]at{was: {otherMAC, others}}, err: ErrAnother, looked: 1},
		"another says its id":                   {now: map[string]at{is: {otherMAC, its}}, host: was, looked: 1},
		"another says its id, not seen":         {now: map[string]at{is: {"", its}}, host: was, looked: 1},
		"another behind the same repeater":      {now: map[string]at{is: {itsMAC, others}}, host: was, looked: 1},
		"found among others": {now: map[string]at{"192.0.2.13": {otherMAC, others}, "192.0.2.14": {otherMAC, its}, is: {itsMAC, its}},
			host: is, looked: 1},
		"moved, for status":                {now: map[string]at{is: {itsMAC, its}}, status: true, host: was},
		"moved, another there, for status": {now: map[string]at{was: {otherMAC, others}, is: {itsMAC, its}}, status: true, err: ErrAnother},
		"moved, the search off":            {now: map[string]at{is: {itsMAC, its}}, off: true, host: was},
	} {
		t.Run(name, func(t *testing.T) {
			sandbox(t)
			l := &lan{devices: map[string]at{was: {itsMAC, its}}}
			if h, err := l.known(t, "den").Where(context.Background(), true); h != was || err != nil {
				t.Fatalf("the first time: %q, %v", h, err)
			}
			if l.devices = tc.now; tc.off {
				t.Setenv("BEAM_NO_DISCOVERY", "1")
			}
			k := l.known(t, "den")
			h, err := k.Where(context.Background(), !tc.status)
			if !errors.Is(err, tc.err) || err == nil && h != tc.host || l.looked != tc.looked {
				t.Errorf("%q, %v, looked %d times", h, err, l.looked)
			}
			if moved := h == is; moved != slices.Equal(l.saved, []string{was + ">" + is}) || moved != k.Moved() {
				t.Errorf("saved %q, moved %v", l.saved, k.Moved())
			}
			if h == is { // the settings have it now
				next := l.known(t, "den")
				next.Host = is
				l.devices[is] = at{otherMAC, others}
				if _, err := next.Where(context.Background(), false); !errors.Is(err, ErrAnother) {
					t.Errorf("another at the new address: %v", err)
				}
			}
		})
	}
}

// A device is learnt from the address it's saved at, once, and only when both what tells it apart
// are known. One saved by hand at another address afterwards is learnt anew, not looked for.
func TestKnownLearns(t *testing.T) {
	for name, tc := range map[string]struct {
		device at
		status bool
		asked  int // in two commands
		learnt bool
	}{
		"both known":        {device: at{itsMAC, its}, asked: 1, learnt: true},
		"no MAC address":    {device: at{"", its}},
		"it doesn't answer": {device: at{itsMAC, "silent"}, asked: 2},
		"it has no id":      {device: at{itsMAC, ""}, asked: 1},
		"for status":        {device: at{itsMAC, its}, status: true},
	} {
		t.Run(name, func(t *testing.T) {
			sandbox(t)
			l := &lan{devices: map[string]at{was: tc.device}}
			for range 2 {
				if h, err := l.known(t, "den").Where(context.Background(), !tc.status); h != was || err != nil {
					t.Errorf("%q, %v", h, err)
				}
			}
			if len(l.asked) != tc.asked {
				t.Errorf("asked %q", l.asked)
			}
			if got := MACOf("chromecast", "den", was); (got == itsMAC) != tc.learnt {
				t.Errorf("it's known by %q", got)
			}
			l.devices = map[string]at{is: tc.device}
			h, _ := l.known(t, "den").Where(context.Background(), true)
			if (h == is) != tc.learnt {
				t.Errorf("after it moved: %q", h)
			}
		})
	}
	t.Run("saved at another address", func(t *testing.T) {
		sandbox(t)
		l := &lan{devices: map[string]at{was: {itsMAC, its}, is: {otherMAC, others}}}
		l.known(t, "den").Where(context.Background(), true)
		k := l.known(t, "den")
		k.Host = is
		if h, err := k.Where(context.Background(), true); h != is || err != nil || l.looked != 0 {
			t.Errorf("%q, %v, looked %d times", h, err, l.looked)
		}
		if MACOf("chromecast", "den", is) != otherMAC || MACOf("chromecast", "den", was) != "" {
			t.Error("it wasn't learnt anew")
		}
	})
	t.Run("nothing there", func(t *testing.T) {
		sandbox(t)
		l := &lan{}
		if h, err := l.known(t, "den").Where(context.Background(), true); h != was || err != nil || l.looked+len(l.asked) != 0 {
			t.Errorf("%q, %v, asked %q, looked %d times", h, err, l.asked, l.looked)
		}
	})
}

// An address given instead of a name, one that's a name of its own, and one on this computer are used as
// they are.
func TestKnownLeavesOthersAlone(t *testing.T) {
	for _, tc := range []struct{ name, host string }{{"", was}, {"den", "den.local"}, {"den", "127.0.0.1"}, {"den", "::1"}, {"../den", was}} {
		sandbox(t)
		l := &lan{devices: map[string]at{tc.host: {itsMAC, its}}}
		k := l.known(t, tc.name)
		k.Host = tc.host
		if h, err := k.Where(context.Background(), true); h != tc.host || err != nil || len(l.asked) != 0 {
			t.Errorf("%+v: %q, %v, asked %q", tc, h, err, l.asked)
		}
		k.Learn(context.Background())
		if len(l.asked) != 0 {
			t.Errorf("%+v: asked at setup", tc)
		}
	}
}

// With a read-only config the device is found each time, and what's saved of it stays with the address
// the config has.
func TestKnownReadOnly(t *testing.T) {
	sandbox(t)
	l := &lan{devices: map[string]at{was: {itsMAC, its}}, readOnly: true}
	l.known(t, "den").Where(context.Background(), true)
	l.devices = map[string]at{was: {otherMAC, others}, is: {itsMAC, its}}
	for n := range 2 {
		if h, err := l.known(t, "den").Where(context.Background(), true); h != is || err != nil || l.looked != n+1 {
			t.Errorf("%q, %v, looked %d times", h, err, l.looked)
		}
	}
	if MACOf("chromecast", "den", was) != itsMAC {
		t.Error("the device was forgotten")
	}
}

// A program that stays open asks who's there again after a while, and looks again after a longer one.
func TestKnownInALongRun(t *testing.T) {
	sandbox(t)
	oldTrusted, oldEvery := trusted, searchEvery
	t.Cleanup(func() { trusted, searchEvery = oldTrusted, oldEvery })
	ctx := context.Background()
	l := &lan{devices: map[string]at{was: {itsMAC, its}}}
	l.known(t, "den").Where(ctx, true)
	k := l.known(t, "den")
	k.Where(ctx, true)
	l.devices = map[string]at{was: {otherMAC, others}}
	if h, err := k.Where(ctx, true); h != was || err != nil {
		t.Errorf("at once after it answered: %q, %v", h, err)
	}
	trusted = 0
	for range 3 {
		if _, err := k.Where(ctx, true); !errors.Is(err, ErrAnother) || l.looked != 1 {
			t.Errorf("%v, looked %d times", err, l.looked)
		}
	}
	searchEvery = 0
	l.devices[is] = at{itsMAC, its}
	if h, err := k.Where(ctx, true); h != is || err != nil {
		t.Errorf("%q, %v", h, err)
	}
	if h, err := k.Where(ctx, true); h != is || err != nil || len(l.saved) != 1 {
		t.Errorf("then: %q, %v, saved %q", h, err, l.saved)
	}
	delete(l.devices, is)
	l.devices["192.0.2.13"] = at{itsMAC, its}
	if h, err := k.Where(ctx, true); h != "192.0.2.13" || err != nil || !slices.Equal(l.saved, []string{was + ">" + is, is + ">192.0.2.13"}) {
		t.Errorf("moved again: %q, %v, saved %q", h, err, l.saved)
	}
}

func TestKnownStopped(t *testing.T) {
	sandbox(t)
	l := &lan{devices: map[string]at{was: {itsMAC, its}}}
	l.known(t, "den").Where(context.Background(), true)
	l.devices = map[string]at{is: {itsMAC, its}}
	ctx, stop := context.WithCancel(context.Background())
	k := l.known(t, "den")
	look := k.Again
	k.Again = func(ctx context.Context, itsThat func(context.Context, string) bool) string {
		defer stop()
		return look(ctx, itsThat)
	}
	if _, err := k.Where(ctx, true); !errors.Is(err, context.Canceled) || len(l.saved) != 0 {
		t.Errorf("%v, saved %q", err, l.saved)
	}
}

// Setup takes what's there now for the device, whatever was known, and Is tells it at another address.
func TestKnownSetup(t *testing.T) {
	sandbox(t)
	ctx := context.Background()
	l := &lan{devices: map[string]at{was: {itsMAC, its}, is: {otherMAC, its}, "192.0.2.13": {itsMAC, others}, "192.0.2.14": {"", ""}}}
	k := l.known(t, "den")
	check := func(want map[string][2]bool) {
		t.Helper()
		for host, w := range want {
			if same, told := k.Is(ctx, host); same != w[0] || told != w[1] {
				t.Errorf("%s: the same %v, told %v", host, same, told)
			}
		}
	}
	check(map[string][2]bool{was: {}, is: {}})
	k.Learn(ctx)
	check(map[string][2]bool{was: {true, true}, is: {true, true}, "192.0.2.13": {false, true}, "192.0.2.14": {}})
	l.devices[was] = at{otherMAC, others}
	k.Learn(ctx)
	check(map[string][2]bool{"192.0.2.13": {true, true}, is: {false, true}})
	if MACOf("chromecast", "den", was) != otherMAC {
		t.Error("the one before it is still known")
	}
	l.devices[was] = at{"", others} // one that can't be told apart takes the place of one that could
	k.Learn(ctx)
	if MACOf("chromecast", "den", was) != "" {
		t.Error("the one before it is still known")
	}
	if h, err := l.known(t, "den").Where(ctx, true); h != was || err != nil {
		t.Errorf("%q, %v", h, err)
	}
}

// What's saved is for this user alone, and a TV and a speaker of one name don't share it. What isn't
// what was saved counts for nothing.
func TestKnownFiles(t *testing.T) {
	sandbox(t)
	ctx := context.Background()
	l := &lan{devices: map[string]at{was: {itsMAC, its}}}
	l.known(t, "den").Where(ctx, true)
	files, _ := filepath.Glob(filepath.Join(config.StateDir(), "known", "*"))
	if len(files) != 1 {
		t.Fatalf("%q", files)
	}
	if st, err := os.Stat(files[0]); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", st.Mode(), err)
	}
	speaker := l.known(t, "den")
	speaker.Kind = "sonos"
	if _, told := speaker.Is(ctx, was); told || MACOf("sonos", "den", was) != "" {
		t.Error("the TV's was taken for the speaker's")
	}
	for _, bad := range []string{"", "{", "[]", `{"host":"192.0.2.12","mac":"nonsense","id":"its-id"}`, `{"host":"192.0.2.12","id":"its-id"}`} {
		if err := os.WriteFile(files[0], []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := MACOf("chromecast", "den", was); got != "" {
			t.Errorf("%q: %q", bad, got)
		}
		l.asked = nil
		if l.known(t, "den").Where(ctx, true); len(l.asked) != 1 || MACOf("chromecast", "den", was) != itsMAC {
			t.Errorf("%q: not learnt anew, asked %q", bad, l.asked)
		}
	}
}

func TestAnother(t *testing.T) {
	err := AnotherOf("speaker")
	if !errors.Is(err, ErrAnother) || !errors.Is(err, device.ErrRefused) ||
		err.Error() != "another device answers at the speaker's address. Run rimokon setup to confirm the speaker" {
		t.Errorf("%v", err)
	}
	if errors.Is(errors.New("no"), ErrAnother) || AnotherOf("TV").Error() != ErrAnother.Error() {
		t.Error("the TV's own words changed")
	}
}

// Stopped while the device says who it is: that proves nothing, so the next command asks again.
func TestKnownStoppedWhileAsking(t *testing.T) {
	sandbox(t)
	l := &lan{devices: map[string]at{was: {itsMAC, its}}}
	l.known(t, "den").Where(context.Background(), true)
	l.devices = map[string]at{was: {"02:00:00:00:00:99", its + "-another"}}
	ctx, stop := context.WithCancel(context.Background())
	k := l.known(t, "den")
	asks := k.ID
	k.ID = func(ctx context.Context, host string) (string, bool) {
		if ctx.Err() == nil {
			stop()
			return "", false
		}
		return asks(ctx, host)
	}
	k.Where(ctx, false)
	k.ID = asks
	if _, err := k.Where(context.Background(), false); !errors.Is(err, ErrAnother) {
		t.Errorf("%v", err)
	}
}
