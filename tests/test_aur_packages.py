"""The AUR packages (packaging/aur): beam-tv-bin and beam-tv."""
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parent.parent
AUR = ROOT / "packaging" / "aur"
PACKAGES = ("beam-tv-bin", "beam-tv")


def field(pkgbuild, name):
    """A PKGBUILD array's items, as written (one per line or on one line)."""
    m = re.search(rf"^{name}=\((.*?)\)\s*$", pkgbuild, re.M | re.S)
    if not m:
        return None
    return re.findall(r"'[^']*'|\"[^\"]*\"", m.group(1))


class Packages(unittest.TestCase):
    def pkgbuild(self, name):
        return (AUR / name / "PKGBUILD").read_text()

    def test_they_need_the_same_programs(self):
        # The same Beam, so the same programs, and the same as Homebrew's and Nix's (docs/install.md)
        for name in ("depends", "optdepends"):
            want = field(self.pkgbuild("beam-tv"), name)
            self.assertTrue(want, name)
            self.assertEqual(field(self.pkgbuild("beam-tv-bin"), name), want, name)

    def test_each_replaces_the_other_and_the_old_git_package(self):
        # beam-tv-git (main, no longer updated) is still installed on some machines
        for p in PACKAGES:
            conflicts = {c.strip("'\"") for c in field(self.pkgbuild(p), "conflicts")}
            self.assertEqual(conflicts, (set(PACKAGES) | {"beam-tv-git"}) - {p}, p)

    def test_the_release_workflow_has_lines_to_fill_in(self):
        # release.yml replaces these lines with the tag's version and checksums
        for p, lines in (("beam-tv", ("pkgver=", "sha256sums=")),
                         ("beam-tv-bin", ("pkgver=", "sha256sums=", "sha256sums_x86_64=", "sha256sums_aarch64="))):
            text = self.pkgbuild(p)
            for line in lines:
                self.assertEqual(len(re.findall(rf"^{line}", text, re.M)), 1, f"{p}: {line}")
        workflow = (ROOT / ".github" / "workflows" / "release.yml").read_text()
        for asset in ("beam-core-linux-amd64", "beam-core-linux-arm64"):
            self.assertIn(asset, workflow)
            self.assertIn(asset, self.pkgbuild("beam-tv-bin"))

    def test_they_share_the_install_message(self):
        for p in PACKAGES:
            self.assertEqual((AUR / p / "beam-tv.install").read_text(), (AUR / "beam-tv.install").read_text(), p)


@unittest.skipUnless(sys.platform.startswith("linux") and shutil.which("install"), "GNU install and find")
class InstallFiles(unittest.TestCase):
    """install-files.sh, run from the top of the source as each package() runs it."""

    def test_it_lays_out_beam(self):
        with tempfile.TemporaryDirectory() as tmp:
            pkgdir = pathlib.Path(tmp) / "pkg"
            core = pathlib.Path(tmp) / "beam-core"
            core.write_text("#!/bin/sh\n")
            p = subprocess.run(["bash", str(AUR / "install-files.sh"), str(pkgdir), str(core), "beam-tv-bin"],
                               cwd=ROOT, capture_output=True, text=True, check=False)
            self.assertEqual(p.returncode, 0, p.stderr)
            self.assertTrue(os.access(pkgdir / "usr/lib/beam-tv/bin/beam-core", os.X_OK))
            self.assertTrue((pkgdir / "usr/share/licenses/beam-tv-bin/LICENSE").is_file())
            for tool in ("beam", "lgtv", "samsungtv", "androidtv", "cectv", "cast", "dlna", "tv-screen"):
                path = pkgdir / "usr/bin" / tool
                self.assertTrue(path.is_symlink() or path.is_file(), tool)
                # each points into /usr/lib/beam-tv/bin, as a link or a small script
                target = os.readlink(path) if path.is_symlink() else path.read_text()
                self.assertIn(f"/usr/lib/beam-tv/bin/{tool}", target, tool)
            # The remote app, where beam (in /usr/lib/beam-tv/bin) looks: ../../../share/beam-tv/apps/linux
            app = pkgdir / "usr/share/beam-tv/apps/linux"
            self.assertTrue(os.access(app / "open-window", os.X_OK))
            for f in ("shell.qml", "RemoteWindow.qml", "CastWindow.qml", "Beam/Style.qml", "i18n/ar.json"):
                self.assertTrue((app / f).is_file(), f)
                self.assertFalse(os.access(app / f, os.X_OK), f)
            self.assertEqual((pkgdir / "usr/lib/beam-tv/bin/../../../share/beam-tv/apps/linux").resolve(), app.resolve())
            unit = (pkgdir / "usr/lib/systemd/user/beam-mpris.service").read_text()
            self.assertIn("\nExecStart=/usr/bin/beam mpris\n", unit)


if __name__ == "__main__":
    unittest.main()
