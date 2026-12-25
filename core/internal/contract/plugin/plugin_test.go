//go:build linux || darwin

// Package plugin checks the Omarchy bar plugin and the Linux remote app, without
// starting the real desktop shell or sending anything to a device. Optional Quickshell and
// QML linter tests use their own temporary homes.
package plugin

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

func pluginPath(parts ...string) string {
	return contract.Repo(append([]string{".config", "omarchy", "plugins", "eyad.rimokon"}, parts...)...)
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.Valid(b) {
		t.Fatalf("%s is not UTF-8 text", path)
	}
	return string(b)
}

type qmlFolder struct {
	name string
	path string
}

func folders() []qmlFolder {
	return []qmlFolder{{"bar", pluginPath()}, {"app", contract.Repo("apps", "linux")}}
}

func (f qmlFolder) qml(t *testing.T, name string) string {
	t.Helper()
	return read(t, filepath.Join(f.path, name+".qml"))
}

func qml(t *testing.T, name string) string {
	t.Helper()
	return folders()[0].qml(t, name)
}

func appQML(t *testing.T, name string) string {
	t.Helper()
	return folders()[1].qml(t, name)
}

func (f qmlFolder) matchingFiles(t *testing.T, pattern string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(f.path, pattern))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("no %s files match %q", f.name, pattern)
	}
	return files
}

func matchingFiles(t *testing.T, pattern string) []string {
	t.Helper()
	return folders()[0].matchingFiles(t, pattern)
}

func suffix(t *testing.T, text, start string) string {
	t.Helper()
	at := strings.Index(text, start)
	if at < 0 {
		t.Fatalf("no %q in source", start)
	}
	return text[at:]
}

func prefix(t *testing.T, text, end string) string {
	t.Helper()
	at := strings.Index(text, end)
	if at < 0 {
		t.Fatalf("no %q in source section", end)
	}
	return text[:at]
}

func section(t *testing.T, text, start, end string) string {
	t.Helper()
	return prefix(t, suffix(t, text, start), end)
}

func qmlFunction(t *testing.T, text, name string) string {
	t.Helper()
	return section(t, text, "function "+name+"(", "\n  }")
}

func lineWith(t *testing.T, text, word string) string {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, word) {
			return line
		}
	}
	t.Fatalf("no line containing %q", word)
	return ""
}

func contains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("source lacks %q", part)
		}
	}
}

func excludes(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if strings.Contains(text, part) {
			t.Errorf("source contains %q", part)
		}
	}
}

func matches(t *testing.T, text, pattern string) {
	t.Helper()
	if !regexp.MustCompile(pattern).MatchString(text) {
		t.Errorf("source does not match %s", pattern)
	}
}

func rejects(t *testing.T, text, pattern string) {
	t.Helper()
	if regexp.MustCompile(pattern).MatchString(text) {
		t.Errorf("source matches forbidden pattern %s", pattern)
	}
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func readObject(t *testing.T, path string) map[string]any {
	t.Helper()
	var result map[string]any
	if err := json.Unmarshal([]byte(read(t, path)), &result); err != nil || result == nil {
		t.Fatalf("%s: expected JSON object (%v)", path, err)
	}
	return result
}

func keys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

func (f qmlFolder) catalog(t *testing.T, lang string) map[string]any {
	t.Helper()
	return readObject(t, filepath.Join(f.path, "i18n", lang+".json"))
}

var translationKey = regexp.MustCompile(`"((?:panel|service|remote|cast)\.[A-Za-z0-9_.]*[A-Za-z0-9_])"`)
var placeholder = regexp.MustCompile(`%\p{Nd}`)
var plurals = map[string][]string{"en": {"one", "other"}, "ar": {"few", "many", "one", "other", "two", "zero"}}

func placeholders(t *testing.T, value any) map[string]bool {
	t.Helper()
	text, ok := value.(string)
	if !ok {
		t.Fatalf("a translation is %T, want a string", value)
	}
	found := map[string]bool{}
	for _, p := range placeholder.FindAllString(text, -1) {
		found[p] = true
	}
	return found
}

func TestTranslation_EveryKeyTheQMLUsesIsInEnglish(t *testing.T) {
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			checkQMLKeys(t, folder)
		})
	}
}

func checkQMLKeys(t *testing.T, folder qmlFolder) {
	t.Helper()
	en := folder.catalog(t, "en")
	for _, path := range folder.matchingFiles(t, "*.qml") {
		for _, match := range translationKey.FindAllStringSubmatch(read(t, path), -1) {
			if _, ok := en[match[1]]; !ok {
				t.Errorf("%s: missing English key %s", filepath.Base(path), match[1])
			}
		}
	}
}

func TestTranslation_TranslationsMatchEnglish(t *testing.T) {
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			checkTranslations(t, folder)
		})
	}
}

func checkTranslations(t *testing.T, folder qmlFolder) {
	t.Helper()
	en := folder.catalog(t, "en")
	// With no translation but English, or an empty one, this would pass with nothing checked
	checked := 0
	for _, path := range folder.matchingFiles(t, "i18n/*.json") {
		lang := strings.TrimSuffix(filepath.Base(path), ".json")
		if lang == "en" {
			continue
		}
		other := folder.catalog(t, lang)
		if len(other) == 0 {
			t.Errorf("%s/%s.json has no translations", folder.name, lang)
		}
		checked++
		for _, key := range keys(other) {
			t.Run(lang+"/"+key, func(t *testing.T) {
				english, ok := en[key]
				if !ok {
					t.Fatal("key is absent from English")
				}
				englishForms, englishPlural := english.(map[string]any)
				forms, plural := other[key].(map[string]any)
				if englishPlural != plural {
					t.Fatal("plural form differs from English")
				}
				if !plural {
					equal(t, "placeholders", placeholders(t, other[key]), placeholders(t, english))
					return
				}
				want := placeholders(t, englishForms["other"])
				if required, known := plurals[lang]; known {
					equal(t, "plural forms", keys(forms), required)
				}
				equal(t, "other form placeholders", placeholders(t, forms["other"]), want)
				for name, form := range forms {
					for p := range placeholders(t, form) {
						if !want[p] {
							t.Errorf("plural form %s contains unknown placeholder %s", name, p)
						}
					}
				}
			})
		}
	}
	if checked == 0 {
		t.Fatal("no translation besides English to check")
	}
}

func TestTranslation_EnglishPluralsHaveOneAndOther(t *testing.T) {
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			for key, value := range folder.catalog(t, "en") {
				if forms, ok := value.(map[string]any); ok {
					equal(t, key, keys(forms), plurals["en"])
				}
			}
		})
	}
}

func TestManifest_RequiredFields(t *testing.T) {
	m := readObject(t, pluginPath("manifest.json"))
	equal(t, "schema version", m["schemaVersion"], float64(1))
	equal(t, "plugin ID", m["id"], filepath.Base(pluginPath()))
	for _, key := range []string{"name", "version", "kinds", "entryPoints"} {
		if _, ok := m[key]; !ok {
			t.Errorf("manifest lacks %s", key)
		}
	}
}

func TestManifest_EntryPointsExistAndStayInside(t *testing.T) {
	m := readObject(t, pluginPath("manifest.json"))
	entries, ok := m["entryPoints"].(map[string]any)
	if !ok {
		t.Fatal("entryPoints is not an object")
	}
	for kind, value := range entries {
		entry, ok := value.(string)
		if !ok || filepath.IsAbs(entry) || slices.Contains(strings.Split(entry, "/"), "..") {
			t.Errorf("entry point %s leaves plugin: %v", kind, value)
			continue
		}
		if st, err := os.Stat(pluginPath(entry)); err != nil || !st.Mode().IsRegular() {
			t.Errorf("entry point %s (%s) is not a file: %v", kind, entry, err)
		}
	}
}

func TestManifest_NoSymlinks(t *testing.T) {
	err := filepath.WalkDir(pluginPath(), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			t.Errorf("symlink in plugin: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestShowButtonsArePinnedToTheBarsDisplayedTV(t *testing.T) {
	bar := folders()[0]
	svc := bar.qml(t, "Service")
	panel := bar.qml(t, "Panel")
	for _, need := range []string{"parsed.shows", `["show", name]`, `targetedFor(tv.id`, "actionOut.text"} {
		if !strings.Contains(svc, need) {
			t.Errorf("bar needs %q for a TV-specific saved show", need)
		}
	}
	if strings.Contains(panel, "modelData.app_only") {
		t.Error("the bar should say it once on opening, not mark each button")
	}
	for _, need := range []string{"media.shows", "detail: modelData.service", "media.openShow(modelData.name)"} {
		if !strings.Contains(panel, need) {
			t.Errorf("bar should display and open a saved show: missing %q", need)
		}
	}
}
