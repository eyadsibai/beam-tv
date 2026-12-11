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
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parents[1]
BASH = shutil.which("bash")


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
        self.env = {"PATH": os.environ["PATH"], "BEAM_PYTHON": sys.executable, "BEAM_NO_DISCOVERY": "1"}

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


class BuildCore(unittest.TestCase):
    """install.sh's build_core, alone: its lines are read out of install.sh and run in bash
    with a stand-in `go` and a scratch checkout. install.sh itself isn't run."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = pathlib.Path(tmp.name)
        self.src = self.root / "src"
        (self.src / "core").mkdir(parents=True)
        (self.src / ".local" / "bin").mkdir(parents=True)
        self.core = self.src / ".local" / "bin" / "beam-core"
        self.stubs = self.root / "stubs"
        self.stubs.mkdir()
        # the commands build_core and all_files use, and no go (Nix has no /usr/bin)
        self.tools = self.root / "tools"
        self.tools.mkdir()
        for tool in ("rm", "mv", "find", "sort", "git", "grep"):
            if shutil.which(tool):
                os.symlink(shutil.which(tool), self.tools / tool)
        text = (ROOT / "install.sh").read_text()
        start = text.index('CORE="$src/.local/bin/beam-core"\n')
        self.func = text[start:text.index("\n}\n", start) + 3]

    def go(self, script):
        go = self.stubs / "go"
        go.write_text("#!/bin/sh\n" + script)
        go.chmod(0o755)

    def build(self):
        env = {"PATH": f"{self.stubs}{os.pathsep}{self.tools}", "src": str(self.src)}
        return subprocess.run([BASH, "-c", self.func + "build_core"], capture_output=True, text=True, env=env,
                              timeout=30, check=False)

    def test_a_build_replaces_the_old_one(self):
        self.core.write_text("old")
        self.go('[ "$1" = build ] && [ "$3" = -o ] && echo new > "$4"\n')
        p = self.build()
        self.assertEqual((p.returncode, p.stdout, p.stderr), (0, "built beam-core\n", ""))
        self.assertEqual(self.core.read_text(), "new\n")
        self.assertFalse(self.core.with_name("beam-core.new").exists())

    def test_a_failed_build_removes_the_old_one_so_dlna_runs_python(self):
        self.core.write_text("old")
        self.go('echo half > "$4"; exit 1\n')
        p = self.build()
        self.assertEqual((p.returncode, p.stdout), (0, ""))
        self.assertEqual(p.stderr, "couldn't build beam-core; dlna runs its Python version, and beam all of its bash\n")
        self.assertFalse(self.core.exists())
        self.assertFalse(self.core.with_name("beam-core.new").exists())

    def without_go(self, help_text):
        """build_core with no Go, and a beam-core from an earlier install whose --help says help_text."""
        self.core.write_text(f"#!/bin/sh\nprintf '%s\\n' '{help_text}'\n")
        self.core.chmod(0o755)
        return subprocess.run([BASH, "-c", self.func + "build_core"], capture_output=True, text=True, timeout=30,
                              env={"PATH": str(self.tools), "src": str(self.src)}, check=False)

    def test_without_go_the_old_one_stays_and_it_says_so(self):
        p = self.without_go("Tools: beam, dlna, tvcommon")
        self.assertEqual(p.returncode, 0)
        self.assertIn("Go isn't installed, so beam-core wasn't rebuilt", p.stderr)
        self.assertTrue(self.core.exists())

    def test_without_go_one_from_before_the_go_beam_goes(self):
        # beam would run it for status, vol, ..., and it hasn't got them
        p = self.without_go("Tools: dlna, lgtv, tvcommon")
        self.assertEqual(p.returncode, 0)
        self.assertIn("Go isn't installed, so the old beam-core was removed", p.stderr)
        self.assertFalse(self.core.exists())

    def test_beam_no_core_skips_the_build_and_says_an_old_one_stays(self):
        self.go('echo should not run >&2; exit 1\n')
        env = {"PATH": f"{self.stubs}{os.pathsep}{self.tools}", "src": str(self.src), "BEAM_NO_CORE": "1"}
        run = lambda: subprocess.run([BASH, "-c", self.func + "build_core"], capture_output=True,  # noqa: E731
                                     text=True, env=env, timeout=30, check=False)
        self.assertEqual((run().stdout, run().stderr), ("", ""))   # nothing built before: nothing to say
        self.core.write_text("old")
        p = run()
        self.assertEqual((p.returncode, p.stdout), (0, ""))
        self.assertIn("BEAM_NO_CORE is set, so beam-core wasn't rebuilt", p.stderr)
        self.assertEqual(self.core.read_text(), "old")

    def test_a_copy_without_git_doesnt_link_beam_core(self):
        # install.sh links what all_files lists; in a copy without .git that's what find sees
        (self.src / ".local" / "bin" / "dlna").write_text("")
        (self.src / ".config").mkdir()
        self.core.write_text("built")
        self.core.with_name("beam-core.new").write_text("half built")
        text = (ROOT / "install.sh").read_text()
        start = text.index("all_files() {\n")
        func = text[start:text.index("\n}\n", start) + 3]
        p = subprocess.run([BASH, "-c", func + "all_files"], capture_output=True, text=True, timeout=30,
                           env={"PATH": str(self.tools), "src": str(self.src)}, check=False)
        self.assertEqual((p.stdout, p.stderr), (".local/bin/dlna\n", ""))
