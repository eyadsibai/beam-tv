#!/usr/bin/env bash
# Release files only. Builders give the runner the hashes and the artifact
# service the bytes. Neither the signer nor the publisher runs a downloaded file.
set -euo pipefail
export LC_ALL=C
shopt -s nullglob dotglob

die() { echo "::error::$*" >&2; exit 1; }

identity() {
  # Do not sign an older release on a dispatch from a newer workflow.
  [[ $TAG =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)([-+][A-Za-z0-9.+-]+)?$ ]] ||
    die "Invalid release tag"
  if [[ $TAG =~ ^v0\.([0-9]|1[0-3])\. || $TAG == v0.14.0-* ]]; then
    die "Use that release's original workflow. Attestations begin at v0.14.0."
  fi
  [[ $GITHUB_REF == "refs/tags/$TAG" &&
     $GITHUB_WORKFLOW_REF == "$GITHUB_REPOSITORY/.github/workflows/release.yml@$GITHUB_REF" &&
     $APPROVED_SHA =~ ^[0-9a-f]{40}$ &&
     $GITHUB_WORKFLOW_SHA == "$APPROVED_SHA" && $GITHUB_SHA == "$APPROVED_SHA" ]] ||
    die "Use the release workflow at the approved tag and commit"
  local head
  head=$(git ls-remote --exit-code origin "$GITHUB_REF" "$GITHUB_REF^{}" |
    awk -v ref="$GITHUB_REF" '$2 == ref {direct=$1} $2 == ref "^{}" {peeled=$1} END {print (peeled ? peeled : direct)}')
  [[ $head == "$APPROVED_SHA" ]] || die "The release tag moved or disappeared"
}

# Only constant names enter the output or a check command. Do not parse file
# names, shell syntax or paths from an artifact or a job output.
files() {
  case "$1" in
    amd64|arm64)
      names=("rimokon-linux-$1" "beam-linux-$1" "rimokon-linux-$1.deb" "rimokon-linux-$1.rpm") ;;
    macos) names=(Beam-macOS.zip Rimokon-macOS.zip) ;;
    *) die "Unknown builder" ;;
  esac
}

# digest hashes what it reads. Linux always has sha256sum (Arch keeps shasum off the
# usual PATH), and an older Mac only shasum.
digest() {
  if command -v sha256sum >/dev/null; then sha256sum; else shasum -a 256; fi
}

# The digest string is fixed width: one 64-character hex digest per name, in files() order.
inventory() {
  local folder=$1 file line
  shift
  [[ -d $folder && ! -L $folder ]] || die "Missing or linked artifact directory"
  local actual=("$folder"/*)
  (( ${#actual[@]} == $# )) || die "Wrong number of files in $folder"
  for file in "$@"; do
    [[ -f $folder/$file && ! -L $folder/$file && -s $folder/$file ]] ||
      die "Missing, linked or empty file: $file"
    line=$(digest < "$folder/$file") || die "Could not hash $file"
    [[ ${line%% *} =~ ^[0-9a-f]{64}$ ]] || die "Invalid digest for $file"
    printf '%s' "${line%% *}"
  done
}

# Check the verified statement itself: another architecture, and the old
# name for this very file, can both have valid claims for the same tag.
verify_file() {
  local file=$1 sha
  sha=$(sha256sum "$file")
  gh attestation verify "$file" --repo "$GITHUB_REPOSITORY" \
    --cert-identity "https://github.com/$GITHUB_WORKFLOW_REF" \
    --cert-oidc-issuer https://token.actions.githubusercontent.com \
    --source-ref "$GITHUB_REF" --source-digest "$APPROVED_SHA" --signer-digest "$APPROVED_SHA" \
    --predicate-type https://slsa.dev/provenance/v1 --deny-self-hosted-runners --format json |
    jq -e --arg file "$file" --arg digest "${sha%% *}" '
      any(.[]; .verificationResult.statement.subject |
         length == 1 and .[0].name == $file and .[0].digest.sha256 == $digest)
    ' >/dev/null
}

case "$1" in
  identity) identity; exit 0 ;;
  inventory)
    files "$2"
    hashes=$(inventory "$3" "${names[@]}")
    printf '%s=%s\n' "$2" "$hashes" >> "$GITHUB_OUTPUT"
    exit 0 ;;
  prepare|verify) ;;
  *) die "Expected identity, inventory, prepare or verify" ;;
esac

identity
[[ $PACKAGE_RELEASE == yes && $RENAME_RELEASE == yes ]] || die "Missing package or rename approval"
# Keep the established SHA256SUMS order, including the compatibility names.
assets=(rimokon-linux-amd64 rimokon-linux-arm64 Beam-macOS.zip
        rimokon-linux-amd64.deb rimokon-linux-arm64.deb rimokon-linux-amd64.rpm rimokon-linux-arm64.rpm
        beam-linux-amd64 beam-linux-arm64 Rimokon-macOS.zip)
dirs=(incoming/*)
want=3
if [[ $1 == verify ]]; then want=4; fi
[[ ${#dirs[@]} == "$want" && ! -L incoming ]] || die "Unexpected release artifacts"
for group in amd64 arm64 macos; do
  files "$group"
  case "$group" in
    amd64) folder=incoming/release-linux-amd64; expected=$AMD64 ;;
    arm64) folder=incoming/release-linux-arm64; expected=$ARM64 ;;
    macos) folder=incoming/release-macos; expected=$MACOS ;;
  esac
  hashes=$(inventory "$folder" "${names[@]}")
  [[ -n $expected && $hashes == "$expected" ]] || die "The $group files changed after the build"
  for file in "${names[@]}"; do
    [[ ! -e $file && ! -L $file ]] || die "Unexpected existing asset: $file"
    cp -- "$folder/$file" "$file"
  done
done
cmp rimokon-linux-amd64 beam-linux-amd64
cmp rimokon-linux-arm64 beam-linux-arm64

if [[ $1 == prepare ]]; then
  sha256sum "${assets[@]}" > SHA256SUMS
  sha256sum --check --strict SHA256SUMS
  identity
else
  inventory incoming/verified SHA256SUMS >/dev/null
  mv incoming/verified/SHA256SUMS .
  # Compare exact bytes before asking a checksum tool to open any path.
  sha256sum "${assets[@]}" | cmp - SHA256SUMS
  verify_file SHA256SUMS
  for file in "${assets[@]}"; do verify_file "$file"; done
  identity
  mkdir dist
  mv -- "${assets[@]}" SHA256SUMS dist/
fi
