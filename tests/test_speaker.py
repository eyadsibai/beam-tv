"""Speakers other than Sonos: Denon/Marantz (HEOS) and Yamaha (MusicCast).

How Beam finds them, keeps them in its settings and sets them up. What it does with one is
in tests/contract/test_beam_speakers.py, and beam-core's drivers have their own tests."""

import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

sys.dont_write_bytecode = True
ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN = ROOT / ".local" / "bin"
SHARE = ROOT / ".local" / "share" / "beam"
sys.path.insert(0, str(SHARE))
_SANDBOX = tempfile.mkdtemp(prefix="beam-speaker-tests-")
# Never read the real settings
os.environ["XDG_CONFIG_HOME"] = os.path.join(_SANDBOX, "config")
os.environ["XDG_STATE_HOME"] = os.path.join(_SANDBOX, "state")

import discover  # noqa: E402
import tvcommon  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
# The bash beam runs beam-core tv for an LG or Samsung TV: here, a stand-in that runs the
# lgtv or samsungtv stub on PATH
STUB_CORE = str(pathlib.Path(__file__).resolve().parent / "stubs" / "beam-core")


class DiscoverSpeakerTests(unittest.TestCase):
    def test_classify(self):
        heos = {"st": {"urn:schemas-denon-com:device:ACT-Denon:1"}}
        # A Denon receiver is a MediaRenderer, which used to make it a TV to cast to
        avr = {"manufacturer": "Denon", "av_transport": True}
        self.assertEqual(discover.classify("a", heos, set(), avr), "heos")
        self.assertEqual(discover.classify("a", {}, set(), {"manufacturer": "Marantz", "heos": True}), "heos")
        yamaha = {"manufacturer": "Yamaha Corporation", "av_transport": True, "musiccast": True}
        self.assertEqual(discover.classify("a", {}, set(), yamaha), "musiccast")
        # A Yamaha renderer without the Extended Control block stays what it was
        self.assertEqual(discover.classify("a", {}, set(), {**yamaha, "musiccast": False}), "dlna")
        self.assertEqual(discover.classify("a", {}, set(), {"manufacturer": "Sonos, Inc."}), "sonos")
        self.assertIn("urn:schemas-denon-com:device:ACT-Denon:1", discover.SEARCH_TARGETS)

    def test_describe_spots_heos_and_musiccast(self):
        yamaha = ("<root xmlns:yamaha=\"urn:schemas-yamaha-com:device-1-0\"><device><friendlyName>Study</friendlyName>"
                  "<manufacturer>Yamaha Corporation</manufacturer><serviceList><service>AVTransport</service></serviceList>"
                  "</device><yamaha:X_device><yamaha:X_URLBase>http://192.0.2.5:80/</yamaha:X_URLBase>"
                  "<yamaha:X_serviceList><yamaha:X_service><yamaha:X_yxcControlURL>/YamahaExtendedControl/v1/"
                  "</yamaha:X_yxcControlURL></yamaha:X_service></yamaha:X_serviceList></yamaha:X_device></root>")
        denon = ("<root><device><deviceType>urn:schemas-denon-com:device:ACT-Denon:1</deviceType>"
                 "<friendlyName>Den</friendlyName><manufacturer>Denon</manufacturer></device></root>")
        r = lambda body: mock.MagicMock(**{"__enter__.return_value.read.return_value": body.encode()})  # noqa: E731
        with mock.patch.object(discover._opener, "open", side_effect=[r(yamaha), r(denon)]):
            y = discover.describe("http://192.0.2.5/d.xml", "192.0.2.5")
            d = discover.describe("http://192.0.2.6/d.xml", "192.0.2.6")
        self.assertEqual((y["name"], y["musiccast"], y["heos"]), ("Study", True, False))
        self.assertEqual((d["name"], d["musiccast"], d["heos"]), ("Den", False, True))
        self.assertEqual(discover.classify("192.0.2.5", {}, set(), y), "musiccast")

    def test_discover_lists_speakers_after_tvs(self):
        import ipaddress
        nets = [(ipaddress.ip_network("192.168.8.0/24"), "192.168.8.194")]
        ssdp = {"192.168.8.40": {"location": "http://d", "server": "", "st": {"urn:schemas-denon-com:device:ACT-Denon:1"}},
                "192.168.8.41": {"location": "http://y", "server": "", "st": set()},
                "192.168.8.30": {"location": "http://t", "server": "", "st": set()}}
        descs = {"http://d": {"name": "Den", "manufacturer": "Denon", "av_transport": True},
                 "http://y": {"name": "Study", "manufacturer": "Yamaha Corporation", "av_transport": True, "musiccast": True},
                 "http://t": {"name": "Bravia", "manufacturer": "Sony", "av_transport": True}}
        with mock.patch.object(discover, "local_networks", return_value=nets), \
                mock.patch.object(discover, "ssdp_sweep", return_value=ssdp), \
                mock.patch.object(discover, "port_sweep", return_value={}), \
                mock.patch.object(discover, "describe", side_effect=lambda loc, ip: descs[loc]):
            found = discover.discover()
        self.assertEqual([(d["ip"], d["kind"]) for d in found],
                         [("192.168.8.30", "dlna"), ("192.168.8.40", "heos"), ("192.168.8.41", "musiccast")])
        self.assertFalse(found[1]["can_control"])  # not a TV to control


# ---------- settings ----------

class SpeakerSettingsTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        root = pathlib.Path(self.tmp.name)
        self.cfg = root / "config"
        self.env = mock.patch.dict(os.environ, {"XDG_CONFIG_HOME": str(self.cfg), "XDG_STATE_HOME": str(root / "state")})
        self.env.start()
        for k in ("BEAM_TV", "BEAM_SONOS", "BEAM_SPEAKER"):
            os.environ.pop(k, None)
        (self.cfg / "beam").mkdir(parents=True)

    def tearDown(self):
        self.env.stop()
        self.tmp.cleanup()

    def write(self, text):
        (self.cfg / "beam" / "config").write_text(text)

    def test_every_kind_of_speaker(self):
        self.write('BEAM_TV=living\nBEAM_TV_living="lg 10.0.0.2 sonos=arc"\nBEAM_TV_den="lg 10.0.0.3 speaker=den"\n'
                   'BEAM_SONOS_arc=10.0.0.9\nBEAM_SPEAKER_den="heos 10.0.0.11"\n'
                   'BEAM_SPEAKER_study="yamaha 10.0.0.12 zone=zone2"\nBEAM_SPEAKER_kitchen="sonos 10.0.0.13"\n')
        spk = tvcommon.all_speakers()
        self.assertEqual(spk["arc"], {"name": "arc", "kind": "sonos", "host": "10.0.0.9"})
        self.assertEqual(spk["den"], {"name": "den", "kind": "heos", "host": "10.0.0.11"})
        self.assertEqual(spk["study"], {"name": "study", "kind": "musiccast", "host": "10.0.0.12", "zone": "zone2"})
        self.assertEqual(spk["kitchen"]["kind"], "sonos")
        # The old interface: {name: address}, every kind
        self.assertEqual(tvcommon.speakers(), {"arc": "10.0.0.9", "den": "10.0.0.11", "study": "10.0.0.12",
                                               "kitchen": "10.0.0.13"})
        # The old Sonos config still routes to the Sonos
        self.assertEqual(tvcommon.resolve_speaker(tv=tvcommon.resolve_tv())["kind"], "sonos")
        self.assertEqual(tvcommon.resolve_sonos(tv=tvcommon.resolve_tv()), ("arc", "10.0.0.9"))
        self.assertEqual(tvcommon.resolve_speaker(tv=tvcommon.resolve_tv("den"))["kind"], "heos")
        self.assertEqual(tvcommon.resolve_speaker("stu")["zone"], "zone2")
        self.assertEqual(tvcommon.resolve_speaker("10.0.0.11")["name"], "den")
        self.assertEqual(tvcommon.resolve_speaker("heos:10.0.0.50"), {"name": None, "kind": "heos", "host": "10.0.0.50"})
        self.assertEqual(tvcommon.resolve_speaker("10.0.0.50")["kind"], "sonos")  # an unknown address: a Sonos, as before
        with mock.patch.dict(os.environ, {"BEAM_SPEAKER": "den"}):
            self.assertEqual(tvcommon.resolve_speaker()["name"], "den")
        with mock.patch.dict(os.environ, {"BEAM_SONOS": "study"}):
            self.assertEqual(tvcommon.resolve_speaker()["name"], "study")
        with self.assertRaises(LookupError):
            tvcommon.resolve_speaker("garage")

    def test_a_kind_takes_any_host_name(self):
        self.write("")
        self.assertEqual(tvcommon.resolve_speaker("musiccast:receiver"),
                         {"name": None, "kind": "musiccast", "host": "receiver"})
        self.assertEqual(tvcommon.resolve_speaker("heos:fe80::1")["host"], "fe80::1")
        for bad in ("heos:a b", "heos:-x", "heos:a..b", "heos:"):
            with self.subTest(bad=bad), self.assertRaises(LookupError):
                tvcommon.resolve_speaker(bad)
        # the kinds' other names, in any case, as in BEAM_SPEAKER_ lines
        self.assertEqual(tvcommon.resolve_speaker("Denon:192.0.2.7")["kind"], "heos")
        self.assertEqual(tvcommon.resolve_speaker("yamaha:receiver")["kind"], "musiccast")
        with self.assertRaises(LookupError):  # without a kind, a plain word is still a name
            tvcommon.resolve_speaker("receiver")

    def test_a_name_wins_over_an_address(self):
        self.write("")
        tvcommon.add_speaker("100", "heos", "192.0.2.41")
        self.assertEqual(tvcommon.resolve_speaker("100"), {"name": "100", "kind": "heos", "host": "192.0.2.41"})
        self.assertEqual(tvcommon.resolve_speaker("192.0.2.50"), {"name": None, "kind": "sonos", "host": "192.0.2.50"})

    def test_a_link_the_read_only_config_would_override_is_refused(self):
        self.write('BEAM_TV_living="lg 10.0.0.2 speaker=den"\nBEAM_TV_bed="lg 10.0.0.3"\n'
                   'BEAM_SONOS_arc=10.0.0.9\nBEAM_SPEAKER_den="heos 10.0.0.11"\n')
        learned = pathlib.Path(self.tmp.name) / "state" / "beam" / "learned"
        with mock.patch.object(tvcommon, "config_writable", return_value=False):
            for want in ("arc", None):
                with self.subTest(want=want), self.assertRaises(tvcommon.ReadOnlyConfig):
                    tvcommon.link_speaker("living", want)
            self.assertFalse(learned.exists() and "living" in learned.read_text())
            tvcommon.link_speaker("living", "den")  # what the config says already: fine
            tvcommon.link_speaker("bed", "arc")  # the config doesn't link it: the learned file does
            self.assertEqual(tvcommon.linked_speaker(tvcommon.tvs()["bed"]), "arc")

    def test_the_configs_link_wins_whichever_way_either_is_written(self):
        # Linked to a HEOS speaker with the config read-only: the learned file says speaker=den
        self.write('BEAM_TV_living="lg 10.0.0.2"\nBEAM_SONOS_arc=10.0.0.9\nBEAM_SPEAKER_den="heos 10.0.0.11"\n')
        with mock.patch.object(tvcommon, "config_writable", return_value=False):
            tvcommon.link_speaker("living", "den")
        self.assertEqual(tvcommon.linked_speaker(tvcommon.tvs()["living"]), "den")
        # Then the config links the Sonos, written sonos=: that wins, and the learned mac stays
        learned = pathlib.Path(self.tmp.name) / "state" / "beam" / "learned"
        learned.write_text(learned.read_text().replace("speaker=den", "speaker=den mac=aa:bb:cc:dd:ee:ff"))
        self.write('BEAM_TV_living="lg 10.0.0.2 sonos=arc"\nBEAM_SONOS_arc=10.0.0.9\nBEAM_SPEAKER_den="heos 10.0.0.11"\n')
        tv = tvcommon.tvs()["living"]
        self.assertEqual(tvcommon.linked_speaker(tv), "arc")
        self.assertNotIn("speaker", tv)
        self.assertEqual(tv["mac"], "aa:bb:cc:dd:ee:ff")
        # and the other way round: a learned sonos= loses to the config's speaker=
        self.assertEqual(tvcommon.merge_tv({"sonos": "arc", "mac": "m"}, {"speaker": "den"}), {"mac": "m", "speaker": "den"})
        self.assertEqual(tvcommon.merge_tv({"sonos": "arc"}, {"host": "h"}), {"sonos": "arc", "host": "h"})
        with mock.patch.object(tvcommon, "config_writable", return_value=False), self.assertRaises(tvcommon.ReadOnlyConfig):
            tvcommon.link_speaker("living", "den")  # the config's sonos=arc would win

    def test_a_kind_without_an_address_is_not_an_address(self):
        self.write("BEAM_SPEAKER_den=heos\nBEAM_SPEAKER_arc=10.0.0.9\n")
        self.assertEqual(tvcommon.all_speakers(), {"den": {"name": "den", "kind": "heos"},
                                                   "arc": {"name": "arc", "kind": "sonos", "host": "10.0.0.9"}})

    def test_a_speaker_line_wins_over_a_sonos_line_of_the_same_name(self):
        self.write('BEAM_SONOS_den=10.0.0.9\nBEAM_SPEAKER_den="heos 10.0.0.11"\n')
        self.assertEqual(tvcommon.all_speakers(), {"den": {"name": "den", "kind": "heos", "host": "10.0.0.11"}})

    def test_add_and_link_write_the_old_form_for_a_sonos(self):
        self.write("")
        tvcommon.add_tv("living", "lg", "10.0.0.2")
        tvcommon.add_speaker("arc", "sonos", "10.0.0.9")
        tvcommon.add_speaker("den", "denon", "10.0.0.11")
        tvcommon.link_speaker("living", "arc")
        text = (self.cfg / "beam" / "config").read_text()
        self.assertIn("BEAM_SONOS_arc=10.0.0.9\n", text)
        self.assertIn("BEAM_SPEAKER_den='heos 10.0.0.11'\n", text)
        self.assertIn("BEAM_TV_living='lg 10.0.0.2 sonos=arc'\n", text)
        tvcommon.link_speaker("living", "den")
        self.assertEqual(tvcommon.tvs()["living"], {"name": "living", "kind": "lg", "host": "10.0.0.2", "speaker": "den"})
        tvcommon.add_tv("living", "lg", "10.0.0.5")  # a new address keeps the speaker
        self.assertEqual(tvcommon.tvs()["living"]["speaker"], "den")
        tvcommon.link_speaker("living", None)
        self.assertEqual(tvcommon.tvs()["living"], {"name": "living", "kind": "lg", "host": "10.0.0.5"})
        for bad in (("Den", "heos", "10.0.0.1"), ("x", "bose", "10.0.0.1"), ("x", "heos", "10.0.0.1; rm"), ("x", "heos", "")):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                tvcommon.add_speaker(*bad)

    def test_env_for_the_shell(self):
        self.write('BEAM_TV=living\nBEAM_TV_living="lg 10.0.0.2 speaker=study"\n'
                   'BEAM_SPEAKER_study="musiccast 10.0.0.12 zone=zone2"\n')
        out = subprocess.run([sys.executable, "-B", str(SHARE / "tvcommon.py"), "env"], capture_output=True, text=True,
                             check=True).stdout
        self.assertIn("BEAM_SONOS_NAME=study\nBEAM_SONOS_HOST=10.0.0.12\nBEAM_SPEAKER_KIND=musiccast\nBEAM_SPEAKER_OPTS=zone=zone2\n", out)


# ---------- beam ----------

class BeamSpeakerTests(unittest.TestCase):
    """beam setup and beam speakers, with every TV tool a stub."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self.tmp.name)
        stubs = self.root / "stubs"
        stubs.mkdir()
        self.log = self.root / "calls"
        for tool in ("lgtv", "samsungtv", "androidtv", "cast", "dlna", "tv-screen", "sonos"):
            (stubs / tool).write_text(f'#!/bin/sh\necho "{tool} $*" >>"{self.log}"\n'
                                      + ("exit 1\n" if tool in ("lgtv", "tv-screen") else "exit 0\n"))
            (stubs / tool).chmod(0o755)
        self.conf = self.root / "config" / "beam" / "config"
        self.conf.parent.mkdir(parents=True)
        self.env = {**os.environ, "BEAM_NO_CORE": "1", "BEAM_CORE_BIN": STUB_CORE,
                    "HOME": str(self.root), "XDG_CONFIG_HOME": str(self.root / "config"),
                    "XDG_STATE_HOME": str(self.root / "state"), "PATH": f"{stubs}{os.pathsep}{os.environ['PATH']}"}
        for var in ("BEAM_TV", "BEAM_SONOS", "BEAM_SPEAKER", "BEAM_PYTHON"):
            self.env.pop(var, None)
        self.conf.write_text(
            'BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20 sonos=arc"\n'
            'BEAM_TV_den="lg 192.0.2.21 speaker=den"\nBEAM_TV_study="lg 192.0.2.22 speaker=study"\n'
            'BEAM_TV_desk="cec auto speaker=den"\n'
            "BEAM_SONOS_arc=127.0.0.1\n"
            'BEAM_SPEAKER_den="heos 127.0.0.1 port=1"\n'
            'BEAM_SPEAKER_study="musiccast 127.0.0.1 port=1"\n')

    def tearDown(self):
        self.tmp.cleanup()

    def beam(self, *args, ok=True):
        self.log.unlink(missing_ok=True)
        r = subprocess.run([str(BIN / "beam"), *args], capture_output=True, text=True, env=self.env, timeout=60,
                           check=False)
        if ok:
            self.assertEqual(r.returncode, 0, r.stderr)
        return r

    def calls(self):
        return self.log.read_text().splitlines() if self.log.exists() else []

    def setup_with(self, found, *args):
        """beam setup in a copy of the tree whose network discovery finds only `found`."""
        tree = self.root / "tree"
        if not tree.exists():
            (tree / "bin").mkdir(parents=True)
            shutil.copytree(SHARE, tree / "share" / "beam", ignore=shutil.ignore_patterns("__pycache__"))
            shutil.copy2(BIN / "beam", tree / "bin" / "beam")
        (tree / "share" / "beam" / "discover.py").write_text(f"print({json.dumps(json.dumps(found))})\n")
        env = {**self.env, "PATH": f"{tree / 'bin'}{os.pathsep}{self.env['PATH']}"}
        env["PATH"] = os.pathsep.join(p for p in env["PATH"].split(os.pathsep) if not (pathlib.Path(p) / "cec-client").exists())
        return subprocess.run([str(tree / "bin" / "beam"), "setup", *args], capture_output=True, text=True, env=env,
                              stdin=subprocess.DEVNULL, timeout=60, check=False)

    def test_setup_saves_speakers_when_no_tv_answers(self):
        self.conf.write_text('BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20"\n')
        found = [{"ip": "192.0.2.50", "kind": "heos", "name": "Den"},
                 {"ip": "192.0.2.51", "kind": "musiccast", "name": "Study"}]
        r = self.setup_with(found, "192.0.2.50")  # a speaker's address
        self.assertEqual(r.returncode, 0, r.stderr)
        conf = tvcommon.parse_settings(self.conf.read_text())
        self.assertEqual(conf.get("BEAM_SPEAKER_den"), "heos 192.0.2.50")
        self.assertNotIn("BEAM_SPEAKER_study", conf)
        # the TV already set up gets the link (the only speaker; ask's default is yes)
        self.assertEqual(conf["BEAM_TV_living"], "lg 192.0.2.20 speaker=den")
        # the TV off, only the speakers answer: the new one is saved too
        r = self.setup_with(found)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(tvcommon.parse_settings(self.conf.read_text()).get("BEAM_SPEAKER_study"), "musiccast 192.0.2.51")
        # no speaker and no TV answers: still an error
        r = self.setup_with([])
        self.assertNotEqual(r.returncode, 0)
        self.assertIn("no TV found", r.stderr)

    def test_setup_with_a_beam_core_too_old_for_the_tv_saves_nothing(self):
        # (the current TV is of a kind it does have: what counts is the one being set up)
        self.conf.write_text('BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20"\n')
        before = self.conf.read_text()
        self.env["STUB_CORE_API"] = "1"
        r = self.setup_with([{"ip": "192.0.2.60", "kind": "samsung", "name": "Frame"}], "192.0.2.60")
        self.assertEqual(r.returncode, 1, r.stderr)
        self.assertRegex(r.stderr, r"beam: an LG, Samsung or HDMI-CEC TV's commands need a newer beam-core "
                                   r"\(\S+ offers 1, they need 2\); rebuild beam-core: ")
        self.assertEqual((self.conf.read_text(), self.calls()), (before, []))

    def test_a_tv_of_another_kind_than_the_current_one(self):
        # beam-core does LG TVs but not HDMI-CEC ones: an LG TV can be set up, and its
        # Developer Mode renewed, with an HDMI-CEC TV the current one
        self.conf.write_text('BEAM_TV=desk\nBEAM_TV_desk="cec auto"\nBEAM_TV_living="lg 192.0.2.20"\n')
        self.env["STUB_CORE_API"] = "1"
        keys = self.conf.parent / "keys"
        keys.mkdir()
        (keys / "living.lg-devmode-token").write_text("token\n")
        lgtv = self.root / "stubs" / "lgtv"
        lgtv.write_text(lgtv.read_text().replace("exit 1", "exit 0"))
        self.beam("devmode", "renew")
        self.assertEqual(self.calls(), ["lgtv devmode renew"])
        r = self.setup_with([{"ip": "192.0.2.61", "kind": "lg", "name": "Den"}], "192.0.2.61")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("lg 192.0.2.61", self.conf.read_text())

    def test_setup_with_speakers_and_no_tv_set_up(self):
        self.conf.write_text("")
        r = self.setup_with([{"ip": "192.0.2.50", "kind": "heos", "name": "Den"}])
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(tvcommon.parse_settings(self.conf.read_text()).get("BEAM_SPEAKER_den"), "heos 192.0.2.50")
        self.assertIn("No TV is set up yet", r.stdout)

    def test_speakers_lists_the_kinds(self):
        out = self.beam("speakers").stdout
        self.assertRegex(out, r"den\s+heos\s+127\.0\.0\.1")
        self.assertRegex(out, r"arc\s+sonos\s+127\.0\.0\.1")


if __name__ == "__main__":
    unittest.main()
