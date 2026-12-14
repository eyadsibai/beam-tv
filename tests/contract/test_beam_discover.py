"""beam discover, against devices on a network of its own (discovery_lab.py); see
beam_harness.py. The search is beam-core's alone. With BEAM_IMPL=go beam-core does the rest of
the command too; without, the bash beam does, as for a config that only a shell reads.

These are the only contract tests that turn Beam's discovery on (BEAM_NO_DISCOVERY empty), and
only inside the lab: loopback and dummy interfaces on TEST-NET-1, which can't reach anything.
Linux only.

`beam setup` reads what `beam discover --json` prints, so its fields and their order are held
word for word.
"""
import atexit
import json
import os
import pathlib
import struct
import shutil
import signal
import subprocess
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import harness  # noqa: E402  (it sets BEAM_NO_DISCOVERY for every tool)
from beam_harness import BeamTestCase, skip_or_fail  # noqa: E402
from discovery_lab import NETS, OWN, Lab, NoLab  # noqa: E402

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


OWNS = {address.split("/")[0] for _, address, _ in NETS}   # this computer's addresses
# Another program on this computer: holds UDP ports, sharing them, while some searches run, and
# prints what those found and who sent something to each port
NEIGHBOUR = """if 1:
    import json, socket, subprocess, sys, time
    when, ports, beams, argv = sys.argv[1], json.loads(sys.argv[2]), int(sys.argv[3]), sys.argv[4:]
    def take():
        socks = {}
        for port in ports:
            s = socks[port] = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
            s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            if port == 8765:   # the lab's devices, which have the others too, share them by SO_REUSEADDR
                s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEPORT, 1)
            s.bind(("", port))
            s.setblocking(False)
            for group in {1900: ["239.255.255.250"], 5353: ["224.0.0.251"]}.get(port, []):
                s.setsockopt(socket.IPPROTO_IP, socket.IP_ADD_MEMBERSHIP, socket.inet_aton(group) + socket.inet_aton("192.0.2.1"))
        return socks
    if when == "casting":   # beam cast serves the video there, over TCP
        cast = socket.create_server(("", 8765))
    socks = take() if when == "before" else {}
    runs = [subprocess.Popen(argv, stdout=subprocess.PIPE) for _ in range(beams)]
    while when == "after" and ":223D " not in open("/proc/net/udp").read():   # 8765
        if runs[0].poll() is not None:
            sys.exit("the search never had the port")
        time.sleep(0.005)
    socks = socks or take()
    found = [json.loads(r.communicate()[0]) for r in runs]
    sent = {port: [] for port in socks}
    for port, s in socks.items():
        while True:
            try:
                sent[port].append(s.recvfrom(9000)[1][0])
            except BlockingIOError:
                break
    print(json.dumps({"found": found, "sent": sent}))
"""


# Runs a search, sends it a signal and prints how it ended
STOPPED = """if 1:
    import subprocess, sys, time
    p = subprocess.Popen(sys.argv[2:])
    time.sleep(1.5)
    p.send_signal(int(sys.argv[1]))
    print(p.wait())
"""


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


class SetUpAs(DiscoverTestCase):
    def test_a_speaker_of_any_kind_and_never_a_tv_at_its_address(self):
        self.write('BEAM_SPEAKER_den="heos 192.0.2.17 pid=5"\nBEAM_SPEAKER_study="musiccast 192.0.2.18"\n'
                   'BEAM_TV_wrong="lg 192.0.2.17"\nBEAM_SPEAKER_odd="heos 192.0.2.9"\n')
        got, _ = self.discover(BRAVIA, *(d for d in HOUSE if d["ip"] in ("192.0.2.17", "192.0.2.18")))
        self.assertEqual({d["ip"]: (d["kind"], d["setup_as"]) for d in got},
                         {"192.0.2.9": ("dlna", ""), "192.0.2.17": ("heos", "den"), "192.0.2.18": ("musiccast", "study")})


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

    def test_a_description_with_odd_headers(self):
        # A length that's wrong, twice there or no number, and a name with a space in it
        for headers in ({"Content-Length": "99999"}, {"Content-Length": "x"}, {"Content-Length": "-1"}, {"Content-length": "7, 7"},
                        {"X Y": "z"}, {"Transfer-Encoding": "identity"}):
            with self.subTest(headers=headers):
                got, _ = self.discover(upnp("192.0.2.9", RENDERER, [200, description("Bravia", "Sony", "KD-55"), headers]))
                self.assertEqual(got, [BRAVIA_FOUND])

    def test_long_names_are_cut(self):
        got, _ = self.discover(upnp("192.0.2.9", RENDERER, description("n" * 200, "m" * 200, "o" * 200)),
                               {"ip": "192.0.2.11", "http_port": 8001,
                                "pages": {"/api/v2/": json.dumps({"device": {"name": "s" * 200, "modelName": "t" * 200}})}})
        self.assertEqual(got, [found("192.0.2.11", "samsung", "s" * 128, "Samsung", "t" * 128, can_control=True),
                               found("192.0.2.9", "dlna", "n" * 128, "m" * 128, "o" * 128)])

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

    def test_nowhere_to_write_the_list(self):
        for args in (("discover",), ("discover", "--json")):
            with self.subTest(args=args):
                p, _ = self.lab.run(["bash", "-c", '"$@" >/dev/full', "bash", *self.home.argv(*args)],
                                    self.home.environ(ON), [BRAVIA], cwd=self.home.root)
                self.assertEqual(p.returncode, 1, p.stderr)
                self.assertIn("no space left on device", p.stderr.lower())

    def test_stopped(self):
        for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            with self.subTest(sig=sig.name):
                self.home.log.unlink(missing_ok=True)
                p, _ = self.lab.run([sys.executable, "-B", "-c", STOPPED, str(int(sig)), *self.home.argv("discover")],
                                    self.home.environ(ON), [BRAVIA], cwd=self.home.root)
                self.assertEqual((p.stdout, p.stderr), (f"{-sig}\n", SEARCHING))
                (line,) = self.home.ran(self.home.log)
                self.assertRegex(line, rf" beam ERROR \[\d+\] discover: exit {128 + sig} in \d\.\d\ds")

    def test_the_switch_keeps_every_packet_home(self):
        for devices in ([], HOUSE):
            p, heard = self.run_in_lab("discover", "--json", devices=devices, env={"BEAM_NO_DISCOVERY": "1"})
            self.check(p, 0, "[]\n", SEARCHING + "discover: not searching the network (BEAM_NO_DISCOVERY is set)\n",
                       ("discover", "--json"))
            for ip, h in heard.items():
                self.assertEqual((h["ssdp"], h["mdns"], h["http"], set(h["tcp"].values()) - {0}), ([], [], [], set()), ip)

    def test_the_search_comes_from_the_casting_port(self):
        # The port `beam firewall` opens for the TV: a firewall lets an answer to it in
        for env, conf, port in (({}, "", 8765), ({"DLNA_PORT": "8799"}, "", 8799), ({}, "DLNA_PORT=8798\n", 8798),
                                ({"DLNA_PORT": "8799"}, "DLNA_PORT=8798\n", 8798)):
            with self.subTest(port=port):
                self.write(conf)
                got, heard = self.discover(BRAVIA, env=env)
                self.assertEqual({s[2] for s in heard["192.0.2.9"]["ssdp"]}, {port})
                self.assertEqual(got, [BRAVIA_FOUND])

    def beside(self, when, *ports, beams=1, devices=({**BRAVIA, "late": 0.5}, {**CHROMECAST, "late": 0.5}), env=ON):
        """What each of some searches finds with another program at these ports, which shares them
        with any that will, and what that program was sent there. It's there before the search,
        or takes them once the search has the casting port ("after")."""
        p, heard = self.lab.run([sys.executable, "-B", "-c", NEIGHBOUR, when, json.dumps(ports), str(beams),
                                 *self.home.argv("discover", "--json")], self.home.environ(env),
                                devices, cwd=self.home.root)
        self.assertEqual(p.returncode, 0, p.stderr)
        got = json.loads(p.stdout)
        self.said = p.stderr
        return got["found"], got["sent"], {s[2] for d in heard.values() for s in d["ssdp"]}

    def test_another_program_has_the_casting_port(self):
        # The search goes out from another port, and what's meant for either stays its own
        found_, sent, asked_from = self.beside("before", 8765)
        self.assertEqual((found_, sent), ([[BRAVIA_FOUND, CHROMECAST_FOUND]], {"8765": []}))
        self.assertNotIn(8765, asked_from)
        self.assertEqual(self.said, SEARCHING)
        self.assertNotIn("UDP", self.home.log.read_text())

    def test_nothing_found_while_another_program_has_the_casting_port(self):
        # A firewall lets an LG TV answer there only, so it's said, and kept with the log's DEBUG lines
        found_, _, _ = self.beside("before", 8765, devices=(), env={**ON, "BEAM_LOG_DEBUG": "1"})
        self.assertEqual(found_, [[]])
        self.assertEqual(self.said, SEARCHING + "beam: another program has UDP port 8765, which the search uses: "
                         "a firewall may have hidden an LG TV\n")
        self.assertIn("DEBUG", self.home.log.read_text())
        self.assertIn("discover: another program has UDP port 8765, so the search went out from any free one\n", self.home.log.read_text())

    def test_beam_cast_is_serving_a_video(self):
        found_, _, asked_from = self.beside("casting")
        self.assertEqual((found_, asked_from), ([[BRAVIA_FOUND, CHROMECAST_FOUND]], {8765}))

    def test_another_program_takes_the_casting_port_meanwhile(self):
        found_, sent, asked_from = self.beside("after", 8765)
        self.assertEqual((found_, sent, asked_from), ([[BRAVIA_FOUND, CHROMECAST_FOUND]], {"8765": []}, {8765}))

    def test_beside_a_media_server_and_a_browser(self):
        # They listen where searches go to, and share those ports: no answer to ours comes there
        for when in ("before", "after"):
            with self.subTest(when=when):
                found_, sent, asked_from = self.beside(when, 1900, 5353)
                self.assertEqual((found_, asked_from), ([[BRAVIA_FOUND, CHROMECAST_FOUND]], {8765}))
                self.assertLessEqual({x for port in sent.values() for x in port}, OWNS)   # only the questions

    def test_two_searches_at_once(self):
        found_, _, asked_from = self.beside("before", beams=2)
        self.assertEqual(found_, [[BRAVIA_FOUND, CHROMECAST_FOUND]] * 2)
        self.assertIn(8765, asked_from)
        self.assertGreater(len(asked_from), 1)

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


class OneAddress(DiscoverTestCase):
    """beam setup <address> asks that address alone, and one behind a router too."""
    runs_bash = True

    def look(self, ip, *devices):
        p, heard = self.lab.run([self.home.beam_path.with_name("beam-core"), "discover", ip], self.home.environ(ON), devices,
                                cwd=self.home.root)
        self.assertEqual((p.returncode, p.stderr), (0, ""))
        return [d["ip"] for d in json.loads(p.stdout)], heard

    def test_behind_a_router(self):
        far = {**BRAVIA, "ip": "192.0.2.50"}
        got, heard = self.look("192.0.2.50", far, BRAVIA)
        self.assertEqual(got, ["192.0.2.50"])
        self.assertEqual({s[0] for s in heard["192.0.2.50"]["ssdp"]}, {"unicast"})
        self.assertEqual(heard["192.0.2.9"]["ssdp"], [])

    def test_set_up_behind_a_router(self):
        (self.home.bin / "cec-client").unlink()   # setup looks for a TV on HDMI-CEC too
        p, _ = self.run_in_lab("setup", "192.0.2.50", devices=[{**BRAVIA, "ip": "192.0.2.50"}])
        self.assertIn("='dlna 192.0.2.50'\n", self.home.config.read_text(), (p.stdout, p.stderr))

    def test_on_this_network(self):
        # By multicast too, for a TV that answers only that; what else answers it isn't asked for
        got, heard = self.look("192.0.2.9", {**BRAVIA, "unicast": False}, CHROMECAST)
        self.assertEqual(got, ["192.0.2.9"])
        self.assertEqual({q[0] for q in heard["192.0.2.14"]["mdns"]}, {"multicast"})

    def test_nobody_to_ask(self):
        # This computer's own, a public address and one no TV has
        for ip in (OWN, "203.0.113.9", "192.0.2.30", "192.0.2.255"):
            with self.subTest(ip=ip):
                self.assertEqual(self.look(ip, BRAVIA)[0], [])


    def test_not_an_address(self):
        # Said at once, and nobody's asked
        for given in ("tv.local", "192.0.2.070", "192.0.2.9 192.0.2.14"):
            with self.subTest(given=given):
                p, heard = self.run_in_lab("setup", given, devices=[BRAVIA])
                self.assertEqual((p.returncode, p.stdout, p.stderr), (
                    1, "",
                    f"beam: '{given}' isn't an address Beam can ask; give the TV's in numbers, like 192.168.1.20\n"))
                self.assertEqual((heard["192.0.2.9"]["ssdp"], heard["192.0.2.9"]["mdns"]), ([], []))

    def test_spaces_around_it(self):
        (self.home.bin / "cec-client").unlink()
        p, _ = self.run_in_lab("setup", " 192.0.2.9 ", devices=[BRAVIA])
        self.assertIn("='dlna 192.0.2.9'\n", self.home.config.read_text(), (p.stdout, p.stderr))


class AsksAgain(DiscoverTestCase):
    """A request lost, or an answer that comes late (#186). What they ask of a search:

      - every search and the mDNS question go out at least twice, by multicast and to each
        address, the second more than DEAF after the first and within a second of it;
      - it reads the answers from its first request on, while it still sends;
      - it goes on listening for at least 3 s after its first request, and 1.7 s after its last.

    What the lab can't show is in discovery_lab.py: core/internal/shared/discover's own tests have it."""

    DEAF = 0.15   # seconds after the first request of a kind: what's sent with it is lost too

    def test_every_request_is_sent_again(self):
        _, heard = self.discover(BRAVIA, CHROMECAST)
        for how in ("multicast", "unicast"):
            for st in (RENDERER, WEBOS, SAMSUNG, HEOS):
                with self.subTest(how=how, st=st):
                    self.assertEqual(sum(s[:2] == [how, st] for s in heard["192.0.2.9"]["ssdp"]), 3)
            with self.subTest(how=how, st="mDNS"):
                self.assertEqual(sum(q[0] == how for q in heard["192.0.2.14"]["mdns"]), 3)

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

    def test_an_answer_that_comes_very_late(self):
        got, _ = self.discover({**BRAVIA, "late": 2.8}, {**CHROMECAST, "late": 2.8})
        self.assertEqual(got, [BRAVIA_FOUND, CHROMECAST_FOUND])

    def test_it_reads_while_it_still_sends(self):
        # Another device's answers fill the socket's buffer at once, and these two answer just
        # after, only the first time they're asked: read after the last request, both are lost
        busy = {**upnp("192.0.2.20", RENDERER, ""), "mdns": cast_answer(caps="2052"), "copies": "fill", "once": True}
        got, _ = self.discover(busy, {**BRAVIA, "late": 0.15, "once": True}, {**CHROMECAST, "late": 0.15, "once": True})
        self.assertEqual(got, [BRAVIA_FOUND, CHROMECAST_FOUND])


# A network, sealed as the lab's is, with nobody on it
NOBODY = """
ip link set lo up
ip link add lan0 type dummy
ip addr add 192.0.2.1/25 dev lan0
ip link set lan0 up arp on multicast on
for d in /run/avahi-daemon /run/dbus /run/systemd/resolve /run/nscd /run/mdnsd; do
  if [ -d "$d" ]; then mount -t tmpfs tmpfs "$d"
  elif [ -e "$d" ]; then mount --bind /dev/null "$d"
  fi
done
exec "$@"
"""
# Runs a search there, and prints how many UDP packets went out
COUNT = """if 1:
    import os, subprocess, sys
    sys.path.insert(0, sys.argv[1])
    from sealed_network import why_not_sealed
    if why_not_sealed():
        sys.exit(f"not sealed: {why_not_sealed()}")
    def sent():
        with open("/proc/net/snmp") as f:
            return int([line for line in f if line.startswith("Udp:")][1].split()[4])
    before = sent()
    subprocess.run(sys.argv[2:], env={**os.environ, "BEAM_NO_DISCOVERY": ""}, check=True)
    print(sent() - before)
"""


class NoNetwork(DiscoverTestCase):
    def test_it_says_so(self):
        # In the lab's network, in one of its own without even loopback
        p, _ = self.lab.run([shutil.which("unshare"), "--user", "--net", "--", *self.home.argv("discover", "--json")],
                            self.home.environ(ON), cwd=self.home.root)
        self.check(p, 0, "[]\n", SEARCHING + "beam: this computer isn't on a home network now (no Wi-Fi or cable with a private "
                   "address)\n", ("discover", "--json"))


class WithoutTheCore(DiscoverTestCase):
    runs_bash = True

    def test_it_says_how_to_get_it(self):
        # Before anything is asked or written
        core = self.home.beam_path.with_name("beam-core")
        core.unlink()
        why = (f"in beam-core, which isn't installed beside {self.home.beam_path}; install Go "
               "and run ./install.sh in the checkout, or install Beam's package\n")
        search = "beam: the searches of the network are "
        for args, err in ((("discover",), SEARCHING + search), (("discover", "--json"), SEARCHING + search),
                          (("setup",), "beam: beam setup is "), (("firewall",), "beam: beam firewall is "),
                          (("wait-tv",), "beam: beam wait-tv is ")):
            with self.subTest(args=args):
                p = subprocess.run(self.home.argv(*args), env=self.home.environ(), input="y\n" * 9, capture_output=True, text=True,
                                   timeout=60, check=False)
                self.assertEqual((p.returncode, p.stdout, p.stderr), (1, "", err + why))
                self.assertEqual(self.home.config.exists() and self.home.config.read_text(), self.before)

    def setUp(self):
        super().setUp()
        self.before = self.home.config.exists() and self.home.config.read_text()


class Nobody(DiscoverTestCase):
    def test_every_address_of_a_network_where_nobody_answers(self):
        # What's sent to an address nobody has stays in the socket's buffer while the system asks
        # who has it, so one socket can't ask a whole network. The lab's interfaces don't ask
        # (a dummy sends everything at once), so this is a network of its own, whose does. Of 126
        # addresses: enough to fill one socket, and few of the system's list of neighbours, which
        # it counts for all networks together, this computer's real one too
        env = self.home.environ()
        env.update(BEAM_NO_DISCOVERY="1", PATH=env["PATH"] + os.pathsep + os.environ["PATH"])   # unshare and sh, too
        p = subprocess.run(["unshare", "--user", "--map-root-user", "--net", "--mount", "--", "sh", "-euc", NOBODY, "sh",
                            sys.executable, "-B", "-c", COUNT, str(harness.ROOT / "tests"), *self.home.argv("discover", "--json")],
                           env=env, capture_output=True, text=True, timeout=60,
                           check=False)
        self.assertEqual((p.returncode, p.stderr), (0, SEARCHING))
        found, sent = p.stdout.split()
        self.assertEqual(found, "[]")
        # Three times, every address but this computer's own, and the multicast: four searches and a question
        self.assertEqual(int(sent), 3 * (4 + 1) * (125 + 1))


class TheLab(unittest.TestCase):
    """The lab's devices lose, delay and ignore what they're told to, shown with a searcher that
    asks again: AsksAgain alone couldn't tell which part failed."""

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


if __name__ == "__main__":
    unittest.main()
