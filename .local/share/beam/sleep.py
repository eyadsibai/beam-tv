"""beam's sleep timer: `beam tv off --in 45m` turns a TV off later, even after the
terminal closes.

    python3 sleep.py set TV DURATION BEAM    start TV's timer, replacing the one it had;
                                             BEAM is the beam command that turns it off
    python3 sleep.py cancel TV               stop TV's timer
    python3 sleep.py status [--json]         the timers that are running
    python3 sleep.py parse DURATION          a duration, in seconds

DURATION is 90s, 45m, 1h30m (any of h, m and s, in that order) or a bare number of
minutes. Where there's a systemd user manager the timer is a transient systemd timer
(systemd-run --user), set for a wall-clock time so it still fires after the computer
wakes from sleep; elsewhere (macOS, no systemd) it's a detached process that holds a
locked pidfile. Either way the timer's record, in a private folder under
$XDG_RUNTIME_DIR, names the TV it was set for, so it turns off that TV even if the
default changes, and `beam status --json` can show it.
"""

import contextlib
import datetime
import fcntl
import json
import os
import re
import secrets
import shutil
import signal
import subprocess
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import tvcommon  # noqa: E402

MAX_SECONDS = 24 * 3600
# What the timer's beam needs to run as the one that set it: systemd's user manager has its
# own environment, without ~/.local/bin on PATH or the XDG folders a user may have moved.
PASS_ENV = ("PATH", "HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME",
            "XDG_RUNTIME_DIR", "BEAM_PYTHON", "UV_PYTHON", "UV_PYTHON_DOWNLOADS", "UV_CACHE_DIR")
DURATION = re.compile(r"(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?")
# A systemd timer past its time is left alone this long, while it fires
GRACE = 120
# Turning the TV off is tried this many times, this many seconds apart: just after the
# computer wakes, the network may not be back yet
OFF_TRIES, OFF_RETRY_SECS = 3, 30


def parse_duration(text):
    """'90s', '45m', '1h30m' or '45' (minutes) -> seconds. ValueError for anything else,
    and for nothing or more than a day."""
    s = str(text).strip().lower()
    if re.fullmatch(r"\d+", s):
        secs = int(s) * 60
    else:
        m = DURATION.fullmatch(s)
        if not s or not m:
            raise ValueError(f"'{text}' isn't a time: use 90s, 45m, 1h30m or a number of minutes")
        h, mins, sec = (int(g or 0) for g in m.groups())
        secs = h * 3600 + mins * 60 + sec
    if secs <= 0:
        raise ValueError("the time must be more than zero")
    if secs > MAX_SECONDS:
        raise ValueError("the longest sleep timer is 24h")
    return secs


def human(secs):
    """45 min, 1 h 30 min, 1 min 30 s, 40 s"""
    secs = max(0, round(secs))
    if secs < 60:
        return f"{secs} s"
    if secs < 600 and secs % 60:
        return f"{secs // 60} min {secs % 60} s"
    mins = (secs + 30) // 60
    h, m = divmod(mins, 60)
    return f"{h} h {m} min" if h and m else f"{h} h" if h else f"{m} min"


def iso(at):
    return datetime.datetime.fromtimestamp(at).astimezone().isoformat(timespec="seconds")


def clock(at):
    return datetime.datetime.fromtimestamp(at).strftime("%H:%M")


def state_dir():
    return tvcommon.runtime_dir("beam-sleep")


def _check_name(tv):
    if not tvcommon.NAME_RE.fullmatch(tv or ""):
        raise ValueError(f"'{tv}' isn't a TV name")
    return tv


def record_path(tv):
    return os.path.join(state_dir(), _check_name(tv) + ".json")


def pid_path(tv, token):
    return os.path.join(state_dir(), f"{_check_name(tv)}.{token}.pid")


@contextlib.contextmanager
def locked():
    """One change at a time: set, cancel and fire each read and then write the records."""
    fd = os.open(os.path.join(state_dir(), ".lock"), os.O_RDWR | os.O_CREAT, 0o600)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX)
        yield
    finally:
        os.close(fd)


def read_record(tv):
    rec = tvcommon.read_json(record_path(tv), None)
    return rec if isinstance(rec, dict) and rec.get("tv") == tv and rec.get("token") else None


def _remove(tv, rec):
    with contextlib.suppress(FileNotFoundError):
        os.unlink(record_path(tv))
    if rec and rec.get("via") == "process":
        with contextlib.suppress(FileNotFoundError, ValueError):
            os.unlink(pid_path(tv, rec["token"]))


def _process_alive(tv, rec):
    """The waiting process holds a lock on its pidfile while it lives, so a pid that has
    gone and been reused by another program is never taken for it."""
    try:
        fd = os.open(pid_path(tv, rec["token"]), os.O_RDONLY)
    except (OSError, ValueError, KeyError):
        return False
    try:
        fcntl.flock(fd, fcntl.LOCK_SH | fcntl.LOCK_NB)
    except BlockingIOError:
        return True
    except OSError:
        return False
    finally:
        os.close(fd)
    return False


def _systemctl(*args):
    try:
        return subprocess.run(["systemctl", "--user", *args], capture_output=True, text=True,
                              timeout=15, check=False).returncode == 0
    except (OSError, subprocess.SubprocessError):
        return False


def _cancel_locked(tv):
    rec = read_record(tv)
    if not rec:
        return None
    if rec.get("via") == "systemd" and re.fullmatch(r"beam-sleep-[a-z0-9_]+-[0-9a-f]+", str(rec.get("unit"))):
        _systemctl("stop", rec["unit"] + ".timer")
    elif rec.get("via") == "process" and _process_alive(tv, rec):
        with contextlib.suppress(ProcessLookupError, PermissionError, TypeError, ValueError):
            os.kill(int(rec["pid"]), signal.SIGTERM)
    _remove(tv, rec)
    return rec


def _start_systemd(tv, token, at, beam):
    """A transient timer in the user's systemd; its unit's name, or None when there's no
    systemd to ask (or it said no)."""
    if not shutil.which("systemd-run"):
        return None
    unit = f"beam-sleep-{tv}-{token}"
    when = datetime.datetime.fromtimestamp(at, datetime.UTC).strftime("%Y-%m-%d %H:%M:%S UTC")
    argv = ["systemd-run", "--user", "--quiet", "--collect", f"--unit={unit}",
            f"--description=beam: turn {tv} off", f"--on-calendar={when}",
            "--timer-property=AccuracySec=1s", "--timer-property=RemainAfterElapse=no",
            *(f"--setenv={k}={os.environ[k]}" for k in PASS_ENV if k in os.environ),
            "--", sys.executable, "-B", os.path.abspath(__file__), "fire", tv, token, beam]
    try:
        r = subprocess.run(argv, capture_output=True, text=True, timeout=15, check=False)
    except (OSError, subprocess.SubprocessError):
        return None
    return unit if r.returncode == 0 else None


def _start_process(tv, token, beam):
    """A detached process that waits, holding its pidfile locked. The lock is taken here
    and handed down, so the timer counts as running from the start."""
    path = pid_path(tv, token)
    fd = os.open(path, os.O_RDWR | os.O_CREAT | os.O_TRUNC, 0o600)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX)
        proc = subprocess.Popen(
            [sys.executable, "-B", os.path.abspath(__file__), "wait", tv, token, beam, str(fd)],
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
            pass_fds=(fd,), start_new_session=True)
        os.write(fd, f"{proc.pid}\n".encode())
    finally:
        os.close(fd)
    return proc.pid


def set_timer(tv, duration, beam, now=None):
    """Start TV's timer, replacing any it had. Returns its record."""
    _check_name(tv)
    secs = parse_duration(duration)
    if not os.path.isabs(beam):
        raise ValueError("the beam command must be given as an absolute path")
    at = (now or time.time()) + secs
    with locked():
        _cancel_locked(tv)
        token = secrets.token_hex(6)
        rec = {"tv": tv, "token": token, "at": at, "seconds": secs}
        unit = _start_systemd(tv, token, at, beam)
        if unit:
            rec |= {"via": "systemd", "unit": unit}
        else:
            rec |= {"via": "process", "pid": _start_process(tv, token, beam)}
        tvcommon.write_json(record_path(tv), rec)
    return rec


def cancel_timer(tv):
    with locked():
        return _cancel_locked(_check_name(tv))


def timers(now=None):
    """{tv: {"sleep_at": ISO time, "sleep_in": seconds left}} for each running timer.
    Records whose timer has gone (its process died, or systemd lost it) are cleared."""
    now = now or time.time()
    out = {}
    try:
        names = sorted(f[:-5] for f in os.listdir(state_dir()) if f.endswith(".json"))
    except OSError:
        return out
    for tv in names:
        if not tvcommon.NAME_RE.fullmatch(tv):
            continue
        rec = read_record(tv)
        if not rec or not isinstance(rec.get("at"), (int, float)):
            continue
        if rec.get("via") == "process":
            gone = not _process_alive(tv, rec)
        else:
            gone = rec["at"] < now - GRACE and not _systemctl("is-active", "--quiet", f"{rec.get('unit')}.timer")
        if gone:
            with locked():
                if read_record(tv) == rec:
                    _remove(tv, rec)
            continue
        out[tv] = {"sleep_at": iso(rec["at"]), "sleep_in": max(0, round(rec["at"] - now))}
    return out


def fire(tv, token, beam):
    """The time has come: turn the TV off, unless the timer was cancelled or replaced."""
    with locked():
        rec = read_record(tv)
        if not rec or rec["token"] != token:
            return 0
        _remove(tv, rec)
    rc = 1
    for attempt in range(OFF_TRIES):
        if attempt:
            time.sleep(OFF_RETRY_SECS)
            with locked():
                if read_record(tv):   # a new timer was set meanwhile: it decides now
                    return rc
        try:
            # BEAM_SLEEP_FIRING: beam's plain `tv off` cancels the TV's timer; this is the timer
            rc = subprocess.run([beam, "-t", tv, "tv", "off"], stdin=subprocess.DEVNULL, timeout=180,
                                env={**os.environ, "BEAM_SLEEP_FIRING": "1"}, check=False).returncode
        except (OSError, subprocess.SubprocessError) as e:
            print(f"beam: couldn't turn {tv} off: {e}", file=sys.stderr)
            # stderr goes nowhere for a timer: the log says it, without paths
            tvcommon.log("sleep", "ERROR", safe="beam tv off took over 180 s" if isinstance(e, subprocess.TimeoutExpired)
                         else f"couldn't run beam to turn the TV off: {type(e).__name__}")
            rc = 1
        if rc == 0:
            break
    return rc


def wait(tv, token, beam, fd):
    """The background timer: sleep until the record's time, by the wall clock (so a
    computer that slept past it fires on waking), then fire. Holds fd, the locked pidfile."""
    signal.signal(signal.SIGHUP, signal.SIG_IGN)
    with locked():
        rec = read_record(tv)
    if not rec or rec["token"] != token:
        return 0
    while (left := rec["at"] - time.time()) > 0:
        time.sleep(min(left, 30))
    rc = fire(tv, token, beam)
    os.close(fd)
    return rc


def _main(argv):
    cmd, args = (argv[0], argv[1:]) if argv else ("", [])
    try:
        if cmd == "set" and len(args) == 3:
            rec = set_timer(*args)
            print(f"{rec['tv']} turns off in {human(rec['seconds'])}, at {clock(rec['at'])}"
                  f" (cancel: beam -t {rec['tv']} tv off --cancel)")
        elif cmd == "cancel" and len(args) == 1:
            rec = cancel_timer(args[0])
            print(f"cancelled {args[0]}'s sleep timer" if rec else f"{args[0]} has no sleep timer")
        elif cmd == "status" and args in ([], ["--json"]):
            rows = timers()
            if args:
                print(json.dumps(rows))
            for tv, t in [] if args else rows.items():
                print(f"{tv} turns off in {human(t['sleep_in'])}")
        elif cmd == "parse" and len(args) == 1:
            print(parse_duration(args[0]))
        elif cmd == "fire" and len(args) == 3:
            return fire(*args)
        elif cmd == "wait" and len(args) == 4:
            return wait(*args[:3], int(args[3]))
        else:
            print(__doc__.split("\n\n")[1], file=sys.stderr)
            return 2
    except ValueError as e:
        print(f"beam: {e}", file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(tvcommon.run_logged("sleep", _main, sys.argv[1:]))
