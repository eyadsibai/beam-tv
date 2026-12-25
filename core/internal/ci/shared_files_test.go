package ci

import (
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// What each package must have, written out here on its own: packaging/shared-files must not be the
// only thing that says what's right. A line is "TO < FILE", "TO/ < FOLDER/" (each file in it) or
// "TO -> what the link says".
const (
	wantEverywhere = `
share/bash-completion/completions/beam < .local/share/bash-completion/completions/beam
share/bash-completion/completions/cast -> beam
share/bash-completion/completions/dlna -> beam
share/bash-completion/completions/rimokon -> beam
share/fish/vendor_completions.d/beam.fish < .config/fish/completions/beam.fish
share/fish/vendor_completions.d/cast.fish < .config/fish/completions/cast.fish
share/fish/vendor_completions.d/dlna.fish < .config/fish/completions/dlna.fish
share/fish/vendor_completions.d/rimokon.fish -> beam.fish
`
	wantOnLinux = `
share/applications/rimokon.desktop < .local/share/applications/rimokon.desktop
share/bash-completion/completions/tv-screen -> beam
share/fish/vendor_completions.d/tv-screen.fish < .config/fish/completions/tv-screen.fish
`
	wantAURAndNix = wantEverywhere + `
lib/rimokon -> beam-tv
share/beam-tv/examples/config.toml < examples/config.toml
share/beam-tv/examples/scenes/ < examples/scenes/
share/beam-tv/skills/beam/SKILL.md < skills/rimokon/SKILL.md
share/beam-tv/skills/rimokon -> beam
share/rimokon -> beam-tv
share/zsh/site-functions/_beam < .local/share/zsh/site-functions/_beam
share/zsh/site-functions/_rimokon -> _beam
`
	wantAURAndNixOnLinux = wantAURAndNix + wantOnLinux + `
share/beam-tv/apps/linux/ < apps/linux/
share/beam-tv/apps/linux/open-window -> ../../../../lib/beam-tv/bin/beam
share/beam-tv/omarchy-plugin/ < .config/omarchy/plugins/eyad.rimokon/
`
)

// wantedFiles has a line's "-> link" or "< file" for each path, and a folder's for each file in it.
func wantedFiles(t *testing.T, lines string) map[string]string {
	t.Helper()
	want := map[string]string{}
	add := func(to, from string) {
		if _, twice := want[to]; twice {
			t.Fatalf("%s is there twice", to)
		}
		want[to] = from
	}
	for line := range strings.Lines(lines) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		to, from, _ := strings.Cut(line, " ")
		folder, isFolder := strings.CutPrefix(from, "< ")
		if !isFolder || !strings.HasSuffix(folder, "/") {
			add(to, from)
			continue
		}
		files := 0
		root := filepath.Join(packagingRoot(t), folder)
		if err := filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			rel, err := filepath.Rel(root, file)
			files++
			add(to+filepath.ToSlash(rel), from+filepath.ToSlash(rel))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if files == 0 {
			t.Fatalf("%s has no files", folder)
		}
	}
	return want
}

// checkInstalled compares a folder's files, links, contents and modes with the wanted ones.
func checkInstalled(t *testing.T, root string, want map[string]string) {
	t.Helper()
	left := maps.Clone(want)
	if err := filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			if mode := info.Mode().Perm(); rel != "." && mode != 0o755 {
				t.Errorf("the folder %s has mode %o", rel, mode)
			}
			return nil
		}
		from, wanted := left[rel]
		delete(left, rel)
		if !wanted {
			t.Errorf("%s doesn't belong in this package", rel)
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			if to, err := os.Readlink(file); err != nil || "-> "+to != from {
				t.Errorf("%s is a link to %q (%v), want %s", rel, to, err, from)
			}
			return nil
		}
		source, isFile := strings.CutPrefix(from, "< ")
		if !isFile {
			t.Errorf("%s is a file, want %s", rel, from)
			return nil
		}
		if packagingRead(t, file) != packagingRead(t, filepath.Join(packagingRoot(t), source)) {
			t.Errorf("%s isn't %s", rel, source)
		}
		if mode := info.Mode().Perm(); mode != 0o644 {
			t.Errorf("%s has mode %o", rel, mode)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, rel := range slices.Sorted(maps.Keys(left)) {
		t.Errorf("%s isn't installed (%s)", rel, left[rel])
	}
}

func sharedInstall(t *testing.T, dir, prefix string, packages ...string) packagingResult {
	t.Helper()
	script := filepath.Join(packagingRoot(t), "packaging/install-shared.sh")
	// The builder's umask must not make a package's folders private
	return runPackaging(t, dir, packagingTools(t, "bash", "install", "ln", "find", "mkdir"), nil, false,
		append([]string{"-c", `umask 077; exec bash "$0" "$@"`, script, prefix}, packages...)...)
}

func TestSharedFilesOfEachPackage(t *testing.T) {
	flake := packagingRead(t, filepath.Join(packagingRoot(t), "flake.nix"))
	packagingRequireContains(t, flake,
		`bash packaging/install-shared.sh $out nix${lib.optionalString stdenvNoCC.hostPlatform.isLinux " nix-linux"}`)
	packagingRequireContains(t, packagingRead(t, aurFile(t, "install-files.sh")),
		"\nbash packaging/install-shared.sh \"$pkgdir/usr\" aur\n")
	for _, tc := range []struct {
		name, want string
		packages   []string
	}{
		{"aur", wantAURAndNixOnLinux, []string{"aur"}},
		{"nix on a Mac", wantAURAndNix, []string{"nix"}},
		{"nix on Linux", wantAURAndNixOnLinux, []string{"nix", "nix-linux"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefix := filepath.Join(t.TempDir(), "usr")
			if r := sharedInstall(t, packagingRoot(t), prefix, tc.packages...); r.code != 0 {
				t.Fatalf("install-shared.sh: %+v", r)
			}
			checkInstalled(t, prefix, wantedFiles(t, tc.want))
		})
	}
}

// The whole AUR package, with what it has on its own.
func TestAURPackageHasItsFilesAndNoOthers(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("GNU install")
	}
	program := filepath.Join(t.TempDir(), "program")
	testFile(t, program, "#!/bin/sh\n", 0o700)
	pkgdir := filepath.Join(t.TempDir(), "pkg")
	r := runPackaging(t, packagingRoot(t), packagingTools(t, "bash", "install", "ln", "find", "sed", "mkdir"), nil, false,
		aurFile(t, "install-files.sh"), pkgdir, program, "rimokon-bin")
	if r.code != 0 {
		t.Fatalf("install-files.sh: %+v", r)
	}
	usr := filepath.Join(pkgdir, "usr")
	// These two aren't the checkout's files as they are, and the program has a mode of its own
	for name, program := range map[string]string{"lgtv-devmode-renew": "beam", "rimokon-mpris": "rimokon"} {
		unit := filepath.Join(usr, "lib/systemd/user", name+".service")
		want := strings.Replace(packagingRead(t, filepath.Join(packagingRoot(t), "examples/systemd", name+".service")),
			"\nExecStart=%h/.local/bin/"+program+" ", "\nExecStart=/usr/bin/rimokon ", 1)
		if text := packagingRead(t, unit); text != want || !strings.Contains(text, "\nExecStart=/usr/bin/rimokon ") {
			t.Errorf("%s is\n%s\nwant\n%s", name, text, want)
		}
		packagingRemove(t, unit)
	}
	installed := filepath.Join(usr, "lib/beam-tv/bin/rimokon")
	if info, err := os.Lstat(installed); err != nil || info.Mode() != 0o755 || packagingRead(t, installed) != "#!/bin/sh\n" {
		t.Errorf("the program is %v, %v", info, err)
	}
	packagingRemove(t, installed)
	checkInstalled(t, usr, wantedFiles(t, wantAURAndNixOnLinux+`
bin/beam -> /usr/lib/beam-tv/bin/beam
bin/cast -> /usr/lib/beam-tv/bin/cast
bin/dlna -> /usr/lib/beam-tv/bin/dlna
bin/rimokon -> /usr/lib/beam-tv/bin/rimokon
bin/tv-screen -> /usr/lib/beam-tv/bin/tv-screen
lib/beam-tv/bin/beam -> rimokon
lib/beam-tv/bin/cast -> rimokon
lib/beam-tv/bin/dlna -> rimokon
lib/beam-tv/bin/tv-screen -> rimokon
lib/systemd/user/beam-mpris.service -> rimokon-mpris.service
lib/systemd/user/lgtv-devmode-renew.timer < examples/systemd/lgtv-devmode-renew.timer
share/doc/beam-tv/README.md < README.md
share/licenses/rimokon-bin/LICENSE < LICENSE
`))
}

func packagingRemove(t *testing.T, file string) {
	t.Helper()
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
}

// A package that lacks files must not be built.
func TestSharedInstallRefusesWhatItCantInstall(t *testing.T) {
	for _, tc := range []struct{ name, list, pkg, says string }{
		{"no such file", "aur file missing share/x\n", "aur", "no file missing"},
		{"no such folder", "aur tree missing share/x\n", "aur", "no folder missing"},
		{"empty folder", "aur tree empty share/x\n", "aur", "no files in empty"},
		{"folder for a file", "aur file full share/x\n", "aur", "no file full"},
		{"there already", "aur link a share/x\naur link b share/x\n", "aur", "share/x"},
		{"no such kind", "aur copy full/file share/x\n", "aur", "a kind that isn't one: copy"},
		{"no such package", "aur file full/file share/x\n", "arch", "not a package: arch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, folder := range []string{"packaging", "empty", "full"} {
				packagingMkdir(t, filepath.Join(dir, folder))
			}
			testFile(t, filepath.Join(dir, "full/file"), "x", 0o600)
			testFile(t, filepath.Join(dir, "packaging/shared-files"), tc.list, 0o600)
			if r := sharedInstall(t, dir, filepath.Join(dir, "usr"), tc.pkg); r.code == 0 || !strings.Contains(r.err, tc.says) {
				t.Errorf("got %+v, want a failure that says %q", r, tc.says)
			}
		})
	}
}

const (
	nfpmSharedStart = "  # >>> shared files: written from packaging/shared-files, by core/internal/ci/shared_files_test.go\n"
	nfpmSharedEnd   = "  # <<< shared files\n"
)

// The .deb's and .rpm's shared files are written into nfpm.yaml, with whole paths in the links.
func TestSharedFilesInNfpm(t *testing.T) {
	file := filepath.Join(packagingRoot(t), "packaging/linux/nfpm.yaml")
	spec := packagingRead(t, file)
	before, rest, started := strings.Cut(spec, nfpmSharedStart)
	got, after, ended := strings.Cut(rest, nfpmSharedEnd)
	if !started || !ended {
		t.Fatal("nfpm.yaml hasn't the lines around the shared files")
	}
	var section strings.Builder
	listed := map[string]string{}
	for line := range strings.Lines(packagingRead(t, filepath.Join(packagingRoot(t), "packaging/shared-files"))) {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) != 4 {
			t.Fatalf("shared-files: not PACKAGES KIND FROM TO: %s", line)
		}
		if !slices.Contains(strings.Split(fields[0], ","), "deb-rpm") {
			continue
		}
		from, to := fields[2], fields[3]
		switch fields[1] {
		case "file":
			listed[to] = "< " + from
			section.WriteString("  - src: " + from + "\n    dst: /usr/" + to + "\n    file_info:\n      mode: 0644\n")
		case "link":
			listed[to] = "-> " + from
			section.WriteString("  - src: " + path.Join("/usr", path.Dir(to), from) + "\n    dst: /usr/" + to +
				"\n    type: symlink\n    file_info:\n      mode: 0777\n")
		default:
			t.Fatalf("shared-files: nfpm.yaml can't take a %s: %s", fields[1], line)
		}
	}
	if want := wantedFiles(t, wantEverywhere+wantOnLinux); !maps.Equal(listed, want) {
		t.Errorf("shared-files gives the .deb and .rpm\n%v\nwant\n%v", listed, want)
	}
	if os.Getenv("RIMOKON_GOLDEN") == "write" {
		testFile(t, file, before+nfpmSharedStart+section.String()+nfpmSharedEnd+after, 0o644)
		return
	}
	if got != section.String() {
		t.Errorf("nfpm.yaml has\n%s\nwant\n%s\nRIMOKON_GOLDEN=write writes it", got, section.String())
	}
}
