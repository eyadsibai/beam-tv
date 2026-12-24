package omarchy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// Runner also lets the source installer use its isolated command adapter.
type Runner func(context.Context, string, ...string) ([]byte, error)

func Run(ctx context.Context, tool string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.WaitDelay = time.Second
	return cmd.CombinedOutput()
}

func manifestPath(home, id string) string {
	return filepath.Join(home, ".config", "omarchy", "plugins", id, "manifest.json")
}

// Installed checks the actual manifest. A dev installation may link its files.
func Installed(home, id string) bool {
	raw, err := os.ReadFile(manifestPath(home, id))
	if err != nil {
		return false
	}
	var manifest struct{ ID string }
	return json.Unmarshal(raw, &manifest) == nil && manifest.ID == id
}

// InstallAndMigrate is the explicit upgrade command shown by the old mirror.
// Adding the new plugin without enabling it leaves the old layout untouched
// until Migrate can preserve its actual placement.
// onBar is Migrate's: whether the widget is on the bar afterwards.
func InstallAndMigrate(ctx context.Context, home string, run Runner) (onBar bool, err error) {
	if !Installed(home, ID) {
		if _, err := os.Lstat(filepath.Dir(manifestPath(home, ID))); !os.IsNotExist(err) {
			return false, fmt.Errorf("the %s plugin folder exists but has no matching manifest", ID)
		}
		addCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		out, err := run(addCtx, "omarchy", "plugin", "add", Repo, "--yes")
		cancel()
		// Omarchy installs the files before asking its shell to rescan. When
		// that is the only failed step, the exact new manifest proves the
		// installation succeeded and the saved layout can still be migrated.
		if err != nil && !(Installed(home, ID) && shellNotRunning(out)) {
			return false, fmt.Errorf("couldn't add %s: %w: %s", ID, err, strings.TrimSpace(string(out)))
		}
	}
	return Migrate(ctx, home, run)
}

// Stopped is whether Omarchy's shell isn't running, so that a command that asks it can't work yet.
func Stopped(ctx context.Context, run Runner) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := run(ctx, "omarchy-shell", "shell", "rescanPlugins")
	return err != nil && shellNotRunning(out)
}

func shellNotRunning(out []byte) bool {
	message := strings.TrimSpace(string(out))
	last := message[strings.LastIndexByte(message, '\n')+1:]
	return last == "omarchy-shell is not running"
}

type barLayout struct {
	root, bar map[string]json.RawMessage
	entries   map[string][]json.RawMessage
}
type slot struct {
	section string
	index   int
	object  bool
}

var barSections = []string{"left", "centerBegin", "center", "centerEnd", "tray", "right"}

func readLayout(raw []byte) (barLayout, error) {
	var layout barLayout
	if err := json.Unmarshal(raw, &layout.root); err != nil || layout.root == nil {
		return layout, fmt.Errorf("invalid Omarchy shell settings")
	}
	if data := layout.root["bar"]; len(data) > 0 {
		if err := json.Unmarshal(data, &layout.bar); err != nil {
			return layout, fmt.Errorf("invalid Omarchy bar settings")
		}
	}
	if data := layout.bar["layout"]; len(data) > 0 {
		if err := json.Unmarshal(data, &layout.entries); err != nil {
			return layout, fmt.Errorf("invalid Omarchy bar layout")
		}
	}
	return layout, nil
}
func entryID(raw json.RawMessage) (string, bool) {
	var name string
	if json.Unmarshal(raw, &name) == nil {
		return name, false
	}
	var object struct{ ID string }
	if json.Unmarshal(raw, &object) == nil {
		return object.ID, true
	}
	return "", false
}
func (l barLayout) find(id string) (slot, bool) {
	for _, section := range barSections {
		for i, raw := range l.entries[section] {
			if name, object := entryID(raw); name == id {
				return slot{section, i, object}, true
			}
		}
	}
	return slot{}, false
}

// A string or an object carrying only the ID has no per-widget settings.
func (l barLayout) plain(s slot) bool {
	if !s.object {
		return true
	}
	var fields map[string]json.RawMessage
	return json.Unmarshal(l.entries[s.section][s.index], &fields) == nil && len(fields) == 1
}

// Use the installed widget's own manifest: a setting's default can change
// between Beam versions (the old title was "Living room", the new is empty).
// Unreadable or foreign manifests do not establish defaults.
type widgetDefaults struct {
	section string
	values  map[string]any
}

func readWidgetDefaults(home, id string) widgetDefaults {
	raw, err := os.ReadFile(manifestPath(home, id))
	if err != nil {
		return widgetDefaults{}
	}
	var manifest struct {
		ID        string
		BarWidget struct {
			DefaultSection string
			Defaults       map[string]any
			Schema         []struct {
				Key          string
				DefaultValue json.RawMessage
			}
		}
	}
	if json.Unmarshal(raw, &manifest) != nil || manifest.ID != id {
		return widgetDefaults{}
	}
	values := manifest.BarWidget.Defaults
	if values == nil {
		values = make(map[string]any)
	}
	for _, field := range manifest.BarWidget.Schema {
		if _, found := values[field.Key]; !found && len(field.DefaultValue) > 0 {
			var value any
			if json.Unmarshal(field.DefaultValue, &value) == nil {
				values[field.Key] = value
			}
		}
	}
	return widgetDefaults{section: manifest.BarWidget.DefaultSection, values: values}
}

func (l barLayout) defaultSettings(s slot, defaults widgetDefaults) bool {
	if !s.object {
		return true
	}
	var fields map[string]any
	if err := json.Unmarshal(l.entries[s.section][s.index], &fields); err != nil {
		return false
	}
	delete(fields, "id")
	for key, value := range fields {
		if expected, ok := defaults.values[key]; !ok || !reflect.DeepEqual(value, expected) {
			return false
		}
	}
	return true
}

// Omarchy's default right-hand placement is immediately after its tray, or
// the section's end if there is no tray. An entry elsewhere may have been
// deliberately moved, even when it has no custom settings.
func (l barLayout) defaultSlot(s slot, defaults widgetDefaults) bool {
	if defaults.section != "right" || s.section != "right" || !l.defaultSettings(s, defaults) {
		return false
	}
	entries := l.entries[s.section]
	for i, entry := range entries {
		if id, _ := entryID(entry); id == "omarchy.tray" {
			return s.index == i+1
		}
	}
	return s.index == len(entries)-1
}

// An unattended upgrade can discard a default copy, but never choose between
// two separately customized widgets. Also recognize a previously interrupted
// string-entry migration: it inserted a plain new ID immediately before old.
func (l barLayout) preferLegacy(home string, old, replacement slot) (bool, error) {
	if l.defaultSlot(replacement, readWidgetDefaults(home, ID)) {
		return true, nil
	}
	if l.defaultSlot(old, readWidgetDefaults(home, LegacyID)) || (!old.object && l.plain(replacement) &&
		old.section == replacement.section && old.index == replacement.index+1) {
		return false, nil
	}
	return false, fmt.Errorf("both widgets have settings or a chosen bar position; disable the unwanted widget in Omarchy, then run rimokon --widget-migrate")
}

// moveSaved changes only the old widget entry, keeping its position, settings
// and all other JSON. This is used only when the shell cannot be running.
func moveSaved(home string, raw []byte) ([]byte, error) {
	l, err := readLayout(raw)
	if err != nil {
		return nil, err
	}
	old, exists := l.find(LegacyID)
	if !exists {
		return raw, nil
	}
	keepOld := true
	if replacement, exists := l.find(ID); exists {
		keepOld, err = l.preferLegacy(home, old, replacement)
		if err != nil {
			return nil, err
		}
	}
	found := !keepOld
	for _, section := range barSections {
		entries := l.entries[section]
		if entries == nil {
			continue
		}
		updated := make([]json.RawMessage, 0, len(entries))
		for _, entry := range entries {
			id, object := entryID(entry)
			if id == ID && keepOld {
				continue
			}
			if id == LegacyID {
				if found {
					continue
				}
				found = true
				if object {
					var fields map[string]json.RawMessage
					if err := json.Unmarshal(entry, &fields); err != nil {
						return nil, err
					}
					fields["id"], _ = json.Marshal(ID)
					entry, err = json.Marshal(fields)
				} else {
					entry, err = json.Marshal(ID)
				}
				if err != nil {
					return nil, err
				}
			}
			updated = append(updated, entry)
		}
		l.entries[section] = updated
	}
	l.bar["layout"], err = json.Marshal(l.entries)
	if err != nil {
		return nil, err
	}
	l.root["bar"], err = json.Marshal(l.bar)
	if err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(l.root, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func migrateSaved(home string) (onBar bool, err error) {
	path := filepath.Join(home, ".config", "omarchy", "shell.json")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil || parent != filepath.Dir(path) || !info.Mode().IsRegular() {
		return false, fmt.Errorf("Omarchy shell settings are managed; start the shell and run rimokon --widget-migrate")
	}
	old, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	data, err := moveSaved(home, old)
	if err != nil {
		return false, err
	}
	l, err := readLayout(data)
	if err != nil {
		return false, err
	}
	_, onBar = l.find(ID)
	if bytes.Equal(data, old) {
		return onBar, nil
	}
	stage, err := os.CreateTemp(parent, ".shell-rename-")
	if err != nil {
		return false, err
	}
	defer os.Remove(stage.Name())
	defer stage.Close()
	if err := stage.Chmod(info.Mode().Perm()); err != nil {
		return false, err
	}
	if _, err := stage.Write(data); err != nil {
		return false, err
	}
	if err := stage.Sync(); err != nil {
		return false, err
	}
	if err := stage.Close(); err != nil {
		return false, err
	}
	// A concurrent edit or a managed-file replacement must not be overwritten.
	current, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if !os.SameFile(info, current) || !bytes.Equal(raw, old) {
		return false, fmt.Errorf("Omarchy shell settings changed during migration; try again")
	}
	if err := os.Rename(stage.Name(), path); err != nil {
		return false, err
	}
	return onBar, nil
}

// Migrate swaps one enabled widget for the other. Omarchy's bar setter changes
// an object entry in place; unlike clonedFrom, disabling the new widget will
// not revive the old one. A string entry has no settings, so insert the new
// widget at its old index before removing the original. Never disable old
// before the new manifest is discovered and its placement confirmed.
// onBar is whether the new widget is on the bar afterwards: with neither there, nothing was moved.
func Migrate(ctx context.Context, home string, run Runner) (onBar bool, err error) {
	if !Installed(home, ID) {
		return false, fmt.Errorf("the %s plugin is not installed", ID)
	}
	call := func(tool string, args ...string) ([]byte, error) {
		attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		out, err := run(attempt, tool, args...)
		if err != nil {
			return out, fmt.Errorf("%s %s: %w: %s", tool, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return out, nil
	}
	out, err := call("omarchy-shell", "shell", "rescanPlugins")
	if err != nil {
		if shellNotRunning(out) {
			return migrateSaved(home)
		}
		return false, err
	}
	list := func() Plugins {
		out, err := call("omarchy", "plugin", "list", "--json")
		if err != nil {
			return nil
		}
		return Parse(out)
	}
	// Like omarchy plugin add, wait for the asynchronous scan to discover the ID.
	var plugins Plugins
	for i := 0; i < 40; i++ {
		plugins = list()
		if state := plugins.State(ID); state == Enabled || state == Disabled {
			break
		}
		if plugins == nil {
			return false, fmt.Errorf("couldn't read the Omarchy plugin list; leaving %s as it was", LegacyID)
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	if state := plugins.State(ID); state != Enabled && state != Disabled {
		return false, fmt.Errorf("Omarchy did not discover %s; leaving %s as it was", ID, LegacyID)
	}
	out, err = call("omarchy-shell", "shell", "listShellConfig")
	if err != nil {
		return false, err
	}
	layout, err := readLayout(out)
	if err != nil {
		return false, err
	}
	old, found := layout.find(LegacyID)
	if !found {
		_, onBar := layout.find(ID)
		return onBar, nil
	}
	replacement, newFound := layout.find(ID)
	if newFound {
		keepOld, err := layout.preferLegacy(home, old, replacement)
		if err != nil {
			return false, err
		}
		if keepOld {
			// Only remove the default copy. The old configured slot remains
			// active until the ordinary, already-verified replacement below.
			if _, err := call("omarchy", "plugin", "disable", ID); err != nil {
				return false, err
			}
			out, err = call("omarchy-shell", "shell", "listShellConfig")
			if err != nil {
				return false, err
			}
			layout, err = readLayout(out)
			if err != nil {
				return false, err
			}
			old, found = layout.find(LegacyID)
			_, newFound = layout.find(ID)
			if !found || newFound {
				return false, fmt.Errorf("couldn't confirm the default replacement was removed while the former widget remains")
			}
		}
	}
	if !newFound {
		if old.object {
			if _, err := call("omarchy", "bar", "set", LegacyID, "id", ID); err != nil {
				return false, err
			}
		} else {
			if _, err := call("omarchy", "plugin", "enable", ID, "--section", old.section, "--index", strconv.Itoa(old.index)); err != nil {
				return false, err
			}
		}
	}
	plugins = list()
	if plugins.State(ID) != Enabled {
		return false, fmt.Errorf("couldn't confirm %s is enabled; leaving the former widget installed", ID)
	}
	// An in-place swap made the old entry disappear. String/duplicate layouts
	// may still have an old entry, which can only be removed after the check.
	out, err = call("omarchy-shell", "shell", "listShellConfig")
	if err != nil {
		return false, err
	}
	layout, err = readLayout(out)
	if err != nil {
		return false, err
	}
	if _, found := layout.find(LegacyID); found {
		if _, err := call("omarchy", "plugin", "disable", LegacyID); err != nil {
			return false, err
		}
		out, err = call("omarchy-shell", "shell", "listShellConfig")
		if err != nil {
			return false, err
		}
		layout, err = readLayout(out)
		if err != nil {
			return false, err
		}
	}
	if _, found := layout.find(LegacyID); found {
		return false, fmt.Errorf("couldn't confirm %s is disabled", LegacyID)
	}
	if _, found := layout.find(ID); !found {
		return false, fmt.Errorf("couldn't confirm %s is on the bar", ID)
	}
	return true, nil
}
