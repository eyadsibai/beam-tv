"""What the end-to-end tests share: a scratch install of Beam, the TV (and speaker) they
drive, and in real mode their state, saved before and put back after.

The journeys (test_journeys.py, and test_speaker_journeys.py for a TV whose volume goes to
a Sonos) run the real entry point, `beam`, as a user would, and check what a user sees:
beam's own output, and the TV's and speaker's state. They run the standalone Go beam from a
scratch installation, with its compatibility links beside it. Set BEAM_E2E_BEAM to test the
binary from a staged release; in simulator mode it can also be built from the checkout.

Two targets:

  the simulators (default) the Python LG simulator (lgtv_sim.py) on a loopback address
                           of its own, as the only TV in a scratch config, and two sonos-sim
                           speakers (den and kitchen), each on port 1400 of a loopback address
                           of its own; the TV is linked to den only in the speaker journeys.
                           The tests also read the simulators' state
  a real LG TV             only with BEAM_E2E_REAL=1 and BEAM_E2E_HOST=<the TV's address>.
                           The TV's line and pairing key are copied from your config into a
                           scratch one (no speaker, no other TV); its power, volume, mute and
                           what's on screen are saved first and put back at the end, even
                           after a failure or Ctrl-C. Add BEAM_E2E_WOL=1 for the selected LG's
                           MAC-specific broadcast (beam on alone; no speaker). Otherwise the
                           TV must already be on and the power-off journeys skip. Set
                           BEAM_E2E_SKIP_DEVMODE=1 if no Developer Mode status test is planned.
                           State is read back through beam itself.
    and a real Sonos       with BEAM_E2E_SPEAKER=<a Sonos's name in your config> as well: that
                           one speaker's address is copied too (the TV must be linked to it,
                           or to none), and the speaker journeys link the TV to it. Its
                           volume and mute are saved first (by the speaker command), and put back
                           after each test and at the end, on a failure, at exit and on
                           SIGINT/TERM/HUP. The TV must be on already, and isn't turned
                           off or woken (HDMI-CEC would reach a soundbar). Only volume +-2 (or set to its value +-2) and
                           mute/unmute are done to it: never grouping, play/pause/stop, the
                           queue or its settings; the journeys that would, skip.

Every run has a scratch HOME and XDG folders: the real ~/.config/beam is never read, except
in real mode, once, to copy the TV's line and key out of it. In simulator mode nothing may
reach past loopback: HTTP and HTTPS go to a proxy that isn't there (loopback is reached
directly), mDNS answers nothing, the PATH holds only the tools named here (not systemd-run,
so a sleep timer is a process of the test's own), and Wake-on-LAN can only happen inside
tests/e2e/run's network namespace, which has no way out: only there does the scratch config
have the simulator's MAC, so outside it nothing (not even the cast service waking a TV that
doesn't answer) can broadcast a wake packet, and the Wake-on-LAN journey skips. No Sonos is
discovered: beam and soco-cli are given the speaker's address from the config, so nothing
goes out on SSDP.

In real mode the TV's state is put back after each test (volume, mute, what's on screen)
and at the end (all of it, power too: a TV that was off, or in standby with Quick Start+,
is turned off again and never woken for that; one still booting from a wake is waited for,
a minute, and turned off; Screen Off, the panel dark but the TV on, is put back as such). A signal (SIGINT, SIGTERM, SIGHUP) puts it
back and then ends the run at once, so no later test touches the TV.

  tests/e2e/run                                   the simulator, in its own network namespace
  python3 -B -m unittest discover -s tests/e2e    the same, without the namespace (no WoL)
  BEAM_E2E_BEAM=/path/to/staged/beam BEAM_E2E_REAL=1 BEAM_E2E_WOL=1 \
    BEAM_E2E_HOST=192.168.1.20 python3 -B tests/e2e/run-real-lg.py
  BEAM_E2E_BEAM=/path/to/staged/beam BEAM_E2E_REAL=1 BEAM_E2E_SPEAKER=arc \
    BEAM_E2E_HOST=192.168.1.20 python3 -B -m unittest discover -s tests/e2e -v
  python3 tests/e2e/e2e.py --dry-run-real-config  real mode's config copy, into a temp folder,
                                                  printing what it would contact; connects to nothing
"""
import atexit
import ipaddress
import json
import os
import pathlib
import random
import re
import shlex
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[1]
sys.path.insert(0, str(ROOT / "tests" / "contract"))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402

sys.path.insert(0, str(ROOT / "tests"))
from sealed_network import sealed  # noqa: E402
from sim.go_sim import sim_binary, SimBinaryError  # noqa: E402

REAL_HOST = os.environ.get("BEAM_E2E_HOST", "").strip()
REAL_SPEAKER = os.environ.get("BEAM_E2E_SPEAKER", "").strip()   # a Sonos's name in your config, in real mode
REAL_ASKED = os.environ.get("BEAM_E2E_REAL") == "1"
REAL = REAL_ASKED and bool(REAL_HOST)   # both, or it's the simulator
REAL_WOL = os.environ.get("BEAM_E2E_WOL") == "1"  # explicit, MAC-specific broadcast for beam on alone
NETNS_ASKED = os.environ.get("BEAM_E2E_NETNS") == "1"
NETNS = NETNS_ASKED and sealed()  # verify the runner's namespace
SIM_MAC = "02:00:00:00:00:20"
# Power states of a TV that's off but may still answer (Quick Start+), as beam status reports them
STANDBY = re.compile(r"standby|suspend|^off$", re.I)   # not "Screen Off": that's on, the panel dark
LATE_BOOT = int(os.environ.get("BEAM_E2E_LATE_BOOT", "60"))   # how long restore waits for a TV still waking
TV_NAME = "living"
# The simulated Sonos speakers (sonos-sim): the one the TV is linked to in the
# speaker journeys, and another for -s to pick. Their volume as each journey starts.
SPEAKER_NAME = "den"
OTHER_SPEAKER = "kitchen"
SPEAKER_VOLUME = {SPEAKER_NAME: 25, OTHER_SPEAKER: 40}
SOCO_CLI = "soco-cli==0.4.82"   # `beam sonos <anything else>` runs its `sonos`; the tests fetch this one with uv
# What beam and the tools run with: nothing else from this computer is on their PATH. Not
# systemd-run (a sleep timer would be a unit in your real user manager), notify-send, xdg-open,
# wl-copy, hyprctl or omarchy-*; nor any installed Beam tool.
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "tail", "mktemp", "cat", "rm", "readlink", "dirname", "basename",
         "tr", "grep", "ls", "sleep", "mkdir", "sort", "column", "awk", "cut", "wc", "date", "id", "stat", "touch",
         "mv", "cp", "chmod", "uname", "timeout", "kill", "ps", "ffmpeg", "ffprobe", "yt-dlp", "ssh",
         "realpath")   # realpath: uv's launcher for soco-cli uses it
# Beam's tools for other kinds of TV: never what these tests should reach. (soco-cli's `sonos`
# is on the PATH only as the pinned one, run by uv, and only for the simulator; see soco_cli().)
FENCED = ("androidtv", "cectv", "chromecast", "systemd-run")

def is_loopback(host):
    try:
        return ipaddress.ip_address(host).is_loopback
    except ValueError:
        return False


def port_free(port):
    with socket.socket() as s:
        try:
            s.bind(("", port))
            return True
        except OSError:
            return False


_soco = None


def soco_cli():
    """The argv that runs soco-cli's `sonos` ({SOCO_CLI}, through uv), or None when uv can't
    fetch it (and it hasn't before): then the journeys through it skip, or fail when strict."""
    global _soco
    if _soco is None:
        uv = shutil.which("uv")
        argv = [uv, "tool", "run", "-q", "--from", SOCO_CLI, "sonos"] if uv else []
        env = {**os.environ, **lg.uv_dirs(), **({"UV_OFFLINE": "1"} if NETNS else {})}
        try:
            ok = bool(argv) and subprocess.run([*argv, "--version"], capture_output=True, timeout=300,
                                               env=env, check=False).returncode == 0
        except (OSError, subprocess.TimeoutExpired):
            ok = False
        _soco = argv if ok else []
    return _soco or None


def port_free_on(host, port):
    with socket.socket() as s:
        s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        try:
            s.bind((host, port))
            return True
        except OSError:
            return False


def sonos_host():
    """A loopback address whose port 1400 is free: soco-cli only ever uses 1400, so each
    simulated speaker has an address of its own (a free one in 127.0.0.0/8 on Linux)."""
    if sys.platform.startswith("linux"):
        rnd = random.Random()
        for _ in range(20):
            host = f"127.{rnd.randint(64, 250)}.{rnd.randint(0, 255)}.{rnd.randint(1, 254)}"
            if port_free_on(host, 1400):
                return host
    if port_free_on("127.0.0.1", 1400):
        return "127.0.0.1"
    lg.skip_or_fail("the Sonos simulator needs port 1400 on a loopback address, and it's taken")


class SonosSim:
    """sonos-sim as a child process on a loopback address of its own, port 1400,
    in a process group of its own, which goes when the run does."""

    def __init__(self, name, volume):
        self.name, self.volume = name, volume
        try:
            executable = sim_binary("sonos-sim")
        except SimBinaryError as err:
            if err.explicit:
                raise AssertionError(str(err)) from err
            lg.skip_or_fail(str(err))
        self.host = sonos_host()
        self.proc = subprocess.Popen([executable, "--host", self.host, "--name", name.title(),
                                      "--volume", str(volume)], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
                                     start_new_session=True)
        harness.reap_on_exit(self.proc)
        first = []
        reader = threading.Thread(target=lambda: first.append(self.proc.stdout.readline()), daemon=True)
        reader.start()
        reader.join(30)
        line = first[0] if first else None
        ready = f"Sonos simulator on {self.host}:1400 ({name.title()}); state on :1400/_sim/state\n"
        if line != ready:
            self.stop()
            why = f"sonos-sim didn't start (exit status {self.proc.returncode}): {line!r}"
            if os.environ.get("BEAM_SIM_DIR"):
                raise AssertionError(why)
            raise RuntimeError(why)
        self.drain = threading.Thread(target=self.proc.stdout.read, daemon=True)
        self.drain.start()

    def request(self, method, path, data=None):
        req = urllib.request.Request(f"http://{self.host}:1400{path}", data=data, method=method,
                                     headers={"Content-Type": "application/json"})
        with lg.DIRECT.open(req, timeout=10) as r:
            return json.loads(r.read())

    def state(self):
        return self.request("GET", "/_sim/state")

    def set(self, **changes):
        return self.request("POST", "/_sim/set", json.dumps(changes).encode())

    def reset(self):
        """As each journey starts: its volume, unmuted, playing, nothing refused, no actions."""
        self.set(volume=self.volume, muted=False, playback="PLAYING", errors={}, clear=True)

    def stop(self):
        harness.stop_group(self.proc)
        if getattr(self, "drain", None):
            self.drain.join(5)
        self.proc.stdout.close()


_beam = None


def beam_executable(require_staged=False):
    """An explicitly staged executable, or the standalone Go beam built from this checkout."""
    global _beam
    if require_staged and not os.environ.get("BEAM_E2E_BEAM"):
        raise RuntimeError("hardware mode needs BEAM_E2E_BEAM=/path/to/staged/beam")
    if _beam is None:
        supplied = os.environ.get("BEAM_E2E_BEAM")
        if supplied:
            path = pathlib.Path(supplied).resolve(strict=True)
            if not path.is_file() or not os.access(path, os.X_OK):
                raise RuntimeError("BEAM_E2E_BEAM must be an executable file")
            with path.open("rb") as f:
                if f.read(2) == b"#!":
                    raise RuntimeError("BEAM_E2E_BEAM must be the actual Go executable, not a wrapper")
            _beam = path
        else:
            go = shutil.which("go")
            if not go:
                lg.skip_or_fail("the journeys need Go or BEAM_E2E_BEAM=/path/to/beam")
            d = pathlib.Path(tempfile.mkdtemp(prefix="beam-e2e-build-"))
            atexit.register(shutil.rmtree, d, ignore_errors=True)
            out = d / "beam"
            subprocess.run([go, "build", "-trimpath", "-o", str(out), "./cmd/beam"],
                           cwd=ROOT / "core", check=True, timeout=600, env={**os.environ, "CGO_ENABLED": "0"})
            _beam = out
    return _beam


def install_beam(bin_dir, *, require_staged=False):
    """Copy the actual release executable, so it can't use a sibling from the real install."""
    bin_dir.mkdir(parents=True, exist_ok=True)
    beam = bin_dir / "beam"
    shutil.copy2(beam_executable(require_staged), beam)
    for name in ("beam-core", "cast", "dlna", "tv-screen"):
        (bin_dir / name).symlink_to("beam")
    return beam


def home_env(root, tools):
    """Only the scratch XDG profile and the explicitly provided PATH."""
    env = {k: v for k, v in os.environ.items() if k in ("LANG", "LC_ALL", "TERM")}
    env.update(PATH=str(tools), HOME=str(root), XDG_CONFIG_HOME=str(root / "config"),
               XDG_STATE_HOME=str(root / "state"), XDG_DATA_HOME=str(root / "share"),
               XDG_CACHE_HOME=str(root / "cache"), XDG_RUNTIME_DIR=str(root / "run"),
               XDG_PICTURES_DIR=str(root / "Pictures"), TMPDIR=str(root / "tmp"),
               DBUS_SESSION_BUS_ADDRESS=f"unix:path={root / 'run/bus'}",
               DBUS_SYSTEM_BUS_ADDRESS=f"unix:path={root / 'run/bus'}")
    for key in ("XDG_RUNTIME_DIR", "TMPDIR"):
        pathlib.Path(env[key]).mkdir(mode=0o700, parents=True, exist_ok=True)
    return env


def read_profiles(beam, env):
    """The Go program's config-only commands, with discovery and networking turned off."""
    safe = {**env, "BEAM_NO_DISCOVERY": "1", "HTTP_PROXY": lg.DEAD_PROXY, "HTTPS_PROXY": lg.DEAD_PROXY,
            "http_proxy": lg.DEAD_PROXY, "https_proxy": lg.DEAD_PROXY, "NO_PROXY": "", "no_proxy": ""}
    profiles = []
    for command in ("tvs", "speakers"):
        p = subprocess.run([str(beam), command, "--json"], env=safe, capture_output=True,
                           text=True, timeout=30, check=True)
        rows = json.loads(p.stdout)
        by_name = {row["name"]: row for row in rows}
        if len(by_name) != len(rows):
            raise RuntimeError(f"beam {command} --json returned duplicate profile names")
        profiles.append(by_name)
    return tuple(profiles)


def read_profile_files(conf_file, learned_file=None):
    """Parse saved settings with Go using copies. Never run Beam in someone's actual HOME."""
    with tempfile.TemporaryDirectory(prefix="beam-e2e-profile-") as tmp:
        root = pathlib.Path(tmp).resolve()
        harness.reap_home_on_exit(root)
        harness.remove_on_exit(root)
        beam = install_beam(root / "bin", require_staged=REAL)
        env = home_env(root, root / "bin")   # list commands need no other installed programs
        for src, dest in ((conf_file, root / "config/beam/config"), (learned_file, root / "state/beam/learned")):
            if src is not None and src.is_file():
                dest.parent.mkdir(parents=True, exist_ok=True)
                fd = os.open(dest, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
                with os.fdopen(fd, "wb") as f:
                    f.write(src.read_bytes())
        return read_profiles(beam, env)


HARNESS_SIGNALS = {signal.SIGINT, signal.SIGTERM, signal.SIGHUP}
# Clears the signal mask, then execs its arguments (the same process: its pid, its group)
UNBLOCK = (sys.executable, "-I", "-S", "-c",
           "import os, signal, sys; signal.pthread_sigmask(signal.SIG_SETMASK, ()); "
           # Python starts with SIGPIPE and SIGXFSZ ignored, and that would carry through exec: beam
           # gets them at their defaults, as when a user runs it
           "signal.signal(signal.SIGPIPE, signal.SIG_DFL); signal.signal(signal.SIGXFSZ, signal.SIG_DFL); "
           "os.execv(sys.argv[1], sys.argv[1:])")


def kill_group(proc):
    """proc's process group (it leads one: Install.popen), while proc runs, then proc's exit."""
    if proc.poll() is None:
        try:
            os.killpg(proc.pid, signal.SIGKILL)
        except (ProcessLookupError, PermissionError):
            pass
        try:
            proc.wait(10)
        except subprocess.TimeoutExpired:
            return   # not reaped: the watchdog keeps it, for the end of the run
    harness.forget(proc)


def real_wake_command(argv, env, info):
    """Only this explicitly selected LG's WOL; discovery remains off in every other run.

    Beam's LG Wake uses the saved host directly for its Screen Off probe, then its saved
    MAC for the magic packet. LGTV_HOST pins that probe and prevents remembering another
    address. The broad BEAM_NO_DISCOVERY guard also disables WOL, so relax it only here.
    """
    if tuple(argv[1:]) not in (("on",), ("tv", "on")) or env.get("BEAM_NO_DISCOVERY") != "1":
        raise AssertionError("only an explicit LG wake can enable the WOL broadcast")
    name, host, mac = info["name"], info["host"], info["mac"]
    if ipaddress.ip_address(host).version != 4 or not re.fullmatch(r"[a-fA-F0-9]{2}(?::[a-fA-F0-9]{2}){5}", mac):
        raise AssertionError("real LG wake needs a literal IPv4 address and a saved MAC")
    if int(mac[:2], 16) & 1 or mac == "00:00:00:00:00:00":
        raise AssertionError("real LG wake needs a unicast MAC address")
    tvs, speakers = read_profiles(pathlib.Path(argv[0]), env)
    tv = tvs.get(name, {})
    if (list(tvs) != [name] or speakers or tv.get("kind") != "lg" or tv.get("host") != host
            or tv.get("mac", "").lower() != mac.lower() or tv.get("speaker") or tv.get("sonos")):
        raise AssertionError("real LG wake requires only the selected LG's unchanged address and MAC, no speaker")
    return [argv[0], "-t", name, *argv[1:]], {**env, "LGTV_HOST": host, "BEAM_NO_DISCOVERY": "0"}


class Install:
    """A scratch HOME with only the packaged Go beam, its compatibility links and test tools."""

    def __init__(self, target):
        self.tmp = tempfile.TemporaryDirectory(prefix="beam-e2e-")
        self.procs = set()   # the beam runs (popen's) not known to be over
        self.procs_lock = threading.RLock()   # reentrant: on_signal may run while main holds it
        self.spawning = False   # popen is between starting a run and noting it in procs
        self.pending = None     # a signal on_signal put off until then
        self.root = pathlib.Path(self.tmp.name).resolve()
        # Whatever a journey started that's still running when the run ends, even killed
        # outright: a beam web, the cast service, a sleep timer (all with this HOME)
        harness.reap_home_on_exit(self.root)
        harness.remove_on_exit(self.root)
        self.config_dir = self.root / "config" / "beam"
        self.config = self.config_dir / "config"
        self.keys = self.config_dir / "keys"
        self.keys.mkdir(parents=True, mode=0o700)
        self.state = self.root / "state" / "beam"
        self.runtime = self.root / "run"
        self.runtime.mkdir(mode=0o700)
        self.pictures = self.root / "Pictures"
        self.pictures.mkdir()
        inst = self.root / "install"
        self.bin_dir = inst / "bin"
        self.beam_path = install_beam(self.bin_dir, require_staged=REAL)
        # A tripwire: the Python lgtv is gone, so anything that still runs one is noted, and fails
        self.lgtv_log = self.root / "lgtv-runs"
        lgtv = self.bin_dir / "lgtv"
        lgtv.write_text(f'#!/bin/sh\necho "$*" >> "{self.lgtv_log}"\necho "lgtv: gone (a test stub)" >&2\nexit 127\n')
        lgtv.chmod(0o755)
        self.tools = self.root / "tools"
        self.tools.mkdir()
        for tool in TOOLS:
            found = shutil.which(tool)
            if found:
                (self.tools / tool).symlink_to(found)
        for tool in ("python3", "uv"):
            found = sys.executable if tool == "python3" else shutil.which("uv")
            if found:
                (self.tools / tool).symlink_to(found)
        lg.stub(self.tools / "avahi-resolve", "import sys; sys.exit(1)\n")   # mDNS finds no TV
        # soco-cli (play, pause, the queue, groups...) only for a simulated speaker: on a real
        # one it's fenced like the tools below, so beam sonos can only reach Beam's own commands
        if not REAL and soco_cli():
            argv = " ".join(f'"{a}"' for a in soco_cli())
            (self.tools / "sonos").write_text(f'#!/bin/sh\nexec {argv} "$@"\n')
            (self.tools / "sonos").chmod(0o755)
        for tool in FENCED + (("sonos",) if REAL else ()):
            (self.tools / tool).write_text(f'#!/bin/sh\necho "{tool}: not reached in the e2e tests" >&2\nexit 99\n')
            (self.tools / tool).chmod(0o755)
        self.env = home_env(self.root, f"{self.bin_dir}{os.pathsep}{self.tools}")
        self.env.update(PYTHONDONTWRITEBYTECODE="1", **lg.uv_dirs())
        if NETNS:
            self.env["UV_OFFLINE"] = "1"   # what uv needs was fetched before the namespace
        # No LAN discovery (mDNS, SSDP) and no Wake-on-LAN past loopback, except where nothing
        # can get out: inside tests/e2e/run's namespaces (checked by sealed(): only loopback and
        # TEST-NET dummies, and the host's mDNS and D-Bus sockets hidden), whose Wake-on-LAN
        # journey needs the real broadcast. Real mode is also direct-address only, with
        # an explicit, independently checked wake exception for beam on alone.
        if REAL or not NETNS:
            self.env["BEAM_NO_DISCOVERY"] = "1"
        self.target = target
        target.configure(self)

    def cleanup(self):
        self.kill_running()   # a run a Ctrl-C cut short (it's in a group of its own, so it didn't get it)
        try:
            self.run("cast", "quit", timeout=30)   # the cast service, if a test started it
        except (OSError, subprocess.SubprocessError) as e:
            print(f"e2e: cast quit: {e}", file=sys.stderr, flush=True)
        finally:
            self.tmp.cleanup()

    def write_config(self, text):
        self.config.write_text(text)

    # Each beam run is a process group of its own (a session: no terminal, stdin /dev/null
    # unless given), so kill_running() can end it with everything it started: on a signal,
    # nothing a journey ran (a speaker's SetVolume) may land after the restore.
    def run(self, *args, env=None, input=None, timeout=90, text=True):
        """beam <args>, as the user runs it."""
        with self.popen(*args, env=env, stdin=subprocess.PIPE if input is not None else subprocess.DEVNULL,
                        stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=text) as proc:
            try:
                out, err = proc.communicate(input, timeout=timeout)
            except BaseException:
                kill_group(proc)
                raise
            finally:
                with self.procs_lock:
                    self.procs.discard(proc)
                if proc.returncode is not None:   # reaped: its number may be anyone's now
                    harness.forget(proc)
        return subprocess.CompletedProcess(proc.args, proc.returncode, out, err)

    def popen(self, *args, env=None, launcher=None, **kw):
        e = {**self.env, **(env or {})}
        # The restoration drill can hold up a run before it reaches the packaged beam.
        argv = [str(self.beam_path), *map(str, args)]
        if REAL:
            if e.get("BEAM_NO_DISCOVERY") != "1":
                raise AssertionError("real LG journeys must not enable discovery")
            if REAL_WOL and args in (("on",), ("tv", "on")):
                argv, e = real_wake_command(argv, e, self.target.info)
        if launcher is not None:
            if REAL:
                raise AssertionError("the restore drill's launcher is for the simulator only")
            argv.insert(0, str(launcher))
        kw.setdefault("start_new_session", True)
        # Spawned and noted with the harness's signals held back, so on_signal's kill_running()
        # can't run between the two and miss it. The mask is inherited across exec, so the
        # child is started through UNBLOCK, which clears it before it execs beam.
        old = signal.pthread_sigmask(signal.SIG_BLOCK, HARNESS_SIGNALS)
        try:
            with self.procs_lock:
                self.spawning = True
                proc = subprocess.Popen([*UNBLOCK, *argv], env=e, cwd=self.root, **kw)
                if kw["start_new_session"]:   # its group goes when the run does, even killed
                    harness.reap_on_exit(proc)
                over = {p for p in self.procs if p.returncode is not None}
                self.procs = (self.procs - over) | {proc}
            for p in over:   # reaped: their numbers may be anyone's now
                harness.forget(p)
        finally:
            self.spawning = False
            signal.pthread_sigmask(signal.SIG_SETMASK, old)
            # A signal another thread took runs on_signal here, maybe between Popen and noting the
            # run: it puts itself off (it never returns: it ends the process), and comes back now
            # that kill_running can see this run
            if self.pending is not None:
                signum, self.pending = self.pending, None
                os.kill(os.getpid(), signum)
        return proc

    def kill_running(self):
        """Every beam run still going, with all it started (its process group)."""
        with self.procs_lock:
            procs = list(self.procs)
        for proc in procs:
            kill_group(proc)

    def lgtv_runs(self):
        try:
            return self.lgtv_log.read_text().splitlines()
        except FileNotFoundError:
            return []

    def assert_no_lgtv(self):
        """A test's cleanup: nothing ran an lgtv (the tripwire's), not even in the background
        or behind || true, where the run's own exit status wouldn't show it."""
        runs = self.lgtv_runs()
        self.lgtv_log.unlink(missing_ok=True)
        if runs:
            raise AssertionError(f"something ran lgtv, which is gone: {runs}")

    def status(self):
        """beam status --json's TV, or fails."""
        p = self.run("status", "--json")
        if p.returncode:
            raise AssertionError(f"beam status --json: {p.returncode} {p.stderr}")
        return json.loads(p.stdout)["tv"]

    def check_sandbox(self):
        """The scratch home is all beam can see: no real config, no real TV."""
        for k in ("BEAM_TV", "LGTV_HOST", "BEAM_SPEAKER", "BEAM_SONOS", "CAST_HOST"):
            assert k not in self.env, f"{k} leaked into the test environment"
        for k in ("HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME",
                  "XDG_RUNTIME_DIR", "XDG_PICTURES_DIR", "TMPDIR"):
            assert pathlib.Path(self.env[k]).resolve().is_relative_to(self.root), f"{k} isn't in the scratch home"
        tvs, speakers = read_profiles(self.beam_path, self.env)
        if REAL:
            name = self.target.info["name"]
            if list(tvs) != [name]:
                raise AssertionError("scratch config must contain only the selected TV")
            tv = tvs[name]
            if tv.get("kind") != "lg" or tv.get("host") != REAL_HOST or tv.get("speaker") or tv.get("sonos"):
                raise AssertionError("scratch config must point directly at the selected LG, with no linked speaker")
            speaker = self.target.speaker
            if list(speakers) != ([speaker["name"]] if speaker else []):
                raise AssertionError("scratch config must contain only an explicitly selected speaker, if any")
            if speaker:
                spk = speakers[speaker["name"]]
                if spk.get("kind") != "sonos" or spk.get("host") != speaker["host"]:
                    raise AssertionError("scratch config does not match the explicitly selected Sonos")
        else:
            assert tvs, "no TV in the scratch config"
            for tv in tvs.values():
                assert is_loopback(tv.get("host", "")), f"the scratch config points past loopback: {tv}"
            for spk in speakers.values():
                assert is_loopback(spk.get("host", "")), f"the scratch config points past loopback: {spk}"


# ---------- the simulator ----------

class SimTarget:
    """The Python LG simulator as the TV called living, with its DLNA renderer (for beam
    cast) and, inside tests/e2e/run's namespace, its Wake-on-LAN listener."""

    real = False

    def __init__(self):
        try:
            self.sim = lg.Sim("--dlna", "--mac", SIM_MAC, *(("--wol",) if NETNS else ()))
        except RuntimeError as e:
            lg.skip_or_fail(str(e))
        self.host = self.sim.host
        assert is_loopback(self.host), self.host
        self.second = None
        self.speakers = {}   # started by the speaker journeys alone: start_speakers()
        self.speaker_name = SPEAKER_NAME

    def start_speakers(self):
        """den and kitchen, the simulated Sonos speakers, on first use: only the speaker
        journeys need them, so where they can't start (off Linux both would need
        127.0.0.1:1400) only those skip, not the TV's journeys."""
        if self.speakers:
            return
        started = {}
        try:
            for name, volume in SPEAKER_VOLUME.items():
                started[name] = SonosSim(name, volume)
                assert is_loopback(started[name].host), started[name].host
        except BaseException as e:
            for s in started.values():
                s.stop()
            if isinstance(e, RuntimeError):
                lg.skip_or_fail(str(e))
            raise
        self.speakers = started
        self.no_proxy()

    def configure(self, inst):
        self.inst = inst
        # HTTPS (YouTube, developer.lge.com) goes to a proxy that isn't there, so no test reaches the
        # internet even one that goes wrong; loopback is reached directly
        inst.env.update(https_proxy=lg.DEAD_PROXY, HTTPS_PROXY=lg.DEAD_PROXY, http_proxy=lg.DEAD_PROXY,
                        HTTP_PROXY=lg.DEAD_PROXY, DLNA_PORT=str(harness.free_port()),
                        LGTV_DEVMODE_URL=f"http://{self.host}:1817")   # LG's Developer Mode server, simulated
        self.no_proxy()
        self.write_config()

    def no_proxy(self):
        hosts = ",".join(["127.0.0.1", "localhost", self.host] + ([self.second.host] if self.second else [])
                         + [s.host for s in self.speakers.values()])
        self.inst.env.update(no_proxy=hosts, NO_PROXY=hosts)

    def write_config(self, *extra, current=TV_NAME, link=None):
        """The scratch config: the TV (its volume going to the speaker `link`, if given), the
        simulated speakers, and the `extra` lines."""
        # The MAC only inside the namespace: without it nothing can send a wake packet
        mac = f" mac={SIM_MAC}" if NETNS else ""
        tv = f"lg {self.host}{mac}" + (f" sonos={link}" if link else "")
        lines = [f"BEAM_TV={current}\n", f'BEAM_TV_{TV_NAME}="{tv}"\n',
                 *(f"BEAM_SONOS_{n}={s.host}\n" for n, s in self.speakers.items()), *extra]
        self.inst.write_config("".join(lines))

    def pair(self):
        p = self.inst.run("tv", "pair")
        if p.returncode:
            raise AssertionError(f"pairing with the simulator: {p.returncode} {p.stdout} {p.stderr}")

    def reset(self):
        self.sim.reset()
        self.sim.set(app=lg.LIVETV)
        for s in self.speakers.values():
            s.reset()

    def speaker_state(self, name=SPEAKER_NAME):
        s = self.speakers[name].state()
        return {"volume": s["volume"], "muted": s["muted"]}

    def state(self):
        s = self.sim.state()
        return {"power": s["power"], "on": not STANDBY.search(s["power"]), "volume": s["volume"],
                "muted": s["muted"], "app": s["app"]}

    def start_second(self):
        """A second simulator, as the TV called bedroom (Linux only: another loopback address)."""
        if self.second is None:
            try:
                self.second = lg.Sim()
            except RuntimeError as e:
                lg.skip_or_fail(str(e))
            assert is_loopback(self.second.host), self.second.host
            self.no_proxy()
        self.second.reset()
        return self.second

    def stop(self):
        for s in (self.second, self.sim, *self.speakers.values()):
            if s:
                s.stop()


# ---------- a real TV ----------

def real_settings(home=None):
    """The real config and what the tools learned, merged as Beam merges them."""
    home = pathlib.Path(home or pathlib.Path.home())
    conf_dir = pathlib.Path(os.environ.get("XDG_CONFIG_HOME") or home / ".config") / "beam"
    state_dir = pathlib.Path(os.environ.get("XDG_STATE_HOME") or home / ".local" / "state") / "beam"
    tvs, speakers = read_profile_files(conf_dir / "config", state_dir / "learned")
    return conf_dir, tvs, speakers


def real_speaker(tv, want, spk, conf_dir):
    """The Sonos called `want` in the real settings, {"name", "host"}: it must be a Sonos, and
    the TV's own speaker (or the TV must have none, when it's linked to it in the scratch
    config only)."""
    if want not in spk:
        known = ", ".join(f"{n} ({d.get('kind')} {d.get('host')})" for n, d in spk.items()) or "none"
        raise SystemExit(f"no speaker called {want!r} in {conf_dir / 'config'} (known: {known})")
    d = spk[want]
    if d.get("kind") != "sonos":
        raise SystemExit(f"{want} is a {d.get('kind')} speaker; real-Sonos mode needs a Sonos")
    linked = tv.get("speaker") or tv.get("sonos")
    if linked and linked != want:
        raise SystemExit(f"{tv['name']} sends its volume to {linked}, not {want}: name that one in BEAM_E2E_SPEAKER")
    if not d.get("host"):
        raise SystemExit(f"{want} has no address in {conf_dir / 'config'}")
    return {"name": want, "host": d["host"]}


def copy_real_config(dest_config_dir, host, home=None, speaker=None, include_devmode=True):
    """The LG TV at host, copied from the real config into dest_config_dir: its line alone
    (kind, address, MAC; no speaker link), its pairing key and its Developer Mode token.
    With `speaker` (a Sonos's name), that one speaker's definition too, for the speaker
    journeys to link the TV to; every other TV and speaker is left out. Returns
    {"name", "host", "mac", "files", "speaker": {"name", "host"} or None}."""
    try:
        ipaddress.ip_address(host)
    except ValueError:
        raise SystemExit("real LG mode needs the TV's literal IP address, not a host name") from None
    conf_dir, tvs, speakers = real_settings(home)
    found = [tv for tv in tvs.values() if tv.get("kind") == "lg" and tv.get("host") == host]
    if not found:
        raise SystemExit(f"no LG TV at the selected address in {conf_dir / 'config'}")
    if len(found) != 1:
        raise SystemExit("real LG mode needs one saved LG profile for the selected address")
    tv = found[0]
    name = tv["name"]
    spk = real_speaker(tv, speaker, speakers, conf_dir) if speaker else None
    for device_name in (name, speaker) if speaker else (name,):
        if not re.fullmatch(r"[a-z0-9_]+", device_name):
            raise SystemExit("unsafe device name in the selected profile")
    key = conf_dir / "keys" / f"{name}.lg-client-key"
    if not key.is_file() or not key.read_bytes().strip():
        raise SystemExit(f"{name} has no pairing key ({key}); pair it with beam first")
    dest = pathlib.Path(dest_config_dir)
    (dest / "keys").mkdir(parents=True, exist_ok=True, mode=0o700)
    line = f"lg {host}" + (f" mac={tv['mac']}" if tv.get("mac") else "")
    (dest / "config").write_text(f'BEAM_TV={name}\nBEAM_TV_{name}={shlex.quote(line)}\n'
                                 + (f"BEAM_SONOS_{spk['name']}={shlex.quote(spk['host'])}\n" if spk else ""))
    (dest / "config").chmod(0o600)
    files = [dest / "config"]
    suffixes = ("lg-client-key", "lg-devmode-token") if include_devmode else ("lg-client-key",)
    for suffix in suffixes:
        src = conf_dir / "keys" / f"{name}.{suffix}"
        if src.is_file():
            out = dest / "keys" / src.name
            fd = os.open(out, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
            with os.fdopen(fd, "wb") as f:
                f.write(src.read_bytes())
            # The LG driver's Screen Off probe treats a recently used pairing key
            # differently. Copying it must not make a stale key look recently used.
            os.utime(out, ns=(src.stat().st_atime_ns, src.stat().st_mtime_ns))
            files.append(out)
    return {"name": name, "host": host, "mac": tv.get("mac", ""), "files": [str(f) for f in files], "speaker": spk}


class Unrestorable(Exception):
    pass


class RealTarget:
    """A real LG TV: its state is saved before the first test and put back after each test
    (volume, mute, what's on screen) and after the last (all of it), and on a failure, an
    exception, exit, or SIGINT/SIGTERM/SIGHUP, which then end the run at once."""

    real = True

    def __init__(self):
        self.host = REAL_HOST
        self.second = None
        self.saved = None
        self.saved_speaker = None
        self.restored = False
        self.lock = threading.Lock()

    def configure(self, inst):
        self.inst = inst
        self.info = copy_real_config(inst.config_dir, self.host, speaker=REAL_SPEAKER or None,
                                     include_devmode=os.environ.get("BEAM_E2E_SKIP_DEVMODE") != "1")
        self.speaker = self.info["speaker"]
        self.speaker_name = self.speaker["name"] if self.speaker else None
        global TV_NAME
        TV_NAME = self.info["name"]
        # The port `beam firewall` opens, so the TV can fetch what's cast; unless it's taken
        # (your own cast service): then the cast tests skip
        inst.env["DLNA_PORT"] = "8765"
        self.cast_port_free = port_free(8765)

    def write_config(self, *extra, current=None, link=None):
        """The TV's line (its volume going to the speaker `link`, if given), the one speaker
        with BEAM_E2E_SPEAKER, and the `extra` lines."""
        if link and link != self.speaker_name:
            raise AssertionError(f"on a real TV the only speaker is {self.speaker_name}, not {link}")
        line = f"lg {self.host}" + (f" mac={self.info['mac']}" if self.info["mac"] else "") + (f" sonos={link}" if link else "")
        name = self.info["name"]
        spk = f"BEAM_SONOS_{self.speaker['name']}={shlex.quote(self.speaker['host'])}\n" if self.speaker else ""
        self.inst.write_config(f"BEAM_TV={current or name}\nBEAM_TV_{name}={shlex.quote(line)}\n{spk}" + "".join(extra))

    def pair(self):
        pass   # the key was copied

    def tv(self):
        """beam status --json's TV, or None when beam status itself fails."""
        try:
            return self.inst.status()
        except (AssertionError, ValueError, KeyError, OSError, subprocess.SubprocessError):
            return None

    @staticmethod
    def is_on(tv):
        """On: answering and not in standby (a Quick Start+ TV answers while "off"). Screen Off
        is on, with the panel dark: beam status's own "on" says false for it, so it isn't used."""
        return bool(tv and tv.get("reachable") and not STANDBY.search(tv.get("power") or ""))

    def state(self):
        tv = self.inst.status()
        power = (tv.get("power") or ("Active" if tv.get("on") else "off")) if tv.get("reachable") else "off"
        return {"power": power, "on": self.is_on(tv), "volume": tv.get("volume"), "muted": tv.get("muted"),
                "app": tv.get("app") or ""}

    # -- the speaker (BEAM_E2E_SPEAKER), read and set by the speaker command at its address,
    # whatever the scratch config says at the time --

    SONOS_COMMANDS = ("volume", "mute")   # all a real speaker is asked or told here: never play, group, queue

    def sonos(self, *args):
        if not args or args[0] not in self.SONOS_COMMANDS:
            raise AssertionError(f"speaker sonos {' '.join(map(str, args))}: not on a real speaker")
        # The restore must still reach this speaker if a journey changed the TV's config.
        # Use a separate profile with only the saved speaker address and its explicit name.
        with tempfile.TemporaryDirectory(prefix="speaker-", dir=self.inst.root) as tmp:
            root = pathlib.Path(tmp)
            conf = root / "config/beam/config"
            conf.parent.mkdir(parents=True)
            name, host = self.speaker["name"], self.speaker["host"]
            conf.write_text(f"BEAM_SONOS_{name}={shlex.quote(host)}\n")
            conf.chmod(0o600)
            env = home_env(root, self.inst.bin_dir)
            env["BEAM_NO_DISCOVERY"] = "1"
            p = self.inst.run("-s", name, "sonos", *args, env=env, timeout=30)
        if p.returncode:
            raise AssertionError(f"speaker sonos {self.speaker['host']} {' '.join(map(str, args))}: {p.returncode} {p.stderr}")
        return p.stdout.strip()

    def speaker_state(self, name=None):
        if name not in (None, self.speaker_name):
            raise AssertionError(f"on a real TV the only speaker is {self.speaker_name}, not {name}")
        v = self.sonos("volume")
        if not v.isdigit():
            raise AssertionError(f"the speaker's volume: {v!r}")
        return {"volume": int(v), "muted": self.sonos("mute") == "on"}

    def save_speaker(self):
        """The speaker's volume and mute, before any test: what's put back after each, and at the end."""
        self.saved_speaker = self.speaker_state()
        print(f"e2e: saved the speaker {self.speaker_name}'s state: {self.saved_speaker}", file=sys.stderr, flush=True)

    def restore_speaker(self):
        s = self.saved_speaker
        if not s:
            return
        # Each on its own, whatever they are now (setting what's already there changes nothing),
        # so a volume that fails still leaves mute put back.
        for what, args in (("volume", ("volume", s["volume"])), ("mute", ("mute", "on" if s["muted"] else "off"))):
            try:
                self.sonos(*args)
            except Exception as e:   # noqa: BLE001 - say so, rather than lose it
                print(f"e2e: couldn't put the speaker {self.speaker_name}'s {what} back ({e}); it was: {s}",
                      file=sys.stderr, flush=True)

    # -- save and put back --

    SIGNALS = (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)

    def install_handlers(self):
        atexit.register(self.restore)
        self.previous_handlers = {sig: signal.getsignal(sig) for sig in self.SIGNALS}
        for sig in self.SIGNALS:
            signal.signal(sig, self.on_signal)

    def restore_handlers(self):
        """The handlers from before the run: after it, or after a setup that failed."""
        if threading.current_thread() is threading.main_thread():
            for sig, handler in getattr(self, "previous_handlers", {}).items():
                signal.signal(sig, handler)

    def on_signal(self, signum, frame):
        """Put the TV back, then end the run here: an exception would be caught by unittest,
        which would go on to the next test with the TV already put back."""
        if self.inst.spawning:   # a run started but not yet noted: Install.popen sends it again
            self.inst.pending = signum
            return
        signal.signal(signum, signal.SIG_IGN)
        print(f"\ne2e: {signal.Signals(signum).name}: putting the TV back, then stopping", file=sys.stderr, flush=True)
        try:
            try:   # first what a journey was running: nothing of it may land after the restore
                self.inst.kill_running()
            except Exception as e:   # noqa: BLE001 - the restore runs anyway
                print(f"e2e: stopping the beam runs in progress: {e!r}", file=sys.stderr, flush=True)
            self.restore()
            if _session is not None:
                end_session()
            else:   # still in save(): the scratch home, with the copied key and token, goes too
                self.inst.cleanup()
        finally:
            try:
                atexit._run_exitfuncs()   # the other temp folders (os._exit skips them)
            finally:
                sys.stdout.flush()
                sys.stderr.flush()
                os._exit(128 + signum)

    def step(self, what, *args, timeout=90):
        """One beam command of the restore; raises Unrestorable(what) when it fails."""
        try:
            p = self.inst.run(*args, timeout=timeout)
        except (OSError, subprocess.SubprocessError) as e:
            raise Unrestorable(f"{what}: {e}") from None
        if p.returncode:
            raise Unrestorable(f"{what}: beam {' '.join(map(str, args))} exited {p.returncode}: "
                               f"{(p.stderr or p.stdout).strip()[-300:]}")
        return p

    def on_now(self, tries=3):
        """Whether the TV is on, from a status that worked: a failed beam status isn't "off".
        Raises Unrestorable when it fails every time."""
        for i in range(tries):
            tv = self.tv()
            if tv is not None:
                return self.is_on(tv)
            if i < tries - 1:
                time.sleep(2)
        raise Unrestorable(f"beam status --json failed {tries} times, so the TV's power couldn't be checked")

    def wait_on(self, want, secs=90):
        """Until a status says the TV is on (want=True) or not (False): that status. Raises
        Unrestorable when none does in time (a failed status counts for neither)."""
        end = time.monotonic() + secs
        while time.monotonic() < end:
            tv = self.tv()
            if tv is not None and self.is_on(tv) == want:
                return tv
            time.sleep(2)
        raise Unrestorable(f"the TV didn't {'come on' if want else 'turn off'} within {secs}s")

    def save(self):
        """The TV as it is now. If it's off or in standby, it's woken for the tests (and turned
        off again at the end); if that fails, nothing runs."""
        self.install_handlers()
        tv = self.tv()
        if tv is None:
            raise RuntimeError("beam status --json failed: can't save the TV's state, so no test runs")
        if self.speaker and not self.is_on(tv):
            # Waking the TV (and turning it off again at the end) goes over HDMI-CEC to a
            # soundbar on its eARC too: that can switch its source, stop its music or put it
            # in standby. With a real speaker, nothing runs unless the TV is on already.
            raise RuntimeError(f"real-Sonos mode stopped before any test: the TV is {tv.get('power') or 'off'}; "
                               "turn it on first (waking it, and turning it off again, would reach a soundbar "
                               "over HDMI-CEC)")
        if REAL and not self.is_on(tv) and not REAL_WOL:
            raise RuntimeError("real LG mode needs the TV on, or BEAM_E2E_WOL=1 to wake it explicitly")
        if self.speaker:
            self.save_speaker()
        known = bool(tv.get("reachable"))   # an off TV says nothing of its volume or app
        self.saved = {"on": self.is_on(tv), "screen_off": tv.get("power") == "Screen Off",
                      "volume": tv.get("volume"), "muted": bool(tv.get("muted")) if known else None,
                      "app": tv.get("app") or ""}
        print(f"\ne2e: saved the TV's state: {self.saved}", file=sys.stderr, flush=True)
        try:
            if self.saved["screen_off"]:
                self.step("turn the screen on", "tv", "screen", "on")
            if not self.saved["on"]:
                if not self.info["mac"]:
                    raise Unrestorable("the TV is off and its MAC isn't saved, so it can't be woken (turn it on)")
                self.step("wake the TV", "on")
                tv = self.wait_on(True)   # the status that saw it on
                # what it shows once on is what's put back, before it's turned off again
                self.saved.update(volume=tv.get("volume"), muted=bool(tv.get("muted")), app=tv.get("app") or "")
            if not isinstance(self.saved["volume"], int) or not self.saved["app"]:
                raise Unrestorable(f"the TV didn't say its volume and app ({self.saved}), so they couldn't be put back")
        except Unrestorable as e:
            raise RuntimeError(f"real mode stopped before any test: {e}") from None

    def restore_some(self):
        """Volume, mute and what's on screen (and the speaker's volume and mute): after each
        test, so one test's changes don't pile up into the next. The speaker last, so the
        TV's restore can't leave it changed (and first, as it's quick)."""
        if self.restored:
            return
        self.restore_speaker()   # first, and again last (as in restore())
        try:
            self.restore_some_tv()
        finally:
            self.restore_speaker()

    def restore_some_tv(self):
        if not self.saved:
            return
        failed = []
        try:
            if not self.on_now():   # a power test that failed may have left it off
                self.step("wake the TV", "on")
                self.wait_on(True)
        except Unrestorable as e:
            raise Unrestorable(f"after the test, couldn't wake the TV: {e}") from None
        failed += self.put_back(self.saved)
        if failed:
            raise Unrestorable("after the test, couldn't put back: " + "; ".join(failed))

    def unlink_speaker(self):
        """The scratch config without the TV's speaker link, if a test left it linked (a
        signal mid-journey): beam vol and mute then go to the TV, not the speaker."""
        try:
            linked = " sonos=" in self.inst.config.read_text()
        except OSError:
            linked = True
        if linked:
            self.write_config()

    def put_back(self, s):
        """App, volume and mute, each on its own, to the TV itself; the steps that failed."""
        failed = []
        try:
            self.unlink_speaker()
        except Exception as e:   # noqa: BLE001 - without it, the volume and mute could reach the speaker
            return [f"unlinking the speaker, so the TV's volume and mute weren't put back: {e!r}"]
        for what, fn in (("what was on screen", lambda: s["app"] and (self.tv() or {}).get("app") != s["app"]
                          and self.open(s["app"])),
                         ("the volume", lambda: s["volume"] is not None and self.step("the volume", "vol", s["volume"])),
                         ("mute", lambda: s["muted"] is not None
                          and self.step("mute", "mute" if s["muted"] else "unmute"))):
            try:
                fn()
            except Unrestorable as e:
                failed.append(str(e))
            except Exception as e:   # noqa: BLE001 - every step gets its try
                failed.append(f"{what}: {e!r}")
        if REAL and not failed:
            def matches():
                tv = self.tv()
                return tv and all(tv.get(k) == s[k] for k in ("app", "volume", "muted") if s.get(k) is not None)

            try:
                wait_for(matches, timeout=30, what="the saved app, volume and mute to be read back")
            except AssertionError as e:
                failed.append(str(e))
        return failed

    def open(self, app):
        """Back to an app, or to an input (its app is com.webos.app.hdmiN)."""
        if app.startswith("com.webos.app.hdmi"):
            return self.step("what was on screen", "tv", "input", "HDMI_" + app.removeprefix("com.webos.app.hdmi"))
        return self.step("what was on screen", "tv", "app", app)

    def restore(self):
        # Signals off first, before the lock: a handler run while it's held (on this same
        # thread) would wait for it forever, and one run after `restored` is set would end
        # the process before this restore had done anything. A second Ctrl-C can't cut it short.
        if threading.current_thread() is threading.main_thread():
            for sig in self.SIGNALS:
                signal.signal(sig, signal.SIG_IGN)
        with self.lock:
            if self.restored or not (self.saved or self.saved_speaker):
                return
            self.restored = True
        # The speaker first (quick, and its own address), and again last, whatever happens to
        # the TV's restore: that runs with the speaker unlinked, and the second pass is the
        # backstop, so the speaker ends as it was
        if self.saved_speaker:
            self.restore_speaker()
        try:
            self.restore_tv()
        finally:
            if self.saved_speaker:
                self.restore_speaker()
                print(f"e2e: put the speaker {self.speaker_name} back: {self.saved_speaker}", file=sys.stderr, flush=True)

    def restore_tv(self):
        """All of the TV's saved state, at the end (restore() runs it once)."""
        s = self.saved
        if not s:
            return
        failed = []

        def attempt(what, fn):
            try:
                fn()
            except Unrestorable as e:
                failed.append(str(e))
            except Exception as e:   # noqa: BLE001 - every step gets its try
                failed.append(f"{what}: {e!r}")

        # First what could act on the TV later: a sleep timer, the cast service
        attempt("cancel the sleep timer", lambda: self.step("cancel the sleep timer", "tv", "off", "--cancel",
                                                            timeout=30))
        attempt("stop casting", lambda: self.step("stop casting", "cast", "quit", timeout=30))
        def on_now():
            """True or False from a status that worked; None (and noted) when none did."""
            try:
                return self.on_now()
            except Unrestorable as e:
                failed.append(str(e))
                return None

        if s["on"]:
            if on_now() is False:
                attempt("wake the TV", lambda: (self.step("wake the TV", "on"), self.wait_on(True)))
            on = on_now()
            if on:
                failed += self.put_back(s)
                if s["screen_off"]:
                    attempt("the screen off", lambda: self.step("the screen off", "tv", "screen", "off"))
                    if REAL:
                        attempt("verify the screen is off", lambda: wait_for(
                            lambda: (self.tv() or {}).get("power") == "Screen Off", timeout=30,
                            what="Screen Off to be read back"))
            elif on is False:
                failed.append("the TV isn't on, so its app, volume and mute weren't put back")
        else:
            # It was off (or in standby): off again, never woken for that. A wake sent during the
            # run (in save, or a power test) may still be booting it: give that a minute.
            on = on_now()
            if on is False:
                try:
                    self.wait_on(True, LATE_BOOT)
                    on = True
                except Unrestorable:
                    pass   # a status said off all along
            if on:
                failed += self.put_back(s)
                attempt("turn the TV off", lambda: (self.step("turn the TV off", "off"), self.wait_on(False, 30)))
        if failed:
            message = "e2e: COULDN'T PUT THE TV BACK as it was. Failed: " + "; ".join(failed) + f". It was: {s}"
            print(message, file=sys.stderr, flush=True)
            raise Unrestorable(message)
        else:
            print(f"e2e: put the TV back: {s}", file=sys.stderr, flush=True)

    def stop(self):
        try:
            self.restore()
        finally:
            self.restore_handlers()


# ---------- the module's one TV and install ----------

_session = None


def session():
    """(install, target) for this run, set up once: the TV paired and, in real mode, saved."""
    global _session
    if _session is None:
        if REAL_ASKED and not REAL_HOST:
            raise unittest.SkipTest("BEAM_E2E_REAL=1 needs BEAM_E2E_HOST=<the TV's address> too; "
                                    "nothing ran (not even the simulator)")
        if NETNS_ASKED and not NETNS:
            lg.skip_or_fail("the requested e2e network namespace isn't sealed")
        beam_executable(require_staged=REAL)
        target = RealTarget() if REAL else SimTarget()
        inst = None
        try:
            inst = Install(target)
            inst.check_sandbox()
            if REAL and REAL_WOL:
                # Refuse before saving or changing the TV if a wake later on could
                # not use the selected MAC (not after a test has turned it off).
                real_wake_command([str(inst.beam_path), "on"], inst.env, target.info)
            target.pair()
            if REAL:
                target.save()
        except BaseException:
            try:
                target.stop()
            finally:
                if inst is not None:   # the scratch home, with real mode's copied key and token
                    inst.cleanup()
            raise
        _session = (inst, target)
        atexit.register(end_session)
    return _session


def end_session():
    global _session
    if _session is None:
        return
    inst, target = _session
    _session = None
    try:
        inst.kill_running()   # nothing a journey still runs may act after this (or the restore)
        target.stop()
    finally:
        inst.cleanup()


def wait_for(fn, timeout=20, what="the condition"):
    return lg.wait_for(fn, timeout=timeout, what=what)


def dry_run_real_config():
    """Real mode's config copy, into a temp folder: prints what the tests would contact."""
    host = REAL_HOST
    if not host:
        conf_dir, tvs, _ = real_settings()
        lgs = [t for t in tvs.values() if t.get("kind") == "lg"]
        if not lgs:
            raise SystemExit(f"no LG TV in {conf_dir / 'config'}")
        host = lgs[0]["host"]
        print(f"(BEAM_E2E_HOST isn't set: using the first LG TV in the config, {host})")
    with tempfile.TemporaryDirectory(prefix="beam-e2e-dry-") as d:
        root = pathlib.Path(d).resolve()
        harness.remove_on_exit(root)
        info = copy_real_config(root / "config" / "beam", host, speaker=REAL_SPEAKER or None, include_devmode=False)
        conf_file = pathlib.Path(d) / "config" / "beam" / "config"
        conf = conf_file.read_text()
        print(f"would test the TV called {info['name']} at {info['host']} (MAC {info['mac'] or 'not saved'})")
        spk = info["speaker"]
        if spk:
            print(f"and the Sonos called {spk['name']} at {spk['host']}: its volume and mute saved first and put "
                  "back after each test and at the end; only volume +-2 and mute/unmute are done to it")
        else:
            print("no speaker (BEAM_E2E_SPEAKER isn't set): the speaker journeys skip")
        print("scratch config:\n  " + conf.strip().replace("\n", "\n  "))
        print("copied: " + ", ".join(pathlib.Path(f).name for f in info["files"]))
        tvs, speakers = read_profile_files(conf_file)
        assert list(tvs) == [info["name"]], tvs
        assert list(speakers) == ([spk["name"]] if spk else []), speakers
        # the TV's link is made by the speaker journeys alone, in their own scratch config
        assert "sonos=" not in conf and "speaker=" not in conf and "BEAM_SPEAKER" not in conf
        contacted = [f"the TV {info['host']}"] + ([f"the Sonos {spk['host']} (port 1400)"] if spk else [])
        print(f"{'one speaker and' if spk else 'no speaker and'} no other device in it; the tests would contact "
              f"{' and '.join(contacted)}; nothing was contacted")


def prepare():
    """Before the sealed network: warm the Python LG simulator and soco-cli's
    dependencies, and resolve the staged native Sonos simulator."""
    argv = lg.sim_argv()
    p = subprocess.run([*argv, "--help"], capture_output=True, text=True, timeout=300, check=False)
    if p.returncode:
        raise SystemExit(f"the LG simulator can't start: {p.stderr.strip()}")
    sim_binary("sonos-sim")
    if not soco_cli():
        print(f"e2e: uv couldn't fetch {SOCO_CLI}: the journeys through soco-cli will skip", file=sys.stderr)


if __name__ == "__main__":
    if sys.argv[1:] == ["--dry-run-real-config"]:
        dry_run_real_config()
    elif sys.argv[1:] == ["--prepare"]:
        prepare()
    else:
        print(__doc__)
