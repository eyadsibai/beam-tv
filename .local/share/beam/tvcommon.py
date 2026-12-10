"""Shared helpers for Beam's tools (beam, lgtv, samsungtv, androidtv, cectv, dlna, cast).

Kept dependency-free (stdlib only) so both plain Python scripts (`dlna`, `cast`)
and `uv run --script` tools (`lgtv`, `samsungtv`) can import it directly.

Run as a script, it is the settings helper the shell tools use:
  tvcommon.py env [--tv NAME] [--sonos NAME]   the chosen TV and speaker, as shell lines
  tvcommon.py tvs [--json] | speakers [--json] list them
  tvcommon.py add-tv NAME KIND HOST [--keep-default] | name-for KIND HOST
  tvcommon.py add-speaker NAME KIND HOST | add-sonos NAME HOST
  tvcommon.py link TV SPEAKER|none | use TV | forget TV
  tvcommon.py set KEY VALUE | unset KEY | get KEY | slug TEXT [DEFAULT] | migrate
"""
import contextlib
import fcntl
import ipaddress
import json
import os
import pathlib
import re
import shlex
import shutil
import socket
import ssl
import stat
import subprocess
import sys
import tempfile
import threading
import urllib.parse
import urllib.request
from xml.sax.saxutils import escape

sys.dont_write_bytecode = True

# ---------- settings: everything in one file, ~/.config/beam/config ----------
#
# Shell syntax (KEY=value lines), so `beam` and `tv-screen` can source it. Any number of
# TVs and speakers, each under a name you pick:
#
#   BEAM_TV=living_room                         the TV commands go to (beam -t NAME for another)
#   BEAM_TV_living_room="lg 192.168.1.20 mac=aa:bb:cc:dd:ee:ff sonos=living_room"
#   BEAM_TV_bedroom="androidtv 192.168.1.31 speaker=den"
#   BEAM_TV_emulator="androidtv 127.0.0.1 api_port=16466 pair_port=16467"   other ports than 6466/6467
#   BEAM_SONOS_living_room=192.168.1.40         a Sonos; a TV's sonos= sends its volume there
#   BEAM_SPEAKER_den="heos 192.168.1.41"        any kind of speaker: sonos, heos (Denon and
#   BEAM_SPEAKER_study="musiccast 192.168.1.42 zone=main"   Marantz) or musiccast (Yamaha)
#
# A TV is "<kind> <address> [mac=...] [speaker=<speaker>]", kind one of lg, samsung,
# androidtv, dlna, or cec: a TV this computer is plugged into, controlled over HDMI-CEC,
# whose address is its CEC adapter ("auto" for the first one) and which may have addr=<n>,
# its CEC logical address when it isn't 0. sonos=<speaker> is the older spelling of
# speaker=, and both work.
# A speaker is "<kind> <address> [zone=...] [pid=...]" (zone: a MusicCast zone, main by
# default; pid: the HEOS player, found by its address when not given). BEAM_SONOS_<name>
# is the same as BEAM_SPEAKER_<name>="sonos <address>"; BEAM_SPEAKER_ wins a tie.
# A speaker can also take port=, for a HEOS or MusicCast on another port.
#
# Pairing keys sit beside the config in keys/, readable only by you, one per TV.
# When the config is read-only (a link from home-manager, say), what the
# tools learn (a TV's new address, its MAC) goes to ~/.local/state/beam/learned instead,
# which the config overrides field by field.

TV_KINDS = {"lg": "lg", "lgtv": "lg", "webos": "lg", "samsung": "samsung", "samsungtv": "samsung",
            "tizen": "samsung", "android": "androidtv", "androidtv": "androidtv", "googletv": "androidtv",
            "dlna": "dlna", "other": "dlna", "cec": "cec", "hdmi": "cec", "hdmicec": "cec"}
NAME_RE = re.compile(r"[a-z0-9_]+")
TV_PREFIX, SONOS_PREFIX, SPEAKER_PREFIX = "BEAM_TV_", "BEAM_SONOS_", "BEAM_SPEAKER_"
SPEAKER_KINDS = {"sonos": "sonos", "heos": "heos", "denon": "heos", "marantz": "heos",
                 "musiccast": "musiccast", "yamaha": "musiccast"}
SPEAKER_RE = re.compile(r"[\d.]+|[\w.-]+\.local")  # -s address: what isn't a speaker's name
HOSTNAME_RE = re.compile(r"[A-Za-z0-9](?:[A-Za-z0-9.-]{0,252})")  # -s kind:address takes any host name


def speaker_address(want):
    """(kind or None, address) when `want` is an address (-s 192.168.1.41, -s den.local)
    or kind:address (-s heos:192.168.1.41, -s musiccast:receiver); else None."""
    kind, colon, host = (want or "").partition(":")
    kind = SPEAKER_KINDS.get(kind.lower()) if colon else None  # heos:, denon:, Yamaha:, ...
    if kind:
        try:
            return kind, str(ipaddress.ip_address(host))
        except ValueError:
            pass
        if HOSTNAME_RE.fullmatch(host) and ".." not in host:
            return kind, host
        raise LookupError(f"not a host name or IP address: {host!r}")
    return (None, want) if SPEAKER_RE.fullmatch(want or "") else None


def config_dir():
    return pathlib.Path(os.environ.get("XDG_CONFIG_HOME") or pathlib.Path.home() / ".config") / "beam"


def config_file():
    return config_dir() / "config"


def learned_file():
    return pathlib.Path(os.environ.get("XDG_STATE_HOME") or pathlib.Path.home() / ".local" / "state") / "beam" / "learned"


def secret_file(name):
    """A key shared by every TV, e.g. secret_file("androidtv-cert.pem")."""
    return config_dir() / "keys" / name


def tv_secret(kind, name):
    """The current `kind` TV's own pairing key or token, e.g. tv_secret("lg", "client-key")."""
    return config_dir() / "keys" / f"{current_name(kind)}.{kind}-{name}"


def slug(text, default="tv"):
    """A TV or speaker name from free text: "Living Room" -> living_room."""
    s = re.sub(r"[^a-z0-9]+", "_", (text or "").lower()).strip("_")[:24].strip("_")
    return s or default


def parse_settings(text):
    """KEY=value lines as the shell reads them (quotes, `export`, $HOME), comments skipped."""
    out = {}
    for line in text.splitlines():
        m = re.match(r"\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)=(.*)$", line)
        if not m:
            continue
        try:
            words = _shell_words(m.group(2))
        except ValueError:
            continue
        out[m.group(1)] = " ".join(words)
    return out


_VAR = re.compile(r"\$(?:\{([A-Za-z_][A-Za-z0-9_]*)\}|([A-Za-z_][A-Za-z0-9_]*))")


def _expand(text):
    """$VAR and ${VAR} as the shell expands them (unset is empty)."""
    return _VAR.sub(lambda m: os.environ.get(m.group(1) or m.group(2), ""), text)


def _shell_words(text):
    """The words of a value the way bash reads it: '...' is literal, "..." and bare words
    expand $VAR, backslashes escape, # at the start of a word starts a comment."""
    words, word, started, i, n = [], [], False, 0, len(text)
    lit = []  # characters waiting to be expanded (bare or in double quotes)

    def flush():
        if lit:
            word.append(_expand("".join(lit)))
            lit.clear()

    while i < n:
        c = text[i]
        if c in " \t":
            if started:
                flush()
                words.append("".join(word))
                word, started = [], False
            i += 1
        elif c == "#" and not started:
            break
        elif c == "'":
            end = text.find("'", i + 1)
            if end < 0:
                raise ValueError("no closing quotation")
            flush()
            word.append(text[i + 1:end])
            started, i = True, end + 1
        elif c == '"':
            flush()  # the quotes end a variable name: "$HOME"x is $HOME then x
            i += 1
            while True:
                if i >= n:
                    raise ValueError("no closing quotation")
                c = text[i]
                if c == '"':
                    flush()
                    i += 1
                    break
                if c == "\\" and i + 1 < n and text[i + 1] in '"\\$`':
                    flush()
                    word.append(text[i + 1])
                    i += 2
                else:
                    lit.append(c)
                    i += 1
            started = True
        elif c == "\\":
            if i + 1 < n:
                flush()
                word.append(text[i + 1])
            started, i = True, i + 2
        else:
            lit.append(c)
            started, i = True, i + 1
    if started:
        flush()
        words.append("".join(word))
    return words


def read_settings(path):
    try:
        return parse_settings(pathlib.Path(path).read_text())
    except OSError:
        return {}


def parse_tv(value):
    """"lg 192.168.1.20 mac=... sonos=..." -> {"kind", "host", "mac", "sonos", ...}."""
    out, plain = {}, []
    for word in (value or "").split():
        k, eq, v = word.partition("=")
        if eq:
            out[k] = v
        else:
            plain.append(word)
    if plain:
        out["kind"] = TV_KINDS.get(plain[0].lower(), plain[0].lower())
    if len(plain) > 1:
        out["host"] = plain[1]
    return out


def format_tv(tv):
    fields = [tv.get("kind") or "lg", tv.get("host") or ""]
    fields += [f"{k}={v}" for k, v in tv.items() if k not in ("kind", "host", "name") and v]
    return " ".join(f for f in fields if f)


def _is_tv_key(key):
    return key.startswith(TV_PREFIX) and NAME_RE.fullmatch(key[len(TV_PREFIX):]) is not None


def settings(migrate_first=True):
    """Every saved setting: what the tools learned, overridden by the config (TVs field by field).
    migrate_first=False only reads: it leaves an old layout where it is (see needs_migration)."""
    if migrate_first:
        migrate()
    learned, conf = read_settings(learned_file()), read_settings(config_file())
    out = learned | conf
    for key in learned.keys() & conf.keys():
        if _is_tv_key(key):
            out[key] = format_tv(merge_tv(parse_tv(learned[key]), parse_tv(conf[key])))
    return out


LINK_FIELDS = ("speaker", "sonos")


def merge_tv(learned, conf):
    """A TV's fields from the learned file, overridden by the config's field by field; but
    speaker= and sonos= are one setting (the link, spelled for the speaker's kind), so a
    link in the config replaces the learned one whichever way either is written."""
    if any(conf.get(k) for k in LINK_FIELDS):
        learned = {k: v for k, v in learned.items() if k not in LINK_FIELDS}
    return learned | conf


def setting(name, default=None):
    """A setting from the environment first, then the saved settings."""
    return os.environ.get(name) or settings().get(name) or default


def tvs(s=None):
    """{name: {"name", "kind", "host", "mac", "sonos"}} in the order they were added."""
    s = settings() if s is None else s
    return {k[len(TV_PREFIX):]: {"name": k[len(TV_PREFIX):]} | parse_tv(v) for k, v in s.items() if _is_tv_key(k)}


def parse_speaker(value):
    """"heos 192.168.1.41 pid=5" -> {"kind", "host", "pid"}; a bare address is a Sonos."""
    spk = parse_tv(value)
    words = (value or "").split()
    if len(words) == 1 and "=" not in words[0] and words[0].lower() not in SPEAKER_KINDS:
        return {"kind": "sonos", "host": words[0]}
    spk["kind"] = SPEAKER_KINDS.get(spk.get("kind", ""), spk.get("kind", ""))
    return spk


def all_speakers(s=None):
    """{name: {"name", "kind", "host", ...}} for every speaker: BEAM_SONOS_<name>=<address>
    (a Sonos, as it has always been written) and BEAM_SPEAKER_<name>="<kind> <address> ...".
    When both name the same speaker, BEAM_SPEAKER_ wins."""
    s = settings() if s is None else s
    out = {}
    for prefix in (SONOS_PREFIX, SPEAKER_PREFIX):
        for k, v in s.items():
            name = k[len(prefix):]
            if not (k.startswith(prefix) and NAME_RE.fullmatch(name)):
                continue
            spk = {"kind": "sonos", "host": v} if prefix == SONOS_PREFIX else parse_speaker(v)
            out[name] = {"name": name} | spk
    return out


def speakers(s=None):
    """{name: address} for every speaker, whatever its kind (see all_speakers)."""
    return {n: spk.get("host", "") for n, spk in all_speakers(s).items()}


def linked_speaker(tv):
    """The name of the speaker a TV's volume goes to: its speaker=, else its sonos=."""
    return (tv or {}).get("speaker") or (tv or {}).get("sonos") or None


def _pick(want, names, what):
    """A name from `names` by exact name, then unique prefix; LookupError otherwise."""
    if want in names:
        return want
    w = slug(want, "")
    starts = [n for n in names if n.startswith(w)] if w else []
    if len(starts) == 1:
        return starts[0]
    known = ", ".join(names) or "none yet; run: beam setup"
    raise LookupError(f"no {what} called {want!r} ({'several match' if starts else 'known: ' + known})")


def resolve_tv(want=None, s=None):
    """The TV to use: `want`, else $BEAM_TV, else the config's BEAM_TV, else the only (or
    first) one. None when no TV is set up. A kind (lg, samsung, ...) picks the only TV of
    that kind. Raises LookupError for a name that isn't there."""
    s = settings() if s is None else s
    all_tvs = tvs(s)
    want = want or os.environ.get("BEAM_TV") or s.get("BEAM_TV")
    if not all_tvs:
        return None
    if not want:
        return next(iter(all_tvs.values()))
    if want not in all_tvs and want.lower() in TV_KINDS:
        of_kind = [t for t in all_tvs.values() if t.get("kind") == TV_KINDS[want.lower()]]
        if len(of_kind) == 1:
            return of_kind[0]
    return all_tvs[_pick(want, list(all_tvs), "TV")]


def resolve_speaker(want=None, tv=None, s=None, only_if_one=False):
    """The speaker to use, {"name", "kind", "host", ...}: `want` (a name, an address, or
    kind:address such as heos:192.168.1.41), else $BEAM_SPEAKER or $BEAM_SONOS, else the
    TV's speaker= (or sonos=), else, with only_if_one, the only speaker. None if none. An
    address that isn't set up is taken as a Sonos unless its kind is given."""
    s = settings() if s is None else s
    spk = all_speakers(s)
    want = want or os.environ.get("BEAM_SPEAKER") or os.environ.get("BEAM_SONOS")
    if want:
        if want in spk:  # a name first, even one that looks like an address
            return spk[want]
        m = speaker_address(want)
        if m:
            kind, host = m
            known = next((d for d in spk.values() if d.get("host") == host and (not kind or d["kind"] == kind)), None)
            return known or {"name": None, "kind": kind or "sonos", "host": host}
        return spk[_pick(want, list(spk), "speaker")]
    linked = linked_speaker(tv)
    if linked in spk:
        return spk[linked]
    if only_if_one and len(spk) == 1:
        return next(iter(spk.values()))
    return None


def resolve_sonos(want=None, tv=None, s=None, only_if_one=False):
    """(name, address) of the speaker to use, whatever its kind (see resolve_speaker);
    (None, None) if none."""
    spk = resolve_speaker(want, tv, s, only_if_one)
    return (spk["name"], spk["host"]) if spk else (None, None)


def tv_brand():
    """The kind of the current TV: lg, samsung, androidtv, dlna or cec (lg when none is set up)."""
    try:
        tv = resolve_tv()
    except LookupError:
        tv = None
    return (tv or {}).get("kind") or "lg"


def current_name(kind):
    """The current TV's name when it is a `kind` TV, else the name one would get (its kind)."""
    try:
        tv = resolve_tv()
    except LookupError:
        tv = None
    return tv["name"] if tv and tv.get("kind") == kind else kind


def config_writable():
    """Can the config be changed? A link (from home-manager or a dotfiles repo, say) is
    written through, so this asks about the file it points to and its folder."""
    f = config_file().resolve()
    if f.exists():
        return os.access(f, os.W_OK) and os.access(f.parent, os.W_OK)
    d = f.parent
    while not d.exists() and d != d.parent:
        d = d.parent
    return os.access(d, os.W_OK)


class ReadOnlyConfig(ValueError):
    pass


def _require_editable(*keys):
    """Fail, before changing anything, when the read-only config itself sets one of `keys`:
    what's saved in the learned file instead can't override or remove it."""
    if config_writable():
        return
    conf = config_file()
    if any(k in read_settings(conf) for k in keys):
        raise ReadOnlyConfig(f"your config ({conf}) is read-only (e.g. managed by home-manager) "
                             "and sets this; edit it there")


_lock_held = threading.local()


@contextlib.contextmanager
def _locked():
    """Hold Beam's settings lock while a file is read, changed and written back. It lives in
    the state folder, not beside the config, which may be in someone's dotfiles. A thread
    that holds it already just goes on (flock would wait on itself), so a whole update can
    hold it around the writes inside."""
    if getattr(_lock_held, "depth", 0):
        _lock_held.depth += 1
        try:
            yield
        finally:
            _lock_held.depth -= 1
        return
    d = learned_file().parent
    d.mkdir(parents=True, exist_ok=True)
    with open(d / "settings.lock", "a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        _lock_held.depth = 1
        try:
            yield
        finally:
            _lock_held.depth = 0
            fcntl.flock(lock, fcntl.LOCK_UN)


def _replace_text(path, text, mode):
    """Write `text` to a new file next to `path` and move it into place, so a reader never
    sees half a file."""
    fd, tmp = tempfile.mkstemp(dir=path.parent, prefix="." + path.name + ".")
    try:
        with os.fdopen(fd, "w") as f:
            f.write(text)
        os.chmod(tmp, mode)
        os.replace(tmp, path)
    except BaseException:
        with contextlib.suppress(OSError):
            os.unlink(tmp)
        raise


def _write_setting(path, key, value):
    """Set KEY=value (None removes it). Every real assignment of KEY is changed (the first
    one replaced, the rest dropped); a commented-out one (an example) is left alone unless
    there's no real one, when it's uncommented in place. A linked file is written through,
    so the link stays a link."""
    path = pathlib.Path(path).resolve()
    path.parent.mkdir(parents=True, exist_ok=True)
    line = f"{key}={shlex.quote(str(value))}" if value is not None else None
    real = re.compile(rf"\s*(?:export\s+)?{re.escape(key)}=")
    commented = re.compile(rf"\s*#\s*(?:export\s+)?{re.escape(key)}=")
    with _locked():
        try:
            lines = path.read_text().splitlines()
            mode = path.stat().st_mode & 0o777
        except FileNotFoundError:  # anything else (unreadable, say) must not wipe the file
            lines, mode = [], 0o644
        hits = [i for i, old in enumerate(lines) if real.match(old)]
        if line is None:
            if not hits:
                return
            lines = [old for i, old in enumerate(lines) if i not in hits]
        elif hits:
            lines[hits[0]] = line
            lines = [old for i, old in enumerate(lines) if i not in hits[1:]]
        else:
            example = next((i for i, old in enumerate(lines) if commented.match(old)), None)
            if example is None:
                lines.append(line)
            else:
                lines[example] = line
        _replace_text(path, "\n".join(lines) + "\n", mode)


def save_setting(key, value):
    """Save KEY=value (None removes it) in the config, or in the learned file when the
    config is read-only. Returns the file written."""
    migrate()
    target = config_file() if config_writable() else learned_file()
    if read_settings(target).get(key) != (None if value is None else str(value)):
        _write_setting(target, key, value)
    return target


def save_tv(name, tv):
    if not NAME_RE.fullmatch(name or ""):
        raise ValueError(f"a TV's name is lowercase letters, digits and _, not {name!r}")
    return save_setting(TV_PREFIX + name, format_tv(tv))


def add_tv(name, kind, host, make_default=True):
    """Add (or update) the TV `name`; keeps its MAC and speaker while the address is the same."""
    old = tvs().get(name, {})
    tv = {"kind": TV_KINDS.get(kind, kind), "host": host}
    if old.get("host") == host:
        tv |= {k: v for k, v in old.items() if k not in ("name", "kind", "host")}
    else:
        tv |= {k: old[k] for k in ("sonos", "speaker") if old.get(k)}
    save_tv(name, tv)
    if make_default or not settings().get("BEAM_TV"):
        save_setting("BEAM_TV", name)
    return name


def name_for(kind, host):
    """The name of the TV at `host`, or a new, unused one for a `kind` TV."""
    all_tvs = tvs()
    for t in all_tvs.values():
        if t.get("host") == host:
            return t["name"]
    base = TV_KINDS.get(kind, kind)
    if base not in all_tvs:
        return base
    n = 2
    while f"{base}{n}" in all_tvs:
        n += 1
    return f"{base}{n}"


def adopt_tv(kind, host):
    """Make the TV at `host` the current one, adding it if new (for `lgtv pair` and friends)."""
    return add_tv(name_for(kind, host), kind, host)


def use_tv(name):
    name = _pick(name, list(tvs()), "TV")
    _require_editable("BEAM_TV")
    save_setting("BEAM_TV", name)
    return name


def forget_tv(name):
    name = _pick(name, list(tvs()), "TV")
    _require_editable(TV_PREFIX + name)
    if settings().get("BEAM_TV") == name:
        _require_editable("BEAM_TV")
    save_setting(TV_PREFIX + name, None)
    for f in (config_dir() / "keys").glob(f"{name}.*"):
        f.unlink()
    s = settings()
    if s.get("BEAM_TV") == name:
        rest = list(tvs(s))
        save_setting("BEAM_TV", rest[0] if rest else None)
    return name


HOST_RE = re.compile(r"[A-Za-z0-9][A-Za-z0-9.:-]*")


def add_sonos(name, host):
    return add_speaker(name, "sonos", host)


def add_speaker(name, kind, host):
    """Save a speaker. A Sonos is written BEAM_SONOS_<name>=<address>, as always; the other
    kinds BEAM_SPEAKER_<name>="<kind> <address>"."""
    if not NAME_RE.fullmatch(name or ""):
        raise ValueError(f"a speaker's name is lowercase letters, digits and _, not {name!r}")
    kind = SPEAKER_KINDS.get((kind or "").lower())
    if not kind:
        raise ValueError("a speaker's kind is sonos, heos or musiccast")
    if not HOST_RE.fullmatch(host or ""):
        raise ValueError(f"not an address: {host!r}")
    if kind == "sonos" and SPEAKER_PREFIX + name not in settings():
        return save_setting(SONOS_PREFIX + name, host)
    return save_setting(SPEAKER_PREFIX + name, f"{kind} {host}")


def link_sonos(tv_name, speaker_name):
    """Send the TV's volume to this speaker (None: the TV's own speakers). A Sonos is
    written sonos=<name>, as always, any other speaker speaker=<name>."""
    tv = tvs()[_pick(tv_name, list(tvs()), "TV")]
    tv["sonos"] = tv["speaker"] = None
    if speaker_name:
        spk = all_speakers()
        speaker_name = _pick(speaker_name, list(spk), "speaker")
        tv["sonos" if spk[speaker_name]["kind"] == "sonos" else "speaker"] = speaker_name
    tv = {k: v for k, v in tv.items() if v}
    if not config_writable():
        # The learned file loses to the read-only config field by field: a speaker= or sonos=
        # there would still pick the speaker, whatever is saved here
        conf_tv = parse_tv(read_settings(config_file()).get(TV_PREFIX + tv["name"]))
        if linked_speaker(merge_tv(tv, conf_tv)) != linked_speaker(tv):
            raise ReadOnlyConfig(f"your config ({config_file()}) is read-only (e.g. managed by home-manager) "
                                 f"and links {tv['name']} to {linked_speaker(conf_tv)}; edit it there")
    save_tv(tv["name"], tv)


link_speaker = link_sonos


def tv_conf(kind):
    """The current TV's {"name", "host", "mac"} when it is a `kind` TV, else {}. An Android
    TV also has "api_port" and "pair_port" when set, and, set up for network debugging,
    "adb" (1) and maybe "adbport"."""
    try:
        tv = resolve_tv()
    except LookupError:
        return {}
    if not tv or tv.get("kind") != kind:
        return {}
    out = {k: tv[k] for k in ("name", "host", "mac", "api_port", "pair_port", "adb", "adbport") if tv.get(k)}
    if not flag_on(out.get("adb")):  # adb=0 (or no, off) written by hand turns it off
        out.pop("adb", None)
    return out


def flag_on(value):
    """Whether a yes/no field on a TV's line (adb=1) is on: set, and not 0, no, false or off."""
    return bool(value) and str(value).strip().lower() not in ("0", "no", "false", "off")


def save_tv_conf(kind, host=None, mac=None):
    """Remember what a tool learned about the current TV (a new address, its MAC). With no
    TV set up yet, this one becomes the first. Another kind of TV is left alone."""
    try:
        tv = resolve_tv()
    except LookupError:
        return
    if tv is None:
        if host:
            name = add_tv(kind, kind, host)
            if mac:
                save_tv(name, tvs()[name] | {"mac": mac})
        return
    if tv.get("kind") != kind:
        return
    new = tv | {k: v for k, v in (("host", host), ("mac", mac)) if v}
    if new != tv:
        save_tv(tv["name"], new)


def set_tv_fields(kind, requires=(), **fields):
    """Set fields on the current `kind` TV's line (adb=1, say); None or "" removes one.
    False when the current TV isn't a `kind` TV; ReadOnlyConfig when a read-only config
    itself sets one of them otherwise. The read, the merge and the writes happen under one
    lock, so two updates at once (a port found again while `adb off` runs) can't undo
    each other. `requires`: fields the line must still have, or nothing changes (False)."""
    for k, v in fields.items():
        if not re.fullmatch(r"[a-z][a-z0-9_]*", k) or k in ("name", "kind", "host"):
            raise ValueError(f"not a field Beam keeps on a TV's line: {k!r}")
        if v is not None and not re.fullmatch(r"[\w.:-]*", str(v)):
            raise ValueError(f"not a value for {k}: {v!r}")
    with _locked():
        return _set_tv_fields(kind, fields, requires)


def _set_tv_fields(kind, fields, requires):
    try:
        tv = resolve_tv()
    except LookupError:
        return False
    if not tv or tv.get("kind") != kind or not all(flag_on(tv.get(r)) for r in requires):
        return False
    key = TV_PREFIX + tv["name"]
    if not config_writable():
        # The learned file can't take away (or change) what the read-only config says
        fixed = parse_tv(read_settings(config_file()).get(key, ""))
        clash = [k for k, v in fields.items() if k in fixed and fixed[k] != (str(v) if v else "")]
        if clash:
            raise ReadOnlyConfig(f"your config ({config_file()}) is read-only (e.g. managed by home-manager) and "
                                 f"sets {', '.join(c + '=' + fixed[c] for c in clash)} on {key}; edit it there")
    new = {k: v for k, v in (tv | {k: (str(v) if v else "") for k, v in fields.items()}).items() if v}
    if new != tv:
        save_tv(tv["name"], new)
    if config_writable():
        # settings() adds a learned copy of the line's fields under the config's, so a field
        # removed here must go from there too, or it comes back
        old = read_settings(learned_file()).get(key)
        gone = [k for k, v in fields.items() if not v]
        if old and any(k in parse_tv(old) for k in gone):
            _write_setting(learned_file(), key, format_tv({k: v for k, v in parse_tv(old).items() if k not in gone}))
    return True


# ---------- moving settings over from the old layout ----------
# Before Beam: ~/.config/media/config (MEDIA_*), ~/.config/media/scenes/,
# ~/.config/lgtv/{config.json,client-key,devmode-token}, ~/.config/samsungtv/{config.json,token}.

def _old_dir(name):
    return pathlib.Path(os.environ.get("XDG_CONFIG_HOME") or pathlib.Path.home() / ".config") / name


def _migrated_marker():
    return learned_file().parent / "migrated"


def needs_migration():
    """Is there an old layout that migrate() hasn't brought over yet?"""
    return not _migrated_marker().exists() and any(_old_dir(n).exists() for n in ("media", "lgtv", "samsungtv"))


def migrate():
    """Bring settings over from the old layout, once, filling in only what Beam doesn't
    have yet (a config, keys or scenes that dotfiles put in place first are kept). The
    old files are copied, not removed."""
    if not needs_migration():
        return
    marker = _migrated_marker()
    old_media, old_lg, old_samsung = _old_dir("media"), _old_dir("lgtv"), _old_dir("samsungtv")
    new = config_dir()
    new.mkdir(mode=0o700, parents=True, exist_ok=True)
    old_conf = old_media / "config"
    old = read_settings(old_conf)
    current = read_settings(learned_file()) | read_settings(config_file())
    have_tvs = any(_is_tv_key(k) for k in current)
    kind = TV_KINDS.get((old.get("MEDIA_TV") or "lg").lower(), "lg")
    # The keys go to the TV of that kind the config names, if it already names one
    name = next((k[len(TV_PREFIX):] for k, v in current.items() if _is_tv_key(k) and parse_tv(v).get("kind") == kind),
                {"dlna": "tv"}.get(kind, kind))
    saved = read_json({"lg": old_lg, "samsung": old_samsung}.get(kind, old_lg) / "config.json")
    host = old.get("CAST_HOST") if kind == "dlna" else saved.get("host")
    entries = {}
    if host and not have_tvs:
        tv = {"kind": kind, "host": host, "mac": saved.get("mac")}
        if old.get("MEDIA_SONOS"):
            tv["sonos"] = "sonos"
        entries = {"BEAM_TV": name, TV_PREFIX + name: format_tv(tv)}
    if old.get("MEDIA_SONOS") and not speakers(current):
        entries[SONOS_PREFIX + "sonos"] = old["MEDIA_SONOS"]
    if old.get("MEDIA_VIDEO_DIRS") and "BEAM_VIDEO_DIRS" not in current:
        entries["BEAM_VIDEO_DIRS"] = old["MEDIA_VIDEO_DIRS"]

    keys = {"lg": [(old_lg / "client-key", "lg-client-key"), (old_lg / "devmode-token", "lg-devmode-token")],
            "samsung": [(old_samsung / "token", "samsung-token")]}.get(kind, [])
    for src, dst in keys:
        target = new / "keys" / f"{name}.{dst}"
        if src.is_file() and not target.exists():
            write_private(target, src.read_text())

    managed = old_conf.is_symlink() and not os.access(old_conf.resolve(), os.W_OK)
    conf_exists = config_file().exists() or config_file().is_symlink()
    target = config_file() if not conf_exists and not managed and config_writable() else learned_file()
    if old_conf.exists() and not managed and not conf_exists:
        # Keep the user's comments and other settings; the old TV lines become the new ones
        kept = [ln for ln in old_conf.read_text().splitlines()
                if not re.match(r"\s*#?\s*(?:export\s+)?(MEDIA_TV|MEDIA_SONOS|MEDIA_VIDEO_DIRS|CAST_HOST)=", ln)]
        config_file().write_text("\n".join(kept) + ("\n" if kept else ""))
    elif managed and not conf_exists:
        for k, v in old.items():  # the rest of a managed file, so nothing stops working
            if not k.startswith("MEDIA_") and k != "CAST_HOST":
                entries.setdefault(k, v)
        print(f"beam: {old_conf} is managed by another tool; move it to {config_file()} there\n"
              f"      (see `beam tvs` and {learned_file()} for the new lines)", file=sys.stderr)
    for k, v in entries.items():
        _write_setting(target, k, v)

    scenes = old_media / "scenes"
    if scenes.is_dir() and not (new / "scenes").exists():
        shutil.copytree(scenes, new / "scenes", symlinks=True)
    marker.parent.mkdir(parents=True, exist_ok=True)
    marker.write_text("settings copied from ~/.config/media, lgtv and samsungtv\n")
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


def private_dir(path):
    """Make sure `path` is a directory only this user can use, creating it 0700. Refuses a
    symlink, a directory someone else owns, and one others can write to (they could have
    planted files or a socket in it); one of ours that others can only read becomes 0700."""
    path = os.fspath(path)
    with contextlib.suppress(FileExistsError):   # a file or dangling link there: refused below
        os.makedirs(path, mode=0o700, exist_ok=True)
    st = os.lstat(path)
    why = ("it isn't a directory" if not stat.S_ISDIR(st.st_mode)
           else "another user owns it" if st.st_uid != os.getuid()
           else "other users can write to it" if st.st_mode & 0o022
           else None)
    if why:
        prog = os.path.basename(sys.argv[0]) or "beam"
        raise SystemExit(f"{prog}: won't use {path}: {why}. Remove it, or set XDG_RUNTIME_DIR.")
    if st.st_mode & 0o077:
        os.chmod(path, 0o700)
    return path


def runtime_dir(name):
    """A private folder for a tool's sockets and scratch files: $XDG_RUNTIME_DIR/<name>.
    Without XDG_RUNTIME_DIR (always on macOS; ssh and cron on Linux) it's under the per-user
    temp folder on macOS, and /tmp/<name>-<uid> on Linux, checked so another user can't
    have made it first."""
    base = os.environ.get("XDG_RUNTIME_DIR")
    if not base and sys.platform == "darwin":
        tmp = tempfile.gettempdir()   # $TMPDIR: /var/folders/.../T, this user's own
        st = os.stat(tmp)
        if st.st_uid == os.getuid() and not st.st_mode & 0o022:
            base = tmp
    if not base:
        base = private_dir(f"/tmp/{name}-{os.getuid()}")
    return private_dir(os.path.join(base, name))


def write_private(path, text):
    """Write a secret (pairing key, token) readable only by this user: dir 0700, file 0600."""
    path = os.fspath(path)
    d = os.path.dirname(path)
    os.makedirs(d, mode=0o700, exist_ok=True)
    os.chmod(d, 0o700)
    # A new 0600 file moved into place, so a reader never sees an empty or partial key
    _replace_text(pathlib.Path(path), text, 0o600)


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


def mac_for(host):
    """The MAC address of a host we just talked to, from the neighbour (ARP) table; None if unknown.
    `ip neigh` on Linux, `arp -n` on macOS and BSD (which drops leading zeros: 0:e:...)."""
    for cmd, pat in ((["ip", "neigh", "show", host], r"lladdr ([0-9a-f:]{17})"),
                     (["arp", "-n", host], r" at ([0-9a-f]{1,2}(?::[0-9a-f]{1,2}){5})")):
        if not shutil.which(cmd[0]):
            continue
        try:
            out = subprocess.run(cmd, capture_output=True, text=True, timeout=5, check=False).stdout
        except (OSError, subprocess.TimeoutExpired):
            continue
        m = re.search(pat, out.lower())
        if m:
            return ":".join(part.zfill(2) for part in m.group(1).split(":"))
    return None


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


def _shell_env(argv):
    """`env [--tv NAME] [--sonos NAME]`: the chosen TV and speaker as shell assignments."""
    want_tv = want_sonos = None
    while argv:
        flag, value, argv = argv[0], (argv[1] if len(argv) > 1 else ""), argv[2:]
        if flag == "--tv":
            want_tv = value or None
        elif flag == "--sonos":
            want_sonos = value or None
    s = settings()
    tv = resolve_tv(want_tv, s) or {}
    spk = resolve_speaker(want_sonos, tv, s) or {}
    opts = " ".join(f"{k}={spk[k]}" for k in ("zone", "pid", "port") if spk.get(k))
    out = {"BEAM_TV": tv.get("name", ""), "BEAM_TV_KIND": tv.get("kind", ""), "BEAM_TV_HOST": tv.get("host", ""),
           "BEAM_SONOS_NAME": spk.get("name") or "", "BEAM_SONOS_HOST": spk.get("host") or "",
           "BEAM_SPEAKER_KIND": spk.get("kind") or "", "BEAM_SPEAKER_OPTS": opts,
           "BEAM_CONFIGURED": "1" if tv else ""}
    print("\n".join(f"{k}={shlex.quote(v)}" for k, v in out.items()))


def _main(argv):
    cmd, args = (argv[0], argv[1:]) if argv else ("", [])
    try:
        if cmd == "migrate" and not args:
            migrate()
        elif cmd == "env":
            _shell_env(args)
        elif cmd == "set" and len(args) == 2:
            print(save_setting(*args))
        elif cmd == "unset" and len(args) == 1:
            print(save_setting(args[0], None))
        elif cmd == "get" and len(args) == 1:
            value = setting(args[0])
            if value is None:
                return 1
            print(value)
        elif cmd == "tvs" and args in ([], ["--json"]):
            try:
                current = (resolve_tv() or {}).get("name")
            except LookupError:  # BEAM_TV names a TV that's gone: still list the ones there are
                current = None
            rows = [t | {"current": t["name"] == current} for t in tvs().values()]
            if args:
                print(json.dumps(rows))
            for t in [] if args else rows:
                extra = "  ".join(f"{k}={t[k]}" for k in ("mac", "sonos", "speaker") if t.get(k))
                print(f"{'*' if t['current'] else ' '} {t['name']:<14} {t.get('kind', '?'):<10} {t.get('host', ''):<16} {extra}".rstrip())
        elif cmd == "speakers" and args in ([], ["--json"]):
            rows = list(all_speakers().values())
            print(json.dumps(rows) if args else "\n".join(f"  {r['name']:<14} {r['kind']:<10} {r.get('host', '')}"
                                                          for r in rows))
        elif cmd == "add-tv" and len(args) in (3, 4):
            add_tv(args[0], args[1], args[2], make_default=args[3:] != ["--keep-default"])
        elif cmd == "name-for" and len(args) == 2:
            print(name_for(*args))
        elif cmd == "add-sonos" and len(args) == 2:
            add_sonos(*args)
        elif cmd == "add-speaker" and len(args) == 3:
            add_speaker(*args)
        elif cmd == "link" and len(args) == 2:
            link_sonos(args[0], None if args[1] in ("", "none", "-") else args[1])
        elif cmd == "use" and len(args) == 1:
            print(use_tv(args[0]))
        elif cmd == "forget" and len(args) == 1:
            print(forget_tv(args[0]))
        elif cmd == "slug" and len(args) in (1, 2):
            print(slug(*args))
        else:
            print(__doc__.split("Run as a script, ", 1)[1].split("\n", 1)[1].rstrip(), file=sys.stderr)
            return 2
    except (LookupError, ValueError) as e:
        print(f"beam: {str(e).strip(chr(39))}", file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(_main(sys.argv[1:]))
