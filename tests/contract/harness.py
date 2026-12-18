"""A scratch home and the binary used by each subprocess contract test.

Test the packaged executable with BEAM_BIN=/absolute/path/to/beam, or build the checkout's
Go program when BEAM_BIN is unset. Tests compare stdout and stderr byte for byte, exit status,
and what loopback simulators or stand-ins received.

What a test run starts must not outlive it, even when it's killed outright (SIGKILL, or a
harness's timeout): reap_on_exit() and Home hand it to a watchdog process that cleans up
once this process is gone, however it went.
"""
import atexit
import fcntl
import os
import pathlib
import pty
import random
import re
import select
import shlex
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import termios
import threading
import time
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]
if signal.getsignal(signal.SIGINT) == signal.SIG_IGN:
    # A run in a script's background ignores SIGINT, and what it starts would too: the tests
    # that send beam one need it to count
    signal.signal(signal.SIGINT, signal.default_int_handler)
if signal.getsignal(signal.SIGHUP) == signal.SIG_IGN:
    # Under nohup: this run goes on ignoring it, and what it starts doesn't
    signal.signal(signal.SIGHUP, lambda *_: None)

_beam = None


def said(log):
    """What each line of beam.log says, without its time, component, level and process id: a
    secret is looked for in that, as a short one (a PIN, a pairing code) may be in a pid."""
    return re.sub(r"(?m)^\S+ \S+ [A-Z]+ \[\d+\] ", "", log)


def beam_binary():
    """The packaged executable under test, or the checkout's binary built in scratch space."""
    global _beam
    if _beam:
        return _beam
    if "BEAM_BIN" in os.environ:
        binary = pathlib.Path(os.environ["BEAM_BIN"]).expanduser().resolve()
        if not binary.is_file() or not os.access(binary, os.X_OK):
            raise RuntimeError(f"BEAM_BIN is not an executable file: {binary}")
        _beam = str(binary)
        return _beam
    go = shutil.which("go")
    if not go:
        msg = "contracts need Go (or BEAM_BIN=path/to/beam)"
        if os.environ.get("BEAM_CONTRACT_STRICT"):
            raise AssertionError(msg)
        raise unittest.SkipTest(msg)
    tmp = tempfile.mkdtemp(prefix="beam-contract-binary-")
    atexit.register(shutil.rmtree, tmp, ignore_errors=True)
    out = pathlib.Path(tmp) / "beam"
    subprocess.run([go, "build", "-o", str(out), "./cmd/beam"], cwd=ROOT / "core", check=True,
                   timeout=600, env={**os.environ, "CGO_ENABLED": "0", "GOPROXY": "off"})
    _beam = str(out)
    return _beam


def command_words():
    """The canonical Go command words used by the executable, for frontend source checks."""
    cli = (ROOT / "core" / "internal" / "cli" / "cli.go").read_text()
    table = re.search(r"var commandWords = \[\]string\{(.*?)\}", cli, re.S)
    if table is None:
        raise AssertionError("Beam's commandWords table has moved")
    return set(re.findall(r'"([^"]*)"', table.group(1)))


def install_beam(path):
    """A private installation at path (tests may replace it without touching BEAM_BIN)."""
    path = pathlib.Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(beam_binary(), path)
    return path


def runs(log):
    """The runs a shim noted in log."""
    try:
        return pathlib.Path(log).read_text().splitlines()
    except FileNotFoundError:
        return []



# How a process is told apart from a later one that gets its number: its start time, from
# /proc on Linux and from ps elsewhere (macOS, the BSDs). None when it isn't running, or
# can't be told; then nothing is killed on its say-so. Shared by the watchdog (below), which
# runs it as source, and this module.
STARTED = r"""
def started(pid):
    if os.path.isdir("/proc/self"):
        try:
            with open(f"/proc/{pid}/stat", "rb") as f:
                return f.read().rpartition(b")")[2].split()[19].decode()
        except (OSError, IndexError):
            return None
    try:
        out = subprocess.run(["ps", "-o", "lstart=", "-p", str(pid)], capture_output=True, text=True,
                             timeout=10, check=False).stdout.strip()
    except (OSError, subprocess.SubprocessError):
        return None
    return out or None
"""
_started_ns = {"os": os, "subprocess": subprocess}
exec(STARTED, _started_ns)   # this module's own source, just above
started = _started_ns["started"]

# The watchdog: a process of its own (its own session, so a Ctrl-C or a kill of this run's
# process group doesn't reach it) that reads what to clean up from a pipe. When the pipe
# closes, which is when this process ends however it ends, it SIGKILLs each process group
# still registered, and on Linux every process of this user whose HOME is a scratch home it
# was given (a cast service or a sleep timer leaves its group for a session of its own, and
# so does what `beam web` starts; they all keep HOME).
#
# Lines: "g PGID START" registers a group, "f PGID" forgets it (stop_group, and e2e once it
# has reaped a run), "h PATH" adds a scratch home, "d PATH" a folder to remove once those are ended. A group is killed only while its leader
# still runs with the START it was registered with: a group whose leader is gone, or can't
# be told apart from a new process that got its number, is left alone.
WATCHDOG = r"""
import os, shutil, signal, subprocess, sys
""" + STARTED + r"""

def has_home(pid, homes):
    try:
        with open(f"/proc/{pid}/environ", "rb") as f:
            return bool(set(f.read().split(b"\0")) & homes)
    except OSError:
        return False

def kill_with_home(pid, homes):
    # A pidfd pins the process first (Linux 5.3+): if it's gone by the time its HOME has
    # been read, the signal fails instead of reaching whatever got its number since
    if hasattr(os, "pidfd_open") and hasattr(signal, "pidfd_send_signal"):
        try:
            fd = os.pidfd_open(pid)
        except ProcessLookupError:
            return
        except OSError:
            fd = None   # no pidfds in this kernel: as below
        if fd is not None:
            try:
                if has_home(pid, homes):
                    signal.pidfd_send_signal(fd, signal.SIGKILL)
            except OSError:
                pass
            finally:
                os.close(fd)
            return
    if has_home(pid, homes):
        try:
            os.kill(pid, signal.SIGKILL)
        except OSError:
            pass

groups, homes, folders = {}, set(), []
for line in sys.stdin.buffer:
    kind, _, arg = line.rstrip(b"\n").partition(b" ")
    if kind == b"g":
        pgid, _, start = arg.partition(b" ")
        groups[int(pgid)] = start.decode()
    elif kind == b"f":
        groups.pop(int(arg), None)
    elif kind == b"h":
        homes.add(b"HOME=" + arg)
    elif kind == b"d":
        folders.append(arg)
for pgid, start in groups.items():
    if not start or started(pgid) != start:
        continue
    try:
        os.killpg(pgid, signal.SIGKILL)
    except OSError:
        pass
if homes and os.path.isdir("/proc"):
    me = os.getpid()
    for pid in os.listdir("/proc"):
        if pid.isdigit() and int(pid) != me:
            kill_with_home(int(pid), homes)
for folder in folders:
    shutil.rmtree(folder, ignore_errors=True)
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
                atexit.register(_end_watchdog, _watchdog)
            _watchdog.stdin.write(line.encode() + b"\n")
            _watchdog.stdin.flush()
        except OSError:   # it can't start, or it's gone: the cleanups at exit still run
            pass


def _end_watchdog(w):
    """At a normal exit (after the cleanups registered later, which run first): the watchdog
    sees its stdin close, ends what's still registered, and is waited for, so it isn't left
    running as the run ends."""
    try:
        w.stdin.close()
        w.wait(30)
    except (OSError, subprocess.TimeoutExpired):
        pass


def reap_on_exit(proc):
    """Kill proc's process group if this run ends while it's still registered. proc must lead
    a group of its own (Popen(..., start_new_session=True)): this run's own group is never
    killed. Once proc is reaped, forget(proc)."""
    try:
        pgid = os.getpgid(proc.pid)
    except OSError:   # over already
        return
    if pgid != proc.pid:
        raise ValueError("reap_on_exit needs a child that leads its own process group (start_new_session=True)")
    start = started(proc.pid)
    if start:   # one that can't be told apart from a later process isn't registered at all
        _tell_watchdog(f"g {proc.pid} {start}")


def forget(proc):
    """proc's group is over, or no longer this run's to end: the watchdog drops it."""
    _tell_watchdog(f"f {proc.pid}")


def stop_group(proc, timeout=10):
    """SIGTERM proc's process group (it leads one), then SIGKILL it if proc is still there
    after timeout seconds; wait for proc, and forget its group."""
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
    forget(proc)


def reap_home_on_exit(root):
    """Kill every process with HOME=root when this run ends (Linux)."""
    _tell_watchdog(f"h {root}")


def remove_on_exit(folder):
    """Remove this folder, which this run made, when the run ends, even killed, if it's still there."""
    _tell_watchdog(f"d {folder}")


class Home:
    """A scratch HOME with its own config and state folders, and the command lines to run
    each tool in it. The real ~/.config/beam is never read. Whatever still runs with this
    HOME when the test run ends, even killed, is killed too (reap_home_on_exit)."""

    def __init__(self):
        self.tmp = tempfile.TemporaryDirectory(prefix="beam-contract-")
        self.root = pathlib.Path(self.tmp.name)
        reap_home_on_exit(self.root)
        remove_on_exit(self.root)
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
        """Run the named Beam tool through a scratch copy of the packaged binary."""
        link = self.bin / tool
        if not link.exists():
            binary = self.root / "install" / "bin" / "beam"
            if not binary.exists():
                install_beam(binary)
            link.symlink_to(binary)
        return [str(link)]

    def run(self, tool, *args, env=None, timeout=60, **kw):
        return subprocess.run(self.argv(tool) + [str(a) for a in args], capture_output=True,
                              env={**self.env, **(env or {})}, timeout=timeout, cwd=self.root,
                              check=False, **kw)

    def popen(self, tool, *args, env=None, **kw):
        return subprocess.Popen(self.argv(tool) + [str(a) for a in args],
                                env={**self.env, **(env or {})}, cwd=self.root, **kw)


def terminal_settings(fd):
    """A terminal's settings, as a test compares them. PENDIN is left out: the BSD kernels
    (macOS) set it themselves whenever a terminal goes back to canonical mode, to say input
    is pending; it's the terminal's state, not a setting a program changes or restores."""
    attrs = termios.tcgetattr(fd)
    attrs[3] &= ~termios.PENDIN
    return attrs


# Runs its arguments in a terminal of their own (fd 0's, which becomes their controlling one),
# where a Ctrl-C reaches them all, and says how they ended. It stays until that's been read:
# on macOS the terminal goes when its session's leader does, with what's still unread.
IN_A_TERMINAL = """import fcntl, os, signal, subprocess, sys, termios
pid = os.fork()
if pid:
    sys.exit(os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1]))
os.setsid()
fcntl.ioctl(0, termios.TIOCSCTTY, 0)
signal.signal(signal.SIGINT, signal.SIG_IGN)
p = subprocess.Popen(sys.argv[1:], preexec_fn=lambda: signal.signal(signal.SIGINT, signal.SIG_DFL))
print("ended", p.wait(), flush=True)
termios.tcdrain(1)
"""


def in_a_terminal(case, text, env, cwd):
    """bash running text in a terminal of its own (its out ends with "ended <code>")."""
    return Terminal(case, [sys.executable, "-c", IN_A_TERMINAL, shutil.which("bash"), "-c", text], env, cwd)


def ctrl_c_ends_a_loop(case, argv, ready, env, cwd):
    """A Ctrl-C in the terminal where a script runs argv in a loop, once ready(terminal) has
    returned: argv ends by the signal, not only with exit 130, so the script ends too."""
    term = in_a_terminal(case, f'for i in 1 2 3; do {shlex.join(map(str, argv))}; echo "went on: $?"; done', env, cwd)
    ready(term)
    term.write(b"\x03")
    term.until(lambda: b"ended" in term.out or b"went on" in term.out, "the script to end")
    case.assertNotIn(b"went on", term.out)
    case.assertEqual(term.wait(), 0)
    case.assertIn(b"ended -2\r\n", term.out)
    return term


def ignoring(case, sigs, argv, env, cwd, **popen):
    """argv, with sigs ("INT HUP") ignored since its start: as nohup ignores SIGHUP, and a script
    SIGINT for what it runs in the background."""
    p = subprocess.Popen([shutil.which("bash"), "-c", f"trap '' {sigs}; exec \"$@\"", "bash", *map(str, argv)],
                         env=env, cwd=cwd, start_new_session=True, **popen)
    reap_on_exit(p)
    case.addCleanup(stop_group, p)
    return p


def outlives(case, p, *sigs):
    """p goes on after each of sigs, sent to its process group."""
    for sig in sigs:
        os.killpg(p.pid, sig)
    time.sleep(0.7)
    case.assertIsNone(p.poll(), "it ended by a signal ignored since its start")


class Terminal:
    """A program in a pseudo-terminal, as beam remote runs in one, and what it writes there
    (out). A thread reads the terminal from the start until the program has ended, as a real
    terminal does: on macOS a program that changes its terminal's settings with TCSADRAIN
    (tvcommon.py's remote), or is the last to close it, waits until its output has been read,
    so a test that stops reading after the last text it looks for can wait for ever.
    reads=False is a terminal nobody reads.

    The program runs in a process group of its own (a test's Ctrl-C goes to the group), but
    not a session of its own: on macOS a session leader's exit revokes its controlling
    terminal, and the test couldn't read the terminal's settings (restored()) after it."""

    def __init__(self, case, argv, env, cwd, reads=True, **popen):
        self.case = case
        self.out = bytearray()
        self.ended = threading.Event()
        self.master, self.slave = pty.openpty()
        self.before = terminal_settings(self.slave)   # before the program can have changed them
        case.addCleanup(self.close)
        self.p = None
        self.p = subprocess.Popen(argv, env=env, cwd=cwd, process_group=0,
                                  **{"stdin": self.slave, "stdout": self.slave, "stderr": self.slave, **popen})
        self.reader = threading.Thread(target=self._read, daemon=True)
        if reads:
            self.reader.start()

    def _read(self):
        while not self.ended.is_set():
            gone = self.p.poll() is not None   # before the look: what it wrote last is there by then
            try:
                if select.select([self.master], [], [], 0.1)[0]:
                    chunk = os.read(self.master, 4096)
                    if not chunk:
                        return
                    self.out.extend(chunk)
                elif gone:
                    return
            except OSError:
                return

    def until(self, cond, what, timeout=30):
        end = time.monotonic() + timeout
        while not cond():
            if time.monotonic() > end:
                self.case.fail(f"waited {timeout}s for {what}; the terminal shows {bytes(self.out)!r}")
            time.sleep(0.02)

    def wait_for(self, text, what=None, timeout=30):
        self.until(lambda: text in self.out, what or repr(text), timeout)

    def wait_raw(self):
        """Until the program has put the terminal in raw mode, which drops what was typed before."""
        self.until(lambda: not termios.tcgetattr(self.master)[3] & (termios.ICANON | termios.ECHO),
                   "the program to put the terminal in raw mode")

    def write(self, keys):
        os.write(self.master, keys)

    def wait(self, timeout=30):
        """The program's exit code, once it has ended and all it wrote is in out."""
        code = self.p.wait(timeout)
        if self.reader.ident:
            self.reader.join(timeout)
        return code

    def restored(self):
        """Whether the terminal has the settings it had before the program started."""
        return terminal_settings(self.slave) == self.before

    def hang_up(self):
        """The terminal goes away, as when its window is closed."""
        self.ended.set()
        if self.reader.ident:
            self.reader.join(5)
        if self.master is not None:
            os.close(self.master)
            self.master = None

    def close(self):
        if self.p and self.p.poll() is None:
            self.p.kill()
            self.p.wait()
        for f in (self.p.stdout, self.p.stderr) if self.p else ():
            if f:
                f.close()
        # The master first: closing the slave waits for a terminal that still has output to read
        if self.p:
            self.hang_up()
        else:
            os.close(self.master)
        os.close(self.slave)


# Where a system finds a port for an outgoing connection: 32768 and up on Linux, 49152 on macOS.
# One of those can be another program's again before the tool under test has it.
PORTS = range(20000, 32768)
_ports = {}   # each port this run has -> its lock file, open


def free_port():
    """A port for a tool under test to listen on, TCP and UDP (dlna uses one number for both):
    free, and no other test's, in this run or another at the same time, until release_port or
    the end of this run."""
    for port in random.Random().sample(PORTS, 200):
        if not _hold_port(port):
            continue
        with socket.socket() as t, socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as u:
            try:
                t.bind(("", port))
                u.bind(("", port))
                return port
            except OSError:   # some other program's
                release_port(port)
    raise RuntimeError("no free port")


def _port_lock(port):
    return os.path.join(tempfile.gettempdir(), f"beam-test-ports-{os.getuid()}", str(port))


def _hold_port(port):
    path = _port_lock(port)
    os.makedirs(os.path.dirname(path), mode=0o700, exist_ok=True)
    fd = os.open(path, os.O_RDWR | os.O_CREAT, 0o600)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        # The one who had it may have removed the file since it was opened here: a lock on that is none
        if os.path.samestat(os.fstat(fd), os.stat(path)):
            _ports[port] = fd
            return True
    except (BlockingIOError, FileNotFoundError):
        pass
    os.close(fd)
    return False


def release_port(port):
    """The port is anyone's again: what listened on it has ended."""
    fd = _ports.pop(port, None)
    if fd is not None:
        os.unlink(_port_lock(port))   # while it's held: another run's lock is then on a new file
        os.close(fd)


@atexit.register
def _release_ports():
    for port in list(_ports):
        release_port(port)
