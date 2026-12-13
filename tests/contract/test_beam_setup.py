"""beam setup, beam firewall and beam wait-tv. Part A1 of Go core phase 8 (#103), for part A4;
see beam_harness.py.

setup runs on the discovery lab's network, as beam discover does in test_beam_discover.py, with
the LG simulator there for the TV that has to be paired. What it asks is answered on a terminal
(on_a_terminal.py); without one it takes the answer that asks least of people, and never waits.
The menu and the bar run it in a terminal, and people run it from scripts with an address.

Pairing a Samsung or an Android TV is its tool's (test_beam_samsung.py, test_beam_androidtv.py,
and the emulator tests), and HDMI-CEC's offer is in test_beam_cec.py.
"""
import functools
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import threading
import time
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import androidtv_harness as atv  # noqa: E402
import harness  # noqa: E402,F401  (it sets BEAM_NO_DISCOVERY for every tool)
import lg_harness  # noqa: E402
from beam_harness import LGTestCase  # noqa: E402
from test_beam_discover import (BRAVIA, CHROMECAST, RENDERER, SAMSUNG, SEARCHING,  # noqa: E402
                                DiscoverTestCase, cast_answer, description, upnp)

ON_A_TERMINAL = str(pathlib.Path(__file__).resolve().parent / "on_a_terminal.py")
SEARCH = "searching the network for TVs and speakers...\n"
LG_IP, LG_NAME = "192.0.2.10", "LG webOS TV OLED55C1PVA"
ARC = upnp("192.0.2.16", RENDERER, description("192.0.2.16 - Sonos Arc", "Sonos, Inc.", "Sonos Arc",
                                               extra="<roomName>Living Room</roomName>"))
KIT = upnp("192.0.2.18", RENDERER, description("Kit", "Yamaha Corporation", "MusicCast 20", extra=(
    "<yamaha:X_device><yamaha:X_yxcControlURL>/YamahaExtendedControl/v1/</yamaha:X_yxcControlURL></yamaha:X_device>")))
DEN = upnp("192.0.2.17", "urn:schemas-denon-com:device:ACT-Denon:1", description("Den", "Denon", "AVR"))
BRAVIA_ROW = "  1) Bravia — 192.0.2.9  (casting only)"


def sim_env():
    return {k: v for k, v in os.environ.items() if k in ("PATH", "HOME", "UV_OFFLINE")} | lg_harness.uv_dirs()


@functools.cache
def simulator():
    """The LG simulator's command. uv fetches its libraries here, as the lab has no internet."""
    argv = lg_harness.sim_argv()
    p = subprocess.run([*argv, "--help"], env=sim_env(), capture_output=True, text=True, timeout=120, check=False)
    if p.returncode:
        lg_harness.skip_or_fail(f"the LG simulator doesn't run: {p.stderr.strip()[-300:]}")
    return argv


class SetupTestCase(DiscoverTestCase):
    part = "setup"
    core = True   # an LG TV's pairing

    def setUp(self):
        super().setUp()
        (self.home.bin / "cec-client").unlink()   # no HDMI-CEC here
        self.sudo = self.home.root / "sudo-runs"
        for tool in ("sudo", "ufw", "systemctl", "omarchy"):   # stand-ins only (ufw(), below), never this computer's
            self.assertIsNone(shutil.which(tool, path=self.home.env["PATH"]), tool)

    def setup(self, *args, devices=(), answers=None, env=None):
        """beam setup <args>, on a terminal when there are answers: what's on it is in stdout."""
        argv = self.home.argv("setup", *args)
        if answers is not None:
            argv = [sys.executable, "-B", ON_A_TERMINAL, json.dumps(answers), *argv]
        p, self.heard = self.lab.run(argv, self.home.environ({"BEAM_NO_DISCOVERY": "", **(env or {})}), devices,
                                     cwd=self.home.root, timeout=100)
        return p

    def did(self, p, out, err="", code=0):
        self.check(p, code, out, err, ("setup",))

    def lg(self, pairing="accept"):
        return {"ip": LG_IP, "run": {"argv": [*simulator(), "--host", LG_IP, "--pairing", pairing],
                                     "env": sim_env() | {"UV_OFFLINE": "1"}, "ready": "LG webOS simulator on"}}

    def ufw(self, rules=""):
        """ufw running with these rules, and a sudo that notes what it's asked to run."""
        (self.home.root / "rules").write_text(rules)
        self.home.stub("ufw", "exit 1")   # only root runs it
        self.home.stub("systemctl", '[ "$*" = "is-active -q ufw" ]')
        self.home.stub("sudo", f'echo "$*" >> "{self.sudo}"\n'
                               f'[ "$*" = "cat /etc/ufw/user.rules" ] && cat "{self.home.root}/rules"\nexit 0')


class Setup(SetupTestCase):
    def test_one_tv(self):
        self.did(self.setup(devices=[BRAVIA]),
                 f"{SEARCH}\n{BRAVIA_ROW}\n\n\n* dlna           dlna       192.0.2.9\n\ndone. Try: beam status\n",
                 "setting up Bravia (192.0.2.9) as dlna\nBravia can be cast to (beam cast <file|url>) but not controlled\n")
        self.assertEqual(self.conf(), "BEAM_TV_dlna='dlna 192.0.2.9'\nBEAM_TV=dlna\n")

    def test_an_lg_tv_is_paired(self):
        p = self.setup(LG_IP, devices=[self.lg(), BRAVIA])
        self.did(p, re.compile(rf"\A{re.escape(SEARCH)}\n  1\) {LG_NAME} — {LG_IP}  \(LG webOS: full control\)\n\n\n"
                               rf"\* lg             lg         {LG_IP}( +mac=\S+)?\n\ndone\. Try: beam status\n\Z"),
                 re.compile(rf"\Asetting up {LG_NAME} \({LG_IP}\) as lg\nconnecting \(if the TV asks whether to allow "
                            r"this machine, accept it\)\.\.\.\n"))
        key = self.home.keys / "lg.lg-client-key"
        self.assertEqual(key.stat().st_mode & 0o777, 0o600)
        self.assertIn("\nBEAM_TV=lg\n", "\n" + self.conf())

    def test_a_tv_that_refuses_is_forgotten(self):
        before = 'BEAM_TV=box\nBEAM_TV_den="dlna 192.0.2.41"\nBEAM_TV_box="dlna 192.0.2.40"\n'
        self.write(before)
        p = self.setup(LG_IP, devices=[self.lg("deny")])
        self.assertEqual(p.returncode, 1)
        self.assertTrue(p.stderr.endswith(f"\nbeam: couldn't connect to {LG_NAME}; run beam setup again\n"), p.stderr)
        self.assertEqual(self.conf(), before)   # the current TV too

    def test_a_tv_set_up_before_that_refuses_is_kept(self):
        # Its line, its key and the TVs' order, as they were: it worked until today, say
        before = f"BEAM_TV=box\nBEAM_TV_den='lg {LG_IP} mac=02:00:00:00:00:09 speaker=arc'\nBEAM_TV_box='dlna 192.0.2.40'\n" \
                 "BEAM_SONOS_arc=192.0.2.50\n"
        self.write(before)
        key = self.home.keys / "den.lg-client-key"
        key.parent.mkdir(exist_ok=True)
        key.write_text("one-it-does-not-know")
        p = self.setup(LG_IP, devices=[self.lg("deny")])
        self.assertEqual(p.returncode, 1)
        self.assertIn("[set up as den]", p.stdout)
        self.assertTrue(p.stderr.endswith(f"\nbeam: couldn't connect to {LG_NAME}; run beam setup again\n"), p.stderr)
        self.assertEqual((self.conf(), key.read_text()), (before, "one-it-does-not-know"))

    def test_again_it_keeps_its_name_and_what_was_saved(self):
        self.write('BEAM_TV=box\nBEAM_TV_box="dlna 192.0.2.40"\nBEAM_TV_bedroom="dlna 192.0.2.9 speaker=den"\n'
                   'BEAM_SPEAKER_den="heos 192.0.2.17 pid=5"\n')
        p = self.setup(devices=[BRAVIA, DEN])
        self.assertIn(f"{BRAVIA_ROW}  [set up as bedroom]\n", p.stdout)
        self.assertIn("setting up Bravia (192.0.2.9) as bedroom\n", p.stderr)
        self.assertEqual(p.returncode, 0)
        self.assertIn("* bedroom        dlna       192.0.2.9        speaker=den\n", self.home.beam("tvs").stdout.decode())
        self.assertIn("heos 192.0.2.17 pid=5", self.conf())

    def test_nothing_found(self):
        self.did(self.setup(), SEARCH, "beam: no TV found. Turn the TV on, make sure it's on the same network (not a guest "
                                       "one), then try again, or: beam setup <tv ip>\n", 1)
        self.did(self.setup("192.0.2.30", devices=[BRAVIA]), SEARCH,
                 "beam: 192.0.2.30 didn't answer as a TV or speaker. Is it on, and on this network?\n", 1)
        self.assertFalse(self.home.config.exists() and self.conf())

    def test_several_tvs_and_nobody_to_ask(self):
        self.did(self.setup(devices=[BRAVIA, CHROMECAST]),
                 f"{SEARCH}\n{BRAVIA_ROW}\n  2) Den TV — 192.0.2.14  (Google Cast: casting, volume)\n\n",
                 "beam: found 2 TVs; pick one: beam setup <ip>\n", 1)
        self.assertFalse(self.home.config.exists() and self.conf())

    def test_picking_on_a_terminal(self):
        which = "Which TV? [1-2, or a for all] "
        bravia, cast = "name for Bravia (192.0.2.9)? (one word, like living_room) [dlna] ", \
                       "name for Den TV (192.0.2.14)? (one word, like living_room) [chromecast] "
        for pick, why in (("3", "3"), ("0", "0"), ("", ""), ("x", "x")):
            with self.subTest(pick=pick):
                p = self.setup(devices=[BRAVIA, CHROMECAST], answers=[[which, pick]])
                self.assertEqual(p.returncode, 1)
                self.assertTrue(p.stdout.endswith(f"\nbeam: no TV {why}\n"), p.stdout)
        p = self.setup(devices=[BRAVIA, CHROMECAST], answers=[[which, "2"], [cast, "Den Screen"]])
        self.assertEqual((p.returncode, self.conf()), (0, "BEAM_TV_den_screen='chromecast 192.0.2.14'\nBEAM_TV=den_screen\n"),
                         p.stdout)
        self.write("")
        p = self.setup(devices=[BRAVIA, CHROMECAST], answers=[[which, "a"], [bravia, ""], [cast, ""]])
        self.assertEqual((p.returncode, self.conf()), (0, "BEAM_TV_dlna='dlna 192.0.2.9'\n"
                                                          "BEAM_TV=dlna\nBEAM_TV_chromecast='chromecast 192.0.2.14'\n"))
        self.assertTrue(p.stdout.endswith("\ndone. Commands go to dlna; pick another with: beam -t <name> ..., or: "
                                          "beam use <name>\n"), p.stdout)

    def test_capital_letters_answer_too(self):
        self.ufw()
        ask = "your firewall (ufw) would block casting; allow the TV to reach this machine? (asks for sudo) [Y/n] "
        p = self.setup(devices=[BRAVIA, CHROMECAST], answers=[["Which TV?", "A"], ["name for Bravia", ""],
                                                              ["name for Den TV", ""], [ask, "Y"]])
        self.assertEqual(p.returncode, 0, p.stdout)
        # Each TV is let in, not only the first
        self.assertEqual([r.split(" to any ")[0] for r in self.home.ran(self.sudo) if not r.startswith("cat ")],
                         ["ufw allow from 192.0.2.9", "ufw allow from 192.0.2.14"])

    def test_the_rows_of_every_kind(self):
        samsung = upnp("192.0.2.11", SAMSUNG, description("Q60", "Samsung Electronics", "QE55Q60"), tcp=[8001])
        android = {"ip": "192.0.2.12", "tcp": [6466]}
        both = {"ip": "192.0.2.13", "tcp": [6466], "mdns": cast_answer(uid="f" * 32, name="Attic TV", model="BRAVIA 4K")}
        p = self.setup(devices=[samsung, android, both])
        self.assertEqual(p.returncode, 1)
        rows = [row.split(" — ", 1)[1] for row in p.stdout.splitlines() if " — " in row]
        self.assertEqual(rows, ["192.0.2.11  (Samsung: full control)", "192.0.2.12  (Android/Google TV: full control)",
                                "192.0.2.13  (Android/Google TV: full control, Google Cast)"])

    def test_a_name_thats_taken(self):
        self.write('BEAM_TV_dlna="dlna 192.0.2.40"\n')
        self.assertEqual(self.setup(devices=[BRAVIA]).returncode, 0)
        self.assertIn("\nBEAM_TV_dlna2='dlna 192.0.2.9'\n", self.conf())

    def test_the_speakers_found(self):
        p = self.setup(devices=[BRAVIA, ARC])   # nobody to ask: saved, and the only one linked
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.conf(), "BEAM_TV_dlna='dlna 192.0.2.9 sonos=living_room'\nBEAM_TV=dlna\n"
                                      "BEAM_SONOS_living_room=192.0.2.16\n")
        self.write("")
        p = self.setup(devices=[BRAVIA, ARC, DEN])   # two: which one isn't guessed
        self.assertNotIn("speaker=", self.conf())
        self.assertNotIn("sonos=", self.conf())
        self.assertIn("BEAM_SPEAKER_den='heos 192.0.2.17'\n", self.conf())

    def test_the_speakers_on_a_terminal(self):
        name = ["name for Bravia", ""]
        save = "save the speakers found (Living Room 192.0.2.16, Den 192.0.2.17)? [Y/n] "
        which = "Which speaker plays dlna's sound? [1-2, Enter for the TV's own] "
        p = self.setup(devices=[BRAVIA, ARC, DEN], answers=[name, [save, "n"]])
        self.assertEqual((p.returncode, self.conf()), (0, "BEAM_TV_dlna='dlna 192.0.2.9'\nBEAM_TV=dlna\n"))
        p = self.setup(devices=[BRAVIA, ARC, DEN], answers=[[save, ""], [which, "2"]])
        self.assertIn("  2) den — 192.0.2.17  (heos)\n", p.stdout)
        self.assertIn("BEAM_TV_dlna='dlna 192.0.2.9 speaker=den'\n", self.conf())

    def test_speakers_of_every_kind_saved_once(self):
        p = self.setup(devices=[BRAVIA, KIT, ARC])
        self.assertEqual(p.returncode, 0, (p.stdout, p.stderr))
        self.assertIn("BEAM_SPEAKER_kit='musiccast 192.0.2.18'\n", self.conf())
        first = self.conf()
        ask = "Which speaker plays dlna's sound? [1-2, Enter for the TV's own] "
        p = self.setup(devices=[BRAVIA, KIT, ARC], answers=[[ask, "0"]])
        self.assertNotIn("save the speakers found", p.stdout)   # they're saved
        self.assertEqual((p.returncode, self.conf()), (0, first))   # 0 is none of them
        self.setup(devices=[BRAVIA, KIT, ARC], answers=[[ask, "1"]])
        linked = self.conf()
        self.assertRegex(linked, "dlna 192.0.2.9 (sonos|speaker)=")
        p = self.setup(devices=[BRAVIA, KIT, ARC], answers=[])
        self.assertNotIn("Which speaker", p.stdout)   # it has one
        self.assertEqual((p.returncode, self.conf()), (0, linked))

    def test_two_speakers_in_one_room(self):
        other = upnp("192.0.2.19", RENDERER, description("192.0.2.19 - Sonos One", "Sonos, Inc.", "Sonos One",
                                                         extra="<roomName>Living Room</roomName>"))
        self.assertEqual(self.setup(devices=[ARC, other]).returncode, 0)
        self.assertEqual(self.conf(), "BEAM_SONOS_living_room=192.0.2.16\nBEAM_SONOS_living_room2=192.0.2.19\n")

    def test_with_no_new_tv_only_the_current_one_is_asked_about(self):
        self.write('BEAM_TV=box\nBEAM_TV_box="dlna 192.0.2.40"\nBEAM_TV_attic="dlna 192.0.2.41"\n')
        p = self.setup(devices=[ARC], answers=[["save the speakers found", "Y"], ["send box's volume and mute to the speaker "
                                                                                  "living_room? [Y/n] ", "n"]])
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertNotIn("attic's", p.stdout)
        self.assertNotIn("sonos=", self.conf())

    def test_speakers_only(self):
        self.did(self.setup(devices=[ARC]), f"{SEARCH}found speakers but no TV (a TV that's off doesn't answer)\n\n\n"
                 "done. No TV is set up yet to send its volume to a speaker: turn it on, then beam setup again\n")
        self.assertEqual(self.conf(), "BEAM_SONOS_living_room=192.0.2.16\n")
        self.write('BEAM_TV=box\nBEAM_TV_box="dlna 192.0.2.40"\n')   # the TV set up before is off
        self.assertEqual(self.setup(devices=[ARC]).returncode, 0)
        self.assertIn("BEAM_TV_box='dlna 192.0.2.40 sonos=living_room'\n", self.conf())

    def test_a_current_tv_thats_gone_doesnt_stop_it(self):
        self.write('BEAM_TV=garage\nBEAM_TV_box="dlna 192.0.2.40"\n')
        self.assertEqual(self.setup(devices=[BRAVIA]).returncode, 0)
        self.assertIn("BEAM_TV=dlna\n", self.conf())

    def test_a_read_only_config_gets_the_lines_to_add(self):
        real = self.read_only("DLNA_PORT=8765\n")
        p = self.setup(devices=[BRAVIA])
        self.assertIn(f"\n{self.home.config} is managed by another tool, so this was saved in {self.home.learned}.\n"
                      "To keep it with your config, add these lines there:\n"
                      "  BEAM_TV_dlna='dlna 192.0.2.9'\n  BEAM_TV=dlna\n", p.stdout)
        self.assertEqual((p.returncode, real.read_text()), (0, "DLNA_PORT=8765\n"))

    def test_the_firewall(self):
        self.ufw()
        p = self.setup(devices=[BRAVIA])
        self.assertIn("\nyour firewall (ufw) may block casting; to let the TV in, run: beam firewall\n", p.stdout)
        self.assertEqual(self.home.ran(self.sudo), [])   # nothing as root without asking
        ask = "your firewall (ufw) would block casting; allow the TV to reach this machine? (asks for sudo) [Y/n] "
        self.setup(devices=[BRAVIA], answers=[[ask, "n"]])
        self.assertEqual(self.home.ran(self.sudo), [])
        self.setup(devices=[BRAVIA], answers=[[ask, "y"]])
        self.assertEqual(self.home.ran(self.sudo)[-1],
                         "ufw allow from 192.0.2.9 to any port 8765 comment beam: beam cast (tcp+udp 8765)")

    def test_the_bar_widget_is_offered(self):
        asked = self.home.root / "omarchy-runs"
        self.home.stub("omarchy", f'echo "$*" >> "{asked}"\n[ "$1 $2" = "plugin list" ] && echo "[]"\nexit 0')
        repo = "https://github.com/eyadsibai/omarchy-beam-plugin"
        ask = f"add Beam's widget to the Omarchy bar? (omarchy plugin add {repo} --enable) [Y/n] "
        self.setup(devices=[BRAVIA])   # nobody to ask
        self.assertEqual(self.home.ran(asked), [])
        self.setup(devices=[BRAVIA], answers=[[ask, "n"]])
        self.assertEqual(self.home.ran(asked), ["plugin list --json"])
        self.setup(devices=[BRAVIA], answers=[[ask, ""]])
        self.assertEqual(self.home.ran(asked)[1:], ["plugin list --json", f"plugin add {repo} --enable"])

    def test_a_bar_widget_thats_there_but_off(self):
        asked = self.home.root / "omarchy-runs"
        self.home.stub("omarchy", f'echo "$*" >> "{asked}"\n[ "$1 $2" = "plugin list" ] || exit 1\n'
                                  'echo \'[{"id": "eyad.beam", "enabled": false}]\'')
        ask = "put Beam's widget on the Omarchy bar? (omarchy plugin enable eyad.beam) [Y/n] "
        p = self.setup(devices=[BRAVIA], answers=[["name for Bravia", ""], [ask, "Y"]])
        self.assertEqual(p.returncode, 0, (p.stdout, p.stderr))
        self.assertEqual(self.home.ran(asked), ["plugin list --json", "plugin enable eyad.beam"])
        self.assertIn("beam: that didn't work; try: omarchy plugin enable eyad.beam\n", p.stdout)
        self.assertEqual(p.returncode, 0)
        self.home.stub("omarchy", f'echo "$*" >> "{asked}"\necho \'[{{"id": "eyad.beam", "enabled": true}}]\'')
        self.assertNotIn("widget", self.setup(devices=[BRAVIA], answers=[]).stdout)
        asked.unlink()
        # Its output in a file: there's nobody to see the question
        to_a_file = ["sh", "-c", f'exec "$@" >"{self.home.root}/out"', "sh", *self.home.argv("setup")]
        p, _ = self.lab.run([sys.executable, "-B", ON_A_TERMINAL, "[]", *to_a_file],
                            self.home.environ({"BEAM_NO_DISCOVERY": ""}), [BRAVIA], cwd=self.home.root, timeout=100)
        self.assertEqual((p.returncode, self.home.ran(asked)), (0, []), p.stdout)

    def test_help_searches_nothing(self):
        p = self.setup("--help", devices=[BRAVIA])
        self.did(p, re.compile(r"\Abeam setup \[ip\] "))
        self.assertEqual(self.heard["192.0.2.9"]["ssdp"], [])


CAST_ID = "ffffffff-ffff-ffff-ffff-ffffffffffff"


class AndroidTV(SetupTestCase):
    """Pairing the simulated Android TV (core/cmd/atv-sim) by the code it shows, and adb's offer."""

    IP = "192.0.2.12"
    CODE = ["code: ", {"get": f"http://{IP}:6470/_sim/state", "key": "code"}]
    NAME = ["name for Attic TV (192.0.2.12)? (one word, like living_room) [androidtv] ", "attic"]
    ADB = "also turn on network debugging (ADB) on Attic TV? Optional: it adds screenshots, the installed apps, " \
          "what's playing and seeking [y/N] "

    def setUp(self):
        super().setUp()
        atv.python_androidtv()
        uv = self.home.bin / "uv"
        uv.unlink()
        uv.symlink_to(shutil.which("uv"))
        self.home.stub("androidtv", f'exec "{atv.ANDROIDTV}" "$@"')
        self.home.env.update(lg_harness.uv_dirs(), UV_OFFLINE="1")

    def tv(self):
        argv = [atv.sim_binary(), "--host", self.IP, "--api-port", "6466", "--pair-port", "6467", "--control-port", "6470"]
        return {"ip": self.IP, "mdns": cast_answer(uid="f" * 32, name="Attic TV", model="BRAVIA 4K"),
                "run": {"argv": argv, "env": {}, "ready": "api_port"}}

    LINE = f"BEAM_TV_attic='androidtv {IP} mac=02:00:00:00:00:40 cast={CAST_ID}'\n"

    def test_pairing(self):
        p = self.setup(devices=[self.tv()], answers=[self.NAME, self.CODE, [self.ADB, ""]])
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertRegex(p.stdout, r"\npairing: the TV shows a code; type it here\n"
                                   r"pairing with BRAVIA 4K VH2\. The TV shows a 6-character code\.\n"
                                   r"code: [0-9A-F]{6}\npaired\.\nalso turn on")
        self.assertEqual(self.conf(), self.LINE + "BEAM_TV=attic\n")

    def test_casting_over_dlna_is_kept(self):
        # cast=no is the user's choice; another id is an old one's
        for cast, want in (("no", "no"), ("f0", CAST_ID)):
            with self.subTest(cast=cast):
                self.write(f"BEAM_TV=attic\nBEAM_TV_attic='androidtv {self.IP} cast={cast}'\n")
                p = self.setup(devices=[self.tv()], answers=[self.CODE, [self.ADB, "n"]])
                self.assertEqual(p.returncode, 0, p.stdout)
                self.assertIn(f" cast={want} ", self.conf())

    def test_codes_that_are_wrong(self):
        p = self.setup(devices=[self.tv()], answers=[self.NAME, *[["code: ", "ABCDEF"]] * 3])
        self.assertEqual(p.returncode, 1)
        self.assertEqual(p.stdout.count("that code didn't match; try again\n"), 3, p.stdout)
        self.assertTrue(p.stdout.endswith("\nbeam: pairing didn't finish; run beam setup again\n"), p.stdout)
        self.assertNotIn("BEAM_TV", self.conf())

    def test_adb(self):
        p = self.setup(devices=[self.tv()], answers=[self.NAME, self.CODE, [self.ADB, "y"], ["[y/N] ", "\x04"]])
        self.assertIn("\nNetwork debugging (ADB) is optional. It adds", p.stdout)
        self.assertEqual(p.returncode, 0, p.stdout)   # the TV is set up all the same
        self.assertIn("skipped; any time later: beam -t attic tv adb setup\n", p.stdout)
        self.assertEqual(self.conf(), self.LINE + "BEAM_TV=attic\n")

    # Not Ctrl-C: today's androidtv goes on waiting for the code's Enter after it
    ENDS = {"the end of input": ("\x04", 1), "SIGTERM": ({"signal": 15}, 143), "a closed terminal": ({"signal": 1}, 129)}

    def test_one_set_up_before_is_kept_however_it_ends(self):
        old = f'BEAM_TV=box\nBEAM_TV_attic="androidtv {self.IP} mac=02:00:00:00:00:09 speaker=den"\n' \
              'BEAM_TV_box="dlna 192.0.2.40"\n'
        for name, (end, code) in self.ENDS.items():
            with self.subTest(end=name):
                self.write(old)
                p = self.setup(devices=[self.tv()], answers=[["code: ", end]])
                self.assertEqual((p.returncode, self.conf()), (code, old), p.stdout)

    def test_today_a_signal_leaves_a_new_one_half_set_up(self):
        # A fault of the bash beam's, which part A4 puts right: the TV isn't paired, and it's the current one
        p = self.setup(devices=[self.tv()], answers=[self.NAME, ["code: ", {"signal": 15}]])
        self.assertEqual((p.returncode, self.conf()), (143, f"BEAM_TV_attic='androidtv {self.IP}'\nBEAM_TV=attic\n"), p.stdout)


class Firewall(SetupTestCase):
    """What's asked of ufw through sudo, word for word: people are shown it. In the lab, which
    hides this computer's own rules."""

    RULE = "### tuple ### allow any 8765 0.0.0.0/0 any 192.0.2.9 in comment=00\n"
    ADD = "ufw allow from 192.0.2.9 to any port 8765 comment beam: beam cast (tcp+udp 8765)"

    def setUp(self):
        super().setUp()
        self.write('BEAM_TV_box="dlna 192.0.2.9"\nBEAM_TV_desk="cec auto"\nBEAM_TV=box\n')

    def run_it(self, *args, out, err="", code=0, sudo=(), env=None):
        self.sudo.unlink(missing_ok=True)
        p, _ = self.run_in_lab(*args, env={"BEAM_NO_DISCOVERY": "1", **(env or {})})
        self.check(p, code, out, err, args)
        self.assertEqual([r for r in self.home.ran(self.sudo) if not r.startswith("cat ")], list(sudo))

    def test_letting_the_tv_in_and_out(self):
        self.ufw()
        self.run_it("firewall", sudo=[self.ADD], out="adding:   beam cast (tcp+udp 8765)\n"
                                                     "done. 192.0.2.9 can now reach this machine for casting.\n")
        self.run_it("firewall", "remove", out="")
        self.run_it("firewall", env={"DLNA_PORT": "8799"}, sudo=[self.ADD.replace("8765", "8799")],
                    out=re.compile(r"\Aadding:   beam cast \(tcp\+udp 8799\)\n"))
        self.ufw(self.RULE)
        self.run_it("firewall", out="ok:       beam cast (tcp+udp 8765)\n")
        self.run_it("firewall", "remove", sudo=["ufw delete allow from 192.0.2.9 to any port 8765"],
                    out="removing: beam cast (tcp+udp 8765)\n")
        self.ufw("### tuple ### allow any any 0.0.0.0/0 any 192.0.2.9 in\n")
        self.run_it("firewall", out="the firewall already allows everything from 192.0.2.9\n")

    def test_another_tvs_rule_isnt_this_ones(self):
        self.ufw(self.RULE.replace("192.0.2.9 ", "192.0.2.99 "))
        self.run_it("firewall", sudo=[self.ADD], out=re.compile(r"\Aadding: "))

    def test_nothing_to_do(self):
        self.ufw()
        self.run_it("-t", "desk", "firewall", out="desk is controlled over HDMI-CEC, with no network, so there's nothing "
                                                  "to let through.\n")
        self.home.stub("systemctl", "exit 3")
        self.run_it("firewall", out="ufw isn't running, so nothing is blocked.\n")

    def test_today_a_ufw_that_fails_goes_unsaid(self):
        # A fault of the bash beam's, which part A4 puts right: it doesn't say done, nor that it isn't
        self.ufw()
        self.home.stub("sudo", f'echo "$*" >> "{self.sudo}"\n[ "$1" = cat ] || exit 1')
        self.run_it("firewall", sudo=[self.ADD], out="adding:   beam cast (tcp+udp 8765)\n")

    def test_usage(self):
        self.run_it("firewall", "open", code=1, out="", err="beam: usage: beam firewall [remove]\n")


class WaitTV(LGTestCase):
    part = "setup"

    def test_a_tv_that_comes_up(self):
        self.tv.set(power="off")
        timer = threading.Timer(3, lambda: self.tv.set(power="Active"))
        timer.start()
        self.addCleanup(timer.join)
        self.ok("wait-tv", "40", out="waiting for the TV (up to 40s)...\n")
        self.assertFalse(timer.is_alive())   # not before it was up

    def test_one_that_doesnt(self):
        self.tv.set(power="off")
        start = time.monotonic()
        self.fails("wait-tv", "1", out="waiting for the TV (up to 1s)...\n", err="beam: TV didn't come up within 1s\n")
        self.assertLess(time.monotonic() - start, 18)   # 1 s, and the last time it asked the TV

    def test_how_long_by_default(self):
        self.ok("wait-tv", out="waiting for the TV (up to 40s)...\n")


class HandedBack(SetupTestCase):
    """Until beam-core has them, the bash beam does these, beam-core beside it or not."""

    hands_back = True

    def test_the_bash_beam_does_them(self):
        left = []
        for env in ({}, {"BEAM_NO_CORE": "1"}):
            self.write("")
            p = self.setup(devices=[BRAVIA], env=env)
            left.append((p.returncode, p.stdout, p.stderr, self.conf()))
        self.assertEqual(left[0], left[1])
        self.assertEqual(left[0][0], 0)
        self.assertIn(SEARCH, left[0][1])
        self.assertNotIn(SEARCHING, left[0][2])
        self.assertIn("setup", self.home.ran(self.home.bash_log))


if __name__ == "__main__":
    unittest.main()
