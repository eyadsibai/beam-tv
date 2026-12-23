# Renaming Beam to Rimokon

Status: **approved** by the owner on 2026-12-22. It ships in v0.13.0.

## Why

"Beam" is crowded and claimed in our field:
- Live BEAM trademarks cover TV remotes (US, Southern Telecom) and software and telecoms (EU: Samsung, Microsoft, Google, TransPerfect), and "BeamTV" is registered in France.
- Two other "Beam TV" projects exist: a phone casting app, and an MIT TV player repository called `beam-tv` that predates this one.
- Sonos sells a "Beam" soundbar, which Beam controls.

**Rimokon** (リモコン, the everyday Japanese word for a remote control; ريموكون in Arabic) says what the tool is. The 2026-12-22 checks found:
- no trademark for it in classes 9, 38 or 42 (the only record is a medical-device mark in class 10);
- no package or command of that name in Homebrew, AUR, Arch, nixpkgs, Debian or npm;
- rimokon.dev and rimokon.tv free.

These checks are not a legal clearance.

## Principles

1. **Nobody's setup breaks on upgrade.** Every old name keeps working, with a notice, for at least **two releases and 60 days**. Package managers ship only the latest version, as the converter lesson (#621) showed, so a one-release bridge strands people.
2. **What a TV has already paired with stays as it is.** A rename must not make anyone pair a TV again.
3. **Mechanical changes and behaviour changes land in separate PRs**, so each can be reviewed and reverted on its own.
4. **The rename ships before any announcement.** Nothing is publicised under the old name from now on.

## What changes, and what stays

| Area | Today | After | Bridge (two releases, 60 days at least) |
|---|---|---|---|
| Repository | `eyadsibai/beam-tv` | `eyadsibai/rimokon` | GitHub redirects git and web URLs. Never create a new `beam-tv` repo, which would break the redirect. |
| Website | `eyadsibai.github.io/beam-tv` | `rimokon.dev` (Pages, custom domain) | The old Pages path stops working: project Pages don't redirect. Acceptable while nothing points at it. |
| Go module | `github.com/eyadsibai/beam-tv/core` (632 files) | `github.com/eyadsibai/rimokon/core` | None needed: internal only. |
| Command | `beam` (plus `cast`, `dlna`, `tv-screen`) | `rimokon` (plus the same three) | `beam` stays as a link to the same binary. On a terminal only, it prints one line: "beam is now rimokon". Scripts and the bar see no change. |
| Settings, keys, state | `~/.config/beam`, `~/.local/state/beam`, `~/.cache/beam` | `~/.config/rimokon` and the matching state and cache folders | If the new folder is missing and the old one exists, the old one is used as it is, and `rimokon doctor` says so. `rimokon settings move` renames the folder (keys keep 0700/0600). A linked, home-manager-managed folder is never moved: Beam prints what to change in the dotfiles. |
| Environment | `BEAM_TV`, `BEAM_NO_DISCOVERY` … (178 names) | `RIMOKON_TV`, `RIMOKON_NO_DISCOVERY` … | Both are read. The new name wins if both are set. Test-only variables are renamed outright. |
| Arch (AUR) | `beam-tv-bin`, `beam-tv` | `rimokon-bin`, `rimokon` | New packages have `provides`, `conflicts` and `replaces` for the old names. The old packages stay full packages of the same version under their old names, and their messages say how to move. A last release that only depends on the new package was the first plan. It can't work: pacman asks whether to remove the old package, `yay --noconfirm` (Omarchy's update) answers no, and then none of the AUR's packages is updated. The AUR merge request waits until the old names are given up. |
| Homebrew | formula `beam-tv`, cask `beam` | formula `rimokon`, cask `rimokon` | The old formula and cask stay in the tap, made from the new ones, at the same version and with the same programs. `brew upgrade` keeps updating them, and their messages show how to move. They aren't renames, because Homebrew trusts each package of a tap by its name: a renamed one isn't trusted, and `brew upgrade` skips it without a word. |
| Nix | `packages.*.beam-tv` | `packages.*.rimokon` | The old attribute stays as an alias. |
| .deb / .rpm (#657) | `beam-tv` | `rimokon` | `Replaces`, `Conflicts` and `Provides: beam-tv`. Better still: rename before #657 first publishes, so no `beam-tv` package ever exists. |
| Omarchy plugin | `eyad.beam`, mirror repo `omarchy-beam-plugin` | `eyad.rimokon`, mirror `omarchy-rimokon-plugin` | The installer moves the widget in place, preserving layout and settings. The new mirror is a separate repo; the old mirror receives a final bilingual notice and is archived, with its `eyad.beam` identity unchanged. |
| Mac app | `Beam.app`, bundle id `tv.beam.Beam`, scheme `beam://` | `Rimokon.app` | **The bundle id stays.** Changing it would lose settings and macOS's Local Network permission. Both `rimokon://` and `beam://` are registered. |
| MPRIS and systemd | `org.mpris.MediaPlayer2.beam`, `beam-mpris.service` | `…rimokon`, `rimokon-mpris.service` | The installer and packages remove the old unit. The old bus name is dropped at once: only desktop widgets read it, and they find players by listing. |
| `beam web` and the extension | header `X-Beam-Token` | `X-Rimokon-Token` | Both headers are accepted. The extension sends the new one. |
| MCP server | `beam mcp`, server name `beam` | `rimokon mcp`, server name `rimokon` | AI apps configured with `beam mcp` keep working through the `beam` link. The docs show the new command. |
| Agent skill | `skills/beam` | `skills/rimokon` | The old folder stays as a link for the bridge. Existing marketplace and plugin identifiers (`beam-tv`, `beam`) stay valid during the bridge so installed agent plugins still resolve. |
| Logs and network | log component `beam`, DLNA User-Agent `beam-core` | `rimokon` | None needed. |
| **TV pairings** | Samsung pairs as "Beam" (its token is tied to the name). Android TV's certificate is named "Beam". LG's manifest carries no name. | **Unchanged** | Changing them would make every TV ask to pair again. New pairings may use "Rimokon" only if a test against the simulators and one real Samsung shows existing tokens still work. Otherwise they stay "Beam" for good. |

## The work, in order

**Owner's steps first (only the owner can do these):**
1. Buy `rimokon.dev`, and `rimokon.tv` if wanted. Point the domain at GitHub Pages.
2. Rename `beam-tv` to `rimokon` on GitHub (Settings, then Rename); clones, worktrees and agents keep working through its redirect. Publish the separate `omarchy-rimokon-plugin` mirror at v0.13.0, update `omarchy-beam-plugin` once with its legacy identity and migration notice, then archive the old plugin repo.
3. Nothing on the AUR: the release publishes the packages under both names, and the first push of a name creates it. The old ones stay, so there's no merge request yet.

**Then five PRs, each fully tested.** The behaviour changes (R2 to R4) come first and can run in parallel. They keep the old module path, so they don't conflict with the open feature PRs. The mechanical sweeps (R1, R5) go last, once v0.13.0's other PRs have merged, so they're one clean pass and nothing else has to be rebased on top of them.
- **R2: the command and the bridges.**
  - The `rimokon` binary and the `beam` link with its terminal-only notice.
  - The settings-folder fallback and `settings move`.
  - Dual environment names, `rimokon://`, `X-Rimokon-Token`, and the MCP and MPRIS names.
  - Contract tests for every bridge: old folder, old variables, old header, old command name, and a managed (linked) folder that's never moved.
- **R3: packaging.** AUR (both names, the same package), the Homebrew formula and cask under both names, the Nix alias, the .deb/.rpm names, and installer clean-up of old links and units. The packaging checks prove that an upgrade from the old package ends with exactly one working install.
- **R4: the apps.** The Omarchy plugin id and mirror, the Mac app name and scheme (same bundle id), the extension, the skill and the i18n strings (en and ar).
- **R1: module path and package folders.** Mechanical only, with no behaviour change. It goes last of the code PRs.
- **R5: words and look.** README, docs, the site on `rimokon.dev`, help text, the logo and wordmark (per docs/design.md), and the notes. It goes in the same final pass as R1, and the CI check for stray "Beam" lands with it.

**Bridge removal:** in one PR, no sooner than two releases and 60 days after the rename release. It drops `beam`, the old folder, the old variables, `beam://` and the old header. `rimokon doctor` warns about each of these through the bridge period.

## Releases

Decided by the owner on 2026-12-22: **v0.13.0 ships under the new name**, as the rename and outreach release.
- **v0.12.0 went first, under the old name** (2026-12-22), with no announcement.
- **v0.13.0 contains R1 to R5** plus the outreach work already planned for it: the site and README (#641, #642), the packages (#657), Moonlight setup (#662), the measured footprint (#675) and SECURITY.md (#683).
- **The .deb/.rpm packages (#657) are first published as `rimokon`,** so no `beam-tv` package ever exists.
- **The announcement follows the v0.13.0 tag.**

## The owner's own machine

- **Dotfiles:** `files/beam` → `files/rimokon` (the folder home-manager links).
- **Newsboat:** `beam tv youtube` → `rimokon tv youtube`.
- **The devmode systemd unit:** `/usr/bin/beam devmode renew` → `/usr/bin/rimokon …`.
- **Packages:** switch the AUR package, then run `just switch`.

All of these keep working through the bridge until changed.

## Checks before the rename release

- A fresh install on Arch, macOS (Homebrew), Nix, Ubuntu, Debian and Fedora gives `rimokon` working and `beam` as a link.
- An upgrade from v0.12.0 on each: settings, keys, pairings and the bar keep working with no action, and `doctor` says what to move.
- A real LG check (with the owner's OK) shows no re-pairing.
- Nothing in the repository says "Beam" outside the bridge code, the compatibility tests, the pairing names and the release notes. A CI check enforces this.
