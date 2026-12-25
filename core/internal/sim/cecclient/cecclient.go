// Package cecclient is a stand-in for libcec's cec-client, for the HDMI-CEC tests. It never
// touches a bus.
//
// It prints what the real one prints, copied from libcec's src/cec-client/cec-client.cpp
// (https://github.com/Pulse-Eight/libcec/blob/master/src/cec-client/cec-client.cpp):
// ListDevices() for -l, main()'s autodetect and "opening a connection" lines, "waiting for
// input" once open and after a command only when it left part of its line unread (main() and
// ProcessConsoleCommand: the command and the arguments it takes are consumed from the line;
// not in single-command mode, -s), and each ProcessCommand*'s answer ("power status: %s",
// "Audio Status: %02x", "volume up: %2X", ...). An unknown command prints nothing.
//
// It records its arguments and every line it reads in $CEC_STUB_LOG, an Entry a line. The
// TV it pretends to talk to is set by the environment:
//
//	CEC_STUB_ADAPTERS     com ports found, comma-separated ("" for none); default /dev/ttyACM0
//	CEC_STUB_POWER        on | standby | to-on | to-standby | unknown (the TV doesn't answer); default on
//	CEC_STUB_AUDIO        the audio status byte in hex; default 7f (no audio system)
//	CEC_STUB_SELF         the logical address libcec claims; default 4 (playback device 1)
//	CEC_STUB_OPEN         fail: the adapter can't be opened
//	CEC_STUB_HANG         open, list (-l), or a command (pow, tx, ...): hang there, as on a stuck bus
//	CEC_STUB_END          a command (pow, gas, ...): it ends there, as when it crashes
//	CEC_STUB_VERSION      libcec's version; default 7.1.1. Before 7.1.1 there's no `gas`
//	CEC_STUB_VOL_STEP     how far volup and voldown move the audio system's volume; default 2
//	                      (0: a volume that's stuck)
//	CEC_STUB_VOL_GLIDE    1: after volup or voldown, each answer is one point nearer the new volume
//	CEC_STUB_BUSY_LINES   N: libcec log lines (a busy bus) before each answer; default 0
//	CEC_STUB_POWER_AFTER  N:STATE: the TV's power is STATE (as CEC_STUB_POWER) once N `pow`
//	                      have been answered, counted across runs in $CEC_STUB_LOG (the pipe's
//	                      poll). From then on it overrides what `on` and `standby` set
//	CEC_STUB_HELD_UP      SECS: how long it's held up, as on a busy computer, once it's sent
//	                      SIGINT and before it notes it; default 0
package cecclient

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Entry is a line of the log: the arguments and process id when it starts, a line it was
// sent (`q` too, which the real one answers by closing the adapter, and which may put the
// bus in standby: no caller should send it), or the signal that stopped it.
type Entry struct {
	Argv   []string `json:"argv,omitempty"`
	PID    int      `json:"pid,omitempty"`
	In     *string  `json:"in,omitempty"`
	Signal int      `json:"signal,omitempty"`
}

// ReadLog is the log so far. A line still being written isn't in it yet.
func ReadLog(path string) ([]Entry, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		return nil, err
	}
	lines := strings.Split(string(b), "\n")
	var entries []Entry
	for _, line := range lines[:len(lines)-1] {
		var e Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return nil, fmt.Errorf("%s: %q: %w", path, line, err)
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// How many words after the command each one reads from its line (its ProcessCommand*).
var takes = map[string]int{"tx": 1, "on": 1, "standby": 1, "pow": 1, "name": 1}

var powers = map[string]string{"on": "on", "standby": "standby", "to-on": "in transition from standby to on",
	"to-standby": "in transition from on to standby"}

func power(state string) string {
	if p, ok := powers[state]; ok {
		return p
	}
	return "unknown"
}

func env(name, otherwise string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return otherwise
}

func number(name string, base, otherwise int) int {
	if v := os.Getenv(name); v != "" {
		n, err := strconv.ParseInt(v, base, 32)
		if err != nil {
			panic(fmt.Sprintf("%s=%s: %v", name, v, err))
		}
		return int(n)
	}
	return otherwise
}

func log(e Entry) {
	path := os.Getenv("CEC_STUB_LOG")
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	b, _ := json.Marshal(e)
	f.Write(append(b, '\n'))
}

func hang() {
	for {
		time.Sleep(time.Hour)
	}
}

// Main is cec-client with these arguments, and its exit code.
func Main(argv []string) int {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT)
	go func() {
		<-stop
		time.Sleep(time.Duration(number("CEC_STUB_HELD_UP", 10, 0)) * time.Second)
		log(Entry{Signal: int(syscall.SIGINT)})
		fmt.Println("signal caught: 2 - exiting")
		// The real one closes the adapter now. It has to be waited for: the next one can't
		// open the adapter until then, and a test ends with none left
		time.Sleep(100 * time.Millisecond)
		os.Exit(0)
	}()
	log(Entry{Argv: argv, PID: os.Getpid()})

	adapters := strings.FieldsFunc(env("CEC_STUB_ADAPTERS", "/dev/ttyACM0"), func(r rune) bool { return r == ',' })
	hangAt := os.Getenv("CEC_STUB_HANG")
	version := env("CEC_STUB_VERSION", "7.1.1")
	if slices.Contains(argv, "-l") {
		if hangAt == "list" {
			hang()
		}
		list(adapters, version)
		return 0
	}
	single := slices.Contains(argv, "-s")
	if !single {
		fmt.Println("log level set to 1")
		fmt.Println("== using device type 'playback device'")
		fmt.Println("CEC Parser created - libCEC version " + version)
	}
	port := portIn(argv)
	if port == "" {
		if !single {
			fmt.Print("no serial port given. trying autodetect: ")
		}
		if len(adapters) == 0 {
			if single {
				fmt.Print("autodetect ")
			}
			fmt.Println("FAILED")
			return 1
		}
		port = adapters[0]
		if !single {
			fmt.Printf("\n path:     /sys/devices/pci0000:00/0000:00:14.0/usb1/1-2\n com port: %s\n\n", port)
		}
	}
	fmt.Println("opening a connection to the CEC adapter...")
	if os.Getenv("CEC_STUB_OPEN") == "fail" {
		fmt.Println("ERROR:   [             501]\tcould not open a connection (try 1)")
		fmt.Println("unable to open the device on port " + port)
		return 1
	}
	if hangAt == "open" {
		hang()
	}
	if !single {
		fmt.Println("waiting for input")
	}
	tv := &tv{power: power(env("CEC_STUB_POWER", "on")), audio: number("CEC_STUB_AUDIO", 16, 0x7f),
		self: number("CEC_STUB_SELF", 10, 4), step: number("CEC_STUB_VOL_STEP", 10, 2), gas: hasGas(version)}
	tv.said, tv.glide = tv.audio, env("CEC_STUB_VOL_GLIDE", "") == "1"
	busy := number("CEC_STUB_BUSY_LINES", 10, 0)
	for in := bufio.NewReader(os.Stdin); ; {
		line, err := in.ReadString('\n')
		if line == "" && err != nil {
			break
		}
		line = strings.TrimSuffix(line, "\n")
		log(Entry{In: &line})
		cmd, arg, _ := strings.Cut(line, " ")
		if cmd != "" && cmd == hangAt {
			hang()
		}
		if cmd != "" && cmd == os.Getenv("CEC_STUB_END") {
			return 1
		}
		if cmd == "q" { // the real one closes the connection and exits
			return 0
		}
		for n := range busy { // what libcec prints at -d 1 on a busy bus: errors about other devices' traffic
			if n%2 == 0 {
				fmt.Println("source activated: TV (0)")
			} else {
				fmt.Printf("ERROR:   [%16d]\tTV (0): <Report Physical Address> to 0f failed: not acked\n", 1000+n)
			}
		}
		tv.do(cmd, arg)
		if single {
			return 0
		}
		if len(strings.Fields(line)) > 1+takes[cmd] {
			fmt.Println("waiting for input")
		}
	}
	hang() // the real one spins on an empty stdin until a signal stops it
	return 0
}

// portIn is the adapter in the arguments: the last one, unless it's an option or an option's value.
func portIn(argv []string) string {
	n := len(argv)
	if n == 0 || strings.HasPrefix(argv[n-1], "-") || n > 1 && slices.Contains([]string{"-o", "-t", "-d"}, argv[n-2]) {
		return ""
	}
	return argv[n-1]
}

// hasGas is whether this libcec has the `gas` command: 7.1.1 and later.
func hasGas(version string) bool {
	var v [3]int
	fmt.Sscanf(version, "%d.%d.%d", &v[0], &v[1], &v[2])
	return slices.Compare(v[:], []int{7, 1, 1}) >= 0
}

func list(adapters []string, version string) {
	fmt.Printf("libCEC version: %[1]s, git revision: libcec-%[1]s, compiled on Tue Jan 01 2024 by builder, "+
		"features: P8_USB, DRM, P8_detect, randr, Linux\n", version)
	if len(adapters) == 0 {
		fmt.Println("Found devices: NONE")
		return
	}
	fmt.Printf("Found devices: %d\n\n", len(adapters))
	for n, port := range adapters {
		fmt.Printf("device:              %d\ncom port:            %s\n", n+1, port)
		if strings.HasPrefix(port, "/dev/tty") {
			fmt.Print("vendor id:           2548\nproduct id:          1002\nfirmware version:    12\n" +
				"firmware build date: Tue Feb 14 11:14:05 2017 +0000\ntype:                Pulse-Eight USB-CEC Adapter\n\n")
		} else {
			fmt.Print("vendor id:           0000\nproduct id:          0000\nfirmware version:    0\ntype:                Linux\n\n")
		}
	}
}

// tv is the TV, and the audio system if there is one.
type tv struct {
	power string
	audio int // the audio status: bit 7 muted, the rest the volume; 7f for no audio system
	self  int
	step  int
	gas   bool
	glide bool
	said  int // the audio status it says, which gets to audio a point at a time with glide
}

// status is the audio status as the audio system says it now.
func (tv *tv) status() int {
	switch {
	case !tv.glide:
		tv.said = tv.audio
	case tv.said < tv.audio:
		tv.said++
	case tv.said > tv.audio:
		tv.said--
	}
	return tv.said
}

func (tv *tv) do(cmd, arg string) {
	system := tv.audio != 0x7f
	switch cmd {
	case "pow":
		if after, then, ok := strings.Cut(os.Getenv("CEC_STUB_POWER_AFTER"), ":"); ok {
			if n, err := strconv.Atoi(after); err == nil && powsAsked() > n {
				tv.power = power(then)
			}
		}
		fmt.Println("power status: " + tv.power)
	case "name":
		n, _ := strconv.ParseInt(arg, 16, 32)
		fmt.Printf("OSD name of device %d is 'TV'\n", n)
	case "gas":
		if tv.gas {
			fmt.Printf("Audio Status: %02x\n", tv.status())
		}
	case "volup", "voldown":
		step := tv.step
		if cmd == "voldown" {
			step = -step
		}
		if system {
			tv.audio = tv.audio&0x80 | max(0, min(100, tv.audio&0x7f+step))
		}
		fmt.Printf("volume %s: %2X\n", strings.TrimPrefix(cmd, "vol"), tv.status())
	case "mute":
		if system {
			tv.audio ^= 0x80
		}
		fmt.Printf("mute: %2X\n", tv.audio)
	case "self":
		fmt.Printf("Addresses controlled by libCEC: %d\n", tv.self)
	case "on", "standby":
		tv.power = cmd
	}
}

// powsAsked is how many `pow` the stand-ins have been sent so far, this one too.
func powsAsked() (n int) {
	entries, _ := ReadLog(os.Getenv("CEC_STUB_LOG"))
	for _, e := range entries {
		if e.In != nil && (*e.In == "pow" || strings.HasPrefix(*e.In, "pow ")) {
			n++
		}
	}
	return n
}
