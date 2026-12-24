package caster

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// twoTVs is a broadcast to an LG that plays at 100 and a DLNA TV at 90, both just looked at.
func twoTVs(now *time.Time) (*broadcast, []*stage) {
	g := &broadcast{now: func() time.Time { return *now }, ctx: context.Background(), changed: func() {}, formats: map[bool]*format{false: {}}, length: 7200,
		skipped: []any{row("attic", "roku", "", "skipped", "It can't", "", 0, 0)}}
	var tvs []*stage
	for _, kind := range []string{"lg", "dlna"} {
		tv0 := &stage{say: looked{state: "PLAYING"}, at: 99 - float64(10*len(tvs)), length: 7200}
		m := &member{g: g, tv: tv{name: kind, screen: tv0}, kind: kind, via: "dlna", state: "playing", on: memberOn{mode: "direct", length: 7200}, pos: memberPosition{at: tv0.at, seen: *now}}
		g.members, tvs = append(g.members, m), append(tvs, tv0)
	}
	for range 2 {
		for i, m := range g.members {
			m.look()
			tvs[i].at++
		}
		*now = now.Add(time.Second)
	}
	for i, m := range g.members {
		m.look()
		tvs[i].at = m.sure()
	}
	return g, tvs
}

// clientsAre is where clients are told the broadcast is, and each of its TVs.
func clientsAre(st *status, now time.Time) (at int, tvs []int) {
	o := st.as(now)
	for _, r := range listed(o.Get("group")) {
		tvs = append(tvs, int(number(py.AsObject(r).Get("position"))))
	}
	return int(number(o.Get("position"))), tvs
}

// Between the service's looks at a broadcast, clients are told where each of its TVs is by now, as
// they are for one TV, by looks at them since then too (#753).
func TestClientsAreToldWhereABroadcastIsByNow(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	g, tvs := twoTVs(&now)
	st := g.status()
	line := py.Dumps(st.State, true)
	is := func(when string, want ...int) {
		t.Helper()
		at, rows := clientsAre(&st, now)
		if at != want[0] || !slices.Equal(rows, append(want, 0)) {
			t.Errorf("%s: at %d, its TVs at %d; want %d", when, at, rows, want)
		}
	}
	from, other := int(tvs[0].at), int(tvs[1].at)
	is("at once", from, other)
	now = now.Add(1100 * time.Millisecond)
	is("1.1 s on, no look", from+1, other+1)
	tvs[1].at = float64(other) // its clock stopped
	g.members[1].look()
	now = now.Add(950 * time.Millisecond)
	is("the other has stopped", from+2, other+1)
	now = now.Add(time.Minute)
	is("a minute with no look at the first", from+int(runOn.Seconds()), other+1)
	if got := py.Dumps(st.State, true); got != line {
		t.Errorf("what the service keeps changed: %s, from %s", got, line)
	}
}

// What status counts on to between looks is for clients alone: what's kept to resume from is where the
// TV last said it was, and the other TVs are taken to that and the time since, whatever it says or
// doesn't. Status itself never goes back, and stays within two seconds of what the TV said (#753).
func TestABroadcastsCountIsForClientsAlone(t *testing.T) {
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-6 }
	for _, kind := range []string{"lg", "dlna", "chromecast"} {
		t.Run(kind, func(t *testing.T) {
			counted := 0
			for seed := range int64(200) {
				r := rand.New(rand.NewSource(seed))
				now := time.Unix(1_800_000_000, 0)
				g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), changed: func() {}, formats: map[bool]*format{false: {}}}
				screen := &stage{say: looked{state: "PLAYING"}, at: 500, length: 7200}
				m := &member{g: g, tv: tv{screen: screen, lg: kind == "lg"}, kind: kind, via: "dlna", state: "playing", on: memberOn{mode: "direct", length: 7200}, pos: memberPosition{at: 500, seen: now}}
				if kind == "chromecast" {
					m.via = kind
				}
				g.members = []*member{m}
				real, said, when, last, trace := 500.0, 500.0, now, 500.0, ""
				is := func() {
					t.Helper()
					played := now.Sub(when).Seconds()
					if !near(m.sure(), said) || !near(g.where(m), said+played) {
						t.Fatalf("seed %d: kept %g, others taken to %g; the TV said %g, %g s ago:%s", seed, m.sure(), g.where(m), said, played, trace)
					}
					at := m.shown()
					if kind != "chromecast" && math.Floor(at+1e-6) < math.Floor(last) || at > said+played+2 {
						t.Fatalf("seed %d: status from %g to %g; the TV said %g, %g s ago:%s", seed, last, at, said, played, trace)
					}
					if at > said {
						counted++
					}
					last = at
				}
				for range 40 {
					for apart, step := 0.8+r.Float64()*0.6, 0.1; apart > 0; apart -= step {
						d := min(step, apart)
						now, real = now.Add(time.Duration(d*float64(time.Second))), real+d
						is()
					}
					screen.say.state, screen.unknown = "PLAYING", false
					what := "plays"
					switch r.Intn(8) {
					case 0:
						screen.unknown, what = true, "doesn't say where"
					case 1:
						screen.say.state, what = "?", "doesn't answer"
					case 2:
						if m.shown() < real+0.3 { // status has caught up since the last: two seconds off, it goes by the TV at once
							real, what = real-0.7, "stalls"
						}
					}
					if screen.at = math.Floor(real); kind == "chromecast" {
						screen.at = real
					}
					m.look()
					if what != "doesn't say where" && what != "doesn't answer" {
						said, when = screen.at, now
					}
					trace += fmt.Sprintf(" %s(%g)", what, screen.at)
					is()
				}
				to, kept, status := g.where(m), m.sure(), m.shown()
				g.paused, g.pauses = true, 1
				if err := m.catchUp(); err != nil {
					t.Fatal(err)
				}
				if !near(g.where(m), to) || !near(m.sure(), kept) || m.shown() < status {
					t.Fatalf("seed %d: paused at %g, from %g; kept %g, from %g; others taken to %g, from %g:%s", seed, m.shown(), status, m.sure(), kept, g.where(m), to, trace)
				}
			}
			if counted == 0 {
				t.Error("it never counted on: nothing was tested")
			}
		})
	}
}
