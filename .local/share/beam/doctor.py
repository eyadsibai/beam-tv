"""beam doctor: check the whole setup once and say what to fix.

Read-only. It never powers, wakes or shows anything on a TV: it looks at the config,
the pairing keys, the tools on PATH, whether each TV and speaker answers on its port,
the casting service and the firewall, and on Linux the wireless screen's pieces.

    python3 doctor.py [--json]

Prints one line per check (✓ fine, ! worth knowing, ✗ needs fixing, - skipped) with
the fix, and exits 1 when any check failed. --json prints {"ok", "checks": [...]}.
"""

import concurrent.futures
import json
import os
import pathlib
import re
import shutil
import socket
import subprocess
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import tvcommon  # noqa: E402

TIMEOUT = 1.5  # seconds per network check
# The ports each kind of TV answers on while it's on (the first that answers wins)
TV_PORTS = {"lg": (3001, 3000), "samsung": (8002, 8001), "androidtv": (6466,)}
SONOS_PORT = 1400
OK, WARN, FAIL, SKIP = "ok", "warn", "fail", "skip"
MARKS = {OK: "✓", WARN: "!", FAIL: "✗", SKIP: "-"}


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


def python_version():
    return sys.version_info[:2]


def is_linux():
    return sys.platform.startswith("linux")


def cast_socket():
    runtime = os.environ.get("XDG_RUNTIME_DIR") or f"/tmp/cast-{os.getuid()}"
    return pathlib.Path(runtime) / "cast" / "control.sock"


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


def check_tools(r, need_sonos):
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
    if need_sonos:
        if which("sonos"):
            r.add("tools", OK, "sonos (soco-cli)")
        else:
            r.add("tools", FAIL, "sonos (soco-cli)", "a speaker is set up but soco-cli isn't installed",
                  "install soco-cli (e.g. uv tool install soco-cli)")


def check_config(r):
    """The config, the TV commands go to, and the keys' permissions. Returns (settings, tvs, speakers)."""
    conf = tvcommon.config_file()
    if conf.exists() and not os.access(conf, os.R_OK):
        r.add("config", FAIL, "config", f"{conf} isn't readable", f"chmod u+r {conf}")
        return {}, {}, {}
    s = tvcommon.settings()
    tvs, spk = tvcommon.tvs(s), tvcommon.speakers(s)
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
        if tv.get("kind") not in ("lg", "samsung", "androidtv", "dlna"):
            r.add("config", FAIL, name, f"unknown kind {tv.get('kind')!r}", "use lg, samsung, androidtv or dlna")
        elif not tv.get("host"):
            r.add("config", FAIL, name, "no address", "beam setup")
        if tv.get("sonos") and tv["sonos"] not in spk:
            r.add("config", FAIL, name, f"linked to a speaker that isn't set up: {tv['sonos']}",
                  f"beam -t {name} link <speaker|none>")
    keys = tvcommon.config_dir() / "keys"
    loose = [f.name for f in sorted(keys.glob("*")) if f.is_file() and f.stat().st_mode & 0o077]
    if loose:
        r.add("config", FAIL, "pairing keys", f"others can read {', '.join(loose)}", f"chmod 600 {keys}/*")
    return s, tvs, spk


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


def check_tv(r, tv, answered):
    name, kind, host = tv["name"], tv.get("kind"), tv.get("host")
    group = f"tv {name}"
    if not host or kind not in TV_PORTS and kind != "dlna":
        return
    paired = tv_paired(tv)
    if paired is False:
        r.add(group, FAIL, "paired", "no pairing key", "beam setup   (pairs it; accept the prompt on the TV)")
    elif paired:
        r.add(group, OK, "paired")
    if kind == "dlna":
        r.add(group, SKIP, "answers", f"{host}: a casting-only TV is checked when you cast")
        return
    if any(answered.get((host, p)) for p in TV_PORTS[kind]):
        r.add(group, OK, "answers", host)
    elif tv.get("mac"):
        r.add(group, WARN, "answers", f"{host} doesn't answer: off, asleep or a new address",
              f"beam -t {name} tv on   (wakes it); if it's on, beam setup finds its new address")
    else:
        r.add(group, FAIL, "answers", f"{host} doesn't answer, and with no MAC address Beam can't wake it",
              "turn the TV on, then: beam setup   (saves its address and MAC)")
        return
    if not tv.get("mac"):
        r.add(group, WARN, "can be woken", "no MAC address saved, so `beam tv on` can't wake it from standby",
              "run beam setup while the TV is on")


def check_speakers(r, spk, answered):
    for name, host in spk.items():
        if answered.get((host, SONOS_PORT)):
            r.add(f"speaker {name}", OK, "answers", host)
        else:
            r.add(f"speaker {name}", FAIL, "answers", f"{host} doesn't answer",
                  "check it's on this network; beam setup finds a new address")


def check_casting(r, s, tvs):
    sock = cast_socket()
    up = False
    if sock.exists():
        c = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        c.settimeout(TIMEOUT)
        try:
            c.connect(str(sock))
            up = True
        except OSError:
            pass
        finally:
            c.close()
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
        if not host:
            continue
        allowed = (f"allow any any 0.0.0.0/0 any {host} in" in rules
                   or re.search(rf"### tuple ### allow any {re.escape(port)} 0\.0\.0\.0/0 any {re.escape(host)} in", rules))
        if allowed:
            r.add("casting", OK, f"firewall lets {name} in")
        else:
            r.add("casting", FAIL, f"firewall lets {name} in", f"ufw blocks {host} from fetching what's cast (port {port})",
                  f"beam -t {name} firewall")


def check_screen(r, s, tvs):
    """The wireless screen: Linux, an LG TV, Sunshine, and a Developer Mode session."""
    lg = [t for t in tvs.values() if t.get("kind") == "lg"]
    if not is_linux():
        r.add("screen", SKIP, "wireless screen", "needs Linux")
        return
    if not lg:
        r.add("screen", SKIP, "wireless screen", "needs an LG TV")
        return
    if not which("sunshine"):
        r.add("screen", SKIP, "wireless screen", "Sunshine isn't installed (only needed for beam screen)")
        return
    r.add("screen", OK, "sunshine")
    if which("hyprctl"):
        r.add("screen", OK, "hyprland", "installed, so extend and mirror both work")
    else:
        r.add("screen", WARN, "hyprland", "not installed, so beam screen extend and mirror won't work")
    keys = tvcommon.config_dir() / "keys"
    for tv in lg:
        name = tv["name"]
        if not (keys / f"{name}.lg-devmode-token").is_file():
            r.add("screen", WARN, f"developer mode on {name}",
                  "no Developer Mode token saved, so the session (and Moonlight) expires after 50 hours",
                  f"beam -t {name} devmode fetch")
            continue
        if not which("lgtv"):
            r.add("screen", OK, f"developer mode on {name}", "token saved")
            continue
        # Asks LG's server, not the TV, how long the session has left
        rc, out = run(["lgtv", "devmode", "status"], timeout=20, env={"BEAM_TV": name})
        if rc == 0:
            r.add("screen", OK, f"developer mode on {name}", out.splitlines()[-1] if out else "")
        else:
            r.add("screen", FAIL, f"developer mode on {name}", (out.splitlines() or ["LG refused the token"])[-1],
                  f"turn Developer Mode on again on the TV, reinstall Moonlight, then: beam -t {name} devmode fetch")
    r.add("screen", SKIP, "moonlight on the TV", "can't be checked from here; beam screen says if it's missing")


def doctor():
    r = Report()
    s, tvs, spk = check_config(r)
    check_tools(r, need_sonos=bool(spk))
    answered = probe([(t["host"], p) for t in tvs.values() if t.get("host") for p in TV_PORTS.get(t.get("kind"), ())]
                     + [(h, SONOS_PORT) for h in spk.values()])
    for tv in tvs.values():
        check_tv(r, tv, answered)
    check_speakers(r, spk, answered)
    if tvs:
        check_casting(r, s, tvs)
        check_screen(r, s, tvs)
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
    sys.exit(main(sys.argv[1:]))
