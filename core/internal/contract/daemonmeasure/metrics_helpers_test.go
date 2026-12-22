//go:build linux

package daemonmeasure

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const snapshotTTL = 2 * time.Second

type snapshot struct {
	At   time.Time
	Data json.RawMessage
}

// cachedRead is the short-lived file alternative, with the same lock for all
// readers. A failed or abandoned fetch is never considered fresh.
func cachedRead(path string, now func() time.Time, fetch func() (json.RawMessage, error)) (json.RawMessage, error) {
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return nil, err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	if data, err := os.ReadFile(path); err == nil {
		var saved snapshot
		if json.Unmarshal(data, &saved) == nil && json.Valid(saved.Data) {
			age := now().Sub(saved.At)
			if age >= 0 && age < snapshotTTL {
				return saved.Data, nil
			}
		}
	}
	data, err := fetch()
	if err != nil {
		return nil, err
	}
	saved, err := json.Marshal(snapshot{At: now(), Data: data})
	if err != nil {
		return nil, err
	}
	// Readers hold the lock too; an incomplete write is treated as a cache miss.
	if err := os.WriteFile(path, saved, 0600); err != nil {
		return nil, err
	}
	return data, nil
}

// Nearest-rank percentiles (including median) are reported in milliseconds.
func percentile(values []time.Duration, fraction float64) time.Duration {
	ordered := slices.Clone(values)
	slices.Sort(ordered)
	return ordered[max(0, int(math.Ceil(float64(len(ordered))*fraction))-1)]
}

func milliseconds(t time.Duration) float64 { return float64(t) / float64(time.Millisecond) }

// procNumber reads a Linux status field without retaining any process arguments.
func procNumber(path, name string) (int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(data)) {
		if v, ok := strings.CutPrefix(line, name+":"); ok {
			fields := strings.Fields(v)
			if len(fields) > 0 {
				return strconv.ParseInt(fields[0], 10, 64)
			}
		}
	}
	return 0, fmt.Errorf("process status lacks %s", name)
}

func switches(pid int) int64 {
	base := filepath.Join("/proc", strconv.Itoa(pid), "task")
	threads, _ := os.ReadDir(base)
	var total int64
	for _, thread := range threads {
		n, _ := procNumber(filepath.Join(base, thread.Name(), "status"), "voluntary_ctxt_switches")
		total += n
	}
	return total
}

func childSwitches() (int64, error) {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_CHILDREN, &usage); err != nil {
		return 0, err
	}
	return usage.Nvcsw, nil
}

// Sample only Beam and prototype processes; the harness and simulator share a
// parent Go process and are deliberately excluded.
type rssMeter struct {
	mu                 sync.Mutex
	pids               map[int]bool
	sum, peak, samples int64
	stop, done         chan struct{}
}

func startMeter(pids []int) *rssMeter {
	m := &rssMeter{pids: map[int]bool{}, stop: make(chan struct{}), done: make(chan struct{})}
	for _, pid := range pids {
		m.pids[pid] = true
	}
	go func() {
		defer close(m.done)
		t := time.NewTicker(10 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-m.stop:
				return
			case <-t.C:
				m.sample()
			}
		}
	}()
	return m
}

func (m *rssMeter) add(pid int)    { m.mu.Lock(); m.pids[pid] = true; m.mu.Unlock() }
func (m *rssMeter) remove(pid int) { m.mu.Lock(); delete(m.pids, pid); m.mu.Unlock() }
func (m *rssMeter) sample() {
	m.mu.Lock()
	defer m.mu.Unlock()
	var rss int64
	for pid := range m.pids {
		n, _ := procNumber(filepath.Join("/proc", strconv.Itoa(pid), "status"), "VmRSS")
		rss += n
	}
	m.sum += rss
	m.samples++
	m.peak = max(m.peak, rss)
}

func (m *rssMeter) end() (mean, peak float64, samples int64) {
	close(m.stop)
	<-m.done
	return float64(m.sum) / float64(max(m.samples, 1)) / 1024, float64(m.peak) / 1024, m.samples
}
