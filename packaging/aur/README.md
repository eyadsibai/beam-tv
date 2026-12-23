# AUR packages

- rimokon builds the latest release from source.
- rimokon-bin installs the same release's prebuilt rimokon-linux-* executable with its support files.
- beam-tv and beam-tv-bin are the final dependency-only transition packages. Neither installs a second executable.

The new packages provide the old names and conflict with and replace the old
executable packages (versions below 0.13.0). That version boundary allows
the dependency-only transition packages to coexist with the new installation.
The previous beam-tv-git package still conflicts with both new packages.

The new packages share rimokon.install and install-files.sh. The release
workflow fills the version and checksums from the CI-approved tag before building.
A local source build runs a short version and native unit check. The AUR
workflow runs the test packages that use Arch's own tools; the rest of the
suite runs in ci.yml. The workflow also builds the primary and transition
recipes, installs a v0.12 layout fixture in a disposable Arch container, and
checks the package manager's replacement in both simultaneous-install argument
orders and a primary-first upgrade. The finished prebuilt packages must contain the exact release executable on both
architectures. The arm64 comparison packages the original arm64 asset without
running it on x86_64; the native release job tests that binary.

The owner claims the two new AUR names, publishes their first packages and the
final old-name transition packages, and files the AUR merge request. The
release workflow only updates existing new AUR repositories after that.
Without the deployment key it builds and verifies but does not publish.
