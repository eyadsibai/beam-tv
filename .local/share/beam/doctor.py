"""beam doctor: check the whole setup once and say what to fix.

Read-only. It never powers, wakes or shows anything on a TV: it looks at the config,
the pairing keys, the tools on PATH, whether each TV and speaker answers on its port,
the casting service and the firewall, and on Linux the wireless screen's pieces.

    python3 doctor.py [--json]

Prints one line per check (✓ fine, ! worth knowing, ✗ needs fixing, - skipped) with
the fix, and exits 1 when any check failed. --json prints {"ok", "checks": [...]}.
"""

import concurrent.futures
import glob
import grp
import ipaddress
import json
import os
import pathlib
import re
import shlex
import shutil
import socket
import subprocess
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import tvcommon  # noqa: E402

TIMEOUT = 1.5  # seconds per network check
# The ports each kind of TV answers on while it's on (the first that answers wins)
TV_PORTS = {"lg": (3001, 3000), "samsung": (8002, 8001), "androidtv": (6466,), "chromecast": (8009,)}
SONOS_PORT = 1400
# The port each kind of speaker is controlled on: Sonos's UPnP, the HEOS CLI, MusicCast's HTTP
SPEAKER_PORTS = {"sonos": SONOS_PORT, "heos": 1255, "musiccast": 80}
OK, WARN, FAIL, SKIP = "ok", "warn", "fail", "skip"
MARKS = {OK: "✓", WARN: "!", FAIL: "✗", SKIP: "-"}


ANDROIDTV_PORT_FIELDS = ("api_port", "pair_port")


def port_field(tv, key):
    """An Android TV's api_port= or pair_port=: the number, None when unset, ValueError when
    it isn't a port (beam refuses to connect then, so the doctor says so)."""
    v = str(tv.get(key) or "")
    if not v:
        return None
    if not re.fullmatch(r"[0-9]{1,5}", v) or not 0 < int(v) < 65536:
        raise ValueError(f"{key}={v} isn't a port number")
    return int(v)


def tv_ports(tv):
    """The ports that answer for this TV: its kind's, or an Android TV's api_port= (an emulator).
    None for an Android TV whose configured port isn't one: there's nothing right to knock on."""
    if tv.get("kind") == "androidtv":
        try:
            port = port_field(tv, "api_port")
        except ValueError:
            return None
        if port:
            return (port,)
    return TV_PORTS.get(tv.get("kind"), ())


# ---------- what the checks look at; tests replace these ----------

def which(name):
    return shutil.which(name)


def port_open(host, port, timeout=TIMEOUT):
    try:
        with socket.create_connection((host, port), timeout=timeout):
            return True
    except OSError:
        return False


def run(argv, timeout=10, env=None):
    """(exit status, output) of a read-only command; (None, why) when it can't run."""
    try:
        p = subprocess.run(argv, check=False, capture_output=True, text=True, timeout=timeout,
                           env=None if env is None else os.environ | env)
    except (OSError, subprocess.SubprocessError) as e:
        return None, str(e)
    return p.returncode, (p.stdout + p.stderr).strip()


SYS_TTY = "/sys/class/tty"
PULSE_EIGHT = "2548"   # CEC_VID in libcec's src/libcec/adapter/Pulse-Eight/USBCECAdapterDetection.cpp


def usb_vendor(tty):
    """The USB vendor id of the device behind /dev/<tty>, or "": its interface's parent in sysfs."""
    try:
        return pathlib.Path(SYS_TTY, tty, "device", "..", "idVendor").read_text().strip().lower()
    except OSError:
        return ""


def cec_devices():
    """The device files a CEC adapter shows up as: the kernel's /dev/cec*, and the serial
    ports of Pulse-Eight USB adapters (not every /dev/ttyACM*: modems and boards are too)."""
    acm = [d for d in glob.glob("/dev/ttyACM[0-9]*") if usb_vendor(os.path.basename(d)) == PULSE_EIGHT]
    return sorted(glob.glob("/dev/cec[0-9]*") + acm)


def present(path):
    return os.path.exists(path)


def can_use(path):
    return os.access(path, os.R_OK | os.W_OK)


def group_of(path):
    try:
        return grp.getgrgid(os.stat(path).st_gid).gr_name
    except (OSError, KeyError):
        return ""


def python_version():
    return sys.version_info[:2]


def is_linux():
    return sys.platform.startswith("linux")


def cast_socket():
    """Where cast listens: the same folder cast itself uses. SystemExit when that folder
    isn't safe to use (cast refuses it too)."""
    return pathlib.Path(tvcommon.runtime_dir("cast")) / "control.sock"


def ufw_rules():
    """The ufw rules when ufw is running and they can be read; "" when it isn't running;
    None when it's running but the rules can't be read."""
    if not which("ufw") or not which("systemctl") or run(["systemctl", "is-active", "-q", "ufw"])[0] != 0:
        return ""
    try:
        return pathlib.Path("/etc/ufw/user.rules").read_text()
    except OSError:
        return None


# ---------- the checks ----------

class Report:
    def __init__(self):
        self.checks = []

    def add(self, group, status, title, detail="", fix=""):
        self.checks.append({"group": group, "status": status, "title": title, "detail": detail, "fix": fix})

    @property
    def ok(self):
        return all(c["status"] != FAIL for c in self.checks)


def check_tools(r):
    v = python_version()
    if v >= (3, 11):
        r.add("tools", OK, f"python {v[0]}.{v[1]}")
    else:
        r.add("tools", FAIL, f"python {v[0]}.{v[1]}", "Beam needs Python 3.11 or newer",
              "install a newer python3")
    for name, why in (("uv", "runs the TV tools"), ("jq", "reads the tools' JSON")):
        if which(name):
            r.add("tools", OK, name)
        else:
            r.add("tools", FAIL, name, f"not installed; it {why}", f"install {name}")
    for name, why in (("ffmpeg", "casting needs it"), ("yt-dlp", "casting web links and YouTube search need it")):
        if which(name):
            r.add("tools", OK, name)
        else:
            r.add("tools", WARN, name, f"not installed; {why}", f"install {name}")


REBUILD_CORE = "./install.sh in Beam's checkout (it needs Go), or update Beam's package"


def core_path():
    """beam-core, beside beam (BEAM_CORE_BIN names another, as for beam)."""
    if os.environ.get("BEAM_CORE_BIN"):
        return pathlib.Path(os.environ["BEAM_CORE_BIN"])
    return pathlib.Path(os.path.realpath(__file__)).parent.parent.parent / "bin" / "beam-core"


def wanted_api():
    """What the bash beam needs of beam-core (its BEAM_CORE_API, which beam doctor passes on;
    else read from the beam beside this), or None."""
    if (os.environ.get("BEAM_CORE_API") or "").isdigit():
        return int(os.environ["BEAM_CORE_API"])
    try:
        text = (pathlib.Path(os.path.realpath(__file__)).parent.parent.parent / "bin" / "beam").read_text()
    except OSError:
        return None
    m = re.search(r"(?m)^BEAM_CORE_API=(\d+)$", text)
    return int(m.group(1)) if m else None


def core_state():
    """(path, what beam-core --api says, why it can't run): the API is 0 for one from before
    beam-core --api, None when it isn't there or can't run."""
    path = core_path()
    if not (path.is_file() and os.access(path, os.X_OK)):
        return path, None, "not installed"
    try:
        p = subprocess.run([str(path), "--api"], check=False, capture_output=True, text=True, timeout=10)
    except (OSError, subprocess.SubprocessError) as e:
        return path, None, f"can't run ({e})"
    out = p.stdout.strip()
    return path, int(out) if p.returncode == 0 and out.isdigit() else 0, ""


def check_core(r, tvs, spk):
    """beam-core: there, runs, and from the same Beam as beam (the same API)."""
    path, api, why = core_state()
    needed = bool(spk) or any(t.get("kind") in ("lg", "samsung", "cec", "androidtv", "chromecast") for t in tvs.values())
    if api is None:
        r.add("tools", FAIL if needed else WARN, "beam-core",
              f"{why}: {path}; an LG, Samsung, Android, Google Cast or HDMI-CEC TV's and a speaker's commands are in it",
              f"install Go, then {REBUILD_CORE}")
        return
    want = wanted_api()
    if want is not None and api != want:
        r.add("tools", WARN, "beam-core", f"from a different Beam than beam (it offers {api}, beam needs {want}): "
              "what it lacks fails", REBUILD_CORE)
        return
    r.add("tools", OK, "beam-core")


def check_config(r):
    """The config, the TV commands go to, and the keys' permissions. Returns (settings, tvs, speakers)."""
    conf = tvcommon.config_file()
    if conf.exists() and not os.access(conf, os.R_OK):
        r.add("config", FAIL, "config", f"{conf} isn't readable", f"chmod u+r {conf}")
        return {}, {}, {}
    # Without migrating: that writes, and the doctor changes nothing
    s = tvcommon.settings(migrate_first=False)
    if tvcommon.needs_migration():
        r.add("config", WARN, "old settings", "~/.config/media, lgtv or samsungtv haven't been brought over to "
              f"{tvcommon.config_dir()} yet, so what's below may be missing TVs or keys",
              "beam tvs   (copies them over once; the old files stay)")
    tvs, spk = tvcommon.tvs(s), tvcommon.all_speakers(s)
    if not tvs:
        r.add("config", FAIL, "a TV", f"no TV set up in {conf}", "beam setup")
    else:
        r.add("config", OK, "config", f"{len(tvs)} TV{'s' * (len(tvs) != 1)}, "
              f"{len(spk)} speaker{'s' * (len(spk) != 1)}")
        try:
            tv = tvcommon.resolve_tv(s=s)
            r.add("config", OK, "commands go to", tv["name"])
        except LookupError as e:
            fix = "beam use <tv>   (see: beam tvs)"
            if os.environ.get("BEAM_TV"):
                fix += "; BEAM_TV is set in the environment or by -t"
            r.add("config", FAIL, "commands go to", str(e).strip("'"), fix)
    for name, tv in tvs.items():
        if tv.get("kind") not in ("lg", "samsung", "androidtv", "chromecast", "dlna", "cec"):
            r.add("config", FAIL, name, f"unknown kind {tv.get('kind')!r}", "use lg, samsung, androidtv, chromecast, dlna or cec")
        elif not tv.get("host"):
            r.add("config", FAIL, name, "no address", "beam setup")
        elif tv.get("cast") and tv["cast"].lower() not in ("0", "no", "off", "false", "dlna") \
                and tv.get("kind") != "androidtv":
            r.add("config", WARN, name, f"cast= is ignored on a {tv.get('kind')} TV (only androidtv takes it)",
                  f"remove cast= from BEAM_TV_{name}")
        if tv.get("kind") == "androidtv":
            for key in ANDROIDTV_PORT_FIELDS:
                try:
                    port_field(tv, key)
                except ValueError as e:
                    r.add("config", FAIL, name, f"{e}, so beam won't connect",
                          f"set {key}= to a port from 1 to 65535 in {conf}, or remove it for the usual one")
        linked = tvcommon.linked_speaker(tv)
        if linked and linked not in spk:
            r.add("config", FAIL, name, f"linked to a speaker that isn't set up: {linked}",
                  f"beam -t {name} link <speaker|none>")
    for name, sp in spk.items():
        if sp.get("kind") not in SPEAKER_PORTS:
            r.add("config", FAIL, f"speaker {name}", f"unknown kind {sp.get('kind')!r}", "use sonos, heos or musiccast")
        elif not sp.get("host"):
            r.add("config", FAIL, f"speaker {name}", "no address", "beam setup")
        elif speaker_port(sp) is None:
            r.add("config", FAIL, f"speaker {name}", f"port={sp.get('port')} isn't a port (1-65535)",
                  f"fix or remove port= in BEAM_SPEAKER_{name}")
    check_scene_names(r)
    keys = tvcommon.config_dir() / "keys"
    loose = [f.name for f in sorted(keys.glob("*")) if f.is_file() and f.stat().st_mode & 0o077]
    if loose:
        r.add("config", FAIL, "pairing keys", f"others can read {', '.join(loose)}", f"chmod 600 {keys}/*")
    return s, tvs, spk


def check_scene_names(r):
    """A scene called like a beam command can't be run by its name."""
    d = tvcommon.config_dir() / "scenes"
    for f in sorted(d.glob("*")) if d.is_dir() else []:
        if not f.is_file():
            continue
        fix = f"mv {shlex.quote(str(f))} {shlex.quote(str(f) + '-scene')}   (then: beam {f.name}-scene)"
        if f.name == "youtube":   # beam youtube alone still runs it
            r.add("config", WARN, "scene youtube", "`beam youtube` is a beam command; with nothing after it, it "
                  "still runs the scene, but beam web and the MCP server hide it", fix)
        elif f.name in tvcommon.COMMAND_WORDS:
            r.add("config", WARN, f"scene {f.name}", f"`beam {f.name}` is a beam command, so it runs instead "
                  "(the bar's and the Mac app's scene buttons too), and beam web and the MCP server hide the scene", fix)


def tv_paired(tv):
    """True/False when the TV's kind has a pairing key to look for, else None."""
    kind, name = tv.get("kind"), tv["name"]
    keys = tvcommon.config_dir() / "keys"
    if kind == "lg":
        return (keys / f"{name}.lg-client-key").is_file()
    if kind == "samsung":
        return (keys / f"{name}.samsung-token").is_file()
    if kind == "androidtv":
        return (keys / "androidtv-cert.pem").is_file() and (keys / "androidtv-key.pem").is_file()
    return None


def probe(targets):
    """{(host, port): answered} for every target, asked at once so a few TVs that are off
    cost one timeout, not one each."""
    targets = sorted(set(targets))
    if not targets:
        return {}
    with concurrent.futures.ThreadPoolExecutor(max_workers=min(16, len(targets))) as pool:
        return dict(zip(targets, pool.map(lambda t: port_open(*t), targets), strict=True))


def check_cec_tv(r, tv):
    """A TV controlled over HDMI-CEC: cec-client, and an adapter this user may open.
    Without asking the TV: that would put traffic on its cable."""
    group, host = f"tv {tv['name']}", tv.get("host") or "auto"
    if not is_linux():
        r.add(group, FAIL, "HDMI-CEC", "needs Linux; it isn't supported on macOS", "control this TV from a Linux computer")
        return
    if which("cec-client"):
        r.add(group, OK, "cec-client")
    else:
        r.add(group, FAIL, "cec-client", "not installed; HDMI-CEC needs it",
              "install libcec (Arch: pacman -S libcec; Debian, Ubuntu: apt install cec-utils)")
    if host != "auto" and not host.startswith("/dev/"):
        r.add(group, SKIP, "adapter", f"{host}: checked when it's used")
        return
    paths = [host] if host != "auto" else cec_devices()
    if not paths or not any(present(p) for p in paths):
        r.add(group, FAIL if host != "auto" else WARN, "adapter",
              f"{host} isn't there" if host != "auto" else "no /dev/cec* or USB-CEC adapter found",
              "plug the adapter in (or the HDMI cable, for a graphics card with CEC); beam adapters lists them")
        return
    usable = [p for p in paths if can_use(p)]
    if usable:
        r.add(group, OK, "adapter", ", ".join(usable))
    else:
        groups = sorted({g for g in map(group_of, paths) if g})
        r.add(group, FAIL, "adapter", f"you can't open {', '.join(paths)}",
              f"sudo usermod -aG {groups[0]} $USER, then log in again" if groups
              else "give your user access to the adapter")


def check_tv(r, tv, answered):
    name, kind, host = tv["name"], tv.get("kind"), tv.get("host")
    group = f"tv {name}"
    if kind == "cec":
        return check_cec_tv(r, tv)
    if not host or kind not in TV_PORTS and kind != "dlna":
        return
    paired = tv_paired(tv)
    if paired is False:
        r.add(group, FAIL, "paired", "no pairing key", "beam setup   (pairs it; accept the prompt on the TV)")
    elif paired:
        r.add(group, OK, "paired")
    if kind == "androidtv" and tvcommon.flag_on(tv.get("adb")):
        # Network debugging: optional, so a missing adb only loses its extras
        if which("adb"):
            r.add(group, OK, "network debugging", f"adb installed; beam -t {name} tv adb status checks the TV")
        else:
            r.add(group, WARN, "network debugging", "adb=1 is set but adb isn't installed, so shot, peek, "
                  "the installed apps and what's playing don't work",
                  "install adb: android-tools (Arch, Nix), android-platform-tools (Homebrew), adb (Debian, Ubuntu)")
    if kind == "dlna":
        r.add(group, SKIP, "answers", f"{host}: a casting-only TV is checked when you cast")
        return
    ports = tv_ports(tv)
    if ports is None:
        r.add(group, SKIP, "answers", "its api_port= isn't a port number (see config)")
        return
    if any(answered.get((host, p)) for p in ports):
        r.add(group, OK, "answers", host)
    elif kind == "chromecast":  # no standby to wake it from: it's off with its TV
        r.add(group, WARN, "answers", f"{host} doesn't answer: its TV is off, or it has a new address",
              "turn its TV on; if it is, beam setup finds its new address")
        return
    elif tv.get("mac"):
        r.add(group, WARN, "answers", f"{host} doesn't answer: off, asleep or a new address",
              f"beam -t {name} tv on   (wakes it); if it's on, beam setup finds its new address")
    else:
        r.add(group, FAIL, "answers", f"{host} doesn't answer, and with no MAC address Beam can't wake it",
              "turn the TV on, then: beam setup   (saves its address and MAC)")
        return
    if kind == "chromecast":
        return
    if not tv.get("mac"):
        r.add(group, WARN, "can be woken", "no MAC address saved, so `beam tv on` can't wake it from standby",
              "run beam setup while the TV is on")


def speaker_port(sp):
    """The port to ask the speaker on: its port=, else its kind's. None when port= isn't
    1-65535 (beam-core refuses it too) or the kind is unknown: check_config says which."""
    port = sp.get("port")
    if port is None or port == "":
        return SPEAKER_PORTS.get(sp.get("kind"))
    port = str(port)
    return int(port) if port.isdigit() and 0 < int(port) < 65536 else None


def check_speakers(r, spk, answered):
    for name, sp in spk.items():
        host, port = sp.get("host"), speaker_port(sp)
        if not host or port is None:
            continue  # the config check said what's wrong
        if answered.get((host, port)):
            r.add(f"speaker {name}", OK, "answers", f"{host} ({sp['kind']})")
        else:
            r.add(f"speaker {name}", FAIL, "answers", f"{host} doesn't answer",
                  "check it's on this network; beam setup finds a new address")


def _ufw_field(value, want):
    """Does a ufw rule's port or address field match `want`? True, False, or None when
    this can't tell (an interface, an app profile, a name instead of an address)."""
    if value in ("any", "0.0.0.0/0") or value == want:
        return True
    if isinstance(want, int):   # a port: 8765, 8000:9000 or 80,443,8000:9000
        try:
            return any(int(a) <= want <= int(b or a) for a, _, b in (part.partition(":") for part in value.split(",")))
        except ValueError:
            return None
    try:
        return ipaddress.ip_address(want) in ipaddress.ip_network(value, strict=False)
    except ValueError:
        return None


def ufw_verdict(rules, host, port, allows_only=False):
    """What ufw does with the TV fetching from our port, from /etc/ufw/user.rules: "allow",
    "deny", or None when the rules can't settle it. ufw applies the first rule that
    matches, so an earlier deny wins over a later allow; with none, its default (deny).
    allows_only=True leaves the deny and reject rules out: is there an allow at all?"""
    for line in rules.splitlines():
        if not line.startswith("### tuple ### "):
            continue
        f = [w for w in line.split()[3:] if not w.startswith("comment=")]
        if len(f) < 7 or f[0].startswith("route:"):
            continue  # forwarding, not traffic to this machine
        action, proto, dport, dst, sport, src, direction = f[0], f[1], f[2], f[3], f[4], f[5], f[-1]
        action = action.split("_")[0]   # allow_log, deny_log-all: logging doesn't change the verdict
        if allows_only and action not in ("allow", "limit"):
            continue
        if not direction.startswith("in") or proto not in ("any", "tcp"):
            continue
        matches = [_ufw_field(src, host), _ufw_field(dport, int(port)) if str(port).isdecimal() else None]
        if False in matches:
            continue
        # Anything narrower than "from the TV to our port" (an interface, one of our
        # addresses, the TV's source port, an app profile) may or may not apply
        if None in matches or direction != "in" or len(f) != 7 or dst != "0.0.0.0/0" or sport != "any":
            return None
        return "allow" if action in ("allow", "limit") else "deny"
    return "deny"


def check_casting(r, s, tvs):
    try:
        sock = cast_socket()
    except SystemExit as e:
        r.add("casting", FAIL, "cast service", str(e).partition(": ")[2] or str(e),
              "remove that folder, or set XDG_RUNTIME_DIR")
        sock = None
    up = False
    if sock and sock.exists():
        c = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        c.settimeout(TIMEOUT)
        try:
            c.connect(str(sock))
            up = True
        except OSError:
            pass
        finally:
            c.close()
    if sock:
        r.add("casting", OK, "cast service", "running" if up else "not running; it starts with the next cast")
    if not is_linux():
        return
    rules = ufw_rules()
    if rules == "":
        r.add("casting", OK, "firewall", "ufw isn't running, so nothing is blocked")
        return
    if rules is None:
        r.add("casting", SKIP, "firewall", "ufw is running but its rules can't be read without sudo",
              "beam firewall   (checks and adds what's missing)")
        return
    # As through beam, which reads the config over the environment: the config wins.
    port = s.get("DLNA_PORT") or os.environ.get("DLNA_PORT") or "8765"
    for name, tv in tvs.items():
        host = tv.get("host")
        if not host or tv.get("kind") == "cec":   # no network to let through
            continue
        verdict = ufw_verdict(rules, host, port)
        allowing = ufw_verdict(rules, host, port, allows_only=True) == "allow"
        if verdict == "allow":
            r.add("casting", OK, f"firewall lets {name} in")
        elif verdict is None:
            r.add("casting", WARN, f"firewall lets {name} in",
                  f"can't tell from ufw's rules whether {host} may fetch what's cast (port {port})",
                  "sudo ufw status numbered   (the first rule that matches wins)")
        elif allowing:
            r.add("casting", FAIL, f"firewall lets {name} in",
                  f"an earlier ufw rule blocks {host} from fetching what's cast (port {port}), before the one that allows it",
                  f"sudo ufw status numbered, then delete that rule or: sudo ufw insert 1 allow from {host} to any port {port}")
        else:
            r.add("casting", FAIL, f"firewall lets {name} in", f"ufw blocks {host} from fetching what's cast (port {port})",
                  f"beam -t {name} firewall")


def devmode_check(name):
    """(status, title, detail, fix) for an LG TV's Developer Mode session: its token, and
    how long LG's server says the session has left (it asks LG, not the TV)."""
    title = f"developer mode on {name}"
    if not (tvcommon.config_dir() / "keys" / f"{name}.lg-devmode-token").is_file():
        return (WARN, title, "no Developer Mode token saved, so Beam can't renew the session automatically; "
                "when it runs out, the TV removes Moonlight", f"beam -t {name} devmode fetch")
    if not which("beam"):
        return OK, title, "token saved", ""
    if core_state()[1] is None:
        return WARN, title, "token saved; beam-core isn't there to check the session (see beam-core above)", \
            f"install Go, then {REBUILD_CORE}"
    rc, out = run(["beam", "tv", "devmode", "status"], timeout=20, env={"BEAM_TV": name})
    last = (out.splitlines() or [""])[-1]
    if rc == 0:
        return OK, title, last, ""
    if rc is not None and "LG refused" in out:
        # LG's server answered and turned the token down: the session is gone
        return (FAIL, title, last,
                f"turn Developer Mode on again on the TV, reinstall Moonlight, then: beam -t {name} devmode fetch")
    # Timed out, or couldn't reach LG: that says nothing about the session
    return WARN, title, f"couldn't check the session with LG ({last or 'no answer'})", "try again later: beam doctor"


def check_screen(r, s, tvs):
    """The wireless screen: Linux, an LG or Android TV, Sunshine, and on LG a Developer Mode session."""
    lg = [t for t in tvs.values() if t.get("kind") == "lg"]
    if not is_linux():
        r.add("screen", SKIP, "wireless screen", "needs Linux")
        return
    if not lg and not any(t.get("kind") == "androidtv" for t in tvs.values()):
        r.add("screen", SKIP, "wireless screen", "needs an LG or Android TV")
        return
    if not which("sunshine"):
        r.add("screen", SKIP, "wireless screen", "Sunshine isn't installed (only needed for beam screen)")
        return
    r.add("screen", OK, "sunshine")
    if which("hyprctl"):
        r.add("screen", OK, "hyprland", "installed, so extend and mirror both work")
    else:
        r.add("screen", WARN, "hyprland", "not installed, so beam screen extend and mirror won't work")
    for tv in lg:
        r.add("screen", *devmode_check(tv["name"]))
    r.add("screen", SKIP, "moonlight on the TV", "the doctor doesn't ask the TV",
          "beam screen setup   (checks Moonlight and the pairing, and pairs)")


def check_log(r):
    """Where the log is, and its last errors (of the last day): what failed in the bar, a remote
    or an AI app, after its message went."""
    path = tvcommon.log_path()
    r.add("log", OK, "log", f"{path}  (beam logs; beam logs --bundle for a bug report)")
    lines = []
    for p in (path.with_name("beam.log.1"), path):   # a recent error may have rotated out
        try:
            lines += p.read_text(encoding="utf-8", errors="replace").splitlines()
        except OSError:
            continue
    since = time.strftime("%Y-%m-%dT%H:%M:%S", time.localtime(time.time() - 86400))
    # A crash's frames are "trace:" lines of their own: its "crashed:" line says what it was
    errors = [ln for ln in lines if " ERROR [" in ln and ln[:19] >= since
              and not ln.split("] ", 1)[-1].startswith("trace: ")]
    for ln in errors[-3:]:
        stamp, rest = ln.split(" ", 1)
        r.add("log", WARN, f"error at {stamp[11:19]}", rest.replace(" ERROR ", ": ", 1), "beam logs --level ERROR")


# A unit's command lines (value after systemd's -@+!:| prefixes). An empty one (ExecStart=, which
# clears those before it) ends at its line: the white space round the = is never a newline
_UNIT_EXEC = re.compile(r"^\s*Exec(?:Condition|Reload|(?:Start|Stop)(?:Pre|Post)?)[^\S\n]*=[^\S\n]*[-@+!:|]*(.*)$",
                        re.MULTILINE)
_SHELLS = {"sh", "bash", "dash", "zsh", "ksh", "fish"}
# Words a command may follow, and what may come between (an option, VAR=x, timeout's 5s)
_BEFORE_COMMAND = {"if", "then", "elif", "else", "while", "until", "do", "!", "{", "env", "exec", "command", "nohup",
                   "setsid", "nice", "sudo", "time", "timeout"}
_NOT_COMMAND = re.compile(r"-|\w+=|[\d.]+[smhd]?$")


def _split(words, ends):
    """words in runs, split at each word made of the characters in ends."""
    runs = [[]]
    for w in words:
        if w and not w.strip(ends):
            runs.append([])
        else:
            runs[-1].append(w)
    return runs


# The commands Beam no longer has, and what does their work now
REMOVED_TOOLS = {
    "lgtv": "an LG TV's commands are beam -t <name> tv <command> (and lgtv devmode is beam devmode)",
    "samsungtv": "a Samsung TV's commands are beam -t <name> tv <command>",
    "androidtv": "an Android TV's commands are beam -t <name> tv <command>",
    "cectv": "an HDMI-CEC TV's commands are beam -t <name> tv <command> (and cectv find is beam adapters)",
}


def _removed_tools(words):
    """The tools Beam no longer has that a command (its words) runs, in order: as the program,
    after env and the like, or in a shell's -c script. Not as an argument."""
    while words and (os.path.basename(words[0]) in _BEFORE_COMMAND or _NOT_COMMAND.match(words[0])):
        if words[0] == "command" and re.match(r"-\w*[vV]", "".join(words[1:2])):
            return []   # command -v lgtv: only asks whether there's one
        words = words[1:]
    if not words:
        return []
    name = os.path.basename(words[0])
    if name in _SHELLS:
        script = next((after for w, after in zip(words[1:], words[2:], strict=False) if re.match(r"-\w*c\w*$", w)), "")
        lex = shlex.shlex(script, posix=True, punctuation_chars=";&|()")
        lex.whitespace_split, lex.commenters = True, ""
        try:
            return [t for cmd in _split(list(lex), ";&|()") for t in _removed_tools(cmd)]
        except ValueError:   # quotes that don't close: the shell would refuse it too
            return []
    return [name] if name in REMOVED_TOOLS else []


def unit_runs(text):
    """The tools Beam no longer has that a unit's commands run, each once, in order."""
    found = []
    for value in _UNIT_EXEC.findall(re.sub(r"\\\n", " ", text)):   # a line ending in \ goes on
        try:
            words = shlex.split(value)
        except ValueError:
            words = value.split()
        for cmd in _split(words, ";"):   # systemd's own ; between commands
            found += _removed_tools(cmd)
    return list(dict.fromkeys(found))


def check_old_units(r):
    """systemd user units of the user's own that still run a tool that's gone (REMOVED_TOOLS):
    each fails every time it runs, and each tool gets a line. Said only when there's one."""
    base = pathlib.Path(os.environ.get("XDG_CONFIG_HOME") or pathlib.Path.home() / ".config") / "systemd" / "user"
    # (and the drop-ins: systemctl --user edit's name.service.d/override.conf, and service.d's, for every service)
    units = [f for what in ("*.service", "*.service.d/*.conf", "service.d/*.conf") for f in base.glob(what)] if base.is_dir() else []
    for unit in sorted(units):
        try:
            text = unit.read_text(encoding="utf-8", errors="replace")
        except OSError:
            continue
        for tool in unit_runs(text):
            r.add("tools", WARN, f"{unit.relative_to(base)} runs {tool}", f"{tool} is gone: {REMOVED_TOOLS[tool]}",
                  f"edit {unit} to run beam instead, then: systemctl --user daemon-reload")


def doctor():
    r = Report()
    s, tvs, spk = check_config(r)
    check_tools(r)  # a speaker needs no tool: beam-core speaks to it itself
    check_core(r, tvs, spk)
    if is_linux():
        check_old_units(r)
    answered = probe([(t["host"], p) for t in tvs.values() if t.get("host") for p in tv_ports(t) or ()]
                     + [(sp["host"], speaker_port(sp)) for sp in spk.values() if sp.get("host") and speaker_port(sp)])
    for tv in tvs.values():
        check_tv(r, tv, answered)
    check_speakers(r, spk, answered)
    if tvs:
        check_casting(r, s, tvs)
        check_screen(r, s, tvs)
    check_log(r)
    return r


def render(r):
    lines, group = [], None
    for c in r.checks:
        if c["group"] != group:
            group = c["group"]
            lines.append(f"{group}:")
        text = f"  {MARKS[c['status']]} {c['title']}"
        if c["detail"]:
            text += f": {c['detail']}"
        if c["fix"] and c["status"] in (WARN, FAIL, SKIP):
            text += f"  → {c['fix']}"
        lines.append(text)
    fails = sum(c["status"] == FAIL for c in r.checks)
    lines.append("all good" if not fails else f"{fails} to fix")
    return "\n".join(lines)


def main(argv):
    if argv not in ([], ["--json"]):
        print("usage: beam doctor [--json]", file=sys.stderr)
        return 2
    r = doctor()
    if argv:
        print(json.dumps({"ok": r.ok, "checks": r.checks}))
    else:
        print(render(r))
    return 0 if r.ok else 1


if __name__ == "__main__":
    sys.exit(tvcommon.run_logged("doctor", main, sys.argv[1:]))
