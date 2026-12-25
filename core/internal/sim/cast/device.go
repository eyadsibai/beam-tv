//go:build linux || darwin

package cast

import (
	"slices"
	"strconv"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

var apps = map[string]struct {
	name       string
	namespaces []string
}{
	castv2.MediaReceiver: {"Default Media Receiver", []string{castv2.NSMedia}},
	castv2.YouTubeApp:    {"YouTube", []string{castv2.NSMedia, castv2.NSMDX}},
	castv2.Backdrop:      {"Backdrop", nil},
	foreignApp:           {"Netflix", []string{castv2.NSMedia}},
}

type app struct {
	id, name, session, transport string
	namespaces                   []string
}
type media struct {
	id           int
	info         *py.Object
	duration, at float64
	state        string
	since        time.Time
	active       any
}

func number(v float64) py.Number { return py.Number(py.FloatRepr(v)) }
func round(v float64, places int) float64 {
	// Match Python's decimal rounding of the original binary float. Scaling
	// first can create a false halfway value or overflow a finite position.
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'f', places, 64), 64)
	return rounded
}

func (s *Sim) launchLocked(id string) {
	a := apps[id]
	n := strconv.Itoa(s.nextLocked())
	s.app = &app{id: id, name: a.name, namespaces: a.namespaces, session: "sim-session-" + n, transport: "web-" + n}
	s.media, s.lastIdle = nil, nil
}

func (s *Sim) receiverLocked(rid any) *py.Object {
	st := simkit.Dict("volume", simkit.Dict("controlType", "attenuation", "level", number(s.level),
		"muted", s.muted, "stepInterval", number(.05)), "isActiveInput", !s.inactiveInput, "isStandBy", s.standby)
	if a := s.app; a != nil {
		ns := []any{}
		for _, n := range a.namespaces {
			ns = append(ns, simkit.Dict("name", n))
		}
		st.Set("applications", []any{simkit.Dict("appId", a.id, "displayName", a.name, "namespaces", ns,
			"sessionId", a.session, "transportId", a.transport, "statusText", a.name,
			"isIdleScreen", a.id == castv2.Backdrop, "launchedFromCloud", false)})
	}
	return simkit.Dict("type", "RECEIVER_STATUS", "requestId", rid, "status", st)
}

func (s *Sim) positionLocked() float64 {
	m := s.media
	if m.state == "PLAYING" {
		return min(m.duration, m.at+time.Since(m.since).Seconds()*s.speed)
	}
	return m.at
}

func (s *Sim) mediaLocked(rid any) *py.Object {
	status := []any{}
	if m := s.media; m != nil {
		status = append(status, simkit.Dict("mediaSessionId", m.id, "playbackRate", 1, "playerState", m.state,
			"currentTime", number(round(s.positionLocked(), 3)), "supportedMediaCommands", 274447,
			"volume", simkit.Dict("level", 1, "muted", false), "activeTrackIds", m.active, "currentItemId", 1,
			"repeatMode", "REPEAT_OFF", "media", m.info))
	} else if s.lastIdle != nil && numEqual(rid, 0) {
		status = append(status, s.lastIdle)
	}
	return simkit.Dict("type", "MEDIA_STATUS", "requestId", rid, "status", status)
}

func (s *Sim) endLocked(reason string) {
	s.lastIdle = simkit.Dict("mediaSessionId", s.media.id, "playbackRate", 1, "playerState", "IDLE",
		"currentTime", number(round(s.positionLocked(), 3)), "supportedMediaCommands", 274447,
		"volume", simkit.Dict("level", 1, "muted", false), "idleReason", reason)
	s.media = nil
}

func (s *Sim) broadcastReceiverLocked(skip *connection) {
	for c := range s.conns {
		if c != skip {
			s.sendLocked(c, castv2.Platform, castv2.NSReceiver, s.receiverLocked(0))
		}
	}
}

func (s *Sim) broadcastMediaLocked(skip *connection) {
	if s.app == nil {
		return
	}
	tid := s.app.transport
	m := s.mediaLocked(0)
	for c := range s.conns {
		if c != skip && c.channels[tid] {
			s.sendLocked(c, tid, castv2.NSMedia, m)
		}
	}
}

func videoInfo(url, title string, duration float64) *py.Object {
	return simkit.Dict("contentId", url, "contentType", "video/mp4", "streamType", "BUFFERED",
		"duration", number(duration), "metadata", simkit.Dict("metadataType", 0, "title", title))
}

// playingLocked has it play url from at, in its media receiver, or with inApp in the app that's on it
// (YouTube's, with a video's ID for url).
func (s *Sim) playingLocked(url, state string, at float64, inApp bool) {
	if s.app == nil || s.app.id != castv2.MediaReceiver && !(inApp && supports(s.app, castv2.NSMedia)) {
		s.launchLocked(castv2.MediaReceiver)
		s.broadcastReceiverLocked(nil)
	}
	s.media = &media{id: s.nextLocked(), info: videoInfo(url, "A video", s.duration),
		duration: s.duration, at: at, state: state, since: time.Now(), active: []any{}}
	s.lastIdle = nil
	s.broadcastMediaLocked(nil)
}

func (s *Sim) foreignLocked(announce bool) {
	m := s.media
	m.info, m.at, m.since, m.state = videoInfo(foreignURL, "Someone else's", s.duration), 0, time.Now(), "PLAYING"
	m.id, m.active = s.nextLocked(), []any{}
	if announce {
		s.broadcastMediaLocked(nil)
	}
}

func supports(a *app, ns string) bool { return slices.Contains(a.namespaces, ns) }
