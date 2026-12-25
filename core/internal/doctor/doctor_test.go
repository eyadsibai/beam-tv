package doctor

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// The checks of what a contract test (core/internal/contract/rimokon) can't have: files of
// root's, devices, other versions of a program.

// lab is a Doctor for a computer of the test's own: a scratch home and root, and programs and
// ports it names.
type lab struct {
	*Doctor
	t     *testing.T
	tools map[string]bool
	open  map[string]bool // "host:port"
	fail  map[string]error
	macs  map[string]string
	mu    sync.Mutex
	tried []string // the ports knocked on
	ran   []string
}

func newLab(t *testing.T, conf string) *lab {
	t.Helper()
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": home + "/config", "XDG_STATE_HOME": home + "/state",
		"XDG_RUNTIME_DIR": home + "/run", "BEAM_TV": "", "DLNA_PORT": "", "BEAM_NO_DISCOVERY": "1"} {
		t.Setenv(k, v)
	}
	l := &lab{t: t, open: map[string]bool{}, fail: map[string]error{}, macs: map[string]string{}, tools: map[string]bool{}}
	for _, tool := range []string{"python3", "uv", "jq", "ffmpeg", "yt-dlp", "systemctl"} {
		l.tools[tool] = true
	}
	l.write(home+"/config/beam/config.toml", conf)
	l.Doctor = &Doctor{linux: true, root: home + "/root",
		Command: func(w string) bool { return w == "web" },
		DevMode: func(context.Context, *config.Dict) (string, bool) { t.Error("LG was asked"); return "", false },
		which:   func(p string) bool { return l.tools[p] },
		probe: func(_ context.Context, host string, port int) portReply {
			l.mu.Lock()
			defer l.mu.Unlock()
			at := net.JoinHostPort(host, strconv.Itoa(port))
			l.tried = append(l.tried, at)
			return portReply{open: l.open[at], peer: host, err: l.fail[at]}
		},
		mac: func(host string) string { return l.macs[host] },
		run: func(_ context.Context, program string, args ...string) (string, error) {
			l.ran = append(l.ran, strings.Join(append([]string{program}, args...), " "))
			return "", nil
		},
		canUse: func(string) bool { return false },
	}
	return l
}

func (l *lab) write(path, text string) {
	l.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		l.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		l.t.Fatal(err)
	}
}

// check is the report's one check with this group and title, the zero Check when there's none.
func (l *lab) check(group, title string) Check {
	l.t.Helper()
	for _, c := range l.Run(context.Background()).Checks {
		if c.Group == group && c.Title == title {
			return c
		}
	}
	return Check{}
}

// Nothing of Beam runs by uv now (beam mpris, the last, is Go's), so it isn't asked about.
func TestNoUV(t *testing.T) {
	l := newLab(t, "")
	l.tools["uv"], l.tools["jq"] = false, false
	if c := l.check("tools", "uv"); c != (Check{}) {
		t.Errorf("%+v", c)
	}
	if c := l.check("tools", "jq"); c != (Check{}) {
		t.Errorf("%+v", c)
	}
}

func TestAConfigThatIsntText(t *testing.T) {
	l := newLab(t, "[tv.a]\nkind = \"lg\"\nhost = \"192.0.2.1\"\n# caf\xe9\n")
	c := l.check("config", "config")
	if c.Status != Fail || !strings.HasPrefix(c.Detail, config.ConfigFile()+" isn't plain text (") {
		t.Errorf("%+v", c)
	}
	if len(l.tried) > 0 {
		t.Errorf("knocked on %v", l.tried)
	}
}

// Settings that aren't plain values: the line, and what to write instead; nothing is asked.
func TestSettingsThatArentPlain(t *testing.T) {
	for conf, fix := range map[string]string{
		"A=a\nBEAM_TV_a=\"lg 192.0.2.1 name=$A\"\n": `write it as BEAM_TV_a="lg 192.0.2.1 name=a"`,
		"BEAM_TV_a=\"lg 192.0.2.1\"\nsource ~/x\n":  "make it a NAME=value line, a comment or a blank line",
	} {
		l := newLab(t, "")
		l.write(config.LearnedFile(), conf)
		c := l.check("config", "plain settings")
		if c.Status != Fail || c.Detail != "line 2 of "+config.LearnedFile()+" isn't a plain value" || c.Fix != fix {
			t.Errorf("%q: %+v", conf, c)
		}
		if len(l.tried) > 0 {
			t.Errorf("knocked on %v", l.tried)
		}
	}
}

// Native settings diagnostics identify TOML, including an invalid key,
// without exposing its value or probing any devices.
func TestInvalidTOMLSettingsDiagnostic(t *testing.T) {
	l := newLab(t, "[tv.a]\nkind = 'lg'\nhost = '192.0.2.1'\napi_port = 'fixture-private-value'\n")
	want := Check{Group: "config", Title: "TOML settings", Status: Fail,
		Detail: "line 4 of " + config.ConfigFile() + ": invalid or unknown TOML setting 'tv.a.api_port'", Fix: "edit config.toml"}
	if got := l.check(want.Group, want.Title); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if len(l.tried) != 0 {
		t.Errorf("knocked on %v", l.tried)
	}
}

func TestLegacyUserConfigDiagnostic(t *testing.T) {
	l := newLab(t, "")
	if err := os.Remove(config.ConfigFile()); err != nil {
		t.Fatal(err)
	}
	l.write(filepath.Join(config.ConfigDir(), "config"), "BEAM_TV_a='lg 192.0.2.1'\n")
	want := Check{Group: "config", Title: "config", Status: Fail,
		Detail: "the old settings format is no longer read; run: rimokon settings migrate (or: rimokon settings migrate --print)"}
	if got := l.check(want.Group, want.Title); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if len(l.tried) != 0 {
		t.Errorf("knocked on %v", l.tried)
	}
}

// A learned file that opens but can't be read isn't taken for an empty one.
func TestALearnedFileThatCantBeRead(t *testing.T) {
	l := newLab(t, "tv.a.kind = \"lg\"\ntv.a.host = \"192.0.2.1\"\n")
	if err := os.MkdirAll(config.LearnedFile(), 0o700); err != nil {
		t.Fatal(err)
	}
	c := l.check("config", "config")
	if c.Status != Fail || c.Detail != "can't read "+config.LearnedFile()+": is a directory" ||
		c.Fix != "make "+config.LearnedFile()+" a file you can read" {
		t.Errorf("%+v", c)
	}
}

func TestOnlyPulseEightsSerialPortsAreAdapters(t *testing.T) {
	l := newLab(t, "tv.desk.kind = \"cec\"\ntv.desk.host = \"auto\"\n")
	l.tools["cec-client"] = true
	if c := l.check("tv desk", "adapter"); c.Status != Warn || c.Detail != "no /dev/cec* or USB-CEC adapter found" {
		t.Errorf("none there: %+v", c)
	}
	for tty, vendor := range map[string]string{"ttyACM0": "2548", "ttyACM1": "2341"} { // an adapter, an Arduino
		usb := l.root + "/sys/devices/usb/" + tty
		l.write(usb+"/idVendor", vendor+"\n")
		l.write(usb+"/intf/x", "")
		l.write(l.root+"/dev/"+tty, "")
		l.write(l.root+"/sys/class/tty/"+tty+"/x", "")
		if err := os.Symlink(usb+"/intf", l.root+"/sys/class/tty/"+tty+"/device"); err != nil {
			t.Fatal(err)
		}
	}
	serial := l.root + "/dev/ttyACM0"
	if got := l.cecDevices(); !slices.Equal(got, []string{serial}) {
		t.Errorf("%v", got)
	}
	c := l.check("tv desk", "adapter")
	if c.Status != Fail || c.Detail != "you can't open "+serial || !strings.HasPrefix(c.Fix, "sudo usermod -aG "+groupOf(serial)+" $USER") {
		t.Errorf("not ours to open: %+v", c)
	}
	l.write(l.root+"/dev/cec0", "")
	l.canUse = func(p string) bool { return strings.HasSuffix(p, "cec0") }
	if c := l.check("tv desk", "adapter"); c.Status != OK || c.Detail != l.root+"/dev/cec0" {
		t.Errorf("one we can open: %+v", c)
	}
	l.linux = false
	if c := l.check("tv desk", "HDMI-CEC"); c.Status != Fail || !strings.Contains(c.Detail, "macOS") {
		t.Errorf("%+v", c)
	}
	if len(l.tried) > 0 {
		t.Errorf("a cable has no port: %v", l.tried)
	}
}

func TestRPiAdapterIsCheckedOnlyWhenUsed(t *testing.T) {
	// RPI is an actual local adapter selector. Exercise the report without
	// granting a subprocess access to that adapter.
	l := newLab(t, "tv.rpi.kind = \"cec\"\ntv.rpi.host = \"RPI\"\n")
	l.tools["cec-client"] = true
	want := Check{Group: "tv rpi", Title: "adapter", Status: Skip, Detail: "RPI: checked when it's used"}
	if got := l.check(want.Group, want.Title); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestWhichPortsAreKnockedOn(t *testing.T) {
	l := newLab(t, `[tv.a]
kind = "lg"
host = "192.0.2.1"
[tv.b]
kind = "samsung"
host = "192.0.2.2"
[tv.d]
kind = "androidtv"
host = "192.0.2.4"
[tv.e]
kind = "chromecast"
host = "192.0.2.5"
[tv.f]
kind = "dlna"
host = "192.0.2.6"
[tv.g]
kind = "lg"
[speaker.a]
kind = "heos"
host = "192.0.2.11"
[speaker.b]
kind = "musiccast"
host = "192.0.2.12"
[speaker.d]
kind = "heos"
host = "192.0.2.14"
port = 1256
[speaker.e]
kind = "sonos"
host = "192.0.2.15"
`)
	// Bad port strings in the unchanged machine-written learned file still
	// must not cause a probe; the TOML reader rejects these at the boundary.
	l.write(config.LearnedFile(), "BEAM_TV_c='androidtv 192.0.2.3 api_port=70000'\nBEAM_SPEAKER_c='sonos 192.0.2.13 port=0'\n")

	l.open["192.0.2.1:3000"] = true // either will do
	if c := l.check("tv a", "answers"); c.Status != OK {
		t.Errorf("%+v", c)
	}
	slices.Sort(l.tried)
	want := []string{"192.0.2.11:1255", "192.0.2.12:80", "192.0.2.14:1256", "192.0.2.15:1400", "192.0.2.1:3000", "192.0.2.1:3001",
		"192.0.2.2:8001", "192.0.2.2:8002", "192.0.2.4:6466", "192.0.2.5:8009"}
	if slices.Sort(want); !slices.Equal(l.tried, want) {
		t.Errorf("knocked on\n%v, not\n%v", l.tried, want)
	}
}

// Each of the ports that an Android TV's settings may say is checked, the pairing one too.
func TestEachPortFieldIsChecked(t *testing.T) {
	for _, field := range []string{"api_port", "pair_port"} {
		l := newLab(t, "[tv.den]\nkind = 'androidtv'\nhost = '192.0.2.3'\n")
		l.write(config.LearnedFile(), "BEAM_TV_den='androidtv 192.0.2.3 "+field+"=70000'\n")
		if c := l.check("config", "den"); c.Status != Fail || !strings.HasPrefix(c.Detail, field+" = 70000 isn't a port number") {
			t.Errorf("%s: %+v", field, c)
		}
	}
}

func TestTVDiagnosisDoesNotMistakeSilenceOrALocalKeyForProof(t *testing.T) {
	l := newLab(t, `[tv.den]
kind = "lg"
host = "192.0.2.1"
mac = "aa:bb:cc:dd:ee:ff"
[tv.box]
kind = "samsung"
host = "192.0.2.2"
`)
	l.write(filepath.Join(config.KeysDir(), "den.lg-client-key"), "saved")
	if c := l.check("tv den", "answers"); c.Status != Warn || !strings.Contains(c.Detail, "can't tell") || !strings.Contains(c.Detail, "network") || !strings.Contains(c.Fix, "rimokon -t den tv on") {
		t.Errorf("silence has no definite cause: %+v", c)
	}
	if c := l.check("tv den", "paired"); c.Status != OK || !strings.Contains(c.Detail, "acceptance not checked") || !strings.Contains(c.Detail, "rimokon -t den pair") {
		t.Errorf("a saved key does not prove the TV remembers us: %+v", c)
	}
	if c := l.check("tv box", "paired"); c.Status != Fail || !strings.Contains(c.Fix, "rimokon -t box pair") || !strings.Contains(c.Fix, "confirm its address") {
		t.Errorf("missing local key needs the named TV's pairing step: %+v", c)
	}
	l.write(filepath.Join(config.KeysDir(), "den.lg-client-key"), "")
	if c := l.check("tv den", "paired"); c.Status != Fail || !strings.Contains(c.Fix, "rimokon -t den pair") {
		t.Errorf("an empty file is not a key: %+v", c)
	}
	l.open["192.0.2.1:3001"] = true
	if c := l.check("tv den", "answers"); c.Status != OK || !strings.Contains(c.Detail, "TCP") || !strings.Contains(c.Detail, "identity not checked") {
		t.Errorf("a port answering does not prove the device's identity: %+v", c)
	}
}

func TestTVDiagnosisUsesNetworkAndIdentityEvidence(t *testing.T) {
	l := newLab(t, `[tv.den]
kind = "lg"
host = "192.0.2.1"
mac = "aa:bb:cc:dd:ee:ff"
[tv.box]
kind = "samsung"
host = "192.0.2.2"
mac = "aa:bb:cc:dd:ee:ff"
[tv.droid]
kind = "androidtv"
host = "not-there.example"
[tv.cast]
kind = "chromecast"
host = "192.0.2.4"
`)
	l.fail["192.0.2.1:3001"], l.fail["192.0.2.1:3000"] = syscall.ENETUNREACH, syscall.ENETUNREACH
	l.fail["192.0.2.2:8002"], l.fail["192.0.2.2:8001"] = syscall.EACCES, syscall.EPERM
	l.fail["not-there.example:6466"] = &net.DNSError{IsNotFound: true}
	l.fail["192.0.2.4:8009"] = syscall.ECONNREFUSED
	for _, tc := range []struct{ name, detail, fix string }{
		{"den", "no network route", "connect to the TV's network"},
		{"box", "denied", "network permissions or firewall"},
		{"droid", "can't resolve", "address or hostname"},
		{"cast", "connection refused", "check the TV's network"},
	} {
		if c := l.check("tv "+tc.name, "answers"); !strings.Contains(c.Detail, tc.detail) || !strings.Contains(c.Fix, tc.fix) || strings.Contains(c.Fix, "rimokon firewall") {
			t.Errorf("%s did not report the socket evidence: %+v", tc.name, c)
		}
	}
	// A different error on one of the two ports is not proof of a local route
	// failure. Neither a live TCP port nor a stale MAC establishes the TV's kind.
	l.fail["192.0.2.1:3000"] = context.DeadlineExceeded
	if c := l.check("tv den", "answers"); !strings.Contains(c.Detail, "can't tell") || strings.Contains(c.Detail, "no network route") {
		t.Errorf("mixed failures were overinterpreted: %+v", c)
	}
	// A mismatched cached identity at the connected peer is a reason not to
	// suggest either waking or pairing there. The report doesn't reveal MACs.
	l.open["192.0.2.1:3001"] = true
	l.macs["192.0.2.1"] = "02:00:00:00:00:01"
	if c := l.check("tv den", "answers"); c.Status != Warn || !strings.Contains(c.Detail, "may belong to another device") || !strings.Contains(c.Fix, "rimokon setup") || strings.Contains(c.Fix, " on") {
		t.Errorf("different neighbour MAC: %+v", c)
	}
	if c := l.check("tv den", "paired"); strings.Contains(c.Fix, "pair") && !strings.Contains(c.Fix, "address") {
		t.Errorf("pairing hint ignored the possible wrong device: %+v", c)
	}
	if output := l.Run(context.Background()).Text(); strings.Contains(output, "02:00:00:00:00:01") || strings.Contains(output, "aa:bb:cc:dd:ee:ff") {
		t.Errorf("diagnostic exposed MAC addresses")
	}
	l.macs["192.0.2.1"] = "AA-BB-CC-DD-EE-FF"
	if c := l.check("tv den", "answers"); c.Status != OK || !strings.Contains(c.Detail, "MAC matches") {
		t.Errorf("matching normalized neighbour MAC: %+v", c)
	}
}

func TestDoctorComparesEachTVWithItsOwnWholeMAC(t *testing.T) {
	l := newLab(t, `[tv.den]
kind = "lg"
host = "192.0.2.1"
mac = "aa:bb:cc:dd:ee:01"
[tv.alias]
kind = "lg"
host = "192.0.2.1"
[tv.bed]
kind = "lg"
host = "192.0.2.2"
mac = "02:00:00:00:00:02"
[tv.no_mac]
kind = "lg"
host = "192.0.2.3"
`)
	l.open["192.0.2.1:3001"] = true
	l.open["192.0.2.2:3001"] = true
	l.open["192.0.2.3:3001"] = true
	// The vendor prefix agrees, but the device-specific half differs.
	l.macs["192.0.2.1"] = "aa:bb:cc:dd:ee:02"
	l.macs["192.0.2.2"] = "02:00:00:00:00:02"
	l.macs["192.0.2.3"] = "02:00:00:00:00:03"
	var looked []string
	l.mac = func(peer string) string {
		l.mu.Lock()
		defer l.mu.Unlock()
		looked = append(looked, peer)
		return l.macs[peer]
	}
	for _, want := range []struct {
		name, detail string
		status       Status
	}{
		{"den", "may belong to another device", Warn},
		{"bed", "MAC matches", OK},
		{"alias", "identity not checked", OK},
		{"no_mac", "identity not checked", OK},
	} {
		if got := l.check("tv "+want.name, "answers"); got.Status != want.status || !strings.Contains(got.Detail, want.detail) {
			t.Errorf("%s: %+v, want %s and %q", want.name, got, want.status, want.detail)
		}
	}
	// Explicitly put the TV with no MAC last at this shared address. The
	// need to examine its neighbour cache must survive either TV order.
	h, err := readHouse()
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(h.tvs, func(a, b *config.Dict) int {
		return strings.Compare(b.Value("name"), a.Value("name"))
	})
	for range 2 {
		looked = nil
		replies := l.knockOnAll(context.Background(), h)
		if got := tvIdentity("aa:bb:cc:dd:ee:01", []portReply{replies[address{"192.0.2.1", 3001}]}); got != otherMAC {
			t.Errorf("shared port lost the neighbour comparison: %v", got)
		}
		slices.Sort(looked)
		if !slices.Equal(looked, []string{"192.0.2.1", "192.0.2.2"}) {
			t.Errorf("neighbour lookups: %v", looked)
		}
		slices.Reverse(h.tvs)
	}
}

func TestDoctorNeverSuggestsPairingAtAnUncertainAddress(t *testing.T) {
	l := newLab(t, `[tv.den]
kind = "lg"
host = "192.0.2.1"
mac = "aa:bb:cc:dd:ee:01"
`)
	l.open["192.0.2.1:3001"] = true
	l.macs["192.0.2.1"] = "aa:bb:cc:dd:ee:02"
	for _, saved := range []bool{false, true} {
		if saved {
			l.write(filepath.Join(config.KeysDir(), "den.lg-client-key"), "saved")
		}
		c := l.check("tv den", "paired")
		if strings.Contains(c.Detail+c.Fix, "rimokon -t den pair") {
			t.Errorf("saved=%t: the address mismatch makes pairing unsafe: %+v", saved, c)
		}
		if !saved && !strings.Contains(c.Fix, "confirm the TV's address") {
			t.Errorf("missing key and uncertain address: %+v", c)
		}
		if saved && !strings.Contains(c.Detail, "acceptance not checked") {
			t.Errorf("saved key and uncertain address: %+v", c)
		}
	}
}

func TestDoctorKeepsHostUnreachableTimeoutAndTemporaryDNSAmbiguous(t *testing.T) {
	l := newLab(t, `[tv.den]
kind = "lg"
host = "192.0.2.1"
mac = "aa:bb:cc:dd:ee:01"
`)
	for _, err := range []error{
		syscall.EHOSTUNREACH,
		syscall.ETIMEDOUT,
		context.DeadlineExceeded,
		&net.DNSError{IsTimeout: true, IsTemporary: true},
		&net.DNSError{IsTemporary: true},
	} {
		l.fail["192.0.2.1:3001"] = err
		l.fail["192.0.2.1:3000"] = err
		if c := l.check("tv den", "answers"); c.Status != Warn || !strings.Contains(c.Detail, "can't tell") || !strings.Contains(c.Detail, "off") || !strings.Contains(c.Detail, "network or a firewall") {
			t.Errorf("%T %v gives no definite cause: %+v", err, err, c)
		}
	}
}

func TestDoctorLooksUpOnlyTheConnectedNumericPeer(t *testing.T) {
	l := newLab(t, `[tv.den]
kind = "lg"
host = "den.example"
mac = "aa:bb:cc:dd:ee:ff"
[tv.bed]
kind = "lg"
host = "192.0.2.8"
mac = "aa:bb:cc:dd:ee:ff"
`)
	l.probe = func(_ context.Context, host string, port int) portReply {
		if host == "den.example" && port == 3001 {
			return portReply{open: true, peer: "192.0.2.44"}
		}
		return portReply{err: context.DeadlineExceeded}
	}
	var looked []string
	l.mac = func(peer string) string {
		l.mu.Lock()
		defer l.mu.Unlock()
		looked = append(looked, peer)
		return "02:00:00:00:00:01"
	}
	if c := l.check("tv den", "answers"); c.Status != Warn || !strings.Contains(c.Detail, "may belong to another device") {
		t.Errorf("did not compare connected peer: %+v", c)
	}
	if !slices.Equal(looked, []string{"192.0.2.44"}) {
		t.Errorf("neighbour cache looked up %v, want only the connected numeric peer", looked)
	}
}

func TestProbePortClosesWithoutSendingACommand(t *testing.T) {
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	read := make(chan error, 1)
	go func() {
		c, err := l.AcceptTCP()
		if err != nil {
			read <- err
			return
		}
		defer c.Close()
		if err := c.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			read <- err
			return
		}
		var buf [1]byte
		_, err = c.Read(buf[:])
		read <- err
	}()
	if reply := probePort(context.Background(), "127.0.0.1", l.Addr().(*net.TCPAddr).Port); !reply.open || reply.err != nil || reply.peer != "127.0.0.1" {
		t.Errorf("unexpected port reply: %+v", reply)
	}
	if err := <-read; !errors.Is(err, io.EOF) {
		t.Errorf("the port probe must close without writing: read returned %v", err)
	}
}

func TestAProgramThatHangsIsStopped(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer stop()
	start := time.Now()
	if _, err := run(ctx, "sh", "-c", "sleep 30 & sleep 30"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %v", took)
	}
}

func TestTheFirewallsLine(t *testing.T) {
	l := newLab(t, "tv.tv.kind = \"lg\"\ntv.tv.host = \"192.0.2.10\"\ntv.six.kind = \"lg\"\ntv.six.host = \"2001:db8::10\"\ntv.desk.kind = \"cec\"\ntv.desk.host = \"auto\"\n")
	l.tools["ufw"] = true
	const title = "firewall lets tv in"
	if c := l.check("casting", "firewall"); c.Status != Skip || !strings.Contains(c.Detail, "without sudo") {
		t.Errorf("rules only root reads: %+v", c)
	}
	rules := l.root + "/etc/ufw/user.rules"
	allow := "### tuple ### allow any 8765 0.0.0.0/0 any 192.0.2.10 in\n"
	l.write(rules, allow)
	if c := l.check("casting", title); c.Status != OK {
		t.Errorf("%+v", c)
	}
	if c := l.check("casting", "firewall lets desk in"); c != (Check{}) {
		t.Errorf("a cable: %+v", c)
	}
	// IPv6's rules are in a file of their own
	if c := l.check("casting", "firewall lets six in"); c.Status != Warn {
		t.Errorf("%+v", c)
	}
	l.write(l.root+"/etc/ufw/user6.rules", "### tuple ### allow any 8765 ::/0 any 2001:db8::10 in\n")
	if c := l.check("casting", "firewall lets six in"); c.Status != OK {
		t.Errorf("%+v", c)
	}
	l.write(rules, "### tuple ### deny any any 0.0.0.0/0 any 192.0.2.0/24 in\n"+allow)
	if c := l.check("casting", title); c.Status != Fail || !strings.HasPrefix(c.Detail, "an earlier ufw rule blocks 192.0.2.10") ||
		!strings.HasSuffix(c.Fix, "sudo ufw insert 1 allow from 192.0.2.10 to any port 8765") {
		t.Errorf("%+v", c)
	}
	l.write(rules, "")
	if c := l.check("casting", title); c.Status != Fail || c.Fix != "rimokon -t tv firewall" ||
		c.Detail != "ufw blocks 192.0.2.10 from fetching what's cast (port 8765)" {
		t.Errorf("%+v", c)
	}
	l.write(rules, strings.ReplaceAll(allow, "in\n", "in_eth0\n"))
	if c := l.check("casting", title); c.Status != Warn || !strings.HasPrefix(c.Detail, "can't tell") {
		t.Errorf("%+v", c)
	}
	// The port is the config's, whatever the environment says, as when casting
	t.Setenv("DLNA_PORT", "7000")
	l.write(rules, strings.ReplaceAll(allow, "8765", "7000"))
	if c := l.check("casting", title); c.Status != OK {
		t.Errorf("the environment's port: %+v", c)
	}
	l.write(config.ConfigFile(), "tv.tv.kind = \"lg\"\ntv.tv.host = \"192.0.2.10\"\ncast.dlna_port = 9000\n")
	if c := l.check("casting", title); c.Status != Fail || !strings.Contains(c.Detail, "port 9000") {
		t.Errorf("the config's port: %+v", c)
	}
	for _, ran := range l.ran {
		if ran != "systemctl is-active -q ufw" && ran != "systemctl "+asksOthers && !strings.HasPrefix(ran, "python3 -I -S -c import sys; print") {
			t.Errorf("ran %s", ran)
		}
	}
}

func TestRandomCastingPortFirewallGuidance(t *testing.T) {
	const tv = "tv.tv.kind = 'lg'\ntv.tv.host = '192.0.2.10'\n"
	const cec = "tv.desk.kind = 'cec'\ntv.desk.host = 'auto'\n"
	want := Check{Group: "casting", Status: Warn, Title: "firewall",
		Detail: "ufw is running. A firewall rule can't follow a randomly selected casting port. Firewall reachability was not assessed",
		Fix:    "set cast.dlna_port in config.toml (or DLNA_PORT if it is unset there) to a fixed port such as 8765"}
	for _, tc := range []struct {
		name, config, env string
		readable          bool
	}{
		{"saved zero wins", tv + "cast.dlna_port = 0\n", "8765", true},
		{"environment zero", tv, "0", false},
		{"environment numeric zero", tv, "+00", true},
		{"LG and CEC", tv + cec + "cast.dlna_port = 0\n", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t, tc.config)
			t.Setenv("DLNA_PORT", tc.env)
			l.tools["ufw"] = true
			if tc.readable {
				// A rule mentioning literal port 0 doesn't follow the chosen port.
				l.write(l.root+"/etc/ufw/user.rules", "### tuple ### allow any 0 0.0.0.0/0 any 192.0.2.10 in\n")
			}
			if got := l.check("casting", "firewall"); got != want {
				t.Errorf("firewall: got %+v, want %+v", got, want)
			}
			if got := l.check("casting", "firewall lets tv in"); got != (Check{}) {
				t.Errorf("random port evaluated as a fixed port: %+v", got)
			}
		})
	}
	for _, tc := range []struct{ name, config string }{
		{"CEC only", cec},
		{"hostless LG", "tv.tv.kind = 'lg'\n"},
		{"no TVs", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t, tc.config+"cast.dlna_port = 0\n")
			l.tools["ufw"] = true
			if got := l.check("casting", "firewall"); got != (Check{}) {
				t.Errorf("unexpected firewall warning: %+v", got)
			}
		})
	}
	t.Run("saved fixed port wins", func(t *testing.T) {
		l := newLab(t, tv+"cast.dlna_port = 8765\n")
		t.Setenv("DLNA_PORT", "0")
		l.tools["ufw"] = true
		l.write(l.root+"/etc/ufw/user.rules", "### tuple ### allow any 8765 0.0.0.0/0 any 192.0.2.10 in\n")
		if got := l.check("casting", "firewall lets tv in"); got.Status != OK {
			t.Errorf("fixed port: %+v", got)
		}
		if got := l.check("casting", "firewall"); got != (Check{}) {
			t.Errorf("unexpected random-port guidance: %+v", got)
		}
	})
	t.Run("ufw off", func(t *testing.T) {
		l := newLab(t, tv+"cast.dlna_port = 0\n")
		l.services()
		if got := l.check("casting", "firewall"); got.Status != OK || got.Fix != "" {
			t.Errorf("inactive firewall: %+v", got)
		}
	})
}

// IPv6's rules are checked when the IPv4 ones can't be read, and the other way round.
func TestOneFamilysRulesUnreadable(t *testing.T) {
	l := newLab(t, "tv.tv.kind = \"lg\"\ntv.tv.host = \"192.0.2.10\"\ntv.six.kind = \"lg\"\ntv.six.host = \"2001:db8::10\"\n")
	l.tools["ufw"] = true
	if err := os.MkdirAll(l.root+"/etc/ufw/user.rules", 0o700); err != nil { // there, and can't be read
		t.Fatal(err)
	}
	l.write(l.root+"/etc/ufw/user6.rules", "### tuple ### allow any 8765 ::/0 any 2001:db8::10 in\n")
	if c := l.check("casting", "firewall"); c != (Check{}) {
		t.Errorf("%+v", c)
	}
	if c := l.check("casting", "firewall lets six in"); c.Status != OK {
		t.Errorf("six: %+v", c)
	}
	if c := l.check("casting", "firewall lets tv in"); c.Status != Warn || !strings.HasPrefix(c.Detail, "can't tell") {
		t.Errorf("tv: %+v", c)
	}
}

func TestUFWVerdict(t *testing.T) {
	allow := "allow any 8765 0.0.0.0/0 any 192.0.2.10 in"
	for _, c := range []struct {
		rules, host, port string
		want              verdict
	}{
		{"", "192.0.2.10", "8765", blocked},
		{allow, "192.0.2.10", "8765", allowed},
		{allow, "192.0.2.11", "8765", blocked},
		{allow, "192.0.2.10", "9000", blocked},
		{allow + " comment=x", "192.0.2.10", "8765", allowed},
		{"limit tcp any 0.0.0.0/0 any 192.0.2.10 in", "192.0.2.10", "8765", allowed},
		// a network, a range and a list that cover it, and logging
		{"allow_log tcp 80,8000:9000 0.0.0.0/0 any 192.0.2.0/24 in", "192.0.2.10", "8765", allowed},
		{"allow tcp 80,443 0.0.0.0/0 any 192.0.2.0/24 in", "192.0.2.10", "8765", blocked},
		// the first that matches wins
		{"deny any any 0.0.0.0/0 any 192.0.2.0/24 in\n" + allow, "192.0.2.10", "8765", blocked},
		{"reject_log tcp 8000:9000 0.0.0.0/0 any 0.0.0.0/0 in\n" + allow, "192.0.2.10", "8765", blocked},
		{allow + "\ndeny any any 0.0.0.0/0 any 192.0.2.10 in", "192.0.2.10", "8765", allowed},
		// and one for something else doesn't
		{"deny any 8765 0.0.0.0/0 any 192.0.2.99 in\n" + allow, "192.0.2.10", "8765", allowed},
		{"deny any 22 0.0.0.0/0 any 0.0.0.0/0 in\n" + allow, "192.0.2.10", "8765", allowed},
		{"deny udp 8765 0.0.0.0/0 any 192.0.2.10 in\n" + allow, "192.0.2.10", "8765", allowed},
		{"deny any 8765 0.0.0.0/0 any 192.0.2.10 out\n" + allow, "192.0.2.10", "8765", allowed},
		{"route:deny any 8765 0.0.0.0/0 any 192.0.2.10 in\n" + allow, "192.0.2.10", "8765", allowed},
		// one interface, one of our addresses, the TV's own port, an app's profile
		{"deny any 8765 0.0.0.0/0 any 192.0.2.10 in_eth0\n" + allow, "192.0.2.10", "8765", unsettled},
		{"deny any 8765 192.0.2.5 any 192.0.2.10 in\n" + allow, "192.0.2.10", "8765", unsettled},
		{"deny any 8765 0.0.0.0/0 5000 192.0.2.10 in\n" + allow, "192.0.2.10", "8765", unsettled},
		{"deny tcp 8765 0.0.0.0/0 any 0.0.0.0/0 Rimokon - in\n" + allow, "192.0.2.10", "8765", unsettled},
		{"deny tcp Rimokon 0.0.0.0/0 any 0.0.0.0/0 in\n" + allow, "192.0.2.10", "8765", unsettled},
		// a TV saved by its name, or a port that isn't one: a rule may be about it
		{allow, "tv.local", "8765", unsettled},
		{allow, "192.0.2.10", "x", unsettled},
		// a link-local address's interface isn't part of it
		{"allow any 8765 ::/0 any fe80::/64 in", "fe80::20%eth0", "8765", allowed},
		{"allow any 8765 ::/0 any fe80::20 in", "fe80::20%eth0", "8765", allowed},
		{"allow any 8765 ::/0 any fe80::21 in", "fe80::20%eth0", "8765", blocked},
	} {
		rules := "*filter\n"
		for _, rule := range strings.Split(c.rules, "\n") {
			rules += "### tuple ### " + rule + "\n-A ufw-user-input\n"
		}
		if got := ufwVerdict(rules, c.host, c.port, false); got != c.want {
			t.Errorf("%s port %s: %d, not %d, by\n%s", c.host, c.port, got, c.want, c.rules)
		}
	}
}

// A line of the log that isn't as Beam writes them is passed over.
func TestADamagedLog(t *testing.T) {
	l := newLab(t, "")
	now := time.Now().Format("2006-01-02T15:04:05")
	l.write(os.Getenv("XDG_STATE_HOME")+"/beam/beam.log", "two words here, and a lot more text ERROR [1] hello\n"+
		"x ERROR [1] y\n"+now+".000+0000 cast ERROR [2] real\n")
	var said []string
	for _, c := range l.Run(context.Background()).Checks {
		if c.Group == "log" && c.Status == Warn {
			said = append(said, c.Title+" "+c.Detail)
		}
	}
	if want := []string{"error at " + now[11:] + " cast: [2] real"}; !slices.Equal(said, want) {
		t.Errorf("%q, want %q", said, want)
	}
}

// The log is the one beam started with, though asking LG may set the config's XDG_STATE_HOME.
func TestTheLogIsTheOneBeamStartedWith(t *testing.T) {
	l := newLab(t, "tv.tv.kind = \"lg\"\ntv.tv.host = \"192.0.2.10\"\n")
	l.tools["sunshine"] = true
	l.write(config.KeysDir()+"/tv.lg-devmode-token", "secretToken1")
	state := os.Getenv("XDG_STATE_HOME")
	now := time.Now().Format("2006-01-02T15:04:05")
	l.write(state+"/beam/beam.log", now+".000+0000 cast ERROR [2] real\n")
	l.DevMode = func(context.Context, *config.Dict) (string, bool) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		return "Developer Mode session: 31:12:00 remaining", true
	}
	var said []string
	for _, c := range l.Run(context.Background()).Checks {
		if c.Group == "log" {
			said = append(said, c.Title+" "+c.Detail)
		}
	}
	want := []string{"log " + state + "/beam/beam.log  (rimokon logs; rimokon logs --bundle for a bug report)",
		"error at " + now[11:] + " cast: [2] real"}
	if !slices.Equal(said, want) {
		t.Errorf("%q, want %q", said, want)
	}
}

// A speaker's port= is read as its driver reads it.
func TestASpeakersPort(t *testing.T) {
	l := newLab(t, "")
	l.write(config.LearnedFile(), "BEAM_SPEAKER_a=\"heos 192.0.2.7 port=007000\"\nBEAM_SPEAKER_b=\"heos 192.0.2.8 port=70000\"\n")
	l.open["192.0.2.7:7000"] = true
	if c := l.check("speaker a", "answers"); c.Status != OK {
		t.Errorf("007000: %+v, knocked on %v", c, l.tried)
	}
	if c := l.check("config", "speaker a"); c != (Check{}) {
		t.Errorf("007000: %+v", c)
	}
	if c := l.check("config", "speaker b"); c.Status != Fail || c.Fix != "set kind, host and a port from 1 to 65535 in [speaker.b] in "+config.ConfigFile() {
		t.Errorf("70000: %+v", c)
	}
}

// A speaker of a kind Beam doesn't know isn't asked, even with a port=.
func TestAnUnknownSpeakerIsntAsked(t *testing.T) {
	l := newLab(t, "speaker.bad.kind = \"bose\"\nspeaker.bad.host = \"192.0.2.7\"\nspeaker.bad.port = 7000\n")
	l.open["192.0.2.7:7000"] = true
	if c := l.check("config", "speaker bad"); c.Status != Fail || c.Detail != "unknown kind 'bose'" {
		t.Errorf("%+v", c)
	}
	if c := l.check("speaker bad", "answers"); c != (Check{}) {
		t.Errorf("%+v", c)
	}
	if len(l.tried) > 0 {
		t.Errorf("knocked on %v", l.tried)
	}
}

func TestDevMode(t *testing.T) {
	l := newLab(t, "tv.tv.kind = \"lg\"\ntv.tv.host = \"192.0.2.10\"\n")
	l.tools["sunshine"], l.tools["hyprctl"] = true, true
	const title = "developer mode on tv"
	if c := l.check("screen", title); c.Status != Warn || !strings.Contains(c.Detail, "can't renew") { // (nobody is asked)
		t.Errorf("%+v", c)
	}
	tokenFile := config.KeysDir() + "/tv.lg-devmode-token"
	l.write(tokenFile, "secretToken1")
	for _, c := range []struct {
		said   string
		ok     bool
		status Status
		detail string
		fix    string
	}{
		{"Developer Mode session: 31:12:00 remaining\n", true, OK, "Developer Mode session: 31:12:00 remaining", ""},
		{"a warning\nlgtv: LG refused the Developer Mode token (expired)\n", false, Fail, "lgtv: LG refused the Developer Mode token (expired)",
			"turn Developer Mode on again on the TV, reinstall Moonlight, then: rimokon -t tv devmode fetch"},
		{"lgtv: LGTV_DEVMODE_TOKEN doesn't look like an LG Developer Mode token; unset LGTV_DEVMODE_TOKEN or set it to the token\n", false, Fail,
			"lgtv: LGTV_DEVMODE_TOKEN doesn't look like an LG Developer Mode token; unset LGTV_DEVMODE_TOKEN or set it to the token",
			"unset LGTV_DEVMODE_TOKEN, or set it to the token"},
		{"lgtv: " + tokenFile + " doesn't look like an LG Developer Mode token; run `rimokon tv devmode fetch` (after adding the TV in `rimokon tv devmode gui`) or `rimokon tv devmode set <token>`\n", false, Fail,
			"lgtv: " + tokenFile + " doesn't look like an LG Developer Mode token; run `rimokon tv devmode fetch` (after adding the TV in `rimokon tv devmode gui`) or `rimokon tv devmode set <token>`",
			"rimokon -t tv devmode fetch"},
		{"lgtv: [Errno 13] Permission denied: '" + tokenFile + "'\n", false, Fail,
			"lgtv: [Errno 13] Permission denied: '" + tokenFile + "'",
			"check permissions on " + tokenFile},
		{"", false, Warn, "couldn't check the session with LG (no answer)", "try again later: rimokon doctor"}, // it took too long
	} {
		l.DevMode = func(ctx context.Context, tv *config.Dict) (string, bool) {
			if at, ok := ctx.Deadline(); !ok || time.Until(at) > lgLimit || tv.Value("name") != "tv" {
				t.Error("asked of no TV, or without a limit")
			}
			return c.said, c.ok
		}
		if got := l.check("screen", title); got.Status != c.status || got.Detail != c.detail || got.Fix != c.fix {
			t.Errorf("%q: %+v", c.said, got)
		}
	}
	if os.Getuid() != 0 {
		keysDir := config.KeysDir()
		if err := os.Chmod(keysDir, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(keysDir, 0o700) })
		l.DevMode = func(context.Context, *config.Dict) (string, bool) {
			return "lgtv: [Errno 13] Permission denied: '" + tokenFile + "'\n", false
		}
		got := l.check("screen", title)
		if got.Status != Fail || got.Fix != "check permissions on "+tokenFile {
			t.Errorf("unsearchable keys folder: %+v", got)
		}
	}
}

func TestUnitsThatRunACommandThatsGone(t *testing.T) {
	for line, runs := range map[string]bool{
		"ExecStart=lgtv off":                                     true,
		"ExecStart=/usr/bin/lgtv off":                            true,
		`ExecStart="/home/a b/lgtv" off`:                         true,
		"ExecStop=-+/usr/bin/lgtv off":                           true,
		"ExecStart=/usr/bin/env LGTV_HOST=tv lgtv off":           true,
		"ExecStart=timeout -k 1 5s lgtv off":                     true,
		"ExecStart=/bin/true ; /usr/bin/lgtv off":                true,
		"ExecStart=/bin/sh -c 'sleep 1; lgtv off'":               true,
		"ExecStart=bash -lc 'ping -c1 tv && exec lgtv off'":      true,
		"ExecStart=sh -c 'if true; then X=1 lgtv off; fi'":       true,
		"ExecStart=sh -c 'sleep 1; \\\n  lgtv off'":              true, // a line that goes on
		"ExecStart=sh -c 'echo a#1; lgtv off'":                   true,
		"ExecStart=lgtv off 'tv":                                 true, // quotes that don't close
		"ExecStart=sh -c 'lgtv \"off'":                           false,
		"ExecStart=sh -c":                                        false,
		"ExecStart=":                                             false,
		`ExecStart=/usr/bin/beam notify "lgtv is gone"`:          false,
		"ExecStart=/usr/bin/beam notify lgtv":                    false,
		"ExecStart=/usr/bin/cat /usr/share/doc/lgtv":             false,
		"ExecStart=/opt/bin/run-lgtv on":                         false,
		"ExecStart=sh -c 'rimokon notify \"bye; lgtv is gone\"'": false,
		"ExecStart=sh -c 'echo lgtv off'":                        false,
		"ExecStart=sh /home/u/lgtv":                              false, // a script's name: no -c
		"ExecStart=sh /home/u/run 'lgtv off'":                    false,
		"ExecStart=sh -c 'sleep 1; %h/.local/bin/lgtv off'":      true,
		"ExecStart=\nExecStart=/usr/bin/lgtv off":                true, // an empty one doesn't take the next line with it
		"ExecStartPre=\nExecStart=%h/.local/bin/lgtv off":        true,
		"ExecStart =\t-lgtv off":                                 true,
		"ExecStart=sh -c 'command -v lgtv || beam tv off'":       false, // asking whether there's one
		"ExecStart=sh -c 'command -V lgtv'":                      false,
		"ExecStart=sh -c 'command -v lgtv && lgtv off'":          true,
		"ExecStart=sh -c 'command lgtv off'":                     true,
		"ExecStart=sh -c 'command -p lgtv off'":                  true,
		"ExecStart=sh -c 'if lgtv status; then true; fi'":        true,
		"ExecStart=sh -c 'if a; then b; elif lgtv on; fi'":       true,
		"ExecStart=sh -c 'if a; then b; else lgtv off; fi'":      true,
		"ExecStart=sh -c 'while lgtv status; do sleep 1;done'":   true,
		"ExecStart=sh -c 'until lgtv status; do sleep 1;done'":   true,
		"ExecStart=sh -c 'for i in 1 2; do lgtv off; done'":      true,
		"ExecStart=sh -c '! lgtv status'":                        true,
		"ExecStart=sh -c '{ lgtv off; }'":                        true,
		"ExecStart=sh -c '(lgtv off)'":                           true,
		"ExecStart=nohup lgtv off":                               true,
		"ExecStart=setsid lgtv off":                              true,
		"ExecStart=time -v lgtv off":                             true,
		"ExecStart=nice -n 5 lgtv off":                           true,
		"ExecStart=/usr/bin/sudo lgtv off":                       true,
		"ExecCondition=lgtv off":                                 true,
		"ExecStartPre=lgtv off":                                  true,
		"ExecStartPost=lgtv off":                                 true,
		"ExecReload=lgtv off":                                    true,
		"ExecStopPost=lgtv off":                                  true,
		"ExecStart=@lgtv off":                                    true,
		"ExecStart=!lgtv off":                                    true,
		"ExecStart=:lgtv off":                                    true,
		"ExecStart=|lgtv off":                                    true,
		"ExecStart=sh -ce 'lgtv off'":                            true, // only a -c (or -lc, -ce) has a script after it
		"ExecStart=bash -x 'lgtv off'":                           false,
		"ExecStart=bash --norc 'lgtv off'":                       false,
		"ExecSearchPath=/opt/lgtv":                               false,
		"# ExecStart=lgtv off":                                   false,
		"Description=lgtv off":                                   false,
	} {
		want := []string{"lgtv"}
		if !runs {
			want = nil
		}
		got := slices.DeleteFunc(unitRuns("[Service]\n"+line+"\n"), func(name string) bool { return name == "beam" }) // (below)
		if !slices.Equal(got, want) {
			t.Errorf("%q: %v, not %v", line, got, want)
		}
	}
	for _, text := range []string{"ExecStart=sh -c 'lgtv off; cectv off; lgtv off'", "ExecStart=lgtv off ; cectv off",
		"ExecStart=lgtv off\r\nExecStop=cectv off\r"} {
		if got := unitRuns(text + "\n"); !slices.Equal(got, []string{"lgtv", "cectv"}) {
			t.Errorf("%q: %v", text, got)
		}
	}
	for tool := range removedTools {
		if got := unitRuns("ExecStart=/usr/bin/" + tool + " off"); !slices.Equal(got, []string{tool}) {
			t.Errorf("%s: %v", tool, got)
		}
	}
}

func TestDoctorReportsBeamVersion(t *testing.T) {
	l := newLab(t, "")
	if c := l.check("beam", "version"); c.Status != OK || c.Detail == "" {
		t.Errorf("missing Rimokon version: %+v", c)
	}
}

func TestVolumePolicyDoctorWarnsForUnknownTargets(t *testing.T) {
	l := newLab(t, `default="living"
[tv.living]
kind="lg"
host="127.0.0.1"
[speaker.arc]
kind="sonos"
host="127.0.0.2"
[volume_limits]
timezone="UTC"
[volume_limits.tv.livng]
quiet_hours=[{from="00:00",to="12:00",max=25}]
[volume_limits.speaker.arcc]
quiet_hours=[{from="00:00",to="12:00",max=25}]
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=30}]
[volume_limits.speaker.arc]
quiet_hours=[{from="00:00",to="12:00",max=30}]
`)
	var report Report
	l.checkConfig(&report)
	var got []Check
	for _, c := range report.Checks {
		if c.Title == "volume limits" {
			got = append(got, c)
		}
	}
	want := []Check{
		{Group: "config", Status: Warn, Title: "volume limits", Detail: "[volume_limits.speaker.arcc] names an unknown speaker; this limit is not applied", Fix: "use a name from rimokon speakers"},
		{Group: "config", Status: Warn, Title: "volume limits", Detail: "[volume_limits.tv.livng] names an unknown TV; this limit is not applied", Fix: "use a name from rimokon tvs"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("warnings: %+v, want %+v", got, want)
	}
}

// A unit that runs beam works for now, and is said to have the old name; one that runs rimokon,
// or only names beam, isn't.
func TestUnitsThatRunBeam(t *testing.T) {
	for line, runs := range map[string]bool{
		"ExecStart=/usr/bin/beam devmode renew":                  true,
		"ExecStart=sh -c 'command -v lgtv || beam tv off'":       true,
		"ExecStart=/usr/bin/env BEAM_TV=living beam tv off":      true,
		"ExecStart=/usr/bin/rimokon devmode renew":               false,
		"ExecStart=/usr/bin/rimokon notify rimokon":              false,
		"ExecStart=/usr/lib/beam/helper":                         false,
		"Description=rimokon devmode renew":                      false,
		"ExecStart=/usr/bin/notify-send 'rimokon devmode renew'": false,
	} {
		var want []string
		if runs {
			want = []string{"beam"}
		}
		if got := unitRuns("[Service]\n" + line + "\n"); !slices.Equal(got, want) {
			t.Errorf("%q: %v, not %v", line, got, want)
		}
	}
}
