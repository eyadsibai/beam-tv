//go:build linux || darwin

package completions

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// Each shell looks for the scenes and the libraries in the settings folder that beam uses.
func TestSettingsFolder(t *testing.T) {
	const rimokon, beam = "rimokon", "beam"
	full := func(name, file string) func(string) error {
		return func(dir string) error {
			if err := os.MkdirAll(filepath.Join(dir, name), 0o700); err != nil || file == "" {
				return err
			}
			return os.WriteFile(filepath.Join(dir, name, file), nil, 0o600)
		}
	}
	link := func(name, to string) func(string) error {
		return func(dir string) error { return os.Symlink(to, filepath.Join(dir, name)) }
	}
	old := full(beam, "config.toml")
	cases := []struct {
		name string
		made []func(dir string) error
	}{
		{"neither", nil},
		{"the old one", []func(string) error{old}},
		{"the new one", []func(string) error{full(rimokon, "config.toml")}},
		{"both", []func(string) error{old, full(rimokon, "config.toml")}},
		{"an empty new one", []func(string) error{old, full(rimokon, "")}},
		{"both empty", []func(string) error{full(beam, ""), full(rimokon, "")}},
		{"a hidden file in the new one", []func(string) error{old, full(rimokon, ".keep")}},
		{"the new one a link to an empty folder", []func(string) error{old, full("dotfiles", ""), link(rimokon, "dotfiles")}},
		{"the new one a link to a full folder", []func(string) error{old, full("dotfiles", "config.toml"), link(rimokon, "dotfiles")}},
		{"the new one a link to nowhere", []func(string) error{old, link(rimokon, "gone")}},
		{"the new one a link to itself", []func(string) error{old, link(rimokon, rimokon)}},
		{"the new one a file", []func(string) error{old, func(dir string) error { return os.WriteFile(filepath.Join(dir, rimokon), nil, 0o600) }}},
		{"the new one unreadable", []func(string) error{old, func(dir string) error { return os.Mkdir(filepath.Join(dir, rimokon), 0) }}},
		{"the old one a link to nowhere", []func(string) error{link(beam, "gone")}},
		{"moved", []func(string) error{full(rimokon, "config.toml"), link(beam, rimokon)}},
	}
	const function = `eval "$(sed -n '/^_beam_config()/,/^}/p' "$1")"; _beam_config`
	for _, shell := range []struct {
		name string
		args []string
	}{
		{"bash", []string{"-c", function, "_", contract.Repo(bashDir, "beam")}},
		{"zsh", []string{"-fc", function, "_", contract.Repo(zshDir, "_beam")}},
		{"fish", []string{"--no-config", "-c", `source $argv[1]; __beam_config`, contract.Repo(fishDir, "beam.fish")}},
	} {
		t.Run(shell.name, func(t *testing.T) {
			h := &shellHome{Home: contract.New(t), t: t}
			if shell.name != "bash" {
				h.installShell(shell.name)
			}
			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					dir := h.Path("with space", filepath.Base(t.Name()))
					must(t, os.MkdirAll(dir, 0o700))
					for _, make := range c.made {
						must(t, make(dir))
					}
					want := filepath.Join(naming.Path(dir), "config.toml")
					h.With("XDG_CONFIG_HOME="+dir).Run(shell.name, shell.args...).Want(0, want+"\n", "")
				})
			}
		})
	}
}
