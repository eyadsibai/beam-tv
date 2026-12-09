"""scripts/tv-emulator's guards, which keep the emulator tests inside their own network.

These run in the ordinary suite and start no namespace: they check that a stale or
foreign pid file never sends a command into this machine's network, or stops a process
that isn't the emulator's, and that the state folder must be the user's own.
"""
import os
import pathlib
import subprocess
import sys
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "scripts" / "tv-emulator"


@unittest.skipUnless(sys.platform.startswith("linux"), "tv-emulator is Linux only")
class TvEmulatorGuardTest(unittest.TestCase):
    def setUp(self):
        self.tmp = pathlib.Path(tempfile.mkdtemp(prefix="beam-tvemu-test-"))
        self.dir = self.tmp / "state"
        self.dir.mkdir(mode=0o700)
        # A process in this machine's own network, posing as the namespace's holder
        self.sleeper = subprocess.Popen(["sleep", "infinity"])
        self.addCleanup(self.sleeper.wait)
        self.addCleanup(self.sleeper.kill)

    def tearDown(self):
        subprocess.run(["rm", "-rf", str(self.tmp)], check=False)

    def run_script(self, *args, state=None):
        # through bash, not the #!/usr/bin/env line, which a Nix build sandbox has no env for
        env = {**os.environ, "BEAM_EMULATOR_DIR": str(state or self.dir), "GMEDIARENDER": "/bin/true"}
        return subprocess.run(["bash", str(SCRIPT), *args], capture_output=True, text=True, timeout=30,
                              env=env, check=False)

    def test_run_refuses_a_holder_in_our_own_network(self):
        (self.dir / "ns.pid").write_text(f"{self.sleeper.pid}\n")
        p = self.run_script("run", "true")
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("not running", p.stderr)

    def test_stop_leaves_a_process_that_isnt_a_device(self):
        (self.dir / "lg.pid").write_text(f"{self.sleeper.pid}\n")
        p = self.run_script("lg", "stop")
        self.assertIn("lg: not running", p.stdout)
        self.assertIsNone(self.sleeper.poll(), "stop killed an unrelated process")
        self.assertIn("lg: stopped", self.run_script("lg", "status").stdout)

    def test_state_folder_must_not_be_a_link(self):
        link = self.tmp / "link"
        link.symlink_to(self.dir)
        p = self.run_script("dlna", "start", state=link)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("symbolic link", p.stderr)
        self.assertFalse((self.dir / "ns.pid").exists())

    def test_usage_and_unknown_commands(self):
        self.assertIn("scripts/tv-emulator <dlna|lg|samsung|all>", self.run_script("--help").stdout)
        self.assertNotEqual(self.run_script("tivo", "start").returncode, 0)
        self.assertNotEqual(self.run_script("lg", "restart").returncode, 0)


if __name__ == "__main__":
    unittest.main()
