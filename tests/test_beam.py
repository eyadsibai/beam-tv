import asyncio
import contextlib
import http.client
import ipaddress
import json
import re
import stat
import http.server
import importlib.util
import io
import os
import pathlib
import sys
import socket
import subprocess
import tempfile
import threading
import unittest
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
import lggrid  # noqa: E402
import tvcommon  # noqa: E402
import ytlounge  # noqa: E402


def load_script(name):
    path = str(BIN_DIR / name)
    spec = importlib.util.spec_from_loader(name, SourceFileLoader(name, path))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


cast_mod = load_script("cast")
dlna_mod = load_script("dlna")
lgtv_mod = load_script("lgtv")
samsungtv_mod = load_script("samsungtv")
androidtv_mod = load_script("androidtv")


class LgScreenTests(unittest.TestCase):
    class Img:
        def __init__(self, extrema):
            self.extrema = extrema

        def getextrema(self):
            return self.extrema

    def test_looks_black(self):
        self.assertTrue(lgtv_mod.looks_black(self.Img([(0, 3), (0, 0), (0, 9)])))
        self.assertFalse(lgtv_mod.looks_black(self.Img([(0, 3), (0, 200), (0, 9)])))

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
        with mock.patch("socket.socket", return_value=fake_sock):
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
                        mock.patch.object(tvcommon, "config_dir", lambda: conf)]
        for p in self.patches:
            p.start()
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
        with mock.patch.object(lgtv_mod, "load_conf", return_value={"host": "10.0.0.9"}), \
                mock.patch.dict(os.environ, {"LGTV_HOST": ""}):
            self.assertEqual(lgtv_mod.key_file(), self.keyfile)
        self.assertEqual(self.keyfile.read_text(), "other-key")
        self.assertEqual(stat.S_IMODE(self.keyfile.stat().st_mode), 0o600)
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


class LgtvHostTests(unittest.TestCase):
    """tv_host: the saved TV first; LGwebOSTV.local only if it's the same TV (by MAC)."""

    def host(self, conf, found, macs=None, avahi=True):
        out = subprocess.CompletedProcess([], 0, stdout=f"LGwebOSTV.local\t{found}\n" if found else "")
        with mock.patch.dict(os.environ, {"LGTV_HOST": ""}), \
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
            return "192.168.1.20"  # the old command's TV, found too late
        with mock.patch.object(cast_mod, "tv_host", side_effect=slow_host):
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
        with mock.patch.object(discover.subprocess, "run", return_value=out), \
             mock.patch.object(discover.shutil, "which", return_value="/usr/sbin/ip"):
            nets = [(str(n), ip) for n, ip in discover.local_networks()]
        self.assertEqual(nets, [("192.168.8.0/24", "192.168.8.194"), ("10.1.2.0/24", "10.1.2.3")])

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

    def test_describe_cleans_names(self):
        def fake(xml):
            r = mock.MagicMock()
            r.read.return_value = xml.encode()
            return r
        lg = ("<root><device><friendlyName>[LG] webOS TV OLED83C1PVA</friendlyName><manufacturer>LG Electronics."
              "</manufacturer><modelName>LG TV</modelName><serviceList><service>urn:schemas-upnp-org:service:"
              "AVTransport:1</service></serviceList></device></root>")
        sonos = ("<root><device><friendlyName>192.168.8.182 - Sonos Arc Ultra - RINCON_X</friendlyName>"
                 "<roomName>Living Room</roomName><manufacturer>Sonos, Inc.</manufacturer></device></root>")
        with mock.patch.object(discover.urllib.request, "urlopen", side_effect=[fake(lg), fake(sonos)]):
            d1, d2 = discover.describe("http://x/1"), discover.describe("http://x/2")
        self.assertEqual((d1["name"], d1["av_transport"]), ("LG webOS TV OLED83C1PVA", True))
        self.assertEqual(d2["name"], "Living Room")

    def test_discover_merges_and_orders_tvs_first(self):
        nets = [(ipaddress.ip_network("192.168.8.0/24"), "192.168.8.194")]
        ssdp = {"192.168.8.182": {"location": "http://s", "server": "", "st": set()},
                "192.168.8.30": {"location": "http://t", "server": "", "st": set()}}
        descs = {"http://s": {"name": "Living Room", "manufacturer": "Sonos, Inc.", "av_transport": True},
                 "http://t": {"name": "Bravia", "manufacturer": "Sony", "model": "KD-55", "av_transport": True}}
        with mock.patch.object(discover, "local_networks", return_value=nets), \
                mock.patch.object(discover, "ssdp_sweep", return_value=ssdp), \
                mock.patch.object(discover, "port_sweep", return_value={"192.168.8.6": {3001}}), \
                mock.patch.object(discover, "describe", side_effect=lambda loc: descs[loc]):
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

    def disconnect(self):
        pass


class AndroidTvTests(unittest.TestCase):
    def run_cmd(self, fn, args, fake):
        def init(self, h=None):
            self.host, self.r = "192.0.2.30", fake

        async def enter(self):
            return self

        out = io.StringIO()
        with mock.patch.object(androidtv_mod.TV, "__init__", init), \
                mock.patch.object(androidtv_mod.TV, "__aenter__", enter), \
                mock.patch.object(androidtv_mod.asyncio, "sleep", mock.AsyncMock()), \
                mock.patch.object(androidtv_mod.tvcommon, "save_tv_conf"), \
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
            androidtv_mod.find_app("shahid")  # unknown: not sent to the Play Store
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
