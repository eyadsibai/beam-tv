package cli

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/kindtable"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/denonavr"
)

// answering is a TV that answers with this status. With refused, it isn't connected to at all.
type answering struct {
	bareTV
	info         device.Info
	status       device.Status
	err, refused error
}

func (s answering) Status(context.Context) (device.Status, error) { return s.status, s.err }
func (s answering) ConnectedEndpoint() string                     { return s.status.Endpoint }

type answeringDriver struct{ tv answering }

func (d answeringDriver) Info() device.Info { return d.tv.info }
func (d answeringDriver) Connect(context.Context, device.PairMode) (device.Session, error) {
	if d.tv.refused != nil {
		return nil, d.tv.refused
	}
	return d.tv, nil
}

// visibleEnds marks a space at the end of a line, which the recorded files would lose.
func visibleEnds(s string) string {
	return regexp.MustCompile(`(?m) +$`).ReplaceAllString(s, "$0|")
}

// statusBoth is beam status and beam status --json for this TV: with what went wrong and the exit codes.
func statusBoth(c command, tv *config.Dict, flags ...bool) (text, js string) {
	var out, errs bytes.Buffer
	b := *c.beam
	b.stdout, b.stderr = &out, &errs
	c.beam = &b
	code := c.status(context.Background())
	text = fmt.Sprintf("%s%sexit %d", out.String(), errs.String(), code)
	out.Reset()
	errs.Reset()
	code = c.statusJSON(context.Background(), tv, len(flags) > 0 && flags[0], len(flags) > 1 && flags[1])
	return visibleEnds(text), visibleEnds(fmt.Sprintf("%s%sexit %d", out.String(), errs.String(), code))
}

// Both forms of the status, for whatever a TV of each kind may answer: recorded in testdata before
// the JSON stopped being read back from the printed lines (#793), and the same since.
// RIMOKON_GOLDEN=write records them again. (What a kind can do is in kinds/abilities.jsonl, and is left out here.)
func TestStatusOfWhateverATVAnswers(t *testing.T) {
	volume := func(level int, known, muted bool) device.Volume {
		return device.Volume{Level: level, Known: known, Muted: muted}
	}
	all := device.Answered{Power: true, App: true, Volume: true}
	full := device.Status{Name: "Den TV", Power: "Active", App: "netflix", Input: "HDMI 1", Volume: volume(20, true, false), Answered: all}
	with := func(change func(*device.Status)) device.Status {
		st := full
		change(&st)
		return st
	}
	playing := func(p device.Playing) device.Status {
		return with(func(st *device.Status) { st.Playing = &p })
	}
	off := device.Errorf(device.ErrOff, "the TV is off")
	broke := device.Errorf(device.ErrUnreachable, "the TV stopped answering")
	table := kindtable.New(recordedKinds...)
	for _, kind := range recordedKinds {
		named := kind
		if kind == "unknown" {
			named = "toaster"
		}
		for _, c := range []struct {
			what         string
			status       device.Status
			err, refused error
		}{
			{what: "everything", status: full},
			{what: "muted", status: with(func(st *device.Status) { st.Volume.Muted = true })},
			{what: "at 0", status: with(func(st *device.Status) { st.Volume.Level = 0 })},
			{what: "no level", status: with(func(st *device.Status) { st.Volume = volume(0, false, false) })},
			{what: "no level, muted", status: with(func(st *device.Status) { st.Volume = volume(0, false, true) })},
			{what: "a level below 0", status: with(func(st *device.Status) { st.Volume.Level = -1 })},
			{what: "muted, but it didn't answer about the volume", status: with(func(st *device.Status) { st.Volume.Muted, st.Answered.Volume = true, false })},
			{what: "answered with nothing", status: device.Status{Answered: all}},
			{what: "nothing answered", status: with(func(st *device.Status) { st.Answered = device.Answered{} })},
			{what: "only its power", status: device.Status{Power: "Active", Answered: device.Answered{Power: true}}, err: broke},
			{what: "only its app", status: device.Status{App: "netflix", Answered: device.Answered{App: true}}, err: broke},
			{what: "only its volume", status: device.Status{Volume: volume(5, true, true), Answered: device.Answered{Volume: true}}, err: broke},
			{what: "a status that failed at once", err: broke},
			{what: "standby, said as a failure", status: device.Status{Name: "Den TV", Power: "standby", Answered: device.Answered{Power: true}}, err: off},
			{what: "standby", status: with(func(st *device.Status) { st.Power = "Active Standby" })},
			{what: "Screen Off", status: with(func(st *device.Status) { st.Power = "Screen Off" })},
			{what: "spaces around", status: with(func(st *device.Status) { st.Name, st.Power, st.App = "  Den TV  ", " Active ", " netflix " })},
			{what: "colons inside", status: with(func(st *device.Status) { st.Name, st.App = "tv: power: off", "app: x" })},
			{what: "a second line", status: with(func(st *device.Status) { st.Name, st.App = "Den\nTV", "netflix\nmore" })},
			{what: "not paired, but it answers", status: with(func(st *device.Status) { st.NotPaired = true })},
			{what: "plays", status: playing(device.Playing{App: "Plex", Title: "Film", Channel: "One", State: "playing", Position: time.Hour + 2*time.Minute + 3*time.Second, Duration: 2 * time.Hour})},
			{what: "plays, with no title or channel", status: playing(device.Playing{App: "Plex", State: "paused", Position: 1500 * time.Millisecond})},
			{what: "plays, and says little", status: playing(device.Playing{})},
			{what: "plays, spaces around", status: playing(device.Playing{Title: " Film ", Channel: " ", State: " paused ", Position: time.Minute})},
			{what: "plays, before its start", status: playing(device.Playing{Title: "Live", State: "playing", Position: -time.Minute - 5*time.Second})},
			{what: "plays, a moment before its start", status: playing(device.Playing{Title: "Live", State: "playing", Position: -time.Millisecond})},
			{what: "plays, two seconds before its start", status: playing(device.Playing{Title: "Live", State: "playing", Position: -2 * time.Second})},
			{what: "plays, with nothing else answered", status: device.Status{Playing: &device.Playing{Title: "Film", State: "playing"}}, err: broke},
			{what: "unreachable", refused: device.Errorf(device.ErrUnreachable, "the TV doesn't answer")},
			{what: "never paired", refused: device.Errorf(device.ErrNotPaired, "not paired")},
			{what: "a busy adapter", refused: device.Errorf(device.ErrBusy, "the adapter is busy")},
		} {
			setupBox(t, "default = 'box'\n[tv.box]\nkind = '"+named+"'\nhost = '127.0.0.9'\n")
			settings, err := config.Settings()
			if err != nil {
				t.Fatal(err)
			}
			drv := answeringDriver{answering{info: device.Info{Kind: named, Name: "box", Host: "127.0.0.9"}, status: c.status, err: c.err, refused: c.refused}}
			text, js := statusBoth(command{beam: &beam{settings: settings}, drv: drv, tv: "box", kind: named}, parseTVConfig(t))
			_, js, _ = strings.Cut(js, "\"tv\": {\n")
			js, _, _ = strings.Cut(js, "\n  },")
			js = regexp.MustCompile(`(?m)^ *"(can_\w+|kind_name)": .*\n`).ReplaceAllString(js+"\n", "")
			table.Add(kind, named, c.what, text)
			table.Add(kind, named, c.what+", --json", js)
		}
	}
	table.Hold(t, filepath.Join("testdata", "status", "answers.txt"))
}

// Both forms of the status whole, for what's set up and picked: the saved default isn't always the TV
// reported on, and there may be none.
func TestStatusOfWhatIsSetUp(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("recorded on Linux")
	}
	avr, err := denonavr.Start(denonavr.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer avr.Close()
	denon := func(port int) string {
		return fmt.Sprintf("[speaker.hall]\nkind = 'denon-avr'\nhost = '127.0.0.1'\nport = %d\n", port)
	}
	const (
		two  = "default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n[tv.den]\nkind = 'roku'\nhost = '127.0.0.8'\nspeaker = 'hall'\n"
		none = "no default, "
	)
	answers := device.Status{Name: "Den TV", Power: "Active", App: "com.webos.app.hdmi2", Volume: device.Volume{Level: 20, Known: true, Muted: true},
		Answered: device.Answered{Power: true, App: true, Volume: true}, Endpoint: "127.0.0.9:3001"}
	table := kindtable.New("whatever is set up")
	for _, c := range []struct {
		what, conf, tv, speaker, given string
	}{
		{what: "the default", conf: two + denon(avr.Port()), tv: "living"},
		{what: "another than the default, with a receiver", conf: two + denon(avr.Port()), tv: "den", speaker: "hall"},
		{what: "another than the default, with a receiver that's gone", conf: two + denon(1), tv: "den", speaker: "hall"},
		{what: none + "the first", conf: strings.TrimPrefix(two, "default = 'living'\n") + denon(1), tv: "living"},
		{what: "a default that isn't there", conf: strings.Replace(two, "'living'\n", "'gone'\n", 1) + denon(1), tv: "living"},
		{what: "a TV by its address, and none set up", given: "127.0.0.9"},
		{what: "a TV by its address, and only a receiver set up", conf: denon(avr.Port()), speaker: "hall", given: "127.0.0.9"},
		{what: "only a receiver", conf: denon(avr.Port()), speaker: "hall"},
		{what: "nothing at all"},
	} {
		setupBox(t, c.conf)
		t.Setenv("LGTV_HOST", c.given)
		settings, err := config.Settings()
		if err != nil {
			t.Fatal(err)
		}
		_, tvs := config.TVs(settings)
		_, speakers := config.Speakers(settings)
		tv, kind := tvs[c.tv], "lg"
		if tv != nil {
			kind = tv.Value("kind")
		}
		drv := answeringDriver{answering{info: device.Info{Kind: kind, Name: c.tv, Host: "127.0.0.9"}, status: answers}}
		if c.tv == "" && c.given == "" {
			drv.tv.refused = device.Errorf(device.ErrCantDo, "no TV is set up")
		}
		text, js := statusBoth(command{beam: &beam{settings: settings}, drv: drv, tv: c.tv, kind: kind, spk: speakers[c.speaker]}, tv, true, true)
		table.Add("whatever is set up", "whatever is set up", c.what, text)
		table.Add("whatever is set up", "whatever is set up", c.what+", --json", js)
	}
	table.Hold(t, filepath.Join("testdata", "status", "setup.txt"))
}

// What a TV calls itself or what it plays can't pass for another of its answers, however it's written.
func TestStatusJSONIsntReadFromTheLines(t *testing.T) {
	setupBox(t, "")
	st := device.Status{Name: "Den\npower: off\nvolume: 99", Power: "Active", Answered: device.Answered{Power: true}}
	_, js := statusBoth(command{beam: &beam{settings: config.NewDict()}, drv: answeringDriver{answering{status: st}}, tv: "box", kind: "lg"}, nil)
	for _, want := range []string{`"name": "Den",`, `"power": "Active",`, `"on": true,`, `"volume": null,`} {
		if !strings.Contains(js, want) {
			t.Errorf("no %s in %s", want, js)
		}
	}
}
