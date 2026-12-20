package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

// Direct parser corpus from tests/contract/test_config.py. The strict command boundary
// refuses shell constructs; this low-level parser retains its interpretation for diagnostics
// and old settings migration, without executing any code.
func TestPortedConfigParser(t *testing.T) {
	sandbox(t)
	t.Setenv("HOME_X", "/home/x y")
	t.Setenv("UNSET_X", "")
	cases := []struct{ line, key, want string }{
		{"A=plain", "A", "plain"},
		{"  export   B='single quoted'  # comment", "B", "single quoted"},
		{"C=\"double $HOME_X and ${HOME_X}y and \\\"q\\\" \\\\ \\$ \\` \\x\"", "C", "double /home/x y and /home/x yy and \"q\" \\ $ ` \\x"},
		{"D=a#b", "D", "a#b"},
		{"E=a #b", "E", "a"},
		{"F=\"unterminated", "F", ""},
		{"G='unterminated", "G", ""},
		{"H=a\\ b\\", "H", "a b"},
		{"I=$HOME_X/x", "I", "/home/x y/x"},
		{"J=\"$HOME_X\"x", "J", "/home/x yx"},
		{"K=$UNSET_X:${UNSET_X}:$:$1:${A:$", "K", "::$:$1:${A:$"},
		{"L='$HOME_X'", "L", "$HOME_X"},
		{"M=", "M", ""},
		{"1N=x", "1N", ""},
		{"O =x", "O", ""},
		{" P=nbsp-indented", "P", "nbsp-indented"},
		{"exportQ=x", "exportQ", "x"},
		{"export=x", "export", "x"},
		{"# R=x", "R", ""},
		{"S=first", "S", "second"},
		{"S=second", "S", "second"},
		{"T=a\tb   c", "T", "a b c"},
		{"U=café مرحبا", "U", "café مرحبا"},
		{"V='a'\"b\"c", "V", "abc"},
		{"W=a'b c'd", "W", "ab cd"},
		{"X=\"\"", "X", ""},
		{"Y=  ", "Y", ""},
		{"Z=x;y|z", "Z", "x;y|z"},
		{"export\tZA=tabbed", "ZA", "tabbed"},
		{"ZB=\\$HOME_X", "ZB", "$HOME_X"},
		{"ZC=\"a\\nb\"", "ZC", "a\\nb"},
		{"ZD=${HOME_X}${HOME_X}", "ZD", "/home/x y/home/x y"},
		{"ZE=\"#not a comment\"", "ZE", "#not a comment"},
		{"ZF=x # y \"unterminated", "ZF", "x"},
		{"ZG=\"  spaced  \"", "ZG", "  spaced  "},
		{"zh_lower=ok", "zh_lower", "ok"},
		{"S2=keep", "S2", "keep"},
		{"S2='broken", "S2", "keep"},
		{"B1=q\u001fq", "B1", "q\u001fq"},
		{"B2=　spaced", "B2", "　spaced"},
		{"　B3=ideographic-indent", "B3", "ideographic-indent"},
		{"B4=İΣ", "B4", "İΣ"},
	}
	var text strings.Builder
	for i, c := range cases {
		text.WriteString(c.line)
		if i < 20 {
			text.WriteString("\r\n")
		} else {
			text.WriteByte('\n')
		}
	}
	d := ParseSettings(text.String())
	for _, c := range cases {
		if got := d.Value(c.key); got != c.want {
			t.Errorf("%s: %q, want %q", c.key, got, c.want)
		}
	}
	d = ParseSettings("A1=x\u001cA2=y\u000bA3=z\fA4=w\u001dA5=v\u001eA6=uA7=t A8=s A9=r\rA10=q\r\nA11=p\n")
	for i, v := range "xyzwvutsrqp" {
		if got := d.Value(fmt.Sprintf("A%d", i+1)); got != string(v) {
			t.Errorf("line break %d: %q", i+1, got)
		}
	}
}

const portedConfig = "BEAM_TV=bed\nBEAM_TV_living_room=\"lg 192.168.1.20 mac=aa:bb:cc:dd:ee:ff sonos=arc\"\nBEAM_TV_bed=\"androidtv 192.168.1.31\"\nBEAM_TV_Bad=\"lg 1.2.3.4\"\nBEAM_TV_desk=\"cec auto addr=5\"\nBEAM_TV_weird=\"WebOS\"\nBEAM_TV_kv=\"mac=11 dlna 10.0.0.9 =odd extra words\"\nBEAM_SONOS_arc=192.168.1.40\nBEAM_SONOS_Kitchen=1.1.1.1\n"
const portedLearned = "BEAM_TV_living_room=\"lg 10.0.0.5 mac=00:11 sonos=old\"\nBEAM_TV_bed=\"androidtv 10.0.0.31 mac=22:33\"\nBEAM_TV_learned_only=\"samsung 10.0.0.7\"\nBEAM_SONOS_extra=10.0.0.50\n"
const portedTVs = "  living_room    lg         192.168.1.20     mac=aa:bb:cc:dd:ee:ff  sonos=arc\n* bed            androidtv  192.168.1.31     mac=22:33\n  learned_only   samsung    10.0.0.7\n  desk           cec        auto\n  weird          lg\n  kv             dlna       10.0.0.9         mac=11\n"
const portedTVsJSON = "[{\"name\": \"living_room\", \"mac\": \"aa:bb:cc:dd:ee:ff\", \"sonos\": \"arc\", \"kind\": \"lg\", \"host\": \"192.168.1.20\", \"current\": false}, {\"name\": \"bed\", \"mac\": \"22:33\", \"kind\": \"androidtv\", \"host\": \"192.168.1.31\", \"current\": true}, {\"name\": \"learned_only\", \"kind\": \"samsung\", \"host\": \"10.0.0.7\", \"current\": false}, {\"name\": \"desk\", \"addr\": \"5\", \"kind\": \"cec\", \"host\": \"auto\", \"current\": false}, {\"name\": \"weird\", \"kind\": \"lg\", \"current\": false}, {\"name\": \"kv\", \"mac\": \"11\", \"\": \"odd\", \"kind\": \"dlna\", \"host\": \"10.0.0.9\", \"current\": false}]\n"

func TestPortedConfigListsAndResolution(t *testing.T) {
	sandbox(t)
	t.Setenv("BEAM_SPEAKER", "")
	write(t, ConfigFile(), portedConfig)
	write(t, LearnedFile(), portedLearned)
	checkList := func(list func(bool, io.Writer) error, json bool, want string) {
		t.Helper()
		var out bytes.Buffer
		if err := list(json, &out); err != nil || out.String() != want {
			t.Errorf("list = %q, %v; want %q", out.String(), err, want)
		}
	}
	checkList(ListTVs, false, portedTVs)
	checkList(ListTVs, true, portedTVsJSON)
	checkList(ListSpeakers, false, "  extra          sonos      10.0.0.50\n  arc            sonos      192.168.1.40\n")
	checkList(ListSpeakers, true, `[{"name": "extra", "kind": "sonos", "host": "10.0.0.50"}, {"name": "arc", "kind": "sonos", "host": "192.168.1.40"}]`+"\n")
	s, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"BEAM_TV_bed": "androidtv 192.168.1.31 mac=22:33", "BEAM_TV_living_room": "lg 192.168.1.20 mac=aa:bb:cc:dd:ee:ff sonos=arc"} {
		if got := s.Value(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	for _, c := range []struct{ tv, sp, name, kind, host, sname, shost string }{
		{"", "", "bed", "androidtv", "192.168.1.31", "", ""},
		{"living", "", "living_room", "lg", "192.168.1.20", "arc", "192.168.1.40"},
		{"samsung", "", "learned_only", "samsung", "10.0.0.7", "", ""},
		{"", "arc", "bed", "androidtv", "192.168.1.31", "arc", "192.168.1.40"},
		{"", "10.0.0.50", "bed", "androidtv", "192.168.1.31", "extra", "10.0.0.50"},
		{"", "192.0.2.9", "bed", "androidtv", "192.168.1.31", "", "192.0.2.9"},
		{"bed", "extra", "bed", "androidtv", "192.168.1.31", "extra", "10.0.0.50"},
	} {
		tv, err := ResolveTV(c.tv, s)
		if err != nil || tv.Value("name") != c.name || tv.Value("kind") != c.kind || tv.Value("host") != c.host {
			t.Errorf("TV %q: %v, %v", c.tv, tv, err)
			continue
		}
		sp, err := ResolveSpeaker(c.sp, tv, s, false)
		if sp == nil {
			sp = NewDict()
		}
		if err != nil || sp.Value("name") != c.sname || sp.Value("host") != c.shost {
			t.Errorf("speaker %q: %v, %v", c.sp, sp, err)
		}
	}
	t.Setenv("BEAM_TV", "desk")
	if tv, err := ResolveTV("", s); err != nil || tv.Value("name") != "desk" {
		t.Errorf("BEAM_TV: %v %v", tv, err)
	}
	t.Setenv("BEAM_TV", "")
	for word, want := range map[string]string{"bed": "bed", "living": "living_room", "Living Room": "living_room", "learned": "learned_only", "de": "desk", "lg": "", "l": "", "nope": "", "": ""} {
		got, ok := TVNamed(word, s)
		if got != want || ok != (want != "") {
			t.Errorf("TVNamed(%q) = %q, %v", word, got, ok)
		}
	}
	for word, want := range map[string]string{"lg": "no TV called 'lg' (known: living_room, bed, learned_only, desk, weird, kv)", "nope": "no TV called 'nope' (known: living_room, bed, learned_only, desk, weird, kv)", "l": "no TV called 'l' (several match: living_room, learned_only)", "it's": `no TV called "it's" (known: living_room, bed, learned_only, desk, weird, kv)`} {
		if _, err := ResolveTV(word, s); err == nil || err.Error() != want {
			t.Errorf("ResolveTV(%q) = %v", word, err)
		}
	}
	if _, err := ResolveSpeaker("k", nil, s, false); err == nil || err.Error() != "no speaker called 'k' (known: extra, arc)" {
		t.Errorf("speaker error: %v", err)
	}
	t.Setenv("BEAM_TV", "gone")
	checkList(ListTVs, false, strings.Replace(portedTVs, "* bed", "  bed", 1))
	t.Setenv("BEAM_TV", "")
	write(t, ConfigFile(), "")
	write(t, LearnedFile(), "")
	checkList(ListTVs, true, "[]\n")
	checkList(ListSpeakers, true, "[]\n")
	if _, err := ResolveSpeaker("x", nil, NewDict(), false); err == nil || err.Error() != "no speaker called 'x' (known: none yet; run: beam setup)" {
		t.Errorf("empty speaker error: %v", err)
	}
}

func TestPortedSettingsEnvironmentAndExample(t *testing.T) {
	sandbox(t)
	write(t, ConfigFile(), "DLNA_PORT=9000\nEMPTY=\n")
	for _, env := range []string{"", "9100", ""} {
		t.Setenv("DLNA_PORT", env)
		want := "9000"
		if env != "" {
			want = env
		}
		if got, err := Setting("DLNA_PORT", ""); got != want || err != nil {
			t.Errorf("port = %q, %v", got, err)
		}
	}
	for _, key := range []string{"EMPTY", "MISSING"} {
		t.Setenv(key, "")
		if got, err := Setting(key, ""); got != "" || err != nil {
			t.Errorf("%s: %q %v", key, got, err)
		}
	}
	data, err := os.ReadFile("../../../../examples/config")
	if err != nil {
		t.Fatal(err)
	}
	write(t, ConfigFile(), string(data))
	for _, key := range []string{"BEAM_TV", "DLNA_PORT", "CAST_HWENC", "BEAM_VIDEO_DIRS"} {
		t.Setenv(key, "")
		if got, err := Setting(key, ""); got != "" || err != nil {
			t.Errorf("example %s: %q %v", key, got, err)
		}
	}
	var out bytes.Buffer
	if err := ListTVs(true, &out); err != nil || out.String() != "[]\n" {
		t.Errorf("example TVs: %q, %v", out.String(), err)
	}
	if err := os.Remove(ConfigFile()); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := ListSpeakers(true, &out); err != nil || out.String() != "[]\n" {
		t.Errorf("missing config speakers: %q, %v", out.String(), err)
	}
}

func TestPortedSettingsListEscapesAndTVName(t *testing.T) {
	sandbox(t)
	write(t, ConfigFile(), `BEAM_TV=foo
BEAM_TV_foo="lg 1.2.3.4 name=bar current=x"
BEAM_TV_baz="dlna 1.2.3.5"
`)
	var out bytes.Buffer
	if err := ListTVs(true, &out); err != nil || out.String() != `[{"name": "bar", "current": true, "kind": "lg", "host": "1.2.3.4"}, {"name": "baz", "kind": "dlna", "host": "1.2.3.5", "current": false}]`+"\n" {
		t.Errorf("name JSON: %q %v", out.String(), err)
	}
	out.Reset()
	if err := ListTVs(false, &out); err != nil || out.String() != "* bar            lg         1.2.3.4\n  baz            dlna       1.2.3.5\n" {
		t.Errorf("name table: %q %v", out.String(), err)
	}
	out.Reset()
	write(t, ConfigFile(), "BEAM_TV_u=\"lg hé📺 mac=\\\"x\\\\y\\\"\tsonos=\x01\"\n")
	if err := ListTVs(true, &out); err != nil || out.String() != `[{"name": "u", "mac": "\"x\\y\"", "sonos": "\u0001", "kind": "lg", "host": "h\u00e9\ud83d\udcfa", "current": true}]`+"\n" {
		t.Errorf("escape JSON: %q %v", out.String(), err)
	}
	// Quoting in the removed shell-env serialization is now a typed host value.
	write(t, ConfigFile(), "BEAM_TV_q=\"lg it's\"\nBEAM_TV_u=\"lg café:1\"\nBEAM_TV_s=\"lg a@b%c+d:f,g.h/i-j_k\"\n")
	s, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"q": "it's", "u": "café:1", "s": "a@b%c+d:f,g.h/i-j_k"} {
		tv, err := ResolveTV(name, s)
		if err != nil || tv.Value("host") != want {
			t.Errorf("%s: %v %v", name, tv, err)
		}
	}
}

func TestPortedSettingsEditor(t *testing.T) {
	home := sandbox(t)
	t.Setenv("BEAM_NOPE", "")
	parsed := ParseSettings("A='$HOME/x'\nB=\"$HOME/x\"\nC=$HOME/x\nD=\"$BEAM_NOPE\"\nE=it\\'s\n" +
		"F=\"$HOME\"suffix\nG=$HOME\"suffix\"\nH=\"$HOME\"\"$HOME\"\nI=\"x$HOME\"/y\n")
	for key, want := range map[string]string{"A": "$HOME/x", "B": home + "/x", "C": home + "/x", "D": "", "E": "it's", "F": home + "suffix", "G": home + "suffix", "H": home + home, "I": "x" + home + "/y"} {
		if got := parsed.Value(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	write(t, ConfigFile(), "# mine\n# BEAM_SONOS=1.2.3.4\nBEAM_TV=samsung\n")
	for _, entry := range [][2]string{{"BEAM_SONOS", "10.0.0.9"}, {"BEAM_TV", "lg"}, {"BEAM_TV_HOST", "10.0.0.2"}} {
		if err := saveSetting(entry[0], entry[1]); err != nil {
			t.Fatal(err)
		}
	}
	if got := read(t, ConfigFile()); got != "# mine\nBEAM_SONOS=10.0.0.9\nBEAM_TV=lg\nBEAM_TV_HOST=10.0.0.2\n" {
		t.Errorf("save = %q", got)
	}
	if err := changeSettings(func(c *change) error { return c.remove("BEAM_TV_HOST", "") }); err != nil || strings.Contains(read(t, ConfigFile()), "BEAM_TV_HOST") {
		t.Errorf("remove host: %v, %q", err, read(t, ConfigFile()))
	}
	if err := saveSetting("BEAM_VIDEO_DIRS", "$HOME/odd dir"); err != nil {
		t.Fatal(err)
	}
	before := read(t, ConfigFile())
	st, err := os.Stat(ConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	if err := saveSetting("BEAM_VIDEO_DIRS", "$HOME/odd dir"); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(ConfigFile())
	if err != nil || read(t, ConfigFile()) != before || !after.ModTime().Equal(st.ModTime()) {
		t.Errorf("resaving literal value changed the file: %v", err)
	}
	if d, err := Settings(); err != nil || d.Value("BEAM_VIDEO_DIRS") != "$HOME/odd dir" {
		t.Errorf("literal value: %v %v", d, err)
	}
	write(t, ConfigFile(), "# BEAM_TV=bedroom   (an example)\nBEAM_TV=living\nexport BEAM_TV=old\n")
	if err := saveSetting("BEAM_TV", "bedroom"); err != nil || read(t, ConfigFile()) != "# BEAM_TV=bedroom   (an example)\nBEAM_TV=bedroom\n" {
		t.Errorf("duplicate assignments: %v %q", err, read(t, ConfigFile()))
	}
	if err := changeSettings(func(c *change) error { return c.remove("BEAM_TV", "") }); err != nil || read(t, ConfigFile()) != "# BEAM_TV=bedroom   (an example)\n" {
		t.Errorf("remove leaves example: %v %q", err, read(t, ConfigFile()))
	}
}

func TestPortedSpeakerSelection(t *testing.T) {
	sandbox(t)
	t.Setenv("BEAM_SPEAKER", "")
	write(t, ConfigFile(), `BEAM_SONOS_both=10.0.0.1
BEAM_SPEAKER_den="Denon 10.0.0.2 pid=7"
BEAM_SPEAKER_amp="yamaha amp.local zone=zone2 port=8080"
BEAM_SPEAKER_bare=10.0.0.4
BEAM_SPEAKER_odd="zone=x"
BEAM_SPEAKER_cc="nest 10.0.0.6"
BEAM_SPEAKER_both="heos 10.0.0.9"
BEAM_SPEAKER_k1="heos"
BEAM_SPEAKER_Bad="heos 1.1.1.1"
BEAM_TV_tv="lg 10.0.0.20 speaker=den cast=abc"
BEAM_TV_old="lg 10.0.0.21 sonos=both speaker=amp"
`)
	const want = `[{"name": "both", "kind": "heos", "host": "10.0.0.9"}, {"name": "den", "pid": "7", "kind": "heos", "host": "10.0.0.2"}, {"name": "amp", "zone": "zone2", "port": "8080", "kind": "musiccast", "host": "amp.local"}, {"name": "bare", "kind": "sonos", "host": "10.0.0.4"}, {"name": "odd", "zone": "x", "kind": ""}, {"name": "cc", "kind": "chromecast", "host": "10.0.0.6"}, {"name": "k1", "kind": "heos"}]`
	var out bytes.Buffer
	if err := ListSpeakers(true, &out); err != nil || out.String() != want+"\n" {
		t.Errorf("speaker list: %q, %v", out.String(), err)
	}
	out.Reset()
	const speakerTable = "  both           heos       10.0.0.9\n  den            heos       10.0.0.2\n" +
		"  amp            musiccast  amp.local\n  bare           sonos      10.0.0.4\n" +
		"  odd                       \n  cc             chromecast 10.0.0.6\n" +
		"  k1             heos       \n"
	if err := ListSpeakers(false, &out); err != nil || out.String() != speakerTable {
		t.Errorf("speaker table: %q, %v", out.String(), err)
	}
	out.Reset()
	const tvTable = "* tv             lg         10.0.0.20        speaker=den  cast=abc\n" +
		"  old            lg         10.0.0.21        sonos=both  speaker=amp\n"
	if err := ListTVs(false, &out); err != nil || out.String() != tvTable {
		t.Errorf("TV table: %q, %v", out.String(), err)
	}
	s, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ tv, sp, name, kind, host, pid, zone, port string }{
		{"", "", "den", "heos", "10.0.0.2", "7", "", ""},
		{"old", "", "amp", "musiccast", "amp.local", "", "zone2", "8080"},
		{"", "10.0.0.9", "both", "heos", "10.0.0.9", "", "", ""},
		{"", "heos:10.0.0.2", "den", "heos", "10.0.0.2", "7", "", ""},
		{"", "musiccast:10.0.0.2", "", "musiccast", "10.0.0.2", "", "", ""},
		{"", "Marantz:recv-1.lan", "", "heos", "recv-1.lan", "", "", ""},
		{"", "yamaha:fe80:0::1", "", "musiccast", "fe80::1", "", "", ""},
		{"", "10.0.0.99", "", "sonos", "10.0.0.99", "", "", ""},
		{"", "am", "amp", "musiccast", "amp.local", "", "zone2", "8080"},
		{"", "sonos:010.0.0.1", "", "sonos", "010.0.0.1", "", "", ""},
		{"", "musiccast:receiver", "", "musiccast", "receiver", "", "", ""},
		{"", "heos:fe80::1", "", "heos", "fe80::1", "", "", ""},
		{"", "Denon:192.0.2.7", "", "heos", "192.0.2.7", "", "", ""},
		{"", "yamaha:receiver", "", "musiccast", "receiver", "", "", ""},
	} {
		tv, err := ResolveTV(c.tv, s)
		if err != nil {
			t.Fatal(err)
		}
		sp, err := ResolveSpeaker(c.sp, tv, s, false)
		if err != nil || sp == nil || sp.Value("name") != c.name || sp.Value("kind") != c.kind || sp.Value("host") != c.host || sp.Value("pid") != c.pid || sp.Value("zone") != c.zone || sp.Value("port") != c.port {
			t.Errorf("speaker %q: %v %v", c.sp, sp, err)
		}
	}
	for _, bad := range []string{"heos:a b", "heos:-x", "heos:a..b", "heos:", "receiver", "foo:10.0.0.1"} {
		if _, err := ResolveSpeaker(bad, nil, s, false); err == nil {
			t.Errorf("accepted speaker %q", bad)
		}
	}
	t.Setenv("BEAM_SONOS", "den")
	t.Setenv("BEAM_SPEAKER", "bare")
	if sp, err := ResolveSpeaker("", nil, s, false); err != nil || sp.Value("name") != "bare" {
		t.Errorf("speaker environment: %v %v", sp, err)
	}
	t.Setenv("BEAM_SPEAKER", "")
	if sp, err := ResolveSpeaker("", nil, s, false); err != nil || sp.Value("name") != "den" {
		t.Errorf("legacy speaker environment: %v %v", sp, err)
	}
	t.Setenv("BEAM_SONOS", "")
	if err := AddSpeaker("100", "heos", "192.0.2.41"); err != nil {
		t.Fatal(err)
	}
	s, err = Settings()
	if err != nil {
		t.Fatal(err)
	}
	if sp, err := ResolveSpeaker("100", nil, s, false); err != nil || sp.Value("name") != "100" || sp.Value("kind") != "heos" || sp.Value("host") != "192.0.2.41" {
		t.Errorf("name before address: %v %v", sp, err)
	}
}

func TestPortedSpeakerLinkMerge(t *testing.T) {
	sandbox(t)
	write(t, ConfigFile(), `BEAM_TV_a="lg 1.1.1.1 speaker=den"
BEAM_TV_b="lg 1.1.1.2 mac=m"
BEAM_TV_c="lg 1.1.1.3 sonos="
`)
	write(t, LearnedFile(), `BEAM_TV_a="lg 9.9.9.1 sonos=old mac=x"
BEAM_TV_b="lg 9.9.9.2 sonos=old speaker=s"
BEAM_TV_c="lg 9.9.9.3 speaker=s"
`)
	s, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"BEAM_TV_a": "lg 1.1.1.1 mac=x speaker=den", "BEAM_TV_b": "lg 1.1.1.2 sonos=old speaker=s mac=m", "BEAM_TV_c": "lg 1.1.1.3 speaker=s"} {
		if got := s.Value(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	write(t, ConfigFile(), "")
	write(t, LearnedFile(), "")
	for _, err := range []error{AddTV("living", "lg", "10.0.0.2"), AddSpeaker("arc", "sonos", "10.0.0.9"), AddSpeaker("den", "heos", "10.0.0.11"), LinkSpeaker("living", "arc")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, line := range []string{"BEAM_SONOS_arc=10.0.0.9\n", "BEAM_SPEAKER_den='heos 10.0.0.11'\n", "BEAM_TV_living='lg 10.0.0.2 sonos=arc'\n"} {
		if !strings.Contains(read(t, ConfigFile()), line) {
			t.Errorf("missing setting %q", line)
		}
	}
	if err := LinkSpeaker("living", "den"); err != nil {
		t.Fatal(err)
	}
	if err := AddTV("living", "lg", "10.0.0.5"); err != nil {
		t.Fatal(err)
	}
	if s, err := Settings(); err != nil || s.Value("BEAM_TV_living") != "lg 10.0.0.5 speaker=den" {
		t.Errorf("address update: %v %v", s, err)
	}
	if err := LinkSpeaker("living", ""); err != nil {
		t.Fatal(err)
	}
	if s, err := Settings(); err != nil || s.Value("BEAM_TV_living") != "lg 10.0.0.5" {
		t.Errorf("unlink: %v %v", s, err)
	}
}

func TestPortedCastFieldSetting(t *testing.T) {
	sandbox(t)
	const id = "d89cdfce-102d-4ea7-9a14-39c74c620fb1"
	write(t, ConfigFile(), `BEAM_TV_bedroom="androidtv 192.0.2.31 mac=aa:bb:cc:dd:ee:ff"
BEAM_TV_den="androidtv 192.0.2.32"
BEAM_TV_living="lg 192.0.2.20"
BEAM_TV_kitchen="chromecast 192.0.2.40"
`)
	if err := SetCast("bedroom", id); err != nil {
		t.Fatal(err)
	}
	before := read(t, ConfigFile())
	if !strings.Contains(before, "cast="+id) || !strings.Contains(before, "mac=aa:bb:cc:dd:ee:ff") || TVKinds["googlecast"] != "chromecast" {
		t.Errorf("cast identity: %q", before)
	}
	for _, c := range [][2]string{{"bedroom", "x$(reboot)"}, {"bedroom", `a"b`}, {"nope", "a"}} {
		if err := SetCast(c[0], c[1]); err == nil || read(t, ConfigFile()) != before {
			t.Errorf("cast %q: %v, %q", c, err, read(t, ConfigFile()))
		}
	}
	// The old private tv-set command cleared cast=; the Go field operation is kind scoped.
	if err := SetTVFields("androidtv", "bedroom", "", Field{"cast", ""}); err != nil || strings.Contains(read(t, ConfigFile()), "cast=") {
		t.Errorf("clear cast: %v, %q", err, read(t, ConfigFile()))
	}
	for _, name := range []string{"living", "kitchen"} {
		if err := SetTVFields("androidtv", name, "", Field{"cast", "yes"}); err != nil || strings.Contains(read(t, ConfigFile()), "cast=") {
			t.Errorf("androidtv field updates do not affect %s: %v", name, err)
		}
	}
	write(t, LearnedFile(), "BEAM_TV_den='androidtv 192.0.2.32 cast=yes'\n")
	if err := SetTVFields("androidtv", "den", "", Field{"cast", ""}); err != nil || strings.Contains(read(t, LearnedFile()), "cast=") {
		t.Errorf("clear learned cast: %v, %q", err, read(t, LearnedFile()))
	}
}
