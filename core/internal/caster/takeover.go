package caster

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

const (
	resumeForAdd          = "resume-for-add"
	addAfterResume        = "add-after-resume"
	changedDuringTakeover = refusal("playback changed while the background service restarted; nothing was added; see: cast status")
)

// queueKey identifies the current video and the queue's ordered sources across installs.
// Titles and durations may change when preparation runs again.
func queueKey(st *py.Object) string {
	index, err := strconv.Atoi(py.Dumps(st.Get("index"), true))
	queue, _ := st.Get("queue").([]any)
	if err != nil || index < 0 || index >= len(queue) {
		return ""
	}
	srcs := make([]any, len(queue))
	for i, row := range queue {
		src := text(py.AsObject(row).Get("src"))
		if src == "" {
			return ""
		}
		srcs[i] = src
	}
	if srcs[index] != text(st.Get("src")) {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(py.Dumps([]any{index, srcs}, true))))
}

// askPeer asks the service whose identity was established by hello, without starting or
// replacing another one if it disappears. The deadline bounds both connection and answer.
func (c *client) askPeer(o *other, deadline time.Time, req *py.Object) (*py.Object, error) {
	wait := time.Until(deadline)
	if wait <= 0 || o.pid == 0 || o.ended() {
		return nil, errNoAnswer
	}
	conn, err := connect(c.dir, min(wait, c.helloWait))
	if err != nil || conn == nil {
		return nil, errNoAnswer
	}
	if peerPID(conn) != o.pid || o.ended() {
		conn.Close()
		return nil, errNoAnswer
	}
	conn.SetDeadline(deadline)
	return ask(conn, req)
}

// knownInactive accepts a recognized resting state from a real hello reply or the
// older protocol's error with nested status. Silence and malformed replies don't
// establish that a daemon isn't playing.
func knownInactive(o *other) bool {
	switch o.state {
	case "idle", "stopped", "error":
		return o.says.Get("ok") == true || (text(o.says.Get("error")) != "" && py.AsObject(o.says.Get("state")) != nil)
	default:
		return false
	}
}

// stopForAdd retires only the verified peer through its graceful quit. If that
// peer changed or cannot be confirmed gone, the add must not try another service.
func (c *client) stopForAdd(o *other) error {
	if _, err := c.askPeer(o, time.Now().Add(c.helloWait), request("quit", nil, nil)); err != nil {
		return notAdded("couldn't confirm that the previous background service stopped")
	}
	if !c.gone(o, c.stopWait) {
		return notAdded("the previous background service didn't stop")
	}
	return nil
}

// checkTakeover inspects the active old service before retiring it. An active broadcast
// can't be recovered from the saved single-TV queue.
func (c *client) checkTakeover(o *other) error {
	r, err := c.askPeer(o, time.Now().Add(c.helloWait), request("status", nil, nil))
	st := py.AsObject(r.Get("state"))
	if err != nil || r.Get("ok") != true || !active(text(st.Get("state"))) {
		return notAdded("can't confirm what the previous background service is playing")
	}
	if py.Truthy(st.Get("group")) {
		return errors.New("the previous background service is broadcasting; nothing was added; use cast stop or cast play")
	}
	o.queueKey = queueKey(st)
	if o.queueKey == "" {
		return notAdded("can't identify the previous queue")
	}
	// The old socket protocol has separate hello and status replies. Verify that the
	// receiver and service are still the ones that went with the queue we just read.
	after, err := c.askPeer(o, time.Now().Add(c.helloWait), py.NewObject().Set("cmd", "hello"))
	state := helloState(after)
	if err != nil || state != o.state || state != text(st.Get("state")) {
		return notAdded("playback changed while checking the previous background service")
	}
	for _, k := range []string{"script", "build", "instance", "host", "tv", "via"} {
		if text(after.Get(k)) != text(o.says.Get(k)) {
			return notAdded("playback changed while checking the previous background service")
		}
	}
	if via := text(st.Get("via")); via != "" && text(after.Get("via")) != "" && via != text(after.Get("via")) {
		return notAdded("playback changed while checking the previous background service")
	}
	o.says = after
	return nil
}

func notAdded(why string) error {
	return fmt.Errorf("%s; nothing was added; see: cast status", why)
}

// takeoverAdd waits for the prior video to play in the replacement service, then asks it
// to append only if the same recovery is still current. It never retries an uncertain add.
func (c *client) takeoverAdd(replaced *other, peer *other, args []any, opts *py.Object, via func(string) string) (*py.Object, error) {
	instance := text(peer.says.Get("instance"))
	if peer.says.Get("build") != c.self.Build || peer.says.Get("script") != c.self.Script || instance == "" {
		return nil, notAdded("can't confirm the replacement background service")
	}
	guard := py.NewObject().Set("instance", instance).Set("takeover", rand.Text()).Set("queue_key", replaced.queueKey)
	on := py.NewObject()
	for _, k := range []string{"host", "tv"} {
		if v := text(replaced.says.Get(k)); v != "" {
			on.Set(k, v)
		}
	}
	// Before hello/via the service didn't say which TV or how; use the usual settings then.
	how := text(replaced.says.Get("via"))
	if how != "dlna" && how != "chromecast" {
		how = ""
		if on.Has("tv") && via != nil {
			how = via(text(on.Get("tv")))
		}
	}
	if on.Has("host") && how == "chromecast" {
		on.Set("via", how)
	}
	for _, k := range guard.Keys {
		on.Set(k, guard.Get(k))
	}
	deadline := time.Now().Add(c.takeoverWait)
	r, err := c.askPeer(peer, minTime(deadline, time.Now().Add(25*time.Second)), request(resumeForAdd, nil, on))
	if err != nil || r.Get("ok") != true {
		if message := text(r.Get("error")); message != "" {
			if message == string(changedDuringTakeover) {
				return nil, changedDuringTakeover
			}
			return nil, notAdded(message)
		}
		return nil, notAdded("the background service didn't confirm resuming the previous video")
	}
	for {
		st := py.AsObject(r.Get("state"))
		if queueKey(st) != replaced.queueKey {
			return nil, changedDuringTakeover
		}
		state := text(st.Get("state"))
		if state == "playing" || state == "paused" {
			break
		}
		if state != "preparing" && state != "starting" {
			return nil, notAdded("the previous video couldn't resume")
		}
		if time.Until(deadline) <= 0 {
			return nil, notAdded("the previous video is taking too long to resume")
		}
		time.Sleep(min(200*time.Millisecond, time.Until(deadline)))
		r, err = c.askPeer(peer, minTime(deadline, time.Now().Add(c.helloWait)), request("status", nil, nil))
		if err != nil || r.Get("ok") != true {
			return nil, notAdded("couldn't confirm that the previous video resumed")
		}
	}
	if time.Until(deadline) <= 0 {
		return nil, notAdded("the previous video took too long to resume")
	}
	appendOpts := py.NewObject()
	if opts != nil {
		for _, k := range opts.Keys {
			appendOpts.Set(k, opts.Get(k))
		}
	}
	for _, k := range guard.Keys {
		appendOpts.Set(k, guard.Get(k))
	}
	r, err = c.askPeer(peer, time.Now().Add(25*time.Second), request(addAfterResume, args, appendOpts))
	if err != nil || r.Get("ok") != true && !py.Truthy(r.Get("error")) {
		return nil, errors.New("the background service didn't confirm the add; check cast status before trying again")
	}
	return r, nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// addRecovery is owned by the service's action goroutine. A command that intervenes
// invalidates it, and a natural queue advance or receiver change can't satisfy its guard.
type addRecovery struct {
	token, queueKey, host, via string
}

func (s *Service) do(cmd string, args []any, opts *py.Object) error {
	switch cmd {
	case messageCheck, messageHold, messageReturn, messageTimeout:
		return s.filmCommand(cmd, opts)
	}
	if f := s.film; f != nil {
		switch cmd {
		case "pause":
			f.playing = false // don't automatically resume after an explicit pause
		case "remove":
			p := s.player.(*queuePlayer)
			if i, ok, _ := p.numbered(args, 0); ok && i == p.index {
				s.film = nil
			}
		case "add":
			if active(s.player.(*queuePlayer).state) {
				break // only appending to the queue
			}
			fallthrough
		case "next", "prev", "jump", "play", "resume", "restart", "toggle", "stop", "clear":
			if !f.resuming {
				if err := ClearMessage(f.name); err != nil {
					return err
				}
			}
			s.film = nil
		}
	}
	if cmd != addAfterResume && cmd != resumeForAdd {
		s.freshForRecovery = false
		s.recovery = addRecovery{}
		return s.player.Do(cmd, args, opts)
	}
	token := text(opts.Get("takeover"))
	key := text(opts.Get("queue_key"))
	if token == "" || key == "" || text(opts.Get("instance")) != s.instance {
		return changedDuringTakeover
	}
	st := s.player.Status()
	if py.Truthy(st.State.Get("group")) || queueKey(st.State) != key {
		return changedDuringTakeover
	}
	if cmd == resumeForAdd {
		waits := st.State.Get("waiting") == true
		if !s.freshForRecovery || st.doing() != "idle" && !waits {
			return changedDuringTakeover
		}
		s.freshForRecovery = false
		s.recovery = addRecovery{}
		if waits { // it did in the old service, and goes on waiting: there's nothing to resume (#829)
			s.recovery = addRecovery{token: token, queueKey: key, host: st.Host, via: st.Via}
			return nil
		}
		if err := s.player.Do("resume", nil, opts); err != nil {
			return err
		}
		host := text(opts.Get("host"))
		via := ""
		if host != "" {
			via = "dlna"
			if text(opts.Get("via")) == "chromecast" {
				via = "chromecast"
			}
		}
		s.recovery = addRecovery{token: token, queueKey: key, host: host, via: via}
		return nil
	}
	if s.recovery.token != token || s.recovery.queueKey != key ||
		(s.recovery.host != "" && (s.recovery.host != st.Host || s.recovery.via != st.Via)) ||
		(st.doing() != "playing" && st.doing() != "paused") {
		return changedDuringTakeover
	}
	s.recovery = addRecovery{}
	return s.player.Do("add", args, opts)
}
