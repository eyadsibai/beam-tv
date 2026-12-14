"""`.local/bin/dlna` is a small sh wrapper: it runs the Go beam-core built next to its
real file, and says so when there's none. Checked here with a stand-in, in a copy of the
installed layout."""
import os
import pathlib
import shutil
import subprocess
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
        self.bin.mkdir(parents=True)
        shutil.copy(ROOT / ".local" / "bin" / "dlna", self.bin / "dlna")
        # someone's ~/.local/bin, holding a link to the real file
        self.home_bin = self.root / "home" / ".local" / "bin"
        self.home_bin.mkdir(parents=True)
        os.symlink(os.path.relpath(self.bin / "dlna", self.home_bin), self.home_bin / "dlna")
        self.env = {"PATH": os.environ["PATH"], "BEAM_NO_DISCOVERY": "1"}

    def add_core(self):
        core = self.bin / "beam-core"
        core.write_text('#!/bin/sh\necho core "$@"\n')
        core.chmod(0o755)

    def run_dlna(self, path, *args, **env):
        p = subprocess.run([str(path), *args], capture_output=True, text=True, env={**self.env, **env},
                           timeout=30, check=False)
        self.assertEqual(p.stderr, "")
        return p.stdout

    def test_without_beam_core_it_says_so(self):
        said = self.root / "said"
        p = subprocess.run([str(self.home_bin / "dlna"), "state", "a b"], capture_output=True, text=True, timeout=30,
                           env={**self.env, "BEAM_ERRFILE": str(said)}, check=False)
        self.assertEqual((p.returncode, p.stdout), (1, ""))
        self.assertIn("dlna: it's in beam-core, which isn't installed beside ", p.stderr)
        self.assertEqual("dlna: " + said.read_text(), p.stderr)   # for the bash beam's log line
        self.assertEqual(said.stat().st_mode & 0o777, 0o600)

    def test_beam_core_when_built(self):
        self.add_core()
        self.assertEqual(self.run_dlna(self.home_bin / "dlna", "state", "a b"), "core dlna state a b\n")
        self.assertEqual(self.run_dlna(self.bin / "dlna", "--help"), "core dlna --help\n")

    def test_beam_no_core_runs_it_all_the_same(self):
        self.add_core()
        self.assertEqual(self.run_dlna(self.home_bin / "dlna", "state", BEAM_NO_CORE="1"), "core dlna state\n")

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

    def test_a_failed_build_keeps_the_old_one_and_stops(self):
        # The beam-core from before still works (beam uses one from another Beam, with a
        # warning): a failed update never leaves Beam without one
        self.core.write_text("old")
        self.core.chmod(0o755)
        self.go('echo half > "$4"; exit 1\n')
        p = self.build()
        self.assertEqual((p.returncode, p.stdout), (1, ""))
        self.assertEqual(p.stderr, "install.sh: couldn't build beam-core (go's errors are above), so this update "
                                   "wasn't applied: the beam-core and the install from before stay; Beam needs "
                                   "Go 1.24 or newer\n")
        self.assertEqual(self.core.read_text(), "old")
        self.assertFalse(self.core.with_name("beam-core.new").exists())

    def test_a_failed_first_build_installs_nothing(self):
        self.go('echo half > "$4"; exit 1\n')
        p = self.build()
        self.assertEqual((p.returncode, p.stdout), (1, ""))
        self.assertEqual(p.stderr, "install.sh: couldn't build beam-core (go's errors are above), so nothing was "
                                   "installed; Beam needs Go 1.24 or newer\n")
        self.assertFalse(self.core.exists())
        self.assertFalse(self.core.with_name("beam-core.new").exists())

    def test_without_go_it_stops_and_says_to_install_go(self):
        self.core.write_text("#!/bin/sh\nprintf 'Tools: beam, dlna, tv, tvcommon\\n'\n")
        self.core.chmod(0o755)
        p = subprocess.run([BASH, "-c", self.func + "build_core; echo went on"], capture_output=True, text=True,
                           timeout=30, env={"PATH": str(self.tools), "src": str(self.src)}, check=False)
        self.assertEqual((p.returncode, p.stdout), (1, ""))
        self.assertIn("Beam needs Go 1.24 or newer to build beam-core", p.stderr)
        self.assertIn("Install Go (https://go.dev/dl/, or your distribution's golang package), then run "
                      "./install.sh again. Nothing was installed.", p.stderr)
        self.assertTrue(self.core.exists())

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
