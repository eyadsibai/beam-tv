package cli

import (
	"bytes"
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

// A TV that takes the connection and then says nothing: the wireless screen waits for it only
// as long as it meant to, not the LG driver's 14 seconds.
func TestTheScreenStopsWaitingForAnLGTV(t *testing.T) {
	const host = "127.250.250.77"
	sandbox(t, "BEAM_TV_living=\"lg "+host+"\"\n")
	l, err := net.Listen("tcp", net.JoinHostPort(host, "3001"))
	if err != nil {
		t.Skip(err) // (macOS has one loopback address)
	}
	defer l.Close()
	tv := lgScreen{drivenTV{cfg: device.Config{Kind: "lg", Name: "living", Host: host}}}
	for name, ask := range map[string]func(ctx context.Context){
		"on":         func(ctx context.Context) { tv.On(ctx) },
		"foreground": func(ctx context.Context) { tv.Foreground(ctx) },
		"close":      func(ctx context.Context) { tv.Close(ctx) },
		"launch":     func(ctx context.Context) { tv.Launch(ctx, "netflix") },
	} {
		ctx, stop := context.WithTimeout(context.Background(), 200*time.Millisecond)
		began := time.Now()
		if ask(ctx); ctx.Err() == nil || time.Since(began) > 3*time.Second {
			t.Errorf("%s: %v, after %v", name, ctx.Err(), time.Since(began))
		}
		stop()
	}
}

// debugged is an Android TV's driver as beam screen uses it, with network debugging set up.
type debugged struct {
	device.Driver
	open  func(ctx context.Context) (noAdb, err error)
	close error
}

func (debugged) Connect(context.Context, device.PairMode) (device.Session, error) {
	return nil, device.Errorf(device.ErrCantDo, "no TV set up yet")
}

func (debugged) UsesADB() bool { return true }
func (d debugged) CloseApp(context.Context, []string) (string, error) {
	return "", d.close
}
func (d debugged) OpenMoonlight(ctx context.Context, _ ...string) (into bool, noAdb, err error) {
	noAdb, err = d.open(ctx)
	return false, noAdb, err
}

// What's said of an Android TV on which Moonlight doesn't open: the hint to install it is only
// for a TV that answered and knows this computer, and why network debugging doesn't work is
// told once, though a switch meets it twice.
func TestWhatTheScreenSaysOfAnAndroidTV(t *testing.T) {
	var drv debugged
	device.Register("pretend-androidtv", func(device.Config) device.Driver { return drv })
	open := func(ctx context.Context, err error) []string {
		drv = debugged{open: func(ctx context.Context) (error, error) {
			if err == nil {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return nil, err
		}}
		_, _, lines := androidScreen{drivenTV{cfg: device.Config{Kind: "pretend-androidtv"}}, new(atomic.Bool), new(bytes.Buffer)}.Open(ctx, "X", 1)
		return lines
	}
	for _, c := range []struct {
		err  error
		says string
		hint bool
	}{
		{device.Errorf(device.ErrNotPaired, "not paired yet"), "not paired yet", false},
		{device.Errorf(device.ErrUnreachable, "can't reach it"), "can't reach it", false},
		{device.Errorf(device.ErrCantDo, "Moonlight isn't installed"), "Moonlight isn't installed", true},
	} {
		lines := open(context.Background(), c.err)
		if len(lines) == 0 || !strings.HasSuffix(lines[0], c.says) || strings.Contains(strings.Join(lines, " "), "Install Moonlight") != c.hint {
			t.Errorf("%v: %q", c.err, lines)
		}
	}
	short, stop := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer stop()
	if lines := open(short, nil); !slices.Equal(lines, []string{"the TV didn't answer in time"}) {
		t.Errorf("not open in time: %q", lines)
	}

	no := errors.New("unauthorized")
	drv = debugged{close: no, open: func(context.Context) (error, error) { return no, nil }}
	var said bytes.Buffer
	tv := androidScreen{drivenTV{cfg: device.Config{Kind: "pretend-androidtv"}}, new(atomic.Bool), &said}
	tv.Close(context.Background())
	tv.Open(context.Background(), "X", 1)
	if said.String() != "tv-screen: couldn't reach Moonlight over the TV's network debugging: unauthorized\n" {
		t.Errorf("it said %q", said.String())
	}
}

// What a TV that can't be asked didn't do is no refusal: the next off tries again.
func TestATVThatCantBeAskedDoesntRefuse(t *testing.T) {
	device.Register("pretend-unasked", func(device.Config) device.Driver { return debugged{} })
	tv := drivenTV{cfg: device.Config{Kind: "pretend-unasked"}}
	if err := (lgScreen{tv}).Launch(context.Background(), "netflix"); !errors.Is(err, device.ErrNoAnswer) || errors.Is(err, device.ErrCantDo) {
		t.Errorf("no connection: %v", err)
	}
	short, stop := context.WithTimeout(context.Background(), time.Millisecond)
	defer stop()
	release := make(chan struct{})
	defer close(release)
	if err := tv.done(short, func(*command) error { <-release; return nil }); !errors.Is(err, device.ErrNoAnswer) {
		t.Errorf("let be: %v", err)
	}
}

func TestTheHomeScreen(t *testing.T) {
	for app, home := range map[string]bool{"com.webos.app.home": true, "netflix": false, "": false} {
		if (lgScreen{}).AtHome(app) != home {
			t.Errorf("LG: %q", app)
		}
	}
	for app, home := range map[string]bool{"com.google.android.tvlauncher": true, "com.google.android.apps.tv.launcherx": true,
		"com.netflix.ninja": false, "": false} {
		if (androidScreen{}).AtHome(app) != home {
			t.Errorf("Android TV: %q", app)
		}
	}
}
