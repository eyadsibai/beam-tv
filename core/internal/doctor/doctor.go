// Package doctor is beam doctor: it checks the whole setup once and says what to fix.
//
// It only looks. It never powers, wakes or shows anything on a TV, and changes no file: it
// reads the config, the pairing keys and the log, sees which programs are on PATH, whether
// Homebrew updates this one, whether each TV and speaker takes a connection on its port, whether a
// Samsung TV says it's in standby, the casting service, the firewall's rules, and on Linux the
// wireless screen's pieces. Everything it asks has a time limit, so a TV that's off can't hold it up.
package doctor

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/agents"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/version"
)

const (
	knock    = 1500 * time.Millisecond // for a TV or a speaker to take a connection
	runLimit = 10 * time.Second        // for a program
	lgLimit  = 20 * time.Second        // for LG's server, which says how long Developer Mode has left
)

// Status is how a check went.
type Status string

const (
	OK   Status = "ok"
	Warn Status = "warn" // worth knowing
	Fail Status = "fail" // needs fixing: beam doctor exits 1
	Skip Status = "skip"
)

var marks = map[Status]string{OK: "✓", Warn: "!", Fail: "✗", Skip: "-"}

// Check is one thing looked at, and what to do about it.
type Check struct {
	Group              string
	Status             Status
	Title, Detail, Fix string
}

// Line is the check as beam doctor prints it.
func (c Check) Line() string {
	line := "  " + marks[c.Status] + " " + c.Title
	if c.Detail != "" {
		line += ": " + c.Detail
	}
	if c.Fix != "" && c.Status != OK {
		line += "  → " + c.Fix
	}
	return line
}

// Report is the checks, in order.
type Report struct{ Checks []Check }

func (r *Report) add(group string, status Status, title, detail, fix string) {
	r.Checks = append(r.Checks, Check{group, status, title, detail, fix})
}

func (r *Report) fails() (n int) {
	for _, c := range r.Checks {
		if c.Status == Fail {
			n++
		}
	}
	return n
}

// OK says whether nothing needs fixing.
func (r *Report) OK() bool { return r.fails() == 0 }

// Text is the report for a person.
func (r *Report) Text() string {
	var lines []string
	group := ""
	for _, c := range r.Checks {
		if c.Group != group {
			group = c.Group
			lines = append(lines, group+":")
		}
		lines = append(lines, c.Line())
	}
	if n := r.fails(); n > 0 {
		return strings.Join(append(lines, strconv.Itoa(n)+" to fix"), "\n")
	}
	return strings.Join(append(lines, "all good"), "\n")
}

// JSON is {"ok", "checks": [{"group", "status", "title", "detail", "fix"}]}.
func (r *Report) JSON() string {
	var rows [][]py.Item
	for _, c := range r.Checks {
		rows = append(rows, []py.Item{{Key: "group", Val: c.Group}, {Key: "status", Val: string(c.Status)},
			{Key: "title", Val: c.Title}, {Key: "detail", Val: c.Detail}, {Key: "fix", Val: c.Fix}})
	}
	return fmt.Sprintf(`{"ok": %t, "checks": %s}`, r.OK(), py.DumpsObjects(rows))
}

// Doctor is what beam doctor is told, and what it looks with, which its tests replace.
type Doctor struct {
	TV string // the TV picked by -t or BEAM_TV, "" for the config's
	// DevMode asks LG's server, not the TV, how long this TV's Developer Mode session has left:
	// what beam devmode status prints, and whether it went well
	DevMode func(ctx context.Context, tv *config.Dict) (said string, ok bool)
	// InStandby asks a Samsung TV what it is, once and only to read: whether it says it's in standby
	InStandby func(ctx context.Context, tv *config.Dict) bool
	Command   func(word string) bool // whether a word is one of beam's commands

	linux  bool
	root   string // where /etc, /dev and /sys are: "" but in tests
	which  func(program string) bool
	probe  func(ctx context.Context, host string, port int) portReply
	mac    func(host string) string
	run    func(ctx context.Context, program string, args ...string) (out string, err error)
	exe    string // this program's file, "" when that's unknown
	canUse func(path string) bool
}

// New is a Doctor for this computer.
func New() *Doctor {
	return &Doctor{linux: runtime.GOOS == "linux", which: Installed, probe: probePort, mac: discover.MAC, run: run, exe: executable(), canUse: canUse}
}

// Run makes every check.
func (d *Doctor) Run(ctx context.Context) *Report {
	r := &Report{}
	r.add("beam", OK, "version", version.Current(), "")
	d.checkHomebrew(ctx, r)
	targets, _ := agents.Targets(nil)
	agents.Skills(targets, "status", func(name, path, state string, err error) {
		if state == "out of date" {
			agent, _, _ := strings.Cut(name, ",")
			r.add("agents", Warn, agent+" skill", state, "rimokon agents install "+agent)
		}
	})
	logPath := rimokonlog.Path() // before DevMode, which may set what the config sets, XDG_STATE_HOME too
	h := d.checkConfig(r)
	d.checkTools(r)
	if d.linux {
		checkOldUnits(r)
	}
	answered := d.knockOnAll(ctx, h)
	for _, tv := range h.tvs {
		d.checkTV(ctx, r, tv, answered)
		d.checkRoute(ctx, r, tv, answered)
	}
	checkSpeakers(r, h.speakers, answered)
	if len(h.tvs) > 0 {
		d.checkCasting(ctx, r, h, answered)
		d.checkScreen(ctx, r, h, answered)
	}
	checkLog(r, logPath)
	checkNames(r, naming.StillUsed())
	return r
}

// Installed says whether a program is on PATH.
func Installed(program string) bool {
	_, err := exec.LookPath(program)
	return err == nil
}

// Answers says whether something takes a connection at host and port within a moment: that and
// no more, so it wakes nothing.
func Answers(ctx context.Context, host string, port int) bool {
	return probePort(ctx, host, port).open
}

// portReply retains what the local network actually told us. A TCP connection
// proves only that a port is open, not what device or application took it.
type portReply struct {
	open bool
	peer string // the connected peer's numeric address, including an IPv6 zone
	mac  string // optional local neighbour-cache evidence, never printed
	err  error
}

func probePort(ctx context.Context, host string, port int) portReply {
	ctx, stop := context.WithTimeout(ctx, knock)
	defer stop()
	var d netdial.Dialer
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return portReply{err: err}
	}
	peer, _, _ := net.SplitHostPort(c.RemoteAddr().String())
	c.Close()
	return portReply{open: true, peer: peer}
}

// run is what a read-only program prints on stdout, and why when it fails.
func run(ctx context.Context, program string, args ...string) (string, error) {
	ctx, stop := context.WithTimeout(ctx, runLimit)
	defer stop()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = time.Second // one of its own that keeps stdout open doesn't keep us
	out, err := cmd.Output()
	if ctx.Err() != nil { // "signal: killed" doesn't say that it was too slow
		err = ctx.Err()
	}
	return strings.TrimSpace(string(out)), err
}
