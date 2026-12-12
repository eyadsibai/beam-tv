"""What the contract tests share: which implementation runs, and a scratch home for it.

The contract tests run a tool as a subprocess, the way beam, cast, the plugin and the Mac
app do, and check only what those callers see: stdout and stderr byte for byte, the exit
code, and what a stub on 127.0.0.1 received. They don't care which language answers, so
the same suite runs against each implementation:

  BEAM_IMPL=python (the default)  the Python tools in .local/share/beam
  BEAM_IMPL=go                    beam-core: $BEAM_CORE if set, else built here with `go build`

  BEAM_IMPL=go python3 -B -m unittest discover -s tests/contract -v

The dlna stub has a loopback address of its own (127.x.y.z) on Linux; elsewhere the dlna tests
skip when 127.0.0.1:1900 is taken, and BEAM_CONTRACT_STRICT=1 (CI) fails instead.

What a test run starts must not outlive it, even when it's killed outright (SIGKILL, or a
harness's timeout): reap_on_exit() and Home hand it to a watchdog process that cleans up
once this process is gone, however it went.
"""
import atexit
import os
import pathlib
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]
SHARE = ROOT / ".local" / "share" / "beam"
IMPL = os.environ.get("BEAM_IMPL", "python")
if IMPL not in ("python", "go"):
    raise SystemExit(f"BEAM_IMPL must be python or go, not {IMPL!r}")

_core = None


def core():
    """The beam-core binary to test: $BEAM_CORE, or one built from core/ into a temp folder."""
    global _core
    if _core:
        return _core
    if os.environ.get("BEAM_CORE"):
        _core = os.path.abspath(os.environ["BEAM_CORE"])  # linked from a scratch home: never relative
        return _core
    go = shutil.which("go")
    if not go:
        raise unittest.SkipTest("BEAM_IMPL=go needs Go (or BEAM_CORE=path/to/beam-core)")
    tmp = tempfile.mkdtemp(prefix="beam-core-")
    atexit.register(shutil.rmtree, tmp, ignore_errors=True)
    out = pathlib.Path(tmp) / "beam-core"
    subprocess.run([go, "build", "-o", str(out), "./cmd/beam-core"], cwd=ROOT / "core", check=True,
                   timeout=600)
    _core = str(out)
    return _core


# The watchdog: a process of its own (its own session, so a Ctrl-C or a kill of this run's
# process group doesn't reach it) that reads what to clean up from a pipe. When the pipe
# closes, which is when this process ends however it ends, it SIGKILLs each process group
# it was given, and on Linux every process of this user whose HOME is a scratch home it was
# given (a cast service or a sleep timer leaves its group for a session of its own, and so
# does what `beam web` starts; they all keep HOME). Lines: "g PGID START" and "h PATH".
# START is the group leader's start time (Linux; "-" elsewhere): a leader alive with another
# start time is a new process that got the number, and its group is left alone. One whose
# leader is gone keeps its number while any of it runs, so that number is still ours.
WATCHDOG = r"""
import os, signal, sys

def started(pid):
    try:
        with open(f"/proc/{pid}/stat", "rb") as f:
            return f.read().rpartition(b")")[2].split()[19].decode()
    except (OSError, IndexError):
        return None

groups, homes = {}, set()
for line in sys.stdin.buffer:
    kind, _, arg = line.rstrip(b"\n").partition(b" ")
    if kind == b"g":
        pgid, _, start = arg.partition(b" ")
        groups[int(pgid)] = start.decode()
    elif kind == b"h":
        homes.add(b"HOME=" + arg)
for pgid, start in groups.items():
    now = started(pgid)
    if start != "-" and now is not None and now != start:
        continue
    try:
        os.killpg(pgid, signal.SIGKILL)
    except OSError:
        pass
if homes and os.path.isdir("/proc"):
    me = os.getpid()
    for pid in os.listdir("/proc"):
        if not pid.isdigit() or int(pid) == me:
            continue
        try:
            with open(f"/proc/{pid}/environ", "rb") as f:
                env = set(f.read().split(b"\0"))
        except OSError:
            continue
        if env & homes:
            try:
                os.kill(int(pid), signal.SIGKILL)
            except OSError:
                pass
"""
_watchdog = None
_watchdog_lock = threading.Lock()


def _tell_watchdog(line):
    global _watchdog
    with _watchdog_lock:
        try:
            if _watchdog is None:
                _watchdog = subprocess.Popen([sys.executable, "-I", "-S", "-c", WATCHDOG], stdin=subprocess.PIPE,
                                             stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                             start_new_session=True)
            _watchdog.stdin.write(line.encode() + b"\n")
            _watchdog.stdin.flush()
        except OSError:   # it can't start, or it's gone: the cleanups at exit still run
            pass


def _start_time(pid):
    try:
        with open(f"/proc/{pid}/stat", "rb") as f:
            return f.read().rpartition(b")")[2].split()[19].decode()
    except (OSError, IndexError):
        return "-"


def reap_on_exit(proc):
    """Kill proc's process group when this run ends, whatever is left of it. proc must lead a
    group of its own (Popen(..., start_new_session=True)): this run's own group is never killed."""
    try:
        pgid = os.getpgid(proc.pid)
    except OSError:   # over already
        return
    if pgid != proc.pid:
        raise ValueError("reap_on_exit needs a child that leads its own process group (start_new_session=True)")
    _tell_watchdog(f"g {proc.pid} {_start_time(proc.pid)}")


def stop_group(proc, timeout=10):
    """SIGTERM proc's process group (it leads one), then SIGKILL it if proc is still there
    after timeout seconds; and wait for proc."""
    if proc.poll() is None:
        try:
            os.killpg(proc.pid, signal.SIGTERM)
        except OSError:
            pass
        try:
            proc.wait(timeout)
        except subprocess.TimeoutExpired:
            try:
                os.killpg(proc.pid, signal.SIGKILL)
            except OSError:
                pass
            proc.wait()


def reap_home_on_exit(root):
    """Kill every process with HOME=root when this run ends (Linux)."""
    _tell_watchdog(f"h {root}")


class Home:
    """A scratch HOME with its own config and state folders, and the command lines to run
    each tool in it. The real ~/.config/beam is never read. Whatever still runs with this
    HOME when the test run ends, even killed, is killed too (reap_home_on_exit)."""

    def __init__(self):
        self.tmp = tempfile.TemporaryDirectory(prefix="beam-contract-")
        self.root = pathlib.Path(self.tmp.name)
        reap_home_on_exit(self.root)
        self.config = self.root / "config" / "beam" / "config"
        self.config.parent.mkdir(parents=True)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        keep = ("PATH", "LANG", "LC_ALL", "TMPDIR", "SYSTEMROOT")
        self.env = {k: v for k, v in os.environ.items() if k in keep}
        self.env.update(HOME=str(self.root), XDG_CONFIG_HOME=str(self.root / "config"),
                        XDG_STATE_HOME=str(self.root / "state"), XDG_DATA_HOME=str(self.root / "share"),
                        XDG_CACHE_HOME=str(self.root / "cache"), PYTHONDONTWRITEBYTECODE="1",
                        BEAM_NO_DISCOVERY="1")   # no tool looks for a TV on the LAN (CONTRIBUTING.md)

    def cleanup(self):
        self.tmp.cleanup()

    def argv(self, tool):
        """The command line that runs `tool` (dlna or tvcommon) in this implementation."""
        if IMPL == "go":
            link = self.bin / tool
            if not link.exists():
                link.symlink_to(core())   # beam-core picks the tool from its name, as installed
            return [str(link)]
        script = SHARE / f"{tool}.py"
        if not script.exists():          # before the move to .local/share/beam
            script = ROOT / ".local" / "bin" / tool
        return [sys.executable, str(script)]

    def run(self, tool, *args, env=None, timeout=60, **kw):
        return subprocess.run(self.argv(tool) + [str(a) for a in args], capture_output=True,
                              env={**self.env, **(env or {})}, timeout=timeout, cwd=self.root,
                              check=False, **kw)

    def popen(self, tool, *args, env=None, **kw):
        return subprocess.Popen(self.argv(tool) + [str(a) for a in args],
                                env={**self.env, **(env or {})}, cwd=self.root, **kw)


def free_port():
    """A port free for both TCP and UDP on 127.0.0.1 (dlna uses one number for both)."""
    for _ in range(50):
        with socket.socket() as t:
            t.bind(("127.0.0.1", 0))
            port = t.getsockname()[1]
            with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as u:
                try:
                    u.bind(("", port))
                except OSError:
                    continue
            return port
    raise RuntimeError("no free port")
