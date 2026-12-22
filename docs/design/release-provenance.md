# Release provenance and signed checksums (#688)

Design for approval. No signing or release workflow changes yet. The Linux package work in [#657](https://github.com/eyadsibai/beam-tv/pull/657) must land before implementation, so its final artifact names and checks can be used.

## Recommendation

Publish a GitHub build provenance attestation for every downloadable executable, package and app archive, and a separate attestation whose subject is the actual `SHA256SUMS` file. A user can then verify the signed manifest as well as each download. A plain checksum verifies bytes against a file, while the signed attestation also identifies the workflow that produced those bytes.

Use the current GitHub-maintained `actions/attest` action, with a reviewed full commit SHA and version comment. It is the successor to `actions/attest-build-provenance` named in the issue. Provenance is its default mode. Beam's public repository can use GitHub artifact attestations with Sigstore keyless signing, without a new signing secret or any dependency in the installed Beam program. [GitHub attestation guide](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations) · [Action documentation](https://github.com/actions/attest) · [Compatibility wrapper](https://github.com/actions/attest-build-provenance).

The signed manifest attestation is the recommended signature for `SHA256SUMS`. Its signature and certificate are held with the attestation in GitHub, so another signature file does not need to be attached to the release. A detached Cosign signature bundle is an optional second step if the maintainer wants it (see below).

An attestation demonstrates provenance and integrity under the repository's workflow identity. The release gates establish that tests passed. Continue requiring those gates and the existing tag policy. This proposal makes no claim of reproducible builds, Apple notarization, package-manager signature trust, or protection from a compromised trusted workflow. GitHub-generated source archives and third-party repository packages are outside the release-asset list. The package-manager checksum verification remains in place.

## Exactly what gets attested

| Builder | Subjects |
| --- | --- |
| Linux amd64 | `beam-linux-amd64`, and after #657 where applicable `beam-linux-amd64.deb`, `beam-linux-amd64.rpm` |
| Linux arm64 | `beam-linux-arm64`, and after #657 where applicable `beam-linux-arm64.deb`, `beam-linux-arm64.rpm` |
| macOS | `Beam-macOS.zip` (the final archive, not a directory or an intermediate binary) |
| Manifest preparation | `SHA256SUMS` |

Use the same explicit ordered inventory for artifact validation, checksum generation, provenance checks and upload. Preserve the existing order and file naming, including #657's package-eligibility result when it lands. The checksum manifest contains exactly one SHA-256 line per payload, no line for itself. All payloads must be present, nonempty regular files with expected basenames. Reject duplicates, extra files, symlinks and malformed or missing manifest lines. Give each builder its own artifact directory through validation so that duplicate names cannot be silently overwritten during download.

## Workflow and trust boundaries

Today `.github/workflows/release.yml` resolves the tag to an approved commit in `linux-ci`, checks the native Linux jobs and exact binaries, checks the macOS jobs, downloads the builders' artifacts, writes `SHA256SUMS`, and only then creates or updates the release. The publish step checks that the tag still resolves to the approved commit and refuses changes to bytes already published. Extend those guarantees as follows.

1. **Resolve and gate the tag.** Require the same exact Linux/macOS CI receipts and existing tag-movement checks. For a newly attested release, require `github.ref` to be `refs/tags/$TAG`, `github.workflow_ref` to be `eyadsibai/beam-tv/.github/workflows/release.yml@refs/tags/$TAG`, and both `github.sha` and `github.workflow_sha` to identify the approved peeled tag commit. In particular, `workflow_dispatch` with an old tag as input while running the workflow on the main branch is insufficient. Checking out the tag does not change the OIDC identity. Fail early on mismatched tag, ref, commit or workflow. Cover both annotated and lightweight tags in tests. Retry through the original tagged workflow run. [Workflow contexts](https://docs.github.com/en/actions/reference/workflows-and-actions/contexts).
2. **Build and attest each payload on its producer.** Linux signs after the native contracts, package builds and smoke checks, against the exact files it uploads. macOS signs the final ZIP after its existing required CI and app build. Use literal subject paths or the exact validated list of paths, with no automatic discovery of test outputs or broad recursive globs. Upload only validated assets into the same workflow run. No release writes or AUR/tap deploy keys are available to these jobs.
3. **Prepare and attest the manifest.** Add a release-preparation job with read-only contents permission, depending on all gated builders. Download this run's distinct artifacts. Verify every payload against the expected repository, signer workflow, source ref and commit. Also require a verified statement subject with the expected asset name and matching digest (`gh attestation verify --format json`, `verificationResult.statement.subject`). Assert the producer's subject naming convention in the inert proof before enabling production. This catches a renamed or swapped architecture even when its bytes have valid provenance from the same tag. Calculate the canonical `SHA256SUMS`, verify it against the inventory, and attest `SHA256SUMS` as a single file with `subject-path`. Passing its contents as `subject-checksums` would attest the payload hashes again and leave the manifest's bytes unauthenticated. Upload this exact manifest as a workflow artifact. Check tag identity at both builder and manifest boundaries. GitHub stores the signed claims independently of the release asset names.
4. **Publish only after provenance verification.** The publisher downloads only those validated run artifacts and the exact manifest, verifies the manifest and every payload again against policy, recomputes their hashes, then checks the tag. Keep the current draft-before-publication ordering and existing comparison of published bytes. Failed, skipped or cancelled preparation/attestation/verification must block publication and downstream AUR/Homebrew updates. The publisher has no OIDC signing permission. It must not run downloaded executables.
5. **Reconcile retries.** Do not recreate the manifest with anything beyond the existing deterministic checksum procedure. Once a tag's assets are public, compare each existing asset with the verified candidate before uploading any missing one. Never replace mismatched bytes. Use the original run's artifacts for failed-job retries. A new build of the same tag whose ZIP or any other payload differs fails, even if it has a valid attestation. Publish a new tag for new bytes. Multiple attestations of identical bytes can exist in GitHub's attestation API without modifying any release asset. For recovery of partially uploaded drafts, only publish after all expected assets and manifest have been verified. Keep per-tag publication serialization and recheck the tag before making a draft public.

Give only the Linux, macOS and manifest-preparation jobs `id-token: write` and `attestations: write`. Retain `contents: read` and `actions: read` where required for CI/artifact lookup. The GitHub action must request explicit subjects, disable registry pushes and storage record creation, and use the job's automatic token. File attestations need neither `packages: write` nor artifact storage metadata permission. The publisher needs `attestations: read` to look up claims using its automatic token. Verify this least-privilege configuration in the test job before enabling the release path. Scope `contents: write` to the existing publisher and default the other jobs to read-only. AUR/tap retain their own existing deploy credentials and latest-release selection semantics. They receive neither OIDC nor attestation write permissions. [Permission and subject inputs](https://github.com/actions/attest) · [Attestation lookup permission](https://docs.github.com/en/rest/repos/attestations).

The first release containing the implemented policy uses the new format. Earlier releases keep the bytes and the verification method they had when published. Do not backfill provenance for old builds using a newer workflow's identity. Their recovery path is the original failed workflow jobs and existing guards, where those are available. Any newly dispatched attestation workflow whose ref is incompatible fails even for an older tag. If old-tag repair outside its original run still needs support, decide that separately rather than permitting a main-branch signing fallback.

## Verification instructions for docs/install.md

After the implementation is approved and first used, explain which tag first has attestations. For that tag or later attested releases, download the desired asset and `SHA256SUMS` from the same release. With an authenticated recent `gh` CLI, use the same verification policy for either. Replace `TAG` with the exact release tag and `ASSET` with the downloaded file name. On a hosted runner or user's machine this checks the downloaded bytes before installation, regardless of whether the asset is executable.

```sh
TAG=vX.Y.Z
ASSET=Beam-macOS.zip
REPO=eyadsibai/beam-tv
verify() {
    gh attestation verify "$1" --repo "$REPO" \
        --signer-workflow "$REPO/.github/workflows/release.yml" \
        --source-ref "refs/tags/$TAG" \
        --deny-self-hosted-runners
}
verify SHA256SUMS && verify "$ASSET" &&
    entry=$(awk -v file="$ASSET" '$2 == file { print; found++ } END { if (found != 1) exit 1 }' SHA256SUMS) &&
    printf '%s\n' "$entry" | shasum -a 256 -c -
```

All these checks must succeed. The final check compares the verified asset against the single named entry in the signed manifest. On Linux use `sha256sum -c -` in place of `shasum -a 256 -c -` if necessary. If a user has an independently known good full source commit SHA (for example from a trusted release announcement), add `--source-digest "$APPROVED_SHA"` to both attestation calls. The publisher always supplies that flag using the CI-approved commit. Enforce the verifier's default SLSA provenance predicate and GitHub Actions OIDC issuer. Users who download all payloads can also run `sha256sum -c SHA256SUMS` on Linux or `shasum -a 256 -c SHA256SUMS` on macOS after verifying the manifest. Missing or invalid attestations fail verification for a release advertised as attested. Older releases with no attestation use their existing checksum instructions, explicitly identified as such. [GitHub CLI verification options](https://cli.github.com/manual/gh_attestation_verify).

### Optional detached signature

GitHub can return the attestation bundle for local verification via `gh attestation download`; offline verification also needs a trusted root and the same source/workflow identity policy. [Download bundles](https://cli.github.com/manual/gh_attestation_download) · [Verify bundles](https://cli.github.com/manual/gh_attestation_verify).

If the maintainer also wants an independent published blob-signature bundle, use keyless Cosign to sign `SHA256SUMS` in the manifest job. Pin and verify Cosign's installer/artifact. Publish `SHA256SUMS.sigstore.json` with the manifest and verify its OIDC issuer `https://token.actions.githubusercontent.com` and exact certificate identity `https://github.com/eyadsibai/beam-tv/.github/workflows/release.yml@refs/tags/$TAG`, in addition to the GitHub attestations. The bundle carries certificate and transparency log proof, so creating a new one is not byte-reproducible. On retry retain the exact verified original bundle, or fail if an already-public bundle is different. It is not included in its own manifest. [Sigstore blob signing](https://docs.sigstore.dev/cosign/signing/signing_with_blobs/) · [Blob verification](https://docs.sigstore.dev/cosign/verifying/verify/). Recommend deferring this separate artifact unless offline publication requirements justify its maintenance cost. There is no long-lived signing key to distribute in either proposal.

## Acceptance tests (after design approval)

Use sealed Go workflow tests with fake `gh`, git ref responses and a small fixture inventory of fake binary/package/archive bytes. Add each failing guard test first, then implement and restore the old behavior to show the test fails. Extend `TestReleaseCannotIgnoreFailedJobs`, `TestReleaseTestStepsCannotMaskFailures`, `TestReleasePublishesVerifiedArtifacts`, `TestReleaseBuildsShareApprovedCommit` and `TestReleasePublisherGuardsPublicAssets` in `core/internal/ci` where appropriate. Keep existing Linux exact-tag and macOS artifact tests. No new product code or Python is needed.

- Missing, duplicate, wrong-name, unexpected or changed payloads; valid same-tag digest attested under the wrong architecture name; package-eligibility mismatch; file listed twice or omitted in `SHA256SUMS`; manifest modified after signing; attest only payloads and forget manifest. Each must fail before any publication call.
- Verify exact repo/workflow/ref/approved SHA and reject valid but inappropriate attestations, wrong source SHA, tag drift during publication, non-tag manual dispatch, an older tag, and missing provenance. Test annotated and lightweight ref resolution. A verifier nonzero result cannot be converted into success.
- Exercise the successful draft flow and public matching retry. A previously published differing payload or manifest fails before any upload. A matching retry keeps original files. Repointing the tag or cancelling a required step blocks downstream publish/packaging. Inspect job permissions to prove publisher/deploy jobs lack signer permissions and builders cannot publish releases.
- Confirm every architecture and format from #657 is attested on its actual builder, including optional packages when eligible. Use release CI's normal binary, package and Mac checks rather than an extra build.
- With separate approval, validate the official action/CLI on a manually dispatched, test-only workflow in this public repository using synthetic inert fixture files and a distinct test workflow identity scoped to the approved ref. Grant only read access, OIDC and attestation permissions. Exercise positive verification, wrong workflow/ref, changed bytes and unsigned manifest failure. No tag, release, package publication, deploy credentials or user devices. Remove the temporary workflow once its results are recorded. The release verifier must reject the test workflow identity.

## Decisions requested

1. Approve GitHub-native signed per-asset provenance and the signed manifest via its own attestation, with no detached signature asset in the first iteration.
2. Approve exact tag-ref matching, no retrospective signing and original-run recovery for old releases. Decide if a separate legacy read-only verification mode is necessary.
3. Approve the isolated manifest job and verification before publication, and the inert workflow-dispatch attestation proof once implementation begins. Keep this PR draft until these decisions and #657's release workflow merge are resolved.
