# AUR packages

| Package | Builds | Published by |
|---|---|---|
| [`beam-tv-bin`](https://aur.archlinux.org/packages/beam-tv-bin) | the latest release, prebuilt: its source plus the `beam-core` the release attached | the [release workflow](../../.github/workflows/release.yml), for each tag |
| [`beam-tv`](https://aur.archlinux.org/packages/beam-tv) | the latest release, from its source | the release workflow, for each tag |
| [`beam-tv-git`](https://aur.archlinux.org/packages/beam-tv-git) | the latest `main`, from source | the [AUR workflow](../../.github/workflows/aur.yml), when this folder changes on `main` |

Each folder holds a package's `PKGBUILD`. They share `beam-tv.install` (the message after
installing) and `install-files.sh` (what goes where; it runs from the top of Beam's source).
`beam-tv` and `beam-tv-bin` say `pkgver=0.0.0` and `SKIP` checksums here: the release workflow
fills in each tag's version and checksums before it pushes them.

Pull requests that touch this folder or either workflow build all three from the pull request's
code, `beam-tv` and `beam-tv-bin` as if it were a release.

Both workflows push with the `AUR_SSH_PRIVATE_KEY` secret: the private half of an SSH key on
the AUR account that maintains the packages. Without it they only build.

Test `beam-tv-git` locally:

```sh
cd packaging/aur/beam-tv-git && makepkg -si
```
