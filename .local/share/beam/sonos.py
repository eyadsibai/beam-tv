"""sonos — a Sonos speaker's volume, mute and playback, over its own UPnP (stdlib only).

  sonos.py HOST volume [N]            print the volume (0-100), or set it
  sonos.py HOST relative_volume N     change the volume by N (e.g. 5 or -5)
  sonos.py HOST mute [on|off]         print on or off, or set it
  sonos.py HOST playback              print the player's state: PLAYING, PAUSED_PLAYBACK,
                                      STOPPED or TRANSITIONING
  sonos.py HOST status                all three, one "name value" line each (for beam status)

The same commands, and output, as soco-cli's `sonos`, which Beam used before. They act on
the one speaker at HOST, as soco-cli's do (not its whole group). Used by `beam vol`,
`beam mute`, `beam status` and `beam sonos`.
"""
import http.client
import os
import re
import sys
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from xml.sax.saxutils import escape

PORT = int(os.environ.get("BEAM_SONOS_PORT") or 1400)  # Sonos's; another only for tests
RC = ("RenderingControl", "urn:schemas-upnp-org:service:RenderingControl:1")
AVT = ("AVTransport", "urn:schemas-upnp-org:service:AVTransport:1")
COMMANDS = ("volume", "relative_volume", "mute", "playback", "status")


class SonosError(Exception):
    pass


def printable(text):
    """text with control characters (a terminal's escapes among them) dropped: what the
    speaker says, or what its broken reply made Python say, is printed to a terminal."""
    return "".join(c for c in str(text) if c.isprintable())


def soap(host, service, action, args, timeout=5):
    """One UPnP action on the speaker; returns the reply's body as text."""
    name, urn = service
    body = "".join(f"<{k}>{escape(str(v))}</{k}>" for k, v in args.items())
    env = ('<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" '
           's:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>'
           f'<u:{action} xmlns:u="{urn}">{body}</u:{action}></s:Body></s:Envelope>').encode()
    host = f"[{host}]" if ":" in host and not host.startswith("[") else host
    req = urllib.request.Request(f"http://{host}:{PORT}/MediaRenderer/{name}/Control", data=env, headers={
        "Content-Type": 'text/xml; charset="utf-8"', "SOAPACTION": f'"{urn}#{action}"'})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.read(64 * 1024).decode(errors="replace")
    except urllib.error.HTTPError as e:
        try:
            reply = e.read(4096).decode(errors="replace")
        except (OSError, http.client.HTTPException):
            reply = ""
        code = re.search(r"<errorCode>(\d+)</errorCode>", reply)
        raise SonosError(f"the speaker refused {action}" + (f" (UPnP error {code[1]})" if code else f" (HTTP {e.code})")) from e
    except (OSError, ValueError, http.client.HTTPException) as e:
        raise SonosError(f"no answer from the Sonos at {host} ({printable(e)})") from e


def field(xml, tag, number=False):
    m = re.search(rf"<{tag}>([^<]*)</{tag}>", xml)
    if not m or (number and not m[1].strip().isdigit()):
        raise SonosError(f"the speaker's reply had no {tag}")
    return int(m[1]) if number else printable(m[1])


def volume(host):
    return field(soap(host, RC, "GetVolume", {"InstanceID": 0, "Channel": "Master"}), "CurrentVolume", number=True)


def set_volume(host, level):
    soap(host, RC, "SetVolume", {"InstanceID": 0, "Channel": "Master", "DesiredVolume": max(0, min(100, level))})


def relative_volume(host, step):
    return field(soap(host, RC, "SetRelativeVolume", {"InstanceID": 0, "Channel": "Master", "Adjustment": step}),
                 "NewVolume", number=True)


def muted(host):
    return field(soap(host, RC, "GetMute", {"InstanceID": 0, "Channel": "Master"}), "CurrentMute") == "1"


def set_mute(host, on):
    soap(host, RC, "SetMute", {"InstanceID": 0, "Channel": "Master", "DesiredMute": int(on)})


def playback(host):
    return field(soap(host, AVT, "GetTransportInfo", {"InstanceID": 0}), "CurrentTransportState")


def status(host):
    """volume, mute and playback, asked at once; a part that fails is left out."""
    parts = {"volume": lambda: volume(host), "mute": lambda: "on" if muted(host) else "off",
             "playback": lambda: playback(host)}
    with ThreadPoolExecutor(len(parts)) as pool:
        futures = {name: pool.submit(f) for name, f in parts.items()}
    out = {}
    for name, fut in futures.items():
        try:
            out[name] = fut.result()
        except SonosError:
            pass
    return out


def number(s, usage, signed=False):
    """s as an int: digits only, or with signed an optional + or - first (so a level
    can't be taken for a step: volume -5 is an error, not 0)."""
    if re.fullmatch(r"[+-]?\d+" if signed else r"\d+", s.strip()):
        return int(s)
    raise SystemExit(f"sonos: {usage}")


def run(host, cmd, args):
    """Runs one command; returns what to print, or None."""
    if cmd == "volume" and not args:
        return volume(host)
    if cmd == "volume" and len(args) == 1:
        set_volume(host, number(args[0], "usage: volume [0-100]"))
        return None
    if cmd == "relative_volume" and len(args) == 1:
        relative_volume(host, number(args[0], "usage: relative_volume <+/-N>", signed=True))
        return None
    if cmd == "mute" and not args:
        return "on" if muted(host) else "off"
    if cmd == "mute" and len(args) == 1 and args[0] in ("on", "off"):
        set_mute(host, args[0] == "on")
        return None
    if cmd == "playback" and not args:
        return playback(host)
    if cmd == "status" and not args:
        return "\n".join(f"{k} {v}" for k, v in status(host).items()) or None
    raise SystemExit(f"sonos: usage: sonos.py HOST {cmd} ... (see sonos.py --help)")


def _log_error(msg):
    """Why it failed, for beam's log; tvcommon only now, as a success needs no log."""
    sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
    import tvcommon
    tvcommon.log_error("sonos", msg)


def main(argv):
    if len(argv) < 2 or argv[0] in ("-h", "--help"):
        print(__doc__.strip())
        return 0 if argv and argv[0] in ("-h", "--help") else 2
    host, cmd, args = argv[0], argv[1], argv[2:]
    if cmd not in COMMANDS:
        print(f"sonos: unknown command {cmd!r}; it knows {', '.join(COMMANDS)}", file=sys.stderr)
        return 2
    try:
        out = run(host, cmd, args)
    except SonosError as e:
        print(f"sonos: {e}", file=sys.stderr)
        # Beam's words only: the message may quote the speaker, and a device's text never
        # reaches the log. What kind of failure it was, from what raised it.
        cause = e.__cause__
        what = ("refused it" if isinstance(cause, urllib.error.HTTPError)
                else "didn't answer" if cause is not None else "answered something odd")
        _log_error(f"the Sonos {what} at {cmd} ({type(e).__name__}; its message is on stderr)")
        return 1
    if out is not None:
        print(out)
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except BaseException as e:
        # tvcommon (beam's log) only when there's a failure to log: the bar runs this often
        if not isinstance(e, (KeyboardInterrupt, SystemExit)) or isinstance(getattr(e, "code", None), str):
            sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
            import tvcommon
            tvcommon.log_failure("sonos", e)
        raise
