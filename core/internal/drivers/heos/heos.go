// Package heos is Beam's driver for a Denon or Marantz HEOS speaker: its volume, its mute
// and what it plays, over the HEOS CLI (a line of text a command, TCP port 1255). It is
// a port of the HEOS half of speaker.py, the Python Beam had for it, and says what that said
// byte for byte.
//
//	Denon/Sound United, "HEOS CLI Protocol Specification", version 1.10 (2017-11-20):
//	sections 3.1-3.2 for the format, 4.2.1 get_players, 4.2.3 get_play_state,
//	4.2.6-4.2.11 for volume and mute.
package heos

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/drivers/speaker"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

func init() {
	device.RegisterSpeaker("heos", device.SpeakerKind{New: New, Port: defaultPort, ID: ID, Search: Search})
}

const defaultPort = 1255

// timeout is for a whole command, connecting included (a var, for tests).
var timeout = 4 * time.Second

// pidPattern is a player's id: a signed integer.
var pidPattern = regexp.MustCompile(`^-?\p{Nd}{1,12}$`)

// playback is the play state in soco-cli's words, which the bar and the Mac app read.
var playback = map[string]string{"play": "PLAYING", "pause": "PAUSED_PLAYBACK", "stop": "STOPPED"}

// Speaker is one HEOS speaker: the player at its address, or the one pid= names.
type Speaker struct {
	info device.Info
	host string // as set up, which some messages say; a connection says it in its usual form
	port int
	pid  string // "" to ask get_players
	same bool   // it was followed to host, so it's the one of its name (SpeakerConfig.Found)
}

// New is the HEOS speaker at c.Host, with its port= and pid=. Its error is one of those
// that can't be used.
func New(c device.SpeakerConfig) (device.Speaker, error) {
	port, err := speaker.Port(c, defaultPort)
	if err != nil {
		return nil, err
	}
	pid := c.Field("pid")
	if pid != "" && !pidPattern.MatchString(pid) {
		return nil, errors.New("not a HEOS player id: " + textfmt.Repr(pid))
	}
	return &Speaker{info: device.Info{Kind: "heos", Name: c.Name, Host: c.Host}, host: c.Host, port: port, pid: pid, same: c.Found}, nil
}

func (s *Speaker) Info() device.Info { return s.info }

// player runs do on a connection of its own, with the id of the player it's for. All of it
// is held to timeout.
func (s *Speaker) player(ctx context.Context, do func(c *conn, pid string) error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c, err := s.connect(ctx)
	if err != nil {
		return err
	}
	defer c.close()
	pid := s.pid
	if pid == "" {
		if pid, err = s.findPlayer(c); err != nil {
			return err
		}
	}
	return do(c, pid)
}

// findPlayer is the id of the player at this address: the one whose ip is the host or the
// address the connection reached, else the only player there is.
func (s *Speaker) findPlayer(c *conn) (string, error) {
	_, payload, err := c.command("player/get_players")
	if err != nil {
		return "", err
	}
	list, ok := payload.([]any)
	if !ok {
		return "", speaker.Fail(device.ErrBadReply, s.host+" answered get_players with no list of players", nil)
	}
	var players, mine []*jsonv.Object
	for _, v := range list {
		p := jsonv.AsObject(v)
		if !pidPattern.MatchString(jsonv.Str(p.Get("pid"))) {
			continue
		}
		players = append(players, p)
		if ip, ok := p.Get("ip").(string); ok && (ip == s.host || ip == c.peer) {
			mine = append(mine, p)
		}
	}
	switch {
	case len(mine) == 1:
		return jsonv.Str(mine[0].Get("pid")), nil
	case len(players) == 1:
		return jsonv.Str(players[0].Get("pid")), nil
	case len(players) == 0:
		return "", speaker.Fail(device.ErrBadReply, s.host+" has no HEOS players", nil)
	}
	names := make([]string, len(players))
	for i, p := range players {
		name := ""
		if v := p.Get("name"); jsonv.Truthy(v) {
			name = speaker.Printable(jsonv.Str(v))
		}
		names[i] = fmt.Sprintf("%s (pid=%s)", name, jsonv.Str(p.Get("pid")))
	}
	return "", speaker.Fail(device.ErrCantDo, fmt.Sprintf("several HEOS players and none at %s: %s; set pid = \"<id>\" in its [speaker.<name>] table",
		s.host, strings.Join(names, ", ")), nil)
}

// Volume is get_volume.
func (s *Speaker) Volume(ctx context.Context) (device.Volume, error) {
	var v device.Volume
	err := s.player(ctx, func(c *conn, pid string) (err error) {
		v, err = s.level(c, pid)
		return err
	})
	return v, err
}

func (s *Speaker) level(c *conn, pid string) (device.Volume, error) {
	fields, _, err := c.command("player/get_volume", "pid", pid)
	if err != nil {
		return device.Volume{}, err
	}
	n, ok := textfmt.Int(fields["level"]) // ("" when it isn't there)
	if !ok {
		return device.Volume{}, speaker.Fail(device.ErrBadReply, s.host+" answered get_volume without a volume", nil)
	}
	if n.Sign() < 0 || n.Cmp(big.NewInt(100)) > 0 {
		return device.Volume{}, speaker.Fail(device.ErrBadReply, s.host+" answered a volume out of range: "+n.String(), nil)
	}
	return device.Volume{Level: int(n.Int64()), Known: true}, nil
}

func (s *Speaker) AudioOutput(ctx context.Context) (device.AudioTarget, device.Speaker, error) {
	resolved := *s
	if resolved.pid == "" {
		err := s.player(ctx, func(_ *conn, pid string) error {
			resolved.pid = pid
			return nil
		})
		if err != nil {
			return device.AudioTarget{}, nil, err
		}
	}
	return resolved.audioTarget(resolved.pid), &resolved, nil
}

func (s *Speaker) audioTarget(pid string) device.AudioTarget {
	return device.AudioTarget{Output: "speaker", Info: s.info, Channel: pid, ConfirmedName: s.same}
}

// SetVolume is set_volume (held to 0-100), or a step: volume_up and volume_down take one of
// 1 to 10 (4.2.8, 4.2.9), and a longer one is the volume asked and set.
func (s *Speaker) SetVolume(ctx context.Context, change device.VolumeChange) error {
	return s.player(ctx, func(c *conn, pid string) error {
		read := func(context.Context) (device.Volume, error) { return s.level(c, pid) }
		target := s.audioTarget(pid)
		guard := target.ChangeVolume
		if change.Step < -10 {
			guard = target.ChangeVolumeViaAbsolute
		}
		return guard(c.ctx, change, 1, read, func(ch device.VolumeChange, _ int, _ bool) error {
			return s.setVolume(c, pid, ch)
		})
	})
}

func (s *Speaker) setVolume(c *conn, pid string, change device.VolumeChange) error {
	to, step, name := change.To, change.Step, "player/volume_up"
	if step < 0 {
		step, name = -step, "player/volume_down"
	}
	if step >= 1 && step <= 10 {
		_, _, err := c.command(name, "pid", pid, "step", strconv.Itoa(step))
		return err
	}
	if step != 0 {
		now, err := s.level(c, pid)
		if err != nil {
			return err
		}
		to = now.Level + change.Step
	}
	_, _, err := c.command("player/set_volume", "pid", pid, "level", strconv.Itoa(max(0, min(100, to))))
	return err
}

// Mute is set_mute.
func (s *Speaker) Mute(ctx context.Context, on bool) error {
	state := "off"
	if on {
		state = "on"
	}
	return s.player(ctx, func(c *conn, pid string) error {
		read := func(context.Context) (device.Volume, error) { return s.level(c, pid) }
		return s.audioTarget(pid).MuteVolume(c.ctx, on, read, func(_ int, _ bool) error {
			_, _, err := c.command("player/set_mute", "pid", pid, "state", state)
			return err
		})
	})
}

// Status is the volume, the mute and the play state, all asked on one connection: when
// one fails there's no status at all, as with speaker.py.
func (s *Speaker) Status(ctx context.Context) (device.SpeakerStatus, error) {
	var st device.SpeakerStatus
	err := s.player(ctx, func(c *conn, pid string) (err error) {
		if st.Volume, err = s.level(c, pid); err != nil {
			return err
		}
		if st.Volume.Muted, err = s.muted(c, pid); err != nil {
			return err
		}
		st.Playback, err = s.playing(c, pid)
		return err
	})
	if err != nil {
		return device.SpeakerStatus{}, err
	}
	st.Answered = device.SpeakerAnswered{Volume: true, Mute: true, Playback: true}
	return st, nil
}

// Muted is get_mute.
func (s *Speaker) Muted(ctx context.Context) (on bool, err error) {
	err = s.player(ctx, func(c *conn, pid string) (err error) {
		on, err = s.muted(c, pid)
		return err
	})
	return on, err
}

func (s *Speaker) muted(c *conn, pid string) (bool, error) {
	mute, _, err := c.command("player/get_mute", "pid", pid)
	if err != nil {
		return false, err
	}
	if mute["state"] != "on" && mute["state"] != "off" {
		return false, speaker.Fail(device.ErrBadReply, s.host+" answered get_mute without on or off", nil)
	}
	return mute["state"] == "on", nil
}

// Playback is get_play_state, in soco-cli's words ("" for a state there's none for).
func (s *Speaker) Playback(ctx context.Context) (state string, err error) {
	err = s.player(ctx, func(c *conn, pid string) (err error) {
		state, err = s.playing(c, pid)
		return err
	})
	return state, err
}

func (s *Speaker) playing(c *conn, pid string) (string, error) {
	play, _, err := c.command("player/get_play_state", "pid", pid)
	return playback[play["state"]], err
}
