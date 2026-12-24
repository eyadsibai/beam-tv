package ci

import (
	"go/build"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The command line knows drivers only by what the device package says of them: it imports
// a driver just so that it registers itself (#613).
func TestCLIOnlyRegistersDrivers(t *testing.T) {
	pkg, err := build.ImportDir("../cli", 0)
	if err != nil {
		t.Fatal(err)
	}
	registered := 0
	for _, name := range pkg.GoFiles {
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join("../cli", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			path, _ := strconv.Unquote(spec.Path.Value)
			if !strings.Contains(path, "/internal/drivers/") {
				continue
			}
			if spec.Name == nil || spec.Name.Name != "_" {
				t.Errorf("%s uses %s; what it needs belongs in the device package", name, path)
			}
			registered++
		}
	}
	if registered < 9 {
		t.Errorf("found %d drivers imported, want at least 9", registered)
	}
}
