"""`.local/bin/dlna` is a small sh wrapper: it runs the Go beam-core built next to its
real file, else the Python dlna in ../share/beam, and BEAM_NO_CORE=1 forces Python.
Checked here with stand-ins for both, in a copy of the installed layout."""
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]


class DlnaWrapper(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = pathlib.Path(tmp.name)
        self.bin = self.root / "lib" / "bin"
        share = self.root / "lib" / "share" / "beam"
        self.bin.mkdir(parents=True)
        share.mkdir(parents=True)
        shutil.copy(ROOT / ".local" / "bin" / "dlna", self.bin / "dlna")
        (share / "dlna.py").write_text("import sys\nprint('python', *sys.argv[1:])\n")
        # someone's ~/.local/bin, holding a link to the real file
        self.home_bin = self.root / "home" / ".local" / "bin"
        self.home_bin.mkdir(parents=True)
        os.symlink(os.path.relpath(self.bin / "dlna", self.home_bin), self.home_bin / "dlna")
        self.env = {"PATH": os.environ["PATH"], "BEAM_PYTHON": sys.executable}

    def add_core(self):
        core = self.bin / "beam-core"
        core.write_text('#!/bin/sh\necho core "$@"\n')
        core.chmod(0o755)

    def run_dlna(self, path, *args, **env):
        p = subprocess.run([str(path), *args], capture_output=True, text=True, env={**self.env, **env},
                           timeout=30, check=False)
        self.assertEqual(p.stderr, "")
        return p.stdout

    def test_python_without_beam_core(self):
        self.assertEqual(self.run_dlna(self.home_bin / "dlna", "state", "a b"), "python state a b\n")

    def test_beam_core_when_built(self):
        self.add_core()
        self.assertEqual(self.run_dlna(self.home_bin / "dlna", "state", "a b"), "core dlna state a b\n")
        self.assertEqual(self.run_dlna(self.bin / "dlna", "--help"), "core dlna --help\n")

    def test_beam_no_core_picks_python(self):
        self.add_core()
        self.assertEqual(self.run_dlna(self.home_bin / "dlna", "state", BEAM_NO_CORE="1"), "python state\n")

    def test_run_from_its_own_folder(self):
        self.add_core()
        p = subprocess.run(["sh", "dlna", "x"], capture_output=True, text=True, env=self.env, cwd=self.bin,
                           timeout=30, check=False)
        self.assertEqual((p.stdout, p.stderr), ("core dlna x\n", ""))
