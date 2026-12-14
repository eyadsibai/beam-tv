"""A stand-in for Sunshine's web API on 127.0.0.1, as much of it as pairing uses: basic auth, the
way to /welcome without a login, /api/clients/list, /api/password, and /api/pin (with the list of
waiting pairings, or the older API without it). It listens while `runs()` says the desktop's
Sunshine does: beam screen on first checks that nobody else has the port."""
import base64
import http.server
import json
import os
import pathlib
import random
import shutil
import socket
import ssl
import subprocess
import threading
import time

OPENSSL = shutil.which("openssl")
USER, PASSWORD, PIN = "eve", "s3cr3t-Pa55word", "7294"
TV_PAIRING = "0123456789abcdef0123456789abcdef"


def make_cert(folder, name):
    cert, key = folder / f"{name}.pem", folder / f"{name}.key"
    subprocess.run([OPENSSL, "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                    "-subj", "/CN=Sunshine Gamestream Host", "-keyout", str(key), "-out", str(cert)],
                   check=True, capture_output=True, timeout=60)
    return cert, key


def free_base():
    """A `port` for sunshine.conf whose four ports are free. Below those the system gives to
    connections out: one of a test's own could take a port that beam screen checks for."""
    for base in random.sample(range(20000, 30000), 100):
        try:
            for off in (-5, 0, 1, 21):
                socket.create_server(("", base + off)).close()
            return base
        except OSError:
            pass
    raise RuntimeError("no four free ports for Sunshine")


class Sunshine:
    def __init__(self, cert, key, host, runs):
        self.login = (USER, PASSWORD)
        self.lists = True      # it lists the pairings that wait (from 2026.9)
        self.boost = False     # an older one: every value a string ("true"), as Boost writes JSON
        self.pending = [{"id": TV_PAIRING, "name": "", "address": f"::ffff:{host}"}]
        self.says = {}         # a path: (status, body, headers) it answers instead
        self.garbage = b""     # what it answers in place of HTTP
        self.slow = 0          # seconds before it answers a PIN
        self.late = 0          # seconds from its start until its web API answers
        self.paired = lambda name: None
        self.requests = []     # (method, path, Authorization, body)
        self.cmdlines = []     # those of this user's processes during each request (Linux)
        stub = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def reply(self, code, body=None, headers=()):
                data = body if isinstance(body, bytes) else json.dumps(body if body is not None else {}).encode()
                self.send_response(code)
                for k, v in headers:
                    self.send_header(k, v)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def answer(self):
                n = int(self.headers.get("Content-Length") or 0)
                body = json.loads(self.rfile.read(n)) if n else None
                stub.requests.append((self.command, self.path, self.headers.get("Authorization"), body))
                stub.look_at_command_lines()
                if stub.garbage:
                    self.wfile.write(stub.garbage)
                    return None
                if self.path in stub.says:
                    return self.reply(*stub.says[self.path])
                if self.path == "/api/password" and self.command == "POST":
                    if stub.login:
                        return self.reply(401, {"status": False})
                    stub.login = (body["newUsername"], body["newPassword"])
                    return self.reply(200, {"status": stub.yes(True)})
                if not stub.login:
                    return self.reply(307, headers=[("Location", "/welcome")])
                want = "Basic " + base64.b64encode(":".join(stub.login).encode()).decode()
                if self.headers.get("Authorization") != want:
                    return self.reply(401, {"status": False, "error": "Unauthorized"})
                if self.path == "/api/clients/list":
                    return self.reply(200, {"named_certs": [], "status": True})
                if self.path == "/api/pin" and self.command == "GET":
                    return self.reply(200, {"pairings": stub.pending}) if stub.lists else self.reply(404, {"error": "Not Found"})
                if self.path == "/api/pin":
                    time.sleep(stub.slow)
                    ok = body.get("pin") == PIN and (not stub.lists or body.get("pairing_id") == TV_PAIRING)
                    if ok:
                        stub.paired(body["name"])
                    return self.reply(200, {"status": stub.yes(ok)})
                return self.reply(404)

            do_GET = do_POST = answer

        class Server(http.server.ThreadingHTTPServer):
            daemon_threads = True

            def handle_error(self, request, client_address):
                pass   # one that hangs up isn't news

        self.tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        self.tls.load_cert_chain(cert, key)
        self.port = free_base() + 1   # its web pages' (sunshine.conf's port is one less)
        self.start = lambda: Server(("127.0.0.1", self.port), Handler)
        self.over = threading.Event()
        self.thread = threading.Thread(target=self.follow, args=(runs,), daemon=True)
        self.thread.start()

    def follow(self, runs):
        server = started = None
        while not self.over.wait(0.05):
            if not runs():
                server = started = self.stop(server)
            elif not started:
                started = time.monotonic()
            elif not server and time.monotonic() - started >= self.late:
                server = self.start()
                server.socket = self.tls.wrap_socket(server.socket, server_side=True, do_handshake_on_connect=False)
                threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True).start()
        self.stop(server)

    @staticmethod
    def stop(server):
        if server:
            server.shutdown()
            server.server_close()

    def yes(self, ok):
        return str(ok).lower() if self.boost else ok

    def look_at_command_lines(self):
        for pid in os.listdir("/proc") if os.path.isdir("/proc") else []:
            if pid.isdigit():
                try:
                    self.cmdlines.append(pathlib.Path("/proc", pid, "cmdline").read_bytes())
                except OSError:
                    pass

    def pins(self):
        return [r for r in self.requests if r[:2] == ("POST", "/api/pin")]

    def close(self):
        self.over.set()
        self.thread.join()
