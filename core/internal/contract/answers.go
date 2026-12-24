//go:build linux || darwin

package contract

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

// answersName is this test binary as the program that runs a command on a terminal of its own
// and answers what it asks (Answer), for a run that can't be a Terminal: one in a lab.
const answersName = "beam-contract-on-a-terminal"

// Answer is what's done once After has shown on the terminal, since the last answer:
//   - Type: typed, and Enter, unless it's a key alone ("\x03" Ctrl-C, "\x04" the end of input);
//   - Signal: the command, and what it runs, get it;
//   - Twice: that key or signal, and again 0.3 s later;
//   - Close: the terminal is closed, and SIGHUP comes 0.3 s later, as some send it themselves;
//     nothing more is shown;
//   - ShownAt: typed, and Enter: what ShownKey of the JSON at that URL has, once it has
//     something (the code a simulated TV shows).
type Answer struct {
	After    string
	Type     string
	Signal   syscall.Signal
	Twice    bool
	Close    bool
	ShownAt  string
	ShownKey string

	// WrongChecksum flips a checksum digit in the simulator's six-digit hex code.
	WrongChecksum bool
}

// OnATerminal runs beam in the lab on a terminal of its own, with these devices on its
// network, and gives these answers: what the terminal showed is in Out ("\r\n" as "\n"), and
// the exit code is 128 and the signal for one that ended it. Each question may take 60 s to
// come, counted from the answer before it, however long they all take; one that never comes
// ends the run then, with exit 97 and the question in Err.
func (n *Network) OnATerminal(h *Home, devices []Device, answers []Answer, args ...string) *LabResult {
	h.t.Helper()
	return n.RunOnATerminal(h, devices, answers, append([]string{"beam"}, args...)...)
}

// RunOnATerminal is OnATerminal for argv, which is as Run's.
func (n *Network) RunOnATerminal(h *Home, devices []Device, answers []Answer, argv ...string) *LabResult {
	h.t.Helper()
	b, err := json.Marshal(answers)
	h.must(err)
	os.Remove(h.Path("bin", answersName))
	h.must(os.Symlink(run.self, h.Path("bin", answersName)))
	path := argv[0]
	switch {
	case path == "beam":
		path = h.Path("install/bin/rimokon") // (as beam it would say on the terminal that it has another name)
	case !filepath.IsAbs(path):
		path = h.Path("bin", path)
	}
	// Each question may take its whole wait: the run's limit is on top of those
	wait := questionsTime(len(answers), questionWaitIn(h.env))
	r := n.run(h, devices, wait, append([]string{answersName, string(b), path}, argv[1:]...))
	r.what = strings.Join(argv, " ") + " (on a terminal)"
	return r
}

// OnATerminal runs beam on a terminal of its own, out of a lab, and gives these answers, as
// Network.OnATerminal does.
func (h *Home) OnATerminal(answers []Answer, args ...string) *Result {
	h.t.Helper()
	b, err := json.Marshal(answers)
	h.must(err)
	os.Remove(h.Path("bin", answersName))
	h.must(os.Symlink(run.self, h.Path("bin", answersName)))
	return h.start("beam "+strings.Join(args, " ")+" (on a terminal)",
		append([]string{h.Path("bin", answersName), string(b), h.Path("install/bin/rimokon")}, args...), files{}).Wait()
}

// questionWait is how long the answers program waits for each question (60 s when unset): a
// test of that limit sets it shorter.
const questionWait = "RIMOKON_CONTRACT_QUESTION_WAIT"

// questionsMax is the most the questions may add to a run's limit.
const questionsMax = 24 * time.Hour

// questionsTime is how long n questions may take, each its wait, and at most questionsMax.
func questionsTime(n int, each time.Duration) time.Duration {
	if n <= 0 {
		return 0
	}
	if each > questionsMax/time.Duration(n) {
		return questionsMax
	}
	return time.Duration(n) * each
}

// questionWaitIn is the wait for each question that env gives the answers program.
func questionWaitIn(env map[string]string) time.Duration {
	if d, err := time.ParseDuration(env[questionWait]); err == nil && d > 0 {
		return d
	}
	return 60 * time.Second
}

// onATerminal is the program: on_a_terminal.py's, in Go. A SIGTERM (the lab's, at a run's
// limit) ends its command, and it says what the terminal had shown and what it waited for.
func onATerminal(args []string) int {
	var answers []Answer
	if len(args) < 2 || json.Unmarshal([]byte(args[0]), &answers) != nil {
		fmt.Fprintln(os.Stderr, answersName+": usage: '[answers as JSON]' command...")
		return 2
	}
	master, tty, err := openPTY()
	if err != nil {
		fmt.Fprintln(os.Stderr, answersName+":", err)
		return 2
	}
	cmd := exec.Command(args[1], args[2:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true} // the terminal is its own
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, answersName+":", err)
		return 2
	}
	tty.Close()
	pid := cmd.Process.Pid
	ended := make(chan struct{})
	go func() { cmd.Wait(); close(ended) }()

	data := make(chan []byte)
	go func() { // what the terminal shows, until its command has gone
		defer close(data)
		b := make([]byte, 65536)
		for {
			n, err := master.Read(b)
			if n > 0 {
				data <- bytes.Clone(b[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	var shown []byte
	wait := questionWaitIn(map[string]string{questionWait: os.Getenv(questionWait)})
	since, end := 0, time.Now().Add(wait)
	closed, stopped := false, make(chan os.Signal, 1)
	signal.Notify(stopped, syscall.SIGTERM)
	waitedFor := func() string {
		if len(answers) > 0 {
			return fmt.Sprintf("%q", answers[0].After)
		}
		return "the command to end"
	}
reading:
	for !closed {
		select {
		case b, ok := <-data:
			if !ok {
				break reading
			}
			shown = append(shown, b...)
			if len(answers) > 0 && bytes.Contains(shown[since:], []byte(answers[0].After)) {
				a := answers[0]
				answers = answers[1:]
				since = len(shown)
				end = time.Now().Add(wait) // the next question has its own time, as has the end
				closed = give(a, pid, master, func(wait time.Duration) {
					for until := time.After(wait); ; {
						select {
						case b, ok := <-data:
							if !ok {
								<-until
								return
							}
							shown = append(shown, b...)
						case <-until:
							return
						}
					}
				})
			}
		case <-time.After(time.Until(end)):
			break reading
		case <-stopped:
			syscall.Kill(-pid, syscall.SIGKILL)
			<-ended
			os.Stdout.Write(bytes.ReplaceAll(shown, []byte("\r\n"), []byte("\n")))
			fmt.Fprintf(os.Stderr, "%s: stopped while it waited for %s\n", answersName, waitedFor())
			return 128 + int(syscall.SIGTERM)
		}
	}
	select { // it may go on after its terminal is closed: that has the same time
	case <-ended:
	case <-time.After(time.Until(end)):
		syscall.Kill(-pid, syscall.SIGKILL)
		<-ended
	case <-stopped:
		syscall.Kill(-pid, syscall.SIGKILL)
		<-ended
		os.Stdout.Write(bytes.ReplaceAll(shown, []byte("\r\n"), []byte("\n")))
		fmt.Fprintf(os.Stderr, "%s: stopped while it waited for %s\n", answersName, waitedFor())
		return 128 + int(syscall.SIGTERM)
	}
	os.Stdout.Write(bytes.ReplaceAll(shown, []byte("\r\n"), []byte("\n")))
	if len(answers) > 0 {
		fmt.Fprintf(os.Stderr, "%s: it never asked %q\n", answersName, answers[0].After)
		return 97
	}
	if ws := cmd.ProcessState.Sys().(syscall.WaitStatus); ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return cmd.ProcessState.ExitCode()
}

// give gives the answer, with show taking in what the terminal shows for a while; and says
// whether the terminal is closed now.
func give(a Answer, pid int, master *os.File, show func(time.Duration)) bool {
	once := func() {
		switch {
		case a.Signal != 0:
			syscall.Kill(-pid, a.Signal) // and what it runs, as a closed terminal does
		case a.ShownAt != "":
			shown := shownAt(a.ShownAt, a.ShownKey)
			if a.WrongChecksum {
				code, err := hex.DecodeString(shown)
				if err != nil || len(code) != 3 {
					fmt.Fprintf(os.Stderr, "%s: %s at %s isn't a six-digit hex code\n", answersName, a.ShownKey, a.ShownAt)
					os.Exit(96)
				}
				code[0] ^= 0x10
				shown = strings.ToUpper(hex.EncodeToString(code))
			}
			master.WriteString(shown + "\n")
		case a.Type == "\x03" || a.Type == "\x04":
			master.WriteString(a.Type)
		default:
			master.WriteString(a.Type + "\n")
		}
	}
	switch {
	case a.Close:
		master.Close()
		time.Sleep(300 * time.Millisecond)
		syscall.Kill(-pid, syscall.SIGHUP)
		return true
	case a.Twice:
		for range 2 {
			once()
			show(300 * time.Millisecond)
		}
	default:
		once()
	}
	return false
}

// shownAt is what key of the JSON at url has, once there's something there (10 s at most).
func shownAt(url, key string) string {
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: netdial.Dialer{}.DialContext}}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		req, _ := http.NewRequestWithContext(context.Background(), "GET", url, nil)
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		var got map[string]any
		err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&got)
		resp.Body.Close()
		if s, ok := got[key].(string); err == nil && ok && s != "" {
			return s
		}
	}
	fmt.Fprintf(os.Stderr, "%s: nothing in %s at %s\n", answersName, key, url)
	os.Exit(96)
	return ""
}
