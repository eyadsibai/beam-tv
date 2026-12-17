#!/usr/bin/env bash
# Check the macOS CI jobs for a release or notice the start of a nightly failure.
set -euo pipefail

repo=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}
required='["macos-unit (1/3)", "macos-unit (2/3)", "macos-unit (3/3)",
           "macos-contract-go (1/3)", "macos-contract-go (2/3)", "macos-contract-go (3/3)",
           "macos-app", "homebrew"]'

workflow_runs() {
  gh api --paginate --method GET "repos/$repo/actions/workflows/ci.yml/runs" \
    -f status=completed -f per_page=100 "$@" --jq '.workflow_runs[]'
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

require_macos() {
  local sha=${1:?commit is required} runs ids id rc
  runs=$(workflow_runs -f "head_sha=$sha")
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

notice_nightly() {
  local id=${1:?nightly run ID is required} branch=${2:?branch is required} runs number sha previous older previous_sha rc marker notes
  runs=$(workflow_runs -f event=schedule -f "branch=$branch")
  read -r number sha < <(jq -rs --arg id "$id" '
    .[] | select((.id | tostring) == $id and .event == "schedule") | [.run_number, .head_sha] | @tsv
  ' <<<"$runs")
  if macos_passed "$id" "$sha"; then return; else rc=$?; fi
  if [[ $rc != 1 ]]; then return "$rc"; fi

  previous=$(jq -rs --argjson number "$number" '
    map(select(.run_number < $number and .event == "schedule")) | max_by(.run_number) |
    if . == null then empty else [.id, .head_sha] | @tsv end
  ' <<<"$runs")
  if [[ -n $previous ]]; then
    read -r older previous_sha <<<"$previous"
    if macos_passed "$older" "$previous_sha"; then
      : # the failure started on this run
    else
      rc=$?
      if [[ $rc == 1 ]]; then return 0; fi
      return "$rc"
    fi
  fi

  # If this workflow runs again, don't post the same notice twice.
  marker="<!-- beam-macos-nightly:$id -->"
  notes=$(gh api --paginate "repos/$repo/issues?state=all&per_page=100" --jq \
    '.[] | select(.pull_request == null and .user.login == "github-actions[bot]") | .body // ""')
  if grep -Fxq -- "$marker" <<<"$notes"; then return; fi
  body=$(mktemp)
  trap 'rm -- "$body"' EXIT
  printf 'The [scheduled CI run](%s/%s/actions/runs/%s) did not pass all macOS jobs.\n\n%s\n' \
    "${GITHUB_SERVER_URL:-https://github.com}" "$repo" "$id" "$marker" > "$body"
  gh issue create --repo "$repo" --title 'Nightly macOS checks failed' --body-file "$body"
}

case ${1:-} in
  require) require_macos "${2:-}" ;;
  notice) notice_nightly "${2:-}" "${3:-}" ;;
  *) echo 'usage: macos-check.sh require SHA | notice RUN_ID BRANCH' >&2; exit 2 ;;
esac
