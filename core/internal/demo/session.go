//go:build linux || darwin

// Package demo owns simulator sessions, their settings and their network policy.
package demo

import (
	"crypto/rand"
	"errors"
	"net/netip"
	"net/url"
	"sync"
	"sync/atomic"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

// Session owns one pair of local simulators and a private settings profile.
// Child executors and browser observers are attached by its supervisor.
type Session struct {
	id       string
	profile  *profile
	tv       *lg.Sim
	speaker  *sonos.Sim
	policy   *demomode.Policy
	close    sync.Once
	closeErr error
}

// Start acquires every simulator listener before publishing the session. The
// media policy refuses all fetches until the supervisor registers its caster.
func Start(tempBase string) (*Session, error) {
	p, err := newProfile(tempBase)
	if err != nil {
		return nil, err
	}
	s := &Session{id: rand.Text(), profile: p}
	fail := func(err error) (*Session, error) { return nil, errors.Join(err, s.Close()) }
	var policy atomic.Pointer[demomode.Policy]
	s.tv, err = lg.Start(lg.Options{Name: "Demo TV", DLNA: true, Demo: &lg.DemoOptions{AutoPair: true, AllowMedia: func(u *url.URL) bool {
		p := policy.Load()
		return p != nil && p.AllowsMedia(u)
	}}})
	if err != nil {
		return fail(err)
	}
	s.speaker, err = sonos.Start(sonos.Options{Name: "Demo Speaker", Demo: true})
	if err != nil {
		return fail(err)
	}
	tvAddr := netip.MustParseAddr(s.tv.Host()) // the demo simulator validates numeric loopback addresses
	port := s.tv.Endpoints()
	e := demomode.Endpoints{
		LGSSAP: netip.AddrPortFrom(tvAddr, uint16(port.SSAP)), LGTLS: netip.AddrPortFrom(tvAddr, uint16(port.TLS)),
		LGDIAL: netip.AddrPortFrom(tvAddr, uint16(port.DIAL)), LGControl: netip.AddrPortFrom(tvAddr, uint16(port.Control)),
		Speaker: netip.AddrPortFrom(netip.MustParseAddr(s.speaker.Host()), uint16(s.speaker.Port())),
	}
	s.policy, err = demomode.NewProfilePolicy(e, p.root)
	if err != nil {
		return fail(err)
	}
	if err := p.writeSettings(e); err != nil {
		return fail(err)
	}
	if err := p.writeSample(); err != nil {
		return fail(err)
	}
	policy.Store(s.policy)
	return s, nil
}

// State is a narrow view of the actual simulator state. It never exposes
// pairing keys, raw action payloads, typed text, or the media URL/token.
type State struct {
	Power           string `json:"power"`
	TVVolume        int    `json:"tv_volume"`
	TVMuted         bool   `json:"tv_muted"`
	App             string `json:"app"`
	LastKey         string `json:"last_key,omitempty"`
	SpeakerVolume   int    `json:"speaker_volume"`
	SpeakerMuted    bool   `json:"speaker_muted"`
	SpeakerPlayback string `json:"speaker_playback"`
	CastState       string `json:"cast_state"`
	CastPosition    int    `json:"cast_position"`
	CastBytes       int64  `json:"cast_bytes"`
}

func (s *Session) State() State {
	tv, sp := s.tv.State(), s.speaker.State()
	state := State{Power: tv.Power, TVVolume: tv.Volume, TVMuted: tv.Muted, App: tv.App,
		SpeakerVolume: sp.Volume, SpeakerMuted: sp.Muted, SpeakerPlayback: sp.Playback}
	if n := len(tv.Keys); n != 0 && keys(tv.Keys[n-1:]) {
		state.LastKey = tv.Keys[n-1]
	}
	if tv.DLNA != nil {
		state.CastState = tv.DLNA.State
		state.CastPosition = s.tv.Played()
		state.CastBytes = s.tv.DemoBytes()
	}
	return state
}

// Close releases the simulators and only this session's settings tree, once.
// The supervisor must stop its consumers and caster before closing it.
func (s *Session) Close() error {
	s.close.Do(func() {
		if s.tv != nil {
			s.closeErr = errors.Join(s.closeErr, s.tv.Close())
		}
		if s.speaker != nil {
			s.closeErr = errors.Join(s.closeErr, s.speaker.Close())
		}
		s.closeErr = errors.Join(s.closeErr, s.profile.Close())
	})
	return s.closeErr
}
