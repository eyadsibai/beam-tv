//go:build linux

package linuxapp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/shared/dbus"
	"github.com/eyadsibai/rimokon/core/internal/shared/dbus/dbustest"
)

// docs/design.md's colours, as the phone remote uses them
const (
	celadon   = "#bcdccb"
	aubergine = "#3a1238"
	persimmon = "#ff5a36"
	mist      = "#f3faf5"
	night     = "#240a23"
	softDay   = "#5a3557"
	softNight = "#cdb9cc"
)

// desktop is the desktop's setting for light or dark, on a session bus of the test's own: the
// portal Qt asks (org.freedesktop.portal.Settings), and nothing else.
type desktop struct {
	t      *testing.T
	conn   *dbus.Conn
	scheme chan uint32 // holds the current one: 0 no preference, 1 dark, 2 light
}

const (
	noPreference = uint32(0)
	prefersDark  = uint32(1)
	prefersLight = uint32(2)
)

const appearance = "org.freedesktop.appearance"

func (s *smoke) withDesktop(scheme uint32) *desktop {
	s.t.Helper()
	contract.Need(s.t, dbustest.Daemon() != "", "no dbus-daemon, for a session bus of the test's own")
	bus := dbustest.Start(s.t, filepath.Join(s.home, "run/bus"), os.Getenv("RIMOKON_CONTRACT_STRICT") != "")
	conn, err := dbus.Dial(bus.Address)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { conn.Close() })
	d := &desktop{t: s.t, conn: conn, scheme: make(chan uint32, 1)}
	d.scheme <- scheme
	conn.Handle(func(m *dbus.Message) {
		if m.Type != dbus.TypeCall {
			return
		}
		now := <-d.scheme
		d.scheme <- now
		value := dbus.Variant{Sig: "u", Value: now}
		var err error
		switch {
		case m.Member == "ReadAll":
			err = conn.Reply(m, "a{sa{sv}}", map[string]map[string]dbus.Variant{appearance: {"color-scheme": value}})
		case (m.Member == "Read" || m.Member == "ReadOne") && len(m.Body) == 2 && m.Body[0] == appearance && m.Body[1] == "color-scheme":
			if m.Member == "Read" { // the old call wraps it twice
				value = dbus.Variant{Sig: "v", Value: value}
			}
			err = conn.Reply(m, "v", value)
		case m.Member == "Get": // the version of the file dialog, which Qt asks for too
			err = conn.Reply(m, "v", dbus.Variant{Sig: "u", Value: uint32(3)})
		default:
			err = conn.ReplyError(m, "org.freedesktop.DBus.Error.UnknownMethod", "not in this test's desktop")
		}
		if err != nil {
			s.t.Errorf("the desktop's answer to %s: %v", m.Member, err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := conn.RequestName(ctx, "org.freedesktop.portal.Desktop", 0); err != nil {
		s.t.Fatal(err)
	}
	s.env = append(s.env, "QT_QPA_PLATFORMTHEME=xdgdesktopportal")
	return d
}

// set changes the setting while the app is open, as the desktop's own switch does.
func (d *desktop) set(scheme uint32) {
	d.t.Helper()
	<-d.scheme
	d.scheme <- scheme
	if err := d.conn.Emit("/org/freedesktop/portal/desktop", "org.freedesktop.portal.Settings", "SettingChanged", "ssv",
		appearance, "color-scheme", dbus.Variant{Sig: "u", Value: scheme}); err != nil {
		d.t.Fatal(err)
	}
}

// colourProbe reads a window as it's painted: each text with its own colour and the ground
// under its middle (every shape painted before it, laid over the window's colour), and the
// colour of every shape. What a later, solid shape covers isn't seen, so it isn't told.
const colourProbe = `
    function testSet(window: string, name: string, value: string): void {   // window: remote, cast, or remote.pipe
      let at = window.split("."), owner = at[0] === "cast" ? casterLoader.item : remoteLoader.item
      for (let part of at.slice(1)) owner = owner[part]
      owner[name] = JSON.parse(value).is
    }
    function testColours(): string {
      var out = { texts: [], shapes: [] }
      function hex(c) { return String(Qt.rgba(c.r, c.g, c.b, 1)) }
      function over(c, a, ground) {
        return { r: c.r * a + ground.r * (1 - a), g: c.g * a + ground.g * (1 - a), b: c.b * a + ground.b * (1 - a) }
      }
      function look(name, win) {
        var painted = []
        function walk(item, opacity, off, power) {
          if (!item.visible) return
          opacity *= item.opacity; off = off || !item.enabled; power = power || item.mainAction === true
          var at = item.mapToItem(null, 0, 0), to = item.mapToItem(null, item.width, item.height)
          var box = { x: Math.min(at.x, to.x), y: Math.min(at.y, to.y), w: Math.abs(to.x - at.x), h: Math.abs(to.y - at.y) }
          if (item.color !== undefined && item.radius !== undefined && item.border !== undefined && box.w > 0 && box.h > 0) {
            painted.push({ box: box, color: item.color, alpha: item.color.a * opacity })
            if (item.color.a * opacity > 0) out.shapes.push({ window: name, color: hex(item.color), power: power })
            if (item.border.width > 0 && item.border.color.a * opacity > 0) out.shapes.push({ window: name, color: hex(item.border.color), power: power })
          } else if (typeof item.text === "string" && item.text !== "" && item.color !== undefined && item.font !== undefined && box.w > 0)
            painted.push({ box: box, color: item.color, alpha: item.color.a * opacity, text: item.text, off: off, power: power })
          var kids = Array.from(item.children)
          kids.map(function(k, i) { return { k: k, i: i } }).sort(function(a, b) { return a.k.z - b.k.z || a.i - b.i })
            .forEach(function(e) { walk(e.k, opacity, off, power) })
        }
        walk(win.contentItem, 1, false, false)
        painted.forEach(function(p, i) {
          if (p.text === undefined) return
          var x = p.box.x + p.box.w / 2, y = p.box.y + p.box.h / 2, ground = win.color, hidden = false
          painted.forEach(function(q, j) {
            if (q.text !== undefined || x < q.box.x || y < q.box.y || x > q.box.x + q.box.w || y > q.box.y + q.box.h) return
            if (j < i) ground = over(q.color, q.alpha, ground)
            else if (q.alpha > 0.99) hidden = true
          })
          if (!hidden) out.texts.push({ window: name, text: p.text, color: hex(over(p.color, p.alpha, ground)), ground: hex(ground), off: p.off, power: p.power })
        })
      }
      if (remoteLoader.item) look("remote", remoteLoader.item)
      if (casterLoader.item) look("cast", casterLoader.item)
      return JSON.stringify(out)
    }
    // What a pointer or a key does to a control: the ink on each state's tint
    function testTints(): string {
      var tints = { normal: Style.normalFillFor, hover: Style.hoverFillFor, selected: Style.selectedFillFor,
                    pressed: Style.pressedFillFor, focus: Style.focusFillFor, selection: Style.selectionFillFor }
      return JSON.stringify(Object.keys(tints).map(function(name) {
        var c = tints[name](Style.foreground, Style.accent), g = Style.background, i = Style.foreground
        return { text: name, color: String(i), ground: String(Qt.rgba(c.r * c.a + g.r * (1 - c.a), c.g * c.a + g.g * (1 - c.a), c.b * c.a + g.b * (1 - c.a), 1)) }
      }))
    }
`

func (s *smoke) withColourProbe() {
	s.t.Helper()
	s.withProbes()
	path := filepath.Join(s.app, "shell.qml")
	raw, err := os.ReadFile(path)
	if err != nil {
		s.t.Fatal(err)
	}
	const needle = "    function state(): string {"
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), needle, colourProbe+needle, 1)), 0600); err != nil {
		s.t.Fatal(err)
	}
}

type seenText struct {
	Window string `json:"window"`
	Text   string `json:"text"`
	Color  string `json:"color"`
	Ground string `json:"ground"`
	Off    bool   `json:"off"` // disabled: faint on purpose, and WCAG asks nothing of it
	Power  bool   `json:"power"`
}

type seenColours struct {
	Texts  []seenText `json:"texts"`
	Shapes []struct {
		Window string `json:"window"`
		Color  string `json:"color"`
		Power  bool   `json:"power"`
	} `json:"shapes"`
}

// colours is what's on the screen once it stopped changing (colours fade over).
func (s *smoke) colours() seenColours {
	s.t.Helper()
	var last string
	for range 40 {
		time.Sleep(250 * time.Millisecond)
		out, err := s.ipc("testColours")
		if err != nil {
			s.t.Fatalf("no colours: %v\n%s", err, s.log())
		}
		if out == last {
			var seen seenColours
			if err := json.Unmarshal([]byte(out), &seen); err != nil {
				s.t.Fatalf("%v in %s", err, out)
			}
			return seen
		}
		last = out
	}
	s.t.Fatal("the windows' colours never settled")
	return seenColours{}
}

func (s *smoke) set(window, name string, value any) {
	s.t.Helper()
	text, err := json.Marshal(map[string]any{"is": value}) // qs would take a bare [...] for a list of arguments
	if err != nil {
		s.t.Fatal(err)
	}
	s.call("testSet", window, name, string(text))
}

// contrast is WCAG's ratio of two colours, 1 to 21.
func contrast(t *testing.T, a, b string) float64 {
	t.Helper()
	luminance := func(c string) float64 {
		n, err := strconv.ParseUint(strings.TrimPrefix(c, "#"), 16, 32)
		if err != nil || len(c) != 7 {
			t.Fatalf("colour %q", c)
		}
		sum := 0.0
		for i, weight := range []float64{0.2126, 0.7152, 0.0722} {
			v := float64(n>>(16-8*i)&255) / 255
			if v <= 0.04045 {
				v /= 12.92
			} else {
				v = math.Pow((v+0.055)/1.055, 2.4)
			}
			sum += weight * v
		}
		return sum
	}
	x, y := luminance(a), luminance(b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

// isIcon is whether a text is only glyphs of the icon font (Unicode's private areas).
func isIcon(text string) bool {
	return !strings.ContainsFunc(text, func(r rune) bool { return r < 0xE000 || r > 0xF8FF && r < 0xF0000 })
}

// readable checks every text and icon on the screen on the ground it's painted on: 4.5 for
// text, 3 for icons.
func readable(t *testing.T, screen string, texts []seenText) {
	t.Helper()
	for _, x := range texts {
		want := 4.5
		if isIcon(x.Text) {
			want = 3
		}
		if got := contrast(t, x.Color, x.Ground); !x.Off && got < want {
			t.Errorf("%s, %s: %q is %s on %s, %.1f; want %.1f", screen, x.Window, x.Text, x.Color, x.Ground, got, want)
		}
	}
}

func TestContrast(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want string
	}{{"#000000", "#ffffff", "21.0"}, {aubergine, celadon, "10.8"}, {mist, night, "17.3"}, {aubergine, persimmon, "5.1"}} {
		if got := fmt.Sprintf("%.1f", contrast(t, tc.a, tc.b)); got != tc.want {
			t.Errorf("%s on %s: %s, docs/design.md says %s", tc.a, tc.b, got, tc.want)
		}
	}
	if !isIcon("\U000F0100") || !isIcon("\uf04b") || isIcon("OK") || isIcon("\U000F0100 12") {
		t.Error("icons and words mixed up")
	}
}

type look struct {
	name, ground, ink, soft, accent, onAccent string
}

var (
	byDay   = look{"by day", celadon, aubergine, softDay, aubergine, mist}
	atNight = look{"at night", night, mist, softNight, celadon, aubergine}
)

// Outside Omarchy the windows have docs/design.md's colours, light or dark as the desktop
// says, and change with it while they're open. Every screen is looked at in both.
func TestColoursFollowTheDesktop(t *testing.T) {
	s := newSmoke(t)
	s.withColourProbe()
	d := s.withDesktop(prefersLight)
	s.start("remote")
	onGround := func(what, ground string) {
		t.Helper()
		s.waitFor(what, func(state appState) bool { return state.Connected && !state.OmarchyTheme && state.Background == ground })
	}
	onGround("the day's colours", celadon)
	s.call("open", "cast")
	s.waitFor("both windows", func(state appState) bool { return len(state.Windows) == 2 })

	// shows: a text the screen must have, so that a screen that never came up is told
	both := func(screen, shows string) {
		t.Helper()
		for _, step := range []struct {
			scheme uint32
			look   look
		}{{prefersDark, atNight}, {prefersLight, byDay}} {
			d.set(step.scheme)
			onGround(step.look.name, step.look.ground)
			seen, name := s.colours(), screen+" "+step.look.name
			if !slices.ContainsFunc(seen.Texts, func(x seenText) bool { return strings.Contains(x.Text, shows) }) {
				t.Errorf("%s: no %q on it", name, shows)
			}
			readable(t, name, seen.Texts)
			if len(seen.Texts) < 10 {
				t.Errorf("%s: only %d texts found", name, len(seen.Texts))
			}
			for _, x := range seen.Texts {
				if x.Text == "living room" && x.Window == "remote" && x.Color != step.look.ink {
					t.Errorf("%s: the TV's name is %s, not %s", name, x.Color, step.look.ink)
				}
				if x.Text == "OK" && screen != "the keys" && (x.Color != step.look.onAccent || x.Ground != step.look.accent) {
					t.Errorf("%s: OK is %s on %s; want %s on %s", name, x.Color, x.Ground, step.look.onAccent, step.look.accent)
				}
				if x.Color == persimmon && !x.Power {
					t.Errorf("%s: %q is persimmon, which is for Power alone", name, x.Text)
				}
			}
			power := false
			for _, shape := range seen.Shapes {
				if shape.Color != persimmon {
					continue
				}
				power = power || shape.Power
				if !shape.Power {
					t.Errorf("%s, %s: a shape is persimmon, which is for Power alone", name, shape.Window)
				}
			}
			if !power {
				t.Errorf("%s: Power isn't persimmon", name)
			}
		}
	}
	both("the remote", "Touchpad")

	s.set("remote.pipe", "error", "the TV refused it")
	s.set("remote", "speed", 1.5)
	s.call("testHoldPad")
	both("an error, on the touchpad", "the TV refused it")
	s.set("remote", "padOn", false)
	s.set("remote.pipe", "error", "")

	s.set("remote.youtube", "ytQuery", "ferries")
	s.set("remote.youtube", "ytFailed", true)
	s.set("remote.youtube", "ytStatus", "no answer")
	both("a failed search", "no answer")
	s.set("remote.youtube", "ytFailed", false)
	s.set("remote.youtube", "ytStatus", "")
	s.set("remote.youtube", "ytResults", []map[string]any{{"id": "a", "title": "The Last Crossing", "channel": "Ferries", "duration": 61, "live": false},
		{"id": "b", "title": "The harbour", "channel": "Ferries", "duration": 0, "live": true}})
	both("search results", "The harbour")
	s.set("remote.youtube", "ytQuery", "")

	s.set("remote", "helpShown", true)
	both("the keys", "Keys")
	s.set("remote", "helpShown", false)

	s.set("remote", "tab", "cast")
	s.set("cast", "cs", map[string]any{"state": "error", "message": "it won't play", "title": "The Last Crossing", "index": 0, "position": 10, "duration": 60,
		"queue": []map[string]any{{"title": "The Last Crossing", "state": "error"}, {"title": "The harbour", "state": "waiting"}}})
	both("casting", "it won't play")
	s.set("remote", "tab", "remote")

	s.set("remote.pipe", "power", "Active Standby")
	both("the TV off", "Active Standby")
	s.set("remote.pipe", "power", "Active")

	s.call("request", `{"v":1,"id":"q","window":"remote","device":{"type":"tv","name":"bedroom"}}`)
	both("asked to switch", "Switch")
	s.call("answer", "q", "false")

	for _, step := range []struct {
		scheme uint32
		look   look
	}{{prefersLight, byDay}, {prefersDark, atNight}} {
		d.set(step.scheme)
		onGround(step.look.name, step.look.ground)
		out, err := s.ipc("testTints")
		var tints []seenText
		if err != nil || json.Unmarshal([]byte(out), &tints) != nil || len(tints) != 6 {
			t.Fatalf("tints %q: %v", out, err)
		}
		readable(t, "a control "+step.look.name, tints)
	}

	// The desktop stops saying: night
	d.set(prefersLight)
	onGround("day again", celadon)
	d.set(noPreference)
	onGround("night, when the desktop doesn't say", night)
	s.call("close")
	s.waitExit("i.ytimg.com") // the results' pictures, which no test fetches
}

// In Omarchy its theme is the look, whatever the desktop says of light and dark, and every
// colour is made from the theme's as it was before the app had its own two.
func TestColoursInOmarchyAreTheThemes(t *testing.T) {
	var looks []string
	for _, scheme := range []uint32{prefersLight, prefersDark} {
		s := newSmoke(t)
		s.withColourProbe()
		d := s.withDesktop(scheme)
		s.write(".local/state/omarchy/current/theme/colors.toml", "foreground = \"#c0caf5\"\nbackground = \"#1a1b26\"\naccent = \"#7aa2f7\"\nred = \"#f7768e\"\n", 0600)
		s.start("remote")
		s.waitFor("the theme", func(state appState) bool {
			return state.Connected && state.OmarchyTheme && state.Background == "#1a1b26"
		})
		d.set(prefersDark + prefersLight - scheme)
		seen := s.colours()
		texts := map[string]seenText{}
		var all []string
		for _, x := range seen.Texts {
			texts[x.Text] = x
			all = append(all, x.Text+" "+x.Color+" "+x.Ground)
		}
		// The accent on its own tint, over the round pad; and the quiet text, the foreground darkened by 1.55
		if ok := texts["OK"]; ok.Color != "#7aa2f7" || ok.Ground != "#313952" {
			t.Errorf("OK is %s on %s", ok.Color, ok.Ground)
		}
		if on := texts["TV on · Home"]; on.Color != "#7c829e" {
			t.Errorf("quiet text is %q", on.Color)
		}
		own := []string{celadon, aubergine, persimmon, mist, night, softDay, softNight}
		for _, shape := range seen.Shapes {
			all = append(all, shape.Color)
			if slices.Contains(own, shape.Color) {
				t.Errorf("%s in the theme's colours", shape.Color)
			}
		}
		looks = append(looks, strings.Join(all, "\n"))
		s.quit()
	}
	if looks[0] != looks[1] {
		t.Errorf("the desktop's light or dark changed Omarchy's look:\n%s\n\n%s", looks[0], looks[1])
	}
}
