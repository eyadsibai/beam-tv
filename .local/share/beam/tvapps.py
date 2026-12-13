"""The apps Beam knows by name, your favourites (BEAM_APPS), and which of them the current TV
can open. Stdlib only, like tvcommon, so samsungtv and androidtv import their app lists
from here.

Run as a script (`beam apps` runs it):
  tvapps.py apps [--json] [--refresh]   the favourites for the current TV, and which it can open
  tvapps.py name <app id>               the display name of the app on screen, as JSON
"""
import json
import os
import pathlib
import re
import subprocess
import sys
import time

sys.dont_write_bytecode = True
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import tvcommon  # noqa: E402

DEFAULT_FAVOURITES = ("Netflix", "YouTube", "Prime Video", "Plex")
CACHE_SECONDS = 600   # how long a TV's list of installed apps is trusted
TOOL_TIMEOUT = 20     # seconds to wait for the TV to list its apps


class App:
    """One app: the name people know, other names they type, and its ID on each kind of TV.

    lg: webOS app IDs the TV reports. LG TVs list what's installed, so these only help
        match a listed app and name the one on screen; they were seen on LG TVs.
    samsung: Tizen app IDs, newest first (IDs changed around 2020; samsungtv tries each).
    androidtv: the Android package.
    icon: a Nerd Font glyph for the Omarchy remote's button ("" for none).
    """

    def __init__(self, label, aliases=(), lg=(), samsung=(), androidtv="", icon=""):
        self.label, self.aliases = label, tuple(aliases)
        self.lg, self.samsung, self.androidtv, self.icon = tuple(lg), tuple(samsung), androidtv, icon

    def names(self):
        return (self.label, *self.aliases)


# Samsung IDs: the community list samsungtvws publishes,
#   https://github.com/xchwarze/samsung-tv-ws-api/blob/master/APPLICATIONS.md
# (the same table as https://tavicu.github.io/homebridge-samsung-tizen/extra/applications.html).
# Android packages: each one's Google Play page, https://play.google.com/store/apps/details?id=PACKAGE
# (checked to exist and to be the app named).
# An app missing an ID here can still open where the TV lists its apps (LG; Samsung when it
# answers), and on Android TV by its package name in BEAM_APPS.
# The Go drivers have a copy, core/internal/shared/apps: change an app in both (its test
# compares them).
CATALOG = (
    App("Netflix", lg=("netflix",), samsung=("3201907018807", "11101200001"),
        androidtv="com.netflix.ninja", icon="\U000f0746"),
    App("YouTube", lg=("youtube.leanback.v4",), samsung=("111299001912",),
        androidtv="com.google.android.youtube.tv", icon="\U000f05c3"),
    App("Prime Video", aliases=("Prime", "Amazon Prime", "Amazon Prime Video"), lg=("amazon",),
        samsung=("3201910019365", "3201512006785"), androidtv="com.amazon.amazonvideo.livingroom",
        icon=""),
    App("Plex", lg=("cdp-30", "plex"), samsung=("3201512006963",), androidtv="com.plexapp.android",
        icon="\U000f06ba"),
    App("Shahid", aliases=("MBC Shahid",), lg=("net.mbc.shahid-lgapp", "shahid"),
        androidtv="net.mbc.shahidTV", icon="\U000f057c"),
    App("OSN+", aliases=("OSN", "OSN Plus"), androidtv="com.osn.go"),
    App("Disney+", aliases=("Disney", "Disney Plus"), lg=("com.disney.disneyplus-prod",),
        samsung=("3202204027038", "3202009021709", "3201901017640"), androidtv="com.disney.disneyplus"),
    App("Max", aliases=("HBO Max",), samsung=("3202301029760",), androidtv="com.wbd.stream"),
    App("Apple TV", aliases=("Apple TV+",), lg=("com.apple.appletv",), samsung=("3201807016597",),
        androidtv="com.apple.atve.androidtv.appletv"),
    App("Crunchyroll", androidtv="com.crunchyroll.crunchyroid"),
    App("Paramount+", aliases=("Paramount", "Paramount Plus"), samsung=("3202110025305", "3201710014981"),
        androidtv="com.cbs.ott"),
    App("Hulu", samsung=("3201601007625",), androidtv="com.hulu.livingroomplus"),
    App("Peacock", aliases=("Peacock TV",), samsung=("3202006020991",)),
    App("DAZN", samsung=("3201806016390",), androidtv="com.dazn"),
    App("Pluto TV", aliases=("Pluto",), samsung=("3201808016802",), androidtv="tv.pluto.android"),
    App("MUBI", androidtv="com.mubi"),
    App("Twitch", samsung=("3202203026841",), androidtv="tv.twitch.android.app"),
    App("Spotify", lg=("spotify-beehive",), samsung=("3201606009684",), androidtv="com.spotify.tv.android"),
    App("Anghami", androidtv="com.anghami"),
    App("YouTube Music", androidtv="com.google.android.youtube.tvmusic"),
    App("Apple Music", samsung=("3201908019041",)),
    App("Jellyfin", androidtv="org.jellyfin.androidtv"),
    App("Emby", samsung=("3201606009872",)),
    App("Kodi", androidtv="org.xbmc.kodi"),
    App("VLC", androidtv="org.videolan.vlc"),
    App("Moonlight", lg=("com.limelight.webos",), androidtv="com.limelight"),
    App("Steam Link", samsung=("3201702011851",)),
    App("Internet", aliases=("Browser", "Internet (browser)"), samsung=("org.tizen.browser",)),
)

# The webOS screens that aren't apps, as {id: (translation key, English name)}. The Omarchy
# widget shows the translation (service.app.<key>); the Mac app the English.
BUILT_IN = {
    "com.webos.app.miracast": ("screenShare", "Screen Share"),
    "com.palmdts.devmode": ("devMode", "Developer Mode"),
    "com.webos.app.livetv": ("liveTv", "Live TV"),
    "com.webos.app.home": ("home", "Home"),
    "com.webos.app.browser": ("browser", "Browser"),
    "com.webos.app.photovideo": ("photos", "Photos & videos"),
    "com.webos.app.mediadiscovery": ("mediaPlayer", "Media player"),
    "com.webos.app.dlnadmr": ("casting", "Casting"),
}


def norm(text):
    """What's compared when matching names: letters (any script, any case), digits and +."""
    return "".join(c for c in (text or "").casefold() if c.isalnum() or c == "+")


def find(name):
    """The catalog's app called `name` (its name or another name for it, any case or
    spacing), else one of its IDs; None when Beam doesn't know it."""
    want = norm(name)
    if not want:
        return None
    for app in CATALOG:
        if want in (norm(n) for n in app.names()):
            return app
    for app in CATALOG:
        if name in app.lg or name in app.samsung or name == app.androidtv:
            return app
    return None


def known(kind):
    """{label: ID} of the apps with an ID for this kind of TV (samsung: a tuple of IDs)."""
    if kind == "samsung":
        return {a.label: a.samsung for a in CATALOG if a.samsung}
    if kind == "androidtv":
        return {a.label: a.androidtv for a in CATALOG if a.androidtv}
    return {a.label: a.lg for a in CATALOG if a.lg}


# ---------- favourites ----------

def parse_favourites(text):
    """BEAM_APPS ("Netflix, YouTube, Shahid") as a list: split on commas, spacing tidied,
    the same app (any case) once. Unset or empty: the default four."""
    out, seen = [], set()
    for part in (text or "").split(","):
        name = " ".join(part.split())
        if name and name.lower() not in seen:
            seen.add(name.lower())
            out.append(name)
    return out or list(DEFAULT_FAVOURITES)


def favourites():
    return parse_favourites(tvcommon.setting("BEAM_APPS"))


# ---------- the TV's own list of installed apps, cached ----------

def cache_file(tv_name):
    return tvcommon.learned_file().parent / "apps" / f"{tv_name or 'tv'}.json"


def read_cache(tv, max_age=CACHE_SECONDS):
    """The apps saved for this TV, if saved for the same kind and address within max_age
    seconds (None: any age). None when there's nothing that fits."""
    c = tvcommon.read_json(cache_file(tv.get("name")))
    if not isinstance(c, dict) or c.get("kind") != tv.get("kind") or c.get("host") != tv.get("host"):
        return None
    at = c.get("at")
    if not isinstance(at, (int, float)) or (max_age is not None and not 0 <= time.time() - at < max_age):
        return None
    apps = c.get("apps")
    return [(a["id"], a.get("name", "")) for a in apps if isinstance(a, dict) and a.get("id")] \
        if isinstance(apps, list) else None


def write_cache(tv, apps):
    tvcommon.write_json(cache_file(tv.get("name")), {
        "kind": tv.get("kind"), "host": tv.get("host"), "at": time.time(),
        "apps": [{"id": i, "name": n} for i, n in apps]})


def ask_tv(kind):
    """The apps installed on the current TV as [(id, name)], or None when it can't say (off,
    unreachable, or a Samsung that won't list them)."""
    tool = {"lg": ["beam", "tv"], "samsung": ["samsungtv"]}.get(kind)
    if not tool:
        return None
    try:
        r = subprocess.run([*tool, "apps", "--json"], capture_output=True, text=True,
                           timeout=TOOL_TIMEOUT, stdin=subprocess.DEVNULL, check=False)
        data = json.loads(r.stdout) if r.returncode == 0 else None
    except (OSError, ValueError, subprocess.TimeoutExpired):
        return None
    if isinstance(data, dict):   # samsungtv: {"listed": bool, "apps": [...]}
        data = data.get("apps") if data.get("listed") else None
    if not isinstance(data, list):
        return None
    return [(a["id"], a.get("name", "")) for a in data if isinstance(a, dict) and a.get("id")]


# The address override each takes (beam tv on an LG, samsungtv): the TV it then asks is that one
HOST_OVERRIDE = {"lg": "LGTV_HOST", "samsung": "SAMSUNGTV_HOST"}


def installed(tv, refresh=False):
    """(apps, source) for an LG or Samsung TV: source "cache", "tv", "stale" (an old list,
    the TV didn't answer) or "" (no list: apps is None)."""
    # Saved under the address actually asked, so an override's TV and the configured one
    # never get each other's list
    tv = dict(tv, host=os.environ.get(HOST_OVERRIDE.get(tv.get("kind"), ""), "") or tv.get("host"))
    if not refresh:
        apps = read_cache(tv)
        if apps is not None:
            return apps, "cache"
    apps = ask_tv(tv.get("kind"))
    if apps is not None:
        try:
            write_cache(tv, apps)
        except OSError:   # another beam apps writing it at the same moment, or a full disk
            pass
        return apps, "tv"
    apps = read_cache(tv, max_age=None)
    return (apps, "stale") if apps is not None else (None, "")


def match_installed(name, apps, ids=()):
    """The (id, title) in a TV's list of installed apps that `name` means: a known ID of the
    app, then the same title or ID, then a title or ID containing it, as long as that isn't
    another app Beam knows when `name` is one too (YouTube Music for YouTube). None if none."""
    app = find(name)
    wants = ({norm(n) for n in (app.names() if app else ())} | {norm(name)}) - {""}
    by_id = {aid: (aid, title) for aid, title in reversed(apps)}
    for i in ids:   # in the order given: newest first, or the one asked for by itself
        if i in by_id:
            return by_id[i]
    for aid, title in apps:
        if norm(title) in wants or aid.lower() == name.lower():
            return aid, title
    q = norm(name)
    for aid, title in apps:
        if q and (q in norm(title) or q in norm(aid)):
            other = find(title) or find(aid)
            if app is None or other is None or other is app:
                return aid, title
    return None


def looks_like_package(name):
    """An Android package (or a dotted Tizen ID like org.tizen.browser) written out."""
    return bool(re.fullmatch(r"[A-Za-z]\w*(\.[\w-]+)+", name))


def looks_like_id(name):
    """A Tizen app ID written out (a number, or dotted), rather than an app's name."""
    return looks_like_package(name) or bool(re.fullmatch(r"\d{9,}", name))


# ---------- which favourites the TV can open ----------

def check(names, tv, refresh=False):
    """{"tv", "kind", "checked", "apps": [...]}: each favourite with the ID `beam tv app` takes
    to open it, its label, and whether the current TV can. checked is False when the TV's
    own list wasn't available, so what's known about apps stands in for it."""
    kind = (tv or {}).get("kind") or ""
    rows, apps, checked = [], [], True   # apps: the catalog's app for each row (or None)
    listed = None
    if kind in ("lg", "samsung"):
        listed, source = installed(tv, refresh)
        checked = source in ("cache", "tv")
    for name in names:
        app = find(name)
        row = {"name": name, "label": app.label if app else name, "id": "", "available": False}
        if app and app.icon:
            row["icon"] = app.icon
        if not tv:
            row["reason"] = "no TV set up (beam setup)"
        elif kind == "dlna":
            row["reason"] = "this TV is for casting only"
        elif kind == "cec":
            row["reason"] = "HDMI-CEC can't open apps"
        elif kind == "androidtv":
            if app and app.androidtv:
                row |= {"id": app.androidtv, "available": True}
            elif looks_like_package(name):
                row |= {"id": name, "available": True}
            else:
                row["reason"] = "not an app androidtv knows; put its package name in BEAM_APPS"
        elif listed is not None:
            ids = (app.lg if kind == "lg" else app.samsung) if app else ()
            if name in ids:   # one of its IDs, asked for by itself: that one first
                ids = (name, *ids)
            hit = match_installed(name, listed, ids)
            if hit:
                row |= {"id": hit[0], "available": True}
                if not app and hit[1]:
                    row["label"] = hit[1]
            else:
                row["reason"] = "not installed on the TV"
        elif kind == "samsung":   # the TV won't list its apps: the IDs Beam knows
            if app and name in app.samsung:   # one of its IDs, asked for by itself: that one
                row |= {"id": name, "available": True}
            elif app and app.samsung:
                row |= {"id": app.label, "available": True}   # samsungtv tries each of its IDs
            elif looks_like_id(name):
                row |= {"id": name, "available": True}
            else:
                row["reason"] = "the TV didn't list its apps, and Beam doesn't know this one's ID"
        elif kind == "lg":   # the TV didn't answer and nothing is saved: the names Beam knows
            if app:
                row |= {"id": app.lg[0] if app.lg else app.label, "available": True}
            else:
                row["reason"] = "the TV didn't answer, so its apps couldn't be checked"
        else:
            row["reason"] = f"unknown kind of TV {kind!r}"
        # One button an app: the same ID, or the same app Beam knows under two of its IDs
        twin = next((r for r, a in zip(rows, apps, strict=True) if row["available"] and r["available"]
                     and (r["id"] == row["id"] or (app is not None and a is app))), None)
        if twin:
            row |= {"id": "", "available": False, "reason": f"the same app as {twin['name']}"}
        rows.append(row)
        apps.append(app)
    return {"tv": (tv or {}).get("name", ""), "kind": kind, "checked": checked, "apps": rows}


def current_tv():
    try:
        return tvcommon.resolve_tv()
    except LookupError:
        return None


# ---------- the app on screen, by name ----------

def _screen_names():
    names = {"plex": "Plex", "shahid": "Shahid"}
    for app in CATALOG:
        for i in (*app.lg, *app.samsung, app.androidtv):
            if i:
                names[i] = app.label
    return names


SCREEN_NAMES = _screen_names()


def screen_name(app_id):
    """{"name", "builtin"}: what to call the app a TV says is on screen. builtin is the
    translation key of a webOS screen that isn't an app (Live TV, Home, ...), else ""."""
    s = str(app_id or "").strip()
    if s in ("", "?"):
        return {"name": "", "builtin": ""}
    if s in SCREEN_NAMES:
        return {"name": SCREEN_NAMES[s], "builtin": ""}
    if s in BUILT_IN:
        key, english = BUILT_IN[s]
        return {"name": english, "builtin": key}
    hdmi = re.search(r"hdmi(\d)", s, re.I)
    if hdmi:
        return {"name": f"HDMI {hdmi.group(1)}", "builtin": ""}
    # Store IDs carry the platform: "net.mbc.shahid-lgapp" is Shahid
    last = re.sub(r"[-_](lg|webos|tv|app|lgapp|prod|android|androidtv)$", "", s.split(".")[-1], flags=re.I)
    last = re.sub(r"[-_]+", " ", last)
    return {"name": last[:1].upper() + last[1:], "builtin": ""}


# ---------- the command ----------

def print_table(result):
    tv = result["tv"] or "no TV"
    print(f"favourites (BEAM_APPS) on {tv}" + (f" ({result['kind']})" if result["kind"] else "")
          + ("" if result["checked"] else ", not checked with the TV"))
    for row in result["apps"]:
        mark = "ok" if row["available"] else "--"
        what = row["id"] if row["available"] else row.get("reason", "")
        print(f"  {mark}  {row['label']:<16} {what}")


def main(argv):
    cmd, args = (argv[0], argv[1:]) if argv else ("", [])
    if cmd == "name" and len(args) == 1:
        print(json.dumps(screen_name(args[0]), ensure_ascii=False))
        return 0
    if cmd == "apps" and set(args) <= {"--json", "--refresh"}:
        result = check(favourites(), current_tv(), refresh="--refresh" in args)
        if "--json" in args:
            print(json.dumps(result, ensure_ascii=False))
        else:
            print_table(result)
        return 0
    if cmd == "apps" and args and args[0] in ("-h", "--help", "help"):
        print("beam apps [--json] [--refresh]\n\n"
              "Your favourite apps (BEAM_APPS in ~/.config/beam/config, default\n"
              f"\"{', '.join(DEFAULT_FAVOURITES)}\") and which of them the current TV can open.\n"
              "The remotes show a button for each one it can. --refresh asks the TV again\n"
              f"instead of using the list it gave in the last {CACHE_SECONDS // 60} minutes.\n\n"
              "beam apps --all [--json] lists the apps on the TV instead (Android TV: with network debugging).")
        return 0
    print(__doc__.split("Run as a script", 1)[1].split("\n", 1)[1].rstrip(), file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(tvcommon.run_logged("tvapps", main, sys.argv[1:]))
