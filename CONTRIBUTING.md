# Contributing to Rimokon

Issues and pull requests are welcome, especially [reports of which TV models work](https://github.com/eyadsibai/rimokon/issues/new?template=tv_report.yml), [letter-grid layouts for more apps](https://github.com/eyadsibai/rimokon/issues/new?template=grid_layout.yml), and more TV brands.

A change people will notice also updates the README or [the guides](docs/), [the agent skill](skills/rimokon/SKILL.md) and, if it shows there, [the website](site/index.html), in the same PR. They describe what Rimokon does; how it does it belongs here.

A command's entry in the help has a line above it that isn't printed, with the few words tab completion shows: `= shot: a screenshot of the TV`. After changing one, write the shells' files again, in `core`: `RIMOKON_GOLDEN=write go test ./internal/cli -run TestCompletionsHaveTheCommands`.

Rimokon was called Beam until v0.13.0. New text says Rimokon. `TestDocumentsSayRimokon` in `core/internal/ci` fails when a document says Beam, unless the words are on its list with a reason.

A change to how the website, the logo or the README looks follows [the design system](docs/design.md): the colours, the type and the rules for using them.

Everyone taking part follows the [code of conduct](CODE_OF_CONDUCT.md). Found a security problem? Report it privately, as [SECURITY.md](SECURITY.md) explains, never in a public issue.

For changes to the panel, Remote or Cast, start with the [approved v0.12 design](docs/design/remote-controls.md). Link the relevant [action](docs/design/remote-controls.md#what-goes-where) in your PR and show which device received the command. For layout changes, include English and Arabic views. Keep the [interactive example](site/remote-study.html) and the brief in sync when a design decision changes.

## Contributor jobs

Good places to start. Please comment on the issue before you start, so two people don't do the same work.

| Area | Difficulty | What to do |
| --- | --- | --- |
| Your own TV | Easy | [Report what works on your model](https://github.com/eyadsibai/rimokon/issues/new?template=tv_report.yml) |
| On-screen keyboards | Easy | [Send the letter grid of an app](https://github.com/eyadsibai/rimokon/issues/new?template=grid_layout.yml). You need an LG TV with that app |
| Android TV | Easy, help wanted | [#82: check on a real TV what the emulator showed](https://github.com/eyadsibai/rimokon/issues/82). You need an Android TV or Google TV |
| Android TV emulator | Small, good first issue | [#83: try it on macOS and arm64 Linux](https://github.com/eyadsibai/rimokon/issues/83). You need one of them; [how it works](#the-android-tv-emulator) |

More may be open under [good first issue](https://github.com/eyadsibai/rimokon/issues?q=is%3Aissue%20is%3Aopen%20label%3A%22good%20first%20issue%22) and [help wanted](https://github.com/eyadsibai/rimokon/issues?q=is%3Aissue%20is%3Aopen%20label%3A%22help%20wanted%22). Leave the ones labelled `status: in progress`: someone is already on them.

## How Rimokon is put together

The single Go executable `rimokon` handles every TV, speaker, caster and screen command. Compatibility names also work as links to the same executable and list their commands with `--help`:

| Tool | What it does |
|---|---|
| `rimokon` | One command for all of it: `rimokon setup`, `status`, `tv`, `cast`, `vol`, `screen`, `firewall`, and scenes you write (`rimokon movie`). `rimokon mpris` puts the TV in your desktop's media keys and player widget |
| `cast` | A background DLNA caster: a queue that survives restarts, resume where you stopped, subtitles from `.srt` files or the video itself, web links through `yt-dlp`, and hardware 4K 10-bit HEVC transcoding (VA-API or NVENC, VideoToolbox on a Mac, with a CPU fallback) |
| `dlna` | A small UPnP/DLNA client and HTTP Range server, with no dependencies. Written in Go, in `rimokon` |
| `tv-screen` | The compatibility name for `rimokon screen`. The TV as a wireless screen, with Sunshine and Moonlight: **extend** (a 4K@60 extra Hyprland monitor with its own workspaces) or **mirror** (the TV shows your screen). Opens Moonlight on the TV straight into the stream, switches layouts live, routes the audio, and puts the TV back on what it was showing when you stop. [Setup](docs/wireless-screen.md) |
| `apps/linux` | The [remote app for Linux](docs/omarchy-and-mac.md#the-remote-and-the-caster-on-linux): the floating remote and the caster, a [Quickshell](https://quickshell.org) app that `rimokon remote --window` and `rimokon cast --window` open. Its own `Rimokon/` style and widgets follow the Omarchy theme inside Omarchy. In English and Arabic; `core/internal/contract/linuxapp` loads it offscreen |
| `eyad.rimokon` | The [Omarchy bar widget](docs/omarchy-and-mac.md#on-the-omarchy-bar): its panel opens the remote app. Plus a **TV** submenu in the Omarchy menu. In English and Arabic |
| `Rimokon.app` | The [macOS menu-bar app](docs/omarchy-and-mac.md#on-a-mac-the-menu-bar-app): power, volume, scenes and the TV picker in the menu bar, and the same remote and caster windows |

Each TV kind is a Go driver in `core/internal/drivers` and its public commands are in `rimokon tv`. The shared config package resolves device names, kinds and settings. `dlna` provides UPnP for casting-only TVs; the speaker drivers are `sonos`, `heos` and `musiccast`. The command entry point is `core/cmd/rimokon`.

## Logging

All of Rimokon writes one log, `~/.local/state/rimokon/beam.log`, in one line format: time, component, level, pid, message ([what users see](docs/using-beam.md#the-log)). New code logs through the helper for its language, never its own file:

| Where | How |
|---|---|
| Go | `rimokonlog.LogSafe("beam-core", "INFO", "safe words", err.Error())` (`core/internal/shared/rimokonlog`) |
| QML, the Mac app | `svc.log(level, message)` and `logFailure` (through `rimokon log plugin LEVEL --stdin`, which redacts it all); `BeamLog.write("mac", "WARN", safe: ..., message)` in `BeamLog.swift` |

Levels: `ERROR` something failed, `WARN` something odd that Rimokon got past, `INFO` what happened (a command, a connection, a cast starting), `DEBUG` detail for a bug hunt, written only with `RIMOKON_DEBUG=1` or `RIMOKON_LOG_DEBUG=1` in the environment, or `debug = true` under `[log]` in the config. Something that runs every few seconds logs at `DEBUG`.

Never log a link, a search, typed text, a file name or path, a library title, anything from stdin, a key, a token or a MAC address. Every helper takes two parts:

- **safe**: words your code chose, kept as they are. Only Rimokon's own words go here: a command's verb, a state, a count, an IP address, a TV's name, a path from a fixed set. Never an argument, a file name, an error's message or anything a person typed.
- **message**: anything else (an exception's text, a tool's stderr), which always goes through the redactor (`rimokonlog.Redact`, `BeamLog.redact`). It takes out links, quoted text, paths and file names, MACs, keys and any `token=` value (and, the TV pairing keys and tokens in `~/.config/rimokon/keys/` wherever they are; library tokens are the library code's to scrub), but it can't know a title or a search that's neither quoted nor a path: when free text may hold one, log your own words instead (as `LibraryError`'s and cast's `NamedError`'s `log_message` do).

The Go and Swift redactors have the same rules. Change them together, with a case in `tests/redact_corpus.json`, which both run (the Swift one in CI's macOS job). The [Go logging contracts](core/internal/contract/logs) and the log replay tests in `core/internal/cli` run flows with secrets in their input (links, searches, typed text, file names, library titles, the bundle) and fail if one reaches the log; add a flow there when you add one that takes private input. The Go contracts for [MCP](core/internal/contract/mcp) and the [web remote](core/internal/contract/web) check their logs and command lines for private input.

## The Go core

Rimokon is implemented as one Go `rimokon` program with a driver per TV kind ([the design](docs/go-redesign.md), [#81](https://github.com/eyadsibai/rimokon/issues/81)), for fast starts and standalone packaging. `core/` is one Go module. The standard library is the default; the maintainer approved the pinned and vendored go-toml/v2 dependency for TOML settings in #326. Builds and tests use the committed vendor tree without downloading modules. For Home Assistant (#49) the MQTT 3.1.1 client is Eclipse Paho Go v1.5.1 under the Eclipse Distribution License 1.0 (BSD-3-Clause). Its LICENSE, NOTICE.md and edl-v10 and the licences of its dependencies ship in `core/vendor`. The broker in the contract tests uses the packet codec from that same client. The TOML vendor tree contains the pinned Go source, grammar and license. To regenerate it, run the following from the checkout root. The removed upstream files are development scripts, repository metadata and project documentation.

```sh
go -C core mod vendor
(
    cd core/vendor/github.com || exit
    rm -- eclipse/paho.mqtt.golang/.gitignore eclipse/paho.mqtt.golang/CODE_OF_CONDUCT.md \
        eclipse/paho.mqtt.golang/CONTRIBUTING.md eclipse/paho.mqtt.golang/README.md \
        eclipse/paho.mqtt.golang/SECURITY.md gorilla/websocket/.gitignore gorilla/websocket/README.md
)
(
    cd core/vendor/github.com/pelletier/go-toml/v2 || exit
    rm -- .dockerignore .gitattributes .gitignore .golangci.toml .goreleaser.yaml \
        AGENTS.md CONTRIBUTING.md Dockerfile README.md SECURITY.md \
        capability_baseline.txt caps.sh ci.sh test-go-versions.sh
)
```

Keep the upstream license, grammar and Go source unchanged.

| Path | What it is |
|---|---|
| `core/cmd/rimokon` | The entry point; runs the public command or a compatibility alias according to its invocation name |
| `core/internal/cli` | The Go `rimokon`: its options, which device a command goes to, the commands it has so far, and each ported kind's wording (`voice.go`) |
| `core/internal/device` | What every driver offers: `Driver` and `Session`, the optional interfaces (`Waker`, `PowerOff`, `AppResolver`, `Pointer`, ...), the errors every driver returns (`ErrOff`, `ErrUnreachable`, `ErrNoAnswer`, `ErrRefused`, `ErrNotPaired`, `ErrCantDo`), and the registry of drivers by kind |
| `core/internal/drivers/lg` | LG webOS: the `Driver` and `Session`, with grid typing, `pipe`, `remote`, Developer Mode, YouTube and the screen, every LG command (`rimokon tv <command>`) |
| `core/internal/drivers/samsung` | Samsung Tizen: REST for what the TV is and its apps, the remote WebSocket (pairing, keys, the app list), and DLNA for the volume |
| `core/internal/shared/...` | What drivers share: `ws` (a WebSocket client), `connect` (the staggered connect), `wol`, `discover` (mDNS, the MAC from the neighbour table), `pair` (pairing keys), `previous` (what was on before an app), `image` (screenshots), `youtube`, `apps` (the apps Rimokon knows, your favourites among them and which a TV can open, and what to call the app on a TV's screen), `term` (the raw terminal for remotes), `library` (the Jellyfin and Plex servers Rimokon plays from), and `config`, which reads `~/.config/rimokon/config.toml` and the learned file for settings-dependent commands |
| `core/internal/screensetup` | `rimokon screen setup` (each check and what to do next, and what it does after a yes) and `rimokon screen pair` (the PIN and the login go to Sunshine on this computer only, once its certificate is checked, and into no log or command line) |
| `core/internal/doctor` | `rimokon doctor`'s checks, which only look: no check writes a file, asks a TV anything past a connection on its port, or waits without a limit. It reports the runtime tools and optional tools used by each feature |
| `core/internal/sleeptimer` | The sleep timer: a systemd user timer, or a process that waits, and the record that says which TV it's for. Only `rimokon`'s `main` gives it the program to start (`Self`), so a test can't start itself over and over; a package whose tests could be started as `rimokon` has a `TestMain` that exits at once when they are |
| `core/internal/mcp` | `rimokon mcp`, the MCP server for AI apps. `mcp.json` is what it says of its tools, and what it checks their arguments against. It runs `rimokon` for each, with `shared/command` |
| `core/internal/web` | `rimokon web`, the remote for phones, and what the browser extension talks to. `web.html` and `send.html` are its pages, built into the program. `actions.go` is all that the page may have Rimokon do: each action checks its whole request and runs one `rimokon` or `cast` command |
| `core/internal/dlna` | `dlna`, over `core/internal/shared/dlna`: the DLNA library that the drivers and the caster call (volume, mute, state, seek, the player), which returns errors instead of exiting |
| `core/internal/shared/textfmt`, `jsonv`, `weburl` | The fixed rules Rimokon's output follows, so it keeps the same bytes: `textfmt` for whitespace, lower case, quoting, decoding, digits, stdin lines and how an OS error prints; `jsonv` for JSON read and printed with its keys in order; `weburl` for splitting, joining and quoting links. They follow CPython's rules, held to a frozen transcript (`textfmt/testdata`). `core/internal/py` only forwards to them until its last importers move (#613) |

To add a TV or speaker driver, start from [core/DRIVERS.md](core/DRIVERS.md): the interfaces, the wording table, the contract tests and the rules that keep tests off real devices.

`install.sh` builds `.local/bin/beam` from `core/cmd/rimokon`, and `rimokon` starts the same file. `cast`, `dlna` and `tv-screen` are relative links. Rebuild a source checkout after pulling. The Go contract and package smoke tests exercise the actual binary.

## Tests

From the repository root, run the native suite on Linux with working unprivileged user and network namespaces. The documented Linux `-race` commands require cgo enabled (`CGO_ENABLED=1`, or its enabled default) and a C compiler such as gcc or clang on `PATH`:

```sh
BEAM_NO_DISCOVERY=1 RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1 go -C core test -race -count=1 ./...
gofmt -l core/cmd core/internal        # must print nothing
go -C core vet ./...
GOOS=darwin go -C core vet ./...
```

**No test may find a device on your network.** Every test runs with `BEAM_NO_DISCOVERY=1`, which turns off each way Rimokon looks for a device it wasn't given the address of: an LG TV's mDNS lookup of `LGwebOSTV.local`, `rimokon discover` and `rimokon setup`'s search (SSDP, Cast mDNS and the port sweep, which also find Sonos, HEOS and MusicCast speakers), an Android TV's adb mDNS lookup (and `ADB_MDNS=0` for an adb server it starts), and Wake-on-LAN broadcasts past loopback (a TV on 127.x still gets its packet on loopback). With it set, those searches find nothing and fail with their usual error. Explicit addresses can still be used by commands, so a test must also use a scratch profile containing only its synthetic devices. Any value but empty or `0` turns it on. It exists because blanking a TV's address, as every test does, is exactly what sends Rimokon looking for a TV on the LAN: once, a test played a video on a real TV that way.

Each Go test package sets `BEAM_NO_DISCOVERY=1` in `TestMain`, directly or through a shared harness. The CI inventory checks the Linux and macOS test packages, including newly added packages. For a package without other setup, use `testguard.Main(m)` from `core/internal/testguard`. New Go tests use [the contract harness](core/internal/contract/contract.go) for scratch homes, children and simulators. Its `Home` sets discovery off, and `discover.Off` disables discovery by default in Go test binaries even when the environment variable is absent or empty. Every scratch environment must keep the switch on. The suites that test discovery or Wake-on-LAN turn it off only after the native [lab checks](core/internal/contract/labcheck.go), [external emulator checks](core/internal/contract/emulator_network.go) or native E2E network guards verify the isolated network. Linux uses a private user/network namespace and hides the host name-service and desktop Unix sockets in a private mount namespace. A network namespace alone isn't enough: the host's Unix sockets could still send a name lookup through avahi, D-Bus, resolved, nscd or mDNSResponder. The guards verify the interfaces, routes and sockets before allowing discovery. See [Adding a driver](core/DRIVERS.md) and the [native discovery contracts](core/internal/contract/discover). `RIMOKON_TEST_OWN_NETWORK=1` makes a missing private network fail, and `RIMOKON_CONTRACT_STRICT=1` makes missing fixture prerequisites fail instead of skip. macOS runs the applicable loopback suites with discovery off; the dedicated Darwin Nix DLNA check verifies its restricted local-only sandbox. Linux's `RIMOKON_TEST_ONE_LOOPBACK=1` also exercises the single-address path used on macOS. Never work around a failed seal by running the test on the host network.

CI also runs ShellCheck, a QML syntax check, the plugin and translation checks, native installer round trips, and the [Ubuntu, Debian and Fedora install](docs/install.md#ubuntu-debian-fedora) in fresh containers (`scripts/distro-check` runs that section's commands as written, so a change to them is tested; try it with `podman run --rm -v "$PWD:/src:ro" fedora:latest /src/scripts/distro-check`, never outside a container). The [completion contracts](core/internal/contract/completions) check every subcommand in each command's `--help` against the bash, fish and zsh completions, so a new subcommand needs adding to all three. `tests/zsh_complete.zsh` drives zsh's completion on a pty. The skill test checks that every command [the agent skill](skills/rimokon/SKILL.md) mentions is in its tool's `--help`. The [browser extension](extension/README.md) is plain JavaScript with no build step and no dependencies: the [frontend contracts](core/internal/contract/frontend) check its manifest, its permissions and, with Node installed, pairing and bookmarklet code. The web contract suites drive `rimokon web`'s `/cast` and `/tvs` over HTTP with a stand-in `cast`.

Run the same ShellCheck 0.11.0 that [CI pins](.github/workflows/ci.yml):

```sh
shellcheck scripts/tv-emulator tests/e2e/run scripts/distro-check install.sh packaging/install-shared.sh packaging/aur/install-files.sh packaging/aur/check-files.sh .local/share/bash-completion/completions/beam tests/own-network.sh .github/ci-plan.sh .github/apt-install.sh .github/apt-media-cache-key.sh .github/linux-check.sh
```

CI verifies the pinned ShellCheck archive before running it. It also runs the native source inventory and independently frozen protocol checks:

```sh
go -C core test -count=1 ./internal/ci -run '^(TestRepositoryHasNoPython|TestNoPythonGuardFixtures)$'
go -C core test -count=1 -v ./internal/ci -run '^(TestFrozenProtocolFixtureCorpus|TestFrozenOracleCorpusRejectsMissingChangedExtraAndLinkedFiles|TestFrozenProtocolOracleScheduled)$'
```

The full native suite uses Bash with `complete` and `compgen`, fish, zsh, Node, jq, FFmpeg and ffprobe, OpenSSL and Git; Linux also uses util-linux, iproute2 and dbus-daemon for its private fixtures; where util-linux isn't on the PATH, as in the Nix check, `RIMOKON_TEST_UNSHARE` and `RIMOKON_TEST_MOUNT` name its `unshare` and `mount` for the settings' full-disk test. The native package builders declare their actual test tools in `flake.nix` and the AUR source recipe. The QML syntax check uses Qt's `qmlformat`. A deliberately scoped local run can omit tools it does not use; the required CI runs exercise their specified prerequisites. The Go test result cache can miss edits to QML, Swift, examples and workflow files outside `core/`. Use `-count=1` for those source checks, as CI does.

A failed manually run workflow must be fixed and rerun successfully for the PR's current head before merging, even when a later check with the same name passes.

### Contract tests

The Go suites in [core/internal/contract](core/internal/contract/contract.go) run the real installed CLI in scratch homes. Each test checks the user-visible output, exit status and observable simulator or stand-in effects. They seal network access and reject non-loopback fixture addresses. A new Go command or device uses Go tests. Historical expected strings and settings files are preserved in fixtures even though the old implementations have been removed.

```sh
cd core
BEAM_NO_DISCOVERY=1 RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1 go test -race -count=1 ./internal/contract/...
BEAM_NO_DISCOVERY=1 RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1 RIMOKON_BIN=/absolute/path/to/rimokon go test -count=1 ./internal/contract/...
```

`RIMOKON_BIN` selects a packaged binary for the contract tests. Without it, the harness builds `core/cmd/rimokon` with the release's Go settings. `RIMOKON_TEST_ONE_LOOPBACK=1` exercises the single-address path used on macOS. These Linux commands require the namespace-backed harness for simulator commands. On macOS, use the applicable discovery-off loopback suites; never grant real network access to a routine test. See [Adding a driver](core/DRIVERS.md) for the network and process helpers.

- Devices: [LG](core/internal/contract/lg), [Samsung](core/internal/contract/samsung), [Android TV](core/internal/contract/androidtv), [Cast](core/internal/contract/chromecast), [DLNA](core/internal/contract/dlna), [CEC](core/internal/contract/cec) and [speakers](core/internal/contract/speakers). Android TV uses the remote-v2 simulator and a stand-in for `adb`; its protocol golden vectors are in `tests/fixtures/atvremote`.
- Settings, lifecycle, discovery and CLI: [settings](core/internal/contract/settings), [TOML configuration and explicit conversion](core/internal/contract/config), [discovery](core/internal/contract/discover), [setup](core/internal/contract/setup), [scenes](core/internal/contract/scenes), [status](core/internal/contract/status), [logs](core/internal/contract/logs), [doctor and menu](core/internal/contract/rimokon), [refusals](core/internal/contract/refusals) and [last act](core/internal/contract/lastact).
- Apps and private input: [apps](core/internal/contract/apps), [app buttons](core/internal/contract/appbuttons), [Info key](core/internal/contract/infokey), [MCP](core/internal/contract/mcp), [web](core/internal/contract/web) and [media libraries](core/internal/contract/library).
- Casting and screen: [caster launcher](core/internal/contract/castlauncher), [desktop screen](core/internal/contract/screen), [screen on the TV](core/internal/contract/screentv), [screen setup](core/internal/contract/screensetup) and [MPRIS](core/internal/contract/mpris).

The Go contracts and native unit packages contain the former standalone test cases. The required Linux `test` gate includes the full native Go race job, the build and vet on go.mod's minimum Go (`go-minimum`), the release-artifact contract job, the one-loopback job, simulator E2E, the distro matrix and the release's arm64 contract run (`release-arm64`) whenever the plan schedules them. `release-arm64` runs the release workflow's own arm64 steps on an arm64 runner: nightly and by hand, and on a pull request that changes `release.yml` or `ci.yml`. Like the macOS jobs, it stays off ordinary pull requests and pushes. A release already needs a nightly or manual CI run on the tagged commit for the macOS jobs; that run includes `release-arm64`, so check that it passed before tagging, or the tag is still the first arm64 test of what was merged since the last nightly. Packaging checks exercise the same checked native artifact. There is no separate development-language test planner. The Linux `contract-go` and `contract-one-loopback` jobs each run two independent matrix jobs: `other`, the other contract packages, and `caster`, two measured groups of the caster's top-level tests side by side. The `go` job is two as well: `contracts`, all contract packages with the caster's in its two groups, and `rest`, every other package. The planner discovers the actual Go tests, examples and fuzz seed cases, checks that every one is assigned exactly once, and gives unmeasured tests a conservative weight. All subtests run with their enclosing test. The required gate covers the whole matrix, and the tag-release gate requires each individual job. The package and release checks still run their full suites.

From `core`, in the same sealed strict environment as above, use `go run ./cmd/contract-shards linux list normal caster-1` to see a caster assignment and `go run ./cmd/contract-shards linux run normal caster-1` to execute it (with the absolute packaged `RIMOKON_BIN`). Select `loopback` and set `RIMOKON_TEST_ONE_LOOPBACK=1` to use the single-address assignment. `caster` runs both groups at once, and `other` runs every non-caster package without a test-name filter. `linux list race contracts` and `linux list race rest` show the two parts of the `go` job, which between them have every package of the module. The macOS contract planner continues to assign whole packages.

CI job times vary with runner load, caches and mirrors. The following are approximate runner times from the [22 December 2026 main CI run](https://github.com/eyadsibai/rimokon/actions/runs/51038894081), its [preceding run](https://github.com/eyadsibai/rimokon/actions/runs/51037797376) and the [nightly run](https://github.com/eyadsibai/rimokon/actions/runs/50956378704), before later sharding changes, but for the `go` and contract jobs, whose times before and after they were divided anew are in [#742](https://github.com/eyadsibai/rimokon/issues/742). They exclude queue time.

| Job | Observed runner time |
|---|---|
| `plan`, `test`, `macos` gates | Seconds |
| `checks`, `go-minimum` | 2–3 min, about 1 min respectively |
| `release-arm64` | 9–10 min |
| `e2e` | 11–13 min |
| `distros` | 1–4 min per image |
| `nix` | About 30 min, worked out from a 64 min run on main after its slowest step went from 49 to 14 min; 1 min on the nightly |
| `macos-unit`, `macos-contract-go` | 1–27 min and 11–18 min per shard, respectively, before rebalancing |
| `macos-app`, `homebrew` | About 2 min each |

The caster package alone was measured on 23 December 2026 against main `57a69d77`, then with the two caster parts. Both runs used the same release-style executable, Go 1.27.4, FFmpeg/ffprobe n9.1, yt-dlp 2026.12.12, strict simulator-only tests and three shared CPUs at nice 19. The two parts ran concurrently in separate sealed environments with independent loopback leases, as on independent hosted runners. The measured command was `go test -json -count=1 -timeout 25m`; both parts used the planner's exact test-name assignments.

| Caster mode | Unsplit package time | Part 1 | Part 2 | Elapsed wall, before → after |
|---|---:|---:|---:|---:|
| Normal | 575.7 s | 283.9 s | 288.1 s | 579 s → 290 s |
| One loopback address | 556.8 s | 274.8 s | 274.9 s | 557 s → 276 s |

Every one of the 156 original top-level tests and all their subtests had the same outcome before and after. The new clock-observation test passed in both modes. The 11 single-address skips remained exactly the same. No production timeout was changed. The measured reduction is about half of the isolated caster package's elapsed wall time. On [main's earlier hosted run](https://github.com/eyadsibai/rimokon/actions/runs/51206844833), the caster took 548.8 s in normal contracts and 1764.0 s in one-loopback contracts, where it also waited for other packages' fixed-port leases. Since then the lease is for one network: on Linux each package's tests have a network of their own, so only tests of the same package wait for each other. On a Mac, all of a user's runs still take turns.

On slow mirror days the E2E apt step alone has taken 8–12 min ([#686](https://github.com/eyadsibai/rimokon/issues/686)). Its job allows 30 min, with a separate 15 min limit on the simulator tests so package preparation does not consume their time. The tests run sealed against simulators. Ubuntu package acquisition has a shared six-minute budget for list updates, downloads and retries; offline configuration has a separate three-minute limit on the disposable runner. Failed acquisition never falls through to a networked install. The media-tool steps restore complete `.deb` files from an Actions cache keyed by the Ubuntu release, architecture, sources, UTC day, job and package-version inventory. A daily key refresh allows changed repository package versions to populate the immutable cache. The restore first looks for the same source inventory, then the same distribution, release and architecture. This lets different Ubuntu mirrors share packages across jobs while each installer checks restored bytes against SHA256 values from its own fresh authenticated apt plan. Restored candidates are separated from the save path. Only verified archives from that plan are published. A job that skips installation because its media tools are already present publishes no restored archives. Partial downloads survive retries within the same step. A package that cannot be installed still fails the step by name. The Go, contract, E2E, ARM64 pre-release and emulated-TV media-tool steps allow at most 12 minutes, including subsequent offline configuration. The tag-release job uses the bounded helper as well.

The CI and release workflows pin the same Go patch version. `go-minimum` builds and vets the code, tests and macOS files included, with exactly the release in `core/go.mod`'s `go` line (through `GOTOOLCHAIN`), so a call into a newer standard library fails the pull request. Raising that line on purpose means raising the job's `GOTOOLCHAIN` with it; `internal/ci` keeps the two equal. The release workflow checks Linux CI on the tag, runs the sealed contracts and package smoke checks on both native Linux binaries, and attaches those artifacts and the macOS archive with SHA256SUMS before publishing. The AUR check runs on every change because the source tests and installer read across the tree.

A manual new release run for an already-published tag is expected to fail by design: the macOS archive is not byte-reproducible, and older tags lack tag CI. Recover by rerunning the original release workflow's failed jobs, retaining its verified artifacts. Published assets may never be replaced with differing bytes; changes that require different artifacts need a new tag.

On pushes to main and nightly CI, selected LG and DLNA Go simulator contracts run in two independent processes on the same runner against the packaged executable. Their required private networks keep the fixed ports isolated when runs overlap (#143).

The three native macOS contract jobs split the Go packages by their measured durations and each tests the packaged executable. The planner discovers every package, including newly added ones, and accounts for the measured extra install/harness and caster race work in the jobs that run those checks. Run `go run ./cmd/contract-shards list job:0/3` from `core/` to inspect the first shard. Refresh the package durations and extra job costs from native CI logs. The verbose Chromecast contract logs include `cast-phase` timings for scratch-home setup, single-loopback lease wait, simulator startup, configuration, commands, control calls and cleanup. The separate lease timer distinguishes time waiting for another test from actual simulator startup. A separate focused test covers the harness's source-build and installation path. The [package CI](.github/workflows/ci.yml) also runs the native Nix flake checks and builds the exact checked Linux artifact (`nix build .#checks.x86_64-linux.beam-tv`). Its wrapper test commands require a private network on Linux. The separate Darwin check builds the ordinary package and exercises its exact core executable under the verified restricted sandbox with the dedicated `beam-darwin-dlna` check. The [installer workflow](.github/workflows/installer.yml) retains native hosted round trips and process-group regression receipts; ordinary local contract runs use scratch stand-ins.

### End-to-end tests

`tests/e2e/run` runs whole journeys through `rimokon` as you would at the terminal, and checks what you'd see: Rimokon's output and the simulators' state. Power off, `status` and the bar's `pipe` saying off, Wake-on-LAN back on; volume, mute and unmute; the sleep timer, set, cancelled and fired; inputs and apps, opened and closed; keys, `remote` on a pty, typing, a toast, a screenshot; casting a file and a link, and stopping; `rimokon web`'s `/tvs` and `/cast` with the token; which TV a command goes to (`rimokon <tv> ...` by name or prefix, `-t`, `RIMOKON_TV`, `rimokon use`); and `rimokon devmode status`. The native coverage is in [core/internal/contract/e2e](core/internal/contract/e2e), [core/internal/e2e](core/internal/e2e) and [core/internal/e2e/real](core/internal/e2e/real). `rimokon screen` isn't covered, as it changes your desktop.

The speaker journeys link the TV to a Sonos (`speaker = "den"` in its TV settings table): `rimokon vol up`, `down` and `N`, `mute` and `unmute` change the speaker and leave the TV alone (both simulators are checked); `-s`, `--speaker`, `--sonos`, `RIMOKON_SPEAKER` and `RIMOKON_SONOS` pick another speaker, by name or prefix, with or without a link. Native coverage includes volume, mute, playback, status, and `state`, `play`, `pause`, `stop` and `track` on a grouped member, which go to its group's coordinator. The commands that still hand off to [soco-cli](https://github.com/avantrec/soco-cli) use a stand-in for its optional executable. The actual SoCo CLI 0.4.82 witness is an explicit local opt-in with a staged absolute executable path: it compares those five commands, and `track` for radio, line-in, podcast and audiobook items, byte for byte with soco-cli's own output.

Against native in-process LG and Sonos simulators, with the selected Rimokon artifact and a scratch configuration:

```sh
tests/e2e/run -v
RIMOKON_E2E_BEAM=/absolute/path/to/rimokon tests/e2e/run -k volume
RIMOKON_E2E_SOCO_CLI=/absolute/path/to/sonos tests/e2e/run -run TestOptionalActualSocoCLI
```

Use Linux (or a Linux VM/container) with working unprivileged user, network and PID namespaces. The launcher builds Rimokon into scratch if `RIMOKON_E2E_BEAM` is unset, requires a private PID supervisor with parent-death cleanup, and each native suite verifies its own private loopback network before any device journey. The full run requires FFmpeg and yt-dlp for the local file, link and web cast journeys. yt-dlp is optional for Rimokon itself and for filtered tests without those journeys; the fixture resolves an explicitly selected interpreter privately if the installed optional tool uses one. No simulator resolver or staged external simulator binary is needed. An unfiltered run requires the actual LG and Sonos simulator journeys, restoration drill, and directed LG, Sonos and generic fake-device PASS markers. The simulator network never reaches the internet, real TVs or host name-service sockets.

Real hardware acceptance is a separate, test-only Go command. Read [Native directed acceptance tests](core/cmd/rimokon-e2e-real/README.md) before running anything against a real device; [Testing on a real TV](docs/testing-on-a-real-tv.md) is the short version, with the checks only a person can make. It is never part of CI or `tests/e2e/run`. For a configuration-only preview:

```sh
go -C core build -tags rimokon_e2e_real -o /absolute/path/to/rimokon-e2e-real ./cmd/rimokon-e2e-real
/absolute/path/to/rimokon-e2e-real --dry-run-real-config
```

Actual hardware journeys require explicit authorization of the exact device and operations. The runner requires `RIMOKON_E2E_REAL=1` and `RIMOKON_E2E_BEAM` with the staged native executable; `RIMOKON_E2E_HOST` picks the LG by its literal unicast address, and without it the run tests the first LG in the config. After a failed journey it restores the TV and goes on, prints a summary, and exits 1 if any failed; `RIMOKON_E2E_RUN` chooses journeys by name. The directed LG journeys require a saved pairing key and `RIMOKON_E2E_WOL=1` with a saved unicast MAC and IPv4 address. The generic mode uses `RIMOKON_E2E_GENERIC=1`; without wake authorization the TV must already be on. Screenshot, public YouTube and read-only Developer Mode checks are separately authorized with the flags in the native guide. Discovery remains disabled and the runner copies only the selected configuration and key into scratch. It saves device state, restores it after each journey and after signals, and fails on an unsuccessful restoration.

The separately authorized Sonos mode uses `RIMOKON_E2E_SPEAKER` with the saved speaker name and an already-on LG. It refuses power cycles, limits volume movements to two points and restores volume and mute, leaving playback-changing journeys skipped. The native fake-device restoration tests drill in-flight signals and failed journeys. The runner reports each failed restoration step; the native guide describes the process-cleanup guarantees on Linux and Darwin. No purchases, settings, system menus or Developer Mode installs.

## Dependencies

Each kind of dependency is declared in one place:

| What | Where | Who gets it |
|---|---|---|
| Programs (FFmpeg, optional yt-dlp, soco-cli and device-specific tools) | `packaging/aur/*/PKGBUILD`, `packaging/homebrew/Formula/rimokon.rb` and `flake.nix`; [docs/install.md](docs/install.md#what-each-program-is-for) says what each is for | users |
| Native test tools (shells, Node, jq, OpenSSL, Git, namespace tools and the required media tools) | the source-package check dependencies in `packaging/aur/rimokon/PKGBUILD`, `flake.nix` and the provisioning steps in [.github/workflows/ci.yml](.github/workflows/ci.yml); ShellCheck is pinned there | contributors and CI only |
| The Go toolchain (`rimokon`; pinned TOML and MQTT dependencies in `core/vendor`) | `core/go.mod` | whoever builds it: `install.sh` with Go installed, and the packages |

Rimokon and its default native development suite have no Python or uv dependency. Optional user tools such as yt-dlp and soco-cli may have their own dependencies. The historical independent oracle sources are available from pinned Git revisions for deliberate fixture refreshes, outside the normal build and test workflow.

### Testing against emulators and simulators

The ordinary tests use stand-ins and in-process simulators. `scripts/tv-emulator` runs the external protocol simulators and a real DLNA renderer, so Rimokon can be tested end to end, on your machine (Linux) and in CI ([emulators.yml](.github/workflows/emulators.yml)). Build the release-style executable to an absolute scratch path first:

```sh
(
    set -e
    CGO_ENABLED=0 go -C core build -trimpath -o /absolute/path/to/rimokon ./cmd/rimokon
    RIMOKON_EMULATOR_DIR="$(mktemp -d "${TMPDIR:-/tmp}/beam-tv-emulator.XXXXXXXX")"
    export RIMOKON_EMULATOR_DIR
    trap 'scripts/tv-emulator stop' EXIT
    scripts/tv-emulator all start
    RIMOKON_BIN=/absolute/path/to/rimokon RIMOKON_EMU_REQUIRE=1 RIMOKON_CONTRACT_STRICT=1 \
        scripts/tv-emulator run bash -c 'cd core && go test -race -count=1 -v ./internal/contract/emulator'
)
```

This creates a separate session directory so cleanup stops only this run's emulators, even if startup fails. The unfiltered required run needs all four devices. For LG alone, replace `all start` with `lg start` and add `-run "^TestLG"` to the Go test command inside the quoted `bash -c` argument. This keeps the selected LG required while omitting the other devices' tests.

| Device | What it is | What it checks | Address |
|---|---|---|---|
| `dlna` | [gmrender-resurrect](https://github.com/hzeller/gmrender-resurrect), a real UPnP MediaRenderer, playing into GStreamer at real speed with no picture or sound | Discovery, setup, `dlna`, and `cast`'s queue: play, pause, seek, next, the end of a video, stop, volume and mute | 192.0.2.10 |
| `lg` | [native LG simulator](core/internal/sim/lg), a simulator of webOS's SSAP API | Pairing and the client key, volume, power, apps, inputs, keys on the pointer socket, typing, toasts, screenshots (`rimokon tv shot`, grid typing), a dropped connect handshake, `rimokon tv pipe`'s subscriptions, turning off and Wake-on-LAN, and the read-only calls a real TV answers | 192.0.2.20 |
| `samsung` | [native Samsung simulator](core/internal/sim/samsung), a simulator of Tizen's remote WebSocket and REST API, with the DLNA volume Samsung TVs answer | Pairing and the token, keys, apps (listed or not), deep links, `rimokon tv find`, standby and Wake-on-LAN | 192.0.2.30 |
| `roku` | [native Roku simulator](core/internal/sim/roku), a simulator of Roku's [External Control Protocol](https://developer.roku.com/docs/developer-program/dev-tools/external-control-api.md) (HTTP on port 8060), a Roku TV or a streaming stick | SSDP discovery (`roku:ecp`) and `rimokon tv` commands; the protocol endpoints are also checked on loopback in the ordinary native suite | 192.0.2.40 |

The simulators test Rimokon's side of each protocol, not the TVs' firmware: they answer in the shapes the client libraries expect ([aiowebostv](https://github.com/home-assistant-libs/aiowebostv), [PyWebOSTV](https://github.com/supersaiyanmode/PyWebOSTV), [samsungtvws](https://github.com/xchwarze/samsung-tv-ws-api)), so a change in a real TV's behaviour still needs a real TV. LG's own emulator (a 1.3 GB VirtualBox image behind a licence click, discontinued after webOS 6) and Samsung's Tizen Studio emulator aren't documented to run the control API Rimokon uses, and webOS OSE doesn't include it.

Everything runs in a network namespace of its own (`unshare`, no root) that holds loopback and dummy interfaces on the documentation subnet 192.0.2.0/24; this computer is 192.0.2.1 there. The devices share its network stack, so a routing rule has the DLNA renderer answer searches from its own address (192.0.2.10), as a TV does. A mount namespace hides the host's avahi, D-Bus, resolved, nscd and mDNSResponder sockets, which an mDNS lookup would otherwise go out through. Nothing in it can reach your network or the internet, so a test can't touch a real TV, while discovery, SSDP and Wake-on-LAN behave as at home. The native external contracts independently verify this layout and its host socket exclusions. They run only inside it (`scripts/tv-emulator run` enters it); outside it they skip or refuse according to their dedicated guard. `RIMOKON_EMU_REQUIRE=1` requires the selected emulated devices. You need Go, util-linux, iproute2 and OpenSSL, and ffmpeg and ffprobe with H.264 and AAC support (libx264) for the test videos. Missing media tools fail the required run; an optional run may skip the corresponding `dlna` cases; for `dlna`, `gmediarender` on your PATH or Nix (which builds it from the flake's nixpkgs, about 880 MB with GStreamer the first time). Ubuntu 24.04 confines unprivileged namespaces: allow them with `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`. `GET http://<address>:<port>/_sim/state` shows a simulator's state (port 1817 for LG, 9197 for Samsung, 8060 for Roku). `POST` a JSON object to `/_sim/set` on the same port to change it, as the tests do: for the LG simulator, for example, `{"screenshot": [r, g, b]}` (or a base64 JPEG or PNG) sets what `executeOneShot` captures, `{"stall_handshakes": N}` leaves the next N WebSocket handshakes unanswered, as a real TV now and then does, `{"sound_output": "external_arc"}` sends the sound to a soundbar, `{"power": "Active Standby"}` sets the state an "off" TV with Quick Start+ answers with, and `{"errors": {"<uri>": "401 insufficient permissions"}}` refuses a request as current firmware refuses some. The native LG simulator's [Options and Set implementation](core/internal/sim/lg/sim.go) define these controls.

The protocol simulators are native Go packages ([#197](https://github.com/eyadsibai/rimokon/issues/197)). A Go test starts one with its `Start(Options{})`, steers it with `Set` and looks at it with `State`. On Linux each can have a loopback address of its own, so many run at once; single-address fixtures are run serially where required. The commands in `core/cmd` are development helpers for the external emulator launcher. What simulators share is in [core/internal/sim/simkit](core/internal/sim/simkit). The recorded `TestParity_*` suites compare native traffic and complete replies with the independently captured transcripts in `testdata`. The current suites refuse to regenerate their own expected answers.

- [Samsung](core/internal/sim/samsung): `samsung.Start`, `core/cmd/samsung-sim`, remote WebSocket, REST and DLNA behavior, including edge cases and refused or delayed replies.
- [LG](core/internal/sim/lg): `lg.Start`, `core/cmd/lg-sim`, the previous full SSAP, pointer, power, screenshot, YouTube, DIAL, Developer Mode, SSDP and DLNA cases.
- [Roku](core/internal/sim/roku): `roku.Start`, `core/cmd/roku-sim --port 0 --ssdp-port 0` picks free loopback ports and reports them. The native fixtures cover queries, methods, key/type/app requests, SSDP, power, `/_sim/set` and refused *Control by mobile apps* requests. See [the Roku contract](docs/design/roku.md#the-contract) for the expected driver behavior.
- [Sonos](core/internal/sim/sonos): `sonos.Start`, `core/cmd/sonos-sim --port 0`, SOAP headers, descriptions, paths, arguments and simulator error modes.
- [HEOS](core/internal/sim/heos): `heos.Start`, `core/cmd/heos-sim`, newline-delimited TCP commands and controllable HTTP state.
- [MusicCast](core/internal/sim/musiccast): `musiccast.Start`, `core/cmd/musiccast-sim`, recorded HTTP actions, argument and error modes.
- [Google Cast](core/internal/sim/cast): `cast.Start`, `core/cmd/cast-sim --host 127.0.0.1`. CASTV2 TLS on 8009, Eureka HTTPS on 8443 and HTTP/control on 8008. `TestParity_Cast` compares the frozen former simulator's literal wire replies, Eureka JSON, media sessions, broadcasts, malformed/refused connections and playback clock. See [its archived provenance](core/internal/sim/cast/testdata/provenance.md).

Run recorded parity through the native suite in a private network:

```sh
BEAM_NO_DISCOVERY=1 RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1 go -C core test -count=1 -run '^TestParity_' ./internal/sim/...
```

The independent Android protocol golden bytes (`tests/fixtures/atvremote`) and CastMessage codec frames (`tests/sim/cast_frames.json`) were produced by androidtvremote2 and pychromecast. [The frozen corpus test](core/internal/ci/frozen_protocol_fixtures_test.go) contains their complete SHA-256 manifest and the historical generator paths pinned to commit `500eb9411101552a5ff96ec49e563e39b7792b39`, including their own dependencies and independent scratch-only regeneration instructions. The [Cast transcript provenance](core/internal/sim/cast/testdata/provenance.md) and [CPython MIME oracle](core/internal/dlna/testdata/mime-python314.md) likewise pin their independent historical sources. Refresh an oracle deliberately from those sources, never from Rimokon's own codec or simulator. The routine suite only reads and checks the captured bytes.

CI also tests HDMI-CEC on a virtual bus: the kernel's `vivid` driver and `cec-follower`, through [the native vivid contract](core/internal/contract/cecvivid). Loading `vivid` needs root; the workflow verifies the virtual devices and connected bus before opening them. This runs only in CI, never through `tv-emulator` or against a real CEC adapter. Sonos, HEOS, MusicCast and Google Cast have native protocol simulators but no firmware emulator here.

## The Android TV emulator

Rimokon can be tested against a real Google TV: Google's own TV system image in the Android emulator, which ships the Android TV Remote Service that Rimokon talks to. `scripts/android-tv-emulator` sets it up in `~/.cache/beam-atv-emulator` (nothing is installed system-wide, and your own `~/.android` isn't touched): with Nix, the emulator and adb come from nixpkgs' `androidenv`; without it, from Google's packages on dl.google.com. The image is `system-images;android-36;google-tv;x86`: the remote service carries 32-bit ARM code, which the x86 image runs through its ARM translation and the x86_64 image refuses (the service isn't installed there). The first setup downloads about 1.3 GB (the system image is about 1 GB of it) and unpacks to about 9 GB. On Linux it needs KVM (`/dev/kvm`); the emulator takes about 3.5 GB of memory. On an Arm machine (an Apple Silicon Mac, an Arm Linux box) the script takes the `arm64-v8a` image instead, which is untested: CI runs the x86 one on Linux.

```sh
# Excerpts from the verified private SDK payload in the workflow:
cd core
export BEAM_NO_DISCOVERY=1 RIMOKON_CONTRACT_STRICT=1
export RIMOKON_BIN=/absolute/path/to/rimokon
export RIMOKON_ATV_CACHE=/absolute/path/to/owned-sdk-cache
RIMOKON_ANDROID_EMULATOR_GUARD_CHECK=1 go test -count=1 -v ./internal/contract/androidemulator -run '^TestSealedLoopbackGuard$'
# The workflow starts the owned emulator and ADB server here.
# Once ready in the same namespace, select a private test-owned home:
export RIMOKON_EMULATOR_HOME=/absolute/path/to/new-private-test-home
RIMOKON_ANDROID_EMULATOR_TEST=1 go test -race -count=1 -v ./internal/contract/androidemulator -run '^TestAndroidSDKEmulator$'
RIMOKON_ANDROID_EMULATOR_TEST=1 RIMOKON_ANDROID_EMULATOR_REUSE_ONLY=1 go test -race -count=1 -v ./internal/contract/androidemulator -run '^TestAndroidSDKEmulator$'
```

The [Android emulator workflow](.github/workflows/android-tv-emulator.yml) is the complete sealed entry point. It fetches the SDK with `scripts/android-tv-emulator setup` before isolation, then verifies a private loopback-only network, dropped capabilities, PID supervision and a private console token home, starts its local ADB server and owned emulator, and runs both native suites with cleanup and exact completion markers. The commands above are excerpts for that verified payload, not a standalone host runner.

`start` returns once the TV is really ready, not only booted: the package manager answers, the remote service is installed and listening, the home screen is in front, and the Play Store has updated itself. A first boot with a network updates the Play Store about half a minute in, which kills whatever it was showing; tests that ran into that failed now and then. An image whose Play Store doesn't update (no network, or already current) waits `RIMOKON_ATV_SETTLE_TIMEOUT` (150 s) for it, then goes on.

The native suite drives the emulator with real top-level `rimokon` commands (`rimokon status`, `rimokon key`, `rimokon app`, `rimokon type`, `rimokon vol`, `rimokon mute`, `rimokon pipe`, `rimokon off` and `rimokon on`; pairing is `rimokon tv pair`). It checks keys through the focused view and activity, `app`, typing into a text field (as the remote, and over adb), volume and mute through the audio service, `off`/`on` through the power manager, `rimokon status --json` and the bar's `pipe` through ADB. The fixture refuses a non-emulator transport, unverified namespace, unsafe console token or arbitrary existing kept home. It uses a scratch configuration whose only TV is the owned emulator on 127.0.0.1. `RIMOKON_EMULATOR_HOME` is a private test-owned path kept for the second run, which strictly requires its saved pairing. Without `RIMOKON_ANDROID_EMULATOR_TEST=1`, the live suite skips.

The emulator's remote ports appear on 127.0.0.1:6466 and 6467 through the emulator's own port redirection (`adb forward` cannot be used here: the remote service hangs up on connections from the TV's own loopback). If those ports are taken inside the private namespace, set different `RIMOKON_ATV_API_PORT` and `RIMOKON_ATV_PAIR_PORT` for both the owned emulator and test. The launcher prints its scratch TOML table, and `scripts/android-tv-emulator --help` lists the settings. Keep all Rimokon/ADB device commands in the verified private payload.

CI runs the suite in its own workflow (`.github/workflows/android-tv-emulator.yml`) on pull requests that touch `core/`, the launcher or workflow, once they're ready for review, and on demand. It requires both native runs on one owned emulator: pair, then strict saved-key reuse, with full completion and cleanup evidence.
