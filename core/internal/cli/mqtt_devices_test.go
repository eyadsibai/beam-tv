package cli

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/mqtt"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	simlg "github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func twoAddresses(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" || os.Getenv("RIMOKON_TEST_ONE_LOOPBACK") == "1" {
		t.Skip("needs a second loopback address")
	}
}

// silent takes connections at host's ports, and never answers. Each one it takes is told.
func silent(t *testing.T, host string, ports ...int) (taken chan struct{}) {
	t.Helper()
	taken = make(chan struct{}, 100)
	for _, port := range ports {
		l, err := net.Listen("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
		if err != nil {
			t.Skip("can't have the device's port:", err)
		}
		var mu sync.Mutex
		var open []net.Conn
		t.Cleanup(func() {
			l.Close()
			mu.Lock()
			defer mu.Unlock()
			for _, c := range open {
				c.Close()
			}
		})
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				mu.Lock()
				open = append(open, c)
				mu.Unlock()
				select {
				case taken <- struct{}{}:
				default:
				}
			}
		}()
	}
	return taken
}

func exported(t *testing.T, exports ...mqtt.Export) []mqtt.Target {
	t.Helper()
	targets, err := mqttTargets(mqtt.Profile{Export: exports})
	if err != nil {
		t.Fatal(err)
	}
	return targets
}

func pairLG(t *testing.T, name, host string) {
	t.Helper()
	was := os.Getenv("BEAM_TV")
	os.Setenv("BEAM_TV", name)
	defer os.Setenv("BEAM_TV", was)
	driver, err := device.Open(device.Config{Kind: "lg", Name: name, Host: host})
	if err != nil {
		t.Fatal(err)
	}
	session, err := driver.Connect(t.Context(), device.PairIfNeeded)
	if err != nil {
		t.Fatal(err)
	}
	session.Close()
}

// While one TV takes its time over a command, the others are read as before. A command used to
// give its TV's address to the whole program for as long as it ran.
func TestMQTTCommandLeavesOtherTVsAsTheyWere(t *testing.T) {
	twoAddresses(t)
	sandbox(t, "[tv.attic]\nkind='lg'\nhost='127.0.0.1'\n[tv.den]\nkind='lg'\nhost='127.0.0.2'\n")
	sim, err := simlg.Start(simlg.Options{Host: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	pairLG(t, "attic", "127.0.0.1")
	taken := silent(t, "127.0.0.2", 3000, 3001)
	if err := config.WritePrivate(pair.Path("lg", "den", "client-key"), []byte("silent-den-key")); err != nil {
		t.Fatal(err)
	}
	targets := exported(t, mqtt.Export{Kind: "tv", Name: "attic"}, mqtt.Export{Kind: "tv", Name: "den"})
	attic, den := targets[0].Device, targets[1].Device
	was := attic.Revision()
	if got := attic.Observe(t.Context())["power"]; got != "ON" {
		t.Fatal("attic isn't on to begin with:", got)
	}
	ctx, stop := context.WithTimeout(t.Context(), 6*time.Second)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- den.Set(ctx, "mute", "ON") }()
	select {
	case <-taken:
	case err := <-done:
		t.Fatal("never asked the TV:", err)
	}
	revision, power := attic.Revision(), attic.Observe(ctx)["power"]
	select {
	case <-done:
		t.Fatal("the command was over already")
	default:
	}
	stop()
	<-done
	if revision != was {
		t.Error("another TV's command took the approval away")
	}
	if power != "ON" {
		t.Errorf("another TV's command made this one %q", power)
	}
}

// Asking the second TV must not change what's saved for the first.
func TestMQTTReadingDoesNotMoveTheDefaultTV(t *testing.T) {
	twoAddresses(t)
	home := sandbox(t, "default='den'\n[tv.attic]\nkind='lg'\nhost='127.0.0.1'\n[tv.den]\nkind='lg'\nhost='127.0.0.2'\n")
	sim, err := simlg.Start(simlg.Options{Host: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	pairLG(t, "attic", "127.0.0.1")
	path := filepath.Join(home, "config", "beam", "config.toml")
	was, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	attic := exported(t, mqtt.Export{Kind: "tv", Name: "attic"})[0].Device
	if got := attic.Observe(t.Context()); got["volume"] == "" {
		t.Fatal("the TV's own volume wasn't read:", got)
	}
	if err := attic.Set(t.Context(), "mute", "ON"); err != nil {
		t.Error(err)
	}
	if now, err := os.ReadFile(path); err != nil || string(now) != string(was) {
		t.Errorf("the settings were\n%s\nand are\n%s", was, now)
	}
}

// Whatever a device does, reading it and telling it something end when they have to: the bridge
// waits for both before it does anything else, stopping included.
func TestMQTTDeviceThatNeverAnswersIsLeftInTime(t *testing.T) {
	for _, c := range []struct {
		kind, group string
		ports       []int
		settings    string
		key, value  string
	}{
		{"lg", "tv", []int{3000, 3001}, "", "mute", "ON"},
		{"samsung", "tv", []int{8001, 8002}, "", "mute", "ON"},
		{"androidtv", "tv", []int{6466, 6467}, "", "mute", "ON"},
		{"sonos", "speaker", []int{1400}, "", "volume", "20"},
		{"heos", "speaker", []int{1255}, "", "volume", "20"},
		{"musiccast", "speaker", []int{18080}, "port=18080\n", "volume", "20"},
		{"denon-avr", "speaker", []int{18023}, "port=18023\n", "mute", "ON"},
	} {
		t.Run(c.kind, func(t *testing.T) {
			sandbox(t, fmt.Sprintf("[%s.den]\nkind='%s'\nhost='127.0.0.1'\n%s", c.group, c.kind, c.settings))
			if key := device.About(c.kind).Key; c.group == "tv" && key != "" {
				if err := config.WritePrivate(pair.Path(c.kind, "den", key), []byte("silent-device-key")); err != nil {
					t.Fatal(err)
				}
			}
			if c.kind == "androidtv" {
				cert, key, err := remotev2.MakeIdentity("test")
				if err != nil {
					t.Fatal(err)
				}
				for name, data := range map[string][]byte{"androidtv-cert.pem": cert, "androidtv-key.pem": key} {
					if err := config.WritePrivate(config.SecretFile(name), data); err != nil {
						t.Fatal(err)
					}
				}
				if err := config.WritePrivate(pair.Path(c.kind, "den", "fingerprint"), []byte(strings.Repeat("a", 64))); err != nil {
					t.Fatal(err)
				}
			}
			taken := silent(t, "127.0.0.1", c.ports...)
			d := exported(t, mqtt.Export{Kind: c.group, Name: "den"})[0].Device
			ended := func(what string, limit time.Duration, do func(context.Context)) {
				t.Helper()
				ctx, stop := context.WithTimeout(t.Context(), limit)
				defer stop()
				done := make(chan struct{})
				start := time.Now()
				go func() { defer close(done); do(ctx) }()
				select {
				case <-done:
				case <-time.After(limit + 10*time.Second):
					t.Fatalf("%s goes on", what)
				}
				if late := time.Since(start) - limit; late > 700*time.Millisecond {
					t.Errorf("%s ended %v late", what, late)
				}
			}
			ended("a read", 400*time.Millisecond, func(ctx context.Context) { d.Observe(ctx) })
			ended("a command", 700*time.Millisecond, func(ctx context.Context) {
				if d.Set(ctx, c.key, c.value) == nil {
					t.Error("a silent device did it")
				}
			})
			if len(taken) == 0 {
				t.Error("nothing was asked")
			}
		})
	}
}
