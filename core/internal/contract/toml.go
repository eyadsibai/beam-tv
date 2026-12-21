//go:build linux || darwin

package contract

import (
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// TOMLString quotes a fixture value using TOML's own escaping rules.
func TOMLString(value string) string {
	data, err := toml.Marshal(map[string]string{"value": value})
	if err != nil {
		panic(err)
	}
	return strings.TrimSuffix(strings.TrimPrefix(string(data), "value = "), "\n")
}

// TOMLKey quotes a fixture key when needed, preserving bare keys.
func TOMLKey(key string) string {
	data, err := toml.Marshal(map[string]bool{key: true})
	if err != nil {
		panic(err)
	}
	return strings.TrimSuffix(string(data), " = true\n")
}
