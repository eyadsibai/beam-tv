//go:build linux || darwin

package simkit

import (
	"reflect"
	"testing"
)

func TestParseQSL(t *testing.T) {
	for query, want := range map[string]map[string]string{
		"pid=1&level=2":        {"pid": "1", "level": "2"},
		"pid=1&pid=2":          {"pid": "2"},
		"pid=&level&=3&&a=b+c": {"": "3", "a": "b c"},
		"a=%41%2&b=%ff":        {"a": "A%2", "b": "�"},
		"a=1;b=2":              {"a": "1;b=2"},
		"":                     {},
	} {
		if got := ParseQSL(query); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %v, want %v", query, got, want)
		}
	}
}
