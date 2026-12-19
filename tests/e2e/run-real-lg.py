"""Run the directed LG hardware journeys with an explicitly staged Beam binary."""
import ipaddress
import os
import pathlib
import sys
import unittest


def main():
    if os.environ.get("BEAM_E2E_REAL") != "1" or os.environ.get("BEAM_E2E_WOL") != "1":
        raise SystemExit("set BEAM_E2E_REAL=1 and BEAM_E2E_WOL=1 for the LG hardware journeys")
    if os.environ.get("BEAM_E2E_SPEAKER") or os.environ.get("BEAM_E2E_NETNS"):
        raise SystemExit("the directed LG run requires no speaker or simulator namespace")
    try:
        address = ipaddress.ip_address(os.environ.get("BEAM_E2E_HOST", ""))
    except ValueError:
        raise SystemExit("set BEAM_E2E_HOST to the selected LG's literal address") from None
    if address.version != 4 or not pathlib.Path(os.environ.get("BEAM_E2E_BEAM", "")).is_absolute():
        raise SystemExit("set the selected LG's IPv4 address and an absolute BEAM_E2E_BEAM path")
    os.environ["BEAM_E2E_SKIP_DEVMODE"] = "1"
    import e2e
    import test_journeys

    # These journeys address the selected LG directly, including MAC-specific wake
    # and the renderer's unicast SSDP query when casting. A screenshot, a linked
    # speaker, a desktop change and the external Developer Mode and Lounge services
    # are outside this directed run.
    tests = (
        "test_volume_up_down_set", "test_mute_and_unmute", "test_sleep_timer_set_and_cancel",
        "test_apps_list_open_and_close", "test_inputs_list_switch_and_back", "test_key_presses",
        "test_remote_in_a_terminal", "test_notify", "test_device_first_t_beam_tv_and_use",
        "test_web_tvs_needs_the_token", "test_youtube_search_on_tv",
        "test_power_off_then_status_and_pipe_say_off", "test_power_on_with_wake_on_lan",
        "test_cast_a_file_and_stop", "test_cast_a_link_and_stop", "test_web_cast_with_the_token",
    )
    suite = unittest.TestSuite([test_journeys.RealTV("test_real_tv_mode")])
    suite.addTests(test_journeys.GoJourneys(name) for name in tests)
    try:
        result = unittest.TextTestRunner(verbosity=2, failfast=True).run(suite)
    finally:
        # An atexit exception alone would not change unittest's exit code.
        e2e.end_session()
    return 0 if result.wasSuccessful() else 1


if __name__ == "__main__":
    sys.exit(main())
