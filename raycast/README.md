# Rimokon for Raycast

Local development extension for macOS. It uses the `rimokon` CLI from v0.13.0 or later. **This extension is unpublished.**

## Commands

- **Turn TV on / off** — select the configured TV to control.
- **TV Volume** — set 0–100, step up or down, mute, unmute, or read the reported percentage. Rimokon sends audio commands to the speaker linked to that TV when it has one.
- **Cast File** — choose one or more local files. A saved `CAST_HOST` in Rimokon settings decides where they play, even if you select another TV in Raycast. Without that override, the selected TV receives the files.
- **Run Scene** — the selected TV is the default for TV commands on lines that don't name a TV. A line can name another TV. Cast controls act on the current player, and a saved `CAST_HOST` can override the destination for `cast play`. Choose a scene with a simple name (letters, numbers, underscore, or hyphen). Names conflicting with installed Rimokon commands are refused.
- **Switch TV** — remember which TV Raycast selects for its commands. The CLI's saved default and the Mac app's selection stay independent. Opening a command does not send an action. A removed TV selection requires choosing again.
- **Open Remote** — open `Rimokon.app`'s native remote window using `rimokon://remote`. Pick the TV in Rimokon's own remote.

Install the menu-bar app and CLI together with `brew install --cask eyadsibai/tap/rimokon`. For just the CLI, use `brew install eyadsibai/tap/rimokon`. Only **Open Remote** needs the app. Open Raycast Extension Preferences to provide an absolute path to `rimokon` if needed. The extension looks in `~/.local/bin`, `/opt/homebrew/bin` and `/usr/local/bin` by default.

## Local development

Use Node.js 22.22.2 or newer and Raycast on macOS. From this directory:

```sh
npm ci
npm test
npm run typecheck
npm run lint
npm run build
```

The lint command uses Raycast's ESLint configuration and Prettier directly, so it works offline. Build output is in `dist/`. No store/account lookup or publishing is necessary for these checks. Full store metadata validation with `ray lint` is deferred until publication is approved. To load the extension into a local copy of Raycast on a Mac, run `npm run dev`.

The unit tests invoke only a fixture executable and check exactly what it receives, including refused commands, private file paths on stdin, and timeout cleanup. The native Raycast window requires macOS; building on Linux does not test the app's actual rendering or event handling.

For the Go integration test, run `bash raycast/tests/run-simulator.sh` from the checkout in a sealed loopback-only namespace with a fresh scratch HOME, XDG directories and TMPDIR. Set `RIMOKON_NO_DISCOVERY=1` and `RIMOKON_TEST_OWN_NETWORK=1` inside the namespace. The script builds `rimokon` and `lg-sim` into a disposable directory, generates a small video with FFmpeg and exercises two simulated TVs. It needs `ffmpeg` and `ffprobe`. If the scratch path is long, point `RIMOKON_RAYCAST_TEST_RUNTIME_BASE` at a short private directory for the Unix socket.

Every device action uses Rimokon's exact named TV selector. Raycast strips one-off address and speaker overrides in both the old and new environment namespaces inherited from its launcher, while Rimokon itself reads the saved settings and applies its existing policies. Private file paths go on stdin with `--stdin`, and the extension does not copy CLI output or stderr into logs. A failure or timeout reports that the action may need checking before another attempt; it never retries a mutation on its own.
