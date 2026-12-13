"""Runs a command on a terminal of its own and types the answers to what it asks:

  python3 on_a_terminal.py '[["Which TV?", "2"], ...]' COMMAND...

Each answer goes in once the text before it has shown (since the last answer), with Enter. It
can also be a key alone ("\\x03" is Ctrl-C, "\\x04" the end of input), or an object:
  {"signal": 15}                the command and what it runs get that signal instead
  {"get": URL, "key": "code"}   what that key of the JSON at URL has, once there's something
                                (the code a simulated TV shows)
Prints everything the terminal showed and exits as the command did (128 and the signal that
ended it). A question that never comes ends the command after 60 s, and says which one it was
(exit 97).
"""
import json
import os
import pty
import select
import signal
import sys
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


def give(answer, pid, fd):
    if isinstance(answer, dict) and "signal" in answer:
        os.killpg(pid, answer["signal"])   # and what it runs, as a closed terminal does
        return
    if isinstance(answer, dict):
        answer = shown_at(answer["get"], answer["key"])
    os.write(fd, answer.encode() + (b"" if answer in ("\x03", "\x04") else b"\n"))


def main(answers, argv):
    pid, fd = pty.fork()
    if pid == 0:
        for s in (signal.SIGINT, signal.SIGQUIT, signal.SIGHUP, signal.SIGTERM):
            signal.signal(s, signal.SIG_DFL)   # as a terminal's shell starts it, whatever the tests run under
        os.execvp(argv[0], argv)
    shown, since, end = b"", 0, time.monotonic() + 60
    while time.monotonic() < end:
        if not select.select([fd], [], [], 0.2)[0]:
            continue
        try:
            data = os.read(fd, 65536)
        except OSError:   # Linux's end of a terminal whose command has gone
            data = b""
        if not data:
            break
        shown += data
        if answers and answers[0][0].encode() in shown[since:]:
            give(answers.pop(0)[1], pid, fd)
            since = len(shown)
    else:
        os.kill(pid, signal.SIGKILL)
    code = os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1])
    sys.stdout.buffer.write(shown.replace(b"\r\n", b"\n"))
    if answers:
        print(f"on_a_terminal.py: it never asked {answers[0][0]!r}", file=sys.stderr)
        return 97
    return code if code >= 0 else 128 - code


if __name__ == "__main__":
    sys.exit(main(json.loads(sys.argv[1]), sys.argv[2:]))
