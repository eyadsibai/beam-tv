"""beam pipe and beam remote on an LG TV: the bar's live connection, and the remote in a
terminal. Like test_beam_lg.py (whose scratch install and simulator these share), each test
runs the real `beam` against the LG simulator, with BEAM_IMPL=go: the bash beam with beam-core beside
it, which does them in Go. The tests check that nothing ran an lgtv.

Every run has a scratch HOME, config and state (lg_harness.Home), and no BEAM_TV or
LGTV_HOST from outside: nothing here can read the real config or reach a real TV.
"""
import os
import signal
import subprocess
import sys
import time
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import harness  # noqa: E402
import lg_harness as lg  # noqa: E402
import test_beam_lg as beam_lg  # noqa: E402
from lg_harness import LIVETV  # noqa: E402
from test_beam_lg import GO, BeamTestCase, unreachable  # noqa: E402

OPENED = (b'{"ready": true, "keyboard": false}\n', f'{{"app": "{LIVETV}", "grid": ""}}\n'.encode(),
          b'{"power": "Active"}\n')
LOST = b"lgtv: lost the connection to the TV\n"


class PipeCase(BeamTestCase):
    def start(self, *args, impl=None):
        """beam [args...] pipe, its stdin and stdout pipes; its stdout line by line."""
        env = dict(self.home.env)
        if (impl or ("go" if GO else "python")) == "python":
            env["BEAM_NO_CORE"] = "1"
        # a session of its own, so a test's Ctrl-C (SIGINT to the group) reaches only it
        p = subprocess.Popen([str(self.home.beam_path), *args, "pipe"], stdin=subprocess.PIPE,
                             stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=env, cwd=self.home.root,
                             start_new_session=True)
        self.addCleanup(self.reap, p)
        return p, lg.Lines(p.stdout)

    def reap(self, p):
        if p.poll() is None:
            p.kill()
        p.wait()
        for f in (p.stdin, p.stdout, p.stderr):
            if f and not f.closed:
                f.close()

    def send(self, p, *lines):
        for line in lines:
            p.stdin.write(line.encode() + b"\n")
        p.stdin.flush()

    def expect(self, lines, *want):
        for w in want:
            self.assertEqual(lines.next(), w if isinstance(w, bytes) else w.encode() + b"\n")

    def opened(self, *args):
        p, lines = self.start(*args)
        self.expect(lines, *OPENED)
        return p, lines

    def ended(self, p, code=0, err=b""):
        p.stdin.close()
        self.assertEqual(p.wait(15), code)
        self.assertEqual(p.stderr.read(), err)
        self.go_did_it()

    def go_did_it(self):
        if GO:   # the Go beam did it: the Python lgtv never ran
            self.assertEqual(self.home.lgtv_runs(), [], "beam pipe ran the Python lgtv")


class Pipe(PipeCase):
    def test_keys_pointer_and_text(self):
        p, lines = self.opened()
        self.send(p, "key up", "key Back", "move 3 -4", "move 2.6 1", "click", "scroll -5",
                  "text héllo", "del 2", "enter", "key")
        lg.wait_for(lambda: "ENTER" in self.sim.state()["keys"], what="enter")
        s = self.sim.state()
        self.assertEqual(s["keys"], ["UP", "BACK", "ENTER"])
        self.assertEqual(s["pointer"], [{"type": "move", "dx": "3", "dy": "-4", "down": "0"},
                                        {"type": "move", "dx": "2", "dy": "1", "down": "0"},
                                        {"type": "click"}, {"type": "scroll", "dx": "0", "dy": "-5"}])
        self.assertEqual(s["text"], "hél")
        self.ended(p)
        self.assertIsNone(lines.next(1))

    def test_bad_lines_are_ignored(self):
        p, lines = self.opened()
        self.send(p, "frob", "move x y", "del many", "scroll", "seek 10", "wake", "key down")
        lg.wait_for(lambda: self.sim.state()["keys"] == ["DOWN"], what="the key after the bad lines")
        self.ended(p)

    def test_what_changes_on_the_tv(self):
        p, lines = self.opened()
        self.sim.set(keyboard=True)
        self.expect(lines, '{"keyboard": true}')
        self.sim.set(keyboard=False)
        self.expect(lines, '{"keyboard": false}')
        self.sim.set(app="netflix")
        self.expect(lines, '{"app": "netflix", "grid": ""}')
        self.sim.set(app="cdp-30")
        self.expect(lines, '{"app": "cdp-30", "grid": "Plex"}')
        self.sim.set(power="Screen Off")
        self.expect(lines, '{"power": "Screen Off"}')
        self.send(p, "wake")
        self.expect(lines, '{"power": "Active"}')
        self.ended(p)

    def test_text_on_a_letter_grid(self):
        p, lines = self.opened()
        self.sim.set(app="amazon")
        self.expect(lines, '{"app": "amazon", "grid": "Prime Video"}')
        self.send(p, "text ab")
        # The simulator draws no grid: after three tries, what's in the bar's box didn't arrive
        self.expect(lines, '{"grid_left": 0, "grid_error": "open Prime Video\'s search first: its letter grid '
                           'isn\'t on the screen (2 typed in the box didn\'t reach the TV)"}')
        self.assertEqual(self.sim.state()["text"], "")
        self.ended(p)

    def test_the_tv_turning_off(self):
        p, lines = self.opened()
        self.sim.set(power="off")
        # On the way down a real TV says "Active Standby"; then the connection goes
        self.expect(lines, '{"power": "Active Standby"}')
        self.assertEqual(p.wait(15), 1)
        self.assertEqual(p.stderr.read(), LOST)
        self.go_did_it()

    def test_the_tv_off_is_said_at_once(self):
        # The bar's remote showed "Connecting..." for as long as connecting took to give up
        self.sim.set(power="off")
        p, lines = self.start()
        start = time.monotonic()
        self.assertEqual(lines.next(timeout=10), b'{"power": "off"}\n')
        self.assertLess(time.monotonic() - start, 5)   # not after the 14 s connect deadline
        self.assertEqual(p.wait(60), 1)
        self.assertRegex(p.stderr.read(), unreachable(self.sim.host))
        self.assertIsNone(lines.next(1))
        self.go_did_it()

    def test_the_tv_named_first(self):
        self.home.tvs(("living", f"lg {self.sim.host}"), ("bedroom", "lg 127.0.0.9"), current="bedroom")
        for args in (("living",), ("liv",), ("-t", "living")):
            with self.subTest(args=args):
                p, lines = self.opened(*args)
                self.send(p, "key home")
                lg.wait_for(lambda: self.sim.state()["keys"] == ["HOME"], what="the key")
                self.ended(p)
                self.sim.reset()


class CtrlC(PipeCase):
    """Ctrl-C ends the pipe and the remote at once, whatever they wait on: by the signal, where
    lgtv exited 130."""

    POINTER = "ssap://com.webos.service.networkinput/getPointerInputSocket"

    def interrupted(self, p, within=3):
        start = time.monotonic()
        os.killpg(p.pid, signal.SIGINT)   # as Ctrl-C in a terminal: the whole group
        self.assertEqual(p.wait(15), -signal.SIGINT if GO else 130)
        self.assertLess(time.monotonic() - start, within)

    def test_while_typing_on_a_letter_grid(self):
        p, lines = self.opened()
        self.sim.set(app="amazon")
        self.expect(lines, '{"app": "amazon", "grid": "Prime Video"}')
        self.send(p, "text abc")   # three tries over several seconds, without Ctrl-C
        time.sleep(1)
        self.interrupted(p)
        self.assertIsNone(lines.next(1))   # and no grid_error after it
        self.go_did_it()

    def test_while_the_tv_doesnt_answer(self):
        self.sim.set(unanswered=[self.POINTER])
        p, lines = self.start()
        time.sleep(2)   # connected, waiting on the pointer socket
        self.interrupted(p)
        self.assertIsNone(lines.next(1))
        self.go_did_it()

    def test_remote_while_the_tv_doesnt_answer(self):
        self.sim.set(unanswered=[self.POINTER])
        term = Terminal(self)
        term.wait_for(b"remote: arrows move", "the remote's help")
        time.sleep(1)
        self.interrupted(term.p)

    @unittest.skipUnless(GO, "lgtv exited 130, and the script went on")
    def test_a_script_stops_too(self):
        # (its terminal is the pipe's stdin: nothing is typed there but the Ctrl-C)
        harness.ctrl_c_ends_a_loop(self, [self.home.beam_path, "pipe"], lambda t: t.wait_for(b'"keyboard"'),
                                   self.home.env, self.home.root)
        self.assertRegex((self.home.state / "beam.log").read_text(),
                         r" ERROR \[\d+\] pipe: exit 130 in \S+ .*stopped by a signal\n\Z")

    def test_an_ignored_ctrl_c(self):
        # as a script's `beam pipe &` ignores it
        env = dict(self.home.env, **({} if GO else {"BEAM_NO_CORE": "1"}))
        p = harness.ignoring(self, "INT", [self.home.beam_path, "pipe"], env, self.home.root, stdin=subprocess.PIPE,
                             stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        self.addCleanup(self.reap, p)
        lines = lg.Lines(p.stdout)
        self.expect(lines, *OPENED)
        harness.outlives(self, p, signal.SIGINT)
        p.stdin.close()
        self.assertEqual((p.wait(30), p.stderr.read()), (0, b""))

    # A second Ctrl-C ending beam outright, even when the first didn't, is
    # core/internal/cli's TestASecondCtrlCEndsBeamOutright: every step here stops at the
    # first, so no test here can find beam still running after it.


class PipesTheSame(PipeCase):
    """beam pipe with a speaker linked, and beam tv pipe (the bar's), are the TV's own pipe."""

    def test_a_linked_speaker(self):
        self.home.tvs(("living", f"lg {self.sim.host} speaker=den"))
        with self.home.config.open("a") as f:
            f.write('BEAM_SPEAKER_den="heos 127.0.0.9"\n')
        p, lines = self.start()
        self.expect(lines, *OPENED)
        p.stdin.close()
        self.assertEqual((p.wait(30), p.stderr.read()), (0, b""))
        self.assertEqual(self.home.lgtv_runs(), [])

    def test_beam_tv_pipe(self):
        env = dict(self.home.env)
        p = subprocess.Popen([str(self.home.beam_path), "tv", "pipe"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                             stderr=subprocess.PIPE, env=env, cwd=self.home.root)
        self.addCleanup(self.reap, p)
        lines = lg.Lines(p.stdout)
        self.expect(lines, *OPENED)
        p.stdin.close()
        self.assertEqual(p.wait(30), 0)
        self.assertEqual(self.home.lgtv_runs(), [])


class Terminal(harness.Terminal):
    """beam [args...] remote in a pseudo-terminal, its stderr a pipe."""

    def __init__(self, case, *args, impl=None, **kw):
        env = dict(case.home.env)
        if (impl or ("go" if GO else "python")) == "python":
            env["BEAM_NO_CORE"] = "1"
        super().__init__(case, [str(case.home.beam_path), *args, "remote"], env, case.home.root,
                         stderr=subprocess.PIPE, **kw)


class Remote(BeamTestCase):
    def test_remote_needs_a_terminal(self):
        self.fails("remote", err=b"lgtv: remote needs a terminal\n")

    def test_the_tv_off(self):
        self.sim.set(power="off")
        self.fails("remote", err=unreachable(self.sim.host))

    def session(self, term):
        """A run through the modes; the sequence the TV got."""
        term.wait_for("🎮 remote keys".encode(), "the remote's prompt")
        for keys, want in ((b"\x1b[A", ["UP"]), (b"h", ["UP", "HOME"]), (b"+", ["UP", "HOME", "VOLUMEUP"])):
            term.write(keys)
            lg.wait_for(lambda w=want: self.sim.state()["keys"] == w, what=f"keys {want}")
        term.write(b"c")
        term.wait_for(b"mouse  (arrows move", "mouse mode")
        term.write(b"\x1b[C")
        lg.wait_for(lambda: {"type": "move", "dx": "30", "dy": "0", "down": "0"} in self.sim.state()["pointer"],
                    what="the pointer to move")
        term.write(b"\r")
        lg.wait_for(lambda: {"type": "click"} in self.sim.state()["pointer"], what="a click")
        term.write(b"c")   # back to remote keys
        time.sleep(0.3)
        term.write(b"\t")
        term.wait_for("⌨  typing, but no TV system keyboard".encode(), "typing mode")
        term.write(b"\t")
        time.sleep(0.3)
        term.write(b"q")
        self.assertEqual(term.wait(15), 0)
        self.assertEqual(term.p.stderr.read(), b"")
        return self.sim.state()

    def test_remote_in_a_terminal(self):
        term = Terminal(self)
        s = self.session(term)
        # The pointer is woken (a move of nothing) as mouse mode starts
        self.assertEqual(s["pointer"], [{"type": "move", "dx": "0", "dy": "0", "down": "0"},
                                        {"type": "move", "dx": "30", "dy": "0", "down": "0"}, {"type": "click"}])
        self.assertIn(b"remote: arrows move", term.out)
        self.assertTrue(term.restored(), "the terminal wasn't put back")
        if GO:
            self.assertEqual(self.home.lgtv_runs(), [], "beam remote ran the Python lgtv")

    def test_typing_on_the_tvs_keyboard(self):
        term = Terminal(self)
        term.wait_for("🎮 remote keys".encode(), "the remote's prompt")
        self.sim.set(keyboard=True)
        term.wait_for("⌨  typing on the TV".encode(), "typing mode")
        term.write("héllo".encode())
        lg.wait_for(lambda: self.sim.state()["text"] == "héllo", what="the text")
        term.write(b"\x7f")
        lg.wait_for(lambda: self.sim.state()["text"] == "héll", what="a deletion")
        term.write(b"\x1b")
        term.wait_for(b"\r\x1b[K\xf0\x9f\x8e\xae remote keys", "remote keys again")
        time.sleep(0.3)
        term.write(b"q")
        self.assertEqual(term.wait(15), 0)

    def test_the_same_both_ways(self):
        # What the remote shows, byte for byte, with the command kept in the bash beam
        # (BEAM_NO_CORE=1, which has beam-core tv do the remote)
        if not GO:
            self.skipTest("compares the Go beam with the bash beam (BEAM_IMPL=go)")
        outs = []
        for impl in ("go", "python"):
            self.sim.reset()
            term = Terminal(self, impl=impl)
            self.session(term)
            outs.append(bytes(term.out))
        self.assertIn(b"remote: arrows move", outs[0])
        self.assertEqual(outs[0], outs[1])

    # What the Python lgtv's remote didn't do (keys were one a read, and a TV gone while the
    # remote was idle went unnoticed until the next key)

    def go_only(self):
        if not GO:
            self.skipTest("beam-core's remote (BEAM_IMPL=go)")

    def test_keys_several_to_a_read_or_cut_between_reads(self):
        self.go_only()
        term = Terminal(self)
        term.wait_for("🎮 remote keys".encode(), "the remote's prompt")
        term.write(b"\x1b[A\x1b[Bh")
        lg.wait_for(lambda: self.sim.state()["keys"] == ["UP", "DOWN", "HOME"], what="three keys in one read")
        term.write(b"\x1b[")
        time.sleep(0.02)
        term.write(b"C")
        lg.wait_for(lambda: self.sim.state()["keys"][-1:] == ["RIGHT"], what="an arrow over two reads")
        term.write(b"c")
        term.wait_for(b"mouse  (arrows move", "mouse mode")
        # Shift+Down, cut inside the sequence: a move, not the end of mouse mode. (A cut
        # right after its Escape is a race with the Escape key's wait, however short the gap,
        # on a slow machine; core/internal/drivers/lg's TestKeyReaderAcrossReads has it.)
        term.write(b"\x1b[1;")
        time.sleep(0.02)
        term.write(b"2B")
        lg.wait_for(lambda: {"type": "move", "dx": "0", "dy": "120", "down": "0"} in self.sim.state()["pointer"],
                    what="a fast move")
        seen = len(term.out)
        term.write(b"\x1b")   # Escape on its own: back to remote keys, once nothing follows it
        lg.wait_for(lambda: b"\r\x1b[K\xf0\x9f\x8e\xae remote keys" in term.out[seen:], what="remote keys again")
        term.write(b"\x1bq")  # Alt+q: not Escape and q, so not quit
        time.sleep(0.5)
        self.assertIsNone(term.p.poll())
        term.write(b"q")
        self.assertEqual(term.wait(15), 0)

    def test_the_tv_going_away_while_idle(self):
        self.go_only()
        term = Terminal(self)
        term.wait_for("🎮 remote keys".encode(), "the remote's prompt")
        self.sim.set(power="off")
        self.assertEqual(term.wait(15), 1)
        self.assertEqual(term.p.stderr.read(), LOST)
        self.assertTrue(term.restored(), "the terminal wasn't put back")

    def test_ctrl_c_there_is_a_key(self):
        # It quits the remote, as q does: exit 0, and a script that ran it goes on
        term = harness.in_a_terminal(self, '"$beam" remote; echo "went on: $?"', dict(
            self.home.env, beam=str(self.home.beam_path), **({} if GO else {"BEAM_NO_CORE": "1"})), self.home.root)
        term.wait_for("🎮 remote keys".encode(), "the remote's prompt")
        term.write(b"\x03")
        self.assertEqual(term.wait(), 0)
        self.assertIn(b"went on: 0\r\n", term.out)

    def test_sigterm_and_sighup_put_the_terminal_back(self):
        self.go_only()
        for sig in (signal.SIGTERM, signal.SIGHUP):
            with self.subTest(sig=sig):
                term = Terminal(self)
                term.wait_for("🎮 remote keys".encode(), "the remote's prompt")
                self.assertFalse(term.restored(), "raw mode")
                term.p.send_signal(sig)
                self.assertEqual(term.wait(15), -sig)
                self.assertTrue(term.restored(), "the terminal wasn't put back")

    @unittest.skipUnless(GO, "Python's remote waits for its output to be read (TCSADRAIN, on macOS)")
    def test_a_terminal_nobody_reads(self):
        """Neither raw mode nor the end of the remote waits for its output to be read: on
        macOS a terminal's settings changed with TCSADRAIN do (Linux never waits)."""
        term = Terminal(self, reads=False)
        term.wait_raw()
        time.sleep(0.5)   # raw mode drops what was typed before it: let it start reading
        term.write(b"q")
        self.assertEqual(term.wait(15), 0)
        self.assertTrue(term.restored(), "the terminal wasn't put back")


def tearDownModule():
    beam_lg.tearDownModule()


if __name__ == "__main__":
    unittest.main()
