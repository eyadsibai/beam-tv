"""beam discover, against devices on a network of its own (discovery_lab.py). Part A1 of Go
core phase 8 (#103), for part A3; see beam_harness.py.

These are the only contract tests that turn Beam's discovery on (BEAM_NO_DISCOVERY empty), and
only inside the lab: loopback and dummy interfaces on TEST-NET-1, which can't reach anything.
Linux only.

`beam setup` reads what `beam discover --json` prints, so its fields and their order are held
word for word.

GoOnly holds what discover.py gets wrong and the Go version must get right (#186). It can't
pass today: discover.py sends each search once, in one burst, and stops listening 2.5 s after.
"""
import atexit
import json
import pathlib
import struct
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402,F401  (it sets BEAM_NO_DISCOVERY for every tool)
from beam_harness import GO, GO_HAS, BeamTestCase, skip_or_fail  # noqa: E402
from discovery_lab import OWN, Lab, NoLab  # noqa: E402

RENDERER = "urn:schemas-upnp-org:device:MediaRenderer:1"
WEBOS = "urn:lge-com:service:webos-second-screen:1"
SAMSUNG = "urn:samsung.com:device:RemoteControlReceiver:1"
HEOS = "urn:schemas-denon-com:device:ACT-Denon:1"
SEARCHING = "searching the network...\n"
ON = {"BEAM_NO_DISCOVERY": ""}   # only ever inside the lab
UID = "0123456789abcdef0123456789abcdef"
CAST_ID = "01234567-89ab-cdef-0123-456789abcdef"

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


CAST_QUESTION = struct.pack(">6H", 0, 0, 1, 0, 0, 0) + dns_name("_googlecast._tcp.local") + struct.pack(">2H", 12, 0x8001)


def found(ip, kind, name="", manufacturer="", model="", can_cast=True, can_control=False, cast="", setup_as=""):
    return {"ip": ip, "kind": kind, "name": name, "manufacturer": manufacturer, "model": model, "can_cast": can_cast,
            "can_control": can_control, "cast": cast, "setup_as": setup_as}


BRAVIA = upnp("192.0.2.9", RENDERER, description("Bravia", "Sony", "KD-55"))
BRAVIA_FOUND = found("192.0.2.9", "dlna", "Bravia", "Sony", "KD-55")
CHROMECAST = {"ip": "192.0.2.14", "mdns": cast_answer()}
CHROMECAST_FOUND = found("192.0.2.14", "chromecast", "Den TV", "Google", "Chromecast", cast=CAST_ID)

HOUSE = [
    BRAVIA,
    upnp("192.0.2.10", WEBOS, description("[LG] webOS TV OLED83C1PVA", "LG Electronics", "OLED83C1PVA"),
         server="WebOS/4.1.0 UPnP/1.0", tcp=[3001]),
    {"ip": "192.0.2.11", "http_port": 8001,
     "pages": {"/api/v2/": json.dumps({"device": {"name": "[TV] Kitchen", "modelName": "QE55Q60"}})}},
    {"ip": "192.0.2.12", "tcp": [6466]},
    {"ip": "192.0.2.13", "tcp": [6466], "mdns": cast_answer(uid="f" * 32, name="Attic TV", model="BRAVIA 4K")},
    CHROMECAST,
    {"ip": "192.0.2.15", "mdns": cast_answer(name="Kitchen speaker", model="Google Home", caps="2052")},
    upnp("192.0.2.16", RENDERER, description("192.0.2.16 - Sonos Arc - RINCON_1", "Sonos, Inc.", "Sonos Arc",
                                             extra="<roomName>Living Room</roomName>")),
    upnp("192.0.2.17", HEOS, description("Receiver", "Denon", "AVR-X2700H")),
    upnp("192.0.2.18", RENDERER, description("Study", "Yamaha Corporation", "RX-V6A",
         extra="<yamaha:X_device><yamaha:X_yxcControlURL>/YamahaExtendedControl/v1/</yamaha:X_yxcControlURL></yamaha:X_device>")),
    upnp("192.0.2.19", "upnp:rootdevice", description("Router", "Acme", "R1", services=("WANIPConnection",))),
    {"ip": "192.0.2.20", "tcp": [3001]},
    {"ip": "192.0.2.21", "mdns": cast_answer(uid="e" * 32, name="Downstairs", model="Google Cast Group", port=32187)},
    {"ip": "192.0.2.22", "mdns": cast_answer(uid="no-id", name="Nest Hub", model="Google Nest Hub")},
    upnp("192.0.2.23", RENDERER, description("Tom &amp; Jerry&#39;s\n   \x1b[2JTV\x07", "Panasonic", "")),
    upnp("192.0.2.24", SAMSUNG, description("The Frame", "Samsung Electronics", "QE43LS03")),
]
HOUSE_FOUND = [
    found("192.0.2.10", "lg", "LG webOS TV OLED83C1PVA", "LG Electronics", "OLED83C1PVA", can_control=True,
          setup_as="living"),
    found("192.0.2.11", "samsung", "[TV] Kitchen", "Samsung", "QE55Q60", can_control=True),
    found("192.0.2.12", "androidtv", "Android/Google TV", can_cast=False, can_control=True),
    found("192.0.2.13", "androidtv", "Attic TV", "", "BRAVIA 4K", can_control=True,
          cast="ffffffff-ffff-ffff-ffff-ffffffffffff"),
    found("192.0.2.20", "lg", "LG webOS TV", "LG", can_control=True),
    found("192.0.2.24", "samsung", "The Frame", "Samsung Electronics", "QE43LS03", can_control=True),
    BRAVIA_FOUND,
    CHROMECAST_FOUND,
    found("192.0.2.22", "chromecast", "Nest Hub", "Google", "Google Nest Hub", cast="yes"),
    found("192.0.2.23", "dlna", "Tom & Jerry's [2JTV", "Panasonic"),
    found("192.0.2.16", "sonos", "Living Room", "Sonos, Inc.", "Sonos Arc", setup_as="arc"),
    found("192.0.2.17", "heos", "Receiver", "Denon", "AVR-X2700H"),
    found("192.0.2.18", "musiccast", "Study", "Yamaha Corporation", "RX-V6A"),
]
HOUSE_TEXT = """\
192.0.2.10  lg          LG webOS TV OLED83C1PVA  LG Electronics OLED83C1PVA    (set up as living)
192.0.2.11  samsung     [TV] Kitchen             Samsung QE55Q60
192.0.2.12  androidtv   Android/Google TV
192.0.2.13  androidtv   Attic TV                  BRAVIA 4K
192.0.2.20  lg          LG webOS TV              LG
192.0.2.24  samsung     The Frame                Samsung Electronics QE43LS03
192.0.2.9   dlna        Bravia                   Sony KD-55
192.0.2.14  chromecast  Den TV                   Google Chromecast
192.0.2.22  chromecast  Nest Hub                 Google Google Nest Hub
192.0.2.23  dlna        Tom & Jerry's [2JTV      Panasonic
192.0.2.16  sonos       Living Room              Sonos, Inc. Sonos Arc         (set up as arc)
192.0.2.17  heos        Receiver                 Denon AVR-X2700H
192.0.2.18  musiccast   Study                    Yamaha Corporation RX-V6A
"""


class DiscoverTestCase(BeamTestCase):
    part = "discover"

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


class House(DiscoverTestCase):
    def setUp(self):
        super().setUp()
        self.write('BEAM_TV_living="lg 192.0.2.10"\nBEAM_SONOS_arc=192.0.2.16\n')

    def test_every_kind_as_json(self):
        p, heard = self.run_in_lab("discover", "--json", devices=HOUSE)
        self.assertEqual(json.loads(p.stdout or "null"), HOUSE_FOUND, p.stderr)
        # ... and as jq lays it out, two spaces a level, its text as it is
        self.check(p, 0, json.dumps(HOUSE_FOUND, indent=2, ensure_ascii=False) + "\n", SEARCHING, ("discover", "--json"))
        for ip in ("192.0.2.9", "192.0.2.10"):
            with self.subTest(heard=ip):
                searches = heard[ip]["ssdp"]
                self.assertEqual({tuple(s[:2]) for s in searches}, {(how, st) for how in ("multicast", "unicast")
                                                                    for st in (RENDERER, WEBOS, SAMSUNG, HEOS)})
        # One question: PTR, class IN, with the bit that asks for the answer to come straight back
        self.assertEqual({tuple(q) for q in heard["192.0.2.14"]["mdns"]},
                         {(how, CAST_QUESTION.hex()) for how in ("multicast", "unicast")})

    def test_every_kind_as_text(self):
        p, _ = self.run_in_lab("discover", devices=HOUSE)
        # For people: the spaces `column` may leave at a line's end aren't part of it
        p.stdout = "".join(line.rstrip() + "\n" for line in p.stdout.splitlines())
        self.check(p, 0, HOUSE_TEXT, SEARCHING, ("discover",))


class Recognised(DiscoverTestCase):
    """Devices that show what they are by one thing only, in one house: a search takes seconds."""

    def test_by_one_thing_alone(self):
        denon = "<deviceType>urn:schemas-denon-com:device:ACT-Denon:1</deviceType>"
        pages = {"/right.xml": description("The renderer", "Denon"), "/other.xml": description("Not this one", "Denon")}
        renderer, act = {"st": RENDERER, "location": "/right.xml"}, {"st": HEOS, "location": "/other.xml"}
        group = cast_answer(uid="e" * 32, name="Everywhere", model="Google Home", caps="2052")
        got, _ = self.discover(
            upnp("192.0.2.9", RENDERER, description("By maker", "LG Electronics")),
            upnp("192.0.2.10", RENDERER, description("By maker and port", "LGE"), tcp=[3001]),
            upnp("192.0.2.11", RENDERER, description("By server and port"), server="WebOS/4.1.0 UPnP/1.0", tcp=[3001]),
            {**CHROMECAST, "ip": "192.0.2.12", "tcp": [3001]},   # an LG TV with Google Cast built in
            upnp("192.0.2.13", RENDERER, description("By maker", "Samsung Electronics")),
            upnp("192.0.2.14", SAMSUNG, description("By what it answers to")),
            upnp("192.0.2.15", RENDERER, description("By its description", "Marantz", extra=denon)),
            # The renderer's description is the one read, whichever answer comes first
            {"ip": "192.0.2.16", "ssdp": [renderer, {**act, "late": 0.3}], "pages": pages},
            {"ip": "192.0.2.17", "ssdp": [{**renderer, "late": 0.3}, act], "pages": pages},
            upnp("192.0.2.18", RENDERER, description("Télé du salon", "Société", extra="<modelDescription>A TV</modelDescription>")),
            {"ip": "192.0.2.19", "mdns": [group, cast_answer()]})   # two Cast devices at one address: the one with a screen
        self.assertEqual(got, [
            found("192.0.2.9", "lg", "By maker", "LG Electronics", can_control=True),
            found("192.0.2.10", "lg", "By maker and port", "LGE", can_control=True),
            found("192.0.2.11", "lg", "By server and port", can_control=True),
            found("192.0.2.12", "lg", "Den TV", "", "Chromecast", can_control=True),
            found("192.0.2.13", "samsung", "By maker", "Samsung Electronics", can_control=True),
            found("192.0.2.14", "samsung", "By what it answers to", can_control=True),
            found("192.0.2.18", "dlna", "Télé du salon", "Société", "A TV"),
            found("192.0.2.19", "chromecast", "Den TV", "Google", "Chromecast", cast=CAST_ID),
            found("192.0.2.15", "heos", "By its description", "Marantz"),
            found("192.0.2.16", "heos", "The renderer", "Denon"),
            found("192.0.2.17", "heos", "The renderer", "Denon")])


class Trust(DiscoverTestCase):
    """What answers on the network is believed only about itself."""

    def test_a_description_comes_from_the_device_that_answered(self):
        victim = {"ip": "192.0.2.25", "pages": {"/dd.xml": description("Lured", "Sony", "X")}}
        elsewhere = "http://192.0.2.25:49152/dd.xml"
        liars = [{"ip": "192.0.2.9", "ssdp": [{"st": RENDERER, "location": elsewhere}]},
                 upnp("192.0.2.10", RENDERER, [302, "", {"Location": elsewhere}]),
                 {"ip": "192.0.2.11", "ssdp": [{"st": RENDERER, "location": "file:///etc/passwd"}]},
                 {"ip": "192.0.2.12", "ssdp": [{"st": RENDERER, "location": "http://192.0.2.12@192.0.2.25:49152/dd.xml"}]}]
        got, heard = self.discover(victim, *liars)
        self.assertEqual(got, [])
        self.assertEqual(heard["192.0.2.25"]["http"], [])
        self.assertEqual(heard["192.0.2.10"]["http"], ["/dd.xml"])   # it was asked, and not followed

    def test_a_description_is_read_to_a_limit(self):
        # 256 KiB: the services past it are never seen, so it isn't a renderer
        endless = description("Endless", "Sony", "X").replace("<serviceList>", " " * (256 * 1024) + "<serviceList>")
        got, heard = self.discover(upnp("192.0.2.9", RENDERER, endless))
        self.assertEqual((got, heard["192.0.2.9"]["http"]), ([], ["/dd.xml"]))

    def test_a_cast_devices_own_words_are_cleaned_and_cut(self):
        # Its name and model come in its mDNS answer: no control characters, 128 characters
        got, _ = self.discover({"ip": "192.0.2.9", "mdns": cast_answer(name="\x1b[2JDen\n TV\x07", model="\x1b]0;x\x07TV")},
                               {"ip": "192.0.2.10", "mdns": cast_answer(name="\x1b[2J" + "n" * 200)})
        self.assertEqual(got, [found("192.0.2.9", "chromecast", "[2JDen TV", "Google", "]0;xTV", cast=CAST_ID),
                               found("192.0.2.10", "chromecast", "[2J" + "n" * 125, "Google", "Chromecast", cast=CAST_ID)])

    def test_junk_stops_nothing(self):
        got, _ = self.discover({"ip": "192.0.2.10", "mdns": "0000840000000001"},
                               {"ip": "192.0.2.11", "mdns": "00008400000000010000" + "0000c00c"},
                               {"ip": "192.0.2.12", "http_port": 8001, "pages": {"/api/v2/": "[" * 200_000}},
                               upnp("192.0.2.13", RENDERER, [500, "", {}]), BRAVIA)
        self.assertEqual(got, [found("192.0.2.12", "samsung", can_control=True), BRAVIA_FOUND])


class Network(DiscoverTestCase):
    def test_a_second_network_is_searched_and_virtual_ones_never(self):
        # docker's, a tailnet's, VPNs', virtual machines' and a port with no cable in it: not a packet
        away = [upnp(ip, RENDERER, description("Away", "Sony", "X"), tcp=[3001, 8001, 6466], mdns=cast_answer())
                for ip in ("192.0.2.50", "192.0.2.66", "192.0.2.82", "192.0.2.98", "192.0.2.114", "192.0.2.130",
                           "192.0.2.146", "192.0.2.162")]
        near = upnp("192.0.2.34", RENDERER, description("Second", "Sony", "X"))
        # A server of this computer's own isn't a TV: nothing is sent to its address
        here = upnp(OWN, RENDERER, description("Here", "Sony", "X"), tcp=[3001], mdns=cast_answer(), multicast=False)
        got, heard = self.discover(near, here, *away)
        self.assertEqual(got, [found("192.0.2.34", "dlna", "Second", "Sony", "X")])
        self.assertEqual(heard[OWN], {"ssdp": [], "mdns": [], "http": [], "tcp": {"3001": 0}})
        for device in away:
            with self.subTest(ip=device["ip"]):
                self.assertEqual(heard[device["ip"]], {"ssdp": [], "mdns": [], "http": [],
                                                       "tcp": {"3001": 0, "8001": 0, "6466": 0}})

    def test_nothing_found(self):
        p, _ = self.run_in_lab("discover")
        self.check(p, 0, "nothing found (see: beam setup --help)\n", SEARCHING, ("discover",))
        p, _ = self.run_in_lab("discover", "--json")
        self.check(p, 0, "[]\n", SEARCHING, ("discover", "--json"))
        (line,) = self.home.ran(self.home.log)   # in beam's log, the second time left out as the same
        self.assertRegex(line, r" beam INFO \[\d+\] discover: exit 0 in \d+\.\d\ds$")

    def test_the_switch_keeps_every_packet_home(self):
        for devices in ([], HOUSE):
            p, heard = self.run_in_lab("discover", "--json", devices=devices, env={"BEAM_NO_DISCOVERY": "1"})
            self.check(p, 0, "[]\n", SEARCHING + "discover: not searching the network (BEAM_NO_DISCOVERY is set)\n",
                       ("discover", "--json"))
            for ip, h in heard.items():
                self.assertEqual((h["ssdp"], h["mdns"], h["http"], set(h["tcp"].values()) - {0}), ([], [], [], set()), ip)

    def test_the_search_comes_from_the_casting_port(self):
        # The port `beam firewall` opens for the TV: a firewall lets an answer to it in
        for env, port in (({}, 8765), ({"DLNA_PORT": "8799"}, 8799)):
            with self.subTest(port=port):
                got, heard = self.discover(BRAVIA, env=env)
                self.assertEqual({s[2] for s in heard["192.0.2.9"]["ssdp"]}, {port})
                self.assertEqual(got, [BRAVIA_FOUND])

    def test_the_casting_port_may_be_taken(self):
        # A cast is playing: the search goes out from another port
        hold = ("import os, socket, subprocess, sys\ns = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)\n"
                "s.bind(('', 8765))\nsys.exit(subprocess.run(sys.argv[1:]).returncode)\n")
        p, heard = self.lab.run([sys.executable, "-c", hold, *self.home.argv("discover", "--json")],
                                self.home.environ(ON), [BRAVIA], cwd=self.home.root)
        self.assertEqual(json.loads(p.stdout), [BRAVIA_FOUND], p.stderr)
        self.assertNotIn(8765, {s[2] for s in heard["192.0.2.9"]["ssdp"]})

    def test_answers_that_come_late(self):
        # A search gives a device a second to answer (MX: 1), and some take a little longer
        got, _ = self.discover({**BRAVIA, "late": 1.5}, {**CHROMECAST, "late": 1.5})
        self.assertEqual(got, [BRAVIA_FOUND, CHROMECAST_FOUND])

    def test_a_device_heard_only_one_way(self):
        # A router that drops multicast, and a device that answers nothing else
        for way in ("multicast", "unicast"):
            with self.subTest(deaf_to=way):
                got, heard = self.discover({**BRAVIA, way: False}, {**CHROMECAST, way: False})
                self.assertEqual(got, [BRAVIA_FOUND, CHROMECAST_FOUND])
                self.assertNotIn(way, {s[0] for s in heard["192.0.2.9"]["ssdp"]})

    def test_a_current_tv_thats_gone_stops_it(self):
        # Like every command but setup, use and forget
        self.write('BEAM_TV=garage\nBEAM_TV_living="lg 192.0.2.10"\n')
        p, heard = self.run_in_lab("discover", devices=[BRAVIA])
        self.check(p, 2, "", "beam: no TV called 'garage' (known: living)\n", ("discover",))
        self.assertEqual(heard["192.0.2.9"]["ssdp"], [])


class GoOnly(DiscoverTestCase):
    """A request lost, or an answer later than discover.py waits (#186). discover.py fails all
    of these but the last, so they run against the Go beam only, once it has discovery (part
    A3). What they ask of it:

      - every search and the mDNS question go out at least twice, by multicast and to each
        address, the second more than DEAF after the first and within a second of it;
      - it reads the answers from its first request on, while it still sends;
      - it goes on listening for at least 3 s after its first request, and 1.7 s after its last.

    What the lab can't show is in discovery_lab.py: A3 needs unit tests for that."""

    @classmethod
    def setUpClass(cls):
        if not (GO and "discover" in GO_HAS):
            raise unittest.SkipTest("discover.py sends each search once and never again, so it can't find a device "
                                    "that lost it: for the Go beam's discovery (#103 part A3, #186)")
        super().setUpClass()

    DEAF = 0.15   # seconds after the first request of a kind: what's sent with it is lost too

    def test_every_request_is_sent_again(self):
        _, heard = self.discover(BRAVIA, CHROMECAST)
        for how in ("multicast", "unicast"):
            for st in (RENDERER, WEBOS, SAMSUNG, HEOS):
                with self.subTest(how=how, st=st):
                    self.assertGreaterEqual(sum(s[:2] == [how, st] for s in heard["192.0.2.9"]["ssdp"]), 2)
            with self.subTest(how=how, st="mDNS"):
                self.assertGreaterEqual(sum(q[0] == how for q in heard["192.0.2.14"]["mdns"]), 2)

    def test_the_first_of_each_request_lost(self):
        got, heard = self.discover({**BRAVIA, "deaf": self.DEAF}, {**CHROMECAST, "deaf": self.DEAF})
        self.assertEqual(got, [BRAVIA_FOUND, CHROMECAST_FOUND])
        self.assertIn("lost multicast", {s[0] for s in heard["192.0.2.9"]["ssdp"]})   # the first was lost
        self.assertIn("lost multicast", {s[0] for s in heard["192.0.2.14"]["mdns"]})

    def test_the_first_lost_by_a_device_that_hears_one_way_only(self):
        # Behind a firewall on this computer, only what's sent to a device's own address is answered
        for way in ("unicast", "multicast"):
            with self.subTest(deaf_to=way):
                got, _ = self.discover({**BRAVIA, "deaf": self.DEAF, way: False}, {**CHROMECAST, "deaf": self.DEAF, way: False})
                self.assertEqual(got, [BRAVIA_FOUND, CHROMECAST_FOUND])

    def test_the_first_lost_and_the_next_answered_late(self):
        got, _ = self.discover({**BRAVIA, "deaf": self.DEAF, "late": 1.5}, {**CHROMECAST, "deaf": self.DEAF, "late": 1.5})
        self.assertEqual(got, [BRAVIA_FOUND, CHROMECAST_FOUND])

    def test_an_answer_later_than_discover_py_waits(self):
        got, _ = self.discover({**BRAVIA, "late": 2.8}, {**CHROMECAST, "late": 2.8})
        self.assertEqual(got, [BRAVIA_FOUND, CHROMECAST_FOUND])

    def test_it_reads_while_it_still_sends(self):
        # Another device's answers fill the socket's buffer at once, and these two answer just
        # after, only the first time they're asked: read after the last request, both are lost
        busy = {**upnp("192.0.2.20", RENDERER, ""), "mdns": cast_answer(caps="2052"), "copies": "fill", "once": True}
        got, _ = self.discover(busy, {**BRAVIA, "late": 0.15, "once": True}, {**CHROMECAST, "late": 0.15, "once": True})
        self.assertEqual(got, [BRAVIA_FOUND, CHROMECAST_FOUND])


class TheLab(unittest.TestCase):
    """The lab's devices lose, delay and ignore what they're told to, shown with a searcher that
    asks again: GoOnly can't show it until there is one."""

    ASK = '''if 1:
        import json, socket, sys, time
        times, read_from, text, proto = json.loads(sys.argv[1])
        s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        s.settimeout(0.05)
        start, got = time.monotonic(), []
        while time.monotonic() < start + 2:
            if times and time.monotonic() >= start + times[0]:
                times.pop(0)
                s.sendto(bytes.fromhex(text), ("239.255.255.250", 1900) if proto == "ssdp" else ("224.0.0.251", 5353))
            if time.monotonic() < start + read_from:
                time.sleep(0.01)
                continue
            try:
                who = s.recvfrom(4096)[1][0]
                got.append([time.monotonic() - start, who])
            except TimeoutError:
                pass
        print(json.dumps(got))
    '''
    SEARCH = ('M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: "ssdp:discover"\r\nMX: 1\r\n'
              f"ST: {RENDERER}\r\n\r\n").encode()

    def ask(self, *devices, times=(0,), read_from=0, text=SEARCH, proto="ssdp"):
        """[[when, from whom]] for each answer, and how the first device heard each request."""
        p, heard = lab().run([sys.executable, "-c", self.ASK, json.dumps([times, read_from, text.hex(), proto])], {}, devices)
        self.assertEqual((p.returncode, p.stderr), (0, ""))
        return json.loads(p.stdout), [h[:2] for h in heard[devices[0]["ip"]][proto]]

    def test_a_first_round_lost_and_the_next_answered(self):
        got, heard = self.ask({**BRAVIA, "deaf": 0.4}, times=[0, 0.02, 0.9])
        self.assertEqual([h[0] for h in heard], ["lost multicast", "lost multicast", "multicast"])
        self.assertEqual(len(got), 1)
        self.assertGreater(got[0][0], 0.89)
        self.assertEqual(self.ask({**BRAVIA, "deaf": 0.4})[0], [])

    def test_a_late_answer(self):
        got, _ = self.ask({**BRAVIA, "late": 1})
        self.assertEqual(len(got), 1)
        self.assertGreater(got[0][0], 0.99)

    def test_an_answer_lost_to_a_full_buffer(self):
        busy, first = {**BRAVIA, "ip": "192.0.2.20", "copies": "fill"}, {**BRAVIA, "late": 0.15, "once": True}
        got, _ = self.ask(first, busy, times=[0, 0.5])
        self.assertEqual([ip for _, ip in got].count("192.0.2.9"), 1)
        got, _ = self.ask(first, busy, times=[0, 0.5], read_from=0.6)
        self.assertNotIn("192.0.2.9", {ip for _, ip in got})

    def test_what_a_device_ignores(self):
        for text in (b"HOST: 239.255.255.250:1900\r\n", b'"', b"MX: 1\r\n", b"ST: ", b"\r\n\r\n"):
            with self.subTest(without=text):
                got, heard = self.ask(BRAVIA, text=self.SEARCH.replace(text, b""))
                self.assertEqual((got, heard[0][1][:13]), ([], "not a search:"))
        for text in (CAST_QUESTION[:-4] + b"\0\x01\x80\x01", b"\0\0\x84\0" + CAST_QUESTION[4:]):
            with self.subTest(question=text):
                self.assertEqual(self.ask(CHROMECAST, text=text, proto="mdns"), ([], [["multicast", text.hex()]]))
        self.assertEqual(len(self.ask(CHROMECAST, text=CAST_QUESTION, proto="mdns")[0]), 1)


class HandedBack(DiscoverTestCase):
    """Until beam-core has it, the bash beam searches, beam-core beside it or not."""

    hands_back = True

    def test_the_bash_beam_does_it(self):
        runs = [self.run_in_lab("discover", "--json", devices=[BRAVIA, CHROMECAST], env=env)[0]
                for env in ({}, {"BEAM_NO_CORE": "1"})]
        self.assertEqual(json.loads(runs[0].stdout), [BRAVIA_FOUND, CHROMECAST_FOUND])
        self.assertEqual(runs[0].stdout, runs[1].stdout)
        self.assertEqual(len(self.home.ran(self.home.bash_log)), 2)


if __name__ == "__main__":
    unittest.main()
