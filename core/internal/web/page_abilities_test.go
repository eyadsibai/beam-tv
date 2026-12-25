package web

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// What the page shows for each kind of TV, by what the TV can do (#863). What it goes by is what
// `status --json` says of the kind, kept by a test in internal/cli.
func TestPage_ShowsWhatEachKindOfTVCanDo(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node to run the page")
	}
	kinds, err := os.ReadFile(filepath.Join("..", "cli", "testdata", "kinds", "abilities.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	text := pageText(t)
	code := pageSection(t, text, "// ---- pasted links:", "// ---- end of what the TV can do")
	const setup = `
class E { constructor() { this.value = ""; this.textContent = ""; this.hidden = false; } addEventListener() {} }
const all = {}, $ = (id) => all[id] ??= new E();
let state = null, speakerOnly = false;
const demo = false;
`
	const exercise = `
const buttons = ["do-search", "do-type", "do-tvsearch", "do-link", "do-link-all", "apps-card", "type-card"];
const shown = () => buttons.filter((id) => !$(id).hidden).join(" ");
const out = {};
const show = (name, s, speaker, apps) => {
  state = s;
  $("text").value = ""; showAbilities(s, speaker, apps);
  const words = shown(), foot = $("foot").textContent;
  $("text").value = "https://youtu.be/dQw4w9WgXcQ"; showAbilities(s, speaker, apps);
  out[name] = [words, shown(), foot, opensApp($("text").value) ? "the TV's app" : "a cast"];
};
for (const { tv, row } of kinds) {
  const apps = ["lg", "samsung", "androidtv", "roku"].includes(tv.backend) ? [{ id: "netflix" }] : [];    // as the server gives them
  show(tv.backend, { tv, tvs: [row, row] }, false, apps);
}
const { tv, row } = kinds[0];
show("a pinned page", { tv, tvs: [row, row], pinned: true }, false, []);
show("one TV", { tv, tvs: [row] }, false, []);
show("a TV on a cable and another", { tv, tvs: [row, kinds.find((k) => k.tv.backend === "cec").row] }, false, []);
show("only a speaker", { tv: {}, tvs: [] }, true, []);
show("no answer yet", { error: "no answer" }, false, []);
console.log(JSON.stringify(out));
`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	home := t.TempDir()
	cmd := exec.CommandContext(ctx, node, "-e", setup+code+"\nconst kinds = ["+strings.Join(strings.Split(strings.TrimSpace(string(kinds)), "\n"), ",")+"];\n"+exercise)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + filepath.Dir(node) + ":/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var got map[string][]string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	const app, cast = "the TV's app", "a cast"
	for name, want := range map[string][]string{ // with nothing typed, with a link to a video, the line below, where the video plays
		"lg":         {"do-search do-type do-tvsearch apps-card type-card", "do-search do-link do-link-all apps-card type-card", "", app},
		"samsung":    {"apps-card type-card", "do-link do-link-all apps-card type-card", "Typing and search aren't available on Samsung TVs.", app},
		"androidtv":  {"do-search do-type apps-card type-card", "do-search do-link do-link-all apps-card type-card", "", app},
		"roku":       {"do-search do-type apps-card type-card", "do-search do-link apps-card type-card", "Videos can't be cast to a Roku TV; a YouTube link opens in its own app.", app},
		"chromecast": {"type-card", "do-link do-link-all type-card", "This TV takes casting only.", app},
		"dlna":       {"type-card", "do-link do-link-all type-card", "This TV takes casting only.", cast},
		"cec":        {"", "do-link", "This TV is controlled over HDMI-CEC: power, volume and the keys it accepts.", cast},
		// one that no page knows of: by what its driver says
		"invented": {"type-card", "do-link do-link-all type-card", "This TV takes casting only.", cast},

		"a pinned page":               {"do-search do-type do-tvsearch type-card", "do-search do-link type-card", "", app},
		"one TV":                      {"do-search do-type do-tvsearch type-card", "do-search do-link type-card", "", app},
		"a TV on a cable and another": {"do-search do-type do-tvsearch type-card", "do-search do-link type-card", "", app},
		"only a speaker":              {"", "do-link", "", app},
		"no answer yet":               {"type-card", "do-link type-card", "", app},
	} {
		if !reflect.DeepEqual(got[name], want) {
			t.Errorf("%s shows\n%q, want\n%q", name, got[name], want)
		}
	}
}

// The demo is offline, whatever its TV can do: no search, and one on the TV only while YouTube is on it.
func TestPage_DemoSearchesOnlyInYouTube(t *testing.T) {
	text := pageText(t)
	code := pageSection(t, text, "// ---- pasted links:", "// ---- end of what the TV can do") +
		pageSection(t, text, "function showDemo(s)", "async function poll()")
	const setup = `
class E { constructor() { this.value = ""; this.textContent = ""; this.hidden = false; } addEventListener() {} }
const all = {}, $ = (id) => all[id] ??= new E();
let state = null, speakerOnly = false, strip = {};
const demo = true, clock = String;
`
	const exercise = `
const out = {}, tv = { can_type: true, can_youtube_search: true };
for (const mode of ["apps", "youtube"]) {
  strip = { mode };
  showAbilities({ tv }, false, [{ id: "netflix" }]); showDemo({ tv });
  out[mode] = ["do-search", "do-tvsearch", "do-type"].filter((id) => !$(id).hidden).join(" ");
}
process.stdout.write(JSON.stringify(out));
`
	out, err := exec.Command("node", "-e", setup+code+exercise).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got, want := string(out), `{"apps":"do-type","youtube":"do-tvsearch do-type"}`; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}
