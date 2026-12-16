//go:build linux || darwin

package mcp

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// What beam mcp starts with, and how it ends.

func TestTheTVAndTheSpeakerItIsStartedFor(t *testing.T) {
	for _, cs := range []struct {
		options, env []string
	}{{[]string{"-t", "bedroom", "-s", "arc"}, nil}, {nil, []string{"BEAM_TV=bedroom", "BEAM_SPEAKER=arc"}}} {
		t.Run(strings.Join(append(cs.options, cs.env...), " "), func(t *testing.T) { theTVAndTheSpeaker(t, cs.options, cs.env) })
	}
}

func theTVAndTheSpeaker(t *testing.T, options, env []string) {
	cs := struct{ options, env []string }{options, env}
	{
		h := newHome(t)
		c := h.server(cs.env, cs.options...)
		h.standIn()
		if r := c.call("volume", args{"action": "up"}); r["isError"] != false {
			t.Errorf("%v %v: %v", cs.options, cs.env, r)
		}
		h.wantLastCall("-t", "bedroom", "-s", "arc", "vol", "up")
		if r := c.call("volume", args{"action": "up", "tv": "living_room"}); r["isError"] != false {
			t.Errorf("%v %v: %v", cs.options, cs.env, r)
		}
		h.wantLastCall("-t", "living_room", "-s", "arc", "vol", "up")
		c.close()
	}
}

func TestATVsNameBeforeTheCommand(t *testing.T) {
	h := newHome(t)
	h.Config("BEAM_TV=living", `BEAM_TV_living="lg 127.0.0.20"`, `BEAM_TV_bedroom="lg 127.0.0.30"`)
	c := h.client("bed")
	if r := c.call("power_off", nil); r["isError"] != false {
		t.Errorf("%v", r)
	}
	h.wantLastCall("-t", "bedroom", "tv", "off")
}

func TestATVNamedInTheCallBeatsOneThatIsGone(t *testing.T) {
	h := newHome(t)
	c := h.client("-t", "gone")
	if r := c.call("status", nil); r["isError"] != true || !strings.Contains(text(r), "no TV called 'gone'") { // beam says what's wrong
		t.Errorf("%v", r)
	}
	if r := c.call("status", args{"tv": "bedroom"}); r["isError"] != false {
		t.Errorf("%v", r)
	}
	h.wantLastCall("-t", "bedroom", "status", "--json")
}

func TestItStartsWithAConfigThatIsBroken(t *testing.T) {
	h := newHome(t)
	h.Config("if then (")
	if r := h.client().call("list_tvs", nil); r["isError"] != false {
		t.Errorf("%v", r)
	}
}

func TestOneRequestThenTheEndStillGetsItsReply(t *testing.T) {
	h := newHome(t)
	h.Config(`BEAM_TV_a="lg 127.0.0.20"`) // (the seal: a host in the config is a loopback address)
	msg := `{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "list_tvs"}}`
	for _, end := range []string{"\n", ""} {
		r := h.Input(msg + end).Beam("mcp")
		if r.Code != 0 || r.Err != "" || strings.Count(r.Out, "\n") != 1 {
			t.Fatalf("ended with %q: %d, %q, %q", end, r.Code, r.Out, r.Err)
		}
		var reply map[string]any
		must(t, json.Unmarshal([]byte(r.Out), &reply))
		var tvs any
		must(t, json.Unmarshal([]byte(text(reply["result"].(map[string]any))), &tvs))
		if want := []any{map[string]any{"name": "a", "kind": "lg", "host": "127.0.0.20", "current": true}}; !reflect.DeepEqual(tvs, want) {
			t.Errorf("ended with %q: %v", end, tvs)
		}
	}
}

func TestTheHelp(t *testing.T) {
	h := newHome(t)
	r := h.With("COLUMNS=80").Beam("mcp", "--help")
	if r.Code != 0 || r.Err != "" {
		t.Errorf("%d, %q", r.Code, r.Err)
	}
	for _, words := range []string{"usage: beam mcp [-h]\n", "MCP server", "`beam` with the argument", "youtube_play"} {
		if !strings.Contains(r.Out, words) {
			t.Errorf("the help hasn't %q:\n%s", words, r.Out)
		}
	}
	h.With("COLUMNS=80").Beam("mcp", "serve").Want(2, "", "usage: beam mcp [-h]\nbeam mcp: error: unrecognized arguments: serve\n")
}

func TestTheLogHasTheCommandsLineAndNothingPrivate(t *testing.T) {
	h := newHome(t)
	c := h.client()
	for _, call := range []struct {
		name string
		args args
	}{{"cast", args{"source": "/home/u/zanzibar/film.mkv"}}, {"youtube_search", args{"query": "zanzibar"}},
		{"type_text", args{"text": "zanzibar"}}, {"run_scene", args{"name": "zanzibar"}},
		{"cast", args{"source": "https://example.com/zanzibar"}}, {"zanzibar", args{}}} {
		c.request("tools/call", map[string]any{"name": call.name, "arguments": call.args})
	}
	c.write("zanzibar\n")
	c.recv()
	r := c.close()
	log, err := os.ReadFile(h.Path("state/beam/beam.log"))
	must(t, err)
	if !regexp.MustCompile(` beam INFO \[\d+\] mcp: exit 0 in \d+\.\d\ds \(tv `).Match(log) {
		t.Errorf("the log hasn't the command's line:\n%s", log)
	}
	if strings.Contains(string(log)+r.Err, "zanzibar") {
		t.Errorf("zanzibar is in the log or on stderr:\n%s\n%s", log, r.Err)
	}
}

func TestASignalEndsIt(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) { aSignalEndsIt(t, sig) })
	}
}

func aSignalEndsIt(t *testing.T, sig syscall.Signal) {
	{
		h := newHome(t)
		c := h.server(nil)
		c.p.Signal(sig)
		if r := c.p.Wait(); r.Code != -int(sig) {
			t.Errorf("%v: exit code %d", sig, r.Code)
		}
		log, err := os.ReadFile(h.Path("state/beam/beam.log"))
		must(t, err)
		if !regexp.MustCompile(` beam INFO \[\d+\] mcp: exit ` + strconv.Itoa(128+int(sig)) + ` in .*: stopped by a signal\n`).Match(log) {
			t.Errorf("%v: the log:\n%s", sig, log)
		}
		if strings.Contains(string(log), " ERROR ") { // (beam doctor shows those)
			t.Errorf("%v: an ERROR in the log:\n%s", sig, log)
		}
	}
}

func TestAnAppThatStopsReadingEndsIt(t *testing.T) {
	// It closed its end of stdout and not stdin: the next reply finds nobody, and the server ends
	h := newHome(t)
	p := h.Unread("mcp")
	p.Write(`{"jsonrpc": "2.0", "id": 1, "method": "ping"}` + "\n")
	if r := p.Wait(); r.Code != 128+int(syscall.SIGPIPE) { // with stdin still open
		t.Errorf("exit code %d, %q", r.Code, r.Err)
	}
}

func TestAnUpdateThatMovesBeam(t *testing.T) {
	// The folder of the version that started it goes, as Homebrew's does, and the link it was
	// started by leads to the new one
	h := newHome(t)
	c := h.start(h.Script("exec beam mcp"))
	c.pong()
	h.standIn()
	if got := c.ok("power_on", nil); got != "ok: tv on" {
		t.Errorf("%q", got)
	}
	must(t, os.Rename(h.Path("install"), h.Path("install-2")))
	if r := c.call("power_on", nil); !strings.Contains(text(r), "No such file or directory") { // no new one yet
		t.Errorf("%v", r)
	}
	must(t, os.Remove(h.Path("bin/beam")))
	must(t, os.Symlink(h.Path("install-2/bin/beam"), h.Path("bin/beam")))
	if got := c.ok("power_on", nil); got != "ok: tv on" {
		t.Errorf("%q", got)
	}
}
