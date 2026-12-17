//go:build linux || darwin

package castlauncher

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const (
	castAPI       = 15
	installedCast = "linked/install/bin/cast"
	installedCore = "linked/install/bin/beam-core"
	launcherTools = "bin/launcher-tools"
	oldCore       = "cast: it's in beam-core, and this one is too old for it; rebuild beam-core: " +
		"./install.sh in the checkout (it needs Go), or update Beam's package\n"
)

func TestCastLauncher(t *testing.T) {
	t.Run("ShellShebang", func(t *testing.T) {
		line, _, _ := strings.Cut(read(t, contract.Repo(".local/bin/cast")), "\n")
		interpreter, ok := strings.CutPrefix(line, "#!")
		if !ok || !filepath.IsAbs(interpreter) || filepath.Base(interpreter) != "sh" || len(strings.Fields(interpreter)) != 1 {
			t.Errorf("cast starts with %q, want an absolute sh shebang", line)
		}
	})
	t.Run("DelegatesToSibling", func(t *testing.T) {
		h := newLauncherHome(t)
		h.core(strconv.Itoa(castAPI))
		h.cast("play", "a film.mkv").Want(3, "", "")
		h.wantRun(t, "play", "a film.mkv")
	})
	t.Run("RelativeLink", func(t *testing.T) {
		h := newLauncherHome(t)
		h.core(strconv.Itoa(castAPI))
		h.Run("cast", "status").Want(3, "", "")
		h.wantRun(t, "status")
	})
	t.Run("FromItsOwnFolder", func(t *testing.T) {
		h := newLauncherHome(t)
		h.core(strconv.Itoa(castAPI))
		p := h.Script(`cd "$HOME/linked/install/bin" && exec "$HOME/bin/launcher-tools/sh" cast x`)
		p.CloseInput()
		p.Wait().Want(3, "", "")
		h.wantRun(t, "x")
	})
	t.Run("NoPythonFallback", func(t *testing.T) {
		h := newLauncherHome(t)
		h.core(strconv.Itoa(castAPI))
		h.With("BEAM_CAST_IMPL=python").Run("../"+installedCast, "--help").Want(3, "", "")
		h.wantRun(t, "--help")
	})
	t.Run("MissingCore", func(t *testing.T) {
		h := newLauncherHome(t)
		said := h.Path("said")
		want := "cast: it's in beam-core, which isn't installed beside " + realPath(t, h.Path(installedCast)) +
			"; install Go and run ./install.sh in the checkout, or install Beam's package\n"
		h.With("BEAM_ERRFILE="+said).Run("cast", "status").Want(1, "", want)
		if got := "cast: " + read(t, said); got != want {
			t.Errorf("logged error = %q, want %q", got, want)
		}
		st, err := os.Stat(said)
		must(t, err)
		if got := st.Mode().Perm(); got != 0o600 {
			t.Errorf("error file mode = %04o, want 0600", got)
		}
	})
	t.Run("IncompatibleCore", func(t *testing.T) {
		for _, tc := range []struct{ name, api string }{
			{"older", strconv.Itoa(castAPI - 1)}, {"empty", ""}, {"nonnumeric", "x"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := newLauncherHome(t)
				h.core(tc.api)
				h.cast("status").Want(1, "", oldCore)
				if _, err := os.Stat(h.Path("ran")); !os.IsNotExist(err) {
					t.Errorf("cast reached the incompatible core: stat ran returned %v", err)
				}
			})
		}
	})
	t.Run("NewerCore", func(t *testing.T) {
		h := newLauncherHome(t)
		h.core(strconv.Itoa(castAPI + 1))
		h.cast("status").Want(3, "", "")
	})
	t.Run("BashBeamAPI", func(t *testing.T) {
		line := "\nBEAM_CORE_API=" + strconv.Itoa(castAPI) + "\n"
		if !strings.Contains(read(t, contract.Repo(".local/bin/beam")), line) {
			t.Errorf("the bash beam is missing %q", strings.TrimSpace(line))
		}
	})
}

type launcherHome struct {
	*contract.Home
	sh string
}

func newLauncherHome(t *testing.T) *launcherHome {
	t.Helper()
	h := contract.New(t)
	must(t, os.MkdirAll(h.Path("real/install/bin"), 0o700))
	must(t, os.Symlink("real", h.Path("linked"))) // also test a link in the install's directory path
	must(t, os.Symlink("../"+installedCast, h.Path("bin/cast")))
	must(t, os.Mkdir(h.Path(launcherTools), 0o700))

	sh, err := exec.LookPath("sh")
	contract.Need(t, err == nil, "cast launcher needs sh")
	readlink, err := exec.LookPath("readlink")
	contract.Need(t, err == nil, "cast launcher needs readlink")
	must(t, os.Symlink(sh, h.Path(launcherTools, "sh")))
	must(t, os.Symlink(readlink, h.Path(launcherTools, "readlink")))

	shim := read(t, contract.Repo(".local/bin/cast"))
	// The Go derivation can use the unpatched checkout and have no /bin/sh.
	// The original shebang is checked separately, including after patchShebangs.
	if _, err := os.Stat("/bin/sh"); os.IsNotExist(err) && strings.HasPrefix(shim, "#!/bin/sh\n") {
		shim = "#!" + sh + "\n" + strings.TrimPrefix(shim, "#!/bin/sh\n")
	}
	h.File(installedCast, shim, 0o755)
	return &launcherHome{Home: h.With("PATH=" + h.Path(launcherTools)), sh: sh}
}

func (h *launcherHome) core(api string) {
	h.File(installedCore, "#!"+h.sh+"\n"+`if [ "$*" = --api ]; then
  printf '%s\n' '`+api+`'
  exit
fi
printf '%s\n' "$0" "$@" >"$HOME/ran"
exit 3
`, 0o755)
}

func (h *launcherHome) cast(args ...string) *contract.Result {
	return h.Run("../"+installedCast, args...)
}

func (h *launcherHome) wantRun(t *testing.T, args ...string) {
	t.Helper()
	want := strings.Join(append([]string{realPath(t, h.Path(installedCore)), "cast"}, args...), "\n") + "\n"
	if got := read(t, h.Path("ran")); got != want {
		t.Errorf("beam-core argv = %q, want %q", got, want)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	return string(data)
}

func realPath(t *testing.T, path string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(path)
	must(t, err)
	return real
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
