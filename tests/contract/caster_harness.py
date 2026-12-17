"""What the caster's contract tests (test_caster.py, test_caster_media.py) share: a scratch home
with beam and cast installed in it, TVs to cast to, and stand-ins for ffmpeg, ffprobe and yt-dlp.

The caster is .local/bin/cast today, in Python, with a background service of its own. The tests
use it as its users do: `beam cast ...`, `cast ...`, the service's control socket (the bar, the
Mac app, the media keys and the web remote are its clients) and its HTTP server (the TV is).
They check what each prints, its exit code, the files it leaves and what the TV was told.

  BEAM_IMPL=python (the default)  the Python cast (BEAM_CAST_IMPL=python), until it's gone
  BEAM_IMPL=go                    the Go one: .local/bin/cast runs the beam-core beside it, a copy
                                  of the one tested, so that an upgrade can change it

WHAT IS REAL. The TVs are simulators (tests/sim): they fetch what they're told to play, each from
its own address, and keep a clock. ffmpeg, ffprobe and yt-dlp are stand-ins (tests/stubs/
media_tools.py), so that a test says what a video is and sees what the caster decided to do with
it, without one; the tests of the real ones are in test_caster_media.py. `beam`, which the service
runs to find and wake a TV, is a stand-in too that notes each run.

TIME. The service looks at the TV once a second, and some of its own waits are longer (it leaves a
TV alone for 8 seconds after handing it a video). No test sleeps for a while and then looks: each
waits until something is so, with a limit far above what it takes.
"""
import contextlib
import json
import os
import pathlib
import random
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
MEDIA_TOOLS = ROOT / "tests" / "stubs" / "media_tools.py"
sys.path[:0] = [str(HERE), str(MEDIA_TOOLS.parent), str(ROOT / "tests" / "sim")]
import dlna_sim  # noqa: E402
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
import media_tools  # noqa: E402,F401

GO = harness.IMPL == "go"
# Whether beam-core has the caster. An explicit switch, not a probe: C5 of #215 set it.
CASTER_IN_GO = True
LINUX = sys.platform.startswith("linux")
# What the bash beam needs on its PATH for `beam cast`
TOOLS = ("bash", "sh", "env", "jq", "sed", "head", "mktemp", "cat", "rm", "readlink", "dirname", "tr", "grep", "ls",
         "sleep", "mkdir", "sort", "nice")
IDLE = {"state": "idle", "message": "", "index": -1, "title": "", "queue": [], "position": 0, "duration": 0}
# A loopback address nothing answers on: a TV that's off
OFF = "127.250.250.250"


def wait_for(pred, what, timeout=45):
    """pred()'s value once it's true."""
    end = time.monotonic() + timeout
    while True:
        v = pred()
        if v:
            return v
        if time.monotonic() > end:
            raise AssertionError(f"waited {timeout}s for {what}")
        time.sleep(0.05)


def renderer(name="DLNA TV"):
    """A DLNA TV (dlna_sim.Renderer) on a free address of its own: Linux has all of 127.0.0.0/8;
    elsewhere there's 127.0.0.1 alone, when its port 1900 is free."""
    rnd = random.Random()
    hosts = [f"127.{rnd.randint(64, 249)}.{rnd.randint(0, 255)}.{rnd.randint(1, 254)}" for _ in range(50)] \
        if LINUX else ["127.0.0.1"]
    for host in hosts:
        try:
            return dlna_sim.Renderer(host, name)
        except OSError:
            continue
    lg.skip_or_fail("a DLNA simulator needs a free port 1900 on a loopback address")


def alive(pid):
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    if LINUX:   # a process that has ended and nobody has waited for yet isn't running
        try:
            return pathlib.Path(f"/proc/{pid}/stat").read_text().rpartition(")")[2].split()[0] != "Z"
        except OSError:
            return False
    return True


class CasterHome(harness.Home):
    """A scratch HOME with beam and cast installed in it, and videos to cast."""

    def __init__(self):
        super().__init__()
        self.install = self.root.resolve() / "install"
        (self.install / "bin").mkdir(parents=True)
        (self.install / "share").mkdir()
        (self.install / "share" / "beam").symlink_to(harness.SHARE)
        # With interpreters that are there: a Nix build has no /usr/bin/env
        for name, interpreter in (("beam", shutil.which("bash")), ("cast", sys.executable)):
            copy = self.install / "bin" / name
            shutil.copy2(ROOT / ".local" / "bin" / name, copy)
            copy.write_bytes(f"#!{interpreter}\n".encode() + copy.read_bytes().partition(b"\n")[2])
        for tool in ("python3", *TOOLS):
            found = sys.executable if tool == "python3" else shutil.which(tool)
            if found:
                (self.bin / tool).symlink_to(found)
        (self.bin / "cast").symlink_to(self.install / "bin" / "cast")
        # The service's beam: `beam tv host` says the TV's address, and every run is noted with
        # the TV it was for. What else it runs does nothing (beam-exit: the status it ends with).
        self.beam_log = self.root / "beam-runs"
        self.hosts = self.root / "tv-hosts"
        self.hosts.mkdir()
        self.script("beam", f'printf "%s|%s\\n" "${{BEAM_TV-}}" "$*" >> "{self.beam_log}"\n'
                            f'if [ "$*" = "tv host" ]; then cat "{self.hosts}/${{BEAM_TV:-current}}" 2>/dev/null; exit; fi\n'
                            f'[ "$*" != "tv youtube --stdin" ] || cat >> "{self.beam_log}"\n'
                            f'[ ! -e "{self.root}/beam-exit" ] || exit "$(cat "{self.root}/beam-exit")"')
        self.tools_dir = self.root / "tools"
        self.tools_dir.mkdir()
        for tool in ("ffmpeg", "ffprobe", "yt-dlp"):
            self.script(tool, f'exec "{sys.executable}" -I -S "{MEDIA_TOOLS}" "{self.tools_dir}" {tool} "$@"')
        # A Unix socket's path has room for 104 bytes on macOS and 108 on Linux: in a long
        # TMPDIR the runtime folder is beside the scratch home, and in /tmp only if that's too long
        self.run_tmp = None
        run = self.root / "run"
        for base in (None, "/tmp"):
            if len(str(run / "cast" / "control.sock")) <= 100:
                break
            if self.run_tmp:
                self.run_tmp.cleanup()
            self.run_tmp = tempfile.TemporaryDirectory(prefix="bcr-", dir=base)
            harness.remove_on_exit(self.run_tmp.name)
            run = pathlib.Path(self.run_tmp.name) / "run"
        run.mkdir(mode=0o700)
        self.runtime = run / "cast"
        self.sock = self.runtime / "control.sock"
        self.state_dir = self.root / "state" / "cast"
        self.port = harness.free_port()
        self.env.update(PATH=str(self.bin), LANG="C.UTF-8", XDG_RUNTIME_DIR=str(run), DLNA_PORT=str(self.port),
                        CAST_HWENC="off", BEAM_NO_CORE="1")
        if GO:   # a copy: upgraded() changes it
            shutil.copy2(harness.core(), self.install / "bin" / "beam-core")
        else:
            self.env.update(BEAM_CAST_IMPL="python")
        # No test reaches the internet, even one that goes wrong: HTTPS goes to a proxy that isn't
        # there. Plain HTTP, the TVs' and this service's, goes straight.
        self.env.update(https_proxy=lg.DEAD_PROXY, HTTPS_PROXY=lg.DEAD_PROXY)
        self.videos = self.root.resolve() / "Videos"
        self.videos.mkdir()

    def script(self, name, text):
        path = self.bin / name
        path.unlink(missing_ok=True)
        path.write_text(f"#!/bin/sh\n{text}\n")
        path.chmod(0o755)

    def with_core(self):
        """beam-core beside cast, which sends to a Google Cast device through it (the Go one is
        beam-core itself)."""
        if not GO:
            (self.install / "bin" / "beam-core").symlink_to(harness.core())

    def program(self):
        """The file the service runs from: the one an upgrade changes."""
        return self.install / "bin" / ("beam-core" if GO else "cast")

    def cleanup(self):
        self.end()
        harness.release_port(self.port)
        super().cleanup()
        if self.run_tmp:
            self.run_tmp.cleanup()

    # ---------- what there is to cast, and to ----------

    def video(self, name, content=None, probe=None):
        """A video's path. Its content is nothing a player knows; probe is what ffprobe says of
        it (by default an H.264 MP4 of ten minutes, which the TV plays as it is)."""
        path = self.videos / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(content if content is not None else f"the video {name}\n".encode() * 64)
        if probe is not None:
            plan = self.plan()
            self.set_plan(probe={**plan.get("probe", {}), path.name: probe})
        return str(path)

    def plan(self):
        try:
            return json.loads((self.tools_dir / "plan.json").read_text())
        except FileNotFoundError:
            return {}

    def set_plan(self, **changes):
        """What the stand-ins for ffmpeg, ffprobe and yt-dlp do from now on (media_tools.py)."""
        tmp = self.tools_dir / "plan.tmp"
        tmp.write_text(json.dumps({**self.plan(), **changes}))
        tmp.replace(self.tools_dir / "plan.json")

    def tool_runs(self, tool=None):
        try:
            rows = [json.loads(line) for line in (self.tools_dir / "runs").read_text().splitlines()]
        except FileNotFoundError:
            return []
        return [r for r in rows if tool in (None, r["tool"])]

    def tvs(self, *rows, current=None):
        """The settings' TVs: (name, "kind host options") each; the first is the current one."""
        for f in self.hosts.iterdir():
            f.unlink()
        lines = [f"BEAM_TV={current or rows[0][0]}"] if rows else []
        for name, line in rows:
            lines.append(f'BEAM_TV_{name}="{line}"')
            words = line.split()
            if len(words) > 1:
                (self.hosts / name).write_text(words[1] + "\n")
        self.config.write_text("\n".join(lines) + "\n")

    def beam_runs(self, but_host=True):
        """The service's runs of beam: "TV|arguments" each."""
        try:
            runs = self.beam_log.read_text().splitlines()
        except FileNotFoundError:
            return []
        return [r for r in runs if not (but_host and r.endswith("|tv host"))]

    # ---------- the caster ----------

    def argv(self, tool):
        if tool == "cast":
            return [sys.executable, "-B", str(self.bin / "cast")]
        if tool in ("beam-cast", "installed-beam"):
            return [str(self.install / "bin" / "beam"), *(["cast"] if tool == "beam-cast" else [])]
        return super().argv(tool)

    def ask(self, request, timeout=30):
        """One request on the service's control socket, as its clients make one; its answer."""
        with self.connect(timeout) as s:
            s.sendall(request if isinstance(request, bytes) else (json.dumps(request) + "\n").encode())
            with s.makefile("rb") as f:
                return json.loads(f.readline())

    def connect(self, timeout=30):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        s.settimeout(timeout)
        try:
            s.connect(str(self.sock))
        except OSError:
            s.close()
            raise
        return s

    def pid(self):
        """The service's process, as it says itself; None when none answers."""
        try:
            return self.ask({"cmd": "hello"})["pid"]
        except (OSError, ValueError):
            return None

    def daemon_log(self):
        try:
            return (self.state_dir / "daemon.log").read_text()
        except FileNotFoundError:
            return ""

    def beam_text(self):
        """beam's log (beam logs): the caster's lines in it."""
        try:
            return (self.root / "state" / "beam" / "beam.log").read_text()
        except FileNotFoundError:
            return ""

    def saved(self, name):
        """queue.json or positions.json."""
        try:
            return json.loads((self.state_dir / name).read_text())
        except FileNotFoundError:
            return None

    def mine(self, pid):
        """Whether this process was started with this home (Linux; elsewhere its word is taken)."""
        try:
            return f"HOME={self.root}".encode() in pathlib.Path(f"/proc/{pid}/environ").read_bytes().split(b"\0")
        except OSError:
            return not LINUX

    def signal(self, sig):
        """Sends the service, and nothing else, a signal; its process id, or None with no service.
        The computer may have a caster of its user's, whose process no test may ever reach."""
        pid = self.pid()
        if not pid or not self.mine(pid):
            return None
        try:
            os.kill(pid, sig)
        except ProcessLookupError:
            pass
        return pid

    def services(self):
        """Every service process of this home. There can be more than the one that answers: of several
        clients at once each starts one, and those that lose the port end when they find it taken."""
        script = str(self.program())
        if not LINUX:   # the Go one is "cast daemon", whatever runs it: this home's is in its environment,
            # which -E puts after the arguments, and so only for it
            rows = subprocess.run(["ps", "-axwwE" if GO else "-axww", "-o", "pid=", "-o", "args="], capture_output=True,
                                  text=True, check=True, timeout=30).stdout.splitlines()
            if GO:   # HOME= anywhere in it, the last too
                home = re.compile(rf"(?:^| )HOME={re.escape(str(self.root))}(?: |$)")
                return [int(r.split()[0]) for r in rows if r.split()[1:3] == ["cast", "daemon"] and home.search(r)]
            return [int(r.split()[0]) for r in rows if r.endswith(f" {script} daemon")]
        pids = []
        for d in pathlib.Path("/proc").iterdir():
            try:
                if not d.name.isdigit():
                    continue
                cmd = (d / "cmdline").read_bytes()
                ours = cmd == b"cast\0daemon\0" and os.readlink(d / "exe") == script if GO \
                    else cmd.endswith(f"\0{script}\0daemon\0".encode())
                if ours and self.mine(int(d.name)):
                    pids.append(int(d.name))
            except OSError:   # ended meanwhile, or another user's
                pass
        return pids

    def end(self):
        """No service from here on: neither the one that answers nor one still starting, which
        would have the port, and the next test's service not, once this one is gone."""
        pid = self.signal(signal.SIGKILL)

        def none_left():
            left = self.services()
            for p in left:
                with contextlib.suppress(ProcessLookupError):
                    os.kill(p, signal.SIGKILL)
            return not left and not (pid and alive(pid))
        wait_for(none_left, "the services to be gone")

    def reset(self):
        """As just installed: no service, nothing remembered, no videos, no TV."""
        self.end()
        for d in (self.runtime, self.state_dir, self.root / "state" / "beam", self.videos, self.tools_dir):
            shutil.rmtree(d, ignore_errors=True)
        self.videos.mkdir()
        self.tools_dir.mkdir()
        self.beam_log.unlink(missing_ok=True)
        (self.root / "beam-exit").unlink(missing_ok=True)
        self.tvs()


class Watcher:
    """`cast watch`: the states it printed (states), read as they come."""

    def __init__(self, case, home, env=None):
        self.proc = home.popen("cast", "watch", env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
                               start_new_session=True)
        harness.reap_on_exit(self.proc)
        case.addCleanup(self.close)
        self.states = []
        self.reader = threading.Thread(target=self._read, daemon=True)
        self.reader.start()

    def _read(self):
        for line in self.proc.stdout:
            self.states.append(json.loads(line))

    def close(self):
        harness.stop_group(self.proc)
        self.reader.join(10)
        self.proc.stdout.close()
        self.proc.stderr.close()


class CasterTestCase(unittest.TestCase):
    """A home with one DLNA TV, living, its simulator in self.tv. Each test starts with no service."""

    TVS = ("living",)

    @classmethod
    def setUpClass(cls):
        if GO and not CASTER_IN_GO:
            raise unittest.SkipTest("beam-core has no caster yet (Go core phase 8, #215): the Python cast does it")
        if len(cls.TVS) > 1 and not LINUX:
            raise unittest.SkipTest("several TVs need addresses of their own in 127.0.0.0/8 (Linux)")
        cls.home = CasterHome()
        cls.addClassCleanup(cls.home.cleanup)
        cls.sims = {}
        for name in cls.TVS:
            cls.sims[name] = renderer(f"{name} TV")
            cls.addClassCleanup(cls.sims[name].close)
        cls.tv = cls.sims[cls.TVS[0]]

    def setUp(self):
        self.home.reset()
        self.home.tvs(*[(name, f"dlna {sim.host}") for name, sim in self.sims.items()])
        for sim in self.sims.values():
            sim.set({"clear": True, "refuse": False, "power": "on"})
        self.addCleanup(self.home.end)

    def cast(self, *args, env=None, input=None, tool="cast"):
        # tool "beam-cast": `beam cast <args>`
        kw = {"input": input} if input is not None else {"stdin": subprocess.DEVNULL}
        p = self.home.run(tool, *args, env=env, text=True, encoding="utf-8", **kw)
        return p

    def ok(self, *args, out="", err="", **kw):
        """cast <args> exits 0 and prints exactly out and err."""
        p = self.cast(*args, **kw)
        self.assertEqual((p.returncode, p.stdout, p.stderr), (0, out, err),
                         f"cast {args}; daemon.log:\n{self.home.daemon_log()}")
        return p

    def fails(self, *args, err, out="", **kw):
        """cast <args> exits 1 and says exactly `cast: err`."""
        p = self.cast(*args, **kw)
        self.assertEqual((p.returncode, p.stdout, p.stderr), (1, out, f"cast: {err}\n"), f"cast {args}")
        return p

    def status(self):
        p = self.cast("status", "--json")
        self.assertEqual((p.returncode, p.stderr), (0, ""))
        return json.loads(p.stdout)

    def until(self, timeout=45, **want):
        """The status, once these fields of it are so (asked on the socket, as cast status does).
        A function is asked about the field's value."""
        last = {}

        def so():
            last.clear()
            last.update(self.home.ask({"cmd": "status"})["state"])
            return all(w(last.get(k)) if callable(w) else last.get(k) == w for k, w in want.items())
        try:
            wait_for(so, "", timeout)
        except AssertionError:
            self.fail(f"waited {timeout}s for {want}; the status is {last}\ndaemon.log:\n{self.home.daemon_log()}")
        return dict(last)

    def play(self, *args, **want):
        """cast play <args>, until it plays."""
        self.ok("play", *args)
        return self.until(**{"state": "playing", **want})

    def clock_stands(self):
        """The TV stays at the second it starts at, or is sought to, so that a place is exactly
        what it should be however slow the computer is."""
        avt = self.tv.avt
        avt.position = lambda: avt.pos_base
        self.addCleanup(delattr, avt, "position")   # back to the simulator's own

    def actions(self, tv=None):
        """What the TV's player was told, without the questions."""
        return [a for a in (tv or self.tv).state()["actions"] if not a.startswith("Get")]

    def ends(self, tv=None, near=0):
        """The TV's player stops by itself (near: the clock's place, in seconds, when it does)."""
        avt = (tv or self.tv).avt
        with avt.lock:
            avt.transport, avt.pos_base = "STOPPED", near
