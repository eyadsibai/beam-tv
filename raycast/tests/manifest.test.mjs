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
