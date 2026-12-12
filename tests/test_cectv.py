"""cectv, and beam with a TV over HDMI-CEC, against a stand-in cec-client
(tests/stubs/cec_client.py) that records what it's asked and answers the way libcec's does.
Nothing here opens a real adapter: every cec-client, TV tool and desktop tool on PATH is
a stub."""

import atexit
import contextlib
import importlib.util
import io
import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import time
import unittest
from importlib.machinery import SourceFileLoader
from unittest import mock

sys.dont_write_bytecode = True
ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN = ROOT / ".local" / "bin"
SHARE = ROOT / ".local" / "share" / "beam"
STUB = ROOT / "tests" / "stubs" / "cec_client.py"
sys.path.insert(0, str(SHARE))

import tvcommon  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN


def load_cectv():
    spec = importlib.util.spec_from_loader("cectv", SourceFileLoader("cectv", str(BIN / "cectv")))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


cectv = load_cectv()

# The other tools beam might run: stubs that fail, ahead of any real ones (/usr/bin/lgtv,
# say), so nothing here reaches a TV, a speaker or the desktop
FAILING = ["lgtv", "samsungtv", "androidtv", "dlna", "tv-screen", "sonos", "sudo", "ufw", "systemctl",
           "omarchy-shell", "notify-send"]


# The variables that name a TV or caster outside the config: none is wanted here
TV_HOSTS = ("CAST_HOST", "LGTV_HOST", "SAMSUNGTV_HOST", "ANDROIDTV_HOST", "ROKU_HOST")

_SYSTEM = []


def system_tools():
    """The system's tools, as links in a folder of our own (made once): every one but
    cec-client and FAILING's, so a real cec-client, and the adapter it would open, is never
    on a sandbox's PATH."""
    if not _SYSTEM:
        tmp = tempfile.TemporaryDirectory(prefix="beam-cec-system-")
        atexit.register(tmp.cleanup)
        system = pathlib.Path(tmp.name)
        for tool in ("python3", "jq", "bash", "sed", "awk", "column", "mktemp", "cat", "seq"):
            d = pathlib.Path(shutil.which(tool) or "/nonexistent").parent
            for f in d.iterdir() if d.is_dir() else ():
                if f.name == "cec-client" or f.name in FAILING or (system / f.name).exists():
                    continue
                if f.is_file() and os.access(f, os.X_OK):
                    (system / f.name).symlink_to(f)
        _SYSTEM.append(str(system))
    return _SYSTEM[0]


class Sandbox:
    """A scratch HOME with a config, a PATH of stubs, and the stand-in cec-client's log."""

    def __init__(self, config='BEAM_TV_desk="cec auto"\n', cec_client=True):
        self.tmp = tempfile.TemporaryDirectory(prefix="beam-cec-")
        self.root = pathlib.Path(self.tmp.name)
        (self.root / "config" / "beam").mkdir(parents=True)
        (self.root / "config" / "beam" / "config").write_text(config)
        run = self.root / "run"
        run.mkdir(mode=0o700)
        fail = self.root / "fail"
        fail.mkdir()
        for name in FAILING:
            (fail / name).write_text("#!/bin/sh\nexit 1\n")
            (fail / name).chmod(0o755)
        self.log = self.root / "cec.log"
        # cec-client: the stand-in, run by this Python (no /usr/bin/env in Nix's build sandbox)
        self.cec = self.root / "cec"
        self.cec.mkdir()
        (self.cec / "cec-client").write_text(f'#!/bin/sh\nexec "{sys.executable}" -B "{STUB}" "$@"\n')
        (self.cec / "cec-client").chmod(0o755)
        self.path = os.pathsep.join([str(fail), *([str(self.cec)] if cec_client else []), system_tools()])
        self.env = {"HOME": str(self.root), "XDG_CONFIG_HOME": str(self.root / "config"),
                    "XDG_STATE_HOME": str(self.root / "state"), "XDG_RUNTIME_DIR": str(run),
                    "PATH": self.path, "CEC_STUB_LOG": str(self.log), "LANG": "C.UTF-8", "BEAM_NO_DISCOVERY": "1"}

    def full_env(self, **extra):
        # A developer's shell (or a sandbox) mustn't pick the TV: CAST_HOST would send beam
        # cast to another TV, and LGTV_HOST and the rest would point the tools elsewhere
        env = {k: v for k, v in os.environ.items()
               if not k.startswith(("BEAM_", "CEC_STUB_", "CECTV_")) and k not in ("PATH", "HOME", *TV_HOSTS)}
        return {**env, **self.env, **extra}

    def entries(self):
        if not self.log.exists():
            return []
        return [json.loads(line) for line in self.log.read_text().splitlines()]

    def inputs(self, raw=False):
        """The commands cec-client was sent; without the `self` that follows each one, unless raw."""
        return [e["in"] for e in self.entries() if "in" in e and (raw or e["in"] != "self")]

    def argvs(self):
        return [e["argv"] for e in self.entries() if "argv" in e]

    def clear(self):
        self.log.unlink(missing_ok=True)

    def cleanup(self):
        self.tmp.cleanup()


LINUX_ONLY = unittest.skipUnless(sys.platform.startswith("linux"), "HDMI-CEC is Linux only")


@LINUX_ONLY
class CectvTests(unittest.TestCase):
    """cectv run as a command, as beam runs it."""

    config = 'BEAM_TV_desk="cec auto"\n'

    def setUp(self):
        self.box = Sandbox(self.config)
        self.addCleanup(self.box.cleanup)

    def cectv(self, *args, stdin=None, **env):
        return subprocess.run([sys.executable, "-B", str(BIN / "cectv"), *args], input=stdin, capture_output=True,
                              text=True, timeout=60, env=self.box.full_env(**env), check=False)

    # status

    def test_status_asks_power_name_and_audio_in_one_session(self):
        out = self.cectv("status")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertEqual(out.stdout.splitlines(), ["tv:      TV (HDMI-CEC, auto)", "power:   on"])
        self.assertEqual(self.box.inputs(), ["pow 0", "name 0", "gas"])
        # one cec-client, not in single-command mode, as a playback device called Beam;
        # stopped with Ctrl+C's signal, never `q` (which may switch the bus off)
        self.assertEqual(self.box.argvs(), [["-d", "1", "-t", "p", "-o", "Beam"]])
        self.assertIn({"signal": 2}, self.box.entries())
        self.assertNotIn("q", self.box.inputs())

    def test_each_answer_ends_at_the_answer_to_self_not_a_prompt(self):
        # cec-client says "waiting for input" after a command only when it left part of the
        # line unread, which `pow 0` and `gas` don't: so each command is followed by `self`
        out = self.cectv("status")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertEqual(self.box.inputs(raw=True), ["pow 0", "self", "name 0", "self", "gas", "self"])

    def test_an_older_libcec_without_gas(self):
        # libcec before 7.1.1 (Ubuntu 24.04 has 6.0.2) has no `gas`: no level to report
        old = {"CEC_STUB_VERSION": "6.0.2", "CEC_STUB_AUDIO": "14"}
        out = self.cectv("status", **old)
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertNotIn("volume", out.stdout)
        out = self.cectv("vol", "20", **old)
        self.assertEqual(out.returncode, 1)
        self.assertIn("use vol up and vol down", out.stderr)
        self.box.clear()
        self.assertEqual(self.cectv("vol", "up", **old).returncode, 0)
        self.assertEqual(self.box.inputs(), ["volup"])   # the audio system answers volup itself
        self.box.clear()
        self.assertEqual(self.cectv("mute", **old).returncode, 0)
        self.assertEqual(self.box.inputs(), ["gas", "tx 40:44:65", "tx 40:45"])

    def test_status_reports_the_audio_systems_volume(self):
        out = self.cectv("status", CEC_STUB_AUDIO="94")   # 0x80 muted, volume 0x14
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertIn("volume:  20 (muted)", out.stdout)
        out = self.cectv("status", CEC_STUB_AUDIO="1e")
        self.assertIn("volume:  30", out.stdout.splitlines())

    def test_status_of_a_tv_in_standby_fails_for_scripts_waiting_for_it(self):
        out = self.cectv("status", CEC_STUB_POWER="standby")
        self.assertEqual(out.returncode, 1)
        self.assertIn("power:   standby", out.stdout)
        out = self.cectv("status", CEC_STUB_POWER="to-standby")
        self.assertIn("power:   turning off", out.stdout)
        self.assertEqual(out.returncode, 1)

    def test_status_of_a_tv_that_doesnt_answer(self):
        out = self.cectv("status", CEC_STUB_POWER="unknown")
        self.assertEqual(out.returncode, 1)
        self.assertEqual(out.stdout, "")
        self.assertIn("didn't answer over HDMI-CEC", out.stderr)
        self.assertEqual(self.box.inputs(), ["pow 0"])

    def test_beam_test_cec_wait_caps_the_waits(self):
        # for the contract tests, which run cectv as a program: the open and command waits
        out = self.cectv("on", CEC_STUB_HANG="on", BEAM_TEST_CEC_WAIT="1")
        self.assertEqual(out.returncode, 1)
        self.assertEqual(out.stderr, "cectv: cec-client didn't finish 'on' within 2s\n")

    def test_the_stand_in_logs_q_and_stops(self):
        # so a test can fail on a `q`, which may put the bus in standby
        p = subprocess.run(["cec-client", "-d", "1"], input="q\npow 0\n", capture_output=True, text=True,
                           timeout=30, env=self.box.full_env(), check=False)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.box.inputs(), ["q"])
        self.assertNotIn("power status", p.stdout)

    def test_the_stand_ins_power_after_and_busy_lines(self):
        env = self.box.full_env(CEC_STUB_POWER_AFTER="1:standby", CEC_STUB_BUSY_LINES="2")
        for want in ("on", "standby", "standby"):
            p = subprocess.run(["cec-client", "-s"], input="pow 0\n", capture_output=True, text=True, timeout=30,
                               env=env, check=False)
            self.assertEqual(p.stdout.splitlines()[-3:], ["source activated: TV (0)",
                                                         p.stdout.splitlines()[-2], f"power status: {want}"])
            self.assertIn("not acked", p.stdout.splitlines()[-2])

    # power and input: one command each, through cec-client -s

    def test_on_off_and_input_are_single_commands(self):
        for cmd, sent in (("on", "on 0"), ("off", "standby 0"), ("input", "as")):
            self.box.clear()
            out = self.cectv(cmd)
            self.assertEqual(out.returncode, 0, out.stderr)
            self.assertEqual(self.box.inputs(), [sent], cmd)
            self.assertEqual(self.box.argvs(), [["-s", "-d", "1", "-t", "p", "-o", "Beam"]], cmd)

    def test_input_takes_no_port(self):
        out = self.cectv("input", "2")
        self.assertEqual(out.returncode, 1)
        self.assertIn("switches the TV to this computer", out.stderr)
        self.assertEqual(self.box.entries(), [])

    # keys

    def test_keys_are_pressed_and_released_from_our_own_address(self):
        out = self.cectv("key", "up", "OK", "back", CEC_STUB_SELF="8")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertEqual(self.box.inputs(), ["tx 80:44:01", "tx 80:45", "tx 80:44:00", "tx 80:45",
                                             "tx 80:44:0D", "tx 80:45"])

    def test_media_verbs_are_keys(self):
        for verb, code in (("play", "44"), ("pause", "46"), ("stop", "45"), ("ff", "49"), ("rew", "48"),
                           ("next", "4B"), ("prev", "4C")):
            self.box.clear()
            out = self.cectv(verb)
            self.assertEqual(out.returncode, 0, out.stderr)
            self.assertEqual(self.box.inputs(), [f"tx 40:44:{code}", "tx 40:45"], verb)

    def test_an_unknown_key_sends_nothing(self):
        out = self.cectv("key", "up", "netflix")
        self.assertEqual(out.returncode, 1)
        self.assertIn("no HDMI-CEC key 'netflix'", out.stderr)
        self.assertEqual(self.box.entries(), [])

    # volume and mute

    def test_volume_keys_go_to_the_audio_system_when_there_is_one(self):
        out = self.cectv("vol", "up", CEC_STUB_AUDIO="14")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertEqual(self.box.inputs(), ["volup"])
        self.box.clear()
        self.cectv("key", "VOLUMEDOWN", "volume_up", CEC_STUB_AUDIO="14")
        self.assertEqual(self.box.inputs(), ["voldown", "volup"])

    def test_volume_keys_go_to_the_tv_without_an_audio_system(self):
        out = self.cectv("vol", "up")
        self.assertEqual(out.returncode, 0, out.stderr)
        # libcec answers 7F (no audio system), so the TV gets the key
        self.assertEqual(self.box.inputs(), ["volup", "tx 40:44:41", "tx 40:45"])

    def test_vol_shows_and_steps_to_a_level(self):
        out = self.cectv("vol", CEC_STUB_AUDIO="14")
        self.assertEqual((out.returncode, out.stdout.strip()), (0, "20"))
        self.box.clear()
        out = self.cectv("vol", "30", CEC_STUB_AUDIO="14")   # the stub steps by 2
        self.assertEqual((out.returncode, out.stdout.strip()), (0, "30"), out.stderr)
        self.assertEqual(self.box.inputs(), ["gas"] + ["volup"] * 5)
        self.box.clear()
        out = self.cectv("vol", "15", CEC_STUB_AUDIO="14")
        self.assertEqual(out.stdout.strip(), "14")   # it stops once past the level
        self.assertEqual(self.box.inputs(), ["gas"] + ["voldown"] * 3)

    def test_vol_level_needs_an_audio_system(self):
        out = self.cectv("vol", "30")
        self.assertEqual(out.returncode, 1)
        self.assertIn("vol up and vol down", out.stderr)
        self.assertEqual(self.box.inputs(), ["gas"])

    def test_mute_and_unmute_toggle_only_when_needed(self):
        for cmd, audio, sent in (("mute", "14", ["gas", "mute"]), ("mute", "94", ["gas"]),
                                 ("unmute", "94", ["gas", "mute"]), ("unmute", "14", ["gas"])):
            self.box.clear()
            out = self.cectv(cmd, CEC_STUB_AUDIO=audio)
            self.assertEqual(out.returncode, 0, out.stderr)
            self.assertEqual(self.box.inputs(), sent, (cmd, audio))

    def test_mute_without_an_audio_system_uses_the_tvs_mute_and_restore_keys(self):
        self.cectv("mute")
        self.assertEqual(self.box.inputs(), ["gas", "tx 40:44:65", "tx 40:45"])
        self.box.clear()
        self.cectv("unmute")
        self.assertEqual(self.box.inputs(), ["gas", "tx 40:44:66", "tx 40:45"])

    # what HDMI-CEC can't do

    def test_apps_casting_and_typing_are_refused_without_opening_the_adapter(self):
        for cmd in ("app", "apps", "open", "youtube", "ytsearch", "type", "cast", "notify", "screen", "shot",
                    "peek", "gridtype"):
            out = self.cectv(cmd, "x")
            self.assertEqual(out.returncode, 1, cmd)
            self.assertIn("isn't available over HDMI-CEC", out.stderr)
        self.assertEqual(self.box.entries(), [])

    def test_unknown_command(self):
        out = self.cectv("dance")
        self.assertEqual(out.returncode, 1)
        self.assertIn("unknown command", out.stderr)

    # adapters

    def test_find_lists_adapters(self):
        out = self.cectv("find", CEC_STUB_ADAPTERS="/dev/cec0,/dev/ttyACM0")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertEqual(out.stdout.splitlines(), ["/dev/cec0        Linux", "/dev/ttyACM0     Pulse-Eight USB-CEC Adapter"])
        out = self.cectv("find", "--json", CEC_STUB_ADAPTERS="/dev/ttyACM0")
        self.assertEqual(json.loads(out.stdout), [{"com_port": "/dev/ttyACM0", "vendor_id": "2548", "product_id": "1002",
                                                   "firmware_version": "12", "type": "Pulse-Eight USB-CEC Adapter"}])
        self.assertEqual(self.box.argvs()[-1], ["-l"])

    def test_find_with_no_adapter(self):
        out = self.cectv("find", "--json", CEC_STUB_ADAPTERS="")
        self.assertEqual(json.loads(out.stdout), [])
        out = self.cectv("find", CEC_STUB_ADAPTERS="")
        self.assertIn("no HDMI-CEC adapter found", out.stdout)

    def test_no_adapter_or_one_that_cant_be_opened(self):
        out = self.cectv("status", CEC_STUB_ADAPTERS="")
        self.assertEqual(out.returncode, 1)
        self.assertIn("no HDMI-CEC adapter found", out.stderr)
        out = self.cectv("on", CEC_STUB_ADAPTERS="")   # -s says "autodetect FAILED"
        self.assertIn("no HDMI-CEC adapter found", out.stderr)
        out = self.cectv("key", "up", CEC_STUB_OPEN="fail")
        self.assertEqual(out.returncode, 1)
        self.assertIn("in the group", out.stderr)

    def test_no_cec_client(self):
        box = Sandbox(cec_client=False)
        self.addCleanup(box.cleanup)
        out = subprocess.run([sys.executable, "-B", str(BIN / "cectv"), "status"], capture_output=True, text=True,
                             timeout=60, env=box.full_env(), check=False)
        self.assertEqual(out.returncode, 1)
        self.assertIn("cec-client isn't installed", out.stderr)
        self.assertIn("libcec", out.stderr)

    def test_host_is_the_adapter(self):
        self.assertEqual(self.cectv("host").stdout.strip(), "auto")
        self.assertEqual(self.cectv("host", CECTV_ADAPTER="/dev/cec1").stdout.strip(), "/dev/cec1")
        out = self.cectv("on", CECTV_ADAPTER="/dev/cec1")
        self.assertEqual(self.box.argvs()[-1][-1], "/dev/cec1", out.stderr)

    def test_an_adapter_that_looks_like_an_option_is_refused(self):
        out = self.cectv("on", CECTV_ADAPTER="--bootloader")
        self.assertEqual(out.returncode, 1)
        self.assertIn("isn't an adapter", out.stderr)
        self.assertEqual(self.box.entries(), [])

    # the pipe, for the remote windows and beam web

    def test_pipe_reports_power_and_sends_keys(self):
        out = self.cectv("pipe", stdin="key up\ntext hello\ndel 2\nmove 3 4\nenter\nkey nope\nwake\n")
        self.assertEqual(out.returncode, 0, out.stderr)
        msgs = [json.loads(line) for line in out.stdout.splitlines()]
        self.assertEqual(msgs, [{"power": "Active"}, {"ready": True, "keyboard": False}])
        # text, del and move have nothing to do over HDMI-CEC; a bad key is said, not fatal
        self.assertEqual(self.box.inputs(), ["pow 0", "tx 40:44:01", "tx 40:45", "tx 40:44:00", "tx 40:45",
                                             "on 0"])
        self.assertIn("no HDMI-CEC key 'nope'", out.stderr)

    def test_pipe_of_a_tv_in_standby(self):
        out = self.cectv("pipe", stdin="", CEC_STUB_POWER="standby")
        self.assertEqual(json.loads(out.stdout.splitlines()[0]), {"power": "Standby"})

    def test_pipe_without_an_adapter_ends_and_says_why(self):
        out = self.cectv("pipe", stdin="key up\n", CEC_STUB_ADAPTERS="")
        self.assertEqual(out.returncode, 1)
        self.assertEqual(out.stdout, "")
        self.assertIn("no HDMI-CEC adapter found", out.stderr.splitlines()[-1])


@LINUX_ONLY
class CectvAddressTests(unittest.TestCase):
    """A TV at another logical address, through a named adapter."""

    def setUp(self):
        self.box = Sandbox('BEAM_TV_desk="cec /dev/cec0 addr=5"\n')
        self.addCleanup(self.box.cleanup)

    cectv = CectvTests.cectv

    def test_the_configured_address_and_adapter_are_used(self):
        out = self.cectv("on")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertEqual(self.box.inputs(), ["on 5"])
        self.assertEqual(self.box.argvs(), [["-s", "-d", "1", "-t", "p", "-o", "Beam", "/dev/cec0"]])
        self.box.clear()
        self.cectv("key", "up")
        self.assertEqual(self.box.inputs(), ["tx 45:44:01", "tx 45:45"])

    def test_a_bad_address(self):
        (self.box.root / "config" / "beam" / "config").write_text('BEAM_TV_desk="cec auto addr=20"\n')
        out = self.cectv("on")
        self.assertEqual(out.returncode, 1)
        self.assertIn("isn't a CEC logical address", out.stderr)


class CectvUnitTests(unittest.TestCase):
    """What cectv reads from cec-client's output, its key codes, and its timeouts."""

    def test_key_codes(self):
        # CEC_USER_CONTROL_CODE_* in libcec's include/cectypes.h
        want = {"ENTER": 0x00, "ok": 0x00, "Up": 0x01, "DOWN": 0x02, "LEFT": 0x03, "RIGHT": 0x04, "HOME": 0x09,
                "MENU": 0x0A, "BACK": 0x0D, "EXIT": 0x0D, "0": 0x20, "9": 0x29, "CHANNELUP": 0x30,
                "channel_down": 0x31, "INPUT": 0x34, "INFO": 0x35, "POWER": 0x40, "VOLUMEUP": 0x41,
                "VOLUMEDOWN": 0x42, "MUTE": 0x43, "PLAY": 0x44, "STOP": 0x45, "PAUSE": 0x46, "REW": 0x48,
                "FF": 0x49, "NEXT": 0x4B, "PREV": 0x4C, "GUIDE": 0x53, "PLAYPAUSE": 0x61, "BLUE": 0x71,
                "RED": 0x72, "GREEN": 0x73, "YELLOW": 0x74, "0x2b": 0x2B}
        for name, code in want.items():
            self.assertEqual(cectv.key_code(name), code, name)
        for bad in ("NETFLIX", "0x100", "", "KEY_UP"):
            with self.assertRaises(ValueError):
                cectv.key_code(bad)

    def test_every_key_the_remotes_and_completions_send_is_known(self):
        remotes = {"UP", "DOWN", "LEFT", "RIGHT", "ENTER", "BACK", "HOME", "MENU", "INFO", "VOLUMEUP", "VOLUMEDOWN",
                   "MUTE", "PLAY", "PAUSE", "PLAYPAUSE"}
        bash = (ROOT / ".local" / "share" / "bash-completion" / "completions" / "beam").read_text()
        offered = bash.split('_beam_cectv_keys="', 1)[1].split('"', 1)[0].split()
        for name in remotes | set(offered) | set(cectv.REMOTE_KEYS.values()) | set(cectv.MEDIA_VERBS.values()):
            cectv.key_code(name)

    def test_wait_cap(self):
        for value, want in (("", None), ("x", None), ("0", None), ("-1", None), ("inf", None), ("nan", None),
                            ("2", 2), ("0.5", 0.5)):
            with mock.patch.dict(os.environ, {"BEAM_TEST_CEC_WAIT": value}):
                self.assertEqual(cectv.wait_cap(), want, value)

    def test_parse_power(self):
        # ProcessCommandPOW: "power status: %s"
        self.assertEqual(cectv.parse_power(["power status: on"]), "on")
        self.assertEqual(cectv.parse_power(["ERROR:   [   123]\tsomething", "power status: standby"]), "standby")
        self.assertEqual(cectv.parse_power(["power status: in transition from standby to on"]), "turning on")
        self.assertEqual(cectv.parse_power(["power status: in transition from on to standby"]), "turning off")
        self.assertEqual(cectv.parse_power(["power status: unknown"]), "unknown")
        self.assertEqual(cectv.parse_power([]), "unknown")

    def test_parse_audio(self):
        # "Audio Status: %02x", "volume up: %2X" (space-padded), "mute: %2X"
        self.assertEqual(cectv.parse_audio(["Audio Status: 14"]), (20, False))
        self.assertEqual(cectv.parse_audio(["Audio Status: 94"]), (20, True))
        self.assertEqual(cectv.parse_audio(["volume up:  5"]), (5, False))
        self.assertEqual(cectv.parse_audio(["volume down: 8A"]), (10, True))
        self.assertEqual(cectv.parse_audio(["mute: 9E"]), (30, True))
        self.assertIsNone(cectv.parse_audio(["Audio Status: 7f"]))   # no audio system
        self.assertIsNone(cectv.parse_audio(["volume up: 7F"]))
        self.assertIsNone(cectv.parse_audio(["mute: FF"]))
        self.assertIsNone(cectv.parse_audio(["something else"]))

    def test_parse_name_and_adapters(self):
        self.assertEqual(cectv.parse_name(["OSD name of device 0 is 'LG TV'"]), "LG TV")
        self.assertEqual(cectv.parse_name(["nope"]), "")
        text = ("libCEC version: 4.0.4, compiled on Linux, features: P8_USB, DRM, P8_detect\n"
                "Found devices: 2\n\ndevice:              1\ncom port:            Linux\nvendor id:           0000\n"
                "product id:          0000\nfirmware version:    0\ntype:                Linux\n\n"
                "device:              2\ncom port:            /dev/ttyACM0\nvendor id:           2548\n"
                "product id:          1002\nfirmware version:    12\n"
                "firmware build date: Tue Feb 14 11:14:05 2017 +0000\ntype:                Pulse-Eight USB-CEC Adapter\n\n")
        self.assertEqual([a["com_port"] for a in cectv.parse_adapters(text)], ["Linux", "/dev/ttyACM0"])
        self.assertEqual(cectv.parse_adapters("libCEC version: 6.0.2\nFound devices: NONE\n"), [])
        # a port cec-client would read as an option is never offered
        self.assertEqual(cectv.parse_adapters("device: 1\ncom port: -x\n"), [])


class CectvTimeoutTests(unittest.TestCase):
    """A stuck bus or adapter: cectv gives up, says so, and leaves no cec-client behind."""

    def setUp(self):
        self.box = Sandbox()
        self.addCleanup(self.box.cleanup)
        patch = mock.patch.dict(os.environ, self.box.full_env())
        patch.start()
        self.addCleanup(patch.stop)
        for name, value in (("OPEN_WAIT", 1), ("COMMAND_WAIT", 1), ("LOCK_WAIT", 0.3)):
            p = mock.patch.object(cectv, name, value)
            p.start()
            self.addCleanup(p.stop)

    def test_an_adapter_that_never_opens(self):
        os.environ["CEC_STUB_HANG"] = "open"
        started = []
        real = cectv.subprocess.Popen

        def popen(*a, **kw):
            started.append(real(*a, **kw))
            return started[-1]

        start = time.monotonic()
        with mock.patch.object(cectv.subprocess, "Popen", popen), self.assertRaises(cectv.CecError) as e:
            cectv.Session()
        self.assertIn("didn't answer (opening the adapter)", str(e.exception))
        self.assertLess(time.monotonic() - start, 10)
        self.assertIsNotNone(started[0].poll())   # stopped, not left running
        # the adapter is free again: the next one gets the lock straight away
        with cectv.adapter_lock(wait=0):
            pass

    def test_a_command_that_never_answers(self):
        os.environ["CEC_STUB_HANG"] = "pow"
        s = cectv.Session()
        with self.assertRaises(cectv.CecError) as e:
            s.run("pow 0")
        self.assertIn("didn't answer (pow)", str(e.exception))
        s.close()
        self.assertIsNotNone(s.proc.poll())   # stopped, not left running
        with cectv.adapter_lock(wait=0):
            pass

    def test_a_single_command_that_never_finishes(self):
        os.environ["CEC_STUB_HANG"] = "on"
        with self.assertRaises(cectv.CecError) as e:
            cectv.run_once("on 0")
        self.assertIn("didn't finish 'on' within 2s", str(e.exception))

    def test_one_cec_client_at_a_time(self):
        with cectv.adapter_lock():
            with self.assertRaises(cectv.Busy):
                cectv.Session()
            with self.assertRaises(cectv.Busy):
                cectv.run_once("on 0")
        self.assertEqual(self.box.entries(), [])   # nothing ran while the adapter was held

    def test_the_pipe_outlives_a_key_the_bus_never_answers(self):
        os.environ["CEC_STUB_HANG"] = "tx"
        out, err = io.StringIO(), io.StringIO()
        with mock.patch.object(sys, "stdin", io.StringIO("key up\nwake\n")), \
                contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            cectv.cmd_pipe([])
        self.assertIn("didn't answer (tx)", err.getvalue())
        # the stuck cec-client was stopped, and a new one took the next line
        self.assertEqual(self.box.inputs()[-1], "on 0")
        with cectv.adapter_lock(wait=0):
            pass

    def test_link_lets_the_adapter_go_when_idle(self):
        link = cectv.Link()
        self.addCleanup(link.close)
        s = link.get()
        self.assertIs(link.get(), s)
        with mock.patch.object(cectv, "IDLE", 0):
            time.sleep(0.01)
            link.tick()
        self.assertIsNone(link.session)
        with cectv.adapter_lock(wait=0):
            pass

    def test_macos_isnt_supported(self):
        with mock.patch.object(cectv.sys, "platform", "darwin"), mock.patch.object(cectv.sys, "argv", ["cectv", "on"]):
            with self.assertRaises(SystemExit) as e:
                cectv.main()
        self.assertIn("isn't supported on macOS", str(e.exception.code))
        self.assertEqual(self.box.entries(), [])


@LINUX_ONLY
class BeamCecTests(unittest.TestCase):
    """beam with a TV over HDMI-CEC. beam and cectv are copied into a scratch tree whose
    network discovery finds nothing, so `beam setup` never scans the real network."""

    def setUp(self):
        self.box = Sandbox(config="")
        self.addCleanup(self.box.cleanup)
        tree = self.box.root / "tree"
        (tree / "bin").mkdir(parents=True)
        shutil.copytree(SHARE, tree / "share" / "beam", ignore=shutil.ignore_patterns("__pycache__"))
        (tree / "share" / "beam" / "discover.py").write_text('print("[]")\n')
        for tool in ("beam", "cectv"):
            shutil.copy2(BIN / tool, tree / "bin" / tool)
        self.calls = self.box.root / "calls"
        cast = tree / "bin" / "cast"
        cast.write_text(f'#!/bin/sh\necho "cast $*" >>"{self.calls}"\n')
        cast.chmod(0o755)
        self.box.env["PATH"] = f"{tree / 'bin'}{os.pathsep}{self.box.env['PATH']}"
        self.beam_path = tree / "bin" / "beam"

    def beam(self, *args, **env):
        return subprocess.run([str(self.beam_path), *args], capture_output=True, text=True, timeout=120,
                              stdin=subprocess.DEVNULL, env=self.box.full_env(**env), check=False)

    def config(self):
        return tvcommon.parse_settings((self.box.root / "config" / "beam" / "config").read_text())

    def test_setup_offers_the_tv_on_the_adapter(self):
        out = self.beam("setup")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertIn("HDMI-CEC", out.stdout)
        self.assertEqual(self.config().get("BEAM_TV_cec"), "cec auto")
        self.assertIn("the TV answers over HDMI-CEC", out.stderr)
        # run again, it knows the TV it set up
        out = self.beam("setup")
        self.assertIn("[set up as cec]", out.stdout)
        self.assertNotIn("BEAM_TV_cec2", self.config())

    def test_setup_with_two_adapters_saves_the_one_picked(self):
        out = self.beam("setup", CEC_STUB_ADAPTERS="/dev/cec0,/dev/ttyACM0")
        self.assertEqual(out.returncode, 1)
        self.assertIn("found 2 TVs", out.stderr)
        out = self.beam("setup", "/dev/ttyACM0", CEC_STUB_ADAPTERS="/dev/cec0,/dev/ttyACM0")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertEqual(self.config().get("BEAM_TV_cec"), "cec /dev/ttyACM0")
        # the other adapter unplugged: setup still knows the TV saved under this one's port
        out = self.beam("setup", CEC_STUB_ADAPTERS="/dev/ttyACM0")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertIn("[set up as cec]", out.stdout)
        self.assertNotIn("BEAM_TV_cec2", self.config())

    def test_setup_says_when_the_tv_doesnt_answer_yet(self):
        out = self.beam("setup", CEC_STUB_POWER="unknown")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertIn("turn on CEC in its settings", out.stderr)
        self.assertEqual(self.config().get("BEAM_TV_cec"), "cec auto")

    def test_setup_without_an_adapter_or_cec_client(self):
        out = self.beam("setup", CEC_STUB_ADAPTERS="")
        self.assertEqual(out.returncode, 1)
        self.assertIn("no TV found", out.stderr)
        path = os.pathsep.join(p for p in self.box.env["PATH"].split(os.pathsep) if p != str(self.box.cec))
        self.box.clear()
        out = self.beam("setup", PATH=path)
        self.assertIn("no TV found", out.stderr)
        self.assertEqual(self.box.entries(), [])

    def test_beam_sends_the_cec_tvs_commands_to_cectv(self):
        (self.box.root / "config" / "beam" / "config").write_text('BEAM_TV_desk="cec auto"\n')
        out = self.beam("tv", "key", "up")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertEqual(self.box.inputs(), ["tx 40:44:01", "tx 40:45"])
        self.box.clear()
        out = self.beam("vol", "up")
        self.assertEqual(self.box.inputs(), ["volup", "tx 40:44:41", "tx 40:45"], out.stderr)
        out = self.beam("status", "--json", CEC_STUB_AUDIO="1e")
        self.assertTrue(out.stdout.strip(), f"no status JSON; rc={out.returncode} stderr={out.stderr!r}")
        tv = json.loads(out.stdout)["tv"]
        self.assertEqual((tv["backend"], tv["reachable"], tv["on"], tv["volume"], tv["name"]),
                         ("cec", True, True, 30, "TV (HDMI-CEC, auto)"))
        out = self.beam("status", "--json", CEC_STUB_POWER="standby")
        tv = json.loads(out.stdout)["tv"]
        self.assertEqual((tv["reachable"], tv["on"], tv["power"]), (False, False, "standby"))

    def test_beam_wont_cast_to_a_cec_tv_but_controls_what_plays(self):
        (self.box.root / "config" / "beam" / "config").write_text('BEAM_TV_desk="cec auto"\n')
        out = self.beam("cast", "movie.mkv")
        self.assertEqual(out.returncode, 1)
        self.assertIn("can't cast", out.stderr)
        out = self.beam("cast", "add", "movie.mkv")
        self.assertEqual(out.returncode, 1)
        self.assertFalse(self.calls.exists())
        out = self.beam("cast", "status")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertEqual(self.calls.read_text(), "cast status\n")
        # CAST_HOST names a TV that does play: that one gets it
        self.beam("cast", "movie.mkv", CAST_HOST="192.0.2.5")
        self.assertIn("cast play movie.mkv", self.calls.read_text())

    def test_firewall_has_nothing_to_do(self):
        (self.box.root / "config" / "beam" / "config").write_text('BEAM_TV_desk="cec auto"\n')
        out = self.beam("firewall")
        self.assertEqual(out.returncode, 0, out.stderr)
        self.assertIn("nothing to let through", out.stdout)


class TvCommonCecTests(unittest.TestCase):
    def test_kind_and_its_aliases(self):
        for alias in ("cec", "hdmi", "HDMICEC"):
            self.assertEqual(tvcommon.parse_tv(f"{alias} auto")["kind"], "cec")
        tv = tvcommon.parse_tv("cec /dev/cec0 addr=4 sonos=arc")
        self.assertEqual(tv, {"kind": "cec", "host": "/dev/cec0", "addr": "4", "sonos": "arc"})
        self.assertEqual(tvcommon.format_tv(tv), "cec /dev/cec0 addr=4 sonos=arc")



if __name__ == "__main__":
    unittest.main()
