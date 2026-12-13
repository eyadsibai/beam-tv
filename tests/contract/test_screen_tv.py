"""beam screen's contract, the TV's half (#216): waking the TV, opening Moonlight on it into
the stream, and putting back what it showed. The desktop's half is in test_screen.py, and
screen_harness.py says how both are kept off this computer's own desktop.

The TVs are the simulators beam's other contract tests use, and what's checked is what they
got, not how beam screen asked: an LG TV's (tests/sim/lgtv_sim.py, here with Moonlight on it)
and an Android TV's (core/cmd/atv-sim, and the stub adb), both through their drivers.
"""
import contextlib
import os
import shutil
import signal
import subprocess
import sys
import threading
import time
import unittest
from unittest import mock

os.environ["BEAM_NO_DISCOVERY"] = "1"   # no test looks for a TV on the LAN (CONTRIBUTING.md)
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import androidtv_harness as atv  # noqa: E402
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
import screen_harness as sh  # noqa: E402
from screen_harness import APP_ID, UUID, Moonlight, ScreenHome, ScreenTestCase  # noqa: E402

EXTENDED = "TV is an extra screen: TV (3840x2160, scale 2) beside your display, audio: tv\n"
MIRRORED = "mirroring eDP-1 (2560x1600) to the TV, audio: tv\n"
OFF = "wireless screen off\n"
UNANSWERED = "tv-screen: couldn't put back what the TV showed: no answer in time (beam screen off tries again)\n"
STREAMING = "streaming to the TV\n"
NOT_CONNECTED = ("Moonlight opened on the TV but hasn't connected yet; if it shows Offline, check the firewall "
                 "(beam firewall)\n")


class TVTestCase(ScreenTestCase):
    APP = ""   # Moonlight's, on this kind of TV

    def paired(self):
        """Sunshine has an ID, which it makes as it first runs: Moonlight can be told which computer."""
        (self.home.sunshine_dir / "sunshine_state.json").write_text(f'{{"root": {{"uniqueid": "{UUID}"}}}}')


    def wont(self, app):
        return f"tv-screen: couldn't put back what the TV showed: it won't open {app}, so it's on its Home screen\n"

    def off_that_isnt_answered(self, again=""):
        """off, with a TV that stops answering once it has said what it shows: the computer's part is done, what it
        showed stays noted, and it's said. Then what the next off prints, with a TV that answers."""
        with self.frozen():
            self.ok("off", out=OFF, err=UNANSWERED)
        self.untouched()
        self.assertEqual(sorted(self.home.files()), ["tv-app", "tv-closed"])
        self.ok("off", out=OFF, err=again)
        self.assertEqual(self.home.files(), {})

    def off_after_another_app(self, other, on):
        """off isn't answered; then the user opens another app, and turns the screen on (it prints on) and off."""
        with self.frozen():
            self.ok("off", out=OFF, err=UNANSWERED)
        self.sim.set(app=other)
        self.ok("on", out=on)
        self.assertEqual(self.home.files()["tv-app"], other + "\n")
        self.assertNotIn("tv-closed", self.home.files())
        self.ok("off", out=OFF)
        self.assertEqual((self.sim.state()["app"], self.home.files()), (other, {}))

    def off_with_a_silent_tv(self, then):
        """off, with a TV that says nothing from the start: told while Moonlight is connected, and the next off
        goes back to then. If it isn't connected (the user turned the TV off), nothing is told or kept."""
        with self.silent():
            self.ok("off", out=OFF, err=UNANSWERED)
        self.untouched()
        self.assertEqual(sorted(self.home.files()), ["tv-app", "tv-closed"])
        self.ok("off", out=OFF)
        self.assertEqual((self.sim.state()["app"], self.home.files()), (then, {}))

    def off_with_a_tv_turned_off(self):
        self.home.connect(False)
        with self.silent():
            self.ok("off", out=OFF)
        self.untouched()
        self.assertEqual(self.home.files(), {})


class LG(TVTestCase):
    """An LG TV, with Moonlight's webOS port."""

    APP = "com.limelight.webos"
    LAUNCH = {"id": APP, "params": {"host_uuid": UUID, "host_app_id": APP_ID}}

    @classmethod
    def setUpClass(cls):
        cls.ready()
        with mock.patch.object(lg, "SIM", lg.ROOT / "tests" / "sim" / "lgtv_moonlight_sim.py"):
            try:
                cls.sim = lg.Sim()
            except RuntimeError as e:
                lg.skip_or_fail(str(e))
        cls.addClassCleanup(cls.sim.stop)
        cls.sim.reset()
        cls.home = ScreenHome()
        cls.addClassCleanup(cls.home.cleanup)
        cls.home.env.update(no_proxy=cls.sim.host, NO_PROXY=cls.sim.host)
        cls.config = f'BEAM_TV=living\nBEAM_TV_living="lg {cls.sim.host}"\n'   # no MAC: nothing sends a wake packet
        cls.home.config.write_text(cls.config)
        p = cls.home.run("beam", "pair")
        if p.returncode:
            raise AssertionError(f"pairing: {p.returncode} {p.stdout!r} {p.stderr!r}")

    def setUp(self):
        self.sim.reset()
        self.sim.set(app="netflix")
        self.home.reset(self.config)

    def moonlight(self):
        return Moonlight(self.home, lambda: self.sim.state()["app"] == self.APP)

    def launches(self):
        return self.sim.state()["launches"]

    def test_into_the_stream_and_back(self):
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
            self.assertEqual(self.launches(), [self.LAUNCH])
            self.assertEqual(self.home.files()["tv-app"], "netflix\n")
            # Already streaming: nothing is asked of the TV again
            self.ok("on", out=EXTENDED + "Moonlight is already streaming\n")
            self.assertEqual(self.launches(), [self.LAUNCH])
            self.ok("off", out=OFF)
        st = self.sim.state()
        self.assertEqual((st["app"], st["launches"][1:]), ("netflix", [{"id": "netflix", "params": None}]))
        self.assertNotIn(self.APP, st["running"])
        self.untouched()
        self.assertEqual(self.home.files(), {})

    def test_switching_the_layout_remembers_what_was_on(self):
        # Moonlight is closed and opened again for the new Sunshine: the Home screen between the
        # two isn't what the TV showed before
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
            self.ok("mirror", out=MIRRORED + STREAMING)
            self.assertEqual(self.launches(), [self.LAUNCH] * 2)
            self.assertEqual(self.home.files()["tv-app"], "netflix\n")
            self.ok("off", out=OFF)
        self.assertEqual(self.sim.state()["app"], "netflix")

    def test_a_switch_that_fails_opens_moonlight_again(self):
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
            self.home.set(run_fails=1)
            self.fails("mirror", err=f"tv-screen: couldn't start Sunshine: {sh.desktop.RUN_FAILED}\n"
                                     "tv-screen: couldn't start the wireless screen; putting back the screen from before and the sound\n"
                                     "tv-screen: the screen from before is on again; opening Moonlight on the TV again\n", out=STREAMING)
            self.ok("off", out=OFF)
        self.assertEqual(self.sim.state()["app"], "netflix")

    def test_a_switch_thats_stopped_says_moonlight_was_closed(self):
        # The terminal is wanted back, and the TV may take a while
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
            self.hold("systemd-run", "before")
            p = self.interrupt(signal.SIGTERM, "mirror")
            self.assertEqual((p.returncode, p.stdout, p.stderr), (
                143, "", "tv-screen: couldn't start the wireless screen; putting back the screen from before and the sound\n"
                "tv-screen: the screen from before is on again, but Moonlight was closed on the TV: beam screen on opens it\n"))
            self.assertEqual(self.sim.state()["app"], "netflix")   # not the Home screen
            self.ok("on", out=EXTENDED + STREAMING)

    def test_stopped_with_a_tv_that_stopped_answering(self):
        # It takes the connection and says nothing (its program is stopped): the terminal is back
        # after 5 s, and the next off puts the app back
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
            self.hold("systemd-run", "before")
            p = self.home.popen("tv-screen", "mirror")
            self.addCleanup(harness.stop_group, p)
            lg.wait_for(lambda: (self.home.desktop_dir / "hanging").exists(), 60, "the desktop's part")
        group = os.getpgid(self.sim.proc.pid)
        os.killpg(group, signal.SIGSTOP)
        try:
            began = time.monotonic()
            os.killpg(p.pid, signal.SIGTERM)
            _, err = p.communicate(timeout=60)
            took = time.monotonic() - began
        finally:
            os.killpg(group, signal.SIGCONT)
        self.assertEqual(p.returncode, -signal.SIGTERM)
        self.assertIn("tv-screen: couldn't put back what the TV showed: no answer in time (beam screen off tries again)\n", err)
        self.assertLess(took, 12)   # one connection to the TV took 14 s
        self.ok("off", out=OFF)
        self.assertEqual(self.sim.state()["app"], "netflix")
        self.assertEqual(self.home.files(), {})

    @contextlib.contextmanager
    def frozen(self):
        self.sim.set(unanswered=["ssap://system.launcher/close", "ssap://system.launcher/launch"])
        yield
        self.sim.set(unanswered=[])

    @contextlib.contextmanager
    def silent(self):
        self.sim.set(stall_handshakes=1000)
        yield
        self.sim.set(stall_handshakes=0)

    def test_another_app_after_a_tv_that_stopped_answering(self):
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
            self.off_after_another_app("cdp-30", on=EXTENDED + STREAMING)

    def test_off_with_a_tv_that_says_nothing(self):
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
            self.off_with_a_silent_tv("netflix")

    def test_off_with_a_tv_that_was_turned_off(self):
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
        self.off_with_a_tv_turned_off()

    def test_off_with_a_tv_that_stops_answering(self):
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
            self.off_that_isnt_answered()
        self.assertEqual(self.sim.state()["app"], "netflix")

    def test_off_with_an_app_the_tv_wont_open(self):
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
            self.sim.set(errors={"ssap://system.launcher/launch": "404 no such app"})
            self.ok("off", out=OFF, err=self.wont("netflix"))
            self.untouched()
            self.assertEqual((self.sim.state()["app"], self.home.files()), (lg.HOME_APP, {}))
            self.ok("off", out=OFF)   # it isn't tried again

    def test_off_while_it_waits_for_moonlight(self):
        # The desktop's part is done by then, so off doesn't wait; the on ends without a word
        self.paired()
        self.sim.set(power="off")
        p = self.home.popen("tv-screen", "on", env={"BEAM_TEST_SCREEN_PACE": "1"})   # it waits 35 s for the TV
        self.addCleanup(harness.stop_group, p)
        self.assertEqual([p.stdout.readline(), p.stdout.readline()], [EXTENDED, "waiting for the TV...\n"])
        self.ok("off", out=OFF)
        self.assertEqual((p.communicate(timeout=60), p.returncode), (("", ""), 0))
        self.assertNotEqual(self.sim.state()["app"], self.APP)   # nothing is left open on the TV
        self.untouched()

    def test_off_while_audio_tv_waits_for_moonlight(self):
        self.paired()
        self.sim.set(power="off")
        self.screen("on", "--no-audio")
        p = self.home.popen("tv-screen", "audio", "tv", env={"BEAM_TEST_SCREEN_PACE": "1"})
        self.addCleanup(harness.stop_group, p)
        self.assertEqual(p.stdout.readline(), "waiting for the TV...\n")
        self.ok("off", out=OFF)   # (it would say that it waits)
        p.communicate(timeout=60)
        self.assertEqual(p.returncode, 0)
        self.untouched()

    def test_the_id_where_an_older_sunshine_keeps_it(self):
        (self.home.sunshine_dir / "sunshine_state.json").write_text(f'{{"uniqueid": "{UUID}"}}')
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
        self.assertEqual(self.launches(), [self.LAUNCH])

    def test_moonlight_left_open_is_started_again(self):
        # On its "Offline" page since the last stream, say: it reads where to go only as it starts
        self.paired()
        self.sim.set(app=self.APP)
        self.ok("on", out=EXTENDED + NOT_CONNECTED)
        self.assertEqual(self.launches(), [self.LAUNCH])
        self.assertNotIn("tv-app", self.home.files())   # not something to go back to
        self.ok("off", out=OFF)
        self.assertEqual(self.sim.state()["app"], lg.HOME_APP)

    def test_off_leaves_another_app_alone(self):
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
            self.sim.set(app="cdp-30")   # someone opened Plex since
            self.ok("off", out=OFF)
        self.assertEqual((self.sim.state()["app"], self.launches()), ("cdp-30", [self.LAUNCH]))
        self.untouched()

    def test_never_paired(self):
        self.ok("on", out=EXTENDED + "Moonlight opened on the TV; pair it once (beam screen pair) and it will connect by "
                                     "itself after that\n")
        self.assertEqual(self.launches(), [{"id": self.APP, "params": None}])

    def test_moonlight_isnt_installed(self):
        self.paired()
        self.sim.set(errors={"ssap://system.launcher/launch": "404 no such app"})
        self.ok("on", out=EXTENDED + "Install Moonlight on the TV with 'beam devmode gui', then pair once: beam screen pair "
                                     "(beam screen setup checks it all)\n")
        self.assertTrue(self.home.sunshine_runs())   # the rest is on: off is the way back
        self.sim.set(errors={})
        self.ok("off", out=OFF)
        self.untouched()

    def test_sunshine_isnt_listening(self):
        self.paired()
        self.home.set(listening=False)
        self.ok("on", out=EXTENDED + NOT_CONNECTED,
                err="tv-screen: Sunshine isn't listening yet (see: journalctl --user -u tv-sunshine)\n")
        self.assertEqual(self.launches(), [self.LAUNCH])   # opened all the same

    def test_the_sound_once_connected(self):
        self.paired()
        with self.moonlight():
            self.ok("on", "--no-audio", out=EXTENDED.replace("tv\n", "local\n") + STREAMING)
            # The stream has no sound: Sunshine starts again with it, and Moonlight too
            self.ok("audio", "tv", out=STREAMING + "audio routed to TV\n")
        self.assertEqual(self.launches(), [self.LAUNCH] * 2)
        self.assertEqual(self.home.state()["default_sink"], "sink-sunshine-stereo")

    def asleep(self, power):
        """on, with the TV in that state until a moment after it says it waits for it."""
        self.paired()
        self.sim.set(quick_start=True, power=power)
        with self.moonlight():
            p = self.home.popen("tv-screen", "on")
            self.addCleanup(harness.stop_group, p)
            first = [p.stdout.readline(), p.stdout.readline()]
            self.sim.set(power="Active")
            out, err = p.communicate(timeout=60)
        self.assertEqual((p.returncode, first, out, err), (0, [EXTENDED, "waiting for the TV...\n"], STREAMING, ""))
        self.assertEqual(self.launches(), [self.LAUNCH])

    def test_a_tv_in_standby(self):
        self.asleep("Active Standby")

    def test_a_tv_thats_off(self):
        self.asleep("off")

    def test_a_tv_that_never_answers(self):
        # It waits a while (35 seconds; here a tenth), then goes on as if it were there
        self.paired()
        self.sim.set(power="off")
        p = self.screen("on")
        self.assertEqual(p.stdout, EXTENDED + "waiting for the TV...\nInstall Moonlight on the TV with 'beam devmode gui', then "
                                              "pair once: beam screen pair (beam screen setup checks it all)\n")
        self.assertEqual((p.returncode, p.stderr), (0, "tv-screen: TV didn't answer yet; trying anyway\n"))
        self.ok("off", out=OFF)   # and off isn't held up by it
        self.untouched()

    def test_stopped_while_it_waits_for_moonlight(self):
        # Sunshine runs by then, so nothing is undone: off is the way back
        self.paired()
        p = self.home.popen("tv-screen", "on", env={"BEAM_TEST_SCREEN_PACE": "1"})   # for 20 s
        self.addCleanup(harness.stop_group, p)
        lg.wait_for(lambda: self.sim.state()["app"] == self.APP, 60, "Moonlight")
        p.terminate()
        self.assertEqual((p.communicate(timeout=60), p.returncode), ((EXTENDED, ""), -signal.SIGTERM))
        self.status("screen:  extra screen TV, waiting for Moonlight, audio: tv", active=True, mode="sunshine",
                    layout="extend", output="TV", sunshine=True)
        self.ok("off", out=OFF)
        self.assertEqual(self.sim.state()["app"], "netflix")
        self.untouched()


class AndroidHome(ScreenHome):
    """A home whose TV is the Android TV simulator, with beam-core and the stub adb."""

    line = atv.BeamHome.line
    adb = atv.BeamHome.adb
    adb_calls = atv.BeamHome.adb_calls
    adb_reset = atv.BeamHome.adb_reset

    def __init__(self, sim):
        super().__init__()
        self.sim = sim
        self.adb_dir = self.root / "adb"
        self.adb_reset()
        self.env.update(ADB_STUB=str(self.adb_dir), no_proxy=sim.host, NO_PROXY=sim.host)

    def tv(self, adb=False):
        return f'BEAM_TV=living\nBEAM_TV_living="{self.line(mac=None, adb=adb)}"\n'


class Pairing:
    """The home as androidtv_harness's pair_with_code wants it."""

    def __init__(self, home):
        self.home = home

    def popen(self, *args, impl=None, env=None, **kw):
        return subprocess.Popen(self.home.argv("beam", *args), env=self.home.full_env(env), cwd=self.home.root, **kw)


class AndroidTV(TVTestCase):
    """An Android TV, with Moonlight from Google Play. With network debugging (adb) it opens
    straight into the stream; without, it opens and you pick the computer."""

    APP = "com.limelight"
    PREV = "com.netflix.ninja"
    PICK = "Moonlight opened on the TV: pick this computer, then Desktop (the first time: beam screen pair).\n"
    SET_UP = "With network debugging (beam tv adb setup) it goes straight into the stream.\n"
    UNREACHED = "tv-screen: couldn't reach Moonlight over the TV's network debugging: "
    INTO = (f"am start -n com.limelight/.ShortcutTrampoline --es UUID {UUID} --es AppId {APP_ID} --es AppName Desktop")
    STOP = "am force-stop com.limelight"

    @classmethod
    def setUpClass(cls):
        cls.ready()
        cls.sim = atv.sim()
        cls.sim.reset()
        cls.home = AndroidHome(cls.sim)
        cls.addClassCleanup(cls.home.cleanup)
        assert not shutil.which("androidtv", path=cls.home.env["PATH"])   # beam-core does it all (the Python one is gone)
        cls.home.config.write_text(cls.home.tv())
        p = atv.BeamTestCase.pair_with_code.__func__(cls, Pairing(cls.home), "tv", "pair")
        if p.returncode:
            raise AssertionError(f"pairing: {p.returncode} {p.stdout!r} {p.stderr!r}")

    def tv(self, adb, app=PREV):
        self.sim.reset()
        self.sim.set(app=app)
        self.home.reset(self.home.tv(adb))
        self.home.adb_reset()
        if adb:
            self.home.adb(devstate="device", serial=f"{self.sim.host}:5555", installed="1")

    def setUp(self):
        self.tv(adb=False)

    def shell(self):
        """What adb ran on the TV."""
        return [" ".join(a[3:]) for a in self.home.adb_calls() if a[0] == "-s" and a[2] == "shell"]

    def moonlight(self):
        """The simulator doesn't hear of what adb opens and stops, so it's told here."""
        showing = [False]

        def there():
            last = [c for c in self.shell() if c in (self.INTO, self.STOP)][-1:]
            if (last == [self.INTO]) != showing[0]:
                showing[0] = not showing[0]
                self.sim.set(app=self.APP if showing[0] else atv.LAUNCHER)
            return showing[0]
        return Moonlight(self.home, there)

    def test_into_the_stream_and_back(self):
        self.tv(adb=True)
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
            self.assertEqual(self.home.files()["tv-app"], self.PREV + "\n")
            # (it's stopped first: it reads where to go only as it starts)
            self.assertEqual([c for c in self.shell() if c.startswith("am ")], [self.STOP, self.INTO])
            self.ok("off", out=OFF)
        self.assertEqual([c for c in self.shell() if c.startswith("am ")][2], self.STOP)
        st = self.sim.state()
        self.assertEqual((st["app"], st["launches"]), (self.PREV, [f"market://launch?id={self.PREV}"]))
        self.untouched()

    def test_without_adb_you_pick_the_computer(self):
        self.paired()
        self.ok("on", out=EXTENDED + "Moonlight opened on the TV: pick this computer, then Desktop (the first time: beam screen "
                                     "pair).\nWith network debugging (beam tv adb setup) it goes straight into the stream.\n")
        st = self.sim.state()
        self.assertEqual((st["app"], st["launches"]), (self.APP, [f"market://launch?id={self.APP}"]))
        self.ok("off", out=OFF)
        self.assertEqual(self.sim.state()["app"], self.PREV)
        self.untouched()

    def test_nothing_to_go_back_to(self):
        self.sim.set(app=self.APP)
        self.ok("off", out=OFF)
        self.assertEqual(self.sim.keys(), ["HOME"])

    def test_moonlight_isnt_installed(self):
        self.tv(adb=True)
        self.home.adb(installed=None)
        self.ok("on", out=EXTENDED + "androidtv: Moonlight isn't installed on the TV; install it from Google Play (Moonlight Game "
                                     "Streaming)\nInstall Moonlight on the TV from Google Play (Moonlight Game Streaming), then "
                                     "pair once: beam screen pair\n")
        self.assertTrue(self.home.sunshine_runs())

    def test_a_tv_in_standby_is_woken(self):
        self.sim.set(power="standby")
        self.ok("on", out=EXTENDED + "waiting for the TV...\nMoonlight opened on the TV: pick this computer, then Desktop (the first "
                                     "time: beam screen pair).\nWith network debugging (beam tv adb setup) it goes straight into "
                                     "the stream.\n")
        self.assertEqual(self.sim.state()["power"], "on")

    def test_a_title_that_reads_as_standby(self):
        self.tv(adb=True)
        self.paired()
        self.home.adb(position="5", player_state="PLAYING(3)", title="Standby Me",
                      dump_head="  Sessions Stack - have 1 sessions:\n    Player com.netflix.ninja/Player (userId=0)\n")
        self.assertIn("title:   Standby Me", self.home.run("beam", "status").stdout)
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)   # it's on: nothing is waited for

    def test_switching_the_layout_remembers_what_was_on(self):
        self.tv(adb=True)
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
            self.ok("mirror", out=MIRRORED + STREAMING)
            self.assertEqual(self.home.files()["tv-app"], self.PREV + "\n")
            self.ok("off", out=OFF)
        self.assertEqual((self.sim.state()["app"], self.home.files()), (self.PREV, {}))

    def test_a_switch_that_fails_opens_moonlight_again(self):
        self.tv(adb=True)
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
            self.home.set(run_fails=1)
            p = self.screen("mirror")
            self.assertEqual((p.returncode, p.stdout), (1, STREAMING))
            self.assertIn("the screen from before is on again; opening Moonlight on the TV again\n", p.stderr)
            self.ok("off", out=OFF)
        self.assertEqual(self.sim.state()["app"], self.PREV)

    def stopped(self, sig=signal.SIGTERM, freeze=False):
        """A switch, stopped once it has closed Moonlight: what it said, and how long it took."""
        self.tv(adb=True)
        self.paired()
        with self.moonlight():
            self.ok("on", out=EXTENDED + STREAMING)
            self.hold("systemd-run", "before")
            p = self.home.popen("tv-screen", "mirror")
            self.addCleanup(harness.stop_group, p)
            lg.wait_for(lambda: (self.home.desktop_dir / "hanging").exists(), 60, "the desktop's part")
        group = os.getpgid(self.sim.proc.pid)
        if freeze:
            os.killpg(group, signal.SIGSTOP)
        try:
            began = time.monotonic()
            os.killpg(p.pid, sig)
            _, err = p.communicate(timeout=60)
            took = time.monotonic() - began
        finally:
            os.killpg(group, signal.SIGCONT)
        self.assertEqual(p.returncode, -sig)
        return err, took

    def test_a_switch_thats_stopped(self):
        for sig in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP):
            with self.subTest(sig=sig):
                err, _ = self.stopped(sig)
                self.assertIn("Moonlight was closed on the TV: beam screen on opens it\n", err)
                self.assertNotIn("couldn't", err.replace("couldn't start the wireless screen", ""))
                self.assertEqual(self.sim.state()["app"], self.PREV)   # not the Home screen
                self.ok("off", out=OFF)

    def test_stopped_with_a_tv_that_stopped_answering(self):
        err, took = self.stopped(freeze=True)
        self.assertIn("tv-screen: couldn't put back what the TV showed: no answer in time (beam screen off tries again)\n", err)
        self.assertLess(took, 9)   # (connecting alone may take 10 s)
        self.ok("off", out=OFF)
        self.assertEqual((self.sim.state()["app"], self.home.files()), (self.PREV, {}))

    @contextlib.contextmanager
    def frozen(self):
        """The TV answers one more connection, and takes the next ones without a word."""
        before, over = self.sim.state()["connections"], threading.Event()

        def freeze():
            while self.sim.state()["connections"] == before and not over.wait(0.01):
                pass
            self.sim.set(silent=["api"])   # (that connection goes on)
        t = threading.Thread(target=freeze, daemon=True)
        t.start()
        try:
            yield
        finally:
            over.set()
            t.join(20)
            self.sim.set(silent=[])

    def on(self, adb):
        self.tv(adb)
        self.paired()
        self.ok("on", out=EXTENDED + (STREAMING if adb else self.PICK + self.SET_UP))
        self.assertEqual(self.sim.state()["app"], self.APP)

    def test_off_with_a_tv_that_stops_answering(self):
        for adb in (False, True):
            with self.subTest(adb=adb), self.moonlight() if adb else contextlib.nullcontext():
                self.on(adb)
                self.off_that_isnt_answered()
                self.assertEqual(self.sim.state()["app"], self.PREV)

    @contextlib.contextmanager
    def silent(self):
        self.sim.set(silent=["api"])
        yield
        self.sim.set(silent=[])

    def test_another_app_after_a_tv_that_stopped_answering(self):
        for adb in (False, True):
            with self.subTest(adb=adb), self.moonlight() if adb else contextlib.nullcontext():
                self.on(adb)
                self.off_after_another_app("com.hbo.hbonow", on=EXTENDED + (STREAMING if adb else self.PICK + self.SET_UP))

    def test_off_with_a_tv_that_says_nothing(self):
        for adb in (False, True):
            with self.subTest(adb=adb), self.moonlight() if adb else contextlib.nullcontext():
                self.on(adb)
                self.home.connect()
                self.off_with_a_silent_tv(self.PREV)

    def test_off_with_a_tv_that_was_turned_off(self):
        for adb in (False, True):
            with self.subTest(adb=adb):
                with self.moonlight() if adb else contextlib.nullcontext():
                    self.on(adb)
                self.off_with_a_tv_turned_off()

    def test_off_with_an_app_the_tv_wont_open(self):
        for adb in (False, True):
            with self.subTest(adb=adb), self.moonlight() if adb else contextlib.nullcontext():
                self.on(adb)
                self.home.adb(monkey="** No activities found to run, monkey aborted.")
                self.sim.set(refuse_link=1, clear=True)
                self.ok("off", out=OFF, err=self.wont(self.PREV))
                self.untouched()
                self.assertEqual((self.sim.keys(), self.home.files()), (["HOME"], {}))
                self.sim.set(app=atv.LAUNCHER, clear=True)
                self.ok("off", out=OFF)   # it isn't tried again
                self.assertEqual((self.sim.keys(), self.sim.state()["launches"]), ([], []))

    def test_off_while_it_waits_for_moonlight(self):
        self.tv(adb=True)
        self.paired()
        p = self.home.popen("tv-screen", "on", env={"BEAM_TEST_SCREEN_PACE": "1"})   # for 20 s
        self.addCleanup(harness.stop_group, p)
        lg.wait_for(lambda: self.INTO in self.shell(), 60, "Moonlight")
        self.sim.set(app=self.APP)
        q = self.screen("off")   # (the on may not have let go yet)
        self.assertEqual((q.returncode, q.stdout, self.in_its_turn(q.stderr)), (0, OFF, ""))
        self.assertEqual((p.communicate(timeout=60), p.returncode), ((EXTENDED, ""), 0))
        self.assertEqual((self.sim.state()["app"], self.home.files()), (self.PREV, {}))
        self.untouched()

    def test_network_debugging_that_isnt_allowed(self):
        # Set up once, and the TV doesn't know this computer any more: Moonlight opens all the same
        self.tv(adb=True)
        self.paired()
        self.home.adb(devstate="unauthorized", after_connect="unauthorized")
        p = self.screen("on")
        self.assertEqual((p.returncode, p.stdout), (0, EXTENDED + self.PICK))
        self.assertTrue(p.stderr.startswith(self.UNREACHED) and p.stderr.count("\n") == 1, p.stderr)
        self.assertIn("allow", p.stderr.lower())
        self.assertEqual(self.sim.state()["app"], self.APP)
        p = self.screen("off")   # Moonlight can't be closed, but it isn't what the TV shows
        self.assertEqual((p.returncode, p.stdout), (0, OFF))
        self.assertTrue(p.stderr.startswith(self.UNREACHED) and p.stderr.count("\n") == 1, p.stderr)
        self.assertEqual((self.sim.state()["app"], self.home.files()), (self.PREV, {}))

    def test_network_debugging_that_doesnt_answer(self):
        # off has the rest of its work to do: it gives the TV 12 seconds
        self.tv(adb=True, app=self.APP)
        self.home.adb(hang="1")
        began = time.monotonic()
        p = self.screen("off")
        self.assertLess(time.monotonic() - began, 25)
        self.assertEqual((p.returncode, p.stdout), (0, OFF))
        self.assertTrue(p.stderr.startswith(self.UNREACHED), p.stderr)
        self.assertEqual(self.sim.keys(), ["HOME"])

    def test_a_tv_that_never_answers(self):
        self.home.reset('BEAM_TV=living\nBEAM_TV_living="androidtv 127.250.250.250"\n')
        self.paired()
        p = self.screen("on")
        self.assertEqual((p.returncode, p.stderr), (0, "tv-screen: TV didn't answer yet; trying anyway\n"))
        self.assertTrue(p.stdout.startswith(EXTENDED + "waiting for the TV...\nandroidtv: TV at "), p.stdout)
        self.assertNotIn("Install", p.stdout)
        self.ok("off", out=OFF)
        self.untouched()


if __name__ == "__main__":
    unittest.main()
