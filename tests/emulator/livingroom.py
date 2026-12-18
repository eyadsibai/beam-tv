"""Helpers for the tests that run Beam against the emulated TVs of scripts/tv-emulator.

Those tests are opt-in: they run only inside the emulator's private network, which
`scripts/tv-emulator run` enters (it sets BEAM_LIVINGROOM=1), and skip everywhere else,
so the ordinary test run never touches a network. Run them with:

    scripts/tv-emulator all start
    scripts/tv-emulator run python3 -B -m unittest -v tests/emulator/test_dlna_renderer.py \
        tests/emulator/test_lg_sim.py tests/emulator/test_samsung_sim.py tests/emulator/test_roku_sim.py
    scripts/tv-emulator stop
"""
import json
import queue
import os
import pathlib
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.error
import urllib.parse
import urllib.request

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1]))
from sealed_network import why_not_sealed  # noqa: E402

ROOT = pathlib.Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "tests" / "contract"))
import harness  # noqa: E402
INSIDE = os.environ.get("BEAM_LIVINGROOM") == "1"
COMPUTER = os.environ.get("BEAM_EMU_COMPUTER", "192.0.2.1")
DLNA = os.environ.get("BEAM_EMU_DLNA", "192.0.2.10")
LG = os.environ.get("BEAM_EMU_LG", "192.0.2.20")
SAMSUNG = os.environ.get("BEAM_EMU_SAMSUNG", "192.0.2.30")
ROKU = os.environ.get("BEAM_EMU_ROKU", "192.0.2.40")
PORTS = {DLNA: 49494, LG: 3001, SAMSUNG: 8002, ROKU: 8060}
# CI sets this: there every device must be up, so one that isn't fails its tests instead
# of skipping them (and so does a missing ffmpeg). Local runs of some devices still skip.
REQUIRED = os.environ.get("BEAM_EMU_REQUIRE") == "1"

try:  # a `tv_emulator` mark for pytest users; unittest ignores it. (Not `emulator`: that's
    # the Android TV emulator suite's, which conftest.py skips without BEAM_EMULATOR=1.)
    import pytest
    mark = pytest.mark.tv_emulator
except ImportError:
    def mark(cls):
        return cls


def answers(ip, port, timeout=1.0):
    try:
        socket.create_connection((ip, port), timeout).close()
        return True
    except OSError:
        return False


def need(ip):
    """Skip unless we're in the emulator's network and the device at ip is up. Inside it,
    refuse to go on if that network turns out to reach anywhere else: the tests run Beam's
    real commands, and a real TV must never get them."""
    if not INSIDE:
        raise unittest.SkipTest("runs inside scripts/tv-emulator's network: scripts/tv-emulator run ...")
    why = why_not_sealed()
    if why:
        raise AssertionError(f"BEAM_LIVINGROOM is set, but this network isn't sealed ({why}); "
                             "run the tests only through scripts/tv-emulator run")
    if not answers(ip, PORTS[ip]):
        if REQUIRED:
            raise AssertionError(f"nothing at {ip}, and BEAM_EMU_REQUIRE=1 says every device must be up")
        raise unittest.SkipTest(f"nothing at {ip}; start it with scripts/tv-emulator")


_UPNP_REPLY_LIMIT = 256 * 1024


class _NoUPnPRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def _read_upnp(req, timeout):
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), _NoUPnPRedirect)
    try:
        with opener.open(req, timeout=timeout) as response:
            return response.read(_UPNP_REPLY_LIMIT).decode(errors="ignore")
    except urllib.error.HTTPError as err:
        err.close()
        raise


def _renderer_url(url, host):
    parsed = urllib.parse.urlsplit(url)
    if parsed.scheme not in ("http", "https") or parsed.hostname != host.lower() or parsed.username is not None:
        raise AssertionError(f"UPnP URL isn't on the renderer at {host}")
    return url


def upnp_control(host, service):
    """The control URL of a UPnP device's service, found as a control point finds it: a unicast
    SSDP search, then its description. For asking the device itself what it does, not through
    Beam."""
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
        deadline = time.monotonic() + 3
        s.settimeout(3)
        s.sendto((f"M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\n"
                  f"MX: 2\r\nST: {service}\r\n\r\n").encode(), (host, 1900))
        while True:
            left = deadline - time.monotonic()
            if left <= 0:
                raise TimeoutError(f"{host} didn't answer SSDP")
            s.settimeout(left)
            raw, src = s.recvfrom(4096)
            if src[0] == host:
                break
    match = re.search(r"(?im)^location:[ \t]*(\S+)", raw.decode(errors="ignore"))
    if not match:
        raise AssertionError(f"{host} sent no UPnP description URL")
    where = _renderer_url(match[1], host)
    xml = _read_upnp(where, timeout=5)
    for svc in re.findall(r"<service>(.*?)</service>", xml, re.S):
        if service in svc and (control := re.search(r"<controlURL>(.*?)</controlURL>", svc)):
            return _renderer_url(urllib.parse.urljoin(where, control[1].strip()), host)
    raise AssertionError(f"{host} has no {service}")


def soap(control, service, action, args, soft=False):
    """A UPnP action's answer; "" for a failure when soft."""
    body = "".join(f"<{k}>{v}</{k}>" for k, v in args.items())
    envelope = (f'<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" '
                f's:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>'
                f'<u:{action} xmlns:u="{service}">{body}</u:{action}></s:Body></s:Envelope>').encode()
    req = urllib.request.Request(control, data=envelope, headers={
        "Content-Type": 'text/xml; charset="utf-8"', "SOAPAction": f'"{service}#{action}"'})
    try:
        return _read_upnp(req, timeout=10)
    except OSError:
        if soft:
            return ""
        raise


def upnp_value(xml, tag):
    """A field of a UPnP answer, "" when it has none."""
    m = re.search(f"<{tag}>([^<]*)</{tag}>", xml)
    return m[1] if m else ""


def seconds(t):
    """'1:02:03' or '62' in seconds; None for what isn't a time (NOT_IMPLEMENTED)."""
    if re.fullmatch(r"\d+(\.\d+)?", t or ""):
        return int(float(t))
    m = re.fullmatch(r"(\d+):(\d\d):(\d\d)(\.\d+)?", (t or "").strip())
    return int(m[1]) * 3600 + int(m[2]) * 60 + int(m[3]) if m else None


# Variables that pick a TV, a speaker or its credentials ahead of the config: one left over
# in the developer's shell would point the tests at that TV instead of the emulator.
# (CECTV_ADAPTER stays: CI sets it to the virtual bus's adapter.)
SELECTORS = ("LGTV_HOST", "SAMSUNGTV_HOST", "ANDROIDTV_HOST", "ROKUTV_HOST", "CAST_HOST", "LGTV_DEVMODE_TOKEN", "LGTV_SSH_PASS")


def clean_environ():
    """os.environ without SELECTORS and the BEAM_TV* and BEAM_SONOS* choices."""
    return {k: v for k, v in os.environ.items()
            if k not in SELECTORS and not k.startswith(("BEAM_TV", "BEAM_SONOS"))}


class Home:
    """A scratch HOME with its own Beam config, keys and state, and Beam's tools first on PATH.
    Run with env= to set a selector on purpose."""

    def __init__(self):
        self.dir = pathlib.Path(tempfile.mkdtemp(prefix="beam-emu-"))
        self.config = self.dir / ".config"
        binary = harness.install_beam(self.dir / "bin" / "beam")
        for tool in ("cast", "dlna", "tv-screen"):
            (binary.parent / tool).symlink_to(binary)
        self.bin = binary.parent
        self.env = {
            **clean_environ(),
            "HOME": str(self.dir), "XDG_CONFIG_HOME": str(self.config),
            "XDG_STATE_HOME": str(self.dir / ".state"), "XDG_RUNTIME_DIR": str(self.dir / "run"),
            "PATH": f"{self.bin}{os.pathsep}{os.environ.get('PATH', '')}",
            "PYTHONDONTWRITEBYTECODE": "1",
            # Discovery (SSDP, beam discover) and Wake-on-LAN are what these tests check, so
            # they're on only inside the emulator's sealed network, which reaches no LAN
            "BEAM_NO_DISCOVERY": "" if INSIDE and why_not_sealed() is None else "1",
        }
        # uv keeps the libraries tv-emulator fetched in the real cache; there's no internet in here
        if "UV_CACHE_DIR" not in self.env:
            real = os.environ.get("XDG_CACHE_HOME") or os.path.expanduser("~/.cache")
            self.env["UV_CACHE_DIR"] = os.path.join(real, "uv")
        (self.dir / "run").mkdir(mode=0o700)
        # mDNS finds no TV: the tests give every address, and a lookup must never leave
        stubs = self.dir / "stubs"
        stubs.mkdir()
        (stubs / "avahi-resolve").write_text("#!/bin/sh\nexit 1\n")
        (stubs / "avahi-resolve").chmod(0o755)
        self.env["PATH"] = f"{self.bin}{os.pathsep}{stubs}{os.pathsep}{os.environ.get('PATH', '')}"

    def run(self, *argv, timeout=60, input=None, check=False, env=None):
        p = subprocess.run([str(a) for a in argv], capture_output=True, text=True, timeout=timeout,
                           input=input, env={**self.env, **(env or {})}, cwd=self.dir, check=False)
        if check and p.returncode:
            raise AssertionError(f"{argv} failed ({p.returncode}):\n{p.stdout}\n{p.stderr}")
        return p

    def beam(self, *args, **kw):
        return self.run("beam", *args, **kw)

    def add_tv(self, name, kind, host, *extra):
        conf = self.config / "beam" / "config"
        conf.parent.mkdir(parents=True, exist_ok=True)
        lines = conf.read_text().splitlines() if conf.exists() else []
        names = (f"BEAM_TV_{name}=", "BEAM_TV=")
        lines = [line for line in lines if not line.startswith(names)]
        lines += [f"BEAM_TV={name}", f'BEAM_TV_{name}="{ " ".join((kind, host, *extra)) }"']
        conf.write_text("\n".join(lines) + "\n")

    def cleanup(self):
        if list((self.dir / "run").rglob("control.sock")):  # a cast service of this home's
            self.run("cast", "quit", timeout=20)
        shutil.rmtree(self.dir, ignore_errors=True)


def sim_state(ip, port):
    with urllib.request.urlopen(f"http://{ip}:{port}/_sim/state", timeout=5) as r:
        return json.load(r)


def sim_set(ip, port, **changes):
    req = urllib.request.Request(f"http://{ip}:{port}/_sim/set", data=json.dumps(changes).encode(),
                                 headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=5) as r:
        return json.load(r)


def wait_for(fn, timeout=20, every=0.3, what="the condition"):
    end = time.monotonic() + timeout
    last = None
    while time.monotonic() < end:
        last = fn()
        if last:
            return last
        time.sleep(every)
    raise AssertionError(f"timed out after {timeout}s waiting for {what} (last: {last!r})")


class Lines:
    """A child's stdout, line by line, with a deadline: a reader thread feeds a queue, so a
    child that goes quiet can't block a test past it. EOF ends the lines."""

    def __init__(self, stream):
        self.queue = queue.Queue()
        self.seen = []
        threading.Thread(target=self._read, args=(stream,), daemon=True).start()

    def _read(self, stream):
        for line in stream:
            self.queue.put(line)
        self.queue.put(None)

    def until(self, pred, timeout):
        """The first line pred accepts, or None at EOF or once timeout seconds have passed."""
        end = time.monotonic() + timeout
        while (left := end - time.monotonic()) > 0:
            try:
                line = self.queue.get(timeout=left)
            except queue.Empty:
                return None
            if line is None:
                self.queue.put(None)  # EOF stays EOF for the next call
                return None
            self.seen.append(line)
            if pred(line):
                return line
        return None


def make_clip(path, seconds, tone=440):
    """A small H.264/AAC MP4 that a TV (and gmrender) plays as it is."""
    if not shutil.which("ffmpeg"):
        if REQUIRED:
            raise AssertionError("needs ffmpeg, and BEAM_EMU_REQUIRE=1 says not to skip")
        raise unittest.SkipTest("needs ffmpeg")
    subprocess.run(["ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=25",
                    "-f", "lavfi", "-i", f"sine=frequency={tone}", "-t", str(seconds), "-c:v", "libx264",
                    "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", str(path)],
                   check=True, capture_output=True, timeout=120)
    return path
