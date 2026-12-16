//go:build linux || darwin

// Package lastact is beam's contract on a TV command's line in the log, however it ends. The
// bash beam's last act is to become what runs the TV's tool (exec_logged, which tvcommon.py's
// supervise does), so that stopping beam stops the tool; that writes the command's line, once,
// with the tool's exit code. The Go beam writes the same line itself. The TV is the LG
// simulator, living, paired.
package lastact

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const logFile = "state/beam/beam.log"

type home struct {
	*contract.Home
	t *testing.T
}

// newTV is a home whose current TV, living, is an LG simulator of its own, paired, with an
// empty log.
func newTV(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t).With("TZ=UTC"), t: t}
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	h.Config("BEAM_TV=living", `BEAM_TV_living="lg `+sim.Host()+`"`)
	if r := h.With("BEAM_NO_CORE=1").Beam("tv", "status"); r.Code != 0 { // pairs
		t.Fatalf("beam tv status, to pair: exit %d, %q", r.Code, r.Err)
	}
	if err := os.Remove(h.Path(logFile)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return h
}

// logLines are the log's lines, each as "<part> <level> <message>", its time taken out.
func (h *home) logLines() []string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path(logFile))
	if err != nil {
		h.t.Fatal(err)
	}
	stamp := regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}\+0000 (\S+ \S+) \[\d+\] (.*)$`)
	var out []string
	for _, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		m := stamp.FindStringSubmatch(l)
		if m == nil {
			h.t.Fatalf("a log line that isn't one: %q", l)
		}
		out = append(out, m[1]+" "+regexp.MustCompile(` in [0-9]+[.][0-9]{2}s`).ReplaceAllString(m[2], " in T"))
	}
	return out
}

func (h *home) wantLog(want ...string) {
	h.t.Helper()
	if got := h.logLines(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		h.t.Errorf("the log is\n%q, want\n%q", got, want)
	}
	// and what the line's reason went through is gone
	if left, _ := filepath.Glob(h.Path("state/beam/.err.*")); len(left) > 0 {
		h.t.Errorf("left behind: %q", left)
	}
}

// part is who writes a TV command's line: what the bash beam becomes, or the Go beam.
func part() string {
	if contract.InGo() {
		return "beam-core"
	}
	return "beam"
}

func TestLastAct_ATVCommandsLineOnce(t *testing.T) {
	h := newTV(t)
	h.Beam("play").Want(0, "", "")
	h.wantLog(part() + " INFO play: exit 0 in T")
}

func TestLastAct_ATVCommandThatFails(t *testing.T) {
	h := newTV(t)
	h.Beam("app", "nosuchapp").Want(1, "", "lgtv: no app matching 'nosuchapp'; see: beam tv apps\n")
	h.wantLog(part() + " ERROR app: exit 1 in T: lgtv: no app matching '…'; see: beam tv apps")
}

// A SIGTERM for beam (the bar and the Mac app stop their pipe so), or a SIGHUP (its terminal
// closed), ends the TV's command and then beam by it, with its line: exit 143 or 129, and why,
// as for a Ctrl-C. (The bash beam's TV commands are beam-core's, which says why to supervise.)
func TestLastAct_ASIGTERMOrSIGHUPEndsItWithItsLine(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			h := newTV(t)
			p := h.Start("pipe")
			h.Until("the pipe to say the TV is on", func() bool { return strings.Contains(p.Out(), `{"power": "Active"}`) })
			p.Signal(sig)
			if r := p.Wait(); r.Code != -int(sig) || r.Err != "" {
				t.Errorf("beam pipe, stopped: exit %d, %q", r.Code, r.Err)
			}
			h.wantLog(fmt.Sprintf("%s ERROR pipe: exit %d in T: stopped by a signal", part(), 128+int(sig)))
		})
	}
}

// newSilentTV is a home whose TV, living, takes beam's connections and never answers: a command
// for it waits until it's stopped. accepted counts the connections.
func newSilentTV(t *testing.T) (*home, *atomic.Int32) {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t).With("TZ=UTC"), t: t}
	host := contract.Loopback(t, lg.Ports...)
	accepted := &atomic.Int32{}
	for _, port := range lg.Ports[:2] { // ws and wss
		l, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				accepted.Add(1)
				t.Cleanup(func() { c.Close() })
			}
		}()
	}
	h.Config("BEAM_TV=living", `BEAM_TV_living="lg `+host+`"`)
	return h, accepted
}

// A TV command that doesn't catch a SIGINT, a SIGTERM or a SIGHUP itself still ends by it with
// its line, as the bash beam's supervise wrote it (exit 130, 143 or 129): beam play, waiting
// for a TV that never answers.
func TestLastAct_AShortCommandStoppedWhileItWaits(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			h, accepted := newSilentTV(t)
			p := h.Start("play")
			h.Until("beam to connect to the TV", func() bool { return accepted.Load() > 0 })
			p.Signal(sig)
			if r := p.Wait(); r.Code != -int(sig) {
				t.Errorf("beam play, stopped: exit %d, %q", r.Code, r.Err)
			}
			h.wantLog(fmt.Sprintf("%s ERROR play: exit %d in T: stopped by a signal", part(), 128+int(sig)))
		})
	}
}

// The bash beam's TV commands go through beam-core: one that can't run (its interpreter is gone)
// still gets the line, after the warning that it isn't the same Beam's
func TestLastAct_ABeamCoreThatCantRun(t *testing.T) {
	if contract.InGo() {
		t.Skip("the bash beam's: under the Go beam, beam-core runs already")
	}
	h := newTV(t)
	h.File("bin/broken-core", "#!/nonexistent/go\n", 0o755)
	core := h.Path("bin/broken-core")
	const secret = "s3cretT0ken" // what the log's line never has
	r := h.With("BEAM_CORE_BIN="+core).Beam("tv", "youtube", "https://www.youtube.com/watch?v=dQw4w9WgXcQ&token="+secret)
	r.WantMatch(1, "", "(?:beam: warning: [^\\n]* is from a different Beam than [^\\n]*\\n)?beam: an LG, Samsung, Android, Google Cast or HDMI-CEC TV's commands are in beam-core, and "+
		regexp.QuoteMeta(core)+" can't run on this computer; rebuild beam-core: .*\n")
	lines := h.logLines()
	if len(lines) != 1 || !regexp.MustCompile(`^beam ERROR tv youtube: exit 1 in T: .*can't run on this computer`).MatchString(lines[0]) ||
		strings.Contains(lines[0], secret) {
		t.Errorf("the log is %q", lines)
	}
}
