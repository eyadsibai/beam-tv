"""beam screen setup's and beam screen pair's contract (#103, D3): each check in order and what it
says to do, the steps it does after a yes, and pairing with Sunshine: the PIN and the login go to
Sunshine on this computer alone, once its certificate has been checked, and nowhere else.

The TV is the LG simulator with Moonlight on it, LG's server is the simulator's stand-in, the
desktop is screen_harness.py's, and Sunshine's web API is sunshine_stub.py. The questions are
answered on a terminal of the test's own (on_a_terminal.py), or a line each on stdin."""
import base64
import json
import os
import pathlib
import re
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
import screen_harness as sh  # noqa: E402
from screen_harness import HOST, ScreenHome, ScreenTestCase  # noqa: E402
from sunshine_stub import OPENSSL, PASSWORD, PIN, TV_PAIRING, USER, Sunshine, make_cert  # noqa: E402

ON_A_TERMINAL = str(pathlib.Path(__file__).resolve().parent / "on_a_terminal.py")
TIMER = "lgtv-devmode-renew.timer"
TOKEN = "devModeToken123"
EXTENDED = "TV is an extra screen: TV (3840x2160, scale 2) beside your display, audio: tv\n"
OFF = "wireless screen off\n"
HEAD = "beam screen setup: the TV as a wireless screen\n"
ALL_SET = "all set: beam screen on (or the bar's screen row) streams to the TV\n"
RENEWED = f"  ✓ renewal timer: {TIMER} renews Developer Mode weekly\n"
TRY, PRESS = "try it: turn the screen on, then off? [Y/n] ", "press Enter to turn it off "
PAIR_NOW = "pair now? (Beam opens Moonlight on the TV and asks for the PIN it shows) [Y/n] "
GONE_AFTER = "so Developer Mode, and Moonlight with it, goes away after 1000 hours"


class TheLogsWords(unittest.TestCase):
    """A secret is looked for in what the log says, not in its times and process ids: the PIN
    (7294) was "found" in a line from process 57294."""

    def test_a_pid_or_time_that_holds_the_pin(self):
        log = (f"2026-12-15T11:22:12.510+0000 beam INFO [5{PIN}] screen pair: exit 0 in 6.54s\n"
               f"2026-12-15T{PIN[:2]}:{PIN[2:]}:00.000+0000 beam INFO [1] screen pair: started\n")
        self.assertNotIn(PIN, harness.said(log))
        self.assertIn(PIN, harness.said(log.replace("exit 0", f"PIN {PIN}")))


class SetupCase(ScreenTestCase):
    @classmethod
    def setUpClass(cls):
        cls.ready()
        if not OPENSSL:
            lg.skip_or_fail("needs openssl to make a certificate")
        certs = tempfile.TemporaryDirectory()
        cls.addClassCleanup(certs.cleanup)
        cls.cert, cls.key = make_cert(pathlib.Path(certs.name), "sunshine")
        cls.other_cert, _ = make_cert(pathlib.Path(certs.name), "other")
        with mock.patch.object(lg, "SIM", lg.ROOT / "tests" / "sim" / "lgtv_moonlight_sim.py"):
            try:
                cls.sim = lg.Sim()
            except RuntimeError as e:
                lg.skip_or_fail(str(e))
        cls.addClassCleanup(cls.sim.stop)
        cls.sim.reset()
        cls.home = ScreenHome()
        cls.addClassCleanup(cls.home.cleanup)
        cls.home.env.update(no_proxy=f"{cls.sim.host},127.0.0.1", NO_PROXY=f"{cls.sim.host},127.0.0.1",
                            LGTV_DEVMODE_URL=f"http://{cls.sim.host}:1817", USER="somebody")
        cls.config = (f'BEAM_TV=living\nBEAM_TV_living="lg {cls.sim.host}"\nBEAM_TV_box="samsung 127.250.250.250"\n'
                      f'BEAM_TV_droid="androidtv 127.250.250.250"\n')
        cls.home.config.write_text(cls.config)
        # The renewal timer's part of systemctl: answers from $HOME/timer-<verb>, and a note of what it was asked to do
        cls.home.script("systemctl", f'''case "$*" in
  "--user is-enabled {TIMER}"|"--user is-active -q {TIMER}"|"--user start {TIMER}"|"--user enable --now {TIMER}")
    case $2 in start|enable) echo "$*" >>"$HOME/timer-acts" ;; esac
    . "$HOME/timer-$2" ;;
  *) exec "{sys.executable}" -I -S "{sh.DESKTOP}" systemctl "$@" ;;
esac''')
        p = cls.home.run("beam", "pair")
        if p.returncode:
            raise AssertionError(f"pairing: {p.returncode} {p.stdout!r} {p.stderr!r}")

    def setUp(self):
        self.sim.reset()
        self.sim.set(devmode_token=TOKEN, app="netflix")
        self.home.reset(self.config)
        (self.home.root / "timer-acts").unlink(missing_ok=True)
        self.timer(is_enabled='echo enabled', is_active='exit 0', start='exit 0', enable='exit 0')
        self.token = self.home.config.parent / "keys" / "living.lg-devmode-token"
        self.token.write_text(TOKEN + "\n")
        self.token.chmod(0o600)
        self.sun = Sunshine(self.cert, self.key, self.sim.host, self.home.sunshine_runs)
        self.addCleanup(self.sun.close)
        self.sun.paired = lambda name: self.state(clients=[name])
        self.sunshine()

    def timer(self, **does):
        for verb, script in does.items():
            (self.home.root / f"timer-{verb.replace('_', '-')}").write_text(script + "\n")

    def timer_acts(self):
        try:
            return (self.home.root / "timer-acts").read_text().splitlines()
        except FileNotFoundError:
            return []

    def sunshine(self, conf="", cert=None, **state):
        """Sunshine's folder: its conf (the stand-in's port), its certificate and its state."""
        (self.home.sunshine_dir / "sunshine.conf").write_text(f"# port = 1\nport = {self.sun.port - 1}\n{conf}")
        (self.home.sunshine_dir / "credentials").mkdir(exist_ok=True)
        shutil.copy(cert or self.cert, self.home.sunshine_dir / "credentials" / "cacert.pem")
        self.state(**{"clients": ["living"], **state})

    def state(self, login=True, clients=()):
        data = {"root": {"uniqueid": sh.UUID, "named_devices": [{"name": c, "cert": "x", "uuid": "u"} for c in clients] or ""}}
        if login:
            data |= {"username": USER, "salt": "s", "password": "HASH"}
        (self.home.sunshine_dir / "sunshine_state.json").write_text(json.dumps(data))

    def lines(self, **instead):
        """setup's lines with everything in place, but for those given ("" for none)."""
        lines = {"linux": "  ✓ linux\n", "hyprland": "  ✓ hyprland\n", "sunshine": "  ✓ sunshine: installed\n",
                 "login": "  ✓ sunshine login: set (Beam asks for it when it pairs, and doesn't keep it)\n",
                 "tv": "  ✓ tv: living (LG webOS)\n",
                 "devmode": "  ✓ developer mode on living: Developer Mode session: 512:00:00 remaining\n",
                 "moonlight": "  ✓ moonlight on the TV: com.limelight.webos\n", "timer": RENEWED,
                 "paired": "  ✓ paired: Sunshine knows the TV as living\n"}
        self.assertLessEqual(set(instead), set(lines))
        return HEAD + "".join({**lines, **instead}.values())

    def typed(self, answers, *args, env=None):
        """beam screen <args> on a terminal, with each question's answer. p.echo: whether the terminal shows
        what's typed once it has ended."""
        echo = self.home.root / "echo"
        p = subprocess.run([sys.executable, ON_A_TERMINAL, "--echo-to", str(echo), json.dumps(answers),
                            *self.home.argv("beam", "screen", *args)],
                           capture_output=True, text=True, env=self.home.full_env(env), timeout=90, cwd=self.home.root, check=False)
        self.assertNotEqual(p.returncode, 97, p.stderr + p.stdout)
        p.echo = echo.read_text()
        return p

    def fed(self, lines, *args, env=None):
        """beam screen <args> with its answers on stdin, a line each."""
        return subprocess.run(self.home.argv("beam", "screen", *args), input="".join(f"{ln}\n" for ln in lines),
                              capture_output=True, text=True, env=self.home.full_env(env), timeout=90, cwd=self.home.root, check=False)


class Checks(SetupCase):
    """Without a terminal nothing is asked, and nothing done."""

    def setup_says(self, code, out, env=None):
        p = self.home.run("beam", "screen", "setup", env=env)
        self.check(p, code, out, "", ["setup"])
        self.assertEqual((self.home.acts(), self.timer_acts(), self.sun.requests), ([], [], []))

    def test_everything_in_place(self):
        self.setup_says(0, self.lines() + ALL_SET)
        p = self.home.run("tv-screen", "setup")   # its own name
        self.check(p, 0, self.lines() + ALL_SET, "", ["setup"])
        self.assertEqual(self.sim.state()["app"], "netflix")

    def test_nothing_installed(self):
        for name in ("sunshine", "hyprctl"):
            (self.home.bin / name).rename(self.home.bin / f"{name}-gone")
            self.addCleanup((self.home.bin / f"{name}-gone").rename, self.home.bin / name)
        p = self.home.run("beam", "screen", "setup")
        out = re.sub(r"(?m)^  ✗ sunshine: not installed  → .+$", "  SUNSHINE", p.stdout)   # (how: by this computer's Linux)
        out = re.sub(r"(?im)^  ✗ hyprland: not installed; extend and mirror both need it  → .*hyprland.*$",
                     "  HYPRLAND", out)
        self.assertEqual((p.returncode, p.stderr), (1, ""))
        self.assertEqual(out, self.lines(hyprland="  HYPRLAND\n", sunshine="  SUNSHINE\n", login="", paired="")
                         + "2 to fix; then run beam screen setup again\n")

    def test_sunshines_login(self):
        self.state(login=False, clients=["living"])
        self.setup_says(1, self.lines(login="  ✗ sunshine login: none yet; Sunshine needs one to pair  → beam screen pair offers to "
                                      "make one (or open https://localhost:47990 while the screen is on)\n")
                        + "1 to fix; then run beam screen setup again\n")
        creds = self.home.sunshine_dir / "mine.json"   # sunshine.conf may keep it elsewhere
        self.sunshine("credentials_file = mine.json\n", login=False)
        creds.write_text('{"username": "eve", "password": "HASH"}')
        self.setup_says(0, self.lines() + ALL_SET)
        creds.write_text("{not json")
        self.setup_says(0, self.lines(login=f"  ! sunshine login: can't read {creds}\n") + ALL_SET)

    def test_who_is_paired(self):
        path = self.home.sunshine_dir / "sunshine_state.json"
        self.state(clients=["Steam Deck", "phone"])
        self.setup_says(0, self.lines(paired="  ✓ paired: Sunshine knows Steam Deck, phone (if the TV isn't one of them: beam "
                                      "screen pair)\n") + ALL_SET)
        self.state(clients=[])
        self.setup_says(1, self.lines(paired="  ✗ paired: Moonlight on the TV isn't paired with Sunshine yet  → beam screen pair\n")
                        + "1 to fix; then run beam screen setup again\n")
        # an older Sunshine's
        path.write_text(json.dumps({"username": "eve", "root": {"devices": [{"uniqueid": "0", "certs": ["a", "b"]}]}}))
        self.setup_says(0, self.lines(paired="  ✓ paired: Sunshine knows unnamed, unnamed (if the TV isn't one of them: beam "
                                      "screen pair)\n") + ALL_SET)
        for text in ("{not json", "null", '["not", "an", "object"]'):
            path.write_text(text)
            self.setup_says(0, self.lines(login=f"  ! sunshine login: can't read {path}\n",
                                          paired=f"  ! paired: can't read {path}  → beam screen pair\n") + ALL_SET)

    def test_moonlight(self):
        self.sim.set(power="off")
        p = self.home.run("beam", "screen", "setup")
        self.assertEqual((p.returncode, p.stderr), (0, ""))
        self.assertRegex(p.stdout, r"  ! moonlight on the TV: couldn't ask the TV \(lgtv: .+\)  → turn the TV on, then run beam "
                                   r"screen setup again\n")
        self.assertEqual(self.sim.state()["power"], "off")

    def test_an_android_tv(self):
        self.state(clients=["droid"])
        self.setup_says(0, self.lines(tv="  ✓ tv: droid (Android TV)\n", devmode="", timer="",
                                      moonlight="  ! moonlight on the TV: Beam can't see the TV's apps without its network debugging  → "
                                      "install Moonlight Game Streaming from Google Play on the TV; to let Beam check (and open it "
                                      "straight into the stream): beam -t droid tv adb setup\n",
                                      paired="  ✓ paired: Sunshine knows the TV as droid\n") + ALL_SET, env={"BEAM_TV": "droid"})

    def test_a_tv_that_cant(self):
        only = {k: "" for k in ("devmode", "moonlight", "timer", "paired")}
        to_fix = "1 to fix; then run beam screen setup again\n"
        self.setup_says(1, self.lines(tv="  ✗ tv: box is a samsung TV; the wireless screen needs an LG or Android TV  → beam -t <tv> "
                                      "screen setup, for another TV (see: beam tvs)\n", **only) + to_fix, env={"BEAM_TV": "box"})
        self.home.config.write_text("# none yet\n")
        self.setup_says(1, self.lines(tv="  ✗ tv: no TV set up yet  → beam setup\n", **only) + to_fix)

    def test_developer_mode(self):
        self.token.unlink()
        self.timer(is_enabled="echo disabled; exit 1")
        self.setup_says(0, self.lines(devmode="  ! developer mode on living: no Developer Mode token saved, so Beam can't renew the "
                                      "session automatically; when it runs out, the TV removes Moonlight  → beam -t living devmode "
                                      "fetch\n", timer="  ! renewal timer: off; it renews with the Developer Mode token, which isn't "
                                      "saved yet  → beam -t living devmode fetch, then: systemctl --user enable "
                                      f"--now {TIMER}\n") + ALL_SET)

    def test_the_renewal_timer(self):
        enable = f"systemctl --user enable --now {TIMER}"
        off = f"  ! renewal timer: off, {GONE_AFTER}  → {enable}\n"
        self.timer(is_enabled="echo disabled; exit 1")
        self.setup_says(0, self.lines(timer=off) + ALL_SET)
        self.timer(is_enabled="echo masked; exit 1")
        self.setup_says(0, self.lines(timer=f"  ! renewal timer: {TIMER} is masked  → systemctl --user unmask {TIMER} && {enable}\n")
                        + ALL_SET)
        self.timer(is_enabled="echo not-found; exit 4")
        p = self.home.run("beam", "screen", "setup")
        self.assertIn(f"  ! renewal timer: {TIMER} isn't installed, {GONE_AFTER}  → mkdir -p ~/.config/systemd/user && cp ", p.stdout)
        self.assertIn("examples/systemd/lgtv-devmode-renew.* ~/.config/systemd/user/ && systemctl --user daemon-reload && "
                      f"{enable}\n", p.stdout)
        self.timer(is_enabled="echo enabled", is_active="exit 3")
        self.setup_says(0, self.lines(timer="  ! renewal timer: enabled but stopped, so it renews nothing until the next login  → "
                                      f"systemctl --user start {TIMER}\n") + ALL_SET)


class Asks(SetupCase):
    """On a terminal, what it offers is done after a yes."""

    def test_it_asks_for_the_test_alone_when_all_is_there(self):
        p = self.typed([[TRY, "n"]], "setup")
        self.assertEqual((p.returncode, p.stdout), (0, self.lines() + TRY + "n\n" + ALL_SET))
        self.assertEqual(self.home.acts(), [])

    def test_the_test(self):
        p = self.typed([[TRY, "y"], [PRESS, ""]], "setup")
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertIn(EXTENDED, p.stdout)
        self.assertTrue(p.stdout.endswith(f"{PRESS}\n{OFF}  ✓ test: on, then off\n{ALL_SET}"), p.stdout)
        self.assertEqual(self.sim.state()["launches"][0]["id"], "com.limelight.webos")
        self.untouched()

    def test_a_test_that_fails(self):
        self.home.set(run_fails=True)
        p = self.typed([[TRY, "y"]], "setup")
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertNotIn(PRESS, p.stdout)
        self.assertTrue(p.stdout.endswith("  ✗ test: beam screen on failed (see what it said above)  → beam screen on, then: beam "
                                          "screen setup\n1 to fix; then run beam screen setup again\n"), p.stdout)
        self.untouched()

    def test_ctrl_c_in_the_test_turns_it_off(self):
        p = self.typed([[TRY, "y"], [PRESS, "\x03"]], "setup")
        self.assertEqual(p.returncode, 130, p.stdout)
        self.assertIn(OFF, p.stdout)
        self.assertNotIn("all set", p.stdout)
        self.untouched()
        self.assertEqual(self.sim.state()["app"], "netflix")

    def test_a_signal_in_the_test_turns_it_off(self):
        for sig in (signal.SIGTERM, signal.SIGHUP):   # killed, or its terminal is closed
            with self.subTest(sig=sig):
                p = self.typed([[TRY, "y"], [PRESS, {"signal": sig}]], "setup")
                self.assertEqual(p.returncode, 128 + sig, p.stdout)
                self.assertIn(OFF, p.stdout)
                self.untouched()

    def test_ctrl_c_while_it_starts(self):
        self.hold("systemd-run")
        p = self.home.popen("beam", "screen", "pair")
        self.addCleanup(p.kill)
        lg.wait_for((self.home.desktop_dir / "hanging").exists, 60, "Sunshine's start")
        os.killpg(p.pid, signal.SIGINT)
        out, err = p.communicate(timeout=60)
        self.assertEqual(p.returncode, -signal.SIGINT, out + err)
        self.assertNotIn("didn't start", out)
        self.untouched()

    def test_ctrl_c_while_it_checks(self):
        # LG's server takes the Developer Mode question and never answers; Ctrl-C then ends it there, with no
        # line about what failed only because of it (that the timer isn't installed, say)
        held = socket.create_server(("127.0.0.1", 0))
        self.addCleanup(held.close)
        p = self.home.popen("beam", "screen", "setup", env={"LGTV_DEVMODE_URL": f"http://127.0.0.1:{held.getsockname()[1]}"})
        self.addCleanup(p.kill)
        held.settimeout(60)
        asked, _ = held.accept()
        self.addCleanup(asked.close)
        os.killpg(p.pid, signal.SIGINT)
        out, err = p.communicate(timeout=60)
        self.assertEqual((p.returncode, out, err), (-signal.SIGINT, self.lines().split("  ✓ developer mode")[0], "\n"))
        self.assertEqual((self.home.acts(), self.timer_acts(), self.sun.requests), ([], [], []))

    def test_ctrl_c_at_a_question(self):
        p = self.typed([[TRY, "\x03"]], "setup")
        self.assertEqual((p.returncode, self.home.acts()), (130, []), p.stdout)

    def test_the_renewal_timer_is_turned_on(self):
        enable = f"systemctl --user enable --now {TIMER}"
        ask = f"turn on the weekly renewal timer ({enable})? [Y/n] "
        self.timer(is_enabled="echo disabled; exit 1")
        p = self.typed([[ask, ""], [TRY, "n"]], "setup")
        self.assertEqual((p.returncode, self.timer_acts()), (0, [enable.removeprefix("systemctl ")]), p.stdout)
        self.assertIn(f"  ✓ renewal timer: turned on (to turn it off: systemctl --user disable --now {TIMER})\n", p.stdout)
        self.timer(enable="echo 'Failed to connect to bus' >&2; exit 1")
        p = self.typed([[ask, "y"]], "setup")
        self.assertEqual(p.returncode, 1)
        self.assertIn(f"  ✗ renewal timer: couldn't turn it on (Failed to connect to bus)  → {enable}\n", p.stdout)
        (self.home.root / "timer-acts").unlink()
        p = self.typed([[ask, "no"], [TRY, "n"]], "setup")
        self.assertEqual((p.returncode, self.timer_acts()), (0, []))
        self.assertIn(f"  ! renewal timer: off, {GONE_AFTER}  → {enable}\n", p.stdout)

    def test_the_renewal_timer_is_started(self):
        start = f"systemctl --user start {TIMER}"
        ask = f"the renewal timer is enabled but stopped; start it ({start})? [Y/n] "
        self.timer(is_active="exit 3")
        p = self.typed([[ask, "y"], [TRY, "n"]], "setup")
        self.assertEqual((p.returncode, self.timer_acts()), (0, [start.removeprefix("systemctl ")]), p.stdout)
        self.assertIn(f"  ✓ renewal timer: started (to stop it: systemctl --user disable --now {TIMER})\n", p.stdout)
        self.timer(start="echo no; exit 1")
        p = self.typed([[ask, "y"]], "setup")
        self.assertEqual(p.returncode, 1)
        self.assertIn(f"  ✗ renewal timer: couldn't start it (no)  → {start}\n", p.stdout)

    def test_it_pairs(self):
        self.state(login=False)
        self.sun.login = None
        p = self.typed([[PAIR_NOW, "y"], ["make one now? [Y/n] ", "y"], ["  username [somebody]: ", USER], ["  password: ", PASSWORD],
                        ["  the same again: ", PASSWORD], ["type the PIN shown on the TV: ", PIN], [TRY, "n"]], "setup")
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertIn("  ✓ paired: just now\n  ✓ sunshine login: made just now\n", p.stdout)
        self.assertTrue(p.stdout.endswith(ALL_SET))
        self.assertNotIn(PASSWORD, p.stdout)
        self.assertEqual(self.sun.login, (USER, PASSWORD))

    def test_a_pairing_that_fails_is_still_to_do(self):
        self.state()
        self.sunshine(cert=self.other_cert, clients=[])
        p = self.typed([[PAIR_NOW, "y"]], "setup")
        self.assertEqual((p.returncode, self.sun.requests), (1, []), p.stdout)
        self.assertIn("beam screen pair: what answers on port ", p.stdout)
        self.assertTrue(p.stdout.endswith("\n1 to fix; then run beam screen setup again\n"))

    def test_it_doesnt_pair_before_the_rest_is_there(self):
        self.state()
        (self.home.bin / "hyprctl").rename(self.home.bin / "hyprctl-gone")
        self.addCleanup((self.home.bin / "hyprctl-gone").rename, self.home.bin / "hyprctl")
        p = self.typed([], "setup")
        self.assertEqual(p.returncode, 1)
        self.assertIn("  → beam screen pair\n    (pair once the steps above are done)\n2 to fix", p.stdout)


OPENING = "opening Moonlight on the TV (beam screen on)...\n"
SIGN_IN = "Sunshine's login (the one for https://localhost:47990; Beam doesn't keep it):\n"
PICK = f"On the TV, in Moonlight, pick this computer ({HOST}); Moonlight shows a PIN.\n"
PAIRED = ("paired: Sunshine knows the TV as living. On the TV, pick Desktop to start;\n"
          "from now on, beam screen on opens Moonlight straight into the stream.\n")
WRONG = ("Sunshine didn't take it: the PIN was wrong, or Moonlight stopped waiting. In Moonlight on the TV, pick this "
         "computer again for a new PIN.\n")
AUTH = "Basic " + base64.b64encode(f"{USER}:{PASSWORD}".encode()).decode()


# Where the runner and the tests keep temporary files, whose random names may hold the PIN's digits
# (CI's bash ran .../_temp/ae7294bf-....sh, and contract-twice failed on it)
TEMPS = tuple(t.encode() for t in (os.environ.get("RUNNER_TEMP"), tempfile.gettempdir()) if t)


def on_a_command_line(cmdline, secret, temps=TEMPS):
    """Whether secret is in a process's arguments, leaving out the paths of temporary files; not the
    tests' own terminal's."""
    if b"on_a_terminal.py" in cmdline:
        return False
    for t in temps:
        cmdline = re.sub(re.escape(t.rstrip(b"/")) + rb"/[^\0]*", b"", cmdline)
    return secret.encode() in cmdline


class OnACommandLine(unittest.TestCase):
    def test_anywhere_but_in_a_temporary_files_path(self):
        runner = b"/home/runner/work/_temp"   # GitHub's RUNNER_TEMP
        for cmdline, secret, on in (
                (b"beam\0screen\0pair\0" + PIN.encode() + b"\0", PIN, True),
                (b"curl\0-d\0pin=" + PIN.encode() + b"&x=1\0", PIN, True),
                (b"tool\0-p" + PIN.encode() + b"\0", PIN, True),
                (b"tool\0PIN" + PIN.encode() + b"\0", PIN, True),
                (b"curl\0https://x/?pin%3D" + PIN.encode() + b"\0", PIN, True),
                (b"curl\0https://x/?pin%3d" + PIN.encode() + b"\0", PIN, True),
                (b"x\0" + runner + b"/pin=" + PIN.encode() + b"\0" + PIN.encode() + b"\0", PIN, True),
                (b"curl\0-u\0" + f"{USER}:{PASSWORD}".encode() + b"\0", PASSWORD, True),
                # the password and the login are looked for anywhere: no random name holds them
                (b"x\0ab" + PASSWORD.encode() + b"cd\0", PASSWORD, True),
                (b"x\0" + AUTH.encode().removeprefix(b"Basic ") + b"\0", AUTH.removeprefix("Basic "), True),
                # a runner's random path with the PIN's digits in it (CI, 2026-12-15)
                (b"/usr/bin/bash\0-e\0" + runner + b"/ae" + PIN.encode() + b"bf-f6ec-4fde.sh\0", PIN, False),
                (b"cat\0" + tempfile.gettempdir().encode() + b"/beam-contract-x" + PIN.encode() + b"y/z\0", PIN, False),
                (b"python3\0on_a_terminal.py\0" + PIN.encode() + b"\0", PIN, False)):
            with self.subTest(cmdline=cmdline):
                self.assertIs(on_a_command_line(cmdline, secret, temps=(runner, tempfile.gettempdir().encode())), on)


class Pairs(SetupCase):
    def setUp(self):
        super().setUp()
        self.state()

    def pair(self, *lines, code=0, env=None):
        """beam screen pair with these lines on stdin: what it said from the screen being on. No secret is ever in
        what it prints, the log, or a command line."""
        p = self.fed(lines, "pair", env=env)
        self.assertEqual(p.returncode, code, p.stdout + p.stderr)
        log = harness.said((self.home.root / "state" / "beam" / "beam.log").read_text())
        for secret in (PASSWORD, PIN, AUTH):
            self.assertNotIn(secret, (p.stdout + p.stderr).replace(HOST, ""))
            self.assertNotIn(secret, log.replace(HOST, ""))
            # the tests' own terminal has the answers on its command line, this run's or another's
            self.assertFalse([c for c in self.sun.cmdlines if on_a_command_line(c, secret)])
        before, on, rest = p.stdout.partition(EXTENDED)
        self.assertEqual((before, on), (OPENING, EXTENDED), p.stdout + p.stderr)
        p.stdout = rest.split("\n", 1)[1] if rest.startswith("Moonlight opened") else rest
        return p

    def test_pairs(self):
        p = self.pair(USER, PASSWORD, PIN)
        self.assertEqual((p.stdout, p.stderr), (SIGN_IN + "  username: \n  password: \n" + PICK
                                                + "type the PIN shown on the TV: \n" + PAIRED, ""))
        self.assertEqual(self.sun.pins(), [("POST", "/api/pin", AUTH, {"pin": PIN, "name": "living", "pairing_id": TV_PAIRING})])
        self.assertTrue(self.home.sunshine_runs())

    def test_on_a_terminal_the_password_isnt_shown(self):
        p = self.typed([["  username: ", USER], ["  password: ", PASSWORD], ["type the PIN shown on the TV: ", PIN]], "pair")
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertIn(f"  username: {USER}\n  password: \n", p.stdout)
        self.assertNotIn(PASSWORD, p.stdout)
        self.assertIn(f"type the PIN shown on the TV: {PIN}\n", p.stdout)   # what's typed shows again
        self.assertTrue(p.stdout.endswith(PAIRED))
        self.assertEqual(p.echo, "on")

    def test_a_signal_at_the_password_puts_the_terminal_back(self):
        for answer, code in (("\x03", 130), ({"signal": signal.SIGTERM}, 128 + signal.SIGTERM)):
            with self.subTest(answer=answer):
                p = self.typed([["  username: ", USER], ["  password: ", answer]], "pair")
                self.assertEqual((p.returncode, p.echo), (code, "on"), p.stdout)
                self.assertEqual(self.sun.pins(), [])

    def test_an_older_sunshine(self):
        self.sun.lists, self.sun.boost = False, True   # no list of what waits, and "true" for true
        p = self.pair(USER, PASSWORD, "1111", PIN)
        self.assertIn(WRONG + "type the PIN shown on the TV: \n" + PAIRED, p.stdout)
        self.assertEqual([r[3] for r in self.sun.pins()], [{"pin": x, "name": "living"} for x in ("1111", PIN)])

    def test_sunshine_takes_its_time_with_the_pin(self):
        self.sun.slow = 12   # it answers once Moonlight has finished: longer than any other call may take
        p = self.pair(USER, PASSWORD, PIN)
        self.assertTrue(p.stdout.endswith(PAIRED), p.stdout + p.stderr)

    def test_sunshines_certificate_where_its_conf_says(self):
        mine = self.home.sunshine_dir / "mine"
        mine.mkdir(exist_ok=True)
        shutil.copy(self.cert, mine / "cert.pem")
        self.sunshine("cert = mine/cert.pem\n", cert=self.other_cert)   # the usual file is another's
        p = self.pair(USER, PASSWORD, PIN)
        self.assertTrue(p.stdout.endswith(PAIRED), p.stdout + p.stderr)

    def test_a_log_line_whose_pid_holds_the_pin(self):
        # How contract-go failed on #290: a line from process 87294, the PIN being 7294
        log = self.home.root / "state" / "beam" / "beam.log"
        log.parent.mkdir(parents=True, exist_ok=True)
        with log.open("a") as f:
            f.write(f"2026-12-15T11:22:12.510+0300 beam INFO [8{PIN}] screen on: exit 0 in 6.54s\n")
        p = self.pair(USER, PASSWORD, PIN)
        self.assertTrue(p.stdout.endswith(PAIRED), p.stdout + p.stderr)

    def test_it_waits_for_sunshine(self):
        self.sun.late = 8   # its web API answers a while after it has started (after beam screen on is done)
        p = self.pair(USER, PASSWORD, PIN)
        self.assertTrue(p.stdout.endswith(PAIRED), p.stdout + p.stderr)

    def test_a_pin_that_isnt_one_is_asked_for_again(self):
        p = self.pair(USER, PASSWORD, "12", "abcd", "١٢٣٤", PIN)
        self.assertEqual(p.stdout.count("the PIN is the 4 digits Moonlight shows on the TV\n"), 3)
        self.assertEqual(len(self.sun.pins()), 1)

    def test_a_wrong_pin(self):
        p = self.pair(USER, PASSWORD, "1111", "2222", "3333", code=1)
        self.assertEqual((p.stdout.count(WRONG), len(self.sun.pins()), p.stderr), (2, 3, ""))
        self.assertTrue(p.stdout.endswith("not paired; run beam screen pair to try again\n"))

    def test_a_wrong_login(self):
        p = self.pair(USER, "nope", USER, PASSWORD, PIN)
        self.assertEqual(p.stdout.count("Sunshine turned those down; try again\n"), 1)
        p = self.pair(*[USER, "nope"] * 3, code=1)
        self.assertEqual(p.stderr, "beam screen pair: Sunshine turned down that username and password. Forgot them? Stop Sunshine "
                                   "(beam screen off), then: sunshine --creds <username> <password>\n")

    def test_nothing_waiting(self):
        self.sun.pending = []
        p = self.pair(USER, PASSWORD, PIN, PIN, PIN, code=1)
        self.assertEqual(p.stdout.count("Sunshine has no pairing waiting: in Moonlight on the TV, pick this computer, then type the "
                                        "PIN it shows\n"), 3)
        self.assertEqual(self.sun.pins(), [])

    def test_which_is_the_tv(self):
        other = {"id": "f" * 32, "name": "", "address": "192.0.2.99"}
        self.sun.pending.insert(0, other)   # the one at the TV's address
        self.pair(USER, PASSWORD, PIN)
        self.assertEqual(self.sun.pins()[0][3]["pairing_id"], TV_PAIRING)
        self.sun.pending = [other, {"id": TV_PAIRING, "name": "den", "address": "192.0.2.98"}]   # or the one that's picked
        p = self.pair(USER, PASSWORD, PIN, "3", "x", "2")
        self.assertIn("  1) Moonlight at 192.0.2.99\n  2) den at 192.0.2.98\n" + "which is the TV? [1-2] \n" * 3, p.stdout)
        self.assertEqual(self.sun.pins()[1][3]["pairing_id"], TV_PAIRING)

    def test_a_new_login(self):
        # (made only on a terminal, where there's a yes: Asks.test_it_pairs)
        self.sun.login = None
        p = self.pair(code=1)
        self.assertEqual(p.stderr, "beam screen pair: Sunshine has no login yet: open https://localhost:47990 to make one, then: "
                                   "beam screen pair\n")
        self.assertFalse([r for r in self.sun.requests if r[1] == "/api/password"])
        ask = ["make one now? [Y/n] ", "y"], ["  username [somebody]: ", ""]
        p = self.typed([*ask, ["  password: ", ""], ["  password: ", "a"], ["  the same again: ", "b"],
                        ["  password: ", PASSWORD], ["  the same again: ", PASSWORD], ["type the PIN shown on the TV: ", PIN]], "pair")
        self.assertEqual(p.returncode, 0, p.stdout)
        self.assertIn("the password can't be empty\n", p.stdout)
        self.assertIn("those don't match; again\n", p.stdout)
        self.assertIn("made Sunshine's login\n", p.stdout)
        self.assertEqual([r for r in self.sun.requests if r[1] == "/api/password"], [("POST", "/api/password", None, {
            "newUsername": "somebody", "newPassword": PASSWORD, "confirmNewPassword": PASSWORD})])

    def test_something_else_on_the_port_is_sent_nothing(self):
        pem = self.home.sunshine_dir / "credentials" / "cacert.pem"
        self.sunshine(cert=self.other_cert, clients=[])
        p = self.pair(USER, PASSWORD, PIN, code=1)
        self.assertEqual(p.stderr, f"beam screen pair: what answers on port {self.sun.port} isn't this Sunshine (its certificate isn't "
                                   f"{pem}), so Beam sends it nothing\n")
        pem.unlink()
        p = self.pair(USER, PASSWORD, PIN, code=1)
        self.assertEqual(p.stderr, f"beam screen pair: can't read Sunshine's certificate ({pem}), to check it's Sunshine answering on "
                                   f"port {self.sun.port}; is Sunshine set up with another config folder?\n")
        self.assertEqual(self.sun.requests, [])

    def test_what_sunshine_says_is_shown_and_not_logged(self):
        self.sun.says["/api/clients/list"] = (500, {"error": "Bad refusal of hunter2"}, ())
        p = self.pair(code=1)
        self.assertEqual(p.stderr, "beam screen pair: Sunshine answered 500: Bad refusal of hunter2\n")
        self.sun.garbage = b"hunter2\r\n\r\n"
        p = self.pair(code=1)
        self.assertRegex(p.stderr, rf"\Abeam screen pair: couldn't talk to Sunshine on port {self.sun.port}: .*hunter2.*\n+\Z")
        log = (self.home.root / "state" / "beam" / "beam.log").read_text()
        self.assertNotIn("hunter2", log)
        self.assertIn("Sunshine answered 500", log)
        self.assertIn(f"couldn't talk to Sunshine on port {self.sun.port}", log)
        self.sun.garbage = b""
        self.sun.says["/api/clients/list"] = (403, {}, ())
        p = self.pair(code=1)
        self.assertEqual(p.stderr, "beam screen pair: Sunshine refused this computer's own address (see origin_web_ui_allowed in "
                                   "sunshine.conf)\n")

    def test_it_stays_on_this_computer(self):
        # a redirect isn't followed, with the login or without
        self.sun.says["/api/clients/list"] = (302, {}, [("Location", f"http://{self.sim.host}:1817/_sim/state")])
        p = self.pair(code=1)
        self.assertEqual(p.stderr, "beam screen pair: Sunshine answered 302\n")
        self.assertEqual([r[1] for r in self.sun.requests], ["/api/clients/list"])

    def test_the_end_of_its_answers(self):
        p = self.pair(USER, PASSWORD, code=130)
        self.assertTrue(p.stdout.endswith("type the PIN shown on the TV: "))
        self.assertEqual((p.stderr, self.sun.pins()), ("\n", []))

    def test_a_screen_that_doesnt_start(self):
        self.home.set(run_fails=True)
        p = self.fed([USER, PASSWORD, PIN], "pair")
        self.assertEqual((p.returncode, self.sun.requests), (1, []))
        self.assertTrue(p.stdout.endswith("beam screen pair: beam screen on didn't start; see what it said above\n"), p.stdout)

    def test_a_tv_that_cant(self):
        p = self.fed([], "pair", env={"BEAM_TV": "box"})
        self.assertEqual((p.returncode, p.stdout, p.stderr, self.home.acts()), (
            1, "", "beam screen: box is a samsung TV; the wireless screen needs an LG or Android TV (pick one: beam -t <tv> screen "
                   "pair)\n", []))
        self.home.config.write_text("# none yet\n")
        p = self.fed([], "pair")
        self.assertEqual((p.returncode, p.stdout, p.stderr), (1, "", "beam screen: no TV set up yet; run: beam setup\n"))


if __name__ == "__main__":
    unittest.main()
