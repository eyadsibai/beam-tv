//go:build linux || darwin

package castlauncher

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

// Keep the caster's public name working through the installed link, wherever
// the caller is. The old shell launcher's API probe no longer runs.
func TestCastCompatibilityName(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	want := h.Run("../install/bin/cast", "--help")
	if want.Code != 0 || !strings.Contains(want.Out, "cast") || want.Err != "" {
		t.Fatalf("cast help: exit %d, stdout %q, stderr %q", want.Code, want.Out, want.Err)
	}
	for _, name := range []string{"cast", "../install/bin/cast"} {
		h.Run(name, "--help").Want(want.Code, want.Out, want.Err)
	}
	for _, script := range []string{
		`cd "$HOME/bin" && exec ./cast --help`,
		`cd "$HOME/install/bin" && exec ./cast --help`,
		`exec cast --help`,
	} {
		h.Script(script).Wait().Want(want.Code, want.Out, want.Err)
	}
	// A chained relative link as one of a package manager's exported names.
	must(t, os.Remove(h.Path("bin/cast")))
	must(t, os.Symlink("../install/bin/cast", h.Path("bin/cast")))
	h.With("CDPATH="+h.Dir).Run("cast", "--help").Want(want.Code, want.Out, want.Err)
	// The old dispatcher-selecting variable cannot choose Python now.
	h.With("BEAM_CAST_IMPL=python").Run("cast", "--help").Want(want.Code, want.Out, want.Err)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// A cast reports the private path to the terminal user, but never to the log.
// Exercise both installed tools, including dlna's missing-subtitle path.
func TestInstalledCastAndDLNAFileErrorsStayPrivateInTheLog(t *testing.T) {
	h := contract.New(t)
	h.ConfigTOML("[tv.living]\nkind = 'lg'\nhost = '127.0.0.1'\n")
	const secret = "s3cretT0ken"
	missing := h.Path("Videos " + secret + "/" + secret + " film.mkv")
	empty := h.Path("empty " + secret)
	must(t, os.Mkdir(empty, 0o700))
	h.File("real.mkv", "", 0o600)
	for _, debug := range []string{"0", "1"} {
		b := h.With("BEAM_DEBUG=" + debug)
		r := b.Beam("cast", "play", missing)
		if r.Code != 1 || r.Out != "" || !strings.Contains(r.Err, "no such file: "+missing) {
			t.Errorf("missing file: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
		}
		r = b.Beam("cast", "play", empty)
		if r.Code != 1 || r.Out != "" || !strings.Contains(r.Err, "no videos or music in "+empty) {
			t.Errorf("empty folder: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
		}
		b.Input(missing+"\n").Beam("cast", "--stdin").Want(1, "", "cast: no such file: line 1 of stdin\n")
		b.Run("dlna", "cast", "127.0.0.1", missing).Want(1, "", "dlna: no such file: "+missing+"\n")
		b.Run("dlna", "cast", "127.0.0.1", h.Path("real.mkv"), missing+".srt").Want(1, "", "dlna: no such subtitle file: "+missing+".srt\n")
	}
	log, err := os.ReadFile(h.Path("state/beam/beam.log"))
	must(t, err)
	for _, want := range []string{"no such file: …", "no videos or music in …"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("log omitted %q", want)
		}
	}
	if strings.Contains(string(log), secret) || strings.Contains(string(log), h.Dir) {
		t.Error("private file paths reached the log")
	}
	line := regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}[+-]\d{4} [a-z][a-z0-9-]* (DEBUG|INFO|WARN|ERROR) \[\d+\] .*$`)
	for _, l := range strings.Split(strings.TrimSuffix(string(log), "\n"), "\n") {
		if !line.MatchString(l) {
			t.Error("invalid log line format")
		}
	}
}
