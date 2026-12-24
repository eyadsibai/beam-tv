//go:build linux || darwin

package real

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/cli"
	acceptance "github.com/eyadsibai/rimokon/core/internal/e2e"
)

const (
	dryProfileArg  = "--read-dry-profile"
	dryProfileRoot = "RIMOKON_E2E_DRY_PROFILE_ROOT"
)

func isDryProfileChild(args []string) bool {
	return len(args) > 1 && args[1] == dryProfileArg
}

// The artifact-free dry-run uses the same native Beam profile commands
// built into this test executable. The helper can run only config-only
// commands, after identifying its private scratch and replacing the env.
func dryProfileChild(args []string, get Lookup, diagnostic io.Writer) int {
	if err := dryProfileEnvironment(args, get); err != nil {
		fmt.Fprintln(diagnostic, err)
		return 2
	}
	env, err := scratchEnv(get("HOME"), "/nonexistent")
	if err != nil {
		fmt.Fprintln(diagnostic, err)
		return 2
	}
	os.Clearenv()
	for key, value := range env {
		if err := os.Setenv(key, value); err != nil {
			fmt.Fprintln(diagnostic, err)
			return 2
		}
	}
	return cli.Main([]string{args[2], "--json"})
}

func dryProfileEnvironment(args []string, get Lookup) error {
	if len(args) != 3 || (args[2] != "tvs" && args[2] != "speakers") {
		return errors.New("the dry-run profile helper only lists saved TVs or speakers")
	}
	root, home := get(dryProfileRoot), get("HOME")
	if err := validateScratchIdentity(root, get(watchdogToken)); err != nil {
		return err
	}
	if home != root && (filepath.Dir(home) != root || !strings.HasPrefix(filepath.Base(home), "beam-e2e-profile-")) {
		return errors.New("the dry-run profile helper needs its own scratch home")
	}
	canonical, err := filepath.EvalSymlinks(home)
	if err != nil || canonical != home {
		return errors.New("the dry-run profile home isn't canonical")
	}
	stat, err := os.Lstat(home)
	if err != nil || !stat.IsDir() || stat.Mode().Perm() != 0o700 || !owned(stat) {
		return errors.New("the dry-run profile home isn't private and owned")
	}
	// The CLI can migrate settings and write a command log; never
	// allow a copied path (including legacy paths) to escape this home.
	return filepath.WalkDir(home, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !owned(info) {
			return errors.New("the dry-run profile home contains an unowned entry")
		}
		if info.IsDir() && info.Mode().Perm() == 0o700 {
			return nil
		}
		if sys, ok := info.Sys().(*syscall.Stat_t); ok && sys.Nlink == 1 && info.Mode().IsRegular() && info.Mode().Perm() == 0o600 {
			return nil
		}
		return errors.New("the dry-run profile home contains a linked or nonprivate entry")
	})
}

func dryRun(ctx context.Context, get Lookup, sources Sources, parent string, out io.Writer) (err error) {
	artifactPath := get("RIMOKON_E2E_BEAM")
	if artifactPath == "" && get("RIMOKON_E2E_REAL") == "1" && strings.TrimSpace(get("RIMOKON_E2E_HOST")) != "" {
		return errors.New("hardware mode needs RIMOKON_E2E_BEAM=/path/to/staged/beam")
	}
	pattern, err := journeyPattern(get("RIMOKON_E2E_RUN"))
	if err != nil {
		return err
	}
	journeys, mode := modeJourneys(strings.TrimSpace(get("RIMOKON_E2E_SPEAKER")) != "", get("RIMOKON_E2E_GENERIC") == "1")
	chosen := selectJourneys(journeys, pattern)
	if len(chosen) == 0 {
		return errors.New("RIMOKON_E2E_RUN matches none of the journeys")
	}
	var artifact *os.File
	if artifactPath != "" {
		if !filepath.IsAbs(artifactPath) {
			return errors.New("RIMOKON_E2E_BEAM must be an absolute staged executable")
		}
		artifact, err = openArtifact(artifactPath)
		if err != nil {
			return err
		}
		defer artifact.Close()
	}
	root, watcher, err := newScratch(parent)
	if err != nil {
		return err
	}
	r := &runner{root: root, watcher: watcher, procs: newProcessSet(root, watcher)}
	defer func() { err = errors.Join(err, r.close()) }()
	parserPath := "/nonexistent"
	if artifact != nil {
		r.beam = filepath.Join(root, "install", "bin", "beam")
		if err = installBeam(artifact, r.beam); err != nil {
			return err
		}
		parserPath = filepath.Dir(r.beam)
	}
	profiles, err := acceptance.ReadProfileFiles(root, filepath.Join(sources.ConfigDir, "config.toml"), sources.LearnedFile,
		func(path string) error {
			if !inside(root, path) {
				return errors.New("profile copy is outside the registered scratch home")
			}
			return nil
		}, func(path string) (acceptance.Profiles, error) {
			env, err := scratchEnv(path, parserPath)
			if err != nil {
				return acceptance.Profiles{}, err
			}
			return r.readProfiles(ctx, r.beam, env)
		})
	if err != nil {
		return err
	}
	host := strings.TrimSpace(get("RIMOKON_E2E_HOST"))
	if host == "" {
		host, err = firstLG(profiles, get("RIMOKON_E2E_WOL") == "1")
		if errors.Is(err, errNoLG) {
			return fmt.Errorf("no LG TV in %s", filepath.Join(sources.ConfigDir, "config.toml"))
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "(RIMOKON_E2E_HOST isn't set: using the first LG TV in the config, %s)\n", host)
	}
	if _, err := netip.ParseAddr(host); err != nil {
		return errors.New("real LG mode needs the TV's literal IP address, not a host name")
	}
	if _, ok := literalUnicast(host); !ok {
		return errors.New("the selected LG must have a literal unicast address")
	}
	r.env, err = scratchEnv(root, parserPath)
	if err != nil {
		return err
	}
	if err = os.Mkdir(filepath.Join(root, "config"), 0o700); err != nil {
		return err
	}
	speaker := strings.TrimSpace(get("RIMOKON_E2E_SPEAKER"))
	r.selection, err = acceptance.CopyRealConfig(filepath.Join(root, "config", "beam"), sources.ConfigDir, host, speaker, false, profiles)
	if err != nil {
		return err
	}
	if r.selection.Speaker != nil && !speakerLiteralAddress(r.selection.Speaker.Host) {
		return errors.New("the selected Sonos must have a saved literal unicast address")
	}
	if err = r.verifySelection(ctx, r.env); err != nil {
		return err
	}
	conf, err := os.ReadFile(filepath.Join(root, "config", "beam", "config.toml"))
	if err != nil {
		return err
	}
	tv, mac := r.selection.TV, r.selection.TV.MAC
	if mac == "" {
		mac = "not saved"
	}
	fmt.Fprintf(out, "would test the TV called %s at %s (MAC %s)\n", tv.Name, tv.Host, mac)
	contacted, prefix := "the TV "+tv.Host, "no speaker and"
	if sp := r.selection.Speaker; sp != nil {
		fmt.Fprintf(out, "and the Sonos called %s at %s: its volume and mute saved first and put back after each test and at the end; only volume +-2 and mute/unmute are done to it\n", sp.Name, sp.Host)
		contacted += " and the Sonos " + sp.Host + " (port 1400)"
		prefix = "one speaker and"
	} else {
		fmt.Fprintln(out, "no speaker (RIMOKON_E2E_SPEAKER isn't set): the speaker journeys skip")
	}
	fmt.Fprintln(out, "scratch config:\n  "+strings.ReplaceAll(strings.TrimSpace(string(conf)), "\n", "\n  "))
	files := make([]string, len(r.selection.Files))
	for i, path := range r.selection.Files {
		files[i] = filepath.Base(path)
	}
	fmt.Fprintln(out, "copied: "+strings.Join(files, ", "))
	fmt.Fprintf(out, "%s no other device in it; the tests would contact %s; nothing was contacted\n", prefix, contacted)
	names := make([]string, len(chosen))
	for i, j := range chosen {
		names[i] = j.name
	}
	if pattern == nil {
		fmt.Fprintf(out, "would run all %d %s journeys: %s\n", len(journeys), mode, strings.Join(names, ", "))
	} else {
		fmt.Fprintf(out, "would run %d of the %d %s journeys (RIMOKON_E2E_RUN=%s): %s\n", len(chosen), len(journeys), mode, pattern, strings.Join(names, ", "))
	}
	return nil
}
