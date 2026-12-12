"""Volume and mute on Denon/Marantz (HEOS) and Yamaha (MusicCast) speakers. Stdlib only.

`beam vol`, `beam mute` and `beam status` run this for a speaker whose kind is heos or
musiccast (a Sonos goes through sonos.py):

    python3 speaker.py KIND HOST [zone=Z] [pid=P] [port=N] COMMAND
      volume          print the volume, 0-100
      volume N        set it (0-100)
      up [N] | down [N]
                      turn it up or down by N (default 5)
      mute [on|off]   mute or unmute; with neither, print on or off
      playback        PLAYING, PAUSED_PLAYBACK or STOPPED (as soco-cli says it), or nothing
      status          {"volume", "muted", "playback"} as JSON

HEOS speaks the HEOS CLI protocol, a line of text per command over TCP port 1255:
  Denon/Sound United, "HEOS CLI Protocol Specification", version 1.10 (2017-11-20), the
  latest kept at http://rn.dmglobal.com/euheos/HEOS_CLI_ProtocolSpecification.pdf
  (sections 3.1-3.2 for the format, 4.2.1 get_players, 4.2.3 get_play_state, 4.2.6-4.2.11
  for volume and mute).
MusicCast speaks Yamaha's Extended Control API, JSON over HTTP on port 80:
  Yamaha Corporation, "Yamaha Extended Control API Specification (Basic)", Rev. 1.10 (2016)
  (section 3 for the base URL and response_code, 4.2 getFeatures, 5.1 getStatus,
  5.5 setVolume, 5.6 setMute).

Every network call has a timeout and a size limit, HTTP redirects aren't followed, and the
address must be a plain host name or IP address.
"""
import http.client
import ipaddress
import json
import os
import re
import socket
import sys
import threading
import time
import urllib.parse

sys.dont_write_bytecode = True

KINDS = ("heos", "musiccast")
HEOS_PORT, MUSICCAST_PORT = 1255, 80
TIMEOUT = 4          # seconds for a whole command, connecting included
MAX_REPLY = 256 * 1024  # a reply is a few hundred bytes; get_players and getFeatures a few KiB
STEP = 5             # what `up` and `down` move by, as soco-cli's relative_volume 5 does for a Sonos
ZONE_RE = re.compile(r"main|zone[2-4]")  # MusicCast's zones (spec 5.1)
PID_RE = re.compile(r"-?\d{1,12}")       # HEOS player ids are signed integers
HOST_RE = re.compile(r"[A-Za-z0-9](?:[A-Za-z0-9.-]{0,252})")
# soco-cli's words for the transport state, which the bar and the Mac app already read
PLAYBACK = {"play": "PLAYING", "pause": "PAUSED_PLAYBACK", "stop": "STOPPED"}


class SpeakerError(Exception):
    """The speaker couldn't be reached, didn't answer in time, or answered something odd."""


def check_host(host):
    """A plain host name or IP address: nothing that could change a URL or a command line."""
    try:
        return str(ipaddress.ip_address(host))
    except ValueError:
        pass
    if not HOST_RE.fullmatch(host or "") or ".." in host:
        raise SpeakerError(f"not a host name or IP address: {host!r}")
    return host


def _clamp(n):
    return max(0, min(100, int(n)))


# ---------- HEOS ----------

class Heos:
    """One connection to a HEOS speaker's CLI (TCP 1255). Commands are lines of
    heos://group/command?attr=value&...; each answer is one JSON object per line, and
    unrelated lines (change events, "command under process") are skipped (spec 3.2)."""

    def __init__(self, host, port=HEOS_PORT, timeout=TIMEOUT):
        self.host, self.deadline = check_host(host), time.monotonic() + timeout
        try:
            self.sock = socket.create_connection((self.host, port), timeout=timeout)
        except TimeoutError:
            raise SpeakerError(f"{host} didn't answer (HEOS, port {port})") from None
        except OSError as e:
            raise SpeakerError(f"can't reach {host} (HEOS, port {port}): {e.strerror or e}") from None
        self.buf = b""
        try:  # the address this reached, which get_players lists when `host` is a name
            self.peer = self.sock.getpeername()[0]
        except OSError:
            self.peer = self.host

    def close(self):
        self.sock.close()

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        self.close()

    def _line(self):
        """The next \\r\\n-ended line, within the deadline and the size limit."""
        while b"\r\n" not in self.buf:
            left = self.deadline - time.monotonic()
            if left <= 0:
                raise SpeakerError(f"{self.host} didn't answer in time (HEOS)")
            if len(self.buf) > MAX_REPLY:
                raise SpeakerError(f"{self.host} sent an answer that's too long (HEOS)")
            self.sock.settimeout(left)
            try:
                chunk = self.sock.recv(65536)
            except TimeoutError:
                raise SpeakerError(f"{self.host} didn't answer in time (HEOS)") from None
            except OSError as e:
                raise SpeakerError(f"lost {self.host} (HEOS): {e.strerror or e}") from None
            if not chunk:
                raise SpeakerError(f"{self.host} closed the connection (HEOS)")
            self.buf += chunk
        line, self.buf = self.buf.split(b"\r\n", 1)
        if len(line) > MAX_REPLY:
            raise SpeakerError(f"{self.host} sent an answer that's too long (HEOS)")
        return line

    def command(self, name, **attrs):
        """Run `name` (e.g. "player/get_volume") and return (message fields, payload)."""
        query = "&".join(f"{k}={_heos_quote(v)}" for k, v in attrs.items())
        try:
            self.sock.sendall(f"heos://{name}{'?' + query if query else ''}\r\n".encode())
        except OSError as e:
            raise SpeakerError(f"lost {self.host} (HEOS): {e.strerror or e}") from None
        while True:
            line = self._line()
            if not line.strip():
                continue
            try:
                reply = json.loads(line)
            except (ValueError, RecursionError):
                raise SpeakerError(f"{self.host} answered something that isn't HEOS") from None
            head = reply.get("heos") if isinstance(reply, dict) else None
            if not isinstance(head, dict):
                raise SpeakerError(f"{self.host} answered something that isn't HEOS")
            # The spec's own examples pad the command with spaces: " player/ get_volume "
            said = re.sub(r"\s+", "", str(head.get("command", "")))
            message = str(head.get("message", ""))
            if said != name or message.startswith("command under process"):
                continue  # an event, or the real answer is still to come
            fields = _heos_fields(message)
            if head.get("result") != "success":
                why = fields.get("text") or (f"error {fields['eid']}" if fields.get("eid") else message)
                # The speaker wrote this text; keep its control bytes out of the user's terminal.
                why = _printable(why)[:200] or "it failed"
                raise SpeakerError(f"{self.host} refused {name}: {why}")
            return fields, reply.get("payload")


def _heos_quote(value):
    """'&', '=' and '%' are encoded in attribute values (spec 3.1)."""
    return str(value).replace("%", "%25").replace("&", "%26").replace("=", "%3D")


def _heos_fields(message):
    """"pid=1&level=30" -> {"pid": "1", "level": "30"}, with %26, %3D and %25 decoded."""
    out = {}
    for part in message.split("&"):
        k, eq, v = part.partition("=")
        if eq:
            out[k.strip()] = urllib.parse.unquote(v.strip())
    return out


def heos_pid(conn, host, pid=None):
    """The player id for the speaker at `host`: the one given, else the player whose ip
    is `host` or the address the connection reached (get_players lists each player's ip),
    else the only player there is."""
    if pid is not None:
        return str(pid)
    _, players = conn.command("player/get_players")
    if not isinstance(players, list):
        raise SpeakerError(f"{host} answered get_players with no list of players")
    players = [p for p in players if isinstance(p, dict) and PID_RE.fullmatch(str(p.get("pid", "")))]
    here = {host, getattr(conn, "peer", host)}
    mine = [p for p in players if isinstance(p.get("ip"), str) and p["ip"] in here]
    if len(mine) == 1 or len(players) == 1:
        return str((mine or players)[0]["pid"])
    if not players:
        raise SpeakerError(f"{host} has no HEOS players")
    names = ", ".join(f"{_printable(p.get('name'))} (pid={p['pid']})" for p in players)
    raise SpeakerError(f"several HEOS players and none at {host}: {names}; add pid=<id> to its BEAM_SPEAKER_ line")


def _printable(text):
    """text on one line, without control characters (a terminal's escapes among them):
    for what a speaker sent, or an error quoting it, on its way to the terminal."""
    return "".join(c for c in re.sub(r"\s+", " ", str(text or "")) if c.isprintable()).strip()


def _level(fields, host):
    try:
        level = int(fields["level"])
    except (KeyError, ValueError):
        raise SpeakerError(f"{host} answered get_volume without a volume") from None
    if not 0 <= level <= 100:
        raise SpeakerError(f"{host} answered a volume out of range: {level}")
    return level


def _heos_mute(conn, pid, host):
    state = conn.command("player/get_mute", pid=pid)[0].get("state")
    if state not in ("on", "off"):
        raise SpeakerError(f"{host} answered get_mute without on or off")
    return state


def heos(host, cmd, args, pid=None, port=HEOS_PORT, timeout=TIMEOUT):
    with Heos(host, port, timeout) as conn:
        p = heos_pid(conn, host, pid)
        if cmd == "volume" and not args:
            return _level(conn.command("player/get_volume", pid=p)[0], host)
        if cmd == "volume":
            conn.command("player/set_volume", pid=p, level=_clamp(args[0]))
            return None
        if cmd in ("up", "down"):
            step = int(args[0]) if args else STEP
            if 1 <= step <= 10:  # volume_up/down take a step of 1 to 10 (4.2.8, 4.2.9)
                conn.command(f"player/volume_{cmd}", pid=p, step=step)
            else:
                now = _level(conn.command("player/get_volume", pid=p)[0], host)
                conn.command("player/set_volume", pid=p, level=_clamp(now + (step if cmd == "up" else -step)))
            return None
        if cmd == "mute" and args:
            conn.command("player/set_mute", pid=p, state=args[0])
            return None
        if cmd == "mute":
            return _heos_mute(conn, p, host)
        if cmd == "playback":
            return PLAYBACK.get(conn.command("player/get_play_state", pid=p)[0].get("state"), "")
        if cmd == "status":
            volume = _level(conn.command("player/get_volume", pid=p)[0], host)
            muted = _heos_mute(conn, p, host) == "on"
            playback = PLAYBACK.get(conn.command("player/get_play_state", pid=p)[0].get("state"), "")
            return {"volume": volume, "muted": muted, "playback": playback}
    raise ValueError(cmd)


# ---------- MusicCast ----------

def _shut(sock):
    """At the deadline: end whatever wait the socket is in (connect, send or recv)."""
    try:
        sock.shutdown(socket.SHUT_RDWR)
    except OSError:
        pass


def yxc(host, path, port=MUSICCAST_PORT, deadline=None):
    """GET http://host/YamahaExtendedControl/v1/<path> and return its JSON object, which
    must say response_code 0 (spec section 3). `deadline` (time.monotonic()) bounds the
    whole exchange, so the requests of one command share it. Plain http.client: no proxy
    from the environment (a LAN address mustn't go off to one) and no redirects followed."""
    host = check_host(host)
    deadline = time.monotonic() + TIMEOUT if deadline is None else deadline
    late = SpeakerError(f"{host} didn't answer in time (MusicCast)")
    left = deadline - time.monotonic()
    if left <= 0:
        raise late
    conn = http.client.HTTPConnection(host, int(port), timeout=left)
    try:
        conn.connect()
        # The socket timeout bounds each wait; this bounds them all together, so a reply
        # that trickles in a byte at a time can't outlast the deadline either
        timer = threading.Timer(max(0.0, deadline - time.monotonic()), _shut, (conn.sock,))
        timer.daemon = True
        timer.start()
        try:
            conn.request("GET", f"/YamahaExtendedControl/v1/{path}")
            r = conn.getresponse()
            if r.status != 200:
                raise SpeakerError(f"{host} answered HTTP {r.status} (MusicCast)")
            body = r.read(MAX_REPLY + 1)
        finally:
            timer.cancel()
    except SpeakerError:
        raise
    except TimeoutError:
        raise late from None
    except (OSError, http.client.HTTPException, ValueError) as e:
        if time.monotonic() >= deadline:
            raise late from None
        # http.client's errors quote what the device sent (BadStatusLine: its raw line)
        why = _printable(getattr(e, "strerror", None) or e)[:200] or type(e).__name__
        raise SpeakerError(f"can't reach {host} (MusicCast): {why}") from None
    finally:
        conn.close()
    if time.monotonic() >= deadline:  # cut off: what came may be only part of it
        raise late
    if len(body) > MAX_REPLY:
        raise SpeakerError(f"{host} sent an answer that's too long (MusicCast)")
    try:
        reply = json.loads(body)
    except (ValueError, RecursionError):
        raise SpeakerError(f"{host} answered something that isn't MusicCast") from None
    if not isinstance(reply, dict) or not isinstance(reply.get("response_code"), int):
        raise SpeakerError(f"{host} answered something that isn't MusicCast")
    if reply["response_code"] != 0:
        raise SpeakerError(f"{host} refused {path.split('?')[0]} (MusicCast response_code {reply['response_code']})")
    return reply


def _list(value, host, what):
    """A JSON list (missing or null: empty), else a malformed answer."""
    if value is None:
        return []
    if not isinstance(value, list):
        raise SpeakerError(f"{host} answered getFeatures with a {what} that isn't a list (MusicCast)")
    return value


def musiccast_range(host, zone, status, **kw):
    """(min, max, step) of the zone's volume, from getFeatures' range_step (spec 4.2); the
    device's scale differs by model (0-60, 0-100, 0-161, ...)."""
    features = yxc(host, "system/getFeatures", **kw)
    for z in _list(features.get("zone"), host, "zone"):
        if isinstance(z, dict) and z.get("id") == zone:
            for r in _list(z.get("range_step"), host, "range_step"):
                if isinstance(r, dict) and r.get("id") == "volume":
                    try:
                        lo, hi, step = int(r.get("min", 0)), int(r["max"]), max(1, int(r.get("step", 1)))
                    except (KeyError, TypeError, ValueError, OverflowError):  # OverflowError: 1e400
                        break
                    if hi > lo:
                        return lo, hi, step
    hi = status.get("max_volume")
    if isinstance(hi, int) and hi > 0:
        return 0, hi, 1
    raise SpeakerError(f"{host} didn't say its volume range (MusicCast)")


def _musiccast_volume(host, zone, **kw):
    """(volume 0-100, muted, the status, the range)."""
    status = yxc(host, f"{zone}/getStatus", **kw)
    rng = musiccast_range(host, zone, status, **kw)
    raw = status.get("volume")
    if not isinstance(raw, int) or isinstance(raw, bool):
        raise SpeakerError(f"{host} answered getStatus without a volume (MusicCast)")
    lo, hi, _ = rng
    return _clamp(round((raw - lo) * 100 / (hi - lo))), status.get("mute") is True, status, rng


def _musiccast_mute(status, host):
    if not isinstance(status.get("mute"), bool):
        raise SpeakerError(f"{host} answered getStatus without its mute (MusicCast)")
    return status["mute"]


def _musiccast_set(host, zone, percent, rng, **kw):
    lo, hi, step = rng
    raw = lo + round((hi - lo) * _clamp(percent) / 100 / step) * step
    yxc(host, f"{zone}/setVolume?volume={min(hi, max(lo, raw))}", **kw)


def musiccast(host, cmd, args, zone="main", port=MUSICCAST_PORT, timeout=TIMEOUT):
    if not ZONE_RE.fullmatch(zone):
        raise SpeakerError(f"not a MusicCast zone: {zone!r} (main, zone2, zone3 or zone4)")
    kw = {"port": port, "deadline": time.monotonic() + timeout}  # one deadline for the whole command
    if cmd == "volume" and not args:
        return _musiccast_volume(host, zone, **kw)[0]
    if cmd == "volume":
        status = yxc(host, f"{zone}/getStatus", **kw)
        _musiccast_set(host, zone, args[0], musiccast_range(host, zone, status, **kw), **kw)
        return None
    if cmd in ("up", "down"):
        step = int(args[0]) if args else STEP
        now, _, _, rng = _musiccast_volume(host, zone, **kw)
        _musiccast_set(host, zone, now + (step if cmd == "up" else -step), rng, **kw)
        return None
    if cmd == "mute" and args:
        yxc(host, f"{zone}/setMute?enable={'true' if args[0] == 'on' else 'false'}", **kw)
        return None
    if cmd == "mute":
        return "on" if _musiccast_mute(yxc(host, f"{zone}/getStatus", **kw), host) else "off"
    if cmd == "playback":
        return ""  # what plays is per input (netusb, tuner, ...); the zone's status doesn't say
    if cmd == "status":
        volume, _, status, _ = _musiccast_volume(host, zone, **kw)
        return {"volume": volume, "muted": _musiccast_mute(status, host), "playback": ""}
    raise ValueError(cmd)


# ---------- command line ----------

# The command-line block of the docstring: the indented "python3 speaker.py ..." part
USAGE = next((part for part in (__doc__ or "").split("\n\n") if part.lstrip().startswith("python3 speaker.py")),
             "    python3 speaker.py KIND HOST [zone=Z] [pid=P] [port=N] COMMAND")  # python -OO drops docstrings


def run(kind, host, cmd, args, opts):
    """What `speaker.py` prints for one command (None: nothing)."""
    if cmd == "volume" and args:
        if len(args) != 1 or not re.fullmatch(r"\d{1,3}", args[0]) or int(args[0]) > 100:
            raise ValueError("the volume is a number from 0 to 100")
    elif cmd in ("up", "down"):
        if len(args) > 1 or args and not (re.fullmatch(r"\d{1,3}", args[0]) and 1 <= int(args[0]) <= 100):
            raise ValueError(f"{cmd} takes a step from 1 to 100")
    elif cmd == "mute":
        if len(args) > 1 or args and args[0] not in ("on", "off"):
            raise ValueError("mute takes on or off")
    elif cmd in ("playback", "status", "volume"):
        if args:
            raise ValueError(f"{cmd} takes nothing more")
    else:
        raise ValueError(f"unknown command {cmd!r}")
    port = opts.get("port")
    if port is not None and not (port.isdigit() and 0 < int(port) < 65536):
        raise ValueError(f"not a port: {port!r}")
    if kind == "heos":
        pid = opts.get("pid")
        if pid is not None and not PID_RE.fullmatch(pid):
            raise ValueError(f"not a HEOS player id: {pid!r}")
        return heos(host, cmd, args, pid=pid, port=int(port or HEOS_PORT))
    if kind == "musiccast":
        return musiccast(host, cmd, args, zone=opts.get("zone") or "main", port=int(port or MUSICCAST_PORT))
    raise ValueError(f"unknown speaker kind {kind!r} ({' or '.join(KINDS)})")


def _log_error(msg):
    """Why it failed, for beam's log; tvcommon only now, as the bar polls this often."""
    sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
    import tvcommon
    tvcommon.log_error("speaker", msg)


def main(argv):
    if len(argv) < 3 or argv[0] in ("-h", "--help"):
        print(USAGE, file=sys.stderr)
        return 2
    kind, host, rest = argv[0], argv[1], argv[2:]
    opts = {}
    while rest and re.fullmatch(r"(zone|pid|port)=\S*", rest[0]):
        k, _, v = rest.pop(0).partition("=")
        opts[k] = v
    if not rest:
        print(USAGE, file=sys.stderr)
        return 2
    try:
        out = run(kind, host, rest[0], rest[1:], opts)
    except ValueError as e:
        print(f"speaker: {e}", file=sys.stderr)
        return 2
    except SpeakerError as e:
        print(f"speaker: {_printable(e)}", file=sys.stderr)  # what a device said is never a terminal escape
        # The log has Beam's words only: the message may quote the speaker (a refusal's text,
        # its players' names), and what a device says never reaches the log
        _log_error(f"the {kind} speaker failed at {rest[0]} ({type(e).__name__}; its message is on stderr)")
        return 1
    if isinstance(out, dict):
        print(json.dumps(out))  # (JSON escapes control characters)
    elif out is not None and out != "":
        print(_printable(out))
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except BaseException as e:
        # tvcommon (beam's log) only when there's a failure to log: the bar runs this often
        if not isinstance(e, (KeyboardInterrupt, SystemExit)) or isinstance(getattr(e, "code", None), str):
            sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
            import tvcommon
            tvcommon.log_failure("speaker", e)
        raise
