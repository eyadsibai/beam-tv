import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { once } from "node:events";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, isAbsolute, join } from "node:path";
import test from "node:test";
import { RimokonClient } from "../src/rimokon.ts";
import { runtimeDirectory, withCleanup } from "./runtime.mjs";

async function startSimulator(t, binary, host) {
  const child = spawn(binary, ["--host", host, "--dlna"], {
    stdio: ["ignore", "pipe", "pipe"],
  });
  t.after(async () => {
    if (child.exitCode === null && child.signalCode === null) {
      const exited = once(child, "exit");
      child.kill("SIGTERM");
      await exited;
    }
  });
  await new Promise((resolve, reject) => {
    const timer = setTimeout(
      () => reject(new Error("Simulator did not start")),
      5000,
    );
    child.once("error", (e) => {
      clearTimeout(timer);
      reject(e);
    });
    child.once("exit", () => {
      clearTimeout(timer);
      reject(new Error("Simulator exited"));
    });
    child.stdout.once("data", () => {
      clearTimeout(timer);
      resolve();
    });
  });
  return async () => {
    const response = await fetch("http://" + host + ":1817/_sim/state", {
      signal: AbortSignal.timeout(2000),
    });
    assert.equal(response.status, 200);
    return response.json();
  };
}

// Run only through run-simulator.sh in a sealed loopback namespace. The Go
// binaries are built from this checkout, and never from the live installation.
test(
  "Rimokon CLI contract works with two fake TVs, private file casting and an exact scene target",
  { timeout: 120_000 },
  async (t) => {
    assert.equal(process.env.RIMOKON_NO_DISCOVERY, "1");
    assert.equal(process.env.RIMOKON_TEST_OWN_NETWORK, "1");
    const rimokon = process.env.RIMOKON_RAYCAST_TEST_BIN;
    const sim = process.env.RIMOKON_RAYCAST_TEST_LG_SIM;
    assert.ok(
      rimokon && sim && isAbsolute(rimokon) && isAbsolute(sim),
      "Use run-simulator.sh to build test binaries",
    );
    const home = await mkdtemp(join(tmpdir(), "raycast-real-cli-"));
    t.after(() => rm(home, { recursive: true, force: true }));
    const runtime = await runtimeDirectory();
    t.after(() => rm(runtime, { recursive: true, force: true }));
    const env = {
      PATH: [
        dirname(rimokon),
        "/usr/bin",
        "/bin",
        "/usr/sbin",
        "/sbin",
        "/opt/homebrew/bin",
        "/usr/local/bin",
      ].join(":"),
      HOME: home,
      XDG_CONFIG_HOME: join(home, "config"),
      XDG_DATA_HOME: join(home, "data"),
      XDG_CACHE_HOME: join(home, "cache"),
      XDG_STATE_HOME: join(home, "state"),
      XDG_RUNTIME_DIR: runtime,
      RIMOKON_NO_DISCOVERY: "1",
      RIMOKON_TEST_NO_WOL: "1",
      BEAM_NO_DISCOVERY: "1",
      BEAM_TEST_NO_WOL: "1",
      DLNA_PORT: "0",
      CAST_HWENC: "off",
    };
    for (const [key, value] of Object.entries(env))
      if (key.startsWith("XDG_") && key !== "XDG_RUNTIME_DIR")
        await mkdir(value, { mode: 0o700 });
    const config = join(env.XDG_CONFIG_HOME, "rimokon");
    await mkdir(join(config, "scenes"), { recursive: true, mode: 0o700 });
    await writeFile(join(config, "scenes", "movie"), "vol 27\n", {
      mode: 0o600,
    });
    const living = await startSimulator(t, sim, "127.0.0.1");
    const bedroom = await startSimulator(t, sim, "127.0.0.2");
    // LG wake needs a saved MAC even when no physical wake packet is sent.
    // Use only the synthetic addresses reported by these loopback fixtures.
    const rows = [
      ["living", "127.0.0.1", (await living()).mac],
      ["bedroom", "127.0.0.2", (await bedroom()).mac],
    ];
    for (const row of rows)
      assert.match(row[2], /^(?:[0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}$/);
    await writeFile(
      join(config, "config.toml"),
      "default = 'living'\n" +
        rows
          .map(
            ([name, host, mac]) =>
              "[tv." +
              name +
              "]\nkind = 'lg'\nhost = '" +
              host +
              "'\nmac = '" +
              mac +
              "'\n",
          )
          .join(""),
      { mode: 0o600 },
    );
    const quit = () =>
      execFileSync(rimokon, ["-t", "=bedroom", "cast", "quit"], {
        env,
        timeout: 10_000,
        stdio: "ignore",
      });
    const client = new RimokonClient(rimokon, env, 60_000);
    assert.deepEqual(await client.tvs(), [
      { name: "living", kind: "lg", current: true },
      { name: "bedroom", kind: "lg", current: false },
    ]);
    assert.equal(await client.volume("living"), "12");
    await client.volume("bedroom", "37");
    assert.equal((await bedroom()).volume, 37);
    assert.equal((await living()).volume, 12);
    await assert.rejects(client.volume("bed", "80"), /exit 2/);
    assert.equal((await bedroom()).volume, 37);
    await client.mute("bedroom", true);
    assert.equal((await bedroom()).muted, true);
    await client.mute("bedroom", false);
    assert.equal((await bedroom()).muted, false);
    assert.deepEqual(await client.scenes(), ["movie"]);
    await client.runScene("bedroom", "movie");
    assert.equal((await bedroom()).volume, 27);
    assert.equal((await living()).volume, 12);
    await client.power("bedroom", true);
    assert.equal((await bedroom()).power, "Active");

    const file = join(home, "private movie; --all.mp4");
    execFileSync(
      "ffmpeg",
      [
        "-v",
        "error",
        "-f",
        "lavfi",
        "-i",
        "color=c=black:s=160x90:r=25",
        "-t",
        "1",
        "-c:v",
        "libx264",
        "-threads",
        "1",
        "-pix_fmt",
        "yuv420p",
        file,
      ],
      { env, timeout: 10_000, stdio: "ignore" },
    );
    await withCleanup(
      async () => {
        await client.cast("bedroom", [file]);
        const end = Date.now() + 10_000;
        while (
          !(await bedroom()).dlna.actions.includes("Play") &&
          Date.now() < end
        )
          await new Promise((resolve) => setTimeout(resolve, 100));
        assert.ok(
          (await bedroom()).dlna.actions.includes("Play"),
          "bedroom should receive the cast",
        );
        assert.ok(
          !(await living()).dlna.actions.includes("Play"),
          "living room must remain untouched",
        );
      },
      quit,
      () => t.diagnostic("cast cleanup also failed"),
    );
    await client.power("bedroom", false);
    assert.notEqual((await bedroom()).power, "Active");
    assert.equal((await living()).power, "Active");
  },
);
