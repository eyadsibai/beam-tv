package cli

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// helpText is what beam help prints: the bash beam's opening comment, until the bash beam
// goes (TestHelpIsTheBashBeams holds them to each other).
//
//go:embed help.txt
var helpText string

// ownCommand is "help" or "menu" for beam's commands that need no TV of Go's, after the
// settings are read: beam help (beam alone, -h, --help too) and beam menu; "" for any other.
func ownCommand(words []string) string {
	if len(words) == 0 {
		return "help"
	}
	switch words[0] {
	case "", "-h", "--help", "help":
		return "help"
	case "menu":
		return "menu"
	}
	return ""
}

func (b *beam) help() int {
	fmt.Fprint(b.stdout, helpText)
	return 0
}

// The Omarchy menu: beam menu [install|remove|print] puts the TV's rows into the menu's
// extensions file (or takes them out), between two markers, before the file's last line
// that ends with a closing brace; print says them.
const (
	menuBegin    = "  // >>> beam-tv — managed by `beam menu`, do not edit between the markers"
	menuEnd      = "  // <<< beam-tv"
	oldMenuBegin = "// >>> omarchy-tv-remote" // before the rename
	oldMenuEnd   = "// <<< omarchy-tv-remote"
)

// menuRow is one of the menu's entries; the fields left "" aren't in its JSON.
type menuRow struct{ key, icon, label, description, when, checked, action string }

func menuRows() []menuRow {
	const (
		plugin = "[[ -f $HOME/.config/omarchy/plugins/eyad.beam/manifest.json ]]"
		term   = "omarchy-launch-floating-terminal-with-presentation"
	)
	quiet := func(cmd string) string { // a command that says only how it failed, in a notification
		return `out=$(` + cmd + ` 2>&1) || notify-send -u critical TV "$(tail -n1 <<<"$out")"`
	}
	screen := func(active string) string {
		// Older Beam binaries ignore --active and print ordinary status with
		// exit 0. Require the quiet successful predicate before showing a row.
		return `out=$(beam screen status ` + active + ` 2>&1) && [ -z "$out" ]`
	}
	return []menuRow{
		{key: "tv", icon: "󰔂", label: "TV", description: "Living-room TV, casting and the TV as a screen",
			when: "command -v beam >/dev/null"},
		{key: "tv.remote", icon: "󰑔", label: "Remote", when: plugin, action: "omarchy-shell eyad.beam remote"},
		{key: "tv.cast", icon: "󰐊", label: "Cast a Video", when: plugin, action: "omarchy-shell eyad.beam caster"},
		{key: "tv.on", icon: "󰐥", label: "Turn TV On", action: quiet("beam tv on")},
		{key: "tv.off", icon: "󰤂", label: "Turn TV Off", action: quiet("beam tv off")},
		{key: "tv.screen", icon: "󰍹", label: "TV as a Screen", when: "command -v sunshine >/dev/null"},
		{key: "tv.screen.extend", icon: "󰍹", label: "Extend to the TV", description: "The TV becomes an extra monitor",
			checked: screen("--active=extend"), action: quiet("beam screen extend")},
		{key: "tv.screen.mirror", icon: "󰍺", label: "Mirror to the TV", description: "The TV shows this screen",
			checked: screen("--active=mirror"), action: quiet("beam screen mirror")},
		{key: "tv.screen.off", icon: "󰶐", label: "Stop", when: screen("--active"),
			action: quiet("beam screen off")},
		{key: "tv.setup", icon: "󰐲", label: "Set Up a TV", description: "Find the TVs on this network and pair one",
			action: term + " beam setup"},
		{key: "tv.devmode", icon: "󰅩", label: "LG Developer Mode", description: "Hours left before sideloaded apps stop",
			when:   `compgen -G "${XDG_CONFIG_HOME:-$HOME/.config}/beam/keys/*.lg-devmode-token" >/dev/null`,
			action: term + " beam devmode status"},
		{key: "tv.firewall", icon: "󰒃", label: "Let the TV Through the Firewall",
			description: "Casting needs the TV to reach this machine", when: "systemctl is-active -q ufw",
			action: term + " beam firewall"},
	}
}

// menuLines are the rows as the menu file has them: `  "key": {...},`, as jq's tojson wrote them.
func menuLines() []string {
	var lines []string
	for _, r := range menuRows() {
		var fields []string
		for _, f := range [][2]string{{"icon", r.icon}, {"label", r.label}, {"description", r.description},
			{"when", r.when}, {"checked", r.checked}, {"action", r.action}} {
			if f[1] != "" {
				fields = append(fields, quoted(f[0])+":"+quoted(f[1]))
			}
		}
		lines = append(lines, "  "+quoted(r.key)+": {"+strings.Join(fields, ",")+"},")
	}
	return lines
}

// quoted is s as jq's tojson writes a string (jq.go)
func quoted(s string) string {
	var b strings.Builder
	jqString(&b, s)
	return b.String()
}

func menuFile() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "omarchy", "extensions", "omarchy-menu.jsonc")
}

// menu is beam menu [install|remove|print]: what follows the action is never looked at.
func (b *beam) menu(args []string) int {
	action := "install" // also for an empty word, as bash's ${1:-install}
	if len(args) > 0 && args[0] != "" {
		action = args[0]
	}
	if action == "print" {
		fmt.Fprintln(b.stdout, strings.Join(menuLines(), "\n"))
		return 0
	}
	if action != "install" && action != "remove" {
		return b.die("usage: beam menu [install|remove]")
	}
	file := menuFile()
	if action == "remove" {
		text, err := os.ReadFile(file)
		if err != nil || !strings.Contains(string(text), menuBegin[1:]) && !strings.Contains(string(text), oldMenuBegin) {
			fmt.Fprintln(b.stdout, "the Omarchy menu has no TV entries")
			return 0
		}
	}
	if _, err := os.Stat(file); err == nil {
		if target, err := filepath.EvalSymlinks(file); err == nil && syscall.Access(target, 2) != nil { // (W_OK)
			return b.die(file + " isn't writable (managed by another tool?); add the rows from: beam menu print")
		}
	}
	if err := writeMenu(file, action == "install"); err != nil {
		var said menuRefused
		if errors.As(err, &said) {
			return b.die(file + string(said))
		}
		return b.die(err.Error())
	}
	if action == "install" {
		fmt.Fprintln(b.stdout, "added a TV submenu to the Omarchy menu")
	} else {
		fmt.Fprintln(b.stdout, "removed the TV entries from the Omarchy menu")
	}
	return 0
}

// menuRefused is what's wrong with the menu file, said after its name.
type menuRefused string

func (m menuRefused) Error() string { return string(m) }

// endsWithBrace is a line that ends with a closing brace (and blanks after it).
var endsWithBrace = regexp.MustCompile(`}[ \t\v\f\r]*$`)

// writeMenu writes the menu file without the TV's rows, and with them before its last line
// that ends with a brace when install. A link stays one: what it points at is written, in one
// step, with its mode kept.
func writeMenu(file string, install bool) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o777); err != nil {
		return err
	}
	if st, err := os.Stat(file); err != nil || st.Size() == 0 {
		if err := os.WriteFile(file, []byte("{\n}\n"), 0o666); err != nil {
			return err
		}
	}
	text, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	lines := strippedMenu(string(text))
	last := -1
	for i, l := range lines {
		if endsWithBrace.MatchString(l) {
			last = i
		}
	}
	if last < 0 {
		return menuRefused(" doesn't end with a closing } — fix it, then try again")
	}
	out := append([]string{}, lines[:last]...)
	if install {
		out = append(append(append(out, menuBegin), menuLines()...), menuEnd)
	}
	out = append(out, lines[last:]...)
	target, err := filepath.EvalSymlinks(file)
	if err != nil {
		return err
	}
	st, err := os.Stat(target)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), filepath.Base(target)+".")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // gone already once it's renamed
	_, err = tmp.WriteString(strings.Join(out, "\n") + "\n")
	if err == nil {
		err = tmp.Chmod(st.Mode().Perm())
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}

// strippedMenu is the file's lines without the TV's rows (between the markers, the old
// ones' too) and without the empty lines at its end.
func strippedMenu(text string) []string {
	var kept []string
	skip := false
	for _, l := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		switch {
		case strings.Contains(l, menuBegin[1:]) || strings.Contains(l, oldMenuBegin):
			skip = true
		case skip && (strings.Contains(l, menuEnd[1:]) || strings.Contains(l, oldMenuEnd)):
			skip = false
		case !skip:
			kept = append(kept, l)
		}
	}
	for len(kept) > 0 && kept[len(kept)-1] == "" {
		kept = kept[:len(kept)-1]
	}
	return kept
}
