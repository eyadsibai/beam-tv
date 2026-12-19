//go:build linux || darwin

package desktop

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Every candidate's four ports can appear in screen pairing diagnostics. None
// may contain the PIN digits, which the privacy witness looks for anywhere.
func TestSunshine_PortsNeverContainThePIN(t *testing.T) {
	bases := sunshineBases()
	if len(bases) == 0 {
		t.Fatal("no candidate ports for Sunshine")
	}
	for _, base := range bases {
		for _, off := range SunshineOffsets {
			port := base + off
			if strings.Contains(strconv.Itoa(port), PIN) {
				t.Errorf("candidate %d has port %d containing the fixture PIN", base, port)
			}
		}
	}
}

// The Python harness gives other tests ports from 20000 to 32767 (harness.free_port), and a
// system gives connections out 32768 and up (Linux; 49152 on macOS): a port of Sunshine's in
// either may be another's before beam screen on checks it. On CI a test alongside took one:
// "port 29177, which Sunshine needs, is in use by another program" (#384).
func TestSunshine_PortsNoOtherTestIsGiven(t *testing.T) {
	for range 50 {
		base := sunshinePorts(t)
		for _, off := range SunshineOffsets {
			if port := base + off; port >= 20000 {
				t.Fatalf("port %d (of %d) is in a range other tests are given", port, base)
			}
		}
	}
}

// Stand-ins at the same time, in this test run or another, never share a port: each one's
// four are free when beam screen on checks them.
func TestSunshine_StandInsNeverShareAPort(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the locks are Linux's (and the wireless screen)")
	}
	var (
		mu     sync.Mutex
		whose  = map[int]int{} // port: the stand-in's
		shared []string
		all    sync.WaitGroup
	)
	for i := range 100 { // each held until the test ends
		all.Add(1)
		go func() {
			defer all.Done()
			base := sunshinePorts(t)
			mu.Lock()
			defer mu.Unlock()
			for _, off := range SunshineOffsets {
				if other, ok := whose[base+off]; ok {
					shared = append(shared, fmt.Sprintf("%d (stand-ins %d and %d)", base+off, other, i))
				}
				whose[base+off] = i
			}
		}()
	}
	all.Wait()
	if len(shared) > 0 {
		t.Errorf("ports shared: %v", shared)
	}
}
