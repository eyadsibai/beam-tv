# Windows build experiment (#24)

**Proposed, not approved**

22 December 2026. The source tested is [`274a6148acb23a438e5f3fb7bb74d569dadfdbaa`](https://github.com/eyadsibai/rimokon/tree/274a6148acb23a438e5f3fb7bb74d569dadfdbaa) on main, which includes the v0.12.0 release notes. This is a build-only experiment for [#24](https://github.com/eyadsibai/rimokon/issues/24). The [Windows tray design](remote-controls.md#windows-tray-preview) remains a future native application.

**Result:** The pre-rename native executable did not build for Windows on either amd64 or arm64. Both targets have the same first compile blockers. Several device and protocol packages already compile. No Windows binary was run, and no device, LAN, account or desktop installation was used.

## Reproduce

The tested CI and release workflows pinned Go 1.27.5. The experiment used that exact toolchain (linux/amd64), obtained as the Go-verified module `golang.org/toolchain@v0.0.1-go1.27.5.linux-amd64` before entering the network seal. Its recorded Go module hash was `h1:sPYjVmg/vHAi/rEghTfQ5CSKqd8QbAv6L5gH4KGPkms=`, and the downloaded ZIP's SHA-256 was `4759eb3a2fe575e774414e1d470f4ba6306dabcd41721064d788ef09836a1476`. The toolchain, caches, logs and executable control build lived in scratch space. The vendored module dependency was not downloaded.

Run the commands below from `core/` at the pinned pre-rename commit under a verified private network namespace with discovery off, a fresh scratch HOME and XDG directories, and the exact Go toolchain on PATH (on the maintainer's Linux, a private namespace wrapper with a scratch script, `nice -n19 taskset -c 0-3`). Set `scratch` to a scratch directory outside the checkout. This uses the [original command name](../release-notes/v0.13.0.md) from that checkout. No compiled CLI or test binary runs.

```sh
export GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-mod=vendor CGO_ENABLED=0
cli="./$(dirname "$(git grep -l 'cli.Main,' -- 'cmd/*/main.go')")"
test -f "$cli/main.go" || exit 1
export BEAM_CONTRACT_STRICT=1
# Use the discovery switch from the historical CLI in addition to isolation.
export "$(basename "$cli" | tr a-z A-Z)_NO_DISCOVERY=1"
export GOCACHE="$scratch/build-cache" GOMODCACHE="$scratch/mod-cache"
test "$(go env GOVERSION)" = go1.27.5 || exit 1
check() {
    label=$1; shift
    code=0
    "$@" >"$scratch/$label.log" 2>&1 || code=$?
    printf '%s: exit %d\n' "$label" "$code"
}
check linux-control env GOOS=linux GOARCH=amd64 go build -p=2 -trimpath -o "$scratch/rimokon-linux-control" "$cli"
for arch in amd64 arm64; do
    check "rimokon-$arch" env GOOS=windows GOARCH="$arch" go build -p=2 -trimpath -o "$scratch/rimokon-$arch.exe" "$cli"
    check "all-$arch" env GOOS=windows GOARCH="$arch" go build -p=2 -trimpath ./...
    check "test-compile-$arch" env GOOS=windows GOARCH="$arch" go test -p=2 -vet=off -count=1 -run '^$' -exec /usr/bin/true ./...
done
```

The commands record each exit code and log separately, continuing after expected failures. `-exec /usr/bin/true` is an inert wrapper for the **compile/link inventory only**. The Go tool compiles the test binary, then invokes `true` instead of executing that binary. An `ok` from this command must never count as a test run or a release gate. A package with no selected production files can have only a discovery-guard test remaining. A separate package build checks selected production files, for example `GOOS=windows GOARCH=amd64 go build -p=2 ./internal/drivers/sonos`.

## Measured results

| Command | linux/amd64 | windows/amd64 | windows/arm64 |
|---|---|---|---|
| Build the CLI | Exit 0, ELF executable | Exit 1 | Exit 1 |
| Build `./...` | — | Exit 1 | Exit 1 |
| Compile/link tests for `./...` | — | Exit 1 | Exit 1 |

The Linux control was a statically linked x86-64 executable; its build information says Go 1.27.5 and `CGO_ENABLED=0`. The two Windows CLI compiler logs were byte-identical. The following are the direct blockers that the compiler reached (some packages stop reporting after ten errors).

| Package | Exact representative diagnostic and cause |
|---|---|
| `internal/shared/term` | `build constraints exclude all Go files`. [`term.go`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/shared/term/term.go#L1) and the terminal implementations are Linux/Darwin-specific. Interactive input needs a Windows console implementation. |
| `internal/shared/config` | [`change.go:407,473`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/shared/config/change.go#L407): `undefined: syscall.Stat_t`; [`lock.go:28,138`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/shared/config/lock.go#L28): `undefined: syscall.Flock`, `LOCK_EX`, `LOCK_NB`, `LOCK_SH`, `Kill`. Ownership/file identity, shared and exclusive locks, and stale process detection use Unix semantics. |
| `internal/shared/runtime` | [`runtime.go:60,119,162,184`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/shared/runtime/runtime.go#L60): `undefined: syscall.Stat_t`, `Access`, `Flock`, `LOCK_EX`, `LOCK_NB`. Secure private directories, writable checks and lock lifetime need platform-specific implementations. |
| `internal/shared/discover` | [`ports.go:95–97`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/shared/discover/ports.go#L95): `undefined: syscall.Rlimit`, `Getrlimit`, `RLIMIT_NOFILE`; [`sweep.go:233,256–260`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/shared/discover/sweep.go#L233): `cannot use int(fd) (value of type int) as syscall.Handle` and `undefined: soReusePort`. Socket handles, multicast options and sweep resource limits are Unix-specific. |
| `internal/installer` | [`capability.go:54,71,90`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/installer/capability.go#L54): `undefined: syscall.Stat_t`, `O_NOFOLLOW`, `Flock`, `LOCK_EX`, `LOCK_NB`; [`process.go:48,114,240,248`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/installer/process.go#L48): `undefined: syscall.Access`, `unknown field Setpgid in struct literal of type syscall.SysProcAttr`, `undefined: proc.WaitExit`, `undefined: syscall.Kill`. Source-install identity, symlink-safe locking and process supervision need Windows semantics. |

The module-wide build stops at the `internal/contract/desktop` import of `internal/contract`: the contract harness has no Windows Go files ([build tag](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/contract/contract.go#L1)). The compile/link inventory for each Windows architecture reported 35 linked test binaries, 34 build failures, 3 setup failures, and 4 packages with no tests. The setup failures were `contract/desktop`, `contract/refusals`, and `sim/atvremote`, all importing that excluded harness. The simulator implementation files for `simkit` and LG are also excluded. Some of the 35 linked binaries contain only a discovery-guard test, for example the LG simulator directory. Additional direct test compilation errors are [`mpris/main_test.go:21`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/mpris/main_test.go#L21) (`undefined: syscall.Setsid`), [`dbustest.go:86,137–143`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/shared/dbus/dbustest/dbustest.go#L86) (`Setpgid`, `SIGSTOP`, `SIGCONT`), and [`proc/wait_test.go:21,44`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/shared/proc/wait_test.go#L21) (`undefined: WaitExit`). The `proc` implementation builds by itself but its wait implementation exists only for Linux and Darwin.

Individual build checks (both Windows architectures, `go build -p=2 -trimpath ./<package>`):

- Exit 0 for `internal/device`, `internal/drivers/{heos,musiccast,sonos}`, `internal/shared/{castv2,pbwire,ws,netdial,proc}`. The speaker drivers, wire protocols and network helpers are promising starting points; the `proc` caveat applies.
- Exit 1 for the five direct-blocker packages above. The separate builds of `internal/shared/{wol,previous,youtube}`, `internal/{caster,web,screen}` fail in those dependencies, so the compiler has not yet reached their own source. There are further Unix API calls in those packages, for example [`wol.go:71`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/shared/wol/wol.go#L71), [`previous.go:51`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/shared/previous/previous.go#L51), [`youtube/search.go:88–89`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/shared/youtube/search.go#L88), [`caster/client.go:73,276`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/caster/client.go#L73), the [web process runner](https://github.com/eyadsibai/rimokon/tree/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/web/) and [`screen/screen.go:356`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/screen/screen.go#L356). These calls remain to be verified by the compiler in the next iteration.

## Runtime and packaging work after compilation

- **Settings and credentials.** Choose Windows per-user paths for TOML settings, learned values, runtime sockets and keys. Preserve private-file access, atomic settings updates, managed-link handling, refusal of unsafe links, file identity and concurrent-writer locking. [`config/write.go`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/shared/config/write.go) and [`runtime/runtime.go`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/shared/runtime/runtime.go) currently model XDG and Unix ownership.
- **Control processes.** The caster uses a private Unix socket and peer process checks ([service](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/caster/service.go#L275), [Linux peer checks](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/caster/peer_linux.go), [Darwin peer checks](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/caster/peer_darwin.go)). A Windows IPC design must retain local-user access and caller identity. Worker, FFmpeg and installer cancellation need process-tree cleanup, restart and interrupted-write checks, including the sleep timer and web pipe. Avoid exposing a new LAN listener for desktop control.
- **Network and media.** Verify explicit-device controls, discovery/multicast and wake packets with Windows-only isolated simulator fixtures. The firewall command currently handles UFW or macOS ([`firewall.go:126–133`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/cli/firewall.go#L126)); absence of UFW must not be reported as proof that a Windows firewall permits casting. Establish Windows FFmpeg software encoding first. The current hardware probe checks VideoToolbox on macOS, `/dev/nvidia0` for NVENC and VA-API device paths ([`convert.go`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/caster/convert.go#L88)); a Windows GPU probe and Media Foundation/NVENC/QSV support will need their own tests. Optional Windows yt-dlp/FFmpeg, pairing/ADB/CEC tools and the network relay remain unverified. The screen path uses Hyprland and systemd ([`screen/monitor.go`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/screen/monitor.go), [`screensetup/setup.go`](https://github.com/eyadsibai/rimokon/blob/274a6148acb23a438e5f3fb7bb74d569dadfdbaa/core/internal/screensetup/setup.go#L214)).
- **Install and tray.** The current [release workflow](../../.github/workflows/release.yml) builds Linux and macOS assets, and the existing [installation guide](../install.md) covers Unix packages/source install. The CLI already strips a lowercase `.exe` suffix from the invocation name (`$cli/main.go:61,78` in the tested tree), but the `cast`, `dlna` and `tv-screen` aliases, Windows PATH and upgrades/uninstallation need an actual packaging design. Windows release artifacts would need exact-binary smoke and signature/checksum policy. Native tray, separate Remote/Cast windows and system media-key integration are in the [design preview](remote-controls.md#windows-tray-preview). No Windows implementation was tested here.

## Recommendation

Start a future native port with the shared platform seams above and a buildable CLI, then preserve native semantics through Windows-specific unit and simulator tests. Establish a verified isolated Windows network/test environment before enabling discovery or running any hardware journey. Keep the generic protocols independent of the OS. Follow with background control, caster and firewall checks, packaging and a tray app. A cross-build success alone would not certify Windows behavior. Keep #24 in Later until this work is planned and approved.
