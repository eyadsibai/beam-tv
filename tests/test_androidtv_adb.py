"""Android TV over network debugging (ADB): atvadb.py's parsing and adb calls, and the
androidtv commands built on them. adb is a stub that records its arguments and prints what
a real adb and Android TV print; nothing here reaches a real device.

The `dumpsys media_session` fixtures follow AOSP's own output, frameworks/base at
android12-release, android13-release and android14-release:
  services/core/java/com/android/server/media/MediaSessionService.java   (dump, dumpLocked)
  services/core/java/com/android/server/media/MediaSessionStack.java     (dump)
  services/core/java/com/android/server/media/MediaSessionRecord.java    (dump, toString)
  media/java/android/media/session/PlaybackState.java                    (toString; 14 adds
                                                                           "PLAYING(3)")
  media/java/android/media/session/MediaSession.java   ("size=N, description=" + MediaDescription,
                                                         which is "title, subtitle, description")
`cmd package query-activities --components` prints ComponentName.flattenToShortString() a line
(PackageManagerShellCommand.runQueryIntentActivities)."""

import asyncio
import contextlib
import importlib.util
import io
import json
import os
import pathlib
import re
import shlex
import shutil
import struct
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import zlib
from importlib.machinery import SourceFileLoader
from unittest import mock

sys.dont_write_bytecode = True
ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN_DIR = ROOT / ".local" / "bin"
SHARE_DIR = ROOT / ".local" / "share" / "beam"
sys.path.insert(0, str(SHARE_DIR))
for var in ("XDG_CONFIG_HOME", "XDG_STATE_HOME"):  # never the real settings, even run alone
    os.environ.setdefault(var, tempfile.mkdtemp(prefix="beam-adb-tests-"))

import atvadb  # noqa: E402
import tvcommon  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN


def load_script(name):
    path = str(BIN_DIR / name)
    spec = importlib.util.spec_from_loader(f"{name}_adb_tests", SourceFileLoader(f"{name}_adb_tests", path))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


androidtv = load_script("androidtv")
TV = "192.0.2.31"  # TEST-NET: never a real TV

UPTIME = "81725.45 160532.10\n"

DUMP_12 = """MEDIA SESSION SERVICE (dumpsys media_session)

3 sessions listeners.
Global priority session is null
User Records:
Record for full_user=0
  Volume key long-press listener: null
  Volume key long-press listener package: null
  Media key listener: null
  Media key listener package: null
  OnMediaKeyEventDispatchedListener: added 0 listener(s)
  OnMediaKeyEventSessionChangedListener: added 1 listener(s)
    from com.google.android.tvlauncher
  Last MediaButtonReceiver: MBR {pkg=com.google.android.youtube.tv, type=1}
  Media button session is com.google.android.youtube.tv/MediaSessionHelper (userId=0)
  Sessions Stack - have 2 sessions:
    MediaSessionHelper com.google.android.youtube.tv/MediaSessionHelper (userId=0)
      ownerPid=5123, ownerUid=10093, userId=0
      package=com.google.android.youtube.tv
      launchIntent=null
      mediaButtonReceiver=MBR {pkg=com.google.android.youtube.tv, type=1}
      active=true
      flags=3
      rating type=0
      controllers: 4
      state=PlaybackState {state=3, position=73215, buffered position=95000, speed=1.0, updated=81723456, actions=3669, custom actions=[], active item id=-1, error=null}
      audioAttrs=AudioAttributes: usage=USAGE_MEDIA content=CONTENT_TYPE_UNKNOWN flags=0x800 tags= bundle=null
      volumeType=1, controlType=2, max=100, current=40
      metadata: size=7, description=Never Gonna Give You Up, Rick Astley, null
      queueTitle=null, size=0
    ExoPlayer com.plexapp.android/ExoPlayer (userId=0)
      ownerPid=6022, ownerUid=10101, userId=0
      package=com.plexapp.android
      launchIntent=null
      mediaButtonReceiver=null
      active=false
      flags=3
      rating type=0
      controllers: 1
      state=PlaybackState {state=2, position=1200000, buffered position=0, speed=0.0, updated=80000000, actions=822, custom actions=[], active item id=-1, error=null}
      audioAttrs=AudioAttributes: usage=USAGE_MEDIA content=CONTENT_TYPE_MOVIE flags=0x800 tags= bundle=null
      volumeType=1, controlType=2, max=100, current=40
      metadata: size=4, description=Old Film, null, null
      queueTitle=null, size=0
Audio playback (lastly played comes first)
  uid=10093 packages=com.google.android.youtube.tv
"""  # noqa: E501 (dumpsys lines as Android prints them)

# Android 13: the same layout; a paused session and a title with commas in it
DUMP_13 = """MEDIA SESSION SERVICE (dumpsys media_session)

2 sessions listeners.
Global priority session is null
User Records:
Record for full_user=0
  Volume key long-press listener: null
  Media key listener: null
  Last MediaButtonReceiver: null
  Media button session is com.netflix.ninja/NetflixMediaSession (userId=0)
  Sessions Stack - have 1 sessions:
    NetflixMediaSession com.netflix.ninja/NetflixMediaSession (userId=0)
      ownerPid=7001, ownerUid=10120, userId=0
      package=com.netflix.ninja
      launchIntent=null
      mediaButtonReceiver=null
      active=true
      flags=3
      rating type=0
      controllers: 2
      state=PlaybackState {state=2, position=1834000, buffered position=0, speed=0.0, updated=81700000, actions=1078, custom actions=[], active item id=-1, error=null}
      audioAttrs=AudioAttributes: usage=USAGE_MEDIA content=CONTENT_TYPE_MOVIE flags=0x800 tags= bundle=null
      volumeType=1, controlType=2, max=100, current=40
      metadata: size=5, description=Stranger Things, Chapter One: The Vanishing, Season 1, null
      queueTitle=null, size=0
"""  # noqa: E501 (dumpsys lines as Android prints them)

# Android 14: "state=PLAYING(3)", and names for the volume type and control
DUMP_14 = """MEDIA SESSION SERVICE (dumpsys media_session)

4 sessions listeners.
Global priority session is null
User Records:
Record for full_user=0
  Volume key long-press listener: null
  Media key listener: null
  Last MediaButtonReceiver: null
  Media button session is com.spotify.tv.android/spotify-media-session (userId=0)
  Sessions Stack - have 1 sessions:
    spotify-media-session com.spotify.tv.android/spotify-media-session (userId=0)
      ownerPid=8123, ownerUid=10130, userId=0
      package=com.spotify.tv.android
      launchIntent=null
      mediaButtonReceiver=null
      active=true
      flags=3
      rating type=2
      controllers: 3
      state=PlaybackState {state=PLAYING(3), position=60000, buffered position=0, speed=1.0, updated=81715450, actions=7095, custom actions=[], active item id=12, error=null}
      audioAttrs=AudioAttributes: usage=USAGE_MEDIA content=CONTENT_TYPE_MUSIC flags=0x800 tags= bundle=null
      volumeType=LOCAL, controlType=ABSOLUTE, max=100, current=40, volumeControlId=null
      metadata: size=9, description=Bohemian Rhapsody, Queen, A Night at the Opera
      queueTitle=null, size=12
"""  # noqa: E501 (dumpsys lines as Android prints them)

COMPONENTS = """com.google.android.youtube.tv/com.google.android.apps.youtube.tv.activity.ShellActivity
com.netflix.ninja/.MainActivity
com.plexapp.android/com.plexapp.plex.activities.SplashActivity
com.android.tv.settings/.MainSettings
org.jellyfin.androidtv/.ui.startup.StartupActivity
com.evil;reboot/.Main
$(reboot)/.Main
com.netflix.ninja/.OtherActivity
"""


def png(width, height, pixel):
    """A tiny RGBA PNG of one colour, filtered the way screencap's encoder may (Sub)."""
    row = b"\x01" + bytes(pixel) + b"\x00" * (4 * (width - 1))
    raw = row * height

    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))
    return (atvadb.PNG_MAGIC + chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 6, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b""))


def noisy_png(width, height):
    raw = b"".join(b"\x00" + bytes((x * 7 + y * 13) % 256 for x in range(width * 4)) for y in range(height))

    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))
    return (atvadb.PNG_MAGIC + chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 6, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b""))


# The stub: records argv (one JSON list a line), answers from files in $ADB_STUB. A tiny
# player: fast-forward and rewind move its position by STEP seconds.
STUB = r'''#!/usr/bin/env python3
import json, os, pathlib, sys, time
d = pathlib.Path(os.environ["ADB_STUB"])
args = sys.argv[1:]
with open(d / "log", "a") as f:
    f.write(json.dumps(args) + "\n")
def read(name, default=""):
    p = d / name
    return p.read_text() if p.exists() else default
if (d / "hang").exists():
    time.sleep(30)
state = read("devstate").strip()            # "", device, unauthorized, offline
serial = read("serial", "192.0.2.31:5555").strip()
if args == ["devices"]:
    if ">" in state:                    # "offline>device": offline this once, then device
        state, rest = state.split(">", 1)
        (d / "devstate").write_text(rest)
    print("List of devices attached")
    if state:
        print(f"{serial}\t{state}")
    sys.exit(0)
if args[:1] == ["connect"]:
    msg = read("connect", f"connected to {args[1]}")
    print(msg.strip())
    if msg.startswith("connected"):
        (d / "devstate").write_text(read("after_connect", "device"))
        (d / "serial").write_text(args[1])
    sys.exit(0)                         # adb exits 0 even when connect fails
if args[:1] == ["pair"]:
    print("Successfully paired to " + args[1] + " [guid=adb-ABC]" if args[2] == "123456"
          else "Failed: Wrong password or connection was dropped.")
    sys.exit(0)
if args[:2] == ["mdns", "services"]:
    print("List of discovered mdns services")
    print(read("mdns").rstrip())
    sys.exit(0)
if args[:1] == ["disconnect"]:
    sys.exit(0)
if args[:1] == ["-s"]:
    if state != "device":
        sys.stderr.write({"unauthorized": "error: device unauthorized.\n", "offline": "error: device offline\n",
                          "gone": "adb: error: failed to get feature set: device offline\n"}
                         .get(state, f"error: device '{args[1]}' not found\n"))
        sys.exit(1)
    kind, cmd = args[2], args[3]
    if kind == "exec-out" and cmd == "screencap -p":
        sys.stdout.buffer.write((d / "screen.png").read_bytes())
        sys.exit(0)
    if cmd == "cat /proc/uptime; dumpsys media_session":
        pos = read("position")
        if pos:
            step_state = read("player_state", "PAUSED(2)").strip()
            print("81725.45 160532.10")
            print(read("dump_head"), end="")
            print("      active=true")
            print(f"      state=PlaybackState {{state={step_state}, position={int(float(pos) * 1000)}, buffered position=0, "
                  "speed=0.0, updated=81725450, actions=3669, custom actions=[], active item id=-1, error=null}")
            print("      metadata: size=3, description=A Film, null, null")
        else:
            print(read("dump"), end="")
        sys.exit(0)
    if cmd.startswith("cmd media_session dispatch "):
        if read("dispatch_err"):         # Android 9: no such command, said on stderr, status 0
            sys.stderr.write(read("dispatch_err"))
            sys.exit(0)
        key = cmd.rsplit(" ", 1)[1]
        step = float(read("step", "10"))
        if read("position"):
            p = float(read("position")) + {"fast-forward": step, "rewind": -step}.get(key, 0)
            (d / "position").write_text(str(max(0.0, p)))
        sys.exit(0)
    if cmd.startswith("cmd package query-activities"):
        print(read("components"), end="")
        sys.exit(0)
    if cmd == "pm list packages -3":
        print(read("packages"), end="")
        sys.exit(0)
    if cmd.startswith("am start "):
        sys.stderr.write(read("am_start_err"))
        sys.exit(0)                     # am start exits 0 even when it refuses
    if cmd.startswith("monkey "):
        print(read("monkey", "Events injected: 1"))
        sys.exit(0)
    if cmd.startswith("pm path "):
        if read("installed"):
            print("package:/data/app/com.limelight-1/base.apk")
        sys.exit(0)
    sys.exit(0)
sys.exit(0)
'''


class StubAdb(unittest.TestCase):
    """A scratch config and a stub adb first on PATH."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = pathlib.Path(self.tmp.name)
        (self.dir / "bin").mkdir()
        (self.dir / "bin" / "adb").write_text(STUB.replace("#!/usr/bin/env python3", f"#!{sys.executable}", 1))
        (self.dir / "bin" / "adb").chmod(0o755)
        self.env = mock.patch.dict(os.environ, {
            "ADB_STUB": str(self.dir), "PATH": f"{self.dir / 'bin'}{os.pathsep}{os.environ['PATH']}",
            "XDG_CONFIG_HOME": str(self.dir / "config"), "XDG_STATE_HOME": str(self.dir / "state")})
        self.env.start()
        for var in ("BEAM_TV", "ANDROIDTV_HOST"):
            os.environ.pop(var, None)

    def tearDown(self):
        self.env.stop()
        self.tmp.cleanup()

    def put(self, name, text):
        p = self.dir / name
        if isinstance(text, bytes):
            p.write_bytes(text)
        else:
            p.write_text(text)

    def calls(self):
        log = self.dir / "log"
        return [json.loads(line) for line in log.read_text().splitlines()] if log.exists() else []

    def configure(self, line=f"androidtv {TV} adb=1"):
        conf = self.dir / "config" / "beam"
        conf.mkdir(parents=True, exist_ok=True)
        (conf / "config").write_text(f'BEAM_TV=bedroom\nBEAM_TV_bedroom="{line}"\n')

    def dev(self, connected=True):
        if connected:
            self.put("devstate", "device")
        return atvadb.Device(TV)


class Parsing(unittest.TestCase):
    def test_devices_and_connect_answers(self):
        self.assertEqual(atvadb.parse_devices("* daemon started successfully\nList of devices attached\n"
                                              "192.0.2.31:5555\tdevice\n192.0.2.32:5555\tunauthorized\n\n"),
                         {"192.0.2.31:5555": "device", "192.0.2.32:5555": "unauthorized"})
        self.assertEqual(atvadb.parse_connect("connected to 192.0.2.31:5555\n")[0], True)
        self.assertEqual(atvadb.parse_connect("already connected to 192.0.2.31:5555")[0], True)
        for bad in ("failed to connect to '192.0.2.31:5555': Connection refused",
                    "failed to authenticate to 192.0.2.31:37123", "", "cannot connect to 192.0.2.31:5555: timed out"):
            self.assertFalse(atvadb.parse_connect(bad)[0], bad)
        self.assertTrue(atvadb.parse_pair("Successfully paired to 192.0.2.31:37099 [guid=adb-X]")[0])
        self.assertFalse(atvadb.parse_pair("Failed: Wrong password or connection was dropped.")[0])

    def test_mdns_finds_the_wireless_debugging_port(self):
        out = ("List of discovered mdns services\n"
               "adb-ABC-xyz\t_adb-tls-pairing._tcp\t192.0.2.31:37099\n"
               "adb-ABC-xyz\t_adb-tls-connect._tcp\t192.0.2.31:41234\n"
               "adb-DEF-uvw\t_adb-tls-connect._tcp.\t192.0.2.99:40000\n")
        self.assertEqual(atvadb.parse_mdns(out, "192.0.2.31"), 41234)
        self.assertEqual(atvadb.parse_mdns(out, "192.0.2.99"), 40000)
        self.assertIsNone(atvadb.parse_mdns(out, "192.0.2.50"))
        self.assertIsNone(atvadb.parse_mdns("garbage\n\x00\xff", "192.0.2.31"))

    def test_launchable_packages_skip_anything_that_isnt_a_package(self):
        self.assertEqual(atvadb.parse_components(COMPONENTS),
                         ["com.google.android.youtube.tv", "com.netflix.ninja", "com.plexapp.android",
                          "com.android.tv.settings", "org.jellyfin.androidtv"])
        self.assertEqual(atvadb.parse_packages("package:com.a.b\npackage:bad pkg\nnoise\npackage:com.a.b\n"
                                               "package:$(id)\npackage:org.c.d\n"), ["com.a.b", "org.c.d"])
        self.assertEqual(atvadb.parse_components("No activities found\n"), [])
        self.assertEqual(atvadb.parse_components(""), [])

    def test_labels(self):
        known = {"com.netflix.ninja": "Netflix"}
        self.assertEqual(atvadb.label_for("com.netflix.ninja", known), "Netflix")
        self.assertEqual(atvadb.label_for("com.hbo.hbonow", known), "Hbonow")
        self.assertEqual(atvadb.label_for("org.jellyfin.androidtv", known), "Jellyfin")
        self.assertEqual(atvadb.label_for("tv.pluto.android", known), "Pluto")

    def test_android_12_number_states(self):
        sessions = atvadb.parse_media_sessions(UPTIME + DUMP_12)
        self.assertEqual([s["package"] for s in sessions], ["com.google.android.youtube.tv", "com.plexapp.android"])
        yt = sessions[0]
        self.assertEqual((yt["active"], yt["state"], yt["position"], yt["speed"], yt["updated"]),
                         (True, 3, 73215, 1.0, 81723456))
        self.assertEqual((yt["title"], yt["subtitle"]), ("Never Gonna Give You Up", "Rick Astley"))
        self.assertFalse(sessions[1]["active"])
        now = atvadb.now_playing_from(UPTIME + DUMP_12)
        # 73.215 s when reported, plus the 1.994 s since (uptime 81725.45 s, updated 81723.456 s)
        self.assertEqual(now, {"package": "com.google.android.youtube.tv", "title": "Never Gonna Give You Up",
                               "subtitle": "Rick Astley", "state": "playing", "position": 75})

    def test_android_13_paused_and_a_title_with_commas(self):
        now = atvadb.now_playing_from(UPTIME + DUMP_13)
        self.assertEqual(now["state"], "paused")
        self.assertEqual(now["position"], 1834)  # paused: not counted on
        self.assertEqual((now["title"], now["subtitle"]), ("Stranger Things, Chapter One: The Vanishing", "Season 1"))

    def test_a_session_tag_with_spaces(self):
        # The app names its session; "My Player com.example.player/My Player (userId=0)"
        dump = DUMP_13.replace("NetflixMediaSession", "My Player")
        sessions = atvadb.parse_media_sessions(dump)
        self.assertEqual([(s["package"], s["tag"], s["active"]) for s in sessions],
                         [("com.netflix.ninja", "My Player", True)])
        self.assertEqual(atvadb.now_playing_from(UPTIME + dump)["position"], 1834)

    def test_titles_lose_control_characters(self):
        # An app sets its own title: an escape sequence in it mustn't reach a terminal
        self.assertEqual(atvadb.parse_description("\x1b]0;pwned\x07Evil\x1b[2J, Artist\r, null"),
                         ("]0;pwnedEvil[2J", "Artist"))
        self.assertEqual(atvadb.parse_description("null, null, null"), ("", ""))

    def test_android_14_named_states(self):
        now = atvadb.now_playing_from(UPTIME + DUMP_14)
        self.assertEqual((now["package"], now["state"], now["title"], now["subtitle"]),
                         ("com.spotify.tv.android", "playing", "Bohemian Rhapsody", "Queen"))
        self.assertEqual(now["position"], 70)  # 60 s at 81715.45, ten seconds before
        self.assertEqual(atvadb.parse_playback_state("state=PlaybackState {state=BUFFERING(6), position=5}")["state"], 6)

    def test_nothing_playing_and_garbage(self):
        self.assertIsNone(atvadb.now_playing_from(""))
        self.assertIsNone(atvadb.now_playing_from(UPTIME + "MEDIA SESSION SERVICE (dumpsys media_session)\n"
                                                  "  Sessions Stack - have 0 sessions:\n"))
        self.assertIsNone(atvadb.now_playing_from("\x00\xff garbage\n" * 50))
        # Only the inactive Plex session: nothing plays
        self.assertIsNone(atvadb.now_playing_from(UPTIME + DUMP_12.replace("active=true", "active=false")))
        # Cut off in the middle (a timeout), or no uptime line: still parses what's there
        cut = DUMP_12[:DUMP_12.index("audioAttrs")]
        self.assertEqual(atvadb.now_playing_from("not uptime\n" + cut)["position"], 73)
        # A package that isn't one isn't trusted: that session is skipped (Plex's isn't active)
        evil = DUMP_12.replace("com.google.android.youtube.tv/MediaSessionHelper", "a;reboot/MediaSessionHelper")
        self.assertIsNone(atvadb.now_playing_from(UPTIME + evil))

    def test_black_screenshots(self):
        self.assertTrue(atvadb.looks_black(png(64, 36, (0, 0, 0, 255))))
        self.assertFalse(atvadb.looks_black(png(64, 36, (200, 30, 30, 255))))
        self.assertFalse(atvadb.looks_black(noisy_png(64, 36)))
        self.assertFalse(atvadb.looks_black(b"not a png"))
        self.assertFalse(atvadb.looks_black(atvadb.PNG_MAGIC + b"\x00\x00"))

    def test_quoting_for_the_tvs_shell(self):
        self.assertEqual(atvadb.quote(["am", "force-stop", "com.a"]), "am force-stop com.a")
        self.assertEqual(atvadb.quote(["input", "text", "a;reboot"]), "input text 'a;reboot'")
        self.assertEqual(atvadb.quote(["x", "it's $(id) `id`"]), "x 'it'\"'\"'s $(id) `id`'")
        for host in ("192.0.2.1; reboot", "", "a b", "$(id)"):
            with self.assertRaises(atvadb.AdbError):
                atvadb.Device(host)
        for port in ("0", "70000", "5555;id", None):
            with self.assertRaises(atvadb.AdbError):
                atvadb.Device(TV, port)


class Calls(StubAdb):
    def test_connects_only_when_not_connected(self):
        dev = atvadb.Device(TV).connect()
        self.assertEqual(self.calls(), [["devices"], ["connect", "192.0.2.31:5555"], ["devices"]])
        dev.connect()
        self.assertEqual(self.calls()[-1], ["devices"])

    def test_connect_failures(self):
        self.put("connect", "failed to connect to '192.0.2.31:5555': Connection refused")
        with self.assertRaises(atvadb.Unreachable):
            atvadb.Device(TV).connect()
        self.put("connect", "failed to authenticate to 192.0.2.31:37123")
        with self.assertRaises(atvadb.Unauthorized) as cm:
            atvadb.Device(TV, 37123).connect()
        self.assertIn("pairing", str(cm.exception))
        self.put("devstate", "unauthorized")
        with self.assertRaises(atvadb.Unauthorized):
            atvadb.Device(TV).connect()
        self.put("devstate", "offline")
        with self.assertRaises(atvadb.Offline):
            atvadb.Device(TV).connect()

    def test_a_tv_offline_for_a_moment_after_connecting_is_waited_for(self):
        # adb lists a TV it has just connected to as offline while they shake hands
        self.put("after_connect", "offline>offline>device")
        naps = []
        dev = atvadb.Device(TV).connect(sleep=naps.append)
        self.assertEqual(dev.serial, "192.0.2.31:5555")
        self.assertEqual(len(naps), 2)
        # One that stays offline is said so, after a bounded wait
        self.put("devstate", "")
        self.put("after_connect", "offline")
        naps.clear()
        with self.assertRaises(atvadb.Offline):
            atvadb.Device(TV).connect(sleep=naps.append)
        self.assertEqual(len(naps), atvadb.CONNECT_SETTLE)

    def test_a_command_on_an_unauthorized_or_gone_tv(self):
        dev = atvadb.Device(TV)
        for state, err in (("unauthorized", atvadb.Unauthorized), ("offline", atvadb.Offline), ("", atvadb.Unreachable),
                           ("gone", atvadb.Offline)):  # newer adb: "adb: error: ..."
            self.put("devstate", state)
            with self.assertRaises(err):
                dev.shell("pm", "list", "packages")

    def test_adb_missing(self):
        with mock.patch.dict(os.environ, {"PATH": str(self.dir / "nothing")}):
            with self.assertRaises(atvadb.AdbMissing) as cm:
                atvadb.Device(TV).connect()
        self.assertIn("android-tools", str(cm.exception))

    def test_timeout(self):
        self.put("hang", "")
        with self.assertRaises(atvadb.Unreachable) as cm:
            atvadb.Device(TV, timeout=0.5).connect()
        self.assertIn("didn't finish", str(cm.exception))

    def test_a_typed_percent_s_stays_itself(self):
        # input text reads %s as a space; a literal one goes in two calls so it can't
        dev = self.dev()
        atvadb.input_text(dev, "50%s off% now")
        self.assertEqual([c[-1] for c in self.calls() if c[-1].startswith("input")],
                         ["input text 50%", "input text s%soff%%snow"])  # Android: "50%" + "s off% now"

    def test_every_call_is_an_argv_with_one_quoted_shell_command(self):
        dev = self.dev()
        atvadb.input_text(dev, "a b; reboot")
        atvadb.force_stop(dev, "com.netflix.ninja")
        atvadb.media_key(dev, "fast-forward")
        self.assertEqual(self.calls(), [
            ["-s", "192.0.2.31:5555", "shell", "input text 'a%sb;%sreboot'"],
            ["-s", "192.0.2.31:5555", "shell", "am force-stop com.netflix.ninja"],
            ["-s", "192.0.2.31:5555", "shell", "cmd media_session dispatch fast-forward"]])
        for bad in ("com.evil; reboot", "$(id)", "", "a"):
            with self.assertRaises(atvadb.AdbError):
                atvadb.force_stop(dev, bad)
        for bad in ("héllo", "line\nbreak", ""):
            with self.assertRaises(atvadb.AdbError):
                atvadb.input_text(dev, bad)
        with self.assertRaises(atvadb.AdbError):
            atvadb.media_key(dev, "reboot")
        with self.assertRaises(atvadb.AdbError):
            atvadb.press(dev, "HOME; reboot")
        self.assertEqual(len(self.calls()), 3)  # none of the bad ones ran

    def test_screencap(self):
        shot = png(8, 8, (10, 200, 10, 255))
        self.put("screen.png", shot)
        self.assertEqual(atvadb.screencap(self.dev()), shot)
        self.assertEqual(self.calls()[-1], ["-s", "192.0.2.31:5555", "exec-out", "screencap -p"])
        self.put("screen.png", b"/system/bin/sh: screencap: inaccessible or not found\n")
        with self.assertRaises(atvadb.AdbError) as cm:
            atvadb.screencap(self.dev())
        self.assertIn("didn't send a picture", str(cm.exception))

    def test_launchable_falls_back_to_third_party_packages(self):
        self.put("components", COMPONENTS)
        self.assertIn("org.jellyfin.androidtv", atvadb.launchable(self.dev()))
        self.put("components", "Error: Unknown option: --components\n")
        self.put("packages", "package:com.a.app\npackage:org.b.app\n")
        self.assertEqual(atvadb.launchable(self.dev()), ["com.a.app", "org.b.app"])
        self.assertEqual(self.calls()[-1], ["-s", "192.0.2.31:5555", "shell", "pm list packages -3"])

    def test_seek_steps_and_checks(self):
        self.put("dump_head", "  Sessions Stack - have 1 sessions:\n"
                              "    Player com.example.player/Player (userId=0)\n")
        self.put("position", "30")
        sleep = mock.Mock()
        self.assertLessEqual(abs(atvadb.seek(self.dev(), 125, sleep=sleep) - 125), 6)
        keys = [c[3] for c in self.calls() if c[3].startswith("cmd media_session")]
        self.assertEqual(keys[0], "cmd media_session dispatch fast-forward")  # one, to learn the step
        self.assertEqual(len(keys), 9)    # then 8 more of the 10-second steps: 120, near enough
        self.put("position", "300")
        atvadb.seek(self.dev(), 280, sleep=sleep)
        self.assertEqual(self.calls()[-2][3], "cmd media_session dispatch rewind")
        self.put("step", "0")             # an app that ignores fast-forward
        with self.assertRaises(atvadb.AdbError) as cm:
            atvadb.seek(self.dev(), 600, sleep=sleep)
        self.assertIn("doesn't jump", str(cm.exception))
        (self.dir / "position").unlink()
        self.put("dump", UPTIME + "  Sessions Stack - have 0 sessions:\n")
        with self.assertRaises(atvadb.AdbError):
            atvadb.seek(self.dev(), 10, sleep=sleep)

    def test_moonlight_into_the_stream(self):
        dev = self.dev()
        atvadb.open_moonlight(dev, "8D2F5E6A-1B2C-4D3E-9F00-112233445566", 1234567)
        self.assertEqual(self.calls()[-1], ["-s", "192.0.2.31:5555", "shell",
                                            "am start -n com.limelight/.ShortcutTrampoline --es UUID "
                                            "8D2F5E6A-1B2C-4D3E-9F00-112233445566 --es AppId 1234567 --es AppName Desktop"])
        for uuid, app in (("x; reboot", 1), ("8D2F5E6A-1B2C", "1; reboot")):
            with self.assertRaises(atvadb.AdbError):
                atvadb.open_moonlight(dev, uuid, app)

    def test_media_keys_fall_back_on_android_9(self):
        dev = self.dev()
        atvadb.media_key(dev, "fast-forward")
        self.assertEqual(self.calls()[-1][-1], "cmd media_session dispatch fast-forward")  # newer Android: that's all
        self.put("dispatch_err", "No shell command implementation.\n")
        atvadb.media_key(dev, "fast-forward")
        self.assertEqual(self.calls()[-1][-1], "input keyevent KEYCODE_MEDIA_FAST_FORWARD")

    def test_moonlight_refused_on_stderr(self):
        # Android 13's am start: the refusal on stderr, exit status 0
        self.put("am_start_err", "Starting: Intent { cmp=com.limelight/.ShortcutTrampoline }\n"
                                 "Error: Activity class {com.limelight/com.limelight.ShortcutTrampoline} does not exist.\n")
        with self.assertRaises(atvadb.AdbError) as cm:
            atvadb.open_moonlight(self.dev(), "8D2F5E6A-1B2C-4D3E-9F00-112233445566", 1234)
        self.assertIn("does not exist", str(cm.exception))


class FakeRemote:
    """androidtvremote2's AndroidTVRemote, as much as these commands use."""

    def __init__(self, ime_field=True):
        self.keys, self.texts, self.launched = [], [], []
        self.is_on, self.current_app = True, "com.netflix.ninja"
        self.volume_info = {"level": 10, "max": 100, "muted": False}
        self.device_info = {"manufacturer": "Sony", "model": "BRAVIA"}
        self._remote_message_protocol = mock.Mock(_has_ime_field_counter=ime_field)

    def send_key_command(self, code, direction="SHORT"):
        self.keys.append(code)

    def send_text(self, text):
        self.texts.append(text)

    def send_launch_app_command(self, link):
        self.launched.append(link)

    def add_is_on_updated_callback(self, cb):
        pass

    def add_current_app_updated_callback(self, cb):
        pass

    def disconnect(self):
        pass


class Commands(StubAdb):
    def run_async(self, fn, args, fake, stdin=None):
        def init(self, h=None):
            self.host, self.r, self.pressed, self.launched = TV, fake, False, None

        async def enter(self):
            return self

        out = io.StringIO()
        with mock.patch.object(androidtv.TV, "__init__", init), mock.patch.object(androidtv.TV, "__aenter__", enter), \
                mock.patch.object(androidtv.asyncio, "sleep", mock.AsyncMock()), \
                mock.patch.object(androidtv.tvcommon, "save_tv_conf", mock.Mock()), \
                contextlib.redirect_stdout(out):
            asyncio.run(fn(args))
        return out.getvalue()

    def run_sync(self, fn, args):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            fn(args)
        return out.getvalue()

    def test_nothing_runs_without_adb_set_up(self):
        self.configure(f"androidtv {TV}")
        for fn, args in ((androidtv.cmd_shot, []), (androidtv.cmd_playing, []), (androidtv.cmd_seek, ["90"]),
                         (androidtv.cmd_close, ["netflix"]), (androidtv.cmd_apps, ["--json"])):
            with self.assertRaises(SystemExit) as cm:
                self.run_sync(fn, args)
            self.assertIn("androidtv adb setup", str(cm.exception.code))
        fake = FakeRemote(ime_field=False)
        self.run_async(androidtv.cmd_type, ["hello"], fake)
        self.assertEqual(fake.texts, ["hello"])          # the remote's keyboard path, as before
        self.assertIn("Netflix", self.run_sync(androidtv.cmd_apps, []))  # the names it knows
        self.assertNotIn("playing", self.run_async(androidtv.cmd_status, [], FakeRemote()))
        self.assertEqual(self.calls(), [])

    def test_adb_0_written_by_hand_is_off(self):
        for off in ("0", "no", "off", "False"):
            self.configure(f"androidtv {TV} adb={off}")
            self.assertEqual(androidtv.adb_conf(), {}, off)
            self.assertNotIn("adb", tvcommon.tv_conf("androidtv"))
        self.configure()
        self.assertTrue(androidtv.adb_conf())

    def test_status_gives_adb_only_a_short_while(self):
        self.configure()
        self.put("dump", UPTIME + DUMP_14)
        with mock.patch.object(androidtv.atvadb, "Device", wraps=atvadb.Device) as made:
            self.run_async(androidtv.cmd_status, [], FakeRemote())
        self.assertTrue(made.call_args_list)
        for call in made.call_args_list:
            self.assertEqual(call.args[2], androidtv.STATUS_ADB_TIMEOUT)

    def test_type_keeps_the_keyboard_path_when_adb_cant_be_reached(self):
        self.configure()
        self.put("connect", "failed to connect to '192.0.2.31:5555': Connection refused")
        fake = FakeRemote(ime_field=False)
        self.run_async(androidtv.cmd_type, ["find"], fake)
        self.assertEqual(fake.texts, ["find"])   # not a dead end: the remote's keyboard path
        with self.assertRaises(SystemExit):     # asked for by name, adb must work
            self.run_async(androidtv.cmd_type, ["--adb", "find"], FakeRemote(ime_field=False))

    def test_an_address_override_doesnt_use_the_configured_tvs_adb(self):
        self.configure()
        self.assertTrue(androidtv.adb_conf())
        with mock.patch.dict(os.environ, {"ANDROIDTV_HOST": "192.0.2.77"}):
            self.assertEqual(androidtv.adb_conf(), {})
        with mock.patch.dict(os.environ, {"ANDROIDTV_HOST": TV}):
            self.assertTrue(androidtv.adb_conf())

    def test_shot(self):
        self.configure()
        shot = png(8, 8, (0, 0, 0, 255))
        self.put("screen.png", shot)
        out = self.dir / "shot.png"
        err = io.StringIO()
        with contextlib.redirect_stderr(err):
            self.assertEqual(self.run_sync(androidtv.cmd_shot, [str(out)]).strip(), str(out))
        self.assertEqual(out.read_bytes(), shot)
        self.assertIn("protected video", err.getvalue())

    def test_shot_into_a_missing_folder_says_so(self):
        self.configure()
        self.put("screen.png", png(8, 8, (200, 10, 10, 255)))
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as cm:
            self.run_sync(androidtv.cmd_shot, [str(self.dir / "nowhere" / "shot.png")])
        self.assertIn("can't save the screenshot", str(cm.exception.code))

    def test_apps_list_what_is_installed_as_beam_apps_wants(self):
        self.configure()
        self.put("components", COMPONENTS)
        rows = json.loads(self.run_sync(androidtv.cmd_apps, ["--json"]))
        self.assertIn({"id": "com.netflix.ninja", "name": "Netflix"}, rows)
        self.assertIn({"id": "org.jellyfin.androidtv", "name": "Jellyfin"}, rows)
        self.assertNotIn("com.evil;reboot", [r["id"] for r in rows])

    def test_any_installed_app_opens_by_name(self):
        self.configure()
        self.put("components", COMPONENTS + "com.example.radio/.Main\n")
        fake = FakeRemote()
        # Not a name Beam knows: found among the installed apps, opened at its launcher entry
        # over adb (the remote's Play Store route may not know a system or sideloaded app)
        self.run_async(androidtv.cmd_app, ["radio"], fake)
        self.assertEqual(fake.launched, [])
        self.assertEqual(self.calls()[-1], ["-s", "192.0.2.31:5555", "shell",
                                            "monkey -p com.example.radio -c android.intent.category.LEANBACK_LAUNCHER 1"])
        # one with no TV launcher entry says so
        self.put("monkey", "** No activities found to run, monkey aborted.")
        with self.assertRaises(SystemExit) as cm:
            self.run_async(androidtv.cmd_app, ["radio"], fake)
        self.assertIn("no TV launcher entry", str(cm.exception.code))
        # a name Beam doesn't know (Shahid is in tvapps now) and that isn't installed
        with self.assertRaises(SystemExit) as cm:
            self.run_async(androidtv.cmd_app, ["hotstar"], fake)
        self.assertIn("is installed on the TV", str(cm.exception.code))
        # A label never becomes a command: a name that matches nothing, with shell in it
        with self.assertRaises(SystemExit):
            self.run_async(androidtv.cmd_app, ["x; reboot"], fake)
        self.assertEqual(fake.launched, [])
        with self.assertRaises(atvadb.AdbError):
            atvadb.launch(self.dev(), "x; reboot")

    def test_a_package_the_remote_refuses_opens_over_adb(self):
        self.configure()
        self.put("devstate", "device")

        class Refusing(FakeRemote):
            def send_launch_app_command(self, link):
                super().send_launch_app_command(link)
                androidtv.logging.getLogger("androidtvremote2").error(
                    "Received an error from the device: %s", "remote_app_link_launch_request {}")

        lib = androidtv.logging.getLogger("androidtvremote2")
        with mock.patch.object(lib, "handlers", [androidtv.DEVICE_ERRORS]), mock.patch.object(lib, "propagate", False):
            fake = Refusing()
            self.run_async(androidtv.cmd_app, ["com.example.sideloaded"], fake)
            self.assertEqual(fake.launched, ["com.example.sideloaded"])
            self.assertIn("monkey -p com.example.sideloaded", self.calls()[-1][-1])
            # adb can't open it either: the remote's refusal is what's said
            self.put("monkey", "** No activities found to run, monkey aborted.")
            with self.assertRaises(SystemExit) as cm:
                self.run_async(androidtv.cmd_app, ["com.example.sideloaded"], Refusing())
            self.assertIn("Play Store", str(cm.exception.code))
            # without adb set up, there's nothing to fall back on
            self.configure(f"androidtv {TV}")
            n = len(self.calls())
            with self.assertRaises(SystemExit):
                self.run_async(androidtv.cmd_app, ["com.example.sideloaded"], Refusing())
            self.assertEqual(len(self.calls()), n)

    def test_find_installed(self):
        apps = [("com.hbo.hbonow", "Hbonow"), ("com.netflix.ninja", "Netflix"), ("com.netflix.kids", "Kids")]
        self.assertEqual(androidtv.find_installed("hbonow", apps), "com.hbo.hbonow")
        self.assertEqual(androidtv.find_installed("com.netflix.kids", apps), "com.netflix.kids")
        with self.assertRaises(ValueError) as cm:
            androidtv.find_installed("netflix", [("com.netflix.a", "A"), ("com.netflix.b", "B")])
        self.assertIn("could be", str(cm.exception))
        # Two apps both named "Player": neither is taken for the other
        twins = [("com.example.player", "Player"), ("org.example.player", "Player")]
        with self.assertRaises(ValueError) as cm:
            androidtv.find_installed("player", twins)
        self.assertIn("com.example.player, org.example.player", str(cm.exception))
        self.assertEqual(androidtv.find_installed("org.example.player", twins), "org.example.player")
        # An exact name wins over names that merely contain it
        self.assertEqual(androidtv.find_installed("kids", apps + [("tv.kidsplus", "Kidsplus")]), "com.netflix.kids")

    def test_status_and_playing_say_what_plays(self):
        self.configure()
        self.put("dump", UPTIME + DUMP_14)
        out = self.run_async(androidtv.cmd_status, [], FakeRemote())
        self.assertIn("title:   Bohemian Rhapsody", out)
        self.assertIn("channel: Queen", out)
        self.assertIn("state:   playing", out)
        self.assertIn("position: 1:10", out)
        p = json.loads(self.run_sync(androidtv.cmd_playing, ["--json"]))
        self.assertEqual((p["app"], p["title"], p["position"], p["duration"]), ("Spotify", "Bohemian Rhapsody", 70, 0))
        self.put("devstate", "offline")  # status never fails over adb
        self.assertIn("power:   Active", self.run_async(androidtv.cmd_status, [], FakeRemote()))

    def test_type_falls_back_to_key_presses_for_a_field_the_keyboard_misses(self):
        self.configure()
        self.put("devstate", "device")
        fake = FakeRemote(ime_field=False)
        self.run_async(androidtv.cmd_type, ["--enter", "find", "me"], fake)
        self.assertEqual(fake.texts, [])
        self.assertIn(["-s", "192.0.2.31:5555", "shell", "input text find%sme"], self.calls())
        self.assertEqual(fake.keys, ["DPAD_CENTER"])
        fake = FakeRemote(ime_field=True)
        self.run_async(androidtv.cmd_type, ["find"], fake)
        self.assertEqual(fake.texts, ["find"])
        fake = FakeRemote(ime_field=False)
        self.run_async(androidtv.cmd_type, ["مرحبا"], fake)  # adb can't type it: the keyboard path
        self.assertEqual(fake.texts, ["مرحبا"])

    def test_seek_command(self):
        self.configure()
        self.put("dump_head", "  Sessions Stack - have 1 sessions:\n    P com.example.p/P (userId=0)\n")
        self.put("position", "100")
        with mock.patch.object(androidtv.atvadb.time, "sleep"):
            self.assertEqual(self.run_sync(androidtv.cmd_seek, ["+60"]).strip(), "2:40")
        with self.assertRaises(SystemExit):
            self.run_sync(androidtv.cmd_seek, ["soon"])
        # 10-second steps, an hour away: the bounded stepping falls short, and says so
        self.put("position", "0")
        with mock.patch.object(androidtv.atvadb.time, "sleep"), self.assertRaises(SystemExit) as cm:
            self.run_sync(androidtv.cmd_seek, ["1:20:00"])
        self.assertIn("not 1:20:00", str(cm.exception.code))
        self.assertEqual(androidtv.parse_clock("1:02:03"), 3723)
        self.assertEqual(androidtv.parse_clock("-30"), "-30")

    def test_adb_setup_saves_adb_on_the_tvs_line(self):
        self.configure(f"androidtv {TV} mac=aa:bb:cc:dd:ee:ff")
        self.run_sync(androidtv.cmd_adb, ["connect"])
        tv = tvcommon.tvs()["bedroom"]
        self.assertEqual((tv["adb"], tv.get("adbport"), tv["mac"]), ("1", None, "aa:bb:cc:dd:ee:ff"))
        self.run_sync(androidtv.cmd_adb, ["off"])
        self.assertNotIn("adb", tvcommon.tvs()["bedroom"])
        self.assertEqual(tvcommon.tvs()["bedroom"]["mac"], "aa:bb:cc:dd:ee:ff")
        self.assertNotIn("adbkey", " ".join(p.name for p in (self.dir / "config").rglob("*")))  # adb keeps its own

    @mock.patch.dict(os.environ, {"BEAM_NO_DISCOVERY": "0"})  # adb is the stub: its mDNS is a file
    def test_wireless_pairing(self):
        self.configure()
        self.put("mdns", "adb-ABC\t_adb-tls-connect._tcp\t192.0.2.31:41234\n")
        with mock.patch.object(androidtv.sys.stdin, "isatty", return_value=False):
            self.run_sync(androidtv.cmd_adb, ["pair", "192.0.2.31:37099", "123456"])
        self.assertIn(["pair", "192.0.2.31:37099", "123456"], self.calls())
        self.assertIn(["connect", "192.0.2.31:41234"], self.calls())
        self.assertEqual(tvcommon.tvs()["bedroom"].get("adbport"), "41234")
        with self.assertRaises(SystemExit) as cm:
            self.run_sync(androidtv.cmd_adb, ["pair", "37099", "999999"])
        self.assertIn("didn't work", str(cm.exception.code))
        with self.assertRaises(SystemExit):
            self.run_sync(androidtv.cmd_adb, ["pair", "192.0.2.99:37099", "123456"])  # another device
        with self.assertRaises(SystemExit):
            self.run_sync(androidtv.cmd_adb, ["pair", "37099", "12; reboot"])

    @mock.patch.dict(os.environ, {"BEAM_NO_DISCOVERY": "0"})  # adb is the stub: its mDNS is a file
    def test_a_new_wireless_debugging_port_is_found_again(self):
        self.configure(f"androidtv {TV} adb=1 adbport=40000")
        self.put("connect", "failed to connect to '192.0.2.31:40000': Connection refused")
        self.put("mdns", "adb-ABC\t_adb-tls-connect._tcp\t192.0.2.31:41234\n")

        def connect_new_port(self_dev):
            if self_dev.port == 41234:
                return self_dev
            raise atvadb.Unreachable("no")
        with mock.patch.object(atvadb.Device, "connect", connect_new_port):
            self.assertEqual(androidtv.adb_device().port, 41234)
        self.assertEqual(tvcommon.tvs()["bedroom"]["adbport"], "41234")

    @mock.patch.dict(os.environ, {"BEAM_NO_DISCOVERY": "0"})  # adb is the stub: its mDNS is a file
    def test_a_stale_offline_connection_finds_the_new_port_too(self):
        self.configure(f"androidtv {TV} adb=1 adbport=40000")
        self.put("mdns", "adb-ABC\t_adb-tls-connect._tcp\t192.0.2.31:41234\n")
        made = []

        def connect(self_dev):
            made.append((self_dev.port, self_dev.timeout))
            if self_dev.port == 41234:
                return self_dev
            raise atvadb.Offline("offline")
        with mock.patch.object(atvadb.Device, "connect", connect):
            self.assertEqual(androidtv.adb_device(timeout=3).port, 41234)
        self.assertEqual(made, [(40000, 3), (41234, 3)])  # the caller's timeout, on the new port too
        self.assertIn(["disconnect", "192.0.2.31:40000"], self.calls())
        self.assertEqual(tvcommon.tvs()["bedroom"]["adbport"], "41234")

    def test_unauthorized_is_not_a_port_change(self):
        self.configure(f"androidtv {TV} adb=1 adbport=40000")
        self.put("mdns", "adb-ABC\t_adb-tls-connect._tcp\t192.0.2.31:41234\n")
        with mock.patch.object(atvadb.Device, "connect", side_effect=atvadb.Unauthorized("allow it")), \
                self.assertRaises(SystemExit) as cm:
            androidtv.adb_device()
        self.assertIn("allow it", str(cm.exception.code))
        self.assertNotIn(["mdns", "services"], self.calls())

    def test_unauthorized_says_what_to_do(self):
        self.configure()
        self.put("devstate", "unauthorized")
        with self.assertRaises(SystemExit) as cm:
            self.run_sync(androidtv.cmd_shot, [])
        self.assertIn("Allow USB debugging", str(cm.exception.code))

    def test_moonlight_with_and_without_adb(self):
        self.configure()
        self.put("devstate", "device")
        self.put("installed", "1")
        fake = FakeRemote()
        out = self.run_async(androidtv.cmd_moonlight, ["8D2F5E6A-1B2C-4D3E-9F00-112233445566", "42"], fake)
        self.assertIn("into the stream", out)
        shells = [c[3] for c in self.calls() if c[:1] == ["-s"]]
        self.assertEqual(shells[-2:], ["am force-stop com.limelight",
                                       "am start -n com.limelight/.ShortcutTrampoline --es UUID "
                                       "8D2F5E6A-1B2C-4D3E-9F00-112233445566 --es AppId 42 --es AppName Desktop"])
        self.assertEqual(fake.launched, [])
        self.configure(f"androidtv {TV}")
        out = self.run_async(androidtv.cmd_moonlight, ["8D2F5E6A-1B2C-4D3E-9F00-112233445566", "42"], fake)
        self.assertEqual(fake.launched, ["com.limelight"])
        self.assertIn("pick this computer", out)

    def test_notify_and_gridtype_say_why_not(self):
        for cmd in ("notify", "gridtype"):
            with self.assertRaises(SystemExit) as cm:
                androidtv.SYNC[cmd](["hi"])
            self.assertIn("isn't available on Android TV:", str(cm.exception.code))


class Touchpad(unittest.TestCase):
    def test_swipes_become_arrows(self):
        t = [0.0]
        pad = androidtv.DpadGestures(clock=lambda: t[0])
        self.assertEqual(pad.move(50, 5), [])
        self.assertEqual(pad.move(50, 5), ["RIGHT"])          # 100 across: one arrow, the rest kept
        self.assertEqual(pad.move(80, 0), ["RIGHT"])
        self.assertEqual(pad.move(0, -200), ["UP", "UP"])     # the stronger direction wins
        t[0] += 1                                             # a pause ends the swipe
        self.assertEqual(pad.move(-60, 0), [])
        self.assertEqual(pad.move(-40, 0), ["LEFT"])
        self.assertEqual(len(pad.move(10000, 0)), pad.MOST)   # a wild flick is capped
        self.assertEqual(pad.move(10, 0), [])                 # and doesn't run on
        self.assertEqual(pad.click(), ["ENTER"])
        self.assertEqual(pad.scroll(2), ["DOWN", "DOWN"])
        self.assertEqual(pad.scroll(-30), ["UP"] * 5)

    def test_the_pipe_drives_the_focus_and_says_so(self):
        fake = FakeRemote()
        r, w = os.pipe()
        os.write(w, b"move 60 0\nmove nan 0\nmove 60 0\nclick\nscroll 1.0\nmove inf 0\nmove x y\nkey UP\n")
        os.close(w)
        out, err = io.StringIO(), io.StringIO()

        def init(self, h=None):
            self.host, self.r, self.pressed, self.launched = TV, fake, False, None

        async def enter(self):
            return self
        with os.fdopen(r, "rb") as stdin, mock.patch.object(androidtv.sys, "stdin", stdin), \
                mock.patch.object(androidtv.TV, "__init__", init), mock.patch.object(androidtv.TV, "__aenter__", enter), \
                mock.patch.object(androidtv, "adb_conf", return_value={}), \
                contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            asyncio.run(androidtv.cmd_pipe([]))
        self.assertEqual(fake.keys, ["DPAD_RIGHT", "DPAD_CENTER", "DPAD_DOWN", "DPAD_UP"])
        self.assertEqual(json.loads(out.getvalue().splitlines()[0]), {"ready": True, "keyboard": True, "pad": "dpad"})
        self.assertIn("move", err.getvalue())  # the bad line, and the session went on

    def pipe(self, data, fake, **patches):
        r, w = os.pipe()
        os.write(w, data)
        os.close(w)
        out, err = io.StringIO(), io.StringIO()

        def init(self, h=None):
            self.host, self.r, self.pressed, self.launched = TV, fake, False, None

        async def enter(self):
            return self
        with os.fdopen(r, "rb") as stdin, mock.patch.object(androidtv.sys, "stdin", stdin), \
                mock.patch.object(androidtv.TV, "__init__", init), mock.patch.object(androidtv.TV, "__aenter__", enter), \
                contextlib.ExitStack() as stack, contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            for name, value in patches.items():
                stack.enter_context(mock.patch.object(androidtv, name, value))
            asyncio.run(androidtv.cmd_pipe([]))
        return out.getvalue(), err.getvalue()

    def test_a_long_swipe_cant_queue_up_ahead_of_a_click(self):
        fake = FakeRemote()
        self.pipe(b"move 1000 0\n" * 50 + b"click\nkey BACK\n", fake, adb_conf=mock.Mock(return_value={}))
        arrows = [k for k in fake.keys if k == "DPAD_RIGHT"]
        self.assertLessEqual(len(arrows), androidtv.DpadGestures.BACKLOG + 1)  # not 50 batches of 8
        self.assertEqual(fake.keys[-2:], ["DPAD_CENTER", "BACK"])              # in order, after them

    def test_keys_dont_wait_for_adb(self):
        # A saved adb port that no longer answers: the remote's keys go out meanwhile
        fake, seen = FakeRemote(), []

        def slow_adb(*args):
            time.sleep(1.0)
            seen.append(list(fake.keys))
            return None
        self.pipe(b"key UP\nkey DOWN\n", fake, adb_conf=mock.Mock(return_value={"adb": "1"}), adb_device=slow_adb)
        self.assertEqual(seen, [["DPAD_UP", "DPAD_DOWN"]])  # sent before adb had even answered

    def test_a_poll_from_before_a_seek_doesnt_undo_it(self):
        calls, said = [], []

        def playing_now(dev, timeout=None):
            calls.append(1)
            if len(calls) == 1:      # the poll, slow: it saw the old place
                time.sleep(0.4)
                return {"position": 10, "state": "paused"}
            return {"position": 100, "state": "paused"}   # after the seek

        async def scenario():
            watch = androidtv.PlayingWatch(None, lambda **kw: said.append(kw["playing"]))
            poll = asyncio.ensure_future(watch.run())
            await asyncio.sleep(0.1)
            watch.seek(100)
            await asyncio.sleep(0.8)
            poll.cancel()
            return watch.now
        with mock.patch.object(androidtv, "playing_now", playing_now), \
                mock.patch.object(androidtv.atvadb, "seek", lambda dev, secs: secs):
            now = asyncio.run(scenario())
        self.assertEqual(now["position"], 100)
        self.assertNotIn(10, [p["position"] for p in said if p])


class Fields(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.env = mock.patch.dict(os.environ, {"XDG_CONFIG_HOME": self.tmp.name + "/c", "XDG_STATE_HOME": self.tmp.name + "/s"})
        self.env.start()
        os.environ.pop("BEAM_TV", None)
        conf = pathlib.Path(self.tmp.name, "c", "beam")
        conf.mkdir(parents=True)
        (conf / "config").write_text(f'BEAM_TV_bedroom="androidtv {TV} sonos=arc"\nBEAM_TV_lounge="lg 192.0.2.20"\n')

    def tearDown(self):
        self.env.stop()
        self.tmp.cleanup()

    def test_set_and_remove(self):
        self.assertTrue(tvcommon.set_tv_fields("androidtv", adb="1", adbport=41234))
        self.assertEqual(tvcommon.tv_conf("androidtv")["adbport"], "41234")
        self.assertEqual(tvcommon.tvs()["bedroom"]["sonos"], "arc")
        tvcommon.set_tv_fields("androidtv", adbport=None)
        self.assertNotIn("adbport", tvcommon.tvs()["bedroom"])
        self.assertFalse(tvcommon.set_tv_fields("lg", adb="1"))  # the current TV isn't an LG
        for bad in ({"host": "x"}, {"adb": "1 sonos=x"}, {"Bad": "1"}, {"adb": "$(id)"}):
            with self.assertRaises(ValueError):
                tvcommon.set_tv_fields("androidtv", **bad)

    def test_a_removed_field_doesnt_come_back_from_the_learned_file(self):
        # The line was learned while the config was read-only; now the config takes it
        learned = pathlib.Path(self.tmp.name, "s", "beam", "learned")
        learned.parent.mkdir(parents=True)
        learned.write_text(f'BEAM_TV_bedroom="androidtv {TV} adb=1 adbport=41234"\n')
        self.assertEqual(tvcommon.tv_conf("androidtv").get("adb"), "1")
        tvcommon.set_tv_fields("androidtv", adb=None, adbport=None)
        self.assertNotIn("adb", tvcommon.tv_conf("androidtv"))
        self.assertNotIn("adbport", tvcommon.tv_conf("androidtv"))
        self.assertEqual(tvcommon.tvs()["bedroom"]["sonos"], "arc")

    def test_a_port_update_waits_for_adb_off_and_doesnt_undo_it(self):
        conf = pathlib.Path(self.tmp.name, "c", "beam", "config")
        conf.write_text(f'BEAM_TV_bedroom="androidtv {TV} adb=1"\n')
        done = []
        with tvcommon._locked():   # `adb off` in the middle of its update
            worker = threading.Thread(target=lambda: done.append(
                tvcommon.set_tv_fields("androidtv", requires=("adb",), adbport=41234)))
            worker.start()
            worker.join(0.3)
            self.assertTrue(worker.is_alive())   # it waits rather than read a line about to change
            tvcommon.set_tv_fields("androidtv", adb=None)  # the same thread: the lock lets it in
        worker.join(5)
        self.assertEqual(done, [False])          # adb is gone, so no port is saved either
        self.assertNotIn("adb", tvcommon.tv_conf("androidtv"))
        self.assertNotIn("adbport", tvcommon.tv_conf("androidtv"))

    def test_a_read_only_config_that_sets_it_says_so(self):
        conf = pathlib.Path(self.tmp.name, "c", "beam", "config")
        conf.write_text(f'BEAM_TV_bedroom="androidtv {TV} adb=1"\n')
        with mock.patch.object(tvcommon, "config_writable", return_value=False):
            with self.assertRaises(tvcommon.ReadOnlyConfig) as cm:
                tvcommon.set_tv_fields("androidtv", adb=None)
            self.assertIn("adb=1 on BEAM_TV_bedroom", str(cm.exception))
            self.assertTrue(tvcommon.set_tv_fields("androidtv", adb="1", adbport=41234))  # adds, changes nothing set
            self.assertEqual(tvcommon.tv_conf("androidtv")["adbport"], "41234")
            out, err = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err), self.assertRaises(SystemExit) as cm:
                androidtv.cmd_adb(["off"])
        self.assertIn("read-only", str(cm.exception.code))
        self.assertNotIn("no longer", out.getvalue())
        self.assertEqual(tvcommon.tv_conf("androidtv").get("adb"), "1")


class BeamStatusJson(unittest.TestCase):
    """beam status --json carries what plays when the TV's status says (androidtv with ADB)."""

    def test_playing(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = pathlib.Path(tmp)
            (root / "bin").mkdir()
            status = ("tv:      Sony BRAVIA\npower:   Active\napp:     com.spotify.tv.android\nvolume:  12\n"
                      "title:   Bohemian Rhapsody\nchannel: Queen\nstate:   playing\nposition: 1:02:03\n")
            (root / "status").write_text(status)
            (root / "bin" / "androidtv").write_text(f'#!/bin/sh\ncat "{root}/status"\n')
            (root / "bin" / "tv-screen").write_text("#!/bin/sh\necho '{}'\n")
            for f in (root / "bin").iterdir():
                f.chmod(0o755)
            (root / "config" / "beam").mkdir(parents=True)
            (root / "config" / "beam" / "config").write_text(f'BEAM_TV_bedroom="androidtv {TV} adb=1"\n')
            env = {**os.environ, "HOME": tmp, "XDG_CONFIG_HOME": str(root / "config"),
                   "XDG_STATE_HOME": str(root / "state"), "PATH": f"{root / 'bin'}{os.pathsep}{os.environ['PATH']}"}
            env.pop("BEAM_TV", None)

            def status_json():
                r = subprocess.run([str(BIN_DIR / "beam"), "status", "--json"], capture_output=True, text=True,
                                   env=env, timeout=60, check=False)
                self.assertEqual(r.returncode, 0, r.stderr)
                return json.loads(r.stdout)["tv"]
            tv = status_json()
            self.assertEqual(tv["playing"], {"app": "com.spotify.tv.android", "title": "Bohemian Rhapsody",
                                             "channel": "Queen", "state": "playing", "position": 3723,
                                             "duration": None})
            (root / "status").write_text(status.split("title:")[0])
            self.assertIsNone(status_json()["playing"])


@unittest.skipUnless(shutil.which("timeout"), "tv-screen is for Linux (it needs coreutils timeout)")
class TvScreenOnAndroidTv(unittest.TestCase):
    """tv-screen's Moonlight steps for an Android TV, run alone with a fake androidtv."""

    FNS = ["tv_controllable", "status_says_on", "ensure_tv_awake", "open_android_moonlight", "launch_tv_moonlight", "restore_tv_app"]

    def run_fns(self, body, androidtv_sh, connected=True):
        with tempfile.TemporaryDirectory() as tmp:
            root = pathlib.Path(tmp)
            (root / "bin").mkdir()
            (root / "bin" / "androidtv").write_text("#!/bin/sh\necho \"$*\" >>\"$LOG\"\n" + androidtv_sh)
            (root / "bin" / "androidtv").chmod(0o755)
            src = (BIN_DIR / "tv-screen").read_text()
            fns = "".join(re.search(rf"^{n}\(\) \{{.*?^\}}\n", src, re.M | re.S).group(0) for n in self.FNS)
            script = ("BEAM_TV_KIND=androidtv TV_TOOL=androidtv MOONLIGHT_APP=com.limelight\n"
                      f"PREV_APP_FILE={shlex.quote(str(root / 'prev'))}\n"
                      "sunshine_uuid() { echo 8D2F5E6A-1B2C-4D3E-9F00-112233445566; }\n"
                      "stream_app_id() { echo 1234; }\nwait_sunshine_ready() { :; }\nsleep() { :; }\n"
                      f"stream_connected() {{ {'true' if connected else 'false'}; }}\n" + fns + body)
            r = subprocess.run(["bash", "-c", script], capture_output=True, text=True, timeout=60, check=False,
                               env={**os.environ, "LOG": str(root / "log"),
                                    "PATH": f"{root / 'bin'}{os.pathsep}{os.environ['PATH']}"})
            log = (root / "log").read_text().splitlines() if (root / "log").exists() else []
            prev = (root / "prev").read_text().strip() if (root / "prev").exists() else ""
            return r, log, prev

    TV_SH = ('case $1 in status) printf "power:   Active\\n" ;; foreground) echo com.netflix.ninja ;;\n'
             '  moonlight) echo "opened Moonlight into the stream" ;; esac\n')

    def test_straight_into_the_stream_with_adb(self):
        r, log, prev = self.run_fns("launch_tv_moonlight\n", self.TV_SH)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("moonlight 8D2F5E6A-1B2C-4D3E-9F00-112233445566 1234", log)
        self.assertEqual(prev, "com.netflix.ninja")   # to go back to on `off`
        self.assertIn("streaming to the TV", r.stdout)

    def test_without_adb_moonlight_opens_and_you_pick(self):
        sh = self.TV_SH.replace('echo "opened Moonlight into the stream"', 'echo "opened Moonlight; pick"')
        r, log, _ = self.run_fns("launch_tv_moonlight\n", sh, connected=False)
        self.assertIn("pick this computer", r.stdout)
        self.assertIn("beam tv adb setup", r.stdout)

    def test_moonlight_missing(self):
        sh = self.TV_SH.replace('echo "opened Moonlight into the stream"', 'echo "androidtv: not installed" >&2; exit 1')
        r, _, _ = self.run_fns("launch_tv_moonlight\n", sh, connected=False)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("Google Play", r.stdout)

    def test_a_title_doesnt_read_as_standby(self):
        sh = ('case $1 in status) printf "power:   Active\\ntitle:   Standby Me\\nstate:   playing\\n" ;; esac\n')
        r, log, _ = self.run_fns("ensure_tv_awake\n", sh)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertNotIn("on", log)                    # it's on: no wake, no 35-second wait
        r, log, _ = self.run_fns("status_says_on \"$(printf 'power:   Standby\\ntitle: x')\" || echo off\n", "")
        self.assertIn("off", r.stdout)

    def test_off_puts_back_the_app(self):
        sh = self.TV_SH.replace("echo com.netflix.ninja", "echo com.limelight")
        r, log, _ = self.run_fns("echo com.netflix.ninja >\"$PREV_APP_FILE\"\nrestore_tv_app\n", sh)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(log[-2:], ["close com.limelight", "app com.netflix.ninja"])
        r, log, _ = self.run_fns("restore_tv_app\n", sh)
        self.assertEqual(log[-1], "key HOME")          # nothing saved: Home, not Moonlight's page


if __name__ == "__main__":
    unittest.main()
