"""`.local/bin/lgtv` is a small sh wrapper: it runs the Go beam-core built next to its real
file, else the Python lgtv in ../share/beam through uv. BEAM_NO_CORE=1 forces Python, and so
does a settings layout from before Beam that the Python lgtv hasn't moved over yet. Checked
here with stand-ins for beam-core and uv, in a copy of the installed layout."""
import os
import pathlib
import shutil
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]


class LgtvWrapper(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = pathlib.Path(tmp.name)
        self.bin = self.root / "lib" / "bin"
        self.bin.mkdir(parents=True)
        (self.root / "lib" / "share" / "beam").mkdir(parents=True)
        shutil.copy(ROOT / ".local" / "bin" / "lgtv", self.bin / "lgtv")
        # uv, as the Python lgtv's runner: says what it was asked to run
        tools = self.root / "tools"
        tools.mkdir()
        uv = tools / "uv"
        uv.write_text('#!/bin/sh\nshift 3\necho uv "${1##*/lib/}" "$(cd "${1%/*}" && pwd -P)"\n')
        uv.chmod(0o755)
        # someone's ~/.local/bin, holding a link to the real file
        self.home = self.root / "home"
        self.home_bin = self.home / ".local" / "bin"
        self.home_bin.mkdir(parents=True)
        os.symlink(os.path.relpath(self.bin / "lgtv", self.home_bin), self.home_bin / "lgtv")
        self.env = {"PATH": f"{tools}:{os.environ['PATH']}", "HOME": str(self.home)}
        self.share = str((self.root / "lib" / "share" / "beam").resolve())

    def add_core(self):
        core = self.bin / "beam-core"
        core.write_text('#!/bin/sh\necho core "$@"\n')
        core.chmod(0o755)

    def run_lgtv(self, path, *args, **env):
        p = subprocess.run([str(path), *args], capture_output=True, text=True, env={**self.env, **env},
                           timeout=30, check=False)
        self.assertEqual(p.stderr, "")
        return p.stdout

    def python(self):
        return f"uv bin/../share/beam/lgtv.py {self.share}\n"

    def test_python_without_beam_core(self):
        self.assertEqual(self.run_lgtv(self.home_bin / "lgtv", "vol"), self.python())

    def test_beam_core_when_built(self):
        self.add_core()
        self.assertEqual(self.run_lgtv(self.home_bin / "lgtv", "vol", "a b"), "core lgtv vol a b\n")
        self.assertEqual(self.run_lgtv(self.bin / "lgtv", "--help"), "core lgtv --help\n")

    def test_beam_no_core_picks_python(self):
        self.add_core()
        self.assertEqual(self.run_lgtv(self.home_bin / "lgtv", "vol", BEAM_NO_CORE="1"), self.python())

    def test_an_old_layout_is_moved_over_by_the_python_one_first(self):
        self.add_core()
        old = self.home / ".config" / "lgtv"
        old.mkdir(parents=True)
        self.assertEqual(self.run_lgtv(self.home_bin / "lgtv", "vol"), self.python())
        # once moved (tvcommon.migrate leaves this marker), beam-core again
        marker = self.home / ".local" / "state" / "beam" / "migrated"
        marker.parent.mkdir(parents=True)
        marker.write_text("")
        self.assertEqual(self.run_lgtv(self.home_bin / "lgtv", "vol"), "core lgtv vol\n")
        # and XDG_CONFIG_HOME is where the old folders are looked for
        marker.unlink()
        xdg = self.root / "xdg"
        xdg.mkdir()
        self.assertEqual(self.run_lgtv(self.home_bin / "lgtv", "vol", XDG_CONFIG_HOME=str(xdg)), "core lgtv vol\n")

    def test_run_from_its_own_folder(self):
        self.add_core()
        p = subprocess.run(["sh", "lgtv", "x"], capture_output=True, text=True, env=self.env, cwd=self.bin,
                           timeout=30, check=False)
        self.assertEqual((p.stdout, p.stderr), ("core lgtv x\n", ""))


if __name__ == "__main__":
    unittest.main()
