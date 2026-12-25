import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { isAbsolute, join } from "node:path";

// Darwin sockaddr_un allows 103 bytes (Linux allows 107). Leave room for
// the caster's socket independently of how deep the test HOME or TMPDIR is.
export async function runtimeDirectory(
  base = process.env.RIMOKON_RAYCAST_TEST_RUNTIME_BASE || tmpdir(),
) {
  const prefix = join(base, "rimo-run-");
  const longest = join(prefix + "XXXXXX", "rimokon", "cast", "control.sock");
  if (!isAbsolute(base) || Buffer.byteLength(longest) > 103)
    throw new Error(
      "Set RIMOKON_RAYCAST_TEST_RUNTIME_BASE to a short private scratch directory for Unix sockets.",
    );
  return mkdtemp(prefix);
}

export async function withCleanup(run, cleanup, alsoFailed) {
  let failed = false;
  try {
    return await run();
  } catch (error) {
    failed = true;
    throw error;
  } finally {
    try {
      await cleanup();
    } catch (error) {
      if (!failed) throw error;
      alsoFailed();
    }
  }
}
