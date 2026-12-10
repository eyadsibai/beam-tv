"""Find TVs and speakers on the local network: LG webOS, Samsung Tizen, Android/Google TV,
any DLNA TV, and Sonos, Denon/Marantz (HEOS) and Yamaha (MusicCast) speakers.

Used by `beam discover` and `beam setup`. Stdlib only.

Two ways in, merged by address:
- SSDP (UPnP discovery), asked of every address on the subnet one by one as well as by
  multicast. A host firewall (ufw) drops replies to a multicast search, because they come
  from the TV's own address; a reply to a search sent to that address passes as related
  traffic, so the per-address sweep works with the firewall on.
- The TCP ports LG (3001), Samsung (8001) and Android TV (6466) use for their remote
  control, for TVs that don't answer SSDP.

How the speakers are told apart:
- HEOS (Denon, Marantz) answers a search for urn:schemas-denon-com:device:ACT-Denon:1,
  the search target Denon's "HEOS CLI Protocol Specification" (section 2, Connection)
  gives; Home Assistant's heos integration finds them by the same ST (its manifest.json).
- MusicCast (Yamaha) devices are MediaRenderers whose description carries Yamaha's
  <yamaha:X_device> block with <yamaha:X_yxcControlURL>/YamahaExtendedControl/v1/: the
  same check aiomusiccast's MusicCastDevice.check_yamaha_ssdp makes for Home Assistant's
  yamaha_musiccast integration (whose manifest matches manufacturer "Yamaha Corporation").
"""
import concurrent.futures
import html
import ipaddress
import json
import os
import re
import shutil
import socket
import subprocess
import time
import urllib.parse
import urllib.request

SSDP_ADDR = ("239.255.255.250", 1900)
# What we ask for: anything that plays video, plus the brand-specific services
SEARCH_TARGETS = (
    "urn:schemas-upnp-org:device:MediaRenderer:1",
    "urn:lge-com:service:webos-second-screen:1",
    "urn:samsung.com:device:RemoteControlReceiver:1",
    "urn:schemas-denon-com:device:ACT-Denon:1",   # HEOS
)
LG_PORT, SAMSUNG_PORT, ANDROID_PORT = 3001, 8001, 6466
MAX_DESCRIPTION = 256 * 1024  # a device description is a few KiB


SKIP_IFACES = ("docker", "br-", "veth", "virbr", "tailscale", "wg", "tun", "zt",
               "utun", "awdl", "llw", "gif", "stf", "anpi", "ap")


def parse_ifconfig(text):
    """`ifconfig` (macOS, BSD) as the `ip -j -4 addr` structure local_networks reads."""
    links, cur = [], None
    for line in text.splitlines():
        m = re.match(r"^(\S+?):? flags=[0-9a-fA-F]+<([^>]*)>", line)
        if m:
            cur = {"ifname": m.group(1), "flags": m.group(2).split(","), "addr_info": []}
            links.append(cur)
            continue
        m = re.match(r"^\s+inet (\d+\.\d+\.\d+\.\d+) netmask (0x[0-9a-f]+|\d+\.\d+\.\d+\.\d+)", line)
        if m and cur is not None:
            mask = m.group(2)
            bits = bin(int(mask, 16)).count("1") if mask.startswith("0x") else \
                ipaddress.ip_network(f"0.0.0.0/{mask}").prefixlen
            cur["addr_info"].append({"family": "inet", "local": m.group(1), "prefixlen": bits})
    return links


def interfaces():
    """The IPv4 interfaces, from `ip` on Linux or `ifconfig` elsewhere."""
    try:
        if shutil.which("ip"):
            return json.loads(subprocess.run(["ip", "-j", "-4", "addr"], capture_output=True, text=True,
                                             timeout=5, check=False).stdout or "[]")
        return parse_ifconfig(subprocess.run(["ifconfig"], capture_output=True, text=True,
                                             timeout=5, check=False).stdout)
    except (OSError, ValueError, subprocess.TimeoutExpired):
        return []


def local_networks(max_hosts=1024):
    """The IPv4 networks this machine is on (not loopback, docker or VPN), as (network, own ip).
    Larger ones are narrowed to the /24 around our address, to keep the sweep quick."""
    out = interfaces()
    nets = []
    for link in out:
        name = link.get("ifname", "")
        if name in ("lo", "lo0") or name.startswith(SKIP_IFACES):
            continue
        if "UP" not in link.get("flags", []):
            continue
        for a in link.get("addr_info", []):
            if a.get("family") != "inet":
                continue
            ip = a["local"]
            net = ipaddress.ip_network(f"{ip}/{a.get('prefixlen', 24)}", strict=False)
            if net.num_addresses > max_hosts:
                net = ipaddress.ip_network(f"{ip}/24", strict=False)
            if net.is_private and net.prefixlen < 31:
                nets.append((net, ip))
    return nets


def _msearch(st):
    return (f"M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\n"
            f"MX: 1\r\nST: {st}\r\n\r\n").encode()


def ssdp_sweep(nets, timeout=2.5):
    """{ip: {"location": url, "server": str, "st": set()}} for everything that answered."""
    found = {}
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.setsockopt(socket.IPPROTO_IP, socket.IP_MULTICAST_TTL, 2)
    # Some TVs (LG) answer from a random port, which a host firewall lets in only on a port
    # it allows from the TV: the casting port, once `beam firewall` has run.
    try:
        s.bind(("", int(os.environ.get("DLNA_PORT", "8765"))))
    except OSError:
        pass
    # Non-blocking: a send to an address nobody has waits on ARP, which over a whole
    # subnet adds up to many seconds.
    s.setblocking(False)
    try:
        for st in SEARCH_TARGETS:
            try:
                s.sendto(_msearch(st), SSDP_ADDR)
            except OSError:
                pass
            for net, own in nets:
                for host in net.hosts():
                    if str(host) != own:
                        try:
                            s.sendto(_msearch(st), (str(host), 1900))
                        except OSError:
                            pass
        s.settimeout(0.2)
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            try:
                data, (ip, _) = s.recvfrom(4096)
            except (TimeoutError, BlockingIOError):
                continue
            except OSError:
                continue
            text = data.decode(errors="ignore")
            entry = found.setdefault(ip, {"location": "", "server": "", "st": set()})
            loc = re.search(r"(?im)^location:\s*(\S+)", text)
            st = re.search(r"(?im)^st:\s*(\S+)", text)
            server = re.search(r"(?im)^server:\s*(.+?)\s*$", text)
            if st:
                entry["st"].add(st.group(1))
            if server:
                entry["server"] = server.group(1)
            # Prefer the description of the MediaRenderer (it lists AVTransport)
            if loc and (not entry["location"] or st and "MediaRenderer" in st.group(1)):
                entry["location"] = loc.group(1)
    finally:
        s.close()
    return found


def port_open(ip, port, timeout=0.6):
    try:
        with socket.create_connection((ip, port), timeout=timeout):
            return True
    except OSError:
        return False


def port_sweep(nets, ports=(LG_PORT, SAMSUNG_PORT, ANDROID_PORT)):
    """{ip: {ports open}} across the subnets."""
    targets = [(str(h), p) for net, own in nets for h in net.hosts() if str(h) != own for p in ports]
    found = {}
    with concurrent.futures.ThreadPoolExecutor(128) as pool:
        for (ip, port), ok in zip(targets, pool.map(lambda t: port_open(*t), targets), strict=True):
            if ok:
                found.setdefault(ip, set()).add(port)
    return found


def _clean(text):
    """Text from the network, safe to print: one line, no control or escape characters."""
    text = re.sub(r"\s+", " ", str(text or ""))
    return "".join(c for c in text if c.isprintable()).strip()


def _tag(xml, name):
    """The text of the first <name> element, its XML escapes undone ("Tom &amp; Jerry" is "Tom & Jerry")."""
    m = re.search(rf"<{name}>\s*(.*?)\s*</{name}>", xml, re.S)
    return _clean(html.unescape(m.group(1))) if m else ""


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None  # a redirect could lead off the device that answered


_opener = urllib.request.build_opener(_NoRedirect)


def description_url_ok(location, ip):
    """Only fetch a description from the device that answered, over http(s)."""
    try:
        u = urllib.parse.urlsplit(location)
        return u.scheme in ("http", "https") and u.hostname == ip
    except ValueError:
        return False


def describe(location, ip, timeout=3):
    """Name, maker, model and services from a UPnP device description at `location`, which
    must be on `ip`, the address whose SSDP reply gave it."""
    if not description_url_ok(location, ip):
        return {}
    try:
        with _opener.open(location, timeout=timeout) as r:
            xml = r.read(MAX_DESCRIPTION).decode(errors="ignore")
    except (OSError, ValueError):
        return {}
    # Sonos names itself "<ip> - <model> - RINCON_..."; its room name is what people know
    name = _tag(xml, "roomName") or _tag(xml, "friendlyName")
    name = re.sub(r"^\[(\w+)\]\s*", r"\1 ", name)  # "[LG] webOS TV OLED83C1PVA" -> "LG webOS TV ..."
    return {"name": name, "manufacturer": _tag(xml, "manufacturer"),
            "model": _tag(xml, "modelName") or _tag(xml, "modelDescription"),
            "av_transport": "AVTransport" in xml, "rendering_control": "RenderingControl" in xml,
            "heos": "urn:schemas-denon-com:device:ACT-Denon:1" in xml,
            "musiccast": bool(re.search(r"<yamaha:X_yxcControlURL>\s*/YamahaExtendedControl/v1/?\s*</yamaha:X_yxcControlURL>",
                                        xml))}


def samsung_info(ip, timeout=2):
    try:
        with _opener.open(f"http://{ip}:{SAMSUNG_PORT}/api/v2/", timeout=timeout) as r:
            info = json.loads(r.read(MAX_DESCRIPTION))
        d = info.get("device", {}) if isinstance(info, dict) else None
        if not isinstance(d, dict):
            return {}
        return {"name": _clean(d.get("name")), "model": _clean(d.get("modelName")), "manufacturer": "Samsung"}
    except (OSError, ValueError, RecursionError):  # RecursionError: a deeply nested body
        return {}


def classify(ip, ssdp, ports, desc):
    """kind: lg | samsung | androidtv | dlna (cast only), sonos | heos | musiccast (speakers),
    or None for anything else."""
    maker = (desc.get("manufacturer") or "").lower()
    sts = " ".join(ssdp.get("st", ())).lower()
    server = (ssdp.get("server") or "").lower()
    if "webos-second-screen" in sts or LG_PORT in ports and ("lg" in maker or "webos" in server):
        return "lg"
    if "lg electronics" in maker and desc.get("av_transport"):
        return "lg"
    # A Denon or Yamaha receiver is a MediaRenderer too: a speaker, not a TV to cast to
    if "urn:schemas-denon-com:device:act-denon:1" in sts or desc.get("heos"):
        return "heos"
    if desc.get("musiccast"):
        return "musiccast"
    if "samsung" in maker or "samsung.com" in sts or SAMSUNG_PORT in ports:
        return "samsung"
    if "sonos" in maker:
        return "sonos"
    if ANDROID_PORT in ports:  # Android TV Remote service (Google TV, Sony, Philips, TCL, Hisense, Shield, ...)
        return "androidtv"
    if desc.get("av_transport"):
        return "dlna"
    if LG_PORT in ports:  # webOS answers its remote port even when it skips SSDP
        return "lg"
    return None


def discover(timeout=2.5):
    """Every TV and speaker found, as dicts sorted TVs first: ip, kind, name, manufacturer,
    model, can_cast, can_control."""
    nets = local_networks()
    if not nets:
        return []
    with concurrent.futures.ThreadPoolExecutor(2) as pool:
        ssdp_f = pool.submit(ssdp_sweep, nets, timeout)
        ports_f = pool.submit(port_sweep, nets)
        ssdp, ports = ssdp_f.result(), ports_f.result()
    devices = []
    for ip in sorted(set(ssdp) | set(ports), key=lambda a: ipaddress.ip_address(a)):
        s, p = ssdp.get(ip, {}), ports.get(ip, set())
        desc = describe(s["location"], ip) if s.get("location") else {}
        kind = classify(ip, s, p, desc)
        if kind is None:
            continue
        if kind == "samsung" and not desc.get("name"):
            desc = {**desc, **samsung_info(ip)}
        if kind == "lg" and not desc.get("name"):
            desc = {**desc, "name": "LG webOS TV", "manufacturer": "LG"}
        if kind == "androidtv" and not desc.get("name"):
            desc = {**desc, "name": "Android/Google TV"}
        devices.append({
            "ip": ip, "kind": kind, "name": desc.get("name") or "", "manufacturer": desc.get("manufacturer") or "",
            "model": desc.get("model") or "",
            "can_cast": bool(desc.get("av_transport")) or kind in ("lg", "samsung"),
            "can_control": kind in ("lg", "samsung", "androidtv"),
        })
    order = {"lg": 0, "samsung": 0, "androidtv": 0, "dlna": 1, "sonos": 2, "heos": 2, "musiccast": 2}
    return sorted(devices, key=lambda d: order[d["kind"]])


if __name__ == "__main__":
    import sys
    found = discover()
    if "--json" in sys.argv:
        print(json.dumps(found, indent=2))
    else:
        for d in found:
            print(f"{d['ip']:<16} {d['kind']:<8} {d['name']}  {d['manufacturer']} {d['model']}".rstrip())
