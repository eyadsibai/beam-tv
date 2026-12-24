# Refactor plan for the Go code (#613)

> Rimokon was called Beam when this was written, and the old name is kept here.

**Status: proposal, for approval before any code moves.** Issue: [#613](https://github.com/eyadsibai/beam-tv/issues/613). Milestone: v0.11.0.

The Go code grew as a port beside the Python and bash programs. This plan says what changes, in which PRs, and in which order. Behaviour stays the same: no output, exit code, file or protocol changes, and no new features. The contract suites, the simulators and `beam-e2e-real` are the check.

All numbers below were measured on `main` at e1ca63f3 (21 December 2026), with `go list`, a `go/ast` scan of function lengths and a token-window clone finder (identifiers and literals normalised, 70-token windows). The scripts live outside the repo.

## 1. The current shape

| | Source (non-test) | Tests |
|---|---|---|
| Lines of Go under `core/` | 98,611 | 152,367 |
| Packages | 122 | |
| Files over 800 lines | 12 (one generated: `shared/apps/casefold.go`, 3 simulators) | 22 |
| Functions over 80 lines | 74 (6 over 150) | 83 |

There are no import cycles; Go forbids them.

### Largest files (source)

| Lines | File |
|---|---|
| 1,564 | `shared/apps/casefold.go` (generated Unicode table; leave) |
| 1,259 | `caster/broadcast.go` |
| 1,161 | `caster/player.go` |
| 1,064 | `cli/setup.go` |
| 1,015 | `caster/server.go` |
| 957 | `cli/cli.go` |
| 842 | `e2e/real/runner.go` |
| 1,023 / 972 / 943 | `sim/samsung`, `sim/lg`, `sim/atvremote` `sim.go` |
| 983 / 974 | `sim/simtest/simtest.go`, `contract/seal.go` |

By package: `cli` is 10,889 lines in 36 files, `caster` 9,667 in 28, `drivers/lg` 4,947 in 11, `shared/config` 4,814 in 18, `drivers/androidtv` 3,468 in 11.

### Longest functions (product code)

| Lines | Function |
|---|---|
| 411 | `drivers/lg/pipe.go` `runPipe` |
| 305 | `drivers/lg/grid.go` `gridType` |
| 285 | `cli/cli.go` `beam.run` |
| 213 | `drivers/androidtv/pipe.go` `session.Pipe` |
| 145 | `drivers/lg/local.go` `tvConf.fetchDevmodeToken` |
| 140 | `caster/broadcast.go` `member.look` |
| 124 / 100 | `caster/player.go` `queuePlayer.Do`, `queuePlayer.Poll` |
| 123 / 89 | `screen/tv.go` `Screen.openMoonlight`, `Screen.leaveMoonlight` |
| 121 | `drivers/lg/remote.go` `runRemote` |
| 117 / 114 / 103 | `cli/pipe.go` `sessionPipe`, `cli/screen.go` `peekIn`, `cli/cli.go` `command.do` |
| 114 | `dlna/cast.go` `cast` |
| 110 / 103 | `caster/relay.go` `relay.fetch`, `relay.serve` |

By area, the 74 are: simulators 15, `shared` 13, drivers 11, `cli` 10, `caster` 9, contract 5, `e2e` 4, others 7.

### Duplicated code

Confirmed clones (the finder also hit key tables and string lists; those are left out):

1. **The same file twice.** `cli/peek_wait_{linux,darwin}.go` and `installer/process_wait_{linux,darwin}.go` are identical but for the function name (82 lines).
2. **Unsupported stubs.** 35 driver methods only return `device.Unsupported(...)`: Chromecast 9, DLNA 9, CEC 5, Android TV 5, Samsung 7. The CEC and Chromecast blocks are token for token the same.
3. **The terminal remote.** `beam remote`'s read loop (raw mode, the key map, q / Ctrl-C / Ctrl-D, help) is written four times: `drivers/androidtv/remote.go`, `drivers/cec/remote.go`, `drivers/samsung/term.go`, and `drivers/lg/remote.go` with LG's typing and mouse modes on top.
4. **Address overrides.** `ANDROIDTV_HOST`, `CAST_HOST`, `LGTV_HOST` and `SAMSUNGTV_HOST` are read in 11 files: 5 drivers, 5 `cli` files and `caster/command.go`.
5. **Two registries.** `device/registry.go` (TVs) and `device/speaker.go` (speakers) are the same register/has/kinds/open code (41 lines each).
6. **`deadlineConn`.** The same type is in `dlna/net.go` and `shared/urlopen/urlopen.go`.
7. **Small helpers.** `asciiLower` (`cli/status.go`, `caster/relay.go`); `exists(path)` 4 times (`cli`, `caster`, `screen`, `shared/config`); a terminal `ask` in `cli/setup.go` and `screensetup/ask.go`; repeated connect-and-check blocks in `cli/screen.go`, `cli/apps.go` and `cli/tv.go` (3 to 4 copies of about 20 lines).
8. **Contract helpers.** `contract/lab_linux.go` and `contract/namespace_linux.go` share four blocks (namespace setup, about 60 lines).

**Between the CLI and the caster**, the overlap is not copied code but a process boundary: the caster runs `beam tv host`, `beam videos` and `beam on` as child processes (`caster/tv.go` `runBeam`, `caster/command.go`), as when they were separate programs. `contract/caster` stubs `beam` on PATH to test this. See question 4.

### Names from the old programs

- **`internal/py`**: 1,487 lines that reproduce Python's behaviour (`py.Object`, `py.Dumps`, `py.Strip`, `py.Repr`, `py.Truthy` and more). 147 source files in 44 packages import it, with 1,466 call sites; 13 of the 22 `shared` packages depend on it. It is the largest old name, and the code depends on what it does: byte-for-byte JSON and text output.
- **Comments.** 692 lines in 174 source files describe code by the old programs ("as the bash beam did", "lgtv's words", "tvcommon.py's"). `cli` has 127, `shared/config` 52, `drivers/samsung` 37, `drivers/cec` 37 and `drivers/lg` 33.
- **Identifiers and files.** `cli`: `bashDie`, `bashReadLine`, `bashSpace`, `bashQuote`, and the `voice` table whose `tool` field holds `lgtv`, `samsungtv` and `chromecast`. `atvemulatorhelper`: `pythonSpace`. `contract/desktop`: `InstallLegacyScreen`. Files: `drivers/lg/lgtv.go` (the LG apps and screen; `apps.go` since B) and `sim/simkit/pyhttp.go`.
- **Strings users see.** `lgtv: …` and `samsungtv: …` error prefixes, `LGTV_HOST`, `beam-core` as the log's component and as a shipped link, and `lgtv-peek-` temp dirs. These are behaviour. This plan keeps them (question 2 and 3).

### Awkward dependencies

- `internal/dlna` is both the `dlna` command (`dlna.Main`) and the DLNA library. `drivers/samsung`, `drivers/dlnatv` and `caster` import a command package to cast.
- `caster` imports `drivers/chromecast` for one call (`chromecast.Connect`).
- `cli` imports 9 driver packages. Most imports only register a driver, but 4 lines reach in: `lg.ErrUnconfirmed`, `lg.ErrSuperseded`, `cec.ErrAdapterTimeout` and a `*samsung.Driver` type switch with its errors in `setup.go`. It also has 34 `kind == "lg"`-style branches.
- `drivers/speakerutil` is a `util` package; `doctor` imports it.
- `cli` depends on 45 internal packages and `caster` on 19. That is expected for the command layer, but it means any move ripples into `cli`.

## 2. The target layout

The layout stays flat and close to today's. What moves is small; most of the work is inside files.

```
core/cmd/beam                 the one program; dispatch by name (unchanged)
core/internal/
  cli/                        beam's commands: parse, resolve the TV, run, print
  caster/                     beam cast and its service (files split by concern; same package)
  dlna/                       the dlna command only (Main, cast, tty)
  screen/ screensetup/        wireless screen
  doctor/ mcp/ mpris/ web/ sleeptimer/ installer/   one feature each (unchanged)
  device/                     Driver, Session, capabilities, errors, one generic registry,
                              embeddable "can't" stubs, the address override table
  drivers/<kind>/             one package per TV or speaker kind
  drivers/speaker/            what the speaker drivers share (was speakerutil)
  shared/
    jsonv/                    the JSON value model: Object, Number, Load, Dumps, Truthy, Str (from py)
    textfmt/                  Beam's text rules: Strip, Fields, Lower, Repr, ShellQuote, decoding,
                              digits, Int, ParseFloat, stdin lines, OS error text, paths (from py)
    weburl/                   SplitURL, Join, Quote, Unquote, CheckNetloc (from py)
    dlna/                     the DLNA library: SSDP, player, MIME, net (from internal/dlna)
    proc/                     WaitExit(pid): the non-reaping wait (from cli and installer)
    term/                     raw terminal, plus the shared remote read loop
    …                         the rest unchanged (castv2, config, discover, library, ws, …)
  sim/ contract/ e2e/ ci/     test infrastructure (unchanged, but for names)
```

`internal/py` is deleted at the end. Its names go because nobody new knows what `py.Truthy` means. What it does stays: the output must not change.

Rules for every PR, written into `CONTRIBUTING.md` in the last one:

- A comment says what the code does and why. Name an old program only when compatibility is the only reason for odd behaviour; then say "kept for scripts that parse it", not "as lgtv did".
- No new `util` packages. A helper used by one package stays in it.
- Driver-specific errors the CLI checks become `device` errors, so `cli` imports drivers only to register them.

## 3. The PRs

Six PRs, one area each, off `main`, no stacks. A PR moves code and renames; it does not change behaviour. If one turns up a bug, the bug gets its own issue and a failing test first, not a fix in the refactor.

Every PR has the same base gate: `gofmt`, `go vet` (Linux and darwin), `go test -race ./...` with `BEAM_CONTRACT_STRICT=1`, the contract suites (`contract-go` and `contract-one-loopback`), the simulator e2e job, both Nix checks, the macOS jobs (each PR touches darwin files), and a diff of `beam --help` and every `beam help <topic>` before and after. The rows below add to it.

| # | PR | Scope | Packages touched | Waits for | Risk | Gate added | Size |
|---|---|---|---|---|---|---|---|
| A | **Shared foundations** | Add `shared/value`, `shared/text` and `shared/weburl` with `py`'s code and tests. `py` becomes thin forwarding (type aliases, one-line wrappers), so no importer changes yet. Add `shared/proc`; use it in `cli` (peek) and `installer`. Move `deadlineConn` into `shared/netdial`. Make one generic registry in `device` for TVs and speakers. Share the namespace helper in `contract`. | `py`, new `shared/{value,text,weburl,proc}`, `shared/netdial`, `shared/urlopen`, `dlna/net.go`, `installer`, `cli/peek_wait_*`, `device/registry.go`, `device/speaker.go`, `contract/{lab,namespace}_linux.go` | #610 | Low: no importer changes; `py`'s tests run against the new packages | `py`'s Python-parity tests move with the code and pass unchanged | M |
| B | **Driver plumbing** | Embeddable stubs in `device` (`device.NoApps`, `NoInputs`, `NoKeys`, …) replace the 35 stub methods. One remote read loop in `shared/term`; Android TV, CEC and Samsung use it, and LG keeps its modes on top of it. One address-override table in `device` (`device.HostOverride(kind)`), used by the drivers, `cli` and `caster`, with the same names and precedence. `lg.ErrUnconfirmed`, `lg.ErrSuperseded`, `cec.ErrAdapterTimeout` and the Samsung pairing errors become `device` errors; `cli` stops reaching into drivers. Split `internal/dlna` into `shared/dlna` and the command. Rename `speakerutil` to `drivers/speaker` and `lgtv.go` to `apps.go`. Drivers move off `py`, and their comments are rewritten. | `device`, `drivers/*`, `shared/term`, `shared/dlna` (new), `dlna`; in `cli`, the 4 driver-reaching lines and the 5 override reads; `doctor` (import); `caster/command.go` (override) and import lines, `cmd/beam`, `internal/ci` path tests, `core/DRIVERS.md` | #643, #460 | Medium: the remote loop and overrides touch every TV | `contract/{lg,samsung,androidtv,cec,chromecast,dlna,speakers,mpris}`; `beam remote` key-map tests per kind; one `beam-e2e-real` run on the LG, on your word | L |
| C | **LG and Android long functions** | Split `runPipe` (411), `gridType` (305), `fetchDevmodeToken` (145), `runRemote` (121), `youtubeScreen` (87) and Android TV's `session.Pipe` (213) and `adbCommand` (87) into named steps, each under 80 lines. No logic changes; the grid and pipe guards #610 adds must stay green. | `drivers/lg`, `drivers/androidtv` | B, #643 and any #617 follow-up | Medium: concurrency in the pipe (`tv.mu`, pointer flush) | `-race -count=20` on `drivers/lg` and `drivers/androidtv`; `contract/{lg,androidtv,androidemulator}`; the Android emulator job; `beam-e2e-real` pipe and typing checks, on your word | M |
| D | **CLI** | Split `cli.go` (957): dispatch, TV resolution, the environment export, and `beam.run` (285) and `command.do` (103) into steps. Split `setup.go` (1,064) by phase: discover, pair, write. Share the connect-and-check block in `screen.go`, `apps.go` and `tv.go`, and `ask` with `screensetup`. Rename `voice` to `wording` and `tool` to `prefix` (the strings stay), and `bashDie` and the other `bash*` helpers to what they do. Move off `py`, and rewrite the 127 old-program comments. | `cli`, `screensetup` (ask) | A, B; #437 and #168 can merge before or after (they touch 3 lines of `cli.go` and add new files) | Medium: `cli` is where output is made | `contract/beam`, `refusals`, `completions`, `status`, `setup`, `scenes`, `apps`, `settings`; byte-compare `beam status --json` against the simulators before and after | L |
| E | **Caster** | Split `broadcast.go`, `player.go` and `server.go` into files by concern, in the same package: queue, poll, broadcast members, stream server, HTTP handlers. Split `member.look` (140), `queuePlayer.Do` (124), `Poll` (100), `relay.fetch` (110), `relay.serve` (103), `finder.find` (93) and `Service.loop` (87). If `chromecast.Connect` can sit behind a `device` interface with no change in what is sent, `caster` stops importing `drivers/chromecast`; if not, it stays. Move off `py`; rewrite comments. | `caster` | A, B, #638 | Medium: timing in poll and broadcast | `contract/caster`, `-race -count=20 ./internal/caster`, the LG simulator's load-sequence cases; `beam-e2e-real` cast to the LG, on your word | L |
| F | **Last names; delete `py`** | Move every remaining package (`shared/*`, `sim/*`, `contract/*`, `e2e`, `mcp`, `web`, `doctor`, `mpris`, `screen`, `sleeptimer`, `atvemulatorhelper`) off `py`. Delete `internal/py`. Rename `pyhttp.go`, `pythonSpace` and `InstallLegacyScreen`. Rewrite the remaining old-program comments. Add the comment and package rules to `CONTRIBUTING.md`; update `docs/go-redesign.md`'s layout. Add an `internal/ci` test that fails if a `py` import or an `as the bash beam` comment comes back. | many, but import lines and comments only | A to E | Low: mechanical | The full base gate | M |

Why this order:

- **A first.** It touches no file any open PR touches, and gives later PRs the new names. Because `py` only forwards for a while, B to E can each move their own packages off it. Nobody has to merge one 147-file rename against open work.
- **B and C after the LG pipe (#643) and the Sonos audit (#460).** Those are the only open product changes in `drivers/lg` and `drivers/sonos`. #643 also touches `device/device.go`; B adds new files in `device`, not edits there.
- **D can go before or after #168 and #437.** They touch 3 lines of `cli.go` and add `window.go` and `window_ipc.go`; D leaves those files alone.
- **E after #638.** #638 edits `broadcast.go`, `player.go`, `service.go` and `tv.go`, the files E splits. #645 (v0.12) should start after E merges, or rebase onto it; tell its owner.
- **All before v0.12 work starts on `caster`, `device` and `cli/status.go`.** The remote design ([PR #637](https://github.com/eyadsibai/beam-tv/pull/637)) adds session IDs to the caster's watched state, capability-derived actions from `device`, and a daemon (#185). Those land on the new layout, not across a move.
- **#621 (remove `beam settings migrate`, v0.12) deletes `shared/config/legacy.go`.** No PR here touches it.

A to F is about 6 PRs over the v0.11.0 milestone. If you prefer fewer and bigger PRs, B and C can go together, and so can D and F.

### Changes since approval

- **Package names.** A shipped `shared/text` and `shared/value`. Moving the drivers off `py` showed that those names collide with ordinary locals and functions called `text` and `value`, in about 65 and 44 of `py`'s 159 importers. B renames them `shared/textfmt` and `shared/jsonv`, before anything but `py` imports them.
- **B is split.** Thirteen open PRs touched B's packages on 22 December 2026. B now does only what none of them touches:
  - the "can't" stubs. They replace 18 methods; the rest have their own wording or apply only sometimes.
  - the package rename above.
  - moving Android TV, CEC, Chromecast, DLNA, Samsung, HEOS, MusicCast and `speakerutil` off `py`.
  - renaming `lgtv.go` to `apps.go`, and its grab-bag test file `lgtv_test.go` to `lg_test.go`.
- **B2 waits for #643, #650, #649 and #662.** It takes the rest of B: the address-override table, the CLI's driver errors, the DLNA library split, `speakerutil`'s rename, LG and Sonos off `py`, and the comments.
- **The shared remote loop is dropped.** The four remotes' setups interleave different steps: Android connects mid-setup, and LG restores the terminal under its lock. Their read loops also differ on purpose: CEC polls and retries on bus errors, and Android types text and ends when the TV goes away. A helper would save about four lines each.

## 4. What is deliberately left alone

- **Behaviour users see**: the `lgtv:` and `samsungtv:` prefixes, `LGTV_HOST` and the other variables, `beam-core` in logs and as a link, the `dlna`, `cast` and `tv-screen` names, and temp-dir names. Changing them is a feature decision (questions 2 and 3).
- **The caster calling `beam` as a child process.** The contract tests use it as a seam (question 4).
- **The old-config converter** (`shared/config/legacy.go` and the `LegacyConfig` checks in `cli`, `caster` and `dlna`). #621 deletes it in v0.12.
- **The simulators' size.** `sim/*` are long because each models a device, and they stay independent of the drivers so a driver bug can't hide in its own test. Their shared `set` scaffolding already lives in `simkit`. The wire code in `sim/atvremote` repeats `shared/pbwire` and `remotev2` on purpose.
- **Test files.** 22 are over 800 lines (`caster/guard_test.go` is 2,113). They move with their packages but are not split, so #610 and other test work don't conflict.
- **`e2e/real`, `contract/seal.go` and `internal/ci`.** They are new or test-only, and #610 is working in them.
- **Generated tables** (`casefold.go`, `mimetable.go`, key tables).
- **Package-level redesign** (a `features/` folder, sub-packages inside `caster`). The flat layout is idiomatic Go, and moves would conflict with everything for little gain.

## 5. Open questions

1. **How to retire `py`.** Option one: forwarding first, then each area moves off it in its own PR (A to F). Option two: one mechanical rename of all 147 files, done by a script that open branches rerun. **Recommendation:** forwarding. It spreads the churn into PRs that touch those files anyway, and nobody's branch breaks on a given day. The names `value`, `text` and `weburl` are open to change.
2. **The per-kind wordings** (`lgtv: vol failed: …`, `samsungtv: …`). `cli/voice.go` says the table goes "when every driver is in Go", which is now. Removing it changes output that contract tests and maybe scripts check. **Recommendation:** not in #613. Open a v0.12 issue for one wording for every TV, with a release note. #613 renames the table and its fields only.
3. **The `beam-core` link.** It was to stay "one release" (#353). It still ships in AUR, Homebrew and Nix, and `cmd/beam` keeps its help. **Recommendation:** not in #613. Open a v0.12 issue to retire it with `tv-screen`, after checking the bar, the Mac app and the scenes no longer run it.
4. **The caster running `beam` as a child process** for `tv host`, `videos` and `on`. In-process calls would drop a process and three parsers, but `contract/caster` stubs `beam` to test them. **Recommendation:** leave it for the daemon (#185), which changes this boundary anyway.
5. **Capability interfaces.** B's embeddable stubs keep today's `Session` interface, which every driver must fill in. The remote design wants actions "derived from driver interfaces". Small optional interfaces (`AppLister`, `InputSwitcher`, `KeyPresser`) would serve that better, but they change how `cli` decides what to say. **Recommendation:** stubs in B; optional interfaces with the v0.12 remote work (#453, item 3).
6. **Real-TV runs.** **Recommendation:** one `beam-e2e-real` run each after B, C and E merge, on the LG, with your go-ahead each time. No speakers. A, D and F rely on the simulators.
7. **When to start.** The issue says after #610. A touches nothing #610 does. **Recommendation:** start A as soon as you approve this plan; start B to F after #610 merges.
