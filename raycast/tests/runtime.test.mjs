import assert from "node:assert/strict";
import { rm, stat } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { runtimeDirectory, withCleanup } from "./runtime.mjs";

test("runtime directory fits Darwin and Linux sockets and rejects a long base before creating it", async (t) => {
  const base = process.env.RIMOKON_RAYCAST_TEST_RUNTIME_BASE || tmpdir();
  const dir = await runtimeDirectory(base);
  t.after(() => rm(dir, { recursive: true, force: true }));
  assert.ok(
    Buffer.byteLength(join(dir, "rimokon", "cast", "control.sock")) <= 103,
  );
  assert.equal((await stat(dir)).mode & 0o777, 0o700);
  await assert.rejects(
    runtimeDirectory(join(base, "long".repeat(30))),
    /RIMOKON_RAYCAST_TEST_RUNTIME_BASE/,
  );
});

test("a failed cast is not masked by its failed cleanup", async () => {
  const primary = new Error("cast failed"),
    secondary = new Error("quit failed");
  let reported = 0;
  await assert.rejects(
    withCleanup(
      async () => {
        throw primary;
      },
      () => {
        throw secondary;
      },
      () => reported++,
    ),
    (e) => e === primary,
  );
  assert.equal(reported, 1);
  await assert.rejects(
    withCleanup(
      async () => {},
      () => {
        throw secondary;
      },
      () => reported++,
    ),
    (e) => e === secondary,
  );
  assert.equal(reported, 1);
});
