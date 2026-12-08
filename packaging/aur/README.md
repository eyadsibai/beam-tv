# AUR package

`PKGBUILD` builds `beam-tv-git` from the latest `main`.

Test locally:

```sh
cd packaging/aur && makepkg -si
```

Publish or update (needs an AUR account with your SSH key):

```sh
git clone ssh://aur@aur.archlinux.org/beam-tv-git.git /tmp/aur-pkg
cp PKGBUILD beam-tv.install /tmp/aur-pkg/
cd /tmp/aur-pkg && makepkg --printsrcinfo > .SRCINFO
git add PKGBUILD beam-tv.install .SRCINFO && git commit -m "Update" && git push
```

On `main`, the [AUR workflow](../../.github/workflows/aur.yml) does this for you whenever this folder changes, once the `AUR_SSH_PRIVATE_KEY` secret is set. Pull requests that touch it check that the package builds.
