"""Checks on the Omarchy bar plugin that don't need Quickshell: its translation
catalogs, and the rules `omarchy plugin validate` enforces on the folder."""

import json
import pathlib
import re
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

    def test_search_on_the_tv_sends_the_search_on_stdin_for_an_lg_tv_only(self):
        # Shift+Enter or the button: beam youtube search --on-tv, the search on its stdin
        # (never its arguments, which any program here can read), and only for an LG TV
        qml = (PLUGIN / "RemoteWindow.qml").read_text(encoding="utf-8")
        self.assertIn('readonly property bool searchesOnTv: svc.tv.backend === "lg"', qml)
        self.assertIn("readonly property bool canSearchOnTv: searchesOnTv && ", qml)
        body = qml[qml.index("function searchOnTv()"):]
        body = body[:body.index("\n  }")]
        self.assertIn("if (!canSearchOnTv) return", body)
        self.assertIn('restartProc(ytTv, ["beam", "youtube", "search", "--on-tv", "--stdin"], q)', body)
        self.assertIn("leaveTextBox()", body)   # the arrows go to the TV, to pick a result
        self.assertIn("Qt.ShiftModifier) && win.canSearchOnTv", qml)
        self.assertEqual(qml.count("win.searchOnTv()"), 2)   # Shift+Enter and the button

    def test_search_on_the_tv_shows_how_it_went(self):
        # lgtv's last line tells shown, left and unsure apart; the remote, the Mac app and
        # beam web match these words in it, so they must stay in lgtv's lines
        lgtv = (ROOT / ".local" / "bin" / "lgtv").read_text(encoding="utf-8")
        lines = dict(re.findall(r'(?m)^(YT_SHOWN|YT_LEFT|YT_UNSURE) = "([^"]*)"', lgtv))
        self.assertIn("wasn't sent again", lines["YT_LEFT"])
        self.assertIn("didn't say what's on screen", lines["YT_UNSURE"])
        for word in ("wasn't sent again", "didn't say what's on screen"):
            self.assertNotIn(word, lines["YT_SHOWN"])
        qml = (PLUGIN / "RemoteWindow.qml").read_text(encoding="utf-8")
        mac = (ROOT / "macos" / "Sources" / "Beam" / "RemoteSession.swift").read_text(encoding="utf-8")
        web = (ROOT / ".local" / "share" / "beam" / "web.py").read_text(encoding="utf-8")
        self.assertIn("/wasn't sent again/.test(ytTv.outcome)", qml)
        self.assertIn("/didn't say what's on screen/.test(ytTv.outcome)", qml)
        for src in (mac, web):
            self.assertIn("wasn't sent again", src)
            self.assertIn("didn't say what's on screen", src)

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
