"""beam app, close, input, key and notify on an LG TV: open and close apps (going back to
what was on), the inputs, remote keys and messages on the screen. Like test_beam_lg.py
(whose scratch install and simulator these share), each test runs the real `beam`
against the LG simulator, both ways:

  BEAM_IMPL=python (the default)  the bash beam with BEAM_NO_CORE=1, which runs the Python
                                  lgtv's app, close, input, key and notify
  BEAM_IMPL=go                    the bash beam with beam-core beside it, which does them
                                  in Go; the tests check the Python lgtv didn't run

Every run has a scratch HOME, config, state, data and cache (lg_harness.Home), and no
BEAM_TV or LGTV_HOST from outside: nothing here can read the real config or reach a real TV.
"""
import json
import os
import sys
import unittest
import urllib.request

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import lg_harness as lg  # noqa: E402
from lg_harness import HOME_APP, LIVETV  # noqa: E402
from test_beam_lg import GO, BeamTestCase, unreachable  # noqa: E402

APPS = (b"Netflix                      netflix\n"
        b"Plex                         cdp-30\n"
        b"Prime Video                  amazon\n"
        b"Web Browser                  com.webos.app.browser\n"
        b"YouTube                      youtube.leanback.v4\n")
INPUTS = (b"HDMI_1       Game Console\n"
          b"HDMI_2       PC\n"
          b"HDMI_3       HDMI 3   (nothing connected)\n"
          b"HDMI_4       HDMI 4   (nothing connected)\n")
APPS_JSON = (b'[\n  {\n    "id": "netflix",\n    "title": "Netflix"\n  },\n  {\n    "id": "cdp-30",\n    "title": "Plex"\n  },\n'
             b'  {\n    "id": "amazon",\n    "title": "Prime Video"\n  },\n'
             b'  {\n    "id": "com.webos.app.browser",\n    "title": "Web Browser"\n  },\n'
             b'  {\n    "id": "youtube.leanback.v4",\n    "title": "YouTube"\n  }\n]\n')
KEY_USAGE = b"lgtv: usage: lgtv key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|EXIT|MENU|INFO|VOLUMEUP|... (several allowed)\n"


class Case(BeamTestCase):
    def launched(self):
        return [launch["id"] for launch in self.sim.state()["launches"]]


class Apps(Case):
    def test_app_with_no_name_lists_them(self):
        self.ok("app", out=APPS)

    def test_open_by_name_part_or_id(self):
        for query, app, title in (("netflix", "netflix", "Netflix"), ("NETFLIX", "netflix", "Netflix"),
                                  ("prime", "amazon", "Prime Video"), ("you", "youtube.leanback.v4", "YouTube"),
                                  ("cdp-30", "cdp-30", "Plex"), ("web browser", "com.webos.app.browser", "Web Browser")):
            with self.subTest(query=query):
                self.ok("app", *query.split(), out=f"launched {title}\n".encode())
                self.assertEqual(self.sim.state()["app"], app)

    def test_open_with_params(self):
        self.ok("app", "netflix", "--params", '{"contentTarget": "x", "n": 1.0}', out=b"launched Netflix\n")
        self.assertEqual(self.sim.state()["launches"], [{"id": "netflix", "params": {"contentTarget": "x", "n": 1.0}}])
        self.ok("app", "plex", "--params", "{}", out=b"launched Plex\n")   # empty: none sent
        self.assertEqual(self.sim.state()["launches"][-1], {"id": "cdp-30", "params": None})

    def test_bad_params(self):
        err = b"lgtv: --params needs a JSON object, e.g. --params '{\"key\": 1}'\n"
        self.fails("app", "netflix", "--params", "{nope", err=err)
        self.fails("app", "netflix", "--params", err=err)
        self.fails("app", "--params", "{}", err=b"lgtv: usage: lgtv app <name|id> [--params JSON]\n")
        self.assertEqual(self.launched(), [])

    def test_an_id_the_launcher_leaves_out(self):
        # Inputs and Live TV aren't launch points on a real TV: only their exact id opens them
        self.ok("app", "com.webos.app.hdmi1", out=b"launched HDMI 1\n")
        self.assertEqual(self.sim.state()["app"], "com.webos.app.hdmi1")
        self.ok("app", LIVETV, out=b"launched Live TV\n")
        self.assertEqual(self.sim.state()["app"], LIVETV)

    def test_unknown_apps(self):
        self.fails("app", "home", err=b"lgtv: no app matching 'home'; see: lgtv apps\n")
        self.fails("app", "no", "such", "app", err=b"lgtv: no app matching 'no such app'; see: lgtv apps\n")
        self.fails("app", " ", err=b"lgtv: no app named; see: lgtv apps\n")
        self.fails("close", "nothing", err=b"lgtv: no app matching 'nothing'; see: lgtv apps\n")
        self.fails("app", "com.example.gone",
                   err=b'lgtv: app failed: "com.example.gone" was not found OR Unsupported Application Type\n')
        self.assertEqual(self.launched(), [])

    def test_the_tv_refuses_the_list(self):
        self.sim.set(errors={"ssap://com.webos.applicationManager/listLaunchPoints": "401 insufficient permissions"})
        for cmd in (("app",), ("app", "netflix"), ("close", "netflix")):
            with self.subTest(cmd=cmd):
                self.fails(*cmd, err=f"lgtv: {cmd[0]} failed: 401 insufficient permissions\n".encode())

    def test_a_launch_the_tv_never_answers(self):
        self.sim.set(unanswered=["ssap://system.launcher/launch"])
        self.fails("app", "netflix", err=b"lgtv: app failed: the TV didn't answer\n")


class AppsAll(Case):
    """beam apps --all: every app on the TV (plain beam apps is the favourites, unchanged)."""

    def test_all(self):
        self.ok("apps", "--all", out=APPS)

    def test_all_json(self):
        p = self.ok("apps", "--all", "--json", out=APPS_JSON)
        self.assertEqual(json.loads(p.stdout)[0], {"id": "netflix", "title": "Netflix"})
        self.ok("apps", "--json", "--all", out=APPS_JSON)

    def test_refused(self):
        self.sim.set(errors={"ssap://com.webos.applicationManager/listLaunchPoints": "401 insufficient permissions"})
        for args in (("--all",), ("--all", "--json")):
            with self.subTest(args=args):
                self.fails("apps", *args, err=b"lgtv: apps failed: 401 insufficient permissions\n")

    def test_the_tv_off(self):
        self.sim.set(power="off")
        for args in (("--all",), ("--all", "--json")):
            with self.subTest(args=args):
                self.fails("apps", *args, err=unreachable(self.sim.host))

    def test_bad_arguments(self):
        self.fails("apps", "--all", "--refresh", code=2,
                   err=b"beam: usage: beam apps --all [--json]   (or: beam apps [--json] [--refresh])\n")

    def test_a_tv_with_no_app_list(self):
        self.home.tvs(("living", f"lg {self.sim.host}"), ("box", "dlna 127.0.0.9"), ("cc", "chromecast 127.0.0.9"),
                      ("desk", "cec auto"))
        for tv, kind in (("box", "dlna"), ("cc", "chromecast"), ("desk", "cec")):
            with self.subTest(tv=tv):
                self.fails(tv, "apps", "--all", code=2, err=f"beam: the {tv} ({kind}) can't list its apps\n".encode())

    def stub(self, tool, out):
        lg.stub(self.home.bin / tool, f"import sys\nassert sys.argv[1:2] == ['apps']\n"
                                      f"print({out!r} if sys.argv[2:] == ['--json'] else 'Netflix   netflix-id')\n")
        self.addCleanup((self.home.bin / tool).unlink)

    def test_other_kinds_through_their_tool(self):
        # samsungtv says {"listed", "apps"}, androidtv a list: both come out as [{"id", "title"}]
        self.stub("samsungtv", json.dumps({"listed": True, "apps": [{"id": "3201907018807", "name": "Netflix"}]}))
        self.stub("androidtv", json.dumps([{"id": "com.netflix.ninja", "name": "Netflix"}]))
        self.home.tvs(("living", f"lg {self.sim.host}"), ("sam", "samsung 127.0.0.9"), ("atv", "androidtv 127.0.0.9"))
        for tv, want, table in (("sam", "3201907018807", b"Netflix" + b" " * 22 + b"3201907018807\n"),
                                ("atv", "com.netflix.ninja", b"Netflix   netflix-id\n")):
            with self.subTest(tv=tv):
                if tv == "sam" and GO:
                    continue   # in Go, from the TV itself: test_beam_samsung.py
                self.ok(tv, "apps", "--all", out=table)   # samsungtv's table, made from its one listing
                self.ok(tv, "apps", "--all", "--json",
                        out=f'[\n  {{\n    "id": "{want}",\n    "title": "Netflix"\n  }}\n]\n'.encode())

    def test_a_samsung_tv_that_wont_list_its_apps(self):
        # samsungtv's fallback (listed false) is the IDs Beam knows, not what's installed
        self.stub("samsungtv", json.dumps({"listed": False, "apps": [{"id": "3201907018807", "name": "Netflix"}]}))
        self.home.tvs(("living", f"lg {self.sim.host}"), ("sam", "samsung 127.0.0.9"))
        for args in (("--all",), ("--all", "--json")):
            with self.subTest(args=args):
                self.fails("sam", "apps", *args, code=2, err=b"beam: the sam (samsung) can't list its apps\n")

    def test_plain_apps_is_still_the_favourites(self):
        p = self.beam("apps", "--json")
        self.assertEqual(p.returncode, 0, p.stderr)
        got = json.loads(p.stdout)
        self.assertEqual((got["tv"], got["kind"]), ("living", "lg"))
        self.assertEqual([a["label"] for a in got["apps"]], ["Netflix", "YouTube", "Prime Video", "Plex"])


class Close(Case):
    def test_close_goes_back_to_what_was_on(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.ok("close", "netflix", out=b"closed Netflix\nback to Live TV\n")
        self.assertEqual(self.sim.state()["app"], LIVETV)
        self.assertEqual(self.launched(), ["netflix", LIVETV])

    def test_close_goes_back_to_an_input(self):
        self.ok("input", "2", out=b"switched to HDMI_2 (PC)\n")
        self.ok("app", "plex", out=b"launched Plex\n")
        self.ok("close", "plex", out=b"closed Plex\nback to HDMI 2\n")
        self.assertEqual(self.sim.state()["app"], "com.webos.app.hdmi2")

    def test_close_goes_back_through_a_chain(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.ok("app", "plex", out=b"launched Plex\n")
        self.ok("close", "netflix", out=b"closed Netflix\n")   # in the background: nothing to go back to
        self.assertEqual(self.sim.state()["app"], "cdp-30")
        self.ok("close", "plex", out=b"closed Plex\nback to Live TV\n")   # what was before Netflix

    def test_going_back_notes_nothing(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.ok("close", "netflix", out=b"closed Netflix\nback to Live TV\n")
        self.assertEqual(json.loads((self.home.state / "lg-previous.json").read_text()), {})

    def test_close_home(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.ok("close", "--home", "netflix", out=b"closed Netflix\n")
        self.assertEqual(self.sim.state()["app"], HOME_APP)
        self.ok("app", "plex", out=b"launched Plex\n")
        self.ok("close", "plex", "--home", out=b"closed Plex\n")
        self.assertEqual(self.sim.state()["app"], HOME_APP)

    def test_close_with_nothing_noted_goes_home(self):
        self.sim.set(app="netflix")   # opened with the remote, not beam
        self.ok("close", "netflix", out=b"closed Netflix\n")
        self.assertEqual(self.sim.state()["app"], HOME_APP)
        self.assertEqual(self.launched(), [])

    def test_close_an_app_opened_from_home_stays_home(self):
        self.sim.set(app=HOME_APP)
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.ok("close", "netflix", out=b"closed Netflix\n")
        self.assertEqual(self.launched(), ["netflix"])

    def test_close_a_background_app_changes_nothing(self):
        self.ok("close", "plex", out=b"closed Plex\n")
        self.assertEqual(self.sim.state()["app"], LIVETV)

    def test_close_when_the_tv_wont_reopen_what_was_on(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.sim.set(errors={"ssap://system.launcher/launch": "500 Application error"})
        self.ok("close", "netflix", out=b"closed Netflix\n",
                err=b"lgtv: couldn't go back to Live TV (500 Application error); the TV stays where it went\n")
        self.assertEqual(self.sim.state()["app"], HOME_APP)

    def test_close_when_going_back_goes_unanswered(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.sim.set(unanswered=["ssap://system.launcher/launch"])   # the reopen gets no answer
        self.ok("close", "netflix", out=b"closed Netflix\n",
                err=b"lgtv: couldn't go back to Live TV (TimeoutError); the TV stays where it went\n")
        self.assertEqual(self.sim.state()["app"], HOME_APP)

    def test_close_refused(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.sim.set(errors={"ssap://system.launcher/close": "401 insufficient permissions"})
        self.fails("close", "netflix", err=b"lgtv: close failed: 401 insufficient permissions\n")
        self.assertEqual(self.sim.state()["app"], "netflix")

    def dial_launch(self):
        """A phone's cast button: YouTube launched over DIAL, which a real LG then won't let
        SSAP close ("403 access denied")."""
        req = urllib.request.Request(f"http://{self.sim.host}:36866/apps/YouTube", data=b"", method="POST")
        with lg.DIRECT.open(req, timeout=10) as r:
            self.assertEqual(r.status, 201)

    def test_close_youtube_after_a_dial_launch_stops_it_over_dial(self):
        # #147: stopped over DIAL instead, and what was on before comes back
        self.ok("app", "youtube", out=b"launched YouTube\n")
        self.dial_launch()
        self.ok("close", "youtube", out=b"closed YouTube\nback to Live TV\n")
        st = self.sim.state()
        self.assertEqual((st["app"], st["dial"]["log"]), (LIVETV, ["POST", "DELETE"]))
        self.assertNotIn("youtube.leanback.v4", st["running"])

    def test_close_after_a_dial_launch_when_dial_cant_stop_it_either(self):
        self.ok("app", "youtube", out=b"launched YouTube\n")
        self.dial_launch()
        for knob in ({"dial_errors": 5}, {"dial_garbled": 1}):
            with self.subTest(knob=knob):
                self.sim.set(**knob)
                self.fails("close", "youtube", err=b"lgtv: close failed: 403 access denied\n")
                self.sim.set(dial_errors=0, dial_garbled=0)
        self.assertIn("youtube.leanback.v4", self.sim.state()["running"])

    def test_a_403_for_an_app_dial_doesnt_know_isnt_sent_to_dial(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.sim.set(errors={"ssap://system.launcher/close": "403 access denied"})
        self.fails("close", "netflix", err=b"lgtv: close failed: 403 access denied\n")
        self.assertEqual(self.sim.state()["dial"]["log"], [])

    def test_what_was_on_is_forgotten_after_12_hours(self):
        self.ok("app", "netflix", out=b"launched Netflix\n")
        # ~/.local/state/beam/lg-previous.json: {"<tv>": {"<app opened>": {"prev": ..., "at": ...}}}
        f = self.home.state / "lg-previous.json"
        notes = json.loads(f.read_text())
        self.assertEqual(notes["living"]["netflix"]["prev"], LIVETV)
        self.assertEqual(f.stat().st_mode & 0o777, 0o600)
        notes["living"]["netflix"]["at"] -= 12 * 3600 + 60
        f.write_text(json.dumps(notes))
        self.ok("close", "netflix", out=b"closed Netflix\n")
        self.assertEqual(self.sim.state()["app"], HOME_APP)

    def test_close_needs_an_app(self):
        for args in ((), ("--home",)):
            with self.subTest(args=args):
                self.fails("close", *args, err=b"lgtv: usage: lgtv close [--home] <name|id>\n")


class Inputs(Case):
    def test_inputs(self):
        # HDMI_1 has a device plugged in but no signal (connected: false, hdmiPlugIn: true)
        self.ok("input", out=INPUTS)

    def test_switch_by_number_id_or_label(self):
        for arg, want in (("2", "HDMI_2 (PC)"), ("hdmi_1", "HDMI_1 (Game Console)"), ("game", "HDMI_1 (Game Console)"),
                          ("pc", "HDMI_2 (PC)"), ("4", "HDMI_4 (HDMI 4)")):
            with self.subTest(arg=arg):
                self.ok("input", arg, out=f"switched to {want}\n".encode())
                self.assertEqual(self.sim.state()["app"], "com.webos.app." + want.split()[0].lower().replace("_", ""))

    def test_no_such_input(self):
        self.fails("input", "9", err=b"lgtv: no input matching '9'; see: lgtv input\n")
        self.fails("input", "dvd", err=b"lgtv: no input matching 'dvd'; see: lgtv input\n")
        self.assertEqual(self.sim.state()["app"], LIVETV)

    def test_refused(self):
        self.sim.set(errors={"ssap://tv/getExternalInputList": "401 insufficient permissions"})
        self.fails("input", err=b"lgtv: input failed: 401 insufficient permissions\n")
        self.sim.set(errors={"ssap://tv/switchInput": "500 Application error"})
        self.fails("input", "2", err=b"lgtv: input failed: 500 Application error\n")


class Keys(Case):
    def test_keys(self):
        self.ok("key", "up", "DOWN", "Enter", "back")
        self.assertEqual(self.sim.state()["keys"], ["UP", "DOWN", "ENTER", "BACK"])

    def test_keys_do_what_the_remote_does(self):
        self.ok("key", "volumeup", "home")
        s = self.sim.state()
        self.assertEqual((s["volume"], s["app"]), (13, HOME_APP))

    def test_key_needs_a_key(self):
        self.fails("key", err=KEY_USAGE)

    def test_no_pointer_socket(self):
        self.sim.set(errors={"ssap://com.webos.service.networkinput/getPointerInputSocket": "401 insufficient permissions"})
        self.fails("key", "up", err=b"lgtv: key failed: 401 insufficient permissions\n")


class Notify(Case):
    def test_notify(self):
        self.ok("notify", "dinner", "is", "ready")
        self.ok("notify", "ünïcode ✓")
        self.assertEqual(self.sim.state()["toasts"], ["dinner is ready", "ünïcode ✓"])

    def test_notify_needs_a_message(self):
        self.fails("notify", err=b"lgtv: usage: lgtv notify <message>\n")
        self.assertEqual(self.sim.state()["toasts"], [])

    def test_refused(self):
        self.sim.set(errors={"ssap://system.notifications/createToast": "401 insufficient permissions"})
        self.fails("notify", "hi", err=b"lgtv: notify failed: 401 insufficient permissions\n")


class ScreenOff(Case):
    """An LG TV in Screen Off is on, its panel dark (#138): apps and keys work as ever."""
    def test_app_and_key_in_screen_off(self):
        self.sim.set(power="Screen Off")
        self.ok("app", "netflix", out=b"launched Netflix\n")
        self.ok("key", "up")
        s = self.sim.state()
        self.assertEqual((s["app"], s["keys"], s["power"]), ("netflix", ["UP"], "Screen Off"))


class TheTVOff(Case):
    def test_says_so_before_a_missing_argument(self):
        self.sim.set(power="off")
        for args in (("app",), ("app", "netflix"), ("close", "netflix"), ("close",), ("input",), ("input", "2"),
                     ("key", "up"), ("key",), ("notify", "hi"), ("notify",)):
            with self.subTest(args=args):
                self.fails(*args, err=unreachable(self.sim.host))


class Speaker(Case):
    def test_a_linked_speaker_changes_nothing_here(self):
        # The speaker takes the volume; apps, inputs, keys and messages are still the TV's
        self.home.tvs(("living", f"lg {self.sim.host} speaker=den"))
        with self.home.config.open("a") as f:
            f.write('BEAM_SPEAKER_den="heos 127.0.0.9"\n')
        self.ok("input", "2", out=b"switched to HDMI_2 (PC)\n")
        self.ok("notify", "hi")
        self.ok("key", "up")
        self.assertEqual(self.sim.state()["toasts"], ["hi"])


@unittest.skipUnless(lg.sys.platform.startswith("linux"),
                     "two simulators need two loopback addresses, and only Linux has more than 127.0.0.1")
class WhichTV(Case):
    two_tvs = True

    def test_the_tv_named_first(self):
        self.ok("bedroom", "input", "2", out=b"switched to HDMI_2 (PC)\n")
        self.ok("bed", "notify", "hi")
        self.ok("-t", "bedroom", "app", "netflix", out=b"launched Netflix\n")
        self.assertEqual([s.state()["app"] for s in self.sims()], [LIVETV, "netflix"])
        self.assertEqual([s.state()["toasts"] for s in self.sims()], [[], ["hi"]])
        self.ok("bed", "close", "netflix", out=b"closed Netflix\nback to HDMI 2\n")
        self.assertEqual(self.sim2.state()["app"], "com.webos.app.hdmi2")

    def test_all_apps_of_the_tv_named_first(self):
        self.ok("bed", "apps", "--all", out=APPS)
        self.ok("-t", "bedroom", "apps", "--all", "--json", out=APPS_JSON)

    def test_a_command_wins_over_a_tv_named_like_it(self):
        self.home.tvs(("living", f"lg {self.sim.host}"), ("input", f"lg {self.sim2.host}"))
        self.ok("input", out=INPUTS)
        self.assertEqual(self.sim.state()["app"], LIVETV)


class HandedBack(BeamTestCase):
    """Another kind of TV: the bash beam does it, as before."""

    hands_back = True

    def test_another_kind_of_tv(self):
        self.home.tvs(("living", f"lg {self.sim.host}"), ("box", "dlna 127.0.0.9"))
        for args in (("box", "app", "netflix"), ("-t", "box", "input"), ("box", "key", "up"), ("box", "notify", "x"),
                     ("box", "close", "netflix")):
            with self.subTest(args=args):
                p = self.same_both_ways(*args)
                self.assertEqual(p.returncode, 1)
                self.assertIn(b"is set up for casting only", p.stderr)

    def test_beam_tv_still_runs_lgtv(self):
        # beam tv <command> is the TV's own tool until the callers that use it move
        if not GO:
            self.skipTest("compares the Go beam with the bash beam (BEAM_IMPL=go)")
        for args in (("tv", "input"), ("tv", "notify", "hi")):
            with self.subTest(args=args):
                self.same_both_ways(*args)
        self.assertEqual(self.sim.state()["toasts"], ["hi", "hi"])


def tearDownModule():
    if not sys.platform.startswith("linux"):
        lg.release_sim()


if __name__ == "__main__":
    unittest.main()
