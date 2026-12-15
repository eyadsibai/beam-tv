"""The settings contract: how ~/.config/beam/config and the learned file are read.

Every tool reads them, so every implementation must read them alike. This runs the
read-only settings commands (tvcommon.py's `get`, `tvs`, `speakers`, `env` and `slug`;
beam-core's `tvcommon` tool) in a scratch home and checks their output byte for byte.
See harness.py for running it against the Go beam-core.
"""
import os
import pathlib
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import harness  # noqa: E402

ROOT = pathlib.Path(__file__).resolve().parents[2]

# (line, key, what `get key` prints; None: it isn't set, so `get` exits 1)
LINES = [
    ("A=plain", "A", "plain"),
    ("  export   B='single quoted'  # comment", "B", "single quoted"),
    ('C="double $HOME_X and ${HOME_X}y and \\"q\\" \\\\ \\$ \\` \\x"', "C",
     'double /home/x y and /home/x yy and "q" \\ $ ` \\x'),
    ("D=a#b", "D", "a#b"),
    ("E=a #b", "E", "a"),
    ('F="unterminated', "F", None),
    ("G='unterminated", "G", None),
    ("H=a\\ b\\", "H", "a b"),
    ("I=$HOME_X/x", "I", "/home/x y/x"),
    ('J="$HOME_X"x', "J", "/home/x yx"),
    ("K=$UNSET_X:${UNSET_X}:$:$1:${A:$", "K", "::$:$1:${A:$"),
    ("L='$HOME_X'", "L", "$HOME_X"),
    ("M=", "M", None),
    ("1N=x", "1N", None),
    ("O =x", "O", None),
    (" P=nbsp-indented", "P", "nbsp-indented"),
    ("exportQ=x", "exportQ", "x"),
    ("export=x", "export", "x"),
    ("# R=x", "R", None),
    ("S=first", "S", "second"),
    ("S=second", "S", "second"),
    ("T=a\tb   c", "T", "a b c"),
    ("U=café مرحبا", "U", "café مرحبا"),
    ("V='a'\"b\"c", "V", "abc"),
    ("W=a'b c'd", "W", "ab cd"),
    ('X=""', "X", None),
    ("Y=  ", "Y", None),
    ("Z=x;y|z", "Z", "x;y|z"),
    ("export\tZA=tabbed", "ZA", "tabbed"),
    ("ZB=\\$HOME_X", "ZB", "$HOME_X"),
    ('ZC="a\\nb"', "ZC", "a\\nb"),
    ("ZD=${HOME_X}${HOME_X}", "ZD", "/home/x y/home/x y"),
    ('ZE="#not a comment"', "ZE", "#not a comment"),
    ('ZF=x # y "unterminated', "ZF", "x"),
    ('ZG="  spaced  "', "ZG", "  spaced  "),
    ("zh_lower=ok", "zh_lower", "ok"),
    ("S2=keep", "S2", "keep"),
    ("S2='broken", "S2", "keep"),        # a line that doesn't parse leaves the last good value
    ("B1=q\x1fq", "B1", "q\x1fq"),
    ("B2=　spaced", "B2", "　spaced"),
    ("　B3=ideographic-indent", "B3", "ideographic-indent"),
    ("B4=İΣ", "B4", "İΣ"),
]
# Every way Python's str.splitlines ends a line
BREAKS = "A1=x\x1cA2=y\x0bA3=z\x0cA4=w\x1dA5=v\x1eA6=u\x85A7=t A8=s A9=r\rA10=q\r\nA11=p\n"

CONFIG = '''BEAM_TV=bed
BEAM_TV_living_room="lg 192.168.1.20 mac=aa:bb:cc:dd:ee:ff sonos=arc"
BEAM_TV_bed="androidtv 192.168.1.31"
BEAM_TV_Bad="lg 1.2.3.4"
BEAM_TV_desk="cec auto addr=5"
BEAM_TV_weird="WebOS"
BEAM_TV_kv="mac=11 dlna 10.0.0.9 =odd extra words"
BEAM_SONOS_arc=192.168.1.40
BEAM_SONOS_Kitchen=1.1.1.1
'''
LEARNED = '''BEAM_TV_living_room="lg 10.0.0.5 mac=00:11 sonos=old"
BEAM_TV_bed="androidtv 10.0.0.31 mac=22:33"
BEAM_TV_learned_only="samsung 10.0.0.7"
BEAM_SONOS_extra=10.0.0.50
'''
TVS = ("  living_room    lg         192.168.1.20     mac=aa:bb:cc:dd:ee:ff  sonos=arc\n"
       "* bed            androidtv  192.168.1.31     mac=22:33\n"
       "  learned_only   samsung    10.0.0.7\n"
       "  desk           cec        auto\n"
       "  weird          lg\n"
       "  kv             dlna       10.0.0.9         mac=11\n")
TVS_JSON = ('[{"name": "living_room", "mac": "aa:bb:cc:dd:ee:ff", "sonos": "arc", "kind": "lg", '
            '"host": "192.168.1.20", "current": false}, {"name": "bed", "mac": "22:33", "kind": "androidtv", '
            '"host": "192.168.1.31", "current": true}, {"name": "learned_only", "kind": "samsung", '
            '"host": "10.0.0.7", "current": false}, {"name": "desk", "addr": "5", "kind": "cec", "host": "auto", '
            '"current": false}, {"name": "weird", "kind": "lg", "current": false}, {"name": "kv", "mac": "11", '
            '"": "odd", "kind": "dlna", "host": "10.0.0.9", "current": false}]\n')
USAGE = ("  tvcommon.py env [--tv NAME] [--sonos NAME]   the chosen TV and speaker, as shell lines\n"
         "  tvcommon.py tvs [--json] | speakers [--json] list them\n"
         "  tvcommon.py tv-named WORD                    the TV WORD names, by name or unique prefix\n"
         "  tvcommon.py add-tv NAME KIND HOST [--keep-default] | name-for KIND HOST | tv-set NAME cast ID\n"
         "  tvcommon.py add-speaker NAME KIND HOST | add-sonos NAME HOST\n"
         "  tvcommon.py link TV SPEAKER|none | use TV | forget TV\n"
         "  tvcommon.py set KEY VALUE | unset KEY | get KEY | slug TEXT [DEFAULT] | migrate\n"
         "  tvcommon.py ytsearch --stdin                 search YouTube (the search on stdin): JSON lines\n")
KNOWN = "known: living_room, bed, learned_only, desk, weird, kv"


def env_lines(tv, kind, host, sonos="''", sonos_host="''", configured="1", speaker_kind=None, opts="''"):
    if speaker_kind is None:
        speaker_kind = "''" if sonos_host == "''" else "sonos"
    return (f"BEAM_TV={tv}\nBEAM_TV_KIND={kind}\nBEAM_TV_HOST={host}\nBEAM_SONOS_NAME={sonos}\n"
            f"BEAM_SONOS_HOST={sonos_host}\nBEAM_SPEAKER_KIND={speaker_kind}\nBEAM_SPEAKER_OPTS={opts}\n"
            f"BEAM_CONFIGURED={configured}\n")


class ConfigContract(unittest.TestCase):
    def setUp(self):
        self.home = harness.Home()
        self.addCleanup(self.home.cleanup)
        self.learned = self.home.root / "state" / "beam" / "learned"

    def write(self, config, learned=None):
        self.home.config.write_bytes(config.encode())
        if learned is not None:
            self.learned.parent.mkdir(parents=True, exist_ok=True)
            self.learned.write_bytes(learned.encode())

    def tv(self, *args, **env):
        return self.home.run("tvcommon", *args, env=env)

    def assertRan(self, p, stdout="", stderr="", code=0):
        self.assertEqual((p.stdout.decode(), p.stderr.decode(), p.returncode), (stdout, stderr, code))

    def test_values_are_read_as_the_shell_reads_them(self):
        self.write("\r\n".join(line for line, _, _ in LINES[:20]) + "\n"
                   + "\n".join(line for line, _, _ in LINES[20:]) + "\n")
        for line, key, want in LINES:
            with self.subTest(line=line):
                p = self.tv("get", key, HOME_X="/home/x y")
                if want is None:
                    self.assertRan(p, code=1)
                else:
                    self.assertRan(p, want + "\n")

    def test_every_line_break(self):
        self.write(BREAKS)
        for i, want in enumerate("xyzwvutsrqp", 1):
            with self.subTest(key=f"A{i}"):
                self.assertRan(self.tv("get", f"A{i}"), want + "\n")

    def test_the_environment_wins_and_empty_is_unset(self):
        self.write("DLNA_PORT=9000\nEMPTY=\n")
        self.assertRan(self.tv("get", "DLNA_PORT"), "9000\n")
        self.assertRan(self.tv("get", "DLNA_PORT", DLNA_PORT="9100"), "9100\n")
        self.assertRan(self.tv("get", "DLNA_PORT", DLNA_PORT=""), "9000\n")
        self.assertRan(self.tv("get", "EMPTY"), code=1)
        self.assertRan(self.tv("get", "MISSING"), code=1)

    def test_the_example_config_sets_nothing(self):
        self.write((ROOT / "examples" / "config").read_text())
        self.assertRan(self.tv("tvs"))
        self.assertRan(self.tv("tvs", "--json"), "[]\n")
        self.assertRan(self.tv("env"), env_lines("''", "''", "''", configured="''"))
        for key in ("BEAM_TV", "DLNA_PORT", "CAST_HWENC", "BEAM_VIDEO_DIRS"):
            self.assertRan(self.tv("get", key), code=1)

    def test_no_config_at_all(self):
        self.home.config.unlink(missing_ok=True)
        self.assertRan(self.tv("tvs", "--json"), "[]\n")
        self.assertRan(self.tv("speakers", "--json"), "[]\n")

    def test_the_learned_file_under_the_config_field_by_field(self):
        self.write(CONFIG, LEARNED)
        self.assertRan(self.tv("tvs"), TVS)
        self.assertRan(self.tv("tvs", "--json"), TVS_JSON)
        self.assertRan(self.tv("get", "BEAM_TV_bed"), "androidtv 192.168.1.31 mac=22:33\n")
        self.assertRan(self.tv("get", "BEAM_TV_living_room"), "lg 192.168.1.20 mac=aa:bb:cc:dd:ee:ff sonos=arc\n")
        self.assertRan(self.tv("speakers"),
                       "  extra          sonos      10.0.0.50\n  arc            sonos      192.168.1.40\n")
        self.assertRan(self.tv("speakers", "--json"),
                       '[{"name": "extra", "kind": "sonos", "host": "10.0.0.50"}, '
                       '{"name": "arc", "kind": "sonos", "host": "192.168.1.40"}]\n')

    def test_a_tvs_own_name_field_wins(self):
        # {"name": key} | parse_tv(value): name= in the value is the TV's name, and current
        # is matched on it; a current= field keeps its place in the JSON
        self.write('BEAM_TV=foo\nBEAM_TV_foo="lg 1.2.3.4 name=bar current=x"\nBEAM_TV_baz="dlna 1.2.3.5"\n')
        self.assertRan(self.tv("tvs"), "* bar            lg         1.2.3.4\n  baz            dlna       1.2.3.5\n")
        self.assertRan(self.tv("tvs", "--json"),
                       '[{"name": "bar", "current": true, "kind": "lg", "host": "1.2.3.4"}, '
                       '{"name": "baz", "kind": "dlna", "host": "1.2.3.5", "current": false}]\n')

    def test_a_config_that_isnt_utf8(self):
        # Python's UnicodeDecodeError is a ValueError: status 2, its own text
        self.home.config.write_bytes(b"# ok\nA=\xff\n")
        err = "beam: utf-8' codec can't decode byte 0xff in position 7: invalid start byte\n"
        for args in (["tvs"], ["tvs", "--json"], ["speakers"], ["get", "A"], ["env"]):
            with self.subTest(args=args):
                self.assertRan(self.tv(*args), stderr=err, code=2)

    def test_picking_a_tv_and_a_speaker(self):
        self.write(CONFIG, LEARNED)
        cases = [
            ([], env_lines("bed", "androidtv", "192.168.1.31")),
            (["--tv", "living"], env_lines("living_room", "lg", "192.168.1.20", "arc", "192.168.1.40")),
            (["--tv", "samsung"], env_lines("learned_only", "samsung", "10.0.0.7")),
            (["--sonos", "arc"], env_lines("bed", "androidtv", "192.168.1.31", "arc", "192.168.1.40")),
            (["--sonos", "10.0.0.50"], env_lines("bed", "androidtv", "192.168.1.31", "extra", "10.0.0.50")),
            (["--sonos", "192.0.2.9"], env_lines("bed", "androidtv", "192.168.1.31", "''", "192.0.2.9")),
            (["--tv", "bed", "--sonos", "extra"], env_lines("bed", "androidtv", "192.168.1.31", "extra", "10.0.0.50")),
            (["--tv", "", "--sonos"], env_lines("bed", "androidtv", "192.168.1.31")),
        ]
        for args, want in cases:
            with self.subTest(args=args):
                self.assertRan(self.tv("env", *args), want)
        self.assertRan(self.tv("env", BEAM_TV="desk"), env_lines("desk", "cec", "auto"))
        self.assertRan(self.tv("env", BEAM_SONOS="arc"), env_lines("bed", "androidtv", "192.168.1.31", "arc",
                                                                   "192.168.1.40"))

    def test_picking_errors(self):
        self.write(CONFIG, LEARNED)
        for args, msg in ((["--tv", "lg"], f"no TV called 'lg' ({KNOWN})"),
                          (["--tv", "nope"], f"no TV called 'nope' ({KNOWN})"),
                          (["--tv", "l"], "no TV called 'l' (several match: living_room, learned_only)"),
                          (["--tv", "it's"], f"no TV called \"it's\" ({KNOWN})"),
                          (["--sonos", "k"], "no speaker called 'k' (known: extra, arc)")):
            with self.subTest(args=args):
                self.assertRan(self.tv("env", *args), stderr=f"beam: {msg}\n", code=2)
        # BEAM_TV naming a TV that's gone: tvs still lists the others, none of them current
        self.assertRan(self.tv("tvs", BEAM_TV="gone"), TVS.replace("* bed", "  bed"))
        self.write("", "")
        self.assertRan(self.tv("env", "--sonos", "x"),
                       stderr="beam: no speaker called 'x' (known: none yet; run: beam setup)\n", code=2)

    def test_a_tv_named_first(self):
        # beam <tv> <command>: a TV's name, or a unique prefix of one; not a kind, and
        # nothing said when it names none (the word is then a command beam doesn't know)
        self.write(CONFIG, LEARNED)
        for word, name in (("bed", "bed"), ("living", "living_room"), ("Living Room", "living_room"),
                           ("learned", "learned_only"), ("de", "desk")):
            with self.subTest(word=word):
                self.assertRan(self.tv("tv-named", word), name + "\n")
        for word in ("lg", "l", "nope", ""):
            with self.subTest(word=word):
                self.assertRan(self.tv("tv-named", word), code=1)
        self.assertRan(self.tv("tv-named", "bed", BEAM_TV="desk"), "bed\n")   # not the current one
        self.write("", "")
        self.assertRan(self.tv("tv-named", "bed"), code=1)

    def test_speakers_of_every_kind(self):
        # BEAM_SPEAKER_<name>="<kind> <address> ...": fields in parse_tv's order, kinds by any
        # of their names, a bare
        # address a Sonos, no kind at all "", and BEAM_SPEAKER_ over BEAM_SONOS_ in the
        # first one's place
        self.write('BEAM_SONOS_both=10.0.0.1\nBEAM_SPEAKER_den="Denon 10.0.0.2 pid=7"\n'
                   'BEAM_SPEAKER_amp="yamaha amp.local zone=zone2 port=8080"\nBEAM_SPEAKER_bare=10.0.0.4\n'
                   'BEAM_SPEAKER_odd="zone=x"\nBEAM_SPEAKER_cc="nest 10.0.0.6"\nBEAM_SPEAKER_both="heos 10.0.0.9"\n'
                   'BEAM_SPEAKER_k1="heos"\nBEAM_SPEAKER_Bad="heos 1.1.1.1"\n'
                   'BEAM_TV_tv="lg 10.0.0.20 speaker=den cast=abc"\nBEAM_TV_old="lg 10.0.0.21 sonos=both speaker=amp"\n')
        self.assertRan(self.tv("speakers"),
                       "  both           heos       10.0.0.9\n  den            heos       10.0.0.2\n"
                       "  amp            musiccast  amp.local\n  bare           sonos      10.0.0.4\n"
                       "  odd                       \n  cc             chromecast 10.0.0.6\n"
                       "  k1             heos       \n")
        self.assertRan(self.tv("speakers", "--json"),
                       '[{"name": "both", "kind": "heos", "host": "10.0.0.9"}, '
                       '{"name": "den", "pid": "7", "kind": "heos", "host": "10.0.0.2"}, '
                       '{"name": "amp", "zone": "zone2", "port": "8080", "kind": "musiccast", "host": "amp.local"}, '
                       '{"name": "bare", "kind": "sonos", "host": "10.0.0.4"}, {"name": "odd", "zone": "x", "kind": ""}, '
                       '{"name": "cc", "kind": "chromecast", "host": "10.0.0.6"}, {"name": "k1", "kind": "heos"}]\n')
        self.assertRan(self.tv("tvs"), "* tv             lg         10.0.0.20        speaker=den  cast=abc\n"
                                       "  old            lg         10.0.0.21        sonos=both  speaker=amp\n")
        cases = [
            ([], env_lines("tv", "lg", "10.0.0.20", "den", "10.0.0.2", speaker_kind="heos", opts="pid=7")),
            (["--tv", "old"], env_lines("old", "lg", "10.0.0.21", "amp", "amp.local", speaker_kind="musiccast",
                                        opts="'zone=zone2 port=8080'")),
            (["--sonos", "10.0.0.9"], env_lines("tv", "lg", "10.0.0.20", "both", "10.0.0.9", speaker_kind="heos")),
            (["--sonos", "heos:10.0.0.2"], env_lines("tv", "lg", "10.0.0.20", "den", "10.0.0.2", speaker_kind="heos",
                                                     opts="pid=7")),
            (["--sonos", "musiccast:10.0.0.2"], env_lines("tv", "lg", "10.0.0.20", "''", "10.0.0.2",
                                                          speaker_kind="musiccast")),
            (["--sonos", "Marantz:recv-1.lan"], env_lines("tv", "lg", "10.0.0.20", "''", "recv-1.lan",
                                                          speaker_kind="heos")),
            (["--sonos", "yamaha:fe80:0::1"], env_lines("tv", "lg", "10.0.0.20", "''", "fe80::1",
                                                        speaker_kind="musiccast")),
            (["--sonos", "10.0.0.99"], env_lines("tv", "lg", "10.0.0.20", "''", "10.0.0.99")),
            (["--sonos", "am"], env_lines("tv", "lg", "10.0.0.20", "amp", "amp.local", speaker_kind="musiccast",
                                          opts="'zone=zone2 port=8080'")),
        ]
        for args, want in cases:
            with self.subTest(args=args):
                self.assertRan(self.tv("env", *args), want)
        self.assertRan(self.tv("env", BEAM_SPEAKER="bare", BEAM_SONOS="den"),
                       env_lines("tv", "lg", "10.0.0.20", "bare", "10.0.0.4"))
        self.assertRan(self.tv("env", "--sonos", "sonos:010.0.0.1"),  # not an IP address, but a host name
                       env_lines("tv", "lg", "10.0.0.20", "''", "010.0.0.1"))
        # the message loses its last quote, as tvcommon's str(e).strip("'") does
        for want, msg in (("heos:a..b", "not a host name or IP address: 'a..b"),
                          ("heos:-x", "not a host name or IP address: '-x"),
                          ("foo:10.0.0.1", "no speaker called 'foo:10.0.0.1' "
                                           "(known: both, den, amp, bare, odd, cc, k1)")):
            with self.subTest(want=want):
                self.assertRan(self.tv("env", "--sonos", want), stderr=f"beam: {msg}\n", code=2)

    def test_a_speaker_link_in_the_config_replaces_the_learned_one(self):
        # speaker= and sonos= are one setting: the config's, however spelled, wins whole
        self.write('BEAM_TV_a="lg 1.1.1.1 speaker=den"\nBEAM_TV_b="lg 1.1.1.2 mac=m"\nBEAM_TV_c="lg 1.1.1.3 sonos="\n',
                   'BEAM_TV_a="lg 9.9.9.1 sonos=old mac=x"\nBEAM_TV_b="lg 9.9.9.2 sonos=old speaker=s"\n'
                   'BEAM_TV_c="lg 9.9.9.3 speaker=s"\n')
        self.assertRan(self.tv("get", "BEAM_TV_a"), "lg 1.1.1.1 mac=x speaker=den\n")
        self.assertRan(self.tv("get", "BEAM_TV_b"), "lg 1.1.1.2 sonos=old speaker=s mac=m\n")
        self.assertRan(self.tv("get", "BEAM_TV_c"), "lg 1.1.1.3 speaker=s\n")

    def test_quoting_in_env(self):
        self.write("BEAM_TV_q=\"lg it's\"\nBEAM_TV_u=\"lg café:1\"\nBEAM_TV_s=\"lg a@b%c+d:f,g.h/i-j_k\"\n")
        self.assertRan(self.tv("env"), env_lines("q", "lg", "'it'\"'\"'s'"))
        self.assertRan(self.tv("env", "--tv", "u"), env_lines("u", "lg", "'café:1'"))
        self.assertRan(self.tv("env", "--tv", "s"), env_lines("s", "lg", "a@b%c+d:f,g.h/i-j_k"))

    def test_json_escapes_like_python(self):
        self.write('BEAM_TV_u="lg hé\U0001f4fa mac=\\"x\\\\y\\"\tsonos=\x01"\n')
        self.assertRan(self.tv("tvs", "--json"),
                       '[{"name": "u", "mac": "\\"x\\\\y\\"", "sonos": "\\u0001", "kind": "lg", '
                       '"host": "h\\u00e9\\ud83d\\udcfa", "current": true}]\n')

    def test_slug(self):
        for args, want in ((["Living Room!"], "living_room"), (["", "dflt"], "dflt"), (["ÄÖ"], "ao"),
                           (["غرفة"], "tv"), (["Küche"], "kuche"), (["ﬁlm ＴＶ"], "film_tv"),
                           (["Ǿ ŀ ŋ ǽ ſ ƒ Ǳ ǉ ǌ"], "o_l_n_ae_s_f_dz_lj_nj"), (["📺 tv"], "tv"),
                           (["a" * 30 + " b"], "a" * 24), (["__x__"], "x"), (["x" * 23 + " y"], "x" * 23)):
            with self.subTest(args=args):
                self.assertRan(self.tv("slug", *args), want + "\n")

    def test_usage(self):
        for args in (["tvs", "x"], ["bogus"], [], ["get"], ["slug", "a", "b", "c"]):
            with self.subTest(args=args):
                self.assertRan(self.tv(*args), stderr=USAGE, code=2)
