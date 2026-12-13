"""beam's scenes, its Omarchy menu, and which program or TV a command goes to. Part A1 of Go
core phase 8 (#103), for part A6; see beam_harness.py.

Scenes are files people write, and the bar, the Mac app, beam web and the MCP server run them by
name. The menu's rows are read by Omarchy and by whoever pastes `beam menu print` into a file of
their own. The caster and tv-screen are programs of their own, stubs here: what they're run with,
arguments and environment, is the contract. Each kind of TV's commands are in its own suite.
"""
import json
import os
import pathlib
import re
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402,F401  (it sets BEAM_NO_DISCOVERY for every tool)
from beam_harness import BeamTestCase, LGTestCase  # noqa: E402

TVS = ('BEAM_TV=box\nBEAM_TV_box="dlna 192.0.2.40"\nBEAM_TV_kitchen="chromecast 192.0.2.45"\n'
       'BEAM_TV_desk="cec auto"\nBEAM_TV_living="lg 192.0.2.20"\n')


class RunsTestCase(BeamTestCase):
    """The programs beam runs for a command, as stubs that note how they were run."""

    part = "dispatch"

    def setUp(self):
        super().setUp()
        self.log = self.home.root / "runs"
        for tool in ("cast", "tv-screen", "omarchy-shell"):
            self.home.stub(tool, f'echo "{tool} [$BEAM_TV $BEAM_TV_KIND $BEAM_TV_HOST] $*" >> "{self.log}"\n'
                                 f'echo "out of {tool}"; echo "err of {tool}" >&2\nexit "${{STUB_EXIT:-0}}"')
        self.write(TVS)

    def scene(self, name, text):
        folder = self.home.config.parent / "scenes"
        folder.mkdir(exist_ok=True)
        (folder / name).write_text(text)
        return folder / name

    def runs(self, *args, env=None, code=0):
        """What beam <args> ran; its output and exit code are the program's."""
        self.log.unlink(missing_ok=True)
        p = self.home.beam(*args, env={"STUB_EXIT": str(code), **(env or {})})
        self.assertEqual(p.returncode, code, p.stderr)
        return self.home.ran(self.log)


class Scenes(RunsTestCase):
    def test_the_list(self):
        self.ok("scenes", out="")
        self.scene("movie", "tv on\n")
        self.scene("bedtime", "tv off\n")
        self.ok("scenes", out="bedtime\nmovie\n")
        self.write(TVS.replace("BEAM_TV=box", "BEAM_TV=garage"))   # it needs no TV
        self.ok("scenes", out="bedtime\nmovie\n")

    def test_a_scene_with_a_commands_name(self):
        path = self.scene("status", "tv on\n")
        self.ok("scenes", out="status\n", err=f"beam: the scene 'status' has the name of a beam command: 'beam status' "
                "runs the command instead (the bar's and the Mac app's scene buttons too), and beam web and the MCP server "
                f"hide it; rename it: mv {path} {path}-scene\n")

    def test_its_lines(self):
        # Comments, also after a space; not a # inside a word. The last line needs no newline
        self.scene("movie", "# Film night\n\n  # further in\ncast pause   # not this\n"
                            "cast https://example.com/v#t=10\n   \n  cast stop")
        self.assertEqual(self.runs("movie"), ["cast [box dlna 192.0.2.40] pause",
                                              "cast [box dlna 192.0.2.40] play https://example.com/v#t=10",
                                              "cast [box dlna 192.0.2.40] stop"])
        self.ok("movie", out=re.compile(r"\A> beam cast pause +\nout of cast\n> beam cast https://example\.com/v#t=10\n"
                                        r"out of cast\n> beam   cast stop\nout of cast\n\Z"),
                err="err of cast\n" * 3)

    def test_today_a_hash_in_quotes_ends_the_line(self):
        # Two faults of the bash beam's, which part A6 puts right: a # after a space is a comment
        # inside quotes too, and the quote that leaves open stops the scene with Python's words
        self.scene("movie", 'cast "a # b.mkv"\ncast pause\n')
        p = self.home.beam("movie")
        self.assertNotEqual(p.returncode, 0)
        self.assertIn(b"No closing quotation", p.stderr)
        self.assertEqual(self.home.ran(self.log), [])

    def test_quoted_words(self):
        self.scene("movie", "cast '/tmp/My Film.mkv' \"it's.mkv\"\n")
        p = self.home.beam("movie")
        self.assertEqual((p.returncode, p.stdout.decode()),
                         (0, "> beam cast '/tmp/My Film.mkv' \"it's.mkv\"\nout of cast\n"))
        self.assertEqual(self.home.ran(self.log), ["cast [box dlna 192.0.2.40] play /tmp/My Film.mkv it's.mkv"])

    def test_another_tv_for_a_line_or_for_all_of_it(self):
        self.scene("movie", "cast pause\n-t kitchen cast next\n--tv=box cast stop\n")
        box, kitchen = "cast [box dlna 192.0.2.40]", "cast [kitchen chromecast 192.0.2.45]"
        self.assertEqual(self.runs("movie"), [f"{box} pause", f"{kitchen} next", f"{box} stop"])
        self.assertEqual(self.runs("-t", "kitchen", "movie"), [f"{kitchen} pause", f"{kitchen} next", f"{box} stop"])

    def test_a_speaker_for_a_line_or_for_all_of_it(self):
        self.home.stub("cast", f'echo "$BEAM_SPEAKER $*" >> "{self.log}"')
        self.write(TVS + "BEAM_SONOS_arc=192.0.2.50\nBEAM_SONOS_den=192.0.2.51\n")
        self.scene("movie", "cast pause\n-s den cast next\n--speaker=arc cast stop\n")
        self.assertEqual(self.runs("movie"), [" pause", "den next", "arc stop"])
        self.assertEqual(self.runs("-s", "arc", "movie"), ["arc pause", "den next", "arc stop"])

    def test_a_line_that_fails_stops_it(self):
        self.scene("movie", "cast pause\ncast next\n")
        self.assertEqual(self.runs("movie", code=7), ["cast [box dlna 192.0.2.40] pause"])
        self.scene("typo", "pleh\ncast next\n")
        self.fails("typo", out="> beam pleh\n", err="beam: unknown command or scene 'pleh' (beam --help, beam scenes)\n")

    def test_a_scene_runs_another(self):
        self.scene("a", "b\ncast stop\n")
        self.scene("b", "cast pause\n")
        self.assertEqual(self.runs("a"), [f"cast [box dlna 192.0.2.40] {c}" for c in ("pause", "stop")])

    def test_a_scene_wins_over_a_tv_of_its_name(self):
        self.scene("kitchen", "cast pause\n")
        self.assertEqual(self.runs("kitchen"), ["cast [box dlna 192.0.2.40] pause"])
        self.assertEqual(self.runs("kitchen", "extra"), ["cast [box dlna 192.0.2.40] pause"])


class SceneOnATV(LGTestCase):
    part = "dispatch"

    def test_a_line_each(self):
        folder = self.home.config.parent / "scenes"
        folder.mkdir()
        (folder / "evening").write_text("vol 9\nmute\ntv off\n")
        self.ok("evening", out=re.compile(r"\A> beam vol 9\n(.*\n)*?> beam mute\n(.*\n)*?> beam tv off\n"))
        state = self.tv.state()
        self.assertEqual((state["volume"], state["muted"]), (9, True))
        self.lg.wait_for(self.off, what="the TV to turn off")


class Dispatch(RunsTestCase):
    def test_the_caster(self):
        box = "cast [box dlna 192.0.2.40]"
        for args, ran in ((("cast", "/tmp/a b.mkv"), "play /tmp/a b.mkv"),
                          (("cast", "--all", "--stdin"), "play --all --stdin"),
                          (("cast", "play", "--all", "--stdin"), "play --all --stdin"),
                          (("cast", "add", "x.mkv"), "add x.mkv"), (("cast", "./next"), "play ./next"),
                          (("cast", "status", "--json"), "status --json"), (("cast", "seek", "+30"), "seek +30"),
                          (("seek", "1:02:03"), "seek 1:02:03"), (("cast", "--help"), "--help"),
                          *(((("cast", c), c)) for c in ("pause", "resume", "toggle", "next", "prev", "jump", "restart",
                                                        "remove", "move", "clear", "stop", "quit", "resync"))):
            with self.subTest(args=args):
                self.assertEqual(self.runs(*args), [f"{box} {ran}"])
        self.assertEqual(self.runs("-t", "kitchen", "cast", "x.mkv"),
                         ["cast [kitchen chromecast 192.0.2.45] play x.mkv"])
        self.assertEqual(self.runs("kitchen", "cast", "pause"), ["cast [kitchen chromecast 192.0.2.45] pause"])
        self.runs("cast", "pause", code=3)   # its exit status is beam's

    def test_a_tv_on_hdmi_cec_cant_be_cast_to(self):
        self.fails("-t", "desk", "cast", "x.mkv", err="beam: desk is controlled over HDMI-CEC, which can't cast; cast to "
                                                      "another TV: beam -t <tv> cast ...\n")
        for args in (("--to", "box"), ("--to=box",), ("--all",)):   # the broadcast names its own
            with self.subTest(args=args):
                self.assertEqual(self.runs("-t", "desk", "cast", *args, "x.mkv"),
                                 [f"cast [desk cec auto] play {' '.join(args)} x.mkv"])

    @unittest.skipUnless(sys.platform.startswith("linux"), "beam screen needs Linux")
    def test_the_screen(self):
        for args in (("screen", "extend"), ("screen", "status", "--json"), ("screen",), ("headless", "on")):
            with self.subTest(args=args):
                want = args[1:] if args[0] == "screen" else args
                self.assertEqual([r.rstrip() for r in self.runs(*args)],
                                 [f"tv-screen [box dlna 192.0.2.40] {' '.join(want)}".rstrip()])

    def test_the_bars_caster(self):
        self.assertEqual(self.runs("gui"), ["omarchy-shell [box dlna 192.0.2.40] eyad.beam caster"])

    def test_the_configs_settings_reach_them(self):
        # What's in the config is in their environment (DLNA_PORT, CAST_*, TV_SCREEN_*), and what
        # was learned is under it
        self.home.stub("cast", f'echo "$DLNA_PORT $CAST_HWENC $TV_SCREEN_SCALE" > "{self.log}"')
        self.write(TVS + "DLNA_PORT=8799\nexport CAST_HWENC='vaapi'  # mine\n", "DLNA_PORT=1\nTV_SCREEN_SCALE=2\n")
        self.assertEqual(self.runs("cast", "pause"), ["8799 vaapi 2"])

    def test_whats_refused(self):
        for args, why in ((("pleh",), "unknown command or scene 'pleh' (beam --help, beam scenes)"),
                          (("living", "pleh"), "unknown command or scene 'pleh' (beam --help, beam scenes)"),
                          (("cast",), "usage: beam cast <file|dir|url>... | --library <id>...  or  beam cast "
                                      "pause|next|status|...  (beam cast --help)"),
                          (("seek",), "usage: beam seek <secs|H:MM:SS>"),
                          (("menu", "add"), "usage: beam menu [install|remove]"),
                          (("key", "up"), "box is set up for casting only (kind dlna): beam cast, vol, mute work; 'key' "
                                          "doesn't"),
                          (("devmode", "status"), "devmode is for LG webOS TVs only"),
                          (("-t", "kitchen", "key", "up"), "kitchen is a Google Cast device (kind chromecast): beam cast, "
                           "vol, mute, and beam tv play, pause, stop, youtube work; 'key' doesn't")):
            with self.subTest(args=args):
                self.fails(*args, err=f"beam: {why}\n")
        self.assertEqual(self.home.ran(self.log), [])

    def test_a_tv_thats_not_there(self):
        known = "known: box, kitchen, desk, living"
        for args, name in ((("-t", "garage", "cast", "pause"), "garage"), (("--tv=garage", "status"), "garage")):
            with self.subTest(args=args):
                self.fails(*args, code=2, err=f"beam: no TV called '{name}' ({known})\n")
        self.fails("-t", code=2, err="beam: -t needs a TV name\n")
        self.fails("-s", code=2, err="beam: -s needs a speaker name\n")

    def test_help(self):
        # Its words are beam --help's own matter (#158): every way to ask gives the same
        first = self.ok("--help", out=re.compile(r"\S")).stdout.decode()
        for args in ((), ("-h",), ("help",)):
            with self.subTest(args=args):
                self.ok(*args, out=first)


class Menu(BeamTestCase):
    """A block of beam's in Omarchy's menu file. Omarchy reads it from ~/.config, wherever
    XDG_CONFIG_HOME says."""

    part = "dispatch"
    BEGIN = "  // >>> beam-tv — managed by `beam menu`, do not edit between the markers\n"
    END = "  // <<< beam-tv\n"

    def setUp(self):
        super().setUp()
        self.file = self.home.root / ".config" / "omarchy" / "extensions" / "omarchy-menu.jsonc"

    def put(self, text):
        self.file.parent.mkdir(parents=True, exist_ok=True)
        self.file.write_text(text)

    def rows(self):
        return self.ok("menu", "print", out=re.compile(r"\A  \"tv\": ")).stdout.decode()

    def test_the_rows(self):
        text = self.rows()
        for line in text.splitlines():
            self.assertRegex(line, r'^  "tv[a-z.]*": \{.*\},$')   # one a line, for a jsonc file
        rows = json.loads("{" + text.rstrip().rstrip(",") + "}")
        self.assertEqual(list(rows), ["tv", "tv.remote", "tv.cast", "tv.on", "tv.off", "tv.screen", "tv.screen.extend",
                                      "tv.screen.mirror", "tv.screen.off", "tv.setup", "tv.devmode", "tv.firewall"])
        # What each one runs, word for word: the menu has only this to go by
        quiet = 'out=$(%s 2>&1) || notify-send -u critical TV "$(tail -n1 <<<"$out")"'
        term = "omarchy-launch-floating-terminal-with-presentation "
        self.assertEqual({k: v["action"] for k, v in rows.items() if "action" in v}, {
            "tv.remote": "omarchy-shell eyad.beam remote", "tv.cast": "omarchy-shell eyad.beam caster",
            "tv.on": quiet % "beam tv on", "tv.off": quiet % "beam tv off",
            "tv.screen.extend": quiet % "beam screen extend", "tv.screen.mirror": quiet % "beam screen mirror",
            "tv.screen.off": quiet % "beam screen off", "tv.setup": term + "beam setup",
            "tv.devmode": term + "beam devmode status", "tv.firewall": term + "beam firewall"})
        plugin = "[[ -f $HOME/.config/omarchy/plugins/eyad.beam/manifest.json ]]"
        self.assertEqual({k: v["when"] for k, v in rows.items() if "when" in v}, {
            "tv": "command -v beam >/dev/null", "tv.remote": plugin, "tv.cast": plugin,
            "tv.screen": "command -v sunshine >/dev/null",
            "tv.screen.off": "tv-screen status --json | jq -e .active >/dev/null",
            "tv.devmode": 'compgen -G "${XDG_CONFIG_HOME:-$HOME/.config}/beam/keys/*.lg-devmode-token" >/dev/null',
            "tv.firewall": "systemctl is-active -q ufw"})
        self.assertEqual(rows["tv.screen.extend"]["checked"],
                         "tv-screen status --json | jq -e '.active and .layout == \"extend\"' >/dev/null")
        self.assertEqual({k: v["label"] for k, v in rows.items()}["tv.firewall"], "Let the TV Through the Firewall")
        self.assertEqual(len({v["icon"] for v in rows.values()}), 11)   # an icon each; extend has its submenu's

    def test_in_and_out_again(self):
        mine = '{\n  // mine\n  "x": {"label": "X"},\n}\n'
        for before, after in ((None, "{\n}\n"), ("", "{\n}\n"), (mine, mine), (mine + "\n// the end\n}\n",) * 2):
            with self.subTest(before=before):
                if self.file.exists():
                    self.file.unlink()
                if before is not None:
                    self.put(before)
                block = self.BEGIN + self.rows() + self.END
                for _ in range(2):   # twice leaves one block
                    self.ok("menu", out="added a TV submenu to the Omarchy menu\n")
                    head, _, tail = after.rpartition("}")
                    self.assertEqual(self.file.read_text(), head + block + "}" + tail)
                self.ok("menu", "remove", out="removed the TV entries from the Omarchy menu\n")
                self.assertEqual(self.file.read_text(), after)
                self.ok("menu", "remove", out="the Omarchy menu has no TV entries\n")

    def test_the_block_from_before_the_rename(self):
        self.put('{\n  // >>> omarchy-tv-remote\n  "tv": {},\n  // <<< omarchy-tv-remote\n  "x": {},\n}\n')
        self.ok("menu", "install", out="added a TV submenu to the Omarchy menu\n")
        self.assertEqual(self.file.read_text(), '{\n  "x": {},\n' + self.BEGIN + self.rows() + self.END + "}\n")

    def test_a_file_it_cant_add_to(self):
        self.put('{\n  "x": {},\n')
        self.fails("menu", err=f"beam: {self.file} doesn't end with a closing }} — fix it, then try again\n")
        self.assertEqual(self.file.read_text(), '{\n  "x": {},\n')

    @unittest.skipIf(os.geteuid() == 0, "root can write a read-only file")
    def test_a_read_only_file(self):
        self.put("{\n}\n")
        self.file.chmod(0o444)
        self.fails("menu", err=f"beam: {self.file} isn't writable (managed by another tool?); add the rows from: "
                               "beam menu print\n")
        self.assertEqual(self.file.read_text(), "{\n}\n")

    def test_a_linked_file_keeps_its_link_and_its_mode(self):
        real = self.home.root / "dotfiles.jsonc"
        real.write_text("{\n}\n")
        real.chmod(0o640)
        self.file.parent.mkdir(parents=True)
        self.file.symlink_to(real)
        self.ok("menu", out="added a TV submenu to the Omarchy menu\n")
        self.assertTrue(self.file.is_symlink())
        self.assertIn(self.BEGIN, real.read_text())
        self.assertEqual(real.stat().st_mode & 0o777, 0o640)


class HandedBack(RunsTestCase):
    """Until beam-core has them, the bash beam does these, beam-core beside it or not."""

    hands_back = True

    def test_the_bash_beam_does_them(self):
        self.scene("movie", "cast pause\n-t kitchen cast next\n")
        for args in (("scenes",), ("movie",), ("pleh",), ("menu", "print"), ("menu", "install"),
                     ("menu", "add"), ("cast", "pause"), ("seek", "10"), ("gui",), ("--help",)):
            with self.subTest(args=args):
                self.same_both_ways(*args)


if __name__ == "__main__":
    unittest.main()
