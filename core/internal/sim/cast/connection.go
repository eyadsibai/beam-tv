//go:build linux || darwin

package cast

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/castv2"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simkit"
)

type connection struct {
	raw, tls net.Conn
	peer     string
	channels map[string]bool
	received int
	out      chan []byte // closed to drain queued replies
	done     chan struct{}
	draining bool // protected by Sim.mu
}

func (s *Sim) serveCast(raw, tlsConn net.Conn) {
	c := &connection{raw: raw, tls: tlsConn, peer: castv2.Sender, channels: map[string]bool{},
		out: make(chan []byte, 256), done: make(chan struct{})}
	s.mu.Lock()
	if _, ok := s.sockets[raw]; !ok || s.closed || s.refuse {
		s.mu.Unlock()
		return
	}
	s.conns[c] = true
	s.mu.Unlock()

	written, pinged := make(chan struct{}), make(chan struct{})
	go func() { defer close(written); c.write() }()
	go func() { defer close(pinged); s.pinger(c) }()
	defer func() {
		s.mu.Lock()
		s.dropLocked(c)
		s.mu.Unlock()
		<-written
		<-pinged
	}()
	for {
		m, err := castv2.ReadFrame(tlsConn)
		if err != nil {
			// A clean EOF at a frame boundary can be a TLS close_notify.
			// The sender may still be reading the replies already queued.
			if errors.Is(err, io.EOF) {
				s.mu.Lock()
				s.drainLocked(c)
				s.mu.Unlock()
				<-written
			}
			return
		}
		s.mu.Lock()
		if !s.conns[c] {
			s.mu.Unlock()
			return
		}
		ok := s.silent || s.handleLocked(c, m)
		drop := !s.silent && s.dropAfter != 0 && c.received >= s.dropAfter
		if ok && drop {
			s.drainLocked(c)
		}
		s.mu.Unlock()
		if !ok {
			return
		}
		if drop {
			<-written
			return
		}
	}
}

func (s *Sim) dropLocked(c *connection) {
	if s.conns[c] {
		delete(s.conns, c)
		close(c.done)
		c.raw.Close()
	}
}

// Keep the connection registered so refusal or shutdown can still abort a
// blocked writer. Closing the queue orders the pending replies before EOF even
// if every queue slot is occupied.
func (s *Sim) drainLocked(c *connection) {
	if s.conns[c] && !c.draining {
		c.draining = true
		close(c.out)
	}
}

func (c *connection) write() {
	defer c.raw.Close()
	for {
		select {
		case <-c.done:
			return
		case frame, ok := <-c.out:
			if !ok {
				return
			}
			c.tls.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if n, err := c.tls.Write(frame); err != nil || n != len(frame) {
				return
			}
		}
	}
}

// A stalled sender cannot stall the device. The writer drains the queue
// independently and closes the connection if it cannot write.
func (s *Sim) queueLocked(c *connection, frame []byte) {
	select {
	case c.out <- frame:
	default:
		s.dropLocked(c)
	}
}

func (s *Sim) sendLocked(c *connection, source, namespace string, obj *py.Object) {
	if !s.conns[c] || c.draining {
		return
	}
	var payload bytes.Buffer
	if err := json.Compact(&payload, []byte(py.Dumps(obj, true))); err != nil {
		s.dropLocked(c)
		return
	}
	frame, err := (castv2.Message{Source: source, Dest: c.peer, Namespace: namespace, Payload: payload.String()}).Frame()
	if err != nil {
		s.dropLocked(c)
		return
	}
	s.queueLocked(c, frame)
}

func (s *Sim) pinger(c *connection) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-t.C:
			s.mu.Lock()
			if s.conns[c] && !s.silent && !s.noPong {
				s.sendLocked(c, castv2.Platform, castv2.NSHeartbeat, simkit.Dict("type", "PING"))
			}
			s.mu.Unlock()
		}
	}
}

func (s *Sim) handleLocked(c *connection, msg castv2.Message) bool {
	payload := msg.Payload
	if payload == "" {
		payload = "{}"
	}
	v, err := py.Load([]byte(payload))
	p := py.AsObject(v)
	if err != nil || p == nil {
		return true
	}
	if msg.Source != "" {
		c.peer = msg.Source
	}
	kind, _ := p.Get("type").(string)
	rid := any(0)
	if p.Has("requestId") {
		rid = p.Get("requestId")
	}
	s.messages = append(s.messages, simkit.Dict("ns", strings.TrimPrefix(msg.Namespace, "urn:x-cast:com.google.cast."),
		"type", p.Get("type"), "dest", msg.Dest))
	c.received++
	switch msg.Namespace {
	case castv2.NSHeartbeat:
		if kind == "PING" && !s.noPong {
			s.sendLocked(c, msg.Dest, castv2.NSHeartbeat, simkit.Dict("type", "PONG"))
		}
	case castv2.NSConnection:
		if kind == "CONNECT" {
			c.channels[msg.Dest] = true
		} else if kind == "CLOSE" {
			delete(c.channels, msg.Dest)
		}
	case castv2.NSReceiver:
		if msg.Dest == castv2.Platform {
			return s.receiveLocked(c, kind, rid, p)
		}
	case castv2.NSMedia:
		if s.app != nil && msg.Dest == s.app.transport && supports(s.app, castv2.NSMedia) {
			return s.mediaCommandLocked(c, kind, rid, p)
		}
	case castv2.NSMDX:
		if s.app != nil && msg.Dest == s.app.transport && s.app.id == castv2.YouTubeApp && kind == "getMdxSessionStatus" && !s.noMDX {
			id := "sim-screen-" + strconv.Itoa(len(s.screenIDs)+1)
			s.screenIDs = append(s.screenIDs, id)
			s.sendLocked(c, s.app.transport, castv2.NSMDX, simkit.Dict("type", "mdxSessionStatus",
				"data", simkit.Dict("screenId", id, "deviceId", udn)))
		}
	}
	return true
}

func (s *Sim) receiveLocked(c *connection, kind string, rid any, p *py.Object) bool {
	send := func(st *py.Object) { s.sendLocked(c, castv2.Platform, castv2.NSReceiver, st) }
	refuse := func(typ, why string) { send(simkit.Dict("type", typ, "requestId", rid, "reason", why)) }
	switch kind {
	case "GET_STATUS":
		send(s.receiverLocked(rid))
		return true
	case "LAUNCH":
		appID, _ := p.Get("appId").(string)
		if _, ok := apps[appID]; !ok {
			refuse("LAUNCH_ERROR", "NOT_FOUND")
			return true
		}
		s.launchLocked(appID)
	case "STOP":
		s.app, s.media, s.lastIdle = nil, nil, nil
	case "SET_VOLUME":
		if s.refuseVolume {
			refuse("INVALID_REQUEST", "INVALID_PARAMS")
			return true
		}
		vol := py.AsObject(p.Get("volume"))
		if vol == nil && py.Truthy(p.Get("volume")) {
			return false
		}
		if vol.Has("level") {
			level, ok := asFloat(vol.Get("level"))
			if !ok {
				return false
			}
			s.level = round(max(0, min(1, level)), 4)
		}
		if vol.Has("muted") {
			s.muted = py.Truthy(vol.Get("muted"))
		}
	default:
		refuse("INVALID_REQUEST", "INVALID_COMMAND")
		return true
	}
	send(s.receiverLocked(rid))
	s.broadcastReceiverLocked(c)
	return true
}

func (s *Sim) mediaCommandLocked(c *connection, kind string, rid any, p *py.Object) bool {
	send := func(st *py.Object) { s.sendLocked(c, s.app.transport, castv2.NSMedia, st) }
	refuse := func(why string) { send(simkit.Dict("type", "INVALID_REQUEST", "requestId", rid, "reason", why)) }
	switch kind {
	case "GET_STATUS":
		send(s.mediaLocked(rid))
		return true
	case "LOAD":
		info := py.NewObject()
		if given := py.AsObject(p.Get("media")); given != nil {
			for _, k := range given.Keys {
				info.Set(k, given.Get(k))
			}
		} else if py.Truthy(p.Get("media")) {
			return false
		}
		s.loads = append(s.loads, simkit.Dict("media", p.Get("media"), "currentTime", p.Get("currentTime"),
			"autoplay", p.Get("autoplay"), "activeTrackIds", p.Get("activeTrackIds")))
		if s.refuseLoad {
			send(simkit.Dict("type", "LOAD_FAILED", "requestId", rid, "itemId", 1, "detailedErrorCode", 104))
			return true
		}
		if s.media != nil {
			s.endLocked("INTERRUPTED")
		}
		if !info.Has("duration") {
			info.Set("duration", number(s.duration))
		}
		duration, ok := asFloat(info.Get("duration"))
		if !ok {
			return false
		}
		start, ok := floatOrZero(p.Get("currentTime"))
		if !ok {
			return false
		}
		state := "PLAYING"
		if p.Has("autoplay") && !py.Truthy(p.Get("autoplay")) {
			state = "PAUSED"
		}
		active := p.Get("activeTrackIds")
		if !py.Truthy(active) {
			active = []any{}
		}
		s.media = &media{id: s.nextLocked(), info: info, duration: duration, state: state, at: start, since: time.Now(), active: active}
		s.lastIdle = nil
		send(s.mediaLocked(rid))
		s.broadcastMediaLocked(c)
		return true
	case "PLAY", "PAUSE", "STOP", "SEEK":
	default:
		refuse("INVALID_COMMAND")
		return true
	}
	m := s.media
	if m == nil || !numEqual(p.Get("mediaSessionId"), m.id) {
		refuse("INVALID_MEDIA_SESSION_ID")
		return true
	}
	if kind == "STOP" {
		s.endLocked("CANCELLED")
		reply := s.mediaLocked(0)
		reply.Set("requestId", rid)
		send(reply)
		s.broadcastMediaLocked(c)
		return true
	}
	m.at, m.since = s.positionLocked(), time.Now()
	switch kind {
	case "PLAY":
		m.state = "PLAYING"
	case "PAUSE":
		m.state = "PAUSED"
	case "SEEK":
		at, ok := floatOrZero(p.Get("currentTime"))
		if !ok {
			return false
		}
		m.at = max(0, min(m.duration, at))
		switch p.Get("resumeState") {
		case "PLAYBACK_START":
			m.state = "PLAYING"
		case "PLAYBACK_PAUSE":
			m.state = "PAUSED"
		}
	}
	send(s.mediaLocked(rid))
	s.broadcastMediaLocked(c)
	return true
}
