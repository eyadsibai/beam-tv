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

// The page sends what's pressed one at a time, in order, each with when it was pressed by the
// computer's clock; a press that waits too long isn't sent, and text always is.
func TestPage_PressesGoOneAtATime(t *testing.T) {
	code := pageSection(t, pageText(t), "// ---- presses", "// ---- end of presses")
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node to run the page's queue")
	}
	const exercise = `
let clock = 1e6;
Date.now = () => clock;
const timers = [];
globalThis.setTimeout = (f, ms) => { timers.push({ f, at: clock + ms }); return timers.length; };
globalThis.clearTimeout = (id) => { if (id) timers[id - 1].f = null; };
const pass = (ms) => { clock += ms; for (const t of timers) if (t.f && t.at <= clock) { const f = t.f; t.f = null; f(); } };
const sent = [], said = [];
let answer = [];
const toast = (msg) => said.push(msg), buzz = () => {}, poll = () => {};
const api = (action, body) => { sent.push([action, body]); return new Promise((r) => answer.push(r)); };
const settle = async () => { for (let i = 0; i < 20; i++) await null; };
const ok = async () => { answer.shift()({ ok: true }); await settle(); };
(async () => {
  heardAt(clock - 9000, clock, 4995000);          // an answer that came late
  heardAt(clock - 2000, clock, 5000000);          // the computer's clock is 4000000 ahead
  heardAt(clock - 9000, clock, 4997000);
  const aheadNow = ahead;
  heardAt(clock, clock + 10, 1000);               // somebody set a clock
  const aheadThen = ahead;
  ahead = aheadNow;
  inTurn("keys", "key", { key: "up" });
  pass(100);
  inTurn("keys", "key", { key: "down" });
  inTurn("levels", "volume", { step: "up" });     // the volume has a queue of its own
  inTurn("levels", "volume", { step: "up" });
  pass(100);
  inTurn("levels", "volume", { step: "up" });
  inTurn("levels", "volume", { step: "down" });
  inTurn("levels", "volume", { mute: true });
  await settle();
  const first = JSON.parse(JSON.stringify(sent));
  await ok(); await ok(); await ok(); await ok(); await ok();
  const then = sent.slice(first.length);
  sent.length = 0;
  await ok(); await settle();
  // the TV hangs: what waits longer than 3 s goes, but for text
  const told = [];
  inTurn("keys", "key", { key: "up" }).then((j) => told.push(["up", !!j]));
  inTurn("keys", "key", { key: "left" }).then((j) => told.push(["left", !!j]));
  inTurn("keys", "type", { text: "hi" }).then((j) => told.push(["hi", !!j]));
  await settle();
  pass(3100);
  await settle();
  const saidThen = said.slice(), toldThen = told.slice();
  await ok(); await ok();
  const hung = sent.map(([a, b]) => b.key || b.text);
  // another TV is picked: what waits for the last one is dropped
  inTurn("keys", "key", { key: "up" }); inTurn("keys", "type", { text: "x" }).then((j) => told.push(["x", !!j]));
  await settle();
  forgetPresses(); await settle();
  await ok();
  console.log(JSON.stringify([first, then, saidThen, toldThen, told, hung, sent.length, aheadThen]));
})();
`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	home := t.TempDir()
	cmd := exec.CommandContext(ctx, node, "-e", code+exercise)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "PATH=" + filepath.Dir(node) + ":/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var got, want any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	must := json.Unmarshal([]byte(`[
		[["key", {"key": "up", "at": 5000000}], ["volume", {"step": "up", "at": 5000100}]],
		[["key", {"key": "down", "at": 5000100}], ["volume", {"step": "up", "times": 2, "at": 5000100}],
		 ["volume", {"step": "down", "at": 5000200}], ["volume", {"mute": true, "at": 5000200}]],
		["The TV isn't answering"], [["left", false]],
		[["left", false], ["up", true], ["hi", true], ["x", false]],
		["up", "hi"], 3, -999000]`), &want)
	if must != nil {
		t.Fatal(must)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the page did\n%s", out)
	}
}
