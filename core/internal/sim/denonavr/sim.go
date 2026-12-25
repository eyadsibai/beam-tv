// Package denonavr simulates the Denon/Marantz receiver's IP Control line protocol.
package denonavr

import (
	"bufio"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

type State struct {
	Power       bool
	Volume      int // half steps on the wire scale: 160 = 0 dB, 0 = minimum
	Muted       bool
	Input, Mode string
	Calls       []string
	Dropped     int
}

type Options struct {
	Host    string
	Port    int
	Network bool // Host may be one of scripts/tv-emulator's
}

type Sim struct {
	listener net.Listener
	mu       sync.Mutex
	wg       sync.WaitGroup
	clients  map[net.Conn]bool
	closed   bool
	state    State
	last     time.Time
	woke     time.Time
	busy     bool
	replies  map[string]string
	delays   map[string]time.Duration
}

func Start(o Options) (*Sim, error) {
	if o.Host == "" {
		o.Host = "127.0.0.1"
	}
	if err := simkit.CheckHost(o.Host, o.Network); err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(o.Host, strconv.Itoa(o.Port)))
	if err != nil {
		return nil, err
	}
	s := &Sim{listener: listener, clients: make(map[net.Conn]bool), state: State{Power: true, Volume: 91, Input: "CD", Mode: "STEREO"}, replies: make(map[string]string), delays: make(map[string]time.Duration)}
	s.wg.Add(1)
	go s.serve()
	return s, nil
}

func (s *Sim) Host() string { return s.listener.Addr().(*net.TCPAddr).IP.String() }
func (s *Sim) Port() int    { return s.listener.Addr().(*net.TCPAddr).Port }

func (s *Sim) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state
	st.Calls = append([]string(nil), st.Calls...)
	return st
}

// Set starts a new scenario without retaining previous call history.
func (s *Sim) Set(st State) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st.Calls = nil
	s.state = st
}

// Reply overrides a command's reply, including unrelated status lines. Empty
// means drop the connection (without applying the command).
func (s *Sim) Reply(command, reply string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies[command] = reply
}

// Delay simulates slow processing before an AVR records a received command.
func (s *Sim) Delay(command string, delay time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delays[command] = delay
}

// Busy simulates a receiver whose sole IP Control connection is held elsewhere.
func (s *Sim) Busy(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy = on
}

func (s *Sim) Close() {
	s.mu.Lock()
	s.closed = true
	s.listener.Close()
	for c := range s.clients {
		c.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Sim) serve() {
	defer s.wg.Done()
	for {
		c, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.closed || s.busy || len(s.clients) != 0 {
			c.Close()
			s.mu.Unlock()
			continue
		}
		s.clients[c] = true
		s.wg.Add(1)
		s.mu.Unlock()
		go s.client(c)
	}
}

func (s *Sim) client(c net.Conn) {
	defer s.wg.Done()
	defer func() {
		c.Close()
		s.mu.Lock()
		delete(s.clients, c)
		s.mu.Unlock()
	}()
	r := bufio.NewReader(c)
	for {
		line, err := r.ReadSlice('\r')
		if err != nil {
			return
		}
		reply := s.command(strings.TrimSuffix(string(line), "\r"))
		if reply == "" {
			return
		}
		if _, err := fmt.Fprint(c, reply); err != nil {
			return
		}
	}
}

func (s *Sim) command(cmd string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if delay := s.delays[cmd]; delay > 0 {
		time.Sleep(delay)
	}
	st := &s.state
	st.Calls = append(st.Calls, cmd)
	now := time.Now()
	if now.Sub(s.last) < 50*time.Millisecond || now.Sub(s.woke) < time.Second {
		st.Dropped++
		return ""
	}
	s.last = now
	if override, ok := s.replies[cmd]; ok {
		return override
	}
	// Every reply is preceded by an unrelated asynchronous status event.
	reply := func(value string) string { return "Z2OFF\r" + value + "\r" }
	switch cmd {
	case "PW?":
	case "PWON":
		st.Power = true
		s.woke = now
	case "PWSTANDBY":
		st.Power = false
	case "MV?", "MVUP", "MVDOWN":
		if cmd == "MVUP" && st.Volume < 196 {
			st.Volume++
		}
		if cmd == "MVDOWN" && st.Volume > 0 {
			st.Volume--
		}
		return reply("MVMAX 98\rMV" + wireVolume(st.Volume))
	case "MU?", "MUON", "MUOFF":
		if cmd != "MU?" {
			st.Muted = cmd == "MUON"
		}
		if st.Muted {
			return reply("MUON")
		}
		return reply("MUOFF")
	case "SI?":
		return reply("SI" + st.Input)
	case "MS?":
		return reply("MS" + st.Mode)
	default:
		switch {
		case strings.HasPrefix(cmd, "MV"):
			v, err := strconv.Atoi(cmd[2:])
			if err != nil {
				return ""
			}
			if len(cmd) == 5 {
				v = v/10*2 + 1
			} else {
				v *= 2
			}
			st.Volume = v
			return reply("MV" + wireVolume(v))
		case strings.HasPrefix(cmd, "SI"):
			st.Input = cmd[2:]
			return reply(cmd)
		case strings.HasPrefix(cmd, "MS"):
			st.Mode = cmd[2:]
			return reply(cmd)
		default:
			return ""
		}
	}
	if st.Power {
		return reply("PWON")
	}
	return reply("PWSTANDBY")
}

func wireVolume(v int) string {
	if v%2 == 1 {
		return fmt.Sprintf("%02d5", v/2)
	}
	return fmt.Sprintf("%02d", v/2)
}
