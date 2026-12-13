"""BEAM_NO_DISCOVERY=1 keeps every packet on this machine: a guard for the switch every test
run sets (CONTRIBUTING.md, "Tests").

Why it exists: a test with a scratch HOME and LGTV_HOST blank ran the real lgtv, which,
finding no TV, asked the LAN for LGwebOSTV.local and played a video on a real TV. Blanking
the address is what every test does, so lookups like that must be off in all of them.

Each Beam tool here runs as a subprocess with BEAM_NO_DISCOVERY=1 and no TV address:

- Python tools (lgtv, samsungtv, discover.py, beam discover, atvadb, tvcommon's
  Wake-on-LAN) run with an audit hook (sys.addaudithook, loaded by a sitecustomize on
  PYTHONPATH) that records and refuses every connect, send and name lookup past loopback,
  and every run of an mDNS tool. So the check can't reach the LAN even when the switch
  is broken, and it fails on the first attempt.
- beam-core (Go) can't be hooked that way: it runs in a network namespace with only
  loopback (unshare -rn) where that's allowed, so anything past loopback fails, and with a
  recording avahi-resolve stub first on PATH everywhere.

Every run also checks that the tool really ran (the hook's start line, the tool's own
message), so a tool that can't start fails here instead of passing for clean.
"""
import json
import os
import pathlib
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

ROOT = pathlib.Path(__file__).resolve().parents[1]
BIN = ROOT / ".local" / "bin"
SHARE = ROOT / ".local" / "share" / "beam"
STRICT = bool(os.environ.get("BEAM_CONTRACT_STRICT"))
LINK = "https://youtu.be/dQw4w9WgXcQ"
MAC = "aa:bb:cc:dd:ee:0f"

# Loaded into every Python process the tools start. Records to $BEAM_NET_LOG and refuses
# (PermissionError) anything that would leave loopback.
SITECUSTOMIZE = r'''
import ipaddress, os, sys
_log = os.environ.get("BEAM_NET_LOG")
_MDNS = ("avahi-resolve", "avahi-browse", "dns-sd", "mdns-scan")

def _write(line):
    with open(_log, "a", encoding="utf-8") as f:
        f.write(line + "\n")

def _loopback(host):
    if host in ("localhost", "", None):
        return True
    if isinstance(host, bytes):
        host = host.decode(errors="replace")
    try:
        return ipaddress.ip_address(str(host).split("%")[0]).is_loopback
    except ValueError:
        return False

def _hook(event, args):
    if event in ("socket.connect", "socket.sendto", "socket.sendmsg"):
        addr = args[1]
        if isinstance(addr, tuple) and addr:
            ok = _loopback(addr[0])
            _write(f"{'ok' if ok else 'BLOCKED'} {event} {addr[0]} {addr[1] if len(addr) > 1 else ''}")
            if not ok:
                raise PermissionError(f"guard: {event} to {addr[0]} (past loopback)")
    elif event in ("socket.getaddrinfo", "socket.gethostbyname", "socket.gethostbyname_ex"):
        host = args[0]
        if not _loopback(host):
            _write(f"BLOCKED {event} {host}")
            raise PermissionError(f"guard: name lookup of {host}")
    elif event == "subprocess.Popen":
        argv = [os.fsdecode(a) for a in (args[1] or [])] if isinstance(args[1], (list, tuple)) else [os.fsdecode(args[1])]
        name = os.path.basename(argv[0]) if argv else ""
        if name in _MDNS or (name == "adb" and "mdns" in argv):
            _write(f"BLOCKED exec {' '.join(argv)}")
            raise PermissionError(f"guard: {name} asks the network")

if _log:
    _name = os.path.basename(sys.argv[0]) if sys.argv and sys.argv[0] not in ("", "-c") else "python"
    _write(f"start {_name}")
    sys.addaudithook(_hook)
'''

# Runs a command, inside the guard's namespace, while listening for Wake-on-LAN on ports 9
# and 7 (allowed there: root in its own namespace); writes what came in as JSON to argv[1].
LISTENER = r'''
import json, select, socket, subprocess, sys, time
socks = []
for port in (9, 7):
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.setsockopt(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
    s.bind(("0.0.0.0", port))
    socks.append((port, s))
p = subprocess.run(sys.argv[2:], check=False)
got, end = [], time.monotonic() + 1
while time.monotonic() < end:
    ready, _, _ = select.select([s for _, s in socks], [], [], 0.1)
    for port, s in socks:
        if s in ready:
            data, (addr, _) = s.recvfrom(2048)
            got.append([port, addr, data.hex()])
with open(sys.argv[1], "w") as f:
    json.dump(got, f)
sys.exit(p.returncode)
'''

# On PATH ahead of the real tools: an mDNS lookup that runs anyway is recorded, and finds
# a "TV" at a TEST-NET address (192.0.2.20, on no real network), so even a lookup that
# wasn't refused reaches nothing
STUB = '#!/bin/sh\necho "BLOCKED exec $(basename "$0") $*" >>"$BEAM_NET_LOG"\necho "LGwebOSTV.local\t192.0.2.20"\n'


# In the namespace: loopback up, and the host's name-service sockets hidden (a network
# namespace doesn't hide Unix sockets, through which an mDNS lookup would still get out)
NETNS_SETUP = ("ip link set lo up && for d in /run/avahi-daemon /run/dbus /run/systemd/resolve /run/nscd /run/mdnsd; "
               'do if [ -d "$d" ]; then mount -t tmpfs tmpfs "$d" || exit 1; '
               'elif [ -e "$d" ]; then mount --bind /dev/null "$d" || exit 1; fi; done')


def netns_prefix():
    """unshare: user, network and mount namespaces with loopback up and the host's
    name-service sockets hidden, when this system allows it; else None."""
    if not sys.platform.startswith("linux") or not shutil.which("unshare") or not shutil.which("ip"):
        return None
    prefix = ["unshare", "--map-root-user", "--net", "--mount", "sh", "-c", NETNS_SETUP + ' && exec "$@"', "sh"]
    try:
        ok = subprocess.run([*prefix, "true"], capture_output=True, timeout=10, check=False).returncode == 0
    except (OSError, subprocess.TimeoutExpired):
        ok = False
    return prefix if ok else None


def skip_or_fail(why):
    if STRICT:
        raise AssertionError(f"{why} (BEAM_CONTRACT_STRICT is set)")
    raise unittest.SkipTest(why)


class Guard(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(prefix="beam-nodisc-")
        self.root = pathlib.Path(self.tmp.name)
        self.addCleanup(self.tmp.cleanup)
        self.log = self.root / "net.log"
        site = self.root / "site"
        site.mkdir()
        (site / "sitecustomize.py").write_text(SITECUSTOMIZE)
        stubs = self.root / "stubs"
        stubs.mkdir()
        for tool in ("avahi-resolve", "avahi-browse", "dns-sd", "adb"):
            (stubs / tool).write_text(STUB)
            (stubs / tool).chmod(0o755)
        (self.root / "run").mkdir(mode=0o700)
        keep = ("PATH", "LANG", "LC_ALL", "TMPDIR", "SYSTEMROOT")
        self.env = {k: v for k, v in os.environ.items() if k in keep or k.startswith("UV_")}
        cache = os.environ.get("XDG_CACHE_HOME") or os.path.expanduser("~/.cache")
        self.env.setdefault("UV_CACHE_DIR", os.path.join(cache, "uv"))   # what uv has fetched already
        data = os.environ.get("XDG_DATA_HOME") or os.path.expanduser("~/.local/share")
        if os.path.isdir(os.path.join(data, "uv", "python")):
            self.env.setdefault("UV_PYTHON_INSTALL_DIR", os.path.join(data, "uv", "python"))
        self.env.update(
            # uv may fetch before Python (and the hook) starts: it fetches nothing here. CI warms
            # the cache first (uv sync --script); where it's cold, the uv tests skip, or fail when strict
            UV_OFFLINE="1",
            BEAM_NO_DISCOVERY="1", BEAM_NET_LOG=str(self.log), PYTHONPATH=str(site),
            PATH=f"{stubs}{os.pathsep}{os.environ.get('PATH', '')}", HOME=str(self.root),
            XDG_CONFIG_HOME=str(self.root / "config"), XDG_STATE_HOME=str(self.root / "state"),
            XDG_CACHE_HOME=str(self.root / "cache"), XDG_DATA_HOME=str(self.root / "share"),
            XDG_RUNTIME_DIR=str(self.root / "run"), PYTHONDONTWRITEBYTECODE="1", BEAM_NO_CORE="1",
            LGTV_HOST="", SAMSUNGTV_HOST="", ANDROIDTV_HOST="", CAST_HOST="", BEAM_TV="")

    def run_tool(self, argv, prefix=None, timeout=120):
        return subprocess.run([*(prefix or []), *[str(a) for a in argv]], capture_output=True, text=True,
                              env=self.env, cwd=self.root, timeout=timeout, check=False)

    def lines(self):
        return self.log.read_text().splitlines() if self.log.exists() else []

    def assert_stayed_home(self, p, ran=None):
        """Nothing went past loopback, and the tool (a Python one: ran is its script's name) ran."""
        lines = self.lines()
        blocked = [line for line in lines if line.startswith("BLOCKED")]
        self.assertEqual(blocked, [], f"tried to leave loopback:\n{p.stdout}\n{p.stderr}")
        if ran:
            self.assertIn(f"start {ran}", lines, f"{ran} never started:\n{p.stdout}\n{p.stderr}")

    def add_tv(self, kind, host, *extra):
        tvcommon = [sys.executable, "-B", SHARE / "tvcommon.py"]
        p = self.run_tool([*tvcommon, "add-tv", "den", kind, host])
        self.assertEqual(p.returncode, 0, p.stderr)
        if extra:
            p = self.run_tool([*tvcommon, "set", "BEAM_TV_den", " ".join((kind, host, *extra))])
            self.assertEqual(p.returncode, 0, p.stderr)
        self.log.unlink(missing_ok=True)

    def need_uv(self):
        if not shutil.which("uv"):
            skip_or_fail("lgtv and samsungtv are uv scripts, and uv isn't installed")

    def uv_started(self, p, name):
        """A uv script that never got to Python (its libraries aren't in uv's cache, and uv runs
        offline here) skips, or fails in CI."""
        if f"start {name}" not in self.lines():
            skip_or_fail(f"{name} didn't start (uv: {p.stderr.strip()[-300:]})")

    # ----- the incident: lgtv with no TV and LGTV_HOST blank -----

    def test_lgtv_youtube_without_a_tv_asks_no_one(self):
        self.need_uv()
        p = self.run_tool([BIN / "lgtv", "youtube", LINK])
        self.uv_started(p, "lgtv")
        self.assert_stayed_home(p, ran="lgtv")
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("can't find the TV (LGwebOSTV.local); set LGTV_HOST", p.stderr)

    def test_lgtv_on_wakes_only_on_loopback(self):
        self.need_uv()
        prefix = self.need_netns()
        self.add_tv("lg", "127.0.0.9", f"mac={MAC}")
        p, packets = self.run_listening([BIN / "lgtv", "on"], prefix)
        self.uv_started(p, "lgtv")
        self.assert_stayed_home(p, ran="lgtv")
        self.assertIn("wake packet sent", p.stdout, p.stderr)
        sends = [line for line in self.lines() if "socket.sendto" in line]
        # The /24 broadcast of a loopback TV stays on loopback, so it still goes: the hook saw it,
        # and it arrived
        self.assertTrue(sends and all(" 127.0.0.255 " in s for s in sends), self.lines())
        self.assert_woken(packets)

    def test_lgtv_on_says_when_the_switch_held_the_packet(self):
        self.need_uv()
        self.add_tv("lg", "192.0.2.20", f"mac={MAC}")   # TEST-NET: on no real network
        p = self.run_tool([BIN / "lgtv", "on"], prefix=netns_prefix())
        self.uv_started(p, "lgtv")
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn("lgtv: not waking the TV: BEAM_NO_DISCOVERY is set", p.stderr)
        self.assertNotIn("wake packet sent", p.stdout)
        self.assertEqual([line for line in self.lines() if "socket.sendto" in line], [])

    def need_netns(self):
        prefix = netns_prefix()
        if prefix is None:
            skip_or_fail("needs a network namespace (unshare --net --mount), not allowed here")
        return prefix

    def run_listening(self, argv, prefix):
        """argv in the namespace, with a Wake-on-LAN listener on ports 9 and 7 beside it."""
        listener = self.root / "listener.py"
        listener.write_text(LISTENER)
        out = self.root / "packets.json"
        p = self.run_tool([sys.executable, "-B", listener, out, *argv], prefix=prefix)
        return p, json.loads(out.read_text()) if out.exists() else None

    def assert_woken(self, packets):
        magic = "ff" * 6 + MAC.replace(":", "") * 16
        self.assertIsNotNone(packets, "the listener never ran")
        self.assertEqual(sorted(port for port, _, data in packets if data == magic), [7, 9], packets)

    def test_samsungtv_find_sweeps_nothing(self):
        self.need_uv()
        p = self.run_tool([BIN / "samsungtv", "find"])
        self.uv_started(p, "samsungtv")
        self.assert_stayed_home(p, ran="samsungtv")
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("BEAM_NO_DISCOVERY is set", p.stderr)

    # ----- beam discover / beam setup's search: SSDP, mDNS (Cast) and the port sweep -----

    def test_discover_searches_nothing(self):
        p = self.run_tool([sys.executable, "-B", SHARE / "discover.py", "--json"])
        self.assert_stayed_home(p, ran="discover.py")
        self.assertEqual((p.returncode, json.loads(p.stdout)), (0, []), p.stderr)
        self.assertIn("BEAM_NO_DISCOVERY is set", p.stderr)

    def test_beam_discover_searches_nothing(self):
        if not (shutil.which("bash") and shutil.which("jq")):
            skip_or_fail("beam needs bash and jq")
        p = self.run_tool(["bash", BIN / "beam", "discover", "--json"])
        self.assert_stayed_home(p, ran="discover.py")
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(json.loads(p.stdout or "[]"), [])
        # Said, so this can't pass on a computer that just has no network to search
        self.assertIn("BEAM_NO_DISCOVERY is set", p.stderr)

    # ----- Android TV's adb over mDNS, and Wake-on-LAN for any kind of TV -----

    def test_adb_mdns_asks_nothing(self):
        code = ("import sys; sys.path.insert(0, sys.argv[1]); import atvadb; "
                "print(atvadb.mdns_port('192.0.2.5'))")
        p = self.run_tool([sys.executable, "-B", "-c", code, SHARE])
        self.assert_stayed_home(p, ran="python")
        self.assertEqual(p.stdout, "None\n", p.stderr)

    def test_wake_on_lan_for_a_tv_on_the_lan_sends_nothing(self):
        code = ("import sys\nsys.path.insert(0, sys.argv[1])\nimport tvcommon\n"
                "try:\n    tvcommon.send_wol(sys.argv[2], '192.0.2.20')\n"
                "except tvcommon.WolSuppressed:\n    print('held')\n")
        p = self.run_tool([sys.executable, "-B", "-c", code, SHARE, MAC])
        self.assert_stayed_home(p, ran="python")
        self.assertEqual(p.stdout, "held\n", p.stderr)
        self.assertEqual([line for line in self.lines() if "socket." in line], [])

    def test_the_hook_does_catch_the_lan(self):
        # The guard's own check: with the switch off, the same Wake-on-LAN is caught
        self.env["BEAM_NO_DISCOVERY"] = "0"
        code = ("import sys; sys.path.insert(0, sys.argv[1]); import tvcommon; "
                f"tvcommon.send_wol('{MAC}', '192.0.2.20')")
        p = self.run_tool([sys.executable, "-B", "-c", code, SHARE])
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("guard: socket.sendto to 192.0.2.255 (past loopback)", p.stderr)

    # ----- beam-core (Go) -----

    def core(self):
        """beam-core installed as beam: its LG driver answers beam vol, beam tv on..."""
        sys.path.insert(0, str(ROOT / "tests" / "contract"))
        import harness  # noqa: PLC0415 - builds beam-core (or takes $BEAM_CORE) only when it's needed
        try:
            core = harness.core()
        except unittest.SkipTest as e:
            skip_or_fail(str(e))
        link = self.root / "bin" / "beam"
        link.parent.mkdir(exist_ok=True)
        link.symlink_to(core)
        self.env.pop("BEAM_NO_CORE")
        return link

    def lg_without_an_address(self):
        conf = self.root / "config" / "beam" / "config"
        conf.parent.mkdir(parents=True, exist_ok=True)
        conf.write_text('BEAM_TV=den\nBEAM_TV_den="lg"\n')   # an LG TV, no address: only mDNS could find it

    def test_go_lg_without_an_address_asks_no_one(self):
        beam = self.core()
        self.lg_without_an_address()
        p = self.run_tool([beam, "vol"], prefix=netns_prefix())
        self.assert_stayed_home(p)   # the avahi-resolve stub never ran
        self.assertEqual(p.returncode, 1)
        self.assertEqual(p.stderr, "lgtv: can't find the TV (LGwebOSTV.local); set LGTV_HOST\n")

    def test_go_lg_lookup_is_caught_with_the_switch_off(self):
        # The guard's own check for Go, only where nothing can get out: with discovery on, the
        # lookup runs the recording stub
        prefix = netns_prefix()
        if prefix is None:
            skip_or_fail("needs a network namespace (unshare -rn), not allowed here")
        beam = self.core()
        self.lg_without_an_address()
        self.env["BEAM_NO_DISCOVERY"] = "0"
        self.run_tool([beam, "vol"], prefix=prefix, timeout=60)
        self.assertIn("BLOCKED exec avahi-resolve -4 -n LGwebOSTV.local", self.lines())

    def test_go_wake_on_lan_stays_on_loopback(self):
        prefix = netns_prefix()
        if prefix is None:
            skip_or_fail("a broadcast is only safe to try in a network namespace (unshare -rn), not allowed here")
        beam = self.core()
        self.add_tv("lg", "127.0.0.9", f"mac={MAC}")
        # In the namespace a send past loopback fails (network unreachable), and lgtv says so;
        # the loopback one arrives
        p, packets = self.run_listening([beam, "tv", "on"], prefix)
        self.assertEqual((p.returncode, p.stderr), (0, ""))
        self.assertIn("wake packet sent", p.stdout)
        self.assert_woken(packets)
        self.env["BEAM_NO_DISCOVERY"] = "0"   # the same with the switch off is caught
        p = self.run_tool([beam, "tv", "on"], prefix=prefix)
        self.assertIn("can't send the wake packet", p.stderr)

    def test_go_says_when_the_switch_held_the_packet(self):
        prefix = self.need_netns()
        beam = self.core()
        self.add_tv("lg", "192.0.2.20", f"mac={MAC}")   # TEST-NET: on no real network
        p = self.run_tool([beam, "tv", "on"], prefix=prefix)
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn("lgtv: not waking the TV: BEAM_NO_DISCOVERY is set", p.stderr)
        self.assertNotIn("wake packet sent", p.stdout)

    def test_go_samsung_without_an_address_asks_no_one(self):
        # Samsung's driver never sweeps for a TV it wasn't given: no address is said at once
        beam = self.core()
        conf = self.root / "config" / "beam" / "config"
        conf.parent.mkdir(parents=True, exist_ok=True)
        conf.write_text('BEAM_TV=den\nBEAM_TV_den="samsung"\n')
        for args in (["vol"], ["key", "up"], ["app", "netflix"], ["tv", "on"]):
            with self.subTest(args=args):
                p = self.run_tool([beam, *args], prefix=netns_prefix())
                self.assert_stayed_home(p)
                self.assertEqual((p.returncode, p.stderr),
                                 (1, "samsungtv: no TV set up yet. Run: samsungtv find, then samsungtv pair <ip>\n"))

    def test_go_samsung_says_when_the_switch_held_the_packet(self):
        prefix = self.need_netns()
        beam = self.core()
        self.add_tv("samsung", "192.0.2.30", f"mac={MAC}")   # TEST-NET: on no real network
        p = self.run_tool([beam, "tv", "on"], prefix=prefix, timeout=60)
        self.assertEqual(p.returncode, 1, p.stdout)
        self.assertIn("samsungtv: not waking the TV: BEAM_NO_DISCOVERY is set", p.stderr)
        self.assertNotIn("wake packet sent", p.stdout)


class SealedNetwork(unittest.TestCase):
    """tests/sealed_network.py: what the e2e and emulator namespaces must be before
    discovery comes back on there."""

    def why(self, links, sockets=()):
        sys.path.insert(0, str(ROOT / "tests"))
        import sealed_network  # noqa: PLC0415
        with mock.patch.object(sealed_network, "links", return_value=links), \
                mock.patch.object(sealed_network, "HOST_SOCKETS", sockets):
            return sealed_network.why_not_sealed()

    LO = {"ifname": "lo", "link_type": "loopback", "addr_info": [{"local": "127.0.0.1"}, {"local": "::1"}]}

    def dummy(self, *addrs):
        return {"ifname": "lan0", "link_type": "ether", "linkinfo": {"info_kind": "dummy"},
                "addr_info": [{"local": a} for a in addrs]}

    def test_loopback_and_test_net_dummies_are_sealed(self):
        self.assertIsNone(self.why([self.LO, self.dummy("192.0.2.1", "fe80::1")]))

    def test_anything_else_is_not(self):
        wifi = {"ifname": "wlan0", "link_type": "ether", "addr_info": [{"local": "192.0.2.5"}]}
        self.assertIn("wlan0 isn't loopback or a dummy", self.why([self.LO, wifi]))
        self.assertIn("192.168.1.2", self.why([self.LO, self.dummy("192.168.1.2")]))
        self.assertIn("2001:db8::1", self.why([self.LO, self.dummy("2001:db8::1")]))
        self.assertIsNotNone(self.why(None))

    def test_a_host_name_service_socket_that_answers_is_not(self):
        path = os.path.join(tempfile.mkdtemp(dir=self.enterContext(tempfile.TemporaryDirectory())), "s")
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as srv:
            srv.bind(path)
            srv.listen()
            self.assertIn("answers", self.why([self.LO], sockets=(path,)))
        self.assertIsNone(self.why([self.LO], sockets=(path + "-gone",)))


class EveryTestSetsIt(unittest.TestCase):
    # The assignment itself, at the top of a module, and each harness's own way of setting it
    ASSIGNMENT = re.compile(r'^os\.environ\["BEAM_NO_DISCOVERY"\] = "1"', re.M)
    HARNESSES = {
        "tests/contract/harness.py": re.compile(r'BEAM_NO_DISCOVERY="1"'),
        "tests/e2e/e2e.py": re.compile(r'self\.env\["BEAM_NO_DISCOVERY"\] = "1"'),
        "tests/emulator/livingroom.py": re.compile(r'"BEAM_NO_DISCOVERY": "" if INSIDE and why_not_sealed\(\) is None else "1"'),
    }
    # A test module that imports one of them runs every tool through it
    USES_HARNESS = re.compile(r"^(import (harness|lg_harness|e2e|livingroom)\b|from (harness|lg_harness|e2e|livingroom) import )", re.M)

    def test_every_harness_sets_the_switch(self):
        for path, pattern in self.HARNESSES.items():
            self.assertRegex((ROOT / path).read_text(), pattern, path)
        self.assertRegex((ROOT / "tests" / "contract" / "lg_harness.py").read_text(), r"import harness\b")

    def test_every_test_module_sets_the_switch_or_uses_a_harness(self):
        missing = []
        for f in sorted((ROOT / "tests").rglob("test_*.py")):
            text = f.read_text()
            if not (self.ASSIGNMENT.search(text) or self.USES_HARNESS.search(text)):
                missing.append(str(f.relative_to(ROOT)))
        self.assertEqual(missing, [], 'each sets os.environ["BEAM_NO_DISCOVERY"] = "1" at the top '
                                      "or runs its tools through a harness that does (CONTRIBUTING.md, Tests)")

if __name__ == "__main__":
    unittest.main()
