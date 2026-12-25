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

// The page against a server that drops what's 3 s old, by its own clock. The phone's clock may be wrong,
// and may jump: that costs one tap at most. No answer at all is said, and the next tap goes.
func TestPage_AClockThatJumpsAndNoAnswer(t *testing.T) {
	text := pageText(t)
	code := `const document = {body: {dataset: {}}};` + pageSection(t, text, "const demo =", "// An error stays") +
		pageSection(t, text, "async function api(", "// An error in this page goes") + pageSection(t, text, "// ---- presses", "// ---- end of presses")
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node to run the page's queue")
	}
	const exercise = `
let real = 1e9, wrong = 5e6;          // the time, and how far off the phone's clock is
Date.now = () => real + wrong;
let timers = [];
globalThis.setTimeout = (f, ms) => { const t = { f, at: real + ms }; timers.push(t); return t; };
globalThis.clearTimeout = (t) => { timers = timers.filter((u) => u !== t); };
const settle = async () => { for (let i = 0; i < 50; i++) await null; };
const pass = async (ms) => {
  for (const end = real + ms; real < end; await settle()) {
    real += 10;
    for (const t of timers.filter((t) => t.at <= real)) { clearTimeout(t); t.f(); }
  }
};
const said = [], got = [];
const toast = (msg) => said.push(msg), buzz = () => {}, poll = () => {};
let dead = false;
globalThis.fetch = (url, { body, signal }) => new Promise((done, fail) => {
  if (signal) signal.addEventListener("abort", () => fail(signal.reason));
  if (dead) return;
  setTimeout(() => {                 // 40 ms each way
    const { key, at } = JSON.parse(body), now = real, ok = at === undefined || at > now - 3000;
    if (ok) got.push(key);
    setTimeout(() => done({ status: 200, headers: { get: () => String(now) }, json: async () => ({ ok, error: "late" }) }), 40);
  }, 40);
});
const tap = async (key) => { inTurn("keys", "key", { key }); await pass(200); };
(async () => {
  const lost = [];
  for (const jump of [0, 3600e3, -3600e3, -7200e3, 1e10]) {
    got.length = 0;
    await tap("a");
    wrong += jump;
    await tap("b"); await tap("c"); await tap("d");
    lost.push(4 - got.length);
    // while one's on its way, and others wait
    got.length = 0;
    inTurn("keys", "key", { key: "e" }); inTurn("keys", "key", { key: "f" });
    await pass(20);
    wrong -= jump;
    inTurn("keys", "key", { key: "g" }); inTurn("keys", "key", { key: "h" });
    await pass(1000);
    await tap("i");
    lost.push(5 - got.length);
  }
  said.length = got.length = 0;
  dead = true;
  await tap("up");
  await pass(9000);
  const early = said.length;
  await pass(1500);
  dead = false;
  await tap("down");
  console.log(JSON.stringify([lost.every((n) => n <= 1), lost[0], early, said, got, timers.length]));
})();
`
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	if err := json.Unmarshal([]byte(`[true, 0, 0, ["No answer from the computer running rimokon web"], ["down"], 0]`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the page did\n%s", out)
	}
}
