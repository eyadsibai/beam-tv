# AirPlay audio feasibility study (#38)

**Proposed, not approved**

The local try/report phase of [#38](https://github.com/eyadsibai/rimokon/issues/38) leaves product integration for a later design decision. Test date 2026-12-22. The receiver and senders ran on the same Linux computer, with a synthetic sound captured to a file inside sealed network namespaces. No real speaker, television, microphone, sound card, account, or home-network discovery was used.

## Results

| Sender and receiver | Session | Result |
|---|---|---|
| pyatv 0.18.0 → Shairport Sync 5.9 classic | AirPlay 1 RAOP, NTP-style timing, PCM at 44.1 kHz, 16 bit, stereo | Playback passed. Sender exit 0 in 5.855 s, 970,184 bytes captured, 39 full 100 ms windows with the expected tone. |
| Same, with a configured test-only receiver password | AirPlay 1 digest challenge | Incorrect password reached the receiver, which returned 401. Exit 1, zero PCM. Correct password exit 0 in 6.211 s, 969,804 bytes captured with the expected tone. |
| pyatv 0.18.0 → Shairport Sync 5.9 AirPlay 2, NQPTP 1.2.9 | Transient HAP, AirPlay 2 realtime, NTP timing | The dependency resolver selected srptools 2.0.0 and transient pairing raised a constructor `TypeError`. After pinning srptools 1.0.1, pairing reached the encrypted RTSP stream. The receiver refused `SETUP` with HTTP 400 and explicitly reported that it cannot handle NTP streams. Exit 1, zero PCM. |
| Music Assistant airplay-cli v0.5.31 → Shairport Sync 5.9 AirPlay 2, NQPTP 1.2.9 | Native transient HAP, PTP timing, buffered ALAC (type 103), 44.1 kHz, 16 bit, stereo | Playback passed. Native session and stream setup, clock-ready, START, EOF and STOP acknowledgements. Exit 0, 746,704 bytes of decoded receiver PCM with the expected tone. |

The actual classic receiver output was 242,546 stereo frames (5.500 s including leading/trailing silence). A four-second, 997 Hz sine wave was supplied. A spectral check of the captured PCM found 39 full 100 ms windows with at least 90% of signal energy at 997 Hz and matching stereo channels. Observed minimum tone-energy ratio was 0.998. The successful password case gave 39 windows and a minimum ratio of 0.999. Capture contains padding. Sender wall time, receiver buffering and audible timing on real hardware are separate measurements. The AirPlay 2 capture was 186,676 frames (4.233 s), with 39 full tone windows and minimum tone-energy ratio 0.999. Its full sender procedure took 10.401 s including connection, clock readiness, start and teardown. The receiver explicitly reported incoming ALAC decoding. An independent repeat of the PTP procedure also exited 0 (10.410 s, 750,496 PCM bytes, 187,624 frames, 39 full tone windows and minimum energy ratio 0.998). A silent four-second file and a four-second 881 Hz tone each gave zero qualifying windows and a failed check. The first three captures passed again. The stdout backend proves decoded sample output. Synchronization at a loudspeaker remains unmeasured.

## What this means for Rimokon

- Audio and video URL playback need separate protocol routes. RAOP transmits audio with RTSP session control and timed RTP packets. AirPlay URL playback asks a receiver to fetch a media URL. [AirPlay protocols](https://pyatv.dev/documentation/protocols/)
- AirPlay 1 audio works in the independent receiver test. The receiver detected uncompressed PCM from this sender. The AirPlay 2 test proved buffered ALAC decoding at the same rate and bit depth. Classic ALAC, AAC, other sample rates, and receiver volume response remain separate tests. `ignore_volume_control` was set for waveform comparison.
- AirPlay 2 compatibility depends on its timing mode as well as pairing, encryption and codec. pyatv's current realtime stream setup specifies NTP. Shairport Sync 5.9 accepts PTP for AirPlay 2. The independent PTP-capable sender succeeded through actual receiver decoding. A successful transient handshake alone is insufficient evidence of playback. [pyatv v0.18.0 AirPlay 2 stream setup](https://github.com/postlund/pyatv/blob/v0.18.0/pyatv/protocols/raop/protocols/airplayv2.py), [Shairport Sync NTP limitation](https://github.com/mikebrady/shairport-sync/issues/1738)
- The tested classic password is a synthetic receiver password, distinct from a four-digit TV pairing PIN or persistent HomeKit pair-verify. Pairing on a real AirPlay receiver needs separate verification. The external pyatv client is a study tool only. It introduced a dependency compatibility problem in the scratch environment. Its `srptools>=0.2.0` requirement needs a compatible pin if used for future experiments. [pyatv 0.18.0](https://github.com/postlund/pyatv/tree/v0.18.0)
- AirPlay 2 PTP needs an additional timing service and access to privileged UDP ports 319 and 320 in the tested receiver implementation. The lab obtained those ports using a newly created rootless network namespace. A PTP sender also binds those ports. Running both endpoints in a single network namespace produced a UDP 319 collision and NTP fallback, which the receiver refused. Isolating each endpoint in its own private namespace with a virtual link removed the collision. An ordinary Rimokon process cannot assume those privileges or alter the host's network permissions. [NQPTP](https://github.com/mikebrady/nqptp/tree/ab8fb67483411640fd7f1e193889482f2421c37c)
- Music Assistant's current C airplay-cli supports both protocol families and PTP/NTP timing. It is a useful independent reference. Its GPL-3.0 license, platform binaries, privileged timing ports and credential-bearing `--auth` argument need separate review before any product adoption. The local transient session required no stored credentials. A future Rimokon integration needs a private credential channel and a deliberate pairing lifecycle. [airplay-cli v0.5.31 source](https://github.com/music-assistant/airplay-cli/tree/4ac72b24eda698b0e4bf65c2e3ee66d59f05967e)
- The receiver here is audio-only. `play_url` on LG, Samsung, Roku or Apple TV remains untested. UxPlay supports receiver-side mirroring and some YouTube HLS reception. That does not establish general-purpose video URL playback or a Linux mirroring sender. Rimokon's existing Sunshine/Moonlight screen path remains relevant. [UxPlay](https://github.com/FDH2/UxPlay)

## Reproduce the local test

All commands are a study recipe. Keep source, builds, receiver output, fixtures and any third-party client environment under a private scratch directory such as `$HOME/.cache/rimokon-scratch/airplay-38`. `ns.sh` must seal all receiver and client runs, with scratch HOME and XDG directories, RIMOKON_NO_DISCOVERY=1, nice 19 and at most four CPUs. Verify the test network contains only loopback before starting the receiver. The later PTP test creates two additional private namespaces and connects them only to each other using a virtual link. The scripts use explicit fixture endpoints. Do not use an address from the real Rimokon configuration. After preparing the tools below, save the classic receiver block as `$scratch/run.sh`. Launch it from its own worktree using a local isolation wrapper. Set `NS_WRAPPER` to its absolute path. Set the real home out of scope inside the script before starting the fixture, and unset ambient PulseAudio, PipeWire and D-Bus addresses.

```bash
NS_DIR=/path/to/rimokon-worktree nice -n19 taskset -c 0-3 \
  bash "$NS_WRAPPER" bash "$scratch/run.sh" "$scratch"
```

### Tool inputs

| Input | Pin | SHA-256 of fetched artifact |
|---|---|---|
| Shairport Sync source | [5.9 / 43e5463](https://github.com/mikebrady/shairport-sync/tree/43e54632377e80e9486aa09a9cadcc057bf50c3e) | `0953f210e3e848a920ca5702a534df766574471c3112b3851f7ccb98d6d5f93d` for the commit tarball |
| libconfig source | [v1.8.3](https://github.com/hyperrealm/libconfig/tree/v1.8.3) | `683f723d647befcdb36e1a4a61a83ae8c89dc7959ca872a7407b6c8152104162` for the tag tarball |
| NQPTP source | [1.2.9 / ab8fb67](https://github.com/mikebrady/nqptp/tree/ab8fb67483411640fd7f1e193889482f2421c37c) | `3e90e2ea1f52f5c1559a5a46b2cdadb46ac6532a08a34f8cd7e77aa39f6a90c7` for the commit tarball |
| Music Assistant sender binary | [v0.5.31 release](https://github.com/music-assistant/airplay-cli/releases/tag/v0.5.31), linux-x86_64 | `e1a53d34232f58e9f564bfcbba5280c6d44c3a8882505978f088adfac4bf64ce`, verified against release SHA256SUMS |
| pyatv scratch client | [0.18.0](https://github.com/postlund/pyatv/tree/v0.18.0), srptools 1.0.1, CPython 3.12 | Resolved in an isolated virtual environment from PyPI |

The libconfig dependency was missing locally. Build it into the scratch prefix with CMake, with examples, C++ and tests disabled, and set `PKG_CONFIG_PATH` and `LD_LIBRARY_PATH` to that prefix. No system packages or services need to be installed by this experiment. The other build dependencies used available local FFmpeg, OpenSSL, Avahi, libplist, libsodium, libgcrypt, popt and autotools.

Build separate receiver trees from the pinned Shairport source. Its `metadata` mDNS backend publishes the advertised service as metadata only, allowing explicit connections without even running mDNS in the private test network. Compile the stdout backend and leave audio-device backends disabled. A local metadata FIFO receives the service capabilities.

```bash
# Build the missing library only into the scratch prefix.
cmake -S "$scratch/libconfig" -B "$scratch/libconfig-build" \
  -DBUILD_EXAMPLES=OFF -DBUILD_TESTS=OFF -DBUILD_CXX=OFF \
  -DCMAKE_INSTALL_PREFIX="$scratch/libprefix"
cmake --build "$scratch/libconfig-build" -j4
cmake --install "$scratch/libconfig-build"
export PKG_CONFIG_PATH="$scratch/libprefix/lib/pkgconfig:$scratch/libprefix/lib64/pkgconfig"
export LD_LIBRARY_PATH="$scratch/libprefix/lib:$scratch/libprefix/lib64"

# In the classic receiver source tree inside the sealed build
# PKG_CONFIG_PATH and LD_LIBRARY_PATH point at the scratch libconfig prefix.
autoreconf -fi
./configure --prefix="$scratch/classic-prefix" --with-ssl=openssl \
  --with-stdout --with-ffmpeg --with-metadata --with-metadata-pipe \
  --without-configfiles
make -j4

# In the separate AirPlay 2 receiver source tree
autoreconf -fi
./configure --prefix="$scratch/ap2-prefix" --with-airplay-2 \
  --with-ssl=openssl --with-stdout --with-avahi --with-metadata \
  --with-metadata-pipe --without-mrp-relay --without-configfiles
make -j4

# In the NQPTP source tree
autoreconf -fi
./configure --prefix="$scratch/nqptp-prefix"
make -j4
```

Use the receiver and NQPTP binaries directly from their build trees. AirPlay 2 Shairport and NQPTP both reported shared memory interface version 11. Build logs and hashes can be retained under scratch. In the pyatv test-only virtual environment, pin `pyatv==0.18.0` and `srptools==1.0.1`. Rimokon itself remains independent of Python.

### Audio input and receiver output

Save this complete classic receiver and sender script as `$scratch/run.sh`.
The prepared scratch directory contains the classic build in `shairport-sync/`,
the virtual environment in `client/` and the `libprefix/` build above.
Run it with the isolation wrapper shown earlier. Check the printed capture
path with the waveform program below. No microphone or audio device is used.

```bash
# run.sh — pass the absolute scratch path as argument 1.
set -euo pipefail
umask 077
scratch=$1
[[ $scratch = /* && $(ip -o link show | awk -F': ' '{print $2}') = lo ]]
unset PULSE_SERVER PIPEWIRE_REMOTE DBUS_SESSION_BUS_ADDRESS DBUS_SYSTEM_BUS_ADDRESS
export RIMOKON_NO_DISCOVERY=1
export LD_LIBRARY_PATH="$scratch/libprefix/lib:$scratch/libprefix/lib64"
run=$(mktemp -d "$scratch/classic.XXXXXXXX")
export HOME="$run/home" XDG_CONFIG_HOME="$run/config" XDG_CACHE_HOME="$run/cache"
export XDG_STATE_HOME="$run/state" XDG_DATA_HOME="$run/data" XDG_RUNTIME_DIR="$run/run"
mkdir -p "$HOME" "$XDG_CONFIG_HOME" "$XDG_CACHE_HOME" "$XDG_STATE_HOME" \
  "$XDG_DATA_HOME" "$XDG_RUNTIME_DIR"
ffmpeg -nostdin -hide_banner -loglevel error -y -f lavfi \
  -i 'sine=frequency=997:sample_rate=44100:duration=4' \
  -ac 2 -c:a pcm_s16le "$scratch/tone.wav"
cat > "$run/receiver.conf" <<CONFIG
general = { name = "Rimokon lab"; output_backend = "stdout";
  mdns_backend = "metadata"; address = "127.0.0.1"; port = 5000;
  ignore_volume_control = "yes"; };
stdout = { output_rate = 44100; output_format = "S16_LE"; output_channels = 2; };
metadata = { enabled = "yes"; pipe_name = "$run/meta.fifo"; };
CONFIG
mkfifo -m 600 "$run/meta.fifo"
cat "$run/meta.fifo" > "$run/metadata.xml" &
reader=$!
"$scratch/shairport-sync/shairport-sync" -c "$run/receiver.conf" \
  > "$run/capture.pcm" 2> "$run/receiver.log" &
receiver=$!
cleanup() {
  kill "$receiver" "$reader" 2>/dev/null || true
  wait "$receiver" "$reader" 2>/dev/null || true
}
trap cleanup EXIT
trap 'exit 1' INT TERM
listening() { ss -H -ltn 'sport = :5000' | grep -Fq '127.0.0.1:5000'; }
for ((i=0; i<200; i++)); do
  listening && break
  kill -0 "$receiver"
  sleep 0.1
done
listening
timeout 30 "$scratch/client/bin/atvremote" --manual --id rimokon-local \
  --name Rimokon-lab --address 127.0.0.1 --port 5000 --protocol raop \
  --service-properties ':cn=0,1:et=0,1:sr=44100:ss=16:ch=2:tp=UDP:pw=false' \
  "stream_file=$scratch/tone.wav" > "$run/sender.log" 2>&1
sleep 1
printf 'Check the captured PCM at %s\n' "$run/capture.pcm"
```

For the password case, restart the receiver with a synthetic password in its private config, change `pw=false` to `pw=true`, and provide a wrong test-only password and then the correct test-only password using pyatv's `--raop-password`. Check that the first command yields a receiver 401, nonzero exit and zero output bytes before the second one can run. Real credentials must use private storage rather than argv or logs in a future Rimokon implementation.

For AirPlay 2, the test invokes a further rootless user, network, mount and IPC namespace from **inside** `ns.sh` with `unshare --user --map-root-user --net --mount --ipc --fork`. Verify it contains only `lo`, bring `lo` up, mount fresh tmpfs at `/dev/shm` and verify it is empty before running the local NQPTP. This avoids its host shared memory interface and allows privileged ports in the namespace that this unprivileged test owns. Start NQPTP and confirm UDP 319 and 320 are bound locally. The additional namespace has no route to the real network. The AirPlay 2 receiver specifies `service_type = "airplay2"`, `port = 7000`, a unique `nqptp_shared_memory_interface_name`, and its own scratch PCM and metadata files. Wait for startup, then extract the `ft=` feature mask from its `_raop._tcp` service metadata. Use the same explicit sender command with port 7000 and a service-properties prefix `:ft=<advertised mask>:`. The mask from this run was `0x405C4A00,0x5C340`. With pyatv, the observed receiver log identifies NTP timing and initial `SETUP` refusal.

### Independent AirPlay 2 sender

The single-namespace PTP attempt was a useful negative control. The sender selected native AirPlay 2 with PTP and buffered audio, but its attempt to bind UDP 319 collided with the receiver's NQPTP. It fell back to NTP and received the same HTTP 400. Do not infer a protocol limitation from two servers competing for the same local port.

For the successful run, start a second network namespace from inside the rootless sealed namespace just described. Create a veth pair `ap-s` and `ap-r` in the private sender namespace, move `ap-r` to the receiver's namespace, and bring up both ends. Assign only the reserved test addresses `192.0.2.1/30` and `192.0.2.2/30` to those two ends. Check each `ip -o link show` contains only its own loopback and its own veth. Check both `ip route show default` outputs are empty. The entire test network consists of two virtual endpoints on this machine, with neither connected to a physical interface. Shared memory remains on the isolated tmpfs established before splitting the network namespaces. The receiver script starts NQPTP and Shairport with `address = "192.0.2.2"`, then signals readiness via a scratch file after its explicit TCP listener is available. The sender uses `--if 192.0.2.1` and the exact receiver address. Both scripts clean up their own children and the namespace exits remove the virtual link. The sender-side network setup is equivalent to the following commands, executed **inside the extra rootless namespace** after the receiver child has entered its separate network namespace. `receiver_pid` refers to that test-owned child. The receiver waits for its veth before assigning its address.

```bash
# Sender namespace: both interfaces created here are test-owned.
ip link add ap-s type veth peer name ap-r
ip link set ap-r netns "$receiver_pid"
ip addr add 192.0.2.1/30 dev ap-s
ip link set ap-s up
test -z "$(ip route show default)"

# Receiver namespace, in its own child script.
ip link set lo up
ip addr add 192.0.2.2/30 dev ap-r
ip link set ap-r up
test -z "$(ip route show default)"
```

Use the official airplay-cli release binary only after verifying its digest above and checking `--check` prints the pinned version. Feed it the same synthetic tone as raw PCM (not a desktop recording). Extract both the advertised feature mask (`ft`) and model (`am`) from the owned receiver's `_raop._tcp` metadata. The model is relevant to clock readiness. In the negative attempt with the mask alone, native PTP session and stream setup succeeded but the sender reported a stalled clock and the test stopped before sending audio. NQPTP passively follows clock broadcasts, and the sender recognizes this behavior specifically for `ShairportSync`. Supplying the actual advertised model (rather than inventing a clock-ready delay) selected that readiness rule on the successful run.

Run the next block in a separate Bash script so its exit trap only owns the
sender. Use a fresh scratch directory with no existing command FIFO. Pass
`scratch`, `features` and `model` through the environment from the isolated
sender namespace. The receiver supervisor owns and reaps the receiver, its
metadata reader and NQPTP after the script exits, including on failure.

```bash
# In the private sender namespace after receiver readiness.
set -euo pipefail
ffmpeg -nostdin -hide_banner -loglevel error -y -i "$scratch/tone.wav" \
  -f s16le "$scratch/tone.raw"
log="$scratch/ptp-sender.log"
fifo="$scratch/ptp-command.fifo"
[[ ! -e $fifo && ! -L $fifo ]]
timeout 45 "$scratch/cliairplay" --protocol airplay2 --ap2-native --timing ptp \
  --volume 100 --if 192.0.2.1 --port 7000 --name 'Rimokon lab AP2' \
  --txt "features=$features" --am "$model" --cmdpipe "$fifo" 192.0.2.2 \
  < "$scratch/tone.raw" > "$log" 2>&1 &
sender=$!
trap 'kill "$sender" 2>/dev/null || true; wait "$sender" 2>/dev/null || true' EXIT
await_status() {
  for ((i=0; i<150; i++)); do
    grep -q "$1" "$log" && return 0
    kill -0 "$sender" || return 1
    sleep 0.1
  done
  return 1
}
await_status '\[STATUS\] connected'
await_status '\[STATUS\] audio buffered_ms='
await_status 'clock_ready.*state=ready'
[[ -p $fifo ]]
timeout 2 bash -c 'printf "START_UNIX_MS=0\nACTION=START\n" > "$1"' bash "$fifo"
await_status '\[STATUS\] started'
await_status '\[STATUS\] eof'
sleep 2
timeout 2 bash -c 'printf "ACTION=STOP\n" > "$1"' bash "$fifo"
wait "$sender"
trap - EXIT
grep -Fq '[STATUS] stopped' "$log"
```

In this experiment clock readiness was projected about 800 ms after connect, with zero probe exchanges as expected for Shairport Sync. Write `START_UNIX_MS=0` and `ACTION=START` to the command FIFO. Wait for the acknowledged start and EOF, allow the final buffered audio to drain, then send `ACTION=STOP` and verify it exits 0 with `[STATUS] stopped`. Check the receiver's independently captured PCM as below. Do not assume that every receiver behaves like this passive PTP implementation or that the projected clock readiness proves acoustic synchronization. [Sender command protocol and readiness behavior](https://github.com/music-assistant/airplay-cli/blob/4ac72b24eda698b0e4bf65c2e3ee66d59f05967e/README.md)

### Waveform check

Receiver output is headerless little-endian signed 16-bit PCM, stereo, 44.1 kHz. Divide the captured samples into 4,410-frame windows. For the left channel in each window, compute sum of squared sample amplitudes and the squared magnitude of the Fourier projection onto 997 Hz. Use `2 * (real² + imag²) / (4410 * energy)` as the tone-energy ratio. Count a window if RMS is over 100 integer units, that ratio is over 0.90 and RMS of left-minus-right is below 20. Require at least 35 windows (3.5 s). Count and compare sample frames to validate the decoded content. The complete four-second tone can straddle window boundaries.

The standalone Go check below runs within the seal against the captured PCM path. It only reads a file. Save it in scratch as `pcmcheck.go`. Run `go run pcmcheck.go capture.pcm` with `GOTOOLCHAIN=local` and `GOPROXY=off`.

```go
package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
)

func main() {
	if len(os.Args) != 2 {
		panic("usage: pcmcheck <raw s16le stereo 44100 PCM>")
	}
	b, err := os.ReadFile(os.Args[1])
	if err != nil {
		panic(err)
	}
	if len(b)%4 != 0 {
		panic("partial stereo frame")
	}
	const rate = 44100
	const block = rate / 10
	frames := len(b) / 4
	first, tone := -1, 0
	maxRMS, minRatio := 0., 1.
	for i := 0; i+block <= frames; i += block {
		var sum, real, imag, diff float64
		for n := 0; n < block; n++ {
			x := float64(int16(binary.LittleEndian.Uint16(b[(i+n)*4:])))
			y := float64(int16(binary.LittleEndian.Uint16(b[(i+n)*4+2:])))
			phase := 2 * math.Pi * 997 * float64(n) / rate
			real += x * math.Cos(phase)
			imag += x * math.Sin(phase)
			sum += x * x
			diff += (x - y) * (x - y)
		}
		rms := math.Sqrt(sum / block)
		if rms > maxRMS {
			maxRMS = rms
		}
		ratio := 2 * (real*real + imag*imag) / (block * sum)
		if rms > 100 && ratio > .9 && math.Sqrt(diff/block) < 20 {
			if first < 0 {
				first = i / block
			}
			tone++
			if ratio < minRatio {
				minRatio = ratio
			}
		}
	}
	fmt.Printf("frames=%d duration=%.3fs tone_windows=%d first_tone=%.1fs max_rms=%.1f min_tone_energy_ratio=%.3f\n", frames, float64(frames)/rate, tone, float64(first)/10, maxRMS, minRatio)
	if tone < 35 {
		os.Exit(1)
	}
}
```

## Next phase

1. Confirm hardware support by explicitly selected receiver and advertised capabilities. Capture a protocol refusal separately from an accepted session with silence. mDNS `_raop._tcp` and `_airplay._tcp` provide different service properties and dynamic ports, so do not assume device kind from the brand or port alone. Avoid automatic discovery or wake as a side effect of other commands.
2. Verify classic and AirPlay 2 audio independently on real LG and Samsung models with the lead. Check network access settings, fresh pairing and saved pairing, refusal after changed identity, audible output, stop, volume, and latency. Add a deterministic native Go simulator and contract coverage before implementing any product path. Keep a shared timing abstraction only if multiple devices actually need it.
3. Evaluate `play_url` separately with a synthetic video hosted by a test-owned server and a real explicitly authorized receiver. Prove the fetch, actual displayed content, position, pause, seek, and teardown. The server must remain scoped to the target and protect any media URL credentials. Record hardware/model and firmware compatibility before adding a caster route.
4. Preserve the Go-only Rimokon runtime. If a native sender needs external encoders or a PTP service, dependencies and privileges require separate design approval. The receiver's timing and authentication support determine whether a route is feasible. Hardware compatibility requires that separate evidence even though both software receiver paths now have verified audio output. Coordinate HAP and AirPlay transport with the native Apple TV design in [#14](https://github.com/eyadsibai/rimokon/issues/14). Companion remote control and app commands are distinct from the shared audio transport.
