package contract

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// The lab's devices, inside its network. A careful device answers only a search with its
// HOST, the quoted MAN and a whole-second MX (UPnP Device Architecture 1.1, 1.3.2), and only
// an mDNS question for PTR records of class IN.

const (
	labHTTPPort  = 49152
	ssdpGroup    = "239.255.255.250"
	mdnsGroup    = "224.0.0.251"
	multicastAll = 49 // IP_MULTICAST_ALL
)

// labServe runs what it's asked, a line each, until its stdin ends.
func labServe(asks *bufio.Scanner, out io.Writer) int {
	asks.Buffer(make([]byte, 1<<20), 64<<20)
	for asks.Scan() {
		var ask labAsk
		got := labGot{}
		if err := json.Unmarshal(asks.Bytes(), &ask); err != nil {
			got.Error = err.Error()
		} else if got, err = labRun(ask); err != nil {
			got.Error = err.Error() // said to the test, which fails with it; the network stays up
		}
		line, _ := json.Marshal(got)
		fmt.Fprintf(out, "%s\n", line)
	}
	return 0
}

// labRun puts the devices on the network, runs the program and takes them off.
func labRun(ask labAsk) (labGot, error) {
	var devices []*labDevice
	defer func() {
		for _, d := range devices {
			d.close()
		}
	}()
	for _, spec := range ask.Devices {
		d, err := startDevice(spec)
		if err != nil {
			return labGot{}, fmt.Errorf("device %s: %w", spec.IP, err)
		}
		devices = append(devices, d)
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(ask.Argv[0], ask.Argv[1:]...)
	cmd.Env, cmd.Dir = ask.Env, ask.Dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(ask.Input), &stdout, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	before := udpSent()
	if err := cmd.Start(); err != nil {
		return labGot{}, err
	}
	// Its group is killed when it has taken too long, and when it has ended: a helper it left
	// in the background doesn't keep a port, or send into the next run. One that keeps the
	// run's output open is given a moment once the run has ended, and fails it
	cmd.WaitDelay = helperGrace
	// At its limit: SIGTERM to the run alone first (the answers program then says what its
	// terminal showed), and SIGKILL to its group a moment later
	var timedOut atomic.Bool
	over := make(chan struct{})
	timer := time.AfterFunc(ask.Timeout, func() {
		timedOut.Store(true)
		syscall.Kill(cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-over:
		case <-time.After(2 * time.Second):
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	})
	waited := cmd.Wait()
	close(over)
	timer.Stop()
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	got := labGot{Out: stdout.String(), Err: stderr.String(), UDPSent: udpSent() - before, Heard: map[string]Heard{}}
	if errors.Is(waited, exec.ErrWaitDelay) {
		got.Error = fmt.Sprintf("%s left something running that kept its output open %v after it ended", ask.Argv[0], helperGrace)
	}
	if ws := cmd.ProcessState.Sys().(syscall.WaitStatus); ws.Signaled() {
		got.Code = -int(ws.Signal())
	} else {
		got.Code = ws.ExitStatus()
	}
	if timedOut.Load() {
		got.Err += fmt.Sprintf("the lab: %s was killed at the lab's limit for a run, %v\n", ask.Argv[0], ask.Timeout)
	}
	for _, d := range devices {
		d.close()
		got.Heard[d.spec.IP] = d.heard
		if d.leftOpen && got.Error == "" {
			got.Error = fmt.Sprintf("its device at %s: %s left something running that kept its output open %v after it "+
				"was stopped", d.spec.IP, d.spec.Run[0], helperGrace)
		}
	}
	devices = nil
	return got, nil
}

// helperGrace is how long what a run left may keep its output open once the run has ended.
const helperGrace = 5 * time.Second

// udpSent is how many UDP packets the network has sent (its OutDatagrams).
func udpSent() int {
	b, _ := os.ReadFile("/proc/net/snmp")
	var udp []string
	for line := range strings.Lines(string(b)) {
		if strings.HasPrefix(line, "Udp:") {
			udp = append(udp, line)
		}
	}
	if len(udp) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(strings.Fields(udp[1])[4])
	return n
}

type labDevice struct {
	spec      Device
	net       string
	copies    int
	mu        sync.Mutex
	heard     Heard
	first     map[[3]string]time.Time
	udp       map[string]*net.UDPConn // "ssdp", "ssdp multicast", "mdns", "mdns multicast"
	listeners map[int]int             // port: socket
	http      net.Listener
	timers    []*time.Timer
	done      sync.WaitGroup
	closed    bool
	program   *exec.Cmd // the device's Run
	said      output    // its stderr
	leftOpen  bool      // something it started kept its output open after it was stopped
	ended     bool      // its program was ended (endProgram)
}

func startDevice(spec Device) (d *labDevice, err error) {
	where, ok := labDevices[spec.IP]
	if spec.IP == LabOwn {
		where, ok = "lan0", true
	}
	if !ok {
		return nil, fmt.Errorf("not an address the lab's devices have")
	}
	d = &labDevice{spec: spec, net: where, copies: max(spec.Copies, 1), first: map[[3]string]time.Time{},
		udp: map[string]*net.UDPConn{}, listeners: map[int]int{}, heard: Heard{TCP: map[int]int{}}}
	defer func() {
		if err != nil {
			d.close()
		}
	}()
	if spec.HTTPPort == 0 {
		d.spec.HTTPPort = labHTTPPort
	}
	if spec.Fill {
		d.copies = fillsABuffer()
	}
	if len(spec.SSDP) > 0 {
		if err := d.join("ssdp", ssdpGroup, 1900); err != nil {
			return d, err
		}
	}
	if len(spec.MDNS)+len(spec.AndroidMDNS) > 0 {
		if err := d.join("mdns", mdnsGroup, 5353); err != nil {
			return d, err
		}
	}
	for _, port := range spec.TCP {
		fd, err := tcpListener(spec.IP, port)
		if err != nil {
			return d, err
		}
		d.listeners[port] = fd
	}
	if len(spec.Run) > 0 {
		if err := d.start(); err != nil {
			return d, err
		}
	}
	if len(spec.Pages) > 0 {
		if d.http, err = net.Listen("tcp4", net.JoinHostPort(spec.IP, strconv.Itoa(d.spec.HTTPPort))); err != nil {
			return d, err
		}
		d.done.Add(1)
		go d.serveHTTP()
	}
	return d, nil
}

// join is a socket on the device's own address, which its answers come from, and one that
// hears the group on its network's interface (and no other: IP_MULTICAST_ALL off). That one is
// bound to the group's address, which Go's net won't do (it binds to 0.0.0.0, where every
// request to the port, to any address, would come).
func (d *labDevice) join(proto, group string, port int) error {
	iface, err := net.InterfaceByName(d.net)
	if err != nil {
		return err
	}
	for name, at := range map[string]string{proto: d.spec.IP, proto + " multicast": group} {
		fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
		if err != nil {
			return err
		}
		addr := &syscall.SockaddrInet4{Port: port}
		copy(addr.Addr[:], net.ParseIP(at).To4())
		// A test may have a program on the port too
		err = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
		if err == nil && at == group {
			if err = syscall.SetsockoptInt(fd, syscall.IPPROTO_IP, multicastAll, 0); err == nil {
				m := &syscall.IPMreqn{Multiaddr: addr.Addr, Ifindex: int32(iface.Index)}
				err = syscall.SetsockoptIPMreqn(fd, syscall.IPPROTO_IP, syscall.IP_ADD_MEMBERSHIP, m)
			}
		}
		if err == nil {
			err = syscall.Bind(fd, addr)
		}
		if err != nil {
			syscall.Close(fd)
			return fmt.Errorf("%s at %s:%d: %w", name, at, port, err)
		}
		f := os.NewFile(uintptr(fd), name)
		c, err := net.FilePacketConn(f)
		f.Close()
		if err != nil {
			return err
		}
		d.udp[name] = c.(*net.UDPConn)
		d.done.Add(1)
		go d.listen(name, d.udp[name])
	}
	return nil
}

func (d *labDevice) listen(name string, c *net.UDPConn) {
	defer d.done.Done()
	buf := make([]byte, 9000)
	for {
		n, from, err := c.ReadFromUDP(buf)
		if err != nil {
			return
		}
		d.request(name, slices.Clone(buf[:n]), from)
	}
}

// request notes a request, and sends what it's answered with when that's due.
func (d *labDevice) request(name string, data []byte, asker *net.UDPAddr) {
	proto, how, _ := strings.Cut(name, " ")
	if how == "" {
		how = "unicast"
	}
	if how == "multicast" && d.spec.NoMulticast || how == "unicast" && d.spec.NoUnicast {
		return
	}
	hosts := []string{ssdpGroup + ":1900"}
	if how == "unicast" {
		hosts = append(hosts, d.spec.IP+":1900")
	}
	what := askedFor(proto, data, hosts)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	now, kind := time.Now(), [3]string{proto, how, what}
	first, again := d.first[kind]
	if !again {
		d.first[kind], first = now, now
	}
	lost := now.Before(first.Add(d.spec.Deaf))
	note := how
	if lost {
		note = "lost " + how
	}
	if proto == "mdns" {
		d.heard.MDNS = append(d.heard.MDNS, Question{How: note, Data: data})
	} else {
		d.heard.SSDP = append(d.heard.SSDP, Search{How: note, ST: what, Port: asker.Port})
	}
	if lost || again && d.spec.Once {
		return
	}
	when, out := now.Add(d.spec.Late), d.udp[proto]
	if proto == "mdns" {
		var replies [][]byte
		switch what {
		case "cast":
			replies = d.spec.MDNS
		case "android":
			replies = d.spec.AndroidMDNS
		}
		for _, a := range replies {
			d.send(when, out, a, asker)
		}
		return
	}
	for _, a := range d.spec.SSDP {
		if what == a.ST || what == "ssdp:all" {
			d.send(when.Add(a.Late), out, d.reply(a), asker)
		}
	}
}

func (d *labDevice) send(when time.Time, out *net.UDPConn, data []byte, to *net.UDPAddr) {
	d.timers = append(d.timers, time.AfterFunc(time.Until(when), func() {
		for range d.copies {
			// A full buffer at the asker's is no reason to stop: the answer is just lost
			if _, err := out.WriteToUDP(data, to); errors.Is(err, net.ErrClosed) {
				return // the run is over
			}
		}
	}))
}

func (d *labDevice) reply(a SSDP) []byte {
	where := a.Location
	if strings.HasPrefix(where, "/") {
		where = fmt.Sprintf("http://%s:%d%s", d.spec.IP, d.spec.HTTPPort, where)
	}
	var b strings.Builder
	b.WriteString("HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\nEXT:\r\n")
	if where != "" {
		fmt.Fprintf(&b, "LOCATION: %s\r\n", where)
	}
	server := a.Server
	if server == "" {
		server = "Linux UPnP/1.0 lab/1.0"
	}
	fmt.Fprintf(&b, "SERVER: %s\r\nST: %s\r\nUSN: uuid:lab-%s::%[2]s\r\n\r\n", server, a.ST, d.spec.IP)
	return []byte(b.String())
}

var mx = regexp.MustCompile(`\A[1-5]\z`)

// askedFor is what a request asks for, if it's one a device has to answer: the search
// target, or "cast" for the mDNS question. Otherwise "not a search: ..." or "". hosts: what
// HOST may be.
func askedFor(proto string, data []byte, hosts []string) string {
	if proto == "mdns" {
		// A standard query with one question: PTR (12), class IN, its answer to come back by
		// unicast (the top bit) or not
		if len(data) < 16 {
			return ""
		}
		question := data[12:]
		name, class := bytes.ToLower(question[:len(question)-4]), string(question[len(question)-4:])
		if string(data[2:12]) == "\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00" && (class == "\x00\x0c\x00\x01" || class == "\x00\x0c\x80\x01") {
			switch string(name) {
			case "\x0b_googlecast\x04_tcp\x05local\x00":
				return "cast"
			case "\x11_androidtvremote2\x04_tcp\x05local\x00":
				return "android"
			}
		}
		return ""
	}
	text := string(data)
	lines := strings.Split(text, "\r\n")
	headers := map[string]string{}
	for _, line := range lines[1:] {
		k, v, _ := strings.Cut(line, ":")
		headers[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	if lines[0] != "M-SEARCH * HTTP/1.1" || !strings.HasSuffix(text, "\r\n\r\n") || !slices.Contains(hosts, headers["host"]) ||
		headers["man"] != `"ssdp:discover"` || !mx.MatchString(headers["mx"]) || headers["st"] == "" {
		return fmt.Sprintf("not a search: %q", text)
	}
	return headers["st"]
}

// serveHTTP serves the device's pages, one request a connection, as Python's http.server
// does with HTTP/1.0: what's sent is the page's own, byte for byte.
func (d *labDevice) serveHTTP() {
	defer d.done.Done()
	for {
		c, err := d.http.Accept()
		if err != nil {
			return
		}
		d.done.Add(1)
		go func() {
			defer d.done.Done()
			defer c.Close()
			c.SetDeadline(time.Now().Add(10 * time.Second))
			req, err := http.ReadRequest(bufio.NewReader(c))
			if err != nil {
				return
			}
			d.mu.Lock()
			d.heard.HTTP = append(d.heard.HTTP, req.RequestURI)
			d.mu.Unlock()
			page, ok := d.spec.Pages[req.RequestURI]
			if !ok {
				page = Page{Status: 404}
			}
			status := cmp.Or(page.Status, 200)
			headers := []string{"Content-Type", "text/xml", "Content-Length", strconv.Itoa(len(page.Body))}
			for i := 0; i < len(headers); i += 2 {
				if v, ok := page.Headers[headers[i]]; ok {
					headers[i+1] = v
				}
			}
			for _, k := range slices.Sorted(maps.Keys(page.Headers)) {
				if k != "Content-Type" && k != "Content-Length" {
					headers = append(headers, k, page.Headers[k])
				}
			}
			var b strings.Builder
			fmt.Fprintf(&b, "HTTP/1.0 %d %s\r\n", status, http.StatusText(status))
			for i := 0; i < len(headers); i += 2 {
				fmt.Fprintf(&b, "%s: %s\r\n", headers[i], headers[i+1])
			}
			b.WriteString("\r\n" + page.Body)
			io.WriteString(c, b.String()) // one that read as much as it wanted has gone: no matter
		}()
	}
}

// tcpListener is a socket that listens at ip:port and is never answered: what connects is
// counted when the device goes.
func tcpListener(ip string, port int) (int, error) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_NONBLOCK|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	addr := &syscall.SockaddrInet4{Port: port}
	copy(addr.Addr[:], net.ParseIP(ip).To4())
	if err = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err == nil {
		if err = syscall.Bind(fd, addr); err == nil {
			err = syscall.Listen(fd, 64)
		}
	}
	if err != nil {
		syscall.Close(fd)
		return -1, fmt.Errorf("tcp %s:%d: %w", ip, port, err)
	}
	return fd, nil
}

// close takes the device off the network.
func (d *labDevice) close() {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	for _, t := range d.timers {
		t.Stop()
	}
	d.mu.Unlock()
	for port, fd := range d.listeners {
		n := 0
		for {
			c, _, err := syscall.Accept4(fd, syscall.SOCK_CLOEXEC)
			if err != nil {
				break
			}
			syscall.Close(c)
			n++
		}
		d.heard.TCP[port] = n
		syscall.Close(fd)
	}
	for _, c := range d.udp {
		c.Close()
	}
	if d.http != nil {
		d.http.Close()
	}
	d.endProgram()
	d.done.Wait()
}

// exits waits until the device's program has exited, or for at most limit: it isn't reaped,
// so Wait still has it (a zombie, in /proc, or gone).
func (d *labDevice) exits(limit time.Duration) {
	stat := fmt.Sprintf("/proc/%d/stat", d.program.Process.Pid)
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		b, err := os.ReadFile(stat)
		if i := bytes.LastIndexByte(b, ')'); err != nil || i >= 0 && i+2 < len(b) && b[i+2] == 'Z' {
			return
		}
	}
}

// endProgram ends the device's program and its group (whatever it started goes too), once,
// and waits for all it said on stderr.
func (d *labDevice) endProgram() {
	if d.program == nil || d.ended {
		return
	}
	d.ended = true
	syscall.Kill(-d.program.Process.Pid, syscall.SIGKILL)
	// Killed, it isn't a clean exit, so Wait doesn't say ErrWaitDelay: what kept its output
	// open is that Wait took the whole delay
	start := time.Now()
	d.program.Wait()
	d.leftOpen = time.Since(start) >= helperGrace
}

// start runs the device's program, this binary under the program's name (contract.Main runs
// it), and waits for its ready line.
func (d *labDevice) start() error {
	cmd := exec.Command("/proc/self/exe", d.spec.Run[1:]...)
	cmd.Args[0] = d.spec.Run[0]
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=/usr/bin:/bin", "BEAM_NO_DISCOVERY=1"}
	cmd.Dir = "/"
	cmd.Stderr = &d.said
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = helperGrace // for what it started in a session of its own, holding its output
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	d.program = cmd
	ready := make(chan bool, 1)
	d.done.Add(1)
	go func() {
		defer d.done.Done()
		lines := bufio.NewScanner(out)
		said := false
		for lines.Scan() {
			if !said && strings.HasPrefix(lines.Text(), d.spec.Ready) {
				said = true
				ready <- true
			}
		}
		if !said {
			ready <- false
		}
	}()
	// What it said on stderr is read once it's ended: its stdout may end first, and exec copies
	// its stderr on its own
	select {
	case ok := <-ready:
		if ok {
			return nil
		}
		d.exits(helperGrace) // its stdout has ended; it is ending, and may say why first
		d.endProgram()
		return fmt.Errorf("%s ended before it said %q: %s", d.spec.Run[0], d.spec.Ready, d.said.String())
	case <-time.After(30 * time.Second):
		d.endProgram()
		return fmt.Errorf("%s didn't say %q in 30 s: %s", d.spec.Run[0], d.spec.Ready, d.said.String())
	}
}

// fillsABuffer is more datagrams than a socket here holds unread. How many that is depends
// on the kernel and its net.core.rmem_default (GitHub's runners hold over 400, where 300 is
// usual): so it's tried.
func fillsABuffer() int {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_NONBLOCK|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return 4096
	}
	defer syscall.Close(fd)
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		return 4096
	}
	self, _ := syscall.Getsockname(fd)
	held, sent := 512, 512
	buf := make([]byte, 16)
	for held == sent { // it kept every one: twice as many, until some are lost
		held, sent = 0, sent*2
		for range sent {
			syscall.Sendto(fd, []byte("x"), 0, self)
		}
		for {
			if _, _, err := syscall.Recvfrom(fd, buf, 0); err != nil {
				break
			}
			held++
		}
	}
	return held + held/4
}
