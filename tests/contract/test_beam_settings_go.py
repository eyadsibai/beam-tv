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
    "text": "BEAM_TV_a='lg télé.example x=\"q\" y=\\z'   # a note\nBEAM_SONOS_s=\"é ü\"\nBEAM_SPEAKER_s=\"YAMAHA 192.0.2.41 zone=zone2\"\n",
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
        # tvcommon.py dropped its first line, and bash stopped at what was left. It's moved over
        # whole, and then refused, as it isn't plain values (part A6)
        self.old(**{"media/config": "MEDIA_TV=lg\n#MEDIA_SONOS=x\nMEDIA_VIDEO_DIRS='/a\n/b'\nMINE=1\n"})
        why = (f"beam: {self.home.config.resolve()}:1: settings are plain NAME=value lines, comments and blank lines, "
               "which Beam doesn't run as shell; this one isn't\n")
        self.fails("tvs", code=2, err=re.compile("^beam: settings are now in .*" + re.escape(why) + "$", re.S))
        self.assertEqual(self.conf(), "MEDIA_VIDEO_DIRS='/a\n/b'\nMINE=1\nBEAM_TV=lg\nBEAM_TV_lg='lg 192.0.2.20'\n")
        self.fails("use", "lg", code=2, err=why)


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


TV = 'BEAM_TV_a="lg 192.0.2.20"\n'
# Settings are plain values (part A6): beam-core reads them and never has a shell run them. The
# configs below it reads as bash did; the others it refuses, at the line given, whatever the
# command (plain.go and strict.go; TestPlainLinesAsBash tries thousands of lines)
PLAIN = {
    "a variable in single quotes": "BEAM_TV_a='lg $NOWHERE $(x) `y`'\n",
    "quotes side by side": "BEAM_TV_a='lg 'tv\".lan\"\nBEAM_SONOS_s='it'\"'\"'s'\n",
    "export and tabs": '\texport\tBEAM_TV_a="lg tv"\t# a note with a \'\n  BEAM_TV=a  \n',
    "a comment after a value": 'BEAM_TV_a="lg tv"  # one\nBEAM_SONOS_s=a#b # c\n',
    "a shell's words in a comment": "# X=$(pass show tv) `x` \"\nBEAM_TV_a='lg tv'\n",
    "no newline at the end": 'BEAM_TV_a="lg tv"\nBEAM_TV=a',
}
NOT_PLAIN = {   # the config, and the line refused
    "a variable": ('R=den\nBEAM_TV_a="lg $R.lan"\nBEAM_TV_b="lg ${R}2"\n', 2),
    "home": ('BEAM_TV_a="lg $HOME"\n', 1),
    "escapes": ('BEAM_TV_a="lg tv x=\\"q\\" y=\\\\z w=\\$R"\nBEAM_SONOS_s=a\\ b\n', 1),
    "a command": ('H=$(echo 192.0.2.20)\nBEAM_TV_a="lg $H"\n', 1),
    "a command, the old way": ('H=`echo 192.0.2.20`\nBEAM_TV_a="lg $H"\n', 1),
    "more than a name": ('H=tv.lan\nBEAM_TV_a="lg ${H%.lan}"\nBEAM_TV_b="lg ${N:-x}"\n', 2),
    "a variable set nowhere": ('BEAM_TV_a="lg $NOWHERE"\n', 1),
    "a variable only beam has": ('BEAM_TV_a="lg $CONF"\n', 1),
    "one set after it": ('BEAM_TV_a="lg $R"\nR=tv\n', 1),
    "one of bash's own": ('BEAM_TV_a="lg $UID"\n', 1),
    "a home of its own": (f"HOME=/nowhere\n{TV}", 1),
    "an if": ('if [ -n "$HOME" ]; then\n  H=one\nelse\n  H=two\nfi\nBEAM_TV_a="lg $H"\n', 1),
    "a test": (f"{TV}[ -f /nowhere ] || H=one\n", 2),
    "two on a line": (f"{TV}BEAM_TV=a H=b\n", 2),
    "two with a semicolon": (f"{TV}BEAM_TV=a; H=b\n", 2),
    "a line that goes on": ('BEAM_TV_a="lg \\\n192.0.2.20"\n', 1),
    "a quote that goes on": ('BEAM_TV_a="lg\n192.0.2.20"\n', 1),
    "a quote with no end": (f'{TV}X="a\n', 2),
    "a tilde": (f"{TV}BEAM_VIDEO_DIRS=~/films\n", 2),
    "bash's own quotes": ("BEAM_TV_a=$'lg 192.0.2.20'\n", 1),
    "a list": (f"{TV}L=(a b)\n", 2),
    "added to": (f"{TV}BEAM_VIDEO_DIRS+=/x\n", 2),
    "source": (f"{TV}. /dev/null\n", 2),
    "a BOM": ('\ufeffBEAM_TV_a="lg tv"\nBEAM_TV_b="lg tv"\n', 1),
    "a space that isn't one": ("BEAM_TV_a=lg\u00a0tv\n", 1),
    "a form feed": (f"# one\fBEAM_TV=x\n{TV}", 1),
}


class PlainValues(GoTestCase):
    """Settings are plain values (part A6): beam-core reads a plain config as the bash beam
    does, and refuses any other, saying where, with nothing run and nothing changed. (The bash
    beam, which still sources the config, isn't compared: it runs only with BEAM_NO_CORE=1.)"""

    def did(self, *args):
        """Whether the bash beam ran, and the result."""
        self.home.bash_log.unlink(missing_ok=True)
        p = self.home.beam(*args)
        return bool(self.home.ran(self.home.bash_log)), p

    def refused(self, path, line, *args):
        by_bash, p = self.did(*args)
        self.assertFalse(by_bash, p)
        self.assertEqual((p.returncode, p.stdout), (2, b""), p)
        self.assertRegex(p.stderr.decode(), rf"^beam: {re.escape(str(path))}:{line}: (settings are plain |a byte order mark)[^\n]*\n$")

    def test_a_plain_one_is_read_as_bash_reads_it(self):
        for name, text in PLAIN.items():
            self.home.config.write_bytes(text.encode())
            for args in (("tvs",), ("tvs", "--json"), ("speakers", "--json")):
                with self.subTest(config=name, args=args):
                    by_bash, go = self.did(*args)
                    self.assertFalse(by_bash, go)
                    self.assertEqual((go.returncode, go.stderr), (0, b""))
                    want = self.home.beam(*args, impl="python")
                    self.assertEqual(go.stdout, want.stdout)

    def test_any_other_is_refused_whatever_the_command(self):
        for name, (text, line) in NOT_PLAIN.items():
            for args in (("tvs",), ("speakers", "--json"), ("use", "a"), ("link", "none"), ("forget", "a"),
                         ("logs", "--debug-on"), ("status",)):
                with self.subTest(config=name, args=args):
                    before = (text + 'BEAM_SPEAKER_den="heos 192.0.2.41"\n').encode()
                    self.home.config.write_bytes(before)
                    self.refused(self.home.config.resolve(), line, *args)
                    self.assertEqual(self.home.config.read_bytes(), before)

    def test_the_learned_file_too(self):
        self.write(TV, 'BEAM_TV_b="lg $(echo tv)"\n')
        self.refused(self.home.learned.resolve(), 1, "tvs")
        self.refused(self.home.learned.resolve(), 1, "use", "a")

    def test_its_first_line_that_isnt(self):
        home = self.home.environ()["HOME"]
        self.write(f'{TV}A="$HOME/x"\nB=$(echo x)\n')
        self.fails("tvs", code=2, err=f"beam: {self.home.config.resolve()}:2: settings are plain values, which Beam doesn't "
                                      f"run as shell: write it as A={home}/x\n")

    def test_a_command_in_it_never_runs(self):
        runs = self.home.root / "runs"
        text = f'{TV}BEAM_TV_b="lg tv"\nTOKEN=$(echo x >>"{runs}"; echo secret)\necho hello\n'
        self.write(text)
        for args in (("use", "b"), ("tvs",), ("status",)):
            with self.subTest(args=args):
                self.refused(self.home.config.resolve(), 3, *args)
        self.assertFalse(runs.exists())
        self.assertEqual(self.conf(), text)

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

    def test_the_log_needs_no_config(self):
        line = "2026-12-11T10:00:00.000+0000 cast INFO [7] hello\n"
        self.write("X=$(exit 3)\n", "")
        self.home.log.write_text(line)
        by_bash, p = self.did("logs")
        self.assertEqual((by_bash, p.returncode, p.stdout.decode()), (False, 0, line))


if __name__ == "__main__":
    unittest.main()
