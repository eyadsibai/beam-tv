"""beam's settings and log commands in beam-core, where it and the bash beam (with
tvcommon.py) are both there: until the bash beam is gone, both change the same files, so they
must write the same bytes and wait for each other; and what beam-core does on purpose that
they didn't (docs/go-redesign.md, "The settings and the log"). Go core phase 8, part A2 (#103).
What both do alike is test_beam_settings.py's and test_beam_logs.py's.
"""
import os
import pathlib
import re
import subprocess
import sys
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
                while any(p.poll() is None for p in procs):   # a reader never sees half a file
                    if changed.exists():
                        seen = changed.read_text()
                        self.assertTrue(seen.endswith("\n"), seen)
                        self.assertTrue(where != "the config" or seen.count("BEAM_TV_t") == self.N, seen)
                for p in procs:
                    _, err = p.communicate(timeout=60)
                    harness.forget(p)
                    self.assertEqual((p.returncode, err), (0, b""), p.args)
                lines = changed.read_text().splitlines()
                for i in range(self.N):
                    self.assertIn(f"PY_{i}='v {i}'", lines)
                    self.assertIn(f"BEAM_TV_t{i}='lg 192.0.2.{i + 20} sonos=arc'", lines)
                self.assertEqual(changed.stat().st_mode & 0o777, 0o640 if where == "the config" else 0o644)
                self.assertEqual([f.name for d in (self.home.config.parent, self.home.state) for f in d.iterdir()
                                  if f.name.startswith(".")], [])   # no half-written file left

    def start(self, argv, env):
        p = subprocess.Popen(argv, env=env, cwd=self.home.root, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                             stderr=subprocess.PIPE, start_new_session=True)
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


class TheShellsConfig(GoTestCase):
    """The config is still a shell script (design decision 3: until part A6): one that needs a
    shell goes to the bash beam."""

    def bash_did(self, text, *args):
        self.write(text)
        self.home.bash_log.unlink(missing_ok=True)
        p = self.home.beam(*args)
        return bool(self.home.ran(self.home.bash_log)), p

    def test_who_reads_it(self):
        for value, bash in (("$HOME", False), ("${HOME}", False), ("$FROM_ABOVE", False), ("$(echo tv)", True),
                            ("`echo tv`", True), ("${HOME:-x}", True), ("${HOME%/*}", True), ("$SET_NOWHERE", True),
                            ("$UID", True), ("$$", True)):
            with self.subTest(value=value):
                did, p = self.bash_did(f'FROM_ABOVE=above\nTV_HOST={value}\nBEAM_TV_a="lg $TV_HOST"\n', "tvs")
                self.assertEqual(did, bash, p)
                if not bash:
                    want = {"$FROM_ABOVE": "above"}.get(value, str(self.home.root))
                    self.assertEqual((p.returncode, p.stdout.decode()), (0, f"* a              lg         {want}\n"))
                elif value not in ("$SET_NOWHERE", "$$", "$UID"):
                    self.assertEqual((p.returncode, p.stderr), (0, b""))

    def test_a_comment_needs_no_shell(self):
        did, p = self.bash_did('# TOKEN=$(pass show tv)\nBEAM_TV_a="lg tv"\n', "tvs")
        self.assertFalse(did, p)

    def test_what_bash_worked_out(self):
        did, p = self.bash_did('TV_HOST=$(echo 192.0.2.20)\nBEAM_TV_a="lg $TV_HOST"\n', "tvs", "--json")
        self.assertTrue(did)
        self.assertEqual(p.stdout, b'[{"name": "a", "kind": "lg", "host": "192.0.2.20", "current": true}]\n')

    def test_the_log_needs_no_config(self):
        self.home.state.mkdir(parents=True, exist_ok=True)
        self.home.log.write_text("2026-12-11T10:00:00.000+0000 cast INFO [7] hello\n")
        did, p = self.bash_did("X=$(exit 3)\n", "logs")
        self.assertEqual((did, p.returncode, p.stdout), (False, 0, b"2026-12-11T10:00:00.000+0000 cast INFO [7] hello\n"))


if __name__ == "__main__":
    unittest.main()
