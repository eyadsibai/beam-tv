#!/usr/bin/env -S uv run -q --script
# /// script
# requires-python = ">=3.11"
# dependencies = ["aiohttp>=3.9"]
# ///
"""lgtv_sim.py's LG TV with Moonlight sideloaded on it (com.limelight.webos), as the wireless
screen needs it: the same options and the same /_sim/ endpoints."""
import asyncio
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import lgtv_sim  # noqa: E402

lgtv_sim.LAUNCH_POINTS.append(("com.limelight.webos", "Moonlight"))
if __name__ == "__main__":
    try:
        asyncio.run(lgtv_sim.main())
    except KeyboardInterrupt:
        pass
