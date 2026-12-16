"""What the wireless screen's Python contract tests (test_screen_tv.py, test_screen_setup.py)
share: a scratch home with beam and tv-screen installed in it, on a pretend desktop. The
desktop's half is in Go now (core/internal/contract/screen, with core/internal/contract/desktop,
this file's Go counterpart).

beam-core does it (core/internal/screen). The tests run it as its users do, `beam screen ...`
and `tv-screen ...`, and check what it prints, its exit code, the files it leaves and what
became of the desktop:

  BEAM_IMPL=go                    beam screen is the Go beam's, in its own process
  BEAM_IMPL=python (the default)  with BEAM_NO_CORE=1: the bash beam runs tv-screen, which runs
                                  beam-core tv-screen, the one way there is

It was a bash script until 0.7, which tests/fixtures/screen/tv-screen-0.7.bash keeps: a screen
either one started, the other must be able to stop (TestOldAndNew_*, in contract/screen).

SAFETY. The computer this runs on may be someone's desktop, and beam screen changes one: it
adds monitors, moves the sound and stops services. So a home here has nothing of the real one:

- its PATH is one folder: links to the few plain tools below (TOOLS), and stand-ins for the
  programs that act on a desktop (tests/stubs/desktop.py), one pretend machine between them;
- the variables that lead to a session (HYPRLAND_INSTANCE_SIGNATURE, WAYLAND_DISPLAY,
  XDG_RUNTIME_DIR, the D-Bus addresses, PipeWire's and PulseAudio's) name things in the
  scratch home, and nothing else of this process's environment is passed on;
- sealed() checks all that before every single run and refuses to run if it doesn't hold.
  test_screen_sealed.py checks sealed() itself, and with decoys that a run reaches nothing
  outside; every other test class needs those to have passed first (ScreenTestCase). The Go
  suites' TestSealed_* do the same for the Go harness.

The waits between looks are a tenth of their length (BEAM_TEST_SCREEN_PACE; for the old bash
script, the home's `sleep`).
"""
import contextlib
import fcntl
import json
import os
import pathlib
import re
import shutil
import signal
import socket
import subprocess
import sys
import threading
import unittest

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[1]
DESKTOP = ROOT / "tests" / "stubs" / "desktop.py"
sys.path[:0] = [str(HERE), str(DESKTOP.parent)]
import desktop  # noqa: E402
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402

GO = harness.IMPL == "go"
OLD = ROOT / "tests" / "fixtures" / "screen" / "tv-screen-0.7.bash"
LINUX = sys.platform.startswith("linux")
# The plain tools beam and tv-screen use: they read and write files and text, no more
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "tail", "mktemp", "cat", "rm", "cp", "cmp", "comm", "readlink",
         "dirname", "tr", "grep", "ls", "mkdir", "chmod", "stat", "find", "sort", "column", "awk", "timeout")
# The programs that act on a desktop: here, tests/stubs/desktop.py
STAND_INS = ("hyprctl", "systemctl", "systemd-run", "sunshine", "pactl", "ss", "xdg-open")
# What must never be found on a home's PATH, unless it's a stand-in
DANGEROUS = (*STAND_INS, "hyprland", "Hyprland", "hyprmoncfg", "hyprlock", "wlr-randr", "swaymsg", "notify-send", "dbus-send",
             "busctl", "gdbus", "loginctl", "journalctl", "pw-cli", "pw-link", "pw-metadata", "pipewire", "wpctl", "pacmd",
             "pulseaudio", "moonlight", "omarchy-shell", "sudo", "pkexec", "ufw", "ip", "curl", "adb")
# A TV beam can't wake or open Moonlight on (tv-screen leaves it alone): the desktop's half only.
# 127.250.250.250 is this computer, and nothing answers there.
OTHER_TV = 'BEAM_TV=desk\nBEAM_TV_desk="samsung 127.250.250.250"\n'
HOST = socket.gethostname().split(".")[0]
UUID = "8D2F5E6A-1B2C-4D3E-9F00-112233445566"
APP_ID = 958645192      # what Sunshine calls an app named "Desktop" with no image: the CRC32 of its name, signed, without the sign


class NotSealed(AssertionError):
    pass


def sealed(env, root):
    """Raises NotSealed unless a run with this environment can reach only what's in root."""
    root = os.path.realpath(root)

    def inside(path):
        return bool(path) and (os.path.realpath(path) + os.sep).startswith(root + os.sep)

    folders = env.get("PATH", "").split(os.pathsep)
    for d in folders:
        if not d or not inside(d):
            raise NotSealed(f"PATH has {d or 'the current folder'!r}, outside the scratch home")
    for name in DANGEROUS:
        found = shutil.which(name, path=env["PATH"])
        if found and not inside(found):   # a stand-in is a file of the home's own, not a link out
            raise NotSealed(f"{name} on PATH is the real one ({os.path.realpath(found)})")
    for name in ("HOME", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME",
                 "SCREEN_DESKTOP"):
        if name not in env or not inside(env[name]):   # (without XDG_RUNTIME_DIR, it would be the real /tmp)
            raise NotSealed(f"{name} is {env.get(name)!r}, outside the scratch home")
    for name in ("DBUS_SESSION_BUS_ADDRESS", "DBUS_SYSTEM_BUS_ADDRESS"):
        kind, _, path = env.get(name, "").partition("=")
        # (one address, spelled plainly: D-Bus takes a list, split at ";", and %xx in a path)
        if kind != "unix:path" or any(c in path for c in ";,%") or not inside(path):
            raise NotSealed(f"{name} is {env.get(name)!r}: unset or elsewhere, it may lead to the real one")
    for name in ("PIPEWIRE_RUNTIME_DIR", "PULSE_RUNTIME_PATH"):
        if not inside(env.get(name, "")):
            raise NotSealed(f"{name} is {env.get(name)!r}, outside the scratch home")
    for name, value in env.items():
        if name in ("WAYLAND_DISPLAY", "DISPLAY", "PULSE_SERVER", "PIPEWIRE_REMOTE", "SWAYSOCK", "WAYLAND_SOCKET",
                    "BASH_ENV", "ENV"):   # (the last two: files a shell runs before the script)
            raise NotSealed(f"{name}={value} is passed on")
        if name == "HYPRLAND_INSTANCE_SIGNATURE" and not value.startswith("sim-"):
            raise NotSealed(f"HYPRLAND_INSTANCE_SIGNATURE={value} isn't a stand-in's")


def unix_socket(test, path):
    """A socket at path until the test ends, however long the path is (an address holds 107 bytes)."""
    s = socket.socket(socket.AF_UNIX)
    test.addCleanup(s.close)
    folder = os.open(path.parent, os.O_RDONLY)
    try:
        s.bind(f"/proc/self/fd/{folder}/{path.name}")
    finally:
        os.close(folder)
    return s


class ScreenHome(harness.Home):
    """A scratch HOME with beam and tv-screen installed in it, and beam-core beside them, on a
    pretend desktop with one monitor and no TV that Beam can wake."""

    def __init__(self):
        super().__init__()
        self.run_dir = self.root / "run"
        self.run_dir.mkdir(mode=0o700)
        self.runtime = self.run_dir / "tv-screen"
        self.sunshine_dir = self.config.parents[1] / "sunshine"
        self.sunshine_dir.mkdir()
        install = self.root.resolve() / "install"   # as readlink -f sees it
        (install / "bin").mkdir(parents=True)
        (install / "share").mkdir()
        (install / "share" / "beam").symlink_to(harness.SHARE)
        for name in ("beam", "tv-screen"):
            shutil.copy2(ROOT / ".local" / "bin" / name, install / "bin" / name)
            (self.bin / name).symlink_to(install / "bin" / name)
        self.core_log = self.root / "beam-core-runs"
        harness.core_shim(install / "bin" / "beam-core", self.core_log)
        old = install / "bin" / "tv-screen-old"   # by bash's own path: a Nix build has no /usr/bin/env
        old.write_text(OLD.read_text().replace("#!/usr/bin/env bash", f"#!{shutil.which('bash')}", 1))
        old.chmod(0o755)
        (self.bin / "tv-screen-old").symlink_to(old)
        missing = []
        for tool in ("python3", *TOOLS):
            found = sys.executable if tool == "python3" else shutil.which(tool)
            if found:
                (self.bin / tool).symlink_to(found)
            elif LINUX and tool != "column":   # beam's, for lists; the Nix build hasn't got it
                missing.append(tool)
        if missing:
            lg.skip_or_fail(f"beam screen needs {', '.join(missing)}")
        for name in STAND_INS:
            self.script(name, f'exec "{sys.executable}" -I -S "{DESKTOP}" {name} "$@"')
        self.script("hostname", f'echo "{HOST}"')
        # A tenth of each wait (the script's own are 0.1 to 2 seconds)
        self.script("sleep", f'case $1 in 2) s=.2 ;; 1) s=.1 ;; 0.6) s=.06 ;; 0.5) s=.05 ;; 0.35) s=.035 ;; '
                             f'0.25) s=.025 ;; 0.1) s=.01 ;; *) s=$1 ;; esac\nexec "{shutil.which("sleep")}" $s')
        self.desktop_dir = self.root / "desktop"
        self.desktop_dir.mkdir()
        gone = self.root / "nothing-here"
        self.env.update(PATH=str(self.bin), LANG="C.UTF-8", XDG_RUNTIME_DIR=str(self.run_dir),
                        SCREEN_DESKTOP=str(self.desktop_dir), BEAM_TEST_SCREEN_PACE="0.1",
                        HYPRLAND_INSTANCE_SIGNATURE="sim-1",
                        DBUS_SESSION_BUS_ADDRESS=f"unix:path={gone}/bus", DBUS_SYSTEM_BUS_ADDRESS=f"unix:path={gone}/system",
                        PIPEWIRE_RUNTIME_DIR=f"{gone}/pipewire", PULSE_RUNTIME_PATH=f"{gone}/pulse")
        for name in ("http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY"):
            self.env[name] = lg.DEAD_PROXY   # nothing here uses the internet, even by mistake
        self.reset()

    def script(self, name, text):
        path = self.bin / name
        path.unlink(missing_ok=True)
        path.write_text(f"#!/bin/sh\n{text}\n")
        path.chmod(0o755)

    def reset(self, config=OTHER_TV):
        """A desktop as it was before any screen command, and no file of beam's."""
        for d in (self.desktop_dir, self.runtime, self.sunshine_dir, self.root / "state",
                  self.config.parents[1] / "hyprmoncfg"):
            shutil.rmtree(d, ignore_errors=True)
        self.desktop_dir.mkdir()
        self.sunshine_dir.mkdir()
        self.config.write_text(config)
        self.set(**desktop.STATE)

    # ---------- the desktop ----------

    def state(self):
        return json.loads((self.desktop_dir / "state.json").read_text())

    def set(self, **changes):
        unknown = set(changes) - set(desktop.STATE)
        if unknown:
            raise KeyError(f"not in the desktop's state: {unknown}")
        with self.locked():
            old = self.state() if (self.desktop_dir / "state.json").exists() else {}
            self.save({**old, **changes})

    def save(self, st):
        """In one step, as the stand-ins do: state() may read it at any moment."""
        tmp = self.desktop_dir / "state.tmp"
        tmp.write_text(json.dumps(st))
        tmp.replace(self.desktop_dir / "state.json")

    @contextlib.contextmanager
    def locked(self):
        """No stand-in runs meanwhile."""
        with open(self.desktop_dir / "lock", "w", encoding="utf-8") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            yield

    def lines(self, log):
        try:
            return [" ".join(json.loads(line)) for line in (self.desktop_dir / log).read_text().splitlines()]
        except FileNotFoundError:
            return []

    def acts(self):
        """What was changed on the desktop since the last look, in order (the runs that changed nothing left out)."""
        out = self.lines("acts")
        (self.desktop_dir / "acts").unlink(missing_ok=True)
        return out

    def monitors(self):
        return {m["name"]: f"{m['width']}x{m['height']}" for m in self.state()["monitors"]}

    def sunshine_runs(self):
        return bool(self.state()["units"].get(desktop.UNIT))

    def connect(self, connected=True):
        """Moonlight connects to Sunshine (or leaves it): Sunshine's log says so, and with the
        sound streamed, Sunshine makes a sink of its own the default."""
        sink = "sink-sunshine-stereo"
        with self.locked():
            st = self.state()
            if not st["units"].get(desktop.UNIT):
                return
            if connected and "stream_audio = enabled" in st["run"]["text"]:
                if sink not in st["sinks"]:
                    st["sinks"].append(sink)
                    st["modules"]["536870914"] = sink
                st["default_sink"] = sink
                self.save(st)
            with open(self.log(st), "a", encoding="utf-8") as f:
                f.write(f"[2026-12-13 10:00:00.000]: Info: CLIENT {'CONNECTED' if connected else 'DISCONNECTED'}\n")

    def log(self, st):
        """The log of the Sunshine that was last started: its conf says where."""
        return pathlib.Path(re.search(r"^log_path = (.*)$", (st["run"] or {}).get("text", "log_path = /nowhere"), re.M)[1])

    def connected(self):
        """Whether Sunshine's log says Moonlight is connected."""
        try:
            said = [ln for ln in self.log(self.state()).read_text().splitlines() if "CLIENT" in ln]
        except FileNotFoundError:
            return False
        return bool(said) and said[-1].endswith(" CONNECTED")

    def files(self):
        """The runtime folder's files: name: what's in it."""
        return {p.name: p.read_text() for p in self.runtime.iterdir()} if self.runtime.is_dir() else {}

    def conf(self):
        """The settings Sunshine was last started with, comments left out."""
        lines = [ln for ln in self.state()["run"]["text"].splitlines() if not ln.startswith("#")]
        return dict(ln.split(" = ", 1) for ln in lines)

    # ---------- running ----------

    def argv(self, name, *args):
        """beam or tv-screen <args>."""
        return [str(self.bin / name), *map(str, args)]

    def full_env(self, env=None):
        """The environment, checked: env's None takes a variable out."""
        full = {k: v for k, v in {**self.env, **(env or {})}.items() if v is not None}
        if not GO:
            full["BEAM_NO_CORE"] = "1"
        sealed(full, self.root)
        return full

    def run(self, name, *args, env=None, timeout=90, **kw):
        p = subprocess.run(self.argv(name, *args), capture_output=True, env=self.full_env(env), timeout=timeout,
                           cwd=self.root, check=False, stdin=subprocess.DEVNULL, text=True, **kw)
        return p

    def popen(self, name, *args, env=None, **kw):
        """Started in a process group of its own (as a terminal's command is), which goes when
        the test run does."""
        p = subprocess.Popen(self.argv(name, *args), env=self.full_env(env), cwd=self.root, stdin=subprocess.DEVNULL,
                             stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, start_new_session=True, **kw)
        harness.reap_on_exit(p)
        return p


_sealed = None   # did the safety tests pass: None, not run yet


def prove_sealed():
    """Runs test_screen_sealed.py's tests, once: no other test runs a screen command before
    they've passed, whatever order the tests are in."""
    global _sealed
    if _sealed is None:
        import test_screen_sealed
        result = unittest.TestResult()
        unittest.defaultTestLoader.loadTestsFromTestCase(test_screen_sealed.Sealed).run(result)
        bad = result.errors + result.failures
        _sealed = bad[0][1] if bad else ""
    if _sealed:
        raise NotSealed(f"the safety tests failed, so no screen command is run:\n{_sealed}")


class ScreenTestCase(unittest.TestCase):
    """One scratch home per class, its desktop as new before each test."""

    maxDiff = None

    @classmethod
    def ready(cls):
        """Skips what can't run here; before anything else, the safety tests."""
        if not LINUX:
            raise unittest.SkipTest("the wireless screen is Linux only")
        prove_sealed()

    @classmethod
    def setUpClass(cls):
        cls.ready()
        cls.home = ScreenHome()
        cls.addClassCleanup(cls.home.cleanup)

    def setUp(self):
        self.home.reset()

    def screen(self, *args, name="tv-screen", **kw):
        """tv-screen <args>; name "beam": beam screen <args>."""
        return self.home.run(name, *(["screen"] if name == "beam" else []), *args, **kw)

    def check(self, p, code, out, err, args):
        what = f"screen {' '.join(map(str, args))}"
        self.assertEqual((p.returncode, p.stderr), (code, err), f"{what}: {p.stdout!r}")
        self.assertEqual(p.stdout, out, what)
        return p

    def ok(self, *args, out="", err="", **kw):
        """tv-screen <args> exits 0 and prints exactly out and err."""
        return self.check(self.screen(*args, **kw), 0, out, err, args)

    def in_its_turn(self, err):
        """err without the line of a command that waited for another for over two seconds: on a busy computer a
        shorter wait becomes one, and that's right to say (once: a second one stays)."""
        return err.replace(WAITS, "", 1)

    def fails(self, *args, err, out="", code=1, **kw):
        """tv-screen <args> exits code (1), prints exactly out and says exactly err."""
        return self.check(self.screen(*args, **kw), code, out, err, args)

    def status(self, line, **json_status):
        """tv-screen status prints line, and --json these values (the rest as when it's off)."""
        self.ok("status", out=line + "\n")
        want = {"active": False, "mode": "", "layout": "", "output": "", "sunshine": False, "streaming": False,
                "audio": "tv", **json_status}
        self.ok("status", "--json", out=json.dumps(want, indent=2) + "\n")

    def untouched(self, **but):
        """The desktop is as reset() left it, but for these parts of its state."""
        got = self.home.state()
        want = {**desktop.STATE, **but}
        for part in ("monitors", "units", "sinks", "default_sink", "streams", "modules"):
            self.assertEqual(got[part], want[part], part)

    def hold(self, call, when="after", seconds=20):
        """The next run of the desktop's that starts with call stays there."""
        (self.home.desktop_dir / "hanging").unlink(missing_ok=True)
        self.home.set(hang=[call, when, seconds])

    def interrupt(self, sig, *args, name="tv-screen", **kw):
        """Starts tv-screen <args>, waits until it's where hold() said, and sends the signal to
        its process group, as a terminal's Ctrl-C does (SIGKILL: what it runs ends with it).
        What it printed, and its exit code as a shell says it: 143 after a SIGTERM, whether it
        exits so or the signal ends it."""
        p = self.home.popen(name, *(["screen"] if name == "beam" else []), *args, **kw)
        try:
            lg.wait_for(lambda: (self.home.desktop_dir / "hanging").exists() or p.poll() is not None, 60,
                        "the desktop's part")
            self.assertIsNone(p.poll(), "it ended before it got there")
            os.killpg(p.pid, sig)
            out, err = p.communicate(timeout=60)
        finally:
            harness.stop_group(p)
        return subprocess.CompletedProcess(args, p.returncode if p.returncode >= 0 else 128 - p.returncode, out, err)


WAITS = "tv-screen: waiting for another beam screen command to finish\n"


class Moonlight:
    """The TV's end of the stream: while this is on, Moonlight connects to Sunshine a moment
    after it's on the TV's screen, and leaves when it isn't there any more.
    on_screen() says whether it is."""

    def __init__(self, home, on_screen):
        self.home, self.on_screen, self.over = home, on_screen, threading.Event()
        self.thread = threading.Thread(target=self.watch, daemon=True)

    def watch(self):
        while not self.over.wait(0.05):
            there = self.on_screen()
            if there != self.home.connected() and self.home.sunshine_runs():
                self.home.connect(there)

    def __enter__(self):
        self.thread.start()
        return self

    def __exit__(self, *exc):
        self.over.set()
        self.thread.join(20)


SIGNALS = ((signal.SIGINT, 130), (signal.SIGTERM, 143), (signal.SIGHUP, 129))
