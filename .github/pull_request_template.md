<!-- What changes, and why. -->
<!-- For panel, Remote or Cast changes, link the relevant v0.12 decision and show how you checked the target device.
     https://github.com/eyadsibai/rimokon/blob/main/docs/design/remote-controls.md#acceptance-checks -->

- [ ] Native Go tests pass with discovery disabled and contracts in a verified private network (`BEAM_NO_DISCOVERY=1 RIMOKON_CONTRACT_STRICT=1 RIMOKON_TEST_OWN_NETWORK=1 go -C core test -race ./...` on Linux), with Go formatting and vet checks
- [ ] If people will notice the change: the README or the guides in `docs/`, the agent skill (`skills/rimokon/SKILL.md`) and the website (`site/index.html`) are updated in this PR
