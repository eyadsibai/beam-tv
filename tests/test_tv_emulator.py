"""scripts/tv-emulator's guards, which keep the emulator tests inside their own network.

These run in the ordinary suite and start no namespace: they check that a stale or
foreign pid file never sends a command into this machine's network, or stops a process
that isn't the emulator's, and that the state folder must be the user's own.
"""
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import time
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "scripts" / "tv-emulator"
# start and stop take a lock with flock (util-linux), which a Nix build sandbox lacks
needs_flock = unittest.skipUnless(shutil.which("flock"), "no flock here")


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

    @needs_flock
    def test_stop_leaves_a_process_that_isnt_a_device(self):
        (self.dir / "lg.pid").write_text(f"{self.sleeper.pid}\n")
        p = self.run_script("lg", "stop")
        self.assertIn("lg: not running", p.stdout)
        self.assertIsNone(self.sleeper.poll(), "stop killed an unrelated process")
        self.assertIn("lg: stopped", self.run_script("lg", "status").stdout)

    def other_namespace_sleeper(self):
        """A sleep in a network namespace of its own: what a device looks like from outside."""
        if not shutil.which("unshare"):
            self.skipTest("no unshare here")
        p = subprocess.Popen(["unshare", "--user", "--map-current-user", "--net", "sleep", "infinity"])
        self.addCleanup(p.wait)
        self.addCleanup(p.kill)
        here = os.readlink("/proc/self/ns/net")
        for _ in range(50):
            try:
                if os.readlink(f"/proc/{p.pid}/ns/net") != here:
                    return p
            except OSError:
                pass
            if p.poll() is not None:
                break
            time.sleep(0.05)
        self.skipTest("unprivileged user namespaces aren't allowed here")

    @staticmethod
    def identity(pid):
        stat = pathlib.Path(f"/proc/{pid}/stat").read_text()
        return stat.rsplit(") ", 1)[1].split()[19], os.readlink(f"/proc/{pid}/ns/net")

    @needs_flock
    def test_stop_checks_who_the_process_is_not_just_its_namespace(self):
        other = self.other_namespace_sleeper()
        start, net = self.identity(other.pid)
        # The same number in another namespace, but started at another time: a reused pid
        (self.dir / "lg.pid").write_text(f"{other.pid} {int(start) + 1} {net}\n")
        self.assertIn("lg: not running", self.run_script("lg", "stop").stdout)
        self.assertIsNone(other.poll(), "stop killed a process whose start time didn't match")
        # A namespace other than the one recorded
        (self.dir / "lg.pid").write_text(f"{other.pid} {start} net:[1]\n")
        self.assertIn("lg: not running", self.run_script("lg", "stop").stdout)
        self.assertIsNone(other.poll())
        # Who it was recorded as: that one is the device, and stop stops it
        (self.dir / "lg.pid").write_text(f"{other.pid} {start} {net}\n")
        self.assertIn("lg: running", self.run_script("lg", "status").stdout)
        self.assertIn("lg: stopped", self.run_script("lg", "stop").stdout)
        other.wait(timeout=10)

    @needs_flock
    def test_start_and_stop_wait_for_each_other(self):
        import fcntl
        with open(self.dir / "lock", "a") as held:
            fcntl.flock(held, fcntl.LOCK_EX)
            env = {**os.environ, "TV_EMULATOR_LOCK_WAIT": "1"}
            p = subprocess.run(["bash", str(SCRIPT), "lg", "stop"], capture_output=True, text=True, timeout=30,
                               env={**env, "BEAM_EMULATOR_DIR": str(self.dir)}, check=False)
            self.assertNotEqual(p.returncode, 0)
            self.assertIn("another tv-emulator start or stop is running", p.stderr)
            self.assertIn("lg: stopped", self.run_script("lg", "status").stdout)  # status doesn't wait
        self.assertIn("lg: not running", self.run_script("lg", "stop").stdout)

    def test_state_folder_must_not_be_a_link(self):
        link = self.tmp / "link"
        link.symlink_to(self.dir)
        p = self.run_script("dlna", "start", state=link)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("symbolic link", p.stderr)
        self.assertFalse((self.dir / "ns.pid").exists())

    @needs_flock
    def test_stop_refuses_a_device_it_doesnt_know(self):
        outside = self.tmp / "outside.pid"
        outside.write_text("1 1 net:[1]\n")
        p = self.run_script("stop", "../outside")
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("no device called ../outside", p.stderr)
        self.assertTrue(outside.exists(), "stop removed a file outside its state folder")
        self.assertNotEqual(self.run_script("stop", "dlna lg").returncode, 0)  # one name, not a list

    @needs_flock
    def test_all_start_stops_at_a_step_that_fails(self):
        # No gmediarender and no Nix: `all start` runs start under `||`, where bash ignores
        # set -e, so the failure has to stop it by itself, before any namespace is made
        bindir = self.tmp / "bin"
        bindir.mkdir()
        for tool in ("bash", "dirname", "readlink", "id", "mkdir", "chmod", "flock", "cat", "tr", "sed"):
            if (path := shutil.which(tool)):
                (bindir / tool).symlink_to(path)
        env = {"PATH": str(bindir), "BEAM_EMULATOR_DIR": str(self.dir), "HOME": str(self.tmp)}
        p = subprocess.run([shutil.which("bash"), str(SCRIPT), "all", "start"], capture_output=True, text=True,
                           timeout=30, env=env, check=False)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("dlna needs gmediarender", p.stderr)
        self.assertFalse((self.dir / "ns.pid").exists(), "went on to make a namespace")
        self.assertEqual(p.stderr.count("tv-emulator:"), 1, p.stderr)  # it said why, and went no further

    def test_usage_and_unknown_commands(self):
        self.assertIn("scripts/tv-emulator <dlna|lg|samsung|all>", self.run_script("--help").stdout)
        self.assertNotEqual(self.run_script("tivo", "start").returncode, 0)
        self.assertNotEqual(self.run_script("lg", "restart").returncode, 0)


class LinesTest(unittest.TestCase):
    """The emulator tests' line reader keeps its deadline, whatever the child does."""

    def setUp(self):
        sys.path.insert(0, str(ROOT / "tests" / "emulator"))
        import livingroom
        self.Lines = livingroom.Lines

    def child(self, script):
        p = subprocess.Popen([sys.executable, "-c", script], stdout=subprocess.PIPE, text=True)
        self.addCleanup(p.stdout.close)  # cleanups run last first: kill, wait, then close
        self.addCleanup(p.wait)
        self.addCleanup(p.kill)
        return p

    def test_a_quiet_child_doesnt_block_past_the_deadline(self):
        lines = self.Lines(self.child("import time; print('hello', flush=True); time.sleep(60)").stdout)
        start = time.monotonic()
        self.assertIsNone(lines.until(lambda line: line.startswith("never"), 1))
        self.assertLess(time.monotonic() - start, 5)
        self.assertEqual(lines.seen, ["hello\n"])

    def test_eof_ends_the_wait_at_once(self):
        lines = self.Lines(self.child("print('a'); print('b')").stdout)
        start = time.monotonic()
        self.assertIsNone(lines.until(lambda line: False, 30))
        self.assertLess(time.monotonic() - start, 10)
        self.assertEqual(lines.seen, ["a\n", "b\n"])
        self.assertIsNone(lines.until(lambda line: True, 1))  # still at its end

    def test_finds_the_line(self):
        lines = self.Lines(self.child("print('x'); print('position 3')").stdout)
        self.assertEqual(lines.until(lambda line: line.startswith("position"), 10), "position 3\n")


if __name__ == "__main__":
    unittest.main()
