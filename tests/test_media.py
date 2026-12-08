import asyncio
import http.client
import ipaddress
import json
import re
import stat
import http.server
import importlib.util
import os
import pathlib
import sys
import tempfile
import threading
import unittest
from importlib.machinery import SourceFileLoader
from unittest import mock

sys.dont_write_bytecode = True

MEDIA_ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN_DIR = MEDIA_ROOT / ".local" / "bin"
SHARE_DIR = MEDIA_ROOT / ".local" / "share" / "media"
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
        conf = pathlib.Path(self.tmp.name) / "lgtv"
        self.patches = [mock.patch.object(lgtv_mod, "CONF_DIR", conf),
                        mock.patch.object(lgtv_mod, "KEYFILE", conf / "client-key")]
        for p in self.patches:
            p.start()
        self.keyfile = conf / "client-key"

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

    def test_play_video_gives_up_with_a_reason(self):
        with mock.patch.object(ytlounge, "youtube_screen", return_value="screen"), \
                mock.patch.object(ytlounge, "lounge_bind", side_effect=OSError("refused")), \
                mock.patch.object(ytlounge.time, "sleep"), \
                mock.patch.object(ytlounge.time, "monotonic", side_effect=[0, 0, 5, 100]):
            with self.assertRaisesRegex(ytlounge.YouTubeError, "who's watching"):
                ytlounge.play_video("192.0.2.30", "C2Cq6MC0H5c", wait=30)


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
    def fake_start(player, i, from_start=False):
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


class ExampleTests(unittest.TestCase):
    def test_example_scenes_use_only_media_commands(self):
        media = (BIN_DIR / "media").read_text()
        body = media[media.index("\nmain() {"):]
        commands = {c for label in re.findall(r"^    ([a-z|-]+)\)", body, re.M) for c in label.split("|")}
        self.assertIn("tv", commands)
        for scene in (MEDIA_ROOT / "examples" / "scenes").iterdir():
            for n, line in enumerate(scene.read_text().splitlines(), 1):
                line = line.split("#", 1)[0].strip()
                if line:
                    self.assertIn(line.split()[0], commands, f"{scene.name}:{n}: {line!r}")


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
        with mock.patch.object(discover.subprocess, "run", return_value=out):
            nets = [(str(n), ip) for n, ip in discover.local_networks()]
        self.assertEqual(nets, [("192.168.8.0/24", "192.168.8.194"), ("10.1.2.0/24", "10.1.2.3")])

    def test_classify(self):
        lg_ssdp = {"st": {"urn:lge-com:service:webos-second-screen:1"}, "server": "WebOS/4.1.0 UPnP/1.0"}
        self.assertEqual(discover.classify("a", lg_ssdp, set(), {}), "lg")
        self.assertEqual(discover.classify("a", {}, {3001}, {}), "lg")  # remote port only, no SSDP
        self.assertEqual(discover.classify("a", {}, {8001}, {}), "samsung")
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
