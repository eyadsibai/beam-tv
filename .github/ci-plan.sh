#!/usr/bin/env bash
# ci-plan.sh EVENT — what ci.yml runs for this event, as GitHub job outputs:
#   code=false  only documentation changed: the long tests don't run
#   mac=false   the macOS jobs don't run
# A pull request's changes come on stdin, as `git diff --no-renames --name-status` prints them.
#
# A pull request gets everything, unless all it does is add to or change documentation. A push
# to main, whose pull request had everything, gets Linux's. The nightly run, one started by
# hand, and anything this doesn't know get everything.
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

code=true mac=true
case ${1:-} in
  push) mac=false ;;
  pull_request)
    files=0 others=0
    while IFS=$'\t' read -r status file; do
      files=$((files + 1))
      # A deleted file can break a package that ships it
      [[ $status == [AM] ]] && documentation "$file" || others=$((others + 1))
    done
    if ((files > 0 && others == 0)); then code=false mac=false; fi ;;
esac
echo "code=$code"
echo "mac=$mac"
