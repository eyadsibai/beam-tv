import assert from "node:assert/strict";
import { access, readFile } from "node:fs/promises";
import test from "node:test";

const root = new URL("../", import.meta.url);

test("all seven commands have entry points and a local-only package manifest", async () => {
  const manifest = JSON.parse(
    await readFile(new URL("package.json", root), "utf8"),
  );
  assert.equal(manifest.private, true);
  assert.equal(manifest.name, "rimokon");
  assert.equal(manifest.title, "Rimokon");
  assert.equal(manifest.icon, "rimokon.png");
  assert.equal(manifest.preferences[0].name, "rimokonPath");
  assert.deepEqual(manifest.platforms, ["macOS"]);
  const expected = {
    "turn-tv-on": "view",
    "turn-tv-off": "view",
    "tv-volume": "view",
    "cast-file": "view",
    "open-remote": "no-view",
    "run-scene": "view",
    "switch-tv": "view",
  };
  assert.deepEqual(
    Object.fromEntries(manifest.commands.map((c) => [c.name, c.mode])),
    expected,
  );
  assert.equal(manifest.commands.length, 7);
  for (const command of manifest.commands) {
    await access(
      new URL(
        "src/" + command.name + (command.mode === "view" ? ".tsx" : ".ts"),
        root,
      ),
    );
    assert.ok(command.title && command.description);
  }
  assert.ok(
    !Object.values(manifest.scripts).some((s) => /\bpublish\b/.test(s)),
  );
  const icon = await readFile(new URL("assets/" + manifest.icon, root));
  assert.equal(icon.readUInt32BE(16), 512);
  assert.equal(icon.readUInt32BE(20), 512);
});

test("use the shipped Rimokon icon", async () => {
  const logo = await readFile(new URL("../assets/logo.png", root));
  assert.ok(logo.equals(await readFile(new URL("assets/rimokon.png", root))));
});

test("Run Scene explains when a line chooses its own TV", async () => {
  const manifest = JSON.parse(
    await readFile(new URL("package.json", root), "utf8"),
  );
  const scene = manifest.commands.find((c) => c.name === "run-scene");
  assert.match(
    scene.description,
    /selected TV.*lines? (that |which )?(do not|don't) name a TV/i,
  );
  const view = await readFile(new URL("src/run-scene.tsx", root), "utf8");
  assert.match(view, /selected TV.*lines.*(do not|don't) name a TV/i);
});

test("document saved cast and per-line scene targets", async () => {
  const readme = await readFile(new URL("README.md", root), "utf8");
  assert.match(
    readme,
    /Run Scene.*selected TV.*lines.*(do not|don't) name a TV/i,
  );
  assert.match(
    readme,
    /Cast File.*saved.*CAST_HOST.*(decides|takes precedence)/i,
  );
});

test("Run Scene explains active cast controls and saved cast destinations", async () => {
  const manifest = JSON.parse(
    await readFile(new URL("package.json", root), "utf8"),
  );
  const scene = manifest.commands.find((c) => c.name === "run-scene");
  const readme = await readFile(new URL("README.md", root), "utf8");
  const view = await readFile(new URL("src/run-scene.tsx", root), "utf8");
  for (const text of [
    scene.description,
    view,
    readme.split("\n").find((line) => line.includes("**Run Scene**")),
  ]) {
    assert.match(text, /cast controls.*(active|current) (cast|player)/i);
    assert.match(text, /CAST_HOST.*(play|destination)/i);
  }
});
