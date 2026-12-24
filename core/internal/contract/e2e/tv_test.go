//go:build linux || darwin

package e2e

import (
	"bytes"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func (h *journey) turnOffAndSeeOff() {
	h.t.Helper()
	h.ok("off")
	h.waitTV("the TV to turn off", 30*time.Second, func(s lg.State) bool { return standby.MatchString(s.Power) })
	tv := h.status()
	want(h.t, tv.On, false)
	r := h.ok("status")
	if !tv.Reachable {
		contains(h.t, r.Err, "not reachable")
		contains(h.t, r.Err, "Is it on?")
		want(h.t, tv.Volume, (*int)(nil))
	} else {
		match(h.t, tv.Power, standby.String())
		contains(h.t, r.Out, "power:   "+tv.Power+"\n")
	}
	p := h.Start("tv", "pipe")
	if !tv.Reachable {
		h.Within(5*time.Second, "the pipe's first line", func() bool { return strings.Contains(p.Out(), "\n") })
		first, _, _ := strings.Cut(p.Out(), "\n")
		want(h.t, decode[map[string]any](h.t, first), map[string]any{"power": "off"})
	} else {
		h.Within(15*time.Second, "the pipe's standby power line", func() bool {
			for line := range strings.Lines(p.Out()) {
				var state map[string]any
				if json.Unmarshal([]byte(line), &state) == nil {
					if power, ok := state["power"].(string); ok {
						return standby.MatchString(power)
					}
				}
			}
			return false
		})
	}
	p.CloseInput()
	p.Wait()
}

func (h *journey) wakeAndSeeOn() {
	h.t.Helper()
	contains(h.t, h.ok("on").Out, "wake packet sent")
	contains(h.t, h.ok("wait-tv", "40").Out, "waiting for the TV")
	h.waitTV("the TV to come on", 40*time.Second, func(s lg.State) bool { return !standby.MatchString(s.Power) })
	tv := h.status()
	want(h.t, tv.Reachable, true)
	want(h.t, tv.On, true)
	want(h.t, tv.Power, "Active")
	contains(h.t, h.ok("status").Out, "power:   Active")
}

func TestPowerOffThenStatusAndPipeSayOff(t *testing.T) {
	h := newJourney(t, false)
	h.turnOffAndSeeOff()
	want(t, h.tv.State().Power, "off")
	h.setTV(map[string]any{"power": "on"})
}

func TestPowerOffWithQuickStartIsStandby(t *testing.T) {
	wol := !contract.OneLoopback()
	h := newJourney(t, wol)
	h.setTV(map[string]any{"quick_start": true})
	h.turnOffAndSeeOff()
	want(t, h.tv.State().Power, "Active Standby")
	want(t, h.status().Reachable, true)
	if wol {
		h.wakeAndSeeOn()
	} else {
		h.setTV(map[string]any{"power": "Active"})
	}
}

func TestPowerOnWithWakeOnLAN(t *testing.T) {
	h := newJourney(t, true)
	h.turnOffAndSeeOff()
	h.wakeAndSeeOn()
}

func TestVolumeUpDownSet(t *testing.T) {
	h := newJourney(t, false)
	v0 := h.tv.State().Volume
	base := min(max(v0, 2), 98)
	if base != v0 {
		h.ok("vol", strconv.Itoa(base))
	}
	for _, step := range []struct {
		arg   string
		value int
	}{{"up", base + 1}, {"down", base}, {strconv.Itoa(base + 2), base + 2}} {
		h.ok("vol", step.arg)
		h.Until("the volume to change", func() bool { return h.tv.State().Volume == step.value })
	}
	fields := strings.Fields(h.ok("vol").Out)
	if len(fields) < 2 {
		t.Fatalf("volume output: %v", fields)
	}
	want(t, fields[:2], []string{"volume:", strconv.Itoa(base + 2)})
	vol := base + 2
	want(t, h.status().Volume, &vol)
	h.ok("vol", strconv.Itoa(v0))
	h.Until("the volume to be back", func() bool { return h.tv.State().Volume == v0 })
}

func TestMuteAndUnmute(t *testing.T) {
	h := newJourney(t, false)
	muted := h.tv.State().Muted
	h.ok("mute")
	h.Until("mute", func() bool { return h.tv.State().Muted })
	contains(t, h.ok("vol").Out, "(muted)")
	m := true
	want(t, h.status().Muted, &m)
	h.ok("unmute")
	h.Until("unmute", func() bool { return !h.tv.State().Muted })
	notContains(t, h.ok("vol").Out, "muted")
	if muted {
		h.ok("mute")
	}
}

func TestSleepTimerSetAndCancel(t *testing.T) {
	h := newJourney(t, false)
	match(t, h.ok("tv", "off", "--in", "45m").Out, `^living turns off in 45 min`)
	match(t, h.ok("status").Out, `\nsleep: +off in 4[45] min\n`)
	sleep := h.status().SleepIn
	if sleep == nil || *sleep < 2600 || *sleep > 2700 {
		t.Fatalf("sleep_in: %v", sleep)
	}
	want(t, h.ok("tv", "off", "--cancel").Out, "cancelled living's sleep timer\n")
	notContains(t, h.ok("status").Out, "sleep:")
	want(t, h.status().SleepIn, (*int)(nil))
	want(t, standby.MatchString(h.tv.State().Power), false)
}

func TestSleepTimerTurnsTheTVOff(t *testing.T) {
	h := newJourney(t, false)
	h.ok("tv", "off", "--in", "2s")
	h.waitTV("the sleep timer to turn the TV off", 30*time.Second, func(s lg.State) bool { return standby.MatchString(s.Power) })
	h.Until("the timer's record to go", func() bool { return h.status().SleepIn == nil })
	h.setTV(map[string]any{"power": "on"})
}

func TestInputsListSwitchAndBack(t *testing.T) {
	h := newJourney(t, false)
	before := h.tv.State().App
	list := h.ok("tv", "input").Out
	var inputs []string
	for _, m := range regexp.MustCompile(`(?m)^(HDMI_\d)\b`).FindAllStringSubmatch(list, -1) {
		inputs = append(inputs, m[1])
	}
	want(t, inputs, []string{"HDMI_1", "HDMI_2", "HDMI_3", "HDMI_4"})
	contains(t, list, "HDMI_3       HDMI 3   (nothing connected)")
	var plugged []string
	for line := range strings.Lines(list) {
		if !strings.Contains(line, "nothing connected") {
			if m := regexp.MustCompile(`^(HDMI_\d)\b`).FindStringSubmatch(line); m != nil {
				plugged = append(plugged, m[1])
			}
		}
	}
	target := ""
	for _, name := range append(plugged, inputs...) {
		if "com.webos.app."+strings.ToLower(strings.ReplaceAll(name, "_", "")) != before {
			target = name
			break
		}
	}
	if target == "" {
		t.Fatal("no other HDMI input")
	}
	n := strings.TrimPrefix(target, "HDMI_")
	app := "com.webos.app.hdmi" + n
	match(t, h.ok("tv", "input", n).Out, "^switched to "+target)
	h.Until(target+" on screen", func() bool { return h.tv.State().App == app })
	want(t, h.status().App, app)
	if strings.HasPrefix(before, "com.webos.app.hdmi") {
		h.ok("tv", "input", strings.TrimPrefix(before, "com.webos.app.hdmi"))
	} else {
		h.ok("tv", "app", before)
	}
	h.Until("what was on before", func() bool { return h.tv.State().App == before })
}

func TestAppsListOpenAndClose(t *testing.T) {
	h := newJourney(t, false)
	before := h.tv.State().App
	apps := map[string]string{}
	for _, a := range decode[[]struct{ ID, Name string }](t, h.ok("tv", "apps", "--json").Out) {
		apps[a.ID] = a.Name
	}
	if _, ok := apps[youtube]; !ok {
		t.Fatal("YouTube absent from app list")
	}
	name := apps[browser]
	if name == "" {
		t.Fatal("browser absent from app list")
	}
	contains(t, h.ok("tv", "apps").Out, name)
	h.ok("apps")
	want(t, h.ok("tv", "app", browser).Out, "launched "+name+"\n")
	h.Until("browser on screen", func() bool { return h.tv.State().App == browser })
	want(t, h.status().App, browser)
	launches := h.tv.State().Launches
	if len(launches) == 0 {
		t.Fatal("no launches")
	}
	want(t, launches[len(launches)-1].ID, browser)
	match(t, h.ok("tv", "close", browser).Out, "^"+regexp.QuoteMeta("closed "+name+"\n"))
	h.Until("what was on before", func() bool { return h.tv.State().App == before })
}

func TestKeyPresses(t *testing.T) {
	h := newJourney(t, false)
	keys := []string{"RIGHT", "LEFT", "UP", "DOWN"}
	h.ok(append([]string{"tv", "key"}, keys...)...)
	h.Until("the arrows", func() bool { return slices.Equal(h.tv.State().Keys, keys) })
	h.ok("tv", "key", "HOME")
	h.Until("the launcher", func() bool { return h.tv.State().App == homeApp })
	h.ok("tv", "key", "BACK")
	h.Until("HOME and BACK", func() bool {
		got := h.tv.State().Keys
		return len(got) >= 2 && slices.Equal(got[len(got)-2:], []string{"HOME", "BACK"})
	})
}

func TestRemoteInATerminal(t *testing.T) {
	h := newJourney(t, false)
	r := h.Beam("tv", "remote")
	want(t, r.Code, 1)
	contains(t, r.Err, "remote needs a terminal")
	p := h.Terminal("tv", "remote")
	p.WaitFor("remote keys")
	var sent []string
	for _, k := range []struct{ key, name string }{{"\x1b[C", "RIGHT"}, {"\x1b[D", "LEFT"}, {"\x1b[A", "UP"}, {"\x1b[B", "DOWN"}} {
		p.Type(k.key)
		sent = append(sent, k.name)
		h.Until(k.name+" pressed", func() bool { return slices.Equal(h.tv.State().Keys, sent) })
	}
	p.Type("q")
	r = p.Wait()
	want(t, r.Code, 0)
	contains(t, p.Screen(), "q quit")
}

func TestTypeIntoATextField(t *testing.T) {
	h := newJourney(t, false)
	contains(t, h.Beam("tv", "type", "x").Err, "warning")
	h.setTV(map[string]any{"keyboard": true, "text": ""})
	h.ok("tv", "type", "hello e2e")
	h.Until("the text on the TV", func() bool { return h.tv.State().Text == "hello e2e" })
	h.ok("tv", "type", "--enter", "!")
	h.Until("the text and Enter", func() bool {
		s := h.tv.State()
		return s.Text == "hello e2e!" && len(s.Keys) > 0 && s.Keys[len(s.Keys)-1] == "ENTER"
	})
}

func TestNotify(t *testing.T) {
	h := newJourney(t, false)
	h.ok("tv", "notify", "beam e2e test")
	want(t, h.tv.State().Toasts, []string{"beam e2e test"})
}

func pngSize(t *testing.T, path string) (int, int) {
	t.Helper()
	config, err := png.DecodeConfig(bytes.NewReader(readFile(t, path)))
	must(t, err)
	return config.Width, config.Height
}
func TestScreenshot(t *testing.T) {
	h := newJourney(t, false)
	path := h.Path("shot.png")
	contains(t, h.ok("tv", "shot", path).Out, path)
	w, height := pngSize(t, path)
	want(t, []int{w, height}, []int{960, 540})
	want(t, h.tv.State().Shots, 1)
	lines := strings.Split(strings.TrimSpace(h.ok("tv", "shot").Out), "\n")
	saved := lines[len(lines)-1]
	rel, err := filepath.Rel(h.Path("Pictures"), saved)
	must(t, err)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		t.Fatalf("%s is not under pictures", saved)
	}
	pngSize(t, saved)
}

func TestYouTube(t *testing.T) {
	t.Skip("not on the simulator: rimokon tv youtube goes through DIAL and YouTube's own servers on the internet; the simulator has neither, and these tests don't reach the internet")
}

func TestYouTubeSearchOnTV(t *testing.T) {
	h := newJourney(t, false)
	before := h.tv.State().App
	want(t, h.ok("youtube", "search", "--on-tv", "nature documentary").Out, "the results are on the TV: pick one with the arrows\n")
	h.waitTV("YouTube on screen", 30*time.Second, func(s lg.State) bool { return s.App == youtube })
	want(t, h.tv.State().YouTubeSearch, "nature documentary")
	h.ok("tv", "close", "youtube")
	h.waitTV("what was on before", 30*time.Second, func(s lg.State) bool { return s.App == before })
}

func TestCloseYouTubeAPhoneCastTo(t *testing.T) {
	h := newJourney(t, false)
	before := h.tv.State().App
	h.ok("tv", "app", "youtube")
	h.Until("YouTube on screen", func() bool { return h.tv.State().App == youtube })
	response, err := direct.Post(localURL(h.tv.Host(), 36866, "/apps/YouTube"), "text/plain", bytes.NewReader(nil))
	must(t, err)
	defer response.Body.Close()
	_, err = io.Copy(io.Discard, response.Body)
	must(t, err)
	want(t, response.StatusCode, http.StatusCreated)
	back := before
	if back == liveTV {
		back = "Live TV"
	}
	want(t, h.ok("tv", "close", "youtube").Out, "closed YouTube\nback to "+back+"\n")
	h.Until("what was on before", func() bool { return h.tv.State().App == before })
	want(t, h.tv.State().DIAL.Log, []string{"POST", "DELETE"})
}

func TestDeviceFirstTBeamTVAndUse(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	h := newJourney(t, false)
	bed := startTV(t, false, false)
	h.writeConfig("", "[tv.bedroom]\nkind = 'lg'\nhost = '"+bed.Host()+"'")
	noProxy := strings.Join([]string{"127.0.0.1", "localhost", h.tv.Host(), bed.Host()}, ",")
	h.Home = h.With("NO_PROXY="+noProxy, "no_proxy="+noProxy)
	h.ok("-t", "bedroom", "tv", "pair")
	vols := func() []int { return []int{h.tv.State().Volume, bed.State().Volume} }
	h.ok("bedroom", "vol", "20")
	want(t, vols(), []int{12, 20})
	h.ok("bed", "vol", "21")
	want(t, vols(), []int{12, 21})
	h.ok("-t", "bedroom", "vol", "22")
	want(t, vols(), []int{12, 22})
	r := h.With("BEAM_TV=bedroom").Beam("vol", "23")
	want(t, r.Code, 0)
	want(t, vols(), []int{12, 23})
	h.ok("bed", "mute")
	want(t, []bool{h.tv.State().Muted, bed.State().Muted}, []bool{false, true})
	contains(t, h.ok("bedroom", "status").Out, "volume:  23 (muted)")
	want(t, h.ok("use", "bedroom").Out, "commands now go to bedroom\n")
	h.ok("vol", "24")
	want(t, vols(), []int{12, 24})
	contains(t, strings.ReplaceAll(h.ok("tvs").Out, "*  ", "* "), "* bedroom")
	want(t, h.ok("use", "living").Out, "commands now go to living\n")
	h.ok("vol", "13")
	want(t, vols(), []int{13, 24})
	r = h.Beam("-t", "kitchen", "vol")
	want(t, r.Code, 2)
	contains(t, r.Err, "no TV called 'kitchen'")
}

func TestDevmodeStatusIsReadOnly(t *testing.T) {
	h := newJourney(t, false)
	path := h.Path("config/beam/keys/living.lg-devmode-token")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	r := h.Beam("devmode", "status")
	want(t, r.Code, 1)
	contains(t, r.Err, "no Developer Mode token saved")
	h.File("config/beam/keys/living.lg-devmode-token", "e2eSessionToken0123\n", 0o600)
	h.setTV(map[string]any{"devmode_token": "e2eSessionToken0123"})
	before := readFile(t, path)
	r = h.ok("devmode", "status")
	match(t, r.Out, `^Developer Mode session: .* remaining\n`)
	want(t, readFile(t, path), before)
	want(t, r.Out, "Developer Mode session: 512:00:00 remaining\n")
	want(t, h.tv.State().DevMode, lg.DevModeState{Checks: 1, Resets: 0})
}

func TestRealTVMode(t *testing.T) {
	t.Skip("real-TV mode is off: it runs only with RIMOKON_E2E_REAL=1 and RIMOKON_E2E_HOST=<the TV's address> both set (never in CI); these runs used the simulator")
}
