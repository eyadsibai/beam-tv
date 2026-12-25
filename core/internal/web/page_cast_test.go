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

// The page says why a cast failed, until the next one starts, and what the TV didn't do while one
// plays (#903). Its input is the caster's own lines, which a test in internal/caster keeps as they
// are. A message can come from outside, so it only ever goes in as text.
func TestPage_SaysWhyACastFailed(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node to run the page's cast card")
	}
	kept, err := os.ReadFile(filepath.Join("..", "caster", "testdata", "watch-lines.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(kept)), "\n")
	if len(lines) != 6 {
		t.Fatalf("%d lines from the caster, want 6", len(lines))
	}
	text := pageText(t)
	code := pageSection(t, text, "function el(tag", "let switching") + pageSection(t, text, "// ---- the cast", "// ---- end of the cast")
	const setup = pageCard
	const exercise = `
const [preparing, refused, failed, oneOfTwo, none, radio] = lines, out = [];
const show = (c) => { showCast(c); out.push(card()); };
show(failed); show(preparing); show(refused); show(oneOfTwo); show(none);
show({ state: "paused", title: "a.mp4", message: refused.message, position: 60, duration: 600 });
show({ state: "playing", title: "a.mp4", message: "", position: 61, duration: 600 });
show({ state: "error", title: "", message: "" });
show({ state: "stopped", title: "a.mp4", message: "Lost the TV" });
show({});
show({ state: "error", title: "<img src=x>", message: "<img src=x onerror=alert(1)>", group: [{ name: "<b>", state: "error", message: "<i>" }] });
show(radio);
showCast({ state: "playing", title: "a.mp4", tv: "living_room" }, "bedroom"); out.push(card().state);
showCast({ state: "error", title: "a.mp4", tv: "living_room" }, "bedroom"); out.push(card().state);
showCast({ state: "playing", title: "a.mp4", tv: "bedroom" }, "bedroom"); out.push(card().state);
showCast(failed); writes = 0; $("now-why").textContent; const before = $("now-why");
const set = Object.getOwnPropertyDescriptor(E.prototype, "textContent").set; let again = 0;
Object.defineProperty(before, "textContent", { get() { return this.own; }, set(v) { again++; set.call(this, v); } });
showCast(failed); out.push(again);        // said once, not at each poll: a screen reader would repeat it
console.log(JSON.stringify(out));
`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	home := t.TempDir()
	cmd := exec.CommandContext(ctx, node, "-e", setup+code+"\nconst lines = ["+strings.Join(lines, ",")+"];\n"+exercise)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + filepath.Dir(node) + ":/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var got, want []any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := json.Unmarshal([]byte(`[
		{"state": "Couldn't play", "title": "broken.mp4", "why": "can't read broken.mp4: broken: Invalid data found", "failed": true,
		 "time": "", "bar": false, "toggle": "Try again", "buttons": "prev toggle next stop", "tvs": []},
		null,
		{"state": "Casting", "title": "a.mp4", "why": "The TV didn't take the jump to 3:20", "failed": false,
		 "time": "0:00 / 10:00", "bar": true, "toggle": "Pause", "buttons": "prev toggle next stop", "tvs": []},
		{"state": "Casting", "title": "a.mp4", "why": "", "failed": false,
		 "time": "0:00 / 10:00", "bar": true, "toggle": "Pause", "buttons": "prev toggle next stop resync", "tvs": ["a playing", "b error: The TV refused the video"]},
		{"state": "Couldn't play", "title": "a.mp4", "why": "No TV could play it: Lost the TV", "failed": true,
		 "time": "", "bar": false, "toggle": "Try again", "buttons": "toggle", "tvs": ["a error: Lost the TV", "b error: The TV refused the video"]},
		{"state": "Paused", "title": "a.mp4", "why": "The TV didn't take the jump to 3:20", "failed": false,
		 "time": "1:00 / 10:00", "bar": true, "toggle": "Resume", "buttons": "prev toggle next stop", "tvs": []},
		{"state": "Casting", "title": "a.mp4", "why": "", "failed": false,
		 "time": "1:01 / 10:00", "bar": true, "toggle": "Pause", "buttons": "prev toggle next stop", "tvs": []},
		{"state": "Couldn't play", "title": "", "why": "", "failed": true,
		 "time": "", "bar": false, "toggle": "Try again", "buttons": "prev toggle next stop", "tvs": []},
		null,
		null,
		{"state": "Couldn't play", "title": "<img src=x>", "why": "<img src=x onerror=alert(1)>", "failed": true,
		 "time": "", "bar": false, "toggle": "Try again", "buttons": "toggle", "tvs": ["<b> error: <i>"]},
		{"state": "Casting", "title": "Radio", "why": "", "failed": false,
		 "time": "Live", "bar": false, "toggle": "Pause", "buttons": "prev toggle next stop", "tvs": []},
		"Casting on living room", "Couldn't play on living room", "Casting",
		0]`), &want); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("the page did\n%s", out)
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			g, _ := json.Marshal(got[i])
			w, _ := json.Marshal(want[i])
			t.Errorf("cast %d shows\n%s, want\n%s", i, g, w)
		}
	}
	for _, line := range []string{`<p class="why" id="now-why" role="status" dir="auto" hidden></p>`, `<b id="now-title" dir="auto">`} {
		if !strings.Contains(text, line) {
			t.Errorf("the page has no %s", line)
		}
	}
}

// pageCard stands in for the document around the cast card.
const pageCard = `
let writes = 0;
class E {
  constructor() { this.kids = []; this.own = ""; this.attrs = {}; this.style = {}; this.hidden = false; this.classes = new Set();
    this.classList = { toggle: (c, on) => { this.classes[on ? "add" : "delete"](c); } }; }
  set textContent(v) { this.own = String(v); this.kids = []; writes++; }
  get textContent() { return this.own + this.kids.map((k) => k.textContent).join(""); }
  set innerHTML(_) { throw new Error("text from outside went in as HTML"); }
  insertAdjacentHTML() { throw new Error("text from outside went in as HTML"); }
  append(...k) { this.kids.push(...k.map((x) => typeof x === "string" ? Object.assign(new E(), { own: x }) : x)); }
  replaceChildren(...k) { this.own = ""; this.kids = []; this.append(...k); writes++; }
  setAttribute(k, v) { this.attrs[k] = v; }
  querySelector() { return this.use ??= new E(); }
  querySelectorAll() { return buttons; }
}
globalThis.document = { createElement: () => new E() };
const buttons = ["prev", "toggle", "next", "stop", "resync"].map((cast) => Object.assign(new E(), { dataset: { cast } }));
const all = { "now-toggle": buttons[1] }, $ = (id) => all[id] ??= new E();
const card = () => $("now").hidden ? null : {
  state: $("now-state").textContent, title: $("now-title").textContent,
  why: $("now-why").hidden ? "" : $("now-why").textContent, failed: $("now").classes.has("failed"),
  time: $("now-time").hidden ? "" : $("now-time").textContent, bar: !$("now-bar-box").hidden,
  toggle: $("now-toggle").attrs["aria-label"], buttons: buttons.filter((b) => !b.hidden).map((b) => b.dataset.cast).join(" "),
  tvs: $("now-group").hidden ? [] : $("now-group").kids.length ? $("now-group").kids.map((k) => k.textContent) : [$("now-group").textContent] };
`
