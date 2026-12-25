#!/usr/bin/env bash
# Require a successful Linux CI run on the exact tag commit before publication.
set -euo pipefail
repo=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}
sha=${1:?commit is required}
tag=${2:?tag is required}
required='["plan","checks","go (contracts)","go (rest)","go-minimum","linux-app","raycast-tests","contract-go (other)","contract-go (caster)","contract-one-loopback (other)","contract-one-loopback (caster)","e2e","distros (ubuntu:24.04)","distros (debian:stable)","distros (fedora:latest)","nix","test"]'

# A repair runs this checker from the current workflow against an older tag.
# Only tags containing the extension have a Raycast job. Fail if Git can't
# read the target tree rather than treating it as a pre-extension tag.
raycast=$(git ls-tree -d --name-only "$sha" -- raycast)
if [[ -z $raycast ]]; then
  required=$(jq -c '. - ["raycast-tests"]' <<<"$required")
fi

# The same for the Go jobs, whose names and shards were others before #742 divided them anew
workflow=$(git show "$sha:.github/workflows/ci.yml")
if [[ $workflow != *'shard: ["contracts", "rest"]'* ]]; then
  required=$(jq -c '. - ["go (contracts)","go (rest)","contract-go (caster)","contract-one-loopback (caster)"] +
    ["go","contract-go (caster-1)","contract-go (caster-2)","contract-one-loopback (caster-1)","contract-one-loopback (caster-2)"]' <<<"$required")
fi

# The tag and CI workflows start together, so allow time for the check run to
# appear and finish. A failed, completed run must be rerun before publication.
for ((try=1; try<=${RIMOKON_LINUX_CHECK_TRIES:-90}; try++)); do
  runs=$(gh api --paginate --method GET "repos/$repo/actions/workflows/ci.yml/runs" \
    -f per_page=100 -f "head_sha=$sha" -f "branch=$tag" --jq '.workflow_runs[]')
  matching=$(jq -cs --arg sha "$sha" --arg tag "$tag" '
    [.[] | select(.head_sha == $sha and .head_branch == $tag and
      (.event == "push" or .event == "workflow_dispatch"))]' <<<"$runs")
  ids=$(jq -r '.[] | select(.status == "completed") | .id' <<<"$matching")
  while IFS= read -r id; do
    [[ -n $id ]] || continue
    jobs=$(gh api --paginate "repos/$repo/actions/runs/$id/jobs?filter=latest&per_page=100" --jq '.jobs[]')
    if jq -es --arg sha "$sha" --argjson required "$required" '
      . as $jobs | all($required[]; . as $name |
        [$jobs[] | select(.name == $name)] | length == 1 and .[0].head_sha == $sha and
        .[0].status == "completed" and .[0].conclusion == "success")' >/dev/null <<<"$jobs"; then
      echo "All Linux jobs passed on $tag ($sha) in CI run $id"
      exit 0
    fi
  done <<<"$ids"
  # The list was read before the jobs. A rerun started in between has pending
  # jobs while the list still says completed: stop only if every run is still
  # completed on the same attempt. Wait for one that moved, or can't be read.
  if jq -e 'length > 0 and all(.[]; .status == "completed")' >/dev/null <<<"$matching"; then
    settled=true
    while IFS=$'\t' read -r id attempt; do
      row=$(gh api "repos/$repo/actions/runs/$id" --jq '[.head_sha, .status, .run_attempt] | @tsv' </dev/null) || row=
      IFS=$'\t' read -r live_sha status live_attempt extra <<<"$row"
      if [[ $live_sha != "$sha" || $status != completed || $live_attempt != "$attempt" || -n $extra ]]; then
        settled=false
      fi
    done < <(jq -r '.[] | [.id, .run_attempt] | @tsv' <<<"$matching")
    if [[ $settled == true ]]; then break; fi
  fi
  if ((try < ${RIMOKON_LINUX_CHECK_TRIES:-90})); then sleep 60; fi
done
echo "::error::No CI run passed all Linux jobs on tag $tag ($sha)" >&2
exit 1
