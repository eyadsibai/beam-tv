"""beam's contract on a Samsung TV: every command, byte for byte as samsungtv, the Python tool
it once ran for them, said it (but for the divergences docs/go-redesign.md lists).

Each test runs the real `beam` (.local/bin/beam, copied into a scratch install with its
share/beam and beam-core beside it) in a scratch home against the Samsung simulator
(tests/sim/samsungtv_sim.py), and checks stdout and stderr byte for byte, the exit code, and
what the simulator saw. They run with BEAM_IMPL=go only: the bash beam has beam-core do a
Samsung TV's part whatever it keeps (beam-core tv), so there is nothing to test without it.
See samsung_harness.py.

Some of what's pinned here is how samsungtv behaves today rather than how it should; those
tests say so. Messages carrying a library's or the OS's words (`(<why>)`) are pinned by
their shape. Nothing here reaches past loopback: Wake-on-LAN is made, not sent
(BEAM_TEST_NO_WOL=1), or held back by BEAM_NO_DISCOVERY.
"""
import contextlib
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import unittest

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import harness  # noqa: E402
import samsung_harness as sam  # noqa: E402
from samsung_harness import MAC, MODEL, NAME, BeamTestCase  # noqa: E402

sys.path.insert(0, str(harness.SHARE))
import tvapps  # noqa: E402

STATUS = f"tv:      {NAME} {MODEL}\npower:   on\nvolume: 15\n".encode()
STANDBY = f"tv:      {NAME} {MODEL}\npower:   standby\n".encode()
WAKE = b"wake packet sent (needs TV setting: General > Network > Expert Settings > Power On with Mobile)\n"
PROMPT = b"Accept the prompt on the TV...\n"
NO_WOL = {"BEAM_TEST_NO_WOL": "1"}   # the wake packet is made, not sent
NOWHERE = "127.0.0.9"                # a loopback address nothing answers on
DLNA_DOWN = ("dlna: {host} didn't answer DLNA discovery. Is the TV on? If it is, the firewall is\n"
             "probably dropping the reply. Fix it once with:  beam firewall\n")
# The simulator's own apps, as the TV lists them (sorted by name), and Beam's known IDs
LISTED = [("org.tizen.browser", "Internet"), ("3201907018807", "Netflix"), ("3201512006963", "Plex"),
          ("3201910019365", "Prime Video"), ("111299001912", "YouTube")]
KNOWN = [(i, n) for n, ids in tvapps.known("samsung").items() for i in ids]
NO_EDEN = {"eden_update": False}   # a TV that sends no ed.edenTV.update after the connect
UNLISTED = {"list_apps": False}   # a TV that won't list its apps (many 2020+ models)
VIDEO = "dQw4w9WgXcQ"


def table(apps):
    return "".join(f"{n:<28} {i}\n" for i, n in apps).encode()


def jq(obj):
    """obj as jq prints it (which for these values is json.dumps with an indent of 2)."""
    return (json.dumps(obj, indent=2, ensure_ascii=False) + "\n").encode()


def no_speaker():
    return {"id": "", "kind": "", "host": "", "reachable": False, "volume": None, "muted": False, "playback": ""}


def didnt_take(host, why=rb".+"):
    return re.compile(rb"\Asamsungtv: TV at " + re.escape(host.encode()) + rb" didn't take the key press \(" + why
                      + rb"\)\. Is it on and paired\?\n\Z")


def not_reachable(host):
    return f"samsungtv: TV at {host} not reachable. Is it on? Try: beam on\n".encode()


class Status(BeamTestCase):
    def test_status(self):
        self.ok("status", out=STATUS)

    def test_standby(self):
        # samsungtv status exits 1 in standby, before the volume; beam status still exits 0
        self.sim.set(power="standby")
        self.ok("status", out=STANDBY)

    def test_params_are_refused_before_anything_asks_the_tv(self):
        # A divergence (docs/go-redesign.md): samsungtv took --params and its JSON as part of
        # the app's name. The Go beam says Samsung can't, before it looks the app up: no REST
        # probe, no remote connection, no pairing prompt
        self.fails("app", "netflix", "--params", '{"a": 1}', code=2,
                   err=b"beam: the living (samsung) can't open an app with --params\n")
        st = self.sim.state()
        self.assertEqual((st["app_probes"], st["clients"], st["prompts"], st["launches"]), ([], [], 0, []))

    def test_the_tv_off(self):
        self.home.tv(NOWHERE)
        self.ok("status", err=not_reachable(NOWHERE))

    def test_a_tv_that_never_answers(self):
        # samsungtv waits 3 s for the device info
        self.sim.set(silent=["rest"])
        self.ok("status", err=not_reachable(self.sim.host))

    def test_a_reply_that_isnt_json_is_not_reachable(self):
        self.sim.set(garbled="text")
        self.ok("status", err=not_reachable(self.sim.host))

    def test_a_reply_with_no_device_is_on(self):
        # Today: no device description, so no name ("?") and no PowerState ("on")
        self.sim.set(garbled="no_device")
        self.ok("status", out=b"tv:      ? \npower:   on\nvolume: 15\n")

    def test_it_saves_the_mac(self):
        self.home.tv(mac=None)
        self.ok("status", out=STATUS)
        self.assertEqual(self.home.config.read_text(),
                         f"BEAM_TV=living\nBEAM_TV_living='samsung {self.sim.host} mac={MAC}'\n")

    def test_but_not_for_a_tv_given_by_samsungtv_host(self):
        self.home.tv(mac=None)
        before = self.home.config.read_text()
        self.ok("status", out=STATUS, env={"SAMSUNGTV_HOST": self.sim.host})
        self.assertEqual(self.home.config.read_text(), before)

    def test_status_never_asks_to_pair(self):
        self.sim.set(forget=True)
        self.addCleanup(self.beam, "key", "info")   # pairs again, for the tests after this one
        self.ok("status", out=STATUS)
        self.assertEqual(self.sim.state()["prompts"], 0)

    def json(self, **tv):
        want = {"tv": {"id": "living", "backend": "samsung", "reachable": True, "power": "on", "app": "",
                       "name": f"{NAME} {MODEL}", "app_name": "", "app_builtin": "", "on": True, "screen_off": False,
                       "volume": 15, "muted": False, "sleep_at": None, "sleep_in": None, "playing": None},
                "speaker": no_speaker(), "screen": {}, "setup": {"configured": True},
                "tvs": [{"id": "living", "kind": "samsung", "host": self.sim.host, "speaker": "", "sonos": "",
                         "current": True, "sleep_at": None, "sleep_in": None}],
                "speakers": [], "scenes": [], "sonos": no_speaker()}
        want["tv"].update(tv)
        return want

    def test_json(self):
        self.ok("status", "--json", out=jq(self.json()))

    def test_json_in_standby(self):
        # The name and power, but not reachable (samsungtv status exits 1), so not on
        self.sim.set(power="standby")
        self.ok("status", "--json", out=jq(self.json(reachable=False, power="standby", on=False, volume=None)))

    def test_json_with_the_tv_off(self):
        self.home.tv(NOWHERE)
        want = self.json(reachable=False, power="", name="", on=False, volume=None)
        want["tvs"][0]["host"] = NOWHERE
        self.ok("status", "--json", out=jq(want))


class Power(BeamTestCase):
    def test_off(self):
        for args in (("off",), ("tv", "off")):
            with self.subTest(args=args):
                self.sim.reset()
                self.ok(*args)
                self.assertEqual(self.sim.state()["keys"], ["KEY_POWER"])
                sam.wait_for(lambda: self.sim.state()["power"] == "standby", what="the TV to go to standby")

    def test_off_when_its_in_standby_sends_no_toggle(self):
        self.sim.set(power="standby")
        self.ok("off", out=b"already off\n")
        self.assertEqual(self.sim.state()["keys"], [])

    def test_off_when_it_doesnt_answer(self):
        self.home.tv(NOWHERE)
        self.ok("off", out=b"already off\n")

    def test_off_when_the_reply_isnt_json(self):
        # Today: a reply that isn't JSON counts as no answer
        self.sim.set(garbled="text")
        self.ok("off", out=b"already off\n")
        self.assertEqual(self.sim.state()["keys"], [])

    def test_off_when_the_reply_isnt_a_device_description(self):
        self.sim.set(garbled="no_device")
        self.fails("off", err=f"samsungtv: the TV at {self.sim.host} sent an answer that isn't a device "
                              "description, so the power key wasn't sent\n".encode())
        self.assertEqual(self.sim.state()["keys"], [])

    def test_on_when_its_on(self):
        for args in (("on",), ("tv", "on")):
            with self.subTest(args=args):
                self.ok(*args, out=b"already on\n")
        self.home.tv(mac=None)   # the MAC isn't needed then
        self.ok("on", out=b"already on\n")

    def test_on_sends_the_wake_packet(self):
        for args in (("on",), ("tv", "on")):
            with self.subTest(args=args):
                self.sim.set(power="standby")
                self.ok(*args, out=WAKE, env=NO_WOL)
        self.home.tv(NOWHERE)   # off altogether
        self.ok("on", out=WAKE, env=NO_WOL)

    def test_on_without_a_saved_mac(self):
        self.sim.set(power="standby")
        self.home.tv(mac=None)
        self.fails("on", env=NO_WOL,
                   err=b"samsungtv: no MAC address saved yet; run beam status once while the TV is on\n")

    def test_on_for_a_tv_given_by_samsungtv_host(self):
        self.fails("on", env={**NO_WOL, "SAMSUNGTV_HOST": NOWHERE},
                   err=f"samsungtv: the TV at {NOWHERE} isn't on, and Wake-on-LAN needs its MAC address, which is "
                       "only saved for the configured TV (SAMSUNGTV_HOST points elsewhere)\n".encode())

    def test_on_held_back_by_no_discovery(self):
        # A TV whose /24 broadcast would leave this machine (::1 has none, so only
        # 255.255.255.255 is left, which BEAM_NO_DISCOVERY drops); no request reaches anything.
        # The risk: this test has no BEAM_TEST_NO_WOL, so if that suppression ever regressed,
        # it would send a real Wake-on-LAN broadcast to 255.255.255.255 on this computer's
        # network. Run it only in the sandbox or CI (where nothing listens for it).
        self.home.tv("::1")
        self.fails("on", err=b"samsungtv: not waking the TV: BEAM_NO_DISCOVERY is set, and the wake packet would "
                             b"leave this machine\n")


class Sound(BeamTestCase):
    def test_volume(self):
        for args in (("vol",), ("volume",)):
            with self.subTest(args=args):
                self.ok(*args, out=b"15\n")

    def test_set_volume(self):
        self.ok("vol", "30")
        self.assertEqual(self.sim.state()["volume"], 30)
        self.assertEqual(self.sim.state()["keys"], [])   # over DLNA, not keys

    def test_steps_are_keys(self):
        for arg, key in (("up", "KEY_VOLUP"), ("+", "KEY_VOLUP"), ("down", "KEY_VOLDOWN"), ("-", "KEY_VOLDOWN")):
            with self.subTest(arg=arg):
                self.sim.reset()
                self.ok("vol", arg)
                self.assertEqual(self.sim.state()["keys"], [key])

    def test_a_bad_level(self):
        for arg in ("loud", "-5"):
            with self.subTest(arg=arg):
                self.fails("vol", arg, err=b"samsungtv: usage: beam tv vol [N|up|down]\n")

    def test_mute_and_unmute(self):
        self.ok("mute")
        self.assertTrue(self.sim.state()["muted"])
        self.ok("unmute")
        self.assertFalse(self.sim.state()["muted"])
        self.assertEqual(self.sim.state()["keys"], [])   # over DLNA, not KEY_MUTE (a toggle)

    def test_in_standby_dlna_says_so(self):
        # dlna's own message and exit code come through (it waits 3 s for an SSDP answer)
        self.sim.set(power="standby")
        for args in (("vol",), ("vol", "20"), ("mute",), ("unmute",)):
            with self.subTest(args=args):
                self.fails(*args, err=DLNA_DOWN.format(host=self.sim.host).encode())


class Keys(BeamTestCase):
    def test_shared_names_become_samsungs(self):
        self.ok("key", "back", "ok", "select", "volumeup", "volumedown", "channelup", "channeldown", "input",
                "fastforward", "rew", "blue", "up", "home")
        self.assertEqual(self.sim.state()["keys"],
                         ["KEY_RETURN", "KEY_ENTER", "KEY_ENTER", "KEY_VOLUP", "KEY_VOLDOWN", "KEY_CHUP", "KEY_CHDOWN",
                          "KEY_SOURCE", "KEY_FF", "KEY_REWIND", "KEY_CYAN", "KEY_UP", "KEY_HOME"])

    def test_raw_codes_pass_through(self):
        self.ok("key", "KEY_MENU", "key_tools")
        self.assertEqual(self.sim.state()["keys"], ["KEY_MENU", "KEY_TOOLS"])

    def test_a_gap_between_keys(self):
        # 200 ms between presses, so the TV takes each one (none after the last)
        self.ok("key", "up", "down", "left")
        times = self.sim.state()["key_times"]
        self.assertEqual(len(times), 3)
        for a, b in zip(times, times[1:], strict=False):
            self.assertGreaterEqual(b - a, 0.18, times)

    def test_no_keys(self):
        self.fails("key", err=b"samsungtv: usage: beam tv key UP|DOWN|ENTER|RETURN|HOME|... (several allowed)\n")

    def test_the_tv_off(self):
        self.home.tv(NOWHERE)
        self.fails("key", "up", err=didnt_take(NOWHERE))

    def test_in_standby(self):
        # The WebSocket isn't served in standby: the handshake's 503 is the reason
        self.sim.set(power="standby")
        self.fails("key", "up", err=didnt_take(self.sim.host, rb"Handshake status 503 Service Unavailable.*"))

    def test_a_tv_that_never_answers(self):
        # Ten seconds for the connect message
        self.sim.set(silent=["ws"])
        self.fails("key", "up", err=didnt_take(self.sim.host, rb"Connection timed out"))

    def test_media_keys(self):
        for cmd, key in (("play", "KEY_PLAY"), ("pause", "KEY_PAUSE"), ("stop", "KEY_STOP"), ("ff", "KEY_FF"),
                         ("rew", "KEY_REWIND")):
            for args in ((cmd,), ("tv", cmd)):
                with self.subTest(args=args):
                    self.sim.reset()
                    self.ok(*args)
                    self.assertEqual(self.sim.state()["keys"], [key])

    def test_a_media_key_with_the_tv_off(self):
        self.home.tv(NOWHERE)
        self.fails("pause", err=didnt_take(NOWHERE, rb".+"))


class Inputs(BeamTestCase):
    def test_no_argument_opens_the_source_menu(self):
        self.ok("input")
        self.assertEqual(self.sim.state()["keys"], ["KEY_SOURCE"])

    def test_hdmi_n(self):
        self.ok("input", "3")
        self.assertEqual((self.sim.state()["keys"], self.sim.state()["source"]), (["KEY_HDMI3"], "HDMI3"))

    def test_a_bad_input(self):
        self.fails("input", "hdmi2", err=b"samsungtv: usage: beam tv input [N]   (N = HDMI number)\n")


class Apps(BeamTestCase):
    @contextlib.contextmanager
    def within(self, seconds, *args):
        """A command that runs past `seconds` fails the test, naming it, rather than erroring."""
        try:
            yield
        except subprocess.TimeoutExpired:
            self.fail(f"beam {' '.join(args)} took over {seconds} s (the old wait for the app list is 10 s)")

    def launches(self):
        return [launch["appId"] for launch in self.sim.state()["launches"]]

    def test_apps_listed(self):
        # A real TV sends ed.edenTV.update after connecting, before the list, and may send other
        # frames, not all JSON: they're skipped
        for changes in ({}, NO_EDEN, {"noise": True}):
            with self.subTest(changes=changes):
                self.sim.reset()
                self.sim.set(**changes)
                self.ok("app", out=table(LISTED))
                self.ok("apps", "--all", out=table(LISTED))
                self.ok("apps", "--all", "--json", out=jq([{"id": i, "title": n} for i, n in LISTED]))

    def test_apps_not_listed(self):
        # No answer (after about 3 s) or ms.error (at once): the IDs Beam knows, which
        # apps --all refuses
        for changes in (UNLISTED, {"list_apps": "error"}):
            with self.subTest(changes=changes):
                self.sim.reset()
                self.sim.set(**changes)
                # Each well inside the old 10 s wait for the list, so a return to it fails here
                with self.within(8, "app"):
                    self.ok("app", out=table(KNOWN), timeout=8)
                for args in (("apps", "--all"), ("apps", "--all", "--json")):
                    with self.within(8, *args):
                        self.fails(*args, code=2, err=b"beam: the living (samsung) can't list its apps\n", timeout=8)

    def test_a_known_app_is_asked_for_by_its_ids(self):
        # Beam's IDs for it, each asked for over REST in turn, and the first the TV has
        # launched: no app list asked for, so a TV that won't list its apps doesn't slow it
        for changes in ({}, UNLISTED):
            with self.subTest(changes=changes):
                self.sim.reset()
                self.sim.set(**changes)
                self.ok("app", "netflix", out=b"launched Netflix\n")
                st = self.sim.state()
                self.assertEqual((st["app_probes"], st["app_list_asks"]), (["3201907018807"], 0))
                self.assertEqual(self.launches(), ["3201907018807"])

    def test_an_app_beam_doesnt_know_is_found_in_the_tvs_list(self):
        # (an exact id or name first, then a part of one, in the TV's order: "net" is in
        # Internet's name, which the TV lists first)
        for word, app_id, name in (("net", "org.tizen.browser", "Internet"), ("INTER", "org.tizen.browser", "Internet"),
                                   ("tizen.br", "org.tizen.browser", "Internet")):
            with self.subTest(word=word):
                self.sim.reset()
                self.ok("app", word, out=f"launched {name}\n".encode())
                self.assertEqual(self.sim.state()["launches"], [{"appId": app_id, "via": "rest"}])

    def test_a_known_app_the_tv_hasnt(self):
        # None of its IDs there, nor in the TV's list: the first is asked for, and the TV's
        # 404 says it hasn't it
        for changes in ({}, UNLISTED, {"list_apps": "error"}):
            with self.subTest(changes=changes):
                self.sim.reset()
                self.sim.set(**changes)
                shutil.rmtree(self.home.state, ignore_errors=True)
                self.fails("app", "disney", err=b"samsungtv: the TV doesn't have Disney+\n")
                self.assertEqual(self.sim.state()["app_probes"], ["3202204027038", "3202009021709", "3201901017640"])
                self.assertEqual((self.launches(), self.sim.state()["app_list_asks"]), ([], 1))

    def test_a_tv_that_wont_list_is_asked_once(self):
        # It said it won't list its apps: the next app it hasn't isn't kept waiting for a list
        self.sim.set(**UNLISTED)
        self.fails("app", "disney", err=b"samsungtv: the TV doesn't have Disney+\n")
        self.fails("app", "hulu", err=b"samsungtv: the TV doesn't have Hulu\n")
        self.assertEqual(self.sim.state()["app_list_asks"], 1)
        # A TV that answers forgets it (beam apps --all always asks)
        self.sim.set(list_apps=True)
        self.ok("apps", "--all", out=table(LISTED))
        self.fails("app", "disney", err=b"samsungtv: the TV doesn't have Disney+\n")
        self.assertEqual(self.sim.state()["app_list_asks"], 3)

    def test_an_app_with_no_name(self):
        self.sim.set(apps=[["com.example.noname", None, 2], ["3201907018807", "Netflix", 2]])
        self.ok("apps", "--all", out=table([("com.example.noname", ""), ("3201907018807", "Netflix")]))

    def test_one_id_of_a_known_app(self):
        self.fails("app", "3201512006785", err=b"samsungtv: the TV doesn't have Prime Video\n")
        self.assertEqual(self.sim.state()["app_probes"], [])

    def test_a_raw_id(self):
        self.fails("app", "com.example.nope", err=b"samsungtv: the TV doesn't have com.example.nope\n")
        self.assertEqual(self.launches(), [])

    def test_the_tv_off(self):
        self.home.tv(NOWHERE)
        self.fails("app", "netflix",
                   err=b"samsungtv: couldn't launch Netflix: TV unreachable or feature not supported on this model.\n")


class Links(BeamTestCase):
    def test_youtube(self):
        for args in (("youtube", f"https://youtu.be/{VIDEO}"), ("youtube", VIDEO), ("tv", "youtube", VIDEO),
                     ("tv", "yt", f"https://www.youtube.com/watch?v={VIDEO}")):
            with self.subTest(args=args):
                self.sim.reset()
                self.ok(*args)
                self.assertEqual(self.sim.state()["launches"],
                                 [{"appId": "111299001912", "action_type": "DEEP_LINK", "metaTag": f"v={VIDEO}"}])

    def test_youtube_from_stdin(self):
        self.ok("youtube", "--stdin", input=f"https://youtu.be/{VIDEO}\n".encode())
        self.assertEqual(self.sim.state()["launches"][-1]["metaTag"], f"v={VIDEO}")

    def test_youtube_usage_and_bad_links(self):
        self.fails("youtube", "not a link", err=b"samsungtv: can't find a YouTube video id in the link\n")
        self.fails("tv", "youtube", err=b"samsungtv: usage: beam tv youtube <url|id> | --stdin\n")
        self.assertEqual(self.sim.state()["launches"], [])

    def test_open(self):
        for cmd in (("open",), ("tv", "open")):
            with self.subTest(cmd=cmd):
                self.sim.reset()
                self.ok(*cmd, "https://example.com/x")
                self.ok(*cmd, "--stdin", input=b"https://example.com/y\n")
                self.assertEqual(self.sim.state()["launches"],
                                 [{"appId": "org.tizen.browser", "action_type": "NATIVE_LAUNCH", "metaTag": m}
                                  for m in ("https://example.com/x", "https://example.com/y")])

    def test_open_usage(self):
        for cmd in (("open",), ("tv", "open"), ("open", "a", "b"), ("open", "--stdin", "x")):
            with self.subTest(cmd=cmd):
                self.fails(*cmd, err=b"samsungtv: usage: beam tv open <url> | --stdin\n")
        self.assertEqual(self.sim.state()["launches"], [])

    def test_the_tv_off(self):
        self.home.tv(NOWHERE)
        for args in (("youtube", VIDEO), ("open", "https://example.com/"), ("tv", "open", "https://example.com/")):
            with self.subTest(args=args):
                self.fails(*args, err=re.compile(rb"\Asamsungtv: TV didn't accept it \(.+\)\. Is it on and paired\?\n\Z"))


class Unsupported(BeamTestCase):
    # A divergence (docs/go-redesign.md, #98's Q2): what Samsung can't do, samsungtv said
    # in two ways (exit 1); the Go beam says it as for every TV, "beam: the <tv> (samsung)
    # can't ...", exit 2, whatever the command was given, and asks the TV nothing
    CANT = ((("notify", "hi"), "show a message"), (("notify",), "show a message"), (("pipe",), "run a pipe"),
            (("close", "netflix"), "close an app"), (("close",), "close an app"), (("type", "hello"), "type"),
            (("type",), "type"), (("gridtype", "hello"), "type on an app's letter grid"),
            (("shot",), "take a screenshot"), (("shot", "x.txt"), "take a screenshot"),
            (("peek",), "take a screenshot"), (("tv", "screen", "off"), "turn its screen off or on"),
            (("tv", "screen"), "turn its screen off or on"))
    CANT += tuple((("tv", *args), what) for args, what in CANT if args[0] != "tv")

    def test_what_samsung_cant(self):
        for args, what in self.CANT:
            with self.subTest(args=args):
                self.sim.reset()
                self.fails(*args, code=2, err=f"beam: the living (samsung) can't {what}\n".encode())
                st = self.sim.state()
                self.assertEqual((st["clients"], st["prompts"], st["keys"], st["app_list_asks"]), ([], 0, [], 0))

    def test_pipe_with_a_speaker(self):
        # The same with a speaker linked (Go doesn't hand pipe back to bash for it, which
        # would run samsungtv's "unknown command"); nothing reaches the speaker either
        self.home.tvs(("living", f"samsung {self.sim.host} mac={MAC} speaker=den"))
        with self.home.config.open("a") as f:
            f.write(f'BEAM_SPEAKER_den="heos {NOWHERE}"\n')
        self.fails("pipe", code=2, err=b"beam: the living (samsung) can't run a pipe\n")
        self.assertEqual(self.sim.state()["clients"], [])

    def test_what_only_lg_has(self):
        # samsungtv's own words, but for where its commands are now
        for args in (("foreground",), ("ytsearch", "cats"), ("devmode",), ("frob",), ("tv", "on")):
            with self.subTest(args=args):
                self.fails("tv", *args, err=f"samsungtv: unknown command '{args[0]}'; see: beam tv --help\n".encode())


class TVCommands(BeamTestCase):
    """beam tv <command>: the TV's own, whatever speaker is linked. The Go beam does it, and the
    bash beam, when it keeps the command, has beam-core tv do it: the same either way."""

    def test_both_ways(self):
        # turned round in #98's part 5: these once had to stay in bash (samsungtv's)
        self.addCleanup(repair, self)   # (beam tv pair pairs again)
        for args in (("play",), ("open", "https://example.com/"), ("youtube", VIDEO), ("yt", VIDEO), ("notify", "hi"),
                     ("pair",), ("pipe",), ("close", "x"), ("type", "x"), ("shot",), ("vol",), ("vol", "33"),
                     ("volume", "up"), ("mute",), ("unmute",), ("key", "up", "back"), ("key",), ("app", "netflix"),
                     ("app",), ("apps",), ("apps", "--json"), ("input",), ("hdmi", "2"), ("status",), ("host",),
                     ("screen", "off"), ("cast",), ("frob",), ("--help",), ("help",), ("on",), ("off",),
                     ("remote",), ("pair", NOWHERE)):
            with self.subTest(args=args):
                self.assertEqual(self.same_both_ways("tv", *args, tv=" ".join(args)), [f"beam tv {' '.join(args)}"])

    def test_beams_own_both_ways(self):
        # beam <command> that the bash beam keeps (in a scene, say) has beam-core do the TV's part
        for args, tv in ((("status",), "status"), (("vol",), "vol"), (("vol", "20"), "vol 20"), (("mute",), "mute"),
                         (("on",), "on"), (("off",), "off"), (("key", "up"), "key up"), (("app", "x"), "app x"),
                         (("apps", "--all"), "apps --json"), (("apps", "--all", "--json"), "apps --json"),
                         (("youtube", VIDEO), f"youtube {VIDEO}"), (("pipe",), "pipe")):
            with self.subTest(args=args):
                self.same_both_ways(*args, tv=tv)

    def test_a_tv_that_wont_list_its_apps(self):
        self.sim.set(list_apps="error")
        self.ok("tv", "apps", out=table(KNOWN))
        for impl in ("go", "python"):
            with self.subTest(impl=impl):
                want = {"listed": False, "apps": [{"id": i, "name": n} for i, n in KNOWN]}
                self.ok("tv", "apps", "--json", out=(json.dumps(want) + "\n").encode(), impl=impl)
                for args in (("apps", "--all"), ("apps", "--all", "--json")):
                    self.fails(*args, code=2, err=b"beam: the living (samsung) can't list its apps\n", impl=impl)

    def test_apps_with_no_address(self):
        # The IDs Beam knows are a guess about a TV that's there: with no address, an error
        self.home.tvs(("living", "samsung"))
        for args in (("tv", "apps"), ("tv", "apps", "--json"), ("apps", "--all")):
            for impl in ("go", "python"):
                with self.subTest(args=args, impl=impl):
                    self.fails(*args, err=b"samsungtv: no TV set up yet. Run: beam setup\n", impl=impl)

    def test_apps_as_json(self):
        want = {"listed": True, "apps": [{"id": i, "name": n} for i, n in LISTED]}
        self.ok("tv", "apps", "--json", out=(json.dumps(want) + "\n").encode())

    def test_with_a_speaker_linked(self):
        # The TV's own volume, not the speaker's (which nothing answers for here)
        self.home.tvs(("living", f"samsung {self.sim.host} mac={MAC} speaker=den"))
        with self.home.config.open("a") as f:
            f.write(f'BEAM_SPEAKER_den="heos {NOWHERE}"\n')
        for impl in ("go", "python"):
            with self.subTest(impl=impl):
                self.sim.reset()
                self.ok("tv", "vol", out=b"15\n", impl=impl)
                self.ok("tv", "vol", "31", impl=impl)
                self.ok("tv", "mute", impl=impl)
                self.assertEqual((self.sim.state()["volume"], self.sim.state()["muted"]), (31, True))
                self.ok("tv", "unmute", impl=impl)
                self.assertFalse(self.sim.state()["muted"])
                self.ok("tv", "status", out=STATUS.replace(b"15", b"31"), impl=impl)
        # and beam status, the speaker's part of it too, is Go's: nothing goes back to bash
        self.home.core_log.unlink(missing_ok=True)
        p = self.beam("status")
        self.assertEqual((p.returncode, p.stdout, p.stderr),
                         (0, STATUS.replace(b"15", b"31") + b"heos:    volume ?\n", b""))
        self.assertEqual(harness.asked(self.home.core_log), ["beam status"])

    def test_every_name_of_the_kind(self):
        for kind in ("samsung", "samsungtv", "tizen", "Samsung"):
            with self.subTest(kind=kind):
                self.home.tvs(("living", f"{kind} {self.sim.host}"))
                self.ok("tv", "host", out=f"{self.sim.host}\n".encode())

    def test_status_in_standby_exits_1(self):
        self.sim.set(power="standby")
        for impl in ("go", "python"):
            with self.subTest(impl=impl):
                self.fails("tv", "status", out=STANDBY, err=b"", impl=impl)

    def test_help(self):
        p = self.same_both_ways("tv", "--help", tv="--help")
        self.assertEqual(p, ["beam tv --help"])
        want = self.beam("tv", "--help").stdout
        self.assertIn(b"On a Samsung Tizen TV", want)
        self.assertNotIn(b"samsungtv", want)
        self.assertEqual(self.beam("tv").stdout, want)   # beam tv alone

    def test_host(self):
        self.ok("tv", "host", out=f"{self.sim.host}\n".encode())
        self.ok("tv", "host", out=f"{NOWHERE}\n".encode(), env={"SAMSUNGTV_HOST": NOWHERE})

    def test_cast(self):
        self.fails("tv", "cast", err=b"samsungtv: usage: beam tv cast <file|dir|url>...   (see: cast --help)\n")

    def test_find_is_beam_discover(self):
        # samsungtv's own sweep of the network is gone (#98's Q4)
        discover = self.beam("discover")
        for impl in ("go", "python"):
            with self.subTest(impl=impl):
                p = self.beam("tv", "find", impl=impl)
                self.assertEqual((p.returncode, p.stdout, p.stderr), (discover.returncode, discover.stdout, discover.stderr))
        self.assertIn(b"not searching the network (BEAM_NO_DISCOVERY is set)", discover.stderr)

    def test_a_scene(self):
        scenes = self.home.config.parent / "scenes"
        scenes.mkdir(exist_ok=True)
        (scenes / "movie").write_text("tv vol 21\nkey up\napp netflix\n")
        self.ok("movie", out=b"> beam tv vol 21\n> beam key up\n> beam app netflix\nlaunched Netflix\n")
        st = self.sim.state()
        self.assertEqual((st["volume"], st["keys"], len(st["launches"])), (21, ["KEY_UP"], 1))

    def test_wait_tv(self):
        self.ok("wait-tv", "5", out=b"waiting for the TV (up to 5s)...\n")
        self.sim.set(power="standby")   # answers, but isn't on
        self.fails("wait-tv", "1", out=b"waiting for the TV (up to 1s)...\n", err=b"beam: TV didn't come up within 1s\n")

    def test_the_favourites_ask_the_tv(self):
        # beam apps (tvapps.py) has beam tv apps --json list them
        (self.home.bin / "beam").symlink_to(self.home.beam_path)
        self.addCleanup((self.home.bin / "beam").unlink)
        p = self.beam("apps", "--json", "--refresh")
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.sim.state()["app_list_asks"], 1)
        rows = {a["label"]: a for a in json.loads(p.stdout)["apps"]}
        self.assertEqual((rows["Netflix"]["id"], rows["Netflix"]["available"]), ("3201907018807", True))

    def test_without_beam_core(self):
        # Said, for each thing the bash beam does itself, rather than a command not found
        self.home.core_path.unlink()
        self.addCleanup(harness.core_shim, self.home.core_path, self.home.core_log)
        for args in (("vol",), ("tv", "key", "up"), ("wait-tv", "1")):
            with self.subTest(args=args):
                p = self.beam(*args)
                self.assertEqual((p.returncode, p.stdout), (1, b""))
                self.assertRegex(p.stderr, rb"\Abeam: an LG, Samsung or HDMI-CEC TV's commands are in beam-core, which isn't installed")


class Remote(BeamTestCase):
    def test_needs_a_terminal(self):
        self.fails("remote", err=b"samsungtv: remote needs a terminal\n")

    def remote(self, **kw):
        return harness.Terminal(self, [str(self.home.beam_path), "remote"], self.home.env, self.home.root, **kw)

    def test_keys_from_the_terminal(self):
        term = self.remote()
        term.wait_for(b"q quit\r\n")
        # The help comes before the terminal goes raw, which drops what was typed before it
        # (samsungtvws connects at the first key): wait for raw mode
        term.wait_raw()
        for n, k in enumerate((b"\x1b[A", b"h", b"+"), 1):
            term.write(k)
            sam.wait_for(lambda n=n: len(self.sim.state()["keys"]) == n, what="the key")
        term.write(b"q")
        self.assertEqual(term.wait(), 0)
        self.assertTrue(term.restored(), "the terminal wasn't put back as it was")
        self.assertEqual(self.sim.state()["keys"], ["KEY_UP", "KEY_HOME", "KEY_VOLUP"])
        help_text = (b"remote: arrows move \xc2\xb7 Enter OK \xc2\xb7 Backspace back \xc2\xb7 h home \xc2\xb7 s source "
                     b"\xc2\xb7 i info\r\n        + / - volume \xc2\xb7 m mute \xc2\xb7 space pause \xc2\xb7 p play "
                     b"\xc2\xb7 q quit\r\n")
        self.assertTrue(term.out.startswith(help_text), term.out)

    def test_the_terminal_goes_away(self):
        """Its window closed: beam remote ends, exit 0, with nothing on stderr."""
        term = self.remote(stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        term.wait_raw()
        term.write(b"h")
        sam.wait_for(lambda: self.sim.state()["keys"] == ["KEY_HOME"], what="the key")
        term.hang_up()
        out, err = term.p.communicate(timeout=30)
        self.assertEqual((term.p.returncode, err), (0, b""), out)

    def test_a_terminal_nobody_reads(self):
        """Neither raw mode nor the end of the remote waits for its output to be read: on
        macOS a terminal's settings changed with TCSADRAIN do (Linux never waits)."""
        term = self.remote(reads=False)
        term.wait_raw()
        term.write(b"h")
        sam.wait_for(lambda: self.sim.state()["keys"] == ["KEY_HOME"], what="the key")
        term.write(b"q")
        self.assertEqual(term.wait(), 0)
        self.assertTrue(term.restored(), "the terminal wasn't put back as it was")


def repair(tc):
    """Paired afresh, as the tests after tc's expect."""
    tc.sim.reset()
    tc.home.tv()
    for f in tc.home.keys_dir.glob("*"):
        f.unlink()
    tc.sim.set(forget=True)
    p = tc.beam("tv", "pair")
    tc.assertEqual(p.returncode, 0, p.stderr)


class Pairing(BeamTestCase):
    def setUp(self):
        super().setUp()
        self.addCleanup(repair, self)

    def test_pair_saves_a_private_token(self):
        self.sim.set(forget=True, next_token="12345678")
        self.ok("pair", out=PROMPT + b"paired.\n")
        token = self.home.token()
        self.assertEqual(token.read_text(), "12345678")
        self.assertEqual(token.stat().st_mode & 0o777, 0o600)
        self.assertEqual(self.home.keys_dir.stat().st_mode & 0o777, 0o700)
        self.assertEqual(sorted(p.name for p in self.home.keys_dir.iterdir()), ["living.samsung-token"])
        self.assertEqual(self.sim.state()["prompts"], 1)
        self.assertEqual(self.sim.state()["clients"], ["Beam"])
        self.ok("key", "up")   # and gets in with it, unasked
        self.assertEqual(self.sim.state()["prompts"], 1)

    def test_the_first_connect_pairs_too(self):
        self.home.token().unlink()
        self.sim.set(forget=True, next_token="23456789")
        self.ok("key", "up")
        self.assertEqual(self.home.token().read_text(), "23456789")
        self.assertEqual(self.home.token().stat().st_mode & 0o777, 0o600)
        self.ok("key", "down")
        self.assertEqual(self.sim.state()["prompts"], 1)

    def test_a_forgotten_token_asks_again_and_is_saved(self):
        self.sim.set(forget=True, next_token="34567890")
        self.ok("key", "up")
        self.assertEqual((self.home.token().read_text(), self.sim.state()["prompts"]), ("34567890", 1))
        self.assertEqual(self.sim.state()["keys"], ["KEY_UP"])

    def test_a_refused_pairing_keeps_the_old_token(self):
        before = self.home.token().read_text()
        self.sim.set(forget=True, pairing="deny")
        self.fails("pair", out=PROMPT,
                   err=b"samsungtv: pairing failed: {'event': 'ms.channel.unauthorized', 'from': 'host'}\n")
        self.fails("key", "up", err=didnt_take(self.sim.host, re.escape(b"{'event': 'ms.channel.unauthorized', "
                                                                         b"'from': 'host'}")))
        self.assertEqual(self.home.token().read_text(), before)
        self.assertEqual(sorted(p.name for p in self.home.keys_dir.iterdir()), ["living.samsung-token"])

    def test_a_prompt_nobody_answers(self):
        before = self.home.token().read_text()
        self.sim.set(forget=True, pairing="timeout")
        self.fails("pair", out=PROMPT,
                   err=b"samsungtv: pairing failed: {'event': 'ms.channel.timeOut', 'from': 'host'}\n")
        self.fails("key", "up", err=didnt_take(self.sim.host, re.escape(b"{'event': 'ms.channel.timeOut', "
                                                                         b"'from': 'host'}")))
        self.assertEqual(self.home.token().read_text(), before)

    def test_a_tv_that_never_answers(self):
        self.sim.set(silent=["ws"])
        self.fails("pair", out=PROMPT, err=b"samsungtv: pairing failed: Connection timed out\n")
        self.assertEqual(sorted(p.name for p in self.home.keys_dir.iterdir()), ["living.samsung-token"])

    def test_ctrl_c_stops_a_script_too(self):
        before = self.home.token().read_text()
        self.sim.set(silent=["ws"])
        harness.ctrl_c_ends_a_loop(self, [self.home.beam_path, "pair"], lambda t: t.wait_for(PROMPT.strip()),
                                   self.home.env, self.home.root)
        self.assertEqual([(p.name, p.read_text()) for p in self.home.keys_dir.iterdir()],
                         [("living.samsung-token", before)])   # and no file it paired into

    def test_sigterm_and_sighup_leave_no_file(self):
        before = self.home.token().read_text()
        self.sim.set(silent=["ws"])
        for sig in (signal.SIGTERM, signal.SIGHUP):
            with self.subTest(sig=sig):
                p = subprocess.Popen([str(self.home.beam_path), "pair"], env=self.home.env, cwd=self.home.root,
                                     stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                     start_new_session=True)
                harness.reap_on_exit(p)
                self.addCleanup(harness.stop_group, p)
                self.assertEqual(p.stdout.readline(), PROMPT)
                sam.wait_for(lambda: len(list(self.home.keys_dir.iterdir())) == 2, timeout=30, what="the file it pairs into")
                p.send_signal(sig)
                self.assertEqual((p.communicate(timeout=30), p.returncode), ((b"", b""), -sig))
                self.assertEqual([(f.name, f.read_text()) for f in self.home.keys_dir.iterdir()],
                                 [("living.samsung-token", before)])

    def test_an_ignored_ctrl_c(self):
        self.sim.set(silent=["ws"])
        p = harness.ignoring(self, "INT", [self.home.beam_path, "pair"], self.home.env, self.home.root,
                             stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.assertEqual(p.stdout.readline(), PROMPT)
        harness.outlives(self, p, signal.SIGINT)
        self.assertEqual((p.communicate(timeout=90), p.returncode),
                         ((b"", b"samsungtv: pairing failed: Connection timed out\n"), 1))

    def test_a_tv_that_issues_no_token(self):
        self.sim.set(forget=True, issue_token=False)
        self.ok("pair", out=PROMPT + b"connected (this TV didn't issue a token).\n")
        self.assertEqual(list(self.home.keys_dir.iterdir()), [])   # the old token is gone too
        self.ok("key", "up")
        self.assertEqual((self.sim.state()["prompts"], self.sim.state()["keys"]), (1, ["KEY_UP"]))

    def test_not_a_tv(self):
        self.home.tv(NOWHERE)
        self.fails("pair", err=f"samsungtv: {NOWHERE} doesn't look like a Samsung TV that's on\n".encode())

    def test_pair_saves_the_mac(self):
        self.home.tv(mac=None)
        self.ok("pair", out=PROMPT + b"paired.\n")
        self.assertEqual(self.home.config.read_text(),
                         f"BEAM_TV=living\nBEAM_TV_living='samsung {self.sim.host} mac={MAC}'\n")

    def test_pair_with_an_address_pairs_that_tv(self):
        # The TV at the address, not the one beam picked (it exports BEAM_TV): added as a new
        # TV called samsung, made the current one, and paired with a token of its own
        living = self.home.token().read_text()
        for args, impl in ((("tv", "pair"), "go"), (("pair",), "go"), (("pair",), "python")):
            with self.subTest(args=args, impl=impl):
                self.home.tv(NOWHERE)
                self.home.token("samsung").unlink(missing_ok=True)
                self.sim.set(next_token="56789012")
                self.ok(*args, self.sim.host, out=PROMPT + b"paired.\n", impl=impl)
                self.assertEqual(self.home.config.read_text(),
                                 f'BEAM_TV=samsung\nBEAM_TV_living="samsung {NOWHERE} mac={MAC}"\n'
                                 f"BEAM_TV_samsung='samsung {self.sim.host} mac={MAC}'\n")
                self.assertEqual(self.home.token("samsung").read_text(), "56789012")
                self.assertEqual(self.home.token("samsung").stat().st_mode & 0o777, 0o600)
                self.assertEqual(self.home.token().read_text(), living)

    def test_pair_with_an_address_where_no_tv_answers(self):
        # Nothing is added, and the TV beam picked isn't paired instead
        before = (self.home.config.read_text(), self.home.token().read_text())
        self.fails("tv", "pair", NOWHERE, err=f"samsungtv: {NOWHERE} doesn't look like a Samsung TV that's on\n".encode())
        self.assertEqual((self.home.config.read_text(), self.home.token().read_text()), before)
        self.assertEqual(self.sim.state()["prompts"], 0)

    def test_pair_with_an_address_changes_nothing_when_it_fails(self):
        # The TV is added only once it has paired: in standby, with a reply that isn't a device
        # description, or refused at the TV, the config and tokens stay as they were
        self.home.tv(NOWHERE)
        before = (self.home.config.read_text(), sorted(p.name for p in self.home.keys_dir.iterdir()))
        not_on = f"samsungtv: {self.sim.host} doesn't look like a Samsung TV that's on\n".encode()
        for changes, out, err in (({"power": "standby"}, b"", not_on), ({"garbled": "no_device"}, b"", not_on),
                                  ({"pairing": "deny"}, PROMPT, b"samsungtv: pairing failed: {'event': "
                                                                b"'ms.channel.unauthorized', 'from': 'host'}\n")):
            with self.subTest(changes=changes):
                self.sim.reset()
                self.sim.set(forget=True, **changes)
                self.fails("tv", "pair", self.sim.host, out=out, err=err)
                self.assertEqual((self.home.config.read_text(),
                                  sorted(p.name for p in self.home.keys_dir.iterdir())), before)

    def test_pair_with_an_address_that_cant_be_saved(self):
        # Neither the config nor what Beam learned can be written: no token is left behind, and
        # one that was there stays
        if os.getuid() == 0:
            self.skipTest("root writes to a read-only folder")
        self.home.state.mkdir(parents=True, exist_ok=True)
        self.home.tv(NOWHERE)
        for old in (None, "87654321"):
            with self.subTest(old=old):
                if old:
                    self.home.token("samsung").write_text(old)
                    self.home.token("samsung").chmod(0o600)
                before = {p.name: p.read_text() for p in self.home.keys_dir.iterdir()}
                places = (self.home.config, self.home.config.parent, self.home.state)
                modes = [p.stat().st_mode & 0o777 for p in places]
                try:
                    for p in places:
                        p.chmod(0o500)
                    self.fails("pair", self.sim.host, out=PROMPT,
                               err=re.compile(rb"\Asamsungtv: can't save the TV in Beam's settings: .+\n\Z"))
                finally:
                    for p, mode in zip(places, modes, strict=True):
                        p.chmod(mode)
                self.assertEqual({p.name: p.read_text() for p in self.home.keys_dir.iterdir()}, before)

    def test_pair_with_an_address_when_the_config_is_read_only(self):
        # What Beam learned says the new TV, but the config's own BEAM_TV wins: it says so
        if os.getuid() == 0:
            self.skipTest("root writes to a read-only file")
        self.home.tv(NOWHERE)
        self.home.config.chmod(0o400)
        self.addCleanup(self.home.config.chmod, 0o644)
        self.ok("pair", self.sim.host, out=PROMPT + b"paired.\nyour config (" + str(self.home.config).encode()
                + b") is read-only and still picks living: set BEAM_TV=samsung there, or name the TV "
                  b"(beam -t samsung ...)\n")
        self.ok("-t", "samsung", "vol", out=b"15\n")

    def test_pair_with_an_address_and_samsungtv_host_is_refused(self):
        before = self.home.config.read_text()
        self.fails("tv", "pair", self.sim.host, env={"SAMSUNGTV_HOST": self.sim.host},
                   err=b"samsungtv: SAMSUNGTV_HOST and an address to pair both name a TV; unset SAMSUNGTV_HOST, "
                       b"or run beam pair without an address\n")
        self.assertEqual((self.home.config.read_text(), self.sim.state()["prompts"]), (before, 0))

    def test_samsungtv_host_has_its_own_token(self):
        self.home.tv(NOWHERE)
        before = (self.home.config.read_text(), self.home.token().read_text())
        self.sim.set(next_token="45678901")
        env = {"SAMSUNGTV_HOST": self.sim.host}
        self.ok("pair", out=PROMPT + b"paired.\n", env=env)
        own = self.home.keys_dir / f"override-{self.sim.host}.token"
        self.assertEqual(own.read_text(), "45678901")
        self.assertEqual(own.stat().st_mode & 0o777, 0o600)
        self.assertEqual((self.home.config.read_text(), self.home.token().read_text()), before)
        self.ok("key", "up", env=env)
        self.assertEqual(self.sim.state()["prompts"], 1)
        # Once the address is set up, its token moves to the TV's own file
        self.home.token().unlink()
        self.home.tv()
        self.ok("key", "down")
        self.assertEqual(self.home.token().read_text(), "45678901")
        self.assertFalse(own.exists())
        self.assertEqual(self.sim.state()["prompts"], 1)

    def test_loose_modes_are_tightened(self):
        self.home.token().chmod(0o644)
        self.home.keys_dir.chmod(0o755)
        self.ok("vol", out=b"15\n")
        self.assertEqual(self.home.token().stat().st_mode & 0o777, 0o600)
        self.assertEqual(self.home.keys_dir.stat().st_mode & 0o777, 0o700)


class Setup(BeamTestCase):
    """beam setup with the simulator as what it finds (a python3 that answers discover.py)."""

    def setUp(self):
        super().setUp()
        self.addCleanup(repair, self)
        found = [{"ip": self.sim.host, "kind": "samsung", "name": NAME, "manufacturer": "Samsung Electronics",
                  "model": MODEL, "cast": "", "can_control": True}]
        fake = self.home.root / "python-that-finds-it"
        fake.write_text("#!/bin/sh\ncase \"$*\" in *discover.py*) cat <<'EOF'\n" + json.dumps(found) + "\nEOF\n;;\n"
                        f'*) exec "{sys.executable}" "$@" ;;\nesac\n')
        fake.chmod(0o755)
        self.env = {"BEAM_PYTHON": str(fake)}

    def setup(self, *args):
        self.home.core_log.unlink(missing_ok=True)
        return self.beam("setup", *args, env=self.env)

    def test_a_new_tv(self):
        self.home.config.write_text("")
        self.home.token().unlink()
        self.sim.set(forget=True, next_token="67890123")
        p = self.setup()
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.home.token("samsung").read_text(), "67890123")
        self.assertEqual(self.home.token("samsung").stat().st_mode & 0o777, 0o600)
        self.assertEqual(sorted(self.home.config.read_text().splitlines()),
                         ["BEAM_TV=samsung", f"BEAM_TV_samsung='samsung {self.sim.host} mac={MAC}'"])
        self.assertEqual(self.sim.state()["prompts"], 1)
        self.assertEqual(harness.asked(self.home.core_log),
                         ["tv status", f"tv pair {self.sim.host}", "tv status"])
        self.assertNotIn(b"67890123", p.stdout + p.stderr)

    def test_one_set_up_already_isnt_paired_again(self):
        # a config and token from when samsungtv saved them: kept, and the TV isn't asked
        config, token = self.home.config.read_text(), self.home.token().read_text()
        p = self.setup(self.sim.host)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.home.token().read_text(), token)
        self.assertEqual(self.sim.state()["prompts"], 0)
        self.assertEqual(sorted(self.home.config.read_text().replace('"', "'").splitlines()),
                         sorted(config.replace('"', "'").splitlines()))
        self.assertEqual(harness.asked(self.home.core_log), ["tv status"] * 2)

    def test_a_refused_pairing(self):
        self.home.config.write_text("")
        self.home.token().unlink()
        self.sim.set(forget=True, pairing="deny")
        p = self.setup()
        self.assertEqual(p.returncode, 1)
        self.assertIn(b"pairing didn't finish; run beam setup again", p.stderr)
        self.assertNotIn("samsung", self.home.config.read_text())   # forgotten again
        self.assertEqual(list(self.home.keys_dir.iterdir()), [])

    def test_without_beam_core(self):
        self.home.config.write_text("")
        self.home.core_path.unlink()
        self.addCleanup(harness.core_shim, self.home.core_path, self.home.core_log)
        p = self.setup()
        self.assertEqual(p.returncode, 1)
        self.assertIn(b"beam-core, which isn't installed", p.stderr)
        self.assertNotIn("samsung", self.home.config.read_text())


class WhichTV(BeamTestCase):
    def setUp(self):
        super().setUp()
        self.home.tvs(("living", f"samsung {self.sim.host} mac={MAC}"), ("bedroom", f"samsung {NOWHERE}"))

    def test_the_current_tv(self):
        self.ok("vol", out=b"15\n")

    def test_the_tv_named_first(self):
        for args in (("living", "vol"), ("liv", "vol"), ("-t", "living", "vol"), ("--tv=living", "vol")):
            with self.subTest(args=args):
                self.ok(*args, out=b"15\n")
        self.ok("bedroom", "status", err=not_reachable(NOWHERE))
        self.ok("-t", "bed", "off", out=b"already off\n")


class Log(BeamTestCase):
    """Neither the log nor stderr has the token, the MAC, a link or a video id, even with
    BEAM_LOG_DEBUG=1: the redactor wouldn't catch an 8-digit token."""

    TOKEN = "31415926"

    def test_nothing_secret_is_logged(self):
        debug = {"BEAM_LOG_DEBUG": "1"}
        self.addCleanup(repair, self)
        self.sim.set(forget=True, next_token=self.TOKEN)
        log = self.home.state / "beam.log"
        stderr = b""
        self.home.core_log.unlink(missing_ok=True)
        for impl in ("go", "python"):   # the bash beam's way too: beam-core tv
            self.sim.set(power="on", forget=True, next_token=self.TOKEN)
            for args in (("pair",), ("status",), ("status", "--json"), ("key", "up"), ("app", "netflix"),
                         ("youtube", f"https://youtu.be/{VIDEO}"), ("open", "https://example.com/private-page"),
                         ("play",), ("vol", "20"), ("on",), ("tv", "pair", self.sim.host), ("off",)):
                self.sim.set(next_token=self.TOKEN)   # for whichever pairs
                p = self.beam(*args, env=debug, impl=impl)
                self.assertEqual(p.returncode, 0, (impl, args, p.stderr))
                stderr += p.stderr
        # nor on a command line: what the bash beam ran beam-core with
        self.assertNotIn(self.TOKEN, self.home.core_log.read_text())
        self.assertEqual(self.home.token().read_text(), self.TOKEN)
        self.sim.set(power="standby")   # a refused connection, whose link has the token in it
        for impl in ("go", "python"):
            p = self.beam("tv", "key", "up", env=debug, impl=impl)
            self.assertIn(b"didn't take the key press", p.stderr)
            stderr += p.stderr
        self.sim.set(power="on", forget=True, pairing="deny")
        stderr += self.beam("key", "up", env=debug).stderr
        text = log.read_text()
        self.assertIn("samsungtv", text)   # it did log
        for secret in (self.TOKEN, MAC, MAC.replace(":", ""), VIDEO, "example.com", "private-page"):
            with self.subTest(secret=secret):
                self.assertNotIn(secret, text)
                self.assertNotIn(secret.encode(), stderr)


class TokenEchoed(BeamTestCase):
    """A TV that repeats the token it was sent, anywhere it can: neither stdout, stderr nor the
    log has it, saved or not, from any command, whichever beam does it."""

    TOKEN = "27182818"   # invented
    COMMANDS = (("tv", "key", "up"), ("key", "up"), ("tv", "open", "https://example.com/"), ("play",), ("tv", "pair"),
                ("pair",))
    # what the TV does, and the part of it Beam says
    PLACES = {
        "the event": ({"refusal": {"event": TOKEN, "from": "host"}}, "{'from': 'host'}"),
        "the end of the event": ({"refusal": {"event": f"ms.channel.unauthorized.{TOKEN}", "from": "host"}},
                                 "{'from': 'host'}"),
        "from": ({"refusal": {"event": "ms.channel.unauthorized", "from": TOKEN}},
                 "{'event': 'ms.channel.unauthorized'}"),
        "the HTTP reason": ({"reason": f"Forbidden {TOKEN}"}, "Handshake status 403 Forbidden"),
    }

    def setUp(self):
        super().setUp()
        self.addCleanup(repair, self)

    def runs(self, saved, *commands):
        """Each command, both ways, with the token saved or not: the output of each, checked
        with the log for the token."""
        log = self.home.state / "beam.log"
        for args in commands:
            for impl in ("go", "python"):
                with self.subTest(args=args, impl=impl, saved=saved):
                    if saved:
                        self.home.token().write_text(self.TOKEN)
                    else:
                        self.home.token().unlink(missing_ok=True)
                    log.unlink(missing_ok=True)
                    p = self.beam(*args, env={"BEAM_LOG_DEBUG": "1"}, impl=impl)
                    logged = log.read_text()
                    self.assertIn("exit 1 in", logged)
                    for what, text in (("stdout", p.stdout), ("stderr", p.stderr), ("the log", logged.encode())):
                        self.assertNotIn(self.TOKEN.encode(), text, what)
                    yield p

    def test_the_remote_channel(self):
        for place, (changes, said) in self.PLACES.items():
            for saved in (True, False):
                with self.subTest(place=place):
                    self.sim.reset()
                    self.sim.set(**changes)
                    for p in self.runs(saved, *self.COMMANDS, ("pair", self.sim.host), ("tv", "pair", self.sim.host)):
                        self.assertEqual(p.returncode, 1, p.stderr)
                        self.assertIn(said.encode(), p.stderr)

    def test_dlna(self):
        # dlna says what the TV answered, so here only the second guard keeps it in
        self.sim.set(fault=f"no {self.TOKEN} here")
        for p in self.runs(True, ("vol", "20"), ("tv", "vol", "20"), ("mute",)):
            self.assertEqual(p.returncode, 1, p.stderr)
            self.assertIn(b"no a key here", p.stderr)


class HandedBack(BeamTestCase):
    """What beam-core hands back to the bash beam on a Samsung TV: the same as without it."""

    def test_what_only_bash_says(self):
        # devmode and youtube search --on-tv: the bash beam says Samsung can't; the Go beam's
        # words would differ, so the same words mean it went back
        for args in (("devmode",), ("devmode", "renew"), ("devmode", "renew", "--quiet"),
                     ("youtube", "search", "--on-tv", "cats")):
            with self.subTest(args=args):
                self.assertEqual(self.same_both_ways(*args), [f"beam {' '.join(args)}"])
                self.assertNotEqual(self.beam(*args).returncode, 0)
        for args in (("devmode",), ("devmode", "renew")):
            self.fails(*args, err=b"beam: devmode is for LG webOS TVs only\n")

    # The checks above catch a beam-core that isn't asked or answers itself
    def test_a_beam_core_that_does_nothing_fails_them(self):
        mutant = self.home.root / "mutant-beam-core"
        mutant.write_text('#!/bin/sh\n[ "$1" != --api ] || exec sed -n "s/^BEAM_CORE_API=//p" '
                          f'"{self.home.beam_path}"\nexit 0\n')
        mutant.chmod(0o755)
        harness.core_shim(self.home.core_path, self.home.core_log, mutant)
        self.addCleanup(harness.core_shim, self.home.core_path, self.home.core_log)
        with self.assertRaises(AssertionError):
            self.same_both_ways("devmode")

    def test_no_beam_core_fails_them(self):
        self.home.core_path.unlink()
        self.addCleanup(harness.core_shim, self.home.core_path, self.home.core_log)
        with self.assertRaisesRegex(AssertionError, "beam-core never ran"):
            self.same_both_ways("devmode")


def tearDownModule():
    if not sys.platform.startswith("linux"):
        sam.release_sim()


if __name__ == "__main__":
    unittest.main()
