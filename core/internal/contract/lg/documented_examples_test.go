//go:build linux || darwin

package lg

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestDocumentedNamedPowerCommands(t *testing.T) {
	h := newTwoTVs(t)
	h.tvs("living", tvSettings("living", "lg", h.host, "mac = '"+mac+"'"),
		tvSettings("bedroom", "lg", h.host2, "mac = '"+mac+"'"))
	h.sim.Set(to{"power": "Screen Off"})
	h.sim2.Set(to{"power": "Screen Off"})
	h.with(noWOL).Beam("bedroom", "on").Want(0, "the screen was off: turned it on\n", "")
	if h.state().Power != "Screen Off" || stateOf(t, h.sim2).Power != "Active" {
		t.Fatal("the named-TV command changed the wrong screen")
	}
	h.with(noWOL).Beam("on").Want(0, "the screen was off: turned it on\n", "")
	h.wantPower("Active")
	h.Beam("-t", "bedroom", "apps").WantMatch(0, `favourites \(apps\) on bedroom \(lg\)\n(?s:.*)`, "")
	r := h.Beam("-t", "bedroom", "apps", "--json", "--refresh")
	r.Want(0, r.Out, "")
	var listed struct {
		TV      string
		Checked bool
	}
	must(t, json.Unmarshal([]byte(r.Out), &listed))
	if listed.TV != "bedroom" || !listed.Checked {
		t.Fatal("the named TV's favourites were not refreshed")
	}
}

func TestDocumentedRemoteKeyAndTypingCommands(t *testing.T) {
	h := newTV(t)
	h.Beam("tv", "key", "DOWN", "ENTER").Want(0, "", "")
	if !slices.Equal(h.state().Keys, []string{"DOWN", "ENTER"}) {
		t.Fatal("the documented two-key command did not reach the TV")
	}
	h.sim.Set(to{"keyboard": true, "text": "", "clear": true})
	h.Beam("type", "--enter", "dune").Want(0, "", "")
	if got := h.state(); got.Text != "dune" || !slices.Equal(got.Keys, []string{"ENTER"}) {
		t.Fatal("the example did not type the word and confirm it")
	}
	h.Beam("tv", "vol", "20").Want(0, "", "")
	h.Beam("vol", "25").Want(0, "", "")
	if h.state().Volume != 25 {
		t.Fatal("the documented volume command did not change the TV")
	}
}

func TestDocumentedDebugCommands(t *testing.T) {
	h := newTV(t)
	r := h.with("LGTV_DEBUG=1").Beam("tv", "status")
	if r.Code != 0 || r.Out != status || !strings.Contains(r.Err, "lgtv debug:") {
		t.Fatal("the LGTV_DEBUG example did not print connection timing")
	}
	h.Stub("yt-dlp", `cat > "$HOME/yt-input"
printf '%s\n' '{"entries":[{"id":"aaaaaaaaaaa","title":"Fixture","channel":"C","duration":60}]}'
printf '%s\n' 'fixture detail' >&2`)
	r = h.with("BEAM_DEBUG=1").Beam("tv", "ytsearch", "cats")
	if r.Code != 0 || !strings.Contains(r.Out, "aaaaaaaaaaa") || r.Err != "" ||
		h.read("yt-input") != "ytsearch15:cats\n" {
		t.Fatal("the debug search command did not search through the fixture")
	}
	log := h.read("state/beam/beam.log")
	if !strings.Contains(log, "yt-dlp DEBUG") || !strings.Contains(log, "fixture detail") {
		t.Fatal("BEAM_DEBUG did not write the downloader's debug detail")
	}
}

// The guide's newer private-notification example pipes one line to an
// explicitly named, already paired TV. Exercise the shell pipeline as written.
func TestDocumentedNotifyCommands(t *testing.T) {
	h := newTV(t)
	h.Beam("notify", "Dinner is ready").Want(0, "", "")
	h.Script(`set -o pipefail; printf '%s\n' "Your attention is needed" | beam -t living notify --stdin`).Wait().Want(0, "", "")
	h.Beam("notify", "--", "-example").Want(0, "", "")
	if got := h.state().Toasts; !slices.Equal(got, []string{"Dinner is ready", "Your attention is needed", "-example"}) {
		t.Fatal("the documented notifications did not reach the selected TV")
	}
}
