//go:build linux || darwin

package mcp

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func waitForExit(h *contract.Home, pid int) {
	h.Within(10*time.Second, "the cancelled command to exit", func() bool {
		return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	})
}

func tryReusedID(t *testing.T, f *fixture, c *client, id int) {
	t.Helper()
	f.Within(8*time.Second, "the cancelled request ID to become available", func() bool {
		c.sendRequest(id, "tools/call", tool("status", nil))
		r := c.recv()
		if r.Result != nil {
			same(t, r.Result["isError"], false)
			return true
		}
		wantError(t, r, -32600)
		return false
	})
}

func TestCancelStopsTheRestOfAPowerOnCall(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	const id = 77
	f.hold("tv", "on")
	c.sendRequest(id, "tools/call", tool("power_on", object{"wait": true}))
	f.waitCalls(1, "tv", "on")
	c.sendRequest(id, "tools/call", tool("status", nil))
	wantError(t, c.recv(), -32600)
	c.notify("notifications/cancelled", object{"requestId": id})
	c.ping()
	tryReusedID(t, f, c, id)
	for _, argv := range f.calls() {
		if strings.Join(argv, " ") == "wait-tv 40" {
			t.Error("the cancelled power-on call proceeded to wait-tv")
		}
	}
}

func TestAtMostFourCallsRunAtOnce(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	f.hold("movie")
	for i := range 4 {
		c.sendRequest(fmt.Sprintf("s%d", i), "tools/call", tool("run_scene", object{"name": "movie"}))
	}
	f.waitCalls(4, "movie")
	r := c.call("status", nil)
	same(t, r["isError"], true)
	if text := content(t, r); !strings.Contains(text, "busy") {
		t.Errorf("the fifth concurrent call returned %q, want busy", text)
	}
	c.ping()
	for i := range 4 {
		c.notify("notifications/cancelled", object{"requestId": fmt.Sprintf("s%d", i)})
	}
	f.Until("tools to run again after cancelling all four calls", func() bool {
		return c.call("status", nil)["isError"] == false
	})
}

func TestCancelStopsTheTVLookupToo(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	const id = 5
	f.hold("tvs", "--json")
	c.sendRequest(id, "tools/call", tool("status", object{"tv": "bedroom"}))
	f.waitCalls(1, "tvs", "--json")
	c.notify("notifications/cancelled", object{"requestId": id})
	must(t, os.Remove(f.Path("slow-command")))
	tryReusedID(t, f, c, id)
	for _, argv := range f.calls() {
		if strings.Join(argv, " ") == "-t bedroom status --json" {
			t.Error("the cancelled lookup proceeded to the selected TV")
		}
	}
}

func TestStartedForATVAndSpeaker(t *testing.T) {
	t.Parallel()
	for _, byEnv := range []bool{false, true} {
		t.Run(fmt.Sprintf("environment=%t", byEnv), func(t *testing.T) {
			f := newFixture(t)
			h := f.Home
			options := []string{"-t", "bedroom", "-s", "arc"}
			if byEnv {
				h = h.With("BEAM_TV=bedroom", "BEAM_SPEAKER=arc")
				options = nil
			}
			c := f.launch(h, options...)
			c.ping()
			f.standIn()
			c.ok("volume", object{"action": "up"})
			f.last("-t", "bedroom", "-s", "arc", "vol", "up")
			c.ok("volume", object{"action": "up", "tv": "living_room"})
			f.last("-t", "living_room", "-s", "arc", "vol", "up")
		})
	}
}

func TestTVNameBeforeMCP(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.1'\n[tv.bedroom]\nkind = 'lg'\nhost = '127.0.0.2'\n")
	c := f.client("bed")
	c.ok("power_off", nil)
	f.last("-t", "bedroom", "tv", "off")
}

func TestTVNamedInCallBeatsOneThatIsGone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.client("-t", "gone")
	r := c.call("status", nil)
	same(t, r["isError"], true)
	if got := content(t, r); !strings.Contains(got, "no TV called 'gone'") {
		t.Errorf("MCP error did not describe the selected TV: %q", got)
	}
	c.ok("status", object{"tv": "bedroom"})
	f.last("-t", "bedroom", "status", "--json")
}

func TestStartsWithABrokenConfig(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.ConfigTOML("if then (")
	f.client().ok("list_tvs", nil)
}

func TestOneRequestThenEOFStillGetsTheReply(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.ConfigTOML("[tv.a]\nkind = 'lg'\nhost = '127.0.0.1'\n")
	msg := string(encode(t, object{"jsonrpc": rpcVersion, "id": 1, "method": "tools/call", "params": object{"name": "list_tvs"}}))
	for _, suffix := range []string{"\n", ""} {
		r := f.Input(msg + suffix).Beam("mcp")
		line := strings.TrimSuffix(r.Out, "\n")
		if r.Code != 0 || r.Err != "" || strings.Contains(line, "\n") {
			t.Fatalf("want exactly one successful reply before EOF: %+v", r)
		}
		var ans reply
		decode(t, []byte(line), &ans)
		var tvs []object
		decode(t, []byte(content(t, ans.Result)), &tvs)
		same(t, tvs, []object{{"name": "a", "kind": "lg", "host": "127.0.0.1", "current": true}})
	}
}

func TestMCPHelpAndExtraArguments(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := f.With("COLUMNS=80").Beam("mcp", "--help")
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("mcp --help: %+v", r)
	}
	for _, phrase := range []string{"usage: rimokon mcp [-h]\n", "MCP server", "`rimokon` with the argument", "youtube_play"} {
		if !strings.Contains(r.Out, phrase) {
			t.Errorf("mcp --help omitted %q: %s", phrase, r.Out)
		}
	}
	for _, name := range []string{"beam", "rimokon"} {
		f.With("COLUMNS=80").Run(name, "mcp", "serve").Want(2, "", "usage: rimokon mcp [-h]\n"+name+" mcp: error: unrecognized arguments: serve\n")
	}
}

// Started by hand, in a terminal, it says what it is.
func TestMCPInATerminal(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, name := range []string{"beam", "rimokon"} {
		tm := f.OutputTerminal(name, "mcp")
		tm.Type("\x04") // the end of its input
		r := tm.End()
		if want := name + " mcp: this is an MCP server: an AI app starts it and talks to it on stdin. See rimokon mcp --help.\n"; r.Code != 0 || r.Err != want {
			t.Errorf("%s mcp: exit %d, stderr %q, want %q", name, r.Code, r.Err, want)
		}
	}
}

func TestMCPLogRecordsTheCommandWithoutPrivateArguments(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := f.client()
	for _, tt := range []struct {
		name string
		args object
	}{
		{"cast", object{"source": f.Path("zanzibar/film.mkv")}},
		{"youtube_search", object{"query": "zanzibar"}},
		{"type_text", object{"text": "zanzibar"}},
		{"run_scene", object{"name": "zanzibar"}},
		{"cast", object{"source": "https://example.com/zanzibar"}},
		{"zanzibar", nil},
	} {
		c.request("tools/call", tool(tt.name, tt.args))
	}
	c.p.Write("zanzibar\n")
	wantError(t, c.recv(), -32700)
	c.p.CloseInput()
	r := c.p.Wait()
	b, err := os.ReadFile(f.Path("state/beam/beam.log"))
	must(t, err)
	if r.Code != 0 || !regexp.MustCompile(` beam INFO \[\d+\] mcp: exit 0 in \d+\.\d\ds \(tv `).Match(b) {
		t.Errorf("MCP log omitted successful exit: %s", b)
	}
	if strings.Contains(string(b)+r.Err, "zanzibar") {
		t.Error("a private argument reached the log or stderr")
	}
}

func TestSignalEndsMCP(t *testing.T) {
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			f := newFixture(t)
			c := f.launch(f.Home)
			c.ping()
			c.p.Signal(sig)
			if r := c.p.Wait(); r.Code != -int(sig) {
				t.Errorf("MCP did not exit via %s: %+v", sig, r)
			}
			b, err := os.ReadFile(f.Path("state/beam/beam.log"))
			must(t, err)
			pattern := fmt.Sprintf(` beam INFO \[\d+\] mcp: exit %d in .*: stopped by a signal\n`, 128+sig)
			if !regexp.MustCompile(pattern).Match(b) || strings.Contains(string(b), " ERROR ") {
				t.Errorf("log for %s: %s", sig, b)
			}
		})
	}
}

func TestAppThatStopsReadingEndsMCP(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p := f.Unread("mcp")
	p.Write(`{"jsonrpc":"2\u002e0","id":1,"method":"ping"}` + "\n")
	p.Wait().Want(128+int(syscall.SIGPIPE), "", "")
	p.CloseInput()
}

func TestMCPFollowsLauncherWhenAnUpdateMovesIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	c := startClient(t, f.Home, f.Script("exec beam mcp"))
	c.ping()
	f.standIn()
	same(t, c.ok("power_on", nil), "ok: tv on")
	must(t, os.Rename(f.Path("install"), f.Path("install-2")))
	r := c.call("power_on", nil)
	same(t, r["isError"], true)
	if got := content(t, r); !strings.Contains(got, "No such file or directory") {
		t.Errorf("while updating the launcher: %q", got)
	}
	must(t, os.Remove(f.Path("bin/beam")))
	must(t, os.Symlink(f.Path("install-2/bin/beam"), f.Path("bin/beam")))
	same(t, c.ok("power_on", nil), "ok: tv on")
}

func realLG(t *testing.T, f *fixture, current string) *contract.Sim {
	t.Helper()
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	f.ConfigTOML("default = '" + (current) + "'\n[tv.living]\nkind = 'lg'\nhost = '" + (sim.Host()) + "'\n[tv.bedroom]\nkind = 'lg'\nhost = '127.0.0.9'\n")
	if r := f.Beam("-t", "living", "tv", "status"); r.Code != 0 { // a person pairs it: an app's calls don't
		t.Fatalf("tv status, to pair: exit %d %q", r.Code, r.Err)
	}
	return sim
}

func TestRealBeamListsTVsSetsVolumeAndCastsAFile(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sim := realLG(t, f, "living")
	f.Stub("cast", `echo "$BEAM_TV cast $* $(cat)" >>"$HOME/tool-calls"`)
	f.File("film.mkv", "x", 0o600)
	c := f.launch(f.Home)
	var tvs []struct {
		Name    string
		Current bool
	}
	decode(t, []byte(c.ok("list_tvs", nil)), &tvs)
	want := map[string]bool{}
	for _, tv := range tvs {
		want[tv.Name] = tv.Current
	}
	same(t, want, map[string]bool{"living": true, "bedroom": false})
	same(t, c.call("volume", object{"action": "set", "level": "5dB", "tv": "living"})["isError"], true)
	c.ok("volume", object{"action": "set", "level": 23, "tv": "living"})
	var state lg.State
	sim.State(&state)
	same(t, state.Volume, 23)
	c.ok("cast", object{"source": f.Path("film.mkv"), "tv": "bedroom"})
	b, err := os.ReadFile(f.Path("tool-calls"))
	must(t, err)
	same(t, string(b), "bedroom cast play --stdin "+f.Path("film.mkv")+"\n")
}

func TestGoneCurrentTVDoesNotStopANamedTVOrScene(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sim := realLG(t, f, "gone")
	must(t, os.Mkdir(f.Path("config/beam/scenes"), 0o700))
	f.File("config/beam/scenes/night", "tv off\n", 0o600)
	f.File("config/beam/scenes/off", "tv on\n", 0o600)
	c := f.launch(f.Home, "-t", "living")
	c.ok("list_tvs", nil)
	r := c.call("volume", object{"action": "up", "tv": "nope"})
	if text := content(t, r); !strings.Contains(text, "no TV called 'nope'; the TVs are: bedroom, living") {
		t.Errorf("missing TV error: %q", text)
	}
	r = c.call("run_scene", object{"name": "off"})
	same(t, r["isError"], true)
	var state lg.State
	sim.State(&state)
	if state.Power == "off" {
		t.Error("a scene with the name of a Rimokon command turned off the TV")
	}
	c.ok("run_scene", object{"name": "night"})
	sim.State(&state)
	same(t, state.Power, "off")
}

// The log privacy test also needs the real installed child commands: the cast
// rejects its missing file and yt-dlp echoes a failing private search.
func TestMCPActualToolFailuresStayPrivateInTheLog(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.ConfigTOML("[tv.living]\nkind = 'lg'\nhost = '127.0.0.1'\n")
	f.Stub("yt-dlp", `IFS= read -r query; printf 'ERROR: %s\n' "$query" >&2; exit 1`)
	c := f.launch(f.Home)
	same(t, c.result("initialize", object{
		"protocolVersion": "2025-06-18", "capabilities": object{},
		"clientInfo": object{"name": "t", "version": "1"},
	})["protocolVersion"], "2025-06-18")
	c.notify("notifications/initialized", nil)
	const secret = "s3cretT0ken"
	for _, tc := range []struct {
		name string
		args object
	}{
		{"cast", object{"source": f.Path(secret + "/film.mkv")}},
		{"youtube_search", object{"query": "cats " + secret}},
	} {
		r := c.call(tc.name, tc.args)
		same(t, r["isError"], true)
	}
	c.p.CloseInput()
	r := c.p.Wait()
	if r.Code != 0 {
		t.Fatalf("mcp: exit %d, stderr %q", r.Code, r.Err)
	}
	b, err := os.ReadFile(f.Path("state/beam/beam.log"))
	must(t, err)
	log := string(b)
	if !strings.Contains(log, "mcp: exit 0") || strings.Contains(log, secret) || strings.Contains(log, "dQw4w9WgXcQ") {
		t.Error("unexpected MCP log for the two failed tool calls")
	}
}

func TestAlertMCPActualExpiryAndCancellation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	sim := realLG(t, f, "living")
	// Pair the simulated TV first. The alert itself may only reuse this key.
	if r := f.Beam("-t", "living", "vol"); r.Code != 0 {
		t.Fatal("could not pair simulated TV")
	}
	c := f.launch(f.Home)
	c.ping()
	const text = "Synthetic private alert"
	c.ok("alert", object{"tv": "living", "message": text})
	var state lg.State
	sim.State(&state)
	if len(state.Alerts) != 1 || state.Alerts[0].Message != text {
		t.Fatal("MCP did not display the alert")
	}
	first := state.Alerts[0]
	c.ok("alert", object{"tv": "living", "message": "Timed", "seconds": 1})
	sim.State(&state)
	if len(state.Alerts) != 1 || state.Alerts[0] != first {
		t.Fatal("MCP expiry changed another alert")
	}
	const id = 86
	c.sendRequest(id, "tools/call", tool("alert", object{"tv": "living", "message": "Cancelled", "seconds": 30}))
	f.Within(5*time.Second, "the cancellable alert to open", func() bool {
		sim.State(&state)
		return len(state.Alerts) == 2
	})
	c.notify("notifications/cancelled", object{"requestId": id})
	c.ping()
	f.Within(5*time.Second, "only the cancelled alert to close", func() bool {
		// Fresh state because alerts is omitted from the simulator JSON when empty.
		state = lg.State{}
		sim.State(&state)
		return len(state.Alerts) == 1 && state.Alerts[0] == first
	})
	c.p.CloseInput()
	r := c.p.Wait()
	log, err := os.ReadFile(f.Path("state/beam/beam.log"))
	must(t, err)
	if r.Code != 0 || strings.Contains(r.Out+r.Err+string(log), text) {
		t.Error("MCP alert leaked private text or failed")
	}
}
