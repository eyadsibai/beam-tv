"""An LG TV's commands (beam tv <command>), part 1: connecting and pairing, power, sound,
apps and inputs, and what they say when something goes wrong. The Python lgtv's output, byte
for byte, is what they still print (its "lgtv: " prefix included).

Each test runs beam-core tv as a subprocess in a scratch home whose only TV is the LG simulator
(tests/sim/lgtv_sim.py) on a loopback address, and checks stdout and stderr byte for byte,
the exit code, and what the simulator received. lg_harness.py says how it runs (BEAM_IMPL=go
only); test_lg_screen.py and test_lg_local.py have the rest.
"""
import json
import os
import re
import signal
import subprocess
import socket
import tempfile
import sys
import time
import unittest
import urllib.request
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import lg_harness as lg  # noqa: E402
from lg_harness import HOME_APP, LIVETV  # noqa: E402

MAC = "02:00:00:00:00:20"   # the simulator's
APPS = (b"Netflix                      netflix\n"
        b"Plex                         cdp-30\n"
        b"Prime Video                  amazon\n"
        b"Web Browser                  com.webos.app.browser\n"
        b"YouTube                      youtube.leanback.v4\n")
APPS_JSON = (b'[{"id": "netflix", "name": "Netflix"}, {"id": "cdp-30", "name": "Plex"}, '
             b'{"id": "amazon", "name": "Prime Video"}, {"id": "com.webos.app.browser", "name": "Web Browser"}, '
             b'{"id": "youtube.leanback.v4", "name": "YouTube"}]\n')
PROMPT = b"Accept the pairing prompt on the TV...\n"


def status(power, app, volume, muted=False):
    lines = ([f"power:   {power}"] if power else []) + [f"app:     {app}", f"volume:  {volume} {'(muted)' if muted else ''}"]
    return "".join(line + "\n" for line in lines).encode()


def unreachable(host):
    """What lgtv says when nothing answers on the TV's port: why, in the parentheses, is the
    system's own words, so only its shape is pinned."""
    return re.compile(rb"lgtv: TV at " + re.escape(host.encode()) + rb" not reachable \(.+\)\. "
                      rb"Is it on\? Try: beam on\n\Z")


class Pairing(lg.LGTestCase):
    def test_a_paired_tv_answers_without_a_prompt(self):
        prompts = self.sim.state()["prompts"]
        self.ok("vol", out=b"volume:  12 \n")
        self.assertEqual(self.sim.state()["prompts"], prompts)

    def test_pair_asks_the_tv_again_and_keeps_the_key_private(self):
        prompts = self.sim.state()["prompts"]
        self.ok("pair", out=b"paired.\n", err=PROMPT)
        self.assertEqual(self.sim.state()["prompts"], prompts + 1)
        self.assertEqual(self.home.key.stat().st_mode & 0o777, 0o600)
        self.assertRegex(self.home.key.read_text(), r"^[0-9a-f]{32}\n?$")
        self.ok("vol", out=b"volume:  12 \n")   # the new key works

    def test_a_tv_that_forgot_the_key_asks_once_and_the_new_key_is_kept(self):
        self.sim.set(forget=True)
        self.ok("vol", out=b"volume:  12 \n", err=PROMPT)
        self.ok("vol", out=b"volume:  12 \n")

    def test_pairing_denied_on_the_tv(self):
        self.sim.set(forget=True, pairing="deny")
        self.fails("vol", err=PROMPT + b"lgtv: pairing refused: 403 User denied access\n")
        self.fails("pair", err=PROMPT + b"lgtv: pairing refused: 403 User denied access\n")

    def test_lgtv_host_is_another_tv_with_a_key_of_its_own(self):
        # The configured TV is elsewhere (nothing there); LGTV_HOST points at the simulator
        self.home.tv("127.0.0.2" if self.sim.host != "127.0.0.2" else "127.0.0.3")
        before = self.home.config.read_text()
        prompts = self.sim.state()["prompts"]
        env = {"LGTV_HOST": self.sim.host}
        self.ok("vol", out=b"volume:  12 \n", err=PROMPT, env=env)
        self.ok("host", out=f"{self.sim.host}\n".encode(), env=env)
        self.assertEqual(self.sim.state()["prompts"], prompts + 1)
        key = self.home.key.parent / f"override-{self.sim.host}.lg-client-key"
        self.assertEqual(key.stat().st_mode & 0o777, 0o600)
        self.assertEqual(self.home.config.read_text(), before)   # the configured TV is left as it was
        self.ok("vol", out=b"volume:  12 \n", env=env)          # and the override's key is kept

    def test_a_stalled_handshake_costs_a_moment_not_a_timeout(self):
        # A real TV now and then takes a handshake and never answers it; a second attempt,
        # started while the first still waits, gets through at once
        self.sim.set(stall_handshakes=1)
        start = time.monotonic()
        self.ok("vol", out=b"volume:  12 \n")
        took = time.monotonic() - start
        self.assertEqual(self.sim.state()["stalled"], 1)
        self.assertLess(took, 5.0, "a stalled handshake must not cost a full connect timeout")


class Power(lg.LGTestCase):
    def test_status(self):
        self.ok("status", out=status("Active", LIVETV, 12))

    def test_status_says_the_power_state_the_tv_reports(self):
        for state in ("Screen Off", "Active Standby"):   # with Quick Start+, "off" answers as Active Standby
            with self.subTest(state=state):
                self.sim.set(power=state)
                self.ok("status", out=status(state, LIVETV, 12))

    def test_status_leaves_out_power_when_the_tv_wont_say(self):
        self.sim.set(errors={"ssap://com.webos.service.tvpower/power/getPowerState": "401 insufficient permissions"})
        self.ok("status", out=status(None, LIVETV, 12))

    def test_off(self):
        self.ok("off")
        lg.wait_for(lambda: self.sim.state()["power"] == "off", what="the TV to turn off")

    def test_screen_off_and_on(self):
        self.ok("screen", "off")
        self.assertEqual(self.sim.state()["power"], "Screen Off")
        self.ok("status", out=status("Screen Off", LIVETV, 12))
        self.ok("screen", "on")
        self.assertEqual(self.sim.state()["power"], "Active")

    def test_screen_needs_on_or_off(self):
        for args in ((), ("dim",)):
            with self.subTest(args=args):
                self.fails("screen", *args, err=b"lgtv: usage: beam tv screen off|on\n")

    def test_the_tv_off(self):
        self.sim.set(power="off")
        for cmd in ("status", "vol", "off", "apps", "key", "pipe"):
            with self.subTest(cmd=cmd):
                p = self.lgtv(*([cmd, "up"] if cmd == "key" else [cmd]))
                # pipe says the TV is off first, for the bar (see test_pipe_says_at_once_the_tv_is_off)
                out = b'{"power": "off"}\n' if cmd == "pipe" else b""
                self.assertEqual((p.returncode, p.stdout), (1, out))
                self.assertRegex(p.stderr, unreachable(self.sim.host))

    def pipe(self):
        p = self.home.popen("pipe", stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE)

        def reap():
            if p.poll() is None:
                p.kill()
            p.wait()
            for f in (p.stdin, p.stdout, p.stderr):
                f.close()
        self.addCleanup(reap)
        return lg.Lines(p.stdout)

    def test_pipe_says_at_once_the_tv_is_off(self):
        # The bar's remote showed "Connecting..." for as long as connecting took to give up
        self.sim.set(power="off")
        lines = self.pipe()
        start = time.monotonic()
        self.assertEqual(lines.next(timeout=10), b'{"power": "off"}\n')
        self.assertLess(time.monotonic() - start, 5)   # not after the 14 s connect deadline

    def test_pipe_says_nothing_of_power_when_the_tv_answers(self):
        first = json.loads(self.pipe().next())
        self.assertNotEqual(first.get("power"), "off")

    def test_on_without_a_saved_mac(self):
        self.fails("on", err=b"lgtv: no MAC address saved yet; run any beam command once while the TV is on\n")

    def test_on_for_a_tv_given_by_lgtv_host(self):
        self.home.tv(self.sim.host, MAC)
        self.fails("on", env={"LGTV_HOST": "127.0.0.9"},
                   err=b"lgtv: Wake-on-LAN needs the MAC address of the TV at 127.0.0.9, which is only "
                       b"saved for the configured TV (LGTV_HOST points elsewhere)\n")

    @unittest.skipUnless(sys.platform.startswith("linux") and (os.environ.get("GITHUB_ACTIONS") == "true"
                                                             or os.environ.get("BEAM_LIVINGROOM") == "1"),
                         "sends a real Wake-on-LAN broadcast: runs in CI on Linux, or inside scripts/tv-emulator run")
    def test_on_sends_the_wake_packet(self):
        # The magic packet is broadcast (255.255.255.255 and the TV's /24): harmless on a CI
        # runner or in the emulator's sealed network, which is all this runs on
        self.home.tv(self.sim.host, MAC)
        self.ok("on", out=b"wake packet sent (needs TV setting: General > Devices > TV Management/"
                          b"Mobile TV On > Turn on via Wi-Fi)\n")


class Sound(lg.LGTestCase):
    def test_volume(self):
        self.ok("vol", out=b"volume:  12 \n")
        self.ok("volume", out=b"volume:  12 \n")

    def test_set_volume(self):
        self.ok("vol", "30")
        self.assertEqual(self.sim.state()["volume"], 30)
        self.ok("vol", out=b"volume:  30 \n")

    def test_set_volume_is_kept_to_0_to_100(self):
        self.ok("vol", "150")
        self.assertEqual(self.sim.state()["volume"], 100)
        self.ok("vol", "0")
        self.assertEqual(self.sim.state()["volume"], 0)

    def test_up_and_down(self):
        for args, want in ((("up",), 13), (("+",), 14), (("down",), 13), (("-",), 12)):
            with self.subTest(args=args):
                self.ok("vol", *args)
                self.assertEqual(self.sim.state()["volume"], want)

    def test_bad_volume(self):
        for arg in ("loud", "-5", "1.5"):
            with self.subTest(arg=arg):
                self.fails("vol", arg, err=b"lgtv: usage: beam tv vol [N|up|down]\n")

    def test_mute_and_unmute(self):
        self.ok("mute")
        self.assertTrue(self.sim.state()["muted"])
        self.ok("vol", out=b"volume:  12 (muted)\n")
        self.ok("status", out=status("Active", LIVETV, 12, muted=True))
        self.ok("unmute")
        self.assertFalse(self.sim.state()["muted"])
        self.ok("vol", out=b"volume:  12 \n")

    def test_volume_through_a_soundbar(self):
        self.sim.set(sound_output="external_arc")   # what a real TV with an ARC soundbar reports
        self.ok("vol", "25")
        self.ok("vol", out=b"volume:  25 \n")

    def test_media_keys(self):
        for cmd in ("play", "pause", "stop", "ff", "rew"):
            self.ok(cmd)
        self.assertEqual(self.sim.state()["media"], ["play", "pause", "stop", "fastForward", "rewind"])


class Apps(lg.LGTestCase):
    def launched(self):
        return [launch["id"] for launch in self.sim.state()["launches"]]

    def test_apps(self):
        self.ok("apps", out=APPS)
        self.ok("app", out=APPS)   # with no name, app lists them too

    def test_apps_json(self):
        p = self.ok("apps", "--json", out=APPS_JSON)
        self.assertEqual(json.loads(p.stdout)[0], {"id": "netflix", "name": "Netflix"})

    def test_launch_by_name_part_or_id(self):
        for query, app, title in (("netflix", "netflix", "Netflix"), ("NETFLIX", "netflix", "Netflix"),
                                  ("prime", "amazon", "Prime Video"), ("you", "youtube.leanback.v4", "YouTube"),
                                  ("cdp-30", "cdp-30", "Plex"), ("web browser", "com.webos.app.browser", "Web Browser")):
            with self.subTest(query=query):
                self.ok("app", *query.split(), out=f"launched {title}\n".encode())
                self.assertEqual(self.sim.state()["app"], app)

    def test_launch_with_params(self):
        self.ok("app", "netflix", "--params", '{"contentTarget": "x"}', out=b"launched Netflix\n")
        self.assertEqual(self.sim.state()["launches"], [{"id": "netflix", "params": {"contentTarget": "x"}}])

    def test_bad_params(self):
        err = b"lgtv: --params needs a JSON object, e.g. --params '{\"key\": 1}'\n"
        self.fails("app", "netflix", "--params", "{nope", err=err)
        self.fails("app", "netflix", "--params", err=err)
        self.fails("app", "--params", "{}", err=b"lgtv: usage: beam tv app <name|id> [--params JSON]\n")
        self.assertEqual(self.launched(), [])

    def test_an_id_the_launcher_leaves_out(self):
        # Inputs and Live TV aren't launch points on a real TV: only their exact id opens them
        self.ok("app", "com.webos.app.hdmi1", out=b"launched HDMI 1\n")
        self.assertEqual(self.sim.state()["app"], "com.webos.app.hdmi1")
        self.ok("app", LIVETV, out=b"launched Live TV\n")
        self.assertEqual(self.sim.state()["app"], LIVETV)

    def test_unknown_apps(self):
        self.fails("app", "home", err=b"lgtv: no app matching 'home'; see: beam tv apps\n")
        self.fails("app", "no", "such", "app", err=b"lgtv: no app matching 'no such app'; see: beam tv apps\n")
        self.fails("close", "nothing", err=b"lgtv: no app matching 'nothing'; see: beam tv apps\n")
        self.fails("app", "com.example.gone",
                   err=b'lgtv: app failed: "com.example.gone" was not found OR Unsupported Application Type\n')
        self.assertEqual(self.launched(), [])

    def test_foreground(self):
        self.ok("foreground", out=f"{LIVETV}\n".encode())
        self.sim.set(app="netflix")
        self.ok("foreground", out=b"netflix\n")

    def test_close_goes_back_to_what_was_on(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.ok("close", "netflix", out=b"closed Netflix\nback to Live TV\n")
        self.assertEqual(self.sim.state()["app"], LIVETV)
        self.assertEqual(self.launched(), ["netflix", LIVETV])

    def test_close_goes_back_to_an_input(self):
        self.ok("input", "2", out=b"switched to HDMI_2 (PC)\n")
        self.ok("app", "plex", out=b"launched Plex\n")
        self.ok("close", "plex", out=b"closed Plex\nback to HDMI 2\n")
        self.assertEqual(self.sim.state()["app"], "com.webos.app.hdmi2")

    def test_close_goes_back_through_a_chain(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.ok("app", "plex", out=b"launched Plex\n")
        self.ok("close", "netflix", out=b"closed Netflix\n")   # in the background: nothing to go back to
        self.assertEqual(self.sim.state()["app"], "cdp-30")
        self.ok("close", "plex", out=b"closed Plex\nback to Live TV\n")   # what was before Netflix

    def test_close_home(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.ok("close", "--home", "netflix", out=b"closed Netflix\n")
        self.assertEqual(self.sim.state()["app"], HOME_APP)
        self.ok("app", "plex", out=b"launched Plex\n")
        self.ok("close", "plex", "--home", out=b"closed Plex\n")
        self.assertEqual(self.sim.state()["app"], HOME_APP)

    def test_close_with_nothing_noted_goes_home(self):
        self.sim.set(app="netflix")   # opened with the remote, not lgtv
        self.ok("close", "netflix", out=b"closed Netflix\n")
        self.assertEqual(self.sim.state()["app"], HOME_APP)
        self.assertEqual(self.launched(), [])

    def test_close_a_background_app_changes_nothing(self):
        self.ok("close", "plex", out=b"closed Plex\n")
        self.assertEqual(self.sim.state()["app"], LIVETV)

    def test_close_when_the_tv_wont_reopen_what_was_on(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.sim.set(errors={"ssap://system.launcher/launch": "500 Application error"})
        self.ok("close", "netflix", out=b"closed Netflix\n",
                err=b"lgtv: couldn't go back to Live TV (500 Application error); the TV stays where it went\n")
        self.assertEqual(self.sim.state()["app"], HOME_APP)

    def test_what_was_on_is_forgotten_after_12_hours(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        # The note lives in ~/.local/state/beam/lg-previous.json, which carries over from the
        # Python lgtv: {"<tv>": {"<app opened>": {"prev": "<app or input>", "at": <unix time>}}}
        f = self.home.state / "lg-previous.json"
        notes = json.loads(f.read_text())
        self.assertEqual(notes["living"]["netflix"]["prev"], LIVETV)
        self.assertEqual(f.stat().st_mode & 0o777, 0o600)
        notes["living"]["netflix"]["at"] -= 12 * 3600 + 60
        f.write_text(json.dumps(notes))
        self.ok("close", "netflix", out=b"closed Netflix\n")
        self.assertEqual(self.sim.state()["app"], HOME_APP)

    def test_close_needs_an_app(self):
        for args in ((), ("--home",)):
            with self.subTest(args=args):
                self.fails("close", *args, err=b"lgtv: usage: beam tv close [--home] <name|id>\n")


class YouTubeSearchOnTV(lg.LGTestCase):
    """lgtv ytsearch --on-tv: the YouTube app launched with a leanback search link, so its own
    results fill the TV's screen. A launch that starts the app is said again once it's up,
    and only while it's still on screen."""

    YT = "youtube.leanback.v4"
    FG = "ssap://com.webos.applicationManager/getForegroundAppInfo"
    DONE = b"the results are on the TV: pick one with the arrows\n"
    FAST = {"LGTV_YT_SETTLE": "0"}   # no waiting for a real app to load

    def launch(self, q):
        return {"id": self.YT, "params": {"contentTarget": "https://www.youtube.com/tv?launch=search&q=" + q}}

    def test_from_another_app_it_starts_youtube_and_says_it_again(self):
        self.ok("ytsearch", "--on-tv", "nature", "documentary", out=self.DONE, env=self.FAST)
        st = self.sim.state()
        self.assertEqual((st["app"], st["youtube_search"]), (self.YT, "nature documentary"))
        self.assertEqual(st["launches"], [self.launch("nature%20documentary")] * 2)

    def test_youtube_on_screen_takes_it_at_once(self):
        self.sim.set(app=self.YT)
        self.ok("ytsearch", "--on-tv", "--stdin", out=self.DONE, input=b"cats  &  dogs #shorts\n")
        st = self.sim.state()
        self.assertEqual(st["youtube_search"], "cats & dogs #shorts")
        self.assertEqual(st["launches"], [self.launch("cats%20%26%20dogs%20%23shorts")])

    def test_an_arabic_search(self):
        self.sim.set(app=self.YT)
        self.ok("ytsearch", "--on-tv", "--stdin", out=self.DONE, input="وثائقي طبيعة\n".encode())
        st = self.sim.state()
        self.assertEqual(st["youtube_search"], "وثائقي طبيعة")
        self.assertEqual(st["launches"], [self.launch("%D9%88%D8%AB%D8%A7%D8%A6%D9%82%D9%8A%20"
                                                      "%D8%B7%D8%A8%D9%8A%D8%B9%D8%A9")])

    def test_closing_youtube_goes_back_to_what_was_on(self):
        self.ok("ytsearch", "--on-tv", "rain", out=self.DONE, env=self.FAST)
        self.ok("close", "youtube", out=b"closed YouTube\nback to Live TV\n")
        self.assertEqual(self.sim.state()["app"], LIVETV)

    def test_a_slow_start_is_waited_for(self):
        self.sim.set(launch_delay=1.5)
        self.ok("ytsearch", "--on-tv", "rain", out=self.DONE, env=self.FAST)
        st = self.sim.state()
        self.assertEqual((st["app"], st["youtube_search"], len(st["launches"])), (self.YT, "rain", 2))

    def test_a_start_slower_than_the_wait_still_goes_back_on_close(self):
        self.sim.set(launch_delay=3)
        self.fails("ytsearch", "--on-tv", "rain", env={**self.FAST, "LGTV_YT_START": "1"},
                   err=b"lgtv: the TV's YouTube app didn't come on screen; once it's up, search again\n")
        self.assertEqual(len(self.sim.state()["launches"]), 1)   # not said again to what's on screen
        lg.wait_for(lambda: self.sim.state()["app"] == self.YT, what="YouTube on screen")
        self.ok("close", "youtube", out=b"closed YouTube\nback to Live TV\n")

    def test_another_app_opened_while_youtube_settles_isnt_launched_over(self):
        p = self.home.popen("ytsearch", "--on-tv", "rain", env={"LGTV_YT_SETTLE": "3"},
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        try:
            lg.wait_for(lambda: self.sim.state()["app"] == self.YT, what="YouTube on screen")
            self.sim.set(app="netflix")   # the viewer moves on during the settle
            out, err = p.communicate(timeout=30)
        finally:
            if p.poll() is None:
                p.kill()
        self.assertEqual((p.returncode, out, err),
                         (0, b"you left YouTube on the TV, so the search wasn't sent again\n", b""))
        st = self.sim.state()
        self.assertEqual((st["app"], len(st["launches"])), ("netflix", 1))

    def test_a_tv_that_wont_say_whats_on_gets_one_launch_and_nothing_noted(self):
        self.sim.set(errors={self.FG: "401 insufficient permissions"})
        self.ok("ytsearch", "--on-tv", "rain", env=self.FAST,
                out=b"asked the TV's YouTube app to search; the TV didn't say what's on screen, so check it\n")
        self.assertEqual(self.sim.state()["launches"], [self.launch("rain")])
        self.sim.set(errors={})
        self.ok("close", "youtube", out=b"closed YouTube\n")   # nothing to go back to: Home
        self.assertEqual(self.sim.state()["app"], lg.HOME_APP)

    def test_usage_and_a_tv_that_is_off(self):
        usage = b"lgtv: usage: beam tv ytsearch [--on-tv] <query> | --stdin\n"
        self.fails("ytsearch", "--on-tv", err=usage)
        self.fails("ytsearch", "--on-tv", "--stdin", err=b"lgtv: nothing came on stdin\n", input=b"\n")
        self.sim.set(power="off")   # and no MAC saved to wake it with
        self.fails("ytsearch", "--on-tv", "rain", err=b"lgtv: the TV doesn't answer; is it on?\n")
        self.assertEqual(self.sim.state()["launches"], [])

    def test_a_link_is_refused_never_searched_for(self):
        # A pasted link plays (beam tv youtube, beam cast): its words would find junk
        self.fails("ytsearch", "--on-tv", "--stdin", input=b"https://youtu.be/dQw4w9WgXcQ?t=s3cret\n",
                   err=b"lgtv: that's a link, not a search: play it with beam tv youtube (a YouTube video) "
                       b"or beam cast (any other link)\n")
        self.assertEqual(self.sim.state()["launches"], [])

    @unittest.skipUnless(sys.platform.startswith("linux") and (os.environ.get("GITHUB_ACTIONS") == "true"
                                                             or os.environ.get("BEAM_LIVINGROOM") == "1"),
                         "sends a real Wake-on-LAN broadcast: runs in CI on Linux, or inside scripts/tv-emulator run")
    def test_a_tv_that_is_off_is_woken_with_its_mac(self):
        self.home.tv(self.sim.host, MAC)
        self.sim.set(power="off")
        p = self.home.popen("ytsearch", "--on-tv", "rain", env=self.FAST, stdout=subprocess.PIPE,
                            stderr=subprocess.PIPE)
        try:
            self.assertEqual(p.stdout.readline(), b"the TV is off: turning it on\n")
            # The packet may not reach the simulator (ports 9 and 7 need root): it wakes as if it had
            self.sim.set(power="on")
            out, err = p.communicate(timeout=60)
        finally:
            if p.poll() is None:
                p.kill()
        self.assertEqual((p.returncode, out, err), (0, self.DONE, b""))
        self.assertEqual(self.sim.state()["youtube_search"], "rain")


class YouTubeOverDIAL(lg.LGTestCase):
    """The YouTube app over DIAL (port 36866), as a real LG has it: what DIAL launched, SSAP's
    close refuses with "403 access denied", so close stops it over DIAL (#147); and a YouTube
    started over SSAP and left in the background is "running" without a screen id until a
    DIAL launch re-attaches it (#148). Playing goes on to YouTube's lounge servers, which no
    test reaches (HTTPS goes to a dead proxy): those tests stop lgtv once it has its screen id."""

    YT = "youtube.leanback.v4"
    VIDEO = "jNQXAC9IVRw"
    NO_WOL = {"BEAM_TEST_NO_WOL": "1"}

    def dial(self, method, path="/apps/YouTube"):
        req = urllib.request.Request(f"http://{self.sim.host}:36866{path}", method=method,
                                     data=b"" if method == "POST" else None)
        with lg.DIRECT.open(req, timeout=10) as r:
            return r.status, r.read().decode()

    def started_over_ssap_then_left(self):
        """YouTube opened from the TV's launcher, then another app over it."""
        self.ok("app", "youtube", out=b"launched YouTube\n")
        self.ok("app", "netflix", out=b"launched Netflix\n")
        status, xml = self.dial("GET")
        self.assertIn("<state>running</state>", xml)
        self.assertIn("<additionalData></additionalData>", xml)   # no screen id

    def play_until(self, done, what, timeout=40):
        """lgtv youtube, stopped once done() (or it ends, which here is always a failure)."""
        # A session of its own, so the stop reaches the Python lgtv that uv runs too
        p = self.home.popen("youtube", self.VIDEO, env=self.NO_WOL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                            start_new_session=True)
        try:
            lg.wait_for(lambda: done() or p.poll() is not None, timeout=timeout, what=what)
            ended = p.poll() is not None
        finally:
            try:
                os.killpg(p.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            out, err = p.communicate(timeout=10)
        self.assertFalse(ended, f"lgtv youtube ended first ({p.returncode}): {out!r} {err!r}")
        return out, err

    def test_close_after_a_dial_launch_stops_it_over_dial_and_goes_back(self):
        self.ok("app", "youtube", out=b"launched YouTube\n")   # notes Live TV, to go back to
        self.assertEqual(self.dial("POST")[0], 201)   # a phone casts to it: DIAL launched it now
        self.ok("close", "youtube", out=b"closed YouTube\nback to Live TV\n")
        st = self.sim.state()
        self.assertEqual((st["app"], st["dial"]["log"]), (LIVETV, ["POST", "DELETE"]))
        self.assertNotIn(self.YT, st["running"])
        self.assertIn("<state>stopped</state>", self.dial("GET")[1])

    def test_close_in_the_background_after_a_dial_launch(self):
        self.dial("POST")
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.ok("close", "youtube", out=b"closed YouTube\n")
        st = self.sim.state()
        self.assertEqual((st["app"], st["dial"]["log"]), ("netflix", ["POST", "DELETE"]))

    def test_a_403_for_an_app_dial_doesnt_know_still_fails(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.sim.set(errors={"ssap://system.launcher/close": "403 access denied"})
        self.fails("close", "netflix", err=b"lgtv: close failed: 403 access denied\n")
        self.assertEqual(self.sim.state()["dial"]["log"], [])

    def test_when_dial_cant_stop_it_either_the_403_is_said(self):
        self.dial("POST")
        self.sim.set(dial_errors=5)
        self.fails("close", "youtube", err=b"lgtv: close failed: 403 access denied\n")
        self.assertIn(self.YT, self.sim.state()["running"])

    def test_a_link_relaunches_a_youtube_without_a_screen_id_over_dial(self):
        self.started_over_ssap_then_left()
        out, err = self.play_until(lambda: self.sim.state()["dial"]["screen"], "a screen id from DIAL")
        st = self.sim.state()
        self.assertEqual((st["app"], st["dial"]["log"]), (self.YT, ["POST"]))
        self.assertNotIn(b"screen id", err)
        self.assertNotIn(b"turning it on", out)

    def test_one_that_wont_reattach_is_stopped_and_started_again(self):
        self.sim.set(dial_reattach=False)
        self.started_over_ssap_then_left()
        self.play_until(lambda: self.sim.state()["dial"]["screen"], "a screen id from DIAL")
        st = self.sim.state()
        self.assertEqual((st["app"], st["dial"]["log"]), (self.YT, ["POST", "DELETE", "POST"]))

    def test_a_garbled_dial_reply_still_says_the_403(self):
        self.dial("POST")
        self.sim.set(dial_garbled=1)
        self.fails("close", "youtube", err=b"lgtv: close failed: 403 access denied\n")
        self.assertIn(self.YT, self.sim.state()["running"])

    def test_a_screen_that_never_comes_is_given_up_on_in_time(self):
        # The app runs (started over SSAP) and never names a screen: one launch over DIAL, and
        # with the re-attach wait longer than the whole wait it's never stopped mid-start
        self.sim.set(dial_screens=False)
        self.started_over_ssap_then_left()
        began = time.monotonic()
        self.fails("youtube", self.VIDEO, env={**self.NO_WOL, "LGTV_YT_DIAL": "3"},
                   err=b"lgtv: the TV's YouTube app didn't give a screen id\n")
        self.assertLess(time.monotonic() - began, 20)
        self.assertEqual(self.sim.state()["dial"]["log"], ["POST"])

    def test_dial_stumbling_with_no_key_used_lately_isnt_taken_for_off(self):
        # DIAL needs no pairing, so lgtv youtube may run with a key last used long ago: the TV
        # won't say its power state then. SSAP answers, DIAL fails twice, then answers when
        # asked again: the TV is on, and isn't woken
        self.home.tv(self.sim.host, MAC)   # a MAC to wake it with, were it off
        st = self.home.key.stat()
        self.addCleanup(os.utime, self.home.key, (st.st_atime, st.st_mtime))
        old = time.time() - 8 * 24 * 3600
        os.utime(self.home.key, (old, old))
        self.sim.set(dial_errors=2)
        out, err = self.play_until(lambda: self.sim.state()["dial"]["screen"], "a screen id from DIAL")
        self.assertNotIn(b"the TV is off", out)
        self.assertEqual(self.sim.state()["dial"]["log"], ["POST"])

    def test_a_refused_stop_says_so(self):
        # The TV answers DIAL but won't stop the app to start it afresh: not "is the TV on?"
        self.sim.set(dial_reattach=False, dial_stop_refused=True)
        self.started_over_ssap_then_left()
        self.fails("youtube", self.VIDEO, env={**self.NO_WOL, "LGTV_YT_DIAL": "15"},
                   err=b"lgtv: couldn't stop the TV's YouTube app over DIAL to start it again "
                       b"(HTTP Error 403: Forbidden)\n")
        self.assertEqual(self.sim.state()["dial"]["log"], ["POST", "DELETE"])

    def test_a_youtube_that_wont_reattach_gets_no_screen_from_more_launches(self):
        # The simulator: only a fresh DIAL start names a screen, however many POSTs come
        self.sim.set(dial_reattach=False)
        self.started_over_ssap_then_left()
        for _ in range(2):
            self.assertEqual(self.dial("POST")[0], 201)
        self.assertIsNone(self.sim.state()["dial"]["screen"])
        self.assertIn("<additionalData></additionalData>", self.dial("GET")[1])

    def test_a_wait_out_of_range_is_the_usual_one(self):
        # LGTV_YT_DIAL must be more than 0 and less than 1e6, as the Go lgtv has it: else the
        # usual 45 s, not a deadline already past (0, negative, nan) that gives up at once
        self.sim.set(dial_screens=False)
        for wait in ("0", "-5", "nan"):
            with self.subTest(wait=wait):
                p = self.home.popen("youtube", self.VIDEO, env={**self.NO_WOL, "LGTV_YT_DIAL": wait},
                                    stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
                try:
                    time.sleep(4)
                    running = p.poll() is None
                finally:
                    try:
                        os.killpg(p.pid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass
                    out, err = p.communicate(timeout=10)
                self.assertTrue(running, f"gave up at once: {err!r}")

    def test_a_tv_off_with_quick_start_and_dial_silent_is_woken(self):
        # Off with Quick Start+, the TV answers SSAP (as Active Standby) but not DIAL: that's
        # off, not a DIAL hiccup, so it's woken
        self.home.tv(self.sim.host, MAC)
        self.sim.set(quick_start=True, standby_dial=False)
        self.sim.set(power="off")
        self.assertEqual(self.sim.state()["power"], "Active Standby")
        p = self.home.popen("youtube", self.VIDEO, env=self.NO_WOL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                            start_new_session=True)
        out = lg.Lines(p.stdout)
        try:
            self.assertEqual(out.next(timeout=30), b"the TV is off: turning it on\n")
            self.sim.set(power="on")   # the wake packet isn't sent in tests: it wakes as if it were
            lg.wait_for(lambda: self.sim.state()["dial"]["screen"] or p.poll() is not None, timeout=40,
                        what="a screen id from DIAL")
            self.assertIsNone(p.poll(), "lgtv youtube ended first")
        finally:
            try:
                os.killpg(p.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            p.wait(10)
            while out.next(timeout=5) is not None:   # to its end, then it can be closed
                pass
            p.stdout.close()
            p.stderr.close()
        self.assertEqual(self.sim.state()["dial"]["log"], ["POST"])

    def test_dial_stumbling_isnt_taken_for_the_tv_being_off(self):
        self.home.tv(self.sim.host, MAC)   # a MAC to wake it with, were it off
        self.sim.set(dial_errors=1)
        out, err = self.play_until(lambda: self.sim.state()["dial"]["screen"], "a screen id from DIAL")
        self.assertNotIn(b"the TV is off", out)
        self.assertEqual(self.sim.state()["dial"]["log"], ["POST"])


class Inputs(lg.LGTestCase):
    def test_inputs(self):
        # HDMI_1 has a device plugged in but no signal: a real TV says connected: false and
        # hdmiPlugIn: true for it, which isn't "nothing connected"
        self.ok("input", out=b"HDMI_1       Game Console\n"
                             b"HDMI_2       PC\n"
                             b"HDMI_3       HDMI 3   (nothing connected)\n"
                             b"HDMI_4       HDMI 4   (nothing connected)\n")

    def test_what_counts_as_connected(self):
        self.sim.set(inputs={"HDMI_1": {"connected": False, "hdmiPlugIn": False},
                             "HDMI_3": {"connected": True, "hdmiPlugIn": False}})
        self.ok("hdmi", out=b"HDMI_1       Game Console   (nothing connected)\n"
                            b"HDMI_2       PC\n"
                            b"HDMI_3       HDMI 3\n"
                            b"HDMI_4       HDMI 4   (nothing connected)\n")

    def test_switch_by_number_id_or_label(self):
        for arg, want in (("2", "HDMI_2 (PC)"), ("hdmi_1", "HDMI_1 (Game Console)"), ("game", "HDMI_1 (Game Console)"),
                          ("pc", "HDMI_2 (PC)"), ("4", "HDMI_4 (HDMI 4)")):
            with self.subTest(arg=arg):
                self.ok("input", arg, out=f"switched to {want}\n".encode())
                self.assertEqual(self.sim.state()["app"], "com.webos.app." + want.split()[0].lower().replace("_", ""))

    def test_no_such_input(self):
        self.fails("input", "9", err=b"lgtv: no input matching '9'; see: beam tv input\n")
        self.fails("input", "dvd", err=b"lgtv: no input matching 'dvd'; see: beam tv input\n")
        self.assertEqual(self.sim.state()["app"], LIVETV)


class Errors(lg.LGTestCase):
    def test_a_refused_request(self):
        # Current firmware answers some requests with a 401 error (getCurrentSWInformation
        # always, whatever the manifest asks for); lgtv says what the TV said
        self.sim.set(errors={"ssap://audio/getVolume": "401 insufficient permissions"})
        self.fails("vol", err=b"lgtv: vol failed: 401 insufficient permissions\n")
        self.sim.set(errors={"ssap://com.webos.applicationManager/listLaunchPoints": "401 insufficient permissions"})
        self.fails("apps", err=b"lgtv: apps failed: 401 insufficient permissions\n")

    def test_a_request_the_tv_never_answers(self):
        self.sim.set(unanswered=["ssap://audio/getVolume"])
        start = time.monotonic()
        self.fails("vol", err=b"lgtv: vol failed: the TV didn't answer\n", timeout=60)
        self.assertLess(time.monotonic() - start, 30)

    def test_no_tv_set_up(self):
        self.home.config.write_text("")
        self.fails("vol", err=b"lgtv: can't find the TV (LGwebOSTV.local); set LGTV_HOST\n")
        self.fails("host", err=b"lgtv: can't find the TV (LGwebOSTV.local); set LGTV_HOST\n")

    def test_unknown_command(self):
        self.fails("frob", err=b"lgtv: unknown command 'frob'; " + lg.SEE_HELP + b"\n")


class Harness(lg.LGTestCase):
    """The test setup itself: it must never touch the real home, nor go through a proxy."""

    def test_the_start_up_probe_runs_in_a_scratch_home(self):
        # lgtv moves an old ~/.config/lgtv into Beam's settings before it reads --help
        with tempfile.TemporaryDirectory() as tmp:
            env = lg.probe_env(tmp)
            for name in ("HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME"):
                self.assertTrue(env[name].startswith(tmp), name)
            self.assertFalse(env["UV_CACHE_DIR"].startswith(tmp))   # uv's cache stays the real one

    def test_simulator_requests_never_go_through_a_proxy(self):
        # The simulator's 127.x.y.z address isn't in NO_PROXY's 127.0.0.1; a dead proxy must not matter
        dead = "http://127.0.0.1:9"
        with mock.patch.dict(os.environ, {"http_proxy": dead, "HTTP_PROXY": dead, "no_proxy": "", "NO_PROXY": ""}), \
                mock.patch.object(urllib.request, "_opener", None):
            self.assertEqual(self.sim.state()["power"], "Active")

    def test_a_wake_that_cant_listen_leaves_the_tv_off(self):
        self.sim.set(power="off")
        lg.wait_for(lambda: self.sim.state()["power"] == "off", what="the TV to turn off")
        squatter = socket.socket()
        # SO_REUSEADDR: the simulator's own closed connections on 3000 may still be in
        # TIME_WAIT, which would refuse a plain bind ("address already in use"); it still
        # can't share the port with a listener, so the wake below finds it taken
        squatter.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        try:
            squatter.bind((self.sim.host, 3000))
            squatter.listen()
            self.sim.set(power="Active")
            self.assertEqual(self.sim.state()["power"], "off")   # not "Active" with nothing listening
        finally:
            squatter.close()
        self.sim.set(power="Active")   # and the next wake works
        self.assertEqual(self.sim.state()["power"], "Active")


if __name__ == "__main__":
    unittest.main()
