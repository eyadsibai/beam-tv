package installer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const oldStockUnit = "[Unit]\nDescription=Show the living-room TV as a media player (MPRIS) for media keys and playerctl\n# Not needed with the Omarchy bar widget, which runs this itself.\nPartOf=graphical-session.target\nAfter=graphical-session.target\n\n[Service]\n# The keys run beam tv, beam vol and cast (and omarchy-shell, for Raise).\n# Add your folder here if one of them is elsewhere.\nEnvironment=PATH=%h/.local/bin:/usr/local/bin:/usr/bin\nExecStart=%h/.local/bin/beam mpris\nRestart=on-failure\n# Exit 78 means the user must migrate the settings before the worker can start.\nRestartPreventExitStatus=78\nRestartSec=10\n\n[Install]\nWantedBy=graphical-session.target\n"
const newStockUnit = "[Unit]\nDescription=Show the living-room TV as a media player (MPRIS) for media keys and playerctl\n# Not needed with the Omarchy bar widget, which runs this itself.\nPartOf=graphical-session.target\nAfter=graphical-session.target\n\n[Service]\n# The keys run rimokon tv, rimokon vol and cast (and omarchy-shell, for Raise).\n# Add your folder here if one of them is elsewhere.\nEnvironment=PATH=%h/.local/bin:/usr/local/bin:/usr/bin\nExecStart=%h/.local/bin/rimokon mpris\nRestart=on-failure\n# Exit 78 means the user must migrate the settings before the worker can start.\nRestartPreventExitStatus=78\nRestartSec=10\n\n[Install]\nWantedBy=graphical-session.target\nAlias=beam-mpris.service\n"

func TestRimokonCheckoutAliasAndOwnedUnitMigration(t *testing.T) {
	f := newFixture(t)
	writeFile(t, f.srcPath("examples/systemd/rimokon-mpris.service"), newStockUnit, 0o644)
	writeFile(t, f.homePath(".config/systemd/user/beam-mpris.service"), oldStockUnit, 0o644)
	// A user's existing enable link must still resolve the renamed unit.
	symlink(t, "../beam-mpris.service", f.homePath(".config/systemd/user/graphical-session.target.wants/beam-mpris.service"))
	symlink(t, "../rimokon-mpris.service", f.homePath(".config/systemd/user/graphical-session.target.wants/rimokon-mpris.service"))
	f.wantCode(0)
	a, err := os.Stat(f.homePath(".local/bin/beam"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.Stat(f.homePath(".local/bin/rimokon"))
	if err != nil || !os.SameFile(a, b) {
		t.Fatal("both command aliases must resolve the same verified executable")
	}
	wantLink(t, f.homePath(".config/systemd/user/beam-mpris.service"), "rimokon-mpris.service")
	wantLink(t, f.homePath(".config/systemd/user/rimokon-mpris.service"), f.srcPath("examples/systemd/rimokon-mpris.service"))
	wantFile(t, f.homePath(".config/systemd/user/graphical-session.target.wants/beam-mpris.service"), newStockUnit)
	f.wantCode(0, "--uninstall")
	wantAbsent(t, f.homePath(".local/bin/rimokon"))
	wantAbsent(t, f.homePath(".config/systemd/user/beam-mpris.service"))
	wantAbsent(t, f.homePath(".config/systemd/user/rimokon-mpris.service"))
	wantAbsent(t, f.homePath(".config/systemd/user/graphical-session.target.wants/beam-mpris.service"))
	wantAbsent(t, f.homePath(".config/systemd/user/graphical-session.target.wants/rimokon-mpris.service"))
}

func TestRimokonUnitMigrationPreservesCustomUnitAndForeignLink(t *testing.T) {
	for _, custom := range []bool{true, false} {
		f := newFixture(t)
		writeFile(t, f.srcPath("examples/systemd/rimokon-mpris.service"), newStockUnit, 0o644)
		if custom {
			writeFile(t, f.homePath(".config/systemd/user/beam-mpris.service"), oldStockUnit+"# my change\n", 0o644)
			f.wantCode(0)
			wantFile(t, f.homePath(".config/systemd/user/beam-mpris.service"), oldStockUnit+"# my change\n")
			wantAbsent(t, f.homePath(".config/systemd/user/rimokon-mpris.service"))
		} else {
			writeFile(t, f.homePath(".config/systemd/user/beam-mpris.service"), oldStockUnit, 0o644)
			foreign := f.homePath("my-unit")
			writeFile(t, foreign, "foreign\n", 0o600)
			symlink(t, foreign, f.homePath(".config/systemd/user/rimokon-mpris.service"))
			f.wantCode(1)
			wantFile(t, f.homePath(".config/systemd/user/beam-mpris.service"), oldStockUnit)
			wantLink(t, f.homePath(".config/systemd/user/rimokon-mpris.service"), foreign)
			if !strings.Contains(f.err.String(), "rimokon-mpris.service") {
				t.Fatal("missing foreign-unit guidance")
			}
		}
		f.wantCode(0, "--uninstall")
		// A custom legacy unit or an unmanaged new unit is never removed.
		if _, err := os.Lstat(f.homePath(".config/systemd/user/beam-mpris.service")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRimokonInstallerKeepsOldSettingsAndInstallsCompletions(t *testing.T) {
	for _, args := range [][]string{nil, {"--dev"}} {
		f := newFixture(t)
		t.Setenv("HOME", f.home)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(f.home, ".config"))
		t.Setenv("BEAM_NO_DISCOVERY", "1")
		writeFile(t, f.homePath(".config/beam/config.toml"), "[tv.den]\nkind = 'lg'\nhost = '192.0.2.1'\n", 0600)
		writeFile(t, f.homePath(".config/beam/keys/sentinel"), "paired\n", 0600)
		for _, path := range []string{
			".local/share/bash-completion/completions/rimokon",
			".local/share/zsh/site-functions/_rimokon",
			".config/fish/completions/rimokon.fish",
		} {
			writeFile(t, f.srcPath(path), "fixture\n", 0600)
		}
		f.wantCode(0, args...)
		for _, path := range []string{
			".local/share/bash-completion/completions/rimokon",
			".local/share/zsh/site-functions/_rimokon",
			".config/fish/completions/rimokon.fish",
		} {
			wantLink(t, f.homePath(path), f.srcPath(path))
		}
		wantAbsent(t, f.homePath(".config/rimokon"))
		wantFile(t, f.homePath(".config/beam/keys/sentinel"), "paired\n")
		f.wantCode(0, "--uninstall")
		wantAbsent(t, f.homePath(".config/rimokon"))
		wantFile(t, f.homePath(".config/beam/keys/sentinel"), "paired\n")
	}
}

func TestRimokonUnitUninstallPreservesForeignEnableLink(t *testing.T) {
	f := newFixture(t)
	writeFile(t, f.srcPath("examples/systemd/rimokon-mpris.service"), newStockUnit, 0644)
	writeFile(t, f.homePath(".config/systemd/user/beam-mpris.service"), oldStockUnit, 0644)
	foreign := f.homePath("custom.service")
	writeFile(t, foreign, "custom\n", 0600)
	link := f.homePath(".config/systemd/user/graphical-session.target.wants/beam-mpris.service")
	symlink(t, foreign, link)
	f.wantCode(0)
	f.wantCode(0, "--uninstall")
	wantLink(t, link, foreign)
}
