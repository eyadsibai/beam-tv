"""beam doctor: every check against a temporary config, with the network and tools stubbed."""

import json
import os
import pathlib
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock

ROOT = pathlib.Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / ".local" / "share" / "beam"))
import doctor  # noqa: E402
import tvcommon  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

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
            mock.patch.object(doctor, "core_state", lambda: self.core),
        ]
        self.core = ("/b/beam-core", doctor.wanted_api(), "")
        self.rules = ""
        self.devmode = (0, "Developer Mode session: 31:12:00 remaining")
        for p in patches:
            p.start()
            self.addCleanup(p.stop)
        # What the checks read from the environment: the developer's shell mustn't leak in
        for name in ("BEAM_TV", "BEAM_SONOS", "DLNA_PORT", "BEAM_CORE_API", "BEAM_CORE_BIN"):
            os.environ.pop(name, None)

    real_core_state = staticmethod(doctor.core_state)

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

    def test_a_user_unit_that_still_runs_lgtv(self):
        self.write()
        units = self.conf.parent / "systemd" / "user"
        units.mkdir(parents=True)
        (units / "lgtv-devmode-renew.service").write_text(
            "[Service]\nExecStart=%h/.local/bin/beam devmode renew --quiet\n")   # the name alone is fine
        (units / "tv-off.service").write_text("[Service]\nExecStart=sh -c 'sleep 1; lgtv off'\n")
        (units / "old.service").write_text("[Service]\nExecStartPre=-/home/u/.local/bin/lgtv on\n")
        (units / "other.service").write_text("[Service]\nExecStart=/opt/bin/run-lgtv on\nExecStop=my_lgtv off\n")
        (units / "bare.service").write_text("[Service]\nExecStart=-lgtv off\n")
        flagged = {t for g, t in self.checks() if t.endswith(" runs lgtv")}
        self.assertEqual(flagged, {"tv-off.service runs lgtv", "old.service runs lgtv", "bare.service runs lgtv"})
        c = self.checks()[("tools", "old.service runs lgtv")]
        self.assertEqual(c["status"], doctor.WARN)
        self.assertIn("beam -t <name> tv <command>", c["detail"])
        self.assertIn("systemctl --user daemon-reload", c["fix"])

    def test_a_user_unit_that_still_runs_androidtv(self):
        self.write()
        units = self.conf.parent / "systemd" / "user"
        units.mkdir(parents=True)
        (units / "bed.service").write_text("[Service]\nExecStart=sh -c 'sleep 1; androidtv off'\n")
        (units / "both.service").write_text("[Service]\nExecStart=%h/.local/bin/androidtv off\nExecStop=lgtv off\n")
        # beam setup names a TV after its kind: these are beam's
        (units / "fine.service").write_text("[Service]\nExecStart=beam -t androidtv tv off\nExecStop=beam androidtv off\n")
        flagged = {t for g, t in self.checks() if t.endswith((" runs androidtv", " runs lgtv"))}
        self.assertEqual(flagged, {"bed.service runs androidtv", "both.service runs androidtv", "both.service runs lgtv"})
        c = self.checks()[("tools", "bed.service runs androidtv")]
        self.assertEqual((c["status"], c["detail"]),
                         (doctor.WARN, "androidtv is gone: an Android TV's commands are beam -t <name> tv <command>"))
        self.assertIn("systemctl --user daemon-reload", c["fix"])
        for tool, advice in doctor.REMOVED_TOOLS.items():
            self.assertEqual(doctor.unit_runs(f"[Service]\nExecStart=/usr/bin/{tool} off\n"), [tool])
            self.assertIn("beam -t <name> tv <command>", advice)

    def test_a_user_unit_that_still_runs_samsungtv(self):
        self.write()
        units = self.conf.parent / "systemd" / "user"
        units.mkdir(parents=True)
        (units / "bed.service").write_text("[Service]\nExecStart=sh -c 'sleep 1; samsungtv off'\n")
        (units / "both.service").write_text("[Service]\nExecStart=samsungtv off\nExecStop=lgtv off\n")
        (units / "fine.service").write_text("[Service]\nExecStart=beam -t samsungtv tv off\n")
        flagged = {t for g, t in self.checks() if t.endswith((" runs samsungtv", " runs lgtv"))}
        self.assertEqual(flagged, {"bed.service runs samsungtv", "both.service runs samsungtv", "both.service runs lgtv"})
        c = self.checks()[("tools", "bed.service runs samsungtv")]
        self.assertEqual((c["status"], c["detail"]),
                         (doctor.WARN, "samsungtv is gone: a Samsung TV's commands are beam -t <name> tv <command>"))
        self.assertIn("systemctl --user daemon-reload", c["fix"])
        for tool, advice in doctor.REMOVED_TOOLS.items():
            self.assertEqual(doctor.unit_runs(f"[Service]\nExecStart=/usr/bin/{tool} off\n"), [tool])
            self.assertIn("beam -t <name> tv <command>", advice)

    def test_a_user_unit_that_still_runs_cectv(self):
        self.write()
        units = self.conf.parent / "systemd" / "user"
        units.mkdir(parents=True)
        (units / "desk-off.service").write_text("[Service]\nExecStart=%h/.local/bin/cectv off\n")
        c = self.checks()[("tools", "desk-off.service runs cectv")]
        self.assertEqual(c["status"], doctor.WARN)
        self.assertIn("cectv find is beam adapters", c["detail"])
        self.assertEqual(set(doctor.REMOVED_TOOLS), {"lgtv", "samsungtv", "androidtv", "cectv"})

    def test_a_drop_in_that_still_runs_one(self):
        self.write()
        units = self.conf.parent / "systemd" / "user"
        drop_in = units / "bed.service.d"
        drop_in.mkdir(parents=True)
        (units / "bed.service").write_text("[Service]\nExecStart=beam -t bedroom tv off\n")
        (drop_in / "override.conf").write_text("[Service]\nExecStart=\nExecStart=androidtv off\n")
        (drop_in / "notes.txt").write_text("ExecStart=lgtv off\n")
        c = self.checks()[("tools", "bed.service.d/override.conf runs androidtv")]
        self.assertEqual(c["status"], doctor.WARN)
        self.assertIn(str(drop_in / "override.conf"), c["fix"])
        self.assertFalse([t for _, t in self.checks() if t.endswith(" runs lgtv")])

    def test_a_drop_in_for_every_service(self):
        self.write()
        drop_in = self.conf.parent / "systemd" / "user" / "service.d"
        drop_in.mkdir(parents=True)
        (drop_in / "tv.conf").write_text("[Service]\nExecStartPre=-cectv on\n")
        c = self.checks()[("tools", "service.d/tv.conf runs cectv")]
        self.assertEqual(c["status"], doctor.WARN)
        self.assertIn(str(drop_in / "tv.conf"), c["fix"])

    def test_a_unit_that_runs_several_of_them(self):
        for text in ("ExecStart=sh -c 'lgtv off; cectv off; lgtv off'", "ExecStart=lgtv off ; cectv off",
                     "ExecStart=lgtv off\nExecStop=cectv off"):
            with self.subTest(text=text):
                self.assertEqual(doctor.unit_runs(f"[Service]\n{text}\n"), ["lgtv", "cectv"])

    def test_lgtv_as_a_units_command_not_its_argument(self):
        for line, runs in (
                ("ExecStart=lgtv off", True),
                ("ExecStart=/usr/bin/lgtv off", True),
                ('ExecStart="/home/a b/lgtv" off', True),
                ("ExecStop=-+/usr/bin/lgtv off", True),
                ("ExecStart=/usr/bin/env LGTV_HOST=tv lgtv off", True),
                ("ExecStart=timeout -k 1 5s lgtv off", True),
                ("ExecStart=/bin/true ; /usr/bin/lgtv off", True),
                ("ExecStart=/bin/sh -c 'sleep 1; lgtv off'", True),
                ("ExecStart=bash -lc 'ping -c1 tv && exec lgtv off'", True),
                ("ExecStart=sh -c 'if true; then X=1 lgtv off; fi'", True),
                ("ExecStart=sh -c 'sleep 1; \\\n  lgtv off'", True),   # a line that goes on
                ("ExecStart=sh -c 'echo a#1; lgtv off'", True),
                ("ExecStart=lgtv off 'tv", True),   # quotes that don't close
                ("ExecStart=sh -c 'lgtv \"off'", False),
                ("ExecStart=sh -c", False),
                ("ExecStart=", False),
                ('ExecStart=/usr/bin/beam notify "lgtv is gone"', False),
                ("ExecStart=/usr/bin/beam notify lgtv", False),
                ("ExecStart=/usr/bin/cat /usr/share/doc/lgtv", False),
                ("ExecStart=sh -c 'beam notify \"bye; lgtv is gone\"'", False),
                ("ExecStart=sh -c 'echo lgtv off'", False),
                ("ExecStart=sh /home/u/lgtv", False),   # (a script's name: no -c)
                ("ExecStart=sh /home/u/run 'lgtv off'", False),
                ("ExecStart=sh -c 'sleep 1; %h/.local/bin/lgtv off'", True),
                # an empty one, which clears those before it, doesn't take the next line with it
                ("ExecStart=\nExecStart=/usr/bin/lgtv off", True),
                ("ExecStartPre=\nExecStart=%h/.local/bin/lgtv off", True),
                ("ExecStart =\t-lgtv off", True),
                # asking whether there's an lgtv isn't running it
                ("ExecStart=sh -c 'command -v lgtv >/dev/null || beam tv off'", False),
                ("ExecStart=sh -c 'if command -v lgtv; then beam tv off; fi'", False),
                ("ExecStart=sh -c 'command -V lgtv'", False),
                ("ExecStart=sh -c 'command -v lgtv && lgtv off'", True),
                ("ExecStart=sh -c 'command lgtv off'", True),
                ("ExecStart=sh -c 'command -p lgtv off'", True),
                # each word a command may follow
                ("ExecStart=sh -c 'if lgtv status; then true; fi'", True),
                ("ExecStart=sh -c 'if false; then true; elif lgtv status; then true; fi'", True),
                ("ExecStart=sh -c 'if false; then true; else lgtv off; fi'", True),
                ("ExecStart=sh -c 'while lgtv status; do sleep 1; done'", True),
                ("ExecStart=sh -c 'until lgtv status; do sleep 1; done'", True),
                ("ExecStart=sh -c 'for i in 1 2; do lgtv off; done'", True),
                ("ExecStart=sh -c '! lgtv status'", True),
                ("ExecStart=sh -c '{ lgtv off; }'", True),
                ("ExecStart=sh -c 'time lgtv off'", True),
                ("ExecStart=nohup lgtv off", True),
                ("ExecStart=setsid lgtv off", True),
                ("ExecStart=time -v lgtv off", True),
                ("ExecStart=nice -n 5 lgtv off", True),
                ("ExecStart=/usr/bin/sudo lgtv off", True),
                # the prefixes and directives
                *((f"ExecStart={prefix}lgtv off", True) for prefix in "-@+!:|"),
                *((f"{name}=lgtv off", True) for name in ("ExecCondition", "ExecStartPre", "ExecStartPost", "ExecReload",
                                                          "ExecStop", "ExecStopPost")),
                # only a -c (or -lc, -ce) has a script after it
                ("ExecStart=sh -ce 'lgtv off'", True),
                ("ExecStart=bash -x 'lgtv off'", False),
                ("ExecStart=bash --norc 'lgtv off'", False),
                ("ExecSearchPath=/opt/lgtv", False),
                ("# ExecStart=lgtv off", False),
                ("Description=lgtv off", False)):
            with self.subTest(line=line):
                self.assertEqual(doctor.unit_runs(f"[Service]\n{line}\n"), ["lgtv"] if runs else [])

    def test_recent_errors_from_both_log_files(self):
        path = tvcommon.log_path()
        path.parent.mkdir(parents=True)
        now = time.strftime("%Y-%m-%dT%H:%M:%S.000+0000")
        path.with_name("beam.log.1").write_text(f"{now} lgtv ERROR [1] rotated out\n")
        path.write_text(f"{now} cast INFO [2] playing\n")
        r = doctor.Report()
        doctor.check_log(r)
        self.assertEqual([c["detail"] for c in r.checks if c["status"] == doctor.WARN], ["lgtv: [1] rotated out"])
        path.unlink()   # either file may be missing
        r = doctor.Report()
        doctor.check_log(r)
        self.assertEqual(len([c for c in r.checks if c["status"] == doctor.WARN]), 1)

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

    def test_a_scene_called_like_a_command_is_worth_knowing(self):
        self.write()
        (self.conf / "scenes").mkdir()
        for name in ("youtube", "web", "notify", "movie"):
            (self.conf / "scenes" / name).write_text("tv on\n")
        checks = self.checks()
        self.assertEqual(checks[("config", "scene youtube")]["status"], doctor.WARN)
        self.assertIn("still runs the scene, but beam web and the MCP server hide it",
                      checks[("config", "scene youtube")]["detail"])
        self.assertIn("scenes/youtube-scene", checks[("config", "scene youtube")]["fix"])
        self.assertIn("so it runs instead", checks[("config", "scene web")]["detail"])
        self.assertEqual(checks[("config", "scene notify")]["status"], doctor.WARN)   # a command since #123
        self.assertIn("so it runs instead", checks[("config", "scene notify")]["detail"])
        self.assertNotIn(("config", "scene movie"), checks)

    def test_an_android_tv_on_other_ports(self):
        # an emulator behind adb forwards: doctor knocks on its api_port, not 6466
        self.write('BEAM_TV=emulator\nBEAM_TV_emulator="androidtv 127.0.0.1 api_port=16466 pair_port=16467"\n')
        self.open_ports |= {("127.0.0.1", 16466)}
        self.assertEqual(self.status("tv emulator", "answers"), doctor.OK)
        self.assertNotIn(("config", "emulator"), self.checks())  # valid ports: no config complaint
        # unset: the usual 6466
        self.assertEqual(doctor.tv_ports({"kind": "androidtv"}), (6466,))
        self.assertEqual(doctor.tv_ports({"kind": "androidtv", "api_port": ""}), (6466,))

    def test_an_android_tv_port_that_isnt_one_fails(self):
        # androidtv refuses such a config before connecting, so the doctor mustn't knock on 6466
        # and call it fine
        for key, bad in (("api_port", "70000"), ("api_port", "²"), ("pair_port", "0"), ("pair_port", "x")):
            with self.subTest(key=key, bad=bad):
                self.write(f'BEAM_TV=emulator\nBEAM_TV_emulator="androidtv 127.0.0.1 {key}={bad}"\n')
                self.open_ports |= {("127.0.0.1", 6466)}
                checks = self.checks()
                c = checks[("config", "emulator")]
                self.assertEqual(c["status"], doctor.FAIL)
                self.assertIn(f"{key}={bad}", c["detail"])
                self.assertFalse(doctor.doctor().ok)
                want = doctor.SKIP if key == "api_port" else doctor.OK
                self.assertEqual(checks[("tv emulator", "answers")]["status"], want)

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

    def test_a_chromecast_answers_on_the_cast_port_and_needs_no_pairing_or_mac(self):
        self.write('BEAM_TV_kitchen="chromecast 192.0.2.40"\n')
        checks = self.checks()
        self.assertEqual(checks[("tv kitchen", "answers")]["status"], doctor.WARN)  # its TV is off
        self.assertNotIn(("config", "kitchen"), checks)  # a kind doctor knows
        self.open_ports.add(("192.0.2.40", 8009))
        checks = self.checks()
        self.assertEqual(checks[("tv kitchen", "answers")]["status"], doctor.OK)
        self.assertNotIn(("tv kitchen", "paired"), checks)
        self.assertNotIn(("tv kitchen", "can be woken"), checks)

    def test_cast_on_a_tv_that_isnt_an_android_tv_is_ignored_with_a_warning(self):
        self.write('BEAM_TV_living="lg 192.0.2.10 cast=yes"\nBEAM_TV_bedroom="androidtv 192.0.2.31 cast=yes"\n')
        checks = self.checks()
        self.assertEqual(checks[("config", "living")]["status"], doctor.WARN)
        self.assertNotIn(("config", "bedroom"), checks)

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
        # A Sonos is set up, but needs no soco-cli: Beam speaks to it itself
        self.assertNotIn(("tools", "sonos (soco-cli)"), checks)

    def test_heos_and_musiccast_speakers_are_asked_on_their_own_ports(self):
        self.write('BEAM_TV_box="dlna 192.0.2.30 speaker=den"\nBEAM_SPEAKER_den="heos 192.0.2.21"\n'
                   'BEAM_SPEAKER_study="musiccast 192.0.2.22"\nBEAM_SPEAKER_odd="bose 192.0.2.23"\n')
        self.tools.discard("sonos")
        self.open_ports |= {("192.0.2.21", 1255), ("192.0.2.22", 1400)}
        checks = self.checks()
        self.assertEqual(checks[("speaker den", "answers")]["status"], doctor.OK)
        self.assertEqual(checks[("speaker study", "answers")]["status"], doctor.FAIL)  # MusicCast is port 80
        self.assertEqual(checks[("config", "speaker odd")]["status"], doctor.FAIL)
        self.assertNotIn(("tools", "sonos (soco-cli)"), checks)  # soco-cli is for a Sonos only
        self.assertNotIn(("config", "box"), checks)  # its speaker= is set up

    def test_a_speaker_port_out_of_range_is_a_config_failure_not_a_network_one(self):
        self.write('BEAM_TV_box="dlna 192.0.2.30"\nBEAM_SPEAKER_a="heos 192.0.2.21 port=0"\n'
                   'BEAM_SPEAKER_b="musiccast 192.0.2.22 port=70000"\nBEAM_SPEAKER_c="heos 192.0.2.23 port=x"\n'
                   'BEAM_SPEAKER_d="heos 192.0.2.24 port=1256"\n')
        self.open_ports.add(("192.0.2.24", 1256))
        probed = []
        real = doctor.port_open
        with mock.patch.object(doctor, "port_open", lambda h, p, timeout=1.5: probed.append((h, p)) or real(h, p)):
            checks = self.checks()
        for name in ("a", "b", "c"):
            with self.subTest(name=name):
                self.assertEqual(checks[("config", f"speaker {name}")]["status"], doctor.FAIL)
                self.assertIn("isn't a port", checks[("config", f"speaker {name}")]["detail"])
                self.assertNotIn((f"speaker {name}", "answers"), checks)
        self.assertFalse([p for p in probed if p[0] in ("192.0.2.21", "192.0.2.22", "192.0.2.23")])
        self.assertEqual(checks[("speaker d", "answers")]["status"], doctor.OK)  # a valid port= is used

    def test_a_tv_linked_to_a_missing_speaker(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10 sonos=gone"\n')
        c = self.checks()[("config", "tv")]
        self.assertIn("gone", c["detail"])

    def test_cec_tv(self):
        self.write('BEAM_TV_desk="cec auto"\n')
        self.tools.add("cec-client")
        devices, usable = ["/dev/cec0"], set()
        with mock.patch.object(doctor, "cec_devices", lambda: devices), \
                mock.patch.object(doctor, "can_use", lambda p: p in usable), \
                mock.patch.object(doctor, "group_of", lambda p: "video"), \
                mock.patch.object(doctor, "present", lambda p: p in devices):
            self.assertEqual(self.status("tv desk", "cec-client"), doctor.OK)
            c = self.checks()[("tv desk", "adapter")]
            self.assertEqual(c["status"], doctor.FAIL)
            self.assertIn("usermod -aG video", c["fix"])
            usable.add("/dev/cec0")
            self.assertEqual(self.status("tv desk", "adapter"), doctor.OK)
            devices.clear()
            self.assertEqual(self.status("tv desk", "adapter"), doctor.WARN)
            self.tools.discard("cec-client")
            self.assertEqual(self.status("tv desk", "cec-client"), doctor.FAIL)
            # A named adapter that isn't there
            self.write('BEAM_TV_desk="cec /dev/cec1 addr=4"\n')
            self.assertEqual(self.status("tv desk", "adapter"), doctor.FAIL)
        # No network: nothing probed, and no firewall rule to look for
        self.rules = "### tuple ### allow any 8765 0.0.0.0/0 any 192.0.2.99 in\n"
        checks = self.checks()
        self.assertNotIn(("casting", "firewall lets desk in"), checks)
        self.assertFalse(any(c["status"] == doctor.FAIL and c["group"] == "config" for c in checks.values()))
        with mock.patch.object(doctor, "is_linux", lambda: False):
            c = self.checks()[("tv desk", "HDMI-CEC")]
        self.assertEqual(c["status"], doctor.FAIL)
        self.assertIn("macOS", c["detail"])

    def test_only_pulse_eight_serial_ports_count_as_cec_adapters(self):
        with tempfile.TemporaryDirectory() as d:
            for tty, vendor in (("ttyACM0", "2548"), ("ttyACM1", "2341")):   # the adapter, an Arduino
                usb = pathlib.Path(d, "usb", tty)
                (usb / "intf").mkdir(parents=True)
                (usb / "idVendor").write_text(vendor + "\n")
                pathlib.Path(d, tty).mkdir()
                pathlib.Path(d, tty, "device").symlink_to(usb / "intf")
            with mock.patch.object(doctor, "SYS_TTY", d), \
                    mock.patch.object(doctor.glob, "glob", lambda pat: ["/dev/ttyACM0", "/dev/ttyACM1"] if "ttyACM" in pat else []):
                self.assertEqual(doctor.cec_devices(), ["/dev/ttyACM0"])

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

    def test_firewall_first_matching_rule_wins(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10"\n')
        allow = "### tuple ### allow any 8765 0.0.0.0/0 any 192.0.2.10 in\n"
        # A deny that covers the TV, before the allow: blocked, and adding another allow won't help
        self.rules = "### tuple ### deny any any 0.0.0.0/0 any 192.0.2.0/24 in\n" + allow
        c = self.checks()[("casting", "firewall lets tv in")]
        self.assertEqual(c["status"], doctor.FAIL)
        self.assertIn("earlier", c["detail"])
        self.assertIn("ufw insert 1 allow from 192.0.2.10 to any port 8765", c["fix"])
        self.rules = "### tuple ### reject_log tcp 8000:9000 0.0.0.0/0 any 0.0.0.0/0 in\n" + allow
        self.assertEqual(self.status("casting", "firewall lets tv in"), doctor.FAIL)
        # After the allow, or for something else, a deny doesn't matter
        for other in ("### tuple ### deny any 8765 0.0.0.0/0 any 192.0.2.99 in\n",
                      "### tuple ### deny any 22 0.0.0.0/0 any 0.0.0.0/0 in\n",
                      "### tuple ### deny udp 8765 0.0.0.0/0 any 192.0.2.10 in\n",
                      "### tuple ### deny any 8765 0.0.0.0/0 any 192.0.2.10 out\n",
                      "### tuple ### route:deny any 8765 0.0.0.0/0 any 192.0.2.10 in\n"):
            self.rules = other + allow
            self.assertEqual(self.status("casting", "firewall lets tv in"), doctor.OK, other)
        self.rules = allow + "### tuple ### deny any any 0.0.0.0/0 any 192.0.2.10 in\n"
        self.assertEqual(self.status("casting", "firewall lets tv in"), doctor.OK)
        # Ranges, lists and subnets that cover the TV and port, with logging, allow it too
        self.rules = "### tuple ### allow_log tcp 80,8000:9000 0.0.0.0/0 any 192.0.2.0/24 in\n"
        self.assertEqual(self.status("casting", "firewall lets tv in"), doctor.OK)

    def test_firewall_unverified_when_the_rules_cant_settle_it(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10"\n')
        allow = "### tuple ### allow any 8765 0.0.0.0/0 any 192.0.2.10 in\n"
        for first in ("### tuple ### deny any 8765 0.0.0.0/0 any 192.0.2.10 in_eth0\n",   # one interface
                      "### tuple ### deny any 8765 192.0.2.5 any 192.0.2.10 in\n",        # one of our addresses
                      "### tuple ### deny any 8765 0.0.0.0/0 5000 192.0.2.10 in\n",       # the TV's source port
                      "### tuple ### deny tcp 8765 0.0.0.0/0 any 0.0.0.0/0 Beam - in\n"):  # an app profile
            self.rules = first + allow
            c = self.checks()[("casting", "firewall lets tv in")]
            self.assertEqual(c["status"], doctor.WARN, first)
            self.assertIn("can't tell", c["detail"])
        # A TV saved by name, not address: a rule for an address may or may not be it
        self.write('BEAM_TV_tv="lg LGwebOSTV.local"\n')
        self.rules = allow
        self.assertEqual(self.status("casting", "firewall lets tv in"), doctor.WARN)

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
        # Where cast itself listens
        self.assertEqual(sock, pathlib.Path(tvcommon.runtime_dir("cast"), "control.sock"))
        srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.addCleanup(srv.close)
        srv.bind(str(sock))
        srv.listen(1)
        self.assertEqual(self.checks()[("casting", "cast service")]["detail"], "running")

    def test_an_unsafe_cast_folder_is_reported(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10"\n')
        run = pathlib.Path(self.tmp.name, "run")
        run.mkdir()
        (run / "cast").write_text("not a folder")
        c = self.checks()[("casting", "cast service")]
        self.assertEqual(c["status"], doctor.FAIL)
        self.assertIn("isn't a directory", c["detail"])

    def test_old_settings_are_reported_not_migrated(self):
        # An old layout that any other beam command would copy over (and write a marker for)
        old = pathlib.Path(self.tmp.name, "config", "media")
        old.mkdir()
        (old / "config").write_text("MEDIA_TV=lg\n")
        self.write()
        settings = sorted(pathlib.Path(self.tmp.name, d) for d in ("config", "state"))
        before = sorted(p for d in settings for p in d.rglob("*"))
        checks = self.checks()
        self.assertEqual(sorted(p for d in settings for p in d.rglob("*")), before)
        self.assertFalse(pathlib.Path(self.tmp.name, "state").exists())   # no migration marker
        c = checks[("config", "old settings")]
        self.assertEqual(c["status"], doctor.WARN)
        self.assertIn("beam tvs", c["fix"])
        # The config's own settings are still read, as before
        self.assertEqual(checks[("config", "commands go to")]["detail"], "living_room")

    def test_screen_is_linux_and_lg_only(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10"\n')
        self.tools.add("sunshine")
        with mock.patch.object(doctor, "is_linux", lambda: False):
            self.assertEqual(self.status("screen", "wireless screen"), doctor.SKIP)
        self.write('BEAM_TV_tv="samsung 192.0.2.10"\n')
        self.assertEqual(self.status("screen", "wireless screen"), doctor.SKIP)

    def test_screen_on_an_android_tv(self):
        self.write('BEAM_TV_tv="androidtv 192.0.2.10"\n')
        self.tools |= {"sunshine", "hyprctl"}
        self.assertEqual(self.status("screen", "sunshine"), doctor.OK)
        self.assertNotIn(("screen", "developer mode on tv"), self.checks())   # LG's alone
        self.assertEqual(self.calls, [])

    def test_network_debugging_needs_adb(self):
        self.write('BEAM_TV_tv="androidtv 192.0.2.10"\n')
        self.assertNotIn(("tv tv", "network debugging"), self.checks())       # not set up: not mentioned
        self.write('BEAM_TV_tv="androidtv 192.0.2.10 adb=1"\n')
        c = self.checks()[("tv tv", "network debugging")]
        self.assertEqual(c["status"], doctor.WARN)
        self.assertIn("android-tools", c["fix"])
        self.tools.add("adb")
        self.assertEqual(self.status("tv tv", "network debugging"), doctor.OK)
        self.assertEqual(self.calls, [])                                        # adb isn't run

    def test_developer_mode(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10"\n')
        self.tools |= {"sunshine", "hyprctl", "beam"}
        c = self.checks()[("screen", "developer mode on tv")]
        self.assertEqual(c["status"], doctor.WARN)
        self.assertIn("can't renew", c["detail"])
        self.assertNotIn("hours", c["detail"])  # how long a session lasts isn't ours to say
        self.assertEqual(self.calls, [])  # nothing asked without a token
        self.key("tv.lg-devmode-token")
        c = self.checks()[("screen", "developer mode on tv")]
        self.assertEqual(c["status"], doctor.OK)
        self.assertIn("remaining", c["detail"])
        self.assertEqual(self.calls[-1], (["beam", "tv", "devmode", "status"], {"BEAM_TV": "tv"}))
        self.devmode = (1, "lgtv: LG refused the Developer Mode token (expired)")
        c = self.checks()[("screen", "developer mode on tv")]
        self.assertEqual(c["status"], doctor.FAIL)
        self.assertIn("reinstall Moonlight", c["fix"])

    def test_developer_mode_without_beam_core_says_so(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10"\n')
        self.tools |= {"sunshine", "hyprctl", "beam"}
        self.key("tv.lg-devmode-token")
        self.core = ("/b/beam-core", None, "not installed")
        c = self.checks()[("screen", "developer mode on tv")]
        self.assertEqual(c["status"], doctor.WARN)
        self.assertIn("beam-core isn't there", c["detail"])
        self.assertNotIn("couldn't check the session with LG", c["detail"])
        self.assertIn("install Go", c["fix"])
        self.assertEqual(self.calls, [])

    def test_beam_core(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10"\n')
        self.assertEqual(self.status("tools", "beam-core"), doctor.OK)
        want = doctor.wanted_api()
        self.assertIsInstance(want, int)   # the bash beam's BEAM_CORE_API, read from it
        self.core = ("/b/beam-core", want + 1, "")
        c = self.checks()[("tools", "beam-core")]
        self.assertEqual(c["status"], doctor.WARN)
        self.assertIn(f"it offers {want + 1}, beam needs {want}", c["detail"])
        self.assertIn("./install.sh", c["fix"])
        self.core = ("/b/beam-core", None, "not installed")
        c = self.checks()[("tools", "beam-core")]
        self.assertEqual(c["status"], doctor.FAIL)   # an LG TV is set up: its commands need it
        self.assertIn("not installed: /b/beam-core", c["detail"])
        # and any other whose commands are in it
        for tv in ("samsung 192.0.2.10", "cec auto", "androidtv 192.0.2.10", "chromecast 192.0.2.10"):
            self.write(f'BEAM_TV_tv="{tv}"\n')
            self.assertEqual(self.status("tools", "beam-core"), doctor.FAIL)
        self.write('BEAM_TV_tv="dlna 192.0.2.10"\n')
        self.assertEqual(self.status("tools", "beam-core"), doctor.WARN)
        for speaker in ('BEAM_SONOS_arc=192.0.2.11\n', 'BEAM_SPEAKER_den="heos 192.0.2.11"\n',
                        'BEAM_SPEAKER_study="musiccast 192.0.2.11"\n'):   # a speaker needs it, whatever the TV
            with self.subTest(speaker=speaker):
                self.write('BEAM_TV_tv="dlna 192.0.2.10"\n' + speaker)
                c = self.checks()[("tools", "beam-core")]
                self.assertEqual(c["status"], doctor.FAIL)
                self.assertIn("a speaker's commands", c["detail"])

    def test_core_state_asks_the_real_one(self):
        # A beam-core that answers --api; one from before --api (no tool by that name); none
        d = pathlib.Path(self.tmp.name)
        core = d / "beam-core"
        for script, api in (('[ "$1" = --api ] && echo 7', 7), ('echo "no tool called $1" >&2; exit 127', 0)):
            core.write_text(f"#!/bin/sh\n{script}\n")
            core.chmod(0o755)
            with mock.patch.dict(os.environ, {"BEAM_CORE_BIN": str(core)}):
                self.assertEqual(self.real_core_state(), (core, api, ""))
        with mock.patch.dict(os.environ, {"BEAM_CORE_BIN": str(d / "none")}):
            self.assertEqual(self.real_core_state(), (d / "none", None, "not installed"))

    def test_developer_mode_unchecked_is_not_expired(self):
        self.write('BEAM_TV_tv="lg 192.0.2.10"\n')
        self.tools |= {"sunshine", "hyprctl", "beam"}
        self.key("tv.lg-devmode-token")
        for result in ((None, "Command '['beam', 'tv', 'devmode', 'status']' timed out after 20 seconds"),
                       (1, "lgtv: couldn't reach developer.lge.com (timed out)"),
                       (1, "")):
            self.devmode = result
            c = self.checks()[("screen", "developer mode on tv")]
            self.assertEqual(c["status"], doctor.WARN, result)
            self.assertIn("couldn't check", c["detail"])
            self.assertIn("try again", c["fix"])
            self.assertNotIn("reinstall", c["fix"])

    def test_only_read_only_commands_run(self):
        self.write()
        self.tools |= {"sunshine", "hyprctl", "beam"}
        self.key("living_room.lg-devmode-token")
        doctor.doctor()
        self.assertEqual({tuple(a) for a, _ in self.calls}, {("beam", "tv", "devmode", "status")})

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
        # Only the basic tools, none of Beam's; where they are (Nix's build has no /usr/bin)
        coreutils = os.path.dirname(shutil.which("readlink") or "/usr/bin/readlink")
        plain_path = os.pathsep.join(dict.fromkeys([coreutils, "/usr/bin", "/bin"]))
        # Other commands stop on this config; doctor has to get past it to explain it.
        with tempfile.TemporaryDirectory() as d:
            conf = pathlib.Path(d, "config", "beam")
            conf.mkdir(parents=True)
            (conf / "config").write_text('BEAM_TV=kitchen\nBEAM_TV_box="dlna 192.0.2.30"\n')
            env = {"HOME": d, "XDG_CONFIG_HOME": str(pathlib.Path(d, "config")),
                   "XDG_STATE_HOME": str(pathlib.Path(d, "state")), "XDG_RUNTIME_DIR": str(pathlib.Path(d, "run")),
                   "PATH": plain_path, "BEAM_PYTHON": sys.executable, "BEAM_NO_DISCOVERY": "1"}
            p = subprocess.run([shutil.which("bash"), str(ROOT / ".local" / "bin" / "beam"), "doctor", "--json"],
                               check=False, capture_output=True, text=True, env=env, timeout=60)
            self.assertEqual(p.returncode, 1, p.stderr)
            data = json.loads(p.stdout)
            got = {(c["group"], c["title"]): c["status"] for c in data["checks"]}
            self.assertEqual(got[("config", "commands go to")], "fail")


if __name__ == "__main__":
    unittest.main()
