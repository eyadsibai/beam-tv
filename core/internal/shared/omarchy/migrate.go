package omarchy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
func InstallAndMigrate(ctx context.Context, home string, run Runner) error {
	if !Installed(home, ID) {
		if _, err := os.Lstat(filepath.Dir(manifestPath(home, ID))); !os.IsNotExist(err) {
			return fmt.Errorf("the %s plugin folder exists but has no matching manifest", ID)
		}
		addCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		out, err := run(addCtx, "omarchy", "plugin", "add", Repo, "--yes")
		cancel()
		if err != nil {
			return fmt.Errorf("couldn't add %s: %w: %s", ID, err, strings.TrimSpace(string(out)))
		}
	}
	return Migrate(ctx, home, run)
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

// moveSaved changes only the old widget entry, keeping its position, settings
// and all other JSON. This is used only when the shell cannot be running.
func moveSaved(raw []byte) ([]byte, error) {
	l, err := readLayout(raw)
	if err != nil {
		return nil, err
	}
	_, old := l.find(LegacyID)
	if !old {
		return raw, nil
	}
	_, found := l.find(ID)
	for _, section := range barSections {
		entries := l.entries[section]
		if entries == nil {
			continue
		}
		updated := make([]json.RawMessage, 0, len(entries))
		for _, entry := range entries {
			id, object := entryID(entry)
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

func migrateSaved(home string) error {
	path := filepath.Join(home, ".config", "omarchy", "shell.json")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil || parent != filepath.Dir(path) || !info.Mode().IsRegular() {
		return fmt.Errorf("Omarchy shell settings are managed; start the shell and run rimokon --widget-migrate")
	}
	old, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	data, err := moveSaved(old)
	if err != nil {
		return err
	}
	if bytes.Equal(data, old) {
		return nil
	}
	stage, err := os.CreateTemp(parent, ".shell-rename-")
	if err != nil {
		return err
	}
	defer os.Remove(stage.Name())
	defer stage.Close()
	if err := stage.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	if _, err := stage.Write(data); err != nil {
		return err
	}
	if err := stage.Sync(); err != nil {
		return err
	}
	if err := stage.Close(); err != nil {
		return err
	}
	// A concurrent edit or a managed-file replacement must not be overwritten.
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) || !bytes.Equal(raw, old) {
		return fmt.Errorf("Omarchy shell settings changed during migration; try again")
	}
	return os.Rename(stage.Name(), path)
}

// Migrate swaps one enabled widget for the other. Omarchy's bar setter changes
// an object entry in place; unlike clonedFrom, disabling the new widget will
// not revive the old one. A string entry has no settings, so insert the new
// widget at its old index before removing the original. Never disable old
// before the new manifest is discovered and its placement confirmed.
func Migrate(ctx context.Context, home string, run Runner) error {
	if !Installed(home, ID) {
		return fmt.Errorf("the %s plugin is not installed", ID)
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
		if strings.Contains(string(out), "not running") {
			return migrateSaved(home)
		}
		return err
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
			return fmt.Errorf("couldn't read the Omarchy plugin list; leaving %s as it was", LegacyID)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	if state := plugins.State(ID); state != Enabled && state != Disabled {
		return fmt.Errorf("Omarchy did not discover %s; leaving %s as it was", ID, LegacyID)
	}
	out, err = call("omarchy-shell", "shell", "listShellConfig")
	if err != nil {
		return err
	}
	layout, err := readLayout(out)
	if err != nil {
		return err
	}
	old, found := layout.find(LegacyID)
	if !found {
		return nil
	}
	_, newFound := layout.find(ID)
	if !newFound {
		if old.object {
			if _, err := call("omarchy", "bar", "set", LegacyID, "id", ID); err != nil {
				return err
			}
		} else {
			if _, err := call("omarchy", "plugin", "enable", ID, "--section", old.section, "--index", strconv.Itoa(old.index)); err != nil {
				return err
			}
		}
	}
	plugins = list()
	if plugins.State(ID) != Enabled {
		return fmt.Errorf("couldn't confirm %s is enabled; leaving the former widget installed", ID)
	}
	// An in-place swap made the old entry disappear. String/duplicate layouts
	// may still have an old entry, which can only be removed after the check.
	out, err = call("omarchy-shell", "shell", "listShellConfig")
	if err != nil {
		return err
	}
	layout, err = readLayout(out)
	if err != nil {
		return err
	}
	if _, found := layout.find(LegacyID); found {
		if _, err := call("omarchy", "plugin", "disable", LegacyID); err != nil {
			return err
		}
		out, err = call("omarchy-shell", "shell", "listShellConfig")
		if err != nil {
			return err
		}
		layout, err = readLayout(out)
		if err != nil {
			return err
		}
	}
	if _, found := layout.find(LegacyID); found {
		return fmt.Errorf("couldn't confirm %s is disabled", LegacyID)
	}
	if _, found := layout.find(ID); !found {
		return fmt.Errorf("couldn't confirm %s is on the bar", ID)
	}
	return nil
}
