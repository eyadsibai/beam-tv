# Independent Cast simulator transcript

`cast.json` was recorded from the retired Cast simulator and compared with the native Go simulator in [#492](https://github.com/eyadsibai/beam-tv/pull/492), commit `f496365d`. Its SHA-256 is `12057d7840a85389a081d8e58fff5f3d82d12a3db7ecb4fbb84d1bbe24346f86`.

The archived simulator and its shared helpers are at revision `11153a29877467f0025b2d95cb5ff8399cb52972`, paths `tests/sim/cast_sim.py` (blob `de3f823e6769d10603ef31ed286a19f0613e639a`) and `tests/sim/simcommon.py` (blob `ee65b72d393ec80d697155a1e30875d78fe7f05b`). To reproduce the original capture, consult that source and the parity scenario and capture instructions in revision `f496365d`; use a separate checkout and a sealed simulator network. The current test replays the same scenario and compares the complete captured transcript. Its `-update` request is refused, so a Go behavior change cannot regenerate its own expected answers.

The independent CastMessage codec fixture `tests/sim/cast_frames.json` (SHA-256 `fc3e2e89c3fde8b7149c6537abbbc614997e0a37ae296afdf1724aa3c5371dd8`) was recorded with pychromecast. Its generator is archived at the same revision as `tests/sim/make_cast_frames.py` (blob `598d82ccc4ebe151a263f12c1f481f63223a5ee1`). The current native codec tests compare these bytes.
