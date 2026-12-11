"""Typing on the letter grids Plex, Prime Video and Shahid draw on LG webOS TVs.

Imported by `lgtv`. Screenshots are decoded with Pillow, imported only when a
screenshot is read, so lgtv's other commands never load it and the pure
layout/path-planning code here is testable with the stdlib alone. Without Pillow
(the script run outside uv, say) ffmpeg decodes them instead.
"""
import asyncio
import importlib.util
import io
import re
import shutil
import subprocess
import threading
import time
import urllib.request

from tvcommon import no_verify_ssl


async def press(sock, name):
    """Press a remote button on webOS's pointer-input socket."""
    await sock.send(f"type:button\nname:{name}\n\n")


# ---------- typing on an app's own letter grid ----------
# Plex, Prime Video and Shahid draw their own keyboards, which only take arrow keys.
# We type on them as a person would: screenshot the TV, find the highlighted
# key, then walk the arrows to each letter and press OK. Positions are in the
# 960x540 screenshot; a grid is rows of 6 keys plus a bottom row of wide keys.

class Grid:
    def __init__(self, rows, xs, ys, bottom_y, bottom, ltr, half, key_bg, side_up=False, escapes=(),
                 clear_below=0, field=None):
        self.rows, self.xs, self.ys, self.ltr, self.half = rows, xs, ys, ltr, half
        self.by = bottom_y
        # bottom keys: (name, first col, last col, x). UP from one returns to the column
        # you came down from; we enter all but the space bar from their first column.
        # side_up: after arriving sideways, UP lands on the key's first column (Plex);
        # otherwise where it lands is unknown, so we step off the space bar first.
        self.bottom, self.side_up = bottom, side_up
        # keys off the grid we can step back from: (x, y, half, key to press)
        self.escapes = escapes
        # a Clear key this many DOWNs below backspace (Prime), when not on the bottom row
        self.clear_below = clear_below
        self.key_bg = key_bg  # a plain key's background shade (0-255), to recognise the grid
        # where the app shows what's been typed, (x0, y0, x1, y1): an OK is done when it changes
        self.field = field
        self.B = len(rows)  # the bottom row's index

    def find(self, ch):
        for r, row in enumerate(self.rows):
            if ch in row:
                return r, row.index(ch)
        return None

    def special(self, c):
        return next(i for i, b in enumerate(self.bottom) if b[1] <= c <= b[2])


LATIN = ["abcdef", "ghijkl", "mnopqr", "stuvwx", "yz1234", "567890"]
GRID_APPS = {
    "cdp-30": ("Plex", {
        "en": Grid(LATIN, [62, 98, 134, 170, 206, 242], [85, 121, 157, 193, 229, 265], 301,
                   [("bksp", 0, 1, 80), ("space", 2, 3, 152), ("clear", 4, 5, 224)], True, 11, 69,
                   side_up=True, field=(50, 28, 236, 60))}),
    "amazon": ("Prime Video", {
        "en": Grid(LATIN, [94, 127, 160, 193, 226, 259], [86, 119, 152, 185, 218, 251], 283,
                   [("space", 0, 3, 143), ("bksp", 4, 5, 242)], True, 10, 5,
                   escapes=[(114, 317, 10, "UP", "symbols"), (208, 317, 10, "UP", "accents"),
                            (178, 344, 6, "UP", "clear")], clear_below=2,
                   field=(78, 36, 286, 66))}),
    "net.mbc.shahid-lgapp": ("Shahid", {
        "ar": Grid(["ابتثجح", "خدذرزس", "شصضطظع", "غفقكلم", "نهويةئ", "ءؤ1234", "567890"],
                   [892, 855, 818, 781, 744, 707], [121, 158, 195, 232, 269, 306, 343], 380,
                   [("toggle", 0, 0, 892), ("space", 1, 4, 800), ("bksp", 5, 5, 707)], False, 12, 45),
        "en": Grid(LATIN, [707, 744, 781, 818, 855, 892], [121, 158, 195, 232, 269, 306], 343,
                   [("toggle", 0, 0, 707), ("space", 1, 4, 800), ("bksp", 5, 5, 892)], True, 12, 45)}),
}
ARABIC_FOLD = str.maketrans({"أ": "ا", "إ": "ا", "آ": "ا", "ى": "ي"})


def _pillow():
    """Pillow's Image module, or None if it isn't installed. Imported here, when a screenshot
    is read, never at import time: lgtv's other commands don't load it."""
    try:
        from PIL import Image
    except ImportError:
        return None
    return Image


def can_decode():
    """True if screenshots can be read here: Pillow is installed (found, not imported), or ffmpeg."""
    return importlib.util.find_spec("PIL") is not None or shutil.which("ffmpeg") is not None


# Without Pillow: these scaler flags turn the JPEG's colours into RGB as Pillow (libjpeg)
# does, within 1 or 2 of 255, so the grid's brightness thresholds hold as they were tuned
SWS_FLAGS = "bilinear+accurate_rnd+full_chroma_int"


# The most pixels a screenshot may have: Pillow's own limit (Image.MAX_IMAGE_PIXELS, about
# 89 million; a 4K screen is 8.3 million). The TV's picture comes over the network, and a tiny
# file can declare a huge size, so without Pillow ffmpeg is told to refuse anything bigger
# (-max_pixels), and no more than a picture this size is read from it.
MAX_PIXELS = 89478485
# Room for ffmpeg's output beyond the raw pixels: the PPM header, or a PNG's chunks
OUTPUT_SLACK = 1 << 16


def _ffmpeg(data, codec, timeout=10):
    """ffmpeg turning one picture (data, a JPEG or PNG) into codec's format, on stdout.
    Its failures are OSErrors, as an unreadable picture is to the callers; output past
    a MAX_PIXELS picture's is one too, and ffmpeg is stopped there."""
    if not shutil.which("ffmpeg"):
        raise OSError("reading the TV's screenshot needs Pillow (run lgtv with uv, which installs it) or ffmpeg")
    cmd = ["ffmpeg", "-v", "error", "-nostdin", "-max_pixels", str(MAX_PIXELS), "-i", "pipe:0", "-frames:v", "1",
           "-sws_flags", SWS_FLAGS, "-f", "image2pipe", "-c:v", codec, "pipe:1"]
    limit = MAX_PIXELS * 3 + OUTPUT_SLACK
    timed_out = threading.Event()
    err = []
    with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as p:

        def feed():
            try:
                p.stdin.write(data)
            except OSError:  # ffmpeg stopped reading: its exit status says why
                pass
            finally:
                try:
                    p.stdin.close()
                except OSError:
                    pass

        def drain():  # keep the start of stderr; read the rest, so ffmpeg never blocks on it
            err.append(p.stderr.read(4096))
            while p.stderr.read(65536):
                pass

        def stop():
            timed_out.set()
            p.kill()

        timer = threading.Timer(timeout, stop)
        threads = [threading.Thread(target=feed, daemon=True), threading.Thread(target=drain, daemon=True)]
        timer.start()
        for t in threads:
            t.start()
        try:
            out, n = [], 0
            while chunk := p.stdout.read1(1 << 20):  # in pieces: read(limit) would set aside all of it
                out.append(chunk)
                n += len(chunk)
                if n > limit:
                    raise OSError("the TV's screenshot is too big to read")
            p.wait()
        finally:
            timer.cancel()
            if p.poll() is None:
                p.kill()
                p.wait()
            for t in threads:
                t.join()
    if timed_out.is_set():
        raise TimeoutError("ffmpeg took too long to read the TV's screenshot")
    return subprocess.CompletedProcess(cmd, p.returncode, b"".join(out), b"".join(err))


class Screenshot:
    """A picture of the TV's screen: the image file the TV sent (a JPEG), and its pixels
    as RGB, decoded (by Pillow, or ffmpeg without it) the first time they're needed."""

    def __init__(self, data, size=None, rgb=None):
        self.data = data
        self._size, self._rgb = size, rgb

    def _decode(self):
        if self._rgb is not None:
            return
        Image = _pillow()
        if Image is not None:
            try:
                with Image.open(io.BytesIO(self.data)) as im:
                    im = im.convert("RGB")
            except (OSError, ValueError, SyntaxError, Image.DecompressionBombError) as e:
                raise OSError(f"couldn't decode the TV's screenshot: {e}") from e
            self._size, self._rgb = im.size, im.tobytes()
            return
        # A PPM: a short text header with the size, then the RGB bytes
        r = _ffmpeg(self.data, "ppm")
        # (exactly one whitespace byte after the 255: the first pixel's bytes may look like more)
        m = re.match(rb"P6\s+(\d+)\s+(\d+)\s+255\s", r.stdout)
        if r.returncode or not m:
            raise OSError(f"couldn't decode the TV's screenshot: {r.stderr.decode(errors='replace').strip()[:200]}")
        w, h = int(m[1]), int(m[2])
        if w * h > MAX_PIXELS:
            raise OSError("the TV's screenshot is too big to read")
        rgb = r.stdout[m.end():m.end() + w * h * 3]
        if len(rgb) != w * h * 3:
            raise OSError("the TV's screenshot was cut short")
        self._size, self._rgb = (w, h), rgb

    @property
    def size(self):
        self._decode()
        return self._size

    def rgb(self, x, y):
        """The (r, g, b) at x, y; clamped to the picture's edges."""
        self._decode()
        w, h = self._size
        i = (min(max(y, 0), h - 1) * w + min(max(x, 0), w - 1)) * 3
        return self._rgb[i], self._rgb[i + 1], self._rgb[i + 2]

    def gray(self, x, y):
        """Brightness 0-255 at x, y, weighted as Pillow's convert("L") does (ITU-R 601-2)."""
        r, g, b = self.rgb(x, y)
        return (r * 19595 + g * 38470 + b * 7471 + 0x8000) >> 16

    def brightest(self):
        """The largest channel value anywhere in the picture."""
        self._decode()
        return max(self._rgb) if self._rgb else 0

    def encode(self, fmt):
        """The picture as a "png" or "jpeg" file, as bytes."""
        self._decode()
        Image = _pillow()
        if Image is not None:
            buf = io.BytesIO()
            Image.frombytes("RGB", self._size, self._rgb).save(buf, fmt.upper(), **({"quality": 90} if fmt == "jpeg" else {}))
            return buf.getvalue()
        r = _ffmpeg(self.data, {"png": "png", "jpeg": "mjpeg"}[fmt])
        if r.returncode or not r.stdout:
            raise OSError(f"couldn't convert the TV's screenshot: {r.stderr.decode(errors='replace').strip()[:200]}")
        return r.stdout


def _lum(img, x, y):
    return sum(sum(img.rgb(x + i, y + j)) / 3 for i in (-1, 0, 1) for j in (-1, 0, 1)) / 9


def _cell_bg(img, x, y, h):
    """A key's background brightness, sampled inside its corners (clear of the glyph)."""
    return sum(_lum(img, x + dx, y + dy) for dx in (-h, h) for dy in (-h, h)) / 4


def grid_locate(img, layouts):
    """Which layout is showing and where its highlight is: (name, (row, col)), or
    (name, ("via", KEY, key name)) on an extra key that KEY steps back from, or None."""
    # Of several layouts, the one whose bottom row is lowest and actually drawn
    for name, g in sorted(layouts.items(), key=lambda kv: -kv[1].by):
        if len(layouts) > 1 and max(_lum(img, b[3], g.by) for b in g.bottom) < 80:
            continue
        cells = [((r, c), x, y) for r, y in enumerate(g.ys) for c, x in enumerate(g.xs)]
        cells += [((g.B, b[1]), b[3], g.by) for b in g.bottom]
        scored = [(_cell_bg(img, x, y, g.half), pos) for pos, x, y in cells]
        scored += [(_cell_bg(img, x, y, h), ("via", k, n)) for x, y, h, k, n in g.escapes]
        scored.sort(key=lambda s: -s[0])  # by score alone: on a tie the positions don't compare
        if scored[0][0] >= 185 and scored[1][0] < 120:  # one white key among dark ones
            return name, scored[0][1]
        return None
    return None


def field_changed(a, b, box):
    """True if the typed text in box differs between screenshots a and b. A blinking
    caret changes a column or two; a letter typed or deleted, ten or more."""
    x0, y0, x1, y1 = box
    cols = sum(1 for x in range(x0, x1)
               if sum(abs(a.gray(x, y) - b.gray(x, y)) > 60 for y in range(y0, y1)) >= 2)
    return cols >= 3


def grid_visible(img, layouts):
    """True if one of the layouts' letters are drawn, even with nothing highlighted on them:
    most keys show the app's plain key background with a bright letter on it."""
    for g in layouts.values():
        good = 0
        for y in g.ys:
            for x in g.xs:
                px = sorted(img.gray(x + dx, y + dy) for dx in range(-7, 8) for dy in range(-7, 8))
                good += abs(px[len(px) // 2] - g.key_bg) <= 15 and px[-1] > 140
        if good >= len(g.ys) * len(g.xs) * 0.8:
            return True
    return False


def grid_walk(g, pos, memo, target):
    """Arrow presses from pos to target (a (row, col) cell or a bottom key's name).

    memo is the column UP from a bottom key returns to, when known. Returns the
    presses, where they end, and the memo there."""
    r, c = pos
    keys = []

    def fwd(n):  # move n columns (negative: back)
        keys.extend([("RIGHT" if g.ltr else "LEFT") if n > 0 else ("LEFT" if g.ltr else "RIGHT")] * abs(n))

    def up_out():
        nonlocal r, c, memo
        i = g.special(c)
        if memo is None and g.side_up:
            memo = g.bottom[i][1]
        elif g.bottom[i][0] == "space" and memo is None:
            fwd(1)  # unsure where UP from the space bar lands: step off it first
            i += 1
        c = memo if memo is not None else g.bottom[i][1]
        keys.append("UP")
        r, memo = g.B - 1, None

    if isinstance(target, tuple):
        if r == g.B:
            up_out()
        tr, tc = target
        keys.extend(["DOWN" if tr > r else "UP"] * abs(tr - r))
        fwd(tc - c)
        return keys, target, None

    i = next(i for i, b in enumerate(g.bottom) if b[0] == target)
    lo, hi = g.bottom[i][1], g.bottom[i][2]
    if r == g.B:
        j = g.special(c)
        fwd(i - j)
        if i != j:
            memo = None
    else:
        # enter from a known column; all but the space bar from their first one
        col = min(max(c, lo), hi) if target == "space" else lo
        if r != g.B - 1 or c != col:
            keys.extend(["DOWN" if g.B - 1 > r else "UP"] * abs(g.B - 1 - r))
            fwd(col - c)
        keys.append("DOWN")
        memo = col
    return keys, (g.B, lo), memo


def grid_units(ops):
    """Split ops into single key presses: ("char", ch) | ("space",) | ("bksp", n)."""
    units = []
    for op, arg in ops:
        if op == "clear":
            units.append(("clear",))
            continue
        if op == "del":
            if arg > 0 and units and units[-1][0] == "bksp":  # one press after another
                units[-1] = ("bksp", units[-1][1] + arg)
            elif arg > 0:
                units.append(("bksp", arg))
            continue
        for ch in arg.lower().translate(ARABIC_FOLD):
            units.append(("space",) if ch.isspace() else ("char", ch))
    return units


# The most a screenshot file may be: a 4K JPEG is a few MB, a 4K PNG under 30
MAX_FILE = 64 << 20


def fetch_screenshot(uri, limit=MAX_FILE):
    """The picture file at the TV's uri, refused if it's bigger than limit."""
    data = bytearray()
    with urllib.request.urlopen(uri, context=no_verify_ssl(), timeout=5) as r:
        while chunk := r.read(1 << 20):  # in pieces: read(limit) could set aside all of it
            data += chunk
            if len(data) > limit:
                raise OSError("the TV's screenshot is too big to read")
    return bytes(data)


async def tv_screenshot(call):
    """The TV's screen as a Screenshot; call(uri) makes the request on the TV's socket."""
    # A TV busy loading an app's artwork can time out one capture; the next usually works
    for attempt in (1, 2):
        try:
            uri = (await call("ssap://tv/executeOneShot"))["imageUri"]
            data = await asyncio.to_thread(fetch_screenshot, uri)
            shot = Screenshot(data)
            await asyncio.to_thread(shot._decode)  # here, so a bad picture is retried like a failed fetch
            return shot
        except (OSError, TimeoutError):
            if attempt == 2:
                raise
            await asyncio.sleep(0.5)


async def grid_type(call, sock, app, units, progress=lambda left: None):
    """Type units (from grid_units) on the app's letter grid, taking each off the list
    once it's typed: after an error, what's left is what didn't reach the TV.
    Returns an error message, or None. progress(n) hears how many are left.

    Before each OK it checks, on a fresh screenshot, that the intended key is
    highlighted, and walks again from wherever the highlight really is if not:
    an app busy loading results can drop or delay a press."""
    title, layouts = GRID_APPS[app]
    lost = f"open {title}'s search first: its letter grid isn't on the screen"

    # The search results sit beside the letters: left of them for a right-to-left app
    toward_grid = "LEFT" if next(iter(layouts.values())).ltr else "RIGHT"

    last = None  # the latest screenshot

    async def where(settle=0.25, expect=None):
        """Locate the highlight, stepping back onto the grid when it's in the results
        beside the letters or on a known extra key.

        Anywhere but expect is only believed once two screenshots agree: a busy app
        can show presses late, and re-planning from a stale highlight overshoots."""
        nonlocal last
        seen = None
        for _ in range(12):
            await asyncio.sleep(settle)  # let the highlight settle
            img = last = await tv_screenshot(call)
            found = grid_locate(img, layouts)
            if found and found[1][0] != "via":
                if expect is None or found in (expect, seen):
                    return found
                seen, settle = found, 0.35
                continue
            seen = None
            if found:
                await press(sock, found[1][1])
            elif grid_visible(img, layouts):
                await press(sock, toward_grid)
            else:
                return None
            settle = 0.4
        return None

    gap = 0.15  # between arrows; longer once the app is seen dropping them

    async def keys(ks):
        for k in ks:
            await press(sock, k)
            await asyncio.sleep(gap)

    async def ok(times, field):
        """Press OK; with field, wait after each for the typed text to change. The app
        freezes for a moment as it reloads its results, and drops arrows sent meanwhile.
        A press that shows no change isn't repeated: a thin letter can look unchanged,
        and pressing again would type it twice. Nor is one whose screenshot fails: it
        was sent, so it counts as typed, and a retry of what's left won't send it again."""
        nonlocal last
        for _ in range(times):
            before = last if field else None
            if field and before is None:
                before = await tv_screenshot(call)  # before the press: failing here sends nothing
            await press(sock, "ENTER")
            if not field:
                await asyncio.sleep(0.15)
                continue
            deadline = time.monotonic() + 2.5
            while True:
                await asyncio.sleep(0.2)
                try:
                    last = await tv_screenshot(call)
                except (OSError, TimeoutError, KeyError, ValueError):  # what lgtv pipe retries on
                    last = field = None  # can't watch: the presses left go out unwatched
                    break
                if field_changed(before, last, field):
                    break
                if time.monotonic() > deadline:
                    field = None  # nothing to see (an empty box, say): stop waiting
                    break

    found = await where(0)
    if not found:
        return lost
    lname, pos = found
    memo, tries, switches = None, 0, 0
    while units:
        progress(len(units))
        unit, g, switch_to = units[0], layouts[lname], None
        if unit[0] == "char" and g.find(unit[1]) is None:
            switch_to = next((n for n, o in layouts.items() if o.find(unit[1])), None)
            if switch_to is None:
                units.pop(0)  # not on this keyboard
                continue
            target, presses = "toggle", 1
        elif unit[0] == "char":
            target, presses = g.find(unit[1]), 1
        elif unit[0] == "clear":
            if any(b[0] == "clear" for b in g.bottom):
                target, presses = "clear", 1
            elif g.clear_below:
                target, presses = "bksp", 0  # then step down to the Clear key
            else:
                target, presses = "bksp", 30  # no Clear key: delete more than a search holds
        else:
            target, presses = unit[0], unit[1] if unit[0] == "bksp" else 1

        moves, expect, new_memo = grid_walk(g, pos, memo, target)
        await keys(moves)
        if moves:
            found = await where(expect=(lname, expect))
            if not found:
                return lost
            if found != (lname, expect):  # re-plan from where the highlight really is
                lname, pos, memo = found[0], found[1], None
                tries += 1
                gap = min(0.6, gap * 2)  # presses went missing: the app is busy, go slower
                if tries > 6:
                    return f"the highlight on {title}'s letters keeps landing somewhere unexpected; try again"
                continue
            # Landed where planned: ease back toward full speed. A busy spell (results
            # loading) slows typing down, but shouldn't slow the rest of the text.
            gap = max(0.15, gap * 0.7)
        tries = 0
        if unit[0] == "clear" and presses == 0:
            await keys(["DOWN"] * g.clear_below)
            await asyncio.sleep(0.25)
            hit = grid_locate(await tv_screenshot(call), layouts)
            if hit and hit[1][0] == "via" and hit[1][2] == "clear":
                await ok(1, g.field)
                units.pop(0)
            else:
                units[0] = ("bksp", 30)  # didn't find it: delete instead
            found = await where()
            if not found:
                return lost
            lname, pos, memo = found[0], found[1], None
            continue
        # A space can't be seen at the end of the text, and the layout toggle types nothing
        watch = g.field if unit[0] in ("char", "bksp", "clear") and not switch_to else None
        await ok(presses, watch)
        if switch_to:
            # The other layout opens on its first key, but a busy app can drop or delay the
            # switch: plan the letter from what the screen shows, and keep it till it's typed
            found = await where(0.4, expect=(switch_to, (0, 0)))
            if not found:
                return lost
            lname, pos, memo = found[0], found[1], None
            if lname != switch_to:
                switches += 1
                if switches > 3:
                    return f"{title}'s letters didn't switch to the other alphabet; try again"
        else:
            switches = 0
            pos, memo = expect, new_memo
            units.pop(0)
    progress(0)
    return None
