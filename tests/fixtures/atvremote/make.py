#!/usr/bin/env -S uv run -q --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["androidtvremote2==0.3.3"]
# ///
"""The golden bytes of Google's TV remote protocol (remote v2), made with androidtvremote2,
the library the Python androidtv uses: what the Go simulator (core/internal/sim/atvremote)
and the Go driver (Go core phase 5, #100) must send and read byte for byte.

  make.py           write the fixtures here
  make.py --check   check the fixtures here are what the library makes (exit 1 if not)

What it writes, beside itself:
  <name>.hex       one message each, in hex, without the length in front. The client's
                   (client-*.hex) are what androidtvremote2's own code sends, caught from
                   its protocol classes; the TV's (tv-*.hex) are built with its protobuf
                   classes, with the values the simulator sends
  framed.hex       a message as it goes on the wire: its length (a varint) and then it
  secrets.json     pairing-secret vectors: two key pairs' public numbers, a code, and the
                   secret androidtvremote2 sends for it (or that it refuses the code)
  client-secret.hex  the message that secret goes in, for the first vector
  keycodes.json    RemoteKeyCode: every key name and its number

The keys in secrets.json are made once and kept: --check reuses them (only their public
numbers are kept; the certificates the library reads are made around them each time).
"""
import asyncio
import hashlib
import json
import pathlib
import sys

from androidtvremote2 import pairing, remote
from androidtvremote2.exceptions import InvalidAuth
from androidtvremote2.polo_pb2 import Options, OuterMessage
from androidtvremote2.remotemessage_pb2 import RemoteKeyCode, RemoteMessage
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from cryptography.x509.oid import NameOID

HERE = pathlib.Path(__file__).resolve().parent

# What the simulator says it is (atvremote.DefaultVendor and friends)
VENDOR, MODEL, NAME = "Sony", "BRAVIA 4K VH2", "BRAVIA 4K VH2"
FEATURES = 639  # PING KEY IME VOICE UNKNOWN_1 POWER VOLUME APP_LINK: a Google TV's
LONG_LINK = "https://www.youtube.com/watch?v=dQw4w9WgXcQ&list=" + "PL" + "x" * 160


class Transport:
    """A transport that keeps what's written, and answers getpeercert with a certificate."""

    def __init__(self, peer_der=b""):
        self.data = bytearray()
        self.peer_der = peer_der

    def write(self, b):
        self.data += b

    def is_closing(self):
        return False

    def close(self):
        pass

    def get_extra_info(self, name):
        der = self.peer_der

        class Ssl:
            @staticmethod
            def getpeercert(binary=False):
                return der
        return Ssl() if name == "ssl_object" else None


def frames(data):
    """The messages in what was written: each one's length (a varint), then it."""
    out, data = [], bytes(data)
    while data:
        n = shift = i = 0
        while True:
            b = data[i]
            n |= (b & 0x7F) << shift
            shift += 7
            i += 1
            if not b & 0x80:
                break
        out.append(data[i:i + n])
        data = data[i + n:]
    return out


def ser(msg):
    return msg.SerializeToString()


def outer():
    m = OuterMessage()
    m.protocol_version = 2
    m.status = OuterMessage.Status.STATUS_OK
    return m


def tv_messages():
    """What the simulator sends, built with the library's classes."""
    out = {}
    m = outer()
    m.pairing_request_ack.server_name = NAME
    out["tv-pairing-request-ack"] = ser(m)
    m = outer()
    enc = m.options.output_encodings.add()
    enc.type = Options.Encoding.ENCODING_TYPE_HEXADECIMAL
    enc.symbol_length = 6
    m.options.preferred_role = Options.RoleType.ROLE_TYPE_INPUT
    out["tv-options"] = ser(m)
    m = outer()
    m.configuration_ack.SetInParent()
    out["tv-configuration-ack"] = ser(m)
    m = outer()
    m.secret_ack.secret = bytes(range(32))
    out["tv-secret-ack"] = ser(m)
    m = OuterMessage()
    m.protocol_version = 2
    m.status = OuterMessage.Status.STATUS_BAD_SECRET
    out["tv-bad-secret"] = ser(m)

    m = RemoteMessage()
    m.remote_configure.code1 = FEATURES
    info = m.remote_configure.device_info
    info.model, info.vendor, info.unknown1, info.unknown2 = MODEL, VENDOR, 1, "1"
    info.package_name, info.app_version = "com.google.android.tv.remote.service", "5.2.473254133"
    out["tv-configure"] = ser(m)
    m = RemoteMessage()
    m.remote_set_active.active = FEATURES
    out["tv-set-active"] = ser(m)
    for on in (True, False):
        m = RemoteMessage()
        m.remote_start.started = on
        m.remote_start.SetInParent()
        out[f"tv-start-{'on' if on else 'standby'}"] = ser(m)
    m = RemoteMessage()
    m.remote_ime_key_inject.app_info.counter = 1
    m.remote_ime_key_inject.app_info.app_package = "com.google.android.tvlauncher"
    out["tv-ime-key-inject"] = ser(m)
    m = RemoteMessage()
    m.remote_ime_key_inject.app_info.counter = 2
    m.remote_ime_key_inject.app_info.app_package = "com.google.android.youtube.tv"
    m.remote_ime_key_inject.text_field_status.counter_field = 1
    out["tv-ime-key-inject-field"] = ser(m)
    m = RemoteMessage()
    m.remote_ime_show_request.remote_text_field_status.counter_field = 1
    out["tv-ime-show"] = ser(m)
    m = RemoteMessage()
    v = m.remote_set_volume_level
    v.volume_max, v.volume_level, v.volume_muted = 100, 25, False
    out["tv-volume"] = ser(m)
    m = RemoteMessage()
    v = m.remote_set_volume_level
    v.volume_max, v.volume_level, v.volume_muted = 100, 7, True
    out["tv-volume-muted"] = ser(m)
    m = RemoteMessage()
    m.remote_ping_request.val1 = 3
    out["tv-ping"] = ser(m)
    m = RemoteMessage()
    m.remote_error.value = True
    m.remote_error.message.remote_app_link_launch_request.app_link = "market://launch?id=com.example.nothing"
    out["tv-link-refused"] = ser(m)
    return out


async def client_messages():
    """What androidtvremote2 sends, from its own protocol classes."""
    loop = asyncio.get_running_loop()
    out = {}

    # Pairing: the request, then its answers to the TV's ack and options
    t = Transport()
    p = pairing.PairingProtocol(loop.create_future(), "Beam", "", loop)
    p.connection_made(t)
    started = asyncio.ensure_future(p.async_start_pairing())
    await asyncio.sleep(0)
    tv = tv_messages()
    for name in ("tv-pairing-request-ack", "tv-options", "tv-configuration-ack"):
        p.data_received(len(tv[name]).to_bytes(1, "big") + tv[name])
    await started
    sent = frames(t.data)
    out["client-pairing-request"], out["client-options"], out["client-configuration"] = sent

    # A message longer than 127 bytes, as it goes on the wire: a length of two varint bytes
    t = Transport()
    r = remote.RemoteProtocol(loop.create_future(), loop.create_future(), lambda _: None, lambda _: None,
                              lambda _: None, loop, True, False)
    r.connection_made(t)
    r.send_launch_app_command(LONG_LINK)
    r._cancel_idle_disconnect_task()
    framed = bytes(t.data)
    out["client-app-link-long"] = frames(framed)[0]
    return out, framed


async def remote_session():
    """The remote's messages again, named in the order they were sent."""
    loop = asyncio.get_running_loop()
    tv = tv_messages()
    t = Transport()
    r = remote.RemoteProtocol(loop.create_future(), loop.create_future(), lambda _: None, lambda _: None,
                              lambda _: None, loop, True, False)
    r.connection_made(t)
    for name in ("tv-configure", "tv-set-active", "tv-ping", "tv-ime-key-inject-field"):
        r.data_received(len(tv[name]).to_bytes(1, "big") + tv[name])
    r.send_key_command("POWER")
    r.send_key_command("KEYCODE_DPAD_UP", "SHORT")
    r.send_key_command("VOLUME_MUTE")
    r.send_launch_app_command("market://launch?id=com.netflix.ninja")
    r.send_launch_app_command("https://www.youtube.com/watch?v=dQw4w9WgXcQ")
    r.send_text("hello wörld")
    r._cancel_idle_disconnect_task()
    names = ["client-configure", "client-set-active", "client-ping-response", "client-key-power",
             "client-key-dpad-up", "client-key-volume-mute", "client-app-link-market", "client-app-link-youtube",
             "client-ime-batch-edit"]
    sent = frames(t.data)
    if len(sent) != len(names):
        raise SystemExit(f"the library sent {len(sent)} messages, not {len(names)}")
    return dict(zip(names, sent, strict=False))


# ---------- pairing secrets ----------

def cert_for(n, e):
    """A certificate for the public key (n, e), signed by a throwaway key: the library reads
    only the key from it."""
    pub = rsa.RSAPublicNumbers(e, n).public_key()
    signer = rsa.generate_private_key(public_exponent=65537, key_size=1024)
    name = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "vector")])
    import datetime
    now = datetime.datetime.now(datetime.UTC)
    return (x509.CertificateBuilder().subject_name(name).issuer_name(name).public_key(pub).serial_number(1)
            .not_valid_before(now).not_valid_after(now + datetime.timedelta(days=1)).sign(signer, hashes.SHA256()))


def code_for(cn, ce, sn, se, nonce):
    """The code a TV shows for nonce (as atvremote.pairingCode): the secret's first byte, then the nonce."""
    h = hashlib.sha256()
    for v in (cn, ce, sn, se):
        h.update(v.to_bytes((v.bit_length() + 7) // 8, "big"))
    h.update(nonce)
    return f"{h.digest()[0]:02X}{nonce.hex().upper()}"


async def library_secret(tmp, cn, ce, sn, se, code):
    """The secret androidtvremote2 sends for code, and the whole message it went in; (None,
    None) when it refuses the code."""
    loop = asyncio.get_running_loop()
    client_pem = tmp / "client.pem"
    client_pem.write_bytes(cert_for(cn, ce).public_bytes(serialization.Encoding.PEM))
    server_der = cert_for(sn, se).public_bytes(serialization.Encoding.DER)
    t = Transport(server_der)
    p = pairing.PairingProtocol(loop.create_future(), "Beam", str(client_pem), loop)
    p.connection_made(t)
    finish = asyncio.ensure_future(p.async_finish_pairing(code))
    try:
        await asyncio.wait_for(asyncio.shield(finish), 0.5)
    except InvalidAuth:
        return None, None
    except TimeoutError:
        pass   # it sent the secret and waits for the TV's ack
    finish.cancel()
    sent = frames(t.data)[0]
    m = OuterMessage()
    m.ParseFromString(sent)
    return m.secret.secret, sent


def keys(old):
    """Two key pairs' public numbers for each vector: the ones kept, else new ones."""
    if old:
        return [(int(v["client_n"], 16), v["client_e"], int(v["server_n"], 16), v["server_e"]) for v in old]
    out = []
    for e in (65537, 3):
        c = rsa.generate_private_key(public_exponent=e, key_size=2048).public_key().public_numbers()
        s = rsa.generate_private_key(public_exponent=65537, key_size=2048).public_key().public_numbers()
        out.append((c.n, c.e, s.n, s.e))
    return out


async def secrets(old):
    """The vectors, and the message the library sent for the first good code."""
    import tempfile
    vectors, message = [], None
    with tempfile.TemporaryDirectory() as d:
        for i, (cn, ce, sn, se) in enumerate(keys(old)):
            nonce = bytes([0x4A + i, 0x2F])
            good = code_for(cn, ce, sn, se, nonce)
            bad = f"{(int(good[:2], 16) + 1) % 256:02X}{good[2:]}"   # the first byte wrong
            for code in (good, good.lower(), bad):
                secret, sent = await library_secret(pathlib.Path(d), cn, ce, sn, se, code)
                message = message or sent
                vectors.append({"client_n": f"{cn:x}", "client_e": ce, "server_n": f"{sn:x}", "server_e": se,
                                "code": code, "secret": secret.hex() if secret else None})
    return vectors, message


def keycodes():
    return {name: number for name, number in RemoteKeyCode.items()}


async def make():
    files = {f"{k}.hex": v.hex() + "\n" for k, v in tv_messages().items()}
    pairing_msgs, framed = await client_messages()
    files.update({f"{k}.hex": v.hex() + "\n" for k, v in pairing_msgs.items()})
    files.update({f"{k}.hex": v.hex() + "\n" for k, v in (await remote_session()).items()})
    files["framed.hex"] = framed.hex() + "\n"
    old = HERE / "secrets.json"
    kept = json.loads(old.read_text())[::3] if old.exists() else None
    vectors, secret_message = await secrets(kept)
    files["secrets.json"] = json.dumps(vectors, indent=1) + "\n"
    files["client-secret.hex"] = secret_message.hex() + "\n"   # the secret of secrets.json's first vector
    files["keycodes.json"] = json.dumps(keycodes(), indent=0) + "\n"
    return files


def main():
    check = sys.argv[1:] == ["--check"]
    if sys.argv[1:] and not check:
        raise SystemExit("usage: make.py [--check]")
    files = asyncio.run(make())
    bad = []
    for name, text in sorted(files.items()):
        path = HERE / name
        if check:
            if not path.exists() or path.read_text() != text:
                bad.append(name)
        else:
            path.write_text(text)
    stale = sorted(p.name for p in HERE.iterdir() if p.suffix in (".hex", ".json") and p.name not in files)
    if check and (bad or stale):
        raise SystemExit(f"the golden bytes differ from androidtvremote2's: {', '.join(bad + stale)}")
    for name in stale:
        (HERE / name).unlink()
    print("checked" if check else "wrote", len(files), "files")


if __name__ == "__main__":
    main()
