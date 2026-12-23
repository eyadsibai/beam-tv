# AUR packages

- rimokon builds the latest release from source.
- rimokon-bin installs the same release's prebuilt rimokon-linux-* executable with its support files.
- beam-tv and beam-tv-bin are the same two packages under their names from before the rename.
  They get every release too, and their message says how to move to the new names.

The old names aren't empty packages that depend on the new ones. For that,
pacman has to ask whether to remove the old package. An update that asks
nothing (yay --noconfirm, as Omarchy's update runs it) answers no, and then
none of the AUR's packages is updated.

So any two of the four conflict, and beam-tv-git with all of them. The new
packages also provide and replace the old names, so `yay -S rimokon-bin`
takes the old package's place after one yes. An old recipe is the new one but for
its name, description, relations and message: change both together, or a test
in core/internal/ci fails.

The new packages share rimokon.install, the old ones beam-tv.install, and all
four install-files.sh. The release workflow fills the version and checksums
from the CI-approved tag before building. A local source build runs a short
version and native unit check. The AUR workflow runs the test packages that use
Arch's own tools; the rest of the suite runs in ci.yml. The workflow also
builds all four, and check-upgrade.sh takes v0.12.0's packages in a disposable
Arch container through an update that asks nothing, along with an unrelated
package, then to the new name and back. The finished prebuilt packages must
contain the exact release executable on both architectures. The arm64
comparison packages the original arm64 asset without running it on x86_64; the
native release job tests that binary.

The owner claims the two new AUR names by publishing their first packages. Until
then the release workflow publishes none of the four. After that it publishes
all four, and stops before the first if the AUR won't let it push one of them.
Without the deployment key it builds and verifies but does not publish.
