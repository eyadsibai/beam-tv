package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/kindtable"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
)

// loudness is what an invented TV or speaker was sent, through the guard that every driver goes
// through. It's at 10, and says so.
type loudness struct {
	mu   sync.Mutex
	sent []int
}

func (l *loudness) set(ctx context.Context, output string, info device.Info, change device.VolumeChange) error {
	target := device.AudioTarget{Output: output, Info: info}
	read := func(context.Context) (device.Volume, error) { return device.Volume{Level: 10, Known: true}, nil }
	return target.ChangeVolume(ctx, change, 5, read, func(c device.VolumeChange, _ int, _ bool) error {
		l.mu.Lock()
		defer l.mu.Unlock()
		if c.Step != 0 {
			c.To = 10 + c.Step
		}
		l.sent = append(l.sent, c.To)
		return nil
	})
}

func (l *loudness) take() []int {
	l.mu.Lock()
	defer l.mu.Unlock()
	was := l.sent
	l.sent = nil
	return was
}

// inventedSpeaker is a speaker of a kind that only this test knows.
type inventedSpeaker struct {
	device.SpeakerConfig
	heard *loudness
}

func (s inventedSpeaker) Info() device.Info {
	return device.Info{Kind: s.Kind, Name: s.Name, Host: s.Host}
}
func (inventedSpeaker) Volume(context.Context) (device.Volume, error) {
	return device.Volume{Level: 10, Known: true}, nil
}
func (s inventedSpeaker) SetVolume(ctx context.Context, change device.VolumeChange) error {
	return s.heard.set(ctx, "speaker", s.Info(), change)
}
func (inventedSpeaker) Mute(context.Context, bool) error { return nil }
func (inventedSpeaker) Status(context.Context) (device.SpeakerStatus, error) {
	return device.SpeakerStatus{Volume: device.Volume{Level: 10, Known: true}, Answered: device.SpeakerAnswered{Volume: true}}, nil
}

func inventSpeaker(heard *loudness) string {
	kind := fmt.Sprintf("invented-speaker-%d", screenDriverNumber.Add(1))
	device.RegisterSpeaker(kind, device.SpeakerKind{New: func(c device.SpeakerConfig) (device.Speaker, error) { return inventedSpeaker{c, heard}, nil }})
	return kind
}

// loudTV is a TV that is there, to be sent a volume.
type loudTV struct {
	device.Config
	heard *loudness
}

func (d loudTV) Info() device.Info { return device.Info{Kind: d.Kind, Name: d.Name, Host: d.Host} }
func (d loudTV) Connect(context.Context, device.PairMode) (device.Session, error) {
	return loudSession{tv: d}, nil
}

type loudSession struct {
	device.Session
	tv loudTV
}

func (s loudSession) SetVolume(ctx context.Context, change device.VolumeChange) error {
	return s.tv.heard.set(ctx, "tv", s.tv.Info(), change)
}
func (loudSession) Volume(context.Context) (device.Volume, error) {
	return device.Volume{Level: 10, Known: true}, nil
}
func (loudSession) Close() error { return nil }

func TestWhatEachSpeakerKindGets(t *testing.T) {
	checkSpeakers(t, "speakers.txt", []string{"sonos", "heos", "musiccast", "denon-avr", "toaster"}, func(k string) string { return k })
}

// What a new speaker driver gets before anything else knows of its kind: meant to change with
// #848, but never to something less safe.
func TestWhatAnInventedKindOfSpeakerGets(t *testing.T) {
	kind := inventSpeaker(&loudness{})
	checkSpeakers(t, "invented-speaker.txt", []string{"invented"}, func(string) string { return kind })
}

func checkSpeakers(t *testing.T, file string, kinds []string, named func(string) string) {
	t.Helper()
	table := kindtable.New(kinds...)
	for _, k := range kinds {
		kind := named(k)
		answer := func(asked, said string) { table.Add(k, kind, asked, said) }
		run := func(words ...string) string {
			code, out, errs, _ := runBeam(t, words...)
			return strings.ReplaceAll(fmt.Sprintf("exit %d\n%s%s", code, out, errs), os.Getenv("HOME"), "<home>")
		}
		const quiet = "[[volume_limits.speaker.box.quiet_hours]]\nfrom = '00:00'\nto = '12:00'\nmax = 20\n" +
			"[[volume_limits.speaker.box.quiet_hours]]\nfrom = '12:00'\nto = '00:00'\nmax = 20\n"
		alone := "[speaker.box]\nkind = '" + kind + "'\nhost = '127.0.0.9'\n"
		linked := "default = 'den'\n[tv.den]\nkind = 'dlna'\nhost = '127.0.0.8'\nspeaker = 'box'\n" + alone
		for _, c := range []struct{ what, conf string }{
			{"alone", alone}, {"linked to a TV", linked},
			{"with no address", "[speaker.box]\nkind = '" + kind + "'\n"},
		} {
			setupBox(t, c.conf)
			for _, words := range [][]string{{"status", "--json"}, {"vol"}, {"vol", "20"}, {"mute"}, {"unmute"}, {"sonos", "volume"},
				{"sonos", "play"}, {"sonos", "favourites"}} {
				answer(c.what+": explain "+strings.Join(words, " "), planned(t, append([]string{"explain", "--json"}, words...)...))
			}
		}
		// Those that would go on to ask a real speaker aren't run
		if k != "sonos" {
			setupBox(t, alone)
			answer("sonos volume", run("sonos", "volume"))
		}
		if k == "toaster" || k == "invented" {
			for _, words := range [][]string{{"vol", "20"}, {"vol", "up"}, {"mute"}, {"unmute"}} {
				setupBox(t, linked)
				answer("linked to a TV: "+strings.Join(words, " "), run(words...))
			}
		}
		setupBox(t, "[volume_limits]\ntimezone = 'UTC'\n"+quiet+alone)
		answer("with a volume limit: soco-cli may be given a change", fmt.Sprint(delegated(t, "group_volume", "90")))

		answer("found: a speaker", fmt.Sprint(isSpeaker(discover.Device{Kind: kind})))
		answer("status's line, all answered", speakerLine(kind, device.SpeakerStatus{Volume: device.Volume{Level: 10, Known: true, Muted: true},
			Playback: "PLAYING", Answered: device.SpeakerAnswered{Volume: true, Mute: true, Playback: true}}))
		answer("status's line, nothing answered", speakerLine(kind, device.SpeakerStatus{}))
		answer("can play and pause, by a driver that has it", fmt.Sprint(speakerCanPlayPause(kind, canPlay{})))
		answer("can play and pause, by one that hasn't", fmt.Sprint(speakerCanPlayPause(kind, inventedSpeaker{})))
	}
	table.Hold(t, filepath.Join("testdata", "kinds", file))
}

type canPlay struct{ inventedSpeaker }

func (canPlay) TransportCommand(context.Context, string) (string, error) { return "", nil }

func delegated(t *testing.T, args ...string) bool {
	t.Helper()
	s, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	return (&beam{settings: s}).sonosDelegationAllowed(args)
}

// Whatever a command does for a kind that nothing else knows of, a volume limit holds: nothing
// louder reaches the TV or the speaker. This stays as it is, however much #848 lets through.
func TestAnInventedKindKeepsItsVolumeLimit(t *testing.T) {
	heard := &loudness{}
	speaker := inventSpeaker(heard)
	tv := screenTestDriver("invented-loud", func(c device.Config) device.Driver { return loudTV{c, heard} })
	quiet := func(output string) string {
		return "[[volume_limits." + output + ".box.quiet_hours]]\nfrom = '00:00'\nto = '12:00'\nmax = 20\n" +
			"[[volume_limits." + output + ".box.quiet_hours]]\nfrom = '12:00'\nto = '00:00'\nmax = 20\n"
	}
	for _, c := range []struct {
		output, conf string
		direct       func(level int) error // past every command, straight to the driver
	}{
		{"tv", "default = 'box'\n[tv.box]\nkind = '" + tv + "'\nhost = '127.0.0.9'\n", func(level int) error {
			d, err := device.Open(device.Config{Kind: tv, Name: "box", Host: "127.0.0.9"})
			if err != nil {
				return err
			}
			s, err := d.Connect(t.Context(), device.PairNever)
			if err != nil {
				return err
			}
			return s.SetVolume(t.Context(), device.VolumeChange{To: level})
		}},
		{"speaker", "default = 'den'\n[tv.den]\nkind = 'dlna'\nhost = '127.0.0.8'\nspeaker = 'box'\n[speaker.box]\nkind = '" + speaker + "'\nhost = '127.0.0.9'\n", func(level int) error {
			s, err := device.OpenSpeaker(device.SpeakerConfig{Kind: speaker, Name: "box", Host: "127.0.0.9"})
			if err != nil {
				return err
			}
			return s.SetVolume(t.Context(), device.VolumeChange{To: level})
		}},
	} {
		setupBox(t, c.conf+"[volume_limits]\ntimezone = 'UTC'\n"+quiet(c.output))
		// 20 goes through, so what's refused is refused for the limit
		if err, sent := c.direct(20), heard.take(); err != nil || !slices.Equal(sent, []int{20}) {
			t.Errorf("%s: at the limit it was sent %v (%v)", c.output, sent, err)
		}
		if err, sent := c.direct(90), heard.take(); err == nil || len(sent) > 0 {
			t.Errorf("%s: past the limit it was sent %v (%v)", c.output, sent, err)
		}
		for _, words := range [][]string{{"vol", "90"}, {"vol", "up"}, {"tv", "vol", "90"}, {"tv", "vol", "up"}} {
			if words[0] == "tv" && c.output == "speaker" {
				continue // the TV's own volume: a real driver
			}
			runBeam(t, words...)
			for _, level := range heard.take() {
				if level > 20 {
					t.Errorf("%s: %q sent %d, past the limit of 20", c.output, words, level)
				}
			}
		}
	}
}
