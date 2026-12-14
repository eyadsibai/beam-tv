"""beam's contract on a TV over HDMI-CEC: every command it has, byte for byte as the Python
cectv had it before the Go cec driver (Go core phase 7, #102) replaced it, but for what
docs/go-redesign.md says changed.

Each test runs the real `beam` (.local/bin/beam, copied into a scratch install with its
share/beam and beam-core beside it) in a scratch home whose TV is `cec auto`, with a minimal
PATH whose only cec-client is the stand-in (tests/stubs/cec_client.py). It checks stdout and
stderr byte for byte, the exit code, and what cec-client was run with and sent: the exact
`tx <me><tv>:44:<code>` and `tx ...:45` lines, `self` after each command, `-s` for the
one-command ones, SIGINT to stop a held one and never `q`, and none left running. See
cec_harness.py for the two ways they run: the Go beam (BEAM_IMPL=go), and the bash beam with
beam-core doing the TV's half.

No test opens a real adapter: no real cec-client is on the PATH.
"""
import json
import os
import pathlib
import re
import select
import shutil
import signal
import subprocess
import sys
import time
import unittest

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import cec_harness as cec  # noqa: E402
import harness  # noqa: E402
from cec_harness import GO, BeamTestCase  # noqa: E402

ARGV = ["-d", "1", "-t", "p", "-o", "Beam"]         # a held cec-client: a playback device called Beam
SINGLE = ["-s", "-d", "1", "-t", "p", "-o", "Beam"]  # one command, then it exits
STATUS = ["pow 0", "self", "name 0", "self", "gas", "self"]
ON = b"tv:      TV (HDMI-CEC, auto)\npower:   on\n"
NO_ANSWER = (b"cectv: the TV didn't answer over HDMI-CEC. Is it plugged into this computer, with CEC "
             b"(Anynet+, SimpLink, Bravia Sync, ...) on in its settings?\n")
NO_LEVEL = (b"cectv: this TV doesn't report its volume over HDMI-CEC (only an audio system does); "
            b"use vol up and vol down\n")
CANT_OPEN = (b". Is it plugged in, and can you use it? (your user needs to be in the group that owns /dev/cec* or "
             b"the USB adapter, often video, uucp or dialout); is another program (Kodi, say) using it? "
             b"See: beam adapters\n")
NO_ADAPTER = b"cectv: no HDMI-CEC adapter found" + CANT_OPEN
BUSY = b"cectv: the adapter is busy (another Beam command is using it); try again\n"
KEYS = (b"BACK, BLUE, CHANNELDOWN, CHANNELUP, CONTENTS, DOWN, ENTER, EXIT, FASTFORWARD, FF, GREEN, GUIDE, HOME, "
        b"INFO, INPUT, LEFT, MENU, MUTE, MUTEOFF, MUTEON, NEXT, OK, PAGEDOWN, PAGEUP, PAUSE, PLAY, PLAYPAUSE, POWER, "
        b"PREV, PREVIOUS, PREVIOUSCHANNEL, RECORD, RED, RETURN, REW, REWIND, RIGHT, ROOTMENU, SELECT, SETTINGS, "
        b"SOURCE, STOP, UP, VOLUMEDOWN, VOLUMEUP, YELLOW, 0-9")
AUDIO_20 = {"CEC_STUB_AUDIO": "14"}         # an audio system at 20
AUDIO_20_MUTED = {"CEC_STUB_AUDIO": "94"}   # ...muted (bit 7)
OLD_LIBCEC = {"CEC_STUB_VERSION": "6.0.2"}  # before 7.1.1: no `gas`
WAIT = int(cec.WAIT)                        # BEAM_TEST_CEC_WAIT


def press(code, me="4", tv="0"):
    """What a key press sends: pressed, then released, each followed by `self`."""
    return [f"tx {me}{tv}:44:{code}", "self", f"tx {me}{tv}:45", "self"]


def no_key(name):
    return b"cectv: no HDMI-CEC key '" + name.encode() + b"' (keys: " + KEYS + b")\n"


def jq(obj):
    """obj as jq prints it (json.dumps with an indent of 2, for these values)."""
    return (json.dumps(obj, indent=2, ensure_ascii=False) + "\n").encode()


def no_speaker():
    return {"id": "", "kind": "", "host": "", "reachable": False, "volume": None, "muted": False, "playback": ""}


class Status(BeamTestCase):
    def test_on(self):
        for args in (("status",), ("tv", "status")):
            with self.subTest(args=args):
                self.home.reset()
                self.ok(*args, out=ON)
                self.session("pow 0", "name 0", "gas")
                self.assertEqual(self.home.argvs(), [ARGV])

    def test_standby_and_turning(self):
        # cectv status exits 1 when the TV isn't on (wait-tv relies on it); beam status still exits 0
        for power, said in (("standby", b"standby"), ("to-on", b"turning on"), ("to-standby", b"turning off")):
            with self.subTest(power=power):
                out = b"tv:      TV (HDMI-CEC, auto)\npower:   " + said + b"\n"
                env = {"CEC_STUB_POWER": power}
                self.home.reset()
                self.ok("status", out=out, env=env)
                self.assertEqual(self.home.sent(raw=True), STATUS)
                self.fails("tv", "status", out=out, err=b"", env=env)

    def test_a_tv_that_doesnt_answer(self):
        env = {"CEC_STUB_POWER": "unknown"}
        self.ok("status", err=NO_ANSWER, env=env)
        self.session("pow 0")   # nothing more is asked
        self.fails("tv", "status", err=NO_ANSWER, env=env)

    def test_an_audio_system(self):
        self.ok("status", out=ON + b"volume:  20\n", env=AUDIO_20)
        self.ok("status", out=ON + b"volume:  20 (muted)\n", env=AUDIO_20_MUTED)
        self.ok("status", out=ON + b"volume:  30\n", env={"CEC_STUB_AUDIO": "1e"})

    def test_an_older_libcec_without_gas(self):
        # gas prints nothing before libcec 7.1.1: no level to report, even with an audio system
        self.ok("status", out=ON, env={**OLD_LIBCEC, **AUDIO_20})
        self.assertEqual(self.home.sent(raw=True), STATUS)

    def test_a_busy_bus(self):
        # libcec's log lines between the answers change nothing
        self.ok("status", out=ON + b"volume:  30\n", env={"CEC_STUB_BUSY_LINES": "4", "CEC_STUB_AUDIO": "1e"})

    def json(self, **tv):
        want = {"tv": {"id": "desk", "backend": "cec", "reachable": True, "power": "on", "app": "",
                       "name": "TV (HDMI-CEC, auto)", "app_name": "", "app_builtin": "", "on": True,
                       "screen_off": False, "volume": None, "muted": False, "sleep_at": None, "sleep_in": None,
                       "playing": None},
                "speaker": no_speaker(), "screen": {}, "setup": {"configured": True},
                "tvs": [{"id": "desk", "kind": "cec", "host": "auto", "speaker": "", "sonos": "", "current": True,
                         "sleep_at": None, "sleep_in": None}],
                "speakers": [], "scenes": [], "sonos": no_speaker()}
        want["tv"].update(tv)
        return want

    def test_json(self):
        self.ok("status", "--json", out=jq(self.json()))
        self.assertEqual(self.home.sent(raw=True), STATUS)

    def test_json_with_an_audio_system(self):
        self.ok("status", "--json", out=jq(self.json(volume=20, muted=True)), env=AUDIO_20_MUTED)

    def test_json_in_standby(self):
        # The name and power, but not reachable (cectv status exits 1), so not on
        self.ok("status", "--json", out=jq(self.json(reachable=False, power="standby", on=False)),
                env={"CEC_STUB_POWER": "standby"})

    def test_json_when_the_tv_doesnt_answer(self):
        self.ok("status", "--json", out=jq(self.json(reachable=False, power="", name="", on=False)),
                env={"CEC_STUB_POWER": "unknown"})


class Power(BeamTestCase):
    def test_on_and_off_are_single_commands(self):
        for args, out, sent in ((("on",), b"asked the TV to turn on\n", "on 0"),
                                (("tv", "on"), b"asked the TV to turn on\n", "on 0"),
                                (("off",), b"asked the TV to go to standby\n", "standby 0"),
                                (("tv", "off"), b"asked the TV to go to standby\n", "standby 0")):
            with self.subTest(args=args):
                self.home.reset()
                self.ok(*args, out=out)
                self.single(sent)

    def test_on_and_off_on_a_busy_bus(self):
        self.ok("on", out=b"asked the TV to turn on\n", env={"CEC_STUB_BUSY_LINES": "3"})
        self.single("on 0")


class Input(BeamTestCase):
    def test_input_makes_this_computer_the_active_source(self):
        for args in (("input",), ("tv", "input"), ("tv", "hdmi")):
            with self.subTest(args=args):
                self.home.reset()
                self.ok(*args, out=b"the TV is showing this computer\n")
                self.single("as")

    def test_input_takes_no_argument(self):
        self.fails("input", "2", err=b"cectv: over HDMI-CEC, input switches the TV to this computer: beam input\n")
        self.untouched()


class Volume(BeamTestCase):
    def test_the_level(self):
        self.ok("vol", out=b"20\n", env=AUDIO_20)
        self.session("gas")

    def test_no_level_without_an_audio_system(self):
        for env in ({}, {**OLD_LIBCEC, **AUDIO_20}):
            for args in (("vol",), ("vol", "30")):
                with self.subTest(env=env, args=args):
                    self.home.reset()
                    self.fails(*args, err=NO_LEVEL, env=env)
                    self.session("gas")

    def test_n_steps_up_and_down(self):
        self.ok("vol", "30", out=b"30\n", env=AUDIO_20)   # the stand-in steps by 2
        self.session("gas", *["volup"] * 5)
        self.home.reset()
        self.ok("vol", "15", out=b"14\n", env=AUDIO_20)   # it stops once past the level
        self.session("gas", *["voldown"] * 3)
        self.home.reset()
        self.ok("vol", "20", out=b"20\n", env=AUDIO_20)   # already there
        self.session("gas")
        self.home.reset()
        self.ok("volume", "250", out=b"100\n", env={"CEC_STUB_AUDIO": "62", "CEC_STUB_VOL_STEP": "1"})
        self.session("gas", "volup", "volup")   # 250 is 100

    def test_stuck(self):
        # Three presses without a change, and it gives up where it is
        self.ok("vol", "30", out=b"20\n", env={**AUDIO_20, "CEC_STUB_VOL_STEP": "0"})
        self.session("gas", *["volup"] * 3)

    def test_at_most_60_steps(self):
        self.ok("vol", "100", out=b"60\n", env={"CEC_STUB_AUDIO": "00", "CEC_STUB_VOL_STEP": "1"})
        self.session("gas", *["volup"] * 60)

    def test_up_and_down_go_to_the_audio_system(self):
        for args, sent in ((("vol", "up"), "volup"), (("vol", "+"), "volup"), (("vol", "down"), "voldown"),
                           (("vol", "-"), "voldown")):
            with self.subTest(args=args):
                self.home.reset()
                self.ok(*args, env=AUDIO_20)
                self.session(sent)

    def test_up_and_down_go_to_the_tv_without_one(self):
        # libcec answers 7F (no audio system), so the TV gets the key
        for args, sent, code in ((("vol", "up"), "volup", "41"), (("vol", "+"), "volup", "41"),
                                 (("vol", "down"), "voldown", "42"), (("vol", "-"), "voldown", "42")):
            with self.subTest(args=args):
                self.home.reset()
                self.ok(*args)
                self.assertEqual(self.home.sent(raw=True), [sent, "self", *press(code)])
                self.assertEqual(self.home.signals(), [2])

    def test_a_bad_level(self):
        self.fails("vol", "loud", err=b"cectv: usage: beam tv vol [N|up|down]\n")
        self.untouched()


class Mute(BeamTestCase):
    def test_with_an_audio_system_it_toggles_only_when_needed(self):
        for cmd, env, sent in (("mute", AUDIO_20, ["gas", "mute"]), ("mute", AUDIO_20_MUTED, ["gas"]),
                               ("unmute", AUDIO_20_MUTED, ["gas", "mute"]), ("unmute", AUDIO_20, ["gas"])):
            with self.subTest(cmd=cmd, env=env):
                self.home.reset()
                self.ok(cmd, env=env)
                self.session(*sent)

    def test_without_one_the_tvs_mute_and_restore_keys(self):
        for cmd, code in (("mute", "65"), ("unmute", "66")):
            with self.subTest(cmd=cmd):
                self.home.reset()
                self.ok(cmd)
                self.assertEqual(self.home.sent(raw=True), ["gas", "self", *press(code)])
                self.assertEqual(self.home.signals(), [2])


class Keys(BeamTestCase):
    def test_names_and_aliases(self):
        self.ok("key", "up", "OK", "back")
        self.assertEqual(self.home.sent(raw=True), ["self", *press("01"), *press("00"), *press("0D")])
        self.assertEqual(self.home.signals(), [2])
        self.home.reset()
        self.ok("tv", "key", "Channel_Up", "settings", "9")
        self.assertEqual(self.home.sent(raw=True), ["self", *press("30"), *press("0A"), *press("29")])

    def test_from_our_own_address(self):
        self.ok("key", "up", env={"CEC_STUB_SELF": "8"})
        self.assertEqual(self.home.sent(raw=True), ["self", *press("01", me="8")])

    def test_raw_codes(self):
        self.ok("key", "0x2b", "home")
        self.assertEqual(self.home.sent(raw=True), ["self", *press("2B"), *press("09")])

    def test_a_bad_name_sends_nothing(self):
        self.fails("key", "up", "netflix", err=no_key("netflix"))
        self.fails("key", "0x100", err=no_key("0x100"))
        self.untouched()

    def test_no_keys(self):
        self.fails("key", err=b"cectv: usage: beam tv key UP|DOWN|LEFT|RIGHT|ENTER|BACK|HOME|... (several allowed)\n")
        self.untouched()

    def test_volume_keys_go_to_the_audio_system(self):
        self.ok("key", "VOLUMEDOWN", "volume_up", "mute", env=AUDIO_20)
        self.session("voldown", "volup", "mute")

    def test_media_keys(self):
        for verb, code in (("play", "44"), ("pause", "46"), ("stop", "45"), ("ff", "49"), ("rew", "48"),
                           ("next", "4B"), ("prev", "4C")):
            for args in ((verb,), ("tv", verb)):
                if verb in ("next", "prev") and args == (verb,):
                    continue   # beam next and prev aren't commands of beam's own
                with self.subTest(args=args):
                    self.home.reset()
                    self.ok(*args)
                    self.assertEqual(self.home.sent(raw=True), ["self", *press(code)])
                    self.assertEqual(self.home.signals(), [2])


class Adapters(BeamTestCase):
    def test_auto(self):
        self.ok("on", out=b"asked the TV to turn on\n")
        self.assertEqual(self.home.argvs(), [SINGLE])
        self.ok("tv", "host", out=b"auto\n")

    def test_the_tvs_adapter_and_address(self):
        self.home.tv("cec /dev/cec0 addr=5")
        self.ok("on", out=b"asked the TV to turn on\n")
        self.single("on 5", argv=[*SINGLE, "/dev/cec0"])
        self.home.reset()
        self.home.tv("cec /dev/cec0 addr=5")
        self.ok("key", "up")
        self.assertEqual(self.home.sent(raw=True), ["self", *press("01", tv="5")])
        self.assertEqual(self.home.argvs(), [[*ARGV, "/dev/cec0"]])
        self.home.reset()
        self.home.tv("cec /dev/cec0 addr=5")
        self.ok("status", out=b"tv:      TV (HDMI-CEC, /dev/cec0)\npower:   on\n")
        self.session("pow 5", "name 5", "gas", argv=[*ARGV, "/dev/cec0"])
        self.ok("tv", "host", out=b"/dev/cec0\n")

    def test_addr_in_hex(self):
        self.home.tv("cec auto addr=0xe")
        self.ok("on", out=b"asked the TV to turn on\n")
        self.single("on e")

    def test_a_bad_addr(self):
        for addr in ("20", "x", "-1"):
            with self.subTest(addr=addr):
                self.home.tv(f"cec auto addr={addr}")
                self.fails("on", err=f"cectv: addr={addr} isn't a CEC logical address (0-14; the TV is 0)\n".encode())
                self.untouched()

    def test_cectv_adapter(self):
        env = {"CECTV_ADAPTER": "/dev/cec1"}
        self.ok("status", out=b"tv:      TV (HDMI-CEC, /dev/cec1)\npower:   on\n", env=env)
        self.session("pow 0", "name 0", "gas", argv=[*ARGV, "/dev/cec1"])
        self.ok("tv", "host", out=b"/dev/cec1\n", env=env)

    def test_a_name_that_isnt_an_adapter(self):
        for env, config, name in (({"CECTV_ADAPTER": "--bootloader"}, "cec auto", "--bootloader"),
                                  ({}, "cec -x", "-x"), ({}, "cec /dev/cec0;reboot", "/dev/cec0;reboot")):
            with self.subTest(name=name):
                self.home.tv(config)
                self.fails("on", env=env, err=f"cectv: {name!r} isn't an adapter cec-client knows; "
                                              "see: beam adapters\n".encode())
                self.untouched()

    def test_no_adapter(self):
        # With -s, cec-client says "autodetect FAILED"; held, "...trying autodetect: FAILED"
        env = {"CEC_STUB_ADAPTERS": ""}
        self.fails("on", err=NO_ADAPTER, env=env)
        self.assertEqual(self.home.argvs(), [SINGLE])
        self.home.reset()
        self.ok("status", err=NO_ADAPTER, env=env)   # beam status tolerates it
        self.fails("tv", "status", err=NO_ADAPTER, env=env)
        self.fails("key", "up", err=NO_ADAPTER, env=env)
        self.assertEqual(self.home.sent(), [])

    def test_a_cec_client_that_wont_start(self):
        # Installed but not a program the system runs: said in a line
        client = self.home.bin / "cec-client"
        self.addCleanup(client.write_text, client.read_text())
        client.write_text("not a program")
        why = f"[Errno 8] Exec format error: '{client}'\n".encode()
        self.fails("key", "up", err=b"cectv: can't run cec-client: " + why)
        for args in (("on",), ("tv", "find")):
            with self.subTest(args=args):
                self.fails(*args, err=b"cectv: " + why)
        self.untouched()

    def test_an_adapter_that_cant_be_opened(self):
        # Today: "auto" says no adapter was found even when one was; a named one says which
        env = {"CEC_STUB_OPEN": "fail"}
        self.fails("on", err=NO_ADAPTER, env=env)
        self.fails("key", "up", err=NO_ADAPTER, env=env)
        self.fails("on", err=b"cectv: couldn't open the adapter /dev/cec1" + CANT_OPEN,
                   env={**env, "CECTV_ADAPTER": "/dev/cec1"})
        self.assertEqual(self.home.sent(), [])

    def test_an_adapter_that_never_opens(self):
        t = time.monotonic()
        self.ok("status", err=f"cectv: cec-client didn't answer (opening the adapter) within {WAIT}s\n".encode(),
                env={"CEC_STUB_HANG": "open"})
        self.assertLess(time.monotonic() - t, WAIT + 8)
        self.assertEqual(self.home.argvs(), [ARGV])
        self.assertEqual(self.home.sent(), [])

    def test_a_command_that_never_answers(self):
        self.ok("status", err=f"cectv: cec-client didn't answer (pow) within {WAIT}s\n".encode(),
                env={"CEC_STUB_HANG": "pow"})
        self.assertEqual(self.home.sent(raw=True), ["pow 0"])
        self.assertEqual(self.home.signals(), [2])
        self.home.reset()
        self.fails("key", "up", err=f"cectv: cec-client didn't answer (tx) within {WAIT}s\n".encode(),
                   env={"CEC_STUB_HANG": "tx"})
        self.assertEqual(self.home.sent(raw=True), ["self", "tx 40:44:01"])
        self.assertEqual(self.home.signals(), [2])

    def test_a_single_command_that_never_finishes(self):
        # The open wait and the command's, together (both BEAM_TEST_CEC_WAIT here)
        for args, hang, sent in ((("on",), "on", "on 0"), (("input",), "as", "as")):
            with self.subTest(args=args):
                self.home.reset()
                self.fails(*args, err=f"cectv: cec-client didn't finish {hang!r} within {2 * WAIT}s\n".encode(),
                           env={"CEC_STUB_HANG": hang})
                self.single(sent)

    def test_busy(self):
        # Another Beam command has the adapter: nothing runs, and beam says so once it's waited
        with self.home.adapter_held():
            self.ok("status", err=BUSY)   # kept as it is: exit 0 while the adapter is busy (#180)
            for args in (("on",), ("off",), ("input",), ("vol",), ("mute",), ("key", "up"), ("play",)):
                with self.subTest(args=args):
                    self.fails(*args, err=BUSY)
            self.untouched()
        self.ok("on", out=b"asked the TV to turn on\n")   # let go, it works

    def test_find(self):
        self.ok("tv", "find", out=b"/dev/ttyACM0     Pulse-Eight USB-CEC Adapter\n")
        self.assertEqual(self.home.argvs(), [["-l"]])
        self.ok("tv", "find", out=b"/dev/cec0        Linux\n/dev/ttyACM0     Pulse-Eight USB-CEC Adapter\n",
                env={"CEC_STUB_ADAPTERS": "/dev/cec0,/dev/ttyACM0"})
        self.ok("tv", "find", "--json", out=b'[{"com_port": "/dev/ttyACM0", "vendor_id": "2548", "product_id": "1002", '
                                            b'"firmware_version": "12", "type": "Pulse-Eight USB-CEC Adapter"}]\n')
        self.ok("tv", "find", out=b"no HDMI-CEC adapter found (beam adapters lists /dev/cec* and USB-CEC adapters)\n",
                env={"CEC_STUB_ADAPTERS": ""})
        self.ok("tv", "find", "--json", out=b"[]\n", env={"CEC_STUB_ADAPTERS": ""})
        self.fails("tv", "find", "x", err=b"cectv: usage: beam tv find [--json]\n")


class Interrupted(BeamTestCase):
    """Ctrl-C while cec-client is held and stuck: it's stopped as Ctrl-C stops it (SIGINT,
    logged by the stand-in) and never left holding the adapter. cec-client runs in a session
    of its own, so the terminal's SIGINT reaches only beam's process group."""

    def interrupt(self, *args, hung, env, sig=signal.SIGINT, group=False, becomes=True):
        env = {**self.home.env, "BEAM_TEST_CEC_WAIT": "30", **env, **({} if GO else {"BEAM_NO_CORE": "1"})}
        proc = subprocess.Popen([str(self.home.beam_path), *args], stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                stderr=subprocess.PIPE, env=env, cwd=self.home.root, start_new_session=True)
        try:
            end = time.monotonic() + 20
            while not (any(x.startswith(hung) for x in self.home.sent()) if hung else self.home.argvs()):
                if time.monotonic() > end or proc.poll() is not None:
                    self.fail(f"beam {' '.join(args)} never reached {hung!r}: {self.home.entries()}")
                time.sleep(0.05)
            time.sleep(0.3)
            # beam has become beam-core, or what runs it: killing beam doesn't leave it behind
            if becomes:
                self.assertIn(b"beam-core", pathlib.Path(f"/proc/{proc.pid}/cmdline").read_bytes())
            if group:
                os.killpg(proc.pid, sig)   # the terminal's Ctrl-C: beam's process group
            else:   # beam alone (without a terminal, the bash beam's supervise passes it on to beam-core)
                os.kill(proc.pid, sig)
            out, _ = proc.communicate(timeout=15)
        finally:
            if proc.poll() is None:
                os.killpg(proc.pid, signal.SIGKILL)
                proc.communicate()
        if GO:   # it ended by the signal, as a shell reports it: 130 for SIGINT, 143 for SIGTERM
            self.assertEqual(proc.returncode, -sig)
            # ... once it had stopped cec-client itself: killed outright, it would write no line
            log = (self.home.root / "state" / "beam" / "beam.log").read_text()
            self.assertRegex(log, rf"exit {128 + sig} in \S+ .*stopped by a signal\n\Z")
        else:
            self.assertNotEqual(proc.returncode, 0)
        self.assertEqual(out, b"")
        end = time.monotonic() + 10   # the stand-in logs the SIGINT as it goes
        while self.home.signals() != [2] and time.monotonic() < end:
            time.sleep(0.05)
        self.assertEqual(self.home.signals(), [2])
        return proc.returncode

    def test_a_key_the_bus_never_answers(self):
        self.interrupt("key", "up", hung="tx 40:44:01", env={"CEC_STUB_HANG": "tx"})
        self.assertEqual(self.home.sent(raw=True), ["self", "tx 40:44:01"])

    def test_ctrl_c_to_the_process_group(self):
        # As a terminal's Ctrl-C. Go only: without a terminal the bash beam's supervise
        # passes beam-core a second SIGINT, which ends it at once, as a second Ctrl-C does
        if not GO:
            self.skipTest("beam-core tv may get two SIGINTs here, the second in its clean-up")
        self.interrupt("key", "up", hung="tx 40:44:01", env={"CEC_STUB_HANG": "tx"}, group=True)
        self.assertEqual(self.home.sent(raw=True), ["self", "tx 40:44:01"])

    def test_sigterm_and_sighup(self):
        # One to beam alone stops cec-client too (cectv left it running)
        for sig in (signal.SIGTERM, signal.SIGHUP):   # SIGHUP: its terminal was closed
            with self.subTest(sig=sig):
                self.home.cec_log.unlink(missing_ok=True)
                self.interrupt("key", "up", hung="tx 40:44:01", env={"CEC_STUB_HANG": "tx"}, sig=sig, group=False)

    def stuck(self):
        """Until cec-client has the key, which it never answers."""
        end = time.monotonic() + 20
        while "tx 40:44:01" not in self.home.sent():
            self.assertLess(time.monotonic(), end, self.home.entries())
            time.sleep(0.05)

    def test_a_script_stops_too(self):
        harness.ctrl_c_ends_a_loop(self, [self.home.beam_path, "key", "up"], lambda t: self.stuck(),
                                   {**self.home.env, "BEAM_TEST_CEC_WAIT": "30", "CEC_STUB_HANG": "tx"}, self.home.root)
        self.assertEqual(self.home.signals(), [2])   # cec-client was stopped, once

    def test_signals_ignored_since_the_start(self):
        p = harness.ignoring(self, "INT HUP", [self.home.beam_path, "key", "up"],
                             {**self.home.env, "BEAM_TEST_CEC_WAIT": "4", "CEC_STUB_HANG": "tx"}, self.home.root,
                             stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.stuck()
        harness.outlives(self, p, signal.SIGINT, signal.SIGHUP)
        p.communicate(timeout=60)
        self.assertEqual(p.returncode, 1)   # cec-client never answered

    def test_beam_adapters(self):
        for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            with self.subTest(sig=sig):
                self.home.reset()
                code = self.interrupt("adapters", hung=None, env={"CEC_STUB_HANG": "list"}, sig=sig)
                self.assertEqual(code, -sig)   # with BEAM_NO_CORE=1 too: beam becomes beam-core

    def test_vol_n_mid_steps(self):
        self.interrupt("vol", "40", hung="volup", env={**AUDIO_20, "CEC_STUB_HANG": "volup"},
                       becomes=GO)   # the bash beam's vol goes on after the TV's half
        self.assertEqual(self.home.sent(raw=True), ["gas", "self", "volup"])


class ClientGone(BeamTestCase):
    """A cec-client that ends (no adapter, say) while beam writes to it. The write raises a
    SIGPIPE as one to a stdout nobody reads does, but only that is whoever reads beam leaving."""

    def client(self, script):
        """cec-client is this shell script until the test ends."""
        path, was = self.home.bin / "cec-client", (self.home.bin / "cec-client").read_bytes()
        self.addCleanup(path.write_bytes, was)
        path.write_text("#!/bin/sh\n" + script)

    def test_it_ends_before_it_reads_its_command(self):
        # Single commands (cec-client -s). The stand-in may be gone before the command is written
        # or after, so a few times each
        self.client("exec <&-\necho 'ERROR:   unable to open the device on port auto'\nexit 1\n")
        for _ in range(8):
            for args in (("on",), ("off",), ("tv", "on")):
                with self.subTest(args=args):
                    self.fails(*args, err=NO_ADAPTER)

    def test_a_held_one_ends_once_its_open(self):
        # It's closed its stdin before beam writes the first command: every time
        self.client("exec <&-\necho 'waiting for input'\nsleep 0.3\necho 'ERROR:   the adapter went away'\nexit 1\n")
        for args in (("vol",), ("vol", "up"), ("mute",), ("key", "up")):
            with self.subTest(args=args):
                self.fails(*args, err=b"cectv: cec-client stopped (ERROR:   the adapter went away)\n")

    def test_nobody_reads_stdout(self):
        # As in beam status | head -1: 128 + SIGPIPE, nothing said, and cec-client stopped as
        # Ctrl-C stops it (not left for the kernel to)
        for args in (("status",), ("vol",), ("adapters",)):
            with self.subTest(args=args):
                self.home.reset()
                r, w = os.pipe()
                os.close(r)
                try:
                    p = subprocess.run([str(self.home.beam_path), *args], stdin=subprocess.DEVNULL, stdout=w,
                                       stderr=subprocess.PIPE, env={**self.home.env, **AUDIO_20}, cwd=self.home.root, timeout=90,
                                       check=False)
                finally:
                    os.close(w)
                self.assertEqual((p.returncode, p.stderr), (141, b""))
                if args != ("adapters",):   # (cec-client -l ends by itself)
                    self.assertEqual(self.home.signals(), [2])


class Unsupported(BeamTestCase):
    # What HDMI-CEC can't do is beam's "can't", exit 2, as for every kind of TV (design #102,
    # Q3); what beam doesn't know is "unknown command", exit 1
    CANT = ((("app", "netflix"), "open apps"), (("open", "https://example.com"), "open a link"),
            (("youtube", "dQw4w9WgXcQ"), "play a YouTube video"),
            (("tv", "ytsearch", "x"), "show a YouTube search on its screen"),
            (("tv", "yt", "x"), "play a YouTube video"), (("tv", "launch", "x"), "open apps"),
            (("tv", "apps"), "list its apps"), (("type", "hi"), "type"),
            (("tv", "cast", "x"), "cast"), (("notify", "hi"), "show a message"),
            (("tv", "screen", "off"), "turn its screen off or on"), (("shot",), "take a screenshot"),
            (("peek",), "take a screenshot"), (("gridtype",), "type on an app's letter grid"),
            (("tv", "app"), "open apps"))

    def test_what_hdmi_cec_cant(self):
        for args, what in self.CANT:
            with self.subTest(args=args):
                self.fails(*args, code=2, err=f"beam: the desk (cec) can't {what}\n".encode())
        self.untouched()

    def test_pair_and_close(self):
        for args, what in ((("pair",), "pair"), (("close", "x"), "close apps"), (("tv", "pair"), "pair")):
            with self.subTest(args=args):
                self.fails(*args, code=2, err=f"beam: the desk (cec) can't {what}\n".encode())
        self.untouched()

    def test_unknown(self):
        self.fails("tv", "dance", err=b"cectv: unknown command 'dance'; see: beam tv --help\n")
        self.untouched()

    def test_another_tv_by_name(self):
        # The TV's name is the one it was asked by
        self.home.tvs(("desk", "cec auto"), ("den", "cec /dev/cec1"))
        self.fails("den", "app", "x", code=2, err=b"beam: the den (cec) can't open apps\n")
        self.untouched()

    def test_apps_all(self):
        self.fails("apps", "--all", code=2, err=b"beam: the desk (cec) can't list its apps\n")

    def test_cast(self):
        self.fails("cast", "movie.mkv",
                   err=b"beam: desk is controlled over HDMI-CEC, which can't cast; cast to another TV: "
                       b"beam -t <tv> cast ...\n")

    def test_devmode(self):
        # (renew with no TV named renews every LG TV's token: here there's none)
        for args in (("devmode", "status"), ("devmode", "renew"), ("desk", "devmode", "renew")):
            with self.subTest(args=args):
                self.fails(*args, err=b"beam: devmode is for LG webOS TVs only\n")
        self.untouched()

    def test_help(self):
        go = (cec.ROOT / "core" / "internal" / "cli" / "voice.go").read_text()
        doc = go.split("const cecHelp = `", 1)[1]
        doc = doc[:doc.index("or auto).`") + len("or auto).")].replace("` + \"`\" + `", "`") + "\n"
        self.assertTrue(doc.startswith("beam tv — the TV this computer is plugged into"), doc)
        for args in (("tv",), ("tv", "--help")):
            with self.subTest(args=args):
                self.ok(*args, out=doc.encode())
        self.untouched()


class Remote(BeamTestCase):
    HELP = ("remote: arrows move · Enter OK · Backspace back · h home · u menu · i info "
            "· s source\r\n        + / - volume · m mute · space play/pause · q quit\r\n").encode()

    def test_needs_a_terminal(self):
        self.fails("remote", err=b"cectv: remote needs a terminal\n")
        self.untouched()

    def remote(self, env=None, **kw):
        env = {**self.home.env, **(env or {}), **({} if GO else {"BEAM_NO_CORE": "1"})}
        return harness.Terminal(self, [str(self.home.beam_path), "remote"], env, self.home.root, **kw)

    def wait_for(self, cond, what, timeout=20):
        end = time.monotonic() + timeout
        while not cond():
            if time.monotonic() > end:
                self.fail(f"waited {timeout}s for {what}: {self.home.entries()}")
            time.sleep(0.05)

    def test_keys_from_the_terminal(self):
        term = self.remote()
        term.wait_for(b"q quit\r\n")
        term.wait_raw()
        term.write(b"\x1b[A")
        self.wait_for(lambda: self.home.sent(raw=True)[-1:] == ["self"] and len(self.home.sent()) == 2, "UP")
        term.write(b"h")
        self.wait_for(lambda: len(self.home.sent()) == 4, "HOME")
        # Idle for 3 s, it lets the adapter go; the next key opens it again
        self.wait_for(lambda: self.home.signals() == [2], "the adapter to be let go", timeout=10)
        term.write(b"+")
        self.wait_for(lambda: len(self.home.sent()) == 7, "VOLUMEUP")
        term.write(b"q")
        self.assertEqual(term.wait(), 0)
        self.assertTrue(term.restored(), "the terminal wasn't put back as it was")
        self.assertTrue(term.out.startswith(self.HELP), term.out)
        self.assertEqual(self.home.sent(raw=True), ["self", *press("01"), *press("09"),
                                                    "volup", "self", *press("41")])
        self.assertEqual(self.home.argvs(), [ARGV, ARGV])
        self.assertEqual(self.home.signals(), [2, 2])

    def test_a_tv_set_up_wrong_ends_it(self):
        # A key that can't work as the TV is set up (addr=20) ends the remote with why, the
        # terminal put back; a key the bus fails is said and the remote goes on (cectv's die)
        self.home.tv("cec auto addr=20")
        term = self.remote()
        term.wait_for(b"q quit\r\n")
        term.wait_raw()
        term.write(b"\x1b[A")
        self.assertEqual(term.wait(), 1)
        self.assertTrue(term.restored(), "the terminal wasn't put back as it was")
        self.assertEqual(term.out, self.HELP + b"\r\ncectv: addr=20 isn't a CEC logical address (0-14; the TV is 0)\r\n")
        self.assertEqual(self.home.argvs(), [ARGV])   # opened, then let go, as cectv's press did
        self.assertEqual(self.home.sent(), [])
        self.assertEqual(self.home.signals(), [2])

    def test_a_cec_client_that_wont_start_doesnt_end_it(self):
        # Installed but not a program the system runs: said at each key, and the remote goes on
        client = self.home.bin / "cec-client"
        was = client.read_text()
        self.addCleanup(client.write_text, was)
        client.write_text("not a program")
        term = self.remote()
        term.wait_for(b"q quit\r\n")
        term.wait_raw()
        why = f"\r\ncan't run cec-client: [Errno 8] Exec format error: '{client}'\r\n".encode()
        for n in (1, 2):
            term.write(b"\x1b[A")
            term.wait_for(why * n)
        term.write(b"q")
        self.assertEqual(term.wait(), 0)
        self.assertTrue(term.restored(), "the terminal wasn't put back as it was")
        self.untouched()

    def test_it_ends_when_its_input_does(self):
        # (cectv read nothing from a terminal that went away, again and again)
        term = self.remote()
        term.wait_for(b"q quit\r\n")
        term.wait_raw()
        term.write(b"h")
        self.wait_for(lambda: len(self.home.sent()) == 2, "HOME")
        term.hang_up()
        self.assertEqual(term.wait(), 0)
        self.assertEqual(self.home.signals(), [2])

    def test_sigterm_puts_the_terminal_back(self):
        # (cectv ended at once on a SIGTERM, leaving the terminal raw)
        term = self.remote()
        term.wait_for(b"q quit\r\n")
        term.wait_raw()
        term.write(b"h")
        self.wait_for(lambda: len(self.home.sent()) == 2, "HOME")
        term.p.send_signal(signal.SIGTERM)
        self.assertEqual(term.wait(), -signal.SIGTERM)
        self.assertTrue(term.restored(), "the terminal wasn't put back as it was")
        self.wait_for(lambda: self.home.signals() == [2], "cec-client to be stopped", timeout=10)

    def test_a_terminal_nobody_reads(self):
        """Neither raw mode nor the end of the remote waits for its output to be read: on
        macOS a terminal's settings changed with TCSADRAIN do (Linux never waits)."""
        term = self.remote(reads=False)
        term.wait_raw()
        term.write(b"h")
        self.wait_for(lambda: len(self.home.sent()) == 2, "HOME")
        term.write(b"q")
        self.assertEqual(term.wait(), 0)
        self.assertTrue(term.restored(), "the terminal wasn't put back as it was")


class Pipe(BeamTestCase):
    READY = b'{"ready": true, "keyboard": false}\n'

    def test_lines_in_json_out(self):
        # text, del and move have nothing to do over HDMI-CEC; a bad key is said, not fatal,
        # and lets the adapter go: the next line opens it again
        self.ok("pipe", input=b"key up\ntext hello\ndel 2\nmove 3 4\nenter\nkey nope\nwake\n",
                out=b'{"power": "Active"}\n' + self.READY, err=b"cectv pipe: key: " + no_key("nope")[7:])
        self.assertEqual(self.home.sent(raw=True), ["pow 0", "self", *press("01"), *press("00"), "on 0", "self"])
        self.assertEqual(self.home.argvs(), [ARGV, ARGV])
        self.assertEqual(self.home.signals(), [2, 2])

    def test_a_tv_in_standby(self):
        self.ok("pipe", out=b'{"power": "Standby"}\n' + self.READY, env={"CEC_STUB_POWER": "standby"})
        self.session("pow 0")

    def test_lines_it_doesnt_know(self):
        self.ok("pipe", input=b"bogus\nkey\nclick\n", out=b'{"power": "Active"}\n' + self.READY)
        self.session("pow 0")

    def test_no_adapter_ends_it(self):
        self.fails("pipe", input=b"key up\n", err=NO_ADAPTER, env={"CEC_STUB_ADAPTERS": ""})
        self.assertEqual(self.home.sent(), [])

    def test_a_wake_the_bus_never_answers(self):
        # A failed wake lets the adapter go, so a late answer can't be read as the next
        # command's: the key after it opens it again
        self.ok("pipe", input=b"wake\nkey up\n", out=b'{"power": "Active"}\n' + self.READY,
                err=f"cectv pipe: wake: cec-client didn't answer (on) within {WAIT}s\n".encode(),
                env={"CEC_STUB_HANG": "on"})
        self.assertEqual(self.home.sent(raw=True), ["pow 0", "self", "on 0", "self", *press("01")])
        self.assertEqual(self.home.argvs(), [ARGV, ARGV])
        self.assertEqual(self.home.signals(), [2, 2])

    def test_tv_pipe(self):
        # The bar runs beam tv pipe
        self.ok("tv", "pipe", input=b"key up\n", out=b'{"power": "Active"}\n' + self.READY)
        self.assertEqual(self.home.sent(raw=True), ["pow 0", "self", *press("01")])

    def test_busy(self):
        with self.home.adapter_held():
            self.fails("pipe", input=b"key up\n", err=BUSY)
            self.untouched()

    def test_a_key_the_bus_never_answers(self):
        self.ok("pipe", input=b"key up\nwake\n", out=b'{"power": "Active"}\n' + self.READY,
                err=f"cectv pipe: key: cec-client didn't answer (tx) within {WAIT}s\n".encode(),
                env={"CEC_STUB_HANG": "tx"})
        self.assertEqual(self.home.sent(raw=True), ["pow 0", "self", "tx 40:44:01", "on 0", "self"])
        self.assertEqual(self.home.signals(), [2, 2])

    def test_it_lets_the_adapter_go_when_idle(self):
        # 3 s without a key or a poll (the poll is every 10 s here), it lets the adapter go,
        # so the bar's status gets it; the next key opens it again
        env = {**self.home.env, "BEAM_TEST_CEC_WAIT": "10", **({} if GO else {"BEAM_NO_CORE": "1"})}
        proc = subprocess.Popen([str(self.home.beam_path), "pipe"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                stderr=subprocess.PIPE, env=env, cwd=self.home.root)
        try:
            proc.stdin.write(b"key up\n")
            proc.stdin.flush()
            end = time.monotonic() + 20
            while self.home.signals() != [2] and time.monotonic() < end:
                time.sleep(0.05)
            self.assertEqual(self.home.signals(), [2], self.home.entries())
            proc.stdin.write(b"key down\n")
            out, err = proc.communicate(timeout=30)
        finally:
            if proc.poll() is None:
                proc.kill()
                proc.communicate()
        self.assertEqual((proc.returncode, out, err), (0, b'{"power": "Active"}\n' + self.READY, b""))
        self.assertEqual(self.home.sent(raw=True), ["pow 0", "self", *press("01"), "self", *press("02")])
        self.assertEqual(self.home.argvs(), [ARGV, ARGV])
        self.assertEqual(self.home.signals(), [2, 2])

    def test_the_power_poll(self):
        # Polled every POLL seconds (BEAM_TEST_CEC_WAIT here): a change is said once
        env = {**self.home.env, "CEC_STUB_POWER_AFTER": "1:standby", **({} if GO else {"BEAM_NO_CORE": "1"})}
        proc = subprocess.Popen([str(self.home.beam_path), "pipe"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                stderr=subprocess.PIPE, env=env, cwd=self.home.root)
        out = b""
        try:
            # Read with a deadline: a pipe that never says Standby fails, and never hangs the run
            fd, end = proc.stdout.fileno(), time.monotonic() + 30
            while out.count(b"\n") < 3 and time.monotonic() < end:
                if select.select([fd], [], [], 0.2)[0]:
                    chunk = os.read(fd, 4096)
                    if not chunk:
                        break
                    out += chunk
            rest, err = proc.communicate(input=b"", timeout=30)   # EOF on stdin ends it
            out += rest
            self.assertEqual(proc.returncode, 0)
        finally:
            if proc.poll() is None:
                proc.kill()
                proc.communicate()
        lines = out.splitlines(keepends=True)
        self.assertEqual(lines, [b'{"power": "Active"}\n', self.READY, b'{"power": "Standby"}\n'])
        self.assertEqual(err, b"")
        self.assertEqual(self.home.sent(raw=True)[:4], ["pow 0", "self", "pow 0", "self"])
        self.assertEqual(self.home.signals(), [2])


class SpeakerLinked(BeamTestCase):
    """With a speaker linked to the TV, beam status has its line too, and beam vol and mute are
    the speaker's (test_beam_speakers); the pipe, the keys and beam tv vol and mute are the
    TV's own all the same. The bash beam has beam-core do the TV's half (beam-core tv)."""

    def setUp(self):
        super().setUp()
        self.link()

    def link(self):
        self.home.tvs(("desk", "cec auto speaker=den"))
        with self.home.config.open("a") as f:
            f.write('BEAM_SPEAKER_den="heos 127.0.0.9"\n')   # nothing answers there: status says volume ?

    def half(self, args, run, speaker=()):
        """What beam-core was run with: the Go beam, which did it all, or the bash beam's two halves,
        the TV's and the speaker's (which it asks at the same time)."""
        self.assertEqual(sorted(self.home.core_runs()),
                         [f"beam {' '.join(args)}"] if GO else sorted([f"tv {run}", *speaker]))

    def test_the_pipe(self):
        for args in (("pipe",), ("tv", "pipe")):
            with self.subTest(args=args):
                self.home.reset()
                self.link()
                self.ok(*args, input=b"key up\n", out=b'{"power": "Active"}\n{"ready": true, "keyboard": false}\n')
                self.half(args, "pipe")
                self.assertEqual(self.home.sent(raw=True), ["pow 0", "self", *press("01")])

    def test_status_and_the_tvs_volume(self):
        # beam status asks both; beam tv vol and mute are the TV's own
        for args, run, out, sent in (
                (("status",), "status", b"tv:      TV (HDMI-CEC, auto)\npower:   on\nheos:    volume ?\n",
                 ["pow 0", "name 0", "gas"]),
                (("tv", "vol", "up"), "vol up", b"", ["volup", *press("41")[::2]]),
                (("tv", "mute"), "mute", b"", ["gas", *press("65")[::2]])):
            with self.subTest(args=args):
                self.home.reset()
                self.link()
                self.ok(*args, out=out)
                self.half(args, run, speaker=["speaker heos 127.0.0.9 status"] if args == ("status",) else [])
                self.assertEqual(self.home.sent(), sent)

    def test_keys(self):
        self.ok("key", "up")
        self.assertEqual(self.home.core_runs(), ["beam key up" if GO else "tv key up"])
        self.assertEqual(self.home.sent(raw=True), ["self", *press("01")])


class BashsOwn(BeamTestCase):
    """What the bash beam does itself for an HDMI-CEC TV, with beam-core doing the TV's half:
    a scene's lines, wait-tv, a config with a $ in it, and what it says without beam-core."""

    def test_a_scene(self):
        scenes = self.home.config.parent / "scenes"
        scenes.mkdir(exist_ok=True)
        self.addCleanup((scenes / "evening").unlink)
        (scenes / "evening").write_text("on\nkey up\nadapters\ntv app x\n")
        self.fails("evening", code=2, out=b"> beam on\nasked the TV to turn on\n> beam key up\n> beam adapters\n"
                                          b"/dev/ttyACM0     Pulse-Eight USB-CEC Adapter\n> beam tv app x\n",
                   err=b"beam: the desk (cec) can't open apps\n")
        self.assertEqual(self.home.core_runs()[-4:], ["tv on", "tv key up", "beam adapters", "tv app x"])

    def test_the_keys_the_remotes_and_completions_send(self):
        remotes = {"UP", "DOWN", "LEFT", "RIGHT", "ENTER", "BACK", "HOME", "MENU", "INFO", "VOLUMEUP", "VOLUMEDOWN",
                   "MUTE", "PLAY", "PAUSE", "PLAYPAUSE"}
        bash = (cec.ROOT / ".local/share/bash-completion/completions/beam").read_text()
        offered = bash.split('_beam_cectv_keys="', 1)[1].split('"', 1)[0].split()
        self.ok("key", *sorted(remotes | set(offered)))

    def test_cast_and_firewall(self):
        cast = self.home.bin / "cast"
        there = cast.read_bytes() if cast.exists() else None
        calls = self.home.root / "cast-calls"
        cast.write_text(f'#!/bin/sh\necho "cast $*" >>"{calls}"\n')
        cast.chmod(0o755)
        self.addCleanup(lambda: cast.unlink() if there is None else cast.write_bytes(there))
        self.addCleanup(calls.unlink)
        for args in (("movie.mkv",), ("add", "movie.mkv")):
            p = self.beam("cast", *args)
            self.assertEqual((p.returncode, p.stdout), (1, b""))
            self.assertIn(b"can't cast", p.stderr)
        self.assertFalse(calls.exists())
        self.ok("cast", "status")
        self.assertEqual(calls.read_text(), "cast status\n")
        # CAST_HOST names a TV that does play: that one gets it
        self.beam("cast", "movie.mkv", env={"CAST_HOST": "127.250.250.250"})
        self.assertIn("cast play movie.mkv", calls.read_text())
        self.ok("firewall", out=b"desk is controlled over HDMI-CEC, with no network, so there's nothing to let "
                                b"through.\n")

    def test_wait_tv(self):
        self.ok("wait-tv", "5", out=b"waiting for the TV (up to 5s)...\n")
        self.assertEqual(self.home.core_runs(), ["beam wait-tv 5"])
        self.fails("wait-tv", "1", out=b"waiting for the TV (up to 1s)...\n", env={"CEC_STUB_POWER": "standby"},
                   err=b"beam: TV didn't come up within 1s\n")

    def test_a_config_go_hands_back(self):
        self.home.config.write_text('A=desk\nBEAM_TV=$A\nBEAM_TV_desk="cec /dev/cec0 addr=4"\n')
        self.ok("on", out=b"asked the TV to turn on\n")
        self.single("on 4", argv=[*SINGLE, "/dev/cec0"])
        self.assertEqual(self.home.core_runs()[-1], "tv on")

    def test_the_other_names_of_its_kind(self):
        for kind in ("hdmi", "HDMICEC", "cec"):
            with self.subTest(kind=kind):
                self.home.reset()
                self.home.tv(f"{kind} auto")
                self.ok("tv", "key", "up")
                self.assertEqual(self.home.sent(), ["tx 40:44:01", "tx 40:45"])

    def test_without_beam_core(self):
        core = self.home.beam_path.with_name("beam-core")
        away = core.with_name("away")
        core.rename(away)
        self.addCleanup(away.rename, core)
        tv = b"an LG, Samsung, Android, Google Cast or HDMI-CEC TV's commands are"
        what = {("on",): tv, ("tv", "key", "up"): tv, ("wait-tv", "5"): b"beam wait-tv is",
                ("adapters",): b"beam adapters is"}
        for args, whose in what.items():
            with self.subTest(args=args):
                self.fails(*args, err=re.compile(rb"^beam: " + whose + rb" in beam-core, which isn't installed "
                                                 rb"beside [^\n]+\n\Z"))

    def test_another_beam_core_is_said_once(self):
        # One that has the command: the first with HDMI-CEC (an older one is refused: test_beam.py's
        # CoreApiTests), and a newer one. Said before the TV's half runs, whose stderr beam
        # status --json lets go
        core = self.home.beam_path.with_name("beam-core")
        real = core.with_name("real")
        core.rename(real)
        self.addCleanup(real.replace, core)
        for api in (3, 99):
            core.write_text(f'#!/bin/sh\n[ "$1" != --api ] || {{ echo {api}; exit; }}\nexec "{real}" "$@"\n')
            core.chmod(0o755)
            for args in (("status", "--json"), ("tv", "key", "up")):
                with self.subTest(api=api, args=args):
                    p = self.beam(*args)
                    self.assertEqual(p.returncode, 0, p.stderr)
                    self.assertRegex(p.stderr, rb"\Abeam: warning: [^\n]+\n\Z")

    def test_an_error_is_the_log_lines(self):
        self.fails("on", err=NO_ADAPTER, env={"CEC_STUB_ADAPTERS": ""})
        log = (self.home.state / "beam.log").read_text()
        self.assertRegex(log, r" ERROR \[\d+\] (tv )?on: exit 1 in \S+: (cectv: )?no HDMI-CEC adapter found")


class AdaptersCommand(BeamTestCase):
    """beam adapters [--json]: the CEC adapters on this computer, with no TV set up too."""

    USB = b"/dev/ttyACM0     Pulse-Eight USB-CEC Adapter\n"

    def test_lists_them(self):
        self.ok("adapters", out=self.USB)
        self.assertEqual(self.home.argvs(), [["-l"]])
        self.ok("adapters", out=b"/dev/cec0        Linux\n" + self.USB,
                env={"CEC_STUB_ADAPTERS": "/dev/cec0,/dev/ttyACM0"})
        self.ok("adapters", "--json", out=b'[{"com_port": "/dev/ttyACM0", "vendor_id": "2548", "product_id": "1002", '
                                          b'"firmware_version": "12", "type": "Pulse-Eight USB-CEC Adapter"}]\n')
        self.ok("adapters", out=b"no HDMI-CEC adapter found (beam adapters lists /dev/cec* and USB-CEC adapters)\n",
                env={"CEC_STUB_ADAPTERS": ""})
        self.ok("adapters", "--json", out=b"[]\n", env={"CEC_STUB_ADAPTERS": ""})

    def test_whatever_is_set_up(self):
        for config in ("", 'BEAM_TV=gone\nBEAM_TV_desk="cec auto"\n', 'BEAM_TV_den="lg 127.250.250.250"\n',
                       'BEAM_TV_desk="cec auto"\nX=$HOME\n'):
            with self.subTest(config=config):
                self.home.config.write_text(config)
                self.ok("adapters", out=self.USB)
        self.ok("-t", "nosuch", "adapters", out=self.USB)
        self.home.tv()
        self.ok("desk", "adapters", out=self.USB)

    def test_usage(self):
        for args in (("x",), ("--json", "x")):
            with self.subTest(args=args):
                self.fails("adapters", *args, code=2, err=b"beam: usage: beam adapters [--json]\n")
        self.untouched()

    def test_failures(self):
        with self.home.adapter_held():
            self.fails("adapters", err=b"beam: the adapter is busy (another Beam command is using it); try again\n")
        self.untouched()
        client = self.home.bin / "cec-client"
        away = client.with_name("away")
        client.rename(away)
        self.addCleanup(away.rename, client)
        self.fails("adapters", err=re.compile(rb"^beam: cec-client isn't installed\. [^\n]+\n\Z"))

    def test_its_line_in_the_log(self):
        self.ok("adapters", out=self.USB)
        lines = (self.home.state / "beam.log").read_text().splitlines()
        self.assertEqual([re.sub(r"^\S+ | \[\d+\]| in \S+", "", x) for x in lines], ["beam-core INFO adapters: exit 0"])

    def test_a_beam_core_from_before_it(self):
        # It hands the command back to the bash beam, which says so rather than ask it again
        core = self.home.beam_path.with_name("beam-core")
        away = core.with_name("away")
        core.rename(away)
        self.addCleanup(away.replace, core)
        core.write_text(f'#!/bin/sh\n[ "$1" != --api ] || {{ echo 1; exit; }}\necho "$*" >> "{self.home.core_log}"\n'
                        f'shift\nBEAM_CORE_DECLINED=1 exec "{self.home.beam_path}" "$@"\n')
        core.chmod(0o755)
        for env in ({}, {"BEAM_NO_CORE": "1"}):
            with self.subTest(env=env):
                self.home.core_log.unlink(missing_ok=True)
                self.fails("adapters", err=re.compile(rb"^beam: warning: [^\n]+\nbeam: beam adapters isn't in this "
                                                      rb"beam-core \([^)]+\); rebuild beam-core: [^\n]+\n\Z"), env=env)
                self.assertEqual(self.home.core_runs(), ["beam adapters"])


class Setup(BeamTestCase):
    """beam setup and an HDMI-CEC adapter: it finds it as beam adapters does and checks
    the TV as beam tv status does. With BEAM_NO_DISCOVERY the network isn't searched."""

    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        harness.core_shim(cls.home.beam_path.with_name("beam-core"), cls.home.core_log)
        if not (cls.home.bin / "seq").exists():
            (cls.home.bin / "seq").symlink_to(shutil.which("seq"))

    def setUp(self):
        super().setUp()
        self.home.config.write_text("")

    def setup(self, *args, code=0, **env):
        p = self.beam("setup", *args, env=env)
        self.assertEqual(p.returncode, code, p.stderr)
        return p.stdout.decode(), p.stderr.decode()

    def saved(self):
        return dict(re.findall(r"^(BEAM_TV\w*)=['\"]?([^'\"\n]*)['\"]?$", self.home.config.read_text(), re.M))

    def test_it_offers_the_tv_on_the_adapter(self):
        out, err = self.setup()
        self.assertIn("HDMI-CEC", out)
        self.assertEqual(self.saved().get("BEAM_TV_cec"), "cec auto")
        self.assertIn("the TV answers over HDMI-CEC", err)
        self.assertEqual(self.home.core_runs(), ["beam setup"])
        # run again, it knows the TV it set up
        out, _ = self.setup()
        self.assertIn("[set up as cec]", out)
        self.assertNotIn("BEAM_TV_cec2", self.saved())

    def test_with_another_tv_current(self):
        # The one it has just set up is the one it asks, not the current one (which answers nothing)
        self.home.config.write_text('BEAM_TV=bed\nBEAM_TV_bed="samsung 127.250.250.250"\n')
        _, err = self.setup()
        self.assertEqual(self.saved().get("BEAM_TV_cec"), "cec auto")
        self.assertIn("the TV answers over HDMI-CEC", err)

    def test_the_firewall_isnt_its_business(self):
        # It isn't cast to, so a firewall that's on isn't mentioned
        for name, script in (("ufw", "exit 1"), ("systemctl", '[ "$*" = "is-active -q ufw" ]')):
            path = self.home.bin / name
            path.unlink(missing_ok=True)
            path.write_text(f"#!/bin/sh\n{script}\n")
            path.chmod(0o755)
            self.addCleanup(path.unlink)
        out, err = self.setup()
        self.assertEqual(self.saved().get("BEAM_TV_cec"), "cec auto")
        self.assertNotIn("firewall", out + err)

    def test_one_set_up_before_that_doesnt_answer(self):
        # It keeps its line, what's on it and its place
        conf = ("BEAM_TV=desk\nBEAM_TV_desk='cec auto addr=4 speaker=den'\nBEAM_TV_bed='samsung 127.250.250.250'\n"
                "BEAM_SPEAKER_den='heos 127.250.250.251'\n")
        self.home.config.write_text(conf)
        out, err = self.setup(CEC_STUB_POWER="unknown")
        self.assertIn("[set up as desk]", out)
        self.assertIn("turn on CEC in its settings", err)
        self.assertEqual(self.home.config.read_text(), conf)

    def test_two_adapters(self):
        two = {"CEC_STUB_ADAPTERS": "/dev/cec0,/dev/ttyACM0"}
        _, err = self.setup(code=1, **two)
        self.assertIn("found 2 TVs", err)
        self.setup("/dev/ttyACM0", **two)
        self.assertEqual(self.saved().get("BEAM_TV_cec"), "cec /dev/ttyACM0")
        # the other adapter unplugged: setup still knows the TV saved under this one's port
        out, _ = self.setup(CEC_STUB_ADAPTERS="/dev/ttyACM0")
        self.assertIn("[set up as cec]", out)
        self.assertNotIn("BEAM_TV_cec2", self.saved())

    def test_a_tv_that_doesnt_answer_yet(self):
        _, err = self.setup(CEC_STUB_POWER="unknown")
        self.assertIn("turn on CEC in its settings", err)
        self.assertEqual(self.saved().get("BEAM_TV_cec"), "cec auto")

    def test_no_adapter_no_cec_client_or_no_beam_core(self):
        _, err = self.setup(code=1, CEC_STUB_ADAPTERS="")
        self.assertIn("no TV found", err)
        with self.home.adapter_held():   # beam adapters fails: no TV there, as none found
            _, err = self.setup(code=1)
        self.assertIn("no TV found", err)
        core = self.home.beam_path.with_name("beam-core")
        away = core.with_name("away")
        core.rename(away)
        try:
            _, err = self.setup(code=1)
        finally:
            away.rename(core)
        self.assertIn("beam setup is in beam-core, which isn't installed", err)
        client = self.home.bin / "cec-client"
        away = client.with_name("away")
        client.rename(away)
        self.addCleanup(away.rename, client)
        self.home.core_log.unlink(missing_ok=True)
        _, err = self.setup(code=1)
        self.assertIn("no TV found", err)
        self.assertEqual(self.home.core_runs(), ["beam setup"])


class WhichTV(BeamTestCase):
    def setUp(self):
        super().setUp()
        self.home.tvs(("desk", "cec auto"), ("other", "cec /dev/cec1 addr=4"))

    def test_the_current_tv(self):
        self.ok("on", out=b"asked the TV to turn on\n")
        self.single("on 0")

    def test_the_tv_named_first(self):
        for args in (("other", "on"), ("oth", "on"), ("-t", "other", "on"), ("--tv=other", "on")):
            with self.subTest(args=args):
                self.home.cec_log.unlink(missing_ok=True)
                self.ok(*args, out=b"asked the TV to turn on\n")
                self.single("on 4", argv=[*SINGLE, "/dev/cec1"])
        self.home.cec_log.unlink(missing_ok=True)
        self.ok("other", "status", out=b"tv:      TV (HDMI-CEC, /dev/cec1)\npower:   on\n")
        self.session("pow 4", "name 4", "gas", argv=[*ARGV, "/dev/cec1"])


@unittest.skipIf(sys.platform.startswith("linux"), "what beam says off Linux")
class OffLinux(unittest.TestCase):
    """Off Linux every command of an HDMI-CEC TV says it needs Linux (what cectv said there),
    whether or not it's one HDMI-CEC has; beam status says it too, and exits 0."""

    NEEDS = b"HDMI-CEC needs Linux (libcec's cec-client); it isn't supported on macOS\n"

    def test_it_needs_linux(self):
        home = cec.BeamHome()
        self.addCleanup(home.cleanup)
        for args, code in ((("on",), 1), (("tv", "status"), 1), (("key",), 1), (("app", "x"), 1), (("tv", "dance"), 1),
                           (("tv", "find"), 1), (("vol", "loud"), 1), (("status",), 0)):
            with self.subTest(args=args):
                p = home.beam(*args)
                self.assertEqual((p.returncode, p.stdout, p.stderr), (code, b"", b"cectv: " + self.NEEDS))
        p = home.beam("status", "--json")
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        self.assertIs(json.loads(p.stdout)["tv"]["reachable"], False)
        p = home.beam("adapters")
        self.assertEqual((p.returncode, p.stdout, p.stderr), (1, b"", b"beam: " + self.NEEDS))
        p = home.beam("tv", "--help")
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        self.assertIn(b"over HDMI-CEC", p.stdout)
        self.assertEqual(home.cectv_runs(), [])


if __name__ == "__main__":
    unittest.main()
