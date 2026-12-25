package web

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// "Move to…" lists the other TVs, says that the first one goes on, and shows what the move said. It
// names the TV that the page showed when it was picked.
func TestPage_MovesToAnotherTV(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node to run the page's code")
	}
	text := pageText(t)
	code := `const demo = false, all = {}, asked = [], said = [];
const $ = (id) => all[id] ??= { hidden: false, value: "", textContent: "", kids: [], replaceChildren(...k) { this.kids = k; } };
const el = (tag, props, text) => ({ ...props, text }), toast = (msg) => said.push(msg);
let answer, state = null;
const act = (...a) => { asked.push(a); return new Promise((done) => { answer = done; }); };
` + pageSection(t, text, "const built = {}", "// ---- the cast") + pageSection(t, text, "// ---- moving to", "// ---- end of moving") + `
const tvs = [{ id: "living" }, { id: "bed_room" }, { id: "den" }], out = [];
const show = (s) => { state = { tvs, tv: { id: "living", on: true }, ...s }; showMove(state); };
const shown = () => $("move-card").hidden ? null : $("move").kids.map((k) => k.text);
const at = (s) => { show(s); out.push(shown()); };
at({}); at({ tv: { id: "den", on: true } });
at({ tv: { id: "living", on: false } }); at({ tv: { id: "living", on: false }, cast: { state: "playing" } });
at({ pinned: true }); at({ tvs: [{ id: "living" }] }); at({ tv: {} });
(async () => {
  show({});
  $("move").value = "";
  await moveTo();                       // back on "Move to…"
  $("move").value = "bed_room";
  const first = moveTo();
  out.push([shown()[0], String($("move").disabled), $("move").value]);
  $("move").value = "den"; await moveTo(); // one at a time
  at({ tv: { id: "living", on: false } });
  answer({ data: { said: "It moved." } }); await first;
  $("move").value = "den";
  const second = moveTo(); answer(null); await second;
  show({});
  out.push([shown()[0], String($("move").disabled)], said, asked.map((a) => JSON.stringify(a)));
  console.log(JSON.stringify(out));
})();`
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	home := t.TempDir()
	cmd := exec.CommandContext(ctx, node, "-e", code)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + filepath.Dir(node) + ":/usr/bin:/bin"}
	raw, err := cmd.CombinedOutput()
	var got [][]string
	if err != nil || json.Unmarshal(raw, &got) != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	others := []string{"Move to…", "bed room", "den"}
	want := [][]string{others, {"Move to…", "living", "bed room"}, nil, others, nil, nil, nil,
		{"Moving to bed room…", "true", ""}, {"Moving to bed room…", "bed room", "den"}, {"Move to…", "false"},
		{"living goes on until it plays on bed room", "It moved.", "living goes on until it plays on den"},
		{`["move",{"from":"living","to":"bed_room"}]`, `["move",{"from":"living","to":"den"}]`}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
}
