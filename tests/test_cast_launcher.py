"""`.local/bin/cast` is a small sh script, as `dlna` is: the caster is beam-core's, so it runs the
beam-core beside its real file, which must be new enough (BEAM_CORE_API 15), and says so when
there's none. The beam-core here is a stand-in that says what it was run with; nothing casts."""
import os
import pathlib
import shutil
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
CAST = ROOT / ".local" / "bin" / "cast"
API = "15"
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
        self.cast = self.install / "cast"
        shutil.copy2(CAST, self.cast)
        self.ran = self.root / "ran"
        # someone's ~/.local/bin, holding a link to the real file
        self.home_bin = self.root / "home" / ".local" / "bin"
        self.home_bin.mkdir(parents=True)
        os.symlink(os.path.relpath(self.cast, self.home_bin), self.home_bin / "cast")
        # The tools a shell script needs, and no Python
        self.tools = self.root / "tools"
        self.tools.mkdir()
        for tool in ("sh", "readlink", "printf", "cat"):
            if found := shutil.which(tool):
                (self.tools / tool).symlink_to(found)
        self.env = {"PATH": str(self.tools), "HOME": str(self.root), "BEAM_NO_DISCOVERY": "1"}

    def core(self, api=API):
        core = self.install / "beam-core"
        core.write_text(f'#!/bin/sh\nif [ "$*" = --api ]; then echo {api}; exit; fi\n'
                        f'printf "%s\\n" "$0" "$@" > "{self.ran}"\nexit 3\n')
        core.chmod(0o755)

    def run_cast(self, *args, path=None, **env):
        return subprocess.run([str(path or self.cast), *args], capture_output=True, text=True, timeout=30,
                              env={**self.env, **env}, check=False)

    def test_it_is_sh(self):
        self.assertEqual(CAST.read_bytes().partition(b"\n")[0], b"#!/bin/sh")

    def test_it_runs_beam_core(self):
        self.core()
        p = self.run_cast("play", "a film.mkv")
        self.assertEqual((p.returncode, p.stdout, p.stderr), (3, "", ""))
        # The one beside the file itself, wherever the links to it are: as it is, with no link in its path
        self.assertEqual(self.ran.read_text().splitlines(),
                         [os.path.realpath(self.install / "beam-core"), "cast", "play", "a film.mkv"])

    def test_the_one_beside_it_through_a_link(self):
        self.core()
        p = self.run_cast("status", path=self.home_bin / "cast")
        self.assertEqual((p.returncode, p.stderr), (3, ""))
        self.assertEqual(self.ran.read_text().splitlines(), [os.path.realpath(self.install / "beam-core"), "cast", "status"])

    def test_run_from_its_own_folder(self):
        self.core()
        p = subprocess.run([str(self.tools / "sh"), "cast", "x"], capture_output=True, text=True, env=self.env,
                           cwd=self.install, timeout=30, check=False)
        self.assertEqual((p.returncode, p.stderr), (3, ""))
        self.assertEqual(self.ran.read_text().splitlines()[1:], ["cast", "x"])

    def test_no_python_one(self):
        self.core()
        p = self.run_cast("--help", BEAM_CAST_IMPL="python")
        self.assertEqual((p.returncode, p.stderr), (3, ""))
        self.assertEqual(self.ran.read_text().splitlines()[1:], ["cast", "--help"])

    def test_without_beam_core(self):
        said = self.root / "said"
        p = self.run_cast("status", path=self.home_bin / "cast", BEAM_ERRFILE=str(said))
        self.assertEqual((p.returncode, p.stdout), (1, ""))
        self.assertEqual(p.stderr, f"cast: it's in beam-core, which isn't installed beside {os.path.realpath(self.cast)}; "
                                   "install Go and run ./install.sh in the checkout, or install Beam's package\n")
        self.assertEqual("cast: " + said.read_text(), p.stderr)   # for the bash beam's log line
        self.assertEqual(said.stat().st_mode & 0o777, 0o600)

    def test_an_older_beam_core(self):
        for api in (str(int(API) - 1), "", "x"):
            with self.subTest(api=api):
                self.core(api=api)
                p = self.run_cast("status")
                self.assertEqual((p.returncode, p.stdout), (1, ""))
                self.assertEqual(p.stderr, "cast: it's in beam-core, and this one is too old for it; rebuild beam-core: "
                                           "./install.sh in the checkout (it needs Go), or update Beam's package\n")
                self.assertFalse(self.ran.exists())

    def test_a_newer_beam_core(self):
        self.core(api=str(int(API) + 1))
        self.assertEqual(self.run_cast("status").returncode, 3)

    def test_the_bash_beam_agrees(self):
        beam = (ROOT / ".local" / "bin" / "beam").read_text()
        self.assertIn(f"\nBEAM_CORE_API={API}\n", beam)


if __name__ == "__main__":
    unittest.main()
