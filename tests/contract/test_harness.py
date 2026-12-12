"""The test harness's own promise: what a test run starts doesn't outlive it, even when the run
is killed outright (SIGKILL, a harness's timeout), so no `beam web` or simulator is left
listening (#145); and what it has already stopped is never killed later, whoever has its
number by then. harness.py's watchdog does it; this kills stand-in runs and checks.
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
from unittest import mock

os.environ["BEAM_NO_DISCOVERY"] = "1"   # nothing here looks for a device, and nothing may (CONTRIBUTING.md)
HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
import harness  # noqa: E402

# A stand-in test run. Each child it starts holds the write end of its own pipe, so the test
# reads EOF on that pipe once the child is gone. "group": a child in a process group of its
# own, handed to reap_on_exit. "home": one in a session of its own (as the cast service
# starts) with a scratch HOME, handed to reap_home_on_exit. "forgotten": one handed to
# reap_on_exit and then to forget. It prints the children's pids, then waits to be killed.
RUN = textwrap.dedent("""
    import os, subprocess, sys
    sys.path.insert(0, sys.argv[1])
    import harness
    home, kinds, fds = sys.argv[2], sys.argv[3::2], [int(fd) for fd in sys.argv[4::2]]
    sleeper = [sys.executable, "-c", "import time; time.sleep(120)"]
    harness.reap_home_on_exit(home)
    pids = []
    for kind, fd in zip(kinds, fds):
        env = {**os.environ, "HOME": home} if kind == "home" else None
        p = subprocess.Popen(sleeper, pass_fds=(fd,), start_new_session=True, env=env)
        if kind != "home":
            harness.reap_on_exit(p)
        if kind == "forgotten":
            harness.forget(p)
        os.close(fd)
        pids.append(p.pid)
    print(*pids, flush=True)
    import time; time.sleep(120)
""")


class Watchdog(unittest.TestCase):
    def run_and_kill(self, home, *kinds):
        """{kind: (the read end of its pipe, its pid)}, once the stand-in run is SIGKILLed."""
        pipes = [os.pipe() for _ in kinds]
        for r, _ in pipes:
            self.addCleanup(os.close, r)
        args = [a for kind, (_, w) in zip(kinds, pipes, strict=True) for a in (kind, str(w))]
        run = subprocess.Popen([sys.executable, "-B", "-c", RUN, HERE, home, *args],
                               pass_fds=[w for _, w in pipes], stdout=subprocess.PIPE, text=True)
        for _, w in pipes:
            os.close(w)
        pids = [int(p) for p in run.stdout.readline().split()]
        self.assertEqual(len(pids), len(kinds))
        os.kill(run.pid, signal.SIGKILL)
        run.wait()
        run.stdout.close()
        children = {kind: (r, pid) for kind, (r, _), pid in zip(kinds, pipes, pids, strict=True)}
        self.addCleanup(self.kill_survivors, children)
        return children

    def kill_survivors(self, children):
        """The stand-in's children still running, only: one meant to be left alone, or after a
        failed check. Each pid is one this test started, and its pipe shows it still runs."""
        for r, pid in children.values():
            if not self.gone(r, timeout=0):
                try:
                    os.kill(pid, signal.SIGKILL)
                except OSError:
                    pass

    @staticmethod
    def gone(r, timeout=20):
        """Whether the child holding this pipe's other end has ended (EOF), within timeout."""
        end = time.monotonic() + timeout
        while True:
            if select.select([r], [], [], 0.2 if timeout else 0)[0] and os.read(r, 1) == b"":
                return True
            if time.monotonic() >= end:
                return False

    @unittest.skipUnless(sys.platform.startswith("linux"), "the HOME sweep reads /proc")
    def test_a_killed_run_leaves_nothing_running(self):
        with tempfile.TemporaryDirectory(prefix="beam-watchdog-") as home:
            children = self.run_and_kill(home, "group", "home")
            for kind, (r, _) in children.items():
                self.assertTrue(self.gone(r), f"the killed run's {kind} child is still running")

    def test_a_forgotten_group_is_left_alone(self):
        with tempfile.TemporaryDirectory(prefix="beam-watchdog-") as home:
            children = self.run_and_kill(home, "forgotten", "group")
            # Once the registered group is gone, the watchdog has been through all it holds
            self.assertTrue(self.gone(children["group"][0]), "the registered group is still running")
            time.sleep(0.5)
            self.assertFalse(self.gone(children["forgotten"][0], timeout=0),
                             "the watchdog killed a group it was told to forget")

    def test_stop_group_forgets_the_group(self):
        told = []
        p = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(120)"], start_new_session=True)
        with mock.patch.object(harness, "_tell_watchdog", told.append):
            harness.reap_on_exit(p)
            harness.stop_group(p)
        self.assertIsNotNone(p.returncode)
        self.assertEqual(len(told), 2, told)
        self.assertTrue(told[0].startswith(f"g {p.pid} ") and len(told[0]) > len(f"g {p.pid} "), told)
        self.assertEqual(told[1], f"f {p.pid}")


if __name__ == "__main__":
    unittest.main()
