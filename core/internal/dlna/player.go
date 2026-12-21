package dlna

import (
	"context"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/webserve"
)

// Player is a TV's player (its AVTransport), found once and then asked many times: the caster's.
type Player struct{ ctrl string }

// FindPlayer asks the TV at host for its player; the answer comes back to UDP port.
func FindPlayer(ctx context.Context, host string, port int) (*Player, error) {
	ctrl, err := findService(ctx, host, AVT, port)
	if err != nil {
		return nil, err
	}
	return &Player{ctrl}, nil
}

func (p *Player) do(ctx context.Context, action string, timeout time.Duration, more ...arg) error {
	_, err := soap(ctx, p.ctrl, AVT, action, append([]arg{{"InstanceID", "0"}}, more...), timeout)
	return err
}

// Answers says whether the TV is still there.
func (p *Player) Answers(ctx context.Context) bool {
	return p.do(ctx, "GetTransportInfo", 4*time.Second) == nil
}

// State is PLAYING, PAUSED_PLAYBACK, TRANSITIONING, STOPPED, ... or "?" with no answer.
func (p *Player) State(ctx context.Context) string { return transportState(ctx, p.ctrl) }

// Position is where the video is and its length, in seconds; known is false, and the length 0,
// where the TV doesn't say.
func (p *Player) Position(ctx context.Context) (at int64, known bool, length int64) {
	at, known, length, _ = position(ctx, p.ctrl)
	return at, known, length
}

func (p *Player) Stop(ctx context.Context) error  { return p.do(ctx, "Stop", 5*time.Second) }
func (p *Player) Pause(ctx context.Context) error { return p.do(ctx, "Pause", 10*time.Second) }

// Play may take long: LG holds it for some 30 s while its player opens, then answers 500 and
// plays anyway.
func (p *Player) Play(ctx context.Context, wait time.Duration) error {
	return p.do(ctx, "Play", wait, arg{"Speed", "1"})
}

func (p *Player) Seek(ctx context.Context, to int64) error {
	return p.do(ctx, "Seek", 10*time.Second, arg{"Unit", "REL_TIME"}, arg{"Target", hms(to)})
}

// Video is what a TV is told of a video. Seekable is a file, which it can fetch any part of;
// else it's made as it goes.
type Video struct {
	Title, URL, MIME, Subs string
	Seekable               bool
}

// Load hands the TV a video, in place of what it has; Play starts it.
func (p *Player) Load(ctx context.Context, v Video) error {
	op, made := "00", "1"
	if v.Seekable {
		op, made = "01", "0"
	}
	didl := didlVideo(v.Title, v.URL, "http-get:*:"+v.MIME+":DLNA.ORG_OP="+op+";DLNA.ORG_CI="+made+";DLNA.ORG_FLAGS="+webserve.DLNAFlags, v.Subs)
	p.Stop(ctx)
	return p.do(ctx, "SetAVTransportURI", 10*time.Second, arg{"CurrentURI", escape(v.URL)}, arg{"CurrentURIMetaData", escape(didl)})
}

// Addresses are the addresses a host stands for, itself among them; only itself when it
// doesn't resolve.
func Addresses(ctx context.Context, host string) []string {
	var out []string
	for a := range hostAddresses(ctx, host) {
		out = append(out, a)
	}
	return out
}

// Facing is this computer's address that faces a host. Nothing is sent.
func Facing(ctx context.Context, host string) (string, error) { return localIPFor(ctx, host) }

// Seconds reads a cast seek time: 90, 90.5, M:SS or H:MM:SS.
// The DLNA wire parser remains restricted to the TV's time formats.
func Seconds(s string) (int64, bool) {
	if at, ok := secs(s); ok {
		return at, true
	}
	whole, frac, dotted := strings.Cut(py.Strip(s), ".")
	if dotted && !py.IsDigits(frac) {
		return 0, false
	}
	minutes, seconds, found := strings.Cut(whole, ":")
	if !found || !py.IsDigits(minutes) || !twoDigits(seconds) {
		return 0, false
	}
	m, sec := digitsValue(minutes), digitsValue(seconds)
	if sec >= 60 {
		return 0, false
	}
	if m > (1<<63-1-sec)/60 {
		return 1<<63 - 1, true
	}
	return m*60 + sec, true
}
