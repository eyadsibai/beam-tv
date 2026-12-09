"""beam doctor: every check against a temporary config, with the network and tools stubbed."""

import json
import os
import pathlib
import shutil
import socket
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

ROOT = pathlib.Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / ".local" / "share" / "beam"))
import doctor  # noqa: E402

CONFIG = """BEAM_TV=living_room
BEAM_TV_living_room="lg 192.0.2.10 mac=aa:bb:cc:dd:ee:ff sonos=arc"
BEAM_TV_bedroom="androidtv 192.0.2.11"
BEAM_SONOS_arc=192.0.2.20
"""


class DoctorTests(unittest.TestCase):
    def setUp(self):
        # Short, so the cast service's socket path fits macOS's limit
        self.tmp = tempfile.TemporaryDirectory(dir="/tmp" if os.path.isdir("/tmp") else None)
        self.addCleanup(self.tmp.cleanup)
        d = pathlib.Path(self.tmp.name)
        self.conf = d / "config" / "beam"
        (self.conf / "keys").mkdir(parents=True)
        env = {"XDG_CONFIG_HOME": str(d / "config"), "XDG_STATE_HOME": str(d / "state"),
               "XDG_RUNTIME_DIR": str(d / "run")}
        patches = [mock.patch.dict(os.environ, env)]
        self.tools = {"uv", "jq", "ffmpeg", "yt-dlp", "sonos"}
        self.open_ports = set()
        self.calls = []
        patches += [
            mock.patch.object(doctor, "which", lambda n: f"/usr/bin/{n}" if n in self.tools else None),
            mock.patch.object(doctor, "port_open", lambda h, p, timeout=1.5: (h, p) in self.open_ports),
            mock.patch.object(doctor, "run", self.fake_run),
            mock.patch.object(doctor, "is_linux", lambda: True),
            mock.patch.object(doctor, "python_version", lambda: (3, 12)),
            mock.patch.object(doctor, "ufw_rules", lambda: self.rules),
        ]
        self.rules = ""
        self.devmode = (0, "Developer Mode session: 31:12:00 remaining")
        for p in patches:
            p.start()
            self.addCleanup(p.stop)
        os.environ.pop("BEAM_TV", None)

    def fake_run(self, argv, timeout=10, env=None):
        self.calls.append((argv, env))
        return self.devmode

    def write(self, text=CONFIG):
        (self.conf / "config").write_text(text)

    def key(self, name):
        f = self.conf / "keys" / name
        f.write_text("k")
        f.chmod(0o600)

    def checks(self):
        return {(c["group"], c["title"]): c for c in doctor.doctor().checks}

    def status(self, group, title):
        return self.checks()[(group, title)]["status"]

    def test_all_good(self):
        self.write()
        self.key("living_room.lg-client-key")
        self.key("androidtv-cert.pem")
        self.key("androidtv-key.pem")
        self.open_ports |= {("192.0.2.10", 3001), ("192.0.2.11", 6466), ("192.0.2.20", 1400)}
        r = doctor.doctor()
        bad = [c for c in r.checks if c["status"] == doctor.FAIL]
        self.assertEqual(bad, [])
        self.assertTrue(r.ok)
        # bedroom has no MAC: worth knowing, not a failure
        self.assertEqual(self.status("tv bedroom", "can be woken"), doctor.WARN)

    def test_no_tv_set_up(self):
        r = doctor.doctor()
        self.assertFalse(r.ok)
        c = self.checks()[("config", "a TV")]
        self.assertEqual((c["status"], c["fix"]), (doctor.FAIL, "beam setup"))
        self.assertNotIn("casting", {c["group"] for c in r.checks})

    def test_a_missing_current_tv_is_named(self):
        self.write()
        with mock.patch.dict(os.environ, {"BEAM_TV": "kitchen"}):
            c = self.checks()[("config", "commands go to")]
        self.assertEqual(c["status"], doctor.FAIL)
        self.assertIn("kitchen", c["detail"])
        self.assertIn("BEAM_TV", c["fix"])

    def test_unpaired_and_unreachable_tvs(self):
        self.write()
        checks = self.checks()
        self.assertEqual(checks[("tv living_room", "paired")]["status"], doctor.FAIL)
        # off with a MAC: Beam can wake it, so only a warning
        self.assertEqual(checks[("tv living_room", "answers")]["status"], doctor.WARN)
        # off without one: it can't
        self.assertEqual(checks[("tv bedroom", "answers")]["status"], doctor.FAIL)
        self.assertNotIn(("tv bedroom", "can be woken"), checks)
        self.assertEqual(checks[("speaker arc", "answers")]["status"], doctor.FAIL)

    def test_lg_answers_on_either_port(self):
        self.write()
        self.open_ports.add(("192.0.2.10", 3000))
        self.assertEqual(self.status("tv living_room", "answers"), doctor.OK)

    def test_dlna_tv_is_not_probed(self):
        self.write('BEAM_TV_box="dlna 192.0.2.30"\n')
        checks = self.checks()
        self.assertEqual(checks[("tv box", "answers")]["status"], doctor.SKIP)
        self.assertNotIn(("tv box", "paired"), checks)

    def test_keys_others_can_read(self):
        self.write()
        f = self.conf / "keys" / "living_room.lg-client-key"
        f.write_text("k")
        f.chmod(0o644)
        c = self.checks()[("config", "pairing keys")]
        self.assertEqual(c["status"], doctor.FAIL)
        self.assertIn("chmod 600", c["fix"])

    def test_old_python(self):
        self.write()
        with mock.patch.object(doctor, "python_version", lambda: (3, 9)):
            c = self.checks()[("tools", "python 3.9")]
        self.assertEqual(c["status"], doctor.FAIL)

    def test_missing_tools(self):
        self.write()
        self.tools -= {"jq", "ffmpeg", "sonos"}
        checks = self.checks()
        self.assertEqual(checks[("tools", "jq")]["status"], doctor.FAIL)
        self.assertEqual(checks[("tools", "ffmpeg")]["status"], doctor.WARN)
        self.assertEqual(checks[("tools", "sonos (soco-cli)")]["status"], doctor.FAIL)

    def test_sonos_cli_not_needed_without_a_speaker(self):
        self.write('BEAM_TV_box="dlna 192.0.2.30"\n')
        self.tools.discard("sonos")
        self.assertNotIn(("tools", "sonos (soco-cli)"), self.checks())

    def test_a_tv_linked_to_a_missing_speaker(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10 sonos=gone"\n')
        c = self.checks()[("config", "tv")]
        self.assertIn("gone", c["detail"])

    def test_firewall(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10"\n')
        self.rules = "### tuple ### allow any 8765 0.0.0.0/0 any 192.0.2.99 in\n"
        self.assertEqual(self.status("casting", "firewall lets tv in"), doctor.FAIL)
        self.rules = "### tuple ### allow any 8765 0.0.0.0/0 any 192.0.2.10 in comment=x\n"
        self.assertEqual(self.status("casting", "firewall lets tv in"), doctor.OK)
        self.rules = "### tuple ### allow any any 0.0.0.0/0 any 192.0.2.10 in\n"
        self.assertEqual(self.status("casting", "firewall lets tv in"), doctor.OK)
        self.rules = None
        self.assertEqual(self.status("casting", "firewall"), doctor.SKIP)

    def test_firewall_follows_dlna_port(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10"\nDLNA_PORT=9000\n')
        self.rules = "### tuple ### allow any 9000 0.0.0.0/0 any 192.0.2.10 in\n"
        self.assertEqual(self.status("casting", "firewall lets tv in"), doctor.OK)
        # Through beam the config wins over the environment, so the doctor checks its port.
        with mock.patch.dict(os.environ, {"DLNA_PORT": "7000"}):
            self.assertEqual(self.status("casting", "firewall lets tv in"), doctor.OK)

    def test_cast_service(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10"\n')
        self.assertIn("not running", self.checks()[("casting", "cast service")]["detail"])
        sock = doctor.cast_socket()
        sock.parent.mkdir(parents=True)
        srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.addCleanup(srv.close)
        srv.bind(str(sock))
        srv.listen(1)
        self.assertEqual(self.checks()[("casting", "cast service")]["detail"], "running")

    def test_screen_is_linux_and_lg_only(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10"\n')
        self.tools.add("sunshine")
        with mock.patch.object(doctor, "is_linux", lambda: False):
            self.assertEqual(self.status("screen", "wireless screen"), doctor.SKIP)
        self.write('BEAM_TV_tv="samsung 192.0.2.10"\n')
        self.assertEqual(self.status("screen", "wireless screen"), doctor.SKIP)

    def test_developer_mode(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10"\n')
        self.tools |= {"sunshine", "hyprctl", "lgtv"}
        self.assertEqual(self.status("screen", "developer mode on tv"), doctor.WARN)
        self.assertEqual(self.calls, [])  # nothing asked without a token
        self.key("tv.lg-devmode-token")
        c = self.checks()[("screen", "developer mode on tv")]
        self.assertEqual(c["status"], doctor.OK)
        self.assertIn("remaining", c["detail"])
        self.assertEqual(self.calls[-1], (["lgtv", "devmode", "status"], {"BEAM_TV": "tv"}))
        self.devmode = (1, "lgtv: LG refused the Developer Mode token (expired)")
        c = self.checks()[("screen", "developer mode on tv")]
        self.assertEqual(c["status"], doctor.FAIL)
        self.assertIn("reinstall Moonlight", c["fix"])

    def test_only_read_only_commands_run(self):
        self.write()
        self.tools |= {"sunshine", "hyprctl", "lgtv"}
        self.key("living_room.lg-devmode-token")
        doctor.doctor()
        self.assertEqual({tuple(a) for a, _ in self.calls}, {("lgtv", "devmode", "status")})

    def test_output(self):
        self.write()
        out = doctor.render(doctor.doctor())
        self.assertIn("tv living_room:\n  ✗ paired: no pairing key  → beam setup", out)
        self.assertTrue(out.endswith("to fix"))
        with mock.patch("sys.stdout") as stdout:
            self.assertEqual(doctor.main(["--json"]), 1)
        data = json.loads("".join(c.args[0] for c in stdout.write.call_args_list))
        self.assertFalse(data["ok"])
        self.assertEqual(set(data["checks"][0]), {"group", "status", "title", "detail", "fix"})
        self.assertEqual(doctor.main(["--bogus"]), 2)


class BeamDoctorTests(unittest.TestCase):
    def test_beam_runs_doctor_even_when_the_config_names_a_missing_tv(self):
        # Other commands stop on this config; doctor has to get past it to explain it.
        with tempfile.TemporaryDirectory() as d:
            conf = pathlib.Path(d, "config", "beam")
            conf.mkdir(parents=True)
            (conf / "config").write_text('BEAM_TV=kitchen\nBEAM_TV_box="dlna 192.0.2.30"\n')
            env = {"HOME": d, "XDG_CONFIG_HOME": str(pathlib.Path(d, "config")),
                   "XDG_STATE_HOME": str(pathlib.Path(d, "state")), "XDG_RUNTIME_DIR": str(pathlib.Path(d, "run")),
                   "PATH": "/usr/bin:/bin", "BEAM_PYTHON": sys.executable}
            p = subprocess.run([shutil.which("bash"), str(ROOT / ".local" / "bin" / "beam"), "doctor", "--json"],
                               check=False, capture_output=True, text=True, env=env, timeout=60)
            self.assertEqual(p.returncode, 1, p.stderr)
            data = json.loads(p.stdout)
            got = {(c["group"], c["title"]): c["status"] for c in data["checks"]}
            self.assertEqual(got[("config", "commands go to")], "fail")


if __name__ == "__main__":
    unittest.main()
