//go:build linux || darwin

package plugin

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// What a schedule does next, as the bar's panel says it, in both languages: each word it needs is there.
func TestThePanelSaysWhatsNext(t *testing.T) {
	node, err := exec.LookPath("node")
	contract.Need(t, err == nil, "needs node")
	for lang, want := range map[string][]string{
		"en": {"Next: turn off · 23:00", "Next: volume 0 · tomorrow 8:05", "Next: scene movie · Monday 23:00", "Next: open Netflix · 23:00", ""},
		"ar": {"التالي: إطفاء · 23:00", "التالي: الصوت 0 · غدًا 8:05", "التالي: مشهد movie · الاثنين 23:00", "التالي: فتح Netflix · 23:00", ""},
	} {
		t.Run(lang, func(t *testing.T) {
			words := read(t, filepath.Join(pluginPath(), "i18n", lang+".json"))
			code := "var words = " + words + ";\n" + qmlFunction(t, qml(t, "Service"), "clockText") + "\n}\n" + qmlFunction(t, qml(t, "Service"), "scheduleText") + `
}
var missing = [], strings = {t(key) { if (typeof words[key] !== "string") missing.push(key); return String(words[key]); }};
var Commons = {I18n: {formatNumber: String}};
String.prototype.arg = function(value) { // Qt's: the lowest number left
  var lowest = Math.min(...[...this.matchAll(/%(\d)/g)].map(m => +m[1]));
  return this.split("%" + lowest).join(value);
};
var today = new Date(2026, 11, 25, 22, 30), at = (day, hour, minute) => new Date(2026, 11, day, hour, minute || 0).toISOString();
var said = [
  scheduleText({at: at(25, 23), command: "off"}, today),
  scheduleText({at: at(26, 8, 5), command: "vol", level: 0}, today),
  scheduleText({at: at(28, 23), scene: "movie"}, today),
  scheduleText({at: at(25, 23), command: "app", app: "Netflix"}, today),
  scheduleText({at: "soon", command: "off"}, today)];
for (var command of ["on", "off", "mute", "unmute", "play", "pause", "stop", "vol", "app", "wait-tv", "message"])
  scheduleText({at: at(25, 23), command, level: 5, app: "x"}, today);
for (var day = 27; day < 34; day++) scheduleText({at: at(day, 23), command: "off"}, today);
console.log(JSON.stringify({said, missing}));
`
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			home := t.TempDir()
			cmd := exec.CommandContext(ctx, node, "-e", code)
			cmd.Dir, cmd.Env = home, append(privateEnv(home, filepath.Dir(node)), "TZ=Europe/London")
			out, err := cmd.CombinedOutput()
			var got struct{ Said, Missing []string }
			if err != nil || json.Unmarshal(out, &got) != nil {
				t.Fatalf("%v: %s", err, out)
			}
			if !slices.Equal(got.Said, want) || len(got.Missing) != 0 {
				t.Errorf("%q, want %q; no words for %q", got.Said, want, got.Missing)
			}
		})
	}
}
