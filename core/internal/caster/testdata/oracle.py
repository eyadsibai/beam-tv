"""What the Python `cast` answers to the cases on stdin, for oracle_test.go: run as
python3 -I -B oracle.py <path of cast>. It runs no program and reaches no network."""
import importlib.machinery
import importlib.util
import json
import os
import sys
import types

loader = importlib.machinery.SourceFileLoader("cast", sys.argv[1])
cast = importlib.util.module_from_spec(importlib.util.spec_from_loader("cast", loader))
loader.exec_module(cast)
cases = json.load(sys.stdin)
Player = cast.Player

cast.find_subs = lambda *a: None
saved, has_saved = cast.saved_position, cast.has_saved_position
cast.saved_position, cast.has_saved_position = (lambda src: 0), (lambda src: False)
cast.os.path.isfile = lambda p: True
cast.os.makedirs = lambda *a, **k: None
Player.ensure_tv = lambda *a: None
Player.cleanup_item_dirs = lambda *a: None
relayed = []
cast.MEDIA.relay_url = lambda url, headers: relayed.append([url, list(headers.items())]) or f"http://relay/{len(relayed) - 1}"


def prepared(case, item):
    """How the player would send the item: what prepare() hands to it, and the ffmpeg commands."""
    relayed.clear()
    enc = case.get("encoder")
    cast.hw_encoder = lambda: tuple(e or None for e in enc) if enc else None
    cast.tv_line = lambda name: {"kind": case.get("kind", "")}
    p = Player()
    p.gen, p.via = 1, "chromecast" if case["cast"] else "dlna"
    p.ctrl = types.SimpleNamespace(model=case.get("model", ""))
    p.prepare(1, item | {"transcode": case.get("transcode", False), "hd": case.get("hd", False), "no_app": True}, False)
    while True:
        what, _, prep = p.actions.get_nowait()
        if what == "_failed":
            return {"error": prep if isinstance(prep, str) else prep[0], "log": "" if isinstance(prep, str) else prep[1]}
        if what == "_prepared":
            break
    out = {"mode": prep["mode"], "uhd": bool(prep["uhd"]), "duration": json.dumps(prep["duration"])}
    if prep["mode"] == "stream":
        s = prep["stream"]
        out["args"] = [cast.MEDIA.ffmpeg(at, s, software_fallback=cpu)[1:] for at, cpu in ((0.0, False), (90.5, False), (0.0, True))]
        out["fallback"] = bool(s["fallback"])
    return out


def video(case):
    cast.probe = lambda path: case["info"]
    return prepared(case, {"src": "/v/film" + case["ext"], "kind": "file"})


def link(case):
    ran = []

    def run(cmd, timeout=60, env=None, input=None):
        ran.append([cmd, timeout, input])
        return types.SimpleNamespace(returncode=case.get("code", 0), stdout=case.get("out", ""), stderr=case.get("err", ""))
    cast.run = run
    out = prepared(case, {"src": case["url"], "kind": "url"})
    if "error" not in out:
        out["media"] = relayed[:]
        out["title"] = cast.resolve_link(case["url"])["title"]
    return out | {"ran": ran[:1]}


def target(case):
    height, fps = cast.cast_max_height(case["model"], case["kind"]), cast.cast_max_fps(case["model"])
    return [height if height and height < 2160 else 0, fps or 0]


def positions(case):
    """The file after these changes, and what's remembered after each."""
    cast.POSITIONS = os.path.join(os.environ["HOME"], "positions.json")
    if os.path.exists(cast.POSITIONS):
        os.remove(cast.POSITIONS)
    if case["file"]:
        cast.tvcommon.write_private(cast.POSITIONS, case["file"])
    said = []
    for n, (do, src, pos, dur) in enumerate(case["do"]):
        cast.time.time = lambda at=n: 1000000 + at + 0.9
        if do == "remember":
            cast.remember_position(src, pos, dur)
        elif do == "forget":
            cast.forget_position(src)
        said.append([saved(src), has_saved(src)])
    with open(cast.POSITIONS) as f:
        return {"said": said, "file": f.read()}


ask = {
    "positions": positions,
    "videos": video,
    "links": link,
    "targets": target,
    "titles": cast.link_title,
    "reach": cast.tv_can_reach,
    "urls": cast.is_url,
    "exts": cast.is_video,
    "orders": lambda names: sorted(names, key=cast.natural),
    "vtt": lambda text: cast.srt_to_vtt(text.encode()).decode(),
    "shifts": lambda c: cast.shift_subs(c["text"].encode(), c["by"]).decode(),
}
json.dump({kind: [ask[kind](c) for c in some] for kind, some in cases.items()}, sys.stdout)
