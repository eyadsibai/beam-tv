//go:build linux

package emulatorscript

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTVEmulatorAllStartRollsBackOnlyNewDevices(t *testing.T) {
	f := tv(t)
	const stubs = `
        dev_alive() { [[ -e $DIR/alive.$1 ]]; }
        start() { case $1 in dlna) touch "$DIR/alive.dlna" ;; lg) die "couldn't build lg-sim" ;; esac; }
        stop() { rm -f "$DIR/alive.$1"; echo "stop $1" >> "$DIR/calls"; }
        ns_pid() { echo 1; }
        ns_stop() { echo ns_stop >> "$DIR/calls"; }
        own_dir
        start_all || echo "rc=$?"
    `
	r := f.source(stubs)
	contains(t, r.out, "rc=1")
	contains(t, r.err, "couldn't build lg-sim")
	contains(t, r.err, "stopped what this start began: dlna")
	calls := strings.Split(f.read(pathIn(f.state, "calls")), "\n")
	if len(calls) < 2 || !slices.Equal(calls[:2], []string{"stop dlna", "ns_stop"}) {
		t.Fatalf("rollback calls: %q", calls)
	}
	if err := os.Remove(pathIn(f.state, "calls")); err != nil {
		t.Fatal(err)
	}
	f.write(pathIn(f.state, "alive.dlna"), "", 0o600)
	r = f.source(stubs)
	contains(t, r.out, "rc=1")
	contains(t, r.out, "dlna: already running")
	f.absent(pathIn(f.state, "calls"))
}

func TestTVEmulatorNativeBuildBeforeNamespace(t *testing.T) {
	for _, tc := range []struct {
		kind, host, port string
		wol              bool
	}{
		{"lg", "192.0.2.20", "3001", true},
		{"samsung", "192.0.2.30", "8002", true},
		{"roku", "192.0.2.40", "8060", false},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			f := tv(t)
			f.env["TEST_KIND"] = tc.kind
			f.fake(pathIn(f.bin, "go"), `
                printf '%s\n' "$PWD" "$@" > "$RIMOKON_EMULATOR_DIR/build"
                while [ "$#" -gt 0 ]; do
                    if [ "$1" = -o ]; then
                        shift
                        printf '#!/bin/sh\nexit 0\n' > "$1"
                        chmod 755 "$1"
                        exit 0
                    fi
                    shift
                done
                exit 1
            `)
			f.fake(pathIn(f.bin, "uv"), "exit 91")
			f.fake(pathIn(f.bin, "nsenter"), tvRecordSelf+`
                printf '%s\n' "$@" > "$RIMOKON_EMULATOR_DIR/entered"
                exec sleep 60
            `)
			f.cleanStandIn()
			r := f.source(`
                own_dir
                rm -f "$DIR/entered"
                kind=$TEST_KIND
                dev_alive() { return 1; }
                ns_start() {
                    [[ -x "$DIR/$kind-sim" ]] || die "simulator wasn't built before namespace setup"
                }
                ns_pid() { echo 1; }
                net_of() { echo "net:[1]"; }
                record() { echo "$2" > "$1"; }
                wait_port() {
                    for _ in $(seq 50); do
                        [[ -s "$DIR/entered" ]] && break
                        sleep 0.05
                    done
                    printf '%s\n' "$@" > "$DIR/readiness"
                }
                cleanup() {
                    if [[ -f "$DIR/$kind.pid" ]]; then
                        pid=$(cat "$DIR/$kind.pid")
                        kill "$pid" 2>/dev/null || true
                        wait "$pid" 2>/dev/null || true
                    fi
                }
                trap cleanup EXIT
                start "$kind"
            `)
			r.success(t)
			build := tvLines(f.read(pathIn(f.state, "build")))
			if len(build) < 2 {
				t.Fatalf("incomplete build: %q", build)
			}
			exact(t, build[0], pathIn(f.root, "core"))
			exact(t, build[1], "build")
			if !slices.Contains(build, "./cmd/"+tc.kind+"-sim") {
				t.Fatalf("simulator build: %q", build)
			}
			installed := pathIn(f.state, tc.kind+"-sim")
			out := slices.Index(build, "-o")
			if out < 0 || out+1 == len(build) || build[out+1] == installed {
				t.Fatalf("build did not use a temporary destination: %q", build)
			}
			command := tvLines(f.read(pathIn(f.state, "entered")))
			argv := []string{installed, "--host", tc.host, "--join", "192.0.2.1"}
			if tc.wol {
				argv = append(argv, "--wol")
			}
			divider := slices.Index(command, "--")
			if divider < 0 || !slices.Equal(command[divider+1:], argv) {
				t.Fatalf("namespace command %q, want %q", command, argv)
			}
			exact(t, f.read(pathIn(f.state, "readiness")), strings.Join([]string{tc.host, tc.port, tc.kind}, "\n")+"\n")
			tvNoTemporaryBuild(t, f, tc.kind)
		})
	}
}

func tvLines(text string) []string { return strings.Split(strings.TrimSuffix(text, "\n"), "\n") }

func tvNoTemporaryBuild(t *testing.T, f *tvFixture, kind string) {
	t.Helper()
	paths, err := filepath.Glob(pathIn(f.state, "."+kind+"-sim.*"))
	if err != nil || len(paths) != 0 {
		t.Fatalf("temporary build directories: %v, %v", paths, err)
	}
}

func TestTVEmulatorBuildFailurePreservesInstalledBinary(t *testing.T) {
	f := tv(t)
	previous := pathIn(f.state, "samsung-sim")
	f.write(previous, "old binary", 0o700)
	f.fake(pathIn(f.bin, "go"), `
        while [ "$#" -gt 0 ]; do
            if [ "$1" = -o ]; then shift; echo partial > "$1"; exit 2; fi
            shift
        done
        exit 3
    `)
	f.fake(pathIn(f.bin, "uv"), "exit 91")
	r := f.source(`
        dev_alive() { return 1; }
        ns_start() { touch "$DIR/started"; }
        own_dir
        start samsung
    `)
	r.failure(t)
	contains(t, r.err, "couldn't build samsung-sim")
	exact(t, f.read(previous), "old binary")
	f.absent(pathIn(f.state, "started"))
	tvNoTemporaryBuild(t, f, "samsung")
}

func TestTVEmulatorWaitPortUsesNamespaceWithoutPython(t *testing.T) {
	f := tv(t)
	r := f.source(`
        inside() { printf '%s\n' "$@"; }
        wait_port 192.0.2.30 8002 samsung
    `)
	r.success(t)
	exact(t, r.out, "timeout\n0.5\nbash\n-c\nexec 3<>\"/dev/tcp/$1/$2\"\nbash\n192.0.2.30\n8002\n")
}

func TestTVEmulatorUnrecordableDeviceIsStopped(t *testing.T) {
	f := tv(t)
	f.fake(pathIn(f.bin, "nsenter"), tvRecordSelf+`exec sleep 60`)
	f.cleanStandIn()
	r := f.source(`
        simulator_bin() { echo "$DIR/$1-sim"; }
        ns_start() { :; }
        ns_pid() { echo 1; }
        net_of() { echo "net:[1]"; }
        record() { sleep 0.5; return 1; }
        own_dir
        start lg
    `)
	r.failure(t)
	contains(t, r.err, "couldn't start lg or record its pid")
	fields := strings.Fields(f.read(pathIn(f.dir, "stand-in.pid")))
	if len(fields) != 2 {
		t.Fatalf("invalid stand-in record: %q", fields)
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil || pid <= 1 {
		t.Fatalf("invalid device pid: %q", fields[0])
	}
	for range 50 {
		if _, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); os.IsNotExist(err) {
			f.absent(pathIn(f.state, "lg.pid"))
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the device was left running")
}

func TestTVEmulatorNamespaceWaitsForHolderExec(t *testing.T) {
	f := tv(t)
	// Ready precedes exec just as in the real namespace launcher, but the
	// stand-in creates no namespace or interfaces.
	f.fake(pathIn(f.bin, "unshare"), tvRecordSelf+"echo ready\nsleep 0.5\nexec sleep infinity\n")
	f.fake(pathIn(f.bin, "ip"), "exit 97")
	f.fake(pathIn(f.bin, "nsenter"), "exit 97")
	f.cleanStandIn()
	r := f.source(`
        net_of() { if [[ $1 == self ]]; then echo "net:[self]"; else echo "net:[other]"; fi; }
        ns_start
        cat "$DIR/ns.pid"
    `)
	r.success(t)
	fields := strings.Fields(r.out)
	if len(fields) != 3 {
		t.Fatalf("invalid namespace record: %q", r.out)
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil || pid <= 1 {
		t.Fatalf("invalid holder pid: %q", fields[0])
	}
	exact(t, f.read(fmt.Sprintf("/proc/%d/cmdline", pid)), "sleep\x00infinity\x00")
}
