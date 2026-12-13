import asyncio
import contextlib
import http.client
import ipaddress
import json
import re
import shlex
import stat
import struct
import http.server
import importlib.util
import io
import os
import pathlib
import shutil
import sys
import socket
import socketserver
import ssl
import subprocess
import tempfile
import threading
import time
import types
import unittest
import zlib
from importlib.machinery import SourceFileLoader
from unittest import mock

sys.dont_write_bytecode = True
# Never read or migrate the real settings: every test sees an empty config and state.
_SANDBOX = tempfile.mkdtemp(prefix="beam-tests-")
os.environ["XDG_CONFIG_HOME"] = os.path.join(_SANDBOX, "config")
os.environ["XDG_STATE_HOME"] = os.path.join(_SANDBOX, "state")

MEDIA_ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN_DIR = MEDIA_ROOT / ".local" / "bin"
SHARE_DIR = MEDIA_ROOT / ".local" / "share" / "beam"
sys.path.insert(0, str(SHARE_DIR))

import discover  # noqa: E402
import dlna as dlna_mod  # noqa: E402
import lggrid  # noqa: E402
import tvcommon  # noqa: E402
import ytlounge  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
# The bash beam runs beam-core tv for an LG TV: here, a stand-in that runs the lgtv stub on PATH
STUB_CORE = str(pathlib.Path(__file__).resolve().parent / "stubs" / "beam-core")


def load_script(name):
    path = str(BIN_DIR / name)
    spec = importlib.util.spec_from_loader(name, SourceFileLoader(name, path))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


cast_mod = load_script("cast")
lgtv_mod = load_script("lgtv")
samsungtv_mod = load_script("samsungtv")
androidtv_mod = load_script("androidtv")


def picture(w, h, pixels):
    """A Screenshot already decoded: pixels(x, y) -> (r, g, b)."""
    rgb = bytes(c for y in range(h) for x in range(w) for c in pixels(x, y))
    return lggrid.Screenshot(b"", (w, h), rgb)


class LgScreenTests(unittest.TestCase):
    def test_looks_black(self):
        self.assertTrue(lgtv_mod.looks_black(picture(4, 3, lambda x, y: (3, 0, 9))))
        self.assertFalse(lgtv_mod.looks_black(picture(4, 3, lambda x, y: (3, 200, 9) if x == 2 else (0, 0, 0))))

    def test_shot_saves_the_tvs_jpeg_or_a_png(self):
        jpeg = b"\xff\xd8\xff\xe0 a JPEG"
        shot = lggrid.Screenshot(jpeg, (1, 1), b"\x80\x80\x80")

        async def take(call):
            return shot

        # The shot is faked, so no decoder is needed (CI has neither Pillow nor ffmpeg)
        with tempfile.TemporaryDirectory() as d, mock.patch.object(lgtv_mod, "tv_screenshot", take), \
                mock.patch.object(lgtv_mod, "can_decode", return_value=True), \
                mock.patch.object(lggrid.Screenshot, "encode", lambda self, codec: f"<{codec}>".encode()), \
                contextlib.redirect_stdout(io.StringIO()):
            asyncio.run(lgtv_mod.cmd_shot(mock.Mock(), [f"{d}/a.jpg"]))
            asyncio.run(lgtv_mod.cmd_shot(mock.Mock(), [f"{d}/b.png"]))
            self.assertEqual(pathlib.Path(d, "a.jpg").read_bytes(), jpeg)  # as the TV sent it
            self.assertEqual(pathlib.Path(d, "b.png").read_bytes(), b"<png>")
            with self.assertRaises(SystemExit):
                asyncio.run(lgtv_mod.cmd_shot(mock.Mock(), [f"{d}/c.gif"]))

    def check_decoded(self, shot):
        self.assertEqual(shot.size, (5, 3))
        self.assertEqual(shot.rgb(4, 2), (10, 32, 9))
        self.assertEqual(shot.rgb(99, -5), (10, 32, 9))  # clamped to the edges
        self.assertEqual(shot.gray(0, 0), round(10 * 0.299 + 32 * 0.587 + 9 * 0.114))
        self.assertEqual(shot.brightest(), 32)
        self.assertTrue(shot.encode("png").startswith(b"\x89PNG"))
        self.assertTrue(shot.encode("jpeg").startswith(b"\xff\xd8\xff"))
        with self.assertRaises(OSError):
            lggrid.Screenshot(b"not a picture").brightest()

    @unittest.skipUnless(importlib.util.find_spec("PIL"), "needs Pillow")
    def test_screenshots_are_decoded_with_pillow(self):
        from PIL import Image
        buf = io.BytesIO()
        Image.new("RGB", (5, 3), (10, 32, 9)).save(buf, "PNG")  # lossless, so the colours are exact
        with mock.patch.object(lggrid, "_ffmpeg", side_effect=AssertionError("ffmpeg, with Pillow here")):
            self.check_decoded(lggrid.Screenshot(buf.getvalue()))

    @unittest.skipUnless(shutil.which("ffmpeg"), "needs ffmpeg")
    def test_without_pillow_ffmpeg_decodes_them(self):
        # A lossless PNG, so the colours are exact; 0x0a2009 starts with bytes that look like
        # whitespace, which mustn't be taken for part of the header
        png = subprocess.run(["ffmpeg", "-v", "error", "-f", "rawvideo", "-pix_fmt", "rgb24", "-s", "5x3",
                              "-i", "pipe:0", "-frames:v", "1", "-f", "image2pipe", "-c:v", "png", "pipe:1"],
                             input=bytes([10, 32, 9]) * 15, capture_output=True, check=True, timeout=30).stdout
        with mock.patch.object(lggrid, "_pillow", return_value=None):
            self.check_decoded(lggrid.Screenshot(png))

    @staticmethod
    def png_declaring(w, h):
        """A tiny PNG whose header claims w x h pixels: one row of its data, then nothing."""
        def chunk(kind, body):
            return struct.pack(">I", len(body)) + kind + body + struct.pack(">I", zlib.crc32(kind + body))
        return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
                + chunk(b"IDAT", zlib.compress(b"\0" * (1 + 3 * min(w, 64)))) + chunk(b"IEND", b""))

    @unittest.skipUnless(shutil.which("ffmpeg"), "needs ffmpeg")
    def test_without_pillow_a_huge_screenshot_is_refused(self):
        # 65535 x 65535 would be 12.9 GB of RGB: ffmpeg refuses it (-max_pixels) at once
        start = time.monotonic()
        with mock.patch.object(lggrid, "_pillow", return_value=None), self.assertRaises(OSError):
            lggrid.Screenshot(self.png_declaring(65535, 65535)).brightest()
        self.assertLess(time.monotonic() - start, 5)
        # The limit is ffmpeg's own: a picture just over it is refused by ffmpeg, not cut short
        with mock.patch.object(lggrid, "_pillow", return_value=None), mock.patch.object(lggrid, "MAX_PIXELS", 99), \
                self.assertRaisesRegex(OSError, "couldn't decode"):
            lggrid.Screenshot(self.png_declaring(10, 10)).brightest()

    def test_ffmpegs_output_is_read_only_up_to_the_limit(self):
        # A stand-in ffmpeg that writes a PPM header claiming 2x2, then pixels without end:
        # no more than a MAX_PIXELS picture is read before it is stopped
        endless = "import sys\nsys.stdout.buffer.write(b'P6 2 2 255\\n')\nwhile True: sys.stdout.buffer.write(b'x' * 65536)\n"
        real = subprocess.Popen
        seen = []

        def fake(cmd, **kw):
            seen.append(cmd)
            return real([sys.executable, "-c", endless], **kw)

        with mock.patch.object(lggrid, "_pillow", return_value=None), \
                mock.patch.object(lggrid.shutil, "which", return_value="/usr/bin/ffmpeg"), \
                mock.patch.object(lggrid.subprocess, "Popen", fake), mock.patch.object(lggrid, "MAX_PIXELS", 4), \
                self.assertRaisesRegex(OSError, "too big"):
            lggrid.Screenshot(b"\xff\xd8\xff a JPEG").brightest()
        self.assertIn("-max_pixels", seen[0])
        self.assertLess(seen[0].index("-max_pixels"), seen[0].index("-i"))  # an input (decoder) option

    def test_ffmpeg_that_hangs_times_out(self):
        real = subprocess.Popen
        with mock.patch.object(lggrid.shutil, "which", return_value="/usr/bin/ffmpeg"), \
                mock.patch.object(lggrid.subprocess, "Popen",
                                  lambda cmd, **kw: real([sys.executable, "-c", "import time; time.sleep(60)"], **kw)), \
                self.assertRaises(TimeoutError):
            lggrid._ffmpeg(b"x", "ppm", timeout=0.5)

    def test_a_screenshot_file_over_the_limit_is_refused(self):
        body = b"\xff\xd8\xff" + b"x" * 2000

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def do_GET(self):
                self.send_response(200)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

        srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        self.addCleanup(srv.server_close)
        self.addCleanup(srv.shutdown)
        uri = f"http://127.0.0.1:{srv.server_address[1]}/shot.jpg"
        self.assertEqual(lggrid.fetch_screenshot(uri, limit=len(body)), body)
        with self.assertRaisesRegex(OSError, "too big"):
            lggrid.fetch_screenshot(uri, limit=1000)

    def test_without_pillow_or_ffmpeg_it_says_so(self):
        with mock.patch.object(lggrid, "_pillow", return_value=None), \
                mock.patch.object(lggrid.shutil, "which", return_value=None), \
                self.assertRaisesRegex(OSError, "needs Pillow"):
            lggrid.Screenshot(b"\xff\xd8\xff a JPEG").brightest()
        with mock.patch.object(lgtv_mod, "can_decode", return_value=False), self.assertRaises(SystemExit), \
                contextlib.redirect_stderr(io.StringIO()):
            asyncio.run(lgtv_mod.cmd_shot(mock.Mock(), ["-"]))

    def test_pillow_is_only_imported_to_read_a_screenshot(self):
        # In a fresh interpreter: loading lgtv (and lggrid) and running ordinary commands
        # never imports PIL; reading a screenshot does (or tries to, where it isn't installed)
        code = r"""
import asyncio, contextlib, importlib.util, io, sys
from importlib.machinery import SourceFileLoader
sys.dont_write_bytecode = True
tried = []
class Watch:
    def find_spec(self, name, path=None, target=None):
        if name.split(".")[0] == "PIL":
            tried.append(name)
        return None
sys.meta_path.insert(0, Watch())
spec = importlib.util.spec_from_loader("lgtv", SourceFileLoader("lgtv", sys.argv[1]))
lgtv = importlib.util.module_from_spec(spec)
spec.loader.exec_module(lgtv)
class TV:
    host, muted = "192.0.2.1", False
    async def call(self, uri, payload=None):
        if uri.endswith("setMute"):
            self.muted = payload["mute"]
        return {"volume": 7, "muteStatus": self.muted, "appId": "com.webos.app.home"}
with contextlib.redirect_stdout(io.StringIO()):
    for cmd, args in (("vol", []), ("vol", ["up"]), ("mute", []), ("foreground", []), ("status", [])):
        asyncio.run(lgtv.COMMANDS[cmd](TV(), args))
before = bool(tried) or any(m.split(".")[0] == "PIL" for m in sys.modules)
import lggrid
try:
    lggrid.Screenshot(b"not a picture")._decode()
except OSError:
    pass
print(before, bool(tried) or "PIL" in sys.modules)
"""
        r = subprocess.run([sys.executable, "-c", code, str(BIN_DIR / "lgtv")], capture_output=True, text=True,
                           timeout=60, check=False)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(r.stdout.split(), ["False", "True"])

    def test_the_want_file_as_go_reads_it(self):
        # lg-<host>.want: "<n> <pid> <what>", or "<n> <what>" before it had the pid
        for text, want in (("7 1234 mute\n", (7, 1234)), ("7 mute\n", (7, 0)), ("", (0, 0)),
                           ("² 5 mute", (0, 5)), ("٣ mute", (0, 0)), ("-4 9 unmute", (0, 9)),
                           ("+5 x mute", (5, 0)), ("99999999999999999999 1 mute", (0, 1)), ("junk", (0, 0))):
            with self.subTest(text=text):
                self.assertEqual(lgtv_mod.wanted(text), want)
        self.assertTrue(lgtv_mod.alive(os.getpid()))
        self.assertFalse(lgtv_mod.alive(2**40))

    def test_pictures_dir(self):
        with mock.patch.dict(os.environ, {"XDG_PICTURES_DIR": "/srv/pics"}):
            self.assertEqual(lgtv_mod.pictures_dir(), pathlib.Path("/srv/pics"))
        with mock.patch.dict(os.environ, {"XDG_PICTURES_DIR": str(pathlib.Path.home())}):
            self.assertEqual(lgtv_mod.pictures_dir(), pathlib.Path.home() / "Pictures")

    def test_peek_viewer_takes_frames_over_ipc(self):
        with mock.patch.object(lgtv_mod.shutil, "which", return_value="/usr/bin/mpv"):
            cmd = lgtv_mod.peek_viewer("/run/x.sock")
        self.assertEqual(cmd[0], "mpv")
        self.assertIn("--input-ipc-server=/run/x.sock", cmd)
        self.assertIn("--idle=yes", cmd)


class TvCommonTests(unittest.TestCase):
    def test_parse_youtube_id(self):
        self.assertEqual(tvcommon.parse_youtube_id("dQw4w9WgXcQ"), "dQw4w9WgXcQ")
        self.assertEqual(lgtv_mod.youtube_id("https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=42s"), "dQw4w9WgXcQ")
        self.assertEqual(samsungtv_mod.youtube_id("https://youtu.be/dQw4w9WgXcQ"), "dQw4w9WgXcQ")
        self.assertEqual(tvcommon.parse_youtube_id("https://www.youtube.com/shorts/dQw4w9WgXcQ"), "dQw4w9WgXcQ")
        with self.assertRaises(ValueError):
            tvcommon.parse_youtube_id("https://example.com/video")
        self.assertEqual(tvcommon.parse_youtube_id("https://music.youtube.com/watch?v=dQw4w9WgXcQ&list=RDx"),
                         "dQw4w9WgXcQ")
        self.assertEqual(tvcommon.parse_youtube_id("https://m.youtube.com/live/dQw4w9WgXcQ?si=x"), "dQw4w9WgXcQ")

    def test_a_youtube_link_with_no_video_says_what_it_is(self):
        # Never quoting the link: it may carry a token
        for link, says in (("https://www.youtube.com/playlist?list=PLs3cret", "a playlist with no video picked"),
                           ("https://youtube.com/@s3cret", "a channel, not a video"),
                           ("https://www.youtube.com/channel/UCs3cret", "a channel, not a video"),
                           ("https://www.youtube.com/feed/s3cret", "isn't a video"),
                           ("https://example.com/s3cret", "can't find a YouTube video id")):
            with self.subTest(link=link), self.assertRaises(ValueError) as e:
                tvcommon.parse_youtube_id(link)
            self.assertIn(says, str(e.exception))
            self.assertNotIn("s3cret", str(e.exception))

    def test_wol_packet_and_broadcast(self):
        pkt = tvcommon.wol_packet("aa:bb:cc:dd:ee:ff")
        self.assertEqual(len(pkt), 102)
        self.assertEqual(pkt[:6], b"\xff" * 6)
        self.assertEqual(pkt[6:12], bytes.fromhex("aabbccddeeff"))
        with self.assertRaises(ValueError):
            tvcommon.wol_packet("not-a-mac")

        sent = []
        fake_sock = mock.MagicMock()
        fake_sock.__enter__.return_value = fake_sock
        fake_sock.sendto.side_effect = lambda data, addr: sent.append((len(data), addr))
        # The socket is a fake, so discovery may be on here: nothing is sent
        with mock.patch("socket.socket", return_value=fake_sock), \
                mock.patch.dict(os.environ, {"BEAM_NO_DISCOVERY": "0"}):
            tvcommon.send_wol("AA-BB-CC-DD-EE-FF", "192.0.2.10")
        self.assertEqual(
            sent,
            [
                (102, ("192.0.2.255", 9)),
                (102, ("192.0.2.255", 7)),
                (102, ("255.255.255.255", 9)),
                (102, ("255.255.255.255", 7)),
            ],
        )
        # A host name with three dots has no /24 to derive: only the global broadcast
        sent.clear()
        with mock.patch("socket.socket", return_value=fake_sock), \
                mock.patch.dict(os.environ, {"BEAM_NO_DISCOVERY": "0"}):
            tvcommon.send_wol("AA-BB-CC-DD-EE-FF", "lg.tv.home.lan")
        self.assertEqual(sent, [(102, ("255.255.255.255", 9)), (102, ("255.255.255.255", 7))])
        # With it off (as in every test run), only a loopback TV's own broadcast goes
        sent.clear()
        with mock.patch("socket.socket", return_value=fake_sock):
            with self.assertRaises(tvcommon.WolSuppressed):   # said, so lgtv on doesn't claim it went
                tvcommon.send_wol("AA-BB-CC-DD-EE-FF", "192.0.2.10")
            self.assertEqual(sent, [])
            tvcommon.send_wol("AA-BB-CC-DD-EE-FF", "127.0.0.9")
        self.assertEqual(sent, [(102, ("127.0.0.255", 9)), (102, ("127.0.0.255", 7))])

    def test_json_roundtrip(self):
        with tempfile.TemporaryDirectory() as tmp:
            p = pathlib.Path(tmp) / "nested" / "config.json"
            self.assertEqual(tvcommon.read_json(p), {})
            tvcommon.write_json(p, {"host": "192.0.2.10"}, indent=2)
            self.assertEqual(tvcommon.read_json(p), {"host": "192.0.2.10"})
            self.assertTrue(p.read_text().endswith("\n"))

    def test_didl_truncates_utf8_on_char_boundary(self):
        arabic = "حلقة طويلة جداً " * 10
        xml = tvcommon.didl_video_metadata(
            arabic,
            "http://192.0.2.2:8765/file/tok/v.mp4",
            "video/mp4",
            subs_url="http://192.0.2.2:8765/subs/tok/subtitles.srt",
        )
        self.assertIn("CaptionInfoEx", xml)
        self.assertIn("…", xml)
        # Ensure UTF-8 encoding didn't split a multi-byte codepoint
        xml.encode("utf-8")

    def test_parse_byte_range(self):
        self.assertEqual(tvcommon.parse_byte_range(None, 100), ("full", 0, 99))
        self.assertEqual(tvcommon.parse_byte_range("bytes=10-19", 100), ("partial", 10, 19))
        self.assertEqual(tvcommon.parse_byte_range("bytes=90-", 100), ("partial", 90, 99))
        self.assertEqual(tvcommon.parse_byte_range("bytes=-15", 100), ("partial", 85, 99))
        self.assertEqual(tvcommon.parse_byte_range("bytes=100-120", 100), ("invalid", 0, -1))
        self.assertEqual(tvcommon.parse_byte_range("bytes=50-20", 100), ("invalid", 0, -1))
        self.assertEqual(tvcommon.parse_byte_range("bytes=0-10", 0), ("invalid", 0, -1))


class RangeHttpTests(unittest.TestCase):
    def test_dlna_handler_serves_ranges_subs_and_416(self):
        with tempfile.TemporaryDirectory() as tmp:
            vid = os.path.join(tmp, "clip.mp4")
            srt = os.path.join(tmp, "clip.srt")
            payload = b"0123456789abcdef"
            with open(vid, "wb") as f:
                f.write(payload)
            with open(srt, "wb") as f:
                f.write(b"1\n00:00:01,000 --> 00:00:02,000\nHello\n")

            handler_cls = dlna_mod.make_handler(vid, "video/mp4", subs=srt, subs_url="http://127.0.0.1/subtitles.srt")
            srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler_cls)
            port = srv.server_address[1]
            t = threading.Thread(target=srv.serve_forever, daemon=True)
            t.start()
            try:
                conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
                conn.request("GET", "/clip.mp4", headers={"Range": "bytes=4-9"})
                r = conn.getresponse()
                self.assertEqual(r.status, 206)
                self.assertEqual(r.getheader("Content-Range"), "bytes 4-9/16")
                self.assertEqual(r.getheader("CaptionInfo.sec"), "http://127.0.0.1/subtitles.srt")
                self.assertEqual(r.read(), b"456789")

                conn.request("GET", "/clip.mp4", headers={"Range": "bytes=50-60"})
                r = conn.getresponse()
                self.assertEqual(r.status, 416)
                r.read()

                conn.request("HEAD", "/subtitles.srt")
                r = conn.getresponse()
                self.assertEqual(r.status, 200)
                self.assertEqual(r.getheader("Content-Type"), "text/srt")
                self.assertEqual(r.read(), b"")
                conn.close()
            finally:
                srv.shutdown()
                srv.server_close()


class CastPlanTests(unittest.TestCase):
    def test_direct_ok_accepts_hevc_10bit_and_rejects_h264_10bit(self):
        hevc10 = {
            "format": {"format_name": "matroska,webm"},
            "streams": [
                {"codec_type": "video", "codec_name": "hevc", "pix_fmt": "yuv420p10le"},
                {"codec_type": "audio", "codec_name": "eac3"},
            ],
        }
        ok, _, _ = cast_mod.direct_ok(hevc10)
        self.assertTrue(ok)

        h264_10 = {
            "format": {"format_name": "matroska,webm"},
            "streams": [{"codec_type": "video", "codec_name": "h264", "pix_fmt": "yuv420p10le"}],
        }
        ok, _, _ = cast_mod.direct_ok(h264_10)
        self.assertFalse(ok)

    def test_video_plan_vaapi_10bit_nvenc_and_cpu_fallback(self):
        v_av1_10 = {"codec_name": "av1", "pix_fmt": "yuv420p10le"}
        with mock.patch.object(cast_mod, "hw_encoder", return_value=("vaapi", "hevc_vaapi", "/dev/dri/renderD128")):
            plan = cast_mod.video_plan(v_av1_10)
        self.assertEqual(plan["pre"], ["-vaapi_device", "/dev/dri/renderD128"])
        self.assertIn("hevc_vaapi", plan["vargs"])
        self.assertIn("main10", plan["vargs"])
        self.assertTrue(any("format=p010,hwupload" in a for a in plan["vargs"]))
        self.assertIn("libx264", plan["fallback"])

        stream_cfg = {"inputs": [("/tmp/in.mkv", {})], "live": False, **plan, "aargs": ["-c:a", "copy"]}
        hw_cmd = cast_mod.MEDIA.ffmpeg(30, stream_cfg, software_fallback=False)
        sw_cmd = cast_mod.MEDIA.ffmpeg(30, stream_cfg, software_fallback=True)
        self.assertIn("-vaapi_device", hw_cmd)
        self.assertIn("hevc_vaapi", hw_cmd)
        self.assertNotIn("-vaapi_device", sw_cmd)
        self.assertIn("libx264", sw_cmd)

        with mock.patch.object(cast_mod, "hw_encoder", return_value=("nvenc", "hevc_nvenc", None)):
            nv_plan = cast_mod.video_plan(v_av1_10)
        self.assertEqual(nv_plan["pre"], [])
        self.assertIn("hevc_nvenc", nv_plan["vargs"])
        self.assertIn("p010le", nv_plan["vargs"])

        with mock.patch.object(cast_mod, "hw_encoder", return_value=None):
            sw_plan = cast_mod.video_plan(v_av1_10)
        self.assertIn("libx264", sw_plan["vargs"])
        self.assertIsNone(sw_plan["fallback"])

    def test_cast_handler_rejects_foreign_client_ip(self):
        fake_player = mock.Mock()
        fake_player.host = "192.0.2.10"
        fake_player.host_ips = frozenset()
        srv = cast_mod.HTTPServer(("127.0.0.1", 0), cast_mod.Handler)
        port = srv.server_address[1]
        t = threading.Thread(target=srv.serve_forever, daemon=True)
        t.start()
        try:
            with mock.patch.object(cast_mod, "PLAYER", fake_player):
                # 127.0.0.1 is allowed (returns 404 for unknown token, not 403)
                conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
                conn.request("GET", "/file/bad/v.mp4")
                r = conn.getresponse()
                self.assertEqual(r.status, 404)
                r.read()
                conn.close()
        finally:
            srv.shutdown()
            srv.server_close()

    def test_cast_handler_serves_only_this_machine_and_the_known_tv(self):
        # Other machines are played by 127.0.0.2 and .3, which macOS's loopback doesn't have
        try:
            with socket.socket() as probe:
                probe.bind(("127.0.0.2", 0))
        except OSError:
            self.skipTest("loopback has only 127.0.0.1 here (macOS)")
        fake_player = mock.Mock()
        fake_player.host = None
        fake_player.host_ips = frozenset()
        srv = cast_mod.HTTPServer(("127.0.0.1", 0), cast_mod.Handler)
        port = srv.server_address[1]
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        try:
            with mock.patch.object(cast_mod, "PLAYER", fake_player):
                for tv, source, want in ((None, "127.0.0.2", 403), (None, "127.0.0.1", 404),
                                         ("127.0.0.2", "127.0.0.2", 404), ("127.0.0.2", "127.0.0.3", 403)):
                    fake_player.host = tv  # 404: let through to the (bad) token check
                    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5, source_address=(source, 0))
                    conn.request("GET", "/file/bad/v.mp4")
                    r = conn.getresponse()
                    self.assertEqual(r.status, want, (tv, source))
                    r.read()
                    conn.close()
        finally:
            srv.shutdown()
            srv.server_close()


    def test_debug_log_leaves_the_media_token_out(self):
        handler = cast_mod.Handler.__new__(cast_mod.Handler)
        handler.client_address, handler.headers = ("192.0.2.10", 0), None
        lines = []
        with mock.patch.object(cast_mod, "DEBUG", True), \
                mock.patch.object(cast_mod, "log", lambda *a: lines.append(" ".join(a))):
            for path in ("/file/s3cr3t-T0k_en/movie.mkv", "/stream/s3cr3t-T0k_en/video.mkv?t=0&n=1",
                         "/subs/s3cr3t-T0k_en/subtitles.srt", "/file/s3cr3t-T0k_en"):
                handler.log_message('"%s" %s %s', f"GET {path} HTTP/1.1", "200", "-")
        self.assertEqual(len(lines), 4)
        for line in lines:
            self.assertNotIn("s3cr3t", line)
        self.assertIn('"GET /file/-/movie.mkv HTTP/1.1" 200', lines[0])
        self.assertIn("/stream/-/video.mkv?t=0", lines[1])

    def test_daemon_log_is_owner_only(self):
        with tempfile.TemporaryDirectory() as d:
            state = os.path.join(d, "cast")
            log = os.path.join(state, "daemon.log")
            os.makedirs(state)
            pathlib.Path(log).write_text("old\n")
            os.chmod(log, 0o644)  # as an older version left it
            with mock.patch.object(cast_mod, "STATE_DIR", state), mock.patch.object(cast_mod, "LOG", log), \
                    mock.patch.object(cast_mod, "SOCK", os.path.join(d, "none.sock")), \
                    mock.patch.object(cast_mod.subprocess, "Popen") as popen, \
                    mock.patch.object(cast_mod.time, "sleep"), self.assertRaises(SystemExit):
                cast_mod.connect()
            popen.assert_called_once()
            self.assertEqual(stat.S_IMODE(os.stat(log).st_mode), 0o600)
            self.assertEqual(pathlib.Path(log).read_text(), "old\n")  # appended to, not replaced

class FakeWebSocket:
    """Stands in for a websockets connection: records sends, replays queued replies."""

    def __init__(self, replies):
        self.sent, self.replies = [], list(replies)

    async def send(self, data):
        self.sent.append(data)

    async def recv(self):
        if not self.replies:
            raise AssertionError("TV was asked for more replies than the test queued")
        r = self.replies.pop(0)
        return r(self.sent) if callable(r) else json.dumps(r)


class RuntimeDirTests(unittest.TestCase):
    """cast's and tv-screen's runtime folder: never one another user made or can write to."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self.tmp.name)

    def tearDown(self):
        self.tmp.cleanup()

    def test_uses_xdg_runtime_dir_and_makes_it_private(self):
        with mock.patch.dict(os.environ, {"XDG_RUNTIME_DIR": str(self.root)}):
            d = tvcommon.runtime_dir("cast")
        self.assertEqual(d, str(self.root / "cast"))
        self.assertEqual(stat.S_IMODE(os.stat(d).st_mode), 0o700)

    def test_without_xdg_it_is_a_private_folder_under_tmp(self):
        env = {k: v for k, v in os.environ.items() if k != "XDG_RUNTIME_DIR"}
        name = f"beamtest{os.getpid()}"
        with mock.patch.dict(os.environ, env, clear=True), mock.patch.object(tvcommon.sys, "platform", "linux"):
            try:
                d = tvcommon.runtime_dir(name)
                self.assertEqual(d, f"/tmp/{name}-{os.getuid()}/{name}")
                for p in (d, os.path.dirname(d)):
                    self.assertEqual(stat.S_IMODE(os.stat(p).st_mode), 0o700)
            finally:
                shutil.rmtree(f"/tmp/{name}-{os.getuid()}", ignore_errors=True)

    def test_an_old_readable_folder_of_ours_is_tightened(self):
        d = self.root / "cast"
        d.mkdir(mode=0o755)
        os.chmod(d, 0o755)
        tvcommon.private_dir(d)
        self.assertEqual(stat.S_IMODE(os.stat(d).st_mode), 0o700)

    def test_refuses_a_folder_others_can_write_to(self):
        d = self.root / "cast"
        d.mkdir()
        os.chmod(d, 0o777)
        with self.assertRaises(SystemExit) as e:
            tvcommon.private_dir(d)
        self.assertIn("other users can write", str(e.exception))

    def test_refuses_a_symlink(self):
        (self.root / "real").mkdir(mode=0o700)
        (self.root / "cast").symlink_to(self.root / "real")
        with self.assertRaises(SystemExit) as e:
            tvcommon.private_dir(self.root / "cast")
        self.assertIn("isn't a directory", str(e.exception))

    def test_refuses_a_dangling_link_or_a_file(self):
        (self.root / "gone").symlink_to(self.root / "nowhere")
        (self.root / "file").write_text("")
        for p in ("gone", "file"):
            with self.assertRaises(SystemExit) as e:
                tvcommon.private_dir(self.root / p)
            self.assertIn("isn't a directory", str(e.exception))

    def test_refuses_another_users_folder(self):
        d = self.root / "cast"
        d.mkdir(mode=0o700)
        with mock.patch.object(tvcommon.os, "getuid", return_value=os.getuid() + 1):
            with self.assertRaises(SystemExit) as e:
                tvcommon.private_dir(d)
        self.assertIn("another user owns it", str(e.exception))

    def tv_screen_private_dir(self, path):
        """Run tv-screen's own private_dir function (only it, not the script) on `path`."""
        src = (BIN_DIR / "tv-screen").read_text()
        fn = re.search(r"^private_dir\(\) \{.*?^\}\n", src, re.M | re.S).group(0)
        script = 'die() { echo "tv-screen: $*" >&2; exit 1; }\n' + fn + 'private_dir "$1"\n'
        return subprocess.run(["bash", "-c", script, "bash", str(path)], capture_output=True, text=True, check=False)

    def test_tv_screen_makes_its_folder_private(self):
        d = self.root / "tv-screen"
        r = self.tv_screen_private_dir(d)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(stat.S_IMODE(os.stat(d).st_mode), 0o700)
        os.chmod(d, 0o755)
        self.assertEqual(self.tv_screen_private_dir(d).returncode, 0)
        self.assertEqual(stat.S_IMODE(os.stat(d).st_mode), 0o700)

    def test_tv_screen_refuses_unsafe_folders(self):
        open_dir = self.root / "open"
        open_dir.mkdir()
        os.chmod(open_dir, 0o777)
        (self.root / "real").mkdir(mode=0o700)
        (self.root / "link").symlink_to(self.root / "real")
        for d, why in ((open_dir, "other users can write"), (self.root / "link", "isn't a folder of yours")):
            r = self.tv_screen_private_dir(d)
            self.assertEqual(r.returncode, 1, d)
            self.assertIn(why, r.stderr)


class TvScreenUndoTests(unittest.TestCase):
    """tv-screen's restart_user_sunshine and rollback_on, run alone with fake systemctl and friends."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self.tmp.name)
        self.records = self.root / "user-sunshine"
        self.log = self.root / "log"

    def tearDown(self):
        self.tmp.cleanup()

    def run_fns(self, names, body, env=None):
        src = (BIN_DIR / "tv-screen").read_text()
        fns = "".join(re.search(rf"^{n}\(\) \{{.*?^\}}\n", src, re.M | re.S).group(0) for n in names)
        script = (f'USER_SUNSHINE_FILE={shlex.quote(str(self.records))}\nLOG={shlex.quote(str(self.log))}\n'
                  f'RUNTIME={shlex.quote(str(self.root))}\n' + fns + body)
        return subprocess.run(["bash", "-c", script], capture_output=True, text=True, check=False,
                              env={**os.environ, **(env or {})})

    def logged(self):
        return self.log.read_text().split() if self.log.exists() else []

    def test_user_services_that_fail_to_start_stay_recorded(self):
        self.records.write_text("sunshine.service\napp-dev.lizardbyte.app.Sunshine.service\n")
        fake = ('systemctl() { echo "$3" >>"$LOG"; [[ $3 == sunshine.service ]]; }\n'
                'restart_user_sunshine\n')
        r = self.run_fns(["restart_user_sunshine"], fake)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.logged(), ["sunshine.service", "app-dev.lizardbyte.app.Sunshine.service"])
        self.assertIn("couldn't start app-dev.lizardbyte.app.Sunshine.service again", r.stderr)
        self.assertEqual(self.records.read_text(), "app-dev.lizardbyte.app.Sunshine.service\n")

    def test_user_services_record_goes_once_all_start(self):
        self.records.write_text("sunshine.service\n\n")
        r = self.run_fns(["restart_user_sunshine"], 'systemctl() { echo "$3" >>"$LOG"; }\nrestart_user_sunshine\n')
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(self.logged(), ["sunshine.service"])
        self.assertFalse(self.records.exists())

    def test_sunshine_logs_where_stream_connected_reads(self):
        sun = self.root / "sunshine"
        sun.mkdir()
        (sun / "sunshine.conf").write_text("log_path = /elsewhere/sunshine.log\nmin_log_level = 2\n")
        body = (f'SUNSHINE_DIR={shlex.quote(str(sun))}\nSUNSHINE_LOG="$SUNSHINE_DIR/sunshine.log"\n'
                'STREAM_APP=Desktop\nhostname() { echo pc; }\nwrite_sunshine_conf HEADLESS-2 tv\n')
        r = self.run_fns(["write_sunshine_conf"], body)
        self.assertEqual(r.returncode, 0, r.stderr)
        conf = (sun / "tv-screen.conf").read_text().splitlines()
        self.assertEqual([c for c in conf if c.startswith("log_path")], [f"log_path = {sun}/sunshine.log"])
        self.assertIn("min_log_level = 2", conf)  # the user's other settings stay
        self.assertIn("output_name = HEADLESS-2", conf)

    def rollback(self, running):
        fakes = (f'sunshine_running() {{ {"true" if running else "false"}; }}\n'
                 'remove_headless() { echo remove_headless >>"$LOG"; }\n'
                 'restore_local_audio() { echo restore_local_audio >>"$LOG"; }\n'
                 'restart_user_sunshine() { echo restart_user_sunshine >>"$LOG"; }\n'
                 'ON_CREATES_OUT=true\ntrap rollback_on EXIT\nexit 143\n')
        return self.run_fns(["rollback_on"], fakes)

    def test_rollback_keeps_the_monitor_sunshine_is_streaming(self):
        r = self.rollback(running=True)
        self.assertEqual(r.returncode, 143, r.stderr)
        self.assertEqual(self.logged(), [])  # left for `off`

    def test_rollback_before_sunshine_runs_undoes_everything(self):
        r = self.rollback(running=False)
        self.assertEqual(r.returncode, 143, r.stderr)
        self.assertEqual(self.logged(), ["remove_headless", "restore_local_audio", "restart_user_sunshine"])


@unittest.skipUnless(shutil.which("timeout"), "tv-screen is for Linux (it needs coreutils timeout)")
class TvScreenOnLg(unittest.TestCase):
    """tv-screen's Moonlight steps for an LG TV, run alone: what they ask of beam tv (a fake
    beam on PATH), in the shapes beam tv takes (its help, from core/internal/cli/tv.go)."""

    FNS = ["tv_controllable", "status_says_on", "ensure_tv_awake", "launch_tv_moonlight", "restore_tv_app"]
    APP = "com.limelight.webos"

    def run_fns(self, body, fg="netflix", app_fails=False, no_core=False, asleep=False):
        with tempfile.TemporaryDirectory() as tmp:
            root = pathlib.Path(tmp)
            (root / "bin").mkdir()
            nocore = ("echo \"beam: an LG TV's commands are in beam-core, which isn't installed beside /x/beam; "
                      "install Go and run ./install.sh in the checkout, or install Beam's package\" >&2; exit 1\n"
                      if no_core else "")
            if asleep:   # beam tv status of a TV that doesn't answer: stderr only, ending in "on"
                nocore += ('[ "$2" = on ] && touch "$LOG.woke"\n'
                           '[ "$2" = status ] && [ ! -e "$LOG.woke" ] && { echo "lgtv: TV at 192.0.2.9 not reachable '
                           '(timed out). Is it on? Try: lgtv on" >&2; exit 1; }\n')
            beam = (f'#!/bin/sh\necho "$*" >>"$LOG"\n{nocore}[ "$1" = tv ] || exit 64\nshift\n'
                    f'case $1 in status) printf "power:   Active\\n" ;; foreground) echo {fg} ;;\n'
                    f'  app) [ {int(app_fails)} = 0 ] || exit 1 ;; esac\n')
            (root / "bin" / "beam").write_text(beam)
            (root / "bin" / "beam").chmod(0o755)
            src = (BIN_DIR / "tv-screen").read_text()
            head = re.search(r"^case \"\$\{BEAM_TV_KIND:-lg\}\" in\n.*?^\[\[ \$\{TV_TOOL\[0\]\} == androidtv \]\][^\n]*\n",
                             src, re.M | re.S).group(0)
            fns = "".join(re.search(rf"^{n}\(\) \{{.*?^\}}\n", src, re.M | re.S).group(0) for n in self.FNS)
            script = ("CLOSE_HOME=()\n" + head +
                      f"PREV_APP_FILE={shlex.quote(str(root / 'prev'))}\n"
                      "sunshine_uuid() { echo 8D2F5E6A-1B2C-4D3E-9F00-112233445566; }\n"
                      "stream_app_id() { echo 1234; }\nwait_sunshine_ready() { :; }\nsleep() { :; }\n"
                      "stream_connected() { true; }\ndie() { echo \"tv-screen: $*\" >&2; exit 1; }\n" + fns + body)
            env = {**os.environ, "LOG": str(root / "log"), "PATH": f"{root / 'bin'}{os.pathsep}{os.environ['PATH']}"}
            env.pop("BEAM_TV_KIND", None)
            r = subprocess.run(["bash", "-c", script], capture_output=True, text=True, timeout=60, check=False, env=env)
            log = (root / "log").read_text().splitlines() if (root / "log").exists() else []
            prev = (root / "prev").read_text().strip() if (root / "prev").exists() else ""
            return r, log, prev

    def test_launch_closes_moonlight_then_opens_it_with_the_stream(self):
        r, log, prev = self.run_fns("launch_tv_moonlight\n")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(log, ["tv status", "tv foreground", f"tv close --home {self.APP}",
                               f'tv app {self.APP} --params {{"host_uuid": "8D2F5E6A-1B2C-4D3E-9F00-112233445566", '
                               '"host_app_id": 1234}'])
        self.assertEqual(prev, "netflix")
        self.assertIn("streaming to the TV", r.stdout)

    def test_moonlight_missing_says_how_to_install_it(self):
        r, _, _ = self.run_fns("launch_tv_moonlight\n", app_fails=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("beam devmode gui", r.stdout)

    def test_off_closes_moonlight_and_puts_back_the_app(self):
        r, log, _ = self.run_fns("echo netflix >\"$PREV_APP_FILE\"\nrestore_tv_app\n", fg=self.APP)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(log, ["tv foreground", f"tv close --home {self.APP}", "tv app netflix"])
        r, log, _ = self.run_fns("restore_tv_app\n", fg="netflix")   # Moonlight isn't on: left alone
        self.assertEqual(log, ["tv foreground"])

    def test_without_beam_core_it_says_so_at_once(self):
        # Waiting 35 s for a TV that beam can't reach without beam-core wouldn't help
        r, log, _ = self.run_fns("ensure_tv_awake\necho still here\n", no_core=True)
        self.assertEqual(r.returncode, 1)
        self.assertEqual(log, ["tv status"])   # no wake, no polling
        self.assertNotIn("still here", r.stdout)
        self.assertIn("tv-screen: beam: an LG TV's commands are in beam-core, which isn't installed", r.stderr)

    def test_a_tv_asleep_is_woken(self):
        # Its "not reachable ... Try: lgtv on" is on stderr: it never reads as the TV being on
        r, log, _ = self.run_fns("ensure_tv_awake\n", asleep=True)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(log, ["tv status", "tv on", "tv status"])

    def test_beam_tv_takes_these(self):
        tv = (MEDIA_ROOT / "core" / "internal" / "cli" / "tv.go").read_text()
        for usage in ("beam tv close [--home] <name|id>", "beam tv app <name|id> [--params JSON]", "beam tv foreground"):
            self.assertIn(usage, tv)


class PrivateFileTests(unittest.TestCase):
    def test_write_private_is_owner_only_even_over_an_existing_file(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = pathlib.Path(tmp) / "conf" / "key"
            path.parent.mkdir(mode=0o755)
            path.write_text("old")
            path.chmod(0o644)
            tvcommon.write_private(path, "secret")
            self.assertEqual(path.read_text(), "secret")
            self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)
            self.assertEqual(stat.S_IMODE(path.parent.stat().st_mode), 0o700)


class LgtvSsapTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        conf = pathlib.Path(self.tmp.name) / "beam"
        self.patches = [mock.patch.object(lgtv_mod, "KEYFILE", conf / "lg-client-key"),
                        mock.patch.object(tvcommon, "config_dir", lambda: conf),
                        mock.patch.dict(os.environ)]   # an LGTV_HOST from outside picks another key file
        for p in self.patches:
            p.start()
        os.environ.pop("LGTV_HOST", None)
        self.keyfile = conf / "lg-client-key"

    def tearDown(self):
        for p in self.patches:
            p.stop()
        self.tmp.cleanup()

    def tv(self, replies):
        tv = lgtv_mod.TV(host="192.0.2.20")
        tv.ws = FakeWebSocket(replies)
        return tv

    def test_first_pairing_saves_the_key_owner_only(self):
        tv = self.tv([{"type": "response", "payload": {"pairingType": "PROMPT"}},
                      {"type": "registered", "payload": {"client-key": "abc123"}}])
        with mock.patch("sys.stderr"):
            asyncio.run(tv._register())
        sent = json.loads(tv.ws.sent[0])
        self.assertEqual(sent["type"], "register")
        self.assertNotIn("client-key", sent["payload"])
        self.assertEqual(self.keyfile.read_text(), "abc123")
        self.assertEqual(stat.S_IMODE(self.keyfile.stat().st_mode), 0o600)

    def test_pairing_under_another_lgtv_host_keeps_the_configured_key(self):
        tvcommon.write_private(self.keyfile, "configured-key\n")
        other = self.keyfile.parent / "override-10.0.0.9.lg-client-key"
        with mock.patch.object(lgtv_mod, "load_conf", return_value={"host": "10.0.0.2"}), \
                mock.patch.dict(os.environ, {"LGTV_HOST": "10.0.0.9"}), mock.patch("sys.stderr"):
            tv = self.tv([{"type": "response", "payload": {"pairingType": "PROMPT"}},
                          {"type": "registered", "payload": {"client-key": "other-key"}}])
            asyncio.run(tv._register())
            self.assertNotIn("client-key", json.loads(tv.ws.sent[0])["payload"])
            self.assertEqual(self.keyfile.read_text(), "configured-key\n")
            self.assertEqual(other.read_text(), "other-key")
            self.assertEqual(stat.S_IMODE(other.stat().st_mode), 0o600)
            # Next time that TV is asked with its own key
            tv = self.tv([{"type": "registered", "payload": {"client-key": "other-key"}}])
            asyncio.run(tv._register())
            self.assertEqual(json.loads(tv.ws.sent[0])["payload"]["client-key"], "other-key")
        with mock.patch.object(lgtv_mod, "load_conf", return_value={"host": "10.0.0.2"}), \
                mock.patch.dict(os.environ, {"LGTV_HOST": "10.0.0.2"}):
            self.assertEqual(lgtv_mod.key_file(), self.keyfile)  # the configured TV's own address
        with mock.patch.object(lgtv_mod, "load_conf", return_value={}), \
                mock.patch.dict(os.environ, {"LGTV_HOST": "fe80::1%en0/../x"}):
            self.assertEqual(lgtv_mod.key_file().parent, self.keyfile.parent)

    def test_tv_paired_through_lgtv_host_keeps_its_key_once_configured(self):
        other = self.keyfile.parent / "override-10.0.0.9.lg-client-key"
        tvcommon.write_private(other, "other-key")
        old = time.time() - lgtv_mod.KEY_FRESH - 60   # last taken by the TV long ago
        os.utime(other, (old, old))
        with mock.patch.object(lgtv_mod, "load_conf", return_value={"host": "10.0.0.9"}), \
                mock.patch.dict(os.environ, {"LGTV_HOST": ""}):
            self.assertEqual(lgtv_mod.key_file(), self.keyfile)
            self.assertFalse(lgtv_mod.key_recently_taken())   # moving it isn't the TV taking it
        self.assertEqual(self.keyfile.read_text(), "other-key")
        self.assertAlmostEqual(self.keyfile.stat().st_mtime, old, delta=1)
        self.assertEqual(stat.S_IMODE(self.keyfile.stat().st_mode), 0o600)
        self.assertFalse(other.exists())  # moved, so a key removed later isn't brought back
        tvcommon.write_private(other, "stale")  # the configured key, once there, wins
        with mock.patch.object(lgtv_mod, "load_conf", return_value={"host": "10.0.0.9"}), \
                mock.patch.dict(os.environ, {"LGTV_HOST": ""}):
            lgtv_mod.key_file()
        self.assertEqual(self.keyfile.read_text(), "other-key")

    def test_register_sends_saved_key(self):
        tvcommon.write_private(self.keyfile, "saved-key\n")
        tv = self.tv([{"type": "registered", "payload": {"client-key": "saved-key"}}])
        asyncio.run(tv._register())
        self.assertEqual(json.loads(tv.ws.sent[0])["payload"]["client-key"], "saved-key")

    def test_refused_pairing_exits(self):
        tv = self.tv([{"type": "error", "error": "403 cancelled"}])
        with self.assertRaises(SystemExit) as cm:
            asyncio.run(tv._register())
        self.assertIn("pairing refused", str(cm.exception.code))

    def test_call_skips_other_messages_and_returns_its_payload(self):
        def reply(sent):
            mid = json.loads(sent[-1])["id"]
            return json.dumps({"type": "response", "id": mid, "payload": {"returnValue": True, "volume": 12}})
        tv = self.tv([{"type": "response", "id": "kbdcheck", "payload": {}}, reply])
        out = asyncio.run(tv.call("ssap://audio/getVolume"))
        self.assertEqual(out["volume"], 12)
        self.assertEqual(json.loads(tv.ws.sent[0])["uri"], "ssap://audio/getVolume")
        self.assertNotIn("payload", json.loads(tv.ws.sent[0]))

    def test_call_raises_on_error_and_call_any_falls_through(self):
        def answer(ok):
            def reply(sent):
                mid = json.loads(sent[-1])["id"]
                return json.dumps({"type": "response", "id": mid, "payload": {"returnValue": ok, "errorText": "no such"}})
            return reply
        tv = self.tv([answer(False), answer(True)])
        out = asyncio.run(tv.call_any(["ssap://old/uri", "ssap://new/uri"]))
        self.assertTrue(out["returnValue"])
        self.assertEqual([json.loads(s)["uri"] for s in tv.ws.sent], ["ssap://old/uri", "ssap://new/uri"])
        with self.assertRaises(RuntimeError):
            asyncio.run(self.tv([answer(False)]).call("ssap://x"))


    def answers(self, *payloads):
        """Replies, in order, to the requests the code sends next."""
        def answer(payload):
            def reply(sent):
                return json.dumps({"type": "response", "id": json.loads(sent[-1])["id"], "payload": payload})
            return reply
        return self.tv([answer(p) for p in payloads])

    APPS = {"returnValue": True, "launchPoints": [{"id": "netflix", "title": "Netflix"},
                                                  {"id": "amazon", "title": "Prime Video"}]}

    def test_app_with_only_launch_options_names_no_app(self):
        tv = self.answers(self.APPS, {"returnValue": True})
        with self.assertRaises(SystemExit) as cm:
            asyncio.run(lgtv_mod.cmd_app(tv, ["--params", "{}"]))
        self.assertIn("usage: lgtv app", str(cm.exception.code))
        self.assertEqual(tv.ws.sent, [])  # nothing launched, not even the app list asked for
        with self.assertRaises(SystemExit):
            asyncio.run(lgtv_mod.find_app(self.answers(self.APPS), ["  "]))

    def test_close_reports_the_tv_refusing(self):
        on_screen = {"returnValue": True, "appId": "netflix"}
        tv = self.answers(self.APPS, on_screen, {"returnValue": False, "errorText": "app is not running"})
        out = io.StringIO()
        with contextlib.redirect_stdout(out), self.assertRaises(RuntimeError) as cm:
            asyncio.run(lgtv_mod.cmd_close(tv, ["netflix"]))
        self.assertIn("not running", str(cm.exception))
        self.assertNotIn("closed", out.getvalue())
        tv = self.answers(self.APPS, on_screen, {"returnValue": True})
        with contextlib.redirect_stdout(out):
            asyncio.run(lgtv_mod.cmd_close(tv, ["netflix"]))
        self.assertEqual(json.loads(tv.ws.sent[-1])["payload"], {"id": "netflix"})
        self.assertIn("closed Netflix", out.getvalue())
    def test_an_input_plugged_in_counts_as_connected(self):
        # As a real LG reported the input being watched (#92): connected: false, hdmiPlugIn: true
        tv = self.answers({"returnValue": True, "devices": [
            {"id": "HDMI_1", "label": "Game Console", "connected": False, "hdmiPlugIn": True, "subCount": 1},
            {"id": "HDMI_2", "label": "PC", "connected": True, "hdmiPlugIn": True},
            {"id": "HDMI_3", "label": "HDMI 3", "connected": False, "hdmiPlugIn": False},
            {"id": "AV_1", "label": "AV", "connected": False}]})
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            asyncio.run(lgtv_mod.cmd_input(tv, []))
        lines = dict(line.split(None, 1) for line in out.getvalue().splitlines())
        self.assertEqual(lines["HDMI_1"], "Game Console")
        self.assertEqual(lines["HDMI_2"], "PC")
        self.assertIn("(nothing connected)", lines["HDMI_3"])
        self.assertIn("(nothing connected)", lines["AV_1"])


class FakeLgTv(socketserver.ThreadingTCPServer):
    """An LG TV on 127.0.0.1 for lgtv's whole path: connect, register, commands. It speaks
    SSAP as JSON lines after a one-line handshake, through the stand-in websockets module
    below. drop: how many handshakes to swallow without a word, as the real TV now and
    then does. refuse: app ids whose launch fails. silent: methods (the URI's last part) it
    never answers."""

    daemon_threads = allow_reuse_address = True

    def __init__(self, fg="com.webos.app.hdmi1", drop=0, refuse=(), silent=()):
        self.fg, self.drop, self.refuse, self.silent = fg, drop, set(refuse), set(silent)
        self.lock, self.connections, self.dropped_closed = threading.Lock(), 0, threading.Event()
        self.apps = [{"id": "netflix", "title": "Netflix"}, {"id": "youtube.leanback.v4", "title": "YouTube"}]
        super().__init__(("127.0.0.1", 0), self.Handler)
        threading.Thread(target=self.serve_forever, daemon=True).start()

    def stop(self):
        self.shutdown()
        self.server_close()

    def answer(self, msg):
        uri, payload = msg.get("uri", ""), msg.get("payload") or {}
        if msg.get("type") == "register":
            return {"type": "registered", "id": msg["id"], "payload": {"client-key": "key"}}
        ok = {"returnValue": True}
        if uri.rsplit("/", 1)[-1] in self.silent:
            return None
        if uri.endswith("/getForegroundAppInfo"):
            ok["appId"] = self.fg
        elif uri.endswith("/listLaunchPoints"):
            ok["launchPoints"] = self.apps
        elif uri.endswith("system.launcher/launch"):
            if payload["id"] in self.refuse:
                return {"type": "error", "id": msg["id"], "error": "404 no such app", "payload": {}}
            self.fg = ok["id"] = payload["id"]
        elif uri.endswith("system.launcher/open"):
            self.fg = ok["id"] = "com.webos.app.browser"
        elif uri.endswith("system.launcher/close"):
            if payload["id"] == self.fg:
                self.fg = "com.webos.app.home"   # as a real one does: Home, not what was on
        else:
            return {"type": "error", "id": msg["id"], "error": "404 no such service or method", "payload": {}}
        return {"type": "response", "id": msg["id"], "payload": ok}

    class Handler(socketserver.StreamRequestHandler):
        def handle(self):
            tv = self.server
            if self.rfile.readline() != b"HELLO\n":
                return
            with tv.lock:
                tv.connections += 1
                drop, tv.drop = tv.drop > 0, max(tv.drop - 1, 0)
            if drop:   # say nothing; wait for the client to give up on this one
                while self.rfile.read(1):
                    pass
                tv.dropped_closed.set()
                return
            self.wfile.write(b"OK\n")
            for line in self.rfile:
                resp = tv.answer(json.loads(line))
                if resp is not None:
                    self.wfile.write(json.dumps(resp).encode() + b"\n")


class FakeWebsockets(types.ModuleType):
    """`import websockets` for lgtv: connect() opens a TCP connection to a FakeLgTv's port
    (whatever the URL says) and does its handshake within open_timeout."""

    def __init__(self, port):
        super().__init__("websockets")
        self.port, self.calls = port, []

    async def connect(self, url, ssl=None, open_timeout=10, max_size=2 ** 20):
        self.calls.append({"url": url, "ssl": ssl, "open_timeout": open_timeout, "max_size": max_size})
        reader, writer = await asyncio.open_connection("127.0.0.1", self.port)
        try:
            writer.write(b"HELLO\n")
            async with asyncio.timeout(open_timeout):
                if await reader.readline() != b"OK\n":
                    raise EOFError("handshake cut short")
        except BaseException:
            writer.close()
            raise
        return self.Conn(reader, writer)

    class Conn:
        def __init__(self, reader, writer):
            self.reader, self.writer = reader, writer

        async def send(self, data):
            self.writer.write(data.encode() + b"\n")

        async def recv(self):
            line = await self.reader.readline()
            if not line:
                raise ConnectionError("TV went away")
            return line.decode()

        async def close(self):
            self.writer.close()


class LgtvConnectTests(unittest.TestCase):
    """lgtv against a FakeLgTv on 127.0.0.1: the connection race, timings, and close."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        root = pathlib.Path(self.tmp.name)
        self.patches = [mock.patch.object(lgtv_mod, "KEYFILE", root / "keys" / "lg-client-key"),
                        mock.patch.object(tvcommon, "config_dir", lambda: root / "config"),
                        mock.patch.object(tvcommon, "state_dir", lambda: root / "state"),
                        mock.patch.object(lgtv_mod, "tv_host", return_value="127.0.0.1"),
                        mock.patch.object(lgtv_mod, "remember"),
                        mock.patch.dict(os.environ, {"LGTV_HOST": "", "LGTV_DEBUG": ""})]
        for p in self.patches:
            p.start()
        self.state = root / "state" / "lg-previous.json"

    def tearDown(self):
        for p in reversed(self.patches):
            p.stop()
        self.tmp.cleanup()

    def tv(self, **kw):
        tv = FakeLgTv(**kw)
        self.addCleanup(tv.stop)
        return tv

    def lgtv(self, tv_or_port, *argv):
        """Run `lgtv argv...` to the end; (stdout, stderr, seconds). SystemExit propagates."""
        port = tv_or_port if isinstance(tv_or_port, int) else tv_or_port.server_address[1]
        self.ws = FakeWebsockets(port)
        out, err = io.StringIO(), io.StringIO()
        start = time.monotonic()
        with mock.patch.dict(sys.modules, {"websockets": self.ws}), \
                contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            try:
                asyncio.run(lgtv_mod.run(argv[0], list(argv[1:])))
            finally:
                self.err = err.getvalue()
        return out.getvalue(), err.getvalue(), time.monotonic() - start

    def test_a_dropped_handshake_costs_the_stagger_not_a_timeout(self):
        tv = self.tv(drop=1)
        with mock.patch.dict(os.environ, {"LGTV_DEBUG": "1"}):
            out, err, secs = self.lgtv(tv, "foreground")
        self.assertEqual(out.strip(), "com.webos.app.hdmi1")
        self.assertLess(secs, 3)            # was 6 s and more: a full open_timeout, then a retry
        self.assertGreater(secs, 1.2)       # the second attempt waited its turn
        self.assertEqual(tv.connections, 2)
        self.assertIn("connect", err)
        self.assertIn("(attempt 2 of 2 won)", err)
        self.assertRegex(err, r"register [\d.]+s, command [\d.]+s, total [\d.]+s")
        self.assertTrue(tv.dropped_closed.wait(2))   # the stalled attempt is let go, not left open
        call = self.ws.calls[0]                         # what the connection asks for is as before
        self.assertEqual((call["url"], call["max_size"]), ("wss://127.0.0.1:3001", None))
        self.assertIsInstance(call["ssl"], ssl.SSLContext)
        self.assertLessEqual(call["open_timeout"], 14)

    def test_a_quick_tv_needs_one_attempt_and_no_debug_line_by_default(self):
        tv = self.tv()
        out, err, secs = self.lgtv(tv, "foreground")
        self.assertEqual(out.strip(), "com.webos.app.hdmi1")
        self.assertLess(secs, 1)
        self.assertEqual((tv.connections, err), (1, ""))

    def test_a_refused_connection_fails_at_once(self):
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]   # closed when the block ends: nothing listens there
        with self.assertRaises(SystemExit) as cm:
            _, _, secs = self.lgtv(port, "foreground")
        self.assertIn("not reachable", str(cm.exception.code))
        self.assertIn("lgtv on", str(cm.exception.code))
        self.assertEqual(len(self.ws.calls), 1)   # no second attempt for a refusal

    def test_close_goes_back_to_what_the_app_opened_over(self):
        tv = self.tv(fg="com.webos.app.hdmi1")
        self.assertIn("launched Netflix", self.lgtv(tv, "app", "netflix")[0])
        self.assertEqual(tv.fg, "netflix")
        self.assertEqual(stat.S_IMODE(self.state.stat().st_mode), 0o600)
        out, err, _ = self.lgtv(tv, "close", "netflix")
        self.assertEqual(out.splitlines(), ["closed Netflix", "back to HDMI 1"])
        self.assertEqual((tv.fg, err), ("com.webos.app.hdmi1", ""))
        self.assertEqual(json.loads(self.state.read_text()), {})   # used up
        # closed again, with nothing noted now: the TV stays on Home
        tv.fg = "netflix"
        self.assertEqual(self.lgtv(tv, "close", "netflix")[0].splitlines(), ["closed Netflix"])
        self.assertEqual(tv.fg, "com.webos.app.home")

    def test_close_with_no_record_leaves_the_tv_at_home(self):
        tv = self.tv(fg="netflix")
        out, err, _ = self.lgtv(tv, "close", "netflix")
        self.assertEqual((out.splitlines(), err), (["closed Netflix"], ""))
        self.assertEqual(tv.fg, "com.webos.app.home")

    def test_close_home_flag_and_stale_or_mangled_records_go_home(self):
        tv = self.tv(fg="com.webos.app.hdmi2")
        self.lgtv(tv, "app", "netflix")
        self.assertEqual(self.lgtv(tv, "close", "--home", "netflix")[0].splitlines(), ["closed Netflix"])
        self.assertEqual(tv.fg, "com.webos.app.home")
        tv.fg = "netflix"   # a record from yesterday is stale
        self.state.write_text(json.dumps({"lg": {"netflix": {"prev": "com.webos.app.hdmi2", "at": time.time() - 86400}}}))
        self.assertEqual(self.lgtv(tv, "close", "netflix")[0].splitlines(), ["closed Netflix"])
        self.assertEqual(tv.fg, "com.webos.app.home")
        tv.fg = "netflix"
        self.state.write_text("{not json")
        self.assertEqual(self.lgtv(tv, "close", "netflix")[0].splitlines(), ["closed Netflix"])
        self.state.write_text(json.dumps({"lg": {"netflix": "hdmi2", "x": {"prev": 3}}}))
        tv.fg = "netflix"
        self.assertEqual(self.lgtv(tv, "close", "netflix")[0].splitlines(), ["closed Netflix"])

    def test_a_failed_return_still_reports_the_close_with_a_note(self):
        tv = self.tv(fg="com.webos.app.hdmi1", refuse={"com.webos.app.hdmi1"})
        self.lgtv(tv, "app", "netflix")
        out, err, _ = self.lgtv(tv, "close", "netflix")   # no SystemExit: exit status 0
        self.assertEqual(out.splitlines(), ["closed Netflix"])
        self.assertIn("couldn't go back to HDMI 1", err)
        self.assertEqual(tv.fg, "com.webos.app.home")

    def test_closing_an_app_in_the_background_changes_nothing_on_screen(self):
        tv = self.tv(fg="com.webos.app.hdmi1")
        self.lgtv(tv, "app", "youtube")          # YouTube over HDMI 1
        self.lgtv(tv, "app", "netflix")          # then Netflix over YouTube
        self.lgtv(tv, "close", "youtube")        # YouTube, behind Netflix, closes
        self.assertEqual(tv.fg, "netflix")
        self.assertEqual(self.lgtv(tv, "close", "netflix")[0].splitlines(), ["closed Netflix", "back to HDMI 1"])
        self.assertEqual(tv.fg, "com.webos.app.hdmi1")

    def test_a_launch_over_an_unknown_screen_drops_the_older_record(self):
        tv = self.tv(fg="com.webos.app.hdmi1")
        self.lgtv(tv, "app", "netflix")          # Netflix over HDMI 1: noted
        tv.fg = "com.webos.app.hdmi2"            # the viewer switches to HDMI 2 by hand
        tv.silent = {"getForegroundAppInfo"}     # and this time the TV won't say what's on
        self.lgtv(tv, "app", "netflix")
        self.assertEqual(json.loads(self.state.read_text()), {})   # HDMI 1 is stale: forgotten
        tv.silent = set()
        self.assertEqual(self.lgtv(tv, "close", "netflix")[0].splitlines(), ["closed Netflix"])
        self.assertEqual(tv.fg, "com.webos.app.home")

    def test_relaunching_the_app_on_screen_keeps_its_record(self):
        lgtv_mod.note_launch("netflix", "com.webos.app.hdmi1")
        lgtv_mod.note_launch("netflix", "netflix")
        self.assertEqual(lgtv_mod.take_previous("netflix"), "com.webos.app.hdmi1")
        lgtv_mod.note_launch("netflix", "")      # nothing noted and nothing to forget
        self.assertEqual(json.loads(self.state.read_text()), {})

    def test_a_tv_that_wont_say_whats_on_still_gets_the_command(self):
        tv = self.tv(fg="com.webos.app.hdmi1", silent={"getForegroundAppInfo"})
        out, _, secs = self.lgtv(tv, "app", "netflix")
        self.assertEqual((out.strip(), tv.fg), ("launched Netflix", "netflix"))
        self.assertLess(secs, 4)   # the side question gives up after 2 s, not 15
        out, _, secs = self.lgtv(tv, "close", "netflix")
        self.assertEqual(out.splitlines(), ["closed Netflix"])
        self.assertLess(secs, 4)

    def test_overlapping_commands_dont_lose_each_others_records(self):
        done = threading.Event()

        def other_command():
            lgtv_mod.note_launch("netflix", "com.webos.app.hdmi2")
            done.set()

        with lgtv_mod.previous_locked():   # one command is mid-way through its update
            t = threading.Thread(target=other_command)
            t.start()
            self.assertFalse(done.wait(0.3))   # the other waits its turn
            data, mine = lgtv_mod.load_previous()
            mine["youtube.leanback.v4"] = {"prev": "com.webos.app.hdmi1", "at": int(time.time())}
            lgtv_mod.save_previous(data, mine)
        t.join(5)
        self.assertEqual(set(json.loads(self.state.read_text())["lg"]), {"netflix", "youtube.leanback.v4"})
        self.assertEqual(lgtv_mod.take_previous("netflix"), "com.webos.app.hdmi2")

    def test_peek_foreground_keeps_to_its_limit_when_closing_stalls(self):
        aborted = []

        class StuckWs:
            transport = types.SimpleNamespace(abort=lambda: aborted.append(1))

            async def close(self):
                await asyncio.sleep(30)   # a TLS shutdown the TV never answers

        async def connect(tv, deadline=14.0):
            tv.ws = StuckWs()

        async def register(tv, quiet=False):
            await asyncio.sleep(30)       # and it doesn't answer the pairing either

        tvcommon.write_private(lgtv_mod.KEYFILE, "key")   # a fresh key, so it does connect
        start = time.monotonic()
        with mock.patch.object(lgtv_mod.TV, "connect", connect), \
                mock.patch.object(lgtv_mod.TV, "_register", register):
            self.assertEqual(asyncio.run(lgtv_mod.peek_foreground("127.0.0.1", wait=0.3)), "")
        self.assertLess(time.monotonic() - start, 1.5)
        self.assertEqual(aborted, [1])

    def test_peek_foreground_never_connects_without_a_fresh_key(self):
        connects = []

        async def connect(tv, deadline=14.0):
            connects.append(1)
            raise AssertionError("should not connect")

        with mock.patch.object(lgtv_mod.TV, "connect", connect):
            lgtv_mod.KEYFILE.unlink(missing_ok=True)
            self.assertEqual(asyncio.run(lgtv_mod.peek_foreground("127.0.0.1")), "")   # not paired
            tvcommon.write_private(lgtv_mod.KEYFILE, "key")
            old = time.time() - lgtv_mod.KEY_FRESH - 60
            os.utime(lgtv_mod.KEYFILE, (old, old))
            self.assertEqual(asyncio.run(lgtv_mod.peek_foreground("127.0.0.1")), "")   # key not used lately
        self.assertEqual(connects, [])

    def test_each_tv_has_its_own_records(self):
        tv = self.tv(fg="com.webos.app.hdmi1")
        self.lgtv(tv, "app", "netflix")
        with mock.patch.dict(os.environ, {"LGTV_HOST": "192.0.2.7"}):
            tv.fg = "netflix"
            self.assertEqual(self.lgtv(tv, "close", "netflix")[0].splitlines(), ["closed Netflix"])
        self.assertEqual(list(json.loads(self.state.read_text())), ["lg"])


    def test_open_and_youtube_note_what_was_on_too(self):
        tv = self.tv(fg="com.webos.app.hdmi3")
        self.lgtv(tv, "open", "https://example.com/")
        self.assertEqual(self.lgtv(tv, "close", "com.webos.app.browser")[0].splitlines(),
                         ["closed com.webos.app.browser", "back to HDMI 3"])
        # lgtv youtube goes through DIAL; it asks what's on screen quietly beforehand
        self.ws = FakeWebsockets(tv.server_address[1])
        lgtv_mod.KEYFILE.unlink()   # saved by the runs above
        with mock.patch.dict(sys.modules, {"websockets": self.ws}):
            self.assertEqual(asyncio.run(lgtv_mod.peek_foreground("127.0.0.1")), "")   # not paired: no prompt
            tvcommon.write_private(lgtv_mod.KEYFILE, "key")
            self.assertEqual(asyncio.run(lgtv_mod.peek_foreground("127.0.0.1")), "com.webos.app.hdmi3")
        with mock.patch.object(lgtv_mod, "dial_youtube"), mock.patch.object(lgtv_mod, "play_video"), \
                mock.patch.object(lgtv_mod, "peek_foreground", mock.AsyncMock(return_value="com.webos.app.hdmi3")):
            lgtv_mod.cmd_youtube(["dQw4w9WgXcQ"])
        tv.fg = "youtube.leanback.v4"
        self.assertEqual(self.lgtv(tv, "close", "youtube")[0].splitlines(), ["closed YouTube", "back to HDMI 3"])


class StaggeredConnectTests(unittest.TestCase):
    def test_both_opening_keeps_the_first_and_closes_the_other(self):
        closed, started = [], []

        async def open_one(timeout):
            n = len(started) + 1
            started.append(n)
            await asyncio.sleep(0.2 if n == 1 else 0.05)
            return f"conn{n}"

        async def close_one(conn):
            closed.append(conn)

        async def main():
            info = {}
            conn = await tvcommon.staggered_connect(open_one, close_one, stagger=0.1, deadline=2, info=info)
            return conn, info

        conn, info = asyncio.run(main())
        self.assertEqual((conn, info["won"], info["attempts"]), ("conn2", 2, 2))
        self.assertEqual(closed, [])   # the first was still opening: cancelled, nothing to close

        # Both open together: the first wins the tie and the second is closed, not leaked
        async def tie():
            ready = asyncio.Event()

            async def opened(timeout):
                n = len(started) + 1
                started.append(n)
                if n == 1:
                    await ready.wait()
                else:
                    ready.set()
                return f"c{n}"
            return await tvcommon.staggered_connect(opened, close_one, stagger=0.0, deadline=2)

        async def tie_then_idle():
            conn = await tie()
            await asyncio.sleep(0.05)   # the loser is closed in the background
            return conn

        started.clear()
        self.assertEqual(asyncio.run(tie_then_idle()), "c1")
        self.assertEqual(closed, ["c2"])

    def test_a_loser_slow_to_close_doesnt_hold_up_the_winner(self):
        started, closing = [], []

        async def opened(timeout):
            started.append(1)
            return f"c{len(started)}"

        async def slow_close(conn):
            closing.append(conn)
            await asyncio.sleep(30)   # the TV never answers the close

        async def main():
            ready = asyncio.Event()

            async def open_one(timeout):
                conn = await opened(timeout)
                if conn == "c1":
                    await ready.wait()
                else:
                    ready.set()
                return conn
            t0 = time.monotonic()
            conn = await tvcommon.staggered_connect(open_one, slow_close, stagger=0.0, deadline=2)
            secs = time.monotonic() - t0
            await asyncio.sleep(0.05)
            return conn, secs

        conn, secs = asyncio.run(main())
        self.assertEqual(conn, "c1")
        self.assertLess(secs, 0.3)
        self.assertEqual(closing, ["c2"])

    def test_a_loser_slow_to_clean_up_doesnt_hold_up_the_winner(self):
        started = []

        async def open_one(timeout):
            started.append(1)
            if len(started) == 2:
                return "conn2"
            try:
                await asyncio.sleep(30)
            except asyncio.CancelledError:
                await asyncio.sleep(30)   # a cleanup that takes its time, until cancelled again
                raise

        async def main():
            return await tvcommon.staggered_connect(open_one, None, stagger=0.05, deadline=5)

        start = time.monotonic()
        self.assertEqual(asyncio.run(main()), "conn2")
        self.assertLess(time.monotonic() - start, 1.5)

    def test_gives_up_at_the_deadline_and_a_quick_failure_retries_at_once(self):
        async def never(timeout):
            await asyncio.sleep(timeout + 5)

        async def main():
            return await tvcommon.staggered_connect(never, None, stagger=0.05, deadline=0.3)

        start = time.monotonic()
        with self.assertRaises(TimeoutError):
            asyncio.run(main())
        self.assertLess(time.monotonic() - start, 1)

        tries = []

        async def reset_then_ok(timeout):
            tries.append(time.monotonic())
            if len(tries) == 1:
                raise ConnectionResetError("dropped mid-handshake")
            return "ok"

        async def main2():
            return await tvcommon.staggered_connect(reset_then_ok, None, stagger=5, deadline=10)

        start = time.monotonic()
        self.assertEqual(asyncio.run(main2()), "ok")
        self.assertLess(time.monotonic() - start, 1)   # didn't wait out the stagger

    def test_retry_worth_it(self):
        self.assertFalse(tvcommon.retry_worth_it(ConnectionRefusedError(111, "refused")))
        self.assertFalse(tvcommon.retry_worth_it(OSError(113, "No route to host")))
        for e in (TimeoutError(), ConnectionResetError(), ssl.SSLError(), EOFError(), OSError("timed out")):
            self.assertTrue(tvcommon.retry_worth_it(e), e)


class LgtvHostTests(unittest.TestCase):
    """tv_host: the saved TV first; LGwebOSTV.local only if it's the same TV (by MAC)."""

    def host(self, conf, found, macs=None, avahi=True):
        out = subprocess.CompletedProcess([], 0, stdout=f"LGwebOSTV.local\t{found}\n" if found else "")
        # Every lookup below is mocked, so discovery may be on (BEAM_NO_DISCOVERY=0) here
        with mock.patch.dict(os.environ, {"LGTV_HOST": "", "BEAM_NO_DISCOVERY": "0"}), \
                mock.patch.object(lgtv_mod, "load_conf", return_value=conf), \
                mock.patch.object(lgtv_mod.socket, "create_connection", side_effect=OSError("asleep")), \
                mock.patch.object(lgtv_mod.shutil, "which", return_value="/usr/bin/avahi-resolve" if avahi else None), \
                mock.patch.object(lgtv_mod.subprocess, "run", return_value=out) as run, \
                mock.patch.object(lgtv_mod.socket, "getaddrinfo",
                                  return_value=[(socket.AF_INET, 1, 6, "", (found, 3001))]) as gai, \
                mock.patch.object(tvcommon, "mac_for", side_effect=lambda h: (macs or {}).get(h)):
            return lgtv_mod.tv_host(), run, gai

    def test_another_lg_tv_on_mdns_keeps_the_saved_one(self):
        conf = {"host": "10.0.0.2", "mac": "aa:bb:cc:dd:ee:ff"}
        host, _, _ = self.host(conf, "10.0.0.9", {"10.0.0.9": "11:22:33:44:55:66"})
        self.assertEqual(host, "10.0.0.2")

    def test_same_tv_at_a_new_address_is_followed(self):
        conf = {"host": "10.0.0.2", "mac": "AA:BB:CC:DD:EE:FF"}
        host, _, _ = self.host(conf, "10.0.0.7", {"10.0.0.7": "aa:bb:cc:dd:ee:ff"})
        self.assertEqual(host, "10.0.0.7")

    def test_mac_compared_whatever_its_separators(self):
        conf = {"host": "10.0.0.2", "mac": "AA-BB-CC-DD-EE-FF"}
        host, _, _ = self.host(conf, "10.0.0.7", {"10.0.0.7": "aa:bb:cc:dd:ee:ff"})
        self.assertEqual(host, "10.0.0.7")
        host, _, _ = self.host(conf, "10.0.0.7", {"10.0.0.7": "aa:bb:cc:dd:ee:00"})
        self.assertEqual(host, "10.0.0.2")

    def test_saved_host_without_a_mac_is_kept(self):
        host, _, _ = self.host({"host": "10.0.0.2"}, "10.0.0.9", {"10.0.0.9": "11:22:33:44:55:66"})
        self.assertEqual(host, "10.0.0.2")

    def test_nothing_saved_takes_mdns(self):
        host, _, _ = self.host({}, "10.0.0.9")
        self.assertEqual(host, "10.0.0.9")
        with self.assertRaises(SystemExit):
            self.host({}, None)

    def test_with_discovery_off_nothing_is_looked_up(self):
        out = subprocess.CompletedProcess([], 0, stdout="LGwebOSTV.local\t10.0.0.9\n")
        with mock.patch.dict(os.environ, {"LGTV_HOST": "", "BEAM_NO_DISCOVERY": "1"}), \
                mock.patch.object(lgtv_mod, "load_conf", return_value={}), \
                mock.patch.object(lgtv_mod.shutil, "which", return_value="/usr/bin/avahi-resolve"), \
                mock.patch.object(lgtv_mod.subprocess, "run", return_value=out) as run, \
                mock.patch.object(lgtv_mod.socket, "getaddrinfo") as gai, mock.patch("sys.stderr"):
            with self.assertRaises(SystemExit) as cm:
                lgtv_mod.tv_host()
        self.assertIn("can't find the TV (LGwebOSTV.local); set LGTV_HOST", str(cm.exception.code))
        run.assert_not_called()
        gai.assert_not_called()

    def test_without_avahi_the_system_resolver_is_asked(self):
        host, run, gai = self.host({}, "10.0.0.9", avahi=False)
        self.assertEqual(host, "10.0.0.9")
        run.assert_not_called()
        self.assertEqual(gai.call_args.args[:3], ("LGwebOSTV.local", 3001, socket.AF_INET))
        conf = {"host": "10.0.0.2", "mac": "aa:bb:cc:dd:ee:ff"}
        host, _, _ = self.host(conf, "10.0.0.9", {"10.0.0.9": "11:22:33:44:55:66"}, avahi=False)
        self.assertEqual(host, "10.0.0.2")


    def test_lgtv_host_override_is_not_saved(self):
        with mock.patch.object(tvcommon, "save_tv_conf") as save, \
                mock.patch.object(tvcommon, "mac_for", return_value="aa:bb:cc:dd:ee:ff"):
            with mock.patch.dict(os.environ, {"LGTV_HOST": "10.0.0.9"}):
                self.assertTrue(lgtv_mod.host_overridden())
                self.assertEqual(lgtv_mod.tv_host(), "10.0.0.9")
                lgtv_mod.remember("10.0.0.9")
            save.assert_not_called()
            with mock.patch.dict(os.environ, {"LGTV_HOST": ""}):
                self.assertFalse(lgtv_mod.host_overridden())
                lgtv_mod.remember("10.0.0.2")
            save.assert_called_once_with("lg", host="10.0.0.2", mac="aa:bb:cc:dd:ee:ff")


    def test_lgtv_on_with_an_override_wakes_only_the_configured_tv(self):
        conf = {"host": "10.0.0.2", "mac": "aa:bb:cc:dd:ee:ff"}
        with mock.patch.object(lgtv_mod, "load_conf", return_value=conf), \
                mock.patch.object(tvcommon, "send_wol") as wol, mock.patch("sys.stdout"):
            with mock.patch.dict(os.environ, {"LGTV_HOST": "10.0.0.9"}):
                with self.assertRaises(SystemExit) as cm:
                    lgtv_mod.cmd_on([])
            self.assertIn("MAC address of the TV at 10.0.0.9", str(cm.exception.code))
            wol.assert_not_called()
            with mock.patch.dict(os.environ, {"LGTV_HOST": "10.0.0.2"}):
                lgtv_mod.cmd_on([])
            wol.assert_called_once_with("aa:bb:cc:dd:ee:ff", "10.0.0.2")


class LgtvDevmodeTests(unittest.TestCase):
    def test_ssh_ignores_options_older_openssh_doesnt_know(self):
        with tempfile.TemporaryDirectory() as tmp:
            home = pathlib.Path(tmp)
            key = home / "tv_key"
            key.write_text("KEY")
            (home / ".webos" / "ose").mkdir(parents=True)
            (home / ".webos" / "ose" / "novacom-devices.json").write_text(
                json.dumps([{"host": "192.0.2.20", "privateKey": {"openSsh": str(key)}}]))
            done = subprocess.CompletedProcess([], 0, stdout="abcdef123456\n", stderr="")
            with mock.patch.object(lgtv_mod.pathlib.Path, "home", return_value=home), \
                    mock.patch.object(lgtv_mod, "DEVMODE_FILE", home / "token"), \
                    mock.patch.object(lgtv_mod, "load_conf", return_value={}), \
                    mock.patch.object(lgtv_mod.subprocess, "run", return_value=done) as run:
                self.assertEqual(lgtv_mod.fetch_devmode_token(), "abcdef123456")
        argv = run.call_args.args[0]
        opts = [argv[i + 1] for i, a in enumerate(argv) if a == "-o"]
        ignore = next(i for i, o in enumerate(opts) if o.startswith("IgnoreUnknown="))
        ignored = set(opts[ignore].split("=", 1)[1].split(","))
        for name in ("RequiredRSASize", "PubkeyAcceptedAlgorithms", "PubkeyAcceptedKeyTypes"):
            self.assertIn(name, ignored)
            self.assertGreater(next(i for i, o in enumerate(opts) if o.startswith(name + "=")), ignore)
        self.assertIn("PubkeyAcceptedKeyTypes=+ssh-rsa", opts)


class QueueWebSocket:
    """A TV websocket for `lgtv pipe`: yields what the test queues; None ends the connection."""

    def __init__(self):
        self.sent, self.q = [], asyncio.Queue()

    async def send(self, data):
        self.sent.append(data)

    def __aiter__(self):
        return self

    async def __anext__(self):
        msg = await self.q.get()
        if msg is None:
            raise StopAsyncIteration
        return json.dumps(msg)


class LgtvPipeTests(unittest.TestCase):
    class Sock:
        async def close(self):
            pass

    def pipe(self, drive):
        """Run cmd_pipe on a fake TV with stdin a pipe; drive(tv, stdin_fd) plays the test."""
        tv = mock.Mock(host="192.0.2.20")
        out = io.StringIO()

        async def buttons():
            return self.Sock()

        async def main():
            tv.ws, tv.buttons = QueueWebSocket(), buttons
            r, w = os.pipe()
            with os.fdopen(r, "rb", buffering=0) as stdin, mock.patch.object(lgtv_mod.sys, "stdin", stdin):
                task = asyncio.create_task(lgtv_mod.cmd_pipe(tv, []))
                try:
                    await drive(tv, w)
                    await asyncio.wait_for(task, 5)
                finally:
                    with contextlib.suppress(OSError):
                        os.close(w)

        with contextlib.redirect_stdout(out):
            try:
                asyncio.run(main())
            finally:
                self.out = [json.loads(line) for line in out.getvalue().splitlines()]

    def test_tv_dropping_while_stdin_is_idle_exits_non_zero(self):
        async def drive(tv, w):
            await asyncio.sleep(0.05)
            tv.ws.q.put_nowait(None)  # the TV goes away; nothing comes on stdin

        with self.assertRaises(SystemExit) as cm:
            self.pipe(drive)
        self.assertIn("lost the connection", str(cm.exception.code))
        self.assertTrue(self.out[0]["ready"])

    def test_closing_stdin_exits_cleanly(self):
        async def drive(tv, w):
            await asyncio.sleep(0.05)
            os.close(w)

        self.pipe(drive)

    def test_reply_after_its_call_gave_up_doesnt_kill_the_watcher(self):
        async def late_reply(call, sock, app, units, progress):
            tv = self.tv
            asked = asyncio.create_task(call("ssap://tv/getScreenshot"))
            await asyncio.sleep(0)  # it sends the request and waits for the reply
            mid = json.loads(tv.ws.sent[-1])["id"]
            tv.ws.q.put_nowait({"type": "response", "id": mid, "payload": {}})
            asked.cancel()  # gives up (its wait_for timed out) as the reply comes in
            with contextlib.suppress(asyncio.CancelledError):
                await asked
            return ""

        async def drive(tv, w):
            self.tv = tv
            tv.ws.q.put_nowait({"type": "response", "id": "fg", "payload": {"appId": "cdp-30"}})
            await asyncio.sleep(0.05)
            os.write(w, b"text a\n")
            await asyncio.sleep(0.6)
            tv.ws.q.put_nowait({"type": "response", "id": "fg", "payload": {"appId": "netflix"}})
            await asyncio.sleep(0.05)
            os.close(w)

        with mock.patch.object(lgtv_mod, "grid_type", late_reply):
            self.pipe(drive)
        self.assertIn({"app": "netflix", "grid": ""}, self.out)


class GridTests(unittest.TestCase):
    def test_grid_locate_finds_the_one_white_key(self):
        plex = lggrid.GRID_APPS["cdp-30"][1]
        g = plex["en"]
        hx, hy = g.xs[2], g.ys[1]  # "i", highlighted

        def pixels(x, y):
            return (240, 240, 240) if abs(x - hx) <= 16 and abs(y - hy) <= 16 else (30, 30, 30)
        self.assertEqual(lggrid.grid_locate(picture(400, 340, pixels), plex), ("en", (1, 2)))
        self.assertIsNone(lggrid.grid_locate(picture(400, 340, lambda x, y: (30, 30, 30)), plex))

    def test_field_changed_ignores_a_caret(self):
        box = (10, 0, 40, 10)
        blank = picture(50, 10, lambda x, y: (0, 0, 0))
        caret = picture(50, 10, lambda x, y: (255, 255, 255) if x == 20 else (0, 0, 0))
        letter = picture(50, 10, lambda x, y: (255, 255, 255) if 20 <= x < 26 else (0, 0, 0))
        self.assertFalse(lggrid.field_changed(blank, caret, box))
        self.assertTrue(lggrid.field_changed(blank, letter, box))
        outside = picture(50, 10, lambda x, y: (255, 255, 255) if x >= 40 else (0, 0, 0))
        self.assertFalse(lggrid.field_changed(blank, outside, box))

    def test_grid_units_fold_arabic_merge_deletes_and_spaces(self):
        units = lggrid.grid_units([("clear", None), ("text", "Ab أ"), ("del", 1), ("del", 2)])
        self.assertEqual(units, [("clear",), ("char", "a"), ("char", "b"), ("space",), ("char", "ا"), ("bksp", 3)])

    def test_grid_walk_between_letters_and_to_the_bottom_row(self):
        plex = lggrid.GRID_APPS["cdp-30"][1]["en"]
        keys, end, memo = lggrid.grid_walk(plex, (0, 0), None, plex.find("h"))
        self.assertEqual((keys, end, memo), (["DOWN", "RIGHT"], (1, 1), None))
        keys, end, memo = lggrid.grid_walk(plex, (1, 1), None, "clear")
        self.assertEqual(keys, ["DOWN"] * 4 + ["RIGHT"] * 3 + ["DOWN"])
        self.assertEqual((end, memo), ((plex.B, 4), 4))
        keys, end, _ = lggrid.grid_walk(plex, end, memo, plex.find("a"))
        self.assertEqual(keys, ["UP"] + ["UP"] * 5 + ["LEFT"] * 4)
        self.assertEqual(end, (0, 0))

    def test_right_to_left_layout_flips_arrows(self):
        shahid_ar = lggrid.GRID_APPS["net.mbc.shahid-lgapp"][1]["ar"]
        keys, _, _ = lggrid.grid_walk(shahid_ar, (0, 0), None, (0, 2))
        self.assertEqual(keys, ["LEFT", "LEFT"])


    class Sock:
        def __init__(self):
            self.sent = []

        async def send(self, msg):
            self.sent.append(msg.split("name:")[1].strip())

    def type_on(self, app, units, screens, located):
        """grid_type with screenshots and highlight finding faked: screens are what each
        screenshot gives (an exception is raised), located what grid_locate sees, in turn
        (the last one repeats). Returns the error, the presses and what's left to type."""
        sock, located = self.Sock(), list(located)

        async def shot(call):
            item = screens.pop(0) if screens else object()
            if isinstance(item, Exception):
                raise item
            return item

        def locate(img, layouts):
            return located.pop(0) if len(located) > 1 else located[0]

        real_sleep = asyncio.sleep

        async def no_wait(_):
            await real_sleep(0)

        with mock.patch.object(lggrid, "tv_screenshot", shot), mock.patch.object(lggrid, "grid_locate", locate), \
                mock.patch.object(lggrid, "field_changed", lambda a, b, box: True), \
                mock.patch.object(lggrid.asyncio, "sleep", no_wait):
            err = asyncio.run(lggrid.grid_type(None, sock, app, units))
        return err, sock.sent, units

    def test_a_letter_sent_but_not_seen_is_not_typed_again(self):
        # The screenshot after OK fails: the letter went out, so a retry mustn't send it again
        units = [("char", "a")]
        err, sent, left = self.type_on("cdp-30", units, [object(), OSError("timed out")], [("en", (0, 0))])
        self.assertIsNone(err)
        self.assertEqual(sent, ["ENTER"])
        self.assertEqual(left, [])
        # Deletes grouped into one unit go out once each, unwatched once seeing fails
        units = [("char", "a"), ("bksp", 3)]
        screens = [object(), object(), object(), KeyError("imageUri")]  # the last after the first delete
        err, sent, left = self.type_on("cdp-30", units, screens, [("en", (0, 0)), ("en", (6, 0))])
        self.assertIsNone(err)
        self.assertEqual(sent.count("ENTER"), 4)
        self.assertEqual(left, [])

    def test_a_dropped_alphabet_switch_leaves_the_letter_to_type(self):
        shahid = "net.mbc.shahid-lgapp"
        toggle = (len(lggrid.GRID_APPS[shahid][1]["en"].rows), 0)
        # The app never switches: the Arabic letter isn't typed on an English key
        units = [("char", "ا")]
        err, sent, left = self.type_on(shahid, units, [], [("en", toggle)])
        self.assertIn("didn't switch", err)
        self.assertEqual(left, [("char", "ا")])
        self.assertEqual(sent, ["ENTER"] * 4)  # only ever the toggle
        # It switches, late: the letter is typed once the screen shows the Arabic keys
        units = [("char", "ا")]
        err, sent, left = self.type_on(shahid, units, [], [("en", toggle), ("en", toggle), ("ar", (0, 0))])
        self.assertIsNone(err)
        self.assertEqual(left, [])
        self.assertEqual(sent, ["ENTER", "ENTER"])

class LoungeTests(unittest.TestCase):
    def test_lounge_events_joins_pieces_split_over_lines(self):
        lines = ["12\n", '[[0,["c","SID1"]],\n', '[1,["S","GS1"]]]\n', "30\n",
                 '[[2,["onStateChange",{"state":"1"}]]]\n']
        self.assertEqual(list(ytlounge.lounge_events(lines)),
                         [(0, "c", "SID1"), (1, "S", "GS1"), (2, "onStateChange", {"state": "1"})])

    def test_youtube_screen_raises_instead_of_exiting(self):
        with mock.patch.object(ytlounge, "dial_youtube", side_effect=OSError("down")):
            with self.assertRaises(ytlounge.YouTubeError):
                ytlounge.youtube_screen("192.0.2.30")

    def test_play_video_says_it_again_until_the_app_plays_it(self):
        # Asking "who's watching?", the app says nothing; then it plays another video;
        # only the video asked for, playing, ends the wait.
        def stream(*events):
            def lines():
                for n, name, data in events:
                    piece = json.dumps([[n, [name, data]]])
                    yield f"{len(piece)}\n".encode()
                    yield (piece + "\n").encode()
                raise TimeoutError  # a stream stays open; reading it times out
            r = mock.MagicMock()
            r.__enter__.return_value = lines()
            return r

        reads = [TimeoutError(),
                 stream((6, "nowPlaying", {"videoId": "otherVideo1", "state": "1"})),
                 stream((7, "nowPlaying", {"videoId": "C2Cq6MC0H5c", "state": "3"}),
                        (8, "onStateChange", {"state": "1"}))]
        said = []
        with mock.patch.object(ytlounge, "youtube_screen", return_value="screen"), \
                mock.patch.object(ytlounge, "lounge_bind", return_value=({}, [(5, "loungeStatus", {})])), \
                mock.patch.object(ytlounge, "lounge_send") as send, \
                mock.patch.object(ytlounge.urllib.request, "urlopen", side_effect=reads), \
                mock.patch.object(ytlounge, "RESEND", 0):
            ytlounge.play_video("192.0.2.30", "C2Cq6MC0H5c", wait=30, say=said.append)
        self.assertGreaterEqual(send.call_count, 2)
        self.assertTrue(all(c.args[3] == "setPlaylist" and c.kwargs["videoId"] == "C2Cq6MC0H5c"
                            for c in send.call_args_list))
        self.assertEqual({c.kwargs["currentTime"] for c in send.call_args_list}, {"0"})
        self.assertEqual(len(said), 1)
        self.assertIn("who's watching", said[0])

    def test_link_params_are_cleared_under_the_lock_and_read_once(self):
        class Link(ytlounge.YouTubeLink):
            """Records whether the lock is held when q is set; a link that drops as it's read."""
            locked_on_set = []
            reads = 0

            @property
            def q(self):
                Link.reads += 1
                return {"SID": "s"} if Link.reads == 1 else None

            @q.setter
            def q(self, value):
                if hasattr(self, "lock"):
                    Link.locked_on_set.append(self.lock.locked())

        link = Link("192.0.2.30", lambda *a: None)

        def stop(_secs):
            link.gone = True

        with mock.patch.object(link, "follow", side_effect=OSError("dropped")), \
                mock.patch.object(ytlounge.time, "sleep", side_effect=stop):
            link.run()
        self.assertEqual(Link.locked_on_set, [True])
        Link.reads = 0
        with mock.patch.object(ytlounge, "lounge_send") as send:
            self.assertTrue(link.send("seekTo", newTime="5"))
        self.assertEqual(send.call_args.args[0], {"SID": "s"})

    def test_play_video_starts_where_the_link_says(self):
        playing = mock.MagicMock()
        playing.__enter__.return_value = iter([b'40\n', b'[[6,["nowPlaying",{"videoId":"C2Cq6MC0H5c","state":"1"}]]]\n'])
        with mock.patch.object(ytlounge, "youtube_screen", return_value="screen"), \
                mock.patch.object(ytlounge, "lounge_bind", return_value=({}, [])), \
                mock.patch.object(ytlounge, "lounge_send") as send, \
                mock.patch.object(ytlounge.urllib.request, "urlopen", return_value=playing):
            ytlounge.play_video("192.0.2.30", "C2Cq6MC0H5c", wait=30, start=90)
        self.assertEqual(send.call_args.kwargs["currentTime"], "90")

    def test_play_video_gives_up_with_a_reason(self):
        with mock.patch.object(ytlounge, "youtube_screen", return_value="screen"), \
                mock.patch.object(ytlounge, "lounge_bind", side_effect=OSError("refused")), \
                mock.patch.object(ytlounge.time, "sleep"), \
                mock.patch.object(ytlounge.time, "monotonic", side_effect=[0, 0, 5, 100]):
            with self.assertRaisesRegex(ytlounge.YouTubeError, "who's watching"):
                ytlounge.play_video("192.0.2.30", "C2Cq6MC0H5c", wait=30)


class MacTests(unittest.TestCase):
    IFCONFIG = """lo0: flags=8049<UP,LOOPBACK,RUNNING,MULTICAST> mtu 16384
\tinet 127.0.0.1 netmask 0xff000000
en0: flags=8a63<UP,BROADCAST,SMART,RUNNING,SIMPLEX,MULTICAST> mtu 1500
\tether 3c:22:fb:00:11:22
\tinet 192.168.8.20 netmask 0xffffff00 broadcast 192.168.8.255
en5: flags=8822<BROADCAST,SMART,SIMPLEX,MULTICAST> mtu 1500
utun3: flags=8051<UP,POINTOPOINT,RUNNING,MULTICAST> mtu 1380
\tinet 100.64.0.2 --> 100.64.0.2 netmask 0xffffffff
"""

    def test_ifconfig_gives_the_lan_and_skips_loopback_and_vpn(self):
        with mock.patch.object(discover.shutil, "which", return_value=None), \
             mock.patch.dict(os.environ, {"BEAM_NO_DISCOVERY": "0"}), \
             mock.patch.object(discover.subprocess, "run",
                               return_value=subprocess.CompletedProcess([], 0, self.IFCONFIG, "")):
            nets = discover.local_networks()
        self.assertEqual([(str(n), ip) for n, ip in nets], [("192.168.8.0/24", "192.168.8.20")])

    def test_mac_for_reads_arp_and_pads_the_octets(self):
        out = "? (192.168.8.6) at 24:e8:53:c6:8d:6c on en0 ifscope [ethernet]\n"
        short = "? (192.168.8.9) at 0:e:5:a:b:c on en0 ifscope [ethernet]\n"
        which = lambda c: "/usr/sbin/arp" if c == "arp" else None  # noqa: E731
        with mock.patch.object(tvcommon.shutil, "which", side_effect=which):
            with mock.patch.object(tvcommon.subprocess, "run",
                                   return_value=subprocess.CompletedProcess([], 0, out, "")):
                self.assertEqual(tvcommon.mac_for("192.168.8.6"), "24:e8:53:c6:8d:6c")
            with mock.patch.object(tvcommon.subprocess, "run",
                                   return_value=subprocess.CompletedProcess([], 0, short, "")):
                self.assertEqual(tvcommon.mac_for("192.168.8.9"), "00:0e:05:0a:0b:0c")
            with mock.patch.object(tvcommon.subprocess, "run",
                                   return_value=subprocess.CompletedProcess([], 0, "no entry\n", "")):
                self.assertIsNone(tvcommon.mac_for("192.168.8.10"))

    def test_videotoolbox_plan_keeps_10_bit_hevc(self):
        with mock.patch.object(cast_mod, "hw_encoder", return_value=("videotoolbox", "hevc_videotoolbox", None)):
            plan = cast_mod.video_plan({"codec_name": "vp9", "pix_fmt": "yuv420p10le"})
        self.assertIn("hevc_videotoolbox", plan["vargs"])
        self.assertIn("main10", plan["vargs"])
        self.assertEqual(plan["vargs"][plan["vargs"].index("-pix_fmt") + 1], "p010le")
        self.assertIsNotNone(plan["fallback"])


class CastThumbTests(unittest.TestCase):
    def test_thumb_path_is_in_the_cache_and_changes_when_the_file_does(self):
        with tempfile.TemporaryDirectory() as d:
            video = os.path.join(d, "movie.mkv")
            with open(video, "wb") as f:
                f.write(b"x")
            with mock.patch.dict(os.environ, {"XDG_CACHE_HOME": d}):
                first = cast_mod.thumb_path(video)
                self.assertTrue(first.startswith(os.path.join(d, "beam", "thumbs")))
                self.assertEqual(first, cast_mod.thumb_path(video))
                os.utime(video, (1, 1))
                self.assertNotEqual(first, cast_mod.thumb_path(video))
                self.assertEqual(cast_mod.thumb_path(os.path.join(d, "gone.mkv")), "")


class CastQueueTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.patches = [mock.patch.object(cast_mod, "QUEUE_FILE", os.path.join(self.tmp.name, "queue.json")),
                        mock.patch.object(cast_mod, "POSITIONS", os.path.join(self.tmp.name, "positions.json")),
                        mock.patch.object(cast_mod.Player, "start", autospec=True, side_effect=self.fake_start),
                        mock.patch.object(cast_mod.Player, "halt", autospec=True)]
        for p in self.patches:
            p.start()
        self.player = cast_mod.Player()

    def tearDown(self):
        for p in self.patches:
            p.stop()
        self.tmp.cleanup()

    @staticmethod
    def fake_start(player, i, from_start=False, to=None):
        player.index = i
        player.set_state("playing")

    def srcs(self):
        return [i["src"] for i in self.player.items]

    def test_play_add_and_saved_queue_survives_restart(self):
        self.player.do("play", ["/v/a.mkv", "/v/b.mkv"], {})
        self.player.do("add", ["https://example.com/c"], {})
        self.assertEqual(self.srcs(), ["/v/a.mkv", "/v/b.mkv", "https://example.com/c"])
        self.assertEqual(self.player.items[2]["kind"], "url")
        self.assertEqual(self.player.index, 0)
        again = cast_mod.Player()
        self.assertEqual([i["src"] for i in again.items], self.srcs())
        self.assertEqual(again.index, 0)

    def test_add_to_a_stopped_queue_starts_the_new_item(self):
        self.player.do("play", ["/v/a.mkv"], {})
        self.player.set_state("stopped")
        self.player.do("add", ["/v/b.mkv", "/v/c.mkv"], {})
        self.assertEqual(self.player.index, 1)

    def test_move_keeps_the_current_item_current(self):
        self.player.do("play", ["/v/a.mkv", "/v/b.mkv", "/v/c.mkv"], {})
        self.player.do("jump", ["2"], {})
        self.player.do("move", ["2", "1"], {})
        self.assertEqual(self.srcs(), ["/v/b.mkv", "/v/a.mkv", "/v/c.mkv"])
        self.assertEqual(self.player.index, 0)

    def test_remove_before_and_at_the_current_item(self):
        self.player.do("play", ["/v/a.mkv", "/v/b.mkv", "/v/c.mkv"], {})
        self.player.do("jump", ["3"], {})
        self.player.do("remove", ["1"], {})
        self.assertEqual((self.srcs(), self.player.index), (["/v/b.mkv", "/v/c.mkv"], 1))
        self.player.do("remove", ["2"], {})  # the playing one, at the end: nothing to start
        self.assertEqual((self.srcs(), self.player.index, self.player.state), (["/v/b.mkv"], 0, "idle"))

    def test_out_of_range_commands_are_ignored_and_unknown_ones_raise(self):
        self.player.do("play", ["/v/a.mkv"], {})
        self.player.do("jump", ["5"], {})
        self.player.do("remove", ["0"], {})
        self.assertEqual((self.srcs(), self.player.index), (["/v/a.mkv"], 0))
        with self.assertRaises(ValueError):
            self.player.do("explode", [], {})



class CastLinkStartTests(unittest.TestCase):
    """A YouTube link's t= says where to start (the browser extension sends one)."""

    def test_the_start_a_link_asks_for(self):
        cases = [("https://www.youtube.com/watch?v=aqz-KE-bpKQ&t=90", 90),
                 ("https://youtu.be/aqz-KE-bpKQ?t=1m30s", 90), ("https://youtu.be/aqz-KE-bpKQ?t=1h2m3s", 3723),
                 ("https://youtu.be/aqz-KE-bpKQ?t=45s", 45), ("https://youtu.be/aqz-KE-bpKQ?T=2M", 0),
                 ("https://www.youtube.com/embed/aqz-KE-bpKQ?start=30", 30),
                 ("https://youtu.be/aqz-KE-bpKQ", 0), ("https://youtu.be/aqz-KE-bpKQ?t=", 0),
                 ("https://youtu.be/aqz-KE-bpKQ?t=soon", 0), ("https://example.com/v.mp4?t=90", 0),
                 ("/videos/a.mkv", 0)]
        for src, want in cases:
            with self.subTest(src=src):
                self.assertEqual(cast_mod.link_start(src), want)

    def test_it_starts_there_unless_you_stopped_somewhere_or_restart(self):
        with tempfile.TemporaryDirectory() as tmp, \
                mock.patch.object(cast_mod, "QUEUE_FILE", os.path.join(tmp, "queue.json")), \
                mock.patch.object(cast_mod, "POSITIONS", os.path.join(tmp, "positions.json")), \
                mock.patch.object(cast_mod, "RUNTIME", tmp), \
                mock.patch.object(cast_mod, "youtube_title", return_value="A video"), \
                mock.patch.object(cast_mod, "tv_line", return_value=None), \
                mock.patch.object(cast_mod.Player, "ensure_tv"):
            player = cast_mod.Player()
            player.via, player.ctrl = "chromecast", mock.Mock(model="")
            link = "https://youtu.be/aqz-KE-bpKQ?t=90"
            for remembered, from_start, want in ((None, False, 90), (None, True, 0), (300, False, 300),
                                                 (5, False, 0)):   # too near the start: from the start
                if remembered is not None:
                    cast_mod.remember_position(link, remembered, 1000)
                with self.subTest(remembered=remembered, from_start=from_start):
                    player.prepare(1, {"src": link, "kind": "url"}, from_start)
                    what, _, prep = player.actions.get_nowait()
                    self.assertEqual((what, prep["mode"], prep["resume"]), ("_prepared", "app", want))


_real_prepare = cast_mod.Player.prepare  # CastTargetTests stand in for most of it


class CastTargetTests(unittest.TestCase):
    """A running cast service follows the TV each command means (`beam -t NAME cast`), not the one it began with."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.soaps, self.ready = [], threading.Event()

        def prepare(player, gen, item, from_start):  # just the part that finds the TV
            player.ensure_tv(gen)
            self.ready.set()

        def soap(ctrl, svc, action, args, **kw):
            self.soaps.append((ctrl, action))
            return {}

        self.patches = [mock.patch.object(cast_mod, "QUEUE_FILE", os.path.join(self.tmp.name, "queue.json")),
                        mock.patch.object(cast_mod, "POSITIONS", os.path.join(self.tmp.name, "positions.json")),
                        mock.patch.object(cast_mod.Player, "prepare", autospec=True, side_effect=prepare),
                        mock.patch.object(cast_mod.dlna, "soap", side_effect=soap),
                        mock.patch.object(cast_mod.dlna, "find_service", side_effect=lambda host, svc: f"ctrl@{host}"),
                        mock.patch.object(cast_mod.tvcommon, "local_ip_for", return_value="192.168.1.5"),
                        mock.patch.object(cast_mod.MEDIA, "kill_streams"),
                        mock.patch.object(cast_mod, "log"),
                        mock.patch.dict(os.environ, {"CAST_HOST": "192.168.1.20"})]
        for p in self.patches:
            p.start()
        self.player = cast_mod.Player()

    def tearDown(self):
        for p in self.patches:
            p.stop()
        self.tmp.cleanup()

    def do(self, cmd, args, opts):
        self.ready.clear()
        self.player.do(cmd, args, opts)
        self.assertTrue(self.ready.wait(5))
        self.player.set_state("playing")

    def test_switches_between_two_tvs(self):
        self.do("play", ["/v/a.mkv", "/v/b.mkv"], {})  # an old client: the service's own TV
        self.assertEqual((self.player.host, self.player.ctrl), ("192.168.1.20", "ctrl@192.168.1.20"))
        self.do("play", ["/v/c.mkv"], {"host": "192.168.1.31", "tv": "bedroom"})
        self.assertIn(("ctrl@192.168.1.20", "Stop"), self.soaps)  # stopped on the old TV
        self.assertEqual((self.player.host, self.player.tv, self.player.ctrl),
                         ("192.168.1.31", "bedroom", "ctrl@192.168.1.31"))
        self.player.do("add", ["/v/d.mkv"], {"host": "192.168.1.31", "tv": "bedroom"})  # same TV: nothing moves
        self.do("next", [], {"host": "192.168.1.31", "tv": "bedroom"})
        self.assertEqual((self.player.ctrl, self.player.index), ("ctrl@192.168.1.31", 1))
        self.player.set_state("stopped")
        self.do("prev", [], {"host": "192.168.1.20", "tv": "living_room"})  # nothing playing: it moves
        self.assertEqual((self.player.host, self.player.ctrl), ("192.168.1.20", "ctrl@192.168.1.20"))
        self.assertIn(("ctrl@192.168.1.31", "Stop"), self.soaps)

    def test_stepping_through_a_playing_queue_stays_on_its_tv(self):
        # The bar and the media keys mean the current TV; next must not move the queue off its TV.
        self.do("play", ["/v/a.mkv", "/v/b.mkv", "/v/c.mkv"], {"host": "192.168.1.31", "tv": "bedroom"})
        for cmd, args in (("next", []), ("jump", ["3"]), ("restart", [])):
            self.do(cmd, args, {"host": "192.168.1.20", "tv": "living_room"})
            self.assertEqual((self.player.host, self.player.tv, self.player.ctrl),
                             ("192.168.1.31", "bedroom", "ctrl@192.168.1.31"), cmd)
        self.assertFalse([x for x in self.soaps if x[0] == "ctrl@192.168.1.20"])  # never touched the other TV

    def test_resuming_a_paused_queue_stays_on_its_tv(self):
        # resume from the bar or the media keys means the paused TV, whichever TV the command names
        self.do("play", ["/v/a.mkv"], {"host": "192.168.1.31", "tv": "bedroom"})
        self.player.set_state("paused")
        self.soaps.clear()
        self.player.do("resume", [], {"host": "192.168.1.20", "tv": "living_room"})
        for _ in range(50):   # Play isn't waited for
            if self.soaps:
                break
            time.sleep(0.1)
        self.assertEqual(self.soaps, [("ctrl@192.168.1.31", "Play")])
        self.assertEqual((self.player.state, self.player.host, self.player.tv), ("playing", "192.168.1.31", "bedroom"))

    def test_a_service_with_no_tv_asks_beam_for_it(self):
        # No CAST_HOST and no TV from the command: the current TV, from `beam tv host`
        asked = []

        def run(cmd, **kw):
            asked.append(cmd)
            return mock.Mock(stdout="192.168.1.20\n")
        env = {k: v for k, v in os.environ.items() if k != "CAST_HOST"}
        with mock.patch.dict(os.environ, env, clear=True), mock.patch.object(cast_mod, "run", side_effect=run), \
                mock.patch.object(cast_mod, "tv_name", return_value=""), \
                mock.patch.object(cast_mod, "tv_via", return_value="dlna"):
            player = self.player = cast_mod.Player()
            self.do("play", ["/v/a.mkv"], {})
        self.assertEqual(asked, [["beam", "tv", "host"]])
        self.assertEqual((player.host, player.ctrl), ("192.168.1.20", "ctrl@192.168.1.20"))

    def test_client_sends_its_tv_with_commands_that_start_playing(self):
        video = os.path.join(self.tmp.name, "a.mkv")
        pathlib.Path(video).touch()
        sent = []
        with mock.patch.object(cast_mod, "request", side_effect=lambda c, a, o: sent.append((c, o)) or {}), \
                mock.patch.dict(os.environ, {"CAST_HOST": "192.168.1.31", "BEAM_TV": "bedroom"}):
            for argv in (["play", video], ["next"], ["pause"]):
                with mock.patch.object(sys, "argv", ["cast", *argv]):
                    cast_mod.main()
        self.assertEqual(sent[0][1]["host"], "192.168.1.31")
        self.assertEqual(sent[1][1], {"host": "192.168.1.31", "tv": "bedroom"})
        self.assertEqual(sent[2], ("pause", {}))

    def test_client_stops_when_the_named_tv_has_no_address(self):
        sent = []
        env = {k: v for k, v in os.environ.items() if k != "CAST_HOST"}
        with mock.patch.object(cast_mod, "request", side_effect=lambda c, a, o: sent.append((c, o)) or {}), \
                mock.patch.object(cast_mod, "run", return_value=mock.Mock(stdout="")), \
                mock.patch.dict(os.environ, {**env, "BEAM_TV": "bedroom"}, clear=True):
            for argv in (["next"], ["resume"], ["jump", "1"]):
                with mock.patch.object(sys, "argv", ["cast", *argv]), self.assertRaises(SystemExit) as e:
                    cast_mod.main()
                self.assertNotEqual(e.exception.code, 0)
        self.assertEqual(sent, [])  # nothing reached the service, which would have played on its own TV

    def test_a_stale_lookup_does_not_overwrite_a_newer_tv(self):
        looking, release = threading.Event(), threading.Event()

        def slow_host():
            looking.set()
            release.wait(5)
            return "living_room", "192.168.1.20"  # the old command's TV, found too late
        with mock.patch.object(cast_mod, "tv_target", side_effect=slow_host):
            gen = self.player.gen
            old = threading.Thread(target=self._expect_superseded, args=(gen,))
            old.start()
            self.assertTrue(looking.wait(5))
            self.do("play", ["/v/c.mkv"], {"host": "192.168.1.31", "tv": "bedroom"})
            release.set()
            old.join(5)
        self.assertTrue(self.superseded)
        self.assertEqual((self.player.host, self.player.tv, self.player.ctrl),
                         ("192.168.1.31", "bedroom", "ctrl@192.168.1.31"))

    def _expect_superseded(self, gen):
        try:
            self.player.ensure_tv(gen)
            self.superseded = False
        except cast_mod.Superseded:
            self.superseded = True

    def test_a_replaced_command_does_not_wake_a_tv(self):
        woke = []
        self.player.host, self.player.tv = "192.168.1.31", "bedroom"
        gen = self.player.gen

        def lost(host, svc):  # the TV doesn't answer; meanwhile a newer command takes over
            self.player.gen += 1
            raise SystemExit("dlna: no TV")
        with mock.patch.object(cast_mod.dlna, "find_service", side_effect=lost), \
                mock.patch.object(cast_mod, "run", side_effect=lambda cmd, **kw: woke.append(cmd)):
            with self.assertRaises(cast_mod.Superseded):
                self.player.ensure_tv(gen)
        self.assertEqual(woke, [])

    def test_client_names_the_tv_it_resolved_with_its_host(self):
        # Without BEAM_TV the client still names the TV, so a later `beam use` can't change which TV
        # waking this one turns on; a short name becomes the TV's full one.
        conf = {"BEAM_TV_living_room": "lg 192.168.1.20", "BEAM_TV_bedroom": "androidtv 192.168.1.31",
                "BEAM_TV": "living_room"}
        hosts = {"living_room": "192.168.1.20", "bedroom": "192.168.1.31"}
        sent, asked = [], []

        def beam(cmd, timeout=60, env=None):
            asked.append(env["BEAM_TV"])
            return mock.Mock(stdout=hosts[env["BEAM_TV"]] + "\n")
        env = {k: v for k, v in os.environ.items() if k not in ("CAST_HOST", "BEAM_TV")}
        with mock.patch.object(cast_mod, "request", side_effect=lambda c, a, o: sent.append(o) or {}), \
                mock.patch.object(cast_mod.tvcommon, "settings", return_value=conf), \
                mock.patch.object(cast_mod, "run", side_effect=beam):
            for extra in ({}, {"BEAM_TV": "bed"}):
                with mock.patch.dict(os.environ, {**env, **extra}, clear=True), \
                        mock.patch.object(sys, "argv", ["cast", "next"]):
                    cast_mod.main()
        self.assertEqual(sent, [{"host": "192.168.1.20", "tv": "living_room"},
                                {"host": "192.168.1.31", "tv": "bedroom"}])
        self.assertEqual(asked, ["living_room", "bedroom"])

    def test_waking_uses_the_tv_the_queue_plays_on(self):
        self.do("play", ["/v/a.mkv"], {"host": "192.168.1.31", "tv": "bedroom"})
        woke, tries = [], []

        def find(host, svc):  # asleep the first time
            tries.append(host)
            if len(tries) == 1:
                raise SystemExit("dlna: no TV")
            return f"ctrl@{host}"
        self.player.ctrl = None
        with mock.patch.object(cast_mod.dlna, "find_service", side_effect=find), \
                mock.patch.object(cast_mod.time, "sleep"), \
                mock.patch.object(cast_mod, "run", side_effect=lambda cmd, **kw: woke.append(kw["env"]["BEAM_TV"])):
            self.player.ensure_tv(self.player.gen)
        self.assertEqual((woke, tries), (["bedroom", "bedroom"], ["192.168.1.31", "192.168.1.31"]))

    def test_a_service_started_without_a_tv_names_the_one_it_found(self):
        with mock.patch.object(cast_mod, "tv_target", return_value=("living_room", "192.168.1.20")):
            self.player.ensure_tv(self.player.gen)
        self.assertEqual((self.player.host, self.player.tv), ("192.168.1.20", "living_room"))

    def test_switching_tvs_forgets_the_old_tvs_addresses(self):
        self.do("play", ["/v/a.mkv"], {"host": "tv.lan", "tv": "living_room"})
        self.player.host_ips = frozenset({"tv.lan", "192.0.2.10"})
        with mock.patch.object(cast_mod.threading, "Thread"):  # don't learn the new TV's yet
            self.player.do("play", ["/v/b.mkv"], {"host": "192.168.1.31", "tv": "bedroom"})
        self.assertEqual((self.player.host, self.player.host_ips, self.player.my_ip), ("192.168.1.31", frozenset(), None))

    def test_a_replaced_command_keeps_nothing_it_found(self):
        # Superseded rather than returning, so its prepare stops before cleaning up after the newer command.
        self.player.host, self.player.tv = "192.168.1.31", "bedroom"
        gen = self.player.gen

        def found_late(host, svc):
            self.player.gen += 1
            return f"ctrl@{host}"
        with mock.patch.object(cast_mod.dlna, "find_service", side_effect=found_late), \
                self.assertRaises(cast_mod.Superseded):
            self.player.ensure_tv(gen)
        self.assertIsNone(self.player.ctrl)
        self.player.ctrl, gen = "ctrl@192.168.1.31", self.player.gen

        def answered_late(ctrl, svc, action, args, **kw):  # the cached controller, checked as a newer one starts
            self.player.gen += 1
            return {}
        with mock.patch.object(cast_mod.dlna, "soap", side_effect=answered_late), \
                self.assertRaises(cast_mod.Superseded):
            self.player.ensure_tv(gen)

    def test_cleanup_leaves_newer_commands_item_directories(self):
        with mock.patch.object(cast_mod, "RUNTIME", self.tmp.name):
            for name in ("item3", "item5", "item7", "itemx", "control.sock"):
                os.makedirs(os.path.join(self.tmp.name, name))
            self.player.cleanup_item_dirs(5)  # command 5, while 7 is already under way
            self.assertEqual(sorted(n for n in os.listdir(self.tmp.name) if n != "queue.json"),
                             ["control.sock", "item5", "item7"])
            self.player.cleanup_item_dirs()  # quitting: all of them
            self.assertEqual(sorted(n for n in os.listdir(self.tmp.name) if n != "queue.json"), ["control.sock"])

    def test_a_superseded_preparation_cleans_up_nothing(self):
        cleaned = []
        with mock.patch.object(cast_mod.Player, "prepare", _real_prepare), \
                mock.patch.object(cast_mod.Player, "ensure_tv", side_effect=cast_mod.Superseded), \
                mock.patch.object(cast_mod.Player, "cleanup_item_dirs", side_effect=cleaned.append):
            self.player.prepare(0, {"src": "/v/a.mkv", "kind": "file"}, False)
        self.assertEqual(cleaned, [])
        self.assertTrue(self.player.actions.empty())  # and reports nothing: the newer command does


def has_loopback_aliases():
    """127.0.0.2 and .3 stand in for other machines; macOS's loopback has only 127.0.0.1."""
    try:
        with socket.socket() as probe:
            probe.bind(("127.0.0.2", 0))
        return True
    except OSError:
        return False


class CastRobustnessTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.patches = [mock.patch.object(cast_mod, "QUEUE_FILE", os.path.join(self.tmp.name, "queue.json")),
                        mock.patch.object(cast_mod, "POSITIONS", os.path.join(self.tmp.name, "positions.json"))]
        for p in self.patches:
            p.start()
        self.player = cast_mod.Player()

    def tearDown(self):
        for p in self.patches:
            p.stop()
        self.tmp.cleanup()

    def get(self, port, source):
        conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5, source_address=(source, 0))
        try:
            conn.request("GET", "/file/bad/v.mp4")
            r = conn.getresponse()
            r.read()
            return r.status
        finally:
            conn.close()

    def test_a_tv_named_by_hostname_is_served(self):
        if not has_loopback_aliases():
            self.skipTest("loopback has only 127.0.0.1 here (macOS)")
        self.player.host, self.player.ctrl = "tv.lan", "http://tv/ctrl"
        lookup = [(socket.AF_INET, socket.SOCK_STREAM, 6, "", ("127.0.0.2", 0))]
        with mock.patch("socket.getaddrinfo", return_value=lookup), \
                mock.patch.object(cast_mod.dlna, "soap", return_value="<ok/>"), \
                mock.patch.object(cast_mod.tvcommon, "local_ip_for", return_value="127.0.0.1"):
            self.player.ensure_tv(0)
        self.assertIn("127.0.0.2", self.player.host_ips)
        srv = cast_mod.HTTPServer(("127.0.0.1", 0), cast_mod.Handler)
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        try:
            with mock.patch.object(cast_mod, "PLAYER", self.player):
                self.assertEqual(self.get(srv.server_address[1], "127.0.0.2"), 404)  # the TV: on to the token check
                self.assertEqual(self.get(srv.server_address[1], "127.0.0.3"), 403)
        finally:
            srv.shutdown()
            srv.server_close()

    def test_every_item_learns_this_machines_address_again(self):
        self.player.host, self.player.ctrl = "192.0.2.10", "http://192.0.2.10/ctrl"
        with mock.patch.object(cast_mod.dlna, "soap", return_value="<ok/>"), \
                mock.patch.object(cast_mod.tvcommon, "local_ip_for", side_effect=["10.0.0.5", "10.0.0.6"]):
            self.player.ensure_tv(0)
            self.assertEqual(self.player.my_ip, "10.0.0.5")
            self.player.ensure_tv(0)  # the laptop moved to another address
        self.assertEqual(self.player.my_ip, "10.0.0.6")
        self.assertEqual(self.player.host_ips, {"192.0.2.10"})

    def test_a_failed_name_lookup_keeps_the_tvs_learned_addresses(self):
        self.player.host = "tv.lan"
        lookup = [(socket.AF_INET, socket.SOCK_STREAM, 6, "", ("192.0.2.10", 0))]
        with mock.patch.object(cast_mod.tvcommon, "local_ip_for", return_value="10.0.0.5"):
            with mock.patch("socket.getaddrinfo", return_value=lookup):
                self.player.learn_addresses(0, self.player.host, self.player.ctrl)
            with mock.patch("socket.getaddrinfo", side_effect=OSError("no DNS")):
                self.player.learn_addresses(0, self.player.host, self.player.ctrl)
            self.assertEqual(self.player.host_ips, {"tv.lan", "192.0.2.10"})
            self.player.host = "other.lan"   # another TV: what was learned for tv.lan doesn't carry over
            with mock.patch("socket.getaddrinfo", side_effect=OSError("no DNS")):
                self.player.learn_addresses(0, self.player.host, self.player.ctrl)
        self.assertEqual(self.player.host_ips, {"other.lan"})

    def test_a_tv_name_that_stops_resolving_keeps_playing_on_the_last_addresses(self):
        self.player.host, self.player.ctrl = "tv.lan", "http://tv/ctrl"
        lookup = [(socket.AF_INET, socket.SOCK_STREAM, 6, "", ("192.0.2.10", 0))]
        with mock.patch.object(cast_mod.dlna, "soap", return_value="<ok/>"):
            with mock.patch("socket.getaddrinfo", return_value=lookup), \
                    mock.patch.object(cast_mod.tvcommon, "local_ip_for", return_value="10.0.0.5"):
                self.player.ensure_tv(0)
            gone = socket.gaierror(socket.EAI_NONAME, "Name or service not known")
            with mock.patch("socket.getaddrinfo", side_effect=gone), \
                    mock.patch.object(cast_mod.tvcommon, "local_ip_for", side_effect=gone):
                self.player.ensure_tv(0)  # the stored control URL answers: reuse it, no error
        self.assertEqual(self.player.my_ip, "10.0.0.5")
        self.assertEqual(self.player.host_ips, {"tv.lan", "192.0.2.10"})

    def test_with_no_address_learned_yet_a_failed_lookup_still_fails_the_item(self):
        self.player.host = "tv.lan"
        gone = socket.gaierror(socket.EAI_NONAME, "Name or service not known")
        with mock.patch.object(cast_mod.tvcommon, "local_ip_for", side_effect=gone), \
                self.assertRaises(OSError):
            self.player.learn_addresses(0, self.player.host, self.player.ctrl)

    def test_subtitle_extraction_that_times_out_plays_without_subtitles(self):
        info = {"streams": [{"index": 2, "codec_type": "subtitle", "codec_name": "subrip"}]}
        with tempfile.TemporaryDirectory() as d:
            vid = os.path.join(d, "movie.mkv")
            open(vid, "wb").close()
            open(os.path.join(d, "movie.ass"), "wb").close()
            with mock.patch.object(cast_mod, "run", side_effect=subprocess.TimeoutExpired("ffmpeg", 30)) as run:
                self.assertIsNone(cast_mod.find_subs(vid, info, d))
            self.assertEqual(run.call_count, 2)  # the .ass beside it, then the track inside
            with mock.patch.object(cast_mod, "run", side_effect=FileNotFoundError("ffmpeg")):
                self.assertIsNone(cast_mod.find_subs(vid, info, d))

    def test_a_stalled_watcher_is_dropped_and_the_others_still_hear(self):
        a, a_peer = socket.socketpair()
        b, b_peer = socket.socketpair()
        heard = []

        def listen():  # b's client reads everything, as the window does
            with contextlib.suppress(OSError):
                while chunk := b_peer.recv(1 << 16):
                    heard.append(chunk)

        reader = threading.Thread(target=listen, daemon=True)
        reader.start()
        try:
            a.settimeout(0.2)
            b.settimeout(5)
            a.setsockopt(socket.SOL_SOCKET, socket.SO_SNDBUF, 4096)
            a_peer.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 4096)
            self.player.add_watcher(a)  # a_peer never reads
            self.player.add_watcher(b)
            self.player.items = [{"src": f"/v/{'x' * 200}{n}.mkv", "title": "t" * 200} for n in range(200)]
            for n in range(20):  # each line differs, so each is sent; a's buffer fills and its send times out
                self.player.position = n
                self.player.broadcast()
                if a not in self.player.watchers:
                    break
            self.assertNotIn(a, self.player.watchers)
            self.assertIn(b, self.player.watchers)
            self.player.drop_watcher(a)  # the Control thread's own remove, after the player's: no error
            self.player.drop_watcher(b)
            self.assertEqual(self.player.watchers, [])
            b.shutdown(socket.SHUT_RDWR)
            reader.join(5)
            self.assertTrue(heard)
        finally:
            for s in (a, a_peer, b, b_peer):
                s.close()

    def test_seeking_a_finished_stream_isnt_the_end_of_the_video(self):
        self.player.items, self.player.index = [{"src": "/v/a.mkv", "title": "a"}], 0
        self.player.state, self.player.mode, self.player.duration = "playing", "stream", 600
        cast_mod.MEDIA.stream_done = True  # ffmpeg had sent the whole stream from the old point
        try:
            with mock.patch.object(cast_mod.MEDIA, "kill_streams"), \
                    mock.patch.object(cast_mod.Player, "set_uri", return_value=True):
                self.player.seek("120")
            self.assertFalse(cast_mod.MEDIA.stream_done)
            self.assertEqual((self.player.offset, self.player.state), (120, "starting"))
        finally:
            cast_mod.MEDIA.stream_done = False

    def test_the_old_streams_late_completion_doesnt_end_the_stream_after_a_seek(self):
        self.player.items, self.player.index = [{"src": "/v/a.mkv", "title": "a"}], 0
        self.player.state, self.player.mode, self.player.duration = "playing", "stream", 600
        self.player.my_ip, self.player.ctrl = "10.0.0.5", "http://tv/ctrl"
        saved = cast_mod.MEDIA.snapshot()
        cast_mod.MEDIA.set("old-token", stream={"inputs": []})
        sent = []

        def soap(ctrl, svc, action, args, **kw):
            if action == "SetAVTransportURI":
                sent.append(args["CurrentURI"])
            return "<ok/>"

        try:
            with mock.patch.object(cast_mod.MEDIA, "kill_streams"), \
                    mock.patch.object(cast_mod.dlna, "soap", side_effect=soap), \
                    mock.patch.object(cast_mod.threading, "Thread"):
                self.player.seek("120")
            new = cast_mod.MEDIA.token
            self.assertNotEqual(new, "old-token")
            self.assertEqual(len(sent), 1)
            self.assertIn(f"/stream/{new}/video.mkv?t=120", sent[0])  # the restarted stream asks with the new token
            cast_mod.MEDIA.mark_stream_done("old-token")  # the old stream's handler, finishing after the seek
            self.assertFalse(cast_mod.MEDIA.stream_done)
            cast_mod.MEDIA.mark_stream_done(new)  # the restarted stream reaching the end still counts
            self.assertTrue(cast_mod.MEDIA.stream_done)
        finally:
            token, file, stream, subs = saved
            cast_mod.MEDIA.set(token, file=file, stream=stream, subs=subs)

    def test_hung_encoder_probes_mean_no_hardware_encoder_and_are_not_repeated(self):
        with mock.patch.object(cast_mod, "_hw_cached", None), \
                mock.patch.dict(os.environ, {"CAST_HWENC": "vaapi"}), \
                mock.patch.object(cast_mod.os, "listdir", return_value=["renderD128"]), \
                mock.patch.object(cast_mod, "run", side_effect=subprocess.TimeoutExpired("ffmpeg", 5)) as run:
            self.assertIsNone(cast_mod.hw_encoder())
            self.assertEqual(run.call_count, 2)  # hevc_vaapi, then h264_vaapi
            self.assertIsNone(cast_mod.hw_encoder())
            self.assertEqual(run.call_count, 2)


class DlnaTvOnlyTests(unittest.TestCase):
    def test_tv_url_takes_only_http_on_the_tv(self):
        addrs = {"192.0.2.10", "TV.lan"}
        self.assertEqual(dlna_mod.tv_url("http://192.0.2.10:1234/d.xml", addrs), "http://192.0.2.10:1234/d.xml")
        self.assertEqual(dlna_mod.tv_url("https://tv.lan/d.xml", addrs), "https://tv.lan/d.xml")
        self.assertIsNone(dlna_mod.tv_url("file:///etc/passwd", addrs))
        self.assertIsNone(dlna_mod.tv_url("http://192.0.2.99/d.xml", addrs))
        self.assertIsNone(dlna_mod.tv_url("ftp://192.0.2.10/d.xml", addrs))

    def ssdp(self, *replies):
        sock = mock.MagicMock()
        sock.recvfrom.side_effect = list(replies)
        return mock.patch.object(dlna_mod.socket, "socket", return_value=sock)

    def test_find_service_ignores_other_senders_and_follows_only_the_tvs_url(self):
        xml = (f"<root><service><serviceType>{dlna_mod.AVT}</serviceType>"
               "<controlURL>/upnp/control/AVTransport1</controlURL></service></root>")
        other = (b"HTTP/1.1 200 OK\r\nLOCATION: file:///etc/passwd\r\n\r\n", ("192.0.2.99", 1900))
        tv = (b"HTTP/1.1 200 OK\r\nLOCATION: http://192.0.2.10:1234/desc.xml\r\n\r\n", ("192.0.2.10", 1900))
        with self.ssdp(other, tv), mock.patch.object(dlna_mod, "fetch_description", return_value=xml) as get:
            ctrl = dlna_mod.find_service("192.0.2.10", dlna_mod.AVT)
        get.assert_called_once_with("http://192.0.2.10:1234/desc.xml")
        self.assertEqual(ctrl, "http://192.0.2.10:1234/upnp/control/AVTransport1")

    def test_find_service_refuses_a_description_off_the_tv(self):
        for loc in (b"file:///etc/passwd", b"http://192.0.2.99/desc.xml"):
            tv = (b"HTTP/1.1 200 OK\r\nLOCATION: " + loc + b"\r\n\r\n", ("192.0.2.10", 1900))
            with self.ssdp(tv), mock.patch.object(dlna_mod, "fetch_description") as get, \
                    self.assertRaises(SystemExit):
                dlna_mod.find_service("192.0.2.10", dlna_mod.AVT)
            get.assert_not_called()

    def test_the_description_fetch_doesnt_follow_redirects(self):
        class Redirect(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                self.send_response(302)
                self.send_header("Location", "http://192.0.2.99/elsewhere.xml")
                self.end_headers()

            def log_message(self, *a):
                pass
        srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Redirect)
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        try:
            with mock.patch.object(dlna_mod.urllib.request.HTTPHandler, "http_open",
                                   wraps=dlna_mod.urllib.request.HTTPHandler().http_open) as opened, \
                    self.assertRaises(OSError):
                dlna_mod.fetch_description(f"http://127.0.0.1:{srv.server_address[1]}/d.xml", timeout=2)
            self.assertEqual(opened.call_count, 1)   # the redirect target was never fetched
        finally:
            srv.shutdown()
            srv.server_close()

    def test_find_service_times_out_when_only_others_answer(self):
        other = (b"HTTP/1.1 200 OK\r\nLOCATION: http://192.0.2.99/d.xml\r\n\r\n", ("192.0.2.99", 1900))
        with self.ssdp(other, TimeoutError()), self.assertRaises(SystemExit) as e:
            dlna_mod.find_service("192.0.2.10", dlna_mod.AVT)
        self.assertIn("didn't answer", str(e.exception.code))

    def test_cast_server_serves_only_the_tv_and_this_machine(self):
        if not has_loopback_aliases():
            self.skipTest("loopback has only 127.0.0.1 here (macOS)")
        with tempfile.TemporaryDirectory() as tmp:
            vid = os.path.join(tmp, "clip.mp4")
            with open(vid, "wb") as f:
                f.write(b"0123456789")
            srv = http.server.ThreadingHTTPServer(
                ("127.0.0.1", 0), dlna_mod.make_handler(vid, "video/mp4", allowed={"127.0.0.2"}))
            threading.Thread(target=srv.serve_forever, daemon=True).start()
            try:
                for source, want in (("127.0.0.1", 200), ("127.0.0.2", 200), ("127.0.0.3", 403)):
                    for method in ("GET", "HEAD"):
                        conn = http.client.HTTPConnection("127.0.0.1", srv.server_address[1], timeout=5,
                                                          source_address=(source, 0))
                        conn.request(method, "/clip.mp4")
                        r = conn.getresponse()
                        r.read()
                        conn.close()
                        self.assertEqual(r.status, want, (source, method))
            finally:
                srv.shutdown()
                srv.server_close()


class ExampleTests(unittest.TestCase):
    def test_example_scenes_use_only_beam_commands(self):
        beam = (BIN_DIR / "beam").read_text()
        body = beam[beam.index("\nmain() {"):]
        commands = {c for label in re.findall(r"^    ([a-z|-]+)\)", body, re.M) for c in label.split("|")}
        self.assertIn("tv", commands)
        for scene in (MEDIA_ROOT / "examples" / "scenes").iterdir():
            for n, line in enumerate(scene.read_text().splitlines(), 1):
                line = line.split("#", 1)[0].strip()
                if line:
                    self.assertIn(line.split()[0], commands, f"{scene.name}:{n}: {line!r}")


class OfferBarWidgetTests(unittest.TestCase):
    """beam setup on Omarchy, with Beam installed before its bar widget: it offers the
    widget, only in a terminal and only on a yes. A fake omarchy records what it's asked."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        root = pathlib.Path(self.tmp.name)
        self.fake, self.log, self.list = root / "bin", root / "calls", root / "plugins.json"
        self.fake.mkdir()
        (self.fake / "omarchy").write_text(
            f'#!/bin/sh\necho "omarchy $*" >>"{self.log}"\n'
            f'[ "$1 $2" = "plugin list" ] && cat "{self.list}"\nexit 0\n')
        (self.fake / "omarchy").chmod(0o755)
        self.env = {"BEAM_NO_DISCOVERY": "1", "PATH": f"{self.fake}{os.pathsep}{os.environ['PATH']}", "HOME": str(root),
                    "XDG_CONFIG_HOME": str(root / "config"), "XDG_STATE_HOME": str(root / "state"),
                    "XDG_DATA_HOME": str(root / "data"), "XDG_CACHE_HOME": str(root / "cache"),
                    "XDG_RUNTIME_DIR": str(root / "run")}
        beam = (BIN_DIR / "beam").read_text()
        self.script = "\n".join(re.search(rf"^{name}\(\) {{.*?^}}\n", beam, re.M | re.S).group(0)
                                for name in ("ask", "offer_bar_widget"))
        # under beam's own shell options, so an unset variable or a failed pipe would show
        self.script = ("set -euo pipefail\n" + re.search(r"^PLUGIN_REPO=.*\n", beam, re.M).group(0)
                       + self.script + "offer_bar_widget\n")

    def tearDown(self):
        self.tmp.cleanup()

    def offer(self, plugins, answer=None, stdout_tty=True):
        """What omarchy was asked, with stdin (and stdout, unless stdout_tty is false) a
        terminal answering `answer` (None: no terminal at all)."""
        self.list.write_text(json.dumps(plugins))
        self.log.unlink(missing_ok=True)
        if answer is None:
            subprocess.run(["bash", "-c", self.script], env=self.env, stdin=subprocess.DEVNULL,
                           capture_output=True, timeout=30, check=True)
        else:
            import pty
            main, sub = pty.openpty()
            try:
                os.write(main, answer.encode() + b"\n")
                subprocess.run(["bash", "-c", self.script], env=self.env, stdin=sub,
                               stdout=sub if stdout_tty else subprocess.PIPE, stderr=subprocess.PIPE,
                               timeout=30, check=True)
            finally:
                os.close(main)
                os.close(sub)
        return self.log.read_text().splitlines() if self.log.exists() else []

    def test_on_a_yes_it_adds_the_widget(self):
        self.assertEqual(self.offer([{"id": "other.thing", "enabled": True}], "y"),
                         ["omarchy plugin list --json",
                          "omarchy plugin add https://github.com/eyadsibai/omarchy-beam-plugin --enable"])
        self.assertEqual(self.offer([{"id": "eyad.beam", "enabled": False}], ""),   # Enter takes the yes
                         ["omarchy plugin list --json", "omarchy plugin enable eyad.beam"])

    def test_without_a_yes_the_bar_is_left_alone(self):
        for plugins in ([], [{"id": "eyad.beam", "enabled": False}]):
            with self.subTest(plugins=plugins):
                self.assertEqual(self.offer(plugins, "n"), ["omarchy plugin list --json"])
                self.assertEqual(self.offer(plugins), [])   # no terminal: it doesn't even ask
                self.assertEqual(self.offer(plugins, "y", stdout_tty=False), [])   # nor half a terminal

    def test_beam_setup_offers_it(self):
        beam = (BIN_DIR / "beam").read_text()
        setup = re.search(r"^cmd_setup\(\) \{.*?^\}\n", beam, re.M | re.S).group(0)
        self.assertRegex(setup, r"\n  offer_bar_widget\n")

    def test_nothing_to_offer_when_the_widget_is_on(self):
        self.assertEqual(self.offer([{"id": "eyad.beam", "enabled": True}], "y"), ["omarchy plugin list --json"])

    def test_no_omarchy_shell_to_ask(self):
        (self.fake / "omarchy").write_text(f'#!/bin/sh\necho "omarchy $*" >>"{self.log}"\nexit 1\n')
        self.assertEqual(self.offer([], "y"), ["omarchy plugin list --json"])


class BeamUseTests(unittest.TestCase):
    """beam use and beam forget with a name: a unique prefix picks a TV, and a name that's
    not there (or the prefix of several) is refused, as -t refuses it, without a change."""

    CONFIG = ('BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20"\nBEAM_TV_bedroom="lg 192.0.2.30"\n'
              'BEAM_TV_bed2="lg 192.0.2.31"\n')

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        root = pathlib.Path(self.tmp.name)
        self.conf = root / "config" / "beam" / "config"
        self.conf.parent.mkdir(parents=True)
        self.conf.write_text(self.CONFIG)
        self.env = {**os.environ, "BEAM_NO_CORE": "1", "BEAM_CORE_BIN": STUB_CORE,
                    "HOME": str(root), "XDG_CONFIG_HOME": str(root / "config"),
                    "XDG_STATE_HOME": str(root / "state"), "XDG_DATA_HOME": str(root / "data"),
                    "XDG_CACHE_HOME": str(root / "cache"), "XDG_RUNTIME_DIR": str(root / "run")}
        for var in ("BEAM_TV", "BEAM_SONOS", "BEAM_SPEAKER", "CAST_HOST", "LGTV_HOST"):
            self.env.pop(var, None)

    def tearDown(self):
        self.tmp.cleanup()

    def beam(self, *args):
        return subprocess.run([str(BIN_DIR / "beam"), *args], capture_output=True, text=True, env=self.env,
                              timeout=60, check=False)

    def test_a_unique_prefix_picks_the_tv(self):
        r = self.beam("use", "bedr")
        self.assertEqual((r.returncode, r.stdout, r.stderr), (0, "commands now go to bedroom\n", ""))
        self.assertIn("BEAM_TV=bedroom\n", self.conf.read_text())

    def test_an_unknown_tv_is_refused(self):
        for cmd in ("use", "forget"):
            with self.subTest(cmd=cmd):
                r = self.beam(cmd, "kitchen")
                self.assertEqual((r.returncode, r.stdout, r.stderr),
                                 (2, "", "beam: no TV called 'kitchen' (known: living, bedroom, bed2)\n"))
                self.assertEqual(self.conf.read_text(), self.CONFIG)

    def test_forget_takes_a_unique_prefix(self):
        keys = self.conf.parent / "keys"
        keys.mkdir()
        (keys / "bedroom.lg-key").write_text("k")
        r = self.beam("forget", "bedr")
        self.assertEqual((r.returncode, r.stdout, r.stderr), (0, "forgot bedroom\n", ""))
        self.assertNotIn("bedroom", self.conf.read_text())
        self.assertFalse((keys / "bedroom.lg-key").exists())

    def test_a_refused_forget_keeps_the_keys(self):
        keys = self.conf.parent / "keys"
        keys.mkdir()
        for name in ("bedroom", "bed2"):
            (keys / f"{name}.lg-key").write_text("k")
        for word in ("kitchen", "be"):
            with self.subTest(word=word):
                self.assertEqual(self.beam("forget", word).returncode, 2)
                self.assertEqual(sorted(p.name for p in keys.iterdir()), ["bed2.lg-key", "bedroom.lg-key"])

    def test_no_tvs_at_all(self):
        self.conf.write_text("")
        for cmd in ("use", "forget"):
            with self.subTest(cmd=cmd):
                r = self.beam(cmd, "living")
                self.assertEqual((r.returncode, r.stdout, r.stderr),
                                 (2, "", "beam: no TV called 'living' (known: none yet; run: beam setup)\n"))

    def test_they_put_right_a_current_tv_thats_gone(self):
        # The config's BEAM_TV (or -t, or BEAM_TV in the environment) names a TV that's gone:
        # every other command refuses, but use and forget still run, to put it right
        self.conf.write_text(self.CONFIG.replace("BEAM_TV=living", "BEAM_TV=attic"))
        r = self.beam("vol", "20")
        self.assertEqual((r.returncode, r.stderr), (2, "beam: no TV called 'attic' (known: living, bedroom, bed2)\n"))
        r = self.beam("forget", "bed2")
        self.assertEqual((r.returncode, r.stdout, r.stderr), (0, "forgot bed2\n", ""))
        r = self.beam("-t", "garage", "use", "living")
        self.assertEqual((r.returncode, r.stdout, r.stderr), (0, "commands now go to living\n", ""))
        self.assertIn("BEAM_TV=living\n", self.conf.read_text())

    def test_the_prefix_of_several_is_refused(self):
        for cmd in ("use", "forget"):
            with self.subTest(cmd=cmd):
                r = self.beam(cmd, "be")
                self.assertEqual((r.returncode, r.stdout, r.stderr), (2, "", "beam: no TV called 'be' (several match: bedroom, bed2)\n"))
                self.assertEqual(self.conf.read_text(), self.CONFIG)


class BeamCastTests(unittest.TestCase):
    """beam cast FILE... plays; beam cast pause, next, ... go to cast as they are. Run with a
    fake cast (and TV tools) on PATH that only records what it was asked."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        root = pathlib.Path(self.tmp.name)
        fake = root / "bin"
        fake.mkdir()
        self.log = root / "calls"
        for tool in ("cast", "lgtv", "samsungtv", "androidtv", "cectv", "dlna", "tv-screen", "sonos"):
            (fake / tool).write_text(f'#!/bin/sh\necho "{tool} $*" >>"{self.log}"\n')
            (fake / tool).chmod(0o755)
        (root / "config" / "beam").mkdir(parents=True)
        (root / "config" / "beam" / "config").write_text(
            'BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20"\nBEAM_TV_bedroom="lg 192.0.2.30"\n'
            'BEAM_TV_box="dlna 192.0.2.40"\n')
        self.fake = fake
        self.cwd = root / "videos"
        self.cwd.mkdir()
        self.env = {**os.environ, "BEAM_NO_CORE": "1", "BEAM_CORE_BIN": STUB_CORE,
                    "HOME": str(root), "XDG_CONFIG_HOME": str(root / "config"),
                    "XDG_STATE_HOME": str(root / "state"), "PATH": f"{fake}{os.pathsep}{os.environ['PATH']}"}
        for var in ("BEAM_TV", "BEAM_SONOS", "CAST_HOST", "LGTV_HOST"):
            self.env.pop(var, None)

    def tearDown(self):
        self.tmp.cleanup()

    def beam(self, *args):
        """What `beam ARGS` ran, one line per command: 'cast play movie.mkv'."""
        self.log.unlink(missing_ok=True)
        r = subprocess.run([str(BIN_DIR / "beam"), *args], capture_output=True, text=True, env=self.env,
                           cwd=self.cwd, timeout=60, check=False)
        self.assertEqual(r.returncode, 0, r.stderr)
        return self.log.read_text().splitlines() if self.log.exists() else []

    def test_files_and_links_play(self):
        self.assertEqual(self.beam("cast", "movie.mkv", "https://example.com/v"),
                         ["cast play movie.mkv https://example.com/v"])
        self.assertEqual(self.beam("cast", "--transcode", "movie.mkv"), ["cast play --transcode movie.mkv"])

    def test_queue_commands_go_to_cast(self):
        for args in (["pause"], ["resume"], ["toggle"], ["next"], ["prev"], ["jump", "3"], ["restart"],
                     ["remove", "2"], ["move", "2", "1"], ["clear"], ["stop"], ["status", "--json"],
                     ["quit"], ["add", "b.mkv"], ["seek", "+30"], ["--help"]):
            with self.subTest(args=args):
                self.assertEqual(self.beam("cast", *args), ["cast " + " ".join(args)])

    def test_a_command_wins_over_a_file_of_its_name(self):
        (self.cwd / "pause").write_text("")
        self.assertEqual(self.beam("cast", "pause"), ["cast pause"])
        self.assertEqual(self.beam("cast", "./pause"), ["cast play ./pause"])
        self.assertEqual(self.beam("cast", "prev"), ["cast prev"])

    def test_internal_commands_are_not_passed_on(self):
        self.assertEqual(self.beam("cast", "watch"), ["cast play watch"])

    def test_no_arguments_is_usage(self):
        r = subprocess.run([str(BIN_DIR / "beam"), "cast"], capture_output=True, text=True, env=self.env,
                           cwd=self.cwd, timeout=60, check=False)
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("usage: beam cast", r.stderr)

    def test_casting_only_tv(self):
        self.assertEqual(self.beam("-t", "box", "cast", "pause"), ["cast pause"])
        self.assertEqual(self.beam("-t", "box", "tv", "cast", "next"), ["cast next"])
        self.assertEqual(self.beam("-t", "box", "tv", "cast", "movie.mkv"), ["cast play movie.mkv"])

    def test_a_named_tv_reaches_the_queue_commands(self):
        # `beam -t NAME cast next` must reach the queue on NAME, not the current TV: cast reads BEAM_TV.
        (self.fake / "cast").write_text(f'#!/bin/sh\necho "cast [$BEAM_TV] $*" >>"{self.log}"\n')
        for args in (["next"], ["prev"], ["pause"], ["resume"], ["jump", "2"], ["restart"], ["status"],
                     ["movie.mkv"]):
            with self.subTest(args=args):
                want = "cast [bedroom] " + " ".join(["play", *args] if args == ["movie.mkv"] else args)
                self.assertEqual(self.beam("-t", "bedroom", "cast", *args), [want])
        self.assertEqual(self.beam("cast", "next"), ["cast [living] next"])
        self.assertEqual(self.beam("-t", "box", "cast", "next"), ["cast [box] next"])


class SpeakerPrecedenceTests(unittest.TestCase):
    def test_a_named_speaker_reaches_scene_steps(self):
        # Scene steps are child beams that read the config again; the speaker picked by
        # -s or the environment must be exported after the config, or the config's wins.
        with tempfile.TemporaryDirectory() as d:
            conf = pathlib.Path(d, "beam")
            conf.mkdir()
            (conf / "config").write_text("BEAM_SONOS=arc\n")
            script = ('want_sonos=bedroom; CONF="$1/beam/config"; LEARNED=/nonexistent\n'
                      + re.search(r"^set -a\n.*?^if \[\[ -n \$want_sonos \]\].*?\n",
                                  (BIN_DIR / "beam").read_text(), re.M | re.S).group(0)
                      + 'bash -c \'echo "$BEAM_SONOS"\'\n')
            out = subprocess.run(["bash", "-c", script, "bash", d], capture_output=True, text=True, check=True)
            self.assertEqual(out.stdout.strip(), "bedroom")


class DiscoverTests(unittest.TestCase):
    IP_JSON = json.dumps([
        {"ifname": "lo", "flags": ["UP"], "addr_info": [{"family": "inet", "local": "127.0.0.1", "prefixlen": 8}]},
        {"ifname": "wlan0", "flags": ["UP"], "addr_info": [{"family": "inet", "local": "192.168.8.194", "prefixlen": 24}]},
        {"ifname": "eth0", "flags": ["UP"], "addr_info": [{"family": "inet", "local": "10.1.2.3", "prefixlen": 16}]},
        {"ifname": "docker0", "flags": ["UP"], "addr_info": [{"family": "inet", "local": "172.17.0.1", "prefixlen": 16}]},
        {"ifname": "tailscale0", "flags": ["UP"], "addr_info": [{"family": "inet", "local": "100.64.0.1", "prefixlen": 32}]},
        {"ifname": "wlan1", "flags": ["DOWN"], "addr_info": [{"family": "inet", "local": "192.168.50.2", "prefixlen": 24}]},
    ])

    def test_local_networks_skip_virtual_and_narrow_big_ones(self):
        out = mock.Mock(stdout=self.IP_JSON)
        with mock.patch.object(discover.subprocess, "run", return_value=out) as run, \
             mock.patch.object(discover.shutil, "which", return_value="/usr/sbin/ip"):
            with mock.patch.dict(os.environ, {"BEAM_NO_DISCOVERY": "0"}):
                nets = [(str(n), ip) for n, ip in discover.local_networks()]
            self.assertEqual(nets, [("192.168.8.0/24", "192.168.8.194"), ("10.1.2.0/24", "10.1.2.3")])
            # BEAM_NO_DISCOVERY (every test run): no network to search, so nothing is searched
            run.reset_mock()
            self.assertEqual(discover.local_networks(), [])
            run.assert_not_called()

    def test_classify(self):
        lg_ssdp = {"st": {"urn:lge-com:service:webos-second-screen:1"}, "server": "WebOS/4.1.0 UPnP/1.0"}
        self.assertEqual(discover.classify("a", lg_ssdp, set(), {}), "lg")
        self.assertEqual(discover.classify("a", {}, {3001}, {}), "lg")  # remote port only, no SSDP
        self.assertEqual(discover.classify("a", {}, {8001}, {}), "samsung")
        bravia = {"manufacturer": "Sony Corporation", "av_transport": True}
        self.assertEqual(discover.classify("a", {}, {6466}, bravia), "androidtv")  # not just casting
        self.assertEqual(discover.classify("a", {}, {6466}, {}), "androidtv")
        self.assertEqual(discover.classify("a", {}, set(), {"manufacturer": "Sonos, Inc.", "av_transport": True}), "sonos")
        sony = {"manufacturer": "Sony Corporation", "av_transport": True}
        self.assertEqual(discover.classify("a", {}, set(), sony), "dlna")
        printer = {"manufacturer": "HP", "av_transport": False}
        self.assertIsNone(discover.classify("a", {}, set(), printer))

    @staticmethod
    def reply(body):
        r = mock.MagicMock()
        r.__enter__.return_value = r
        r.read.return_value = body.encode()
        return r

    def test_describe_cleans_names(self):
        fake = self.reply
        lg = ("<root><device><friendlyName>[LG] webOS TV OLED83C1PVA</friendlyName><manufacturer>LG Electronics."
              "</manufacturer><modelName>LG TV</modelName><serviceList><service>urn:schemas-upnp-org:service:"
              "AVTransport:1</service></serviceList></device></root>")
        sonos = ("<root><device><friendlyName>192.168.8.182 - Sonos Arc Ultra - RINCON_X</friendlyName>"
                 "<roomName>Living Room</roomName><manufacturer>Sonos, Inc.</manufacturer></device></root>")
        with mock.patch.object(discover._opener, "open", side_effect=[fake(lg), fake(sonos)]):
            d1, d2 = discover.describe("http://x/1", "x"), discover.describe("http://x/2", "x")
        self.assertEqual((d1["name"], d1["av_transport"]), ("LG webOS TV OLED83C1PVA", True))
        self.assertEqual(d2["name"], "Living Room")

    def test_describe_undoes_xml_escapes(self):
        xml = ("<root><device><friendlyName>Tom &amp; Jerry&#39;s &lt;Den&gt; TV</friendlyName>"
               "<manufacturer>A &amp; B</manufacturer><modelName>X&lt;1&gt;</modelName></device></root>")
        with mock.patch.object(discover._opener, "open", side_effect=[self.reply(xml)]):
            d = discover.describe("http://x/1", "x")
        self.assertEqual((d["name"], d["manufacturer"], d["model"]), ("Tom & Jerry's <Den> TV", "A & B", "X<1>"))

    def test_describe_only_fetches_from_the_device_that_answered(self):
        xml = "<root><friendlyName>TV</friendlyName></root>"
        with mock.patch.object(discover._opener, "open", return_value=self.reply(xml)) as opened:
            for bad in ("file:///etc/passwd", "ftp://192.0.2.5/d.xml", "http://192.0.2.99:80/d.xml",
                        "http://192.0.2.5@203.0.113.1/d.xml", "gopher://192.0.2.5/", "not a url"):
                self.assertEqual(discover.describe(bad, "192.0.2.5"), {}, bad)
            opened.assert_not_called()
            self.assertEqual(discover.describe("http://192.0.2.5:1400/d.xml", "192.0.2.5")["name"], "TV")
            opened.return_value.read.assert_called_once_with(discover.MAX_DESCRIPTION)

    def test_describe_over_http_follows_no_redirect_and_reads_no_more_than_the_cap(self):
        # The real opener, against a device on 127.0.0.1: a redirect could lead off it, and a
        # body past MAX_DESCRIPTION is read only up to it
        big = "<root><friendlyName>TV</friendlyName></root>" + " " * (discover.MAX_DESCRIPTION + 65536)

        class Device(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                if self.path == "/moved.xml":
                    self.send_response(302)
                    self.send_header("Location", f"http://127.0.0.1:{self.server.server_port}/d.xml")
                    self.send_header("Content-Length", "0")
                    self.end_headers()
                    return
                body = big.encode()
                self.send_response(200)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                with contextlib.suppress(OSError):   # the reader stops at the cap
                    self.wfile.write(body)

            def log_message(self, *args):
                pass
        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Device)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        base = f"http://127.0.0.1:{server.server_port}"
        self.assertEqual(discover.describe(f"{base}/moved.xml", "127.0.0.1"), {})
        self.assertEqual(discover.describe(f"{base}/d.xml", "127.0.0.1")["name"], "TV")

    def test_names_from_the_network_are_printable(self):
        xml = ("<root><friendlyName>Living\x1b]0;pwned\x07 Room\x1b[2J</friendlyName>"
               "<manufacturer>Evil\rCo\x00</manufacturer></root>")
        with mock.patch.object(discover._opener, "open", return_value=self.reply(xml)):
            d = discover.describe("http://192.0.2.5/d.xml", "192.0.2.5")
        for text in (d["name"], d["manufacturer"]):
            self.assertTrue(text.isprintable(), repr(text))
        self.assertEqual(d["manufacturer"], "Evil Co")
        bad = json.dumps({"device": {"name": "TV\x1b[31m", "modelName": "Q\x9b60"}})
        with mock.patch.object(discover._opener, "open", return_value=self.reply(bad)):
            self.assertEqual(discover.samsung_info("192.0.2.5")["name"], "TV[31m")

    def test_samsung_info_ignores_odd_replies(self):
        deep = "[" * 100000 + "]" * 100000  # overflows json's recursion; well under the size cap
        for body in ("[]", '"text"', "3", '{"device": "x"}', '{"device": null}', deep):
            with mock.patch.object(discover._opener, "open", return_value=self.reply(body)):
                self.assertEqual(discover.samsung_info("192.0.2.5"), {}, body[:20])
        good = '{"device": {"name": "Samsung Q60", "modelName": "QE55"}}'
        with mock.patch.object(discover._opener, "open", return_value=self.reply(good)) as opened, \
                mock.patch.object(discover.urllib.request, "urlopen") as urlopen:
            self.assertEqual(discover.samsung_info("192.0.2.5"),
                             {"name": "Samsung Q60", "model": "QE55", "manufacturer": "Samsung"})
        urlopen.assert_not_called()  # no redirect-following fetch
        self.assertEqual(opened.call_args.args[0], "http://192.0.2.5:8001/api/v2/")

    def test_opener_refuses_redirects(self):
        self.assertTrue(any(isinstance(h, discover._NoRedirect) for h in discover._opener.handlers))

    def test_discover_merges_and_orders_tvs_first(self):
        nets = [(ipaddress.ip_network("192.168.8.0/24"), "192.168.8.194")]
        ssdp = {"192.168.8.182": {"location": "http://s", "server": "", "st": set()},
                "192.168.8.30": {"location": "http://t", "server": "", "st": set()}}
        descs = {"http://s": {"name": "Living Room", "manufacturer": "Sonos, Inc.", "av_transport": True},
                 "http://t": {"name": "Bravia", "manufacturer": "Sony", "model": "KD-55", "av_transport": True}}
        with mock.patch.object(discover, "local_networks", return_value=nets), \
                mock.patch.object(discover, "ssdp_sweep", return_value=ssdp), \
                mock.patch.object(discover, "port_sweep", return_value={"192.168.8.6": {3001}}), \
                mock.patch.object(discover, "describe", side_effect=lambda loc, ip: descs[loc]):
            found = discover.discover()
        self.assertEqual([(d["ip"], d["kind"]) for d in found],
                         [("192.168.8.6", "lg"), ("192.168.8.30", "dlna"), ("192.168.8.182", "sonos")])
        self.assertEqual(found[0]["name"], "LG webOS TV")
        self.assertTrue(found[1]["can_cast"])
        self.assertFalse(found[1]["can_control"])


if __name__ == "__main__":
    unittest.main()


class SettingsTests(unittest.TestCase):
    """~/.config/beam/config: one file, shell syntax, and the move from the old layout."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        root = pathlib.Path(self.tmp.name)
        self.cfg, self.state = root / "config", root / "state"
        self.env = mock.patch.dict(os.environ, {"XDG_CONFIG_HOME": str(self.cfg), "XDG_STATE_HOME": str(self.state)})
        self.env.start()
        for k in ("BEAM_TV", "BEAM_TV_HOST", "BEAM_SONOS", "DLNA_PORT"):
            os.environ.pop(k, None)

    def tearDown(self):
        self.env.stop()
        self.tmp.cleanup()

    def write(self, rel, text):
        p = self.cfg / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text)
        return p

    def test_parse_reads_what_the_shell_reads(self):
        got = tvcommon.parse_settings(
            "# a comment\nBEAM_TV=lg\nexport BEAM_SONOS='192.168.1.5'  # the Arc\n"
            'BEAM_VIDEO_DIRS="$HOME/Videos:/srv"\n#BEAM_TV_MAC=aa\nnot a setting\n')
        self.assertEqual(got, {"BEAM_TV": "lg", "BEAM_SONOS": "192.168.1.5",
                               "BEAM_VIDEO_DIRS": os.path.expanduser("~") + "/Videos:/srv"})

    def test_save_replaces_uncomments_or_appends_and_keeps_comments(self):
        self.write("beam/config", "# mine\n# BEAM_SONOS=1.2.3.4\nBEAM_TV=samsung\n")
        tvcommon.save_setting("BEAM_SONOS", "10.0.0.9")
        tvcommon.save_setting("BEAM_TV", "lg")
        tvcommon.save_setting("BEAM_TV_HOST", "10.0.0.2")
        self.assertEqual((self.cfg / "beam/config").read_text(),
                         "# mine\nBEAM_SONOS=10.0.0.9\nBEAM_TV=lg\nBEAM_TV_HOST=10.0.0.2\n")
        tvcommon.save_setting("BEAM_TV_HOST", None)
        self.assertNotIn("BEAM_TV_HOST", tvcommon.settings())

    def test_environment_wins(self):
        self.write("beam/config", "DLNA_PORT=9000\n")
        self.assertEqual(tvcommon.setting("DLNA_PORT"), "9000")
        with mock.patch.dict(os.environ, {"DLNA_PORT": "9100"}):
            self.assertEqual(tvcommon.setting("DLNA_PORT"), "9100")

    def test_read_only_config_keeps_learned_values_beside_it(self):
        real = pathlib.Path(self.tmp.name) / "store" / "config"
        real.parent.mkdir()
        real.write_text("BEAM_SONOS=10.0.0.9\n")
        real.chmod(0o444)
        (self.cfg / "beam").mkdir(parents=True)
        (self.cfg / "beam" / "config").symlink_to(real)
        where = tvcommon.save_setting("BEAM_TV_HOST", "10.0.0.2")
        self.assertEqual(where, self.state / "beam" / "learned")
        self.assertEqual(real.read_text(), "BEAM_SONOS=10.0.0.9\n")
        self.assertEqual(tvcommon.settings(), {"BEAM_SONOS": "10.0.0.9", "BEAM_TV_HOST": "10.0.0.2"})

    def test_parse_keeps_single_quotes_literal(self):
        got = tvcommon.parse_settings("A='$HOME/x'\nB=\"$HOME/x\"\nC=$HOME/x\nD=\"$BEAM_NOPE\"\nE=it\\'s\n")
        home = os.path.expanduser("~")
        self.assertEqual(got, {"A": "$HOME/x", "B": home + "/x", "C": home + "/x", "D": "", "E": "it's"})
        # what save_setting writes reads back as itself, so saving it again changes nothing
        tvcommon.save_setting("BEAM_VIDEO_DIRS", "$HOME/odd dir")
        conf = self.cfg / "beam" / "config"
        before = (conf.read_text(), conf.stat().st_mtime_ns)
        self.assertEqual(tvcommon.settings()["BEAM_VIDEO_DIRS"], "$HOME/odd dir")
        tvcommon.save_setting("BEAM_VIDEO_DIRS", "$HOME/odd dir")
        self.assertEqual((conf.read_text(), conf.stat().st_mtime_ns), before)

    def test_double_quotes_end_a_variable_name(self):
        home = os.path.expanduser("~")
        got = tvcommon.parse_settings('A="$HOME"suffix\nB=$HOME"suffix"\nC="$HOME""$HOME"\nD="x$HOME"/y\n')
        self.assertEqual(got, {"A": home + "suffix", "B": home + "suffix", "C": home + home, "D": "x" + home + "/y"})

    @unittest.skipIf(os.geteuid() == 0, "root reads any file")
    def test_an_unreadable_config_is_never_overwritten(self):
        conf = self.write("beam/config", "BEAM_TV=living\nBEAM_SONOS=10.0.0.9\n")
        conf.chmod(0o200)  # writable, not readable
        try:
            with self.assertRaises(PermissionError):
                tvcommon.save_setting("BEAM_TV_HOST", "10.0.0.2")
        finally:
            conf.chmod(0o600)
        self.assertEqual(conf.read_text(), "BEAM_TV=living\nBEAM_SONOS=10.0.0.9\n")
        self.assertEqual([p.name for p in conf.parent.iterdir()], ["config"])  # no temp file left

    def test_a_linked_config_stays_a_link(self):
        real = pathlib.Path(self.tmp.name) / "dotfiles" / "beam-config"
        real.parent.mkdir()
        real.write_text("BEAM_TV=living\n")
        real.chmod(0o640)
        link = self.cfg / "beam" / "config"
        link.parent.mkdir(parents=True)
        link.symlink_to(real)
        self.assertEqual(tvcommon.save_setting("BEAM_TV", "bedroom"), link)
        self.assertTrue(link.is_symlink())
        self.assertEqual(real.read_text(), "BEAM_TV=bedroom\n")
        self.assertEqual(real.stat().st_mode & 0o777, 0o640)
        self.assertEqual([p.name for p in real.parent.iterdir()], ["beam-config"])  # nothing left beside it

    def test_every_real_line_changes_and_examples_stay(self):
        conf = self.write("beam/config", "# BEAM_TV=bedroom   (an example)\nBEAM_TV=living\nexport BEAM_TV=old\n")
        tvcommon.save_setting("BEAM_TV", "bedroom")
        self.assertEqual(conf.read_text(), "# BEAM_TV=bedroom   (an example)\nBEAM_TV=bedroom\n")
        self.assertEqual(tvcommon.settings()["BEAM_TV"], "bedroom")
        tvcommon.save_setting("BEAM_TV", None)
        self.assertEqual(conf.read_text(), "# BEAM_TV=bedroom   (an example)\n")
        self.assertNotIn("BEAM_TV", tvcommon.settings())

    def read_only_config(self, text):
        real = pathlib.Path(self.tmp.name) / "store" / "config"
        real.parent.mkdir()
        real.write_text(text)
        real.chmod(0o444)
        (self.cfg / "beam").mkdir(parents=True)
        (self.cfg / "beam" / "config").symlink_to(real)
        return real

    def test_forget_on_a_read_only_config_fails_before_deleting_keys(self):
        self.read_only_config('BEAM_TV=living\nBEAM_TV_living="lg 10.0.0.2"\nBEAM_TV_bedroom="lg 10.0.0.3"\n')
        key = self.cfg / "beam" / "keys" / "bedroom.lg-client-key"
        tvcommon.write_private(key, "secret")
        with self.assertRaisesRegex(ValueError, "read-only"):
            tvcommon.forget_tv("bedroom")
        self.assertTrue(key.exists())
        with self.assertRaisesRegex(ValueError, "read-only"):
            tvcommon.use_tv("bedroom")
        self.assertEqual(tvcommon.settings()["BEAM_TV"], "living")
        self.assertFalse((self.state / "beam" / "learned").exists())

    def test_forget_and_use_still_work_for_what_was_learned(self):
        self.read_only_config('BEAM_TV_living="lg 10.0.0.2"\n')
        tvcommon.add_tv("bedroom", "lg", "10.0.0.3", make_default=False)
        self.assertEqual(tvcommon.use_tv("bedroom"), "bedroom")
        self.assertEqual(tvcommon.forget_tv("bedroom"), "bedroom")
        self.assertEqual(list(tvcommon.tvs()), ["living"])

    def test_write_private_never_leaves_a_partial_key(self):
        key = self.cfg / "beam" / "keys" / "tv.lg-client-key"
        tvcommon.write_private(key, "old")
        key.chmod(0o644)
        with mock.patch.object(tvcommon.os, "replace", side_effect=OSError("disk full")):
            with self.assertRaises(OSError):
                tvcommon.write_private(key, "new")
        self.assertEqual(key.read_text(), "old")       # the old key is whole
        self.assertEqual([p.name for p in key.parent.iterdir()], [key.name])  # no temp file left
        tvcommon.write_private(key, "new")
        self.assertEqual((key.read_text(), key.stat().st_mode & 0o777, key.parent.stat().st_mode & 0o777),
                         ("new", 0o600, 0o700))

    def test_many_tvs_and_speakers(self):
        self.write("beam/config", "BEAM_TV=living\n"
                   'BEAM_TV_living="lg 10.0.0.2 mac=aa:bb:cc:dd:ee:ff sonos=arc"\n'
                   'BEAM_TV_bedroom="androidtv 10.0.0.3"\n'
                   "BEAM_TV_HOST=not-a-tv\n"  # uppercase: not a TV name
                   "BEAM_SONOS_arc=10.0.0.9\nBEAM_SONOS_kitchen=10.0.0.10\n")
        self.assertEqual(list(tvcommon.tvs()), ["living", "bedroom"])
        self.assertEqual(tvcommon.speakers(), {"arc": "10.0.0.9", "kitchen": "10.0.0.10"})
        living = tvcommon.resolve_tv()
        self.assertEqual((living["name"], living["kind"], living["host"], living["sonos"]),
                         ("living", "lg", "10.0.0.2", "arc"))
        self.assertEqual(tvcommon.resolve_tv("bed")["name"], "bedroom")  # a unique prefix
        self.assertEqual(tvcommon.resolve_tv("androidtv")["name"], "bedroom")  # the only one of a kind
        with self.assertRaises(LookupError):
            tvcommon.resolve_tv("garage")
        with mock.patch.dict(os.environ, {"BEAM_TV": "bedroom"}):
            self.assertEqual(tvcommon.tv_brand(), "androidtv")
            self.assertEqual(tvcommon.tv_conf("lg"), {})  # the current TV is another kind
        self.assertEqual(tvcommon.resolve_sonos(tv=living), ("arc", "10.0.0.9"))
        self.assertEqual(tvcommon.resolve_sonos("kit", tv=living), ("kitchen", "10.0.0.10"))
        self.assertEqual(tvcommon.resolve_sonos("10.0.0.10"), ("kitchen", "10.0.0.10"))
        self.assertEqual(tvcommon.resolve_sonos(tv=tvcommon.resolve_tv("bedroom")), (None, None))
        # Each TV has its own pairing key
        self.assertEqual(tvcommon.tv_secret("lg", "client-key").name, "living.lg-client-key")
        with mock.patch.dict(os.environ, {"BEAM_TV": "bedroom"}):
            self.assertEqual(tvcommon.tv_secret("lg", "client-key").name, "lg.lg-client-key")

    def test_learning_updates_only_the_current_tv(self):
        tvcommon.save_tv_conf("lg", host="10.0.0.2", mac="aa:bb:cc:dd:ee:ff")  # the first TV is added
        self.assertEqual(tvcommon.tv_conf("lg"), {"name": "lg", "host": "10.0.0.2", "mac": "aa:bb:cc:dd:ee:ff"})
        self.assertEqual(tvcommon.settings()["BEAM_TV"], "lg")
        tvcommon.save_tv_conf("samsung", host="10.0.0.3")  # a different kind: ignored
        self.assertEqual(list(tvcommon.tvs()), ["lg"])
        tvcommon.save_tv_conf("lg", host="10.0.0.7")  # it moved
        self.assertEqual(tvcommon.tvs()["lg"]["host"], "10.0.0.7")
        name = tvcommon.adopt_tv("samsung", "10.0.0.3")  # `samsungtv pair <ip>`
        self.assertEqual((name, tvcommon.settings()["BEAM_TV"]), ("samsung", "samsung"))
        self.assertEqual(tvcommon.name_for("lg", "10.0.0.8"), "lg2")
        self.assertEqual(tvcommon.name_for("lg", "10.0.0.7"), "lg")

    def test_add_use_link_forget(self):
        tvcommon.add_tv("living", "lg", "10.0.0.2")
        tvcommon.add_tv("bedroom", "googletv", "10.0.0.3", make_default=False)
        self.assertEqual(tvcommon.resolve_tv()["name"], "living")
        self.assertEqual(tvcommon.tvs()["bedroom"]["kind"], "androidtv")
        tvcommon.add_sonos("arc", "10.0.0.9")
        tvcommon.link_sonos("living", "arc")
        tvcommon.save_tv_conf("lg", mac="aa:bb:cc:dd:ee:ff")
        tvcommon.add_tv("living", "lg", "10.0.0.2")  # set up again: keeps its MAC and speaker
        self.assertEqual(tvcommon.tvs()["living"], {"name": "living", "kind": "lg", "host": "10.0.0.2",
                                                    "mac": "aa:bb:cc:dd:ee:ff", "sonos": "arc"})
        key = tvcommon.tv_secret("lg", "client-key")
        tvcommon.write_private(key, "K")
        tvcommon.use_tv("bed")
        self.assertEqual(tvcommon.resolve_tv()["name"], "bedroom")
        tvcommon.use_tv("living")
        tvcommon.forget_tv("living")
        self.assertFalse(key.exists())
        self.assertEqual(tvcommon.settings()["BEAM_TV"], "bedroom")
        with self.assertRaises(ValueError):
            tvcommon.add_tv("Living Room", "lg", "10.0.0.2")
        self.assertEqual(tvcommon.slug("Living Room"), "living_room")

    def test_read_only_config_learns_beside_it_field_by_field(self):
        real = pathlib.Path(self.tmp.name) / "store" / "config"
        real.parent.mkdir()
        real.write_text('BEAM_TV=living\nBEAM_TV_living="lg 10.0.0.2 sonos=arc"\n')
        real.chmod(0o444)
        (self.cfg / "beam").mkdir(parents=True)
        (self.cfg / "beam" / "config").symlink_to(real)
        tvcommon.save_tv_conf("lg", mac="aa:bb:cc:dd:ee:ff")
        self.assertEqual(real.read_text(), 'BEAM_TV=living\nBEAM_TV_living="lg 10.0.0.2 sonos=arc"\n')
        self.assertEqual(tvcommon.tvs()["living"]["mac"], "aa:bb:cc:dd:ee:ff")
        self.assertEqual(tvcommon.tvs()["living"]["sonos"], "arc")  # the config's fields stay

    def test_migrates_the_old_layout_once(self):
        self.write("media/config", "# living room\nMEDIA_TV=lg\nMEDIA_SONOS=10.0.0.9\nTV_SCREEN_SCALE=1\n")
        self.write("media/scenes/movie", "tv on\n")
        self.write("lgtv/config.json", '{"host": "10.0.0.2", "mac": "aa:bb:cc:dd:ee:ff"}')
        self.write("lgtv/client-key", "KEY")
        self.write("lgtv/devmode-token", "TOK\n")
        long_ago = time.time() - 30 * 86400   # the TV last took this key a month ago
        os.utime(self.cfg / "lgtv/client-key", (long_ago, long_ago))
        with mock.patch("sys.stderr"):
            tv = tvcommon.resolve_tv()
        self.assertEqual(tv, {"name": "lg", "kind": "lg", "host": "10.0.0.2", "mac": "aa:bb:cc:dd:ee:ff", "sonos": "sonos"})
        self.assertEqual(tvcommon.speakers(), {"sonos": "10.0.0.9"})
        text = (self.cfg / "beam/config").read_text()
        self.assertTrue(text.startswith("# living room\nTV_SCREEN_SCALE=1\n"), text)
        self.assertNotIn("MEDIA_", text)
        key = tvcommon.tv_secret("lg", "client-key")
        self.assertEqual(key.read_text(), "KEY")
        self.assertEqual(stat.S_IMODE(key.stat().st_mode), 0o600)
        self.assertAlmostEqual(key.stat().st_mtime, long_ago, delta=1)   # copying isn't taking
        self.assertEqual(tvcommon.tv_secret("lg", "devmode-token").read_text(), "TOK\n")
        self.assertEqual((self.cfg / "beam/scenes/movie").read_text(), "tv on\n")
        self.write("media/config", "MEDIA_SONOS=10.0.0.99\n")  # once: not brought over again
        self.assertEqual(tvcommon.speakers(), {"sonos": "10.0.0.9"})

    def test_migration_fills_in_around_a_config_dotfiles_put_there_first(self):
        self.write("media/config", "MEDIA_SONOS=10.0.0.9\n")
        self.write("lgtv/config.json", '{"host": "10.0.0.2"}')
        self.write("lgtv/client-key", "KEY")
        self.write("beam/config", 'BEAM_TV=living\nBEAM_TV_living="lg 10.0.0.2 sonos=arc"\nBEAM_SONOS_arc=10.0.0.9\n')
        self.write("beam/scenes/mine", "tv off\n")
        with mock.patch("sys.stderr"):
            self.assertEqual(list(tvcommon.tvs()), ["living"])
        self.assertEqual((self.cfg / "beam/keys/living.lg-client-key").read_text(), "KEY")  # the key, for its TV
        self.assertEqual(tvcommon.speakers(), {"arc": "10.0.0.9"})  # no second copy of the speaker
        self.assertFalse((self.cfg / "beam/scenes/movie").exists())
        self.assertFalse((self.state / "beam" / "learned").exists())

    def test_migrates_dlna_and_samsung(self):
        self.write("media/config", "MEDIA_TV=dlna\nCAST_HOST=10.0.0.7\n")
        with mock.patch("sys.stderr"):
            self.assertEqual(tvcommon.resolve_tv(), {"name": "tv", "kind": "dlna", "host": "10.0.0.7"})
        self.tearDown()
        self.setUp()
        self.write("samsungtv/config.json", '{"host": "10.0.0.4", "mac": "11:22:33:44:55:66"}')
        self.write("samsungtv/token", "T")
        self.write("media/config", "MEDIA_TV=samsung\n")
        with mock.patch("sys.stderr"):
            self.assertEqual(tvcommon.tv_conf("samsung"), {"name": "samsung", "host": "10.0.0.4", "mac": "11:22:33:44:55:66"})
        self.assertEqual(tvcommon.tv_secret("samsung", "token").read_text(), "T")

    def test_migrating_a_managed_config_leaves_it_and_keeps_working(self):
        real = pathlib.Path(self.tmp.name) / "store" / "config"
        real.parent.mkdir()
        real.write_text("MEDIA_SONOS=10.0.0.9\nTV_SCREEN_SCALE=1\n")
        real.chmod(0o444)
        (self.cfg / "media").mkdir(parents=True)
        (self.cfg / "media" / "config").symlink_to(real)
        self.write("lgtv/config.json", '{"host": "10.0.0.2"}')
        with mock.patch("sys.stderr") as err:
            s = tvcommon.settings()
        self.assertEqual(tvcommon.speakers(s), {"sonos": "10.0.0.9"})
        self.assertEqual(tvcommon.resolve_tv(s=s)["host"], "10.0.0.2")
        self.assertEqual(s["TV_SCREEN_SCALE"], "1")
        self.assertFalse((self.cfg / "beam" / "config").exists())
        self.assertIn("managed by another tool", "".join(str(c) for c in err.write.call_args_list))

    def test_cli(self):
        script = str(SHARE_DIR / "tvcommon.py")
        env = os.environ.copy()
        run = lambda *a: __import__("subprocess").run(  # noqa: E731
            [sys.executable, "-B", script, *a], capture_output=True, text=True, env=env, check=False)
        run("add-tv", "living", "lg", "10.0.0.2")
        run("add-tv", "bedroom", "googletv", "10.0.0.3", "--keep-default")
        run("add-sonos", "arc", "10.0.0.9")
        run("link", "living", "arc")
        out = run("env").stdout
        self.assertIn("BEAM_TV=living\nBEAM_TV_KIND=lg\nBEAM_TV_HOST=10.0.0.2\nBEAM_SONOS_NAME=arc\n", out)
        self.assertIn("BEAM_SONOS_HOST=10.0.0.9", run("env", "--tv", "living").stdout)
        self.assertIn("BEAM_TV_KIND=androidtv", run("env", "--tv", "bed").stdout)
        bad = run("env", "--tv", "garage")
        self.assertEqual(bad.returncode, 2)
        self.assertIn("no TV called", bad.stderr)
        self.assertEqual(json.loads(run("tvs", "--json").stdout)[0]["current"], True)
        self.assertEqual(run("use", "bed").stdout, "bedroom\n")
        self.assertEqual(run("get", "BEAM_TV").stdout, "bedroom\n")
        self.assertEqual(run("get", "NOPE").returncode, 1)


class FakeAndroidRemote:
    """Stands in for androidtvremote2.AndroidTVRemote: a TV whose volume follows the keys."""

    def __init__(self, level=10, maximum=100, muted=False, on=True, app="com.netflix.ninja"):
        self.volume_info = {"level": level, "max": maximum, "muted": muted}
        self.is_on, self.current_app = on, app
        self.device_info = {"manufacturer": "Sony", "model": "BRAVIA 4K"}
        self.keys, self.launched, self.texts = [], [], []

    def send_key_command(self, code, direction="SHORT"):
        if code == "BOGUS":
            raise ValueError(code)  # as androidtvremote2 does for a name it doesn't know
        self.keys.append(code)
        v = self.volume_info
        if code == "VOLUME_UP":
            v["level"] = min(v["max"], v["level"] + 1)
        elif code == "VOLUME_DOWN":
            v["level"] = max(0, v["level"] - 1)
        elif code == "VOLUME_MUTE":
            v["muted"] = not v["muted"]

    def send_launch_app_command(self, link):
        self.launched.append(link)

    def send_text(self, text):
        self.texts.append(text)

    def add_is_on_updated_callback(self, cb):
        pass

    def add_current_app_updated_callback(self, cb):
        pass

    def disconnect(self):
        pass


class AndroidTvTests(unittest.TestCase):
    def run_cmd(self, fn, args, fake, save=None, sleep=None):
        def init(self, h=None):
            self.host, self.r, self.pressed, self.launched = "192.0.2.30", fake, False, None

        async def enter(self):
            return self

        out = io.StringIO()
        with mock.patch.object(androidtv_mod.TV, "__init__", init), \
                mock.patch.object(androidtv_mod.TV, "__aenter__", enter), \
                mock.patch.object(androidtv_mod.asyncio, "sleep", sleep or mock.AsyncMock()), \
                mock.patch.object(androidtv_mod.tvcommon, "save_tv_conf", save or mock.Mock()), \
                contextlib.redirect_stdout(out):
            asyncio.run(fn(args))
        return out.getvalue()

    def test_key_names_shared_with_lgtv_and_the_bar(self):
        for ours, android in {"UP": "DPAD_UP", "ENTER": "DPAD_CENTER", "BACK": "BACK", "RETURN": "BACK",
                              "VOLUMEUP": "VOLUME_UP", "volume_up": "VOLUME_UP", "MUTE": "VOLUME_MUTE",
                              "PAUSE": "MEDIA_PAUSE", "KEYCODE_SETTINGS": "SETTINGS", "TV_INPUT_HDMI_2": "TV_INPUT_HDMI_2",
                              "7": "7", "DPAD_UP": "DPAD_UP"}.items():
            self.assertEqual(androidtv_mod.key_code(ours), android, ours)

    def test_find_app(self):
        self.assertEqual(androidtv_mod.find_app("netflix"), "com.netflix.ninja")
        self.assertEqual(androidtv_mod.find_app("Prime Video"), "com.amazon.amazonvideo.livingroom")
        self.assertEqual(androidtv_mod.find_app("disney"), "com.disney.disneyplus")  # a unique prefix
        self.assertEqual(androidtv_mod.find_app("youtube"), "com.google.android.youtube.tv")  # exact beats prefix
        self.assertEqual(androidtv_mod.find_app("com.example.app"), "com.example.app")
        with self.assertRaises(ValueError):
            androidtv_mod.find_app("no such app")  # unknown: not sent to the Play Store
        self.assertEqual(androidtv_mod.youtube_link("https://youtu.be/dQw4w9WgXcQ"),
                         "https://www.youtube.com/watch?v=dQw4w9WgXcQ")

    def test_volume_steps_to_a_number(self):
        fake = FakeAndroidRemote(level=10)
        self.assertEqual(self.run_cmd(androidtv_mod.cmd_vol, ["14"], fake).strip(), "14")
        self.assertEqual(fake.keys, ["VOLUME_UP"] * 4)
        fake.keys.clear()
        self.run_cmd(androidtv_mod.cmd_vol, ["2"], fake)
        self.assertEqual(fake.keys, ["VOLUME_DOWN"] * 12)
        self.assertEqual(self.run_cmd(androidtv_mod.cmd_vol, ["500"], fake).strip(), "100")  # clamped to max

    def test_mute_only_toggles_when_needed(self):
        fake = FakeAndroidRemote(muted=True)
        self.run_cmd(lambda a: androidtv_mod.cmd_mute(a, True), [], fake)
        self.assertEqual(fake.keys, [])
        self.run_cmd(lambda a: androidtv_mod.cmd_mute(a, False), [], fake)
        self.assertEqual(fake.keys, ["VOLUME_MUTE"])

    def test_status_in_the_shared_format(self):
        out = self.run_cmd(androidtv_mod.cmd_status, [], FakeAndroidRemote(level=12, muted=True))
        self.assertIn("power:   Active", out)
        self.assertIn("app:     com.netflix.ninja", out)
        self.assertIn("volume:  12 (muted)", out)
        with self.assertRaises(SystemExit):  # off: scripts waiting for the TV need it on
            self.run_cmd(androidtv_mod.cmd_status, [], FakeAndroidRemote(on=False))

    def test_launching(self):
        fake = FakeAndroidRemote()
        self.run_cmd(androidtv_mod.cmd_app, ["netflix"], fake)
        self.run_cmd(androidtv_mod.cmd_youtube, ["dQw4w9WgXcQ"], fake)
        self.run_cmd(androidtv_mod.cmd_type, ["--enter", "hello", "world"], fake)
        self.assertEqual(fake.launched, ["com.netflix.ninja", "https://www.youtube.com/watch?v=dQw4w9WgXcQ"])
        self.assertEqual((fake.texts, fake.keys), (["hello world"], ["DPAD_CENTER"]))

    def test_status_keeps_the_configured_tv_under_an_address_override(self):
        save = mock.Mock()
        with mock.patch.dict(os.environ, {"ANDROIDTV_HOST": "192.0.2.77"}):
            self.run_cmd(androidtv_mod.cmd_status, [], FakeAndroidRemote(), save)
        save.assert_not_called()
        with mock.patch.dict(os.environ):
            os.environ.pop("ANDROIDTV_HOST", None)
            self.run_cmd(androidtv_mod.cmd_status, [], FakeAndroidRemote(), save)
        save.assert_called_once_with("androidtv", host="192.0.2.30")

    def test_waits_longer_before_closing_after_keys(self):
        # the TV drops keys it hasn't handled when the connection closes (seen on the emulator)
        for args, fn, want in (([], androidtv_mod.cmd_status, 0.05), (["UP"], androidtv_mod.cmd_key, 0.6)):
            sleep = mock.AsyncMock()

            def init(self, h=None):
                self.host, self.r, self.pressed, self.launched = "192.0.2.30", FakeAndroidRemote(), False, None

            async def enter(self):
                return self

            with mock.patch.object(androidtv_mod.TV, "__init__", init), \
                    mock.patch.object(androidtv_mod.TV, "__aenter__", enter), \
                    mock.patch.object(androidtv_mod.asyncio, "sleep", sleep), \
                    mock.patch.object(androidtv_mod.tvcommon, "save_tv_conf"), \
                    contextlib.redirect_stdout(io.StringIO()):
                asyncio.run(fn(args))
            self.assertEqual(sleep.await_args_list[-1].args, (want,), fn.__name__)

    def test_pipe_wakes_only_a_tv_known_to_be_off(self):
        for on, want in ((False, ["POWER"]), (None, []), (True, [])):
            fake = FakeAndroidRemote(on=on)
            r, w = os.pipe()
            os.write(w, b"wake\n")
            os.close(w)
            with os.fdopen(r, "rb") as stdin, mock.patch.object(androidtv_mod.sys, "stdin", stdin):
                self.run_cmd(androidtv_mod.cmd_pipe, [], fake)
            self.assertEqual(fake.keys, want, on)

    def pipe(self, fake, lines, sleep=None):
        r, w = os.pipe()
        os.write(w, lines)
        os.close(w)
        with os.fdopen(r, "rb") as stdin, mock.patch.object(androidtv_mod.sys, "stdin", stdin):
            self.run_cmd(androidtv_mod.cmd_pipe, [], fake, sleep=sleep)

    def test_pipe_wakes_once_until_the_tv_says_it_is_on(self):
        # POWER toggles, and is_on only changes when the TV reports it: a second wake before
        # that report would put the TV back to sleep
        fake = FakeAndroidRemote(on=False)
        self.pipe(fake, b"wake\nwake\nwake\n")
        self.assertEqual(fake.keys, ["POWER"])

        class Reporting(FakeAndroidRemote):  # says it's on, then goes back to standby
            def add_is_on_updated_callback(self, cb):
                self.report = cb

            def send_key_command(self, code, direction="SHORT"):
                super().send_key_command(code, direction)
                self.report(True)
                self.is_on = False
                self.report(False)

        fake = Reporting(on=False)
        self.pipe(fake, b"wake\nwake\n")
        self.assertEqual(fake.keys, ["POWER", "POWER"])  # answered, so the next wake is a new one

    def test_text_waits_like_keys_before_closing(self):
        sleep = mock.AsyncMock()
        self.pipe(FakeAndroidRemote(), b"text hello\n", sleep=sleep)
        self.assertEqual(sleep.await_args_list[-1].args, (0.6,))

    def test_power_goes_through_the_power_key(self):
        # Google's remote service ignores SLEEP and WAKEUP from a phone remote (found on the
        # Google TV emulator); POWER toggles, so it's only sent when the state needs changing
        on, off = FakeAndroidRemote(on=True), FakeAndroidRemote(on=False)
        self.run_cmd(androidtv_mod.cmd_off, [], on)
        self.run_cmd(androidtv_mod.cmd_off, [], off)
        self.assertEqual((on.keys, off.keys), (["POWER"], []))
        on.keys.clear()
        with mock.patch.dict(os.environ):
            os.environ.pop("ANDROIDTV_HOST", None)
            self.run_cmd(androidtv_mod.cmd_on, [], on)
            self.run_cmd(androidtv_mod.cmd_on, [], off)
        self.assertEqual((on.keys, off.keys), ([], ["POWER"]))
        # a TV that hasn't said whether it's on: POWER could turn it off, so nothing is pressed
        unknown = FakeAndroidRemote(on=None)
        self.run_cmd(androidtv_mod.cmd_off, [], unknown)
        with mock.patch.dict(os.environ), self.assertRaises(SystemExit):
            os.environ.pop("ANDROIDTV_HOST", None)
            self.run_cmd(androidtv_mod.cmd_on, [], unknown)
        self.assertEqual(unknown.keys, [])

    def test_a_link_the_tv_refuses_fails(self):
        # the TV answers a launch it can't do with an error message, which androidtvremote2 logs
        class Refusing(FakeAndroidRemote):
            def send_launch_app_command(self, link):
                super().send_launch_app_command(link)
                androidtv_mod.logging.getLogger("androidtvremote2").error(
                    "Received an error from the device: %s", f'remote_app_link_launch_request {{ app_link: "{link}" }}')

        fake = Refusing()
        lib = androidtv_mod.logging.getLogger("androidtvremote2")
        with mock.patch.object(lib, "handlers", [androidtv_mod.DEVICE_ERRORS]), \
                mock.patch.object(lib, "propagate", False), self.assertRaises(SystemExit) as cm:
            self.run_cmd(androidtv_mod.cmd_app, ["netflix"], fake)
        self.assertIn("couldn't open com.netflix.ninja", str(cm.exception.code))
        self.assertIn("Play Store", str(cm.exception.code))
        self.assertEqual(androidtv_mod.DEVICE_ERRORS.seen, [])

    def test_pipe_says_device_errors_as_they_come(self):
        # a bar remote session can last hours: an error the TV reports is said at once, not
        # kept until the session ends
        class Erring(FakeAndroidRemote):
            def send_key_command(self, code, direction="SHORT"):
                super().send_key_command(code, direction)
                androidtv_mod.logging.getLogger("androidtvremote2").error("Received an error from the device: %s", "x")

        lib = androidtv_mod.logging.getLogger("androidtvremote2")
        err = io.StringIO()
        with mock.patch.object(lib, "handlers", [androidtv_mod.DEVICE_ERRORS]), \
                mock.patch.object(lib, "propagate", False), mock.patch.object(androidtv_mod.sys, "stderr", err):
            self.pipe(Erring(), b"key UP\n")
        self.assertIn("the TV reported an error: Received an error from the device: x", err.getvalue())
        self.assertEqual(androidtv_mod.DEVICE_ERRORS.seen, [])
        self.assertFalse(androidtv_mod.DEVICE_ERRORS.live)

    def test_a_refusal_in_the_last_wait_still_fails(self):
        lib = androidtv_mod.logging.getLogger("androidtvremote2")
        waits = []

        async def sleep(t):
            waits.append(t)
            if len(waits) == 20:  # the TV answers during the last of launch's waits
                lib.error("Received an error from the device: %s", "remote_app_link_launch_request {}")

        with mock.patch.object(lib, "handlers", [androidtv_mod.DEVICE_ERRORS]), \
                mock.patch.object(lib, "propagate", False), self.assertRaises(SystemExit) as cm:
            self.run_cmd(androidtv_mod.cmd_app, ["netflix"], FakeAndroidRemote(), sleep=sleep)
        self.assertIn("couldn't open", str(cm.exception.code))

    def test_a_refusal_while_closing_still_fails(self):
        # the TV's refusal can arrive after launch() stopped waiting, while the connection closes
        lib = androidtv_mod.logging.getLogger("androidtvremote2")
        waits = []

        async def sleep(t):
            waits.append(t)
            if len(waits) == 21:  # the close's wait, after launch's twenty
                lib.error("Received an error from the device: %s", "remote_app_link_launch_request {}")

        err = io.StringIO()
        with mock.patch.object(lib, "handlers", [androidtv_mod.DEVICE_ERRORS]), \
                mock.patch.object(lib, "propagate", False), mock.patch.object(androidtv_mod.sys, "stderr", err), \
                self.assertRaises(SystemExit) as cm:
            self.run_cmd(androidtv_mod.cmd_app, ["netflix"], FakeAndroidRemote(), sleep=sleep)
        self.assertEqual(len(waits), 21)
        self.assertIn("couldn't open com.netflix.ninja", str(cm.exception.code))
        self.assertNotIn("reported an error", err.getvalue())  # said once, as the failure
        self.assertEqual(androidtv_mod.DEVICE_ERRORS.seen, [])

    def test_a_late_refusal_keeps_an_earlier_failure(self):
        # an exception already on its way out of the `async with` is not replaced
        lib = androidtv_mod.logging.getLogger("androidtvremote2")

        async def body(args):
            async with androidtv_mod.TV() as tv:
                await tv.launch("com.netflix.ninja")
                lib.error("Received an error from the device: %s", "remote_app_link_launch_request {}")
                raise RuntimeError("first")

        with mock.patch.object(lib, "handlers", [androidtv_mod.DEVICE_ERRORS]), \
                mock.patch.object(lib, "propagate", False), mock.patch.object(androidtv_mod.sys, "stderr", io.StringIO()), \
                self.assertRaisesRegex(RuntimeError, "first"):
            self.run_cmd(body, [], FakeAndroidRemote())
        self.assertEqual(androidtv_mod.DEVICE_ERRORS.seen, [])

    def test_pairing_under_androidtv_host_saves_no_tv(self):
        lib = types.ModuleType("androidtvremote2")
        lib.CannotConnect, lib.ConnectionClosed, lib.InvalidAuth = (type(n, (Exception,), {}) for n in
                                                                    ("CannotConnect", "ConnectionClosed", "InvalidAuth"))
        r = mock.Mock(async_get_name_and_mac=mock.AsyncMock(return_value=("BRAVIA", "aa:bb:cc:dd:ee:ff")),
                      async_start_pairing=mock.AsyncMock(), async_finish_pairing=mock.AsyncMock())
        for env, args, saved in (({"ANDROIDTV_HOST": "192.0.2.77"}, [], False),   # one run, at another TV
                                 ({}, [], True),                                    # the configured TV
                                 ({"ANDROIDTV_HOST": "192.0.2.30"}, [], True),      # ...named by its address
                                 ({"ANDROIDTV_HOST": "192.0.2.77"}, ["192.0.2.40"], True)):   # pair <ip>
            with self.subTest(env=env, args=args), mock.patch.dict(sys.modules, {"androidtvremote2": lib}), \
                    mock.patch.object(androidtv_mod, "remote", return_value=r), \
                    mock.patch.object(androidtv_mod, "make_cert", mock.AsyncMock()), \
                    mock.patch.object(androidtv_mod.tvcommon, "tv_conf", return_value={"host": "192.0.2.30"}), \
                    mock.patch.object(androidtv_mod.tvcommon, "adopt_tv") as adopt, \
                    mock.patch.object(androidtv_mod.tvcommon, "save_tv_conf") as save, \
                    mock.patch("builtins.input", return_value="ABC123"), mock.patch.dict(os.environ), \
                    contextlib.redirect_stdout(io.StringIO()) as out:
                os.environ.pop("ANDROIDTV_HOST", None)
                os.environ.update(env)
                asyncio.run(androidtv_mod.cmd_pair(args))
                self.assertEqual((adopt.called, save.called), (saved, saved))
                if saved:
                    self.assertEqual(out.getvalue().splitlines()[-1], "paired.")
                    save.assert_called_once_with("androidtv", mac="aa:bb:cc:dd:ee:ff")   # its MAC, for waking it
                else:   # it says so, and how to set that TV up
                    self.assertIn("paired; not saved, since ANDROIDTV_HOST names a TV other than the one set up",
                                  out.getvalue())
                    self.assertIn("androidtv pair <ip>", out.getvalue())

    def test_ports_from_the_config_line(self):
        conf = {"host": "127.0.0.1", "api_port": "16466", "pair_port": "16467"}
        with mock.patch.object(androidtv_mod.tvcommon, "tv_conf", return_value=conf):
            self.assertEqual(androidtv_mod.ports("127.0.0.1"), {"api_port": 16466, "pair_port": 16467})
            # another address (ANDROIDTV_HOST, androidtv pair <ip>) is a real TV on the usual ports
            self.assertEqual(androidtv_mod.ports("192.0.2.30"), {"api_port": 6466, "pair_port": 6467})
        for bad in ("x", "0", "65536", "²", "６４６６", "-1", ""):
            if bad == "":
                continue  # an empty field is just not set
            with mock.patch.object(androidtv_mod.tvcommon, "tv_conf", return_value={"host": "h", "api_port": bad}), \
                    self.assertRaises(SystemExit, msg=bad):
                androidtv_mod.ports("h")
        self.assertEqual(tvcommon.parse_tv("androidtv 127.0.0.1 api_port=16466")["api_port"], "16466")

    def test_unknown_key(self):
        fake = FakeAndroidRemote()
        with self.assertRaises(ValueError):
            androidtv_mod.TV.key(mock.Mock(r=fake), "bogus")
        with self.assertRaises(SystemExit) as cm:  # the command line still says so and stops
            self.run_cmd(androidtv_mod.cmd_key, ["bogus"], fake)
        self.assertIn("unknown key", str(cm.exception.code))

    def test_pipe_skips_a_bad_line(self):
        fake = FakeAndroidRemote()
        r, w = os.pipe()
        os.write(w, b"key bogus\nkey UP\nenter\n")
        os.close(w)
        err = io.StringIO()
        with os.fdopen(r, "rb") as stdin, mock.patch.object(androidtv_mod.sys, "stdin", stdin), \
                contextlib.redirect_stderr(err):
            out = self.run_cmd(androidtv_mod.cmd_pipe, [], fake)
        self.assertEqual(fake.keys, ["DPAD_UP", "DPAD_CENTER"])  # the session went on
        self.assertIn("unknown key", err.getvalue())
        self.assertIn('"ready": true', out)

    def test_on_falls_back_to_wake_on_lan_only_when_unreachable(self):
        conf = {"host": "192.0.2.30", "mac": "aa:bb:cc:dd:ee:ff"}

        def entering(exc):
            async def enter(self):
                raise exc
            return enter

        with mock.patch.object(androidtv_mod.tvcommon, "tv_conf", return_value=conf), \
                mock.patch.object(androidtv_mod.tvcommon, "send_wol") as wol, \
                mock.patch.object(androidtv_mod.TV, "__init__", lambda self, h=None: None), \
                mock.patch.dict(os.environ), contextlib.redirect_stdout(io.StringIO()):
            os.environ.pop("ANDROIDTV_HOST", None)  # the configured TV, not an override
            with mock.patch.object(androidtv_mod.TV, "__aenter__", entering(androidtv_mod.Unreachable("x"))):
                asyncio.run(androidtv_mod.cmd_on([]))
            wol.assert_called_once_with("aa:bb:cc:dd:ee:ff", "192.0.2.30")
            wol.reset_mock()
            with mock.patch.object(androidtv_mod.TV, "__aenter__", entering(SystemExit("androidtv: not paired yet"))), \
                    self.assertRaises(SystemExit) as cm:
                asyncio.run(androidtv_mod.cmd_on([]))
            self.assertIn("not paired", str(cm.exception.code))
            wol.assert_not_called()

    def test_on_sends_no_wake_packet_for_a_tv_on_this_machine(self):
        # the test emulator answers on 127.0.0.1; a magic packet for it would go out on the LAN
        conf = {"host": "127.0.0.1", "mac": "01:00:00:bb:bb:bb"}

        async def unreachable(self):
            raise androidtv_mod.Unreachable("x")

        with mock.patch.object(androidtv_mod.tvcommon, "tv_conf", return_value=conf), \
                mock.patch.object(androidtv_mod.tvcommon, "send_wol") as wol, \
                mock.patch.object(androidtv_mod.TV, "__init__", lambda self, h=None: None), \
                mock.patch.object(androidtv_mod.TV, "__aenter__", unreachable), \
                mock.patch.dict(os.environ), self.assertRaises(SystemExit) as cm:
            os.environ.pop("ANDROIDTV_HOST", None)
            asyncio.run(androidtv_mod.cmd_on([]))
        wol.assert_not_called()
        self.assertIn("this machine", str(cm.exception.code))
        self.assertTrue(androidtv_mod.is_loopback("::1"))
        self.assertFalse(androidtv_mod.is_loopback("192.0.2.30"))

    def test_on_doesnt_wake_the_configured_tv_for_an_address_override(self):
        conf = {"host": "192.0.2.30", "mac": "aa:bb:cc:dd:ee:ff"}

        async def unreachable(self):
            raise androidtv_mod.Unreachable("x")

        with mock.patch.object(androidtv_mod.tvcommon, "tv_conf", return_value=conf), \
                mock.patch.object(androidtv_mod.tvcommon, "send_wol") as wol, \
                mock.patch.object(androidtv_mod.TV, "__init__", lambda self, h=None: None), \
                mock.patch.object(androidtv_mod.TV, "__aenter__", unreachable), \
                contextlib.redirect_stdout(io.StringIO()):
            with mock.patch.dict(os.environ, {"ANDROIDTV_HOST": "192.0.2.77"}), \
                    self.assertRaises(SystemExit) as cm:
                asyncio.run(androidtv_mod.cmd_on([]))
            self.assertIn("ANDROIDTV_HOST", str(cm.exception.code))
            wol.assert_not_called()
            with mock.patch.dict(os.environ, {"ANDROIDTV_HOST": "192.0.2.30"}):  # the same TV
                asyncio.run(androidtv_mod.cmd_on([]))
            wol.assert_called_once_with("aa:bb:cc:dd:ee:ff", "192.0.2.30")


class SamsungTvTests(unittest.TestCase):
    @staticmethod
    def reply(body):
        r = mock.MagicMock()
        r.__enter__.return_value = r
        r.read.return_value = body.encode()
        return r

    def test_on_doesnt_wake_the_configured_tv_for_an_address_override(self):
        conf = {"host": "192.0.2.4", "mac": "aa:bb:cc:dd:ee:ff"}
        with mock.patch.object(samsungtv_mod, "load_conf", return_value=conf), \
                mock.patch.object(samsungtv_mod, "device_info", return_value=None), \
                mock.patch.object(samsungtv_mod.tvcommon, "send_wol") as wol, \
                contextlib.redirect_stdout(io.StringIO()):
            with mock.patch.dict(os.environ, {"SAMSUNGTV_HOST": "192.0.2.77"}), \
                    self.assertRaises(SystemExit) as cm:
                samsungtv_mod.cmd_on([])
            self.assertIn("SAMSUNGTV_HOST", str(cm.exception.code))
            wol.assert_not_called()
            with mock.patch.dict(os.environ, {"SAMSUNGTV_HOST": "192.0.2.4"}):  # the same TV
                samsungtv_mod.cmd_on([])
            wol.assert_called_once_with("aa:bb:cc:dd:ee:ff", "192.0.2.4")

    def test_keys_wait_between_presses_not_after_the_last(self):
        tv = mock.Mock()
        with mock.patch.object(samsungtv_mod, "connect", return_value=tv):
            samsungtv_mod.keys("UP", "OK", "home")
            samsungtv_mod.keys("BACK")
        self.assertEqual(tv.send_key.call_args_list, [
            mock.call("KEY_UP", key_press_delay=samsungtv_mod.KEY_GAP),
            mock.call("KEY_ENTER", key_press_delay=samsungtv_mod.KEY_GAP),
            mock.call("KEY_HOME", key_press_delay=0),
            mock.call("KEY_RETURN", key_press_delay=0)])
        self.assertEqual(tv.close.call_count, 2)

    def test_device_info_ignores_odd_replies(self):
        for body in ("[]", '"text"', "3", "not json"):
            with mock.patch.object(samsungtv_mod.urllib.request, "urlopen", return_value=self.reply(body)):
                self.assertIsNone(samsungtv_mod.device_info("192.0.2.4"), body)
        for body in ('{"device": "x"}', '{"device": null}', "{}"):
            with mock.patch.object(samsungtv_mod.urllib.request, "urlopen", return_value=self.reply(body)):
                self.assertEqual(samsungtv_mod.device_info("192.0.2.4")["device"], {}, body)
        with mock.patch.object(samsungtv_mod.urllib.request, "urlopen", return_value=self.reply("[1]")), \
                mock.patch.dict(os.environ, {"SAMSUNGTV_HOST": "192.0.2.4"}), \
                self.assertRaises(SystemExit) as cm:  # says so, rather than an AttributeError
            samsungtv_mod.cmd_status([])
        self.assertIn("not reachable", str(cm.exception.code))
        with mock.patch.object(samsungtv_mod.urllib.request, "urlopen", return_value=self.reply('{"device": 5}')), \
                mock.patch.dict(os.environ, {"SAMSUNGTV_HOST": "192.0.2.4"}), \
                mock.patch.object(samsungtv_mod, "dlna") as dlna, \
                contextlib.redirect_stdout(io.StringIO()) as out:
            samsungtv_mod.cmd_status([])
        self.assertIn("power:   on", out.getvalue())
        dlna.assert_called_once_with("volume", "192.0.2.4")

    def test_off_sends_the_toggle_only_for_a_confirmed_on(self):
        for info, sent in (({"device": {"PowerState": "on"}, "_described": True}, True),
                           ({"device": {"PowerState": "standby"}, "_described": True}, False),
                           ({"device": {"name": "older TV"}, "_described": True}, True),  # no PowerState: on if it answers
                           (None, False)):
            with mock.patch.object(samsungtv_mod, "device_info", return_value=info), \
                    mock.patch.object(samsungtv_mod, "keys") as keys, \
                    mock.patch.dict(os.environ, {"SAMSUNGTV_HOST": "192.0.2.4"}), \
                    contextlib.redirect_stdout(io.StringIO()):
                samsungtv_mod.cmd_off([])
            self.assertEqual(keys.called, sent, info)
        # {"device": null} and friends: no device description, so no toggle that could turn a standby TV on
        for body in ('{"device": null}', '{"device": "x"}', "{}"):
            with mock.patch.object(samsungtv_mod.urllib.request, "urlopen", return_value=self.reply(body)), \
                    mock.patch.object(samsungtv_mod, "keys") as keys, \
                    mock.patch.dict(os.environ, {"SAMSUNGTV_HOST": "192.0.2.4"}), \
                    self.assertRaises(SystemExit) as cm:
                samsungtv_mod.cmd_off([])
            self.assertIn("isn't a device description", str(cm.exception.code), body)
            keys.assert_not_called()

    def pair(self, d, opened, host="192.0.2.4"):
        """Run cmd_pair against a fake TV whose open() is `opened(token_file)`; the
        configured TV is at 192.0.2.4."""
        token = pathlib.Path(d) / "token"

        def connect(token=None, at=None):
            return mock.Mock(open=lambda: opened(pathlib.Path(token)))

        with mock.patch.object(samsungtv_mod, "TOKEN", token), \
                mock.patch.object(samsungtv_mod, "CONF_DIR", pathlib.Path(d)), \
                mock.patch.object(samsungtv_mod, "connect", connect), \
                mock.patch.object(samsungtv_mod, "device_info", return_value={"device": {}}), \
                mock.patch.object(samsungtv_mod, "remember"), \
                mock.patch.object(samsungtv_mod, "load_conf", return_value={"host": "192.0.2.4"}), \
                mock.patch.dict(os.environ, {"SAMSUNGTV_HOST": host}), \
                contextlib.redirect_stdout(io.StringIO()):
            samsungtv_mod.cmd_pair([])
        return token

    def test_pair_stages_the_token_in_a_private_file_of_its_own(self):
        with tempfile.TemporaryDirectory() as d:
            others = [pathlib.Path(d) / "token.new", pathlib.Path(d) / "token.other.new"]  # other attempts'
            for f in others:
                f.write_text("THEIRS")
            staged = []

            def issue(f):
                staged.append(f)
                self.assertEqual(f.parent, pathlib.Path(d))
                self.assertNotIn(f, others)
                self.assertEqual(stat.S_IMODE(f.stat().st_mode), 0o600)  # private before the token lands
                f.write_text("T1")  # what samsungtvws 3.0.0 does with token_file

            token = self.pair(d, issue)
            self.assertEqual(token.read_text(), "T1")
            self.assertEqual(stat.S_IMODE(token.stat().st_mode), 0o600)
            self.assertFalse(staged[0].exists())
            for f in others:  # another attempt's file is left alone
                self.assertEqual(f.read_text(), "THEIRS")

            self.pair(d, lambda f: None)  # connected, but no token issued: the old one goes
            self.assertFalse(token.exists())

            token.write_text("OLD")

            def fail(f):
                staged.append(f)
                raise OSError("refused")

            with self.assertRaises(SystemExit):
                self.pair(d, fail)
            self.assertEqual(token.read_text(), "OLD")  # a failed pairing keeps the saved token
            self.assertFalse(staged[1].exists())
            self.assertEqual(sorted(p.name for p in pathlib.Path(d).iterdir()),
                             ["token", "token.new", "token.other.new"])

    def test_pairing_under_another_samsungtv_host_keeps_the_configured_token(self):
        with tempfile.TemporaryDirectory() as d:
            token = pathlib.Path(d) / "token"
            tvcommon.write_private(token, "CONFIGURED")
            other = pathlib.Path(d) / "override-192.0.2.9.token"
            used = []

            def issue(f):
                used.append(f)
                f.write_text("OTHER")

            self.pair(d, issue, host="192.0.2.9")
            self.assertEqual(token.read_text(), "CONFIGURED")
            self.assertEqual(other.read_text(), "OTHER")
            self.assertEqual(stat.S_IMODE(other.stat().st_mode), 0o600)
            self.pair(d, lambda f: None, host="192.0.2.9")  # no token issued: only its own goes
            self.assertFalse(other.exists())
            self.assertEqual(token.read_text(), "CONFIGURED")
            with mock.patch.object(samsungtv_mod, "TOKEN", token), \
                    mock.patch.object(samsungtv_mod, "load_conf", return_value={"host": "192.0.2.4"}):
                with mock.patch.dict(os.environ, {"SAMSUNGTV_HOST": "192.0.2.9"}):
                    self.assertEqual(samsungtv_mod.token_file(), other)  # connections use it too
                with mock.patch.dict(os.environ, {"SAMSUNGTV_HOST": "192.0.2.4"}):
                    self.assertEqual(samsungtv_mod.token_file(), token)  # the configured TV's own address
                with mock.patch.dict(os.environ, {"SAMSUNGTV_HOST": "fe80::1%en0/../x"}):
                    self.assertEqual(samsungtv_mod.token_file().parent, token.parent)

    def test_connect_uses_the_override_token(self):
        fake = types.ModuleType("samsungtvws")
        fake.SamsungTVWS = mock.Mock()
        with tempfile.TemporaryDirectory() as d, \
                mock.patch.dict(sys.modules, {"samsungtvws": fake}), \
                mock.patch.object(samsungtv_mod, "TOKEN", pathlib.Path(d) / "token"), \
                mock.patch.object(samsungtv_mod, "CONF_DIR", pathlib.Path(d)), \
                mock.patch.object(samsungtv_mod, "load_conf", return_value={"host": "192.0.2.4"}), \
                mock.patch.dict(os.environ, {"SAMSUNGTV_HOST": "192.0.2.9"}):
            samsungtv_mod.connect()
            self.assertEqual(fake.SamsungTVWS.call_args.kwargs["token_file"],
                             str(pathlib.Path(d) / "override-192.0.2.9.token"))

    def test_tv_paired_through_samsungtv_host_keeps_its_token_once_configured(self):
        with tempfile.TemporaryDirectory() as d:
            token = pathlib.Path(d) / "token"
            other = pathlib.Path(d) / "override-192.0.2.9.token"
            tvcommon.write_private(other, "OTHER")
            with mock.patch.object(samsungtv_mod, "TOKEN", token), \
                    mock.patch.object(samsungtv_mod, "load_conf", return_value={"host": "192.0.2.9"}), \
                    mock.patch.dict(os.environ, {"SAMSUNGTV_HOST": ""}):
                self.assertEqual(samsungtv_mod.token_file(), token)
                self.assertEqual(token.read_text(), "OTHER")
                self.assertEqual(stat.S_IMODE(token.stat().st_mode), 0o600)
                self.assertFalse(other.exists())  # moved: a pairing that removes the token can't get it back
                token.unlink()
                self.assertEqual(samsungtv_mod.token_file(), token)
                self.assertFalse(token.exists())
                tvcommon.write_private(token, "OTHER")
                tvcommon.write_private(other, "STALE")  # the configured token, once there, wins
                samsungtv_mod.token_file()
                self.assertEqual(token.read_text(), "OTHER")

    def test_shared_key_names(self):
        for ours, samsung in {"UP": "KEY_UP", "enter": "KEY_ENTER", "OK": "KEY_ENTER", "BACK": "KEY_RETURN",
                              "RETURN": "KEY_RETURN", "VOLUMEUP": "KEY_VOLUP", "volumedown": "KEY_VOLDOWN",
                              "CHANNELUP": "KEY_CHUP", "CHANNELDOWN": "KEY_CHDOWN", "INPUT": "KEY_SOURCE",
                              "REW": "KEY_REWIND", "BLUE": "KEY_CYAN", "MUTE": "KEY_MUTE", "7": "KEY_7",
                              "VOLUP": "KEY_VOLUP", "KEY_VOLUP": "KEY_VOLUP", "key_hdmi2": "KEY_HDMI2"}.items():
            self.assertEqual(samsungtv_mod.key_code(ours), samsung, ours)

    def test_address_override_isnt_saved(self):
        info = {"device": {"wifiMac": "aa:bb:cc:dd:ee:ff"}}
        with mock.patch.object(samsungtv_mod, "save_conf") as save:
            with mock.patch.dict(os.environ, {"SAMSUNGTV_HOST": "192.0.2.77"}):
                samsungtv_mod.remember(info)
            save.assert_not_called()
            with mock.patch.dict(os.environ), mock.patch.object(samsungtv_mod, "load_conf",
                                                                return_value={"host": "192.0.2.4"}):
                os.environ.pop("SAMSUNGTV_HOST", None)
                samsungtv_mod.remember(info)
            save.assert_called_once_with(host="192.0.2.4", mac="aa:bb:cc:dd:ee:ff")


if __name__ == "__main__":
    unittest.main()


class BeamShellTests(unittest.TestCase):
    """Runs beam and install.sh in a scratch HOME. Every TV, cast and desktop tool on PATH
    is a stub that fails, so nothing here reaches a real TV or the desktop."""

    STUBS = ["lgtv", "samsungtv", "androidtv", "cectv", "cec-client", "cast", "dlna", "tv-screen", "sonos", "sudo",
             "omarchy", "omarchy-shell", "omarchy-restart-shell", "notify-send"]

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.home = pathlib.Path(self.tmp.name)
        stubs = self.home / "stubs"
        stubs.mkdir()
        for name in self.STUBS:
            (stubs / name).write_text(f"#!/bin/sh\nexit {int(name != 'omarchy-restart-shell')}\n")
            (stubs / name).chmod(0o755)
        self.stubs = stubs
        self.env = {**os.environ, "HOME": str(self.home), "XDG_CONFIG_HOME": str(self.home / ".config"),
                    "XDG_STATE_HOME": str(self.home / ".local" / "state"),
                    "PATH": f"{stubs}{os.pathsep}{os.environ['PATH']}",
                    "BEAM_NO_CORE": "1", "BEAM_CORE_BIN": STUB_CORE}  # install.sh doesn't build beam-core into the checkout
        for var in ("BEAM_TV", "BEAM_SONOS", "BEAM_PYTHON", "BEAM_VIDEO_DIRS", "OMARCHY_PATH"):
            self.env.pop(var, None)

    def tearDown(self):
        self.tmp.cleanup()

    def run_beam(self, *args, **env):
        return subprocess.run([str(BIN_DIR / "beam"), *args], capture_output=True, text=True, timeout=60,
                              env={**self.env, **env}, check=False)

    def test_scene_skips_blank_and_comment_lines_and_keeps_a_hash_inside_a_word(self):
        scenes = self.home / ".config" / "beam" / "scenes"
        scenes.mkdir(parents=True)
        (scenes / "night").write_text("# a comment\n\t\n  \t# an indented comment\n"
                                      "scenes   # which ones\nuse living#room\n")
        out = self.run_beam("night")
        lines = out.stdout.splitlines()
        self.assertEqual([x.rstrip() for x in lines if x.startswith("> beam")], ["> beam scenes", "> beam use living#room"])
        self.assertIn("night", lines)
        self.assertIn("living#room", out.stderr)

    def test_videos_lists_newest_first_with_subtitles(self):
        vids = self.home / "Videos"
        (vids / "show").mkdir(parents=True)
        (vids / ".hidden").mkdir()
        (vids / "a" / "b" / "c" / "d").mkdir(parents=True)
        for rel, mtime in [("old.mp4", 1000), ("show/ep1.MKV", 3000), (".hidden/x.mp4", 4000),
                           ("a/b/c/deep.mp4", 2000), ("a/b/c/d/too-deep.mp4", 5000), ("notes.txt", 6000)]:
            (vids / rel).write_bytes(b"12345")
            os.utime(vids / rel, (mtime, mtime))
        (vids / "old.srt").write_text("")
        (vids / "show" / "ep1.en.srt").write_text("")
        out = self.run_beam("videos")
        self.assertEqual(out.returncode, 0, out.stderr)
        rows = json.loads(out.stdout)
        self.assertEqual([r["name"] for r in rows], ["ep1.MKV", "deep.mp4", "old.mp4"])
        self.assertEqual(rows[0], {"mtime": 3000, "size": 5, "subtitles": True, "path": str(vids / "show" / "ep1.MKV"),
                                   "name": "ep1.MKV", "folder": "~/Videos/show"})
        self.assertEqual([r["subtitles"] for r in rows], [True, False, True])

    def test_videos_stops_at_500_without_failing(self):
        vids = self.home / "Videos"
        vids.mkdir()
        pad = "x" * 230  # past the 500th, more than a pipe holds: head exiting once failed the command
        for n in range(900):
            (vids / f"{n:03}{pad}.mp4").write_bytes(b"")
            os.utime(vids / f"{n:03}{pad}.mp4", (n, n))
        out = self.run_beam("videos")
        self.assertEqual(out.returncode, 0, out.stderr)
        rows = json.loads(out.stdout)
        self.assertEqual((len(rows), rows[0]["name"]), (500, f"899{pad}.mp4"))

    def test_videos_without_folders_is_empty(self):
        out = self.run_beam("videos")
        self.assertEqual((out.returncode, json.loads(out.stdout)), (0, []))

    def test_menu_writes_through_a_link_and_keeps_its_mode(self):
        dotfiles = self.home / "dotfiles"
        dotfiles.mkdir()
        real = dotfiles / "omarchy-menu.jsonc"
        real.write_text("{\n}\n")
        real.chmod(0o644)
        link = self.home / ".config" / "omarchy" / "extensions" / "omarchy-menu.jsonc"
        link.parent.mkdir(parents=True)
        link.symlink_to(real)
        for action, present in [("install", True), ("remove", False)]:
            out = self.run_beam("menu", action)
            self.assertEqual(out.returncode, 0, out.stderr)
            self.assertTrue(link.is_symlink())
            self.assertEqual(stat.S_IMODE(real.stat().st_mode), 0o644)
            self.assertEqual("beam-tv" in real.read_text(), present)
        self.assertEqual(real.read_text(), "{\n}\n")
        self.assertEqual(sorted(p.name for p in dotfiles.iterdir()), ["omarchy-menu.jsonc"])

    def test_install_and_uninstall_prune_our_folders(self):
        # rmdir as on macOS: no GNU options
        (self.stubs / "rmdir").write_text(f'#!/bin/sh\n[ "$1" = -- ] || exit 64\nexec {shutil.which("rmdir")} "$@"\n')
        (self.stubs / "rmdir").chmod(0o755)
        run = lambda *a: subprocess.run(["bash", str(MEDIA_ROOT / "install.sh"), *a], capture_output=True,  # noqa: E731
                                        text=True, timeout=120, env=self.env, check=False)
        out = run()
        self.assertEqual(out.returncode, 0, out.stderr)
        share = self.home / ".local" / "share" / "beam"
        self.assertTrue((share / "tvcommon.py").is_symlink())
        out = run("--uninstall")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertFalse(share.exists())
        self.assertFalse((self.home / ".config" / "omarchy" / "plugins" / "eyad.beam").exists())
        # a folder with something of the user's in it stays
        run()
        (share / "mine.txt").write_text("keep")
        out = run("--uninstall")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertEqual(os.listdir(share), ["mine.txt"])

    def run_install(self, *args):
        return subprocess.run(["bash", str(MEDIA_ROOT / "install.sh"), *args], capture_output=True,
                              text=True, timeout=120, env=self.env, check=False)

    def skip_on_omarchy(self):
        """These take omarchy stubs away, so they run only where no real omarchy command is
        on PATH: never on an Omarchy machine, whose bar install.sh would restart."""
        real = [n for n in ("omarchy", "omarchy-shell", "omarchy-restart-shell")
                if shutil.which(n, path=os.environ.get("PATH", ""))]
        if real or os.environ.get("OMARCHY_PATH"):
            self.skipTest(f"Omarchy is installed here ({', '.join(real) or 'OMARCHY_PATH'})")

    def test_install_without_omarchy_adds_no_menu_and_restarts_nothing(self):
        # Ubuntu, Debian, Fedora
        self.skip_on_omarchy()
        for name in ("omarchy", "omarchy-shell", "omarchy-restart-shell"):
            (self.stubs / name).unlink()
        menu = self.home / ".config" / "omarchy" / "extensions" / "omarchy-menu.jsonc"
        # Twice: the plugin copy creates ~/.config/omarchy/plugins, which mustn't make the
        # second run take this for Omarchy
        for _ in range(2):
            out = self.run_install()
            self.assertEqual(out.returncode, 0, out.stderr)
            self.assertIn("Installed Beam", out.stdout)
            self.assertNotIn("Omarchy menu", out.stdout + out.stderr)
            self.assertNotIn("omarchy plugin enable", out.stdout)
            self.assertFalse(menu.exists())
        self.assertTrue((self.home / ".local" / "bin" / "beam").is_symlink())
        out = self.run_install("--uninstall")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertNotIn("Omarchy menu", out.stdout + out.stderr)

    def test_install_on_omarchy_adds_the_menu_and_restarts_the_bar(self):
        # Found by Omarchy's own folders in ~/.config/omarchy alone: no omarchy command, no
        # OMARCHY_PATH. omarchy-restart-shell stays the stub, first on PATH.
        self.skip_on_omarchy()
        if not shutil.which("jq"):
            self.skipTest("the menu needs jq")
        (self.stubs / "omarchy").unlink()
        (self.home / ".config" / "omarchy" / "themes").mkdir(parents=True)
        restarted = self.home / "restarted"
        (self.stubs / "omarchy-restart-shell").write_text(f"#!/bin/sh\ntouch '{restarted}'\n")
        menu = self.home / ".config" / "omarchy" / "extensions" / "omarchy-menu.jsonc"
        out = self.run_install()
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertIn("beam-tv", menu.read_text())
        self.assertTrue(restarted.exists())
        out = self.run_install("--uninstall")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertNotIn("beam-tv", menu.read_text())


class CoreApiTests(unittest.TestCase):
    """beam and the beam-core beside it: they agree by an API number (BEAM_CORE_API, beam-core
    --api), not by the files' times, so a git pull that leaves beam-core behind keeps working;
    a different one warns once and is used all the same; without one, an LG TV's commands say
    so in one line and the rest of beam works."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        root = pathlib.Path(self.tmp.name).resolve()   # as beam sees itself (macOS's /var is /private/var)
        bin_dir = root / "lib" / "bin"
        bin_dir.mkdir(parents=True)
        (root / "lib" / "share").mkdir()
        (root / "lib" / "share" / "beam").symlink_to(SHARE_DIR)
        self.script = bin_dir / "beam"
        shutil.copy2(BIN_DIR / "beam", self.script)   # a copy: beam finds beam-core beside its real file
        self.core = bin_dir / "beam-core"
        self.api = root / "api"
        self.api.write_text(self.want())
        self.runs = root / "runs"
        self.asked = root / "asked"
        self.core.write_text(f"""#!/bin/sh
if [ "$1" = --api ]; then echo asked >> '{self.asked}'; cat '{self.api}'; exit; fi
echo "$*" >> '{self.runs}'
case "$*" in *fail*) echo "beam-core: no command fail" >&2; exit 1 ;; *"apps --json"*) echo '[]' ;; *pid*) echo $$ ;; esac
""")
        self.core.chmod(0o755)
        conf = root / "config" / "beam"
        conf.mkdir(parents=True)
        (conf / "config").write_text('BEAM_TV=den\nBEAM_TV_den="lg 127.250.250.250"\n')
        self.env = {**os.environ, "HOME": str(root), "XDG_CONFIG_HOME": str(root / "config"),
                    "XDG_STATE_HOME": str(root / "state"), "XDG_RUNTIME_DIR": str(root / "run"),
                    "BEAM_NO_DISCOVERY": "1"}
        for var in ("BEAM_NO_CORE", "BEAM_CORE_BIN", "BEAM_CORE_API_SEEN", "BEAM_TV", "BEAM_SONOS", "LGTV_HOST"):
            self.env.pop(var, None)

    @staticmethod
    def want():
        return re.search(r"(?m)^BEAM_CORE_API=(\d+)$", (BIN_DIR / "beam").read_text()).group(1)

    def beam(self, *args, **env):
        return subprocess.run([str(self.script), *args], capture_output=True, text=True, timeout=60,
                              env={**self.env, **env}, check=False)

    def ran(self):
        try:
            return self.runs.read_text().splitlines()
        except FileNotFoundError:
            return []

    def test_go_has_the_same_number(self):
        main = (MEDIA_ROOT / "core" / "cmd" / "beam-core" / "main.go").read_text()
        self.assertEqual(re.search(r"(?m)^const api = (\d+)$", main).group(1), self.want())

    def test_the_files_times_dont_matter(self):
        for name, script, core in (("equal", 5000, 5000), ("a newer beam", 9000, 5000), ("an older beam", 5000, 9000)):
            with self.subTest(name):
                os.utime(self.script, (script, script))
                os.utime(self.core, (core, core))
                self.runs.unlink(missing_ok=True)
                p = self.beam("vol", "5")
                self.assertEqual((p.returncode, p.stderr), (0, ""))
                self.assertEqual(self.ran(), ["beam vol 5"])

    def test_another_api_warns_once_and_goes_on(self):
        for offered in (str(int(self.want()) + 1), "no tool called --api"):   # newer; from before --api
            with self.subTest(offered=offered):
                self.api.write_text(offered + "\n")
                self.runs.unlink(missing_ok=True)
                p = self.beam("vol", "5")
                self.assertEqual(p.returncode, 0, p.stderr)
                self.assertEqual(self.ran(), ["beam vol 5"])
                lines = p.stderr.splitlines()
                self.assertEqual(len(lines), 1, p.stderr)
                self.assertIn(f"beam: warning: {self.core} is from a different Beam", lines[0])
                self.assertIn(f"this beam needs {self.want()}", lines[0])
                self.assertIn("./install.sh", lines[0])
        # What it lacks fails as beam-core says; the warning before it said why it may
        p = self.beam("vol", "fail")
        self.assertEqual(p.returncode, 1)
        self.assertEqual(p.stderr.count("is from a different Beam"), 1, p.stderr)
        self.assertTrue(p.stderr.endswith("beam-core: no command fail\n"), p.stderr)
        # Asked once a run, before any subshell: beam apps --all runs beam-core tv apps in one
        self.asked.unlink(missing_ok=True)
        p = self.beam("apps", "--all", "--json", BEAM_NO_CORE="1")
        self.assertEqual((p.returncode, p.stdout), (0, "[]\n"), p.stderr)
        self.assertEqual(p.stderr.count("is from a different Beam"), 1, p.stderr)
        self.assertEqual(self.asked.read_text().splitlines(), ["asked"])
        # and never stands in the way of beam's own commands
        for args in (["help"], ["logs"], ["tvs"]):
            p = self.beam(*args)
            self.assertEqual(p.returncode, 0, (args, p.stderr))

    def test_a_different_one_is_still_execd(self):
        # beam becomes beam-core, so a signal sent to beam's pid (peek's mpv, say) reaches it
        self.api.write_text("999\n")
        p = subprocess.Popen([str(self.script), "vol", "pid"], stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                             text=True, env=self.env)
        out, err = p.communicate(timeout=60)
        self.assertEqual(out.strip(), str(p.pid), err)

    def test_without_beam_core(self):
        self.core.unlink()
        p = self.beam("vol", "5")
        self.assertEqual(p.returncode, 1)
        self.assertEqual(p.stderr, f"beam: an LG TV's commands are in beam-core, which isn't installed beside "
                                   f"{self.script}; install Go and run ./install.sh in the checkout, or install "
                                   "Beam's package\n")
        for args in (["help"], ["tvs"], ["logs"]):
            p = self.beam(*args)
            self.assertEqual(p.returncode, 0, (args, p.stderr))
        p = self.beam("doctor", "--json")
        core = [c for c in json.loads(p.stdout)["checks"] if c["title"] == "beam-core"]
        self.assertEqual(core[0]["status"], "fail")
        self.assertIn("not installed", core[0]["detail"])

    def test_escape_hatches(self):
        # BEAM_NO_CORE keeps the command here (the TV's half still beam-core's); BEAM_CORE_BIN names another
        p = self.beam("vol", "5", BEAM_NO_CORE="1")
        self.assertEqual(self.ran(), ["tv vol 5"], p.stderr)
        other = pathlib.Path(self.tmp.name) / "other-core"
        shutil.copy2(self.core, other)
        self.core.unlink()
        self.runs.unlink()
        p = self.beam("vol", "6", BEAM_CORE_BIN=str(other))
        self.assertEqual((p.returncode, self.ran()), (0, ["beam vol 6"]), p.stderr)


class CommandWordsTests(unittest.TestCase):
    """tvcommon's lists of beam's command words, which beam doctor warns about scenes with,
    are the bash beam's own (is_command)."""

    def test_they_match_the_bash_beam(self):
        src = (BIN_DIR / "beam").read_text()
        spec = importlib.util.spec_from_file_location("tvcommon_words", SHARE_DIR / "tvcommon.py")
        tvc = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(tvc)
        words = re.search(r"(?m)^is_command\(\) \{\n  \[\[ \$1 == @\(([^)]*)\) \]\]", src).group(1).split("|")
        self.assertEqual(set(words) - {""}, set(tvc.COMMAND_WORDS))
