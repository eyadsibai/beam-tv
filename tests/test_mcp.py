"""beam mcp: the MCP server, driven over pipes as a client would, with a stand-in beam
(or the real beam with stand-in TV tools) so nothing reaches a TV."""
import importlib.util
import json
import os
import pathlib
import queue
import re
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import unittest.mock

ROOT = pathlib.Path(__file__).resolve().parents[1]
MCP = ROOT / ".local" / "share" / "beam" / "mcp.py"
# The bash beam runs beam-core tv for an LG, Samsung or Android TV: here, a stand-in that runs
# the lgtv, samsungtv or androidtv stub on PATH
STUB_CORE = str(ROOT / "tests" / "stubs" / "beam-core")
spec = importlib.util.spec_from_file_location("beammcp", MCP)
mcp = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mcp)

MODERN_META = {"io.modelcontextprotocol/protocolVersion": "2026-07-28",
               "io.modelcontextprotocol/clientInfo": {"name": "test", "version": "1"},
               "io.modelcontextprotocol/clientCapabilities": {}}

# A stand-in beam: logs its argv, and answers like beam does for the read commands.
STUB_BEAM = r'''#!{python}
import json, os, sys
os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN
args = sys.argv[1:]
logged = args + (["<stdin>", sys.stdin.read()] if "--stdin" in args else [])
with open(os.environ["STUB_LOG"], "a") as f:
    f.write(json.dumps(logged) + "\n")
if args[:2] == ["-t", "gone"]:
    print("beam: no TV called 'gone' (known: living_room, bedroom)", file=sys.stderr)
    sys.exit(2)
if args == ["tvs", "--json"] and os.path.exists(os.environ["STUB_LOG"] + ".slow"):
    import time; time.sleep(60)
while args[:1] in (["-t"], ["-s"]):
    args = args[2:]
if args == ["tvs", "--json"]:
    print(json.dumps([{"name": "living_room", "kind": "lg", "host": "192.0.2.20", "current": True},
                      {"name": "bedroom", "kind": "androidtv", "host": "192.0.2.30", "current": False},
                      {"name": "a" * 65, "kind": "dlna", "host": "192.0.2.40", "current": False}]))
elif args == ["speakers", "--json"]:
    print(json.dumps([{"name": "arc", "host": "192.0.2.50"}]))
elif args == ["scenes"]:
    print("movie\nnight")
elif args == ["status", "--json"]:
    print(json.dumps({"tv": {"id": "living_room", "on": True}}))
elif args[:2] == ["tv", "ytsearch"]:
    print("not json")
    for i in range(12):
        print(json.dumps({"id": f"abcdefghij{i % 10}", "title": f"t{i}", "channel": "c", "duration": 60}))
    print(json.dumps({"id": "short", "title": "bad id"}))
elif args == ["cast", "status", "--json"]:
    print(json.dumps({"state": "playing"}))
elif args[:3] == ["tv", "app", "broken"]:
    print("lgtv: no app called broken", file=sys.stderr)
    sys.exit(1)
else:
    print("ok: " + " ".join(args))
'''

TV_TOOLS = ("lgtv", "samsungtv", "androidtv", "cast", "dlna", "tv-screen", "sonos", "mpris")


class Client:
    """The server as a subprocess, spoken to one line at a time."""

    def __init__(self, argv, env):
        self.p = subprocess.Popen(argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                  env=env)
        self.lines = queue.Queue()
        self.raw = []   # every line the server wrote to stdout
        self.err = []   # and to stderr, drained as it comes so the pipe never fills
        threading.Thread(target=self._read, daemon=True).start()
        self.err_reader = threading.Thread(target=lambda: self.err.extend(self.p.stderr), daemon=True)
        self.err_reader.start()
        self.next_id = 0

    def _read(self):
        for line in self.p.stdout:
            self.raw.append(line)
            self.lines.put(line)
        self.lines.put(None)

    def write(self, data):
        self.p.stdin.write(data)
        self.p.stdin.flush()

    def send(self, msg):
        self.write(json.dumps(msg).encode() + b"\n")

    def recv(self, timeout=30):
        line = self.lines.get(timeout=timeout)
        if line is None:
            raise EOFError("server closed stdout")
        return json.loads(line)

    def request(self, method, params=None, modern=False):
        self.next_id += 1
        params = dict(params or {})
        if modern:
            params["_meta"] = MODERN_META
        self.send({"jsonrpc": "2.0", "id": self.next_id, "method": method, "params": params})
        msg = self.recv()
        assert msg.get("id") == self.next_id, msg
        return msg

    def call(self, name, arguments=None, modern=False):
        msg = self.request("tools/call", {"name": name, "arguments": arguments or {}}, modern)
        return msg["result"]

    def close(self):
        if self.p.stdout.closed:
            return
        if not self.p.stdin.closed:
            self.p.stdin.close()
        try:
            self.p.wait(timeout=30)   # it should exit on EOF; if not, the TimeoutExpired fails the test
        except subprocess.TimeoutExpired:
            self.p.kill()
            self.p.wait(timeout=10)
            raise
        finally:
            # A child that inherited stderr can keep it open after the server is gone: don't wait on it for long.
            self.err_reader.join(timeout=5)
            self.stderr = b"".join(self.err).decode(errors="replace")
            self.p.stdout.close()
            if not self.err_reader.is_alive():
                self.p.stderr.close()


class Scratch(unittest.TestCase):
    """A scratch HOME with every TV tool on PATH a stub that fails, so nothing real runs."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = pathlib.Path(self.tmp.name)
        self.stubs = self.root / "stubs"
        self.stubs.mkdir()
        for tool in TV_TOOLS:
            self.stub(tool, "#!/bin/sh\nexit 1\n")
        self.env = {**os.environ, "BEAM_NO_CORE": "1", "BEAM_CORE_BIN": STUB_CORE,
                    "HOME": str(self.root), "XDG_CONFIG_HOME": str(self.root / "config"),
                    "XDG_STATE_HOME": str(self.root / "state"),
                    "PATH": f"{self.stubs}{os.pathsep}{os.environ['PATH']}"}
        for var in ("BEAM_TV", "BEAM_SONOS", "BEAM_PYTHON", "CAST_HOST", "LGTV_HOST", "SAMSUNGTV_HOST",
                    "ANDROIDTV_HOST"):
            self.env.pop(var, None)

    def stub(self, name, text, where=None):
        path = (where or self.stubs) / name
        path.write_text(text)
        path.chmod(0o755)
        return path

    def client(self, *args, beam=None):
        c = Client([sys.executable, "-B", str(MCP), "--beam", str(beam or self.beam), *args], self.env)
        self.addCleanup(lambda: c.p.poll() is None and c.p.kill())
        return c


class StubBeamTests(Scratch):
    def setUp(self):
        super().setUp()
        self.log = self.root / "beam-calls"
        self.env["STUB_LOG"] = str(self.log)
        self.beam = self.stub("beam", STUB_BEAM.replace("{python}", sys.executable))
        self.c = self.client()
        self.addCleanup(self.c.close)
        init = self.c.request("initialize", {"protocolVersion": "2025-06-18", "capabilities": {},
                                             "clientInfo": {"name": "test", "version": "1"}})
        self.assertEqual(init["result"]["protocolVersion"], "2025-06-18")
        self.c.send({"jsonrpc": "2.0", "method": "notifications/initialized"})

    def calls(self):
        if not self.log.exists():
            return []
        return [json.loads(line) for line in self.log.read_text().splitlines()]

    def last_call(self):
        return self.calls()[-1]

    def ok(self, name, args=None):
        r = self.c.call(name, args)
        self.assertFalse(r["isError"], r)
        return r["content"][0]["text"]

    def rejected(self, name, args, says=""):
        before = len(self.calls())
        r = self.c.call(name, args)
        self.assertTrue(r["isError"], (name, args, r))
        self.assertIn(says, r["content"][0]["text"])
        # A rejected call runs nothing but the lookups (beam tvs / scenes)
        for argv in self.calls()[before:]:
            self.assertTrue(argv[-2:] == ["tvs", "--json"] or argv[-1:] == ["scenes"], argv)
        return r

    # ---- handshake ----
    def test_initialize_negotiates_the_version(self):
        for asked, got in [("2025-11-25", "2025-11-25"), ("2024-11-05", "2024-11-05"),
                           ("2099-01-01", "2025-11-25"), (None, "2025-11-25")]:
            with self.subTest(asked=asked):
                r = self.c.request("initialize", {"protocolVersion": asked, "capabilities": {}})["result"]
                self.assertEqual(r["protocolVersion"], got)
                self.assertEqual(r["serverInfo"]["name"], "beam")
                self.assertEqual(r["capabilities"], {"tools": {"listChanged": False}})
                self.assertIn("instructions", r)
                self.assertNotIn("resultType", r)

    def test_modern_requests_carry_their_version(self):
        r = self.c.request("server/discover", modern=True)["result"]
        self.assertEqual(r["supportedVersions"], ["2026-07-28"])
        self.assertEqual(r["resultType"], "complete")
        self.assertEqual(r["_meta"]["io.modelcontextprotocol/serverInfo"]["name"], "beam")
        self.assertIn("tools", r["capabilities"])
        self.assertIsInstance(r["ttlMs"], int)
        self.assertIn(r["cacheScope"], ("public", "private"))
        listed = self.c.request("tools/list", modern=True)["result"]
        self.assertEqual(listed["resultType"], "complete")
        self.assertIn("ttlMs", listed)
        called = self.c.call("list_tvs", modern=True)
        self.assertEqual(called["resultType"], "complete")
        self.assertFalse(called["isError"])

    def test_an_unsupported_modern_version_lists_the_supported_ones(self):
        self.c.next_id += 1
        self.c.send({"jsonrpc": "2.0", "id": self.c.next_id, "method": "tools/list",
                     "params": {"_meta": {**MODERN_META, "io.modelcontextprotocol/protocolVersion": "1900-01-01"}}})
        err = self.c.recv()["error"]
        self.assertEqual(err["code"], -32022)
        self.assertEqual(err["data"], {"supported": ["2026-07-28", "2025-11-25", "2025-06-18", "2025-03-26",
                                                     "2024-11-05"], "requested": "1900-01-01"})
        # a client that picks a legacy version from that list and sends it in _meta is served
        self.c.next_id += 1
        self.c.send({"jsonrpc": "2.0", "id": self.c.next_id, "method": "tools/list",
                     "params": {"_meta": {**MODERN_META, "io.modelcontextprotocol/protocolVersion": "2025-11-25"}}})
        r = self.c.recv()["result"]
        self.assertIn("tools", r)
        self.assertNotIn("resultType", r)

    def test_a_modern_request_without_capabilities_is_invalid_params(self):
        self.c.next_id += 1
        meta = {"io.modelcontextprotocol/protocolVersion": "2026-07-28"}
        self.c.send({"jsonrpc": "2.0", "id": self.c.next_id, "method": "tools/list", "params": {"_meta": meta}})
        self.assertEqual(self.c.recv()["error"]["code"], -32602)
        # and discover without any _meta says which versions to use
        err = self.c.request("server/discover")["error"]
        self.assertEqual(err["code"], -32602)
        self.assertIn("2026-07-28", err["message"])

    def test_ping(self):
        self.assertEqual(self.c.request("ping")["result"], {})

    # ---- errors ----
    def test_unknown_method(self):
        err = self.c.request("resources/list")["error"]
        self.assertEqual(err["code"], -32601)

    def test_malformed_json_and_invalid_requests(self):
        self.c.write(b"{not json\n")
        msg = self.c.recv()
        self.assertEqual(msg["error"]["code"], -32700)
        self.assertIsNone(msg["id"])
        self.c.write(b"\xff\xfe\n")
        self.assertEqual(self.c.recv()["error"]["code"], -32700)
        for bad in ([1, 2], {"jsonrpc": "1.0", "id": 5, "method": "ping"}, {"jsonrpc": "2.0", "id": None, "method": "ping"},
                    {"jsonrpc": "2.0", "id": True, "method": "ping"}, {"jsonrpc": "2.0", "id": 6}):
            with self.subTest(bad=bad):
                self.c.send(bad)
                self.assertEqual(self.c.recv()["error"]["code"], -32600)
        self.c.send({"jsonrpc": "2.0", "id": 7, "method": "tools/list", "params": [1]})
        self.assertEqual(self.c.recv()["error"]["code"], -32602)
        # still answering
        self.assertEqual(self.c.request("ping")["result"], {})

    def test_unknown_tool_and_bad_arguments_object_are_protocol_errors(self):
        err = self.c.request("tools/call", {"name": "rm_rf", "arguments": {}})["error"]
        self.assertEqual(err["code"], -32602)
        self.assertIn("rm_rf", err["message"])
        err = self.c.request("tools/call", {"name": "status", "arguments": [1]})["error"]
        self.assertEqual(err["code"], -32602)

    def test_notifications_and_client_responses_get_no_reply(self):
        self.c.send({"jsonrpc": "2.0", "method": "notifications/cancelled", "params": {"requestId": 99}})
        self.c.send({"jsonrpc": "2.0", "method": "notifications/whatever"})
        self.c.send({"jsonrpc": "2.0", "id": 50, "result": {}})
        self.assertEqual(self.c.request("ping")["id"], self.c.next_id)

    # ---- tools/list ----
    def test_tools_list_names_schemas_and_annotations(self):
        tools = {t["name"]: t for t in self.c.request("tools/list")["result"]["tools"]}
        self.assertEqual(list(tools), ["status", "list_tvs", "list_speakers", "power_on", "power_off", "volume", "open_app",
                                       "press_key", "type_text", "run_scene", "cast", "cast_control",
                                       "youtube_search", "youtube_play"])
        for name, t in tools.items():
            with self.subTest(tool=name):
                self.assertTrue(t["description"] and "\n" not in t["description"])
                s = t["inputSchema"]
                self.assertEqual(s["type"], "object")
                self.assertIs(s["additionalProperties"], False)
                if name not in ("list_tvs", "list_speakers", "cast_control"):
                    self.assertEqual(s["properties"]["tv"]["type"], "string")
                for req in s.get("required", []):
                    self.assertIn(req, s["properties"])
        ann = {n: t["annotations"] for n, t in tools.items()}
        for name in ("status", "list_tvs", "list_speakers", "youtube_search"):
            self.assertIs(ann[name]["readOnlyHint"], True, name)
        for name in ("power_off", "run_scene"):   # what the skill asks about first: clients confirm
            self.assertIs(ann[name]["readOnlyHint"], False)
            self.assertIs(ann[name]["destructiveHint"], True, name)
        # everything else that changes something doesn't make clients ask
        for name in ("power_on", "volume", "open_app", "press_key", "type_text", "cast", "cast_control",
                     "youtube_play"):
            self.assertIs(ann[name]["readOnlyHint"], False)
            self.assertIs(ann[name]["destructiveHint"], False, name)
        self.assertIs(ann["power_on"]["idempotentHint"], True)
        self.assertIs(ann["power_off"]["idempotentHint"], True)
        self.assertIs(ann["cast"]["openWorldHint"], True)
        self.assertIs(ann["volume"]["destructiveHint"], False)
        self.assertIs(ann["youtube_search"]["openWorldHint"], True)
        self.assertNotIn("POWER", tools["press_key"]["inputSchema"]["properties"]["keys"]["items"]["enum"])
        # No wireless screen, Developer Mode, setup or firewall tools
        for word in ("screen", "devmode", "setup", "firewall", "forget", "use"):
            self.assertFalse([n for n in tools if word in n.split("_")], word)

    # ---- the commands each tool runs ----
    def test_tools_run_these_beam_commands(self):
        video = self.root / "film.mkv"
        video.write_bytes(b"x")
        b = str(self.beam)
        cases = [
            ("status", {}, [b, "status", "--json"]),
            ("list_tvs", {}, [b, "tvs", "--json"]),
            ("list_speakers", {}, [b, "speakers", "--json"]),
            ("power_on", {}, [b, "tv", "on"]),
            ("power_on", {"wait": False}, [b, "tv", "on"]),
            ("power_off", {"tv": "bedroom"}, [b, "-t", "bedroom", "tv", "off"]),
            ("power_on", {"wait": True}, [b, "wait-tv", "40"]),
            ("volume", {"action": "set", "level": 0}, [b, "vol", "0"]),
            ("volume", {"action": "set", "level": 100}, [b, "vol", "100"]),
            ("volume", {"action": "up"}, [b, "vol", "up"]),
            ("volume", {"action": "down"}, [b, "vol", "down"]),
            ("volume", {"action": "mute"}, [b, "mute"]),
            ("volume", {"action": "unmute", "tv": "living_room"}, [b, "-t", "living_room", "unmute"]),
            ("open_app", {"app": "prime video"}, [b, "tv", "app", "prime video"]),
            ("press_key", {"keys": ["DOWN", "DOWN", "ENTER"]}, [b, "tv", "key", "DOWN", "DOWN", "ENTER"]),
            ("type_text", {"text": "dune part two"}, [b, "tv", "type", "dune part two"]),
            ("type_text", {"text": "dune", "enter": True}, [b, "tv", "type", "--enter", "dune"]),
            ("run_scene", {"name": "movie"}, [b, "movie"]),
            ("cast", {"source": str(video)}, [b, "cast", "--stdin", "<stdin>", f"{os.path.realpath(video)}\n"]),
            ("cast", {"source": "https://example.com/v?a=1&b=2"},
             [b, "cast", "--stdin", "<stdin>", "https://example.com/v?a=1&b=2\n"]),
            ("cast_control", {"action": "pause"}, [b, "cast", "pause"]),
            ("cast_control", {"action": "next"}, [b, "cast", "next"]),
            ("cast_control", {"action": "stop"}, [b, "cast", "stop"]),
            ("cast_control", {"action": "status"}, [b, "cast", "status", "--json"]),
            # Links, paths and searches go on stdin, never in a command line (any program can read those)
            ("youtube_search", {"query": "lofi"}, [b, "tv", "ytsearch", "--stdin", "<stdin>", "lofi\n"]),
            ("youtube_play", {"video": "dQw4w9WgXcQ"}, [b, "tv", "youtube", "--stdin", "<stdin>", "dQw4w9WgXcQ\n"]),
            ("youtube_play", {"video": "https://youtu.be/dQw4w9WgXcQ"},
             [b, "tv", "youtube", "--stdin", "<stdin>", "https://youtu.be/dQw4w9WgXcQ\n"]),
        ]
        for name, args, argv in cases:
            with self.subTest(tool=name, args=args):
                self.ok(name, args)
                self.assertEqual(self.last_call(), argv[1:])

    def test_tv_maps_to_beam_t_and_is_checked_against_the_tvs(self):
        self.ok("status", {"tv": "bedroom"})
        self.assertEqual(self.last_call(), ["-t", "bedroom", "status", "--json"])
        self.rejected("status", {"tv": "kitchen"}, "no TV called 'kitchen'")
        self.rejected("status", {"tv": "bed"}, "no TV called")        # no prefixes: exact names
        self.rejected("status", {"tv": "-x"}, "tv")
        self.rejected("status", {"tv": "Bedroom"}, "tv")
        self.rejected("status", {"tv": 3}, "tv must be a string")

    def test_json_comes_back_as_beam_printed_it(self):
        self.assertEqual(json.loads(self.ok("list_tvs"))[1]["name"], "bedroom")
        self.assertEqual(json.loads(self.ok("status"))["tv"]["on"], True)
        rows = json.loads(self.ok("youtube_search", {"query": "lofi", "limit": 3}))
        self.assertEqual([r["id"] for r in rows], ["abcdefghij0", "abcdefghij1", "abcdefghij2"])
        self.assertEqual(set(rows[0]), {"id", "title", "channel", "duration"})
        self.assertEqual(len(json.loads(self.ok("youtube_search", {"query": "lofi"}))), 10)

    def test_a_failing_command_is_an_error_result(self):
        r = self.c.call("open_app", {"app": "broken"})
        self.assertTrue(r["isError"])
        self.assertIn("lgtv: no app called broken", r["content"][0]["text"])

    def test_a_missing_beam_is_an_error_result_not_a_crash(self):
        c = self.client(beam=self.root / "nowhere" / "beam")
        self.addCleanup(c.close)
        r = c.call("status")
        self.assertTrue(r["isError"])
        self.assertIn("can't run", r["content"][0]["text"])
        self.assertEqual(c.request("ping")["result"], {})

    def test_argument_checks(self):
        video = self.root / "film.mkv"
        video.write_bytes(b"x")
        (self.root / "folder").mkdir()
        (self.root / "notes.txt").write_text("secret")
        (self.root / "film.mkv.key").write_text("secret")
        os.symlink(video, self.root / "link.mkv")
        cases = [
            ("status", {"nope": 1}, "unknown argument"),
            ("list_tvs", {"tv": "bedroom"}, "unknown argument"),
            ("power_on", {"wait": "yes"}, "wait must be true or false"),
            ("power_on", {"state": "on"}, "unknown argument 'state'"),
            ("power_off", {"wait": True}, "unknown argument 'wait'"),
            ("volume", {"action": "set"}, "level goes with action set"),
            ("volume", {"action": "up", "level": 5}, "level goes with action set"),
            ("volume", {"action": "set", "level": 101}, "level must be 0 to 100"),
            ("volume", {"action": "set", "level": -1}, "level must be 0 to 100"),
            ("volume", {"action": "set", "level": 5.5}, "whole number"),
            ("volume", {"action": "set", "level": True}, "whole number"),
            ("volume", {"action": "set", "level": "20"}, "whole number"),
            ("volume", {"action": "louder"}, "action must be one of"),
            ("open_app", {"app": ""}, "app must be"),
            ("open_app", {"app": "--help"}, "can't start with '-'"),
            ("open_app", {"app": " -x"}, "can't start with '-'"),
            ("open_app", {"app": "net\nflix"}, "control characters"),
            ("open_app", {"app": "x" * 101}, "app must be"),
            ("press_key", {"keys": []}, "keys must have 1 to 20"),
            ("press_key", {"keys": ["POWER"]}, "keys must be one of"),
            ("press_key", {"keys": ["up"]}, "keys must be one of"),
            ("press_key", {"keys": ["UP"] * 21}, "keys must have 1 to 20"),
            ("press_key", {"keys": "UP"}, "keys must be a list"),
            ("type_text", {"text": "-n"}, "can't start with '-'"),
            ("type_text", {"text": "a\tb"}, "control characters"),
            ("type_text", {"text": "   "}, "text is empty"),
            ("type_text", {"text": "x" * 301}, "text must be"),
            ("run_scene", {"name": "party"}, "no scene called 'party'"),
            ("run_scene", {"name": "status"}, "no scene called 'status'"),
            ("run_scene", {"name": "mcp"}, "no scene called 'mcp'"),
            ("cast_control", {"action": "pause", "tv": "bedroom"}, "unknown argument 'tv'"),
            ("run_scene", {"name": "../movie"}, "name isn't a valid value"),
            ("run_scene", {"name": "-t"}, "name isn't a valid value"),
            ("cast", {"source": "film.mkv"}, "absolute path"),
            ("cast", {"source": "-x"}, "can't start with '-'"),
            ("cast", {"source": str(self.root / "missing.mkv")}, "no such file"),
            ("cast", {"source": str(self.root / "folder")}, "not a regular file"),
            ("cast", {"source": "/dev/null"}, "not a regular file"),
            ("cast", {"source": str(self.root / "notes.txt")}, "not a video file"),
            ("cast", {"source": str(self.root / "film.mkv.key")}, "not a video file"),
            ("cast", {"source": "ftp://example.com/v"}, "absolute path"),
            ("cast", {"source": "file:///etc/passwd"}, "absolute path"),
            ("cast", {"source": "https://exa mple.com"}, "absolute path"),
            ("cast_control", {"action": "quit"}, "action must be one of"),
            ("cast_control", {"action": "jump"}, "action must be one of"),
            ("youtube_search", {"query": "--exec"}, "can't start with '-'"),
            ("youtube_search", {"query": "a", "limit": 0}, "limit must be 1 to 15"),
            ("youtube_play", {"video": "short"}, "11-character"),
            ("youtube_play", {"video": "--help"}, "11-character"),
            ("youtube_play", {"video": "-dQw4w9WgXcQ"}, "11-character"),
            ("youtube_play", {"video": "https://evil.example/watch?v=dQw4w9WgXcQ"}, "11-character"),
            ("youtube_play", {"video": "http://youtube.com/watch?v=dQw4w9WgXcQ"}, "11-character"),
        ]
        for name, args, says in cases:
            with self.subTest(tool=name, args=args):
                self.rejected(name, args, says)
        # a link to a regular file is fine: it's cast by the path given
        self.ok("cast", {"source": str(self.root / "link.mkv")})
        self.assertEqual(self.last_call(), ["cast", "--stdin", "<stdin>", f"{os.path.realpath(video)}\n"])

    def test_only_json_rpc_goes_to_stdout(self):
        self.ok("status")
        self.c.write(b"garbage\n")
        self.c.recv()
        self.c.request("tools/list")
        self.c.close()
        self.assertTrue(self.c.raw)
        for line in self.c.raw:
            self.assertTrue(line.endswith(b"\n"))
            msg = json.loads(line)
            self.assertEqual(msg["jsonrpc"], "2.0")
            self.assertTrue("result" in msg or "error" in msg)
        self.assertEqual(self.c.p.returncode, 0)

    def test_calls_run_side_by_side_and_cancel(self):
        # a scene that hangs: the server still answers ping, and a cancel stops it with no reply
        self.stub("beam", STUB_BEAM.replace("{python}", sys.executable).replace(
            'else:\n    print("ok: "', 'elif args == ["movie"]:\n    import time; time.sleep(60)\nelse:\n    print("ok: "'))
        self.c.send({"jsonrpc": "2.0", "id": "slow", "method": "tools/call",
                     "params": {"name": "run_scene", "arguments": {"name": "movie"}}})
        deadline = time.monotonic() + 20
        while ["movie"] not in self.calls():
            self.assertLess(time.monotonic(), deadline)
            time.sleep(0.05)
        self.assertEqual(self.c.request("ping")["result"], {})
        self.c.send({"jsonrpc": "2.0", "method": "notifications/cancelled", "params": {"requestId": "slow"}})
        self.assertEqual(self.c.request("ping")["result"], {})
        with self.assertRaises(queue.Empty):
            self.c.recv(timeout=1)

    def test_a_cancel_stops_the_rest_of_a_call(self):
        # power on, then wait-tv: cancelled while the TV turns on, wait-tv never starts
        self.stub("beam", STUB_BEAM.replace("{python}", sys.executable).replace(
            'else:\n    print("ok: "', 'elif args == ["tv", "on"]:\n    import time; time.sleep(60)\nelse:\n    print("ok: "'))
        self.c.send({"jsonrpc": "2.0", "id": 77, "method": "tools/call",
                     "params": {"name": "power_on", "arguments": {"wait": True}}})
        deadline = time.monotonic() + 20
        while ["tv", "on"] not in self.calls():
            self.assertLess(time.monotonic(), deadline)
            time.sleep(0.05)
        # the same id again while it runs is refused
        self.c.send({"jsonrpc": "2.0", "id": 77, "method": "tools/call", "params": {"name": "status"}})
        self.assertEqual(self.c.recv()["error"]["code"], -32600)
        self.c.send({"jsonrpc": "2.0", "method": "notifications/cancelled", "params": {"requestId": 77}})
        time.sleep(1.5)
        self.assertEqual(self.c.request("ping")["result"], {})
        self.assertNotIn(["wait-tv", "40"], self.calls())
        # and a new call with that id runs normally once the old one is over
        self.c.send({"jsonrpc": "2.0", "id": 77, "method": "tools/call", "params": {"name": "status"}})
        self.assertFalse(self.c.recv()["result"]["isError"])

    def test_cast_gets_the_file_that_was_checked(self):
        # media -> real/sub, so media/../clip.mkv is real/clip.mkv, not the clip.mkv beside media
        real = self.root / "real"
        (real / "sub").mkdir(parents=True)
        (real / "clip.mkv").write_bytes(b"x")
        (self.root / "clip.mkv").write_bytes(b"decoy")
        os.symlink(real / "sub", self.root / "media")
        self.ok("cast", {"source": f"{self.root}/media/../clip.mkv"})
        self.assertEqual(self.last_call(), ["cast", "--stdin", "<stdin>", f"{os.path.realpath(real / 'clip.mkv')}\n"])
        # a link to something that isn't a video is checked as what it points to
        (self.root / "key").write_text("secret")
        os.symlink(self.root / "key", self.root / "key.mkv")
        self.rejected("cast", {"source": str(self.root / "key.mkv")}, "not a video file")
        # a link to a name with a line break: cast reads one path a line, so it would be two
        (self.root / "two\nlines.mkv").write_bytes(b"x")
        os.symlink(self.root / "two\nlines.mkv", self.root / "link.mkv")
        self.rejected("cast", {"source": str(self.root / "link.mkv")}, "control characters")

    def test_a_youtube_id_starting_with_a_dash_goes_as_a_link(self):
        self.ok("youtube_play", {"video": "-dQw4w9WgXc"})
        self.assertEqual(self.last_call(), ["tv", "youtube", "--stdin", "<stdin>", "https://www.youtube.com/watch?v=-dQw4w9WgXc\n"])

    def test_tv_names_list_tvs_returns_are_accepted(self):
        self.ok("status", {"tv": "a" * 65})
        self.assertEqual(self.last_call(), ["-t", "a" * 65, "status", "--json"])

    def test_cast_control_has_no_tv(self):
        tools = {t["name"]: t for t in self.c.request("tools/list")["result"]["tools"]}
        self.assertNotIn("tv", tools["cast_control"]["inputSchema"]["properties"])
        self.ok("cast_control", {"action": "pause"})
        self.assertEqual(self.last_call(), ["cast", "pause"])

    def test_json_nested_too_deep_is_a_parse_error_and_the_session_goes_on(self):
        self.c.write(b"[" * 200000 + b"]" * 200000 + b"\n")
        msg = self.c.recv()
        self.assertEqual(msg["error"]["code"], -32700)
        self.assertIsNone(msg["id"])
        self.assertEqual(self.c.request("ping")["result"], {})

    def test_an_id_with_a_lone_surrogate_still_gets_its_reply(self):
        self.c.write(b'{"jsonrpc":"2.0","id":"a\\ud800b","method":"ping"}\n')
        msg = self.c.recv()
        self.assertEqual(msg["id"], "a\ud800b")
        self.assertEqual(msg["result"], {})
        # and ordinary Unicode ids come back as they were
        self.c.send({"jsonrpc": "2.0", "id": "télé 📺", "method": "ping"})
        self.assertEqual(self.c.recv()["id"], "télé 📺")

    def wait_for(self, argv, count=1):
        deadline = time.monotonic() + 20
        while self.calls().count(argv) < count:
            self.assertLess(time.monotonic(), deadline)
            time.sleep(0.05)

    def slow_scenes(self):
        self.stub("beam", STUB_BEAM.replace("{python}", sys.executable).replace(
            'else:\n    print("ok: "', 'elif args == ["movie"]:\n    import time; time.sleep(60)\nelse:\n    print("ok: "'))

    def test_at_most_four_calls_run_at_once(self):
        self.slow_scenes()
        for i in range(mcp.MAX_CALLS):
            self.c.send({"jsonrpc": "2.0", "id": f"s{i}", "method": "tools/call",
                         "params": {"name": "run_scene", "arguments": {"name": "movie"}}})
        self.wait_for(["movie"], mcp.MAX_CALLS)
        r = self.c.call("status")
        self.assertTrue(r["isError"])
        self.assertIn("busy", r["content"][0]["text"])
        self.assertEqual(self.c.request("ping")["result"], {})   # the reader isn't blocked
        for i in range(mcp.MAX_CALLS):
            self.c.send({"jsonrpc": "2.0", "method": "notifications/cancelled", "params": {"requestId": f"s{i}"}})
        deadline = time.monotonic() + 20
        while True:   # once the cancelled ones have ended, calls run again
            r = self.c.call("status")
            if not r["isError"]:
                break
            self.assertLess(time.monotonic(), deadline)
            time.sleep(0.2)

    def test_a_cancel_stops_the_tv_lookup_too(self):
        flag = pathlib.Path(str(self.log) + ".slow")
        flag.touch()
        self.c.send({"jsonrpc": "2.0", "id": 5, "method": "tools/call",
                     "params": {"name": "status", "arguments": {"tv": "bedroom"}}})
        self.wait_for(["tvs", "--json"])
        self.c.send({"jsonrpc": "2.0", "method": "notifications/cancelled", "params": {"requestId": 5}})
        flag.unlink()
        # the lookup was stopped, so the call is over well before the lookup's 15 s timeout:
        # the same id can be used again
        deadline = time.monotonic() + 8
        while True:
            self.c.send({"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": {"name": "status"}})
            msg = self.c.recv()
            if "result" in msg:
                self.assertFalse(msg["result"]["isError"])
                break
            self.assertEqual(msg["error"]["code"], -32600)   # still in use
            self.assertLess(time.monotonic(), deadline)
            time.sleep(0.2)
        self.assertNotIn(["-t", "bedroom", "status", "--json"], self.calls())

    def test_a_call_that_cant_get_a_thread_frees_its_slot(self):
        server = mcp.Server(mcp.Beam(beam=str(self.beam)), open(os.devnull, "wb"))
        self.addCleanup(server.out.close)
        with unittest.mock.patch.object(mcp.threading.Thread, "start", side_effect=RuntimeError):
            with self.assertRaises(mcp.RpcError):
                server.start_call(1, {"name": "status", "arguments": {}}, None)
        self.assertEqual(server.inflight, set())

    def test_a_call_is_in_flight_until_its_reply_is_written(self):
        class Out:   # records whether serve() would still be waiting while the reply goes out
            def __init__(self):
                self.seen = []

            def write(self, data):
                self.seen.append((json.loads(data)["id"], set(server.inflight)))

            def flush(self):
                pass
        server = mcp.Server(mcp.Beam(beam=str(self.beam)), Out())
        server.inflight.add(9)
        server.do_call(9, "list_tvs", {}, None)
        self.assertEqual(server.out.seen, [(9, {9})])
        self.assertEqual(server.inflight, set())
        # a cancelled call: no reply, and nothing left behind
        server.inflight.add(10)
        server.beam.cancelled.add(10)
        server.do_call(10, "list_tvs", {}, None)
        self.assertEqual(len(server.out.seen), 1)
        self.assertEqual((server.inflight, server.beam.cancelled), (set(), set()))

    def test_one_request_then_eof_still_gets_its_reply(self):
        for _ in range(20):
            p = subprocess.run([sys.executable, "-B", str(MCP), "--beam", str(self.beam)], input=json.dumps(
                {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "list_tvs"}}).encode() + b"\n",
                capture_output=True, timeout=60, env=self.env, check=True)
            self.assertEqual(json.loads(p.stdout)["id"], 1)

    def test_the_server_exits_when_stdin_closes(self):
        self.c.close()
        self.assertEqual(self.c.p.returncode, 0)


class BeamPinTests(Scratch):
    def test_beam_t_pins_the_default_tv(self):
        log = self.root / "beam-calls"
        self.env["STUB_LOG"] = str(log)
        self.beam = self.stub("beam", STUB_BEAM.replace("{python}", sys.executable))
        c = self.client("--tv", "bedroom", "--sonos", "arc")
        self.addCleanup(c.close)
        self.assertFalse(c.call("volume", {"action": "up"})["isError"])
        self.assertEqual(json.loads(log.read_text().splitlines()[-1]), ["-t", "bedroom", "-s", "arc", "vol", "up"])
        self.assertFalse(c.call("volume", {"action": "up", "tv": "living_room"})["isError"])
        self.assertEqual(json.loads(log.read_text().splitlines()[-1]), ["-t", "living_room", "-s", "arc", "vol", "up"])

    def test_a_tv_named_in_the_call_beats_a_pin_that_is_gone(self):
        log = self.root / "beam-calls"
        self.env["STUB_LOG"] = str(log)
        self.beam = self.stub("beam", STUB_BEAM.replace("{python}", sys.executable))
        c = self.client("--tv", "gone")
        self.addCleanup(c.close)
        r = c.call("status")   # the pin alone: beam says what's wrong
        self.assertTrue(r["isError"])
        self.assertIn("no TV called 'gone'", r["content"][0]["text"])
        r = c.call("status", {"tv": "bedroom"})
        self.assertFalse(r["isError"], r)
        self.assertEqual(json.loads(log.read_text().splitlines()[-1]), ["-t", "bedroom", "status", "--json"])


class RealBeamTests(Scratch):
    """The real beam (a copy, in the scratch dir) with stand-in TV tools that record what
    they're asked: what the issue asks for, an MCP client listing the TVs, turning one on
    and casting a file."""

    def setUp(self):
        super().setUp()
        tree = self.root / "beam"
        shutil.copytree(ROOT / ".local" / "share" / "beam", tree / "share" / "beam",
                        ignore=shutil.ignore_patterns("__pycache__"))
        (tree / "bin").mkdir()
        shutil.copy2(ROOT / ".local" / "bin" / "beam", tree / "bin" / "beam")
        self.beam = tree / "bin" / "beam"
        self.tool_log = self.root / "tool-calls"
        for tool in TV_TOOLS:
            self.stub(tool, f'#!/bin/sh\necho "$BEAM_TV {tool} $* $(cat)" >>"{self.tool_log}"\n')
        conf = self.root / "config" / "beam"
        conf.mkdir(parents=True)
        (conf / "config").write_text('BEAM_TV=living_room\nBEAM_TV_living_room="lg 192.0.2.20"\n'
                                     'BEAM_TV_bedroom="lg 192.0.2.30"\n')

    def test_list_the_tvs_turn_one_on_and_cast_a_file(self):
        video = self.root / "Videos" / "film.mkv"
        video.parent.mkdir()
        video.write_bytes(b"x")
        c = self.client()
        self.addCleanup(c.close)
        init = c.request("initialize", {"protocolVersion": "2025-11-25", "capabilities": {},
                                        "clientInfo": {"name": "test", "version": "1"}})
        self.assertEqual(init["result"]["protocolVersion"], "2025-11-25")
        c.send({"jsonrpc": "2.0", "method": "notifications/initialized"})
        self.assertIn("cast", [t["name"] for t in c.request("tools/list")["result"]["tools"]])

        r = c.call("list_tvs")
        self.assertFalse(r["isError"], r)
        tvs = {t["name"]: t for t in json.loads(r["content"][0]["text"])}
        self.assertEqual(set(tvs), {"living_room", "bedroom"})
        self.assertTrue(tvs["living_room"]["current"])

        r = c.call("power_on", {"tv": "bedroom"})
        self.assertFalse(r["isError"], r)
        r = c.call("cast", {"source": str(video), "tv": "bedroom"})
        self.assertFalse(r["isError"], r)
        self.assertEqual(self.tool_log.read_text().splitlines(),
                         ["bedroom lgtv on ", f"bedroom cast play --stdin {os.path.realpath(video)}"])

    def test_a_default_tv_that_is_gone_does_not_stop_a_pinned_or_named_tv(self):
        conf = self.root / "config" / "beam"
        (conf / "config").write_text('BEAM_TV=gone\nBEAM_TV_living_room="lg 192.0.2.20"\n'
                                     'BEAM_TV_bedroom="lg 192.0.2.30"\n')
        (conf / "scenes").mkdir()
        (conf / "scenes" / "night").write_text("tv off\n")
        c = self.client("--tv", "bedroom")
        self.addCleanup(c.close)
        r = c.call("list_tvs")
        self.assertFalse(r["isError"], r)
        self.assertEqual({t["name"] for t in json.loads(r["content"][0]["text"])}, {"living_room", "bedroom"})
        r = c.call("power_on", {"tv": "bedroom"})
        self.assertFalse(r["isError"], r)
        r = c.call("power_on", {"tv": "nope"})
        self.assertTrue(r["isError"], r)
        self.assertIn("no TV called 'nope'", r["content"][0]["text"])
        r = c.call("run_scene", {"name": "night"})
        self.assertFalse(r["isError"], r)
        self.assertEqual(self.tool_log.read_text().splitlines(), ["bedroom lgtv on ", "bedroom lgtv off "])

    def test_beam_lists_without_picking_a_tv(self):
        conf = self.root / "config" / "beam"
        (conf / "config").write_text('BEAM_TV=gone\nBEAM_TV_a="lg 192.0.2.20"\nBEAM_SONOS_arc=192.0.2.40\n')
        (conf / "scenes").mkdir()
        (conf / "scenes" / "night").write_text("tv off\n")

        def beam(*args):
            return subprocess.run([str(self.beam), *args], capture_output=True, text=True, timeout=60,
                                  env=self.env, check=False)
        for args in (("tvs", "--json"), ("-t", "gone", "tvs", "--json")):
            p = beam(*args)
            self.assertEqual(p.returncode, 0, p.stderr)
            self.assertEqual(json.loads(p.stdout), [{"name": "a", "kind": "lg", "host": "192.0.2.20", "current": False}])
        p = beam("-t", "a", "tvs", "--json")
        self.assertTrue(json.loads(p.stdout)[0]["current"])
        self.assertEqual(beam("scenes").stdout.split(), ["night"])
        self.assertIn("arc", beam("speakers").stdout)
        p = beam("status")   # a command that needs the TV still says it's gone
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("no TV called 'gone'", p.stderr)

    def test_beam_mcp_help_and_dispatch(self):
        out = subprocess.run([str(self.beam), "mcp", "--help"], capture_output=True, text=True, timeout=60,
                             env=self.env, check=True).stdout
        self.assertIn("MCP server", out)
        self.assertIn("youtube_play", out)
        self.assertIn("beam mcp", subprocess.run([str(self.beam), "--help"], capture_output=True, text=True,
                                                 timeout=60, env=self.env, check=True).stdout)
        # beam mcp starts even when the config is broken; the tools say what's wrong
        (self.root / "config" / "beam" / "config").write_text('BEAM_TV=gone\nBEAM_TV_a="lg 192.0.2.20"\n')
        p = subprocess.run([str(self.beam), "mcp"], input=json.dumps(
            {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "status", "arguments": {}}}) + "\n",
            capture_output=True, text=True, timeout=60, env=self.env, check=True)
        msg = json.loads(p.stdout)
        self.assertTrue(msg["result"]["isError"])
        self.assertIn("no TV called 'gone'", msg["result"]["content"][0]["text"])
        self.assertFalse(self.tool_log.exists())


class InProcessTests(unittest.TestCase):
    def test_a_command_that_takes_too_long_is_stopped(self):
        beam = mcp.Beam(beam=sys.executable)
        start = time.monotonic()
        code, _, err = beam.run([sys.executable, "-c", "import time; time.sleep(30)"], 0.5)
        self.assertIsNone(code)
        self.assertIn("no answer within 0.5 s", err)
        self.assertLess(time.monotonic() - start, 10)
        r = mcp.outcome(code, "", err, "beam status")
        self.assertTrue(r.error)

    def test_long_output_is_cut(self):
        r = mcp.outcome(0, "x" * (mcp.MAX_OUTPUT + 10), "", "beam status")
        self.assertTrue(r.text.endswith("[cut short]"))

    def test_every_schema_is_one_the_checker_understands(self):
        allowed = {"type", "properties", "required", "additionalProperties", "description", "enum", "pattern",
                   "minLength", "maxLength", "minimum", "maximum", "items", "minItems", "maxItems"}

        def walk(s):
            self.assertLessEqual(set(s), allowed)
            for v in s.get("properties", {}).values():
                walk(v)
            if "items" in s:
                walk(s["items"])
        for t in mcp.TOOLS:
            walk(t["inputSchema"])
            self.assertIn(t["name"], mcp.TIMEOUTS)

    def test_scene_builtins_match_beam_web(self):
        spec = importlib.util.spec_from_file_location("beamweb_for_mcp", ROOT / ".local" / "share" / "beam" / "web.py")
        web = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(web)
        self.assertEqual(mcp.BUILTINS, web.BUILTINS)


class BuiltinsTests(unittest.TestCase):
    def test_builtins_are_the_bash_beams_commands(self):
        # A scene named like a command can't be run (beam runs the command), so mcp must
        # refuse every word the bash beam's is_command takes (but the help flags, which
        # can't name a scene anyway)
        src = (ROOT / ".local" / "bin" / "beam").read_text(encoding="utf-8")
        words = re.search(r"^is_command\(\) {\n  \[\[ \$1 == @\(([^)]*)\) \]\]", src, re.M).group(1).split("|")
        self.assertEqual(mcp.BUILTINS - {"-h", "--help"}, set(words) - {"", "-h", "--help"})


if __name__ == "__main__":
    unittest.main()
