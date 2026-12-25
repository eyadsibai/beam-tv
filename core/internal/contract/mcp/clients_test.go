//go:build linux || darwin

package mcp

import (
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// tries calls a tool and says whether it was taken; one that isn't may only have looked up the TVs.
func (f *fixture) tries(c *client, name string, args object) (taken bool, ran [][]string) {
	f.t.Helper()
	before := len(f.calls())
	r := c.request("tools/call", tool(name, args))
	for _, argv := range f.calls()[before:] {
		if strings.Join(argv, " ") != "tvs --json" {
			ran = append(ran, argv)
		}
	}
	return r.Error == nil && r.Result["isError"] == false, ran
}

// onStdin is that one command ran, with input on its stdin and nothing private in its words.
func onStdin(t *testing.T, ran [][]string, input string) {
	t.Helper()
	if len(ran) != 1 || len(ran[0]) < 3 {
		t.Errorf("ran %q, want one command with its input on stdin", ran)
		return
	}
	n := len(ran[0]) - 2
	if words := strings.Join(ran[0][:n], " "); ran[0][n] != "<stdin>" || ran[0][n+1] != input+"\n" || strings.Contains(words, contract.Private) {
		t.Errorf("ran %q, want %q on its stdin alone", ran[0], input)
	}
}

func TestWhatEveryClientIsGiven(t *testing.T) {
	t.Parallel()
	f, c := newTools(t)
	for _, l := range contract.ClientLinks {
		taken, ran := f.tries(c, "cast", object{"source": l.Link})
		if taken != l.MCP {
			t.Errorf("cast with %q: taken %v, want %v", l.Link, taken, l.MCP)
		}
		if l.MCP {
			onStdin(t, ran, l.Link)
		} else if len(ran) != 0 {
			t.Errorf("%q, refused, ran %q", l.Link, ran)
		}
	}
	for _, l := range contract.YouTubeLinks {
		if taken, ran := f.tries(c, "youtube_play", object{"video": l.Link}); taken != l.MCP || (len(ran) == 1) != l.MCP {
			t.Errorf("youtube_play with %q: taken %v, ran %q", l.Link, taken, ran)
		}
	}
	for _, id := range contract.NotVideoIDs {
		if taken, ran := f.tries(c, "youtube_play", object{"video": id}); taken || len(ran) != 0 {
			t.Errorf("youtube_play with the id %q: taken %v, ran %q", id, taken, ran)
		}
	}
	for name, field := range map[string]string{"type_text": "text", "youtube_search": "query"} {
		for _, text := range contract.PrivateTexts {
			_, ran := f.tries(c, name, object{field: text})
			onStdin(t, ran, text)
		}
		for _, text := range contract.ControlLines {
			if taken, ran := f.tries(c, name, object{field: text}); taken || len(ran) != 0 {
				t.Errorf("%s with %q: taken %v, ran %q", name, text, taken, ran)
			}
		}
	}
	for _, tv := range contract.NotTVs("bedroom") {
		if taken, ran := f.tries(c, "power_off", object{"tv": tv}); taken || len(ran) != 0 {
			t.Errorf("the TV %q: taken %v, ran %q", tv, taken, ran)
		}
	}
	log, err := os.ReadFile(f.Path("state/beam/beam.log"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if strings.Contains(string(log)+c.p.Err(), contract.Private) {
		t.Error("something private reached the log or stderr")
	}
}
