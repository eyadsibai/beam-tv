"""Speakers other than Sonos: Denon/Marantz (HEOS) and Yamaha (MusicCast).

How Beam finds them, keeps them in its settings and sets them up. What it does with one is
in tests/contract/test_beam_speakers.py, and beam-core's drivers have their own tests."""

import os
import pathlib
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

import tvcommon  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
# The bash beam runs beam-core tv for an LG, Samsung or Android TV: here, a stand-in that runs
# the lgtv, samsungtv or androidtv stub on PATH
STUB_CORE = str(pathlib.Path(__file__).resolve().parent / "stubs" / "beam-core")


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

    def test_a_tv_of_another_kind_than_the_current_one(self):
        # An LG TV's Developer Mode can be renewed (with a beam-core that does LG TVs but not
        # HDMI-CEC ones too), with an HDMI-CEC TV the current one
        self.conf.write_text('BEAM_TV=desk\nBEAM_TV_desk="cec auto"\nBEAM_TV_living="lg 192.0.2.20"\n')
        self.env["STUB_CORE_API"] = "1"
        keys = self.conf.parent / "keys"
        keys.mkdir()
        (keys / "living.lg-devmode-token").write_text("token\n")
        lgtv = self.root / "stubs" / "lgtv"
        lgtv.write_text(lgtv.read_text().replace("exit 1", "exit 0"))
        self.beam("devmode", "renew")
        self.assertEqual(self.calls(), ["lgtv devmode renew"])

    def test_speakers_lists_the_kinds(self):
        out = self.beam("speakers").stdout
        self.assertRegex(out, r"den\s+heos\s+127\.0\.0\.1")
        self.assertRegex(out, r"arc\s+sonos\s+127\.0\.0\.1")


if __name__ == "__main__":
    unittest.main()
