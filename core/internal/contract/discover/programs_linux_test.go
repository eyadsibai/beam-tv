package discover

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The suite's Programs: what runs in a lab beside beam, or around it.

// neighbour is another program on this computer: it holds UDP ports, sharing them, while
// some searches run, and prints what those found and who sent something to each port. It
// takes the ports before the searches start ("before"), once the first has the casting port
// ("after"), or holds the casting port over TCP, as beam cast does while it serves a video
// ("casting"). Its arguments: when, the ports (JSON), how many searches, and their command.
func neighbour(args []string) int {
	when, beams := args[0], 0
	var ports []int
	if err := json.Unmarshal([]byte(args[1]), &ports); err != nil {
		return fail(err)
	}
	beams, _ = strconv.Atoi(args[2])
	argv := args[3:]
	if when == "casting" {
		cast, err := net.Listen("tcp4", ":8765")
		if err != nil {
			return fail(err)
		}
		defer cast.Close()
	}
	var socks map[int]int
	if when == "before" {
		var err error
		if socks, err = take(ports); err != nil {
			return failTaking(err)
		}
	}
	outs := make([]*bytes.Buffer, beams)
	ended := make([]chan struct{}, beams)
	codes := make([]int, beams)
	for i := range beams {
		cmd := exec.Command(argv[0], argv[1:]...)
		outs[i], ended[i] = &bytes.Buffer{}, make(chan struct{})
		cmd.Stdout, cmd.Stderr = outs[i], os.Stderr
		if err := cmd.Start(); err != nil {
			return fail(err)
		}
		go func() {
			if err := cmd.Wait(); err != nil {
				codes[i] = -1
				if exit, ok := err.(*exec.ExitError); ok {
					codes[i] = exit.ExitCode()
				}
			}
			close(ended[i])
		}()
	}
	for when == "after" {
		udp, _ := os.ReadFile("/proc/net/udp")
		if strings.Contains(string(udp), ":223D ") { // 8765
			break
		}
		select {
		case <-ended[0]:
			return fail(fmt.Errorf("the search never had the port"))
		case <-time.After(5 * time.Millisecond):
		}
	}
	// A search binds the casting port before it lets others share it (claim, in shared/discover):
	// in between, the port is taken, so it's tried again until the search's own end (#436)
	for socks == nil {
		var err error
		if socks, err = take(ports); err == nil {
			break
		}
		if when != "after" || !errors.Is(err, syscall.EADDRINUSE) {
			return failTaking(err)
		}
		select {
		case <-ended[0]:
			return failTaking(fmt.Errorf("%w, until the search ended without sharing it", err))
		case <-time.After(5 * time.Millisecond):
		}
	}
	var got struct {
		Found  []json.RawMessage   `json:"found"`
		Sent   map[string][]string `json:"sent"`
		Failed map[int]int         `json:"failed,omitempty"`
	}
	for i := range beams {
		<-ended[i]
		out := bytes.TrimSpace(outs[i].Bytes())
		if codes[i] != 0 {
			if len(out) != 0 {
				return fail(fmt.Errorf("failed search wrote a result: %q", out))
			}
			if got.Failed == nil {
				got.Failed = map[int]int{}
			}
			got.Failed[i] = codes[i]
			got.Found = append(got.Found, nil)
		} else {
			got.Found = append(got.Found, out)
		}
	}
	got.Sent = map[string][]string{}
	for port, fd := range socks {
		got.Sent[strconv.Itoa(port)] = []string{}
		buf := make([]byte, 9000)
		for {
			_, from, err := syscall.Recvfrom(fd, buf, 0)
			if err != nil {
				break
			}
			if in4, ok := from.(*syscall.SockaddrInet4); ok {
				got.Sent[strconv.Itoa(port)] = append(got.Sent[strconv.Itoa(port)], net.IP(in4.Addr[:]).String())
			}
		}
	}
	b, _ := json.Marshal(got)
	fmt.Println(string(b))
	return 0
}

// take holds these UDP ports, shared: the lab's devices, which have the others too, share
// them by SO_REUSEADDR, and beam the casting port (8765) by SO_REUSEPORT. One where searches go
// hears their group on lan0, as a media server and a browser do. When one can't be had, none
// is held.
func take(ports []int) (map[int]int, error) {
	socks := map[int]int{}
	for _, port := range ports {
		fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_NONBLOCK|syscall.SOCK_CLOEXEC, 0)
		if err == nil {
			err = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
		}
		if err == nil && port == 8765 {
			err = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, 15 /* SO_REUSEPORT */, 1)
		}
		if err == nil {
			err = syscall.Bind(fd, &syscall.SockaddrInet4{Port: port})
		}
		for _, group := range map[int][]string{1900: {"239.255.255.250"}, 5353: {"224.0.0.251"}}[port] {
			if err == nil {
				m := &syscall.IPMreq{Interface: [4]byte{192, 0, 2, 1}}
				copy(m.Multiaddr[:], net.ParseIP(group).To4())
				err = syscall.SetsockoptIPMreq(fd, syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP, m)
			}
		}
		if err != nil {
			if fd >= 0 {
				syscall.Close(fd)
			}
			for _, fd := range socks {
				syscall.Close(fd)
			}
			return nil, fmt.Errorf("port %d: %w", port, err)
		}
		socks[port] = fd
	}
	return socks, nil
}

// failTaking is the neighbour's end when it couldn't take its ports.
func failTaking(err error) int {
	fmt.Fprintf(os.Stderr, "neighbour: %v\n", err)
	return 1
}

// stopped runs a search, sends it a signal and prints how it ended, as Python's
// subprocess does: the signal's number, negative. Its arguments: the signal, and the command.
func stopped(args []string) int {
	sig, _ := strconv.Atoi(args[0])
	cmd := exec.Command(args[1], args[2:]...)
	cmd.Stdout = os.Stdout
	said, err := cmd.StderrPipe()
	if err != nil {
		return fail(err)
	}
	if err := cmd.Start(); err != nil {
		return fail(err)
	}
	// The signal comes while it searches: once it has said so, however slow it was to start
	searching := make(chan struct{})
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		var all []byte
		buf, seen := make([]byte, 4096), false
		for {
			n, err := said.Read(buf)
			os.Stderr.Write(buf[:n])
			if all = append(all, buf[:n]...); !seen && bytes.Contains(all, []byte("searching the network...\n")) {
				close(searching)
				seen = true
			}
			if err != nil {
				return
			}
		}
	}()
	select {
	case <-searching:
	case <-copied:
	case <-time.After(30 * time.Second):
	}
	cmd.Process.Signal(syscall.Signal(sig))
	<-copied
	cmd.Wait()
	code := cmd.ProcessState.ExitCode()
	if ws := cmd.ProcessState.Sys().(syscall.WaitStatus); ws.Signaled() {
		code = -int(ws.Signal())
	}
	fmt.Println(code)
	return 0
}

// ask is a searcher that asks again: it sends a request at each of times (seconds from its
// start) to the request's group, reads answers from readFrom on, for 2 s, and prints when
// each came and from whom. Its argument: [times, readFrom, the request as hex, "ssdp" or
// "mdns"] in JSON.
func ask(args []string) int {
	var times []float64
	var readFrom float64
	var text, proto string
	if err := json.Unmarshal([]byte(args[0]), &[]any{&times, &readFrom, &text, &proto}); err != nil {
		return fail(err)
	}
	data, err := hex.DecodeString(text)
	if err != nil {
		return fail(err)
	}
	to := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 1900}
	if proto == "mdns" {
		to = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	}
	c, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return fail(err)
	}
	start, got, buf := time.Now(), [][]any{}, make([]byte, 4096)
	for since := time.Duration(0); since < 2*time.Second; since = time.Since(start) {
		if len(times) > 0 && since.Seconds() >= times[0] {
			times = times[1:]
			c.WriteToUDP(data, to)
		}
		if since.Seconds() < readFrom {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		if _, from, err := c.ReadFromUDP(buf); err == nil {
			got = append(got, []any{time.Since(start).Seconds(), from.IP.String()})
		}
	}
	b, _ := json.Marshal(got)
	fmt.Println(string(b))
	return 0
}

// alone runs its command in a network of its own, without even loopback.
func alone(args []string) int {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}},
	}
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		return fail(err)
	}
	return cmd.ProcessState.ExitCode()
}

func fail(err error) int {
	fmt.Fprintln(os.Stderr, err)
	return 1
}

// claims takes the casting port as a search does (claim, in shared/discover): bound first, and
// shared with others only a moment later. It holds it a while, then prints that it found nothing.
func claims([]string) int {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return fail(err)
	}
	defer syscall.Close(fd)
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Port: 8765}); err != nil {
		return fail(err)
	}
	time.Sleep(300 * time.Millisecond)
	if err := syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, 15 /* SO_REUSEPORT */, 1); err != nil {
		return fail(err)
	}
	time.Sleep(time.Second)
	fmt.Println("[]")
	return 0
}
