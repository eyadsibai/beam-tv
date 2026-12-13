"""beam's contract on a Google Cast device: every command beam reaches for `kind chromecast`, as
it is today, so the Go chromecast driver (Go core phase 6, #101) can be held to it byte for byte.

Each test runs the real `beam` (.local/bin/beam, copied into a scratch install with its
share/beam beside it) in a scratch home against the Cast simulator (tests/sim/cast_sim.py), and
checks stdout and stderr byte for byte, the exit code, and what the simulator saw. See
cast_harness.py for how it runs both ways:

  BEAM_IMPL=python (the default)  the bash beam with BEAM_NO_CORE=1, which runs chromecast.py
  BEAM_IMPL=go                    the bash beam with beam-core beside it; the tests check that
                                  chromecast.py didn't run (beam-core's chromecast driver;
                                  before it, they skipped, and HandedBack checked that Go
                                  handed Cast commands back to the bash beam unchanged)

Some of what's pinned here is how chromecast.py behaves today rather than how it should; those
tests say so. Messages carrying a library's words (`(<why>)`) are pinned by their shape.
YouTube stops at the lounge: the simulator hands out a screen id, and the lounge's HTTPS goes
to a proxy that isn't there.
"""
import json
import os
import re
import sys
import unittest

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import harness  # noqa: E402
import speaker_harness  # noqa: E402
from cast_harness import GO, NAME, NOWHERE, CastTestCase  # noqa: E402

VIDEO = "dQw4w9WgXcQ"
MDX = "urn:x-cast:com.google.youtube.mdx"
URL = "http://192.0.2.5:8080/media/a.mp4"
CANT = ("beam: kitchen is a Google Cast device (kind chromecast): beam cast, vol, mute, and beam tv play, pause, "
        "stop, youtube work; '{}' doesn't\n")
BAD_VOLUME = b"chromecast: the volume is a number from 0 to 100, up or down\n"
# The lounge (YouTube's servers) is behind a proxy that isn't there: requests' words follow
LOUNGE_DOWN = re.compile(rb"\Achromecast: the YouTube app didn't take the video \(.+\)\n\Z", re.S)


def status(name=NAME, app="idle", volume="30"):
    return f"tv:      {name}\npower:   Active\napp:     {app}\nvolume:  {volume}\n".encode()


def unreachable(host):
    return f"chromecast: can't reach the Cast device at {host}\n".encode()


def jq(obj):
    """obj as jq prints it (which for these values is json.dumps with an indent of 2)."""
    return (json.dumps(obj, indent=2, ensure_ascii=False) + "\n").encode()


def no_speaker():
    return {"id": "", "kind": "", "host": "", "reachable": False, "volume": None, "muted": False, "playback": ""}


class Status(CastTestCase):
    def test_status(self):
        self.ok("status", out=status())

    def test_an_app_on_it(self):
        self.sim.set(app="CC1AD845")
        self.ok("status", out=status(app="Default Media Receiver"))

    def test_muted(self):
        self.sim.set(volume=45, muted=True)
        self.ok("status", out=status(volume="45 (muted)"))

    def test_no_eureka_shows_the_address(self):
        # No name from eureka_info on 8443 or 8008: the address stands in
        self.sim.set(no_eureka=True)
        self.ok("status", out=status(name=self.sim.host))

    def test_eureka_without_a_name(self):
        # Today: pychromecast's own stand-in name, not the address
        self.sim.set(name="")
        self.ok("status", out=status(name="Unknown Chromecast"))

    def test_eureka_over_http_when_https_doesnt_answer(self):
        # 8443 first; when it fails, plain HTTP on 8008 (each time it's asked: pychromecast asks
        # again for the device's type)
        self.sim.set(no_https_eureka=True)
        self.ok("status", out=status())
        ports = [e["port"] for e in self.sim.state()["eureka"]]
        self.assertEqual(ports[:2], [8443, 8008])
        self.assertEqual(set(ports), {8443, 8008})

    def test_eureka_refusing_the_host_header(self):
        # A 403 is asked again with an empty Host header, which the device takes
        self.sim.set(eureka_403=True)
        self.ok("status", out=status())
        asked = self.sim.state()["eureka"]
        self.assertEqual(asked[0]["host"], f"{self.sim.host}:8443")
        self.assertEqual(asked[-1], {"port": 8443, "host": ""})

    def test_unreachable(self):
        # chromecast.py exits 1; beam status tolerates it, and says nothing more
        self.sim.set(refuse=True)
        self.ok("status", err=unreachable(self.sim.host))
        self.home.tv(NOWHERE)
        self.ok("status", err=unreachable(NOWHERE))

    def test_silent(self):
        # TLS is accepted, then nothing answers: 10 s for the first status, then the same words
        self.sim.set(silent=True)
        self.ok("status", err=unreachable(self.sim.host))

    def test_dropped(self):
        # The device closes the connection after its CONNECT: no status, so not reachable
        self.sim.set(drop_after=1)
        self.ok("status", err=unreachable(self.sim.host))

    def test_status_asks_the_receiver(self):
        self.ok("status", out=status())
        sent = self.sim.sent()
        self.assertEqual(sent[:2], [("tp.connection", "CONNECT", "receiver-0"), ("receiver", "GET_STATUS", "receiver-0")])
        self.assertEqual(self.sim.state()["connections"], 0)   # and lets go
        # Today chromecast.py's status also asks the media namespace, which on an idle device
        # LAUNCHes the Default Media Receiver (pychromecast starts an app for its namespace).
        # Not part of the contract: the Go driver needn't, and shouldn't.

    def json(self, **tv):
        want = {"tv": {"id": "kitchen", "backend": "chromecast", "reachable": True, "power": "Active", "app": "idle",
                       "name": NAME, "app_name": "Idle", "app_builtin": "", "on": True, "screen_off": False,
                       "volume": 30, "muted": False, "sleep_at": None, "sleep_in": None, "playing": None},
                "speaker": no_speaker(), "screen": {}, "setup": {"configured": True},
                "tvs": [{"id": "kitchen", "kind": "chromecast", "host": self.sim.host, "speaker": "", "sonos": "",
                         "current": True, "sleep_at": None, "sleep_in": None}],
                "speakers": [], "scenes": [], "sonos": no_speaker()}
        want["tv"].update(tv)
        return want

    def test_json(self):
        self.ok("status", "--json", out=jq(self.json()))

    def test_json_muted_with_an_app(self):
        self.sim.set(app="CC1AD845", muted=True)
        self.ok("status", "--json", out=jq(self.json(app="Default Media Receiver", app_name="Default Media Receiver",
                                                     muted=True)))

    def test_json_unreachable(self):
        self.sim.set(refuse=True)
        self.ok("status", "--json", out=jq(self.json(reachable=False, power="", app="", name="", app_name="",
                                                     on=False, volume=None)))


class Power(CastTestCase):
    def test_on_when_it_answers(self):
        for args in (("on",), ("tv", "on")):
            with self.subTest(args=args):
                self.ok(*args)

    def test_on_when_it_doesnt(self):
        self.sim.set(refuse=True)
        host = self.sim.host
        for args in (("on",), ("tv", "on")):
            with self.subTest(args=args):
                self.fails(*args, err=unreachable(host) + f"beam: the Chromecast at {host} doesn't answer; is its "
                                                          "TV on?\n".encode())

    def test_off(self):
        for args in (("off",), ("tv", "off")):
            with self.subTest(args=args):
                self.fails(*args, err=CANT.format("off").encode())
        self.assertEqual(self.sim.sent(), [])

    def test_off_in(self):
        for args in (("off", "--in", "5m"), ("tv", "off", "--in", "5m"), ("off", "--in=1h")):
            with self.subTest(args=args):
                self.fails(*args, err=b"beam: kitchen is a Google Cast device, which beam can't turn off\n")


class Sound(CastTestCase):
    def test_volume(self):
        for args in (("vol",), ("volume",), ("tv", "vol")):
            with self.subTest(args=args):
                self.ok(*args, out=b"30\n")
        self.assertNotIn("SET_VOLUME", self.sim.types("receiver"))

    def test_set_volume(self):
        for level, want in (("45", 45), ("0", 0), ("100", 100), ("150", 100)):
            with self.subTest(level=level):
                self.ok("vol", level, out=f"{want}\n".encode())
                self.assertEqual(self.sim.state()["volume"], want)

    def test_steps_of_5(self):
        for arg, want in (("up", 35), ("down", 25)):
            with self.subTest(arg=arg):
                self.sim.reset()
                self.ok("vol", arg, out=f"{want}\n".encode())
                self.assertEqual(self.sim.state()["volume"], want)
                self.assertEqual(self.sim.types("receiver").count("SET_VOLUME"), 1)

    def test_a_step_stops_at_the_ends(self):
        self.sim.set(volume=98)
        self.ok("vol", "up", out=b"100\n")
        self.sim.set(volume=3)
        self.ok("vol", "down", out=b"0\n")

    def test_a_bad_level(self):
        for arg in ("loud", "-5", "5.5", "+"):
            with self.subTest(arg=arg):
                self.fails("vol", arg, code=2, err=BAD_VOLUME)
        self.assertNotIn("SET_VOLUME", self.sim.types("receiver"))

    def test_a_bad_level_is_checked_after_connecting(self):
        # Today: an unreachable device says so first
        self.sim.set(refuse=True)
        self.fails("vol", "loud", err=unreachable(self.sim.host))

    def test_unreachable(self):
        self.sim.set(refuse=True)
        for args in (("vol",), ("vol", "20"), ("mute",), ("unmute",)):
            with self.subTest(args=args):
                self.fails(*args, err=unreachable(self.sim.host))

    def test_mute_and_unmute(self):
        for mute, unmute in ((("mute",), ("unmute",)), (("tv", "mute"), ("tv", "unmute"))):
            with self.subTest(mute=mute):
                self.sim.reset()
                self.ok(*mute)
                self.assertTrue(self.sim.state()["muted"])
                self.ok(*unmute)
                self.assertFalse(self.sim.state()["muted"])
                self.assertEqual(self.sim.state()["volume"], 30)
                self.assertEqual(self.sim.types("receiver").count("SET_VOLUME"), 2)

    def test_a_refused_volume_or_mute(self):
        # A difference on purpose: pychromecast takes any answer as done, a refusal too, so
        # chromecast.py exits 0 (vol printing the level the device still has); the Go driver
        # says it was refused, without the device's reason
        self.sim.set(refuse_volume=True)
        for args, out, what in ((("vol", "45"), b"30\n", "change its volume"), (("vol", "up"), b"30\n", "change its volume"),
                                (("mute",), b"", "mute"), (("unmute",), b"", "unmute")):
            with self.subTest(args=args):
                if GO:
                    self.fails(*args, err=f"chromecast: the Cast device didn't {what} (the device refused it)\n".encode())
                else:
                    self.ok(*args, out=out)
                self.assertEqual((self.sim.state()["volume"], self.sim.state()["muted"]), (30, False))
        self.assertEqual(self.sim.types("receiver").count("SET_VOLUME"), 4)

    def test_tv_volume(self):
        for args, want in ((("tv", "volume"), 30), (("tv", "volume", "45"), 45), (("tv", "vol", "up"), 50)):
            with self.subTest(args=args):
                self.ok(*args, out=f"{want}\n".encode())
                self.assertEqual(self.sim.state()["volume"], want)

    def test_volume_shows_no_mute(self):
        self.sim.set(muted=True)
        self.ok("vol", out=b"30\n")


class Media(CastTestCase):
    def playing(self, state="PLAYING"):
        self.sim.set(playing={"url": URL, "state": state}, clear=True)

    def test_pause_play_and_stop(self):
        for args, before, after in ((("pause",), "PLAYING", "PAUSED"), (("play",), "PAUSED", "PLAYING"),
                                    (("tv", "pause"), "PLAYING", "PAUSED"), (("tv", "play"), "PAUSED", "PLAYING")):
            with self.subTest(args=args):
                self.sim.reset()
                self.playing(before)
                self.ok(*args)
                self.assertEqual(self.sim.state()["media"]["state"], after)
                self.assertIn(args[-1].upper(), self.sim.types("media"))
        for args in (("stop",), ("tv", "stop")):
            with self.subTest(args=args):
                self.sim.reset()
                self.playing()
                self.ok(*args)
                self.assertIsNone(self.sim.state()["media"])
                self.assertIn("STOP", self.sim.types("media"))

    def test_stop_with_nothing_playing(self):
        # A silent success, once it has asked (and waited 3 s for a session)
        self.sim.set(app="CC1AD845", clear=True)
        self.ok("stop")
        self.assertNotIn("STOP", self.sim.types("media"))

    def test_play_or_pause_with_nothing_playing(self):
        # Today: pychromecast's words, after 3 s waiting for a session
        self.sim.set(app="CC1AD845", clear=True)
        for verb in ("play", "pause"):
            with self.subTest(verb=verb):
                self.fails(verb, err=f"chromecast: the Cast device didn't {verb} (Failed to execute {verb}.)\n"
                                     .encode())

    def test_unreachable(self):
        self.sim.set(refuse=True)
        for verb in ("play", "pause", "stop"):
            with self.subTest(verb=verb):
                self.fails(verb, err=unreachable(self.sim.host))


class YouTube(CastTestCase):
    def check_launched(self, launch=True):
        st = self.sim.state()
        self.assertEqual(st["app"], "233637DE")
        self.assertEqual(st["screen_ids"], ["sim-screen-1"])   # the step before the lounge
        self.assertEqual(self.sim.types("receiver").count("LAUNCH"), 1 if launch else 0)
        self.assertEqual(self.sim.types(MDX), ["getMdxSessionStatus"])

    def test_an_id_or_a_link(self):
        for args in (("youtube", VIDEO), ("tv", "youtube", VIDEO), ("youtube", f"https://youtu.be/{VIDEO}?t=42"),
                     ("youtube", f"https://www.youtube.com/watch?v={VIDEO}&list=PL1")):
            with self.subTest(args=args):
                self.sim.reset()
                self.fails(*args, err=LOUNGE_DOWN)
                self.check_launched()

    def test_the_link_on_stdin(self):
        self.fails("youtube", "--stdin", input=f"https://www.youtube.com/watch?v={VIDEO}\n".encode(), err=LOUNGE_DOWN)
        self.check_launched()

    def test_youtube_already_on(self):
        self.sim.set(app="233637DE", clear=True)
        self.fails("youtube", VIDEO, err=LOUNGE_DOWN)
        self.check_launched(launch=False)

    def test_a_bad_link(self):
        for arg in ("notalink", "https://example.com/watch?v=x"):
            with self.subTest(arg=arg):
                self.fails("youtube", arg, code=2, err=b"chromecast: can't find a YouTube video id in the link\n")
        self.assertEqual(self.sim.sent(), [])

    def test_usage(self):
        for args in (("tv", "youtube"), ("tv", "youtube", VIDEO, "extra")):
            with self.subTest(args=args):
                self.fails(*args, err=b"beam: usage: beam tv youtube <url|id>\n")

    def test_no_screen_id(self):
        # The YouTube app never answers getMdxSessionStatus: 10 s, then the lounge without one
        self.sim.set(no_mdx=True)
        self.fails("youtube", VIDEO, err=LOUNGE_DOWN)
        self.assertEqual(self.sim.state()["screen_ids"], [])

    def test_unreachable(self):
        self.sim.set(refuse=True)
        self.fails("youtube", VIDEO, err=unreachable(self.sim.host))


class Cant(CastTestCase):
    def test_what_a_cast_device_cant_do(self):
        for args in (("key", "up"), ("app", "netflix"), ("input",), ("input", "hdmi1"), ("open", "http://x"),
                     ("type", "hi"), ("notify", "hi"), ("close", "x"), ("pipe",), ("remote",), ("pair",),
                     ("shot",), ("peek",), ("gridtype", "a"), ("ff",), ("rew",), ("tv", "key", "up"),
                     ("tv", "apps"), ("tv", "bogus")):
            with self.subTest(args=args):
                word = args[1] if args[0] == "tv" else args[0]
                self.fails(*args, err=CANT.format(word).encode())
        self.assertEqual(self.sim.sent(), [])

    def test_its_apps(self):
        for args in (("apps", "--all"), ("apps", "--all", "--json")):
            with self.subTest(args=args):
                self.fails(*args, code=2, err=b"beam: the kitchen (chromecast) can't list its apps\n")

    def test_tv_alone(self):
        self.fails("tv", err=CANT.format("").encode())


class LaunchesNothing(CastTestCase):
    def test_status_and_the_media_keys_on_an_idle_device(self):
        # #180: chromecast.py launched the Default Media Receiver for these; the Go driver doesn't
        if not GO:
            self.skipTest("chromecast.py launches the receiver (#180): the Go driver only")
        for args, code in ((("status",), 0), (("stop",), 0), (("play",), 1), (("pause",), 1)):
            with self.subTest(args=args):
                self.sim.reset()
                p = self.beam(*args)
                self.assertEqual(p.returncode, code, p.stderr)
                self.assertNotIn("LAUNCH", self.sim.types("receiver"))
                self.assertEqual(self.sim.state()["app"], "")


class NoAddress(CastTestCase):
    def test_no_address_set_up(self):
        # chromecast_tv wants an address before anything it passes on or refuses
        self.home.config.write_text('BEAM_TV=kitchen\nBEAM_TV_kitchen="chromecast"\n')
        err = f"beam: set BEAM_TV_HOST=<ip> in {self.home.config} (or run: beam setup)\n".encode()
        for args in (("vol",), ("vol", "20"), ("tv", "vol"), ("on",), ("tv", "on"), ("mute",), ("play",),
                     ("status",), ("youtube", VIDEO), ("tv", "youtube"), ("key", "up"), ("tv", "bogus"), ("off",)):
            with self.subTest(args=args):
                self.fails(*args, err=err)
        self.assertEqual(self.sim.sent(), [])


class LinkedSpeaker(CastTestCase):
    def setUp(self):
        super().setUp()
        harness.core_for_the_speaker(self, self.home)
        self.home.tvs(("kitchen", f"chromecast {self.sim.host} speaker=den"))
        with self.home.config.open("a") as f:
            f.write(f'BEAM_SPEAKER_den="heos {NOWHERE}"\n')

    def test_beam_tv_vol_is_the_devices_own(self):
        # chromecast_tv's volume, whatever speaker is linked (in Go too)
        self.ok("tv", "vol", "20", out=b"20\n")
        self.assertEqual(self.sim.state()["volume"], 20)
        self.ok("tv", "mute")
        self.assertTrue(self.sim.state()["muted"])
        self.ok("tv", "unmute")
        self.assertFalse(self.sim.state()["muted"])

    def test_beam_vol_is_the_speakers(self):
        # beam vol goes to the linked speaker, never the device. Nothing is at its address: Linux
        # refuses the connection at once, a Mac leaves it without an answer
        host = re.escape(NOWHERE.encode())
        self.fails("vol", "20", err=re.compile(
            rb"\Aspeaker: (?:can't reach " + host + rb" \(HEOS, port 1255\): [^\n]+|"
            + host + rb" didn't answer \(HEOS, port 1255\))\n\Z"))
        self.assertEqual(self.sim.sent(), [])
        self.assertEqual(self.sim.state()["volume"], 30)
        if GO:
            self.assertEqual(self.home.chromecast_runs(), [])
            self.same_both_ways("vol", "20", runs=False)


class LinkedSonos(CastTestCase):
    """A Sonos linked to the device: beam vol, mute and unmute are the Sonos's, beam tv's the
    device's own."""

    def setUp(self):
        super().setUp()
        harness.core_for_the_speaker(self, self.home)
        self.sonos = speaker_harness.shared("sonos")
        self.sonos.reset()
        self.home.tvs(("kitchen", f"chromecast {self.sim.host} speaker=arc"))
        with self.home.config.open("a") as f:
            f.write(f'BEAM_SPEAKER_arc="sonos {self.sonos.host}"\n')
        self.port = {"BEAM_SONOS_PORT": str(self.sonos.port)}

    def test_beam_vol_is_the_sonos(self):
        self.ok("vol", env=self.port, out=b"25\n")
        self.ok("vol", "40", env=self.port)
        self.ok("mute", env=self.port)
        self.assertEqual((self.sonos.state()["volume"], self.sonos.state()["muted"]), (40, True))
        self.ok("unmute", env=self.port)
        self.assertFalse(self.sonos.state()["muted"])
        self.assertEqual(self.sim.sent(), [])   # the device wasn't even connected to

    def test_status(self):
        out = self.ok("status", env=self.port, out=re.compile(rb"\nsonos:   volume 25, PLAYING\n\Z")).stdout
        self.assertIn(b"volume:  30", out)
        st = json.loads(self.ok("status", "--json", env=self.port, out=re.compile(rb"(?s).+")).stdout)
        self.assertEqual(st["speaker"], {"id": "arc", "kind": "sonos", "host": self.sonos.host, "reachable": True,
                                         "volume": 25, "muted": False, "playback": "PLAYING"})
        self.assertEqual((st["tv"]["volume"], st["sonos"]), (30, st["speaker"]))

    def test_beam_tv_vol_is_the_device(self):
        for args, out in ((("tv", "vol"), b"30\n"), (("tv", "vol", "20"), b"20\n"), (("kitchen", "tv", "vol"), b"20\n"),
                          (("tv", "mute"), b"")):
            with self.subTest(args=args):
                self.ok(*args, env=self.port, out=out)
        self.assertEqual((self.sim.state()["volume"], self.sim.state()["muted"]), (20, True))
        self.ok("tv", "unmute", env=self.port)
        self.assertFalse(self.sim.state()["muted"])
        self.assertEqual(self.sonos.actions(), [])


class WhichTV(CastTestCase):
    def test_by_name(self):
        self.home.tvs(("kitchen", f"chromecast {self.sim.host}"), ("den", f"chromecast {NOWHERE}"), current="den")
        for args, env in ((("kitchen", "vol"), None), (("kitchen", "tv", "vol"), None), (("-t", "kitchen", "vol"), None),
                          (("vol",), {"BEAM_TV": "kitchen"}), (("kit", "vol"), None)):
            with self.subTest(args=args, env=env):
                self.ok(*args, env=env, out=b"30\n")
        self.fails("vol", err=unreachable(NOWHERE))

    def test_the_kinds_other_names(self):
        for kind in ("googlecast", "nest", "ChromeCast"):
            with self.subTest(kind=kind):
                self.home.tvs(("kitchen", f"{kind} {self.sim.host}"))
                self.ok("vol", out=b"30\n")
                self.ok("tv", "vol", out=b"30\n")

    def test_cast_host_overrides_the_address(self):
        self.home.tv(NOWHERE)
        self.ok("vol", env={"CAST_HOST": self.sim.host}, out=b"30\n")

    def test_host(self):
        self.ok("tv", "host", out=f"{self.sim.host}\n".encode())


class HandedBack(CastTestCase):
    """Until beam-core has a chromecast driver, it hands each Cast command back to the bash
    beam, which runs chromecast.py: the same as without beam-core."""

    hands_back = True

    def test_commands_go_back_unchanged(self):
        if not GO:
            self.skipTest("compares the Go beam with the bash beam (BEAM_IMPL=go)")
        # (args, whether it reaches chromecast.py)
        for args, runs in ((("status",), True), (("status", "--json"), True), (("on",), True), (("tv", "on"), True),
                           (("off",), False), (("off", "--in", "5m"), False), (("vol",), True), (("vol", "40"), True),
                           (("vol", "up"), True), (("vol", "loud"), True), (("mute",), True), (("unmute",), True),
                           (("stop",), True), (("youtube", "notalink"), True), (("tv", "youtube"), False),
                           (("key", "up"), False), (("input",), False), (("apps", "--all"), False),
                           (("kitchen", "vol"), True), (("tv", "host"), False)):
            with self.subTest(args=args):
                self.sim.reset()
                self.same_both_ways(*args, runs=runs)

    def test_youtube(self):
        if not GO:
            self.skipTest("compares the Go beam with the bash beam (BEAM_IMPL=go)")
        self.home.runs_log.unlink(missing_ok=True)
        go = self.beam("youtube", VIDEO)
        self.assertTrue(self.home.chromecast_runs(), "beam youtube: beam-core didn't hand it back to chromecast.py")
        self.assertEqual(self.sim.state()["screen_ids"], ["sim-screen-1"])
        self.sim.reset()
        py = self.beam("youtube", VIDEO, impl="python")
        self.assertEqual((go.returncode, go.stdout), (py.returncode, py.stdout))
        self.assertRegex(go.stderr, LOUNGE_DOWN)


if __name__ == "__main__":
    unittest.main()
