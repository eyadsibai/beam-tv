"""Links, paths and search text reach Beam's tools on stdin, never on a command line.

Any program on the computer can read another's command line (ps, /proc/PID/cmdline), and a
pasted link may carry an access token. So the plugin, the Mac app and the web remote hand
them over with --stdin, and the tools pass them on to yt-dlp the same way (--config-locations -
for a search). The stand-in for yt-dlp here records its arguments, and no secret may be in any of
them. The caster's relay, which ffmpeg reads a link through, is beam-core's
(core/internal/caster)."""

import atexit
import contextlib
import io
import json
import os
import pathlib
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
import unittest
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

import tvcommon  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
# The bash beam runs beam-core tv for an LG, Samsung or Android TV: here, a stand-in that runs
# the lgtv, samsungtv or androidtv stub on PATH
STUB_CORE = str(pathlib.Path(__file__).resolve().parent / "stubs" / "beam-core")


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

    def test_errors_never_quote_a_link(self):
        self.assertEqual(tvcommon.redact_links(f"Unsupported URL: {LINK} (oops)"), "Unsupported URL: the link (oops)")
        with self.assertRaises(ValueError) as e:
            tvcommon.parse_youtube_id(LINK.replace("dQw4w9WgXcQ", "short"))
        self.assertNotIn(SECRET, str(e.exception))


class YouTubeSearchTests(unittest.TestCase):
    def setUp(self):
        self.rec = Recorder(self, yt_dlp=YTDLP)

    def search(self, stdin, rc=0):
        """The bash beam's `beam youtube search` (tvcommon.py ytsearch --stdin): what it found,
        or, with rc, what it said. (The Go beam's is core/internal/shared/youtube.)"""
        out, err = io.StringIO(), io.StringIO()
        with mock.patch.object(sys, "stdin", fake_stdin(stdin)), contextlib.redirect_stdout(out), \
                contextlib.redirect_stderr(err):
            self.assertEqual(tvcommon._main(["ytsearch", "--stdin"]), rc, err.getvalue())
        return err.getvalue() if rc else [json.loads(line) for line in out.getvalue().splitlines()]

    def test_the_search_goes_to_ytdlp_on_stdin(self):
        found = self.search(f"cats {SECRET}\n")
        self.assertEqual(found[0], {"id": "dQw4w9WgXcQ", "title": "found", "channel": "", "duration": None,
                                    "live": False, "views": None})
        (call,) = self.rec.calls()
        self.assertEqual(shlex.split(call["stdin"], comments=True), [f"ytsearch15:cats {SECRET}"])
        self.assertEqual(call["argv"][-2:], ["--config-locations", "-"])
        assert_nowhere(self, self.rec.argvs(), SECRET, "cats")

    def test_a_newline_cant_start_another_ytdlp_entry(self):
        with contextlib.redirect_stdout(io.StringIO()):
            tvcommon.print_youtube_search("cats\nhttps://evil.example/x")
        self.assertEqual(self.rec.calls()[0]["stdin"].count("\n"), 1)
        self.assertEqual(shlex.split(self.rec.calls()[0]["stdin"], comments=True),
                         ["ytsearch15:cats https://evil.example/x"])

    def test_a_hashtag_or_quote_in_a_search_is_kept_whole(self):
        # yt-dlp reads its options file with shlex (comments on); in a batch file, " #shorts"
        # would have been cut off as a comment
        for query in ("cats #shorts", "it's \"quoted\" -- --flag ;x ]y"):
            with self.subTest(query=query):
                self.rec.log.unlink(missing_ok=True)
                self.search(query + "\n")
                (call,) = self.rec.calls()
                self.assertEqual(shlex.split(call["stdin"], comments=True), [f"ytsearch15:{query}"])

    def test_a_failed_search_says_why_without_the_link(self):
        with mock.patch.dict(os.environ, {"YTDLP_FAIL": "1"}):
            said = self.search("cats " + LINK + "\n", rc=1)
        self.assertNotIn(SECRET, said)
        # the search (its words and the link in it) is named as a whole, before links are rewritten
        self.assertNotIn("cats", said)
        self.assertIn("the search", said)

    def test_a_link_isnt_searched_for(self):
        # yt-dlp would look for the words of the link and find junk: the remotes play it instead
        for link in (LINK, f" HTTPS://youtu.be/dQw4w9WgXcQ?si={SECRET} "):
            with self.subTest(link=link):
                said = self.search(link + "\n", rc=1)
                self.assertIn("that's a link, not a search", said)
                self.assertNotIn(SECRET, said)
        self.assertEqual(self.rec.calls(), [])

    def test_a_failed_search_never_quotes_the_search(self):
        with mock.patch.dict(os.environ, {"YTDLP_FAIL": "query"}):
            said = self.search(f"cats {SECRET}\n", rc=1)
        self.assertNotIn(SECRET, said)
        self.assertIn("the search", said)

    def test_too_much_on_stdin_is_refused(self):
        self.assertIn("16 KB", self.search("x" * (tvcommon.STDIN_LINE_MAX + 10), rc=2))
        self.assertEqual(self.rec.calls(), [])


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
