//go:build linux

// Package speed times the installed program against simulated TVs: how long from starting a
// command until the TV has done it. docs/performance.md has the numbers and the command.
//
// Every run checks that each thing timed really happens, once. The timing itself, many runs
// and a table, is asked for: RIMOKON_MEASURE_SPEED=200 is that many of each.
package speed

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/roku"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const (
	warmUp = 5                      // runs before the ones that count
	gap    = 50 * time.Millisecond  // between two runs
	glance = 200 * time.Microsecond // between two looks at the simulated TV
)

// tv is a simulated TV in a home of its own. Its state is read in this process, so that
// watching it adds no connection to what's timed.
type tv struct {
	*contract.Home
	t      *testing.T
	volume func() int
}

func TestSpeed(t *testing.T) {
	runs := 1
	if s := os.Getenv("RIMOKON_MEASURE_SPEED"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 1000 {
			t.Fatal("RIMOKON_MEASURE_SPEED is how many runs of each: 1 to 1000")
		}
		runs = n
	}
	var table []string
	measure := func(what string, once func() time.Duration) {
		t.Helper()
		if os.Getenv("RIMOKON_MEASURE_SPEED") == "" {
			once()
			return
		}
		var took []time.Duration
		for i := range warmUp + runs {
			time.Sleep(gap)
			if d := once(); i >= warmUp {
				took = append(took, d)
			}
		}
		table = append(table, fmt.Sprintf("| %s | %.1f ms | %.1f ms |", what, ms(rank(took, .5)), ms(rank(took, .9))))
	}

	for _, one := range []struct {
		name  string
		start func(*testing.T) *tv
	}{{"LG", newLG}, {"Samsung", newSamsung}, {"Android TV", newAndroidTV}, {"Roku", newRoku}} {
		t.Run(one.name, func(t *testing.T) { // a test of its own, so that its TV has gone before the next one
			h := one.start(t)
			up := false
			measure("`rimokon vol up` or `down`, until the simulated "+one.name+" has done it", func() time.Duration {
				up = !up // up, then down: a loop of ups would end at the loudest
				return h.changeVolume(up)
			})
			measure("`rimokon status`, simulated "+one.name, func() time.Duration { return h.ends("status") })
		})
	}
	t.Run("no TV", func(t *testing.T) {
		h := &tv{Home: contract.New(t), t: t}
		measure("`rimokon version`, no TV", func() time.Duration { return h.ends("version") })
	})

	if len(table) > 0 {
		fmt.Printf("\nMedian and 90th percentile of %d runs\n\n| What was timed | Median | 90th percentile |\n| --- | ---: | ---: |\n%s\n\n",
			runs, strings.Join(table, "\n"))
	}
}

// changeVolume is how long from starting the command until the TV's volume has changed.
func (h *tv) changeVolume(up bool) time.Duration {
	h.t.Helper()
	way, step := "up", 1
	if !up {
		way, step = "down", -1
	}
	before := h.volume()
	began := time.Now()
	p := h.Start("vol", way)
	for h.volume() == before {
		if time.Since(began) > 15*time.Second {
			h.t.Fatalf("vol %s: the TV's volume is still %d; stderr %q", way, before, p.Err())
		}
		time.Sleep(glance)
	}
	took := time.Since(began)
	p.CloseInput()
	p.Wait().Want(0, "", "")
	if got := h.volume(); (got-before)*step <= 0 {
		h.t.Fatalf("vol %s: the TV went from %d to %d", way, before, got)
	}
	return took
}

// ends is how long a command takes from its start to its end.
func (h *tv) ends(args ...string) time.Duration {
	h.t.Helper()
	began := time.Now()
	p := h.Start(args...)
	p.CloseInput()
	r := p.Wait()
	took := time.Since(began)
	if r.Code != 0 || r.Out == "" {
		h.t.Fatalf("%s: exit %d, stdout %q, stderr %q", strings.Join(args, " "), r.Code, r.Out, r.Err)
	}
	return took
}

func newHome(t *testing.T, config string, volume func() int) *tv {
	t.Helper()
	h := &tv{Home: contract.New(t), t: t, volume: volume}
	h.ConfigTOML("default = 'living'\n[tv.living]\n" + config)
	return h
}

func newLG(t *testing.T) *tv {
	t.Helper()
	sim, err := lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	ended(t, sim, err)
	h := newHome(t, fmt.Sprintf("kind = 'lg'\nhost = '%s'\n", sim.Host()), func() int { return sim.State().Volume })
	if r := h.Beam("vol"); r.Code != 0 { // the first command pairs
		t.Fatalf("pairing: exit %d, stderr %q", r.Code, r.Err)
	}
	return h
}

func newSamsung(t *testing.T) *tv {
	t.Helper()
	sim, err := samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...)})
	ended(t, sim, err)
	h := newHome(t, fmt.Sprintf("kind = 'samsung'\nhost = '%s'\nmac = '%s'\n", sim.Host(), samsung.DefaultMAC),
		func() int { return sim.State().Volume })
	if r := h.Beam("tv", "pair"); r.Code != 0 {
		t.Fatalf("pairing: exit %d, stderr %q", r.Code, r.Err)
	}
	return h
}

// newAndroidTV is a TV paired with this computer long ago: it knows the certificate.
func newAndroidTV(t *testing.T) *tv {
	t.Helper()
	cert, key, err := remotev2.MakeIdentity("Rimokon")
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(cert)
	known, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	sim, err := atvremote.Start(atvremote.Options{Host: contract.Loopback(t), Paired: []*x509.Certificate{known}})
	ended(t, sim, err)
	h := newHome(t, fmt.Sprintf("kind = 'androidtv'\nhost = '%s'\napi_port = %d\npair_port = %d\nmac = '%s'\n",
		sim.Host(), sim.APIPort(), sim.PairPort(), sim.MAC()), func() int { return *sim.State().Volume })
	if err := os.Mkdir(h.Path("config/beam/keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.File("config/beam/keys/androidtv-cert.pem", string(cert), 0o600)
	h.File("config/beam/keys/androidtv-key.pem", string(key), 0o600)
	return h
}

func newRoku(t *testing.T) *tv {
	t.Helper()
	sim, err := roku.Start(roku.Options{Host: contract.Loopback(t), Port: roku.FreePort, SSDPPort: roku.FreePort})
	ended(t, sim, err)
	return newHome(t, fmt.Sprintf("kind = 'roku'\nhost = '%s'\napi_port = %d\n", sim.Host(), sim.Port()),
		func() int { return sim.State().Volume })
}

// ended has the simulator stop with the test.
func ended(t *testing.T, sim interface{ Close() error }, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := sim.Close(); err != nil {
			t.Error(err)
		}
	})
}

// rank is the nearest-rank percentile.
func rank(took []time.Duration, fraction float64) time.Duration {
	slices.Sort(took)
	return took[max(0, int(math.Ceil(float64(len(took))*fraction))-1)]
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
