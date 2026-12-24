package androidemulator

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func pipeEvent(out string, pred func(map[string]any) bool) (bool, error) {
	matched := false
	for {
		line, rest, complete := strings.Cut(out, "\n")
		if !complete {
			return matched, nil
		}
		out = rest
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			return false, err
		}
		if event == nil {
			return false, fmt.Errorf("pipe event is not a JSON object")
		}
		matched = matched || pred(event)
	}
}

func TestAndroidSDKEmulator(t *testing.T) {
	e := newEmulator(t)
	e.paired()
	t.Run("status", func(t *testing.T) {
		e := *e
		e.t = t
		out := e.command("status").ok(t)
		for _, pattern := range []string{`(?m)^tv: +.+$`, `(?m)^power: +Active$`, `(?m)^app: +([\w.]+|\?)$`, `(?m)^volume: +\d+`} {
			if !regexp.MustCompile(pattern).MatchString(out) {
				t.Errorf("status lacks %s", pattern)
			}
		}
	})
	t.Run("keys and activities", func(t *testing.T) {
		e := *e
		e.t = t
		e.openSettings()
		var before focusIdentity
		e.wait("focused Settings view", 20*time.Second, func() bool { f, ok := e.focused(); before = f; return ok })
		e.command("key", "DOWN").ok(t)
		e.wait("focus to move", 20*time.Second, func() bool { f, ok := e.focused(); return ok && f != before })
		e.command("key", "UP").ok(t)
		e.wait("focus to return", 20*time.Second, func() bool { f, ok := e.focused(); return ok && f == before })
		e.command("key", "BACK").ok(t)
		e.wait("BACK leaves Settings", 20*time.Second, func() bool { p := e.resumed(); return p != "" && p != settings })
		e.openSettings()
		e.command("key", "HOME").ok(t)
		e.wait("HOME leaves Settings", 20*time.Second, func() bool { p := e.resumed(); return p != "" && p != settings })
	})
	t.Run("launch installed app", func(t *testing.T) {
		e := *e
		e.t = t
		if !installedPackage(e.shell("pm list packages "+youtube), youtube) {
			t.Skip("YouTube not installed in image")
		}
		if !waitUntil(45*time.Second, func() bool {
			return strings.Contains(e.shell("pm resolve-activity --brief -a android.intent.action.VIEW -d 'market://launch?id="+youtube+"'"), "com.android.vending/")
		}) {
			t.Skip("Play Store does not resolve launch links")
		}
		e.goHome()
		e.command("app", "youtube").ok(t)
		e.wait("YouTube in front", 30*time.Second, func() bool { return e.resumed() == youtube })
		e.wait("YouTube in status", 20*time.Second, func() bool { return strings.Contains(e.command("status").ok(t), youtube) })
		e.goHome()
	})
	t.Run("missing app", func(t *testing.T) {
		e := *e
		e.t = t
		e.goHome()
		r := e.command("app", "com.example.not.installed")
		if r.code == 0 {
			e.wait("Play Store in front", 20*time.Second, func() bool { return e.resumed() == "com.android.vending" })
		} else if !strings.Contains(r.err, "couldn't open com.example.not.installed") {
			t.Fatal("missing app refusal differs")
		}
		e.goHome()
	})
	t.Run("type text", func(t *testing.T) {
		e := *e
		e.t = t
		e.goHome()
		e.shell("input keyevent KEYCODE_SEARCH")
		var field uiNode
		if !waitUntil(10*time.Second, func() bool {
			for _, n := range e.ui() {
				if n.Class == "android.widget.EditText" {
					field = n
					return true
				}
			}
			return false
		}) {
			t.Fatal("no text field after SEARCH")
		}
		bounds := regexp.MustCompile(`\d+`).FindAllString(field.Bounds, -1)
		if len(bounds) != 4 {
			t.Fatal("invalid input field bounds")
		}
		e.shell(fmt.Sprintf("input tap %d %d", (integer(t, bounds[0])+integer(t, bounds[2]))/2, (integer(t, bounds[1])+integer(t, bounds[3]))/2))
		e.wait("search editor to have focus", 20*time.Second, func() bool {
			for _, n := range e.ui() {
				if n.Class == "android.widget.EditText" && n.Focused == "true" {
					return true
				}
			}
			return false
		})
		e.typeWithIMETrace(t, "beam test").ok(t)
		e.wait("typed text in the field", 20*time.Second, func() bool {
			for _, n := range e.ui() {
				if n.Class == "android.widget.EditText" && strings.Contains(n.Text, "beam test") {
					return true
				}
			}
			return false
		})
		e.goHome()
	})
	t.Run("volume and mute", func(t *testing.T) {
		e := *e
		e.t = t
		start := integer(t, e.command("vol").ok(t))
		target := 5
		if start == 5 {
			target = 8
		}
		if strings.TrimSpace(e.command("vol", strconv.Itoa(target)).ok(t)) != strconv.Itoa(target) {
			t.Fatal("volume set response differs")
		}
		e.wait("music volume to change", 20*time.Second, func() bool { v, _ := e.musicVolume(); return v >= 0 && v != start })
		e.command("vol", "up").ok(t)
		e.wait("volume up", 20*time.Second, func() bool { return integer(t, e.command("vol").ok(t)) == target+1 })
		e.command("mute").ok(t)
		e.wait("muted", 20*time.Second, func() bool { _, m := e.musicVolume(); return m })
		if !strings.Contains(e.command("status").ok(t), "(muted)") {
			t.Fatal("status lacks muted")
		}
		e.command("unmute").ok(t)
		e.wait("unmuted", 20*time.Second, func() bool { _, m := e.musicVolume(); return !m })
		if strings.Contains(e.command("status").ok(t), "(muted)") {
			t.Fatal("status still says muted")
		}
	})
	t.Run("JSON status", func(t *testing.T) {
		e := *e
		e.t = t
		var got struct {
			TV struct {
				ID, Backend, App string
				Reachable, On    bool
				Volume           *int
			} `json:"tv"`
		}
		must(t, json.Unmarshal([]byte(e.command("-t", "emulator", "status", "--json").ok(t)), &got))
		v := got.TV
		if v.ID != "emulator" || v.Backend != "androidtv" || !v.Reachable || !v.On || v.Volume == nil || v.App == "" {
			t.Fatal("status JSON has missing/wrong fields")
		}
	})
	t.Run("pipe", func(t *testing.T) {
		e := *e
		e.t = t
		e.openSettings()
		p := e.live("pipe")
		seen := func(pred func(map[string]any) bool) func(string) bool {
			return func(out string) bool {
				found, err := pipeEvent(out, pred)
				must(t, err)
				return found
			}
		}
		p.wait("ready", seen(func(e map[string]any) bool { return e["ready"] == true }))
		p.wait("power Active", seen(func(e map[string]any) bool { return e["power"] == "Active" }))
		p.wait("Settings app", seen(func(e map[string]any) bool { return e["app"] == settings }))
		before := strings.LastIndex(p.text(), "\n") + 1
		p.send("key HOME")
		other := seen(func(e map[string]any) bool { app, ok := e["app"].(string); return ok && app != "" && app != settings })
		p.wait("another app", func(out string) bool { return len(out) >= before && other(out[before:]) })
		e.wait("HOME from pipe", 20*time.Second, func() bool { app := e.resumed(); return app != "" && app != settings })
		p.finish()
	})
	t.Run("off and on", func(t *testing.T) {
		e := *e
		e.t = t
		e.command("off").ok(t)
		e.wait("standby", 30*time.Second, func() bool { w := e.wakefulness(); return w == "Asleep" || w == "Dozing" })
		r := e.command("status")
		if r.code != 0 || !regexp.MustCompile(`(?m)^power: +Standby$`).MatchString(r.out) {
			t.Fatal("status doesn't say Standby")
		}
		e.command("on").ok(t)
		e.wait("Awake", 30*time.Second, func() bool { return e.wakefulness() == "Awake" })
		e.wait("status Active", 30*time.Second, e.active)
	})
}
