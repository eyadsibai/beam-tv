# AUR packages

| Package | Builds | Published by |
|---|---|---|
| [`beam-tv-bin`](https://aur.archlinux.org/packages/beam-tv-bin) | the latest release, prebuilt: its source plus the `beam-linux-*` executable the release attached | the [release workflow](../../.github/workflows/release.yml), for each tag |
| [`beam-tv`](https://aur.archlinux.org/packages/beam-tv) | the latest release, from its source | the release workflow, for each tag |

Each folder holds a package's `PKGBUILD`. They share `beam-tv.install` (the message after
installing) and `install-files.sh` (what goes where; it runs from the top of Beam's source).
`beam-tv` and `beam-tv-bin` say `pkgver=0.0.0` and `SKIP` checksums here: the release workflow
fills in each tag's version and checksums before it pushes them.

Both conflict with `beam-tv-git`, the package that built `main` and is no longer updated, so
installing either replaces it.

The [AUR workflow](../../.github/workflows/aur.yml) builds both from a pull request's code, as if
it were a release, whenever this folder or either workflow changes.

The release workflow pushes with the `AUR_SSH_PRIVATE_KEY` secret: the private half of an SSH
key on the AUR account that maintains the packages. Without it, it only builds.

Try one locally, from a release:

```sh
cd packaging/aur/beam-tv-bin && sed -i 's/^pkgver=.*/pkgver=0.6.1/' PKGBUILD && updpkgsums && makepkg -si
```
