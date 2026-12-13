package cli

import (
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/discover"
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
