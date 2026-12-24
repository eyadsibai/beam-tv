package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExampleScenesUseBeamCommands(t *testing.T) {
	if !isCommand("tv") {
		t.Fatal("tv is missing from the public command words")
	}
	dir := "../../../examples/scenes"
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no example scenes")
	}
	for _, scene := range files {
		data, err := os.ReadFile(filepath.Join(dir, scene.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for n, line := range strings.Split(string(data), "\n") {
			line, _, _ = strings.Cut(line, "#")
			if words := strings.Fields(line); len(words) > 0 && !isCommand(words[0]) {
				t.Errorf("%s:%d: %q is not a Rimokon command", scene.Name(), n+1, line)
			}
		}
	}
}
