#!/usr/bin/env bash
# Require a successful Linux CI run on the exact tag commit before publication.
set -euo pipefail
repo=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}
sha=${1:?commit is required}
tag=${2:?tag is required}
required='["plan","checks","go","contract-go","contract-one-loopback","e2e","distros (ubuntu:24.04)","distros (debian:stable)","distros (fedora:latest)","nix","test"]'

# The tag and CI workflows start together, so allow time for the check run to
# appear and finish. A failed, completed run must be rerun before publication.
for ((try=1; try<=${BEAM_LINUX_CHECK_TRIES:-90}; try++)); do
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
  if jq -e 'length > 0 and all(.[]; .status == "completed")' >/dev/null <<<"$matching"; then
    break
  fi
  if ((try < ${BEAM_LINUX_CHECK_TRIES:-90})); then sleep 60; fi
done
echo "::error::No CI run passed all Linux jobs on tag $tag ($sha)" >&2
exit 1
