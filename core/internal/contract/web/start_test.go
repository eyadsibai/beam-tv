//go:build linux || darwin

package web

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestNothingAboutTheTVAndTheSpeakerItStartedWith(t *testing.T) {
	w := newRemote(t)
	stale := headers{"BEAM_TV_KIND": "stale", "BEAM_TV_HOST": "127.0.0.9", "BEAM_SONOS_HOST": "127.0.0.9", "BEAM_SPEAKER_KIND": "127.0.0.9", "BEAM_SPEAKER_OPTS": "127.0.0.9"}
	var env []string
	for k, v := range stale {
		env = append(env, k+"="+v)
	}
	w.start(startWeb{stub: true, env: env})
	w.api("power", object{"on": true})
	child := w.env()
	for k := range stale {
		if _, ok := child[k]; ok {
			t.Errorf("stale %s was passed to rimokon", k)
		}
	}
}

func TestAnUpdateThatMovesBeam(t *testing.T) {
	w := newRemote(t)
	w.start(startWeb{stub: true, link: true})
	link := w.Path("bin/beam")
	must(t, os.Rename(w.Path("install"), w.Path("install-2")))
	must(t, os.Remove(link))
	must(t, os.Symlink(w.Path("install-2/bin/beam"), link))
	w.accepted("power", object{"on": true})
	w.lastCommand([]string{"beam", "tv", "on"}, "")
}

func TestItKeepsToItsTVAndSpeaker(t *testing.T) {
	w := newRemote(t)
	options := []string{"-t", "bedroom", "-s", "heos:127.0.0.50"}
	w.start(startWeb{stub: true, before: options})
	pin := append([]string{"beam"}, options...)
	w.api("media", object{"cmd": "play"})
	w.lastCommand(slices.Concat(pin, []string{"tv", "play"}), "")
	equals(t, w.env()["BEAM_TV"], "bedroom")
	equals(t, w.api("status", nil)["data"].(object)["pinned"], true)
	equals(t, w.refused("use", object{"tv": "living"}), "this page is pinned to bedroom (rimokon -t)")
	const why = "this rimokon web is pinned to bedroom (rimokon -t)"
	equals(t, w.refused("link", object{"url": "https://a/", "all": true}), why)
	h := plus(jsonHeader, headers{"X-Beam-Token": w.token})
	for _, extra := range []object{{"tv": "living"}, {"all": true}} {
		r := w.req("POST", "/cast", plus(object{"url": "https://a/"}, extra), h)
		equals(t, r.code, 400)
		equals(t, r.object(t)["error"], why)
	}
	w.answer(object{strings.Join(slices.Concat(pin, []string{"tvs", "--json"}), " "): w.answers["beam tvs --json"]})
	for _, extra := range []object{nil, {"tv": "bedroom"}} {
		r := w.req("POST", "/cast", plus(object{"url": "https://a/"}, extra), h)
		equals(t, r.code, 200)
		jsonEqual(t, r.object(t)["data"], object{"tv": "bedroom", "mode": "now"})
		w.lastCommand(slices.Concat(pin, []string{"cast", "play", "--stdin"}), "https://a/\n")
	}
	equals(t, w.req("GET", "/tvs", nil, h).object(t)["data"].(object)["pinned"], "bedroom")
}

func TestWhatItPrints(t *testing.T) {
	w := newRemote(t)
	w.start(startWeb{})
	said := "\nOpen this on your phone (on the same Wi-Fi):\n\n  " + w.baseURL() + "/?t=" + w.token + "\n\n" +
		"Keep the link to yourself: it's the key to the remote. On the phone, add the page to\n" +
		"the home screen. To send pages from a browser, paste it into the Send to TV extension.\n" +
		"\x60rimokon web --new-token\x60 signs every phone and browser out. Ctrl+C stops it.\n\n"
	w.Until("all of the startup text", func() bool { return w.proc.Out() == said })
	equals(t, w.proc.Err(), "")
}

// The options in one word each, as argparse takes them too.
func TestTheHostAndPortInOneWord(t *testing.T) {
	w := newRemote(t)
	w.start(startWeb{oneWord: true})
	w.Until("the link", func() bool { return strings.Contains(w.proc.Out(), "  "+w.baseURL()+"/?t="+w.token+"\n") })
	equals(t, w.proc.Err(), "")
}

func TestAQRCodeAndTheFirewall(t *testing.T) {
	w := newRemote(t)
	must(t, os.Mkdir(w.Path("qr"), 0o700))
	w.Stub("qrencode", "echo \"$*\" >\"$HOME/qr/argv\"; cat >\"$HOME/qr/stdin\"; echo QR-CODE")
	w.Stub("ufw", "exit 0")
	w.Stub("systemctl", "[ \"$*\" = 'is-active -q ufw' ]")
	w.start(startWeb{})
	end := "Ctrl+C stops it."
	if runtime.GOOS == "linux" {
		end = "sudo ufw allow"
	}
	w.Until("the startup text", func() bool { return strings.Contains(w.proc.Out(), end) })
	out := w.proc.Out()
	equals(t, w.proc.Err(), "")
	if !strings.Contains(out, "QR-CODE\n") {
		t.Fatal("startup text is missing the QR code")
	}
	equals(t, read(t, w.Path("qr/argv")), "-t ANSIUTF8 -m 2\n")
	if read(t, w.Path("qr/stdin")) != w.baseURL()+"/?t="+w.token {
		t.Fatal("qrencode did not receive the link on stdin")
	}
	if runtime.GOOS == "linux" {
		hint := "The firewall (ufw) is on. If the phone can't open the page, allow your network, e.g.\n" +
			"  sudo ufw allow from 192.168.1.0/24 to any port " + w.port() + " proto tcp\n"
		if !strings.Contains(out, hint) {
			t.Fatal("startup text is missing the firewall hint")
		}
	} else {
		lacks(t, out, "ufw")
	}
}

func TestThePortFromTheConfig(t *testing.T) {
	w := newRemote(t)
	address := freeAddress(t, "127.0.0.1")
	_, port, err := net.SplitHostPort(address)
	must(t, err)
	w.File("config/beam/config.toml", config+"[web]\nport = "+port+"\n", 0o600)
	w.start(startWeb{address: address})
	w.Until("the startup text", func() bool { return strings.Contains(w.proc.Out(), "Ctrl+C stops it.") })
	equals(t, w.proc.Err(), "")
}

func TestIPv6(t *testing.T) {
	l, err := net.Listen("tcp6", "[::1]:0")
	contract.Need(t, err == nil, fmt.Sprintf("IPv6 loopback unavailable: %v", err))
	must(t, l.Close())
	w := newRemote(t)
	w.start(startWeb{host: "::1"})
	w.Until("the IPv6 link", func() bool { return strings.Contains(w.proc.Out(), "  http://[::1]:"+w.port()+"/?t=") })
	w.Until("the startup text", func() bool { return strings.Contains(w.proc.Out(), "Ctrl+C stops it.") })
	equals(t, w.proc.Err(), "")
}

func TestAPortThatIsTaken(t *testing.T) {
	w := newRemote(t)
	must(t, os.MkdirAll(filepath.Dir(w.Path(tokenFile)), 0o700))
	const token = "the-key-the-phones-have-now\n"
	w.File(tokenFile, token, 0o600)
	for _, c := range []struct {
		name string // the program's: what it says starts with it
		args []string
	}{{"beam", nil}, {"rimokon", []string{"--new-token"}}} {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		must(t, err)
		defer l.Close()
		address := l.Addr().String()
		_, port, err := net.SplitHostPort(address)
		must(t, err)
		p := w.Run(c.name, append([]string{"web", "--host", "127.0.0.1", "--port", port}, c.args...)...)
		equals(t, p.Code, 1)
		if p.Out != "" || p.Err != c.name+" web: can't listen on "+address+" (Address already in use); try --port\n" {
			t.Fatal("unexpected output for an occupied port")
		}
		if read(t, w.Path(tokenFile)) != token {
			t.Fatal("the existing key was replaced")
		}
	}
	contains(t, read(t, w.Path(logFile)), "web: exit 1 in ")
}

func TestATVThatIsNotThere(t *testing.T) {
	w := newRemote(t)
	p := w.Beam("-t", "nope", "web")
	equals(t, p.Code, 2)
	equals(t, p.Out, "")
	contains(t, p.Err, "no TV called 'nope'")
}

func TestTheHelpAndWrongOptions(t *testing.T) {
	w := newRemote(t).With("COLUMNS=80")
	const usage = "usage: rimokon web [-h] [--host HOST] [--port PORT] [--new-token]\n"
	p := w.Beam("web", "--help")
	equals(t, p.Code, 0)
	equals(t, p.Err, "")
	for _, words := range []string{usage, "--new-token", "extension/README.md"} {
		contains(t, p.Out, words)
	}
	for _, tc := range []struct {
		args []string
		why  string
	}{
		{[]string{"--port", "x"}, "argument --port: invalid int value: 'x'"},
		{[]string{"--port"}, "argument --port: expected one argument"},
		{[]string{"now"}, "unrecognized arguments: now"},
	} {
		for _, name := range []string{"beam", "rimokon"} { // the usage has the new name; the error, the one that was run
			w.Run(name, append([]string{"web"}, tc.args...)...).Want(2, "", usage+name+" web: error: "+tc.why+"\n")
		}
	}
}

func TestHowItEnds(t *testing.T) {
	for _, tc := range []struct {
		sig  syscall.Signal
		code int
	}{{syscall.SIGINT, 0}, {syscall.SIGTERM, -int(syscall.SIGTERM)}} {
		t.Run(tc.sig.String(), func(t *testing.T) {
			w := running(t)
			w.status()
			w.api("key", object{"key": "up"})
			w.Until("the pipe", func() bool { return slices.Contains(w.piped(), "key UP\n") })
			equals(t, w.stop(tc.sig), tc.code)
			w.logMatches(" INFO \\[\\d+\\] web: exit " + signalCode(tc.code) + " in ")
			lacks(t, read(t, w.Path(logFile)), " ERROR ")
			w.Within(5*time.Second, "the pipe to exit", func() bool { return !w.pipesRunning() })
		})
	}
}

func TestItsEnvIsWholeWhileOtherRunsWriteIt(t *testing.T) {
	w := newRemote(t)
	w.standIn()
	// Each writer writes once, then waits until the reader has seen the file before writing the
	// rest: the reader sees it at least twice, the writers' end coming after its first look
	var writers []*contract.Process
	for range 4 {
		p := w.Script(`beam status --json >/dev/null || exit
while [ ! -e "$HOME/seen" ]; do sleep 0.01; done
for i in $(seq 2 30); do rimokon status --json >/dev/null || exit; done`)
		p.CloseInput()
		writers = append(writers, p)
	}
	var count int
	w.Within(15*time.Second, "the environment writers", func() bool {
		b, err := os.ReadFile(w.Path("stand-in/env"))
		if os.IsNotExist(err) {
			return false
		}
		must(t, err)
		if !json.Valid(b) {
			t.Fatal("a reader saw a partial environment")
		}
		count++
		if count == 1 {
			w.File("seen", "", 0o600)
			return false
		}
		return !slices.ContainsFunc(writers, func(p *contract.Process) bool { return !p.Ended() })
	})
	if count < 2 {
		t.Fatal("could not observe repeated environment writes")
	}
	for _, p := range writers {
		p.Wait().Want(0, "", "")
	}
}

func TestMediaIsForTheCurrentTVOrTheOneItIsTold(t *testing.T) {
	for _, options := range [][]string{nil, {"-t", "bedroom"}} {
		name := "current"
		if len(options) > 0 {
			name = "pinned"
		}
		t.Run(name, func(t *testing.T) {
			w := newRemote(t)
			w.start(startWeb{stub: true, before: options})
			equals(t, w.status()["pinned"], len(options) != 0)
			w.api("media", object{"cmd": "play"})
			w.lastCommand(slices.Concat([]string{"beam"}, options, []string{"tv", "play"}), "")
			env := w.env()
			_, noCore := env["BEAM_NO_CORE"]
			equals(t, noCore, false)
			_, ok := env["BEAM_WEB_NO_CORE"]
			equals(t, ok, false)
		})
	}
}

func TestALineARequestAndWhatThePageSays(t *testing.T) {
	w := running(t)
	w.req("GET", "/?t="+w.token, nil, nil)
	w.req("GET", "/films/s3cret?x=s3cret", nil, nil)
	w.req("POST", "/api/s3cret", "{}", w.cookie())
	w.req("POST", "/api/key?s3cret", "{}", jsonHeader)
	w.api("type", object{"text": "s3cret"})
	for _, message := range []any{
		"TypeError at https://example.com/s3cret",
		"RangeError: \"s3cret " + strings.Repeat("x", 400) + "\" at the end",
		"SyntaxError: “s3cret " + strings.Repeat("y", 50),
		"it isn't s3-x", 5,
	} {
		w.api("log", object{"message": message})
	}
	w.req("POST", "/api/log", object{"message": "not signed in"}, jsonHeader)
	for _, line := range []string{
		"web DEBUG \\[\\d+\\] GET / 303 in \\d+\\.\\d\\ds from 127\\.0\\.0\\.1\n", "web DEBUG \\[\\d+\\] GET \\(a path\\) 404 in ",
		"web WARN \\[\\d+\\] POST \\(a path\\) 400 in ", "web INFO \\[\\d+\\] POST /api/type 200 in ",
		"web INFO \\[\\d+\\] POST /api/key 403 in ", "web-page WARN \\[\\d+\\] TypeError at the link\n",
		"web-page WARN \\[\\d+\\] RangeError: \"…\" at the end\n", "web-page WARN \\[\\d+\\] SyntaxError: “…",
		"web-page WARN \\[\\d+\\] it isn't s3-x\n",
	} {
		w.logMatches(line)
	}
	lacks(t, read(t, w.Path(logFile)), "not signed in")
}

func TestRequestsTooBrokenToAnswerGetOneLine(t *testing.T) {
	w := running(t)
	for range 3 {
		for _, tc := range []struct{ request, code string }{
			{"GET / HTTP/9.9\r\n\r\n", "505"}, {"GARBAGE\r\n\r\n", "400"},
			{"GET /" + strings.Repeat("a", 90000) + "?t=s3cret HTTP/1.1\r\n\r\n", "431"},
		} {
			line := strings.Fields(w.raw(tc.request, 10*time.Second))
			if len(line) < 2 {
				t.Fatalf("invalid HTTP response line: %v", line)
			}
			equals(t, line[1], tc.code)
		}
	}
	pattern := regexp.MustCompile(" web WARN \\[\\d+\\] - - (\\d+) in \\d+\\.\\d\\ds from 127\\.0\\.0\\.1$")
	var codes []string
	for _, line := range strings.Split(read(t, w.Path(logFile)), "\n") {
		if strings.Contains(line, " web ") && strings.Contains(line, " - - ") {
			m := pattern.FindStringSubmatch(line)
			if len(m) != 2 {
				t.Fatalf("malformed HTTP log line: %q", line)
			}
			codes = append(codes, m[1])
		}
	}
	slices.Sort(codes)
	equals(t, codes, []string{"400", "431", "505"})
}
