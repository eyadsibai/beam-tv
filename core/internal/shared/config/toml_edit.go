package config

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

// Only owned expressions are spliced. Table headers and original byte ranges
// remain available even when the document uses quoted or dotted keys.
type expression struct {
	path       []string
	start, end int
	valueStart int
	header     bool
}

func indexTOML(text string) ([]expression, error) {
	var expressions []expression
	p := unstable.Parser{}
	p.Reset([]byte(text))
	var parent []string
	for p.NextExpression() {
		n := p.Expression()
		switch n.Kind {
		case unstable.Table:
			parent = astKey(n)
			it := n.Key()
			it.Next()
			start := lineStart(text, int(it.Node().Raw.Offset))
			end := lineEnd(text, start)
			expressions = append(expressions, expression{path: slices.Clone(parent), start: start, end: end, header: true})
		case unstable.KeyValue:
			path := append(slices.Clone(parent), astKey(n)...)
			start, end := int(n.Raw.Offset), int(n.Raw.Offset+n.Raw.Length)
			it := n.Key()
			var afterKey int
			for it.Next() {
				afterKey = int(it.Node().Raw.Offset + it.Node().Raw.Length)
			}
			separator := strings.IndexByte(text[afterKey:end], '=')
			if separator < 0 {
				return nil, fmt.Errorf("cannot locate TOML assignment")
			}
			valueStart := afterKey + separator + 1
			for valueStart < end && (text[valueStart] == ' ' || text[valueStart] == '\t') {
				valueStart++
			}
			expressions = append(expressions, expression{path: path, start: start, end: end, valueStart: valueStart})
		}
	}
	return expressions, p.Error()
}

func lineStart(text string, pos int) int { return strings.LastIndexByte(text[:pos], '\n') + 1 }
func lineEnd(text string, pos int) int {
	if end := strings.IndexByte(text[pos:], '\n'); end >= 0 {
		return pos + end + 1
	}
	return len(text)
}
func eol(text string) string {
	if strings.Contains(text, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func literalTOML(value any) (string, error) {
	b, err := toml.Marshal(map[string]any{"v": value})
	if err != nil {
		return "", err
	}
	_, literal, ok := strings.Cut(string(b), " = ")
	if !ok {
		return "", fmt.Errorf("cannot encode TOML value")
	}
	return strings.TrimSuffix(literal, "\n"), nil
}

// removeExpression preserves trailing comments and refuses ambiguous multiline
// comments instead of rewriting a user's document.
func removeExpression(text string, x expression) (string, error) {
	start, end := lineStart(text, x.start), lineEnd(text, x.end)
	if x.header {
		end = x.end
	}
	if strings.Contains(text[x.start:x.end], "\n") && !x.header && strings.Contains(text[x.start:x.end], "#") {
		return "", fmt.Errorf("cannot remove a TOML entry with embedded comments")
	}
	comment := ""
	if x.header {
		if i := strings.IndexByte(text[start:end], '#'); i >= 0 {
			comment = text[start+i : end]
		}
	} else if i := strings.IndexByte(text[x.end:end], '#'); i >= 0 {
		comment = text[x.end+i : end]
	}
	if comment != "" {
		comment = text[start:x.start] + comment
	}
	return text[:start] + comment + text[end:], nil
}

// editTOMLKey edits one top-level assignment or one field of a named table.
// Inserting into an incompatible inline/dotted representation is caught by
// re-decoding the proposed document before any file is changed.
func editTOMLKey(text string, path []string, value any, remove bool) (string, error) {
	idx, err := indexTOML(text)
	if err != nil {
		return "", err
	}
	for _, x := range idx {
		if !x.header && slices.Equal(x.path, path) {
			if remove {
				return removeExpression(text, x)
			}
			if strings.Contains(text[x.valueStart:x.end], "\n") && strings.Contains(text[x.valueStart:x.end], "#") {
				return "", fmt.Errorf("cannot replace a TOML entry with embedded comments")
			}
			encoded, err := literalTOML(value)
			if err != nil {
				return "", err
			}
			return text[:x.valueStart] + encoded + text[x.end:], nil
		}
	}
	if remove {
		return text, nil
	}
	encoded, err := literalTOML(value)
	if err != nil {
		return "", err
	}
	part := pathText(path[len(path)-1:]) + " = " + encoded + eol(text)
	parent := path[:len(path)-1]
	at := len(text)
	lastOwnedEnd := -1
	found := len(parent) == 0
	for _, x := range idx {
		if !x.header {
			if found {
				lastOwnedEnd = lineEnd(text, x.end)
			}
			continue
		}
		if found {
			at = x.start
			break
		}
		if slices.Equal(x.path, parent) {
			found = true
			lastOwnedEnd = x.end
		}
	}
	if found && lastOwnedEnd >= 0 && strings.Contains(text[lastOwnedEnd:at], "#") {
		// Leave trailing comments with the next table (including a
		// commented-out table) so uncommenting it cannot move this key.
		at = lastOwnedEnd
	} else if found && lastOwnedEnd < 0 {
		// When the document has no top-level assignments yet, keep the
		// opening comments but insert before any commented-out header.
		pos := 0
		for _, line := range strings.SplitAfter(text[:at], "\n") {
			if comment, ok := strings.CutPrefix(strings.TrimSpace(line), "#"); ok && strings.HasPrefix(strings.TrimSpace(comment), "[") {
				at = pos
				break
			}
			pos += len(line)
		}
	}
	if !found {
		// An existing dotted assignment already defines its implicit table.
		// Insert a sibling dotted assignment in the same explicit scope,
		// rather than declaring that implicit table a second time.
		var scope, dottedScope []string
		dottedAt := -1
		for _, x := range idx {
			if x.header {
				scope = x.path
				continue
			}
			if len(x.path) > len(parent) && slices.Equal(x.path[:len(parent)], parent) && len(scope) < len(parent) && slices.Equal(parent[:len(scope)], scope) {
				dottedScope = slices.Clone(scope)
				dottedAt = lineEnd(text, x.end)
			}
		}
		if dottedAt >= 0 {
			at = dottedAt
			part = pathText(path[len(dottedScope):]) + " = " + encoded + eol(text)
		} else {
			part = "[" + pathText(parent) + "]" + eol(text) + part
		}
	}
	if at > 0 && !strings.HasSuffix(text[:at], "\n") {
		part = eol(text) + part
	}
	return text[:at] + part + text[at:], nil
}

func namedPath(key string) ([]string, bool) {
	for _, table := range []string{"tv", "speaker", "library", "show"} {
		if name, ok := strings.CutPrefix(key, tablePrefix(table)); ok && validRecordName(table, name) {
			return []string{table, name}, true
		}
	}
	if name, ok := strings.CutPrefix(key, SonosPrefix); ok && isName(name) {
		return []string{"speaker", name}, true
	}
	return nil, false
}

// tomlSettingLabel names a compatibility key in the user-facing TOML format.
func tomlSettingLabel(key string) string {
	if parent, ok := namedPath(key); ok {
		return pathText(parent)
	}
	if spec, ok := specFor(key); ok {
		if spec.table != "" {
			return spec.table + "." + spec.field
		}
		return spec.field
	}
	return key
}

func fieldPath(parent []string, field string) ([]string, string) {
	kind := fieldKind(parent[0], field)
	if kind == "" {
		return append(slices.Clone(parent), "extra", field), "string"
	}
	return append(slices.Clone(parent), field), kind
}

func editTOMLRecord(text string, parent []string, old, desired *Dict, remove bool) (string, error) {
	var err error
	// Normalize the legacy speaker spelling for named TOML TVs.
	if desired.Has("sonos") {
		if desired.Value("speaker") == "" {
			desired.Set("speaker", desired.Value("sonos"))
		}
		desired.Delete("sonos")
	}
	desired.Delete("name")
	for _, field := range old.Keys() {
		if remove || !desired.Has(field) {
			path, _ := fieldPath(parent, field)
			next, err := editTOMLKey(text, path, nil, true)
			if err != nil {
				return "", err
			}
			if next == text {
				return "", fmt.Errorf("cannot safely remove an inline TOML field")
			}
			text = next
		}
	}
	if !remove {
		for _, field := range desired.Keys() {
			if v, ok := old.Get(field); ok && v == desired.Value(field) {
				continue
			}
			path, kind := fieldPath(parent, field)
			value, err := typedValue(kind, field, desired.Value(field))
			if err != nil {
				return "", err
			}
			text, err = editTOMLKey(text, path, value, false)
			if err != nil {
				return "", err
			}
		}
		return text, nil
	}
	idx, err := indexTOML(text)
	if err != nil {
		return "", err
	}
	// Empty inline sub-tables have no flattened fields. Refuse to remove
	// the enclosing header if any owned assignment would be left behind.
	for _, x := range idx {
		if !x.header && len(x.path) >= len(parent) && slices.Equal(x.path[:len(parent)], parent) {
			return "", fmt.Errorf("cannot safely remove an inline TOML table")
		}
	}
	// Work backwards to keep offsets valid. Do not remove neighboring entries.
	for i := len(idx) - 1; i >= 0; i-- {
		x := idx[i]
		if x.header && len(x.path) >= len(parent) && slices.Equal(x.path[:len(parent)], parent) {
			text, err = removeExpression(text, x)
			if err != nil {
				return "", err
			}
		}
	}
	return text, nil
}

func editTOMLSetting(text, key, value string, remove bool) (string, error) {
	parsed, err := parseTOML("config.toml", text)
	if err != nil {
		return "", err
	}
	if parent, ok := namedPath(key); ok {
		s := NewDict()
		s.Set(key, value)
		canonical := tablePrefix(parent[0]) + parent[1]
		return checkedTOMLRecord(text, parent, parsed.Record(canonical), s.Record(key), remove)
	}
	if spec, ok := specFor(key); ok {
		path := []string{spec.field}
		if spec.table != "" {
			path = []string{spec.table, spec.field}
		}
		if remove {
			next, err := editTOMLKey(text, path, nil, true)
			if err != nil {
				return "", err
			}
			d, err := parseTOML("config.toml", next)
			if err != nil {
				return "", err
			}
			if d.Has(key) {
				return "", fmt.Errorf("cannot safely remove the TOML setting")
			}
			return next, nil
		}
		v, err := typedValue(spec.kind, key, value)
		if err != nil {
			return "", err
		}
		return editTOMLKey(text, path, v, false)
	}
	if !environmentKey(key) || environmentAlias(key) {
		return "", fmt.Errorf("invalid setting name %s", key)
	}
	next, err := editTOMLKey(text, []string{"environment", key}, value, remove)
	if err != nil || !remove {
		return next, err
	}
	d, err := parseTOML("config.toml", next)
	if err != nil {
		return "", err
	}
	if d.Has(key) {
		return "", fmt.Errorf("cannot safely remove the TOML environment setting")
	}
	return next, nil
}

// Fail closed if a source representation (such as an inline table) cannot be
// spliced by this editor. A successful unset must really remove the record.
func checkedTOMLRecord(text string, parent []string, old, desired *Dict, remove bool) (string, error) {
	before, err := parseTOML("config.toml", text)
	if err != nil {
		return "", err
	}
	next, err := editTOMLRecord(text, parent, old, desired, remove)
	if err != nil {
		return "", err
	}
	checked, err := parseTOML("config.toml", next)
	if err != nil {
		return "", err
	}
	key := tablePrefix(parent[0]) + parent[1]
	before.Delete(key)
	other := checked.Copy()
	other.Delete(key)
	if !reflect.DeepEqual(before.Copy(), other.Copy()) {
		return "", fmt.Errorf("cannot safely edit the TOML table without changing another setting")
	}
	if remove {
		if checked.Has(key) {
			return "", fmt.Errorf("cannot safely remove the TOML table")
		}
		return next, nil
	}
	if !checked.Has(key) && desired.Len() == 0 {
		if next != "" && !strings.HasSuffix(next, "\n") {
			next += eol(next)
		}
		next += "[" + pathText(parent) + "]" + eol(next)
		checked, err = parseTOML("config.toml", next)
		if err != nil {
			return "", err
		}
	}
	got := checked.Record(key)
	if !checked.Has(key) || len(got.Keys()) != len(desired.Keys()) {
		return "", fmt.Errorf("cannot safely edit the TOML table")
	}
	for _, field := range desired.Keys() {
		value, err := typedValue(fieldKindOrString(parent[0], field), field, desired.Value(field))
		if err != nil {
			return "", err
		}
		expected, ok := scalarString(fieldKindOrString(parent[0], field), value)
		if !ok || !got.Has(field) || got.Value(field) != expected {
			return "", fmt.Errorf("cannot safely edit the TOML field")
		}
	}
	return next, nil
}

func fieldKindOrString(table, field string) string {
	kind := fieldKind(table, field)
	if kind == "" {
		return "string"
	}
	return kind
}
