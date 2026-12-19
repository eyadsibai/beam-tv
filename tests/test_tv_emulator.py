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
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "scripts" / "tv-emulator"
# start and stop take a lock with flock (util-linux), which a Nix build sandbox lacks
needs_flock = unittest.skipUnless(shutil.which("flock"), "no flock here")


class TvEmulatorCollectionTest(unittest.TestCase):
    def test_emulator_suites_can_be_collected_without_a_network(self):
        # Discover the same modules CI loads, without running the device tests.
        collect = """
import sys
import unittest

sys.path.insert(0, 'tests/emulator')
loader = unittest.TestLoader()
for module in ('test_dlna_renderer', 'test_lg_sim', 'test_samsung_sim', 'test_roku_sim'):
    suite = loader.loadTestsFromName(module)
    assert not loader.errors, '\\n'.join(loader.errors)
    assert suite.countTestCases() > 0, module
"""
        p = subprocess.run(
            [sys.executable, "-B", "-c", collect],
            cwd=ROOT, capture_output=True, text=True, timeout=30, check=False,
        )
        self.assertEqual(p.returncode, 0, p.stderr)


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

    def records_of_the_sleeper(self):
        """A whole record (pid, start time, namespace), which only the own-network guard turns
        down, and a pid alone, which is malformed."""
        start, net = self.identity(self.sleeper.pid)
        return f"{self.sleeper.pid} {start} {net}\n", f"{self.sleeper.pid}\n"

    def test_run_refuses_a_holder_in_our_own_network(self):
        for record in self.records_of_the_sleeper():
            with self.subTest(record=record):
                (self.dir / "ns.pid").write_text(record)
                p = self.run_script("run", "true")
                self.assertNotEqual(p.returncode, 0)
                self.assertIn("not running", p.stderr)

    @needs_flock
    def test_stop_leaves_a_process_that_isnt_a_device(self):
        for record in self.records_of_the_sleeper():
            with self.subTest(record=record):
                (self.dir / "lg.pid").write_text(record)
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
        env = {"PATH": str(bindir), "BEAM_EMULATOR_DIR": str(self.dir), "HOME": str(self.tmp), "BEAM_NO_DISCOVERY": "1"}
        p = subprocess.run([shutil.which("bash"), str(SCRIPT), "all", "start"], capture_output=True, text=True,
                           timeout=30, env=env, check=False)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("dlna needs gmediarender", p.stderr)
        self.assertFalse((self.dir / "ns.pid").exists(), "went on to make a namespace")
        self.assertEqual(p.stderr.count("tv-emulator:"), 1, p.stderr)  # it said why, and went no further

    def test_usage_and_unknown_commands(self):
        self.assertIn("scripts/tv-emulator <dlna|lg|samsung|roku|all>", self.run_script("--help").stdout)
        self.assertNotEqual(self.run_script("tivo", "start").returncode, 0)
        self.assertNotEqual(self.run_script("lg", "restart").returncode, 0)


@unittest.skipUnless(sys.platform.startswith("linux"), "tv-emulator is Linux only")
class TvEmulatorStepsTest(unittest.TestCase):
    """start's failure paths, with the steps that would make a namespace or a device
    replaced by stubs: the script is sourced and its functions called one by one."""

    def setUp(self):
        self.tmp = pathlib.Path(tempfile.mkdtemp(prefix="beam-tvemu-steps-"))
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.dir = self.tmp / "state"
        self.bin = self.tmp / "bin"
        self.bin.mkdir()

    def fake(self, name, body):
        path = self.bin / name
        path.write_text("#!/bin/sh\n" + body)
        path.chmod(0o755)

    def bash(self, script, timeout=30):
        env = {**os.environ, "BEAM_EMULATOR_DIR": str(self.dir), "PATH": f"{self.bin}{os.pathsep}{os.environ['PATH']}"}
        return subprocess.run(["bash", "-c", f'source "$0" >/dev/null\n{script}', str(SCRIPT)], capture_output=True,
                              text=True, timeout=timeout, env=env, check=False)

    def test_all_start_stops_what_it_started_when_a_later_device_fails(self):
        stubs = """
            dev_alive() { [[ -e $DIR/alive.$1 ]]; }
            start() { case $1 in dlna) touch "$DIR/alive.dlna" ;; lg) die "couldn't build lg-sim" ;; esac; }
            stop() { rm -f "$DIR/alive.$1"; echo "stop $1" >> "$DIR/calls"; }
            ns_pid() { echo 1; }
            ns_stop() { echo ns_stop >> "$DIR/calls"; }
            own_dir
        """
        p = self.bash(stubs + 'start_all || echo "rc=$?"')
        self.assertIn("rc=1", p.stdout, p.stderr)
        self.assertIn("couldn't build lg-sim", p.stderr)
        self.assertIn("stopped what this start began: dlna", p.stderr)
        self.assertEqual((self.dir / "calls").read_text().split("\n")[:2], ["stop dlna", "ns_stop"])
        # A device that was already running is left alone, and so is its namespace
        (self.dir / "calls").unlink()
        (self.dir / "alive.dlna").touch()
        p = self.bash(stubs + 'start_all || echo "rc=$?"')
        self.assertIn("rc=1", p.stdout, p.stderr)
        self.assertIn("dlna: already running", p.stdout)
        self.assertFalse((self.dir / "calls").exists(), "stopped a device this start didn't begin")

    def test_native_simulator_start_builds_before_entering_the_namespace(self):
        # A fake Go compiler writes a native-program stand-in. nsenter records
        # the command but never enters a network or runs a simulator.
        self.fake("go", """
            printf '%s\n' "$PWD" "$@" > "$BEAM_EMULATOR_DIR/build"
            while [ "$#" -gt 0 ]; do
                if [ "$1" = -o ]; then
                    shift
                    printf '#!/bin/sh\nexit 0\n' > "$1"
                    chmod 755 "$1"
                    exit 0
                fi
                shift
            done
            exit 1
        """)
        self.fake("uv", "exit 91")
        self.fake("nsenter", """
            printf '%s\n' "$@" > "$BEAM_EMULATOR_DIR/entered"
            exec sleep 60
        """)
        for kind, host, port, wol in (
                ("lg", "192.0.2.20", "3001", True),
                ("samsung", "192.0.2.30", "8002", True),
                ("roku", "192.0.2.40", "8060", False)):
            with self.subTest(kind=kind):
                p = self.bash(f"""
                    own_dir
                    rm -f "$DIR/entered"
                    kind={kind}
                    dev_alive() {{ return 1; }}
                    ns_start() {{
                        [[ -x "$DIR/$kind-sim" ]] || die "simulator wasn't built before namespace setup"
                    }}
                    ns_pid() {{ echo 1; }}
                    net_of() {{ echo "net:[1]"; }}
                    record() {{ echo "$2" > "$1"; }}
                    wait_port() {{
                        for _ in $(seq 50); do
                            [[ -s "$DIR/entered" ]] && break
                            sleep 0.05
                        done
                        printf '%s\n' "$@" > "$DIR/readiness"
                    }}
                    cleanup() {{
                        if [[ -f "$DIR/$kind.pid" ]]; then
                            pid=$(cat "$DIR/$kind.pid")
                            kill "$pid" 2>/dev/null || true
                            wait "$pid" 2>/dev/null || true
                        fi
                    }}
                    trap cleanup EXIT
                    start "$kind"
                """)
                self.assertEqual(p.returncode, 0, p.stderr)
                build = (self.dir / "build").read_text().splitlines()
                self.assertEqual(build[0], str(ROOT / "core"))
                self.assertEqual(build[1], "build")
                self.assertIn(f"./cmd/{kind}-sim", build)
                self.assertNotEqual(build[build.index("-o") + 1], str(self.dir / f"{kind}-sim"))
                command = (self.dir / "entered").read_text().splitlines()
                argv = [str(self.dir / f"{kind}-sim"), "--host", host, "--join", "192.0.2.1"]
                if wol:
                    argv.append("--wol")
                self.assertEqual(command[command.index("--") + 1:], argv)
                self.assertEqual((self.dir / "readiness").read_text().splitlines(), [host, port, kind])
                self.assertFalse(list(self.dir.glob(f".{kind}-sim.*")), "temporary build directory was left behind")

    def test_native_simulator_failed_build_preserves_installed_copy(self):
        self.dir.mkdir(mode=0o700)
        previous = self.dir / "samsung-sim"
        previous.write_text("old binary")
        previous.chmod(0o700)
        self.fake("go", """
            while [ "$#" -gt 0 ]; do
                if [ "$1" = -o ]; then shift; echo partial > "$1"; exit 2; fi
                shift
            done
            exit 3
        """)
        self.fake("uv", "exit 91")
        p = self.bash("""
            dev_alive() { return 1; }
            ns_start() { touch "$DIR/started"; }
            own_dir
            start samsung
        """)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("couldn't build samsung-sim", p.stderr)
        self.assertEqual(previous.read_text(), "old binary")
        self.assertFalse((self.dir / "started").exists())
        self.assertFalse(list(self.dir.glob(".samsung-sim.*")), "partial build was left behind")

    def test_wait_port_uses_the_namespace_without_python(self):
        p = self.bash("""
            inside() { printf '%s\n' "$@"; }
            wait_port 192.0.2.30 8002 samsung
        """)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(p.stdout.splitlines(), [
            "timeout", "0.5", "bash", "-c", 'exec 3<>"/dev/tcp/$1/$2"',
            "bash", "192.0.2.30", "8002",
        ])

    def test_a_device_whose_pid_cant_be_recorded_is_stopped(self):
        # nsenter stands in for the device: it notes its pid, then runs as a sleep
        self.fake("nsenter", f'echo $$ > "{self.tmp}/device"\nexec sleep 60\n')
        p = self.bash("""
            simulator_bin() { echo "$DIR/$1-sim"; }
            ns_start() { :; }
            ns_pid() { echo 1; }
            net_of() { echo "net:[1]"; }
            record() { sleep 0.5; return 1; }
            own_dir
            start lg
        """)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("couldn't start lg or record its pid", p.stderr)
        pid = int((self.tmp / "device").read_text())
        for _ in range(50):
            if not os.path.exists(f"/proc/{pid}"):
                break
            time.sleep(0.1)
        else:
            os.kill(pid, 9)
            self.fail("the device was left running")
        self.assertFalse((self.dir / "lg.pid").exists())

    def test_namespace_start_waits_for_the_holder_to_become_the_sleep(self):
        # "ready" is printed a moment before the exec, while the holder is still sh
        self.fake("unshare", "echo ready\nsleep 0.5\nexec sleep infinity\n")
        self.fake("ip", "")
        self.fake("nsenter", "")  # only looked for here (a Nix build sandbox has no util-linux)
        p = self.bash("""
            net_of() { if [[ $1 == self ]]; then echo "net:[self]"; else echo "net:[other]"; fi; }
            ns_start
            cat "$DIR/ns.pid"
        """)
        self.assertEqual(p.returncode, 0, p.stderr)
        pid = int(p.stdout.split()[0])
        try:
            self.assertEqual(pathlib.Path(f"/proc/{pid}/cmdline").read_bytes(), b"sleep\0infinity\0")
        finally:
            os.kill(pid, 15)


class LivingRoomTest(unittest.TestCase):
    """The emulator tests' scratch home and device checks."""

    def setUp(self):
        sys.path.insert(0, str(ROOT / "tests" / "emulator"))
        import livingroom
        self.lr = livingroom

    def test_home_drops_tv_choices_from_the_shell(self):
        from unittest import mock
        leftover = {"LGTV_HOST": "192.0.2.99", "SAMSUNGTV_HOST": "192.0.2.98", "BEAM_TV": "den",
                    "BEAM_TV_HOST": "192.0.2.97", "BEAM_SONOS_HOST": "192.0.2.96", "CECTV_ADAPTER": "/dev/cec9"}
        with mock.patch.dict(os.environ, leftover):
            home = self.lr.Home()
        self.addCleanup(shutil.rmtree, home.dir, True)
        for k in ("LGTV_HOST", "SAMSUNGTV_HOST", "BEAM_TV", "BEAM_TV_HOST", "BEAM_SONOS_HOST"):
            self.assertNotIn(k, home.env)
        self.assertEqual(home.env["CECTV_ADAPTER"], "/dev/cec9")
        p = home.run(sys.executable, "-c", "import os; print(os.environ.get('LGTV_HOST'))",
                     env={"LGTV_HOST": "192.0.2.20"})
        self.assertEqual(p.stdout.strip(), "192.0.2.20")  # on purpose still works

    def test_a_required_device_that_is_down_fails_instead_of_skipping(self):
        from unittest import mock
        with mock.patch.multiple(self.lr, INSIDE=True, why_not_sealed=lambda: None, answers=lambda *a: False):
            with mock.patch.object(self.lr, "REQUIRED", False), self.assertRaises(unittest.SkipTest):
                self.lr.need(self.lr.SAMSUNG)
            with mock.patch.object(self.lr, "REQUIRED", True), self.assertRaises(AssertionError):
                self.lr.need(self.lr.SAMSUNG)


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
