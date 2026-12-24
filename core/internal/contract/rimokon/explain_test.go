//go:build linux || darwin

package rimokon

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

type explainTarget struct {
	SelectedName  string `json:"selected_name"`
	Role          string `json:"role"`
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	Selection     string `json:"selection"`
	AddressSource string `json:"address_source"`
	Capability    string `json:"capability"`
}

type explainPlan struct {
	Notes    []string        `json:"notes"`
	Verb     string          `json:"verb"`
	Schema   int             `json:"schema"`
	Command  string          `json:"command"`
	Complete bool            `json:"complete"`
	Targets  []explainTarget `json:"targets"`
	Error    string          `json:"error"`
}

func readExplain(t *testing.T, r *contract.Result, code int) explainPlan {
	t.Helper()
	var plan explainPlan
	if r.Code != code || r.Err != "" || json.Unmarshal([]byte(r.Out), &plan) != nil || plan.Schema != 1 {
		t.Fatalf("explain exit %d: stdout %q stderr %q; want JSON schema 1, exit %d", r.Code, r.Out, r.Err, code)
	}
	return plan
}

// The planner may read settings, but must leave no config, pairing, cache,
// learned-state, timer, log or report files behind.
func explainFiles(t *testing.T, h *contract.Home) map[string]any {
	t.Helper()
	files := doctorFiles(t, h)
	for _, root := range []string{"state", "tmp", "run"} {
		path := h.Path(root)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			continue
		}
		must(t, filepath.WalkDir(path, func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				files[name] = info.Mode()
				return nil
			}
			data, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			files[name] = []any{info.Mode(), info.ModTime(), string(data)}
			return nil
		}))
	}
	return files
}

func TestExplainRoutesLikeExecution(t *testing.T) {
	t.Parallel()
	// The two simulators use different ports at the same reserved address;
	// this fixture works even with the macOS single-loopback contract guard.
	host := contract.Loopback(t, append(append([]int{}, lg.Ports...), sonos.DefaultPort)...)
	tv := contract.NewSim(t, func() (contract.Simulator, error) { return lg.Start(lg.Options{Host: host}) })
	sp, err := sonos.Start(sonos.Options{Host: host})
	must(t, err)
	t.Cleanup(func() { must(t, sp.Close()) })
	tvState := func() (s lg.State) { tv.State(&s); return s }
	spState := sp.State
	setup := func(link string) string {
		return fmt.Sprintf("default = 'bedroom'\n[tv.bedroom]\nkind = 'lg'\nhost = %q\n%s[tv.bedguest]\nkind = 'lg'\nhost = '127.250.250.251'\n[speaker.arc]\nkind = 'sonos'\nhost = %q\n", host, link, host)
	}
	for _, tc := range []struct {
		name, config, role, target, selection, address string
		args, env                                      []string
		code                                           int
	}{
		{"default linked", setup("speaker = 'arc'\n"), "speaker", "arc", "linked", "configured", []string{"vol", "27"}, nil, 0},
		{"exact positional", setup(""), "tv", "bedroom", "exact", "configured", []string{"bedroom", "vol", "27"}, nil, 0},
		{"unique prefix", setup(""), "tv", "bedroom", "prefix", "configured", []string{"bedr", "vol", "27"}, nil, 0},
		{"TV volume bypasses link", setup("speaker = 'arc'\n"), "tv", "bedroom", "default", "configured", []string{"tv", "vol", "27"}, nil, 0},
		{"unlinked default", setup(""), "tv", "bedroom", "default", "configured", []string{"vol", "27"}, nil, 0},
		{"first configured TV", strings.TrimPrefix(setup(""), "default = 'bedroom'\n"), "tv", "bedroom", "first", "configured", []string{"vol", "27"}, nil, 0},
		{"config host override", setup("") + "[environment]\nLGTV_HOST = " + contract.TOMLString(host) + "\n", "tv", "bedroom", "exact", "LGTV_HOST", []string{"-t", "bedguest", "tv", "vol", "27"}, []string{"LGTV_HOST=127.250.250.252"}, 0},
		{"explicit speaker", setup(""), "speaker", "arc", "exact", "configured", []string{"-s", "arc", "vol", "27"}, nil, 0},
		{"environment speaker", setup(""), "speaker", "arc", "exact", "configured", []string{"vol", "27"}, []string{"BEAM_SPEAKER=arc"}, 0},
		{"empty flag falls back to speaker environment", setup(""), "speaker", "arc", "exact", "configured", []string{"-s", "", "vol", "27"}, []string{"BEAM_SPEAKER=arc"}, 0},
		{"empty flag falls back to TV environment", setup(""), "tv", "bedroom", "exact", "configured", []string{"-t", "", "vol", "27"}, []string{"BEAM_TV=bedroom"}, 0},
		{"host override", setup(""), "tv", "bedroom", "exact", "LGTV_HOST", []string{"-t", "bedguest", "tv", "vol", "27"}, []string{"LGTV_HOST=" + host}, 0},
		{"ambiguous TV", setup(""), "", "", "", "", []string{"-t", "bed", "vol", "27"}, nil, 2},
		{"removed TV", setup(""), "", "", "", "", []string{"-t", "removed", "vol", "27"}, nil, 2},
		{"standalone default", fmt.Sprintf("[speaker.arc]\nkind='sonos'\nhost=%q\n", host), "speaker", "arc", "first_speaker", "configured", []string{"vol", "27"}, nil, 0},
		{"exact TV selector", setup(""), "tv", "bedroom", "exact", "configured", []string{"-t", "=bedroom", "vol", "27"}, nil, 0},
		{"exact speaker selector", setup(""), "speaker", "arc", "exact", "configured", []string{"-s", "=arc", "vol", "27"}, nil, 0},
		{"speaker only", fmt.Sprintf("[speaker.arc]\nkind='sonos'\nhost=%q\n", host), "speaker", "arc", "exact", "configured", []string{"-s", "arc", "vol", "27"}, nil, 0},
		{"sole Sonos", fmt.Sprintf("[speaker.arc]\nkind='sonos'\nhost=%q\n", host), "speaker", "arc", "only_speaker", "configured", []string{"sonos", "volume", "27"}, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := contract.New(t)
			h.ConfigTOML(tc.config)
			saveLGKeys(t, h, "bedroom", "bedguest")
			h = h.With(tc.env...)
			tv.Set(map[string]any{"volume": 12, "clear": true})
			must(t, sp.Set(map[string]any{"volume": 13, "clear": true}))
			// No child executable is needed for explain.
			h.ForbidTools("cast", "ffmpeg", "ffprobe", "cec-client", "adb", "ssh", "curl", "wget", "omarchy-shell")
			beforeTV, beforeSp := tvState(), spState()
			files := explainFiles(t, h)
			plan := readExplain(t, h.Beam(append([]string{"explain", "--json"}, tc.args...)...), tc.code)
			if !reflect.DeepEqual(beforeTV, tvState()) || !reflect.DeepEqual(beforeSp, spState()) {
				t.Fatal("explain contacted or changed a simulator")
			}
			if !reflect.DeepEqual(files, explainFiles(t, h)) {
				t.Fatal("explain changed scratch files")
			}
			if tc.code == 0 {
				want := explainTarget{Role: tc.role, Name: tc.target, Selection: tc.selection, AddressSource: tc.address, Capability: "supported"}
				if tc.address == "LGTV_HOST" {
					want.SelectedName = "bedguest"
				}
				if tc.role == "tv" {
					want.Kind = "lg"
				} else {
					want.Kind = "sonos"
				}
				wantVerb := "vol"
				if tc.name == "sole Sonos" {
					wantVerb = "volume"
				}
				if plan.Verb != wantVerb {
					t.Errorf("verb %q, want %q", plan.Verb, wantVerb)
				}
				if !plan.Complete || len(plan.Targets) != 1 || plan.Targets[0] != want {
					t.Fatalf("target %+v; want %+v", plan, want)
				}
			} else if plan.Error == "" || plan.Complete {
				t.Fatalf("missing refusal: %+v", plan)
			}
			// Run the same ordinary command and inspect the actual effects.
			r := h.Beam(tc.args...)
			if r.Code != tc.code {
				t.Fatalf("actual command exit %d: %s %s", r.Code, r.Out, r.Err)
			}
			wantTV, wantSp := 12, 13
			if tc.role == "tv" {
				wantTV = 27
			}
			if tc.role == "speaker" {
				wantSp = 27
			}
			if a, b := tvState().Volume, spState().Volume; a != wantTV || b != wantSp {
				t.Errorf("actual TV=%d speaker=%d; want %d,%d", a, b, wantTV, wantSp)
			}
		})
	}
}

func TestExplainRedactsArgumentsAndNeverWrites(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n")
	h.ForbidTools("cast", "ffmpeg", "ffprobe", "cec-client", "adb", "ssh", "curl", "wget", "omarchy-shell", "avahi-resolve")
	const secret = "fixture-PASSWORD-not-for-output"
	before := explainFiles(t, h)
	for _, args := range [][]string{
		{"open", "https://127.0.0.1/path?token=" + secret},
		{"type", secret},
		{"notify", secret},
		{"app", "netflix", "--params", `{"token":"` + secret + `"}`},
		{"-t", secret, "vol", "20"},
		{secret},
	} {
		r := h.Beam(append([]string{"explain", "--json"}, args...)...)
		if strings.Contains(r.Out+r.Err, secret) {
			t.Fatal("explain leaked command argument")
		}
		if !strings.Contains(r.Out, `"schema":1`) {
			t.Fatalf("explain did not return a JSON plan: %d %s %s", r.Code, r.Out, r.Err)
		}
	}
	if !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Fatal("explain changed scratch files")
	}
}

func TestExplainIncompleteAndRefusal(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ForbidTools("cast", "ffmpeg", "ffprobe", "cec-client", "adb", "ssh", "curl", "wget", "omarchy-shell", "avahi-resolve")
	noTV := readExplain(t, h.Beam("explain", "--json", "vol", "20"), 0)
	if noTV.Complete || len(noTV.Targets) != 1 || noTV.Targets[0].AddressSource != "unconfigured" {
		t.Fatalf("unknown TV: %+v", noTV)
	}
	h.ConfigTOML("[tv.living]\nhost = '127.0.0.9'\n")
	saveLGKeys(t, h, "living")
	noKind := readExplain(t, h.Beam("explain", "--json", "vol", "20"), 0)
	if !noKind.Complete || len(noKind.Targets) != 1 || noKind.Targets[0].Name != "living" || noKind.Targets[0].AddressSource != "configured" {
		t.Errorf("a TV with an address and no kind isn't the LG at it: %+v", noKind)
	}
	h.ConfigTOML("default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '127.0.0.9'\n")
	refusal := readExplain(t, h.Beam("explain", "--json", "app", "netflix"), 1)
	if refusal.Complete || len(refusal.Targets) != 1 || refusal.Targets[0].Capability != "unsupported" {
		t.Fatalf("unsupported app: %+v", refusal)
	}
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\nspeaker = 'arc'\n[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.9'\n")
	status := readExplain(t, h.Beam("explain", "--json", "status", "--json"), 0)
	if len(status.Targets) != 2 || status.Targets[0].Role != "tv" || status.Targets[1].Role != "speaker" {
		t.Errorf("status routes: %+v", status)
	}
	h.ConfigTOML("[speaker.arc]\nkind = 'sonos'\nhost = '::1'\n")
	normalized := readExplain(t, h.Beam("explain", "--json", "-s", "sonos:0:0:0:0:0:0:0:1", "vol", "20"), 0)
	if len(normalized.Targets) != 1 || normalized.Targets[0].Selection != "address" || normalized.Targets[0].Name != "arc" {
		t.Errorf("normalized address: %+v", normalized)
	}
	h.ConfigTOML("default = 'box'\n[tv.box]\nkind = 'samsung'\nhost = '127.0.0.9'\n")
	devmode := readExplain(t, h.Beam("explain", "--json", "devmode", "status"), 1)
	if devmode.Complete || len(devmode.Targets) != 1 || devmode.Targets[0].Capability != "unsupported" {
		t.Errorf("non-LG Developer Mode: %+v", devmode)
	}
	h.ConfigTOML("default = 'box'\n[tv.box]\nkind = 'samsung'\nhost = '127.0.0.9'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.10'\n")
	renew := readExplain(t, h.Beam("explain", "--json", "devmode", "renew"), 0)
	if renew.Complete {
		t.Errorf("global renewal is incomplete until saved sessions are checked: %+v", renew)
	}
	h.ConfigTOML("[environment]\nFIXTURE_PASSWORD_NOT_FOR_OUTPUT = [")
	bad := h.Beam("explain", "--json", "vol", "20")
	readExplain(t, bad, 2)
	if strings.Contains(bad.Out+bad.Err, "FIXTURE_PASSWORD_NOT_FOR_OUTPUT") {
		t.Fatal("malformed settings leaked a key")
	}
}

func TestExplainSelectorGrammar(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'bedroom'\n[tv.bedroom]\nkind = 'lg'\nhost = '127.0.0.9'\n[tv.office]\nkind = 'lg'\nhost = '127.0.0.10'\n")
	h.ForbidTools("cast", "ffmpeg", "ffprobe", "cec-client", "adb", "ssh", "curl", "wget", "omarchy-shell", "avahi-resolve")
	files := explainFiles(t, h)
	for _, tc := range []struct {
		args      []string
		name, why string
	}{
		{[]string{"-t", "office", "explain", "--json", "vol", "20"}, "office", "exact"},
		{[]string{"-t", "office", "explain", "--json", "--tv=bed", "vol", "20"}, "bedroom", "prefix"},
		{[]string{"bed", "explain", "--json", "vol", "20"}, "bedroom", "prefix"},
		{[]string{"bed", "explain", "--json", "-t", "office", "vol", "20"}, "office", "exact"},
	} {
		plan := readExplain(t, h.Beam(tc.args...), 0)
		if len(plan.Targets) != 1 || plan.Targets[0].Name != tc.name || plan.Targets[0].Selection != tc.why {
			t.Errorf("%q selected %+v, want %s/%s", tc.args, plan.Targets, tc.name, tc.why)
		}
	}
	for _, args := range [][]string{{"explain", "--json", "-t", "removed", "menu"}, {"explain", "--json", "tv", "fixture-unknown-secret"}} {
		r := h.Beam(args...)
		code := 1
		if args[2] == "-t" {
			code = 2
		}
		plan := readExplain(t, r, code)
		if plan.Complete || plan.Error == "" || strings.Contains(r.Out+r.Err, "fixture-unknown-secret") {
			t.Errorf("invalid route output: %+v", plan)
		}
	}
	if !reflect.DeepEqual(files, explainFiles(t, h)) {
		t.Fatal("explain changed files")
	}
	// Even malformed settings are reported by the positional Explain entry
	// point without writing a log or disclosing their contents.
	h.ConfigTOML("[tv.bedroom\n")
	files = explainFiles(t, h)
	readExplain(t, h.Beam("bed", "explain", "--json", "vol", "20"), 2)
	if !reflect.DeepEqual(files, explainFiles(t, h)) {
		t.Fatal("failed positional explain wrote files")
	}
}

func TestExplainDoesNotExposeLearnedRecordFields(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'living'\n")
	must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
	const secret = "fixturesecretvalue"
	h.File("state/beam/learned", "BEAM_TV_living='lg 127.0.0.9 name="+secret+"'\nBEAM_SPEAKER_arc='sonos 127.0.0.9 name="+secret+"'\n", 0o600)
	for _, args := range [][]string{{"vol", "20"}, {"-s", "arc", "vol", "20"}} {
		r := h.Beam(append([]string{"explain", "--json"}, args...)...)
		plan := readExplain(t, r, 0)
		if plan.Complete || len(plan.Targets) != 1 || plan.Targets[0].Name != "" {
			t.Errorf("unexpected complete learned-record plan: %+v", plan)
		}
		if strings.Contains(r.Out+r.Err, secret) {
			t.Fatal("explain leaked an arbitrary learned-record field as a device name")
		}
	}

	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\nspeaker = 'arc'\n")
	h.File("state/beam/learned", "BEAM_SPEAKER_arc='sonos 127.0.0.9 name="+secret+"'\n", 0o600)
	status := readExplain(t, h.Beam("explain", "--json", "status", "--json"), 0)
	if status.Complete || len(status.Targets) != 2 || status.Targets[1].Name != "" {
		t.Errorf("status should have an incomplete speaker name: %+v", status)
	}
}

func TestExplainLearnedFieldCannotMisnameAnotherRoom(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'living'\n[tv.office]\nkind = 'lg'\nhost = '127.0.0.10'\n[speaker.desk]\nkind = 'sonos'\nhost = '127.0.0.10'\n")
	must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
	h.File("state/beam/learned", "BEAM_TV_living='lg 127.0.0.9 name=office'\nBEAM_SPEAKER_arc='sonos 127.0.0.9 name=desk'\n", 0o600)
	for _, args := range [][]string{{"vol", "20"}, {"-s", "arc", "vol", "20"}} {
		plan := readExplain(t, h.Beam(append([]string{"explain", "--json"}, args...)...), 0)
		if plan.Complete || len(plan.Targets) != 1 || plan.Targets[0].Name != "" {
			t.Errorf("learned field misnamed a room: %+v", plan)
		}
	}
}

func TestExplainStandaloneStatusWithoutHost(t *testing.T) {
	h := contract.New(t)
	h.ConfigTOML("[speaker.arc]\nkind='sonos'\n")
	p := readExplain(t, h.Beam("explain", "--json", "status", "--json"), 0)
	if p.Complete || len(p.Targets) != 1 || p.Targets[0].Role != "speaker" || p.Targets[0].Name != "arc" || p.Targets[0].AddressSource != "unconfigured" {
		t.Errorf("speaker-only status plan: %+v", p)
	}
	if r := h.Beam("status", "--json"); r.Code != 0 {
		t.Fatalf("actual status exit %d", r.Code)
	}
}

func TestExplainAlertIsExactIncompleteAndPrivate(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ForbidTools("avahi-resolve", "adb", "cast", "omarchy-shell")
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n[tv.box]\nkind = 'androidtv'\nhost = '127.0.0.10'\n")
	before := explainFiles(t, h)
	const private = "SYNTHETIC_PRIVATE_ALERT"
	r := h.Beam("explain", "--json", "-t", "living", "alert", "--for", "30s", private)
	plan := readExplain(t, r, 0)
	if plan.Command != "alert" || plan.Complete || len(plan.Targets) != 1 || plan.Targets[0].Name != "living" ||
		plan.Targets[0].Capability != "supported" || plan.Targets[0].Selection != "exact" {
		t.Errorf("unexpected alert plan: %+v", plan)
	}
	if strings.Contains(r.Out+r.Err, private) {
		t.Fatal("alert plan leaked text")
	}
	for _, args := range [][]string{
		{"-t", "liv", "alert", private}, {"-t", "=", "alert", private},
		{"alert", "--stdin"}, {"liv", "alert", private},
	} {
		refusal := readExplain(t, h.Beam(append([]string{"explain", "--json"}, args...)...), 2)
		if refusal.Complete || len(refusal.Targets) != 0 || refusal.Error == "" {
			t.Errorf("inexact alert: %+v", refusal)
		}
	}
	for _, cmd := range []string{"alert", "notify"} {
		const note = "--wake may turn the TV on"
		if p := readExplain(t, h.Beam("explain", "--json", "-t", "living", cmd, "--wake", private), 0); !slices.Contains(p.Notes, note) {
			t.Errorf("%s --wake isn't in the plan: %q", cmd, p.Notes)
		}
		if p := readExplain(t, h.Beam("explain", "--json", "-t", "living", cmd, "--", "--wake"), 0); slices.Contains(p.Notes, note) {
			t.Errorf("%s: a message is in the plan as the option: %q", cmd, p.Notes)
		}
	}
	conflict := readExplain(t, h.Beam("-t", "living", "box", "explain", "--json", "alert", private), 2)
	if conflict.Complete || len(conflict.Targets) != 0 || conflict.Error == "" {
		t.Errorf("conflicting alert selectors: %+v", conflict)
	}
	implicit := readExplain(t, h.With("BEAM_TV=living").Beam("explain", "--json", "alert", "--stdin"), 2)
	if implicit.Complete || len(implicit.Targets) != 0 || implicit.Error == "" {
		t.Errorf("implicit stdin alert: %+v", implicit)
	}
	// A saved speaker or a host override cannot route an alert to another device.
	refusal := readExplain(t, h.With("LGTV_HOST=127.0.0.10").Beam("explain", "--json", "alert", private), 1)
	if refusal.Complete || refusal.Error == "" {
		t.Error("a conflicting host was not refused")
	}
	unsupported := readExplain(t, h.Beam("explain", "--json", "-t", "box", "alert", private), 2)
	if unsupported.Complete || len(unsupported.Targets) != 1 || unsupported.Targets[0].Capability != "unsupported" {
		t.Errorf("unsupported alert: %+v", unsupported)
	}
	// Nothing should read stdin for an offline plan, even with a writer still open.
	p := h.Start("explain", "--json", "-t", "living", "alert", "--stdin")
	h.Within(5*time.Second, "the stdin alert plan without input", p.Ended)
	p.CloseInput()
	plan = readExplain(t, p.Wait(), 0)
	if plan.Complete || len(plan.Targets) != 1 || plan.Targets[0].Name != "living" {
		t.Errorf("stdin alert plan: %+v", plan)
	}
	if !reflect.DeepEqual(before, explainFiles(t, h)) {
		t.Fatal("alert plans changed scratch files")
	}
}

// What explain says is refused is refused by the command too, with the same exit code (#749).
func TestExplainRefusesWithTheCommandsExitCode(t *testing.T) {
	t.Parallel()
	kinds := []string{"lg", "samsung", "androidtv", "chromecast", "dlna", "cec"}
	conf := "default = 'lg'\n"
	for i, kind := range kinds {
		host := fmt.Sprintf("127.250.250.%d", 230+i)
		if kind == "cec" {
			host = "auto"
		}
		conf += "[tv." + kind + "]\nkind = '" + kind + "'\nhost = '" + host + "'\n"
	}
	h := orderHome(t, conf, nil)
	refused := 0
	for _, kind := range kinds {
		for _, words := range [][]string{{"notify", "hi"}, {"app", "netflix"}, {"apps"}, {"apps", "--all"}, {"input", "1"}, {"key", "up"},
			{"type", "hi"}, {"gridtype", "hi"}, {"shot"}, {"peek"}, {"open", "https://example.org"}, {"youtube", "dQw4w9WgXcQ"},
			{"close", "netflix"}, {"devmode", "status"}, {"remote"}, {"pair"}, {"play"}, {"ff"}, {"off"},
			{"tv", "notify", "hi"}, {"tv", "app", "netflix"}, {"tv", "apps"}, {"tv", "dance"}, {"tv", "screen", "off"}, {"nothing_like_it"}} {
			args := append([]string{"-t", kind}, words...)
			plan := h.Beam(append([]string{"explain"}, args...)...)
			if plan.Code == 0 { // the command would ask the TV
				continue
			}
			refused++
			if r := h.Beam(args...); r.Code != plan.Code {
				t.Errorf("%q: exit %d (%q), and explain's is %d (%q)", args, r.Code, r.Err, plan.Code, plan.Out)
			}
		}
	}
	if refused < 20 {
		t.Errorf("explain refused only %d of them", refused)
	}
}

// A private message needs the TV's whole name on the command line; explain says so too (#749).
func TestExplainAPrivateMessagesTV(t *testing.T) {
	t.Parallel()
	h := orderHome(t, orderTVs, nil)
	refused := func(h *contract.Home, explain, command []string) {
		t.Helper()
		plan := readExplain(t, h.Beam(explain...), 2)
		if plan.Error != "notify --stdin needs an explicit, exact TV name (-t NAME)" {
			t.Errorf("%q: %+v", explain, plan)
		}
		h.Beam(command...).Want(2, "", "beam: notify --stdin needs an explicit, exact TV name (-t NAME)\n")
	}
	private := []string{"notify", "--stdin"}
	with := func(before []string, after ...string) []string { return append(append(before, after...), private...) }
	refused(h, with(nil, "explain", "--json"), private)
	refused(h, with(nil, "explain", "--json", "tv"), with(nil, "tv"))
	refused(h.With("BEAM_TV=bedroom"), with(nil, "explain", "--json"), private)
	refused(h, with(nil, "explain", "--json", "-t", "bed"), with(nil, "-t", "bed"))
	refused(h, with(nil, "-t", "bed", "explain", "--json"), with(nil, "-t", "bed"))
	refused(h, with(nil, "explain", "--json", "bed"), with(nil, "bed"))
	refused(h, with(nil, "bed", "explain", "--json"), with(nil, "bed"))
	refused(h, with(nil, "-t", "bedroom", "bed", "explain", "--json"), with(nil, "-t", "bedroom", "bed"))
	for _, explain := range [][]string{with(nil, "explain", "--json", "-t", "bedroom"), with(nil, "-t", "bedroom", "explain", "--json"),
		with(nil, "-t", "=bedroom", "explain", "--json"), with(nil, "explain", "--json", "bedroom"), with(nil, "bedroom", "explain", "--json"),
		{"explain", "--json", "notify", "--", "--stdin"}} {
		plan := readExplain(t, h.Beam(explain...), 0)
		if len(plan.Targets) != 1 || plan.Targets[0].Name != "bedroom" {
			t.Errorf("%q: %+v", explain, plan)
		}
	}
}
