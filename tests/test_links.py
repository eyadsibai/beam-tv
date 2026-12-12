"""One set of rules for a pasted link, checked in every copy of it.

tvcommon (the Python tools and beam web's server), the Go LG driver, the bar plugin
(Service.qml), beam web's page (web.html) and the Mac app (Shell.swift) each decide what a
pasted link is: a YouTube video, a YouTube link with no video in it (and why), or any other
link. tests/link_cases.json says what each should make of the same links; this runs the
Python, the JavaScript copies and the Go one on it. The Mac app's copy runs it in
macos/test-shell.sh (macOS only)."""
import atexit
import importlib.util
import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import unittest
from importlib.machinery import SourceFileLoader
from unittest import mock

ROOT = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / ".local" / "share" / "beam"))
import tvcommon  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

CASES = json.loads((ROOT / "tests" / "link_cases.json").read_text(encoding="utf-8"))
# The remote app's Service (apps/linux): the remote and the caster ask it
SERVICE = ROOT / "apps" / "linux" / "Service.qml"
WEB = ROOT / ".local" / "share" / "beam" / "web.html"
BEGIN, END = "// ---- pasted links: tvcommon", "// ---- pasted links: end ----"


def block(path):
    """The shared JavaScript in a file, without its indentation."""
    text = path.read_text(encoding="utf-8")
    start = text.rindex("\n", 0, text.index(BEGIN)) + 1
    lines = text[start:text.index(END) + len(END)].split("\n")
    pad = len(lines[0]) - len(lines[0].lstrip())
    return "\n".join(line[pad:] for line in lines)


def load_cast():
    """.local/bin/cast as a module, its XDG folders in a scratch one (never the real home's)."""
    tmp = tempfile.mkdtemp(prefix="beam-links-")
    atexit.register(shutil.rmtree, tmp, ignore_errors=True)
    run = os.path.join(tmp, "run")
    os.makedirs(run, mode=0o700)
    env = {"HOME": tmp, "XDG_CONFIG_HOME": os.path.join(tmp, "config"), "XDG_STATE_HOME": os.path.join(tmp, "state"),
           "XDG_CACHE_HOME": os.path.join(tmp, "cache"), "XDG_RUNTIME_DIR": run, "BEAM_TV": "", "LGTV_HOST": ""}
    with mock.patch.dict(os.environ, env):
        path = str(ROOT / ".local" / "bin" / "cast")
        spec = importlib.util.spec_from_loader("cast_links", SourceFileLoader("cast_links", path))
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
    return mod


def want(case):
    """What every copy must say about a link: its kind, and the id or the reason."""
    return {"kind": case["kind"], "id": case["id"], "reason": case["reason"]}


class PythonRules(unittest.TestCase):
    def test_cases(self):
        for case in CASES:
            link = case["link"]
            with self.subTest(link=link):
                kind = tvcommon.link_kind(link)
                self.assertEqual(kind, case["kind"])
                if kind == "youtube":
                    self.assertEqual(tvcommon.parse_youtube_id(link.strip()), case["id"])
                    self.assertEqual(tvcommon.youtube_start(link), case["start"])
                if kind == "youtubeNoVideo":
                    self.assertEqual(tvcommon.youtube_no_video_reason(link.strip()), case["reason"])
                    with self.assertRaises(ValueError) as e:
                        tvcommon.parse_youtube_id(link.strip())
                    self.assertEqual(str(e.exception), tvcommon.YT_NO_VIDEO[case["reason"]])

    def test_the_no_video_message_never_quotes_the_link(self):
        for reason, message in tvcommon.YT_NO_VIDEO.items():
            with self.subTest(reason):
                self.assertNotIn("http", message)

    def test_a_start_past_a_day_or_too_big_for_a_number_is_none(self):
        for t in ("86401", "25h", "99999999999999999999h", "9223372036854775807"):
            with self.subTest(t=t):
                self.assertEqual(tvcommon.youtube_start(f"https://youtu.be/dQw4w9WgXcQ?t={t}"), 0)
        self.assertEqual(tvcommon.youtube_start("https://youtu.be/dQw4w9WgXcQ?t=24h"), 86400)

    def test_a_bare_id_still_plays(self):
        self.assertEqual(tvcommon.parse_youtube_id("dQw4w9WgXcQ"), "dQw4w9WgXcQ")
        with self.assertRaises(ValueError):
            tvcommon.parse_youtube_id("dQw4w9WgXcé")


class CastsCopy(unittest.TestCase):
    """cast's Chromecast app mode: the YouTube app gets a video a link names, as the remotes do."""

    def test_cases(self):
        cast = load_cast()
        for case in CASES:
            link = case["link"]
            if not tvcommon.LINK_RE.fullmatch(link.strip()):
                continue   # cast only ever gets links here
            with self.subTest(link=link):
                self.assertEqual(cast.youtube_video(link), case["id"] or None)
                self.assertEqual(cast.link_start(link), case["start"])


@unittest.skipUnless(shutil.which("node"), "needs node")
class JavaScriptRules(unittest.TestCase):
    def run_js(self, path):
        script = block(path) + "\n" + (
            "const cases = JSON.parse(require('fs').readFileSync(0, 'utf8'));\n"
            "console.log(JSON.stringify(cases.map((c) => { const k = linkKind(c.link), t = c.link.trim();"
            " return { kind: k, id: k === 'youtube' ? youTubeVideoId(t) : '',"
            " reason: k === 'youtubeNoVideo' ? youTubeNoVideoReason(t) : '' }; })));")
        out = subprocess.run(["node", "-e", script], input=json.dumps(CASES), capture_output=True, text=True,
                             timeout=30, check=True).stdout
        return json.loads(out)

    def test_the_bar_plugin(self):
        for case, got in zip(CASES, self.run_js(SERVICE), strict=True):
            with self.subTest(link=case["link"]):
                self.assertEqual(got, want(case))

    def test_beam_web(self):
        for case, got in zip(CASES, self.run_js(WEB), strict=True):
            with self.subTest(link=case["link"]):
                self.assertEqual(got, want(case))


class OneCopyOfTheJavaScript(unittest.TestCase):
    def test_the_linux_app_and_beam_web_share_it(self):
        self.assertEqual(block(SERVICE), block(WEB))

    def test_the_windows_ask_the_service(self):
        app = SERVICE.parent
        for name in ("RemoteWindow.qml", "CastWindow.qml"):
            with self.subTest(name):
                qml = (app / name).read_text(encoding="utf-8")
                self.assertIn("svc.linkKind(", qml)
                self.assertNotIn("youtu\\.be", qml)   # no rules of its own


@unittest.skipUnless(shutil.which("go"), "needs go")
class GoRules(unittest.TestCase):
    def test_cases(self):
        # TestLinkCases reads tests/link_cases.json too
        env = {**os.environ, "GOFLAGS": "-count=1"}
        r = subprocess.run(["go", "test", "-run", "^TestLinkCases$", "./internal/drivers/lg/"], cwd=ROOT / "core",
                           capture_output=True, text=True, timeout=600, env=env, check=False)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)


if __name__ == "__main__":
    unittest.main()
