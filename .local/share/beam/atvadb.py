"""Android TV over ADB on the network: the optional extras `androidtv` adds when the TV's
network debugging is set up (`androidtv adb setup`, which saves adb=1 on the TV's line).

The remote protocol androidtv uses (Google's TV remote) has keys, text and app launches,
but no screenshots, no list of installed apps and no playback position. ADB has all three.
It is the TV's developer interface, so it stays optional, like LG's Developer Mode.

Stdlib only, like tvcommon. Every adb call is an argv list with a timeout, never a shell
on this machine; what runs in the TV's shell is built from quoted words (shlex.quote), so
a package name, label or text from the TV or the user can't become a command there.

What the TV says is parsed by the functions below, written against AOSP's own output:
  dumpsys media_session   MediaSessionStack.dump, MediaSessionRecord.dump and
                          PlaybackState.toString in frameworks/base (android12-release,
                          android13-release, android14-release). Up to 13 the state is a
                          number ("state=3"); 14 writes "state=PLAYING(3)".
  cmd package query-activities --components
                          PackageManagerShellCommand.runQueryIntentActivities: one
                          ComponentName.flattenToShortString() per line ("pkg/.Activity").
  cmd media_session dispatch KEY
                          MediaShellCommand: play, pause, play-pause, stop, next, previous,
                          rewind, fast-forward. There is no seek; seeking steps with
                          fast-forward and rewind and checks where it landed.
"""
import os
import re
import shlex
import shutil
import struct
import subprocess
import time
import unicodedata
import zlib

DEFAULT_PORT = 5555     # "Network debugging" (Android 9/10, Shield), and adb tcpip
TIMEOUT = 10            # seconds for one adb call
CONNECT_SETTLE = 8      # looks (0.3 s apart) at a TV adb lists as offline just after connecting
PNG_MAGIC = b"\x89PNG\r\n\x1a\n"
MOONLIGHT = "com.limelight"

INSTALL_HINT = ("adb isn't installed. It comes with Android's platform-tools: sudo pacman -S android-tools "
                "(Arch), brew install android-platform-tools (Mac), nix profile install nixpkgs#android-tools, "
                "or sudo apt install adb (Debian, Ubuntu)")

PACKAGE_RE = re.compile(r"[A-Za-z][A-Za-z0-9_]*(?:\.[A-Za-z0-9_]+)+")
HOST_RE = re.compile(r"[A-Za-z0-9][A-Za-z0-9.-]*|\[?[0-9A-Fa-f:]+\]?")

# PlaybackState.STATE_*: what the bar's playbar calls each
STATES = {0: "", 1: "stopped", 2: "paused", 3: "playing", 4: "playing", 5: "playing",
          6: "buffering", 7: "error", 8: "buffering", 9: "playing", 10: "playing", 11: "playing"}
MEDIA_KEYS = ("play", "pause", "play-pause", "stop", "next", "previous", "rewind", "fast-forward")


class AdbError(RuntimeError):
    """ADB couldn't do it; the message says why and what to do."""


class AdbMissing(AdbError):
    pass


class Unauthorized(AdbError):
    pass


class Offline(AdbError):
    pass


class Unreachable(AdbError):
    pass


def binary():
    return shutil.which("adb")


def run(argv, timeout=TIMEOUT, binary_out=False):
    """adb with these arguments: a CompletedProcess (str, or bytes with binary_out)."""
    exe = binary()
    if not exe:
        raise AdbMissing(INSTALL_HINT)
    # BEAM_NO_DISCOVERY: an adb server this starts doesn't browse the network over mDNS
    # (ADB_MDNS=0; one already running keeps its own settings)
    env = {**os.environ, "ADB_MDNS": "0"} if discovery_off() else None
    try:
        return subprocess.run([exe, *argv], capture_output=True, timeout=timeout, text=not binary_out,
                              stdin=subprocess.DEVNULL, check=False, env=env)
    except subprocess.TimeoutExpired as e:
        raise Unreachable(f"adb didn't finish within {timeout:g}s (is the TV on, and network debugging "
                          "still on?)") from e
    except OSError as e:
        raise AdbMissing(f"can't run adb ({e}). {INSTALL_HINT}") from e


def text_of(out):
    return out.decode(errors="replace") if isinstance(out, bytes) else (out or "")


def check_host(host):
    if not host or not HOST_RE.fullmatch(host):
        raise AdbError(f"not a TV address: {host!r}")
    return host


def check_port(port):
    try:
        p = int(port)
    except (TypeError, ValueError):
        p = 0
    if not 0 < p < 65536:
        raise AdbError(f"not a port: {port!r}")
    return p


def quote(words):
    """One command for the TV's shell (adb shell joins its arguments with spaces and hands
    them to sh, so every word is quoted)."""
    return " ".join(shlex.quote(str(w)) for w in words)


# ---------- what adb prints ----------

def parse_devices(text):
    """`adb devices`: {serial: state}, state being device, unauthorized, offline, ..."""
    out = {}
    for line in text_of(text).splitlines():
        parts = line.split()
        if len(parts) >= 2 and not line.startswith(("List of", "*")):
            out[parts[0]] = parts[1]
    return out


def parse_connect(text):
    """`adb connect`'s answer as (connected, message). Older adb exits 0 even when it fails."""
    msg = text_of(text).strip().splitlines()
    msg = msg[-1] if msg else ""
    low = msg.lower()
    ok = low.startswith(("connected to", "already connected to")) and "fail" not in low
    return ok, msg


def parse_pair(text):
    msg = text_of(text).strip().splitlines()
    msg = msg[-1] if msg else ""
    return msg.lower().startswith("successfully paired"), msg


def parse_mdns(text, host):
    """The wireless-debugging port `adb mdns services` lists for host, or None. Lines are
    "<name>\\t_adb-tls-connect._tcp[.]\\t<ip>:<port>"."""
    for line in text_of(text).splitlines():
        m = re.search(r"_adb-tls-connect\._tcp\.?\s+(\S+):(\d+)\s*$", line)
        if m and m.group(1) == host:
            return int(m.group(2))
    return None


def error_for(stderr, serial):
    """The AdbError an adb failure's stderr means."""
    s = text_of(stderr).strip()
    low = s.lower()
    if "unauthorized" in low:
        return Unauthorized("the TV hasn't allowed this computer yet: accept \"Allow USB debugging?\" on the TV "
                            "(tick \"Always allow\"), then try again. If no prompt shows: androidtv adb setup")
    if "offline" in low:
        return Offline(f"the TV at {serial} is offline to adb; turn network debugging off and on again on the "
                       "TV, then: androidtv adb connect")
    if "not found" in low or "no devices" in low or "closed" in low or "failed to connect" in low:
        return Unreachable(f"adb isn't connected to the TV at {serial} (is it on, with network debugging on?)")
    return AdbError(f"adb: {s.splitlines()[-1] if s else 'failed'}")


# ---------- one TV ----------

class Device:
    """The TV at host:port over adb. connect() first; then shell() and friends."""

    def __init__(self, host, port=DEFAULT_PORT, timeout=TIMEOUT):
        self.host, self.port, self.timeout = check_host(host), check_port(port), timeout

    @property
    def serial(self):
        return f"{self.host}:{self.port}"

    def state(self):
        """device, unauthorized, offline, ... or None when adb isn't connected to it."""
        return parse_devices(run(["devices"], self.timeout).stdout).get(self.serial)

    def connect(self, sleep=time.sleep):
        """Make sure adb talks to the TV, connecting if it doesn't; AdbError if it can't."""
        state = self.state()
        if state is None:
            r = run(["connect", self.serial], self.timeout)
            ok, msg = parse_connect((r.stdout or "") + (r.stderr or ""))
            if not ok:
                if "authenticate" in msg.lower():
                    raise Unauthorized(f"the TV at {self.serial} needs pairing first (Android 11+ "
                                       "wireless debugging): androidtv adb setup")
                raise Unreachable(f"couldn't connect to adb at {self.serial}: {msg or 'no answer'}. Is network "
                                  "debugging on? (androidtv adb setup)")
            # Just connected, adb lists the TV as offline (or not yet) for a moment while the
            # two sides shake hands; give it that moment before calling it offline
            state = self.state()
            for _ in range(CONNECT_SETTLE):
                if state not in (None, "offline"):
                    break
                sleep(0.3)
                state = self.state()
        if state == "device":
            return self
        if state is None:
            raise Unreachable(f"adb connected to {self.serial} but the TV isn't listed; try: androidtv adb connect")
        raise error_for(state, self.serial)

    def _adb(self, argv, timeout=None, binary_out=False):
        r = run(["-s", self.serial, *argv], timeout or self.timeout, binary_out)
        err = text_of(r.stderr)
        # adb's own failures: "error: device offline", or in newer adb "adb: error: failed to
        # get feature set: device offline" (the TV's commands write "Error:", capitalised)
        if r.returncode != 0 and re.search(r"^(?:adb: )?error:", err, re.M):
            raise error_for(err, self.serial)
        return r

    def shell(self, *words, timeout=None):
        """Run one command in the TV's shell, each word quoted; its output as text."""
        return text_of(self._adb(["shell", quote(words)], timeout).stdout)

    def shell_both(self, *words, timeout=None):
        """shell(), but (stdout, stderr): some commands report failure only on stderr."""
        r = self._adb(["shell", quote(words)], timeout)
        return text_of(r.stdout), text_of(r.stderr)

    def exec_out(self, *words, timeout=None):
        """A command's raw bytes (exec-out: no terminal, so binary output comes through as is)."""
        return self._adb(["exec-out", quote(words)], timeout, binary_out=True).stdout or b""

    def disconnect(self):
        run(["disconnect", self.serial], self.timeout)


def connect(host, port=DEFAULT_PORT):
    return Device(host, port).connect()


def pair(host, port, code, timeout=30):
    """Android 11+ wireless debugging: pair with the code the TV shows. (ok, message)."""
    code = str(code).strip()
    if not re.fullmatch(r"\d{6}", code):
        raise AdbError("the pairing code is the 6 digits the TV shows")
    r = run(["pair", f"{check_host(host)}:{check_port(port)}", code], timeout)
    return parse_pair((r.stdout or "") + (r.stderr or ""))


def discovery_off():
    """BEAM_NO_DISCOVERY=1 (every test run sets it): no mDNS. tvcommon.discovery_off's switch."""
    return os.environ.get("BEAM_NO_DISCOVERY", "") not in ("", "0")


def mdns_port(host, timeout=5):
    """The TV's wireless-debugging port, found over mDNS by the adb server (None if not, and
    without asking when BEAM_NO_DISCOVERY is set)."""
    if discovery_off():
        return None
    try:
        return parse_mdns(run(["mdns", "services"], timeout).stdout, host)
    except AdbError:
        return None


# ---------- installed apps ----------

def parse_components(text):
    """Package names from `cmd package query-activities --components`, in order, each once."""
    out = []
    for line in text_of(text).splitlines():
        m = re.fullmatch(r"\s*([^/\s]+)/\S+\s*", line)
        if m and PACKAGE_RE.fullmatch(m.group(1)) and m.group(1) not in out:
            out.append(m.group(1))
    return out


def parse_packages(text):
    """Package names from `pm list packages` ("package:com.example.app" lines)."""
    out = []
    for line in text_of(text).splitlines():
        name = line.strip().removeprefix("package:")
        if line.strip().startswith("package:") and PACKAGE_RE.fullmatch(name) and name not in out:
            out.append(name)
    return out


def launchable(dev):
    """The packages the TV's launcher shows (LEANBACK_LAUNCHER activities). Android before 9
    has no --components: then the apps installed beside the system's (pm list packages -3)."""
    out = dev.shell("cmd", "package", "query-activities", "--components", "-a", "android.intent.action.MAIN",
                    "-c", "android.intent.category.LEANBACK_LAUNCHER")
    pkgs = parse_components(out)
    if pkgs:
        return pkgs
    return parse_packages(dev.shell("pm", "list", "packages", "-3"))


def label_for(pkg, known):
    """A name to show for a package: the one Beam knows (known: {package: name}), else one
    made from the package ("com.hbo.hbonow" -> "Hbonow"). Android only gives real labels to
    code running on the TV, so this is the cheap way."""
    if pkg in known:
        return known[pkg]
    last = pkg.rsplit(".", 1)[-1]
    if last.lower() in ("tv", "android", "androidtv", "app", "leanback", "atv", "ott") and pkg.count(".") > 1:
        last = pkg.rsplit(".", 2)[-2]
    last = re.sub(r"[_-]+", " ", last)
    return last[:1].upper() + last[1:]


# ---------- what's playing ----------

# MediaSessionRecord.dump: "<tag> <package>/<tag> (userId=N)". An app picks the tag, and it
# may hold spaces ("My Player"), so the same tag on both sides marks where the package is.
_RECORD = re.compile(r"^(\s*)(.+?) ([A-Za-z][\w.]*)/\2 \(userId=(-?\d+)\)\s*$")


def _num(text, key, cast=float):
    m = re.search(rf"(?:^|[ ,{{]){re.escape(key)}=(-?[\d.]+)", text)
    try:
        return cast(m.group(1)) if m else None
    except ValueError:
        return None


def parse_playback_state(line):
    """PlaybackState.toString() as {state, position (ms), speed, updated (ms)}, or None."""
    if "PlaybackState {" not in line:
        return None
    m = re.search(r"state=(?:[A-Z_]+\()?(-?\d+)\)?", line)
    return {"state": int(m.group(1)) if m else 0, "position": _num(line, "position", int) or 0,
            "speed": _num(line, "speed") or 0.0, "updated": _num(line, "updated", int) or 0}


def _clean(s):
    """A title as the app set it, minus control characters: it ends up in terminals (status,
    playing) and the bar, so an escape sequence in a title mustn't reach them."""
    s = "".join(c for c in s if unicodedata.category(c) != "Cc").strip()
    return "" if s == "null" else s


def parse_description(text):
    """MediaDescription.toString() is "title, subtitle, description" with "null" for none.
    A title may hold commas itself, so the last two parts are taken off the end."""
    parts = text.split(", ")
    if len(parts) >= 3:
        title, subtitle = ", ".join(parts[:-2]), parts[-2]
    else:
        title, subtitle = text, ""
    return _clean(title), _clean(subtitle)


def parse_media_sessions(text):
    """The sessions in `dumpsys media_session`, in its priority order:
    [{"package", "tag", "active", "state", "position", "speed", "updated", "title", "subtitle"}]."""
    sessions, cur = [], None
    for line in text_of(text).splitlines():
        m = _RECORD.match(line)
        if m:
            cur = {"package": m.group(3), "tag": m.group(2).strip(), "active": False, "state": 0, "position": 0,
                   "speed": 0.0, "updated": 0, "title": "", "subtitle": ""}
            if PACKAGE_RE.fullmatch(cur["package"]):
                sessions.append(cur)
            else:
                cur = None
            continue
        if cur is None:
            continue
        s = line.strip()
        if s.startswith("active="):
            cur["active"] = s == "active=true"
        elif s.startswith("state=") and "PlaybackState {" in s:
            cur.update(parse_playback_state(s))
        elif s.startswith("metadata:"):
            d = re.search(r"description=(.*)$", s)
            if d:
                cur["title"], cur["subtitle"] = parse_description(d.group(1))
        elif s.startswith(("Sessions Stack", "Media button session", "Record for", "Audio playback")):
            cur = None
    return sessions


def parse_uptime(text):
    """/proc/uptime's first number, in ms (Android's elapsedRealtime, which PlaybackState's
    `updated` counts in), or None."""
    m = re.match(r"\s*([\d.]+)\s", text_of(text) + " ")
    return int(float(m.group(1)) * 1000) if m else None


def now_playing_from(text):
    """What plays, from the output of `cat /proc/uptime; dumpsys media_session`: the first
    active session that plays (else the first active one that's paused or buffering) as
    {"package", "title", "subtitle", "state", "position" (s)}, or None."""
    text = text_of(text)
    now = parse_uptime(text.split("\n", 1)[0])
    sessions = [s for s in parse_media_sessions(text) if s["active"]]
    pick = next((s for s in sessions if STATES.get(s["state"]) == "playing"), None) \
        or next((s for s in sessions if STATES.get(s["state"]) in ("paused", "buffering")), None)
    if not pick:
        return None
    pos = pick["position"]
    if STATES.get(pick["state"]) == "playing" and now and pick["updated"] and pick["speed"]:
        pos += max(0, now - pick["updated"]) * pick["speed"]
    return {"package": pick["package"], "title": pick["title"], "subtitle": pick["subtitle"],
            "state": STATES.get(pick["state"], ""), "position": max(0, int(pos // 1000))}


NOW_PLAYING_SCRIPT = "cat /proc/uptime; dumpsys media_session"  # fixed: nothing from the TV or the user


def now_playing(dev, timeout=None):
    return now_playing_from(text_of(dev._adb(["shell", NOW_PLAYING_SCRIPT], timeout).stdout))


def media_key(dev, key):
    """Send a media key to the app that plays (its media session), not the screen's focus."""
    if key not in MEDIA_KEYS:
        raise AdbError(f"not a media key: {key!r}")
    out, err = dev.shell_both("cmd", "media_session", "dispatch", key)
    # Android 9 has no media_session command: "No shell command implementation." on stderr, status 0
    if re.search(r"error|unknown|can't find|no shell command", out + "\n" + err, re.I):
        code = {"fast-forward": "MEDIA_FAST_FORWARD", "rewind": "MEDIA_REWIND", "play-pause": "MEDIA_PLAY_PAUSE",
                "previous": "MEDIA_PREVIOUS"}.get(key, "MEDIA_" + key.upper())
        dev.shell("input", "keyevent", "KEYCODE_" + code)


SEEK_TOLERANCE = 6  # seconds: close enough


def seek(dev, target, tolerance=SEEK_TOLERANCE, rounds=4, max_steps=40, sleep=time.sleep):
    """Step the app that plays toward target seconds with fast-forward and rewind, checking
    where it lands after each round (apps jump 10 to 30 seconds a step). Best effort and
    bounded: at most `rounds` rounds of at most `max_steps` presses, so a long way with small
    steps can end short; the caller compares. The position it ended at; AdbError if nothing
    plays or the app doesn't move."""
    playing = now_playing(dev)
    if not playing:
        raise AdbError("nothing is playing that says where it is")
    step = None
    for _ in range(rounds):
        delta = target - playing["position"]
        if abs(delta) <= tolerance:
            break
        key = "fast-forward" if delta > 0 else "rewind"
        n = 1 if step is None else max(1, min(max_steps, round(abs(delta) / step)))
        before = playing["position"]
        t0 = time.monotonic()
        for _ in range(n):
            media_key(dev, key)
        sleep(0.6)
        playing = now_playing(dev) or playing
        moved = abs(playing["position"] - before - (time.monotonic() - t0 if playing["state"] == "playing" else 0))
        if moved < 1:
            raise AdbError(f"{playing['package']} doesn't jump with fast-forward and rewind, so it can't seek")
        step = max(1.0, moved / n)
    return playing["position"]


# ---------- screens, text, apps ----------

def screencap(dev):
    """The TV's screen as PNG bytes. Protected video (Netflix, live TV, HDMI) comes out black."""
    data = dev.exec_out("screencap", "-p", timeout=max(dev.timeout, 15))
    if not data.startswith(PNG_MAGIC):
        raise AdbError("the TV didn't send a picture" + (f": {text_of(data[:200]).strip()}" if data else ""))
    return data


def looks_black(png):
    """True when a PNG (8-bit RGB or RGBA, as screencap writes) is black all over, as the TV
    returns protected video. zlib only: in a picture of one colour every filtered byte is 0
    but each row's filter byte and the first pixel's, which is stored as it is."""
    try:
        pos, idat, ihdr = 8, [], None
        while pos + 8 <= len(png):
            length, kind = struct.unpack(">I4s", png[pos:pos + 8])
            if kind == b"IHDR":
                ihdr = struct.unpack(">IIBB", png[pos + 8:pos + 18])
            elif kind == b"IDAT":
                idat.append(png[pos + 8:pos + 8 + length])
            elif kind == b"IEND":
                break
            pos += 12 + length
        w, h, depth, ctype = ihdr
        if depth != 8 or ctype not in (2, 6) or not 0 < w * h <= 8192 * 8192:
            return False
        bpp = 3 if ctype == 2 else 4
        size = h * (w * bpp + 1)
        raw = zlib.decompressobj().decompress(b"".join(idat), size + 1)  # no more than it should be
    except (struct.error, zlib.error, TypeError, ValueError):
        return False
    if len(raw) != size or max(raw[1:4]) >= 16:
        return False
    return len(raw) - raw.count(0) <= h * (1 + bpp) + w * bpp


def is_installed(dev, pkg):
    if not PACKAGE_RE.fullmatch(pkg or ""):
        return False
    return dev.shell("pm", "path", pkg).strip().startswith("package:")


def input_text(dev, text):
    """Type into the field with focus, as key presses (`input text`). It types ASCII only,
    and reads %s as a space, so that's how spaces go; a "%s" the user typed is split
    between two calls ("%", then "s..."), so it can't turn into a space."""
    if not text or not all(" " <= c <= "~" for c in text):
        raise AdbError("typing over adb takes plain ASCII letters, digits and punctuation only")
    for part in re.split(r"(?<=%)(?=s)", text):
        dev.shell("input", "text", part.replace(" ", "%s"))


def press(dev, keycode):
    if not re.fullmatch(r"[A-Z0-9_]+", keycode):
        raise AdbError(f"not a key code: {keycode!r}")
    dev.shell("input", "keyevent", "KEYCODE_" + keycode.removeprefix("KEYCODE_"))


def force_stop(dev, pkg):
    if not PACKAGE_RE.fullmatch(pkg or ""):
        raise AdbError(f"not a package name: {pkg!r}")
    dev.shell("am", "force-stop", pkg)


def launch(dev, pkg):
    """Open an installed app at its TV launcher entry: monkey sends it the LEANBACK_LAUNCHER
    intent, so no activity name is needed. AdbError when the app has no such entry."""
    if not PACKAGE_RE.fullmatch(pkg or ""):
        raise AdbError(f"not a package name: {pkg!r}")
    out, err = dev.shell_both("monkey", "-p", pkg, "-c", "android.intent.category.LEANBACK_LAUNCHER", "1")
    said = f"{out}\n{err}"
    # "** No activities found to run, monkey aborted." when there's nothing to open (exit 0 or not)
    if "No activities found" in said or "monkey aborted" in said:
        raise AdbError(f"the TV couldn't open {pkg}: it has no TV launcher entry (see: androidtv apps)")


def open_moonlight(dev, host_uuid, app_id, app_name="Desktop"):
    """Moonlight straight into a host's app, through its launcher-shortcut activity
    (ShortcutTrampoline, extras UUID, AppId and AppName: moonlight-android's AppView and Game)."""
    if not re.fullmatch(r"[0-9A-Fa-f-]{8,64}", host_uuid or "") or not re.fullmatch(r"\d{1,10}", str(app_id)):
        raise AdbError("Moonlight needs the host's ID and the app's number")
    out, err = dev.shell_both("am", "start", "-n", f"{MOONLIGHT}/.ShortcutTrampoline", "--es", "UUID", host_uuid,
                              "--es", "AppId", str(app_id), "--es", "AppName", app_name)
    # am start writes a refused launch ("Error: Activity class ... does not exist") to stderr,
    # and still exits 0 on some versions
    said = "\n".join(x for x in (out, err) if x.strip())
    if re.search(r"^(Error|Exception|java\.lang\.)", said, re.M):
        raise AdbError(f"Moonlight didn't open: {said.strip().splitlines()[-1]}")
