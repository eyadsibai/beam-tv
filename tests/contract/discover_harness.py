"""The discovery lab's devices and DiscoverTestCase, for test_beam_setup.py: what
test_beam_discover.py had, before beam discover's suite moved to Go (core/internal/contract/discover).
"""
import atexit
import json
import struct
import sys
import unittest

from beam_harness import BeamTestCase, skip_or_fail
from discovery_lab import Lab, NoLab

# The discovery lab and its devices, as the Go suite of beam discover has them too
# (core/internal/contract/discover)
RENDERER = "urn:schemas-upnp-org:device:MediaRenderer:1"
SAMSUNG = "urn:samsung.com:device:RemoteControlReceiver:1"
SEARCHING = "searching the network...\n"
ON = {"BEAM_NO_DISCOVERY": ""}   # only ever inside the lab
UID = "0123456789abcdef0123456789abcdef"

_lab = None


def lab():
    """The network, made on first use and shared by the run."""
    global _lab
    if _lab is None:
        if not sys.platform.startswith("linux"):
            raise unittest.SkipTest("the discovery lab needs Linux's network namespaces")
        try:
            _lab = Lab()
        except NoLab as e:
            skip_or_fail(str(e))
        atexit.register(_lab.close)
    return _lab


def description(name="", maker="", model="", services=("AVTransport", "RenderingControl"), extra=""):
    """A UPnP device description; name, maker and model go in as they are."""
    return ('<?xml version="1.0"?><root xmlns="urn:schemas-upnp-org:device-1-0"><device>'
            f"<friendlyName>{name}</friendlyName><manufacturer>{maker}</manufacturer><modelName>{model}</modelName>{extra}"
            "<serviceList>" + "".join(f"<service><serviceType>urn:schemas-upnp-org:service:{s}:1</serviceType></service>"
                                      for s in services) + "</serviceList></device></root>")


def upnp(ip, st, page, server="Linux UPnP/1.0 lab/1.0", **more):
    return {"ip": ip, "ssdp": [{"st": st, "location": "/dd.xml", "server": server}], "pages": {"/dd.xml": page}, **more}


def dns_name(name):
    return b"".join(bytes([len(p)]) + p.encode() for p in name.split(".")) + b"\0"


def cast_answer(uid=UID, name="Den TV", model="Chromecast", caps="4101", port=8009):
    """A Google Cast device's mDNS answer, as hex: PTR, then its TXT and SRV."""
    service = "_googlecast._tcp.local"
    inst = dns_name(f"{model.replace(' ', '-')}-{uid}.{service}")

    def record(owner, kind, data):
        return owner + struct.pack(">HHIH", kind, 1, 120, len(data)) + data
    txt = b"".join(bytes([len(t)]) + t for t in (f"id={uid}".encode(), f"md={model}".encode(), f"fn={name}".encode(),
                                                 f"ca={caps}".encode()))
    return (struct.pack(">6H", 0, 0x8400, 0, 1, 0, 2) + record(dns_name(service), 12, inst) + record(inst, 16, txt)
            + record(inst, 33, struct.pack(">3H", 0, 0, port) + dns_name("cast.local"))).hex()


BRAVIA = upnp("192.0.2.9", RENDERER, description("Bravia", "Sony", "KD-55"))
CHROMECAST = {"ip": "192.0.2.14", "mdns": cast_answer()}


class DiscoverTestCase(BeamTestCase):
    part = "discover"
    core = True   # the search is beam-core's alone, for the bash beam too

    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        cls.lab = lab()

    def run_in_lab(self, *args, devices=(), env=None, **kw):
        """beam <args> on the lab's network: (the run, what each device heard)."""
        return self.lab.run(self.home.argv(*args), self.home.environ({**ON, **(env or {})}), devices,
                            cwd=self.home.root, **kw)

    def discover(self, *devices, env=None):
        """What beam discover --json finds, and what each device heard."""
        p, heard = self.run_in_lab("discover", "--json", devices=devices, env=env)
        self.check(p, 0, p.stdout, SEARCHING, ("discover", "--json"))
        return json.loads(p.stdout), heard

    def check(self, p, code, out, err, args):
        p.stdout, p.stderr = p.stdout.encode(), p.stderr.encode()   # as beam_harness's check takes them
        want = out.decode() if isinstance(out, bytes) else out
        super().check(p, code, want, err, args)
        p.stdout, p.stderr = p.stdout.decode(), p.stderr.decode()
