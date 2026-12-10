"""The Android TV emulator suite: real `androidtv` and `beam` against a Google TV emulator.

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


def pytest_collection_modifyitems(config, items):
    if os.environ.get("BEAM_EMULATOR") == "1":
        return
    skip = pytest.mark.skip(reason="needs the Android TV emulator: BEAM_EMULATOR=1 (see CONTRIBUTING.md)")
    for item in items:
        if "emulator" in item.keywords:
            item.add_marker(skip)
