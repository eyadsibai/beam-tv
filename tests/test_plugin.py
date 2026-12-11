"""Checks on the Omarchy bar plugin that don't need Quickshell: its translation
catalogs, and the rules `omarchy plugin validate` enforces on the folder."""

import json
import pathlib
import re
import shutil
import subprocess
import sys
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
PLUGIN = ROOT / ".config" / "omarchy" / "plugins" / "eyad.beam"
I18N = PLUGIN / "i18n"
# Keys are "<file>.<name>": panel, service, remote, cast. One ending in a dot is the start of
# a key made at run time ("service.app." + the name beam gives; tests/test_apps.py checks those).
KEY = re.compile(r'"((?:panel|service|remote|cast)\.[A-Za-z0-9_.]*[A-Za-z0-9_])"')
PLACEHOLDER = re.compile(r"%\d")
# Plural forms each language needs (CLDR); English needs one and other.
PLURALS = {"en": {"one", "other"}, "ar": {"zero", "one", "two", "few", "many", "other"}}


def catalog(lang):
    return json.loads((I18N / f"{lang}.json").read_text(encoding="utf-8"))


def placeholders(text):
    return set(PLACEHOLDER.findall(text))


def english_placeholders(value):
    return placeholders(value["other"] if isinstance(value, dict) else value)


class TranslationTest(unittest.TestCase):
    def test_every_key_the_qml_uses_is_in_english(self):
        en = catalog("en")
        for qml in PLUGIN.glob("*.qml"):
            for key in KEY.findall(qml.read_text(encoding="utf-8")):
                with self.subTest(file=qml.name, key=key):
                    self.assertIn(key, en)

    def test_translations_match_english(self):
        en = catalog("en")
        for path in I18N.glob("*.json"):
            lang = path.stem
            if lang == "en":
                continue
            other = catalog(lang)
            with self.subTest(lang=lang):
                self.assertEqual(set(other) - set(en), set(), "keys English doesn't have")
            for key, value in other.items():
                if key not in en:
                    continue
                with self.subTest(lang=lang, key=key):
                    want = english_placeholders(en[key])
                    self.assertEqual(isinstance(value, dict), isinstance(en[key], dict))
                    if isinstance(value, dict):
                        if lang in PLURALS:
                            self.assertEqual(set(value), PLURALS[lang])
                        # A form for one or two may spell the number out; "other" can't
                        self.assertEqual(placeholders(value["other"]), want)
                        for form in value.values():
                            self.assertLessEqual(placeholders(form), want)
                    else:
                        # The same %1, %2 ... as English, so .arg() fills them all
                        self.assertEqual(placeholders(value), want)

    def test_the_remote_wakes_the_tv_only_from_the_switch_or_once_on_opening(self):
        # Waking on every "off" report turned the TV back on when it was switched off
        # with the remote open, and kept waking an unplugged TV.
        qml = (PLUGIN / "RemoteWindow.qml").read_text(encoding="utf-8")
        callers = [line.strip() for line in qml.splitlines()
                   if "wakeTv()" in line and "function wakeTv" not in line]
        self.assertEqual(len(callers), 2, callers)
        self.assertTrue(any("function togglePower" in c for c in callers), callers)
        self.assertTrue(any("needed && !waking" in c for c in callers), callers)

    def test_toggle_headless_decides_before_changing_state(self):
        qml = (PLUGIN / "Service.qml").read_text(encoding="utf-8")
        body = qml[qml.index("function toggleHeadless()"):]
        body = body[:body.index("\n  }")]
        after = body[body.index("_screenActive ="):]
        self.assertNotIn("screenActive ?", after.replace("_screenActive", ""))

    def test_the_tvs_title_carries_no_markup(self):
        # Any app on the TV sets it, and it reaches the bar's tooltip, which reads rich text
        qml = (PLUGIN / "Service.qml").read_text(encoding="utf-8")
        line = next(ln for ln in qml.splitlines() if "property string nowTitle" in ln)
        self.assertIn('.replace(/</g, "‹").replace(/>/g, "›")', line)
    def test_optimistic_state_waits_for_the_action_to_start(self):
        # run() turns an action away while another runs; state set before it would
        # show, say, an active screen for the settle time with no command run
        qml = (PLUGIN / "Service.qml").read_text(encoding="utf-8")
        run = qml[qml.index("function run(args"):]
        run = run[:run.index("\n  }")]
        self.assertIn("return false", run)
        self.assertIn("return true", run)
        for name in ("setTvPower", "setScreen", "setScreenLayout", "toggleHeadless", "cancelSleep"):
            with self.subTest(name):
                body = qml[qml.index(f"function {name}("):]
                body = body[:body.index("\n  }")]
                call = re.search(r"if \(!?run\(", body)
                self.assertIsNotNone(call, "run() must be checked")
                for state in ("_screenActive =", "_tvPower =", "sleepEnd =", "Settle.restart()"):
                    if state in body:
                        self.assertGreater(body.index(state), call.start(), state)

    def test_english_plurals_have_one_and_other(self):
        for key, value in catalog("en").items():
            if isinstance(value, dict):
                with self.subTest(key=key):
                    self.assertEqual(set(value), PLURALS["en"])


sys.path.insert(0, str(ROOT / ".local" / "share" / "beam"))
import tvcommon  # noqa: E402

LINKS = ["https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=1", "  https://youtu.be/dQw4w9WgXcQ  ",
         "HTTPS://M.YOUTUBE.COM/shorts/dQw4w9WgXcQ", "https://music.youtube.com/watch?v=dQw4w9WgXcQ&list=RDx",
         "https://www.youtube.com/live/dQw4w9WgXcQ", "https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ",
         "https://www.youtube.com/playlist?list=PLabc", "https://www.youtube.com/@someone",
         "https://youtube.com/channel/UCx", "https://vimeo.com/123", "http://example.com/a.mp4",
         "https://example.com/?u=youtube.com/watch?v=dQw4w9WgXcQ", "cats", "see https://youtu.be/dQw4w9WgXcQ", ""]


def python_kind(text):
    """What tvcommon (beam tv youtube, beam web) makes of a link: the kinds linkKind returns."""
    t = text.strip()
    if not tvcommon.LINK_RE.fullmatch(t):
        return ""
    if not tvcommon.YT_LINK_RE.match(t):
        return "web"
    try:
        tvcommon.parse_youtube_id(t)
        return "youtube"
    except ValueError:
        return "youtubeNoVideo"


class LinkTest(unittest.TestCase):
    """A link pasted into the remote: either of its boxes plays it, never searches for it."""

    qml = (PLUGIN / "RemoteWindow.qml").read_text(encoding="utf-8")

    def body(self, name, qml=None):
        qml = qml or self.qml
        start = qml.index(f"function {name}(")
        return qml[start:qml.index("\n  }", start) + 4]

    @unittest.skipUnless(shutil.which("node"), "needs node")
    def test_link_kind_agrees_with_the_tools(self):
        script = self.body("linkKind") + f"\nconsole.log(JSON.stringify({json.dumps(LINKS)}.map(linkKind)))"
        out = subprocess.run(["node", "-e", script], capture_output=True, text=True, timeout=30, check=True).stdout
        self.assertEqual(dict(zip(LINKS, json.loads(out), strict=True)), {t: python_kind(t) for t in LINKS})

    def test_the_cast_search_plays_a_link(self):
        # It only matched video names, so a pasted link found nothing and Enter did nothing
        box = self.qml[self.qml.index("id: videoSearch"):]
        accepted = box[box.index("onAccepted"):box.index("\n          }")]
        self.assertIn("win.playCastLink(false)", accepted)
        self.assertIn('if (castLink !== "") return []', self.qml)

    def test_a_link_is_never_searched_for_or_typed(self):
        self.assertIn('if (linkKind(q) !== "") { playLinkText(', self.body("searchYouTube"))
        self.assertIn("now = \"\"", self.body("syncText"))
        type_box = self.qml[self.qml.index("id: typeBox"):]
        accepted = type_box[type_box.index("onAccepted"):]
        self.assertLess(accepted.index("win.typedIsLink"), accepted.index("win.searchYouTube"))

    def test_a_youtube_video_opens_the_app_and_a_link_with_none_says_so(self):
        play = self.body("playLinkText")
        self.assertIn('kind === "youtubeNoVideo"', play)
        self.assertIn('strings.t("remote.link.youtubeNoVideo")', play)
        self.assertIn('startYouTube(link', play)
        self.assertIn('svc.castInput([add ? "add" : "play"], [link])', play)

    def test_a_failure_stays_long_enough_to_read(self):
        timer = next(ln for ln in self.qml.splitlines() if "id: ytStatusClear" in ln)
        self.assertIn("win.ytFailed ? 60000", timer)

    def test_the_caster_opens_a_youtube_video_in_the_app(self):
        qml = (PLUGIN / "CastWindow.qml").read_text(encoding="utf-8")
        play = self.body("playLink", qml)
        self.assertIn("svc.playYouTubeLink(query)", play)
        self.assertIn("if (!queryHasVideo) return", play)
        service = (PLUGIN / "Service.qml").read_text(encoding="utf-8")
        self.assertIn('command: ["beam", "tv", "youtube", "--stdin"]', service)


class ManifestTest(unittest.TestCase):
    """What omarchy-plugin-validate checks, for CI where Omarchy isn't installed."""

    def setUp(self):
        self.manifest = json.loads((PLUGIN / "manifest.json").read_text())

    def test_required_fields(self):
        m = self.manifest
        self.assertEqual(m["schemaVersion"], 1)
        self.assertEqual(m["id"], PLUGIN.name)
        for field in ("name", "version", "kinds", "entryPoints"):
            self.assertIn(field, m)

    def test_entry_points_exist_and_stay_inside(self):
        for kind, entry in self.manifest["entryPoints"].items():
            with self.subTest(kind=kind):
                self.assertFalse(entry.startswith("/") or ".." in entry.split("/"))
                self.assertTrue((PLUGIN / entry).is_file())

    def test_no_symlinks(self):
        self.assertEqual([p for p in PLUGIN.rglob("*") if p.is_symlink()], [])


if __name__ == "__main__":
    unittest.main()
