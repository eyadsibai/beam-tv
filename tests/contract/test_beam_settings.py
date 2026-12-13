"""beam's settings commands: tvs, speakers, use, link and forget, and the move from the layout
before Beam. Part A1 of Go core phase 8 (#103), for part A2; see beam_harness.py.

test_config.py holds how the config and the learned file are read; this is what beam prints
about them, and what the commands that change them leave in the files. Who depends on it:
beam web and the MCP server read `beam tvs --json` (and the MCP server `beam speakers --json`)
before every call that names a TV, the Omarchy bar and beam web run `beam use`, and the shell
completions list the TVs and speakers.
"""
import fcntl
import os
import pathlib
import re
import subprocess
import sys
import time
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402  (it sets BEAM_NO_DISCOVERY for every tool)
from beam_harness import GO, BeamTestCase  # noqa: E402

CONFIG = '''# The TVs at home
BEAM_TV=living
BEAM_TV_living="lg 192.0.2.20 mac=aa:bb:cc:dd:ee:ff sonos=arc"   # the big one

export BEAM_TV_bedroom="androidtv 192.0.2.30 cast=abc-1"
BEAM_TV_bed2='samsung 192.0.2.31'
#BEAM_TV_attic="lg 192.0.2.99"
BEAM_SONOS_arc=192.0.2.40
BEAM_SPEAKER_den="heos 192.0.2.41 pid=5"
DLNA_PORT=8765
'''
TVS = ("* living         lg         192.0.2.20       mac=aa:bb:cc:dd:ee:ff  sonos=arc\n"
       "  bedroom        androidtv  192.0.2.30       cast=abc-1\n"
       "  bed2           samsung    192.0.2.31\n")
TVS_JSON = ('[{"name": "living", "mac": "aa:bb:cc:dd:ee:ff", "sonos": "arc", "kind": "lg", "host": "192.0.2.20", '
            '"current": true}, {"name": "bedroom", "cast": "abc-1", "kind": "androidtv", "host": "192.0.2.30", '
            '"current": false}, {"name": "bed2", "kind": "samsung", "host": "192.0.2.31", "current": false}]\n')
SPEAKERS = "  arc            sonos      192.0.2.40\n  den            heos       192.0.2.41\n"
SPEAKERS_JSON = ('[{"name": "arc", "kind": "sonos", "host": "192.0.2.40"}, '
                 '{"name": "den", "pid": "5", "kind": "heos", "host": "192.0.2.41"}]\n')
KNOWN = "known: living, bedroom, bed2"


class SettingsTestCase(BeamTestCase):
    part = "settings"

    def setUp(self):
        super().setUp()
        self.conf_path = self.home.config   # what messages name: the config, never what it links to


class Lists(SettingsTestCase):
    def test_the_tvs_and_the_speakers(self):
        self.write(CONFIG)
        self.ok("tvs", out=TVS)
        self.ok("tvs", "--json", out=TVS_JSON)
        self.ok("speakers", out=SPEAKERS)
        self.ok("speakers", "--json", out=SPEAKERS_JSON)
        self.assertEqual(self.conf(), CONFIG)   # only read

    def test_a_tv_picked_for_the_command_is_the_current_one(self):
        self.write(CONFIG)
        bed2 = TVS.replace("* living", "  living").replace("  bed2", "* bed2")
        for args, env in ((("-t", "bed2", "tvs"), {}), (("--tv=bed2", "tvs"), {}), (("--tv", "samsung", "tvs"), {}),
                          (("tvs",), {"BEAM_TV": "bed2"}), (("-t", "bed2", "tvs"), {"BEAM_TV": "bedroom"})):
            with self.subTest(args=args, env=env):
                self.ok(*args, env=env, out=bed2)

    def test_a_current_tv_thats_gone_marks_none(self):
        # beam mcp and beam web check a name against this list, so it answers whatever BEAM_TV says
        none = TVS.replace("* living", "  living")
        self.write(CONFIG.replace("BEAM_TV=living", "BEAM_TV=garage"))
        self.ok("tvs", out=none)
        self.ok("tvs", "--json", out=TVS_JSON.replace("true", "false"))
        self.ok("speakers", "--json", out=SPEAKERS_JSON)
        self.write(CONFIG)
        self.ok("-t", "garage", "tvs", out=none)
        self.ok("-t", "bed", "tvs", out=none)    # the start of two names

    def test_nothing_set_up(self):
        for text in ("", None):
            with self.subTest(config=text):
                if text is None:
                    self.home.config.unlink()
                else:
                    self.write(text)
                self.ok("tvs", out="")
                self.ok("tvs", "--json", out="[]\n")
                self.ok("speakers", out="\n")   # one empty line
                self.ok("speakers", "--json", out="[]\n")

    def test_the_order_of_a_tvs_fields(self):
        self.write('BEAM_TV_living="lg 192.0.2.20 cast=abc-1 speaker=den sonos=arc mac=aa:bb:cc:dd:ee:ff"\n'
                   'BEAM_TV_odd=""\n')
        self.ok("tvs", out="* living         lg         192.0.2.20       mac=aa:bb:cc:dd:ee:ff  sonos=arc  speaker=den  cast=abc-1\n"
                           "  odd            ?\n")

    def test_json_is_ascii(self):
        self.write('BEAM_TV_living="lg télé.example"\n')
        self.ok("tvs", "--json", out='[{"name": "living", "kind": "lg", "host": "t\\u00e9l\\u00e9.example", "current": true}]\n')

    def test_anything_after_them_is_refused(self):
        self.write(CONFIG)
        for args in (("tvs", "--yaml"), ("tvs", "--json", "living"), ("speakers", "arc")):
            with self.subTest(args=args):
                self.fails(*args, code=2, err=re.compile(r"\S"))

    def test_a_config_that_isnt_text_is_said(self):
        self.home.config.write_bytes(b"BEAM_TV=\xff\n")
        # The bash beam says what Python does, without its first quote; beam-core, which file it is
        # and where in it (docs/go-redesign.md, "The settings and the log")
        why = (f"can't read {self.conf_path}: it isn't UTF-8 text (byte 0xff on line 1)" if GO else
               "utf-8' codec can't decode byte 0xff in position 8: invalid start byte")
        for args in (("tvs",), ("tvs", "--json"), ("speakers", "--json")):
            with self.subTest(args=args):
                self.fails(*args, code=2, err=f"beam: {why}\n")

    def test_what_was_learned_is_under_the_config(self):
        self.write('BEAM_TV_living="lg 192.0.2.20"\n',
                   'BEAM_TV_living="lg 192.0.2.77 mac=aa:bb:cc:dd:ee:ff"\nBEAM_TV_den="dlna 192.0.2.50"\nBEAM_TV=den\n')
        self.ok("tvs", out="  living         lg         192.0.2.20       mac=aa:bb:cc:dd:ee:ff\n"
                           "* den            dlna       192.0.2.50\n")


class Use(SettingsTestCase):
    def test_it_changes_one_line_and_keeps_the_rest(self):
        self.write(CONFIG)
        self.home.config.chmod(0o640)
        self.ok("use", "bedroom", out="commands now go to bedroom\n")
        self.assertEqual(self.conf(), CONFIG.replace("BEAM_TV=living\n", "BEAM_TV=bedroom\n"))
        self.assertEqual(self.home.config.stat().st_mode & 0o777, 0o640)
        self.assertEqual([f.name for f in self.home.config.parent.iterdir()], ["config"])   # no half-written file left
        self.assertFalse(self.home.learned.exists())
        self.assertIn("* bedroom", self.home.beam("tvs").stdout.decode())

    def test_the_start_of_a_name_or_the_name_as_people_write_it(self):
        self.write(CONFIG.replace("BEAM_TV_bed2", "BEAM_TV_living_room"))
        for word, name in (("bedr", "bedroom"), ("Living Room", "living_room"), ("living", "living"),
                           ("LIVING_R", "living_room")):
            with self.subTest(word=word):
                self.ok("use", word, out=f"commands now go to {name}\n")
                self.assertIn(f"\nBEAM_TV={name}\n", self.conf())
        self.write('BEAM_TV_the_television_in_the_lo="lg 192.0.2.20"\n')   # setup cuts a name at 24 letters
        self.ok("use", "The television in the lobby", out="commands now go to the_television_in_the_lo\n")

    def test_a_name_that_isnt_there(self):
        self.write(CONFIG)
        for word, why in (("garage", KNOWN), ("samsung", KNOWN), ("be", "several match: bedroom, bed2"),
                          ("", KNOWN)):
            with self.subTest(word=word):
                self.fails("use", word, code=2, err=f"beam: no TV called {word!r} ({why})\n")
        self.assertEqual(self.conf(), CONFIG)
        self.write("")
        self.fails("use", "living", code=2, err="beam: no TV called 'living' (known: none yet; run: beam setup)\n")

    def test_usage(self):
        self.write(CONFIG)
        for args in (("use",), ("use", "living", "bedroom")):
            with self.subTest(args=args):
                self.fails(*args, err="beam: usage: beam use <tv>   (see: beam tvs)\n")
        self.assertEqual(self.conf(), CONFIG)

    def test_it_puts_right_a_current_tv_thats_gone(self):
        # Every other command stops with a current TV that's gone
        broken = CONFIG.replace("BEAM_TV=living", "BEAM_TV=garage")
        self.write(broken)
        self.ok("use", "bed2", out="commands now go to bed2\n")
        self.assertEqual(self.conf(), CONFIG.replace("BEAM_TV=living", "BEAM_TV=bed2"))
        self.ok("-t", "garage", "use", "living", out="commands now go to living\n")
        self.assertEqual(self.conf(), CONFIG)
        self.ok("use", "living", env={"BEAM_TV": "garage"}, out="commands now go to living\n")

    def test_a_setting_written_twice_or_commented_out(self):
        tvs = 'BEAM_TV_a="lg 192.0.2.20"\nBEAM_TV_b="lg 192.0.2.21"\n'
        for before, after in (("BEAM_TV=a\nX=1\n  export BEAM_TV=a\n", "BEAM_TV=b\nX=1\n"),   # every one counts
                              ("# BEAM_TV=a\nX=1\n", "BEAM_TV=b\nX=1\n"),        # an example: used in its place
                              ("# BEAM_TV=x\nBEAM_TV=a\n", "# BEAM_TV=x\nBEAM_TV=b\n"),
                              ("X=1", "X=1\nBEAM_TV=b\n")):                      # no line of it: the last one
            with self.subTest(before=before):
                tail = "" if not before.endswith("\n") else tvs
                self.write((tvs if not tail else "") + before + tail)
                self.ok("use", "b", out="commands now go to b\n")
                want = tvs + after if not tail else after + tvs
                self.assertEqual(self.conf(), want)

    def test_a_linked_config_is_written_through(self):
        real = self.home.root / "dotfiles"
        real.write_text(CONFIG)
        self.home.config.symlink_to(real)
        self.ok("use", "bed2", out="commands now go to bed2\n")
        self.assertTrue(self.home.config.is_symlink())
        self.assertEqual(real.read_text(), CONFIG.replace("BEAM_TV=living", "BEAM_TV=bed2"))

    def test_without_a_config_it_makes_one(self):
        self.home.learned.parent.mkdir(parents=True)
        self.home.learned.write_text('BEAM_TV_den="dlna 192.0.2.50"\n')
        self.ok("use", "den", out="commands now go to den\n")
        self.assertEqual(self.conf(), "BEAM_TV=den\n")
        self.assertEqual(self.home.config.stat().st_mode & 0o777, 0o644)

    def test_a_read_only_config_learns_beside_it(self):
        text = CONFIG.replace("BEAM_TV=living\n", "")
        real = self.read_only(text)
        self.ok("use", "bed2", out="commands now go to bed2\n")
        self.assertEqual(real.read_text(), text)
        self.assertEqual(self.home.learned.read_text(), "BEAM_TV=bed2\n")
        self.assertIn("* bed2", self.home.beam("tvs").stdout.decode())

    def test_a_read_only_config_that_names_the_current_tv(self):
        real = self.read_only(CONFIG)
        self.fails("use", "bed2", code=2, err=f"beam: your config ({self.conf_path}) is read-only (e.g. managed by "
                                              "home-manager) and sets this; edit it there\n")
        self.assertEqual(real.read_text(), CONFIG)
        self.assertFalse(self.home.learned.exists())

    @unittest.skipIf(os.geteuid() == 0, "root can read any file")
    def test_a_config_that_cant_be_read_is_never_overwritten(self):
        self.write(CONFIG)
        self.home.config.chmod(0o200)
        p = self.home.beam("use", "bed2")
        self.assertNotEqual(p.returncode, 0)
        self.home.config.chmod(0o600)
        self.assertEqual(self.conf(), CONFIG)

    def test_one_change_at_a_time(self):
        # The lock every Beam program takes around a change: settings.lock in the state folder,
        # flock. The bar, beam web and the tools change settings on their own
        self.write(CONFIG)
        self.home.state.mkdir(parents=True)
        with open(self.home.state / "settings.lock", "a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            p = subprocess.Popen(self.home.argv("use", "bed2"), env=self.home.environ(), cwd=self.home.root,
                                 stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
            harness.reap_on_exit(p)
            try:
                with self.assertRaises(subprocess.TimeoutExpired):
                    p.wait(3)
                self.assertEqual(self.conf(), CONFIG)
                fcntl.flock(lock, fcntl.LOCK_UN)
                out, err = p.communicate(timeout=30)
            finally:
                harness.stop_group(p)
        self.assertEqual((p.returncode, out, err), (0, b"commands now go to bed2\n", b""))
        self.assertEqual(self.conf(), CONFIG.replace("BEAM_TV=living", "BEAM_TV=bed2"))

    def test_changes_side_by_side_all_land(self):
        self.write(CONFIG)
        runs = [("use", "bedroom"), ("-t", "bed2", "link", "den"), ("-t", "living", "link", "none"),
                ("logs", "--debug-on")]
        procs = []
        for args in runs:
            p = subprocess.Popen(self.home.argv(*args), env=self.home.environ(), cwd=self.home.root,
                                 stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, start_new_session=True)
            harness.reap_on_exit(p)
            procs.append(p)
        for args, p in zip(runs, procs, strict=True):
            _, err = p.communicate(timeout=60)
            harness.forget(p)
            self.assertEqual((p.returncode, err), (0, b""), args)
        text = self.conf()
        for line in ("BEAM_TV=bedroom", "BEAM_TV_bed2='samsung 192.0.2.31 speaker=den'",
                     "BEAM_TV_living='lg 192.0.2.20 mac=aa:bb:cc:dd:ee:ff'", "BEAM_LOG_DEBUG=1", "DLNA_PORT=8765"):
            self.assertIn(f"\n{line}\n", text)


class Link(SettingsTestCase):
    def living(self, fields):
        """CONFIG with living's line rewritten as Beam writes it: its fields, quoted once."""
        line = 'BEAM_TV_living="lg 192.0.2.20 mac=aa:bb:cc:dd:ee:ff sonos=arc"   # the big one'
        self.assertIn(line, CONFIG)
        return CONFIG.replace(line, f"BEAM_TV_living='lg 192.0.2.20 mac=aa:bb:cc:dd:ee:ff{fields}'")

    def test_a_speaker_of_either_spelling_or_none(self):
        # A Sonos is written sonos=, as always, the others speaker=; a new link replaces both
        self.write(CONFIG)
        for word, fields in (("den", " speaker=den"), ("arc", " sonos=arc"), ("de", " speaker=den"), ("none", ""),
                             ("Arc", " sonos=arc"), ("-", ""), ("", "")):
            with self.subTest(word=word):
                self.ok("link", word, out="")
                self.assertEqual(self.conf(), self.living(fields))

    def test_the_tv_is_the_current_one_or_the_one_named(self):
        self.write(CONFIG)
        self.ok("-t", "bedr", "link", "den", out="")
        self.assertEqual(self.conf(), CONFIG.replace('export BEAM_TV_bedroom="androidtv 192.0.2.30 cast=abc-1"',
                                                     "BEAM_TV_bedroom='androidtv 192.0.2.30 cast=abc-1 speaker=den'"))
        self.ok("link", "arc", env={"BEAM_TV": "bed2"}, out="")
        self.assertIn("\nBEAM_TV_bed2='samsung 192.0.2.31 sonos=arc'\n", self.conf())

    def test_whats_refused(self):
        self.write(CONFIG)
        self.fails("link", "attic", code=2, err="beam: no speaker called 'attic' (known: arc, den)\n")
        self.fails("-t", "garage", "link", "den", code=2, err=f"beam: no TV called 'garage' ({KNOWN})\n")
        for args in (("link",), ("link", "den", "arc")):
            with self.subTest(args=args):
                self.fails(*args, err="beam: usage: beam link <speaker|none>   (see: beam speakers)\n")
        self.assertEqual(self.conf(), CONFIG)
        self.write("BEAM_SONOS_arc=192.0.2.40\n")
        self.fails("link", "arc", err="beam: no TV set up yet; run: beam setup\n")

    def test_a_read_only_config(self):
        text = CONFIG.replace(" sonos=arc", "")
        real = self.read_only(text)
        self.ok("link", "den", out="")   # the config says nothing of a speaker: it's learned
        self.assertEqual(self.home.learned.read_text(),
                         "BEAM_TV_living='lg 192.0.2.20 mac=aa:bb:cc:dd:ee:ff speaker=den'\n")
        self.assertIn("speaker=den", self.home.beam("tvs").stdout.decode())
        self.assertEqual(real.read_text(), text)

    def test_a_read_only_config_with_a_link_of_its_own(self):
        real = self.read_only(CONFIG)
        for word in ("den", "none"):
            with self.subTest(word=word):
                self.fails("link", word, code=2,
                           err=f"beam: your config ({self.conf_path}) is read-only (e.g. managed by home-manager) and "
                               "links living to arc; edit it there\n")
        self.assertEqual(real.read_text(), CONFIG)
        self.assertFalse(self.home.learned.exists())


class Forget(SettingsTestCase):
    def setUp(self):
        super().setUp()
        self.home.keys.mkdir()
        # living_room's, a TV whose name only starts like living's, never go
        for name in ("living.lg-client-key", "living.lg-devmode-token", "bedroom.androidtv-cert.pem",
                     "bed2.samsung-token", "living_room.lg-client-key"):
            (self.home.keys / name).write_text("secret")

    def key_files(self):
        return sorted(f.name for f in self.home.keys.iterdir())

    def test_its_line_and_its_keys_go(self):
        self.write(CONFIG)
        self.ok("forget", "bedr", out="forgot bedroom\n")
        self.assertEqual(self.conf(), CONFIG.replace('export BEAM_TV_bedroom="androidtv 192.0.2.30 cast=abc-1"\n', ""))
        self.assertEqual(self.key_files(), ["bed2.samsung-token", "living.lg-client-key", "living.lg-devmode-token",
                                            "living_room.lg-client-key"])

    def test_forgetting_the_current_one_moves_on_and_the_last_leaves_none(self):
        self.write(CONFIG)
        self.ok("forget", "living", out="forgot living\n")
        self.assertIn("BEAM_TV=bedroom\n", self.conf())
        self.ok("forget", "bedroom", out="forgot bedroom\n")
        self.assertIn("BEAM_TV=bed2\n", self.conf())
        self.ok("forget", "bed2", out="forgot bed2\n")
        self.assertEqual(self.conf(), '# The TVs at home\n\n#BEAM_TV_attic="lg 192.0.2.99"\nBEAM_SONOS_arc=192.0.2.40\n'
                                      'BEAM_SPEAKER_den="heos 192.0.2.41 pid=5"\nDLNA_PORT=8765\n')
        self.assertEqual(self.key_files(), ["living_room.lg-client-key"])
        self.ok("tvs", "--json", out="[]\n")

    def test_whats_refused_changes_nothing(self):
        self.write(CONFIG)
        before = self.key_files()
        for word, why in (("garage", KNOWN), ("be", "several match: bedroom, bed2"), ("lg", KNOWN)):
            with self.subTest(word=word):
                self.fails("forget", word, code=2, err=f"beam: no TV called {word!r} ({why})\n")
        for args in (("forget",), ("forget", "living", "bed2")):
            with self.subTest(args=args):
                self.fails(*args, err="beam: usage: beam forget <tv>\n")
        self.assertEqual((self.conf(), self.key_files()), (CONFIG, before))

    def test_a_current_tv_thats_gone_doesnt_stop_it(self):
        self.write(CONFIG.replace("BEAM_TV=living", "BEAM_TV=garage"))
        self.ok("forget", "bed2", out="forgot bed2\n")
        self.assertIn("\nBEAM_TV=garage\n", self.conf())   # nothing but the TV asked for changed

    def test_a_read_only_config_keeps_the_keys_too(self):
        before = self.key_files()
        real = self.read_only(CONFIG, 'BEAM_TV_den="dlna 192.0.2.50"\n')
        for tv in ("living", "bedroom"):   # the current one, and another
            self.fails("forget", tv, code=2, err=f"beam: your config ({self.conf_path}) is read-only (e.g. managed "
                                                 "by home-manager) and sets this; edit it there\n")
        self.assertEqual((real.read_text(), self.key_files()), (CONFIG, before))
        self.ok("forget", "den", out="forgot den\n")   # what was learned can go
        self.assertEqual(self.home.learned.read_text(), "\n")

    def test_a_learned_tv_a_read_only_config_makes_the_current_one(self):
        learned = "BEAM_TV_living='lg 192.0.2.20'\n"
        self.read_only("BEAM_TV=living\n", learned)
        self.fails("forget", "living", code=2, err=f"beam: your config ({self.conf_path}) is read-only (e.g. managed "
                                                   "by home-manager) and sets this; edit it there\n")
        self.assertEqual(self.home.learned.read_text(), learned)
        self.assertIn("living.lg-client-key", self.key_files())


class OldLayout(SettingsTestCase):
    """~/.config/media, lgtv and samsungtv, from before Beam: copied over once, by the first
    command that reads the settings."""

    def old(self, path, text):
        f = self.home.config.parent.parent / path
        f.parent.mkdir(parents=True, exist_ok=True)
        f.write_text(text)
        return f

    def said(self):
        return (f"beam: settings are now in {self.home.config.parent}; the old ~/.config/media, lgtv and samsungtv "
                "folders aren't used any more\n")

    def test_the_first_command_brings_it_over_once(self):
        self.old("media/config", "# living room\nMEDIA_TV=lg\nMEDIA_SONOS=192.0.2.40\nTV_SCREEN_SCALE=1\n")
        self.old("media/scenes/movie", "tv on\n")
        self.old("lgtv/config.json", '{"host": "192.0.2.20", "mac": "aa:bb:cc:dd:ee:ff"}')
        key = self.old("lgtv/client-key", "KEY")
        listed = ("* lg             lg         192.0.2.20       mac=aa:bb:cc:dd:ee:ff  sonos=sonos\n")
        self.ok("tvs", out=listed, err=self.said())
        self.ok("tvs", out=listed)               # once, and said once
        self.ok("speakers", "--json", out='[{"name": "sonos", "kind": "sonos", "host": "192.0.2.40"}]\n')
        self.assertEqual(self.conf(), "# living room\nTV_SCREEN_SCALE=1\nBEAM_TV=lg\n"
                                      "BEAM_TV_lg='lg 192.0.2.20 mac=aa:bb:cc:dd:ee:ff sonos=sonos'\n"
                                      "BEAM_SONOS_sonos=192.0.2.40\n")
        new = self.home.keys / "lg.lg-client-key"
        self.assertEqual((new.read_text(), new.stat().st_mode & 0o777), ("KEY", 0o600))
        self.assertEqual((self.home.config.parent / "scenes" / "movie").read_text(), "tv on\n")
        self.assertEqual(key.read_text(), "KEY")   # copied, not moved

    def test_a_config_already_there_is_only_filled_in(self):
        self.old("media/config", "MEDIA_SONOS=192.0.2.40\nMEDIA_VIDEO_DIRS=/videos\n")
        self.old("media/scenes/movie", "tv on\n")
        self.old("lgtv/config.json", '{"host": "192.0.2.99"}')
        self.old("lgtv/client-key", "KEY")
        self.old("beam/scenes/mine", "tv off\n")
        self.write('BEAM_TV_den="lg 192.0.2.20"\n')
        self.ok("tvs", out="* den            lg         192.0.2.20\n", err=re.compile(r"^beam: settings are now in .*\n$"))
        self.assertEqual(self.conf(), 'BEAM_TV_den="lg 192.0.2.20"\n')
        self.assertEqual((self.home.keys / "den.lg-client-key").read_text(), "KEY")   # its TV is den now
        self.assertEqual(self.home.learned.read_text(), "BEAM_SONOS_sonos=192.0.2.40\nBEAM_VIDEO_DIRS=/videos\n")
        self.assertEqual([f.name for f in (self.home.config.parent / "scenes").iterdir()], ["mine"])   # none brought over

    def test_a_speaker_and_folders_already_set_up_stay(self):
        self.old("media/config", "MEDIA_SONOS=192.0.2.40\nMEDIA_VIDEO_DIRS=/videos\n")
        text = 'BEAM_TV_den="lg 192.0.2.20 sonos=arc"\nBEAM_SONOS_arc=192.0.2.40\nBEAM_VIDEO_DIRS=/films\n'
        self.write(text)
        self.ok("speakers", out="  arc            sonos      192.0.2.40\n", err=self.said())   # not twice
        self.assertEqual(self.conf(), text)
        self.assertFalse(self.home.learned.exists())

    def test_the_keys_come_as_they_are(self):
        self.old("media/config", "MEDIA_VIDEO_DIRS='/videos:/mnt/my films'\n")
        self.old("lgtv/config.json", '{"host": "192.0.2.20"}')
        self.old("lgtv/devmode-token", "TOK\n")
        month_ago = int(time.time()) - 30 * 86400   # when the TV last took this key: copying isn't taking
        os.utime(self.old("lgtv/client-key", "KEY"), (month_ago, month_ago))
        (self.home.config.parent.parent / "media" / "scenes").mkdir()
        (self.home.config.parent.parent / "media" / "scenes" / "movie").symlink_to("/dotfiles/movie")
        self.home.config.parent.rmdir()
        self.ok("tvs", out="* lg             lg         192.0.2.20\n", err=self.said())
        self.assertEqual(self.conf(), "BEAM_TV=lg\nBEAM_TV_lg='lg 192.0.2.20'\nBEAM_VIDEO_DIRS='/videos:/mnt/my films'\n")
        self.assertEqual(self.home.config.parent.stat().st_mode & 0o777, 0o700)
        token = self.home.keys / "lg.lg-devmode-token"
        self.assertEqual((token.read_text(), token.stat().st_mode & 0o777), ("TOK\n", 0o600))
        self.assertEqual(int((self.home.keys / "lg.lg-client-key").stat().st_mtime), month_ago)
        self.assertEqual(os.readlink(self.home.config.parent / "scenes" / "movie"), "/dotfiles/movie")   # a link stays one

    def test_a_samsung_tv_and_its_token(self):
        self.old("media/config", "MEDIA_TV=samsung\n")
        self.old("samsungtv/config.json", '{"host": "192.0.2.21", "mac": "aa:bb:cc:dd:ee:ff"}')
        self.old("samsungtv/token", "TOKEN")
        self.old("lgtv/config.json", '{"host": "192.0.2.20"}')   # an LG TV from before it
        self.old("lgtv/client-key", "KEY")
        self.ok("tvs", out="* samsung        samsung    192.0.2.21       mac=aa:bb:cc:dd:ee:ff\n", err=self.said())
        self.assertEqual([f.name for f in self.home.keys.iterdir()], ["samsung.samsung-token"])
        token = self.home.keys / "samsung.samsung-token"
        self.assertEqual((token.read_text(), token.stat().st_mode & 0o777), ("TOKEN", 0o600))

    def test_a_dlna_tv(self):
        self.old("media/config", "MEDIA_TV=dlna\nCAST_HOST=192.0.2.50\n")
        self.ok("tvs", out="* tv             dlna       192.0.2.50\n", err=self.said())
        self.assertEqual(self.conf(), "BEAM_TV=tv\nBEAM_TV_tv='dlna 192.0.2.50'\n")

    def test_a_managed_config_is_left_and_keeps_working(self):
        # home-manager's: a link to a file nobody can write. What it says is learned instead
        if os.geteuid() == 0:
            self.skipTest("root can write a read-only file")
        real = self.home.root / "managed"
        text = "MEDIA_SONOS=192.0.2.40\nTV_SCREEN_SCALE=1\n"
        real.write_text(text)
        real.chmod(0o444)
        link = self.old("media/config", "")
        link.unlink()
        link.symlink_to(real)
        self.old("lgtv/config.json", '{"host": "192.0.2.20"}')
        self.ok("tvs", out="* lg             lg         192.0.2.20       sonos=sonos\n",
                err=f"beam: {link} is managed by another tool; move it to {self.home.config} there\n"
                    f"      (see `beam tvs` and {self.home.learned} for the new lines)\n" + self.said())
        self.assertEqual(self.home.learned.read_text(), "BEAM_TV=lg\nBEAM_TV_lg='lg 192.0.2.20 sonos=sonos'\n"
                                                        "BEAM_SONOS_sonos=192.0.2.40\nTV_SCREEN_SCALE=1\n")
        self.assertFalse(self.home.config.exists())
        self.assertEqual(real.read_text(), text)


class InTheLog(SettingsTestCase):
    """The line each command leaves in beam's log (beam logs)."""

    def lines(self):
        stamp = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}\+0000 (\S+ \S+) \[\d+\] (.*)$")
        out = []
        for line in self.home.ran(self.home.log):
            m = stamp.match(line)
            self.assertTrue(m, line)
            out.append(f"{m.group(1)} {re.sub(r' in [0-9]+[.][0-9]{2}s', ' in T', m.group(2))}")
        return out

    def test_a_change_gets_a_line_a_list_none(self):
        self.write(CONFIG)
        for args in (("tvs",), ("speakers", "--json"), ("use", "bed2"), ("link", "den"), ("forget", "bedroom")):
            self.home.beam(*args)
        self.assertEqual(self.lines(), ["beam INFO use: exit 0 in T", "beam INFO link: exit 0 in T",
                                        "beam INFO forget: exit 0 in T"])
        self.assertEqual((self.home.state.stat().st_mode & 0o777, self.home.log.stat().st_mode & 0o777), (0o700, 0o600))

    def test_with_debug_on_it_names_the_tv(self):
        self.write(CONFIG)
        self.home.beam("link", "den", env={"BEAM_DEBUG": "1"})
        self.assertEqual(self.lines(), ["beam INFO link: exit 0 in T (tv living, lg)"])

    def test_a_refusal_says_why_without_the_word_given(self):
        self.write(CONFIG)
        self.home.beam("use", "garage")
        self.home.beam("use")
        self.assertEqual(self.lines(), ["beam ERROR use: exit 2 in T: no TV called '…'" + (f" ({KNOWN})" if not GO else ""),
                                        "beam ERROR use: exit 1 in T: usage: beam use <tv>   (see: beam tvs)"])


class Completions(SettingsTestCase):
    """beam --complete, which the shells' completions run at each Tab: the lists from the settings'
    text."""

    def test_the_config_isnt_run(self):
        ran = self.home.root / "ran"
        self.write(f'touch "{ran}"\necho "* fake  lg"\nBEAM_TV=den\nBEAM_TV_den="lg 192.0.2.20"\nBEAM_TV_kit="samsung 192.0.2.21"\n'
                   'BEAM_SONOS_arc=192.0.2.40\nread -r answer\n')
        self.ok("--complete", "tvs", out="* den            lg         192.0.2.20\n  kit            samsung    192.0.2.21\n")
        self.ok("-t", "ki", "--complete", "tvs", out=re.compile(r"\A  den .*\n\* kit "))
        self.ok("-t", "gone", "--complete", "tvs", out=re.compile(r"\A  den .*\n  kit "))
        self.ok("--complete", "speakers", out="  arc            sonos      192.0.2.40\n")
        self.assertFalse(ran.exists())
        self.assertFalse(self.home.log.exists())


class HandedBack(SettingsTestCase):
    """Until beam-core has them, the bash beam does these, beam-core beside it or not."""

    hands_back = True

    def test_the_bash_beam_does_them(self):
        self.write(CONFIG)
        for args in (("tvs",), ("tvs", "--json"), ("speakers",), ("speakers", "--json"), ("tvs", "--yaml"),
                     ("use", "living"), ("use", "garage"), ("use",), ("link", "arc"), ("link", "attic"),
                     ("forget", "garage"), ("living", "tvs"), ("-t", "bed2", "link", "none")):
            with self.subTest(args=args):
                self.same_both_ways(*args)

    def test_a_change_made_through_it_is_the_same(self):
        left = []
        for impl in ("go", "python"):
            self.write(CONFIG)
            self.assertEqual(self.home.beam("forget", "living", impl=impl).returncode, 0)
            left.append(self.conf())
        self.assertEqual(left[0], left[1])
        self.assertIn("BEAM_TV=bedroom\n", left[0])


if __name__ == "__main__":
    unittest.main()
