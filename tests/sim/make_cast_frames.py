#!/usr/bin/env -S uv run -q --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["pychromecast>=14,<15"]
# ///
"""Writes tests/sim/cast_frames.json: CastMessage frames made by pychromecast's own protobuf
encoder (cast_channel_pb2, the generated code from Google's cast_channel.proto), for the
hand-written encoders to be held to: tests/sim/cast_sim.py's (tests/test_cast_sim.py) and
Beam's Go castv2 client's. Two independent encoders must agree byte for byte.

Run once, when a frame is added: uv run --script tests/sim/make_cast_frames.py
"""
import json
import pathlib
import struct

from pychromecast.generated.cast_channel_pb2 import CastMessage

OUT = pathlib.Path(__file__).resolve().parent / "cast_frames.json"
NS = "urn:x-cast:com.google.cast."
CONNECT = {"type": "CONNECT", "origin": {}, "userAgent": "PyChromecast",
           "senderInfo": {"sdkType": 2, "version": "15.605.1.3", "browserVersion": "44.0.2403.30", "platform": 4,
                          "systemVersion": "Macintosh; Intel Mac OS X10_10_3", "connectionType": 1}}
RECEIVER_STATUS = {"type": "RECEIVER_STATUS", "requestId": 1, "status": {
    "applications": [{"appId": "CC1AD845", "displayName": "Default Media Receiver",
                      "namespaces": [{"name": NS + "media"}], "sessionId": "sim-session-1",
                      "statusText": "Default Media Receiver", "transportId": "web-1"}],
    "volume": {"controlType": "attenuation", "level": 0.3, "muted": False, "stepInterval": 0.05}}}
LOAD = {"media": {"contentId": "http://192.0.2.5:8080/media/a.mp4", "streamType": "BUFFERED",
                  "contentType": "video/mp4", "metadata": {"title": "Ünïcödé — a film", "metadataType": 0},
                  "tracks": [{"trackId": 1, "trackContentId": "http://192.0.2.5:8080/subs.vtt", "language": "en",
                              "subtype": "SUBTITLES", "type": "TEXT", "trackContentType": "text/vtt",
                              "name": "en - 1 Subtitle"}]},
        "type": "LOAD", "currentTime": 30.0, "autoplay": True, "customData": {}, "activeTrackIds": [1],
        "requestId": 7, "sessionId": "sim-session-1"}

# name, source, destination, namespace, payload (a dict is JSON as pychromecast writes it), or bytes
FRAMES = [
    ("connect", "sender-0", "receiver-0", NS + "tp.connection", CONNECT),
    ("ping", "sender-0", "receiver-0", NS + "tp.heartbeat", {"type": "PING"}),
    ("pong", "receiver-0", "sender-0", NS + "tp.heartbeat", {"type": "PONG"}),
    ("get_status", "sender-0", "receiver-0", NS + "receiver", {"type": "GET_STATUS", "requestId": 1}),
    ("launch", "sender-0", "receiver-0", NS + "receiver", {"type": "LAUNCH", "appId": "233637DE", "requestId": 2}),
    ("set_volume", "sender-0", "receiver-0", NS + "receiver",
     {"type": "SET_VOLUME", "volume": {"level": 0.35}, "requestId": 3}),
    ("receiver_status", "receiver-0", "sender-0", NS + "receiver", RECEIVER_STATUS),
    ("load", "sender-0", "web-1", NS + "media", LOAD),
    ("mdx", "sender-0", "web-2", "urn:x-cast:com.google.youtube.mdx", {"type": "getMdxSessionStatus", "requestId": 9}),
    ("empty_payload", "sender-0", "receiver-0", NS + "receiver", ""),
    ("binary", "sender-0", "receiver-0", NS + "tp.deviceauth", b"\x00\x01\xfe\xff"),
    # 300 bytes and 16 KiB of payload: a two-byte and a three-byte varint length
    ("long_payload", "receiver-0", "sender-0", NS + "receiver",
     {"type": "RECEIVER_STATUS", "requestId": 4, "pad": "x" * 260}),
    ("huge_payload", "receiver-0", "sender-0", NS + "receiver",
     {"type": "RECEIVER_STATUS", "requestId": 5, "pad": "y" * 16400}),
]


def main():
    out = []
    for name, source, dest, namespace, payload in FRAMES:
        msg = CastMessage()
        msg.protocol_version = msg.CASTV2_1_0
        msg.source_id, msg.destination_id, msg.namespace = source, dest, namespace
        fields = {"version": 0, "source": source, "dest": dest, "namespace": namespace}
        if isinstance(payload, bytes):
            msg.payload_type = CastMessage.BINARY
            msg.payload_binary = payload
            fields.update(payload_type=1, binary=payload.hex())
        else:
            text = payload if isinstance(payload, str) else json.dumps(payload, ensure_ascii=False)
            msg.payload_type = CastMessage.STRING
            msg.payload_utf8 = text
            fields.update(payload_type=0, payload=text)
        body = msg.SerializeToString()
        # The frame as it goes on the wire: a 4-byte big-endian length, then the message
        out.append({"name": name, "message": fields, "frame": (struct.pack(">I", len(body)) + body).hex()})
    OUT.write_text(json.dumps(out, indent=1, ensure_ascii=False) + "\n")
    print(f"wrote {len(out)} frames to {OUT}")


if __name__ == "__main__":
    main()
