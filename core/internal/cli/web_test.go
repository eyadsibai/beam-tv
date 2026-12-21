package cli

import (
	"net"
	"reflect"
	"strings"
	"testing"
)

// The rest of beam web's way in is in core/internal/contract/web.

func TestParseWeb(t *testing.T) {
	for _, c := range []struct {
		args string
		want webOptions
		err  string
	}{
		{"", webOptions{}, ""},
		{"--host ::1 --port=80 --new-token", webOptions{host: "::1", port: 80, newToken: true}, ""},
		{"--port 99999 --help", webOptions{port: 99999}, "argument --port: must be 1 to 65535, not 99999"},
		{"--port 0", webOptions{}, "argument --port: must be 1 to 65535, not 0"},
		{"--new-token -h nonsense", webOptions{help: true}, ""},
		{"--new-token=1", webOptions{}, "unrecognized arguments: --new-token=1"},
		{"--host --port 80", webOptions{}, "argument --host: expected one argument"},
		{"--nope x", webOptions{}, "unrecognized arguments: --nope x"},
	} {
		got, err := parseWeb(strings.Fields(c.args))
		if c.err != "" {
			if err == nil || err.Error() != c.err {
				t.Errorf("%q: error %v, want %q", c.args, err, c.err)
			}
		} else if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: %+v %v, want %+v", c.args, got, err, c.want)
		}
	}
}

func TestWebLink(t *testing.T) {
	lan := lanAddress()
	if net.ParseIP(lan).To4() == nil {
		t.Errorf("the LAN address is %q", lan)
	}
	for host, want := range map[string]string{
		"0.0.0.0": "http://" + lan + ":8770/?t=k", "::": "http://" + lan + ":8770/?t=k",
		"192.0.2.7": "http://192.0.2.7:8770/?t=k", "2001:db8::5": "http://[2001:db8::5]:8770/?t=k",
	} {
		if got := webLink(host, 8770, "k"); got != want {
			t.Errorf("webLink(%s) = %s, want %s", host, got, want)
		}
	}
}

func TestWebInvalidPortDiagnostic(t *testing.T) {
	sandbox(t, "")
	t.Setenv("BEAM_WEB_PORT", "0")
	code, out, errs, _ := runBeam(t, "web")
	if code != 1 || out != "" || !strings.Contains(errs, "web.port (or BEAM_WEB_PORT)") {
		t.Fatalf("web: exit %d, stdout %q, stderr %q", code, out, errs)
	}
}
