"""The rokutv command's contract: what beam, the remotes and the people who type it will see.

Roku support (#13) goes straight into the Go core (#81), so there is no Python rokutv to
write these against first, as the other phases do. Instead they describe the command
ahead of it, against the Roku simulator (tests/sim/roku_sim.py) on 127.0.0.1, and skip
until an implementation exists. docs/design/roku.md has the command surface they follow.

Which rokutv runs:
  BEAM_ROKUTV=path/to/rokutv       any implementation, for trying one out
  BEAM_IMPL=go                     beam-core run as `rokutv` ($BEAM_CORE, or built from core/)
  otherwise                        .local/bin/rokutv if it exists; there is none yet, so the
                                   suite skips and says why

Each test runs rokutv as a subprocess in a scratch home whose only TV is
  BEAM_TV_living="roku 127.0.0.1 port=<the simulator's port>"
and checks the exit code, the lines beam reads (status's `power:` and `app:`), and above all
what the simulator received. They pin behaviour rather than exact bytes: once the Go port
settles its wording, the messages get pinned byte for byte, as test_dlna.py does.

Once tests/contract/harness.py (PR #90) is on main, Home and implementation() below give
way to harness.Home and harness.core(); the tests themselves stay as they are.
"""
import atexit
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[1]
sys.path.insert(0, str(HERE.parent / "sim"))
from simproc import SimProcess  # noqa: E402
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

try:  # the contract harness of PR #90, once it's on main
    sys.path.insert(0, str(HERE))
    import harness  # noqa: E402
except ImportError:
    harness = None

VIDEO = "dQw4w9WgXcQ"
YOUTUBE = "837"
MEDIA_TYPES = {"season", "episode", "movie", "shortFormVideo", "tvSpecial", "special", "live", "series"}
REFUSED = "Control by mobile apps"   # the Roku setting a refusal must name


def absolute(path):
    """A command given in the environment, as an absolute path: the tests run it from the
    scratch home, and link to it from a temporary folder. A bare name is looked up on PATH."""
    if os.sep not in path:
        path = shutil.which(path) or path
    return os.path.abspath(path)


def implementation():
    """The argv that runs rokutv, or raises SkipTest saying why there's none."""
    if os.environ.get("BEAM_ROKUTV"):
        return [absolute(os.environ["BEAM_ROKUTV"])]
    if os.environ.get("BEAM_IMPL") == "go":
        if harness:
            core = harness.core()
        elif os.environ.get("BEAM_CORE"):
            core = os.environ["BEAM_CORE"]
        else:
            raise unittest.SkipTest("BEAM_IMPL=go needs BEAM_CORE=path/to/beam-core (or #90's harness)")
        tmp = tempfile.mkdtemp(prefix="beam-rokutv-")
        atexit.register(shutil.rmtree, tmp, ignore_errors=True)
        link = pathlib.Path(tmp) / "rokutv"
        link.symlink_to(absolute(core))   # beam-core picks the tool from its name
        p = subprocess.run([str(link), "--help"], capture_output=True, timeout=30, check=False)
        if p.returncode == 127:
            raise unittest.SkipTest("beam-core has no rokutv yet (issue #13)")
        return [str(link)]
    script = ROOT / ".local" / "bin" / "rokutv"
    if script.exists():
        return [str(script)]
    raise unittest.SkipTest("no rokutv yet: Roku goes straight to the Go core (issue #13); "
                            "run with BEAM_IMPL=go once beam-core has it, or BEAM_ROKUTV=path")


class Home:
    """A scratch HOME whose config has one TV, the simulator. The real config is never read."""

    def __init__(self, argv):
        self.argv = argv
        self.tmp = tempfile.TemporaryDirectory(prefix="beam-contract-roku-")
        self.root = pathlib.Path(self.tmp.name)
        self.config = self.root / "config" / "beam" / "config"
        self.config.parent.mkdir(parents=True)
        keep = ("PATH", "LANG", "LC_ALL", "TMPDIR", "SYSTEMROOT")
        self.env = {k: v for k, v in os.environ.items() if k in keep}
        self.env.update(HOME=str(self.root), XDG_CONFIG_HOME=str(self.root / "config"),
                        XDG_STATE_HOME=str(self.root / "state"), XDG_RUNTIME_DIR=str(self.root / "run"),
                        PYTHONDONTWRITEBYTECODE="1", BEAM_NO_DISCOVERY="1")
        (self.root / "run").mkdir(mode=0o700)

    def tv(self, port, host="127.0.0.1"):
        self.config.write_text(f'BEAM_TV=living\nBEAM_TV_living="roku {host} port={port}"\n')

    def run(self, *args, timeout=30):
        return subprocess.run(self.argv + [str(a) for a in args], capture_output=True, text=True,
                              env=self.env, timeout=timeout, cwd=self.root, check=False)

    def cleanup(self):
        self.tmp.cleanup()


def field(out, name):
    """A status line's value: `power:   on` -> "on" (beam reads status this way)."""
    m = re.search(rf"(?m)^{name}:[ \t]*(.*?)[ \t]*$", out)
    return m.group(1) if m else None


class RokuContract(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        argv = implementation()
        cls.sim = SimProcess("roku_sim.py")
        cls.home = Home(argv)

    @classmethod
    def tearDownClass(cls):
        cls.sim.stop()
        cls.home.cleanup()

    def setUp(self):
        self.sim.set(clear=True, kind="tv", power="PowerOn", control="enabled", app="", text="", muted=False,
                     volume=20, screensaver=False, apps=None, name=None, limited_allow=["/", "/query/device-info"])
        self.home.tv(self.sim.port)

    def rokutv(self, *args, ok=True, **kw):
        p = self.home.run(*args, **kw)
        if ok and p.returncode:
            self.fail(f"rokutv {' '.join(map(str, args))} failed ({p.returncode}):\n{p.stdout}\n{p.stderr}")
        return p

    def refused(self, *args):
        """rokutv <args> fails, says why on stderr, and prints nothing on stdout."""
        p = self.rokutv(*args, ok=False)
        self.assertNotEqual(p.returncode, 0, p.stdout)
        self.assertEqual(p.stdout, "")
        self.assertTrue(p.stderr.strip(), "a failure must say why")
        self.assertTrue(p.stderr.startswith("rokutv: "), p.stderr)
        return p

    def keys(self):
        return self.sim.state()["keys"]

    # ----- the basics -----

    def test_host(self):
        self.assertEqual(self.rokutv("host").stdout, "127.0.0.1\n")

    def test_help_lists_the_commands(self):
        out = self.rokutv("--help").stdout
        # The usage lines ("  rokutv on | off   power ..."): the words before the description
        listed = set()
        for line in re.findall(r"(?m)^\s*rokutv (.*)$", out):
            listed.update(re.findall(r"[a-z]+", re.split(r"\s{2,}", line)[0]))
        for cmd in ("find", "status", "on", "off", "vol", "mute", "unmute", "play", "pause", "input", "apps",
                    "app", "youtube", "key", "type", "host"):
            self.assertIn(cmd, listed)
        self.assertEqual(self.sim.state()["requests"], [])   # --help talks to nobody

    def test_unknown_command_is_a_usage_error(self):
        p = self.rokutv("frobnicate", ok=False)
        self.assertEqual(p.returncode, 2)
        self.assertEqual(self.sim.state()["requests"], [])

    # ----- status -----

    def test_status_tv(self):
        self.sim.set(app="12")
        out = self.rokutv("status").stdout
        self.assertIn("Living Room Roku TV", field(out, "tv"))
        self.assertEqual(field(out, "power"), "on")
        self.assertEqual(field(out, "app"), "12")       # the id: beam names it (core/internal/shared/apps)
        self.sim.set(app="tvinput.hdmi3")
        self.assertEqual(field(self.rokutv("status").stdout, "input"), "HDMI 3")

    def test_status_in_standby_says_so(self):
        self.sim.set(power="DisplayOff")
        p = self.rokutv("status", ok=False)
        self.assertEqual(field(p.stdout, "power"), "standby")   # beam reads "standby" as off

    def test_status_stick(self):
        self.sim.set(kind="stick")
        out = self.rokutv("status").stdout
        self.assertIn("Roku Streaming Stick 4K", field(out, "tv"))
        self.assertEqual(field(out, "power"), "on")
        self.assertIsNone(field(out, "input"))
        self.assertIsNone(field(out, "volume"))   # Roku can't say its volume: no made-up number

    def test_status_home_screen(self):
        self.assertIn(field(self.rokutv("status").stdout, "app"), ("", "home"))

    # ----- power -----

    def test_off_and_on(self):
        self.rokutv("off")
        self.assertEqual(self.sim.state()["power"], "DisplayOff")
        self.assertIn("PowerOff", self.keys())
        self.assertNotIn("Power", self.keys())   # never the toggle: it would turn an off TV on
        self.rokutv("on")
        self.assertEqual(self.sim.state()["power"], "PowerOn")
        self.assertEqual(self.keys()[-1], "PowerOn")

    def test_a_stick_cant_turn_off(self):
        self.sim.set(kind="stick")
        self.refused("off")
        self.assertEqual(self.keys(), [])
        self.rokutv("on")   # it's always on: nothing to do, and not an error
        self.assertEqual(self.keys(), [])

    # ----- keys -----

    def test_keys_in_beams_names_and_rokus_own(self):
        self.rokutv("key", "up", "DOWN", "left", "right", "ok", "back", "home")
        self.assertEqual(self.keys(), ["Up", "Down", "Left", "Right", "Select", "Back", "Home"])
        self.sim.set(clear=True)
        self.rokutv("key", "enter", "select", "info", "InstantReplay", "search", "backspace")
        self.assertEqual(self.keys(), ["Select", "Select", "Info", "InstantReplay", "Search", "Backspace"])

    def test_unknown_key_sends_nothing(self):
        self.refused("key", "up", "nosuchkey")
        self.assertEqual(self.keys(), [])   # checked before any is sent

    def test_media_keys(self):
        self.sim.set(clear=True)
        self.rokutv("ff")
        self.rokutv("rew")
        self.assertEqual(self.keys(), ["Fwd", "Rev"])

    def test_play_and_pause_only_toggle_when_needed(self):
        # Roku's Play is a toggle: pause must not start a paused video
        self.sim.request("POST", f"/launch/{YOUTUBE}?contentId={VIDEO}&mediaType=movie", b"")
        self.sim.set(clear=True)
        self.rokutv("pause")
        self.assertEqual(self.sim.state()["playing"]["state"], "pause")
        self.rokutv("pause")
        self.assertEqual(self.sim.state()["playing"]["state"], "pause")
        self.rokutv("play")
        self.assertEqual(self.sim.state()["playing"]["state"], "play")
        self.assertEqual(self.keys(), ["Play", "Play"])

    # ----- volume -----

    def test_volume_up_down_and_mute(self):
        self.rokutv("vol", "up")
        self.rokutv("vol", "down")
        self.rokutv("vol", "down")
        self.assertEqual(self.keys(), ["VolumeUp", "VolumeDown", "VolumeDown"])
        self.assertEqual(self.sim.state()["volume"], 19)
        self.rokutv("mute")
        self.assertTrue(self.sim.state()["muted"])
        self.rokutv("unmute")
        self.assertFalse(self.sim.state()["muted"])
        self.rokutv("unmute")   # already unmuted: must stay so (VolumeMute alone is a toggle)
        self.assertFalse(self.sim.state()["muted"])

    def test_a_volume_level_is_refused(self):
        p = self.refused("vol", "30")
        self.assertIn("up", p.stderr)   # points at what does work
        self.assertEqual(self.keys(), [])

    # ----- inputs -----

    def test_inputs_on_a_tv(self):
        self.rokutv("input", "2")
        self.assertEqual(self.sim.state()["app"], "tvinput.hdmi2")
        self.rokutv("input", "tuner")
        self.assertEqual(self.sim.state()["app"], "tvinput.dtv")
        self.assertEqual(self.keys(), ["InputHDMI2", "InputTuner"])
        self.refused("input", "9")

    def test_a_stick_has_no_inputs(self):
        self.sim.set(kind="stick")
        self.refused("input", "1")
        self.assertEqual(self.keys(), [])

    # ----- apps -----

    def test_apps(self):
        out = self.rokutv("apps").stdout
        for name in ("Netflix", "YouTube", "Prime Video", "Disney Plus"):
            self.assertIn(name, out)
        apps = json.loads(self.rokutv("apps", "--json").stdout)
        self.assertIn({"id": YOUTUBE, "name": "YouTube"}, [{"id": a["id"], "name": a["name"]} for a in apps])
        self.assertNotIn("tvinput.hdmi1", [a["id"] for a in apps])   # inputs are `input`'s

    def test_app_by_name_prefix_or_id(self):
        for arg, want in (("netflix", "12"), ("Prime Video", "13"), ("disney", "291097"), ("13535", "13535")):
            with self.subTest(arg=arg):
                self.rokutv("app", arg)
                self.assertEqual(self.sim.state()["launches"][-1]["id"], want)
                self.assertEqual(self.sim.state()["app"], want)

    def test_app_that_isnt_installed(self):
        self.refused("app", "nosuchapp")
        self.assertEqual(self.sim.state()["launches"], [])

    def test_an_app_the_list_has_but_beam_doesnt_know(self):
        self.sim.set(apps=[{"id": "555", "name": "Test Channel"}])
        self.rokutv("app", "test channel")
        self.assertEqual(self.sim.state()["launches"][-1]["id"], "555")

    def test_youtube_link_or_id(self):
        for arg in (f"https://youtu.be/{VIDEO}", f"https://www.youtube.com/watch?v={VIDEO}&t=42", VIDEO):
            with self.subTest(arg=arg):
                self.rokutv("youtube", arg)
                launch = self.sim.state()["launches"][-1]
                self.assertEqual(launch["id"], YOUTUBE)
                self.assertEqual(launch["params"]["contentId"], VIDEO)
                self.assertIn(launch["params"].get("mediaType"), MEDIA_TYPES)
        self.sim.set(clear=True)
        self.refused("youtube", "https://example.com/not-a-video")
        self.assertEqual(self.sim.state()["launches"], [])

    # ----- typing -----

    def test_type(self):
        self.rokutv("type", "hé llo&1")
        st = self.sim.state()
        self.assertEqual(st["text"], "hé llo&1")
        self.assertTrue(all(k.startswith("Lit_") for k in st["keys"]), st["keys"])
        self.rokutv("type", "--enter", "x")
        self.assertEqual(self.keys()[-2:], ["Lit_x", "Enter"])

    # ----- refusals -----

    def test_limited_mode_is_a_clear_error(self):
        self.sim.set(control="limited")
        for args in (("key", "home"), ("app", "netflix"), ("youtube", VIDEO), ("type", "x")):
            with self.subTest(args=args):
                self.assertIn(REFUSED, self.refused(*args).stderr)
        st = self.sim.state()
        self.assertEqual((st["keys"], st["launches"]), ([], []))

    def test_disabled_control_is_a_clear_error(self):
        self.sim.set(control="disabled")
        for args in (("status",), ("off",), ("key", "home")):
            with self.subTest(args=args):
                self.assertIn(REFUSED, self.refused(*args).stderr)

    def test_nothing_answering(self):
        import socket
        with socket.socket() as s:   # a port nothing listens on
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]
        self.home.tv(port)
        p = self.refused("status")
        self.assertIn("127.0.0.1", p.stderr)


if __name__ == "__main__":
    unittest.main()
