"""cast's background service from another install (#95): a client replaces it, an idle one whose
files are gone exits by itself, and one of this build is left alone. Temporary sockets and folders
only: nothing here reaches the real service, its socket or the real settings."""
import contextlib
import importlib.util
import io
import json
import os
import pathlib
import shutil
import signal
import subprocess
import sys
import tempfile
import textwrap
import time
import unittest
from importlib.machinery import SourceFileLoader
from unittest import mock
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

sys.dont_write_bytecode = True
ROOT = pathlib.Path(__file__).resolve().parents[1]
# Short: a Unix socket's path has room for 104 bytes on macOS, where $TMPDIR alone takes 50
_SANDBOX = tempfile.mkdtemp(prefix="bcs-", dir="/tmp" if os.path.isdir("/tmp") else None)
SANDBOX_ENV = {"XDG_CONFIG_HOME": os.path.join(_SANDBOX, "config"), "XDG_STATE_HOME": os.path.join(_SANDBOX, "state"),
               "XDG_RUNTIME_DIR": os.path.join(_SANDBOX, "run"), "XDG_CACHE_HOME": os.path.join(_SANDBOX, "cache")}
os.makedirs(SANDBOX_ENV["XDG_RUNTIME_DIR"], mode=0o700)


def load_cast():
    with mock.patch.dict(os.environ, SANDBOX_ENV):  # its socket path is a sandbox one from the start
        path = str(ROOT / ".local" / "bin" / "cast")
        spec = importlib.util.spec_from_loader("cast_service", SourceFileLoader("cast_service", path))
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
    return mod


cast = load_cast()
assert cast.SOCK.startswith(_SANDBOX)
BUILD_CHECK = cast.BUILD_CHECK
PEER_KNOWN = hasattr(cast.socket, "SO_PEERCRED")

# A service on a socket that answers the way the test says. hello=None: an older cast that doesn't know
# hello (it answers with an error, from its player thread); "silent": one that never answers.
FAKE = textwrap.dedent('''
    import json, os, socket, sys
    sock, mode, state = sys.argv[1], sys.argv[2], sys.argv[3]
    if os.path.exists(sock):
        os.unlink(sock)
    srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    srv.bind(sock)
    srv.listen(8)
    open(sock + ".ready", "w").close()
    while True:
        c, _ = srv.accept()
        line = c.makefile().readline()
        if not line:  # a client that connected and went (the connection kept for a command)
            c.close()
            continue
        cmd = json.loads(line).get("cmd")
        if mode == "silent":
            continue  # keeps the connection open, never answers, never quits (until SIGTERM)
        if cmd == "quit":
            os._exit(0)
        if cmd == "hello" and mode != "old":
            r = json.loads(mode)
            r.setdefault("state", state)
            r.setdefault("pid", os.getpid())
        elif cmd == "hello":
            r = {"error": "unknown command 'hello'", "state": {"state": state, "queue": []}}
        else:
            r = {"ok": True, "state": {"state": state, "queue": []}}
        try:
            c.sendall((json.dumps(r) + "\\n").encode())
        except OSError:
            pass
        c.close()
''')


class ServiceFromAnotherInstall(unittest.TestCase):
    """The client's side, against stand-in services."""

    def setUp(self):
        self.dir = tempfile.mkdtemp(prefix="s-", dir=_SANDBOX)
        self.sock = os.path.join(self.dir, "control.sock")
        self.fake = os.path.join(self.dir, "fake.py")
        pathlib.Path(self.fake).write_text(FAKE)
        self.procs = []
        for p in (mock.patch.object(cast, "SOCK", self.sock), mock.patch.object(cast, "HELLO_TIMEOUT", 1),
                  mock.patch.object(cast, "STOP_WAIT", 1)):
            p.start()
            self.addCleanup(p.stop)
        self.started = []
        p = mock.patch.object(cast, "start_service", side_effect=lambda: self.started.append(1) or "fresh")
        p.start()
        self.addCleanup(p.stop)

    def tearDown(self):
        for proc in self.procs:
            if proc.poll() is None:
                proc.kill()
            proc.wait()
        shutil.rmtree(self.dir, ignore_errors=True)

    def serve(self, mode, state="idle"):
        proc = subprocess.Popen([sys.executable, "-I", self.fake, self.sock, mode, state])
        self.procs.append(proc)
        deadline = time.time() + 10
        while not os.path.exists(self.sock + ".ready"):
            self.assertLess(time.time(), deadline, "the stand-in service didn't start")
            time.sleep(0.05)
        os.unlink(self.sock + ".ready")
        return proc

    def reach(self, cmd):
        err = io.StringIO()
        with contextlib.redirect_stderr(err):
            s, replaced = cast.reach(start=cmd not in ("status", "quit"), cmd=cmd)
        if s not in (None, "fresh"):
            s.close()
        return s, replaced, err.getvalue()

    def same(self):
        return json.dumps({"ok": True, "script": cast.SCRIPT, "build": cast.build_id()})

    def other(self, script="/nonexistent/old-install/.local/bin/cast"):
        return json.dumps({"ok": True, "script": script, "build": "0123456789abcdef", "host": "192.0.2.40",
                           "tv": "living"})

    def test_an_old_service_that_doesnt_know_hello_is_replaced(self):
        old = self.serve("old")
        s, replaced, err = self.reach("next")
        self.assertEqual(s, "fresh")
        self.assertEqual(replaced["state"], "idle")
        self.assertEqual(old.wait(5), 0)  # it quit when asked
        self.assertEqual(err, "")  # nothing was playing: nothing to say

    def test_one_that_never_answers_is_terminated(self):
        stuck = self.serve("silent")
        s, _, _ = self.reach("next")
        self.assertEqual(s, "fresh")
        self.assertEqual(stuck.wait(5), -signal.SIGTERM)

    def test_a_service_of_this_build_is_left_alone(self):
        same = self.serve(self.same(), state="playing")
        for cmd in ("play", "add", "status", "next"):
            s, replaced, err = self.reach(cmd)
            self.assertNotIn(s, (None, "fresh"), cmd)
            self.assertEqual((replaced, err), ({}, ""), cmd)
        self.assertIsNone(same.poll())
        self.assertEqual(self.started, [])

    def test_a_moved_install_is_replaced_while_idle(self):
        old = self.serve(self.other(), state="stopped")
        s, replaced, _ = self.reach("status")  # even status, which doesn't start one: the queue shows again
        self.assertEqual((s, replaced["state"]), ("fresh", "stopped"))
        self.assertEqual(old.wait(5), 0)

    def test_while_playing_only_play_and_add_replace_it(self):
        playing = self.serve(self.other(), state="playing")
        for cmd in ("status", "watch", "pause", "next"):
            s, replaced, err = self.reach(cmd)
            self.assertNotIn(s, (None, "fresh"), cmd)
            self.assertIn("out of date (its install is gone)", err)
            self.assertIn("restarts at the next `cast play`", err)
        self.assertIsNone(playing.poll())
        s, replaced, err = self.reach("play")
        self.assertEqual((s, replaced["state"]), ("fresh", "playing"))
        self.assertEqual((replaced["host"], replaced["tv"]), ("192.0.2.40", "living"))
        self.assertIn("restarting the background service (its install is gone)", err)
        self.assertEqual(playing.wait(5), 0)

    def test_a_service_another_client_just_started_isnt_stopped(self):
        # Two clients found the old one; the other stopped it and started ours first
        fresh = self.serve(self.same())
        cast.stop_service(fresh.pid + 100000)  # the old service's pid, gone now
        self.assertIsNone(fresh.poll())

    def test_quit_goes_to_whichever_service_it_is(self):
        self.serve(self.other(), state="idle")
        s, replaced, _ = self.reach("quit")
        self.assertNotIn(s, (None, "fresh"))
        self.assertEqual(replaced, {})

    def add_after_replacing(self, old):
        sent = []

        def send(s, cmd, args=(), opts=None):
            sent.append((cmd, opts))
            return {"ok": True}
        with mock.patch.object(cast, "reach", return_value=("fresh", old)), \
                mock.patch.object(cast, "connect", return_value="fresh"), mock.patch.object(cast, "send", send):
            cast.request("add", ["/v/b.mkv"], {"host": "192.0.2.50", "tv": "bedroom"})
        return sent

    def test_add_after_replacing_a_playing_service_carries_on_first_on_its_own_tv(self):
        # `beam -t bedroom cast add` while the living room plays: that video goes on in the living
        # room (#104 review), and only the add names the bedroom
        sent = self.add_after_replacing({"state": "playing", "host": "192.0.2.40", "tv": "living"})
        self.assertEqual(sent, [("resume", {"host": "192.0.2.40", "tv": "living"}),
                                ("add", {"host": "192.0.2.50", "tv": "bedroom"})])

    def test_a_service_casting_over_google_cast_carries_on_over_google_cast(self):
        # Greptile on #75: without via, the resume would pick DLNA for a Chromecast
        sent = self.add_after_replacing({"state": "playing", "host": "192.0.2.40", "tv": "living", "via": "chromecast"})
        self.assertEqual(sent[0], ("resume", {"host": "192.0.2.40", "tv": "living", "via": "chromecast"}))
        # One from before via said only its TV: that TV's line says how
        with mock.patch.object(cast, "tv_via", return_value="chromecast") as tv_via:
            sent = self.add_after_replacing({"state": "playing", "host": "192.0.2.40", "tv": "living"})
        tv_via.assert_called_once_with("living")
        self.assertEqual(sent[0], ("resume", {"host": "192.0.2.40", "tv": "living", "via": "chromecast"}))
        sent = self.add_after_replacing({"state": "playing", "host": "192.0.2.40", "tv": "living", "via": "dlna"})
        self.assertEqual(sent[0], ("resume", {"host": "192.0.2.40", "tv": "living"}))

    def test_an_old_service_that_didnt_say_its_tv_resumes_on_the_usual_one(self):
        sent = self.add_after_replacing({"state": "playing"})  # from before hello: no host
        self.assertEqual(sent[0], ("resume", {}))
        self.assertEqual(sent[1][0], "add")

    def test_replacing_an_idle_service_sends_only_the_add(self):
        self.assertEqual([c for c, _ in self.add_after_replacing({"state": "idle"})], ["add"])

    def test_the_build_changes_with_the_files(self):
        d = tempfile.mkdtemp(dir=self.dir)
        f = os.path.join(d, "cast")
        pathlib.Path(f).write_text("one")
        before = cast.build_id([f])
        self.assertEqual(before, cast.build_id([f]))
        pathlib.Path(f).write_text("two!")
        self.assertNotEqual(before, cast.build_id([f]))
        os.unlink(f)
        self.assertNotEqual(before, cast.build_id([f]))


class Installed(unittest.TestCase):
    """The real `cast`, its service included, run from a copy of the install in a temporary folder, on
    a free port."""

    TOOLS = ("cast", "dlna")

    def setUp(self):
        self.dir = tempfile.mkdtemp(prefix="i-", dir=_SANDBOX)
        self.bin = os.path.join(self.dir, "inst", ".local", "bin")
        os.makedirs(self.bin)
        for tool in self.TOOLS:
            shutil.copy2(ROOT / ".local" / "bin" / tool, self.bin)
        shutil.copytree(ROOT / ".local" / "share" / "beam", os.path.join(self.dir, "inst", ".local", "share", "beam"))
        self.env = {k: v for k, v in os.environ.items() if not k.startswith(("CAST_", "BEAM_", "DLNA_"))}
        # the Python cast's own service, until it's gone: Go's is the contract tests' (test_caster.py)
        self.env.update({"HOME": self.dir, "DLNA_PORT": "0", "BEAM_NO_DISCOVERY": "1", "BEAM_CAST_IMPL": "python",
                         "XDG_CONFIG_HOME": os.path.join(self.dir, "config"),
                         "XDG_STATE_HOME": os.path.join(self.dir, "state"),
                         "XDG_CACHE_HOME": os.path.join(self.dir, "cache"),
                         "XDG_RUNTIME_DIR": os.path.join(self.dir, "run")})
        os.makedirs(self.env["XDG_RUNTIME_DIR"], mode=0o700)
        self.sock = os.path.join(self.env["XDG_RUNTIME_DIR"], "cast", "control.sock")
        self.addCleanup(self.stop_all)

    def stop_all(self):
        pid = self.pid()
        if pid:
            with contextlib.suppress(OSError):
                os.kill(pid, signal.SIGKILL)
        shutil.rmtree(self.dir, ignore_errors=True)

    def cast(self, *args):
        r = subprocess.run([sys.executable, "-B", os.path.join(self.bin, "cast"), *args], env=self.env, check=False,
                           capture_output=True, text=True, timeout=60)
        if r.returncode:
            log = pathlib.Path(self.env["XDG_STATE_HOME"], "cast", "daemon.log")
            self.fail(f"{r.stderr}\n{log.read_text() if log.exists() else 'no daemon.log'}")
        return r

    def pid(self):
        """The service's process, as the kernel tells it; None when nothing answers on the socket."""
        with mock.patch.object(cast, "SOCK", self.sock):
            s = cast.open_socket()
        if s is None:
            return None
        try:
            return cast.peer_pid(s)
        finally:
            s.close()

    def wait_exit(self, pid, secs):
        deadline = time.time() + secs
        while time.time() < deadline:
            try:
                os.kill(pid, 0)
            except ProcessLookupError:
                return True
            time.sleep(0.2)
        return False


class RealService(Installed):
    @unittest.skipUnless(PEER_KNOWN or sys.platform == "darwin", "can't see the peer")
    def test_this_builds_service_stays_and_a_rebuilt_one_is_replaced(self):
        self.cast("stop")  # starts the service; with nothing playing, stop is harmless
        first = self.pid()
        self.assertTrue(first)
        self.cast("status", "--json")
        self.cast("stop")
        self.assertEqual(self.pid(), first)  # the same build: left alone
        script = pathlib.Path(self.bin, "cast")
        script.write_text(script.read_text() + "\n# upgraded\n")  # an upgrade in place
        self.cast("stop")
        second = self.pid()
        self.assertTrue(second)
        self.assertNotEqual(second, first)
        self.assertTrue(self.wait_exit(first, 10))
        self.cast("quit")

    @unittest.skipUnless(PEER_KNOWN or sys.platform == "darwin", "can't see the peer")
    def test_an_idle_service_whose_install_is_gone_exits_by_itself(self):
        self.cast("stop")
        pid = self.pid()
        self.assertTrue(pid)
        shutil.rmtree(os.path.join(self.dir, "inst"))  # the checkout was moved, or an upgrade removed it
        self.assertTrue(self.wait_exit(pid, BUILD_CHECK + 20), "the service kept running")
        log = pathlib.Path(self.env["XDG_STATE_HOME"], "cast", "daemon.log").read_text()
        self.assertIn("this install of cast is gone or was upgraded", log)


class WithoutBeamCore(Installed):
    """A video sent, from the command to the service's error, where beam-core is missing or from before
    the Google Cast helper (a git pull without ./install.sh): what's said is what to install."""

    TOOLS = ("cast", "dlna", "beam")
    NO_CORE = "casting to a Google Cast device is in beam-core, which isn't installed beside "

    def setUp(self):
        super().setUp()
        path = os.path.join(self.dir, "path")
        os.mkdir(path)
        beam = pathlib.Path(path, "beam")   # through bash: a build sandbox may have no /usr/bin/env
        beam.write_text(f'#!/bin/sh\nexec bash "{self.bin}/beam" "$@"\n')
        beam.chmod(0o755)
        self.env["PATH"] = path + os.pathsep + os.environ["PATH"]
        self.video = os.path.join(self.dir, "a.mp4")
        pathlib.Path(self.video).write_bytes(b"")   # never read: the TV comes first
        self.config = pathlib.Path(self.env["XDG_CONFIG_HOME"], "beam", "config")
        self.config.parent.mkdir(parents=True)

    def tv(self, line):
        self.config.write_text(f'BEAM_TV=den\nBEAM_TV_den="{line}"\n')

    def core(self, script):
        core = pathlib.Path(self.bin, "beam-core")
        core.write_text(f"#!/bin/sh\n{script}\n")
        core.chmod(0o755)

    def error(self):
        """What the service says went wrong with the video."""
        deadline = time.time() + 20   # waking a TV takes 48 s
        while time.time() < deadline:
            st = json.loads(self.cast("status", "--json").stdout)
            if st["state"] == "error":
                return st["message"]
            time.sleep(0.1)
        self.fail(f"no error in 20 s: {st}")

    def test_a_cast_device(self):
        self.tv("chromecast 127.250.250.250")
        self.cast("play", self.video)
        self.assertIn(self.NO_CORE, self.error())
        self.env["BEAM_TV"] = "den"   # beam -t den cast
        self.cast("play", self.video)
        self.assertIn(self.NO_CORE, self.error())

    def test_a_cast_device_with_a_beam_core_from_before(self):
        self.tv("chromecast 127.250.250.250")
        self.core('[ "$1" = --api ] && echo 3 || exit 127')
        self.cast("play", self.video)
        self.assertIn("beam-core is too old to cast to a Google Cast device; rebuild it", self.error())

    @unittest.skipUnless(shutil.which("jq"), "beam needs jq")
    def test_an_android_tv_isnt_woken_for_it(self):
        self.tv("androidtv 127.250.250.250 cast=yes")
        for script, said in ((None, self.NO_CORE), ('[ "$1" = --api ] && echo 3 || exit 127', "beam-core is too old to cast")):
            with self.subTest(script=script):
                if script:
                    self.core(script)
                self.cast("play", self.video)
                self.assertIn(said, self.error())

    @unittest.skipUnless(shutil.which("jq"), "beam needs jq")
    def test_a_tv_whose_address_only_beam_core_knows(self):
        self.tv("lg 127.250.250.250")
        self.cast("play", self.video)
        err = self.error()
        self.assertTrue(err.startswith("can't find the TV: "), err)
        self.assertIn("beam-core, which isn't installed beside ", err)
        self.env["BEAM_TV"] = "den"   # said by the command then: the service isn't asked
        with self.assertRaisesRegex(AssertionError, "can't find the address of the TV 'den': .*beam-core, which isn't installed"):
            self.cast("play", self.video)


if __name__ == "__main__":
    unittest.main()
