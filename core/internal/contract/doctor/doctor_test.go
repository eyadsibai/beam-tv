//go:build linux || darwin

// Package doctor is beam doctor's contract (Go core phase 8, B1): its checks and fixes, as text
// and as --json, its exit code, and that it only looks.
//
// Every address here is this computer's own: a loopback address where nothing has a TV's or a
// speaker's port, of the test's own on Linux (contract.Loopback), and 127.0.0.1 on a Mac, taken
// in turn with the simulators. What needs a file of root's or a device (ufw's rules, a USB
// adapter) is in core/internal/doctor's own tests; LG's server for Developer Mode, in
// core/internal/contract/beam (doctor_devmode_test.go).
//
// beam doctor is beam-core's both ways: the Go beam hands it over at once, and the bash beam
// (BEAM_IMPL=python) runs it before it reads the config. With BEAM_IMPL=go, each run is checked
// to have gone to beam-core as it was typed. No check runs a device's tool: they're tripwires.
//
// It replaced tests/contract/test_beam_doctor.py test for test, under the same names
// (test_all_of_it in the class Text is TestText_AllOfIt).
package doctor

import (
	"encoding/json"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const (
	ok, warn, fail, skip = "ok", "warn", "fail", "skip"
	config               = "config/beam/config"
	keys                 = "config/beam/keys"
	log                  = "state/beam/beam.log"
)

// devicePorts are those the doctor knocks on, for each kind of TV and speaker that has a port
// of its own: none of them may be open where a test's TVs are.
var devicePorts = []int{3000, 3001, 8001, 8002, 6466, 8009, 1400, 1255}

// deviceTools are the programs a TV or a speaker is reached with: the doctor runs none. (The
// tools beam-core replaced are tripwires in every home.)
var deviceTools = []string{"cast", "dlna", "tv-screen", "sonos", "uv", "cec-client", "adb", "avahi-resolve"}

// home is a home for a doctor test: ffmpeg and yt-dlp there (and failing if they're run), the
// device tools tripwires, a keys folder, and here, the address its TVs are at.
type home struct {
	*contract.Home
	t    *testing.T
	here string
}

func newHome(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t).With("TZ=UTC"), t: t}
	for _, tool := range []string{"ffmpeg", "yt-dlp"} {
		h.Stub(tool, "exit 99")
	}
	runs := h.Path("device-runs")
	for _, tool := range deviceTools {
		h.Stub(tool, `echo "`+tool+` $*" >>'`+runs+`'; exit 99`)
	}
	t.Cleanup(func() {
		if b, err := os.ReadFile(runs); err == nil {
			t.Errorf("beam doctor ran a device's tool: %s", b)
		}
	})
	must(t, os.Mkdir(h.Path(keys), 0o700))
	h.here = contract.Loopback(t, devicePorts...)
	return h
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// file is a file in the home, in the folders it needs.
func (h *home) file(name, text string, mode os.FileMode) {
	h.t.Helper()
	must(h.t, os.MkdirAll(filepath.Dir(h.Path(name)), 0o700))
	h.File(name, text, mode)
}

// write is beam's config, this text.
func (h *home) write(text string) { h.File(config, text, 0o600) }

// key is a pairing key in the keys folder.
func (h *home) key(name string, mode os.FileMode) {
	h.file(filepath.Join(keys, name), "k\n", mode)
	must(h.t, os.Chmod(h.Path(keys, name), mode)) // (as umask left it)
}

// scene is a scene, its path.
func (h *home) scene(name string) string {
	h.file(filepath.Join("config/beam/scenes", name), "tv on\n", 0o600)
	return h.Path("config/beam/scenes", name)
}

// unit is a systemd user unit (or a drop-in), its path.
func (h *home) unit(name, text string) string {
	h.file(filepath.Join("config/systemd/user", name), text, 0o600)
	return h.Path("config/systemd/user", name)
}

// check is one of the doctor's, as --json says it.
type check struct {
	Group  string `json:"group"`
	Status string `json:"status"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Fix    string `json:"fix"`
}

// checks are a run's, by group and title, in the order said.
type checks struct {
	by    map[[2]string]check
	order []check
}

func (c checks) has(group, title string) bool {
	_, there := c.by[[2]string{group, title}]
	return there
}

// report is what beam [before] doctor --json says, run in hh (h, or h with more set): its
// fields in their order, ok as its checks have it, and the exit code to match.
func (h *home) report(hh *contract.Home, before ...string) checks {
	h.t.Helper()
	args := append(slices.Clone(before), "doctor", "--json")
	r := hh.Beam(args...)
	if r.Err != "" {
		h.t.Errorf("beam %s said on stderr: %q", strings.Join(args, " "), r.Err)
	}
	return h.parse(r.Out, r.Code, args)
}

func (h *home) parse(out string, code int, args []string) checks {
	h.t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		h.t.Fatalf("beam %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	keysIn := func(text string) []string {
		var ks []string
		d := json.NewDecoder(strings.NewReader(text))
		d.Token()
		for d.More() {
			k, _ := d.Token()
			ks = append(ks, k.(string))
			var skip json.RawMessage
			d.Decode(&skip)
		}
		return ks
	}
	if got := keysIn(out); !slices.Equal(got, []string{"ok", "checks"}) {
		h.t.Errorf("its fields: %q", got)
	}
	var all []json.RawMessage
	var isOK bool
	must(h.t, json.Unmarshal(raw["checks"], &all))
	must(h.t, json.Unmarshal(raw["ok"], &isOK))
	c := checks{by: map[[2]string]check{}}
	none := true
	for _, one := range all {
		if got := keysIn(string(one)); !slices.Equal(got, []string{"group", "status", "title", "detail", "fix"}) {
			h.t.Errorf("a check's fields: %q", got)
		}
		var ch check
		must(h.t, json.Unmarshal(one, &ch))
		none = none && ch.Status != fail
		c.by[[2]string{ch.Group, ch.Title}] = ch
		c.order = append(c.order, ch)
	}
	if isOK != none {
		h.t.Errorf("ok is %v, with %v that nothing failed", isOK, none)
	}
	if want := map[bool]int{true: 0, false: 1}[isOK]; code != want {
		h.t.Errorf("exit %d, want %d", code, want)
	}
	h.handedOver(args)
	return c
}

// doctor is report, in h.
func (h *home) doctor(before ...string) checks {
	h.t.Helper()
	return h.report(h.Home, before...)
}

// handedOver fails the test, with BEAM_IMPL=go, unless beam's last act was to hand this run
// to beam-core as it was typed: the bash beam didn't do it.
func (h *home) handedOver(args []string) {
	h.t.Helper()
	if !contract.InGo() {
		return
	}
	runs := h.CoreRuns()
	if want := "beam " + strings.Join(args, " "); len(runs) == 0 || runs[len(runs)-1] != want {
		h.t.Errorf("beam-core ran as %q, want %q last", runs, want)
	}
}

// said fails the test unless the check is there and says this.
func (h *home) said(c checks, group, title, status, detail, fix string) {
	h.t.Helper()
	got, there := c.by[[2]string{group, title}]
	if !there {
		h.t.Errorf("no %s / %s in %v", group, title, c.order)
		return
	}
	if got.Status != status || got.Detail != detail || got.Fix != fix {
		h.t.Errorf("%s / %s:\n got %q, %q, %q\nwant %q, %q, %q", group, title, got.Status, got.Detail, got.Fix,
			status, detail, fix)
	}
}

// answering is a port on host that takes connections, and says nothing.
func answering(t *testing.T, host string) string {
	t.Helper()
	l, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	must(t, err)
	t.Cleanup(func() { l.Close() })
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return port
}

// python is the python the home has, as the doctor names it: python 3.N.
func (h *home) python() string {
	h.t.Helper()
	out, err := exec.Command(h.Path("bin/python3"), "-I", "-S", "-c", "import sys; print('%d.%d' % sys.version_info[:2])").Output()
	contract.Need(h.t, err == nil, "the doctor's tools check looks at python3, and there's none")
	return "python " + strings.TrimSpace(string(out))
}

// files are what's in the home's config, share and cache: each one's mode, time and content.
func (h *home) files() map[string]string {
	h.t.Helper()
	all := map[string]string{}
	for _, where := range []string{"config", "share", "cache"} {
		filepath.WalkDir(h.Path(where), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			st, err := os.Lstat(path)
			must(h.t, err)
			var text []byte
			if st.Mode().IsRegular() {
				text, _ = os.ReadFile(path)
			}
			all[strings.TrimPrefix(path, h.Dir)] = st.Mode().String() + " " + st.ModTime().String() + " " + string(text)
			return nil
		})
	}
	return all
}
