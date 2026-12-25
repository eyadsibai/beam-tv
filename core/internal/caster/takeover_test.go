package caster

import (
	"bufio"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

const oldVideo = "/v/previous.mp4"
const addedVideo = "/v/another.mp4"

func takeoverState(state string) *py.Object {
	return py.NewObject().Set("state", state).Set("message", "").Set("index", 0).
		Set("src", oldVideo).Set("queue", []any{py.NewObject().Set("src", oldVideo)})
}

func takeoverReply(state *py.Object) string {
	return py.Dumps(py.NewObject().Set("ok", true).Set("state", state), true) + "\n"
}

func (h *home) activeOldService(broadcast bool) *fake {
	h.Helper()
	return h.fake(func(cmd string) string {
		if cmd == "hello" {
			return `{"ok": true, "script": "/nonexistent/cast", "build": "0", "state": "playing", "host": "192.0.2.8", "tv": "kitchen", "via": "chromecast"}` + "\n"
		}
		st := takeoverState("playing")
		if broadcast {
			st.Set("group", []any{py.NewObject().Set("tv", "kitchen")})
		}
		return takeoverReply(st)
	})
}

func takeoverHello(c *client) string {
	return py.Dumps(py.NewObject().Set("ok", true).Set("build", c.self.Build).Set("script", c.self.Script).
		Set("instance", "replacement-fixture").Set("state", "idle"), true) + "\n"
}

func requested(f *fake) []string {
	if f == nil {
		return nil
	}
	var commands []string
	for len(f.asked) > 0 {
		data := <-f.asked
		v, _ := py.LoadText([]byte(data))
		commands = append(commands, text(py.AsObject(v).Get("cmd")))
	}
	return commands
}

func takeoverError(answer *py.Object, err error) string {
	if err != nil {
		return err.Error()
	}
	return text(answer.Get("error"))
}

func isAppend(cmd string) bool { return cmd == "add" || cmd == "add-after-resume" }

func TestUpgradeAddDoesNotAppendAfterResumeFailure(t *testing.T) {
	for _, asynchronous := range []bool{false, true} {
		name := "application-refusal"
		if asynchronous {
			name = "asynchronous-failure"
		}
		t.Run(name, func(t *testing.T) {
			h := newHome(t)
			h.activeOldService(false)
			c := h.client(io.Discard)
			var replacement *fake
			c.start = func(*os.File) *exec.Cmd {
				replacement = h.fake(func(cmd string) string {
					switch cmd {
					case "hello":
						return takeoverHello(c)
					case "resume", "resume-for-add":
						if asynchronous {
							return takeoverReply(takeoverState("preparing"))
						}
						return `{"error": "the receiver refused playback", "state": {"state": "idle"}}` + "\n"
					case "status":
						return takeoverReply(takeoverState("error").Set("message", "preparation failed"))
					default:
						return takeoverReply(takeoverState("playing"))
					}
				})
				return exec.Command("true")
			}
			answer, err := c.send("add", []any{addedVideo}, py.NewObject().Set("host", "192.0.2.7"), nil)
			said := takeoverError(answer, err)
			if !strings.Contains(said, "nothing was added") {
				t.Errorf("the failed takeover did not say that nothing was added: %q", said)
			}
			if !asynchronous && !strings.Contains(said, "the receiver refused playback") {
				t.Errorf("the service's refusal was lost: %q", said)
			}
			if replacement == nil {
				t.Fatal("no replacement service")
			}
			if got := requested(replacement); slices.ContainsFunc(got, isAppend) {
				t.Errorf("the failed takeover appended the new video: %v", got)
			}
		})
	}
}

func TestUpgradeAddWaitsForConfirmedPlayback(t *testing.T) {
	h := newHome(t)
	h.activeOldService(false)
	c := h.client(io.Discard)
	var replacement *fake
	var statuses atomic.Int32
	c.start = func(*os.File) *exec.Cmd {
		replacement = h.fake(func(cmd string) string {
			switch cmd {
			case "hello":
				return takeoverHello(c)
			case "resume", "resume-for-add":
				return takeoverReply(takeoverState("preparing"))
			case "status":
				if statuses.Add(1) == 1 {
					return takeoverReply(takeoverState("starting"))
				}
				return takeoverReply(takeoverState("playing"))
			default:
				return takeoverReply(takeoverState("playing"))
			}
		})
		return exec.Command("true")
	}
	answer, err := c.send("add", []any{addedVideo}, nil, nil)
	if said := takeoverError(answer, err); said != "" {
		t.Errorf("the recovered video could not accept an add: %q", said)
	}
	if got := requested(replacement); len(got) < 4 || got[1] != "status" || got[2] != "status" || !isAppend(got[len(got)-1]) {
		t.Errorf("the append occurred before playback was confirmed: %v", got)
	}
}

func TestUpgradeAddLeavesAnActiveBroadcastRunning(t *testing.T) {
	h := newHome(t)
	old := h.activeOldService(true)
	c := h.client(io.Discard)
	started := false
	c.start = func(*os.File) *exec.Cmd {
		started = true
		h.fake(func(cmd string) string {
			if cmd == "hello" {
				return takeoverHello(c)
			}
			return takeoverReply(takeoverState("playing"))
		})
		return exec.Command("true")
	}
	answer, err := c.send("add", []any{addedVideo}, nil, nil)
	said := takeoverError(answer, err)
	if !strings.Contains(said, "broadcast") || !strings.Contains(said, "cast play") {
		t.Errorf("the active broadcast was not refused with a useful alternative: %q", said)
	}
	if got := requested(old); !slices.Contains(got, "status") || slices.Contains(got, "quit") || started {
		t.Errorf("the active broadcast was retired: %v, started=%v", got, started)
	}
}

func TestUpgradeAddDoesNotResumeAForeignReplacement(t *testing.T) {
	h := newHome(t)
	h.activeOldService(false)
	c := h.client(io.Discard)
	var replacements []*fake
	c.start = func(*os.File) *exec.Cmd {
		f := h.fake(func(cmd string) string {
			if cmd == "hello" {
				return `{"ok": true, "build": "foreign", "script": "/nonexistent/cast", "state": "idle", "instance": "foreign-fixture"}` + "\n"
			}
			return takeoverReply(takeoverState("playing"))
		})
		replacements = append(replacements, f)
		return exec.Command("true")
	}
	answer, err := c.send("add", []any{addedVideo}, nil, nil)
	if said := takeoverError(answer, err); !strings.Contains(said, "nothing was added") {
		t.Errorf("foreign replacement did not stop the add: %q", said)
	}
	if len(replacements) != 1 {
		t.Fatalf("expected one replacement, got %d", len(replacements))
	}
	for _, f := range replacements {
		if got := requested(f); slices.ContainsFunc(got, func(cmd string) bool {
			return cmd == "resume" || cmd == "resume-for-add" || isAppend(cmd)
		}) {
			t.Errorf("foreign service received a mutation: %v", got)
		}
	}
}

// A lost append acknowledgment cannot prove that the service left the queue alone.
func TestUpgradeAddDoesNotRetryAnUnconfirmedAppend(t *testing.T) {
	h := newHome(t)
	h.activeOldService(false)
	c := h.client(io.Discard)
	var replacement *fake
	c.start = func(*os.File) *exec.Cmd {
		replacement = h.fake(func(cmd string) string {
			if cmd == "hello" {
				return takeoverHello(c)
			}
			if isAppend(cmd) {
				// The peer may have committed the append before losing its reply.
				return py.Dumps(py.NewObject().Set("state", takeoverState("playing")), true) + "\n"
			}
			return takeoverReply(takeoverState("playing"))
		})
		return exec.Command("true")
	}
	answer, err := c.send("add", []any{addedVideo}, nil, nil)
	if said := takeoverError(answer, err); !strings.Contains(said, "check cast status before trying again") || strings.Contains(said, "nothing was added") {
		t.Errorf("uncertain append reported as confirmed or unapplied: %q", said)
	}
	got := requested(replacement)
	if !slices.Equal(got, []string{resumeForAdd, addAfterResume}) {
		t.Errorf("unexpected mutations: %v", got)
	}
}

func TestUpgradeAddDoesNotWaitForeverForPreparation(t *testing.T) {
	h := newHome(t)
	h.activeOldService(false)
	c := h.client(io.Discard)
	c.takeoverWait = 250 * time.Millisecond
	var replacement *fake
	c.start = func(*os.File) *exec.Cmd {
		replacement = h.fake(func(cmd string) string {
			if cmd == "hello" {
				return takeoverHello(c)
			}
			return takeoverReply(takeoverState("preparing"))
		})
		return exec.Command("true")
	}
	answer, err := c.send("add", []any{addedVideo}, nil, nil)
	if said := takeoverError(answer, err); !strings.Contains(said, "nothing was added") || !strings.Contains(said, "cast status") {
		t.Errorf("a timed-out recovery was not reported: %q", said)
	}
	if got := requested(replacement); !slices.Contains(got, resumeForAdd) || slices.ContainsFunc(got, isAppend) {
		t.Errorf("wrong requests for timed-out preparation: %v", got)
	}
}

// These execute the same guarded actions as the real service's action goroutine. Between
// them a normal request can intervene, or the player can advance/fail on its own.
func TestGuardedUpgradeAppend(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Service, *pretend, *py.Object)
		want   bool
	}{
		{"unchanged", func(*Service, *pretend, *py.Object) {}, true},
		{"legacy receiver discovered during preparation", func(_ *Service, p *pretend, _ *py.Object) { p.host, p.via = "192.0.2.8", "chromecast" }, true},
		{"intervening pause", func(s *Service, _ *pretend, _ *py.Object) { s.do("pause", nil, nil) }, false},
		{"intervening next", func(s *Service, _ *pretend, _ *py.Object) { s.do("next", nil, nil) }, false},
		{"preparing", func(_ *Service, p *pretend, _ *py.Object) { p.state = "preparing" }, false},
		{"stopped", func(_ *Service, p *pretend, _ *py.Object) { p.state = "stopped" }, false},
		{"failed", func(_ *Service, p *pretend, _ *py.Object) { p.state = "error" }, false},
		{"natural queue advance", func(_ *Service, p *pretend, _ *py.Object) { p.index = 1 }, false},
		{"queue changed", func(_ *Service, p *pretend, _ *py.Object) { p.srcs[1] = "/v/unrelated.mp4" }, false},
		{"different service", func(s *Service, _ *pretend, _ *py.Object) { s.instance = "new-instance" }, false},
		{"different recovery", func(_ *Service, _ *pretend, o *py.Object) { o.Set("takeover", "new-recovery") }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &pretend{state: "idle", index: 0, srcs: []string{oldVideo, "/v/next.mp4"}}
			s := newService("", 0, &serviceLog{w: io.Discard})
			s.player = p
			guard := py.NewObject().Set("instance", s.instance).Set("takeover", "one-recovery").Set("queue_key", queueKey(p.Status().State))
			if err := s.do(resumeForAdd, nil, guard); err != nil {
				t.Fatal(err)
			}
			tc.change(s, p, guard)
			before := slices.Clone(p.srcs)
			err := s.do(addAfterResume, []any{addedVideo}, guard)
			if tc.want {
				if err != nil || !slices.Equal(p.srcs, append(before, addedVideo)) || p.index != 0 {
					t.Fatalf("valid append: %v, queue %v, index %d", err, p.srcs, p.index)
				}
				if err := s.do(addAfterResume, []any{addedVideo}, guard); err == nil || len(p.srcs) != len(before)+1 {
					t.Fatalf("replayed append: %v, queue %v", err, p.srcs)
				}
			} else if err != changedDuringTakeover || !slices.Equal(p.srcs, before) {
				t.Fatalf("unsafe append: %v, queue %v, want %v", err, p.srcs, before)
			}
		})
	}
}

func TestGuardedUpgradeResume(t *testing.T) {
	for _, which := range []string{"different instance", "different queue", "already active", "already stopped", "stop before resume", "no-op before resume", "previous recovery"} {
		t.Run(which, func(t *testing.T) {
			p := &pretend{state: "idle", index: 0, srcs: []string{oldVideo}}
			s := newService("", 0, &serviceLog{w: io.Discard})
			s.player = p
			guard := py.NewObject().Set("instance", s.instance).Set("takeover", "one-recovery").Set("queue_key", queueKey(p.Status().State))
			switch which {
			case "different instance":
				guard.Set("instance", "old-instance")
			case "different queue":
				p.srcs[0] = "/v/different.mp4"
			case "already active":
				p.state = "paused"
			case "already stopped":
				p.state = "stopped"
			case "stop before resume":
				if err := s.do("stop", nil, nil); err != nil {
					t.Fatal(err)
				}
			case "no-op before resume":
				if err := s.do("next", nil, nil); err != nil {
					t.Fatal(err)
				}
			case "previous recovery":
				if err := s.do(resumeForAdd, nil, guard); err != nil {
					t.Fatal(err)
				}
				p.state = "idle" // the first recovery ended, with the same saved queue/index
				guard.Set("takeover", "another-recovery")
			}
			before := p.state
			if err := s.do(resumeForAdd, nil, guard); err != changedDuringTakeover || p.state != before {
				t.Errorf("unsafe resume: %v, state %s (was %s)", err, p.state, before)
			}
		})
	}
}

// A changed or unidentifiable old state must not fall through to an ordinary add, or
// retire a service whose active playback this client cannot account for.
func TestUpgradeAddLeavesUnconfirmedOldPlaybackRunning(t *testing.T) {
	for _, tc := range []struct{ name, reply string }{
		{"ended meanwhile", takeoverReply(takeoverState("idle"))},
		{"unknown state", takeoverReply(takeoverState("unknown"))},
		{"unidentified queue", takeoverReply(takeoverState("playing").Set("src", "/v/different.mp4"))},
		{"missing reply", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHome(t)
			old := h.fake(func(cmd string) string {
				if cmd == "hello" {
					return `{"ok": true, "build": "old", "script": "/nonexistent/cast", "state": "playing"}` + "\n"
				}
				return tc.reply
			})
			c := h.client(io.Discard)
			started := false
			c.start = func(*os.File) *exec.Cmd {
				started = true
				h.fake(func(cmd string) string {
					if cmd == "hello" {
						return takeoverHello(c)
					}
					return takeoverReply(takeoverState("playing"))
				})
				return exec.Command("true")
			}
			answer, err := c.send("add", []any{addedVideo}, nil, nil)
			if said := takeoverError(answer, err); !strings.Contains(said, "nothing was added") {
				t.Errorf("unconfirmed old playback accepted: %q", said)
			}
			if got := requested(old); started || !slices.Contains(got, "status") || slices.Contains(got, "quit") {
				t.Errorf("unconfirmed old playback retired: %v, started=%v", got, started)
			}
		})
	}
}

func TestUpgradeAddLeavesAChangedOldReceiverRunning(t *testing.T) {
	h := newHome(t)
	var hellos atomic.Int32
	old := h.fake(func(cmd string) string {
		if cmd == "hello" {
			host := "192.0.2.8"
			if hellos.Add(1) > 1 {
				host = "192.0.2.9"
			}
			return py.Dumps(py.NewObject().Set("ok", true).Set("build", "old").Set("script", "/nonexistent/cast").Set("state", "playing").Set("host", host).Set("tv", "kitchen").Set("via", "chromecast"), true) + "\n"
		}
		return takeoverReply(takeoverState("playing"))
	})
	c := h.client(io.Discard)
	started := false
	c.start = func(*os.File) *exec.Cmd {
		started = true
		h.fake(func(cmd string) string {
			if cmd == "hello" {
				return takeoverHello(c)
			}
			return takeoverReply(takeoverState("playing"))
		})
		return exec.Command("true")
	}
	answer, err := c.send("add", []any{addedVideo}, nil, nil)
	if said := takeoverError(answer, err); !strings.Contains(said, "nothing was added") {
		t.Errorf("changed old receiver accepted: %q", said)
	}
	if got := requested(old); started || slices.Contains(got, "quit") || hellos.Load() < 2 {
		t.Errorf("changed old receiver retired or not rechecked: %v, started=%v, hellos=%d", got, started, hellos.Load())
	}
}

func TestGuardedUpgradeKeepsTheReceiver(t *testing.T) {
	for _, tc := range []struct {
		name, host, via string
		want            bool
	}{
		{"receiver preserved", "192.0.2.8", "chromecast", true},
		{"receiver changed", "192.0.2.9", "chromecast", false},
		{"transport changed", "192.0.2.8", "dlna", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &pretend{state: "idle", index: 0, srcs: []string{oldVideo}}
			s := newService("", 0, &serviceLog{w: io.Discard})
			s.player = p
			guard := py.NewObject().Set("instance", s.instance).Set("takeover", "one-recovery").Set("queue_key", queueKey(p.Status().State))
			resume := py.NewObject().Set("host", "192.0.2.8").Set("tv", "kitchen").Set("via", "chromecast")
			for _, k := range guard.Keys {
				resume.Set(k, guard.Get(k))
			}
			if err := s.do(resumeForAdd, nil, resume); err != nil {
				t.Fatal(err)
			}
			p.host, p.via = tc.host, tc.via
			// The add's current TV differs from the old receiver. Only the old TV may
			// continue playing; the new video is queued without starting anywhere.
			guard.Set("host", "192.0.2.7")
			err := s.do(addAfterResume, []any{addedVideo}, guard)
			if tc.want {
				if err != nil || p.host != tc.host || p.via != tc.via || len(p.srcs) != 2 || p.index != 0 {
					t.Errorf("receiver or queue changed during append: %v, %+v", err, p)
				}
			} else if err != changedDuringTakeover || len(p.srcs) != 1 {
				t.Errorf("append after receiver changed: %v, %+v", err, p)
			}
		})
	}
}

const daemonOnlySecret = "takeover-test-private-session-key-6b0b98"

type refusingRecovery struct{ pretend }

func (p *refusingRecovery) Do(cmd string, args []any, opts *py.Object) error {
	if cmd == "resume" {
		return refusal("receiver refused key " + daemonOnlySecret)
	}
	return p.pretend.Do(cmd, args, opts)
}

func TestUpgradeReplyHidesServiceSecrets(t *testing.T) {
	rimokonlog.NoteSecret(daemonOnlySecret)
	s := newService("", 0, &serviceLog{w: io.Discard})
	p := &refusingRecovery{pretend{state: "idle", index: 0, srcs: []string{oldVideo}}}
	s.player = p
	s.publish()
	done := make(chan struct{})
	go func() { defer close(done); s.loop() }()
	t.Cleanup(func() {
		s.stop()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("service did not stop")
		}
	})
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go s.serve(b)
	a.SetDeadline(time.Now().Add(5 * time.Second))
	opts := py.NewObject().Set("instance", s.instance).Set("takeover", "one-recovery").Set("queue_key", queueKey(p.Status().State))
	if _, err := io.WriteString(a, py.Dumps(request(resumeForAdd, nil, opts), true)+"\n"); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(a).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(line, daemonOnlySecret) || !strings.Contains(line, "receiver refused key a key") {
		t.Error("resume refusal did not hide the daemon's noted secret")
	}
}

// An unrecognized initial hello does not establish that the old service is idle. In
// particular, a busy or older peer can have an active queue that an ordinary add would lose.
func TestUpgradeAddLeavesUnknownOldServiceRunning(t *testing.T) {
	for _, tc := range []struct {
		name, hello string
		wait        bool
	}{
		{"malformed JSON", `{"ok": true,` + "\n", false},
		{"unanswered hello", "", false},
		{"timed out hello", "", true},
		{"unknown state", `{"ok": true, "script": "/nonexistent/cast", "build": "old", "state": "buffering"}` + "\n", false},
		{"missing state", `{"ok": true, "script": "/nonexistent/cast", "build": "old"}` + "\n", false},
		{"malformed state", `{"ok": true, "state": {"state": 3}}` + "\n", false},
		{"unacknowledged idle state", `{"state": "idle"}` + "\n", false},
		{"idle in a malformed error", `{"error": true, "state": {"state": "idle"}}` + "\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHome(t)
			release := make(chan struct{})
			defer close(release)
			old := h.fake(func(cmd string) string {
				if cmd == "hello" {
					if tc.wait {
						<-release // deliberately keep the initial hello unanswered until the test ends
					}
					return tc.hello
				}
				return takeoverReply(takeoverState("playing"))
			})
			c := h.client(io.Discard)
			c.helloWait = 100 * time.Millisecond
			started := false
			c.start = func(*os.File) *exec.Cmd {
				started = true
				h.fake(func(cmd string) string {
					if cmd == "hello" {
						return takeoverHello(c)
					}
					return takeoverReply(takeoverState("playing"))
				})
				return exec.Command("true")
			}
			answer, err := c.send("add", []any{addedVideo}, nil, nil)
			if said := takeoverError(answer, err); !strings.Contains(said, "nothing was added") || !strings.Contains(said, "cast status") {
				t.Errorf("unknown old playback did not refuse the append: %q", said)
			}
			if got := requested(old); started || slices.Contains(got, "quit") || slices.ContainsFunc(got, isAppend) {
				t.Errorf("unknown old service retired or mutated: %v, started=%v", got, started)
			}
		})
	}
}

func TestUpgradeAddReplacesAKnownInactiveOldService(t *testing.T) {
	for _, tc := range []struct{ name, hello string }{
		{"idle", `{"ok": true, "script": "/nonexistent/cast", "build": "old", "state": "idle"}`},
		{"stopped", `{"ok": true, "script": "/nonexistent/cast", "build": "old", "state": "stopped"}`},
		{"failed", `{"ok": true, "script": "/nonexistent/cast", "build": "old", "state": "error"}`},
		{"before hello", `{"error": "unknown command 'hello'", "state": {"state": "idle"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHome(t)
			old := h.fake(func(string) string { return tc.hello + "\n" })
			c := h.client(io.Discard)
			var replacement *fake
			c.start = func(*os.File) *exec.Cmd {
				replacement = h.fake(func(cmd string) string {
					if cmd == "hello" {
						return takeoverHello(c)
					}
					return takeoverReply(takeoverState("playing"))
				})
				return exec.Command("true")
			}
			answer, err := c.send("add", []any{addedVideo}, nil, nil)
			if said := takeoverError(answer, err); said != "" {
				t.Errorf("the known inactive service could not be replaced: %q", said)
			}
			if got := requested(old); !slices.Equal(got, []string{"quit"}) {
				t.Errorf("old inactive service received %v, want quit", got)
			}
			if got := requested(replacement); !slices.Equal(got, []string{"add"}) {
				t.Errorf("replacement received %v, want ordinary add", got)
			}
		})
	}
}

// Swap the old socket's listener after the second hello has been read, but before its
// reply lets the client proceed to quit. The new listener belongs to another process.
func TestUpgradeAddRefusesAChangedRetirementPeer(t *testing.T) {
	h := newHome(t)
	verified := make(chan struct{})
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	var hellos atomic.Int32
	old := h.fake(func(cmd string) string {
		if cmd == "hello" {
			if hellos.Add(1) == 2 {
				close(verified)
				<-release
			}
			return `{"ok": true, "script": "/nonexistent/cast", "build": "old", "state": "playing", "host": "192.0.2.8", "tv": "kitchen", "via": "chromecast"}` + "\n"
		}
		return takeoverReply(takeoverState("playing"))
	})
	c := h.client(io.Discard)
	c.helloWait = 10 * time.Second
	started := false
	c.start = func(*os.File) *exec.Cmd {
		started = true
		return exec.Command("true")
	}
	result := make(chan string, 1)
	go func() {
		answer, err := c.send("add", []any{addedVideo}, nil, nil)
		result <- takeoverError(answer, err)
	}()
	select {
	case <-verified:
	case said := <-result:
		t.Fatalf("did not reach the retirement check: %q", said)
	case <-time.After(10 * time.Second):
		t.Fatal("second hello was not requested")
	}
	if err := old.l.Close(); err != nil {
		t.Fatal(err)
	}
	peer := h.command("daemon") // sealed pretend player, different kernel peer PID
	if err := peer.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Process.Kill(); peer.Wait() })
	h.until("replacement peer to listen", func() bool { return h.pid() == peer.Process.Pid })
	close(release)
	select {
	case said := <-result:
		if !strings.Contains(said, "nothing was added") || !strings.Contains(said, "cast status") || started {
			t.Errorf("changed retirement peer did not safely refuse: %q, new daemon attempted=%v", said, started)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("add did not finish when its retirement peer changed")
	}
	if got := requested(old); slices.Contains(got, "quit") {
		t.Errorf("old peer was quit after losing its socket: %v", got)
	}
	if h.pid() != peer.Process.Pid {
		t.Errorf("the replacement listener was retired")
	}
	if answer := h.tell(`{"cmd": "status"}`); answer["state"].(map[string]any)["state"] != "idle" {
		t.Errorf("unrelated replacement's playback changed: %v", answer)
	}
}

func TestUpgradeAddRetirementRequiresAConfirmedPeer(t *testing.T) {
	for _, which := range []string{"unknown PID", "reused PID"} {
		t.Run(which, func(t *testing.T) {
			h := newHome(t)
			old := h.activeOldService(false)
			c := h.client(io.Discard)
			o := &other{}
			if which == "reused PID" {
				ended := exec.Command("true")
				if err := ended.Run(); err != nil {
					t.Fatal(err)
				}
				// Model a stale process handle with the numerical PID now used by a
				// different peer, without trying to force actual kernel PID reuse.
				o.pid, o.proc = os.Getpid(), ended.Process
			}
			if err := c.stopForAdd(o); err == nil || !strings.Contains(err.Error(), "nothing was added") {
				t.Errorf("uncertain retirement identity: %v", err)
			}
			if got := requested(old); len(got) != 0 {
				t.Errorf("unverified peer received %v", got)
			}
		})
	}
}

func TestUpgradeAddWaitsForAConfirmedDepartingService(t *testing.T) {
	h := newHome(t)
	if err := os.MkdirAll(h.run, 0o700); err != nil {
		t.Fatal(err)
	}
	unlock, err := runtime.Lock(lockIn(h.run), 0)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", socketIn(h.run))
	if err != nil {
		unlock()
		t.Fatal(err)
	}
	defer l.Close()
	done := make(chan error, 1)
	go func() {
		defer unlock()
		defer l.Close()
		first, err := l.Accept()
		if err != nil {
			done <- err
			return
		}
		_, err = bufio.NewReader(first).ReadString('\n')
		first.Close() // ending service hangs up without a hello while still holding its lock
		if err != nil {
			done <- err
			return
		}
		probe, err := l.Accept() // the client's gone() check proves it is waiting
		if err == nil {
			probe.Close()
		}
		done <- err // let the lock and socket go
	}()
	c := h.client(io.Discard)
	conn, err := c.open(false)
	if err != nil || conn == nil {
		t.Fatalf("connect to departing service: %v", err)
	}
	stays, o, err := c.mayStay(conn, "add")
	if err != nil || stays || !o.left {
		t.Errorf("confirmed departing service did not clear the way for an add: stays=%v, left=%v, %v", stays, o.left, err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("departing listener did not exit")
	}
}

func TestUpgradeAddDoesNotForceAnUnconfirmedQuit(t *testing.T) {
	h := newHome(t)
	// The fixture player deliberately takes much longer to end than the client's wait.
	h.env = append(h.env, "CASTER_TEST_END=600000")
	h.ok("", "play", h.path("a.mp4"))
	old := h.pid()
	if old == 0 {
		t.Fatal("no old fixture service")
	}
	c := h.client(io.Discard)
	c.self.Build = "another-install"
	c.helloWait, c.stopWait = 250*time.Millisecond, 100*time.Millisecond
	started := false
	c.start = func(*os.File) *exec.Cmd {
		started = true
		return exec.Command("true")
	}
	answer, err := c.send("add", []any{addedVideo}, nil, nil)
	if said := takeoverError(answer, err); !strings.Contains(said, "nothing was added") || started {
		t.Errorf("unconfirmed quit was not refused: %q, started=%v", said, started)
	}
	if got := h.pid(); got != old {
		t.Errorf("the unconfirmed old service was forcibly retired: got %d, want %d", got, old)
	}
}
