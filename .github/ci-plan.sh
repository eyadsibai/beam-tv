#!/usr/bin/env bash
# ci-plan.sh EVENT [BASE [DRAFT]] — what ci.yml runs for this event, as GitHub job outputs:
#   code=false   only documentation changed: the long tests don't run
#   mac=false    the macOS jobs don't run
#   draft=true   it's a draft pull request: `test` and `macos` pass under other names, not the
#                required ones
#   full=false   the contract suites against the built beam (contract-go) and with one loopback address
#                (contract-one-loopback), and e2e, don't run
#   pkg=false    the packages aren't built: nix and the distros don't run
#   twice=false  the focused LG/DLNA fixed-port overlap check does not run
#   raycast=false the Raycast checks do not run
#   arm=false    the release's arm64 contract run (release-arm64) does not run
# BASE is the branch a pull request goes into; DRAFT is true for one that's a draft.
# Its changes come on stdin, as `git diff --raw --no-renames` prints them.
#
# A pull request into main gets Linux's jobs, and the macOS ones only when it changes something of
# macOS's own (for_macs): there are few Macs, and what only they find is rare. The nightly run on
# main has them, and no release goes out without them (CONTRIBUTING.md, "CI"). The packages are
# built (nix, the distros) only when it changes how Beam is packaged or installed (packaging).
# When all it does is add to or change documentation, the long tests do not run.
# (Into another branch, its changes aren't all that it would bring to main, and its checks would
# still count if it was then pointed at main, as GitHub doesn't run them again: so there it gets
# everything.)
# A draft gets the checks, the unit tests and the Go core's, which run the contracts too: runners are
# few, and the rest (the built beam's contracts, those with one loopback address, e2e) is for what's
# ready. Its `test` and `macos` go by other names (ci.yml) and pass, so it shows no red for
# what didn't run; GitHub won't merge a draft. Marking it ready starts a new run, with all it
# needs, and the required `test` and `macos` wait for that run's.
# A DRAFT that's neither true nor false counts as ready.
# A push to main gets Linux's jobs, the packages and the fixed-port overlap check. The nightly
# run, one started by hand, and anything this doesn't know get everything.
# The release's arm64 contract run (release-arm64) is for the nightly run, and for a pull request
# into main that changes the release workflow or CI's copy of that run (for_release): arm64
# runners are few, and a tag shouldn't be the first to test it. A tag push skips it: the
# release runs its own.
set -euo pipefail

# The file is documentation: nothing CI runs reads it. docs/install.md is run
# (scripts/distro-check), and skills/ is tested, so they aren't here.
documentation() {
  case $1 in
    docs/install.md) return 1 ;;
    docs/*.md) return 0 ;;
    */*) return 1 ;;
    *.md) return 0 ;;
  esac
  return 1
}

# The file has to do with macOS: the app, the Homebrew formula, Go code only a Mac builds, and
# the jobs themselves. One whose name git had to quote, or that isn't said, counts too: what
# isn't known gets the Macs.
for_macs() {
  local name=${1,,}
  case $name in
    '' | \"*) return 0 ;;
    *darwin* | *macos* | *homebrew* | *.swift) return 0 ;;
    .github/workflows/ci.yml) return 0 ;;
  esac
  return 1
}

# The file is the release workflow, or CI's, which copies its arm64 run. One whose name git had
# to quote, or that isn't said, counts too.
for_release() {
  case $1 in
    '' | \"*) return 0 ;;
    .github/workflows/release.yml | .github/release-files.sh | .github/workflows/ci.yml) return 0 ;;
  esac
  return 1
}

# The change ($1, the line up to its tab) to the file ($2) has to do with how Beam is packaged or
# installed: the Nix flake, the AUR and Homebrew packages, install.sh and the install guide the
# distros job runs, the Go toolchain and modules they build beam-core with (go.sum is in Nix's
# vendor hash), what the Nix build runs its tests in, and the jobs themselves. Of what the
# packages and install.sh copy (.local, .config, the Linux app,
# examples, the skill), a file added or deleted, or one that's no longer a plain file or a program
# as it was: their lists of files may need changing. What's in such a file is the tests' to check.
# A name git had to quote, or none, counts too.
packaging() {
  case $2 in
    '' | \"*) return 0 ;;
    flake.nix | flake.lock | install.sh | .stow-local-ignore | docs/install.md | scripts/distro-check) return 0 ;;
    nix/* | packaging/*) return 0 ;;
    core/go.mod | core/go.sum | tests/own-network.sh) return 0 ;;
    .github/workflows/ci.yml | .github/ci-plan.sh | .github/apt-install.sh) return 0 ;;
    .local/* | .config/* | apps/linux/* | examples/* | skills/*)
      [[ ! $1 =~ ^:(100644\ 100644|100755\ 100755)\ [0-9a-f]+\ [0-9a-f]+\ M$ ]] ;;
    *) return 1 ;;
  esac
}

# Added or changed, and a plain file before and after: not deleted (a package may ship it),
# nor a symlink, a submodule or a program.
plain() { # the line up to its tab: ":<mode before> <mode after> <blob> <blob> <status>"
  [[ $1 =~ ^:(000000|100644)\ 100644\ [0-9a-f]+\ [0-9a-f]+\ [AM]$ ]]
}

code=true mac=true draft=false full=true pkg=true twice=true raycast=true arm=true
case ${1:-} in
  push) mac=false arm=false ;;
  pull_request)
    files=0 others=0 macs=0 packages=0 releases=0 raycast_files=0
    while IFS=$'\t' read -r change file || [[ -n $change ]]; do
      files=$((files + 1))
      if ! { plain "$change" && documentation "$file"; }; then others=$((others + 1)); fi
      if for_macs "$file"; then macs=$((macs + 1)); fi
      if packaging "$change" "$file"; then packages=$((packages + 1)); fi
      if for_release "$file"; then releases=$((releases + 1)); fi
      # The extension also tests its bundled icon against the shipped logo.
      case $file in
        '' | \"* | raycast/* | assets/logo.png | .github/ci-plan.sh | .github/workflows/ci.yml) raycast_files=$((raycast_files + 1)) ;;
      esac
    done
    if [[ ${2:-} == main ]] && ((files > 0)); then
      twice=false
      if ((others == 0)); then code=false full=false; fi
      if ((others == 0 || macs == 0)); then mac=false; fi
      if ((others == 0 || packages == 0)); then pkg=false; fi
      if ((others == 0 || releases == 0)); then arm=false; fi
      if ((raycast_files == 0)); then raycast=false; fi
    fi
    if [[ ${3:-} == true ]]; then mac=false draft=true full=false pkg=false twice=false arm=false; fi ;;
esac
echo "code=$code"
echo "mac=$mac"
echo "draft=$draft"
echo "full=$full"
echo "pkg=$pkg"
echo "twice=$twice"
echo "raycast=$raycast"
echo "arm=$arm"
