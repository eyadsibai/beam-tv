"""A stdlib simulator (roku_sim.py) as a child process on 127.0.0.1, for tests outside
scripts/tv-emulator's network: it picks free ports itself and says which on its first line.
"""
import json
import pathlib
import re
import subprocess
import sys
import threading
import urllib.error
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent


class SimProcess:
    """tests/sim/<script> on 127.0.0.1 with free ports. .port is its HTTP port, .ssdp_port
    its SSDP port; .state() and .set(**changes) are its /_sim/ endpoints."""

    def __init__(self, script, *args, host="127.0.0.1"):
        self.host, self.drain = host, None
        self.proc = subprocess.Popen(
            [sys.executable, "-B", str(HERE / script), "--host", host, "--port", "0", "--ssdp-port", "0", *args],
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        first = []
        reader = threading.Thread(target=lambda: first.append(self.proc.stdout.readline()), daemon=True)
        reader.start()
        reader.join(60)
        line = first[0] if first else None   # before stop(), whose EOF would land in `first`
        m = re.search(r"ECP (\d+), SSDP (\d+)", line or "")
        if not m:
            self.stop()
            raise RuntimeError(f"{script} didn't start (exit status {self.proc.returncode}): "
                               f"{'no output in 60 s' if line is None else repr(line)}")
        self.port, self.ssdp_port = int(m.group(1)), int(m.group(2))
        # Keep draining its output, so a chatty simulator never blocks on a full pipe
        self.drain = threading.Thread(target=self.proc.stdout.read, daemon=True)
        self.drain.start()

    @property
    def base(self):
        return f"http://{self.host}:{self.port}"

    def request(self, method, path, data=None, timeout=5):
        """(status, headers, body bytes) for one request; HTTP errors are answers too."""
        req = urllib.request.Request(self.base + path, data=data, method=method)
        try:
            with urllib.request.urlopen(req, timeout=timeout) as r:
                return r.status, r.headers, r.read()
        except urllib.error.HTTPError as e:
            with e:
                return e.code, e.headers, e.read()

    def state(self):
        return json.loads(self.request("GET", "/_sim/state")[2])

    def set(self, **changes):
        status, _, body = self.request("POST", "/_sim/set", json.dumps(changes).encode())
        if status != 200:
            raise AssertionError(f"/_sim/set {changes}: {status} {body!r}")
        return json.loads(body)

    def stop(self):
        if self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(10)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait()
        if self.drain:
            self.drain.join(5)
        if not (self.drain and self.drain.is_alive()):
            self.proc.stdout.close()
