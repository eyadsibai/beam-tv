"""Contract tests for the caster's other half (#215, part C1): what it decides to do with a video
for each kind of TV, what it runs ffmpeg, ffprobe and yt-dlp with, and the HTTP server the TV (and
ffmpeg, for a link) reads from. The service, its queue and its player are in test_caster.py. See
caster_harness.py for what's real here and what stands in."""
import gzip
import html
import http.client
import http.server
import json
import os
import pathlib
import re
import shutil
import socket
import subprocess
import sys
import threading
import unittest
import urllib.parse

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import cast_harness as gcast  # noqa: E402
import caster_harness as ch  # noqa: E402
from caster_harness import CasterTestCase, alive, wait_for  # noqa: E402

BYTES = ch.media_tools.STREAM_BYTES
FLAGS = "DLNA.ORG_FLAGS=01700000000000000000000000000000"
SECRET = "s3cr3t-t0ken"
SRT = "1\n00:00:01,000 --> 00:00:02,500\nHello, at 10:30:00,5 of them\n\n2\n00:01:40,000 --> 00:01:45,000\nLater\n"
COPY, TO_AAC = ["-c:v", "copy"], ["-c:a", "aac", "-b:a", "320k"]
COPY_SOUND = ["-c:a", "copy"]
MATROSKA = ["-f", "matroska", "-live", "1", "pipe:1"]
FRAGMENTS = ["-f", "mp4", "-movflags", "frag_keyframe+empty_moov+default_base_moof", "pipe:1"]


def x264(scale):
    return ["-c:v", "libx264", "-preset", "veryfast", "-crf", "20", "-maxrate", "20M", "-bufsize", "40M",
            "-pix_fmt", "yuv420p", "-profile:v", "high", "-vf", scale]


def into(w, h):
    return (f"scale=w='min({w},iw)':h='min({h},ih)'"
            ":force_original_aspect_ratio=decrease:force_divisible_by=2")


ON_CPU = x264("scale='min(1920,iw)':-2")


def info(fmt="mov,mp4,m4a,3gp,3g2,mj2", v="h264", a="aac", pix="yuv420p", size=(1280, 720), fps="25/1", more=()):
    """What ffprobe says of a video."""
    streams = [{"index": 0, "codec_type": "video", "codec_name": v, "pix_fmt": pix, "width": size[0],
                "height": size[1], "avg_frame_rate": fps, "r_frame_rate": fps}] if v else []
    if a:
        streams.append({"index": 1, "codec_type": "audio", "codec_name": a})
    return {"format": {"duration": "600.0", "format_name": fmt}, "streams": [*streams, *more]}


MKV, AVI, TS = "matroska,webm", "avi", "mpegts"

# What a DLNA TV is sent for its player: Go sends it to Cast devices only
CORS = {} if ch.GO else {"Access-Control-Allow-Origin": "*"}


class MediaCase(CasterTestCase):
    """A CasterTestCase that fetches what the service serves, as the TV or anyone else."""

    def get(self, path, source=None, method="GET", headers=None, host="127.0.0.1", port=None):
        """(status, headers, body) of a request to the service, from the TV's address."""
        conn = http.client.HTTPConnection(host, port or self.home.port, timeout=30,
                                          source_address=(source or self.tv.host, 0))
        try:
            conn.request(method, path, headers=headers or {})
            r = conn.getresponse()
            return r.status, dict(r.getheaders()), r.read()
        finally:
            conn.close()

    def path(self):
        """The path of what the TV was told to play."""
        return self.path_of(self.tv.state()["uri"])

    @staticmethod
    def path_of(url):
        u = urllib.parse.urlsplit(url)
        return u.path + (f"?{u.query}" if u.query else "")

    def conversions(self):
        """The arguments of each ffmpeg run that made a stream for a TV."""
        return [r["args"] for r in self.home.tool_runs("ffmpeg") if r["args"][-1] == "pipe:1"]


class Files(MediaCase):
    """A file the TV plays as it is."""

    def setUp(self):
        super().setUp()
        self.data = bytes(range(256)) * 40
        self.play(self.home.video("a film.mp4", self.data))
        self.url = self.path()

    def test_the_whole_of_it(self):
        status, headers, body = self.get(self.url)
        self.assertEqual((status, body), (200, self.data))
        headers.pop("Date")
        # Go's name no server, and give a DLNA TV no CORS: only a Cast device's player needs it
        self.assertEqual(headers.pop("Server", None) is None, ch.GO)
        self.assertEqual(headers, {
            "Content-Type": "video/mp4", "Accept-Ranges": "bytes", "Content-Length": str(len(self.data)),
            "transferMode.dlna.org": "Streaming", "contentFeatures.dlna.org": f"DLNA.ORG_OP=01;{FLAGS}",
            **CORS})

    def test_ranges(self):
        n = len(self.data)
        for asked, first, last in (("bytes=0-", 0, n - 1), ("bytes=10-19", 10, 19), ("bytes=-5", n - 5, n - 1),
                                   (f"bytes={n - 1}-", n - 1, n - 1), (f"bytes=5-{n + 100}", 5, n - 1),
                                   (f"bytes=-{n + 100}", 0, n - 1)):
            with self.subTest(asked):
                status, headers, body = self.get(self.url, headers={"Range": asked})
                self.assertEqual((status, headers.get("Content-Range")), (206, f"bytes {first}-{last}/{n}"))
                self.assertEqual((body, headers["Content-Length"]), (self.data[first:last + 1], str(last - first + 1)))
        for asked in (f"bytes={n}-", "bytes=20-10", "bytes=-0"):
            with self.subTest(asked):
                self.assertEqual(self.get(self.url, headers={"Range": asked})[0], 416)
        for asked in ("bytes=-", "lines=1-2", "bytes"):   # not a range: the whole of it
            with self.subTest(asked):
                status, _, body = self.get(self.url, headers={"Range": asked})
                self.assertEqual((status, body), (200, self.data))

    def test_head(self):
        status, headers, body = self.get(self.url, method="HEAD")
        self.assertEqual((status, headers["Content-Length"], body), (200, str(len(self.data)), b""))
        status, headers, body = self.get(self.url, method="HEAD", headers={"Range": "bytes=10-19"})
        self.assertEqual((status, headers["Content-Length"], body), (206, "10", b""))

    def test_one_connection_for_several(self):
        # HTTP/1.1, kept open: a TV asks for a file piece by piece on one
        conn = http.client.HTTPConnection("127.0.0.1", self.home.port, timeout=30, source_address=(self.tv.host, 0))
        self.addCleanup(conn.close)
        conn.connect()
        mine = conn.sock
        for i in range(3):
            conn.request("GET", self.url, headers={"Range": f"bytes={i}-{i}"})
            self.assertEqual(conn.getresponse().read(), self.data[i:i + 1])
            self.assertIs(conn.sock, mine)

    def test_only_by_its_address(self):
        token = self.url.split("/")[2]
        for path in ("/", "/file", "/file/", f"/file/{token[:-1]}/a%20film.mp4", "/file//a%20film.mp4",
                     f"/stream/{token}/video.mkv", f"/subs/{token}/subtitles.srt", f"/other/{token}/a%20film.mp4",
                     "/status", "/../../etc/passwd",
                     "/file/../../../../etc/passwd"):
            with self.subTest(path):
                self.assertEqual(self.get(path)[0], 404)
        for path in ("/relay/", "/relay/x/v.mp4", f"/relay/{token}/v.mp4"):   # ffmpeg's, on this computer
            with self.subTest(path):
                self.assertEqual(self.get(path, source="127.0.0.1")[0], 404)
        # The name at the end is for the TV to show: the token says which file, and only that one
        for path in (f"/file/{token}/other.mp4", f"/file/{token}/../../../etc/passwd", f"/file/{token}"):
            with self.subTest(path):
                self.assertEqual(self.get(path)[2], self.data)
        self.assertEqual(self.get(self.url, method="POST")[0], 501)

    def test_only_for_the_tv_and_this_computer(self):
        self.assertEqual(self.get(self.url, source="127.0.0.1")[0], 200)
        if not ch.LINUX:
            self.skipTest("a stranger needs an address of its own in 127.0.0.0/8 (Linux)")
        for path in (self.url, "/", "/relay/x/v"):
            with self.subTest(path):
                self.assertEqual(self.get(path, source="127.9.8.7")[0], 403)

    def test_the_last_ones_address_is_no_use(self):
        self.play(self.home.video("b.mp4"), title="b.mp4")
        self.assertEqual(self.get(self.url)[0], 404)
        self.assertNotEqual(self.url.split("/")[2], self.path().split("/")[2])

    def test_a_client_that_reads_nothing_holds_nobody_up(self):
        big = b"0123456789abcdef" * (1 << 20)   # more than the sockets hold
        self.play(self.home.video("big.mp4", big), title="big.mp4")
        path = self.path()
        stalled = [socket.create_connection(("127.0.0.1", self.home.port), 30, (self.tv.host, 0)) for _ in range(20)]
        for i, s in enumerate(stalled):
            self.addCleanup(s.close)
            if i % 2:    # half of them don't even finish asking
                s.sendall(b"GET /file/")
            else:
                s.sendall(f"GET {path} HTTP/1.1\r\nHost: x\r\n\r\n".encode())
                self.assertTrue(s.recv(1, socket.MSG_PEEK))
        self.assertEqual(self.get(path, headers={"Range": "bytes=16-31"})[2], big[:16])
        self.ok("pause")
        self.until(state="paused")

    def test_a_file_that_goes_away(self):
        (self.home.videos / "a film.mp4").unlink()
        try:
            status = self.get(self.url)[0]
        except (OSError, http.client.HTTPException):
            status = None   # the Python service hangs up
        self.assertIn(status, (None, 404))
        self.assertEqual(self.status()["state"], "playing")   # and goes on


class Types(MediaCase):
    def test_what_each_kind_is_sent_as(self):
        for name, mime, fmt in (("a.mp4", "video/mp4", None), ("a.m4v", "video/mp4", None), ("a.mov", "video/quicktime", None),
                                ("a.mkv", "video/x-matroska", MKV), ("a.webm", "video/webm", MKV),
                                ("a.ts", "video/mp2t", TS), ("A.MKV", "video/x-matroska", MKV)):
            with self.subTest(name):
                probe = info(fmt) if fmt else info()
                self.play(self.home.video(name, probe=probe), title=name, mode="direct")
                self.assertEqual(self.get(self.path(), method="HEAD")[1]["Content-Type"], mime)

    def test_what_the_tv_is_told(self):
        # The description it gets with the address: some TVs go by it alone
        seen = []
        real = self.tv.avt.soap

        def soap(action, body):
            if action == "SetAVTransportURI":
                seen.append(body)
            return real(action, body)
        self.tv.avt.soap = soap
        self.addCleanup(delattr, self.tv.avt, "soap")
        film = self.home.video("a & b <c>.mp4")
        pathlib.Path(film).with_suffix(".srt").write_text(SRT)
        self.play(film)
        self.play(self.home.video("c.avi", probe=info(AVI, "mpeg4")), title="c.avi")
        told = [html.unescape(re.search(r"<CurrentURIMetaData>(.*)</CurrentURIMetaData>", b, re.S)[1]) for b in seen]
        base = rf"http://127\.0\.0\.1:{self.home.port}"
        self.assertRegex(told[0], (
            r'\A<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" '
            r'xmlns:dc="http://purl\.org/dc/elements/1\.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" '
            r'xmlns:sec="http://www\.sec\.co\.kr/"><item id="0" parentID="-1" restricted="1">'
            r"<dc:title>a &amp; b &lt;c&gt;\.mp4</dc:title><upnp:class>object\.item\.videoItem</upnp:class>"
            rf'<res protocolInfo="http-get:\*:video/mp4:DLNA\.ORG_OP=01;DLNA\.ORG_CI=0;{FLAGS}">'
            rf"{base}/file/([\w-]{{16}})/a%20%26%20b%20%3Cc%3E\.mp4</res>"
            rf'<res protocolInfo="http-get:\*:text/srt:\*">{base}/subs/\1/subtitles\.srt</res>'
            rf'<sec:CaptionInfoEx sec:type="srt">{base}/subs/\1/subtitles\.srt</sec:CaptionInfoEx>'
            r"</item></DIDL-Lite>\Z"))
        self.assertIn(f'<res protocolInfo="http-get:*:video/x-matroska:DLNA.ORG_OP=00;DLNA.ORG_CI=1;{FLAGS}">', told[1])
        self.assertNotIn("srt", told[1])


class Subtitles(MediaCase):
    def film(self, probe=None, **sides):
        film = self.home.video("film.mp4", probe=probe or info())
        for ext, text in sides.items():
            (self.home.videos / f"film.{ext.replace('_', '.')}").write_text(text)
        return film

    def subs(self):
        token = self.path().split("/")[2]
        return self.get(f"/subs/{token}/subtitles.srt")

    def test_a_file_beside_it(self):
        self.assertTrue(self.play(self.film(srt=SRT))["subtitles"])
        path = self.path()
        token = path.split("/")[2]
        self.assertEqual(self.get(path, method="HEAD", headers={"Host": "tv.example:1"})[1]["CaptionInfo.sec"],
                         f"http://tv.example:1/subs/{token}/subtitles.srt")
        status, headers, body = self.subs()
        self.assertEqual((status, headers["Content-Type"], body.decode()), (200, "text/srt", SRT))
        self.assertEqual(self.home.tool_runs("ffmpeg"), [])   # as it is
        status, headers, body = self.get(f"/subs/{token}/subtitles.srt", method="HEAD")
        self.assertEqual((status, headers["Content-Length"], body), (200, str(len(SRT)), b""))

    def test_as_webvtt(self):
        self.play(self.film(srt="﻿" + SRT.replace("\n", "\r\n")))
        token = self.path().split("/")[2]
        status, headers, body = self.get(f"/subs/{token}/subtitles.vtt")
        self.assertEqual((status, headers["Content-Type"], headers.get("Access-Control-Allow-Origin")),
                         (200, "text/vtt", CORS.get("Access-Control-Allow-Origin")))
        self.assertEqual(body.decode(), "WEBVTT\n\n" + SRT.replace("01,000 -->", "01.000 -->").replace("02,500", "02.500")
                         .replace("40,000", "40.000").replace("45,000", "45.000"))

    def test_the_shortest_name_first_and_another_kind_is_converted(self):
        self.home.set_plan(subs="made by ffmpeg")
        self.play(self.film(en_srt="english", ass="ass"))
        run, = self.home.tool_runs("ffmpeg")
        self.assertEqual(run["args"][:-1], ["-v", "error", "-y", "-i", str(self.home.videos / "film.ass")])
        self.assertEqual(self.subs()[2], b"made by ffmpeg")
        # One that can't be converted: the next
        self.home.set_plan(subs="")
        self.play(str(self.home.videos / "film.mp4"))
        wait_for(lambda: self.subs()[2] == b"english", "the other subtitles")

    def test_a_track_inside_it(self):
        self.home.set_plan(subs="from the video")
        tracks = [{"index": 2, "codec_type": "subtitle", "codec_name": "hdmv_pgs_subtitle", "disposition": {"default": 1}},
                  {"index": 3, "codec_type": "subtitle", "codec_name": "subrip", "disposition": {"default": 0}},
                  {"index": 4, "codec_type": "subtitle", "codec_name": "ass", "disposition": {"default": 1}}]
        film = self.film(info(MKV, more=tracks))
        self.assertTrue(self.play(film)["subtitles"])
        run, = self.home.tool_runs("ffmpeg")
        self.assertEqual(run["args"][:-1], ["-v", "error", "-y", "-i", film, "-map", "0:4", "-f", "srt"])
        self.assertEqual(self.subs()[2], b"from the video")

    def test_none(self):
        pictures = {"index": 2, "codec_type": "subtitle", "codec_name": "dvd_subtitle"}
        self.assertFalse(self.play(self.film(info(more=[pictures])))["subtitles"])
        self.assertEqual(self.subs()[0], 404)
        self.assertNotIn("CaptionInfo.sec", self.get(self.path(), method="HEAD")[1])
        # A track that can't be read plays without, as does one nobody wants
        film = self.film(info(more=[{"index": 2, "codec_type": "subtitle", "codec_name": "subrip"}]))
        self.assertFalse(self.play(film)["subtitles"])
        (self.home.videos / "film.srt").write_text(SRT)
        self.assertFalse(self.play(film, "--no-subs")["subtitles"])

    def test_a_converted_videos_start_where_it_does(self):
        # The stream's clock starts at 0 wherever the video is joined: so do its subtitles
        self.play(self.film(info(AVI, "mpeg4"), srt=SRT), mode="stream")
        self.ok("seek", "101")
        self.until(state="playing", position=lambda p: p >= 101)
        path = self.path()
        token = path.split("/")[2]
        want = f"/subs/{token}/t101/subtitles.srt"
        self.assertEqual(self.get(path, method="HEAD", headers={"Host": "h"})[1]["CaptionInfo.sec"], f"http://h{want}")
        self.assertEqual(self.get(want)[2].decode(), "2\n00:00:00,000 --> 00:00:04,000\nLater\n")
        self.assertEqual(self.get(want.replace(".srt", ".vtt"))[2].decode(),
                         "WEBVTT\n\n2\n00:00:00.000 --> 00:00:04.000\nLater\n")
        self.assertEqual(self.get(f"/subs/{token}/subtitles.srt")[2].decode(), SRT)


class Streams(MediaCase):
    """A video that ffmpeg converts as the TV fetches it."""

    def start(self, *args, **stream):
        """Plays one, until the TV's own conversion runs: what a test asks for itself comes after it."""
        self.home.set_plan(stream=stream)
        film = self.home.video("a.avi", probe=info(AVI, "mpeg4"))
        n = len(self.conversions())
        self.play(film, *args, mode="stream")
        wait_for(lambda: len(self.conversions()) > n, "the TV's own conversion")
        return film

    def test_what_the_tv_gets(self):
        film = self.start()
        wait_for(lambda: [f for f in self.tv.state()["fetches"] if f["done"]], "the TV to have it")
        self.assertEqual([(f["status"], f["bytes"]) for f in self.tv.state()["fetches"]], [(200, BYTES)])
        run, = self.conversions()
        self.assertEqual(run, ["-hide_banner", "-loglevel", "error", "-nostdin", "-i", film, "-map", "0:v:0", "-map",
                               "0:a:0?", *ON_CPU, *COPY_SOUND, *MATROSKA])
        status, headers, body = self.get(self.path())
        self.assertEqual((status, body), (200, ch.media_tools.stream_bytes(BYTES)))
        headers.pop("Date")
        self.assertEqual(headers.pop("Server", None) is None, ch.GO)
        self.assertEqual(headers, {
            "Content-Type": "video/x-matroska", **CORS, "Connection": "close",
            "transferMode.dlna.org": "Streaming", "contentFeatures.dlna.org": f"DLNA.ORG_OP=00;{FLAGS}"})

    def test_head_converts_nothing(self):
        self.start()
        # Read to the end: http.client wouldn't look for a body after a HEAD's answer
        with socket.create_connection(("127.0.0.1", self.home.port), 30, (self.tv.host, 0)) as s, s.makefile("rb") as f:
            s.sendall(f"HEAD {self.path()} HTTP/1.1\r\nHost: x\r\n\r\n".encode())
            head, _, body = f.read().partition(b"\r\n\r\n")
        self.assertEqual((head.split()[1], body), (b"200", b""))
        self.assertEqual(len(self.conversions()), 1)

    def test_the_address_says_where_it_starts(self):
        self.start()
        token = self.path().split("/")[2]
        self.get(f"/stream/{token}/video.mkv?t=90")
        run = self.conversions()[-1]
        self.assertEqual(run[run.index("-ss"):][:3], ["-ss", "90.0", "-i"])

    def test_ffmpeg_ends_with_what_it_was_for(self):
        def pids():
            return [r["pid"] for r in self.home.tool_runs("ffmpeg")]
        self.start(hold=True)
        for what, do in (("a seek", lambda: self.ok("seek", "100")), ("another video", lambda: self.start(hold=True)),
                         ("stop", lambda: self.ok("stop"))):
            with self.subTest(what):
                n, pid = len(pids()), pids()[-1]
                self.assertTrue(alive(pid))
                do()
                wait_for(lambda p=pid: not alive(p), f"ffmpeg to end with {what}")
                if what != "stop":
                    wait_for(lambda c=n: len(pids()) > c, "the next conversion")
        self.start(hold=True)
        self.assertTrue(alive(pids()[-1]))
        self.ok("quit")
        wait_for(lambda: not any(alive(p) for p in pids()), "ffmpeg to end with the service")

    def test_ffmpeg_ends_when_the_tv_hangs_up(self):
        self.start(bytes=64 << 20)   # far more than the sockets hold, so it is still writing
        n = len(self.conversions())
        s = socket.create_connection(("127.0.0.1", self.home.port), 30, (self.tv.host, 0))
        self.addCleanup(s.close)
        s.sendall(f"GET {self.path()} HTTP/1.1\r\nHost: x\r\n\r\n".encode())
        self.assertTrue(s.recv(1000))
        pid = wait_for(lambda: self.home.tool_runs("ffmpeg")[n:], "its conversion")[0]["pid"]
        s.close()
        wait_for(lambda: not alive(pid), "ffmpeg to end")

    def test_one_that_fails_says_why_in_the_log(self):
        self.start(fails=["matroska"])
        wait_for(lambda: "ffmpeg: the encoder said no" in self.home.daemon_log(), "the log line")


class Encoders(MediaCase):
    """The graphics card's encoder, when there's one that works (a VA-API one, on this Linux)."""

    def setUp(self):
        super().setUp()
        self.node = next((f"/dev/dri/{n}" for n in (sorted(os.listdir("/dev/dri")) if os.path.isdir("/dev/dri") else [])
                          if n.startswith("renderD")), None)
        if not self.node:
            self.skipTest("no graphics card here for the caster to find (/dev/dri)")

    def convert(self, *encoders, v="mpeg4", pix="yuv420p", fails=(), hwenc="vaapi"):
        self.home.set_plan(encoders=list(encoders), stream={"fails": list(fails)})
        film = self.home.video("a.avi", probe=info(AVI, v, pix=pix))
        self.ok("play", film, env={"CAST_HWENC": hwenc})
        self.until(state="playing", mode="stream")
        wait_for(lambda: [f for f in self.tv.state()["fetches"] if f["done"]], "the TV to have it")
        return self.conversions()

    def test_hevc_first(self):
        run, = self.convert("hevc_vaapi", "h264_vaapi")
        self.assertEqual(run[4:6], ["-vaapi_device", self.node])
        self.assertEqual(run[run.index("-vf"):run.index("-c:a")],
                         ["-vf", "scale='min(3840,iw)':-2,format=nv12,hwupload", "-c:v", "hevc_vaapi", "-qp", "20"])
        trial = self.home.tool_runs("ffmpeg")[0]["args"]
        # Go's try is on a bigger picture: AMD's hevc_vaapi takes nothing under 130 wide
        black = "color=c=black:s=640x360:d=0.1" if ch.GO else "color=c=black:s=128x128:d=0.1"
        self.assertEqual(trial, ["-hide_banner", "-loglevel", "error", "-vaapi_device", self.node, "-f", "lavfi", "-i",
                                 black, "-frames:v", "1", "-vf", "format=nv12,hwupload",
                                 "-c:v", "hevc_vaapi", "-f", "null", "-"])

    def test_ten_bits_stay_ten(self):
        run, = self.convert("hevc_vaapi", v="av1", pix="yuv420p10le")
        self.assertEqual(run[run.index("-vf"):run.index("-c:a")],
                         ["-vf", "scale='min(3840,iw)':-2,format=p010,hwupload", "-c:v", "hevc_vaapi", "-profile:v", "main10",
                          "-qp", "20"])

    def test_h264_when_thats_all(self):
        run, = self.convert("h264_vaapi")
        self.assertEqual(run[run.index("-vf"):run.index("-c:a")],
                         ["-vf", "scale='min(1920,iw)':-2,format=nv12,hwupload", "-c:v", "h264_vaapi", "-profile:v", "high",
                          "-qp", "20"])

    def test_none_works(self):
        run, = self.convert(hwenc="auto")
        self.assertEqual(run[run.index("-c:v"):run.index("-c:a")], ON_CPU)

    def test_one_that_fails_on_this_video_is_done_again_on_the_cpu(self):
        runs = self.convert("hevc_vaapi", fails=["hevc_vaapi"])
        self.assertEqual([r[r.index("-c:v") + 1] for r in runs], ["hevc_vaapi", "libx264"])
        self.assertNotIn("-vaapi_device", runs[1])
        self.assertEqual([f["bytes"] for f in self.tv.state()["fetches"]], [BYTES])   # the TV never knew


class ForADlnaTV(MediaCase):
    """Which videos a DLNA TV gets as they are, and what's converted in the others."""

    def test_each_kind(self):
        direct = [info(), info(v="hevc", pix="yuv420p10le"), info(MKV, "vp9", "opus"), info(TS, "h264", "ac3"), info(a=None),
                  info(a="mp2"), info(size=(7680, 4320)), info(MKV, "h264", "vorbis")]
        converted = [(info(AVI), COPY, COPY_SOUND), (info(a="dts"), COPY, TO_AAC), (info(MKV, "av1", "opus"), ON_CPU, TO_AAC),
                     (info(MKV, "vp9", "flac"), ON_CPU, TO_AAC), (info(pix="yuv420p10le"), ON_CPU, COPY_SOUND),
                     (info(AVI, "hevc", "eac3", pix="yuv420p10le"), COPY, COPY_SOUND),
                     (info(MKV, "mpeg2video", None), ON_CPU, TO_AAC)]
        for i, probe in enumerate(direct):
            with self.subTest(probe=probe):
                self.play(self.home.video(f"d{i}.mkv", probe=probe), title=f"d{i}.mkv", mode="direct")
        self.assertEqual(self.conversions(), [])
        for i, (probe, video, sound) in enumerate(converted):
            with self.subTest(probe=probe):
                self.play(self.home.video(f"c{i}.mkv", probe=probe), title=f"c{i}.mkv", mode="stream")
                run = wait_for(lambda n=i: self.conversions()[n:], "its conversion")[0]
                self.assertEqual(run[run.index("0:a:0?") + 1:], [*video, *sound, *MATROSKA])

    def test_converted_because_you_said_so(self):
        self.play(self.home.video("a.mp4"), "--transcode", mode="stream")
        run = wait_for(self.conversions, "its conversion")[0]
        self.assertEqual(run[run.index("0:a:0?") + 1:], [*ON_CPU, *TO_AAC, *MATROSKA])


class ForACastDevice(MediaCase):
    """The same for a Google Cast device: H.264 in MP4, and no more than its model plays."""

    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        cls.home.with_core()
        cls.device = gcast.sim()
        cls.home.env.update(NO_PROXY=cls.device.host, no_proxy=cls.device.host)

    def setUp(self):
        super().setUp()
        self.device.reset()
        self.home.tvs(("kitchen", f"chromecast {self.device.host}"))

    def load(self):
        return self.device.state()["loads"][-1]["media"]

    def converts(self, name, probe):
        """The arguments of the conversion a video gets, as the device fetches it."""
        self.play(self.home.video(name, probe=probe), title=name, mode="stream")
        n = len(self.conversions())
        status, headers, body = self.get(self.path_of(self.load()["contentId"]), source=self.device.host)
        self.assertEqual((status, headers["Content-Type"], len(body)), (200, "video/mp4", BYTES))
        run = self.conversions()[n]
        return run[run.index("0:a:0?") + 1:]

    def test_each_kind(self):
        direct = [("a.mp4", info()), ("b.m4v", info(a="mp3")), ("c.mov", info()), ("d.webm", info(MKV, "vp9", "opus")),
                  ("e.webm", info(MKV, "vp8", "vorbis")), ("f.mp4", info(a=None, pix="yuvj420p"))]
        for name, probe in direct:
            with self.subTest(name):
                self.play(self.home.video(name, probe=probe), title=name, mode="direct")
                self.assertEqual(self.load()["contentType"], "video/webm" if name.endswith("webm") else "video/mp4")
        small = x264(into(1920, 1080))
        for name, probe, video, sound in (
                ("g.mkv", info(MKV), COPY, COPY_SOUND), ("h.mp4", info(a="ac3"), COPY, TO_AAC),
                ("i.mp4", info(v="hevc"), small, COPY_SOUND), ("j.mp4", info(pix="yuv422p"), small, COPY_SOUND),
                ("k.mp4", info(MKV), COPY, COPY_SOUND)):   # its name says MP4; it isn't
            with self.subTest(name):
                self.assertEqual(self.converts(name, probe), [*video, *sound, *FRAGMENTS])

    def test_no_bigger_or_faster_than_its_model_plays(self):
        uhd, hd60 = info(size=(3840, 2160)), info(size=(1280, 720), fps="60/1")
        for model, probe, scale in (("Google Nest Hub", info(size=(1920, 1080)), into(1280, 720)),
                                    ("Chromecast HD", uhd, into(1920, 1080)),
                                    ("Google Nest Hub Max", hd60, into(1280, 720) + ",fps=30")):
            with self.subTest(model):
                self.home.end()
                self.device.set(model=model)
                self.assertEqual(self.converts("a.mp4", probe), [*x264(scale), *COPY_SOUND, *FRAGMENTS])
        for model, probe in (("Chromecast Ultra", uhd), ("Chromecast", uhd), ("Google Nest Hub", hd60),
                             ("Google Nest Hub Max", info(fps="30000/1001"))):
            with self.subTest(model, as_it_is=True):
                self.home.end()
                self.device.set(model=model)
                self.play(self.home.video("a.mp4", probe=probe), mode="direct")

    def test_one_it_wont_play_above_1080p_is_made_smaller(self):
        self.device.set(model="Chromecast", refuse_load=True)
        self.ok("play", self.home.video("a.mp4", probe=info(size=(3840, 2160))))
        self.until(state=lambda s: s in ("error", "starting", "playing"), mode="stream")
        loads = [ld["media"]["contentId"].split("/")[3] for ld in self.device.state()["loads"]]
        self.assertEqual(loads[:2], ["file", "stream"])

    def test_subtitles_are_webvtt(self):
        film = self.home.video("a.mp4")
        pathlib.Path(film).with_suffix(".srt").write_text(SRT)
        self.play(film)
        track, = self.load()["tracks"]
        status, headers, body = self.get(self.path_of(track["trackContentId"]), source=self.device.host)
        self.assertEqual((status, headers["Content-Type"], body[:8]), (200, "text/vtt", b"WEBVTT\n\n"))


class Web(http.server.BaseHTTPRequestHandler):
    """A site with a video on it: it notes each request, and answers what `pages` says."""
    protocol_version = "HTTP/1.1"
    BODY = bytes(range(256)) * 8

    def log_message(self, *a):
        pass

    def do_GET(self):
        path = self.path.split("?")[0]
        self.server.seen.append((self.command, self.path, dict(self.headers.items())))
        page = self.server.pages.get(path)
        if isinstance(page, str):   # it's elsewhere
            self.send_response(302)
            self.send_header("Location", page)
            self.send_header("Content-Length", "0")
            return self.end_headers()
        if page is None:
            return self.send_error(404)
        ctype, data, *cut = page
        status, total = 200, len(data)
        m = re.fullmatch(r"bytes=(\d+)-(\d*)", self.headers.get("Range") or "")
        if m:
            a, b = int(m[1]), int(m[2] or total - 1)
            data, status = data[a:b + 1], 206
        if "gzip" in (self.headers.get("Accept-Encoding") or ""):
            data = gzip.compress(data)
        self.send_response(status)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data) + sum(cut)))
        self.send_header("Accept-Ranges", "bytes")
        if m:
            self.send_header("Content-Range", f"bytes {a}-{b}/{total}")
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(data)
        if cut:
            self.close_connection = True

    do_HEAD = do_GET


def site(test, pages):
    """A Web on a loopback address: its URL, with what it was asked in .seen."""
    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Web)
    srv.pages, srv.seen, srv.daemon_threads = pages, [], True
    srv.url = f"http://127.0.0.1:{srv.server_address[1]}"
    threading.Thread(target=srv.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True).start()
    test.addCleanup(srv.server_close)
    test.addCleanup(srv.shutdown)
    return srv


M3U8 = "application/vnd.apple.mpegurl"


class Links(MediaCase):
    """A web link: yt-dlp finds the media, and ffmpeg reads it through the service. The link and its
    media are on one host, as all of them here are on this computer: the Go caster fetches from
    there only for a link that's there itself."""

    def setUp(self):
        super().setUp()
        self.web = site(self, {"/media.mp4": ("video/mp4", Web.BODY)})
        self.link = f"{self.web.url}/watch?token={SECRET}"

    def play_link(self, path="/media.mp4", **link):
        """Plays a link whose media is that page of the site; the address ffmpeg was given."""
        self.home.set_plan(link={"title": "A song", "duration": 100, "vcodec": "avc1.64", "acodec": "mp4a.40.2",
                                 "url": f"{self.web.url}{path}?token={SECRET}", "http_headers": {"X-Auth": "h-" + SECRET},
                                 **link})
        n = len(self.conversions())
        self.ok("play", "--stdin", input=self.link + "\n")
        self.until(state="playing", mode="stream")
        run = wait_for(lambda: self.conversions()[n:], "its conversion")[0]
        self.web.seen.clear()   # the Go caster has a look at the media before it finds the TV
        return [run[i + 1] for i, a in enumerate(run) if a == "-i"]

    def relay(self, url, **kw):
        u = urllib.parse.urlsplit(url)
        return self.get(u.path, source="127.0.0.1", port=u.port, **kw)

    def test_what_is_run(self):
        url, = self.play_link()
        run, = self.home.tool_runs("yt-dlp")
        self.assertEqual(run["args"], [
            "-j", "--no-playlist", "--no-warnings", "-f",
            "bv*[vcodec^=avc1][height<=1080]+ba[acodec^=mp4a]/b[vcodec^=avc1][height<=1080]/bv*[height<=1080]+ba/b",
            "--batch-file", "-"])
        self.assertEqual(run["stdin"], self.link + "\n")
        self.assertRegex(url, rf"^http://127\.0\.0\.1:{self.home.port}/relay/[\w-]{{32}}/v\.mp4$")
        self.assertEqual(self.conversions()[0], [
            "-hide_banner", "-loglevel", "error", "-nostdin", *(["-protocol_whitelist", "http,tcp,crypto,data"] if ch.GO else []),
            "-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "5", "-i", url,
            "-map", "0:v:0", "-map", "0:a:0?", *COPY, *COPY_SOUND, *MATROSKA])
        st = self.status()
        self.assertEqual((st["title"], st["duration"], st["kind"]), ("A song", 100, "url"))
        everything = json.dumps([r["args"] for r in self.home.tool_runs()]) + self.home.daemon_log() + self.home.beam_text()
        self.assertNotIn(SECRET, everything)
        self.assertNotIn("/watch", everything)

    def test_picture_and_sound_apart(self):
        self.web.pages["/sound.m4a"] = ("audio/mp4", b"sound")
        urls = self.play_link(requested_formats=[
            {"url": f"{self.web.url}/media.mp4", "vcodec": "vp9", "acodec": "none", "width": 1280, "height": 720},
            {"url": f"{self.web.url}/sound.m4a", "vcodec": "none", "acodec": "opus", "http_headers": {"X-Auth": "its own"}}])
        self.assertEqual([self.relay(u)[2] for u in urls], [Web.BODY, b"sound"])
        self.assertEqual([h.get("X-Auth") for _, _, h in self.web.seen], ["h-" + SECRET, "its own"])
        run = self.conversions()[0]
        self.assertEqual(run[run.index("-map"):], ["-map", "0:v:0", "-map", "1:a:0?", *ON_CPU, *TO_AAC, *MATROSKA])

    def test_one_thats_live(self):
        self.play_link(is_live=True, duration=None)
        self.ok("seek", "50")
        wait_for(lambda: len(self.conversions()) > 1, "the next conversion")
        self.assertFalse([r for r in self.conversions() if "-ss" in r])   # there's nowhere to go back to

    def test_one_that_cant_be_played(self):
        for error, said in (("ERROR: Unsupported URL: " + self.link, "Unsupported URL: the link"),
                            ("", "yt-dlp failed"), ("WARNING: x\nERROR: [gen] Video unavailable", "[gen] Video unavailable")):
            with self.subTest(error):
                self.home.set_plan(link={"fails": error})
                self.ok("play", "--stdin", input=self.link + "\n")
                self.until(state="error", message=lambda m, s=said: m == s)
        self.assertIn("error (url, 1 of 1): the link couldn't be played", self.home.beam_text())
        self.assertNotIn(SECRET, self.home.daemon_log() + self.home.beam_text())

    def test_where_a_youtube_link_starts(self):
        self.home.set_plan(link={"title": "A song", "duration": 1000, "vcodec": "avc1", "acodec": "mp4a",
                                 "url": "https://media.invalid/v.mp4"})
        self.ok("play", "https://youtu.be/dQw4w9WgXcQ?t=1m30s")
        self.assertEqual(self.until(state="playing")["resumed_from"], 90)

    def test_the_relay_passes_the_file_on(self):
        url, = self.play_link()
        status, headers, body = self.relay(url)
        self.assertEqual((status, headers["Content-Type"], headers["Content-Length"], body),
                         (200, "video/mp4", str(len(Web.BODY)), Web.BODY))
        status, headers, body = self.relay(url, headers={"Range": "bytes=10-19"})
        self.assertEqual((status, headers["Content-Range"], body), (206, f"bytes 10-19/{len(Web.BODY)}", Web.BODY[10:20]))
        status, headers, body = self.relay(url, method="HEAD")
        self.assertEqual((status, headers["Content-Length"], body), (200, str(len(Web.BODY)), b""))
        self.assertEqual([m for m, _, _ in self.web.seen], ["GET", "GET", "HEAD"])
        for _, path, headers in self.web.seen:
            self.assertEqual((path, headers["X-Auth"]), (f"/media.mp4?token={SECRET}", "h-" + SECRET))

    def test_the_relay_is_for_this_computer(self):
        url, = self.play_link()
        path = urllib.parse.urlsplit(url).path
        key = path.split("/")[2]
        if ch.LINUX:
            self.assertEqual(self.get(path, source=self.tv.host)[0], 403)   # not even the TV
        for bad in ("/relay/nokey/v.mp4", f"/relay/{key}/7.mp4", f"{path}/x", "/relay/", f"/relay/{key}"):
            with self.subTest(bad):
                self.assertEqual(self.get(bad, source="127.0.0.1")[0], 404)
        self.assertEqual(self.web.seen, [])

    def test_what_the_site_answers(self):
        self.web.pages.update({"/moved": "/media.mp4", "/off": "ftp://127.0.0.1/x.mp4", "/round": "/round"})
        for page, want in (("/moved", 200), ("/off", 502), ("/gone", 404)):
            with self.subTest(page):
                url, = self.play_link(page)
                self.assertEqual(self.relay(url)[0], want)
        self.web.shutdown()
        self.web.server_close()
        self.assertEqual(self.relay(url)[0], 502)

    def test_secrets_stay_with_their_site(self):
        other = site(self, {"/film.mp4": ("video/mp4", b"elsewhere")})
        self.web.pages["/away"] = f"{other.url}/film.mp4?api_key={SECRET}&q=1"
        if ch.GO:   # another server on this computer isn't the link's own: nothing is asked of it
            self.home.set_plan(link={"url": f"{self.web.url}/away", "vcodec": "avc1", "http_headers": {"Cookie": SECRET}})
            self.ok("play", "--stdin", input=self.link + "\n")
            self.until(state="error", message=lambda m: m.startswith(f"the link's video leads to port {other.server_port} of 127.0.0.1."))
            self.assertEqual(other.seen, [])
            self.assertIn("the link's video leads to another port at home", self.home.beam_text())
            return
        url, = self.play_link("/away", http_headers={"Cookie": SECRET, "Authorization": SECRET, "User-Agent": "UA"})
        self.assertEqual(self.relay(url)[2], b"elsewhere")
        self.assertEqual(self.web.seen[0][2]["Cookie"], SECRET)
        (_, path, headers), = other.seen
        self.assertEqual((path, headers.get("User-Agent")), ("/film.mp4?q=1", "UA"))
        self.assertNotIn(SECRET, json.dumps(headers))

    def test_a_playlists_addresses_go_through_the_relay(self):
        other = site(self, {"/cdn.ts": ("video/mp2t", b"cdn")})
        self.web.pages.update({
            "/live/index.m3u8": (M3U8, (
                '#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI="key.bin"\n#EXTINF:2,\nseg1.ts\n#EXTINF:2,\n'
                f"/abs/seg2.ts?sig=2\n#EXTINF:2,\n{other.url}/cdn.ts?X-Plex-Token={SECRET}\nhttp://[bad/x.ts\n").encode()),
            "/live/key.bin": ("application/octet-stream", b"key"), "/live/seg1.ts": ("video/mp2t", b"one"),
            "/abs/seg2.ts": ("video/mp2t", b"two")})
        # (a compressed answer is never asked for, whatever yt-dlp says to send: nothing here could read it)
        url, = self.play_link("/live/index.m3u8", http_headers={"X-Auth": "h-" + SECRET, "accept-encoding": "gzip, deflate"})
        self.assertTrue(url.endswith("/v.m3u8"), url)   # ffmpeg reads HLS only from such a name
        status, headers, body = self.relay(url, headers={"Range": "bytes=5-", "Accept-Encoding": "gzip"})
        self.assertEqual((status, headers["Content-Type"], headers["Content-Length"]), (200, M3U8, str(len(body))))
        self.assertEqual([h.get("Range") for _, _, h in self.web.seen], [None])   # a part of it is no use
        text = body.decode()
        self.assertNotIn(SECRET, text)
        lines = text.splitlines()
        self.assertEqual(lines[-1], "http://[bad/x.ts")
        refs = [re.search(r'URI="([^"]+)"', text)[1], *(ln for ln in lines[:-1] if not ln.startswith("#"))]
        base = url.rsplit("/", 1)[0]
        self.assertTrue(all(r.startswith(base + "/") for r in refs), refs)
        self.assertEqual([r.rsplit(".", 1)[1] for r in refs], ["bin", "ts", "ts", "ts"])
        self.assertEqual([self.relay(r)[2] for r in refs[:3]], [b"key", b"one", b"two"])
        self.assertTrue(all(h["X-Auth"] == "h-" + SECRET for _, _, h in self.web.seen))
        if ch.GO:
            self.assertEqual((self.relay(refs[3])[0], other.seen), (403, []))
        else:
            self.assertEqual(self.relay(refs[3])[2], b"cdn")
            self.assertEqual(other.seen[0][1], "/cdn.ts")
        # Asked again, a playlist gives the same addresses: ffmpeg takes a new one for a new piece
        self.assertEqual(self.relay(url)[2].decode(), text)

    def test_a_playlist_by_its_type_alone(self):
        self.web.pages["/list"] = (M3U8, b"#EXTM3U\nseg1.ts\n")
        url, = self.play_link("/list")
        status, _, body = self.relay(url, headers={"Range": "bytes=3-"})
        self.assertEqual((status, body[:8]), (200, b"#EXTM3U\n"))   # whole, though a part was asked for
        self.assertIn(b"/relay/", body)

    def test_a_playlist_that_cant_be_passed_on_fails_whole(self):
        long = b"#EXTM3U\nseg1.ts\nseg" + b"x" * 5000 + b".ts\n"
        many = b"#EXTM3U\n" + b"".join(b"s%d.ts\n" % i for i in range(20001))
        for name, page in (("an entry too long", (M3U8, long)), ("too many entries", (M3U8, many)),
                           ("cut short", (M3U8, b"#EXTM3U\nseg1.ts\n", 100)),
                           ("too big", (M3U8, b"#EXTM3U\n" + b"#" * (8 << 20)))):
            with self.subTest(name):
                self.web.pages["/l.m3u8"] = page
                url, = self.play_link("/l.m3u8")
                self.assertEqual(self.relay(url)[0], 502)

    def test_the_newest_eight_links_are_kept(self):
        first, = self.play_link()
        if ch.GO:   # Go's relay forgets a link once something else plays
            self.play_link()
            self.assertEqual(self.relay(first)[0], 404)
            return
        for _ in range(7):
            self.play_link()
        self.assertEqual(self.relay(first)[0], 200)
        self.play_link()
        self.assertEqual(self.relay(first)[0], 404)


class Library(MediaCase):
    """An item of a Jellyfin library. Its server is on this computer's own loopback address, which
    no TV could fetch from, so it's always converted here; one on the LAN, which the TV fetches
    from itself, can't be had in a test."""

    MOVIE = {"Id": "m1", "Name": "Arrival", "Type": "Movie", "ProductionYear": 2016, "RunTimeTicks": 6960 * 10**7,
             "UserData": {"PlaybackPositionTicks": 600 * 10**7},
             "MediaSources": [{"Id": "srcm1", "Container": "mkv", "MediaStreams": [
                 {"Type": "Video", "Codec": "h264", "BitDepth": 8, "Index": 0, "Width": 3840, "Height": 1600},
                 {"Type": "Audio", "Codec": "aac", "Index": 1, "IsDefault": True},
                 {"Type": "Subtitle", "Codec": "srt", "Index": 3, "IsExternal": True, "IsTextSubtitleStream": True}]}]}

    def setUp(self):
        super().setUp()
        case = self
        self.seen, self.server_id = [], "jf-1"

        class Jellyfin(http.server.BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def do_GET(self):
                u = urllib.parse.urlsplit(self.path)
                q = dict(urllib.parse.parse_qsl(u.query))
                length = int(self.headers.get("Content-Length") or 0)
                self.rfile.read(length)
                case.seen.append((self.path, dict(self.headers.items())))
                data, ctype = None, "application/json"
                if u.path == "/Users/AuthenticateByName":
                    data = {"AccessToken": SECRET, "User": {"Id": "u1"}}
                elif f'Token="{SECRET}"' not in (self.headers.get("Authorization") or ""):
                    return self.send_error(401)
                elif u.path == "/System/Info":
                    data = {"ServerName": "Home", "Id": case.server_id}
                elif u.path == "/Items":
                    data = {"Items": [case.MOVIE] if q.get("Ids") == "m1" else []}
                elif u.path.endswith("/Stream.srt"):
                    data, ctype = SRT.encode(), "text/plain"
                elif u.path == "/Videos/m1/stream.mkv":
                    data, ctype = b"the film", "video/x-matroska"
                if data is None:
                    return self.send_error(404)
                data = data if isinstance(data, bytes) else json.dumps(data).encode()
                self.send_response(200)
                self.send_header("Content-Type", ctype)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)
            do_POST = do_GET
        srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Jellyfin)
        srv.daemon_threads = True
        threading.Thread(target=srv.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True).start()
        self.addCleanup(srv.server_close)
        self.addCleanup(srv.shutdown)
        self.url = f"http://127.0.0.1:{srv.server_address[1]}"
        self.add()

    def add(self):
        p = self.cast("library", "add", "jellyfin", self.url, "--name", "jf", input="alice\npw\n", tool="installed-beam")
        self.assertEqual(p.returncode, 0, p.stderr)

    def test_one_plays(self):
        self.ok("play", "library:jf:m1")
        st = self.until(state="playing")
        self.assertEqual((st["title"], st["kind"], st["mode"], st["resumed_from"], st["subtitles"], st["src"]),
                         ("Arrival (2016)", "library", "stream", 600, True, "library:jf:m1"))
        run = wait_for(self.conversions, "its conversion")[0]
        self.assertEqual(run[run.index("-ss") + 1], "600.0")
        relay = run[run.index("-i") + 1]
        self.assertEqual(run[run.index("0:a:0?") + 1:], [*COPY, *COPY_SOUND, *MATROSKA])
        self.assertEqual(self.get(self.path_of(relay), source="127.0.0.1")[2], b"the film")
        token = self.path().split("/")[2]
        self.assertEqual(self.get(f"/subs/{token}/subtitles.srt")[2].decode(), SRT)
        self.assertEqual(self.home.tool_runs("ffprobe"), [])   # the server says what it is
        # The library's token goes to its server, and nowhere else
        everything = json.dumps([self.home.tool_runs(), st, self.home.saved("queue.json"), self.home.saved("positions.json"),
                                 self.tv.state()]) + self.home.daemon_log() + self.home.beam_text()
        self.assertNotIn(SECRET, everything)
        self.assertNotIn("Arrival", self.home.daemon_log() + self.home.beam_text())

    def test_a_place_remembered_here_comes_first(self):
        self.home.state_dir.mkdir(parents=True, exist_ok=True)
        (self.home.state_dir / "positions.json").write_text(json.dumps({"library:jf:m1": {"pos": 0, "dur": 6960, "at": 1}}))
        self.ok("play", "library:jf:m1")
        self.assertEqual(self.until(state="playing")["resumed_from"], 0)

    def test_one_thats_gone(self):
        self.fails("play", "library:jf:m9", err="jf has no item m9")

    def test_a_name_that_means_another_server_now(self):
        self.ok("play", self.home.video("a.mp4"), "library:jf:m1")
        self.until(state="playing")
        self.server_id = "jf-2"
        self.add()
        self.seen.clear()
        self.ok("next")
        self.until(state="error", message="the library jf is another server now; find this video there again")
        self.assertEqual([p for p, _ in self.seen if p.startswith("/Items")], [])


class RealTools(MediaCase):
    """The real ffmpeg, ffprobe and yt-dlp, on videos a second long."""

    def real(self, *tools):
        for tool in tools:
            found = shutil.which(tool)
            if not found:
                self.skipTest(f"no {tool} here")
            link = self.home.bin / tool
            kept = link.read_text()
            link.unlink()
            link.symlink_to(found)
            self.addCleanup(self.home.script, tool, kept.split("\n", 1)[1].rstrip("\n"))

    def make(self, name, *args):
        """A video of two seconds made by ffmpeg."""
        path = str(self.home.videos / name)
        r = subprocess.run([shutil.which("ffmpeg"), "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=s=160x120:r=10:d=2",
                            "-f", "lavfi", "-i", "sine=d=2", *args, path],
                           check=False, capture_output=True, text=True, stdin=subprocess.DEVNULL)
        if r.returncode:
            self.skipTest(f"this ffmpeg can't make a {name}: {r.stderr.strip()[-200:]}")
        return path

    def kind(self, data):
        """(container, video codec, audio codec, size) of what was served, by ffprobe."""
        path = self.home.root / "served"
        path.write_bytes(data)
        r = subprocess.run([shutil.which("ffprobe"), "-v", "error", "-show_entries",
                            "format=format_name:stream=codec_name,width,height", "-of", "json", str(path)],
                           capture_output=True, text=True, check=True, stdin=subprocess.DEVNULL)
        j = json.loads(r.stdout)
        v, a = j["streams"]
        return j["format"]["format_name"], v["codec_name"], a["codec_name"], (v["width"], v["height"])

    def test_one_it_plays(self):
        self.real("ffmpeg", "ffprobe")
        film = self.make("a.mp4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac")
        st = self.play(film, mode="direct")
        self.assertEqual(st["duration"], 2)
        self.assertEqual(self.get(self.path())[2], pathlib.Path(film).read_bytes())

    def test_one_it_doesnt(self):
        self.real("ffmpeg", "ffprobe")
        self.play(self.make("a.avi", "-c:v", "mpeg4", "-c:a", "mp3"), mode="stream")
        status, _, body = self.get(self.path())
        self.assertEqual((status, self.kind(body)), (200, ("matroska,webm", "h264", "mp3", (160, 120))))

    def test_subtitles_inside_it(self):
        self.real("ffmpeg", "ffprobe")
        plain = self.make("plain.mkv", "-c:v", "mpeg4", "-c:a", "aac")
        srt = self.home.videos / "words.txt"
        srt.write_text("1\n00:00:00,500 --> 00:00:01,500\nHello\n")
        film = str(self.home.videos / "with.mkv")
        subprocess.run([shutil.which("ffmpeg"), "-v", "error", "-i", plain, "-f", "srt", "-i", str(srt), "-map", "0", "-map", "1",
                        "-c", "copy", film], check=True, stdin=subprocess.DEVNULL)
        self.assertTrue(self.play(film)["subtitles"])
        token = self.path().split("/")[2]
        self.assertEqual(self.get(f"/subs/{token}/subtitles.srt")[2].decode().strip(),
                         "1\n00:00:00,500 --> 00:00:01,500\nHello")

    def test_a_link(self):
        self.real("ffmpeg", "ffprobe", "yt-dlp")
        film = self.make("a.mp4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart")
        web = site(self, {"/a.mp4": ("video/mp4", pathlib.Path(film).read_bytes())})
        self.ok("play", f"{web.url}/a.mp4")
        st = self.until(state="playing", timeout=120)
        self.assertEqual((st["mode"], st["title"]), ("stream", "a"))
        status, _, body = self.get(self.path())
        self.assertEqual(status, 200)
        self.assertEqual(self.kind(body)[0], "matroska,webm")


if __name__ == "__main__":
    unittest.main()
