# AUR package

`PKGBUILD` builds `omarchy-tv-remote-git` from the latest `main`.

Test locally:

```sh
cd packaging/aur && makepkg -si
```

Publish or update (needs an AUR account with your SSH key):

```sh
git clone ssh://aur@aur.archlinux.org/omarchy-tv-remote-git.git /tmp/aur-pkg
cp PKGBUILD omarchy-tv-remote.install /tmp/aur-pkg/
cd /tmp/aur-pkg && makepkg --printsrcinfo > .SRCINFO
git add PKGBUILD omarchy-tv-remote.install .SRCINFO && git commit -m "Update" && git push
```
