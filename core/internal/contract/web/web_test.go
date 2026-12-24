//go:build linux || darwin

// Package web runs the installed Beam web remote on loopback and drives it over HTTP.
package web

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

const (
	extension = "chrome-extension://abcdefghijklmnopabcdefghijklmnop"
	notJSON   = "rimokon status didn't return its usual JSON"
	tokenFile = "state/beam/web-token"
	logFile   = "state/beam/beam.log"
	launcher  = "install/bin/beam"
)

type object = map[string]any
type headers = map[string]string

var jsonHeader = headers{"Content-Type": "application/json"}

func plus[K comparable, V any](a, b map[K]V) map[K]V {
	c := maps.Clone(a)
	maps.Copy(c, b)
	return c
}

func TestMain(m *testing.M) {
	contract.Main(m, contract.Programs{"web-beam": standIn, "cast": standIn})
}

type call struct {
	Argv []string `json:"argv,omitempty"`
	In   string   `json:"in,omitempty"`
	Pipe string   `json:"pipe,omitempty"`
	PID  int      `json:"pid,omitempty"`
}

// standIn is a separate process invoked in place of beam or cast. It cannot talk to a TV.
// Its app lists, status, and errors are set by the test that owns its scratch home.
func standIn(args []string) int {
	dir := filepath.Join(os.Getenv("HOME"), "stand-in")
	exe := filepath.Base(os.Args[0])
	if exe == "web-beam" {
		exe = "beam"
	}
	argv := append([]string{exe}, args...)
	env := map[string]string{}
	for _, setting := range os.Environ() {
		k, v, _ := strings.Cut(setting, "=")
		env[k] = v
	}
	if err := writeJSON(filepath.Join(dir, "env"), env); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	note := func(c call) {
		data, _ := json.Marshal(c)
		f, err := os.OpenFile(filepath.Join(dir, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			_, err = f.Write(append(data, '\n'))
			f.Close()
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	if len(args) >= 2 && slices.Equal(args[len(args)-2:], []string{"tv", "pipe"}) {
		note(call{Argv: argv, PID: os.Getpid()})
		in := bufio.NewReader(os.Stdin)
		for {
			line, err := in.ReadString('\n')
			if front, rest, ok := strings.Cut(line, " "); ok { // @7:850 key UP
				line = rest
				note(call{Pipe: line})
				if stop, err := os.ReadFile(filepath.Join(dir, "pipe-breaks-at")); err == nil && line == string(stop) {
					return 1
				}
				id, _, _ := strings.Cut(front[1:], ":")
				_, silent := os.Stat(filepath.Join(dir, "pipe-not-sent"))
				fmt.Printf("{\"id\": %s, \"sent\": %t}\n", id, silent != nil)
			}
			if err != nil {
				break
			}
		}
		note(call{Pipe: "closed"})
		return 0
	}
	var stdin []byte
	if slices.Contains(argv, "--stdin") {
		stdin, _ = io.ReadAll(os.Stdin)
	}
	note(call{Argv: argv, In: string(stdin)})
	data, err := os.ReadFile(filepath.Join(dir, "answers"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	var answers map[string]json.RawMessage
	if err := json.Unmarshal(data, &answers); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	answer := answers[strings.Join(argv, " ")]
	var failure struct {
		Fails *string `json:"fails"`
	}
	if json.Unmarshal(answer, &failure) == nil && failure.Fails != nil {
		fmt.Fprintln(os.Stderr, "beam: first\n"+*failure.Fails)
		return 1
	}
	var said string
	if json.Unmarshal(answer, &said) == nil {
		fmt.Println(said)
	} else {
		fmt.Println(string(answer))
	}
	return 0
}

// writeJSON replaces a complete file. Tests read the environment while several stand-ins
// can write it, and the participants reading the answers must never see a partial update.
func writeJSON(path string, v any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".web-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

var buttons = []object{{"id": "netflix", "label": "Netflix"}, {"id": "amazon", "label": "Prime Video"}}

func defaultAnswers() map[string]any {
	return map[string]any{
		"beam status --json --remote-controls": object{"tv": object{"id": "living", "backend": "lg", "on": true}, "tvs": []any{}, "scenes": []any{}},
		"beam tvs --json": []object{
			{"name": "living", "kind": "lg", "host": "127.0.0.20", "current": true},
			{"name": "bedroom", "kind": "lg", "host": "127.0.0.30", "current": false},
		},
		"cast status --json": object{"state": "idle"},
		"beam -t living apps --json": object{"tv": "living", "kind": "lg", "checked": true, "apps": []object{
			{"name": "Netflix", "label": "Netflix", "id": "netflix", "available": true},
			{"name": "Prime", "label": "Prime Video", "id": "amazon", "available": true},
			{"name": "Shahid", "label": "Shahid", "id": "", "available": false, "reason": "not installed"},
		}},
	}
}

const config = "default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.20'\n[tv.bedroom]\nkind = 'lg'\nhost = '127.0.0.30'\n"

type remote struct {
	*contract.Home
	t       *testing.T
	answers map[string]any
	address string
	token   string
	tokens  []string
	proc    *contract.Process
	client  *http.Client
}

func newRemote(t *testing.T) *remote {
	t.Helper()
	h := contract.New(t).With("BEAM_DEBUG=1")
	h.ForbidTools("adb", "avahi-resolve", "cast", "cec-client", "dlna", "sonos", "soco", "tv-screen", "uv")
	h.File("config/beam/config.toml", config, 0o600)
	must(t, os.MkdirAll(h.Path("stand-in"), 0o700))
	transport := &http.Transport{DisableKeepAlives: true}
	w := &remote{
		Home: h, t: t, answers: defaultAnswers(),
		client: &http.Client{
			Transport: transport, Timeout: 25 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	must(t, os.Link(h.Path(launcher), h.Path("install/bin/.saved-beam")))
	w.answer(nil)
	t.Cleanup(w.nothingLeaked)
	return w
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	must(t, err)
	return string(b)
}

func equals(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func jsonEqual(t *testing.T, got, want any) {
	t.Helper()
	// Compare JSON values so integers in an expected literal are compared to numbers
	// that have made a round trip through encoding/json.
	a, err := json.Marshal(got)
	must(t, err)
	b, err := json.Marshal(want)
	must(t, err)
	equals(t, string(a), string(b))
}

// absentHeader distinguishes an omitted header from one sent with an empty value.
func absentHeader(t *testing.T, head http.Header, name string) {
	t.Helper()
	if _, present := head[http.CanonicalHeaderKey(name)]; present {
		t.Errorf("sent header %s, want absent", name)
	}
}

func contains(t *testing.T, value, part string) {
	t.Helper()
	if !strings.Contains(value, part) {
		t.Fatalf("%q does not contain %q", value, part)
	}
}

func lacks(t *testing.T, value, part string) {
	t.Helper()
	if strings.Contains(value, part) {
		t.Fatal("found unexpected text")
	}
}

func (w *remote) answer(overrides map[string]any) {
	w.t.Helper()
	maps.Copy(w.answers, overrides)
	must(w.t, writeJSON(w.Path("stand-in/answers"), w.answers))
}

func (w *remote) standIn() {
	w.t.Helper()
	w.Install("cast")
	w.Install("web-beam")
	// The server finds the installed beam again for each operation.
	w.Home.File("install/bin/.beam-web", "#!/bin/sh\nexec \"$HOME/bin/web-beam\" \"$@\"\n", 0o755)
	must(w.t, os.Rename(w.Path("install/bin/.beam-web"), w.Path(launcher)))
}

func (w *remote) restore() {
	w.t.Helper()
	must(w.t, os.Link(w.Path("install/bin/.saved-beam"), w.Path("install/bin/.beam-web")))
	must(w.t, os.Rename(w.Path("install/bin/.beam-web"), w.Path(launcher)))
}

func (w *remote) calls() []call {
	w.t.Helper()
	b, err := os.ReadFile(w.Path("stand-in/calls"))
	if os.IsNotExist(err) {
		return nil
	}
	must(w.t, err)
	var calls []call
	for len(b) != 0 {
		line, rest, ok := bytes.Cut(b, []byte{'\n'})
		if !ok {
			break // a writer may still be appending a line
		}
		var c call
		must(w.t, json.Unmarshal(line, &c))
		calls = append(calls, c)
		b = rest
	}
	return calls
}

func (w *remote) commands() []call {
	w.t.Helper()
	var commands []call
	for _, c := range w.calls() {
		if len(c.Argv) != 0 && !slices.Contains([]string{"--json", "pipe"}, c.Argv[len(c.Argv)-1]) {
			commands = append(commands, c)
		}
	}
	return commands
}

func (w *remote) lastCommand(argv []string, in string) {
	w.t.Helper()
	c := w.commands()
	if len(c) == 0 {
		w.t.Fatal("no commands ran")
	}
	equals(w.t, c[len(c)-1], call{Argv: argv, In: in})
}

func (w *remote) count(argv ...string) int {
	w.t.Helper()
	count := 0
	for _, c := range w.calls() {
		if slices.Equal(c.Argv, argv) {
			count++
		}
	}
	return count
}

func (w *remote) piped() []string {
	w.t.Helper()
	var lines []string
	for _, c := range w.calls() {
		if c.Pipe != "" {
			lines = append(lines, c.Pipe)
		}
	}
	return lines
}

func (w *remote) pipesRunning() bool {
	w.t.Helper()
	for _, c := range w.calls() {
		if c.PID != 0 && syscall.Kill(c.PID, 0) == nil {
			return true
		}
	}
	return false
}

func (w *remote) nothingLeaked() {
	secrets := append([]string{"s3cret"}, w.tokens...)
	if token, err := os.ReadFile(w.Path(tokenFile)); err == nil && len(bytes.TrimSpace(token)) != 0 {
		secrets = append(secrets, strings.TrimSpace(string(token)))
	}
	log, _ := os.ReadFile(w.Path(logFile))
	for _, secret := range secrets {
		if bytes.Contains(log, []byte(secret)) {
			w.t.Error("private text reached Rimokon's log")
		}
		for _, c := range w.calls() {
			for _, arg := range c.Argv {
				if strings.Contains(arg, secret) {
					w.t.Error("private text reached a command argument")
				}
			}
		}
	}
}

func (w *remote) env() map[string]string {
	w.t.Helper()
	var env map[string]string
	must(w.t, json.Unmarshal([]byte(read(w.t, w.Path("stand-in/env"))), &env))
	return env
}

func (w *remote) scene(names ...string) {
	w.t.Helper()
	must(w.t, os.MkdirAll(w.Path("config/beam/scenes"), 0o700))
	for _, name := range names {
		w.File("config/beam/scenes/"+name, "tv on\n", 0o600)
	}
}

type startWeb struct {
	host        string
	inConfig    bool // the port, and not on the command line
	stub, link  bool
	oneWord     bool // --host=HOST and --port=PORT
	before, env []string
}

func (w *remote) start(opts startWeb) {
	w.t.Helper()
	host := opts.host
	if host == "" {
		host = "127.0.0.1"
	}
	home := w.Home.With(opts.env...)
	w.proc, w.address = home.WebOnFreePort(host, func(port string) *contract.Process {
		args := append(slices.Clone(opts.before), "web", "--host", host)
		if opts.oneWord {
			args = append(slices.Clone(opts.before), "web", "--host="+host)
		}
		switch {
		case opts.inConfig:
			w.File("config/beam/config.toml", config+"[web]\nport = "+port+"\n", 0o600)
		case opts.oneWord:
			args = append(args, "--port="+port)
		default:
			args = append(args, "--port", port)
		}
		var p *contract.Process
		if opts.link {
			// The caller used PATH's symlink, as when a package moves the install.
			p = home.Script("exec beam " + strings.Join(args, " "))
		} else {
			p = home.Start(args...)
		}
		p.CloseInput()
		return p
	})
	w.comesUp()
	if opts.stub {
		w.standIn()
	}
}

// comesUp waits for w.proc to answer at w.address, and keeps its token.
func (w *remote) comesUp() {
	w.t.Helper()
	p := w.proc
	w.t.Cleanup(func() {
		if !p.Ended() {
			p.Signal(syscall.SIGTERM)
		}
		w.Until("web to exit", p.Ended)
		p.Wait()
	})
	w.Within(20*time.Second, "web to answer", func() bool {
		if p.Ended() {
			w.t.Fatalf("web exited before listening with code %d", p.Wait().Code)
		}
		r, err := w.client.Get(w.baseURL() + "/icon.svg")
		if err != nil {
			return false
		}
		r.Body.Close()
		return r.StatusCode == 200
	})
	w.rememberToken()
}

func (w *remote) rememberToken() {
	w.t.Helper()
	w.token = strings.TrimSpace(read(w.t, w.Path(tokenFile)))
	if w.token == "" {
		w.t.Fatal("web did not write a token")
	}
	w.tokens = append(w.tokens, w.token)
}

func (w *remote) stop(sig syscall.Signal) int {
	w.t.Helper()
	w.proc.Signal(sig)
	w.Until("web to exit", w.proc.Ended)
	return w.proc.Wait().Code
}

func (w *remote) baseURL() string { return "http://" + w.address }

type response struct {
	code int
	head http.Header
	body []byte
}

func (r response) object(t *testing.T) object {
	t.Helper()
	kind := r.head.Get("Content-Type")
	if !strings.HasPrefix(kind, "application/json") && kind != "application/manifest+json" {
		t.Fatal("response content type did not declare JSON")
	}
	var j object
	must(t, json.Unmarshal(r.body, &j))
	return j
}

func (r response) want(t *testing.T, code int, j object) {
	t.Helper()
	equals(t, r.code, code)
	jsonEqual(t, r.object(t), j)
}

func (w *remote) req(method, path string, body any, head headers) response {
	w.t.Helper()
	var input io.Reader
	switch v := body.(type) {
	case nil:
	case io.Reader:
		input = v
	case string:
		input = strings.NewReader(v)
	default:
		b, err := json.Marshal(v)
		must(w.t, err)
		input = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, w.baseURL()+path, input)
	if err != nil {
		w.t.Fatalf("invalid %s request: %T", method, err)
	}
	for k, v := range head {
		req.Header.Set(k, v)
	}
	r, err := w.client.Do(req)
	if err != nil {
		w.t.Fatalf("%s request failed: %T", method, err)
	}
	defer r.Body.Close()
	data, err := io.ReadAll(r.Body)
	must(w.t, err)
	return response{r.StatusCode, r.Header, data}
}

func (w *remote) cookie() headers {
	return plus(jsonHeader, headers{"Cookie": "beam_web=" + w.token})
}

func (w *remote) extensionHeaders() headers {
	return plus(jsonHeader, headers{"Origin": extension, "X-Beam-Token": w.token})
}

func (w *remote) api(action string, body object) object {
	w.t.Helper()
	if body == nil {
		body = object{}
	}
	r := w.req("POST", "/api/"+action, body, w.cookie())
	equals(w.t, r.code, 200)
	j := r.object(w.t)
	equals(w.t, len(j), 3)
	for _, key := range []string{"ok", "error", "data"} {
		if _, ok := j[key]; !ok {
			w.t.Fatalf("no %q in response", key)
		}
	}
	return j
}

func (w *remote) accepted(action string, body object) object {
	w.t.Helper()
	j := w.api(action, body)
	equals(w.t, j["ok"], true)
	return j
}

func (w *remote) refused(action string, body object) string {
	w.t.Helper()
	before := w.commands()
	r := w.req("POST", "/api/"+action, body, w.cookie())
	equals(w.t, r.code, 400)
	j := r.object(w.t)
	equals(w.t, len(j), 2)
	equals(w.t, j["ok"], false)
	equals(w.t, w.commands(), before)
	return j["error"].(string)
}

func (w *remote) status() object {
	w.t.Helper()
	// A command expires the status cache.
	w.accepted("cast", object{"cmd": "pause"})
	return w.accepted("status", nil)["data"].(object)
}

func (w *remote) statusWithApps() object {
	w.t.Helper()
	var s object
	w.Until("the app buttons", func() bool {
		s = w.status()
		apps, _ := s["apps"].([]any)
		return len(apps) != 0
	})
	return s
}

func (w *remote) raw(text string, timeout time.Duration) string {
	w.t.Helper()
	c, err := net.DialTimeout("tcp", w.address, 5*time.Second)
	must(w.t, err)
	defer c.Close()
	must(w.t, c.SetDeadline(time.Now().Add(timeout)))
	_, err = io.WriteString(c, text)
	must(w.t, err)
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		must(w.t, err)
	}
	return line
}

func (w *remote) port() string {
	_, port, _ := net.SplitHostPort(w.address)
	return port
}

func (w *remote) logMatches(pattern string) {
	w.t.Helper()
	if !regexp.MustCompile(pattern).MatchString(read(w.t, w.Path(logFile))) {
		w.t.Fatalf("log does not match %s", pattern)
	}
}

func successful(data any) object { return object{"ok": true, "error": "", "data": data} }
func failed(why string) object   { return object{"ok": false, "error": why} }

func asJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func signalCode(code int) string {
	if code < 0 {
		code = 128 - code
	}
	return strconv.Itoa(code)
}
