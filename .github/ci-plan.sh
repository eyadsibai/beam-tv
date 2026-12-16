#!/usr/bin/env bash
# ci-plan.sh EVENT [BASE [DRAFT]] — what ci.yml runs for this event, as GitHub job outputs:
#   code=false   only documentation changed: the long tests don't run
#   mac=false    the macOS jobs don't run
#   draft=true   it's a draft pull request: `test` and `macos` pass under other names, not the
#                required ones
#   full=false   the contract suite against beam-core (contract-go) and e2e don't run
#   pkg=false    the packages aren't built: nix and the distros don't run
#   twice=false  the contract suite twice at once on one machine (contract-twice) doesn't run
# BASE is the branch a pull request goes into; DRAFT is true for one that's a draft.
# Its changes come on stdin, as `git diff --raw --no-renames` prints them.
#
# A pull request into main gets Linux's jobs, and the macOS ones only when it changes something of
# macOS's own (for_macs): there are few Macs, and what only they find is rare. The nightly run on
# main has them, and no release goes out without them (CONTRIBUTING.md, "CI"). The packages are
# built (nix, the distros) only when it changes how Beam is packaged or installed (packaging), and
# the contract suite twice at once runs only on main: a pull request's unit tests run its modules
# side by side already. When all it does is add to or change documentation, the long tests don't run at all.
# (Into another branch, its changes aren't all that it would bring to main, and its checks would
# still count if it was then pointed at main, as GitHub doesn't run them again: so there it gets
# everything.)
# A draft gets the checks, the unit tests and the Go core's: runners are few, and the rest is for
# what's ready. Its `test` and `macos` go by other names (ci.yml) and pass, so it shows no red for
# what didn't run; GitHub won't merge a draft. Marking it ready starts a new run, with all it
# needs, and the required `test` and `macos` wait for that run's.
# A DRAFT that's neither true nor false counts as ready.
# A push to main gets Linux's jobs, the packages and the contract suite twice at once: main gets
# few pushes, and it's where a clash between two merged changes would first show. The nightly
# run, one started by hand, and anything this doesn't know get everything.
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

# The change ($1, the line up to its tab) to the file ($2) has to do with how Beam is packaged or
# installed: the Nix flake, the AUR and Homebrew packages, install.sh and the install guide the
# distros job runs, the Go toolchain and modules they build beam-core with (go.sum is in Nix's
# vendor hash), what the Nix build runs its tests in, and the jobs themselves. Of what the
# packages and install.sh copy (.local, .config, the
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
    .local/* | .config/* | examples/* | skills/*)
      [[ ! $1 =~ ^:(100644\ 100644|100755\ 100755)\ [0-9a-f]+\ [0-9a-f]+\ M$ ]] ;;
    *) return 1 ;;
  esac
}

# Added or changed, and a plain file before and after: not deleted (a package may ship it),
# nor a symlink, a submodule or a program.
plain() { # the line up to its tab: ":<mode before> <mode after> <blob> <blob> <status>"
  [[ $1 =~ ^:(000000|100644)\ 100644\ [0-9a-f]+\ [0-9a-f]+\ [AM]$ ]]
}

code=true mac=true draft=false full=true pkg=true twice=true
case ${1:-} in
  push) mac=false ;;
  pull_request)
    files=0 others=0 macs=0 packages=0
    while IFS=$'\t' read -r change file || [[ -n $change ]]; do
      files=$((files + 1))
      if ! { plain "$change" && documentation "$file"; }; then others=$((others + 1)); fi
      if for_macs "$file"; then macs=$((macs + 1)); fi
      if packaging "$change" "$file"; then packages=$((packages + 1)); fi
    done
    if [[ ${2:-} == main ]] && ((files > 0)); then
      twice=false
      if ((others == 0)); then code=false full=false; fi
      if ((others == 0 || macs == 0)); then mac=false; fi
      if ((others == 0 || packages == 0)); then pkg=false; fi
    fi
    if [[ ${3:-} == true ]]; then mac=false draft=true full=false pkg=false twice=false; fi ;;
esac
echo "code=$code"
echo "mac=$mac"
echo "draft=$draft"
echo "full=$full"
echo "pkg=$pkg"
echo "twice=$twice"
