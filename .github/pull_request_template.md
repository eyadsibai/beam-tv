<!-- What changes, and why. -->

- [ ] Native Go tests pass with discovery disabled and contracts in a verified private network (`BEAM_NO_DISCOVERY=1 BEAM_CONTRACT_STRICT=1 BEAM_TEST_OWN_NETWORK=1 go -C core test -race ./...` on Linux), with Go formatting and vet checks
- [ ] If people will notice the change: the README or the guides in `docs/`, the agent skill (`skills/beam/SKILL.md`) and the website (`site/index.html`) are updated in this PR
