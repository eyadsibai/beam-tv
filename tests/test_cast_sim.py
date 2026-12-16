"""The Cast simulator's hand-written CastMessage codec (tests/sim/cast_sim.py) against frames
pychromecast's own protobuf encoder made (tests/sim/cast_frames.json, by
tests/sim/make_cast_frames.py): two independent encoders must agree byte for byte. Beam's Go
castv2 client is held to the same frames. The simulator itself is exercised by the Cast
contract tests (core/internal/contract/chromecast and tests/contract/test_cast_pipe.py)."""
import json
import os
import pathlib
import random
import struct
import sys
import unittest

os.environ["BEAM_NO_DISCOVERY"] = "1"  # nothing here, or run from here, looks for devices on the LAN

SIM_DIR = pathlib.Path(__file__).resolve().parent / "sim"
sys.path.insert(0, str(SIM_DIR))
import cast_sim  # noqa: E402

FRAMES = json.loads((SIM_DIR / "cast_frames.json").read_text())


def message(fields):
    """A golden frame's fields as cast_sim's dicts have them."""
    out = dict(fields)
    if "binary" in out:
        out["binary"] = bytes.fromhex(out["binary"])
    return out


class GoldenFrames(unittest.TestCase):
    def test_there_are_frames(self):
        names = {f["name"] for f in FRAMES}
        for need in ("connect", "ping", "receiver_status", "load", "binary", "long_payload", "huge_payload"):
            self.assertIn(need, names)

    def test_encode_matches_pychromecast(self):
        for f in FRAMES:
            with self.subTest(frame=f["name"]):
                self.assertEqual(cast_sim.frame(message(f["message"])).hex(), f["frame"])

    def test_decode_reads_pychromecast(self):
        for f in FRAMES:
            with self.subTest(frame=f["name"]):
                raw = bytes.fromhex(f["frame"])
                (size,) = struct.unpack(">I", raw[:4])
                self.assertEqual(size, len(raw) - 4)
                self.assertEqual(cast_sim.decode(raw[4:]), message(f["message"]))

    def test_the_lengths_take_one_two_and_three_bytes(self):
        sizes = {f["name"]: len(f["message"].get("payload", "").encode()) for f in FRAMES}
        self.assertLess(sizes["ping"], 128)
        self.assertTrue(128 <= sizes["long_payload"] < 16384)
        self.assertTrue(16384 <= sizes["huge_payload"] < cast_sim.MAX_FRAME)


class Codec(unittest.TestCase):
    def test_round_trip(self):
        rnd = random.Random(101)
        for _ in range(300):
            msg = {"version": 0, "source": f"sender-{rnd.randrange(1000)}", "dest": rnd.choice(["receiver-0", "web-7"]),
                   "namespace": "urn:x-cast:com.google.cast." + rnd.choice(["receiver", "media", "tp.heartbeat"]),
                   "payload_type": 0,
                   "payload": "".join(rnd.choice("abé—{}\"") for _ in range(rnd.randrange(0, 3000)))}
            self.assertEqual(cast_sim.decode(cast_sim.encode(msg)), msg)

    def test_truncated(self):
        body = bytes.fromhex(FRAMES[0]["frame"])[4:]
        for cut in (1, 5, len(body) // 2, len(body) - 1):
            with self.subTest(cut=cut), self.assertRaises(ValueError):
                cast_sim.decode(body[:cut])

    def test_a_required_field_missing(self):
        body = cast_sim.encode({"source": "s", "dest": "d", "namespace": "n", "payload": "{}"})
        self.assertEqual(body[:2], b"\x08\x00")
        with self.assertRaisesRegex(ValueError, "no version"):
            cast_sim.decode(body[2:])

    def test_a_field_of_the_wrong_kind(self):
        with self.assertRaises(ValueError):
            cast_sim.decode(b"\x10\x05")   # source_id as a varint

    def test_fixed_width_fields(self):
        body = cast_sim.encode({"source": "s", "dest": "d", "namespace": "n", "payload": "{}"})
        # Unknown fixed64 (field 9) and fixed32 (field 10) fields are skipped whole...
        self.assertEqual(cast_sim.decode(body + b"\x49" + bytes(8) + b"\x55" + bytes(4))["payload"], "{}")
        # ...and one cut short is an error, not a short read
        for tail in (b"\x49" + bytes(7), b"\x55" + bytes(3), b"\x49", b"\x55"):
            with self.subTest(tail=tail), self.assertRaisesRegex(ValueError, "truncated"):
                cast_sim.decode(body + tail)

    def test_unknown_fields_are_skipped(self):
        body = cast_sim.encode({"source": "s", "dest": "d", "namespace": "n", "payload": "{}"})
        self.assertEqual(cast_sim.decode(body + b"\x40\x01" + b"\x4a\x02hi"),
                         {"version": 0, "source": "s", "dest": "d", "namespace": "n", "payload_type": 0, "payload": "{}"})


if __name__ == "__main__":
    unittest.main()
