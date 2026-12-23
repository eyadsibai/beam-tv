package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

func TestAppParams(t *testing.T) {
	rest, params, ok := appParams([]string{"netflix", "--params", `{"a": 1.0, "b": "é"}`, "x"})
	if !ok || len(rest) != 2 || rest[0] != "netflix" || rest[1] != "x" {
		t.Fatalf("rest %q ok %v", rest, ok)
	}
	if got, _ := json.Marshal(params); string(got) != "{\"a\":1.0,\"b\":\"\\u00e9\"}" {
		t.Errorf("params %q", got)
	}
	for _, empty := range []string{"{}", "[]", "0", "null", `""`} {
		if _, params, ok := appParams([]string{"x", "--params", empty}); !ok || params != nil {
			t.Errorf("--params %s: %v %v", empty, params, ok)
		}
	}
	// lgtv sent any JSON that wasn't empty; an app takes an object
	for _, bad := range [][]string{{"x", "--params"}, {"x", "--params", "{nope"}, {"x", "--params", "[1]"}, {"x", "--params", "5"}} {
		if _, _, ok := appParams(bad); ok {
			t.Errorf("%q is taken", bad)
		}
	}
	if rest, params, ok := appParams([]string{"a", "b"}); !ok || params != nil || len(rest) != 2 {
		t.Errorf("no --params: %q %v %v", rest, params, ok)
	}
}

// fakeTV is a Session with apps and nothing else: the driver's own labels are optional.
type fakeTV struct {
	device.Session
	apps []device.App
}

func (f fakeTV) Apps(ctx context.Context) ([]device.App, error) { return f.apps, nil }

func TestFindApp(t *testing.T) {
	tv := fakeTV{apps: []device.App{{ID: "netflix", Name: "Netflix"}, {ID: "cdp-30", Name: "Plex"},
		{ID: "amazon", Name: "Prime Video"}, {ID: "dup", Name: ""}}}
	var stderr bytes.Buffer
	c := &command{beam: &beam{stdout: &bytes.Buffer{}, stderr: &stderr}}
	for words, want := range map[string]device.App{
		"NETFLIX":  {ID: "netflix", Name: "Netflix"},
		"video":    {ID: "amazon", Name: "Prime Video"},
		"cdp":      {ID: "cdp-30", Name: "Plex"},
		"com.x.y":  {ID: "com.x.y", Name: "com.x.y"}, // an id the list leaves out, by its id here
		"Com.X.Y":  {ID: "Com.X.Y", Name: "Com.X.Y"}, // preserve the spelling of an unlisted ID
		"dup":      {ID: "dup", Name: ""},
		"Plex":     {ID: "cdp-30", Name: "Plex"},
		"prime vi": {ID: "amazon", Name: "Prime Video"},
	} {
		got, code := c.findApp(context.Background(), tv, "app", []string{words}, nil)
		if code != 0 || got != want {
			t.Errorf("findApp(%q) = %v %d, want %v", words, got, code, want)
		}
	}
	for words, err := range map[string]string{"": "lgtv: no app named; see: rimokon tv apps\n",
		"no such": "lgtv: no app matching 'no such'; see: rimokon tv apps\n", "a.b c": "lgtv: no app matching 'a.b c'; see: rimokon tv apps\n"} {
		stderr.Reset()
		if _, code := c.findApp(context.Background(), tv, "app", []string{words}, nil); code != 1 || stderr.String() != err {
			t.Errorf("findApp(%q): exit %d, said %q", words, code, stderr.String())
		}
	}
	if got := label(tv, "dup", tv.apps); got != "dup" {
		t.Errorf("label of an app with no name: %q", got)
	}
}
