#!/usr/bin/env python3
"""A simulated HEOS speaker (Denon/Marantz): the HEOS CLI over TCP, for testing Beam's side
of it (.local/share/beam/speaker.py and the Go heos driver).

  heos_sim.py [--host 127.0.0.1] [--port 0] [--sim-port 0]

A real one serves the CLI on TCP port 1255; this one serves it on --port (0, the default,
picks a free one), and Beam reaches it through the speaker line's port= field. Its first
line on stdout says where both ports are:

  HEOS simulator on 127.0.0.1: CLI 40123, /_sim/ 40124

The CLI (Denon/Sound United, "HEOS CLI Protocol Specification" 1.10, sections 3.1-3.2 and
4.2): a command is one line, heos://group/command?attr=value&..., and each answer one JSON
object on a line, {"heos": {"command", "result", "message"}, "payload"}. The command name is
padded as the spec's own examples are (" player/ get_volume "), and a player's pid is a
JSON number, as a real one sends it (-1265838431, say). It answers get_players,
get_volume, set_volume, volume_up, volume_down (step 1-10), get_mute, set_mute and
get_play_state; a pid it doesn't know is refused with eid 2, "ID Not Valid", as a real one
does, and any other command with eid 1.

For tests, over plain HTTP on --sim-port: GET /_sim/state (the players, their volume, mute
and play state, and "calls": every CLI line received) and POST /_sim/set with a JSON object:

  players   [{"name", "pid", "model", "ip"?}, ...] (a player without "ip", as an older
            CLI lists it; pid a whole number, kept as given); the first one's ip is the
            simulator's address by default. These are the players that answer: one left
            out is refused (eid 2) and loses its volume and mute, one added starts at 20
  string_pids  true: get_players sends each pid as a string ("-1234"), as some firmware does
  volume    {"<pid>": 0-100}        muted  {"<pid>": true|false}   (of a player there is)
  play      "play", "pause" or "stop" (every player's state)
  mode      how it answers: "ok"; "chatty" (an event and a "command under process" before
            each answer); "terse" (as real firmware answers: command names unpadded, and an
            event, with no "result", before each answer); "silent" (reads the command, never answers); "garbled" (a line
            that isn't JSON); "not-an-object" (a JSON list); "huge" (a line past any sane
            size, without its end); "hangup" (reads the command and hangs up); "nan" (a NaN
            beside each answer: not JSON, though Python's json.loads takes it)
  refuse    null, or {"eid": N, "text": "..."}: every player command is refused with that
            (the text may hold control characters, as a broken device's might)
  reset     true: as it started (applied first, so the rest of the object changes that)
  clear     true: forget the calls

Standard library only. It tests a client's side; it isn't HEOS firmware.
"""
import argparse
import json
import signal
import socketserver
import sys
import threading
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MODES = ("ok", "chatty", "terse", "silent", "garbled", "not-an-object", "huge", "hangup", "nan")
PLAY = ("play", "pause", "stop")
NEW_VOLUME = 20     # a player /_sim/set adds starts here
HUGE = 300 * 1024   # past speaker.py's 256 KiB line cap


def default_players(host):
    return [{"name": "Den", "pid": -1234, "model": "HEOS 1", "ip": host},
            {"name": "Kitchen", "pid": 77, "model": "HEOS 3", "ip": "192.0.2.77"}]


class Heos:
    def __init__(self, host):
        self.host = host
        self.lock = threading.Lock()
        self.reset()

    def reset(self):
        self.players = default_players(self.host)
        self.volume = {"-1234": 30, "77": 10}
        self.muted = {"-1234": False, "77": False}
        self.play, self.mode, self.refuse, self.calls = "play", "ok", None, []
        self.string_pids = False

    def state(self):
        with self.lock:
            return {"host": self.host, "players": self.players, "volume": dict(self.volume),
                    "muted": dict(self.muted), "play": self.play, "mode": self.mode, "refuse": self.refuse,
                    "string_pids": self.string_pids,
                    "calls": list(self.calls)}

    def set(self, changes):
        with self.lock:
            if changes.get("reset"):   # first: the other changes apply to a speaker as it starts
                self.reset()
            # Check everything before changing anything else: a bad value changes nothing more
            players = changes.get("players", self.players)
            if not (isinstance(players, list) and all(isinstance(p, dict) and "pid" in p for p in players)):
                raise ValueError('players: [{"name", "pid", "model", "ip"}, ...]')
            if any(isinstance(p["pid"], bool) or not isinstance(p["pid"], (int, str)) for p in players):
                raise ValueError("players: each pid a whole number")
            for key in ("volume", "muted"):
                if not isinstance(changes.get(key, {}), dict):
                    raise ValueError(f'{key}: {{"<pid>": value}}')
            if any(not (isinstance(v, int) and 0 <= v <= 100) for v in changes.get("volume", {}).values()):
                raise ValueError("volume: 0-100")
            if any(not isinstance(v, bool) for v in changes.get("muted", {}).values()):
                raise ValueError("muted: true or false")
            pids = [str(p["pid"]) for p in players]
            unknown = sorted({str(k) for key in ("volume", "muted") for k in changes.get(key, {})} - set(pids))
            if unknown:
                raise ValueError(f"volume, muted: no player with pid {', '.join(unknown)}")
            if changes.get("play", self.play) not in PLAY:
                raise ValueError(f"play: one of {', '.join(PLAY)}")
            if changes.get("mode", self.mode) not in MODES:
                raise ValueError(f"mode: one of {', '.join(MODES)}")
            refuse = changes.get("refuse", self.refuse)
            if refuse is not None and not (isinstance(refuse, dict) and set(refuse) <= {"eid", "text"}):
                raise ValueError('refuse: null or {"eid": N, "text": "..."}')
            if "players" in changes:
                # The players are who answers: a player gone takes its state with it, a new one
                # starts at volume 20, unmuted
                self.players = [dict(p) for p in players]
                self.volume = {pid: self.volume.get(pid, NEW_VOLUME) for pid in pids}
                self.muted = {pid: self.muted.get(pid, False) for pid in pids}
            for pid, v in changes.get("volume", {}).items():
                self.volume[str(pid)] = v
            for pid, v in changes.get("muted", {}).items():
                self.muted[str(pid)] = v
            self.play = changes.get("play", self.play)
            self.mode = changes.get("mode", self.mode)
            self.refuse = refuse
            self.string_pids = bool(changes.get("string_pids", self.string_pids))
            if changes.get("clear"):
                self.calls = []

    def answer(self, line):
        """The bytes to send for one command line; None: say nothing (silent); b"": hang up."""
        with self.lock:
            self.calls.append(line)
            mode = self.mode
            if mode == "silent":
                return None
            if mode == "garbled":
                return b"<html>not heos</html>\r\n"
            if mode == "not-an-object":
                return b"[1, 2]\r\n"
            if mode == "huge":
                return b"{" + b" " * HUGE
            if mode == "hangup":
                return b""
            url = urllib.parse.urlsplit(line)
            name = url.netloc + url.path
            q = dict(urllib.parse.parse_qsl(url.query))
            pad = name if mode == "terse" else " " + name.replace("/", "/ ") + " "
            pre = b""
            if mode == "chatty":
                pre = reply("pid=1&level=5", command="event/player_volume_changed") + reply("command under process", command=pad)
            if mode == "terse":   # an event says no result
                pre = (json.dumps({"heos": {"command": "event/player_volume_changed",
                                            "message": "pid=1&level=5&mute=off"}}) + "\r\n").encode()
            out = self.respond(name, q, pad)
            return out.replace(b"{", b'{"x": NaN, ', 1) if mode == "nan" else pre + out

    def respond(self, name, q, pad):
        if name == "player/get_players":
            players = [dict(p, pid=str(p["pid"])) for p in self.players] if self.string_pids else self.players
            return reply(payload=players, command=pad)
        if not name.startswith("player/") or name not in COMMANDS:
            return reply("eid=1&text=Unrecognized Command", result="fail", command=pad)
        if self.refuse is not None:
            msg = "&".join(f"{k}={quote(v)}" for k, v in self.refuse.items())
            return reply(msg, result="fail", command=pad)
        pid = q.get("pid", "")
        if pid not in {str(p["pid"]) for p in self.players}:
            return reply(f"eid=2&text=ID Not Valid&pid={pid}", result="fail", command=pad)
        if name == "player/get_volume":
            return reply(f"pid={pid}&level={self.volume[pid]}", command=pad)
        if name == "player/set_volume":
            try:
                level = int(q["level"])
            except (KeyError, ValueError):
                level = -1
            if not 0 <= level <= 100:
                return reply("eid=9&text=Parameter out of range", result="fail", command=pad)
            self.volume[pid] = level
            return reply(f"pid={pid}&level={level}", command=pad)
        if name in ("player/volume_up", "player/volume_down"):
            try:
                step = int(q.get("step", 5))
            except ValueError:
                step = 0
            if not 1 <= step <= 10:
                return reply("eid=9&text=Parameter out of range", result="fail", command=pad)
            self.volume[pid] = max(0, min(100, self.volume[pid] + (step if name.endswith("up") else -step)))
            return reply(f"pid={pid}&step={step}", command=pad)
        if name == "player/get_mute":
            return reply(f"pid={pid}&state={'on' if self.muted[pid] else 'off'}", command=pad)
        if name == "player/set_mute":
            if q.get("state") not in ("on", "off"):
                return reply("eid=9&text=Parameter out of range", result="fail", command=pad)
            self.muted[pid] = q["state"] == "on"
            return reply(f"pid={pid}&state={q['state']}", command=pad)
        return reply(f"pid={pid}&state={self.play}", command=pad)   # get_play_state


COMMANDS = {"player/get_volume", "player/set_volume", "player/volume_up", "player/volume_down",
            "player/get_mute", "player/set_mute", "player/get_play_state"}


def quote(value):
    """'&', '=' and '%' encoded in a message's values, as the spec has them (3.1)."""
    return str(value).replace("%", "%25").replace("&", "%26").replace("=", "%3D")


def reply(message="", payload=None, result="success", command=""):
    r = {"heos": {"command": command, "result": result, "message": message}}
    if payload is not None:
        r["payload"] = payload
    return (json.dumps(r) + "\r\n").encode()


class CLI(socketserver.StreamRequestHandler):
    heos = None   # set by main

    def handle(self):
        for raw in self.rfile:
            out = self.heos.answer(raw.decode(errors="replace").strip())
            if out is None:   # silent: hold the connection open, never answer
                self.rfile.read()
                return
            if not out:
                return
            try:
                self.wfile.write(out)
            except OSError:
                return


class Sim(BaseHTTPRequestHandler):
    heos = None   # set by main
    protocol_version = "HTTP/1.1"

    def log_message(self, *a):
        pass

    def reply(self, code, obj):
        body = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path == "/_sim/state":
            return self.reply(200, self.heos.state())
        self.reply(404, {"error": "not found"})

    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        data = self.rfile.read(n) if n else b""
        if self.path != "/_sim/set":
            return self.reply(404, {"error": "not found"})
        try:
            changes = json.loads(data or b"null")
            if not isinstance(changes, dict):
                raise ValueError("send a JSON object")
            self.heos.set(changes)
        except ValueError as e:
            return self.reply(400, {"error": str(e)})
        self.reply(200, self.heos.state())


class TCPServer(socketserver.ThreadingTCPServer):
    daemon_threads = True
    allow_reuse_address = True


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--host", default="127.0.0.1", help="the address to serve on (default 127.0.0.1)")
    ap.add_argument("--port", type=int, default=0, help="the CLI's port (a real one's is 1255; 0 picks one)")
    ap.add_argument("--sim-port", type=int, default=0, help="the /_sim/ endpoints' port (0 picks one)")
    args = ap.parse_args()
    heos = Heos(args.host)
    CLI.heos = Sim.heos = heos
    cli = TCPServer((args.host, args.port), CLI)
    sim = ThreadingHTTPServer((args.host, args.sim_port), Sim)
    sim.daemon_threads = True
    for server in (cli, sim):
        threading.Thread(target=server.serve_forever, daemon=True).start()
    done = threading.Event()
    signal.signal(signal.SIGTERM, lambda *a: done.set())
    print(f"HEOS simulator on {args.host}: CLI {cli.server_address[1]}, /_sim/ {sim.server_address[1]}", flush=True)
    try:
        done.wait()
    except KeyboardInterrupt:
        pass
    finally:
        for server in (cli, sim):
            server.shutdown()
            server.server_close()


if __name__ == "__main__":
    sys.exit(main())
