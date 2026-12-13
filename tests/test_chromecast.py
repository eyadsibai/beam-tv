"""Google Cast (#16): finding Cast devices, the chromecast.py helper against a fake pychromecast,
the cast service's CastLink against a fake helper process, the player over a fake link, and
beam's chromecast TVs with fake tools. Nothing here talks to a real device."""

import contextlib
import http.client
import importlib.util
import io
import ipaddress
import json
import os
import pathlib
import queue
import re
import struct
import subprocess
import sys
import tempfile
import textwrap
import threading
import time
import types
import unittest
from importlib.machinery import SourceFileLoader
from unittest import mock

sys.dont_write_bytecode = True
_SANDBOX = tempfile.mkdtemp(prefix="beam-cc-tests-")
os.environ["XDG_CONFIG_HOME"] = os.path.join(_SANDBOX, "config")
os.environ["XDG_STATE_HOME"] = os.path.join(_SANDBOX, "state")
os.environ["XDG_RUNTIME_DIR"] = os.path.join(_SANDBOX, "run")  # never a running cast service's
os.makedirs(os.environ["XDG_RUNTIME_DIR"], mode=0o700)

ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN_DIR = ROOT / ".local" / "bin"
SHARE_DIR = ROOT / ".local" / "share" / "beam"
sys.path.insert(0, str(SHARE_DIR))

import chromecast  # noqa: E402
import discover  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
# The bash beam runs beam-core tv for an LG or Samsung TV: here, a stand-in that runs the
# lgtv or samsungtv stub on PATH
STUB_CORE = str(pathlib.Path(__file__).resolve().parent / "stubs" / "beam-core")


def load_script(name):
    spec = importlib.util.spec_from_loader(name, SourceFileLoader(name, str(BIN_DIR / name)))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


cast_mod = load_script("cast")
UUID_HEX = "0123456789abcdef0123456789abcdef"
UUID = "01234567-89ab-cdef-0123-456789abcdef"


# ---------- a fake pychromecast: just the parts chromecast.py uses ----------

class FakeMediaStatus:
    def __init__(self):
        self.player_state, self.current_time, self.duration = "UNKNOWN", 0.0, None
        self.idle_reason = self.content_id = self.media_session_id = None

    @property
    def adjusted_current_time(self):
        return self.current_time + (0.5 if self.player_state == "PLAYING" else 0)


class FakeMediaController:
    def __init__(self):
        self.status = FakeMediaStatus()
        self.calls = []
        self.answer = (True, {"type": "MEDIA_STATUS"})  # None: the device never answers
        self.fail = None  # an exception for play/pause/stop/seek
        self.playing_unseen = False

    def play_media(self, url, mime, callback_function=None, **kw):
        self.calls.append(("play_media", url, mime, kw))
        if self.answer is None:
            return
        ok, resp = self.answer
        if ok and resp.get("type") == "MEDIA_STATUS":
            self.status.player_state, self.status.content_id, self.status.media_session_id = "BUFFERING", url, 1
        callback_function(ok, resp)

    def update_status(self):
        self.calls.append(("update_status",))
        if self.playing_unseen:  # a session that was playing before we connected, now reported
            self.status.media_session_id, self.playing_unseen = 7, False

    def block_until_active(self, timeout=None):
        pass

    def _cmd(self, name, *a):
        self.calls.append((name, *a))
        if self.fail:
            raise self.fail

    def play(self, timeout=10):
        self._cmd("play")

    def pause(self, timeout=10):
        self._cmd("pause")

    def stop(self, timeout=10):
        self._cmd("stop")

    def seek(self, t, timeout=10):
        self._cmd("seek", t)


class FakeChromecast:
    def __init__(self):
        self.socket_client = types.SimpleNamespace(is_connected=True)
        self.status = types.SimpleNamespace(volume_level=0.3, volume_muted=False, app_id=None, display_name=None)
        self.cast_info = types.SimpleNamespace(friendly_name="Kitchen", model_name="Chromecast")
        self.media_controller = FakeMediaController()
        self.calls = []

    @property
    def app_id(self):
        return self.status.app_id

    def start_app(self, app_id, timeout=10):
        self.calls.append(("start_app", app_id))
        self.status.app_id, self.status.display_name = app_id, "Default Media Receiver"

    def set_volume(self, v, timeout=10):
        self.calls.append(("set_volume", v))
        self.status.volume_level = v

    def set_volume_muted(self, on, timeout=10):
        self.calls.append(("set_volume_muted", on))
        self.status.volume_muted = on

    def register_handler(self, h):
        self.calls.append(("register_handler", h))

    def unregister_handler(self, h):
        self.calls.append(("unregister_handler", h))

    def disconnect(self, timeout=None):
        self.calls.append(("disconnect",))


class HelperSessionTests(unittest.TestCase):
    """chromecast.py's Session: what goes to the device, and what comes back to cast."""

    def setUp(self):
        self.cc = FakeChromecast()
        self.mc = self.cc.media_controller
        self.s = chromecast.Session(self.cc)

    def test_load_opens_the_media_receiver_and_sends_the_video_its_type_subtitles_and_start(self):
        self.s.load("http://192.168.1.5:8765/file/tok/movie.mp4", "video/mp4", "Movie",
                    "http://192.168.1.5:8765/subs/tok/subtitles.vtt", 754)
        self.assertEqual(self.cc.calls, [("start_app", "CC1AD845")])
        name, url, mime, kw = self.mc.calls[0]
        self.assertEqual((name, url, mime), ("play_media", "http://192.168.1.5:8765/file/tok/movie.mp4", "video/mp4"))
        self.assertEqual(kw["subtitles"], "http://192.168.1.5:8765/subs/tok/subtitles.vtt")
        self.assertEqual(kw["subtitles_mime"], "text/vtt")
        self.assertEqual((kw["current_time"], kw["title"], kw["stream_type"]), (754.0, "Movie", "BUFFERED"))
        # Already open: not opened again; no subtitles, no start
        self.s.load("http://192.168.1.5:8765/stream/tok/video.mp4?t=0", "video/mp4", live=True)
        self.assertEqual(len(self.cc.calls), 1)
        kw = self.mc.calls[1][3]
        self.assertNotIn("subtitles", kw)
        self.assertNotIn("current_time", kw)
        self.assertEqual(kw["stream_type"], "LIVE")

    def test_load_refused_or_unanswered_is_an_error(self):
        self.mc.answer = (False, {"type": "LOAD_FAILED"})
        with self.assertRaisesRegex(chromecast.CastError, "LOAD_FAILED"):
            self.s.load("http://192.168.1.5:8765/file/t/a.mp4", "video/mp4")
        # pychromecast calls back with True for any reply to the request, LOAD_FAILED too
        self.mc.answer = (True, {"type": "LOAD_FAILED"})
        with self.assertRaisesRegex(chromecast.CastError, "LOAD_FAILED"):
            self.s.load("http://192.168.1.5:8765/file/t/a.mp4", "video/mp4")
        self.mc.answer = None
        with mock.patch.object(chromecast, "REQUEST_TIMEOUT", 0.2), \
                self.assertRaisesRegex(chromecast.CastError, "didn't answer"):
            self.s.load("http://192.168.1.5:8765/file/t/a.mp4", "video/mp4")
        for bad in ("file:///etc/passwd", "https://example.com/a.mp4", None):
            with self.assertRaises(chromecast.CastError):
                self.s.load(bad, "video/mp4")

    def test_status_in_dlnas_words_with_position_volume_and_whose_media_it_is(self):
        url = "http://192.168.1.5:8765/file/t/a.mp4"
        self.s.load(url, "video/mp4")
        ms = self.mc.status
        for player, want in (("BUFFERING", "TRANSITIONING"), ("PLAYING", "PLAYING"), ("PAUSED", "PAUSED_PLAYBACK"),
                             ("IDLE", "STOPPED")):
            ms.player_state = player
            self.assertEqual(self.s.status()["state"], want, player)
        ms.player_state, ms.current_time, ms.duration = "PLAYING", 61.0, 5400.0
        st = self.s.status()
        self.assertEqual((st["position"], st["duration"], st["volume"], st["muted"]), (61.5, 5400.0, 30, False))
        self.assertEqual((st["name"], st["app"]), ("Kitchen", "Default Media Receiver"))
        ms.player_state, ms.idle_reason = "IDLE", "FINISHED"
        self.assertEqual(self.s.status()["idle_reason"], "FINISHED")
        # Another sender's video in the same receiver, or another app, isn't ours to follow
        ms.player_state, ms.content_id = "PLAYING", "http://elsewhere/b.mp4"
        self.assertEqual(self.s.status()["state"], "STOPPED")
        ms.content_id, self.cc.status.app_id = url, "Netflix"
        self.assertEqual(self.s.status()["state"], "STOPPED")
        # ... and someone else's video finishing isn't ours finishing
        self.cc.status.app_id = "CC1AD845"
        ms.player_state, ms.idle_reason, ms.content_id = "IDLE", "FINISHED", "http://elsewhere/b.mp4"
        self.assertEqual((self.s.status()["state"], self.s.status()["idle_reason"]), ("STOPPED", None))
        self.cc.status.app_id = "Netflix"
        ms.content_id = url
        self.assertIsNone(self.s.status()["idle_reason"])
        self.assertTrue(self.s.status()["other_app"])
        self.cc.status.app_id = "E8C28D3C"  # the backdrop: the app closed, nothing else opened
        self.assertFalse(self.s.status()["other_app"])
        self.cc.status.app_id = "CC1AD845"
        self.assertEqual(self.s.status()["idle_reason"], "FINISHED")  # ours, idle with its id kept
        self.assertFalse(self.s.status()["other_app"])
        self.cc.socket_client.is_connected = False
        self.assertEqual(self.s.status()["state"], "?")

    def test_no_media_yet_is_starting_for_our_app_and_stopped_otherwise(self):
        self.assertEqual(self.s.status()["state"], "STOPPED")  # nothing of ours on it
        self.s.app, self.cc.status.app_id = "CC1AD845", "CC1AD845"
        self.assertEqual(self.s.status()["state"], "TRANSITIONING")

    def test_seek_pause_play_stop_volume_and_mute(self):
        self.mc.status.media_session_id = 1
        self.s.seek(90)
        self.s.pause()
        self.s.play()
        self.s.stop()
        self.assertEqual(self.mc.calls, [("seek", 90.0), ("pause",), ("play",), ("stop",)])
        self.assertEqual(self.s.volume(55), {"volume": 55, "muted": False})
        self.assertEqual(self.s.volume(250)["volume"], 100)
        self.s.mute(True)
        self.assertEqual(self.cc.calls, [("set_volume", 0.55), ("set_volume", 1.0), ("set_volume_muted", True)])

    def test_a_command_the_device_times_out_on_is_an_error(self):
        self.mc.status.media_session_id = 1
        self.mc.fail = TimeoutError("seek")
        with self.assertRaisesRegex(chromecast.CastError, "didn't seek"):
            self.s.seek(10)
        self.mc.status.media_session_id, self.mc.fail = None, None
        self.assertEqual(self.s.stop(), {})  # nothing playing, after asking: nothing to stop
        self.assertNotIn(("stop",), self.mc.calls)
        # Something was playing before we connected: asked for, then stopped
        self.mc.playing_unseen = True
        self.s.stop()
        self.assertEqual(self.mc.calls[-2:], [("update_status",), ("stop",)])

    def test_youtube_goes_to_the_youtube_app(self):
        yt = mock.Mock()
        with mock.patch.object(chromecast, "youtube_controller", return_value=yt):
            self.s.youtube("dQw4w9WgXcQ")
        yt.play_video.assert_called_once_with("dQw4w9WgXcQ")
        self.assertEqual(self.cc.calls, [("register_handler", yt)])
        self.cc.status.app_id = "233637DE"
        self.mc.status.player_state = "PLAYING"
        self.assertEqual(self.s.status()["state"], "PLAYING")
        yt.play_video.side_effect = RuntimeError("screen id")
        with mock.patch.object(chromecast, "youtube_controller", return_value=yt), \
                self.assertRaisesRegex(chromecast.CastError, "YouTube app"):
            self.s.youtube("dQw4w9WgXcQ")
        # The controller is registered once per connection, however many videos are sent
        self.assertEqual(self.cc.calls, [("register_handler", yt)])
        # ... until a video replaces the YouTube app: the next link starts it again, with a new one
        self.s.load("http://192.168.1.5:8765/file/t/a.mp4", "video/mp4")
        self.assertIn(("unregister_handler", yt), self.cc.calls)
        yt2 = mock.Mock()
        with mock.patch.object(chromecast, "youtube_controller", return_value=yt2):
            self.s.youtube("dQw4w9WgXcQ")
        self.assertEqual(self.cc.calls[-1], ("register_handler", yt2))
        yt2.play_video.assert_called_once_with("dQw4w9WgXcQ")


class HelperPipeAndCliTests(unittest.TestCase):
    def test_pipe_says_ready_then_answers_each_request_by_id(self):
        cc = FakeChromecast()
        lines = [json.dumps({"id": 1, "cmd": "status"}), "not json",
                 json.dumps({"id": 2, "cmd": "load", "url": "http://192.168.1.5:8765/file/t/a.mp4", "mime": "video/mp4",
                             "start": 30}),
                 json.dumps({"id": 3, "cmd": "explode"}), json.dumps({"id": 4, "cmd": "seek"}),
                 json.dumps({"id": 5, "cmd": "volume", "level": 40})]
        out = io.StringIO()
        rc = chromecast.pipe("192.168.1.40", stdin=io.StringIO("\n".join(lines) + "\n"), stdout=out,
                             connect_fn=lambda host: cc)
        replies = [json.loads(line) for line in out.getvalue().splitlines()]
        self.assertEqual(rc, 0)
        self.assertEqual(replies[0], {"ready": True, "name": "Kitchen", "model": "Chromecast"})
        self.assertEqual((replies[1]["id"], replies[1]["ok"], replies[1]["state"]), (1, True, "STOPPED"))
        self.assertEqual(replies[2], {"error": "bad request"})
        self.assertEqual(replies[3], {"id": 2, "ok": True})
        self.assertIn("unknown command", replies[4]["error"])
        self.assertIn("bad request", replies[5]["error"])
        self.assertEqual(replies[6], {"id": 5, "ok": True, "volume": 40, "muted": False})
        self.assertIn(("disconnect",), cc.calls)  # stdin closed: let go of the device

    def test_pipe_lives_on_when_pychromecast_raises(self):
        """A dropped connection makes pychromecast raise at once (NotConnected) rather than answer:
        the request gets an error, and the pipe keeps the session for the next one."""
        class NotConnected(Exception):
            pass
        cc = FakeChromecast()

        def refuse(*a, **kw):
            raise NotConnected("Chromecast is connecting...")
        cc.media_controller.play_media = refuse
        cc.media_controller.status = None  # and an unexpected shape where status is read
        lines = [json.dumps({"id": 1, "cmd": "load", "url": "http://192.168.1.5:8765/file/t/a.mp4"}),
                 json.dumps({"id": 2, "cmd": "status"}),
                 json.dumps({"id": 3, "cmd": "volume", "level": 20})]
        out = io.StringIO()
        rc = chromecast.pipe("192.168.1.40", stdin=io.StringIO("\n".join(lines) + "\n"), stdout=out,
                             connect_fn=lambda host: cc)
        replies = [json.loads(line) for line in out.getvalue().splitlines()]
        self.assertEqual(rc, 0)
        self.assertIn("connecting", replies[1]["error"])
        self.assertEqual(replies[1]["id"], 1)
        self.assertEqual((replies[2]["id"], "error" in replies[2]), (2, True))
        self.assertEqual(replies[3], {"id": 3, "ok": True, "volume": 20, "muted": False})

    def test_pipe_to_a_device_that_isnt_there(self):
        def gone(host):
            raise chromecast.CastError(f"can't reach the Cast device at {host}")
        out = io.StringIO()
        self.assertEqual(chromecast.pipe("192.168.1.40", stdin=io.StringIO(""), stdout=out, connect_fn=gone), 1)
        self.assertEqual(json.loads(out.getvalue()), {"ready": False, "error": "can't reach the Cast device at 192.168.1.40"})

    def test_connect_turns_pychromecasts_errors_into_one(self):
        fake = types.SimpleNamespace(get_chromecast_from_host=mock.Mock(side_effect=OSError("timed out")))
        with mock.patch.object(chromecast, "_pychromecast", fake), \
                self.assertRaisesRegex(chromecast.CastError, "can't reach the Cast device at 192.168.1.40"):
            chromecast.connect("192.168.1.40")
        # Refused: its connection gives up at once, and so does this, without waiting out the timeout
        cc = FakeChromecast()
        cc.socket_client.is_connected = False
        cc.socket_client.is_alive = lambda: False
        cc.status_event = threading.Event()
        cc.wait = mock.Mock(side_effect=TimeoutError)
        fake.get_chromecast_from_host = mock.Mock(return_value=cc)
        t = time.monotonic()
        with mock.patch.object(chromecast, "_pychromecast", fake), self.assertRaises(chromecast.CastError):
            chromecast.connect("192.168.1.40")
        self.assertLess(time.monotonic() - t, 2)
        self.assertIn(("disconnect",), cc.calls)
        self.assertEqual(fake.get_chromecast_from_host.call_args.args[0], ("192.168.1.40", 8009, None, None, None))
        # Its model and name come from the device's own description: a connection by address has neither
        info = types.SimpleNamespace(model_name="Google Nest Hub Max", friendly_name="Kitchen display")
        fake.dial = types.SimpleNamespace(get_device_info=mock.Mock(return_value=info))
        with mock.patch.object(chromecast, "_pychromecast", fake), self.assertRaises(chromecast.CastError):
            chromecast.connect("192.168.1.40")
        self.assertEqual(fake.get_chromecast_from_host.call_args.args[0],
                         ("192.168.1.40", 8009, None, "Google Nest Hub Max", "Kitchen display"))
        self.assertEqual(fake.dial.get_device_info.call_args.args[0], "192.168.1.40")
        fake.dial.get_device_info = mock.Mock(return_value=types.SimpleNamespace(
            model_name="Unknown model name", friendly_name="Kitchen"))
        self.assertEqual(chromecast.device_info(fake, "192.168.1.40"), (None, "Kitchen"))
        fake.dial.get_device_info = mock.Mock(side_effect=OSError)
        self.assertEqual(chromecast.device_info(fake, "192.168.1.40"), (None, None))
        del fake.dial
        # Answers: the first status arrives while waiting
        cc = FakeChromecast()
        cc.socket_client.is_alive = lambda: True
        cc.status_event = threading.Event()
        cc.wait = mock.Mock(side_effect=lambda timeout: cc.status_event.set())
        fake.get_chromecast_from_host = mock.Mock(return_value=cc)
        with mock.patch.object(chromecast, "_pychromecast", fake):
            self.assertIs(chromecast.connect("192.168.1.40"), cc)

    def run_main(self, *argv, cc=None):
        out, err = io.StringIO(), io.StringIO()
        cc = cc or FakeChromecast()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            rc = chromecast.main(list(argv), connect_fn=lambda host: cc)
        return rc, out.getvalue(), err.getvalue(), cc

    def test_commands_for_beam(self):
        rc, out, _, _ = self.run_main("status", "192.168.1.40")
        self.assertEqual(rc, 0)
        self.assertIn("power:   Active", out)
        self.assertIn("volume:  30", out)
        self.assertIn("tv:      Kitchen", out)
        rc, out, _, cc = self.run_main("volume", "192.168.1.40", "up")
        self.assertEqual((rc, out.strip(), cc.calls[0]), (0, "35", ("set_volume", 0.35)))
        rc, _, err, _ = self.run_main("volume", "192.168.1.40", "loud")
        self.assertEqual(rc, 2)
        self.assertIn("0 to 100", err)
        rc, _, _, cc = self.run_main("mute", "192.168.1.40", "on")
        self.assertEqual(cc.calls[0], ("set_volume_muted", True))
        rc, _, err, _ = self.run_main("youtube", "192.168.1.40", "https://example.com/nope")
        self.assertEqual(rc, 2)
        # beam tv youtube --stdin (the web remote, beam mcp): the link comes on stdin, never in argv
        link = "https://www.youtube.com/watch?v=dQw4w9WgXcQ&si=s3cret"
        with mock.patch.object(chromecast.Session, "youtube") as yt, \
                mock.patch.object(sys, "stdin", io.TextIOWrapper(io.BytesIO((link + "\n").encode()))):
            rc, _, err, _ = self.run_main("youtube", "192.168.1.40", "--stdin")
        self.assertEqual(rc, 0, err)
        yt.assert_called_once_with("dQw4w9WgXcQ")
        with mock.patch.object(sys, "stdin", io.TextIOWrapper(io.BytesIO(b"\n"))):
            rc, _, err, _ = self.run_main("youtube", "192.168.1.40", "--stdin")
        self.assertEqual(rc, 2)
        self.assertIn("nothing came on stdin", err)
        self.assertEqual(self.run_main("dance", "192.168.1.40")[0], 2)

    def test_an_unreachable_device_fails_with_a_reason(self):
        def gone(host):
            raise chromecast.CastError(f"can't reach the Cast device at {host}")
        err = io.StringIO()
        with contextlib.redirect_stderr(err), contextlib.redirect_stdout(io.StringIO()):
            rc = chromecast.main(["status", "192.168.1.40"], connect_fn=gone)
        self.assertEqual(rc, 1)  # beam wait-tv and beam status read that as "not there"
        self.assertIn("can't reach", err.getvalue())

    def test_the_dependency_is_declared_for_uv(self):
        head = (SHARE_DIR / "chromecast.py").read_text().split('"""', 1)[0]
        self.assertTrue(head.startswith("#!/usr/bin/env -S uv run -q --script"))
        self.assertIn('dependencies = ["pychromecast', head)


# ---------- discovery ----------

def dns_name(name):
    return b"".join(bytes([len(p)]) + p.encode() for p in name.split(".")) + b"\0"


def cast_answer(uid=UUID_HEX, fn="Living Room TV", md="Chromecast", ca="4101", port=8009, compress=True):
    """A Cast device's mDNS answer: PTR, then TXT, SRV and A for its instance."""
    inst = f"Chromecast-{uid}._googlecast._tcp.local"
    q = dns_name("_googlecast._tcp.local")
    head = struct.pack(">6H", 0, 0x8400, 1, 1, 0, 3)
    body = q + struct.pack(">2H", 12, 1)
    # PTR: its name points back at the question's (offset 12)
    ptr_rdata = dns_name(inst)
    body += (b"\xc0\x0c" if compress else q) + struct.pack(">HHIH", 12, 1, 120, len(ptr_rdata)) + ptr_rdata
    txt = b"".join(bytes([len(x)]) + x for x in
                   [f"id={uid}".encode(), f"md={md}".encode(), f"fn={fn}".encode(), f"ca={ca}".encode()])
    body += dns_name(inst) + struct.pack(">HHIH", 16, 0x8001, 4500, len(txt)) + txt
    srv = struct.pack(">3H", 0, 0, port) + dns_name(f"{uid}.local")
    body += dns_name(inst) + struct.pack(">HHIH", 33, 0x8001, 120, len(srv)) + srv
    body += dns_name(f"{uid}.local") + struct.pack(">HHIH", 1, 0x8001, 120, 4) + bytes([203, 0, 113, 9])
    return head + body


def cast_answer_with_group(group_first=False):
    """One mDNS answer from a Cast device and its speaker group (on another port)."""
    dev = ("Chromecast-" + UUID_HEX, "id=" + UUID_HEX, "ca=4101", "fn=Living Room TV", 8009)
    grp = ("Group-" + "f" * 32, "id=" + "f" * 32, "ca=2084", "fn=Downstairs", 42000)
    items = [grp, dev] if group_first else [dev, grp]
    q = dns_name("_googlecast._tcp.local")
    head = struct.pack(">6H", 0, 0x8400, 1, 2, 0, 4)
    body = q + struct.pack(">2H", 12, 1)
    for inst, *_ in items:
        rd = dns_name(f"{inst}._googlecast._tcp.local")
        body += b"\xc0\x0c" + struct.pack(">HHIH", 12, 1, 120, len(rd)) + rd
    for inst, uid, ca, fn, _port in items:
        txt = b"".join(bytes([len(x)]) + x for x in [uid.encode(), ca.encode(), fn.encode(), b"md=Chromecast"])
        body += dns_name(f"{inst}._googlecast._tcp.local") + struct.pack(">HHIH", 16, 0x8001, 4500, len(txt)) + txt
    for inst, *_, port in items:
        srv = struct.pack(">3H", 0, 0, port) + dns_name("host.local")
        body += dns_name(f"{inst}._googlecast._tcp.local") + struct.pack(">HHIH", 33, 0x8001, 120, len(srv)) + srv
    return head + body


class CastDiscoveryTests(unittest.TestCase):
    def test_a_device_answering_with_its_speaker_group_is_still_found(self):
        for group_first in (False, True):
            with self.subTest(group_first=group_first):
                info = discover.cast_info(cast_answer_with_group(group_first))
                self.assertEqual((info["id"], info["name"], info["video"]), (UUID, "Living Room TV", True))

    def test_a_cast_answer_names_the_device(self):
        info = discover.cast_info(cast_answer())
        self.assertEqual(info, {"id": UUID, "name": "Living Room TV", "model": "Chromecast", "video": True})
        self.assertEqual(discover.cast_info(cast_answer(compress=False))["id"], UUID)

    def test_speakers_groups_and_junk_arent_tvs(self):
        home = discover.cast_info(cast_answer(md="Google Home", ca="2052"))  # audio only
        self.assertFalse(home["video"])
        self.assertIsNone(discover.cast_info(cast_answer(port=32187)))  # a speaker group
        good = cast_answer()
        for junk in (b"", good[:20], good[:-3], b"\0" * 12, good[:2] + b"\0\0" + good[4:]):  # last: not a response
            self.assertIsNone(discover.cast_info(junk))
        loop = struct.pack(">6H", 0, 0x8400, 0, 1, 0, 0) + b"\xc0\x0c"  # a name that points at itself
        self.assertIsNone(discover.cast_info(loop))

    def test_the_answers_the_go_core_is_held_to(self):
        corpus = json.loads((ROOT / "core/internal/shared/discover/testdata/cast_answers.json").read_text())
        self.assertGreater(len(corpus), 80)
        for a in corpus:
            with self.subTest(a["what"]):
                self.assertEqual(discover.cast_info(bytes.fromhex(a["hex"])), a["cast"])

    def test_names_from_the_network_are_cleaned(self):
        info = discover.cast_info(cast_answer(fn="TV\x1b[2J\x07 Room", uid="not-an-id-at-all-0000000000000000"))
        self.assertTrue(info["name"].isprintable())
        self.assertEqual(info["id"], "")

    def test_the_question_asks_for_cast_devices_and_a_direct_answer(self):
        q = discover.mdns_query()
        self.assertEqual(q[:12], struct.pack(">6H", 0, 0, 1, 0, 0, 0))
        self.assertEqual(q[12:], dns_name("_googlecast._tcp.local") + struct.pack(">2H", 12, 0x8001))

    def test_classify(self):
        tv = {"id": UUID, "name": "TV", "model": "Chromecast", "video": True}
        speaker = {**tv, "video": False}
        self.assertEqual(discover.classify("a", {}, set(), {}, tv), "chromecast")
        self.assertEqual(discover.classify("a", {}, {6466}, {}, tv), "androidtv")  # Google TV: still an Android TV
        self.assertIsNone(discover.classify("a", {}, set(), {}, speaker))
        vizio = {"manufacturer": "VIZIO", "av_transport": True}
        self.assertEqual(discover.classify("a", {}, set(), vizio, tv), "chromecast")  # Cast over its DLNA
        lg = {"st": {"urn:lge-com:service:webos-second-screen:1"}}
        self.assertEqual(discover.classify("a", lg, {3001}, {}, tv), "lg")
        # An LG with Cast built-in that skips SSDP keeps its LG remote
        self.assertEqual(discover.classify("a", {}, {3001}, {}, tv), "lg")
        self.assertEqual(discover.classify("a", {}, {3001}, {}, None), "lg")
        self.assertEqual(discover.classify("a", {}, {3001}, vizio, tv), "chromecast")  # a DLNA description wins

    def test_sweep_keys_devices_by_who_answered(self):
        class FakeSocket:
            sent = []

            def __init__(self, *a):
                self.replies = [(cast_answer(), ("192.168.8.40", 5353)),
                                (cast_answer(md="Google Home", ca="2052"), ("192.168.8.41", 5353)),
                                (b"garbage", ("192.168.8.42", 5353))]

            def setsockopt(self, *a):
                pass

            def setblocking(self, flag):
                pass

            def settimeout(self, t):
                pass

            def sendto(self, data, dest):
                FakeSocket.sent.append(dest)

            def recvfrom(self, n):
                if self.replies:
                    return self.replies.pop(0)
                time.sleep(0.01)
                raise BlockingIOError

            def close(self):
                pass
        nets = [(ipaddress.ip_network("192.168.8.0/30"), "192.168.8.1")]
        with mock.patch.object(discover.socket, "socket", FakeSocket):
            found = discover.mdns_sweep(nets, timeout=0.2)
        self.assertEqual(FakeSocket.sent, [("224.0.0.251", 5353), ("192.168.8.2", 5353)])
        self.assertEqual(set(found), {"192.168.8.40", "192.168.8.41"})  # not the A record's 203.0.113.9
        self.assertTrue(found["192.168.8.40"]["video"])

    def test_discover_merges_cast_devices(self):
        nets = [(ipaddress.ip_network("192.168.8.0/24"), "192.168.8.194")]
        casts = {"192.168.8.40": {"id": UUID, "name": "Kitchen", "model": "Chromecast", "video": True},
                 "192.168.8.31": {"id": UUID, "name": "Bedroom TV", "model": "Chromecast", "video": True},
                 "192.168.8.50": {"id": "", "name": "Den speaker", "model": "Google Home", "video": False}}
        with mock.patch.object(discover, "local_networks", return_value=nets), \
                mock.patch.object(discover, "ssdp_sweep", return_value={}), \
                mock.patch.object(discover, "port_sweep", return_value={"192.168.8.31": {6466}}), \
                mock.patch.object(discover, "mdns_sweep", return_value=casts):
            found = {d["ip"]: d for d in discover.discover()}
        self.assertEqual(set(found), {"192.168.8.31", "192.168.8.40"})
        bedroom, kitchen = found["192.168.8.31"], found["192.168.8.40"]
        self.assertEqual((bedroom["kind"], bedroom["name"], bedroom["cast"]), ("androidtv", "Bedroom TV", UUID))
        self.assertTrue(bedroom["can_control"])
        self.assertEqual((kitchen["kind"], kitchen["name"], kitchen["manufacturer"]), ("chromecast", "Kitchen", "Google"))
        self.assertTrue(kitchen["can_cast"])
        self.assertFalse(kitchen["can_control"])

    def test_a_cast_answer_without_a_name_keeps_the_ssdp_one(self):
        nets = [(ipaddress.ip_network("192.168.8.0/24"), "192.168.8.194")]
        casts = {"192.168.8.40": {"id": UUID, "name": "", "model": "Chromecast", "video": True}}
        ssdp = {"192.168.8.40": {"location": "http://192.168.8.40:1/d.xml", "st": [], "server": ""}}
        desc = {"name": "Living room TV", "av_transport": "http://192.168.8.40:1/avt"}
        with mock.patch.object(discover, "local_networks", return_value=nets), \
                mock.patch.object(discover, "ssdp_sweep", return_value=ssdp), \
                mock.patch.object(discover, "port_sweep", return_value={}), \
                mock.patch.object(discover, "describe", return_value=desc), \
                mock.patch.object(discover, "mdns_sweep", return_value=casts):
            (tv,) = discover.discover()
        self.assertEqual((tv["kind"], tv["name"]), ("chromecast", "Living room TV"))


# ---------- the cast service ----------

class CastServicePieceTests(unittest.TestCase):
    def test_srt_becomes_webvtt(self):
        srt = b"\xef\xbb\xbf1\r\n00:00:01,000 --> 00:00:02,500\r\nHello, there\r\n"
        self.assertEqual(cast_mod.srt_to_vtt(srt), b"WEBVTT\n\n1\n00:00:01.000 --> 00:00:02.500\nHello, there\n")
        # A time with a comma in the dialogue is left as it is
        line = b"1\n00:00:01,000 --> 00:00:02,500\nAt 10:30:00,5 of them\n"
        self.assertEqual(cast_mod.srt_to_vtt(line),
                         b"WEBVTT\n\n1\n00:00:01.000 --> 00:00:02.500\nAt 10:30:00,5 of them\n")
        self.assertEqual(cast_mod.srt_to_vtt(b"WEBVTT\n\nx"), b"WEBVTT\n\nx")

    def test_subtitles_move_with_a_converted_stream_that_starts_later(self):
        srt = (b"1\n00:00:05,000 --> 00:00:08,000\nGone\n\n2\n00:09:58,000 --> 00:10:03,500\nStraddles\n\n"
               b"3\n01:00:00,250 --> 01:00:02,000\nLater\n")
        self.assertEqual(cast_mod.shift_subs(srt, 600),
                         b"2\n00:00:00,000 --> 00:00:03,500\nStraddles\n\n3\n00:50:00,250 --> 00:50:02,000\nLater\n")
        vtt = b"WEBVTT\n\n00:10:01.000 --> 00:10:02.000 line:90%\nHi\n"
        self.assertEqual(cast_mod.shift_subs(vtt, 600), b"WEBVTT\n\n00:00:01.000 --> 00:00:02.000 line:90%\nHi\n")
        self.assertEqual(cast_mod.shift_subs(cast_mod.srt_to_vtt(srt), 600)[:52],
                         b"WEBVTT\n\n2\n00:00:00.000 --> 00:00:03.500\nStraddles\n\n3")
        self.assertIs(cast_mod.shift_subs(srt, 0), srt)
        self.assertEqual(cast_mod.subs_url("http://h:1", "tok", "vtt"), "http://h:1/subs/tok/subtitles.vtt")
        self.assertEqual(cast_mod.subs_url("http://h:1", "tok", "srt", 600.7), "http://h:1/subs/tok/t600/subtitles.srt")

    def test_what_a_cast_device_plays_as_it_is(self):
        def info(fmt, v, a=None, pix="yuv420p"):
            streams = [{"codec_type": "video", "codec_name": v, "pix_fmt": pix}]
            if a:
                streams.append({"codec_type": "audio", "codec_name": a})
            return {"format": {"format_name": fmt}, "streams": streams}
        mp4, mkv = "mov,mp4,m4a,3gp,3g2,mj2", "matroska,webm"
        for fmt, path, v, a, pix, want in ((mp4, "a.mp4", "h264", "aac", "yuv420p", True),
                                           (mp4, "a.m4v", "h264", None, "yuv420p", True),
                                           (mkv, "a.webm", "vp9", "opus", "yuv420p", True),
                                           (mkv, "a.mkv", "h264", "aac", "yuv420p", False),  # remuxed, not sent
                                           (mp4, "a.mp4", "hevc", "aac", "yuv420p", False),
                                           (mp4, "a.mp4", "h264", "ac3", "yuv420p", False),
                                           (mp4, "a.mp4", "h264", "aac", "yuv420p10le", False),
                                           (mp4, "a.mp4", "h264", "aac", "yuv444p", False),  # High 4:4:4
                                           (mp4, "a.mp4", "h264", "aac", "yuv422p", False),
                                           (mp4, "a.mp4", "h264", "aac", "yuvj420p", True),
                                           (mkv, "a.mp4", "h264", "aac", "yuv420p", False),  # Matroska named .mp4
                                           (mp4, "a.webm", "vp9", "opus", "yuv420p", False)):
            with self.subTest(path=path, v=v, a=a, pix=pix):
                self.assertEqual(cast_mod.cast_direct_ok(info(fmt, v, a, pix), path)[0], want)

    def test_streams_for_a_cast_device_are_h264_in_fragmented_mp4(self):
        hevc = {"codec_name": "hevc", "pix_fmt": "yuv420p10le"}
        with mock.patch.object(cast_mod, "hw_encoder", return_value=("vaapi", "hevc_vaapi", "/dev/dri/renderD128")):
            plan = cast_mod.video_plan(hevc, h264=True)
            self.assertEqual(cast_mod.video_plan(hevc)["vargs"], ["-c:v", "copy"])  # a DLNA TV takes HEVC
        self.assertIn("h264_vaapi", plan["vargs"])
        self.assertFalse(any("p010" in a or "main10" in a for a in plan["vargs"]))
        self.assertEqual(cast_mod.video_plan({"codec_name": "h264", "pix_fmt": "yuv420p"}, h264=True)["vargs"],
                         ["-c:v", "copy"])
        with mock.patch.object(cast_mod, "hw_encoder", return_value=None):
            h444 = {"codec_name": "h264", "pix_fmt": "yuv444p"}
            self.assertIn("libx264", cast_mod.video_plan(h444, h264=True)["vargs"])  # a Cast device can't decode it
            self.assertEqual(cast_mod.video_plan(h444)["vargs"], ["-c:v", "copy"])  # a DLNA TV: as before
        self.assertEqual(cast_mod.audio_args({"codec_name": "ac3"}, keep=cast_mod.CAST_AUDIO)[:2], ["-c:a", "aac"])
        cfg = {"inputs": [("/v/a.mkv", {})], "live": False, "mime": cast_mod.CAST_STREAM_MIME, **plan,
               "aargs": ["-c:a", "copy"]}
        cmd = cast_mod.MEDIA.ffmpeg(0, cfg)
        self.assertEqual(cmd[-5:], ["-f", "mp4", "-movflags", "frag_keyframe+empty_moov+default_base_moof", "pipe:1"])

    def test_the_tv_says_how_it_is_cast_to(self):
        conf = {"BEAM_TV_kitchen": "chromecast 192.168.1.40", "BEAM_TV_bedroom": f"androidtv 192.168.1.31 cast={UUID}",
                "BEAM_TV_den": "androidtv 192.168.1.32 cast=no", "BEAM_TV_living": "lg 192.168.1.20",
                "BEAM_TV": "living"}
        with mock.patch.object(cast_mod.tvcommon, "settings", return_value=conf):
            self.assertEqual({n: cast_mod.tv_via(n) for n in ("kitchen", "bedroom", "den", "living", "")},
                             {"kitchen": "chromecast", "bedroom": "chromecast", "den": "dlna", "living": "dlna",
                              "": "dlna"})
            self.assertEqual(cast_mod.tv_via("nope"), "dlna")

    def test_cast_is_honoured_only_on_an_android_tv_with_a_warning_otherwise(self):
        conf = {"BEAM_TV_living": "lg 192.168.1.20 cast=yes", "BEAM_TV_box": "dlna 192.168.1.30 cast=no"}
        err = io.StringIO()
        with mock.patch.object(cast_mod.tvcommon, "settings", return_value=conf), \
                mock.patch.object(cast_mod, "_warned_cast", set()), contextlib.redirect_stderr(err):
            self.assertEqual([cast_mod.tv_via(n) for n in ("living", "living", "box")], ["dlna"] * 3)
        self.assertEqual(err.getvalue().count("\n"), 1)  # one line, once
        self.assertIn("ignoring cast= on living (lg)", err.getvalue())

    def test_what_resolution_a_cast_device_plays(self):
        for model, kind, want in (("Chromecast Ultra", "chromecast", 2160), ("Google TV Streamer", "chromecast", 2160),
                                  ("Chromecast with Google TV (4K)", "chromecast", 2160),
                                  ("BRAVIA 4K VH2", "androidtv", 2160), ("SHIELD Android TV", "androidtv", 2160),
                                  ("Chromecast HD", "chromecast", 1080), ("Google Nest Hub", "chromecast", 720),
                                  ("Google Nest Hub Max", "chromecast", 720), ("Google Home Hub", "chromecast", 720),
                                  ("Chromecast", "chromecast", None), ("", "chromecast", None)):
            with self.subTest(model=model):
                self.assertEqual(cast_mod.cast_max_height(model, kind), want)
        self.assertFalse(cast_mod.fits({"width": 3840, "height": 2160}, 1080))
        self.assertFalse(cast_mod.fits({"width": 2560, "height": 1080}, 1080))
        self.assertFalse(cast_mod.fits({"width": 1080, "height": 1920}, 1080))  # portrait
        self.assertTrue(cast_mod.fits({"width": 1920, "height": 1080}, 1080))
        self.assertFalse(cast_mod.fits({"width": 1920, "height": 1080}, 720))
        self.assertTrue(cast_mod.fits({"codec_name": "h264"}, 720))

    def test_a_cast_stream_fits_both_sides_into_the_frame(self):
        """A portrait video is bounded by its height too, with its shape kept and even sizes."""
        box = cast_mod.scale_into(1080)
        self.assertEqual(box, "scale=w='min(1920,iw)':h='min(1080,ih)'"
                              ":force_original_aspect_ratio=decrease:force_divisible_by=2")
        portrait = {"codec_name": "hevc", "pix_fmt": "yuv420p", "width": 1080, "height": 1920}
        for hw in (None, ("vaapi", "hevc_vaapi", "/dev/dri/renderD128"), ("nvenc", "hevc_nvenc", None),
                   ("videotoolbox", "hevc_videotoolbox", None)):
            with self.subTest(hw=hw), mock.patch.object(cast_mod, "hw_encoder", return_value=hw):
                plan = cast_mod.video_plan(portrait, h264=True)
                vf = plan["vargs"][plan["vargs"].index("-vf") + 1]
                self.assertTrue(vf.startswith(box), vf)
                if plan["fallback"]:
                    self.assertIn(box, plan["fallback"])
                small = cast_mod.video_plan(portrait, h264=True, max_h=720)
                self.assertIn("h='min(720,ih)'", " ".join(small["vargs"]))
        # A DLNA TV's stream is as before
        with mock.patch.object(cast_mod, "hw_encoder", return_value=None):
            self.assertIn("scale='min(1920,iw)':-2", cast_mod.video_plan({"codec_name": "vp9"})["vargs"])

    def test_the_client_says_when_its_tv_takes_google_cast(self):
        conf = {"BEAM_TV_kitchen": "chromecast 192.168.1.40", "BEAM_TV_living": "lg 192.168.1.20"}
        sent = []
        with mock.patch.object(cast_mod, "request", side_effect=lambda c, a, o: sent.append(o) or {}), \
                mock.patch.object(cast_mod.tvcommon, "settings", return_value=conf):
            for tv, host in (("kitchen", "192.168.1.40"), ("living", "192.168.1.20")):
                with mock.patch.dict(os.environ, {"BEAM_TV": tv, "CAST_HOST": host}), \
                        mock.patch.object(sys, "argv", ["cast", "next"]):
                    cast_mod.main()
        self.assertEqual(sent, [{"host": "192.168.1.40", "tv": "kitchen", "via": "chromecast"},
                                {"host": "192.168.1.20", "tv": "living"}])

    def test_youtube_links_are_known(self):
        self.assertEqual(cast_mod.youtube_video("https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=3"), "dQw4w9WgXcQ")
        self.assertEqual(cast_mod.youtube_video("https://youtu.be/dQw4w9WgXcQ"), "dQw4w9WgXcQ")
        self.assertIsNone(cast_mod.youtube_video("https://vimeo.com/123?v=dQw4w9WgXcQ"))
        self.assertIsNone(cast_mod.youtube_video("https://www.youtube.com/feed/trending"))

    def test_the_video_has_cors_too_for_a_cast_device_with_subtitles(self):
        with tempfile.TemporaryDirectory() as d:
            video = os.path.join(d, "a.mp4")
            pathlib.Path(video).write_bytes(b"0123456789")
            player = mock.Mock(host="127.0.0.1", host_ips=frozenset())
            srv = cast_mod.HTTPServer(("127.0.0.1", 0), cast_mod.Handler)
            threading.Thread(target=srv.serve_forever, daemon=True).start()
            try:
                with mock.patch.object(cast_mod, "PLAYER", player), \
                        mock.patch.object(cast_mod.MEDIA, "snapshot", return_value=("tok", video, None, None)):
                    conn = http.client.HTTPConnection("127.0.0.1", srv.server_address[1], timeout=5)
                    for rng, status in ((None, 200), ("bytes=2-", 206)):
                        conn.request("GET", "/file/tok/a.mp4", headers={"Range": rng} if rng else {})
                        r = conn.getresponse()
                        r.read()
                        self.assertEqual((r.status, r.getheader("Access-Control-Allow-Origin")), (status, "*"))
                    conn.close()
            finally:
                srv.shutdown()
                srv.server_close()

    def test_subtitles_go_to_a_cast_device_as_webvtt_anyone_may_read(self):
        with tempfile.TemporaryDirectory() as d:
            srt = os.path.join(d, "s.srt")
            pathlib.Path(srt).write_bytes(b"1\n00:00:01,000 --> 00:00:02,000\nHi\n")
            player = mock.Mock(host="127.0.0.1", host_ips=frozenset())
            srv = cast_mod.HTTPServer(("127.0.0.1", 0), cast_mod.Handler)
            threading.Thread(target=srv.serve_forever, daemon=True).start()
            try:
                with mock.patch.object(cast_mod, "PLAYER", player), \
                        mock.patch.object(cast_mod.MEDIA, "snapshot", return_value=("tok", None, None, srt)):
                    conn = http.client.HTTPConnection("127.0.0.1", srv.server_address[1], timeout=5)
                    conn.request("GET", "/subs/tok/subtitles.vtt")
                    r = conn.getresponse()
                    body = r.read()
                    self.assertEqual((r.status, r.getheader("Content-Type")), (200, "text/vtt"))
                    self.assertEqual(r.getheader("Access-Control-Allow-Origin"), "*")
                    self.assertTrue(body.startswith(b"WEBVTT\n\n1\n00:00:01.000"))
                    conn.request("GET", "/subs/tok/subtitles.srt")  # a DLNA TV's, as before
                    r = conn.getresponse()
                    self.assertEqual((r.getheader("Content-Type"), r.read()[:1]), ("text/srt", b"1"))
                    conn.request("GET", "/subs/tok/t1/subtitles.vtt")  # a stream that starts a second in
                    r = conn.getresponse()
                    self.assertTrue(r.read().startswith(b"WEBVTT\n\n1\n00:00:00.000 --> 00:00:01.000"))
                    conn.request("GET", "/subs/other/subtitles.vtt")
                    r = conn.getresponse()
                    r.read()
                    self.assertEqual(r.status, 404)
                    conn.close()
            finally:
                srv.shutdown()
                srv.server_close()


FAKE_HELPER = textwrap.dedent('''
    import json, sys, time
    mode = sys.argv[1]
    if mode == "absent":
        print(json.dumps({"ready": False, "error": "can't reach the Cast device at 192.0.2.40"}), flush=True)
        sys.exit(1)
    print(json.dumps({"ready": True, "name": "Kitchen"}), flush=True)
    if mode == "stubborn":  # silent, and stays when its stdin closes
        sys.stdin.read()
        time.sleep(60)
    for line in sys.stdin:
        req = json.loads(line)
        if mode == "dies":
            sys.exit(3)
        if mode == "silent":
            continue
        if req["cmd"] == "status":
            if mode == "late":  # an answer to a request it's no longer waiting for comes first
                print(json.dumps({"id": req["id"] - 1, "ok": True, "state": "OLD"}), flush=True)
            print(json.dumps({"id": req["id"], "ok": True, "state": "PLAYING", "position": 12.5}), flush=True)
        elif req["cmd"] == "load":
            print(json.dumps({"id": req["id"], "error": "the Cast device refused the video (LOAD_FAILED)"}), flush=True)
        else:
            print(json.dumps({"id": req["id"], "ok": True, "echo": req}), flush=True)
''')


class CastLinkTests(unittest.TestCase):
    """The cast service's side of the helper: a fake helper process speaks the same JSON lines."""

    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        cls.helper = os.path.join(cls.tmp.name, "helper.py")
        pathlib.Path(cls.helper).write_text(FAKE_HELPER)

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def link(self, mode, **kw):
        link = cast_mod.CastLink("192.0.2.40", cmd=[sys.executable, "-I", self.helper, mode], **kw)
        self.addCleanup(link.close)
        return link

    def test_requests_get_their_replies(self):
        link = self.link("ok")
        self.assertEqual(link.name, "Kitchen")
        self.assertEqual(link.call("status")["position"], 12.5)
        self.assertEqual(link.call("seek", t=90)["echo"], {"id": 2, "cmd": "seek", "t": 90})
        with self.assertRaisesRegex(cast_mod.CastError, "LOAD_FAILED"):
            link.call("load", url="http://x/")
        with mock.patch.object(cast_mod, "log"):
            self.assertIsNone(link.soft("load", url="http://x/"))

    def test_a_device_that_isnt_there(self):
        with self.assertRaisesRegex(cast_mod.CastError, "can't reach the Cast device at 192.0.2.40"):
            self.link("absent")

    def test_a_late_reply_is_skipped(self):
        link = self.link("late")
        self.assertEqual(link.call("status")["state"], "PLAYING")
        self.assertEqual(link.call("status")["state"], "PLAYING")

    def test_a_helper_that_dies_is_lost(self):
        link = self.link("dies")
        with self.assertRaisesRegex(cast_mod.CastError, "lost the Cast device"):
            link.call("status", timeout=5)
        link.proc.wait(5)
        self.assertFalse(link.alive())
        with self.assertRaisesRegex(cast_mod.CastError, "lost"):
            link.call("status")

    def test_a_silent_helper_times_out_and_is_let_go(self):
        link = self.link("silent")
        with self.assertRaisesRegex(cast_mod.CastError, "didn't answer status in 0.3s"):
            link.call("status", timeout=0.3)
        self.assertFalse(link.alive())

    def test_a_helper_that_has_to_be_killed_isnt_used_again(self):
        link = self.link("stubborn")
        with self.assertRaisesRegex(cast_mod.CastError, "didn't answer"):
            link.call("status", timeout=0.3)
        self.assertFalse(link.alive())
        self.assertIsNotNone(link.proc.returncode)  # killed and reaped

    def test_no_uv_says_so(self):
        with self.assertRaisesRegex(cast_mod.CastError, "uv"):
            cast_mod.CastLink("192.0.2.40", cmd=["/nonexistent/uv"])

    def test_a_beam_core_that_doesnt_run_is_named(self):
        core = pathlib.Path(self.tmp.name, "beam-core")
        core.write_text("#!/nonexistent/interpreter\n")   # as one for another machine: exec fails
        core.chmod(0o755)
        with mock.patch.object(cast_mod, "CORE", str(core)), mock.patch.dict(os.environ), \
             self.assertRaises(cast_mod.CastError) as e:
            os.environ.pop("BEAM_NO_CORE", None)
            cast_mod.CastLink("192.0.2.40")
        self.assertIn("beam-core doesn't run here; rebuild it", str(e.exception))
        self.assertNotIn("uv", str(e.exception).replace(str(core), ""))

    def test_it_waits_longer_than_the_go_helper_may_take(self):
        # or cast would end the helper mid-request, and its own error would never be said
        core = ROOT / "core" / "internal"
        def seconds(path, pattern):
            return int(re.search(pattern + r" += (\d+) \* time\.Second", (core / path).read_text()).group(1))
        request = seconds("shared/castv2/conn.go", r"\n\tRequestTimeout")
        session = seconds("drivers/chromecast/driver.go", r"\nvar mediaWait")
        loads = [int(n) for n in re.findall(r'\.call\("load", timeout=(\d+)', (BIN_DIR / "cast").read_text())]
        self.assertEqual(len(loads), 2)
        self.assertLess(2 * request, min(loads))   # the launch, all of it, then the load
        self.assertLess(session + request, cast_mod.CAST_CONTROL_TIMEOUT)

    def test_a_beam_core_without_the_helper_says_to_rebuild_it(self):
        core = pathlib.Path(self.tmp.name, "beam-core")
        for code, want in ((127, f"{core} is too old to cast to a Google Cast device; rebuild it"),   # no such tool
                           (1, "the Cast device at 192.0.2.40 didn't answer")):
            core.write_text(f"#!/bin/sh\nexit {code}\n")
            core.chmod(0o755)
            with self.subTest(code=code), mock.patch.object(cast_mod, "CORE", str(core)), \
                 mock.patch.dict(os.environ), self.assertRaises(cast_mod.CastError) as e:
                os.environ.pop("BEAM_NO_CORE", None)
                cast_mod.CastLink("192.0.2.40")
            self.assertTrue(str(e.exception).startswith(want), str(e.exception))


class CastTimeoutTests(unittest.TestCase):
    def test_cast_waits_longer_than_the_helper_does(self):
        """A play/pause/stop/seek the helper is still waiting on mustn't end the link: cast's wait
        covers the helper's ask for the media session (3s) and its own wait for the device."""
        self.assertGreater(cast_mod.CAST_CONTROL_TIMEOUT, chromecast.REQUEST_TIMEOUT + 3)
        link = FakeLink()
        timeouts = []
        link.soft = lambda cmd, timeout=30, **a: timeouts.append((cmd, timeout)) or {"ok": True}
        p = cast_mod.Player.__new__(cast_mod.Player)
        p.ctrl = link
        with mock.patch.object(cast_mod, "CastLink", FakeLink):
            p.tv_stop()
            p.tv_pause()
            p.tv_seek(10)
        self.assertEqual(timeouts, [(c, cast_mod.CAST_CONTROL_TIMEOUT) for c in ("stop", "pause", "seek")])


class ControlTests(unittest.TestCase):
    def test_a_command_that_outlasts_the_wait_can_still_finish(self):
        """The player finishing a command after the client gave up on it mustn't break its loop."""
        class Quick(threading.Event):
            def wait(self, timeout=None):
                return False
        player = mock.Mock(actions=queue.Queue())
        player.snapshot.return_value = {"state": "playing"}
        handler = object.__new__(cast_mod.Control)
        handler.rfile, handler.wfile = io.BytesIO(b'{"cmd": "pause"}\n'), io.BytesIO()
        with mock.patch.object(cast_mod, "PLAYER", player), mock.patch.object(cast_mod.threading, "Event", Quick):
            handler.handle()
        cmd, _, (_, reply) = player.actions.get_nowait()
        self.assertEqual(cmd, "pause")
        reply["ok"] = True
        reply["done"].set()  # later, by the player: still there
        self.assertEqual(json.loads(handler.wfile.getvalue()), {"state": {"state": "playing"}})


class FakeLink:
    """A CastLink without a process: records requests, answers from a script."""

    def __init__(self, host="192.168.1.40"):
        self.host, self.calls, self.status = host, [], {"state": "PLAYING", "position": 0, "duration": 0}
        self.model = "Chromecast"  # as the first ones and the Chromecast with Google TV say: unknown
        self.fail = set()   # commands that fail
        self.closed = False

    def alive(self):
        return not self.closed

    def call(self, cmd, timeout=30, **args):
        self.calls.append((cmd, args))
        if cmd in self.fail:
            raise cast_mod.CastError(f"the Cast device refused {cmd}")
        if cmd == "status":
            return {"ok": True, **self.status}
        return {"ok": True}

    def soft(self, cmd, timeout=30, **args):
        try:
            return self.call(cmd, timeout, **args)
        except cast_mod.CastError:
            return None

    def close(self):
        self.closed = True

    def sent(self, cmd):
        return [a for c, a in self.calls if c == cmd]


class CastPlayerTests(unittest.TestCase):
    """The queue's player on a Google Cast device, over a fake link."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        patches = [mock.patch.object(cast_mod, "QUEUE_FILE", os.path.join(self.tmp.name, "queue.json")),
                   mock.patch.object(cast_mod, "POSITIONS", os.path.join(self.tmp.name, "positions.json")),
                   mock.patch.object(cast_mod, "RUNTIME", self.tmp.name),
                   mock.patch.object(cast_mod, "CastLink", FakeLink),
                   mock.patch.object(cast_mod.MEDIA, "kill_streams"),
                   mock.patch.object(cast_mod, "tv_line", return_value={"name": "kitchen", "kind": "chromecast"}),
                   mock.patch.object(cast_mod, "log")]
        for p in patches:
            p.start()
            self.addCleanup(p.stop)
        self.link = FakeLink()
        p = self.player = cast_mod.Player()
        p.host, p.via, p.ctrl, p.my_ip, p.tv = "192.168.1.40", "chromecast", self.link, "192.168.1.5", "kitchen"
        p.items = [{"src": "/v/a.mp4", "kind": "file", "title": "a.mp4"},
                   {"src": "/v/b.mkv", "kind": "file", "title": "b.mkv"}]
        p.index = 0

    def next_prepared(self):
        """The next result of a preparation (skipping its progress notes)."""
        while True:
            msg = self.player.actions.get(timeout=1)
            if msg[0] != "_call":
                return msg

    def prepared(self, **prep):
        prep = {"mode": "direct", "duration": 100, "subs": None, "resume": 0, **prep}
        self.player.prepared(self.player.gen, prep)

    def test_a_file_plays_as_it_is_with_subtitles_and_resumes_where_it_was(self):
        self.prepared(subs="/tmp/s.srt", resume=42)
        (load,) = self.link.sent("load")
        self.assertRegex(load["url"], r"^http://192\.168\.1\.5:8765/file/[\w-]+/a\.mp4$")
        self.assertEqual((load["mime"], load["start"], load["title"], load["live"]), ("video/mp4", 42, "a.mp4", False))
        self.assertRegex(load["subs"], r"^http://192\.168\.1\.5:8765/subs/[\w-]+/subtitles\.vtt$")
        self.assertEqual((self.player.state, self.player.pending_seek), ("starting", 0))  # resumed by the load itself

    def test_a_converted_stream_starts_from_its_offset(self):
        stream = {"inputs": [("/v/b.mkv", {})], "live": False, "mime": cast_mod.CAST_STREAM_MIME,
                  "vargs": ["-c:v", "copy"], "aargs": ["-c:a", "copy"], "pre": [], "fallback": None}
        self.player.index = 1
        self.prepared(mode="stream", stream=stream, resume=300)
        (load,) = self.link.sent("load")
        self.assertRegex(load["url"], r"/stream/[\w-]+/video\.mp4\?t=300&n=\d+$")
        self.assertEqual((load["mime"], load["start"], load["subs"]), ("video/mp4", 0, None))

    def test_a_converted_streams_subtitles_start_where_it_does(self):
        stream = {"inputs": [("/v/b.mkv", {})], "live": False, "mime": cast_mod.CAST_STREAM_MIME,
                  "vargs": [], "aargs": [], "pre": [], "fallback": None}
        self.player.index = 1
        self.prepared(mode="stream", stream=stream, subs="/tmp/s.srt", resume=300, duration=600)
        self.assertRegex(self.link.sent("load")[-1]["subs"], r"/subs/[\w-]+/t300/subtitles\.vtt$")
        self.player.set_state("playing")
        self.player.do("seek", ["450"], {})
        self.assertRegex(self.link.sent("load")[-1]["subs"], r"/subs/[\w-]+/t450/subtitles\.vtt$")

    def test_a_refused_video_is_an_error(self):
        self.link.fail.add("load")
        self.prepared()
        self.assertEqual(self.player.state, "error")
        self.assertIn("refused", self.player.message)

    def test_following_it_gives_the_position_for_the_bars(self):
        self.prepared()
        self.link.status = {"state": "PLAYING", "position": 12.0, "duration": 98.0}
        self.player.grace_until = 0
        self.player.poll()  # starting -> playing
        self.player.poll()
        snap = self.player.snapshot()
        self.assertEqual((snap["state"], snap["position"], snap["duration"], snap["via"]), ("playing", 12, 98, "chromecast"))
        self.link.status = {"state": "PAUSED_PLAYBACK", "position": 13.0, "duration": 98.0}
        self.player.poll()
        self.assertEqual(self.player.state, "paused")

    def test_pause_resume_seek_and_stop_go_to_the_device(self):
        self.prepared()
        self.player.set_state("playing")
        self.player.do("pause", [], {})
        self.player.do("resume", [], {})
        end = time.monotonic() + 5  # play is sent from a thread: wait for it before seeking
        while not self.link.sent("play") and time.monotonic() < end:
            time.sleep(0.01)
        self.player.do("seek", ["+30"], {})
        self.player.do("stop", [], {})
        self.assertEqual([c for c, _ in self.link.calls if c != "load"], ["pause", "play", "seek", "stop"])
        self.assertEqual(self.link.sent("seek"), [{"t": 30}])

    def test_seeking_a_converted_stream_loads_it_again_from_there(self):
        stream = {"inputs": [("/v/b.mkv", {})], "live": False, "mime": cast_mod.CAST_STREAM_MIME,
                  "vargs": [], "aargs": [], "pre": [], "fallback": None}
        self.prepared(mode="stream", stream=stream, duration=600)
        self.player.set_state("playing")
        self.player.do("seek", ["200"], {})
        self.assertRegex(self.link.sent("load")[-1]["url"], r"\?t=200&")
        self.assertEqual(self.link.sent("seek"), [])

    def test_finished_plays_the_next_and_an_error_says_so(self):
        self.prepared()
        self.player.set_state("playing")
        self.player.seen_playing = True
        self.link.status = {"state": "STOPPED", "position": 0, "duration": 100, "idle_reason": "FINISHED"}
        with mock.patch.object(cast_mod.Player, "start", autospec=True) as start:
            for _ in range(3):
                self.player.grace_until = 0
                self.player.poll()
        start.assert_called_once_with(self.player, 1)
        self.prepared()
        self.link.status = {"state": "STOPPED", "position": 0, "duration": 0, "idle_reason": "ERROR"}
        self.player.poll()
        self.assertEqual((self.player.state, self.player.message), ("error", "The Cast device couldn't play the video"))

    def test_a_short_video_over_before_it_was_seen_playing_is_finished(self):
        self.prepared()
        self.assertEqual(self.player.state, "starting")
        self.link.status = {"state": "STOPPED", "position": 0, "duration": 3, "idle_reason": "FINISHED"}
        with mock.patch.object(cast_mod.Player, "start", autospec=True) as start:
            self.player.poll()  # not in the moments after the load: it may be the last video's
            start.assert_not_called()
            self.player.grace_until = 0
            self.player.poll()
        start.assert_called_once_with(self.player, 1)

    def stop_with(self, reason, mode="stream", position=200, stream_done=True, **status):
        """Playing, then the device goes idle for `reason`: whether the next item started."""
        stream = {"inputs": [("/v/a.mp4", {})], "live": False, "mime": cast_mod.CAST_STREAM_MIME,
                  "vargs": [], "aargs": [], "pre": [], "fallback": None}
        self.prepared(mode=mode, stream=stream if mode == "stream" else None, duration=600)
        self.player.set_state("playing")
        self.player.seen_playing = True
        self.player.position = position
        self.link.status = {"state": "STOPPED", "position": 0, "duration": 600, "idle_reason": reason, **status}
        with mock.patch.object(cast_mod.Player, "start", autospec=True) as start, \
                mock.patch.object(cast_mod.MEDIA, "stream_done", stream_done), \
                mock.patch.object(cast_mod, "remember_position") as remember, \
                mock.patch.object(cast_mod, "forget_position") as forget:
            for _ in range(3):
                self.player.grace_until = 0
                self.player.poll()
        return start.called, remember.called, forget.called

    def test_another_sender_or_a_stop_isnt_the_end(self):
        # The converted stream ran out (the receiver buffered it), but the reason says it was replaced
        for reason in ("INTERRUPTED", "CANCELLED", None):
            with self.subTest(reason=reason):
                self.assertEqual(self.stop_with(reason), (False, True, False))
                self.assertEqual((self.player.state, self.player.message), ("stopped", "Stopped on the TV"))

    def test_an_error_after_playing_keeps_the_position(self):
        self.assertEqual(self.stop_with("ERROR"), (False, True, False))
        self.assertEqual((self.player.state, self.player.message),
                         ("error", "The Cast device stopped playing the video"))

    def test_finished_is_the_end_and_youtube_falls_back_on_the_position(self):
        self.assertEqual(self.stop_with("FINISHED", position=10, stream_done=False), (True, False, True))
        self.assertEqual(self.stop_with(None, mode="app", position=590), (True, False, True))
        self.assertEqual(self.stop_with(None, mode="app", position=200)[0], False)
        # Another app opened near the end of a YouTube video: not its end
        self.assertFalse(self.stop_with(None, mode="app", position=590, other_app=True)[0])
        self.assertEqual((self.player.state, self.player.message), ("stopped", "Stopped on the TV"))

    def test_a_device_that_stops_answering_is_lost(self):
        self.prepared()
        self.player.set_state("playing")
        self.link.fail.add("status")
        for _ in range(31):
            self.player.poll()
        self.assertEqual((self.player.state, self.player.message), ("stopped", "Lost the TV"))

    def test_a_youtube_link_goes_to_the_youtube_app_and_falls_back_to_streaming(self):
        item = {"src": "https://www.youtube.com/watch?v=dQw4w9WgXcQ", "kind": "url", "title": "link"}
        self.player.items = [item]
        with mock.patch.object(cast_mod.Player, "ensure_tv"), \
                mock.patch.object(cast_mod, "youtube_title", return_value="Never Gonna"):
            self.player.prepare(self.player.gen, dict(item), False)
        kind, gen, prep = self.next_prepared()
        self.assertEqual((kind, prep["mode"], prep["video"], prep["title"]), ("_prepared", "app", "dQw4w9WgXcQ", "Never Gonna"))
        self.player.prepared(gen, prep)
        self.assertEqual(self.link.sent("youtube"), [{"video": "dQw4w9WgXcQ"}])
        self.assertEqual((self.player.state, self.player.items[0]["title"]), ("starting", "Never Gonna"))
        # The app refuses: the link is streamed as any other
        self.link.fail.add("youtube")
        started = []
        with mock.patch.object(cast_mod.Player, "prepare", autospec=True,
                               side_effect=lambda p, g, it, fs: started.append(it)):
            self.player.prepared(gen, prep)
            time.sleep(0.1)
        self.assertEqual(self.player.state, "preparing")
        self.assertTrue(started and started[0]["no_app"])
        with mock.patch.object(cast_mod.Player, "ensure_tv"), \
                mock.patch.object(cast_mod, "resolve_link", return_value={
                    "title": "t", "duration": 10, "live": False, "inputs": [("https://v", {})],
                    "v": {"codec_name": "vp9"}, "a": {"codec_name": "opus"}}), \
                mock.patch.object(cast_mod, "hw_encoder", return_value=None):
            self.player.prepare(self.player.gen, started[0], False)
        prep = self.next_prepared()[2]
        self.assertEqual((prep["mode"], prep["stream"]["mime"]), ("stream", "video/mp4"))
        self.assertIn("libx264", prep["stream"]["vargs"])
        self.assertEqual(prep["stream"]["aargs"][:2], ["-c:a", "aac"])

    def test_connecting_wakes_the_tv_once_and_a_replaced_command_keeps_nothing(self):
        p = self.player
        p.ctrl = None
        made, woke = [], []

        class Asleep(FakeLink):  # doesn't answer until woken
            def __init__(self, host):
                made.append(host)
                if len(made) == 1:
                    raise cast_mod.CastError("can't reach the Cast device")
                super().__init__(host)
        with mock.patch.object(cast_mod, "CastLink", Asleep), \
                mock.patch.object(cast_mod, "tv_line", return_value={"kind": "androidtv", "cast": "yes"}), \
                mock.patch.object(cast_mod, "run", side_effect=lambda cmd, **kw: woke.append(cmd[1:])), \
                mock.patch.object(cast_mod.tvcommon, "local_ip_for", return_value="192.168.1.5"):
            p.ensure_tv(p.gen)
        self.assertEqual((made, woke), (["192.168.1.40", "192.168.1.40"], [["tv", "on"], ["wait-tv", "45"]]))
        self.assertIsInstance(p.ctrl, Asleep)
        # A newer command took over while connecting: the new connection is closed, not kept
        old, gen = p.ctrl, p.gen
        old.closed = True  # gone: connect again
        newer = []

        class Late(FakeLink):  # answers once a newer command has taken over
            def __init__(self, host):
                super().__init__(host)
                p.gen += 1
                newer.append(self)
        with mock.patch.object(cast_mod, "CastLink", Late), \
                mock.patch.object(cast_mod.tvcommon, "local_ip_for", return_value="192.168.1.5"), \
                self.assertRaises(cast_mod.Superseded):
            p.ensure_tv(gen)
        self.assertTrue(newer[0].closed)
        self.assertIs(p.ctrl, old)

    def prepare_4k(self, item=None, size=(3840, 2160), rate="24000/1001"):
        """Prepare a 4K (or `size`) H.264 MP4 for the device; the preparation's result."""
        item = item or {"src": "/v/a.mp4", "kind": "file", "title": "a.mp4"}
        info = {"format": {"format_name": "mov,mp4,m4a,3gp,3g2,mj2", "duration": "100"},
                "streams": [{"codec_type": "video", "codec_name": "h264", "pix_fmt": "yuv420p",
                             "width": size[0], "height": size[1], "r_frame_rate": rate},
                            {"codec_type": "audio", "codec_name": "aac"}]}
        with mock.patch.object(cast_mod.Player, "ensure_tv"), mock.patch.object(cast_mod, "probe", return_value=info), \
                mock.patch.object(cast_mod.os.path, "isfile", return_value=True), \
                mock.patch.object(cast_mod, "find_subs", return_value=None), \
                mock.patch.object(cast_mod, "hw_encoder", return_value=None):
            self.player.prepare(self.player.gen, item, False)
        return self.next_prepared()[2]

    def test_4k_goes_as_it_is_to_a_4k_device_and_converted_to_1080p_for_others(self):
        self.link.model = "Chromecast Ultra"
        prep = self.prepare_4k()
        self.assertEqual((prep["mode"], prep["uhd"]), ("direct", True))
        self.link.model = "Chromecast HD"
        prep = self.prepare_4k()
        self.assertEqual((prep["mode"], prep["uhd"]), ("stream", False))
        self.assertIn("libx264", prep["stream"]["vargs"])
        self.assertIn(cast_mod.scale_into(1080), prep["stream"]["vargs"])
        # A Nest Hub plays up to 720p: a 1080p file is converted, into 1280x720
        self.link.model = "Google Nest Hub"
        prep = self.prepare_4k(size=(1920, 1080))
        self.assertEqual((prep["mode"], prep["uhd"]), ("stream", False))
        self.assertIn(cast_mod.scale_into(720), prep["stream"]["vargs"])
        prep = self.prepare_4k(size=(1280, 720))
        self.assertEqual(prep["mode"], "direct")

    def test_a_nest_hub_max_gets_no_more_than_30_frames_a_second(self):
        self.link.model = "Google Nest Hub Max"
        prep = self.prepare_4k(size=(1280, 720), rate="60000/1001")
        self.assertEqual(prep["mode"], "stream")  # a 720p60 file isn't sent as it is
        self.assertIn(cast_mod.scale_into(720) + ",fps=30", prep["stream"]["vargs"])
        for rate in ("30000/1001", "30/1", "24000/1001"):  # 29.97 and slower go as they are
            with self.subTest(rate=rate):
                self.assertEqual(self.prepare_4k(size=(1280, 720), rate=rate)["mode"], "direct")
        # Converted for another reason (too big), it's slowed down only when it needs to be
        prep = self.prepare_4k(size=(1920, 1080), rate="25/1")
        self.assertNotIn("fps=", " ".join(prep["stream"]["vargs"]))
        # A plain Nest Hub plays 60
        self.link.model = "Google Nest Hub"
        self.assertEqual(self.prepare_4k(size=(1280, 720), rate="60/1")["mode"], "direct")
        self.assertEqual((cast_mod.frame_rate({"r_frame_rate": "60000/1001"}) > 59.9,
                          cast_mod.frame_rate({"fps": 50}), cast_mod.frame_rate({"r_frame_rate": "0/0"}),
                          cast_mod.frame_rate({})), (True, 50.0, 0.0, 0.0))
        # A variable-rate WebM's r_frame_rate is its time base; the average is the real rate
        self.assertEqual(cast_mod.frame_rate({"avg_frame_rate": "30/1", "r_frame_rate": "1000/1"}), 30.0)
        self.assertEqual(cast_mod.frame_rate({"avg_frame_rate": "0/0", "r_frame_rate": "25/1"}), 25.0)
        # The limit is exact: NTSC 29.97 and 30 fit a 30-fps screen, 30.5 does not
        self.assertEqual([cast_mod.too_fast({"r_frame_rate": r}, 30) for r in ("30000/1001", "30/1", "61/2")],
                         [False, False, True])
        self.assertFalse(cast_mod.too_fast({"r_frame_rate": "60/1"}, 0))

    def test_an_unknown_device_that_cant_play_4k_gets_it_again_in_1080p(self):
        item = self.player.items[0]
        prep = self.prepare_4k(item)
        self.assertEqual((prep["mode"], prep["uhd"]), ("direct", True))  # "Chromecast": unknown, so tried as it is
        started = []
        with mock.patch.object(cast_mod.Player, "prepare", autospec=True,
                               side_effect=lambda p, g, it, fs: started.append(it)):
            # It takes the video, then fails to play it
            self.player.prepared(self.player.gen, prep)
            self.link.status = {"state": "STOPPED", "idle_reason": "ERROR"}
            self.player.poll()
            time.sleep(0.1)
        self.assertEqual(self.player.state, "preparing")
        self.assertIn("1080p", self.player.message)
        self.assertTrue(started and started[0]["hd"] and item["hd"])  # and so from now on
        prep = self.prepare_4k(started[0])
        self.assertEqual((prep["mode"], prep["uhd"]), ("stream", False))
        self.assertIn("libx264", prep["stream"]["vargs"])
        # Only once: the 1080p stream failing too is an error
        self.player.prepared(self.player.gen, prep)
        self.player.poll()
        self.assertEqual(self.player.state, "error")
        # A load the device refuses outright is retried the same way
        del item["hd"]
        prep = self.prepare_4k(item)
        self.link.fail.add("load")
        with mock.patch.object(cast_mod.Player, "prepare", autospec=True,
                               side_effect=lambda p, g, it, fs: started.append(it)):
            self.player.prepared(self.player.gen, prep)
            time.sleep(0.1)
        self.assertEqual((self.player.state, len(started)), ("preparing", 2))

    def test_a_chromecast_that_isnt_there_is_said_at_once(self):
        """Nothing to wake: a Chromecast is on while its TV is, so there's no waiting for it."""
        p = self.player
        p.ctrl, woke = None, []

        class Absent(FakeLink):
            def __init__(self, host):
                raise cast_mod.CastError("can't reach the Cast device at " + host)
        with mock.patch.object(cast_mod, "CastLink", Absent), \
                mock.patch.object(cast_mod, "tv_line", return_value={"kind": "chromecast"}), \
                mock.patch.object(cast_mod, "run", side_effect=lambda cmd, **kw: woke.append(cmd[1:])), \
                self.assertRaisesRegex(cast_mod.CastError, "can't reach"):
            p.ensure_tv(p.gen)
        self.assertEqual((woke, p.ctrl), ([], None))

    def test_moving_the_queue_off_google_cast_lets_the_device_go(self):
        # No preparation really starts (it would look for the TV): both moves stay inside the mock
        with mock.patch.object(cast_mod.threading, "Thread") as thread:
            self.player.do("play", ["/v/c.mp4"], {"host": "192.168.1.20", "tv": "living"})
            self.assertEqual((self.player.host, self.player.via, self.player.ctrl), ("192.168.1.20", "dlna", None))
            self.assertTrue(any(c.kwargs.get("target") == self.link.close for c in thread.call_args_list))
            # The same TV, now over Google Cast: a fresh start too
            self.player.do("play", ["/v/c.mp4"], {"host": "192.168.1.20", "tv": "living", "via": "chromecast"})
            self.assertEqual(self.player.via, "chromecast")


# ---------- beam with a Chromecast TV ----------

class BeamChromecastTests(unittest.TestCase):
    """beam on a chromecast TV, and beam setup with Cast devices, with fake tools on PATH."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        root = pathlib.Path(self.tmp.name)
        fake = root / "bin"
        fake.mkdir()
        self.log = root / "calls"
        for tool in ("cast", "lgtv", "samsungtv", "androidtv", "dlna", "tv-screen", "sonos", "uv"):
            (fake / tool).write_text(f'#!/bin/sh\necho "{tool} $*" >>"{self.log}"\n')
            (fake / tool).chmod(0o755)
        # This machine's own: no CEC adapter, no firewall, whatever is installed here
        for tool, out in (("cec-client", ""), ("ufw", ""), ("systemctl", "exit 3")):
            (fake / tool).write_text(f"#!/bin/sh\n{out}\n")
            (fake / tool).chmod(0o755)
        self.conf = root / "config" / "beam" / "config"
        self.conf.parent.mkdir(parents=True)
        self.conf.write_text('BEAM_TV=kitchen\nBEAM_TV_kitchen="chromecast 192.0.2.40"\n')
        self.root, self.fake = root, fake
        self.env = {**os.environ, "BEAM_NO_CORE": "1", "BEAM_CORE_BIN": STUB_CORE,
                    "HOME": str(root), "XDG_CONFIG_HOME": str(root / "config"),
                    "XDG_STATE_HOME": str(root / "state"), "PATH": f"{fake}{os.pathsep}{os.environ['PATH']}"}
        for var in ("BEAM_TV", "BEAM_SONOS", "CAST_HOST", "BEAM_PYTHON"):
            self.env.pop(var, None)

    def beam(self, *args, ok=True, stdin=""):  # never the terminal's: setup would ask
        self.log.unlink(missing_ok=True)
        r = subprocess.run([str(BIN_DIR / "beam"), *args], capture_output=True, text=True, env=self.env,
                           timeout=60, check=False, input=stdin)
        if ok:
            self.assertEqual(r.returncode, 0, r.stderr)
        calls = self.log.read_text().splitlines() if self.log.exists() else []
        return [c.replace(str(SHARE_DIR.resolve()), "$SHARE").replace(str(SHARE_DIR), "$SHARE") for c in calls], r

    def test_volume_status_and_media_keys_go_to_the_device(self):
        for args, want in ((["vol", "30"], "volume 192.0.2.40 30"), (["vol", "up"], "volume 192.0.2.40 up"),
                           (["mute"], "mute 192.0.2.40 on"), (["unmute"], "mute 192.0.2.40 off"),
                           (["tv", "status"], "status 192.0.2.40"), (["tv", "pause"], "pause 192.0.2.40"),
                           (["tv", "youtube", "https://youtu.be/dQw4w9WgXcQ"],
                            "youtube 192.0.2.40 https://youtu.be/dQw4w9WgXcQ")):
            with self.subTest(args=args):
                calls, _ = self.beam(*args)
                self.assertEqual(len(calls), 1, calls)
                self.assertTrue(calls[0].startswith("uv run -q --script "), calls)
                self.assertTrue(calls[0].endswith("/chromecast.py " + want), calls)
        calls, _ = self.beam("cast", "movie.mp4")
        self.assertEqual(calls, ["cast play movie.mp4"])
        self.assertEqual(self.beam("tv", "host")[1].stdout.strip(), "192.0.2.40")
        _, r = self.beam("tv", "input", ok=False)
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("Google Cast device", r.stderr)

    def test_status_json_reports_the_kind(self):
        (self.fake / "uv").write_text('#!/bin/sh\nprintf "tv:      Kitchen\\npower:   Active\\napp:     YouTube\\nvolume:  25\\n"\n')
        (self.fake / "tv-screen").write_text("#!/bin/sh\necho '{}'\n")
        _, r = self.beam("status", "--json")
        st = json.loads(r.stdout)
        self.assertEqual((st["tv"]["backend"], st["tv"]["volume"], st["tv"]["app"], st["tv"]["on"]),
                         ("chromecast", 25, "YouTube", True))

    def test_setup_notes_that_an_android_tv_takes_google_cast(self):
        found = [{"ip": "192.0.2.31", "kind": "androidtv", "name": "Bedroom TV", "manufacturer": "", "model": "",
                  "can_cast": True, "can_control": True, "cast": UUID},
                 {"ip": "192.0.2.40", "kind": "chromecast", "name": "Kitchen", "manufacturer": "Google",
                  "model": "Chromecast", "can_cast": True, "can_control": False, "cast": UUID}]
        # beam runs discover.py with its Python: stand in for that one script, run the rest
        py = self.root / "python"
        py.write_text(f'#!/bin/sh\ncase "$2" in */discover.py) cat "{self.root}/found.json";; '
                      f'*) exec "{sys.executable}" "$@";; esac\n')
        py.chmod(0o755)
        (self.root / "found.json").write_text(json.dumps(found))
        self.env["BEAM_PYTHON"] = str(py)
        self.conf.write_text("")
        calls, r = self.beam("setup", "192.0.2.31")
        self.assertIn("androidtv status", calls)
        self.assertIn(f"BEAM_TV_androidtv='androidtv 192.0.2.31 cast={UUID}'", self.conf.read_text())
        self.assertIn("Google Cast", r.stdout)
        _, r = self.beam("setup", "192.0.2.40")
        self.assertIn("BEAM_TV_chromecast='chromecast 192.0.2.40'", self.conf.read_text())
        self.assertIn("Google Cast device", r.stderr)
        # Set up again: still one TV, still with cast=
        self.beam("setup", "192.0.2.31")
        text = self.conf.read_text()
        self.assertEqual(text.count("192.0.2.31"), 1)
        self.assertIn(f"cast={UUID}", text)
        # Sent back to DLNA: setting it up again keeps that
        self.conf.write_text(text.replace(f"cast={UUID}", "cast=no"))
        self.beam("setup", "192.0.2.31")
        self.assertIn("BEAM_TV_androidtv='androidtv 192.0.2.31 cast=no'", self.conf.read_text())


class TvSetTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        env = mock.patch.dict(os.environ, {"XDG_CONFIG_HOME": self.tmp.name,
                                           "XDG_STATE_HOME": os.path.join(self.tmp.name, "state")})
        env.start()
        self.addCleanup(env.stop)
        import tvcommon
        self.tvcommon = tvcommon
        self.conf = pathlib.Path(self.tmp.name, "beam", "config")
        self.conf.parent.mkdir(parents=True)
        self.conf.write_text('BEAM_TV_bedroom="androidtv 192.0.2.31 mac=aa:bb:cc:dd:ee:ff"\n')

    def test_cast_is_the_one_field_it_sets_and_only_to_a_plain_id(self):
        tc = self.tvcommon
        self.assertEqual(tc._main(["tv-set", "bedroom", "cast", UUID]), 0)
        self.assertEqual(tc.tvs()["bedroom"]["cast"], UUID)
        self.assertIn("mac=aa:bb:cc:dd:ee:ff", self.conf.read_text())
        with contextlib.redirect_stderr(io.StringIO()):
            for bad in (["bedroom", "cast", "x$(reboot)"], ["bedroom", "mac", "00:11"], ["nope", "cast", "a"],
                        ["bedroom", "cast", 'a"b']):
                self.assertEqual(tc._main(["tv-set", *bad]), 2, bad)
        self.assertEqual(tc.tvs()["bedroom"]["cast"], UUID)
        self.assertEqual(tc._main(["tv-set", "bedroom", "cast", ""]), 0)
        self.assertNotIn("cast", tc.tvs()["bedroom"])
        self.assertEqual(tc.TV_KINDS["googlecast"], "chromecast")

    def test_a_field_a_read_only_config_sets_isnt_changed_behind_its_back(self):
        tc = self.tvcommon
        self.conf.write_text(f'BEAM_TV_bedroom="androidtv 192.0.2.31 cast={UUID}"\nBEAM_TV_den="androidtv 192.0.2.32"\n')
        with mock.patch.object(tc, "config_writable", return_value=False):
            for value in ("0000", ""):
                err = io.StringIO()
                with contextlib.redirect_stderr(err):
                    self.assertEqual(tc._main(["tv-set", "bedroom", "cast", value]), 2)
                self.assertIn("read-only", err.getvalue())
            self.assertEqual(tc.tvs()["bedroom"]["cast"], UUID)
            # A field it doesn't set goes to the learned file, and counts
            self.assertEqual(tc._main(["tv-set", "den", "cast", "yes"]), 0)
            self.assertEqual(tc.tvs()["den"]["cast"], "yes")
        self.assertNotIn("cast=yes", self.conf.read_text())

    def test_clearing_a_learned_field_in_a_writable_config_clears_it(self):
        tc = self.tvcommon
        self.conf.write_text('BEAM_TV_den="androidtv 192.0.2.32"\n')
        with mock.patch.object(tc, "config_writable", return_value=False):
            self.assertEqual(tc._main(["tv-set", "den", "cast", "yes"]), 0)  # learned, the config read-only
        self.assertEqual(tc.tvs()["den"]["cast"], "yes")
        self.assertEqual(tc._main(["tv-set", "den", "cast", ""]), 0)  # writable again
        self.assertNotIn("cast", tc.tvs()["den"])
        self.assertNotIn("cast=", tc.learned_file().read_text())

    def test_cast_is_only_for_an_android_tv(self):
        tc = self.tvcommon
        self.conf.write_text('BEAM_TV_living="lg 192.0.2.20"\nBEAM_TV_kitchen="chromecast 192.0.2.40"\n')
        for name in ("living", "kitchen"):
            err = io.StringIO()
            with contextlib.redirect_stderr(err):
                self.assertEqual(tc._main(["tv-set", name, "cast", "yes"]), 2)
            self.assertIn("only for an Android/Google TV", err.getvalue())
            self.assertNotIn("cast", tc.tvs()[name])
        self.assertEqual(tc._main(["tv-set", "living", "cast", ""]), 0)  # clearing it is fine


if __name__ == "__main__":
    unittest.main()
