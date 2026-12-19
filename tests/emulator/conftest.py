"""The Android TV emulator suite: real `beam` commands against a Google TV emulator
(the same standalone binary the contracts test).
(The tests of scripts/tv-emulator's TVs share this folder; they run with unittest, see
livingroom.py, and carry the `tv_emulator` mark.)

Opt in with BEAM_EMULATOR=1, with the emulator started first:

    scripts/android-tv-emulator start --headless
    BEAM_EMULATOR=1 uvx --with pytest pytest -v tests/emulator
    scripts/android-tv-emulator stop

Every command runs with a scratch config whose only TV is the emulator at 127.0.0.1, so
nothing here can reach a TV on the network.
"""
import os

import pytest


def pytest_configure(config):
    config.addinivalue_line("markers", "emulator: needs the Android TV emulator (BEAM_EMULATOR=1)")
    config.addinivalue_line("markers", "tv_emulator: runs Beam against scripts/tv-emulator's TVs (opt-in; "
                                       "skips outside its network, see livingroom.py)")


def pytest_collection_modifyitems(config, items):
    if os.environ.get("BEAM_EMULATOR") == "1":
        return
    skip = pytest.mark.skip(reason="needs the Android TV emulator: BEAM_EMULATOR=1 (see CONTRIBUTING.md)")
    for item in items:
        if "emulator" in item.keywords:
            item.add_marker(skip)
