"""A network of its own for `beam discover` and `beam setup`, with devices on it that can lose the
first request or answer late (test_beam_discover.py, test_beam_setup.py). Linux only.

Lab() starts this file in new user, network and mount namespaces (unshare, no root) that hold
only loopback and dummy interfaces on TEST-NET-1 (192.0.2.0/24, on no real network), with the
host's name-service sockets and its firewall's rules (/etc/ufw) hidden, and refuses to go on unless sealed_network.py finds it
sealed. That is why BEAM_NO_DISCOVERY can be off in there, and only there.

  lab.run(argv, env, devices)   puts the devices on the network, runs argv there, takes them
                                off, and returns what argv printed and what each device heard

A device is a dict; only "ip" is needed:

  ip          one of the addresses DEVICES has (its own interface carries it)
  ssdp        [{"st", "location", "server"}]: what it answers a search for. st is matched as
              a UPnP device does (ssdp:all too); a location that starts with / is on http_port
  pages       {path: body, or [status, body, {header: value}]}, served on http_port (49152)
  mdns        its answer to any mDNS question for _googlecast._tcp, as hex
  tcp         ports it just listens on
  multicast,  whether it hears requests sent that way (true)
  unicast
  deaf        seconds after the first request it's sent, of each protocol, in which it hears
              none: a first round of requests lost, however many packets that was
  late        seconds it takes to answer a search
  run         {"argv", "env", "ready"}: a simulator to run beside it, for as long as the command
              runs; it's ready when its first line has "ready" in it

What it heard is {"ssdp": [[how, st, the asker's port]], "mdns": [[how, the question as hex]],
"http": [paths], "tcp": {port: connections}}; how is "multicast" or "unicast", and a request
lost to `deaf` is there too, as "lost multicast" or "lost unicast".
"""
import contextlib
import ctypes
import heapq
import http.server
import json
import os
import pathlib
import re
import select
import shutil
import signal
import socket
import struct
import subprocess
import sys
import threading
import time

HERE = pathlib.Path(__file__).resolve()
sys.path[:0] = [str(HERE.parent), str(HERE.parents[1])]

SSDP, MDNS = ("239.255.255.250", 1900), ("224.0.0.251", 5353)
HTTP_PORT = 49152
# The networks: name, this computer's address on it, whether it's up. beam searches lan0 and
# lan1 only: the others are what docker, VPNs and an unplugged port leave on a computer
NETS = [("lan0", "192.0.2.1/27", True), ("lan1", "192.0.2.33/28", True), ("docker0", "192.0.2.49/28", True),
        ("tailscale0", "192.0.2.65/28", True), ("wg0", "192.0.2.81/28", True), ("eth9", "192.0.2.97/28", False)]
# Each device address has an interface of its own, as scripts/tv-emulator's devices do
DEVICES = {"lan0": [f"192.0.2.{n}" for n in range(9, 31)], "lan1": ["192.0.2.34"], "docker0": ["192.0.2.50"],
           "tailscale0": ["192.0.2.66"], "wg0": ["192.0.2.82"], "eth9": ["192.0.2.98"]}
SETUP = r'''
ip link set lo up
for net in $NETS; do
  IFS=, read -r name addr up <<EOT
$net
EOT
  ip link add "$name" type dummy
  ip addr add "$addr" dev "$name"
  [ "$up" = down ] || ip link set "$name" up multicast on
done
ip route add 224.0.0.0/4 dev lan0   # SSDP and mDNS
for ip in $DEVICES; do
  ip link add "tv${ip##*.}" type dummy
  ip addr add "$ip/32" dev "tv${ip##*.}"
  ip link set "tv${ip##*.}" up
done
for d in /run/avahi-daemon /run/dbus /run/systemd/resolve /run/nscd /run/mdnsd /etc/ufw; do
  if [ -d "$d" ]; then mount -t tmpfs tmpfs "$d"
  elif [ -e "$d" ]; then mount --bind /dev/null "$d"
  fi
done
exec "$@"
'''


class NoLab(Exception):
    """This system can't make the network (no user namespaces, say)."""


class Lab:
    """The network, from outside: one process in it that does what run() asks."""

    def __init__(self):
        import harness
        self.harness = harness
        if not (shutil.which("unshare") and shutil.which("ip")):
            raise NoLab("needs unshare (util-linux) and ip (iproute2)")
        env = {"PATH": os.environ["PATH"], "BEAM_NO_DISCOVERY": "1", "PYTHONDONTWRITEBYTECODE": "1",
               "NETS": " ".join(f"{n},{a},{'up' if up else 'down'}" for n, a, up in NETS),
               "DEVICES": " ".join(ip for ips in DEVICES.values() for ip in ips)}
        self.proc = subprocess.Popen(
            ["unshare", "--user", "--map-current-user", "--keep-caps", "--net", "--mount", "--", "sh", "-euc", SETUP,
             "sh", sys.executable, "-B", str(HERE)],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, env=env, text=True,
            start_new_session=True)
        harness.reap_on_exit(self.proc)
        first = self.proc.stdout.readline()
        if first != "ready\n":
            rest = first + (self.proc.stdout.read() if first != "" else "")
            self.close()
            if "not sealed" in rest:
                raise RuntimeError(f"the discovery lab refused to start: {rest.strip()}")
            raise NoLab(f"can't make a network namespace with dummy interfaces: {rest.strip() or 'no message'}")

    def run(self, argv, env, devices=(), timeout=60, cwd="/"):
        """(CompletedProcess with text, {ip: what that device heard})."""
        ask = {"argv": [str(a) for a in argv], "env": env, "devices": list(devices), "timeout": timeout, "cwd": str(cwd)}
        self.proc.stdin.write(json.dumps(ask) + "\n")
        self.proc.stdin.flush()
        line = self.proc.stdout.readline()
        try:
            got = json.loads(line)
        except ValueError:
            raise RuntimeError(f"the discovery lab broke: {line}{self.proc.stdout.read()}") from None
        if "error" in got:
            raise RuntimeError(f"the discovery lab: {got['error']}")
        return subprocess.CompletedProcess(ask["argv"], got["code"], got["out"], got["err"]), got["heard"]

    def close(self):
        self.proc.stdin.close()
        self.harness.stop_group(self.proc)
        self.proc.stdout.close()


# ---------- inside the network ----------

class Device:
    def __init__(self, spec, net):
        self.spec, self.ip, self.net = spec, spec["ip"], net
        self.port = spec.get("http_port", HTTP_PORT)
        self.heard = {"ssdp": [], "mdns": [], "http": [], "tcp": {}}
        self.first = {}
        self.udp, self.listeners, self.http, self.sim = {}, {}, None, None
        if spec.get("ssdp"):
            self.join("ssdp", SSDP)
        if spec.get("mdns"):
            self.join("mdns", MDNS)
        for port in spec.get("tcp", ()):
            self.listeners[port] = socket.create_server((self.ip, port), backlog=64)
            self.listeners[port].setblocking(False)
        if spec.get("pages"):
            self.http = http.server.ThreadingHTTPServer((self.ip, self.port), self.pages())
            self.http.daemon_threads = True
            threading.Thread(target=self.http.serve_forever, args=(0.05,), daemon=True).start()

    def start_sim(self):
        run = self.spec.get("run")
        if not run:
            return
        self.sim = subprocess.Popen(run["argv"], env=run["env"], stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                                    stderr=subprocess.STDOUT, start_new_session=True)
        line = self.sim.stdout.readline().decode(errors="replace")
        if run["ready"] not in line:
            raise RuntimeError(f"the simulator at {self.ip} didn't start: {line!r}")
        threading.Thread(target=self.sim.stdout.read, daemon=True).start()

    def join(self, proto, group):
        """A socket on the device's own address, which its answers come from, and one that hears
        the group on its network's interface (and no other: IP_MULTICAST_ALL off)."""
        own = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        own.bind((self.ip, group[1]))
        multi = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        multi.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        multi.setsockopt(socket.IPPROTO_IP, getattr(socket, "IP_MULTICAST_ALL", 49), 0)
        multi.bind(group)
        multi.setsockopt(socket.IPPROTO_IP, socket.IP_ADD_MEMBERSHIP,
                         struct.pack("4s4si", socket.inet_aton(group[0]), socket.inet_aton("0.0.0.0"),
                                     socket.if_nametoindex(self.net)))
        self.udp[proto] = own
        self.udp[f"{proto} multicast"] = multi

    def pages(self):
        device = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def do_GET(self):
                device.heard["http"].append(self.path)
                page = device.spec["pages"].get(self.path, [404, "", {}])
                status, body, headers = [200, page, {}] if isinstance(page, str) else page
                data = body.encode()
                self.send_response(status)
                for k, v in {"Content-Type": "text/xml", "Content-Length": str(len(data)), **headers}.items():
                    self.send_header(k, v)
                self.end_headers()
                try:
                    self.wfile.write(data)
                except OSError:   # it read as much as it wanted
                    pass
        return Handler

    def request(self, name, data, asker):
        """The answers to a request, [(when, socket, bytes, asker)]; notes that it was heard."""
        proto, _, how = name.partition(" ")
        how = how or "unicast"
        if not self.spec.get(how, True):
            return []
        now = time.monotonic()
        lost = now < self.first.setdefault(proto, now) + self.spec.get("deaf", 0)
        note = f"lost {how}" if lost else how
        when, out = now + self.spec.get("late", 0), self.udp[proto]
        if proto == "mdns":
            self.heard["mdns"].append([note, data.hex()])
            return [] if lost or b"\x0b_googlecast\x04_tcp\x05local\0" not in data else \
                [(when, out, bytes.fromhex(self.spec["mdns"]), asker)]
        text = data.decode(errors="replace")
        m = re.search(r"(?im)^st:[ \t]*(\S+)", text)
        if not text.startswith("M-SEARCH * HTTP/1.1\r\n") or not m:
            self.heard["ssdp"].append([note, f"not a search: {text!r}", asker[1]])
            return []
        self.heard["ssdp"].append([note, m.group(1), asker[1]])
        answers = []
        for a in self.spec["ssdp"]:
            if lost or m.group(1) not in (a["st"], "ssdp:all"):
                continue
            where = a.get("location", "")
            if where.startswith("/"):
                where = f"http://{self.ip}:{self.port}{where}"
            reply = ("HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nEXT:\r\n"
                     + (f"LOCATION: {where}\r\n" if where else "")
                     + f"SERVER: {a.get('server', 'Linux UPnP/1.0 lab/1.0')}\r\nST: {a['st']}\r\n"
                       f"USN: uuid:lab-{self.ip}::{a['st']}\r\n\r\n")
            answers.append((when, out, reply.encode(), asker))
        return answers

    def close(self):
        if self.sim:
            with contextlib.suppress(ProcessLookupError):
                os.killpg(self.sim.pid, signal.SIGKILL)
            self.sim.wait()
        for port, s in self.listeners.items():
            n = 0
            try:
                while True:
                    s.accept()[0].close()
                    n += 1
            except OSError:
                pass
            self.heard["tcp"][port] = n
            s.close()
        for s in self.udp.values():
            s.close()
        if self.http:
            self.http.shutdown()
            self.http.server_close()


def answer(devices, stop):
    """Hears requests and sends what they're answered with, when it's due, until stop is set."""
    socks = {s: (d, name) for d in devices for name, s in d.udp.items()}
    due, n = [], 0
    while not stop.is_set():
        wait = min(0.05, max(0.0, due[0][0] - time.monotonic())) if due else 0.05
        if not socks:
            stop.wait(wait)
            continue
        for s in select.select(list(socks), [], [], wait)[0]:
            data, asker = s.recvfrom(9000)
            device, name = socks[s]
            for when, *rest in device.request(name, data, asker):
                n += 1
                heapq.heappush(due, (when, n, rest))
        while due and due[0][0] <= time.monotonic():
            s, data, asker = heapq.heappop(due)[2]
            try:
                s.sendto(data, asker)
            except OSError:   # the asker has gone
                pass


def serve(ask):
    nets = {ip: net for net, ips in DEVICES.items() for ip in ips}
    devices, stop = [], threading.Event()
    air = None
    try:
        for spec in ask["devices"]:
            devices.append(Device(spec, nets[spec["ip"]]))
            devices[-1].start_sim()
        air = threading.Thread(target=answer, args=(devices, stop), daemon=True)
        air.start()
        p = subprocess.run(ask["argv"], stdin=subprocess.DEVNULL, capture_output=True, env=ask["env"], cwd=ask["cwd"],
                           timeout=ask["timeout"], check=False)
        got = {"code": p.returncode, "out": p.stdout.decode(errors="backslashreplace"),
               "err": p.stderr.decode(errors="backslashreplace")}
    finally:
        stop.set()
        if air:
            air.join()
        for d in devices:
            d.close()
    return got | {"heard": {d.ip: d.heard for d in devices}}


def drop_caps():
    """What runs here is an ordinary user's, as beam is: what it was given to set the network up
    (unshare --keep-caps) would let it write a read-only config."""
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.prctl(47, 4, 0, 0, 0):   # PR_CAP_AMBIENT, PR_CAP_AMBIENT_CLEAR_ALL
        sys.exit(f"can't drop the capabilities: {os.strerror(ctypes.get_errno())}")


def main():
    drop_caps()
    from sealed_network import why_not_sealed
    why = why_not_sealed()
    if why:
        sys.exit(f"not sealed: {why}")
    print("ready", flush=True)
    for line in sys.stdin:
        try:
            got = serve(json.loads(line))
        except Exception as e:   # said to the test, which fails with it; the network stays up
            got = {"error": repr(e)}
        print(json.dumps(got), flush=True)


if __name__ == "__main__":
    main()
