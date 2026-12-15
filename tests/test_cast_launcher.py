"""cast runs the Go caster: .local/bin/cast hands its arguments to the beam-core beside it, which
must be new enough (BEAM_CORE_API 15). BEAM_CAST_IMPL=python runs the Python one instead, until
it's gone. The beam-core here is a stand-in that says what it was run with; nothing casts."""
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
CAST = ROOT / ".local" / "bin" / "cast"
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN


class CastLauncherTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        # Reached through a link, as macOS's /var/folders is (/private/var/folders)
        (pathlib.Path(tmp.name) / "real").mkdir()
        (pathlib.Path(tmp.name) / "linked").symlink_to("real")
        self.root = pathlib.Path(tmp.name) / "linked"
        self.install = self.root / "install" / "bin"
        self.install.mkdir(parents=True)
        (self.root / "install" / "share").mkdir()
        (self.root / "install" / "share" / "beam").symlink_to(ROOT / ".local" / "share" / "beam")
        self.cast = self.install / "cast"
        shutil.copy2(CAST, self.cast)
        self.cast.write_bytes(f"#!{sys.executable}\n".encode() + self.cast.read_bytes().partition(b"\n")[2])
        self.ran = self.root / "ran"
        (self.root / "run").mkdir(mode=0o700)
        self.env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "HOME": str(self.root),
                    "XDG_RUNTIME_DIR": str(self.root / "run"), "XDG_STATE_HOME": str(self.root / "state"),
                    "XDG_CONFIG_HOME": str(self.root / "config"), "BEAM_NO_DISCOVERY": "1"}

    def core(self, api="15"):
        core = self.install / "beam-core"
        core.write_text(f'#!/bin/sh\nif [ "$*" = --api ]; then echo {api}; exit; fi\n'
                        f'printf "%s\\n" "$0" "$@" > "{self.ran}"\nexit 3\n')
        core.chmod(0o755)

    def run_cast(self, *args, path=None, **env):
        return subprocess.run([str(path or self.cast), *args], capture_output=True, text=True, timeout=30,
                              env={**self.env, **env}, check=False)

    def test_it_runs_beam_core(self):
        self.core()
        p = self.run_cast("play", "a film.mkv")
        self.assertEqual((p.returncode, p.stdout, p.stderr), (3, "", ""))
        # The one beside the file itself, wherever the links to it are: as it is, with no link in its path
        self.assertEqual(self.ran.read_text().splitlines(),
                         [os.path.realpath(self.install / "beam-core"), "cast", "play", "a film.mkv"])

    def test_the_one_beside_it_through_a_link(self):
        self.core()
        link = self.root / "cast"
        link.symlink_to(self.cast)
        p = self.run_cast("status", path=link)
        self.assertEqual(p.returncode, 3, p.stderr)
        self.assertEqual(self.ran.read_text().splitlines()[1:], ["cast", "status"])

    def test_without_beam_core(self):
        p = self.run_cast("status")
        self.assertEqual((p.returncode, p.stdout), (1, ""))
        self.assertEqual(p.stderr, f"cast: it's in beam-core, which isn't installed beside {os.path.realpath(self.cast)}; "
                                   "install Go and run ./install.sh in the checkout, or install Beam's package\n")

    def test_an_older_beam_core(self):
        self.core(api="14")   # mpris, from before the caster
        p = self.run_cast("status")
        self.assertEqual((p.returncode, p.stdout), (1, ""))
        self.assertEqual(p.stderr, "cast: it's in beam-core, and this one is too old for it; rebuild beam-core: "
                                   "./install.sh in the checkout (it needs Go), or update Beam's package\n")
        self.assertFalse(self.ran.exists())

    def test_the_python_one_on_request(self):
        self.core()
        p = self.run_cast("--help", BEAM_CAST_IMPL="python")
        self.assertEqual((p.returncode, p.stderr), (0, ""))
        self.assertIn("cast play <file|dir|url>", p.stdout)
        self.assertFalse(self.ran.exists())


if __name__ == "__main__":
    unittest.main()
