"""The AUR packages (packaging/aur): beam-tv-bin and beam-tv."""
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import textwrap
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

    def test_default_install_keeps_ffmpeg_and_optional_extractor(self):
        for package in PACKAGES:
            with self.subTest(package=package):
                text = self.pkgbuild(package)
                self.assertEqual(field(text, "depends"), ["'ffmpeg'"])
                optional = {entry.strip("'\"").split(":", 1)[0] for entry in field(text, "optdepends")}
                self.assertLessEqual({"yt-dlp", "iproute2"}, optional)
        source = self.pkgbuild("beam-tv")
        check_dependencies = field(source, "checkdepends")
        self.assertIsNotNone(check_dependencies, "source builds must declare their test dependencies")
        check_tools = {entry.strip("'\"") for entry in check_dependencies}
        self.assertLessEqual({"python", "jq", "iproute2"}, check_tools)

    def test_other_packages_do_not_wrap_optional_or_test_tools(self):
        brew = (ROOT / "packaging/homebrew/beam-tv.rb").read_text()
        dependencies = re.findall(r'^  depends_on "([^"]+)"(.*)$', brew, re.M)
        self.assertEqual({name for name, kind in dependencies if not kind}, {"ffmpeg"})
        self.assertIn('brew install yt-dlp', brew)
        nix = (ROOT / "flake.nix").read_text()
        self.assertIn("nativeBuildInputs = [ makeBinaryWrapper ];", nix)
        paths = [line for line in nix.splitlines() if "--prefix PATH" in line or "--suffix PATH" in line]
        self.assertTrue(paths)
        self.assertIn("ffmpeg-headless", "\n".join(paths))
        self.assertNotRegex("\n".join(paths), r"\b(?:python3?|uv|jq|yt-dlp|iproute2|bash)\b")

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
        for asset in ("beam-linux-amd64", "beam-linux-arm64"):
            self.assertIn(asset, workflow)
            self.assertIn(asset, self.pkgbuild("beam-tv-bin"))

    def test_release_layout_comes_from_the_checked_out_tag(self):
        workflow = (ROOT / ".github/workflows/release.yml").read_text()
        # Execute only the two local layout selections, never any release step.
        selections = re.findall(r"(?ms)^          if \[ -d core/cmd/beam \]; then\n.*?^          fi$", workflow)
        self.assertEqual(len(selections), 2)
        for selection in selections:
            for program in ("beam", "beam-core", None):
                with self.subTest(program=program), tempfile.TemporaryDirectory() as tmp:
                    if program:
                        (pathlib.Path(tmp) / "core/cmd" / program).mkdir(parents=True)
                    script = textwrap.dedent(selection) + '\nprintf "%s\\n" "$program"'
                    result = subprocess.run(["bash", "-e", "-c", script], cwd=tmp, capture_output=True,
                                            text=True, timeout=30, check=False)
                    if program:
                        self.assertEqual((result.returncode, result.stdout), (0, program + "\n"), result.stderr)
                    else:
                        self.assertNotEqual(result.returncode, 0)
                        self.assertIn("no Beam command", result.stderr)
        self.assertIn('beam-core-linux-amd64', workflow)
        self.assertIn('beam-core-linux-arm64', workflow)
        self.assertIn('beam-linux-amd64', workflow)
        self.assertIn('beam-linux-arm64', workflow)
        self.assertIn('if [ "$RELEASE_PROGRAM" = beam ]; then', workflow)
        self.assertIn('usr/lib/beam-tv/bin/beam-core', workflow)

    def test_upgrade_message_explains_persisted_menu_rows(self):
        hook = AUR / "beam-tv.install"
        result = subprocess.run(["bash", "-c", 'source "$1"; post_upgrade', "_", str(hook)],
                                capture_output=True, text=True, timeout=30, check=False)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("Keep jq installed until", result.stdout)
        self.assertIn("beam menu install as your normal user", result.stdout)
        self.assertIn("rolling back", result.stdout)
        self.assertIn("reinstall jq", result.stdout)

    def test_they_share_the_install_message(self):
        for p in PACKAGES:
            self.assertEqual((AUR / p / "beam-tv.install").read_text(), (AUR / "beam-tv.install").read_text(), p)


@unittest.skipUnless(sys.platform.startswith("linux") and shutil.which("install"), "GNU install and find")
class InstallFiles(unittest.TestCase):
    """install-files.sh, run from the top of the source as each package() runs it."""

    def test_it_lays_out_beam(self):
        with tempfile.TemporaryDirectory() as tmp:
            pkgdir = pathlib.Path(tmp) / "pkg"
            beam = pathlib.Path(tmp) / "beam"
            beam.write_text("#!/bin/sh\n")
            p = subprocess.run(["bash", str(AUR / "install-files.sh"), str(pkgdir), str(beam), "beam-tv-bin"],
                               cwd=ROOT, capture_output=True, text=True, check=False)
            self.assertEqual(p.returncode, 0, p.stderr)
            lib = pkgdir / "usr/lib/beam-tv/bin"
            self.assertTrue(os.access(lib / "beam", os.X_OK))
            self.assertFalse((lib / "beam").is_symlink())
            self.assertEqual((lib / "beam").read_bytes(), beam.read_bytes())
            self.assertFalse((lib.parent / "share/beam").exists())
            self.assertTrue((pkgdir / "usr/share/licenses/beam-tv-bin/LICENSE").is_file())
            for tool in ("beam", "beam-core", "cast", "dlna", "tv-screen"):
                path = pkgdir / "usr/bin" / tool
                self.assertTrue(path.is_symlink(), tool)
                self.assertEqual(os.readlink(path), f"/usr/lib/beam-tv/bin/{tool}")
                if tool != "beam":
                    self.assertEqual(os.readlink(lib / tool), "beam")
            for gone in ("lgtv", "samsungtv", "androidtv", "cectv", "atvadb"):   # their commands are beam tv's
                self.assertEqual([str(p) for p in pkgdir.rglob(f"{gone}*") if not p.name.startswith("lgtv-devmode")], [])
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
