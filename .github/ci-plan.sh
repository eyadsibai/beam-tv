#!/usr/bin/env bash
# ci-plan.sh EVENT [BASE [DRAFT]] — what ci.yml runs for this event, as GitHub job outputs:
#   code=false  only documentation changed: the long tests don't run
#   mac=false   the macOS jobs don't run
#   draft=true  it's a draft pull request, so the required job `macos` is skipped
# BASE is the branch a pull request goes into; DRAFT is true for one that's a draft.
# Its changes come on stdin, as `git diff --raw --no-renames` prints them.
#
# A pull request into main gets Linux's jobs, and the macOS ones only when it changes something of
# macOS's own (for_macs): there are few Macs, and what only they find is rare. The nightly run on
# main has them, and no release goes out without them (CONTRIBUTING.md, "CI"). When all it does is
# add to or change documentation, the long tests don't run at all. (Into another branch, its
# changes aren't all that it would bring to main, and its checks would still count if it was then
# pointed at main, as GitHub doesn't run them again: so there it gets everything.)
# A draft gets no macOS jobs: the few Macs are for what's ready. Its `macos` is skipped, so it shows
# no red for them; GitHub won't merge a draft. Marking it ready starts a new run, with those it
# needs, whose `macos` is the one that counts. (A skipped required check counts as passed, so in
# the minutes before that run's `macos` reports, only the merge tools' wait for the run holds a
# Mac pull request back: don't merge one by hand then.)
# A DRAFT that's neither true nor false counts as ready.
# A push to main gets Linux's. The nightly run, one started by hand, and anything this doesn't
# know get everything.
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

# Added or changed, and a plain file before and after: not deleted (a package may ship it),
# nor a symlink, a submodule or a program.
plain() { # the line up to its tab: ":<mode before> <mode after> <blob> <blob> <status>"
  [[ $1 =~ ^:(000000|100644)\ 100644\ [0-9a-f]+\ [0-9a-f]+\ [AM]$ ]]
}

code=true mac=true draft=false
case ${1:-} in
  push) mac=false ;;
  pull_request)
    files=0 others=0 macs=0
    while IFS=$'\t' read -r change file || [[ -n $change ]]; do
      files=$((files + 1))
      if ! { plain "$change" && documentation "$file"; }; then others=$((others + 1)); fi
      if for_macs "$file"; then macs=$((macs + 1)); fi
    done
    if [[ ${2:-} == main ]] && ((files > 0)); then
      if ((others == 0)); then code=false; fi
      if ((others == 0 || macs == 0)); then mac=false; fi
    fi
    if [[ ${3:-} == true ]]; then mac=false draft=true; fi ;;
esac
echo "code=$code"
echo "mac=$mac"
echo "draft=$draft"
