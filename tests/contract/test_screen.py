"""beam screen's contract, the desktop's half (#216): what it prints and exits with, what it
does to Hyprland, Sunshine and PipeWire, the files it leaves, and what it puts back when it
fails partway or is stopped. The TV's half is in test_screen_tv.py.

Every program that acts on a desktop is a stand-in: see screen_harness.py, which says how
this is kept off the real one, and the Sealed tests here, which check that it is and run
before anything else. What the bash tv-screen of 0.7 did otherwise is in docs/go-redesign.md.
"""
import os
import pathlib
import signal
import stat
import sys
import tempfile
import unittest
from unittest import mock

os.environ["BEAM_NO_DISCOVERY"] = "1"   # no test looks for a TV on the LAN (CONTRIBUTING.md)
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
import screen_harness as sh  # noqa: E402
from screen_harness import HOST, OTHER_TV, SIGNALS, NotSealed, ScreenHome, ScreenTestCase, sealed  # noqa: E402

HELP = (harness.ROOT / "tests" / "fixtures" / "screen" / "help.txt").read_text()
SPEAKERS = "alsa_output.speakers"
TV_SINK = "sink-sunshine-stereo"
USERS = "sunshine.service"
FLATPAKS = "app-dev.lizardbyte.app.Sunshine.service"
EXTENDED = "TV is an extra screen: TV (3840x2160, scale 2) beside your display, audio: tv\n"
MIRRORED = "mirroring eDP-1 (2560x1600) to the TV, audio: tv\n"
MONITORS, SOUND, OURS, EARLIER = "the monitors", "the sound", "your own Sunshine", "the screen from before"


def undoing(*what, failed="couldn't start the wireless screen"):
    """What a failed or interrupted command says, with what it puts back."""
    listed = ", ".join(what[:-1]) + (" and " if what[1:] else "") + "".join(what[-1:])
    return f"tv-screen: {failed}" + (f"; putting back {listed}" if what else "") + "\n"


DIED = "tv-screen: Sunshine stopped as soon as it started (see: journalctl --user -u tv-sunshine)\n"
NO_SUNSHINE = f"tv-screen: couldn't start Sunshine: {sh.desktop.RUN_FAILED}\n"
OFF = "wireless screen off\n"
CREATE = "hyprctl output create headless TV"
RULE = "hyprctl keyword monitor TV,3840x2160@60,auto-right,2"
REMOVE = "hyprctl output remove TV"
STOP = "systemctl --user stop tv-sunshine.service"
GONE = "tv-screen: the screen from before didn't start again: it's off now\n"
def start(home):
    return ("systemd-run --user --unit=tv-sunshine --collect --property=Restart=on-failure --property=RestartSec=2 "
            f"sunshine {home.sunshine_dir}/tv-screen.conf")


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


class Words(ScreenTestCase):
    """The command line: help, and what's refused before anything is touched."""

    def tearDown(self):
        self.untouched()
        self.assertEqual(self.home.acts(), [])

    def test_help(self):
        for word in ("--help", "-h", "help"):
            self.ok(word, out=HELP)
        self.ok("help", name="beam", out=HELP)

    def test_what_it_doesnt_know(self):
        self.fails("dance", err="tv-screen: unknown command 'dance' (see: tv-screen --help)\n")
        self.fails("", err="tv-screen: unknown command '' (see: tv-screen --help)\n")
        self.fails("dance", name="beam", err="tv-screen: unknown command 'dance' (see: tv-screen --help)\n")
        for args in (["on", "--loud"], ["extend", "--loud"], ["mirror", "--loud"], ["headless", "--loud"], ["toggle", "--loud"]):
            self.fails(*args, err="tv-screen: unknown option '--loud' (see: tv-screen --help)\n")
        self.fails("--mode", "1920x1080@60", "now", err="tv-screen: unknown option 'now' (see: tv-screen --help)\n")
        self.fails("audio", "loud", err="tv-screen: usage: tv-screen audio [tv|local|toggle]\n")
        self.fails("setup", "now", err="tv-screen: usage: tv-screen setup\n")
        self.fails("pair", "1234", err="tv-screen: usage: tv-screen pair [--web]\n")

    def test_options_with_nothing_after_them(self):
        for words in (["on"], ["headless", "on"], []):
            self.fails(*words, "--mode", err="tv-screen: --mode needs WxH@Hz\n")
            self.fails(*words, "--pos", err="tv-screen: --pos needs a position\n")
            self.fails(*words, "--scale", err="tv-screen: --scale needs a number\n")

    def test_settings_that_arent_any(self):
        self.fails("on", env={"TV_SCREEN_AUDIO": "loud"}, err="tv-screen: TV_SCREEN_AUDIO must be tv or local, not 'loud'\n")
        self.fails("on", env={"TV_SCREEN_LAYOUT": "left"},
                   err="tv-screen: TV_SCREEN_LAYOUT must be extend or mirror, not 'left'\n")
        self.assertEqual(self.home.files(), {})

    def test_a_tv_that_isnt_set_up(self):
        err = "beam: no TV called 'attic' (known: desk)\n"
        self.fails("status", env={"BEAM_TV": "attic"}, err=err, code=2)
        p = self.home.run("beam", "-t", "attic", "screen", "on")
        self.assertEqual((p.returncode, p.stdout, p.stderr), (2, "", err))

    def test_no_sunshine(self):
        (self.home.bin / "sunshine").rename(self.home.bin / "not-sunshine")
        self.addCleanup((self.home.bin / "not-sunshine").rename, self.home.bin / "sunshine")
        self.fails("on", err="tv-screen: sunshine isn't installed\n")
        self.fails("mirror", name="beam", err="tv-screen: sunshine isn't installed\n")

    def test_the_reason_goes_to_beams_log(self):
        self.fails("dance", name="beam", err="tv-screen: unknown command 'dance' (see: tv-screen --help)\n")
        log = (self.home.root / "state" / "beam" / "beam.log").read_text()
        self.assertRegex(log, r"beam(-core)? ERROR \[\d+\] screen: exit 1 in \d+\.\d+s: unknown command '…' \(see: tv-screen --help\)")
        # ... through a file only its owner can read, named by beam
        said = self.home.root / "said"
        self.fails("dance", env={"BEAM_ERRFILE": str(said)}, err="tv-screen: unknown command 'dance' (see: tv-screen --help)\n")
        self.assertEqual(said.read_text(), "unknown command 'dance' (see: tv-screen --help)\n")
        self.assertEqual(stat.S_IMODE(said.stat().st_mode), 0o600)


class FromBeam(ScreenTestCase):
    """The ways in from beam: beam screen, beam <tv> screen, beam headless, and beam status."""

    def beam(self, *args, out, **kw):
        p = self.home.run("beam", *args, **kw)
        self.assertEqual((p.returncode, p.stdout, p.stderr), (0, out, ""), args)

    def test_a_round(self):
        self.beam("screen", out=EXTENDED)   # on is what it does alone
        self.beam("screen", "status", out="screen:  extra screen TV, waiting for Moonlight, audio: tv\n")
        self.beam("-t", "desk", "screen", "status", out="screen:  extra screen TV, waiting for Moonlight, audio: tv\n")
        self.beam("desk", "screen", "mirror", "--no-audio", out=MIRRORED.replace("tv\n", "local\n"))
        self.beam("screen", "off", out=OFF)
        self.untouched()

    def test_headless(self):
        self.beam("headless", out="virtual screen TV active (3840x2160@60, scale 2) — run 'beam headless' again or "
                                  "'beam screen off' to remove it\n")
        self.beam("headless", out=OFF)
        self.untouched()

    def test_beam_status_has_it(self):
        self.ok("on", out=EXTENDED)
        self.home.connect()
        p = self.home.run("beam", "status", "--json")
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(sh.json.loads(p.stdout)["screen"],
                         {"active": True, "mode": "sunshine", "layout": "extend", "output": "TV", "sunshine": True,
                          "streaming": True, "audio": "tv"})


class OnAndOff(ScreenTestCase):
    """beam screen on, extend, mirror, toggle and off, and what status says at each point."""

    def test_extend_then_off(self):
        self.status("screen:  off")
        self.ok("on", out=EXTENDED)
        self.assertEqual(self.home.acts(), [CREATE, RULE, start(self.home)])
        self.assertEqual(self.home.monitors(), {"eDP-1": "2560x1600", "TV": "3840x2160"})
        on = {"active": True, "mode": "sunshine", "layout": "extend", "output": "TV", "sunshine": True}
        self.status("screen:  extra screen TV, waiting for Moonlight, audio: tv", **on)
        self.home.connect()
        self.status("screen:  extra screen TV, streaming, audio: tv", **on, streaming=True)
        self.home.connect(False)
        self.status("screen:  extra screen TV, waiting for Moonlight, audio: tv", **on)
        self.assertEqual(self.home.acts(), [])   # asking changes nothing
        self.ok("off", out=OFF)
        self.assertEqual(self.home.acts(), [STOP, f"pactl set-default-sink {SPEAKERS}", "pactl unload-module 536870914", REMOVE])
        self.untouched()
        self.assertEqual(self.home.files(), {})
        self.status("screen:  off")

    def test_mirror_then_off(self):
        self.ok("mirror", out=MIRRORED)
        self.assertEqual(self.home.acts(), [start(self.home)])   # no monitor of its own
        self.assertEqual(self.home.conf()["output_name"], "eDP-1")
        self.status("screen:  mirroring eDP-1, waiting for Moonlight, audio: tv", active=True, mode="sunshine",
                    layout="mirror", output="eDP-1", sunshine=True)
        self.ok("off", out=OFF)
        self.assertEqual(self.home.acts(), [STOP])
        self.untouched()

    def test_the_same_in_other_words(self):
        for args in ([], ["extend"], ["--extend"], ["--audio"], ["mirror", "--extend"]):
            self.home.reset()
            self.ok(*args, out=EXTENDED)
            self.assertEqual(self.home.files()["layout"], "extend\n", args)
        for args in (["on", "--mirror"], ["--mirror"], ["toggle", "--mirror"]):
            self.home.reset()
            self.ok(*args, out=MIRRORED)
            self.assertEqual(self.home.files()["layout"], "mirror\n", args)

    def test_what_off_needs_is_written_down(self):
        self.ok("on", out=EXTENDED)
        files = self.home.files()
        conf = files.pop("sunshine.conf.running")
        self.assertEqual(files, {"output": "TV\n", "layout": "extend\n", "stream-output": "TV\n", "audio": "tv\n",
                                 "prev-sink": SPEAKERS + "\n"})
        self.assertEqual(conf, self.home.state()["run"]["text"])
        self.assertEqual(stat.S_IMODE(self.home.runtime.stat().st_mode), 0o700)

    def test_sunshines_settings(self):
        sun = self.home.sunshine_dir
        (sun / "sunshine.conf").write_text("# mine\nmin_log_level = 2\n capture = kms\noutput_name=1\nsunshine_name = den\n"
                                           "stream_audio = disabled\nfile_apps = /x.json\nlog_path = /elsewhere.log\n"
                                           "capture_note = kept\n")
        mine = (sun / "sunshine.conf").read_text()
        self.ok("on", out=EXTENDED)
        self.assertEqual(self.home.state()["run"]["conf"], f"{sun}/tv-screen.conf")
        self.assertEqual(self.home.state()["run"]["text"],
                         "# Generated by tv-screen; persistent settings in sunshine.conf are preserved.\n"
                         f"# mine\nmin_log_level = 2\ncapture_note = kept\nsunshine_name = {HOST}\nlog_path = {sun}/tv-screen.log\n"
                         f"capture = wlr\noutput_name = TV\nstream_audio = enabled\nfile_apps = {sun}/tv-screen-apps.json\n")
        self.assertEqual((sun / "tv-screen-apps.json").read_text(), '{"env": {}, "apps": [{"name": "Desktop"}]}\n')
        self.assertEqual((sun / "sunshine.conf").read_text(), mine)   # the user's own is only read

    def test_sunshines_settings_without_a_newline_at_the_end(self):
        (self.home.sunshine_dir / "sunshine.conf").write_text("min_log_level = 2")
        self.ok("on", out=EXTENDED)
        self.assertEqual((self.home.conf()["min_log_level"], self.home.conf()["sunshine_name"]), ("2", HOST))

    def test_what_it_notes_is_not_what_is(self):
        # The session ended without an off (a crash, a logout): its files are there, the
        # monitor and Sunshine aren't
        self.ok("on", out=EXTENDED)
        self.home.set(monitors=sh.desktop.STATE["monitors"], units={})
        self.home.acts()
        self.assertEqual(self.home.files()["output"], "TV\n")
        self.status("screen:  off")
        self.ok("on", out=EXTENDED)
        self.assertEqual(self.home.acts(), [CREATE, RULE, start(self.home)])
        self.assertEqual(self.home.monitors(), {"eDP-1": "2560x1600", "TV": "3840x2160"})
        self.ok("off", out=OFF)
        self.untouched()

    def test_off_when_its_off(self):
        self.ok("off", out=OFF)
        self.ok("off", "now", out=OFF)
        self.assertEqual(self.home.acts(), [])
        self.home.set(instances=[], pactl=False)   # with no Hyprland and no sound server either
        self.ok("off", out=OFF)

    def test_on_again(self):
        self.ok("on", out=EXTENDED)
        self.home.acts()
        # Nobody's connected: Sunshine is started again
        self.ok("on", out=EXTENDED)
        self.assertEqual(self.home.acts(), [RULE, STOP, start(self.home)])
        self.home.connect()
        # Someone is, with the same settings: the stream goes on
        self.ok("on", out=EXTENDED)
        self.assertEqual(self.home.acts(), [RULE])
        self.ok("on", "--mode", "1920x1080@120", out=EXTENDED.replace("3840x2160", "1920x1080"))
        self.assertEqual(self.home.acts(), [RULE.replace("3840x2160@60", "1920x1080@120")])
        # With other settings, Sunshine has to start again
        self.ok("on", "--no-audio", out=EXTENDED.replace("tv\n", "local\n"))
        self.assertEqual(self.home.acts()[-2:], [STOP, start(self.home)])

    def test_switching_the_layout(self):
        self.ok("extend", out=EXTENDED)
        self.home.connect()
        self.home.acts()
        self.ok("mirror", out=MIRRORED)
        # (the monitor goes last: until Sunshine runs on the other, its windows stay where they are)
        self.assertEqual(self.home.acts(), [STOP, start(self.home), REMOVE])
        self.assertEqual(self.home.monitors(), {"eDP-1": "2560x1600"})
        self.home.connect()
        self.ok("extend", out=EXTENDED)
        self.assertEqual(self.home.acts(), [CREATE, RULE, STOP, start(self.home)])
        self.home.connect()
        self.ok("off", out=OFF)
        self.untouched()

    def test_toggle(self):
        self.ok("toggle", "--no-audio", out=EXTENDED.replace("tv\n", "local\n"))
        self.ok("toggle", "--no-audio", out=OFF)
        self.ok("mirror", out=MIRRORED)
        self.ok("toggle", out=OFF)
        self.ok("headless", "on", out=HEADLESS)
        self.ok("toggle", out=OFF)   # a virtual monitor alone counts as on
        self.untouched()

    def test_what_to_mirror(self):
        two = [{"name": "DP-1", "width": 1920, "height": 1080, "focused": False, "rule": None},
               {"name": "HDMI-A-1", "width": 3440, "height": 1440, "focused": True, "rule": None}]
        self.home.set(monitors=two)
        self.ok("mirror", out="mirroring HDMI-A-1 (3440x1440) to the TV, audio: tv\n")   # the one in use
        self.home.reset()
        two[1]["focused"] = False
        self.home.set(monitors=two)
        self.ok("mirror", out="mirroring DP-1 (1920x1080) to the TV, audio: tv\n")      # else the first
        self.home.reset()
        tv = {"name": "TV", "width": 3840, "height": 2160, "focused": True, "rule": None}
        self.home.set(monitors=[tv, two[0]])
        self.ok("mirror", out="mirroring DP-1 (1920x1080) to the TV, audio: tv\n")      # never the TV's own

    def test_options_and_settings(self):
        line = "TV is an extra screen: TV (1920x1080, scale 1.5) beside your display, audio: tv\n"
        rule = "hyprctl keyword monitor TV,1920x1080@120,0x0,1.5"
        mine = "TV_SCREEN_MODE=1920x1080@120\nTV_SCREEN_POS=0x0\nTV_SCREEN_SCALE=1.5\n"
        env = {"TV_SCREEN_MODE": "1920x1080@120", "TV_SCREEN_POS": "0x0", "TV_SCREEN_SCALE": "1.5"}
        other = "TV_SCREEN_MODE=1280x720@60\nTV_SCREEN_POS=auto-left\nTV_SCREEN_SCALE=1\n"
        flags = ["--mode", "1920x1080@120", "--pos", "0x0", "--scale", "1.5"]
        for config, e, args in ((mine, {}, []), (other, env, []), (other, {}, flags),
                                (other, {k: "9" for k in env}, flags)):   # an option, else the environment, else the config
            self.home.reset(OTHER_TV + config)
            self.ok("on", *args, env=e, out=line)
            self.assertEqual(self.home.acts()[1], rule)
        self.home.reset(OTHER_TV + "TV_SCREEN_LAYOUT=mirror\nTV_SCREEN_AUDIO=local\n")
        self.ok("on", out=MIRRORED.replace("tv\n", "local\n"))
        self.ok("on", "--extend", "--audio", env={"TV_SCREEN_LAYOUT": "mirror"}, out=EXTENDED)


    def test_settings_only_a_shell_can_read(self):
        # The config is bash's to source: what Go can't work out, the bash beam does for it
        self.home.reset('BEAM_TV=desk\nkind=samsung\nBEAM_TV_desk="$kind 127.250.250.250"\nsize=1920x1080\n'
                        'TV_SCREEN_MODE="${size}@$(echo 120)"\n')
        for name in ("tv-screen", "beam"):
            self.ok("on", name=name, out=EXTENDED.replace("3840x2160", "1920x1080"))
            self.assertIn(RULE.replace("3840x2160@60", "1920x1080@120"), self.home.acts())
            self.ok("off", name=name, out=OFF)
        self.fails("dance", err="tv-screen: unknown command 'dance' (see: tv-screen --help)\n")


HEADLESS = ("virtual screen TV active (3840x2160@60, scale 2) — run 'beam headless' again or 'beam screen off' to "
            "remove it\n")


class Monitor(ScreenTestCase):
    """The virtual monitor: making it, its mode, and finding Hyprland."""

    def test_headless(self):
        for args in (["headless"], ["headless", "on"], ["headless", "toggle"]):
            self.home.reset()
            self.ok(*args, out=HEADLESS)
            self.assertEqual(self.home.acts(), [CREATE, RULE])
            self.assertEqual(self.home.files(), {"output": "TV\n"})
            self.status("screen:  virtual monitor TV only (not streaming)", active=True, mode="headless", output="TV")
        self.ok("headless", "on", out=HEADLESS)   # there already: only its rule again
        self.assertEqual(self.home.acts(), [RULE])
        self.ok("headless", out=OFF)
        self.ok("headless", "off", out=OFF)
        self.untouched()
        self.ok("headless", "--mode", "1280x720@60", "--scale", "1", "--pos", "auto-up",
                out=HEADLESS.replace("3840x2160@60, scale 2", "1280x720@60, scale 1"))
        self.assertEqual(self.home.acts()[-1], "hyprctl keyword monitor TV,1280x720@60,auto-up,1")

    def test_one_thats_turned_off(self):
        # Hyprland lists a monitor that's disabled only when asked for all of them
        tv = {"name": "TV", "width": 3840, "height": 2160, "focused": False, "rule": None, "disabled": True}
        self.ok("headless", out=HEADLESS)
        self.home.acts()
        self.home.set(monitors=[*sh.desktop.STATE["monitors"], tv])
        self.status("screen:  virtual monitor TV only (not streaming)", active=True, mode="headless", output="TV")
        self.ok("off", out=OFF)
        self.assertEqual(self.home.acts(), [REMOVE])
        self.untouched()

    def test_one_that_takes_a_moment_to_appear(self):
        self.home.set(create="HEADLESS-2", create_late=8)
        self.ok("on", out=EXTENDED.replace("screen: TV", "screen: HEADLESS-2"))
        self.ok("off", out=OFF)
        self.untouched()

    def test_headless_then_on(self):
        self.ok("headless", out=HEADLESS)
        self.home.acts()
        self.ok("on", out=EXTENDED)   # it's used as it is
        self.assertEqual(self.home.acts(), [RULE, start(self.home)])

    def test_a_monitor_by_another_name(self):
        # Hyprland used to pick the name itself
        self.home.set(create="HEADLESS-2")
        self.ok("on", out=EXTENDED.replace("screen: TV", "screen: HEADLESS-2"))
        self.assertEqual(self.home.acts()[1], RULE.replace("TV,", "HEADLESS-2,"))
        self.assertEqual(self.home.files()["output"], "HEADLESS-2\n")
        self.assertEqual(self.home.conf()["output_name"], "HEADLESS-2")
        self.status("screen:  extra screen HEADLESS-2, waiting for Moonlight, audio: tv", active=True, mode="sunshine",
                    layout="extend", output="HEADLESS-2", sunshine=True)
        self.ok("off", out=OFF)
        self.untouched()

    def test_a_lua_config(self):
        self.home.set(lua=True)
        rule = 'hyprctl eval hl.monitor({ output = "TV", mode = "3840x2160@60", position = "auto-right", scale = 2 })'
        self.ok("on", out=EXTENDED)
        self.assertEqual(self.home.acts()[1], rule)
        self.ok("off", out=OFF)
        self.home.acts()
        self.fails("on", "--scale", "auto", err="tv-screen: --scale must be a number (like 2 or 1.5) with a Lua Hyprland config, "
                                                "not 'auto'\n" + undoing(MONITORS))
        self.untouched()
        self.home.set(lua=False)
        self.ok("on", "--scale", "auto", out=EXTENDED.replace("scale 2", "scale auto"))   # hyprlang takes it

    def test_what_isnt_a_mode_or_a_position(self):
        for option, value in (("--mode", "4K; exec x"), ("--mode", "3840x2160@60,mirror\"")):
            self.fails("on", option, value, err=f"tv-screen: not a valid monitor name, mode or position: '{value}'\n" + undoing(MONITORS))
            self.untouched()   # the monitor was there by then: it's gone again
        self.fails("headless", "--pos", "left side", err="tv-screen: not a valid monitor name, mode or position: 'left side'\n"
                   + undoing(MONITORS, failed="couldn't add the virtual screen"))
        self.untouched()
        self.assertEqual(self.home.files(), {})

    def test_a_rule_hyprland_refuses(self):
        self.home.set(refuse_rules=True)
        self.ok("on", out=EXTENDED.replace("3840x2160", "1920x1080"),
                err="tv-screen: Hyprland refused the mode 3840x2160@60 for TV\n")
        self.assertEqual(self.home.acts(), [CREATE, start(self.home)])

    def test_something_else_sets_the_mode(self):
        self.home.set(profile=[1, "1920x1080"])   # once: it's set again
        self.ok("on", out=EXTENDED)
        self.assertEqual(self.home.acts(), [CREATE, RULE, RULE, start(self.home)])
        self.home.reset()
        self.home.set(profile=[9, "1920x1080"])   # and again: left so, and said
        self.ok("on", out=EXTENDED.replace("3840x2160", "1920x1080"),
                err="tv-screen: TV runs at 1920x1080, not 3840x2160; something else (a monitor profile?) sets it\n")
        self.assertEqual(self.home.acts(), [CREATE, RULE, RULE, start(self.home)])

    def test_a_hyprmoncfg_profile_for_it(self):
        profiles = self.home.config.parents[1] / "hyprmoncfg" / "profiles"
        profiles.mkdir(parents=True)
        (profiles / "desk.json").write_text('{"outputs": [{"name": "DP-1"}, {"name": "TV-2"}, {"name": "LG TV"}]}')
        self.ok("on", out=EXTENDED)   # not the TV's
        self.ok("off", out=OFF)
        self.home.acts()
        (profiles / "tv.json").write_text('{"outputs": [{"name": "TV"}]}')
        self.ok("on", out=EXTENDED.replace("3840x2160", "1920x1080"))   # the user's: no rule of beam's
        self.assertEqual(self.home.acts(), [CREATE, start(self.home)])

    def test_no_hyprland(self):
        self.home.set(instances=[])
        for args in (["on"], ["mirror"]):
            self.fails(*args, err="tv-screen: can't reach Hyprland\n" + undoing())
        self.fails("headless", err="tv-screen: can't reach Hyprland\n" + undoing(failed="couldn't add the virtual screen"))
        self.status("screen:  off")
        (self.home.bin / "hyprctl").rename(self.home.bin / "not-hyprctl")
        self.addCleanup((self.home.bin / "not-hyprctl").rename, self.home.bin / "hyprctl")
        self.fails("on", err="tv-screen: hyprctl not found (needs Hyprland)\n" + undoing())
        self.fails("headless", err="tv-screen: hyprctl not found (needs Hyprland)\n" + undoing(failed="couldn't add the virtual screen"))
        self.status("screen:  off")
        self.ok("off", out=OFF)
        self.assertEqual(self.home.acts(), [])

    def test_no_monitor_appears(self):
        self.home.set(create="")
        self.fails("on", err="tv-screen: Hyprland didn't create a headless output\n" + undoing())
        self.fails("headless", err="tv-screen: Hyprland didn't create a headless output\n"
                   + undoing(failed="couldn't add the virtual screen"))
        self.untouched()

    def instance(self, sig, age, live=True):
        """Hyprland's folder for an instance in the runtime folder, and its socket."""
        d = self.home.run_dir / "hypr" / sig
        d.mkdir(parents=True)
        if live:
            sh.unix_socket(self, d / ".socket.sock")
        os.utime(d, (1_700_000_000 - age, 1_700_000_000 - age))
        self.addCleanup(sh.shutil.rmtree, self.home.run_dir / "hypr", ignore_errors=True)

    def test_over_ssh_it_finds_hyprland(self):
        # No HYPRLAND_INSTANCE_SIGNATURE: the newest instance that answers
        self.instance("sim-crashed", 10)          # left its socket behind
        self.instance("sim-no-socket", 5, live=False)
        self.instance("sim-1", 100)
        ssh = {"HYPRLAND_INSTANCE_SIGNATURE": None}
        self.ok("mirror", env=ssh, out=MIRRORED)
        self.ok("off", env=ssh, out=OFF)
        self.ok("headless", env=ssh, out=HEADLESS)
        self.assertEqual(self.home.acts()[-2:], [CREATE, RULE])
        self.ok("status", env=ssh, out="screen:  virtual monitor TV only (not streaming)\n")
        self.ok("off", env=ssh, out=OFF)
        self.untouched()
        self.home.set(instances=["sim-other"])    # none answers
        self.fails("on", env=ssh, err="tv-screen: can't reach Hyprland\n" + undoing())

    def test_over_ssh_the_newest_hyprland(self):
        self.home.set(instances=["sim-old", "sim-new", "sim-older"])
        self.instance("sim-old", 50)
        self.instance("sim-new", 10)
        self.instance("sim-older", 100)
        self.ok("mirror", env={"HYPRLAND_INSTANCE_SIGNATURE": None}, out=MIRRORED)
        self.assertEqual(self.home.state()["instance"], "sim-new")
        self.home.set(instances=["sim-older"])   # the newer two crashed
        self.ok("off", env={"HYPRLAND_INSTANCE_SIGNATURE": None}, out=OFF)
        self.assertEqual(self.home.state()["instance"], "sim-older")

    def test_over_ssh_extend(self):
        self.instance("sim-1", 100)
        self.ok("on", env={"HYPRLAND_INSTANCE_SIGNATURE": None}, out=EXTENDED)
        self.assertEqual(self.home.acts(), [CREATE, RULE, start(self.home)])


class UsersSunshine(ScreenTestCase):
    """The user's own Sunshine services, which hold the ports: stopped for the stream, and
    started again after it."""

    def test_stopped_and_started_again(self):
        self.home.set(units={USERS: True, FLATPAKS: True, "other.service": True})
        self.ok("on", out=EXTENDED)
        self.assertEqual(self.home.acts(), [CREATE, RULE, f"systemctl --user stop {USERS}", f"systemctl --user stop {FLATPAKS}",
                                            start(self.home)])
        self.assertEqual(self.home.files()["user-sunshine"], f"{USERS}\n{FLATPAKS}\n")
        self.ok("on", out=EXTENDED)   # again: the list stays
        self.assertEqual(self.home.files()["user-sunshine"], f"{USERS}\n{FLATPAKS}\n")
        self.home.acts()
        self.ok("off", out=OFF)
        self.assertEqual(self.home.acts(), [STOP, REMOVE, f"systemctl --user start {USERS}", f"systemctl --user start {FLATPAKS}"])
        self.untouched(units={USERS: True, FLATPAKS: True, "other.service": True})
        self.assertEqual(self.home.files(), {})

    def test_one_that_wasnt_running_isnt_started(self):
        self.home.set(units={USERS: False})
        self.ok("on", out=EXTENDED)
        self.ok("off", out=OFF)
        self.untouched(units={USERS: False})

    def test_off_leaves_one_it_didnt_stop(self):
        self.home.set(units={USERS: True})
        self.ok("off", out=OFF)
        self.ok("headless", out=HEADLESS)
        self.ok("headless", out=OFF)
        self.assertEqual(self.home.acts(), [CREATE, RULE, REMOVE])

    def test_one_that_wont_start_again(self):
        self.home.set(units={USERS: True, FLATPAKS: True}, start_fails=[USERS])
        self.ok("on", out=EXTENDED)
        self.ok("off", out=OFF, err=f"tv-screen: couldn't start {USERS} again\n")
        self.assertEqual(self.home.files(), {"user-sunshine": USERS + "\n"})
        self.home.set(start_fails=[])
        self.ok("off", out=OFF)       # the next off tries it again
        self.untouched(units={USERS: True, FLATPAKS: True})
        self.assertEqual(self.home.files(), {})


class Sound(ScreenTestCase):
    """Where the sound goes: beam screen audio, --audio and --no-audio."""

    STREAMS = {"41": SPEAKERS, "42": SPEAKERS}

    def setUp(self):
        super().setUp()
        self.home.set(streams=dict(self.STREAMS))

    def sound(self, sink):
        st = self.home.state()
        self.assertEqual((st["default_sink"], st["streams"]), (sink, {"41": sink, "42": sink}))

    def test_no_audio(self):
        self.ok("on", "--no-audio", out=EXTENDED.replace("tv\n", "local\n"))
        self.assertEqual(self.home.conf()["stream_audio"], "disabled")
        self.home.connect()
        self.status("screen:  extra screen TV, streaming, audio: local", active=True, mode="sunshine", layout="extend",
                    output="TV", sunshine=True, streaming=True, audio="local")
        self.sound(SPEAKERS)

    def test_back_and_forth_while_streaming(self):
        self.ok("on", out=EXTENDED)
        self.home.connect()
        self.home.acts()
        self.ok("audio", "local", out="audio routed to local speakers\n")
        self.sound(SPEAKERS)
        self.assertEqual(self.home.acts(), [f"pactl set-default-sink {SPEAKERS}"])
        self.ok("audio", "tv", out=f"audio routed to TV ({TV_SINK})\n")
        self.sound(TV_SINK)
        self.ok("audio", out="audio routed to local speakers\n")                 # toggle is what it does alone
        self.ok("audio", "toggle", out=f"audio routed to TV ({TV_SINK})\n")
        self.ok("audio", "off", out="audio routed to local speakers\n")
        self.ok("audio", "on", out=f"audio routed to TV ({TV_SINK})\n")
        self.assertTrue(self.home.sunshine_runs())
        self.home.acts()
        self.ok("off", out=OFF)                                                  # never left on a sink that goes
        self.sound(SPEAKERS)
        self.assertEqual(self.home.acts(), [STOP, f"pactl set-default-sink {SPEAKERS}", f"pactl move-sink-input 41 {SPEAKERS}",
                                            f"pactl move-sink-input 42 {SPEAKERS}", "pactl unload-module 536870914", REMOVE])
        self.untouched(streams=self.STREAMS)

    def test_where_it_came_from_is_noted_once(self):
        # On again while the sound is on Sunshine's sink: that isn't what off goes back to, nor is
        # another output that's listed first
        self.home.set(sinks=["alsa_output.hdmi", SPEAKERS])
        self.ok("on", out=EXTENDED)
        self.home.connect()
        self.ok("on", "--mode", "1920x1080@60", out=EXTENDED.replace("3840x2160", "1920x1080"))
        self.assertEqual(self.home.files()["prev-sink"], SPEAKERS + "\n")
        self.ok("off", out=OFF)
        self.sound(SPEAKERS)

    def test_a_null_sink_of_the_users_stays(self):
        mine = {"sinks": [SPEAKERS, "mine"], "modules": {"9": "mine"}}
        self.home.set(**mine)
        self.ok("on", out=EXTENDED)
        self.home.connect()
        self.ok("off", out=OFF)
        self.untouched(**mine, streams=self.STREAMS)

    def test_to_the_tv_while_mirroring(self):
        # Sunshine starts again for it, on the same monitor
        self.ok("mirror", "--no-audio", out=MIRRORED.replace("tv\n", "local\n"))
        self.ok("audio", "tv", out="audio set to TV (switches once Moonlight connects)\n")
        self.assertEqual((self.home.conf()["output_name"], self.home.conf()["stream_audio"]), ("eDP-1", "enabled"))
        self.assertEqual(self.home.monitors(), {"eDP-1": "2560x1600"})

    def test_to_the_tv_when_the_stream_has_no_sound(self):
        # Sunshine reads that setting as it starts, so it starts again
        self.ok("on", "--no-audio", out=EXTENDED.replace("tv\n", "local\n"))
        self.home.connect()
        self.home.acts()
        self.ok("audio", "tv", out="audio set to TV (switches once Moonlight connects)\n")
        self.assertEqual(self.home.acts(), [STOP, start(self.home)])
        self.assertEqual(self.home.conf()["stream_audio"], "enabled")
        self.assertEqual(self.home.files()["sunshine.conf.running"], self.home.state()["run"]["text"])
        self.ok("audio", "tv", out="audio set to TV (switches once Moonlight connects)\n")
        self.assertEqual(self.home.acts(), [])   # it has it by now

    def test_while_off_its_for_the_next_on(self):
        self.ok("audio", "local", out="audio routed to local speakers\n")
        self.status("screen:  off", audio="local")
        self.ok("on", out=EXTENDED.replace("tv\n", "local\n"))
        self.ok("off", out=OFF)
        self.status("screen:  off", audio="tv")   # only that one
        self.ok("audio", "local", out="audio routed to local speakers\n")
        self.ok("audio", "tv", out="audio default set to TV for next 'tv-screen on'\n")
        self.ok("on", env={"TV_SCREEN_AUDIO": "local"}, out=EXTENDED)
        self.ok("off", out=OFF)
        self.ok("audio", "local", out="audio routed to local speakers\n")
        self.ok("on", "--audio", out=EXTENDED)    # an option still wins

    def test_the_sink_it_came_from_is_gone(self):
        self.ok("on", out=EXTENDED)
        self.home.connect()
        st = self.home.state()
        self.home.set(sinks=["bluez_output.headphones", TV_SINK], streams={"41": TV_SINK})
        self.assertEqual(st["default_sink"], TV_SINK)
        self.ok("off", out=OFF)
        self.assertEqual(self.home.state()["default_sink"], "bluez_output.headphones")   # the first that's there
        self.assertEqual(self.home.state()["streams"], {"41": "bluez_output.headphones"})

    def test_on_with_the_sound_still_on_sunshines_sink(self):
        # Left there by a stream that ended badly: the speakers are what's noted
        self.home.set(sinks=[TV_SINK, SPEAKERS], default_sink=TV_SINK, modules={"9": TV_SINK}, streams={"41": TV_SINK})
        self.ok("on", out=EXTENDED)
        self.assertEqual(self.home.files()["prev-sink"], SPEAKERS + "\n")
        self.ok("off", out=OFF)
        self.untouched(streams={"41": SPEAKERS})

    def test_no_sound_server(self):
        for gone in ("stopped", "not installed"):
            self.home.reset()
            if gone == "stopped":
                self.home.set(pactl=False)
            else:
                (self.home.bin / "pactl").rename(self.home.bin / "not-pactl")
                self.addCleanup((self.home.bin / "not-pactl").rename, self.home.bin / "pactl")
            self.ok("on", out=EXTENDED)
            self.ok("audio", "local", out="audio routed to local speakers\n")
            self.ok("audio", "tv", out="audio set to TV (switches once Moonlight connects)\n")
            self.ok("off", out=OFF)
            self.assertEqual(self.home.files(), {})
            self.untouched()

    def test_no_sink_at_all(self):
        # A sound server with no output: there's nothing to go back to, and the rest works
        self.home.set(sinks=[], default_sink="", streams={})
        self.ok("on", out=EXTENDED)
        self.ok("audio", "tv", out="audio set to TV (switches once Moonlight connects)\n")
        self.ok("off", out=OFF)
        self.ok("audio", "tv", out="audio default set to TV for next 'tv-screen on'\n")


class Partway(ScreenTestCase):
    """What's left after it fails, or is stopped, in the middle."""

    SOUND = {"41": SPEAKERS}

    def test_sunshine_wont_start(self):
        for args, lost in ((["on"], [CREATE, RULE, REMOVE]), (["mirror"], [])):
            self.home.reset()
            self.home.set(run_fails=True, units={USERS: True})
            self.fails(*args, err=NO_SUNSHINE + undoing(*[MONITORS] * bool(lost), SOUND, OURS))
            want = [a for a in lost if a != REMOVE] + [f"systemctl --user stop {USERS}"]
            self.assertEqual(self.home.acts(), want + lost[2:] + [f"systemctl --user start {USERS}"])
            self.untouched(units={USERS: True})
            self.status("screen:  off")
            self.assertEqual(self.home.files(), {})

    def test_the_last_sunshine_takes_a_while_to_go(self):
        # Longer than it waits the first time: it's stopped once more
        self.home.set(lingers=45)
        self.ok("on", out=EXTENDED)

    def test_the_last_sunshine_wont_go(self):
        self.home.set(lingers=-1)
        err = "tv-screen: tv-sunshine.service didn't stop (see: systemctl --user status tv-sunshine)\n"
        self.fails("on", err=err + undoing(MONITORS))
        self.untouched()
        self.home.set(lingers=3)   # it does in a moment
        self.ok("on", out=EXTENDED)
        self.home.set(lingers=-1)  # off does the rest all the same
        self.ok("off", out=OFF, err=err)
        self.untouched()
        self.assertEqual(self.home.files(), {})

    def test_a_monitor_that_was_there_stays(self):
        self.ok("headless", out=HEADLESS)
        self.home.set(run_fails=True)
        self.fails("on", err=NO_SUNSHINE + undoing(MONITORS, SOUND))
        self.assertEqual(self.home.monitors(), {"eDP-1": "2560x1600", "TV": "3840x2160"})
        self.status("screen:  virtual monitor TV only (not streaming)", active=True, mode="headless", output="TV")

    def test_nothing_to_mirror(self):
        self.home.set(monitors=[])
        self.fails("mirror", err="tv-screen: no monitor to mirror\n" + undoing())
        self.assertEqual(self.home.acts(), [])

    def test_a_failed_ons_no_audio_goes_with_it(self):
        self.home.set(run_fails=True)
        self.fails("on", "--no-audio", err=NO_SUNSHINE + undoing(MONITORS, SOUND))
        self.home.set(run_fails=False)
        self.ok("on", out=EXTENDED)

    STREAM = {"active": True, "mode": "sunshine", "layout": "extend", "output": "TV", "sunshine": True}

    def test_nothing_to_switch_to(self):
        # Streaming its extra monitor, with nothing else to mirror: the stream goes on
        self.home.set(monitors=[])
        self.ok("on", out=EXTENDED)
        self.home.connect()
        self.home.acts()
        self.fails("mirror", err="tv-screen: no monitor to mirror\n" + undoing())
        self.assertEqual(self.home.acts(), [])
        self.assertEqual(self.home.monitors(), {"TV": "3840x2160"})
        self.status("screen:  extra screen TV, streaming, audio: tv", **self.STREAM, streaming=True)
        self.ok("off", out=OFF)
        self.untouched(monitors=[])

    def test_a_switch_that_fails_leaves_the_stream_from_before(self):
        # on with other settings, or the other layout, and the new Sunshine won't start: the one
        # from before is started again, as it was
        for args in (["on", "--mode", "1920x1080@120", "--scale", "1", "--pos", "0x0", "--no-audio"], ["mirror"]):
            with self.subTest(args=args):
                self.home.reset()
                self.home.set(units={USERS: True})
                self.ok("on", out=EXTENDED)
                self.home.connect()
                before, files = self.home.state(), self.home.files()
                conf = (self.home.sunshine_dir / "tv-screen.conf").read_text()
                self.home.set(run_fails=1)
                self.fails(*args, err=NO_SUNSHINE + undoing(EARLIER, *[MONITORS] * (args[0] == "on"), SOUND))
                after = self.home.state()
                self.assertEqual(after["units"], before["units"])
                self.assertEqual((after["default_sink"], after["streams"]), (SPEAKERS, {"41": SPEAKERS}))   # nobody's connected to hear it
                self.assertEqual([{**m, "rule": None} for m in after["monitors"]], [{**m, "rule": None} for m in before["monitors"]])
                self.assertEqual((after["run"]["text"], self.home.files()), (conf, files))
                self.assertEqual((self.home.sunshine_dir / "tv-screen.conf").read_text(), conf)
                self.ok("off", out=OFF)
                self.untouched(units={USERS: True})

    def test_neither_the_new_one_nor_the_one_from_before(self):
        # Then nothing of it stays: no monitor without a stream, and the user's own Sunshine is back
        self.home.set(units={USERS: True})
        self.ok("on", out=EXTENDED)
        self.home.connect()
        self.home.set(run_fails=True)
        self.fails("on", "--no-audio", err=NO_SUNSHINE + undoing(EARLIER, MONITORS, SOUND) + GONE)
        self.untouched(units={USERS: True})
        self.assertEqual(self.home.files(), {})
        self.status("screen:  off")

    def test_sound_to_the_tv_when_sunshine_wont_start_again(self):
        said = undoing(EARLIER, SOUND, failed="couldn't send the sound to the TV")
        local = EXTENDED.replace("tv\n", "local\n")
        self.ok("on", "--no-audio", out=local)
        files = self.home.files()
        self.home.set(run_fails=1)
        self.fails("audio", "tv", err=NO_SUNSHINE + said)
        self.assertEqual(self.home.files(), files)
        self.assertEqual(self.home.conf()["stream_audio"], "disabled")   # the one from before runs again
        self.status("screen:  extra screen TV, waiting for Moonlight, audio: local", **self.STREAM, audio="local")
        self.home.set(run_fails=True)
        self.fails("audio", "tv", err=NO_SUNSHINE + said + GONE)
        self.untouched()
        self.assertEqual(self.home.files(), {})

    def second(self, *args, at, first=("on",)):
        """first, held for a second at that call, and args run meanwhile: the two results."""
        self.hold(at, seconds=1)
        p = self.home.popen("tv-screen", *first)
        self.addCleanup(harness.stop_group, p)
        lg.wait_for((self.home.desktop_dir / "hanging").exists, 60, at)
        self.assertIsNone(p.poll())
        q = self.screen(*args)
        out, err = p.communicate(timeout=60)
        return (p.returncode, out, err), (q.returncode, q.stdout, self.in_its_turn(q.stderr))

    def test_off_while_an_on_is_under_way(self):
        # It waits until that's done, then undoes it
        for at in ("hyprctl output create", f"systemctl --user stop {USERS}", "systemd-run"):
            with self.subTest(at=at):
                self.home.reset()
                self.home.set(units={USERS: True})
                self.assertEqual(self.second("off", at=at), ((0, EXTENDED, ""), (0, OFF, "")))
                self.untouched(units={USERS: True})
                self.assertEqual(self.home.files(), {})

    def test_an_on_while_another_is_under_way(self):
        for at in ("hyprctl output create", f"systemctl --user stop {USERS}", "systemd-run"):
            with self.subTest(at=at):
                self.home.reset()
                self.home.set(units={USERS: True})
                self.assertEqual(self.second("on", at=at), ((0, EXTENDED, ""), (0, EXTENDED, "")))
                self.assertEqual(self.home.acts().count(CREATE), 1)
                self.assertEqual(self.home.monitors(), {"eDP-1": "2560x1600", "TV": "3840x2160"})
                self.ok("off", out=OFF)
                self.untouched(units={USERS: True})

    def test_a_toggle_while_an_on_is_under_way(self):
        self.assertEqual(self.second("toggle", at="hyprctl output create"), ((0, EXTENDED, ""), (0, OFF, "")))
        self.untouched()

    def test_what_it_waits_for_is_said(self):
        self.hold("hyprctl output create", seconds=4)
        p = self.home.popen("tv-screen", "on")
        self.addCleanup(harness.stop_group, p)
        lg.wait_for((self.home.desktop_dir / "hanging").exists, 60, "the monitor")
        self.ok("off", out=OFF, err=sh.WAITS)
        self.assertEqual((p.communicate(timeout=60), p.returncode), ((EXTENDED, ""), 0))

    def test_stopped_while_it_waits_its_turn(self):
        self.hold("hyprctl output create", seconds=3)
        p = self.home.popen("tv-screen", "on")
        self.addCleanup(harness.stop_group, p)
        lg.wait_for((self.home.desktop_dir / "hanging").exists, 60, "the monitor")
        q = self.home.popen("tv-screen", "off")
        self.addCleanup(harness.stop_group, q)
        with self.assertRaises(sh.subprocess.TimeoutExpired):
            q.wait(0.5)
        q.terminate()
        out, err = q.communicate(timeout=30)
        self.assertEqual((out, self.in_its_turn(err), q.returncode), ("", "", -signal.SIGTERM))
        self.assertEqual((p.communicate(timeout=60), p.returncode), ((EXTENDED, ""), 0))   # the other isn't touched

    def stopped(self, sig, code, call, *args, when="after", left=None):
        """on (or args), stopped by the signal at that call: what it said and that all is back."""
        what = [MONITORS] * (not args) + [SOUND] * (call == "systemd-run") + [OURS] * call.startswith("system")
        self.home.reset()
        self.home.set(units={USERS: True})
        self.hold(call, when)
        p = self.interrupt(sig, *(args or ["on"]))
        self.assertEqual((p.returncode, p.stdout, p.stderr), (code, "", undoing(*what)), (call, when))
        self.untouched(units={USERS: True})
        self.status("screen:  off")

    def test_stopped_before_sunshine_runs(self):
        for sig, code in SIGNALS:
            with self.subTest(signal=sig.name):
                self.stopped(sig, code, "hyprctl output create")                     # the monitor is there
                self.stopped(sig, code, "hyprctl keyword monitor")                   # and set up
                self.stopped(sig, code, f"systemctl --user stop {USERS}")            # the user's Sunshine is stopped
                self.stopped(sig, code, f"systemctl --user stop {USERS}", "mirror")
                self.stopped(sig, code, "systemd-run", when="before")                # ours is about to start

    def test_stopped_as_sunshine_starts(self):
        # It may run by then: it's stopped too
        for sig, code in SIGNALS:
            with self.subTest(signal=sig.name):
                self.stopped(sig, code, "systemd-run")
                self.assertEqual(self.home.files(), {})

    def test_a_switch_thats_stopped_leaves_the_stream_from_before(self):
        for at in (STOP, "systemd-run"):
            for when in ("before", "after"):
                with self.subTest(at=at, when=when):
                    self.home.reset()
                    self.ok("on", out=EXTENDED)
                    conf = self.home.state()["run"]["text"]
                    self.hold(at, when)
                    p = self.interrupt(signal.SIGTERM, "mirror")
                    self.assertEqual((p.returncode, p.stdout, p.stderr), (143, "", undoing(EARLIER, *[SOUND] * (at != STOP))))
                    self.assertEqual(self.home.state()["run"]["text"], conf)
                    self.status("screen:  extra screen TV, waiting for Moonlight, audio: tv", **self.STREAM)
                    self.ok("off", out=OFF)
                    self.untouched()

    def test_more_signals_dont_stop_the_undo(self):
        self.home.set(units={USERS: True})
        self.hold("hyprctl output create")
        p = self.home.popen("tv-screen", "on")
        self.addCleanup(harness.stop_group, p)
        hanging = self.home.desktop_dir / "hanging"
        lg.wait_for(hanging.exists, 60, "the monitor")
        self.hold(REMOVE, "before", seconds=2)
        p.send_signal(signal.SIGINT)
        lg.wait_for(hanging.exists, 60, "the undo")
        os.killpg(p.pid, signal.SIGINT)   # Ctrl-C again, in the terminal
        for sig in (signal.SIGTERM, signal.SIGHUP, signal.SIGQUIT):
            p.send_signal(sig)
        (out, err), still = p.communicate(timeout=60), "tv-screen: still putting things back, waiting for the monitors (10s at most)\n"
        self.assertEqual((out, p.returncode), ("", -signal.SIGINT))
        self.assertEqual(err, undoing(MONITORS) + still * err.count(still))
        self.assertIn(still, err)
        self.untouched(units={USERS: True})

    def test_what_never_answers_doesnt_hold_up_the_undo(self):
        # It's given up after a while, and said; the next off does it
        self.home.set(units={USERS: True})
        self.hold("hyprctl output create")
        p = self.home.popen("tv-screen", "on")
        self.addCleanup(harness.stop_group, p)
        hanging = self.home.desktop_dir / "hanging"
        lg.wait_for(hanging.exists, 60, "the monitor")
        self.hold(REMOVE, "before", seconds=300)
        p.send_signal(signal.SIGINT)
        tries = "tv-screen: couldn't put back the monitors: no answer in time (beam screen off tries again)\n"
        self.assertEqual((p.communicate(timeout=60), p.returncode), (("", undoing(MONITORS) + tries), -signal.SIGINT))
        self.assertEqual(self.home.files(), {"output": "TV\n"})
        self.ok("off", out=OFF)
        self.untouched(units={USERS: True})

    def test_stopped_with_nobody_reading_what_it_says(self):
        # beam screen on | head: what it says of the undo reaches nobody, which mustn't end it
        self.home.set(units={USERS: True})
        self.hold("hyprctl output create")
        p = self.home.popen("tv-screen", "on")
        self.addCleanup(harness.stop_group, p)
        lg.wait_for((self.home.desktop_dir / "hanging").exists, 60, "the monitor")
        p.stdout.close()
        p.stderr.close()
        p.terminate()
        self.assertEqual(p.wait(60), -signal.SIGTERM)
        self.untouched(units={USERS: True})

    def test_headless_stopped(self):
        self.hold("hyprctl keyword monitor")
        self.assertEqual(self.interrupt(signal.SIGTERM, "headless").returncode, 143)
        self.untouched()
        self.assertEqual(self.home.files(), {})

    def test_a_signal_to_it_alone(self):
        # As kill and systemd send it, not to what it runs
        self.hold("hyprctl output create", seconds=1)
        p = self.home.popen("tv-screen", "on")
        self.addCleanup(harness.stop_group, p)
        lg.wait_for((self.home.desktop_dir / "hanging").exists, 60, "the monitor")
        p.terminate()
        out, err = p.communicate(timeout=60)
        self.assertEqual((p.returncode, out, err), (-signal.SIGTERM, "", undoing(MONITORS)))
        self.untouched()

    def test_killed_outright(self):
        # Nothing can be put back then; the next off does it all, and another on works
        for call, when in (("hyprctl output create", "after"), ("hyprctl keyword monitor", "after"),
                           (f"systemctl --user stop {USERS}", "after"), ("systemd-run", "before"), ("systemd-run", "after")):
            for then in ("off", "on") if call == "systemd-run" else ("off",):
                with self.subTest(at=call, when=when, then=then):
                    self.home.reset()
                    self.home.set(units={USERS: True})
                    self.hold(call, when)
                    self.assertEqual(self.interrupt(signal.SIGKILL, "on").returncode, 137)
                    self.assertIn("TV", self.home.monitors())
                    if then == "on":
                        self.ok("on", out=EXTENDED)
                    self.ok("off", out=OFF)
                    self.untouched(units={USERS: True})
                    self.assertEqual(self.home.files(), {})

    def test_killed_outright_in_the_undo(self):
        # The user's own Sunshine isn't running again yet: that's still noted
        for when in ("before", "after"):
            with self.subTest(when=when):
                self.home.reset()
                self.home.set(units={USERS: True}, run_fails=True)
                self.hold(f"systemctl --user start {USERS}", when)
                self.assertEqual(self.interrupt(signal.SIGKILL, "on").returncode, 137)
                self.assertEqual(self.home.files(), {"user-sunshine": USERS + "\n"})
                self.ok("off", out=OFF)
                self.untouched(units={USERS: True})
                self.assertEqual(self.home.files(), {})

    def test_the_users_own_wont_start_again(self):
        self.home.set(units={USERS: True}, run_fails=True, start_fails=[USERS])
        wont = f"tv-screen: couldn't start {USERS} again\n"
        self.fails("on", err=NO_SUNSHINE + undoing(MONITORS, SOUND, OURS) + wont)
        self.untouched(units={USERS: False})
        self.assertEqual(self.home.files(), {"user-sunshine": USERS + "\n"})
        self.ok("off", out=OFF, err=wont)
        self.home.set(start_fails=[])
        self.ok("off", out=OFF)   # the first that can does it
        self.untouched(units={USERS: True})
        self.assertEqual(self.home.files(), {})

    def test_sunshine_ends_as_it_starts(self):
        for dies in ("gone", "restarting"):
            with self.subTest(dies=dies):
                self.home.reset()
                self.home.set(units={USERS: True}, dies=[dies])
                self.fails("on", err=DIED + undoing(MONITORS, SOUND, OURS))
                self.untouched(units={USERS: True})
                self.assertEqual(self.home.files(), {})
                # Over a stream: that one is back, or, when it ends too, all is off
                self.ok("on", out=EXTENDED)
                conf, files = self.home.state()["run"]["text"], self.home.files()
                self.home.set(dies=[dies])
                self.fails("mirror", err=DIED + undoing(EARLIER, SOUND))
                self.assertEqual((self.home.state()["run"]["text"], self.home.files()), (conf, files))
                self.assertTrue(self.home.sunshine_runs())
                self.home.set(dies=[dies, dies])
                self.fails("mirror", err=DIED + undoing(EARLIER, SOUND) + GONE)
                self.untouched(units={USERS: True})
                self.assertEqual(self.home.files(), {})

    def test_sunshine_takes_long_to_stop(self):
        self.ok("on", out=EXTENDED)
        self.hold(STOP, "before", seconds=7)
        self.ok("off", out=OFF)
        self.untouched()

    def test_what_it_writes_is_the_users_alone(self):
        # The user's own settings of Sunshine are in its conf, from which an earlier Beam's had looser modes
        conf = self.home.sunshine_dir / "tv-screen.conf"
        conf.write_text("")
        conf.chmod(0o644)
        self.home.set(units={USERS: True})
        self.ok("on", out=EXTENDED)
        notes = list(self.home.runtime.iterdir())
        self.assertEqual({p.name for p in notes}, {"audio", "layout", "output", "prev-sink", "stream-output", "sunshine.conf.running",
                                                  "user-sunshine"})
        for p in (conf, *notes):
            self.assertEqual(p.stat().st_mode & 0o777, 0o600, p.name)

    def test_the_users_own_log_is_left_alone(self):
        log = self.home.sunshine_dir / "sunshine.log"
        log.write_text("Info: CLIENT CONNECTED\n")
        self.home.set(units={USERS: True})
        self.ok("off", out=OFF)   # nothing of beam's is on
        self.ok("on", out=EXTENDED)
        self.status("screen:  extra screen TV, waiting for Moonlight, audio: tv", active=True, mode="sunshine",
                    layout="extend", output="TV", sunshine=True)
        self.home.connect()
        self.ok("off", out=OFF)
        self.ok("on", out=EXTENDED)   # and the last stream's says nothing of this one
        self.status("screen:  extra screen TV, waiting for Moonlight, audio: tv", active=True, mode="sunshine",
                    layout="extend", output="TV", sunshine=True)
        self.ok("off", out=OFF)
        self.assertEqual(log.read_text(), "Info: CLIENT CONNECTED\n")

    def test_a_monitor_called_tv_thats_the_users(self):
        # Made by hand (hyprctl output create headless TV), or by a beam whose note was lost
        tv = {**sh.desktop.STATE["monitors"][0], "name": "TV", "focused": False}
        mons = [*sh.desktop.STATE["monitors"], tv]
        self.home.set(monitors=mons)
        there = ("tv-screen: there's a monitor called TV already that beam screen has no note of making; if you don't need it, "
                 "remove it and try again: hyprctl output remove TV\n")
        self.status("screen:  off")
        self.fails("on", err=there + undoing())
        self.fails("toggle", err=there + undoing())
        self.fails("headless", err=there + undoing(failed="couldn't add the virtual screen"))
        self.ok("mirror", out=MIRRORED)   # this needs none
        self.ok("off", out=OFF)
        self.untouched(monitors=mons)
        self.home.set(monitors=mons[:1])   # as it says
        self.ok("on", out=EXTENDED)

    def test_toggle_keeps_the_choice_of_sound(self):
        self.ok("audio", "local", out="audio routed to local speakers\n")
        self.ok("toggle", out=EXTENDED.replace("audio: tv", "audio: local"))
        self.assertEqual(self.home.conf()["stream_audio"], "disabled")

    def test_stopped_before_the_monitors_name_is_known(self):
        # Hyprland named it itself: it's the one that wasn't there before
        self.home.set(create="HEADLESS-2")
        self.hold("hyprctl output create")
        self.interrupt(signal.SIGTERM, "on")
        self.untouched()

    def test_off_finishes_whatever_the_signal(self):
        # And says what there's still to put back then
        rest = [SOUND, MONITORS, OURS]
        for call, left in ((STOP, rest), (f"pactl set-default-sink {SPEAKERS}", rest), ("pactl unload-module", rest),
                           (REMOVE, rest[1:]), (f"systemctl --user start {USERS}", rest[2:])):
            said = undoing(*left, failed="turning the wireless screen off first")
            for when in ("before", "after"):
                with self.subTest(at=call, when=when):
                    self.home.reset()
                    self.home.set(units={USERS: True})
                    self.ok("on", out=EXTENDED)
                    self.home.connect()
                    self.hold(call, when)
                    p = self.interrupt(signal.SIGTERM, "off")
                    self.assertEqual((p.returncode, p.stdout, p.stderr), (143, OFF, said))
                    self.untouched(units={USERS: True})
                    self.assertEqual(self.home.files(), {})

    def test_off_killed_and_run_again(self):
        for call in (STOP, f"pactl set-default-sink {SPEAKERS}", "pactl unload-module", REMOVE, f"systemctl --user start {USERS}"):
            for sig in (signal.SIGTERM, signal.SIGKILL):
                with self.subTest(at=call, signal=sig.name):
                    self.home.reset()
                    self.home.set(units={USERS: True})
                    self.ok("on", out=EXTENDED)
                    self.home.connect()
                    self.hold(call)
                    self.assertEqual(self.interrupt(sig, "off").returncode, 128 + sig)
                    self.ok("off", out=OFF)
                    self.untouched(units={USERS: True})
                    self.assertEqual(self.home.files(), {})

    def test_sunshine_died_by_itself(self):
        self.ok("on", out=EXTENDED)
        self.home.connect()
        self.home.set(units={})
        self.status("screen:  virtual monitor TV only (not streaming)", active=True, mode="headless", output="TV")
        self.ok("off", out=OFF)
        self.untouched()


class OldAndNew(ScreenTestCase):
    """An update while the screen is on: what the bash tv-screen of 0.7 started, this stops, and
    the other way round."""

    def old(self, *args, out):
        p = self.home.run("tv-screen-old", *args)
        self.assertEqual((p.returncode, p.stdout, p.stderr.replace(sh.desktop.RUNNING + "\n", "")), (0, out, ""), args)

    def new(self, *args, out):
        self.ok(*args, out=out)

    def test_each_stops_the_others(self):
        waiting = "screen:  {}, waiting for Moonlight, audio: {}\n"
        for start_it, other in ((self.old, self.new), (self.new, self.old)):
            for args, out, line in ((["on"], EXTENDED, waiting.format("extra screen TV", "tv")),
                                    (["mirror", "--no-audio"], MIRRORED.replace("tv\n", "local\n"),
                                     waiting.format("mirroring eDP-1", "local")),
                                    (["headless"], HEADLESS, "screen:  virtual monitor TV only (not streaming)\n")):
                with self.subTest(first=start_it.__name__, args=args):
                    self.home.reset()
                    self.home.set(units={USERS: True})
                    start_it(*args, out=out)
                    files, conf = self.home.files(), (self.home.state()["run"] or {}).get("text")
                    other("status", out=line)
                    self.home.connect()
                    other("off", out=OFF)
                    self.untouched(units={USERS: True})
                    self.assertEqual(self.home.files(), {})
                    # Both write the same down, and give Sunshine the same settings
                    self.home.reset()
                    self.home.set(units={USERS: True})
                    other(*args, out=out)
                    again = (self.home.state()["run"] or {}).get("text")
                    logs = {"sunshine.log": "a log", "tv-screen.log": "a log"}   # but for the log, which is its own now
                    for log, same in logs.items():
                        conf, again = (t and t.replace(log, same) for t in (conf, again))
                        files = {k: v.replace(log, same) for k, v in files.items()}
                    self.assertEqual(({k: v.replace("sunshine.log", "a log").replace("tv-screen.log", "a log")
                                       for k, v in self.home.files().items()}, again), (files, conf))

    def test_each_goes_on_with_the_others(self):
        for first, second in ((self.old, self.new),):   # (the old one doesn't see in the new one's log who's connected)
            with self.subTest(first=first.__name__):
                self.home.reset()
                first("on", out=EXTENDED)
                self.home.connect()
                self.home.acts()
                second("on", out=EXTENDED)
                self.assertEqual(self.home.acts(), [RULE])   # the stream goes on
                second("audio", "local", out="audio routed to local speakers\n")
                first("audio", out=f"audio routed to TV ({TV_SINK})\n")
                second("toggle", out=OFF)
                self.untouched()


class RuntimeFolder(ScreenTestCase):
    """Where it keeps what off acts on: this user's alone, or it doesn't run."""

    def refused(self, why, path=None):
        path = path or self.home.runtime
        for args in (["on"], ["status"], ["off"]):
            self.fails(*args, err=f"tv-screen: won't use {path}: {why}. Remove it, or set XDG_RUNTIME_DIR.\n")
        self.assertEqual(self.home.lines("runs"), [])

    def test_a_link(self):
        elsewhere = self.home.root / "elsewhere"
        elsewhere.mkdir(mode=0o700)
        self.home.runtime.symlink_to(elsewhere)
        self.addCleanup(self.home.runtime.unlink)
        self.refused("it isn't a folder of yours")

    def test_a_file(self):
        self.home.runtime.write_text("")
        self.addCleanup(self.home.runtime.unlink)
        self.refused("it isn't a folder of yours")

    def test_one_others_can_write_to(self):
        self.home.runtime.mkdir()
        for mode in (0o770, 0o702):
            self.home.runtime.chmod(mode)
            self.refused("other users can write to it")

    def test_one_others_can_read(self):
        self.home.runtime.mkdir()
        self.home.runtime.chmod(0o755)
        self.ok("status", out="screen:  off\n")
        self.assertEqual(stat.S_IMODE(self.home.runtime.stat().st_mode), 0o700)   # put right

    def test_help_needs_it_too(self):
        self.home.runtime.write_text("")
        self.addCleanup(self.home.runtime.unlink)
        self.fails("help", err=f"tv-screen: won't use {self.home.runtime}: it isn't a folder of yours. Remove it, or set "
                               "XDG_RUNTIME_DIR.\n")


class Pages(ScreenTestCase):
    """beam screen pair --web: Sunshine's own page; and that setup and pair are screensetup.py's
    (tests/test_screensetup.py) until #216's D3."""

    def test_setup_and_pair_are_pythons(self):
        self.home.script("python3", f'case $2 in *screensetup.py) echo "$@" ;; *) exec "{sys.executable}" "$@" ;; esac')
        self.addCleanup(lambda: ((self.home.bin / "python3").unlink(), (self.home.bin / "python3").symlink_to(sys.executable)))
        for word in ("setup", "pair"):
            for name in ("tv-screen", "beam"):
                p = self.screen(word, name=name)
                self.assertEqual((p.returncode, p.stderr), (0, ""), (word, name))
                self.assertRegex(p.stdout, rf"\A-B /.*/share/beam/screensetup\.py {word}\n\Z")

    def test_the_page(self):
        self.ok("pair", "--web", out="opened https://localhost:47990 (accept the self-signed certificate to pair Moonlight)\n")
        lg.wait_for(lambda: self.home.lines("acts"), 20, "the browser")   # it doesn't wait for it
        self.assertEqual(self.home.acts(), ["xdg-open https://localhost:47990"])

    def test_the_page_over_ssh(self):
        # The browser needs the session's display: its socket in the runtime folder says which
        (self.home.run_dir / "wayland-0.lock").write_text("")
        self.addCleanup((self.home.run_dir / "wayland-0.lock").unlink)
        sh.unix_socket(self, self.home.run_dir / "wayland-7")
        self.addCleanup((self.home.run_dir / "wayland-7").unlink)
        self.ok("pair", "--web", out="opened https://localhost:47990 (accept the self-signed certificate to pair Moonlight)\n")
        lg.wait_for(lambda: self.home.lines("acts"), 20, "the browser")
        self.assertEqual(self.home.state()["wayland"], "wayland-7")


@unittest.skipIf(sh.LINUX, "what beam screen says off Linux")
class OffLinux(unittest.TestCase):
    def test_it_needs_linux(self):
        home = ScreenHome()
        self.addCleanup(home.cleanup)
        p = home.run("beam", "screen", "on")
        self.assertEqual((p.returncode, p.stdout, p.stderr),
                         (1, "", "beam: beam screen needs Linux (Hyprland, Sunshine and Moonlight)\n"))


if __name__ == "__main__":
    unittest.main()
