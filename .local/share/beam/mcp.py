#!/usr/bin/env python3
"""beam mcp: a local MCP server over stdio, so any MCP client can control the TVs.

`beam mcp` runs this. An MCP client (Claude Desktop, Cursor, VS Code, Claude Code...)
starts it and speaks JSON-RPC 2.0 to it, one message per line on stdin and stdout.
Every tool runs a fixed `beam` command, built from validated arguments as an argv list,
never through a shell, and returns what beam printed (its --json output where it has one).
There's no control logic here: beam does the work.

It speaks both eras of the protocol: the current, stateless one (2026-07-28: each request
carries its version in _meta, and server/discover says what's supported) and the earlier
ones that start with an initialize handshake (2024-11-05 to 2025-11-25).

Only JSON-RPC goes to stdout. Logs go to stderr, and so does anything a child process
might print by accident: stdout's file descriptor is moved aside at start.
"""
import argparse
import json
import os
import re
import signal
import stat
import subprocess
import sys
import threading

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import tvcommon  # noqa: E402  (beside this file: its log)

SERVER_INFO = {"name": "beam", "title": "Beam", "version": "1.0.0"}
MODERN = ["2026-07-28"]                                         # per-request _meta
LEGACY = ["2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"]  # initialize handshake
META_VERSION = "io.modelcontextprotocol/protocolVersion"
META_CAPS = "io.modelcontextprotocol/clientCapabilities"
META_SERVER = "io.modelcontextprotocol/serverInfo"

PARSE_ERROR, INVALID_REQUEST, METHOD_NOT_FOUND, INVALID_PARAMS, INTERNAL = -32700, -32600, -32601, -32602, -32603
UNSUPPORTED_VERSION = -32022
MAX_LINE = 1 << 20      # bytes in one message
MAX_OUTPUT = 64 * 1024  # characters of a command's output in a result
MAX_CALLS = 4           # tool calls running at once; more are answered "busy"

INSTRUCTIONS = (
    "Controls the user's TVs (LG, Samsung, Android TV, DLNA, or one plugged in over HDMI-CEC) "
    "and speakers (Sonos, HEOS, MusicCast) through Beam. "
    "Look first: status and list_tvs. Commands go to the current TV unless `tv` names another "
    "from list_tvs; if the user names a TV that isn't there, ask rather than guess. Ask the "
    "user before turning a TV off when they didn't ask for it, and before running a scene. "
    "If a call fails, tell the user what it said; `beam doctor` (run by the user) explains the setup.")

# beam's own commands: a scene can't be called one of these (beam would run the command).
BUILTINS = {"setup", "discover", "tvs", "speakers", "use", "link", "forget", "status", "tv", "sonos",
            "vol", "volume", "mute", "unmute", "apps", "cast", "seek", "videos", "gui", "screen", "headless",
            "devmode", "wait-tv", "firewall", "scenes", "mpris", "menu", "web", "mcp", "doctor", "logs", "log", "help"}
# Remote keys every kind of TV takes (each tool maps them to its own names). No POWER:
# turning a TV off goes through power_off, which clients confirm.
KEYS = ["UP", "DOWN", "LEFT", "RIGHT", "ENTER", "BACK", "HOME", "EXIT", "MENU", "INFO",
        "VOLUMEUP", "VOLUMEDOWN", "MUTE", "CHANNELUP", "CHANNELDOWN", "PLAY", "PAUSE", "STOP",
        "FASTFORWARD", "REWIND", "RED", "GREEN", "YELLOW", "BLUE", *"0123456789"]
NAME = re.compile(r"^[a-z0-9_]+$")   # tvcommon's NAME_RE: any name beam tvs lists
SCENE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$")
URL = re.compile(r"^https?://[^\s]+$", re.IGNORECASE)
YT_ID = re.compile(r"^[A-Za-z0-9_-]{11}$")
# What cast plays (its VIDEO_EXTS): a cast serves the file over HTTP, so nothing else.
VIDEO_EXTS = {".mp4", ".mkv", ".webm", ".mov", ".m4v", ".avi", ".ts", ".mpg", ".mpeg", ".wmv", ".flv"}
YT_URL = re.compile(r"^https://([a-z]+\.)?(youtube\.com|youtu\.be)/[^\s]+$", re.IGNORECASE)


def log(*parts):
    print("beam mcp:", *parts, file=sys.stderr, flush=True)
    tvcommon.log("mcp", "WARN", " ".join(str(p) for p in parts))


# ---------- the tools ----------

TV = {"type": "string", "pattern": NAME.pattern, "maxLength": 256,
      "description": "A TV's name from list_tvs. Default: the current TV."}
NO_ARGS = {"type": "object", "properties": {}, "additionalProperties": False}


def schema(props, required=()):
    return {"type": "object", "properties": {**props, "tv": TV}, "required": list(required),
            "additionalProperties": False}


def hints(read_only=False, destructive=False, idempotent=False, open_world=False):
    if read_only:
        return {"readOnlyHint": True, "openWorldHint": open_world}
    return {"readOnlyHint": False, "destructiveHint": destructive, "idempotentHint": idempotent,
            "openWorldHint": open_world}


TOOLS = [
    {"name": "status", "title": "TV status",
     "description": "What the TV is doing: power, the app on screen, volume, the linked speaker, the TVs and scenes set up (JSON).",
     "inputSchema": schema({}), "annotations": hints(read_only=True)},
    {"name": "list_tvs", "title": "List TVs",
     "description": "The TVs set up, as JSON: name, kind, host, and which is current.",
     "inputSchema": NO_ARGS, "annotations": hints(read_only=True)},
    {"name": "list_speakers", "title": "List speakers",
     "description": "The speakers set up (Sonos, HEOS, MusicCast), as JSON: name, kind and host.",
     "inputSchema": NO_ARGS, "annotations": hints(read_only=True)},
    {"name": "power_on", "title": "Turn the TV on",
     "description": "Turn the TV on, and optionally wait until it answers. An LG TV in Screen Off "
                    "(status says screen_off: true, the sound on and the picture dark) gets its screen back on.",
     "inputSchema": schema({
         "wait": {"type": "boolean", "description": "Wait (up to 40 s) until the TV answers. Default false."},
     }),
     "annotations": hints(idempotent=True)},
    {"name": "power_off", "title": "Turn the TV off",
     "description": "Turn the TV off. Confirm with the user first unless they asked for that.",
     "inputSchema": schema({}),
     "annotations": hints(destructive=True, idempotent=True)},
    {"name": "volume", "title": "Volume",
     "description": "Set the volume (0-100), step it up or down, mute or unmute: the TV's speaker, or the speaker linked to it.",
     "inputSchema": schema({
         "action": {"type": "string", "enum": ["set", "up", "down", "mute", "unmute"]},
         "level": {"type": "integer", "minimum": 0, "maximum": 100, "description": "For set: the volume, 0 to 100."},
     }, ["action"]),
     "annotations": hints()},
    {"name": "open_app", "title": "Open an app",
     "description": "Open an app on the TV by name, e.g. netflix, youtube, plex.",
     "inputSchema": schema({"app": {"type": "string", "minLength": 1, "maxLength": 100}}, ["app"]),
     "annotations": hints(idempotent=True)},
    {"name": "press_key", "title": "Press remote keys",
     "description": "Press remote-control keys on the TV, in order.",
     "inputSchema": schema({"keys": {"type": "array", "items": {"type": "string", "enum": KEYS},
                                     "minItems": 1, "maxItems": 20}}, ["keys"]),
     "annotations": hints()},
    {"name": "type_text", "title": "Type text",
     "description": "Type text into the search box open on the TV (LG and Android TV), optionally pressing Enter.",
     "inputSchema": schema({"text": {"type": "string", "minLength": 1, "maxLength": 300},
                            "enter": {"type": "boolean", "description": "Press Enter after typing. Default false."}},
                           ["text"]),
     "annotations": hints()},
    {"name": "run_scene", "title": "Run a scene",
     "description": "Run one of the user's scenes (names in status). A scene can run any beam command, "
                    "turning TVs off included: confirm with the user first.",
     "inputSchema": schema({"name": {"type": "string", "pattern": SCENE.pattern}}, ["name"]),
     "annotations": hints(destructive=True)},
    {"name": "cast", "title": "Cast a video",
     "description": "Play a video file (an absolute path on this machine) or a web link on the TV. It replaces what's being cast.",
     "inputSchema": schema({"source": {"type": "string", "minLength": 1, "maxLength": 4096,
                                       "description": "An absolute path to a video file, or an http(s) link."}},
                           ["source"]),
     "annotations": hints(open_world=True)},
    # No `tv`: there's one cast queue, whichever TV it plays on, and pause and stop act on it
    # wherever it is. As in `beam cast`, a queue that's playing or paused stays on its TV;
    # resume, next and prev start one on the current TV only when it had stopped.
    {"name": "cast_control", "title": "Control the cast",
     "description": "Control the cast queue (there's one, whichever TV it plays on): pause, resume, next, prev, "
                    "stop, or status (JSON). A queue that's playing or paused stays on its own TV, whichever "
                    "TV is current; resume, next and prev move it to the current TV only when it had "
                    "stopped, finished or failed.",
     "inputSchema": {"type": "object", "properties": {
         "action": {"type": "string", "enum": ["pause", "resume", "next", "prev", "stop", "status"]}},
         "required": ["action"], "additionalProperties": False},
     "annotations": hints()},
    {"name": "youtube_search", "title": "Search YouTube",
     "description": "Search YouTube; returns a JSON list of videos (id, title, channel, duration) to play with youtube_play.",
     "inputSchema": schema({"query": {"type": "string", "minLength": 1, "maxLength": 120},
                            "limit": {"type": "integer", "minimum": 1, "maximum": 15, "description": "Default 10."}},
                           ["query"]),
     "annotations": hints(read_only=True, open_world=True)},
    {"name": "youtube_play", "title": "Play a YouTube video",
     "description": "Play a YouTube video on the TV, by its 11-character id or its link.",
     "inputSchema": schema({"video": {"type": "string", "minLength": 1, "maxLength": 300}}, ["video"]),
     "annotations": hints(idempotent=True, open_world=True)},
]
TOOLS_BY_NAME = {t["name"]: t for t in TOOLS}
TIMEOUTS = {"status": 30, "list_tvs": 15, "list_speakers": 15, "power_on": 60, "power_off": 60, "volume": 30, "open_app": 30,
            "press_key": 30, "type_text": 30, "run_scene": 180, "cast": 90, "cast_control": 30,
            "youtube_search": 45, "youtube_play": 60}


class BadArgs(Exception):
    """An argument that isn't allowed: comes back to the model as a tool error."""


def check(value, sch, where="arguments"):
    """Validate value against the small subset of JSON Schema the tools use."""
    t = sch.get("type")
    if t == "object":
        if not isinstance(value, dict):
            raise BadArgs(f"{where} must be an object")
        props = sch.get("properties", {})
        for k in sch.get("required", []):
            if k not in value:
                raise BadArgs(f"{k} is required")
        for k, v in value.items():
            if k not in props:
                raise BadArgs(f"unknown argument {k!r}")
            check(v, props[k], k)
        return
    if t == "string":
        if not isinstance(value, str):
            raise BadArgs(f"{where} must be a string")
        if len(value) < sch.get("minLength", 0) or len(value) > sch.get("maxLength", 1 << 30):
            raise BadArgs(f"{where} must be {sch.get('minLength', 0)} to {sch.get('maxLength')} characters")
        if "pattern" in sch and not re.search(sch["pattern"], value):
            raise BadArgs(f"{where} isn't a valid value")
    elif t == "integer":
        if not isinstance(value, int) or isinstance(value, bool):
            raise BadArgs(f"{where} must be a whole number")
        if value < sch.get("minimum", value) or value > sch.get("maximum", value):
            raise BadArgs(f"{where} must be {sch['minimum']} to {sch['maximum']}")
    elif t == "boolean":
        if not isinstance(value, bool):
            raise BadArgs(f"{where} must be true or false")
    elif t == "array":
        if not isinstance(value, list):
            raise BadArgs(f"{where} must be a list")
        if len(value) < sch.get("minItems", 0) or len(value) > sch.get("maxItems", 1 << 30):
            raise BadArgs(f"{where} must have {sch.get('minItems', 0)} to {sch.get('maxItems')} items")
        for v in value:
            check(v, sch["items"], where)
    if "enum" in sch and value not in sch["enum"]:
        raise BadArgs(f"{where} must be one of: {', '.join(map(str, sch['enum']))}")


def plain(value, what):
    """Free text for beam: no control characters, and not something beam could take as an option."""
    if any(ord(c) < 32 or ord(c) == 127 for c in value):
        raise BadArgs(f"{what} can't contain control characters")
    if value.lstrip().startswith("-"):
        raise BadArgs(f"{what} can't start with '-'")
    if not value.strip():
        raise BadArgs(f"{what} is empty")
    return value


def cast_source(src):
    if src.startswith("-"):
        raise BadArgs("source can't start with '-'")
    if any(ord(c) < 32 or ord(c) == 127 for c in src):
        raise BadArgs("source can't contain control characters")
    if URL.match(src):
        return src
    path = os.path.expanduser(src)
    if not os.path.isabs(path):
        raise BadArgs("source must be an absolute path to a file, or an http(s) link")
    # The file itself, links and .. resolved: what's checked here is what cast gets.
    path = os.path.realpath(path)
    if any(ord(c) < 32 or ord(c) == 127 for c in path):  # a link to such a name: cast reads one path a line
        raise BadArgs("source can't lead to a file name with control characters")
    try:
        st = os.stat(path)
    except OSError:
        raise BadArgs(f"no such file: {src}") from None
    if not stat.S_ISREG(st.st_mode):
        raise BadArgs(f"not a regular file: {src}")
    if os.path.splitext(path)[1].lower() not in VIDEO_EXTS:
        raise BadArgs(f"not a video file ({', '.join(sorted(VIDEO_EXTS))}): {src}")
    return path


def youtube_video(v):
    if YT_ID.match(v):
        # An id can start with '-', which a TV tool could take for an option: send it as a link.
        return f"https://www.youtube.com/watch?v={v}" if v.startswith("-") else v
    if YT_URL.match(v):
        return v
    raise BadArgs("video must be an 11-character YouTube id or a https://youtube.com / youtu.be link")


# ---------- running beam ----------

class Result:
    def __init__(self, text, error=False):
        self.text, self.error = text, error


class Beam:
    """Runs beam for the tools. tv/sonos: beam -t / -s from `beam -t NAME mcp`."""

    def __init__(self, beam="beam", tv="", sonos=""):
        self.beam, self.tv, self.sonos = beam, tv, sonos
        self.env = dict(os.environ)
        # Clients often start servers with a short PATH (a Mac app's has no ~/.local/bin):
        # beam's own folder goes last, so it finds its sibling tools when PATH doesn't.
        here = os.path.dirname(beam) if os.sep in beam else ""
        if here:
            self.env["PATH"] = self.env.get("PATH", os.defpath) + os.pathsep + here
        self.lock = threading.Lock()
        self.procs = {}         # request id -> the running process, to cancel it
        self.cancelled = set()  # request ids cancelled: their later commands don't start

    def argv(self, args, tv=None):
        pin = tv or self.tv
        return [self.beam, *(["-t", pin] if pin else []), *(["-s", self.sonos] if self.sonos else []), *args]

    def run(self, argv, timeout, key=None, input=None):
        """(returncode, stdout, stderr); returncode None on a timeout or cancel. `input` (a link,
        a path or a search) goes on its stdin, never in argv, which any program here can read."""
        with self.lock:   # started and registered together, so a cancel either stops it or comes first
            if key is not None and key in self.cancelled:
                return None, "", "cancelled"
            try:
                p = subprocess.Popen(argv, stdin=subprocess.DEVNULL if input is None else subprocess.PIPE,
                                     stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                     text=True, errors="replace", env=self.env, start_new_session=True)
            except OSError as e:
                return 127, "", f"can't run {argv[0]}: {e.strerror}"
            if key is not None:
                self.procs[key] = p
        try:
            out, err = p.communicate(input=input, timeout=timeout)
            return p.returncode, out, err
        except subprocess.TimeoutExpired:
            kill(p)
            p.communicate()
            return None, "", f"no answer within {timeout} s"
        finally:
            if key is not None:
                with self.lock:
                    self.procs.pop(key, None)

    def cancel_locked(self, key):
        """Mark a call cancelled (with self.lock held); returns its running process, to kill."""
        self.cancelled.add(key)
        return self.procs.get(key)

    def names(self, args, field, key=None):
        """A lookup (beam tvs --json, beam scenes) for checking arguments. Without the startup
        pin, so a pinned TV that's gone doesn't stop a call that names one that's there (beam
        lists these without picking a TV, so a default that's gone doesn't either); under the
        call's key, so a cancel stops it too."""
        code, out, _ = self.run([self.beam, *args], 15, key)
        if code != 0:
            return None
        try:
            return {str(r.get(field)) for r in json.loads(out)} if field else set(out.split())
        except (ValueError, AttributeError, TypeError):
            return None


def kill(p):
    """Stop a command and whatever it started (it runs in its own process group)."""
    for sig in (signal.SIGTERM, signal.SIGKILL):
        try:
            os.killpg(p.pid, sig)
        except (ProcessLookupError, PermissionError):
            return
        try:
            p.wait(timeout=3)
            return
        except subprocess.TimeoutExpired:
            continue


def outcome(code, out, err, what):
    out, err = (out or "").strip(), (err or "").strip()
    if code == 0:
        return Result(clip(out or "done"))
    if code is None:
        return Result(f"{what}: {err}", error=True)
    tail = "\n".join(err.splitlines()[-20:]) or out[-2000:] or f"exit status {code}"
    return Result(clip(f"{what} failed: {tail}"), error=True)


def clip(text):
    return text if len(text) <= MAX_OUTPUT else text[:MAX_OUTPUT] + "\n[cut short]"


def call_tool(beam, name, args, key=None):
    """Validate and run one tool. Returns a Result; BadArgs for arguments that aren't allowed."""
    tool = TOOLS_BY_NAME[name]
    check(args, tool["inputSchema"])
    tv = args.get("tv")
    if tv is not None:
        known = beam.names(["tvs", "--json"], "name", key)
        if known is None:
            return Result("couldn't list the TVs (beam tvs --json failed)", error=True)
        if tv not in known:
            raise BadArgs(f"no TV called {tv!r}; the TVs are: {', '.join(sorted(known)) or 'none (run beam setup)'}")
    timeout = TIMEOUTS[name]

    def run(*cmd, t=timeout, input=None):
        argv = beam.argv(list(cmd), tv)
        return outcome(*beam.run(argv, t, key, input=input), "beam " + " ".join(cmd[:2]))

    if name == "status":
        return run("status", "--json")
    if name == "list_tvs":
        return run("tvs", "--json")
    if name == "list_speakers":
        return run("speakers", "--json")
    if name == "power_off":
        return run("tv", "off")
    if name == "power_on":
        r = run("tv", "on")
        if r.error or not args.get("wait"):
            return r
        w = run("wait-tv", "40", t=50)
        return Result(f"{r.text}\n{w.text}", error=w.error)
    if name == "volume":
        action, level = args["action"], args.get("level")
        if (action == "set") != (level is not None):
            raise BadArgs("level goes with action set, and only with it")
        if action == "set":
            return run("vol", str(level))
        return run(*{"up": ("vol", "up"), "down": ("vol", "down"), "mute": ("mute",), "unmute": ("unmute",)}[action])
    if name == "open_app":
        return run("tv", "app", plain(args["app"], "app"))
    if name == "press_key":
        return run("tv", "key", *args["keys"])
    if name == "type_text":
        text = plain(args["text"], "text")
        return run("tv", "type", *(["--enter"] if args.get("enter") else []), text)
    if name == "run_scene":
        scene = args["name"]
        scenes = beam.names(["scenes"], None, key)
        if scene in BUILTINS or scenes is None or scene not in scenes:
            raise BadArgs(f"no scene called {scene!r}; the scenes are: {', '.join(sorted(scenes or ())) or 'none'}")
        return run(scene)
    if name == "cast":
        return run("cast", "--stdin", input=cast_source(args["source"]) + "\n")
    if name == "cast_control":
        action = args["action"]
        return run("cast", "status", "--json") if action == "status" else run("cast", action)
    if name == "youtube_search":
        r = run("tv", "ytsearch", "--stdin", input=plain(args["query"], "query") + "\n")
        if r.error:
            return r
        rows = []
        for line in r.text.splitlines():
            try:
                v = json.loads(line)
            except ValueError:
                continue
            if isinstance(v, dict) and YT_ID.match(str(v.get("id", ""))):
                rows.append({k: v.get(k) for k in ("id", "title", "channel", "duration")})
        return Result(json.dumps(rows[:args.get("limit", 10)], ensure_ascii=False))
    if name == "youtube_play":
        return run("tv", "youtube", "--stdin", input=youtube_video(args["video"]) + "\n")
    raise AssertionError(name)


# ---------- the protocol ----------

class RpcError(Exception):
    def __init__(self, code, message, data=None):
        super().__init__(message)
        self.code, self.message, self.data = code, message, data


class Server:
    def __init__(self, beam, out):
        self.beam, self.out = beam, out
        self.write_lock = threading.Lock()
        self.inflight = set()   # tools/call ids running
        self.idle = threading.Condition(beam.lock)   # signalled when a call ends

    def send(self, msg):
        line = json.dumps(msg, ensure_ascii=False, separators=(",", ":")) + "\n"
        try:
            data = line.encode()
        except UnicodeEncodeError:   # a lone surrogate (in an id, say): \u escapes are still valid JSON
            data = (json.dumps(msg, separators=(",", ":")) + "\n").encode()
        with self.write_lock:
            try:
                self.out.write(data)
                self.out.flush()
            except (BrokenPipeError, ValueError, OSError):
                pass

    def reply(self, mid, result=None, error=None):
        if error is not None:
            err = {"code": error.code, "message": error.message}
            if error.data is not None:
                err["data"] = error.data
            self.send({"jsonrpc": "2.0", "id": mid, "error": err})
        else:
            self.send({"jsonrpc": "2.0", "id": mid, "result": result})

    def handle_line(self, raw):
        try:
            msg = json.loads(raw.decode("utf-8"))
        except (UnicodeDecodeError, ValueError, RecursionError):   # nested deeper than the decoder goes
            return self.reply(None, error=RpcError(PARSE_ERROR, "Parse error: not JSON"))
        if not isinstance(msg, dict):
            return self.reply(None, error=RpcError(INVALID_REQUEST, "Invalid request: send one JSON-RPC object per line"))
        mid = msg.get("id")
        id_ok = "id" in msg and isinstance(mid, (str, int)) and not isinstance(mid, bool)
        method = msg.get("method")
        if msg.get("jsonrpc") != "2.0" or not isinstance(method, str) or ("id" in msg and not id_ok):
            if "method" not in msg and ("result" in msg or "error" in msg):
                return None   # a response from the client: we never send requests, so ignore it
            return self.reply(mid if id_ok else None, error=RpcError(INVALID_REQUEST, "Invalid request"))
        params = msg.get("params", {})
        if not isinstance(params, dict):
            if not id_ok:
                return None
            return self.reply(mid, error=RpcError(INVALID_PARAMS, "params must be an object"))
        if not id_ok:
            return self.notification(method, params)
        try:
            modern = self.era(params)
            if method == "tools/call":
                return self.start_call(mid, params, modern)
            result = self.request(method, params, modern)
        except RpcError as e:
            return self.reply(mid, error=e)
        except Exception as e:   # never crash on one request
            log(f"error in {method}: {e!r}")
            tvcommon.log_traceback("mcp", e)
            return self.reply(mid, error=RpcError(INTERNAL, "Internal error"))
        self.reply(mid, self.finish(result, modern))

    @staticmethod
    def era(params):
        """The modern version this request names in _meta, or None for the legacy era. A request
        that names a legacy version in _meta is served as a legacy one: the error lists those
        versions too, so a client that picks one from it isn't turned away again."""
        meta = params.get("_meta")
        if not isinstance(meta, dict) or META_VERSION not in meta:
            return None
        version = meta[META_VERSION]
        if not isinstance(version, str):
            raise RpcError(INVALID_PARAMS, f"_meta {META_VERSION} must be a string")
        if version in LEGACY:
            return None
        if version not in MODERN:
            raise RpcError(UNSUPPORTED_VERSION, "Unsupported protocol version",
                           {"supported": MODERN + LEGACY, "requested": version})
        if not isinstance(meta.get(META_CAPS), dict):
            raise RpcError(INVALID_PARAMS, f"_meta {META_CAPS} is required")
        return version

    @staticmethod
    def finish(result, modern):
        if modern:
            result = {"resultType": "complete", **result,
                      "_meta": {**result.get("_meta", {}), META_SERVER: SERVER_INFO}}
        return result

    def notification(self, method, params):
        if method == "notifications/cancelled":
            rid = params.get("requestId")
            if isinstance(rid, (str, int)) and not isinstance(rid, bool):
                with self.beam.lock:
                    if rid not in self.inflight:
                        return   # finished already, or never ours
                    p = self.beam.cancel_locked(rid)
                if p:   # killing can wait a few seconds: not on the thread that reads stdin
                    threading.Thread(target=kill, args=(p,), daemon=True).start()
        # notifications/initialized and anything else: nothing to do

    def request(self, method, params, modern):
        caps = {"tools": {"listChanged": False}}
        if method == "initialize" and not modern:
            asked = params.get("protocolVersion")
            version = asked if asked in LEGACY else LEGACY[0]
            return {"protocolVersion": version, "capabilities": caps, "serverInfo": SERVER_INFO,
                    "instructions": INSTRUCTIONS}
        if method == "server/discover":
            if not modern:
                raise RpcError(INVALID_PARAMS, f"server/discover needs _meta {META_VERSION} (one of {', '.join(MODERN)})")
            return {"supportedVersions": MODERN, "capabilities": caps, "instructions": INSTRUCTIONS,
                    "ttlMs": 3600000, "cacheScope": "public"}
        if method == "ping":
            return {}
        if method == "tools/list":
            result = {"tools": TOOLS}
            if modern:
                result |= {"ttlMs": 3600000, "cacheScope": "public"}
            return result
        raise RpcError(METHOD_NOT_FOUND, f"Method not found: {method}")

    def start_call(self, mid, params, modern):
        name, args = params.get("name"), params.get("arguments", {})
        if not isinstance(name, str) or name not in TOOLS_BY_NAME:
            raise RpcError(INVALID_PARAMS, f"Unknown tool: {name}")
        if args is None:
            args = {}
        if not isinstance(args, dict):
            raise RpcError(INVALID_PARAMS, "arguments must be an object")
        with self.beam.lock:
            if mid in self.inflight:
                raise RpcError(INVALID_REQUEST, f"request id {mid!r} is already in use")
            busy = len(self.inflight) >= MAX_CALLS
            if not busy:
                self.inflight.add(mid)
        if busy:   # answered now, without blocking the reader (so cancels still get through)
            text = f"{name}: busy, {MAX_CALLS} calls are already running; try again when one finishes"
            return self.reply(mid, self.finish({"content": [{"type": "text", "text": text}], "isError": True}, modern))
        try:
            threading.Thread(target=self.do_call, args=(mid, name, args, modern), daemon=True).start()
        except RuntimeError:   # no thread to be had: free the slot rather than hold it forever
            with self.beam.lock:
                self.inflight.discard(mid)
                self.idle.notify_all()
            raise RpcError(INTERNAL, "Internal error: can't start the call") from None

    def do_call(self, mid, name, args, modern):
        try:
            r = call_tool(self.beam, name, args, key=mid)
        except BadArgs as e:
            r = Result(f"{name}: {e}", error=True)
        except Exception as e:
            log(f"error in {name}: {e!r}")
            tvcommon.log_traceback("mcp", e)
            r = Result(f"{name}: internal error", error=True)
        # The call stays in flight until its reply is written, so serve() can't return (and the
        # process exit) between the two.
        try:
            with self.beam.lock:
                cancelled = mid in self.beam.cancelled
            if not cancelled:   # the client gave up on it: no reply
                self.reply(mid, self.finish({"content": [{"type": "text", "text": r.text}], "isError": r.error},
                                            modern))
        finally:
            with self.beam.lock:
                self.inflight.discard(mid)
                self.beam.cancelled.discard(mid)   # a cancel that came in while replying, too
                self.idle.notify_all()

    def serve(self, stdin):
        while True:
            raw = stdin.readline(MAX_LINE + 1)
            if not raw:
                break
            if len(raw) > MAX_LINE and not raw.endswith(b"\n"):
                while True:   # skip the rest of an oversized line
                    more = stdin.readline(MAX_LINE)
                    if not more or more.endswith(b"\n"):
                        break
                self.reply(None, error=RpcError(INVALID_REQUEST, "Invalid request: message too large"))
                continue
            if raw.strip():
                self.handle_line(raw.strip())
        # stdin closed: the client is done. Let calls in flight finish (each has a timeout).
        with self.idle:
            while self.inflight:
                self.idle.wait()


def main(argv=None):
    p = argparse.ArgumentParser(
        prog="beam mcp",
        description="A local MCP server over stdio, so an AI app (Claude Desktop, Cursor, VS Code, "
                    "Claude Code...) can control your TVs. Your MCP client starts it; you don't run it "
                    "yourself. Add it to the client as the command `beam` with the argument `mcp`.",
        epilog="Tools: " + ", ".join(t["name"] for t in TOOLS) + ". "
               "Setup snippets: https://github.com/eyadsibai/beam-tv/blob/main/docs/using-beam.md#from-an-ai-agent")
    p.add_argument("--tv", default="", help=argparse.SUPPRESS)      # from beam -t
    p.add_argument("--sonos", default="", help=argparse.SUPPRESS)   # from beam -s
    p.add_argument("--beam", default="beam", help=argparse.SUPPRESS)
    a = p.parse_args(argv)
    # Only JSON-RPC on stdout: keep it for ourselves, and point fd 1 at stderr, so a stray
    # print (ours or a child's) can't corrupt the stream.
    out = os.fdopen(os.dup(1), "wb")
    os.dup2(2, 1)
    sys.stdout = sys.stderr
    if sys.stdin.isatty():
        log("this is an MCP server: an AI app starts it and talks to it on stdin. See beam mcp --help.")
    server = Server(Beam(a.beam, a.tv, a.sonos), out)
    try:
        server.serve(sys.stdin.buffer)
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    tvcommon.run_logged("mcp", main)
