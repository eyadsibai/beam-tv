#!/usr/bin/env bash
# Check the macOS CI jobs for a release or notice the start of a nightly failure.
set -euo pipefail

repo=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}
required='["macos-unit (1/3)", "macos-unit (2/3)", "macos-unit (3/3)",
           "macos-contract-go (1/3)", "macos-contract-go (2/3)", "macos-contract-go (3/3)",
           "macos-app", "homebrew"]'

workflow_runs() {
  gh api --paginate --method GET "repos/$repo/actions/workflows/ci.yml/runs" \
    -f per_page=100 "$@" --jq '.workflow_runs[]'
}

# Return 1 for an incomplete or failed Mac matrix, and 2 if we cannot check it.
macos_passed() {
  local id=$1 sha=$2 jobs rc
  jobs=$(gh api --paginate "repos/$repo/actions/runs/$id/jobs?filter=latest&per_page=100" --jq '.jobs[]') || return 2
  jq -es --arg sha "$sha" --argjson required "$required" '
    . as $jobs | all($required[]; . as $name |
      [$jobs[] | select(.name == $name)] |
      length == 1 and .[0].head_sha == $sha and
      .[0].status == "completed" and .[0].conclusion == "success")
  ' >/dev/null <<<"$jobs" || {
    rc=$?
    if [[ $rc == 1 ]]; then return 1; fi
    return 2
  }
}

# A scheduled run can be rerun while the list snapshot is being scanned. The
# jobs endpoint is for its latest attempt; never treat pending jobs from a new
# attempt as a failed night. Return 3 for an unresolved attempt, distinct from
# an API/invalid-response failure (2) and a known incomplete Mac matrix (1).
nightly_attempt() {
  local id=$1 sha=$2 row live_sha status attempt extra
  row=$(gh api "repos/$repo/actions/runs/$id" --jq '[.head_sha, .status, .run_attempt] | @tsv') || return 2
  IFS=$'\t' read -r live_sha status attempt extra <<<"$row"
  if [[ -z $sha || $live_sha != "$sha" || ! $attempt =~ ^[1-9][0-9]*$ || -n $extra || $row == *$'\n'* ]]; then
    return 2
  fi
  case $status in
    completed) printf '%s\n' "$attempt" ;;
    queued|in_progress|requested|waiting|pending) return 3 ;;
    *) return 2 ;;
  esac
}

nightly_macos_passed() {
  local id=$1 sha=$2 before after rc
  before=$(nightly_attempt "$id" "$sha") || return "$?"
  if macos_passed "$id" "$sha"; then rc=0; else rc=$?; fi
  if [[ $rc != 0 && $rc != 1 ]]; then return "$rc"; fi
  after=$(nightly_attempt "$id" "$sha") || return "$?"
  if [[ $before != "$after" ]]; then return 3; fi
  return "$rc"
}

require_macos() {
  local sha=${1:?commit is required} runs ids id rc
  runs=$(workflow_runs -f status=completed -f "head_sha=$sha")
  # A pull request normally tests a synthetic merge commit. Use runs of the
  # source commit itself, and require all eight jobs in one run.
  ids=$(jq -rs --arg sha "$sha" '
    .[] | select(.head_sha == $sha and .status == "completed") |
    select(.event == "push" or .event == "schedule" or .event == "workflow_dispatch") | .id
  ' <<<"$runs")
  while IFS= read -r id; do
    [[ -n $id ]] || continue
    if macos_passed "$id" "$sha"; then
      echo "All macOS jobs passed for $sha in CI run $id"
      return
    else
      rc=$?
      if [[ $rc != 1 ]]; then return "$rc"; fi
    fi
  done <<<"$ids"
  echo "::error::No CI run passed all macOS jobs on $sha" >&2
  return 1
}

# The neighboring scheduled runs, nearest first on either side. Include queued
# and in-progress runs so an unresolved night cannot hide a possible recovery.
adjacent_nightly_runs() {
  local runs=$1 number=$2 direction=$3
  jq -rs --argjson number "$number" --arg direction "$direction" '
    map(select(.event == "schedule" and
      (if $direction == "older" then .run_number < $number else .run_number > $number end))) |
    sort_by(.run_number) | if $direction == "older" then reverse else . end |
    .[] | [.id, .run_number, .head_sha, .status] | @tsv
  ' <<<"$runs"
}

# Record the notice for a known failed run. A subshell gives each notice its
# own temporary body and EXIT cleanup when a recovery reconciles two streaks.
notice_failure() (
  local runs=$1 id=$2 number=$3 notes rc
  local direction adjacent other other_number other_sha other_status first marker marked_newer pending=

  # The recorded issue, rather than a prior failed run, is proof of delivery.
  notes=$(gh api --paginate "repos/$repo/issues?state=all&per_page=100" --jq \
    '.[] | select(.pull_request == null and .user.login == "github-actions[bot]") | .body // ""') || return 2
  if grep -Fxq -- "<!-- beam-macos-nightly:$id -->" <<<"$notes"; then return; fi

  # Look both ways to accommodate late completion and reruns. Only markers
  # on failed nights in this streak count; a passing night ends it.
  first=$id
  for direction in older newer; do
    adjacent=$(adjacent_nightly_runs "$runs" "$number" "$direction") || return 2
    if [[ $direction == newer ]]; then
      # A future night matters only if a recorded marker might already cover
      # this failure. Without such a candidate, unavailable future jobs cannot
      # prevent delivery of a known failure. A candidate still needs a proven
      # uninterrupted sequence of failed nights before it counts.
      marked_newer=false
      while IFS=$'\t' read -r other other_number other_sha other_status; do
        [[ -n $other ]] || continue
        if grep -Fxq -- "<!-- beam-macos-nightly:$other -->" <<<"$notes"; then marked_newer=true; break; fi
      done <<<"$adjacent"
      [[ $marked_newer == true ]] || continue
    fi
    while IFS=$'\t' read -r other other_number other_sha other_status; do
      [[ -n $other ]] || continue
      if [[ $other_status != completed ]]; then
        pending=${pending:-$other}
        break
      fi
      if nightly_macos_passed "$other" "$other_sha"; then break; else rc=$?; fi
      if [[ $rc == 3 ]]; then pending=${pending:-$other}; break; fi
      if [[ $rc != 1 ]]; then return "$rc"; fi
      if grep -Fxq -- "<!-- beam-macos-nightly:$other -->" <<<"$notes"; then return; fi
      if [[ $direction == older ]]; then first=$other; fi
    done <<<"$adjacent"
  done

  # An unresolved preceding run, or a newer run before a recorded marker,
  # might join this failure to an already noticed streak or separate it by
  # recovering. Wait for its completion instead of opening a duplicate.
  if [[ -n $pending ]]; then
    echo "::warning::Deferring nightly notice for $id until scheduled run $pending completes" >&2
    return 2
  fi

  # Anchor new notices to the first failed night, including when delivery was
  # delayed. The notice workflow serializes creation and searches all issues.
  marker="<!-- beam-macos-nightly:$first -->"
  body=$(mktemp) || return 2
  trap 'rm -- "$body"' EXIT
  printf 'The [scheduled CI run](%s/%s/actions/runs/%s) did not pass all macOS jobs.\n\n%s\n' \
    "${GITHUB_SERVER_URL:-https://github.com}" "$repo" "$id" "$marker" > "$body" || return 2
  gh issue create --repo "$repo" --title 'Nightly macOS checks failed' --body-file "$body"
)

notice_nightly() {
  local id=${1:?nightly run ID is required} branch=${2:?branch is required} runs number sha status rc
  local direction adjacent other other_number other_sha other_status result=0
  runs=$(workflow_runs -f event=schedule -f "branch=$branch")
  read -r number sha status < <(jq -rs --arg id "$id" '
    .[] | select((.id | tostring) == $id and .event == "schedule") |
    [.run_number, .head_sha, .status] | @tsv
  ' <<<"$runs")
  if [[ $status != completed ]]; then
    echo "::error::Scheduled run $id has not completed" >&2
    return 2
  fi
  if nightly_macos_passed "$id" "$sha"; then
    # A passing run can separate two failed streaks whose notices were
    # deferred or interrupted. Reconcile the immediate neighbor on each side
    # independently, without replaying unrelated history.
    for direction in older newer; do
      adjacent=$(adjacent_nightly_runs "$runs" "$number" "$direction") || return 2
      [[ -n $adjacent ]] || continue
      IFS=$'\t' read -r other other_number other_sha other_status <<<"$adjacent"
      [[ $other_status == completed ]] || continue
      if nightly_macos_passed "$other" "$other_sha"; then continue; else rc=$?; fi
      if [[ $rc == 3 ]]; then continue; fi
      if [[ $rc != 1 ]]; then result=$rc; continue; fi
      if notice_failure "$runs" "$other" "$other_number"; then :; else result=$?; fi
    done
    return "$result"
  else
    rc=$?
  fi
  if [[ $rc == 3 ]]; then
    echo "::warning::Deferring nightly notice for $id until its current attempt completes" >&2
    return 2
  fi
  if [[ $rc != 1 ]]; then return "$rc"; fi
  notice_failure "$runs" "$id" "$number"
}

case ${1:-} in
  require) require_macos "${2:-}" ;;
  notice) notice_nightly "${2:-}" "${3:-}" ;;
  *) echo 'usage: macos-check.sh require SHA | notice RUN_ID BRANCH' >&2; exit 2 ;;
esac
