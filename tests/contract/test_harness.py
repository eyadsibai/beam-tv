"""The test harness's own promise: what a test run starts doesn't outlive it, even when the run
is killed outright (SIGKILL, a harness's timeout), so no `beam web` or simulator is left
listening (#145). harness.py's watchdog does it; this kills a stand-in run and checks.
"""
import os
import select
import signal
import subprocess
import sys
import tempfile
import textwrap
import time
import unittest

os.environ["BEAM_NO_DISCOVERY"] = "1"   # nothing here looks for a device, and nothing may (CONTRIBUTING.md)
HERE = os.path.dirname(os.path.abspath(__file__))

# A stand-in test run: one child in a process group of its own, handed to reap_on_exit, and
# another in a session of its own (as the cast service starts) with a scratch HOME, handed
# to reap_home_on_exit. Both hold the write end of a pipe: when both are gone, it reads EOF.
RUN = textwrap.dedent("""
    import os, subprocess, sys
    sys.path.insert(0, sys.argv[1])
    import harness
    fd, home = int(sys.argv[2]), sys.argv[3]
    sleeper = [sys.executable, "-c", "import time; time.sleep(120)"]
    group = subprocess.Popen(sleeper, pass_fds=(fd,), start_new_session=True)
    harness.reap_on_exit(group)
    harness.reap_home_on_exit(home)
    loner = subprocess.Popen(sleeper, pass_fds=(fd,), start_new_session=True, env={**os.environ, "HOME": home})
    os.close(fd)
    print(group.pid, loner.pid, flush=True)
    import time; time.sleep(120)
""")


class Watchdog(unittest.TestCase):
    def run_and_kill(self, home):
        r, w = os.pipe()
        self.addCleanup(os.close, r)
        run = subprocess.Popen([sys.executable, "-B", "-c", RUN, HERE, str(w), home], pass_fds=(w,),
                               stdout=subprocess.PIPE, text=True)
        os.close(w)
        pids = [int(p) for p in run.stdout.readline().split()]
        self.assertEqual(len(pids), 2)
        os.kill(run.pid, signal.SIGKILL)
        run.wait()
        run.stdout.close()
        return r, pids

    def wait_eof(self, r, timeout=20):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            if select.select([r], [], [], 0.2)[0] and os.read(r, 1) == b"":
                return True
        return False

    @unittest.skipUnless(sys.platform.startswith("linux"), "the HOME sweep reads /proc")
    def test_a_killed_run_leaves_nothing_running(self):
        with tempfile.TemporaryDirectory(prefix="beam-watchdog-") as home:
            r, pids = self.run_and_kill(home)
            try:
                self.assertTrue(self.wait_eof(r), "a child of the killed run is still running")
            finally:
                for pid in pids:
                    try:
                        os.kill(pid, signal.SIGKILL)
                    except OSError:
                        pass


if __name__ == "__main__":
    unittest.main()
