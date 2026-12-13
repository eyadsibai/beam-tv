"""Shared helpers for Beam's tools (beam, samsungtv, androidtv, dlna, cast).

Kept dependency-free (stdlib only) so both plain Python scripts (`dlna`, `cast`)
and `uv run --script` tools (`samsungtv`, `androidtv`) can import it directly.

Run as a script, it is the settings helper the shell tools use:
  tvcommon.py env [--tv NAME] [--sonos NAME]   the chosen TV and speaker, as shell lines
  tvcommon.py tvs [--json] | speakers [--json] list them
  tvcommon.py tv-named WORD                    the TV WORD names, by name or unique prefix
  tvcommon.py add-tv NAME KIND HOST [--keep-default] | name-for KIND HOST | tv-set NAME cast ID
  tvcommon.py add-speaker NAME KIND HOST | add-sonos NAME HOST
  tvcommon.py link TV SPEAKER|none | use TV | forget TV
  tvcommon.py set KEY VALUE | unset KEY | get KEY | slug TEXT [DEFAULT] | migrate
  tvcommon.py ytsearch --stdin                 search YouTube (the search on stdin): JSON lines
"""
import os
import signal
import sys


def _supervise(argv):
    """beam's last act (run_last, and the servers it starts): it becomes this, which runs the
    program and writes the command's line as the bash beam would have (BEAM_LOG_CMD), however
    the program ends: one that never started (its interpreter or uv couldn't) gets its line too.

    Only os, signal and sys until the program has ended (the rest of this module, ssl and
    urllib among it, costs tens of milliseconds; it's loaded for the line, afterwards).
    - TERM and HUP for beam (the remote stopping a search to start afresh) go on to it.
    - INT goes on to it too, unless beam is the terminal's foreground: Ctrl-C there reaches
      both already. If INT came ignored (a background job), it stays ignored, in it too.
    - Those signals are held from before the fork until the program's pid is known (and, in
      the program, until exec), so none arriving then is lost.
    - The program starts with the signal dispositions it would have had from bash: SIGPIPE
      and SIGXFSZ at their defaults (Python ignores them in itself).
    - It ends as the program did: with its code, or by the same signal (exit 128+N for one
      that dumps core, so Python isn't the one that leaves a core).
    - The program is found on PATH once, as bash would, and that exact file is run: a broken
      one fails as such (127 not found, 126 can't run: its interpreter gone, say), never
      falling through to another further on PATH, nor to one in the current folder unless
      PATH names it (an empty entry)."""
    cmd, start = os.environ.pop("BEAM_LOG_CMD", ""), os.environ.pop("BEAM_LOG_START", "")
    quiet = os.environ.pop("BEAM_LOG_QUIET", "")
    errfile = os.environ.get("BEAM_ERRFILE", "")   # the program says why it failed there
    name, exe = argv[0], argv[0]
    if "/" not in name:
        exe = None
        for d in os.environ.get("PATH", "").split(os.pathsep):
            f = os.path.join(d or ".", name)
            if os.path.isfile(f) and os.access(f, os.X_OK):
                exe = f
                break
    child, code, err, failed, status = 0, 0, "", "", 0

    def forward(sig, _frame):
        if child:
            try:
                os.kill(child, sig)
            except OSError:
                pass
    int_ignored = signal.getsignal(signal.SIGINT) == signal.SIG_IGN
    foreground = False
    for fd in (0, 1, 2):   # the first that's a terminal says
        if os.isatty(fd):
            try:
                foreground = os.tcgetpgrp(fd) == os.getpgrp()
            except OSError:
                pass
            break
    caught = {signal.SIGTERM, signal.SIGHUP} | (set() if int_ignored else {signal.SIGINT})
    if exe is None:
        code, failed = 127, "not found"
    else:
        # The signals stay blocked in here for as long as the program runs, and are taken one
        # at a time with sigwait, with SIGCHLD saying it has ended: none can come between a
        # check and a wait (a handler only runs at Python's next bytecode, which could be after
        # a read that waits for the program's end: a TERM there was lost, and it ran on).
        # (this must stay single-threaded: SIGCHLD goes to the process, and another thread with
        # it unblocked could take it, leaving sigwait to wait for good)
        held = caught | {signal.SIGCHLD}
        chld_ignored = signal.getsignal(signal.SIGCHLD) == signal.SIG_IGN
        mask = signal.pthread_sigmask(signal.SIG_BLOCK, held)   # the mask it came with
        # (handlers all the same: one that comes once it's over mustn't end this before its line,
        # and SIGCHLD's default, to ignore it, could let some systems drop it even while held)
        for sig in (signal.SIGTERM, signal.SIGHUP):
            signal.signal(sig, forward)
        if not int_ignored:
            signal.signal(signal.SIGINT, (lambda *a: None) if foreground else forward)
        signal.signal(signal.SIGCHLD, lambda *a: None)
        r, w = os.pipe()
        os.set_inheritable(w, False)
        child = os.fork()
        if child == 0:
            try:
                os.close(r)
                for sig in caught | {signal.SIGPIPE, signal.SIGXFSZ}:
                    signal.signal(sig, signal.SIG_DFL)
                # as bash leaves them: an ignored SIGCHLD stays ignored, and the mask is the one
                # this came with (SIGCHLD unblocked)
                signal.signal(signal.SIGCHLD, signal.SIG_IGN if chld_ignored else signal.SIG_DFL)
                signal.pthread_sigmask(signal.SIG_SETMASK, mask - {signal.SIGCHLD})
                os.execv(exe, argv)
            except OSError as e:
                os.write(w, str(e.errno).encode() + b" " + (e.strerror or "").encode())
            finally:
                os._exit(127)
        os.close(w)
        while True:
            pid, status = os.waitpid(child, os.WNOHANG)
            if pid:
                break
            sig = signal.sigwait(held)
            if sig in caught and not (sig == signal.SIGINT and foreground):
                forward(sig, None)
        child = 0   # gone: a signal from here on has no one to go to
        said = b""   # it wrote why exec failed before it ended, or nothing: it's all here now
        while chunk := os.read(r, 512):
            said += chunk
        os.close(r)
        signal.pthread_sigmask(signal.SIG_SETMASK, mask)
        if said:   # it never started: the file is there, so (as bash says) it can't be run
            no, _, why = said.decode(errors="replace").partition(" ")
            code, failed = 126, f"cannot run: {why}"
        elif os.WIFSIGNALED(status):
            code = 128 + os.WTERMSIG(status)
        else:
            code = os.WEXITSTATUS(status)
    if failed:   # what bash would have said, without the arguments
        err = f"{name}: {failed}"
        try:
            os.write(2, f"beam: {err}\n".encode(errors="replace"))
        except OSError:
            pass
    elif errfile:
        try:
            with open(errfile, encoding="utf-8", errors="replace") as f:
                err = f.readline().strip()
            os.unlink(errfile)
        except OSError:
            pass
    if cmd:
        try:
            import tvcommon   # this file, as a module: the log
            if tvcommon.CMD_RE.fullmatch(cmd):
                tvcommon._command_line(cmd, code, start, quiet, tvcommon.redact(err))
        except Exception:   # noqa: BLE001 - the line never changes how the command ends
            pass
    if not failed and os.WIFSIGNALED(status):
        sig = os.WTERMSIG(status)
        if sig not in (signal.SIGSEGV, signal.SIGABRT, signal.SIGBUS, signal.SIGFPE, signal.SIGILL,
                       signal.SIGQUIT, signal.SIGSYS, signal.SIGTRAP):
            if sig != signal.SIGKILL:   # its disposition can't be set; it kills all the same
                signal.signal(sig, signal.SIG_DFL)
                signal.pthread_sigmask(signal.SIG_UNBLOCK, {sig})   # even one it came with blocked
            os.kill(os.getpid(), sig)
    return code


if __name__ == "__main__" and sys.argv[1:2] == ["supervise"] and len(sys.argv) > 2:
    sys.exit(_supervise(sys.argv[2:]))

# The rest of the module: imported after the supervisor, which doesn't need it
import contextlib  # noqa: E402
import fcntl  # noqa: E402
import ipaddress  # noqa: E402
import json  # noqa: E402
import pathlib  # noqa: E402
import re  # noqa: E402
import shlex  # noqa: E402
import shutil  # noqa: E402
import socket  # noqa: E402
import ssl  # noqa: E402
import stat  # noqa: E402
import subprocess  # noqa: E402
import tempfile  # noqa: E402
import threading  # noqa: E402
import time  # noqa: E402
import urllib.parse  # noqa: E402
import urllib.request  # noqa: E402
from xml.sax.saxutils import escape  # noqa: E402

sys.dont_write_bytecode = True

# ---------- settings: everything in one file, ~/.config/beam/config ----------
#
# Shell syntax (KEY=value lines), so `beam` and `tv-screen` can source it. Any number of
# TVs and speakers, each under a name you pick:
#
#   BEAM_TV=living_room                         the TV commands go to (beam -t NAME for another)
#   BEAM_TV_living_room="lg 192.168.1.20 mac=aa:bb:cc:dd:ee:ff sonos=living_room"
#   BEAM_TV_bedroom="androidtv 192.168.1.31 cast=<id> speaker=den"
#   BEAM_TV_emulator="androidtv 127.0.0.1 api_port=16466 pair_port=16467"   other ports than 6466/6467
#   BEAM_SONOS_living_room=192.168.1.40         a Sonos; a TV's sonos= sends its volume there
#   BEAM_SPEAKER_den="heos 192.168.1.41"        any kind of speaker: sonos, heos (Denon and
#   BEAM_SPEAKER_study="musiccast 192.168.1.42 zone=main"   Marantz) or musiccast (Yamaha)
#
# A TV is "<kind> <address> [mac=...] [speaker=<speaker>] [cast=<id>]", kind one of lg, samsung,
# androidtv, chromecast, dlna, or cec: a TV this computer is plugged into, controlled over
# HDMI-CEC, whose address is its CEC adapter ("auto" for the first one) and which may have
# addr=<n>, its CEC logical address when it isn't 0. sonos=<speaker> is the older spelling of
# speaker=, and both work. cast= (on an Android/Google TV with Chromecast built-in) sends
# `beam cast` over Google Cast; cast=no goes back to DLNA.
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
            "dlna": "dlna", "other": "dlna", "chromecast": "chromecast", "googlecast": "chromecast",
            "nest": "chromecast", "cec": "cec", "hdmi": "cec", "hdmicec": "cec"}
TV_FIELDS = {"cast": re.compile(r"[A-Za-z0-9-]{1,64}")}  # what tv-set may change, and what it takes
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


# beam's own command words (its is_command): a scene called one of them can't be run by its
# name, since the command wins.
COMMAND_WORDS = frozenset({
    "-h", "--help", "help", "setup", "discover", "tvs", "speakers", "scenes", "use", "link", "forget", "status",
    "tv", "on", "off", "apps", "app", "close", "input", "key", "notify", "open", "type", "gridtype", "shot", "peek",
    "play", "pause", "stop", "ff", "rew", "pair", "sonos", "vol", "volume", "mute", "unmute",
    "pipe", "remote", "cast", "seek", "videos", "library",
    "gui", "screen", "headless", "devmode", "wait-tv", "firewall", "mpris", "menu", "web", "doctor", "mcp",
    "youtube", "logs", "log", "adapters"})


def config_dir():
    return pathlib.Path(os.environ.get("XDG_CONFIG_HOME") or pathlib.Path.home() / ".config") / "beam"


def config_file():
    return config_dir() / "config"


def state_dir():
    """~/.local/state/beam: what the tools learn and remember between runs."""
    return pathlib.Path(os.environ.get("XDG_STATE_HOME") or pathlib.Path.home() / ".local" / "state") / "beam"


def learned_file():
    return state_dir() / "learned"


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


def tv_named(word, s=None):
    """The TV `word` names, exactly or by a unique prefix (beam bedroom vol 20, beam bed off),
    or None. Unlike resolve_tv, a kind (lg, samsung, ...) doesn't count: only names."""
    try:
        return _pick(word, list(tvs(settings() if s is None else s)), "TV")
    except LookupError:
        return None


def _pick(want, names, what):
    """A name from `names` by exact name, then unique prefix; LookupError otherwise."""
    if want in names:
        return want
    w = slug(want, "")
    starts = [n for n in names if n.startswith(w)] if w else []
    if len(starts) == 1:
        return starts[0]
    known = ", ".join(names) or "none yet; run: beam setup"
    raise LookupError(f"no {what} called {want!r} ({'several match: ' + ', '.join(starts) if starts else 'known: ' + known})")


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
    """The kind of the current TV: lg, samsung, androidtv, chromecast, dlna or cec (lg when none is set up)."""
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
    """Make the TV at `host` the current one, adding it if new (for `samsungtv pair` and friends)."""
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


def set_tv_field(name, key, value):
    """Set one field of a TV's line (tv-set): only those in TV_FIELDS, with values they take."""
    tv = tvs()[_pick(name, list(tvs()), "TV")]
    if key not in TV_FIELDS:
        raise ValueError(f"a TV has no setting {key!r} to change here ({', '.join(TV_FIELDS)})")
    if value and not TV_FIELDS[key].fullmatch(value):
        raise ValueError(f"{key}= takes letters, digits and -, not {value!r}")
    if key == "cast" and value and tv.get("kind") != "androidtv":
        raise ValueError(f"cast= is only for an Android/Google TV with Chromecast built-in; {tv['name']} is "
                         f"{tv.get('kind')} (a chromecast TV is always cast to over Google Cast)")
    if tv.get(key) != (value or None):
        # A read-only config (home-manager, say) wins field by field over the learned file, so a
        # change there would be saved and never used
        managed = parse_tv(read_settings(config_file()).get(TV_PREFIX + tv["name"], ""))
        if not config_writable() and key in managed:
            raise ValueError(f"{key}= for {tv['name']} is set in {config_file()}, which is read-only here; "
                             f"change it there")
        tv[key] = value or None
        if save_tv(tv["name"], tv) == config_file() and not value:
            # Cleared in the config: the learned file's copy would come back through the merge
            learned = parse_tv(read_settings(learned_file()).get(TV_PREFIX + tv["name"], ""))
            if learned.pop(key, None) is not None:
                _write_setting(learned_file(), TV_PREFIX + tv["name"], format_tv(learned))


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
            copy_private(src, target)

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
# The rules for a pasted YouTube link. The bar plugin (Service.qml linkKind), the Mac app
# (Shell.swift PastedLink), beam web (web.html linkKind) and the Go LG driver copy them; the
# test in tests/test_links.py runs every copy on the same links and checks they agree.
# Ids are ASCII: JavaScript's \w is, and Python's, Go's and Swift's would take "é" too.
# The key before an id is matched in any case, as the host is; the id itself keeps its case.
# Spelled out letter by letter: JavaScript (the bar's) has no (?i:...) for part of a pattern.
YT_KEY = r"(?:[?&][vV]=|[yY][oO][uU][tT][uU]\.[bB][eE]/|/[sS][hH][oO][rR][tT][sS]/|/[eE][mM][bB][eE][dD]/|/[lL][iI][vV][eE]/)"
YT_ID_RE = re.compile(YT_KEY + r"([A-Za-z0-9_-]{11})(?![A-Za-z0-9_-])")
YT_NOT_IDS = ("videoseries",)   # /embed/videoseries?list=... is a playlist, not a video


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


def copy_private(src, dst):
    """Copy a secret with write_private, keeping its times: an LG TV's commands take a key's mtime as when
    the TV last accepted it, and a copy hasn't been accepted by anything."""
    st = os.stat(src)
    write_private(dst, pathlib.Path(src).read_text())
    os.utime(dst, ns=(st.st_atime_ns, st.st_mtime_ns))


def no_verify_ssl():
    """TVs serve self-signed certificates on the LAN."""
    ctx = ssl.create_default_context()
    ctx.check_hostname = False
    ctx.verify_mode = ssl.CERT_NONE
    return ctx


def retry_worth_it(e):
    """Whether another connection attempt could get past error e. A timeout, a reset, or a
    handshake the other end dropped (TLS or HTTP) can; a refused connection, no route to the
    host or a name that doesn't resolve won't."""
    if isinstance(e, (TimeoutError, ConnectionResetError, ConnectionAbortedError, ssl.SSLError)):
        return True
    return not isinstance(e, OSError) or "timed out" in str(e)


async def staggered_connect(open_one, close_one, stagger=1.5, deadline=14.0, info=None):
    """Open a connection with `await open_one(timeout)`, racing a second attempt when the
    first hasn't answered after `stagger` seconds, without giving up on the first. A device
    that now and then drops a handshake (LG TVs do, right after an app switch or a quick
    reconnect) costs `stagger` seconds instead of a full timeout.

    Returns the connection that opens first, at once; the other attempt is cancelled, or
    closed with `await close_one(conn)` if it opened too, in the background. A refused connection (see retry_worth_it)
    raises at once. With nothing open after `deadline` seconds in all, raises TimeoutError,
    or the last attempt's error when both failed sooner. `info`, a dict, gets "attempts"
    (how many started), "won" (which one opened, from 1) and "secs" (the time it took)."""
    import asyncio
    loop = asyncio.get_running_loop()
    start = loop.time()
    end = start + deadline
    tries, err, winner = [], None, None

    def launch():
        tries.append(asyncio.ensure_future(open_one(max(end - loop.time(), 0.1))))

    launch()
    try:
        while winner is None:
            pending = [t for t in tries if not t.done()]
            if len(tries) < 2 and (not pending or loop.time() >= start + stagger):
                launch()   # the first stalled or failed: race a fresh one
                continue
            if not pending:
                raise err
            until = start + stagger if len(tries) < 2 else end
            done, _ = await asyncio.wait(pending, timeout=max(until - loop.time(), 0),
                                         return_when=asyncio.FIRST_COMPLETED)
            if not done and len(tries) == 2 and loop.time() >= end:
                raise TimeoutError(f"no answer in {deadline:g} s")
            for t in tries:   # in order, so the first attempt wins a tie
                if t not in done:
                    continue
                e = t.exception()
                if e is None:
                    winner = t
                    break
                if not retry_worth_it(e):
                    raise e
                err = e
        if info is not None:
            info.update(attempts=len(tries), won=tries.index(winner) + 1, secs=loop.time() - start)
        return winner.result()
    finally:
        others = [t for t in tries if t is not winner]
        for t in others:
            t.cancel()
        if others:   # tidied up in the background: a slow loser mustn't hold up the winner
            task = asyncio.ensure_future(_tidy_losers(others, close_one))
            _TIDYING.add(task)
            task.add_done_callback(_TIDYING.discard)


_TIDYING = set()   # strong references, so a tidy-up task isn't garbage-collected mid-way


async def _tidy_losers(others, close_one):
    """Let staggered_connect's cancelled attempts finish, and close any that opened as well.
    An attempt's own cleanup can be slow (a TLS shutdown the TV never answers): half a
    second, then a second cancel cuts it short."""
    import asyncio
    done, stuck = await asyncio.wait(others, timeout=0.5)
    for t in stuck:
        t.cancel()
    for t in done:
        if not t.cancelled() and t.exception() is None:   # it opened as well: not needed
            with contextlib.suppress(Exception):
                await asyncio.wait_for(close_one(t.result()), 2)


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


def discovery_off():
    """BEAM_NO_DISCOVERY=1 (every test run sets it): Beam looks for no device it wasn't given
    the address of, and broadcasts nothing past loopback: no mDNS (LG's LGwebOSTV.local,
    adb's), no SSDP or Cast search, no subnet sweep (beam discover, samsungtv find), and no
    Wake-on-LAN broadcast to the network. Addresses given in the config or the environment
    still work. Any value but empty or 0 turns it on."""
    return os.environ.get("BEAM_NO_DISCOVERY", "") not in ("", "0")


def lan_allowed(addr):
    """Whether a packet may go to addr: always, unless discovery_off(), and then only to
    a loopback address (127.0.0.0/8, ::1), which never leaves this machine."""
    if not discovery_off():
        return True
    try:
        return ipaddress.ip_address(addr).is_loopback
    except ValueError:
        return False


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


class WolSuppressed(Exception):
    """send_wol sent nothing: BEAM_NO_DISCOVERY dropped every target, as all were past loopback."""


WOL_SUPPRESSED = "not waking the TV: BEAM_NO_DISCOVERY is set, and the wake packet would leave this machine"


def send_wol(mac, host=""):
    """Broadcast a Wake-on-LAN magic packet to 255.255.255.255 and host's /24 broadcast.
    BEAM_TEST_NO_WOL=1 (the tests' simulators) makes the packet and sends nothing;
    BEAM_NO_DISCOVERY=1 sends it only where it stays on this machine (loopback), and raises
    WolSuppressed when that leaves nowhere to send it."""
    packet = wol_packet(mac)
    if os.environ.get("BEAM_TEST_NO_WOL") == "1":
        return
    targets = {"255.255.255.255"}
    with contextlib.suppress(ValueError):   # an IPv4 address; a host name has no /24 to derive
        targets.add(str(ipaddress.IPv4Network(f"{ipaddress.IPv4Address(host)}/24", strict=False).broadcast_address))
    targets = {t for t in targets if lan_allowed(t)}
    if not targets:
        raise WolSuppressed(WOL_SUPPRESSED)
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
        s.setsockopt(socket.SOL_SOCKET, socket.SO_BROADCAST, 1)
        for target in sorted(targets):
            for port in (9, 7):
                s.sendto(packet, (target, port))


def youtube_video_id(s):
    """The video id in a YouTube link, or None."""
    for m in YT_ID_RE.finditer(s or ""):
        if m.group(1) not in YT_NOT_IDS:
            return m.group(1)
    return None


def parse_youtube_id(s):
    vid = youtube_video_id(s)
    if vid:
        return vid
    if re.fullmatch(r"[A-Za-z0-9_-]{11}", s or ""):
        return s
    # Not echoed: the link may carry a token, and this message ends up on screen and in logs
    raise ValueError(youtube_no_video(s))


YT_LINK_RE = re.compile(r"(?i)^\s*https?://([a-z0-9-]+\.)*(youtube\.com|youtu\.be|youtube-nocookie\.com)"
                        r"(:[0-9]+)?([/?#]|\s*$)")
YT_NO_VIDEO = {
    "playlist": "that YouTube link is a playlist with no video picked: open a video in it and copy that link",
    "channel": "that YouTube link is a channel, not a video: open one of its videos and copy that link",
    "cut": "that YouTube link's video id is cut short or garbled: copy the whole link again",
    "page": "that YouTube link isn't a video: open the video and copy its link",
    "other": "can't find a YouTube video id in the link",
}


def youtube_no_video_reason(s):
    """Why a link gives no video: playlist, channel, cut (a video link whose id is cut
    short or garbled), page (YouTube's home, feed or another page) or other (not YouTube at all)."""
    s = s or ""
    if not YT_LINK_RE.match(s):
        return "other"
    if re.search(r"[?&]list=", s):
        return "playlist"
    if re.search(r"(?i)youtube\.com/(@|channel/|c/|user/)", s):
        return "channel"
    if any(v not in YT_NOT_IDS for v in re.findall(YT_KEY + r"([A-Za-z0-9_-]+)", s)):
        return "cut"
    return "page"


def youtube_no_video(s):
    """Why a link gives no YouTube video to play, without quoting it."""
    return YT_NO_VIDEO[youtube_no_video_reason(s)]


def link_kind(text):
    """What a remote's box holds: "" (not a link), "web" (any other link: cast it), "youtube"
    (a video: the TV's YouTube app) or "youtubeNoVideo" (a YouTube link with no video)."""
    t = (text or "").strip()
    if not LINK_RE.fullmatch(t):
        return ""
    if not YT_LINK_RE.match(t):
        return "web"
    return "youtube" if youtube_video_id(t) else "youtubeNoVideo"


YT_START_MAX = 24 * 3600


def youtube_start(s):
    """Where a YouTube link says to start, in seconds (t=90, t=1m30s, start=90), or 0."""
    s = (s or "").strip()
    if not YT_LINK_RE.match(s):
        return 0
    q = urllib.parse.parse_qs(urllib.parse.urlsplit(s).query)
    t = ((q.get("t") or q.get("start") or [""])[0]).strip().lower()
    m = re.fullmatch(r"(?:([0-9]+)h)?(?:([0-9]+)m)?(?:([0-9]+)s?)?", t)
    if not t or not m:
        return 0
    h, mins, secs = (int(g or 0) for g in m.groups())
    start = h * 3600 + mins * 60 + secs
    return start if start <= YT_START_MAX else 0   # past a day it's garbled: from the start


# ---------- links and search text on stdin ----------
#
# Any program on this computer can read another's command line (ps, /proc/PID/cmdline), and
# a pasted link may carry an access token. So the bar plugin, the Mac app and the web remote
# hand links, paths and search text to the tools on stdin (`--stdin`), and the tools pass them
# on to yt-dlp the same way. What comes on stdin is never echoed in an error.

STDIN_LINE_MAX = 16 * 1024      # one link or search
STDIN_MAX = 1024 * 1024         # a list of links and paths (cast play --stdin)


class StdinError(ValueError):
    """What came on stdin can't be used; the message never quotes it."""


def _stdin_text(data):
    try:
        return data.decode("utf-8")
    except UnicodeDecodeError:
        raise StdinError("what came on stdin isn't UTF-8 text") from None


def stdin_line(limit=STDIN_LINE_MAX, stream=None, exact=False):
    """The first line of stdin, trimmed: one link or search. At most `limit` bytes. With
    `exact` (text to type) only the line ending goes: "dune " keeps its space."""
    stream = stream if stream is not None else getattr(sys.stdin, "buffer", None)
    if stream is None:
        raise StdinError("--stdin needs something on stdin")
    data = stream.readline(limit + 2)  # room for the line ending
    line = data.rstrip(b"\r\n")
    # Judged with its line ending (LF, CRLF) only gone: a full read that stops at a CR isn't
    # a whole line, however many CRs rstrip would drop
    if len(data.removesuffix(b"\n").removesuffix(b"\r")) > limit:
        raise StdinError(f"the line on stdin is longer than {limit // 1024} KB")
    text = _stdin_text(line)
    text = text if exact else text.strip()
    if not text:
        raise StdinError("nothing came on stdin")
    return text


def stdin_lines(limit=STDIN_MAX, stream=None):
    """Every line of stdin that isn't blank, as it is (links and paths, one each), up to its end.
    At most `limit` bytes in all, and STDIN_LINE_MAX a line."""
    stream = stream if stream is not None else getattr(sys.stdin, "buffer", None)
    if stream is None:
        raise StdinError("--stdin needs something on stdin")
    data = stream.read(limit + 1)
    if len(data) > limit:
        raise StdinError(f"more than {limit // 1024} KB came on stdin")
    # Lines end at LF (and a CR before it) only: a path may hold any other character, such as
    # U+2028 or spaces at its ends, which splitlines() and strip() would cut at or drop
    lines = [line.removesuffix("\r") for line in _stdin_text(data).split("\n")]
    if any(len(line.encode()) > STDIN_LINE_MAX for line in lines):
        raise StdinError(f"a line on stdin is longer than {STDIN_LINE_MAX // 1024} KB")
    lines = [line for line in lines if line.strip()]
    if not lines:
        raise StdinError("nothing came on stdin")
    return lines


def arg_or_stdin(args, usage, join=False):
    """The value of a command that takes a link or a search: its arguments (joined with spaces
    when `join`, else exactly one), or with --stdin alone, the first line of stdin. StdinError
    (a ValueError) saying `usage` when the arguments don't fit, or why stdin doesn't."""
    if "--stdin" in args:
        if args != ["--stdin"]:
            raise StdinError(usage)
        return stdin_line()
    if not args or not join and len(args) != 1:
        raise StdinError(usage)
    return " ".join(args) if join else args[0]


LINK_RE = re.compile(r"(?i)https?://\S+")   # what the remotes take for a pasted link


def redact_links(text):
    """`text` with every web address in it replaced by "the link": for errors from yt-dlp,
    which may quote the link it was given, before they're shown or logged."""
    return re.sub(r"(?i)\b[a-z][a-z0-9+.-]*://\S+", "the link", text or "")


def hide_search(text, query):
    """`text` (yt-dlp's errors) before it's shown or logged: every line that is about the search
    left out whole: one that names it (as given, trimmed, any case, or URL-encoded) or yt-dlp's
    own search ("ytsearch", "youtube:search"), and then links redacted. In that order: a search
    with a link in it would no longer match once the link is rewritten."""
    q = " ".join(str(query or "").split())
    forms = {f.lower() for f in (q, *search_encodings(q)) if f}
    out = []
    for line in (text or "").splitlines():
        low = " ".join(line.lower().split())
        if "ytsearch" in low or "youtube:search" in low or any(f in low for f in forms):
            line = "(a line about the search, left out)"
        out.append(redact_links(line))
    return "\n".join(out)


def search_encodings(q):
    """The search as a link would carry it: a space as + or %20, and / as %2F or kept
    (the Go driver's searchEncodings makes the same)."""
    plus = urllib.parse.quote_plus(q, safe="")
    forms = {plus, plus.replace("+", "%20")}
    return sorted(forms | {f.replace("%2F", "/") for f in forms})


def name_no_search(text, query, name="the search"):
    """`text` (yt-dlp's error, to show) with every form of the search in it, as given (its words
    with any spacing, any case) or URL-encoded, written "the search": as a whole word (not next
    to a letter or digit), so a search of one letter doesn't take it out of every word."""
    q = " ".join(str(query or "").split())
    if not q:
        return text
    forms = [r"\s+".join(map(re.escape, q.split()))]
    forms += [re.escape(f) for f in search_encodings(q) if f != q]
    return re.sub(f"(?<![A-Za-z0-9])(?:{'|'.join(forms)})(?![A-Za-z0-9])", lambda _: name, text,
                  flags=re.IGNORECASE)


# A word, so that a link it stands in stays one (a search of "https" makes the scheme the mark:
# still a link). Any copy of it already in the text goes first.
_SEARCH_MARK = "beamsearchmark0"


def search_error(text, query):
    """yt-dlp's error, to show: the search and the links in it gone. The search first (one
    with a link in it no longer matches once the link is rewritten), as a mark with no space,
    so a link with the search in it (?search_query=cats&sp=...) is still rewritten whole."""
    text = re.sub(_SEARCH_MARK, "", str(text or ""), flags=re.IGNORECASE)
    marked = name_no_search(text, query, _SEARCH_MARK)
    return redact_links(marked).replace(_SEARCH_MARK, "the search")


# ---------- the log: ~/.local/state/beam/beam.log ----------
#
# One log for all of Beam, one line format, written by every part of it:
#
#   2026-12-11T15:48:11.120+0300 lgtv ERROR [4242] the TV doesn't answer; is it on?
#   time                         component level pid message
#
# The bash beam writes a line as each command ends (verb, exit code, time, its last error),
# the Go beam the same (core/internal/shared/beamlog), the tools here through log(), the bar
# plugin and the Mac app through `beam log`. Levels: ERROR, WARN and INFO always; DEBUG with
# BEAM_DEBUG=1 or BEAM_LOG_DEBUG=1 in the config (`beam logs --debug-on`). Each line is one
# write() to a file opened O_APPEND, so lines from programs writing at once don't mix. Past
# LOG_MAX it moves to beam.log.1 (one kept), under a lock (beam.log.lock). A line the same as
# the log's last one (but for its time) within a minute is left out: a failure that repeats
# every few seconds (a watcher restarting) writes one line a minute, not thousands.
#
# Never in it: links, searches, typed text, anything from stdin, file names and paths, library
# titles, pairing keys, tokens, passwords, MAC addresses. How: a line is built from two parts.
# `safe` is words Beam's own code chose (a command's verb, a state, a count, an HTTP method and
# a path from a fixed set); it's only kept to one line. Everything else, the `message`, is free
# text (an error's message, a tool's stderr, what the plugin or the Mac app sends) and goes
# through redact(), the one redactor. bash (log_redact in beam), Go (beamlog.Redact) and Swift
# (BeamLog.redact) have the same rules, and all four run tests/redact_corpus.json.

LOG_MAX = 1024 * 1024
LOG_TEXT_MAX = 500           # characters of a message kept
LOG_REPEAT_SECS = 60         # the same line again within this is left out
LEVELS = ("DEBUG", "INFO", "WARN", "ERROR")
_debug = None

# The redactor's rules, in order (each pass works on what the one before left; what a pass puts
# in is never matched again by it). The same in log_redact (beam), beamlog.Redact (Go) and
# BeamLog.redact (Swift): change all four and tests/redact_corpus.json together.
REDACT_INPUT_MAX = 4000
# 1. control characters (C0, DEL, C1 with NEL, the line and paragraph separators): each run
#    becomes one space, so a message can't start a line of its own
_R_CONTROL = re.compile("[\x00-\x1f\x7f-\x9f\u2028\u2029]+")
# 1b. the value of any token= parameter (?token=, access_token=, TOKEN=, and token%3D as a
#    link percent-encoded in another carries it), whatever its characters, up to a space or
#    "&": "token=…". First, so no rule below leaves part of it
_R_TOKEN_PARAM = re.compile(r"(?i)(token(?:=|%3d))[^ &]+")
# 1b'. a token's value after "token:" (with any spaces or tabs, JSON's "token": unquoted):
#    "token: …", when it looks like a token: 6+ of [A-Za-z0-9_-] with a digit in them, so
#    "invalid token: the TV refused" stays as it is
_R_TOKEN_FIELD = re.compile(r"(?i)(token[\"']?:[ \t]*)(?=[A-Za-z0-9_-]*[0-9])[A-Za-z0-9_-]{6,}(?![A-Za-z0-9_-])")
# 1c. a pairing key or token Beam keeps (the files in config_dir()/keys, as _stored_secrets reads
#    them), wherever it is, not inside a longer word: "a key". A Samsung token is 8 digits, which
#    no other rule would take for a secret. Inside a longer word means a digit next to an
#    all-digit secret, a letter or digit next to any other; the end of an escape just before it
#    (%22, %3D, a literal \n, \x00, \u0012 or \U0001f600) is no neighbour. Python and Go only: bash and Swift log no TV's errors
#    of their own, and what reaches them from a tool here was redacted by it already
# 2. words that name a file: what follows them, up to ": " or the end, becomes "…"
_R_TAIL = re.compile(r"(?i)(no such file or directory|no such subtitle file|no such directory|no such file|"
                     r"has no file for|no videos in|not a file|not a video|screenshot to|can't read|cannot read|"
                     r"couldn't read|can't open|cannot open|couldn't open|can't play|couldn't play)(:? )")
# 3. what a downloader says an item is: "[youtube] ID:" (yt-dlp's "[extractor] id: why")
_R_EXTRACTOR = re.compile(r"(\[[^\] ]+\] )[^ :]+:")
# 4. quoted text: '...', "...", “...”, ‘...’, «...», where the quote doesn't follow a letter or
#    digit (as in "isn't")
_R_QUOTED = re.compile("(?<![A-Za-z0-9])(?:'[^']*'|\"[^\"]*\"|\u201c[^\u201d]*\u201d|\u2018[^\u2019]*\u2019|"
                       "\u00ab[^\u00bb]*\u00bb)")
# 5. links, and links percent-encoded (https%3A%2F%2F...)
_R_LINK = re.compile(r"[A-Za-z][A-Za-z0-9+.-]*(?:://|%3[Aa]%2[Ff]%2[Ff])[^ ]+")
# 6. a YouTube video's id after ?v= or &v=
_R_VIDEO_ID = re.compile(r"([?&])[vV]=[A-Za-z0-9_-]{6,}")
# 7. paths: one with spaces up to a media file's extension; a file name with one; any other
#    absolute (/x), home (~/x) or relative (dir/x) path
REDACT_EXTS = ("m3u8|m3u|mkv|mka|mp4|m4v|m4a|m2v|mov|avi|webm|webp|wmv|wma|flv|flac|f4v|mpeg|mpg|m2ts|mts|ts|"
               "3gp|ogv|ogg|ogm|opus|vob|iso|rmvb|divx|xvid|asf|mxf|mp3|aac|ac3|eac3|dts|ape|aiff|aif|wav|"
               "srt|ass|ssa|vtt|sub|sup|idx|jpeg|jpg|png|gif|heic|pls|cue|nfo|txt|pdf|zip|rar|7z|part|torrent")
_R_PATH_EXT = re.compile(rf"(?i)(?:~/|/|[^ '\"/]+/)[^'\"]*\.(?:{REDACT_EXTS})")
_R_FILE_EXT = re.compile(rf"(?i)[^ '\"/():,]+\.(?:{REDACT_EXTS})")
_R_PATH = re.compile(r"[^ '\"/]*/[^ '\"]+|[^ '\"/]+/")
# 8. MAC addresses: aa:bb:cc:dd:ee:ff, aa-bb-..., aabb.ccdd.eeff
_R_MAC = re.compile(r"[0-9A-Fa-f]{2}(?:[:-][0-9A-Fa-f]{2}){5}|[0-9A-Fa-f]{4}\.[0-9A-Fa-f]{4}\.[0-9A-Fa-f]{4}")
# 9. keys and tokens: a run of 20+ of [A-Za-z0-9_-] with two of lower case, upper case, digits
_R_KEY = re.compile(r"[A-Za-z0-9_-]{20,}")
# 10. hex: a run of 12+ hex digits with a letter: 12 is a MAC without separators, more a key
_R_HEX = re.compile(r"[0-9A-Fa-f]{12,}")
# 11. then trimmed, and cut at LOG_TEXT_MAX characters


def _key_like(m):
    s = m.group(0)
    kinds = any(c.islower() for c in s) + any(c.isupper() for c in s) + any(c.isdigit() for c in s)
    return "a key" if kinds >= 2 else s


def _hex_like(m):
    s = m.group(0)
    if s.isdigit():
        return s
    return "the MAC" if len(s) == 12 else "a key"


SECRET_MIN = 6        # characters a stored secret needs to be looked for (shorter is no real one)
SECRET_FILE_MAX = 512  # bytes: bigger files in keys/ (a certificate, a private key) aren't looked at
_secrets_seen = {}     # path -> ((mtime_ns, size), value): each file read again only when it changes


def _read_secret(path):
    """A key file's text: `path` opened without blocking (a FIFO put there mustn't hang the log)
    and checked to be a regular file still, up to SECRET_FILE_MAX bytes, stripped."""
    fd = os.open(path, os.O_RDONLY | os.O_NONBLOCK | getattr(os, "O_CLOEXEC", 0))
    try:
        if not stat.S_ISREG(os.fstat(fd).st_mode):
            return ""
        return os.read(fd, SECRET_FILE_MAX).decode("utf-8", "replace").strip()
    finally:
        os.close(fd)


def _stored_secrets():
    """The pairing keys and tokens Beam keeps (config_dir()/keys: a Samsung TV's token, an LG
    TV's client key, a token file being paired into; a link to a file elsewhere, as sops-nix
    and agenix make, is followed), longest first. Never fails. Library tokens are in
    keys/library, JSON, and not looked at here: library.py scrubs them, and rule 1b."""
    found = {}
    try:
        with os.scandir(config_dir() / "keys") as it:
            for e in it:
                try:
                    if e.name.endswith(".pem"):
                        continue
                    st = os.stat(e.path)   # the link's target, when it is one
                    if not stat.S_ISREG(st.st_mode) or st.st_size > SECRET_FILE_MAX:
                        continue
                    stamp = (st.st_mtime_ns, st.st_size)
                    seen = _secrets_seen.get(e.path)
                    if seen is None or seen[0] != stamp:
                        seen = (stamp, _read_secret(e.path))
                    found[e.path] = seen
                except Exception:   # noqa: BLE001 - one odd file mustn't stop the rest
                    continue
    except Exception:   # noqa: BLE001 - the redactor must never fail
        pass
    _secrets_seen.clear()
    _secrets_seen.update(found)
    return sorted({v for _, v in found.values() if len(v) >= SECRET_MIN and " " not in v}, key=len, reverse=True)


_R_ESCAPE_BEFORE = re.compile(r"(?:%[0-9A-Fa-f]{2}|\\[A-Za-z]|\\x[0-9A-Fa-f]{2}|\\u[0-9A-Fa-f]{4}|\\U[0-9A-Fa-f]{8})$")
_ESCAPE_MAX = 10   # characters of the longest escape, \U0001f600


def _stands_alone(t, i, secret):
    """Whether `secret` at `t[i:]` isn't part of a longer word (rule 1c's boundary): no digit
    next to an all-digit secret, no letter or digit next to another; the end of an escape just
    before it (%XX, \\n, \\x00, \\u0012, \\U0001f600) doesn't count. ASCII only, as in Go."""
    digits = secret.isascii() and secret.isdigit()

    def near(c):
        return c.isascii() and (c.isdigit() if digits else c.isalnum())

    end = i + len(secret)
    if end < len(t) and near(t[end]):
        return False
    return i == 0 or not near(t[i - 1]) or bool(_R_ESCAPE_BEFORE.search(t[max(0, i - _ESCAPE_MAX):i]))


def _without_secrets(t):
    """Rule 1c: each stored secret in `t` that stands alone is "a key"."""
    for secret in _stored_secrets():
        out, i = "", t.find(secret)
        while i >= 0:
            if _stands_alone(t, i, secret):
                out += t[:i] + "a key"
                t = t[i + len(secret):]
            else:
                out += t[:i + 1]
                t = t[i + 1:]
            i = t.find(secret)
        t = out + t
    return t


# For scrub_secrets: a quoted value right after a token's key ("token":"…", 'token': '…')
_R_TOKEN_QUOTED = re.compile(r"(?i)(token[\"']?[ \t]*:[ \t]*)([\"'])[^\"']*\2")


def scrub_secrets(text):
    """`text` with any token= value, a token's value after "token:" (quoted or not) and Beam's
    stored keys and tokens taken out (rules 1b, 1b' and 1c), and nothing else: for what a tool
    says on stderr, where the user still needs the rest (a typo in quotes, an error's text). A
    token a TV sends before it is saved is covered too."""
    t = _R_TOKEN_PARAM.sub(r"\1…", str(text))
    t = _R_TOKEN_QUOTED.sub(r"\1\2…\2", t)
    t = _R_TOKEN_FIELD.sub(r"\1…", t)
    return _without_secrets(t)


def _tails(t):
    """Rule 2: after each word that names a file, the text up to ": " (or the end) is "…"."""
    out = ""
    while (m := _R_TAIL.search(t)) and t[m.end():]:
        after = t[m.end():]
        i = after.find(": ")
        out += t[:m.end()] + "…"
        t = after[i:] if i >= 0 else ""
    return out + t


def _quoted(m):
    q = m.group(0)
    return q[0] + "…" + q[-1]


def redact(text):
    """Free text (an error, a tool's stderr) for the log: no file, path, link, quoted text, MAC,
    key or token left in it, on one line, cut short. The rules are above."""
    t = _R_CONTROL.sub(" ", str(text)[:REDACT_INPUT_MAX])
    t = _R_TOKEN_PARAM.sub(r"\1…", t)
    t = _R_TOKEN_FIELD.sub(r"\1…", t)
    t = _without_secrets(t)
    t = _tails(t)
    t = _R_EXTRACTOR.sub(lambda m: m.group(1) + "an id:", t)
    t = _R_QUOTED.sub(_quoted, t)
    t = _R_LINK.sub("the link", t)
    t = _R_VIDEO_ID.sub(lambda m: m.group(1) + "v=an id", t)
    t = _R_PATH_EXT.sub("a file", t)
    t = _R_FILE_EXT.sub("a file", t)
    t = _R_PATH.sub("a file", t)
    t = _R_MAC.sub("the MAC", t)
    t = _R_KEY.sub(_key_like, t)
    t = _R_HEX.sub(_hex_like, t)
    return _cut(t.strip(" "))


def _cut(t):
    return t[:LOG_TEXT_MAX] + ("…" if len(t) > LOG_TEXT_MAX else "")


def clean(text):
    """Words Beam's code chose (log's `safe`), on one line, cut short: nothing redacted."""
    return _cut(_R_CONTROL.sub(" ", str(text)).strip(" "))


def log_text(text):
    """`text` for the log (redact): kept for what called it before."""
    return redact(text)


def redact_paths(text):
    """`text` with file paths in it replaced by "a file" (and the rest redacted): redact()."""
    return redact(text)


def log_path():
    return state_dir() / "beam.log"


def _config_debug():
    """BEAM_LOG_DEBUG in the config, read cheaply (no settings(): it migrates, and the bar runs
    some tools every few seconds): the last line that sets it."""
    try:
        text = config_file().read_text(encoding="utf-8", errors="replace")
    except OSError:
        return False
    found = re.findall(r"(?m)^[ \t]*(?:export[ \t]+)?BEAM_LOG_DEBUG=[\"']?([^\"'\s#]*)", text)
    return bool(found) and found[-1] not in ("", "0")


def debugging():
    """Whether DEBUG lines are written: BEAM_DEBUG=1 for one run, BEAM_LOG_DEBUG=1 kept on."""
    global _debug
    for name in ("BEAM_DEBUG", "BEAM_LOG_DEBUG"):
        v = os.environ.get(name)
        if v is not None and v != "":
            if v != "0":
                return True
            if name == "BEAM_DEBUG":
                continue
            return False   # BEAM_LOG_DEBUG=0 in the environment: the config's own, off
    if _debug is None:
        _debug = _config_debug()
    return _debug


def _stamp(now=None):
    now = time.time() if now is None else now
    return time.strftime("%Y-%m-%dT%H:%M:%S", time.localtime(now)) + \
        f".{int(now % 1 * 1000):03d}" + time.strftime("%z", time.localtime(now))


def _log_max():
    try:
        return int(os.environ.get("BEAM_LOG_MAX") or LOG_MAX)   # BEAM_LOG_MAX: for tests
    except ValueError:
        return LOG_MAX


def _rotate(path):
    """Move a full log to beam.log.1, under the lock every writer (bash, Python, Go, Swift)
    takes: a folder, beam.log.lock (mkdir is atomic everywhere; bash on a Mac has no flock).
    The size is looked at again under the lock, so two writers that both saw a full log move
    it once, and never a new one over the old. A lock left by a writer that died goes after
    10 s; one held now means another writer is moving it: this one just writes. A stale lock is
    renamed aside first (rename is atomic: one writer gets it) and looked at again there, so two
    writers that both saw it stale can't both break it, nor one break a lock just taken."""
    lock = path.with_name(path.name + ".lock")
    # Ones set aside by a writer that died there, a minute ago or more
    for old in path.parent.glob(path.name + ".lock.*"):
        with contextlib.suppress(OSError):
            if time.time() - old.stat().st_mtime > 60:
                old.rmdir()
    try:
        os.mkdir(lock, 0o700)
    except FileExistsError:
        aside = path.with_name(f"{path.name}.lock.{os.getpid()}")
        try:
            if time.time() - os.stat(lock).st_mtime <= 10:
                return
            os.rename(lock, aside)
            if time.time() - os.stat(aside).st_mtime <= 10:
                # A lock just taken: it's held again (mkdir never replaces one taken meanwhile)
                with contextlib.suppress(OSError):
                    os.mkdir(lock, 0o700)
                os.rmdir(aside)
                return
            os.rmdir(aside)
            os.mkdir(lock, 0o700)
        except OSError:
            return
    try:
        if path.stat().st_size >= _log_max():
            os.replace(path, path.with_name(path.name + ".1"))
    except OSError:
        pass
    finally:
        with contextlib.suppress(OSError):
            os.rmdir(lock)


_STAMP_RE = re.compile(r"^(\S+) (\S+ \S+) \[\d+\] (.*)$")


def _same_as_last(path, lines, now):
    """Whether the entry `lines` (one line, or a crash with its trace lines) is the log's last
    entry again (but for its time, pid and a duration), written less than LOG_REPEAT_SECS ago."""
    try:
        with open(path, "rb") as f:
            f.seek(0, os.SEEK_END)
            f.seek(max(0, f.tell() - 4096 - sum(len(ln) + 1 for ln in lines)))
            tail = f.read().decode("utf-8", "replace")
    except OSError:
        return False
    last = tail.rstrip("\n").split("\n")[-len(lines):]
    if len(last) != len(lines):
        return False
    took = re.compile(r" in \d+\.\d+s\b")
    for old, new in zip(last, lines, strict=True):
        a, b = _STAMP_RE.match(old), _STAMP_RE.match(new)
        if not a or not b or (a.group(2), took.sub("", a.group(3))) != (b.group(2), took.sub("", b.group(3))):
            return False
    since = time.strftime("%Y-%m-%dT%H:%M:%S", time.localtime(now - LOG_REPEAT_SECS))
    return _STAMP_RE.match(last[0]).group(1)[:19] >= since


def log_write(lines, now=None):
    """Append finished lines to the log, all in one write(), made 0600, moving a full log to
    beam.log.1 first. Left out when it repeats the last entry (_same_as_last). Never
    fails, never prints: a log that can't be written is skipped."""
    try:
        now = time.time() if now is None else now
        path = log_path()
        if not path.parent.is_dir():
            path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
        with contextlib.suppress(OSError):
            if path.stat().st_size >= _log_max():
                _rotate(path)
        if lines and _same_as_last(path, lines, now):
            return
        data = "".join(line + "\n" for line in lines).encode("utf-8", "replace")
        fd = os.open(path, os.O_WRONLY | os.O_APPEND | os.O_CREAT, 0o600)
        try:
            os.write(fd, data)
        finally:
            os.close(fd)
    except Exception:   # noqa: BLE001 - the log must never break a command
        pass


def _line(component, level, message="", safe="", now=None):
    text = " ".join(p for p in (clean(safe) + (":" if safe and message else ""), redact(message) if message else "")
                    if p)
    return f"{_stamp(now)} {component} {level} [{os.getpid()}] {text}"


def log(component, level, message="", *, safe=""):
    """One line in the log, from `component` (lgtv, cast, web, ...) at `level`: `safe` (Beam's own
    words, kept as they are) then `message` (free text, through redact())."""
    if level == "DEBUG" and not debugging():
        return
    now = time.time()
    log_write([_line(component, level, message, safe, now)], now)


def log_lines(component, level, text, limit=40):
    """Each line of `text` (yt-dlp's errors, say), redacted, as a line of its own: the last `limit`."""
    if level == "DEBUG" and not debugging():
        return
    now = time.time()
    lines = [_line(component, level, ln, now=now) for ln in str(text).splitlines() if ln.strip()][-limit:]
    if lines:
        log_write(lines, now)


_ERRFILE = None   # BEAM_ERRFILE, once run_logged has taken it out of what children inherit
_CMD = None       # the command's line this tool writes for beam, which exec'd it: {"err": ...}


def log_error(tool, msg):
    """A tool's error, as it fails with it. Under beam, which logs the command's line with its
    last error, it goes to the file beam reads that from (BEAM_ERRFILE), or on the line this
    tool writes for a beam that became it (exec); run on its own, the tool logs it."""
    if _CMD is not None:
        _CMD["err"] = redact(msg)
        log(tool, "DEBUG", msg, safe="failed")
        return
    errfile = _ERRFILE if _ERRFILE is not None else os.environ.get("BEAM_ERRFILE", "")
    if errfile:
        try:
            fd = os.open(errfile, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
            try:
                os.write(fd, (redact(msg) + "\n").encode("utf-8", "replace"))
            finally:
                os.close(fd)
            log(tool, "DEBUG", msg, safe="failed")
            return
        except OSError:
            pass
    log(tool, "ERROR", msg)


def _exc_name(exc):
    t = type(exc)
    return t.__qualname__ if t.__module__ == "builtins" else f"{t.__module__}.{t.__qualname__}"


def _exc_text(exc):
    """An exception's message; one whose __str__ itself fails has none."""
    try:
        return str(exc)
    except Exception:   # noqa: BLE001 - a broken __str__ mustn't hide the crash
        return ""


def log_traceback(tool, exc):
    """An exception a tool didn't expect: "crashed: Type: message" (the message redacted), then
    its frames, each a "trace:" line of code words: the code file's name (Beam's or Python's own,
    never its folder), the line and the function. What it was raised while handling, the same
    way. A crash again within a minute, frames and all, is left out (log_write)."""
    import traceback
    now = time.time()
    lines = [_line(tool, "ERROR", _exc_text(exc), f"crashed: {_exc_name(exc)}", now)]
    seen = set()
    e = exc
    while e is not None and id(e) not in seen and len(lines) < 80:
        seen.add(id(e))
        if e is not exc:
            lines.append(_line(tool, "ERROR", _exc_text(e), f"trace: while handling {_exc_name(e)}", now))
        for f in traceback.extract_tb(e.__traceback__)[-30:]:
            lines.append(_line(tool, "ERROR", safe=f"trace: {os.path.basename(f.filename)}:{f.lineno} in {f.name}",
                               now=now))
        e = e.__cause__ or (None if e.__suppress_context__ else e.__context__)
    log_write(lines, now)


def log_failure(tool, exc):
    """How a tool's main ended, when it failed: its error (`sys.exit("tool: why")`, die) or a
    crash with its traceback. Nothing for KeyboardInterrupt or a plain exit code."""
    if isinstance(exc, SystemExit):
        if isinstance(exc.code, str):
            log_error(tool, exc.code.removeprefix(f"{tool}: "))
    elif isinstance(exc, Exception):
        log_traceback(tool, exc)


CMD_RE = re.compile(r"[a-z][a-z0-9-]{0,23}(?: -{0,2}[a-z][a-z0-9-]{0,23})?")


def run_logged(tool, main, *args):
    """Run a tool's main, logging how it fails: its error and any crash with its traceback, from
    the main thread or another one. When beam became this tool (exec, BEAM_LOG_CMD), the
    command's line ("tv on: exit 0 in 0.31s"), as beam would have written it, is this tool's."""
    global _ERRFILE, _CMD
    # Only this process reports to beam's line: a daemon it starts (the cast service) outlives it
    _ERRFILE = os.environ.pop("BEAM_ERRFILE", "")
    cmd, start = os.environ.pop("BEAM_LOG_CMD", ""), os.environ.pop("BEAM_LOG_START", "")
    quiet = os.environ.pop("BEAM_LOG_QUIET", "")
    if cmd and CMD_RE.fullmatch(cmd):
        _CMD = {"err": ""}

    def thread_hook(a):
        if not issubclass(a.exc_type, SystemExit):
            log_traceback(tool, a.exc_value)
        default_thread_hook(a)
    default_thread_hook = threading.excepthook
    threading.excepthook = thread_hook
    log(tool, "DEBUG", safe=f"started: {_first_word(main, sys.argv[1:2])}")
    code = 1
    try:
        r = main(*args)
        code = r if isinstance(r, int) else 0
        return r
    except SystemExit as e:
        code = e.code if isinstance(e.code, int) else 0 if e.code is None else 1
        log_failure(tool, e)
        raise
    except KeyboardInterrupt:
        code = 130
        raise
    except Exception as e:
        log_failure(tool, e)
        raise
    finally:
        if _CMD is not None:
            _command_line(cmd, code, start, quiet, _CMD["err"])
            _CMD = None


_COMMON_WORDS = frozenset(("-h", "--help", "help", "--version", "--stdin", "--library"))


def _first_word(main, args):
    """A tool's first argument for its "started" line, when it is one of the tool's own command
    words (its COMMANDS, ASYNC, SYNC, MEDIA_VERBS, ALIASES tables or LOG_WORDS): anything else (a
    file, a title, a search) is "…"."""
    if not args:
        return "(no arguments)"
    known = set(_COMMON_WORDS)
    for name in ("COMMANDS", "ASYNC", "SYNC", "MEDIA_VERBS", "ALIASES", "LOG_WORDS"):
        with contextlib.suppress(TypeError, AttributeError):
            known.update(k for k in getattr(main, "__globals__", {}).get(name, ()) if isinstance(k, str))
    return args[0] if args[0] in known else "…"


def _command_line(cmd, code, start, quiet, err):
    """The bash beam's line for a command it handed to this tool by becoming it."""
    took = ""
    with contextlib.suppress(ValueError):
        us = time.time_ns() // 1000 - int(start)
        if us >= 0:
            took = f" in {us // 1000000}.{us % 1000000 // 10000:02d}s"
    if debugging():
        took += f" (tv {clean(os.environ.get('BEAM_TV') or '?')}, {clean(os.environ.get('BEAM_TV_KIND') or '?')})"
    level = "ERROR" if code else "DEBUG" if quiet else "INFO"
    if level == "DEBUG" and not debugging():
        return
    now = time.time()
    text = f"{cmd}: exit {code}{took}" + (f": {err}" if code and err else "")
    log_write([f"{_stamp(now)} beam {level} [{os.getpid()}] {clean(text)}"], now)


@contextlib.contextmanager
def logged_session(tool, where):
    """INFO lines as a remote's pipe session (lgtv pipe, androidtv pipe, ...) opens and closes:
    `where` is the TV's address or the adapter, Beam's own words."""
    t0 = time.monotonic()
    log(tool, "INFO", safe=f"pipe: opened for {where}")
    how = "closed"
    try:
        yield
    except BaseException as e:
        if isinstance(e, Exception) or isinstance(e, SystemExit) and e.code not in (None, 0):
            how = "ended by a failure"
        raise
    finally:
        log(tool, "INFO", safe=f"pipe: {how} after {time.monotonic() - t0:.0f}s")


def log_args(args):
    """A command's words for the log: those that are plainly command words; anything else (a
    file, a link, a search, text) is left out."""
    return " ".join(a if re.fullmatch(r"-{0,2}[a-z][a-z0-9-]{0,23}", a) else "…" for a in args)


_IPV4_RE = re.compile(r"(?<![\w.])(?:\d{1,3}\.){3}\d{1,3}(?![\w.])")
# IPv6: 2+ groups of hex with colons and a "::" or 8 groups; never a MAC (that's six pairs)
_IPV6_RE = re.compile(r"(?i)(?<![\w:.])(?:[0-9a-f]{0,4}:){2,7}[0-9a-f]{0,4}(?:%[\w.-]+)?(?![\w:.])")
# ... but a time (12:30:45) isn't one: an address has "::", a hex letter or 4+ groups
_CLOCK_RE = re.compile(r"\d{1,2}:\d{2}(?::\d{2})?")


def _ipv6_like(s):
    return not _CLOCK_RE.fullmatch(s) and ("::" in s or re.search(r"(?i)[a-f]", s.split("%")[0]) or s.count(":") >= 3)
_HOST_TLDS = ("local|lan|home|arpa|internal|localdomain|intranet|corp|box|router|domain|com|net|org|io|tv|"
              "me|co|info|app|dev|cloud|eu|us|uk|de|fr|nl|it|es|se|no|dk|fi|ch|at|be|pl|ca|au|jp|br|in")
_HOST_RE = re.compile(rf"(?<![\w.-])[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:\.[A-Za-z0-9-]+)*\.(?:{_HOST_TLDS})"
                      r"(?![\w.-])")
# What beam web answers, the paths its log lines may name (web.py: every Beam.do_X is /api/X)
WEB_ROUTES = frozenset(("/", "/tvs", "/send", "/manifest.webmanifest", "/icon.svg", "/cast", "/api/log",
                        *(f"/api/{a}" for a in ("app", "cast", "key", "link", "media", "power", "scene", "search",
                                                 "sleep", "status", "tvsearch", "type", "use", "volume", "youtube"))))
_WEB_LINE = re.compile(r"^((?:GET|POST|HEAD|PUT|DELETE|OPTIONS|PATCH|-) (?:"
                       + "|".join(re.escape(r) for r in sorted(WEB_ROUTES, key=len, reverse=True))
                       + r"|\(a path\)|-) \d{3} in )")


def _bundle_message(component, message):
    """A message for the bundle: redact() again (a line may predate a rule), but a web request's
    path, which the web wrote from a fixed set, is kept."""
    m = _WEB_LINE.match(message) if component == "web" else None
    return m.group(1) + redact(message[m.end():]) if m else redact(message)


def _bare_host(h):
    """A configured address without its port: "receiver:8080" -> "receiver", "[::1]:80" -> "::1"."""
    h = h.strip()
    if h.startswith("["):
        return h[1:].split("]", 1)[0]
    return h.split(":", 1)[0] if h.count(":") == 1 else h


def log_bundle(out=None, keep_ips=False):
    """The log for a bug report: both files, each message redacted again, the home folder as ~,
    your user name, IP addresses (IPv4 too unless `keep_ips`), host names and the names of your
    TVs and speakers replaced (by ip1, host1, tv1, ...), in a file only you can read. Its path."""
    text = ""
    for p in (log_path().with_name("beam.log.1"), log_path()):
        with contextlib.suppress(OSError):
            text += p.read_text(encoding="utf-8", errors="replace")
    names, hosts = {}, {}
    with contextlib.suppress(Exception):
        s = settings(migrate_first=False)
        for i, t in enumerate(tvs(s).values(), 1):
            names[t["name"]] = f"tv{i}"
        for i, n in enumerate(all_speakers(s), 1):
            names.setdefault(n, f"speaker{i}")
        # Configured addresses that aren't IPs: a one-word host name ("receiver") has no
        # domain for _HOST_RE to know it by. An IPv4 one is left to --keep-ips; localhost
        # says nothing about you.
        for t in (*tvs(s).values(), *all_speakers(s).values()):
            h = _bare_host(t.get("host") or "")
            if h and not _IPV4_RE.fullmatch(h) and ":" not in h and h.lower() != "localhost":
                hosts.setdefault(h.lower(), f"tvhost{len(hosts) + 1}")
    aliases = {}

    def alias(kind):
        def sub(m):
            return aliases.setdefault((kind, m.group(0).lower()), f"{kind}{sum(k == kind for k, _ in aliases) + 1}")
        return sub
    home = str(pathlib.Path.home()).rstrip("/")
    user = ""
    with contextlib.suppress(Exception):
        import getpass
        user = getpass.getuser()
    out_lines = []
    for raw in text.splitlines():
        m = re.match(r"^(\S+) (\S+) (\S+) (\[\d+\]) ?(.*)$", raw)
        line = f"{m.group(1)} {m.group(2)} {m.group(3)} {m.group(4)} {_bundle_message(m.group(2), m.group(5))}" \
            if m else redact(raw)
        if home and home != "/":
            line = line.replace(home, "~")
        if user and len(user) > 1:
            line = re.sub(rf"(?<![\w-]){re.escape(user)}(?![\w-])", "user", line)
        line = _IPV6_RE.sub(lambda m: alias("ipv6-")(m) if _ipv6_like(m.group(0)) and
                            re.search(r"[0-9a-fA-F]", m.group(0)) else m.group(0), line)
        if not keep_ips:
            line = _IPV4_RE.sub(alias("ip"), line)
        line = _HOST_RE.sub(alias("host"), line)
        for name, a in sorted(names.items(), key=lambda kv: -len(kv[0])):
            line = re.sub(rf"(?<![\w-]){re.escape(name)}(?![\w-])", a, line)
        for name, a in sorted(hosts.items(), key=lambda kv: -len(kv[0])):   # a host name in any case
            line = re.sub(rf"(?<![\w-]){re.escape(name)}(?![\w-])", a, line, flags=re.IGNORECASE)
        out_lines.append(line)
    import platform
    head = (f"# Beam log bundle, {_stamp()}\n# {platform.system()} {platform.release()}, "
            f"Python {platform.python_version()}\n# Messages redacted again; the home folder is ~; your user "
            f"name, {'IPv6 addresses' if keep_ips else 'IP addresses'}, host names and TV and speaker names "
            f"are replaced{' (IPv4 addresses kept: --keep-ips)' if keep_ips else ''}.\n")
    out = pathlib.Path(out).expanduser() if out else \
        pathlib.Path.home() / f"beam-log-{time.strftime('%Y%m%d-%H%M%S')}.txt"
    if out.is_dir():
        raise ValueError(f"{out} is a folder; give a file name")
    if not out.parent.is_dir():
        raise ValueError(f"no folder {out.parent} to write the bundle in")
    for own in (log_path(), log_path().with_name("beam.log.1")):   # O_TRUNC would empty it
        with contextlib.suppress(OSError):
            if os.path.samefile(out, own):
                raise ValueError(f"{out} is Beam's own log; give another file for the bundle")
    try:
        fd = os.open(out, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        os.fchmod(fd, 0o600)   # one already there keeps its mode otherwise
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            f.write(head + "".join(ln + "\n" for ln in out_lines))
    except OSError as e:
        raise ValueError(f"can't write the bundle to {out}: {e.strerror or e}") from None
    return out


def print_youtube_search(query, n=15):
    """Search YouTube with yt-dlp; one JSON line per video (id, title, channel, ...). The search
    goes to yt-dlp on stdin, never on its command line: as a quoted word of an options file
    (--config-locations -), not a batch file, where everything after a space and a "#" (as in
    "cats #shorts") would be cut off as a comment."""
    query = " ".join(str(query).split())  # one line
    if LINK_RE.fullmatch(query):
        # yt-dlp would search for the words of the link and find junk
        raise RuntimeError("that's a link, not a search: play it with beam tv youtube (a YouTube "
                           "video) or beam cast (any other link)")
    try:
        r = subprocess.run(["yt-dlp", "--flat-playlist", "-J", "--no-warnings", "--config-locations", "-"],
                           input=shlex.quote(f"ytsearch{n}:{query}") + "\n", capture_output=True, text=True,
                           timeout=60, check=False)
    except FileNotFoundError:
        raise RuntimeError("YouTube search needs yt-dlp") from None
    if r.stderr.strip():
        log_lines("yt-dlp", "DEBUG", hide_search(r.stderr, query))
    if r.returncode != 0:
        # yt-dlp may quote the search ('query "..." page 1'): never shown, as a link isn't
        raise RuntimeError(search_error((r.stderr.strip().splitlines() or ["yt-dlp failed"])[-1], query))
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


def serve_bytes(handler, data, content_type, body=True, headers=None):
    handler.send_response(200)
    handler.send_header("Content-Type", content_type)
    handler.send_header("Content-Length", str(len(data)))
    for k, v in (headers or {}).items():
        handler.send_header(k, v)
    handler.end_headers()
    if body:
        try:
            handler.wfile.write(data)
        except (BrokenPipeError, ConnectionResetError):
            pass


def serve_range_file(handler, path, mime, body=True, subs_url=None, op="01", headers=None):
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
    for k, v in (headers or {}).items():
        handler.send_header(k, v)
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
        elif cmd == "writable" and not args:   # can the config itself be changed?
            return 0 if config_writable() else 1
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
                extra = "  ".join(f"{k}={t[k]}" for k in ("mac", "sonos", "speaker", "cast") if t.get(k))
                print(f"{'*' if t['current'] else ' '} {t['name']:<14} {t.get('kind', '?'):<10} {t.get('host', ''):<16} {extra}".rstrip())
        elif cmd == "speakers" and args in ([], ["--json"]):
            rows = list(all_speakers().values())
            print(json.dumps(rows) if args else "\n".join(f"  {r['name']:<14} {r['kind']:<10} {r.get('host', '')}"
                                                          for r in rows))
        elif cmd == "add-tv" and len(args) in (3, 4):
            add_tv(args[0], args[1], args[2], make_default=args[3:] != ["--keep-default"])
        elif cmd == "name-for" and len(args) == 2:
            print(name_for(*args))
        elif cmd == "tv-set" and len(args) == 3:
            set_tv_field(*args)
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
        elif cmd == "tv-named" and len(args) == 1:
            name = tv_named(args[0])
            if name is None:
                return 1
            print(name)
        elif cmd == "log-bundle" and len(args) <= 2:
            keep = "--keep-ips" in args
            rest = [a for a in args if a != "--keep-ips"]
            if len(rest) > 1:
                raise ValueError("usage: beam logs --bundle [FILE] [--keep-ips]")
            print(f"wrote {log_bundle(rest[0] if rest and rest[0] else None, keep_ips=keep)}: "
                  "look it over, then attach it")
        elif cmd == "slug" and len(args) in (1, 2):
            print(slug(*args))
        elif cmd == "ytsearch" and args == ["--stdin"]:
            try:
                print_youtube_search(stdin_line())
            except RuntimeError as e:
                print(f"beam: {e}", file=sys.stderr)
                log_error("beam", "YouTube search failed")   # a fixed reason: the error may quote the search
                return 1
        else:
            print(__doc__.split("Run as a script, ", 1)[1].split("\n", 1)[1].rstrip(), file=sys.stderr)
            return 2
    except (LookupError, ValueError) as e:
        print(f"beam: {str(e).strip(chr(39))}", file=sys.stderr)
        log_error("beam", str(e).strip(chr(39)))
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(_main(sys.argv[1:]))
