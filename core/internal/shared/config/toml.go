package config

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

// Each typed scalar has exactly one old environment spelling.
type scalarSpec struct{ key, table, field, kind string }

var scalars = []scalarSpec{
	{"BEAM_TV", "", "default", "string"},
	{"BEAM_APPS", "", "apps", "apps"},
	{"BEAM_VIDEO_DIRS", "", "video_dirs", "dirs"},
	{"CAST_HWENC", "cast", "hwenc", "string"},
	{"DLNA_PORT", "cast", "dlna_port", "port0"},
	{"CAST_PROXY_DNS", "cast", "proxy_dns", "bool"},
	{"CAST_DEBUG", "cast", "debug", "bool"},
	{"TV_SCREEN_LAYOUT", "screen", "layout", "string"},
	{"TV_SCREEN_MODE", "screen", "mode", "string"},
	{"TV_SCREEN_SCALE", "screen", "scale", "positive-number"},
	{"TV_SCREEN_POS", "screen", "pos", "string"},
	{"TV_SCREEN_AUDIO", "screen", "audio", "string"},
	{"BEAM_NO_DISCOVERY", "discovery", "disabled", "bool"},
	{"BEAM_LOG_DEBUG", "log", "debug", "bool"},
	{"BEAM_LOG_MAX", "log", "max_bytes", "positive-int"},
	{"BEAM_WEB_PORT", "web", "port", "port"},
}

func specFor(key string) (scalarSpec, bool) {
	for _, spec := range scalars {
		if spec.key == key {
			return spec, true
		}
	}
	return scalarSpec{}, false
}

func fieldKind(table, key string) string {
	switch table {
	case "tv":
		switch key {
		case "kind", "host", "mac", "speaker", "cast", "speaker_input", "wake_relay":
			return "string"
		case "addr":
			return "cec-address"
		case "adb", "sdb", "speaker_power", "remote":
			return "bool"
		case "adbport", "api_port", "pair_port":
			return "port"
		}
	case "speaker":
		switch key {
		case "kind", "host", "pid", "zone":
			return "string"
		case "port":
			return "port"
		}
	case "show":
		if key == "id" || key == "service" {
			return "string"
		}
	case "library":
		switch key {
		case "kind", "url", "user", "server":
			return "string"
		}
	}
	return ""
}

func validRecordName(table, name string) bool {
	if table == "show" {
		return ShowName(name)
	}
	return isName(name)
}

func tablePrefix(table string) string {
	switch table {
	case "tv":
		return TVPrefix
	case "speaker":
		return SpeakerPrefix
	case "library":
		return LibraryPrefix
	case "show":
		return ShowPrefix
	}
	return ""
}

// Reserved variables govern a process or a test, not the settings file.
func environmentKey(key string) bool {
	if !plainName.MatchString(key) || shellNames.MatchString(key) {
		return false
	}
	for _, prefix := range []string{"BEAM_E2E_", "BEAM_TEST_", "BEAM_CONTRACT_", "BEAM_EMU_", "BEAM_EMULATOR_", "BEAM_ANDROID_EMULATOR_", "BEAM_ATV_", "BEAM_SIMTEST_", "BEAM_NIX_", "BEAM_PYTHON_"} {
		if strings.HasPrefix(key, prefix) {
			return false
		}
	}
	return !slices.Contains([]string{"BEAM_BIN", "BEAM_IMPL", "BEAM_CAST_IMPL", "BEAM_CEC_VIVID", "BEAM_NO_CORE", "BEAM_WEB_NO_CORE", "BEAM_SCENES", "BEAM_SCENE_TV", "BEAM_SCENE_WORDS", "BEAM_SLEEP_FIRING", "BEAM_IN_SLEEP_TIMER", "BEAM_STARTED"}, key)
}

// IsUsersVariable says whether an environment variable is one that people set, not one of a
// process's own or the tests'.
func IsUsersVariable(name string) bool { return environmentKey(name) }

func environmentAlias(key string) bool {
	if _, ok := specFor(key); ok {
		return true
	}
	// These upper-case keys are established process and driver overrides,
	// rather than names of a configured record.
	switch key {
	case "BEAM_TV_HOST", "BEAM_TV_KIND", "BEAM_SONOS_HOST", "BEAM_SONOS_NAME", "BEAM_SONOS_PORT", "BEAM_SPEAKER_KIND", "BEAM_SPEAKER_OPTS":
		return false
	}
	for _, prefix := range []string{TVPrefix, SpeakerPrefix, SonosPrefix, LibraryPrefix, ShowPrefix} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

func scalarString(kind string, value any) (string, bool) {
	switch kind {
	case "string":
		s, ok := value.(string)
		return s, ok
	case "bool":
		v, ok := value.(bool)
		if v {
			return "1", ok
		}
		return "0", ok
	case "positive-number":
		var v float64
		switch n := value.(type) {
		case float64:
			v = n
		case int64:
			v = float64(n)
		default:
			return "", false
		}
		return strconv.FormatFloat(v, 'f', -1, 64), v > 0 && !math.IsInf(v, 0)
	default:
		n, ok := value.(int64)
		if !ok {
			return "", false
		}
		switch kind {
		case "port":
			ok = n > 0 && n <= 65535
		case "port0":
			ok = n >= 0 && n <= 65535
		case "cec-address":
			ok = n >= 0 && n <= 14
		case "positive-int":
			ok = n > 0
		default:
			ok = false
		}
		return strconv.FormatInt(n, 10), ok
	}
}

func stringList(value any) ([]string, bool) {
	a, ok := value.([]any)
	if !ok {
		return nil, false
	}
	list := make([]string, 0, len(a))
	for _, entry := range a {
		s, ok := entry.(string)
		if !ok {
			return nil, false
		}
		list = append(list, s)
	}
	return list, true
}

func astKey(n *unstable.Node) []string {
	var key []string
	for i := n.Key(); i.Next(); {
		key = append(key, string(i.Node().Data))
	}
	return key
}

// Source order is relevant for the default TV and lists.
func tomlOrder(data []byte) (map[string]int, map[string]int) {
	order := map[string]int{}
	lines := map[string]int{}
	p := unstable.Parser{}
	p.Reset(data)
	var parent []string
	add := func(path []string, line int) {
		for i := 1; i <= len(path); i++ {
			k := strings.Join(path[:i], "\x00")
			if _, exists := order[k]; !exists {
				order[k] = len(order)
				lines[k] = line
			}
		}
	}
	keyLine := func(n *unstable.Node) int {
		it := n.Key()
		if !it.Next() {
			return 1
		}
		offset := int(it.Node().Raw.Offset)
		return bytes.Count(data[:offset], []byte{'\n'}) + 1
	}
	var inline func([]string, *unstable.Node, int)
	inline = func(path []string, v *unstable.Node, line int) {
		add(path, line)
		if v.Kind != unstable.InlineTable {
			return
		}
		for it := v.Children(); it.Next(); {
			n := it.Node()
			if n.Kind == unstable.KeyValue {
				inline(append(slices.Clone(path), astKey(n)...), n.Value(), keyLine(n))
			}
		}
	}
	for p.NextExpression() {
		n := p.Expression()
		switch n.Kind {
		case unstable.Table, unstable.ArrayTable:
			parent = astKey(n)
			add(parent, keyLine(n))
		case unstable.KeyValue:
			inline(append(slices.Clone(parent), astKey(n)...), n.Value(), keyLine(n))
		}
	}
	return order, lines
}

func orderedKeys(m map[string]any, order map[string]int, parent ...string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.SortStableFunc(keys, func(a, b string) int {
		left, lok := order[strings.Join(append(slices.Clone(parent), a), "\x00")]
		right, rok := order[strings.Join(append(slices.Clone(parent), b), "\x00")]
		if lok && rok && left != right {
			return left - right
		}
		if lok != rok {
			if lok {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	return keys
}

func parseRecord(table, name string, fields map[string]any, order map[string]int) (*Dict, []string) {
	record := NewDict()
	for _, field := range orderedKeys(fields, order, table, name) {
		if field == "extra" && table != "show" {
			extra, ok := fields[field].(map[string]any)
			if !ok {
				return nil, []string{field}
			}
			for _, k := range orderedKeys(extra, order, table, name, field) {
				v, ok := extra[k].(string)
				if !ok || fieldKind(table, k) != "" || k == "name" || k == "sonos" || k == "" || strings.ContainsAny(k, "= \t\r\n") {
					return nil, []string{"extra", k}
				}
				record.Set(k, v)
			}
			continue
		}
		s, ok := scalarString(fieldKind(table, field), fields[field])
		if !ok {
			return nil, []string{field}
		}
		if field == "kind" && table != "library" {
			kinds := TVKinds
			if table == "speaker" {
				kinds = SpeakerKinds
			}
			if canonical := kinds[py.Lower(s)]; canonical != "" {
				s = canonical
			}
		}
		record.Set(field, s)
	}
	if table == "show" {
		if field := savedShow(record).Mistake(); field != "" {
			return nil, []string{field}
		}
	}
	return record, nil
}

// parseTOML validates the schema. Errors name a setting rather than its value.
func parseTOML(path, text string) (*Dict, error) {
	var root map[string]any
	if err := toml.Unmarshal([]byte(text), &root); err != nil {
		line := 1
		if e, ok := err.(*toml.DecodeError); ok {
			line, _ = e.Position()
		}
		return nil, NotPlain{Path: path, Line: line, Why: "invalid TOML settings"}
	}
	order, lines := tomlOrder([]byte(text))
	out := NewDict()
	bad := func(key ...string) (*Dict, error) {
		line := lines[strings.Join(key, "\x00")]
		if line < 1 {
			line = 1
		}
		return nil, NotPlain{Path: path, Line: line, Why: "invalid or unknown TOML setting " + py.Repr(strings.Join(key, "."))}
	}
	for _, key := range orderedKeys(root, order) {
		value := root[key]
		if prefix := tablePrefix(key); prefix != "" {
			m, ok := value.(map[string]any)
			if !ok {
				return bad(key)
			}
			for _, name := range orderedKeys(m, order, key) {
				fields, ok := m[name].(map[string]any)
				if !validRecordName(key, name) || !ok {
					return bad(key, name)
				}
				record, field := parseRecord(key, name, fields, order)
				if field != nil {
					return bad(append([]string{key, name}, field...)...)
				}
				out.SetRecord(prefix+name, record)
			}
			continue
		}
		if key == "volume_limits" {
			policy, invalid := parseVolumeLimits(value, order)
			if invalid != nil {
				return bad(invalid...)
			}
			out.volumeLimits = policy
			continue
		}
		if key == "environment" {
			m, ok := value.(map[string]any)
			if !ok {
				return bad(key)
			}
			for _, name := range orderedKeys(m, order, key) {
				v, ok := m[name].(string)
				as := naming.Variable(name) // RIMOKON_X is BEAM_X here too, and wins over it
				if !ok || !environmentKey(as) || environmentAlias(as) {
					return bad(key, name)
				}
				if _, newer := m[naming.NewVariable(name)]; !newer {
					out.Set(as, v)
				}
			}
			continue
		}
		entries, isTable := value.(map[string]any)
		table := ""
		if isTable {
			table = key
		} else {
			entries = map[string]any{key: value}
		}
		if isTable && !slices.Contains([]string{"cast", "screen", "discovery", "log", "web"}, table) {
			return bad(table)
		}
		for _, field := range orderedKeys(entries, order, table) {
			found := false
			for _, spec := range scalars {
				if spec.table != table || spec.field != field {
					continue
				}
				found = true
				if spec.kind == "apps" || spec.kind == "dirs" {
					list, ok := stringList(entries[field])
					if !ok {
						return bad(field)
					}
					sep := ", "
					if spec.kind == "dirs" {
						sep = ":"
					}
					out.SetList(spec.key, list, sep)
				} else {
					v, ok := scalarString(spec.kind, entries[field])
					if !ok {
						if table == "" {
							return bad(field)
						}
						return bad(table, field)
					}
					out.Set(spec.key, v)
				}
				break
			}
			if !found {
				if table == "" {
					return bad(field)
				}
				return bad(table, field)
			}
		}
	}
	return out, nil
}

// typedValue is the inverse compatibility projection for owned writes and
// converter input. Typed keys never infer a type from a string's spelling.
func typedValue(kind, key, value string) (any, error) {
	if kind == "string" {
		return value, nil
	}
	if kind == "bool" {
		switch key {
		case "adb", "sdb", "speaker_power":
			return FlagOn(value), nil
		case "BEAM_NO_DISCOVERY", "BEAM_LOG_DEBUG":
			return value != "" && value != "0", nil
		default:
			return value == "1", nil
		}
	}
	if kind == "apps" || kind == "dirs" {
		sep := ","
		if kind == "dirs" {
			sep = ":"
			value, _, _ = strings.Cut(value, "\n")
		}
		list := []string{}
		for _, v := range strings.Split(value, sep) {
			if kind == "apps" {
				v = strings.Join(py.Fields(v), " ")
			}
			if v != "" {
				list = append(list, v)
			}
		}
		return list, nil
	}
	var n any
	if kind == "positive-number" {
		if v, err := strconv.ParseFloat(value, 64); err == nil {
			n = v
		}
	} else if v, ok := py.Int(value); ok && v.IsInt64() {
		n = v.Int64()
	}
	if _, ok := scalarString(kind, n); !ok {
		return nil, fmt.Errorf("invalid value for %s", key)
	}
	return n, nil
}

// pathText uses the encoder for quoting each key independently.
func pathText(path []string) string {
	parts := make([]string, len(path))
	for i, key := range path {
		encoded, _ := toml.Marshal(map[string]string{key: ""})
		parts[i], _, _ = strings.Cut(string(encoded), " = ")
	}
	return strings.Join(parts, ".")
}

// typedKeys consolidates the two plain speaker aliases at the first position
// where that speaker occurred, using the modern value when both exist.
func typedKeys(settings *Dict) []string {
	var keys []string
	seen := map[string]bool{}
	for _, key := range settings.Keys() {
		if name, ok := strings.CutPrefix(key, SonosPrefix); ok && isName(name) && settings.Has(SpeakerPrefix+name) {
			key = SpeakerPrefix + name
		}
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	return keys
}

// EncodeSettings creates a new typed document from a settings dictionary.
// It is for fresh documents, such as a directed E2E profile. Edits to an
// existing user document instead use the comment-preserving editor.
func EncodeSettings(settings *Dict) (string, error) {
	var text string
	for _, key := range typedKeys(settings) {
		var next string
		var err error
		if parent, ok := namedPath(key); ok {
			next, err = checkedTOMLRecord(text, parent, NewDict(), settings.Record(key), false)
		} else if list, ok := settings.List(key); ok {
			spec, valid := specFor(key)
			if !valid || !slices.Contains([]string{"apps", "dirs"}, spec.kind) {
				return "", fmt.Errorf("invalid list setting %s", key)
			}
			next, err = editTOMLKey(text, []string{spec.field}, list, false)
		} else {
			next, err = editTOMLSetting(text, key, settings.Value(key), false)
		}
		if err != nil {
			return "", fmt.Errorf("cannot encode %s: %w", key, err)
		}
		text = next
	}
	if p := settings.VolumeLimits(); p != nil {
		encoded, err := toml.Marshal(map[string]any{"volume_limits": p.source})
		if err != nil {
			return "", err
		}
		text += "\n" + string(encoded)
	}
	if _, err := parseTOML("config.toml", text); err != nil {
		return "", err
	}
	return text, nil
}
