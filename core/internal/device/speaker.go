package device

import (
	"context"
	"fmt"
	"net/netip"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// A speaker isn't a TV: it has a volume and a mute, and says what it plays, and that's all
// beam asks of it. So it has its own small interface and registry, beside the TV's Driver
// and Session.

// SpeakerConfig is a speaker as it's set up in Beam's settings: BEAM_SPEAKER_<name>="<kind>
// <host> k=v ..." (or the old BEAM_SONOS_<name>=<host>), or one given by address with -s
// (Name "" then).
type SpeakerConfig struct {
	Name, Kind, Host string
	Fields           map[string]string // the k=v fields (zone=, pid=, port=)
	// Found says that the speaker called Name was found at Host, which its settings may not have
	Found bool
	Given bool // chosen by its address (config.Dict.ByAddress): it's used there and nowhere else
}

// Field is one of the k=v fields, "" when it isn't set.
func (c SpeakerConfig) Field(k string) string { return c.Fields[k] }

// ActivityEndpoint binds undo to the currently answering speaker. The
// identity must distinguish a replacement under the same room name.
type ActivityEndpoint interface {
	ActivityIdentity(context.Context) (string, error)
}

// SpeakerAudioOutput resolves a speaker's actual output before a multi-step
// operation. The returned speaker keeps that destination (e.g. HEOS PID)
// for every subsequent write and read.
type SpeakerAudioOutput interface {
	AudioOutput(ctx context.Context) (AudioTarget, Speaker, error)
}

// Speaker is a speaker a TV's sound goes to (Sonos, HEOS, MusicCast). Each call is a
// request of its own: there's no session to open or close.
//
// Errors are *Error values whose Msg is the whole sentence to tell the user, in the kind's
// voice (cli's speaker voices). That sentence may quote the speaker (a refusal's text, a
// reply that isn't what was asked), so it goes to stderr only: beam's log gets Beam's own
// words for what kind of failure it was, from the Error's Kind:
//
//   - ErrNoAnswer: no reply (nothing at the address, no answer in time, a reply that
//     isn't HTTP)
//   - ErrRefused: the speaker answered with an error
//   - ErrBadReply: it answered, without what was asked
type Speaker interface {
	Info() Info
	// Volume is the speaker's level, Known when it said one. Muted is false unless the
	// speaker says so in the same answer (a Sonos doesn't: SonosCommander.Muted asks).
	Volume(ctx context.Context) (Volume, error)
	// SetVolume sets the level (To, 0-100), or moves it by Step points when Step isn't 0.
	// For a speaker a step is points of its volume (cli passes ±5), not a key press as for
	// a TV.
	SetVolume(ctx context.Context, change VolumeChange) error
	Mute(ctx context.Context, on bool) error
	// Status is the volume, the mute and what plays, asked at once. A part that fails is
	// left out (Answered says which came); the error is the first failure, and only when
	// no part answered.
	Status(ctx context.Context) (SpeakerStatus, error)
}

// SpeakerStatus is what a speaker says about itself; a part it didn't answer is zero, and
// false in Answered.
type SpeakerStatus struct {
	Receiver *ReceiverStatus // optional native dB, power, input and mode
	Volume   Volume          // Level, Known and Muted
	Playback string          // PLAYING, PAUSED_PLAYBACK, STOPPED, TRANSITIONING, ... ("" when it won't say)
	Answered SpeakerAnswered
}

// SpeakerAnswered says which parts of a SpeakerStatus the speaker answered.
type SpeakerAnswered struct{ Volume, Mute, Playback bool }

// SpeakerReader is a Speaker whose mute and what plays can each be asked alone, as beam
// sonos and beam-core speaker do.
type SpeakerReader interface {
	Muted(ctx context.Context) (bool, error)
	Playback(ctx context.Context) (string, error) // "" when it won't say
}

// SonosCommander is a Speaker with beam sonos's own commands: what SpeakerReader reads, and
// a relative volume (signed points).
type SonosCommander interface {
	SpeakerReader
	RelativeVolume(ctx context.Context, step int) error
	// TransportCommand runs the coordinator-aware soco-cli compatibility subset.
	TransportCommand(ctx context.Context, command string) (string, error)
}

// SpeakerFactory makes a kind's speaker as set up. Its error is a setup the driver can't
// use (a bad port, say).
type SpeakerFactory func(SpeakerConfig) (Speaker, error)

// SpeakerKind is what Rimokon knows of a kind of speaker without opening one, as Kind is of a TV.
type SpeakerKind struct {
	// ControlOnly: a receiver's control socket does not make it a media
	// destination even when another service advertises playback there.
	ControlOnly bool
	// Probe recognises a receiver by a read-only query. Only try an address
	// named by the user or a sender whose description matches ProbeMaker.
	ProbeMaker            func(lowercaseMaker string) bool
	ProbeName             string // fallback label for explicit setup with no description
	Probe                 func(context.Context, netip.Addr, int) bool
	ValidInput, ValidMode func(string) bool
	// NativeDB marks receivers whose master level is not a percentage.
	NativeDB bool
	New      SpeakerFactory
	Port     int // the one it's controlled on, unless its port field says another
	// ID asks the speaker at the config's Host for the id it keeps for good, "" when it has none: false when it
	// doesn't answer. Nil is a kind that has nothing of the sort.
	ID     func(ctx context.Context, c SpeakerConfig) (id string, said bool)
	Search string // the UPnP device type it answers a search for
	// Knock is whether a receiver that gives no id takes a connection at the config's Host: it's known by its MAC
	// address alone then (follow.Known). It's the driver's to do where one takes a single connection at a time.
	Knock func(ctx context.Context, c SpeakerConfig) bool
	// ActivityAudio reports absolute levels and explicit mute on a single named output.
	ActivityAudio bool
	// Transport: Rimokon plays, pauses and stops it itself (SonosCommander).
	Transport bool
}

// ByMAC says whether a speaker of this kind is known by its MAC address alone.
func (k SpeakerKind) ByMAC() bool { return k.ID == nil && k.Knock != nil }

var speakers = newRegistry[SpeakerKind]("speaker drivers")

// RegisterSpeaker makes a kind of speaker known. Its driver does, once, from init.
func RegisterSpeaker(kind string, k SpeakerKind) { speakers.register(kind, k) }

// AboutSpeaker is what's known of a kind of speaker: nothing, for one that has no driver.
func AboutSpeaker(kind string) SpeakerKind {
	k, ok := speakers.lookup(kind)
	if !ok {
		notLinked(kind, config.OwnSpeakerKinds)
	}
	return k
}

// HasSpeaker says whether kind of speaker has a driver.
func HasSpeaker(kind string) bool {
	_, ok := speakers.lookup(kind)
	if !ok {
		notLinked(kind, config.OwnSpeakerKinds)
	}
	return ok
}

// SpeakerKinds are the kinds of speaker that have a driver, sorted.
func SpeakerKinds() []string { return speakers.kinds() }

// OpenSpeaker is the speaker as set up: an Error of kind ErrCantDo when its kind has no
// driver, or the driver's own error.
func OpenSpeaker(c SpeakerConfig) (Speaker, error) {
	k, ok := speakers.lookup(c.Kind)
	if !ok {
		return nil, Errorf(ErrCantDo, fmt.Sprintf("no driver for %s speakers (%s)", c.Kind, c.Name))
	}
	return k.New(c)
}
