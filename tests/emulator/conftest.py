"""pytest's side of the emulator tests: the `emulator` mark they carry (see livingroom.py)."""


def pytest_configure(config):
    config.addinivalue_line("markers", "emulator: runs Beam against scripts/tv-emulator's TVs (opt-in; "
                                       "skips outside its network)")
