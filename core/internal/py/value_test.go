package py

import (
	"strings"
	"testing"
)

// JSON read as Python's json.loads reads it, and printed back as str(), repr() and
// json.dumps (with and without ensure_ascii) print it: held to the recorded CPython transcript.
func TestValuesMatchPython(t *testing.T) {
	o := readCPythonOracle(t).Values
	if len(o.Inputs) == 0 || len(o.Inputs) != len(o.Expected) {
		t.Fatal("incomplete CPython value transcript")
	}
	for i, d := range o.Inputs {
		v, err := Load([]byte(d))
		if err != nil {
			t.Errorf("%s: %v", d, err)
			continue
		}
		got := []any{Str(v), ValueRepr(v), Dumps(v, true), Dumps(v, false), Truthy(v)}
		compareCPython(t, d, got, o.Expected[i])
	}
}

// A reply that's all brackets is refused before it takes the stack.
func TestLoadRefusesDeepNesting(t *testing.T) {
	for _, pair := range [][2]string{{"[", "]"}, {`{"a":`, "}"}} {
		deep := func(n int) []byte { return []byte(strings.Repeat(pair[0], n) + "1" + strings.Repeat(pair[1], n)) }
		if _, err := Load(deep(depthMax - 1)); err != nil {
			t.Errorf("%s %d deep: %v", pair[0], depthMax-1, err)
		}
		if _, err := Load(deep(depthMax)); err == nil || err.Error() != "nested too deep" {
			t.Errorf("%s %d deep: %v", pair[0], depthMax, err)
		}
	}
}

// Brackets in a text, or side by side, aren't depth.
func TestLoadTakesManyBrackets(t *testing.T) {
	for _, doc := range []string{`"` + strings.Repeat("[", 2*depthMax) + `"`, `"\"` + strings.Repeat("{", 2*depthMax) + `"`,
		"[" + strings.Repeat("[],", 2*depthMax) + "{}]"} {
		if _, err := Load([]byte(doc)); err != nil {
			t.Errorf("%.9s...: %v", doc, err)
		}
	}
}

func TestLoadRefusesExtraData(t *testing.T) {
	for _, d := range []string{`{} x`, `{nope`, ``, `[1,]`} {
		if _, err := Load([]byte(d)); err == nil {
			t.Errorf("%q parsed", d)
		}
	}
}

func TestFileNamesThatArentUTF8(t *testing.T) {
	for _, name := range []string{"film \xff.mkv", "\x80\xfe", "plain", "\U0010fe80 and \xe9", "\U0010fe80\U0010fdff\xe9", "\U0001f600\xff", `back\slash`} {
		text := DumpsString(name)
		if v, err := LoadText([]byte(`{` + text + `: [` + text + `]}`)); err != nil || Dumps(v, true) != `{`+text+`: [`+text+`]}` {
			t.Errorf("%q: %v %v", name, v, err)
		} else if got := AsObject(v).Keys[0]; got != name {
			t.Errorf("%q came back %q", name, got)
		}
	}
	for text, want := range map[string]string{
		`"📿"`:              "\U0001f4ff", // a pair, though its second half is in the range
		`"\ud83d\udcff"`:   "\U0001f4ff", // the same, escaped: the first half lets the second through
		`"\\udcff"`:        `\udcff`,
		`"\uDCFF"`:         "\xff",
		`"\udc7f"`:         "�",
		"\"\U0010fe80\"":   "\U0010fe80",
		`"\ud83d📿"`:        "�\U0001f4ff",
		`"\udce9\udcffé "`: "\xe9\xffé ",
	} {
		if v, err := LoadText([]byte(text)); err != nil || v != want {
			t.Errorf("%s: %q %v", text, v, err)
		}
	}
}
