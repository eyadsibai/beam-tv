#!/usr/bin/env bash
# ci-plan.sh EVENT [BASE [DRAFT]] — what ci.yml runs for this event, as GitHub job outputs:
#   code=false  only documentation changed: the long tests don't run
#   mac=false   the macOS jobs don't run
#   draft=true  it's a draft pull request, so the required job `macos` fails
# BASE is the branch a pull request goes into; DRAFT is true for one that's a draft.
# Its changes come on stdin, as `git diff --raw --no-renames` prints them.
#
# A pull request gets everything, unless it goes into main and all it does is add to or change
# documentation. (Into another branch, its changes aren't all that it would bring to main, and
# its checks would still count if it was then pointed at main: GitHub doesn't run them again.)
# A draft gets no macOS jobs: the few Macs are for what's ready. Marking it ready starts a new
# run, with everything. Until that run's `macos` passes, the draft's stands, which failed: a
# skipped required check counts as passed, so nothing else would keep it from being merged.
# A DRAFT that's neither true nor false gets everything.
# A push to main, whose pull request had everything, gets Linux's. The nightly run, one started
# by hand, and anything this doesn't know get everything.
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

# Added or changed, and a plain file before and after: not deleted (a package may ship it),
# nor a symlink, a submodule or a program.
plain() { # the line up to its tab: ":<mode before> <mode after> <blob> <blob> <status>"
  [[ $1 =~ ^:(000000|100644)\ 100644\ [0-9a-f]+\ [0-9a-f]+\ [AM]$ ]]
}

code=true mac=true draft=false
case ${1:-} in
  push) mac=false ;;
  pull_request)
    files=0 others=0
    while IFS=$'\t' read -r change file || [[ -n $change ]]; do
      files=$((files + 1))
      if ! { plain "$change" && documentation "$file"; }; then others=$((others + 1)); fi
    done
    if [[ ${2:-} == main ]] && ((files > 0 && others == 0)); then code=false mac=false; fi
    if [[ ${3:-} == true ]]; then mac=false draft=true; fi ;;
esac
echo "code=$code"
echo "mac=$mac"
echo "draft=$draft"
