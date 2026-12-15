"""beam's settings and log commands in beam-core, where it and the bash beam (with
tvcommon.py) are both there: until the bash beam is gone, both change the same files, so they
must write the same bytes and wait for each other; and what beam-core does on purpose that
they didn't (docs/go-redesign.md, "The settings and the log"). Go core phase 8, part A2 (#103).
What both do alike is test_beam_settings.py's and core/internal/contract/logs's.
"""
import os
import pathlib
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402  (it sets BEAM_NO_DISCOVERY for every tool)
from beam_harness import GO, BeamTestCase  # noqa: E402
from test_beam_settings import CONFIG  # noqa: E402

# Configs people write, not only Beam: aliases, quotes, export, a name= of its own, the same key
# twice, a TV with no address or kind, a comment after a value, text past ASCII
CONFIGS = {
    "the usual": CONFIG,
    "aliases and case": 'BEAM_TV_a="webOS tv.lan"\nBEAM_TV_b="TIZEN 192.0.2.31"\nBEAM_TV_c="hdmi"\nBEAM_TV=webos\n',
    "other fields": "BEAM_TV_a='lg 192.0.2.20 name=odd current=x zz=1 mac= cast=c-1 speaker=s sonos=t'\n",
    "twice": 'BEAM_TV_a="lg 192.0.2.20"\nBEAM_TV_b="lg 192.0.2.21"\nBEAM_TV_a="samsung 192.0.2.22"\n  export BEAM_TV=b\n',
    "nothing to say": 'BEAM_TV_a=""\nBEAM_TV_B="lg 192.0.2.20"\nBEAM_SPEAKER_x=""\nBEAM_SONOS_y=""\n',
    "text": 'BEAM_TV_a="lg télé.example x=\\"q\\" y=\\\\z"   # a note\nBEAM_SONOS_s="é ü"\nBEAM_SPEAKER_s="YAMAHA 192.0.2.41 zone=zone2"\n',
    "variables": 'ROOM=den\nBEAM_TV_a="lg $ROOM.lan"\nBEAM_TV_b="lg ${HOME}x"\nBEAM_TV=a\nBEAM_SONOS_s=$ROOM\n',
}


@unittest.skipUnless(GO, "compares the Go beam with the bash beam (BEAM_IMPL=go)")
class GoTestCase(BeamTestCase):
    part = "settings"
    runs_bash = True

    def both(self, *args, env=None):
        """What beam-core, then the bash beam, makes of beam <args>: (exit, out, err, the config,
        what's learned), from the same files."""
        def files():
            return [f.read_bytes() if f.exists() else None for f in (self.home.config, self.home.learned)]
        before, out = files(), []
        for impl in ("go", "python"):
            for f, was in zip((self.home.config, self.home.learned), before, strict=True):
                if was is None:
                    f.unlink(missing_ok=True)
                else:
                    f.write_bytes(was)
            self.home.bash_log.unlink(missing_ok=True)
            p = self.home.beam(*args, env=env, impl=impl)
            self.assertEqual(bool(self.home.ran(self.home.bash_log)), impl == "python", f"{args}: who did it")
            out.append((p.returncode, p.stdout, p.stderr, *files()))
        return out


class SameBytes(GoTestCase):
    """The bar, beam web, the MCP server and the Mac app read these."""

    def test_the_lists(self):
        for name, text in CONFIGS.items():
            self.write(text)
            for args in (("tvs",), ("tvs", "--json"), ("speakers",), ("speakers", "--json"), ("-t", "b", "tvs", "--json")):
                with self.subTest(config=name, args=args):
                    go, bash = self.both(*args)
                    self.assertEqual(go, bash)
                    self.assertEqual(go[0], 0, go)

    def test_the_files_a_change_leaves(self):
        for name, text in CONFIGS.items():
            for learned in (None, 'BEAM_TV_z="lg 192.0.2.50 mac=aa:bb:cc:dd:ee:ff"\n# BEAM_TV=z'):
                for args in (("use", "a"), ("use", "living"), ("-t", "a", "link", "s"), ("link", "den"), ("link", "none"),
                             ("forget", "a"), ("forget", "living"), ("logs", "--debug-on")):
                    with self.subTest(config=name, learned=bool(learned), args=args):
                        self.home.learned.unlink(missing_ok=True)
                        self.write(text, learned)
                        self.assertEqual(*self.both(*args))

    def test_the_log_names_the_current_tv_thats_gone(self):
        self.write("BEAM_LOG_DEBUG=1\nBEAM_TV=a\nBEAM_TV_b='lg 192.0.2.21'\n")
        lines = []
        for impl in ("go", "python"):
            self.home.log.unlink(missing_ok=True)
            self.home.beam("link", "den", impl=impl)
            lines.append(re.sub(r"^\S+|\[\d+\]| in [\d.]+s", "", self.home.log.read_text(), flags=re.M))
        failed = " beam DEBUG  failed: no TV called '…'\n"   # tvcommon.py's own line, which says it twice
        # Go's doesn't name the TVs there are
        self.assertEqual(failed + lines[0], lines[1].replace(" (known: b)", ""))
        self.assertNotIn("known", lines[0])
        self.assertIn("(tv a, ", lines[0])

    def test_a_first_word_thats_a_command_or_a_scene(self):
        self.write("BEAM_TV_scenes='lg 192.0.2.20'\nBEAM_TV_film='lg 192.0.2.21'\nBEAM_TV_b='lg 192.0.2.22'\n")
        scenes = self.home.config.parent / "scenes"
        scenes.mkdir()
        (scenes / "film").write_text("use b\n")
        for args in (("scenes", "tvs"), ("film", "tvs")):   # not the TV of that name, though there is one
            with self.subTest(args=args):
                got = []
                for impl in ("go", "python"):
                    p = self.home.beam(*args, impl=impl)
                    got.append((p.returncode, p.stdout, p.stderr))
                self.assertEqual(got[0], got[1])
                self.assertNotIn(b"192.0.2.", got[0][1])

    def test_a_speaker_picked_thats_gone_stops_a_link(self):
        self.write(CONFIG)
        go, bash = self.both("-s", "nowhere", "link", "none")
        self.assertEqual(go, bash)
        self.assertNotEqual(go[0], 0)
        self.assertEqual(go[3], CONFIG.encode())

    def test_the_old_layout_is_copied_alike(self):
        base = self.home.config.parent.parent
        made = []
        for impl in ("go", "python"):
            for d in (self.home.config.parent, self.home.state, *(base / n for n in ("media", "lgtv"))):
                shutil.rmtree(d, ignore_errors=True)
            for f, text in (("media/scenes/film", "tv on\n"), ("lgtv/config.json", '{"host": "192.0.2.20"}'), ("lgtv/client-key", "OLD"),
                            ("beam/keys/lg.lg-client-key", "PAIRED SINCE")):
                (base / f).parent.mkdir(parents=True, exist_ok=True)
                (base / f).write_text(text)
            os.chmod(base / "media/scenes/film", 0o640)
            os.utime(base / "media/scenes/film", (1_700_000_000, 1_700_000_000))
            self.assertEqual(self.home.beam("tvs", impl=impl).returncode, 0)
            film, key = base / "beam/scenes/film", base / "beam/keys/lg.lg-client-key"
            made.append((film.read_text(), oct(film.stat().st_mode), int(film.stat().st_mtime), key.read_text(), self.conf()))
        self.assertEqual(made[0], made[1])
        self.assertEqual(made[0][1:4], ("0o100640", 1_700_000_000, "PAIRED SINCE"))


class AtOnce(GoTestCase):
    """The tools still in Python change the settings while beam-core does: the same lock, and
    each file moved into place whole."""

    N = 12

    def test_go_and_python_at_once(self):
        tvs = "".join(f'BEAM_TV_t{i}="lg 192.0.2.{i + 20}"\n' for i in range(self.N))
        tvcommon = self.home.beam_path.parent.parent / "share" / "beam" / "tvcommon.py"
        env = self.home.environ()
        for where in ("the config", "what's learned"):
            with self.subTest(file=where):
                text = tvs + "BEAM_SONOS_arc=192.0.2.60\n"
                if where == "the config":
                    self.write(text)
                    self.home.config.chmod(0o640)
                    changed = self.home.config
                else:
                    self.home.config.unlink()
                    self.read_only(text)
                    changed = self.home.learned
                procs = []
                for i in range(self.N):
                    procs.append(self.start([*self.home.argv("-t", f"t{i}", "link", "arc")], env))
                    procs.append(self.start([sys.executable, "-B", str(tvcommon), "set", f"PY_{i}", f"v {i}"], env))
                until = time.monotonic() + 60
                while running := [p.args for p in procs if p.poll() is None]:   # a reader never sees half a file
                    self.assertLess(time.monotonic(), until, f"still running: {running}")
                    if changed.exists():
                        seen = changed.read_text()
                        self.assertTrue(seen.endswith("\n"), seen)
                        self.assertTrue(where != "the config" or seen.count("BEAM_TV_t") == self.N, seen)
                for p in procs:
                    harness.forget(p)
                    p.said.seek(0)
                    self.assertEqual((p.returncode, p.said.read()), (0, b""), p.args)
                lines = changed.read_text().splitlines()
                for i in range(self.N):
                    self.assertIn(f"PY_{i}='v {i}'", lines)
                    self.assertIn(f"BEAM_TV_t{i}='lg 192.0.2.{i + 20} sonos=arc'", lines)
                self.assertEqual(changed.stat().st_mode & 0o777, 0o640 if where == "the config" else 0o644)
                self.assertEqual([f.name for d in (self.home.config.parent, self.home.state) for f in d.iterdir()
                                  if f.name.startswith(".")], [])   # no half-written file left

    def start(self, argv, env):
        said = tempfile.TemporaryFile()   # no pipe, which one that says a lot would wait on
        self.addCleanup(said.close)
        p = subprocess.Popen(argv, env=env, cwd=self.home.root, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                             stderr=said, start_new_session=True)
        p.said = said
        harness.reap_on_exit(p)
        return p


class OnPurpose(GoTestCase):
    """Where beam-core isn't the bash beam: each is in docs/go-redesign.md."""

    def test_more_after_a_list_says_how_to_ask(self):
        self.write(CONFIG)
        self.fails("tvs", "--yaml", code=2, err="beam: usage: beam tvs [--json]\n")
        self.fails("speakers", "arc", code=2, err="beam: usage: beam speakers [--json]\n")

    @unittest.skipIf(os.geteuid() == 0, "root can read any file")
    def test_a_file_that_cant_be_read_is_named(self):
        self.write(CONFIG, "")
        for f in (self.home.config, self.home.learned):
            f.chmod(0o200)
            for args in (("tvs", "--json"), ("use", "bed2"), ("forget", "bed2"), ("link", "den")):
                with self.subTest(file=f.name, args=args):
                    self.fails(*args, err=f"beam: can't read {f}: permission denied\n")
            f.chmod(0o600)
        self.assertEqual(self.conf(), CONFIG)

    def test_where_the_text_goes_wrong(self):
        self.home.config.write_bytes(b"# one\nBEAM_TV=a\nX=\xe9t\xe9\n")
        self.fails("use", "a", code=2, err=f"beam: can't read {self.home.config}: it isn't UTF-8 text (byte 0xe9 on line 3)\n")
        self.home.config.write_text("")
        self.home.learned.parent.mkdir(parents=True, exist_ok=True)
        self.home.learned.write_bytes(b"\xff")
        self.fails("tvs", code=2, err=f"beam: can't read {self.home.learned}: it isn't UTF-8 text (byte 0xff on line 1)\n")

    def test_a_tv_learned_from_a_read_only_config_goes(self):
        # tvcommon.py took it out of the config only, so it said "forgot den" and den was still there
        self.write("DLNA_PORT=1\n", 'BEAM_TV_den="lg 192.0.2.50"\nBEAM_TV=den\nX=1\n')
        self.ok("forget", "den", out="forgot den\n")
        self.assertEqual((self.conf(), self.home.learned.read_text()), ("DLNA_PORT=1\n", "X=1\n"))
        self.write('BEAM_TV_a="lg 192.0.2.20"\nBEAM_TV_den="lg 192.0.2.51"\n', 'BEAM_TV_den="lg 192.0.2.50"\nBEAM_TV=den\nX=1\n')
        self.ok("forget", "den", out="forgot den\n")   # in both; the one left is current
        self.assertEqual((self.conf(), self.home.learned.read_text()),
                         ('BEAM_TV_a="lg 192.0.2.20"\nBEAM_TV=a\n', "BEAM_TV=den\nX=1\n"))

    def test_a_link_learned_from_a_read_only_config_goes(self):
        # ... and beam link none left the TV linked
        learned = 'BEAM_TV_den="lg 192.0.2.50 speaker=arc mac=aa:bb:cc:dd:ee:ff"\n'
        self.write('BEAM_TV_den="lg 192.0.2.50"\nBEAM_SONOS_arc=192.0.2.60\n', learned)
        self.ok("link", "arc", out="")
        self.assertEqual(self.home.learned.read_text(), learned)   # the config's is the one that counts
        self.ok("link", "none", out="")
        self.assertNotIn("arc", self.home.beam("tvs").stdout.decode())
        self.assertEqual(self.home.learned.read_text(), "BEAM_TV_den='lg 192.0.2.50 mac=aa:bb:cc:dd:ee:ff'\n")

    def test_a_tv_of_a_kind_nobody_knows_can_go(self):
        self.write('BEAM_TV_a="betamax 192.0.2.20"\nBEAM_TV_b="lg 192.0.2.21"\nBEAM_SONOS_arc=192.0.2.60\n')
        self.ok("link", "arc", out="")
        self.ok("use", "b", out="commands now go to b\n")
        self.ok("forget", "a", out="forgot a\n")
        self.assertEqual(self.conf(), 'BEAM_TV_b="lg 192.0.2.21"\nBEAM_SONOS_arc=192.0.2.60\nBEAM_TV=b\n')

    def test_forget_when_keys_cant_be_listed_or_removed(self):
        conf = 'BEAM_TV=den\nBEAM_TV_den="lg 192.0.2.20"\nBEAM_TV_den_2="lg 192.0.2.21"\n'
        after = 'BEAM_TV=den_2\nBEAM_TV_den_2="lg 192.0.2.21"\n'

        # A missing keys folder counts as empty
        self.write(conf)
        self.assertFalse(self.home.keys.exists())
        self.ok("forget", "den", out="forgot den\n")
        self.assertEqual(self.conf(), after)

        # A key that can't be removed (a non-empty directory works even as root), including
        # spaces in its filename so beam.log must not leak any part of the name
        self.write(conf)
        self.home.keys.mkdir(exist_ok=True)
        den_key = self.home.keys / "den.my backup"
        den_2_key = self.home.keys / "den_2.lg-client-key"
        den_key.mkdir()
        (den_key / "stuck").write_text("block")
        den_2_key.write_text("other")
        self.fails("forget", "den", err=re.compile(
            r"^beam: can't remove " + re.escape(str(den_key)) + r": .+; fix that and run beam forget again\n$"))
        self.assertEqual(self.conf(), conf)
        log = self.home.log.read_text()
        self.assertNotIn("den.my", log)
        self.assertNotIn("backup", log)
        (den_key / "stuck").unlink()
        self.ok("forget", "den", out="forgot den\n")
        self.assertEqual(self.conf(), after)
        self.assertFalse(den_key.exists())
        self.assertEqual(den_2_key.read_text(), "other")

        if os.geteuid() == 0:
            return
        # Unreadable (0000) and read-only (0500) keys folders
        den_key = self.home.keys / "den.lg-client-key"
        for mode, want_path in ((0, self.home.keys), (0o500, den_key)):
            with self.subTest(mode=oct(mode)):
                self.write(conf)
                den_key.write_text("secret")
                den_2_key.write_text("other")
                self.home.keys.chmod(mode)
                try:
                    want_err = (f"beam: can't read {want_path}: permission denied\n" if mode == 0
                                else f"beam: can't remove {want_path}: permission denied; fix that and run beam forget again\n")
                    self.fails("forget", "den", err=want_err)
                    self.assertEqual(self.conf(), conf)
                finally:
                    self.home.keys.chmod(0o700)
                self.assertEqual((den_key.read_text(), den_2_key.read_text()), ("secret", "other"))
                self.ok("forget", "den", out="forgot den\n")
                self.assertEqual(self.conf(), after)
                self.assertFalse(den_key.exists())
                self.assertEqual(den_2_key.read_text(), "other")

    def test_old_settings_that_dont_say_the_tv(self):
        # tvcommon.py stopped at a config.json that isn't an object
        for text in ("[]", "{bad", "null"):
            with self.subTest(json=text):
                for f, t in (("media/config", "MEDIA_SONOS=192.0.2.40\n"), ("lgtv/config.json", text)):
                    f = self.home.config.parent.parent / f
                    f.parent.mkdir(exist_ok=True)
                    f.write_text(t)
                self.write("")
                self.home.state.mkdir(parents=True, exist_ok=True)
                (self.home.state / "migrated").unlink(missing_ok=True)
                self.home.learned.unlink(missing_ok=True)
                self.ok("speakers", out="  sonos          sonos      192.0.2.40\n", err=re.compile(r"^beam: settings are now in "))


class TheMove(GoTestCase):
    """The move from the layout before Beam, of a config that nothing can be added to."""

    def test_what_comes_after_the_old_configs_last_line_is_learned(self):
        self.home.config.unlink(missing_ok=True)
        self.home.learned.unlink(missing_ok=True)
        old = self.home.config.parent.parent / "media" / "config"
        old.parent.mkdir()
        old.write_text("MEDIA_SONOS=192.0.2.40\nreturn 0\n")
        self.home.beam("tvs", impl="go")
        self.assertEqual(self.home.config.read_text(), "return 0\n")
        self.assertIn("BEAM_SONOS_sonos=192.0.2.40\n", self.home.learned.read_text())


    def old(self, **files):
        """The layout before Beam, none of it moved: its folder."""
        base = self.home.config.parent.parent
        for d in (self.home.config.parent, self.home.state, base / "media", base / "lgtv"):
            shutil.rmtree(d, ignore_errors=True)
        self.home.config.parent.mkdir()
        for f, text in {"lgtv/config.json": '{"host": "192.0.2.20"}', **files}.items():
            (base / f).parent.mkdir(parents=True, exist_ok=True)
            (base / f).write_text(text)
        return base

    @unittest.skipIf(os.geteuid() == 0, "root can read any file")
    def test_an_old_config_that_cant_be_read_is_tried_again(self):
        # tvcommon.py took it for empty and the move for done, so the speaker in it was gone for good
        base = self.old(**{"media/config": "MEDIA_SONOS=192.0.2.60\n", "media/scenes/film": "tv on\n"})
        self.write('BEAM_TV_a="lg 192.0.2.21"\nBEAM_TV_b="lg 192.0.2.22"\n')
        old = base / "media/config"
        old.chmod(0)
        err = (f"beam: can't read {old}, so your settings from before Beam aren't moved yet. Before anything "
               "else, make it readable (chmod u+r) or, if you don't need them, remove it\n")
        self.ok("tvs", out=re.compile("^\\* a .*\n  b "), err=err)
        self.ok("use", "b", out="commands now go to b\n", err=err)
        self.assertFalse((self.home.state / "migrated").exists() or (base / "beam/scenes").exists())
        old.chmod(0o600)
        self.ok("speakers", out="  sonos          sonos      192.0.2.60\n", err=re.compile("^beam: settings are now in "))
        self.assertEqual((base / "beam/scenes/film").read_text(), "tv on\n")

    @unittest.skipIf(os.geteuid() == 0, "root can read any file")
    def test_an_old_config_that_cant_be_read_with_nothing_else(self):
        # There's no config to go on with: it stops, as tvcommon.py did
        base = self.old(**{"media/config": "MEDIA_SONOS=192.0.2.60\n"})
        old = base / "media/config"
        old.chmod(0)
        self.fails("tvs", err=f"beam: open {old}: permission denied\n")
        self.assertFalse(self.home.config.exists() or (self.home.state / "migrated").exists())

    @unittest.skipIf(os.geteuid() == 0, "root can read any file")
    def test_a_scenes_folder_that_cant_be_read(self):
        base = self.old(**{"media/scenes/film": "tv on\n"})
        scenes = base / "media/scenes"
        scenes.chmod(0)
        self.addCleanup(scenes.chmod, 0o700)
        self.ok("tvs", out=re.compile("lg"), err=re.compile("^" + re.escape(f"beam: can't read {scenes}, so it isn't copied; ")))
        self.ok("tvs", out=re.compile("lg"), err="")
        scenes.chmod(0o700)

    @unittest.skipIf(os.geteuid() == 0, "root can read any file")
    def test_a_scene_that_cant_be_read_is_left_out(self):
        base = self.old(**{f"media/scenes/{n}": "tv on\n" for n in ("a", "b", "c", "more/d", "more/e")})
        unread = [base / "media/scenes" / n for n in ("b", "more/d")]
        for f in unread:
            f.chmod(0)
        scenes = base / "beam/scenes"
        self.ok("tvs", out=re.compile("lg"), err=re.compile(
            "^" + re.escape(f"beam: can't read {unread[0]}, {unread[1]}, so it isn't copied; to keep it, copy it into "
                            f"{scenes} yourself\n") + "beam: settings are now in "))
        self.assertEqual(sorted(str(f.relative_to(scenes)) for f in scenes.rglob("*")), ["a", "c", "more", "more/e"])
        self.ok("tvs", out=re.compile("lg"), err="")
        self.assertEqual(sorted(f.name for f in scenes.parent.iterdir()), ["config", "scenes"])

    def test_an_old_value_over_two_lines(self):
        # tvcommon.py dropped its first line, and bash stopped at what was left
        self.old(**{"media/config": "MEDIA_TV=lg\n#MEDIA_SONOS=x\nMEDIA_VIDEO_DIRS='/a\n/b'\nMINE=1\n"})
        self.ok("tvs", out=re.compile("lg"), err=re.compile("^beam: settings are now in "))
        self.assertEqual(self.conf(), "MEDIA_VIDEO_DIRS='/a\n/b'\nMINE=1\nBEAM_TV=lg\nBEAM_TV_lg='lg 192.0.2.20'\n")
        self.ok("use", "lg", out="commands now go to lg\n")


class OneLongLine(GoTestCase):
    """beam log ... --stdin keeps a line's first 4096 characters and waits for no more."""

    def test_input_that_never_ends(self):
        for text in (b"word ", b"0", b"a/"):   # the bash beam took 25 s and more to redact the last two
            with self.subTest(text=text):
                self.home.log.unlink(missing_ok=True)
                p = subprocess.Popen(self.home.argv("log", "plugin", "WARN", "--stdin"), env=self.home.environ(impl="go"),
                                     stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
                try:
                    p.stdin.write((text * 4096)[:4096])
                    p.stdin.flush()   # and it stays open: neither its end nor a newline comes
                    self.assertEqual(p.wait(timeout=10), 0)
                finally:
                    p.kill()
                    p.wait()
                    for pipe in (p.stdin, p.stdout, p.stderr):
                        pipe.close()
                self.assertEqual(len(self.home.log.read_text().splitlines()), 1)


GO_READS, BASH_READS = False, True
TV = 'BEAM_TV_a="lg 192.0.2.20"\n'
# A config, and whether it needs a shell. Anything beam-core can't read exactly as bash does goes
# to bash (plain.go; TestPlainLinesAsBash tries thousands of lines)
ODD = {
    "a variable": ('R=den\nBEAM_TV_a="lg $R.lan"\nBEAM_TV_b="lg ${R}2"\n', GO_READS),
    "home": ('BEAM_TV_a="lg $HOME"\n', GO_READS),
    "a variable in single quotes": ("BEAM_TV_a='lg $NOWHERE $(x) `y`'\n", GO_READS),
    "quotes side by side": ("BEAM_TV_a='lg 'tv\".lan\"\nBEAM_SONOS_s='it'\"'\"'s'\n", GO_READS),
    "escapes": ('BEAM_TV_a="lg tv x=\\"q\\" y=\\\\z w=\\$R"\nBEAM_SONOS_s=a\\ b\n', GO_READS),
    "export and tabs": ('\texport\tBEAM_TV_a="lg tv"\t# a note with a \'\n  BEAM_TV=a  \n', GO_READS),
    "a comment after a value": ('BEAM_TV_a="lg tv"  # one\nBEAM_SONOS_s=a#b # c\n', GO_READS),
    "a shell's words in a comment": ("# X=$(pass show tv) `x` \"\nBEAM_TV_a='lg tv'\n", GO_READS),
    "no newline at the end": ('BEAM_TV_a="lg tv"\nBEAM_TV=a', GO_READS),
    "a command": ('H=$(echo 192.0.2.20)\nBEAM_TV_a="lg $H"\n', BASH_READS),
    "a command, the old way": ('H=`echo 192.0.2.20`\nBEAM_TV_a="lg $H"\n', BASH_READS),
    "more than a name": ('H=tv.lan\nBEAM_TV_a="lg ${H%.lan}"\nBEAM_TV_b="lg ${N:-x}"\n', BASH_READS),
    "a variable set nowhere": ('BEAM_TV_a="lg $NOWHERE"\n', BASH_READS),
    "a variable only beam has": ('BEAM_TV_a="lg $CONF"\n', BASH_READS),
    "one set after it": ('BEAM_TV_a="lg $R"\nR=tv\n', BASH_READS),
    "one of bash's own": ('BEAM_TV_a="lg $UID"\n', BASH_READS),
    "a home of its own": (f"HOME=/nowhere\n{TV}", BASH_READS),
    "an if": ('if [ -n "$HOME" ]; then\n  H=one\nelse\n  H=two\nfi\nBEAM_TV_a="lg $H"\n', BASH_READS),
    "a test": (f"{TV}[ -f /nowhere ] || H=one\n", BASH_READS),
    "two on a line": (f"{TV}BEAM_TV=a H=b\n", BASH_READS),
    "two with a semicolon": (f"{TV}BEAM_TV=a; H=b\n", BASH_READS),
    "a line that goes on": ('BEAM_TV_a="lg \\\n192.0.2.20"\n', BASH_READS),
    "a quote that goes on": ('BEAM_TV_a="lg\n192.0.2.20"\n', BASH_READS),
    "a quote with no end": (f'{TV}X="a\n', BASH_READS),
    "a tilde": (f"{TV}BEAM_VIDEO_DIRS=~/films\n", BASH_READS),
    "bash's own quotes": ("BEAM_TV_a=$'lg 192.0.2.20'\n", BASH_READS),
    "a list": (f"{TV}L=(a b)\n", BASH_READS),
    "added to": (f"{TV}BEAM_VIDEO_DIRS+=/x\n", BASH_READS),
    "source": (f"{TV}. /dev/null\n", BASH_READS),
    "Windows line ends": ('BEAM_TV_a="lg tv"\r\nBEAM_TV=a\r\n', BASH_READS),
    "a BOM": ('\ufeffBEAM_TV_a="lg tv"\nBEAM_TV_b="lg tv"\n', BASH_READS),
    "a space that isn't one": ("BEAM_TV_a=lg\u00a0tv\n", BASH_READS),
    "a form feed": (f"# one\fBEAM_TV=x\n{TV}", BASH_READS),
}

# Changes tvcommon.py made and beam-core doesn't: the rest of the line would be lost, or the bash
# beam can't read such a config at all (it only said so from the next command on)
REFUSED = {
    "more than a name": ("link", "forget"), "two on a line": ("use",), "two with a semicolon": ("use",),
    "a quote with no end": ("logs",), "a BOM": ("logs",),
}


class TheShellsConfig(GoTestCase):
    """The config is still a shell script (design decision 3: until part A6): one that needs a
    shell goes to the bash beam, and no change breaks it."""

    def did(self, *args, impl=None):
        """Whether the bash beam ran, and the result."""
        self.home.bash_log.unlink(missing_ok=True)
        p = self.home.beam(*args, impl=impl)
        return bool(self.home.ran(self.home.bash_log)), p

    def test_who_reads_it_and_that_it_says_the_same(self):
        for name, (text, bash) in ODD.items():
            self.home.config.write_bytes(text.encode())
            for args in (("tvs",), ("tvs", "--json"), ("speakers", "--json")):
                with self.subTest(config=name, args=args):
                    by_bash, go = self.did(*args)
                    self.assertEqual(by_bash, bash, go)
                    want = self.did(*args, impl="python")[1]
                    self.assertEqual((go.returncode, go.stdout, go.stderr), (want.returncode, want.stdout, want.stderr))
                    if not bash:
                        self.assertEqual((go.returncode, go.stderr), (0, b""))

    def test_the_learned_file_too(self):
        self.write(TV, 'BEAM_TV_b="lg $(echo tv)"\n')
        self.assertTrue(self.did("tvs")[0])

    MINE = rb"^\s*(export\s+)?(BEAM_TV|BEAM_TV_[a-z]+|BEAM_LOG_DEBUG)="

    def test_a_change_works_and_keeps_every_line(self):
        for name, (text, _) in ODD.items():
            for args in (("use", "b"), ("link", "den"), ("forget", "b"), ("logs", "--debug-on")):
                with self.subTest(config=name, args=args):
                    before = ('BEAM_TV_b="lg 192.0.2.21"\nBEAM_SPEAKER_den="heos 192.0.2.41"\n' + text).encode()
                    self.home.config.write_bytes(before)
                    want = self.did(*args, impl="python")[1]
                    tvcommon = self.home.config.read_bytes()
                    self.home.config.write_bytes(before)
                    p = self.did(*args)[1]
                    after = self.home.config.read_bytes()
                    if p.returncode:
                        # Only where the bash beam stops as well, or a change would do harm
                        self.assertEqual(after, before, p)
                        self.assertNotEqual(p.stderr, b"", p)
                        if not want.returncode:
                            self.assertIn(args[0], REFUSED.get(name, ()), p)
                        continue
                    self.assertEqual((want.returncode, want.stdout), (0, p.stdout))
                    if name != "a form feed":   # tvcommon.py ended the line there, and the comment's end became a setting
                        self.assertEqual(after, tvcommon)
                    rest = [[x for x in t.replace(b"\r", b"").split(b"\n") if x and not re.match(self.MINE, x)] for t in (before, after)]
                    self.assertEqual(rest[0], rest[1], p)

    def test_a_change_that_would_do_harm(self):
        # tvcommon.py took the second BEAM_TV= out of the first, which left an else with nothing in it
        for text, args, why in (
                (f"{TV}if [ -d / ]; then\nBEAM_TV=b\nelse\nBEAM_TV=a\nfi\n", ("use", "a"),
                 "line 5 can't go from the shell code around it"),
                (f"{TV}if [ -f /nowhere ]; then\nBEAM_TV=b\nfi\n", ("use", "a"), "line 3 would still decide BEAM_TV"),
                (f"{TV}BEAM_TV=b; H=b\n", ("use", "a"), "line 2 sets this in a way only a shell reads"),
                ('BEAM_TV_a="lg $(echo tv)"\nBEAM_SPEAKER_den="heos 192.0.2.41"\n', ("link", "den"),
                 "line 1 sets this in a way only a shell reads"),
                ("X='a\nBEAM_LOG_DEBUG=1\n'\n", ("logs", "--debug-off"), "line 2 is part of a longer shell command")):
            with self.subTest(args=args, why=why):
                self.home.config.write_bytes(text.encode())
                self.fails(*args, code=2, err=f"beam: {self.home.config.resolve()} isn't changed: {why}; edit it there\n")
                self.assertEqual(self.home.config.read_bytes(), text.encode())

    def test_a_name_in_a_refusal_isnt_in_the_log(self):
        self.write(f'{TV}BEAM_TV_annas_room="lg tv"\nBEAM_TV_annas_room+=" cast=x"\nBEAM_SPEAKER_den="heos 192.0.2.41"\n')
        p = self.fails("-t", "annas_room", "link", "den", code=2, err=re.compile("BEAM_TV_annas_room"))
        self.assertIn(b"isn't changed: line 3 would still decide BEAM_TV_annas_room; edit it there\n", p.stderr)
        self.assertNotIn("annas", self.home.log.read_text())
        self.assertIn("line 3 would still decide a setting; edit it there", self.home.log.read_text())

    def test_a_variable_set_twice(self):
        text = 'ROOM=den\nBEAM_TV_a="lg $ROOM.lan"\nROOM=kit\nBEAM_SPEAKER_den="heos 192.0.2.41"\n'
        self.write(text)
        # Bash has den.lan in it, and the bash beam's own commands kit.lan: neither is written for it
        self.fails("-t", "a", "link", "den", code=2, err=f"beam: {self.home.config.resolve()} isn't changed: line 2 sets this in a "
                                                         "way only a shell reads; edit it there\n")
        self.assertEqual(self.conf(), text)
        self.ok("logs", "--debug-on", out=re.compile("^DEBUG lines are now on"))
        self.assertEqual(self.conf(), text + "BEAM_LOG_DEBUG=1\n")
        self.assertTrue(self.did("tvs")[0])

    def test_a_tv_that_another_line_uses(self):
        text = 'BEAM_TV_den="lg 192.0.2.20"\nBEAM_TV_attic="$BEAM_TV_den cast=x"\n'
        self.write(text)
        self.fails("forget", "den", code=2, err=f"beam: {self.home.config.resolve()} isn't changed: line 2 uses BEAM_TV_den; "
                                                "edit it there\n")
        self.assertEqual(self.conf(), text)
        self.ok("forget", "attic", out="forgot attic\n")

    def test_the_current_learned_tv_goes_when_a_line_follows_it(self):
        self.home.learned.parent.mkdir(parents=True, exist_ok=True)
        self.read_only('A=$(echo 1)\nCAST_HOST="$BEAM_TV"\n')
        self.home.learned.write_text("BEAM_TV=den\nBEAM_TV_den='lg 192.0.2.20'\nBEAM_TV_kit='lg 192.0.2.21'\n")
        self.ok("forget", "den", out="forgot den\n")
        self.assertEqual(self.home.learned.read_text(), "BEAM_TV=kit\nBEAM_TV_kit='lg 192.0.2.21'\n")

    def test_the_current_tv_goes_from_both_files(self):
        # The config's own change, to another TV, isn't taken for what the learned file decides
        tvs = "BEAM_TV_den='lg 192.0.2.20'\n"
        self.write(f"A=$(echo 1)\nBEAM_TV=den\nCAST_HOST=\"$BEAM_TV\"\n{tvs}BEAM_TV_kit='lg 192.0.2.21'\n",
                   f"BEAM_TV=den\n{tvs}")
        self.ok("forget", "den", out="forgot den\n")
        self.assertEqual((self.conf(), self.home.learned.read_text()),
                         ("A=$(echo 1)\nBEAM_TV=kit\nCAST_HOST=\"$BEAM_TV\"\nBEAM_TV_kit='lg 192.0.2.21'\n", "BEAM_TV=den\n"))

    def test_a_learned_tv_that_another_line_uses_unseen(self):
        for conf, says in (('NAME=BEAM_TV_den\nMINE="${!NAME}"\n', "line 2 would stop bash after the change; edit it there"),
                           ('NAME=BEAM_TV_den\nCAST_HOST="${!NAME-}"\n', "its CAST_HOST depends on what would go; edit it there")):
            with self.subTest(config=conf):
                conf += 'BEAM_TV=kit\nBEAM_TV_kit="lg 192.0.2.21"\n'
                learned = 'BEAM_TV_den="lg 192.0.2.20"\nBEAM_TV_attic="lg 192.0.2.22"\n'
                self.write(conf, learned)
                self.fails("forget", "den", code=2, err=f"beam: {self.home.config.resolve()} isn't changed: {says}\n")
                self.assertEqual((self.conf(), self.home.learned.read_text()), (conf, learned))
                self.ok("forget", "attic", out="forgot attic\n")

    def test_a_line_that_follows_the_current_tv(self):
        follows = 'BEAM_GUI_TV="$BEAM_TV"\nexport CAST_HOST=$BEAM_TV\n'
        tvs = 'BEAM_TV_den="lg 192.0.2.20"\nBEAM_TV_loft="lg 192.0.2.21"\n'
        self.write(f"BEAM_TV=den\n{follows}{tvs}")
        self.ok("use", "loft", out="commands now go to loft\n")
        self.assertEqual(self.conf(), f"BEAM_TV=loft\n{follows}{tvs}")
        self.ok("forget", "loft", out="forgot loft\n")
        self.assertEqual(self.conf(), f"BEAM_TV=den\n{follows}BEAM_TV_den=\"lg 192.0.2.20\"\n")
        self.fails("forget", "den", code=2, err=f"beam: {self.home.config.resolve()} isn't changed: line 2 uses BEAM_TV; edit it "
                                                "there\n")   # with no TV left, bash would stop there

    def test_what_follows_it_in_a_read_only_config(self):
        real = self.read_only('CAST_HOST="$BEAM_TV"\nBEAM_TV_den="lg 192.0.2.20"\nBEAM_TV_loft="lg 192.0.2.21"\n',
                              "BEAM_TV=den\n")
        self.ok("use", "loft", out="commands now go to loft\n")
        self.assertEqual(self.home.learned.read_text(), "BEAM_TV=loft\n")
        self.assertIn("CAST_HOST", real.read_text())

    def test_a_tv_whose_line_adds_to_itself(self):
        text = 'BEAM_TV_den="lg 192.0.2.20"\nBEAM_TV_den="$BEAM_TV_den cast=z"\nBEAM_SPEAKER_kit="heos 192.0.2.41"\n'
        for speaker, link in (("kit", " speaker=kit"), ("none", "")):
            with self.subTest(speaker=speaker):
                self.write(text)
                self.ok("-t", "den", "link", speaker)
                self.assertEqual(self.conf(), f"BEAM_TV_den='lg 192.0.2.20 cast=z{link}'\n"
                                              'BEAM_SPEAKER_kit="heos 192.0.2.41"\n')

    def test_a_full_disk(self):
        unshare, mount = shutil.which("unshare"), shutil.which("mount")
        if not (unshare and mount) or subprocess.run([unshare, "-rm", "true"], capture_output=True, check=False).returncode:
            self.skipTest("needs a disk of its own (unshare -rm)")
        text = 'BEAM_TV=den\nBEAM_TV_den="lg 192.0.2.20"\nBEAM_TV_loft="lg 192.0.2.21"\n'
        script = 'set -e; m=$1 d=$2 text=$3; shift 3; "$m" -t tmpfs -o size=64k tmpfs "$d"; printf %s "$text" >"$d/config"\n' \
                 'head -c 1048576 /dev/zero >"$d/fill" 2>/dev/null || :; code=0; "$@" || code=$?; cat "$d/config"; ls -A "$d"; exit $code'
        p = subprocess.run([unshare, "-rm", "sh", "-c", script, "sh", mount, self.home.config.parent, text,
                            *self.home.argv("use", "loft")], env=self.home.environ(), capture_output=True, text=True,
                           timeout=60, check=False)
        self.assertEqual((p.returncode, p.stdout), (1, f"{text}config\nfill\n"), p.stderr)
        self.assertIn("no space left on device", p.stderr.lower())

    def test_a_change_beside_a_command(self):
        runs = self.home.root / "runs"
        text = f'echo hello\nTOKEN=$(echo x >>"{runs}"; echo secret)\n{TV}BEAM_TV_b="lg tv"\n'
        self.write(text)
        by_bash, p = self.did("use", "b")
        self.assertEqual((by_bash, p.stdout, p.stderr), (False, b"hello\ncommands now go to b\n", b""))
        self.assertEqual(self.conf(), text + "BEAM_TV=b\n")
        self.assertEqual(runs.read_text(), "x\nx\n")   # as the bash beam did, and once more to check the change

    def test_stopped_while_it_checks(self):
        mark = self.home.root / "mark"
        text = f'{TV}BEAM_TV_b="lg tv"\n[ ! -f "{mark}" ] || {{ touch "{mark}2"; sleep 30; }}\ntouch "{mark}"\n'
        self.write(text)
        p = subprocess.Popen(self.home.argv("use", "b"), env=self.home.environ(impl="go"), stdout=subprocess.PIPE,
                             stderr=subprocess.PIPE, start_new_session=True,
                             preexec_fn=lambda: signal.signal(signal.SIGINT, signal.SIG_DFL))   # a job in the background ignores it
        for _ in range(200):
            if pathlib.Path(f"{mark}2").exists():
                break
            time.sleep(0.05)
        os.killpg(p.pid, signal.SIGINT)
        out, _ = p.communicate(timeout=10)
        self.assertIn(p.returncode, (-signal.SIGINT, 130))
        self.assertEqual(out, b"")
        self.assertEqual(self.conf(), text)
        self.assertEqual([f.name for f in self.home.config.parent.glob(".*")], [])

    def test_the_log_needs_no_config(self):
        line = "2026-12-11T10:00:00.000+0000 cast INFO [7] hello\n"
        self.write("X=$(exit 3)\n", "")
        self.home.log.write_text(line)
        by_bash, p = self.did("logs")
        self.assertEqual((by_bash, p.returncode, p.stdout.decode()), (False, 0, line))


if __name__ == "__main__":
    unittest.main()
