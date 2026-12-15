"""The Python cast, run as its program is, but with a TV that isn't there: whatever starts
playing plays at once, at 3:20 of 10:00. The service, its socket and its client are its own.

    python3 -I service.py <cast> <its arguments>
"""
import importlib.machinery
import importlib.util
import os
import sys

# The service it starts runs this without -B: no __pycache__ beside the cast it loads (in a
# package, it would be packed in with it)
sys.dont_write_bytecode = True
path = os.path.realpath(sys.argv[1])
sys.argv = sys.argv[1:]
loader = importlib.machinery.SourceFileLoader("cast", path)
cast = importlib.util.module_from_spec(importlib.util.spec_from_loader("cast", loader))
loader.exec_module(cast)
cast.SCRIPT = os.path.realpath(__file__)     # what its client starts
cast.BUILD_FILES = (path, cast.SCRIPT)


def start(player, i, from_start=False, to=None):
    to = to or {}
    if to.get("host"):
        player.host, player.tv, player.via = to["host"], to.get("tv"), to.get("via", "dlna")
    player.index = i
    player.set_state("playing")
    player.position, player.duration = 200, 600


class Popen(cast.subprocess.Popen):
    def __init__(self, args, **kw):   # the service, started the way this is
        if args[1:] == [cast.SCRIPT, "daemon"]:
            args = [args[0], "-I", cast.SCRIPT, path, "daemon"]
        super().__init__(args, **kw)


cast.subprocess.Popen = Popen
cast.Player.start = start
cast.Player.poll = lambda player: None
cast.Player.halt = lambda player: None
cast.tvcommon.run_logged("cast", cast.main)
