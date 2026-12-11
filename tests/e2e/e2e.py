"""What the end-to-end tests share: a scratch install of Beam, the TV they drive, and in
real mode the TV's state, saved before and put back after.

The journeys (test_journeys.py) run the real entry point, `beam`, as a user would, and check
what a user sees: beam's own output, and the TV's state. Each runs twice: with beam-core
beside beam (the Go beam does what it has and hands the rest back), and with BEAM_NO_CORE=1
(the bash beam and the Python tools alone).

Two targets:

  the simulator (default)  tests/sim/lgtv_sim.py on a loopback address of its own, as the
                           only TV in a scratch config; the tests also read its state
  a real LG TV             only with BEAM_E2E_REAL=1 and BEAM_E2E_HOST=<the TV's address>.
                           The TV's line and pairing key are copied from your config into a
                           scratch one (no speaker, no other TV); its power, volume, mute and
                           what's on screen are saved first and put back at the end, even
                           after a failure or Ctrl-C. State is read back through beam itself.

Every run has a scratch HOME and XDG folders: the real ~/.config/beam is never read, except
in real mode, once, to copy the TV's line and key out of it. In simulator mode nothing may
reach past loopback: HTTP and HTTPS go to a proxy that isn't there (loopback is reached
directly), mDNS answers nothing, the PATH holds only the tools named here (not systemd-run,
so a sleep timer is a process of the test's own), and Wake-on-LAN can only happen inside
tests/e2e/run's network namespace, which has no way out: only there does the scratch config
have the simulator's MAC, so outside it nothing (not even the cast service waking a TV that
doesn't answer) can broadcast a wake packet, and the Wake-on-LAN journey skips.

In real mode the TV's state is put back after each test (volume, mute, what's on screen)
and at the end (all of it, power too: a TV that was off, or in standby with Quick Start+,
is turned off again and never woken for that; one still booting from a wake is waited for,
a minute, and turned off; Screen Off, the panel dark but the TV on, is put back as such). A signal (SIGINT, SIGTERM, SIGHUP) puts it
back and then ends the run at once, so no later test touches the TV.

  tests/e2e/run                                   the simulator, in its own network namespace
  python3 -B -m unittest discover -s tests/e2e    the same, without the namespace (no WoL)
  BEAM_E2E_REAL=1 BEAM_E2E_HOST=192.168.1.20 python3 -B -m unittest discover -s tests/e2e -v
  python3 tests/e2e/e2e.py --dry-run-real-config  real mode's config copy, into a temp folder,
                                                  printing what it would contact; connects to nothing
"""
import atexit
import ipaddress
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
import threading
import time
import unittest

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parents[1]
sys.path.insert(0, str(ROOT / "tests" / "contract"))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402

SHARE = harness.SHARE
BIN = ROOT / ".local" / "bin"
sys.path.insert(0, str(SHARE))
import tvcommon  # noqa: E402

REAL_HOST = os.environ.get("BEAM_E2E_HOST", "").strip()
REAL_ASKED = os.environ.get("BEAM_E2E_REAL") == "1"
REAL = REAL_ASKED and bool(REAL_HOST)   # both, or it's the simulator
NETNS = os.environ.get("BEAM_E2E_NETNS") == "1"     # set by tests/e2e/run, inside its namespace
STRICT = lg.STRICT
SIM_MAC = "02:00:00:00:00:20"
# Power states of a TV that's off but may still answer (Quick Start+), as beam status reports them
STANDBY = re.compile(r"standby|suspend|^off$", re.I)   # not "Screen Off": that's on, the panel dark
LATE_BOOT = int(os.environ.get("BEAM_E2E_LATE_BOOT", "60"))   # how long restore waits for a TV still waking
TV_NAME = "living"
# What beam and the tools run with: nothing else from this computer is on their PATH. Not
# systemd-run (a sleep timer would be a unit in your real user manager), notify-send, xdg-open,
# wl-copy, hyprctl or omarchy-*; nor any installed Beam tool.
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "tail", "mktemp", "cat", "rm", "readlink", "dirname", "basename",
         "tr", "grep", "ls", "sleep", "mkdir", "sort", "column", "awk", "cut", "wc", "date", "id", "stat", "touch",
         "mv", "cp", "chmod", "uname", "timeout", "kill", "ps", "ffmpeg", "ffprobe", "yt-dlp", "ssh")
# Beam's tools for other kinds of TV: never what these tests should reach
FENCED = ("samsungtv", "androidtv", "cectv", "tv-screen", "chromecast", "sonos", "systemd-run")
IMPLS = ("go", "bash")

def is_loopback(host):
    try:
        return ipaddress.ip_address(host).is_loopback
    except ValueError:
        return False


def beam_commands():
    """beam's own command words (its is_command), which never name a TV."""
    m = re.search(r"is_command\(\) \{\n\s*\[\[ \$1 == @\(([^)]*)\)", (BIN / "beam").read_text())
    return set(m.group(1).split("|"))


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def port_free(port):
    with socket.socket() as s:
        try:
            s.bind(("", port))
            return True
        except OSError:
            return False


_core = None
_core_failed = None


def beam_core():
    """beam-core ($BEAM_CORE, or built from core/ once), or None when there's no Go here."""
    global _core, _core_failed
    if _core or _core_failed:
        return _core
    try:
        _core = harness.core()
    except unittest.SkipTest as e:
        _core_failed = str(e)
    return _core


class Install:
    """A scratch HOME with Beam installed in it, as install.sh lays it out: bin/beam (a copy,
    so its beam-core is the one beside it), bin/beam-core, the tools beside them, share/beam."""

    def __init__(self, target):
        self.tmp = tempfile.TemporaryDirectory(prefix="beam-e2e-")
        self.root = pathlib.Path(self.tmp.name).resolve()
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
        self.bin_dir.mkdir(parents=True)
        (inst / "share").mkdir()
        (inst / "share" / "beam").symlink_to(SHARE)
        self.beam_path = self.bin_dir / "beam"
        shutil.copy2(BIN / "beam", self.beam_path)
        os.utime(self.beam_path, (0, 0))   # beam runs a beam-core only if it's not older than beam
        if beam_core():
            (self.bin_dir / "beam-core").symlink_to(beam_core())
        for tool in ("cast", "dlna"):
            (self.bin_dir / tool).symlink_to(BIN / tool)
        # lgtv notes each run, so a test can tell the Go beam did a command itself
        self.lgtv_log = self.root / "lgtv-runs"
        lgtv = self.bin_dir / "lgtv"
        lgtv.write_text(f'#!/bin/sh\necho "$*" >> "{self.lgtv_log}"\nexec "{BIN / "lgtv"}" "$@"\n')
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
        for tool in FENCED:
            (self.tools / tool).write_text(f'#!/bin/sh\necho "{tool}: not reached in the e2e tests" >&2\nexit 99\n')
            (self.tools / tool).chmod(0o755)
        keep = ("LANG", "LC_ALL", "TMPDIR", "TERM")
        self.env = {k: v for k, v in os.environ.items() if k in keep}
        self.env.update(
            PATH=f"{self.bin_dir}{os.pathsep}{self.tools}", HOME=str(self.root),
            XDG_CONFIG_HOME=str(self.root / "config"), XDG_STATE_HOME=str(self.root / "state"),
            XDG_DATA_HOME=str(self.root / "share"), XDG_CACHE_HOME=str(self.root / "cache"),
            XDG_RUNTIME_DIR=str(self.runtime), XDG_PICTURES_DIR=str(self.pictures),
            PYTHONDONTWRITEBYTECODE="1", **lg.uv_dirs())
        if NETNS:
            self.env["UV_OFFLINE"] = "1"   # what uv needs was fetched before the namespace
        self.target = target
        target.configure(self)

    def cleanup(self):
        try:
            self.run("cast", "quit", impl="bash", timeout=30)   # the cast service, if a test started it
        except (OSError, subprocess.SubprocessError) as e:
            print(f"e2e: cast quit: {e}", file=sys.stderr, flush=True)
        finally:
            self.tmp.cleanup()

    def write_config(self, text):
        self.config.write_text(text)

    def run(self, *args, impl="go", env=None, input=None, timeout=90, text=True):
        """beam <args>, as the user runs it. impl "bash" sets BEAM_NO_CORE=1."""
        e = {**self.env, **(env or {})}
        if impl == "bash":
            e["BEAM_NO_CORE"] = "1"
        return subprocess.run([str(self.beam_path), *map(str, args)], capture_output=True, env=e, input=input,
                              timeout=timeout, cwd=self.root, check=False, text=text)

    def popen(self, *args, impl="go", env=None, **kw):
        e = {**self.env, **(env or {})}
        if impl == "bash":
            e["BEAM_NO_CORE"] = "1"
        return subprocess.Popen([str(self.beam_path), *map(str, args)], env=e, cwd=self.root, **kw)

    def lgtv_runs(self):
        try:
            return self.lgtv_log.read_text().splitlines()
        except FileNotFoundError:
            return []

    def status(self, impl="go"):
        """beam status --json's TV, or fails."""
        p = self.run("status", "--json", impl=impl)
        if p.returncode:
            raise AssertionError(f"beam status --json: {p.returncode} {p.stderr}")
        return json.loads(p.stdout)["tv"]

    def check_sandbox(self):
        """The scratch home is all beam can see: no real config, no real TV."""
        for k in ("BEAM_TV", "LGTV_HOST", "BEAM_SPEAKER", "BEAM_SONOS", "CAST_HOST"):
            assert k not in self.env, f"{k} leaked into the test environment"
        for k in ("HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR"):
            assert pathlib.Path(self.env[k]).resolve().is_relative_to(self.root), f"{k} isn't in the scratch home"
        if not REAL:
            tvs = tvcommon.tvs(tvcommon.read_settings(self.config))
            assert tvs, "no TV in the scratch config"
            for tv in tvs.values():
                assert is_loopback(tv.get("host", "")), f"the scratch config points past loopback: {tv}"


# ---------- the simulator ----------

class SimTarget:
    """tests/sim/lgtv_sim.py as the TV called living, with its DLNA renderer (for beam
    cast) and, inside tests/e2e/run's namespace, its Wake-on-LAN listener."""

    real = False

    def __init__(self):
        lg.python_lgtv()   # the Python lgtv can start (or the tests skip), with what uv needs
        if not shutil.which("jq"):
            lg.skip_or_fail("beam needs jq")
        try:
            self.sim = lg.Sim("--dlna", "--mac", SIM_MAC, *(("--wol",) if NETNS else ()))
        except RuntimeError as e:
            lg.skip_or_fail(str(e))
        self.host = self.sim.host
        assert is_loopback(self.host), self.host
        self.second = None

    def configure(self, inst):
        self.inst = inst
        # HTTPS (YouTube, developer.lge.com) goes to a proxy that isn't there, so no test reaches the
        # internet even one that goes wrong; loopback is reached directly
        inst.env.update(https_proxy=lg.DEAD_PROXY, HTTPS_PROXY=lg.DEAD_PROXY, http_proxy=lg.DEAD_PROXY,
                        HTTP_PROXY=lg.DEAD_PROXY, DLNA_PORT=str(free_port()),
                        LGTV_DEVMODE_URL=f"http://{self.host}:1817")   # LG's Developer Mode server, simulated
        self.no_proxy()
        self.write_config()

    def no_proxy(self):
        hosts = ",".join(["127.0.0.1", "localhost", self.host] + ([self.second.host] if self.second else []))
        self.inst.env.update(no_proxy=hosts, NO_PROXY=hosts)

    def write_config(self, *extra, current=TV_NAME):
        # The MAC only inside the namespace: without it nothing can send a wake packet
        mac = f" mac={SIM_MAC}" if NETNS else ""
        lines = [f"BEAM_TV={current}\n", f'BEAM_TV_{TV_NAME}="lg {self.host}{mac}"\n', *extra]
        self.inst.write_config("".join(lines))

    def pair(self):
        p = self.inst.run("tv", "pair", impl="bash")
        if p.returncode:
            raise AssertionError(f"pairing with the simulator: {p.returncode} {p.stdout} {p.stderr}")

    def reset(self):
        self.sim.reset()
        self.sim.set(app=lg.LIVETV)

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
        for s in (self.second, self.sim):
            if s:
                s.stop()


# ---------- a real TV ----------

def real_settings(home=None):
    """The real config and what the tools learned, merged as Beam merges them."""
    home = pathlib.Path(home or pathlib.Path.home())
    conf_dir = pathlib.Path(os.environ.get("XDG_CONFIG_HOME") or home / ".config") / "beam"
    state_dir = pathlib.Path(os.environ.get("XDG_STATE_HOME") or home / ".local" / "state") / "beam"
    learned = tvcommon.read_settings(state_dir / "learned")
    conf = tvcommon.read_settings(conf_dir / "config")
    out = learned | conf
    for key in learned.keys() & conf.keys():
        if key.startswith("BEAM_TV_"):
            out[key] = tvcommon.format_tv(tvcommon.merge_tv(tvcommon.parse_tv(learned[key]), tvcommon.parse_tv(conf[key])))
    return conf_dir, out


def copy_real_config(dest_config_dir, host, home=None):
    """The LG TV at host, copied from the real config into dest_config_dir: its line alone
    (kind, address, MAC; no speaker, no Sonos), its pairing key and its Developer Mode token.
    Every other TV and speaker is left out. Returns {"name", "host", "mac", "files"}."""
    conf_dir, s = real_settings(home)
    tvs = tvcommon.tvs(s)
    found = [tv for tv in tvs.values() if tv.get("kind") == "lg" and tv.get("host") == host]
    if not found:
        known = ", ".join(f"{n} ({t.get('kind')} {t.get('host')})" for n, t in tvs.items()) or "none"
        raise SystemExit(f"no LG TV at {host} in {conf_dir / 'config'} (known: {known})")
    tv = found[0]
    name = tv["name"]
    key = conf_dir / "keys" / f"{name}.lg-client-key"
    if not key.is_file():
        raise SystemExit(f"{name} has no pairing key ({key}); pair it with beam first")
    dest = pathlib.Path(dest_config_dir)
    (dest / "keys").mkdir(parents=True, exist_ok=True, mode=0o700)
    line = f"lg {host}" + (f" mac={tv['mac']}" if tv.get("mac") else "")
    (dest / "config").write_text(f'BEAM_TV={name}\nBEAM_TV_{name}="{line}"\n')
    files = [dest / "config"]
    for suffix in ("lg-client-key", "lg-devmode-token"):
        src = conf_dir / "keys" / f"{name}.{suffix}"
        if src.is_file():
            out = dest / "keys" / src.name
            fd = os.open(out, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
            with os.fdopen(fd, "wb") as f:
                f.write(src.read_bytes())
            files.append(out)
    return {"name": name, "host": host, "mac": tv.get("mac", ""), "files": [str(f) for f in files]}


class Unrestorable(Exception):
    pass


class RealTarget:
    """A real LG TV: its state is saved before the first test and put back after each test
    (volume, mute, what's on screen) and after the last (all of it), and on a failure, an
    exception, exit, or SIGINT/SIGTERM/SIGHUP, which then end the run at once."""

    real = True

    def __init__(self):
        if not shutil.which("jq"):
            raise unittest.SkipTest("beam needs jq")
        lg.python_lgtv()
        self.host = REAL_HOST
        self.second = None
        self.saved = None
        self.restored = False
        self.lock = threading.Lock()

    def configure(self, inst):
        self.inst = inst
        self.info = copy_real_config(inst.config_dir, self.host)
        global TV_NAME
        TV_NAME = self.info["name"]
        # The port `beam firewall` opens, so the TV can fetch what's cast; unless it's taken
        # (your own cast service): then the cast tests skip
        inst.env["DLNA_PORT"] = "8765"
        self.cast_port_free = port_free(8765)

    def write_config(self, *extra, current=None):
        line = f"lg {self.host}" + (f" mac={self.info['mac']}" if self.info["mac"] else "")
        name = self.info["name"]
        self.inst.write_config(f"BEAM_TV={current or name}\nBEAM_TV_{name}=\"{line}\"\n" + "".join(extra))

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
        signal.signal(signum, signal.SIG_IGN)
        print(f"\ne2e: {signal.Signals(signum).name}: putting the TV back, then stopping", file=sys.stderr, flush=True)
        try:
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

    def step(self, what, *args, timeout=90, impl="go"):
        """One beam command of the restore; raises Unrestorable(what) when it fails."""
        try:
            p = self.inst.run(*args, timeout=timeout, impl=impl)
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
        """Volume, mute and what's on screen: after each test, so one test's changes don't
        pile up into the next."""
        if not self.saved or self.restored:
            return
        failed = []
        try:
            if not self.on_now():   # a power test that failed may have left it off
                self.step("wake the TV", "on")
                self.wait_on(True)
        except Unrestorable as e:
            print(f"e2e: after the test, couldn't wake the TV: {e}", file=sys.stderr, flush=True)
            return
        failed += self.put_back(self.saved)
        if failed:
            print("e2e: after the test, couldn't put back: " + "; ".join(failed), file=sys.stderr, flush=True)

    def put_back(self, s):
        """App, volume and mute, each on its own; the steps that failed."""
        failed = []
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
            if self.restored or not self.saved:
                return
            self.restored = True
        s = self.saved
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
                                                            impl="bash", timeout=30))
        attempt("stop casting", lambda: self.step("stop casting", "cast", "quit", impl="bash", timeout=30))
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
            print("e2e: COULDN'T PUT THE TV BACK as it was. Failed: " + "; ".join(failed) + f". It was: {s}",
                  file=sys.stderr, flush=True)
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
        target = RealTarget() if REAL else SimTarget()
        inst = None
        try:
            inst = Install(target)
            inst.check_sandbox()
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
        target.stop()
    finally:
        inst.cleanup()


def wait_for(fn, timeout=20, what="the condition"):
    return lg.wait_for(fn, timeout=timeout, what=what)


def dry_run_real_config():
    """Real mode's config copy, into a temp folder: prints what the tests would contact."""
    host = REAL_HOST
    if not host:
        conf_dir, s = real_settings()
        lgs = [t for t in tvcommon.tvs(s).values() if t.get("kind") == "lg"]
        if not lgs:
            raise SystemExit(f"no LG TV in {conf_dir / 'config'}")
        host = lgs[0]["host"]
        print(f"(BEAM_E2E_HOST isn't set: using the first LG TV in the config, {host})")
    with tempfile.TemporaryDirectory(prefix="beam-e2e-dry-") as d:
        info = copy_real_config(pathlib.Path(d) / "config" / "beam", host)
        conf = (pathlib.Path(d) / "config" / "beam" / "config").read_text()
        print(f"would test the TV called {info['name']} at {info['host']} (MAC {info['mac'] or 'not saved'})")
        print("scratch config:\n  " + conf.strip().replace("\n", "\n  "))
        print("copied: " + ", ".join(pathlib.Path(f).name for f in info["files"]))
        others = [n for n, t in tvcommon.tvs(tvcommon.read_settings(pathlib.Path(d) / "config" / "beam" / "config")).items()
                  if n != info["name"]]
        assert not others, others
        assert "sonos=" not in conf and "speaker=" not in conf and "BEAM_SPEAKER" not in conf and "BEAM_SONOS" not in conf
        print("no speaker and no other device in it; nothing was contacted")


def prepare():
    """What tests/e2e/run does before it enters its network namespace, where there's no
    network: uv fetches what lgtv and the simulator need."""
    lg.python_lgtv()
    argv = lg.sim_argv()
    p = subprocess.run([*argv, "--help"], capture_output=True, text=True, timeout=300, check=False)
    if p.returncode:
        raise SystemExit(f"the LG simulator can't start: {p.stderr.strip()}")


if __name__ == "__main__":
    if sys.argv[1:] == ["--dry-run-real-config"]:
        dry_run_real_config()
    elif sys.argv[1:] == ["--prepare"]:
        prepare()
    else:
        print(__doc__)
