"""Runs a command on a terminal of its own and types the answers to what it asks:

  python3 on_a_terminal.py [--echo-to FILE] '[["Which TV?", "2"], ...]' COMMAND...

Each answer goes in once the text before it has shown (since the last answer), with Enter. It
can also be a key alone ("\\x03" is Ctrl-C, "\\x04" the end of input), or an object:
  {"signal": 15}                the command and what it runs get that signal instead
  {"twice": "\\x03"}             that key, or that signal (a number), and again 0.3 s later
  {"close": true}               the terminal is closed, and SIGHUP comes again 0.3 s later, as
                                some send it themselves too; nothing more is shown
  {"get": URL, "key": "code"}   what that key of the JSON at URL has, once there's something
                                (the code a simulated TV shows)
Prints everything the terminal showed and exits as the command did (128 and the signal that
ended it). With --echo-to, FILE then says whether the terminal shows what's typed ("on" or
"off") once the command has ended: one that hid it for a password must have put it back. A question that never comes ends the command after 60 s, and says which one it was
(exit 97).
"""
import contextlib
import json
import os
import pty
import select
import signal
import sys
import termios
import time
import urllib.request


def shown_at(url, key):
    end = time.monotonic() + 10
    while time.monotonic() < end:
        with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(url, timeout=5) as r:
            got = json.load(r).get(key)
        if got:
            return got
        time.sleep(0.05)
    sys.exit(f"on_a_terminal.py: nothing in {key} at {url}")


def send(signal_, pid):
    with contextlib.suppress(OSError):   # it has ended already
        os.killpg(pid, signal_)


def read(fd):
    try:
        return os.read(fd, 65536)
    except OSError:   # Linux's end of a terminal whose command has gone
        return b""


def shown_in(seconds, fd):
    """What the terminal shows in that time. A Mac's drops what nobody has read yet at a Ctrl-C."""
    shown, end = b"", time.monotonic() + seconds
    while (left := end - time.monotonic()) > 0:
        if select.select([fd], [], [], left)[0]:
            if not (data := read(fd)):
                time.sleep(max(0, end - time.monotonic()))
                break
            shown += data
    return shown


def give(answer, pid, fd):
    """Gives it, and returns what the terminal showed meanwhile."""
    if isinstance(answer, dict) and "twice" in answer:
        shown = b""
        for _ in range(2):
            give({"signal": answer["twice"]} if isinstance(answer["twice"], int) else answer["twice"], pid, fd)
            shown += shown_in(0.3, fd)
        return shown
    if isinstance(answer, dict) and "close" in answer:
        os.close(fd)
        time.sleep(0.3)
        send(signal.SIGHUP, pid)
        return b""
    if isinstance(answer, dict) and "signal" in answer:
        send(answer["signal"], pid)   # and what it runs, as a closed terminal does
        return b""
    if isinstance(answer, dict):
        answer = shown_at(answer["get"], answer["key"])
    os.write(fd, answer.encode() + (b"" if answer in ("\x03", "\x04") else b"\n"))
    return b""


def echo(fd):
    """Whether the terminal shows what's typed (Linux answers for the far end at this one)."""
    try:
        return "on" if termios.tcgetattr(fd)[3] & termios.ECHO else "off"
    except termios.error as e:
        return f"unknown ({e})"


def main(answers, argv, echo_to=None):
    pid, fd = pty.fork()
    if pid == 0:
        for s in (signal.SIGINT, signal.SIGQUIT, signal.SIGHUP, signal.SIGTERM):
            signal.signal(s, signal.SIG_DFL)   # as a terminal's shell starts it, whatever the tests run under
        os.execvp(argv[0], argv)
    shown, since, end = b"", 0, time.monotonic() + 60
    while time.monotonic() < end:
        if not select.select([fd], [], [], 0.2)[0]:
            continue
        if not (data := read(fd)):
            break
        shown += data
        if answers and answers[0][0].encode() in shown[since:]:
            answer = answers.pop(0)[1]
            since = len(shown)
            shown += give(answer, pid, fd)
            if isinstance(answer, dict) and "close" in answer:
                break
    # It may go on after its terminal is closed: that has the same time
    while not (ended := os.waitpid(pid, os.WNOHANG))[0]:
        if time.monotonic() > end:
            send(signal.SIGKILL, pid)
            ended = os.waitpid(pid, 0)
            break
        time.sleep(0.02)
    code = os.waitstatus_to_exitcode(ended[1])
    if echo_to:
        with open(echo_to, "w") as f:
            f.write(echo(fd))
    sys.stdout.buffer.write(shown.replace(b"\r\n", b"\n"))
    if answers:
        print(f"on_a_terminal.py: it never asked {answers[0][0]!r}", file=sys.stderr)
        return 97
    return code if code >= 0 else 128 - code


if __name__ == "__main__":
    args = sys.argv[1:]
    echo_to = None
    if args[:1] == ["--echo-to"]:
        echo_to, args = args[1], args[2:]
    sys.exit(main(json.loads(args[0]), args[1:], echo_to))
