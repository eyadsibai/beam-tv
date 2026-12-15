"""beam's contract on an Android TV: every command beam does on one, byte for byte.

Each test runs the real `beam` (.local/bin/beam, copied into a scratch install with its
share/beam and beam-core beside it) in a scratch home against the remote-v2 simulator
(core/cmd/atv-sim) and the stub adb (tests/stubs/adb.py), and checks stdout and stderr byte
for byte, the exit code, what the simulator saw and what adb was run with. With BEAM_IMPL=go
only: the Python androidtv these were first checked against is gone (#100, part 5), and what
it printed is what they expect, but for the commands its hints name, which are beam's now.
See androidtv_harness.py.

The places the Go driver differs from androidtv on purpose are Differences and Leaks, whose
tests say what androidtv did: what the TV reports as an error is never echoed, a link app
couldn't open isn't quoted, a certificate without its key is "not paired yet", app --params is
refused, a different device at the TV's address is refused, a TV paired by address gets its
own MAC address, a connection lost partway is an error (in the pipe too), text: isn't a key,
and what Android TV can't do is said as beam says it for every TV. FromPython holds beam to
the pairing and settings androidtv saved. Messages carrying a library's or the OS's words
(`(<why>)`) are pinned by their shape. Nothing here reaches past loopback.
"""
import io
import json
import os
import pathlib
import re
import shutil
import signal
import struct
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import zlib

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import androidtv_harness as atv  # noqa: E402
import harness  # noqa: E402
from androidtv_harness import LAUNCHER, MAC, NAME, BeamTestCase, fixture, wait_for  # noqa: E402

STATUS = b"tv:      Sony BRAVIA 4K VH2\npower:   Active\napp:     com.google.android.tvlauncher\nvolume:  25\n"
STANDBY = b"tv:      Sony BRAVIA 4K VH2\npower:   Standby\napp:     ?\nvolume:  25\n"
NOWHERE = "127.0.0.9"   # a loopback address nothing answers on
PLAYING_13 = (b"title:   Stranger Things, Chapter One: The Vanishing\nchannel: Season 1\nstate:   paused\n"
              b"position: 30:34\n")
MARKET = "market://launch?id="
PLAY_STORE_HINT = ("; Android TV opens apps by package through the Play Store, so it has to be there and know "
                   "the app")
# The apps Beam knows on an Android TV, by name (core/internal/shared/apps), as beam apps --all
# lists them without network debugging
KNOWN = {"Netflix": "com.netflix.ninja", "YouTube": "com.google.android.youtube.tv",
         "Prime Video": "com.amazon.amazonvideo.livingroom", "Plex": "com.plexapp.android", "Shahid": "net.mbc.shahidTV",
         "OSN+": "com.osn.go", "Disney+": "com.disney.disneyplus", "Max": "com.wbd.stream",
         "Apple TV": "com.apple.atve.androidtv.appletv", "Crunchyroll": "com.crunchyroll.crunchyroid",
         "Paramount+": "com.cbs.ott", "Hulu": "com.hulu.livingroomplus", "DAZN": "com.dazn", "Pluto TV": "tv.pluto.android",
         "MUBI": "com.mubi", "Twitch": "tv.twitch.android.app", "Spotify": "com.spotify.tv.android", "Anghami": "com.anghami",
         "YouTube Music": "com.google.android.youtube.tvmusic", "Jellyfin": "org.jellyfin.androidtv",
         "Kodi": "org.xbmc.kodi", "VLC": "org.videolan.vlc", "Moonlight": "com.limelight"}
TOKEN_LINK = "https://example.com/watch?token=s3cr3t-t0ken"
# The stub adb's player (position=, step=): one session, com.example.player's
PLAYER = {"dump_head": "  Sessions Stack - have 1 sessions:\n    Player com.example.player/Player (userId=0)\n"}


def err(msg):
    return f"androidtv: {msg}\n".encode()


def another_device(host, name):
    return err(f"a different device answers at {host} than the one saved for {name}. If it's the right TV, pair it "
               f"again with: beam -t {name} pair")


def needs_adb(what):
    return err(f"{what} needs network debugging (ADB) on the TV. Set it up once with: beam -t living tv adb setup")


def not_reachable(host):
    return re.compile(rb"\Aandroidtv: TV at " + re.escape(host.encode()) + rb" not reachable \(.+\)\. Is it on\? "
                      rb"Try: beam on\n\Z")


def jq(obj):
    """obj as jq prints it (which for these values is json.dumps with an indent of 2)."""
    return (json.dumps(obj, indent=2, ensure_ascii=False) + "\n").encode()


def no_speaker():
    return {"id": "", "kind": "", "host": "", "reachable": False, "volume": None, "muted": False, "playback": ""}


def png(width, height, pixel):
    """A small RGBA PNG of one colour, as screencap writes."""
    raw = (b"\x01" + bytes(pixel) + b"\x00" * (4 * (width - 1))) * height

    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 6, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b""))


def repair(tc):
    """Paired afresh, as the tests after tc's expect."""
    tc.sim.reset()
    tc.home.tv()
    p = tc.pair_with_code(tc.home, "tv", "pair")
    tc.assertEqual(p.returncode, 0, p.stderr)


class AdbMixin:
    """The TV's line with adb=1, and what the stub adb is run with."""

    def with_adb(self, **files):
        self.home.tv(adb=True)
        self.home.adb(**files)

    @property
    def serial(self):
        return f"{self.sim.host}:5555"

    def connect_calls(self):
        """A first adb call: not connected yet, so connect, then check it's listed."""
        return [["devices"], ["connect", self.serial], ["devices"]]

    def shell(self, cmd):
        return ["-s", self.serial, "shell", cmd]

    def assertAdb(self, calls):
        self.assertEqual(self.home.adb_calls(), calls)
        self.assertEqual(set(self.home.adb_env()), {"ADB_MDNS=0"} if calls else set(),
                         "adb runs with ADB_MDNS=0 under BEAM_NO_DISCOVERY")


# ---------- status ----------

class Status(AdbMixin, BeamTestCase):
    def test_status(self):
        self.ok("status", out=STATUS)
        self.assertEqual(self.sim.keys(), [])

    def test_status_with_a_speaker(self):
        # its line comes after the TV's (nothing answers at its address); beam tv status is the TV's alone
        harness.core_for_the_speaker(self, self.home)
        self.home.tvs(("living", self.home.line() + " speaker=den"))
        with self.home.config.open("a") as f:
            f.write('BEAM_SPEAKER_den="heos 127.0.0.1 port=1"\n')
        self.ok("status", out=STATUS + b"heos:    volume ?\n")
        self.ok("tv", "status", out=STATUS)

    def test_tv_status(self):
        self.ok("tv", "status", out=STATUS)

    def test_standby(self):
        # androidtv status exits 1 in standby, after printing it; beam status still exits 0
        self.sim.set(power="standby")
        self.ok("status", out=STANDBY)
        self.fails("tv", "status", out=STANDBY, err=b"")

    def test_unreachable(self):
        self.home.tv(host=NOWHERE)
        self.ok("status", err=not_reachable(NOWHERE))
        self.fails("tv", "status", err=not_reachable(NOWHERE))

    def test_a_tv_that_never_answers(self):
        # The connection is taken but nothing said: status gives it 4 s (androidtv gave it 10)
        self.sim.set(silent=["api"])
        began = time.monotonic()
        self.ok("status", err=err(f"TV at {self.sim.host} not reachable (no answer). Is it on? Try: beam on"))
        self.assertLess(time.monotonic() - began, 9)

    def test_a_tv_that_doesnt_say_its_volume(self):
        # androidtv waits 2 s for the volume, then leaves the line out
        self.sim.set(volume=None)
        self.ok("status", out=STATUS.replace(b"volume:  25\n", b""))

    def test_muted(self):
        self.sim.set(muted=True, volume=7)
        self.ok("status", out=STATUS.replace(b"volume:  25\n", b"volume:  7 (muted)\n"))

    def test_another_app(self):
        self.sim.set(app="com.netflix.ninja")
        self.ok("status", out=STATUS.replace(LAUNCHER.encode(), b"com.netflix.ninja"))

    def test_a_tv_with_no_vendor(self):
        # The name is the vendor and model the TV gives, whichever it gives; none: the address
        self.sim.set(vendor="", model="Chromecast")
        self.ok("status", out=STATUS.replace(b"Sony BRAVIA 4K VH2", b"Chromecast"))
        self.sim.set(vendor="", model="")
        self.ok("status", out=STATUS.replace(b"Sony BRAVIA 4K VH2", self.sim.host.encode()))

    def test_not_paired(self):
        keys = self.home.keys_dir
        saved = {p.name: p.read_bytes() for p in keys.iterdir()}
        self.addCleanup(lambda: [(keys / n).write_bytes(b) for n, b in saved.items()])
        (keys / "androidtv-cert.pem").unlink()
        self.ok("status", err=err("not paired yet. Run: beam -t living pair"))
        self.assertEqual(self.sim.state()["connections"], 0)

    def test_a_tv_that_forgot_this_machine(self):
        self.addCleanup(repair, self)
        self.sim.set(forget_client=True)
        self.ok("status", err=err("the TV doesn't know this machine any more; pair again: beam -t living pair"))
        self.assertEqual(self.sim.state()["refused"], 1)

    def test_androidtv_host_points_it_elsewhere(self):
        # ANDROIDTV_HOST is for one run: status doesn't save it as the TV's address. Ports
        # come from the TV's line only for the TV at that line's address.
        before = self.home.config.read_text()
        self.ok("status", out=STATUS, env={"ANDROIDTV_HOST": self.sim.host})
        self.fails("tv", "status", err=not_reachable(NOWHERE), env={"ANDROIDTV_HOST": NOWHERE})
        self.assertEqual(self.home.config.read_text(), before)

    def test_with_adb_whats_playing(self):
        self.with_adb(dump=fixture("adb", "uptime.txt") + fixture("adb", "dumpsys-media_session-13.txt"))
        self.ok("status", out=STATUS + PLAYING_13)
        self.assertAdb(self.connect_calls() + [self.shell("cat /proc/uptime; dumpsys media_session")])

    def test_with_adb_nothing_playing(self):
        self.with_adb(dump=fixture("adb", "uptime.txt"))
        self.ok("status", out=STATUS)

    def test_with_adb_on_a_slow_tv(self):
        # What plays has 4 s, so an adb that hangs doesn't hold the bar up; the log says it's left out
        self.with_adb(dump=fixture("adb", "uptime.txt") + fixture("adb", "dumpsys-media_session-13.txt"), slow="5")
        self.ok("status", out=STATUS, env={"BEAM_LOG_DEBUG": "1"})
        self.assertIn("androidtv: status leaves out what plays: no answer over adb in time",
                      (self.home.state / "beam.log").read_text())

    def test_with_adb_that_cant_reach_the_tv(self):
        # adb never fails status
        self.with_adb(connect="failed to connect to '127.0.0.1:5555': Connection refused")
        self.ok("status", out=STATUS)
        self.assertAdb([["devices"], ["connect", self.serial]])

    def test_with_adb_in_standby(self):
        # adb isn't asked when the TV is in standby
        self.with_adb(dump=fixture("adb", "dumpsys-media_session-13.txt"))
        self.sim.set(power="standby")
        self.ok("status", out=STANDBY)
        self.assertAdb([])

    def json(self, **tv):
        want = {"tv": {"id": "living", "backend": "androidtv", "reachable": True, "power": "Active", "app": LAUNCHER,
                       "name": "Sony BRAVIA 4K VH2", "app_name": "Tvlauncher", "app_builtin": "", "on": True,
                       "screen_off": False, "volume": 25, "muted": False, "sleep_at": None, "sleep_in": None,
                       "playing": None},
                "speaker": no_speaker(), "screen": {}, "setup": {"configured": True},
                "tvs": [{"id": "living", "kind": "androidtv", "host": self.sim.host, "speaker": "", "sonos": "",
                         "current": True, "sleep_at": None, "sleep_in": None}],
                "speakers": [], "scenes": [], "sonos": no_speaker()}
        want["tv"].update(tv)
        return want

    def test_json(self):
        self.ok("status", "--json", out=jq(self.json()))

    def test_json_known_app(self):
        self.sim.set(app="com.netflix.ninja")
        self.ok("status", "--json", out=jq(self.json(app="com.netflix.ninja", app_name="Netflix")))

    def test_json_in_standby(self):
        # The name and power, but not reachable (androidtv status exits 1), so not on
        self.sim.set(power="standby")
        self.ok("status", "--json", out=jq(self.json(reachable=False, power="Standby", app="?", app_name="",
                                                     on=False)))

    def test_json_unreachable(self):
        self.home.tv(host=NOWHERE)
        want = self.json(reachable=False, power="", app="", name="", app_name="", on=False, volume=None)
        want["tvs"][0]["host"] = NOWHERE
        self.ok("status", "--json", out=jq(want))

    def test_json_with_adb_playing(self):
        self.with_adb(dump=fixture("adb", "uptime.txt") + fixture("adb", "dumpsys-media_session-12.txt"))
        p = self.beam("status", "--json")
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        # Today: the foreground app (the remote's), not the app that plays; no duration
        self.assertEqual(json.loads(p.stdout)["tv"]["playing"],
                         {"app": LAUNCHER, "title": "Never Gonna Give You Up", "channel": "Rick Astley",
                          "state": "playing", "position": 75, "duration": None})


# ---------- power ----------

class Power(BeamTestCase):
    def test_on_when_on(self):
        self.ok("on", out=b"on\n")
        self.assertEqual(self.sim.keys(), [])

    def test_on_from_standby(self):
        # POWER toggles, so it's pressed only knowing the TV is in standby
        self.sim.set(power="standby")
        self.ok("on", out=b"on\n")
        self.assertEqual(self.sim.keys(), ["POWER"])
        self.assertEqual(self.sim.state()["power"], "on")

    def test_tv_on(self):
        self.sim.set(power="standby")
        self.ok("tv", "on", out=b"on\n")
        self.assertEqual(self.sim.keys(), ["POWER"])

    def test_off(self):
        self.ok("off")
        self.assertEqual(self.sim.keys(), ["POWER"])
        self.assertEqual(self.sim.state()["power"], "standby")

    def test_off_in_standby_presses_nothing(self):
        self.sim.set(power="standby")
        self.ok("off")
        self.assertEqual(self.sim.keys(), [])

    def test_on_unreachable_on_this_machine(self):
        # Wake-on-LAN for a TV at a loopback address would leave this machine: refused
        self.home.tv(host=NOWHERE)
        self.fails("on", err=err(f"the TV at {NOWHERE} doesn't answer; it's on this machine, so there's "
                                 "nothing to wake over the network"))

    def test_on_unreachable_no_mac(self):
        self.home.tv(host=NOWHERE, mac=None)
        self.fails("on", err=err("the TV doesn't answer and no MAC address is saved for Wake-on-LAN"))

    def test_on_unreachable_elsewhere(self):
        self.fails("on", env={"ANDROIDTV_HOST": NOWHERE},
                   err=err(f"the TV at {NOWHERE} doesn't answer, and Wake-on-LAN needs its MAC address, which is "
                           "only saved for the configured TV (ANDROIDTV_HOST points elsewhere)"))

    def test_off_unreachable(self):
        self.home.tv(host=NOWHERE)
        self.fails("off", err=not_reachable(NOWHERE))


# ---------- volume ----------

class Volume(BeamTestCase):
    def test_vol(self):
        self.ok("vol", out=b"25\n")
        self.ok("tv", "vol", out=b"25\n")
        self.ok("tv", "volume", out=b"25\n")

    def test_vol_n_up(self):
        self.ok("vol", "30", out=b"30\n")
        self.assertEqual(self.sim.keys(), ["VOLUME_UP"] * 5)

    def test_vol_n_down(self):
        self.ok("vol", "22", out=b"22\n")
        self.assertEqual(self.sim.keys(), ["VOLUME_DOWN"] * 3)

    def test_vol_n_already_there(self):
        self.ok("vol", "25", out=b"25\n")
        self.assertEqual(self.sim.keys(), [])

    def test_vol_n_past_the_max(self):
        self.sim.set(volume=97)
        self.ok("vol", "150", out=b"100\n")
        self.assertEqual(self.sim.keys(), ["VOLUME_UP"] * 3)

    def test_vol_steps_are_paced(self):
        # 60 ms between volume steps
        self.ok("vol", "28", out=b"28\n")
        at = [k["at"] for k in self.sim.state()["keys"]]
        self.assertEqual(len(at), 3)
        self.assertTrue(all(b - a >= 0.05 for a, b in zip(at, at[1:], strict=False)), at)

    def test_up_and_down(self):
        for arg, key in (("up", "VOLUME_UP"), ("+", "VOLUME_UP"), ("down", "VOLUME_DOWN"), ("-", "VOLUME_DOWN")):
            with self.subTest(arg=arg):
                self.sim.reset()
                self.ok("vol", arg)
                self.assertEqual(self.sim.keys(), [key])

    def test_no_level(self):
        # A TV that doesn't say its volume: ? and up/down only (androidtv waits 2 s for it)
        self.sim.set(volume=None)
        self.ok("vol", out=b"?\n")
        self.fails("vol", "5", err=err("the TV didn't say its volume, so it can't be set to a number; use vol up "
                                       "/ down"))
        self.ok("vol", "up")
        self.assertEqual(self.sim.keys(), ["VOLUME_UP"])

    def test_bad_argument(self):
        self.fails("vol", "loud", err=err("usage: beam tv vol [N|up|down]"))
        self.assertEqual(self.sim.keys(), [])

    def test_mute_and_unmute(self):
        self.ok("mute")
        self.assertEqual(self.sim.keys(), ["VOLUME_MUTE"])
        self.assertTrue(self.sim.state()["muted"])
        self.ok("mute")   # already muted: no second toggle
        self.assertEqual(self.sim.keys(), ["VOLUME_MUTE"])
        self.ok("unmute")
        self.assertEqual(self.sim.keys(), ["VOLUME_MUTE"] * 2)
        self.ok("unmute")
        self.assertEqual(self.sim.keys(), ["VOLUME_MUTE"] * 2)
        self.assertFalse(self.sim.state()["muted"])

    def test_mute_when_the_tv_doesnt_say(self):
        # Unknown: the key is pressed either way
        self.sim.set(volume=None)
        self.ok("mute")
        self.ok("unmute")
        self.assertEqual(self.sim.keys(), ["VOLUME_MUTE"] * 2)

    def test_unreachable(self):
        self.home.tv(host=NOWHERE)
        self.fails("vol", err=not_reachable(NOWHERE))


# ---------- keys and inputs ----------

class Keys(BeamTestCase):
    def test_shared_names(self):
        self.ok("key", "up", "OK", "back", "home", "volumeup", "red", "5", "playpause", "exit", "channelup")
        self.assertEqual(self.sim.keys(), ["DPAD_UP", "DPAD_CENTER", "BACK", "HOME", "VOLUME_UP", "PROG_RED", "5",
                                           "MEDIA_PLAY_PAUSE", "BACK", "CHANNEL_UP"])

    def test_android_names_pass_through(self):
        self.ok("key", "KEYCODE_SETTINGS", "dpad_left", "channel_down", "keycode_tv_input_hdmi_3")
        self.assertEqual(self.sim.keys(), ["SETTINGS", "DPAD_LEFT", "CHANNEL_DOWN", "TV_INPUT_HDMI_3"])

    def test_keys_are_paced(self):
        # 120 ms after every key
        self.ok("key", "up", "down", "left", "right")
        at = [k["at"] for k in self.sim.state()["keys"]]
        self.assertEqual(len(at), 4)
        self.assertTrue(all(b - a >= 0.1 for a, b in zip(at, at[1:], strict=False)), at)

    def test_unknown_key(self):
        # Today: the keys before it go out, then it stops
        self.fails("key", "up", "nonsense", "down", err=err("unknown key 'nonsense'"))
        self.assertEqual(self.sim.keys(), ["DPAD_UP"])

    def test_no_key(self):
        self.fails("key", err=err("usage: beam tv key UP|DOWN|ENTER|BACK|HOME|... (several allowed)"))

    def test_input(self):
        self.ok("input")
        self.ok("input", "2")
        self.ok("tv", "hdmi", "4")
        self.assertEqual(self.sim.keys(), ["TV_INPUT", "TV_INPUT_HDMI_2", "TV_INPUT_HDMI_4"])

    def test_bad_input(self):
        for arg in ("9", "0", "hdmi"):
            with self.subTest(arg=arg):
                self.fails("input", arg, err=err("usage: beam tv input [1-4]"))
        self.assertEqual(self.sim.keys(), [])

    def test_media_keys(self):
        for args in (("play",), ("pause",), ("stop",), ("ff",), ("rew",), ("tv", "next"), ("tv", "prev")):
            self.ok(*args)
        self.assertEqual(self.sim.keys(), ["MEDIA_PLAY", "MEDIA_PAUSE", "MEDIA_STOP", "MEDIA_FAST_FORWARD",
                                           "MEDIA_REWIND", "MEDIA_NEXT", "MEDIA_PREVIOUS"])

    def test_foreground(self):
        self.ok("tv", "foreground", out=f"{LAUNCHER}\n".encode())
        self.sim.set(power="standby")
        self.ok("tv", "foreground", out=b"\n")

    def test_host(self):
        self.ok("tv", "host", out=f"{self.sim.host}\n".encode())
        self.ok("tv", "host", out=f"{NOWHERE}\n".encode(), env={"ANDROIDTV_HOST": NOWHERE})

    def test_a_tv_name_first(self):
        self.ok("living", "key", "up")
        self.ok("liv", "vol", out=b"25\n")
        self.ok("-t", "living", "key", "down")
        self.assertEqual(self.sim.keys(), ["DPAD_UP", "DPAD_DOWN"])


# ---------- apps ----------

class Apps(AdbMixin, BeamTestCase):
    def test_known(self):
        self.ok("app", "netflix")
        self.ok("app", "Prime Video")
        self.ok("tv", "launch", "plex")
        self.assertEqual(self.sim.state()["launches"],
                         [MARKET + "com.netflix.ninja", MARKET + "com.amazon.amazonvideo.livingroom",
                          MARKET + "com.plexapp.android"])
        self.assertEqual(self.sim.state()["app"], "com.plexapp.android")

    def test_a_prefix(self):
        self.ok("app", "jelly")
        self.assertEqual(self.sim.state()["launches"], [MARKET + "org.jellyfin.androidtv"])

    def test_an_ambiguous_prefix(self):
        # YouTube and YouTube Music
        self.fails("app", "you", err=err("no app called 'you' that Beam knows; give its package name (e.g. "
                                         "com.example.app; see: beam -t living tv apps), or set up network debugging "
                                         "(beam -t living tv adb setup) so any installed app opens by name"))

    def test_a_package_or_a_link(self):
        self.ok("app", "com.example.app")
        self.ok("app", TOKEN_LINK)
        self.assertEqual(self.sim.state()["launches"], [MARKET + "com.example.app", TOKEN_LINK])

    def test_usage(self):
        self.fails("app", err=err("usage: beam tv app <name|package|url>   (see: beam tv apps)"))

    def test_refused(self):
        self.sim.set(refuse_link=1)
        self.fails("app", "netflix", err=err("the TV couldn't open com.netflix.ninja" + PLAY_STORE_HINT))
        self.fails("app", "com.example.app", err=err("the TV couldn't open com.example.app" + PLAY_STORE_HINT))

    def test_with_adb_a_known_app_still_goes_through_the_remote(self):
        self.with_adb()
        self.ok("app", "jellyfin")
        self.assertEqual(self.sim.state()["launches"], [MARKET + "org.jellyfin.androidtv"])
        self.assertAdb([])

    def test_with_adb_any_installed_app_by_name(self):
        self.with_adb(components=fixture("adb", "query-activities.txt"))
        self.ok("app", "settings")
        self.assertEqual(self.sim.state()["launches"], [])
        launches = "cmd package query-activities --components -a android.intent.action.MAIN -c " \
                   "android.intent.category.LEANBACK_LAUNCHER"
        self.assertAdb(self.connect_calls() + [
            self.shell(launches),
            self.shell("monkey -p com.android.tv.settings -c android.intent.category.LEANBACK_LAUNCHER 1")])

    def test_with_adb_an_ambiguous_name(self):
        self.with_adb(components="com.a.player/.Main\norg.b.player/.Main\n")
        self.fails("app", "play", err=err("'play' could be com.a.player, org.b.player; give the package name"))

    def test_with_adb_not_installed(self):
        self.with_adb(components=fixture("adb", "query-activities.txt"))
        self.fails("app", "nothing", err=err("no app called 'nothing' is installed on the TV (see: beam -t living tv apps)"))

    def test_with_adb_a_refused_package_opens_over_adb(self):
        self.with_adb()
        self.sim.set(refuse_link=1)
        self.ok("app", "com.example.app")
        self.assertEqual(self.sim.state()["launches"], [MARKET + "com.example.app"])
        self.assertAdb(self.connect_calls() + [
            self.shell("monkey -p com.example.app -c android.intent.category.LEANBACK_LAUNCHER 1")])

    def test_with_adb_a_refused_package_adb_cant_open_either(self):
        self.with_adb(monkey="** No activities found to run, monkey aborted.")
        self.sim.set(refuse_link=1)
        self.fails("app", "com.example.app", err=err("the TV couldn't open com.example.app" + PLAY_STORE_HINT))

    def test_apps_without_adb(self):
        table = "".join(f"{label:<14} {pkg}\n" for label, pkg in KNOWN.items()).encode()
        note = err("").replace(b"androidtv: \n", b"") + (
            b"(the apps Beam knows by name; with network debugging it lists what's installed: "
            b"beam -t living tv adb setup)\n")
        self.ok("apps", "--all", out=table, err=note)
        self.ok("tv", "apps", out=table, err=note)
        self.fails("apps", "--all", "--json", err=needs_adb("listing the installed apps"))
        self.fails("tv", "apps", "--json", err=needs_adb("listing the installed apps"))
        self.fails("tv", "apps", "--other", err=err("usage: beam tv apps [--json]"))

    def test_apps_with_adb(self):
        self.with_adb(components=fixture("adb", "query-activities.txt"))
        self.ok("apps", "--all", out=b"Jellyfin                 org.jellyfin.androidtv\n"
                                     b"Netflix                  com.netflix.ninja\n"
                                     b"Plex                     com.plexapp.android\n"
                                     b"Settings                 com.android.tv.settings\n"
                                     b"YouTube                  com.google.android.youtube.tv\n")
        listed = [{"id": "com.google.android.youtube.tv", "name": "YouTube"},
                  {"id": "com.netflix.ninja", "name": "Netflix"}, {"id": "com.plexapp.android", "name": "Plex"},
                  {"id": "com.android.tv.settings", "name": "Settings"},
                  {"id": "org.jellyfin.androidtv", "name": "Jellyfin"}]
        self.ok("tv", "apps", "--json", out=(json.dumps(listed) + "\n").encode())
        self.ok("apps", "--all", "--json", out=jq([{"id": a["id"], "title": a["name"]} for a in listed]))

    def test_apps_with_adb_before_android_9(self):
        # No --components: the apps installed beside the system's
        self.with_adb(packages="package:com.example.one\npackage:org.example.two\n")
        self.ok("tv", "apps", out=b"One                      com.example.one\nTwo                      org.example.two\n")


# ---------- links, YouTube and typing ----------

class Unsupported(BeamTestCase):
    """A TV whose remote service lacks a feature: androidtvremote2's fixed words, as before."""

    STORAGE = (" Try clearing the storage of the Android TV Remote Service system app. On the Android TV device, go to "
               "Settings > Apps > See all apps > Show system apps. Then, select Android TV Remote Service > Storage > "
               "Clear data/storage.")
    KEYS = "the TV reported an error: Device doesn't support sending keys." + STORAGE
    LINKS = "the TV reported an error: Device doesn't support sending app links." + STORAGE

    def test_no_keys(self):
        self.sim.set(features=atv.FEATURES & ~0x2)
        self.ok("key", "up", err=err(self.KEYS))
        self.ok("vol", out=b"25\n", err=err(self.KEYS))
        self.ok("on", out=b"on\n", err=err(self.KEYS))

    def test_no_app_links(self):
        self.sim.set(features=atv.FEATURES & ~0x200)
        self.ok("key", "up", err=err(self.LINKS))
        # a launch starts afresh: what the TV said before it isn't about it
        self.ok("app", "netflix")
        self.ok("youtube", "dQw4w9WgXcQ")

    def test_neither(self):
        self.sim.set(features=atv.FEATURES & ~0x202)
        self.ok("status", out=STATUS, err=err(self.KEYS) + err(self.LINKS))


class Links(BeamTestCase):
    def test_open(self):
        self.ok("open", TOKEN_LINK)
        self.assertEqual(self.sim.state()["launches"], [TOKEN_LINK])

    def test_open_stdin(self):
        self.ok("open", "--stdin", input=f"{TOKEN_LINK}\n".encode())
        self.assertEqual(self.sim.state()["launches"], [TOKEN_LINK])

    def test_open_usage(self):
        self.fails("tv", "open", err=err("usage: beam tv open <url> | --stdin"))

    def test_a_refused_link_is_never_quoted(self):
        self.sim.set(refuse_link=1)
        self.fails("open", TOKEN_LINK, err=err("the TV couldn't open the link"))

    def test_youtube(self):
        self.ok("youtube", "dQw4w9WgXcQ")
        self.ok("youtube", "https://youtu.be/dQw4w9WgXcQ?t=42")
        self.ok("youtube", "--stdin", input=b"https://www.youtube.com/watch?v=dQw4w9WgXcQ\n")
        self.assertEqual(self.sim.state()["launches"], ["https://www.youtube.com/watch?v=dQw4w9WgXcQ",
                                                        "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=42s",
                                                        "https://www.youtube.com/watch?v=dQw4w9WgXcQ"])

    def test_youtube_bad_link(self):
        self.fails("youtube", "notalink!!", err=err("can't find a YouTube video id in the link"))
        self.assertEqual(self.sim.state()["launches"], [])

    def test_youtube_refused(self):
        self.sim.set(refuse_link=1)
        self.fails("youtube", "dQw4w9WgXcQ", err=err("the TV couldn't open the YouTube link"))


class Typing(AdbMixin, BeamTestCase):
    def edits(self):
        return [(e["text"], e["start"], e["end"], e["insert"]) for e in self.sim.state()["edits"]]

    def test_type(self):
        self.ok("type", "hello", "wörld")
        self.assertEqual(self.edits(), [("hello wörld", 11, 11, 1)])
        self.assertEqual(self.sim.keys(), [])

    def test_type_enter(self):
        self.ok("type", "--enter", "hi")
        self.assertEqual(self.edits(), [("hi", 2, 2, 1)])
        self.assertEqual(self.sim.keys(), ["DPAD_CENTER"])

    def test_type_stdin(self):
        # As it came, spaces and all, without its line ending
        self.ok("type", "--stdin", input=b"  two  spaces \n")
        self.assertEqual(self.edits(), [("  two  spaces ", 14, 14, 1)])

    def test_usage(self):
        self.fails("type", err=err("usage: beam tv type [--enter] [--adb] <text> | --stdin"))

    def test_the_counters_follow_the_tv(self):
        self.sim.set(ime_field=True)
        self.ok("type", "x")
        e = self.sim.state()["edits"][0]
        self.assertEqual(e["field_counter"], 1)
        self.assertEqual(e["ime_counter"], self.sim.state()["ime_counter"])   # the one the TV said

    def test_adb_without_adb(self):
        self.fails("type", "--adb", "hello", err=needs_adb("typing with --adb"))
        self.assertEqual(self.edits(), [])

    def test_adb_takes_ascii_only(self):
        self.fails("type", "--adb", "héllo", err=err("typing over adb takes plain ASCII letters, digits and "
                                                    "punctuation only"))

    def test_adb(self):
        self.with_adb()
        self.ok("type", "--adb", "hello there")
        self.assertEqual(self.edits(), [])
        self.assertAdb(self.connect_calls() + [self.shell("input text hello%sthere")])

    def test_with_adb_and_no_field_the_tv_announced(self):
        self.with_adb()
        self.ok("type", "50%s off")
        self.assertAdb(self.connect_calls() + [self.shell("input text 50%"), self.shell("input text s%soff")])

    def test_with_adb_and_a_field_the_tv_announced(self):
        self.with_adb()
        self.sim.set(ime_field=True)
        self.ok("type", "hello")
        self.assertEqual(self.edits(), [("hello", 5, 5, 1)])
        self.assertAdb([])

    def test_with_adb_text_adb_cant_type(self):
        self.with_adb()
        self.ok("type", "héllo")
        self.assertEqual(self.edits(), [("héllo", 5, 5, 1)])
        self.assertAdb([])


# ---------- pairing ----------

class Pairing(BeamTestCase):
    """beam tv pair. BeamPair runs each of these as beam pair."""

    PROMPT = f"pairing with {NAME}. The TV shows a 6-character code.\ncode: ".encode()
    ARGS = ("tv", "pair")

    def setUp(self):
        super().setUp()
        self.addCleanup(repair, self)

    def pair(self, *args, **kw):
        return self.pair_with_code(self.home, *(args or self.ARGS), **kw)

    def check_pair(self, p, code, out, err, args=None):
        self.check(p, code, out, err, args or self.ARGS)

    def test_pair(self):
        self.sim.set(clear=True)
        self.check_pair(self.pair(), 0, self.PROMPT + b"paired.\n", b"")
        self.assertEqual(self.sim.state()["pairings"], [{"client": "Beam", "service": "atvremote"}])
        self.ok("status", out=STATUS)

    def test_beam_pair(self):
        self.check_pair(self.pair("pair"), 0, self.PROMPT + b"paired.\n", b"", ("pair",))

    def test_lower_case(self):
        self.check_pair(self.pair(codes=[str.lower]), 0, self.PROMPT + b"paired.\n", b"")

    def test_a_wrong_code_then_the_right_one(self):
        def flip(c):   # the first byte, which is the secret's: refused before anything is sent
            return f"{(int(c[:2], 16) + 1) % 256:02X}{c[2:]}"
        self.check_pair(self.pair(codes=[flip, str]), 0,
                        self.PROMPT + b"that code didn't match; try again\ncode: paired.\n", b"")

    def test_three_wrong_codes(self):
        p = self.beam(*self.ARGS, input=b"12345\nGGGGGG\nzz\n")
        self.check_pair(p, 1, self.PROMPT + b"that code didn't match; try again\ncode: " * 2
                        + b"that code didn't match; try again\n", err("pairing didn't finish"))
        self.assertEqual(self.sim.state()["pairings"], [])

    def test_no_code(self):
        self.check_pair(self.beam(*self.ARGS, input=b""), 1, self.PROMPT, err("no code given"))

    def test_the_tv_closes_the_pairing(self):
        self.sim.set(close_pairing=True)
        self.check_pair(self.pair(), 1, self.PROMPT, err("the TV closed the pairing; try again: beam -t living pair"))

    def test_the_tv_drops_the_pairing_at_once(self):
        self.sim.set(drop_pairing=True)
        self.check_pair(self.beam(*self.ARGS), 1, b"",
                        err(f"can't reach an Android TV at {self.sim.host} (Connection has been lost). Is it on?"))

    def test_the_tv_refuses_to_pair(self):
        self.sim.set(refuse_pairing=400)
        self.check_pair(self.beam(*self.ARGS), 1, b"",
                        err(f"can't reach an Android TV at {self.sim.host} (Received status: 400). Is it on?"))

    def test_the_tv_refuses_the_secret(self):
        # Today: the same as a TV that closes it
        self.sim.set(reject_secret=True)
        self.check_pair(self.pair(), 1, self.PROMPT, err("the TV closed the pairing; try again: beam -t living pair"))

    def test_nothing_there(self):
        p = self.beam(*self.ARGS, NOWHERE)
        self.check_pair(p, 1, b"", err(f"can't reach an Android TV at {NOWHERE} (no answer). Is it on?"),
                        (*self.ARGS, NOWHERE))

    def test_a_tv_that_never_answers(self):
        # androidtvremote2 waits 10 s for each step
        self.sim.set(silent=["pair"])
        p = self.beam(*self.ARGS)
        self.check_pair(p, 1, b"", err(f"can't reach an Android TV at {self.sim.host} (No response from the "
                                       "Android TV within 10.0 seconds). Is it on?"))

    def test_ctrl_c_at_the_prompt(self):
        p = self.home.popen(*self.ARGS, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                            start_new_session=True)
        wait_for(lambda: self.sim.state()["code"], 20, "the code on the TV")
        self.assertEqual(p.stdout.read(len(self.PROMPT)), self.PROMPT)
        self.addCleanup(lambda: p.poll() is None and p.kill())
        os.killpg(p.pid, signal.SIGINT)
        p.wait(20)   # with its stdin still open
        out, errs = p.communicate()
        self.assertEqual((p.returncode, out, errs), (-signal.SIGINT, b"", b""))
        self.assertEqual(self.sim.state()["pairings"], [])

    def test_ctrl_c_stops_a_script_too(self):
        for impl in ("go", "python"):
            with self.subTest(impl=impl):
                harness.ctrl_c_ends_a_loop(self, self.home.argv(*self.ARGS), lambda t: t.wait_for(b"code: "),
                                           self.home.beam_env(impl=impl), self.home.root)
                self.assertEqual(self.sim.state()["pairings"], [])

    def test_an_ignored_ctrl_c_at_the_prompt(self):
        p = harness.ignoring(self, "INT", self.home.argv(*self.ARGS), self.home.beam_env(), self.home.root,
                             stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.assertEqual(p.stdout.read(len(self.PROMPT)), self.PROMPT)
        harness.outlives(self, p, signal.SIGINT)
        out, errs = p.communicate(self.sim.state()["code"].encode() + b"\n", timeout=30)
        self.assertEqual((p.returncode, out, errs), (0, b"paired.\n", b""))

    def test_it_saves_the_mac(self):
        self.home.tv(mac=None)
        self.check_pair(self.pair(), 0, self.PROMPT + b"paired.\n", b"")
        self.assertEqual(self.home.config.read_text(),
                         f"BEAM_TV=living\nBEAM_TV_living='{self.home.line()}'\n")

    def test_it_makes_the_certificate(self):
        shutil.rmtree(self.home.keys_dir)
        self.check_pair(self.pair(), 0, self.PROMPT + b"paired.\n", b"")
        cert, key = self.home.keys_dir / "androidtv-cert.pem", self.home.keys_dir / "androidtv-key.pem"
        self.assertTrue(cert.read_text().startswith("-----BEGIN CERTIFICATE-----\n"))
        self.assertTrue(key.read_text().startswith("-----BEGIN RSA PRIVATE KEY-----\n"))
        self.assertEqual(self.home.keys_dir.stat().st_mode & 0o777, 0o700)
        self.assertEqual(key.stat().st_mode & 0o777, 0o600)

    def test_after_the_tv_forgot_this_machine(self):
        self.sim.set(forget_client=True)
        self.check_pair(self.pair(), 0, self.PROMPT + b"paired.\n", b"")
        self.ok("status", out=STATUS)

    def test_a_shield_names_itself_in_its_common_name(self):
        other = atv.Sim("--cert", "shield", "--name", "SHIELD Android TV")
        self.addCleanup(other.stop)
        self.home.config.write_text(f'BEAM_TV=living\nBEAM_TV_living="androidtv {other.host} '
                                    f'api_port={other.api_port} pair_port={other.pair_port}"\n')
        p = self.pair_with_code(self.home, *self.ARGS, sim=other)
        self.check_pair(p, 0, b"pairing with SHIELD Android TV. The TV shows a 6-character code.\ncode: paired.\n",
                        b"")
        self.assertEqual(self.home.config.read_text(),
                         f"BEAM_TV=living\nBEAM_TV_living='androidtv {other.host} api_port={other.api_port} "
                         f"pair_port={other.pair_port} mac={MAC}'\n")


class BeamPair(Pairing):
    """Every pairing case again as beam pair."""

    ARGS = ("pair",)

    def test_pair_an_address(self):
        # beam pair <address>: the TV at that address (its ports from its line) is adopted,
        # its name and fields kept, and its MAC saved
        self.home.tv(mac=None)
        p = self.pair_with_code(self.home, "pair", self.sim.host)
        self.check_pair(p, 0, self.PROMPT + b"paired.\n", b"", ("pair", self.sim.host))
        self.assertEqual(self.home.config.read_text(),
                         f"BEAM_TV=living\nBEAM_TV_living='{self.home.line()}'\n")


# ---------- the pipe and the remote ----------

class Pipe(AdbMixin, BeamTestCase):
    """beam tv pipe, which the bar's remote keeps open: commands in, JSON lines out."""

    READY = {"ready": True, "keyboard": True, "pad": "dpad"}

    def start(self):
        p = self.home.popen("tv", "pipe", stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.addCleanup(self.end, p)
        self.follow(p)
        self.expect(self.READY, {"power": "Active"}, {"app": LAUNCHER, "grid": ""})
        return p

    def follow(self, p):
        """Read p's stdout (JSON lines, into self.lines) and stderr (self.errs) as they come. A
        reader that fails (a line that isn't JSON) is a failure of the test, raised on the
        test's thread by expect and finish (check_readers), not a traceback printed aside."""
        self.proc, self.lines, self.errs, self.reader_errors = p, [], [], []

        def read(fn):
            try:
                fn()
            except Exception as e:   # noqa: BLE001 (any of them is the test's to report)
                self.reader_errors.append(e)

        self.readers = [
            threading.Thread(target=read, args=(lambda: self.lines.extend(json.loads(raw) for raw in p.stdout),),
                             daemon=True),
            threading.Thread(target=read, args=(lambda: self.errs.extend(p.stderr),), daemon=True)]
        for r in self.readers:
            r.start()

    JOIN = 10   # seconds a reader has to finish once the pipe has exited

    def check_readers(self, join=False):
        """Raise a reader's failure on the test's thread; with join, wait for the readers to
        finish (the pipe has exited), and fail if one hasn't: its output was never all read."""
        if join:
            for r in self.readers:
                r.join(self.JOIN)
        if self.reader_errors:
            raise AssertionError(f"the pipe's output couldn't be read: {self.reader_errors[0]!r}") \
                from self.reader_errors[0]
        if join and any(r.is_alive() for r in self.readers):
            raise AssertionError(f"the pipe's output was still being read {self.JOIN}s after it exited")

    def end(self, p):
        """A pipe a test leaves running (a failed one, say) is killed, and its streams closed."""
        if p.poll() is None:
            p.kill()
        p.wait()
        for stream in (p.stdin, p.stdout, p.stderr):
            try:
                stream.close()
            except OSError:
                pass

    def expect(self, *events, timeout=15):
        """The next events the pipe says are these, in this order."""
        wait_for(lambda: len(self.lines) >= self.seen + len(events) or self.reader_errors, timeout, f"{events}")
        self.check_readers()
        self.assertEqual(self.lines[self.seen:self.seen + len(events)], list(events))
        self.seen += len(events)

    def send(self, *lines):
        for line in lines:
            self.proc.stdin.write(line.encode() + b"\n")
            self.proc.stdin.flush()

    def finish(self):
        self.proc.stdin.close()
        # A reader that has failed is said as itself, not as the pipe never exiting (with its
        # stdout unread, the pipe can block writing to it)
        deadline = time.monotonic() + 30
        while True:
            self.check_readers()
            try:
                code = self.proc.wait(0.2)
                break
            except subprocess.TimeoutExpired:
                if time.monotonic() > deadline:
                    raise
        self.assertEqual(code, 0)
        self.check_readers(join=True)   # (all of the output read: nothing comes after EOF)
        self.assertEqual(self.lines[self.seen:], [], "events nobody expected")
        return b"".join(self.errs)

    def setUp(self):
        super().setUp()
        self.seen = 0

    def test_ctrl_c_stops_a_script_too(self):
        # (its terminal is the pipe's stdin: nothing is typed there but the Ctrl-C)
        for impl in ("go", "python"):
            with self.subTest(impl=impl):
                harness.ctrl_c_ends_a_loop(self, self.home.argv("pipe"), lambda t: t.wait_for(LAUNCHER.encode()),
                                           self.home.beam_env(impl=impl), self.home.root)
                self.assertRegex((self.home.state / "beam.log").read_text(),
                                 r" ERROR \[\d+\] pipe: exit 130 in \S+ .*stopped by a signal\n\Z")

    def test_an_ignored_ctrl_c(self):
        # as a script's `beam pipe &` ignores it
        p = harness.ignoring(self, "INT", self.home.argv("pipe"), self.home.beam_env(), self.home.root,
                             stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.addCleanup(self.end, p)
        self.follow(p)
        self.expect(self.READY, {"power": "Active"}, {"app": LAUNCHER, "grid": ""})
        harness.outlives(self, p, signal.SIGINT)
        self.assertEqual(self.finish(), b"")

    def test_a_line_that_isnt_json_fails_the_test(self):
        # (the harness itself: a reader that fails says so on the test's thread)
        class Stand:
            stdout = io.BytesIO(b'{"ready": true}\nnot-json\n')
            stderr = io.BytesIO(b"")
        self.follow(Stand())
        with self.assertRaisesRegex(AssertionError, "couldn't be read: JSONDecodeError"):
            self.check_readers(join=True)
        self.assertEqual(self.lines, [{"ready": True}])   # (what came before it is kept)

    def test_a_reader_still_going_after_the_join_fails_the_test(self):
        gate = threading.Event()
        self.addCleanup(gate.set)

        class Stand:   # a stdout that never ends
            stdout = iter(gate.wait, True)
            stderr = io.BytesIO(b"")
        self.JOIN = 0.2
        self.follow(Stand())
        with self.assertRaisesRegex(AssertionError, "still being read"):
            self.check_readers(join=True)

    def test_a_failed_reader_is_said_before_the_pipe_is_waited_for(self):
        class Stand:
            stdout = io.BytesIO(b"not-json\n")
            stderr = io.BytesIO(b"")
            stdin = io.BytesIO()

            @staticmethod
            def wait(timeout):   # a pipe that never exits (its stdout full, unread)
                time.sleep(timeout)
                raise subprocess.TimeoutExpired("pipe", timeout)
        self.follow(Stand())
        started = time.monotonic()
        with self.assertRaisesRegex(AssertionError, "couldn't be read: JSONDecodeError"):
            self.finish()
        self.assertLess(time.monotonic() - started, 5)

    def test_keys_text_and_the_touchpad(self):
        self.start()
        self.send("key UP", "text hi there", "enter", "del 2", "move 200 0", "move 0 -100", "click", "scroll 3")
        wait_for(lambda: len(self.sim.keys()) == 11, what="the keys")
        self.assertEqual(self.finish(), b"")
        self.assertEqual(self.sim.keys(), ["DPAD_UP", "DPAD_CENTER", "DEL", "DEL", "DPAD_RIGHT", "DPAD_RIGHT",
                                           "DPAD_UP", "DPAD_CENTER", "DPAD_DOWN", "DPAD_DOWN", "DPAD_DOWN"])
        self.assertEqual([e["text"] for e in self.sim.state()["edits"]], ["hi there"])

    def test_a_bad_line_doesnt_end_it(self):
        self.start()
        self.send("key nonsense", "move nan 1", "scroll x", "nothing", "key DOWN")
        wait_for(lambda: self.sim.keys() == ["DPAD_DOWN"], what="the key after the bad ones")
        self.assertEqual(self.finish(), b"androidtv pipe: key: unknown key 'nonsense'\n"
                                        b"androidtv pipe: scroll: could not convert string to float: 'x'\n")

    def test_what_the_tv_says(self):
        self.start()
        self.sim.set(power="standby")
        self.expect({"power": "Standby"})
        self.sim.set(power="on")
        self.expect({"power": "Active"})
        self.sim.set(app="com.netflix.ninja")
        self.expect({"app": "com.netflix.ninja", "grid": ""})
        self.assertEqual(self.finish(), b"")

    def test_wake_presses_power_once(self):
        # POWER toggles: a second wake before the TV says it's on would put it back to sleep
        self.sim.set(power="standby")
        p = self.home.popen("tv", "pipe", stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.addCleanup(self.end, p)
        self.follow(p)
        self.expect(self.READY, {"power": "Standby"})
        self.send("wake", "wake")
        self.expect({"power": "Active"}, {"app": LAUNCHER, "grid": ""})
        self.send("wake")   # on: nothing to do
        self.assertEqual(self.finish(), b"")
        self.assertEqual(self.sim.keys(), ["POWER"])

    def test_playing_with_adb(self):
        self.with_adb(dump=fixture("adb", "uptime.txt") + fixture("adb", "dumpsys-media_session-13.txt"))
        self.start()
        self.expect({"playing": {"app": "Netflix", "package": "com.netflix.ninja", "id": "",
                                 "title": "Stranger Things, Chapter One: The Vanishing", "channel": "Season 1",
                                 "state": "paused", "position": 1834, "duration": 0}})
        self.assertEqual(self.finish(), b"")

    def test_seek_with_adb(self):
        self.with_adb(position="100", step="10", **PLAYER)
        self.start()
        film = {"app": "Player", "package": "com.example.player", "id": "", "title": "A Film", "channel": "",
                "state": "paused", "duration": 0}
        self.expect({"playing": {**film, "position": 100}})
        self.send("seek 130")
        self.expect({"playing": {**film, "position": 130}}, timeout=30)
        self.assertEqual(self.finish(), b"")
        self.assertIn(self.shell("cmd media_session dispatch fast-forward"), self.home.adb_calls())

    def test_a_connection_lost(self):
        # The pipe ends, said, so the bar opens another. androidtv's
        # went on, its keys going nowhere, until its input ended
        self.addCleanup(repair, self)
        p = self.start()
        self.sim.set(forget_client=True)
        self.assertEqual(p.wait(30), 1)
        self.check_readers(join=True)
        self.assertEqual(b"".join(self.errs), err("the connection to the TV closed"))
        self.assertEqual(self.sim.keys(), [])

    def test_unreachable(self):
        self.home.tv(host=NOWHERE)
        p = self.beam("tv", "pipe", input=b"")
        self.check(p, 1, b"", not_reachable(NOWHERE), ("tv", "pipe"))


class Remote(BeamTestCase):
    def test_needs_a_terminal(self):
        self.fails("remote", err=err("remote needs a terminal"))

    def remote(self, **kw):
        return harness.Terminal(self, self.home.argv("remote"), self.home.beam_env(), self.home.root, **kw)

    def test_keys_and_a_line_of_text(self):
        term = self.remote()
        term.wait_for(b"q quit")
        term.wait_raw()
        for n, k in enumerate((b"\x1b[A", b"h", b"+", b" "), 1):
            term.write(k)
            wait_for(lambda n=n: len(self.sim.state()["keys"]) == n, what="the key")
        term.write(b"t")
        term.wait_for(b"type (Enter sends, Esc cancels): ")
        for c in (b"h", b"i", b"\r"):   # the remote reads the terminal a few bytes at a time
            term.write(c)
            time.sleep(0.1)
        wait_for(lambda: self.sim.state()["edits"], what="the text")
        term.write(b"q")
        self.assertEqual(term.wait(), 0)
        self.assertTrue(term.restored(), "the terminal wasn't put back as it was")
        self.assertEqual(self.sim.keys(), ["DPAD_UP", "HOME", "VOLUME_UP", "MEDIA_PLAY_PAUSE"])
        self.assertEqual([e["text"] for e in self.sim.state()["edits"]], ["hi"])
        help_text = ("remote: arrows move · Enter OK · Backspace back · h home · u menu · i info · s source\r\n"
                     "        + / - volume · m mute · space play/pause · t type text · q quit\r\n").encode()
        self.assertTrue(term.out.startswith(help_text), term.out)

    def test_a_terminal_nobody_reads(self):
        """Neither raw mode nor the end of the remote waits for its output to be read: on
        macOS a terminal's settings changed with TCSADRAIN do (Linux never waits)."""
        term = self.remote(reads=False)
        term.wait_raw()
        term.write(b"h")
        wait_for(lambda: self.sim.keys() == ["HOME"], what="the key")
        term.write(b"q")
        self.assertEqual(term.wait(), 0)
        self.assertTrue(term.restored(), "the terminal wasn't put back as it was")

    def test_ctrl_c_there_is_a_key(self):
        # It quits the remote, as q does: exit 0, and a script that ran it goes on
        term = harness.in_a_terminal(self, '"$beam" remote; echo "went on: $?"',
                                     self.home.beam_env({"beam": str(self.home.beam_path)}), self.home.root)
        term.wait_for(b"q quit")
        term.wait_raw()
        term.write(b"\x03")
        self.assertEqual(term.wait(), 0)
        self.assertIn(b"went on: 0\r\n", term.out)

    def test_a_signal_puts_the_terminal_back(self):
        for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            with self.subTest(sig=sig):
                term = self.remote()
                term.wait_for(b"q quit")
                term.wait_raw()
                term.p.send_signal(sig)
                self.assertEqual(term.wait(), -sig)
                self.assertTrue(term.restored(), "the terminal wasn't put back as it was")


# ---------- network debugging (ADB) ----------

class Adb(AdbMixin, BeamTestCase):
    ADB_HELP = (b"beam tv adb [status|setup|pair|connect|off]   network debugging (ADB) on the TV\n"
                b"\n"
                b"  beam tv adb [status]            whether it's set up and the TV answers\n"
                b"  beam tv adb setup               walk through turning it on and connecting (asks questions)\n"
                b"  beam tv adb pair [<ip>:]<port> <code>\n"
                b"                                  Android 11+ Wireless debugging: pair with the port and the\n"
                b"                                  6-digit code \"Pair device with pairing code\" shows, then connect\n"
                b"                                  (on the connection port, found by itself or asked for; without\n"
                b"                                  a terminal to ask, run beam tv adb connect <port> next)\n"
                b"  beam tv adb connect [port]      connect (5555 for Network debugging; Wireless debugging shows\n"
                b"                                  its own port under \"IP address & Port\") and save adb=1\n"
                b"  beam tv adb off                 stop using it for this TV (turn it off on the TV too)\n"
                b"\n"
                b"Optional. It adds screenshots (shot, peek), the installed apps, what's playing and where,\n"
                b"seeking, typing into any field, and Moonlight opening straight into beam screen.\n"
                b"It needs adb, from Android's platform-tools; adb keeps its key in ~/.android.\n")

    def test_status_not_set_up(self):
        self.fails("tv", "adb", out=f"adb:      {self.home.bin / 'adb'}\nset up:   no (beam -t living tv adb setup)\n".encode(),
                   err=b"")
        self.fails("tv", "adb", "status", out=f"adb:      {self.home.bin / 'adb'}\nset up:   no (beam -t living tv adb setup)\n"
                   .encode(), err=b"")

    def test_status(self):
        self.with_adb()
        self.ok("tv", "adb", "status", out=f"adb:      {self.home.bin / 'adb'}\nset up:   yes, {self.serial}\n"
                f"TV:       answers\n".encode())
        self.assertAdb(self.connect_calls())

    def test_status_already_connected(self):
        self.with_adb(devstate="device", serial=self.serial)
        self.ok("tv", "adb", "status", out=f"adb:      {self.home.bin / 'adb'}\nset up:   yes, {self.serial}\n"
                f"TV:       answers\n".encode())
        self.assertAdb([["devices"]])

    def test_status_unauthorized(self):
        self.with_adb(devstate="unauthorized", serial=self.serial)
        self.fails("tv", "adb", "status", out=f"adb:      {self.home.bin / 'adb'}\nset up:   yes, {self.serial}\n"
                   .encode(), err=err("the TV hasn't allowed this computer yet: accept \"Allow USB debugging?\" on "
                                      "the TV (tick \"Always allow\"), then try again. If no prompt shows: beam -t "
                                      "living tv adb setup"))

    def test_status_without_adb_installed(self):
        self.with_adb()
        (self.home.bin / "adb").unlink()
        self.fails("tv", "adb", "status", out=f"adb:      not installed: It comes with Android's platform-tools: sudo "
                   f"pacman -S android-tools (Arch), brew install android-platform-tools (Mac), nix profile install "
                   f"nixpkgs#android-tools, or sudo apt install adb (Debian, Ubuntu)\nset up:   yes, {self.serial}\n"
                   .encode(), err=b"")
        self.fails("tv", "shot", err=err("adb isn't installed. It comes with Android's platform-tools: sudo pacman -S "
                                         "android-tools (Arch), brew install android-platform-tools (Mac), nix profile "
                                         "install nixpkgs#android-tools, or sudo apt install adb (Debian, Ubuntu)"))

    def test_connect(self):
        self.ok("tv", "adb", "connect", out=f"network debugging is set up ({self.serial}). Now: beam -t living tv "
                "shot, peek, apps, playing, seek\n".encode())
        self.assertEqual(self.home.config.read_text(), f"BEAM_TV=living\nBEAM_TV_living='{self.home.line(adb=True)}'\n")
        self.assertAdb([["devices"], ["connect", self.serial], ["devices"]])

    def test_connect_on_a_port(self):
        self.ok("tv", "adb", "connect", "37123", out=f"network debugging is set up ({self.sim.host}:37123). Now: beam -t "
                "living tv shot, peek, apps, playing, seek\n".encode())
        self.assertEqual(self.home.config.read_text(),
                         f"BEAM_TV=living\nBEAM_TV_living='{self.home.line(adb=True)} adbport=37123'\n")

    def test_connect_refused(self):
        self.home.adb(connect=f"failed to connect to '{self.serial}': Connection refused")
        self.fails("tv", "adb", "connect", err=err(f"couldn't connect to adb at {self.serial}: failed to connect to "
                                                   f"'{self.serial}': Connection refused. Is network debugging on? "
                                                   "(beam -t living tv adb setup)"))
        self.assertNotIn("adb=1", self.home.config.read_text())

    def test_connect_refused_with_escapes(self):
        # A deliberate difference: androidtv printed the control characters
        self.home.adb(connect="failed: \x1b[2J\x1b]0;x\x07no")
        self.fails("tv", "adb", "connect", err=err(f"couldn't connect to adb at {self.serial}: failed: [2J]0;xno. Is "
                                                   "network debugging on? (beam -t living tv adb setup)"))

    def test_pair_without_a_terminal(self):
        # Paired, but with BEAM_NO_DISCOVERY adb isn't asked over mDNS for the port to connect on
        self.fails("tv", "adb", "pair", "37099", "123456", out=b"paired.\n",
                   err=err('now connect with the port under "IP address & Port": beam -t living tv adb connect <port>'))
        self.assertAdb([["pair", f"{self.sim.host}:37099", "123456"]])

    def test_pair_wrong_code(self):
        self.fails("tv", "adb", "pair", "37099", "654321",
                   err=err("pairing didn't work: Failed: Wrong password or connection was dropped. (the code changes "
                           "each time the TV shows it)"))

    def test_pair_usage(self):
        self.fails("tv", "adb", "pair", "37099", err=err("usage: beam -t living tv adb pair [<ip>:]<port> <code>   (from "
                                                         "\"Pair device with pairing code\")"))
        self.fails("tv", "adb", "pair", "192.0.2.9:37099", "123456",
                   err=err(f"that's 192.0.2.9, not this TV ({self.sim.host})"))
        self.assertAdb([])

    def test_setup_without_a_terminal(self):
        self.fails("tv", "adb", "setup", err=err("setup asks questions; without a terminal use: beam -t living tv adb pair "
                                                 "... / beam -t living tv adb connect"))

    def test_off(self):
        self.with_adb()
        self.ok("tv", "adb", "off", out=b"Beam no longer uses network debugging on this TV; turn it off on the TV too "
                                        b"(Developer options), if nothing else uses it\n")
        self.assertEqual(self.home.config.read_text(), f"BEAM_TV=living\nBEAM_TV_living='{self.home.line()}'\n")
        self.assertAdb([["disconnect", self.serial]])

    def test_unknown(self):
        p = self.beam("tv", "adb", "nonsense")
        self.assertEqual((p.returncode, p.stdout), (1, b""))
        self.assertEqual(p.stderr, b"androidtv: unknown adb command 'nonsense'\n" + self.ADB_HELP)

    def test_androidtv_host_elsewhere(self):
        self.with_adb()
        self.fails("tv", "adb", "connect", env={"ANDROIDTV_HOST": NOWHERE},
                   err=err("network debugging is set up for the configured TV; pick it with beam -t <name>, not "
                           "ANDROIDTV_HOST"))
        self.fails("tv", "shot", env={"ANDROIDTV_HOST": NOWHERE}, err=needs_adb("shot"))

    def test_needs_adb(self):
        for args, what in ((("shot",), "shot"), (("tv", "peek"), "peek"), (("tv", "playing"), "what's playing"),
                           (("tv", "seek", "10"), "seek"), (("tv", "close", "netflix"), "close")):
            with self.subTest(args=args):
                if args == ("tv", "peek"):   # the home's PATH has no mpv, which peek asks for first
                    self.fails(*args, err=err("peek needs mpv to show the TV's screen (install mpv)"))
                    continue
                self.fails(*args, err=needs_adb(what))
        self.assertAdb([])


class Screenshots(AdbMixin, BeamTestCase):
    PICTURE = png(4, 3, (200, 100, 50, 255))
    BLACK = png(4, 3, (0, 0, 0, 255))
    NOTE = err("").replace(b"androidtv: \n", b"") + (
        b"note: the screenshot is black: the TV hides protected video (Netflix, Prime Video, live TV, HDMI inputs) "
        b"from screenshots\n")

    def test_to_a_file(self):
        self.with_adb(**{"screen.png": self.PICTURE})
        out = self.home.root / "tv.png"
        self.ok("shot", out, out=f"{out}\n".encode())
        self.assertEqual(out.read_bytes(), self.PICTURE)
        self.assertAdb(self.connect_calls() + [["-s", self.serial, "exec-out", "screencap -p"]])

    def test_to_stdout(self):
        self.with_adb(**{"screen.png": self.PICTURE})
        self.ok("shot", "-", out=self.PICTURE)

    def test_to_pictures(self):
        self.with_adb(**{"screen.png": self.PICTURE})
        pictures = self.home.root / "pics"
        p = self.ok("shot", env={"XDG_PICTURES_DIR": str(pictures)},
                    out=re.compile(rb"\A" + re.escape(str(pictures).encode()) + rb"/tv-\d{8}-\d{6}\.png\n\Z"))
        with open(p.stdout.decode().strip(), "rb") as f:
            self.assertEqual(f.read(), self.PICTURE)

    def test_black(self):
        self.with_adb(**{"screen.png": self.BLACK})
        self.ok("shot", "-", out=self.BLACK, err=self.NOTE)

    def test_not_a_picture(self):
        self.with_adb(**{"screen.png": b"error: no display\n"})
        self.fails("shot", "-", err=err("the TV didn't send a picture: error: no display"))


class Peek(AdbMixin, BeamTestCase):
    """beam peek ends by the signal that stops it, mpv closed and the TV's screenshots gone."""

    # Stands in for mpv: takes the frames sent to its socket, noting its pid for each one
    MPV = """#!{python} -B
import os, socket, sys
srv = socket.socket(socket.AF_UNIX)
srv.bind(next(a.split("=", 1)[1] for a in sys.argv if a.startswith("--input-ipc-server=")))
srv.listen()
conn, _ = srv.accept()
for line in conn.makefile("rb"):
    if b"loadfile" in line:
        with open({log!r}, "a") as f:
            print(os.getpid(), file=f)
"""

    def setUp(self):
        super().setUp()
        self.with_adb(**{"screen.png": png(4, 2, (10, 20, 30, 255))})
        self.frames = self.home.root / "frames.log"
        self.frames.unlink(missing_ok=True)
        mpv = self.home.bin / "mpv"
        mpv.write_text(self.MPV.format(python=sys.executable, log=str(self.frames)))
        mpv.chmod(0o755)
        self.addCleanup(mpv.unlink)
        # Where the folder of screenshots goes, mpv's socket in it: its path must stay short
        self.tmp = pathlib.Path(tempfile.mkdtemp(prefix="bpk-", dir="/tmp"))
        self.addCleanup(shutil.rmtree, self.tmp)
        self.env = self.home.beam_env({"TMPDIR": str(self.tmp)})

    def a_frame(self, *_):
        wait_for(lambda: self.frames.exists() and self.frames.read_text().endswith("\n"), 30, "a frame")
        self.assertTrue(list(self.tmp.glob("lgtv-peek-*")))

    def assert_tidy(self):
        with self.assertRaises(ProcessLookupError):   # mpv
            os.kill(int(self.frames.read_text().split()[0]), 0)
        self.assertEqual(list(self.tmp.glob("lgtv-peek-*")), [], "the TV's screenshots are still there")

    def peek(self):
        p = self.home.popen("peek", "0.3", env=self.env, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                            start_new_session=True)
        harness.reap_on_exit(p)
        self.addCleanup(harness.stop_group, p)
        return p

    def test_ctrl_c_stops_a_script_too(self):
        harness.ctrl_c_ends_a_loop(self, self.home.argv("peek", "0.3"), self.a_frame, self.env, self.home.root)
        self.assert_tidy()

    def test_sigterm_and_sighup(self):
        for sig in (signal.SIGTERM, signal.SIGHUP):
            with self.subTest(sig=sig):
                self.frames.unlink(missing_ok=True)
                p = self.peek()
                self.a_frame()
                p.send_signal(sig)
                out, _ = p.communicate(timeout=30)
                self.assertEqual((p.returncode, out), (-sig, b""))
                self.assert_tidy()

    def test_before_its_window_opens(self):
        # adb is still being asked whether the TV is there
        self.home.adb(hang="1")
        for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            with self.subTest(sig=sig):
                asked = len(self.home.adb_calls())
                p = self.peek()
                wait_for(lambda asked=asked: len(self.home.adb_calls()) > asked, 20, "adb")
                p.send_signal(sig)
                self.assertEqual((p.communicate(timeout=20), p.returncode), ((b"", b""), -sig))
        self.assertFalse(self.frames.exists())


class Playing(AdbMixin, BeamTestCase):
    def test_playing(self):
        self.with_adb(dump=fixture("adb", "uptime.txt") + fixture("adb", "dumpsys-media_session-13.txt"))
        self.ok("tv", "playing", out=b"app:      Netflix (com.netflix.ninja)\ntitle:    Stranger Things, Chapter "
                                     b"One: The Vanishing\nchannel:  Season 1\nstate:    paused\nposition: 30:34\n")
        self.assertAdb(self.connect_calls() + [self.shell("cat /proc/uptime; dumpsys media_session")])

    def test_json(self):
        self.with_adb(dump=fixture("adb", "uptime.txt") + fixture("adb", "dumpsys-media_session-14.txt"))
        self.ok("tv", "playing", "--json", out=b'{"app": "Spotify", "package": "com.spotify.tv.android", "id": "", '
                                               b'"title": "Bohemian Rhapsody", "channel": "Queen", "state": "playing", '
                                               b'"position": 70, "duration": 0}\n')

    def test_nothing(self):
        self.with_adb(dump=fixture("adb", "uptime.txt"))
        self.fails("tv", "playing", out=b"nothing is playing (or the app doesn't say)\n", err=b"")
        self.ok("tv", "playing", "--json", out=b"null\n")

    def test_position_past_64_bits(self):
        # A deliberate difference: not a position, so 0:00. androidtv printed it, hours and all
        dump = fixture("adb", "dumpsys-media_session-13.txt").replace("position=1834000", "position=" + "9" * 30)
        self.assertIn("9" * 30, dump)
        self.with_adb(dump=fixture("adb", "uptime.txt") + dump)
        out = self.beam("tv", "playing").stdout.decode().splitlines()[-1]
        self.assertEqual(out, "position: 0:00")

    def test_seek(self):
        self.with_adb(position="100", step="10", **PLAYER)
        self.ok("tv", "seek", "2:10", out=b"2:10\n")
        self.assertEqual(float(self.home.adb_dir.joinpath("position").read_text()), 130.0)

    def test_seek_relative(self):
        self.with_adb(position="100", step="10", **PLAYER)
        self.ok("tv", "seek", "-20", out=b"1:20\n")

    def test_seek_close_enough(self):
        self.with_adb(position="100", step="10", **PLAYER)
        self.ok("tv", "seek", "104", out=b"1:40\n")
        self.assertNotIn(self.shell("cmd media_session dispatch fast-forward"), self.home.adb_calls())

    def test_seek_too_far(self):
        # Bounded: a long way in small steps ends short, and says so
        self.with_adb(position="0", step="1", **PLAYER)
        self.fails("tv", "seek", "1:00:00", out=b"2:01\n",
                   err=err("got to 2:01, not 1:00:00: the app jumps too little for that distance; seek again, or "
                           "seek in the app"))

    def test_seek_nothing_playing(self):
        self.with_adb(dump=fixture("adb", "uptime.txt"))
        self.fails("tv", "seek", "10", err=err("nothing is playing that says where it is"))

    def test_seek_usage(self):
        self.fails("tv", "seek", err=err("usage: beam tv seek <secs|M:SS|H:MM:SS|+N|-N>"))
        self.fails("tv", "seek", "soon", err=err("not a time: 'soon' (seconds, M:SS or H:MM:SS)"))

    def test_close(self):
        self.with_adb(components=fixture("adb", "query-activities.txt"))
        self.ok("tv", "close", "netflix", out=b"closed com.netflix.ninja\n")
        self.ok("tv", "close", "settings", out=b"closed com.android.tv.settings\n")
        self.assertEqual([c for c in self.home.adb_calls() if "force-stop" in c[-1]],
                         [self.shell("am force-stop com.netflix.ninja"),
                          self.shell("am force-stop com.android.tv.settings")])

    def test_close_usage(self):
        self.fails("tv", "close", err=err("usage: beam tv close <name|package>"))

    def test_moonlight(self):
        self.with_adb(installed="1")
        self.ok("tv", "moonlight", "0123456789abcdef", "5", out=b"opened Moonlight into the stream\n")
        self.assertAdb(self.connect_calls() + [
            self.shell("pm path com.limelight"), self.shell("am force-stop com.limelight"),
            self.shell("am start -n com.limelight/.ShortcutTrampoline --es UUID 0123456789abcdef --es AppId 5 "
                       "--es AppName Desktop")])
        self.assertEqual(self.sim.state()["launches"], [])

    def test_moonlight_not_installed(self):
        self.with_adb()
        self.fails("tv", "moonlight", err=err("Moonlight isn't installed on the TV; install it from Google Play "
                                              "(Moonlight Game Streaming)"))

    def test_moonlight_refused(self):
        self.with_adb(installed="1", am_start_err="Error: Activity class {com.limelight/com.limelight."
                                                  "ShortcutTrampoline} does not exist.\n")
        self.fails("tv", "moonlight", "0123456789abcdef", "5",
                   err=err("Moonlight didn't open: Error: Activity class {com.limelight/com.limelight."
                           "ShortcutTrampoline} does not exist."))

    def test_moonlight_without_adb(self):
        # Through the remote: only to Moonlight's own screen
        self.ok("tv", "moonlight", "0123456789abcdef", "5",
                out=b"opened Moonlight; on the TV, pick this computer, then Desktop\n")
        self.ok("tv", "moonlight", out=b"opened Moonlight\n")
        self.assertEqual(self.sim.state()["launches"], [MARKET + "com.limelight"] * 2)
        self.fails("tv", "moonlight", "one", err=err("usage: beam tv moonlight [<host-uuid> <app-id>]"))


# ---------- what Android TV can't do ----------

class Cant(BeamTestCase):
    """What Android TV can't do, said as beam says what any TV can't, with exit 2 (androidtv
    said why, with exit 1), whichever beam does it."""

    def cant(self, *args, what):
        for impl in ("go", "python"):
            self.fails(*args, code=2, err=f"beam: the living (androidtv) can't {what}\n".encode(), impl=impl)
        self.assertEqual((self.sim.state()["connections"], self.home.adb_calls()), (0, []))

    def test_notify(self):
        for args in (("notify", "hello"), ("tv", "notify", "hello")):
            self.cant(*args, what="show a message")

    def test_screen(self):
        self.cant("tv", "screen", "off", what="turn its screen off or on")

    def test_gridtype(self):
        for args in (("gridtype",), ("tv", "gridtype")):
            self.cant(*args, what="type on an app's letter grid")

    def test_unknown(self):
        self.fails("tv", "nonsense", err=err("unknown command 'nonsense'; see: beam tv --help"))


# ---------- what the TV reports as an error ----------

class Leaks(AdbMixin, BeamTestCase):
    """androidtv printed what the TV reports as an error as androidtvremote2 logs it: the request
    the TV refused, whole. That can carry a link, or what was typed. beam says "the TV reported
    an error" with the field names only (#100, section 3)."""

    def test_a_key_the_tv_refuses(self):
        # (said once the command is done, as androidtv did; the key goes out all the same)
        self.sim.set(refuse_keys=True)
        self.ok("key", "up", err=err("the TV reported an error (it refused remote_key_inject)"))
        self.assertEqual(self.sim.keys(), ["DPAD_UP"])

    def test_a_link_the_tv_refuses_twice(self):
        # The first refusal sends the package to adb; the second comes while adb opens it
        self.with_adb(slow="1")
        self.sim.set(refuse_link=2, refuse_gap=0.3)
        link = MARKET + "com.example.app"
        self.ok("app", "com.example.app",
                err=err("the TV reported an error (it refused remote_app_link_launch_request)"))
        self.assertEqual(self.sim.state()["launches"], [link])

    def test_a_refused_link_isnt_quoted(self):
        # androidtv's app (unlike open) named the link it couldn't open, a token and all: beam
        # says "the link", as open does (a package it names)
        self.sim.set(refuse_link=1)
        self.fails("app", TOKEN_LINK, err=err("the TV couldn't open the link"))
        self.assertEqual(self.sim.state()["launches"], [TOKEN_LINK])

    def test_a_refused_link_with_no_slashes(self):
        # (a link all the same: a track, a torrent, a video id)
        self.sim.set(refuse_link=1)
        link = "spotify:track:s3cr3t"
        self.fails("app", link, err=err("the TV couldn't open the link; Android TV opens apps by "
                                        "package through the Play Store, so it has to be there and know the app"))
        self.assertEqual(self.sim.state()["launches"], [link])

    def test_on_and_a_key_the_tv_refuses(self):
        self.sim.set(power="standby", refuse_keys=True)
        self.ok("on", out=b"on\n", err=err("the TV reported an error (it refused remote_key_inject)"))

    REFUSED_TEXT = err("the TV reported an error (it refused remote_ime_batch_edit)")

    def test_text_the_tv_refuses(self):
        self.sim.set(refuse_text=True)
        p = self.beam("type", "my secret words")
        self.assertEqual((p.returncode, p.stdout), (0, b""))
        self.assertEqual(p.stderr, self.REFUSED_TEXT)

    def test_text_the_tv_refuses_in_the_pipe(self):
        # The pipe says each one as it comes
        self.sim.set(refuse_text=True)
        p = self.beam("tv", "pipe", input=b"text my secret words\n", timeout=60)
        self.assertEqual(p.returncode, 0)
        self.assertEqual(p.stderr, self.REFUSED_TEXT)


# ---------- where beam differs from androidtv on purpose ----------

class Differences(BeamTestCase):
    """What beam does differently from androidtv on purpose (docs/go-redesign.md)."""

    def test_a_different_device_at_the_address(self):
        # beam checks the MAC address in the TV's certificate against the one saved at pairing
        # (#100's device identity check); androidtv didn't
        self.home.tv(mac="02:00:00:00:00:99")
        self.fails("key", "up", err=another_device(self.sim.host, "living"))
        self.assertEqual(self.sim.keys(), [])

    @unittest.skipUnless(sys.platform.startswith("linux"), "two TVs need an address each")
    def test_pairing_a_second_tv(self):
        self.pairs_a_second_tv("pair")

    @unittest.skipUnless(sys.platform.startswith("linux"), "two TVs need an address each")
    def test_pairing_a_second_tv_with_beam_tv(self):
        self.pairs_a_second_tv("tv", "pair")

    def pairs_a_second_tv(self, *command):
        # beam [tv] pair <address> saves the MAC on that TV's line. androidtv saved it on the TV that
        # was current before: the second TV's MAC on the first one's line
        other_mac = "02:00:00:00:00:41"
        other = atv.Sim("--api-port", "6466", "--pair-port", "6467", "--mac", other_mac)
        self.addCleanup(other.stop)
        self.addCleanup(repair, self)
        p = self.pair_with_code(self.home, *command, other.host, sim=other)
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        first, second = self.home.line(), f"androidtv {other.host} mac={other_mac}"
        s = {k: v.strip("'\"") for k, _, v in (x.partition("=") for x in self.home.config.read_text().splitlines())}
        self.assertEqual(s, {"BEAM_TV": "androidtv", "BEAM_TV_living": first, "BEAM_TV_androidtv": second})
        for name, sim in (("living", self.sim), ("androidtv", other)):
            self.ok(name, "key", "up")
            self.assertEqual(sim.keys(), ["DPAD_UP"])

    @unittest.skipUnless(sys.platform.startswith("linux"), "two TVs need an address each")
    def test_a_mac_saved_on_the_wrong_tv(self):
        # What androidtv left (above), and no other TV to be refused for: the command the
        # refusal gives puts it right, whichever TV is current, and both work
        other = atv.Sim("--api-port", "6466", "--pair-port", "6467", "--mac", "02:00:00:00:00:41")
        self.addCleanup(other.stop)
        self.addCleanup(repair, self)
        p = self.pair_with_code(self.home, "pair", other.host, sim=other)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.home.tvs(("living", self.home.line(mac="02:00:00:00:00:41")), ("androidtv", f"androidtv {other.host}"),
                      current="androidtv")
        p = self.beam("living", "key", "up")
        self.assertEqual((p.returncode, self.sim.keys()), (1, []))
        said = p.stderr.decode().strip()
        self.assertTrue(said.startswith(f"androidtv: a different device answers at {self.sim.host} than "), said)
        fix = said.rpartition("pair it again with: beam ")[2].split()
        p = self.pair_with_code(self.home, *fix)
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        self.assertIn(self.home.line(), self.home.config.read_text())
        for name, sim in (("living", self.sim), ("androidtv", other)):
            self.ok(name, "key", "up")
            self.assertEqual(sim.keys(), ["DPAD_UP"])

    def test_a_mac_a_read_only_config_sets(self):
        # The config's own mac= wins over the one learned, so the TV is still refused: beam says
        # what to put there. androidtv said paired., and never checked the MAC
        self.home.tv(mac="02:00:00:00:00:99")
        self.addCleanup(repair, self)
        conf, folder = self.home.config, self.home.config.parent
        self.addCleanup(conf.chmod, 0o644)
        self.addCleanup(folder.chmod, 0o700)
        conf.chmod(0o444)
        folder.chmod(0o500)
        if os.access(conf, os.W_OK):
            self.skipTest("root can write a read-only file")
        p = self.pair_with_code(self.home, "-t", "living", "pair")
        self.assertEqual((p.returncode, p.stderr), (1, err(
            f"paired, but the TV's MAC address couldn't be saved: your config ({conf}) is read-only (e.g. managed by "
            f"home-manager) and sets mac=02:00:00:00:00:99 on BEAM_TV_living; put mac={atv.MAC} there")))
        self.assertNotIn(b"paired.", p.stdout)
        folder.chmod(0o700)
        conf.chmod(0o644)
        self.home.tv()   # as told
        self.ok("key", "up")

    def test_pairing_a_box_thats_a_chromecast_too(self):
        # Two lines at one address: the pairing is the Android TV's line's, whichever way it's
        # asked for. androidtv rewrote the first line there, the Chromecast's
        cast = f"chromecast {self.sim.host} speaker=den"
        for args in (("living", "pair"), ("pair", self.sim.host)):
            with self.subTest(args=args[:1]):
                # (pair alone is the current TV's: an address is for adding one)
                current = "cast" if args[0] == "living" else "living"
                self.home.tvs(("cast", cast), ("living", self.home.line(mac="02:00:00:00:00:99")), current=current)
                self.addCleanup(repair, self)
                # (beam pair <address> is on the usual ports, unless the TV is the one set up)
                p = self.pair_with_code(self.home, *args)
                self.assertEqual((p.returncode, p.stderr), (0, b""))
                text = self.home.config.read_text()
                self.assertIn(f'BEAM_TV_cast="{cast}"\n', text)
                self.assertIn(self.home.line(), text)
                self.assertIn("BEAM_TV=living\n", text)
                self.ok("living", "key", "up")

    def test_the_command_to_pair_again_with_androidtv_host(self):
        # ANDROIDTV_HOST at the TV set up: the command given works with it still set
        self.home.tv(mac="02:00:00:00:00:99")
        self.addCleanup(repair, self)
        env = {"ANDROIDTV_HOST": self.sim.host}
        self.fails("key", "up", env=env, err=another_device(self.sim.host, "living"))
        p = self.pair_with_code(self.home, "-t", "living", "pair", env=env)
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        self.assertIn(self.home.line(), self.home.config.read_text())
        self.ok("key", "up", env=env)

    def test_the_command_to_pair_again_a_tv_named_like_a_command(self):
        # -t in the command given: beam open pair would open "pair"
        self.home.tv("open", mac="02:00:00:00:00:99")
        self.addCleanup(repair, self)
        self.fails("key", "up", err=another_device(self.sim.host, "open"))
        p = self.pair_with_code(self.home, "-t", "open", "pair")
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        self.assertIn(self.home.line(), self.home.config.read_text())
        self.ok("key", "up")

    def test_the_connection_lost_partway(self):
        # beam says so, exit 1; androidtv went on as if the keys had gone, exit 0
        for args in (("vol", "90"), ("key", *["up"] * 30)):
            with self.subTest(args=args[:2]):
                self.sim.reset()
                p = self.home.popen(*args, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
                wait_for(lambda: len(self.sim.keys()) > 3, 30, "a few keys")
                self.sim.set(forget_client=True)
                _, errs = p.communicate(timeout=60)
                repair(self)
                self.assertEqual((p.returncode, errs), (1, err("the connection to the TV closed")))

    def test_a_key_that_is_text(self):
        # androidtvremote2 types what follows text:, in capitals (beam type is for that). beam refuses it,
        # without repeating the text
        for key in ("text:my secret", " text:my secret", "KEYCODE_text:my secret"):
            self.fails("key", key, err=err("unknown key 'text:...'"))
        self.assertEqual(self.sim.state()["edits"], [])

    def test_no_mac_saved_isnt_a_different_device(self):
        # The check can only refuse: with no MAC saved (or none in the certificate), it lets be
        self.home.tv(mac=None)
        self.ok("key", "up")
        self.home.tv(mac="02-00-00-00-00-40")   # the same MAC, written another way
        self.ok("key", "down")
        self.assertEqual(self.sim.keys(), ["DPAD_UP", "DPAD_DOWN"])

    def test_a_certificate_without_its_key(self):
        # androidtv checked only that the certificate was there, and blamed the TV when it
        # couldn't load it; beam takes a certificate without its key for not paired
        key = self.home.keys_dir / "androidtv-key.pem"
        saved = key.read_bytes()
        self.addCleanup(key.write_bytes, saved)
        key.unlink()
        self.fails("key", "up", err=err("not paired yet. Run: beam -t living pair"))
        self.assertEqual(self.sim.state()["connections"], 0)

    def test_app_params(self):
        # androidtv took --params and its JSON as part of the app's name; beam refuses it, as
        # for Samsung, before anything reaches the TV
        self.fails("app", "netflix", "--params", '{"a": 1}', code=2,
                   err=b"beam: the living (androidtv) can't open an app with --params\n")
        self.assertEqual(self.sim.state()["connections"], 0)

    def test_a_volume_above_100(self):
        # beam's volume is 0 to 100 on every TV; androidtv went to the TV's own most
        self.sim.set(volume=99, max=150)
        self.ok("vol", "102", out=b"100\n")
        self.assertEqual(self.sim.state()["volume"], 100)

    def test_an_input_with_a_zero_before_it(self):
        # 04 is a number from 1 to 4, but no key is called so: androidtv ended in a traceback
        for n in ("04", "١"):
            self.fails("input", n, err=err(f"unknown key 'TV_INPUT_HDMI_{n}'"))
        self.assertEqual(self.sim.keys(), [])

    def test_off_in_a_while(self):
        # a sleep timer, as for every TV: androidtv off --in 5m turned the TV off at once
        for args in (("off", "--in", "5m"), ("tv", "off", "--in", "5m")):
            p = self.beam(*args)
            self.assertEqual((p.returncode, p.stderr), (0, b""))
            self.assertIn(b"living turns off in 5 min", p.stdout)
            self.beam("tv", "off", "--cancel")
        self.assertEqual(self.sim.keys(), [])

    def test_a_move_in_the_pipe_with_one_value(self):
        p = self.beam("tv", "pipe", input=b"move x\n")
        self.assertEqual((p.returncode, p.stderr),
                         (0, b"androidtv pipe: move: not enough values to unpack (expected 2, got 1)\n"))

    def test_ctrl_c(self):
        # Ctrl-C ends a command by the signal, as it does for LG and Samsung; androidtv ended
        # quietly with exit 0
        self.sim.set(silent=["api"])
        wait_for(lambda: not self.sim.state()["admitted"], 20, "the last test's connection to go")
        p = self.home.popen("key", "up", stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
        wait_for(lambda: self.sim.state()["admitted"], 20, "the connection")
        os.killpg(p.pid, signal.SIGINT)
        out, errs = p.communicate(timeout=20)
        self.assertEqual((p.returncode, out, errs), (-signal.SIGINT, b"", b""))


class Log(BeamTestCase):
    """Neither the log nor stderr has the pairing code, this machine's certificate or key, the
    TV's MAC address, a link or a video id, even with BEAM_LOG_DEBUG=1."""

    def test_nothing_secret_is_logged(self):
        debug = {"BEAM_LOG_DEBUG": "1"}
        video, codes = "dQw4w9WgXcQ", []

        def note(code):
            codes.append(code)
            return code

        self.addCleanup(repair, self)
        shutil.rmtree(self.home.keys_dir)   # (pairing makes the certificate, too)
        p = self.pair_with_code(self.home, "pair", codes=[note], env=debug)
        self.assertEqual(p.returncode, 0, p.stderr)
        stderr = p.stderr
        for impl in ("go", "python"):   # the bash beam's way too: beam-core tv
            self.sim.reset()
            for args in (("status",), ("key", "up"), ("app", "netflix"), ("youtube", f"https://youtu.be/{video}"),
                         ("open", TOKEN_LINK), ("play",), ("vol", "20"), ("off",), ("on",), ("type", "my secret words"),
                         ("type", "--adb", "my secret words"), ("status",), ("tv", "open", TOKEN_LINK),
                         ("tv", "adb", "status"), ("tv", "pipe")):
                self.home.tv(adb=bool({"--adb", "adb", "pipe"} & set(args)))
                p = self.beam(*args, env=debug, impl=impl, input=b"text my secret words\nkey text:my secret\n"
                              if args[-1] == "pipe" else None)
                self.assertEqual(p.returncode, 0, (impl, args, p.stderr))
                stderr += p.stderr
        self.sim.set(refuse_link=1)
        stderr += self.beam("open", TOKEN_LINK, env=debug).stderr
        stderr += self.beam("app", "spotify:track:s3cr3t-t0ken", env=debug).stderr
        for key in ("text:my secret words", " text:my secret words", "KEYCODE_text:my secret words"):
            stderr += self.beam("key", key, env=debug).stderr
        self.sim.set(forget_client=True)
        stderr += self.beam("key", "up", env=debug).stderr
        text = (self.home.state / "beam.log").read_text()
        self.assertIn("androidtv", text)   # it did log
        pems = "".join((self.home.keys_dir / f"androidtv-{f}.pem").read_text() for f in ("cert", "key"))
        secrets = [codes[0], MAC, MAC.replace(":", ""), video, "example.com", "s3cr3t-t0ken", "my secret", "PRIVATE KEY",
                   *(line for line in pems.splitlines() if not line.startswith("-----"))]
        for secret in secrets:
            self.assertNotIn(secret, text)
            self.assertNotIn(secret.encode(), stderr)


# ---------- the bash beam's way: beam-core tv ----------

class BothWays(AdbMixin, BeamTestCase):
    """The Go beam does an Android TV's commands; when the bash beam keeps one (in a scene, with
    a speaker linked, BEAM_NO_CORE=1) it has beam-core tv do the TV's part. The same either way."""

    VIDEO = "dQw4w9WgXcQ"

    def test_beam_tv(self):
        self.addCleanup(repair, self)
        for args in (("status",), ("on",), ("off",), ("vol",), ("vol", "28"), ("volume", "up"), ("vol", "loud"),
                     ("mute",), ("unmute",), ("key", "up", "back"), ("key",), ("key", "nope"), ("play",), ("next",),
                     ("input",), ("hdmi", "2"), ("input", "9"), ("app", "netflix"), ("app", "you"), ("app",),
                     ("launch", "netflix"), ("apps",), ("apps", "--json"), ("foreground",), ("host",),
                     ("open", "https://example.com/"), ("youtube", self.VIDEO), ("yt", self.VIDEO), ("type", "hi"),
                     ("type",), ("pipe",), ("remote",), ("notify", "hi"), ("screen", "off"), ("gridtype", "x"),
                     ("shot",), ("peek",), ("playing",), ("seek", "90"), ("close", "x"), ("moonlight",), ("adb",),
                     ("adb", "pair"), ("adb", "dance"), ("cast",), ("frob",), ("devmode",), ("find",), ("--help",),
                     ("help",), ("pair",), ("pair", NOWHERE)):
            with self.subTest(args=args):
                self.assertEqual(self.same_both_ways("tv", *args, tv=" ".join(args), input=b""),
                                 [f"beam tv {' '.join(args)}"])

    def test_beam_tv_with_adb(self):
        self.home.tv(adb=True)
        files = {"dump": fixture("adb", "uptime.txt") + fixture("adb", "dumpsys-media_session-13.txt"),
                 "components": fixture("adb", "query-activities.txt"), "screen.png": png(4, 2, (10, 20, 30, 255))}
        for args in (("status",), ("apps",), ("apps", "--json"), ("shot", "-"), ("playing",), ("playing", "--json"),
                     ("close", "netflix"), ("type", "--adb", "hi"), ("app", "nothing"), ("adb", "status"),
                     ("moonlight",), ("moonlight", "AB-12", "1")):
            with self.subTest(args=args):
                self.same_both_ways("tv", *args, tv=" ".join(args), adb=files)

    def test_beams_own(self):
        for args, tv in ((("status",), "status"), (("vol",), "vol"), (("vol", "28"), "vol 28"), (("mute",), "mute"),
                         (("unmute",), "unmute"), (("on",), "on"), (("off",), "off"), (("key", "up"), "key up"),
                         (("app", "netflix"), "app netflix"), (("input", "2"), "input 2"), (("play",), "play"),
                         (("type", "hi"), "type hi"), (("notify", "hi"), "notify hi"), (("pipe",), "pipe"),
                         (("remote",), "remote"), (("youtube", self.VIDEO), f"youtube {self.VIDEO}"),
                         (("apps", "--all"), "apps"), (("apps", "--all", "--json"), "apps --json")):
            with self.subTest(args=args):
                self.same_both_ways(*args, tv=tv, input=b"")

    def test_a_tv_only_in_the_learned_file(self):
        # A read-only config (home-manager's) can leave the TV's whole line to the learned file. Beam
        # looks for it in the config only before it hands beam tv to Go, so bash has beam-core tv do it
        self.home.state.mkdir(parents=True, exist_ok=True)
        (self.home.state / "learned").write_text(self.home.config.read_text())
        self.home.config.write_text("")
        for args in (("status",), ("vol", "28"), ("key", "up"), ("app", "netflix"), ("adb",), ("pipe",), ("frob",),
                     ("--help",)):
            with self.subTest(args=args):
                words = " ".join(args)
                self.assertEqual(self.same_both_ways("tv", *args, tv=words, input=b""), [f"tv {words}"])
        for args in (("status",), ("key", "up"), ("living", "vol")):
            with self.subTest(args=args):
                self.assertEqual(self.same_both_ways(*args, tv=" ".join(args[-1:] if args[0] == "living" else args)),
                                 [f"beam {' '.join(args)}"])

    def test_the_bar(self):
        # beam status --json, which the bar and the web remote read: in bash, its TV's part from
        # beam-core tv status
        self.with_adb(dump=fixture("adb", "uptime.txt") + fixture("adb", "dumpsys-media_session-13.txt"))
        got = []
        for impl in ("go", "python"):
            p = self.beam("status", "--json", impl=impl)
            self.assertEqual((p.returncode, p.stderr), (0, b""))
            got.append(json.loads(p.stdout)["tv"])
        self.assertEqual(got[0], got[1])
        self.assertEqual((got[0]["reachable"], got[0]["app"]), (True, LAUNCHER))

    def test_with_a_speaker_linked(self):
        # The TV's own volume, not the speaker's (which nothing answers for here)
        self.home.tvs(("living", self.home.line() + " speaker=den"))
        with self.home.config.open("a") as f:
            f.write(f'BEAM_SPEAKER_den="heos {NOWHERE}"\n')
        for impl in ("go", "python"):
            with self.subTest(impl=impl):
                self.sim.reset()
                self.ok("tv", "vol", out=b"25\n", impl=impl)
                self.ok("tv", "vol", "up", impl=impl)
                self.ok("tv", "mute", impl=impl)
                self.assertEqual((self.sim.state()["volume"], self.sim.state()["muted"]), (26, True))
                self.ok("tv", "unmute", impl=impl)
                self.ok("tv", "status", out=STATUS.replace(b"25", b"26"), impl=impl)
        # and beam status and pipe, Go's with a speaker too
        self.home.core_log.unlink(missing_ok=True)
        p = self.beam("status")
        self.assertEqual((p.returncode, p.stdout, p.stderr),
                         (0, STATUS.replace(b"25", b"26") + b"heos:    volume ?\n", b""))
        self.assertEqual(harness.asked(self.home.core_log), ["beam status"])
        self.home.core_log.unlink()
        self.sim.set(clear=True)
        p = self.beam("pipe", input=b"key up\n")
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        self.assertIn(b'"ready"', p.stdout)
        self.assertEqual(self.sim.keys(), ["DPAD_UP"])
        self.assertEqual(harness.asked(self.home.core_log), ["beam pipe"])

    def test_every_name_of_the_kind(self):
        for kind in ("androidtv", "android", "googletv", "AndroidTV"):
            for impl in ("go", "python"):
                with self.subTest(kind=kind, impl=impl):
                    self.home.tvs(("living", self.home.line().replace("androidtv", kind, 1)))
                    self.ok("tv", "key", "up", impl=impl)

    def test_a_scene(self):
        scenes = self.home.config.parent / "scenes"
        scenes.mkdir(exist_ok=True)
        (scenes / "movie").write_text("tv vol 27\nkey up\napp netflix\n")
        self.addCleanup((scenes / "movie").unlink)
        self.ok("movie", out=b"> beam tv vol 27\n27\n> beam key up\n> beam app netflix\n")
        st = self.sim.state()
        self.assertEqual((st["volume"], self.sim.keys()[-1], st["launches"]), (27, "DPAD_UP", [MARKET + "com.netflix.ninja"]))

    def test_wait_tv(self):
        self.ok("wait-tv", "5", out=b"waiting for the TV (up to 5s)...\n")
        self.home.tv(host=NOWHERE)
        self.fails("wait-tv", "1", out=b"waiting for the TV (up to 1s)...\n", err=b"beam: TV didn't come up within 1s\n")

    def test_help(self):
        self.assertEqual(self.same_both_ways("tv", "--help", tv="--help"), ["beam tv --help"])
        want = self.beam("tv", "--help").stdout
        self.assertIn(b"On an Android TV or Google TV", want)
        self.assertNotIn(b"androidtv ", want)   # a command that's gone
        for impl in ("go", "python"):
            self.assertEqual(self.beam("tv", impl=impl).stdout, want)   # beam tv alone

    def test_without_beam_core(self):
        # Said, for each thing the bash beam does itself, rather than a command not found
        self.home.core_path.unlink()
        self.addCleanup(harness.core_shim, self.home.core_path, self.home.core_log)
        tv = b"an LG, Samsung, Android, Google Cast or HDMI-CEC TV's commands are"
        for args, whose in ((("vol",), tv), (("tv", "key", "up"), tv), (("wait-tv", "1"), b"beam wait-tv is"),
                            (("apps", "--all"), tv)):
            with self.subTest(args=args):
                p = self.beam(*args)
                self.assertEqual((p.returncode, p.stdout), (1, b""))
                self.assertIn(b"beam: " + whose + b" in beam-core, which isn't installed", p.stderr)


class HandedBack(BeamTestCase):
    """What beam-core hands back to the bash beam on an Android TV: the same as without it."""

    def test_what_only_bash_says(self):
        for args in (("devmode",),):
            with self.subTest(args=args):
                self.assertEqual(self.same_both_ways(*args), [f"beam {' '.join(args)}"])
                self.assertNotEqual(self.beam(*args).returncode, 0)

    def test_no_beam_core_fails_it(self):
        self.home.core_path.unlink()
        self.addCleanup(harness.core_shim, self.home.core_path, self.home.core_log)
        with self.assertRaisesRegex(AssertionError, "beam-core never ran"):
            self.same_both_ways("devmode")


class Setup(BeamTestCase):
    """beam setup with the address of the simulator: one on this computer is asked even under
    BEAM_NO_DISCOVERY. On a whole network: test_beam_setup.py."""

    def setUp(self):
        super().setUp()
        self.addCleanup(repair, self)
        # setup saves the address alone, so this TV is on the usual ports
        self.other = atv.Sim("--api-port", "6466", "--pair-port", "6467")
        self.addCleanup(self.other.stop)

    def saved(self):
        return sorted(self.home.config.read_text().splitlines())

    def test_a_new_tv(self):
        self.home.config.write_text("")
        self.home.core_log.unlink(missing_ok=True)
        p = self.pair_with_code(self.home, "setup", self.other.host, sim=self.other)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn(b"pairing: the TV shows a code; type it here\n", p.stderr)
        self.assertEqual(self.saved(), ["BEAM_TV=androidtv", f"BEAM_TV_androidtv='androidtv {self.other.host} mac={MAC}'"])
        self.assertEqual(harness.asked(self.home.core_log), [f"beam setup {self.other.host}"])

    def test_one_set_up_already_isnt_paired_again(self):
        self.home.config.write_text(f'BEAM_TV=den\nBEAM_TV_den="androidtv {self.other.host} adb=1 adbport=37123"\n')
        p = self.pair_with_code(self.home, "pair", sim=self.other)
        self.assertEqual(p.returncode, 0, p.stderr)
        config = self.saved()
        self.other.set(clear=True)
        before = self.other.state()["pair_connections"]
        p = self.beam("setup", self.other.host)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual((self.saved(), self.other.state()["pair_connections"]), (config, before))

    @unittest.skipUnless(sys.platform.startswith("linux"), "two TVs need an address each")
    def test_network_debugging_is_set_up_on_the_tv_found(self):
        # ...and not on the current one, another Android TV
        self.home.tvs(("living", self.home.line()), ("den", f"androidtv {self.other.host}"), current="den")
        p = self.pair_with_code(self.home, "pair", sim=self.other)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.home.tvs(("living", self.home.line()), ("den", f"androidtv {self.other.host} mac={MAC}"))
        self.home.adb(connect=f"connected to {self.other.host}:5555")
        t = harness.Terminal(self, self.home.argv("setup", self.other.host), self.home.beam_env(), self.home.root)
        t.wait_for(b"also turn on network debugging (ADB)")
        t.write(b"y\n")
        t.wait_for(b"Wireless debugging\"? [y/N] ")
        t.write(b"n\n")
        t.wait_for(b"press Enter to connect to " + self.other.host.encode())
        t.write(b"\n")
        t.wait_for(b"Now: beam -t den tv shot")
        self.assertEqual(t.wait(60), 0, bytes(t.out))
        self.assertEqual(self.saved(), ["BEAM_TV=den", f"BEAM_TV_den='androidtv {self.other.host} mac={MAC} adb=1'",
                                        f'BEAM_TV_living="{self.home.line()}"'])

    def test_a_pairing_that_fails(self):
        self.home.config.write_text("")
        p = self.beam("setup", self.other.host, input=b"zz\nzz\nzz\n")
        self.assertEqual(p.returncode, 1)
        self.assertIn(b"pairing didn't finish; run beam setup again", p.stderr)
        self.assertNotIn("androidtv", self.home.config.read_text())   # forgotten again

    def test_without_beam_core(self):
        self.home.config.write_text("")
        self.home.core_path.unlink()
        self.addCleanup(harness.core_shim, self.home.core_path, self.home.core_log)
        p = self.beam("setup")
        self.assertEqual(p.returncode, 1)
        self.assertIn(b"beam-core, which isn't installed", p.stderr)
        self.assertNotIn("androidtv", self.home.config.read_text())

    def test_status_json_without_beam_core(self):
        # the bar's: a TV that can't be reached, and nothing else said
        self.home.core_path.unlink()
        self.addCleanup(harness.core_shim, self.home.core_path, self.home.core_log)
        p = self.beam("status", "--json")
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        tv = json.loads(p.stdout)["tv"]
        self.assertEqual((tv["id"], tv["reachable"], tv["on"]), ("living", False, False))


class FromPython(AdbMixin, BeamTestCase):
    """A TV paired and set up with the Python androidtv works on, with nothing done again: its
    certificate and key, its MAC address, and network debugging on the port it saved. The files
    are what androidtv itself wrote (atv.FROM_PYTHON), and a certificate and key of its kind, on
    a TV that knows the certificate."""

    def setUp(self):
        super().setUp()
        self.identity = pathlib.Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.identity)
        atv.make_identity(self.identity)
        self.sim = atv.Sim("--api-port", "6466", "--pair-port", "6467", "--paired",
                           str(self.identity / "androidtv-cert.pem"))
        self.addCleanup(self.sim.stop)
        self.home = atv.BeamHome(self.sim)
        self.addCleanup(self.home.cleanup)
        self.addCleanup(self.no_androidtv)

    def as_python_left_it(self, kind):
        """The files of one of the fixtures, as androidtv made them (and their modes)."""
        self.home.keys_dir.mkdir(mode=0o700, exist_ok=True)
        files = {}
        for f in ("androidtv-cert.pem", "androidtv-key.pem"):
            files[self.home.keys_dir / f] = (self.identity / f).read_text(), 0o600
        self.home.state.mkdir(parents=True, exist_ok=True)
        for f, to in (("config", self.home.config), ("learned", self.home.state / "learned")):
            src = atv.FROM_PYTHON / kind / f
            if src.exists():
                files[to] = src.read_text().replace("{host}", self.sim.host), 0o644
        for to, (text, mode) in files.items():
            to.write_text(text)
            to.chmod(mode)
        if kind == "config-read-only":
            self.home.config.chmod(0o444)
            self.home.config.parent.chmod(0o555)
            self.addCleanup(self.home.config.parent.chmod, 0o755)
        return {f: text for f, (text, _) in files.items()}

    def test_nothing_is_set_up_again(self):
        for kind, name in (("config-writable", "androidtv"), ("config-read-only", "living")):
            files = self.as_python_left_it(kind)
            for impl in ("go", "python"):
                with self.subTest(kind=kind, impl=impl):
                    self.home.adb_reset()
                    self.home.adb(**{"screen.png": png(4, 2, (10, 20, 30, 255))})
                    self.sim.set(clear=True)
                    self.ok("status", out=STATUS, impl=impl)
                    self.ok("key", "up", impl=impl)
                    self.ok(name, "key", "down", impl=impl)
                    self.assertEqual(self.sim.keys(), ["DPAD_UP", "DPAD_DOWN"])
                    self.ok("shot", "-", out=png(4, 2, (10, 20, 30, 255)), impl=impl)
                    self.assertIn(["connect", f"{self.sim.host}:37123"], self.home.adb_calls())
                    p = self.beam("tv", "adb", "status", impl=impl)
                    self.assertIn(f"{self.sim.host}:37123".encode(), p.stdout)
                    self.assertEqual(self.sim.state()["pair_connections"], 0)
                    self.assertEqual({f: f.read_text() for f in files}, files)

    def test_a_different_device_is_refused_by_the_mac_it_saved(self):
        self.as_python_left_it("config-writable")
        text = self.home.config.read_text()
        self.home.config.write_text(text.replace(MAC, "02:00:00:00:00:99"))
        self.fails("key", "up", err=another_device(self.sim.host, "androidtv"))

    def test_pairing_again_puts_right_another_tvs_mac(self):
        # androidtv pair <ip> for a second TV could save its MAC address on the first one's line
        # (or in the learned file, with a config it couldn't write)
        wrong = "02:00:00:00:00:99"
        for kind, name in (("config-writable", "androidtv"), ("config-read-only", "living")):
            with self.subTest(kind=kind):
                if kind == "config-read-only":
                    (self.home.state / "learned").unlink(missing_ok=True)
                self.as_python_left_it(kind)
                file = self.home.config if kind == "config-writable" else self.home.state / "learned"
                self.assertIn(MAC, file.read_text())
                file.write_text(file.read_text().replace(MAC, wrong))
                self.fails("key", "up", err=another_device(self.sim.host, name))
                p = self.pair_with_code(self.home, "-t", name, "pair", sim=self.sim)
                self.assertEqual((p.returncode, p.stderr), (0, b""))
                self.assertIn(MAC, file.read_text())
                self.assertNotIn(wrong, file.read_text())
                self.sim.set(clear=True)
                self.ok("key", "up")
                self.assertEqual(self.sim.keys(), ["DPAD_UP"])

    def test_pairing_another_tv_keeps_the_certificate(self):
        # Every TV knows this machine by the one certificate: a new one would unpair them all
        files = self.as_python_left_it("config-writable")
        self.sim.set(forget_client=True)
        p = self.pair_with_code(self.home, "pair", sim=self.sim)
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        self.assertEqual({f: f.read_text() for f in files}, files)
        self.ok("status", out=STATUS, err=b"")


if __name__ == "__main__":
    unittest.main()
