"""beam mcp: the MCP server an AI app starts, driven over its stdin and stdout as an app would.
Part B3 of Go core phase 8 (#103); see beam_harness.py.

`beam mcp` starts as installed. Then, for most of these, a stand-in takes beam's place, which
notes what it's run with: the server runs the beam it came from for every tool, so that shows
each command, and what goes on its stdin, with no TV anywhere. RealBeam has the real beam run,
on the LG simulator.
"""
import json
import os
import pathlib
import queue
import signal
import subprocess
import sys
import threading
import time
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402  (it sets BEAM_NO_DISCOVERY for every tool)
from beam_harness import BeamTestCase, LGTestCase  # noqa: E402

MAX_CALLS = 4        # tool calls at once
MAX_LINE = 1 << 20   # bytes in a message
WORDS = harness.ROOT / "core" / "internal" / "mcp" / "mcp.json"   # what the server says of itself and its tools


def typed(text, *options):
    """The command that types text: not with the text in it, as any program on the computer can
    read a command, and it may be a password."""
    return ["tv", "type", *options, "--stdin", "<stdin>", text + "\n"]


MODERN_META = {"io.modelcontextprotocol/protocolVersion": "2026-07-28",
               "io.modelcontextprotocol/clientInfo": {"name": "test", "version": "1"},
               "io.modelcontextprotocol/clientCapabilities": {}}

# A stand-in beam: logs its argv, and answers like beam does for the read commands. Its environment,
# pid and argv go in one file, whole (written beside it, then renamed over it).
STUB_BEAM = r'''#!{python}
import json, os, sys
args = sys.argv[1:]
logged = args + (["<stdin>", sys.stdin.read()] if "--stdin" in args else [])
with open(os.environ["STUB_LOG"], "a") as f:
    f.write(json.dumps(logged) + "\n")
env = os.environ["STUB_LOG"] + ".env"
with open(f"{env}.{os.getpid()}", "w") as f:
    json.dump({**os.environ, "pid": os.getpid(), "argv": args}, f)
os.replace(f"{env}.{os.getpid()}", env)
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




class McpTestCase(BeamTestCase):
    part = "mcp"
    core = True

    def setUp(self):
        super().setUp()
        self.root = self.home.root
        self.log = self.root / "beam-calls"
        self.beam = self.home.beam_path.read_text()
        self.home.env["STUB_LOG"] = str(self.log)
        self.home.env["BEAM_DEBUG"] = "1"   # every line there is, to look for what mustn't be in it

    def client(self, *options, env=None, stub=True):
        """`beam <options> mcp`, started and answering. Then the stand-in takes beam's place."""
        c = Client(self.home.argv(*options, "mcp"), self.home.environ(env))
        self.addCleanup(lambda: c.p.poll() is None and c.p.kill())
        self.addCleanup(c.close)
        self.assertEqual(c.request("ping")["result"], {})
        if stub:
            self.stand_in()
        return c

    def installed(self):
        """beam back in its place."""
        self.home.beam_path.write_text(self.beam)

    def stand_in(self, hangs_on=None):
        """The stand-in beam; `hangs_on` is a command it takes a minute over."""
        text = STUB_BEAM.replace("{python}", sys.executable)
        if hangs_on:
            text = text.replace('else:\n    print("ok: "', f'elif args == {hangs_on!r}:\n    import time; time.sleep(60)\n'
                                                           'else:\n    print("ok: "')
        new = self.home.beam_path.with_name(".beam.new")
        new.write_text(text)
        new.chmod(0o755)
        os.replace(new, self.home.beam_path)

    def calls(self):
        return [json.loads(line) for line in self.home.ran(self.log)]

    def last_call(self):
        return self.calls()[-1]

    def environment(self):
        """What the stand-in was last run with, its pid and its argv."""
        return json.loads(pathlib.Path(f"{self.log}.env").read_text())

    def running(self, argv):
        """The pid of the stand-in run with argv, once it's the last one."""
        deadline = time.monotonic() + 20
        while True:
            try:
                env = self.environment()
                if env["argv"] == argv:
                    return env["pid"]
            except FileNotFoundError:
                pass
            self.assertLess(time.monotonic(), deadline, f"beam {' '.join(argv)} never ran")
            time.sleep(0.05)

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


class Tools(McpTestCase):
    """Each tool, with the stand-in beam."""

    def setUp(self):
        super().setUp()
        self.c = self.client()
        init = self.c.request("initialize", {"protocolVersion": "2025-06-18", "capabilities": {},
                                             "clientInfo": {"name": "test", "version": "1"}})
        self.assertEqual(init["result"]["protocolVersion"], "2025-06-18")
        self.c.send({"jsonrpc": "2.0", "method": "notifications/initialized"})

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

    def test_the_tools_and_the_instructions_word_for_word(self):
        words = json.loads(WORDS.read_text())
        self.assertEqual(self.c.request("initialize", {})["result"]["instructions"], words["instructions"])
        self.assertEqual(self.c.request("tools/list")["result"], {"tools": words["tools"]})
        now = {"resultType": "complete", "ttlMs": 3600000, "cacheScope": "public", "_meta": {
            "io.modelcontextprotocol/serverInfo": {"name": "beam", "title": "Beam", "version": "1.0.0"}}}
        self.assertEqual(self.c.request("tools/list", modern=True)["result"], {"tools": words["tools"], **now})
        self.assertEqual(self.c.request("server/discover", modern=True)["result"], {
            "supportedVersions": ["2026-07-28"], "capabilities": {"tools": {"listChanged": False}},
            "instructions": words["instructions"], **now})

    # ---- the commands each tool runs ----
    def test_tools_run_these_beam_commands(self):
        video = self.home.root / "film.mkv"
        video.write_bytes(b"x")
        cases = [
            ("status", {}, ["status", "--json"]),
            ("list_tvs", {}, ["tvs", "--json"]),
            ("list_speakers", {}, ["speakers", "--json"]),
            ("power_on", {}, ["tv", "on"]),
            ("power_on", {"wait": False}, ["tv", "on"]),
            ("power_off", {"tv": "bedroom"}, ["-t", "bedroom", "tv", "off"]),
            ("power_on", {"wait": True}, ["wait-tv", "40"]),
            ("volume", {"action": "set", "level": 0}, ["vol", "0"]),
            ("volume", {"action": "set", "level": 100}, ["vol", "100"]),
            ("volume", {"action": "up"}, ["vol", "up"]),
            ("volume", {"action": "down"}, ["vol", "down"]),
            ("volume", {"action": "mute"}, ["mute"]),
            ("volume", {"action": "unmute", "tv": "living_room"}, ["-t", "living_room", "unmute"]),
            ("open_app", {"app": "prime video"}, ["tv", "app", "prime video"]),
            ("press_key", {"keys": ["DOWN", "DOWN", "ENTER"]}, ["tv", "key", "DOWN", "DOWN", "ENTER"]),
            ("type_text", {"text": "dune part two"}, typed("dune part two")),
            ("type_text", {"text": "dune ", "enter": True}, typed("dune ", "--enter")),
            ("run_scene", {"name": "movie"}, ["movie"]),
            ("cast", {"source": str(video)}, ["cast", "--stdin", "<stdin>", f"{os.path.realpath(video)}\n"]),
            ("cast", {"source": "https://example.com/v?a=1&b=2"},
             ["cast", "--stdin", "<stdin>", "https://example.com/v?a=1&b=2\n"]),
            ("cast_control", {"action": "pause"}, ["cast", "pause"]),
            ("cast_control", {"action": "next"}, ["cast", "next"]),
            ("cast_control", {"action": "stop"}, ["cast", "stop"]),
            ("cast_control", {"action": "status"}, ["cast", "status", "--json"]),
            # Links, paths and searches go on stdin, never in a command line (any program can read those)
            ("youtube_search", {"query": "lofi"}, ["tv", "ytsearch", "--stdin", "<stdin>", "lofi\n"]),
            ("youtube_play", {"video": "dQw4w9WgXcQ"}, ["tv", "youtube", "--stdin", "<stdin>", "dQw4w9WgXcQ\n"]),
            ("youtube_play", {"video": "https://youtu.be/dQw4w9WgXcQ"},
             ["tv", "youtube", "--stdin", "<stdin>", "https://youtu.be/dQw4w9WgXcQ\n"]),
        ]
        for name, args, argv in cases:
            with self.subTest(tool=name, args=args):
                self.ok(name, args)
                self.assertEqual(self.last_call(), argv)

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
        c = self.c
        self.home.beam_path.unlink()
        r = c.call("status")
        self.assertTrue(r["isError"])
        self.assertIn("can't run", r["content"][0]["text"])
        self.assertEqual(c.request("ping")["result"], {})

    def test_argument_checks(self):
        video = self.home.root / "film.mkv"
        video.write_bytes(b"x")
        (self.home.root / "folder").mkdir()
        (self.home.root / "notes.txt").write_text("secret")
        (self.home.root / "film.mkv.key").write_text("secret")
        os.symlink(video, self.home.root / "link.mkv")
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
            ("cast", {"source": str(self.home.root / "missing.mkv")}, "no such file"),
            ("cast", {"source": str(self.home.root / "folder")}, "not a regular file"),
            ("cast", {"source": "/dev/null"}, "not a regular file"),
            ("cast", {"source": str(self.home.root / "notes.txt")}, "not a video file"),
            ("cast", {"source": str(self.home.root / "film.mkv.key")}, "not a video file"),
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
        self.ok("cast", {"source": str(self.home.root / "link.mkv")})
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
        self.stand_in(hangs_on=["movie"])
        self.c.send({"jsonrpc": "2.0", "id": "slow", "method": "tools/call",
                     "params": {"name": "run_scene", "arguments": {"name": "movie"}}})
        running = self.running(["movie"])   # not the lookup of the scenes before it
        self.assertEqual(self.c.request("ping")["result"], {})
        self.c.send({"jsonrpc": "2.0", "method": "notifications/cancelled", "params": {"requestId": "slow"}})
        self.assertEqual(self.c.request("ping")["result"], {})
        with self.assertRaises(queue.Empty):
            self.c.recv(timeout=1)
        deadline = time.monotonic() + 10
        while True:
            try:
                os.kill(running, 0)
            except ProcessLookupError:
                break
            self.assertLess(time.monotonic(), deadline, "the cancelled command still runs")
            time.sleep(0.05)

    def test_a_cancel_stops_the_rest_of_a_call(self):
        # power on, then wait-tv: cancelled while the TV turns on, wait-tv never starts
        self.stand_in(hangs_on=["tv", "on"])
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
        real = self.home.root / "real"
        (real / "sub").mkdir(parents=True)
        (real / "clip.mkv").write_bytes(b"x")
        (self.home.root / "clip.mkv").write_bytes(b"decoy")
        os.symlink(real / "sub", self.home.root / "media")
        self.ok("cast", {"source": f"{self.home.root}/media/../clip.mkv"})
        self.assertEqual(self.last_call(), ["cast", "--stdin", "<stdin>", f"{os.path.realpath(real / 'clip.mkv')}\n"])
        # a link to something that isn't a video is checked as what it points to
        (self.home.root / "key").write_text("secret")
        os.symlink(self.home.root / "key", self.home.root / "key.mkv")
        self.rejected("cast", {"source": str(self.home.root / "key.mkv")}, "not a video file")
        # a link to a name with a line break: cast reads one path a line, so it would be two
        (self.home.root / "two\nlines.mkv").write_bytes(b"x")
        os.symlink(self.home.root / "two\nlines.mkv", self.home.root / "link.mkv")
        self.rejected("cast", {"source": str(self.home.root / "link.mkv")}, "control characters")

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

    def test_at_most_four_calls_run_at_once(self):
        self.stand_in(hangs_on=["movie"])
        for i in range(MAX_CALLS):
            self.c.send({"jsonrpc": "2.0", "id": f"s{i}", "method": "tools/call",
                         "params": {"name": "run_scene", "arguments": {"name": "movie"}}})
        self.wait_for(["movie"], MAX_CALLS)
        r = self.c.call("status")
        self.assertTrue(r["isError"])
        self.assertIn("busy", r["content"][0]["text"])
        self.assertEqual(self.c.request("ping")["result"], {})   # the reader isn't blocked
        for i in range(MAX_CALLS):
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

    def test_a_message_that_is_too_long(self):
        padding = b" " * (MAX_LINE - 1 - len(b'{"jsonrpc":"2.0","id":1,"method":"ping"}'))
        self.c.write(b'{"jsonrpc":"2.0","id":1,' + padding + b'"method":"ping"}\n')   # as long as one may be
        self.assertEqual(self.c.recv()["result"], {})
        self.c.write(b'{"jsonrpc":"2.0","id":2,' + b" " * 3 * MAX_LINE + b'"method":"ping"}\n')
        self.assertEqual(self.c.recv(), {"jsonrpc": "2.0", "id": None, "error": {
            "code": -32600, "message": "Invalid request: message too large"}})
        self.assertEqual(self.c.request("ping")["result"], {})

    def test_the_environment_a_tool_runs_in(self):
        """The one the app gave the server, and beam's own folder on PATH, after the rest: an app's
        PATH may not have Beam's other tools."""
        self.ok("list_tvs")
        env = self.environment()
        self.assertEqual(env["PATH"], f"{self.home.env['PATH']}{os.pathsep}{self.home.beam_path.parent}")
        self.assertEqual(env["HOME"], str(self.root))
        for var in ("BEAM_SCRIPT", "BEAM_CORE_DECLINED", "BEAM_ERRFILE", "BEAM_LOG_CMD", "BEAM_LOG_START",
                    "BEAM_CORE_API_SEEN"):   # each run asks: the server may outlive an update of beam-core
            self.assertNotIn(var, env)

    def test_a_long_answer_is_cut_short(self):
        self.home.beam_path.write_text("#!/bin/sh\nhead -c 200000 /dev/zero | tr '\\0' x\n")
        self.assertEqual(self.ok("status"), "x" * 65536 + "\n[cut short]")

    def test_what_a_failure_says(self):
        for script, says in (
                ("seq 30 >&2; exit 3", "beam status --json failed: " + "\n".join(map(str, range(11, 31)))),
                ("echo on stdout; exit 1", "beam status --json failed: on stdout"),
                ("exit 7", "beam status --json failed: exit status 7"),
                ("kill -9 $$", "beam status --json failed: exit status -9"),
                ("exit 0", "done")):
            with self.subTest(script=script):
                self.home.beam_path.write_text(f"#!/bin/sh\n{script}\n")
                self.assertEqual(self.c.call("status")["content"], [{"type": "text", "text": says}])


class Start(McpTestCase):
    """What `beam mcp` starts with, and how it ends."""

    def test_the_tv_and_the_speaker_it_is_started_for(self):
        for options, env in (("-t bedroom -s arc", {}), ("", {"BEAM_TV": "bedroom", "BEAM_SPEAKER": "arc"})):
            with self.subTest(options=options, env=env):
                c = self.client(*options.split(), env=env)
                self.assertFalse(c.call("volume", {"action": "up"})["isError"])
                self.assertEqual(self.last_call(), ["-t", "bedroom", "-s", "arc", "vol", "up"])
                self.assertFalse(c.call("volume", {"action": "up", "tv": "living_room"})["isError"])
                self.assertEqual(self.last_call(), ["-t", "living_room", "-s", "arc", "vol", "up"])
                c.close()
                self.installed()

    def test_a_tvs_name_before_the_command(self):
        self.write('BEAM_TV=living\nBEAM_TV_living="lg 192.0.2.20"\nBEAM_TV_bedroom="lg 192.0.2.30"\n')
        c = self.client("bed")
        self.assertFalse(c.call("power_off")["isError"])
        self.assertEqual(self.last_call(), ["-t", "bedroom", "tv", "off"])

    def test_a_tv_named_in_the_call_beats_one_that_is_gone(self):
        c = self.client("-t", "gone")
        r = c.call("status")   # beam says what's wrong
        self.assertTrue(r["isError"])
        self.assertIn("no TV called 'gone'", r["content"][0]["text"])
        self.assertFalse(c.call("status", {"tv": "bedroom"})["isError"])
        self.assertEqual(self.last_call(), ["-t", "bedroom", "status", "--json"])

    def test_it_starts_with_a_config_that_is_broken(self):
        self.write("if then (\n")
        self.assertFalse(self.client().call("list_tvs")["isError"])

    def test_one_request_then_the_end_still_gets_its_reply(self):
        self.write('BEAM_TV_a="lg 192.0.2.20"\n')
        msg = {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "list_tvs"}}
        for end in (b"\n", b""):
            with self.subTest(end=end):
                p = subprocess.run(self.home.argv("mcp"), input=json.dumps(msg).encode() + end, capture_output=True,
                                   timeout=60, env=self.home.environ(), check=False)
                self.assertEqual((p.returncode, p.stderr), (0, b""))
                (line,) = p.stdout.splitlines()
                self.assertEqual(json.loads(json.loads(line)["result"]["content"][0]["text"]),
                                 [{"name": "a", "kind": "lg", "host": "192.0.2.20", "current": True}])

    def test_the_help(self):
        p = self.home.beam("mcp", "--help", env={"COLUMNS": "80"})
        self.assertEqual((p.returncode, p.stderr), (0, b""))
        for words in (b"usage: beam mcp [-h]\n", b"MCP server", b"`beam` with the argument", b"youtube_play"):
            self.assertIn(words, p.stdout)
        p = self.home.beam("mcp", "serve", env={"COLUMNS": "80"})
        self.assertEqual((p.returncode, p.stdout, p.stderr),
                         (2, b"", b"usage: beam mcp [-h]\nbeam mcp: error: unrecognized arguments: serve\n"))

    def test_the_log_has_the_commands_line_and_nothing_private(self):
        c = self.client()
        for name, args in (("cast", {"source": "/home/u/zanzibar/film.mkv"}), ("youtube_search", {"query": "zanzibar"}),
                           ("type_text", {"text": "zanzibar"}), ("run_scene", {"name": "zanzibar"}),
                           ("cast", {"source": "https://example.com/zanzibar"}), ("zanzibar", {})):
            c.request("tools/call", {"name": name, "arguments": args})
        c.write(b"zanzibar\n")
        c.recv()
        c.close()
        log = self.home.log.read_text()
        self.assertRegex(log, r" beam INFO \[\d+\] mcp: exit 0 in \d+\.\d\ds \(tv ")
        self.assertNotIn("zanzibar", log + c.stderr)

    def test_a_signal_ends_it(self):
        for sig in (signal.SIGTERM, signal.SIGHUP):
            with self.subTest(signal=sig):
                c = self.client(stub=False)
                c.p.send_signal(sig)
                self.assertEqual(c.p.wait(timeout=30), -sig)
                self.assertRegex(self.home.log.read_text(), rf" beam INFO \[\d+\] mcp: exit {128 + sig} in .*: stopped by a signal\n")
                self.assertNotIn(" ERROR ", self.home.log.read_text())   # (beam doctor shows those)

    def test_an_app_that_stops_reading_ends_it(self):
        """It closed its end of stdout and not stdin: the next reply finds nobody, and the server ends."""
        r, w = os.pipe()
        p = subprocess.Popen(self.home.argv("mcp"), stdin=subprocess.PIPE, stdout=w, stderr=subprocess.DEVNULL,
                             env=self.home.environ())
        os.close(w)
        os.close(r)
        self.addCleanup(p.stdin.close)
        self.addCleanup(p.wait, 10)
        self.addCleanup(lambda: p.poll() is None and p.kill())
        p.stdin.write(b'{"jsonrpc": "2.0", "id": 1, "method": "ping"}\n')
        p.stdin.flush()
        self.assertEqual(p.wait(timeout=30), 128 + signal.SIGPIPE)   # with stdin still open

    def test_an_update_that_moves_beam(self):
        """The folder of the version that started it goes, as Homebrew's does, and the link it was
        started by leads to the new one."""
        link = self.home.bin / "beam"
        c = Client([str(link), "mcp"], self.home.environ())
        self.addCleanup(lambda: c.p.poll() is None and c.p.kill())
        self.addCleanup(c.close)
        self.assertEqual(c.request("ping")["result"], {})
        self.stand_in()
        self.assertEqual(c.call("power_on")["content"][0]["text"], "ok: tv on")
        old = self.home.beam_path.parent.parent
        new = old.with_name("install-2")
        old.rename(new)
        self.assertIn("No such file or directory", c.call("power_on")["content"][0]["text"])   # no new one yet
        link.unlink()
        link.symlink_to(new / "bin" / "beam")
        self.assertEqual(c.call("power_on")["content"][0]["text"], "ok: tv on")


class RealBeam(LGTestCase):
    """The whole way to a TV, for what people ask of it: the TVs, the volume, a file cast, a scene."""

    part = "mcp"
    runs_bash = True   # for the scene, and cast

    def setUp(self):
        super().setUp()
        self.tool_log = self.home.root / "tool-calls"
        self.home.stub("cast", f'echo "$BEAM_TV cast $* $(cat)" >>"{self.tool_log}"')
        self.config('BEAM_TV_bedroom="lg 192.0.2.30"\n')

    def client(self, *options):
        c = Client(self.home.argv(*options, "mcp"), self.home.environ())
        self.addCleanup(lambda: c.p.poll() is None and c.p.kill())
        self.addCleanup(c.close)
        return c

    def test_the_tvs_the_volume_and_a_file(self):
        video = self.home.root / "film.mkv"
        video.write_bytes(b"x")
        c = self.client()
        r = c.call("list_tvs")
        self.assertFalse(r["isError"], r)
        self.assertEqual({t["name"]: t["current"] for t in json.loads(r["content"][0]["text"])},
                         {"living": True, "bedroom": False})
        r = c.call("volume", {"action": "set", "level": 23, "tv": "living"})
        self.assertFalse(r["isError"], r)
        self.assertEqual(self.tv.state()["volume"], 23)
        r = c.call("cast", {"source": str(video), "tv": "bedroom"})
        self.assertFalse(r["isError"], r)
        self.assertEqual(self.home.ran(self.tool_log), [f"bedroom cast play --stdin {os.path.realpath(video)}"])

    def test_a_current_tv_that_is_gone_does_not_stop_one_that_is_named(self):
        self.write(self.conf().replace("BEAM_TV=living", "BEAM_TV=gone"))
        scenes = self.home.config.parent / "scenes"
        scenes.mkdir()
        (scenes / "night").write_text("tv off\n")
        (scenes / "off").write_text("tv on\n")
        c = self.client("-t", "living")
        self.assertFalse(c.call("list_tvs")["isError"])
        r = c.call("volume", {"action": "up", "tv": "nope"})
        self.assertIn("no TV called 'nope'; the TVs are: bedroom, living", r["content"][0]["text"])
        # a scene called as one of beam's commands would run the command: turn the TV off, here
        r = c.call("run_scene", {"name": "off"})
        self.assertTrue(r["isError"])
        self.assertFalse(self.off())
        r = c.call("run_scene", {"name": "night"})
        self.assertFalse(r["isError"], r)
        self.assertTrue(self.off())


if __name__ == "__main__":
    unittest.main()
