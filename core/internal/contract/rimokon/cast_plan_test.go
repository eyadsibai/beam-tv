//go:build linux || darwin

package rimokon

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

type castPlan struct {
	Schema   int    `json:"schema"`
	Command  string `json:"command"`
	Complete bool   `json:"complete"`
	HDR      bool   `json:"hdr"`
	DASH     bool   `json:"dash"`
	Error    string `json:"error"`
	Targets  []struct {
		Name          string   `json:"name"`
		SelectedName  string   `json:"selected_name"`
		AddressSource string   `json:"address_source"`
		Mode          string   `json:"mode"`
		Reason        string   `json:"reason"`
		ForcedBy      []string `json:"forced_by"`
	} `json:"targets"`
}

func readCastPlan(t *testing.T, r *contract.Result, code int) castPlan {
	t.Helper()
	var p castPlan
	if r.Code != code || r.Err != "" || json.Unmarshal([]byte(r.Out), &p) != nil || p.Schema != 1 || p.Command != "cast" {
		t.Fatalf("want cast plan schema 1 exit %d, got exit %d stdout %q stderr %q", code, r.Code, r.Out, r.Err)
	}
	return p
}

func newCastPlan(t *testing.T) *contract.Home {
	h := contract.New(t)
	h.ConfigTOML("default='den'\n[tv.den]\nkind='lg'\nhost='127.0.0.9'\n[tv.box]\nkind='chromecast'\nhost='127.0.0.8'\n[tv.other]\nkind='androidtv'\nhost='127.0.0.7'\ncast='yes'\n[tv.cec]\nkind='cec'\n")
	h.ForbidTools("cast", "ffmpeg", "yt-dlp", "curl", "wget", "adb", "cec-client", "ssh", "avahi-resolve")
	h.File("movie.mp4", "synthetic media fixture", 0o600)
	return h
}

func TestCastPlanOfflineDecision(t *testing.T) {
	h := newCastPlan(t)
	for _, tc := range []struct {
		name, probe, den, box string
		hdr                   bool
	}{
		{"direct", `{"format":{"format_name":"mov,mp4"},"streams":[{"codec_type":"video","codec_name":"h264","pix_fmt":"yuv420p"},{"codec_type":"audio","codec_name":"aac"}]}`, "direct", "direct", false},
		{"hdr", `{"format":{"format_name":"mov,mp4"},"streams":[{"codec_type":"video","codec_name":"hevc","pix_fmt":"yuv420p10le","color_transfer":"smpte2084"},{"codec_type":"audio","codec_name":"aac"}]}`, "direct", "convert", true},
		{"repackage", `{"format":{"format_name":"avi"},"streams":[{"codec_type":"video","codec_name":"h264","pix_fmt":"yuv420p"},{"codec_type":"audio","codec_name":"aac"}]}`, "repackage", "repackage", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.Stub("ffprobe", `protocol= format=
while [ "$#" -gt 0 ]; do
    case "$1" in
        -protocol_whitelist) protocol="$2"; shift;;
        -format_whitelist) format="$2"; shift;;
    esac
    last="$1"; shift
done
[ "$protocol" = file ] && [ "$format" = mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,mpegts,mpeg,avi,asf,flv ] && [ "$last" = /dev/fd/3 ] || exit 99
printf '%s\n' '`+tc.probe+`'`)
			before := explainFiles(t, h)
			p := readCastPlan(t, h.Beam("cast", "--plan", "--json", "--to", "den,box", h.Path("movie.mp4")), 0)
			if len(p.Targets) != 2 || p.Targets[0].Name != "den" || p.Targets[0].Mode != tc.den || p.Targets[1].Name != "box" || p.Targets[1].Mode != tc.box || p.HDR != tc.hdr || p.Complete || p.Targets[0].Reason == "" || p.Targets[1].Reason == "" {
				t.Fatalf("wrong plan: %+v", p)
			}
			if tc.hdr && (strings.Contains(p.Targets[0].Reason, "SDR") || !strings.Contains(p.Targets[1].Reason, "mapped to SDR")) {
				t.Errorf("the plan lost which receiver needs tone mapping: %+v", p.Targets)
			}
			if tc.box == "convert" && !reflect.DeepEqual(p.Targets[1].ForcedBy, []string{"box"}) {
				t.Errorf("missing forcing TV: %+v", p)
			}
			if !reflect.DeepEqual(before, explainFiles(t, h)) {
				t.Fatal("cast planning wrote state")
			}
		})
	}
}

func TestCastPlanNeverFetchesOrLeaks(t *testing.T) {
	h := newCastPlan(t)
	forbidOfflineProbe(h)
	const secret = "fixture-private-token"
	before := explainFiles(t, h)
	for _, args := range [][]string{
		{"https://127.0.0.1/stream.mpd?token=" + secret},
		{"--library", secret},
		{"--to", secret, h.Path("movie.mp4")},
	} {
		r := h.Beam(append([]string{"cast", "--plan", "--json"}, args...)...)
		code := 0
		if args[0] == "--to" {
			code = 1
		}
		p := readCastPlan(t, r, code)
		if p.Complete || strings.Contains(r.Out+r.Err, secret) || (args[0] != "--library" && code == 0 && !p.DASH) {
			t.Fatalf("unexpected plan: %+v", p)
		}
	}
	if !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Fatal("cast planning wrote state")
	}
}

func TestCastPlanUsesCasterHostPrecedenceAndGroupNames(t *testing.T) {
	h := newCastPlan(t)
	h.Stub("ffprobe", `printf '%s\n' '{"format":{"format_name":"mov,mp4"},"streams":[{"codec_type":"video","codec_name":"h264","pix_fmt":"yuv420p"}]}'`)
	// Explicit CAST_HOST takes precedence over LGTV_HOST even if the selected
	// TV's configured host is the same as CAST_HOST.
	h = h.With("CAST_HOST=127.0.0.9", "LGTV_HOST=127.0.0.6")
	p := readCastPlan(t, h.Beam("-t", "=den", "cast", "--plan", "--json", h.Path("movie.mp4")), 0)
	if len(p.Targets) != 1 || p.Targets[0].Name != "den" || p.Targets[0].AddressSource != "CAST_HOST" || !p.Complete {
		t.Fatalf("host precedence: %+v", p)
	}
	p = readCastPlan(t, h.Beam("cast", "--plan", "--json", "--all", h.Path("movie.mp4")), 0)
	if len(p.Targets) != 4 || p.Targets[0].Name != "den" || p.Targets[0].AddressSource != "configured" || p.Targets[3].Mode != "skipped" {
		t.Fatalf("group selection: %+v", p)
	}
	p = readCastPlan(t, h.Beam("cast", "--plan", "--json", "--to", "=den,=den", "--transcode", h.Path("movie.mp4")), 0)
	if len(p.Targets) != 1 || p.Targets[0].Mode != "convert" || len(p.Targets[0].ForcedBy) != 0 {
		t.Fatalf("explicit conversion: %+v", p)
	}
}

func TestCastPlanRefusesUntrustedBroadcastRecordName(t *testing.T) {
	h := contract.New(t)
	h.ConfigTOML("default='living'\n")
	const secret = "fixture-secret-field"
	must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
	h.File("state/beam/learned", "BEAM_TV_living='lg 127.0.0.9 name="+secret+"'\n", 0o600)
	h.File("movie.mp4", "fixture", 0o600)
	h.ForbidTools("cast", "ffmpeg")
	forbidOfflineProbe(h)
	before := explainFiles(t, h)
	r := h.Beam("cast", "--plan", "--json", "--to", "living", h.Path("movie.mp4"))
	if !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Fatal("refused plan wrote state")
	}
	if strings.Contains(r.Out+r.Err, secret) {
		t.Fatal("plan exposed an untrusted record field")
	}
	p := readCastPlan(t, r, 1)
	if p.Complete || p.Error == "" {
		t.Fatalf("want a safe refusal: %+v", p)
	}
}

func TestCastPlanIncompleteMediaMetadata(t *testing.T) {
	h := newCastPlan(t)
	h.Stub("ffprobe", `printf '%s\n' '{"format":{},"streams":[{"codec_type":"video"}]}'`)
	p := readCastPlan(t, h.Beam("cast", "--plan", "--json", h.Path("movie.mp4")), 0)
	if p.Complete || len(p.Targets) != 1 || p.Targets[0].Mode != "unknown" {
		t.Fatalf("partial probe was treated as a complete decision: %+v", p)
	}
}
