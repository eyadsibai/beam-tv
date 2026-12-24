package installer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const oldLayout = `{"version":1,"bar":{"layout":{"left":[{"id":"clock"},{"id":"eyad.beam","mediaKeys":false,"title":"Den","refreshIntervalSec":42},{"id":"volume"}]}},"other":{"keep":true}}`
const newLayout = `{"version":1,"bar":{"layout":{"left":[{"id":"clock"},{"id":"eyad.rimokon","mediaKeys":false,"title":"Den","refreshIntervalSec":42},{"id":"volume"}]}},"other":{"keep":true}}`

func installOldPlugin(t *testing.T, f *fixture, dev bool) {
	t.Helper()
	writeFile(t, f.srcPath(plugin+"/manifest.json"), `{"id":"eyad.rimokon"}`, 0644)
	if dev {
		if err := os.MkdirAll(f.homePath(oldPluginRel), 0755); err != nil {
			t.Fatal(err)
		}
		symlink(t, f.srcPath(oldPluginRel+"/manifest.json"), f.homePath(oldPluginRel+"/manifest.json"))
		symlink(t, f.srcPath(oldPluginRel+"/Service.qml"), f.homePath(oldPluginRel+"/Service.qml"))
	} else {
		writeFile(t, f.homePath(oldPluginRel+"/manifest.json"), `{"id":"eyad.beam"}`, 0644)
		writeFile(t, f.homePath(oldPluginRel+"/Service.qml"), "old plugin\n", 0644)
		writeFile(t, f.homePath(oldPluginRel+"/.installed-from"), f.src+"\n", 0644)
	}
	f.commands.tools["omarchy"] = true
	f.commands.tools["omarchy-shell"] = true
	f.commands.tools["omarchy-restart-shell"] = true
}

func sameLayout(t *testing.T, got, want string) {
	t.Helper()
	var a, b any
	if err := json.Unmarshal([]byte(got), &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("layout %s, want %s", got, want)
	}
}

func TestPluginRenameRescansAndPreservesBarSlot(t *testing.T) {
	const stringOld = `{"version":1,"bar":{"layout":{"left":["clock","eyad.beam","volume"]}}}`
	const stringBoth = `{"version":1,"bar":{"layout":{"left":["clock",{"id":"eyad.rimokon"},"eyad.beam","volume"]}}}`
	const stringNew = `{"version":1,"bar":{"layout":{"left":["clock",{"id":"eyad.rimokon"},"volume"]}}}`
	const disabled = `{"version":1,"bar":{"layout":{"left":["clock","volume"]}}}`
	for _, mode := range []string{"copy", "dev", "rescan fails", "id change fails", "list invalid", "string", "enable fails", "enable not confirmed", "disable not confirmed", "already enabled", "new foreign", "old disabled"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			installOldPlugin(t, f, mode == "dev")
			layout := oldLayout
			switch mode {
			case "string", "enable fails", "enable not confirmed":
				layout = stringOld
			case "disable not confirmed":
				layout = stringBoth
			case "old disabled":
				layout = disabled
			case "already enabled":
				layout = newLayout
			case "new foreign":
				writeFile(t, f.homePath(plugin+"/Service.qml"), "foreign", 0644)
			}
			initial := layout
			scanned, lists := false, 0
			var mutations []string
			f.commands.omarchyRun = func(c Command) error {
				switch strings.Join(c.Args, " ") {
				case "shell rescanPlugins":
					if mode == "rescan fails" {
						return fakeExit(1)
					}
					scanned = true
				case "plugin list --json":
					lists++
					if mode == "list invalid" {
						fmt.Fprint(c.Stdout, "not JSON")
						return nil
					}
					old := strings.Contains(layout, `"eyad.beam"`)
					newEnabled := strings.Contains(layout, `"eyad.rimokon"`)
					if !scanned || lists == 1 {
						if mode == "dev" {
							fmt.Fprint(c.Stdout, `[]`)
						} else {
							fmt.Fprintf(c.Stdout, `[{"id":"eyad.beam","enabled":%t}]`, old)
						}
						return nil
					}
					if mode == "dev" {
						fmt.Fprintf(c.Stdout, `[{"id":"eyad.rimokon","enabled":%t}]`, newEnabled)
					} else {
						fmt.Fprintf(c.Stdout, `[{"id":"eyad.beam","enabled":%t},{"id":"eyad.rimokon","enabled":%t}]`, old, newEnabled)
					}
				case "shell listShellConfig":
					fmt.Fprint(c.Stdout, layout)
				case "bar set eyad.beam id eyad.rimokon":
					mutations = append(mutations, "replace")
					if !scanned || lists < 2 {
						t.Error("replaced before rescan found the new manifest")
					}
					if mode == "id change fails" {
						return fakeExit(1)
					}
					layout = newLayout
				case "plugin enable eyad.rimokon --section left --index 1":
					mutations = append(mutations, "enable")
					if !scanned || lists < 2 {
						t.Error("enabled before scan found replacement")
					}
					if mode == "enable fails" {
						return fakeExit(1)
					}
					if mode != "enable not confirmed" {
						layout = stringBoth
					}
				case "plugin disable eyad.beam":
					mutations = append(mutations, "disable")
					if layout != stringBoth {
						t.Fatal("disabled old before new placed")
					}
					if mode != "disable not confirmed" {
						layout = stringNew
					}
				default:
					t.Fatalf("unexpected Omarchy call %v", c.Args)
				}
				return nil
			}
			var args []string
			if mode == "dev" {
				args = []string{"--dev"}
			}
			code := f.run(args...)
			switch mode {
			case "copy", "dev", "string", "already enabled", "old disabled":
				want := newLayout
				var changes []string
				switch mode {
				case "copy", "dev":
					changes = []string{"replace"}
				case "string":
					want = stringNew
					changes = []string{"enable", "disable"}
				case "old disabled":
					want = disabled
				}
				if code != 0 || !slices.Equal(mutations, changes) {
					t.Errorf("upgrade code %d, changes %v, stderr %s", code, mutations, f.err.String())
				}
				sameLayout(t, layout, want)
				f.wantCode(0, args...)
				if !slices.Equal(mutations, changes) {
					t.Errorf("rerun changed the migrated slot: %v", mutations)
				}
			default:
				if code == 0 {
					t.Error("failed migration reported success")
				}
				sameLayout(t, layout, initial)
				if !slices.Contains(f.commandNames(), "beam menu install") || !slices.Contains(f.commandNames(), "omarchy-restart-shell ") {
					t.Errorf("failure skipped remaining installation: %v", f.commandNames())
				}
				if mode == "new foreign" && len(mutations) != 0 {
					t.Errorf("foreign plugin was altered: %v", mutations)
				}
			}
		})
	}
}

func TestPluginRenameWithoutRunningShellKeepsLayout(t *testing.T) {
	for _, body := range []string{oldLayout, `{"version":1,"bar":{"layout":{"left":["clock","eyad.beam","volume"]}}}`} {
		t.Run(body, func(t *testing.T) {
			f := newFixture(t)
			installOldPlugin(t, f, false)
			path := f.homePath(".config/omarchy/shell.json")
			writeFile(t, path, body, 0600)
			f.commands.omarchyRun = func(c Command) error { fmt.Fprint(c.Stderr, "omarchy-shell is not running\n"); return fakeExit(1) }
			f.wantCode(0)
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			sameLayout(t, string(got), strings.Replace(body, "eyad.beam", "eyad.rimokon", 1))
			before := string(got)
			f.wantCode(0)
			got, err = os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != before {
				t.Error("second offline install changed saved settings")
			}
			if _, err := os.Stat(filepath.Join(f.home, oldPluginRel)); err != nil {
				t.Errorf("old plugin not retained: %v", err)
			}
		})
	}
}

// An already enabled replacement may have been placed by "plugin add --enable"
// before migration. That default entry must never replace the former widget's
// customized position or settings.
func TestPluginRenameWithBothWidgets(t *testing.T) {
	const prefix = `{"version":1,"bar":{"layout":{`
	const suffix = `}},"other":{"keep":true}}`
	const oldLeft = `"left":[{"id":"clock"},{"id":"eyad.beam","mediaKeys":false,"title":"Den","refreshIntervalSec":42},{"id":"volume"}]`
	const newLeft = `"left":[{"id":"clock"},{"id":"eyad.rimokon","mediaKeys":false,"title":"Den","refreshIntervalSec":42},{"id":"volume"}]`
	const right = `"right":[{"id":"omarchy.tray"},{"id":"network"}]`
	const newDefault = `"right":[{"id":"omarchy.tray"},{"id":"eyad.rimokon"},{"id":"network"}]`
	const newExplicitDefaults = `"right":[{"id":"omarchy.tray"},{"id":"eyad.rimokon","mediaKeys":true,"hideWhenUnreachable":false,"title":"","refreshIntervalSec":30},{"id":"network"}]`
	const newCustom = `"right":[{"id":"omarchy.tray"},{"id":"eyad.rimokon","title":"Kitchen"},{"id":"network"}]`
	const newFormerTitle = `"right":[{"id":"omarchy.tray"},{"id":"eyad.rimokon","title":"Living room"},{"id":"network"}]`
	const oldDefault = `"right":[{"id":"omarchy.tray"},{"id":"eyad.beam"},{"id":"network"}]`
	const oldExplicitDefault = `"right":[{"id":"omarchy.tray"},{"id":"eyad.beam","title":"Living room"},{"id":"network"}]`
	const customLeft = `"left":[{"id":"eyad.rimokon","title":"Kitchen"}]`
	const newMoved = `"right":[{"id":"omarchy.tray"},{"id":"network"},{"id":"eyad.rimokon"}]`
	for _, tc := range []struct {
		name, initial, withoutNew, want string
		actions                         []string
		fail                            bool
	}{
		{"new at default", prefix + oldLeft + "," + newDefault + suffix, prefix + oldLeft + "," + right + suffix, prefix + newLeft + "," + right + suffix, []string{"disable new", "replace old"}, false},
		{"new with explicit defaults", prefix + oldLeft + "," + newExplicitDefaults + suffix, prefix + oldLeft + "," + right + suffix, prefix + newLeft + "," + right + suffix, []string{"disable new", "replace old"}, false},
		{"new customized", prefix + customLeft + "," + oldDefault + suffix, "", prefix + customLeft + "," + right + suffix, []string{"disable old"}, false},
		{"old with former explicit default", prefix + customLeft + "," + oldExplicitDefault + suffix, "", prefix + customLeft + "," + right + suffix, []string{"disable old"}, false},
		{"old with current custom title", prefix + customLeft + "," + oldExplicitDefault + suffix, "", prefix + customLeft + "," + oldExplicitDefault + suffix, nil, true},
		{"both customized", prefix + oldLeft + "," + newCustom + suffix, "", prefix + oldLeft + "," + newCustom + suffix, nil, true},
		{"new title matches former default", prefix + oldLeft + "," + newFormerTitle + suffix, "", prefix + oldLeft + "," + newFormerTitle + suffix, nil, true},
		{"unknown replacement defaults", prefix + oldLeft + "," + newExplicitDefaults + suffix, "", prefix + oldLeft + "," + newExplicitDefaults + suffix, nil, true},
		{"both positioned", prefix + oldLeft + "," + newMoved + suffix, "", prefix + oldLeft + "," + newMoved + suffix, nil, true},
	} {
		for _, offline := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/offline=%t", tc.name, offline), func(t *testing.T) {
				f := newFixture(t)
				installOldPlugin(t, f, false)
				// The v0.12 widget's title default is different from Rimokon's.
				const manifestBody = `","barWidget":{"defaultSection":"right","defaults":{"mediaKeys":true,"hideWhenUnreachable":false,"refreshIntervalSec":30},"schema":[{"key":"title","defaultValue":`
				newManifest := `{"id":"eyad.rimokon` + manifestBody + `""}]}}`
				if tc.name == "unknown replacement defaults" {
					newManifest = `{"id":"eyad.rimokon","barWidget":{"defaultSection":"right"}}`
				}
				writeFile(t, f.srcPath(plugin+"/manifest.json"), newManifest, 0644)
				oldTitleDefault := `"Living room"`
				if tc.name == "old with current custom title" {
					oldTitleDefault = `""`
				}
				writeFile(t, f.homePath(oldPluginRel+"/manifest.json"), `{"id":"eyad.beam`+manifestBody+oldTitleDefault+`}]}}`, 0644)
				layout := tc.initial
				var actions []string
				path := f.homePath(".config/omarchy/shell.json")
				if offline {
					writeFile(t, path, layout, 0600)
				}
				f.commands.omarchyRun = func(c Command) error {
					if offline {
						fmt.Fprint(c.Stderr, "omarchy-shell is not running\n")
						return fakeExit(1)
					}
					switch strings.Join(c.Args, " ") {
					case "shell rescanPlugins":
					case "plugin list --json":
						fmt.Fprintf(c.Stdout, `[{"id":"eyad.beam","enabled":%t},{"id":"eyad.rimokon","enabled":%t}]`, strings.Contains(layout, `"eyad.beam"`), strings.Contains(layout, `"eyad.rimokon"`))
					case "shell listShellConfig":
						fmt.Fprint(c.Stdout, layout)
					case "plugin disable eyad.rimokon":
						actions = append(actions, "disable new")
						layout = tc.withoutNew
					case "bar set eyad.beam id eyad.rimokon":
						actions = append(actions, "replace old")
						layout = tc.want
					case "plugin disable eyad.beam":
						actions = append(actions, "disable old")
						// Model the old slot disappearing, never the new copy.
						if tc.name == "new at default" {
							layout = prefix + `"left":[{"id":"clock"},{"id":"volume"}],` + newDefault + suffix
						} else if tc.fail {
							layout = prefix + `"left":[{"id":"clock"},{"id":"volume"}],` + newCustom + suffix
						} else {
							layout = tc.want
						}
					default:
						t.Fatalf("unexpected Omarchy call %v", c.Args)
					}
					return nil
				}
				code := f.run()
				if (code != 0) != tc.fail {
					t.Errorf("exit %d, want failure=%v: %s", code, tc.fail, f.err.String())
				}
				if offline {
					data, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					layout = string(data)
				} else if !slices.Equal(actions, tc.actions) {
					t.Errorf("mutations %v, want %v", actions, tc.actions)
				}
				sameLayout(t, layout, tc.want)
				if tc.fail && !strings.Contains(f.err.String(), "both widgets") {
					t.Errorf("missing actionable ambiguity diagnostic: %s", f.err.String())
				}
				if !tc.fail {
					f.wantCode(0)
					if !offline && !slices.Equal(actions, tc.actions) {
						t.Errorf("rerun mutated widget layout: %v", actions)
					}
				}
			})
		}
	}
}
