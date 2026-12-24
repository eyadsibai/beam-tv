import assert from "node:assert/strict";
import test from "node:test";
import { openRemote } from "../src/rimokon.ts";

test("open the native remote in Rimokon's explicit app rather than changing the TV default", async () => {
  const calls = [];
  await openRemote(async (url, app) => {
    calls.push([url, app]);
  });
  assert.deepEqual(calls, [["rimokon://remote", "tv.beam.Beam"]]);
});

test("missing Rimokon app is actionable and the native error is not forwarded", async () => {
  await assert.rejects(
    openRemote(async () => {
      throw new Error("private path");
    }),
    (e) => /Rimokon.app/.test(e.message) && !e.message.includes("private path"),
  );
});
