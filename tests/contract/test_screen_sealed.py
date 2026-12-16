"""The Python screen harness's own safety tests (screen_harness.py): nothing a run of
test_screen_tv.py or test_screen_setup.py makes reaches this computer's own desktop. They were
test_screen.py's Sealed tests, kept as they were while the harness is; ScreenTestCase runs
them before any other test of the screen, and none of those run if one fails (prove_sealed).
The Go suites' own are TestSealed_* in core/internal/contract/screen.
"""
import os
import pathlib
import sys
import tempfile
import unittest
from unittest import mock

os.environ["BEAM_NO_DISCOVERY"] = "1"   # no test looks for a TV on the LAN (CONTRIBUTING.md)
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import screen_harness as sh  # noqa: E402
from screen_harness import NotSealed, ScreenHome, sealed  # noqa: E402


@unittest.skipUnless(sh.LINUX, "the wireless screen is Linux only")
class Sealed(unittest.TestCase):
    """Nothing here reaches this computer's own desktop. ScreenTestCase runs these before any
    other test of the screen, and none of those run if one fails (prove_sealed)."""

    def setUp(self):
        self.home = ScreenHome()
        self.addCleanup(self.home.cleanup)

    def refused(self, why, **env):
        full = {k: v for k, v in {**self.home.env, **env}.items() if v is not None}
        with self.assertRaisesRegex(NotSealed, why):
            sealed(full, self.home.root)

    def test_a_home_is_sealed(self):
        sealed(self.home.env, self.home.root)
        for name in sh.STAND_INS:   # each is the stand-in, by what it is and not only where
            self.assertIn(str(sh.DESKTOP), (self.home.bin / name).read_text())

    def test_anything_that_leads_out_is_refused(self):
        real = os.environ.get("PATH", "")
        self.refused("PATH has", PATH=f"{self.home.bin}:{real}")
        self.refused("PATH has", PATH=f"{self.home.bin}:")
        for name in ("XDG_RUNTIME_DIR", "HOME", "XDG_CONFIG_HOME", "PIPEWIRE_RUNTIME_DIR", "PULSE_RUNTIME_PATH"):
            self.refused(name, **{name: "/run/user/1000"})
            self.refused(name, **{name: None})   # (XDG_RUNTIME_DIR: it would be the real /tmp/tv-screen-<uid>)
        for name in ("DBUS_SESSION_BUS_ADDRESS", "DBUS_SYSTEM_BUS_ADDRESS"):
            self.refused(name, **{name: None})
            self.refused(name, **{name: "unix:path=/run/user/1000/bus"})
            here = self.home.env[name]
            self.refused(name, **{name: f"{here};unix:path=/run/user/1000/bus"})
            self.refused(name, **{name: f"{here}/%2e%2e/%2e%2e/bus"})
        for name in ("WAYLAND_DISPLAY", "DISPLAY", "PULSE_SERVER", "PIPEWIRE_REMOTE", "BASH_ENV", "ENV"):
            self.refused(name, **{name: "wayland-1"})
        self.refused("HYPRLAND_INSTANCE_SIGNATURE", HYPRLAND_INSTANCE_SIGNATURE="59f9f2688ac508a0584d1462151195a6c4992f99_17")

    def test_a_real_program_on_its_path_is_refused(self):
        with tempfile.TemporaryDirectory() as outside:
            for name in ("hyprctl", "systemctl", "wpctl"):
                real = pathlib.Path(outside) / name
                real.write_text("#!/bin/sh\n")
                real.chmod(0o755)
                link = self.home.bin / name
                link.unlink(missing_ok=True)
                link.symlink_to(real)
                self.refused(f"{name} on PATH is the real one")
                link.unlink()

    def test_a_run_is_checked_first(self):
        for run in (self.home.run, self.home.popen):
            with self.assertRaises(NotSealed):
                run("tv-screen", "on", env={"XDG_RUNTIME_DIR": "/run/user/1000"})
        self.assertEqual(self.home.lines("runs"), [])

    def test_sunshines_stand_in_writes_no_log_outside(self):
        with tempfile.TemporaryDirectory() as outside:
            log = pathlib.Path(outside) / "log"
            log.write_text("someone's\n")
            conf = self.home.sunshine_dir / "x.conf"
            conf.write_text(f"log_path = {log}\n")
            p = self.home.run("systemd-run", "--user", "sunshine", conf)
            self.assertEqual((p.returncode, log.read_text()), (1, "someone's\n"))
            self.assertFalse(self.home.sunshine_runs())

    def test_the_session_around_it_is_never_reached(self):
        """A pretend session around this process: sockets that count who connects, and programs
        first on PATH that note each run. A whole round of commands reaches none of it."""
        with tempfile.TemporaryDirectory(prefix="beam-decoy-") as tmp:
            root = pathlib.Path(tmp)
            (root / "bin").mkdir()
            (root / "pulse").mkdir()
            (root / "hypr" / "decoy").mkdir(parents=True)
            for name in sh.DANGEROUS:
                (root / "bin" / name).write_text(f'#!/bin/sh\necho "{name} $*" >> "{root}/reached"\n')
                (root / "bin" / name).chmod(0o755)
            socks = []
            for path in ("hypr/decoy/.socket.sock", "hypr/decoy/.socket2.sock", "wayland-1", "bus", "pipewire-0",
                         "pulse/native"):
                s = sh.unix_socket(self, root / path)
                s.listen()
                s.setblocking(False)
                socks.append((path, s))
            session = {"PATH": f"{root / 'bin'}{os.pathsep}{os.environ.get('PATH', '')}", "XDG_RUNTIME_DIR": tmp,
                       "HYPRLAND_INSTANCE_SIGNATURE": "decoy", "WAYLAND_DISPLAY": "wayland-1",
                       "DBUS_SESSION_BUS_ADDRESS": f"unix:path={root}/bus", "PULSE_SERVER": f"unix:{root}/pulse/native"}
            with mock.patch.dict(os.environ, session):
                # (the plain tools are looked up on this PATH too: none of the decoys is one)
                home = ScreenHome()
                self.addCleanup(home.cleanup)
                for args in (["on"], ["status"], ["mirror"], ["audio", "local"], ["off"], ["headless", "on"], ["toggle"],
                             ["pair", "--web"]):
                    p = home.run("tv-screen", *args)
                    self.assertEqual(p.returncode, 0, (args, p.stderr))
                self.assertEqual(home.run("beam", "screen", "status").stdout, "screen:  off\n")
            self.assertTrue(home.lines("acts"))   # they did run, against the stand-ins
            self.assertFalse((root / "reached").exists(), "a program outside the home was run")
            for path, s in socks:
                with self.assertRaises(BlockingIOError, msg=f"something connected to {path}"):
                    s.accept()


if __name__ == "__main__":
    unittest.main()
