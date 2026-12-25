//go:build linux || darwin

package demo

import (
	"reflect"
	"testing"
)

func TestPromptParsesLiteralArguments(t *testing.T) {
	for _, c := range []struct {
		line string
		want []string
	}{
		{`rimokon cast "/a video/clip.mp4"`, []string{"rimokon", "cast", "/a video/clip.mp4"}},
		{`rimokon type 'literal $HOME'`, []string{"rimokon", "type", "literal $HOME"}},
		{`rimokon key home`, []string{"rimokon", "key", "home"}},
		{`rimokon cast /a\ video.mp4`, []string{"rimokon", "cast", "/a video.mp4"}},
		{`rimokon type "a\"b"`, []string{"rimokon", "type", `a"b`}},
	} {
		got, err := parseLine(c.line)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q -> %q, %v; want %q", c.line, got, err, c.want)
		}
	}
	for _, line := range []string{`rimokon cast "unterminated`, `rimokon cast x | cat`, `rimokon status; rimokon discover`, `rimokon cast $(echo x)`, `BEAM_TV=real rimokon status`, "rimokon key HOME\x00", `rimokon cast x > y`, `rimokon cast x &`} {
		if _, err := parseLine(line); err == nil {
			t.Errorf("accepted invalid prompt syntax %q", line)
		}
	}
}

func TestDemoCommandAllowlist(t *testing.T) {
	allowed := [][]string{
		{"rimokon", "status"}, {"rimokon", "status", "--json"}, {"rimokon", "vol", "up"}, {"rimokon", "tv", "vol", "up"}, {"rimokon", "tv", "key", "HOME"},
		{"rimokon", "key", "home"}, {"rimokon", "sonos", "volume"}, {"rimokon", "sonos", "relative_volume", "-5"}, {"rimokon", "remote"},
		{"rimokon", "cast", "status"}, {"cast", "status", "--json"},
		{"rimokon", "cast", "sample.mp4"}, {"cast", "play", "sample.mp4"}, {"cast", "add", "sample.mp4"}, {"cast", "pause"},
		{"cast", "jump", "2"}, {"cast", "seek", "0:15"}, {"cast", "seek", "+10"}, {"cast", "seek", "-10"}, {"rimokon", "-t", "=demo_tv", "status"}, {"rimokon", "-s", "=demo_speaker", "status", "--json"}, {"rimokon", "-t", "demo_tv", "tv", "app", "YouTube"}, {"rimokon", "apps", "--json"},
		{"rimokon", "tvs", "--json"}, {"rimokon", "mute"}, {"rimokon", "type", "demo text"},
	}
	for _, words := range allowed {
		if _, err := authorize(words, ""); err != nil {
			t.Errorf("allowed command %q refused: %v", words, err)
		}
	}
	for _, words := range [][]string{
		{"rimokon", "remote", "--window"}, {"rimokon", "cast", "--window"}, {"rimokon", "discover"}, {"rimokon", "setup"}, {"rimokon", "menu", "install"}, {"rimokon", "screen", "setup"}, {"rimokon", "mpris"},
		{"rimokon", "firewall"}, {"rimokon", "devmode", "renew"}, {"rimokon", "pair"}, {"rimokon", "tv", "on"}, {"rimokon", "key", "POWER"}, {"rimokon", "off"},
		{"rimokon", "-t", "other", "vol", "up"}, {"rimokon", "-t", "==demo_tv", "status"}, {"rimokon", "-s", "=real", "status"}, {"rimokon", "-s", "real", "vol", "up"}, {"rimokon", "tv", "host"}, {"rimokon", "cast", "--all", "sample.mp4"},
		{"rimokon", "cast", "https://example.invalid/video"}, {"rimokon", "cast", "--library", "a"}, {"rimokon", "cast", "--to", "other", "sample.mp4"},
		{"rimokon", "cast", "../clip.mp4"}, {"rimokon", "cast", "/chosen/clip.mp4", "--all"}, {"rimokon", "remote", "--foo"}, {"rimokon", "pipe"},
		{"rimokon", "sonos", "group", "real"}, {"rimokon", "tv", "app", "YouTube", "--params", "anything"}, {"rimokon", "youtube", "search", "query"},
		{"rimokon", "vol", "101"}, {"rimokon", "cast", "quit"}, {"rimokon", "scene"}, {"bash", "-c", "rimokon discover"}, {"cast", "play", "file:///clip.mp4"},
	} {
		if _, err := authorize(words, ""); err == nil {
			t.Errorf("unsafe command accepted: %q", words)
		}
	}
}

func TestDemoActionKeepsPrivateInputOutOfArguments(t *testing.T) {
	text, err := authorize([]string{"rimokon", "type", "private words"}, "")
	if err != nil || !reflect.DeepEqual(text.Args, []string{"type", "--stdin"}) || text.Input != "private words" {
		t.Fatalf("text action: %+v %v", text, err)
	}
	media, err := authorize([]string{"rimokon", "cast", "sample.mp4"}, "")
	if err != nil || !media.Sample || !reflect.DeepEqual(media.Args, []string{"cast", "play", "--stdin"}) || media.Input != "" {
		t.Fatalf("media action: %+v %v", media, err)
	}
	if _, err := authorize([]string{"cast", "play", "--stdin"}, "sample.mp4\nhttps://example.invalid/video"); err == nil {
		t.Fatal("multi-line input accepted")
	}
	if _, err := authorize([]string{"rimokon", "status"}, "unexpected input"); err == nil {
		t.Fatal("unexpected command input accepted")
	}
	if _, err := authorize([]string{"rimokon", "type", "--stdin"}, "control\x00"); err == nil {
		t.Fatal("control input accepted")
	}
}

func TestExactSpeakerSelectorRetainsSpeakerMode(t *testing.T) {
	a, err := authorize([]string{"rimokon", "-s", "=demo_speaker", "status", "--json"}, "")
	if err != nil || !reflect.DeepEqual(a.Args, []string{"-s", "=demo_speaker", "status", "--json"}) {
		t.Fatalf("speaker target was lost: %+v %v", a, err)
	}
}

func TestDemoRemoteCommands(t *testing.T) {
	for _, args := range [][]string{
		{"status", "--json", "--remote-controls"},
		{"-t", "=demo_tv", "tv", "input", "--json"},
		{"-t", "=demo_tv", "tv", "input", "--exact", "HDMI_2"},
		{"-s", "=demo_speaker", "status", "--json", "--remote-controls"},
		{"-s", "=demo_speaker", "sonos", "pause"},
		{"-s", "=demo_speaker", "vol", "up"},
	} {
		a, err := authorize(append([]string{"rimokon"}, args...), "")
		if err != nil {
			t.Errorf("%v: %v", args, err)
			continue
		}
		if args[0] == "-s" && !reflect.DeepEqual(a.Args, args) {
			t.Errorf("lost speaker target: %q", a.Args)
		}
	}
	for _, args := range [][]string{
		{"apps", "--json", "--remote-controls"}, {"cast", "status", "--json", "--remote-controls"},
		{"status", "--json", "--remote-controls", "--all"},
		{"-t", "=other", "tv", "input", "--json"}, {"-t", "=other", "tv", "input", "--exact", "HDMI_1"},
		{"-s", "=other", "vol", "up"}, {"-s", "=other", "sonos", "pause"},
		{"input", "--exact", "--help"}, {"input", "--exact", "../chosen.mp4"},
		{"input", "--exact", "https://example.invalid/input"}, {"input", "--exact", "HDMI_1", "--all"},
	} {
		if _, err := authorize(append([]string{"rimokon"}, args...), ""); err == nil {
			t.Errorf("allowed %q", args)
		}
	}
}

func TestDemoContextualYouTubeIsOnlyAnLGCommand(t *testing.T) {
	args := []string{"youtube", "search", "--on-tv", "--stdin"}
	a, err := authorize(append([]string{"rimokon", "-t", "=demo_tv"}, args...), "rain")
	if err != nil || !reflect.DeepEqual(a.Args, args) || a.Input != "rain" {
		t.Fatalf("local simulated search: %+v %v", a, err)
	}
	for _, words := range [][]string{
		{"rimokon", "youtube", "search", "--stdin"}, {"rimokon", "youtube", "search", "--on-tv", "rain"},
		{"rimokon", "-s", "demo_speaker", "youtube", "search", "--on-tv", "--stdin"},
		{"rimokon", "youtube", "search", "--on-tv", "--stdin", "--json"},
	} {
		if _, err := authorize(words, "rain"); err == nil {
			t.Errorf("unsafe search: %q", words)
		}
	}
	for _, val := range []string{"", "https://example.invalid/file", "rain\nmore"} {
		if _, err := authorize(append([]string{"rimokon"}, args...), val); err == nil {
			t.Error("allowed link or invalid input")
		}
	}
}
