package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// Legacy settings support is intentionally limited to the v0.11.0 converter.
func legacyFile() string { return filepath.Join(ConfigDir(), "config") }

// LegacyFile identifies the old config for temporary migration-related diagnostics.
func LegacyFile() string { return legacyFile() }

// LegacyConfigExit signals a settings migration is required (EX_CONFIG).
const LegacyConfigExit = 78

type LegacyConfig struct{}

func (LegacyConfig) Error() string {
	return "the old settings format is no longer read; run: rimokon settings migrate (or: rimokon settings migrate --print)"
}

func requireTOML() error { return LegacyPendingAt(ConfigFile()) }

// LegacyPendingAt checks an explicit logical user-config location, for profile readers.
func LegacyPendingAt(path string) error {
	old := filepath.Join(filepath.Dir(path), "config")
	if _, err := os.Lstat(path); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Unreadable{path, err}
	}
	if _, err := os.Stat(old); err == nil {
		return LegacyConfig{}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Unreadable{old, err}
	}
	return nil
}

// LegacyPending reports the temporary v0.11.0 conversion boundary.
func LegacyPending() error { return requireTOML() }

// Split camelCase and acronym boundaries before checking ambiguous short words.
var legacySecretAcronymBoundary = regexp.MustCompile(`([A-Z])([A-Z][a-z])`)
var legacySecretCamelBoundary = regexp.MustCompile(`([a-z0-9])([A-Z])`)

func legacySecretName(key string) bool {
	upper := strings.ToUpper(key)
	for _, long := range []string{"TOKEN", "PASSWORD", "PASSWD", "PASSPHRASE", "SECRET", "CREDENTIAL", "BEARER", "APIKEY", "SIGNATURE", "AUTHORIZATION"} {
		if strings.Contains(upper, long) {
			return true
		}
	}
	words := legacySecretAcronymBoundary.ReplaceAllString(key, "${1}_${2}")
	words = legacySecretCamelBoundary.ReplaceAllString(words, "${1}_${2}")
	for _, word := range strings.FieldsFunc(strings.ToUpper(words), func(r rune) bool { return r == '_' || r == '-' }) {
		switch word {
		case "KEY", "ACCESSKEY", "SECRETKEY", "PWD", "AUTH", "SIG", "PASS", "PIN", "COOKIE":
			return true
		}
	}
	return false
}

func legacySecret(key, value string) bool {
	// A named entry's suffix is the user's device or library name. Check
	// its fields and values, including URLs, without treating the name as a secret key.
	if _, named := namedPath(key); !named && legacySecretName(key) {
		return true
	}
	for _, word := range strings.Fields(value) {
		// Split named fields while leaving URLs and query/fragment strings intact.
		if name, fieldValue, ok := strings.Cut(word, "="); ok && !strings.Contains(name, "://") && !strings.HasPrefix(name, "//") && !strings.ContainsAny(name, "?#") {
			if legacySecretName(name) {
				return true
			}
			word = fieldValue
		}
		u, err := url.Parse(word)
		if err != nil {
			if strings.Contains(word, "://") {
				return true
			}
			continue
		}
		if u.Host == "" && u.RawQuery == "" && u.Fragment == "" {
			continue
		}
		if u.User != nil {
			return true
		}
		for _, encoded := range []string{u.RawQuery, u.EscapedFragment()} {
			params, err := url.ParseQuery(encoded)
			// A local path can contain question marks and semicolons. Only a
			// malformed URL's parameters are themselves grounds for refusal.
			if err != nil && u.Host != "" {
				return true
			}
			for k := range params {
				if legacySecretName(k) {
					return true
				}
			}
		}
	}
	return false
}

// convertLegacy is used only by the explicit converter. Test fixtures for
// ordinary commands use TOML directly. The old source is never executed.
func convertLegacy(path, text string) (string, []string, error) {
	if !utf8.ValidString(text) {
		return "", nil, NotUTF8{path, []byte(text)}
	}
	lines := map[string]int{}
	for i, line := range linesAsRead(text) {
		key, uses, ok := plainLine(line)
		if !ok || len(uses) > 0 {
			if _, err := parseTOML(path, text); err == nil {
				return "", nil, NotPlain{path, i + 1, "this looks like TOML: save it as config.toml"}
			}
			return "", nil, NotPlain{path, i + 1, "write the setting as a plain value before migrating"}
		}
		if key == "" {
			continue
		}
		_, raw, _ := assignment([]rune(line))
		if escapes(raw) {
			return "", nil, NotPlain{path, i + 1, "write the setting as a plain value before migrating"}
		}
		lines[key] = i + 1
	}
	old := ParseSettings(text)
	result := "# Converted by rimokon settings migrate. The original config is kept as a backup.\n"
	// Arbitrary old comments can carry credentials or pairing codes.
	// They remain in the untouched backup and are never sent to stdout.

	var warnings []string
	for _, key := range typedKeys(old) {
		value := old.Value(key)
		fail := func(why string) (string, []string, error) {
			return "", nil, NotPlain{path, lines[key], why + ": " + key}
		}
		if legacySecret(key, value) {
			return fail("move the secret to the environment or keys before migrating")
		}
		if _, ok := specFor(key); !ok && !environmentKey(key) {
			return fail("move this process-only setting to the environment")
		}
		if spec, ok := specFor(key); ok {
			if value == "" {
				continue
			}
			if spec.kind == "apps" {
				v, _ := typedValue(spec.kind, key, value)
				if len(v.([]string)) == 0 {
					continue
				}
			}
		} else if parent, ok := namedPath(key); ok {
			record := old.Record(key)
			if record.Has("name") {
				return fail("ambiguous named entry")
			}
			if record.Has("sonos") {
				if record.Value("speaker") == "" {
					record.Set("speaker", record.Value("sonos"))
				}
				record.Delete("sonos")
			}
			for _, k := range record.Keys() {
				if record.Value(k) != "" {
					continue
				}
				switch fieldKind(parent[0], k) {
				case "port":
					return fail("cannot safely convert empty " + k)
				case "cec-address":
					// An explicitly empty legacy addr selects CEC's default (0),
					// masking any learned address. Retain that meaning in TOML.
					record.Set(k, "0")
				}
			}
			next, err := checkedTOMLRecord(result, parent, NewDict(), record, false)
			if err != nil {
				return fail("cannot represent the setting as TOML")
			}
			result = next
			continue
		} else {
			if environmentAlias(key) {
				return fail("invalid named setting")
			}
			warnings = append(warnings, "kept "+key+" in [environment]")
			switch key {
			case "LGTV_HOST", "SAMSUNGTV_HOST", "ANDROIDTV_HOST", "CECTV_ADAPTER", "CAST_HOST", "BEAM_TV_HOST":
				warnings = append(warnings, "saved address override "+key+" applies to directed commands; prefer setting it for one command")
			}
		}
		next, err := editTOMLSetting(result, key, value, false)
		if err != nil {
			return fail("cannot represent the setting as TOML")
		}
		result = next
	}
	if _, err := parseTOML(path, result); err != nil {
		return "", nil, err
	}
	return result, warnings, nil
}

// The file itself is created at the logical location. A managed directory
// link would make that write land beside the managed source, so use --print.
func legacyDestinationSafe(dest string) bool {
	dir := filepath.Dir(dest)
	if inNixStore(dir) {
		return false
	}
	// HOME may have a system-managed alias (e.g. /var on macOS).
	// Everything below it must be a real directory. For XDG locations
	// outside HOME, inspect all their ancestors.
	base, err := filepath.Abs(home())
	if err != nil {
		return false
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return false
	}
	for dir != base && dir != filepath.Dir(dir) {
		if isLink(dir) {
			return false
		}
		dir = filepath.Dir(dir)
	}
	return true
}

func oldSettingsMissing(source string) error {
	return fmt.Errorf("no old settings to convert at %s", source)
}

func legacyDestinationError(dest string) error {
	why := "the destination is a link into managed files"
	if inNixStore(filepath.Dir(dest)) {
		why = "the destination is in managed files"
	}
	return fmt.Errorf("%s; run: rimokon settings migrate --print, then create a new config.toml in the managed source and link it at %s", why, dest)
}

func readLegacySource(source string) (string, fs.FileMode, error) {
	// O_NONBLOCK prevents a non-regular source from hanging migration.
	f, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", 0, oldSettingsMissing(source)
	}
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if !st.Mode().IsRegular() {
		return "", 0, fmt.Errorf("old settings at %s must be a regular file", source)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", 0, err
	}
	return string(data), st.Mode().Perm(), nil
}

// legacyPublish is the no-replacement publication boundary.
var legacyPublish = os.Link

// MigrateLegacy converts the old user config explicitly. Print mode has no
// lock or filesystem writes and only reads that user's source file.
func MigrateLegacy(printOnly bool, out, say io.Writer) error {
	source, dest := legacyFile(), ConfigFile()
	if _, err := os.Stat(source); errors.Is(err, fs.ErrNotExist) {
		return oldSettingsMissing(source)
	} else if err != nil {
		return err
	}
	read := func() (string, fs.FileMode, error) {
		return readLegacySource(source)
	}

	if !printOnly {
		if !legacyDestinationSafe(dest) {
			return legacyDestinationError(dest)
		}
		unlock, err := lockSettings()
		if err != nil {
			return err
		}
		defer unlock()
		if !legacyDestinationSafe(dest) {
			return legacyDestinationError(dest)
		}
		// Recover a staged file even if the interrupted converter had
		// already published its complete document before being stopped.
		if err := clearInterruptedWrites(dest); err != nil {
			return err
		}
		if _, err := os.Lstat(dest); err == nil {
			return fmt.Errorf("%s already exists; it is the settings file", dest)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	target := resolve(source)
	before, mode, err := read()
	if err != nil {
		return err
	}
	if resolve(source) != target {
		return fmt.Errorf("old settings changed meanwhile; try again")
	}
	result, warnings, err := convertLegacy(source, before)
	if err != nil {
		return err
	}
	if printOnly {
		_, err = io.WriteString(out, result)
		if err != nil {
			return err
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return fmt.Errorf("cannot write %s; run: rimokon settings migrate --print", dest)
		}
		if !legacyDestinationSafe(dest) {
			return legacyDestinationError(dest)
		}
		if err := clearInterruptedWrites(dest); err != nil {
			return err
		}
		tmp, err := beside(dest, result, 0o600)
		if err != nil {
			return fmt.Errorf("cannot write %s; run: rimokon settings migrate --print", dest)
		}
		defer os.Remove(tmp)
		f, err := os.OpenFile(tmp, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		syncErr := f.Sync()
		closeErr := f.Close()
		if syncErr != nil {
			return syncErr
		}
		if closeErr != nil {
			return closeErr
		}
		now, nowMode, err := read()
		if err != nil || now != before || nowMode != mode || resolve(source) != target {
			return fmt.Errorf("old settings changed meanwhile; try again")
		}
		if !legacyDestinationSafe(dest) {
			return legacyDestinationError(dest)
		}
		if err := legacyPublish(tmp, dest); err != nil {
			return fmt.Errorf("cannot create %s without replacing it: %w", dest, err)
		}
		if dir, err := os.Open(filepath.Dir(dest)); err == nil {
			_ = dir.Sync()
			_ = dir.Close()
		}
		fmt.Fprintf(say, "%s: wrote %s; kept the old settings as a backup\n", naming.Command(), dest)
		if isLink(source) {
			fmt.Fprintf(say, "%s: copy the new config.toml into your dotfiles, then remove the regular file at %s before home-manager switch; the old link and its target are unchanged\n", naming.Command(), dest)
		}
	}
	for _, warning := range warnings {
		fmt.Fprintln(say, naming.Command()+": "+warning)
	}
	return nil
}
