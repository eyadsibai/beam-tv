# Speed and footprint, measured

Beam is one program, `beam`, written in Go. This page gives measured numbers, with the method,
so anyone can check them. A claim about Beam's speed belongs here first, with how it was measured.

## The program

Measured on 2026-12-22, at main `b560aa37`, built as the release builds it (`CGO_ENABLED=0 go
build -trimpath -ldflags='-s -w'`, Go 1.27, linux/amd64). The machine has an AMD Ryzen 9 8945HS.

| | |
|---|---|
| Size | 13.9 MB, one file |
| Linked | statically: no libraries, no Python, uv, jq or other runtime |
| Start-up, `beam version` | 5.5 ms median, 6.2 ms at the 90th percentile |
| Start-up, `beam --help` | 5.6 ms median, 6.5 ms at the 90th percentile |
| Start-up, `beam help all` | 5.6 ms median, 6.8 ms at the 90th percentile |
| Memory, `beam help all` | 14.4 MiB at most (the most it held at once) |

Each start-up time is the median of 200 runs, after 5 to warm up. Each run starts the program
afresh from a script, with an empty settings folder and nothing else in its environment. So these
numbers are the program's own cost to start, without a TV.

To measure it yourself:

```sh
cd core
CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /tmp/beam ./cmd/rimokon
ls -l /tmp/beam
ldd /tmp/beam                       # "not a dynamic executable"
mkdir -p /tmp/beam-home
for i in $(seq 200); do
  /usr/bin/env -i HOME=/tmp/beam-home PATH=/usr/bin /tmp/beam version >/dev/null
done                                # time this with your tool of choice, for example hyperfine
```

## Polling and a background service

What the Omarchy bar's polling costs, and what a background service would save, is measured
against the LG simulator in [daemon-185-measurements.md](design/daemon-185-measurements.md) (#185).

## Still to measure

These need the real TV, and aren't measured yet:

- **Time from command to TV:** how long `beam vol up` and `beam status` take, from the command to
  the TV acting. This would be measured on a real LG, on the same network, as the median of many
  runs.
- **The same, on 0.7.0:** that was the last release with the Python tools, for comparison.

They'll be added here with their method once measured.
