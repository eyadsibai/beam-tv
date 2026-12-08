"""Shared helpers for Beam's tools (beam, lgtv, samsungtv, androidtv, dlna, cast).

Kept dependency-free (stdlib only) so both plain Python scripts (`dlna`, `cast`)
and `uv run --script` tools (`lgtv`, `samsungtv`) can import it directly.

Run as a script, it is the settings helper the shell tools use:
  tvcommon.py migrate          move settings from the old layout (once)
  tvcommon.py set KEY VALUE    save a setting; prints the file it went to
  tvcommon.py unset KEY        remove a setting
  tvcommon.py use BRAND HOST   make this the TV (BEAM_TV, BEAM_TV_HOST; forgets the old MAC)
  tvcommon.py get KEY          print a setting (environment, then the config)
"""
import contextlib
import json
import os
import pathlib
import re
import shlex
import shutil
import socket
import ssl
import sys
import urllib.parse
import urllib.request
from xml.sax.saxutils import escape

sys.dont_write_bytecode = True

# ---------- settings: everything in one file, ~/.config/beam/config ----------
#
# The config is shell syntax (KEY=value lines), so `beam` and `tv-screen` source it as is.
# Pairing keys sit beside it as private files the tools write themselves. When the config
# is read-only (a link from home-manager, say), what the tools learn (the TV's address,
# its MAC for Wake-on-LAN) goes to ~/.local/state/beam/learned instead, which the config
# overrides.

TV_BRANDS = {"lg": "lg", "lgtv": "lg", "samsung": "samsung", "samsungtv": "samsung",
             "android": "androidtv", "androidtv": "androidtv", "googletv": "androidtv",
             "dlna": "dlna", "other": "dlna"}


def config_dir():
    return pathlib.Path(os.environ.get("XDG_CONFIG_HOME") or pathlib.Path.home() / ".config") / "beam"


def config_file():
    return config_dir() / "config"


def learned_file():
    return pathlib.Path(os.environ.get("XDG_STATE_HOME") or pathlib.Path.home() / ".local" / "state") / "beam" / "learned"


def secret_file(name):
    """A pairing key or token, e.g. secret_file("lg-client-key")."""
    return config_dir() / name


def parse_settings(text):
    """KEY=value lines as the shell reads them (quotes, `export`, $HOME), comments skipped."""
    out = {}
    for line in text.splitlines():
        m = re.match(r"\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)=(.*)$", line)
        if not m:
            continue
        try:
            words = shlex.split(m.group(2), comments=True)
        except ValueError:
            continue
        out[m.group(1)] = os.path.expandvars(" ".join(words))
    return out


def read_settings(path):
    try:
        return parse_settings(pathlib.Path(path).read_text())
    except OSError:
        return {}


def settings():
    """Every saved setting: what the tools learned, overridden by the config."""
    migrate()
    return read_settings(learned_file()) | read_settings(config_file())


def setting(name, default=None):
    """A setting from the environment first, then the saved settings."""
    return os.environ.get(name) or settings().get(name) or default


def tv_brand():
    """Which kind of TV is set up: lg, samsung, androidtv or dlna (lg when nothing is)."""
    raw = (setting("BEAM_TV") or "lg").lower()
    return TV_BRANDS.get(raw, raw)


def config_writable():
    f = config_file()
    if f.is_symlink() or f.exists():
        return os.access(f.resolve(), os.W_OK)
    return True


def _write_setting(path, key, value):
    path = pathlib.Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    line = f"{key}={shlex.quote(str(value))}" if value is not None else None
    try:
        lines = path.read_text().splitlines()
    except OSError:
        lines = []
    pat = re.compile(rf"\s*#?\s*(?:export\s+)?{re.escape(key)}=")
    for i, old in enumerate(lines):
        if pat.match(old):
            if line is None:
                del lines[i]
            else:
                lines[i] = line
            break
    else:
        if line is None:
            return
        lines.append(line)
    tmp = path.with_name(path.name + ".tmp")
    tmp.write_text("\n".join(lines) + "\n")
    os.replace(tmp, path)


def save_setting(key, value):
    """Save KEY=value (None removes it) in the config, or in the learned file when the
    config is read-only. Returns the file written."""
    migrate()
    target = config_file() if config_writable() else learned_file()
    if read_settings(target).get(key) != (None if value is None else str(value)):
        _write_setting(target, key, value)
    return target


def tv_conf(brand):
    """The saved TV's {"host", "mac"} when it is a `brand` TV (or none is set up yet)."""
    s = settings()
    saved = TV_BRANDS.get((s.get("BEAM_TV") or brand).lower())
    if saved != brand:
        return {}
    return {k: v for k, v in (("host", s.get("BEAM_TV_HOST")), ("mac", s.get("BEAM_TV_MAC"))) if v}


def use_tv(brand, host):
    """Make this the TV: its kind and address, forgetting the last one's MAC."""
    save_setting("BEAM_TV", brand)
    save_setting("BEAM_TV_HOST", host)
    save_setting("BEAM_TV_MAC", None)


def save_tv_conf(brand, host=None, mac=None):
    """Remember the TV's address and MAC, unless a different kind of TV is set up."""
    current = TV_BRANDS.get((settings().get("BEAM_TV") or "").lower())
    if current not in (None, brand):
        return
    if current is None:
        save_setting("BEAM_TV", brand)
    if host:
        save_setting("BEAM_TV_HOST", host)
    if mac:
        save_setting("BEAM_TV_MAC", mac)


# ---------- moving settings over from the old layout ----------
# Before Beam: ~/.config/media/config (MEDIA_*), ~/.config/media/scenes/,
# ~/.config/lgtv/{config.json,client-key,devmode-token}, ~/.config/samsungtv/{config.json,token}.

OLD_NAMES = {"MEDIA_TV": "BEAM_TV", "MEDIA_SONOS": "BEAM_SONOS", "MEDIA_VIDEO_DIRS": "BEAM_VIDEO_DIRS"}


def _old_dir(name):
    return pathlib.Path(os.environ.get("XDG_CONFIG_HOME") or pathlib.Path.home() / ".config") / name


def migrate():
    """Bring settings over from the old layout, once: only while ~/.config/beam doesn't
    exist yet. The old files are copied, not removed."""
    new = config_dir()
    old_media, old_lg, old_samsung = _old_dir("media"), _old_dir("lgtv"), _old_dir("samsungtv")
    if new.exists() or not any(p.exists() for p in (old_media, old_lg, old_samsung)):
        return
    new.mkdir(mode=0o700, parents=True)
    for src, dst in ((old_lg / "client-key", "lg-client-key"), (old_lg / "devmode-token", "lg-devmode-token"),
                     (old_samsung / "token", "samsung-token")):
        if src.is_file():
            write_private(secret_file(dst), src.read_text())

    old_conf = old_media / "config"
    values = {OLD_NAMES.get(k, k): v for k, v in read_settings(old_conf).items()}
    brand = TV_BRANDS.get((values.get("BEAM_TV") or "lg").lower(), "lg")
    if brand == "dlna" and values.get("CAST_HOST"):
        values["BEAM_TV_HOST"] = values.pop("CAST_HOST")
    tv = read_json({"lg": old_lg, "samsung": old_samsung}.get(brand, old_lg) / "config.json")
    learned = {"BEAM_TV_HOST": tv.get("host"), "BEAM_TV_MAC": tv.get("mac")}
    if not values.get("BEAM_TV") and (tv.get("host") or brand != "lg"):
        learned["BEAM_TV"] = brand

    managed = old_conf.is_symlink() and not os.access(old_conf.resolve(), os.W_OK)
    if old_conf.exists() and not managed:
        # Keep the user's comments and layout; just rename the settings
        text = old_conf.read_text()
        for old, newname in OLD_NAMES.items():
            text = re.sub(rf"\b{old}=", f"{newname}=", text)
        if brand == "dlna":
            text = re.sub(r"\bCAST_HOST=", "BEAM_TV_HOST=", text)
        config_file().write_text(text)
    elif managed:
        # A file another tool manages: carry its values in the learned file so nothing
        # breaks, and say what to change where it comes from.
        learned = values | {k: v for k, v in learned.items() if v}
        print(f"beam: {old_conf} is managed by another tool; move it to {config_file()} there,\n"
              f"      renaming {', '.join(f'{a} to {b}' for a, b in OLD_NAMES.items())}", file=sys.stderr)
    for k, v in learned.items():
        if v:
            _write_setting(config_file() if config_writable() and not managed else learned_file(), k, v)

    scenes = old_media / "scenes"
    if scenes.is_dir():
        shutil.copytree(scenes, new / "scenes", symlinks=True, dirs_exist_ok=True)
    print(f"beam: settings are now in {new}; the old ~/.config/media, lgtv and samsungtv folders "
          "aren't used any more", file=sys.stderr)

DLNA_FLAGS = "01700000000000000000000000000000"
YT_ID_RE = re.compile(r"(?:v=|youtu\.be/|/shorts/|/embed/|/live/)([\w-]{11})")


def read_json(path, default=None):
    try:
        with open(path) as f:
            return json.load(f)
    except (OSError, ValueError):
        return {} if default is None else default


def write_json(path, data, indent=None):
    path = os.fspath(path)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    tmp = path + ".tmp"
    with open(tmp, "w") as f:
        json.dump(data, f, indent=indent)
        if indent is not None:
            f.write("\n")
    os.replace(tmp, path)


def write_private(path, text):
    """Write a secret (pairing key, token) readable only by this user: dir 0700, file 0600."""
    path = os.fspath(path)
    d = os.path.dirname(path)
    os.makedirs(d, mode=0o700, exist_ok=True)
    os.chmod(d, 0o700)
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w") as f:
        f.write(text)
    os.chmod(path, 0o600)  # O_CREAT's mode doesn't apply to a file that already existed


def no_verify_ssl():
    """TVs serve self-signed certificates on the LAN."""
    ctx = ssl.create_default_context()
    ctx.check_hostname = False
    ctx.verify_mode = ssl.CERT_NONE
    return ctx


def http(url, data=None, headers=None, timeout=10):
    """GET, or POST data (a dict is form-encoded); returns the body as text."""
    body = urllib.parse.urlencode(data).encode() if isinstance(data, dict) else data
    req = urllib.request.Request(url, data=body, headers=headers or {})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return r.read().decode(errors="ignore")


def local_ip_for(host):
    """Outbound IPv4 address used to reach host (no packets sent on UDP connect)."""
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as probe:
        probe.connect((host, 9))
        return probe.getsockname()[0]


def wol_packet(mac):
    raw = re.sub(r"[^0-9a-fA-F]", "", mac or "")
    if len(raw) != 12:
        raise ValueError(f"invalid MAC address: {mac!r}")
    return b"\xff" * 6 + bytes.fromhex(raw) * 16


def send_wol(mac, host=""):
    """Broadcast a Wake-on-LAN magic packet to 255.255.255.255 and host's /24 broadcast."""
    packet = wol_packet(mac)
    targets = {"255.255.255.255"}
    if host and host.count(".") == 3:
        targets.add(host.rsplit(".", 1)[0] + ".255")
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
        s.setsockopt(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
        for target in sorted(targets):
            for port in (9, 7):
                s.sendto(packet, (target, port))


def parse_youtube_id(s):
    m = YT_ID_RE.search(s or "")
    if m:
        return m.group(1)
    if re.fullmatch(r"[\w-]{11}", s or ""):
        return s
    raise ValueError(f"can't find a YouTube video id in {s!r}")


def print_youtube_search(query, n=15):
    """Search YouTube with yt-dlp; one JSON line per video (id, title, channel, ...)."""
    import subprocess
    try:
        r = subprocess.run(["yt-dlp", "--flat-playlist", "-J", "--no-warnings", f"ytsearch{n}:{query}"],
                           capture_output=True, text=True, timeout=60, check=False)
    except FileNotFoundError:
        raise RuntimeError("YouTube search needs yt-dlp") from None
    if r.returncode != 0:
        raise RuntimeError((r.stderr.strip().splitlines() or ["yt-dlp failed"])[-1])
    for e in json.loads(r.stdout).get("entries", []):
        if e.get("id"):
            print(json.dumps({"id": e["id"], "title": e.get("title") or "", "channel": e.get("channel") or "",
                              "duration": e.get("duration"), "live": e.get("live_status") == "is_live",
                              "views": e.get("view_count")}, ensure_ascii=False))


@contextlib.contextmanager
def raw_terminal():
    """Put stdin into raw mode and restore termios settings cleanly on exit."""
    import termios
    import tty

    if not sys.stdin.isatty():
        raise RuntimeError("remote needs a terminal")
    fd = sys.stdin.fileno()
    old = termios.tcgetattr(fd)
    try:
        tty.setraw(fd)
        yield fd
    finally:
        termios.tcsetattr(fd, termios.TCSADRAIN, old)
        print()


def truncate_utf8(text, max_bytes=110):
    """LG's DLNA player silently ignores items whose UTF-8 title exceeds ~128 bytes."""
    raw = (text or "").encode("utf-8")
    if len(raw) <= max_bytes:
        return text or ""
    return raw[: max_bytes - 3].decode("utf-8", errors="ignore").rstrip() + "…"


def didl_video_metadata(title, url, mime, subs_url=None, pinfo=None):
    safe_title = truncate_utf8(title)
    protocol = pinfo or f"http-get:*:{mime}:*"
    sub_res = (
        f'<res protocolInfo="http-get:*:text/srt:*">{escape(subs_url)}</res>'
        f'<sec:CaptionInfoEx sec:type="srt">{escape(subs_url)}</sec:CaptionInfoEx>'
    ) if subs_url else ""
    return (
        '<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" '
        'xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" '
        'xmlns:sec="http://www.sec.co.kr/">'
        f'<item id="0" parentID="-1" restricted="1"><dc:title>{escape(safe_title)}</dc:title>'
        '<upnp:class>object.item.videoItem</upnp:class>'
        f'<res protocolInfo="{protocol}">{escape(url)}</res>{sub_res}</item></DIDL-Lite>'
    )


def parse_byte_range(header, size):
    """Parse an HTTP Range header against file `size`.

    Returns `("full", 0, size - 1)` when no Range is requested,
    `("partial", start, end)` for a valid byte range, or `("invalid", 0, -1)` for 416.
    """
    m = re.match(r"bytes=(\d*)-(\d*)", header or "")
    if not (m and (m.group(1) or m.group(2))):
        return "full", 0, size - 1
    if size <= 0:
        return "invalid", 0, -1
    if m.group(1):
        start = int(m.group(1))
        end = int(m.group(2)) if m.group(2) else size - 1
    else:
        suffix = int(m.group(2))
        if suffix <= 0:
            return "invalid", 0, -1
        start = max(0, size - suffix)
        end = size - 1
    end = min(end, size - 1)
    if start >= size or start > end:
        return "invalid", 0, -1
    return "partial", start, end


def serve_bytes(handler, data, content_type, body=True):
    handler.send_response(200)
    handler.send_header("Content-Type", content_type)
    handler.send_header("Content-Length", str(len(data)))
    handler.end_headers()
    if body:
        try:
            handler.wfile.write(data)
        except (BrokenPipeError, ConnectionResetError):
            pass


def serve_range_file(handler, path, mime, body=True, subs_url=None, op="01"):
    """Serve `path` with HTTP Range seeking and DLNA streaming/subtitle headers."""
    size = os.path.getsize(path)
    kind, start, end = parse_byte_range(handler.headers.get("Range"), size)
    if kind == "invalid":
        handler.send_error(416)
        return
    if kind == "partial":
        handler.send_response(206)
        handler.send_header("Content-Range", f"bytes {start}-{end}/{size}")
    else:
        handler.send_response(200)
    length = 0 if size == 0 else (end - start + 1)
    handler.send_header("Content-Type", mime)
    handler.send_header("Accept-Ranges", "bytes")
    handler.send_header("Content-Length", str(length))
    handler.send_header("transferMode.dlna.org", "Streaming")
    handler.send_header("contentFeatures.dlna.org", f"DLNA.ORG_OP={op};DLNA.ORG_FLAGS={DLNA_FLAGS}")
    if subs_url:
        handler.send_header("CaptionInfo.sec", subs_url)
    handler.end_headers()
    if not body or length == 0:
        return
    with open(path, "rb") as f:
        f.seek(start)
        left = length
        try:
            while left > 0:
                chunk = f.read(min(1 << 20, left))
                if not chunk:
                    break
                handler.wfile.write(chunk)
                left -= len(chunk)
        except (BrokenPipeError, ConnectionResetError):
            pass


def _main(argv):
    if argv[:1] == ["migrate"] and len(argv) == 1:
        migrate()
    elif argv[:1] == ["set"] and len(argv) == 3:
        print(save_setting(argv[1], argv[2]))
    elif argv[:1] == ["unset"] and len(argv) == 2:
        print(save_setting(argv[1], None))
    elif argv[:1] == ["use"] and len(argv) == 3:
        use_tv(TV_BRANDS.get(argv[1].lower(), argv[1]), argv[2])
    elif argv[:1] == ["get"] and len(argv) == 2:
        value = setting(argv[1])
        if value is None:
            return 1
        print(value)
    else:
        print(__doc__.split("Run as a script, ", 1)[1].split("\n", 1)[1].rstrip(), file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(_main(sys.argv[1:]))
