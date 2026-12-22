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
The AUR verification workflow builds the two real packages and the transition
recipes, installs a synthetic v0.12 predecessor in a disposable Arch container,
and checks the package manager's replacement and both command names.

The owner claims the two new AUR names, publishes their first packages and the
final old-name transition packages, and files the AUR merge request. The
release workflow only updates existing new AUR repositories after that.
Without the deployment key it builds and verifies but does not publish.
