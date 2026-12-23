//go:build linux || darwin

// Package status is beam's contract on what the remotes ask it for: beam status --json for
// whatever is set up, the sleep timer (beam tv off --in and --cancel), the favourite apps
// (beam apps) and the videos (beam videos). The Omarchy bar, the Mac app, beam web and the
// MCP server all draw their remote from beam status --json and beam apps --json, the caster
// lists beam videos, and each sets the timer. Each kind of TV's own half of the status is in
// its own suite (contract/lg, contract/samsung, ...).
package status

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const (
	config  = "config/beam/config.toml"
	scenes  = "config/beam/scenes"
	learned = "state/beam/learned"
	log     = "state/beam/beam.log"
	sleeps  = "run/beam-sleep"
)

// others are TVs and speakers besides living, that nothing answers at.
const others = `tv.box.kind = "dlna"
tv.box.host = "127.0.0.40"
tv.kitchen.kind = "chromecast"
tv.kitchen.host = "127.0.0.45"
speaker.arc.kind = "sonos"
speaker.arc.host = "127.0.0.50"
speaker.den.kind = "heos"
speaker.den.host = "127.0.0.51"
speaker.den.pid = "5"
`

// deviceTools are what a TV or a speaker is reached with: none of these commands runs one
// (the harness's own tripwires have the old TV tools).
var deviceTools = []string{"cast", "dlna", "tv-screen", "sonos", "uv", "cec-client", "adb", "avahi-resolve"}

// to is changes to the simulator (lg.Sim.Set says what there is).
type to = map[string]any

// home is a scratch home with beam installed, with the device tools replaced by tripwires.
type home struct {
	*contract.Home
	t    *testing.T
	sim  *contract.Sim // living, or nil
	host string
}

// newHome is a home with nothing set up, in UTC.
func newHome(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t).With("TZ=UTC", "LC_ALL=C.UTF-8"), t: t}
	for _, tool := range deviceTools {
		h.Stub(tool, `echo "`+tool+` $*" >>'`+h.Path("device-runs")+`'; exit 99`)
	}
	t.Cleanup(func() {
		if ran := h.lines("device-runs"); len(ran) > 0 {
			t.Errorf("a command ran a device's tool: %q", ran)
		}
	})
	return h
}

// newTV is a home whose current TV, living, is an LG simulator of its own, paired.
func newTV(t *testing.T) *home {
	t.Helper()
	h := newHome(t)
	h.sim = contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	h.host = h.sim.Host()
	h.config("", "")
	r := h.Beam("tv", "status") // pairs
	if r.Code != 0 {
		t.Fatalf("beam tv status, to pair: exit %d, %q", r.Code, r.Err)
	}
	h.remove(log)
	return h
}

// config is the config: living, the simulator (with fields on its line), and more lines.
func (h *home) config(more, fields string) {
	h.t.Helper()
	h.write("default = 'living'\ntv.living.kind = 'lg'\ntv.living.host = '" + h.host + "'\n" + fields + more)
}

func (h *home) write(text string) {
	h.t.Helper()
	h.File(config, text, 0o600)
}

func (h *home) with(env ...string) *home {
	with := *h
	with.Home = h.With(env...)
	return &with
}

// off is whether living is off.
func (h *home) off() bool {
	h.t.Helper()
	var s lg.State
	h.sim.State(&s)
	return s.Power == "off"
}

func (h *home) untilOff() {
	h.t.Helper()
	h.Until("the TV to turn off", h.off)
}

func (h *home) read(name string) string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path(name))
	must(h.t, err)
	return string(b)
}

// lines is a file's lines; none when there's no file.
func (h *home) lines(name string) []string {
	b, err := os.ReadFile(h.Path(name))
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func (h *home) exists(name string) bool {
	_, err := os.Stat(h.Path(name))
	return err == nil
}

func (h *home) remove(name string) {
	h.t.Helper()
	if err := os.Remove(h.Path(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		h.t.Fatal(err)
	}
}

func (h *home) mkdir(name string) {
	h.t.Helper()
	must(h.t, os.MkdirAll(h.Path(name), 0o700))
}

func (h *home) scene(name, text string) {
	h.t.Helper()
	h.mkdir(scenes)
	h.File(filepath.Join(scenes, name), text, 0o600)
}

func must(t *testing.T, err error) {
	if err != nil {
		t.Helper()
		t.Fatal(err)
	}
}

// decode is JSON text as Go has it: objects as maps, numbers as float64.
func decode(t *testing.T, text string) (v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("not JSON (%v): %q", err, text)
	}
	return v
}

// pyJSON is JSON text again as Python's json.dumps(ensure_ascii=False) writes it, its
// objects' keys in the order they came: with indent, indent=2.
func pyJSON(t *testing.T, text string, indent bool) string {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var b strings.Builder
	if err := pyValue(dec, &b, indent, 0); err != nil {
		t.Fatalf("not JSON (%v): %q", err, text)
	}
	if _, err := dec.Token(); err != io.EOF {
		t.Fatalf("more than one JSON value: %q", text)
	}
	return b.String()
}

func pyValue(dec *json.Decoder, b *strings.Builder, indent bool, depth int) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch v := tok.(type) {
	case json.Delim:
		closing := map[json.Delim]string{'{': "}", '[': "]"}[v]
		b.WriteString(v.String())
		n := 0
		for ; dec.More(); n++ {
			if n > 0 {
				b.WriteString(map[bool]string{true: ",", false: ", "}[indent])
			}
			if indent {
				b.WriteString("\n" + strings.Repeat("  ", depth+1))
			}
			if v == '{' {
				key, err := dec.Token()
				if err != nil {
					return err
				}
				b.WriteString(pyString(key.(string)) + ": ")
			}
			if err := pyValue(dec, b, indent, depth+1); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return err
		}
		if indent && n > 0 {
			b.WriteString("\n" + strings.Repeat("  ", depth))
		}
		b.WriteString(closing)
	case string:
		b.WriteString(pyString(v))
	case json.Number:
		b.WriteString(v.String())
	case bool:
		b.WriteString(fmt.Sprint(v))
	case nil:
		b.WriteString("null")
	}
	return nil
}

// pyString is a string as Python's json.dumps(ensure_ascii=False) quotes it.
func pyString(s string) string {
	var b bytes.Buffer
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// keys is a JSON object's keys, in the order they came.
func keys(t *testing.T, text string) []string {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(text))
	var got []string
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		t.Fatalf("not a JSON object: %q", text)
	}
	for dec.More() {
		k, err := dec.Token()
		must(t, err)
		got = append(got, k.(string))
		var skip json.RawMessage
		must(t, dec.Decode(&skip))
	}
	return got
}
