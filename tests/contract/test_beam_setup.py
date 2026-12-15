"""beam setup, beam firewall and beam wait-tv. Part A1 of Go core phase 8 (#103), for part A4;
see beam_harness.py.

setup runs on the discovery lab's network, as beam discover does in core/internal/contract/discover, with
the LG simulator there for the TV that has to be paired. What it asks is answered on a terminal
(on_a_terminal.py); without one it takes the answer that asks least of people, and never waits.
The menu and the bar run it in a terminal, and people run it from scripts with an address.

Pairing a Samsung or an Android TV is beam-core's (core/internal/contract/samsung and androidtv,
and the emulator tests), and HDMI-CEC's offer is in core/internal/contract/cec.
"""
import atexit
import functools
import html
import json
import os
import pathlib
import re
import shutil
import struct
import subprocess
import sys
import threading
import time
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import androidtv_harness as atv  # noqa: E402
import harness  # noqa: E402  (it sets BEAM_NO_DISCOVERY for every tool)
import lg_harness  # noqa: E402
import samsung_harness as samsung  # noqa: E402
from beam_harness import BeamTestCase, LGTestCase, skip_or_fail  # noqa: E402
from discovery_lab import Lab, NoLab  # noqa: E402

# The discovery lab and its devices, as the Go suite of beam discover has them too
# (core/internal/contract/discover)
RENDERER = "urn:schemas-upnp-org:device:MediaRenderer:1"
SAMSUNG = "urn:samsung.com:device:RemoteControlReceiver:1"
SEARCHING = "searching the network...\n"
ON = {"BEAM_NO_DISCOVERY": ""}   # only ever inside the lab
UID = "0123456789abcdef0123456789abcdef"

_lab = None


def lab():
    """The network, made on first use and shared by the run."""
    global _lab
    if _lab is None:
        if not sys.platform.startswith("linux"):
            raise unittest.SkipTest("the discovery lab needs Linux's network namespaces")
        try:
            _lab = Lab()
        except NoLab as e:
            skip_or_fail(str(e))
        atexit.register(_lab.close)
    return _lab


def description(name="", maker="", model="", services=("AVTransport", "RenderingControl"), extra=""):
    """A UPnP device description; name, maker and model go in as they are."""
    return ('<?xml version="1.0"?><root xmlns="urn:schemas-upnp-org:device-1-0"><device>'
            f"<friendlyName>{name}</friendlyName><manufacturer>{maker}</manufacturer><modelName>{model}</modelName>{extra}"
            "<serviceList>" + "".join(f"<service><serviceType>urn:schemas-upnp-org:service:{s}:1</serviceType></service>"
                                      for s in services) + "</serviceList></device></root>")


def upnp(ip, st, page, server="Linux UPnP/1.0 lab/1.0", **more):
    return {"ip": ip, "ssdp": [{"st": st, "location": "/dd.xml", "server": server}], "pages": {"/dd.xml": page}, **more}


def dns_name(name):
    return b"".join(bytes([len(p)]) + p.encode() for p in name.split(".")) + b"\0"


def cast_answer(uid=UID, name="Den TV", model="Chromecast", caps="4101", port=8009):
    """A Google Cast device's mDNS answer, as hex: PTR, then its TXT and SRV."""
    service = "_googlecast._tcp.local"
    inst = dns_name(f"{model.replace(' ', '-')}-{uid}.{service}")

    def record(owner, kind, data):
        return owner + struct.pack(">HHIH", kind, 1, 120, len(data)) + data
    txt = b"".join(bytes([len(t)]) + t for t in (f"id={uid}".encode(), f"md={model}".encode(), f"fn={name}".encode(),
                                                 f"ca={caps}".encode()))
    return (struct.pack(">6H", 0, 0x8400, 0, 1, 0, 2) + record(dns_name(service), 12, inst) + record(inst, 16, txt)
            + record(inst, 33, struct.pack(">3H", 0, 0, port) + dns_name("cast.local"))).hex()


BRAVIA = upnp("192.0.2.9", RENDERER, description("Bravia", "Sony", "KD-55"))
CHROMECAST = {"ip": "192.0.2.14", "mdns": cast_answer()}


class DiscoverTestCase(BeamTestCase):
    part = "discover"
    core = True   # the search is beam-core's alone, for the bash beam too

    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        cls.lab = lab()

    def run_in_lab(self, *args, devices=(), env=None, **kw):
        """beam <args> on the lab's network: (the run, what each device heard)."""
        return self.lab.run(self.home.argv(*args), self.home.environ({**ON, **(env or {})}), devices,
                            cwd=self.home.root, **kw)

    def discover(self, *devices, env=None):
        """What beam discover --json finds, and what each device heard."""
        p, heard = self.run_in_lab("discover", "--json", devices=devices, env=env)
        self.check(p, 0, p.stdout, SEARCHING, ("discover", "--json"))
        return json.loads(p.stdout), heard

    def check(self, p, code, out, err, args):
        p.stdout, p.stderr = p.stdout.encode(), p.stderr.encode()   # as beam_harness's check takes them
        want = out.decode() if isinstance(out, bytes) else out
        super().check(p, code, want, err, args)
        p.stdout, p.stderr = p.stdout.decode(), p.stderr.decode()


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

    def ufw(self, rules="", ipv6=False):
        """ufw running with these rules, and a sudo that notes what it's asked to run."""
        (self.home.root / "rules").write_text(rules)
        self.home.stub("ufw", "exit 1")   # only root runs it
        self.home.stub("systemctl", '[ "$*" = "is-active -q ufw" ]')
        self.home.stub("sudo", f'echo "$*" >> "{self.sudo}"\n'
                               f'[ "$*" = "cat /etc/ufw/user{6 if ipv6 else ""}.rules" ] && cat "{self.home.root}/rules"\nexit 0')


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

    def test_a_speakers_address(self):
        # That one alone, for the TV that's set up already, though it's off
        self.write("BEAM_TV=living\nBEAM_TV_living='lg 192.0.2.10'\n")
        p = self.setup("192.0.2.17", devices=[DEN, KIT])
        self.assertEqual((p.returncode, self.conf()), (0, "BEAM_TV=living\nBEAM_TV_living='lg 192.0.2.10 speaker=den'\n"
                                                          "BEAM_SPEAKER_den='heos 192.0.2.17'\n"), p.stderr)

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

    def test_a_firewall_that_cant_be_changed(self):
        # sudo refused: said, and the TV stays set up
        self.ufw()
        self.home.stub("sudo", "echo no >&2; exit 1")
        p = self.setup(devices=[BRAVIA], answers=[["name for Bravia", ""], ["(asks for sudo) [Y/n] ", "y"]])
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertIn("\nrunning:  sudo cat /etc/ufw/user.rules\nno\nbeam: can't read /etc/ufw/user.rules to check the rules\n",
                      p.stdout)
        self.assertTrue(p.stdout.endswith("\ndone. Try: beam status\n"), p.stdout)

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

    def test_a_bar_widget_that_cant_be_added(self):
        self.home.stub("omarchy", '[ "$1 $2" = "plugin list" ] && echo "[]" || { echo "no network" >&2; exit 1; }')
        p = self.setup(devices=[BRAVIA], answers=[["name for Bravia", ""], ["add Beam's widget to the Omarchy bar?", "y"]])
        self.assertEqual(p.returncode, 0, p.stdout)   # the TV is set up all the same
        self.assertIn("\nno network\nbeam: that didn't work; try: omarchy plugin add "
                      "https://github.com/eyadsibai/omarchy-beam-plugin --enable\n", p.stdout)

    def test_no_omarchy_shell_to_ask(self):
        asked = self.home.root / "omarchy-runs"
        for says in ("exit 1", "echo not json", "echo '{}'", "echo null"):
            with self.subTest(says=says):
                self.write("")
                asked.unlink(missing_ok=True)
                self.home.stub("omarchy", f'echo "$*" >> "{asked}"\n{says}')
                p = self.setup(devices=[BRAVIA], answers=[["name for Bravia", ""]])
                self.assertEqual((p.returncode, self.home.ran(asked)), (0, ["plugin list --json"]), p.stdout)

    def test_help_searches_nothing(self):
        p = self.setup("--help", devices=[BRAVIA])
        self.did(p, re.compile(r"\Abeam setup \[ip\] "))
        self.assertEqual(self.heard["192.0.2.9"]["ssdp"], [])


CAST_ID = "ffffffff-ffff-ffff-ffff-ffffffffffff"


class Stopped(SetupTestCase):
    """Nobody answers: what was set up stays, and what wasn't leaves nothing."""

    ENDS = (("\x03", 130, ""), ({"signal": 15}, 143, ""), ("\x04", 1, "beam: stopped: no answer (the input ended)\n"))

    def test_at_a_tvs_name(self):
        for end, code, says in self.ENDS:
            for config in (None, 'BEAM_TV_box="dlna 192.0.2.40"\n'):
                with self.subTest(end=end, config=config):
                    self.home.config.unlink(missing_ok=True)
                    if config:
                        self.write(config)
                    p = self.setup(devices=[BRAVIA], answers=[["name for Bravia", end]])
                    self.assertEqual((p.returncode, self.home.config.exists() and self.conf()), (code, config or False), p.stdout)
                    self.assertTrue(p.stdout.endswith(says), p.stdout)
                    self.assertEqual("no answer" in p.stdout, bool(says))

    def test_once_the_tv_is_set_up(self):
        for end, code, _ in self.ENDS:
            with self.subTest(end=end):
                self.write("")
                p = self.setup(devices=[BRAVIA, ARC], answers=[["name for Bravia", ""], ["save the speakers found", end]])
                self.assertEqual((p.returncode, self.conf()), (code, "BEAM_TV_dlna='dlna 192.0.2.9'\nBEAM_TV=dlna\n"), p.stdout)

    def test_at_which_tv(self):
        p = self.setup(devices=[BRAVIA, CHROMECAST], answers=[["Which TV? [1-2, or a for all] ", "\x03"]])
        self.assertEqual((p.returncode, self.home.config.exists()), (130, False), p.stdout)

    def test_while_it_searches(self):
        p = self.setup(devices=[BRAVIA], answers=[["searching", "\x03"]])
        self.assertEqual((p.returncode, p.stdout.replace("^C", "")), (130, SEARCH))
        self.assertRegex(self.home.log.read_text(), r" beam ERROR \[\d+\] setup: exit 130 in \d\.\d\ds[^\n]*: stopped by a signal\n\Z")


class Hostile(SetupTestCase):
    """A device says what it likes about itself, and any on the network can answer."""

    def names(self):
        mark = self.home.root / "ran"
        return [f"$(touch {mark})", f"`touch {mark}`", f"'; touch {mark}; '", f'"; touch {mark}; "', f"x\ntouch {mark}\n",
                "x\r\nBEAM_TV=evil", "\x1b]0;evil\x07\x1b[2J\x9b31m", "", "n" * 5000, "--help", "../../etc/passwd", "\u202egnp.exe"]

    def hold(self, p, name):
        """Nothing it's called ran, reached sudo or the terminal as more than text, or made a setting of its own."""
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertFalse((self.home.root / "ran").exists(), name)
        self.assertEqual([c for c in p.stdout if not (c.isprintable() or c == "\n")], [], p.stdout)
        self.assertLess(max(map(len, p.stdout.splitlines())), 400)
        for line in self.home.ran(self.sudo):
            self.assertRegex(line, r"\A(cat /etc/ufw/user\.rules|ufw allow from 192\.0\.2\.9 to any port 8765 comment beam: "
                                   r"beam cast \(tcp\+udp 8765\))\Z")

    def test_a_tv(self):
        self.ufw()
        allow = "your firewall (ufw) would block casting; allow the TV to reach this machine? (asks for sudo) [Y/n] "
        for name in self.names():
            with self.subTest(name=name[:40]):
                self.write("")
                tv = upnp("192.0.2.9", RENDERER, description(*[html.escape(name)] * 3))
                self.hold(self.setup(devices=[tv], answers=[["one word", ""], [allow, "y"]]), name)
                self.assertEqual(self.conf(), "BEAM_TV_dlna='dlna 192.0.2.9'\nBEAM_TV=dlna\n")

    def test_a_speaker(self):
        # A speaker's name is made of its room's
        for name in self.names():
            with self.subTest(name=name[:40]):
                self.write("")
                room = upnp("192.0.2.16", RENDERER, description("x", "Sonos, Inc.", "One",
                                                                extra=f"<roomName>{html.escape(name)}</roomName>"))
                self.hold(self.setup(devices=[room], answers=[["save the speakers found (", "y"]]), name)
                self.assertRegex(self.conf(), r"\ABEAM_SONOS_[a-z0-9_]{1,200}=192\.0\.2\.16\n\Z")

    def test_two_tvs_with_one_name(self):
        twin = {**CHROMECAST, "ip": "192.0.2.15"}
        asks = "(one word, like living_room) [chromecast] "
        p = self.setup(devices=[CHROMECAST, twin], answers=[
            ["Which TV?", "a"], [f"name for Den TV (192.0.2.14)? {asks}", "den"],
            ["name for Den TV (192.0.2.15)? ", "Den"], ["den is the TV you've just set up; give this one another name", "den2"]])
        self.assertEqual((p.returncode, self.conf()), (0, "BEAM_TV_den='chromecast 192.0.2.14'\nBEAM_TV=den\n"
                                                          "BEAM_TV_den2='chromecast 192.0.2.15'\n"), p.stdout)


class ShellConfig(SetupTestCase):
    """A config only a shell reads: changed where that can't lose anything, or the line to add is shown."""

    def test_added_to(self):
        config = 'if [ -n "$HOME" ]; then\n  BEAM_TV_box="dlna 192.0.2.40"\nfi\nBEAM_TV=box\n'
        self.write(config)
        self.assertEqual(self.setup(devices=[BRAVIA]).returncode, 0)
        self.assertEqual(self.conf(), config.replace("BEAM_TV=box", "BEAM_TV=dlna") + "BEAM_TV_dlna='dlna 192.0.2.9'\n")

    def test_left_alone(self):
        config = 'BEAM_TV=box\nBEAM_TV_box="dlna 192.0.2.40"\nreturn 0\n'
        self.write(config)
        p = self.setup(devices=[BRAVIA])
        self.assertEqual((p.returncode, self.conf()), (2, config), p.stderr)
        self.assertRegex(p.stderr, rf"beam: {re.escape(str(self.home.config.resolve()))} isn't changed: [^\n]+\n"
                                   rf"Add this to {re.escape(str(self.home.config))} yourself, then run beam setup again:\n"
                                   r"  BEAM_TV_dlna='dlna 192\.0\.2\.9'\n\Z")


class AndroidTV(SetupTestCase):
    """Pairing the simulated Android TV (core/cmd/atv-sim) by the code it shows, and adb's offer."""

    IP = "192.0.2.12"
    CODE = ["code: ", {"get": f"http://{IP}:6470/_sim/state", "key": "code"}]
    NAME = ["name for Attic TV (192.0.2.12)? (one word, like living_room) [androidtv] ", "attic"]
    ADB = "also turn on network debugging (ADB) on Attic TV? Optional: it adds screenshots, the installed apps, " \
          "what's playing and seeking [y/N] "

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
        self.assertFalse(self.home.config.exists())

    def test_adb(self):
        # By beam-core, with the androidtv on PATH a tripwire (no_device_tool_ran)
        self.home.stub("adb", f'exec "{sys.executable}" -B "{atv.ADB_STUB}" "$@"')
        stub = self.home.root / "adb"
        stub.mkdir()
        (stub / "connect").write_text(f"connected to {self.IP}:5555")
        (stub / "serial").write_text(f"{self.IP}:5555")
        env, asks = {"ADB_STUB": str(stub)}, 'Does the TV have "Wireless debugging"? [y/N] '
        # Each way out of it leaves the TV set up, without adb; a signal ends setup too
        for end, code, says in (("\x04", 0, "androidtv: no answer given\nskipped; any time later: beam -t attic tv adb setup\n"),
                                ("\x03", 130, ""), ({"signal": 15}, 143, "")):
            with self.subTest(end=end):
                self.home.config.unlink(missing_ok=True)
                for key in self.home.keys.glob("*"):
                    key.unlink()
                p = self.setup(devices=[self.tv()], answers=[self.NAME, self.CODE, [self.ADB, "y"], [asks, end]], env=env)
                self.assertIn("\nNetwork debugging (ADB) is optional. It adds", p.stdout)
                self.assertEqual(p.returncode, code, p.stdout)
                self.assertIn(says, p.stdout)
                self.assertEqual("skipped" in p.stdout, bool(says), p.stdout)
                self.assertRegex(self.conf(), rf"\ABEAM_TV_attic='androidtv {re.escape(self.IP)} mac=02:00:00:00:00:40( cast=\S+)?'\n"
                                              r"BEAM_TV=attic\n\Z")
        p = self.setup(devices=[self.tv()], answers=[self.CODE, [self.ADB, "y"], [asks, "n"], ["press Enter to connect", ""]], env=env)
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertIn(f"\nnetwork debugging is set up ({self.IP}:5555). Now: beam -t attic tv shot", p.stdout)
        self.assertRegex(self.conf(), r"\ABEAM_TV_attic='androidtv [^\n]* adb=1( cast=\S+)?'\n")
        self.assertIn(["connect", f"{self.IP}:5555"], [json.loads(c) for c in (stub / "log").read_text().splitlines()])

    ENDS = {"the end of input": ("\x04", [1]), "Ctrl-C": ("\x03", [130]), "SIGTERM": ({"signal": 15}, [143]),
            "SIGHUP": ({"signal": 1}, [129]),
            # The second one mustn't end it before everything is back as it was
            "Ctrl-C twice": ({"twice": "\x03"}, [130]), "SIGTERM twice": ({"twice": 15}, [143]),
            # The end of the input and the signal come together: either may be first
            "a closed terminal": ({"close": True}, [1, 129])}

    def test_one_set_up_before_is_kept_however_it_ends(self):
        old = f'BEAM_TV=box\nBEAM_TV_attic="androidtv {self.IP} mac=02:00:00:00:00:09 speaker=den"\n' \
              'BEAM_TV_box="dlna 192.0.2.40"\n'
        for name, (end, codes) in self.ENDS.items():
            with self.subTest(end=name):
                self.write(old)
                p = self.setup(devices=[self.tv()], answers=[["code: ", end]])
                self.assertIn(p.returncode, codes, p.stdout)
                self.assertEqual(self.conf(), old, p.stdout)
                if name in ("Ctrl-C", "Ctrl-C twice", "SIGTERM twice"):
                    self.assertEqual(p.stdout.count("\nstopping, and putting your settings back...\n"), 1, p.stdout)

    def test_a_name_of_another_tv(self):
        # Never replaced without a word: no is the answer to nothing, and then it asks for a name again
        old = 'BEAM_TV=attic\nBEAM_TV_attic="lg 192.0.2.40 mac=02:00:00:00:00:09 speaker=den"\n'
        asks = "you already have a TV named attic (lg at 192.0.2.40). Replace it with this one? [y/N] "
        box = [self.NAME[0], "box"]
        self.write(old)
        p = self.setup(devices=[self.tv()], answers=[self.NAME, [asks, ""], box, self.CODE, [self.ADB, ""]])
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertIn('BEAM_TV_attic="lg 192.0.2.40 mac=02:00:00:00:00:09 speaker=den"\n', self.conf())
        self.assertIn(self.LINE.replace("attic", "box"), self.conf())
        self.write(old)
        p = self.setup(devices=[self.tv()], answers=[self.NAME, [asks, "y"], self.CODE, [self.ADB, ""]])
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertNotIn("192.0.2.40", self.conf())
        self.assertIn(f"BEAM_TV_attic='androidtv {self.IP} ", self.conf())

    def test_another_tv_at_a_saved_ones_address(self):
        # An LG TV was there: this one replaces it only after a yes, and takes nothing of it but the speaker
        old = f'BEAM_TV=den\nBEAM_TV_den="lg {self.IP} mac=02:00:00:00:00:09 speaker=kit"\n'
        asks = f"you already have a TV named den (lg at {self.IP}). Replace it with this one? [y/N] "
        self.write(old)
        p = self.setup(devices=[self.tv()], answers=[[asks, ""], self.NAME, self.CODE, [self.ADB, ""]])
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertEqual(self.conf(), old.replace("BEAM_TV=den", "BEAM_TV=attic") + self.LINE)
        p = self.setup(devices=[self.tv()], answers=[self.CODE, [self.ADB, ""]])   # it's attic from now on
        self.assertEqual((p.returncode, "you already have" in p.stdout), (0, False), p.stdout)
        self.write(old)
        p = self.setup(devices=[self.tv()], answers=[[asks, "y"], self.CODE, [self.ADB, ""]])
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertRegex(self.conf(), rf"\ABEAM_TV=den\nBEAM_TV_den='androidtv {re.escape(self.IP)} speaker=kit "
                                      rf"mac=02:00:00:00:00:40 cast={CAST_ID}'\n\Z")
        # One saved for casting only is the same TV, better recognised
        self.write(f"BEAM_TV=den\nBEAM_TV_den='dlna {self.IP} speaker=kit'\n")
        p = self.setup(devices=[self.tv()], answers=[self.CODE, [self.ADB, ""]])
        self.assertEqual((p.returncode, "you already have" in p.stdout), (0, False), p.stdout)
        self.assertIn(f"BEAM_TV_den='androidtv {self.IP} speaker=kit", self.conf())

    def test_one_that_may_be_the_same_tv(self):
        # The same kind, with nothing to tell them apart: yes moves the saved one here, once in the list
        self.write("BEAM_TV=attic\nBEAM_TV_attic='androidtv 192.0.2.40 speaker=den'\n")
        asks = "attic is already saved (androidtv at 192.0.2.40). Is this the same TV, at a new address? [y/N] "
        p = self.setup(devices=[self.tv()], answers=[self.NAME, [asks, "y"], self.CODE, [self.ADB, ""]])
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertEqual(self.conf().count("BEAM_TV_"), 1, self.conf())
        self.assertIn(f"BEAM_TV_attic='androidtv {self.IP} ", self.conf())

    def test_the_same_tv_at_a_new_address(self):
        self.write(f"BEAM_TV=attic\nBEAM_TV_attic='androidtv 192.0.2.40 mac=02:00:00:00:00:40 cast={CAST_ID} speaker=den'\n")
        p = self.setup(devices=[self.tv()], answers=[self.NAME, self.CODE, [self.ADB, ""]])
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertNotIn("already", p.stdout)
        self.assertIn(f"androidtv {self.IP} ", self.conf())

    def test_the_other_tvs_stay_paired(self):
        # One certificate and key for every Android TV: a TV that isn't paired in the end mustn't cost them
        p = self.setup(devices=[self.tv()], answers=[self.NAME, self.CODE, [self.ADB, ""]])
        self.assertEqual(p.returncode, 0, p.stdout)
        keys = {k.name: k.read_bytes() for k in self.home.keys.glob("*")}
        self.assertEqual({"androidtv-cert.pem", "androidtv-key.pem"} - set(keys), set())
        for known in (True, False):
            for end in ("ABCDEF", "\x03", "\x04"):
                with self.subTest(known=known, end=end):
                    self.write(self.LINE if known else "BEAM_TV_other='androidtv 192.0.2.40'\n")
                    p = self.setup(devices=[self.tv()], answers=[*([] if known else [self.NAME]), ["code: ", end]]
                                   + ([["code: ", end]] * 2 if end == "ABCDEF" else []))
                    self.assertNotEqual(p.returncode, 0, p.stdout)
                    self.assertEqual({k.name: k.read_bytes() for k in self.home.keys.glob("*")}, keys)

    def test_a_new_one_is_gone_however_it_ends(self):
        # Not half set up, nor the current TV: as before, with no config at all or another TV in it
        for name, (end, codes) in self.ENDS.items():
            for old in (None, 'BEAM_TV=box\nBEAM_TV_box="dlna 192.0.2.40"\n', 'BEAM_TV_box="dlna 192.0.2.40"\n'):
                with self.subTest(end=name, old=old):
                    self.home.config.unlink(missing_ok=True)
                    if old is not None:
                        self.write(old)
                    p = self.setup(devices=[self.tv()], answers=[self.NAME, ["code: ", end]])
                    self.assertIn(p.returncode, codes, p.stdout)
                    self.assertEqual(self.home.config.exists() and self.conf(), old or False, p.stdout)
                    self.assertEqual([k.name for k in self.home.keys.glob("attic.*")], [])
                    self.assertFalse(self.home.learned.exists())


class SamsungTV(SetupTestCase):
    """Pairing the simulated Samsung TV, which asks on its screen."""

    IP = "192.0.2.11"

    def tv(self, pairing="accept"):
        argv = [*samsung.sim_argv(), "--host", self.IP, "--pairing", pairing]
        return {"ip": self.IP, "run": {"argv": argv, "env": sim_env() | {"UV_OFFLINE": "1"}, "ready": "Samsung Tizen simulator on"}}

    def setUp(self):
        super().setUp()
        self.token = self.home.keys / "samsung.samsung-token"

    def test_a_new_one(self):
        p = self.setup(devices=[self.tv()])
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.conf(), f"BEAM_TV_samsung='samsung {self.IP} mac={samsung.MAC}'\nBEAM_TV=samsung\n")
        self.assertIn("\naccept the prompt on the TV to let this machine control it...\n", p.stderr)
        self.assertEqual(self.token.stat().st_mode & 0o777, 0o600)
        token = self.token.read_text()
        self.assertTrue(token)
        self.assertNotIn(token, p.stdout + p.stderr + harness.said(self.home.log.read_text()))

    def test_one_that_refuses(self):
        p = self.setup(devices=[self.tv("deny")])
        self.assertEqual(p.returncode, 1, p.stderr)
        self.assertTrue(p.stderr.endswith("\nbeam: pairing didn't finish; run beam setup again\n"), p.stderr)
        self.assertEqual((self.home.config.exists(), self.token.exists()), (False, False))

    def test_one_set_up_before_that_refuses(self):
        # Its key is gone, or empty: its line, the TVs' order and the current one stay as they were
        old = f"# mine\nBEAM_TV=box\nBEAM_TV_samsung='samsung {self.IP} mac=02:00:00:00:00:09 speaker=den'   # the den's\n" \
              "BEAM_TV_box='dlna 192.0.2.40'\n"
        for token in (None, ""):
            with self.subTest(token=token):
                self.write(old)
                self.token.parent.mkdir(exist_ok=True)
                if token is not None:
                    self.token.write_text(token)
                p = self.setup(devices=[self.tv("deny")])
                self.assertEqual((p.returncode, self.conf()), (1, old), p.stderr)
                self.assertIn("[set up as samsung]", p.stdout)
                self.assertEqual(self.token.exists() and self.token.read_text(), False if token is None else token)


class Firewall(SetupTestCase):
    """What's asked of ufw through sudo, word for word: people are shown it. In the lab, which
    hides this computer's own rules."""

    RULE = "### tuple ### allow any 8765 0.0.0.0/0 any 192.0.2.9 in comment=00\n"
    ADD = "ufw allow from 192.0.2.9 to any port 8765 comment beam: beam cast (tcp+udp 8765)"
    SHOWN = "ufw allow from 192.0.2.9 to any port 8765 comment 'beam: beam cast (tcp+udp 8765)'"
    DELETE = "ufw delete allow from 192.0.2.9 to any port 8765"

    def setUp(self):
        super().setUp()
        self.write('BEAM_TV_box="dlna 192.0.2.9"\nBEAM_TV_desk="cec auto"\nBEAM_TV=box\n')

    def run_it(self, *args, out, err="", code=0, sudo=(), env=None):
        self.sudo.unlink(missing_ok=True)
        p, _ = self.run_in_lab(*args, env={"BEAM_NO_DISCOVERY": "1", **(env or {})})
        self.check(p, code, out, err, args)
        self.assertEqual([r for r in self.home.ran(self.sudo) if not r.startswith("cat ")], list(sudo))

    @staticmethod
    def asks_for(*commands):
        """What's shown before sudo asks for a password: each command, word for word."""
        return "".join(f"running:  sudo {c}\n" for c in ("cat /etc/ufw/user.rules", *commands))

    def test_letting_the_tv_in_and_out(self):
        self.ufw()
        self.run_it("firewall", sudo=[self.ADD], err=self.asks_for(self.SHOWN), out="adding:   beam cast (tcp+udp 8765)\n"
                                                     "done. 192.0.2.9 can now reach this machine for casting.\n")
        self.run_it("firewall", "remove", out="", err=self.asks_for())
        self.run_it("firewall", env={"DLNA_PORT": "8799"}, sudo=[self.ADD.replace("8765", "8799")],
                    err=self.asks_for(self.SHOWN.replace("8765", "8799")),
                    out=re.compile(r"\Aadding:   beam cast \(tcp\+udp 8799\)\n"))
        self.ufw(self.RULE)
        self.run_it("firewall", out="ok:       beam cast (tcp+udp 8765)\n", err=self.asks_for())
        self.run_it("firewall", "remove", sudo=[self.DELETE], err=self.asks_for(self.DELETE),
                    out="removing: beam cast (tcp+udp 8765)\n")
        self.ufw("### tuple ### allow any any 0.0.0.0/0 any 192.0.2.9 in\n")
        self.run_it("firewall", out="the firewall already allows everything from 192.0.2.9\n", err=self.asks_for())

    def test_another_tvs_rule_isnt_this_ones(self):
        self.ufw(self.RULE.replace("192.0.2.9 ", "192.0.2.99 "))
        self.run_it("firewall", sudo=[self.ADD], err=self.asks_for(self.SHOWN), out=re.compile(r"\Aadding: "))

    def test_a_rule_about_something_else_isnt_one(self):
        # Traffic passed on to other computers, and one network interface's alone
        for port in ("any", "8765"):
            for rule in (f"route:allow any {port} 0.0.0.0/0 any 192.0.2.9 in", f"allow any {port} 0.0.0.0/0 any 192.0.2.9 in_eth0"):
                with self.subTest(rule=rule):
                    self.ufw(f"### tuple ### {rule}\n")
                    self.run_it("firewall", sudo=[self.ADD], err=self.asks_for(self.SHOWN), out=re.compile(r"\Aadding: "))

    def test_an_ipv6_address(self):
        # Only from a config written by hand: ufw keeps these rules in a file of their own
        self.write('BEAM_TV_box="dlna fd00::9"\nBEAM_TV=box\n')

        def v6(text):
            return text.replace("192.0.2.9", "fd00::9").replace("0.0.0.0/0", "::/0").replace("user.rules", "user6.rules")

        self.ufw(ipv6=True)
        self.run_it("firewall", sudo=[v6(self.ADD)], err=v6(self.asks_for(self.SHOWN)), out=re.compile(r"\Aadding: "))
        self.ufw(v6(self.RULE), ipv6=True)
        self.run_it("firewall", out="ok:       beam cast (tcp+udp 8765)\n", err=v6(self.asks_for()))
        self.run_it("firewall", "remove", sudo=[v6(self.DELETE)], err=v6(self.asks_for(self.DELETE)),
                    out="removing: beam cast (tcp+udp 8765)\n")
        self.ufw("### tuple ### allow any any ::/0 any fd00::9 in\n", ipv6=True)
        self.run_it("firewall", out="the firewall already allows everything from fd00::9\n", err=v6(self.asks_for()))

    def test_nothing_to_do(self):
        self.ufw()
        self.run_it("-t", "desk", "firewall", out="desk is controlled over HDMI-CEC, with no network, so there's nothing "
                                                  "to let through.\n")
        self.home.stub("systemctl", "exit 3")
        self.run_it("firewall", out="ufw isn't running, so nothing is blocked.\n")

    def test_a_ufw_that_fails_is_said(self):
        self.ufw()
        self.home.stub("sudo", f'echo "$*" >> "{self.sudo}"\n[ "$1" = cat ] || exit 1')
        self.run_it("firewall", sudo=[self.ADD], code=1, out="adding:   beam cast (tcp+udp 8765)\n", err=self.asks_for(
            self.SHOWN) + "beam: ufw didn't add it, so the TV still can't reach this machine\n")
        self.ufw(self.RULE)
        self.home.stub("sudo", f'echo "$*" >> "{self.sudo}"\n[ "$1" = cat ] || exit 1\ncat "{self.home.root}/rules"')
        self.run_it("firewall", "remove", sudo=[self.DELETE], code=1, out="removing: beam cast (tcp+udp 8765)\n",
                    err=self.asks_for(self.DELETE) + "beam: ufw didn't remove it\n")
        self.home.stub("sudo", "exit 1")
        self.run_it("firewall", code=1, out="", err=self.asks_for() + "beam: can't read /etc/ufw/user.rules to check the rules\n")

    def test_only_an_address_in_numbers_goes_to_sudo(self):
        self.ufw()
        for host in ("den.local", "192.0.2.9;id", "$(id)", "--help", "fe80::1%eth0"):
            with self.subTest(host=host):
                self.write(f"BEAM_TV_box='dlna {host}'\nBEAM_TV=box\n")
                self.run_it("firewall", code=1, out="", err=f"beam: box is set up as {host}; a firewall rule needs its address, "
                                                            "in numbers (or run: beam setup)\n")
                self.assertEqual(self.home.ran(self.sudo), [])

    def test_usage(self):
        self.run_it("firewall", "open", code=1, out="", err="beam: usage: beam firewall [remove]\n")


class OnThisComputer(LGTestCase):
    """The first command somebody runs, without the lab, so on macOS too: the simulated LG TV is
    on this computer's own loopback address, which setup asks even with BEAM_NO_DISCOVERY=1."""

    part = "setup"

    def setUp(self):
        super().setUp()
        self.tv.set(forget=True)
        (self.home.bin / "cec-client").unlink()
        for key in self.home.keys.glob("*"):
            key.unlink()
        self.write("")

    def setup(self, answers):
        return subprocess.run([sys.executable, "-B", ON_A_TERMINAL, json.dumps(answers), *self.home.argv("setup", self.tv.host)],
                              env=self.home.environ(), capture_output=True, text=True, timeout=100, check=False, cwd=self.home.root,
                              stdin=subprocess.DEVNULL)

    def test_a_first_tv_and_a_second_run_thats_stopped(self):
        p = self.setup([["(one word, like living_room) [lg] ", "Den TV"]])
        self.assertEqual(p.returncode, 0, (p.stdout, p.stderr))
        self.assertIn(f" — {self.tv.host}  (LG webOS: full control)\n", p.stdout)
        self.assertTrue(p.stdout.endswith("\ndone. Try: beam status\n"), p.stdout)
        conf, key = self.conf(), self.home.keys / "den_tv.lg-client-key"
        self.assertRegex(conf, rf"\ABEAM_TV_den_tv='lg {re.escape(self.tv.host)}( mac=[0-9a-f:]+)?'\nBEAM_TV=den_tv\n\Z")
        was = key.read_text()
        self.ok("wait-tv", "5", out="waiting for the TV (up to 5s)...\n")
        # The TV forgets this computer, and takes its time to ask again
        self.tv.set(forget=True, stall_handshakes=3)
        p = self.setup([["accept it)...", "\x03"]])
        self.assertEqual((p.returncode, self.conf(), key.read_text()), (130, conf, was), (p.stdout, p.stderr))
        self.assertIn("[set up as den_tv]", p.stdout)

    def test_a_second_ctrl_c(self):
        # A TV that doesn't answer: the settings are back before anything ends setup
        for old in ("", "BEAM_TV=box\nBEAM_TV_box='dlna 127.250.250.250'\n"):
            for twice, code in (("\x03", 130), (1, 129)):
                with self.subTest(old=old, twice=twice):
                    self.write(old)
                    self.tv.set(forget=True, stall_handshakes=3)
                    p = self.setup([["(one word, like living_room) [lg] ", "den"], ["accept it)...", {"twice": twice}]])
                    self.assertEqual((p.returncode, self.conf()), (code, old), (p.stdout, p.stderr))
                    self.assertEqual(p.stdout.count("\nstopping, and putting your settings back...\n"), 1, p.stdout)
                    self.assertEqual(list(self.home.keys.glob("den.*")), [])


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

    def test_usage(self):
        for word in ("soon", "-1", "1.5", ""):
            with self.subTest(word=word):
                self.fails("wait-tv", word, err="beam: usage: beam wait-tv [seconds]\n")

    def test_as_long_as_it_says(self):
        # Off, and on but answering nothing: neither much less nor much more
        for changes, secs, most in (({"power": "off"}, 5, 12), ({"stall_handshakes": 99}, 6, 12)):
            with self.subTest(changes=changes):
                self.tv.reset()
                self.tv.set(**changes)
                start = time.monotonic()
                self.fails("wait-tv", str(secs), out=f"waiting for the TV (up to {secs}s)...\n",
                           err=f"beam: TV didn't come up within {secs}s\n")
                took = time.monotonic() - start
                self.assertGreaterEqual(took, secs)
                self.assertLess(took, most)

    def test_a_tv_with_no_address(self):
        # It can't come up, so there's nothing to wait for
        for kind in ("samsung", "androidtv", "chromecast", "dlna"):
            with self.subTest(kind=kind):
                self.write(f'BEAM_TV=den\nBEAM_TV_den="{kind}"\n')
                start = time.monotonic()
                self.fails("wait-tv", out="", err=f"beam: set BEAM_TV_HOST=<ip> in {self.home.config} (or run: beam setup)\n")
                self.assertLess(time.monotonic() - start, 5)

    def test_how_long_by_default(self):
        self.ok("wait-tv", out="waiting for the TV (up to 40s)...\n")


if __name__ == "__main__":
    unittest.main()
