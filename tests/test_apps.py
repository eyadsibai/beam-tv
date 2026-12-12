"""App favourites (BEAM_APPS): parsing, matching a name on each kind of TV, which ones the TV
can open, the cache of its installed apps, `beam apps --json`, and the names of the app on
screen. The TV tools are stubs that only print what a TV would say."""
import importlib.util
import json
import os
import pathlib
import subprocess
import sys
import tempfile
import time
import unittest
from importlib.machinery import SourceFileLoader
from unittest import mock

sys.dont_write_bytecode = True
_SANDBOX = tempfile.mkdtemp(prefix="beam-apps-tests-")
os.environ["XDG_CONFIG_HOME"] = os.path.join(_SANDBOX, "config")
os.environ["XDG_STATE_HOME"] = os.path.join(_SANDBOX, "state")

ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN = ROOT / ".local" / "bin"
SHARE = ROOT / ".local" / "share" / "beam"
sys.path.insert(0, str(SHARE))

import tvapps  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
# The bash beam runs beam-core tv for an LG TV: here, a stand-in that runs the lgtv stub on PATH
STUB_CORE = str(pathlib.Path(__file__).resolve().parent / "stubs" / "beam-core")


def load_script(name):
    spec = importlib.util.spec_from_loader(name, SourceFileLoader(name, str(BIN / name)))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


samsungtv = load_script("samsungtv")
androidtv = load_script("androidtv")

LG_APPS = [("netflix", "Netflix"), ("youtube.leanback.v4", "YouTube"), ("net.mbc.shahid-lgapp", "Shahid"),
           ("spotify-beehive", "Spotify - Music and Podcasts"), ("com.webos.app.livetv", "Live TV")]


class FavouritesTests(unittest.TestCase):
    def test_default_when_unset_or_empty(self):
        for text in (None, "", "  ", " , ,"):
            self.assertEqual(tvapps.parse_favourites(text), list(tvapps.DEFAULT_FAVOURITES))

    def test_spacing_and_case(self):
        self.assertEqual(tvapps.parse_favourites(" netflix ,YouTube,,  Prime   Video , NETFLIX, shahid"),
                         ["netflix", "YouTube", "Prime Video", "shahid"])

    def test_read_from_the_settings_with_the_environment_first(self):
        conf = pathlib.Path(os.environ["XDG_CONFIG_HOME"]) / "beam" / "config"
        conf.parent.mkdir(parents=True, exist_ok=True)
        conf.write_text('BEAM_APPS="Shahid, OSN+"\n')
        self.addCleanup(conf.unlink)
        with mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop("BEAM_APPS", None)
            self.assertEqual(tvapps.favourites(), ["Shahid", "OSN+"])
            os.environ["BEAM_APPS"] = "Plex"
            self.assertEqual(tvapps.favourites(), ["Plex"])


class CatalogTests(unittest.TestCase):
    def test_find_by_name_other_name_or_id(self):
        self.assertEqual(tvapps.find("prime").label, "Prime Video")
        self.assertEqual(tvapps.find("Amazon Prime Video").label, "Prime Video")
        self.assertEqual(tvapps.find("disney plus").label, "Disney+")
        self.assertEqual(tvapps.find("osn").label, "OSN+")
        self.assertEqual(tvapps.find("HBO max").label, "Max")
        self.assertEqual(tvapps.find("com.netflix.ninja").label, "Netflix")
        self.assertEqual(tvapps.find("3201606009684").label, "Spotify")
        self.assertIsNone(tvapps.find("no such app"))
        self.assertIsNone(tvapps.find(""))

    def test_every_app_has_an_id_somewhere_and_names_are_unique(self):
        seen = set()
        for app in tvapps.CATALOG:
            self.assertTrue(app.lg or app.samsung or app.androidtv, app.label)
            for n in app.names():
                self.assertNotIn(tvapps.norm(n), seen, n)
                seen.add(tvapps.norm(n))

    def test_the_tools_use_the_catalog(self):
        self.assertEqual(androidtv.KNOWN_APPS["Shahid"], "net.mbc.shahidTV")
        self.assertEqual(samsungtv.KNOWN_APPS["Netflix"], ("3201907018807", "11101200001"))
        self.assertEqual(samsungtv.YOUTUBE, "111299001912")


class MatchingTests(unittest.TestCase):
    """The name in BEAM_APPS (or `beam tv app NAME`) to the app on each kind of TV."""

    def test_lg_matches_the_installed_list(self):
        m = tvapps.match_installed
        self.assertEqual(m("netflix", LG_APPS, ("netflix",)), ("netflix", "Netflix"))
        self.assertEqual(m("Shahid", LG_APPS, tvapps.find("shahid").lg), ("net.mbc.shahid-lgapp", "Shahid"))
        self.assertEqual(m("spotify", LG_APPS)[0], "spotify-beehive")   # a title containing it
        self.assertEqual(m("com.webos.app.livetv", LG_APPS)[0], "com.webos.app.livetv")
        self.assertIsNone(m("Prime Video", LG_APPS, ("amazon",)))

    @staticmethod
    def samsung_tv(has=()):
        """A samsungtvws stand-in whose REST status says it has the apps in `has`."""
        tv = mock.Mock()
        tv.rest_app_status.side_effect = lambda aid: ({"id": aid, "running": False, "visible": False}
                                                      if aid in has else {"code": 404})
        return tv

    def resolve(self, q, tv, listed=None, wont_list=False):
        """samsungtv.resolve_app, with the TV's app list (None: it won't list them)."""
        known = [(i, n) for n, ids in samsungtv.KNOWN_APPS.items() for i in ids]
        lst = mock.Mock(return_value=(listed, True) if listed is not None else (known, False))
        with mock.patch.object(samsungtv, "app_list", lst), \
                mock.patch.object(samsungtv, "wont_list", return_value=wont_list):
            return samsungtv.resolve_app(tv, q), lst.called

    def test_samsung_tries_each_known_id_before_any_list(self):
        tv = self.samsung_tv(has={"11101200001"})
        self.assertEqual(self.resolve("netflix", tv), (("11101200001", "Netflix"), False))
        self.assertEqual([c.args[0] for c in tv.rest_app_status.call_args_list], ["3201907018807", "11101200001"])
        self.assertEqual(self.resolve("Prime", self.samsung_tv(has={"3201910019365"}))[0][0], "3201910019365")

    def test_samsung_launches_the_first_known_id_when_none_is_there(self):
        # (the TV's 404 for it then says it hasn't the app)
        self.assertEqual(self.resolve("netflix", self.samsung_tv()), (("3201907018807", "Netflix"), True))
        self.assertEqual(self.resolve("netflix", self.samsung_tv(), wont_list=True), (("3201907018807", "Netflix"), False))

    def test_samsung_keeps_an_id_asked_for_by_itself(self):
        tv = self.samsung_tv()
        self.assertEqual(self.resolve("11101200001", tv), (("11101200001", "Netflix"), False))
        tv.rest_app_status.assert_not_called()

    def test_samsung_raw_ids(self):
        self.assertEqual(self.resolve("3201234567890", self.samsung_tv())[0], ("3201234567890", "3201234567890"))

    def test_a_known_app_isnt_swapped_for_another_one(self):
        m = tvapps.match_installed
        self.assertIsNone(m("YouTube", [("com.google.ytm", "YouTube Music")], ("youtube.leanback.v4",)))
        self.assertEqual(m("music", [("com.google.ytm", "YouTube Music")])[0], "com.google.ytm")   # not a known app

    def test_names_in_other_scripts_stay_apart(self):
        self.assertEqual(tvapps.norm("شاهد"), "شاهد")
        self.assertEqual(tvapps.norm("Prime Video"), "primevideo")
        apps = [("a", "العربية"), ("b", "شاهد")]
        self.assertEqual(tvapps.match_installed("شاهد", apps)[0], "b")
        self.assertIsNone(tvapps.match_installed("!!", apps))

    def test_samsung_finds_in_the_tvs_list_what_its_ids_dont(self):
        listed = [("3201907018807", "Netflix"), ("9999", "Shahid"), ("org.tizen.browser", "Internet")]
        self.assertEqual(self.resolve("shahid", self.samsung_tv(), listed), (("9999", "Shahid"), True))
        self.assertEqual(self.resolve("inter", self.samsung_tv(), listed), (("org.tizen.browser", "Internet"), True))

    def test_samsung_wont_list_note_expires(self):
        with tempfile.TemporaryDirectory() as d:
            note = pathlib.Path(d) / "note"
            with mock.patch.object(samsungtv, "unlisted_file", return_value=note):
                self.assertFalse(samsungtv.wont_list())   # none
                note.touch()
                self.assertTrue(samsungtv.wont_list())
                for age in (samsungtv.UNLISTED_FOR + 5, -60):   # too old, or from the future (the clock went back)
                    t = time.time() - age
                    os.utime(note, (t, t))
                    self.assertFalse(samsungtv.wont_list(), age)

    def test_samsung_asks_the_tv_whether_it_has_an_app(self):
        tv = self.samsung_tv(has={"a"})
        self.assertTrue(samsungtv.installed(tv, "a"))
        self.assertFalse(samsungtv.installed(tv, "b"))
        tv.rest_app_status.side_effect = Exception("no")
        self.assertFalse(samsungtv.installed(tv, "a"))

    def test_android_names_packages_and_other_names(self):
        self.assertEqual(androidtv.find_app("Netflix"), "com.netflix.ninja")
        self.assertEqual(androidtv.find_app("prime"), "com.amazon.amazonvideo.livingroom")
        self.assertEqual(androidtv.find_app("shahid"), "net.mbc.shahidTV")
        self.assertEqual(androidtv.find_app("OSN+"), "com.osn.go")
        self.assertEqual(androidtv.find_app("crunchy"), "com.crunchyroll.crunchyroid")   # a unique start
        self.assertEqual(androidtv.find_app("com.example.app"), "com.example.app")
        with self.assertRaises(ValueError):
            androidtv.find_app("no such app")


class CheckTests(unittest.TestCase):
    """Which favourites each kind of TV can open, and the cache of an LG's or Samsung's list."""

    def setUp(self):
        state = tempfile.TemporaryDirectory()
        self.addCleanup(state.cleanup)
        p = mock.patch.dict(os.environ, {"XDG_STATE_HOME": state.name})
        p.start()
        self.addCleanup(p.stop)
        for name in ("LGTV_HOST", "SAMSUNGTV_HOST"):   # a developer's shell mustn't pick the TV
            os.environ.pop(name, None)   # (restored by the patch above when it stops)
        self.asked = []
        self.answer = LG_APPS
        p = mock.patch.object(tvapps, "ask_tv", side_effect=self.ask)
        p.start()
        self.addCleanup(p.stop)

    def ask(self, kind):
        self.asked.append(kind)
        return self.answer

    def rows(self, names, tv, **kw):
        return {r["name"]: r for r in tvapps.check(names, tv, **kw)["apps"]}

    LG = {"name": "living", "kind": "lg", "host": "192.0.2.20"}

    def test_lg_offers_what_is_installed(self):
        rows = self.rows(["Netflix", "Shahid", "Prime Video", "Foo"], self.LG)
        self.assertEqual(rows["Netflix"]["id"], "netflix")
        self.assertEqual(rows["Shahid"]["id"], "net.mbc.shahid-lgapp")
        self.assertEqual(rows["Netflix"]["icon"], "\U000f0746")
        self.assertFalse(rows["Prime Video"]["available"])
        self.assertEqual(rows["Prime Video"]["reason"], "not installed on the TV")
        self.assertFalse(rows["Foo"]["available"])

    def test_an_app_the_catalog_doesnt_know_takes_the_tvs_title(self):
        self.assertEqual(self.rows(["spotify"], self.LG)["spotify"]["label"], "Spotify")   # the catalog's
        self.assertEqual(self.rows(["spotify - music"], self.LG)["spotify - music"]["label"],
                         "Spotify - Music and Podcasts")
        self.answer = [("com.example.tv", "Example Player")]
        row = self.rows(["example"], self.LG, refresh=True)["example"]
        self.assertEqual((row["id"], row["label"], row["available"]), ("com.example.tv", "Example Player", True))

    def test_the_list_is_cached_for_ten_minutes(self):
        self.rows(["Netflix"], self.LG)
        self.rows(["Netflix"], self.LG)
        self.assertEqual(self.asked, ["lg"])
        f = tvapps.cache_file("living")
        data = json.loads(f.read_text())
        data["at"] = time.time() - tvapps.CACHE_SECONDS - 1
        f.write_text(json.dumps(data))
        self.rows(["Netflix"], self.LG)
        self.assertEqual(self.asked, ["lg", "lg"])
        self.rows(["Netflix"], self.LG, refresh=True)
        self.assertEqual(self.asked, ["lg", "lg", "lg"])

    def test_another_tv_under_the_same_name_isnt_given_the_old_list(self):
        self.rows(["Netflix"], self.LG)
        self.rows(["Netflix"], self.LG | {"host": "192.0.2.99"})
        self.rows(["Netflix"], self.LG | {"kind": "samsung"})
        self.assertEqual(self.asked, ["lg", "lg", "samsung"])

    def test_a_tv_that_doesnt_answer_keeps_its_last_list(self):
        self.rows(["Netflix"], self.LG)
        data = json.loads(tvapps.cache_file("living").read_text())
        data["at"] = 0
        tvapps.cache_file("living").write_text(json.dumps(data))
        self.answer = None
        result = tvapps.check(["Netflix", "Prime Video"], self.LG)
        self.assertFalse(result["checked"])
        self.assertEqual([r["available"] for r in result["apps"]], [True, False])

    def test_an_lg_never_heard_from_offers_the_apps_beam_knows(self):
        self.answer = None
        result = tvapps.check(["Netflix", "Foo"], self.LG)
        self.assertFalse(result["checked"])
        self.assertEqual(result["apps"][0]["id"], "netflix")
        self.assertFalse(result["apps"][1]["available"])

    def test_samsung_uses_its_list_or_the_known_ids(self):
        sam = {"name": "sam", "kind": "samsung", "host": "192.0.2.40"}
        self.answer = [("3201907018807", "Netflix"), ("1234", "Shahid")]
        rows = self.rows(["Netflix", "Shahid", "Plex"], sam)
        self.assertEqual((rows["Netflix"]["id"], rows["Shahid"]["id"]), ("3201907018807", "1234"))
        self.assertFalse(rows["Plex"]["available"])
        tvapps.cache_file("sam").unlink()
        self.answer = None   # a Samsung that won't list
        rows = self.rows(["Netflix", "Shahid", "3201234567890"], sam)
        self.assertEqual(rows["Netflix"]["id"], "Netflix")   # samsungtv tries each of its IDs
        self.assertFalse(rows["Shahid"]["available"])
        self.assertTrue(rows["3201234567890"]["available"])

    def test_samsung_keeps_an_id_given_by_itself(self):
        sam = {"name": "sam", "kind": "samsung", "host": "192.0.2.40"}
        self.answer = [("3201907018807", "Netflix"), ("11101200001", "Netflix")]
        self.assertEqual(self.rows(["11101200001"], sam)["11101200001"]["id"], "11101200001")
        tvapps.cache_file("sam").unlink()
        self.answer = None   # a Samsung that won't list: that ID, not the app's name
        self.assertEqual(self.rows(["11101200001"], sam)["11101200001"]["id"], "11101200001")
        rows = self.rows(["Netflix", "11101200001"], sam)   # still one Netflix button
        self.assertEqual([r["available"] for r in rows.values()], [True, False])

    def test_a_host_override_gets_its_own_list(self):
        self.rows(["Netflix"], self.LG)
        with mock.patch.dict(os.environ, {"LGTV_HOST": "192.0.2.99"}):
            self.answer = [("youtube.leanback.v4", "YouTube")]
            self.assertFalse(self.rows(["Netflix"], self.LG)["Netflix"]["available"])
        self.assertEqual(self.asked, ["lg", "lg"])   # the other TV was asked, not given the cache
        self.answer = None
        self.assertTrue(self.rows(["Netflix"], self.LG)["Netflix"]["available"])
        self.assertEqual(self.asked, ["lg", "lg", "lg"])   # its list replaced the configured TV's

    def test_a_cache_file_that_isnt_ours_is_ignored(self):
        f = tvapps.cache_file("living")
        f.parent.mkdir(parents=True, exist_ok=True)
        f.write_text("[1, 2]")
        self.assertTrue(self.rows(["Netflix"], self.LG)["Netflix"]["available"])
        self.assertEqual(self.asked, ["lg"])

    def test_android_tv_knows_names_and_packages_and_never_asks(self):
        tv = {"name": "bed", "kind": "androidtv", "host": "192.0.2.30"}
        rows = self.rows(["Shahid", "com.example.app", "Foo", "Peacock", "3201234567890"], tv)
        self.assertFalse(rows["3201234567890"]["available"])   # a Samsung ID: androidtv can't open it
        self.assertEqual(rows["Shahid"]["id"], "net.mbc.shahidTV")
        self.assertEqual(rows["com.example.app"]["id"], "com.example.app")
        self.assertFalse(rows["Foo"]["available"])
        self.assertFalse(rows["Peacock"]["available"])   # no Android TV package Beam could check
        self.assertEqual(self.asked, [])

    def test_casting_only_cec_and_no_tv(self):
        rows = self.rows(["Netflix"], {"name": "box", "kind": "dlna", "host": "192.0.2.50"})
        self.assertEqual(rows["Netflix"]["reason"], "this TV is for casting only")
        rows = self.rows(["Netflix", "com.example.app"], {"name": "desk", "kind": "cec", "host": "auto"})
        self.assertEqual([r["available"] for r in rows.values()], [False, False])
        self.assertEqual(rows["Netflix"]["reason"], "HDMI-CEC can't open apps")
        self.assertEqual(self.asked, [])
        self.assertFalse(self.rows(["Netflix"], None)["Netflix"]["available"])

    def test_the_same_app_twice_is_one_button(self):
        rows = tvapps.check(["Prime", "Prime Video"], {"name": "bed", "kind": "androidtv", "host": "x"})["apps"]
        self.assertEqual([r["available"] for r in rows], [True, False])


class ScreenNameTests(unittest.TestCase):
    def test_names(self):
        n = tvapps.screen_name
        self.assertEqual(n("youtube.leanback.v4"), {"name": "YouTube", "builtin": ""})
        self.assertEqual(n("com.netflix.ninja")["name"], "Netflix")
        self.assertEqual(n("cdp-30")["name"], "Plex")
        self.assertEqual(n("3201907018807")["name"], "Netflix")
        self.assertEqual(n("com.webos.app.livetv"), {"name": "Live TV", "builtin": "liveTv"})
        self.assertEqual(n("com.webos.app.hdmi2")["name"], "HDMI 2")
        self.assertEqual(n("net.mbc.shahid-lgapp")["name"], "Shahid")
        self.assertEqual(n("com.example.cool_player-webos")["name"], "Cool player")
        self.assertEqual(n("?"), {"name": "", "builtin": ""})
        self.assertEqual(n(""), {"name": "", "builtin": ""})

    def test_every_builtin_has_a_translation(self):
        plugin = ROOT / ".config" / "omarchy" / "plugins" / "eyad.beam" / "i18n"
        for lang in ("en", "ar"):
            strings = json.loads((plugin / f"{lang}.json").read_text())
            for key, _ in tvapps.BUILT_IN.values():
                self.assertIn(f"service.app.{key}", strings, lang)

    def test_the_remotes_have_no_name_maps_of_their_own(self):
        qml = (ROOT / ".config" / "omarchy" / "plugins" / "eyad.beam" / "Service.qml").read_text()
        swift = (ROOT / "macos" / "Sources" / "Beam" / "Store.swift").read_text()
        for text in (qml, swift):
            self.assertNotIn("youtube.leanback.v4", text)
            self.assertNotIn("com.netflix.ninja", text)


class RemoteRefreshTests(unittest.TestCase):
    """How the Omarchy widget and the Mac app ask `beam apps` again. They can't run here, so
    this reads their source for the rules: a TV that answers but won't list its apps (a
    Samsung, say) isn't asked on every status poll, and a refresh asked for while one runs
    (the remote opening after BEAM_APPS changed) isn't dropped."""

    QML = (ROOT / ".config" / "omarchy" / "plugins" / "eyad.beam" / "Service.qml").read_text()
    SWIFT = (ROOT / "macos" / "Sources" / "Beam" / "Store.swift").read_text()

    def body(self, text, start, end):
        i = text.index(start)
        return text[i:text.index(end, i)]

    def test_an_unchecked_list_is_asked_again_only_once_the_tv_answers(self):
        qml = self.body(self.QML, "function refreshApps", "\n  }")
        self.assertIn("!_appsChecked && tvReachable && !_appsMadeReachable", qml)
        self.assertIn("appsProcess.madeReachable = tvReachable", qml)
        self.assertIn("root._appsMadeReachable = madeReachable", self.QML)
        swift = self.body(self.SWIFT, "func refreshApps", "\n    }\n")
        self.assertIn("!appsChecked && reachable && !appsMadeReachable", swift)
        self.assertIn("appsMadeReachable = madeReachable", swift)

    def test_a_forced_refresh_while_one_runs_runs_after_it(self):
        qml = self.body(self.QML, "function refreshApps", "\n  }")
        self.assertIn("if (appsProcess.running) { if (force) _appsForcePending = true; return }", qml)
        exited = self.body(self.QML, "id: appsProcess", "\n  }")
        self.assertIn("if (again) Qt.callLater(function() { root.refreshApps(true) })", exited)
        swift = self.body(self.SWIFT, "func refreshApps", "\n    }\n")
        self.assertIn("guard !loadingApps else { if force { forcePending = true }; return }", swift)
        self.assertIn("defer { if again { refreshApps(force: true) } }", swift)


class BeamAppsCommandTests(unittest.TestCase):
    """`beam apps` and `beam status --json`, with stub TV tools on PATH."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = pathlib.Path(tmp.name)
        fake = root / "bin"
        fake.mkdir()
        self.log = root / "calls"
        lg_json = json.dumps([{"id": i, "name": n} for i, n in LG_APPS])
        (fake / "lgtv").write_text(
            f'#!/bin/sh\necho "lgtv $*" >>"{self.log}"\n'
            f'case "$*" in\n  "apps --json") echo \'{lg_json}\' ;;\n'
            '  status) printf "power:   Active\\napp:     com.webos.app.livetv\\nvolume:  12\\n" ;;\nesac\n')
        (fake / "samsungtv").write_text(f'#!/bin/sh\necho "samsungtv $*" >>"{self.log}"\n'
                                        'echo \'{"listed": false, "apps": []}\'\n')
        # tvapps.py asks the TV through beam tv apps --json: the beam on PATH, here one that
        # runs the lgtv stub, as beam-core tv does for an LG TV
        (fake / "beam").write_text('#!/bin/sh\n[ "$1" = tv ] && shift\nexec lgtv "$@"\n')
        for tool in ("androidtv", "dlna", "tv-screen", "sonos", "cast"):
            (fake / tool).write_text(f'#!/bin/sh\necho "{tool} $*" >>"{self.log}"\nexit 1\n')
        for f in fake.iterdir():
            f.chmod(0o755)
        conf = root / "config" / "beam"
        conf.mkdir(parents=True)
        (conf / "config").write_text(
            'BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20"\nBEAM_TV_bed="androidtv 192.0.2.30"\n'
            'BEAM_TV_sam="samsung 192.0.2.40"\nBEAM_APPS="Netflix, shahid ,Prime"\n')
        self.env = {**os.environ, "BEAM_NO_CORE": "1", "BEAM_CORE_BIN": STUB_CORE,
                    "HOME": str(root), "XDG_CONFIG_HOME": str(root / "config"),
                    "XDG_STATE_HOME": str(root / "state"), "PATH": f"{fake}{os.pathsep}{os.environ['PATH']}"}
        for var in ("BEAM_TV", "BEAM_SONOS", "BEAM_APPS", "LGTV_HOST"):
            self.env.pop(var, None)

    def beam(self, *args):
        r = subprocess.run([str(BIN / "beam"), *args], capture_output=True, text=True, env=self.env,
                           timeout=60, check=False)
        self.assertEqual(r.returncode, 0, r.stderr)
        return r.stdout

    def test_json_for_the_current_tv_and_another(self):
        out = json.loads(self.beam("apps", "--json"))
        self.assertEqual((out["tv"], out["kind"], out["checked"]), ("living", "lg", True))
        self.assertEqual([(a["name"], a["label"], a["id"], a["available"]) for a in out["apps"]],
                         [("Netflix", "Netflix", "netflix", True), ("shahid", "Shahid", "net.mbc.shahid-lgapp", True),
                          ("Prime", "Prime Video", "", False)])
        self.assertEqual(out["apps"][2]["reason"], "not installed on the TV")
        bed = json.loads(self.beam("-t", "bed", "apps", "--json"))
        self.assertEqual([a["id"] for a in bed["apps"]],
                         ["com.netflix.ninja", "net.mbc.shahidTV", "com.amazon.amazonvideo.livingroom"])
        sam = json.loads(self.beam("-t", "sam", "apps", "--json"))
        self.assertFalse(sam["checked"])
        self.assertEqual([a["available"] for a in sam["apps"]], [True, False, True])

    def test_the_tv_is_asked_once_in_ten_minutes(self):
        self.beam("apps", "--json")
        self.beam("apps")
        self.assertEqual(self.log.read_text().splitlines(), ["lgtv apps --json"])
        self.beam("apps", "--refresh")
        self.assertEqual(self.log.read_text().splitlines().count("lgtv apps --json"), 2)

    def test_human_form(self):
        out = self.beam("apps")
        self.assertIn("living (lg)", out)
        self.assertRegex(out, r"ok\s+Netflix\s+netflix")
        self.assertRegex(out, r"--\s+Prime Video\s+not installed on the TV")

    def test_status_names_the_app_on_screen(self):
        tv = json.loads(self.beam("status", "--json"))["tv"]
        self.assertEqual((tv["app"], tv["app_name"], tv["app_builtin"]), ("com.webos.app.livetv", "Live TV", "liveTv"))


if __name__ == "__main__":
    unittest.main()
