package samsung

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

// silentTV is one that has forgotten the token: it asks on its screen, and says nothing meanwhile. now is the
// time for the driver, from here on the test's.
func silentTV(t *testing.T) (tv *fakeTV, now *time.Time) {
	t.Helper()
	fresh(t, living)
	tv = newFakeTV(t)
	token(t, "12345678")
	tv.silent = true
	wasWait, wasClock := connectWait, clock
	at := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	connectWait, clock = 20*time.Millisecond, func() time.Time { return at }
	t.Cleanup(func() { connectWait, clock = wasWait, wasClock })
	return tv, &at
}

// look is rimokon apps --json, as an app runs it: whether the TV gave its list.
func look(t *testing.T, tv *fakeTV) bool {
	t.Helper()
	s := connect(t, tv.driver())
	defer s.Close()
	_, err := s.Apps(pair.OverAgain(context.Background()))
	return err == nil
}

// An app asks for the TV's apps once a minute. A TV that says nothing has its prompt on screen each time.
func TestASilentTVIsAskedAFewTimesAnHour(t *testing.T) {
	tv, now := silentTV(t)
	var at []int
	for minute := range 60 {
		before := asks(tv)
		look(t, tv)
		if asks(tv) != before {
			at = append(at, minute)
		}
		*now = now.Add(time.Minute)
	}
	if n := asks(tv); n != 7 {
		t.Errorf("asked %d times in an hour, at minutes %v", n, at)
	}
}

// Only what an app runs by itself waits: a person's command doesn't, nor a key from the phone's page, nor a
// schedule. None of them makes the wait longer.
func TestASilentTVHoldsNobodyBack(t *testing.T) {
	tv, _ := silentTV(t)
	look(t, tv)
	page := pair.ByItself(context.Background())
	for name, do := range map[string]func(s *session){
		"a person's key":              func(s *session) { s.Key(context.Background(), "up") },
		"a person's list of the apps": func(s *session) { s.Apps(context.Background()) },
		"a key from the phone's page": func(s *session) { s.Key(page, "up") },
		"a schedule's list of apps":   func(s *session) { s.Apps(page) },
	} {
		before := asks(tv)
		s := connect(t, tv.driver())
		do(s)
		s.Close()
		if n := asks(tv) - before; n != 1 {
			t.Errorf("%s: asked %d times", name, n)
		}
	}
	before := asks(tv)
	look(t, tv)
	if n := asks(tv) - before; n != 0 {
		t.Errorf("a look after them: asked %d times", n)
	}
}

// A TV that was only slow, or starting, gives its list a minute later.
func TestASlowTVIsAskedAgainInAMinute(t *testing.T) {
	tv, now := silentTV(t)
	look(t, tv)
	tv.set(func() { tv.silent, tv.tokens["12345678"] = false, true })
	*now = now.Add(time.Minute)
	if !look(t, tv) {
		t.Error("no list a minute later")
	}
	tv.set(func() { tv.silent, tv.tokens = true, map[string]bool{} })
	look(t, tv) // silent anew: that's a first time again
	*now = now.Add(time.Minute)
	before := asks(tv)
	look(t, tv)
	if n := asks(tv) - before; n != 1 {
		t.Errorf("a minute after it was silent anew: asked %d times", n)
	}
}

func TestWhatEndsTheWaitForASilentTV(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name string
		do   func(t *testing.T, tv *fakeTV, now *time.Time)
		ends bool
	}{
		{"nothing", func(*testing.T, *fakeTV, *time.Time) {}, false},
		{"status, with the TV on", func(t *testing.T, tv *fakeTV, _ *time.Time) { connect(t, tv.driver()).Status(ctx) }, false},
		{"status, with the TV in standby", func(t *testing.T, tv *fakeTV, _ *time.Time) {
			tv.set(func() { tv.power = "standby" })
			connect(t, tv.driver()).Status(ctx)
			tv.set(func() { tv.power = "on" })
		}, true},
		{"status, with the TV off", func(t *testing.T, tv *fakeTV, _ *time.Time) {
			tv.set(func() { tv.info = "text" }) // no device info
			connect(t, tv.driver()).Status(ctx)
			tv.set(func() { tv.info = "" })
		}, true},
		{"the TV lets a person's command in", func(t *testing.T, tv *fakeTV, _ *time.Time) {
			tv.set(func() { tv.silent = false })
			connect(t, tv.driver()).Key(ctx, "up")
			tv.set(func() { tv.silent, tv.tokens = true, map[string]bool{} })
		}, true},
		{"the TV answers something else", func(t *testing.T, tv *fakeTV, _ *time.Time) {
			tv.set(func() { tv.silent, tv.deny = false, "ms.error" })
			connect(t, tv.driver()).Key(ctx, "up")
			tv.set(func() { tv.silent, tv.deny = true, "" })
		}, true},
		{"another key", func(t *testing.T, _ *fakeTV, _ *time.Time) { token(t, "87654321") }, true},
		{"the clock was set back", func(_ *testing.T, _ *fakeTV, now *time.Time) { *now = now.Add(-time.Hour) }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			tv, now := silentTV(t)
			look(t, tv)
			look(t, tv)
			if n := asks(tv); n != 1 {
				t.Fatalf("two looks: asked %d times", n)
			}
			c.do(t, tv, now)
			before := asks(tv)
			look(t, tv)
			if n := asks(tv) - before; (n == 1) != c.ends {
				t.Errorf("then: asked %d times", n)
			}
		})
	}
}

// What a TV that's off or starting may do isn't silence, nor is a silence that a stop cut short.
func TestWhatIsntSilence(t *testing.T) {
	for name, first := range map[string]func(t *testing.T, tv *fakeTV){
		"no device info": func(t *testing.T, tv *fakeTV) {
			tv.set(func() { tv.info = "text" })
			look(t, tv)
			tv.set(func() { tv.info = "" })
		},
		"standby": func(t *testing.T, tv *fakeTV) {
			tv.set(func() { tv.power = "standby" })
			look(t, tv)
			tv.set(func() { tv.power = "on" })
		},
		"the port is shut": func(t *testing.T, tv *fakeTV) {
			d := tv.driver()
			d.tlsPort = "1"
			connect(t, d).Apps(pair.OverAgain(context.Background()))
		},
		"stopped before it could answer": func(t *testing.T, tv *fakeTV) {
			connectWait = time.Minute
			ctx, cancel := context.WithTimeout(pair.OverAgain(context.Background()), 200*time.Millisecond)
			defer cancel()
			connect(t, tv.driver()).Apps(ctx)
			connectWait = 20 * time.Millisecond
		},
	} {
		t.Run(name, func(t *testing.T) {
			tv, _ := silentTV(t)
			first(t, tv)
			before := asks(tv)
			look(t, tv)
			if n := asks(tv) - before; n != 1 {
				t.Errorf("the look after it: asked %d times", n)
			}
		})
	}
}

// A TV that let this computer in without a token still counts as paired, silent or not, and nothing of a
// silence is said by status.
func TestASilentTVIsntCalledUnpaired(t *testing.T) {
	tv, _ := silentTV(t)
	look(t, tv)
	if st, _ := connect(t, tv.driver()).Status(context.Background()); st.NotPaired {
		t.Error("status calls it not paired")
	}
	d := tv.driver()
	os.Remove(d.mainToken())
	pair.LetIn(d.mainToken(), config.NormMAC(tvMAC), "127.0.0.1")
	was := pairWait
	pairWait = connectWait
	defer func() { pairWait = was }()
	look(t, tv)
	if in, _ := pair.WithoutKey(d.mainToken(), config.NormMAC(tvMAC), "127.0.0.1"); !in {
		t.Error("it isn't known any more that the TV let us in")
	}
	if files, _ := filepath.Glob(filepath.Join(config.KeysDir(), "*")); len(files) != 2 {
		t.Errorf("the keys folder has %q", files)
	}
}
