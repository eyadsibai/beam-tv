"""What cast needs of DLNA/UPnP: finding a TV's player and speaking to it. (The dlna command is
beam-core's: core/internal/dlna.)"""
import ipaddress
import os
import re
import socket
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.realpath(__file__)))
import tvcommon  # noqa: E402

PORT = int(tvcommon.setting("DLNA_PORT", "8765"))
AVT = "urn:schemas-upnp-org:service:AVTransport:1"


def die(msg):
    sys.exit(f"dlna: {msg}")


def host_addresses(host):
    """The addresses host (a name or an IP) stands for, with host itself; just host when it doesn't resolve."""
    try:
        infos = socket.getaddrinfo(host, None, proto=socket.IPPROTO_TCP)
    except (OSError, UnicodeError):
        infos = []
    return {host} | {info[4][0] for info in infos}


def is_ip(host):
    try:
        ipaddress.ip_address(host)
        return True
    except ValueError:
        return False


# The most of any reply from the TV that dlna reads: far more than a real TV sends, so a
# reply that never ends can't fill the memory
REPLY_LIMIT = 256 * 1024


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    """Every request goes to the TV itself, so a redirect elsewhere isn't followed: it fails as the 3xx it is."""
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def fetch_description(url, timeout=5, limit=REPLY_LIMIT):
    with urllib.request.build_opener(_NoRedirect).open(url, timeout=timeout) as r:
        return r.read(limit).decode(errors="ignore")


def tv_url(url, addrs):
    """url, if it's http(s) on the TV itself; else None (a reply can't send us to a file or another machine)."""
    try:
        u = urllib.parse.urlsplit(url)
    except ValueError:
        return None
    return url if u.scheme in ("http", "https") and u.hostname in {a.lower() for a in addrs} else None


def find_service(host, st):
    """Unicast SSDP to the TV (a stateful firewall lets the reply in), then read its description."""
    addrs = host_addresses(host)
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try:  # TVs reply from a random port, so a firewall only lets the reply in on a known port
        s.bind(("", PORT))
    except OSError:
        pass  # in use (e.g. another dlna run); a random port works when the firewall allows it
    req = (f"M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\n"
           f"MX: 2\r\nST: {st}\r\n\r\n").encode()
    s.sendto(req, (host, 1900))
    deadline = time.monotonic() + 3
    try:
        while True:  # only the TV's reply counts; anything else on the LAN can send to this port
            left = deadline - time.monotonic()
            if left <= 0:
                raise TimeoutError
            s.settimeout(left)
            raw, src = s.recvfrom(4096)
            if src[0] in addrs:
                break
    except TimeoutError:
        s.close()
        die(f"{host} didn't answer DLNA discovery. Is the TV on? If it is, the firewall is\n"
            f"probably dropping the reply. Fix it once with:  beam firewall")
    s.close()
    data = raw.decode(errors="ignore")
    m = re.search(r"(?im)^location:\s*(\S+)", data)
    if not m:
        die("DLNA reply had no description URL")
    loc = tv_url(m.group(1), addrs)
    if not loc:
        die(f"the TV's description URL isn't on {host}: {m.group(1)[:200]}")
    try:
        xml = fetch_description(loc)
    except (OSError, ValueError) as e:
        die(f"couldn't read the TV's description at {loc[:200]} ({e})")
    for svc in re.findall(r"<service>(.*?)</service>", xml, re.S):
        if st in svc:
            ctrl = re.search(r"<controlURL>(.*?)</controlURL>", svc).group(1).strip()
            url = tv_url(urllib.parse.urljoin(loc, ctrl), addrs)
            if not url:
                die(f"the TV's control URL isn't on {host}: {ctrl[:200]}")
            return url
    die(f"the TV doesn't offer {st.split(':')[-2]}")


def soap(ctrl, service, action, args, timeout=10, soft=False):
    """Send one UPnP action. soft=True returns None on any failure instead of exiting."""
    body = "".join(f"<{k}>{v}</{k}>" for k, v in args.items())
    env = (f'<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" '
           f's:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>'
           f'<u:{action} xmlns:u="{service}">{body}</u:{action}></s:Body></s:Envelope>').encode()
    req = urllib.request.Request(ctrl, data=env, headers={
        "Content-Type": 'text/xml; charset="utf-8"', "SOAPAction": f'"{service}#{action}"'})
    try:
        with urllib.request.build_opener(_NoRedirect).open(req, timeout=timeout) as r:
            return r.read(REPLY_LIMIT).decode(errors="ignore")
    except urllib.error.HTTPError as e:
        if soft:
            return None
        die(f"TV rejected {action}: {e.read(REPLY_LIMIT).decode(errors='ignore')[:300]}")
    except OSError as e:
        if soft:
            return None
        die(f"TV didn't answer {action}: {e}")


def transport_state(ctrl):
    xml = soap(ctrl, AVT, "GetTransportInfo", {"InstanceID": 0}, timeout=5, soft=True) or ""
    m = re.search(r"<CurrentTransportState>(\w+)</CurrentTransportState>", xml)
    return m.group(1) if m else "?"


def hms(secs):
    secs = int(secs)
    return f"{secs // 3600}:{secs // 60 % 60:02}:{secs % 60:02}"


def secs(t):
    """'1:02:03' or '62' -> seconds; None when the TV says NOT_IMPLEMENTED or similar."""
    if re.fullmatch(r"\d+(\.\d+)?", t or ""):
        return int(float(t))
    m = re.fullmatch(r"(\d+):(\d\d):(\d\d)(\.\d+)?", (t or "").strip())
    return int(m[1]) * 3600 + int(m[2]) * 60 + int(m[3]) if m else None


def position(ctrl):
    """(elapsed, total) in seconds, either None when unknown."""
    xml = soap(ctrl, AVT, "GetPositionInfo", {"InstanceID": 0}, timeout=5, soft=True) or ""

    def get(tag):
        return (re.search(f"<{tag}>([^<]*)</{tag}>", xml) or [None, ""])[1]

    return secs(get("RelTime")), secs(get("TrackDuration"))
