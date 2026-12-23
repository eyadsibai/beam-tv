import assert from "node:assert/strict";
import { mkdtemp, mkdir, writeFile, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { RimokonClient, findRimokon, selectedTV } from "../src/rimokon.ts";

const TVs = [
  { name: "living", kind: "lg", current: true },
  { name: "bedroom", kind: "samsung", current: false },
];

// The executable records its exact argv and input, and only ever answers from
// the fixture. No Rimokon binary, Raycast account, TV, or network is used.
async function fakeRimokon(t, responses = {}, timeout = 1000) {
  const dir = await mkdtemp(join(tmpdir(), "raycast-rimokon-"));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const path = join(dir, "rimokon with spaces");
  const log = join(dir, "calls.jsonl");
  const data = join(dir, "responses.json");
  await writeFile(
    data,
    JSON.stringify({
      "tvs --json": { out: JSON.stringify(TVs) },
      "--complete help": {
        out: "help\non\noff\nvol\ncast\nsettings\nconfig\nall\n",
      },
      scenes: { out: "movie\nnight\n" },
      ...responses,
    }),
  );
  await writeFile(
    path,
    `#!${process.execPath}\nconst fs = require('node:fs');\nconst args = process.argv.slice(2);\nconst input = fs.readFileSync(0, 'utf8');\nfs.appendFileSync(process.env.FAKE_LOG, JSON.stringify({ args, input, override: process.env.LGTV_HOST, speaker: process.env.BEAM_SPEAKER, renamedSpeaker: process.env.RIMOKON_SPEAKER, renamedTV: process.env.RIMOKON_TV, discovery: process.env.BEAM_NO_DISCOVERY, renamedDiscovery: process.env.RIMOKON_NO_DISCOVERY, path: process.env.PATH })+'\\n');\nconst r = JSON.parse(fs.readFileSync(process.env.FAKE_RESPONSES))[args.join(' ')] || {};\nif (r.descendant) { const child = require('node:child_process').spawn(process.execPath, ['-e', 'setTimeout(() => require(\"node:fs\").writeFileSync(process.argv[1], \"unexpected\"), 450)', process.env.FAKE_LOG + '.late'], {stdio:'ignore'}); child.unref(); }\nif (r.wait) { setTimeout(() => {}, r.wait); }\nif (r.out) process.stdout.write(r.out);\nif (r.err) process.stderr.write(r.err);\nprocess.exitCode = r.code || 0;\n`,
    { mode: 0o700 },
  );
  const env = {
    ...process.env,
    FAKE_LOG: log,
    FAKE_RESPONSES: data,
    LGTV_HOST: "ambient",
    BEAM_SPEAKER: "ambient",
    RIMOKON_SPEAKER: "ambient",
    RIMOKON_TV: "ambient",
    RIMOKON_NO_DISCOVERY: "1",
    BEAM_NO_DISCOVERY: "1",
  };
  return {
    dir,
    path,
    lateFile: log + ".late",
    client: new RimokonClient(path, env, timeout),
    calls: async () => {
      const raw = await readFile(log, "utf8").catch((e) => {
        if (e.code === "ENOENT") return "";
        throw e;
      });
      return raw
        .trim()
        .split("\n")
        .filter(Boolean)
        .map((s) => JSON.parse(s));
    },
  };
}

test("locate only the executable requested or a known installation", async (t) => {
  const fake = await fakeRimokon(t);
  assert.equal(await findRimokon(fake.path, fake.dir), fake.path);
  await assert.rejects(
    findRimokon("beam; echo unsafe", fake.dir),
    /absolute path/i,
  );
  await assert.rejects(
    findRimokon(join(fake.dir, "missing"), fake.dir),
    /executable/i,
  );
  const local = join(fake.dir, ".local", "bin");
  await mkdir(local, { recursive: true });
  const beam = join(local, "beam");
  await writeFile(beam, "#!/bin/sh\n", { mode: 0o700 });
  const rimokon = join(local, "rimokon");
  await writeFile(rimokon, "#!/bin/sh\n", { mode: 0o700 });
  assert.equal(await findRimokon(undefined, fake.dir), rimokon);
  assert.deepEqual(await fake.calls(), []);
});

test("list configured TVs without asking their status and choose exact saved selection", async (t) => {
  const fake = await fakeRimokon(t, {
    "tvs --json": {
      out: JSON.stringify(TVs.map((tv) => ({ ...tv, host: "sensitive" }))),
    },
  });
  assert.deepEqual(await fake.client.tvs(), TVs);
  assert.equal(selectedTV(TVs, "bedroom"), "bedroom");
  assert.equal(selectedTV(TVs), "living");
  assert.equal(selectedTV(TVs, "bed"), "");
  assert.equal(selectedTV([], "living"), "");
  assert.deepEqual(
    (await fake.calls()).map((c) => c.args),
    [["tvs", "--json"]],
  );
});

test("malformed or duplicate TV identities are rejected, empty means no setup", async (t) => {
  for (const out of [
    "broken",
    JSON.stringify([{ name: "-t", kind: "lg", current: true }]),
    JSON.stringify([TVs[0], TVs[0]]),
  ]) {
    const fake = await fakeRimokon(t, { "tvs --json": { out } });
    await assert.rejects(fake.client.tvs(), /TV list/i);
  }
  const empty = await fakeRimokon(t, { "tvs --json": { out: "[]" } });
  assert.deepEqual(await empty.client.tvs(), []);
});

test("power, volume, mute and unmute use exact selectors, ignore ambient addressing", async (t) => {
  const fake = await fakeRimokon(t, { "-t =living vol": { out: "42\n" } });
  await fake.client.power("bedroom", true);
  await fake.client.power("living", false);
  assert.equal(await fake.client.volume("living"), "42");
  await fake.client.volume("living", "37");
  await fake.client.volume("living", "up");
  await fake.client.volume("living", "down");
  await fake.client.mute("living", true);
  await fake.client.mute("living", false);
  const calls = await fake.calls();
  assert.deepEqual(
    calls.map((c) => c.args),
    [
      ["-t", "=bedroom", "on"],
      ["-t", "=living", "off"],
      ["-t", "=living", "vol"],
      ["-t", "=living", "vol", "37"],
      ["-t", "=living", "vol", "up"],
      ["-t", "=living", "vol", "down"],
      ["-t", "=living", "mute"],
      ["-t", "=living", "unmute"],
    ],
  );
  for (const c of calls) {
    assert.equal(c.override, undefined);
    assert.equal(c.speaker, undefined);
    assert.equal(c.renamedSpeaker, undefined);
    assert.equal(c.renamedTV, undefined);
    assert.equal(c.renamedDiscovery, "1");
    assert.equal(c.discovery, "1");
    assert.equal(c.input, "");
    assert.equal(c.path.split(":")[0], fake.dir);
  }
});

test("invalid TV names and volume values do not invoke the CLI", async (t) => {
  const fake = await fakeRimokon(t);
  for (const tv of [
    undefined,
    null,
    123,
    "",
    "bed room",
    "--tv=evil",
    "../../x",
    "a\nb",
  ])
    await assert.rejects(fake.client.power(tv, true), /choose a TV/i);
  for (const value of ["101", "-1", "NaN", "5.5", "--help", "5;off", " 20"])
    await assert.rejects(fake.client.volume("living", value), /0.*100/i);
  assert.deepEqual(await fake.calls(), []);
});

test("cast passes actual file paths on stdin, rejects injection and missing files", async (t) => {
  const fake = await fakeRimokon(t);
  const file = join(fake.dir, "a private $movie; --all.mp4");
  await writeFile(file, "fixture");
  await fake.client.cast("bedroom", [file]);
  assert.deepEqual(
    (await fake.calls()).map((c) => [c.args, c.input]),
    [[["-t", "=bedroom", "cast", "play", "--stdin"], file + "\n"]],
  );
  for (const files of [
    [],
    ["relative.mp4"],
    [join(fake.dir, "bad\nname")],
    [join(fake.dir, "missing")],
    [fake.dir],
  ]) {
    await assert.rejects(fake.client.cast("bedroom", files), /file/i);
  }
  assert.equal((await fake.calls()).length, 1);
});

test("scene names are checked against the installed CLI's commands and rechecked before execution", async (t) => {
  const fake = await fakeRimokon(t, {
    scenes: {
      out: "movie\nnight\n--help\non\noff\ncustom-command\n../unsafe\n",
    },
    "--complete help": {
      out: "help\non\noff\nvol\ncast\ncustom-command\nall\nconfig\n",
    },
  });
  assert.deepEqual(await fake.client.scenes(), ["movie", "night"]);
  await fake.client.runScene("bedroom", "movie");
  for (const scene of [
    "off",
    "custom-command",
    "--help",
    "missing",
    "../unsafe",
  ])
    await assert.rejects(fake.client.runScene("living", scene), /scene/i);
  const actionCalls = (await fake.calls()).filter((c) => c.args[0] === "-t");
  assert.deepEqual(
    actionCalls.map((c) => c.args),
    [["-t", "=bedroom", "movie"]],
  );
});

test("ambiguous scene listing and incompatible help topic output fail closed", async (t) => {
  const warning = await fakeRimokon(t, {
    scenes: { out: "off\nmovie\n", err: "command clash" },
  });
  await assert.rejects(warning.client.scenes(), /scene/i);
  await assert.rejects(warning.client.runScene("living", "movie"), /scene/i);
  const incomplete = await fakeRimokon(t, {
    "--complete help": { out: "help\n" },
  });
  await assert.rejects(incomplete.client.scenes(), /command/i);
  assert.equal(
    (await warning.calls()).some((c) => c.args[0] === "-t"),
    false,
  );
});

test("refusal, stale exact target and timeout report failure without replay or exposing private stderr", async (t) => {
  const fake = await fakeRimokon(
    t,
    {
      "-t =bedroom on": { code: 2, err: "secret token/filename" },
      "-t =living off": { code: 78, err: "secret old config" },
      "-t =living vol 30": { wait: 1000 },
    },
    150,
  );
  await assert.rejects(
    fake.client.power("bedroom", true),
    (e) => /exit 2/.test(e.message) && !e.message.includes("secret"),
  );
  await assert.rejects(fake.client.power("living", false), /rimokon doctor/i);
  await assert.rejects(fake.client.volume("living", "30"), /time.*out/i);
  assert.deepEqual(
    (await fake.calls()).map((c) => c.args),
    [
      ["-t", "=bedroom", "on"],
      ["-t", "=living", "off"],
      ["-t", "=living", "vol", "30"],
    ],
  );
});

test("timeout stops a scene's child before it can act later", async (t) => {
  const fake = await fakeRimokon(
    t,
    { "-t =living movie": { wait: 3000, descendant: true } },
    150,
  );
  await assert.rejects(fake.client.runScene("living", "movie"), /time.*out/i);
  await new Promise((resolve) => setTimeout(resolve, 600));
  await assert.rejects(readFile(fake.lateFile), { code: "ENOENT" });
  assert.equal(
    (await fake.calls()).filter((c) => c.args[0] === "-t").length,
    1,
  );
});

test("LG and native volume readings, including muted, preserve the reported level", async (t) => {
  const fake = await fakeRimokon(t, {
    "-t =living vol": { out: "volume:  12 (muted)\n" },
    "-t =bedroom vol": { out: "?\n" },
  });
  assert.equal(await fake.client.volume("living"), "12 (muted)");
  await assert.rejects(fake.client.volume("bedroom"), /did not report/);
});
