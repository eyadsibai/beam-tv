package ci

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func importsOf(file *ast.File) map[string]string {
	result := map[string]string{}
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		name := filepath.Base(path)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		result[name] = path
	}
	return result
}

const testGuardImport = "github.com/eyadsibai/beam-tv/core/internal/testguard"
const contractImport = "github.com/eyadsibai/beam-tv/core/internal/contract"
const speakerTestImport = "github.com/eyadsibai/beam-tv/core/internal/drivers/speakerutil/speakertest"

func isString(expr ast.Expr, want string) bool {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}
	value, err := strconv.Unquote(lit.Value)
	return err == nil && value == want
}

// Existing TestMain implementations populate a literal environment map in a
// range loop. Require the matching entry and an actual os.Setenv(k, v) call.
func discoveryEnvironmentLoop(loop *ast.RangeStmt, imports map[string]string) bool {
	literal, ok := loop.X.(*ast.CompositeLit)
	if !ok {
		return false
	}
	key, kok := loop.Key.(*ast.Ident)
	value, vok := loop.Value.(*ast.Ident)
	if !kok || !vok {
		return false
	}
	found := false
	for _, element := range literal.Elts {
		if pair, ok := element.(*ast.KeyValueExpr); ok && isString(pair.Key, "BEAM_NO_DISCOVERY") && isString(pair.Value, "1") {
			found = true
		}
	}
	if !found {
		return false
	}
	for _, statement := range loop.Body.List {
		expr, ok := statement.(*ast.ExprStmt)
		if !ok {
			continue
		}
		call, ok := expr.X.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			continue
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != "Setenv" {
			continue
		}
		pkg, ok := selector.X.(*ast.Ident)
		if !ok || imports[pkg.Name] != "os" {
			continue
		}
		k, kok := call.Args[0].(*ast.Ident)
		v, vok := call.Args[1].(*ast.Ident)
		if kok && vok && k.Name == key.Name && v.Name == value.Name {
			return true
		}
	}
	return false
}

func protectedTestMain(file *ast.File, dir string) bool {
	imports := importsOf(file)
	for _, decl := range file.Decls {
		f, ok := decl.(*ast.FuncDecl)
		if !ok || f.Recv != nil || f.Name.Name != "TestMain" || f.Body == nil {
			continue
		}
		if f.Type.Params == nil || len(f.Type.Params.List) != 1 || len(f.Type.Params.List[0].Names) != 1 {
			continue
		}
		runner := f.Type.Params.List[0].Names[0].Name
		for _, statement := range f.Body.List {
			// Detect an early test run even inside a conditional statement.
			ran := false
			ast.Inspect(statement, func(n ast.Node) bool {
				if _, nested := n.(*ast.FuncLit); nested {
					return false
				}
				if selector, ok := n.(*ast.SelectorExpr); ok && selector.Sel.Name == "Run" {
					if id, ok := selector.X.(*ast.Ident); ok && id.Name == runner {
						ran = true
					}
				}
				return true
			})
			if ran {
				return false
			}
			// A map's iteration order is unspecified. No test may run within
			// the environment loop, even after its per-entry setter.
			if loop, ok := statement.(*ast.RangeStmt); ok && discoveryEnvironmentLoop(loop, imports) {
				return true
			}
			// A conditional call may be skipped on the ordinary test path.
			// Inspect unconditional statements, including os.Exit(helper.Main(m)).
			switch statement.(type) {
			case *ast.ExprStmt, *ast.AssignStmt, *ast.ReturnStmt:
			default:
				continue
			}
			guarded := false
			ast.Inspect(statement, func(node ast.Node) bool {
				if _, nested := node.(*ast.FuncLit); nested {
					return false
				}
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				if local, ok := call.Fun.(*ast.Ident); ok && dir == "internal/contract" && local.Name == "Main" {
					guarded = true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := selector.X.(*ast.Ident)
				if !ok {
					return true
				}
				switch imports[pkg.Name] {
				case "os":
					if selector.Sel.Name == "Setenv" && len(call.Args) == 2 && isString(call.Args[0], "BEAM_NO_DISCOVERY") && isString(call.Args[1], "1") {
						guarded = true
					}
				case testGuardImport:
					if selector.Sel.Name == "Enable" || selector.Sel.Name == "Main" {
						guarded = true
					}
				case contractImport:
					if selector.Sel.Name == "Main" || selector.Sel.Name == "EmulatorMain" {
						guarded = true
					}
				case speakerTestImport:
					if selector.Sel.Name == "Main" {
						guarded = true
					}
				}
				return true
			})
			if guarded {
				return true
			}
		}
	}
	return false
}

func TestEveryGoTestPackageDisablesDiscovery(t *testing.T) {
	root := filepath.Join(packagingRoot(t), "core")
	packages := map[string][]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() && (d.Name() == "testdata" || d.Name() == "vendor" || strings.HasPrefix(d.Name(), ".")) {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), "_test.go") {
			packages[filepath.Dir(path)] = append(packages[filepath.Dir(path)], path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(packages) == 0 {
		t.Fatal("no Go test packages found")
	}
	for dir, paths := range packages {
		rel, _ := filepath.Rel(root, dir)
		files := map[string]*ast.File{}
		for _, path := range paths {
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			files[path] = f
		}
		for _, platform := range []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64"} {
			goos, arch, _ := strings.Cut(platform, "/")
			ctx := build.Default
			ctx.GOOS, ctx.GOARCH = goos, arch
			for _, cgo := range []bool{false, true} {
				ctx.CgoEnabled = cgo
				applicable, guarded := false, false
				for _, path := range paths {
					ok, err := ctx.MatchFile(dir, filepath.Base(path))
					if err != nil {
						t.Fatal(err)
					}
					if ok {
						applicable = true
						guarded = guarded || protectedTestMain(files[path], filepath.ToSlash(rel))
					}
				}
				if applicable && !guarded {
					t.Errorf("%s (%s, cgo=%v): no TestMain discovery guard", rel, platform, cgo)
				}
			}
		}
	}
}

func TestDiscoveryGuardFixtures(t *testing.T) {
	for _, tc := range []struct {
		name, param, imports, body string
		want                       bool
	}{
		{"bare run", "m", `"os"`, `os.Exit(m.Run())`, false},
		{"comment only", "m", `"os"`, `// os.Setenv("BEAM_NO_DISCOVERY", "1")
 os.Exit(m.Run())`, false},
		{"wrong value", "m", `"os"`, `os.Setenv("BEAM_NO_DISCOVERY", "0"); os.Exit(m.Run())`, false},
		{"after run", "m", `"os"`, `m.Run(); os.Setenv("BEAM_NO_DISCOVERY", "1")`, false},
		{"conditional earlier run", "m", `"os"`, `if true { m.Run() }; os.Setenv("BEAM_NO_DISCOVERY", "1"); m.Run()`, false},
		{"conditional guard", "m", `"os"`, `if false { os.Setenv("BEAM_NO_DISCOVERY", "1") }; m.Run()`, false},
		{"direct", "m", `"os"`, `os.Setenv("BEAM_NO_DISCOVERY", "1"); os.Exit(m.Run())`, true},
		{"shared", "m", `guard "` + testGuardImport + `"`, `guard.Main(m)`, true},
		{"environment map", "m", `"os"`, `for k,v:=range map[string]string{"BEAM_NO_DISCOVERY":"1"}{os.Setenv(k,v)}; m.Run()`, true},
		{"run inside map loop", "m", `"os"`, `for k,v:=range map[string]string{"BEAM_NO_DISCOVERY":"1"}{m.Run(); os.Setenv(k,v)}`, false},
		{"run after setter inside map loop", "m", `"os"`, `for k,v:=range map[string]string{"BEAM_NO_DISCOVERY":"1", "LANG":"C"}{os.Setenv(k,v); m.Run()}`, false},
		{"renamed early run", "runner", `"os"`, `runner.Run(); os.Setenv("BEAM_NO_DISCOVERY", "1")`, false},
		{"renamed protected run", "runner", `"os"`, `os.Setenv("BEAM_NO_DISCOVERY", "1"); runner.Run()`, true},
		{"unused map", "m", `"os"`, `for k,v:=range map[string]string{"BEAM_NO_DISCOVERY":"1"}{_,_=k,v}; m.Run()`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "package fixture\nimport (\n \"testing\"\n " + tc.imports + "\n)\nfunc TestMain(" + tc.param + " *testing.M) {\n" + tc.body + "\n}"
			f, err := parser.ParseFile(token.NewFileSet(), "fixture_test.go", source, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := protectedTestMain(f, "fixture"); got != tc.want {
				t.Errorf("guard=%v want %v", got, tc.want)
			}
		})
	}
}
