//go:build linux

// An opt-in Linux measurement harness. The regular tests check its cache and
// percentile calculations; long measurements only run when requested.
package daemonmeasure

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func TestMain(m *testing.M) { contract.Main(m, contract.Programs{brokerName: runBroker}) }

const pollInterval = 5 * time.Second

type result struct {
	Trial                      int       `json:"trial"`
	KeyCount                   int       `json:"key_count"`
	KeySamplesMS               []float64 `json:"key_samples_ms"`
	Registrations              int       `json:"registrations"`
	ChildSwitches              int64     `json:"child_switches"`
	PersistentSwitches         int64     `json:"persistent_switches"`
	RSSSamples                 int64     `json:"rss_samples"`
	Scenario                   string    `json:"scenario"`
	Mode                       string    `json:"mode"`
	KeyMedianMS                float64   `json:"key_median_ms"`
	KeyP95MS                   float64   `json:"key_p95_ms"`
	IdleSeconds                float64   `json:"idle_seconds"`
	StatusRequests             int       `json:"status_requests"`
	ShortReads                 int       `json:"short_reads"`
	RegistrationsPerMinute     float64   `json:"registrations_per_minute"`
	VoluntarySwitchesPerMinute float64   `json:"voluntary_switches_per_minute"`
	MeanRSSMiB                 float64   `json:"mean_rss_mib"`
	PeakRSSMiB                 float64   `json:"peak_rss_mib"`
	RecoveryMS                 float64   `json:"recovery_ms"`
}

type workload struct {
	t                 *testing.T
	h                 *contract.Home
	sim               *lg.Sim
	mode              string
	both              bool
	controller, watch *contract.Process
	casterPID         int
}

func newWorkload(t *testing.T, mode string, both bool) *workload {
	t.Helper()
	host := contract.Loopback(t, lg.Ports...)
	tv, err := lg.Start(lg.Options{Host: host})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tv.Close(); err != nil {
			t.Error(err)
		}
	})
	h := contract.New(t).With("MEASURE_TV="+host, "DLNA_PORT=0")
	h.ConfigTOML("default = 'room'\n[tv.room]\nkind = 'lg'\nhost = " + contract.TOMLString(host) + "\n")
	h.Install(brokerName)
	// Pair once before any timed observation.
	p := h.Beam("vol")
	if p.Code != 0 {
		t.Fatal("fixture pairing failed")
	}
	w := &workload{t: t, h: h, sim: tv, mode: mode, both: both}
	if both {
		w.watch = h.Program("cast", "watch")
		h.Until("cast watcher to emit a snapshot", func() bool { return strings.Contains(w.watch.Out(), "\"state\"") })
		w.casterPID = peerPID(t, h.Path("run/cast/control.sock"))
		t.Cleanup(func() {
			if !w.watch.Ended() {
				w.watch.Signal(syscall.SIGTERM)
				w.watch.Wait()
			}
			if r := h.Run("cast", "quit"); r.Code != 0 {
				t.Error("cast fixture shutdown failed")
			}
		})
	}
	w.startController()
	t.Cleanup(w.stopController)
	return w
}

func peerPID(t *testing.T, path string) int {
	t.Helper()
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal("could not reach cast watcher fixture", err)
	}
	defer c.Close()
	raw, err := c.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var cred *syscall.Ucred
	var peerErr error
	if err := raw.Control(func(fd uintptr) {
		cred, peerErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		t.Fatal(err)
	}
	if peerErr != nil || cred == nil || cred.Pid <= 0 {
		t.Fatal("unknown cast fixture peer")
	}
	return int(cred.Pid)
}

func (w *workload) startController() {
	switch {
	case w.mode == "service":
		w.controller = w.h.Program(brokerName)
		// Listen starts after the device session is established. Do not
		// pre-populate the cached status before the measured first poll.
		w.h.Until("prototype listener", func() bool {
			st, err := os.Stat(w.h.Path("run", brokerSocket))
			return err == nil && st.Mode()&os.ModeSocket != 0
		})
	case w.both:
		w.controller = w.h.Start("tv", "pipe")
		w.h.Until("remote pipe readiness", func() bool { return strings.Contains(w.controller.Out(), "\"ready\": true") })
	}
}
func (w *workload) stopController() {
	if w.controller != nil && !w.controller.Ended() {
		w.controller.Signal(syscall.SIGTERM)
		w.controller.Wait()
	}
	w.controller = nil
}

func (w *workload) persistent() []int {
	var pids []int
	if w.controller != nil {
		pids = append(pids, w.controller.PID())
	}
	if w.watch != nil {
		pids = append(pids, w.watch.PID(), w.casterPID)
	}
	return pids
}

func (w *workload) status(meter *rssMeter, reads *int) error {
	if w.mode == "service" {
		_, err := brokerRequest(w.h.Path("run", brokerSocket), "status")
		return err
	}
	fetch := func() (json.RawMessage, error) {
		(*reads)++
		p := w.h.Start("status", "--json")
		if meter != nil {
			meter.add(p.PID())
			defer meter.remove(p.PID())
		}
		p.CloseInput()
		r := p.Wait()
		if r.Code != 0 || !json.Valid([]byte(r.Out)) {
			return nil, fmt.Errorf("fixture status failed")
		}
		return json.RawMessage(r.Out), nil
	}
	if w.mode == "coalesced" {
		_, err := cachedRead(w.h.Path("run", "status-measure.json"), time.Now, fetch)
		return err
	}
	_, err := fetch()
	return err
}

// Observe the simulator in-process, without a control HTTP request adding a
// connection or wake-up to the measured interval.
func (w *workload) key(began time.Time) time.Duration {
	before := w.sim.State()
	// A bar middle click sends mute/unmute via the CLI; the remote sends UP
	// through its pipe. Use the same device effect for each alternative.
	request := "key"
	wantMuted := !before.Muted
	if !w.both {
		request = "mute"
		if !wantMuted {
			request = "unmute"
		}
	}
	var action *contract.Process
	var done chan error
	switch {
	case w.mode == "service":
		done = make(chan error, 1)
		go func() { _, err := brokerRequest(w.h.Path("run", brokerSocket), request); done <- err }()
	case w.both:
		w.controller.Write("key UP\n")
	default:
		action = w.h.Start(request)
		action.CloseInput()
	}
	received := func(state lg.State) bool {
		if w.both {
			return len(state.Keys) != len(before.Keys)
		}
		return state.Muted == wantMuted
	}
	deadline := time.Now().Add(15 * time.Second)
	for !received(w.sim.State()) {
		if time.Now().After(deadline) {
			w.t.Fatal("fixture never received the action")
		}
		time.Sleep(time.Millisecond)
	}
	elapsed := time.Since(began)
	if action != nil && action.Wait().Code != 0 {
		w.t.Fatal("direct action failed")
	}
	if done != nil {
		if err := <-done; err != nil {
			w.t.Fatal(err)
		}
	}
	state := w.sim.State()
	if w.both {
		if len(state.Keys) != len(before.Keys)+1 || state.Keys[len(before.Keys)] != "UP" {
			w.t.Fatal("unexpected simulated key effects")
		}
	} else if state.Muted != wantMuted || len(state.Keys) != len(before.Keys) {
		w.t.Fatal("unexpected simulated mute effects")
	}
	return elapsed
}

func (w *workload) idle(duration time.Duration, r *result) {
	var pids = w.persistent()
	var switchesBefore int64
	for _, pid := range pids {
		switchesBefore += switches(pid)
	}
	childBefore, err := childSwitches()
	if err != nil {
		w.t.Fatal(err)
	}
	registrations := w.sim.State().Registrations
	meter := startMeter(pids)
	defer func() { r.MeanRSSMiB, r.PeakRSSMiB, r.RSSSamples = meter.end() }()
	began := time.Now()
	// The view refresh timers start one second apart (best-case sharing). The bar
	// always asks every 5 seconds; the second polling service is active with
	// both windows open, consistent with the approved design's workload.
	next := []time.Time{began}
	if w.both {
		next = append(next, began.Add(time.Second))
	}
	until := began.Add(duration)
	for {
		idx := 0
		for i := range next {
			if next[i].Before(next[idx]) {
				idx = i
			}
		}
		if !next[idx].Before(until) {
			break
		}
		time.Sleep(time.Until(next[idx]))
		if time.Now().After(until) {
			break
		}
		if err := w.status(meter, &r.ShortReads); err != nil {
			w.t.Fatal(err)
		}
		r.StatusRequests++
		next[idx] = next[idx].Add(pollInterval)
	}
	time.Sleep(time.Until(until))
	r.IdleSeconds = time.Since(began).Seconds()
	childAfter, err := childSwitches()
	if err != nil {
		w.t.Fatal(err)
	}
	var switchesAfter int64
	for _, pid := range pids {
		switchesAfter += switches(pid)
	}
	for _, pid := range pids {
		if _, err := os.Stat("/proc/" + strconv.Itoa(pid)); err != nil {
			w.t.Fatal("a persistent fixture process stopped during idle")
		}
	}
	r.Registrations = w.sim.State().Registrations - registrations
	r.ChildSwitches = childAfter - childBefore
	r.PersistentSwitches = max(0, switchesAfter-switchesBefore)
	r.RegistrationsPerMinute = float64(r.Registrations) * 60 / r.IdleSeconds
	r.VoluntarySwitchesPerMinute = float64(r.ChildSwitches+r.PersistentSwitches) * 60 / r.IdleSeconds
}

func (w *workload) measure(duration time.Duration, samples int) result {
	r := result{Mode: w.mode, Scenario: "bar"}
	if w.both {
		r.Scenario = "both-windows"
	}
	w.idle(duration, &r)
	var keys []time.Duration
	for range samples {
		time.Sleep(50 * time.Millisecond) // separate the trials; no burst typing
		keys = append(keys, w.key(time.Now()))
	}
	r.KeyCount = len(keys)
	for _, key := range keys {
		r.KeySamplesMS = append(r.KeySamplesMS, milliseconds(key))
	}
	r.KeyMedianMS = milliseconds(percentile(keys, .5))
	r.KeyP95MS = milliseconds(percentile(keys, .95))
	// A clean controller restart; the existing cast service/watcher stays open.
	// With the direct bar alone there is no resident control process to stop.
	w.stopController()
	if w.mode == "coalesced" {
		if err := os.Remove(w.h.Path("run", "status-measure.json")); err != nil && !os.IsNotExist(err) {
			w.t.Fatal(err)
		}
	}
	started := time.Now()
	w.startController()
	reads := 0
	if err := w.status(nil, &reads); err != nil {
		w.t.Fatal(err)
	}
	r.RecoveryMS = milliseconds(w.key(started))
	return r
}

func settings(t *testing.T) (time.Duration, int, int) {
	t.Helper()
	seconds, samples, repeats := 20, 40, 3
	for name, target := range map[string]*int{"RIMOKON_MEASURE_IDLE_SECONDS": &seconds, "RIMOKON_MEASURE_KEYS": &samples, "RIMOKON_MEASURE_REPEATS": &repeats} {
		if value := os.Getenv(name); value != "" {
			parsed, err := strconv.Atoi(value)
			if err != nil || parsed < 1 || parsed > 600 {
				t.Fatalf("invalid %s", name)
			}
			*target = parsed
		}
	}
	return time.Duration(seconds) * time.Second, samples, repeats
}

func TestDaemonMeasurement(t *testing.T) {
	if os.Getenv("RIMOKON_DAEMON_MEASURE") != "1" {
		t.Skip("opt-in daemon measurements")
	}
	if !measurementNetwork() {
		t.Fatal("measurement requires sealed loopback")
	}
	duration, samples, repeats := settings(t)
	cases := []struct {
		mode string
		both bool
	}{
		{"today", false}, {"coalesced", true}, {"service", false},
		{"today", true}, {"coalesced", false}, {"service", true},
	}
	for trial := range repeats {
		// Rotate the interleaved case order to vary start-time and load bias.
		for i := range cases {
			tc := cases[(i+trial)%len(cases)]
			scenario := "bar"
			if tc.both {
				scenario = "both-windows"
			}
			t.Run(fmt.Sprintf("trial-%d/%s/%s", trial+1, scenario, tc.mode), func(t *testing.T) {
				w := newWorkload(t, tc.mode, tc.both)
				r := w.measure(duration, samples)
				r.Trial = trial + 1
				data, err := json.Marshal(r)
				if err != nil {
					t.Fatal(err)
				}
				fmt.Println("DAEMON_MEASURE", string(data))
			})
		}
	}
}
