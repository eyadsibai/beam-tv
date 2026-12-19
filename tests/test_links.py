"""One set of rules for a pasted link, checked in every copy of it.

beam-core (core/internal/shared/youtube), the bar plugin (Service.qml), beam web's page
(web.html) and the Mac app (Shell.swift) each decide what a pasted link is: a YouTube video, a
YouTube link with no video in it (and why), or any other link. tests/link_cases.json says what
each should make of the same links; this runs the JavaScript copies and the Go one on it. The Mac app's copy runs it in
macos/test-shell.sh (macOS only)."""
import json
import os
import pathlib
import shutil
import subprocess
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

CASES = json.loads((ROOT / "tests" / "link_cases.json").read_text(encoding="utf-8"))
# The remote app's Service (apps/linux): the remote and the caster ask it
SERVICE = ROOT / "apps" / "linux" / "Service.qml"
WEB = ROOT / "core" / "internal" / "web" / "web.html"
BEGIN, END = "// ---- pasted links: core/internal/shared/youtube", "// ---- pasted links: end ----"


def block(path):
    """The shared JavaScript in a file, without its indentation."""
    text = path.read_text(encoding="utf-8")
    start = text.rindex("\n", 0, text.index(BEGIN)) + 1
    lines = text[start:text.index(END) + len(END)].split("\n")
    pad = len(lines[0]) - len(lines[0].lstrip())
    return "\n".join(line[pad:] for line in lines)


def want(case):
    """What every copy must say about a link: its kind, and the id or the reason."""
    return {"kind": case["kind"], "id": case["id"], "reason": case["reason"]}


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
        r = subprocess.run(["go", "test", "-run", "^TestLinkCases$", "./internal/shared/youtube/"], cwd=ROOT / "core",
                           capture_output=True, text=True, timeout=600, env=env, check=False)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)


if __name__ == "__main__":
    unittest.main()
