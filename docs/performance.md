# Rimokon v0.13.0 speed and footprint

These measurements use the [published v0.13.0 Linux amd64 executable](https://github.com/eyadsibai/rimokon/releases/tag/v0.13.0).
It is 15,265,952 bytes (14.56 MiB), statically linked and stripped. Its build
metadata reports Go 1.27.5, `CGO_ENABLED=0` and revision `f8c76777`. Optional
external programs for specific commands are separate from this file.

## Starting the CLI

On 23 December 2026, on an AMD Ryzen 9 8945HS running Linux 7.3.10-4-omarchy,
each command started 205 fresh processes. The first five warmed the filesystem
cache. These are the nearest-rank median and 90th percentile of the other
200 calls, and the largest resident set of any of those children. Each timing
includes starting the process and waiting for it to exit. Output went to the
null device. Background work on this shared computer can affect the results.

| Command | Median | 90th percentile | Peak RSS |
| --- | ---: | ---: | ---: |
| `rimokon version` | 6.249 ms | 7.942 ms | 15.68 MiB |
| `rimokon --help` | 5.935 ms | 7.236 ms | 15.74 MiB |
| `rimokon help all` | 5.836 ms | 6.847 ms | 15.74 MiB |

### Repeat on Linux

Download `rimokon-linux-amd64` and `SHA256SUMS` from the release into a new
scratch directory. Check the hash before executing the binary. The executable
uses its invocation name to select a command.

```sh
grep "  rimokon-linux-amd64$" SHA256SUMS | sha256sum --check - || exit 1
cp rimokon-linux-amd64 rimokon
chmod 700 rimokon
stat -c %s rimokon
file rimokon
go version -m rimokon
```

Save this timing program as `startup.go` in that directory. Run it inside a
private network namespace with only loopback, an empty scratch HOME and
fresh XDG directories. The original run used CPUs 0–2 and nice 19.

```go
package main

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"syscall"
	"time"
)

func main() {
	for _, args := range [][]string{{"version"}, {"--help"}, {"help", "all"}} {
		var ms []float64
		var peak int64
		for i := -5; i < 200; i++ {
			c := exec.Command(os.Args[1], args...)
			c.Env = []string{"PATH=/usr/bin:/bin", "RIMOKON_NO_DISCOVERY=1"}
			for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR",
				"XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
				c.Env = append(c.Env, name+"="+os.Getenv(name))
			}
			start := time.Now()
			if err := c.Run(); err != nil {
				panic(err)
			}
			elapsed := float64(time.Since(start)) / 1e6
			if i >= 0 {
				ms = append(ms, elapsed)
				peak = max(peak, c.ProcessState.SysUsage().(*syscall.Rusage).Maxrss)
			}
		}
		sort.Float64s(ms)
		fmt.Printf("%v median=%.3f p90=%.3f peak=%.3f MiB\n", args, ms[99], ms[179], float64(peak)/1024)
	}
}
```

```sh
nice -n19 taskset -c 0-2 go run startup.go "$PWD/rimokon"
```

## Device commands and polling

[The service study](design/daemon-185-measurements.md) compares polling, a
short-lived shared status file and a test-only process using the LG simulator.
It measures time to a simulated device effect separately from CLI startup.
It also reports connection churn, scheduler activity, memory and recovery.

## What remains unmeasured

A directed hardware run would be needed to time `rimokon vol up` and
`rimokon status` over Wi-Fi on a real TV. There is no comparison with
the pre-Go v0.7.0 release here.
