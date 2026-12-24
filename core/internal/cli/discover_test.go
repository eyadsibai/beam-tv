package cli

import (
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
)

func TestDevicesJSON(t *testing.T) {
	var out strings.Builder
	out.WriteString(devicesJSON(nil, nil))
	d := discover.Device{IP: "192.0.2.5", Kind: "lg", Name: `Télé "x" \ <&>`, CanCast: true}
	out.WriteString(devicesJSON([]discover.Device{d, {IP: "192.0.2.6"}}, func(d discover.Device) string { return d.Kind }))
	const want = `[]
[
  {
    "ip": "192.0.2.5",
    "kind": "lg",
    "name": "Télé \"x\" \\ <&>",
    "manufacturer": "",
    "model": "",
    "can_cast": true,
    "can_control": false,
    "cast": "",
    "setup_as": "lg"
  },
  {
    "ip": "192.0.2.6",
    "kind": "",
    "name": "",
    "manufacturer": "",
    "model": "",
    "can_cast": false,
    "can_control": false,
    "cast": "",
    "setup_as": ""
  }
]
`
	if out.String() != want {
		t.Errorf("%s", out.String())
	}
}

func TestColumns(t *testing.T) {
	out := columns([][]string{{"a", "客厅电视", "x"}, {"bb", "e\u0301t", ""}, {"", "📺 TV", "y"}})
	if want := "a   客厅电视  x\nbb  e\u0301t\n    📺 TV     y\n"; out != want {
		t.Errorf("%q", out)
	}
}

func TestWanted(t *testing.T) {
	for given, want := range map[string]string{"": "", " ": "", "192.168.1.20": "192.168.1.20", " 192.168.1.20 \n": "192.168.1.20",
		"auto": "auto", "/dev/ttyACM0": "/dev/ttyACM0"} {
		if got, err := wanted(given); got != want || err != nil {
			t.Errorf("%q: %q %v", given, got, err)
		}
	}
	for _, given := range []string{"tv.local", "192.0.2.070", "192.168.1", "192.168.1.20 192.168.1.21", "fd00::9", "::ffff:192.168.1.20",
		"192.168.1.20:3000", "192.168.1.0/24", "den"} {
		if got, err := wanted(given); err == nil || !strings.HasPrefix(err.Error(), "'"+given+"' isn't an address Rimokon can ask; give ") {
			t.Errorf("%q: %q %v", given, got, err)
		}
	}
	if _, err := wanted("a\x1b[31m"); strings.Contains(err.Error(), "\x1b") {
		t.Errorf("%q", err)
	}
}

func TestUnasked(t *testing.T) {
	for _, c := range []struct {
		short discover.Shortfall
		says  []string
	}{
		{discover.Shortfall{PortTaken: true}, nil},
		{discover.Shortfall{TimedOut: true}, []string{"time limit"}},
		{discover.Shortfall{Outside: 3840}, []string{"3840 addresses"}},
		{discover.Shortfall{Unasked: 7}, []string{"7 addresses"}},
		{discover.Shortfall{Outside: 3840, Unasked: 7}, []string{"3840 addresses", "7 addresses"}},
	} {
		got := strings.SplitAfter(unasked(c.short), "\n")
		if len(got) != len(c.says)+1 {
			t.Errorf("%+v: %q", c.short, got)
			continue
		}
		for i, says := range c.says {
			again := strings.Contains(got[i], "search again") // which is no use for those it never asks
			if !strings.Contains(got[i], says) || !strings.Contains(got[i], "rimokon setup <its address>") || again != (says == "7 addresses") {
				t.Errorf("%+v: %q", c.short, got[i])
			}
		}
	}
}
