package caster

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"
)

// These are what an LG's run-on mid-play must never do: leave status anywhere but the few seconds
// it counted ahead of the TV's clock (#664).

// midPlayAt has an LG play a long video, past the load's grace, its clock moving to there.
func midPlayAt(t *testing.T, at float64) (*table, *stage) {
	t.Helper()
	k := newTable(t)
	tv := midPlay(t, k)
	tv.length = 7200
	k.after(graceLoad)
	for from := at - 2; from <= at; from++ {
		tv.at = from
		k.says(tv, "PLAYING", 1)
	}
	k.statusAt("playing", "playing", at)
	return k, tv
}

// playsOn has the TV say PLAYING for a minute, its clock moving on from there.
func playsOn(k *table, tv *stage, from float64) {
	for s := range 60 {
		tv.at = from + float64(s)
		k.says(tv, "PLAYING", 1)
	}
}

// Rewound from the TV's own remote, or by a seek the LG is slow to take, status goes by the TV's
// clock, though looks found it loading at the old place; so does what's kept to resume from.
func TestAnLGsRunOnEndsOnARewind(t *testing.T) {
	for _, tc := range []string{"its own remote", "its own remote, as status holds", "a slow seek", "its own remote, then paused"} {
		t.Run(tc, func(t *testing.T) {
			k, tv := midPlayAt(t, 1800)
			switch tc {
			case "a slow seek":
				k.do("seek", nil, "600")
				tv.at = 1800
				k.says(tv, "LG_TRANSITIONING", 8)
			case "its own remote, as status holds":
				k.says(tv, "LG_TRANSITIONING", 4)
				tv.at = 1801
				k.says(tv, "PLAYING", 1)
				k.statusAt("held", "playing", 1805)
			default:
				k.says(tv, "LG_TRANSITIONING", 3)
			}
			if tc == "its own remote, then paused" {
				k.do("pause", nil)
				k.statusAt("paused", "paused", 1803)
				tv.at = 600
				k.after(graceSeek + time.Second)
				k.statusAt("paused, the TV at 10:00", "paused", 600)
				return
			}
			playsOn(k, tv, 600)
			k.statusAt("a minute later", "playing", 659)
			if saved := k.positions.Saved(k.current().Src); saved < 645 || saved > 659 {
				t.Errorf("it would resume from %d, the TV at 659", saved)
			}
		})
	}
}

// The same in a broadcast: its other TVs are taken to where the LG is.
func TestABroadcastLGsRunOnEndsOnARewind(t *testing.T) {
	for _, tc := range []string{"its own remote", "its own remote, as status holds", "a slow seek"} {
		t.Run(tc, func(t *testing.T) {
			w := wallMid(t)
			for _, at := range []float64{500, 501} {
				w.goesTo(at, "a", "b")
				w.lookedAt("a", "b")
			}
			switch tc {
			case "a slow seek":
				w.do("seek", nil, "100")
				w.until("the seek", func() bool { return w.place("a") == 100 })
				w.put(func() { w.tvs["a"].at = 501 })
				w.pass(graceSeek)
				w.stands("LG_TRANSITIONING", 4)
			case "its own remote, as status holds":
				w.stands("LG_TRANSITIONING", 4)
				w.stands("PLAYING", 1)
				w.lgAt("held", 505)
			default:
				w.stands("LG_TRANSITIONING", 3)
			}
			w.put(func() { w.tvs["a"].say.state = "PLAYING" })
			for s := range 10 {
				w.goesTo(100+float64(s), "a")
				w.lookedAt("a")
			}
			w.lgAt("10 s later", 109)
			w.put(func() { w.tvs["b"].told = nil })
			w.do("resync", nil)
			w.until("b's seek", func() (done bool) {
				w.put(func() { done = len(w.tvs["b"].told) > 0 })
				return done
			})
			w.told("b", "seek 109")
		})
	}
}

// Started from where it was stopped, an LG that loads there hasn't been seen to move: the jump
// there isn't its clock running.
func TestAnLGLoadingWhereItResumesStands(t *testing.T) {
	k := newTable(t)
	k.finder.kind = func(string) string { return "lg" }
	film := k.film("a.mp4")
	k.positions.Remember(film, 100, 600)
	k.do("play", on("192.0.2.1"), film)
	k.settle()
	tv := k.tvs["192.0.2.1"]
	tv.length = 600
	k.says(tv, "TRANSITIONING", 1)
	k.says(tv, "PLAYING", 1)
	k.told(tv, "load", "seek 100")
	k.says(tv, "LG_TRANSITIONING", 14)
	k.statusAt("loading there", "playing", 100)
}

// The same in a broadcast, taken elsewhere before the LG had started.
func TestABroadcastLGLoadingWhereItStartsStands(t *testing.T) {
	w, to := newWall(t, "a lg")
	w.tvs["a"].stays = true
	w.tvs["a"].say.state = "STOPPED"
	w.do("play", to, w.film("a.mp4"))
	w.states("a starting")
	w.do("seek", nil, "100")
	w.stands("TRANSITIONING", 1)
	w.stands("PLAYING", 0)
	w.states("a playing")
	w.until("the jump", func() bool { return w.place("a") == 100 })
	w.put(func() { w.tvs["a"].say.state = "LG_TRANSITIONING" })
	w.pass(graceSeek + time.Second)
	w.lookedAt("a")
	w.stands("LG_TRANSITIONING", 3)
	w.lgAt("loading there", 100)
}

// An LG reached over Google Cast says it buffers as any Cast device does: its clock stands in
// status too, in a broadcast as in the queue's player.
func TestABroadcastLGOverCastStands(t *testing.T) {
	w := wallMid(t)
	g := w.group
	g.mu.Lock()
	for _, m := range g.members {
		if m.name == "a" {
			m.via = "chromecast"
		}
	}
	g.mu.Unlock()
	w.stands("TRANSITIONING", 4)
	w.lgAt("buffering", 10)
}

// followed is what follows a scripted LG: the queue's player, or a broadcast's member.
type followed struct {
	tv     *stage
	do     func(cmd string, to float64)
	look   func() // a second goes by, then a look
	settle func() bool
	at     func() (status, commands float64) // where clients, and commands, are told it is
	sure   func() float64                    // where what can't be undone goes by
	stand  func()                            // its clock has stood at 0:00 for 7 s since a load, past the grace
	doing  func() string
	counts func() (midRun, held, stuck bool)
	cast   func()              // it's a Cast device instead
	pass   func(time.Duration) // with no look
}

// playerAt is the queue's player with an LG playing at 500 s, or a conversion there.
func playerAt(t *testing.T, stream bool) followed {
	k, tv := midPlayAt(t, 500)
	tv.length, k.on.length = 1e6, 1e6
	fetch := &Fetch{First: k.clock.Add(-time.Minute), Last: k.clock, Bytes: 1}
	if stream {
		was := k.attempt.sent
		t.Cleanup(func() { k.attempt.sent = was })
		k.on.mode, k.attempt.sent = "stream", &Sent{fetches: map[string]*Fetch{flowFixtureIP: fetch}}
	}
	return followed{tv: tv,
		do: func(cmd string, to float64) {
			if cmd == "seek" {
				k.do(cmd, nil, fmt.Sprint(int(to)))
				return
			}
			k.do(cmd, nil)
		},
		look:   func() { fetch.Last, fetch.Bytes = k.clock.Add(time.Second), fetch.Bytes+1024; k.after(time.Second) },
		settle: func() bool { return k.clock.After(k.heard.graceEnd) },
		at:     func() (float64, float64) { return number(k.Status().State.Get("position")), k.where() },
		sure:   k.sure,
		stand: func() {
			tv.at = 0
			k.pos.goesTo(0)
			k.pos.stand = k.clock.Add(-7 * time.Second)
			k.pos.runsFrom, k.heard.wentOn = k.pos.stand, time.Time{}
		},
		doing:  func() string { return k.state },
		counts: func() (bool, bool, bool) { return !k.pos.midRun.IsZero(), k.pos.held, k.heard.stuck },
		cast:   func() { k.tv.via, k.tv.lg = "chromecast", false },
		pass:   func(d time.Duration) { k.clock = k.clock.Add(d) },
	}
}

// memberAt is the same for an LG in a broadcast.
func memberAt(_ *testing.T, stream bool) followed {
	now := time.Unix(1_800_000_000, 0)
	fetch := &Fetch{First: now.Add(-time.Minute), Last: now, Bytes: 1}
	g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), changed: func() {},
		formats: map[bool]*format{false: {sent: &Sent{fetches: map[string]*Fetch{flowFixtureIP: fetch}}}}}
	screen := &stage{say: looked{state: "PLAYING"}, at: 500, length: 1e6}
	m := &member{g: g, tv: tv{screen: screen}, kind: "lg", via: "dlna", state: "playing", on: memberOn{mode: "direct", length: 1e6},
		pos: memberPosition{at: 500, seen: now}, device: memberDevice{ips: []string{flowFixtureIP}}}
	if stream {
		m.on.mode = "stream"
	}
	m.heard.clock.observe(499, now)
	return followed{tv: screen,
		do: func(cmd string, to float64) {
			switch cmd {
			case "seek":
				g.from, m.order.jump = to, true
			default:
				g.paused = cmd == "pause"
				g.pauses++
			}
			if err := m.catchUp(); err != nil {
				panic(err)
			}
		},
		look: func() {
			now = now.Add(time.Second)
			fetch.Last, fetch.Bytes = now, fetch.Bytes+1024
			m.look()
		},
		settle: func() bool { return now.After(m.heard.graceEnd) },
		at:     func() (float64, float64) { return m.shown(), m.where() },
		sure:   m.sure,
		stand: func() {
			screen.at = 0
			m.pos.at, m.pos.ahead, m.pos.stand, m.heard.wentOn = 0, 0, now.Add(-7*time.Second), time.Time{}
			m.pos.seen = m.pos.stand
		},
		doing:  func() string { return m.state },
		counts: func() (bool, bool, bool) { return !m.pos.midRun.IsZero(), m.pos.held, m.heard.stuck },
		cast:   func() { m.via, m.kind = "chromecast", "chromecast" },
		pass:   func(d time.Duration) { now = now.Add(d) },
	}
}

// act is one thing that happens in a script; the look that follows a command is part of it.
func (f followed) act(what string) {
	f.tv.unknown = false
	if f.tv.say.state == "?" { // too many in a row, and the TV is lost
		f.tv.say.state = "PLAYING"
	}
	switch what {
	case "plays":
		f.tv.say.state = "PLAYING"
		f.tv.at++
	case "stands":
		f.tv.say.state = "PLAYING"
	case "loads":
		f.tv.say.state = "LG_TRANSITIONING"
	case "loads on":
		f.tv.say.state = "LG_TRANSITIONING"
		f.tv.at++
	case "catches up": // as the real one did
		f.tv.say.state = "PLAYING"
		f.tv.at += 5
	case "unknown":
		f.tv.unknown = true
	case "no answer":
		f.tv.say.state = "?"
	case "paused":
		f.tv.say.state = "PAUSED_PLAYBACK"
	case "slips": // back a little
		f.tv.at -= 3
	case "rewound":
		f.tv.at -= 40
	case "wound on":
		f.tv.at += 40
	case "pause", "resume":
		f.do(what, 0)
	case "seek back":
		f.do("seek", f.tv.at-30)
	case "slow seek back": // the TV is still where it was
		was := f.tv.at
		f.do("seek", was-30)
		f.tv.at = was
	case "seek on":
		f.do("seek", f.tv.at+30)
	default:
		panic(what)
	}
	f.look()
}

// In a conversion, a hold ends as the stream takes over from a clock that stands: once the clock
// runs again, status goes by it at once, as it does with no run-on before (#664).
func TestAnLGsHoldEndsAsTheStreamTakesOver(t *testing.T) {
	for name, at := range map[string]func(*testing.T, bool) followed{"player": playerAt, "broadcast": memberAt} {
		for _, again := range []string{"jumps to a little behind", "plays"} {
			t.Run(name+", its clock "+again, func(t *testing.T) {
				f := at(t, true)
				acts := func(what string, times int) {
					for range times {
						f.act(what)
					}
				}
				acts("plays", 3)
				acts("loads", 4)
				acts("stands", 1)
				if _, held, _ := f.counts(); !held {
					t.Fatal("status doesn't hold where the run-on came to")
				}
				for looks := 0; ; looks++ {
					if _, _, stuck := f.counts(); stuck {
						break
					} else if looks == 10 {
						t.Fatal("the stream didn't take over")
					}
					acts("stands", 1)
				}
				if again == "plays" {
					acts("stands", 40)
					acts(again, 2)
				} else {
					status, _ := f.at()
					f.tv.at = status - 3
					acts("stands", 1)
				}
				if status, commands := f.at(); status != f.tv.at || commands < status || commands > status+1 {
					t.Errorf("status at %g, commands at %g, the TV at %g", status, commands, f.tv.at)
				}
			})
		}
	}
}

// Whatever an LG says, and is told: once a look past a command's grace has read its clock, status
// is no further from that than runOn. In a conversion that's so too, but for when the clock has
// stood so long that where it is goes by the stream. Commands go from no further either, and what
// can't be undone goes by the clock itself.
func TestAnLGsStatusStaysByItsClock(t *testing.T) {
	inStream := []string{"plays", "stands", "loads", "loads on", "catches up", "unknown", "no answer", "paused", "slips", "pause", "resume"}
	direct := append([]string{"rewound", "wound on", "seek back", "slow seek back", "seek on"}, inStream...)
	for _, kind := range []struct {
		name string
		at   func(*testing.T, bool) followed
	}{{"player", playerAt}, {"broadcast", memberAt}} {
		for _, stream := range []bool{false, true} {
			acts := direct
			if stream {
				acts = inStream
			}
			t.Run(fmt.Sprintf("%s, stream %t", kind.name, stream), func(t *testing.T) {
				ran, held, stuck := 0, 0, 0
				for seed := range int64(40) {
					r := rand.New(rand.NewSource(seed))
					f := kind.at(t, stream)
					var script []string
					for range 400 {
						what := acts[r.Intn(len(acts))]
						if f.tv.at < 100 && what != "loads" {
							what = "wound on"
							if stream {
								what = "plays"
							}
						}
						for range 1 + r.Intn(7) {
							script = append(script, what)
							f.act(what)
							m, h, s := f.counts()
							ran, held, stuck = ran+one(m), held+one(h), stuck+one(s)
							if f.tv.unknown || f.tv.say.state == "?" || !f.settle() || s {
								continue
							}
							status, commands := f.at()
							if off := max(math.Abs(status-f.tv.at), math.Abs(commands-f.tv.at)); off > runOn.Seconds()+0.01 {
								t.Fatalf("seed %d: %s, status at %g and commands at %g, the TV at %g, after: %s", seed, f.doing(), status, commands, f.tv.at,
									strings.Join(script[max(0, len(script)-25):], ", "))
							}
							if sure := f.sure(); sure != f.tv.at {
								t.Fatalf("seed %d: %s, what's kept goes by %g, the TV at %g, after: %s", seed, f.doing(), sure, f.tv.at,
									strings.Join(script[max(0, len(script)-25):], ", "))
							}
							if strings.HasPrefix(what, "seek") || what == "rewound" || what == "wound on" || what == "slow seek back" {
								break
							}
						}
					}
				}
				// the scripts got to what they're for
				t.Logf("looks in a run-on: %d, a hold: %d, by the stream: %d", ran, held, stuck)
				if ran < 100 || held < 100 || stream && stuck < 100 {
					t.Errorf("too few looks in a run-on: %d, a hold: %d, by the stream: %d", ran, held, stuck)
				}
			})
		}
	}
}

func one(is bool) int {
	if is {
		return 1
	}
	return 0
}

// What an LG's run-on counted to, and the hold after it, never decide what can't be undone: the
// place kept to resume from is where the TV last said it was, and a stop from its remote isn't the
// end while that's before the last 30 s. A pause in either changes neither.
func TestAnLGsRunOnDecidesNothingLasting(t *testing.T) {
	for _, tc := range []string{"counting", "holding", "paused as it counts", "paused as it holds", "paused from its remote",
		"paused from its remote, not saying where", "resumed as it holds"} {
		t.Run(tc, func(t *testing.T) {
			for _, over := range []bool{false, true} {
				k, tv := midPlayAt(t, 500)
				tv.length = 600
				last := 539.0 // the last minute is from 540
				if over {
					last = 569 // the end is from 570
				}
				for _, tv.at = range []float64{last - 1, last} {
					k.says(tv, "PLAYING", 1)
				}
				k.says(tv, "LG_TRANSITIONING", 4)
				switch tc {
				case "holding":
					k.says(tv, "PLAYING", 1)
				case "paused as it holds":
					k.says(tv, "PLAYING", 1)
					k.do("pause", nil)
				case "paused as it counts":
					k.do("pause", nil)
				case "paused from its remote, not saying where":
					tv.unknown = true
					k.says(tv, "PAUSED_PLAYBACK", 1)
				case "paused from its remote":
					k.says(tv, "PAUSED_PLAYBACK", 1)
				case "resumed as it holds":
					k.do("pause", nil)
					k.after(graceSeek + time.Second)
					k.do("resume", nil)
					k.says(tv, "PLAYING", 6)
				}
				st := k.Status()
				if got := number(st.State.Get("position")); got < last+4 {
					t.Fatalf("the TV at %g: status at %g", last, got)
				}
				src := k.current().Src
				if !over {
					k.do("stop", nil)
					if got := k.positions.Saved(src); got != int(last) {
						t.Errorf("stopped, the TV at %g: it would resume from %d", last, got)
					}
					continue
				}
				tv.say = looked{state: "STOPPED"} // from its own remote
				k.after(graceSeek + time.Second)
				for range looksIdle {
					k.after(time.Second)
				}
				k.is("stopped", "Stopped on the TV")
			}
		})
	}
}

// The same in a broadcast.
func TestABroadcastLGsRunOnDecidesNothingLasting(t *testing.T) {
	for _, tc := range []string{"counting", "holding", "paused as it counts", "paused as it holds", "paused from its remote",
		"paused from its remote, not saying where", "resumed as it holds"} {
		t.Run(tc, func(t *testing.T) {
			for _, over := range []bool{false, true} {
				w := wallMid(t)
				last := 539.0
				if over {
					last = 569
				}
				for _, at := range []float64{last - 1, last} {
					w.goesTo(at, "a", "b")
					w.lookedAt("a", "b")
				}
				w.stands("LG_TRANSITIONING", 4)
				pause := func() {
					w.do("pause", nil)
					w.states("a paused")
				}
				switch tc {
				case "holding":
					w.stands("PLAYING", 1)
				case "paused as it holds":
					w.stands("PLAYING", 1)
					pause()
				case "paused as it counts":
					pause()
				case "paused from its remote, not saying where":
					w.put(func() { w.tvs["a"].unknown = true })
					w.stands("PAUSED_PLAYBACK", 1)
				case "paused from its remote":
					w.stands("PAUSED_PLAYBACK", 1)
				case "resumed as it holds":
					pause()
					w.pass(graceSeek + time.Second)
					w.lookedAt("a")
					w.do("resume", nil)
					w.states("a playing")
					w.pass(graceSeek + time.Second)
					w.lookedAt("a")
				}
				w.lgAt("where status is", int(last)+4)
				if !over {
					src := w.group.item.Src
					w.do("stop", nil)
					if got := w.positions.Saved(src); got != int(last) {
						t.Errorf("stopped, the TV at %g: it would resume from %d", last, got)
					}
					continue
				}
				w.pass(graceSeek + time.Second)
				w.put(func() { w.tvs["a"].say.state = "STOPPED" })
				w.states("a stopped")
			}
		})
	}
}

// An LG that held after a run-on, then plays a video whose clock stands at 0:00 after the load:
// paused from its remote there, status holds as in any such stand, and goes on from there.
func TestAnLGsStandAfterAnEarlierHold(t *testing.T) {
	k := newTable(t)
	tv := midPlay(t, k)
	k.says(tv, "LG_TRANSITIONING", 5)
	k.says(tv, "PLAYING", 1)
	k.statusAt("held", "playing", 8)
	k.do("play", on("192.0.2.1"), k.film("b.mp4"))
	k.settle()
	tv.at = 0
	k.says(tv, "PLAYING", 9)
	k.statusAt("its clock at 0:00", "playing", 6)
	k.says(tv, "PAUSED_PLAYBACK", 1)
	k.statusAt("paused from its remote", "paused", 7)
	k.after(graceSeek)
	k.statusAt("paused, the TV at 0:00", "paused", 7)
	k.do("resume", nil)
	k.says(tv, "PLAYING", 1)
	k.statusAt("resumed", "playing", 8)
}

// The same for a broadcast's: here a conversion that's loaded again after a hold keeps what the
// hold was of.
func TestABroadcastLGsStandAfterAnEarlierHold(t *testing.T) {
	stand := time.Unix(1_800_000_000, 0)
	now := stand
	g := &broadcast{now: func() time.Time { return now }, ctx: context.Background(), changed: func() {}, formats: map[bool]*format{false: {}}}
	screen := &stage{say: looked{state: "PLAYING"}, at: 11}
	m := &member{g: g, tv: tv{screen: screen}, kind: "lg", via: "dlna", state: "playing", on: memberOn{mode: "direct", length: 600}, pos: memberPosition{at: 11, seen: now}}
	m.heard.clock.observe(10, now)
	look := func(state string, looks int) {
		for range looks {
			now = now.Add(time.Second)
			screen.say.state = state
			m.look()
		}
	}
	look("PLAYING", 1)
	look("LG_TRANSITIONING", 4)
	look("PLAYING", 1)
	if !m.pos.held {
		t.Fatal("status doesn't hold")
	}
	m.starting() // loaded again, and it plays, its clock at 0:00
	screen.at, m.heard.graceEnd = 0, now
	m.do(func() { m.state, m.pos.at, m.pos.seen, m.pos.stand = "playing", 0, now, now })
	look("PLAYING", 6)
	look("PAUSED_PLAYBACK", 1)
	if got := m.shown(); m.state != "paused" || got != 7 {
		t.Errorf("paused from its remote at 7: %s at %g", m.state, got)
	}
	look("PAUSED_PLAYBACK", 3)
	if got := m.shown(); got != 7 {
		t.Errorf("paused, the TV at 0:00: at %g", got)
	}
}

// An LG still loading whose clock comes on right to where status holds has said it's there: what's
// kept, and where commands go from, are by that, in the look it does so at and as it runs on again.
func TestAnLGsHoldEndsAsItLoadsOn(t *testing.T) {
	for _, kind := range []struct {
		name string
		at   func(*testing.T, bool) followed
	}{{"player", playerAt}, {"broadcast", memberAt}} {
		t.Run(kind.name, func(t *testing.T) {
			f := kind.at(t, false)
			for range 9 {
				f.act("plays")
			}
			for range 4 {
				f.act("loads")
			}
			f.act("plays")
			if _, held, _ := f.counts(); !held {
				t.Fatal("status doesn't hold")
			}
			status, _ := f.at()
			f.tv.at, f.tv.say.state = status, "LG_TRANSITIONING"
			for i := range 3 {
				f.look()
				if got := f.sure(); got != f.tv.at {
					t.Errorf("look %d: what's kept goes by %g, the TV at %g", i, got, f.tv.at)
				}
				if status, commands := f.at(); commands < status || commands > status+1 {
					t.Errorf("look %d: status at %g, commands go from %g", i, status, commands)
				}
			}
		})
	}
}
