"""beam screen setup and beam screen pair: the wireless screen's one-time setup.

    python3 screensetup.py setup   check each piece in order (Linux and Hyprland, Sunshine and
                                   its login, the TV, Developer Mode, Moonlight and the renewal
                                   timer on LG, the pairing), say what to do next, and do the
                                   steps that are safe and can be undone, after a yes
    python3 screensetup.py pair    pair Moonlight on the TV with Sunshine: Beam opens Moonlight,
                                   you type the PIN the TV shows, and Beam gives it to Sunshine

Pairing talks to Sunshine's web API on this machine only (https://127.0.0.1, Sunshine's web
port), and checks that it is Sunshine answering, by its own certificate, before it sends
anything. The PIN and Sunshine's password are read from the terminal and never stored,
logged or put on a command line.

Sunshine's login: tv-screen runs `sunshine` with the user's own config folder
(~/.config/sunshine) and state file, so its web login is the user's own, the one for
https://localhost:47990. Beam can't read it (Sunshine keeps a salted hash), so it asks for
it each time it pairs, uses it for that, and forgets it. When Sunshine has no login yet,
Beam offers to make one; it never changes one that exists.
"""

import base64
import getpass
import http.client
import json
import os
import pathlib
import re
import socket
import ssl
import subprocess
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import doctor  # noqa: E402
import tvcommon  # noqa: E402
from doctor import FAIL, MARKS, OK, SKIP, WARN  # noqa: E402

HOST = "127.0.0.1"   # Sunshine's web API: this machine, never anywhere else
BASE_PORT = 47989    # Sunshine's `port`; its web UI is on the next one
API_TIMEOUT = 10
# Sunshine holds its answer to a PIN until Moonlight finishes the handshake (ping_timeout)
PIN_TIMEOUT = 40
START_WAIT = 20      # seconds for Sunshine's web UI to answer after beam screen on
TRIES = 3
MOONLIGHT = {"lg": "com.limelight.webos", "androidtv": "com.limelight"}
RENEW_TIMER = "lgtv-devmode-renew.timer"
KINDS = {"lg": "LG webOS", "androidtv": "Android TV"}
EXAMPLES = pathlib.Path(__file__).resolve().parents[3] / "examples" / "systemd"


# ---------- Sunshine's files ----------

def sunshine_dir():
    return pathlib.Path(os.environ.get("XDG_CONFIG_HOME") or pathlib.Path.home() / ".config") / "sunshine"


def sunshine_conf():
    """sunshine.conf's settings (tv-screen passes them on to the Sunshine it runs)."""
    out = {}
    try:
        text = (sunshine_dir() / "sunshine.conf").read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError):
        return out
    for line in text.splitlines():
        if line.lstrip().startswith("#"):
            continue
        key, sep, value = line.partition("=")
        if sep:
            out[key.strip()] = value.strip()
    return out


def conf_path(conf, key, default):
    """A file Sunshine's config names, relative to its config folder as Sunshine reads it."""
    p = pathlib.Path(os.path.expanduser(conf.get(key) or default))
    return p if p.is_absolute() else sunshine_dir() / p


def web_port(conf):
    try:
        base = int(conf.get("port") or BASE_PORT)
    except ValueError:
        base = BASE_PORT
    return base + 1


def state_file(conf):
    return conf_path(conf, "file_state", "sunshine_state.json")


def creds_file(conf):
    # Sunshine keeps the login in its state file unless credentials_file says otherwise
    return conf_path(conf, "credentials_file", conf.get("file_state") or "sunshine_state.json")


def cert_file(conf):
    return conf_path(conf, "cert", "credentials/cacert.pem")


def read_json(path):
    """A JSON file's object: {} when it isn't there, None when it can't be read."""
    try:
        data = json.loads(pathlib.Path(path).read_text(encoding="utf-8"))
    except FileNotFoundError:
        return {}
    except (OSError, ValueError, UnicodeDecodeError):
        return None
    return data if isinstance(data, dict) else None


def login_set(conf):
    """Has Sunshine a web login? True, False, or None when its file can't be read.
    Only whether there's a username: the rest is a hash, and stays where it is."""
    data = read_json(creds_file(conf))
    return None if data is None else bool(data.get("username"))


def paired_clients(conf):
    """The names of the Moonlight clients Sunshine has paired, from its state file
    (no login needed). None when the file can't be read."""
    data = read_json(state_file(conf))
    if data is None:
        return None
    root = data.get("root")
    root = root if isinstance(root, dict) else {}
    names = []
    # Sunshine writes an empty list as "" (Boost's JSON writer), so only lists count
    for d in root.get("named_devices") if isinstance(root.get("named_devices"), list) else []:
        names.append(str(d.get("name") or "unnamed") if isinstance(d, dict) else "unnamed")
    for d in root.get("devices") if isinstance(root.get("devices"), list) else []:  # older Sunshine
        certs = d.get("certs") if isinstance(d, dict) else None
        names += ["unnamed"] * (len(certs) if isinstance(certs, list) else 0)
    return names


# ---------- Sunshine's web API, on this machine ----------

class SunshineError(Exception):
    """`log_message`: what beam's log says instead, when the message quotes what Sunshine said."""

    def __init__(self, message="", log_message=None):
        super().__init__(message)
        self.log_message = log_message


class NotRunning(SunshineError):
    pass


class NoLogin(SunshineError):
    pass


class BadLogin(SunshineError):
    pass


class Sunshine:
    """Sunshine's web API at https://127.0.0.1:<port>, with HTTP basic auth."""

    def __init__(self, port, cert):
        self.port, self.cert = port, pathlib.Path(cert)
        self.user = self.password = ""

    def _context(self):
        # Sunshine's web UI has a self-signed certificate it made on its first run, so the
        # usual checks (a CA, a host name) can't pass. We only ever connect to 127.0.0.1, and
        # check_cert below compares the certificate with Sunshine's own file instead, before
        # anything is sent: another program listening on the port can't pass for Sunshine.
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
        ctx.check_hostname = False
        ctx.verify_mode = ssl.CERT_NONE
        return ctx

    def check_cert(self, sock):
        try:
            want = ssl.PEM_cert_to_DER_cert(self.cert.read_text(encoding="ascii"))
        except (OSError, ValueError, UnicodeDecodeError):
            raise SunshineError(f"can't read Sunshine's certificate ({self.cert}), to check it's Sunshine "
                                f"answering on port {self.port}; is Sunshine set up with another config folder?") from None
        if sock.getpeercert(binary_form=True) != want:
            raise SunshineError(f"what answers on port {self.port} isn't this Sunshine (its certificate isn't "
                                f"{self.cert}), so Beam sends it nothing")

    def call(self, method, path, body=None, timeout=API_TIMEOUT, auth=True):
        """(status, JSON object) of a call. Raises SunshineError (NotRunning, NoLogin, BadLogin)."""
        conn = http.client.HTTPSConnection(HOST, self.port, timeout=timeout, context=self._context())
        try:
            try:
                conn.connect()
            except ConnectionRefusedError:
                raise NotRunning(f"Sunshine isn't running on this machine (nothing on port {self.port})") from None
            self.check_cert(conn.sock)
            headers = {}
            if auth and self.user:
                token = base64.b64encode(f"{self.user}:{self.password}".encode()).decode()
                headers["Authorization"] = f"Basic {token}"
            data = None
            if body is not None:
                data = json.dumps(body).encode()
                headers["Content-Type"] = "application/json"
            conn.request(method, path, body=data, headers=headers)
            resp = conn.getresponse()
            raw = resp.read()
            status, location = resp.status, resp.getheader("Location") or ""
        except TimeoutError:
            raise SunshineError("Sunshine didn't answer in time") from None
        except (OSError, http.client.HTTPException) as e:
            # what failed may quote what answered (a status line that isn't HTTP): stderr only
            raise SunshineError(f"couldn't talk to Sunshine on port {self.port}: {e}",
                                log_message=f"couldn't talk to Sunshine on port {self.port} "
                                            f"({type(e).__name__})") from None
        finally:
            conn.close()
        try:
            out = json.loads(raw) if raw.strip() else {}
        except ValueError:
            out = {}
        out = out if isinstance(out, dict) else {}
        if status in (301, 302, 303, 307, 308) and "welcome" in location:
            raise NoLogin("Sunshine has no login yet")
        if status == 401:
            raise BadLogin("Sunshine turned down that username and password")
        if status == 403:
            raise SunshineError("Sunshine refused this computer's own address (see origin_web_ui_allowed in sunshine.conf)")
        if status == 404:
            return status, out
        if status != 200:
            why = str(out.get("error") or "")[:200]
            raise SunshineError(f"Sunshine answered {status}" + (f": {why}" if why else ""),
                                log_message=f"Sunshine answered {status}")
        return status, out

    def clients(self):
        """The names of the paired clients (and a check of the login)."""
        certs = self.call("GET", "/api/clients/list")[1].get("named_certs")
        return [str(c.get("name", "")) for c in certs if isinstance(c, dict)] if isinstance(certs, list) else []

    def pending(self):
        """The pairings waiting for a PIN ({id, name, address}), on a Sunshine that lists
        them (from 2026.9); None on an older one, which takes the PIN for the one waiting."""
        status, out = self.call("GET", "/api/pin")
        if status == 404:
            return None
        p = out.get("pairings")
        return [x for x in p if isinstance(x, dict)] if isinstance(p, list) else []

    def pin(self, pin, name, pairing_id=None):
        """Give Sunshine the PIN Moonlight shows. True when the pairing finished."""
        body = {"pin": pin, "name": name}
        if pairing_id:
            body["pairing_id"] = pairing_id
        return said_yes(self.call("POST", "/api/pin", body, timeout=PIN_TIMEOUT)[1])

    def create_login(self, user, password):
        """Make Sunshine's first login (it only takes this without one when it has none)."""
        body = {"newUsername": user, "newPassword": password, "confirmNewPassword": password}
        return said_yes(self.call("POST", "/api/password", body, auth=False)[1])


def said_yes(reply):
    """Whether a Sunshine reply's status is true: a JSON true, or the string "true" that
    older Sunshine (Boost's property_tree writer, 0.23 and before) writes every value as."""
    st = reply.get("status")
    return st is True or isinstance(st, str) and st.lower() == "true"


# ---------- the terminal ----------

class Terminal:
    """Questions and answers. Without a terminal, answers come from stdin, one a line, and
    the yes-or-no questions get no (nothing is done unasked)."""

    def __init__(self, stdin=None):
        self.stdin = stdin or sys.stdin

    @property
    def interactive(self):
        try:
            return self.stdin.isatty()
        except (AttributeError, ValueError):
            return False

    def say(self, text=""):
        print(text, flush=True)

    def ask(self, prompt):
        if self.interactive and self.stdin is sys.stdin:
            return input(prompt)   # with line editing
        print(prompt, end="", flush=True)
        line = self.stdin.readline()
        if not line:
            raise EOFError
        if not self.interactive:
            print()
        return line.rstrip("\r\n")

    def secret(self, prompt):
        """Read without echo on a terminal; never printed."""
        if self.interactive:
            return getpass.getpass(prompt)
        return self.ask(prompt)

    def yes(self, prompt, default=True):
        if not self.interactive:
            return False
        reply = self.ask(f"{prompt} [{'Y/n' if default else 'y/N'}] ").strip().lower()
        return default if not reply else reply.startswith("y")


# ---------- what setup and pair run ----------

def tool(argv, env=None):
    """Run one of Beam's tools in front of the user (its output shows); its exit status."""
    try:
        return subprocess.run(argv, check=False, env=None if env is None else os.environ | env).returncode
    except OSError as e:
        print(f"couldn't run {argv[0]}: {e}", file=sys.stderr)
        return 127


def wait_listening(port, secs=None):
    end = time.monotonic() + (START_WAIT if secs is None else secs)
    while True:
        if doctor.port_open(HOST, port, timeout=1):
            return True
        if time.monotonic() >= end:
            return False
        time.sleep(0.5)


def this_computer():
    return socket.gethostname().split(".")[0]


def current_tv():
    """The TV beam screen streams to, or raises SystemExit with what to do."""
    try:
        tv = tvcommon.resolve_tv()
    except LookupError as e:
        raise SystemExit(f"beam screen: {str(e).strip(chr(39))}") from None
    if not tv:
        raise SystemExit("beam screen: no TV set up yet; run: beam setup")
    if tv.get("kind") not in KINDS:
        raise SystemExit(f"beam screen: {tv['name']} is a {tv.get('kind')} TV; the wireless screen needs an LG or "
                         "Android TV (pick one: beam -t <tv> screen pair)")
    return tv


# ---------- pairing ----------

def login(api, term):
    """Sign api in: the user's Sunshine login, asked here and used only for this; or, when
    Sunshine has none yet, a new one, made only with a yes."""
    try:
        api.clients()   # without a login: Sunshine says whether it has one
        return
    except NoLogin:
        make_login(api, term)
        return
    except BadLogin:
        pass
    term.say("Sunshine's login (the one for https://localhost:47990; Beam doesn't keep it):")
    for i in range(TRIES):
        api.user = term.ask("  username: ").strip()
        api.password = term.secret("  password: ")
        try:
            api.clients()
            return
        except BadLogin:
            api.user = api.password = ""
            if i < TRIES - 1:
                term.say("Sunshine turned those down; try again")
    raise BadLogin("Sunshine turned down that username and password. Forgot them? "
                   "Stop Sunshine (beam screen off), then: sunshine --creds <username> <password>")


def make_login(api, term):
    term.say("Sunshine has no login yet, and needs one to pair. It's Sunshine's own (for https://localhost:47990);")
    term.say("Beam doesn't keep it.")
    if not term.yes("make one now?"):
        raise NoLogin("Sunshine has no login yet: open https://localhost:47990 to make one, then: beam screen pair")
    default = getpass.getuser()
    user = term.ask(f"  username [{default}]: ").strip() or default
    for _ in range(TRIES):
        password = term.secret("  password: ")
        if not password:
            term.say("the password can't be empty")
        elif term.secret("  the same again: ") != password:
            term.say("those don't match; again")
        else:
            break
    else:
        raise NoLogin("no login made")
    if not api.create_login(user, password):
        raise SunshineError("Sunshine didn't take the new login")
    api.user, api.password = user, password
    api.clients()
    term.say("made Sunshine's login")


def ask_pin(term):
    while True:
        pin = term.ask("type the PIN shown on the TV: ").strip()
        if re.fullmatch(r"[0-9]{4}", pin):
            return pin
        term.say("the PIN is the 4 digits Moonlight shows on the TV")


def pick_pairing(pending, host, term):
    """The waiting pairing that's the TV: the one from its address, else the only one, else asked."""
    def addr(p):
        a = str(p.get("address", ""))
        return a.removeprefix("::ffff:")
    mine = [p for p in pending if host and addr(p) == host]
    if len(mine) == 1:
        return mine[0]
    if len(pending) == 1:
        return pending[0]
    for i, p in enumerate(pending, 1):
        term.say(f"  {i}) {p.get('name') or 'Moonlight'} at {addr(p) or '?'}")
    while True:
        choice = term.ask(f"which is the TV? [1-{len(pending)}] ").strip()
        if choice.isdigit() and 1 <= int(choice) <= len(pending):
            return pending[int(choice) - 1]


def pair(term, tv=None, start=True):
    """Pair Moonlight on the TV with Sunshine. 0 when paired."""
    tv = tv or current_tv()
    conf = sunshine_conf()
    port = web_port(conf)
    api = Sunshine(port, cert_file(conf))
    if start:
        term.say("opening Moonlight on the TV (beam screen on)...")
        if tool(["tv-screen", "on"]) != 0:
            term.say("beam screen pair: beam screen on didn't start; see what it said above")
            return 1
    if not wait_listening(port):
        raise NotRunning(f"Sunshine isn't answering on port {port}; see: journalctl --user -u tv-sunshine")
    login(api, term)
    term.say(f"On the TV, in Moonlight, pick this computer ({this_computer()}); Moonlight shows a PIN.")
    for i in range(TRIES):
        pin = ask_pin(term)
        pairing_id = None
        pending = api.pending()
        if pending is not None:   # a Sunshine that lists what's waiting
            if not pending:
                term.say("Sunshine has no pairing waiting: in Moonlight on the TV, pick this computer, then type the PIN it shows")
                continue
            pairing_id = pick_pairing(pending, tv.get("host"), term).get("id")
        if api.pin(pin, tv["name"], pairing_id):
            term.say(f"paired: Sunshine knows the TV as {tv['name']}. On the TV, pick Desktop to start;")
            term.say("from now on, beam screen on opens Moonlight straight into the stream.")
            return 0
        if i < TRIES - 1:
            term.say("Sunshine didn't take it: the PIN was wrong, or Moonlight stopped waiting. "
                     "In Moonlight on the TV, pick this computer again for a new PIN.")
    term.say("not paired; run beam screen pair to try again")
    return 1


# ---------- setup ----------

class Steps:
    """Each check printed as it's done, in beam doctor's style, and kept for the end."""

    def __init__(self, term):
        self.term, self.report = term, doctor.Report()

    def add(self, status, title, detail="", fix=""):
        self.report.add("screen", status, title, detail, fix)
        text = f"  {MARKS[status]} {title}"
        if detail:
            text += f": {detail}"
        if fix and status in (WARN, FAIL, SKIP):
            text += f"  → {fix}"
        self.term.say(text)
        return status

    def status(self, title):
        return next((c["status"] for c in reversed(self.report.checks) if c["title"] == title), None)

    @property
    def fails(self):
        """The checks failing now: a later line for the same check (paired just now) wins."""
        last = {c["title"]: c["status"] for c in self.report.checks}
        return sum(s == FAIL for s in last.values())


def os_release():
    try:
        text = pathlib.Path("/etc/os-release").read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError):
        return {}
    return {k: v.strip().strip('"') for k, _, v in (ln.partition("=") for ln in text.splitlines()) if k}


def install_hint():
    """How to install Sunshine on this Linux."""
    rel = os_release()
    ids = {rel.get("ID", "")} | set(rel.get("ID_LIKE", "").split())
    if rel.get("ID") == "nixos":
        return "services.sunshine.enable = true; in your NixOS configuration (it sets up what Sunshine needs)"
    if "arch" in ids:
        return "sudo pacman -S sunshine on Omarchy; on other Arch Linux, the AUR's sunshine (yay -S sunshine)"
    if ids & {"fedora", "rhel"}:
        return "sudo dnf copr enable lizardbyte/stable && sudo dnf install Sunshine"
    if ids & {"debian", "ubuntu"}:
        return ("download the .deb for your release from https://github.com/LizardByte/Sunshine/releases, "
                "then: sudo apt install ./sunshine-*.deb")
    if doctor.which("brew"):
        return "brew install lizardbyte/homebrew/sunshine"
    return "see https://docs.lizardbyte.dev/projects/sunshine/ for your distribution"


def app_ids(out):
    """The ids in `beam tv apps --json` or `androidtv apps --json` output (stderr may be mixed in)."""
    for line in reversed(out.splitlines()):
        if line.startswith("["):
            try:
                return {str(a.get("id")) for a in json.loads(line) if isinstance(a, dict)}
            except ValueError:
                return None
    return None


def check_moonlight(st, tv):
    name, kind = tv["name"], tv["kind"]
    title, want = "moonlight on the TV", MOONLIGHT[kind]
    if kind == "lg":
        install = ("install it from the Homebrew Channel (https://repo.webosbrew.org/apps/com.limelight.webos/), "
                   "or with webOS Dev Manager: beam devmode gui")
        argv = ["beam", "tv", "apps", "--json"]
    else:
        install = "install Moonlight Game Streaming from Google Play on the TV"
        if not tvcommon.flag_on(tv.get("adb")):
            return st.add(WARN, title, "Beam can't see the TV's apps without its network debugging",
                          f"{install}; to let Beam check (and open it straight into the stream): beam -t {name} tv adb setup")
        argv = ["androidtv", "apps", "--json"]
    if not doctor.which(argv[0]):
        return st.add(SKIP, title, f"{argv[0]} isn't installed, so Beam can't ask the TV", install)
    rc, out = doctor.run(argv, timeout=30, env={"BEAM_TV": name})
    ids = app_ids(out) if rc == 0 else None
    if ids is None:
        last = (out.splitlines() or ["no answer"])[-1]
        return st.add(WARN, title, f"couldn't ask the TV ({last})", "turn the TV on, then run beam screen setup again")
    if want in ids:
        return st.add(OK, title, want)
    return st.add(FAIL, title, f"not installed ({want})", install)


def check_timer(st, term, name):
    """LG's weekly renewal of Developer Mode: a systemd user timer. Turned on here (with a
    yes) when it's installed; `systemctl --user disable --now` turns it off again."""
    title = "renewal timer"
    if not doctor.which("systemctl"):
        return st.add(SKIP, title, "no systemd here", "renew by hand before 1000 hours: beam devmode renew")
    rc, out = doctor.run(["systemctl", "--user", "is-enabled", RENEW_TIMER])
    state = (out.splitlines() or [""])[-1].strip()
    enable = f"systemctl --user enable --now {RENEW_TIMER}"
    if rc == 0 and state in ("enabled", "enabled-runtime", "static", "linked", "alias"):
        # Enabled isn't running: one enabled without --now, or stopped since, renews nothing
        if doctor.run(["systemctl", "--user", "is-active", "-q", RENEW_TIMER])[0] == 0:
            return st.add(OK, title, f"{RENEW_TIMER} renews Developer Mode weekly")
        start = f"systemctl --user start {RENEW_TIMER}"
        if term.yes(f"the renewal timer is enabled but stopped; start it ({start})?"):
            rc, out = doctor.run(["systemctl", "--user", "start", RENEW_TIMER])
            if rc == 0:
                return st.add(OK, title, f"started (to stop it: systemctl --user disable --now {RENEW_TIMER})")
            return st.add(FAIL, title, f"couldn't start it ({(out.splitlines() or ['?'])[-1]})", start)
        return st.add(WARN, title, "enabled but stopped, so it renews nothing until the next login", start)
    has_token = (tvcommon.config_dir() / "keys" / f"{name}.lg-devmode-token").is_file()
    if state not in ("disabled", "masked"):   # not installed (not-found): copy the units in first
        src = EXAMPLES if EXAMPLES.is_dir() else "<beam-tv>/examples/systemd"
        return st.add(WARN, title, f"{RENEW_TIMER} isn't installed, so Developer Mode, and Moonlight with it, "
                      "goes away after 1000 hours",
                      f"mkdir -p ~/.config/systemd/user && cp {src}/lgtv-devmode-renew.* ~/.config/systemd/user/ && "
                      f"systemctl --user daemon-reload && {enable}")
    if state == "masked":
        return st.add(WARN, title, f"{RENEW_TIMER} is masked", f"systemctl --user unmask {RENEW_TIMER} && {enable}")
    if not has_token:
        return st.add(WARN, title, "off; it renews with the Developer Mode token, which isn't saved yet",
                      f"beam -t {name} devmode fetch, then: {enable}")
    if term.yes(f"turn on the weekly renewal timer ({enable})?"):
        rc, out = doctor.run(["systemctl", "--user", "enable", "--now", RENEW_TIMER])
        if rc == 0:
            return st.add(OK, title, f"turned on (to turn it off: systemctl --user disable --now {RENEW_TIMER})")
        return st.add(FAIL, title, f"couldn't turn it on ({(out.splitlines() or ['?'])[-1]})", enable)
    return st.add(WARN, title, "off, so Developer Mode, and Moonlight with it, goes away after 1000 hours", enable)


def check_paired(st, conf, tv):
    title = "paired"
    clients = paired_clients(conf)
    if clients is None:
        return st.add(WARN, title, f"can't read {state_file(conf)}", "beam screen pair")
    if tv["name"] in clients:
        return st.add(OK, title, f"Sunshine knows the TV as {tv['name']}")
    if clients:
        return st.add(OK, title, f"Sunshine knows {', '.join(clients)} (if the TV isn't one of them: beam screen pair)")
    return st.add(FAIL, title, "Moonlight on the TV isn't paired with Sunshine yet", "beam screen pair")


def setup(term, pair_fn=None):
    """The guided setup. 0 when everything's in place."""
    pair_fn = pair_fn or pair
    st = Steps(term)
    term.say("beam screen setup: the TV as a wireless screen")
    if not doctor.is_linux():
        st.add(FAIL, "linux", "beam screen needs Linux (Hyprland, Sunshine and Moonlight)")
        return finish(st, term)
    st.add(OK, "linux")
    if doctor.which("hyprctl"):
        st.add(OK, "hyprland")
    else:
        st.add(FAIL, "hyprland", "not installed; extend and mirror both need it", "install Hyprland (Omarchy has it)")
    sunshine = bool(doctor.which("sunshine"))
    if sunshine:
        st.add(OK, "sunshine", "installed")
    else:
        st.add(FAIL, "sunshine", "not installed", install_hint())
    conf = sunshine_conf()
    if sunshine:
        have = login_set(conf)
        if have:
            st.add(OK, "sunshine login", "set (Beam asks for it when it pairs, and doesn't keep it)")
        elif have is None:
            st.add(WARN, "sunshine login", f"can't read {creds_file(conf)}")
        else:
            st.add(FAIL, "sunshine login", "none yet; Sunshine needs one to pair",
                   "beam screen pair offers to make one (or open https://localhost:47990 while the screen is on)")
    try:
        tv = tvcommon.resolve_tv()
    except LookupError as e:
        st.add(FAIL, "tv", str(e).strip("'"), "beam use <tv>   (see: beam tvs)")
        return finish(st, term)
    if not tv:
        st.add(FAIL, "tv", "no TV set up yet", "beam setup")
        return finish(st, term)
    if tv.get("kind") not in KINDS:
        st.add(FAIL, "tv", f"{tv['name']} is a {tv.get('kind')} TV; the wireless screen needs an LG or Android TV",
               "beam -t <tv> screen setup, for another TV (see: beam tvs)")
        return finish(st, term)
    st.add(OK, "tv", f"{tv['name']} ({KINDS[tv['kind']]})")
    if tv["kind"] == "lg":
        st.add(*doctor.devmode_check(tv["name"]))
    moonlight = check_moonlight(st, tv)
    if tv["kind"] == "lg":
        check_timer(st, term, tv["name"])
    if not sunshine:
        return finish(st, term)
    if check_paired(st, conf, tv) == FAIL:
        ready = st.status("hyprland") == OK and moonlight != FAIL
        if not ready:
            term.say("    (pair once the steps above are done)")
        elif term.yes("pair now? (Beam opens Moonlight on the TV and asks for the PIN it shows)"):
            try:
                rc = pair_fn(term, tv)
            except SunshineError as e:
                term.say(f"beam screen pair: {e}")
                rc = 1
            if rc == 0:
                st.add(OK, "paired", "just now")
                if st.status("sunshine login") == FAIL and login_set(conf):
                    st.add(OK, "sunshine login", "made just now")
    if st.fails == 0 and term.yes("try it: turn the screen on, then off?"):
        run_test(st, term)
    return finish(st, term)


def run_test(st, term):
    """The screen on, then off: off even when on failed, or Enter is never pressed (Ctrl-C)."""
    on = 1
    try:
        on = tool(["tv-screen", "on"])
        if on == 0:
            try:
                term.ask("the TV should show this computer's extra screen; press Enter to turn it off ")
            except EOFError:
                pass
    finally:
        off = tool(["tv-screen", "off"])
    if on != 0:
        st.add(FAIL, "test", "beam screen on failed (see what it said above)", "beam screen on, then: beam screen setup")
    elif off != 0:
        st.add(FAIL, "test", "beam screen off failed (see what it said above)", "beam screen off")
    else:
        st.add(OK, "test", "on, then off")


def finish(st, term):
    n = st.fails
    if n:
        term.say(f"{n} to fix; then run beam screen setup again")
        return 1
    term.say("all set: beam screen on (or the bar's screen row) streams to the TV")
    return 0


def main(argv):
    term = Terminal()
    if argv in (["setup"], ["pair"]):
        try:
            if argv == ["setup"]:
                return setup(term)
            return pair(term)
        except SunshineError as e:
            print(f"beam screen pair: {e}", file=sys.stderr)
            # (redacted) why, on beam's line for the command; never what Sunshine itself said
            tvcommon.log_error("screen", e.log_message or str(e))
            return 1
        except (EOFError, KeyboardInterrupt):
            print(file=sys.stderr)
            return 130
    print("usage: beam screen setup | beam screen pair", file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(tvcommon.run_logged("screen", main, sys.argv[1:]))
