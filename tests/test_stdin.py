"""Links, paths and search text reach Beam's tools on stdin, never on a command line.

Any program on the computer can read another's command line (ps, /proc/PID/cmdline), and a
pasted link may carry an access token. So the plugin, the Mac app and the web remote hand
them over with --stdin, the tools pass them on to yt-dlp the same way (--batch-file - for a
link, --config-locations - for a search), and
ffmpeg reads a link through cast's relay. The stand-ins for yt-dlp and ffmpeg here record
their arguments, and no secret may be in any of them. The relay hands a token only to the
server it came from, and the real ffmpeg plays an HLS playlist through it (RelaySecretsTests)."""

import asyncio
import atexit
import contextlib
import gzip
import http.server
import importlib.util
import io
import json
import os
import pathlib
import re
import shlex
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import unittest
import urllib.error
import urllib.request
from importlib.machinery import SourceFileLoader
from unittest import mock

sys.dont_write_bytecode = True
# Never read or migrate the real settings: every test sees an empty config and state.
_SANDBOX = tempfile.mkdtemp(prefix="beam-stdin-tests-")
atexit.register(shutil.rmtree, _SANDBOX, True)
os.environ["XDG_CONFIG_HOME"] = os.path.join(_SANDBOX, "config")
os.environ["XDG_STATE_HOME"] = os.path.join(_SANDBOX, "state")
# nor the real runtime directory: cast makes its own there (and sets its mode) on import
os.environ["XDG_RUNTIME_DIR"] = os.path.join(_SANDBOX, "run")
os.makedirs(os.environ["XDG_RUNTIME_DIR"], mode=0o700)

ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN_DIR = ROOT / ".local" / "bin"
SHARE_DIR = ROOT / ".local" / "share" / "beam"
PLUGIN = ROOT / ".config" / "omarchy" / "plugins" / "eyad.beam"
MAC = ROOT / "macos" / "Sources" / "Beam"
sys.path.insert(0, str(SHARE_DIR))

import library  # noqa: E402
import tvcommon  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
# The bash beam runs beam-core tv for an LG TV: here, a stand-in that runs the lgtv stub on PATH
STUB_CORE = str(pathlib.Path(__file__).resolve().parent / "stubs" / "beam-core")


def load_script(name):
    spec = importlib.util.spec_from_loader(name, SourceFileLoader(name, str(BIN_DIR / name)))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


cast_mod = load_script("cast")
lgtv_mod = load_script("lgtv")
samsungtv_mod = load_script("samsungtv")
androidtv_mod = load_script("androidtv")

SECRET = "s3cret-t0ken"
LINK = f"https://example.com/watch?v=dQw4w9WgXcQ&token={SECRET}"

# Stand-ins that record their arguments (and stdin) as a JSON line in $ARGV_LOG.
YTDLP = r'''#!PYTHON
import json, os, sys
data = sys.stdin.read() if "-" in sys.argv else ""
with open(os.environ["ARGV_LOG"], "a") as f:
    f.write(json.dumps({"argv": sys.argv, "stdin": data}) + "\n")
if os.environ.get("YTDLP_FAIL") == "query":   # as yt-dlp does when YouTube's answer is malformed
    q = data.strip().strip("'").split(":", 1)[1]
    sys.exit(print(f'ERROR: [youtube:search] query "{q}" page 1: Failed to parse JSON', file=sys.stderr) or 1)
if os.environ.get("YTDLP_FAIL"):
    sys.exit(print("ERROR: Unsupported URL: " + data.strip(), file=sys.stderr) or 1)
if "--flat-playlist" in sys.argv:
    print(json.dumps({"entries": [{"id": "dQw4w9WgXcQ", "title": "found"}]}))
else:
    print(os.environ.get("YTDLP_JSON", "{}"))
'''
# ffmpeg: fetches each input over HTTP, as the real one does, and writes it to stdout
FFMPEG = r'''#!PYTHON
import json, os, sys, urllib.request
with open(os.environ["ARGV_LOG"], "a") as f:
    f.write(json.dumps({"argv": sys.argv, "stdin": ""}) + "\n")
args = sys.argv[1:]
for i, a in enumerate(args):
    if a == "-i":
        with urllib.request.urlopen(args[i + 1], timeout=10) as r:
            sys.stdout.buffer.write(r.read())
'''


class Recorder:
    """A bin folder of stand-ins put first on PATH, and what they recorded."""

    def __init__(self, test, **scripts):
        tmp = tempfile.TemporaryDirectory()
        test.addCleanup(tmp.cleanup)
        self.dir = pathlib.Path(tmp.name)
        self.log = self.dir / "argv.log"
        for name, text in scripts.items():
            path = self.dir / name.replace("_", "-")
            path.write_text(text.replace("PYTHON", sys.executable, 1))  # no /usr/bin/env in nix's sandbox
            path.chmod(0o755)
        env = {"PATH": f"{self.dir}{os.pathsep}{os.environ['PATH']}", "ARGV_LOG": str(self.log)}
        patcher = mock.patch.dict(os.environ, env)
        patcher.start()
        test.addCleanup(patcher.stop)

    def calls(self):
        if not self.log.exists():
            return []
        return [json.loads(line) for line in self.log.read_text().splitlines()]

    def argvs(self):
        return [c["argv"] for c in self.calls()]


def fake_stdin(data):
    if isinstance(data, str):
        data = data.encode()
    return io.TextIOWrapper(io.BytesIO(data), encoding="utf-8")


def assert_nowhere(test, argvs, *secrets):
    for argv in argvs:
        for s in secrets:
            test.assertFalse(any(s in a for a in argv), f"{s!r} in {argv}")


class StdinReadingTests(unittest.TestCase):
    def test_one_line(self):
        self.assertEqual(tvcommon.stdin_line(stream=io.BytesIO(b"  https://a/b  \nignored\n")), "https://a/b")
        self.assertEqual(tvcommon.stdin_line(stream=io.BytesIO(b"no newline")), "no newline")
        self.assertEqual(tvcommon.stdin_line(stream=io.BytesIO(b"crlf\r\n")), "crlf")

    def test_the_size_limit(self):
        limit = tvcommon.STDIN_LINE_MAX
        self.assertEqual(len(tvcommon.stdin_line(stream=io.BytesIO(b"x" * limit + b"\n"))), limit)
        self.assertEqual(len(tvcommon.stdin_line(stream=io.BytesIO(b"x" * limit))), limit)
        self.assertEqual(len(tvcommon.stdin_line(stream=io.BytesIO(b"x" * limit + b"\r\n"))), limit)
        for data in (b"x" * (limit + 1), b"x" * (limit + 1) + b"\n", b"x" * (limit * 4),
                     b"x" * limit + b"\r\rb\n"):  # cut off at the CRs: not the whole line
            with self.subTest(size=len(data)), self.assertRaises(tvcommon.StdinError) as e:
                tvcommon.stdin_line(stream=io.BytesIO(data))
            self.assertIn("16 KB", str(e.exception))

    def test_lines_and_their_limits(self):
        self.assertEqual(tvcommon.stdin_lines(stream=io.BytesIO(b"a\n\n  b \r\nc\n \n")), ["a", "  b ", "c"])
        # Only LF ends a line: a path may hold U+2028 (which splitlines() would cut at) or a form feed
        odd = "part\u2028one \x0c.mkv"
        self.assertEqual(tvcommon.stdin_lines(stream=io.BytesIO(f"{odd}\r\n/b.mkv".encode())), [odd, "/b.mkv"])
        with self.assertRaises(tvcommon.StdinError):
            tvcommon.stdin_lines(stream=io.BytesIO(b"a\n" * (tvcommon.STDIN_MAX // 2 + 1)))
        with self.assertRaises(tvcommon.StdinError):
            tvcommon.stdin_lines(stream=io.BytesIO(b"x" * (tvcommon.STDIN_LINE_MAX + 1)))
        self.assertEqual(len(tvcommon.stdin_lines(stream=io.BytesIO(b"x\n" * 1000))), 1000)

    def test_nothing_or_not_text_is_refused_without_quoting_it(self):
        for data in (b"", b"\n\n", b"  \n"):
            with self.subTest(data=data), self.assertRaises(tvcommon.StdinError):
                tvcommon.stdin_line(stream=io.BytesIO(data))
            with self.subTest(data=data), self.assertRaises(tvcommon.StdinError):
                tvcommon.stdin_lines(stream=io.BytesIO(data))
        with self.assertRaises(tvcommon.StdinError) as e:
            tvcommon.stdin_line(stream=io.BytesIO(SECRET.encode() + b"\xff\n"))
        self.assertNotIn(SECRET, str(e.exception))

    def test_arguments_or_stdin(self):
        self.assertEqual(tvcommon.arg_or_stdin(["dQw4w9WgXcQ"], "usage"), "dQw4w9WgXcQ")
        self.assertEqual(tvcommon.arg_or_stdin(["two", "words"], "usage", join=True), "two words")
        with mock.patch.object(sys, "stdin", fake_stdin("from stdin\n")):
            self.assertEqual(tvcommon.arg_or_stdin(["--stdin"], "usage"), "from stdin")
        for args in ([], ["a", "b"], ["--stdin", "x"]):
            with self.subTest(args=args), self.assertRaises(tvcommon.StdinError) as e:
                tvcommon.arg_or_stdin(args, "usage: x")
            self.assertEqual(str(e.exception), "usage: x")

    def test_errors_never_quote_a_link(self):
        self.assertEqual(tvcommon.redact_links(f"Unsupported URL: {LINK} (oops)"), "Unsupported URL: the link (oops)")
        with self.assertRaises(ValueError) as e:
            tvcommon.parse_youtube_id(LINK.replace("dQw4w9WgXcQ", "short"))
        self.assertNotIn(SECRET, str(e.exception))


class YouTubeSearchTests(unittest.TestCase):
    def setUp(self):
        self.rec = Recorder(self, yt_dlp=YTDLP)

    def search(self, mod, args, stdin=""):
        out = io.StringIO()
        with mock.patch.object(sys, "stdin", fake_stdin(stdin)), contextlib.redirect_stdout(out):
            mod.cmd_ytsearch(args)
        return [json.loads(line) for line in out.getvalue().splitlines()]

    def test_the_search_goes_to_ytdlp_on_stdin(self):
        for mod in (lgtv_mod, androidtv_mod):
            with self.subTest(tool=mod.__name__):
                self.rec.log.unlink(missing_ok=True)
                found = self.search(mod, ["--stdin"], f"cats {SECRET}\n")
                self.assertEqual(found[0]["id"], "dQw4w9WgXcQ")
                (call,) = self.rec.calls()
                self.assertEqual(shlex.split(call["stdin"], comments=True), [f"ytsearch15:cats {SECRET}"])
                self.assertEqual(call["argv"][-2:], ["--config-locations", "-"])
                assert_nowhere(self, self.rec.argvs(), SECRET, "cats")

    def test_the_old_argument_form_still_works_and_stays_off_ytdlps_command_line(self):
        found = self.search(lgtv_mod, ["cats", SECRET])
        self.assertEqual(found[0]["title"], "found")
        self.assertEqual(shlex.split(self.rec.calls()[0]["stdin"], comments=True), [f"ytsearch15:cats {SECRET}"])
        assert_nowhere(self, self.rec.argvs(), SECRET)

    def test_a_newline_cant_start_another_ytdlp_entry(self):
        self.search(lgtv_mod, ["cats\nhttps://evil.example/x"])
        self.assertEqual(self.rec.calls()[0]["stdin"].count("\n"), 1)
        self.assertEqual(shlex.split(self.rec.calls()[0]["stdin"], comments=True),
                         ["ytsearch15:cats https://evil.example/x"])

    def test_a_hashtag_or_quote_in_a_search_is_kept_whole(self):
        # yt-dlp reads its options file with shlex (comments on); in a batch file, " #shorts"
        # would have been cut off as a comment
        for query in ("cats #shorts", "it's \"quoted\" -- --flag ;x ]y"):
            with self.subTest(query=query):
                self.rec.log.unlink(missing_ok=True)
                self.search(lgtv_mod, ["--stdin"], query + "\n")
                (call,) = self.rec.calls()
                self.assertEqual(shlex.split(call["stdin"], comments=True), [f"ytsearch15:{query}"])

    def test_a_failed_search_says_why_without_the_link(self):
        with mock.patch.dict(os.environ, {"YTDLP_FAIL": "1"}), self.assertRaises(SystemExit) as e:
            self.search(lgtv_mod, ["--stdin"], "cats " + LINK + "\n")
        self.assertNotIn(SECRET, str(e.exception.code))
        # the search (its words and the link in it) is named as a whole, before links are rewritten
        self.assertNotIn("cats", str(e.exception.code))
        self.assertIn("the search", str(e.exception.code))

    def test_a_link_isnt_searched_for(self):
        # yt-dlp would look for the words of the link and find junk: the remotes play it instead
        for link in (LINK, f" HTTPS://youtu.be/dQw4w9WgXcQ?si={SECRET} "):
            with self.subTest(link=link), self.assertRaises(SystemExit) as e:
                self.search(lgtv_mod, ["--stdin"], link + "\n")
            self.assertIn("that's a link, not a search", str(e.exception.code))
            self.assertNotIn(SECRET, str(e.exception.code))
        self.assertEqual(self.rec.calls(), [])

    def test_a_failed_search_never_quotes_the_search(self):
        for mod in (lgtv_mod, androidtv_mod):
            with self.subTest(tool=mod.__name__), mock.patch.dict(os.environ, {"YTDLP_FAIL": "query"}), \
                    self.assertRaises(SystemExit) as e:
                self.search(mod, ["--stdin"], f"cats {SECRET}\n")
            self.assertNotIn(SECRET, str(e.exception.code))
            self.assertIn("the search", str(e.exception.code))

    def test_too_much_on_stdin_is_refused(self):
        with self.assertRaises(SystemExit) as e:
            self.search(androidtv_mod, ["--stdin"], "x" * (tvcommon.STDIN_LINE_MAX + 10))
        self.assertIn("16 KB", str(e.exception.code))
        self.assertEqual(self.rec.calls(), [])


class YouTubePlayTests(unittest.TestCase):
    def test_lgtv(self):
        for args, stdin in ((["--stdin"], LINK + "\n"), ([LINK], "")):
            with self.subTest(args=args), mock.patch.object(sys, "stdin", fake_stdin(stdin)), \
                    mock.patch.object(lgtv_mod, "tv_host", return_value="192.0.2.20"), \
                    mock.patch.object(lgtv_mod, "dial_youtube"), \
                    mock.patch.object(lgtv_mod, "play_video") as play, \
                    contextlib.redirect_stdout(io.StringIO()):
                lgtv_mod.cmd_youtube(args)
            self.assertEqual(play.call_args.args[:2], ("192.0.2.20", "dQw4w9WgXcQ"))

    def test_lgtv_starts_where_the_link_says(self):
        for link, start in (("https://youtu.be/dQw4w9WgXcQ?t=1m30s", 90),
                            ("https://www.youtube.com/watch?v=dQw4w9WgXcQ&start=7", 7),
                            ("dQw4w9WgXcQ", 0)):
            with self.subTest(link=link), mock.patch.object(sys, "stdin", fake_stdin(link + "\n")), \
                    mock.patch.object(lgtv_mod, "tv_host", return_value="192.0.2.20"), \
                    mock.patch.object(lgtv_mod, "dial_youtube"), \
                    mock.patch.object(lgtv_mod, "peek_foreground", new=mock.AsyncMock(return_value="")), \
                    mock.patch.object(lgtv_mod, "play_video") as play, \
                    contextlib.redirect_stdout(io.StringIO()):
                lgtv_mod.cmd_youtube(["--stdin"])
            self.assertEqual(play.call_args.kwargs["start"], start)

    def test_lgtv_notes_the_app_before_the_wait(self):
        # A caller that gives up on the wait (beam web's timeout) mustn't lose what was on before
        order = []
        with mock.patch.object(sys, "stdin", fake_stdin(LINK + "\n")), \
                mock.patch.object(lgtv_mod, "tv_host", return_value="192.0.2.20"), \
                mock.patch.object(lgtv_mod, "dial_youtube"), \
                mock.patch.object(lgtv_mod, "peek_foreground", new=mock.AsyncMock(return_value="netflix")), \
                mock.patch.object(lgtv_mod, "note_launch", side_effect=lambda *a: order.append("note")), \
                mock.patch.object(lgtv_mod, "play_video", side_effect=lambda *a, **k: order.append("play")), \
                contextlib.redirect_stdout(io.StringIO()):
            lgtv_mod.cmd_youtube(["--stdin"])
        self.assertEqual(order, ["note", "play"])

    def test_lgtv_types_text_from_stdin(self):
        calls = []

        class FakeTV:
            async def call(self, uri, payload=None):
                calls.append((uri, payload))
                return {}

        with mock.patch.object(sys, "stdin", fake_stdin(f"{SECRET} words\n")), \
                mock.patch.object(lgtv_mod, "tv_keyboard_open", new=mock.AsyncMock(return_value=True)):
            asyncio.run(lgtv_mod.cmd_type(FakeTV(), ["--enter", "--stdin"]))
        self.assertEqual(calls[0], ("ssap://com.webos.service.ime/insertText", {"text": f"{SECRET} words", "replace": 0}))
        self.assertEqual(calls[1][0], "ssap://com.webos.service.ime/sendEnterKey")

    def test_typed_text_keeps_its_spaces(self):
        # beam web types as you go: "dune " then "part two" must come out "dune part two"
        calls = []

        class FakeTV:
            async def call(self, uri, payload=None):
                calls.append(payload)
                return {}

        for text in ("dune ", "  two\r\n"):
            with mock.patch.object(sys, "stdin", fake_stdin(text if text.endswith("\n") else text + "\n")), \
                    mock.patch.object(lgtv_mod, "tv_keyboard_open", new=mock.AsyncMock(return_value=True)):
                asyncio.run(lgtv_mod.cmd_type(FakeTV(), ["--stdin"]))
        self.assertEqual([c["text"] for c in calls], ["dune ", "  two"])
        sent = []

        class AndroidTV:
            def __init__(self, *a):
                self.r = mock.Mock(send_text=sent.append)
                self.pressed = False

            async def __aenter__(self):
                return self

            async def __aexit__(self, *exc):
                return False

        with mock.patch.object(sys, "stdin", fake_stdin(" part two \n")), \
                mock.patch.object(androidtv_mod, "TV", AndroidTV), mock.patch.object(androidtv_mod, "adb_conf", return_value=None):
            asyncio.run(androidtv_mod.cmd_type(["--stdin"]))
        self.assertEqual(sent, [" part two "])

    def test_type_stdin_takes_no_other_words(self):
        with mock.patch.object(sys, "stdin", fake_stdin("x\n")), self.assertRaises(SystemExit):
            asyncio.run(lgtv_mod.cmd_type(mock.Mock(), ["--stdin", "more"]))

    def test_samsung(self):
        for args, stdin in ((["--stdin"], LINK + "\n"), ([LINK], "")):
            with self.subTest(args=args), mock.patch.object(sys, "stdin", fake_stdin(stdin)), \
                    mock.patch.object(samsungtv_mod, "run_app") as run_app:
                samsungtv_mod.cmd_youtube(args)
            run_app.assert_called_once_with(samsungtv_mod.YOUTUBE, "DEEP_LINK", "v=dQw4w9WgXcQ")

    def test_android(self):
        launched = []

        class FakeTV:
            def __init__(self, *a):
                self.r = mock.Mock(send_launch_app_command=launched.append)

            async def __aenter__(self):
                return self

            async def __aexit__(self, *exc):
                return False

            async def launch(self, link, what=None):
                self.r.send_launch_app_command(link)

        for args, stdin in ((["--stdin"], LINK + "\n"), ([LINK], "")):
            with self.subTest(args=args), mock.patch.object(sys, "stdin", fake_stdin(stdin)), \
                    mock.patch.object(androidtv_mod, "TV", FakeTV):
                asyncio.run(androidtv_mod.cmd_youtube(args))
        self.assertEqual(launched, ["https://www.youtube.com/watch?v=dQw4w9WgXcQ"] * 2)
        with mock.patch.object(sys, "stdin", fake_stdin("https://youtu.be/dQw4w9WgXcQ?t=95\n")), \
                mock.patch.object(androidtv_mod, "TV", FakeTV):
            asyncio.run(androidtv_mod.cmd_youtube(["--stdin"]))
        self.assertEqual(launched[-1], "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=95s")

    def test_a_link_android_tv_refuses_isnt_quoted_back(self):
        fail_launch = androidtv_mod.TV.fail_launch

        class Refusing:
            async def __aenter__(self):
                return self

            async def __aexit__(self, *exc):
                return False

            async def launch(self, link, what=None):
                fail_launch(link, what)  # as when the TV reports it can't open it

        link = f"https://example.com/v?t={SECRET}"
        with mock.patch.object(sys, "stdin", fake_stdin(link + "\n")), \
                mock.patch.object(androidtv_mod, "TV", Refusing), self.assertRaises(SystemExit) as e:
            asyncio.run(androidtv_mod.cmd_open(["--stdin"]))
        self.assertNotIn(SECRET, str(e.exception.code))
        self.assertIn("couldn't open the link", str(e.exception.code))

    def test_a_link_without_a_video_isnt_quoted_back(self):
        with mock.patch.object(sys, "stdin", fake_stdin(f"https://example.com/?t={SECRET}\n")), \
                self.assertRaises(SystemExit) as e:
            samsungtv_mod.cmd_youtube(["--stdin"])
        self.assertNotIn(SECRET, str(e.exception.code))


class Upstream(http.server.BaseHTTPRequestHandler):
    """A media server that wants its token (in the query) and a header, like a signed CDN link."""
    seen = []      # (path, X-Auth) of every request
    ranges = []    # (path, Range) of every request
    encodings = []  # Accept-Encoding of every request
    BODY = bytes(range(256)) * 64

    def log_message(self, *a):
        pass

    def do_GET(self):
        Upstream.seen.append((self.path, self.headers.get("X-Auth")))
        Upstream.ranges.append((self.path, self.headers.get("Range")))
        Upstream.encodings.append(self.headers.get("Accept-Encoding"))
        if self.headers.get("X-Auth") != "hdr-" + SECRET:
            return self.send_error(401)
        path = self.path.split("?")[0]
        if path in ("/redirect", "/redirect-ftp"):
            self.send_response(302)
            self.send_header("Location", "/media.mp4?token=" + SECRET if path == "/redirect"
                             else "ftp://127.0.0.1:1/x")
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        if path == "/media.mp4" and SECRET in self.path:
            data, status, extra = self.BODY, 200, {}
            m = re.fullmatch(r"bytes=(\d+)-(\d*)", self.headers.get("Range") or "")
            if m:
                a, b = int(m.group(1)), int(m.group(2) or len(data) - 1)
                data, status = data[a:b + 1], 206
                extra = {"Content-Range": f"bytes {a}-{b}/{len(self.BODY)}"}
            ctype = "video/mp4"
        elif path == "/live/index.m3u8" and SECRET in self.path:
            data, status, extra, ctype = (
                "#EXTM3U\n#EXT-X-TARGETDURATION:2\n"
                '#EXT-X-KEY:METHOD=AES-128,URI="key.bin"\n'
                "#EXTINF:2,\nseg1.ts\n"
                "#EXTINF:2,\n/abs/seg2.ts?sig=" + SECRET + "\n"
                "#EXTINF:2,\n../up/seg3.ts\n").encode(), 200, {}, "application/vnd.apple.mpegurl"
        elif path == "/live/long.m3u8":   # an entry too long to relay
            data, status, extra, ctype = (
                "#EXTM3U\n#EXTINF:2,\nseg1.ts\n#EXTINF:2,\nseg" + "x" * 5000 + ".ts\n"
            ).encode(), 200, {}, "application/vnd.apple.mpegurl"
        elif path == "/noext":   # an address without an extension that leads to a playlist
            self.send_response(302)
            self.send_header("Location", "/live/plain.m3u8")
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        elif path == "/live/plain.m3u8":   # a playlist served as anything, which answers a range
            data, status, extra, ctype = b"#EXTM3U\n#EXTINF:2,\nseg1.ts\n", 200, {}, "application/octet-stream"
            m = re.fullmatch(r"bytes=(\d+)-", self.headers.get("Range") or "")
            if m:
                a = int(m.group(1))
                data, status = data[a:], 206
                extra = {"Content-Range": f"bytes {a}-{a + len(data) - 1}/{a + len(data)}"}
        elif path == "/live/short.m3u8":   # says it's longer than it is: the connection ends early
            data = b"#EXTM3U\n#EXTINF:2,\nseg1.ts\n"
            self.send_response(200)
            self.send_header("Content-Type", "application/vnd.apple.mpegurl")
            self.send_header("Content-Length", str(len(data) + 100))
            self.end_headers()
            self.wfile.write(data)
            self.close_connection = True
            return
        elif path in ("/live/seg1.ts", "/abs/seg2.ts", "/up/seg3.ts", "/live/key.bin"):
            data, status, extra, ctype = path.encode(), 200, {}, "video/mp2t"
        else:
            return self.send_error(404)
        if "gzip" in (self.headers.get("Accept-Encoding") or ""):
            data, extra = gzip.compress(data), {**extra, "Content-Encoding": "gzip"}
        self.send_response(status)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data)))
        for k, v in extra.items():
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(data)


def serve(test, handler):
    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    test.addCleanup(srv.server_close)
    test.addCleanup(srv.shutdown)
    return srv.server_address[1]


class CastRelayTests(unittest.TestCase):
    """cast hands yt-dlp the link on stdin, and ffmpeg reads the media through its relay."""

    def setUp(self):
        Upstream.seen, Upstream.ranges, Upstream.encodings = [], [], []
        self.up = f"http://127.0.0.1:{serve(self, Upstream)}"
        srv = cast_mod.HTTPServer(("127.0.0.1", 0), cast_mod.Handler)
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        self.addCleanup(srv.server_close)
        self.addCleanup(srv.shutdown)
        self.port = srv.server_address[1]
        for p in (mock.patch.object(cast_mod, "PORT", self.port), mock.patch.object(cast_mod, "PLAYER", None),
                  mock.patch.object(cast_mod.MEDIA, "relays", {})):
            p.start()
            self.addCleanup(p.stop)
        self.addCleanup(cast_mod.MEDIA.set, "")
        self.rec = Recorder(self, yt_dlp=YTDLP, ffmpeg=FFMPEG)

    def get(self, url, headers=None):
        with urllib.request.urlopen(urllib.request.Request(url, headers=headers or {}), timeout=10) as r:
            return r.status, r.read()

    def test_a_link_reaches_ytdlp_on_stdin_and_ffmpeg_through_the_relay(self):
        media = f"{self.up}/media.mp4?token={SECRET}"
        os.environ["YTDLP_JSON"] = json.dumps({
            "title": "Video", "duration": 10, "vcodec": "avc1.64", "acodec": "mp4a.40",
            "url": media, "http_headers": {"X-Auth": "hdr-" + SECRET}})
        self.addCleanup(os.environ.pop, "YTDLP_JSON", None)
        player = cast_mod.Player()
        item = player.make_item(LINK, {})
        self.assertNotIn(SECRET, item["title"])
        with mock.patch.object(cast_mod, "hw_encoder", return_value=None), \
                mock.patch.object(player, "ensure_tv"), mock.patch.object(player, "cleanup_item_dirs"), \
                mock.patch.object(cast_mod, "RUNTIME", self.rec.dir):
            player.prepare(player.gen, item, from_start=True)
        kind, prep = "_call", None
        while kind == "_call":  # progress notes first
            kind, _, prep = player.actions.get_nowait()
        self.assertEqual(kind, "_prepared", prep)
        cast_mod.MEDIA.set("tok", stream=prep["stream"])
        # The TV asks for the stream: ffmpeg starts, and reads the media through the relay
        status, body = self.get(f"http://127.0.0.1:{self.port}/stream/tok/video.mkv?t=0")
        self.assertEqual((status, body), (200, Upstream.BODY))
        argvs = self.rec.argvs()
        self.assertEqual([a[0].rsplit("/", 1)[-1] for a in argvs], ["yt-dlp", "ffmpeg"])
        self.assertEqual(self.rec.calls()[0]["stdin"], LINK + "\n")
        assert_nowhere(self, argvs, SECRET, "example.com", "media.mp4", "hdr-")
        self.assertTrue(all(h == "hdr-" + SECRET for _, h in Upstream.seen), Upstream.seen)

    def test_a_failed_lookup_never_quotes_the_link(self):
        os.environ["YTDLP_FAIL"] = "1"
        self.addCleanup(os.environ.pop, "YTDLP_FAIL", None)
        with mock.patch.object(cast_mod, "hw_encoder", return_value=None), \
                self.assertRaises(RuntimeError) as e:
            cast_mod.resolve_link(LINK)
        self.assertNotIn(SECRET, str(e.exception))
        self.assertIn("the link", str(e.exception))
        assert_nowhere(self, self.rec.argvs(), SECRET, "example.com")

    def test_a_link_with_a_line_break_never_reaches_ytdlp(self):
        with self.assertRaises(RuntimeError) as e:
            cast_mod.resolve_link("https://a.example/v\nhttps://b.example/w")
        self.assertIn("line break", str(e.exception))
        self.assertEqual(self.rec.calls(), [])

    def test_a_malformed_link_still_gets_a_title(self):
        self.assertEqual(cast_mod.link_title("http://[oops/x"), "link")
        self.assertEqual(cast_mod.link_title(LINK), "example.com/watch")

    def test_a_malformed_playlist_entry_is_left_as_it_is(self):
        relay = cast_mod.Relay("https://a.example/i.m3u8", {})
        out = relay.rewrite("k", "#EXTM3U\nhttp://[bad/seg.ts\nseg2.ts\n", "https://a.example/i.m3u8")
        lines = out.splitlines()
        self.assertEqual(lines[1], "http://[bad/seg.ts")
        self.assertTrue(lines[2].startswith(f"http://127.0.0.1:{self.port}/relay/k/"), lines[2])

    def test_a_hostile_playlist_cant_fill_memory_with_addresses(self):
        relay = cast_mod.Relay("https://a.example/i.m3u8", {})
        huge = "https://a.example/" + "x" * (cast_mod.Relay.REF_MAX + 10)
        with self.assertRaises(ValueError):                   # refused, never left for ffmpeg
            relay.rewrite("k", f"#EXTM3U\n{huge}\nseg.ts\n", "https://a.example/i.m3u8")
        self.assertNotIn(huge, relay.ids)                     # and not kept
        with mock.patch.object(cast_mod.Relay, "REFS_BYTES", 10_000):
            for i in range(200):                              # ~100 bytes each: 20 KB named
                relay.ref("k", f"https://a.example/{i:04d}/" + "y" * 80)
            self.assertLessEqual(relay.ref_bytes, 10_000)
            self.assertEqual(sum(map(len, relay.refs.values())), relay.ref_bytes)
            self.assertIn("https://a.example/0199/" + "y" * 80, relay.ids)   # the newest stay

    def test_a_playlist_with_an_entry_too_long_to_relay_fails_whole(self):
        url = cast_mod.MEDIA.relay_url(f"{self.up}/live/long.m3u8?token={SECRET}", {"X-Auth": "hdr-" + SECRET})
        with self.assertRaises(urllib.error.HTTPError) as e:
            self.get(url)
        self.assertEqual(e.exception.code, 502)

    def test_a_playlist_naming_more_than_the_relay_keeps_fails_whole(self):
        relay = cast_mod.Relay("https://a.example/i.m3u8", {})
        kept = relay.ref("k", "https://a.example/old.ts")   # from a playlist ffmpeg already has
        with mock.patch.object(cast_mod.Relay, "REFS_KEPT", 3):
            with self.assertRaises(ValueError):
                relay.rewrite("k", "#EXTM3U\na.ts\nb.ts\nc.ts\nd.ts\n", "https://a.example/i.m3u8")
            # nothing was kept from it, nor pushed out for it
            self.assertEqual(list(relay.refs.values()), ["https://a.example/old.ts"])
            # one that fits is served whole: none of its own addresses pushed out by the others
            out = relay.rewrite("k", "#EXTM3U\na.ts\nb.ts\nold.ts\n", "https://a.example/i.m3u8")
            names = [line.rsplit("/", 1)[1].split(".")[0] for line in out.splitlines()[1:]]
            self.assertEqual([relay.address(n) for n in names],
                             ["https://a.example/a.ts", "https://a.example/b.ts", "https://a.example/old.ts"])
            self.assertEqual(out.splitlines()[3], kept)
        # an entry too long fails it before any other is kept
        relay = cast_mod.Relay("https://a.example/i.m3u8", {})
        huge = "https://a.example/" + "x" * (cast_mod.Relay.REF_MAX + 10)
        with self.assertRaises(ValueError):
            relay.rewrite("k", f"#EXTM3U\nfirst.ts\n{huge}\n", "https://a.example/i.m3u8")
        self.assertEqual(relay.refs, {})

    def test_a_playlist_found_only_after_a_redirect_is_still_sent_whole(self):
        url = cast_mod.MEDIA.relay_url(f"{self.up}/noext", {"X-Auth": "hdr-" + SECRET})
        status, body = self.get(url, {"Range": "bytes=5-"})
        self.assertEqual(status, 200)
        self.assertTrue(body.startswith(b"#EXTM3U"), body)

    def test_a_playlist_cut_short_fails(self):
        url = cast_mod.MEDIA.relay_url(f"{self.up}/live/short.m3u8", {"X-Auth": "hdr-" + SECRET})
        with self.assertRaises(urllib.error.HTTPError) as e:
            self.get(url)
        self.assertEqual(e.exception.code, 502)

    def test_the_relay_passes_ranges_through(self):
        url = cast_mod.MEDIA.relay_url(f"{self.up}/media.mp4?token={SECRET}", {"X-Auth": "hdr-" + SECRET})
        self.assertNotIn(SECRET, url)
        self.assertTrue(url.endswith(".mp4"), url)
        status, body = self.get(url, {"Range": "bytes=10-19"})
        self.assertEqual((status, body), (206, Upstream.BODY[10:20]))

    def test_hls_playlists_are_rewritten_to_go_through_the_relay(self):
        url = cast_mod.MEDIA.relay_url(f"{self.up}/live/index.m3u8?token={SECRET}", {"X-Auth": "hdr-" + SECRET})
        self.assertTrue(url.endswith(".m3u8"), url)  # ffmpeg reads HLS only from a .m3u8 address
        _, body = self.get(url)
        text = body.decode()
        self.assertNotIn(SECRET, text)
        self.assertNotIn(self.up, text)
        refs = [line for line in text.splitlines() if line and not line.startswith("#")]
        key = re.search(r'URI="([^"]+)"', text).group(1)
        got = [self.get(r)[1] for r in [key, *refs]]
        self.assertEqual(got, [b"/live/key.bin", b"/live/seg1.ts", b"/abs/seg2.ts", b"/up/seg3.ts"])
        self.assertTrue(all(r.startswith(f"http://127.0.0.1:{self.port}/relay/") for r in [key, *refs]))
        self.assertTrue(all(h == "hdr-" + SECRET for _, h in Upstream.seen), Upstream.seen)
        self.assertIn(("/abs/seg2.ts?sig=" + SECRET, "hdr-" + SECRET), Upstream.seen)

    def test_a_playlist_is_fetched_and_sent_whole_even_when_a_range_is_asked(self):
        url = cast_mod.MEDIA.relay_url(f"{self.up}/live/index.m3u8?token={SECRET}", {"X-Auth": "hdr-" + SECRET})
        status, body = self.get(url, {"Range": "bytes=5-"})
        self.assertEqual(status, 200)
        self.assertTrue(body.startswith(b"#EXTM3U"), body)
        self.assertEqual(Upstream.ranges, [(f"/live/index.m3u8?token={SECRET}", None)])

    def test_a_compressed_answer_is_never_asked_for(self):
        # The relay doesn't decode: a gzip playlist would be neither rewritten nor readable by ffmpeg
        headers = {"X-Auth": "hdr-" + SECRET, "accept-encoding": "gzip, deflate"}
        _, body = self.get(cast_mod.MEDIA.relay_url(f"{self.up}/live/index.m3u8?token={SECRET}", headers))
        self.assertTrue(body.startswith(b"#EXTM3U"), body[:20])
        self.assertNotIn(SECRET, body.decode())
        _, body = self.get(cast_mod.MEDIA.relay_url(f"{self.up}/media.mp4?token={SECRET}", headers))
        self.assertEqual(body, Upstream.BODY)
        self.assertTrue(all("gzip" not in (e or "") for e in Upstream.encodings), Upstream.encodings)

    def test_a_superseded_lookup_takes_no_relay_slots(self):
        # A link looked up for an item that a newer command replaced meanwhile must not push the
        # playing item's relays out of the table
        player = cast_mod.Player()
        item = player.make_item(LINK, {})
        link = {"title": "t", "duration": 1, "live": False, "inputs": [(f"{self.up}/media.mp4", {})],
                "v": {"codec_name": "h264"}, "a": {"codec_name": "aac"}}

        def lookup(_url):
            player.gen += 1   # a newer command came while yt-dlp ran
            return link

        with mock.patch.object(cast_mod, "resolve_link", side_effect=lookup), \
                mock.patch.object(player, "ensure_tv"), mock.patch.object(player, "cleanup_item_dirs"), \
                mock.patch.object(cast_mod, "RUNTIME", self.rec.dir):
            player.prepare(player.gen, item, from_start=True)
        self.assertEqual(cast_mod.MEDIA.relays, {})
        kinds = []
        while not player.actions.empty():
            kinds.append(player.actions.get_nowait()[0])
        self.assertNotIn("_prepared", kinds)
        self.assertNotIn("_failed", kinds)

    def test_redirects_are_followed_only_on_the_web(self):
        headers = {"X-Auth": "hdr-" + SECRET}
        _, body = self.get(cast_mod.MEDIA.relay_url(f"{self.up}/redirect", headers))
        self.assertEqual(body, Upstream.BODY)
        with mock.patch.object(urllib.request.FTPHandler, "ftp_open") as ftp, \
                self.assertRaises(urllib.error.HTTPError) as e:
            self.get(cast_mod.MEDIA.relay_url(f"{self.up}/redirect-ftp", headers))
        self.assertEqual(e.exception.code, 502)
        ftp.assert_not_called()

    def test_only_what_was_registered_is_served(self):
        url = cast_mod.MEDIA.relay_url(f"{self.up}/media.mp4?token={SECRET}", {"X-Auth": "hdr-" + SECRET})
        base = url.rsplit("/", 2)[0]
        for bad in (base + "/nokey/v.mp4", url.replace("/v.mp4", "/7.mp4"), url + "/x",
                    f"http://127.0.0.1:{self.port}/relay/"):
            with self.subTest(url=bad), self.assertRaises(urllib.error.HTTPError) as e:
                self.get(bad)
            self.assertEqual(e.exception.code, 404)
        self.assertEqual(Upstream.seen, [])


LIB_TOKEN = "lib-t0ken-9f2c"
LIB_HEADERS = {"Authorization": f'MediaBrowser Client="Beam", Token="{LIB_TOKEN}"', "X-Plex-Token": LIB_TOKEN,
               "Cookie": f"session={LIB_TOKEN}", "User-Agent": "beam-test"}
REAL_FFMPEG = shutil.which("ffmpeg")  # before any Recorder puts a stand-in first on PATH


class Recording(http.server.BaseHTTPRequestHandler):
    """A server that records each request (path and headers) and answers from `files`, a dict
    of path -> (content type, bytes), or a redirect for a path in `redirects`. With `needs`,
    a request without that Authorization is refused, like a library server's."""
    files, redirects, needs = {}, {}, None

    def log_message(self, *a):
        pass

    def do_GET(self):
        self.seen.append((self.path, dict(self.headers.items())))
        path = self.path.split("?")[0]
        if self.needs and self.headers.get("Authorization") != self.needs:
            return self.send_error(401)
        if path in self.redirects:
            self.send_response(302)
            self.send_header("Location", self.redirects[path])
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        if path not in self.files:
            return self.send_error(404)
        ctype, data = self.files[path]
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


def recording_server(test, files, redirects=None, needs=None):
    """A Recording server on 127.0.0.1: its address, and the list of what it was asked."""
    seen = []
    handler = type("Server", (Recording,), {"seen": seen, "files": files, "redirects": {} if redirects is None else redirects,
                                            "needs": needs})
    return f"http://127.0.0.1:{serve(test, handler)}", seen


class RelaySecretsTests(unittest.TestCase):
    """A library's token (or a link's cookies and Authorization) goes only to the server it
    came from: same scheme, host and port. A playlist that names another server, for its
    segments, keys or variants, or a redirect to one, never hands it on."""

    def setUp(self):
        srv = cast_mod.HTTPServer(("127.0.0.1", 0), cast_mod.Handler)
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        self.addCleanup(srv.server_close)
        self.addCleanup(srv.shutdown)
        self.port = srv.server_address[1]
        for p in (mock.patch.object(cast_mod, "PORT", self.port), mock.patch.object(cast_mod, "PLAYER", None),
                  mock.patch.object(cast_mod.MEDIA, "relays", {})):
            p.start()
            self.addCleanup(p.stop)
        # Another host: the same address on another port, so another server
        self.other, self.other_seen = recording_server(self, {
            "/cdn/seg.ts": ("video/mp2t", b"other-seg"), "/cdn/key.bin": ("application/octet-stream", b"other-key")})
        self.lib_files = {"/lib/seg.ts": ("video/mp2t", b"lib-seg")}
        self.lib, self.lib_seen = recording_server(self, self.lib_files, needs=LIB_HEADERS["Authorization"])

    def get(self, url):
        with urllib.request.urlopen(url, timeout=10) as r:
            return r.read()

    def play(self, url):
        """What ffmpeg would read: the playlist through the relay, then each address it names
        (a variant's playlist, in turn: a list of what it names)."""
        return self.read(cast_mod.MEDIA.relay_url(url, LIB_HEADERS))

    def read(self, relayed):
        data = self.get(relayed)
        if not data.startswith(b"#EXTM3U"):
            return data
        text = data.decode()
        refs = re.findall(r'URI="([^"]+)"', text) + [x for x in text.splitlines() if x and not x.startswith("#")]
        self.assertTrue(refs and all(r.startswith(f"http://127.0.0.1:{self.port}/relay/") for r in refs), text)
        return [self.read(r) for r in refs]

    def assert_no_secrets(self, seen):
        self.assertTrue(seen)
        for path, headers in seen:
            self.assertNotIn(LIB_TOKEN, path)
            self.assertNotIn(LIB_TOKEN, json.dumps(headers))
            self.assertFalse({"authorization", "x-plex-token", "cookie"} & {k.lower() for k in headers}, headers)
            self.assertEqual(headers.get("User-Agent"), "beam-test")  # what isn't a secret still goes

    def test_a_playlist_naming_another_server_never_hands_it_the_token(self):
        self.lib_files["/lib/index.m3u8"] = ("application/vnd.apple.mpegurl", (
            "#EXTM3U\n"
            f'#EXT-X-KEY:METHOD=AES-128,URI="{self.other}/cdn/key.bin?api_key={LIB_TOKEN}"\n'
            "#EXTINF:2,\nseg.ts\n"
            f"#EXTINF:2,\n{self.other}/cdn/seg.ts?ApiKey={LIB_TOKEN}&X-Plex-Token={LIB_TOKEN}&sig=1\n"
            f"#EXTINF:2,\n{self.lib}/lib/seg.ts?again=1\n").encode())
        got = self.play(f"{self.lib}/lib/index.m3u8")
        self.assertEqual(got, [b"other-key", b"lib-seg", b"other-seg", b"lib-seg"])
        self.assert_no_secrets(self.other_seen)
        self.assertIn("/cdn/seg.ts?sig=1", [p for p, _ in self.other_seen])  # the rest of the address is kept
        # The library itself got its token every time (it refuses any request without it)
        self.assertEqual(len(self.lib_seen), 3)
        self.assertTrue(all(h.get("X-Plex-Token") == LIB_TOKEN for _, h in self.lib_seen), self.lib_seen)

    def test_a_redirect_to_another_server_and_its_playlists_never_get_the_token(self):
        # The library sends the player on to a CDN's playlist: a variant there, and a segment
        # back on the library
        to_cdn = {}
        lib, lib_seen = recording_server(self, self.lib_files, redirects=to_cdn, needs=LIB_HEADERS["Authorization"])
        cdn, cdn_seen = recording_server(self, {
            "/cdn/master.m3u8": ("application/vnd.apple.mpegurl",
                                 f"#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\nlow.m3u8\n{lib}/lib/seg.ts\n".encode()),
            "/cdn/low.m3u8": ("application/vnd.apple.mpegurl", b"#EXTM3U\n#EXTINF:2,\nlow-seg.ts\n"),
            "/cdn/low-seg.ts": ("video/mp2t", b"low-seg")})
        to_cdn["/lib/stream.m3u8"] = f"{cdn}/cdn/master.m3u8"
        got = self.play(f"{lib}/lib/stream.m3u8")
        self.assertEqual(got, [[b"low-seg"], b"lib-seg"])
        self.assertEqual([p for p, _ in cdn_seen], ["/cdn/master.m3u8", "/cdn/low.m3u8", "/cdn/low-seg.ts"])
        self.assert_no_secrets(cdn_seen)
        # The library's own address, named by the CDN's playlist, still gets the token
        self.assertEqual([p for p, _ in lib_seen], ["/lib/stream.m3u8", "/lib/seg.ts"])
        self.assertTrue(all(h.get("Authorization") == LIB_HEADERS["Authorization"] for _, h in lib_seen), lib_seen)

    def test_a_redirect_to_another_server_never_gets_the_token_in_its_address(self):
        to_cdn = {}
        lib, _ = recording_server(self, self.lib_files, redirects=to_cdn, needs=LIB_HEADERS["Authorization"])
        to_cdn["/lib/r.ts"] = f"{self.other}/cdn/seg.ts?api_key={LIB_TOKEN}&sig=1"
        self.assertEqual(self.play(f"{lib}/lib/r.ts"), b"other-seg")
        self.assert_no_secrets(self.other_seen)
        self.assertEqual([p for p, _ in self.other_seen], ["/cdn/seg.ts?sig=1"])

    def test_another_port_or_scheme_is_another_server(self):
        same, other = library.same_origin, lambda a, b: not library.same_origin(a, b)
        self.assertTrue(same("http://h:8096/a", "http://H:8096/b?x"))
        self.assertTrue(same("http://h:8096/a", "https://h:8096/b"))  # going up to https
        self.assertTrue(other("http://h:8096/a", "http://h:8097/a"))
        self.assertTrue(other("https://h/a", "http://h/a"))            # never down to http
        self.assertTrue(other("http://h/a", "http://h.evil/a"))
        self.assertTrue(other("http://h/a", "http://x@h/a"))
        self.assertTrue(other("http://h/a", "http://[bad/a"))
        self.assertTrue(same("https://h/a", "https://h:443/b"))   # the default port, said or not
        self.assertTrue(same("http://h:80/a", "http://h/b"))
        self.assertTrue(other("http://h:80/a", "https://h/a"))
        self.assertTrue(other("http://h/a", "http://h:bad/a"))
        self.assertEqual(library.without_secret_params(f"http://o/s.ts?a=1&api_key={LIB_TOKEN}&X-Plex-Token=t&b=2"),
                         "http://o/s.ts?a=1&b=2")

    @unittest.skipUnless(REAL_FFMPEG, "needs ffmpeg")
    def test_real_ffmpeg_plays_an_encrypted_playlist_through_the_relay(self):
        """ffmpeg itself reads the rewritten playlist, its segments and its key, all through the
        relay; the key is on another server, which never sees the library's token."""
        tmp = pathlib.Path(tempfile.mkdtemp(prefix="beam-hls-"))
        self.addCleanup(shutil.rmtree, tmp, True)
        key_files = {}
        keyhost, key_seen = recording_server(self, key_files)
        (tmp / "enc.key").write_bytes(bytes(range(16)))
        key_files["/k/enc.key"] = ("application/octet-stream", bytes(range(16)))
        (tmp / "keyinfo").write_text(f"{keyhost}/k/enc.key\n{tmp / 'enc.key'}\n")
        subprocess.run([REAL_FFMPEG, "-v", "error", "-f", "lavfi", "-i", "testsrc=size=64x48:rate=10",
                        "-t", "3", "-c:v", "mpeg2video", "-f", "hls", "-hls_time", "1", "-hls_list_size", "0",
                        "-hls_playlist_type", "vod", "-hls_key_info_file", str(tmp / "keyinfo"),
                        "-hls_segment_filename", str(tmp / "seg%d.ts"), str(tmp / "index.m3u8")],
                       check=True, timeout=60, capture_output=True)
        for f in tmp.iterdir():
            if f.suffix in (".ts", ".m3u8"):
                self.lib_files[f"/lib/{f.name}"] = ("application/vnd.apple.mpegurl" if f.suffix == ".m3u8"
                                                    else "video/mp2t", f.read_bytes())
        url = cast_mod.MEDIA.relay_url(f"{self.lib}/lib/index.m3u8", LIB_HEADERS)
        out = subprocess.run([REAL_FFMPEG, "-v", "error", "-i", url, "-map", "0:v", "-f", "framemd5", "-"],
                             check=False, capture_output=True, text=True, timeout=60)
        self.assertEqual(out.returncode, 0, out.stderr)
        frames = [x for x in out.stdout.splitlines() if x and not x.startswith("#")]
        self.assertGreaterEqual(len(frames), 25, out.stdout)
        segs = sorted(p for p, _ in self.lib_seen if p.endswith(".ts"))
        self.assertGreaterEqual(len(segs), 3, self.lib_seen)
        self.assertTrue(all(h.get("X-Plex-Token") == LIB_TOKEN for _, h in self.lib_seen), self.lib_seen)
        self.assertEqual({p for p, _ in key_seen}, {"/k/enc.key"})
        self.assert_no_secrets(key_seen)


class CastClientTests(unittest.TestCase):
    def run_main(self, args, stdin=""):
        with mock.patch.object(sys, "argv", ["cast", *args]), \
                mock.patch.object(sys, "stdin", fake_stdin(stdin)), \
                mock.patch.object(cast_mod, "tv_target", return_value=("living", "192.0.2.20")), \
                mock.patch.object(cast_mod, "request", return_value={"ok": True}) as request, \
                mock.patch.object(sys.stdout, "isatty", return_value=False):
            cast_mod.main()
        return request.call_args.args

    def test_play_and_add_take_targets_on_stdin(self):
        with tempfile.TemporaryDirectory() as d:
            video = os.path.join(d, "--odd\u2028name .mkv")
            pathlib.Path(video).write_bytes(b"x")
            for cmd in ("play", "add"):
                with self.subTest(cmd=cmd):
                    got, args, opts = self.run_main([cmd, "--stdin"], f"{LINK}\n\n{video}\n")
                    self.assertEqual((got, args), (cmd, [LINK, video]))
            got, args, opts = self.run_main(["play", "--folder", "--transcode", "--stdin"], video + "\n")
            self.assertEqual((args, opts["transcode"]), ([video], True))

    def test_a_link_with_spaces_around_it_is_still_a_link(self):
        self.assertEqual(self.run_main(["play", "--stdin"], f"  {LINK}\t\n")[1], [LINK])

    def test_the_argument_form_still_works(self):
        self.assertEqual(self.run_main(["play", LINK])[:2], ("play", [LINK]))
        self.assertEqual(self.run_main(["add", "https://a.example/v", "--stdin"], LINK)[:2],
                         ("add", ["https://a.example/v", LINK]))

    def test_errors_name_the_line_not_what_is_on_it(self):
        for stdin, want in ((f"/nowhere/{SECRET}.mkv\n", "no such file: line 1 of stdin"),
                            ("", "nothing came on stdin"),
                            ("x" * (tvcommon.STDIN_MAX + 1), "more than 1024 KB")):
            with self.subTest(want=want), self.assertRaises(SystemExit) as e:
                self.run_main(["play", "--stdin"], stdin)
            self.assertIn(want, str(e.exception.code))
            self.assertNotIn(SECRET, str(e.exception.code))

    def test_a_library_error_names_the_line_not_what_is_on_it(self):
        def refuse(srcs, folder=False):
            raise cast_mod.library.LibraryError(f"not a library item: {srcs[0]!r} (see: beam library search)")
        with mock.patch.object(cast_mod.library, "describe", refuse), self.assertRaises(SystemExit) as e:
            self.run_main(["play", "--library", "--stdin"], f"{LINK}\n")
        self.assertIn("not a library item: line 1 of stdin", str(e.exception.code))
        self.assertNotIn(SECRET, str(e.exception.code))

    def test_the_queue_and_positions_are_private(self):
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "cast", "queue.json")
            cast_mod.save_json(path, {"items": [{"src": LINK}]})
            self.assertEqual(os.stat(path).st_mode & 0o777, 0o600)
            self.assertEqual(cast_mod.load_json(path)["items"][0]["src"], LINK)


class EndToEndTests(unittest.TestCase):
    """`beam cast --stdin` and `beam tv ... --stdin`, run for real, against a fake cast service
    and fake TV tools; while they run, no process's command line holds the link."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = pathlib.Path(tmp.name)
        (self.root / "config" / "beam").mkdir(parents=True)
        (self.root / "config" / "beam" / "config").write_text('BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20"\n')
        self.fake = self.root / "bin"
        self.fake.mkdir()
        self.env = {**os.environ, "BEAM_NO_CORE": "1", "BEAM_CORE_BIN": STUB_CORE,
                    "HOME": str(self.root), "XDG_CONFIG_HOME": str(self.root / "config"),
                    "XDG_STATE_HOME": str(self.root / "state"), "XDG_RUNTIME_DIR": str(self.root / "run"),
                    "CAST_HOST": "192.0.2.20", "PATH": f"{self.fake}{os.pathsep}{os.environ['PATH']}"}
        for var in ("BEAM_TV", "BEAM_SONOS"):
            self.env.pop(var, None)
        (self.root / "run").mkdir(mode=0o700)

    def cmdlines_holding(self, text):
        found = []
        for pid in os.listdir("/proc"):
            if pid.isdigit():
                try:
                    cmd = pathlib.Path(f"/proc/{pid}/cmdline").read_bytes()
                except OSError:
                    continue
                if text.encode() in cmd:
                    found.append(cmd.replace(b"\0", b" ").decode(errors="replace"))
        return found

    def test_beam_cast_stdin_reaches_the_service_and_no_command_line(self):
        if not os.path.isdir("/proc/self"):
            self.skipTest("no /proc here")
        (self.fake / "cast").symlink_to(BIN_DIR / "cast")
        sock_dir = self.root / "run" / "cast"
        sock_dir.mkdir(mode=0o700)
        srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        srv.bind(str(sock_dir / "control.sock"))
        srv.listen(8)
        self.addCleanup(srv.close)
        got = {}
        # This install's service: the client says hello first (#104), and only a service of its own
        # build is kept; any other would be stopped and replaced.
        me = {"ok": True, "script": cast_mod.SCRIPT, "build": cast_mod.build_id(), "state": "idle"}

        def service():
            while "request" not in got:
                conn, _ = srv.accept()
                with conn:
                    data = b""
                    while not data.endswith(b"\n"):
                        chunk = conn.recv(65536)
                        if not chunk:
                            break
                        data += chunk
                    if not data:
                        continue  # a connection made and dropped
                    req = json.loads(data)
                    if req.get("cmd") == "hello":
                        conn.sendall((json.dumps(me) + "\n").encode())
                        continue
                    got["request"] = req
                    got["holding"] = self.cmdlines_holding(SECRET)  # beam and cast are both still running
                    conn.sendall(b'{"ok": true}\n')

        t = threading.Thread(target=service, daemon=True)
        t.start()
        r = subprocess.run([str(BIN_DIR / "beam"), "cast", "--stdin"], input=LINK + "\n", capture_output=True,
                           text=True, env=self.env, timeout=60, check=False)
        t.join(10)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(got["request"]["cmd"], "play")
        self.assertEqual(got["request"]["args"], [LINK])
        self.assertEqual(got["holding"], [])

    def test_beam_passes_stdin_on_to_the_tv_tools_and_cast(self):
        log = self.root / "calls"
        for tool in ("cast", "lgtv"):
            (self.fake / tool).write_text(f'#!/bin/sh\nprintf "%s %s|%s\\n" "{tool}" "$*" "$(cat)" >>"{log}"\n')
            (self.fake / tool).chmod(0o755)
        for args, want in ((["tv", "youtube", "--stdin"], f"lgtv youtube --stdin|{LINK}"),
                           (["tv", "ytsearch", "--stdin"], f"lgtv ytsearch --stdin|{LINK}"),
                           (["cast", "--stdin"], f"cast play --stdin|{LINK}"),
                           (["cast", "add", "--stdin"], f"cast add --stdin|{LINK}")):
            with self.subTest(args=args):
                log.unlink(missing_ok=True)
                r = subprocess.run([str(BIN_DIR / "beam"), *args], input=LINK + "\n", capture_output=True,
                                   text=True, env=self.env, timeout=60, check=False)
                self.assertEqual(r.returncode, 0, r.stderr)
                self.assertEqual(log.read_text().splitlines(), [want])


def strip_comments(qml):
    return re.sub(r"//[^\n]*", "", qml)


class FrontEndTests(unittest.TestCase):
    """The plugin and the Mac app, read: no pasted link, path or search in a command line."""

    # What a link, path or search is called in the QML and the Swift
    VALUES = re.compile(r"\b(typed|query|q|video|path|urls)\b")

    def commands(self, text, starts):
        """The argument text of each call to one of `starts`, brackets balanced."""
        out = []
        for m in re.finditer("|".join(re.escape(s) for s in starts), text):
            depth, i = 0, m.end()
            while i < len(text):
                c = text[i]
                depth += c in "([{"
                depth -= c in ")]}"
                if depth < 0 or depth == 0 and c in ",\n":
                    break
                i += 1
            out.append(text[m.end():i])
        return out

    def calls(self, text, names):
        """The whole argument list of each call to one of `names` (each ending in "("), to its
        closing parenthesis."""
        out = []
        for m in re.finditer("|".join(re.escape(n) for n in names), text):
            depth, i = 1, m.end()
            while i < len(text) and depth:
                depth += text[i] in "([{"
                depth -= text[i] in ")]}"
                i += 1
            out.append(text[m.end():i - 1])
        return out

    def swift_leaks(self, text):
        """The Swift command calls whose arguments hold a link, path or search, or that run
        youtube, ytsearch, cast play or cast add without --stdin and an input."""
        bad = []
        for call in self.calls(text, ["Shell.run(", "Shell.fire(", ".start("]):
            args = call.split("input:")[0]
            if self.VALUES.search(re.sub(r'"[^"]*"', "", args)):
                bad.append(call)
            elif re.search(r'"(ytsearch|youtube)"|"cast", \[[^\]]*"(play|add)"', call) and \
                    ('"--stdin"' not in args or "input:" not in call):
                bad.append(call)
        return bad

    def test_the_swift_scanner_sees_the_arguments(self):
        self.assertEqual(self.swift_leaks('Shell.fire("cast", ["play", typed])'), ['"cast", ["play", typed]'])
        self.assertEqual(self.swift_leaks('s.start("beam", ["tv", "ytsearch", q])'), ['"beam", ["tv", "ytsearch", q]'])
        self.assertEqual(len(self.swift_leaks('Shell.run("cast", ["add", "/x.mkv"], timeout: 9)')), 1)
        self.assertEqual(self.swift_leaks('Shell.fire("cast", ["play", "--stdin"], input: typed + "\\n")'), [])
        self.assertEqual(self.swift_leaks('Shell.run("beam", ["tv", "youtube", "--stdin"], timeout: 120, '
                                          'input: id + "\\n")'), [])

    def test_the_plugin(self):
        for qml in PLUGIN.glob("*.qml"):
            text = strip_comments(qml.read_text(encoding="utf-8"))
            for cmd in self.commands(text, ["execDetached(", "command: ", ".command = ", "restartProc(ytSearch, ",
                                            "restartProc(ytPlay, ", "castCmd(", "win.cast(", "run(["]):
                with self.subTest(file=qml.name, cmd=cmd):
                    self.assertIsNone(self.VALUES.search(re.sub(r'"[^"]*"', "", cmd)), cmd)
            for word in ("ytsearch", "youtube"):
                for m in re.finditer(rf'"tv", "{word}"', text):
                    self.assertTrue(text[m.end():].startswith(', "--stdin"]'), (qml.name, word))
            self.assertNotRegex(text, r'\["cast", (add \? )?"(play|add)"', qml.name)
            self.assertNotRegex(text, r'(castCmd|cast)\(\[[^\]]*"(play|add)"', qml.name)
        service = (PLUGIN / "Service.qml").read_text(encoding="utf-8")
        self.assertIn('command: ["cast"].concat(args, ["--stdin"])', service)
        # A library search too goes on stdin
        self.assertIn('"library", "search", "--json", "--library", source, "--stdin"]',
                      (PLUGIN / "CastWindow.qml").read_text(encoding="utf-8"))
        for name in ("Service", "RemoteWindow"):
            self.assertIn("stdinEnabled = false", (PLUGIN / f"{name}.qml").read_text(encoding="utf-8"))

    def test_the_mac_app(self):
        for swift in MAC.glob("*.swift"):
            with self.subTest(file=swift.name):
                self.assertEqual(self.swift_leaks(swift.read_text(encoding="utf-8")), [])
        caster = (MAC / "Caster.swift").read_text(encoding="utf-8")
        self.assertIn('command(args + ["--stdin"], input:', caster)
        self.assertIn('["library", "search", "--json", "--library", name, "--stdin"]', caster)
        # A name with a line break would become two targets: refused before cast runs
        body = caster[caster.index("func cast(_ args"):caster.index("func play(")]
        self.assertLess(body.index('$0 == "\\n" || $0 == "\\r"'), body.index("command("))
        # ... and the window says so even with nothing playing yet
        view = (MAC / "CastView.swift").read_text(encoding="utf-8")
        empty = view[view.index("if caster.title.isEmpty {"):]
        empty = empty[:empty.index("} else {")]
        self.assertIn("Text(caster.error)", empty)

    def test_the_plugin_refuses_line_breaks_and_cleans_up_failed_starts(self):
        service = (PLUGIN / "Service.qml").read_text(encoding="utf-8")
        body = service[service.index("function castInput"):service.index("function cast(path)")]
        self.assertLess(body.index("/[\\r\\n]/.test(t)"), body.index("createObject"))
        job = service[service.index("id: stdinJob"):]
        job = job[:job.index("\n  }")]
        self.assertRegex(job, r"onExited: (function\(code\) \{ .*; )?destroy\(\)")
        self.assertIn("onRunningChanged: if (!running && !began) destroy()", job)  # cast missing: no exited


if __name__ == "__main__":
    unittest.main()
