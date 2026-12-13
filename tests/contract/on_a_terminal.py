"""Runs a command on a terminal of its own and types the answers to what it asks:

  python3 on_a_terminal.py '[["Which TV?", "2"], ...]' COMMAND...

Each answer goes in once the text before it has shown (since the last answer), with Enter.
Prints everything the terminal showed and exits as the command did. A question that never
comes ends the command after 60 s, and says which one it was (exit 97).
"""
import json
import os
import pty
import select
import signal
import sys
import time


def main(answers, argv):
    pid, fd = pty.fork()
    if pid == 0:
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
            os.write(fd, answers.pop(0)[1].encode() + b"\n")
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
