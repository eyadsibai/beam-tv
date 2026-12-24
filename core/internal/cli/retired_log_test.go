//go:build linux || darwin

package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

const retiredLogSecret = "s3cretT0ken"
const retiredLogToken = "12345678"
const retiredLogURL = "https://www.youtube.com/watch?v=dQw4w9WgXcQ&token=" + retiredLogSecret

// Several corpus entries intentionally contain non-loopback addresses as text
// to redact. Run the real log command through Main in the CLI sandbox, never
// pass those strings to a device or the contract harness's sealed argv.
func retiredLogSandbox(t *testing.T, config string) string {
	t.Helper()
	for _, name := range []string{"BEAM_DEBUG", "BEAM_LOG_DEBUG", "BEAM_LOG_MAX", "BEAM_ERRFILE"} {
		t.Setenv(name, "")
	}
	return sandbox(t, config)
}

func wantLogCLI(t *testing.T, input string, args ...string) logCLIResult {
	t.Helper()
	r := runLogCLI(t, input, args...)
	if r.code != 0 {
		t.Fatalf("log command %v: exit %d, want 0", args[:min(3, len(args))], r.code)
	}
	return r
}

func wantLogMessage(t *testing.T, component, want string) {
	t.Helper()
	var messages []string
	for _, line := range strings.Split(logCLIText(t), "\n") {
		if strings.Contains(line, " "+component+" INFO [") {
			_, msg, _ := strings.Cut(line, "] ")
			messages = append(messages, msg)
		}
	}
	if len(messages) != 1 || messages[0] != want {
		t.Errorf("log component %s: got %q, want one line %q", component, messages, want)
	}
}

func TestRetiredLogCorpusCLI(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "tests", "redact_corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct{ Cases []struct{ In, Out string } }
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	if len(corpus.Cases) < 40 {
		t.Fatal("redaction corpus is incomplete")
	}
	for _, locale := range []string{"C.UTF-8", "C"} {
		t.Run(locale, func(t *testing.T) {
			retiredLogSandbox(t, "")
			t.Setenv("LC_ALL", locale)
			t.Setenv("LANG", locale)
			for i, c := range corpus.Cases {
				if c.In == "" { // beam log refuses an empty message, as before
					continue
				}
				component := fmt.Sprintf("c%d", i)
				wantLogCLI(t, "", "log", component, "INFO", c.In)
				wantLogMessage(t, component, c.Out)
			}
		})
	}
}

func writeLogFixture(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Unit redactor tests cover the same secret boundaries directly. These calls
// pin the command entry point used by the panel plugin and Mac app too.
func cliRedactor(t *testing.T) (string, func(string, string)) {
	t.Helper()
	home := retiredLogSandbox(t, "")
	next := 0
	return home, func(input, want string) {
		t.Helper()
		component := fmt.Sprintf("case%d", next)
		next++
		wantLogCLI(t, input+"\n", "log", component, "INFO", "--stdin")
		wantLogMessage(t, component, want)
	}
}

func TestRetiredLogStoredSecretsCLI(t *testing.T) {
	t.Run("stored Samsung token", func(t *testing.T) {
		home, redact := cliRedactor(t)
		writeLogFixture(t, filepath.Join(home, "config/beam/keys/samsung.samsung-token"), retiredLogToken+"\n")
		for _, p := range [][2]string{
			{"the TV refused token " + retiredLogToken, "the TV refused token a key"},
			{retiredLogToken + ": unauthorized", "a key: unauthorized"},
			{"got (" + retiredLogToken + ")", "got (a key)"},
			{"at 1712345678 sent 123456789 bytes, PIN 87654321", "at 1712345678 sent 123456789 bytes, PIN 87654321"},
		} {
			redact(p[0], p[1])
			redact(p[1], p[1])
		}
	})
	t.Run("escaped text", func(t *testing.T) {
		home, redact := cliRedactor(t)
		writeLogFixture(t, filepath.Join(home, "config/beam/keys/samsung.samsung-token"), retiredLogToken)
		writeLogFixture(t, filepath.Join(home, "config/beam/keys/lg.lg-client-key"), "abcDEF123xyz")
		for _, p := range [][2]string{
			{"url%3Fx%3D1%26tok%3D" + retiredLogToken + "%26y", "url%3Fx%3D1%26tok%3Da key%26y"},
			{"a%22" + retiredLogToken + "%22", "a%22a key%22"},
			{`{\n` + retiredLogToken + `\n}`, `{\na key\n}`},
			{"id x" + retiredLogToken + "y", "id xa keyy"},
			{`got %22abcDEF123xyz%22 and \nabcDEF123xyz`, `got %22a key%22 and \na key`},
			{"zabcDEF123xyz and 1712345678 stay", "zabcDEF123xyz and 1712345678 stay"},
			{`\x00` + retiredLogToken + ` \u0012` + retiredLogToken + ` \U0001f600` + retiredLogToken, `\x00a key \u0012a key \U0001f600a key`},
			{`\x00abcDEF123xyz \u0012abcDEF123xyz \U0001F600abcDEF123xyz`, `\x00a key \u0012a key \U0001F600a key`},
			{"x1abcDEF123xyz and 912345678", "x1abcDEF123xyz and 912345678"},
		} {
			redact(p[0], p[1])
		}
	})
	t.Run("symlinked key", func(t *testing.T) {
		home, redact := cliRedactor(t)
		elsewhere := filepath.Join(home, "run", "secrets")
		writeLogFixture(t, filepath.Join(elsewhere, "samsung-token"), retiredLogToken+"\n")
		writeLogFixture(t, filepath.Join(elsewhere, "big"), strings.Repeat("9", 600))
		if err := syscall.Mkfifo(filepath.Join(elsewhere, "fifo"), 0o600); err != nil {
			t.Fatal(err)
		}
		keys := filepath.Join(home, "config/beam/keys")
		if err := os.MkdirAll(keys, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, target := range map[string]string{"samsung.samsung-token": "samsung-token", "big.lg-client-key": "big", "fifo.lg-client-key": "fifo", "dir.lg-client-key": ""} {
			if err := os.Symlink(filepath.Join(elsewhere, target), filepath.Join(keys, name)); err != nil {
				t.Fatal(err)
			}
		}
		redact("token "+retiredLogToken+" and 99999999", "token a key and 99999999")
	})
	t.Run("Unicode digit", func(t *testing.T) {
		home, redact := cliRedactor(t)
		writeLogFixture(t, filepath.Join(home, "config/beam/keys/samsung.samsung-token"), retiredLogToken)
		redact("\u0663"+retiredLogToken+"\u0663", "\u0663a key\u0663")
	})
	t.Run("key being paired and replaced", func(t *testing.T) {
		home, redact := cliRedactor(t)
		keys := filepath.Join(home, "config/beam/keys")
		staged := filepath.Join(keys, "samsung.samsung-token.x1.new")
		writeLogFixture(t, staged, "")
		redact("token 24681357 issued", "token 24681357 issued")
		writeLogFixture(t, staged, "24681357")
		redact("token 24681357 issued", "token a key issued")
		if err := os.Remove(staged); err != nil {
			t.Fatal(err)
		}
		writeLogFixture(t, filepath.Join(keys, "override-192.0.2.9.token"), "1357924680")
		redact("token 24681357 and 1357924680", "token 24681357 and a key")
	})
	t.Run("certificate and invalid key files", func(t *testing.T) {
		home, redact := cliRedactor(t)
		keys := filepath.Join(home, "config/beam/keys")
		for name, body := range map[string]string{"androidtv-cert.pem": "BEGINCERT", "tiny.samsung-token": "12345", "empty.samsung-token": "", "big.lg-client-key": strings.Repeat("9", 600)} {
			writeLogFixture(t, filepath.Join(keys, name), body)
		}
		redact("BEGINCERT 12345 and 99999999", "BEGINCERT 12345 and 99999999")
	})
	t.Run("token value", func(t *testing.T) {
		retiredLogSandbox(t, "")
		link := "wss://127.0.0.9:8002/api/v2/channels/samsung.remote.control?name=QmVhbQ==&token=" + retiredLogToken
		wantLogCLI(t, "", "log", "plugin", "WARN", "pairing failed: name=QmVhbQ==&token="+retiredLogToken+" "+link)
		text := logCLIText(t)
		if !regexp.MustCompile(` plugin WARN \[\d+\] pairing failed: name=QmVhbQ==&token=… the link\n`).MatchString(text) || strings.Contains(text, retiredLogToken) {
			t.Fatal("unexpected token redaction in plugin command log")
		}
	})
}

func TestRetiredLogWriteThenReadCLI(t *testing.T) {
	home := retiredLogSandbox(t, "")
	wantLogCLI(t, "rimokon tv youtube: exit 1: "+retiredLogURL+"\n", "log", "plugin", "WARN", "--stdin")
	runLogCLI(t, "", "frobnicate")
	if r := runLogCLI(t, "", "log", "Plugin", "LOUD", "x"); r.code != 1 {
		t.Errorf("invalid log command exit %d, want 1", r.code)
	}
	out := wantLogCLI(t, "", "logs").out
	if !strings.Contains(out, "plugin WARN") || !strings.Contains(out, "rimokon tv youtube: exit 1: the link") || strings.Contains(logCLIText(t), retiredLogSecret) {
		t.Error("the written warning was not read back with its link redacted")
	}
	if strings.Contains(wantLogCLI(t, "", "logs", "--component", "plugin").out, "frobnicate") || strings.Contains(wantLogCLI(t, "", "logs", "--level", "ERROR").out, "plugin WARN") {
		t.Error("read filters kept an unrelated entry")
	}
	if got := strings.TrimSuffix(wantLogCLI(t, "", "logs", "-n", "1").out, "\n"); got == "" || strings.Contains(got, "\n") {
		t.Error("read -n 1 did not return one line")
	}
	if got := strings.TrimSpace(wantLogCLI(t, "", "logs", "--path").out); got != filepath.Join(home, "state/rimokon/beam.log") {
		t.Errorf("log path: %q", got)
	}
}

func TestRetiredLogBundleCLI(t *testing.T) {
	home := retiredLogSandbox(t, "[tv.den]\nkind = 'lg'\nhost = '10.0.0.7'\n")
	t.Setenv("USER", "pat")
	t.Setenv("LOGNAME", "pat")
	log := filepath.Join(home, "state/rimokon/beam.log")
	bundle := func(name string, flags ...string) string {
		t.Helper()
		out := filepath.Join(home, name)
		wantLogCLI(t, "", append([]string{"logs", "--bundle", out}, flags...)...)
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	wantLogCLI(t, "", "log", "plugin", "ERROR", "den at 10.0.0.7 is off")
	if !strings.Contains(bundle("first.txt"), "tv1 at ip1 is off") {
		t.Error("bundle did not anonymize the configured TV")
	}
	// Older Beam's lines, before current redaction rules.
	writeLogFixture(t, log,
		"2026-12-11T10:00:00.000+0000 cast ERROR [1] crashed at "+home+"/Videos/"+retiredLogSecret+".mkv\n"+
			"2026-12-11T10:00:01.000+0000 lgtv INFO [1] den at 10.0.0.7 fe80::1c2b:3cff:fe4d:5e6f%wlan0 2001:db8::7 lgwebostv.lan tv.home.arpa mac a1b2c3d4e5f6 aa-bb-cc-dd-ee-ff\n"+
			"2026-12-11T10:00:02.000+0000 web INFO [1] POST /api/key 200 in 0.01s from 10.0.0.9\n"+
			"2026-12-11T10:00:03.000+0000 plugin WARN [1] pat ran it\n")
	text := bundle("b.txt")
	for _, leak := range []string{retiredLogSecret, home, "10.0.0", "fe80", "2001:db8", "lgwebostv", "home.arpa", "a1b2c3", "aa-bb", " den ", " pat "} {
		if strings.Contains(text, leak) {
			t.Error("private text remained in the bundle")
		}
	}
	for _, want := range []string{"tv1 at ip1 ipv6-1 ipv6-2 host1 host2 mac the MAC the MAC", "POST /api/key 200 in 0.01s from ip2"} {
		if !strings.Contains(text, want) {
			t.Errorf("bundle missing %q", want)
		}
	}
	if !strings.Contains(bundle("b2.txt", "--keep-ips"), "tv1 at 10.0.0.7") {
		t.Error("--keep-ips did not keep IPv4 addresses")
	}
	writeLogFixture(t, log,
		"2026-12-11T10:00:00.000+0000 cast INFO [1] resumed at 12:30:45 of 1:02:03\n"+
			"2026-12-11T10:00:01.000+0000 web WARN [1] GET /Movies/x 404 in 0.01s from 10.0.0.9\n"+
			"2026-12-11T10:00:02.000+0000 web INFO [1] POST /api/volume 200 in 0.01s from 10.0.0.9\n")
	text = bundle("paths.txt")
	for _, want := range []string{"resumed at 12:30:45 of 1:02:03", "GET a file 404", "POST /api/volume 200 in 0.01s"} {
		if !strings.Contains(text, want) {
			t.Errorf("bundle missing %q", want)
		}
	}
}
